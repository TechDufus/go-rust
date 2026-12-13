package interp

import (
	"sort"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Iter is a runtime iterator. want is the expected item type (used to type
// closure results, e.g. `.map(|s| s.parse().unwrap()).collect::<Vec<i32>>()`).
type Iter interface {
	Next(in *Interp, want *Ty) (Value, bool)
}

type backIter interface {
	NextBack(in *Interp, want *Ty) (Value, bool)
}

// lenIter reports the exact number of remaining items.
type lenIter interface {
	Len() int
}

type cloneIter interface {
	cloneIt() Iter
}

// IterObj is the value of every runtime iterator.
type IterObj struct {
	it Iter
}

func (*IterObj) TypeName() string { return "Iter" }

func (o *IterObj) clone(in *Interp, pos syntax.Pos) Value {
	if c, ok := o.it.(cloneIter); ok {
		return iterV(c.cloneIt())
	}
	// Materialize the remaining items and share them between both copies.
	var items []Value
	for {
		v, ok := o.it.Next(in, nil)
		if !ok {
			break
		}
		items = append(items, v)
	}
	o.it = &sliceIter{elems: items, j: len(items), mode: iterValue}
	return iterV(&sliceIter{elems: items, j: len(items), mode: iterValue})
}

func iterV(it Iter) Value { return nativeV(&IterObj{it: it}) }

// ---------------------------------------------------------------------------
// Sources

type iterMode uint8

const (
	iterValue iterMode = iota
	iterRef
	iterMut
)

type sliceIter struct {
	elems []Value
	i, j  int
	mode  iterMode
}

func newSliceIter(e []Value, mode iterMode) *sliceIter {
	return &sliceIter{elems: e, j: len(e), mode: mode}
}

func (s *sliceIter) item(k int) Value {
	switch s.mode {
	case iterRef:
		return refV(&s.elems[k], false)
	case iterMut:
		return refV(&s.elems[k], true)
	}
	return s.elems[k]
}

func (s *sliceIter) Next(in *Interp, want *Ty) (Value, bool) {
	if s.i >= s.j {
		return Value{}, false
	}
	s.i++
	return s.item(s.i - 1), true
}

func (s *sliceIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	if s.i >= s.j {
		return Value{}, false
	}
	s.j--
	return s.item(s.j), true
}

func (s *sliceIter) Len() int { return s.j - s.i }

func (s *sliceIter) cloneIt() Iter { c := *s; return &c }

// chunksExactIter wraps sliceIter for chunks_exact/rchunks_exact (and _mut),
// carrying the unconsumed remainder slice for .remainder() / .into_remainder().
type chunksExactIter struct {
	*sliceIter
	rem    []Value
	remMut bool
}

func (c *chunksExactIter) cloneIt() Iter {
	return &chunksExactIter{sliceIter: c.sliceIter.cloneIt().(*sliceIter), rem: c.rem, remMut: c.remMut}
}

func (c *chunksExactIter) remainder() Value     { return sliceV(c.rem, false) }
func (c *chunksExactIter) intoRemainder() Value { return sliceV(c.rem, c.remMut) }

// rangeIter iterates a Range/RangeInclusive/RangeFrom struct in place.
type rangeIter struct {
	r    *Struct
	kind int // 0 Range, 1 RangeInclusive, 2 RangeFrom
}

func (r *rangeIter) Next(in *Interp, want *Ty) (Value, bool) {
	f := r.r.F
	switch r.kind {
	case 0:
		c, _ := in.valCmp(f[0], f[1], syntax.Pos{})
		if c >= 0 {
			return Value{}, false
		}
		v := f[0]
		f[0] = stepValue(v, 1)
		return v, true
	case 1:
		if f[2].N != 0 {
			return Value{}, false
		}
		c, _ := in.valCmp(f[0], f[1], syntax.Pos{})
		if c > 0 {
			return Value{}, false
		}
		v := f[0]
		if c == 0 {
			f[2] = boolV(true)
		} else {
			f[0] = stepValue(v, 1)
		}
		return v, true
	}
	v := f[0]
	f[0] = stepValue(v, 1)
	return v, true
}

func (r *rangeIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	f := r.r.F
	switch r.kind {
	case 0:
		c, _ := in.valCmp(f[0], f[1], syntax.Pos{})
		if c >= 0 {
			return Value{}, false
		}
		f[1] = stepValue(f[1], -1)
		return f[1], true
	case 1:
		if f[2].N != 0 {
			return Value{}, false
		}
		c, _ := in.valCmp(f[0], f[1], syntax.Pos{})
		if c > 0 {
			return Value{}, false
		}
		v := f[1]
		if c == 0 {
			f[2] = boolV(true)
		} else {
			f[1] = stepValue(v, -1)
		}
		return v, true
	}
	return Value{}, false
}

func (r *rangeIter) Len() int {
	f := r.r.F
	switch r.kind {
	case 0:
		n := int(f[1].Int64() - f[0].Int64())
		if f[0].T == VChar {
			n = int(f[1].N) - int(f[0].N)
		}
		if n < 0 {
			return 0
		}
		return n
	case 1:
		if f[2].N != 0 {
			return 0
		}
		n := int(f[1].Int64()-f[0].Int64()) + 1
		if n < 0 {
			return 0
		}
		return n
	}
	return 1 << 62
}

func (r *rangeIter) cloneIt() Iter {
	s := &Struct{Def: r.r.Def, F: append([]Value(nil), r.r.F...)}
	return &rangeIter{r: s, kind: r.kind}
}

// stepValue adds delta to an integer or char.
func stepValue(v Value, delta int64) Value {
	switch v.T {
	case VChar:
		n := int64(v.N) + delta
		if n == 0xD800 {
			n = 0xE000
		} else if n == 0xDFFF {
			n = 0xD7FF
		}
		return charV(rune(n))
	case VInt:
		if v.R != nil {
			r, _, _ := intOp("+", v, intV(IntKind(v.K), delta))
			return r
		}
		return truncInt(IntKind(v.K), v.N+uint64(delta))
	}
	return v
}

// userIter drives a user type implementing Iterator.
type userIter struct {
	in    *Interp
	place *Value
	m     *methodRef
	back  *methodRef
}

func (u *userIter) Next(in *Interp, want *Ty) (Value, bool) {
	if u.m == nil {
		u.m = in.lookupMethod(refV(u.place, true), "next", syntax.Pos{})
	}
	var w *Ty
	if want != nil {
		w = defTy(optionDef, want)
	}
	r := in.invokeMethod(u.m, refV(u.place, true), nil, w, syntax.Pos{})
	return isSome(r)
}

func (u *userIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	if u.back == nil {
		u.back = in.lookupMethod(refV(u.place, true), "next_back", syntax.Pos{})
	}
	r := in.invokeMethod(u.back, refV(u.place, true), nil, nil, syntax.Pos{})
	return isSome(r)
}

type funcIter struct {
	next func(in *Interp, want *Ty) (Value, bool)
}

func (f *funcIter) Next(in *Interp, want *Ty) (Value, bool) { return f.next(in, want) }

// repeatIter is `iter::repeat(v)`: it yields clones of v and owns v, which
// drops with the iterator.
type repeatIter struct {
	v       Value
	dropped bool
}

func (r *repeatIter) Next(in *Interp, want *Ty) (Value, bool) {
	return in.cloneValue(r.v, syntax.Pos{}), true
}

func (r *repeatIter) needsDrop(in *Interp, depth int) bool {
	return !r.dropped && in.needsDrop(r.v, depth+1)
}

func (r *repeatIter) drop(in *Interp) {
	if !r.dropped {
		r.dropped = true
		in.dropValue(r.v)
	}
}

// intoIter converts a value to an iterator (IntoIterator).
func (in *Interp) intoIter(v Value, pos syntax.Pos) Iter {
	mode := iterValue
	orig := v
	for v.T == VRef {
		if v.K == 1 {
			mode = iterMut
		} else if mode == iterValue {
			mode = iterRef
		}
		inner := *v.Ref()
		if inner.T == VNative {
			if _, ok := inner.R.(*IterObj); ok {
				// &mut iter: iterate the borrowed iterator.
				return inner.R.(*IterObj).it
			}
		}
		if (inner.T == VStruct || inner.T == VEnum) && mode != iterValue {
			if it := in.userIntoIter(v, pos); it != nil {
				return it
			}
		}
		v = inner
	}
	switch v.T {
	case VVec, VArray, VSlice:
		e := v.List().E
		if v.T == VSlice && mode == iterValue {
			mode = iterRef
			if v.K == 1 {
				mode = iterMut
			}
		}
		return newSliceIter(e, mode)
	case VNative:
		switch n := v.R.(type) {
		case *IterObj:
			return n.it
		case intoIterer:
			return n.intoIter(in, mode, pos)
		case derefer:
			if mode != iterValue {
				return in.intoIter(refV(n.derefPlace(), mode == iterMut), pos)
			}
		}
	case VStruct:
		s := v.Struct()
		switch s.Def {
		case rangeDefs["Range"]:
			return &rangeIter{r: s, kind: 0}
		case rangeDefs["RangeInclusive"]:
			return &rangeIter{r: s, kind: 1}
		case rangeDefs["RangeFrom"]:
			return &rangeIter{r: s, kind: 2}
		}
		if it := in.userIntoIter(orig, pos); it != nil {
			return it
		}
	case VEnum:
		// `vec.extend(opt.take())` / `for x in &opt`: Option yields its payload.
		if en := v.Enum(); en.Def == optionDef {
			if en.V == 1 && len(en.F) > 0 {
				return newSliceIter(en.F[:1], mode)
			}
			return newSliceIter(nil, mode)
		}
		if it := in.userIntoIter(orig, pos); it != nil {
			return it
		}
	case VBox:
		if mode != iterValue {
			return in.intoIter(refV(&v.R.(*Box).V, mode == iterMut), pos)
		}
		return in.intoIter(v.R.(*Box).V, pos)
	}
	fail(pos, "`%s` is not an iterator", in.typeName(orig))
	return nil
}

type intoIterer interface {
	intoIter(in *Interp, mode iterMode, pos syntax.Pos) Iter
}

// userIntoIter handles user types implementing Iterator or IntoIterator.
func (in *Interp) userIntoIter(v Value, pos syntax.Pos) Iter {
	d := deref(v)
	def := typeDefOf(d)
	if def == nil {
		return nil
	}
	if v.T != VRef && in.implementsUserIterator(def) {
		cell := new(Value)
		*cell = v
		return &userIter{place: cell}
	}
	if v.T == VRef && in.implementsUserIterator(def) {
		return &userIter{place: v.Ref()}
	}
	// IntoIterator impls (for T, &T or &mut T)
	for _, im := range def.Impls {
		if im.Trait != nil && im.Trait.Name == "IntoIterator" {
			if f, ok := im.Fns["into_iter"]; ok {
				refImpl := false
				if rt, ok := im.SelfAST.(*syntax.RefType); ok {
					refImpl = true
					if (v.T == VRef) != refImpl || (rt.Mut != (v.T == VRef && v.K == 1)) {
						continue
					}
				} else if v.T == VRef {
					continue
				}
				r := in.callUser(f, []Value{v}, nil, defTy(def), nil, pos)
				return in.intoIter(r, pos)
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Adapters

type mapIter struct {
	src Iter
	f   Value
}

func (m *mapIter) Next(in *Interp, want *Ty) (Value, bool) {
	x, ok := m.src.Next(in, nil)
	if !ok {
		return Value{}, false
	}
	return in.callValue(m.f, []Value{x}, want, syntax.Pos{}), true
}

func (m *mapIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	x, ok := m.src.(backIter).NextBack(in, nil)
	if !ok {
		return Value{}, false
	}
	return in.callValue(m.f, []Value{x}, want, syntax.Pos{}), true
}

func (m *mapIter) Len() int { return iterLen(m.src) }

func (m *mapIter) cloneIt() Iter {
	if c, ok := m.src.(cloneIter); ok {
		return &mapIter{src: c.cloneIt(), f: m.f}
	}
	return m
}

type filterIter struct {
	src Iter
	f   Value
}

// itemRef is the `&Self::Item` a predicate or key closure receives: always
// one more reference than the item (an item that is itself a reference
// gives `&&T`).
func itemRef(v Value) Value {
	cell := new(Value)
	*cell = v
	return refV(cell, false)
}

func (m *filterIter) Next(in *Interp, want *Ty) (Value, bool) {
	for {
		x, ok := m.src.Next(in, want)
		if !ok {
			return Value{}, false
		}
		if in.callValue(m.f, []Value{itemRef(x)}, boolTy, syntax.Pos{}).N != 0 {
			return x, true
		}
		in.dropTemp(x)
	}
}

func (m *filterIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	for {
		x, ok := m.src.(backIter).NextBack(in, want)
		if !ok {
			return Value{}, false
		}
		if in.callValue(m.f, []Value{itemRef(x)}, boolTy, syntax.Pos{}).N != 0 {
			return x, true
		}
		in.dropTemp(x)
	}
}

func (m *filterIter) cloneIt() Iter {
	if c, ok := m.src.(cloneIter); ok {
		return &filterIter{src: c.cloneIt(), f: m.f}
	}
	return m
}

type filterMapIter struct {
	src Iter
	f   Value
}

func (m *filterMapIter) Next(in *Interp, want *Ty) (Value, bool) {
	var w *Ty
	if want != nil {
		w = defTy(optionDef, want)
	}
	for {
		x, ok := m.src.Next(in, nil)
		if !ok {
			return Value{}, false
		}
		if v, ok := isSome(in.callValue(m.f, []Value{x}, w, syntax.Pos{})); ok {
			return v, true
		}
	}
}

func (m *filterMapIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	for {
		x, ok := m.src.(backIter).NextBack(in, nil)
		if !ok {
			return Value{}, false
		}
		if v, ok := isSome(in.callValue(m.f, []Value{x}, nil, syntax.Pos{})); ok {
			return v, true
		}
	}
}

type enumerateIter struct {
	src Iter
	n   int
}

func (m *enumerateIter) Next(in *Interp, want *Ty) (Value, bool) {
	x, ok := m.src.Next(in, want.arg(1))
	if !ok {
		return Value{}, false
	}
	m.n++
	return tupleV(usizeV(m.n-1), x), true
}

func (m *enumerateIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	l := m.src.(lenIter).Len()
	x, ok := m.src.(backIter).NextBack(in, want.arg(1))
	if !ok {
		return Value{}, false
	}
	return tupleV(usizeV(m.n+l-1), x), true
}

func (m *enumerateIter) Len() int { return iterLen(m.src) }

func (m *enumerateIter) cloneIt() Iter {
	if c, ok := m.src.(cloneIter); ok {
		return &enumerateIter{src: c.cloneIt(), n: m.n}
	}
	return m
}

type zipIter struct {
	a, b Iter
}

func (z *zipIter) Next(in *Interp, want *Ty) (Value, bool) {
	x, ok := z.a.Next(in, want.arg(0))
	if !ok {
		return Value{}, false
	}
	y, ok := z.b.Next(in, want.arg(1))
	if !ok {
		return Value{}, false
	}
	return tupleV(x, y), true
}

func (z *zipIter) Len() int {
	la, lb := iterLen(z.a), iterLen(z.b)
	if la < lb {
		return la
	}
	return lb
}

func (z *zipIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	la, lb := iterLen(z.a), iterLen(z.b)
	for la > lb {
		z.a.(backIter).NextBack(in, nil)
		la--
	}
	for lb > la {
		z.b.(backIter).NextBack(in, nil)
		lb--
	}
	x, ok := z.a.(backIter).NextBack(in, nil)
	if !ok {
		return Value{}, false
	}
	y, ok := z.b.(backIter).NextBack(in, nil)
	if !ok {
		return Value{}, false
	}
	return tupleV(x, y), true
}

func iterLen(it Iter) int {
	if l, ok := it.(lenIter); ok {
		return l.Len()
	}
	return 1 << 62
}

func (z *zipIter) cloneIt() Iter {
	ca, ok1 := z.a.(cloneIter)
	cb, ok2 := z.b.(cloneIter)
	if ok1 && ok2 {
		return &zipIter{a: ca.cloneIt(), b: cb.cloneIt()}
	}
	return z
}

type chainIter struct {
	a, b  Iter
	aDone bool
}

func (c *chainIter) Next(in *Interp, want *Ty) (Value, bool) {
	if !c.aDone {
		if x, ok := c.a.Next(in, want); ok {
			return x, true
		}
		c.aDone = true
	}
	return c.b.Next(in, want)
}

func (c *chainIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	if x, ok := c.b.(backIter).NextBack(in, want); ok {
		return x, true
	}
	return c.a.(backIter).NextBack(in, want)
}

func (c *chainIter) Len() int { return iterLen(c.a) + iterLen(c.b) }

func (c *chainIter) cloneIt() Iter {
	ca, ok1 := c.a.(cloneIter)
	cb, ok2 := c.b.(cloneIter)
	if ok1 && ok2 {
		return &chainIter{a: ca.cloneIt(), b: cb.cloneIt(), aDone: c.aDone}
	}
	return c
}

type takeIter struct {
	src Iter
	n   int
}

func (t *takeIter) Next(in *Interp, want *Ty) (Value, bool) {
	if t.n <= 0 {
		return Value{}, false
	}
	t.n--
	return t.src.Next(in, want)
}

func (t *takeIter) Len() int {
	l := iterLen(t.src)
	if l < t.n {
		return l
	}
	return t.n
}

func (t *takeIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	l := iterLen(t.src)
	for l > t.n {
		t.src.(backIter).NextBack(in, nil)
		l--
	}
	if t.n <= 0 {
		return Value{}, false
	}
	t.n--
	return t.src.(backIter).NextBack(in, want)
}

func (t *takeIter) cloneIt() Iter {
	if c, ok := t.src.(cloneIter); ok {
		return &takeIter{src: c.cloneIt(), n: t.n}
	}
	return t
}

type skipIter struct {
	src Iter
	n   int
}

func (s *skipIter) Next(in *Interp, want *Ty) (Value, bool) {
	for s.n > 0 {
		s.n--
		v, ok := s.src.Next(in, nil)
		if !ok {
			return Value{}, false
		}
		in.dropTemp(v)
	}
	return s.src.Next(in, want)
}

func (s *skipIter) Len() int {
	l := iterLen(s.src) - s.n
	if l < 0 {
		return 0
	}
	return l
}

func (s *skipIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	if s.Len() <= 0 {
		return Value{}, false
	}
	return s.src.(backIter).NextBack(in, want)
}

func (s *skipIter) cloneIt() Iter {
	if c, ok := s.src.(cloneIter); ok {
		return &skipIter{src: c.cloneIt(), n: s.n}
	}
	return s
}

type takeWhileIter struct {
	src  Iter
	f    Value
	done bool
}

func (t *takeWhileIter) Next(in *Interp, want *Ty) (Value, bool) {
	if t.done {
		return Value{}, false
	}
	x, ok := t.src.Next(in, want)
	if !ok {
		t.done = true
		return Value{}, false
	}
	if in.callValue(t.f, []Value{itemRef(x)}, boolTy, syntax.Pos{}).N == 0 {
		t.done = true
		in.dropTemp(x)
		return Value{}, false
	}
	return x, true
}

type skipWhileIter struct {
	src  Iter
	f    Value
	done bool
}

func (t *skipWhileIter) Next(in *Interp, want *Ty) (Value, bool) {
	for {
		x, ok := t.src.Next(in, want)
		if !ok {
			return Value{}, false
		}
		if t.done || in.callValue(t.f, []Value{itemRef(x)}, boolTy, syntax.Pos{}).N == 0 {
			t.done = true
			return x, true
		}
		in.dropTemp(x)
	}
}

type mapWhileIter struct {
	src  Iter
	f    Value
	done bool
}

func (t *mapWhileIter) Next(in *Interp, want *Ty) (Value, bool) {
	if t.done {
		return Value{}, false
	}
	x, ok := t.src.Next(in, nil)
	if !ok {
		return Value{}, false
	}
	var w *Ty
	if want != nil {
		w = defTy(optionDef, want)
	}
	v, ok := isSome(in.callValue(t.f, []Value{x}, w, syntax.Pos{}))
	if !ok {
		t.done = true
	}
	return v, ok
}

type stepByIter struct {
	src   Iter
	step  int
	first bool
}

func (s *stepByIter) Next(in *Interp, want *Ty) (Value, bool) {
	if s.first {
		s.first = false
		return s.src.Next(in, want)
	}
	for i := 0; i < s.step-1; i++ {
		v, ok := s.src.Next(in, nil)
		if !ok {
			return Value{}, false
		}
		in.dropTemp(v)
	}
	return s.src.Next(in, want)
}

func (s *stepByIter) Len() int {
	l := iterLen(s.src)
	if s.first {
		if l == 0 {
			return 0
		}
		return 1 + (l-1)/s.step
	}
	return l / s.step
}

func (s *stepByIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	// Materialize: step_by().rev() is rare.
	var items []Value
	for {
		v, ok := s.Next(in, nil)
		if !ok {
			break
		}
		items = append(items, v)
	}
	si := newSliceIter(items, iterValue)
	s.src, s.step, s.first = si, 1, false
	return si.NextBack(in, want)
}

type revIter struct {
	src Iter
}

func (r *revIter) Next(in *Interp, want *Ty) (Value, bool) {
	b, ok := r.src.(backIter)
	if !ok {
		fail(syntax.Pos{}, "the trait `DoubleEndedIterator` is not implemented for this iterator")
	}
	return b.NextBack(in, want)
}

func (r *revIter) NextBack(in *Interp, want *Ty) (Value, bool) { return r.src.Next(in, want) }
func (r *revIter) Len() int                                    { return iterLen(r.src) }
func (r *revIter) cloneIt() Iter {
	if c, ok := r.src.(cloneIter); ok {
		return &revIter{src: c.cloneIt()}
	}
	return r
}

type peekableIter struct {
	src    Iter
	peeked *Value
	done   bool
	has    bool
}

func (p *peekableIter) fill(in *Interp, want *Ty) {
	if !p.has {
		v, ok := p.src.Next(in, want)
		p.has = true
		if ok {
			p.peeked = &v
		} else {
			p.peeked = nil
		}
	}
}

func (p *peekableIter) Next(in *Interp, want *Ty) (Value, bool) {
	if p.has {
		p.has = false
		if p.peeked == nil {
			return Value{}, false
		}
		return *p.peeked, true
	}
	return p.src.Next(in, want)
}

func (p *peekableIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	if v, ok := p.src.(backIter).NextBack(in, want); ok {
		return v, true
	}
	if p.has && p.peeked != nil {
		p.has = false
		return *p.peeked, true
	}
	return Value{}, false
}

func (p *peekableIter) Len() int {
	l := iterLen(p.src)
	if p.has && p.peeked != nil {
		l++
	}
	return l
}

type clonedIter struct {
	src  Iter
	copy bool
}

func (c *clonedIter) Next(in *Interp, want *Ty) (Value, bool) {
	x, ok := c.src.Next(in, nil)
	if !ok {
		return Value{}, false
	}
	return in.cloneValue(deref1(x), syntax.Pos{}), true
}

func (c *clonedIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	x, ok := c.src.(backIter).NextBack(in, nil)
	if !ok {
		return Value{}, false
	}
	return in.cloneValue(deref1(x), syntax.Pos{}), true
}

func (c *clonedIter) Len() int { return iterLen(c.src) }

func (c *clonedIter) cloneIt() Iter {
	if s, ok := c.src.(cloneIter); ok {
		return &clonedIter{src: s.cloneIt(), copy: c.copy}
	}
	return c
}

// deref1 removes one level of reference.
func deref1(v Value) Value {
	if v.T == VRef {
		return copyVal(*v.Ref())
	}
	return v
}

type flatMapIter struct {
	src  Iter
	f    Value // may be unit for flatten
	cur  Iter
	back Iter
}

func (m *flatMapIter) Next(in *Interp, want *Ty) (Value, bool) {
	for {
		if m.cur != nil {
			if v, ok := m.cur.Next(in, want); ok {
				return v, true
			}
			m.cur = nil
		}
		x, ok := m.src.Next(in, nil)
		if !ok {
			if m.back != nil {
				v, ok := m.back.Next(in, want)
				if !ok {
					m.back = nil
				}
				return v, ok
			}
			return Value{}, false
		}
		if m.f.T != VUnit {
			x = in.callValue(m.f, []Value{x}, nil, syntax.Pos{})
		}
		m.cur = in.intoIterOpt(x)
	}
}

func (m *flatMapIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	for {
		if m.back != nil {
			if v, ok := m.back.(backIter).NextBack(in, want); ok {
				return v, true
			}
			m.back = nil
		}
		x, ok := m.src.(backIter).NextBack(in, nil)
		if !ok {
			if m.cur != nil {
				v, ok := m.cur.(backIter).NextBack(in, want)
				if !ok {
					m.cur = nil
				}
				return v, ok
			}
			return Value{}, false
		}
		if m.f.T != VUnit {
			x = in.callValue(m.f, []Value{x}, nil, syntax.Pos{})
		}
		m.back = in.intoIterOpt(x)
	}
}

// intoIterOpt is intoIter that also accepts Option/Result as 0/1 items.
func (in *Interp) intoIterOpt(v Value) Iter {
	d := v
	if d.T == VEnum && (d.Enum().Def == optionDef || d.Enum().Def == resultDef) {
		en := d.Enum()
		ok := (en.Def == optionDef && en.V == 1) || (en.Def == resultDef && en.V == 0)
		if ok {
			return newSliceIter([]Value{en.F[0]}, iterValue)
		}
		return newSliceIter(nil, iterValue)
	}
	return in.intoIter(v, syntax.Pos{})
}

type inspectIter struct {
	src Iter
	f   Value
}

func (m *inspectIter) Next(in *Interp, want *Ty) (Value, bool) {
	x, ok := m.src.Next(in, want)
	if ok {
		in.callValue(m.f, []Value{itemRef(x)}, nil, syntax.Pos{})
	}
	return x, ok
}

type scanIter struct {
	src   Iter
	state *Value
	f     Value
	done  bool
}

func (s *scanIter) Next(in *Interp, want *Ty) (Value, bool) {
	if s.done {
		return Value{}, false
	}
	x, ok := s.src.Next(in, nil)
	if !ok {
		return Value{}, false
	}
	var w *Ty
	if want != nil {
		w = defTy(optionDef, want)
	}
	v, ok := isSome(in.callValue(s.f, []Value{refV(s.state, true), x}, w, syntax.Pos{}))
	if !ok {
		s.done = true
	}
	return v, ok
}

type fuseIter struct {
	src  Iter
	done bool
}

func (f *fuseIter) Next(in *Interp, want *Ty) (Value, bool) {
	if f.done {
		return Value{}, false
	}
	v, ok := f.src.Next(in, want)
	if !ok {
		f.done = true
	}
	return v, ok
}

type cycleIter struct {
	orig Iter
	cur  Iter
	seen []Value
	pass bool
}

func (c *cycleIter) Next(in *Interp, want *Ty) (Value, bool) {
	if !c.pass {
		if v, ok := c.cur.Next(in, want); ok {
			c.seen = append(c.seen, v)
			return v, true
		}
		c.pass = true
		if len(c.seen) == 0 {
			return Value{}, false
		}
		c.cur = newSliceIter(c.seen, iterValue)
	}
	v, ok := c.cur.Next(in, want)
	if !ok {
		c.cur = newSliceIter(c.seen, iterValue)
		v, ok = c.cur.Next(in, want)
	}
	return in.cloneValue(v, syntax.Pos{}), ok
}

type chunkByIter struct{}

// ---------------------------------------------------------------------------
// Methods

var iteratorMethods map[string]NativeMethod

func itOf(recv *Value) Iter {
	return recv.R.(*IterObj).it
}

func adapt(f func(in *Interp, src Iter, args []Value, c *callCtx) Iter) NativeMethod {
	return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		return iterV(f(in, itOf(recv), args, c))
	}
}

func init() {
	iteratorMethods = map[string]NativeMethod{
		"next": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return optV(itOf(recv).Next(in, optionInner(c.want)))
		},
		"next_back": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			b, ok := itOf(recv).(backIter)
			if !ok {
				fail(c.pos, "the trait `DoubleEndedIterator` is not implemented for this iterator")
			}
			return optV(b.NextBack(in, optionInner(c.want)))
		},
		"into_iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return *recv },
		"iter":      func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return *recv },
		"by_ref":    func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return refV(recv, true) },
		// `slice::Iter::as_slice`: the items not yet yielded.
		"as_slice": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s, ok := itOf(recv).(*sliceIter)
			if !ok {
				fail(c.pos, "no method named `as_slice` found for `Iter` in the current scope")
			}
			return sliceV(s.elems[s.i:s.j], false)
		},
		"map": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &mapIter{src: src, f: args[0]}
		}),
		"filter": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &filterIter{src: src, f: args[0]}
		}),
		"filter_map": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &filterMapIter{src: src, f: args[0]}
		}),
		"enumerate": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &enumerateIter{src: src}
		}),
		"zip": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &zipIter{a: src, b: in.intoIter(args[0], c.pos)}
		}),
		"chain": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &chainIter{a: src, b: in.intoIterOpt(args[0])}
		}),
		"take": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &takeIter{src: src, n: args[0].Int()}
		}),
		"skip": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &skipIter{src: src, n: args[0].Int()}
		}),
		"take_while": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &takeWhileIter{src: src, f: args[0]}
		}),
		"skip_while": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &skipWhileIter{src: src, f: args[0]}
		}),
		"map_while": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &mapWhileIter{src: src, f: args[0]}
		}),
		"step_by": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			n := args[0].Int()
			if n == 0 {
				in.panicf(c.pos, "assertion failed: step != 0")
			}
			return &stepByIter{src: src, step: n, first: true}
		}),
		"rev": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			if _, ok := src.(backIter); !ok {
				fail(c.pos, "the trait `DoubleEndedIterator` is not implemented for this iterator")
			}
			return &revIter{src: src}
		}),
		"peekable": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &peekableIter{src: src}
		}),
		"cloned": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &clonedIter{src: src}
		}),
		"copied": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &clonedIter{src: src, copy: true}
		}),
		"flat_map": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &flatMapIter{src: src, f: args[0]}
		}),
		"flatten": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &flatMapIter{src: src}
		}),
		"inspect": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &inspectIter{src: src, f: args[0]}
		}),
		"scan": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			st := new(Value)
			*st = args[0]
			return &scanIter{src: src, state: st, f: args[1]}
		}),
		"fuse": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &fuseIter{src: src}
		}),
		"cycle": adapt(func(in *Interp, src Iter, args []Value, c *callCtx) Iter {
			return &cycleIter{orig: src, cur: src}
		}),
		"peek": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := peekable(recv, c)
			p.fill(in, nil)
			if p.peeked == nil {
				return noneV()
			}
			return someV(refV(p.peeked, false))
		},
		"peek_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := peekable(recv, c)
			p.fill(in, nil)
			if p.peeked == nil {
				return noneV()
			}
			return someV(refV(p.peeked, true))
		},
		"next_if": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := peekable(recv, c)
			p.fill(in, nil)
			if p.peeked != nil && in.callValue(args[0], []Value{refV(p.peeked, false)}, boolTy, c.pos).N != 0 {
				p.has = false
				return someV(*p.peeked)
			}
			return noneV()
		},
		"next_if_eq": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := peekable(recv, c)
			p.fill(in, nil)
			if p.peeked != nil && in.valEq(*p.peeked, args[0], c.pos) {
				p.has = false
				return someV(*p.peeked)
			}
			return noneV()
		},
		"count": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			n := 0
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return usizeV(n)
				}
				in.dropTemp(v)
				n++
			}
		},
		"last": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			var last Value
			found := false
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return optV(last, found)
				}
				if found {
					in.dropTemp(last)
				}
				last, found = v, true
			}
		},
		"nth": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			n := args[0].Int()
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return noneV()
				}
				if n == 0 {
					return someV(v)
				}
				in.dropTemp(v)
				n--
			}
		},
		"nth_back": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv).(backIter)
			n := args[0].Int()
			for {
				v, ok := it.NextBack(in, nil)
				if !ok {
					return noneV()
				}
				if n == 0 {
					return someV(v)
				}
				n--
			}
		},
		"advance_by": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			for i := 0; i < args[0].Int(); i++ {
				if _, ok := it.Next(in, nil); !ok {
					return errV2(usizeV(args[0].Int() - i))
				}
			}
			return okV(unitV)
		},
		"size_hint": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			if l, ok := it.(lenIter); ok {
				if n := l.Len(); n < 1<<62 {
					return tupleV(usizeV(n), someV(usizeV(n)))
				}
			}
			return tupleV(usizeV(0), noneV())
		},
		"len": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(iterLen(itOf(recv)))
		},
		"is_empty": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(iterLen(itOf(recv)) == 0)
		},
		"fold": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			acc := args[0]
			w := c.want
			if w == nil {
				w = in.typeHintOf(acc)
			}
			acc = in.coerce(acc, w)
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return acc
				}
				acc = in.callValue(args[1], []Value{acc, v}, w, c.pos)
			}
		},
		"rfold": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv).(backIter)
			acc := args[0]
			for {
				v, ok := it.NextBack(in, nil)
				if !ok {
					return acc
				}
				acc = in.callValue(args[1], []Value{acc, v}, c.want, c.pos)
			}
		},
		"try_fold": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			acc := args[0]
			var last Value
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return wrapTryLike(c.want, last, args[1], acc)
				}
				r := in.callValue(args[1], []Value{acc, v}, c.want, c.pos)
				inner, cont := tryBranch(r)
				if !cont {
					return r
				}
				acc, last = inner, r
			}
		},
		"try_for_each": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			var last Value
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return wrapTryLike(c.want, last, args[0], unitV)
				}
				r := in.callValue(args[0], []Value{v}, c.want, c.pos)
				if _, cont := tryBranch(r); !cont {
					return r
				}
				last = r
			}
		},
		"reduce": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			acc, ok := it.Next(in, nil)
			if !ok {
				return noneV()
			}
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return someV(acc)
				}
				acc = in.callValue(args[0], []Value{acc, v}, nil, c.pos)
			}
		},
		"for_each": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return unitV
				}
				in.callValue(args[0], []Value{v}, nil, c.pos)
			}
		},
		"any": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return boolV(false)
				}
				if in.callValue(args[0], []Value{v}, boolTy, c.pos).N != 0 {
					return boolV(true)
				}
			}
		},
		"all": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return boolV(true)
				}
				if in.callValue(args[0], []Value{v}, boolTy, c.pos).N == 0 {
					return boolV(false)
				}
			}
		},
		"find": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return noneV()
				}
				if in.callValue(args[0], []Value{itemRef(v)}, boolTy, c.pos).N != 0 {
					return someV(v)
				}
				in.dropTemp(v)
			}
		},
		"rfind": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv).(backIter)
			for {
				v, ok := it.NextBack(in, nil)
				if !ok {
					return noneV()
				}
				if in.callValue(args[0], []Value{itemRef(v)}, boolTy, c.pos).N != 0 {
					return someV(v)
				}
			}
		},
		"find_map": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return noneV()
				}
				r := in.callValue(args[0], []Value{v}, c.want, c.pos)
				if _, ok := isSome(r); ok {
					return r
				}
			}
		},
		"position": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			for i := 0; ; i++ {
				v, ok := it.Next(in, nil)
				if !ok {
					return noneV()
				}
				if in.callValue(args[0], []Value{v}, boolTy, c.pos).N != 0 {
					return someV(usizeV(i))
				}
			}
		},
		"rposition": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			n := iterLen(it)
			b := it.(backIter)
			for i := n - 1; ; i-- {
				v, ok := b.NextBack(in, nil)
				if !ok {
					return noneV()
				}
				if in.callValue(args[0], []Value{v}, boolTy, c.pos).N != 0 {
					return someV(usizeV(i))
				}
			}
		},
		"max": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.extremum(itOf(recv), nil, nil, true, c.pos)
		},
		"min": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.extremum(itOf(recv), nil, nil, false, c.pos)
		},
		"max_by_key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.extremum(itOf(recv), &args[0], nil, true, c.pos)
		},
		"min_by_key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.extremum(itOf(recv), &args[0], nil, false, c.pos)
		},
		"max_by": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.extremum(itOf(recv), nil, &args[0], true, c.pos)
		},
		"min_by": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.extremum(itOf(recv), nil, &args[0], false, c.pos)
		},
		"sum": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.sumProduct(itOf(recv), "+", c)
		},
		"product": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.sumProduct(itOf(recv), "*", c)
		},
		"collect": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			t := c.want
			if c.turbo != nil && len(c.turbo.Args) > 0 && c.turbo.Args[0].Type != nil {
				tt := in.resolveTy(c.turbo.Args[0].Type, c.fr)
				t = mergeTy(tt, c.want)
			}
			return in.collect(itOf(recv), t, c.pos)
		},
		"partition": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			var yes, no []Value
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					break
				}
				if in.callValue(args[0], []Value{itemRef(v)}, boolTy, c.pos).N != 0 {
					yes = append(yes, v)
				} else {
					no = append(no, v)
				}
			}
			t := c.want.arg(0)
			return tupleV(in.collect(newSliceIter(yes, iterValue), t, c.pos), in.collect(newSliceIter(no, iterValue), t, c.pos))
		},
		"unzip": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			var as, bs []Value
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					break
				}
				e := deref(v).List().E
				as = append(as, e[0])
				bs = append(bs, e[1])
			}
			return tupleV(in.collect(newSliceIter(as, iterValue), c.want.arg(0), c.pos), in.collect(newSliceIter(bs, iterValue), c.want.arg(1), c.pos))
		},
		"eq": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a, b := itOf(recv), in.intoIter(args[0], c.pos)
			for {
				x, ok1 := a.Next(in, nil)
				y, ok2 := b.Next(in, nil)
				if !ok1 || !ok2 {
					return boolV(ok1 == ok2)
				}
				if !in.valEq(x, y, c.pos) {
					return boolV(false)
				}
			}
		},
		"ne": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r := iteratorMethods["eq"](in, recv, args, c)
			return boolV(r.N == 0)
		},
		"cmp": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return orderingV(in.iterCmp(itOf(recv), in.intoIter(args[0], c.pos), c.pos))
		},
		"partial_cmp": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return someV(orderingV(in.iterCmp(itOf(recv), in.intoIter(args[0], c.pos), c.pos)))
		},
		"lt": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(in.iterCmp(itOf(recv), in.intoIter(args[0], c.pos), c.pos) < 0)
		},
		"le": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(in.iterCmp(itOf(recv), in.intoIter(args[0], c.pos), c.pos) <= 0)
		},
		"gt": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(in.iterCmp(itOf(recv), in.intoIter(args[0], c.pos), c.pos) > 0)
		},
		"ge": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(in.iterCmp(itOf(recv), in.intoIter(args[0], c.pos), c.pos) >= 0)
		},
		"is_sorted": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			prev, ok := it.Next(in, nil)
			if !ok {
				return boolV(true)
			}
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return boolV(true)
				}
				if c, ok := in.valCmp(prev, v, syntax.Pos{}); !ok || c > 0 {
					return boolV(false)
				}
				prev = v
			}
		},
		"is_sorted_by_key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			it := itOf(recv)
			prev, ok := it.Next(in, nil)
			if !ok {
				return boolV(true)
			}
			pk := in.callValue(args[0], []Value{prev}, nil, c.pos)
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return boolV(true)
				}
				k := in.callValue(args[0], []Value{v}, nil, c.pos)
				if cmp, ok := in.valCmp(pk, k, c.pos); !ok || cmp > 0 {
					return boolV(false)
				}
				pk = k
			}
		},
		"remainder": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			ce, ok := itOf(recv).(*chunksExactIter)
			if !ok {
				fail(c.pos, "no method named `remainder` found for `Iter` in the current scope")
			}
			return ce.remainder()
		},
		"into_remainder": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			ce, ok := itOf(recv).(*chunksExactIter)
			if !ok {
				fail(c.pos, "no method named `into_remainder` found for `Iter` in the current scope")
			}
			return ce.intoRemainder()
		},
		"sorted": nil,
	}
	delete(iteratorMethods, "sorted")
	methods("Iter", iteratorMethods)
}

