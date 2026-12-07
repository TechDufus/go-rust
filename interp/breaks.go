package interp

import "github.com/TechDufus/go-rust/syntax"

// breaksOut reports whether n may break out of the loop labeled label (""
// for none) whose body it is part of: an unlabeled `break` not inside an
// inner loop (nested), or a `break` naming label. Breaks inside closures,
// async blocks and nested items leave something else; a macro call may
// expand to a break, so it counts as one.
func breaksOut(n any, label string, nested bool) bool {
	found := false
	visitSyntax(n, func(x any) bool {
		if found {
			return false
		}
		switch x := x.(type) {
		case *syntax.BreakExpr:
			if x.Label == "" && !nested || x.Label != "" && x.Label == label {
				found = true
			}
		case *syntax.LoopExpr:
			found = breaksOut(x.Body, label, true)
			return false
		case *syntax.WhileExpr:
			found = breaksOut(x.Cond, label, nested) || breaksOut(x.Body, label, true)
			return false
		case *syntax.ForExpr:
			found = breaksOut(x.Iter, label, nested) || breaksOut(x.Body, label, true)
			return false
		case *syntax.ClosureExpr, *syntax.ItemStmt:
			return false
		case *syntax.BlockExpr:
			return !x.Async
		case *syntax.MacroCall:
			found = true
		}
		return true
	})
	return found
}

// neverCall reports whether call e certainly never returns because its
// callee is declared `-> !` and the checker would not type the call
// otherwise: a closure local (`let x = || -> ! {..}; x()`) or, awaited
// (async), a user `async fn`.
func (ck *checker) neverCall(e *syntax.CallExpr, async bool) bool {
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok {
		return false
	}
	if !async {
		if cl, _ := ck.closureOf(pe); cl != nil && !cl.Async {
			_, never := cl.Ret.(*syntax.NeverType)
			return never
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		if ne, ok := ent.(*nativeFnEntity); ok {
			switch ne.Name {
			case "exit", "abort":
				if m := ck.in.stdModule("process"); m != nil && m.Values[ne.Name] == any(ne) {
					return true
				}
			case "unreachable_unchecked":
				if m := ck.in.stdModule("hint"); m != nil && m.Values[ne.Name] == any(ne) {
					return true
				}
			case "resume_unwind":
				if m := ck.in.stdModule("panic"); m != nil && m.Values[ne.Name] == any(ne) {
					return true
				}
			}
		}
		return false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd.Item == nil || !fd.Item.Sig.Async {
		return false
	}
	_, never := fd.Item.Sig.Ret.(*syntax.NeverType)
	return never
}
