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
	ck.assocBindingsEnv(b, tr, a, pos, m, selfAssocs, nil)
}

func (ck *checker) assocBindingsEnv(b syntax.Bound, tr *TraitDef, a *Ty, pos syntax.Pos, m *Module, selfAssocs, paramEnv map[string]*Ty) {
	if b.Trait == nil || len(b.Trait.Segments) == 0 || a == nil {
		return
	}
	ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
	if ga == nil || ga.Paren {
		return
	}
	for _, g := range ga.Args {
		if g.AssocName == "" || g.Type == nil {
			continue
		}
		isGAT := g.AssocArgs != nil
		declTr := ck.findAssocDeclTrait(tr, g.AssocName)
		want, wantUnconstrainedProj := ck.resolveAssocWantEnv(g.Type, m, selfAssocs, paramEnv)
		if want == nil && !wantUnconstrainedProj {
			continue
		}
		ck.checkOneAssocBinding(declTr, tr, g.AssocName, want, wantUnconstrainedProj, isGAT, a, pos)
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

// resolveAssocWantEnv resolves the RHS type `t` of an associated-type binding
// (`Assoc = t`) in module `m`, substituting `Self::X` from `selfAssocs` and
// type parameters from `paramEnv` when provided. If `t` is an unconstrained
// projection `<T as Tr>::Assoc` / `T::Assoc` of a type parameter in scope,
// returns (nil, true).
func (ck *checker) resolveAssocWantEnv(t syntax.Type, m *Module, selfAssocs, paramEnv map[string]*Ty) (*Ty, bool) {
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
	if len(paramEnv) > 0 {
		if p := bareParam(t); p != "" {
			if rep, ok := paramEnv[p]; ok && rep != nil {
				return rep, false
			}
		}
	}
	// Check for an unconstrained projection `T::Assoc` or `<T as Tr>::Assoc`.
	if len(paramEnv) == 0 && ck.isUnconstrainedParamProj(t) {
		return nil, true
	}
	env := paramEnv
	if env == nil {
		env = ck.env()
	}
	var want *Ty
	ck.quiet(func() { want = ck.in.resolveTyIn(t, m, env, nil) })
	if want == nil || want.K == TyInfer {
		return nil, false
	}
	if !want.known() && want.K != TyParam {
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

var nonBlanketStdAssocTraits = map[string]bool{
	"Deref": true, "DerefMut": true, "Iterator": true, "IntoIterator": true, "Index": true, "Future": true,
}

func (ck *checker) checkOneAssocBinding(declTr, reqTr *TraitDef, assocName string, want *Ty, wantUnconstrainedProj, isGAT bool, a *Ty, pos syntax.Pos) {
	if pos.Line == 0 || declTr == nil || declTr.Mod == nil {
		return
	}
	userTrait := declTr.Mod.Crate == ck.in.g.main

	// 1. Std Iterator<Item = want> against inferer's Iter<gotItem> or IntoIter<gotItem>.
	if !userTrait && declTr.Mod.Crate == ck.in.g.std && declTr.Name == "Iterator" && assocName == "Item" && want != nil && !mentionsParam(want, 0) {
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

	// 1b. Std Deref<Target = want> against references, Box/Rc/Arc, String, Vec.
	if !userTrait && declTr.Mod.Crate == ck.in.g.std && declTr.Name == "Deref" && assocName == "Target" && want != nil && !mentionsParam(want, 0) && a.known() {
		var gotTarget *Ty
		switch {
		case a.Def == refDef && len(a.Args) == 1:
			gotTarget = a.Args[0]
		case (a.Def == boxDef || (a.Def.Kind == TDNative && (a.Def.Name == "Rc" || a.Def.Name == "Arc"))) && len(a.Args) == 1:
			gotTarget = a.Args[0]
		case a.Def == stringDef:
			gotTarget = defTy(strDef)
		case a.Def == vecDef && len(a.Args) == 1:
			gotTarget = defTy(sliceDef, a.Args[0])
		}
		if gotTarget != nil && gotTarget.known() && !mentionsParam(gotTarget, 0) && ck.mismatch(gotTarget, want) {
			ck.errorf(pos, "E0271", "type mismatch resolving `<%s as Deref>::Target == %s`", diagTypeName(a), diagTypeName(want))
			return
		}
	}

	// Collect blanket impls of declTr.
	var blankets []*Impl
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait == declTr {
			blankets = append(blankets, bi)
		}
	}
	if len(blankets) > 1 {
		return
	}

	// 2. Type parameter `a.K == TyParam`: check its declared bounds for `assocName = want`.
	if a.K == TyParam {
		if len(blankets) > 0 || want == nil || a.Name == "Self" {
			return
		}
		if !userTrait && !(declTr.Mod.Crate == ck.in.g.std && nonBlanketStdAssocTraits[declTr.Name]) {
			return
		}
		ck.checkParamAssocBinding(declTr, assocName, want, a.Name, !userTrait, pos)
		return
	}

	// 3. Trait object / opaque `impl Trait` (`a.K == TyDyn`).
	if a.K == TyDyn {
		if len(blankets) > 0 || !userTrait || want == nil {
			return
		}
		ck.checkDynAssocBinding(declTr, assocName, want, a, pos)
		return
	}

	if !a.known() || a.Def == litFloatDef {
		return
	}

	// 4. Untyped integer literal: if >= 1 integer impl of declTr exists (or single
	//    blanket impl) and ALL contradict `assocName = want`, report E0271.
	if a.Def == litIntDef {
		if !userTrait || want == nil || mentionsParam(want, 0) {
			return
		}
		if len(blankets) == 1 {
			ck.checkSingleBlanketAssoc(blankets[0], declTr, assocName, want, wantUnconstrainedProj, isGAT, a, pos)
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
			got := ck.implAssocType(im, assocName, nil, isGAT)
			if got == nil || !got.known() || !ck.mismatch(got, want) {
				return
			}
		}
		ck.errorf(pos, "E0271", "type mismatch resolving `<%s as %s>::%s == %s`", diagTypeName(defTy(intImpls[0].SelfDef)), declTr.Name, assocName, diagTypeName(want))
		return
	}

	// 5. Concrete type `a`: look up the unique matching impl of declTr for a.Def
	//    (filtering generic ADTs like W<i32> vs W<u32>), or fall back to a unique
	//    blanket impl.
	userSelf := a.Def.Mod != nil && a.Def.Mod.Crate == ck.in.g.main
	if !userTrait && !userSelf {
		return
	}
	var cand *Impl
	for _, im := range declTr.Impls {
		if len(blankets) == 1 && im == blankets[0] {
			continue
		}
		if im.SelfDef == nil {
			return
		}
		if im.SelfDef == a.Def {
			if !ck.implSelfMayMatch(im, a) {
				continue
			}
			if cand != nil {
				return
			}
			cand = im
		}
	}
	if cand == nil {
		if len(blankets) == 1 && userTrait {
			ck.checkSingleBlanketAssoc(blankets[0], declTr, assocName, want, wantUnconstrainedProj, isGAT, a, pos)
		}
		return
	}
	if cand.Item == nil {
		return
	}
	// If a blanket impl also exists alongside a concrete impl, be conservative.
	if len(blankets) > 0 {
		return
	}
	var env map[string]*Ty
	if len(cand.Params) > 0 {
		env = ck.matchImplSelfParams(cand, a)
		if env == nil {
			env = map[string]*Ty{}
		}
		ck.matchImplWhereParams(cand, env)
		if len(env) == 0 {
			return
		}
	}
	got := ck.implAssocType(cand, assocName, env, isGAT)
	if got == nil {
		return
	}
	// Ensure `got` does not contain any un-substituted type parameter of `cand`.
	if hasUnsubstitutedImplParam(got, cand, env) {
		return
	}
	if wantUnconstrainedProj {
		if got.known() && !mentionsParam(got, 0) {
			ck.errorf(pos, "E0271", "type mismatch resolving `<%s as %s>::%s == _`", diagTypeName(a), declTr.Name, assocName)
		}
		return
	}
	if !ck.assocTypesMismatch(got, want) {
		return
	}
	if declTr.Name == "Iterator" && assocName == "Item" && declTr.Mod.Crate == ck.in.g.std {
		ck.errorf(pos, "E0271", "expected `%s` to be an iterator that yields `%s`, but it yields `%s`", diagTypeName(a), diagTypeName(want), diagTypeName(got))
	} else {
		ck.errorf(pos, "E0271", "type mismatch resolving `<%s as %s>::%s == %s`", diagTypeName(a), declTr.Name, assocName, diagTypeName(want))
	}
}

// checkSingleBlanketAssoc evaluates `type Assoc = ...` on a unique blanket
// impl `impl<T> Tr for T` for concrete type `a`.
func (ck *checker) checkSingleBlanketAssoc(bi *Impl, declTr *TraitDef, assocName string, want *Ty, wantUnconstrainedProj, isGAT bool, a *Ty, pos syntax.Pos) {
	if bi.Item == nil || len(bi.Params) != 1 {
		return
	}
	selfParam := bareParam(bi.Item.SelfTy)
	if selfParam == "" {
		return
	}
	env := map[string]*Ty{selfParam: a}
	got := ck.implAssocType(bi, assocName, env, isGAT)
	if got == nil || hasUnsubstitutedImplParam(got, bi, env) {
		return
	}
	if a.Def == litIntDef && got == a {
		// `type Assoc = T` on an untyped integer literal matches any integer.
		if want != nil && want.known() && isIntDef(want.Def) {
			return
		}
	}
	if wantUnconstrainedProj {
		if got.known() && !mentionsParam(got, 0) {
			ck.errorf(pos, "E0271", "type mismatch resolving `<%s as %s>::%s == _`", diagTypeName(a), declTr.Name, assocName)
		}
		return
	}
	if !ck.assocTypesMismatch(got, want) {
		return
	}
	ck.errorf(pos, "E0271", "type mismatch resolving `<%s as %s>::%s == %s`", diagTypeName(a), declTr.Name, assocName, diagTypeName(want))
}

func (ck *checker) implAssocType(im *Impl, assocName string, env map[string]*Ty, allowGAT bool) *Ty {
	_ = allowGAT
	for _, sub := range im.Item.Items {
		ta, ok := sub.(*syntax.TypeAliasItem)
		if !ok || ta.Name != assocName || ta.Type == nil {
			continue
		}
		// For a GAT (`type F<'a> = i32` or `type Assoc<T = u32> = u64`), only
		// resolve if RHS does not name any of the GAT's own type parameters.
		if len(ta.Generics.Params) > 0 {
			for _, gp := range ta.Generics.Params {
				if gp.Kind == syntax.TypeParam && mentionsName(ta.Type, gp.Name) {
					return nil
				}
			}
		}
		var got *Ty
		ck.quiet(func() { got = ck.in.resolveTyIn(ta.Type, im.Mod, env, nil) })
		return got
	}
	return nil
}

// implSelfMayMatch reports whether `im`'s SelfTy could match concrete type `a`
// (ruling out e.g. `impl Tr for W<u32>` when `a` is `W<i32>`).
func (ck *checker) implSelfMayMatch(im *Impl, a *Ty) bool {
	if im.Item == nil || im.Item.SelfTy == nil {
		return true
	}
	if wrapperSelf(im) != (a.Def == refDef || a.Def == ptrDef || a.Def == boxDef) {
		if wrapperSelf(im) {
			return false
		}
	}
	pt, ok := unparenType(im.Item.SelfTy).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return true
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	if ga == nil || ga.Paren || len(a.Args) == 0 {
		return true
	}
	impParams := map[string]bool{}
	for _, p := range im.Params {
		impParams[p] = true
	}
	ai := 0
	for _, g := range ga.Args {
		if g.Type == nil || g.AssocName != "" {
			continue
		}
		if ai >= len(a.Args) {
			break
		}
		if p := bareParam(g.Type); p != "" && impParams[p] {
			ai++
			continue
		}
		var gt *Ty
		ck.quiet(func() { gt = ck.in.resolveTyIn(g.Type, im.Mod, nil, nil) })
		if gt != nil && gt.known() && !mentionsParam(gt, 0) && a.Args[ai] != nil && a.Args[ai].known() && !mentionsParam(a.Args[ai], 0) {
			if ck.mismatch(a.Args[ai], gt) {
				return false
			}
		}
		ai++
	}
	return true
}

// matchImplWhereParams binds remaining type parameters of `im` from where-clauses
// like `where I: Iterator<Item = Option<T>>` when `env["I"]` is a caller type
// parameter whose bounds in scope declare `I: Iterator<Item = Option<U>>`.
func (ck *checker) matchImplWhereParams(im *Impl, env map[string]*Ty) {
	if im.Item == nil || len(env) == 0 {
		return
	}
	for _, w := range im.Item.Generics.Where {
		bp := bareParam(w.Type)
		if bp == "" {
			continue
		}
		actual, ok := env[bp]
		if !ok || actual == nil || actual.K != TyParam {
			continue
		}
		for _, wb := range w.Bounds {
			if wb.Maybe || wb.Trait == nil || len(wb.Trait.Segments) == 0 {
				continue
			}
			ga := wb.Trait.Segments[len(wb.Trait.Segments)-1].Args
			if ga == nil || ga.Paren {
				continue
			}
			var wtr *TraitDef
			ck.quiet(func() { wtr, _ = ck.in.resolvePathIn(wb.Trait, nsType, im.Mod, nil).(*TraitDef) })
			if wtr == nil {
				continue
			}
			for _, ag := range ga.Args {
				if ag.AssocName == "" || ag.Type == nil {
					continue
				}
				// Find matching assoc binding on caller's type param `actual.Name`.
				callerRhs := ck.callerParamAssocBound(actual.Name, wtr, ag.AssocName)
				if callerRhs != nil {
					ck.unifySyntaxWithTy(ag.Type, im.Mod, callerRhs, env)
				}
			}
		}
	}
}

func (ck *checker) callerParamAssocBound(paramName string, tr *TraitDef, assocName string) *Ty {
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, paramName) {
			if b.Maybe || b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			var bt *TraitDef
			ck.quiet(func() { bt, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if bt == nil || (bt != tr && !ck.inheritsTransitive(bt, tr)) {
				continue
			}
			ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
			if ga == nil || ga.Paren {
				continue
			}
			for _, ag := range ga.Args {
				if ag.AssocName == assocName && ag.Type != nil {
					var t *Ty
					ck.quiet(func() { t = ck.resolve(ag.Type) })
					if t != nil && (t.known() || t.K == TyParam) {
						return t
					}
				}
			}
		}
	}
	return nil
}

func (ck *checker) unifySyntaxWithTy(pat syntax.Type, mod *Module, actual *Ty, env map[string]*Ty) {
	if pat == nil || actual == nil {
		return
	}
	if p := bareParam(pat); p != "" {
		if _, exists := env[p]; !exists {
			env[p] = actual
		}
		return
	}
	pt, ok := unparenType(pat).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 || !actual.known() {
		return
	}
	var td *TypeDef
	ck.quiet(func() { td, _ = ck.in.resolvePathIn(pt.Path, nsType, mod, nil).(*TypeDef) })
	if td == nil || td != actual.Def {
		return
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	if ga == nil || ga.Paren {
		return
	}
	ai := 0
	for _, a := range ga.Args {
		if a.Type == nil || a.AssocName != "" {
			continue
		}
		if ai < len(actual.Args) {
			ck.unifySyntaxWithTy(a.Type, mod, actual.Args[ai], env)
		}
		ai++
	}
}

func hasUnsubstitutedImplParam(t *Ty, im *Impl, env map[string]*Ty) bool {
	if t == nil {
		return false
	}
	if t.K == TyParam {
		for _, p := range im.Params {
			if p == t.Name {
				if _, ok := env[p]; !ok {
					return true
				}
			}
		}
		return false
	}
	for _, a := range t.Args {
		if hasUnsubstitutedImplParam(a, im, env) {
			return true
		}
	}
	return false
}

func mentionsParamName(t *Ty, name string, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	if t.K == TyParam {
		return t.Name == name
	}
	for _, a := range t.Args {
		if mentionsParamName(a, name, depth+1) {
			return true
		}
	}
	return false
}

// assocTypesMismatch reports whether two resolved associated types `got` and
// `want` certainly cannot unify, including rigid caller type parameters vs
// distinct type parameters or enclosing compound types (`T` vs `Option<T>`).
func (ck *checker) assocTypesMismatch(got, want *Ty) bool {
	if got == nil || want == nil {
		return false
	}
	if got.K == TyInfer || want.K == TyInfer {
		return false
	}
	if !mentionsParam(got, 0) && !mentionsParam(want, 0) {
		return got.known() && want.known() && ck.mismatch(got, want)
	}
	if got.K == TyParam && want.K == TyParam {
		return got.Name != want.Name && got.Name != "Self" && want.Name != "Self" &&
			ck.isGeneric(got.Name) && ck.isGeneric(want.Name)
	}
	if got.K == TyParam && got.Name != "Self" && ck.isGeneric(got.Name) {
		if want.known() && mentionsParamName(want, got.Name, 0) {
			return true // infinite type: `T == Option<T>`
		}
	}
	if want.K == TyParam && want.Name != "Self" && ck.isGeneric(want.Name) {
		if got.known() && mentionsParamName(got, want.Name, 0) {
			return true
		}
	}
	return false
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
func (ck *checker) checkParamAssocBinding(declTr *TraitDef, assocName string, want *Ty, name string, requireBound bool, pos syntax.Pos) {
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
	hasTraitBound := false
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
			hasTraitBound = true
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
				if got == nil || (!got.known() && got.K != TyParam) {
					hasAssocMatch = true
					continue
				}
				if got.K == TyParam && want.K == TyParam {
					if got.Name == want.Name {
						hasAssocMatch = true
					} else {
						boundMismatch = got
					}
					continue
				}
				if mentionsParam(got, 0) || mentionsParam(want, 0) {
					if ck.assocTypesMismatch(got, want) {
						boundMismatch = got
					} else {
						hasAssocMatch = true
					}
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
	if requireBound && !hasTraitBound {
		return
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
	ck.checkBlanketWhereAssocRec(tr, got, pos, 0)
}

func (ck *checker) checkBlanketWhereAssocRec(tr *TraitDef, got *Ty, pos syntax.Pos, depth int) {
	if depth > 6 || tr == nil || got == nil || !got.known() || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
		return
	}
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
	// Collect traits that `selfParam` is bounded by, so `T::Assoc: Bound` can look up `Assoc`.
	var selfTraitBounds []*TraitDef
	for _, wb := range paramBounds(&bi.Item.Generics, selfParam) {
		if wb.Maybe || wb.Trait == nil {
			continue
		}
		var wtr *TraitDef
		ck.quiet(func() { wtr, _ = ck.in.resolvePathIn(wb.Trait, nsType, bi.Mod, nil).(*TraitDef) })
		if wtr == nil {
			continue
		}
		selfTraitBounds = append(selfTraitBounds, wtr)
		ck.assocBindingsExt(wb, wtr, got, pos, bi.Mod, nil)
		ck.checkBlanketWhereAssocRec(wtr, got, pos, depth+1)
	}
	// Check projection where-clauses like `where T::Service: ParticularService`.
	for _, w := range bi.Item.Generics.Where {
		if w.Type == nil {
			continue
		}
		projParam, projAssoc := splitParamProj(w.Type)
		if projParam != selfParam || projAssoc == "" {
			continue
		}
		var assocTy *Ty
		for _, stb := range selfTraitBounds {
			declTr := ck.findAssocDeclTrait(stb, projAssoc)
			if t := ck.lookupConcreteImplAssoc(declTr, got, projAssoc); t != nil {
				assocTy = t
				break
			}
		}
		if assocTy == nil || !assocTy.known() {
			continue
		}
		for _, wb := range w.Bounds {
			if wb.Maybe || wb.Trait == nil {
				continue
			}
			var wtr *TraitDef
			ck.quiet(func() { wtr, _ = ck.in.resolvePathIn(wb.Trait, nsType, bi.Mod, nil).(*TraitDef) })
			if wtr == nil {
				continue
			}
			ck.assocBindingsExt(wb, wtr, assocTy, pos, bi.Mod, nil)
			ck.checkBlanketWhereAssocRec(wtr, assocTy, pos, depth+1)
		}
	}
}

func splitParamProj(t syntax.Type) (string, string) {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil {
		return "", ""
	}
	if pt.Path.QSelf != nil && len(pt.Path.Segments) == 1 {
		return bareParam(pt.Path.QSelf), pt.Path.Segments[0].Name
	}
	if pt.Path.QSelf == nil && len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Args == nil {
		return pt.Path.Segments[0].Name, pt.Path.Segments[1].Name
	}
	return "", ""
}

func (ck *checker) lookupConcreteImplAssoc(declTr *TraitDef, a *Ty, assocName string) *Ty {
	if declTr == nil || a == nil || !a.known() {
		return nil
	}
	var cand *Impl
	for _, im := range declTr.Impls {
		if im.SelfDef == nil {
			return nil
		}
		if im.SelfDef == a.Def {
			if !ck.implSelfMayMatch(im, a) {
				continue
			}
			if cand != nil {
				return nil
			}
			cand = im
		}
	}
	if cand == nil || cand.Item == nil {
		return nil
	}
	var env map[string]*Ty
	if len(cand.Params) > 0 {
		env = ck.matchImplSelfParams(cand, a)
	}
	got := ck.implAssocType(cand, assocName, env, false)
	if got == nil || hasUnsubstitutedImplParam(got, cand, env) {
		return nil
	}
	return got
}

// checkDynSelfAssocs validates a trait object `dyn Obj<U = i32, V = i64>` or
// `dyn Trait<A = A, B = B>` when used to satisfy a bound on `tr`:
//   - supertrait associated-type constraints (`trait Trait: Super<A = Self::B>`)
//   - associated-type bounds (`type U: Is<T = Self::V>`).
func (ck *checker) checkDynSelfAssocs(a *Ty, tr *TraitDef, pos syntax.Pos) {
	if a == nil || a.K != TyDyn || len(a.Assoc) == 0 || tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main || pos.Line == 0 {
		return
	}
	// Only check when `a` actually names `tr` (or a subtrait of `tr`).
	implements := false
	for _, t := range a.Traits {
		if t == tr || ck.inheritsTransitive(t, tr) {
			implements = true
			break
		}
	}
	if !implements {
		return
	}
	for _, t := range ck.allSupertraits(tr) {
		if t.Item == nil || t.Mod == nil || t.Mod.Crate != ck.in.g.main {
			continue
		}
		// 1. Supertrait assoc equality constraints (e.g. `trait Trait: SuperTrait<A = <Self as SuperTrait>::B>`).
		for _, sb := range t.Item.Supertraits {
			if sb.Maybe || sb.Trait == nil || len(sb.Trait.Segments) == 0 {
				continue
			}
			ga := sb.Trait.Segments[len(sb.Trait.Segments)-1].Args
			if ga == nil || ga.Paren {
				continue
			}
			for _, ag := range ga.Args {
				if ag.AssocName == "" || ag.Type == nil {
					continue
				}
				got, ok := a.Assoc[ag.AssocName]
				if !ok || got == nil {
					continue
				}
				want, _ := ck.resolveAssocWantEnv(ag.Type, t.Mod, a.Assoc, nil)
				if want != nil && ck.assocTypesMismatch(got, want) {
					declTr := ck.findAssocDeclTrait(t, ag.AssocName)
					ck.errorf(pos, "E0271", "type mismatch resolving `<%s as %s>::%s == %s`", diagTypeName(a), declTr.Name, ag.AssocName, diagTypeName(want))
				}
			}
		}
		// 2. Associated type bounds declared on `t` (e.g. `type U: Is<T = Self::V>`).
		for _, sub := range t.Item.Items {
			ta, ok := sub.(*syntax.TypeAliasItem)
			if !ok || len(ta.Bounds) == 0 {
				continue
			}
			uTy, ok := a.Assoc[ta.Name]
			if !ok || uTy == nil {
				continue
			}
			for _, b := range ta.Bounds {
				if b.Maybe || b.Trait == nil {
					continue
				}
				var btr *TraitDef
				ck.quiet(func() { btr, _ = ck.in.resolvePathIn(b.Trait, nsType, t.Mod, nil).(*TraitDef) })
				if btr != nil {
					ck.assocBindingsExt(b, btr, uTy, pos, t.Mod, a.Assoc)
				}
			}
		}
	}
}

// checkAdtAssocBounds checks associated-type bounds on a user struct/enum
// instantiated with explicit type arguments (e.g. `Fail::<i32, u32>::C` where
// `struct Fail<T: Proj<Assoc = U>, U>`).
func (ck *checker) checkAdtAssocBounds(d *TypeDef, ga *syntax.GenericArgs, pos syntax.Pos) {
	if d == nil || d.Mod == nil || d.Mod.Crate != ck.in.g.main || ga == nil || ga.Paren || pos.Line == 0 {
		return
	}
	g := adtGenerics(d)
	if g == nil {
		return
	}
	var args []syntax.Type
	for _, a := range ga.Args {
		if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
			args = append(args, a.Type)
		}
	}
	if len(args) == 0 {
		return
	}
	paramEnv := map[string]*Ty{}
	k := 0
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			continue
		}
		if k >= len(args) {
			break
		}
		at := args[k]
		k++
		if p.Kind == syntax.TypeParam {
			paramEnv[p.Name] = ck.resolve(at)
		}
	}
	for _, p := range g.Params {
		if p.Kind != syntax.TypeParam {
			continue
		}
		argTy := paramEnv[p.Name]
		if argTy == nil {
			continue
		}
		for _, b := range paramBounds(g, p.Name) {
			if b.Maybe || b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			bga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
			if bga == nil || bga.Paren {
				continue
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, d.Mod, nil).(*TraitDef) })
			if tr != nil {
				ck.assocBindingsEnv(b, tr, argTy, pos, d.Mod, nil, paramEnv)
			}
		}
	}
}

// checkValuePathAdtAssoc checks prefix type segments with turbofish in value
// paths (e.g. `Fail::<i32, u32>::C`).
func (ck *checker) checkValuePathAdtAssoc(p *syntax.Path) {
	if ck.noWF || p == nil || p.QSelf != nil || len(p.Segments) < 2 {
		return
	}
	for i := 0; i < len(p.Segments)-1; i++ {
		if p.Segments[i].Args == nil || p.Segments[i].Args.Paren {
			continue
		}
		prefix := &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: p.Segments[:i+1]}
		var d *TypeDef
		ck.quiet(func() { d, _ = ck.in.resolvePathIn(prefix, nsType, ck.mod, nil).(*TypeDef) })
		if d != nil {
			ck.checkAdtAssocBounds(d, p.Segments[i].Args, p.Pos)
		}
	}
}

// checkQSelfImplWhereAssoc checks concrete where-clause associated-type bounds
// on the selected impl when calling `<SelfTy as Trait>::method(...)`
// (e.g. `impl Visit for () where (): Array<Element = &'a ()>`).
func (ck *checker) checkQSelfImplWhereAssoc(p *syntax.Path, pos syntax.Pos) {
	if p == nil || p.QSelf == nil || p.QTrait == nil || pos.Line == 0 {
		return
	}
	selfTy := ck.resolve(p.QSelf)
	if selfTy == nil || !selfTy.known() || mentionsParam(selfTy, 0) {
		return
	}
	var tr *TraitDef
	ck.quiet(func() { tr, _ = ck.in.resolvePathIn(p.QTrait, nsType, ck.mod, nil).(*TraitDef) })
	if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
		return
	}
	var cand *Impl
	for _, im := range tr.Impls {
		if im.SelfDef == nil {
			return
		}
		if im.SelfDef == selfTy.Def {
			if !ck.implSelfMayMatch(im, selfTy) {
				continue
			}
			if cand != nil {
				return
			}
			cand = im
		}
	}
	if cand == nil || cand.Item == nil {
		return
	}
	for _, w := range cand.Item.Generics.Where {
		if w.Type == nil {
			continue
		}
		var wTy *Ty
		ck.quiet(func() { wTy = ck.in.resolveTyIn(w.Type, cand.Mod, nil, nil) })
		if wTy == nil || !wTy.known() || mentionsParam(wTy, 0) {
			continue
		}
		for _, wb := range w.Bounds {
			if wb.Maybe || wb.Trait == nil {
				continue
			}
			var wtr *TraitDef
			ck.quiet(func() { wtr, _ = ck.in.resolvePathIn(wb.Trait, nsType, cand.Mod, nil).(*TraitDef) })
			if wtr != nil {
				ck.assocBindingsExt(wb, wtr, wTy, pos, cand.Mod, nil)
			}
		}
	}
}

