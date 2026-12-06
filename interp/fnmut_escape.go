package interp

import (
	"github.com/TechDufus/go-rust/syntax"
)

// FnMut closure capture escape checking.
//
// Reports rustc's code-less error:
//   "captured variable cannot escape `FnMut` closure body"
// when a closure that is NOT in an `FnOnce` expectation context (and whose
// body does not already move a capture) returns:
//   1. A mutable reference (`&mut x`, `&mut x.field`) to a captured outer local.
//   2. A nested non-`move` closure or non-`move` `async` block that mutably
//      borrows a captured outer local (or, when the outer closure is `move`,
//      borrows any captured outer local).
//   3. A nested `move` closure that captures an inner local initialized by
//      borrowing a captured outer local (`let iter = vec.iter(); move || ...`).
//   4. An iterator adapter (`.map(...)` / `.filter_map(...)` / `.flat_map(...)`)
//      whose inner non-`move` closure borrows a captured variable of an outer
//      `move` closure.
//
// To avoid false positives on valid `FnOnce` closures (`Option::map`,
// `unwrap_or_else`, `fn take<F: FnOnce>`, `-> impl FnOnce`, `Box::new`),
// closures in positions that might expect `FnOnce` are skipped.

// checkFnMutEscapes walks the crate AST and checks closures for escaping
// captured variables.
func (ck *checker) checkFnMutEscapes(f *syntax.File) {
	ck.fnmutItems(f.Items, ck.in.g.main.Root)
}

func (ck *checker) fnmutItems(items []syntax.Item, mod *Module) {
	for _, it := range items {
		switch it := it.(type) {
		case *syntax.ModItem:
			if !it.Inline {
				continue
			}
			sub := mod
			if m, ok := mod.Types[it.Name].(*Module); ok {
				sub = m
			}
			ck.fnmutItems(it.Items, sub)
		case *syntax.ImplItem:
			ck.fnmutItems(it.Items, mod)
		case *syntax.TraitItem:
			ck.fnmutItems(it.Items, mod)
		case *syntax.FnItem:
			if it.Body == nil {
				continue
			}
			locals := map[string]bool{}
			for _, p := range it.Sig.Params {
				addPatNames(p.Pat, locals)
			}
			localFns := map[string]*syntax.FnItem{}
			ck.fnmutWalkBlock(it.Body, mod, locals, localFns, true)
		}
	}
}

func addPatNames(pat syntax.Pat, out map[string]bool) {
	if pat == nil {
		return
	}
	visitSyntax(pat, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok && ip.Name != "_" {
			out[ip.Name] = true
		}
		return true
	})
}

func (ck *checker) fnmutWalkBlock(b *syntax.BlockExpr, mod *Module, locals map[string]bool, localFns map[string]*syntax.FnItem, isFnReturn bool) {
	if b == nil {
		return
	}
	for _, s := range b.Stmts {
		if is, ok := s.(*syntax.ItemStmt); ok {
			if nf, ok := is.Item.(*syntax.FnItem); ok {
				localFns[nf.Name] = nf
			}
		}
	}
	for i, s := range b.Stmts {
		switch s := s.(type) {
		case *syntax.ItemStmt:
			ck.fnmutItems([]syntax.Item{s.Item}, mod)
		case *syntax.LetStmt:
			if s.Init != nil {
				// An unannotated `let x = || ...;` (or `let _ = || ...;`)
				// infers the closure kind as FnMut (not FnOnce).
				allowCheck := s.Type == nil
				ck.fnmutWalkExpr(s.Init, mod, locals, localFns, !allowCheck)
			}
			if s.Else != nil {
				ck.fnmutWalkBlock(s.Else, mod, copyBoolMap(locals), copyFnMap(localFns), false)
			}
			addPatNames(s.Pat, locals)
		case *syntax.ExprStmt:
			isTail := i == len(b.Stmts)-1 && !s.Semi
			// A bare expression statement `|| ...;` is not in an FnOnce context;
			// a function's tail expression might return `impl FnOnce`.
			inOnceCtx := isTail && isFnReturn
			ck.fnmutWalkExpr(s.Expr, mod, locals, localFns, inOnceCtx)
		}
	}
}

