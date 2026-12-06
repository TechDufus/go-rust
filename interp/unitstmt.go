package interp

import "github.com/TechDufus/go-rust/syntax"

// Block-like expressions whose expected type is `()` (E0308): a block-like
// statement without `;` that is not the block's tail, or the tail of a
// unit function. rustc checks every value they produce against `()`: the
// tail of a block (`{ 2 }`, `unsafe { 2 }`, `const { 2 }`), each branch of
// an `if`/`else` chain (reported per branch), and a `match` whose arms all
// agree on a non-unit type (reported at the `match`). Labeled, async and
// try blocks, loops and `match` arms are not judged.

// markUnit records that block-like expression e is expected to be `()`,
// along with the block-like tails nested in it that inherit the expectation.
func (ck *checker) markUnit(e syntax.Expr) {
	switch x := unparenExpr(e).(type) {
	case *syntax.IfExpr:
		if x.Else == nil {
			ck.noteIfCtx(x, true)
			return
		}
		ck.markUnit(x.Then)
		ck.markUnit(x.Else)
	case *syntax.BlockExpr:
		if x.Label != "" || x.Async || x.Try {
			return
		}
		if ck.unitCtx == nil {
			ck.unitCtx = map[syntax.Expr]bool{}
		}
		ck.unitCtx[x] = true
		if n := len(x.Stmts); n > 0 {
			if es, ok := x.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi {
				ck.markUnit(es.Expr)
			}
		}
	case *syntax.MatchExpr:
		if ck.unitCtx == nil {
			ck.unitCtx = map[syntax.Expr]bool{}
		}
		ck.unitCtx[x] = true
	}
}

// unitValue reports a value of type t produced at pos where `()` is
// expected (see markUnit) and returns the type the construct then has.
func (ck *checker) unitValue(pos syntax.Pos, t *Ty) *Ty {
	if !t.known() || isNever(t) || isUnitTy(t) {
		return t
	}
	ck.errorf(pos, "E0308", "mismatched types: expected `()`, found `%s`", diagTypeName(t))
	return unitTy
}

// unitTailPos is where rustc reports the value of block b's tail: where
// the tail expression's source starts.
func unitTailPos(b *syntax.BlockExpr) syntax.Pos {
	if n := len(b.Stmts); n > 0 {
		if es, ok := b.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi {
			return leftmost(es.Expr).ExprPos()
		}
	}
	return b.Pos
}