// checkCallWhereAssoc checks where-clauses on projections (`F::Output: Tr<Item = ()>`)
// and compound types (`ALayer<C>: ParticularServiceLayer<C>`) at a generic call site.
func (ck *checker) checkCallWhereAssoc(fd *FnDef, site syntax.Expr, bound map[string]*Ty, at map[string]syntax.Pos, litArg map[string]*syntax.ClosureExpr) {
	sig := &fd.Item.Sig
	for _, w := range sig.Generics.Where {
		if w.Type == nil {
			continue
		}
		if bareParam(w.Type) != "" {
			continue // handled in main argBounds loop
		}
		// 1. Projection `F::Output: ...` where F is a bound Fn/FnMut/FnOnce param.
		if pName, pAssoc := splitParamProj(w.Type); pName != "" && pAssoc == "Output" {
			if _, ok := bound[pName]; ok {
				var outTy *Ty
				// First try F's Fn*/FnMut/FnOnce bound output type.
				for _, fb := range paramBounds(&sig.Generics, pName) {
					if fb.Trait == nil || len(fb.Trait.Segments) == 0 {
						continue
					}
					ga := fb.Trait.Segments[len(fb.Trait.Segments)-1].Args
					if ga != nil && ga.Paren && ga.Output != nil {
						ck.quiet(func() { outTy = ck.in.resolveTyIn(ga.Output, fd.Mod, bound, nil) })
						break
					}
				}
				if outTy != nil && outTy.known() {
					pos := at[pName]
					if cl := litArg[pName]; cl != nil {
						body := cl.Body
						if be, ok := body.(*syntax.BlockExpr); ok {
							if tail := blockTail(be); tail != nil {
								body = tail
							}
						}
						if bp := startPos(body); bp.Line > 0 {
							pos = bp
						}
					}
					for _, wb := range w.Bounds {
						if wb.Maybe || wb.Trait == nil {
							continue
						}
						var wtr *TraitDef
						ck.quiet(func() { wtr, _ = ck.in.resolvePathIn(wb.Trait, nsType, fd.Mod, nil).(*TraitDef) })
						if wtr != nil {
							ck.assocBindingsEnv(wb, wtr, outTy, pos, fd.Mod, nil, bound)
						}
					}
				}
				continue
			}
		}
		// 2. Compound type like `ALayer<C>: ParticularServiceLayer<C>`.
		var wTy *Ty
		ck.quiet(func() { wTy = ck.in.resolveTyIn(w.Type, fd.Mod, bound, nil) })
		if wTy == nil || !wTy.known() || mentionsParam(wTy, 0) {
			continue
		}
		pos := startPos(site)
		for _, wb := range w.Bounds {
			if wb.Maybe || wb.Trait == nil {
				continue
			}
			var wtr *TraitDef
			ck.quiet(func() { wtr, _ = ck.in.resolvePathIn(wb.Trait, nsType, fd.Mod, nil).(*TraitDef) })
			if wtr == nil {
				continue
			}
			ck.assocBindingsEnv(wb, wtr, wTy, pos, fd.Mod, nil, bound)
			if wtr.Mod != nil && wtr.Mod.Crate == ck.in.g.main {
				ck.checkBlanketWhereAssocRec(wtr, wTy, pos, 0)
			}
		}
	}
}

