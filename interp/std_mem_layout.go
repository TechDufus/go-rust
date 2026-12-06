package interp

import (
	"sort"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Type layout (size, alignment, niches) following rustc's algorithm for
// x86_64-unknown-linux-gnu: repr(Rust) field reordering, repr(C),
// repr(packed(N)), repr(align(N)), repr(transparent), discriminant sizing
// and niche-filling enum layout.

// niche is a scalar inside a type whose valid range leaves spare bit
// patterns that enclosing enums can use as discriminants.
type niche struct {
	ok         bool
	off, size  uint64 // byte offset and width of the scalar
	start, end uint64 // valid range, inclusive, wrapping within size*8 bits
}

func (n niche) mask() uint64 {
	if n.size >= 8 {
		return ^uint64(0)
	}
	return 1<<(n.size*8) - 1
}

func (n niche) avail() uint64 {
	if !n.ok {
		return 0
	}
	return (n.start - n.end - 1) & n.mask()
}

// reserve claims count niche values, returning the narrowed niche and the
// first reserved value.
func (n niche) reserve(count uint64) (niche, uint64, bool) {
	if !n.ok || n.avail() < count {
		return n, 0, false
	}
	max := n.mask()
	v := n
	var ns uint64
	moveStart := func() {
		ns = (n.start - count) & max
		v.start = ns
	}
	moveEnd := func() {
		ns = (n.end + 1) & max
		v.end = (n.end + count) & max
	}
	distEndZero := max - n.end
	switch {
	case n.start > n.end:
		moveEnd()
	case n.start <= distEndZero:
		if count <= n.start {
			moveStart()
		} else {
			moveEnd()
		}
	default:
		end := (n.end + count) & max
		if end >= 1 && end <= n.end {
			moveStart()
		} else {
			moveEnd()
		}
	}
	return v, ns, true
}

type lkind uint8

const (
	lkPlain  lkind = iota
	lkTagged       // enum with an explicit tag
	lkNiche        // enum encoded in a niche of its largest variant
	lkSingle       // enum with one variant (no tag)
)

type layout struct {
	size, align uint64
	n           niche
	offs        []uint64 // field offsets in declaration order (struct, tuple, variant)
	kind        lkind
	vl          []*layout // enum: per-variant layouts (offs include their placement)

	// tagged enums
	tagOff, tagSz uint64
	// niche-encoded enums
	nLarge, nFirst int
	nCount         uint64
	nStart         uint64
}

type reprInfo struct {
	c, transparent bool
	packed         uint64 // 0: not packed
	align          uint64
	intK           IntKind
	tailFixed      bool // last field may be unsized: never reordered
}

// tailMaybeUnsized reports whether a struct's last field is possibly
// unsized under the struct's own bounds (`T: ?Sized`, `[T]`, `str`, `dyn`).
func tailMaybeUnsized(def *TypeDef) bool {
	it, ok := def.Item.(*syntax.StructItem)
	if !ok || len(it.Fields) == 0 {
		return false
	}
	ft := it.Fields[len(it.Fields)-1].Type
	switch t := ft.(type) {
	case *syntax.SliceType, *syntax.DynTraitType:
		return true
	case *syntax.PathType:
		if t.Path.QSelf != nil || len(t.Path.Segments) != 1 {
			return false
		}
		name := t.Path.Segments[0].Name
		if name == "str" {
			return true
		}
		maybe := func(bs []syntax.Bound) bool {
			for _, b := range bs {
				if b.Maybe {
					return true
				}
			}
			return false
		}
		for _, p := range it.Generics.Params {
			if p.Name == name && maybe(p.Bounds) {
				return true
			}
		}
		for _, wp := range it.Generics.Where {
			if pt, ok := wp.Type.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == name && maybe(wp.Bounds) {
				return true
			}
		}
	}
	return false
}

func attrsOfDef(def *TypeDef) []syntax.Attr {
	if def.Item == nil {
		return nil
	}
	return itemAttrs(def.Item)
}

func attrNum(toks []syntax.Token, i int) uint64 {
	// toks[i] is the attribute name; a `( N )` group may follow.
	if i+2 < len(toks) && toks[i+1].Text == "(" {
		n, _ := strconv.ParseUint(strings.ReplaceAll(toks[i+2].Text, "_", ""), 0, 64)
		return n
	}
	return 0
}

func reprOf(def *TypeDef) reprInfo {
	var rp reprInfo
	for _, a := range attrsOfDef(def) {
		if a.Path != "repr" {
			continue
		}
		toks := reprTokens(a)
		for i, t := range toks {
			switch t.Text {
			case "C":
				rp.c = true
			case "transparent":
				rp.transparent = true
			case "packed":
				rp.packed = attrNum(toks, i)
				if rp.packed == 0 {
					rp.packed = 1
				}
			case "align":
				if n := attrNum(toks, i); n > rp.align {
					rp.align = n
				}
			default:
				if k, ok := intKindByName(t.Text); ok {
					rp.intK = k
				}
			}
		}
	}
	return rp
}

// reprTokens returns the tokens of a repr attribute with interpolated
// fragments (`#[repr($t)]` in a macro) spelled out.
func reprTokens(a syntax.Attr) []syntax.Token {
	var out []syntax.Token
	for _, t := range a.Tokens {
		if t.Kind == syntax.Interp {
			out = append(out, t.Orig...)
		} else {
			out = append(out, t)
		}
	}
	return out
}

func alignUp(n, a uint64) uint64 {
	if a <= 1 {
		return n
	}
	return (n + a - 1) / a * a
}

func trailingZeros(x uint64) uint64 {
	if x == 0 {
		return 64
	}
	var n uint64
	for x&1 == 0 {
		x >>= 1
		n++
	}
	return n
}

func scalarLayout(size uint64, nc niche) *layout {
	l := &layout{size: size, align: size, n: nc}
	if size == 16 {
		l.align = 16
	}
	return l
}

// univariant lays out fields (struct, tuple or enum variant). When prefixed,
// the first prefix bytes (aligned to prefixAlign) belong to an enum tag.
func univariant(fs []*layout, prefixed bool, prefix, prefixAlign uint64, rp reprInfo, packedFields bool) *layout {
	n := len(fs)
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	pack := rp.packed
	// A possibly-unsized tail (every tuple; a struct whose last field is
	// ?Sized) stays last so unsizing keeps the layout: only the fields
	// before it are reordered.
	end := n
	if rp.tailFixed {
		end = n - 1
	}
	if end > 1 && !rp.c && !(rp.intK != IUnk && prefixed) && !rp.transparent {
		var maxAlign, largestNiche uint64 = 1, 0
		for _, f := range fs[:end] {
			if f.align > maxAlign {
				maxAlign = f.align
			}
			if a := f.n.avail(); a > largestNiche {
				largestNiche = a
			}
		}
		group := func(f *layout) uint64 {
			if pack != 0 {
				if f.align < pack {
					return f.align
				}
				return pack
			}
			sz := f.align
			if f.size > sz {
				sz = f.size
			}
			asAlign := trailingZeros(sz)
			if largestNiche > 0 {
				if m := trailingZeros(maxAlign); m < asAlign {
					asAlign = m
				}
			}
			return asAlign
		}
		if prefixed {
			sort.SliceStable(order[:end], func(a, b int) bool {
				fa, fb := fs[order[a]], fs[order[b]]
				ga, gb := group(fa), group(fb)
				if ga != gb {
					return ga < gb
				}
				return fa.n.avail() < fb.n.avail()
			})
		} else {
			sort.SliceStable(order[:end], func(a, b int) bool {
				fa, fb := fs[order[a]], fs[order[b]]
				ga, gb := group(fa), group(fb)
				if ga != gb {
					return ga > gb
				}
				na, nb := fa.n.avail(), fb.n.avail()
				if na != nb {
					return na > nb
				}
				var oa, ob uint64
				if fa.n.ok {
					oa = fa.n.off
				}
				if fb.n.ok {
					ob = fb.n.off
				}
				return oa < ob
			})
		}
	}
	l := &layout{align: 1, offs: make([]uint64, n)}
	var off uint64
	if prefixed {
		pa := prefixAlign
		if pack != 0 && pa > pack {
			pa = pack
		}
		if pa > l.align {
			l.align = pa
		}
		off = alignUp(prefix, pa)
	}
	var best uint64
	for _, i := range order {
		f := fs[i]
		fa := f.align
		if pack != 0 && fa > pack {
			fa = pack
		}
		off = alignUp(off, fa)
		l.offs[i] = off
		if fa > l.align {
			l.align = fa
		}
		if f.n.ok {
			if a := f.n.avail(); a > best {
				best = a
				l.n = f.n
				l.n.off += off
			}
		}
		off += f.size
	}
	if rp.align > l.align {
		l.align = rp.align
	}
	l.size = alignUp(off, l.align)
	return l
}

func (in *Interp) layoutOf(t *Ty) *layout { return in.layoutDepth(t, 0) }

var (
	ptrNiche = niche{ok: true, size: 8, start: 1, end: ^uint64(0)}
	unitLay  = &layout{size: 0, align: 1}
)

func ptrLayout(fat, nonNull bool) *layout {
	l := &layout{size: 8, align: 8}
	if fat {
		l.size = 16
	}
	if nonNull {
		l.n = ptrNiche
	}
	return l
}

// unsized reports whether t is str, a slice, a trait object or a struct
// whose last field is one of those.
func (in *Interp) unsized(t *Ty) bool { return in.unsizedDepth(t, 0) }

func (in *Interp) unsizedDepth(t *Ty, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	switch t.K {
	case TyDyn:
		return true
	case TyDef:
		d := t.Def
		switch {
		case d == strDef || d == sliceDef || d.Name == "Path" || d.Name == "CStr" || d.Name == "OsStr":
			return true
		case d.Kind == TDStruct && len(d.Fields) > 0:
			tys := in.adtFieldTys(d, d.Fields[len(d.Fields)-1:], t)
			return in.unsizedDepth(tys[0], depth+1)
		}
	}
	return false
}

func intLayout(k IntKind) *layout {
	return scalarLayout(uint64(k.Bits()/8), niche{})
}

func (in *Interp) layoutDepth(t *Ty, depth int) *layout {
	// Deeply nested generics (Option^128<()>) are legal; recursive types
	// recurse only through pointers, which do not recurse here.
	if depth > 1024 {
		return &layout{size: 8, align: 8}
	}
	if t == nil {
		return unitLay
	}
	switch t.K {
	case TyNever:
		return unitLay
	case TyInfer:
		switch t.Name {
		case "{integer}":
			return intLayout(I32)
		case "{float}":
			return scalarLayout(8, niche{})
		}
		return unitLay
	case TyParam:
		return unitLay
	case TyDyn:
		return unitLay
	}
	d := t.Def
	switch {
	case d.IntK != IUnk:
		return intLayout(d.IntK)
	case d.FloatK == F32:
		return scalarLayout(4, niche{})
	case d.FloatK == F64:
		return scalarLayout(8, niche{})
	case d == boolDef:
		return scalarLayout(1, niche{ok: true, size: 1, start: 0, end: 1})
	case d == charDef:
		return scalarLayout(4, niche{ok: true, size: 4, start: 0, end: 0x10FFFF})
	case d == strDef || d == sliceDef:
		return &layout{size: 0, align: 1}
	case d == tupleDef:
		if len(t.Args) == 0 {
			return unitLay
		}
		fs := make([]*layout, len(t.Args))
		for i, a := range t.Args {
			fs[i] = in.layoutDepth(a, depth+1)
		}
		return univariant(fs, false, 0, 0, reprInfo{tailFixed: true}, false)
	case d == arrayDef:
		el := in.layoutDepth(t.arg(0), depth+1)
		l := &layout{size: el.size * uint64(t.Len), align: el.align}
		if t.Len > 0 {
			l.n = el.n
		}
		return l
	case d == refDef:
		return ptrLayout(in.unsized(t.arg(0)), true)
	case d == ptrDef:
		return ptrLayout(in.unsized(t.arg(0)), false)
	case d == fnPtrDef:
		return ptrLayout(false, true)
	case d == boxDef:
		return ptrLayout(in.unsized(t.arg(0)), true)
	}
	switch d.Kind {
	case TDStruct:
		if d.Name == "NonZero" && d.Mod.Crate == in.g.std {
			// The zero value is the niche.
			l := in.layoutDepth(t.arg(0), depth+1)
			if l.size > 8 {
				return scalarLayout(l.size, niche{})
			}
			end := ^uint64(0)
			if l.size < 8 {
				end = 1<<(8*l.size) - 1
			}
			return scalarLayout(l.size, niche{ok: true, size: l.size, start: 1, end: end})
		}
		return in.structLayout(d, t, depth)
	case TDUnion:
		return in.unionLayout(d, t, depth)
	case TDEnum:
		return in.enumLayout(d, t, depth)
	}
	return in.nativeLayout(d, t, depth)
}

func (in *Interp) fieldLayouts(def *TypeDef, fields []FieldDef, t *Ty, depth int) []*layout {
	env := in.adtTyEnv(def, t, nil)
	fs := make([]*layout, len(fields))
	for i, f := range fields {
		ft := in.resolveTyIn(f.Type, def.Mod, env, t)
		fs[i] = in.layoutDepth(ft, depth+1)
	}
	return fs
}

// layoutCycle is raised when computing an ADT's layout needs that same
// layout (`struct Foo { b: [u8; size_of::<Foo>()] }`); arrayLen reports it
// as rustc's E0391 at the length expression.
type layoutCycle struct{}

// layoutGuard marks the layout of def (instantiated as t) as being
// computed, raising layoutCycle on re-entry; call the returned func when
// done. A cycle always passes through an array length, so the guard is
// only active while one is being evaluated (it costs nothing otherwise).
func (in *Interp) layoutGuard(def *TypeDef, t *Ty) func() {
	if in.g.mem.lenDepth == 0 {
		return func() {}
	}
	if in.g.mem.busy == nil {
		in.g.mem.busy = map[string]bool{}
	}
	key := def.Path + "|" + t.String()
	if in.g.mem.busy[key] {
		panic(layoutCycle{})
	}
	in.g.mem.busy[key] = true
	return func() { delete(in.g.mem.busy, key) }
}

func (in *Interp) cachedAdt(def *TypeDef, t *Ty) (*layout, bool) {
	if len(def.Generics) != 0 {
		return nil, false
	}
	l, ok := in.g.mem.lay[def]
	return l, ok
}

func (in *Interp) storeAdt(def *TypeDef, l *layout) *layout {
	if len(def.Generics) == 0 {
		if in.g.mem.lay == nil {
			in.g.mem.lay = map[*TypeDef]*layout{}
		}
		in.g.mem.lay[def] = l
	}
	return l
}

func (in *Interp) structLayout(def *TypeDef, t *Ty, depth int) *layout {
	if l, ok := in.cachedAdt(def, t); ok {
		return l
	}
	defer in.layoutGuard(def, t)()
	fs := in.fieldLayouts(def, def.Fields, t, depth)
	rp := reprOf(def)
	rp.tailFixed = tailMaybeUnsized(def)
	var l *layout
	if rp.transparent && len(fs) > 0 {
		// transparent: layout of the single non-zero-sized field
		l = univariant(fs, false, 0, 0, rp, false)
	} else {
		l = univariant(fs, false, 0, 0, rp, false)
	}
	return in.storeAdt(def, l)
}

func (in *Interp) unionLayout(def *TypeDef, t *Ty, depth int) *layout {
	if l, ok := in.cachedAdt(def, t); ok {
		return l
	}
	defer in.layoutGuard(def, t)()
	fs := in.fieldLayouts(def, def.Fields, t, depth)
	rp := reprOf(def)
	l := &layout{align: 1, offs: make([]uint64, len(fs))}
	for _, f := range fs {
		a := f.align
		if rp.packed != 0 && a > rp.packed {
			a = rp.packed
		}
		if a > l.align {
			l.align = a
		}
		if f.size > l.size {
			l.size = f.size
		}
	}
	if rp.align > l.align {
		l.align = rp.align
	}
	l.size = alignUp(l.size, l.align)
	return in.storeAdt(def, l)
}

func intForSize(n uint64) uint64 {
	switch {
	case n <= 1:
		return 1
	case n <= 2:
		return 2
	case n <= 4:
		return 4
	}
	return 8
}

func fitBytes(minD, maxD int64) (sz uint64, signed bool) {
	if minD >= 0 {
		switch {
		case maxD <= 0xFF:
			return 1, false
		case maxD <= 0xFFFF:
			return 2, false
		case maxD <= 0xFFFFFFFF:
			return 4, false
		}
		return 8, false
	}
	switch {
	case minD >= -128 && maxD <= 127:
		return 1, true
	case minD >= -32768 && maxD <= 32767:
		return 2, true
	case minD >= -(1<<31) && maxD <= 1<<31-1:
		return 4, true
	}
	return 8, true
}

func wrapMask(sz uint64) uint64 {
	if sz >= 8 {
		return ^uint64(0)
	}
	return 1<<(sz*8) - 1
}

func (in *Interp) enumLayout(def *TypeDef, t *Ty, depth int) *layout {
	if l, ok := in.cachedAdt(def, t); ok {
		return l
	}
	defer in.layoutGuard(def, t)()
	return in.storeAdt(def, in.enumLayout1(def, t, depth))
}

func (in *Interp) enumLayout1(def *TypeDef, t *Ty, depth int) *layout {
	rp := reprOf(def)
	if rp.intK == IUnk && def.ReprInt != IUnk {
		rp.intK = def.ReprInt
	}
	nv := len(def.Variants)
	if nv == 0 {
		return &layout{size: 0, align: 1, kind: lkSingle}
	}
	vf := make([][]*layout, nv)
	hasData := false
	for i, v := range def.Variants {
		vf[i] = in.fieldLayouts(def, v.Fields, t, depth)
		if len(vf[i]) > 0 {
			hasData = true
		}
	}
	minD, maxD := def.Variants[0].Disc, def.Variants[0].Disc
	for _, v := range def.Variants {
		if v.Disc < minD {
			minD = v.Disc
		}
		if v.Disc > maxD {
			maxD = v.Disc
		}
	}
	if nv == 1 && rp.intK == IUnk && !rp.c {
		l := univariant(vf[0], false, 0, 0, rp, false)
		l.kind = lkSingle
		l.vl = []*layout{l}
		return l
	}
	var tagSz uint64
	fixed := rp.c || rp.intK != IUnk
	switch {
	case rp.intK != IUnk:
		tagSz = uint64(rp.intK.Bits() / 8)
	default:
		tagSz, _ = fitBytes(minD, maxD)
		if rp.c && tagSz < 4 {
			tagSz = 4
		}
	}
	tagNiche := func(sz uint64) niche {
		m := wrapMask(sz)
		return niche{ok: true, off: 0, size: sz, start: uint64(minD) & m, end: uint64(maxD) & m}
	}

	if rp.c {
		// repr(C) [+ int]: struct { tag, union { variant structs } }
		vrp := reprInfo{c: true}
		vl := make([]*layout, nv)
		var usz, ualign uint64 = 0, 1
		for i := range vl {
			vl[i] = univariant(vf[i], false, 0, 0, vrp, false)
			if vl[i].size > usz {
				usz = vl[i].size
			}
			if vl[i].align > ualign {
				ualign = vl[i].align
			}
		}
		uoff := alignUp(tagSz, ualign)
		for _, v := range vl {
			for j := range v.offs {
				v.offs[j] += uoff
			}
		}
		align := ualign
		if tagSz > align {
			align = tagSz
		}
		if rp.align > align {
			align = rp.align
		}
		size := tagSz
		if hasData {
			size = uoff + alignUp(usz, ualign)
		}
		return &layout{size: alignUp(size, align), align: align, kind: lkTagged, vl: vl, tagSz: tagSz, n: tagNiche(tagSz)}
	}

	// tagged candidate
	vrp := rp
	vrp.align = 0
	tl := func() *layout {
		vl := make([]*layout, nv)
		var maxSize, align uint64 = tagSz, tagSz
		startAlign := uint64(256)
		for i := range vl {
			vl[i] = univariant(vf[i], true, tagSz, tagSz, vrp, false)
			if vl[i].size > maxSize {
				maxSize = vl[i].size
			}
			if vl[i].align > align {
				align = vl[i].align
			}
			// alignment of the first non-ZST field after the tag
			var first uint64 = 256
			firstOff := ^uint64(0)
			for j, f := range vf[i] {
				if f.size == 0 && f.align == 1 {
					continue
				}
				if vl[i].offs[j] < firstOff {
					firstOff = vl[i].offs[j]
					first = f.align
				}
			}
			if first < startAlign {
				startAlign = first
			}
		}
		ity := tagSz
		if !fixed && startAlign != 256 {
			if w := intForSize(startAlign); w > ity {
				ity = w
			}
		}
		if rp.align > align {
			align = rp.align
		}
		return &layout{size: alignUp(maxSize, align), align: align, kind: lkTagged, vl: vl, tagSz: ity, n: tagNiche(ity)}
	}()
	if fixed || nv < 2 {
		return tl
	}

	// niche-filling candidate
	nl := func() *layout {
		vl := make([]*layout, nv)
		lv := 0
		for i := range vl {
			vl[i] = univariant(vf[i], false, 0, 0, vrp, false)
			if vl[i].size >= vl[lv].size {
				lv = i
			}
		}
		large := vl[lv]
		if !large.n.ok {
			return nil
		}
		first, last := -1, -1
		for i := range nv {
			if i == lv {
				continue
			}
			if first < 0 {
				first = i
			}
			last = i
		}
		count := uint64(last - first + 1)
		nn, nstart, ok := large.n.reserve(count)
		if !ok {
			return nil
		}
		align := uint64(1)
		for _, v := range vl {
			if v.align > align {
				align = v.align
			}
		}
		if rp.align > align {
			align = rp.align
		}
		size := alignUp(large.size, align)
		nEnd := large.n.off + large.n.size
		for i, v := range vl {
			if i == lv {
				continue
			}
			if v.size <= large.n.off {
				continue
			}
			po := alignUp(nEnd, v.align)
			if po+v.size > size {
				return nil
			}
			for j := range v.offs {
				v.offs[j] += po
			}
		}
		return &layout{size: size, align: align, kind: lkNiche, vl: vl, n: nn,
			nLarge: lv, nFirst: first, nCount: count, nStart: nstart}
	}()
	if nl == nil {
		return tl
	}
	if tl.size > nl.size || tl.size == nl.size && tl.n.avail() < nl.n.avail() {
		return nl
	}
	return tl
}

// nativeLayout covers runtime-native std types.
func (in *Interp) nativeLayout(d *TypeDef, t *Ty, depth int) *layout {
	arg := func(i int) *Ty { return t.arg(i) }
	inner := func(i int) *layout { return in.layoutDepth(arg(i), depth+1) }
	switch d.Name {
	case "String", "PathBuf", "OsString":
		return &layout{size: 24, align: 8, n: niche{ok: true, size: 8, start: 0, end: 1<<63 - 1}}
	case "Vec", "BinaryHeap":
		return &layout{size: 24, align: 8, n: niche{ok: true, size: 8, start: 0, end: 1<<63 - 1}}
	case "VecDeque":
		return &layout{size: 32, align: 8, n: niche{ok: true, size: 8, start: 0, end: 1<<63 - 1}}
	case "LinkedList":
		return &layout{size: 24, align: 8}
	case "HashMap", "HashSet":
		return &layout{size: 48, align: 8, n: ptrNiche}
	case "BTreeMap", "BTreeSet":
		return &layout{size: 24, align: 8, n: niche{ok: true, size: 8, start: 0, end: 1<<63 - 1}}
	case "Rc", "Arc", "Weak":
		return ptrLayout(in.unsized(arg(0)), true)
	case "NonNull":
		return ptrLayout(in.unsized(arg(0)), true)
	case "CString":
		return ptrLayout(true, true)
	case "PhantomData":
		return unitLay
	case "ManuallyDrop", "Wrapping", "Pin", "Saturating":
		return inner(0)
	case "MaybeUninit", "UnsafeCell", "Cell", "SyncUnsafeCell":
		l := *inner(0)
		l.n = niche{}
		l.kind = lkPlain
		l.vl = nil
		return &l
	case "RefCell":
		return univariant([]*layout{scalarLayout(8, niche{}), inner(0)}, false, 0, 0, reprInfo{}, false)
	case "OnceCell":
		l := inner(0)
		return univariant([]*layout{l}, false, 0, 0, reprInfo{}, false)
	case "Mutex":
		return univariant([]*layout{scalarLayout(4, niche{}), scalarLayout(1, niche{}), inner(0)}, false, 0, 0, reprInfo{}, false)
	case "RwLock":
		return univariant([]*layout{scalarLayout(4, niche{}), scalarLayout(4, niche{}), scalarLayout(1, niche{}), inner(0)}, false, 0, 0, reprInfo{}, false)
	case "Duration", "Instant", "SystemTime":
		return &layout{size: 16, align: 8, n: niche{ok: true, off: 8, size: 4, start: 0, end: 999_999_999}}
	case "AtomicBool", "AtomicU8", "AtomicI8":
		return scalarLayout(1, niche{})
	case "AtomicU16", "AtomicI16":
		return scalarLayout(2, niche{})
	case "AtomicU32", "AtomicI32":
		return scalarLayout(4, niche{})
	case "AtomicU64", "AtomicI64", "AtomicUsize", "AtomicIsize", "AtomicPtr":
		return scalarLayout(8, niche{})
	case "TypeId":
		return &layout{size: 16, align: 8}
	case "Sender", "Receiver", "SyncSender":
		return &layout{size: 16, align: 8, n: ptrNiche}
	case "JoinHandle":
		return &layout{size: 24, align: 8, n: ptrNiche}
	case "Ordering", "IntErrorKind":
		return scalarLayout(1, niche{})
	}
	return &layout{size: 8, align: 8}
}

// layoutOfValue computes the layout of a runtime value (size_of_val).
func (in *Interp) layoutOfValue(v Value) *layout {
	switch v.T {
	case VStr:
		return &layout{size: uint64(len(v.Str())), align: 1}
	case VSlice:
		l := v.List()
		var el *layout
		if l.Elem != nil {
			el = in.layoutOf(l.Elem)
		} else if len(l.E) > 0 {
			el = in.layoutOfValue(l.E[0])
		} else {
			el = unitLay
		}
		n := uint64(len(l.E))
		if l.RawLen > 0 {
			n = l.RawLen
		}
		return &layout{size: el.size * n, align: el.align}
	case VFn:
		c := v.R.(*Callable)
		if c.Kind != CClosure {
			return unitLay
		}
		cl := c.Closure
		// Only the variables the body mentions are captured; a later
		// binding shadows an earlier one of the same name.
		words := closureWords(cl.expr)
		seen := map[string]bool{}
		fs := make([]*layout, 0, len(cl.captured))
		for i := len(cl.captured) - 1; i >= 0; i-- {
			b := cl.captured[i]
			if !words[b.name] || seen[b.name] {
				continue
			}
			seen[b.name] = true
			if cl.expr.Move {
				fs = append(fs, in.layoutOfValue(*b.cell))
			} else {
				fs = append(fs, ptrLayout(false, true))
			}
		}
		if len(fs) == 0 {
			return unitLay
		}
		return univariant(fs, false, 0, 0, reprInfo{}, false)
	case VRef, VPtr:
		// A pointer value's own layout: &str / &[T] are fat.
		p := v.Ref()
		if p != nil {
			switch p.T {
			case VStr, VSlice:
				return ptrLayout(true, v.T == VRef)
			}
		}
		return ptrLayout(false, v.T == VRef)
	case VNative:
		if f, ok := v.R.(*Future); ok {
			fs := make([]*layout, 0, 1+len(f.args)*2)
			fs = append(fs, scalarLayout(1, niche{})) // coroutine discriminant
			for _, a := range f.args {
				al := in.layoutOfValue(a)
				fs = append(fs, al)
				if f.hasAwait && a.T == VNative {
					if _, isFut := a.R.(*Future); isFut {
						// Async state machine stores both the parameter and the
						// awaited future across the .await suspension point.
						fs = append(fs, al)
					}
				}
			}
			return univariant(fs, false, 0, 0, reprInfo{}, false)
		}
	case VEnum:
		// Option<closure>: the payload's layout comes from the value (a
		// closure's type is its captures).
		if en := v.Enum(); en.Def == optionDef && len(en.F) == 1 && en.F[0].T == VFn {
			l := in.layoutOfValue(en.F[0])
			if l.n.avail() > 0 {
				return l
			}
			return &layout{size: alignUp(l.size+1, l.align), align: l.align}
		}
	}
	return in.layoutOf(in.valueTy(v))
}
