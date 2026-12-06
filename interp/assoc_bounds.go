package interp

import "github.com/TechDufus/go-rust/syntax"

// Associated-type equality constraint checks (E0271):
// - supertrait associated type lookup (`Car<Color = Black>` where `Car: Vehicle`)
// - untyped integer literals (`foo1(42)` where every integer impl contradicts)
// - type parameters (`T: Foo<X = u32>` passed where `Foo<Y = i32>` is required)
// - trait objects / opaque `impl Trait` (`impl Bar` where `impl Bar<Item = i32>` is needed)
// - generic impls (`impl<T> FooLike for Foo<T> { type Output = T; }`)
// - return-position `impl Trait` associated-type bindings (including std `Iterator<Item = X>`,
//   unconstrained projections `T::Assoc`, and single-blanket-impl where clauses)
// - impl associated-type bounds (`type Sibling: Bar2<Ok = Self::Ok>`) and supertrait
//   associated-type constraints (`trait Foo: Iterator<Item = Self::Key>`)
// - closure / async-closure return-type mismatches against `Fn`/`FnMut`/`FnOnce` bounds.

// assocBindingsExt extends assocBindings in traitjudge.go with supertrait
// lookup, untyped integer literals, type parameters, TyDyn/opaque types,
// generic impl substitution, and unconstrained projection targets.
func (ck *checker) assocBindingsExt(b syntax.Bound, tr *TraitDef, a *Ty, pos syntax.Pos, m *Module, selfAssocs map[string]*Ty) {
	if b.Trait == nil || len(b.Trait.Segments) == 0 || a == nil {
		return
	}
	ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
	if ga == nil || ga.Paren {
		return
	}
	for _, g := range ga.Args {
		if g.AssocName == "" || g.Type == nil || g.AssocArgs != nil {
			continue
		}
		declTr := ck.findAssocDeclTrait(tr, g.AssocName)
		want, wantUnconstrainedProj := ck.resolveAssocWant(g.Type, m, selfAssocs)
		if want == nil && !wantUnconstrainedProj {
			continue
		}
		ck.checkOneAssocBinding(declTr, tr, g.AssocName, want, wantUnconstrainedProj, a, pos)
	}
}

// findAssocDeclTrait returns the trait in tr's transitive supertrait hierarchy
// that declares associated type `name`, or `tr` if none explicitly does.
func (ck *checker) findAssocDeclTrait(tr *TraitDef, name string) *TraitDef {
	for _, s := range ck.allSupertraits(tr) {
		if s.Types[name] != nil {
			return s
		}
		if s.Item != nil {
			for _, sub := range s.Item.Items {
				if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == name {
					return s
				}
			}
		}
	}
	return tr
}

// resolveAssocWant resolves the RHS type `t` of an associated-type binding
// (`Assoc = t`) in module `m`, substituting `Self::X` from `selfAssocs` when
// provided. If `t` is an unconstrained projection `<T as Tr>::Assoc` / `T::Assoc`
// of a type parameter in scope, returns (nil, true).
func (ck *checker) resolveAssocWant(t syntax.Type, m *Module, selfAssocs map[string]*Ty) (*Ty, bool) {
	if len(selfAssocs) > 0 {
		if pt, ok := unparenType(t).(*syntax.PathType); ok && pt.Path != nil {
			if pt.Path.QSelf != nil {
				if q, ok := unparenType(pt.Path.QSelf).(*syntax.PathType); ok && q.Path != nil &&
					len(q.Path.Segments) == 1 && q.Path.Segments[0].Name == "Self" && len(pt.Path.Segments) == 1 {
					if rep, ok := selfAssocs[pt.Path.Segments[0].Name]; ok && rep != nil {
						return rep, false
					}
				}
			} else if len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Name == "Self" {
				if rep, ok := selfAssocs[pt.Path.Segments[1].Name]; ok && rep != nil {
					return rep, false
				}
			}
		}
	}
	// Check for an unconstrained projection `T::Assoc` or `<T as Tr>::Assoc`.
	if ck.isUnconstrainedParamProj(t) {
		return nil, true
	}
	var want *Ty
	ck.quiet(func() { want = ck.in.resolveTyIn(t, m, nil, nil) })
	if !want.known() || mentionsParam(want, 0) {
		return nil, false
	}
	return want, false
}

