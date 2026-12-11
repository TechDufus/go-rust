package interp

import (
	"sort"
	"strings"
	"sync"

	"github.com/TechDufus/go-rust/syntax"
)

// HashMap, HashSet, BTreeMap and BTreeSet share one runtime object (CollObj)
// over a kvStore; the type name selects the method table.

// CollObj is a HashMap, HashSet, BTreeMap or BTreeSet.
type CollObj struct {
	name   string
	s      kvStore
	kt, vt *Ty
	typed  bool
}

func (c *CollObj) TypeName() string { return c.name }

func (c *CollObj) isSet() bool { return c.name == "HashSet" || c.name == "BTreeSet" }

func (c *CollObj) tree() *treeStore { return c.s.(*treeStore) }

func newColl(name string) *CollObj {
	c := &CollObj{name: name}
	if strings.HasPrefix(name, "BTree") {
		c.s = &treeStore{}
	} else {
		c.s = newHashStore()
	}
	return c
}

func collOf(recv *Value) *CollObj { return recv.R.(*CollObj) }

// nativeArgWants gives the expected argument types of a native method that
// stores elements, from the receiver's declared element types: `m.insert(
// K, V)`, `s.insert(T)`, `v.push(T)`, `v.insert(i, T)`. Arguments such as
// `Named::new(..)` (returning Self) are typed by them.
func nativeArgWants(recv *Value, method string, n int) []*Ty {
	v := unwrapRefs(*recv)
	switch v.T {
	case VVec:
		el := v.List().Elem
		if el == nil {
			return nil
		}
		switch {
		case n == 1 && (method == "push" || method == "push_back" || method == "push_front"):
			return []*Ty{el}
		case n == 2 && method == "insert":
			return []*Ty{nil, el}
		}
	case VNative:
		switch o := v.R.(type) {
		case *DequeObj:
			switch {
			case n == 1 && (method == "push_back" || method == "push_front") && o.et.known():
				return []*Ty{o.et}
			case n == 2 && method == "insert" && o.et.known():
				return []*Ty{nil, o.et}
			}
		case *HeapObj:
			if n == 1 && method == "push" && o.et.known() {
				return []*Ty{o.et}
			}
		case *CollObj:
			if method != "insert" {
				return nil
			}
			if o.isSet() && n == 1 && o.kt.known() {
				return []*Ty{o.kt}
			}
			if !o.isSet() && n == 2 && (o.kt.known() || o.vt.known()) {
				return []*Ty{o.kt, o.vt}
			}
		}
	}
	return nil
}

// setTy records the element types announced by an expected type.
func (c *CollObj) setTy(want *Ty) {
	if !want.known() || want.Def.Name != c.name {
		return
	}
	if k := want.arg(0); k.known() {
		c.kt = k
	}
	if !c.isSet() {
		if v := want.arg(1); v.known() {
			c.vt = v
		}
	}
	c.typed = c.kt.known() && (c.isSet() || c.vt.known())
}

func hasUntyped(v Value) bool {
	switch v.T {
	case VInt:
		return v.K == uint8(IUnk)
	case VFloat:
		return v.K == FUnk
	case VTuple:
		for _, e := range v.List().E {
			if hasUntyped(e) {
				return true
			}
		}
	}
	return false
}

func coerceToSample(v, s Value) Value {
	s = unwrapRefs(s)
	switch v.T {
	case VInt, VFloat:
		return coerceLike(v, s)
	case VTuple:
		if s.T == VTuple && len(s.List().E) == len(v.List().E) {
			l, sl := v.List(), s.List()
			for i := range l.E {
				l.E[i] = coerceToSample(l.E[i], sl.E[i])
			}
		}
	}
	return v
}

// fit gives untyped literals the type of the collection's elements.
func (c *CollObj) fit(in *Interp, v Value, t *Ty, key bool) Value {
	if !hasUntyped(v) {
		return v
	}
	if t.known() {
		return in.coerce(v, t)
	}
	s := c.s.first()
	if s == nil {
		return v
	}
	if key {
		return coerceToSample(v, s.k)
	}
	return coerceToSample(v, s.v)
}