// fnmutWalkExpr walks e looking for closures. inOnceCtx is true when e itself
// is in a position that might impose an `FnOnce` expectation on a direct
// closure literal.
func (ck *checker) fnmutWalkExpr(e syntax.Expr, mod *Module, locals map[string]bool, localFns map[string]*syntax.FnItem, inOnceCtx bool) {
	if e == nil {
		return
	}
	switch e := e.(type) {
	case *syntax.ParenExpr:
		ck.fnmutWalkExpr(e.X, mod, locals, localFns, inOnceCtx)
	case *syntax.ClosureExpr:
		if !inOnceCtx {
			ck.checkClosureFnMutEscape(e, locals)
		}
		inner := copyBoolMap(locals)
		for _, p := range e.Params {
			addPatNames(p.Pat, inner)
		}
		// Inside a closure body, its tail is returned from the closure (not FnOnce).
		ck.fnmutWalkExpr(e.Body, mod, inner, copyFnMap(localFns), false)
	case *syntax.BlockExpr:
		ck.fnmutWalkBlock(e, mod, copyBoolMap(locals), copyFnMap(localFns), inOnceCtx)
	case *syntax.CallExpr:
		// Immediately calling `(|| &mut x)()` is NOT an FnOnce expectation.
		ck.fnmutWalkExpr(e.Fn, mod, locals, localFns, false)
		sig, _ := ck.resolveCallSig(e, mod, localFns)
		for i, a := range e.Args {
			argOnce := true
			if sig != nil && paramRequiresFnMutOrFn(sig, i) {
				argOnce = false
			}
			ck.fnmutWalkExpr(a, mod, locals, localFns, argOnce)
		}
	case *syntax.MethodCallExpr:
		ck.fnmutWalkExpr(e.Recv, mod, locals, localFns, false)
		isIterFnMut := ck.isIteratorFnMutCall(e)
		for i, a := range e.Args {
			argOnce := !(i == 0 && isIterFnMut)
			ck.fnmutWalkExpr(a, mod, locals, localFns, argOnce)
		}
	case *syntax.IfExpr:
		ck.fnmutWalkExpr(e.Cond, mod, locals, localFns, false)
		ck.fnmutWalkBlock(e.Then, mod, copyBoolMap(locals), copyFnMap(localFns), inOnceCtx)
		ck.fnmutWalkExpr(e.Else, mod, locals, localFns, inOnceCtx)
	case *syntax.MatchExpr:
		ck.fnmutWalkExpr(e.X, mod, locals, localFns, false)
		for _, arm := range e.Arms {
			armLocals := copyBoolMap(locals)
			addPatNames(arm.Pat, armLocals)
			ck.fnmutWalkExpr(arm.Guard, mod, armLocals, localFns, false)
			ck.fnmutWalkExpr(arm.Body, mod, armLocals, localFns, inOnceCtx)
		}
	case *syntax.LoopExpr:
		ck.fnmutWalkBlock(e.Body, mod, copyBoolMap(locals), copyFnMap(localFns), false)
	case *syntax.WhileExpr:
		ck.fnmutWalkExpr(e.Cond, mod, locals, localFns, false)
		ck.fnmutWalkBlock(e.Body, mod, copyBoolMap(locals), copyFnMap(localFns), false)
	case *syntax.ForExpr:
		ck.fnmutWalkExpr(e.Iter, mod, locals, localFns, false)
		fl := copyBoolMap(locals)
		addPatNames(e.Pat, fl)
		ck.fnmutWalkBlock(e.Body, mod, fl, copyFnMap(localFns), false)
	case *syntax.ReturnExpr:
		ck.fnmutWalkExpr(e.X, mod, locals, localFns, true)
	case *syntax.BreakExpr:
		ck.fnmutWalkExpr(e.X, mod, locals, localFns, true)
	case *syntax.AssignExpr:
		ck.fnmutWalkExpr(e.L, mod, locals, localFns, false)
		ck.fnmutWalkExpr(e.R, mod, locals, localFns, true)
	case *syntax.BinaryExpr:
		ck.fnmutWalkExpr(e.L, mod, locals, localFns, false)
		ck.fnmutWalkExpr(e.R, mod, locals, localFns, false)
	case *syntax.UnaryExpr:
		ck.fnmutWalkExpr(e.X, mod, locals, localFns, false)
	case *syntax.RefExpr:
		ck.fnmutWalkExpr(e.X, mod, locals, localFns, true)
	case *syntax.CastExpr:
		ck.fnmutWalkExpr(e.X, mod, locals, localFns, true)
	case *syntax.TupleExpr:
		for _, x := range e.Elems {
			ck.fnmutWalkExpr(x, mod, locals, localFns, true)
		}
	case *syntax.ArrayExpr:
		for _, x := range e.Elems {
			ck.fnmutWalkExpr(x, mod, locals, localFns, true)
		}
	case *syntax.ArrayRepeatExpr:
		ck.fnmutWalkExpr(e.Elem, mod, locals, localFns, true)
		ck.fnmutWalkExpr(e.Len, mod, locals, localFns, false)
	case *syntax.StructExpr:
		for _, f := range e.Fields {
			ck.fnmutWalkExpr(f.Value, mod, locals, localFns, true)
		}
		ck.fnmutWalkExpr(e.Base, mod, locals, localFns, true)
	case *syntax.FieldExpr:
		ck.fnmutWalkExpr(e.X, mod, locals, localFns, false)
	case *syntax.IndexExpr:
		ck.fnmutWalkExpr(e.X, mod, locals, localFns, false)
		ck.fnmutWalkExpr(e.Index, mod, locals, localFns, false)
	case *syntax.TryExpr:
		ck.fnmutWalkExpr(e.X, mod, locals, localFns, false)
	case *syntax.AwaitExpr:
		ck.fnmutWalkExpr(e.X, mod, locals, localFns, false)
	}
}