// isUnconstrainedParamProj reports whether t is `T::Assoc` or `<T as Tr>::Assoc`
// where T is a type parameter in scope whose bounds do not equate `Assoc`.
func (ck *checker) isUnconstrainedParamProj(t syntax.Type) bool {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil {
		return false
	}
	var param, assoc string
	if pt.Path.QSelf != nil && len(pt.Path.Segments) == 1 {
		param = bareParam(pt.Path.QSelf)
		assoc = pt.Path.Segments[0].Name
	} else if pt.Path.QSelf == nil && len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Args == nil {
		param = pt.Path.Segments[0].Name
		assoc = pt.Path.Segments[1].Name
	}
	if param == "" || param == "Self" || assoc == "" || !ck.isGeneric(param) {
		return false
	}
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, param) {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil {
				return false
			}
			if boundConstrainsAssoc(b.Trait, assoc) || ck.traitSuperConstrainsAssoc(td, assoc) {
				return false
			}
		}
		for _, w := range g.Where {
			if w.Type != nil && bareParam(w.Type) != param && mentionsName(w.Type, param) {
				return false
			}
		}
	}
	return true
}

func boundConstrainsAssoc(tp *syntax.Path, assoc string) bool {
	if tp == nil || len(tp.Segments) == 0 {
		return false
	}
	ga := tp.Segments[len(tp.Segments)-1].Args
	if ga == nil || ga.Paren {
		return false
	}
	for _, a := range ga.Args {
		if a.AssocName == assoc {
			return true
		}
	}
	return false
}

func (ck *checker) traitSuperConstrainsAssoc(td *TraitDef, assoc string) bool {
	seen := map[*TraitDef]bool{}
	var walk func(t *TraitDef) bool
	walk = func(t *TraitDef) bool {
		if t == nil || t.Item == nil || seen[t] {
			return false
		}
		seen[t] = true
		for _, sb := range t.Item.Supertraits {
			if sb.Trait == nil {
				continue
			}
			if boundConstrainsAssoc(sb.Trait, assoc) {
				return true
			}
			var sup *TraitDef
			ck.quiet(func() { sup, _ = ck.in.resolvePathIn(sb.Trait, nsType, t.Mod, nil).(*TraitDef) })
			if walk(sup) {
				return true
			}
		}
		return false
	}
	return walk(td)
}

