package interp

import "github.com/TechDufus/go-rust/syntax"

// A block whose value is used (a `let` initializer, a call argument, an
// assignment's right side) cannot end in a borrow of one of its own
// locals: `let r = { let v = 1; &v };` borrows v past the end of the block
// that drops it (E0597). A block used as a statement (`{ let v = 1; &v };`)
// is fine, as in rustc.

// markValueBlock records e, when it is a plain block (or an `if`/`match`
// whose branches are blocks), as one whose value is used; ck.block of such
// a block checks its tail (blockTailEscape).
func (ck *checker) markValueBlock(e syntax.Expr) {
	switch x := unparenExpr(e).(type) {
	case *syntax.BlockExpr:
		if ck.valueBlocks == nil {
			ck.valueBlocks = map[*syntax.BlockExpr]bool{}
		}
		ck.valueBlocks[x] = true
	case *syntax.IfExpr:
		ck.markValueBlock(x.Then)
		if x.Else != nil {
			ck.markValueBlock(x.Else)
		}
	case *syntax.MatchExpr:
		for _, a := range x.Arms {
			ck.markValueBlock(a.Body)
		}
	}
}

// blockTailEscape reports E0597 when the tail e of a used block borrows a
// local declared in that block (vars from mark on): `&v`, `&v.0`, `&v[i]`,
// a method of an owned collection or String returning a borrow of it
// (`v.as_str()`), also inside a range, tuple or array (`&a..&b`).
func (ck *checker) blockTailEscape(e syntax.Expr, mark int) {
	own := func(v *checkVar) int {
		for i := mark; i < len(ck.vars); i++ {
			if &ck.vars[i] == v {
				return i
			}
		}
		return -1
	}
	report := func(pos syntax.Pos, i int) {
		if ck.flow.moved == nil {
			ck.errorf(pos, "E0597", "`%s` does not live long enough", ck.vars[i].name)
			return
		}
		ck.deferErr(CheckError{Pos: pos, Code: "E0597", Msg: "`" + ck.vars[i].name + "` does not live long enough"})
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.RefExpr:
		v := ck.escapingLocal(x)
		if v == nil {
			break
		}
		i := own(v)
		if i < 0 {
			break
		}
		pos := x.Pos
		// Overloaded indexing borrows the collection itself: rustc points
		// at it (`&v[0]` with v a Vec).
		if ix, ok := unparenExpr(x.X).(*syntax.IndexExpr); ok {
			if bt := ck.exprTys[ix.X]; bt.known() && (bt.Def == vecDef || bt.Def == stringDef) {
				pos = startPos(ix.X)
			}
		}
		report(pos, i)
		return
	case *syntax.MethodCallExpr:
		if !ck.borrowsRecv(x) {
			break
		}
		i := ck.varIdx(unparenExpr(x.Recv))
		if i < mark || ck.flow.closure > 0 {
			break
		}
		if t := ck.vars[i].ty; !t.known() || t.Def == refDef || t.Def == ptrDef {
			break
		}
		report(startPos(x.Recv), i)
		return
	case *syntax.RangeExpr:
		for _, y := range []syntax.Expr{x.Lo, x.Hi} {
			if y != nil {
				ck.blockTailEscape(y, mark)
			}
		}
		return
	case *syntax.TupleExpr:
		for _, y := range x.Elems {
			ck.blockTailEscape(y, mark)
		}
		return
	case *syntax.ArrayExpr:
		for _, y := range x.Elems {
			ck.blockTailEscape(y, mark)
		}
		return
	}
	ck.blockTailEscapeExtra(e, mark)
}
