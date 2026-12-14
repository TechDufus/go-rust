package interp

import (
	"sort"
	"strings"
	"unsafe"

	"github.com/TechDufus/go-rust/syntax"
)

// std::mem, std::ptr and raw-pointer support: size_of & friends, transmute,
// zeroed, ManuallyDrop, MaybeUninit, NonNull, UnsafeCell, unions and
// pointer arithmetic over array/slice/Vec storage.

// ElemPtr is a raw pointer to element I of a list's backing storage (or to a
// single place P when L == nil), carrying optional byte offset, cast pointee
// type, and provenance metadata for const-eval UB checks.
type ElemPtr struct {
	L          *List
	P          *Value
	I          int
	ByteOff    int64
	Stride     uint64 // size_of::<T>() (at least 1), for synthetic addresses
	CastTy     *Ty
	Immut      bool
	AllocAlign uint64
	AllocSize  uint64
}

func (p *ElemPtr) place() *Value {
	if p.L == nil {
		if p.P == nil {
			panic(&RustPanic{Msg: "null pointer dereference", ConstUB: true})
		}
		if p.I != 0 || p.ByteOff != 0 {
			// Sub-word offset inside a single Value cannot produce a *Value
			// in gorust's evaluator (real OOB is checked by checkPtrAccess).
			panic(&RustPanic{Msg: "raw pointer is out of bounds of its allocation"})
		}
		return p.P
	}
	full := p.L.E[:cap(p.L.E)]
	if p.ByteOff != 0 {
		panic(&RustPanic{Msg: "raw pointer is out of bounds of its allocation"})
	}
	if p.I < 0 || p.I >= len(full) {
		panic(&RustPanic{Msg: "raw pointer is out of bounds of its allocation", ConstUB: true})
	}
	return &full[p.I]
}

func (p *ElemPtr) key() uintptr {
	if p.L == nil {
		return uintptr(int64(uintptr(unsafe.Pointer(p.P))) + p.ByteOff)
	}
	base := uintptr(unsafe.Pointer(unsafe.SliceData(p.L.E)))
	if base == 0 {
		base = uintptr(unsafe.Pointer(p.L))
	}
	return uintptr(int64(base) + int64(p.I)*int64(unsafe.Sizeof(Value{})) + p.ByteOff)
}

func (p *ElemPtr) addr() uint64 {
	if p.L == nil {
		if p.P == nil {
			return uint64(p.ByteOff)
		}
		return ptrAddr(Value{T: VPtr, R: p.P}) + uint64(p.ByteOff)
	}
	stride := p.Stride
	if stride == 0 {
		stride = 1
	}
	var key any = p.L
	if len(p.L.E) > 0 {
		key = &p.L.E[0]
	}
	base, ok := ptrIDs[key]
	if !ok {
		base = ptrNext
		ptrNext += alignUp(uint64(cap(p.L.E)+1)*stride+16, ptrAlign)
		ptrIDs[key] = base
	}
	return base + uint64(int64(p.I)*int64(stride)+p.ByteOff)
}

var (
	ptrIDs          = map[any]uint64{}
	ptrNext  uint64 = 0x5000_0000
	ptrAlign        = uint64(0x10000)
)

// NullPtr is a typed null raw pointer (`0 as *const u8`, `ptr::null::<T>()`),
// preserving its pointee type for size_of_val_raw and wrapping_offset.
type NullPtr struct {
	Elem *Ty
}

// BytePtr is a raw pointer at a byte offset within a root allocation (or a
// pure integer address when Root == nil && List == nil), viewed as pointee
// type Elem.
type BytePtr struct {
	Root    *Value // root allocation cell (mutually exclusive with List)
	List    *List  // root list allocation (for array/slice/vec byte ops)
	IntAddr uint64 // synthetic integer address when Root == nil && List == nil
	Off     int64  // signed byte offset from Root or List[0]
	Elem    *Ty    // pointee type T of *const T / *mut T
}

// ptrAddr returns a stable synthetic address for a pointer-like value.
func ptrAddr(v Value) uint64 {
	key := v.R
	switch r := key.(type) {
	case *Value:
		if r == nil {
			return 0
		}
	case *NullPtr:
		return 0
	case *ElemPtr:
		return r.addr()
	case *Callable:
		// Every use of a fn item is the same function address.
		if r.Kind == CUser {
			key = r.Fn
		}
	}
	if id, ok := ptrIDs[key]; ok {
		return id
	}
	id := ptrNext
	ptrNext += ptrAlign
	ptrIDs[key] = id
	return id
}

// ptrKey identifies the pointee of a reference or raw pointer.
func ptrKey(v Value) uintptr {
	switch r := v.R.(type) {
	case *Value:
		return uintptr(unsafe.Pointer(r))
	case *ElemPtr:
		return r.key()
	}
	return 0
}

// regAddr is ptrAddr that also records the pointer so that a cast back from
// the integer address can recover it.
func (in *Interp) regAddr(v Value) uint64 { return in.remember(v) }

func (in *Interp) takeTurbo() []*Ty {
	t := in.turbo
	in.turbo = nil
	return t
}

func (in *Interp) turboArg(i int, want *Ty, fn string) *Ty {
	t := in.takeTurbo()
	if i < len(t) && t[i] != nil && t[i].K != TyInfer {
		return t[i]
	}
	if want != nil && i == 0 {
		return want
	}
	return nil
}

func nullPtr() Value { return Value{T: VPtr, R: (*Value)(nil)} }

func nullPtrTy(elem *Ty) Value {
	if elem.known() {
		return Value{T: VPtr, R: &NullPtr{Elem: elem}}
	}
	return nullPtr()
}

func (in *Interp) elemStride(l *List) uint64 {
	var sz uint64
	if l.Elem != nil {
		sz = in.layoutOf(l.Elem).size
	} else if len(l.E) > 0 {
		sz = in.layoutOfValue(l.E[0]).size
	} else if l.Base != nil {
		return in.elemStride(l.Base)
	}
	if sz == 0 {
		sz = 1
	}
	return sz
}

func (in *Interp) elemPtr(l *List, i int) Value {
	// A pointer into a slice view points into the viewed allocation.
	root, off := l.root()
	return Value{T: VPtr, R: &ElemPtr{L: root, I: i + off, Stride: in.elemStride(l)}}
}

// listAddr is the address of the first element of l (of where it would
// be, for an empty view).
func (in *Interp) listAddr(l *List) uint64 {
	root, off := l.root()
	return (&ElemPtr{L: root, I: off, Stride: in.elemStride(l)}).addr()
}

// danglingPtr makes the pointer standing for integer address addr; its place
// holds a zero value of the pointee type (so reading a ZST works).
func (in *Interp) danglingPtr(addr uint64, elem *Ty) Value {
	var key danglingKey
	key.addr = addr
	if elem.known() {
		key.def, key.n = elem.Def, elem.Len
	}
	if p, ok := in.g.mem.dang[key]; ok {
		return p
	}
	cell := new(Value)
	if elem.known() && !in.unsized(elem) {
		*cell = in.zeroValue(elem)
	}
	p := Value{T: VPtr, R: cell}
	if in.g.mem.dang == nil {
		in.g.mem.dang = map[danglingKey]Value{}
	}
	in.g.mem.dang[key] = p
	if in.g.mem.dangAddr == nil {
		in.g.mem.dangAddr = map[*Value]uint64{}
	}
	in.g.mem.dangAddr[cell] = addr
	ptrIDs[cell] = addr
	return p
}

type danglingKey struct {
	addr uint64
	def  *TypeDef
	n    int
}

// castPtr implements `expr as *const T` / `as *mut T`.
// LazyZeroed is the placeholder returned by `mem::zeroed()` when its target
// type is only known from a later use (`let mut res = zeroed(); &mut res as *mut [T; N]`).
type LazyZeroed struct{}

func (*LazyZeroed) TypeName() string { return "LazyZeroed" }