// own turns a borrowed item (Extend<&T>) into an owned copy when the
// collection stores owned values.
func (c *CollObj) own(v Value, t *Ty, key bool) Value {
	if v.T != VRef {
		return v
	}
	if t.known() {
		if t.Def == refDef {
			return v
		}
		return copyVal(unwrapRefs(v))
	}
	if s := c.s.first(); s != nil {
		sv := s.k
		if !key {
			sv = s.v
		}
		if sv.T != VRef {
			return copyVal(unwrapRefs(v))
		}
	}
	return v
}

func (c *CollObj) fitKey(in *Interp, v Value) Value { return c.fit(in, v, c.kt, true) }
func (c *CollObj) fitVal(in *Interp, v Value) Value { return c.fit(in, v, c.vt, false) }

// addItem inserts a collected/extended item.
func (c *CollObj) addItem(in *Interp, v Value, pos syntax.Pos, own bool) {
	if c.isSet() {
		if own {
			v = c.own(v, c.kt, true)
		}
		c.s.put(in, c.fitKey(in, v), unitV, pos)
		return
	}
	if v.T == VRef {
		v = *v.Ref()
	}
	if v.T != VTuple || len(v.List().E) != 2 {
		fail(pos, "a `%s` can only be built from an iterator over `(K, V)` pairs", c.name)
	}
	l := v.List().E
	k, val := l[0], l[1]
	if own {
		k = c.own(k, c.kt, true)
		val = c.own(val, c.vt, false)
	}
	c.s.put(in, c.fitKey(in, k), c.fitVal(in, val), pos)
}

func (c *CollObj) extendFrom(in *Interp, it Iter, pos syntax.Pos, own bool) {
	for {
		v, ok := it.Next(in, nil)
		if !ok {
			return
		}
		c.addItem(in, v, pos, own)
	}
}

func (c *CollObj) defaultVal(in *Interp, pos syntax.Pos) Value {
	if c.vt.known() {
		return in.defaultFor(c.vt, pos)
	}
	if s := c.s.first(); s != nil {
		return in.defaultFor(in.valueTy(s.v), pos)
	}
	return Value{T: VInt, K: uint8(IUnk)}
}

func (c *CollObj) iter(kind int, mode iterMode) *kvIter {
	return &kvIter{s: c.s.src(), f: kvItem(kind, mode)}
}

// ---------------------------------------------------------------------------
// Native hooks

func (c *CollObj) intoIter(in *Interp, mode iterMode, pos syntax.Pos) Iter {
	if c.isSet() {
		return c.iter(kindKey, mode)
	}
	return c.iter(kindPair, mode)
}

func (c *CollObj) index(in *Interp, idx Value, pos syntax.Pos) *Value {
	if c.isSet() {
		fail(pos, "cannot index into a value of type `%s`", c.name)
	}
	e := c.s.find(in, idx, pos)
	if e == nil {
		in.panicf(pos, "no entry found for key")
	}
	return &e.v
}

func (c *CollObj) clone(in *Interp, pos syntax.Pos) Value {
	n := &CollObj{name: c.name, s: c.s.fresh(), kt: c.kt, vt: c.vt, typed: c.typed}
	s := c.s.src()
	for e := s.next(); e != nil; e = s.next() {
		n.s.adopt(&kvEnt{k: in.cloneValue(e.k, pos), v: in.cloneValue(e.v, pos), hk: e.hk})
	}
	return nativeV(n)
}

func (c *CollObj) valueTy(in *Interp) *Ty {
	kt, vt := c.kt, c.vt
	s := c.s.first()
	if !kt.known() {
		kt = inferTy
		if s != nil {
			kt = in.valueTy(s.k)
		}
	}
	if c.isSet() {
		return defTy(nativeDefs[c.name], kt)
	}
	if !vt.known() {
		vt = inferTy
		if s != nil {
			vt = in.valueTy(s.v)
		}
	}
	return defTy(nativeDefs[c.name], kt, vt)
}

