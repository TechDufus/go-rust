package interp

import "github.com/TechDufus/go-rust/syntax"

// Trait-bound judgement (E0277) shared by the static checks: whether a type
// certainly does not implement a trait. Concrete types are judged as the
// other bound checks do (user traits by their impls, derivable std traits
// by derives and field types). A type parameter in scope lacks a trait when
// none of its bounds (inline or in a where clause of an enclosing item) is
// the trait or has it as a supertrait, and no blanket impl could supply it;
// only user traits and derivable std traits are judged for parameters, as
// std's blanket impls (From, Into, ToString, ...) are not all modelled.

// lacksTrait reports whether t certainly does not implement tr.
func (ck *checker) lacksTrait(t *Ty, tr *TraitDef) bool {
	if t == nil || tr == nil {
		return false
	}
	userTrait := tr.Mod != nil && tr.Mod.Crate == ck.in.g.main
	derivable := tr.Mod != nil && tr.Mod.Crate == ck.in.g.std && deriveTraitMods[tr.Name] != ""
	if t.K == TyParam {
		return (userTrait || derivable) && !ck.paramMayHave(t.Name, tr)
	}
	if ck.whereNames(tr) {
		return false // a where clause may assert it (`Wrap<'a>: Associate`)
	}
	switch {
	case derivable:
		return ck.fieldLacks(t, tr.Name)
	case tr.Name == "Display" && tr.Mod != nil && tr.Mod.Crate == ck.in.g.std:
		return t.known() && !ck.implsFmt(t, "Display", 0)
	case userTrait && t.known():
		// Any type with a known head: impls are matched by their self
		// type's definition. Untyped literals are judged over their candidate
		// numeric types; impls on `&T`, `Box<T>` and raw pointers are
		// matched against their written self types.
		switch t.Def {
		case litIntDef, litFloatDef:
			// An untyped literal lacks the trait when no type it may
			// become implements it.
			cands := []*TypeDef{f32Def, f64Def}
			if t.Def == litIntDef {
				cands = nil
				for _, d := range intDefs {
					if d != nil {
						cands = append(cands, d)
					}
				}
			}
			for _, d := range cands {
				if !ck.certainlyNotImpl(defTy(d), tr) {
					return false
				}
			}
			return true
		case refDef, boxDef, ptrDef:
			// Impls on `&T`, `Box<T>` and pointers are registered under T
			// for dispatch: the written impls decide.
			return ck.noWrapperImpl(t, tr)
		}
		return ck.certainlyNotImpl(t, tr)
	default:
		return ck.lacksStdTrait(t, tr)
	}
}

// noWrapperImpl reports whether user trait tr certainly has no impl for
// t, a reference or a Box: no blanket impl, and every impl either names a
// self type of another shape (a non-reference for `&S`, `&mut S` for `&S`,
// a non-Box for `Box<S>`) or one whose referent certainly differs from
// t's. Generic, unresolved and macro-written self types may match.
func (ck *checker) noWrapperImpl(t *Ty, tr *TraitDef) bool {
	return ck.noWrapperImplArgs(t, tr, nil)
}

// elemDiffers reports whether the type elem written in impl im certainly
// differs from t: both resolve to known, different heads, or one is a dyn
// type and the other a nominal one.
func (ck *checker) elemDiffers(im *Impl, elem syntax.Type, t *Ty) bool {
	if t == nil {
		return false
	}
	env := map[string]*Ty{}
	for _, p := range im.Params {
		env[p] = nil
	}
	var w *Ty
	ck.quiet(func() { w = ck.in.resolveTyIn(elem, im.Mod, env, nil) })
	return tyHeadsDiffer(w, t)
}

