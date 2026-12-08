package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Coherence (E0119): two impls of one trait whose self types and trait
// arguments unify would both apply to some type, unless a bound of one of
// them cannot hold there. As in rustc's coherence:
//   - a bound with an uncovered parameter or unnormalizable projection
//     (peeling #[fundamental] wrappers &, &mut, Box, Pin) may be satisfied by
//     a downstream crate;
//   - a foreign (std) trait bound with no uncovered local type may be
//     satisfied by an upstream crate;
//   - a std auto trait bound on a non-dyn type always holds in stable
//     coherence;
//   - a bound on a concrete local type holds only if this crate implements
//     it (including #[derive]) or a recursive bound lookup cycles.
// Pairs whose types or bounds this check cannot decide are not judged.

// coherenceFeatures are crate features that change overlap rules.
var coherenceFeatures = map[string]bool{
	"specialization": true, "min_specialization": true, "marker_trait_attr": true,
	"negative_impls": true, "with_negative_coherence": true, "rustc_attrs": true,
	"auto_traits": true,
}

// coherenceProjDef tags an unnormalized associated-type projection inside
// coherence: Ty{K: TyDef, Def: coherenceProjDef, Name: assoc, Traits: [tr],
// Args: [base, gatArgs...]}.
var coherenceProjDef = &TypeDef{Name: "<proj>"}

// stdAutoTraits are std's built-in auto traits. Without
// #![feature(with_negative_coherence)] / negative_impls, any non-dyn type
// may satisfy them in coherence (negative impls on foreign fields are not
// treated as disjoint).
var stdAutoTraits = map[string]bool{
	"Send": true, "Sync": true, "Unpin": true, "UnwindSafe": true, "RefUnwindSafe": true,
}

// nonUpstreamStdTraits are compiler-special std traits that upstream crates
// cannot arbitrarily add impls of for existing foreign types.
var nonUpstreamStdTraits = map[string]bool{
	"Sized": true, "MetaSized": true, "PointeeSized": true,
	"Fn": true, "FnMut": true, "FnOnce": true,
	"AsyncFn": true, "AsyncFnMut": true, "AsyncFnOnce": true,
	"Unsize": true, "CoerceUnsized": true, "Tuple": true, "Destruct": true, "FnPtr": true,
}

// stdSizedTraits are std traits whose `Self: Sized` superbound prevents
// unsized types (`str`, `[T]`, `dyn Trait`) from ever implementing them.
var stdSizedTraits = map[string]bool{
	"Copy": true, "Clone": true, "Default": true, "From": true, "Into": true,
	"TryFrom": true, "TryInto": true, "FromStr": true, "FromIterator": true, "Sized": true,
}

type resolvedImpl struct {
	self   *Ty
	targs  []*Ty
	ok     bool
	env    map[string]*Ty
	bounds []implBound
}

type implBound struct {
	subject *Ty
	trait   *TraitDef
	args    []*Ty
	assocs  []boundAssoc
	hrtb    bool // bound or where-clause has a `for<'a>` binder
}

type boundAssoc struct {
	name string
	ty   *Ty
}

type projEq struct {
	a, b *Ty
}

type unifyState struct {
	s         map[string]*Ty
	projEqs   []projEq
	nextFresh int
}

func (us *unifyState) freshVar() *Ty {
	us.nextFresh++
	return &Ty{K: TyParam, Name: "\x00f" + itoa(us.nextFresh) + ":?"}
}

func (ck *checker) coherence(crateAttrs []syntax.Attr) {
	for _, a := range crateAttrs {
		if a.Path != "feature" {
			continue
		}
		for _, t := range a.Tokens {
			if t.Kind == syntax.Ident && coherenceFeatures[t.Text] {
				return
			}
		}
	}
	impls := ck.in.g.userImpls
	res := make([]resolvedImpl, len(impls))
	for i, im := range impls {
		res[i] = ck.resolveImplForCoherence(im, "\x00"+itoa(i)+":")
	}

	// Check duplicate #[derive(...)] and #[derive(...)] vs explicit impls.
	ck.checkDeriveCoherence(impls, res)

	for j, b := range impls {
		if !res[j].ok {
			continue
		}
		if b.Mod != nil && b.Mod.Crate != ck.in.g.main {
			continue
		}
		if tr := b.Trait; tr.Mod != nil && tr.Mod.Crate == ck.in.g.std {
			if ck.conflictsWithStdBlanket(b, res[j], impls, res) {
				continue
			}
		}
		for i := 0; i < j; i++ {
			a := impls[i]
			if !res[i].ok || a.Trait != b.Trait || len(res[i].targs) != len(res[j].targs) {
				continue
			}
			if ck.implsOverlap(res[i], res[j], impls, res) {
				if isUnifyVar(res[j].self) {
					ck.errorf(b.Item.Pos, "E0119", "conflicting implementations of trait `%s`", b.Trait.Name)
				} else {
					ck.errorf(b.Item.Pos, "E0119", "conflicting implementations of trait `%s` for type `%s`", b.Trait.Name, coherenceName(res[j].self))
				}
				break
			}
		}
	}
}

// conflictsWithStdBlanket reports whether user impl b conflicts with one of
// core/std's blanket impls (From<T> for T, Into<U> for T, DerefMut for Pin<P>).
func (ck *checker) conflictsWithStdBlanket(b *Impl, r resolvedImpl, impls []*Impl, res []resolvedImpl) bool {
	tr := b.Trait
	switch tr.Name {
	case "From":
		if len(r.targs) == 1 {
			us := &unifyState{s: map[string]*Ty{}}
			if ck.unifyTys(r.self, r.targs[0], us) && ck.finishCoherence(r, resolvedImpl{}, us, impls, res) {
				ck.errorf(b.Item.Pos, "E0119", "conflicting implementations of trait `From<%s>` for type `%s`", coherenceName(r.targs[0]), coherenceName(r.self))
				return true
			}
		}
	case "Into":
		if len(r.targs) == 1 && isUnifyVar(r.targs[0]) && !paramBounded(r, r.targs[0]) {
			ck.errorf(b.Item.Pos, "E0119", "conflicting implementations of trait `Into<_>` for type `%s`", coherenceName(r.self))
			return true
		}
	case "DerefMut":
		// core has `impl<Ptr: Deref> DerefMut for Pin<Ptr> where PinHelper<Ptr>: PinDerefMutHelper`.
		// Because PinHelper is not fundamental, any Pin<Ptr> whose Ptr implements
		// (or may implement) Deref conflicts with core's impl.
		if r.self.K == TyDef && isPinDef(r.self.Def, ck.in.g.std) && len(r.self.Args) == 1 {
			ptr := r.self.Args[0]
			if derefTr := ck.stdTrait("ops", "Deref"); derefTr != nil && ck.ptrMayDeref(ptr, impls, res) {
				ck.errorf(b.Item.Pos, "E0119", "conflicting implementations of trait `DerefMut` for type `%s`", coherenceName(r.self))
				return true
			}
		}
	}
	return false
}