func peekable(recv *Value, c *callCtx) *peekableIter {
	p, ok := itOf(recv).(*peekableIter)
	if !ok {
		fail(c.pos, "no method named `peek` found: iterator is not Peekable")
	}
	return p
}

func optionInner(t *Ty) *Ty {
	if t.known() && t.Def == optionDef {
		return t.arg(0)
	}
	return nil
}

// mergeTy fills inferred holes in a turbofish type from the expected type.
func mergeTy(t, want *Ty) *Ty {
	if t == nil || t.K == TyInfer {
		if want != nil {
			return want
		}
		return t
	}
	if !t.known() || !want.known() || t.Def != want.Def {
		return t
	}
	r := *t
	r.Args = make([]*Ty, len(t.Args))
	for i, a := range t.Args {
		r.Args[i] = mergeTy(a, want.arg(i))
	}
	return &r
}

// tryBranch splits a Try value (Option/Result/ControlFlow) into its
// continue payload; cont is false when it short-circuits.
func tryBranch(v Value) (Value, bool) {
	v = unwrapRefs(v)
	if v.T != VEnum {
		return v, true
	}
	en := v.Enum()
	switch en.Def {
	case optionDef:
		if en.V == 1 {
			return en.F[0], true
		}
		return Value{}, false
	case resultDef:
		if en.V == 0 {
			return en.F[0], true
		}
		return Value{}, false
	case controlFlowDef:
		if en.Def.Variants[en.V].Name == "Continue" {
			if len(en.F) > 0 {
				return en.F[0], true
			}
			return unitV, true
		}
		return Value{}, false
	}
	return v, true
}