// unwrapTypeAlias follows user/std type aliases on a syntax.Type.
func (ck *checker) unwrapTypeAlias(t syntax.Type, m *Module) (syntax.Type, *Module) {
	for range 8 {
		t = unparenType(t)
		pt, ok := t.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil {
			break
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, m, nil) })
		ta, ok := ent.(*TypeAlias)
		if !ok || ta.Item == nil || ta.Item.Type == nil || len(ta.Item.Generics.Params) > 0 {
			break
		}
		t, m = ta.Item.Type, ta.Mod
	}
	return t, m
}

// fnItemRetMismatch reports E0271 when a function item `fnExpr` returning an
// opaque type (`async fn` or `-> impl Trait`) is coerced to a `Fn`/`FnMut`/`FnOnce`
// bound expecting a concrete non-opaque return type `wantRet`.
func (ck *checker) fnItemRetMismatch(fnExpr syntax.Expr, wantRet syntax.Type, wantMod *Module, pos syntax.Pos) {
	if fnExpr == nil || wantRet == nil || pos.Line == 0 {
		return
	}
	pe, ok := unparenExpr(fnExpr).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil {
		return
	}
	if len(pe.Path.Segments) == 1 && !pe.Path.Global && ck.hasVar(pe.Path.Segments[0].Name) {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd.Item == nil {
		return
	}
	var opaqueDesc string
	if fd.Item.Sig.Async {
		opaqueDesc = "impl Future"
	} else if _, isImpl := unparenType(fd.Item.Sig.Ret).(*syntax.ImplTraitType); isImpl {
		opaqueDesc = "impl Trait"
	} else {
		return
	}
	wantRet, wantMod = ck.unwrapTypeAlias(wantRet, wantMod)
	// Concrete nominal/primitive/ref/tuple return type cannot match opaque Future / impl Trait.
	var wt *Ty
	ck.quiet(func() { wt = ck.in.resolveTyIn(wantRet, wantMod, nil, nil) })
	if wt != nil && wt.known() && wt.K == TyDef && !mentionsParam(wt, 0) {
		ck.errorf(pos, "E0271", "expected `%s` to return `%s`, but it returns `%s`", fd.Name, diagTypeName(wt), opaqueDesc)
		return
	}
	// Even if inner args didn't fully resolve (e.g. `Pin<Box<dyn Future<...>>>`),
	// a concrete std wrapper path (`Pin`, `Box`, `Vec`, `String`, `Option`, `Result`)
	// cannot match an opaque `async fn` / `-> impl Trait` return type.
	if pt, ok := unparenType(wantRet).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) > 0 {
		head := pt.Path.Segments[len(pt.Path.Segments)-1].Name
		switch head {
		case "Pin", "Box", "String", "Vec", "Option", "Result":
			ck.errorf(pos, "E0271", "expected `%s` to return `%s`, but it returns `%s`", fd.Name, head, opaqueDesc)
		}
	}
}

