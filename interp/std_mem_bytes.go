package interp

import (
	"math"
	"math/big"
	"unsafe"

	"github.com/TechDufus/go-rust/syntax"
)

// Little-endian byte encoding of values, used by transmute, mem::zeroed,
// union field reinterpretation and friends. Pointer-like values cannot be
// represented as bytes; they are encoded as synthetic addresses recorded in
// memState.reg so that decoding the same address yields the original value.

// allocLoc locates a field or array-element cell within its parent allocation.
type allocLoc struct {
	root    *Value // root allocation cell (for struct/tuple fields)
	list    *List  // root list allocation (for array/slice/vec elements)
	byteOff int64  // signed byte offset within root or list
	elemIdx int    // element index in list (when list != nil)
	stride  uint64 // element stride in list (when list != nil)
}

// mutView tracks a live mutable reference produced by `mem::transmute`
// between distinct types (`&mut MyEnum` -> `&mut MyEnumRepr`), syncing
// writes back to target via byte reinterpretation.
type mutView struct {
	target *Value
	tgtTy  *Ty
	view   *Value
	viewTy *Ty
}

// memState is per-run memory-model state hanging off Global.
type memState struct {
	dang map[danglingKey]Value
	// dangAddr is the address each dangling pointer's place stands for.
	dangAddr map[*Value]uint64
	// staticCells marks cells allocated for `static` items, which always have
	// a unique non-dangling address even when zero-sized.
	staticCells map[*Value]bool
	// placeLoc records parent-allocation byte offsets for field/index places.
	placeLoc map[*Value]allocLoc
	// views tracks live `&mut T -> &mut U` transmute views.
	views    []*mutView
	lay      map[*TypeDef]*layout
	busy     map[string]bool // ADT layouts being computed (cycle guard)
	lenDepth int             // array length evaluations in progress
	reg      map[uint64]Value
	strs     map[any]*List // u8 views of str data (see strBytes)
	// strRanges are the string allocations with a u8 view, by address.
	strRanges []strAlloc
}

var unionInactive = Value{T: VUnit, K: 2}

func isInactive(v Value) bool { return v.T == VUnit && v.K == 2 }

func (in *Interp) remember(v Value) uint64 {
	if a, ok := in.zstAddr(v); ok {
		return a
	}
	a := in.addrOf(v)
	if a != 0 {
		if in.g.mem.reg == nil {
			in.g.mem.reg = map[uint64]Value{}
		}
		in.g.mem.reg[a] = v
	}
	return a
}

// pointeeOrNil is the place pointer v addresses, or nil for a pointer one
// past the end of its allocation (valid to hold, compare and print).
func pointeeOrNil(v Value) *Value {
	if r, ok := v.R.(*ElemPtr); ok {
		if r.L == nil {
			if r.I != 0 || r.ByteOff != 0 {
				return nil
			}
			return r.P
		}
		full := r.L.E[:cap(r.L.E)]
		if r.ByteOff != 0 || r.I < 0 || r.I >= len(full) {
			return nil
		}
		return &full[r.I]
	}
	return v.Ref()
}

// zstAddr returns the address of a pointer to a zero-sized value: dangling
// at its alignment, as rustc never allocates for ZSTs (or the address a
// dangling pointer was made for, e.g. by a byte offset).
func (in *Interp) zstAddr(v Value) (uint64, bool) {
	if (v.T != VRef && v.T != VPtr) || v.R == nil {
		return 0, false
	}
	p := pointeeOrNil(v)
	if p == nil || !maybeZST(*p) || in.g.mem.staticCells[p] {
		return 0, false
	}
	if l := in.layoutOfValue(*p); l.size == 0 {
		if a, ok := in.g.mem.dangAddr[p]; ok {
			return a, true
		}
		return l.align, true
	}
	return 0, false
}

// addrOf is the numeric address of a pointer value.
func (in *Interp) addrOf(v Value) uint64 {
	if a, ok := in.zstAddr(v); ok {
		return a
	}
	if p, ok := v.R.(*Value); ok && p != nil {
		if a, dang := in.g.mem.dangAddr[p]; dang {
			return a
		}
	}
	if bp, ok := v.R.(*BytePtr); ok {
		switch {
		case bp.Root != nil:
			return in.addrOf(Value{T: VPtr, R: bp.Root}) + uint64(bp.Off)
		case bp.List != nil:
			return in.listAddr(bp.List) + uint64(bp.Off)
		default:
			return bp.IntAddr + uint64(bp.Off)
		}
	}
	if p, ok := v.R.(*Value); ok && p != nil {
		if loc, hasLoc := in.g.mem.placeLoc[p]; hasLoc {
			if loc.list != nil {
				return (&ElemPtr{L: loc.list, I: loc.elemIdx, Stride: loc.stride}).addr()
			}
			if loc.root != nil {
				return in.addrOf(Value{T: VPtr, R: loc.root}) + uint64(loc.byteOff)
			}
		}
	}
	if l := slicePointee(v); l != nil {
		return in.listAddr(l)
	}
	if k, ok := dataKey(v); ok {
		return ptrAddr(Value{T: VPtr, R: k})
	}
	return ptrAddr(v)
}

func (in *Interp) recordFieldLoc(owner, field *Value, fi int) {
	if in.g.mem.placeLoc == nil {
		in.g.mem.placeLoc = map[*Value]allocLoc{}
	}
	var off int64
	if lay := in.layoutOfValue(*owner); fi < len(lay.offs) {
		off = int64(lay.offs[fi])
	}
	if loc, ok := in.g.mem.placeLoc[owner]; ok {
		in.g.mem.placeLoc[field] = allocLoc{
			root:    loc.root,
			list:    loc.list,
			byteOff: loc.byteOff + off,
			elemIdx: loc.elemIdx,
			stride:  loc.stride,
		}
		return
	}
	in.g.mem.placeLoc[field] = allocLoc{root: owner, byteOff: off}
}

