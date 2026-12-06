package interp

import "github.com/TechDufus/go-rust/syntax"

// Destructuring a local by parts (E0499, E0502, E0503, E0505): `let (a, ref
// mut b) = y;` uses `y.0` by value and borrows `y.1` mutably, not the whole
// of y, so a live borrow of `y.0` conflicts only with the first binding,
// reported at it, as in rustc.

// partsPat reports whether pattern p destructures a value of type t into
// field places gorust can name: tuple patterns of tuples, struct and
// tuple-struct patterns of that user struct, with plain bindings, `_` and
// `..` inside.
func (ck *checker) partsPat(p syntax.Pat, t *Ty, depth int) bool {
	if depth > 8 || !t.known() {
		return false
	}
	switch q := p.(type) {
	case *syntax.ParenPat:
		return ck.partsPat(q.Elem, t, depth)
	case *syntax.WildPat:
		return depth > 0
	case *syntax.IdentPat:
		// `c @ sub` is a leaf here: it binds the whole part.
		return depth > 0 && ck.in.identIsBinding(q, ck.frame())
	case *syntax.TuplePat:
		if t.Def != tupleDef {
			return false
		}
		elems, ok := tupleParts(q.Elems, len(t.Args))
		if !ok {
			return false
		}
		for k, e := range elems {
			if e != nil && !ck.partsPat(e, t.Args[k], depth+1) {
				return false
			}
		}
		return true
	case *syntax.TupleStructPat:
		d := ck.partsStruct(q.Path, t)
		if d == nil {
			return false
		}
		elems, ok := tupleParts(q.Elems, len(d.Fields))
		if !ok {
			return false
		}
		for k, e := range elems {
			if e != nil && !ck.partsPat(e, ck.fieldTy(d, &d.Fields[k], t.Args), depth+1) {
				return false
			}
		}
		return true
	case *syntax.StructPat:
		d := ck.partsStruct(q.Path, t)
		if d == nil {
			return false
		}
		for _, f := range q.Fields {
			k, ok := d.FieldIdx[f.Name]
			if !ok || !ck.partsPat(f.Pat, ck.fieldTy(d, &d.Fields[k], t.Args), depth+1) {
				return false
			}
		}
		return true
	}
	return false
}

// partsStruct returns t's user struct definition when path names it.
func (ck *checker) partsStruct(path *syntax.Path, t *Ty) *TypeDef {
	d := t.Def
	if d.Kind != TDStruct || d.Mod == nil || d.Mod.Crate != ck.in.g.main {
		return nil
	}
	var got *TypeDef
	var v *VariantDef
	ck.quiet(func() { got, v, _ = ck.in.resolveStructPath(path, ck.frame()) })
	if v != nil || got != d {
		return nil
	}
	return d
}

// scrutParts returns the local a bare-path scrutinee x names when every
// pattern matched against it destructures it by parts (a top-level `_`
// reads nothing), at least one of them binding: its accesses are then
// checked per part (accessParts), not as a use of the whole. Else -1.
func (ck *checker) scrutParts(x syntax.Expr, pats ...syntax.Pat) int {
	pe, ok := x.(*syntax.PathExpr)
	if !ok {
		return -1
	}
	i := ck.varIdx(pe)
	if i < 0 {
		return -1
	}
	binds := false
	for _, p := range pats {
		if _, wild := p.(*syntax.WildPat); wild {
			continue
		}
		if !ck.partsPat(p, ck.vars[i].ty, 0) {
			return -1
		}
		binds = true
	}
	if !binds {
		return -1
	}
	return i
}

// tupleParts lays the element patterns of a tuple (struct) pattern out
// over n positions, a rest pattern `..` covering the missing ones (nil).
func tupleParts(elems []syntax.Pat, n int) ([]syntax.Pat, bool) {
	out := make([]syntax.Pat, n)
	rest := -1
	for k, e := range elems {
		if _, ok := e.(*syntax.RestPat); ok {
			if rest >= 0 {
				return nil, false
			}
			rest = k
		}
	}
	if rest < 0 {
		if len(elems) != n {
			return nil, false
		}
		copy(out, elems)
		return out, true
	}
	after := len(elems) - rest - 1
	if rest+after > n {
		return nil, false
	}
	copy(out, elems[:rest])
	copy(out[n-after:], elems[rest+1:])
	return out, true
}

