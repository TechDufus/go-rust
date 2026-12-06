package interp

import "github.com/TechDufus/go-rust/syntax"

// Trait-solver and well-formedness cycle / overflow checks (E0275):
// - An `impl Trait for SelfTy` whose own `where` clause references an
//   associated type `Self::A` or `<Self as Trait>::A` declared on `Trait`
//   itself (impl WF cycle).
// - An `impl Trait for SelfTy` whose associated type definition `type A = ...`
//   directly equals `Self::A`, `<Self as Trait>::A`, or `<SelfTy as Trait>::A`.
// - A `struct` or `enum` with an empty `where` predicate referencing `Self`
//   (`where Self: ;`, `where for<'a> &'a mut Self: ;`).
// - Inductive blanket-impl cycles (`impl<T: Magic> Magic for T {}` or mutually
//   recursive blanket impls `A -> B -> A`) evaluated on a concrete type with no
//   direct base impl of any trait in the cycle.

// checkImplOverflow reports E0275 for impl WF cycles and directly recursive
// associated type definitions on `impl Trait for SelfTy`.
func (ck *checker) checkImplOverflow(it *syntax.ImplItem, tr *TraitDef) {
	if it == nil || tr == nil || tr.Item == nil || it.Negative {
		return
	}
	// Associated types declared directly on `tr` itself (not supertraits).
	ownAssocs := map[string]bool{}
	for _, sub := range tr.Item.Items {
		if ta, ok := sub.(*syntax.TypeAliasItem); ok {
			ownAssocs[ta.Name] = true
		}
	}

	// 1. Impl where-clause referencing `Self::A` or `<Self as Tr>::A` for an
	//    associated type `A` declared on `tr` itself.
	if len(ownAssocs) > 0 && it.Pos.Line > 0 {
		foundCycle := false
		for _, w := range it.Generics.Where {
			if foundCycle {
				break
			}
			check := func(n any) {
				visitSyntax(n, func(x any) bool {
					if foundCycle {
						return false
					}
					if pt, ok := x.(*syntax.PathType); ok && pt.Path != nil {
						if assoc := selfOwnAssoc(pt.Path, tr.Name, ownAssocs); assoc != "" {
							ck.errorf(it.Pos, "E0275", "overflow evaluating the requirement `<Self as %s>::%s == _`", tr.Name, assoc)
							foundCycle = true
							return false
						}
					}
					return true
				})
			}
			check(w.Type)
			for _, b := range w.Bounds {
				if b.Trait != nil {
					check(b.Trait)
				}
			}
		}
	}

	// 2. Associated type definition directly referencing itself:
	//    `type A = Self::A;`, `type A = <Self as Tr>::A;`, or `type A = <SelfTy as Tr>::A;`
	//    (skip when SelfTy is a bare type parameter `T`, which may project via a param-env bound).
	if !isTypeParam(&it.Generics, bareParam(it.SelfTy)) {
		for _, sub := range it.Items {
			ta, ok := sub.(*syntax.TypeAliasItem)
			if !ok || ta.Type == nil || !ownAssocs[ta.Name] {
				continue
			}
			pt, ok := unparenType(ta.Type).(*syntax.PathType)
			if !ok || pt.Path == nil {
				continue
			}
			if isRecursiveAssocSelf(pt.Path, ta.Name, tr.Name, it.SelfTy) {
				if pos := typePos(ta.Type); pos.Line > 0 {
					ck.errorf(pos, "E0275", "overflow evaluating the requirement `<Self as %s>::%s == _`", tr.Name, ta.Name)
				}
			}
		}
	}
}

