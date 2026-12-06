package interp

import "github.com/TechDufus/go-rust/syntax"

// Closures returning a borrow of a higher-ranked parameter (rustc's
// "lifetime may not live long enough: returning this value requires that
// '1 must outlive '2", no code). A closure parameter typed `&T` with an
// elided lifetime, written so in a `let` initializer, or given by the bound
// `F: Fn(&T) -> B` of the function the closure is passed to, gets a fresh
// lifetime of each call; the closure's result type is one type for every
// call, so it cannot borrow from that parameter. Judged only for results
// that are the parameter itself, a tuple holding it, or a reborrow of a
// place reached through it (`&x[1..]`).

// letClosureEscape checks `let g = |x: &T| x;` (no annotation on the let).
func (ck *checker) letClosureEscape(s *syntax.LetStmt) {
	if s.Type != nil || s.Init == nil {
		return
	}
	cl, ok := unparenExpr(s.Init).(*syntax.ClosureExpr)
	if !ok || cl.Binder {
		return
	}
	if cl.Ret != nil {
		if rt, ok := cl.Ret.(*syntax.RefType); !ok || rt.Lifetime != "" {
			return
		}
	}
	refs := map[string]bool{}
	for _, p := range cl.Params {
		if rt, ok := p.Type.(*syntax.RefType); ok && rt.Lifetime == "" {
			if ip, ok := p.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil {
				refs[ip.Name] = true
			}
		}
	}
	ck.closureParamEscape(cl, refs)
}

// argClosureEscape checks a closure literal passed for a parameter bounded
// by `Fn*(.., &T, ..) -> B` with B a type parameter of the callee.
func (ck *checker) argClosureEscape(cl *syntax.ClosureExpr, ga *syntax.GenericArgs, g *syntax.Generics) {
	if cl.Binder || cl.Ret != nil || ga == nil || !ga.Paren {
		return
	}
	pt, ok := ga.Output.(*syntax.PathType)
	if !ok || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil || !isTypeParam(g, pt.Path.Segments[0].Name) {
		return
	}
	refs := map[string]bool{}
	for i, p := range cl.Params {
		if i >= len(ga.Inputs) {
			break
		}
		rt, ok := ga.Inputs[i].(*syntax.RefType)
		if !ok || rt.Lifetime != "" {
			continue
		}
		if p.Type != nil {
			if prt, ok := p.Type.(*syntax.RefType); !ok || prt.Lifetime != "" {
				continue
			}
		}
		if ip, ok := p.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil {
			refs[ip.Name] = true
		}
	}
	ck.closureParamEscape(cl, refs)
}

// closureParamEscape reports the closure's result when it borrows from one of the
// reference parameters refs.
func (ck *checker) closureParamEscape(cl *syntax.ClosureExpr, refs map[string]bool) {
	if len(refs) == 0 {
		return
	}
	tail := cl.Body
	for {
		b, ok := unparenExpr(tail).(*syntax.BlockExpr)
		if !ok {
			break
		}
		if b.Label != "" || b.Async || b.Const || b.Try || len(b.Stmts) == 0 {
			return
		}
		for _, s := range b.Stmts[:len(b.Stmts)-1] {
			if _, ok := s.(*syntax.ExprStmt); !ok {
				return // a `let` or item may shadow the parameter
			}
		}
		es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
		if !ok || es.Semi {
			return
		}
		tail = es.Expr
	}
	if tail != nil && borrowsParam(tail, refs) {
		ck.errorf(startPos(tail), "", "lifetime may not live long enough")
	}
}

// borrowsParam reports whether e is one of the parameters refs, a tuple
// holding one, or a reborrow of a field or index place reached through one.
func borrowsParam(e syntax.Expr, refs map[string]bool) bool {
	switch x := unparenExpr(e).(type) {
	case *syntax.PathExpr:
		p := x.Path
		return p.QSelf == nil && !p.Global && len(p.Segments) == 1 && p.Segments[0].Args == nil && refs[p.Segments[0].Name]
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			if borrowsParam(el, refs) {
				return true
			}
		}
	case *syntax.RefExpr:
		if x.Raw {
			return false
		}
		base := unparenExpr(x.X)
		projected := false
		for {
			switch y := base.(type) {
			case *syntax.FieldExpr:
				base, projected = unparenExpr(y.X), true
				continue
			case *syntax.IndexExpr:
				base, projected = unparenExpr(y.X), true
				continue
			}
			break
		}
		return projected && borrowsParam(base, refs)
	}
	return false
}

// inferredRefParam reports whether closure cl, bound by an unannotated `let`,
// leaves a parameter's type to inference where the bound ga (`Fn(&u32)`)
// takes a reference with an elided lifetime: the closure's inferred
// signature uses one lifetime, not every one (rustc: "implementation of `Fn`
// is not general enough", at the call).
func inferredRefParam(cl *syntax.ClosureExpr, ga *syntax.GenericArgs) bool {
	if cl.Binder || ga == nil || !ga.Paren || len(ga.Inputs) != len(cl.Params) {
		return false
	}
	for i, p := range cl.Params {
		rt, ok := ga.Inputs[i].(*syntax.RefType)
		if !ok || rt.Lifetime != "" {
			continue
		}
		if _, infer := p.Type.(*syntax.InferType); p.Type == nil || infer {
			return true
		}
	}
	return false
}
