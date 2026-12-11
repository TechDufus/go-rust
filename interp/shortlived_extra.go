package interp

import (
	"slices"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Extra short-lived borrow (E0597) and temporary lifetime (E0716) rules.
// Kept in a dedicated file with minimal hooks in borrowck.go, typeck.go,
// blocktail.go, temps.go, staticpat.go, and return_escape.go.

// --- 1. Unpromotable expressions in 'static / outer-lifetime borrows (E0716) ---

// unpromotableRef reports whether r (`&x` or `&mut x`) borrows a value rustc
// does not promote to a static, returning the expression rustc points at (nil
// when promoted or uncertain).
func (ck *checker) unpromotableRef(r *syntax.RefExpr) syntax.Expr {
	if r == nil || r.Raw {
		return nil
	}
	x := unparenExpr(r.X)
	// `&mut expr` is never promoted except empty array literals (`&mut []`,
	// `&mut [_; 0]`).
	if r.Mut && !isEmptyArrayLit(x) && ck.escapingLocal(r) == nil {
		// Don't flag `&mut *p` or `&mut STATIC` or `&mut x.f` where x is a place.
		if !ck.isStaticPlace(x) && ck.rootVar(x) < 0 {
			if _, isDeref := x.(*syntax.UnaryExpr); !isDeref {
				return r.X
			}
		}
	}
	if ck.unpromotable(x, 0) || ck.unpromotableExtra(x, 0) {
		return r.X
	}
	// A reference to a local inside a reference (`&(&y)`) cannot be promoted.
	if inner, ok := x.(*syntax.RefExpr); ok && !inner.Raw {
		if ck.escapingLocal(inner) != nil || ck.borrowedOwnedVar(inner) != nil {
			return r.X
		}
	}
	return nil
}

func isEmptyArrayLit(e syntax.Expr) bool {
	switch a := unparenExpr(e).(type) {
	case *syntax.ArrayExpr:
		return len(a.Elems) == 0
	case *syntax.ArrayRepeatExpr:
		if lit, ok := unparenExpr(a.Len).(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && lit.UOK && lit.U == 0 {
			return true
		}
	}
	return false
}

func (ck *checker) isStaticPlace(e syntax.Expr) bool {
	pe, ok := unparenExpr(e).(*syntax.PathExpr)
	if !ok {
		return false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	cd, ok := ent.(*ConstDef)
	return ok && cd.Static
}

// unpromotableExtra extends ck.unpromotable with additional expressions rustc
// never promotes to 'static:
//   - raw pointer / fn pointer comparisons (`42 as *const i32 == 43 as *const i32`)
//   - raw pointer to integer casts (`&1 as *const i32 as usize`)
//   - raw pointer dereferences (`*(42 as *const i32)`)
//   - union field reads (`Foo { a: &1 }.b`)
//   - `const` items whose value/type has interior mutability (Cell/RefCell/UnsafeCell/union)
//   - rvalues containing `&STATIC` (`&[&FOO]`, `&(&FOO,)`, `&Some(&FOO)`, `&&FOO`)
func (ck *checker) unpromotableExtra(e syntax.Expr, depth int) bool {
	if depth > 16 || e == nil {
		return false
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.BlockExpr:
		if x.Const {
			return false // `const { ... }` is always promoted
		}
		if len(x.Stmts) == 1 {
			if es, ok := x.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
				return ck.unpromotable(es.Expr, depth+1) || ck.unpromotableExtra(es.Expr, depth+1)
			}
		}
	case *syntax.BinaryExpr:
		if ck.unpromotableExtra(x.L, depth+1) || ck.unpromotableExtra(x.R, depth+1) {
			return true
		}
		switch x.Op {
		case "==", "!=", "<", "<=", ">", ">=":
			lt, rt := ck.exprTys[x.L], ck.exprTys[x.R]
			if lt.known() && (lt.Def == ptrDef || lt.Def == fnPtrDef) ||
				rt.known() && (rt.Def == ptrDef || rt.Def == fnPtrDef) {
				return true
			}
		}
	case *syntax.UnaryExpr:
		if x.Op == "*" {
			if bt := ck.exprTys[x.X]; bt.known() && bt.Def == ptrDef {
				return true
			}
		}
		return ck.unpromotableExtra(x.X, depth+1)
	case *syntax.CastExpr:
		if ck.unpromotableExtra(x.X, depth+1) {
			return true
		}
		from, to := ck.exprTys[x.X], ck.exprTys[x]
		if from.known() && (from.Def == ptrDef || from.Def == fnPtrDef) && to.known() && isIntDef(to.Def) {
			return true
		}
	case *syntax.FieldExpr:
		if bt := ck.exprTys[x.X]; bt.known() && bt.Def.Kind == TDUnion {
			// A union field read of a non-place rvalue (`Foo { a: &1 }.b`) is
			// unpromotable; a direct borrow of a union place (`&x.f0`) is not.
			if depth > 0 || ck.rootVar(x.X) < 0 {
				return true
			}
		}
		return ck.unpromotableExtra(x.X, depth+1)
	case *syntax.TupleExpr:
		for _, a := range x.Elems {
			if ck.unpromotableExtra(a, depth+1) {
				return true
			}
		}
	case *syntax.ArrayExpr:
		for _, a := range x.Elems {
			if ck.unpromotableExtra(a, depth+1) {
				return true
			}
		}
	case *syntax.ArrayRepeatExpr:
		if ck.unpromotableExtra(x.Elem, depth+1) {
			return true
		}
	case *syntax.RefExpr:
		if !x.Raw && ck.isStaticPlace(x.X) {
			// `&STATIC` appearing *inside* a promoted rvalue (`&[&FOO]`, `&&FOO`)
			// prevents promotion of the outer rvalue.
			return true
		}
		return ck.unpromotableExtra(x.X, depth+1)
	case *syntax.CallExpr:
		for _, a := range x.Args {
			if ck.unpromotableExtra(a, depth+1) {
				return true
			}
		}
	case *syntax.StructExpr:
		for _, f := range x.Fields {
			if ck.unpromotableExtra(f.Value, depth+1) {
				return true
			}
		}
	case *syntax.PathExpr:
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsValue, ck.mod, nil) })
		if cd, ok := ent.(*ConstDef); ok && !cd.Static {
			return ck.constHasInteriorMut(cd)
		}
	}
	return false
}

// constHasInteriorMut reports whether the constant cd cannot be promoted
// because it may contain interior mutability (UnsafeCell/Cell/RefCell/etc.).
// Note: `const X: Option<Cell<i32>> = None;` IS promoted by rustc because the
// value is trivially `None`, whereas a block body or union/direct Cell is not.
func (ck *checker) constHasInteriorMut(cd *ConstDef) bool {
	if cd == nil || cd.Type == nil {
		return false
	}
	if !ck.syntaxTypeHasInteriorMut(cd.Type, 0) {
		return false
	}
	// If the declared type is directly an interior-mutability type, a union
	// containing one, or an array/ManuallyDrop of one, it's never promoted.
	if ck.syntaxTypeAlwaysInteriorMut(cd.Type, 0) {
		return true
	}
	// Otherwise (e.g. `Option<Cell<i32>>`), it is unpromotable when the
	// initializer's return/tail value is actually assigned or constructed with
	// an interior-mutability value (e.g. `Some(Cell::new(..))`).
	if cd.Expr == nil {
		return false
	}
	return constExprAssignsInteriorMut(cd.Expr)
}

// constExprAssignsInteriorMut reports whether a const initializer e constructs
// or assigns an interior-mutability value into its returned place.
func constExprAssignsInteriorMut(e syntax.Expr) bool {
	exprMentionsInteriorMut := func(ex syntax.Expr) bool {
		if ex == nil {
			return false
		}
		found := false
		visitSyntax(ex, func(n any) bool {
			if found {
				return false
			}
			if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil {
				for _, seg := range pe.Path.Segments {
					if isInteriorMutTypeName(seg.Name) {
						found = true
						return false
					}
				}
			}
			return true
		})
		return found
	}
	b, ok := unparenExpr(e).(*syntax.BlockExpr)
	if !ok || len(b.Stmts) == 0 {
		return exprMentionsInteriorMut(e)
	}
	es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
	if !ok || es.Semi {
		return false
	}
	pe, ok := unparenExpr(es.Expr).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 {
		return exprMentionsInteriorMut(es.Expr)
	}
	retName := pe.Path.Segments[0].Name
	assigned := false
	visitSyntax(b, func(n any) bool {
		if assigned {
			return false
		}
		switch x := n.(type) {
		case *syntax.LetStmt:
			if ip, ok := x.Pat.(*syntax.IdentPat); ok && ip.Name == retName && exprMentionsInteriorMut(x.Init) {
				assigned = true
				return false
			}
		case *syntax.AssignExpr:
			if x.Op == "=" {
				if lp, ok := unparenExpr(x.L).(*syntax.PathExpr); ok && lp.Path != nil && len(lp.Path.Segments) == 1 && lp.Path.Segments[0].Name == retName {
					if exprMentionsInteriorMut(x.R) {
						assigned = true
						return false
					}
				}
			}
		}
		return true
	})
	return assigned
}

func isInteriorMutTypeName(name string) bool {
	switch name {
	case "UnsafeCell", "Cell", "RefCell", "Mutex", "RwLock", "OnceCell", "OnceLock",
		"AtomicBool", "AtomicI8", "AtomicI16", "AtomicI32", "AtomicI64", "AtomicIsize",
		"AtomicU8", "AtomicU16", "AtomicU32", "AtomicU64", "AtomicUsize", "AtomicPtr":
		return true
	}
	return false
}

func (ck *checker) syntaxTypeHasInteriorMut(t syntax.Type, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	switch x := unparenType(t).(type) {
	case *syntax.ArrayType:
		return ck.syntaxTypeHasInteriorMut(x.Elem, depth+1)
	case *syntax.TupleType:
		for _, el := range x.Elems {
			if ck.syntaxTypeHasInteriorMut(el, depth+1) {
				return true
			}
		}
	case *syntax.PathType:
		if x.Path == nil || len(x.Path.Segments) == 0 {
			return false
		}
		last := x.Path.Segments[len(x.Path.Segments)-1]
		if isInteriorMutTypeName(last.Name) {
			return true
		}
		if last.Args != nil && !last.Args.Paren {
			for _, a := range last.Args.Args {
				if a.Type != nil && ck.syntaxTypeHasInteriorMut(a.Type, depth+1) {
					return true
				}
			}
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsType, ck.mod, nil) })
		if td, ok := ent.(*TypeDef); ok && td.Mod != nil && td.Mod.Crate == ck.in.g.main {
			for _, f := range td.Fields {
				if ck.syntaxTypeHasInteriorMut(f.Type, depth+1) {
					return true
				}
			}
			for _, v := range td.Variants {
				for _, f := range v.Fields {
					if ck.syntaxTypeHasInteriorMut(f.Type, depth+1) {
						return true
					}
				}
			}
		}
	}
	return false
}

func (ck *checker) syntaxTypeAlwaysInteriorMut(t syntax.Type, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	switch x := unparenType(t).(type) {
	case *syntax.ArrayType:
		return ck.syntaxTypeAlwaysInteriorMut(x.Elem, depth+1)
	case *syntax.TupleType:
		for _, el := range x.Elems {
			if ck.syntaxTypeAlwaysInteriorMut(el, depth+1) {
				return true
			}
		}
	case *syntax.PathType:
		if x.Path == nil || len(x.Path.Segments) == 0 {
			return false
		}
		last := x.Path.Segments[len(x.Path.Segments)-1]
		if isInteriorMutTypeName(last.Name) {
			return true
		}
		if last.Name == "ManuallyDrop" && last.Args != nil && !last.Args.Paren {
			for _, a := range last.Args.Args {
				if a.Type != nil && ck.syntaxTypeAlwaysInteriorMut(a.Type, depth+1) {
					return true
				}
			}
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsType, ck.mod, nil) })
		if td, ok := ent.(*TypeDef); ok && td.Mod != nil && td.Mod.Crate == ck.in.g.main {
			if td.Kind == TDUnion {
				// Unions use type-based qualification: any union with an
				// interior-mutable field is never promoted.
				for _, f := range td.Fields {
					if ck.syntaxTypeHasInteriorMut(f.Type, depth+1) {
						return true
					}
				}
			} else if td.Kind == TDStruct {
				for _, f := range td.Fields {
					if ck.syntaxTypeAlwaysInteriorMut(f.Type, depth+1) {
						return true
					}
				}
			}
		}
	}
	return false
}

// --- 2. Outer-lifetime checks on locals, normalized projections, casts, statics, UFCS ---

// isOuterLifetime reports whether lt is 'static or a lifetime parameter of an
// enclosing item (in ck.ltScope).
func (ck *checker) isOuterLifetime(lt string) bool {
	return lt == "'static" || (lt != "" && lt != "'_" && slices.Contains(ck.ltScope, lt))
}