func (in *Interp) recordIndexLoc(l *List, elem *Value, idx int) {
	if in.g.mem.placeLoc == nil {
		in.g.mem.placeLoc = map[*Value]allocLoc{}
	}
	root, baseOff := l.root()
	stride := in.elemStride(l)
	if l.Elem.known() && in.layoutOf(l.Elem).size == 0 {
		stride = 0
	} else if len(l.E) > 0 && in.layoutOfValue(l.E[0]).size == 0 {
		stride = 0
	}
	in.g.mem.placeLoc[elem] = allocLoc{
		list:    root,
		elemIdx: idx + baseOff,
		stride:  stride,
		byteOff: int64(idx+baseOff) * int64(stride),
	}
}

func (in *Interp) readBytePtr(bp *BytePtr, pos syntax.Pos) Value {
	if !bp.Elem.known() {
		return unitV
	}
	need := in.layoutOf(bp.Elem).size
	if bp.Off < 0 {
		in.panicf(pos, "raw pointer is out of bounds of its allocation")
	}
	uoff := uint64(bp.Off)
	if bp.Root != nil {
		srcTy := in.srcTy(nil, *bp.Root, 0)
		rootSz := in.layoutOf(srcTy).size
		buf := make([]byte, max(rootSz, uoff+need))
		in.enc(*bp.Root, srcTy, buf, 0)
		return in.dec(bp.Elem, buf, uoff)
	}
	if bp.List != nil {
		l := bp.List
		et := l.Elem
		if !et.known() && len(l.E) > 0 {
			et = in.valueTy(l.E[0])
		}
		elSz := in.layoutOf(et).size
		total := uint64(len(l.E)) * elSz
		buf := make([]byte, max(total, uoff+need))
		for i, e := range l.E {
			in.enc(e, et, buf, uint64(i)*elSz)
		}
		return in.dec(bp.Elem, buf, uoff)
	}
	if bp.IntAddr == 0 && bp.Off == 0 {
		in.panicf(pos, "null pointer dereference")
	}
	return in.zeroValue(bp.Elem)
}

func (in *Interp) writeBytePtr(bp *BytePtr, val Value, pos syntax.Pos) {
	if !bp.Elem.known() {
		return
	}
	need := in.layoutOf(bp.Elem).size
	if bp.Off < 0 {
		in.panicf(pos, "raw pointer is out of bounds of its allocation")
	}
	uoff := uint64(bp.Off)
	if bp.Root != nil {
		srcTy := in.srcTy(nil, *bp.Root, 0)
		rootSz := in.layoutOf(srcTy).size
		buf := make([]byte, max(rootSz, uoff+need))
		in.enc(*bp.Root, srcTy, buf, 0)
		in.enc(in.coerce(val, bp.Elem), bp.Elem, buf, uoff)
		*bp.Root = in.dec(srcTy, buf, 0)
		return
	}
	if bp.List != nil {
		l := bp.List
		et := l.Elem
		if !et.known() && len(l.E) > 0 {
			et = in.valueTy(l.E[0])
		}
		elSz := in.layoutOf(et).size
		if elSz == 0 {
			return
		}
		total := uint64(len(l.E)) * elSz
		buf := make([]byte, max(total, uoff+need))
		for i, e := range l.E {
			in.enc(e, et, buf, uint64(i)*elSz)
		}
		in.enc(in.coerce(val, bp.Elem), bp.Elem, buf, uoff)
		for i := range l.E {
			l.E[i] = in.dec(et, buf, uint64(i)*elSz)
		}
	}
}

// slicePointee returns the elements a pointer to a slice or array points
// to (its data address and length make up a fat pointer), else nil.
func slicePointee(v Value) *List {
	if (v.T != VRef && v.T != VPtr) || v.R == nil {
		return nil
	}
	p, ok := v.R.(*Value)
	if !ok || p == nil || (p.T != VSlice && p.T != VArray) {
		return nil
	}
	return p.List()
}

// dataKey identifies a pointer to a str or slice by its backing data, so
// pointers made from different copies of one `&'static str` / `&[T]`
// constant compare and print equal, as their data is one allocation.
func dataKey(v Value) (any, bool) {
	if (v.T != VRef && v.T != VPtr) || v.R == nil {
		return nil, false
	}
	p := pointeeOrNil(v)
	if p == nil {
		return nil, false
	}
	switch p.T {
	case VStr:
		if s := p.Str(); len(s) > 0 {
			return unsafe.StringData(s), true
		}
	case VSlice, VArray:
		// A slice or array is at its first element's address.
		if l := p.List(); len(l.E) > 0 {
			return &l.E[0], true
		}
	}
	return nil, false
}

// samePlace reports whether two pointers are equal. Pointers to slices are
// fat: data address and length must both match.
func (in *Interp) samePlace(a, b Value) bool {
	if x, ok := in.zstAddr(a); ok {
		if y, ok := in.zstAddr(b); ok {
			return x == y
		}
		if pb, ok := b.R.(*Value); ok && pb != nil {
			if y, dang := in.g.mem.dangAddr[pb]; dang {
				return x == y
			}
		}
		return false
	}
	if y, ok := in.zstAddr(b); ok {
		if pa, ok := a.R.(*Value); ok && pa != nil {
			if x, dang := in.g.mem.dangAddr[pa]; dang {
				return x == y
			}
		}
		return false
	}
	if la, lb := slicePointee(a), slicePointee(b); la != nil && lb != nil {
		return len(la.E) == len(lb.E) && in.listAddr(la) == in.listAddr(lb)
	}
	_, abp := a.R.(*BytePtr)
	_, bbp := b.R.(*BytePtr)
	if abp || bbp {
		return in.addrOf(a) == in.addrOf(b)
	}
	return placeKey(a) == placeKey(b)
}