func (in *Interp) castPtr(v Value, t *Ty) Value {
	elem := t.arg(0)
	if p := v.Ref0(); p != nil && p.T == VNative && elem.known() {
		if _, ok := p.R.(*LazyZeroed); ok {
			*p = in.zeroValue(elem)
		}
	}
	elemKnown := elem.known() && elem.Def != arrayDef && elem.Def != sliceDef && elem.Def != vecDef && elem.Def != strDef && !in.unsized(elem)
	if bp, ok := v.R.(*BytePtr); ok {
		if bp.Root == nil && bp.List == nil {
			addr := bp.IntAddr + uint64(bp.Off)
			if addr == 0 {
				return nullPtrTy(elem)
			}
			return in.danglingPtr(addr, elem)
		}
		// `&x as *const T as *const () as *const T` (rayon-core's JobRef):
		// a byte view at offset 0 cast back to its root's own type points
		// at the root again.
		if bp.Root != nil && bp.List == nil && bp.Off == 0 && elemKnown {
			if rt := in.valueTy(*bp.Root); rt.known() && rt.Def == elem.Def && tyCompatible(rt, elem) && tyCompatible(elem, rt) {
				return Value{T: VPtr, R: bp.Root}
			}
		}
		return Value{T: VPtr, R: &BytePtr{Root: bp.Root, List: bp.List, Off: bp.Off, Elem: elem}}
	}
	if _, ok := v.R.(*NullPtr); ok {
		return nullPtrTy(elem)
	}
	if ep, ok := v.R.(*ElemPtr); ok {
		if elem.known() && elem.Def == arrayDef && elem.Len > 0 {
			// `slice.as_ptr() as *const [T; N]`: an N-element view of the same
			// storage starting at the pointed-to element.
			full := ep.L.E[:cap(ep.L.E)]
			if ep.I >= 0 && ep.I+elem.Len <= len(full) {
				cell := new(Value)
				*cell = Value{T: VArray, R: &List{E: full[ep.I : ep.I+elem.Len : ep.I+elem.Len], Elem: ep.L.Elem}}
				return Value{T: VPtr, R: cell}
			}
		}
		if elemKnown {
			elSz := in.layoutOf(elem).size
			var srcEl *Ty
			if ep.L != nil {
				srcEl = ep.L.Elem
				if !srcEl.known() && ep.I >= 0 && ep.I < len(ep.L.E) {
					srcEl = in.valueTy(ep.L.E[ep.I])
				}
			}
			// A different stride, or the same size but another element type
			// (`[E]::as_ptr() as *const u8` for a repr(u8) enum E): a byte view.
			if elSz != ep.Stride || srcEl.known() && !tyCompatible(srcEl, elem) && !tyCompatible(elem, srcEl) {
				root, off := ep.L.root()
				return Value{T: VPtr, R: &BytePtr{List: root, Off: int64(ep.I+off) * int64(ep.Stride), Elem: elem}}
			}
		}
	}
	switch v.T {
	case VInt:
		if v.N == 0 {
			return nullPtrTy(elem)
		}
		if o, ok := in.g.mem.reg[v.N]; ok {
			if o.T == VRef {
				return Value{T: VPtr, R: o.R}
			}
			return o
		}
		return in.danglingPtr(v.N, elem)
	case VRef, VPtr:
		if v.T == VPtr && v.Ref0Nil() {
			return v
		}
		immut := false
		if in.constCheck && v.T == VRef && v.K == 0 && !in.hasUnsafeCellVal(v) {
			immut = true
		}
		if ep, ok := v.R.(*ElemPtr); ok && ep.Immut {
			immut = true
		}
		if p := v.Ref0(); p != nil && (p.T == VStr || p.T == VString) && elem.known() && elem.Def == intDefs[U8] {
			// `s as *const str as *const u8`: the string's bytes, as `as_ptr`.
			s := p.Str()
			e := make([]Value, len(s))
			for i := range e {
				e[i] = Value{T: VInt, K: uint8(U8), N: uint64(s[i])}
			}
			return in.elemPtr(&List{E: e, Elem: defTy(intDefs[U8])}, 0)
		}
		if p := v.Ref0(); p != nil && elem.known() && elem.Def == sliceDef && (p.T == VArray || p.T == VSlice || p.T == VVec) {
			// `*const [T] as *const [U]` keeps the length and reinterprets
			// the bytes as U elements.
			if r, ok := in.reinterpretSlice(p.List(), elem.arg(0)); ok {
				cell := new(Value)
				*cell = Value{T: VSlice, R: r}
				return Value{T: VPtr, R: cell}
			}
		}
		if p := v.Ref0(); p != nil && elem.known() && elem.Def == arrayDef && p.T == VArray && elem.Len == len(p.List().E) && in.sameElemSize(p.List(), elem.arg(0)) {
			// `&[u8; N] as *const [u8; N] as *const [E; N]` (tinystr's
			// to_ascii_byte_array): the same bytes read as E elements. Only for
			// equal element sizes: other casts keep the address (`[u16; 2]` as
			// `[u8; 2]` and back must still see the original storage).
			if r, ok := in.reinterpretSlice(p.List(), elem.arg(0)); ok {
				cell := new(Value)
				*cell = Value{T: VArray, R: r}
				return Value{T: VPtr, R: cell}
			}
		}
		if p := v.Ref0(); p != nil && (p.T == VArray || p.T == VSlice || p.T == VVec) && in.isSliceNewtype(elem) {
			// `slice as *const [U] as *const S` where `struct S([U])` (or with
			// leading PhantomData markers): S wrapping a view of the same elements.
			n := len(elem.Def.Fields)
			f := make([]Value, n)
			for i, fd := range elem.Def.Fields[:n-1] {
				f[i] = in.zeroValue(in.resolveTyIn(fd.Type, elem.Def.Mod, nil, nil))
			}
			f[n-1] = Value{T: VSlice, R: p.List()}
			cell := new(Value)
			*cell = Value{T: VStruct, R: &Struct{Def: elem.Def, F: f, Ty: elem}}
			return Value{T: VPtr, R: cell}
		}
		// `*mut MaybeUninit<T> as *mut T` points at the payload, also when T
		// is only partly known (`[_; 3]` of untyped literals).
		if p := v.Ref0(); p != nil && p.T == VNative && elem != nil && elem.Def != nil && !isNativeDef(elem, "MaybeUninit") {
			if m, ok := p.R.(*MaybeUninitObj); ok {
				mt := m.ty
				if !mt.known() || mt.Def == nil {
					mt = in.valueTy(m.val)
				}
				if mt != nil && mt.Def == elem.Def {
					return Value{T: VPtr, R: &m.val}
				}
			}
		}
		if p := v.Ref0(); p != nil && elemKnown {
			switch p.T {
			case VArray, VVec, VSlice:
				l := p.List()
				if a, ok := ptrIDs[v.R]; ok && len(l.E) > 0 {
					// An array's address is its first element's.
					if _, seen := ptrIDs[&l.E[0]]; !seen {
						ptrIDs[&l.E[0]] = a
					}
				}
				ep := in.elemPtr(l, 0)
				if in.constCheck {
					e := ep.R.(*ElemPtr)
					e.Immut = immut
					e.CastTy = elem
				}
				return ep
			case VStruct:
				s := p.Struct()
				if s.Def != elem.Def && len(s.F) == 1 && (s.F[0].T == VArray || s.F[0].T == VSlice || s.F[0].T == VVec) {
					l := s.F[0].List()
					if (l.Elem.known() && l.Elem.Def == elem.Def) || (len(l.E) > 0 && typeDefOf(l.E[0]) == elem.Def) {
						return in.elemPtr(l, 0)
					}
				}
			}
			if !in.constCheck {
				pt := in.valueTy(*p)
				if isConcrete(elem) && pt.known() && (isConcrete(pt) || pt.Def == ptrDef || pt.Def == refDef) && !(pt.Def == elem.Def && tyCompatible(pt, elem) && tyCompatible(elem, pt)) {
					if a, dangling := in.g.mem.dangAddr[p]; dangling {
						return in.danglingPtr(a, elem)
					}
					if loc, hasLoc := in.g.mem.placeLoc[p]; hasLoc {
						return Value{T: VPtr, R: &BytePtr{Root: loc.root, List: loc.list, Off: loc.byteOff, Elem: elem}}
					}
					return Value{T: VPtr, R: &BytePtr{Root: p, Off: 0, Elem: elem}}
				}
			}
		}
		if in.constCheck {
			if ep, ok := v.R.(*ElemPtr); ok {
				cp := *ep
				cp.Immut = immut
				if elem.known() {
					cp.CastTy = elem
				}
				return Value{T: VPtr, R: &cp}
			}
			if p, ok := v.R.(*Value); ok && p != nil && (immut || elem.known()) {
				pl := in.layoutOfValue(*p)
				return Value{T: VPtr, R: &ElemPtr{
					P: p, Stride: max(pl.size, 1), CastTy: elem, Immut: immut,
					AllocAlign: pl.align, AllocSize: pl.size,
				}}
			}
		}
		if v.T == VRef {
			return Value{T: VPtr, R: v.R}
		}
		return v
	case VSlice:
		if elemKnown {
			return in.elemPtr(v.List(), 0)
		}
		if elem.known() && elem.Def == sliceDef {
			// `&x[..] as *const [T]`: a (fat) raw pointer to the slice, so
			// impls on `*const [T]` and pointer comparison apply.
			l := v.List()
			if r, ok := in.reinterpretSlice(l, elem.arg(0)); ok {
				l = r
			}
			cell := new(Value)
			*cell = Value{T: VSlice, K: v.K, R: l}
			return Value{T: VPtr, R: cell}
		}
	case VStr:
		if elemKnown {
			return in.elemPtr(in.strBytes(v.Str()), 0)
		}
	}
	return v
}

// isSliceNewtype reports whether t is a struct whose last field is an
// unsized slice and whose other fields are zero-sized markers
// (`#[repr(transparent)] struct S([U]);`, `struct S<T> { m: PhantomData<T>, b: [u8] }`).
func (in *Interp) isSliceNewtype(t *Ty) bool {
	if !t.known() || t.Def.Kind != TDStruct || len(t.Def.Fields) == 0 {
		return false
	}
	n := len(t.Def.Fields)
	for _, f := range t.Def.Fields[:n-1] {
		switch ft := f.Type.(type) {
		case *syntax.TupleType:
			if len(ft.Elems) != 0 {
				return false
			}
		case *syntax.PathType:
			if ft.Path == nil || len(ft.Path.Segments) == 0 || ft.Path.Segments[len(ft.Path.Segments)-1].Name != "PhantomData" {
				return false
			}
		default:
			return false
		}
	}
	_, isSlice := t.Def.Fields[n-1].Type.(*syntax.SliceType)
	return isSlice
}

// reinterpretSlice views l's elements as len(l) elements of type u, through
// their byte encoding, when u differs from l's element type.
func (in *Interp) reinterpretSlice(l *List, u *Ty) (*List, bool) {
	if !u.known() || len(l.E) == 0 {
		return nil, false
	}
	src := l.Elem
	if !src.known() {
		src = in.valueTy(l.E[0])
	}
	if !src.known() {
		return nil, false
	}
	ss, us := in.layoutOf(src).size, in.layoutOf(u).size
	if ss == us && tyCompatible(src, u) && tyCompatible(u, src) {
		return nil, false
	}
	n := uint64(len(l.E))
	buf := make([]byte, max(n*ss, n*us))
	for i, x := range l.E {
		in.enc(x, src, buf, uint64(i)*ss)
	}
	out := make([]Value, n)
	for i := range out {
		out[i] = in.dec(u, buf, uint64(i)*us)
	}
	// The view is the same memory: same address and identity as the source.
	ptrIDs[&out[0]] = ptrAddr(Value{T: VPtr, R: &l.E[0]})
	ptrAlias[&out[0]] = canonPlace(&l.E[0])
	return &List{E: out, Elem: u}, true
}

// sameElemSize reports whether l's elements and u have the same size.
func (in *Interp) sameElemSize(l *List, u *Ty) bool {
	src := l.Elem
	if !src.known() && len(l.E) > 0 {
		src = in.valueTy(l.E[0])
	}
	return src.known() && u.known() && in.layoutOf(src).size == in.layoutOf(u).size
}

// reshapeArray re-reads the bytes of l as the array type t (`[E; N]`) when
// both occupy the same number of bytes and differ in element shape.
func (in *Interp) reshapeArray(l *List, t *Ty) (*List, bool) {
	if !t.known() || t.Def != arrayDef || len(l.E) == 0 || in.sameElemSize(l, t.arg(0)) {
		return nil, false
	}
	src := l.Elem
	if !src.known() {
		src = in.valueTy(l.E[0])
	}
	u := t.arg(0)
	if !src.known() || !u.known() {
		return nil, false
	}
	ss, us := in.layoutOf(src).size, in.layoutOf(u).size
	if ss*uint64(len(l.E)) != us*uint64(t.Len) {
		return nil, false
	}
	buf := make([]byte, ss*uint64(len(l.E)))
	for i, x := range l.E {
		in.enc(x, src, buf, uint64(i)*ss)
	}
	out := make([]Value, t.Len)
	for i := range out {
		out[i] = in.dec(u, buf, uint64(i)*us)
	}
	return &List{E: out, Elem: u}, true
}

// ptrAlias maps the first element of a reinterpreted view to the place it
// views, so pointers to either compare equal.
var ptrAlias = map[*Value]*Value{}

func canonPlace(p *Value) *Value {
	if a, ok := ptrAlias[p]; ok {
		return a
	}
	return p
}

// strBytes is the u8 view of a string's data, one per backing allocation so
// that pointers into the same str compare and print equal: a substring
// (`&t[1..]`, `chars.as_str()`) is a view into its parent's bytes when the
// parent's were taken first (icu_normalizer compares `s.as_ptr()` of
// pass-through slices with the input's).
func (in *Interp) strBytes(s string) *List {
	type strKey struct {
		p *byte
		n int
	}
	k := strKey{unsafe.StringData(s), len(s)}
	if l, ok := in.g.mem.strs[k]; ok {
		return l
	}
	if len(s) > 0 {
		p := uintptr(unsafe.Pointer(unsafe.StringData(s)))
		rs := in.g.mem.strRanges
		// The last range starting at or below p.
		i := sort.Search(len(rs), func(i int) bool { return rs[i].base > p }) - 1
		for ; i >= 0; i-- {
			r := rs[i]
			if p+uintptr(len(s)) <= r.base+uintptr(len(r.l.E)) {
				off := int(p - r.base)
				cell := new(Value)
				*cell = sliceV(r.l.E[off:off+len(s)], false)
				sub := cell.List()
				sub.Base, sub.Off, sub.Elem = r.l, off, r.l.Elem
				in.g.mem.strs[k] = sub
				return sub
			}
			if r.base+uintptr(len(r.l.E)) <= p {
				break
			}
		}
	}
	e := make([]Value, len(s))
	for i := range e {
		e[i] = Value{T: VInt, K: uint8(U8), N: uint64(s[i])}
	}
	l := &List{E: e, Elem: defTy(intDefs[U8])}
	if in.g.mem.strs == nil {
		in.g.mem.strs = map[any]*List{}
	}
	in.g.mem.strs[k] = l
	if len(s) > 0 {
		p := uintptr(unsafe.Pointer(unsafe.StringData(s)))
		end := p + uintptr(len(s))
		// Views made earlier for substrings of s (a slice's pointer taken
		// before its parent's) become views into s's bytes, so pointers
		// already handed out compare equal to ones into s.
		kept := in.g.mem.strRanges[:0]
		for _, r := range in.g.mem.strRanges {
			if r.base >= p && r.base+uintptr(len(r.l.E)) <= end {
				off := int(r.base - p)
				r.l.E = e[off : off+len(r.l.E) : off+len(r.l.E)]
				r.l.Base, r.l.Off = l, off
				continue
			}
			kept = append(kept, r)
		}
		rs := kept
		i := sort.Search(len(rs), func(i int) bool { return rs[i].base > p })
		rs = append(rs, strAlloc{})
		copy(rs[i+1:], rs[i:])
		rs[i] = strAlloc{base: p, l: l, s: s}
		in.g.mem.strRanges = rs
	}
	return l
}