// checkVarBorrowForOuter reports E0597/E0716 when e is a local variable that
// holds a borrow of a local (in ck.flow.borrows) or a let-extended temporary
// (tempAt), and e is used where 'static or an outer lifetime is required.
func (ck *checker) checkVarBorrowForOuter(e syntax.Expr) bool {
	i := ck.varIdx(unparenExpr(e))
	if i < 0 {
		return false
	}
	if ck.vars[i].tempAt.Line > 0 {
		ck.errorf(ck.vars[i].tempAt, "E0716", "temporary value dropped while borrowed")
		return true
	}
	reported := false
	for _, list := range [][]borrowRec{ck.flow.borrows, ck.flow.heldLoans} {
		for _, b := range list {
			if b.ref != i || b.call != 0 || b.pos.Line == 0 || b.target < 0 || b.target >= len(ck.vars) {
				continue
			}
			v := &ck.vars[b.target]
			if v.param || v.shortLived {
				continue
			}
			v.shortLived = true
			ck.errorf(b.pos, "E0597", "`%s` does not live long enough", v.name)
			reported = true
		}
	}
	return reported
}

// checkOuterLifetimeValue checks e when its type must live for 'static or an
// outer lifetime parameter: direct `&x`, local `r` holding `&x` or `&temp`,
// `Box::new(inner)`, `&unpromotable`, or a closure capturing borrows of locals.
func (ck *checker) checkOuterLifetimeValue(e syntax.Expr, allowBoxDyn bool) {
	if e == nil {
		return
	}
	x := unparenExpr(e)
	if v := ck.outlivedLocal(x); v != nil && !v.shortLived {
		v.shortLived = true
		ck.errorf(ck.outlivedPos(x), "E0597", "`%s` does not live long enough", v.name)
		return
	}
	if v := ck.borrowedOwnedVar(x); v != nil && !v.shortLived {
		v.shortLived = true
		ck.errorf(ck.outlivedPos(x), "E0597", "`%s` does not live long enough", v.name)
		return
	}
	if re, ok := x.(*syntax.RefExpr); ok {
		if t := ck.unpromotableRef(re); t != nil {
			ck.errorf(startPos(t), "E0716", "temporary value dropped while borrowed")
			return
		}
	}
	if ck.checkVarBorrowForOuter(x) {
		return
	}
	if allowBoxDyn {
		if inner := ck.boxNewArg(x); inner != nil {
			ck.checkOuterLifetimeValue(inner, false)
			return
		}
	}
	if cl, limit := ck.closureOf(x); cl != nil {
		_, viaVar := x.(*syntax.PathExpr)
		ck.checkStaticClosureCaptures(cl, limit, viaVar)
	}
}

// checkStaticClosureCaptures checks a closure required to be `'static` (e.g.
// passed to `F: FnOnce() + 'static` or coerced to `Box<dyn Fn(...)>`).
//   - For `move` closures: checks captured locals that hold a borrow of a local
//     (`let y = &x; foo(move || *y)`) -> E0597 at `&x`, or `tempAt` -> E0716.
//   - For non-`move` closures referenced through a local variable (`viaVar`,
//     e.g. `let c = || { p.x += 5; }; c` or `let f = |x| { factorial.as_ref()... };
//     Box::new(f)`): reports E0597 only for captured locals that are clearly
//     borrowed (mutated, referenced, or receiver of a method call), leaving
//     direct closure literals to `closureEscape` (E0373).
func (ck *checker) checkStaticClosureCaptures(cl *syntax.ClosureExpr, limit int, viaVar bool) {
	if cl == nil || cl.Body == nil {
		return
	}
	bound := map[string]bool{}
	for _, p := range cl.Params {
		patBoundNames(p.Pat, bound)
	}
	reported := map[int]bool{}
	if cl.Move {
		visitSyntax(cl.Body, func(n any) bool {
			switch x := n.(type) {
			case *syntax.LetStmt:
				patBoundNames(x.Pat, bound)
				return true
			case *syntax.PathExpr:
				if x.Path == nil || x.Path.QSelf != nil || x.Path.Global || len(x.Path.Segments) != 1 {
					return true
				}
				name := x.Path.Segments[0].Name
				if bound[name] {
					return true
				}
				idx := -1
				for i := min(limit, len(ck.vars)) - 1; i >= 0; i-- {
					if ck.vars[i].name == name {
						idx = i
						break
					}
				}
				if idx < 0 || reported[idx] {
					return true
				}
				if ck.vars[idx].tempAt.Line > 0 {
					reported[idx] = true
					ck.errorf(ck.vars[idx].tempAt, "E0716", "temporary value dropped while borrowed")
					return true
				}
				for _, list := range [][]borrowRec{ck.flow.borrows, ck.flow.heldLoans} {
					for _, b := range list {
						if b.ref == idx && b.call == 0 && b.pos.Line > 0 && b.target >= 0 && b.target < len(ck.vars) {
							v := &ck.vars[b.target]
							if !v.param && !v.shortLived {
								reported[idx] = true
								v.shortLived = true
								ck.errorf(b.pos, "E0597", "`%s` does not live long enough", v.name)
							}
						}
					}
				}
			}
			return true
		})
		return
	}
	if !viaVar {
		return
	}
	// Non-move closure passed via a local variable: report E0597 for locals
	// clearly borrowed by the closure (mutated in assign/compound-assign,
	// addressed by `&`, or used as method receiver).
	checkBorrowed := func(e syntax.Expr) {
		if e == nil {
			return
		}
		var name string
		var pos syntax.Pos
		switch y := unparenExpr(e).(type) {
		case *syntax.PathExpr:
			if y.Path != nil && y.Path.QSelf == nil && !y.Path.Global && len(y.Path.Segments) == 1 {
				name, pos = y.Path.Segments[0].Name, y.Pos
			}
		case *syntax.FieldExpr:
			if pe, ok := unparenExpr(y.X).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 {
				name, pos = pe.Path.Segments[0].Name, pe.Pos
			}
		}
		if name == "" || bound[name] {
			return
		}
		idx := -1
		for i := min(limit, len(ck.vars)) - 1; i >= 0; i-- {
			if ck.vars[i].name == name {
				idx = i
				break
			}
		}
		if idx < 0 || reported[idx] || ck.vars[idx].param || ck.vars[idx].shortLived {
			return
		}
		reported[idx] = true
		ck.vars[idx].shortLived = true
		ck.errorf(pos, "E0597", "`%s` does not live long enough", ck.vars[idx].name)
	}
	visitSyntax(cl.Body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.LetStmt:
			patBoundNames(x.Pat, bound)
		case *syntax.AssignExpr:
			checkBorrowed(x.L)
		case *syntax.RefExpr:
			if !x.Raw {
				checkBorrowed(x.X)
			}
		case *syntax.MethodCallExpr:
			checkBorrowed(x.Recv)
		}
		return true
	})
}

func patBoundNames(p syntax.Pat, out map[string]bool) {
	if p == nil {
		return
	}
	visitSyntax(p, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok {
			out[ip.Name] = true
		}
		return true
	})
}

// boxNewArg returns the single argument of `Box::new(arg)` (or nil).
func (ck *checker) boxNewArg(e syntax.Expr) syntax.Expr {
	c, ok := unparenExpr(e).(*syntax.CallExpr)
	if !ok || len(c.Args) != 1 {
		return nil
	}
	pe, ok := c.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
		return nil
	}
	segs := pe.Path.Segments
	if segs[len(segs)-1].Name == "new" && segs[len(segs)-2].Name == "Box" {
		return c.Args[0]
	}
	return nil
}

// isStaticDynBox reports whether syntax type t is `Box<dyn Trait>` (or
// `Option<Box<dyn Trait>>`) whose trait object has default `'static` lifetime
// (i.e. no explicit `+ 'a` or `+ '_` lifetime bound).
func isStaticDynBox(t syntax.Type) bool {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Box" || last.Args == nil || last.Args.Paren || len(last.Args.Args) != 1 {
		return false
	}
	arg := last.Args.Args[0].Type
	dt, ok := unparenType(arg).(*syntax.DynTraitType)
	if !ok {
		return false
	}
	for _, b := range dt.Bounds {
		if b.Trait == nil && b.Lifetime != "" && b.Lifetime != "'static" {
			return false // explicit `+ 'a` or `+ '_`
		}
	}
	return true
}

// checkCastStaticDyn is intentionally a no-op: in expression position,
// `as Box<dyn Foo>` has an inferred object lifetime (not `'static`), whereas
// `Box<dyn Foo>` in function signatures or let annotations defaults to `'static`.
func (ck *checker) checkCastStaticDyn(e *syntax.CastExpr) {}

// checkLetStaticExtra extends checkStaticBorrow in `let pat: Type = init;` with:
//   - `<QSelf as Trait>::Assoc` normalizing to `&'static ...` or `&'a ...`
//   - `let f3: &'a Fat<[isize]> = f2;` where `f2` is a local holding `&f1`
//   - `let _: &'static _ = &unpromotable_extra;`
//
// `let x: Box<dyn Trait> = Box::new(&local);` is accepted: the box's object
// lifetime is inferred in a fn body, so only an escape (a `'static` param,
// an outer binding) rejects it, and those rules live elsewhere.
func (ck *checker) checkLetStaticExtra(t syntax.Type, init syntax.Expr) {
	if t == nil || init == nil {
		return
	}
	norm := ck.normalizeAssocSyntaxType(t)
	if norm != nil && norm != t {
		ck.checkStaticBorrow(norm, init)
		t = norm
	}
	if rt, ok := unparenType(t).(*syntax.RefType); ok && ck.isOuterLifetime(rt.Lifetime) {
		// Handle nested `let z: &'a &usize = &(&y);` (E0597 on y AND E0716 on &y).
		if re, ok := unparenExpr(init).(*syntax.RefExpr); ok && !re.Raw {
			if inner, ok := unparenExpr(re.X).(*syntax.RefExpr); ok && !inner.Raw {
				if v := ck.escapingLocal(inner); v != nil && !v.shortLived {
					v.shortLived = true
					ck.errorf(inner.ExprPos(), "E0597", "`%s` does not live long enough", v.name)
				}
			}
			if u := ck.unpromotableRef(re); u != nil {
				pos := startPos(u)
				if b, ok := unparenExpr(u).(*syntax.BlockExpr); ok && b.Unsafe && b.UnsafePos.Line > 0 {
					pos = b.UnsafePos
				}
				ck.errorf(pos, "E0716", "temporary value dropped while borrowed")
				return
			}
		}
		ck.checkVarBorrowForOuter(init)
	}
}

// normalizeAssocSyntaxType resolves a simple `<QSelf as Trait>::Assoc` syntax
// type against user trait impls when there is a single matching impl, returning
// the substituted associated type syntax (or nil).
func (ck *checker) normalizeAssocSyntaxType(t syntax.Type) syntax.Type {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf == nil || pt.Path.QTrait == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	var tr *TraitDef
	ck.quiet(func() { tr, _ = ck.in.resolvePathIn(pt.Path.QTrait, nsType, ck.mod, nil).(*TraitDef) })
	if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
		return nil
	}
	assocName := pt.Path.Segments[len(pt.Path.Segments)-1].Name
	qself := unparenType(pt.Path.QSelf)
	// Match against trait impls for tr.
	for _, im := range ck.in.g.userImpls {
		if im.Trait != tr || im.Item == nil || im.Item.SelfTy == nil {
			continue
		}
		ltMap := matchSyntaxSelfForLifetime(im.Item.SelfTy, qself)
		if ltMap == nil {
			continue
		}
		for _, sub := range im.Item.Items {
			ta, ok := sub.(*syntax.TypeAliasItem)
			if !ok || ta.Name != assocName || ta.Type == nil {
				continue
			}
			return substSyntaxLifetime(ta.Type, ltMap)
		}
	}
	return nil
}

// matchSyntaxSelfForLifetime matches an impl's Self syntax type against a
// written QSelf syntax type for simple cases (`()` vs `()`, `&'a ()` vs
// `&'static ()`), returning a lifetime substitution map (non-nil on match).
func matchSyntaxSelfForLifetime(implSelf, qself syntax.Type) map[string]string {
	implSelf = unparenType(implSelf)
	qself = unparenType(qself)
	switch a := implSelf.(type) {
	case *syntax.TupleType:
		b, ok := qself.(*syntax.TupleType)
		if !ok || len(a.Elems) != len(b.Elems) {
			return nil
		}
		out := map[string]string{}
		for i := range a.Elems {
			sub := matchSyntaxSelfForLifetime(a.Elems[i], b.Elems[i])
			if sub == nil {
				return nil
			}
			for k, v := range sub {
				out[k] = v
			}
		}
		return out
	case *syntax.RefType:
		b, ok := qself.(*syntax.RefType)
		if !ok || a.Mut != b.Mut {
			return nil
		}
		sub := matchSyntaxSelfForLifetime(a.Elem, b.Elem)
		if sub == nil {
			return nil
		}
		if a.Lifetime != "" && a.Lifetime != "'_" && a.Lifetime != "'static" {
			sub[a.Lifetime] = b.Lifetime
		}
		return sub
	case *syntax.PathType:
		b, ok := qself.(*syntax.PathType)
		if !ok || a.Path == nil || b.Path == nil || len(a.Path.Segments) != len(b.Path.Segments) {
			return nil
		}
		for i := range a.Path.Segments {
			if a.Path.Segments[i].Name != b.Path.Segments[i].Name {
				return nil
			}
		}
		return map[string]string{}
	}
	return nil
}

func substSyntaxLifetime(t syntax.Type, ltMap map[string]string) syntax.Type {
	if rt, ok := unparenType(t).(*syntax.RefType); ok {
		lt := rt.Lifetime
		if mapped, ok := ltMap[lt]; ok {
			lt = mapped
		}
		cp := *rt
		cp.Lifetime = lt
		return &cp
	}
	return t
}