// placeKey is the identity of the place a pointer addresses.
func placeKey(v Value) any {
	if k, ok := dataKey(v); ok {
		if p, ok := k.(*Value); ok {
			return canonPlace(p)
		}
		return k
	}
	switch r := v.R.(type) {
	case *Value:
		return canonPlace(r)
	case *NullPtr:
		return (*Value)(nil)
	case *ElemPtr:
		if r.L == nil {
			if r.I == 0 && r.ByteOff == 0 {
				return canonPlace(r.P)
			}
			return ptrKey(v)
		}
		full := r.L.E[:cap(r.L.E)]
		if r.ByteOff == 0 && r.I >= 0 && r.I < len(full) {
			return canonPlace(&full[r.I])
		}
		return ptrKey(v)
	}
	return nil
}

// maybeZST is a cheap filter for values that may be zero-sized.
func maybeZST(v Value) bool {
	switch v.T {
	case VUnit:
		return true
	case VStruct:
		return len(v.Struct().F) == 0 || maybeZST(v.Struct().F[0])
	case VTuple, VArray:
		l := v.List()
		return len(l.E) == 0 || maybeZST(l.E[0])
	}
	return false
}

func putUint(buf []byte, off, size uint64, x uint64) {
	for i := uint64(0); i < size && off+i < uint64(len(buf)); i++ {
		if i < 8 {
			buf[off+i] = byte(x >> (8 * i))
		}
	}
}

func getUint(buf []byte, off, size uint64) uint64 {
	var x uint64
	for i := uint64(0); i < size && i < 8 && off+i < uint64(len(buf)); i++ {
		x |= uint64(buf[off+i]) << (8 * i)
	}
	return x
}

func isNativeDef(t *Ty, name string) bool {
	return t.known() && t.Def.Kind == TDNative && t.Def.Name == name
}

// wrapperInner unwraps transparent std wrappers (ManuallyDrop, MaybeUninit,
// UnsafeCell, Cell) around v.
func wrapperInner(v Value) (Value, bool) {
	if v.T != VNative {
		return v, false
	}
	switch o := v.R.(type) {
	case *ManuallyDropObj:
		return o.val, true
	case *MaybeUninitObj:
		return o.val, true
	case *UnsafeCellObj:
		return o.val, true
	case *CellObj:
		return *o.ptr(), true
	}
	return v, false
}

func isWrapperTy(t *Ty) bool {
	if !t.known() || t.Def.Kind != TDNative {
		return false
	}
	switch t.Def.Name {
	case "ManuallyDrop", "MaybeUninit", "UnsafeCell", "Cell":
		return true
	}
	return false
}

func (in *Interp) adtFieldTys(def *TypeDef, fields []FieldDef, t *Ty) []*Ty {
	env := in.adtTyEnv(def, t, nil)
	out := make([]*Ty, len(fields))
	for i, f := range fields {
		out[i] = in.resolveTyIn(f.Type, def.Mod, env, t)
	}
	return out
}

// srcTy picks the type to encode v with: the declared one when it is
// concrete, otherwise the runtime type (sized by hint for untyped literals).
func (in *Interp) srcTy(declared *Ty, v Value, hint uint64) *Ty {
	if declared.known() {
		return declared
	}
	t := in.valueTy(v)
	if t != nil && t.K == TyInfer {
		switch t.Name {
		case "{integer}":
			k := I32
			switch hint {
			case 1:
				k = I8
			case 2:
				k = I16
			case 8:
				k = I64
			case 16:
				k = I128
			}
			return defTy(intDefs[k])
		case "{float}":
			if hint == 4 {
				return defTy(f32Def)
			}
			return defTy(f64Def)
		}
	}
	return t
}

const (
	btUninit byte = 0 // uninitialized / padding byte
	btInit   byte = 1 // initialized data byte
	btPtr    byte = 2 // pointer byte (carries provenance)
	btVtable byte = 3 // vtable pointer byte
)

func markTag(tags []byte, off, size uint64, k byte) {
	if tags == nil {
		return
	}
	for i := uint64(0); i < size && off+i < uint64(len(tags)); i++ {
		tags[off+i] = k
	}
}

func (in *Interp) requireInit(tags []byte, off, size uint64) {
	if tags == nil {
		return
	}
	for i := uint64(0); i < size && off+i < uint64(len(tags)); i++ {
		if tags[off+i] == btUninit {
			in.constUB(syntax.Pos{}, "reading uninitialized memory")
		}
	}
}

func (in *Interp) requireNoPtr(tags []byte, off, size uint64) {
	if tags == nil {
		return
	}
	for i := uint64(0); i < size && off+i < uint64(len(tags)); i++ {
		if tags[off+i] == btPtr || tags[off+i] == btVtable {
			in.constUB(syntax.Pos{}, "unable to turn pointer into integer")
		}
	}
}

func (in *Interp) isDanglingRawPtr(v Value) bool {
	if v.T != VPtr && v.T != VRef {
		return false
	}
	if p, ok := v.R.(*Value); ok {
		if p == nil {
			return true
		}
		_, dang := in.g.mem.dangAddr[p]
		return dang
	}
	return false
}

// enc writes v (of type t) into buf at off.
func (in *Interp) enc(v Value, t *Ty, buf []byte, off uint64) {
	in.encT(v, t, buf, nil, off)
}