// paramRequiresFnMutOrFn reports whether parameter idx of sig has an explicit
// `FnMut` or `Fn` bound (and not `FnOnce`).
func paramRequiresFnMutOrFn(sig *syntax.FnSig, idx int) bool {
	if idx >= len(sig.Params) {
		return false
	}
	checkBounds := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			name := b.Trait.Segments[len(b.Trait.Segments)-1].Name
			if name == "FnMut" || name == "Fn" {
				return true
			}
		}
		return false
	}
	switch pt := sig.Params[idx].Type.(type) {
	case *syntax.ImplTraitType:
		return checkBounds(pt.Bounds)
	case *syntax.PathType:
		if pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
			name := pt.Path.Segments[0].Name
			for _, p := range sig.Generics.Params {
				if p.Kind == syntax.TypeParam && p.Name == name && checkBounds(p.Bounds) {
					return true
				}
			}
			for _, w := range sig.Generics.Where {
				if wpt, ok := w.Type.(*syntax.PathType); ok && wpt.Path != nil && len(wpt.Path.Segments) == 1 && wpt.Path.Segments[0].Name == name {
					if checkBounds(w.Bounds) {
						return true
					}
				}
			}
		}
	}
	return false
}

// isIteratorFnMutCall reports whether mc is a standard iterator adapter call
// whose first argument is required to implement `FnMut` (never `Option::map`
// or `Result::map`, which take `FnOnce`).
func (ck *checker) isIteratorFnMutCall(mc *syntax.MethodCallExpr) bool {
	switch mc.Method {
	case "flat_map", "filter_map", "for_each", "try_for_each", "inspect":
		// Only Iterator defines flat_map/filter_map/for_each/inspect (not Option/Result).
		if rt := ck.exprTys[mc.Recv]; rt.known() && (rt.Def == optionDef || rt.Def == resultDef) {
			return false
		}
		return true
	case "map":
		// Option::map and Result::map take FnOnce; only Iterator::map takes FnMut.
		if rt := ck.exprTys[mc.Recv]; rt.known() && (rt.Def == optionDef || rt.Def == resultDef) {
			return false
		}
		return isIterProducerExpr(mc.Recv)
	}
	return false
}

func isIterProducerExpr(e syntax.Expr) bool {
	mc, ok := unparenExpr(e).(*syntax.MethodCallExpr)
	if !ok {
		return false
	}
	switch mc.Method {
	case "iter", "iter_mut", "into_iter", "chars", "bytes", "lines", "split",
		"map", "filter", "filter_map", "flat_map", "enumerate", "zip", "take", "skip", "rev", "cloned", "copied":
		return true
	}
	return false
}