// strAlloc is a string allocation whose u8 view strBytes made; s keeps the
// allocation alive, so its address is never reused for other data.
type strAlloc struct {
	base uintptr
	l    *List
	s    string
}

// Ref0Nil reports a null raw pointer.
func (v Value) Ref0Nil() bool {
	switch r := v.R.(type) {
	case *Value:
		return r == nil
	case *NullPtr:
		return true
	case *BytePtr:
		return r.Root == nil && r.List == nil && r.IntAddr == 0 && r.Off == 0
	}
	return false
}

// ---------------------------------------------------------------------------
// Native wrapper types

type ManuallyDropObj struct{ val Value }

func (*ManuallyDropObj) TypeName() string     { return "ManuallyDrop" }
func (m *ManuallyDropObj) derefPlace() *Value { return &m.val }
func (m *ManuallyDropObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	debugStructLike(in, sb, st, pos, "ManuallyDrop", []string{"value"}, []Value{m.val})
}
func (m *ManuallyDropObj) clone(in *Interp, pos syntax.Pos) Value {
	return nativeV(&ManuallyDropObj{val: in.cloneValue(m.val, pos)})
}
func (m *ManuallyDropObj) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(other).R.(*ManuallyDropObj)
	if !ok {
		return false, false
	}
	return in.valEq(m.val, o.val, pos), true
}
func (m *ManuallyDropObj) cmp(in *Interp, other Value, pos syntax.Pos) (int, bool) {
	o, ok := unwrapRefs(other).R.(*ManuallyDropObj)
	if !ok {
		return 0, false
	}
	return in.valCmp(m.val, o.val, pos)
}
func (m *ManuallyDropObj) coerceElems(in *Interp, t *Ty) {
	if t.known() && len(t.Args) > 0 {
		m.val = in.coerce(m.val, t.Args[0])
	}
}
func (m *ManuallyDropObj) valueTy(in *Interp) *Ty {
	return defTy(nativeDefs["ManuallyDrop"], in.valueTy(m.val))
}

type MaybeUninitObj struct {
	val  Value
	init bool
	ty   *Ty
}

func (*MaybeUninitObj) TypeName() string { return "MaybeUninit" }
func (m *MaybeUninitObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("core::mem::maybe_uninit::MaybeUninit<" + in.valueTy(m.val).String() + ">")
}
func (m *MaybeUninitObj) clone(in *Interp, pos syntax.Pos) Value {
	return nativeV(&MaybeUninitObj{val: in.cloneValue(m.val, pos), init: m.init, ty: m.ty})
}
func (m *MaybeUninitObj) valueTy(in *Interp) *Ty {
	if m.ty.known() {
		return defTy(nativeDefs["MaybeUninit"], m.ty)
	}
	return defTy(nativeDefs["MaybeUninit"], in.valueTy(m.val))
}

type UnsafeCellObj struct{ val Value }

func (*UnsafeCellObj) TypeName() string { return "UnsafeCell" }
func (c *UnsafeCellObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("UnsafeCell { .. }")
}
func (c *UnsafeCellObj) clone(in *Interp, pos syntax.Pos) Value {
	return nativeV(&UnsafeCellObj{val: in.cloneValue(c.val, pos)})
}
func (c *UnsafeCellObj) coerceElems(in *Interp, t *Ty) {
	if t.known() && len(t.Args) > 0 {
		c.val = in.coerce(c.val, t.Args[0])
	}
}
func (c *UnsafeCellObj) valueTy(in *Interp) *Ty {
	return defTy(nativeDefs["UnsafeCell"], in.valueTy(c.val))
}
func (c *UnsafeCellObj) needsDrop(in *Interp, depth int) bool { return in.needsDrop(c.val, depth+1) }
func (c *UnsafeCellObj) drop(in *Interp)                      { in.dropValue(c.val) }

// NonNullObj is NonNull<T>; p is a raw pointer value.
type NonNullObj struct{ p Value }

func (*NonNullObj) TypeName() string { return "NonNull" }
func (n *NonNullObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("0x" + strconvHex(ptrAddr(n.p)))
}
func (n *NonNullObj) clone(in *Interp, pos syntax.Pos) Value { return nativeV(n) }
func (n *NonNullObj) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(other).R.(*NonNullObj)
	if !ok {
		return false, false
	}
	return ptrKey(n.p) == ptrKey(o.p), true
}
func (n *NonNullObj) cmp(in *Interp, other Value, pos syntax.Pos) (int, bool) {
	o, ok := unwrapRefs(other).R.(*NonNullObj)
	if !ok {
		return 0, false
	}
	return cmpU64(ptrAddr(n.p), ptrAddr(o.p)), true
}
func (n *NonNullObj) hashKey(in *Interp, sb *strings.Builder) {
	sb.WriteString("p" + itoa(int(ptrAddr(n.p))))
}
func (n *NonNullObj) valueTy(in *Interp) *Ty {
	// The raw pointer's typing also covers element pointers past the last
	// item (`as_mut_ptr().add(len)`), typed by their list's element type.
	t := inferTy
	if pt := in.valueTy(n.p); pt.known() && pt.Def == ptrDef && len(pt.Args) > 0 && pt.Args[0] != nil {
		t = pt.Args[0]
	}
	return defTy(nativeDefs["NonNull"], t)
}

func strconvHex(x uint64) string {
	const digits = "0123456789abcdef"
	if x == 0 {
		return "0"
	}
	var b [16]byte
	i := len(b)
	for x > 0 {
		i--
		b[i] = digits[x&15]
		x >>= 4
	}
	return string(b[i:])
}

// Discriminant equality, hashing and formatting.
func (d *Discriminant) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(other).R.(*Discriminant)
	if !ok {
		return false, false
	}
	return d.def == o.def && d.idx == o.idx, true
}
func (d *Discriminant) hashKey(in *Interp, sb *strings.Builder) {
	sb.WriteString("disc" + itoa(d.idx))
}
func (d *Discriminant) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	var disc int64
	if d.def != nil && d.idx < len(d.def.Variants) {
		disc = d.def.Variants[d.idx].Disc
	}
	sb.WriteString("Discriminant(" + itoa(int(disc)) + ")")
}

// ---------------------------------------------------------------------------
// Helpers

func (in *Interp) ptrPlace(p Value, pos syntax.Pos) *Value {
	return in.ptrPlaceMode(p, pos, false, true)
}

func (in *Interp) ptrPlaceMode(p Value, pos syntax.Pos, write, aligned bool) *Value {
	if p.T == VRef || p.T == VPtr {
		if in.constCheck {
			in.checkPtrAccess(p, pos, write, aligned, true)
		}
		if p.Ref0Nil() {
			in.panicf(pos, "null pointer dereference")
		}
		return p.Ref()
	}
	if p.T == VNative {
		if nn, ok := p.R.(*NonNullObj); ok {
			return in.ptrPlaceMode(nn.p, pos, write, aligned)
		}
	}
	return in.derefPlace(p, pos)
}

func (in *Interp) hasUnsafeCellVal(v Value) bool {
	p := pointeeOrNil(v)
	if p == nil {
		return false
	}
	return containsUnsafeCell(*p, 0)
}

func containsUnsafeCell(v Value, depth int) bool {
	if depth > 8 {
		return false
	}
	switch v.T {
	case VNative:
		switch v.R.(type) {
		case *UnsafeCellObj, *CellObj, *RefCellObj, *OnceObj, *LazyObj:
			return true
		case *ManuallyDropObj:
			return containsUnsafeCell(v.R.(*ManuallyDropObj).val, depth+1)
		case *MaybeUninitObj:
			return containsUnsafeCell(v.R.(*MaybeUninitObj).val, depth+1)
		}
	case VStruct:
		for _, f := range v.Struct().F {
			if containsUnsafeCell(f, depth+1) {
				return true
			}
		}
	case VEnum:
		for _, f := range v.Enum().F {
			if containsUnsafeCell(f, depth+1) {
				return true
			}
		}
	case VTuple, VArray:
		for _, e := range v.List().E {
			if containsUnsafeCell(e, depth+1) {
				return true
			}
		}
	}
	return false
}

func (in *Interp) immutPtrFrom(v Value, pointee *Ty) Value {
	if ep, ok := v.R.(*ElemPtr); ok {
		cp := *ep
		cp.Immut = true
		if pointee.known() {
			cp.CastTy = pointee
		}
		return Value{T: VPtr, R: &cp}
	}
	if p, ok := v.R.(*Value); ok && p != nil {
		pl := in.layoutOfValue(*p)
		return Value{T: VPtr, R: &ElemPtr{
			P: p, Stride: max(pl.size, 1), CastTy: pointee, Immut: true,
			AllocAlign: pl.align, AllocSize: pl.size,
		}}
	}
	return Value{T: VPtr, R: v.R}
}

func (in *Interp) elemPtrBounds(ep *ElemPtr) (allocAlign, allocSize uint64, byteOff int64) {
	if ep.L != nil {
		var el *layout
		if ep.L.Elem.known() {
			el = in.layoutOf(ep.L.Elem)
		} else if len(ep.L.E) > 0 {
			el = in.layoutOfValue(ep.L.E[0])
		} else {
			el = &layout{size: ep.Stride, align: 1}
		}
		allocAlign = max(el.align, 1)
		allocSize = uint64(cap(ep.L.E)) * el.size
		if ep.AllocAlign > 0 {
			allocAlign = ep.AllocAlign
		}
		if ep.AllocSize > 0 {
			allocSize = ep.AllocSize
		}
		stride := ep.Stride
		if stride == 0 {
			stride = max(el.size, 1)
		}
		byteOff = int64(ep.I)*int64(stride) + ep.ByteOff
		return
	}
	if ep.P != nil {
		pl := in.layoutOfValue(*ep.P)
		allocAlign = max(pl.align, 1)
		allocSize = pl.size
		if ep.AllocAlign > 0 {
			allocAlign = ep.AllocAlign
		}
		if ep.AllocSize > 0 {
			allocSize = ep.AllocSize
		}
		byteOff = int64(ep.I)*int64(ep.Stride) + ep.ByteOff
		return
	}
	return 1, 0, ep.ByteOff
}