func (in *Interp) encT(v Value, t *Ty, buf, tags []byte, off uint64) {
	if v.T == VNative {
		if dur, ok := v.R.(*DurationObj); ok {
			putUint(buf, off, 8, dur.secs)
			putUint(buf, off+8, 4, uint64(dur.nanos))
			return
		}
		if m, ok := v.R.(*MaybeUninitObj); ok {
			if !m.init {
				return // uninitialized: leave bytes and tags as btUninit
			}
			var it *Ty
			if isWrapperTy(t) {
				it = t.arg(0)
			}
			in.encT(m.val, in.srcTy(it, m.val, 0), buf, tags, off)
			return
		}
		if inner, ok := wrapperInner(v); ok {
			var it *Ty
			if isWrapperTy(t) {
				it = t.arg(0)
			}
			in.encT(inner, in.srcTy(it, inner, 0), buf, tags, off)
			return
		}
	}
	t = in.srcTy(t, v, 0)
	if !t.known() {
		if tags != nil && v.T != VUnit {
			markTag(tags, off, uint64(len(tags))-off, btInit)
		}
		return
	}
	d := t.Def
	l := in.layoutOf(t)
	switch v.T {
	case VUnit:
		return
	case VBool, VChar:
		putUint(buf, off, l.size, v.N)
		markTag(tags, off, l.size, btInit)
		return
	case VInt:
		size := l.size
		if d.IntK == IUnk {
			size = uint64(IntKind(v.K).Bits() / 8)
		}
		if v.R != nil || size > 8 {
			b := v.Big()
			if b.Sign() < 0 {
				b = new(big.Int).Add(b, new(big.Int).Lsh(big.NewInt(1), uint(size*8)))
			}
			raw := b.Bytes() // big-endian
			for i := 0; i < len(raw) && uint64(i) < size; i++ {
				if off+uint64(i) < uint64(len(buf)) {
					buf[off+uint64(i)] = raw[len(raw)-1-i]
				}
			}
			markTag(tags, off, size, btInit)
			return
		}
		putUint(buf, off, size, v.N)
		markTag(tags, off, size, btInit)
		return
	case VFloat:
		if d.FloatK == F32 || (d.FloatK == 0 && v.K == F32) {
			putUint(buf, off, 4, uint64(math.Float32bits(float32(v.Float()))))
			markTag(tags, off, 4, btInit)
		} else {
			putUint(buf, off, 8, v.N)
			markTag(tags, off, 8, btInit)
		}
		return
	case VRef, VPtr, VBox, VFn, VStr, VSlice:
		in.encPtrT(v, t, buf, tags, off)
		return
	case VArray:
		el := t.arg(0)
		elSize := in.layoutOf(el).size
		for i, e := range v.List().E {
			in.encT(e, el, buf, tags, off+uint64(i)*elSize)
		}
		return
	case VTuple:
		for i, e := range v.List().E {
			if i < len(l.offs) && i < len(t.Args) {
				in.encT(e, t.Args[i], buf, tags, off+l.offs[i])
			}
		}
		return
	case VStruct:
		s := v.Struct()
		if s.Def.Kind == TDUnion {
			b, bt := in.unionBytesTags(s, t, tags != nil)
			copy(buf[off:], b)
			if tags != nil && bt != nil {
				copy(tags[off:], bt)
			}
			return
		}
		if d != s.Def {
			t = in.valueTy(v)
			l = in.layoutOf(t)
		}
		ftys := in.adtFieldTys(s.Def, s.Def.Fields, t)
		for i, f := range s.F {
			if i < len(l.offs) && i < len(ftys) {
				in.encT(f, ftys[i], buf, tags, off+l.offs[i])
			}
		}
		return
	case VEnum:
		in.encEnumT(v, t, l, buf, tags, off)
		return
	}
	// opaque heap values (Vec, String, Rc, ...): record and write an id
	a := in.remember(v)
	putUint(buf, off, 8, a)
	markTag(tags, off, max(l.size, 8), btInit)
}

func (in *Interp) variantOffs(l *layout, vi int) []uint64 {
	if l.kind == lkSingle && vi == 0 && len(l.vl) == 0 {
		return l.offs
	}
	return l.vl[vi].offs
}

func (in *Interp) encEnumT(v Value, t *Ty, l *layout, buf, tags []byte, off uint64) {
	en := v.Enum()
	def := en.Def
	if def != t.Def {
		t = in.valueTy(v)
		l = in.layoutOf(t)
	}
	vi := en.V
	if len(def.Variants) == 0 {
		return
	}
	ftys := in.adtFieldTys(def, def.Variants[vi].Fields, t)
	var offs []uint64
	switch l.kind {
	case lkSingle:
		offs = l.offs
	case lkTagged:
		offs = l.vl[vi].offs
		putUint(buf, off+l.tagOff, l.tagSz, uint64(def.Variants[vi].Disc))
		markTag(tags, off+l.tagOff, l.tagSz, btInit)
	case lkNiche:
		offs = l.vl[vi].offs
		if vi != l.nLarge {
			x := (l.nStart + uint64(vi-l.nFirst)) & l.n.mask()
			putUint(buf, off+l.n.off, l.n.size, x)
			markTag(tags, off+l.n.off, l.n.size, btInit)
		}
	default:
		return
	}
	for i, f := range en.F {
		if i < len(offs) && i < len(ftys) {
			in.encT(f, ftys[i], buf, tags, off+offs[i])
		}
	}
}