func (c *CollObj) coerceElems(in *Interp, t *Ty) {
	if c.typed || !t.known() || t.Def.Name != c.name {
		return
	}
	kt, vt := c.kt, c.vt
	c.setTy(t)
	if c.s.size() == 0 || (c.kt == kt && c.vt == vt) {
		return
	}
	s := c.s.src()
	for e := s.next(); e != nil; e = s.next() {
		if c.kt.known() {
			e.k = in.coerce(e.k, c.kt)
		}
		if c.vt.known() {
			e.v = in.coerce(e.v, c.vt)
		}
	}
}

func (c *CollObj) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	other = unwrapRefs(other)
	o, ok := other.R.(*CollObj)
	if other.T != VNative || !ok || o.name != c.name {
		return false, true
	}
	if c.s.size() != o.s.size() {
		return false, true
	}
	s := c.s.src()
	for e := s.next(); e != nil; e = s.next() {
		f := o.s.find(in, e.k, pos)
		if f == nil {
			return false, true
		}
		if !c.isSet() && !in.valEq(e.v, f.v, pos) {
			return false, true
		}
	}
	return true, true
}

func (c *CollObj) cmp(in *Interp, other Value, pos syntax.Pos) (int, bool) {
	other = unwrapRefs(other)
	o, ok := other.R.(*CollObj)
	if other.T != VNative || !ok {
		fail(pos, "cannot compare `%s` with `%s`", c.name, in.typeName(other))
	}
	a, b := c.s.src(), o.s.src()
	for {
		ea, eb := a.next(), b.next()
		switch {
		case ea == nil && eb == nil:
			return 0, true
		case ea == nil:
			return -1, true
		case eb == nil:
			return 1, true
		}
		if r := in.keyCmp(ea.k, eb.k, pos); r != 0 {
			return r, true
		}
		if !c.isSet() {
			r, ok := in.valCmp(ea.v, eb.v, pos)
			if !ok {
				return 0, false
			}
			if r != 0 {
				return r, true
			}
		}
	}
}

func (c *CollObj) hashKey(in *Interp, sb *strings.Builder) {
	sb.WriteString(c.name)
	sb.WriteByte('{')
	s := c.s.src()
	for e := s.next(); e != nil; e = s.next() {
		in.writeKey(sb, e.k)
		if !c.isSet() {
			sb.WriteByte('=')
			in.writeKey(sb, e.v)
		}
		sb.WriteByte(',')
	}
	sb.WriteByte('}')
}

// needsDrop is true unconditionally: a collection that is empty when bound
// may own droppable values by the time its scope ends.
func (c *CollObj) needsDrop(in *Interp, depth int) bool { return true }

func (c *CollObj) drop(in *Interp) {
	for _, e := range c.s.take() {
		in.dropValue(e.k)
		in.dropValue(e.v)
	}
}

func (c *CollObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	s := c.s.src()
	debugBraces(sb, st, c.s.size(), func(w *strings.Builder) {
		e := s.next()
		in.debug(w, e.k, st, pos)
		if !c.isSet() {
			w.WriteString(": ")
			in.debug(w, e.v, st, pos)
		}
	})
}

// debugBraces writes `{a, b}` / pretty `{\n    a,\n}` for n items produced
// in order by item.
func debugBraces(sb *strings.Builder, st *fmtState, n int, item func(w *strings.Builder)) {
	if n == 0 {
		sb.WriteString("{}")
		return
	}
	if st.alt {
		sb.WriteString("{\n")
		for range n {
			var w strings.Builder
			item(&w)
			sb.WriteString(indent(w.String()))
			sb.WriteString(",\n")
		}
		sb.WriteString("}")
		return
	}
	sb.WriteString("{")
	for i := range n {
		if i > 0 {
			sb.WriteString(", ")
		}
		item(sb)
	}
	sb.WriteString("}")
}