// ptrMayDeref reports whether ptr is a known Deref pointer (&T, &mut T, Box<T>,
// Pin<...>, unify var) or implements Deref in this crate.
func (ck *checker) ptrMayDeref(ptr *Ty, impls []*Impl, res []resolvedImpl) bool {
	if ptr == nil {
		return false
	}
	if isUnifyVar(ptr) || isProj(ptr) {
		return true
	}
	if ptr.K == TyDef {
		if ptr.Def == refDef || ptr.Def == boxDef || isPinDef(ptr.Def, ck.in.g.std) {
			return true
		}
	}
	derefTr := ck.stdTrait("ops", "Deref")
	if derefTr == nil {
		return false
	}
	us := &unifyState{s: map[string]*Ty{}}
	return ck.boundMayHold(implBound{subject: ptr, trait: derefTr}, us, impls, res, 0)
}

// checkDeriveCoherence checks duplicate std #[derive(...)] attributes on ADTs
// and conflicts between std #[derive(...)] and explicit user trait impls.
func (ck *checker) checkDeriveCoherence(impls []*Impl, res []resolvedImpl) {
	seenDef := map[*TypeDef]bool{}
	for dIdx, def := range ck.derivedDefs {
		if def == nil || seenDef[def] || def.Item == nil {
			continue
		}
		seenDef[def] = true
		attrs := itemAttrs(def.Item)
		var g *syntax.Generics
		switch it := def.Item.(type) {
		case *syntax.StructItem:
			g = &it.Generics
		case *syntax.EnumItem:
			g = &it.Generics
		default:
			continue
		}
		seenDerive := map[string]bool{}
		type deriveEntry struct {
			name string
			pos  syntax.Pos
		}
		var entries []deriveEntry
		for _, a := range attrs {
			if a.Path != "derive" {
				continue
			}
			_, list, isList, _, _ := attrForm(a.Tokens)
			if !isList {
				continue
			}
			for _, h := range list {
				name, pos := ck.stdDeriveEntry(h)
				if name == "" {
					continue
				}
				if seenDerive[name] {
					ck.errorf(pos, "E0119", "conflicting implementations of trait `%s` for type `%s`", name, deriveTypeName(def))
					continue
				}
				seenDerive[name] = true
				entries = append(entries, deriveEntry{name, pos})
			}
		}
		for eIdx, e := range entries {
			tr := ck.stdTrait(deriveTraitMods[e.name], e.name)
			if tr == nil {
				continue
			}
			dr := ck.deriveResolvedImpl(def, g, tr, "\x00d"+itoa(dIdx)+"_"+itoa(eIdx)+":")
			for i, im := range impls {
				if !res[i].ok || im.Trait != tr || len(res[i].targs) != len(dr.targs) {
					continue
				}
				if ck.implsOverlap(dr, res[i], impls, res) {
					ck.errorf(e.pos, "E0119", "conflicting implementations of trait `%s` for type `%s`", tr.Name, coherenceName(dr.self))
					break
				}
			}
		}
	}
}

func (ck *checker) stdDeriveEntry(h []syntax.Token) (string, syntax.Pos) {
	if len(h) == 1 && h[0].Kind == syntax.Ident && !h[0].Raw {
		name := h[0].Text
		if deriveTraitMods[name] != "" && !ck.importsName(name) {
			return name, h[0].Pos
		}
		return "", syntax.Pos{}
	}
	// Qualified `std::...::Trait` or `core::...::Trait` (with optional leading `::`).
	i := 0
	if len(h) > 0 && h[0].Kind == syntax.Punct && h[0].Text == "::" {
		i = 1
	}
	if i >= len(h) || h[i].Kind != syntax.Ident || (h[i].Text != "std" && h[i].Text != "core") {
		return "", syntax.Pos{}
	}
	last := h[len(h)-1]
	if last.Kind == syntax.Ident && !last.Raw && deriveTraitMods[last.Text] != "" {
		return last.Text, h[0].Pos
	}
	return "", syntax.Pos{}
}

func deriveTypeName(def *TypeDef) string {
	if len(def.Generics) == 0 {
		return def.Name
	}
	parts := make([]string, len(def.Generics))
	for i := range parts {
		parts[i] = "_"
	}
	return def.Name + "<" + strings.Join(parts, ", ") + ">"
}

func (ck *checker) deriveResolvedImpl(def *TypeDef, g *syntax.Generics, tr *TraitDef, tag string) resolvedImpl {
	env := map[string]*Ty{}
	var args []*Ty
	var bounds []implBound
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			continue
		}
		mark := ""
		if maybeUnsizedParam(*g, p.Name) {
			mark = "?"
		}
		v := &Ty{K: TyParam, Name: tag + mark + p.Name}
		env[p.Name] = v
		args = append(args, v)
		if p.Kind == syntax.TypeParam {
			var bargs []*Ty
			if tr.Name == "PartialEq" || tr.Name == "PartialOrd" {
				bargs = []*Ty{v}
			}
			bounds = append(bounds, implBound{subject: v, trait: tr, args: bargs})
		}
	}
	self := &Ty{K: TyDef, Def: def, Args: args}
	var targs []*Ty
	if tr.Name == "PartialEq" || tr.Name == "PartialOrd" {
		targs = []*Ty{self}
	}
	return resolvedImpl{self: self, targs: targs, ok: true, env: env, bounds: bounds}
}

// implsOverlap reports whether two resolved impls of the same trait overlap.
func (ck *checker) implsOverlap(a, b resolvedImpl, impls []*Impl, res []resolvedImpl) bool {
	us := &unifyState{s: map[string]*Ty{}}
	if !ck.unifyTys(a.self, b.self, us) {
		return false
	}
	for k := range a.targs {
		if !ck.unifyTys(a.targs[k], b.targs[k], us) {
			return false
		}
	}
	return ck.finishCoherence(a, b, us, impls, res)
}

// applyAssocBounds normalizes concrete-subject assoc-type equalities from
// bounds (e.g., `(): Mirror<Assoc = T>` binds `T = ()`) into us.
func (ck *checker) applyAssocBounds(bounds []implBound, us *unifyState, impls []*Impl, res []resolvedImpl, depth int) bool {
	if depth > 6 {
		return true
	}
	for _, bd := range bounds {
		if len(bd.assocs) == 0 {
			continue
		}
		subj := ck.normalizeCoherenceTy(bd.subject, us.s, impls, res, depth)
		if isUnifyVar(subj) || isProj(subj) || hasUnifyVar(subj, us.s, 0) {
			continue
		}
		args := make([]*Ty, len(bd.args))
		concreteArgs := true
		for i, ga := range bd.args {
			args[i] = ck.normalizeCoherenceTy(ga, us.s, impls, res, depth)
			if hasUnifyVar(args[i], us.s, 0) {
				concreteArgs = false
			}
		}
		if !concreteArgs {
			continue
		}
		for _, as := range bd.assocs {
			if norm, ok := ck.normalizeAssocFor(subj, bd.trait, args, as.name, nil, impls, res, depth); ok {
				rhs := ck.normalizeCoherenceTy(as.ty, us.s, impls, res, depth)
				if !ck.unifyTys(norm, rhs, us) {
					return false
				}
			}
		}
	}
	return true
}