// selfOwnAssoc returns the associated type name if path is `Self::A` or
// `<Self as Tr>::A` where A is in ownAssocs.
func selfOwnAssoc(p *syntax.Path, trName string, ownAssocs map[string]bool) string {
	if p.QSelf != nil {
		q, ok := unparenType(p.QSelf).(*syntax.PathType)
		if !ok || q.Path == nil || q.Path.QSelf != nil || len(q.Path.Segments) != 1 || q.Path.Segments[0].Name != "Self" {
			return ""
		}
		if p.QTrait == nil || len(p.QTrait.Segments) == 0 || p.QTrait.Segments[len(p.QTrait.Segments)-1].Name != trName {
			return ""
		}
		if len(p.Segments) == 1 && ownAssocs[p.Segments[0].Name] {
			return p.Segments[0].Name
		}
		return ""
	}
	if len(p.Segments) == 2 && p.Segments[0].Name == "Self" && p.Segments[0].Args == nil && ownAssocs[p.Segments[1].Name] {
		return p.Segments[1].Name
	}
	return ""
}

// isRecursiveAssocSelf reports whether `p` is `Self::assoc`, `<Self as trName>::assoc`,
// or `<selfTy as trName>::assoc` (matching `selfTy` structurally).
func isRecursiveAssocSelf(p *syntax.Path, assoc, trName string, selfTy syntax.Type) bool {
	if p.QSelf == nil {
		return len(p.Segments) == 2 && p.Segments[0].Name == "Self" && p.Segments[0].Args == nil && p.Segments[1].Name == assoc
	}
	if len(p.Segments) != 1 || p.Segments[0].Name != assoc {
		return false
	}
	if p.QTrait != nil && len(p.QTrait.Segments) > 0 && p.QTrait.Segments[len(p.QTrait.Segments)-1].Name != trName {
		return false
	}
	if q, ok := unparenType(p.QSelf).(*syntax.PathType); ok && q.Path != nil && q.Path.QSelf == nil &&
		len(q.Path.Segments) == 1 && q.Path.Segments[0].Name == "Self" {
		return true
	}
	return sameTypeSyntax(p.QSelf, selfTy, 0)
}

func sameTypeSyntax(a, b syntax.Type, depth int) bool {
	if a == nil || b == nil || depth > 8 {
		return false
	}
	a, b = unparenType(a), unparenType(b)
	switch x := a.(type) {
	case *syntax.PathType:
		y, ok := b.(*syntax.PathType)
		if !ok || x.Path == nil || y.Path == nil || x.Path.QSelf != nil || y.Path.QSelf != nil || len(x.Path.Segments) != len(y.Path.Segments) {
			return false
		}
		for i := range x.Path.Segments {
			sx, sy := x.Path.Segments[i], y.Path.Segments[i]
			if sx.Name != sy.Name {
				return false
			}
			if (sx.Args == nil) != (sy.Args == nil) {
				return false
			}
			if sx.Args != nil {
				if sx.Args.Paren || sy.Args.Paren || len(sx.Args.Args) != len(sy.Args.Args) {
					return false
				}
				for j := range sx.Args.Args {
					ax, ay := sx.Args.Args[j], sy.Args.Args[j]
					if ax.Lifetime != ay.Lifetime || ax.AssocName != ay.AssocName {
						return false
					}
					if (ax.Type == nil) != (ay.Type == nil) {
						return false
					}
					if ax.Type != nil && !sameTypeSyntax(ax.Type, ay.Type, depth+1) {
						return false
					}
				}
			}
		}
		return true
	case *syntax.TupleType:
		y, ok := b.(*syntax.TupleType)
		if !ok || len(x.Elems) != len(y.Elems) {
			return false
		}
		for i := range x.Elems {
			if !sameTypeSyntax(x.Elems[i], y.Elems[i], depth+1) {
				return false
			}
		}
		return true
	case *syntax.RefType:
		y, ok := b.(*syntax.RefType)
		return ok && x.Mut == y.Mut && sameTypeSyntax(x.Elem, y.Elem, depth+1)
	}
	return false
}