// ---------------------------------------------------------------------------
// Set algebra

const (
	opUnion = iota
	opInter
	opDiff
	opSym
)

func (c *CollObj) has(in *Interp, k Value, pos syntax.Pos) bool { return c.s.find(in, k, pos) != nil }

func setAlgebra(in *Interp, a, b *CollObj, op int, pos syntax.Pos) []*kvEnt {
	var out []*kvEnt
	if a.s.ordered() {
		ea, eb := entsOf(a.s.src()), entsOf(b.s.src())
		i, j := 0, 0
		onlyA := op == opUnion || op == opDiff || op == opSym
		onlyB := op == opUnion || op == opSym
		both := op == opUnion || op == opInter
		for i < len(ea) && j < len(eb) {
			switch r := in.keyCmp(ea[i].k, eb[j].k, pos); {
			case r < 0:
				if onlyA {
					out = append(out, ea[i])
				}
				i++
			case r > 0:
				if onlyB {
					out = append(out, eb[j])
				}
				j++
			default:
				if both {
					out = append(out, ea[i])
				}
				i++
				j++
			}
		}
		for ; i < len(ea); i++ {
			if onlyA {
				out = append(out, ea[i])
			}
		}
		for ; j < len(eb); j++ {
			if onlyB {
				out = append(out, eb[j])
			}
		}
		return out
	}
	s := a.s.src()
	for e := s.next(); e != nil; e = s.next() {
		in2 := b.has(in, e.k, pos)
		if (op == opInter) == in2 || op == opUnion {
			out = append(out, e)
		}
	}
	if op == opUnion || op == opSym {
		s = b.s.src()
		for e := s.next(); e != nil; e = s.next() {
			if !a.has(in, e.k, pos) {
				out = append(out, e)
			}
		}
	}
	return out
}

// operator implements `&a | &b`, `&a & &b`, `&a - &b` and `&a ^ &b` on sets.
func (c *CollObj) operator(in *Interp, op string, rhs Value, pos syntax.Pos) (Value, bool) {
	if !c.isSet() {
		return Value{}, false
	}
	o, ok := rhs.R.(*CollObj)
	if rhs.T != VNative || !ok || o.name != c.name {
		return Value{}, false
	}
	var k int
	switch op {
	case "|":
		k = opUnion
	case "&":
		k = opInter
	case "-":
		k = opDiff
	case "^":
		k = opSym
	default:
		return Value{}, false
	}
	n := &CollObj{name: c.name, s: c.s.fresh(), kt: c.kt, typed: c.typed}
	for _, e := range setAlgebra(in, c, o, k, pos) {
		n.s.adopt(&kvEnt{k: in.cloneValue(e.k, pos), v: unitV, hk: e.hk})
	}
	return nativeV(n), true
}

func entIterV(es []*kvEnt, kind int, mode iterMode) Value {
	return iterV(&kvIter{s: newSliceSrc(es, len(es)), f: kvItem(kind, mode)})
}

// ---------------------------------------------------------------------------
// Ranges

func boundOf(v Value) rangeBound {
	e := unwrapRefs(v).Enum()
	switch e.Def.Variants[e.V].Name {
	case "Included":
		return rangeBound{e.F[0], included}
	case "Excluded":
		return rangeBound{e.F[0], excluded}
	}
	return rangeBound{}
}