// finishCoherence resolves assoc-type equalities, normalizes deferred
// projection equations, and checks that all bounds of a and b may hold.
func (ck *checker) finishCoherence(a, b resolvedImpl, us *unifyState, impls []*Impl, res []resolvedImpl) bool {
	// Fixpoint over assoc-bound normalizations and deferred projection equations.
	for pass := 0; pass < 8; pass++ {
		beforeS := len(us.s)
		if !ck.applyAssocBounds(a.bounds, us, impls, res, 0) || !ck.applyAssocBounds(b.bounds, us, impls, res, 0) {
			return false
		}
		if len(us.projEqs) > 0 {
			eqs := us.projEqs
			us.projEqs = nil
			for _, eq := range eqs {
				na := ck.normalizeCoherenceTy(eq.a, us.s, impls, res, 0)
				nb := ck.normalizeCoherenceTy(eq.b, us.s, impls, res, 0)
				if isProj(na) || isProj(nb) {
					us.projEqs = append(us.projEqs, projEq{na, nb})
					continue
				}
				if !ck.unifyTys(na, nb, us) {
					return false
				}
			}
		}
		if len(us.s) == beforeS {
			break
		}
	}

	// Verify all bounds of both impls may hold under the unified substitution.
	for _, bd := range a.bounds {
		if !ck.boundMayHold(bd, us, impls, res, 0) {
			return false
		}
	}
	for _, bd := range b.bounds {
		if !ck.boundMayHold(bd, us, impls, res, 0) {
			return false
		}
	}
	return true
}