// tyHeadsDiffer reports whether resolved types w and t certainly differ.
func tyHeadsDiffer(w, t *Ty) bool {
	if w == nil || t == nil || w.K == TyParam || t.K == TyParam {
		return false
	}
	if (w.K == TyDyn) != (t.K == TyDyn) {
		return (w.K == TyDyn && t.known()) || (t.K == TyDyn && w.known())
	}
	if w.K == TyDyn || !w.known() || !t.known() {
		return false
	}
	if w.Def == refDef && t.Def == refDef {
		return w.Mut != t.Mut || tyHeadsDiffer(w.arg(0), t.arg(0))
	}
	lit := func(a, b *Ty) bool { // an untyped literal may become b
		return a.Def == litIntDef && (isIntDef(b.Def) || b.Def == litIntDef) ||
			a.Def == litFloatDef && (isFloatDef(b.Def) || b.Def == litFloatDef)
	}
	if lit(w, t) || lit(t, w) {
		return false
	}
	return w.Def != t.Def
}

// paramMayHave reports whether the type parameter name in scope may
// implement tr. Parameters the checker does not know may.
func (ck *checker) paramMayHave(name string, tr *TraitDef) bool {
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait == tr {
			return true
		}
	}
	return ck.paramBoundsMay(name, tr)
}

// paramBoundsMay is paramMayHave without blanket impls: whether the
// bounds of type parameter name in scope (or, for `Self` in a trait, the
// trait itself) may provide tr.
func (ck *checker) paramBoundsMay(name string, tr *TraitDef) bool {
	if name == "Self" {
		// `Self` inside a trait definition has the trait and its supertraits.
		st := ck.scopeTrait
		if st == nil || ck.selfTy == nil || ck.selfTy.K != TyParam {
			return true
		}
		if st == tr || ck.inherits(st, tr) {
			return true
		}
	} else {
		declared := false
		for _, g := range ck.genericDecls {
			if isTypeParam(g, name) {
				declared = true
			}
		}
		if !declared {
			return true
		}
	}
	may := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait == nil || b.Maybe {
				continue // lifetimes, ?Sized
			}
			var bt *TraitDef
			ck.quiet(func() { bt, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if bt == nil || bt == tr || ck.inherits(bt, tr) {
				return true
			}
		}
		return false
	}
	for _, g := range ck.genericDecls {
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam && p.Name == name && may(p.Bounds) {
				return true
			}
		}
		// Where clauses on the parameter (higher-ranked ones included), and
		// those on other types (projections such as `<I as Int>::T: Tr`,
		// which may name the parameter through an associated type binding).
		for _, w := range g.Where {
			pt, simple := w.Type.(*syntax.PathType)
			simple = simple && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil
			if (!simple || pt.Path.Segments[0].Name == name) && may(w.Bounds) {
				return true
			}
		}
	}
	return false
}

// inherits reports whether tr has super among its (resolved) supertraits.
func (ck *checker) inherits(tr, super *TraitDef) bool {
	if tr == nil || super == nil || tr == super {
		return false
	}
	if ck.isMarker(super) || ck.isUnpin(super) {
		return ck.in.traitImplies(tr, super)
	}
	for _, s := range ck.in.supertraits(tr) {
		if s == super {
			return true
		}
	}
	return false
}

