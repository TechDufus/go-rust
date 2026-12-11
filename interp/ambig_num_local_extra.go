package interp

import "github.com/TechDufus/go-rust/syntax"

// checkLitLocalMethodE0689 reports E0689 for `let b = 5; b.checked_add(1)`:
// a local bound to an unsuffixed numeric literal (no annotation) is still
// `{integer}` / `{float}` when its first use, in source order, is the
// receiver of an inherent numeric method. Any other first use (an argument,
// an operand, a new binding of the name, an unexpanded macro that may mention
// it) can fix the type first, so nothing is reported then.
func (ck *checker) checkLitLocalMethodE0689(ls *syntax.LetStmt, rest []syntax.Stmt) {
	ip, ok := ls.Pat.(*syntax.IdentPat)
	if !ok || ip.Sub != nil || ip.ByRef || ls.Type != nil {
		return
	}
	kind, isFloat := unsuffixedNumLitKind(ls.Init)
	if kind == "" {
		return
	}
	recvOf := map[syntax.Expr]*syntax.MethodCallExpr{}
	done := false
	var call *syntax.MethodCallExpr
	for _, st := range rest {
		visitSyntax(st, func(n any) bool {
			if done {
				return false
			}
			switch x := n.(type) {
			case *syntax.MethodCallExpr:
				recvOf[unparenExpr(x.Recv)] = x
			case *syntax.IdentPat:
				done = x.Name == ip.Name
			case *syntax.MacroExpr, *syntax.MacroStmt:
				done = true
			case *syntax.PathExpr:
				if isSimpleIdentPath(x.Path) && x.Path.Segments[0].Name == ip.Name {
					done = true
					call = recvOf[syntax.Expr(x)]
				}
			}
			return !done
		})
		if done {
			break
		}
	}
	if call == nil || !isNumericInherentMethodR3(call.Method, isFloat) || ck.userTraitDefinesMethodR3(call.Method) {
		return
	}
	ck.errorf(call.Pos, "E0689", "can't call method `%s` on ambiguous numeric type `%s`", call.Method, kind)
}