// checkClosureFnMutEscape inspects one closure body (known not to be in an
// FnOnce expectation context) for captured variables escaping via its return value.
func (ck *checker) checkClosureFnMutEscape(cl *syntax.ClosureExpr, outerLocals map[string]bool) {
	if cl.Async || len(outerLocals) == 0 {
		return
	}
	// If the closure body moves a captured variable, its kind is FnOnce:
	// returning `&mut cap` from a non-move FnOnce closure is valid.
	if ck.closureKinds[cl] == "FnOnce" {
		return
	}
	if _, moved := ck.closureMoves[cl]; moved {
		return
	}

	// Build outerCaps = outerLocals minus closure parameter names.
	outerCaps := copyBoolMap(outerLocals)
	for _, p := range cl.Params {
		removePatNames(p.Pat, outerCaps)
	}
	if len(outerCaps) == 0 {
		return
	}
	if ck.bodyMovesNonCopyCap(cl.Body, outerCaps) {
		return
	}

	// Track inner locals of cl.Body that shadow outerCaps or borrow an outerCap.
	localBorrows := map[string]bool{}
	var retExprs []syntax.Expr
	ck.collectClosureReturns(cl.Body, outerCaps, localBorrows, &retExprs)

	for _, ret := range retExprs {
		ret = unparenExpr(ret)
		if ret == nil {
			continue
		}
		if ck.retEscapesFnMutCapture(cl, ret, outerCaps, localBorrows) {
			ck.errorf(startPos(ret), "", "captured variable cannot escape `FnMut` closure body")
		}
	}
}

func removePatNames(pat syntax.Pat, m map[string]bool) {
	if pat == nil {
		return
	}
	visitSyntax(pat, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok {
			delete(m, ip.Name)
		}
		return true
	})
}

// collectClosureReturns collects returned expressions of a closure body
// (tail expressions and explicit `return` statements outside nested closures/fns)
// while tracking inner `let` bindings that shadow outerCaps or borrow an outerCap.
func (ck *checker) collectClosureReturns(body syntax.Expr, outerCaps, localBorrows map[string]bool, out *[]syntax.Expr) {
	if body == nil {
		return
	}
	// First collect any explicit `return e` statements inside body (not entering
	// nested closures, fns, or async blocks).
	var collectReturns func(e syntax.Expr)
	collectReturns = func(e syntax.Expr) {
		if e == nil {
			return
		}
		switch e := e.(type) {
		case *syntax.ClosureExpr:
			return
		case *syntax.BlockExpr:
			if e.Async {
				return
			}
			for _, s := range e.Stmts {
				switch s := s.(type) {
				case *syntax.LetStmt:
					collectReturns(s.Init)
					if s.Else != nil {
						collectReturns(s.Else)
					}
				case *syntax.ExprStmt:
					collectReturns(s.Expr)
				}
			}
		case *syntax.ReturnExpr:
			if e.X != nil {
				*out = append(*out, e.X)
			}
		case *syntax.IfExpr:
			collectReturns(e.Cond)
			collectReturns(e.Then)
			collectReturns(e.Else)
		case *syntax.MatchExpr:
			collectReturns(e.X)
			for _, arm := range e.Arms {
				collectReturns(arm.Guard)
				collectReturns(arm.Body)
			}
		case *syntax.LoopExpr:
			collectReturns(e.Body)
		case *syntax.WhileExpr:
			collectReturns(e.Cond)
			collectReturns(e.Body)
		case *syntax.ForExpr:
			collectReturns(e.Iter)
			collectReturns(e.Body)
		}
	}
	collectReturns(body)

	// Walk straight-line statements of a block body to track shadowing and
	// localBorrows before reaching the tail expression.
	cur := unparenExpr(body)
	if blk, ok := cur.(*syntax.BlockExpr); ok && !blk.Async {
		for i, s := range blk.Stmts {
			switch s := s.(type) {
			case *syntax.LetStmt:
				borrows := s.Init != nil && exprBorrowsCap(s.Init, outerCaps)
				removePatNames(s.Pat, outerCaps)
				if borrows {
					if ip, ok := s.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
						localBorrows[ip.Name] = true
					}
				}
			case *syntax.ExprStmt:
				if i == len(blk.Stmts)-1 && !s.Semi {
					*out = append(*out, s.Expr)
				}
			}
		}
		return
	}
	*out = append(*out, cur)
}

// exprBorrowsCap reports whether e clearly produces a borrow (reference or
// borrowing iterator) of a variable in outerCaps.
func exprBorrowsCap(e syntax.Expr, outerCaps map[string]bool) bool {
	e = unparenExpr(e)
	switch e := e.(type) {
	case *syntax.RefExpr:
		if e.Raw {
			return false
		}
		return rootVarName(e.X, outerCaps) != ""
	case *syntax.MethodCallExpr:
		switch e.Method {
		case "iter", "iter_mut", "as_slice", "as_mut_slice", "as_str", "chars", "bytes":
			return rootVarName(e.Recv, outerCaps) != ""
		}
	}
	return false
}