// whereNames reports whether a where clause in scope bounds a type other
// than a plain parameter by tr (or by a trait the checker cannot resolve).
func (ck *checker) whereNames(tr *TraitDef) bool {
	for _, g := range ck.genericDecls {
		for _, w := range g.Where {
			if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil && isTypeParam(g, pt.Path.Segments[0].Name) {
				continue
			}
			for _, b := range w.Bounds {
				if b.Trait == nil || b.Maybe {
					continue
				}
				var bt *TraitDef
				ck.quiet(func() { bt, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
				if bt == nil || bt == tr || ck.inherits(bt, tr) {
					return true
				}
			}
		}
	}
	return false
}

// boundErr reports E0277 for t not implementing tr at pos.
func (ck *checker) boundErr(pos syntax.Pos, t *Ty, tr *TraitDef) {
	ck.errorf(pos, "E0277", "the trait bound `%s: %s` is not satisfied", diagTypeName(t), tr.Name)
}

// traitPathSelf checks a call of trait method d through the trait's path
// (`Tr::f(x)`): Self is the type of the first argument declared as Self
// (or `&Self`, `&mut Self`), which must implement the trait. rustc points
// at that argument.
func (ck *checker) traitPathSelf(d *FnDef, tr *TraitDef, traitArgs *syntax.GenericArgs, e *syntax.CallExpr, args []*Ty) {
	if ck.isMarker(tr) {
		return
	}
	var targs []*Ty
	if traitArgs != nil && !traitArgs.Paren {
		for _, a := range traitArgs.Args {
			if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
				targs = append(targs, ck.resolve(a.Type))
			}
		}
	}
	sig := &d.Item.Sig
	var types []syntax.Type
	if sp := sig.SelfParam; sp != nil {
		var st syntax.Type = &syntax.PathType{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: "Self"}}}}
		switch {
		case sp.Type != nil:
			st = sp.Type
		case sp.Ref:
			st = &syntax.RefType{Mut: sp.Mut, Elem: st}
		}
		types = append(types, st)
	}
	for _, prm := range sig.Params {
		types = append(types, prm.Type)
	}
	isSelf := func(t syntax.Type) bool {
		pt, ok := unparenType(t).(*syntax.PathType)
		return ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" && pt.Path.Segments[0].Args == nil
	}
	for i, t := range types {
		if i >= len(args) {
			return
		}
		a := args[i]
		switch {
		case isSelf(t):
		case func() bool { rt, ok := unparenType(t).(*syntax.RefType); return ok && isSelf(rt.Elem) }():
			if !a.known() || a.Def != refDef {
				return
			}
			a = a.arg(0)
		default:
			continue
		}
		if a.known() && a.K == TyDef && ck.lacksTraitArgs(a, tr, targs) {
			ck.boundErr(startPos(e.Args[i]), a, tr)
		}
		return
	}
}

// boundTraits resolves the trait bounds bs in module m: the bounds without
// generic arguments (whose meaning would depend on them), user traits first
// as rustc reports them.
func (ck *checker) boundTraits(bs []syntax.Bound, m *Module) []*TraitDef {
	var user, std []*TraitDef
	for _, b := range bs {
		if b.Trait == nil || b.Maybe || len(b.ForLifetimes) > 0 || b.Const || b.Async {
			continue
		}
		if b.Trait.Segments[len(b.Trait.Segments)-1].Args != nil {
			continue
		}
		var tr *TraitDef
		ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, m, nil).(*TraitDef) })
		switch {
		case tr == nil:
		case tr.Mod != nil && tr.Mod.Crate == ck.in.g.main:
			user = append(user, tr)
		default:
			std = append(std, tr)
		}
	}
	return append(user, std...)
}

