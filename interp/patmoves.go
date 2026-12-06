package interp

import (
	"strconv"

	"github.com/TechDufus/go-rust/syntax"
)

// patPartMoves records the partial moves of a destructuring `let` (E0382).
// When the initializer init is a field chain of a local, each by-value
// binding of a non-Copy part moves that part, as rustc tracks it: tuple and
// struct fields by name, array elements by constant index (`rest @ ..`
// takes its range). A binding of a part an earlier statement moved is
// "use of moved value" (a `ref` binding "borrow of moved value"), reported
// at the binding. Patterns the checker cannot follow (enum variants,
// references, slices of unknown length, macros) are not judged.
func (ck *checker) patPartMoves(init syntax.Expr, t *Ty, p syntax.Pat) {
	if ck.flow.cond != 0 || ck.flow.closure != 0 || ck.flow.unreachable {
		return
	}
	i, base := ck.placePath(init)
	if i < 0 {
		return
	}
	for _, s := range base {
		if s == "*" || s == "[_]" || s == fruRead {
			return
		}
	}
	if lt := ck.vars[i].ty; !lt.known() || lt.Def == refDef || lt.Def == boxDef || lt.Def == ptrDef || lt.Def.Kind == TDUnion {
		return
	}
	type bind struct {
		path  []string
		pos   syntax.Pos
		byRef bool
		moves bool
	}
	var binds []bind
	ok := true
	var walk func(p syntax.Pat, t *Ty, path []string)
	sub := func(path []string, s string) []string {
		return append(append([]string(nil), path...), s)
	}
	walk = func(p syntax.Pat, t *Ty, path []string) {
		if !ok {
			return
		}
		switch q := p.(type) {
		case *syntax.WildPat, *syntax.RestPat:
		case *syntax.ParenPat:
			walk(q.Elem, t, path)
		case *syntax.IdentPat:
			if !ck.in.identIsBinding(q, ck.frame()) {
				ok = false
				return
			}
			if q.ByRef {
				binds = append(binds, bind{path, q.Pos, true, false})
				if q.Sub != nil {
					walk(q.Sub, t, path)
				}
				return
			}
			binds = append(binds, bind{path, q.Pos, false, ck.movesTy(t)})
		case *syntax.TuplePat:
			if !t.known() || t.Def != tupleDef {
				ok = false
				return
			}
			ck.seqParts(q.Elems, t.Args, path, func(k int) string { return strconv.Itoa(k) }, walk, &ok)
		case *syntax.SlicePat:
			if !t.known() || t.Def != arrayDef || t.Len < 0 {
				ok = false
				return
			}
			elems := make([]*Ty, t.Len)
			for k := range elems {
				elems[k] = t.arg(0)
			}
			ck.seqParts(q.Elems, elems, path, func(k int) string { return "[" + strconv.Itoa(k) + "]" }, walk, &ok)
		case *syntax.StructPat, *syntax.TupleStructPat:
			if !t.known() || t.Def.Kind != TDStruct || t.Def.Mod == nil || t.Def.Mod.Crate != ck.in.g.main {
				ok = false
				return
			}
			d := t.Def
			tys := make([]*Ty, len(d.Fields))
			for k := range d.Fields {
				ck.quiet(func() { tys[k] = ck.fieldTy(d, &d.Fields[k], t.Args) })
			}
			if sp, isStruct := q.(*syntax.StructPat); isStruct {
				for _, f := range sp.Fields {
					k, found := d.FieldIdx[f.Name]
					if !found {
						ok = false
						return
					}
					walk(f.Pat, tys[k], sub(path, d.Fields[k].Name))
				}
				return
			}
			ck.seqParts(q.(*syntax.TupleStructPat).Elems, tys, path, func(k int) string { return strconv.Itoa(k) }, walk, &ok)
		default:
			ok = false
		}
	}
	walk(p, t, base)
	if !ok {
		return
	}
	name := ck.vars[i].name
	for _, b := range binds {
		if !b.byRef && !b.moves {
			continue // a Copy part is copied, not read as moved
		}
		for _, m := range ck.flow.partMoved[i] {
			if overlaps(b.path, m.path) {
				what := "use"
				if b.byRef {
					what = "borrow"
				}
				ck.errorf(b.pos, "E0382", "%s of moved value: `%s`", what, placeName(name, m.path))
				break
			}
		}
	}
	for _, b := range binds {
		if b.moves {
			ck.flow.pendingParts = append(ck.flow.pendingParts, partMove{i, b.path, b.pos})
		}
	}
}

// seqParts walks the elements of a tuple-like or array pattern against
// their types tys: elements before a rest pattern take the first places,
// those after it the last; a `name @ ..` rest binds the places between.
func (ck *checker) seqParts(elems []syntax.Pat, tys []*Ty, path []string, seg func(int) string, walk func(syntax.Pat, *Ty, []string), ok *bool) {
	n := len(tys)
	rest := -1
	for k, e := range elems {
		if isRestPat(e) {
			rest = k
		}
	}
	if rest < 0 && len(elems) != n || rest >= 0 && len(elems)-1 > n {
		*ok = false
		return
	}
	at := func(k int) []string { return append(append([]string(nil), path...), seg(k)) }
	for k, e := range elems {
		switch {
		case rest < 0 || k < rest:
			walk(e, tys[k], at(k))
		case k > rest:
			idx := n - (len(elems) - k)
			walk(e, tys[idx], at(idx))
		default: // the rest pattern
			ip, named := e.(*syntax.IdentPat)
			if !named {
				continue
			}
			if ip.ByRef {
				*ok = false // `ref rest @ ..` borrows a subslice: not followed
				return
			}
			elem := *ip
			elem.Sub = nil
			for idx := k; idx < n-(len(elems)-1-k); idx++ {
				walk(&elem, tys[idx], at(idx))
			}
		}
	}
}