func effectiveAlign(allocAlign uint64, byteOff int64) uint64 {
	if byteOff == 0 {
		return max(allocAlign, 1)
	}
	u := uint64(byteOff)
	if byteOff < 0 {
		u = uint64(-byteOff)
	}
	a := u & -u // largest power of 2 dividing byteOff
	if allocAlign > 0 && allocAlign < a {
		return allocAlign
	}
	return max(a, 1)
}

func (in *Interp) checkStaticWrite(p *Value, pos syntax.Pos) {
	if p == nil {
		return
	}
	if sc := in.staticCells[p]; sc != nil {
		if sc == in.initStatic {
			in.constUB(pos, "encountered static that tried to access itself during initialization")
		}
		in.constUB(pos, "modifying a static's initial value from another static's initializer")
	}
}

func (in *Interp) checkPtrAccess(v Value, pos syntax.Pos, write, aligned, accessMem bool) {
	if v.T == VPtr && v.Ref0Nil() {
		in.constUB(pos, "memory access failed: null pointer dereference")
	}
	ep, isEP := v.R.(*ElemPtr)
	var allocAlign, allocSize uint64
	var byteOff int64
	if isEP {
		if write && ep.Immut {
			in.constUB(pos, "writing through a pointer that was derived from a shared (immutable) reference")
		}
		allocAlign, allocSize, byteOff = in.elemPtrBounds(ep)
		if ep.CastTy.known() {
			req := in.layoutOf(ep.CastTy)
			if aligned && req.align > 1 && (allocAlign < req.align || byteOff%int64(req.align) != 0) {
				in.constUB(pos, "accessing memory based on pointer with alignment %d, but alignment %d is required", effectiveAlign(allocAlign, byteOff), req.align)
			}
			if req.size > 0 && allocSize > 0 && (byteOff < 0 || uint64(byteOff)+req.size > allocSize) {
				in.constUB(pos, "memory access failed: out of bounds of allocation")
			}
		} else if ep.ByteOff != 0 {
			reqAlign := allocAlign
			if ep.L != nil && ep.L.Elem.known() {
				reqAlign = in.layoutOf(ep.L.Elem).align
			}
			if aligned && reqAlign > 1 && byteOff%int64(reqAlign) != 0 {
				in.constUB(pos, "accessing memory based on pointer with alignment %d, but alignment %d is required", effectiveAlign(allocAlign, byteOff), reqAlign)
			}
			if allocSize > 0 && (byteOff < 0 || uint64(byteOff)+ep.Stride > allocSize) {
				in.constUB(pos, "memory access failed: out of bounds of allocation")
			}
		}
	}
	p := pointeeOrNil(v)
	if p == nil {
		if isEP && (allocSize == 0 || byteOff < 0 || uint64(byteOff) >= allocSize) {
			in.constUB(pos, "memory access failed: raw pointer is out of bounds of its allocation")
		}
		return
	}
	if accessMem {
		if name, ok := in.externCells[p]; ok {
			in.constUB(pos, "cannot access extern static `%s`", name)
		}
		if in.freedCells[p] {
			in.constUB(pos, "memory access failed: allocation has been freed, so this pointer is dangling")
		}
		if addr, dang := in.g.mem.dangAddr[p]; dang {
			sz := in.layoutOfValue(*p).size
			if isEP && ep.CastTy.known() {
				sz = in.layoutOf(ep.CastTy).size
			}
			if sz > 0 {
				in.constUB(pos, "memory access failed: attempting to access %d bytes, but got 0x%x which is a dangling pointer", sz, addr)
			}
		}
		if sc := in.staticCells[p]; sc != nil {
			if sc == in.initStatic {
				in.constUB(pos, "encountered static that tried to access itself during initialization")
			}
			if write {
				in.constUB(pos, "modifying a static's initial value from another static's initializer")
			}
			if !in.constInStatic && sc.Mut {
				in.constUB(pos, "constant accesses mutable global memory")
			}
		}
	}
	if accessMem && !write && isEP && ep.CastTy.known() {
		switch ep.CastTy.Def {
		case boolDef:
			if p.T == VInt && p.N > 1 {
				in.constUB(pos, "interpreting an invalid 8-bit value as a bool: 0x%02x", p.N)
			}
		case charDef:
			if p.T == VInt && (p.N > 0x10FFFF || (p.N >= 0xD800 && p.N <= 0xDFFF)) {
				in.constUB(pos, "interpreting an invalid value as a char: 0x%08x", p.N)
			}
		}
	}
}

// pointee returns the value a reference/pointer argument points to (the
// value itself for unsized str and slice references).
func (in *Interp) pointee(v Value) Value {
	switch v.T {
	case VRef, VPtr:
		if v.Ref0Nil() {
			return unitV
		}
		if bp, ok := v.R.(*BytePtr); ok {
			if bp.Root != nil && bp.Off == 0 {
				return *bp.Root
			}
			return in.readBytePtr(bp, syntax.Pos{})
		}
		return *v.Ref()
	case VBox:
		return v.R.(*Box).V
	}
	return v
}

func refOfPlace(p *Value, mut bool) Value {
	if p.T == VSlice || p.T == VStr {
		r := *p
		if p.T == VSlice {
			if mut {
				r.K = 1
			} else {
				r.K = 0
			}
		}
		return r
	}
	return refV(p, mut)
}

// ptrOrigin extracts the allocation origin, byte offset, and pointee type of a
// pointer-like value for pointer arithmetic and offset_from.
func (in *Interp) ptrOrigin(p Value) (root *Value, list *List, intAddr uint64, byteOff int64, elemTy *Ty, ok bool) {
	switch r := p.R.(type) {
	case *BytePtr:
		return r.Root, r.List, r.IntAddr, r.Off, r.Elem, true
	case *ElemPtr:
		if r.L == nil {
			if r.P != nil {
				return r.P, nil, 0, r.ByteOff, r.CastTy, true
			}
			return nil, nil, 0, 0, nil, false
		}
		rt, off := r.L.root()
		et := r.L.Elem
		if !et.known() && len(r.L.E) > 0 {
			et = in.valueTy(r.L.E[0])
		}
		stride := int64(r.Stride)
		if et.known() && in.layoutOf(et).size == 0 {
			stride = 0
		}
		return nil, rt, 0, int64(r.I+off) * stride, et, true
	case *NullPtr:
		return nil, nil, 0, 0, r.Elem, true
	case *Value:
		if r == nil {
			return nil, nil, 0, 0, nil, true
		}
		if a, dangling := in.g.mem.dangAddr[r]; dangling {
			return nil, nil, a, 0, in.valueTy(*r), true
		}
		if loc, hasLoc := in.g.mem.placeLoc[r]; hasLoc {
			return loc.root, loc.list, 0, loc.byteOff, in.valueTy(*r), true
		}
		return r, nil, 0, 0, in.valueTy(*r), true
	}
	return nil, nil, 0, 0, nil, false
}

func ptrAdd(in *Interp, p Value, n int64, pos syntax.Pos) Value {
	return ptrAddMode(in, p, n, pos, false)
}

func ptrAddMode(in *Interp, p Value, n int64, pos syntax.Pos, wrapping bool) Value {
	if n == 0 {
		return p
	}
	if r, ok := p.R.(*ElemPtr); ok {
		if r.L == nil {
			cp := *r
			stride := cp.Stride
			if cp.CastTy.known() {
				stride = in.layoutOf(cp.CastTy).size
			}
			cp.ByteOff += n * int64(stride)
			return Value{T: VPtr, R: &cp}
		}
		stride := r.Stride
		if stride == 0 {
			stride = 1
		}
		if et := r.L.Elem; et.known() && in.layoutOf(et).size == 0 {
			return p
		}
		delta := int64(uint64(n) * stride)
		if delta%int64(stride) == 0 {
			cp := *r
			cp.I += int(delta / int64(stride))
			return Value{T: VPtr, R: &cp}
		}
	}
	if r, ok := p.R.(*Value); ok {
		if r == nil {
			if wrapping {
				addr := uint64(n)
				if addr == 0 {
					return nullPtr()
				}
				return in.danglingPtr(addr, nil)
			}
			if in.constCheck {
				in.panicf(pos, "arithmetic on a null pointer")
			}
		} else {
			if r.T == VArray || r.T == VVec || r.T == VSlice {
				l := r.List()
				if len(l.E) > 0 {
					return in.elemPtr(l, int(n))
				}
			}
			if in.constCheck {
				if addr, dang := in.g.mem.dangAddr[r]; dang {
					sz := max(in.layoutOfValue(*r).size, 1)
					na := addr + uint64(n*int64(sz))
					if na == 0 {
						return nullPtr()
					}
					return in.danglingPtr(na, in.valueTy(*r))
				}
				pl := in.layoutOfValue(*r)
				return Value{T: VPtr, R: &ElemPtr{
					P: r, ByteOff: n * int64(pl.size), Stride: max(pl.size, 1),
					AllocAlign: pl.align, AllocSize: pl.size,
				}}
			}
		}
	}
	root, list, intAddr, byteOff, elemTy, ok := in.ptrOrigin(p)
	if !ok {
		in.panicf(pos, "pointer arithmetic on a pointer that does not point into an array")
		return p
	}
	var elemSize uint64
	if elemTy.known() {
		elemSize = in.layoutOf(elemTy).size
	} else if root != nil {
		elemSize = in.layoutOfValue(*root).size
	}
	if root == nil && list == nil {
		newAddr := intAddr + uint64(n)*elemSize
		if newAddr == 0 {
			return nullPtrTy(elemTy)
		}
		return in.danglingPtr(newAddr, elemTy)
	}
	newOff := int64(uint64(byteOff) + uint64(n)*elemSize)
	return Value{T: VPtr, R: &BytePtr{Root: root, List: list, Off: newOff, Elem: elemTy}}
}

// ptrByteAdd offsets pointer p by n bytes. A pointer to a zero-sized value
// (or a dangling one) moves to the dangling address n bytes on; one into an
// array moves by whole elements (or records a sub-element ByteOff in constCheck).
func ptrByteAdd(in *Interp, p Value, n int64, pos syntax.Pos) Value {
	if n == 0 {
		return p
	}
	if bp, ok := p.R.(*BytePtr); ok {
		if bp.Root == nil && bp.List == nil {
			return in.danglingPtr(bp.IntAddr+uint64(bp.Off)+uint64(n), bp.Elem)
		}
		if bp.Root != nil {
			if _, zst := in.zstAddr(Value{T: VPtr, R: bp.Root}); zst {
				return in.danglingPtr(in.addrOf(p)+uint64(n), bp.Elem)
			}
		}
		return Value{T: VPtr, R: &BytePtr{Root: bp.Root, List: bp.List, Off: int64(uint64(bp.Off) + uint64(n)), Elem: bp.Elem}}
	}
	if r, ok := p.R.(*Value); ok {
		if r == nil {
			if n == 0 {
				return nullPtr()
			}
			return in.danglingPtr(uint64(n), nil)
		}
		_, dangling := in.g.mem.dangAddr[r]
		if _, zst := in.zstAddr(p); zst || dangling {
			na := in.addrOf(p) + uint64(n)
			if na == 0 {
				return nullPtr()
			}
			return in.danglingPtr(na, in.valueTy(*r))
		}
		if in.constCheck {
			pl := in.layoutOfValue(*r)
			return Value{T: VPtr, R: &ElemPtr{
				P: r, ByteOff: n, Stride: max(pl.size, 1),
				AllocAlign: pl.align, AllocSize: pl.size,
			}}
		}
	}
	if r, ok := p.R.(*ElemPtr); ok {
		if r.L == nil {
			cp := *r
			cp.ByteOff += n
			return Value{T: VPtr, R: &cp}
		}
		if r.Stride > 1 && n%int64(r.Stride) != 0 {
			if in.constCheck {
				cp := *r
				cp.ByteOff += n
				return Value{T: VPtr, R: &cp}
			}
			in.panicf(pos, "byte offset %d is not a multiple of the element size %d", n, r.Stride)
		}
		if r.Stride > 1 {
			n /= int64(r.Stride)
		}
		return ptrAdd(in, p, n, pos)
	}
	return ptrAdd(in, p, n, pos)
}