// checkStaticMutAssign reports E0597/E0716 when assigning a local borrow or
// unpromotable temporary to a `static mut` item of reference type (elided or
// explicit `'static`, since static items default elided lifetimes to `'static`).
func (ck *checker) checkStaticMutAssign(l, r syntax.Expr) {
	pe, ok := unparenExpr(l).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil {
		return
	}
	if len(pe.Path.Segments) == 1 && !pe.Path.Global && ck.hasVar(pe.Path.Segments[0].Name) {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	sd, ok := ent.(*ConstDef)
	if !ok || !sd.Static || sd.Type == nil {
		return
	}
	if _, isRef := unparenType(sd.Type).(*syntax.RefType); isRef {
		ck.checkOuterLifetimeValue(r, false)
	}
}

// checkStaticItemCall checks calls to a `const` or `static` item (free,
// associated inherent, or trait associated) whose declared type is a function
// pointer or `&dyn Fn(...)` with a `&'static` parameter:
//   - `const FUN: fn(&'static ()) = ...; FUN(&x);`
//   - `A::ASSOCIATED_FUN(&x);`
//   - `<_>::TRAIT_ASSOCIATED_FUN(&x);`
//   - `static FOO: &'static (dyn Fn(&'static u8) + Send + Sync) = &drop; FOO(&n);`
func (ck *checker) checkStaticItemCall(p *syntax.Path, e *syntax.CallExpr) {
	if p == nil || len(p.Segments) == 0 || len(e.Args) == 0 {
		return
	}
	if p.QSelf == nil && len(p.Segments) == 1 && !p.Global && ck.hasVar(p.Segments[0].Name) {
		return
	}
	var declTy syntax.Type
	if p.QSelf != nil {
		// `<_>::TRAIT_ASSOCIATED_FUN(&x)` or `<T>::ASSOC(&x)`: find unique
		// trait/inherent associated const with this name.
		name := p.Segments[len(p.Segments)-1].Name
		if p.QTrait != nil {
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(p.QTrait, nsType, ck.mod, nil).(*TraitDef) })
			if tr != nil && tr.Item != nil {
				for _, sub := range tr.Item.Items {
					if ci, ok := sub.(*syntax.ConstItem); ok && ci.Name == name {
						declTy = ci.Type
						break
					}
				}
			}
		} else {
			// `<_>::CONST`: look for a single user trait/impl const of that name.
			var found syntax.Type
			n := 0
			for _, im := range ck.in.g.userImpls {
				if im.Item == nil {
					continue
				}
				for _, sub := range im.Item.Items {
					if ci, ok := sub.(*syntax.ConstItem); ok && ci.Name == name {
						found = ci.Type
						n++
					}
				}
			}
			seenTr := map[*TraitDef]bool{}
			for _, im := range ck.in.g.userImpls {
				if im.Trait == nil || seenTr[im.Trait] || im.Trait.Item == nil {
					continue
				}
				seenTr[im.Trait] = true
				for _, sub := range im.Trait.Item.Items {
					if ci, ok := sub.(*syntax.ConstItem); ok && ci.Name == name {
						found = ci.Type
						n++
					}
				}
			}
			if n == 1 {
				declTy = found
			}
		}
	} else {
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsValue, ck.mod, nil) })
		switch d := ent.(type) {
		case *ConstDef:
			declTy = d.Type
		default:
			// Associated const on a type: `A::ASSOCIATED_FUN` or `B::ALSO_ASSOCIATED_FUN`.
			if len(p.Segments) >= 2 {
				typePath := &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: p.Segments[:len(p.Segments)-1]}
				var tent any
				ck.quiet(func() { tent = ck.in.resolvePathIn(typePath, nsType, ck.mod, nil) })
				if td, ok := tent.(*TypeDef); ok {
					cname := p.Segments[len(p.Segments)-1].Name
					for _, im := range td.Impls {
						if im.Item == nil {
							continue
						}
						for _, sub := range im.Item.Items {
							if ci, ok := sub.(*syntax.ConstItem); ok && ci.Name == cname {
								declTy = ci.Type
								break
							}
						}
					}
				}
			}
		}
	}
	if declTy == nil {
		return
	}
	paramTys := callableSyntaxParamTypes(declTy)
	for i, pt := range paramTys {
		if i >= len(e.Args) {
			break
		}
		if rt, ok := unparenType(pt).(*syntax.RefType); ok && rt.Lifetime == "'static" {
			ck.checkOuterLifetimeValue(e.Args[i], false)
		}
	}
}

// callableSyntaxParamTypes extracts the parameter syntax types of `fn(...)` or
// `&dyn Fn(...)` / `Box<dyn Fn(...)>`.
func callableSyntaxParamTypes(t syntax.Type) []syntax.Type {
	t = unparenType(t)
	if rt, ok := t.(*syntax.RefType); ok {
		t = unparenType(rt.Elem)
	}
	switch x := t.(type) {
	case *syntax.FnPtrType:
		return x.Params
	case *syntax.DynTraitType:
		for _, b := range x.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if (last.Name == "Fn" || last.Name == "FnMut" || last.Name == "FnOnce") && last.Args != nil && last.Args.Paren {
				return last.Args.Inputs
			}
		}
	}
	return nil
}

// checkInherentUfcsForced checks inherent associated function calls with
// lifetime/type annotations on the Self type and/or method:
//   - `A::<'a>::new(&v, 22)`
//   - `A::<'a>::new::<&'a u32>(&v, &v)`
//   - `<A<'a>>::new(&v, 22)`
//   - `<A<'a>>::new::<&'a u32>(&v, &v)`
func (ck *checker) checkInherentUfcsForced(p *syntax.Path, e *syntax.CallExpr) {
	if p == nil || len(p.Segments) == 0 {
		return
	}
	var td *TypeDef
	var selfArgs *syntax.GenericArgs
	var methodSeg syntax.PathSegment
	if p.QSelf != nil && p.QTrait == nil {
		pt, ok := unparenType(p.QSelf).(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
		td, _ = ent.(*TypeDef)
		selfArgs = pt.Path.Segments[len(pt.Path.Segments)-1].Args
		methodSeg = p.Segments[len(p.Segments)-1]
	} else if p.QSelf == nil && len(p.Segments) >= 2 {
		typePath := &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: p.Segments[:len(p.Segments)-1]}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(typePath, nsType, ck.mod, nil) })
		td, _ = ent.(*TypeDef)
		selfArgs = p.Segments[len(p.Segments)-2].Args
		methodSeg = p.Segments[len(p.Segments)-1]
	} else {
		// Also handle turbofish on single-segment std generic functions like
		// `drop::<&'a i32>(&x)` (also via `let f = &drop::<&'a i32>; f(&x)`).
		if p.QSelf == nil && len(p.Segments) >= 1 {
			last := p.Segments[len(p.Segments)-1]
			if last.Args != nil && !last.Args.Paren && (last.Name == "drop" || last.Name == "forget") && len(e.Args) == 1 {
				for _, a := range last.Args.Args {
					if a.Type != nil {
						if rt, ok := unparenType(a.Type).(*syntax.RefType); ok && ck.isOuterLifetime(rt.Lifetime) {
							ck.checkOuterLifetimeValue(e.Args[0], false)
						}
					}
				}
			}
		}
		return
	}
	if td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
		return
	}
	var fd *FnDef
	var implItem *syntax.ImplItem
	for _, im := range td.Impls {
		if f, ok := im.Fns[methodSeg.Name]; ok {
			if fd != nil {
				return // ambiguous
			}
			fd = f
			implItem = im.Item
		}
	}
	if fd == nil || fd.Item == nil || implItem == nil {
		return
	}
	// Map impl lifetime parameters to the written lifetime arguments on Self.
	forcedLts := map[string]bool{"'static": true}
	if selfArgs != nil && !selfArgs.Paren {
		var implLts []string
		if sp, ok := unparenType(implItem.SelfTy).(*syntax.PathType); ok && sp.Path != nil && len(sp.Path.Segments) > 0 {
			if sga := sp.Path.Segments[len(sp.Path.Segments)-1].Args; sga != nil && !sga.Paren {
				for _, a := range sga.Args {
					if a.Lifetime != "" {
						implLts = append(implLts, a.Lifetime)
					}
				}
			}
		}
		k := 0
		for _, a := range selfArgs.Args {
			if a.Lifetime == "" {
				continue
			}
			if k < len(implLts) && ck.isOuterLifetime(a.Lifetime) {
				forcedLts[implLts[k]] = true
			}
			k++
		}
	}
	forcedTys := ck.forcedOuterRefs(typeParamNames(&fd.Item.Sig.Generics), methodSeg.Args)
	argOff := 0
	if fd.Item.Sig.SelfParam != nil {
		argOff = 1
	}
	for i, prm := range fd.Item.Sig.Params {
		ai := i + argOff
		if ai >= len(e.Args) {
			break
		}
		if rt, ok := unparenType(prm.Type).(*syntax.RefType); ok && forcedLts[rt.Lifetime] {
			arg := e.Args[ai]
			v := ck.outlivedLocal(arg)
			if v == nil {
				v = ck.borrowedOwnedVar(arg)
			}
			if v != nil {
				ck.errorf(ck.outlivedPos(arg), "E0597", "`%s` does not live long enough", v.name)
			} else {
				ck.checkOuterLifetimeValue(arg, false)
			}
			continue
		}
		if forcedTys != nil {
			ck.forcedBorrow(forcedTys, prm.Type, e.Args[ai])
		}
	}
}

// --- 3. Field/deref escapes, Cell::set dropck cycles, and loop back-edge escapes ---

// noteEscapeExtra extends noteEscape for:
//   - field/index assignments (`x.f = Some(&y)`, `long1.0 = &short1`, `zook.button = ...`)
//   - deref assignments (`*x = Some(&mut z.1)`, `*d = D(&y)`, `*lock.lock().unwrap() = &z`)
//   - `match` scrutinee ref-binding escaping (`msg = m;`)
//   - `static mut` assignments (`BAR = &n`)
func (ck *checker) noteEscapeExtra(l, r syntax.Expr) {
	if ck.flow.moved == nil {
		return
	}
	ck.checkStaticMutAssign(l, r)

	lu := unparenExpr(l)
	// Case A: bare variable `msg = m;` where `m` is a ref binding into a
	// temporary match scrutinee -> E0716 if `msg` is used after the match.
	if ref := ck.varIdx(lu); ref >= 0 {
		if src := ck.varIdx(unparenExpr(r)); src >= 0 && ck.vars[src].matchTempAt.Line > 0 && src > ref {
			// Mark an escape of the match temporary if `ref` outlives `src`.
			ck.flow.matchTempEscapes = append(ck.flow.matchTempEscapes, matchTempEscape{
				ref:    ref,
				src:    src,
				tempAt: ck.vars[src].matchTempAt,
			})
		}
		// Let-extended temporary escaping via reborrow/slice or Box<dyn Trait>
		// (whose virtual destructor drops after the inner block ends):
		//   `{ let x: &[isize] = &vec![...]; y = &x[1..]; } y.use_ref();`
		//   `{ let ss = &id(1); blah = Box::new(ss) as Box<dyn Foo>; }`
		if re, ok := unparenExpr(r).(*syntax.RefExpr); ok && !re.Raw {
			if src := ck.rootVar(re.X); src > ref && ck.vars[src].tempAt.Line > 0 {
				ck.flow.matchTempEscapes = append(ck.flow.matchTempEscapes, matchTempEscape{
					ref:    ref,
					src:    src,
					tempAt: ck.vars[src].tempAt,
				})
			}
		}
		if ce, ok := unparenExpr(r).(*syntax.CastExpr); ok {
			if inner := ck.boxNewArg(ce.X); inner != nil {
				if src := ck.varIdx(unparenExpr(inner)); src > ref && ck.vars[src].tempAt.Line > 0 {
					ck.flow.matchTempEscapes = append(ck.flow.matchTempEscapes, matchTempEscape{
						ref:      ref,
						src:      src,
						tempAt:   ck.vars[src].tempAt,
						dropSees: true,
					})
				}
			}
		}
		// Assigning a `Box::new(f)` into `factorial = Some(Box::new(f))` where
		// `factorial: Option<Box<dyn Fn(...)>>` (default 'static).
		if refTy := ck.vars[ref].ty; refTy.known() {
			ck.checkAssignToStaticDyn(ref, r)
		}
		// Assigning a `move` closure (or block ending in one) that captured a
		// Drop local (e.g. `_w = { let u = NoisyDrop(&v); move || u.0.len() }`).
		if ck.exprIsMoveClosureCapturingDrop(r) {
			ck.vars[ref].closureCapturesDrop = true
		}
		return
	}

	// Case B: field/index assignment (`x.f = r`, `x.0 = r`, `x[i] = r`).
	switch lu.(type) {
	case *syntax.FieldExpr, *syntax.IndexExpr:
		if ref := ck.rootVar(lu); ref >= 0 {
			// Don't treat field writes through a `&mut` reference as storing
			// into the local reference variable itself.
			if t := ck.vars[ref].ty; !t.known() || (t.Def != refDef && t.Def != ptrDef) {
				ck.noteStored(ref, r)
				// Also record direct `&short` of a `ref`-typed local declared
				// after `ref` when `ref` has a Drop impl (`long1.0 = &short1`).
				if re, ok := unparenExpr(r).(*syntax.RefExpr); ok && !re.Raw && ck.dropSees(ref) {
					if ti := ck.varIdx(unparenExpr(re.X)); ti > ref && ck.vars[ti].ty.known() && ck.vars[ti].ty.Def == refDef {
						ck.flow.escapes = append(ck.flow.escapes, escapeRec{ref: ref, target: ti, pos: re.ExprPos()})
					} else if ti > ref && !ck.vars[ti].ty.known() {
						ck.flow.escapes = append(ck.flow.escapes, escapeRec{ref: ref, target: ti, pos: re.ExprPos()})
					}
				}
				return
			}
		}
	case *syntax.UnaryExpr:
		u := lu.(*syntax.UnaryExpr)
		if u.Op != "*" {
			return
		}
		// Case C1: `*lock.lock().unwrap() = &z;` / `*lock.write().unwrap() = &z;`
		if lockIdx := ck.syncGuardRoot(u.X); lockIdx >= 0 {
			ck.noteStored(lockIdx, r)
			return
		}
		// Case C2: `*x = Some(&mut z.1)` / `*d = D(&y)` where `x` or `d` is a
		// `&mut` whose target type carries `'static`.
		if pi := ck.varIdx(unparenExpr(u.X)); pi >= 0 && ck.vars[pi].staticPointee {
			for _, s := range ck.storedLoans(r, nil, 0) {
				if s.target >= 0 && s.target < len(ck.vars) && !ck.vars[s.target].param && !ck.vars[s.target].shortLived {
					ck.vars[s.target].shortLived = true
					ck.errorf(s.pos, "E0597", "`%s` does not live long enough", ck.vars[s.target].name)
				}
			}
		}
	}
}