func wrapTry(want *Ty, v Value) Value {
	if want.known() {
		switch want.Def {
		case optionDef:
			return someV(v)
		case controlFlowDef:
			return Value{T: VEnum, R: &Enum{Def: controlFlowDef, V: 0, F: []Value{v}}}
		}
	}
	return okV(v)
}

// wrapTryLike wraps the final value of try_fold / try_for_each in the
// closure's Try type: the expected type when known, else that of the
// closure's last result, else (no element seen) the type the closure body's
// tail syntactically produces (`Some(..)`, `None`, `x.checked_add(..)`).
func wrapTryLike(want *Ty, last Value, f Value, v Value) Value {
	if want.known() {
		return wrapTry(want, v)
	}
	if l := unwrapRefs(last); l.T == VEnum {
		switch l.Enum().Def {
		case optionDef:
			return someV(v)
		case controlFlowDef:
			return wrapTry(&Ty{K: TyDef, Def: controlFlowDef}, v)
		case resultDef:
			return okV(v)
		}
	}
	if fv := unwrapRefs(f); fv.T == VFn {
		if cl, ok := fv.R.(*Callable); ok && cl.Closure != nil && cl.Closure.expr != nil && closureYieldsOption(cl.Closure.expr.Body) {
			return someV(v)
		}
	}
	return okV(v)
}