// boundMayHold reports whether trait bound bd may hold under substitution us.
func (ck *checker) boundMayHold(bd implBound, us *unifyState, impls []*Impl, res []resolvedImpl, depth int) bool {
	if bd.trait == nil {
		return false
	}
	subj := ck.normalizeCoherenceTy(bd.subject, us.s, impls, res, 0)
	args := make([]*Ty, len(bd.args))
	for i, a := range bd.args {
		args[i] = ck.normalizeCoherenceTy(a, us.s, impls, res, 0)
	}

	std := ck.in.g.std
	main := ck.in.g.main

	// 1. Check assoc-type equalities when subject is concrete and normalizes
	// uniquely (e.g. `str: ToOwned<Owned = i8>` vs `impl ToOwned for str`).
	if len(bd.assocs) > 0 && !hasUnifyVar(subj, us.s, 0) && !isProj(subj) {
		for _, as := range bd.assocs {
			if norm, ok := ck.normalizeAssocFor(subj, bd.trait, args, as.name, nil, impls, res, 0); ok {
				rhs := ck.normalizeCoherenceTy(as.ty, us.s, impls, res, 0)
				cp := cloneUnifyState(us)
				if !ck.unifyTys(norm, rhs, cp) {
					return false
				}
			}
		}
	}

	// 2. Supertrait knowability: if `subj: bd.trait<args...>` has a supertrait
	// `subj: Super<supArgs...>` that certainly cannot hold, then bd cannot hold
	// even if one of bd's own args is a type parameter (e.g. `(): Sub<T>`
	// where `trait Sub<T>: Super`).
	if depth < 5 && bd.trait.Item != nil && len(bd.trait.Item.Supertraits) > 0 && !hasUncoveredUnifyOrProj(subj, std) {
		for _, sb := range ck.supertraitBounds(bd.trait, subj, args) {
			if !ck.boundMayHold(sb, us, impls, res, depth+1) {
				return false
			}
		}
	}

	// 3. Uncovered type parameter or unnormalizable projection in Self or any
	// trait input argument (after peeling #[fundamental] wrappers): a downstream
	// crate may provide an impl.
	if hasUncoveredUnifyOrProj(subj, std) {
		return true
	}
	for _, a := range args {
		if hasUncoveredUnifyOrProj(a, std) {
			return true
		}
	}

	// 4. Std auto traits (`Send`, `Sync`, `Unpin`, `UnwindSafe`, `RefUnwindSafe`):
	// on `dyn Trait`, holds iff the trait object lists it; on any other type
	// without an explicit impl of that auto trait in this crate, stable
	// coherence assumes it may hold.
	if bd.trait.Mod != nil && bd.trait.Mod.Crate == std && stdAutoTraits[bd.trait.Name] {
		if subj.K == TyDyn {
			for _, t := range subj.Traits {
				if t == bd.trait {
					return true
				}
			}
			return false
		}
		if subj.K != TyDef || !hasExplicitImplForDef(impls, bd.trait, subj.Def) {
			return true
		}
	}

	// 5. Foreign (std) trait with no uncovered local type in Self or trait
	// input arguments: an upstream crate may add an impl in the future.
	if bd.trait.Mod != nil && bd.trait.Mod.Crate == std && !nonUpstreamStdTraits[bd.trait.Name] {
		if !(unsizedTy(subj) && stdSizedTraits[bd.trait.Name]) {
			localUncovered := hasUncoveredLocal(subj, std, main)
			for _, a := range args {
				if hasUncoveredLocal(a, std, main) {
					localUncovered = true
					break
				}
			}
			if !localUncovered {
				return true
			}
		}
	}

	// 6. Local / derived impls in this crate (with recursion depth cap for
	// coherence cycle ambiguity).
	if depth >= 5 {
		return hasUnifyVar(subj, us.s, 0) || hasProj(subj)
	}

	// Higher-ranked bounds (`for<'a> ...`) on concrete types need leak-check
	// lifetime verification that we don't model against local impls.
	if bd.hrtb {
		return false
	}

	// 5a. Std trait derived on a main-crate ADT.
	if bd.trait.Mod != nil && bd.trait.Mod.Crate == std && subj.K == TyDef && subj.Def != nil &&
		subj.Def.Mod != nil && subj.Def.Mod.Crate == main && subj.Def.Derives[bd.trait.Name] {
		argsOK := true
		if (bd.trait.Name == "PartialEq" || bd.trait.Name == "PartialOrd") && len(args) == 1 {
			cp := cloneUnifyState(us)
			argsOK = ck.unifyTys(subj, args[0], cp)
		}
		if argsOK {
			allHold := true
			for _, a := range subj.Args {
				if a.Const != nil {
					continue
				}
				var bargs []*Ty
				if bd.trait.Name == "PartialEq" || bd.trait.Name == "PartialOrd" {
					bargs = []*Ty{a}
				}
				if !ck.boundMayHold(implBound{subject: a, trait: bd.trait, args: bargs}, us, impls, res, depth+1) {
					allHold = false
					break
				}
			}
			if allHold {
				return true
			}
		}
	}

	// 5b. Matching explicit impls of bd.trait in this crate.
	for i, im := range impls {
		if im.Trait != bd.trait || !res[i].ok || len(res[i].targs) != len(args) {
			continue
		}
		// Freshen the candidate impl's variables so nested checks don't collide.
		freshened := freshenResolved(res[i], "\x00q"+itoa(depth)+"_"+itoa(i)+":")
		cp := cloneUnifyState(us)
		if !ck.unifyTys(subj, freshened.self, cp) {
			continue
		}
		match := true
		for k := range args {
			if !ck.unifyTys(args[k], freshened.targs[k], cp) {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		// Check assoc equalities against this impl if any.
		if len(bd.assocs) > 0 {
			assocOK := true
			for _, as := range bd.assocs {
				if defTy, ok := ck.coherenceImplAssoc(im, freshened, as.name, nil, cp.s); ok {
					defTy = ck.normalizeCoherenceTy(defTy, cp.s, impls, res, depth+1)
					rhs := ck.normalizeCoherenceTy(as.ty, cp.s, impls, res, depth+1)
					if !ck.unifyTys(defTy, rhs, cp) {
						assocOK = false
						break
					}
				}
			}
			if !assocOK {
				continue
			}
		}
		// Propagate concrete-subject assoc-type equalities from the candidate
		// impl's own bounds (e.g. `V: Mirror<Image = L>, L: Mirror<Image = U>`).
		assocPropOK := true
		for pass := 0; pass < 6; pass++ {
			beforeS := len(cp.s)
			if !ck.applyAssocBounds(freshened.bounds, cp, impls, res, depth+1) {
				assocPropOK = false
				break
			}
			if len(cp.s) == beforeS {
				break
			}
		}
		if !assocPropOK {
			continue
		}
		// Recursively check the matching impl's bounds.
		boundsOK := true
		for _, sub := range freshened.bounds {
			if !ck.boundMayHold(sub, cp, impls, res, depth+1) {
				boundsOK = false
				break
			}
		}
		if boundsOK {
			return true
		}
	}

	return false
}

// supertraitBounds resolves the direct supertrait bounds of tr instantiated
// with self and trait args.
func (ck *checker) supertraitBounds(tr *TraitDef, self *Ty, args []*Ty) []implBound {
	if tr == nil || tr.Item == nil {
		return nil
	}
	env := map[string]*Ty{}
	ai := 0
	for _, p := range tr.Item.Generics.Params {
		if p.Kind == syntax.LifetimeParam {
			continue
		}
		if ai < len(args) {
			env[p.Name] = args[ai]
		}
		ai++
	}
	var out []implBound
	for _, b := range tr.Item.Supertraits {
		if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Name == "Sized" && last.Args == nil {
			continue
		}
		var sup *TraitDef
		if !ck.quietOK(func() { sup, _ = ck.in.resolvePathIn(b.Trait, nsType, tr.Mod, nil).(*TraitDef) }) || sup == nil || sup == tr {
			continue
		}
		var explicit []syntax.GenericArg
		if last.Args != nil {
			if last.Args.Paren {
				continue
			}
			for _, ga := range last.Args.Args {
				if ga.AssocName == "" && (ga.Type != nil || ga.Const != nil) {
					explicit = append(explicit, ga)
				}
			}
		}
		var sargs []*Ty
		if !ck.quietOK(func() { sargs = ck.coherenceTraitArgs(sup, self, self, explicit, tr.Mod, env, nil) }) {
			continue
		}
		ok := true
		for _, a := range sargs {
			if a == nil || a.K == TyInfer && a.Const == nil {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, implBound{subject: self, trait: sup, args: sargs, hrtb: len(b.ForLifetimes) > 0})
		}
	}
	return out
}

func hasExplicitImplForDef(impls []*Impl, tr *TraitDef, def *TypeDef) bool {
	if def == nil {
		return false
	}
	for _, im := range impls {
		if im.Trait == tr && im.SelfDef == def {
			return true
		}
	}
	return false
}

// normalizeCoherenceTy substitutes s and normalizes any concrete associated
// type projections `<base as tr>::Name<gatArgs...>`.
func (ck *checker) normalizeCoherenceTy(t *Ty, s map[string]*Ty, impls []*Impl, res []resolvedImpl, depth int) *Ty {
	t = walkVar(t, s)
	if t == nil || isUnifyVar(t) || depth > 8 {
		return t
	}
	if isProj(t) {
		if len(t.Args) == 0 {
			return t
		}
		base := ck.normalizeCoherenceTy(t.Args[0], s, impls, res, depth+1)
		gatArgs := make([]*Ty, len(t.Args)-1)
		for i := 1; i < len(t.Args); i++ {
			gatArgs[i-1] = ck.normalizeCoherenceTy(t.Args[i], s, impls, res, depth+1)
		}
		var tr *TraitDef
		if len(t.Traits) > 0 {
			tr = t.Traits[0]
		}
		if tr != nil && !hasUncoveredUnifyOrProj(base, ck.in.g.std) {
			if norm, ok := ck.normalizeAssocFor(base, tr, nil, t.Name, gatArgs, impls, res, depth+1); ok {
				return norm
			}
		}
		c := *t
		c.Args = make([]*Ty, len(t.Args))
		c.Args[0] = base
		copy(c.Args[1:], gatArgs)
		return &c
	}
	if len(t.Args) == 0 {
		return t
	}
	c := *t
	c.Args = make([]*Ty, len(t.Args))
	for i, a := range t.Args {
		c.Args[i] = ck.normalizeCoherenceTy(a, s, impls, res, depth+1)
	}
	return &c
}

// normalizeAssocFor resolves `<base as tr<targs...>>::assocName<gatArgs...>`
// if a unique impl in this crate matches base and defines `type assocName`.
func (ck *checker) normalizeAssocFor(base *Ty, tr *TraitDef, targs []*Ty, assocName string, gatArgs []*Ty, impls []*Impl, res []resolvedImpl, depth int) (*Ty, bool) {
	if tr == nil || depth > 8 || isUnifyVar(base) || isProj(base) {
		return nil, false
	}
	var found *Ty
	matches := 0
	for i, im := range impls {
		if im.Trait != tr || !res[i].ok {
			continue
		}
		if len(targs) > 0 && len(res[i].targs) != len(targs) {
			continue
		}
		freshened := freshenResolved(res[i], "\x00n"+itoa(depth)+"_"+itoa(i)+":")
		us := &unifyState{s: map[string]*Ty{}}
		if !ck.unifyTys(base, freshened.self, us) {
			continue
		}
		ok := true
		for k := range targs {
			if !ck.unifyTys(targs[k], freshened.targs[k], us) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		defTy, has := ck.coherenceImplAssoc(im, freshened, assocName, gatArgs, us.s)
		if !has {
			continue
		}
		matches++
		if matches > 1 {
			return nil, false
		}
		found = ck.normalizeCoherenceTy(defTy, us.s, impls, res, depth+1)
	}
	if matches == 1 && found != nil && !isProj(found) {
		return found, true
	}
	return nil, false
}

// coherenceImplAssoc resolves `type assocName<...> = RHS;` in im under substitution s.
func (ck *checker) coherenceImplAssoc(im *Impl, r resolvedImpl, assocName string, gatArgs []*Ty, s map[string]*Ty) (*Ty, bool) {
	if im.Item == nil {
		return nil, false
	}
	for _, sub := range im.Item.Items {
		ta, ok := sub.(*syntax.TypeAliasItem)
		if !ok || ta.Name != assocName || ta.Type == nil {
			continue
		}
		env := make(map[string]*Ty, len(r.env)+len(gatArgs))
		for k, v := range r.env {
			env[k] = substVars(v, s, 0)
		}
		gi := 0
		for _, p := range ta.Generics.Params {
			if p.Kind == syntax.LifetimeParam {
				continue
			}
			if gi < len(gatArgs) {
				env[p.Name] = gatArgs[gi]
			}
			gi++
		}
		self := substVars(r.self, s, 0)
		var out *Ty
		if !ck.quietOK(func() {
			out = ck.coherenceResolveTy(ta.Type, im.Mod, env, self, nil, 0)
		}) || out == nil || out.K == TyInfer && out.Const == nil {
			return nil, false
		}
		return out, true
	}
	return nil, false
}

// paramBounded reports whether the impl parameter that unify variable
// v stands for has a trait bound.
func paramBounded(r resolvedImpl, v *Ty) bool {
	for _, b := range r.bounds {
		if b.subject == v || (b.subject != nil && b.subject.Name == v.Name) {
			return true
		}
	}
	return false
}

// resolveImplForCoherence resolves an impl's self type, trait arguments (with
// defaults filled), and bounds for coherence checking.
func (ck *checker) resolveImplForCoherence(im *Impl, tag string) resolvedImpl {
	it := im.Item
	if it == nil || im.Trait == nil || it.Negative || it.Default {
		return resolvedImpl{}
	}
	if im.Trait.Item != nil && hasAttr(im.Trait.Item.Attrs, "marker") {
		return resolvedImpl{}
	}
	for _, sub := range it.Items {
		if f, ok := sub.(*syntax.FnItem); ok && f.Default {
			return resolvedImpl{}
		}
	}

	constParams := map[string]bool{}
	for _, p := range it.Generics.Params {
		if p.Kind == syntax.ConstParam {
			constParams[p.Name] = true
		}
	}
	env := make(map[string]*Ty, len(im.Params))
	for _, p := range im.Params {
		mark := ""
		if constParams[p] {
			mark = "c:"
		} else if maybeUnsizedParam(it.Generics, p) {
			mark = "?" // `?Sized`: may stand for str, [T] or dyn Trait
		}
		env[p] = &Ty{K: TyParam, Name: tag + mark + p}
	}

	// Collect param -> bound traits first so `T::Assoc` can find its defining trait.
	paramTraits := map[string][]*TraitDef{}
	collectParamTrait := func(param string, bs []syntax.Bound) {
		for _, b := range bs {
			if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
				continue
			}
			var tr *TraitDef
			ck.quietOK(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) })
			if tr != nil {
				paramTraits[param] = append(paramTraits[param], tr)
			}
		}
	}
	for _, p := range it.Generics.Params {
		if p.Kind == syntax.TypeParam {
			collectParamTrait(p.Name, p.Bounds)
		}
	}
	for _, w := range it.Generics.Where {
		if w.Lifetime != "" {
			continue
		}
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
			if _, ok := env[pt.Path.Segments[0].Name]; ok {
				collectParamTrait(pt.Path.Segments[0].Name, w.Bounds)
			}
		}
	}

	var self *Ty
	var targs []*Ty
	if !ck.quietOK(func() {
		self = ck.coherenceResolveTy(im.SelfAST, im.Mod, env, nil, paramTraits, 0)
		targs = ck.coherenceTraitArgs(im.Trait, self, self, implTraitArgs(im), im.Mod, env, paramTraits)
	}) {
		return resolvedImpl{}
	}
	if !comparableTy(self, tag, 0) {
		return resolvedImpl{}
	}
	for _, t := range targs {
		if !comparableTy(t, tag, 0) {
			return resolvedImpl{}
		}
	}

	// Resolve all parameter and where-clause trait bounds.
	var bounds []implBound
	addBounds := func(subj *Ty, bs []syntax.Bound, whereHRTB bool) bool {
		if !comparableTy(subj, tag, 0) {
			return false
		}
		for _, b := range bs {
			if b.Trait == nil || b.Maybe {
				continue // lifetimes, ?Sized
			}
			if len(b.Trait.Segments) == 0 {
				return false
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Name == "Sized" && last.Args == nil {
				continue // implied for every type parameter
			}
			var tr *TraitDef
			if !ck.quietOK(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) }) || tr == nil {
				return false
			}
			var explicit []syntax.GenericArg
			var assocs []boundAssoc
			if last.Args != nil {
				if last.Args.Paren {
					return false
				}
				for _, ga := range last.Args.Args {
					if ga.AssocName != "" {
						if ga.Type == nil {
							return false
						}
						var at *Ty
						if !ck.quietOK(func() { at = ck.coherenceResolveTy(ga.Type, im.Mod, env, self, paramTraits, 0) }) || !comparableTy(at, tag, 0) {
							return false
						}
						assocs = append(assocs, boundAssoc{name: ga.AssocName, ty: at})
					} else if ga.Type != nil || ga.Const != nil {
						explicit = append(explicit, ga)
					}
				}
			}
			var bargs []*Ty
			if !ck.quietOK(func() {
				bargs = ck.coherenceTraitArgs(tr, self, subj, explicit, im.Mod, env, paramTraits)
			}) {
				return false
			}
			for _, ba := range bargs {
				if !comparableTy(ba, tag, 0) {
					return false
				}
			}
			bounds = append(bounds, implBound{subject: subj, trait: tr, args: bargs, assocs: assocs, hrtb: whereHRTB || len(b.ForLifetimes) > 0})
		}
		return true
	}

	for _, p := range it.Generics.Params {
		if p.Kind == syntax.TypeParam {
			if !addBounds(env[p.Name], p.Bounds, false) {
				return resolvedImpl{}
			}
		}
	}
	for _, w := range it.Generics.Where {
		if w.Lifetime != "" {
			continue
		}
		var subj *Ty
		if !ck.quietOK(func() { subj = ck.coherenceResolveTy(w.Type, im.Mod, env, self, paramTraits, 0) }) {
			return resolvedImpl{}
		}
		if !addBounds(subj, w.Bounds, len(w.ForLifetimes) > 0) {
			return resolvedImpl{}
		}
	}
	return resolvedImpl{self: self, targs: targs, ok: true, env: env, bounds: bounds}
}

