package interp

import "github.com/TechDufus/go-rust/syntax"

// convResultWant computes the expected type of the receiver in
// `recv.parse().unwrap()`-style chains: parse and try_into produce a
// Result whose payload type is only known from the context of the call
// that consumes the Result.
func (in *Interp) convResultWant(e *syntax.MethodCallExpr, fr *Frame, want *Ty) *Ty {
	if !want.known() {
		return nil
	}
	if e.Method == "map_err" && want.Def == resultDef && len(e.Args) == 1 {
		// `match .. { None => visitor.visit_none(), .. }.map_err(|e: Self::Error| ..)`:
		// the annotated parameter is the receiver's error type.
		if cl, ok := unwrapParen(e.Args[0]).(*syntax.ClosureExpr); ok && len(cl.Params) == 1 && cl.Params[0].Type != nil {
			if et := in.resolveTy(cl.Params[0].Type, fr); fullyTyped(et) {
				return defTy(resultDef, want.arg(0), et)
			}
		}
	}
	if _, ok := e.Recv.(*syntax.MethodCallExpr); !ok {
		switch e.Method {
		case "unwrap", "expect", "unwrap_or", "unwrap_or_else", "unwrap_or_default":
			return in.assocCallRetWant(e.Recv, want, fr)
		}
		return nil
	}
	switch e.Method {
	case "unwrap", "expect", "unwrap_or", "unwrap_or_else", "unwrap_or_default":
		return defTy(resultDef, want, inferTy)
	case "ok":
		if want.Def == optionDef {
			return defTy(resultDef, want.arg(0), inferTy)
		}
	case "map_err", "or_else", "or":
		if want.Def == resultDef {
			return defTy(resultDef, want.arg(0), inferTy)
		}
	case "ok_or", "ok_or_else":
		if want.Def == resultDef {
			return defTy(optionDef, want.arg(0))
		}
	case "map":
		// `x.parse().ok().map(Self)` wanted as Option<S> / Result<S, E> with
		// S a one-field tuple struct: the receiver carries S's field.
		if len(e.Args) != 1 || (want.Def != optionDef && want.Def != resultDef) {
			return nil
		}
		ft := in.tupleCtorArgTy(e.Args[0], want.arg(0), fr)
		if ft == nil {
			return nil
		}
		if want.Def == optionDef {
			return defTy(optionDef, ft)
		}
		return defTy(resultDef, ft, want.arg(1))
	}
	return nil
}

// assocCallRetWant types the receiver of `X::f(..).unwrap()` wanted as
// X<A..>: f's declared Option<Self> / Result<Self, E> with Self = X<A..>
// (`let c: NonZero<u8> = NonZero::new(6).unwrap()`); nil otherwise.
func (in *Interp) assocCallRetWant(recv syntax.Expr, want *Ty, fr *Frame) *Ty {
	ce, ok := unwrapParen(recv).(*syntax.CallExpr)
	if !ok || want.Def == nil || len(want.Def.Generics) == 0 {
		return nil
	}
	pe, ok := unwrapParen(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) != 2 || pe.Path.Segments[0].Args != nil {
		return nil
	}
	if d, ok := in.resolvePath(&syntax.Path{Global: pe.Path.Global, Segments: pe.Path.Segments[:1]}, nsType, fr).(*TypeDef); !ok || d != want.Def {
		return nil
	}
	fn, im, _, _ := in.findAssoc(want, pe.Path.Segments[1].Name, nil)
	if fn == nil || fn.Item == nil || fn.Item.Sig.Ret == nil {
		return nil
	}
	env := map[string]*Ty{}
	if im != nil {
		env = in.implEnvFor(im, want)
	}
	if rt := in.resolveTyIn(fn.Item.Sig.Ret, fn.Mod, env, want); fullyTyped(rt) && (rt.Def == optionDef || rt.Def == resultDef) {
		return rt
	}
	return nil
}

// tupleCtorArgTy returns the field type of the one-field tuple struct out when
// callee names its constructor (by path or `Self`); nil otherwise.
func (in *Interp) tupleCtorArgTy(callee syntax.Expr, out *Ty, fr *Frame) *Ty {
	pe, ok := unwrapParen(callee).(*syntax.PathExpr)
	if !ok || pe.Path == nil || !out.known() || out.Def == nil || out.Def.Kind != TDStruct || len(out.Def.Fields) != 1 {
		return nil
	}
	if len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "Self" {
		if fr == nil || !fr.selfTy.known() || fr.selfTy.Def != out.Def {
			return nil
		}
	} else if d, ok := in.resolvePath(pe.Path, nsType, fr).(*TypeDef); !ok || d != out.Def {
		return nil
	}
	env := map[string]*Ty{}
	for j, g := range out.Def.Generics {
		if j < len(out.Args) {
			env[g] = out.Args[j]
		}
	}
	if ft := in.resolveTyIn(out.Def.Fields[0].Type, out.Def.Mod, env, out); fullyTyped(ft) {
		return ft
	}
	return nil
}

// hintTy reports whether t, a static checker's inferred type, is usable as a
// runtime want: concrete, with no type parameter (the body may run for any
// instance) and no unresolved literal placeholder.
func hintTy(t *Ty) bool {
	if !fullyTyped(t) {
		return false
	}
	var ok func(t *Ty) bool
	ok = func(t *Ty) bool {
		if t == nil || t.K == TyParam || t.Def == litIntDef || t.Def == litFloatDef {
			return false
		}
		for _, a := range t.Args {
			if a != nil && a.Const == nil && !ok(a) {
				return false
			}
		}
		return true
	}
	return ok(t)
}
