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
	if _, ok := e.Recv.(*syntax.MethodCallExpr); !ok {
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