func (in *Interp) encPtrT(v Value, t *Ty, buf, tags []byte, off uint64) {
	switch v.T {
	case VStr:
		a := in.remember(v)
		putUint(buf, off, 8, a)
		putUint(buf, off+8, 8, uint64(len(v.Str())))
		markTag(tags, off, 8, btPtr)
		markTag(tags, off+8, 8, btInit)
	case VSlice:
		a := in.remember(v)
		putUint(buf, off, 8, a)
		putUint(buf, off+8, 8, uint64(len(v.List().E)))
		markTag(tags, off, 8, btPtr)
		markTag(tags, off+8, 8, btInit)
	default:
		var a uint64
		if !(v.T == VPtr && v.Ref0Nil()) {
			a = in.remember(v)
		}
		putUint(buf, off, 8, a)
		if a == 0 || in.isDanglingRawPtr(v) {
			markTag(tags, off, 8, btInit)
		} else {
			markTag(tags, off, 8, btPtr)
		}
		if t.known() && (t.Def == refDef || t.Def == ptrDef || t.Def == boxDef) && in.unsized(t.arg(0)) {
			var extra uint64
			metaTag := btInit
			if p := v.Ref0(); p != nil {
				switch p.T {
				case VArray, VSlice, VVec:
					extra = uint64(len(p.List().E))
				case VStr, VString:
					extra = uint64(len(p.Str()))
				default:
					extra = ptrAddr(Value{T: VUnit, R: typeDefOf(*p)})
					metaTag = btVtable
				}
			}
			putUint(buf, off+8, 8, extra)
			markTag(tags, off+8, 8, metaTag)
		}
	}
}

// Ref0 is Ref for pointer-like values, returning nil for anything else.
func (v Value) Ref0() *Value {
	switch v.T {
	case VRef, VPtr:
		return pointeeOrNil(v)
	case VBox:
		return &v.R.(*Box).V
	}
	return nil
}

// dec reads a value of type t from buf at off.
func (in *Interp) dec(t *Ty, buf []byte, off uint64) Value {
	return in.decT(t, buf, nil, off)
}

func (in *Interp) decT(t *Ty, buf, tags []byte, off uint64) Value {
	if in.constCheck && t != nil && in.isUninhabitedTy(t, 0) {
		in.constUB(syntax.Pos{}, "constructing invalid value of uninhabited type `%s`", t)
	}
	if !t.known() {
		return unitV
	}
	d := t.Def
	l := in.layoutOf(t)
	switch {
	case d.IntK != IUnk:
		in.requireInit(tags, off, l.size)
		in.requireNoPtr(tags, off, l.size)
		return in.decInt(d.IntK, l.size, buf, off)
	case d.FloatK == F32:
		in.requireInit(tags, off, 4)
		in.requireNoPtr(tags, off, 4)
		return floatV(F32, float64(math.Float32frombits(uint32(getUint(buf, off, 4)))))
	case d.FloatK == F64:
		in.requireInit(tags, off, 8)
		in.requireNoPtr(tags, off, 8)
		return Value{T: VFloat, K: F64, N: getUint(buf, off, 8)}
	case d == boolDef:
		in.requireInit(tags, off, 1)
		in.requireNoPtr(tags, off, 1)
		b := getUint(buf, off, 1)
		if tags != nil && b > 1 {
			in.constValUB("constructing invalid value of type bool: encountered 0x%02x, but expected a boolean", b)
		}
		return boolV(b != 0)
	case d == charDef:
		in.requireInit(tags, off, 4)
		in.requireNoPtr(tags, off, 4)
		c := getUint(buf, off, 4)
		if tags != nil && (c > 0x10FFFF || (c >= 0xD800 && c <= 0xDFFF)) {
			in.constValUB("constructing invalid value of type char: encountered 0x%08x", c)
		}
		return charV(rune(c))
	case d == tupleDef:
		if len(t.Args) == 0 {
			return unitV
		}
		e := make([]Value, len(t.Args))
		for i, a := range t.Args {
			e[i] = in.decT(a, buf, tags, off+l.offs[i])
		}
		return tupleV(e...)
	case d == arrayDef:
		el := t.arg(0)
		elSize := in.layoutOf(el).size
		e := make([]Value, t.Len)
		for i := range e {
			e[i] = in.decT(el, buf, tags, off+uint64(i)*elSize)
		}
		v := arrayV(e)
		if isConcrete(el) {
			v.List().Elem = el
		}
		return v
	case d == refDef || d == ptrDef || d == boxDef || d == fnPtrDef:
		return in.decPtrT(t, buf, tags, off)
	case d.Kind == TDStruct:
		ftys := in.adtFieldTys(d, d.Fields, t)
		f := make([]Value, len(ftys))
		for i, ft := range ftys {
			f[i] = in.decT(ft, buf, tags, off+l.offs[i])
		}
		return Value{T: VStruct, R: &Struct{Def: d, F: f}}
	case d.Kind == TDUnion:
		n := len(d.Fields)
		f := make([]Value, n+1)
		for i := range n {
			f[i] = unionInactive
		}
		end := min(off+l.size, uint64(len(buf)))
		var ts string
		if tags != nil && off < uint64(len(tags)) {
			tend := min(off+l.size, uint64(len(tags)))
			ts = string(tags[off:tend])
		}
		f[n] = nativeV(&unionState{bytes: string(buf[off:end]), tags: ts, ty: t})
		return Value{T: VStruct, R: &Struct{Def: d, F: f}}
	case d.Kind == TDEnum:
		return in.decEnumT(t, l, buf, tags, off)
	case d.Kind == TDNative:
		return in.decNativeT(t, buf, tags, off)
	}
	return unitV
}