// closureYieldsOption reports whether a closure body's tail expression is
// syntactically an Option: `Some(..)`, `None`, or a `checked_*` method call.
func closureYieldsOption(body syntax.Expr) bool {
	switch x := body.(type) {
	case *syntax.ParenExpr:
		return closureYieldsOption(x.X)
	case *syntax.BlockExpr:
		if n := len(x.Stmts); n > 0 {
			if es, ok := x.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi {
				return closureYieldsOption(es.Expr)
			}
		}
	case *syntax.MethodCallExpr:
		return strings.HasPrefix(x.Method, "checked_")
	case *syntax.CallExpr:
		if pe, ok := x.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
			return pe.Path.Segments[0].Name == "Some"
		}
	case *syntax.PathExpr:
		return x.Path != nil && len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == "None"
	}
	return false
}

func (in *Interp) iterCmp(a, b Iter, pos syntax.Pos) int {
	for {
		x, ok1 := a.Next(in, nil)
		y, ok2 := b.Next(in, nil)
		switch {
		case !ok1 && !ok2:
			return 0
		case !ok1:
			return -1
		case !ok2:
			return 1
		}
		if c := in.totalCmp(x, y, pos); c != 0 {
			return c
		}
	}
}

func (in *Interp) extremum(it Iter, key, cmpFn *Value, max bool, pos syntax.Pos) Value {
	best, ok := it.Next(in, nil)
	if !ok {
		return noneV()
	}
	var bestKey Value
	if key != nil {
		bestKey = in.callValue(*key, []Value{itemRef(best)}, nil, pos)
	}
	for {
		v, ok := it.Next(in, nil)
		if !ok {
			return someV(best)
		}
		var c int
		var k Value
		switch {
		case key != nil:
			k = in.callValue(*key, []Value{itemRef(v)}, nil, pos)
			c = in.totalCmp(k, bestKey, pos)
		case cmpFn != nil:
			c = orderingToInt(in.callValue(*cmpFn, []Value{itemRef(v), itemRef(best)}, nil, pos))
		default:
			c = in.totalCmp(v, best, pos)
		}
		// max returns the last maximum, min the first minimum.
		if (max && c >= 0) || (!max && c < 0) {
			best, bestKey = v, k
		}
	}
}