// checkBoxDynFnRet checks `Box::new(fn_item)` coerced to `Box<dyn Fn*(...) -> Ret>`
// (possibly behind a type alias) for opaque return type mismatches (E0271).
func (ck *checker) checkBoxDynFnRet(targetTy syntax.Type, expr syntax.Expr) {
	if targetTy == nil || expr == nil {
		return
	}
	arg, ok := boxNewArg(unparenExpr(expr))
	if !ok {
		return
	}
	t, m := ck.unwrapTypeAlias(targetTy, ck.mod)
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 || pt.Path.Segments[len(pt.Path.Segments)-1].Name != "Box" {
		return
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	if ga == nil || ga.Paren || len(ga.Args) != 1 || ga.Args[0].Type == nil {
		return
	}
	dt, ok := unparenType(ga.Args[0].Type).(*syntax.DynTraitType)
	if !ok {
		return
	}
	for _, b := range dt.Bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		seg := b.Trait.Segments[len(b.Trait.Segments)-1]
		if fnTraitNames[seg.Name] && seg.Args != nil && seg.Args.Paren && seg.Args.Output != nil {
			ck.fnItemRetMismatch(arg, seg.Args.Output, m, startPos(expr))
		}
	}
}

// checkStructFnFields checks struct literal fields `S { callback }` where the
// struct parameter `F` has a `Fn`/`FnMut`/`FnOnce(...) -> Ret` bound against
// an `async fn` or `-> impl Trait` function item (E0271).
func (ck *checker) checkStructFnFields(def *TypeDef, e *syntax.StructExpr) {
	if def == nil || def.Mod == nil || def.Mod.Crate != ck.in.g.main || def.Item == nil {
		return
	}
	si, ok := def.Item.(*syntax.StructItem)
	if !ok || len(si.Generics.Params) == 0 {
		return
	}
	fieldParam := map[string]string{}
	for _, f := range si.Fields {
		if p := bareParam(f.Type); p != "" && isTypeParam(&si.Generics, p) {
			fieldParam[f.Name] = p
		}
	}
	if len(fieldParam) == 0 {
		return
	}
	for _, fi := range e.Fields {
		pName, ok := fieldParam[fi.Name]
		if !ok || fi.Value == nil {
			continue
		}
		for _, b := range paramBounds(&si.Generics, pName) {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			seg := b.Trait.Segments[len(b.Trait.Segments)-1]
			if fnTraitNames[seg.Name] && seg.Args != nil && seg.Args.Paren && seg.Args.Output != nil {
				ck.fnItemRetMismatch(fi.Value, seg.Args.Output, def.Mod, startPos(fi.Value))
			}
		}
	}
}

