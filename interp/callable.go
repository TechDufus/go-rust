package interp

import "github.com/TechDufus/go-rust/syntax"

// fnTraitNames are the std closure traits.
var fnTraitNames = map[string]bool{"Fn": true, "FnMut": true, "FnOnce": true}

// certainlyNotCallable reports whether values of type t certainly implement
// none of the Fn traits: scalars, strings, collections, tuples, arrays,
// Option/Result and the user crate's own types (implementing the Fn traits
// for a type is unstable: any such impl turns the judgement off), also
// behind references and boxes.
func (ck *checker) certainlyNotCallable(t *Ty, depth int) bool {
	if depth > 8 || !t.known() || t.K != TyDef {
		return false
	}
	d := t.Def
	switch {
	case d == refDef || d == boxDef:
		return len(t.Args) > 0 && ck.certainlyNotCallable(t.Args[0], depth+1)
	case isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef || d == strDef || d == stringDef ||
		d == vecDef || d == tupleDef || d == arrayDef || d == sliceDef || d == optionDef || d == resultDef:
		return true
	case (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion) && d.Mod != nil && d.Mod.Crate == ck.in.g.main:
		for _, im := range ck.in.g.userImpls {
			if im.Trait != nil && fnTraitNames[im.Trait.Name] {
				return false
			}
		}
		return true
	}
	return false
}

// stdClosureArgs reports E0277 for an argument of a std method call (on
// Option, Result, an iterator, a slice or str) that must be a closure, by
// the method's std_sigs.rs signatures (a parameter whose type is a generic
// bounded by an Fn trait in every one of them), and is certainly not
// callable: `x.or_else(4)`, `it.map(3)`.
func (ck *checker) stdClosureArgs(e *syntax.MethodCallExpr, recv *Ty) {
	ck.checkStdClosureKindExtra(e, recv)
	b := derefBase(recv)
	if !b.known() || ck.in.g.userMethods[e.Method] {
		return
	}
	key := ""
	switch b.Def {
	case optionDef:
		key = "Option"
	case resultDef:
		key = "Result"
	case iterDef:
		key = "Iter"
	case strDef:
		key = "str"
	case sliceDef:
		key = "[]"
	default:
		return
	}
	cands := stdSigs()[key+"::"+e.Method]
	if len(cands) == 0 {
		return
	}
	for i, a := range e.Args {
		trait := ""
		for _, c := range cands {
			tr := fnBoundOfParam(c.fn, i)
			if tr == "" || (trait != "" && tr != trait) {
				trait = ""
				break
			}
			trait = tr
		}
		if trait == "" {
			continue
		}
		if t := ck.exprTys[a]; ck.certainlyNotCallable(t, 0) || ck.isUnsafeFnExpr(a) {
			ck.errorf(startPos(a), "E0277", "expected an `%s` closure, found `%s`", trait, diagTypeName(t))
		}
	}
}

// fnBoundOfParam returns the Fn trait (Fn, FnMut, FnOnce) bounding the type
// of fn's i-th parameter (after self) when that type is one of its generic
// parameters, or "".
func fnBoundOfParam(fn *syntax.FnItem, i int) string {
	if i >= len(fn.Sig.Params) {
		return ""
	}
	pt, ok := fn.Sig.Params[i].Type.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 {
		return ""
	}
	name := pt.Path.Segments[0].Name
	for _, b := range paramBounds(&fn.Sig.Generics, name) {
		if b.Trait != nil && len(b.Trait.Segments) == 1 && fnTraitNames[b.Trait.Segments[0].Name] {
			return b.Trait.Segments[0].Name
		}
	}
	return ""
}

// lacksUnaryOp reports whether a value of the user crate's own type d
// certainly has no `!` (Not) or unary `-` (Neg) operator: no impl of that
// std trait of the user crate is for d or for a type the checker does not
// resolve (a blanket impl), and none can come from elsewhere.
func (ck *checker) lacksUnaryOp(d *TypeDef, op string) bool {
	if d == nil || d.Mod == nil || d.Mod.Crate != ck.in.g.main || (d.Kind != TDStruct && d.Kind != TDEnum && d.Kind != TDUnion) {
		return false
	}
	trait := "Not"
	if op == "-" {
		trait = "Neg"
	}
	for _, im := range ck.in.g.userImpls {
		if im.Trait != nil && im.Trait.Name == trait && (im.SelfDef == nil || im.SelfDef == d) {
			return false
		}
	}
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait != nil && im.Trait.Name == trait {
			return false
		}
	}
	return true
}