// checkAssignToStaticDyn checks `factorial = Some(Box::new(f))` when the LHS
// local was declared with a type containing a `'static` `Box<dyn ...>` (e.g.
// `Option<Box<dyn Fn(u32) -> u32>>`).
func (ck *checker) checkAssignToStaticDyn(ref int, r syntax.Expr) {
	if !ck.vars[ref].hasStaticDynBox {
		return
	}
	visitSyntax(r, func(n any) bool {
		if c, ok := n.(*syntax.CallExpr); ok {
			if inner := ck.boxNewArg(c); inner != nil {
				ck.checkOuterLifetimeValue(inner, false)
				return false
			}
		}
		return true
	})
}

func syntaxTypeContainsStaticDynBox(t syntax.Type) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if ty, ok := n.(syntax.Type); ok && isStaticDynBox(ty) {
			found = true
			return false
		}
		return true
	})
	return found
}

// syncGuardRoot returns the local variable index of `lock` in
// `lock.lock().unwrap()` / `lock.write().unwrap()` (when `lock` is a Mutex or
// RwLock local), or -1.
func (ck *checker) syncGuardRoot(e syntax.Expr) int {
	mc, ok := unparenExpr(e).(*syntax.MethodCallExpr)
	if !ok {
		return -1
	}
	if mc.Method == "unwrap" || mc.Method == "expect" {
		mc, ok = unparenExpr(mc.Recv).(*syntax.MethodCallExpr)
		if !ok {
			return -1
		}
	}
	if mc.Method != "lock" && mc.Method != "write" && mc.Method != "read" {
		return -1
	}
	i := ck.varIdx(unparenExpr(mc.Recv))
	if i < 0 || !ck.vars[i].ty.known() {
		return -1
	}
	t := ck.vars[i].ty
	for t.known() && t.Def == refDef {
		t = t.arg(0)
	}
	if t.known() && t.Def.Kind == TDNative && (t.Def.Name == "Mutex" || t.Def.Name == "RwLock") {
		return i
	}
	return -1
}

// noteCellSetEscape checks `v.0.set(Some(&v))` / `d1.p.set(Some(&d2))` on a
// Cell field of a local whose type implements Drop:
//   - self-reference (`target == ref`): Drop type holding `&self` is E0597.
//   - forward reference (`target > ref`): recorded as escape for dropck.
//   - mutual cycle (`d1` holds `&d2` and `d2` holds `&d1`, both Drop): E0597.
func (ck *checker) noteCellSetEscape(e *syntax.MethodCallExpr) {
	if ck.flow.moved == nil || len(e.Args) != 1 {
		return
	}
	if e.Method != "set" && e.Method != "replace" {
		return
	}
	rt := ck.exprTys[e.Recv]
	isKnownCell := rt.known() && rt.Def.Kind == TDNative && (rt.Def.Name == "Cell" || rt.Def.Name == "RefCell")
	ref := ck.rootVar(e.Recv)
	if ref < 0 || !ck.dropSees(ref) {
		return
	}
	if !isKnownCell && (rt.known() || e.Method != "set") {
		return
	}
	for _, s := range ck.storedLoans(e.Args[0], nil, 0) {
		switch {
		case s.target == ref:
			if !ck.vars[ref].shortLived {
				ck.vars[ref].shortLived = true
				if ck.selfLoanIsSubplace(e.Args[0], ref) {
					ck.errorf(s.pos, "E0713", "borrow may still be in use when destructor runs")
				} else {
					ck.errorf(s.pos, "E0597", "`%s` does not live long enough", ck.vars[ref].name)
				}
			}
		case !isKnownCell:
			continue
		case s.target > ref:
			ck.flow.escapes = append(ck.flow.escapes, escapeRec{ref: ref, target: s.target, pos: s.pos})
		case s.target >= 0 && s.target < ref && ck.dropSees(s.target):
			// Check if `s.target` already holds a borrow of `ref` (mutual cycle).
			for _, es := range ck.flow.escapes {
				if es.ref == s.target && es.target == ref {
					if !ck.vars[ref].shortLived {
						ck.vars[ref].shortLived = true
						ck.errorf(es.pos, "E0597", "`%s` does not live long enough", ck.vars[ref].name)
					}
					break
				}
			}
			// Record reverse edge too in case `s.target` borrows `ref` later.
			ck.flow.escapes = append(ck.flow.escapes, escapeRec{ref: ref, target: s.target, pos: s.pos})
		}
	}
}

// noteChannelSendEscape checks `tx.send(&x)` inside a block where `(tx, rx)`
// came from `mpsc::channel()`: links the borrow of `x` to both `tx` and `rx`
// so returning `(tx, rx)` or `rx` from a block catches `x` not living long enough.
func (ck *checker) noteChannelSendEscape(e *syntax.MethodCallExpr) {
	if ck.flow.moved == nil || e.Method != "send" || len(e.Args) != 1 {
		return
	}
	i := ck.varIdx(unparenExpr(e.Recv))
	if i < 0 {
		return
	}
	t := ck.vars[i].ty
	for t.known() && t.Def == refDef {
		t = t.arg(0)
	}
	if !t.known() || t.Def.Kind != TDNative || (t.Def.Name != "Sender" && t.Def.Name != "SyncSender") {
		return
	}
	loans := ck.storedLoans(e.Args[0], nil, 0)
	if len(loans) == 0 {
		return
	}
	for _, s := range loans {
		if s.target > i {
			ck.flow.escapes = append(ck.flow.escapes, escapeRec{ref: i, target: s.target, pos: s.pos})
		}
		ck.flow.heldLoans = append(ck.flow.heldLoans, borrowRec{
			ref:    i,
			target: s.target,
			pos:    s.pos,
		})
	}
}

// endLoopBodyEscapes reports E0597 for locals declared inside a loop body
// (`target >= mark`) whose borrow was stored into an outer local (`ref < mark`)
// when the loop can iterate again and the outer local is read (or mutated by a
// collection method) in the loop body or condition.
func (ck *checker) endLoopBodyEscapes(mark int, body *syntax.BlockExpr, cond syntax.Expr) {
	if ck.flow.moved == nil || ck.div {
		// Unconditional break/return at end of loop body: loop does not repeat.
		return
	}
	for _, es := range ck.flow.escapes {
		if es.target < mark || es.ref >= mark || es.ref < 0 {
			continue
		}
		if ck.vars[es.target].shortLived {
			continue
		}
		name := ck.vars[es.ref].name
		if es.viaMutMethod || exprReadsVar(cond, name) || blockReadsVar(body, name) {
			ck.vars[es.target].shortLived = true
			ck.errorf(es.pos, "E0597", "`%s` does not live long enough", ck.vars[es.target].name)
		}
	}
}

// blockReadsVar reports whether body reads (not merely overwrites via `v = ...`)
// the variable named `name`.
func blockReadsVar(b *syntax.BlockExpr, name string) bool {
	if b == nil {
		return false
	}
	return exprReadsVar(b, name)
}

func exprReadsVar(root any, name string) bool {
	if root == nil {
		return false
	}
	found := false
	visitSyntax(root, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.AssignExpr:
			if x.Op == "=" {
				if pe, ok := unparenExpr(x.L).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name {
					// Bare overwrite `p = rhs`: only check rhs!
					if exprReadsVar(x.R, name) {
						found = true
					}
					return false
				}
			}
		case *syntax.PathExpr:
			if x.Path != nil && x.Path.QSelf == nil && !x.Path.Global && len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == name {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// endMatchTempEscapes checks matchTempEscapes when locals from `mark` go out of
// scope: if `ref < mark <= src` and `ref` is mentioned in a later statement,
// emit E0716 at `tempAt`.
func (ck *checker) endMatchTempEscapes(mark int) {
	if len(ck.flow.matchTempEscapes) == 0 {
		return
	}
	kept := ck.flow.matchTempEscapes[:0]
	for _, m := range ck.flow.matchTempEscapes {
		if m.ref >= mark {
			continue
		}
		if m.src >= mark {
			if m.dropSees {
				ck.errorf(m.tempAt, "E0716", "temporary value dropped while borrowed")
				continue
			}
			name := ck.vars[m.ref].name
			for f := len(ck.flow.frames) - 1; f >= 0; f-- {
				fr := ck.flow.frames[f]
				if fr.i+1 > len(fr.stmts) {
					continue
				}
				res := mentions(fr.stmts[fr.i+1:], name)
				if res == mentionYes {
					ck.errorf(m.tempAt, "E0716", "temporary value dropped while borrowed")
				}
				if res != mentionNo {
					break
				}
			}
			continue
		}
		kept = append(kept, m)
	}
	ck.flow.matchTempEscapes = kept
}

// --- 4. Extra storedLoans / blockTailEscape / tailTemps ---

// storedLoansExtra handles expression forms not covered by borrowck.go's
// storedLoans:
//   - `&*b` where `b` is a `RefCell` guard (`Ref` / `RefMut`)
//   - free function calls returning borrows of their arguments (`borrow(&*x)`,
//     `repeater3(tmp1)`, `scoped(|| { ... })`)
//   - `CastExpr`, `AwaitExpr`, `BlockExpr` tail
//   - `ClosureExpr` capturing locals or locals holding borrows
//   - `MethodCallExpr` `.into()` on a borrowing call (`Foo::new(&bar).into()`)
func (ck *checker) storedLoansExtra(e syntax.Expr, out []storedLoan, depth int) []storedLoan {
	if depth > 8 || e == nil {
		return out
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.RefExpr:
		if !x.Raw {
			if u, ok := unparenExpr(x.X).(*syntax.UnaryExpr); ok && u.Op == "*" {
				if i := ck.varIdx(unparenExpr(u.X)); i >= 0 {
					t := ck.vars[i].ty
					if ck.vars[i].isRefGuard || ck.isRefGuardTy(t) ||
						(t.known() && (t.Def == stringDef || t.Def == vecDef)) {
						out = append(out, storedLoan{i, x.ExprPos()})
					}
				}
			}
		}
	case *syntax.CastExpr:
		if _, isPtr := unparenType(x.Type).(*syntax.PtrType); !isPtr {
			out = ck.storedLoans(x.X, out, depth+1)
		}
	case *syntax.AwaitExpr:
		out = ck.storedLoans(x.X, out, depth+1)
	case *syntax.BlockExpr:
		if len(x.Stmts) > 0 {
			if es, ok := x.Stmts[len(x.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
				out = ck.storedLoans(es.Expr, out, depth+1)
				// If the block declares `let u = init;` and ends in a `move`
				// closure mentioning `u`, propagate `storedLoans(init)`.
				if cl, ok := unparenExpr(es.Expr).(*syntax.ClosureExpr); ok && cl.Move && cl.Body != nil {
					for _, st := range x.Stmts[:len(x.Stmts)-1] {
						if ls, ok := st.(*syntax.LetStmt); ok && ls.Init != nil {
							if ip, ok := ls.Pat.(*syntax.IdentPat); ok && exprReadsVar(cl.Body, ip.Name) {
								out = ck.storedLoans(ls.Init, out, depth+1)
							}
						}
					}
				}
			}
		}
	case *syntax.CallExpr:
		// Free function or inherent associated function returning a value
		// borrowing its arguments (e.g. `borrow(&*x)`, `repeater3(tmp1)`,
		// `Foo::new(&bar)`, `scoped(|| { ... })`, `promoted_fn_item_ref(a, b)`).
		if fd := ck.calledFnOrAssoc(x); fd != nil && fd.Item != nil {
			for _, i := range ck.valueSourcesAll(fd) {
				if i < len(x.Args) {
					out = ck.storedLoans(x.Args[i], out, depth+1)
				}
			}
		} else if pe, ok := x.Fn.(*syntax.PathExpr); ok {
			// Local variable holding a fn item (`let f = &shorten_lifetime; f(a, b)`).
			if vi := ck.varIdx(pe); vi >= 0 && ck.vars[vi].callPath != nil {
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(ck.vars[vi].callPath, nsValue, ck.mod, nil) })
				if fd, ok := ent.(*FnDef); ok && fd.Item != nil {
					for _, i := range ck.valueSourcesAll(fd) {
						if i < len(x.Args) {
							out = ck.storedLoans(x.Args[i], out, depth+1)
						}
					}
				}
			}
		}
	case *syntax.MethodCallExpr:
		if x.Method == "into" && len(x.Args) == 0 {
			out = ck.storedLoans(x.Recv, out, depth+1)
		}
	case *syntax.ClosureExpr:
		out = ck.closureStoredLoans(x, out)
	}
	return out
}

func (ck *checker) isRefGuardTy(t *Ty) bool {
	if !t.known() || t.Def.Kind != TDNative {
		return false
	}
	switch t.Def.Name {
	case "Ref", "RefMut", "MutexGuard", "RwLockReadGuard", "RwLockWriteGuard":
		return true
	}
	return false
}

// calledFnOrAssoc resolves either a free function (`foo(...)`) or an inherent
// associated function without `self` (`Foo::new(...)`) to its *FnDef.
func (ck *checker) calledFnOrAssoc(e *syntax.CallExpr) *FnDef {
	if fd := ck.calledFn(e); fd != nil {
		return fd
	}
	pe, ok := e.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) < 2 {
		return nil
	}
	typePath := &syntax.Path{Pos: pe.Path.Pos, Global: pe.Path.Global, Segments: pe.Path.Segments[:len(pe.Path.Segments)-1]}
	var tent any
	ck.quiet(func() { tent = ck.in.resolvePathIn(typePath, nsType, ck.mod, nil) })
	td, ok := tent.(*TypeDef)
	if !ok || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
		return nil
	}
	mname := pe.Path.Segments[len(pe.Path.Segments)-1].Name
	var fd *FnDef
	for _, im := range td.Impls {
		if f, ok := im.Fns[mname]; ok {
			if fd != nil {
				return nil
			}
			fd = f
		}
	}
	if fd == nil || fd.Item == nil || fd.Item.Sig.SelfParam != nil {
		return nil
	}
	return fd
}