// coherenceTraitArgs resolves explicit trait generic arguments (with implSelf
// as `Self`) and fills in omitted default type arguments from tr's definition
// (with boundSelf as `Self`, e.g., `PartialEq<Rhs = Self>`).
func (ck *checker) coherenceTraitArgs(tr *TraitDef, implSelf, boundSelf *Ty, explicit []syntax.GenericArg, m *Module, env map[string]*Ty, paramTraits map[string][]*TraitDef) []*Ty {
	var out []*Ty
	for _, ga := range explicit {
		var t *Ty
		if ga.Type != nil {
			t = ck.coherenceResolveTy(ga.Type, m, env, implSelf, paramTraits, 0)
		} else if name := constArgParam(ga.Const); name != "" && env[name] != nil {
			t = env[name]
		} else {
			t = constTy(ck.in.evalConstExpr(ga.Const, m, nil))
		}
		out = append(out, t)
	}
	if tr == nil || tr.Item == nil {
		return out
	}
	var params []syntax.GenericParam
	for _, p := range tr.Item.Generics.Params {
		if p.Kind != syntax.LifetimeParam {
			params = append(params, p)
		}
	}
	for len(out) < len(params) {
		p := params[len(out)]
		if p.Default == nil {
			break
		}
		defEnv := make(map[string]*Ty, len(out))
		for i := 0; i < len(out); i++ {
			defEnv[params[i].Name] = out[i]
		}
		out = append(out, ck.coherenceResolveTy(p.Default, tr.Mod, defEnv, boundSelf, nil, 0))
	}
	return out
}