func (in *Interp) decInt(k IntKind, size uint64, buf []byte, off uint64) Value {
	if size >= 16 {
		raw := make([]byte, 16)
		for i := range 16 {
			if off+uint64(i) < uint64(len(buf)) {
				raw[15-i] = buf[off+uint64(i)]
			}
		}
		b := new(big.Int).SetBytes(raw)
		if k.Signed() && b.Bit(127) == 1 {
			b.Sub(b, new(big.Int).Lsh(big.NewInt(1), 128))
		}
		return bigV(k, b)
	}
	x := getUint(buf, off, size)
	if k.Signed() {
		sh := 64 - size*8
		x = uint64(int64(x<<sh) >> sh)
	}
	return Value{T: VInt, K: uint8(k), N: x}
}

func (in *Interp) decEnumT(t *Ty, l *layout, buf, tags []byte, off uint64) Value {
	def := t.Def
	if len(def.Variants) == 0 {
		return unitV
	}
	vi := 0
	var offs []uint64
	switch l.kind {
	case lkSingle:
		offs = l.offs
	case lkTagged:
		in.requireInit(tags, off+l.tagOff, l.tagSz)
		in.requireNoPtr(tags, off+l.tagOff, l.tagSz)
		tag := getUint(buf, off+l.tagOff, l.tagSz)
		m := wrapMask(l.tagSz)
		matched := false
		for i, v := range def.Variants {
			if uint64(v.Disc)&m == tag {
				vi = i
				matched = true
				break
			}
		}
		if tags != nil && !matched {
			in.constUB(syntax.Pos{}, "constructing invalid enum tag for `%s`", def.Name)
		}
		offs = l.vl[vi].offs
	case lkNiche:
		in.requireInit(tags, off+l.n.off, l.n.size)
		x := getUint(buf, off+l.n.off, l.n.size)
		vi = l.nLarge
		rel := (x - l.nStart) & l.n.mask()
		if rel < l.nCount && l.nFirst+int(rel) != l.nLarge {
			vi = l.nFirst + int(rel)
		}
		offs = l.vl[vi].offs
	}
	v := def.Variants[vi]
	ftys := in.adtFieldTys(def, v.Fields, t)
	if len(ftys) == 0 {
		return Value{T: VEnum, R: v.unit}
	}
	f := make([]Value, len(ftys))
	for i, ft := range ftys {
		f[i] = in.decT(ft, buf, tags, off+offs[i])
	}
	return Value{T: VEnum, R: &Enum{Def: def, V: vi, F: f}}
}

func (in *Interp) decNativeT(t *Ty, buf, tags []byte, off uint64) Value {
	d := t.Def
	switch d.Name {
	case "ManuallyDrop":
		return nativeV(&ManuallyDropObj{val: in.decT(t.arg(0), buf, tags, off)})
	case "MaybeUninit":
		inner := t.arg(0)
		allInit := true
		if tags != nil && inner.known() {
			sz := in.layoutOf(inner).size
			for i := uint64(0); i < sz && off+i < uint64(len(tags)); i++ {
				if tags[off+i] == btUninit {
					allInit = false
					break
				}
			}
		}
		return nativeV(&MaybeUninitObj{val: in.decT(inner, buf, nil, off), init: allInit, ty: inner})
	case "UnsafeCell":
		return nativeV(&UnsafeCellObj{val: in.decT(t.arg(0), buf, tags, off)})
	case "Cell":
		return nativeV(&CellObj{val: in.decT(t.arg(0), buf, tags, off)})
	case "NonNull":
		in.requireInit(tags, off, 8)
		if tags != nil && getUint(buf, off, 8) == 0 {
			in.constUB(syntax.Pos{}, "constructing invalid value: encountered a null NonNull pointer")
		}
		p := in.decPtrT(defTy(ptrDef, t.arg(0)), buf, tags, off)
		return nativeV(&NonNullObj{p: p})
	case "Duration":
		return mkDuration(getUint(buf, off, 8), uint32(getUint(buf, off+8, 4)))
	}
	// opaque: an id previously written by enc
	if a := getUint(buf, off, 8); a != 0 {
		if v, ok := in.g.mem.reg[a]; ok {
			return v
		}
	}
	return in.opaqueZero(t)
}

func (in *Interp) opaqueZero(t *Ty) Value {
	d := t.Def
	switch {
	case d == stringDef:
		return stringV("")
	case d == vecDef:
		return vecV(nil)
	}
	if nf := nativeAssocFn(d, "new"); nf != nil {
		return nf(in, nil, t)
	}
	if nf := nativeAssocFn(d, "default"); nf != nil {
		return nf(in, nil, t)
	}
	return unitV
}