// closureStoredLoans returns the loans held by a closure expression:
//   - For a `move` closure: loans held by captured variables (e.g. `c_ref = &c`
//     or `u = NoisyDrop(&v)`).
//   - For a non-`move` closure: captured locals themselves (borrowed by the
//     closure environment) plus any loans they hold.
func (ck *checker) closureStoredLoans(cl *syntax.ClosureExpr, out []storedLoan) []storedLoan {
	if cl == nil || cl.Body == nil {
		return out
	}
	bound := map[string]bool{}
	for _, p := range cl.Params {
		patBoundNames(p.Pat, bound)
	}
	seen := map[int]bool{}
	visitSyntax(cl.Body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.LetStmt:
			patBoundNames(x.Pat, bound)
			return true
		case *syntax.PathExpr:
			if x.Path == nil || x.Path.QSelf != nil || x.Path.Global || len(x.Path.Segments) != 1 {
				return true
			}
			name := x.Path.Segments[0].Name
			if bound[name] {
				return true
			}
			i := ck.varIdx(x)
			if i < 0 || seen[i] {
				return true
			}
			seen[i] = true
			if !cl.Move && !ck.vars[i].param {
				out = append(out, storedLoan{i, x.Pos})
			}
			for _, list := range [][]borrowRec{ck.flow.borrows, ck.flow.heldLoans} {
				for _, b := range list {
					if b.ref == i && b.call == 0 && b.pos.Line > 0 {
						out = append(out, storedLoan{b.target, b.pos})
					}
				}
			}
		}
		return true
	})
	return out
}

// blockTailEscapeExtra extends blockTailEscape with:
//   - general storedLoans (calls, structs, casts, awaits, closures, locals holding borrows)
//   - `match` tail escaping a block-local (`match arg.to_str() { Some(s) => s, None => return }`)
//   - block tail borrowing a local temporary tuple/array/struct (`{ let v = 22; &(v,) }` -> E0716)
//   - edition 2024 block tail borrowing a temporary (`{ String::new().as_str() }.len()` -> E0716)
func (ck *checker) blockTailEscapeExtra(e syntax.Expr, mark int) {
	x := unparenExpr(e)
	// A bare non-move closure as a block tail emits E0373, not E0597.
	if cl, ok := x.(*syntax.ClosureExpr); ok && !cl.Move {
		ck.checkBlockTailClosureE0373(cl, mark)
		return
	}
	// Skip calls with `for<...>` in generic args (e.g. E0582 unconstrained late-bound).
	if ce, ok := x.(*syntax.CallExpr); ok && exprHasForBinder(ce.Fn) {
		return
	}
	// Edition 2024: a block tail borrowing a temporary drops that temporary at
	// the end of the block, before the enclosing expression uses the result.
	if ck.in.g.edition >= syntax.Edition2024 {
		if temps := ck.heldTemps(x, 0); len(temps) > 0 {
			for _, t := range temps {
				ck.errorf(startPos(t), "E0716", "temporary value dropped while borrowed")
			}
			return
		}
	}
	// Inside a const/static item, `&x` where `x` is a local `>= mark` (even if
	// `x` has type `&T`, producing `&&T`) borrows the stack slot of `x`.
	if ck.constCtx != "" {
		if re, ok := x.(*syntax.RefExpr); ok && !re.Raw {
			if i := ck.varIdx(unparenExpr(re.X)); i >= mark && !ck.vars[i].shortLived {
				ck.vars[i].shortLived = true
				ck.errorf(re.Pos, "E0597", "`%s` does not live long enough", ck.vars[i].name)
				return
			}
		}
	}
	// Block tail returning a local bound to `pin!(...)`:
	if i := ck.varIdx(x); i >= mark && ck.vars[i].pinTempAt.Line > 0 {
		ck.errorf(ck.vars[i].pinTempAt, "E0716", "temporary value dropped while borrowed")
		return
	}
	// Unwrap single-tail BlockExpr for match-arm body checks (e.g.
	// `Some(arg) => { match arg.to_str() { Some(s) => s, None => return } }`).
	mx := x
	if b, ok := mx.(*syntax.BlockExpr); ok && len(b.Stmts) == 1 {
		if es, ok := b.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
			mx = unparenExpr(es.Expr)
		}
	}
	// Block tail that is a `match` whose scrutinee borrows a local >= mark and
	// whose arm returns a binding from that scrutinee.
	if me, ok := mx.(*syntax.MatchExpr); ok {
		if mc, ok := unparenExpr(me.X).(*syntax.MethodCallExpr); ok && (ck.borrowsRecv(mc) || mc.Method == "to_str" && len(mc.Args) == 0) {
			if i := ck.varIdx(unparenExpr(mc.Recv)); i >= mark {
				if t := ck.vars[i].ty; !t.known() || (t.Def != refDef && t.Def != ptrDef) {
					for _, arm := range me.Arms {
						if armReturnsPatternBind(arm) {
							ck.deferErr(CheckError{Pos: startPos(mc.Recv), Code: "E0597", Msg: "`" + ck.vars[i].name + "` does not live long enough"})
							return
						}
					}
				}
			}
		}
	}
	// General storedLoans escaping the block (calls, `Mutex::new(&x)`,
	// `Box::new(tmp1) as Box<dyn Foo + '_>`, `Foo::new(&bar).await`, etc.).
	// Skip bare RefExpr / MethodCallExpr / Tuple / Array / Range already checked
	// by blockTailEscape unless they contain deeper storedLoans.
	reported := map[int]bool{}
	for _, s := range ck.storedLoans(x, nil, 0) {
		if s.target < mark || s.target >= len(ck.vars) || reported[s.target] {
			continue
		}
		if ck.vars[s.target].shortLived {
			continue
		}
		// Avoid duplicating reports already made by blockTailEscape on bare
		// `&v` or `v.as_str()`.
		if _, isRef := x.(*syntax.RefExpr); isRef {
			continue
		}
		if mc, isMc := x.(*syntax.MethodCallExpr); isMc && ck.borrowsRecv(mc) && ck.varIdx(unparenExpr(mc.Recv)) == s.target {
			continue
		}
		reported[s.target] = true
		ck.vars[s.target].shortLived = true
		ck.deferErr(CheckError{Pos: s.pos, Code: "E0597", Msg: "`" + ck.vars[s.target].name + "` does not live long enough"})
	}
}

func armReturnsPatternBind(arm syntax.MatchArm) bool {
	if arm.Body == nil {
		return false
	}
	pe, ok := unparenExpr(arm.Body).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 || pe.Path.QSelf != nil || pe.Path.Global {
		return false
	}
	bound := map[string]bool{}
	patBoundNames(arm.Pat, bound)
	return bound[pe.Path.Segments[0].Name]
}

// tailTempsExtra extends tailTemps (pre-edition-2024) for:
//   - `rows.map(|row| row).next()`: consuming a Drop local `rows` (`>= mark`)
//     that borrows another local `stmt` (`>= mark`) into an iterator adapter
//     temporary whose destructor runs after `stmt` drops.
//   - `write!(Out, "{}", mutex.lock())` / `writeln!` macro in tail position
//     whose arguments create a Drop temporary borrowing a local `>= mark`.
func (ck *checker) tailTempsExtra(e syntax.Expr, mark int) {
	if ck.in.g.edition >= syntax.Edition2024 || ck.flow.moved == nil {
		return
	}
	// Case 1: iterator adapter chain (`rows.map(...).next()`).
	if mc, ok := unparenExpr(e).(*syntax.MethodCallExpr); ok {
		cur := mc
		depth := 0
		for {
			r, ok := unparenExpr(cur.Recv).(*syntax.MethodCallExpr)
			if !ok {
				break
			}
			cur = r
			depth++
		}
		if depth >= 1 {
			if i := ck.varIdx(unparenExpr(cur.Recv)); i >= mark && ck.dropSees(i) {
				// `rows` was moved into a temporary adapter (`rows.map(...)`)
				// that drops AFTER the block's locals: any local >= mark that
				// `rows` borrows is dropped while still borrowed by the temp!
				for _, list := range [][]borrowRec{ck.flow.borrows, ck.flow.heldLoans} {
					for _, b := range list {
						if b.ref == i && b.call == 0 && b.target >= mark && b.pos.Line > 0 && !ck.vars[b.target].shortLived {
							ck.vars[b.target].shortLived = true
							ck.errorf(b.pos, "E0597", "`%s` does not live long enough", ck.vars[b.target].name)
						}
					}
				}
			}
		}
	}
	// Case 2: `write!(out, "...", mutex.lock())` / `writeln!` in tail position
	// (either unexpanded MacroExpr or expanded `out.write_fmt(FormatArgsExpr)`).
	if mac, ok := unparenExpr(e).(*syntax.MacroExpr); ok && mac.Mac.Path != nil && len(mac.Mac.Path.Segments) == 1 {
		name := mac.Mac.Path.Segments[0].Name
		if name == "write" || name == "writeln" {
			ck.checkMacroTailDropTemps(mac.Mac, mark)
		}
	}
	if mc, ok := unparenExpr(e).(*syntax.MethodCallExpr); ok && mc.Method == "write_fmt" && len(mc.Args) == 1 {
		if fa, ok := mc.Args[0].(*syntax.FormatArgsExpr); ok {
			for _, a := range fa.Args {
				ck.checkTailArgDropTemp(a, mark)
			}
		}
	}
}

func (ck *checker) checkMacroTailDropTemps(mac *syntax.MacroCall, mark int) {
	ck.guard(func() {
		chunks := ck.in.splitExprArgs(mac.Tokens)
		for _, ch := range chunks {
			if len(ch) == 0 {
				continue
			}
			arg := ck.in.parseExprToks(ch, mac.Pos)
			ck.checkTailArgDropTemp(arg, mark)
		}
	})
}

func (ck *checker) checkTailArgDropTemp(arg syntax.Expr, mark int) {
	if arg == nil {
		return
	}
	visitSyntax(arg, func(n any) bool {
		mc, ok := n.(*syntax.MethodCallExpr)
		if !ok {
			return true
		}
		i := ck.varIdx(unparenExpr(mc.Recv))
		if i < mark {
			return true
		}
		sig := ck.userMethodSig(mc)
		if sig == nil || sig.SelfParam == nil || !sig.SelfParam.Ref || sig.Ret == nil {
			return true
		}
		rt := ck.resolve(sig.Ret)
		if rt.known() && ck.typeDropSees(rt, 0) && !ck.vars[i].shortLived {
			ck.vars[i].shortLived = true
			ck.errorf(startPos(mc.Recv), "E0597", "`%s` does not live long enough", ck.vars[i].name)
		}
		return true
	})
}

// --- 5. Extra temporary rules (E0716) ---