// ptrSlice returns the n elements starting at pointer p.
func (in *Interp) ptrSlice(p Value, n int, pos syntax.Pos) []Value {
	return in.ptrSliceMode(p, n, pos, false)
}

func (in *Interp) ptrSliceMode(p Value, n int, pos syntax.Pos, write bool) []Value {
	if in.constCheck {
		if ep, ok := p.R.(*ElemPtr); ok {
			if write && ep.Immut {
				in.constUB(pos, "writing through a pointer that was derived from a shared (immutable) reference")
			}
			if ep.CastTy.known() {
				req := in.layoutOf(ep.CastTy)
				allocAlign, _, byteOff := in.elemPtrBounds(ep)
				if req.align > 1 && (allocAlign < req.align || byteOff%int64(req.align) != 0) {
					in.constUB(pos, "accessing memory with alignment %d, but alignment %d is required", effectiveAlign(allocAlign, byteOff), req.align)
				}
			}
		}
		if q := pointeeOrNil(p); q != nil {
			if sc := in.staticCells[q]; sc != nil {
				if sc == in.initStatic {
					in.constUB(pos, "encountered static that tried to access itself during initialization")
				}
				if write {
					in.constUB(pos, "modifying a static's initial value from another static's initializer")
				}
				if !in.constInStatic && sc.Mut {
					in.constUB(pos, "constant accesses mutable global memory")
				}
			}
		}
	}
	if n == 0 && p.T == VPtr && p.Ref0Nil() {
		return nil
	}
	switch r := p.R.(type) {
	case *ElemPtr:
		if r.L == nil {
			if r.P != nil && r.I == 0 && r.ByteOff == 0 && n <= 1 {
				return unsafe.Slice(r.P, 1)[:n]
			}
			in.panicf(pos, "slice out of bounds of its allocation")
		}
		full := r.L.E[:cap(r.L.E)]
		if r.I < 0 || r.I+n > len(full) {
			in.panicf(pos, "slice out of bounds of its allocation")
		}
		return full[r.I : r.I+n]
	case *Value:
		if r == nil {
			in.panicf(pos, "null pointer dereference")
		}
		if r.T == VArray || r.T == VVec || r.T == VSlice {
			l := r.List()
			if n <= len(l.E) {
				return l.E[:n]
			}
		}
		if n <= 1 {
			return unsafe.Slice(r, 1)[:n]
		}
	case *BytePtr:
		if !write && r.Elem.known() {
			// A byte view of differently typed storage (`[E]::as_ptr() as
			// *const u8` with E a repr(u8) enum): decode n elements.
			sz := int64(in.layoutOf(r.Elem).size)
			out := make([]Value, n)
			for i := range out {
				q := *r
				q.Off += int64(i) * sz
				out[i] = in.readBytePtr(&q, pos)
			}
			return out
		}
	}
	in.panicf(pos, "pointer does not point to %d contiguous elements", n)
	return nil
}

func unwrapNonNull(v Value) Value {
	if v.T == VNative {
		if nn, ok := v.R.(*NonNullObj); ok {
			return nn.p
		}
	}
	return v
}

func (in *Interp) tyNeedsDrop(t *Ty, depth int) bool {
	if t == nil || depth > 16 {
		return false
	}
	switch t.K {
	case TyDyn:
		return true
	case TyDef:
	default:
		return false
	}
	d := t.Def
	switch {
	case d.IntK != IUnk, d.FloatK != 0, d == boolDef, d == charDef, d == strDef, d == refDef, d == ptrDef, d == fnPtrDef:
		return false
	case d == tupleDef:
		for _, a := range t.Args {
			if in.tyNeedsDrop(a, depth+1) {
				return true
			}
		}
		return false
	case d == arrayDef:
		return t.Len > 0 && in.tyNeedsDrop(t.arg(0), depth+1)
	case d == sliceDef:
		return in.tyNeedsDrop(t.arg(0), depth+1)
	case d == boxDef:
		return true
	}
	switch d.Kind {
	case TDNative:
		switch d.Name {
		case "ManuallyDrop", "MaybeUninit", "NonNull", "PhantomData", "Wrapping", "Saturating", "Duration", "Instant",
			"SystemTime", "TypeId", "Mutex", "RwLock", "Pin":
			return false
		case "Cell", "UnsafeCell", "RefCell", "OnceCell":
			return in.tyNeedsDrop(t.arg(0), depth+1)
		}
		if strings.HasPrefix(d.Name, "Atomic") || strings.HasPrefix(d.Name, "NonZero") {
			return false
		}
		return true
	case TDStruct:
		if in.defHasDrop(d) {
			return true
		}
		for _, ft := range in.adtFieldTys(d, d.Fields, t) {
			if in.tyNeedsDrop(ft, depth+1) {
				return true
			}
		}
	case TDUnion:
		return in.defHasDrop(d)
	case TDEnum:
		if in.defHasDrop(d) {
			return true
		}
		for _, v := range d.Variants {
			for _, ft := range in.adtFieldTys(d, v.Fields, t) {
				if in.tyNeedsDrop(ft, depth+1) {
					return true
				}
			}
		}
	}
	return false
}

func (in *Interp) transmuteValue(v Value, src, dst *Ty) Value {
	if in.constCheck && dst != nil && in.isUninhabitedTy(dst, 0) {
		in.constUB(syntax.Pos{}, "constructing invalid value of uninhabited type `%s`", dst)
	}
	if !dst.known() {
		return v
	}
	// `transmute::<&[u8], &BStr>(slice)` with `struct BStr([u8])` (winnow's
	// BStr::from_bytes) and back: the reference to the unsized newtype
	// wraps the slice, as the pointer casts do (see std_mem_bytes).
	if dst.Def == refDef && dst.arg(0).known() {
		pt := dst.arg(0)
		if pt.Def.Kind == TDStruct && len(pt.Def.Fields) == 1 && in.unsized(pt) {
			s := v
			// A `&[u8]` argument that still holds the array or Vec it
			// borrows (`bytes.as_ref()` on `&[u8; 2]`): its elements.
			for s.T == VRef && s.Ref() != nil {
				s = *s.Ref()
			}
			if s.T == VArray || s.T == VVec {
				s = sliceV(s.List().E, false)
			}
			if s.T == VSlice || s.T == VStr {
				cell := &Value{T: VStruct, R: &Struct{Def: pt.Def, F: []Value{s}}}
				return refV(cell, false)
			}
		}
		if (pt.Def == sliceDef || pt.Def == strDef) && v.T == VRef {
			if p := v.Ref(); p != nil && p.T == VStruct {
				if s := p.Struct(); s.Def.Kind == TDStruct && len(s.F) == 1 && (s.F[0].T == VSlice || s.F[0].T == VStr) {
					return s.F[0]
				}
			}
		}
	}
	if v.T == VFn && dst.Def == fnPtrDef {
		// `transmute::<fn() -> Foo, fn() -> u32>`: the call's result is
		// reinterpreted as the new return type.
		out := dst.Assoc["Output"]
		if !out.known() {
			return v
		}
		if c := v.R.(*Callable); c.Kind == CUser {
			// Same return type (lifetime-only transmutes): the pointer is
			// unchanged.
			src := unitTy
			if r := c.Fn.Item.Sig.Ret; r != nil {
				src = in.resolveTyIn(r, c.Fn.Mod, nil, nil)
			}
			if src.known() && tyCompatible(src, out) && tyCompatible(out, src) {
				return v
			}
		}
		return fnV(&Callable{Kind: CNative, Name: "{transmuted}", Native: func(in *Interp, args []Value, _ *Ty) Value {
			return in.transmuteValue(in.callValue(v, args, nil, syntax.Pos{}), nil, out)
		}})
	}
	dl := in.layoutOf(dst).size
	var hint uint64 = dl
	if !src.known() {
		src = in.srcTy(nil, v, hint)
	}
	sl := in.layoutOf(src).size
	if v.T == VInt && v.K == uint8(IUnk) && src.known() && src.Def.IntK == IUnk {
		src = in.srcTy(nil, v, dl)
		sl = in.layoutOf(src).size
	}
	buf := make([]byte, max(sl, dl))
	if in.constCheck {
		tags := make([]byte, len(buf))
		in.encT(v, src, buf, tags, 0)
		return in.decT(dst, buf, tags, 0)
	}
	in.enc(v, src, buf, 0)
	return in.dec(dst, buf, 0)
}

// ---------------------------------------------------------------------------
// Registration