func (in *Interp) parseRange(r Value, pos syntax.Pos) (lo, hi rangeBound) {
	r = unwrapRefs(r)
	switch r.T {
	case VTuple:
		l := r.List().E
		return boundOf(l[0]), boundOf(l[1])
	case VStruct:
		s := r.Struct()
		switch s.Def {
		case rangeDefs["Range"]:
			return rangeBound{s.F[0], included}, rangeBound{s.F[1], excluded}
		case rangeDefs["RangeInclusive"]:
			return rangeBound{s.F[0], included}, rangeBound{s.F[1], included}
		case rangeDefs["RangeFrom"]:
			return rangeBound{s.F[0], included}, rangeBound{}
		case rangeDefs["RangeTo"]:
			return rangeBound{}, rangeBound{s.F[0], excluded}
		case rangeDefs["RangeToInclusive"]:
			return rangeBound{}, rangeBound{s.F[0], included}
		case rangeDefs["RangeFull"]:
			return rangeBound{}, rangeBound{}
		}
	}
	fail(pos, "expected a range, found `%s`", in.typeName(r))
	return
}

// splitOff moves the entries with key >= k into a new collection.
func (c *CollObj) splitOff(in *Interp, k Value, pos syntax.Pos) *CollObj {
	t := c.tree()
	all := t.take()
	idx := sort.Search(len(all), func(i int) bool { return in.keyCmp(all[i].k, k, pos) >= 0 })
	t.fromSorted(all[:idx])
	n := &CollObj{name: c.name, s: &treeStore{}, kt: c.kt, vt: c.vt, typed: c.typed}
	n.tree().fromSorted(all[idx:])
	return n
}

// ---------------------------------------------------------------------------
// Entry API

type OccEntry struct {
	c *CollObj
	e *kvEnt
}

func (*OccEntry) TypeName() string { return "OccupiedEntry" }

type VacEntry struct {
	c *CollObj
	k Value
}

func (*VacEntry) TypeName() string { return "VacantEntry" }

var entryCache struct {
	sync.Mutex
	in  *Interp
	def *TypeDef
}

func entryV(in *Interp, variant int, payload Value) Value {
	entryCache.Lock()
	if entryCache.in != in {
		entryCache.in = in
		entryCache.def = in.stdType("collections::hash_map", "Entry")
	}
	def := entryCache.def
	entryCache.Unlock()
	return Value{T: VEnum, R: &Enum{Def: def, V: variant, F: []Value{payload}}}
}

func entryOf(in *Interp, c *CollObj, k Value, pos syntax.Pos) Value {
	k = c.fitKey(in, k)
	if e := c.s.find(in, k, pos); e != nil {
		return entryV(in, 0, nativeV(&OccEntry{c: c, e: e}))
	}
	return entryV(in, 1, nativeV(&VacEntry{c: c, k: k}))
}

func occ(recv *Value) *OccEntry { return recv.R.(*OccEntry) }
func vac(recv *Value) *VacEntry { return recv.R.(*VacEntry) }

func (v *VacEntry) insert(in *Interp, val Value, pos syntax.Pos) *kvEnt {
	return v.c.s.insertNew(in, v.k, v.c.fitVal(in, val), pos)
}

func init() {
	methods("OccupiedEntry", map[string]NativeMethod{
		"key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(&occ(recv).e.k, false)
		},
		"get": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(&occ(recv).e.v, false)
		},
		"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(&occ(recv).e.v, true)
		},
		"into_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(&occ(recv).e.v, true)
		},
		"insert": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			o := occ(recv)
			old := o.e.v
			o.e.v = o.c.fitVal(in, args[0])
			return old
		},
		"remove": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			o := occ(recv)
			o.c.s.removeEnt(in, o.e, c.pos)
			return o.e.v
		},
		"remove_entry": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			o := occ(recv)
			o.c.s.removeEnt(in, o.e, c.pos)
			return tupleV(o.e.k, o.e.v)
		},
	})
	methods("VacantEntry", map[string]NativeMethod{
		"key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(&vac(recv).k, false)
		},
		"into_key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return vac(recv).k
		},
		"insert": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(&vac(recv).insert(in, args[0], c.pos).v, true)
		},
		"insert_default": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			v := vac(recv)
			return refV(&v.insert(in, v.c.defaultVal(in, c.pos), c.pos).v, true)
		},
	})
}

// ---------------------------------------------------------------------------
// Methods

