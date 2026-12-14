package interp

import (
	"sort"

	"github.com/TechDufus/go-rust/syntax"
)

// Drop support. Everything here is inert unless the program contains an
// `impl Drop`, so programs without destructors pay nothing.

type dropEntry struct {
	cell *Value
}

// movedV marks a place whose value has been moved out.
var movedV = Value{T: VUnit, K: 1}

func isMoved(v Value) bool { return v.T == VUnit && v.K == 1 }

// trackDrop registers a binding for drop at scope exit. Bindings that hold
// no destructor yet but may receive one later (empty Vec, None, ...) are
// registered too: the cell's content at scope exit is what gets dropped.
func (in *Interp) trackDrop(fr *Frame, cell *Value, v Value) {
	if !in.g.anyDrop {
		return
	}
	in.claiming = true
	nd := in.needsDrop(v, 0)
	in.claiming = false
	if !(nd || mayHoldDrop(v, 0)) {
		return
	}
	fr.drops = append(fr.drops, dropEntry{cell: cell})
}

// trackSelfDrop registers a by-value receiver for drop at function exit. The
// receiver does not take ownership of lock guards inside it (they stay
// statement temporaries unless the callee binds them).
func (in *Interp) trackSelfDrop(fr *Frame, cell *Value, v Value) {
	if !in.g.anyDrop || !(in.needsDrop(v, 0) || mayHoldDrop(v, 0)) {
		return
	}
	fr.drops = append(fr.drops, dropEntry{cell: cell})
}

// claimGuards makes the lock guards inside v owned by the place v is being
// stored into, so they are not released at the end of the statement.
func (in *Interp) claimGuards(v Value) {
	if len(in.tempGuards) == 0 {
		return
	}
	in.claiming = true
	in.needsDrop(v, 0)
	in.claiming = false
}

// tempGuard is a lock guard that exists only as a statement temporary until
// a binding claims it; unclaimed guards are released when the statement ends.
type tempGuard interface{ sweep() }

func (in *Interp) sweepGuards(mark int) {
	for _, g := range in.tempGuards[mark:] {
		g.sweep()
	}
	clear(in.tempGuards[mark:])
	in.tempGuards = in.tempGuards[:mark]
}

// mayHoldDrop reports whether v is (or contains) an empty container or None
// that could later be filled with values needing drop glue.
func mayHoldDrop(v Value, depth int) bool {
	if depth > 4 {
		return false
	}
	switch v.T {
	case VVec, VArray:
		e := v.List().E
		return len(e) == 0 || mayHoldDrop(e[0], depth+1) || mayHoldDrop(e[len(e)-1], depth+1)
	case VBox:
		return mayHoldDrop(v.R.(*Box).V, depth+1)
	case VEnum:
		en := v.Enum()
		if en.Def == optionDef && en.V == 0 {
			return true
		}
		for _, f := range en.F {
			if mayHoldDrop(f, depth+1) {
				return true
			}
		}
	case VStruct:
		for _, f := range v.Struct().F {
			if mayHoldDrop(f, depth+1) {
				return true
			}
		}
	case VTuple:
		for _, f := range v.List().E {
			if mayHoldDrop(f, depth+1) {
				return true
			}
		}
	case VNative:
		// A cell whose content is replaced in place (`*cell.get() = Some(w)`,
		// `Cell::set`, `RefCell::replace`): an empty one may hold a value
		// with a destructor by the time its owner goes out of scope.
		switch c := v.R.(type) {
		case *UnsafeCellObj:
			return mayHoldDrop(c.val, depth+1)
		case *CellObj:
			return c.place == nil && mayHoldDrop(c.val, depth+1)
		case *RefCellObj:
			return mayHoldDrop(c.val, depth+1)
		case *MutexObj:
			return mayHoldDrop(c.val, depth+1)
		case *RwObj:
			return mayHoldDrop(c.val, depth+1)
		}
	}
	return false
}