// walkParts calls leaf for every binding of p (partsPat) with the path of
// the part it binds below path, and that part's type.
func (ck *checker) walkParts(path []string, p syntax.Pat, t *Ty, leaf func([]string, *syntax.IdentPat, *Ty)) {
	sub := func(name string) []string {
		return append(append([]string(nil), path...), name)
	}
	switch q := p.(type) {
	case *syntax.ParenPat:
		ck.walkParts(path, q.Elem, t, leaf)
	case *syntax.IdentPat:
		leaf(path, q, t)
	case *syntax.TuplePat:
		elems, _ := tupleParts(q.Elems, len(t.Args))
		for k, e := range elems {
			if e != nil {
				ck.walkParts(sub(itoa(k)), e, t.Args[k], leaf)
			}
		}
	case *syntax.TupleStructPat:
		d := t.Def
		elems, _ := tupleParts(q.Elems, len(d.Fields))
		for k, e := range elems {
			if e != nil {
				ck.walkParts(sub(d.Fields[k].Name), e, ck.fieldTy(d, &d.Fields[k], t.Args), leaf)
			}
		}
	case *syntax.StructPat:
		d := t.Def
		for _, f := range q.Fields {
			k := d.FieldIdx[f.Name]
			ck.walkParts(sub(f.Name), f.Pat, ck.fieldTy(d, &d.Fields[k], t.Args), leaf)
		}
	}
}

// accessParts checks the accesses the bindings of p (partsPat) make to
// the parts of the local idx: a by-value binding uses its part (moves a
// non-Copy one), `ref` borrows it, `ref mut` borrows it mutably.
func (ck *checker) accessParts(idx int, p syntax.Pat) {
	ck.walkParts(nil, p, ck.vars[idx].ty, func(path []string, q *syntax.IdentPat, t *Ty) {
		switch {
		case q.ByRef && q.Mut:
			ck.access(idx, path, accMut, q.Pos)
		case q.ByRef:
			ck.access(idx, path, accShared, q.Pos)
		case ck.movesTy(t):
			ck.access(idx, path, accMove, q.Pos)
		default:
			ck.access(idx, path, accRead, q.Pos)
		}
	})
}

// refParts records the loans the `ref`/`ref mut` bindings of p (partsPat,
// bound from index mark on) hold of their parts of the local target.
func (ck *checker) refParts(target int, p syntax.Pat, mark int) {
	frame := len(ck.flow.frames) - 1
	ck.walkParts(nil, p, ck.vars[target].ty, func(path []string, q *syntax.IdentPat, _ *Ty) {
		if !q.ByRef {
			return
		}
		for i := len(ck.vars) - 1; i >= mark; i-- {
			if ck.vars[i].name == q.Name {
				ck.flow.origins++
				ck.flow.borrows = append(ck.flow.borrows, borrowRec{ref: i, target: target, path: path, mut: q.Mut, frame: frame, origin: ck.flow.origins})
				return
			}
		}
	})
}

// atConflicts checks a binding `name @ sub` of a value of type t (matched
// directly, so binding modes are as written) against the bindings of sub,
// reported at the pattern as rustc does: a by-value name of a non-Copy type
// is moved before sub binds, so a by-value non-Copy binding in sub uses the
// moved value (E0382) and a `ref` one borrows it; a `ref` name borrows it,
// so a by-value non-Copy binding in sub moves out of the borrow and a `ref`
// one of the other mutability conflicts with it (no error code).
func (ck *checker) atConflicts(p *syntax.IdentPat, t *Ty) {
	if !t.known() || t.Def == refDef || p.Sub == nil {
		return
	}
	sub := p.Sub
	for {
		pp, ok := sub.(*syntax.ParenPat)
		if !ok {
			break
		}
		sub = pp.Elem
	}
	if ip, ok := sub.(*syntax.IdentPat); !ok || ip.Sub != nil || !ck.in.identIsBinding(ip, ck.frame()) {
		if !ck.partsPat(sub, t, 0) {
			return
		}
	}
	_, whole := sub.(*syntax.IdentPat)
	var moves, refs, mutRefs bool
	ck.walkParts(nil, sub, t, func(_ []string, q *syntax.IdentPat, qt *Ty) {
		switch {
		case q.ByRef && q.Mut:
			refs, mutRefs = true, true
		case q.ByRef:
			refs = true
		case ck.movesTy(qt):
			moves = true
		}
	})
	switch {
	case !p.ByRef && ck.movesTy(t):
		if moves {
			what := "partially moved"
			if whole {
				what = "moved"
			}
			if !ck.flow.unreachable { // a borrow-check error: not reported in dead code
				ck.errorf(p.Pos, "E0382", "use of %s value", what)
			}
		} else if refs {
			ck.errorf(p.Pos, "", "borrow of moved value")
		}
	case p.ByRef && moves:
		ck.errorf(p.Pos, "", "cannot move out of value because it is borrowed")
	case p.ByRef && p.Mut && refs:
		if mutRefs {
			ck.errorf(p.Pos, "", "cannot borrow value as mutable more than once at a time")
		} else {
			ck.errorf(p.Pos, "", "cannot borrow value as immutable because it is also borrowed as mutable")
		}
	case p.ByRef && mutRefs:
		ck.errorf(p.Pos, "", "cannot borrow value as mutable because it is also borrowed as immutable")
	}
}