func (c *CollObj) clearAll(in *Interp) {
	if in.g.anyDrop {
		for _, e := range c.s.take() {
			in.dropTemp(e.k)
			in.dropTemp(e.v)
		}
		return
	}
	c.s.reset()
}

func optEntPair(e *kvEnt, mode iterMode) Value {
	if e == nil {
		return noneV()
	}
	return someV(kvItem(kindPair, mode)(e))
}

func commonMethods() map[string]NativeMethod {
	return map[string]NativeMethod{
		"len": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(collOf(recv).s.size())
		},
		"is_empty": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(collOf(recv).s.size() == 0)
		},
		"clear": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			collOf(recv).clearAll(in)
			return unitV
		},
		"capacity": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(collOf(recv).s.size())
		},
		"reserve":       func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return unitV },
		"shrink_to_fit": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return unitV },
		"shrink_to":     func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return unitV },
		"extend": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			collOf(recv).extendFrom(in, in.intoIter(args[0], c.pos), c.pos, true)
			return unitV
		},
	}
}

func mapMethods() map[string]NativeMethod {
	m := commonMethods()
	for k, f := range map[string]NativeMethod{
		"insert": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			co := collOf(recv)
			old, had := co.s.put(in, co.fitKey(in, args[0]), co.fitVal(in, args[1]), c.pos)
			return optV(old, had)
		},
		"get": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if e := collOf(recv).s.find(in, args[0], c.pos); e != nil {
				return someV(refV(&e.v, false))
			}
			return noneV()
		},
		"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if e := collOf(recv).s.find(in, args[0], c.pos); e != nil {
				return someV(refV(&e.v, true))
			}
			return noneV()
		},
		"get_key_value": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if e := collOf(recv).s.find(in, args[0], c.pos); e != nil {
				return someV(kvItem(kindPair, iterRef)(e))
			}
			return noneV()
		},
		"contains_key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(collOf(recv).s.find(in, args[0], c.pos) != nil)
		},
		"remove": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if e := collOf(recv).s.remove(in, args[0], c.pos); e != nil {
				return someV(e.v)
			}
			return noneV()
		},
		"remove_entry": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if e := collOf(recv).s.remove(in, args[0], c.pos); e != nil {
				return someV(tupleV(e.k, e.v))
			}
			return noneV()
		},
		"entry": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return entryOf(in, collOf(recv), args[0], c.pos)
		},
		"keys": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(collOf(recv).iter(kindKey, iterRef))
		},
		"values": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(collOf(recv).iter(kindVal, iterRef))
		},
		"values_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(collOf(recv).iter(kindVal, iterMut))
		},
		"iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(collOf(recv).iter(kindPair, iterRef))
		},
		"iter_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(collOf(recv).iter(kindPair, iterMut))
		},
		"into_iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(collOf(recv).iter(kindPair, iterValue))
		},
		"into_keys": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(collOf(recv).iter(kindKey, iterValue))
		},
		"into_values": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(collOf(recv).iter(kindVal, iterValue))
		},
		"retain": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			co := collOf(recv)
			var drop []*kvEnt
			s := co.s.src()
			for e := s.next(); e != nil; e = s.next() {
				if in.callValue(args[0], []Value{refV(&e.k, false), refV(&e.v, true)}, boolTy, c.pos).N == 0 {
					drop = append(drop, e)
				}
			}
			for _, e := range drop {
				co.s.removeEnt(in, e, c.pos)
				in.dropTemp(e.k)
				in.dropTemp(e.v)
			}
			return unitV
		},
		"drain": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return entIterV(collOf(recv).s.take(), kindPair, iterValue)
		},
	} {
		m[k] = f
	}
	return m
}