// aliasHazard reports whether v contains a heap object shared between copies
// of the value (Vec, Box) that may later receive values with destructors:
// moving such a value out of a place must retire the place, or both owners
// would drop what is later put in.
func aliasHazard(v Value, depth int) bool {
	if depth > 4 {
		return false
	}
	switch v.T {
	case VVec, VBox:
		return mayHoldDrop(v, depth)
	case VEnum:
		for _, f := range v.Enum().F {
			if aliasHazard(f, depth+1) {
				return true
			}
		}
	case VStruct:
		for _, f := range v.Struct().F {
			if aliasHazard(f, depth+1) {
				return true
			}
		}
	case VTuple, VArray:
		e := v.List().E
		if v.T == VArray && len(e) > 0 && isScalar(e[0].T) {
			return false
		}
		for _, f := range e {
			if aliasHazard(f, depth+1) {
				return true
			}
		}
	}
	return false
}

// runDrops drops tracked bindings registered after mark, in reverse order.
func (in *Interp) runDrops(fr *Frame, mark int) {
	// Preserve control flow state across destructors.
	ctl, label, cv := in.ctl, in.label, in.ctlVal
	in.ctl = ctlNone
	for i := len(fr.drops) - 1; i >= mark; i-- {
		cell := fr.drops[i].cell
		v := *cell
		*cell = movedV
		in.dropValue(v)
	}
	fr.drops = fr.drops[:mark]
	in.ctl, in.label, in.ctlVal = ctl, label, cv
}

// markMoved records a move out of a local when the value owns a destructor.
func (in *Interp) markMoved(cell *Value) {
	if in.g.anyDrop && (in.needsDrop(*cell, 0) || aliasHazard(*cell, 0)) {
		*cell = movedV
	}
}

// moveRec records one by-move pattern binding: dst received (a copy of) the
// value at src.
type moveRec struct{ src, dst *Value }

// commitMoves finalizes the by-move pattern bindings recorded since mark:
// the matched-out places no longer own their values, so their destructors
// must not run again, and the bindings become owners registered for drop in
// fr. discardMoves forgets them (the pattern did not match).
func (in *Interp) commitMoves(fr *Frame, mark int) {
	for _, m := range in.moves[mark:] {
		in.markMoved(m.src)
		in.trackDrop(fr, m.dst, *m.dst)
	}
	in.moves = in.moves[:mark]
}

func (in *Interp) discardMoves(mark int) { in.moves = in.moves[:mark] }

// tempCell stores v in a fresh cell. When v owns a destructor the cell is
// registered as a temporary dropped at the end of the enclosing statement
// (unless something moves the value out first).
func (in *Interp) tempCell(v Value, fr *Frame) *Value {
	cell := new(Value)
	*cell = v
	if in.g.anyDrop && v.T != VRef && !isGuard(v) && in.needsDrop(v, 0) {
		fr.temps = append(fr.temps, cell)
	}
	return cell
}

// isGuard reports whether v is a RefCell borrow guard, which only counts as
// a live borrow once bound to a variable.
func isGuard(v Value) bool {
	if v.T != VNative {
		return false
	}
	_, ok := v.R.(*RefGuard)
	return ok
}

// dropTemps drops the temporaries (`&expr` operands) created since mark.
func (in *Interp) dropTemps(fr *Frame, mark int) {
	ctl, label, cv := in.ctl, in.label, in.ctlVal
	in.ctl = ctlNone
	for i := len(fr.temps) - 1; i >= mark; i-- {
		cell := fr.temps[i]
		v := *cell
		if !isMoved(v) {
			in.dropValue(v)
		}
	}
	fr.temps = fr.temps[:mark]
	in.ctl, in.label, in.ctlVal = ctl, label, cv
}

// dropTemp drops a discarded temporary.
func (in *Interp) dropTemp(v Value) {
	if in.g.anyDrop && v.T != VRef && in.needsDrop(v, 0) {
		in.dropValue(v)
	}
}

// dropMoved drops a value passed to std::mem::drop.
func (in *Interp) dropMoved(v Value) {
	if in.g.anyDrop && v.T != VRef {
		in.dropValue(v)
	}
}

// forget prevents a value's destructor from running (mem::forget).
func (in *Interp) forget(v Value) {}

