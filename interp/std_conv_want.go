package interp

import "github.com/TechDufus/go-rust/syntax"

// convResultWant computes the expected type of the receiver in
// `recv.parse().unwrap()`-style chains: parse and try_into produce a
// Result whose payload type is only known from the context of the call
// that consumes the Result.
func convResultWant(e *syntax.MethodCallExpr, want *Ty) *Ty {
	if !want.known() {
		return nil
	}
	inner, ok := e.Recv.(*syntax.MethodCallExpr)
	if !ok || (inner.Method != "parse" && inner.Method != "try_into") {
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
	}
	return nil
}