func (ck *checker) checkOneAssocBinding(declTr, reqTr *TraitDef, assocName string, want *Ty, wantUnconstrainedProj bool, a *Ty, pos syntax.Pos) {
	if pos.Line == 0 || declTr == nil || declTr.Mod == nil {
		return
	}
	userTrait := declTr.Mod.Crate == ck.in.g.main

	// 1. Std Iterator<Item = want> against inferer's Iter<gotItem> or IntoIter<gotItem>.
	if !userTrait && declTr.Mod.Crate == ck.in.g.std && declTr.Name == "Iterator" && assocName == "Item" && want != nil {
		var gotItem *Ty
		if a.known() && a.Def == iterDef && len(a.Args) == 1 {
			gotItem = a.Args[0]
		} else if a.known() && a.Def != nil && a.Def.Name == "IntoIter" && len(a.Args) == 1 {
			gotItem = a.Args[0]
		}
		if gotItem != nil && gotItem.known() && !mentionsParam(gotItem, 0) && ck.mismatch(gotItem, want) {
			ck.errorf(pos, "E0271", "expected `%s` to be an iterator that yields `%s`, but it yields `%s`", diagTypeName(a), diagTypeName(want), diagTypeName(gotItem))
			return
		}
	}

	// Skip traits with blanket impls (they may supply any impl).
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait == declTr {
			return
		}
	}

	// 2. Type parameter `a.K == TyParam`: check its declared bounds for `assocName = want`.
	if a.K == TyParam {
		if !userTrait || want == nil || a.Name == "Self" {
			return
		}
		ck.checkParamAssocBinding(declTr, assocName, want, a.Name, pos)
		return
	}

	// 3. Trait object / opaque `impl Trait` (`a.K == TyDyn`).
	if a.K == TyDyn {
		if !userTrait || want == nil {
			return
		}
		ck.checkDynAssocBinding(declTr, assocName, want, a, pos)
		return
	}

	if !a.known() || a.Def == litFloatDef {
		return
	}

	// 4. Untyped integer literal: if >= 1 integer impl of declTr exists and ALL
	//    contradict `assocName = want`, report E0271.
	if a.Def == litIntDef {
		if !userTrait || want == nil {
			return
		}
		var intImpls []*Impl
		for _, im := range declTr.Impls {
			if im.SelfDef == nil {
				return
			}
			if isIntDef(im.SelfDef) {
				if len(im.Params) > 0 || im.Item == nil {
					return
				}
				intImpls = append(intImpls, im)
			}
		}
		if len(intImpls) == 0 {
			return
		}
		for _, im := range intImpls {
			got := ck.implAssocType(im, assocName, nil)
			if got == nil || !got.known() || !ck.mismatch(got, want) {
				return
			}
		}
		ck.errorf(pos, "E0271", "type mismatch resolving `<%s as %s>::%s == %s`", diagTypeName(defTy(intImpls[0].SelfDef)), declTr.Name, assocName, diagTypeName(want))
		return
	}

	// 5. Concrete type `a`: look up the unique matching impl of declTr for a.Def.
	userSelf := a.Def.Mod != nil && a.Def.Mod.Crate == ck.in.g.main
	if !userTrait && !userSelf {
		return
	}
	var cand *Impl
	for _, im := range declTr.Impls {
		if im.SelfDef == nil {
			return
		}
		if im.SelfDef == a.Def {
			if cand != nil {
				return
			}
			cand = im
		}
	}
	if cand == nil || cand.Item == nil {
		return
	}
	var env map[string]*Ty
	if len(cand.Params) > 0 {
		env = ck.matchImplSelfParams(cand, a)
		if env == nil {
			return
		}
	}
	got := ck.implAssocType(cand, assocName, env)
	if got == nil || !got.known() || mentionsParam(got, 0) {
		return
	}
	if wantUnconstrainedProj {
		ck.errorf(pos, "E0271", "type mismatch resolving `<%s as %s>::%s == _`", diagTypeName(a), declTr.Name, assocName)
		return
	}
	if !ck.mismatch(got, want) {
		return
	}
	if declTr.Name == "Iterator" && assocName == "Item" && declTr.Mod.Crate == ck.in.g.std {
		ck.errorf(pos, "E0271", "expected `%s` to be an iterator that yields `%s`, but it yields `%s`", diagTypeName(a), diagTypeName(want), diagTypeName(got))
	} else {
		ck.errorf(pos, "E0271", "type mismatch resolving `<%s as %s>::%s == %s`", diagTypeName(a), declTr.Name, assocName, diagTypeName(want))
	}
}

func (ck *checker) implAssocType(im *Impl, assocName string, env map[string]*Ty) *Ty {
	for _, sub := range im.Item.Items {
		ta, ok := sub.(*syntax.TypeAliasItem)
		if !ok || ta.Name != assocName || ta.Type == nil {
			continue
		}
		var got *Ty
		ck.quiet(func() { got = ck.in.resolveTyIn(ta.Type, im.Mod, env, nil) })
		return got
	}
	return nil
}

// matchImplSelfParams matches `im.Item.SelfTy` (e.g. `Foo<T>`) against `a`
// (e.g. `Foo<()>`), returning a substitution map for `im`'s type parameters.
func (ck *checker) matchImplSelfParams(im *Impl, a *Ty) map[string]*Ty {
	if im.Item == nil || im.Item.SelfTy == nil {
		return nil
	}
	pt, ok := unparenType(im.Item.SelfTy).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	if ga == nil || ga.Paren {
		return nil
	}
	env := map[string]*Ty{}
	ai := 0
	for _, g := range ga.Args {
		if g.Type == nil || g.AssocName != "" {
			continue
		}
		if ai >= len(a.Args) {
			return nil
		}
		if p := bareParam(g.Type); p != "" {
			env[p] = a.Args[ai]
		}
		ai++
	}
	if len(env) == 0 {
		return nil
	}
	return env
}