// rootVarName returns the base local variable name of a place expression
// (`x`, `x.a`, `x[i]`, `*x`) if it is in set, else "".
func rootVarName(e syntax.Expr, set map[string]bool) string {
	for e != nil {
		e = unparenExpr(e)
		switch x := e.(type) {
		case *syntax.PathExpr:
			if x.Path != nil && x.Path.QSelf == nil && !x.Path.Global && len(x.Path.Segments) == 1 && x.Path.Segments[0].Args == nil {
				name := x.Path.Segments[0].Name
				if set[name] {
					return name
				}
			}
			return ""
		case *syntax.FieldExpr:
			e = x.X
		case *syntax.IndexExpr:
			e = x.X
		case *syntax.UnaryExpr:
			if x.Op == "*" {
				e = x.X
			} else {
				return ""
			}
		default:
			return ""
		}
	}
	return ""
}

// retEscapesFnMutCapture reports whether returned expression ret causes a
// variable captured by outer closure cl to escape cl's FnMut body.
func (ck *checker) retEscapesFnMutCapture(cl *syntax.ClosureExpr, ret syntax.Expr, outerCaps, localBorrows map[string]bool) bool {
	switch ret := ret.(type) {
	case *syntax.RefExpr:
		// `&mut cap` (or `&mut cap.field`): cannot escape FnMut closure body.
		if ret.Mut && !ret.Raw && rootVarName(ret.X, outerCaps) != "" {
			return true
		}

	case *syntax.ClosureExpr:
		if !ret.Move {
			// Nested non-move closure: escapes if it mutably borrows any outerCap,
			// or (when outer is `move`) if it borrows/reads any outerCap.
			innerCaps := copyBoolMap(outerCaps)
			for _, p := range ret.Params {
				removePatNames(p.Pat, innerCaps)
			}
			if ck.bodyMutablyBorrowsCap(ret.Body, innerCaps) {
				return true
			}
			if cl.Move && bodyReadsCap(ret.Body, innerCaps) {
				return true
			}
		} else if len(localBorrows) > 0 {
			// Nested `move` closure capturing a closure-local borrow of an outerCap
			// (e.g. `let mut iter = vec.iter(); move || { iter.next() }`).
			innerBorrows := copyBoolMap(localBorrows)
			for _, p := range ret.Params {
				removePatNames(p.Pat, innerBorrows)
			}
			if bodyReadsCap(ret.Body, innerBorrows) {
				return true
			}
		}

	case *syntax.BlockExpr:
		if ret.Async && !ret.Move {
			if ck.bodyMutablyBorrowsCap(ret, outerCaps) {
				return true
			}
			if cl.Move && bodyReadsCap(ret, outerCaps) {
				return true
			}
		}

	case *syntax.MethodCallExpr:
		// `move || ... .map(|...| { cap; })`: returning an iterator adapter
		// holding a non-move closure that borrows a move-captured variable.
		if cl.Move && isIterAdapterMethod(ret.Method) && (ret.Method != "map" || ck.isIteratorFnMutCall(ret)) {
			for _, arg := range ret.Args {
				if inner, ok := unparenExpr(arg).(*syntax.ClosureExpr); ok && !inner.Move {
					innerCaps := copyBoolMap(outerCaps)
					for _, p := range inner.Params {
						removePatNames(p.Pat, innerCaps)
					}
					if bodyReadsCap(inner.Body, innerCaps) {
						return true
					}
				}
			}
		}
	}
	return false
}

func isIterAdapterMethod(name string) bool {
	switch name {
	case "map", "filter_map", "flat_map", "filter", "inspect", "take_while", "skip_while":
		return true
	}
	return false
}

