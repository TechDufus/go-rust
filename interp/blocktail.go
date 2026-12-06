package interp

import "github.com/TechDufus/go-rust/syntax"

// A block whose value is used (a `let` initializer, a call argument, an
// assignment's right side) cannot end in a borrow of one of its own
// locals: `let r = { let v = 1; &v };` borrows v past the end of the block
// that drops it (E0597). A block used as a statement (`{ let v = 1; &v };`)
// is fine, as in rustc.

// markValueBlock records e, when it is a plain block, as one whose value is
// used; the next ck.block of it checks its tail (blockTailEscape).
func (ck *checker) markValueBlock(e syntax.Expr) {
	if b, ok := unparenExpr(e).(*syntax.BlockExpr); ok {
		ck.valueBlock = b
	}
}

// blockTailEscape reports E0597 when the tail e of a used block borrows a
// local declared in that block (vars from mark on): `&v`, `&v.0`, `&v[i]`,
// or a method of an owned collection or String returning a borrow of it
// (`v.as_str()`).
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
		ck.deferErr(CheckError{Pos: pos, Code: "E0597", Msg: "`" + ck.vars[i].name + "` does not live long enough"})
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.RefExpr:
		v := ck.escapingLocal(x)
		if v == nil {
			return
		}
		i := own(v)
		if i < 0 {
			return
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
	case *syntax.MethodCallExpr:
		if !ck.borrowsRecv(x) {
			return
		}
		i := ck.varIdx(unparenExpr(x.Recv))
		if i < mark || ck.flow.closure > 0 {
			return
		}
		if t := ck.vars[i].ty; !t.known() || t.Def == refDef || t.Def == ptrDef {
			return
		}
		report(startPos(x.Recv), i)
	}
}