// implTraitBounds checks an impl of user trait td: its self type must meet
// td's supertraits, and each associated type value the bounds td declares
// on it (`type U: Clone;`, or `where Self::U: Clone`).
func (ck *checker) implTraitBounds(it *syntax.ImplItem, td *TraitDef) {
	if td.Item == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main || it.Negative {
		return
	}
	implAssocs := map[string]*Ty{}
	implAssocPos := map[string]syntax.Pos{}
	for _, sub := range it.Items {
		if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Type != nil && len(ta.Generics.Params) == 0 {
			implAssocs[ta.Name] = ck.resolve(ta.Type)
			implAssocPos[ta.Name] = typePos(ta.Type)
		}
	}
	if it.Trait != nil {
		implPos := it.Trait.Pos
		if sp := typePos(it.SelfTy); sp.Line > 0 {
			implPos = sp
		}
		ck.checkTraitArgsBounds(td, it.Trait, implPos)
		ck.checkImplRpititBounds(it, td)
	}
	if it.SelfTy != nil {
		ck.implSupertraitOutlives(it, td)
		self := ck.resolve(it.SelfTy)
		for _, s := range ck.boundTraits(td.Item.Supertraits, td.Mod) {
			if !ck.isMarker(s) && ck.lacksTrait(self, s) {
				ck.boundErr(typePos(it.SelfTy), self, s)
			}
		}
		for _, sb := range td.Item.Supertraits {
			if sb.Maybe || sb.Trait == nil {
				continue
			}
			var sup *TraitDef
			ck.quiet(func() { sup, _ = ck.in.resolvePathIn(sb.Trait, nsType, td.Mod, nil).(*TraitDef) })
			if sup == nil {
				continue
			}
			// If a supertrait constrains an associated type to `Self::Key`,
			// report the mismatch at `type Key = ...` (rustc points there).
			pos := typePos(it.SelfTy)
			if len(sb.Trait.Segments) > 0 {
				if ga := sb.Trait.Segments[len(sb.Trait.Segments)-1].Args; ga != nil && !ga.Paren {
					for _, ag := range ga.Args {
						if ag.AssocName != "" && ag.Type != nil {
							for an, ap := range implAssocPos {
								if selfAssocType(ag.Type, an, td.Name) && ap.Line > 0 {
									pos = ap
									break
								}
							}
						}
					}
				}
			}
			ck.assocBindingsExt(sb, sup, self, pos, td.Mod, implAssocs)
		}
	}
	// Map the trait's type parameters to the arguments written on `impl Trait<Args>`.
	traitParamEnv := map[string]*Ty{}
	if it.Trait != nil && len(it.Trait.Segments) > 0 {
		if ga := it.Trait.Segments[len(it.Trait.Segments)-1].Args; ga != nil && !ga.Paren {
			var tArgs []syntax.Type
			for _, a := range ga.Args {
				if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
					tArgs = append(tArgs, a.Type)
				}
			}
			ti := 0
			for _, gp := range td.Item.Generics.Params {
				if gp.Kind != syntax.TypeParam {
					continue
				}
				if ti < len(tArgs) {
					traitParamEnv[gp.Name] = ck.resolve(tArgs[ti])
				}
				ti++
			}
		}
	}
	for _, sub := range it.Items {
		ta, ok := sub.(*syntax.TypeAliasItem)
		if !ok || ta.Type == nil {
			continue
		}
		decl := assocTypeDecl(td, ta.Name)
		if decl == nil {
			continue
		}
		bs := append([]syntax.Bound(nil), decl.Bounds...)
		for _, w := range td.Item.Generics.Where {
			// Higher-ranked clauses count too: their binders are lifetimes.
			if selfAssocType(w.Type, ta.Name, td.Name) {
				bs = append(bs, w.Bounds...)
			}
		}
		if len(bs) == 0 {
			continue
		}
		ck.withGenerics(&ta.Generics, func() {
			t := ck.resolve(ta.Type)
			for _, tr := range ck.boundTraits(bs, td.Mod) {
				if !ck.isMarker(tr) && ck.lacksTrait(t, tr) {
					ck.boundErr(typePos(ta.Type), t, tr)
				}
			}
			for _, b := range bs {
				if b.Maybe || b.Trait == nil {
					continue
				}
				var tr *TraitDef
				ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, td.Mod, nil).(*TraitDef) })
				if tr == nil {
					continue
				}
				// Check Fn* bounds and supertraits of parameterized bounds
				// (e.g. `type F<'a>: Fn() -> u32`, `type Assoc: Partial<Self>` where `Partial: Copy`).
				if tr.Mod != nil && tr.Mod.Crate == ck.in.g.std && fnTraitNames[tr.Name] {
					if ck.certainlyNotCallable(t, 0) || (t != nil && t.K == TyParam && !ck.paramMayHave(t.Name, tr)) {
						ck.errorf(typePos(ta.Type), "E0277", "expected an `%s` closure, found `%s`", tr.Name, diagTypeName(t))
					}
				} else if b.Trait.Segments[len(b.Trait.Segments)-1].Args != nil && tr.Mod != nil && tr.Mod.Crate == ck.in.g.main {
					for _, sup := range ck.in.supertraits(tr) {
						if !ck.isMarker(sup) && ck.lacksTrait(t, sup) {
							ck.boundErr(typePos(ta.Type), t, sup)
						}
					}
				}
				ck.assocBindingsEnv(b, tr, t, typePos(ta.Type), td.Mod, implAssocs, traitParamEnv)
			}
		})
	}
}