// checkParamAssocBinding reports E0271 when type parameter `name` in scope
// satisfies `declTr` without constraining `assocName == want` (or constrains
// `assocName` to a concrete type contradicting `want`).
func (ck *checker) checkParamAssocBinding(declTr *TraitDef, assocName string, want *Ty, name string, pos syntax.Pos) {
	declared := false
	for _, g := range ck.genericDecls {
		if isTypeParam(g, name) {
			declared = true
		}
		// Any where clause on a compound type / projection mentioning `name`
		// might equate `<T as Tr>::Assoc` indirectly.
		for _, w := range g.Where {
			if w.Type != nil && bareParam(w.Type) != name && mentionsName(w.Type, name) {
				return
			}
		}
	}
	if !declared {
		return
	}
	hasAssocMatch := false
	var boundMismatch *Ty
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, name) {
			if b.Maybe || b.Trait == nil {
				continue
			}
			var bt *TraitDef
			ck.quiet(func() { bt, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if bt == nil || bt.Mod == nil || (bt.Mod.Crate != ck.in.g.main && bt.Mod.Crate != ck.in.g.std) {
				return // unresolved or external trait bound
			}
			if bt != declTr && !ck.inheritsTransitive(bt, declTr) {
				continue
			}
			// Check supertraits of bt for an assoc constraint on assocName.
			if ck.traitSuperConstrainsAssoc(bt, assocName) {
				return
			}
			// Check explicit assoc bindings written on `b.Trait`.
			ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
			if ga == nil || ga.Paren {
				continue
			}
			for _, ag := range ga.Args {
				if ag.AssocName != assocName || ag.Type == nil {
					continue
				}
				var got *Ty
				ck.quiet(func() { got = ck.resolve(ag.Type) })
				if got == nil || !got.known() || mentionsParam(got, 0) {
					hasAssocMatch = true
					continue
				}
				if ck.mismatch(got, want) {
					boundMismatch = got
				} else {
					hasAssocMatch = true
				}
			}
		}
	}
	if hasAssocMatch {
		return
	}
	if boundMismatch != nil {
		ck.errorf(pos, "E0271", "type mismatch resolving `<%s as %s>::%s == %s`", name, declTr.Name, assocName, diagTypeName(want))
		return
	}
	ck.errorf(pos, "E0271", "type mismatch resolving `<%s as %s>::%s == %s`", name, declTr.Name, assocName, diagTypeName(want))
}

func (ck *checker) inheritsTransitive(tr, super *TraitDef) bool {
	for _, s := range ck.allSupertraits(tr) {
		if s == super {
			return true
		}
	}
	return false
}

// checkDynAssocBinding reports E0271 when an opaque/dyn type `a` (e.g. `impl Bar`
// returned from a function) implements `declTr` without constraining `assocName == want`.
func (ck *checker) checkDynAssocBinding(declTr *TraitDef, assocName string, want *Ty, a *Ty, pos syntax.Pos) {
	implements := false
	for _, t := range a.Traits {
		if t == declTr || ck.inheritsTransitive(t, declTr) {
			implements = true
			if ck.traitSuperConstrainsAssoc(t, assocName) {
				return
			}
		}
	}
	if !implements {
		return
	}
	if got, ok := a.Assoc[assocName]; ok && got != nil {
		if !got.known() || mentionsParam(got, 0) || !ck.mismatch(got, want) {
			return
		}
	}
	ck.errorf(pos, "E0271", "type mismatch resolving `<%s as %s>::%s == %s`", diagTypeName(a), declTr.Name, assocName, diagTypeName(want))
}