// decPtrT reconstructs a pointer-like value from its encoded address.
func (in *Interp) decPtrT(t *Ty, buf, tags []byte, off uint64) Value {
	d := t.Def
	in.requireInit(tags, off, 8)
	a := getUint(buf, off, 8)
	extra := getUint(buf, off+8, 8)
	pointee := t.arg(0)
	if tags != nil {
		if (d == refDef || d == boxDef || d == fnPtrDef) && a == 0 {
			in.constValUB("constructing invalid value: encountered a null reference")
		}
		if (d == refDef || d == boxDef || d == ptrDef) && pointee != nil && in.unsized(pointee) {
			in.requireInit(tags, off+8, 8)
			if pointee.K == TyDyn {
				if d == refDef || d == boxDef {
					for i := uint64(0); i < 8 && off+8+i < uint64(len(tags)); i++ {
						if tags[off+8+i] != btVtable {
							in.constValUB("constructing invalid value: expected a vtable pointer")
						}
					}
				}
			} else if pointee.known() && (pointee.Def == sliceDef || pointee.Def == strDef) {
				in.requireNoPtr(tags, off+8, 8)
				if d == refDef || d == boxDef {
					var es uint64 = 1
					if pointee.Def == sliceDef && pointee.arg(0).known() {
						es = in.layoutOf(pointee.arg(0)).size
					}
					if extra > math.MaxInt64 || (es > 0 && extra > math.MaxInt64/es) {
						in.constValUB("constructing invalid value: slice is bigger than largest supported object")
					}
				}
			}
		}
	}
	orig, found := in.g.mem.reg[a]
	if a == 0 {
		switch d {
		case boxDef, refDef:
			// null references/boxes are invalid; keep a null raw pointer
		}
		return nullPtrTy(t.arg(0))
	}
	if !found {
		orig = in.danglingPtr(a, pointee)
	}
	switch d {
	case refDef:
		return in.asRefTy(orig, pointee, extra, t.Mut)
	case ptrDef:
		switch orig.T {
		case VRef:
			if in.constCheck && orig.K == 0 && !in.hasUnsafeCellVal(orig) {
				return in.immutPtrFrom(orig, pointee)
			}
			return Value{T: VPtr, R: orig.R}
		case VBox:
			return Value{T: VPtr, R: &orig.R.(*Box).V}
		case VStr, VSlice:
			cell := new(Value)
			*cell = orig
			return Value{T: VPtr, R: cell}
		}
		return orig
	case boxDef:
		switch orig.T {
		case VBox:
			inner := orig.R.(*Box).V
			if pointee.known() && pointee.Def == strDef && (inner.T == VArray || inner.T == VVec || inner.T == VSlice) {
				return boxV(in.asRefTy(sliceV(inner.List().E, false), pointee, 0, false))
			}
			return orig
		case VRef, VPtr:
			return boxV(*orig.Ref())
		}
		return boxV(orig)
	}
	return orig
}

// asRefTy converts a recorded pointer to a reference of the given pointee type.
func (in *Interp) asRefTy(orig Value, pointee *Ty, extra uint64, mut bool) Value {
	wantStr := pointee.known() && pointee.Def == strDef
	wantSlice := pointee.known() && pointee.Def == sliceDef
	switch orig.T {
	case VStr:
		if wantSlice {
			s := orig.Str()
			e := make([]Value, len(s))
			for i := range e {
				e[i] = Value{T: VInt, K: uint8(U8), N: uint64(s[i])}
			}
			return sliceV(e, mut)
		}
		return orig
	case VSlice:
		if wantStr {
			l := orig.List().E
			b := make([]byte, len(l))
			for i, x := range l {
				b[i] = byte(x.N)
			}
			return strV(string(b))
		}
		if wantSlice {
			if conv, ok := in.convertElems(orig.List().E, pointee.arg(0), mut); ok {
				return conv
			}
		}
		r := orig
		if mut {
			r.K = 1
		} else {
			r.K = 0
		}
		if pointee.known() && pointee.Def.Kind == TDStruct && len(pointee.Def.Fields) == 1 {
			// reference to an unsized newtype struct around a slice
			cell := &Value{T: VStruct, R: &Struct{Def: pointee.Def, F: []Value{r}}}
			return refV(cell, mut)
		}
		return r
	case VRef, VPtr:
		p := orig.Ref()
		if p == nil {
			return orig
		}
		if (wantSlice || wantStr) && (p.T == VArray || p.T == VVec || p.T == VSlice) {
			l := p.List()
			n := uint64(len(l.E))
			if extra != 0 && extra < n {
				n = extra
			}
			if wantSlice {
				if conv, ok := in.convertElems(l.E[:n], pointee.arg(0), mut); ok {
					return conv
				}
			}
			return sliceV(l.E[:n], mut)
		}
		if p.T == VStr || p.T == VSlice {
			return *p
		}
		if pointee.known() && !in.unsized(pointee) {
			srcTy := in.srcTy(nil, *p, 0)
			if srcTy.known() && srcTy.Def != pointee.Def && !isWrapperTy(srcTy) && !isWrapperTy(pointee) {
				srcSz := in.layoutOf(srcTy).size
				dstSz := in.layoutOf(pointee).size
				buf := make([]byte, max(srcSz, dstSz))
				in.enc(*p, srcTy, buf, 0)
				viewCell := new(Value)
				*viewCell = in.dec(pointee, buf, 0)
				ptrAlias[viewCell] = canonPlace(p)
				if mut {
					in.registerMutView(p, srcTy, viewCell, pointee)
				}
				return refV(viewCell, mut)
			}
		}
		return refV(p, mut)
	case VBox:
		return refV(&orig.R.(*Box).V, mut)
	}
	return orig
}

func (in *Interp) registerMutView(target *Value, tgtTy *Ty, view *Value, viewTy *Ty) {
	views := in.g.mem.views
	for i := 0; i < len(views); i++ {
		if views[i].target == target {
			views = append(views[:i], views[i+1:]...)
			i--
		}
	}
	in.g.mem.views = append(views, &mutView{target: target, tgtTy: tgtTy, view: view, viewTy: viewTy})
}

func (in *Interp) onAssignPlace(p *Value) {
	views := in.g.mem.views
	if len(views) == 0 {
		return
	}
	for i := 0; i < len(views); i++ {
		mv := views[i]
		if mv.target == p {
			views = append(views[:i], views[i+1:]...)
			i--
			continue
		}
		srcSz := in.layoutOf(mv.tgtTy).size
		viewSz := in.layoutOf(mv.viewTy).size
		buf := make([]byte, max(srcSz, viewSz))
		in.enc(*mv.view, mv.viewTy, buf, 0)
		*mv.target = in.dec(mv.tgtTy, buf, 0)
	}
	in.g.mem.views = views
}