// assocTypeDecl returns the declaration of associated type name in td.
func assocTypeDecl(td *TraitDef, name string) *syntax.TypeAliasItem {
	for _, it := range td.Item.Items {
		if ta, ok := it.(*syntax.TypeAliasItem); ok && ta.Name == name {
			return ta
		}
	}
	return nil
}

// selfAssocType reports whether t names associated type name of the trait
// being defined: `Self::name` or `<Self as Trait>::name`.
func selfAssocType(t syntax.Type, name, trait string) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil {
		return false
	}
	p := pt.Path
	if p.QSelf != nil {
		q, ok := p.QSelf.(*syntax.PathType)
		return ok && q.Path != nil && len(q.Path.Segments) == 1 && q.Path.Segments[0].Name == "Self" &&
			p.QTrait != nil && len(p.QTrait.Segments) == 1 && p.QTrait.Segments[0].Name == trait &&
			len(p.Segments) == 1 && p.Segments[0].Name == name
	}
	return len(p.Segments) == 2 && p.Segments[0].Name == "Self" && p.Segments[1].Name == name
}

// projectionBound checks `<T as Tr>::X` (in a type or a value path): T, a
// type parameter, `Self` in a trait definition or a concrete type, must
// implement Tr.
func (ck *checker) projectionBound(p *syntax.Path, value bool) {
	if ck.noWF || p.QSelf == nil || p.QTrait == nil {
		return
	}
	t := ck.resolve(p.QSelf)
	if t == nil {
		return
	}
	if q, ok := p.QSelf.(*syntax.PathType); t.K == TyParam && (!ok || q.Path == nil || len(q.Path.Segments) != 1) {
		return
	}
	var tr *TraitDef
	ck.quiet(func() { tr, _ = ck.in.resolvePathIn(p.QTrait, nsType, ck.mod, nil).(*TraitDef) })
	if tr != nil {
		ck.checkAssocTypeArgs(tr, p)
		targs := ck.resolveBoundTypeArgs(p.QTrait, ck.mod, nil)
		if !ck.isMarker(tr) && ck.lacksTraitArgs(t, tr, targs) {
			pos := p.Pos // a type: rustc points at the `<`
			if value {
				// A value: at the self type, which starts after the `<`.
				if pos = typePos(p.QSelf); pos.Line == 0 {
					pos = syntax.Pos{Line: p.Pos.Line, Col: p.Pos.Col + 1}
				}
			}
			ck.boundErr(pos, t, tr)
		}
	}
}