// checkRpitAssocBounds checks a function whose return type is `impl Trait`
// against the inferred type `got` of its returned value:
//   - direct associated-type bindings on `impl Trait` (`impl Bar<Item = i32>`,
//     `impl Iterator<Item = &mut str>`, `impl FooLike<Output = T::Assoc>`), and
//   - single blanket impls whose where-clause constrains an associated type
//     (`impl<T> Test for T where T: Super<Assoc = ()>`).
func (ck *checker) checkRpitAssocBounds(it *syntax.ImplTraitType, got *Ty) {
	if it == nil || got == nil || it.Pos.Line == 0 {
		return
	}
	for _, b := range it.Bounds {
		if b.Maybe || b.Trait == nil {
			continue
		}
		var tr *TraitDef
		ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
		if tr == nil {
			continue
		}
		ck.assocBindingsExt(b, tr, got, it.Pos, ck.mod, nil)
		// Also check single-blanket-impl where-clause assoc constraints on concrete `got`.
		if got.known() && tr.Mod != nil && tr.Mod.Crate == ck.in.g.main {
			ck.checkBlanketWhereAssoc(tr, got, it.Pos)
		}
	}
}

func (ck *checker) checkBlanketWhereAssoc(tr *TraitDef, got *Ty, pos syntax.Pos) {
	// Only if `tr` has no direct impl for `got.Def` and has exactly one blanket impl.
	var bi *Impl
	for _, cand := range ck.in.g.blanketImpls {
		if cand.Trait == tr {
			if bi != nil {
				return
			}
			bi = cand
		}
	}
	if bi == nil || bi.Item == nil {
		return
	}
	for _, im := range tr.Impls {
		if im == bi {
			continue
		}
		if im.SelfDef == nil || im.SelfDef == got.Def {
			return
		}
	}
	selfParam := bareParam(bi.Item.SelfTy)
	if selfParam == "" {
		return
	}
	for _, wb := range paramBounds(&bi.Item.Generics, selfParam) {
		if wb.Maybe || wb.Trait == nil {
			continue
		}
		var wtr *TraitDef
		ck.quiet(func() { wtr, _ = ck.in.resolvePathIn(wb.Trait, nsType, bi.Mod, nil).(*TraitDef) })
		if wtr == nil {
			continue
		}
		ck.assocBindingsExt(wb, wtr, got, pos, bi.Mod, nil)
	}
}

// checkClosureBoundRet reports E0271 when a closure passed to a `Fn`/`FnMut`/
// `FnOnce` bound clearly cannot satisfy the bound's return type:
// - an `async` closure passed where a non-Future concrete type (e.g. `Box<X>`) is expected;
// - a closure passed to `T: FnOnce() -> T` whose body returns a non-closure value.
func (ck *checker) checkClosureBoundRet(cl *syntax.ClosureExpr, paramName string, ga *syntax.GenericArgs, m *Module) {
	if cl == nil || ga == nil || !ga.Paren || ga.Output == nil {
		return
	}
	if cl.Async {
		// Async closure returns an opaque Future, never a concrete non-Future type like `Box<X>`, primitive, etc.
		if pt, ok := unparenType(ga.Output).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) > 0 {
			head := pt.Path.Segments[len(pt.Path.Segments)-1].Name
			if head == "Box" || head == "String" || head == "Vec" || head == "Option" || head == "Result" {
				ck.errorf(startPos(cl), "E0271", "expected closure to return `%s`, but it returns an `async` closure body", head)
				return
			}
		}
		var outTy *Ty
		ck.quiet(func() { outTy = ck.in.resolveTyIn(ga.Output, m, nil, nil) })
		if outTy != nil && outTy.known() && !mentionsParam(outTy, 0) &&
			(isIntDef(outTy.Def) || isFloatDef(outTy.Def) || outTy.Def == boolDef || outTy.Def == charDef ||
				outTy.Def == tupleDef || outTy.Def == boxDef || outTy.Def == stringDef || outTy.Def == vecDef) {
			ck.errorf(startPos(cl), "E0271", "expected closure to return `%s`, but it returns an `async` closure body", diagTypeName(outTy))
			return
		}
		return
	}
	// `T: FnOnce() -> T` passed `|| 4`: closure cannot return itself.
	if bareParam(ga.Output) == paramName {
		body := cl.Body
		if be, ok := body.(*syntax.BlockExpr); ok {
			if t := blockTail(be); t != nil {
				body = t
			}
		}
		bt := ck.exprTys[body]
		if bt != nil && bt.known() && bt.Def != closureDef && bt.K != TyNever {
			ck.errorf(startPos(body), "E0271", "expected closure to return itself, but it returns `%s`", diagTypeName(bt))
		}
	}
}