func (in *Interp) sumProduct(it Iter, op string, c *callCtx) Value {
	t := c.want
	if c.turbo != nil && len(c.turbo.Args) > 0 && c.turbo.Args[0].Type != nil {
		t = in.resolveTy(c.turbo.Args[0].Type, c.fr)
	}
	// Option<T> / Result<T, E> sums short-circuit.
	if t.known() && (t.Def == optionDef || t.Def == resultDef) {
		inner := &callCtx{want: t.arg(0), pos: c.pos}
		var failed Value
		hasFailed := false
		wrapped := &funcIter{next: func(in *Interp, want *Ty) (Value, bool) {
			if hasFailed {
				return Value{}, false
			}
			v, ok := it.Next(in, nil)
			if !ok {
				return Value{}, false
			}
			payload, cont := tryBranch(v)
			if !cont {
				failed, hasFailed = v, true
				return Value{}, false
			}
			return payload, true
		}}
		r := in.sumProduct(wrapped, op, inner)
		if hasFailed {
			return failed
		}
		if t.Def == optionDef {
			return someV(r)
		}
		return okV(r)
	}
	var acc Value
	have := false
	for {
		v, ok := it.Next(in, nil)
		if !ok {
			break
		}
		v = unwrapRefs(v)
		if !have {
			acc, have = v, true
			continue
		}
		if isPrimitiveArith(acc) && isPrimitiveArith(v) {
			acc = in.binaryArith(op, acc, v, c.pos)
		} else {
			acc = in.binaryOp(op, acc, v, c.pos, c.fr)
		}
	}
	if !have {
		var zero Value
		if t.known() && t.Def.FloatK != 0 {
			zero = floatV(t.Def.FloatK, 0)
		} else if t.known() && t.Def.IntK != IUnk {
			zero = truncInt(t.Def.IntK, 0)
		} else {
			zero = Value{T: VInt, K: uint8(IUnk)}
		}
		if op == "*" {
			if zero.T == VFloat {
				return floatV(zero.K, 1)
			}
			return castInt(Value{T: VInt, K: uint8(IUnk), N: 1}, IntKind(zero.K))
		}
		return zero
	}
	if t.known() {
		acc = in.coerce(acc, t)
	}
	return acc
}