func (in *Interp) needsDrop(v Value, depth int) bool {
	if depth > 8 {
		return false
	}
	switch v.T {
	case VStruct:
		s := v.Struct()
		if in.defHasDrop(s.Def) {
			return true
		}
		for _, f := range s.F {
			if in.needsDrop(f, depth+1) {
				return true
			}
		}
	case VEnum:
		en := v.Enum()
		if in.defHasDrop(en.Def) {
			return true
		}
		for _, f := range en.F {
			if in.needsDrop(f, depth+1) {
				return true
			}
		}
	case VTuple, VArray, VVec:
		e := v.List().E
		if v.T != VTuple && len(e) > 0 && isScalar(e[0].T) {
			return false // homogeneous list of plain data
		}
		for _, x := range e {
			if in.needsDrop(x, depth+1) {
				return true
			}
		}
	case VBox:
		return in.needsDrop(v.R.(*Box).V, depth+1)
	case VNative:
		if d, ok := v.R.(dropper); ok {
			return d.needsDrop(in, depth+1)
		}
	case VFn:
		c := v.R.(*Callable)
		if c.Kind == CClosure && c.Closure.expr.Move {
			for _, b := range c.Closure.captured {
				if in.needsDrop(*b.cell, depth+1) {
					return true
				}
			}
		}
	}
	return false
}

func (in *Interp) defHasDrop(d *TypeDef) bool {
	if d.hasDrop == 0 {
		d.hasDrop = -1
		for _, im := range d.Impls {
			if im.Trait != nil && im.Trait.Name == "Drop" {
				d.hasDrop = 1
			}
		}
	}
	return d.hasDrop == 1
}

// dropper is implemented by natives that own values (collections, Rc).
type dropper interface {
	needsDrop(in *Interp, depth int) bool
	drop(in *Interp)
}

// dropValue runs destructors for v and everything it owns.
func (in *Interp) dropValue(v Value) {
	switch v.T {
	case VStruct:
		if in.defHasDrop(v.Struct().Def) {
			v = in.callDrop(v)
		}
		for _, f := range v.Struct().F {
			if !isMoved(f) {
				in.dropValue(f)
			}
		}
	case VEnum:
		if in.defHasDrop(v.Enum().Def) {
			v = in.callDrop(v)
		}
		if v.T == VEnum {
			for _, f := range v.Enum().F {
				in.dropValue(f)
			}
		}
	case VTuple, VArray, VVec:
		e := v.List().E
		if v.T != VTuple && len(e) > 0 && isScalar(e[0].T) {
			return
		}
		for _, x := range e {
			if !isMoved(x) {
				in.dropValue(x)
			}
		}
	case VBox:
		in.dropValue(v.R.(*Box).V)
	case VNative:
		if d, ok := v.R.(dropper); ok {
			d.drop(in)
		}
	case VFn:
		c := v.R.(*Callable)
		if c.Kind == CClosure && c.Closure.expr.Move {
			for _, b := range c.Closure.captured {
				if !isMoved(*b.cell) && !c.Closure.unowned[b.cell] {
					in.dropValue(*b.cell)
				}
			}
		}
	}
}

// callDrop runs v's Drop::drop and returns the value left in place
// afterwards: the destructor may have replaced it (mem::replace(self, ..)),
// and it is the replacement whose fields are torn down.
func (in *Interp) callDrop(v Value) Value {
	var def *TypeDef
	if v.T == VStruct {
		def = v.Struct().Def
	} else {
		def = v.Enum().Def
	}
	m := in.userTraitMethod(def, "Drop", "drop")
	if m == nil {
		return v
	}
	cell := new(Value)
	*cell = v
	in.invokeMethod(m, refV(cell, true), nil, nil, syntax.Pos{})
	return *cell
}

// scanExtended records the `&temp` operands of a `let` initializer whose
// temporaries are extended to the enclosing block (`let x = &make();`,
// `let p = (&a(), S { r: &b() });`).
func (in *Interp) scanExtended(s *syntax.LetStmt) {
	g := in.g
	if g.extScanned[s] {
		return
	}
	if g.extScanned == nil {
		g.extScanned = map[*syntax.LetStmt]bool{}
		g.extended = map[syntax.Expr]*syntax.LetStmt{}
	}
	g.extScanned[s] = true
	g.markExtended(s.Init, s)
}