// coherenceResolveTy resolves a type AST for coherence, preserving
// associated-type projections as coherenceProjDef and expanding type aliases.
func (ck *checker) coherenceResolveTy(ast syntax.Type, m *Module, env map[string]*Ty, self *Ty, paramTraits map[string][]*TraitDef, depth int) *Ty {
	if ast == nil || depth > 16 {
		return inferTy
	}
	switch t := ast.(type) {
	case *syntax.ParenType:
		return ck.coherenceResolveTy(t.Elem, m, env, self, paramTraits, depth+1)
	case *syntax.NeverType:
		return neverTy
	case *syntax.RefType:
		inner := ck.coherenceResolveTy(t.Elem, m, env, self, paramTraits, depth+1)
		return &Ty{K: TyDef, Def: refDef, Mut: t.Mut, Args: []*Ty{inner}}
	case *syntax.PtrType:
		inner := ck.coherenceResolveTy(t.Elem, m, env, self, paramTraits, depth+1)
		return &Ty{K: TyDef, Def: ptrDef, Mut: t.Mut, Args: []*Ty{inner}}
	case *syntax.SliceType:
		inner := ck.coherenceResolveTy(t.Elem, m, env, self, paramTraits, depth+1)
		return &Ty{K: TyDef, Def: sliceDef, Args: []*Ty{inner}}
	case *syntax.ArrayType:
		elem := ck.coherenceResolveTy(t.Elem, m, env, self, paramTraits, depth+1)
		if name := constArgParam(t.Len); name != "" && env[name] != nil {
			return &Ty{K: TyDef, Def: arrayDef, Args: []*Ty{elem, env[name]}, Len: -1}
		}
		n := ck.in.evalConstExpr(t.Len, m, usizeTy).Int()
		return &Ty{K: TyDef, Def: arrayDef, Args: []*Ty{elem}, Len: n}
	case *syntax.TupleType:
		if len(t.Elems) == 0 {
			return unitTy
		}
		args := make([]*Ty, len(t.Elems))
		for i, e := range t.Elems {
			args[i] = ck.coherenceResolveTy(e, m, env, self, paramTraits, depth+1)
		}
		return &Ty{K: TyDef, Def: tupleDef, Args: args}
	case *syntax.DynTraitType:
		var traits []*TraitDef
		for _, b := range t.Bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			if len(b.Trait.Segments) > 0 {
				last := b.Trait.Segments[len(b.Trait.Segments)-1]
				if last.Args != nil {
					for _, ga := range last.Args.Args {
						if ga.AssocName != "" {
							return inferTy // assoc bindings on dyn not modelled
						}
					}
				}
			}
			tr, ok := ck.in.resolvePathIn(b.Trait, nsType, m, nil).(*TraitDef)
			if !ok || tr == nil {
				return inferTy
			}
			traits = append(traits, tr)
		}
		if len(traits) == 0 {
			return inferTy
		}
		return &Ty{K: TyDyn, Traits: traits}
	case *syntax.PathType:
		return ck.coherenceResolvePath(t.Path, m, env, self, paramTraits, depth+1)
	}
	return inferTy
}

func (ck *checker) coherenceResolvePath(path *syntax.Path, m *Module, env map[string]*Ty, self *Ty, paramTraits map[string][]*TraitDef, depth int) *Ty {
	if path == nil || len(path.Segments) == 0 || depth > 16 {
		return inferTy
	}
	segs := path.Segments
	mkProj := func(base *Ty, tr *TraitDef, seg syntax.PathSegment) *Ty {
		args := []*Ty{base}
		if seg.Args != nil && !seg.Args.Paren {
			for _, ga := range seg.Args.Args {
				if ga.Type != nil {
					args = append(args, ck.coherenceResolveTy(ga.Type, m, env, self, paramTraits, depth+1))
				} else if ga.Const != nil {
					if name := constArgParam(ga.Const); name != "" && env[name] != nil {
						args = append(args, env[name])
					} else {
						args = append(args, constTy(ck.in.evalConstExpr(ga.Const, m, nil)))
					}
				}
			}
		}
		var traits []*TraitDef
		if tr != nil {
			traits = []*TraitDef{tr}
		}
		return &Ty{K: TyDef, Def: coherenceProjDef, Name: seg.Name, Traits: traits, Args: args}
	}

	// `<QSelf as QTrait>::Assoc...`
	if path.QSelf != nil {
		qty := ck.coherenceResolveTy(path.QSelf, m, env, self, paramTraits, depth+1)
		var tr *TraitDef
		if path.QTrait != nil {
			tr, _ = ck.in.resolvePathIn(path.QTrait, nsType, m, nil).(*TraitDef)
		}
		cur := qty
		for _, s := range segs {
			cur = mkProj(cur, tr, s)
			tr = nil
		}
		return cur
	}

	first := segs[0].Name
	if !path.Global {
		if first == "Self" && self != nil {
			cur := self
			for _, s := range segs[1:] {
				cur = mkProj(cur, nil, s)
			}
			return cur
		}
		if p, ok := env[first]; ok {
			cur := p
			for i, s := range segs[1:] {
				var tr *TraitDef
				if i == 0 && paramTraits != nil {
					tr = findTraitWithAssoc(paramTraits[first], s.Name, 0)
				}
				cur = mkProj(cur, tr, s)
			}
			return cur
		}
		if len(segs) == 1 {
			if mk, ok := primNames[first]; ok && !ck.in.shadowsPrim(m, first) {
				return defTy(mk())
			}
		}
	}

	e := ck.in.resolvePathIn(path, nsType, m, nil)
	last := segs[len(segs)-1]
	switch d := e.(type) {
	case *TypeDef:
		t := &Ty{K: TyDef, Def: d}
		if last.Args != nil && !last.Args.Paren {
			for _, ga := range last.Args.Args {
				if ga.Type != nil {
					t.Args = append(t.Args, ck.coherenceResolveTy(ga.Type, m, env, self, paramTraits, depth+1))
				} else if ga.Const != nil {
					if name := constArgParam(ga.Const); name != "" && env[name] != nil {
						t.Args = append(t.Args, env[name])
					} else {
						t.Args = append(t.Args, constTy(ck.in.evalConstExpr(ga.Const, m, nil)))
					}
				}
			}
		}
		return t
	case *TypeAlias:
		aliasEnv := map[string]*Ty{}
		if last.Args != nil && !last.Args.Paren {
			i := 0
			for _, ga := range last.Args.Args {
				if i >= len(d.Generics) {
					break
				}
				if ga.Type != nil {
					aliasEnv[d.Generics[i]] = ck.coherenceResolveTy(ga.Type, m, env, self, paramTraits, depth+1)
					i++
				} else if ga.Const != nil {
					if name := constArgParam(ga.Const); name != "" && env[name] != nil {
						aliasEnv[d.Generics[i]] = env[name]
					} else {
						aliasEnv[d.Generics[i]] = constTy(ck.in.evalConstExpr(ga.Const, m, nil))
					}
					i++
				}
			}
		}
		return ck.coherenceResolveTy(d.Item.Type, d.Mod, aliasEnv, nil, nil, depth+1)
	case *TraitDef:
		return &Ty{K: TyDyn, Traits: []*TraitDef{d}}
	case *Ty:
		return d
	}
	return inferTy
}