// defaultBounds reports E0277 when a type parameter's concrete default
// certainly lacks a trait the parameter is bounded by, inline or in a
// where clause (`T: Copy = String`). rustc points at the bound.
func (ck *checker) defaultBounds(g *syntax.Generics) {
	for _, p := range g.Params {
		if p.Kind != syntax.TypeParam || p.Default == nil {
			continue
		}
		d := ck.resolve(p.Default)
		if !concreteTy(d, 0) {
			continue
		}
		for _, b := range paramBounds(g, p.Name) {
			// rustc checks a default only against bounds that mention no
			// other generic parameter; bounds with arguments are not judged.
			if b.Maybe || b.Trait == nil || b.Trait.Segments[len(b.Trait.Segments)-1].Args != nil {
				continue
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if tr != nil && !ck.isMarker(tr) && ck.lacksTrait(d, tr) {
				ck.boundErr(b.Trait.Pos, d, tr)
			}
		}
	}
}

// wfPath checks that a path type naming a user struct, enum or union meets
// the trait bounds the type declares on its parameters
// (`struct MustBeCopy<T: Copy>` used as `MustBeCopy<String>`).
func (ck *checker) wfPath(pt *syntax.PathType) {
	if ck.noWF || pt.Path == nil || pt.Path.QSelf != nil {
		return
	}
	segs := pt.Path.Segments
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
	if _, isAlias := ent.(*TypeAlias); isAlias {
		if t := ck.resolve(pt); t.known() {
			ck.checkAdtTypeArgs(t.Def, t.Args, pt.Path.Pos)
		}
		return
	}
	ga := segs[len(segs)-1].Args
	if ga == nil || ga.Paren {
		return
	}
	d, _ := ent.(*TypeDef)
	if d == nil || d.Mod == nil || d.Mod.Crate != ck.in.g.main {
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
		if p.Kind != syntax.TypeParam {
			continue
		}
		trs := ck.boundTraits(paramBounds(g, p.Name), d.Mod)
		if len(trs) == 0 {
			continue
		}
		t := ck.resolve(at)
		for _, tr := range trs {
			if !ck.isMarker(tr) && ck.lacksTrait(t, tr) {
				ck.boundErr(pt.Path.Pos, t, tr)
			}
		}
	}
	ck.checkAdtAssocBounds(d, ga, pt.Path.Pos)
	ck.wfPathOutlives(pt, d, g, args)
}

// repeatCopy checks an array repeat `[x; n]`: unless the element is a
// constant (a const item, a variant, a const block), n is 0, 1 or inferred
// (`_`), or the repeat is `vec![x; n]` (which clones), its type must be
// Copy.
func (ck *checker) repeatCopy(e *syntax.ArrayRepeatExpr, elem *Ty) {
	if ck.inVec {
		return
	}
	switch l := e.Len.(type) {
	case *syntax.LitExpr:
		if l.Kind == syntax.LitInt && l.UOK && l.U <= 1 {
			return
		}
	case *syntax.UnderscoreExpr:
		return
	}
	switch x := e.Elem.(type) {
	case *syntax.BlockExpr:
		if x.Const {
			return
		}
	case *syntax.PathExpr:
		p := x.Path
		local := len(p.Segments) == 1 && !p.Global && p.QSelf == nil && ck.hasVar(p.Segments[0].Name)
		if !local {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsValue, ck.mod, nil) })
			td, ok := ent.(*TypeDef)
			if !ok || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
				return // constants, variants, statics, functions
			}
		}
	}
	copyTr := ck.stdTrait("marker", "Copy")
	if ck.lacksTrait(elem, copyTr) {
		ck.boundErr(startPos(e.Elem), elem, copyTr)
	}
}

// assocBindings reports E0271 when the bound b (`Tr<Out = X>`, written in
// module m) of a parameter bound to concrete type a has an associated type
// binding the selected impl contradicts: the only impl of tr for a's type,
// not generic and with no blanket impl around, sets `type Out = Y` and Y
// certainly differs from X.
func (ck *checker) assocBindings(b syntax.Bound, tr *TraitDef, a *Ty, pos syntax.Pos, m *Module) {
	ck.assocBindingsExt(b, tr, a, pos, m, nil)
}