// heldTempsExtra extends temps.go's heldTemps for:
//   - `std::convert::identity(x)` / `core::convert::identity(x)`
//   - `pin!(x)` macro inside a non-extending call (`identity(pin!(...))`)
//   - calls through a local variable bound to a constructor (`let some = Some; some(&temp())`)
//   - `vec![&unpromotable_temp]`
//   - field access on `RefCell::borrow()` whose field is `&mut T` (`x.borrow().0`)
func (ck *checker) heldTempsExtra(e syntax.Expr, depth int) []syntax.Expr {
	if depth > 8 || e == nil {
		return nil
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.CallExpr:
		pe, ok := x.Fn.(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
			return nil
		}
		// `std::convert::identity(arg)` / `core::convert::identity(arg)` / `identity(arg)`
		if len(x.Args) == 1 && pe.Path.Segments[len(pe.Path.Segments)-1].Name == "identity" {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
			isId := false
			switch d := ent.(type) {
			case *nativeFnEntity:
				isId = d.Name == "identity" || strings.HasSuffix(d.Name, "::identity")
			case *FnDef:
				isId = d.Name == "identity" && d.Mod != nil && d.Mod.Crate == ck.in.g.std
			}
			if isId {
				if pt := pinMacroTemp(x.Args[0]); pt != nil {
					return []syntax.Expr{pt}
				}
				return ck.tempsOf(x.Args[0], depth+1)
			}
		}
		// Local variable bound to a tuple constructor (`let some = Some; some(&temp())`).
		if vi := ck.varIdx(pe); vi >= 0 && ck.vars[vi].callPath != nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(ck.vars[vi].callPath, nsValue, ck.mod, nil) })
			switch ent.(type) {
			case *VariantDef, *TypeDef:
				var out []syntax.Expr
				for _, a := range x.Args {
					out = append(out, ck.tempsOf(a, depth+1)...)
				}
				return out
			}
		}
	case *syntax.BuiltinExpr:
		// `vec![&id(3)]` does NOT extend temporaries inside its element list.
		if x.Name == "vec" && len(x.Args) == 1 {
			if arr, ok := unparenExpr(x.Args[0]).(*syntax.ArrayExpr); ok {
				var out []syntax.Expr
				for _, el := range arr.Elems {
					out = append(out, ck.tempsOf(el, depth+1)...)
				}
				return out
			}
		}
	case *syntax.MacroExpr:
		if x.Mac.Path != nil && len(x.Mac.Path.Segments) > 0 && x.Mac.Path.Segments[len(x.Mac.Path.Segments)-1].Name == "vec" {
			var out []syntax.Expr
			// Parse elements safely without mutating crate syntax error state;
			// skip repeat form `vec![elem; len]` after the `;`.
			toks := x.Mac.Tokens
			depthBrace := 0
			for idx, tok := range toks {
				switch tok.Text {
				case "(", "[", "{":
					depthBrace++
				case ")", "]", "}":
					depthBrace--
				case ";":
					if depthBrace == 0 {
						toks = toks[:idx]
						goto splitVec
					}
				}
			}
		splitVec:
			for _, ch := range ck.in.splitExprArgs(toks) {
				if len(ch) == 0 {
					continue
				}
				if el, err := syntax.NewParser("", ch).ParseExprAll(); err == nil && el != nil {
					out = append(out, ck.tempsOf(el, depth+1)...)
				}
			}
			return out
		}
	case *syntax.FieldExpr:
		// `let val: &_ = x.borrow().0;` where `.0` is a non-Copy `&mut T`
		// reborrowed from the temporary `Ref` guard.
		if mc, ok := unparenExpr(x.X).(*syntax.MethodCallExpr); ok &&
			(mc.Method == "borrow" || mc.Method == "borrow_mut") && len(mc.Args) == 0 {
			ft := ck.exprTys[x]
			if !ft.known() {
				ft = ck.refCellFieldTy(mc.Recv, x.Name)
			}
			if ft.known() && ft.Def == refDef && ft.Mut {
				return []syntax.Expr{mc}
			}
		}
	}
	return nil
}

// pinMacroTemp returns the expression inside `pin!(expr)` when e is a `pin!`
// macro call, or nil.
func pinMacroTemp(e syntax.Expr) syntax.Expr {
	mac, ok := unparenExpr(e).(*syntax.MacroExpr)
	if !ok || mac.Mac.Path == nil || len(mac.Mac.Path.Segments) == 0 {
		return nil
	}
	if mac.Mac.Path.Segments[len(mac.Mac.Path.Segments)-1].Name != "pin" {
		return nil
	}
	return mac
}

// --- 6. Returning locals from `-> impl Trait`, HRTB closures, Box<dyn Trait> args, implied 'static ---

// checkImplTraitReturnEscape reports E0597 when a function returning `-> impl
// Trait` (without a named lifetime) returns a value borrowing one of its own
// locals (e.g. `S(&x)` or a non-move closure local `c` capturing `p`).
func (ck *checker) checkImplTraitReturnEscape(e syntax.Expr) {
	if e == nil || ck.flow.moved == nil || len(ck.closureMarks) > 0 {
		return
	}
	it, ok := unparenType(ck.retSyntax).(*syntax.ImplTraitType)
	if !ok || implTraitHasNamedLifetime(it) {
		return
	}
	// Check non-move closure local (`let mut c = || { p.x += 5; }; c`).
	if cl, limit := ck.closureOf(unparenExpr(e)); cl != nil && !cl.Move {
		_, viaVar := unparenExpr(e).(*syntax.PathExpr)
		ck.checkStaticClosureCaptures(cl, limit, viaVar)
		return
	}
	// Check values borrowing locals (`S(&x)`).
	for _, s := range ck.storedLoans(e, nil, 0) {
		if s.target >= 0 && s.target < len(ck.vars) && !ck.vars[s.target].param && !ck.vars[s.target].shortLived {
			ck.vars[s.target].shortLived = true
			ck.errorf(s.pos, "E0597", "`%s` does not live long enough", ck.vars[s.target].name)
		}
	}
}

// checkCallExtra runs extra E0597/E0716 checks at function call sites:
//   - parameter expecting `Box<dyn Trait>` (default `'static`)
//   - parameter expecting higher-ranked `Fn`/`FnMut`/`FnOnce(&T) -> &U`
//   - parameter whose type parameter has implied `'static` bound (via return
//     type `S<&'a T>` where `struct S<T: 'static>`, or `where for<'a> G: Tr<'a>`)
//   - parameter with `'static` bound passed a local holding a borrow (`let y = &x; foo(move || *y)`)
func (ck *checker) checkCallExtra(fd *FnDef, e *syntax.CallExpr) {
	if fd == nil || fd.Item == nil || ck.flow.moved == nil {
		return
	}
	sig := &fd.Item.Sig
	impStaticLts, impStaticParams := ck.impliedStaticSig(sig)

	for i, p := range sig.Params {
		if i >= len(e.Args) {
			break
		}
		arg := e.Args[i]

		// 1. Parameter expecting `Box<dyn Trait>` (default `'static`).
		if isStaticDynBox(p.Type) {
			ck.checkOuterLifetimeValue(arg, true)
		}

		// 2. Parameter expecting `'static` (direct `&'static` or `T: 'static`):
		// check locals holding borrows and `move` closures capturing borrows
		// (direct `&x` / `&temp` are already handled by staticArgTemps).
		if staticParamType(&sig.Generics, p.Type) {
			ax := unparenExpr(arg)
			if !ck.checkVarBorrowForOuter(ax) {
				if cl, limit := ck.closureOf(ax); cl != nil {
					_, viaVar := ax.(*syntax.PathExpr)
					ck.checkStaticClosureCaptures(cl, limit, viaVar)
				}
			}
		}

		// 3. Implied `'static` on a parameter via return-type WF or HRTB bound.
		if kind := ck.paramImpliedStaticKind(p.Type, impStaticLts, impStaticParams); kind == 1 {
			ck.checkOuterLifetimeValue(arg, false)
		} else if kind == 2 {
			// `_: &'_ T` where `T: 'static`: the referent inside `&inner` must be `'static`.
			if re, ok := unparenExpr(arg).(*syntax.RefExpr); ok && !re.Raw {
				ck.checkOuterLifetimeValue(re.X, false)
			}
		}

		// 4. Higher-ranked `Fn`/`FnMut`/`FnOnce(&T) -> &U` parameter passed a
		// closure returning a borrow of a local of the enclosing function.
		if ck.paramIsHrtbRefReturnFn(&sig.Generics, p.Type) {
			ck.checkHrtbClosureArg(arg)
		}
	}
}

// paramIsHrtbRefReturnFn reports whether parameter type t expects a closure
// with a higher-ranked reference lifetime tied from input to output:
//   - `impl Fn(&u32) -> &u32` or `&impl Fn(&u32) -> &u32`
//   - `F` where `F: for<'z> FnOnce(&'z isize) -> &'z isize`
func (ck *checker) paramIsHrtbRefReturnFn(g *syntax.Generics, t syntax.Type) bool {
	t = unparenType(t)
	if rt, ok := t.(*syntax.RefType); ok {
		t = unparenType(rt.Elem)
	}
	checkBounds := func(bounds []syntax.Bound) bool {
		for _, b := range bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if (last.Name != "Fn" && last.Name != "FnMut" && last.Name != "FnOnce") || last.Args == nil || !last.Args.Paren {
				continue
			}
			ret, ok := unparenType(last.Args.Output).(*syntax.RefType)
			if !ok {
				continue
			}
			// Elided return lifetime (with at least one elided input ref), OR
			// return lifetime bound in `for<'z>`!
			if ret.Lifetime == "" || ret.Lifetime == "'_" {
				for _, a := range last.Args.Inputs {
					if ar, ok := unparenType(a).(*syntax.RefType); ok && (ar.Lifetime == "" || ar.Lifetime == "'_") {
						return true
					}
				}
			} else if slices.Contains(b.ForLifetimes, ret.Lifetime) {
				return true
			}
		}
		return false
	}
	switch x := t.(type) {
	case *syntax.ImplTraitType:
		return checkBounds(x.Bounds)
	case *syntax.PathType:
		if x.Path != nil && x.Path.QSelf == nil && len(x.Path.Segments) == 1 && x.Path.Segments[0].Args == nil {
			name := x.Path.Segments[0].Name
			if isTypeParam(g, name) {
				return checkBounds(paramBounds(g, name))
			}
		}
	}
	return false
}

// checkHrtbClosureArg reports E0597 when a closure passed to a higher-ranked
// `Fn(&T) -> &U` parameter returns a borrow of a local of the enclosing
// function (not a closure parameter).
func (ck *checker) checkHrtbClosureArg(arg syntax.Expr) {
	x := unparenExpr(arg)
	if re, ok := x.(*syntax.RefExpr); ok && !re.Raw {
		x = unparenExpr(re.X)
	}
	cl, ok := x.(*syntax.ClosureExpr)
	if !ok || cl.Body == nil {
		return
	}
	params := map[string]bool{}
	for _, p := range cl.Params {
		patBoundNames(p.Pat, params)
	}
	var checkRet func(e syntax.Expr)
	checkRet = func(e syntax.Expr) {
		if e == nil {
			return
		}
		switch y := unparenExpr(e).(type) {
		case *syntax.RefExpr:
			if y.Raw {
				return
			}
			if i := ck.rootVar(y.X); i >= 0 && !params[ck.vars[i].name] && !ck.vars[i].param {
				ck.errorf(startPos(y.X), "E0597", "`%s` does not live long enough", ck.vars[i].name)
			}
		case *syntax.IfExpr:
			checkRet(y.Then)
			checkRet(y.Else)
		case *syntax.BlockExpr:
			if len(y.Stmts) > 0 {
				if es, ok := y.Stmts[len(y.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
					checkRet(es.Expr)
				}
			}
		case *syntax.MatchExpr:
			for _, arm := range y.Arms {
				checkRet(arm.Body)
			}
		}
	}
	checkRet(cl.Body)
}

// impliedStaticSig computes lifetimes and type parameters of sig that are
// forced to `'static` by:
//   - return type mentioning `S<&'a T>` where `struct S<U: 'static>`
//   - where clause `for<'a> G: Tr<'a>` where `Tr` has a blanket impl requiring `T: 'a`
//   - where clause `for<'a> &'a T: Tr` (universally quantified `&'a T` requires `T: 'static`)
func (ck *checker) impliedStaticSig(sig *syntax.FnSig) (map[string]bool, map[string]bool) {
	var lts, tys map[string]bool
	addLt := func(l string) {
		if l != "" && l != "'_" && l != "'static" {
			if lts == nil {
				lts = map[string]bool{}
			}
			lts[l] = true
		}
	}
	addTy := func(n string) {
		if tys == nil {
			tys = map[string]bool{}
		}
		tys[n] = true
	}

	// 1. Return type well-formedness: `S<&'a T>` where `S<U: 'static>`.
	if sig.Ret != nil {
		visitSyntax(sig.Ret, func(n any) bool {
			pt, ok := n.(*syntax.PathType)
			if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
				return true
			}
			last := pt.Path.Segments[len(pt.Path.Segments)-1]
			if last.Args == nil || last.Args.Paren {
				return true
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
			td, ok := ent.(*TypeDef)
			if !ok || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
				return true
			}
			var g *syntax.Generics
			if si, ok := td.Item.(*syntax.StructItem); ok {
				g = &si.Generics
			} else if ei, ok := td.Item.(*syntax.EnumItem); ok {
				g = &ei.Generics
			}
			if g == nil {
				return true
			}
			tpNames := typeParamNames(g)
			k := 0
			for _, a := range last.Args.Args {
				if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
					continue
				}
				if k >= len(tpNames) {
					break
				}
				// Does tpNames[k] have a `'static` bound?
				hasStatic := false
				for _, b := range paramBounds(g, tpNames[k]) {
					if b.Trait == nil && b.Lifetime == "'static" {
						hasStatic = true
					}
				}
				if hasStatic {
					for _, l := range namedLifetimes(a.Type, nil) {
						addLt(l)
					}
				}
				k++
			}
			return true
		})
	}

	// 2. HRTB where predicates: `for<'a> &'a T: Tr` or `for<'a> G: Outlives<'a>`
	for _, wp := range sig.Generics.Where {
		if wp.Type == nil {
			continue
		}
		// `for<'a> &'a T: Trait` -> `T: 'static`
		if rt, ok := unparenType(wp.Type).(*syntax.RefType); ok && slices.Contains(wp.ForLifetimes, rt.Lifetime) {
			if pt, ok := unparenType(rt.Elem).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil {
				if isTypeParam(&sig.Generics, pt.Path.Segments[0].Name) {
					addTy(pt.Path.Segments[0].Name)
				}
			}
		}
		// `for<'a> G: Trait<'a>` where blanket impl has `T: 'this`
		if pt, ok := unparenType(wp.Type).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil {
			tp := pt.Path.Segments[0].Name
			if isTypeParam(&sig.Generics, tp) {
				for _, b := range wp.Bounds {
					if b.Trait == nil || len(b.Trait.Segments) == 0 {
						continue
					}
					last := b.Trait.Segments[len(b.Trait.Segments)-1]
					if last.Args == nil || last.Args.Paren {
						continue
					}
					for _, a := range last.Args.Args {
						if a.Lifetime != "" && (slices.Contains(wp.ForLifetimes, a.Lifetime) || slices.Contains(b.ForLifetimes, a.Lifetime)) {
							if ck.traitRequiresSelfOutlivesLt(b.Trait) {
								addTy(tp)
							}
						}
					}
				}
			}
		}
	}

	return lts, tys
}

