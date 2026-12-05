package interp

import "github.com/TechDufus/go-rust/syntax"

// Placeholders in item signatures (E0121). An item's signature types are
// written out in full: `_` (a type, or an array length) may only appear in
// the types of bodies. In a function with a body, a `_` return type is one
// error at its first placeholder (rustc infers and suggests the type), and
// then `_` parameters are reported as E0282 instead.

// placeholders returns the positions of the `_` placeholders written in t.
func placeholders(t syntax.Type) []syntax.Pos {
	if t == nil {
		return nil
	}
	var out []syntax.Pos
	visitSyntax(t, func(n any) bool {
		switch n := n.(type) {
		case *syntax.InferType:
			if n.Pos.Line > 0 {
				out = append(out, n.Pos)
			}
		case *syntax.UnderscoreExpr:
			out = append(out, n.Pos)
		case *syntax.BlockExpr, *syntax.ClosureExpr, *syntax.MacroCall:
			return false // expressions inside types (array lengths) have their own types
		}
		return true
	})
	return out
}

// placeholderErr reports each placeholder in ts as E0121 for an item of kind.
func (ck *checker) placeholderErr(kind string, ts ...syntax.Type) {
	for _, t := range ts {
		for _, pos := range placeholders(t) {
			ck.errorf(pos, "E0121", "the placeholder `_` is not allowed within types on item signatures for %s", kind)
		}
	}
}

// signaturePlaceholders checks the signature of item it (assoc: inside an
// impl or trait).
func (ck *checker) signaturePlaceholders(it syntax.Item, assoc bool) {
	switch it := it.(type) {
	case *syntax.FnItem:
		ck.fnPlaceholders(&it.Sig, it.Body != nil, assoc)
	case *syntax.StructItem:
		for _, f := range it.Fields {
			ck.placeholderErr("structs", f.Type)
		}
	case *syntax.EnumItem:
		for _, v := range it.Variants {
			for _, f := range v.Fields {
				ck.placeholderErr("variants", f.Type)
			}
		}
	case *syntax.TypeAliasItem:
		kind := "type aliases"
		if assoc {
			kind = "associated types"
		}
		ck.placeholderErr(kind, it.Type)
	case *syntax.ConstItem:
		kind := "constants"
		if assoc {
			kind = "associated constants"
		}
		ck.placeholderErr(kind, it.Type)
	case *syntax.StaticItem:
		ck.placeholderErr("static variables", it.Type)
	case *syntax.ImplItem:
		ck.placeholderErr("implementations", it.SelfTy)
	}
}

func (ck *checker) fnPlaceholders(sig *syntax.FnSig, body, assoc bool) {
	kind := "functions"
	if assoc {
		kind = "methods"
	}
	var params []syntax.Type
	if sig.SelfParam != nil {
		params = append(params, sig.SelfParam.Type)
	}
	for _, p := range sig.Params {
		params = append(params, p.Type)
	}
	if ret := placeholders(sig.Ret); body && len(ret) > 0 {
		ck.errorf(ret[0], "E0121", "the placeholder `_` is not allowed within types on item signatures for return types")
		for _, t := range params {
			if ps := placeholders(t); len(ps) > 0 {
				ck.errorf(ps[0], "E0282", "type annotations needed")
				return
			}
		}
		return
	}
	ck.placeholderErr(kind, params...)
	ck.placeholderErr(kind, sig.Ret)
}