// paramLacksMethod reports whether a method named m certainly cannot be
// called on the type parameter name: all its bounds are crate traits (or
// Sized and lifetimes), none of which nor their supertraits declares m,
// and no blanket impl (user or std) provides m.
func (ck *checker) paramLacksMethod(name, m string) bool {
	if name == "Self" {
		return false
	}
	for _, bi := range ck.in.g.blanketImpls {
		if _, ok := bi.Fns[m]; ok {
			return false
		}
		if bi.Trait != nil {
			if _, ok := bi.Trait.Fns[m]; ok {
				return false
			}
		}
	}
	switch m {
	case "into", "try_into", "borrow", "borrow_mut", "type_id", "from", "try_from":
		return false
	}
	declared := false
	for _, g := range ck.genericDecls {
		if isTypeParam(g, name) {
			declared = true
		}
		for _, w := range g.Where {
			// Clauses on other types that mention the parameter may
			// still supply methods through projections or impls.
			if pt, ok := w.Type.(*syntax.PathType); !ok || bareParam(pt) != name {
				if mentionsName(w.Type, name) {
					return false
				}
			}
		}
		for _, b := range paramBounds(g, name) {
			if b.Maybe || b.Trait == nil {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil {
				return false
			}
			if td.Mod == nil || td.Mod.Crate != ck.in.g.main {
				if td.Name == "Sized" {
					continue
				}
				return false
			}
			for _, t := range ck.allSupertraits(td) {
				if t.Mod == nil || t.Mod.Crate != ck.in.g.main {
					if t.Name != "Sized" {
						return false
					}
					continue
				}
				if _, ok := t.Fns[m]; ok {
					return false
				}
				if _, ok := t.Consts[m]; ok {
					return false
				}
			}
		}
	}
	return declared
}

// paramMethodRetTy returns the concrete return type of method m when uniquely
// provided by a non-generic trait bound on type parameter name.
func (ck *checker) paramMethodRetTy(name, m string) *Ty {
	if name == "Self" {
		return nil
	}
	var found *FnDef
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, name) {
			if b.Maybe || b.Trait == nil {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
				continue
			}
			for _, t := range ck.allSupertraits(td) {
				if t.Mod == nil || t.Mod.Crate != ck.in.g.main {
					continue
				}
				if fd, ok := t.Fns[m]; ok {
					if found != nil && found != fd {
						return nil // ambiguous
					}
					found = fd
				}
			}
		}
	}
	if found == nil || found.Item == nil || found.Item.Sig.Ret == nil || len(found.Item.Sig.Generics.Params) > 0 {
		return nil
	}
	if found.Trait != nil && found.Trait.Item != nil && len(found.Trait.Item.Generics.Params) > 0 {
		return nil
	}
	savedMod := ck.mod
	ck.mod = found.Mod
	ret := ck.resolve(found.Item.Sig.Ret)
	if !ret.known() {
		// Even when a generic argument is an associated type projection (e.g.
		// `Result<u32, Self::Error>`), the outer nominal TypeDef is known.
		if pt, ok := found.Item.Sig.Ret.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil {
			var td *TypeDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil).(*TypeDef) })
			if td != nil {
				var args []*Ty
				if last := pt.Path.Segments[len(pt.Path.Segments)-1]; last.Args != nil {
					for _, ga := range last.Args.Args {
						if ga.Type != nil {
							args = append(args, ck.resolve(ga.Type))
						}
					}
				}
				ret = defTy(td, args...)
			}
		}
	}
	ck.mod = savedMod
	if !ret.known() {
		return nil
	}
	return ret
}

// allSupertraits returns td and its supertraits, transitively.
func (ck *checker) allSupertraits(td *TraitDef) []*TraitDef {
	out := []*TraitDef{td}
	seen := map[*TraitDef]bool{td: true}
	for i := 0; i < len(out) && i < 64; i++ {
		for _, s := range ck.in.supertraits(out[i]) {
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

// mentionsName reports whether a written type names the identifier name.
func mentionsName(t syntax.Type, name string) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil {
			for _, s := range pt.Path.Segments {
				if s.Name == name {
					found = true
				}
			}
		}
		return !found
	})
	return found
}