func init() {
	nativeTypeSpecs = append(nativeTypeSpecs, []typeSpec{
		{"mem", "ManuallyDrop", []string{"T"}},
		{"mem", "MaybeUninit", []string{"T"}},
		{"ptr", "NonNull", []string{"T"}},
		{"cell", "UnsafeCell", []string{"T"}},
	}...)

	// core::arch::x86_64 builds CpuidResult / _xgetbv on these (prelude.rs).
	freeFns["std::arch::__gorust_cpuid"] = func(in *Interp, args []Value, want *Ty) Value {
		a, b, c, d := cpuidRaw(uint32(args[0].N), uint32(args[1].N))
		return tupleV(uintV(U32, uint64(a)), uintV(U32, uint64(b)), uintV(U32, uint64(c)), uintV(U32, uint64(d)))
	}
	freeFns["std::arch::__gorust_xgetbv"] = func(in *Interp, args []Value, want *Ty) Value {
		lo, hi := xgetbvRaw(uint32(args[0].N))
		return uintV(U64, uint64(hi)<<32|uint64(lo))
	}
	freeFns["std::mem::size_of"] = func(in *Interp, args []Value, want *Ty) Value {
		t := in.turboArg(0, nil, "size_of")
		return usizeV(int(in.layoutOf(t).size))
	}
	freeFns["std::mem::align_of"] = func(in *Interp, args []Value, want *Ty) Value {
		t := in.turboArg(0, nil, "align_of")
		return usizeV(int(in.layoutOf(t).align))
	}
	freeFns["std::mem::min_align_of"] = freeFns["std::mem::align_of"]
	freeFns["std::mem::size_of_val"] = func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		return usizeV(int(in.layoutOfValue(in.pointee(args[0])).size))
	}
	freeFns["std::mem::align_of_val"] = func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		return usizeV(int(in.layoutOfValue(in.pointee(args[0])).align))
	}
	// The raw variants take a raw pointer; with a readable pointee they
	// agree with size_of_val/align_of_val.
	freeFns["std::mem::size_of_val_raw"] = freeFns["std::mem::size_of_val"]
	freeFns["std::mem::align_of_val_raw"] = freeFns["std::mem::align_of_val"]
	freeFns["std::mem::needs_drop"] = func(in *Interp, args []Value, want *Ty) Value {
		t := in.turboArg(0, nil, "needs_drop")
		return boolV(in.tyNeedsDrop(t, 0))
	}
	zeroed := func(in *Interp, args []Value, want *Ty) Value {
		t := in.turboArg(0, want, "zeroed")
		if !t.known() {
			return nativeV(&LazyZeroed{})
		}
		return in.zeroValue(t)
	}
	freeFns["std::mem::zeroed"] = zeroed
	freeFns["std::mem::uninitialized"] = zeroed
	freeFns["std::mem::conjure_zst"] = func(in *Interp, args []Value, want *Ty) Value {
		t := in.turboArg(0, want, "conjure_zst")
		if t != nil && in.isUninhabitedTy(t, 0) {
			in.constUB(syntax.Pos{}, "aborted execution: attempted to instantiate uninhabited type `%s`", t)
		}
		if !t.known() {
			return unitV
		}
		return in.zeroValue(t)
	}
	freeFns["std::mem::transmute"] = func(in *Interp, args []Value, want *Ty) Value {
		tt := in.takeTurbo()
		var src, dst *Ty
		if len(tt) > 0 && tt[0].known() {
			src = tt[0]
		}
		if len(tt) > 1 && tt[1].known() {
			dst = tt[1]
		}
		if dst == nil {
			dst = want
		}
		return in.transmuteValue(args[0], src, dst)
	}
	freeFns["std::mem::transmute_copy"] = func(in *Interp, args []Value, want *Ty) Value {
		tt := in.takeTurbo()
		var src, dst *Ty
		if len(tt) > 0 && tt[0].known() {
			src = tt[0]
		}
		if len(tt) > 1 && tt[1].known() {
			dst = tt[1]
		}
		if dst == nil {
			dst = want
		}
		return in.transmuteValue(copyVal(in.pointee(args[0])), src, dst)
	}

	// --- std::ptr ---
	freeFns["std::ptr::read"] = func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		p := unwrapNonNull(args[0])
		if bp, ok := p.R.(*BytePtr); ok {
			return in.readBytePtr(bp, syntax.Pos{})
		}
		return copyVal(*in.ptrPlaceMode(p, syntax.Pos{}, false, true))
	}
	freeFns["std::ptr::read_volatile"] = freeFns["std::ptr::read"]
	freeFns["std::ptr::read_unaligned"] = func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		p := unwrapNonNull(args[0])
		if bp, ok := p.R.(*BytePtr); ok {
			return in.readBytePtr(bp, syntax.Pos{})
		}
		return copyVal(*in.ptrPlaceMode(p, syntax.Pos{}, false, false))
	}
	freeFns["std::ptr::write"] = func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		pv := unwrapNonNull(args[0])
		if bp, ok := pv.R.(*BytePtr); ok {
			in.writeBytePtr(bp, args[1], syntax.Pos{})
			return unitV
		}
		p := in.ptrPlaceMode(pv, syntax.Pos{}, true, true)
		*p = coerceLike(args[1], *p)
		return unitV
	}
	freeFns["std::ptr::write_volatile"] = freeFns["std::ptr::write"]
	freeFns["std::ptr::write_unaligned"] = func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		p := in.ptrPlaceMode(unwrapNonNull(args[0]), syntax.Pos{}, true, false)
		*p = coerceLike(args[1], *p)
		return unitV
	}
	freeFns["std::ptr::replace"] = func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		p := in.ptrPlaceMode(unwrapNonNull(args[0]), syntax.Pos{}, true, true)
		old := *p
		*p = coerceLike(args[1], old)
		return old
	}
	freeFns["std::ptr::swap"] = func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		a := in.ptrPlaceMode(unwrapNonNull(args[0]), syntax.Pos{}, true, true)
		b := in.ptrPlaceMode(unwrapNonNull(args[1]), syntax.Pos{}, true, true)
		*a, *b = *b, *a
		return unitV
	}
	copyFn := func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		n := args[2].Int()
		src := in.ptrSliceMode(unwrapNonNull(args[0]), n, syntax.Pos{}, false)
		dst := in.ptrSliceMode(unwrapNonNull(args[1]), n, syntax.Pos{}, true)
		tmp := make([]Value, n)
		for i, v := range src {
			tmp[i] = copyVal(v)
		}
		copy(dst, tmp)
		return unitV
	}
	freeFns["std::ptr::copy"] = copyFn
	freeFns["std::ptr::copy_nonoverlapping"] = copyFn
	freeFns["std::ptr::swap_nonoverlapping"] = func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		n := args[2].Int()
		a := in.ptrSliceMode(unwrapNonNull(args[0]), n, syntax.Pos{}, true)
		b := in.ptrSliceMode(unwrapNonNull(args[1]), n, syntax.Pos{}, true)
		for i := range min(len(a), len(b)) {
			a[i], b[i] = b[i], a[i]
		}
		return unitV
	}
	freeFns["std::ptr::write_bytes"] = func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		in.writeBytes(unwrapNonNull(args[0]), byte(args[1].N), args[2].Int())
		return unitV
	}
	freeFns["std::ptr::drop_in_place"] = func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		p := unwrapNonNull(args[0])
		if p.T == VPtr && p.Ref0Nil() {
			return unitV
		}
		if q := in.ptrPlace(p, syntax.Pos{}); in.g.anyDrop {
			v := *q
			*q = movedV
			in.dropValue(v)
		}
		return unitV
	}
	freeFns["std::ptr::from_ref"] = func(in *Interp, args []Value, want *Ty) Value {
		if in.constCheck && args[0].T == VRef && args[0].K == 0 && !in.hasUnsafeCellVal(args[0]) {
			return in.immutPtrFrom(args[0], nil)
		}
		return Value{T: VPtr, R: args[0].Ref()}
	}
	freeFns["std::ptr::from_mut"] = func(in *Interp, args []Value, want *Ty) Value {
		return Value{T: VPtr, R: args[0].Ref()}
	}
	freeFns["std::ptr::dangling"] = func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		return Value{T: VPtr, R: new(Value)}
	}
	freeFns["std::ptr::dangling_mut"] = freeFns["std::ptr::dangling"]
	// A pointer standing for an integer address (no provenance).
	withoutProvenance := func(in *Interp, args []Value, want *Ty) Value {
		var elem *Ty
		if ts := in.takeTurbo(); len(ts) > 0 {
			elem = ts[0]
		} else if want.known() {
			elem = want.arg(0)
		}
		return in.danglingPtr(args[0].N, elem)
	}
	for _, n := range []string{"without_provenance", "without_provenance_mut", "with_exposed_provenance", "with_exposed_provenance_mut"} {
		freeFns["std::ptr::"+n] = withoutProvenance
	}
	freeFns["std::ptr::addr_eq"] = func(in *Interp, args []Value, want *Ty) Value {
		return boolV(ptrKey(unwrapNonNull(args[0])) == ptrKey(unwrapNonNull(args[1])))
	}
	sliceFromRaw := func(mut bool) NativeFn {
		return func(in *Interp, args []Value, want *Ty) Value {
			in.takeTurbo()
			p := unwrapNonNull(args[0])
			n := args[1].Int()
			if p.T == VPtr && p.Ref0Nil() {
				return sliceV(nil, mut)
			}
			elems := in.ptrSlice(p, n, syntax.Pos{})
			if ep, ok := p.R.(*ElemPtr); ok && ep.L != nil {
				root, off := ep.L.root()
				v := Value{T: VSlice, R: &List{E: elems, Elem: ep.L.Elem, Base: root, Off: off + ep.I}}
				if mut {
					v.K = 1
				}
				return v
			}
			return sliceV(elems, mut)
		}
	}
	freeFns["std::slice::from_raw_parts"] = sliceFromRaw(false)
	freeFns["std::slice::from_raw_parts_mut"] = sliceFromRaw(true)
	// `slice::from_ref(r)`: a one-element slice of *r; with `&[T]` wanted and r a
	// `&Box<T>`, r deref-coerces to the boxed value (regex-syntax HirKind::subs).
	freeFns["std::slice::from_ref"] = func(in *Interp, args []Value, want *Ty) Value {
		in.takeTurbo()
		x := deref(args[0])
		if want.known() {
			for x.T == VBox && !(want.arg(0).known() && want.arg(0).Def == boxDef) {
				x = x.R.(*Box).V
			}
		}
		return sliceV([]Value{x}, false)
	}
	rawSlice := func(in *Interp, args []Value, want *Ty) Value {
		tt := in.takeTurbo()
		cell := new(Value)
		p := unwrapNonNull(args[0])
		var elem *Ty
		if len(tt) > 0 && tt[0].known() {
			elem = tt[0]
		} else if np, ok := p.R.(*NullPtr); ok && np.Elem.known() {
			elem = np.Elem
		} else if pt := in.valueTy(p); pt.known() && pt.Def == ptrDef && pt.arg(0).known() {
			elem = pt.arg(0)
		}
		if p.T == VPtr && p.Ref0Nil() {
			*cell = Value{T: VSlice, K: 1, R: &List{Elem: elem, RawLen: uint64(args[1].Int64())}}
		} else if in.constCheck {
			n64 := args[1].N
			if n64 > (1<<62) || !in.ptrSliceFits(p, int(n64)) {
				*cell = nativeV(&rawSliceObj{ptr: p, length: n64})
				return Value{T: VPtr, R: cell}
			}
			*cell = sliceV(in.ptrSlice(p, int(n64), syntax.Pos{}), true)
		} else {
			l := &List{E: in.ptrSlice(p, args[1].Int(), syntax.Pos{}), Elem: elem}
			*cell = Value{T: VSlice, K: 1, R: l}
		}
		return Value{T: VPtr, R: cell}
	}
	freeFns["std::ptr::slice_from_raw_parts"] = rawSlice
	freeFns["std::ptr::slice_from_raw_parts_mut"] = rawSlice

	// --- raw pointer methods ---
	methods("ptr", map[string]NativeMethod{
		// Alignment queries, in units of the pointee T (`align_offset` is
		// usize::MAX when no element count aligns the address).
		"align_offset": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a := args[0].Int64()
			if a <= 0 || a&(a-1) != 0 {
				panic(&RustPanic{Msg: "align_offset: align is not a power-of-two", Pos: c.pos})
			}
			p, s := in.regAddr(*recv), int64(in.ptrElemLayout(*recv).size)
			if int64(p)%a == 0 {
				return usizeV(0)
			}
			for k := int64(1); s > 0 && k < a; k++ {
				if (int64(p)+k*s)%a == 0 {
					return usizeV(int(k))
				}
			}
			return Value{T: VInt, K: uint8(Usize), N: ^uint64(0)}
		},
		"is_aligned": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			al := in.ptrElemLayout(*recv).align
			if al == 0 {
				al = 1
			}
			return boolV(in.regAddr(*recv)%al == 0)
		},
		"is_null": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if recv.Ref0Nil() {
				return boolV(true)
			}
			if in.constCheck {
				if ep, ok := recv.R.(*ElemPtr); ok {
					allocAlign, allocSize, byteOff := in.elemPtrBounds(ep)
					inBounds := (byteOff == 0 && allocSize == 0) || (byteOff >= 0 && uint64(byteOff) < allocSize)
					if !inBounds {
						if allocAlign == 0 {
							allocAlign = 1
						}
						if byteOff%int64(allocAlign) == 0 {
							pos := c.exprPos
							if pos.Line == 0 {
								pos = c.pos
							}
							in.constUB(pos, "null-ness of this pointer cannot be determined in const context")
						}
					}
				}
			}
			return boolV(false)
		},
		"add": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return ptrAdd(in, *recv, args[0].Int64(), c.pos)
		},
		"sub": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return ptrAdd(in, *recv, -args[0].Int64(), c.pos)
		},
		"wrapping_add": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return ptrAddMode(in, *recv, args[0].Int64(), c.pos, true)
		},
		"wrapping_sub": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return ptrAddMode(in, *recv, -args[0].Int64(), c.pos, true)
		},
		"wrapping_offset": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return ptrAddMode(in, *recv, args[0].Int64(), c.pos, true)
		},
		"offset": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return ptrAdd(in, *recv, args[0].Int64(), c.pos)
		},
		"offset_from": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return ptrOffsetFrom(in, *recv, args[0], c.pos, false)
		},
		"offset_from_unsigned": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return ptrOffsetFrom(in, *recv, args[0], c.pos, true)
		},
		"sub_ptr": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return ptrOffsetFrom(in, *recv, args[0], c.pos, true)
		},
		"read": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if bp, ok := recv.R.(*BytePtr); ok {
				return in.readBytePtr(bp, c.pos)
			}
			return copyVal(*in.ptrPlaceMode(*recv, c.pos, false, true))
		},
		"read_unaligned": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if bp, ok := recv.R.(*BytePtr); ok {
				return in.readBytePtr(bp, c.pos)
			}
			return copyVal(*in.ptrPlaceMode(*recv, c.pos, false, false))
		},
		"write": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if bp, ok := recv.R.(*BytePtr); ok {
				in.writeBytePtr(bp, args[0], c.pos)
				return unitV
			}
			p := in.ptrPlaceMode(*recv, c.pos, true, true)
			*p = coerceLike(args[0], *p)
			return unitV
		},
		"write_unaligned": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if bp, ok := recv.R.(*BytePtr); ok {
				in.writeBytePtr(bp, args[0], c.pos)
				return unitV
			}
			p := in.ptrPlaceMode(*recv, c.pos, true, false)
			*p = coerceLike(args[0], *p)
			return unitV
		},
		"replace": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := in.ptrPlaceMode(*recv, c.pos, true, true)
			old := *p
			*p = coerceLike(args[0], old)
			return old
		},
		"swap": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a, b := in.ptrPlaceMode(*recv, c.pos, true, true), in.ptrPlaceMode(args[0], c.pos, true, true)
			*a, *b = *b, *a
			return unitV
		},
		"as_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if recv.Ref0Nil() {
				return noneV()
			}
			return someV(refOfPlace(in.ptrPlace(*recv, c.pos), false))
		},
		"as_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if recv.Ref0Nil() {
				return noneV()
			}
			return someV(refOfPlace(in.ptrPlace(*recv, c.pos), true))
		},
		"cast": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			var target *Ty
			if c != nil && c.turbo != nil && len(c.turbo.Args) > 0 && c.turbo.Args[0].Type != nil {
				target = in.resolveTy(c.turbo.Args[0].Type, c.fr)
			} else if c != nil && c.want.known() && c.want.Def == ptrDef {
				target = c.want.arg(0)
			}
			if in.constCheck && target.known() {
				if ep, ok := recv.R.(*ElemPtr); ok {
					cp := *ep
					cp.CastTy = target
					return Value{T: VPtr, R: &cp}
				}
				if p, ok := recv.R.(*Value); ok && p != nil {
					pl := in.layoutOfValue(*p)
					return Value{T: VPtr, R: &ElemPtr{
						P: p, Stride: max(pl.size, 1), CastTy: target,
						AllocAlign: pl.align, AllocSize: pl.size,
					}}
				}
			}
			// The target comes from the turbofish or, as rustc infers it, the
			// expected pointer type (`ptr::read_unaligned(p.cast())` as u64).
			if target.known() && fullyTyped(target) {
				return in.castPtr(*recv, defTy(ptrDef, target))
			}
			return *recv
		},
		"cast_mut":   func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return *recv },
		"cast_const": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return *recv },
		"addr": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(int(in.regAddr(*recv)))
		},
		"len": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if p := recv.Ref0(); p != nil && !recv.Ref0Nil() {
				switch p.T {
				case VSlice, VArray, VVec:
					l := p.List()
					if l.RawLen > 0 {
						return Value{T: VInt, K: uint8(Usize), N: l.RawLen}
					}
					return usizeV(len(l.E))
				case VStr, VString:
					return usizeV(len(p.Str()))
				}
			}
			return usizeV(0)
		},
		"drop_in_place": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if in.g.anyDrop && !recv.Ref0Nil() {
				p := in.ptrPlace(*recv, c.pos)
				v := *p
				*p = movedV
				in.dropValue(v)
			}
			return unitV
		},
		"copy_from": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			n := args[1].Int()
			src := in.ptrSliceMode(args[0], n, c.pos, false)
			dst := in.ptrSliceMode(*recv, n, c.pos, true)
			tmp := make([]Value, n)
			for i, v := range src {
				tmp[i] = copyVal(v)
			}
			copy(dst, tmp)
			return unitV
		},
		"copy_to": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			n := args[1].Int()
			src := in.ptrSliceMode(*recv, n, c.pos, false)
			dst := in.ptrSliceMode(args[0], n, c.pos, true)
			tmp := make([]Value, n)
			for i, v := range src {
				tmp[i] = copyVal(v)
			}
			copy(dst, tmp)
			return unitV
		},
		"write_bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			in.writeBytes(*recv, byte(args[0].N), args[1].Int())
			return unitV
		},
	})
	ptrAlias := func(dst, src string) {
		methodTables["ptr"][dst] = methodTables["ptr"][src]
	}
	byteAdd := func(sign int64) NativeMethod {
		return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return ptrByteAdd(in, *recv, sign*args[0].Int64(), c.pos)
		}
	}
	for _, n := range []string{"byte_add", "wrapping_byte_add", "byte_offset", "wrapping_byte_offset"} {
		methodTables["ptr"][n] = byteAdd(1)
	}
	for _, n := range []string{"byte_sub", "wrapping_byte_sub"} {
		methodTables["ptr"][n] = byteAdd(-1)
	}
	ptrAlias("read_volatile", "read")
	ptrAlias("write_volatile", "write")
	ptrAlias("copy_from_nonoverlapping", "copy_from")
	ptrAlias("copy_to_nonoverlapping", "copy_to")
	ptrAlias("expose_provenance", "addr")
	ptrAlias("to_bits", "addr")

	// as_ptr on sequences and strings
	asPtr := func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		switch recv.T {
		case VVec, VArray, VSlice:
			l := recv.List()
			if cap(l.E) == 0 && l.Base == nil {
				if recv.T != VArray && l.Elem.known() {
					// An unallocated Vec or a promoted empty slice: rustc's
					// pointer dangles at the alignment (a local array has a
					// stack address instead).
					return in.danglingPtr(in.layoutOf(l.Elem).align, l.Elem)
				}
				if recv.T == VArray && !l.Elem.known() && c != nil && c.want.known() && c.want.Def == ptrDef && c.want.arg(0).known() {
					// Promoted empty slice/array literal `(&[]).as_ptr()`.
					elem := c.want.arg(0)
					return in.danglingPtr(in.layoutOf(elem).align, elem)
				}
			}
			return in.elemPtr(l, 0)
		case VStr, VString:
			return in.elemPtr(in.strBytes(recv.Str()), 0)
		}
		return Value{T: VPtr, R: recv}
	}
	// `as_ptr_range`: `as_ptr()..as_ptr().add(len)` as a `Range`.
	asPtrRange := func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		start := asPtr(in, recv, args, c)
		end := ptrAdd(in, start, int64(len(in.elemsOf(*recv, c.pos))), c.pos)
		return Value{T: VStruct, R: &Struct{Def: rangeDefs["Range"], F: []Value{start, end}}}
	}
	methods("slice", map[string]NativeMethod{"as_ptr": asPtr, "as_mut_ptr": asPtr, "as_ptr_range": asPtrRange, "as_mut_ptr_range": asPtrRange})
	methods("str", map[string]NativeMethod{"as_ptr": asPtr, "as_mut_ptr": asPtr})
	assocFns("Vec", map[string]NativeFn{
		"from_raw_parts": func(in *Interp, args []Value, want *Ty) Value {
			p := args[0]
			n, capa := args[1].Int(), args[2].Int()
			if r, ok := p.R.(*ElemPtr); ok {
				full := r.L.E[:cap(r.L.E)]
				if capa > len(full)-r.I {
					capa = len(full) - r.I
				}
				return vecV(full[r.I : r.I+n : r.I+capa])
			}
			return vecV(in.ptrSlice(p, n, syntax.Pos{}))
		},
	})
	methods("Vec", map[string]NativeMethod{
		"set_len": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := recv.List()
			n := args[0].Int()
			if n > cap(l.E) {
				in.panicf(c.pos, "set_len beyond capacity")
			}
			l.E = l.E[:n]
			return unitV
		},
	})

	// --- ManuallyDrop ---
	assocFns("ManuallyDrop", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&ManuallyDropObj{val: coerceArg(in, args[0], want)})
		},
		"into_inner": func(in *Interp, args []Value, want *Ty) Value {
			return args[0].R.(*ManuallyDropObj).val
		},
		"take": func(in *Interp, args []Value, want *Ty) Value {
			return in.pointee(args[0]).R.(*ManuallyDropObj).val
		},
		"drop": func(in *Interp, args []Value, want *Ty) Value {
			m := in.pointee(args[0]).R.(*ManuallyDropObj)
			v := m.val
			if in.g.anyDrop {
				in.dropValue(v)
			}
			return unitV
		},
	})

	// --- MaybeUninit ---
	assocFns("MaybeUninit", map[string]NativeFn{
		"uninit": func(in *Interp, args []Value, want *Ty) Value {
			var ty *Ty
			if want.known() && want.Def == nativeDefs["MaybeUninit"] {
				ty = want.arg(0)
			}
			m := &MaybeUninitObj{ty: ty}
			if ty.known() {
				m.val = in.zeroValue(ty)
			}
			return nativeV(m)
		},
		"zeroed": func(in *Interp, args []Value, want *Ty) Value {
			var ty *Ty
			if want.known() && want.Def == nativeDefs["MaybeUninit"] {
				ty = want.arg(0)
			}
			m := &MaybeUninitObj{ty: ty, init: true}
			if ty.known() {
				m.val = in.zeroValue(ty)
			}
			return nativeV(m)
		},
		"new": func(in *Interp, args []Value, want *Ty) Value {
			var ty *Ty
			if want.known() && want.Def == nativeDefs["MaybeUninit"] {
				ty = want.arg(0)
			}
			return nativeV(&MaybeUninitObj{val: coerceArg(in, args[0], want), init: true, ty: ty})
		},
	})
	methods("MaybeUninit", map[string]NativeMethod{
		"write": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			m := recv.R.(*MaybeUninitObj)
			m.val = coerceLike(args[0], m.val)
			if m.ty.known() {
				m.val = in.coerce(m.val, m.ty)
			}
			m.init = true
			return refV(&m.val, true)
		},
		"assume_init": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			m := recv.R.(*MaybeUninitObj)
			if !m.init && m.val.T == VUnit && c.want.known() && c.want.Def != tupleDef {
				return in.zeroValue(c.want)
			}
			return m.val
		},
		"assume_init_read": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return copyVal(recv.R.(*MaybeUninitObj).val)
		},
		"assume_init_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refOfPlace(&recv.R.(*MaybeUninitObj).val, false)
		},
		"assume_init_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refOfPlace(&recv.R.(*MaybeUninitObj).val, true)
		},
		"assume_init_drop": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if in.g.anyDrop {
				in.dropValue(recv.R.(*MaybeUninitObj).val)
			}
			return unitV
		},
		"as_ptr": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return Value{T: VPtr, R: &recv.R.(*MaybeUninitObj).val}
		},
		"as_mut_ptr": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return Value{T: VPtr, R: &recv.R.(*MaybeUninitObj).val}
		},
	})

	// --- UnsafeCell ---
	assocFns("UnsafeCell", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&UnsafeCellObj{val: coerceArg(in, args[0], want)})
		},
		"default": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&UnsafeCellObj{val: in.defaultFor(want.arg(0), syntax.Pos{})})
		},
		"from": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&UnsafeCellObj{val: args[0]})
		},
		"raw_get": func(in *Interp, args []Value, want *Ty) Value {
			p := in.ptrPlace(args[0], syntax.Pos{})
			return Value{T: VPtr, R: &p.R.(*UnsafeCellObj).val}
		},
	})
	methods("UnsafeCell", map[string]NativeMethod{
		"get": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return Value{T: VPtr, R: &recv.R.(*UnsafeCellObj).val}
		},
		"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(&recv.R.(*UnsafeCellObj).val, true)
		},
		"into_inner": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return recv.R.(*UnsafeCellObj).val
		},
	})

	// --- NonNull ---
	nn := func(p Value) Value { return nativeV(&NonNullObj{p: p}) }
	toRawPtr := func(v Value) Value {
		switch v.T {
		case VRef:
			return Value{T: VPtr, R: v.R}
		case VSlice, VStr:
			cell := new(Value)
			*cell = v
			return Value{T: VPtr, R: cell}
		case VBox:
			return Value{T: VPtr, R: &v.R.(*Box).V}
		}
		return v
	}
	assocFns("NonNull", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			p := toRawPtr(args[0])
			if p.T == VPtr && p.Ref0Nil() {
				return noneV()
			}
			return someV(nn(p))
		},
		"new_unchecked": func(in *Interp, args []Value, want *Ty) Value { return nn(toRawPtr(args[0])) },
		"from":          func(in *Interp, args []Value, want *Ty) Value { return nn(toRawPtr(args[0])) },
		"dangling": func(in *Interp, args []Value, want *Ty) Value {
			// Address = the pointee's alignment; its place holds the
			// zero value, so a dangling [T; N] still has N elements.
			if elem := want.arg(0); elem.known() {
				return nn(in.danglingPtr(in.layoutOf(elem).align, elem))
			}
			return nn(Value{T: VPtr, R: new(Value)})
		},
		"slice_from_raw_parts": func(in *Interp, args []Value, want *Ty) Value {
			cell := new(Value)
			*cell = sliceV(in.ptrSlice(unwrapNonNull(args[0]), args[1].Int(), syntax.Pos{}), true)
			return nn(Value{T: VPtr, R: cell})
		},
	})
	methods("NonNull", map[string]NativeMethod{
		"as_ptr": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return recv.R.(*NonNullObj).p
		},
		"as_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refOfPlace(in.ptrPlace(recv.R.(*NonNullObj).p, c.pos), false)
		},
		"as_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refOfPlace(in.ptrPlace(recv.R.(*NonNullObj).p, c.pos), true)
		},
		"cast": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			// `NonNull<str>::cast::<u8>()` views the data as the target type.
			var target *Ty
			if c != nil && c.turbo != nil && len(c.turbo.Args) > 0 && c.turbo.Args[0].Type != nil {
				target = in.resolveTy(c.turbo.Args[0].Type, c.fr)
			} else if c != nil && c.want.known() && c.want.Def == nativeDefs["NonNull"] {
				target = c.want.arg(0)
			}
			if !target.known() {
				// `NonNull<[T]>::cast()` with U fixed only later (allocator_api2's
				// RawVec): the data pointer, not the fat pointer's own cell.
				if p, ok := recv.R.(*NonNullObj).p.R.(*Value); ok && p != nil && p.T == VSlice {
					return nn(in.elemPtr(p.List(), 0))
				}
				return *recv
			}
			return nn(in.castPtr(recv.R.(*NonNullObj).p, defTy(ptrDef, target)))
		},
		"add": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nn(ptrAdd(in, recv.R.(*NonNullObj).p, args[0].Int64(), c.pos))
		},
		"sub": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nn(ptrAdd(in, recv.R.(*NonNullObj).p, -args[0].Int64(), c.pos))
		},
		"offset": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nn(ptrAdd(in, recv.R.(*NonNullObj).p, args[0].Int64(), c.pos))
		},
		"read": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return copyVal(*in.ptrPlace(recv.R.(*NonNullObj).p, c.pos))
		},
		"write": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := in.ptrPlace(recv.R.(*NonNullObj).p, c.pos)
			*p = coerceLike(args[0], *p)
			return unitV
		},
		"addr": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(int(in.regAddr(recv.R.(*NonNullObj).p)))
		},
		"len": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if p := recv.R.(*NonNullObj).p.Ref0(); p != nil && (p.T == VSlice || p.T == VArray || p.T == VVec) {
				return usizeV(len(p.List().E))
			}
			return usizeV(0)
		},
	})
}