func (g *Global) markExtended(e syntax.Expr, s *syntax.LetStmt) {
	switch e := e.(type) {
	case *syntax.RefExpr:
		if e.Raw {
			return
		}
		if !isPlaceExpr(e.X) {
			g.extended[e] = s
			g.markExtended(e.X, s)
			return
		}
		// `&temp().field` / `&[temp()][0]`: the base temporary is extended.
		b := e.X
	chain:
		for {
			switch x := b.(type) {
			case *syntax.ParenExpr:
				b = x.X
			case *syntax.FieldExpr:
				b = x.X
			case *syntax.IndexExpr:
				b = x.X
			default:
				break chain
			}
		}
		if !isPlaceExpr(b) {
			g.extended[b] = s
			g.markExtended(b, s)
		}
	case *syntax.ParenExpr:
		g.markExtended(e.X, s)
	case *syntax.CastExpr:
		g.markExtended(e.X, s)
	case *syntax.TupleExpr:
		for _, x := range e.Elems {
			g.markExtended(x, s)
		}
	case *syntax.ArrayExpr:
		for _, x := range e.Elems {
			g.markExtended(x, s)
		}
	case *syntax.StructExpr:
		for _, f := range e.Fields {
			g.markExtended(f.Value, s)
		}
	case *syntax.BlockExpr:
		if n := len(e.Stmts); n > 0 {
			if st, ok := e.Stmts[n-1].(*syntax.ExprStmt); ok && !st.Semi {
				g.markExtended(st.Expr, s)
			}
		}
	}
}

// consumesSelf lists native methods taking `self` by value on owning
// containers: the receiver place no longer owns its contents afterwards.
var consumesSelf = map[string]bool{
	"into_iter": true, "into_keys": true, "into_values": true, "into_sorted_vec": true,
	"into_vec": true, "into_boxed_slice": true, "into_inner": true,
}

// iterSelfAdapters are Iterator adapters taking `self` by value: the
// adapter owns its source, so a temporary source iterator
// (`v.into_iter().flatten()` returned from a fn) is not dropped at the end
// of its statement.
var iterSelfAdapters = map[string]bool{
	"map": true, "filter": true, "filter_map": true, "flat_map": true, "flatten": true,
	"chain": true, "zip": true, "enumerate": true, "take": true, "skip": true,
	"take_while": true, "skip_while": true, "map_while": true, "peekable": true,
	"rev": true, "cloned": true, "copied": true, "fuse": true, "inspect": true,
	"step_by": true, "scan": true, "cycle": true,
}

func iterAdapterTakesSelf(v Value, method string) bool {
	if !iterSelfAdapters[method] || v.T != VNative {
		return false
	}
	_, ok := v.R.(*IterObj)
	return ok
}

// dropIter drops the items an owning iterator has not yet yielded.
func (in *Interp) dropIter(it Iter) {
	if d, ok := it.(dropper); ok {
		d.drop(in)
	}
}

func (o *IterObj) needsDrop(in *Interp, depth int) bool {
	d, ok := o.it.(dropper)
	return ok && d.needsDrop(in, depth)
}

func (o *IterObj) drop(in *Interp) { in.dropIter(o.it) }

// An iterator over owned elements owns the ones it has not yielded yet.
func (s *sliceIter) needsDrop(in *Interp, depth int) bool {
	if s.mode != iterValue {
		return false
	}
	for k := s.i; k < s.j && k < s.i+16; k++ {
		if in.needsDrop(s.elems[k], depth+1) {
			return true
		}
	}
	return false
}

func (s *sliceIter) drop(in *Interp) {
	if s.mode != iterValue {
		return
	}
	i, j := s.i, s.j
	s.i = s.j
	for k := i; k < j; k++ {
		if !isMoved(s.elems[k]) {
			in.dropValue(s.elems[k])
		}
	}
}

// Iterator adapters own their source: dropping the adapter drops whatever
// the source has not yielded yet.
func srcNeedsDrop(in *Interp, depth int, its ...Iter) bool {
	for _, it := range its {
		if d, ok := it.(dropper); ok && d.needsDrop(in, depth) {
			return true
		}
	}
	return false
}

