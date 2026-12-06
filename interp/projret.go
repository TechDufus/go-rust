package interp

import "github.com/TechDufus/go-rust/syntax"

// rigidProjection reports whether the written return type ret is an
// associated type the body cannot produce (E0308 "expected associated type"):
// `T::X` / `<T as Tr>::X` of a type parameter T of the function itself that
// a bound on a user trait declaring X introduces, or `Self::X` /
// `<Self as Tr>::X` of the enclosing trait definition, with no equality
// constraint (`Tr<X = ..>`) anywhere in the signature or trait that could
// fix it. self reports the `Self` form (rustc then points at the body).
func (ck *checker) rigidProjection(sig *syntax.FnSig, ret syntax.Type) (rigid, self bool) {
	pt, ok := ret.(*syntax.PathType)
	if !ok || pt.Path == nil {
		return false, false
	}
	p := pt.Path
	var base, name string
	switch {
	case p.QSelf != nil && p.QTrait != nil && len(p.Segments) == 1:
		q, ok := p.QSelf.(*syntax.PathType)
		if !ok || q.Path == nil || q.Path.QSelf != nil || len(q.Path.Segments) != 1 || q.Path.Segments[0].Args != nil {
			return false, false
		}
		base, name = q.Path.Segments[0].Name, p.Segments[0].Name
	case p.QSelf == nil && !p.Global && len(p.Segments) == 2 && p.Segments[0].Args == nil && p.Segments[1].Args == nil:
		base, name = p.Segments[0].Name, p.Segments[1].Name
	default:
		return false, false
	}
	constrained := func(root any) bool {
		found := false
		visitSyntax(root, func(n any) bool {
			if ga, ok := n.(*syntax.GenericArgs); ok {
				for _, a := range ga.Args {
					if a.AssocName == name {
						found = true
					}
				}
			}
			return !found
		})
		return found
	}
	if constrained(sig) {
		return false, false
	}
	userTrait := func(path *syntax.Path) *TraitDef {
		var tr *TraitDef
		ck.quiet(func() { tr, _ = ck.in.resolvePathIn(path, nsType, ck.mod, nil).(*TraitDef) })
		if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main || tr.Types[name] == nil {
			return nil
		}
		return tr
	}
	if base == "Self" {
		tr := ck.scopeTrait
		if tr == nil || ck.selfTy == nil || ck.selfTy.K != TyParam || ck.selfTy.Name != "Self" ||
			tr.Mod == nil || tr.Mod.Crate != ck.in.g.main || tr.Types[name] == nil || constrained(tr.Item) {
			return false, false
		}
		if p.QTrait != nil && userTrait(p.QTrait) != tr {
			return false, false
		}
		return true, true
	}
	// T must be a type parameter of this function, bounded by a user trait
	// that declares the associated type.
	var bounds []syntax.Bound
	isParam := false
	for _, gp := range sig.Generics.Params {
		if gp.Kind == syntax.TypeParam && gp.Name == base {
			isParam = true
			bounds = append(bounds, gp.Bounds...)
		}
	}
	if !isParam {
		return false, false
	}
	for _, w := range sig.Generics.Where {
		if wt, ok := w.Type.(*syntax.PathType); ok && wt.Path != nil && len(wt.Path.Segments) == 1 && wt.Path.Segments[0].Name == base {
			bounds = append(bounds, w.Bounds...)
		}
	}
	for _, b := range bounds {
		if b.Trait == nil || len(b.ForLifetimes) > 0 {
			continue
		}
		if tr := userTrait(b.Trait); tr != nil && (p.QTrait == nil || userTrait(p.QTrait) == tr) {
			return true, false
		}
	}
	return false, false
}

// endsInMacro reports whether the last statement of b is a macro call: its
// value is whatever the expansion gives (which the checker may not see).
func endsInMacro(b *syntax.BlockExpr) bool {
	n := len(b.Stmts)
	if n == 0 {
		return false
	}
	switch s := b.Stmts[n-1].(type) {
	case *syntax.MacroStmt:
		return true
	case *syntax.ExprStmt:
		_, ok := s.Expr.(*syntax.MacroExpr)
		return ok
	}
	return false
}