func ptrOffsetFrom(in *Interp, p, q Value, pos syntax.Pos, unsigned bool) Value {
	q = unwrapNonNull(q)
	ret := func(d int64) Value {
		if unsigned {
			return Value{T: VInt, K: uint8(Usize), N: uint64(d)}
		}
		return Value{T: VInt, K: uint8(Isize), N: uint64(d)}
	}
	a, aok := p.R.(*ElemPtr)
	b, bok := q.R.(*ElemPtr)
	if aok && bok && (a.L == b.L || sameBacking(a.L, b.L)) {
		return ret(int64(a.I - b.I))
	}
	r1, l1, a1, off1, et1, ok1 := in.ptrOrigin(p)
	r2, l2, a2, off2, et2, ok2 := in.ptrOrigin(q)
	if ok1 && ok2 {
		et := et1
		if !et.known() {
			et = et2
		}
		var elemSize int64 = 1
		if et.known() {
			if sz := int64(in.layoutOf(et).size); sz > 0 {
				elemSize = sz
			}
		}
		switch {
		case r1 != nil && r2 != nil && canonPlace(r1) == canonPlace(r2):
			return ret((off1 - off2) / elemSize)
		case l1 != nil && l2 != nil && (l1 == l2 || sameBacking(l1, l2)):
			return ret((off1 - off2) / elemSize)
		case r1 == nil && l1 == nil && r2 == nil && l2 == nil:
			return ret(int64(a1-a2) / elemSize)
		}
	}
	if ptrKey(p) == ptrKey(q) && ptrKey(p) != 0 {
		return ret(0)
	}
	in.panicf(pos, "offset_from on pointers into different allocations")
	return unitV
}

