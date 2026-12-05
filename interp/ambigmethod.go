package interp

import "github.com/TechDufus/go-rust/syntax"

// Ambiguous method calls (E0034): two traits in scope, both implemented
// for the receiver's concrete type by non-generic impls, declare a method
// of the called name that takes `self` the same way, and the type has no
// inherent method of that name. Only owned receivers (not references) of
// user types and primitives are judged; generic and blanket impls, and
// receivers rustc would reach through autoderef, are left alone.

func (ck *checker) ambiguousMethod(e *syntax.MethodCallExpr, recv *Ty) {
	if !recv.known() || recv.K != TyDef || e.Pos.Line == 0 {
		return
	}
	d := recv.Def
	switch {
	case d == refDef || d == ptrDef || d == litIntDef || d == litFloatDef:
		return
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main:
		if hasInherentFn(d, e.Method) || d.Kind != TDStruct && d.Kind != TDEnum && d.Kind != TDUnion {
			return
		}
	case !(isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef):
		return // std types: their inherent and trait methods are not all modelled
	case realStdMethods[stdMethodKey(d)][e.Method]:
		return // an inherent (or std trait) method of that name
	}
	// The first receiver mode (self, &self, &mut self) with any candidate
	// decides; two candidates there are ambiguous.
	var byMode [3][]*TraitDef
	seen := map[*TraitDef]bool{}
	for _, im := range ck.in.g.userImpls {
		tr := im.Trait
		if tr == nil || seen[tr] || im.SelfDef != d || len(im.Params) > 0 || im.Item == nil || im.Item.Negative ||
			tr.Item == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
			continue
		}
		mode := traitMethodMode(tr.Item, e.Method)
		if mode < 0 {
			continue
		}
		if mode > 2 {
			return // `self: Box<Self>` and other typed receivers: not judged
		}
		var inScope any
		ck.quiet(func() { inScope = ck.in.lookupName(ck.mod, tr.Name, nsType) })
		if ir, ok := inScope.(*importRef); ok {
			ck.quiet(func() { inScope = ck.in.resolveImport(ir, nsType) })
		}
		if inScope != any(tr) {
			continue
		}
		seen[tr] = true
		byMode[mode] = append(byMode[mode], tr)
	}
	for _, cands := range byMode {
		if len(cands) >= 2 {
			ck.errorf(e.Pos, "E0034", "multiple applicable items in scope")
			return
		}
		if len(cands) == 1 {
			return
		}
	}
}

// traitMethodMode returns how trait method name takes self: 0 by value,
// 1 `&self`, 2 `&mut self`, 3 a typed receiver; -1 when the trait has no
// such method (or it has no self).
func traitMethodMode(tr *syntax.TraitItem, name string) int {
	for _, it := range tr.Items {
		f, ok := it.(*syntax.FnItem)
		if !ok || f.Name != name {
			continue
		}
		sp := f.Sig.SelfParam
		switch {
		case sp == nil:
			return -1
		case sp.Type != nil:
			return 3
		case !sp.Ref:
			return 0
		case sp.Mut:
			return 2
		}
		return 1
	}
	return -1
}