// ---------------------------------------------------------------------------
// collect

// collectors build collections from iterators, keyed by type name.
var collectors = map[string]func(in *Interp, it Iter, t *Ty, pos syntax.Pos) Value{}

func (in *Interp) collect(it Iter, t *Ty, pos syntax.Pos) Value {
	if !t.known() {
		return in.collectVec(it, nil)
	}
	switch t.Def {
	case vecDef:
		return in.collectVec(it, t.arg(0))
	case stringDef:
		var b []byte
		for {
			v, ok := it.Next(in, nil)
			if !ok {
				return stringBV(b)
			}
			v = unwrapRefs(v)
			switch v.T {
			case VChar:
				b = append(b, string(rune(v.N))...)
			case VStr, VString:
				b = append(b, v.Str()...)
			case VBox:
				b = append(b, v.R.(*Box).V.Str()...)
			default:
				fail(pos, "a value of type `String` cannot be built from an iterator over `%s`", in.typeName(v))
			}
		}
	case resultDef, optionDef:
		var failed Value
		hasFailed := false
		inner := &funcIter{next: func(in *Interp, want *Ty) (Value, bool) {
			if hasFailed {
				return Value{}, false
			}
			v, ok := it.Next(in, nil)
			if !ok {
				return Value{}, false
			}
			payload, cont := tryBranch(v)
			if !cont {
				failed, hasFailed = v, true
				return Value{}, false
			}
			return payload, true
		}}
		r := in.collect(inner, t.arg(0), pos)
		if hasFailed {
			return failed
		}
		if t.Def == optionDef {
			return someV(r)
		}
		return okV(r)
	case boxDef:
		v := in.collectVec(it, t.arg(0).arg(0))
		return boxV(Value{T: VSlice, R: v.R})
	case arrayDef, sliceDef:
		return in.collectVec(it, t.arg(0))
	}
	if f := collectors[t.Def.Name]; f != nil && t.Def.Kind == TDNative {
		return f(in, it, t, pos)
	}
	// User FromIterator impls. With several (syn's Punctuated collects T and
	// Pair<T, P>), the items are gathered first and the impl whose trait
	// argument the first item's type matches builds the value.
	var fromImpls []*Impl
	for _, im := range t.Def.Impls {
		if im.Trait != nil && im.Trait.Name == "FromIterator" && im.Fns["from_iter"] != nil && in.implMatchesTy(im, t) {
			fromImpls = append(fromImpls, im)
		}
	}
	if len(fromImpls) > 1 {
		var items []Value
		for {
			v, ok := it.Next(in, nil)
			if !ok {
				break
			}
			items = append(items, v)
		}
		pick := fromImpls[0]
		if len(items) > 0 {
			vt := in.valueTy(items[0])
			for _, im := range fromImpls {
				if in.implMatchesTraitArgs(im, []*Ty{vt}) {
					pick = im
					break
				}
			}
		}
		return in.callUser(pick.Fns["from_iter"], []Value{iterV(newSliceIter(items, iterValue))}, in.implTyArgs(pick, t, nil), t, t, pos)
	}
	if f, im, _, _ := in.findAssoc(t, "from_iter", nil); f != nil {
		return in.callUser(f, []Value{iterV(it)}, in.implTyArgs(im, t, nil), t, t, pos)
	}
	fail(pos, "a value of type `%s` cannot be built from an iterator", t)
	return unitV
}

func (in *Interp) collectVec(it Iter, et *Ty) Value {
	var out []Value
	if l, ok := it.(lenIter); ok {
		if n := l.Len(); n < 1<<20 {
			out = make([]Value, 0, n)
		}
	}
	for {
		v, ok := it.Next(in, et)
		if !ok {
			break
		}
		if et != nil && needsCoerce(v) {
			v = in.coerce(v, et)
		}
		out = append(out, v)
	}
	return vecV(out)
}

// sortValues sorts values with a comparison function (stable).
func (in *Interp) sortValues(vals []Value, less func(a, b Value) int) {
	sort.SliceStable(vals, func(i, j int) bool { return less(vals[i], vals[j]) < 0 })
}