// bodyMutablyBorrowsCap reports whether body mutably borrows any variable in
// caps (`&mut v`, assignment to `v`, or `&mut self` method call on `v`).
func (ck *checker) bodyMutablyBorrowsCap(body syntax.Expr, caps map[string]bool) bool {
	if body == nil || len(caps) == 0 {
		return false
	}
	found := false
	shadowed := map[string]bool{}
	active := func(name string) bool { return caps[name] && !shadowed[name] }
	visitSyntax(body, func(n any) bool {
		if found {
			return false
		}
		switch n := n.(type) {
		case *syntax.FnItem:
			return false
		case *syntax.IdentPat:
			shadowed[n.Name] = true
		case *syntax.RefExpr:
			if n.Mut && !n.Raw {
				if name := rootVarName(n.X, caps); name != "" && active(name) {
					found = true
					return false
				}
			}
		case *syntax.AssignExpr:
			if name := rootVarName(n.L, caps); name != "" && active(name) {
				found = true
				return false
			}
		case *syntax.MethodCallExpr:
			if name := rootVarName(n.Recv, caps); name != "" && active(name) {
				if t := ck.exprTys[n.Recv]; ck.needsMutSelf(derefBase(t), n.Method) {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

// bodyMovesNonCopyCap reports whether body moves a non-Copy captured variable
// by value (e.g. a bare path statement `d;`, `drop(d)`, `let y = d;`, or a
// by-value argument), making the closure `FnOnce` rather than `FnMut`.
func (ck *checker) bodyMovesNonCopyCap(body syntax.Expr, caps map[string]bool) bool {
	if body == nil || len(caps) == 0 {
		return false
	}
	// Mark PathExprs that are used in place/borrow position (not moved by value).
	notMove := map[syntax.Expr]bool{}
	visitSyntax(body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.ClosureExpr:
			return false
		case *syntax.FnItem:
			return false
		case *syntax.LetStmt:
			if _, wild := n.Pat.(*syntax.WildPat); wild && n.Init != nil {
				notMove[unparenExpr(n.Init)] = true
			}
		case *syntax.RefExpr:
			notMove[unparenExpr(n.X)] = true
		case *syntax.AssignExpr:
			notMove[unparenExpr(n.L)] = true
		case *syntax.FieldExpr:
			notMove[unparenExpr(n.X)] = true
		case *syntax.IndexExpr:
			notMove[unparenExpr(n.X)] = true
		case *syntax.UnaryExpr:
			if n.Op == "*" {
				notMove[unparenExpr(n.X)] = true
			}
		case *syntax.MethodCallExpr:
			if t := ck.exprTys[n.Recv]; ck.borrowingMethod(derefBase(t), n.Method) {
				notMove[unparenExpr(n.Recv)] = true
			}
		}
		return true
	})
	moved := false
	shadowed := map[string]bool{}
	visitSyntax(body, func(n any) bool {
		if moved {
			return false
		}
		switch n := n.(type) {
		case *syntax.ClosureExpr:
			return false
		case *syntax.FnItem:
			return false
		case *syntax.IdentPat:
			shadowed[n.Name] = true
		case *syntax.PathExpr:
			if notMove[n] {
				return false
			}
			if n.Path != nil && n.Path.QSelf == nil && !n.Path.Global && len(n.Path.Segments) == 1 && n.Path.Segments[0].Args == nil {
				name := n.Path.Segments[0].Name
				if caps[name] && !shadowed[name] && ck.movesTy(ck.exprTys[n]) {
					moved = true
					return false
				}
			}
		}
		return true
	})
	return moved
}

// bodyReadsCap reports whether body reads/captures any variable in caps
// (excluding `let _ = v;`, which does not capture v in Rust 2021).
func bodyReadsCap(body syntax.Expr, caps map[string]bool) bool {
	if body == nil || len(caps) == 0 {
		return false
	}
	found := false
	shadowed := map[string]bool{}
	skipWild := map[syntax.Expr]bool{}
	visitSyntax(body, func(n any) bool {
		if found {
			return false
		}
		switch n := n.(type) {
		case *syntax.FnItem:
			return false
		case *syntax.LetStmt:
			if _, wild := n.Pat.(*syntax.WildPat); wild && n.Init != nil {
				skipWild[unparenExpr(n.Init)] = true
			}
		case *syntax.IdentPat:
			shadowed[n.Name] = true
		case *syntax.PathExpr:
			if skipWild[n] {
				return false
			}
			if n.Path != nil && n.Path.QSelf == nil && !n.Path.Global && len(n.Path.Segments) == 1 && n.Path.Segments[0].Args == nil {
				name := n.Path.Segments[0].Name
				if caps[name] && !shadowed[name] {
					found = true
					return false
				}
			}
		case *syntax.MacroCall:
			// Macro arguments like `format!("{}{}", c, s)` can capture outer vars.
			for _, tok := range n.Tokens {
				if tok.Kind == syntax.Ident && caps[tok.Text] && !shadowed[tok.Text] {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}