func sameBacking(a, b *List) bool {
	if cap(a.E) == 0 || cap(b.E) == 0 {
		return false
	}
	return unsafe.SliceData(a.E) == unsafe.SliceData(b.E)
}

func (in *Interp) writeBytes(p Value, b byte, n int) {
	slots := in.ptrSlice(p, n, syntax.Pos{})
	for i := range slots {
		t := in.valueTy(slots[i])
		if !t.known() {
			continue
		}
		buf := make([]byte, in.layoutOf(t).size)
		for j := range buf {
			buf[j] = b
		}
		slots[i] = in.dec(t, buf, 0)
	}
}

// evalUnionLit evaluates `U { field: expr }`.
func (in *Interp) evalUnionLit(e *syntax.StructExpr, def *TypeDef, selfTy, want *Ty, fr *Frame) Value {
	n := len(def.Fields)
	if len(e.Fields) != 1 {
		fail(e.Pos, "union expressions should have exactly one field")
	}
	f := make([]Value, n+1)
	for i := range n {
		f[i] = unionInactive
	}
	if ga := e.Path.Segments[len(e.Path.Segments)-1].Args; ga != nil && selfTy == nil {
		// `NichedOptionULE::<Tiny, 4> { .. }`: type and const arguments.
		if args := in.genericArgTys(ga, fr); len(args) == len(def.Generics) {
			selfTy = defTy(def, args...)
		}
	}
	st := &unionState{}
	switch {
	case selfTy.known() && selfTy.Def == def && len(selfTy.Args) > 0:
		st.ty = selfTy
	case want.known() && want.Def == def:
		st.ty = want
	}
	f[n] = nativeV(st)
	i, ok := def.FieldIdx[e.Fields[0].Name]
	if !ok {
		fail(e.Pos, "union `%s` has no field named `%s`", def.Name, e.Fields[0].Name)
	}
	ft := in.resolveTyIn(def.Fields[i].Type, def.Mod, in.adtTyEnv(def, selfTy, want), selfTy)
	v := in.eval(e.Fields[0].Value, fr, ft)
	if in.ctl != ctlNone {
		return unitV
	}
	f[i] = in.coerce(v, ft)
	return Value{T: VStruct, R: &Struct{Def: def, F: f}}
}

func init() {
	methods("Box", map[string]NativeMethod{
		"as_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refOfPlace(&recv.R.(*Box).V, false)
		},
		"as_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refOfPlace(&recv.R.(*Box).V, true)
		},
	})
}

func (in *Interp) ptrSliceFits(p Value, n int) bool {
	if n < 0 {
		return false
	}
	switch r := p.R.(type) {
	case *ElemPtr:
		if r.L == nil {
			return r.P != nil && r.I == 0 && r.ByteOff == 0 && n <= 1
		}
		full := r.L.E[:cap(r.L.E)]
		return r.ByteOff == 0 && r.I >= 0 && r.I+n <= len(full)
	case *Value:
		if r == nil {
			return n == 0
		}
		if r.T == VArray || r.T == VVec || r.T == VSlice {
			return n <= len(r.List().E)
		}
		return n <= 1
	}
	return false
}

// rawSliceObj represents a `*const [T]` / `*mut [T]` created by
// `ptr::slice_from_raw_parts` whose length exceeds its backing allocation;
// constructing it is safe, while indexing it in const-eval detects overflow
// or out-of-bounds access.
type rawSliceObj struct {
	ptr    Value
	length uint64
}

func (*rawSliceObj) TypeName() string { return "RawSlice" }

func (rs *rawSliceObj) index(in *Interp, idx Value, pos syntax.Pos) *Value {
	i := deref(idx)
	if i.T != VInt {
		fail(pos, "the type `[T]` cannot be indexed by `%s`", in.typeName(i))
	}
	if i.N >= rs.length {
		in.panicf(pos, "index out of bounds: the len is %d but the index is %s", rs.length, in.displayString(i))
	}
	var stride uint64 = 1
	if ep, ok := rs.ptr.R.(*ElemPtr); ok && ep.Stride > 0 {
		stride = ep.Stride
	}
	const maxIsize = uint64(1<<63 - 1)
	if i.N > maxIsize || (stride > 0 && i.N > maxIsize/stride) {
		in.constUB(pos, "overflowing pointer arithmetic: the total offset in bytes does not fit in an `isize`")
	}
	in.constUB(pos, "memory access failed: out of bounds of allocation")
	return nil
}

// ptrElemLayout is the layout of a raw pointer's pointee type (u8's when
// unknown).
func (in *Interp) ptrElemLayout(p Value) *layout {
	if t := in.valueTy(p); t.known() && len(t.Args) > 0 && t.arg(0).known() {
		return in.layoutOf(t.arg(0))
	}
	return in.layoutOf(defTy(intDefs[U8]))
}