func (m *mapIter) needsDrop(in *Interp, d int) bool       { return srcNeedsDrop(in, d, m.src) }
func (m *mapIter) drop(in *Interp)                        { in.dropIter(m.src) }
func (m *filterIter) needsDrop(in *Interp, d int) bool    { return srcNeedsDrop(in, d, m.src) }
func (m *filterIter) drop(in *Interp)                     { in.dropIter(m.src) }
func (m *enumerateIter) needsDrop(in *Interp, d int) bool { return srcNeedsDrop(in, d, m.src) }
func (m *enumerateIter) drop(in *Interp)                  { in.dropIter(m.src) }
func (s *skipIter) needsDrop(in *Interp, d int) bool      { return srcNeedsDrop(in, d, s.src) }
func (s *skipIter) drop(in *Interp)                       { in.dropIter(s.src) }
func (t *takeIter) needsDrop(in *Interp, d int) bool      { return srcNeedsDrop(in, d, t.src) }
func (t *takeIter) drop(in *Interp)                       { in.dropIter(t.src) }
func (t *takeWhileIter) needsDrop(in *Interp, d int) bool { return srcNeedsDrop(in, d, t.src) }
func (t *takeWhileIter) drop(in *Interp)                  { in.dropIter(t.src) }
func (t *skipWhileIter) needsDrop(in *Interp, d int) bool { return srcNeedsDrop(in, d, t.src) }
func (t *skipWhileIter) drop(in *Interp)                  { in.dropIter(t.src) }
func (s *stepByIter) needsDrop(in *Interp, d int) bool    { return srcNeedsDrop(in, d, s.src) }
func (s *stepByIter) drop(in *Interp)                     { in.dropIter(s.src) }
func (r *revIter) needsDrop(in *Interp, d int) bool       { return srcNeedsDrop(in, d, r.src) }
func (r *revIter) drop(in *Interp)                        { in.dropIter(r.src) }
func (z *zipIter) needsDrop(in *Interp, d int) bool       { return srcNeedsDrop(in, d, z.a, z.b) }
func (z *zipIter) drop(in *Interp)                        { in.dropIter(z.a); in.dropIter(z.b) }
func (c *chainIter) needsDrop(in *Interp, d int) bool {
	return srcNeedsDrop(in, d, c.a, c.b)
}
func (c *chainIter) drop(in *Interp) {
	in.dropIter(c.a)
	if c.b != nil {
		in.dropIter(c.b)
	}
}

func (p *peekableIter) needsDrop(in *Interp, d int) bool {
	return p.has && p.peeked != nil && in.needsDrop(*p.peeked, d+1) || srcNeedsDrop(in, d, p.src)
}
func (p *peekableIter) drop(in *Interp) {
	if p.has && p.peeked != nil {
		in.dropValue(*p.peeked)
		p.has = false
	}
	in.dropIter(p.src)
}

// dropPartial drops the already evaluated operands of an expression that
// was cut short by `break`/`return`/`?`, last evaluated first.
func (in *Interp) dropPartial(vals []Value) {
	if !in.g.anyDrop || len(vals) == 0 {
		return
	}
	ctl, label, cv := in.ctl, in.label, in.ctlVal
	in.ctl = ctlNone
	for i := len(vals) - 1; i >= 0; i-- {
		in.dropTemp(vals[i])
	}
	in.ctl, in.label, in.ctlVal = ctl, label, cv
}