func treeMapMethods() map[string]NativeMethod {
	return map[string]NativeMethod{
		"range": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			lo, hi := in.parseRange(args[0], c.pos)
			return iterV(&kvIter{s: collOf(recv).tree().span(in, lo, hi, c.pos), f: kvItem(kindPair, iterRef)})
		},
		"range_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			lo, hi := in.parseRange(args[0], c.pos)
			return iterV(&kvIter{s: collOf(recv).tree().span(in, lo, hi, c.pos), f: kvItem(kindPair, iterMut)})
		},
		"first_key_value": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return optEntPair(collOf(recv).s.first(), iterRef)
		},
		"last_key_value": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return optEntPair(collOf(recv).tree().last(), iterRef)
		},
		"pop_first": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := collOf(recv).tree().popFirst()
			if e == nil {
				return noneV()
			}
			return someV(tupleV(e.k, e.v))
		},
		"pop_last": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := collOf(recv).tree().popLast()
			if e == nil {
				return noneV()
			}
			return someV(tupleV(e.k, e.v))
		},
		"first_entry": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			co := collOf(recv)
			if e := co.s.first(); e != nil {
				return someV(nativeV(&OccEntry{c: co, e: e}))
			}
			return noneV()
		},
		"last_entry": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			co := collOf(recv)
			if e := co.tree().last(); e != nil {
				return someV(nativeV(&OccEntry{c: co, e: e}))
			}
			return noneV()
		},
		"split_off": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(collOf(recv).splitOff(in, args[0], c.pos))
		},
		"append": appendColl,
	}
}

func appendColl(in *Interp, recv *Value, args []Value, c *callCtx) Value {
	co := collOf(recv)
	other := unwrapRefs(args[0]).R.(*CollObj)
	for _, e := range other.s.take() {
		co.s.put(in, e.k, e.v, c.pos)
	}
	return unitV
}

func setMethods() map[string]NativeMethod {
	m := commonMethods()
	other := func(in *Interp, v Value, c *callCtx) *CollObj {
		o, ok := unwrapRefs(v).R.(*CollObj)
		if !ok {
			fail(c.pos, "expected a set, found `%s`", in.typeName(v))
		}
		return o
	}
	algebra := func(op int) NativeMethod {
		return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return entIterV(setAlgebra(in, collOf(recv), other(in, args[0], c), op, c.pos), kindKey, iterRef)
		}
	}
	for k, f := range map[string]NativeMethod{
		"insert": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			co := collOf(recv)
			k := co.fitKey(in, args[0])
			if co.s.find(in, k, c.pos) != nil {
				return boolV(false)
			}
			co.s.insertNew(in, k, unitV, c.pos)
			return boolV(true)
		},
		"replace": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			co := collOf(recv)
			k := co.fitKey(in, args[0])
			if e := co.s.find(in, k, c.pos); e != nil {
				old := e.k
				e.k = k
				return someV(old)
			}
			co.s.insertNew(in, k, unitV, c.pos)
			return noneV()
		},
		"contains": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(collOf(recv).s.find(in, args[0], c.pos) != nil)
		},
		"get": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if e := collOf(recv).s.find(in, args[0], c.pos); e != nil {
				return someV(refV(&e.k, false))
			}
			return noneV()
		},
		"take": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if e := collOf(recv).s.remove(in, args[0], c.pos); e != nil {
				return someV(e.k)
			}
			return noneV()
		},
		"remove": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(collOf(recv).s.remove(in, args[0], c.pos) != nil)
		},
		"iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(collOf(recv).iter(kindKey, iterRef))
		},
		"into_iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(collOf(recv).iter(kindKey, iterValue))
		},
		"union":                algebra(opUnion),
		"intersection":         algebra(opInter),
		"difference":           algebra(opDiff),
		"symmetric_difference": algebra(opSym),
		"is_subset": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a, b := collOf(recv), other(in, args[0], c)
			if a.s.size() > b.s.size() {
				return boolV(false)
			}
			s := a.s.src()
			for e := s.next(); e != nil; e = s.next() {
				if !b.has(in, e.k, c.pos) {
					return boolV(false)
				}
			}
			return boolV(true)
		},
		"is_superset": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a, b := collOf(recv), other(in, args[0], c)
			if b.s.size() > a.s.size() {
				return boolV(false)
			}
			s := b.s.src()
			for e := s.next(); e != nil; e = s.next() {
				if !a.has(in, e.k, c.pos) {
					return boolV(false)
				}
			}
			return boolV(true)
		},
		"is_disjoint": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a, b := collOf(recv), other(in, args[0], c)
			if a.s.size() > b.s.size() {
				a, b = b, a
			}
			s := a.s.src()
			for e := s.next(); e != nil; e = s.next() {
				if b.has(in, e.k, c.pos) {
					return boolV(false)
				}
			}
			return boolV(true)
		},
		"retain": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			co := collOf(recv)
			var drop []*kvEnt
			s := co.s.src()
			for e := s.next(); e != nil; e = s.next() {
				if in.callValue(args[0], []Value{refV(&e.k, false)}, boolTy, c.pos).N == 0 {
					drop = append(drop, e)
				}
			}
			for _, e := range drop {
				co.s.removeEnt(in, e, c.pos)
				in.dropTemp(e.k)
			}
			return unitV
		},
		"drain": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return entIterV(collOf(recv).s.take(), kindKey, iterValue)
		},
	} {
		m[k] = f
	}
	return m
}

