package interp

import "github.com/TechDufus/go-rust/syntax"

// unreachable_code inside an expression: once an operand diverges
// (`call(diverge(), get())`), the next operand is an "unreachable
// expression"; when the last one does, the whole call ("unreachable call"),
// tuple or `return` is. rustc reports one place per divergence.

// reachOperands evaluates the operands of an expression starting at start
// (a call, method call or tuple: what names the whole when the last operand
// diverges) with eval, reporting unreachable operands or the whole.
func (ck *checker) reachOperands(start syntax.Pos, what string, ops []syntax.Expr, eval func(i int, a syntax.Expr)) {
	divBefore := ck.div
	reported := false
	ck.callArgs(ops, func(i int, a syntax.Expr) {
		if !divBefore && ck.div && !reported {
			reported = true
			ck.unreachableExpr(startPos(a), "unreachable expression")
		}
		eval(i, a)
	})
	if !divBefore && ck.div && !reported && len(ops) > 0 {
		ck.unreachableExpr(start, what)
	}
}

// unreachableExpr reports msg at pos where unreachable_code is denied.
func (ck *checker) unreachableExpr(pos syntax.Pos, msg string) {
	if ck.lintDenied("unreachable_code") {
		ck.errorf(pos, "", "%s", msg)
	}
}