// findTraitWithAssoc returns a trait in trs (or their supertraits) defining
// associated type name.
func findTraitWithAssoc(trs []*TraitDef, name string, depth int) *TraitDef {
	if depth > 6 {
		return nil
	}
	for _, tr := range trs {
		if tr == nil {
			continue
		}
		if _, ok := tr.Types[name]; ok {
			return tr
		}
	}
	return nil
}

// quietOK runs fn recovering any runtime panic, returning false if it panicked.
func (ck *checker) quietOK(fn func()) (ok bool) {
	ok = true
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	fn()
	return ok
}

func isPinDef(d *TypeDef, std *Crate) bool {
	return d != nil && d.Mod != nil && d.Mod.Crate == std && d.Name == "Pin"
}

func isFundamental(t *Ty, std *Crate) bool {
	return t != nil && t.K == TyDef && len(t.Args) == 1 && (t.Def == refDef || t.Def == boxDef || isPinDef(t.Def, std))
}

func peelFundamental(t *Ty, std *Crate) *Ty {
	for i := 0; i < 16 && isFundamental(t, std); i++ {
		t = t.Args[0]
	}
	return t
}

func isLocalType(t *Ty, main *Crate) bool {
	if t == nil {
		return false
	}
	switch t.K {
	case TyDef:
		return t.Def != nil && t.Def != coherenceProjDef && t.Def.Mod != nil && t.Def.Mod.Crate == main
	case TyDyn:
		for _, tr := range t.Traits {
			if tr != nil && tr.Mod != nil && tr.Mod.Crate == main {
				return true
			}
		}
	}
	return false
}

func hasUncoveredLocal(t *Ty, std, main *Crate) bool {
	return isLocalType(peelFundamental(t, std), main)
}

func isConstUnifyVar(t *Ty) bool {
	return isUnifyVar(t) && strings.Contains(t.Name, ":c:")
}

func hasUncoveredUnifyOrProj(t *Ty, std *Crate) bool {
	p := peelFundamental(t, std)
	return p != nil && ((isUnifyVar(p) && !isConstUnifyVar(p)) || isProj(p))
}

func isProj(t *Ty) bool { return t != nil && t.K == TyDef && t.Def == coherenceProjDef }

func hasProj(t *Ty) bool {
	if t == nil {
		return false
	}
	if isProj(t) {
		return true
	}
	for _, a := range t.Args {
		if hasProj(a) {
			return true
		}
	}
	return false
}

func cloneUnifyState(us *unifyState) *unifyState {
	ns := make(map[string]*Ty, len(us.s))
	for k, v := range us.s {
		ns[k] = v
	}
	neq := make([]projEq, len(us.projEqs))
	copy(neq, us.projEqs)
	return &unifyState{s: ns, projEqs: neq, nextFresh: us.nextFresh}
}

// freshenResolved renames every unify variable in r to a fresh tag.
func freshenResolved(r resolvedImpl, newTag string) resolvedImpl {
	rename := map[string]*Ty{}
	var fresTy func(t *Ty, depth int) *Ty
	fresTy = func(t *Ty, depth int) *Ty {
		if t == nil || depth > 16 {
			return t
		}
		if isUnifyVar(t) {
			if n, ok := rename[t.Name]; ok {
				return n
			}
			// Preserve `?` unsized marker if present after the tag colon.
			suffix := t.Name
			if idx := strings.IndexByte(t.Name, ':'); idx >= 0 {
				suffix = t.Name[idx+1:]
			}
			n := &Ty{K: TyParam, Name: newTag + suffix}
			rename[t.Name] = n
			return n
		}
		if len(t.Args) == 0 {
			return t
		}
		c := *t
		c.Args = make([]*Ty, len(t.Args))
		for i, a := range t.Args {
			c.Args[i] = fresTy(a, depth+1)
		}
		return &c
	}
	out := resolvedImpl{
		self: fresTy(r.self, 0),
		ok:   r.ok,
		env:  make(map[string]*Ty, len(r.env)),
	}
	for k, v := range r.env {
		out.env[k] = fresTy(v, 0)
	}
	if len(r.targs) > 0 {
		out.targs = make([]*Ty, len(r.targs))
		for i, a := range r.targs {
			out.targs[i] = fresTy(a, 0)
		}
	}
	if len(r.bounds) > 0 {
		out.bounds = make([]implBound, len(r.bounds))
		for i, b := range r.bounds {
			nb := implBound{
				subject: fresTy(b.subject, 0),
				trait:   b.trait,
				hrtb:    b.hrtb,
			}
			if len(b.args) > 0 {
				nb.args = make([]*Ty, len(b.args))
				for k, a := range b.args {
					nb.args[k] = fresTy(a, 0)
				}
			}
			if len(b.assocs) > 0 {
				nb.assocs = make([]boundAssoc, len(b.assocs))
				for k, a := range b.assocs {
					nb.assocs[k] = boundAssoc{name: a.name, ty: fresTy(a.ty, 0)}
				}
			}
			out.bounds[i] = nb
		}
	}
	return out
}

// substVars replaces the bound unification variables of t (per s).
func substVars(t *Ty, s map[string]*Ty, depth int) *Ty {
	t = walkVar(t, s)
	if t == nil || isUnifyVar(t) || len(t.Args) == 0 || depth > 16 {
		return t
	}
	c := *t
	c.Args = make([]*Ty, len(t.Args))
	for i, a := range t.Args {
		c.Args[i] = substVars(a, s, depth+1)
	}
	return &c
}