// traitRequiresSelfOutlivesLt reports whether the user trait named by tp has
// only blanket impl(s) of the form `impl<'lt, T: 'lt> Tr<'lt> for T`.
func (ck *checker) traitRequiresSelfOutlivesLt(tp *syntax.Path) bool {
	var tr *TraitDef
	ck.quiet(func() { tr, _ = ck.in.resolvePathIn(tp, nsType, ck.mod, nil).(*TraitDef) })
	if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
		return false
	}
	found := false
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait != tr || im.Item == nil {
			continue
		}
		found = true
		g := &im.Item.Generics
		selfPt, ok := unparenType(im.Item.SelfTy).(*syntax.PathType)
		if !ok || selfPt.Path == nil || len(selfPt.Path.Segments) != 1 {
			return false
		}
		selfName := selfPt.Path.Segments[0].Name
		hasLtBound := false
		for _, b := range paramBounds(g, selfName) {
			if b.Trait == nil && b.Lifetime != "" && b.Lifetime != "'_" {
				hasLtBound = true
			}
		}
		if !hasLtBound {
			return false
		}
	}
	return found
}

// paramImpliedStaticKind returns:
//   - 1 when the argument value itself must be `'static` (`&'a U` with `'a: 'static`, or `T` with `T: 'static`)
//   - 2 when the parameter is `&'_ T` with `T: 'static` (so the referent inside `&inner` must be `'static`)
//   - 0 otherwise.
func (ck *checker) paramImpliedStaticKind(t syntax.Type, lts, tys map[string]bool) int {
	if len(lts) == 0 && len(tys) == 0 {
		return 0
	}
	t = unparenType(t)
	if rt, ok := t.(*syntax.RefType); ok {
		if lts[rt.Lifetime] {
			return 1
		}
		if pt, ok := unparenType(rt.Elem).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && tys[pt.Path.Segments[0].Name] {
			return 2
		}
	}
	if pt, ok := t.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil {
		if tys[pt.Path.Segments[0].Name] {
			return 1
		}
	}
	return 0
}

// checkMethodImpliedStatic checks method calls like `(&String::new()).assert_static()`
// where the trait impl has an implied `Self: 'static` bound (e.g.
// `impl<T> AnyStatic<&'static T> for T {}`).
func (ck *checker) checkMethodImpliedStatic(e *syntax.MethodCallExpr) {
	if ck.flow.moved == nil || !ck.in.g.userMethods[e.Method] {
		return
	}
	// Check if every user impl providing this method has an implied `T: 'static`
	// from `&'static T` in its trait arguments.
	var matched int
	var allStatic = true
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait == nil || im.Item == nil || im.Item.Trait == nil {
			continue
		}
		if im.Fns[e.Method] == nil && im.Trait.Fns[e.Method] == nil {
			continue
		}
		matched++
		if !implTraitArgsRequireStaticSelf(im.Item) {
			allStatic = false
			break
		}
	}
	if matched > 0 && allStatic {
		ck.checkOuterLifetimeValue(e.Recv, false)
	}
}