func treeSetMethods() map[string]NativeMethod {
	return map[string]NativeMethod{
		"first": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if e := collOf(recv).s.first(); e != nil {
				return someV(refV(&e.k, false))
			}
			return noneV()
		},
		"last": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if e := collOf(recv).tree().last(); e != nil {
				return someV(refV(&e.k, false))
			}
			return noneV()
		},
		"pop_first": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if e := collOf(recv).tree().popFirst(); e != nil {
				return someV(e.k)
			}
			return noneV()
		},
		"pop_last": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if e := collOf(recv).tree().popLast(); e != nil {
				return someV(e.k)
			}
			return noneV()
		},
		"range": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			lo, hi := in.parseRange(args[0], c.pos)
			return iterV(&kvIter{s: collOf(recv).tree().span(in, lo, hi, c.pos), f: kvItem(kindKey, iterRef)})
		},
		"split_off": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(collOf(recv).splitOff(in, args[0], c.pos))
		},
		"append": appendColl,
	}
}

func collAssoc(name string) map[string]NativeFn {
	mk := func(want *Ty) *CollObj {
		c := newColl(name)
		c.setTy(want)
		return c
	}
	from := func(in *Interp, args []Value, want *Ty) Value {
		c := mk(want)
		c.extendFrom(in, in.intoIter(args[0], syntax.Pos{}), syntax.Pos{}, false)
		return nativeV(c)
	}
	newFn := func(in *Interp, args []Value, want *Ty) Value { return nativeV(mk(want)) }
	fns := map[string]NativeFn{
		"new":           newFn,
		"default":       newFn,
		"with_capacity": newFn,
		"from":          from,
		"from_iter":     from,
	}
	if name == "HashMap" || name == "HashSet" {
		// The interpreter hashes with its own function; a BuildHasher only
		// changes the (unspecified) iteration order.
		fns["with_hasher"] = newFn
		fns["with_capacity_and_hasher"] = newFn
	}
	return fns
}

func init() {
	mm, sm := mapMethods(), setMethods()
	methods("HashMap", mm)
	methods("BTreeMap", mm)
	methods("BTreeMap", treeMapMethods())
	methods("HashSet", sm)
	methods("BTreeSet", sm)
	methods("BTreeSet", treeSetMethods())
	for _, name := range []string{"HashMap", "HashSet", "BTreeMap", "BTreeSet"} {
		name := name
		assocFns(name, collAssoc(name))
		collectors[name] = func(in *Interp, it Iter, t *Ty, pos syntax.Pos) Value {
			c := newColl(name)
			c.setTy(t)
			c.extendFrom(in, it, pos, false)
			return nativeV(c)
		}
	}
}