// checkStructSelfWF reports E0275 for a struct or enum with an empty `where`
// predicate referencing `Self` (e.g. `struct Bar where Self: ;` or
// `struct Bar where for<'a> &'a mut Self: ;`).
func (ck *checker) checkStructSelfWF(g *syntax.Generics) {
	for _, w := range g.Where {
		if w.Type == nil || len(w.Bounds) > 0 {
			continue
		}
		if namesIn(w.Type, "Self") {
			if pos := typePos(w.Type); pos.Line > 0 {
				ck.errorf(pos, "E0275", "overflow evaluating whether `Self` is well-formed")
			}
		}
	}
}

// checkBlanketCycle reports E0275 when concrete type `a` (or untyped integer
// literal) is required to implement user trait `tr`, `tr` has no direct impl
// for `a` and is only reachable through blanket impls whose trait bounds cycle
// back without any base impl for `a` (e.g. `impl<T: Magic> Magic for T {}` or
// `impl<T: A> B for T {}` + `impl<T: B> A for T {}`).
func (ck *checker) checkBlanketCycle(a *Ty, tr *TraitDef, pos syntax.Pos) bool {
	if a == nil || !a.known() || tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main || pos.Line == 0 {
		return false
	}
	if a.Def == fnItemDef || a.Def == closureDef || a.Def == futureDef || a.Def == ptrDef || a.Def == refDef || a.Def == boxDef {
		return false
	}
	// Check whether `tr` can only be satisfied via blanket impls that cycle.
	visiting := map[*TraitDef]bool{}
	memo := map[*TraitDef]int8{} // 1 = cycles, -1 = does not cycle
	var cycles func(cur *TraitDef) bool
	cycles = func(cur *TraitDef) bool {
		if cur == nil || cur.Mod == nil || cur.Mod.Crate != ck.in.g.main || (cur.Item != nil && cur.Item.Auto) {
			return false
		}
		if v, ok := memo[cur]; ok {
			return v == 1
		}
		if visiting[cur] {
			return true
		}
		// Find all blanket impls of `cur`. If none exist, `cur` does not cycle.
		var blanks []*Impl
		for _, bi := range ck.in.g.blanketImpls {
			if bi.Trait == cur {
				blanks = append(blanks, bi)
			}
		}
		if len(blanks) == 0 {
			return false
		}
		// If `a` has a direct non-blanket impl of `cur` (or could match one),
		// evaluation terminates without cycling.
		for _, im := range cur.Impls {
			isBlank := false
			for _, bi := range blanks {
				if im == bi {
					isBlank = true
					break
				}
			}
			if isBlank {
				continue
			}
			if im.SelfDef == nil {
				return false
			}
			if a.Def == litIntDef {
				if isIntDef(im.SelfDef) {
					return false
				}
			} else if a.Def == litFloatDef {
				if isFloatDef(im.SelfDef) {
					return false
				}
			} else if im.SelfDef == a.Def {
				return false
			}
		}
		visiting[cur] = true
		defer delete(visiting, cur)
		// Every blanket impl of `cur` must have at least one bound on its Self
		// type parameter that itself cycles.
		for _, bi := range blanks {
			if bi.Item == nil {
				memo[cur] = -1
				return false
			}
			sp := bareParam(bi.Item.SelfTy)
			if sp == "" {
				memo[cur] = -1
				return false
			}
			biCycles := false
			for _, b := range paramBounds(&bi.Item.Generics, sp) {
				if b.Maybe || b.Trait == nil {
					continue
				}
				var req *TraitDef
				ck.quiet(func() { req, _ = ck.in.resolvePathIn(b.Trait, nsType, bi.Mod, nil).(*TraitDef) })
				if req != nil && cycles(req) {
					biCycles = true
					break
				}
			}
			if !biCycles {
				memo[cur] = -1
				return false
			}
		}
		memo[cur] = 1
		return true
	}
	if !cycles(tr) {
		return false
	}
	ck.errorf(pos, "E0275", "overflow evaluating the requirement `%s: %s`", diagTypeName(a), tr.Name)
	return true
}