func implTraitArgsRequireStaticSelf(it *syntax.ImplItem) bool {
	selfPt, ok := unparenType(it.SelfTy).(*syntax.PathType)
	if !ok || selfPt.Path == nil || len(selfPt.Path.Segments) != 1 || selfPt.Path.Segments[0].Args != nil {
		return false
	}
	selfName := selfPt.Path.Segments[0].Name
	if !isTypeParam(&it.Generics, selfName) {
		return false
	}
	found := false
	visitSyntax(it.Trait, func(n any) bool {
		if found {
			return false
		}
		if rt, ok := n.(*syntax.RefType); ok && rt.Lifetime == "'static" {
			if pt, ok := unparenType(rt.Elem).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == selfName {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// --- 7. Conditional `impl Copy for Foo<'static>` (E0597) ---

// typeHasStaticOnlyCopy reports whether td is a user struct/enum whose only
// Copy impl constrains a lifetime parameter to `'static` (`impl Copy for
// Foo<'static>`).
func (ck *checker) typeHasStaticOnlyCopy(td *TypeDef) bool {
	if td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
		return false
	}
	hasStatic := false
	for _, im := range td.Impls {
		if im.Item == nil || im.Item.Trait == nil || len(im.Item.Trait.Segments) == 0 {
			continue
		}
		if im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1].Name != "Copy" {
			continue
		}
		// Check if the impl Self type mentions `'static` in its lifetime args.
		pt, ok := unparenType(im.Item.SelfTy).(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return false
		}
		ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
		if ga == nil || ga.Paren {
			return false
		}
		staticHere := false
		for _, a := range ga.Args {
			if a.Lifetime == "'static" {
				staticHere = true
			}
		}
		if !staticHere {
			return false // non-static Copy impl exists
		}
		hasStatic = true
	}
	return hasStatic
}

// checkStaticCopyUse is called when a local `a` (or field `a.0`) is moved/used
// by value a second time: if its type only implements `Copy` for `'static`
// (`impl Copy for Foo<'static>`) and `a` holds a borrow of a local `s`, report
// E0597 at `&s`!
func (ck *checker) checkStaticCopyUse(e syntax.Expr) {
	if ck.flow.moved == nil {
		return
	}
	i, path := ck.placePath(e)
	if i < 0 {
		return
	}
	t := ck.exprTys[e]
	if !t.known() {
		t = ck.vars[i].ty
	}
	if !t.known() || !ck.typeHasStaticOnlyCopy(t.Def) {
		return
	}
	key := staticCopyKey{idx: i, path: pathKey(path)}
	if ck.flow.staticCopyUsed == nil {
		ck.flow.staticCopyUsed = map[staticCopyKey]bool{}
	}
	if !ck.flow.staticCopyUsed[key] {
		ck.flow.staticCopyUsed[key] = true
		return
	}
	// Used a second time by value, relying on `impl Copy for Foo<'static>`:
	// any local borrow stored in `i` must live for `'static` -> E0597!
	for _, list := range [][]borrowRec{ck.flow.borrows, ck.flow.heldLoans} {
		for _, b := range list {
			if b.ref == i && b.call == 0 && b.pos.Line > 0 && b.target >= 0 && b.target < len(ck.vars) {
				v := &ck.vars[b.target]
				if !v.param && !v.shortLived {
					v.shortLived = true
					ck.errorf(b.pos, "E0597", "`%s` does not live long enough", v.name)
				}
			}
		}
	}
}

type staticCopyKey struct {
	idx  int
	path string
}

type matchTempEscape struct {
	ref, src int
	tempAt   syntax.Pos
	dropSees bool
}

func pathKey(p []string) string {
	if len(p) == 0 {
		return ""
	}
	s := p[0]
	for _, x := range p[1:] {
		s += "." + x
	}
	return s
}

// --- 8. Helpers for static pointees, match temp bindings, and let-else tuple types ---

// syntaxTypeHasStaticInPointee reports whether syntax type t is `&mut U` where
// `U` mentions `'static` (e.g. `&mut Option<&'static mut isize>`).
func syntaxTypeHasStaticInPointee(t syntax.Type) bool {
	rt, ok := unparenType(t).(*syntax.RefType)
	if !ok || !rt.Mut {
		return false
	}
	return syntaxTypeMentionsStatic(rt.Elem)
}

func syntaxTypeMentionsStatic(t syntax.Type) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.RefType:
			if x.Lifetime == "'static" {
				found = true
				return false
			}
		case *syntax.GenericArgs:
			for _, a := range x.Args {
				if a.Lifetime == "'static" {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

// noteMatchTempRefBindings records `matchTempAt` on any `ref`/`ref mut` binding
// created when matching a temporary scrutinee (`match Some("Hello".to_string())
// { Some(ref m) => ... }`).
func (ck *checker) noteMatchTempRefBindings(scrut syntax.Expr, pat syntax.Pat, mark int) {
	if ck.flow.moved == nil || len(ck.vars) <= mark {
		return
	}
	tempPos := ck.tempScrutineePos(scrut)
	if tempPos.Line == 0 {
		return
	}
	visitSyntax(pat, func(n any) bool {
		ip, ok := n.(*syntax.IdentPat)
		if !ok || !ip.ByRef {
			return true
		}
		for i := mark; i < len(ck.vars); i++ {
			if ck.vars[i].name == ip.Name {
				ck.vars[i].matchTempAt = tempPos
			}
		}
		return true
	})
}

func (ck *checker) tempScrutineePos(e syntax.Expr) syntax.Pos {
	x := unparenExpr(e)
	if t := ck.tempOperand(x); t != nil {
		return startPos(t)
	}
	if c, ok := x.(*syntax.CallExpr); ok {
		for _, a := range c.Args {
			if p := ck.tempScrutineePos(a); p.Line > 0 {
				return startPos(x)
			}
		}
	}
	return syntax.Pos{}
}

// fillLetElseTupleTypes fills in missing variable types for `let (a, b) = (e1,
// e2) else { ... }` where `typeck.go` passed `bt = nil` to `patT` to avoid
// refutable-pattern mismatches, so dropck (`dropSees`) still knows `a`'s type.
func (ck *checker) fillLetElseTupleTypes(pat syntax.Pat, got *Ty, mark int) {
	tp, ok := pat.(*syntax.TuplePat)
	if !ok || !got.known() || got.Def != tupleDef || len(tp.Elems) != len(got.Args) {
		return
	}
	for k, el := range tp.Elems {
		ip, ok := el.(*syntax.IdentPat)
		if !ok || ip.ByRef || ip.Sub != nil {
			continue
		}
		for i := mark; i < len(ck.vars); i++ {
			if ck.vars[i].name == ip.Name && ck.vars[i].ty == nil {
				ck.vars[i].ty = got.Args[k]
			}
		}
	}
}

// noteLetBorrowExtra records `storedLoans` borrows for non-ref `let` initializers
// like `let a = Foo(&s);` or `let a = (Foo(&s),);` or `let rows = Rows(&stmt);`
// or `let b = Some(Cell::new(&a));` or `let f = &drop::<&'a i32>;` or
// `let p = pin!(...);` so later checks (`staticPatLoans`, `tailTempsExtra`,
// `checkStaticCopyUse`, `callPath`) can see them.
func (ck *checker) noteLetBorrowExtra(s *syntax.LetStmt, mark int) {
	if s.Init == nil || len(ck.vars) != mark+1 {
		return
	}
	ip, ok := s.Pat.(*syntax.IdentPat)
	if !ok || ip.ByRef || ip.Sub != nil {
		return
	}
	// Track `let f = &drop::<&'a i32>;` in callPath.
	if re, ok := unparenExpr(s.Init).(*syntax.RefExpr); ok && !re.Raw {
		if pe, ok := unparenExpr(re.X).(*syntax.PathExpr); ok {
			ck.vars[mark].callPath = pe.Path
		}
	}
	// Track `let p = pin!(...);`
	if pt := pinMacroTemp(s.Init); pt != nil {
		ck.vars[mark].pinTempAt = startPos(pt)
	}
	// Track `let b = m.borrow();` / `m.lock().unwrap()` or `let x = make_box();`
	// (where `make_box: FnMut() -> Box<...>`).
	if ck.isRefGuardInit(s.Init) {
		ck.vars[mark].isRefGuard = true
	}
	// Track whether the declared type contains a `'static` `Box<dyn ...>`.
	if syntaxTypeContainsStaticDynBox(s.Type) {
		ck.vars[mark].hasStaticDynBox = true
	}
	// Record storedLoans (e.g. `let rows = Rows(&stmt);`, `let a = (Foo(&s),);`,
	// `let b = Some(Cell::new(&a));`) in `ck.flow.heldLoans` (skip raw pointer
	// coercions like `let p: *mut i32 = &mut x;`).
	if s.Type != nil {
		if _, isPtr := unparenType(s.Type).(*syntax.PtrType); isPtr {
			return
		}
	}
	if ck.flow.moved == nil || len(ck.flow.frames) == 0 {
		return
	}
	saved := ck.vars
	ck.vars = ck.vars[:mark]
	stored := ck.storedLoans(s.Init, nil, 0)
	ck.vars = saved
	if len(stored) == 0 {
		return
	}
	frame := len(ck.flow.frames) - 1
	for _, st := range stored {
		dup := false
		for _, b := range ck.flow.borrows {
			if b.ref == mark && b.target == st.target {
				dup = true
				break
			}
		}
		for _, b := range ck.flow.heldLoans {
			if b.ref == mark && b.target == st.target {
				dup = true
				break
			}
		}
		if !dup {
			ck.flow.heldLoans = append(ck.flow.heldLoans, borrowRec{
				ref:    mark,
				target: st.target,
				frame:  frame,
				pos:    st.pos,
			})
		}
	}
}

// noteForStaticPointee marks `ref mut d` bindings in `for ref mut d in v` when
// `v` is a parameter whose written type mentions `'static` (e.g. `v:
// Vec<D<'static>>`).
func (ck *checker) noteForStaticPointee(iter syntax.Expr, pat syntax.Pat, mark int) {
	si := ck.varIdx(unparenExpr(iter))
	if si < 0 || !ck.vars[si].hasStaticArg {
		return
	}
	visitSyntax(pat, func(n any) bool {
		ip, ok := n.(*syntax.IdentPat)
		if !ok || !ip.ByRef || !ip.Mut {
			return true
		}
		for i := mark; i < len(ck.vars); i++ {
			if ck.vars[i].name == ip.Name {
				ck.vars[i].staticPointee = true
			}
		}
		return true
	})
}

// valueSourcesAll extends valueSources(&fd.Item.Sig) with:
//   - lifetime outlives bounds in `where` / param bounds (`'a: 'min` when ret mentions `'min`)
//   - type parameters bounded by a returned lifetime (`fn repeater3<'a, A: 'a>(v: A) -> Box<dyn Foo + 'a>`)
//   - `Self` return types in `impl<'a> Foo<'a>` (`-> Self`, `-> impl Into<Self>`)
func (ck *checker) valueSourcesAll(fd *FnDef) []int {
	if fd == nil || fd.Item == nil {
		return nil
	}
	sig := &fd.Item.Sig
	out := valueSources(sig)
	retLts := namedLifetimes(sig.Ret, nil)
	// If the return type mentions `Self` (including `-> impl Into<Self>`),
	// include the lifetimes of `impl<'a> Foo<'a>`.
	if fd.Impl != nil && fd.Impl.Item != nil && syntaxMentionsSelf(sig.Ret) {
		retLts = namedLifetimes(fd.Impl.Item.SelfTy, retLts)
	}
	if len(retLts) == 0 {
		return out
	}
	// Expand retLts backwards along `'a: 'min` outlives bounds in generics/where.
	changed := true
	for changed {
		changed = false
		for _, p := range sig.Generics.Params {
			if p.Kind == syntax.LifetimeParam && !slices.Contains(retLts, p.Name) {
				for _, b := range p.Bounds {
					if b.Trait == nil && slices.Contains(retLts, b.Lifetime) {
						retLts = append(retLts, p.Name)
						changed = true
					}
				}
			}
		}
		for _, wp := range sig.Generics.Where {
			if wp.Lifetime != "" && !slices.Contains(retLts, wp.Lifetime) {
				for _, b := range wp.Bounds {
					if b.Trait == nil && slices.Contains(retLts, b.Lifetime) {
						retLts = append(retLts, wp.Lifetime)
						changed = true
					}
				}
			}
		}
	}
	// Any parameter whose type mentions any lifetime in retLts, OR whose type
	// is a type parameter `T` bounded by `T: 'a` for `'a` in retLts, is a source.
	for i, p := range sig.Params {
		if slices.Contains(out, i) {
			continue
		}
		matched := false
		for _, l := range retLts {
			if lifetimeUses(p.Type, l) > 0 {
				matched = true
				break
			}
		}
		if !matched {
			if pt, ok := unparenType(p.Type).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil {
				tp := pt.Path.Segments[0].Name
				if isTypeParam(&sig.Generics, tp) {
					for _, b := range paramBounds(&sig.Generics, tp) {
						if b.Trait == nil && slices.Contains(retLts, b.Lifetime) {
							matched = true
							break
						}
					}
				}
			}
		}
		if matched {
			out = append(out, i)
		}
	}
	return out
}

func syntaxMentionsSelf(t syntax.Type) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil {
			for _, s := range pt.Path.Segments {
				if s.Name == "Self" {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func exprHasForBinder(e syntax.Expr) bool {
	if e == nil {
		return false
	}
	found := false
	visitSyntax(e, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.DynTraitType:
			for _, b := range x.Bounds {
				if len(b.ForLifetimes) > 0 {
					found = true
					return false
				}
			}
		case *syntax.FnPtrType:
			if len(x.ForLifetimes) > 0 {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// refCellFieldTy returns the type of field `field` inside `T` when `recv` has
// type `RefCell<T>` (e.g. `x.borrow().0` for `x: RefCell<(&mut i32, i32)>`).
func (ck *checker) refCellFieldTy(recv syntax.Expr, field string) *Ty {
	rt := ck.exprTys[recv]
	for rt.known() && (rt.Def == refDef || rt.Def == boxDef) {
		rt = rt.arg(0)
	}
	if !rt.known() || rt.Def.Kind != TDNative || rt.Def.Name != "RefCell" || len(rt.Args) == 0 {
		return nil
	}
	inner := rt.arg(0)
	if !inner.known() {
		return nil
	}
	if inner.Def == tupleDef {
		if idx, err := strconv.Atoi(field); err == nil && idx >= 0 && idx < len(inner.Args) {
			return inner.Args[idx]
		}
	}
	return nil
}

// isRefGuardInit reports whether init creates a local guard (`m.borrow()`,
// `m.lock().unwrap()`) or calls a `FnMut() -> Box<...>` parameter, whose
// dereference `*x` borrows `x` itself.
func (ck *checker) isRefGuardInit(init syntax.Expr) bool {
	x := unparenExpr(init)
	if mc, ok := x.(*syntax.MethodCallExpr); ok {
		if mc.Method == "borrow" || mc.Method == "borrow_mut" {
			rt := ck.exprTys[mc.Recv]
			for rt.known() && (rt.Def == refDef || rt.Def == boxDef) {
				rt = rt.arg(0)
			}
			if rt.known() && rt.Def.Kind == TDNative && rt.Def.Name == "RefCell" {
				return true
			}
		}
		if ck.syncGuardRoot(x) >= 0 {
			return true
		}
	}
	if ce, ok := x.(*syntax.CallExpr); ok && ck.curSig != nil {
		if pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok {
			if vi := ck.varIdx(pe); vi >= 0 && ck.vars[vi].param {
				boundsReturnBox := func(bounds []syntax.Bound) bool {
					for _, b := range bounds {
						if b.Trait != nil && len(b.Trait.Segments) > 0 {
							last := b.Trait.Segments[len(b.Trait.Segments)-1]
							if (last.Name == "Fn" || last.Name == "FnMut" || last.Name == "FnOnce") && last.Args != nil && last.Args.Paren && last.Args.Output != nil {
								if pt, ok := unparenType(last.Args.Output).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 && pt.Path.Segments[len(pt.Path.Segments)-1].Name == "Box" {
									return true
								}
							}
						}
					}
					return false
				}
				if ck.vars[vi].ty != nil && ck.vars[vi].ty.K == TyParam {
					if boundsReturnBox(paramBounds(&ck.curSig.Generics, ck.vars[vi].ty.Name)) {
						return true
					}
				}
				// Also check APIT `make_box: impl FnMut() -> Box<...>`
				name := ck.vars[vi].name
				for _, p := range ck.curSig.Params {
					if ip, ok := p.Pat.(*syntax.IdentPat); ok && ip.Name == name {
						if it, ok := unparenType(p.Type).(*syntax.ImplTraitType); ok && boundsReturnBox(it.Bounds) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

// exprIsMoveClosureCapturingDrop reports whether e is a `move` closure (or a
// block ending in one) that captures a local variable whose type implements
// Drop (`dropSees`).
func (ck *checker) exprIsMoveClosureCapturingDrop(e syntax.Expr) bool {
	x := unparenExpr(e)
	var blockDropNames map[string]bool
	if b, ok := x.(*syntax.BlockExpr); ok && len(b.Stmts) > 0 {
		blockDropNames = map[string]bool{}
		for _, st := range b.Stmts[:len(b.Stmts)-1] {
			if ls, ok := st.(*syntax.LetStmt); ok && ls.Init != nil {
				if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
					if t := ck.exprTys[ls.Init]; t.known() && ck.typeDropSees(t, 0) {
						blockDropNames[ip.Name] = true
					}
				}
			}
		}
		if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
			x = unparenExpr(es.Expr)
		} else {
			return false
		}
	}
	cl, ok := x.(*syntax.ClosureExpr)
	if !ok || !cl.Move || cl.Body == nil {
		return false
	}
	found := false
	visitSyntax(cl.Body, func(n any) bool {
		if found {
			return false
		}
		if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 {
			name := pe.Path.Segments[0].Name
			if blockDropNames[name] {
				found = true
				return false
			}
			if i := ck.varIdx(pe); i >= 0 && ck.dropSees(i) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// noteMatchArrayElemLoans records storedLoans from elements of an array/tuple
// match scrutinee (`match [&*line] { [word] => ... }`) onto the corresponding
// pattern bindings in `ck.flow.heldLoans`.
func (ck *checker) noteMatchArrayElemLoans(scrut syntax.Expr, pat syntax.Pat, mark int) {
	if ck.flow.moved == nil || len(ck.vars) <= mark {
		return
	}
	var elems []syntax.Expr
	var pats []syntax.Pat
	switch s := unparenExpr(scrut).(type) {
	case *syntax.ArrayExpr:
		if sp, ok := pat.(*syntax.SlicePat); ok && len(sp.Elems) == len(s.Elems) {
			elems, pats = s.Elems, sp.Elems
		}
	case *syntax.TupleExpr:
		if tp, ok := pat.(*syntax.TuplePat); ok && len(tp.Elems) == len(s.Elems) {
			elems, pats = s.Elems, tp.Elems
		}
	}
	if len(elems) == 0 {
		return
	}
	frame := len(ck.flow.frames) - 1
	for k := range elems {
		ip, ok := pats[k].(*syntax.IdentPat)
		if !ok || ip.Sub != nil {
			continue
		}
		loans := ck.storedLoans(elems[k], nil, 0)
		if len(loans) == 0 {
			continue
		}
		for i := mark; i < len(ck.vars); i++ {
			if ck.vars[i].name != ip.Name {
				continue
			}
			for _, st := range loans {
				ck.flow.heldLoans = append(ck.flow.heldLoans, borrowRec{
					ref:    i,
					target: st.target,
					frame:  frame,
					pos:    st.pos,
				})
			}
		}
	}
}

// blockTailBuildsLocalTemp reports whether e (the operand of `&e` as the tail
// of block b) is a tuple/array/struct literal mentioning a local declared
// inside b (e.g. `gimme({ let v = 22; &(v,) })`), which cannot be promoted.
func blockTailBuildsLocalTemp(b *syntax.BlockExpr, e syntax.Expr) bool {
	switch unparenExpr(e).(type) {
	case *syntax.TupleExpr, *syntax.ArrayExpr, *syntax.StructExpr:
	default:
		return false
	}
	locals := map[string]bool{}
	for _, st := range b.Stmts[:len(b.Stmts)-1] {
		if ls, ok := st.(*syntax.LetStmt); ok {
			patBoundNames(ls.Pat, locals)
		}
	}
	if len(locals) == 0 {
		return false
	}
	found := false
	visitSyntax(e, func(n any) bool {
		if found {
			return false
		}
		if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 {
			if locals[pe.Path.Segments[0].Name] {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// selfLoanIsSubplace reports whether e contains a borrow `&x.f` / `&x[i]` of a
// sub-place of local `target` (rather than bare `&x`), which rustc diagnoses
// with E0713 rather than E0597 in self-referential dropck.
func (ck *checker) selfLoanIsSubplace(e syntax.Expr, target int) bool {
	sub := false
	visitSyntax(e, func(n any) bool {
		if sub {
			return false
		}
		if re, ok := n.(*syntax.RefExpr); ok && !re.Raw {
			if ck.rootVar(re.X) == target {
				if _, bare := unparenExpr(re.X).(*syntax.PathExpr); !bare {
					sub = true
					return false
				}
			}
		}
		return true
	})
	return sub
}
