package interp

import "github.com/TechDufus/go-rust/syntax"

// staticPatLoans reports E0597 when a pattern written with a 'static
// lifetime argument (`let Foo::<'static>(z) = foo;`, a match arm
// `E::<'static>::V(z)`) matches a local that holds a borrow of another
// local (`let foo = Foo(&y);`): the pattern's type forces that borrow to
// be 'static. rustc points at the borrow.
func (ck *checker) staticPatLoans(scrut syntax.Expr, pat syntax.Pat) {
	if ck.flow.moved == nil || !staticPatPath(pat) {
		return
	}
	x := ck.varIdx(unparenExpr(scrut))
	if x < 0 {
		return
	}
	for _, list := range [][]borrowRec{ck.flow.borrows, ck.flow.heldLoans} {
		for _, b := range list {
			if b.ref != x || b.call != 0 || b.pos.Line == 0 || b.target < 0 || b.target >= len(ck.vars) {
				continue
			}
			ck.deferErr(CheckError{Pos: b.pos, Code: "E0597", Msg: "`" + ck.vars[b.target].name + "` does not live long enough"})
		}
	}
}

// staticPatPath reports whether the path of a tuple-struct or struct
// pattern p has a 'static lifetime argument.
func staticPatPath(p syntax.Pat) bool {
	var path *syntax.Path
	switch q := p.(type) {
	case *syntax.PathPat:
		path = q.Path
	case *syntax.TupleStructPat:
		path = q.Path
	case *syntax.StructPat:
		path = q.Path
	default:
		return false
	}
	if path == nil {
		return false
	}
	checkSegs := func(segs []syntax.PathSegment) bool {
		for _, s := range segs {
			if s.Args == nil || s.Args.Paren {
				continue
			}
			for _, a := range s.Args.Args {
				if a.Lifetime == "'static" {
					return true
				}
			}
		}
		return false
	}
	if checkSegs(path.Segments) {
		return true
	}
	if path.QTrait != nil && checkSegs(path.QTrait.Segments) {
		return true
	}
	return false
}