// patBindings appends the binding identifiers of p in the order of their
// first occurrence (the first alternative of an or-pattern is the primary
// one), which is the order the bindings are declared, and so dropped in
// reverse.
func (in *Interp) patBindings(p syntax.Pat, fr *Frame, out []*syntax.IdentPat) []*syntax.IdentPat {
	switch p := p.(type) {
	case *syntax.IdentPat:
		if in.identIsBinding(p, fr) {
			out = append(out, p)
			if p.Sub != nil {
				out = in.patBindings(p.Sub, fr, out)
			}
		}
	case *syntax.ParenPat:
		return in.patBindings(p.Elem, fr, out)
	case *syntax.BoxPat:
		return in.patBindings(p.Elem, fr, out)
	case *syntax.RefPat:
		return in.patBindings(p.Elem, fr, out)
	case *syntax.OrPat:
		return in.patBindings(p.Alts[0], fr, out)
	case *syntax.TuplePat:
		for _, e := range p.Elems {
			out = in.patBindings(e, fr, out)
		}
	case *syntax.SlicePat:
		for _, e := range p.Elems {
			out = in.patBindings(e, fr, out)
		}
	case *syntax.TupleStructPat:
		for _, e := range p.Elems {
			out = in.patBindings(e, fr, out)
		}
	case *syntax.StructPat:
		for _, f := range p.Fields {
			out = in.patBindings(f.Pat, fr, out)
		}
	case *syntax.MacroPat:
		return in.patBindings(in.expandPatMacro(p.Mac, fr), fr, out)
	}
	return out
}

// orderMoves reorders the by-move bindings recorded since mm (bound at
// fr.vars[mark:] by a non-primary alternative of an or-pattern) into the
// binding order of the primary alternative.
func (in *Interp) orderMoves(primary syntax.Pat, fr *Frame, mark, mm int) {
	names := in.patBindings(primary, fr, nil)
	rank := func(dst *Value) int {
		for _, b := range fr.vars[mark:] {
			if b.cell == dst {
				for i, n := range names {
					if n.Name == b.name && n.Mark == b.mark {
						return i
					}
				}
			}
		}
		return len(names)
	}
	seg := in.moves[mm:]
	sort.SliceStable(seg, func(i, j int) bool { return rank(seg[i].dst) < rank(seg[j].dst) })
}

// flushExt hands the extended temporaries created since ext0 over to the
// enclosing block: they drop with the bindings of the `let` that extended
// them (after the bindings themselves).
func (in *Interp) flushExt(fr *Frame, ext0 int) {
	if len(fr.ext) > ext0 {
		fr.drops = append(fr.drops, fr.ext[ext0:]...)
		fr.ext = fr.ext[:ext0]
	}
}

// patHasRef reports whether p contains a `ref`/`ref mut` binding.
func patHasRef(p syntax.Pat) bool {
	switch p := p.(type) {
	case *syntax.IdentPat:
		return p.ByRef || p.Sub != nil && patHasRef(p.Sub)
	case *syntax.ParenPat:
		return patHasRef(p.Elem)
	case *syntax.BoxPat:
		return patHasRef(p.Elem)
	case *syntax.RefPat:
		return patHasRef(p.Elem)
	case *syntax.OrPat:
		for _, a := range p.Alts {
			if patHasRef(a) {
				return true
			}
		}
	case *syntax.TuplePat:
		return anyPatHasRef(p.Elems)
	case *syntax.SlicePat:
		return anyPatHasRef(p.Elems)
	case *syntax.TupleStructPat:
		return anyPatHasRef(p.Elems)
	case *syntax.StructPat:
		for _, f := range p.Fields {
			if patHasRef(f.Pat) {
				return true
			}
		}
	}
	return false
}

func anyPatHasRef(ps []syntax.Pat) bool {
	for _, p := range ps {
		if patHasRef(p) {
			return true
		}
	}
	return false
}

// pureLHS reports whether evaluating the assignment target e can have no
// side effects (a path, field, deref or literal/path index chain).
func pureLHS(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.PathExpr:
		return true
	case *syntax.ParenExpr:
		return pureLHS(e.X)
	case *syntax.FieldExpr:
		return pureLHS(e.X)
	case *syntax.UnaryExpr:
		return e.Op == "*" && pureLHS(e.X)
	case *syntax.IndexExpr:
		switch e.Index.(type) {
		case *syntax.LitExpr, *syntax.PathExpr:
			return pureLHS(e.X)
		}
	}
	return false
}

// isScalar reports whether a value kind holds plain data that never owns a
// destructor.
func isScalar(t VK) bool {
	switch t {
	case VBool, VChar, VInt, VFloat, VStr, VString, VRef, VPtr:
		return true
	}
	return false
}