// checkMethodClosureNeverRet reports E0271 when a closure with an explicit `-> !`
// return annotation is passed to `Result::or_else`, `Result::and_then`,
// `Option::or_else`, or `Option::and_then`.
func (ck *checker) checkMethodClosureNeverRet(e *syntax.MethodCallExpr, recv *Ty) {
	if (e.Method != "or_else" && e.Method != "and_then") || len(e.Args) != 1 || ck.in.g.userMethods[e.Method] {
		return
	}
	base := derefBase(recv)
	if !base.known() {
		base = derefBase(ck.fnCallBoundOutput(e.Recv))
	}
	if !base.known() || (base.Def != resultDef && base.Def != optionDef) {
		return
	}
	cl, _ := ck.closureOf(e.Args[0])
	if cl == nil || cl.Ret == nil {
		return
	}
	if _, isNever := unparenType(cl.Ret).(*syntax.NeverType); isNever {
		wantName := "Result<_, _>"
		if base.Def == optionDef {
			wantName = "Option<_>"
		}
		pos := typePos(cl.Ret)
		if pos.Line == 0 {
			pos = cl.Pos
		}
		ck.errorf(pos, "E0271", "expected closure to return `%s`, but it returns `!`", wantName)
	}
}

// fnCallBoundOutput returns the output type of a call `f(...)` when `f` is a
// local whose type is a type parameter bounded by `Fn`/`FnMut`/`FnOnce(...) -> Ret`.
func (ck *checker) fnCallBoundOutput(e syntax.Expr) *Ty {
	call, ok := unparenExpr(e).(*syntax.CallExpr)
	if !ok {
		return nil
	}
	ft := ck.exprTys[call.Fn]
	if ft == nil {
		if i := ck.varIdx(call.Fn); i >= 0 {
			ft = ck.vars[i].ty
		}
	}
	if ft == nil || ft.K != TyParam {
		return nil
	}
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, ft.Name) {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			seg := b.Trait.Segments[len(b.Trait.Segments)-1]
			if fnTraitNames[seg.Name] && seg.Args != nil && seg.Args.Paren && seg.Args.Output != nil {
				var out *Ty
				ck.quiet(func() { out = ck.resolve(seg.Args.Output) })
				if out != nil && out.known() {
					return out
				}
			}
		}
	}
	return nil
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