// hasUnifyVar reports whether t still contains a unification variable.
func hasUnifyVar(t *Ty, s map[string]*Ty, depth int) bool {
	t = walkVar(t, s)
	if t == nil || depth > 16 {
		return false
	}
	if isUnifyVar(t) {
		return true
	}
	for _, a := range t.Args {
		if hasUnifyVar(a, s, depth+1) {
			return true
		}
	}
	return false
}

// comparableTy reports whether t is fully resolved: every part a concrete
// type, a const, a coherence projection, or one of this impl's variables.
func comparableTy(t *Ty, tag string, depth int) bool {
	if t == nil || depth > 16 {
		return false
	}
	if t.Const != nil {
		return true
	}
	switch t.K {
	case TyParam:
		return strings.HasPrefix(t.Name, tag)
	case TyDef:
		if t.Def == fnPtrDef {
			return false // return types and higher-ranked binders are not modelled
		}
		if t.Def == coherenceProjDef {
			if len(t.Args) == 0 {
				return false
			}
			for _, a := range t.Args {
				if !comparableTy(a, tag, depth+1) {
					return false
				}
			}
			return true
		}
		for _, a := range t.Args {
			if !comparableTy(a, tag, depth+1) {
				return false
			}
		}
		return true
	case TyDyn:
		return len(t.Traits) > 0 && len(t.Assoc) == 0
	case TyNever:
		return true
	}
	return false
}

func isUnifyVar(t *Ty) bool { return t != nil && t.K == TyParam && strings.HasPrefix(t.Name, "\x00") }

func walkVar(t *Ty, s map[string]*Ty) *Ty {
	for i := 0; i < 32 && t != nil && isUnifyVar(t); i++ {
		b, ok := s[t.Name]
		if !ok {
			return t
		}
		t = b
	}
	return t
}

// occursDirect reports whether unify variable name occurs in t outside of
// associated-type projections (projections can normalize away the cycle).
func occursDirect(name string, t *Ty, s map[string]*Ty, depth int) bool {
	t = walkVar(t, s)
	if t == nil || depth > 16 || isProj(t) {
		return false
	}
	if isUnifyVar(t) {
		return t.Name == name
	}
	for _, a := range t.Args {
		if occursDirect(name, a, s, depth+1) {
			return true
		}
	}
	return false
}

// detachProjs replaces any coherenceProjDef inside t that mentions name with a
// fresh unify var, recording (proj, freshVar) in us.projEqs so s remains acyclic.
func detachProjs(name string, t *Ty, us *unifyState, depth int) *Ty {
	t = walkVar(t, us.s)
	if t == nil || depth > 16 || isUnifyVar(t) {
		return t
	}
	if isProj(t) {
		if hasVarNamed(name, t, us.s, 0) {
			fv := us.freshVar()
			us.projEqs = append(us.projEqs, projEq{t, fv})
			return fv
		}
		return t
	}
	if len(t.Args) == 0 {
		return t
	}
	c := *t
	c.Args = make([]*Ty, len(t.Args))
	for i, a := range t.Args {
		c.Args[i] = detachProjs(name, a, us, depth+1)
	}
	return &c
}

func hasVarNamed(name string, t *Ty, s map[string]*Ty, depth int) bool {
	t = walkVar(t, s)
	if t == nil || depth > 16 {
		return false
	}
	if isUnifyVar(t) {
		return t.Name == name
	}
	for _, a := range t.Args {
		if hasVarNamed(name, a, s, depth+1) {
			return true
		}
	}
	return false
}

// unifyTys unifies two resolved impl types, binding variables in us.s and
// deferring projection equations to us.projEqs.
func (ck *checker) unifyTys(a, b *Ty, us *unifyState) bool {
	a, b = walkVar(a, us.s), walkVar(b, us.s)
	if a == nil || b == nil {
		return false
	}
	if isProj(a) || isProj(b) {
		us.projEqs = append(us.projEqs, projEq{a, b})
		return true
	}
	if isUnifyVar(a) {
		if isUnifyVar(b) && a.Name == b.Name {
			return true
		}
		if occursDirect(a.Name, b, us.s, 0) {
			return false
		}
		if !strings.Contains(a.Name, ":?") && unsizedTy(b) {
			return false // a plain parameter is implicitly Sized
		}
		if hasProj(b) {
			b = detachProjs(a.Name, b, us, 0)
		}
		us.s[a.Name] = b
		return true
	}
	if isUnifyVar(b) {
		return ck.unifyTys(b, a, us)
	}
	if a.Const != nil || b.Const != nil {
		return a.Const != nil && b.Const != nil && ck.in.valEq(*a.Const, *b.Const, syntax.Pos{})
	}
	if a.K != b.K {
		return false
	}
	switch a.K {
	case TyDef:
		if a.Def != b.Def || a.Mut != b.Mut || len(a.Args) != len(b.Args) {
			return false
		}
		if a.Def == arrayDef && a.Len != b.Len {
			return false
		}
		for i := range a.Args {
			if !ck.unifyTys(a.Args[i], b.Args[i], us) {
				return false
			}
		}
		return true
	case TyDyn:
		if len(a.Traits) != len(b.Traits) {
			return false
		}
	outer:
		for _, x := range a.Traits {
			for _, y := range b.Traits {
				if x == y {
					continue outer
				}
			}
			return false
		}
		return true
	case TyNever:
		return true
	}
	return false
}

// maybeUnsizedParam reports whether generic parameter name is `?Sized`.
func maybeUnsizedParam(g syntax.Generics, name string) bool {
	for _, p := range g.Params {
		if p.Name == name {
			for _, b := range p.Bounds {
				if b.Maybe {
					return true
				}
			}
		}
	}
	for _, w := range g.Where {
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == name {
			for _, b := range w.Bounds {
				if b.Maybe {
					return true
				}
			}
		}
	}
	return false
}

// unsizedTy reports whether t is certainly a dynamically sized type.
func unsizedTy(t *Ty) bool {
	return t != nil && (t.K == TyDyn || t.K == TyDef && (t.Def == strDef || t.Def == sliceDef))
}

// coherenceName renders an impl type for the E0119 message, with its
// parameters shown as `_` as rustc does.
func coherenceName(t *Ty) string {
	if t == nil {
		return "_"
	}
	if isUnifyVar(t) {
		return "_"
	}
	if isProj(t) {
		return "_"
	}
	if t.K == TyDef && len(t.Args) > 0 {
		c := *t
		c.Args = make([]*Ty, len(t.Args))
		for i, a := range t.Args {
			if isUnifyVar(a) || isProj(a) {
				c.Args[i] = &Ty{K: TyInfer, Name: "_"}
			} else {
				c.Args[i] = a
			}
		}
		return diagTypeName(&c)
	}
	return diagTypeName(t)
}