// unionBytesTags returns the union's current bytes and (when withTags is set)
// parallel initialization tags.
func (in *Interp) unionBytesTags(s *Struct, hint *Ty, withTags bool) ([]byte, []byte) {
	st := unionSt(s)
	t := in.unionTy(s, st, hint)
	return in.unionBytesTyT(s, st, t, withTags)
}

func (in *Interp) unionBytesTyT(s *Struct, st *unionState, t *Ty, withTags bool) ([]byte, []byte) {
	def := s.Def
	n := len(def.Fields)
	sz := in.layoutOf(t).size
	b := make([]byte, sz)
	copy(b, st.bytes)
	var tags []byte
	if withTags {
		tags = make([]byte, sz)
		if len(st.tags) > 0 {
			copy(tags, st.tags)
		} else if len(st.bytes) > 0 {
			markTag(tags, 0, uint64(len(st.bytes)), btInit)
		}
	}
	var ftys []*Ty
	for i := range n {
		if !isInactive(s.F[i]) {
			if ftys == nil {
				ftys = in.adtFieldTys(def, def.Fields, t)
			}
			in.encT(s.F[i], ftys[i], b, tags, 0)
		}
	}
	return b, tags
}

// unionState is the byte image and declared type of a union value. It is
// immutable: updates install a new one so that copies never alias.
type unionState struct {
	bytes string
	tags  string
	ty    *Ty
}

func (*unionState) TypeName() string { return "UnionState" }

func unionSt(s *Struct) *unionState {
	n := len(s.Def.Fields)
	if len(s.F) <= n {
		s.F = append(s.F, nativeV(&unionState{}))
	}
	return s.F[n].R.(*unionState)
}

// unionTy is the union's full type: concrete arguments of the recorded or
// hinted type, completed from the live field's value.
func (in *Interp) unionTy(s *Struct, st *unionState, hint *Ty) *Ty {
	def := s.Def
	n := len(def.Fields)
	env := map[string]*Ty{}
	for _, g := range def.Generics {
		env[g] = nil
	}
	for _, src := range []*Ty{st.ty, hint} {
		if src.known() && src.Def == def {
			for i, g := range def.Generics {
				if a := src.Args; env[g] == nil && i < len(a) && a[i] != nil && (a[i].Const != nil || isConcrete(a[i])) {
					env[g] = src.Args[i]
				}
			}
		}
	}
	for i := range n {
		if !isInactive(s.F[i]) {
			in.unifyAST(def.Fields[i].Type, in.valueTy(s.F[i]), def.Mod, env)
		}
	}
	t := defTy(def)
	for _, g := range def.Generics {
		if env[g] == nil {
			t.Args = append(t.Args, inferTy)
		} else {
			t.Args = append(t.Args, env[g])
		}
	}
	return t
}

// takeFieldHint returns the expected type of the field expression at pos.
func (in *Interp) takeFieldHint(pos syntax.Pos) *Ty {
	if in.fieldWantPos == pos {
		return in.fieldWant
	}
	return nil
}

// unionField returns the place of field j, converting the live value of
// another field by reinterpreting its bytes.
func (in *Interp) unionField(s *Struct, j int) *Value { return in.unionFieldHint(s, j, nil) }

// unionFieldHint is unionField with the expected type of the read, used when
// the field's declared type still mentions unresolved generics.
func (in *Interp) unionFieldHint(s *Struct, j int, hint *Ty) *Value {
	def := s.Def
	n := len(def.Fields)
	st := unionSt(s)
	active := -1
	for i := range n {
		if !isInactive(s.F[i]) {
			active = i
			break
		}
	}
	if active == j {
		return &s.F[j]
	}
	t := in.unionTy(s, st, nil)
	b, tags := in.unionBytesTyT(s, st, t, in.constCheck)
	ftys := in.adtFieldTys(def, def.Fields, t)
	jt := ftys[j]
	if !isConcrete(jt) && isConcrete(hint) {
		jt = hint
		if need := in.layoutOf(jt).size; uint64(len(b)) < need {
			pad := make([]byte, need-uint64(len(b)))
			b = append(b, pad...)
			if tags != nil {
				tags = append(tags, make([]byte, len(pad))...)
			}
		}
	}
	s.F[n] = nativeV(&unionState{bytes: string(b), tags: string(tags), ty: t})
	s.F[j] = in.decT(jt, b, tags, 0)
	if active >= 0 {
		s.F[active] = unionInactive
	}
	return &s.F[j]
}

// zeroValue builds the all-zero-bytes value of type t (mem::zeroed).
func (in *Interp) zeroValue(t *Ty) Value {
	l := in.layoutOf(t)
	return in.dec(t, make([]byte, l.size), 0)
}

// convertElems re-reads slice elements whose representation differs from
// the element type et (e.g. a C-like enum slice viewed as integers).
func (in *Interp) convertElems(elems []Value, et *Ty, mut bool) (Value, bool) {
	if !et.known() || len(elems) == 0 || typeDefOf(elems[0]) == et.Def {
		return Value{}, false
	}
	if et.Def == tupleDef && elems[0].T == VTuple || et.Def == arrayDef && elems[0].T == VArray {
		return Value{}, false
	}
	out := make([]Value, len(elems))
	for i, e := range elems {
		src := in.srcTy(nil, e, in.layoutOf(et).size)
		buf := make([]byte, max(in.layoutOf(src).size, in.layoutOf(et).size))
		in.enc(e, src, buf, 0)
		out[i] = in.dec(et, buf, 0)
	}
	return sliceV(out, mut), true
}
