package interp

import "github.com/TechDufus/go-rust/syntax"

// Additional E0277 trait-bound checks: std traits (Iterator, IntoIterator,
// Future, Termination, GlobalAlloc, Neg, Deref, DerefMut, io::Read, io::Write,
// Unpin, UnwindSafe, RefUnwindSafe), parameterized user trait impl matching,
// trait generic argument / associated-type bound WF, GAT argument bounds,
// return-position impl Trait (RPIT) bounds, fn main Termination, and
// dyn-trait coercion checks.

func isRangeDef(d *TypeDef) bool {
	if d == nil {
		return false
	}
	for _, rd := range rangeDefs {
		if rd == d {
			return true
		}
	}
	return false
}

func (ck *checker) hasBlanketFor(tr *TraitDef) bool {
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait == tr {
			return true
		}
	}
	return false
}

// lacksStdTrait reports whether t certainly does not implement std trait tr
// (beyond the derivable traits and Display already handled in lacksTrait).
func (ck *checker) lacksStdTrait(t *Ty, tr *TraitDef) bool {
	if t == nil || tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.std {
		return false
	}
	if ck.whereNames(tr) || ck.hasBlanketFor(tr) {
		return false
	}
	isUserADT := func(d *TypeDef) bool {
		return d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion)
	}
	switch tr.Name {
	case "Iterator":
		if t.K == TyParam {
			return !ck.paramMayHave(t.Name, tr)
		}
		if !t.known() {
			return false
		}
		d := t.Def
		switch {
		case scalarTy(t) || isNever(t) || d == strDef || d == stringDef || d == tupleDef || d == arrayDef || d == sliceDef || d == vecDef || d == optionDef || d == resultDef || d == fnItemDef || d == closureDef || d == futureDef:
			return true
		case d == refDef && !t.Mut:
			in := t.arg(0)
			if in != nil && in.K == TyDyn && len(in.Traits) > 0 && in.Traits[0].Mod != nil && in.Traits[0].Mod.Crate == ck.in.g.std && (in.Traits[0].Name == "Iterator" || in.Traits[0].Name == "IntoIterator") {
				return true
			}
			if in.known() {
				id := in.Def
				if id == iterDef || id == refDef || scalarTy(in) || id == strDef || id == stringDef || id == tupleDef || id == vecDef || id == arrayDef || id == sliceDef || id == fnItemDef || id == closureDef || id == futureDef {
					return true
				}
			}
		case isUserADT(d):
			return !ck.implementsTrait(d, tr)
		}
	case "IntoIterator":
		if t.known() {
			if t.Def == tupleDef {
				return true
			}
			return ck.notIterable(t)
		}
	case "Future":
		if isNever(t) {
			return true
		}
		if !t.known() {
			return false
		}
		d := t.Def
		switch {
		case scalarTy(t) || d == strDef || d == stringDef || d == tupleDef || d == arrayDef || d == sliceDef || d == vecDef || d == optionDef || d == resultDef || d == fnItemDef || d == closureDef:
			return true
		case d == refDef && !t.Mut:
			if in := t.arg(0); in.known() && (scalarTy(in) || in.Def == strDef || in.Def == stringDef || in.Def == tupleDef || in.Def == futureDef || in.Def == closureDef || in.Def == fnItemDef) {
				return true
			}
		case isUserADT(d):
			return !ck.implementsTrait(d, tr)
		}
	case "Termination":
		if isNever(t) {
			return false
		}
		if !t.known() {
			return false
		}
		d := t.Def
		switch {
		case scalarTy(t) || d == strDef || d == stringDef || d == arrayDef || d == sliceDef || d == vecDef || d == optionDef || d == fnItemDef || d == closureDef || d == futureDef || d == refDef:
			return true
		case d == tupleDef && len(t.Args) > 0:
			return true
		case isUserADT(d):
			return !ck.implementsTrait(d, tr)
		}
	case "GlobalAlloc":
		if !t.known() {
			return false
		}
		d := t.Def
		switch {
		case scalarTy(t) || d == strDef || d == stringDef || d == tupleDef || d == arrayDef || d == sliceDef || d == vecDef || d == optionDef || d == resultDef || d == fnItemDef || d == closureDef || d == futureDef || d == refDef:
			return true
		case isUserADT(d):
			return !ck.implementsTrait(d, tr)
		}
	case "Neg":
		if !t.known() {
			return false
		}
		d := t.Def
		switch {
		case isIntDef(d) && d != litIntDef && !d.IntK.Signed():
			return true
		case d == boolDef || d == charDef || d == strDef || d == stringDef || d == tupleDef || d == arrayDef || d == sliceDef || d == vecDef || d == optionDef || d == resultDef || d == fnItemDef || d == closureDef || d == futureDef:
			return true
		case isUserADT(d):
			return !ck.implementsTrait(d, tr)
		}
	case "Deref":
		if !t.known() {
			return false
		}
		d := t.Def
		switch {
		case scalarTy(t) || d == tupleDef || d == arrayDef || d == optionDef || d == resultDef || d == fnItemDef || d == closureDef || d == futureDef:
			return true
		case isUserADT(d):
			return !ck.implementsTrait(d, tr)
		}
	case "DerefMut":
		if !t.known() {
			return false
		}
		d := t.Def
		switch {
		case d == refDef && !t.Mut:
			return true
		case d.Kind == TDNative && d.Name == "Pin":
			if p := t.arg(0); p.known() && p.Def == refDef {
				if !p.Mut {
					return true
				}
				if ck.unpinCulprit(p.arg(0)) != nil {
					return true
				}
			}
		case scalarTy(t) || d == tupleDef || d == arrayDef || d == optionDef || d == resultDef || d == fnItemDef || d == closureDef || d == futureDef:
			return true
		case isUserADT(d):
			return !ck.implementsTrait(d, tr)
		}
	case "Write":
		if tr == ck.stdTrait("io", "Write") && t.known() && t.Def == refDef && !t.Mut {
			in := t.arg(0)
			if in.known() && in.Def == sliceDef {
				return true
			}
			if in != nil && in.K == TyDyn && len(in.Traits) > 0 && in.Traits[0] == tr {
				return true
			}
		}
	case "Read":
		if tr == ck.stdTrait("io", "Read") && t.known() && t.Def == refDef && !t.Mut {
			if in := t.arg(0); in != nil && in.K == TyParam {
				return true
			}
		}
	case "Error":
		if tr == ck.stdTrait("error", "Error") && t.K == TyParam {
			return !ck.paramMayHave(t.Name, tr)
		}
	}
	return false
}

// lacksTraitBound checks whether t certainly lacks the trait bound b (whose
// trait resolves to tr in module m), including parameterized user traits
// (`Tr<Arg0, ...>`), auto traits (`Send`, `Sync`, `Unpin`, `UnwindSafe`,
// `RefUnwindSafe`), and Fn traits.
func (ck *checker) lacksTraitArgs(t *Ty, tr *TraitDef, traitArgs []*Ty) bool {
	if t == nil || tr == nil {
		return false
	}
	if len(traitArgs) == 0 {
		return ck.lacksTrait(t, tr)
	}
	if ck.whereNames(tr) {
		return false
	}
	if tr.Mod != nil && tr.Mod.Crate == ck.in.g.main {
		if t.K == TyParam {
			return !ck.paramMayHave(t.Name, tr)
		}
		if t.known() {
			if t.Def == litIntDef || t.Def == litFloatDef {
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
					if !ck.certainlyNotImplArgs(defTy(d), tr, traitArgs) {
						return false
					}
				}
				return true
			}
			if t.Def == refDef || t.Def == boxDef || t.Def == ptrDef {
				return ck.noWrapperImplArgs(t, tr, traitArgs)
			}
			return ck.certainlyNotImplArgs(t, tr, traitArgs)
		}
	}
	return false
}

// implTraitArgsDiffer reports whether impl im's trait type arguments certainly
// differ from want.
func (ck *checker) implTraitArgsDiffer(im *Impl, want []*Ty) bool {
	if len(want) == 0 || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
		return false
	}
	ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
	if ga == nil || ga.Paren {
		return false
	}
	var got []syntax.Type
	for _, a := range ga.Args {
		if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
			got = append(got, a.Type)
		}
	}
	for i := 0; i < len(want) && i < len(got); i++ {
		if want[i] != nil && ck.elemDiffers(im, got[i], want[i]) {
			return true
		}
	}
	return false
}

// certainlyNotImplArgs is certainlyNotImpl that also rejects impls whose trait
// type arguments certainly differ from traitArgs.
func (ck *checker) certainlyNotImplArgs(t *Ty, tr *TraitDef, traitArgs []*Ty) bool {
	return ck.certainlyNotImplDepth(t, tr, traitArgs, 0)
}

func (ck *checker) certainlyNotImplDepth(t *Ty, tr *TraitDef, traitArgs []*Ty, depth int) bool {
	if tr.Mod == nil || tr.Mod.Crate != ck.in.g.main || tr.Item == nil || tr.Item.Auto {
		return false
	}
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait == tr && !ck.implTraitArgsDiffer(bi, traitArgs) {
			return false
		}
	}
	for _, im := range tr.Impls {
		if im.SelfDef == nil {
			if ck.implTraitArgsDiffer(im, traitArgs) {
				continue
			}
			return false
		}
		if im.SelfDef == t.Def {
			if wrapperSelf(im) && t.Def != boxDef {
				continue
			}
			if ck.selfShapeDiffers(im, t) {
				continue
			}
			if ck.implTraitArgsDiffer(im, traitArgs) {
				continue
			}
			if depth < 6 && ck.implBoundsCertainlyUnmet(im, t, depth) {
				continue
			}
			return false
		}
	}
	return true
}

// implBoundsCertainlyUnmet reports whether impl `im` for `t` has a user-trait
// bound on one of its type parameters (e.g. `impl<B: T2> T1 for Wrapper<B>`)
// that the corresponding concrete/type-param argument of `t` certainly fails.
func (ck *checker) implBoundsCertainlyUnmet(im *Impl, t *Ty, depth int) bool {
	if im == nil || im.Item == nil || t == nil || !t.known() {
		return false
	}
	g := &im.Item.Generics
	if len(g.Params) == 0 {
		return false
	}
	implParams := map[string]bool{}
	for _, gp := range g.Params {
		if gp.Kind == syntax.TypeParam {
			implParams[gp.Name] = true
		}
	}
	if len(implParams) == 0 {
		return false
	}
	subst := map[string]*Ty{}
	var matchTy func(pat syntax.Type, val *Ty) bool
	matchTy = func(pat syntax.Type, val *Ty) bool {
		if pat == nil || val == nil {
			return true
		}
		switch p := unparenType(pat).(type) {
		case *syntax.PathType:
			if p.Path == nil || len(p.Path.Segments) == 0 {
				return true
			}
			if p.Path.QSelf == nil && !p.Path.Global && len(p.Path.Segments) == 1 && p.Path.Segments[0].Args == nil {
				nm := p.Path.Segments[0].Name
				if implParams[nm] {
					if prev, ok := subst[nm]; ok && prev != val {
						return true
					}
					subst[nm] = val
					return true
				}
			}
			if !val.known() {
				return true
			}
			last := p.Path.Segments[len(p.Path.Segments)-1]
			if last.Args == nil || last.Args.Paren {
				return true
			}
			k := 0
			for _, a := range last.Args.Args {
				if a.Lifetime != "" || a.AssocName != "" {
					continue
				}
				if a.Type != nil && k < len(val.Args) {
					matchTy(a.Type, val.Args[k])
				}
				k++
			}
		case *syntax.TupleType:
			if !val.known() || val.Def != tupleDef || len(p.Elems) != len(val.Args) {
				return false
			}
			for i, el := range p.Elems {
				if !matchTy(el, val.Args[i]) {
					return false
				}
			}
		case *syntax.RefType:
			if !val.known() || val.Def != refDef || len(val.Args) != 1 {
				return false
			}
			return matchTy(p.Elem, val.Args[0])
		}
		return true
	}
	if !matchTy(im.Item.SelfTy, t) || len(subst) == 0 {
		return false
	}
	checkBounds := func(pname string, bs []syntax.Bound) bool {
		at := subst[pname]
		if at == nil {
			return false
		}
		for _, b := range bs {
			if b.Maybe || b.Trait == nil || len(b.ForLifetimes) > 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args != nil {
				continue
			}
			var btr *TraitDef
			ck.quiet(func() { btr, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) })
			if btr == nil || btr.Mod == nil || btr.Mod.Crate != ck.in.g.main || btr.Item == nil || btr.Item.Auto {
				continue
			}
			if ck.whereNames(btr) {
				continue
			}
			if at.K == TyParam {
				if !ck.paramMayHave(at.Name, btr) {
					return true
				}
			} else if at.known() {
				if at.Def == litIntDef || at.Def == litFloatDef {
					if ck.lacksTraitArgs(at, btr, nil) {
						return true
					}
				} else if at.Def == refDef || at.Def == boxDef || at.Def == ptrDef {
					if ck.noWrapperImplArgs(at, btr, nil) {
						return true
					}
				} else if ck.certainlyNotImplDepth(at, btr, nil, depth+1) {
					return true
				}
			}
		}
		return false
	}
	for _, gp := range g.Params {
		if gp.Kind == syntax.TypeParam && checkBounds(gp.Name, gp.Bounds) {
			return true
		}
	}
	for _, wp := range g.Where {
		if nm := ltSimpleTypeName(wp.Type); implParams[nm] && checkBounds(nm, wp.Bounds) {
			return true
		}
	}
	return false
}

// noWrapperImplArgs is noWrapperImpl that also rejects impls whose trait type
// arguments certainly differ from traitArgs.
func (ck *checker) noWrapperImplArgs(t *Ty, tr *TraitDef, traitArgs []*Ty) bool {
	if tr.Mod == nil || tr.Mod.Crate != ck.in.g.main || tr.Item == nil || tr.Item.Auto {
		return false
	}
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait == tr && !ck.implTraitArgsDiffer(bi, traitArgs) {
			return false
		}
	}
	inner := t.arg(0)
	for _, im := range tr.Impls {
		if im.Item == nil {
			return false
		}
		if ck.implTraitArgsDiffer(im, traitArgs) {
			continue
		}
		st := unparenType(im.Item.SelfTy)
		var elem syntax.Type
		switch s := st.(type) {
		case *syntax.MacroType:
			return false
		case *syntax.PtrType:
			if t.Def != ptrDef || s.Mut != t.Mut {
				continue
			}
			elem = s.Elem
		case *syntax.RefType:
			if t.Def != refDef || s.Mut != t.Mut {
				continue
			}
			elem = s.Elem
		case *syntax.PathType:
			if t.Def != boxDef || im.SelfDef != boxDef {
				continue
			}
			segs := s.Path.Segments
			args := segs[len(segs)-1].Args
			if args == nil || len(args.Args) != 1 || args.Args[0].Type == nil {
				return false
			}
			elem = args.Args[0].Type
		default:
			continue
		}
		if !ck.elemDiffers(im, elem, inner) {
			return false
		}
	}
	return true
}

// selfShapeDiffers reports whether impl im's written tuple or array self type
// certainly differs in arity, length, or element type from t.
func (ck *checker) selfShapeDiffers(im *Impl, t *Ty) bool {
	if im.Item == nil || t == nil || !t.known() {
		return false
	}
	st := unparenType(im.Item.SelfTy)
	switch t.Def {
	case tupleDef:
		tup, ok := st.(*syntax.TupleType)
		if !ok {
			return false
		}
		if len(tup.Elems) != len(t.Args) {
			return true
		}
		for i, e := range tup.Elems {
			if ck.elemDiffers(im, e, t.Args[i]) {
				return true
			}
		}
	case arrayDef:
		arr, ok := st.(*syntax.ArrayType)
		if !ok {
			return false
		}
		if ck.elemDiffers(im, arr.Elem, t.arg(0)) {
			return true
		}
		if t.Len > 0 {
			if l, ok := unparenExpr(arr.Len).(*syntax.LitExpr); ok && l.Kind == syntax.LitInt && l.UOK && int(l.U) != t.Len {
				return true
			}
		}
	}
	return false
}

// resolveBoundTypeArgs resolves the explicit type arguments of a trait bound's
// path in module m (with optional param env).
func (ck *checker) resolveBoundTypeArgs(p *syntax.Path, m *Module, env map[string]*Ty) []*Ty {
	if p == nil || len(p.Segments) == 0 {
		return nil
	}
	ga := p.Segments[len(p.Segments)-1].Args
	if ga == nil || ga.Paren {
		return nil
	}
	var out []*Ty
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
			continue
		}
		var ty *Ty
		ck.quiet(func() { ty = ck.in.resolveTyIn(a.Type, m, env, nil) })
		out = append(out, ty)
	}
	return out
}

// checkTraitArgsBounds checks a written trait path p (in a `where` clause,
// generic param bound, or `impl Trait<Args> for Self`) against tr's declared
// type-parameter bounds. Associated type equality bindings (`Assoc = U`) are
// checked only when a `dyn Trait<Assoc = U>` is used to satisfy a bound
// (checkDynAssocBounds), because in bounds/signatures they are assumptions.
func (ck *checker) checkTraitArgsBounds(tr *TraitDef, p *syntax.Path, fallbackPos syntax.Pos) {
	if ck.noWF || tr == nil || p == nil || len(p.Segments) == 0 {
		return
	}
	ga := p.Segments[len(p.Segments)-1].Args
	if ga == nil || ga.Paren {
		return
	}
	if tr.Mod == nil || tr.Mod.Crate != ck.in.g.main || tr.Item == nil {
		return
	}
	var typeArgs []syntax.Type
	for _, a := range ga.Args {
		if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
			typeArgs = append(typeArgs, a.Type)
		}
	}
	if len(typeArgs) == 0 {
		return
	}
	g := &tr.Item.Generics
	k := 0
	for _, gp := range g.Params {
		if gp.Kind == syntax.LifetimeParam {
			continue
		}
		if k >= len(typeArgs) {
			break
		}
		argAST := typeArgs[k]
		k++
		if gp.Kind != syntax.TypeParam {
			continue
		}
		argTy := ck.resolve(argAST)
		bs := paramBounds(g, gp.Name)
		ck.checkTypeAgainstBounds(argTy, argAST, bs, tr.Mod, fallbackPos)
	}
}

// checkDynAssocBounds checks that the associated type bindings written on a
// trait object (`dyn Tr<Assoc = T>`) satisfy `tr`'s declared bounds on those
// associated types when the trait object is used to prove `Tr`.
func (ck *checker) checkDynAssocBounds(dynTy *Ty, tr *TraitDef, pos syntax.Pos) {
	if dynTy == nil || dynTy.K != TyDyn || tr == nil || len(dynTy.Assoc) == 0 {
		return
	}
	// Check that dynTy actually names tr (or a subtrait of tr).
	matched := false
	for _, dt := range dynTy.Traits {
		if dt == tr || ck.inherits(dt, tr) {
			matched = true
			break
		}
	}
	if !matched {
		return
	}
	if tr.Mod != nil && tr.Mod.Crate == ck.in.g.std {
		if (tr.Name == "Iterator" || tr.Name == "IntoIterator") && dynTy.Assoc["Item"] != nil {
			if a := dynTy.Assoc["Item"]; a.K == TyDyn && (!a.IsImpl || a.MaybeUnsized) || a.known() && unsizedDef(a.Def) {
				ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(a))
			}
		}
		return
	}
	if tr.Item == nil {
		return
	}
	for assocName, argTy := range dynTy.Assoc {
		if argTy == nil {
			continue
		}
		var decl *syntax.TypeAliasItem
		var owner *TraitDef
		for _, st := range ck.allSupertraits(tr) {
			if st.Item == nil {
				continue
			}
			if d := assocTypeDecl(st, assocName); d != nil {
				decl, owner = d, st
				break
			}
		}
		if decl == nil || owner == nil {
			continue
		}
		bs := append([]syntax.Bound(nil), decl.Bounds...)
		for _, w := range owner.Item.Generics.Where {
			if selfAssocType(w.Type, assocName, owner.Name) {
				bs = append(bs, w.Bounds...)
			}
		}
		if !maybeSizedBounds(bs) {
			if argTy.K == TyDyn && !argTy.IsImpl || argTy.known() && unsizedDef(argTy.Def) {
				ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(argTy))
			} else if argTy.K == TyParam && ck.maybeUnsizedParam(argTy.Name) {
				ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", argTy.Name)
			}
		}
		ck.checkTypeAgainstBounds(argTy, nil, bs, owner.Mod, pos)
	}
}

// checkAssocTypeArgs checks GAT arguments on `<T as Tr>::Assoc<Args>` against
// `type Assoc<P: Bounds>` in trait tr.
func (ck *checker) checkAssocTypeArgs(tr *TraitDef, p *syntax.Path) {
	if ck.noWF || tr == nil || tr.Item == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main || len(p.Segments) == 0 {
		return
	}
	last := p.Segments[len(p.Segments)-1]
	if last.Args == nil || last.Args.Paren {
		return
	}
	decl := assocTypeDecl(tr, last.Name)
	if decl == nil || len(decl.Generics.Params) == 0 {
		return
	}
	var typeArgs []syntax.Type
	for _, a := range last.Args.Args {
		if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
			typeArgs = append(typeArgs, a.Type)
		}
	}
	k := 0
	for _, gp := range decl.Generics.Params {
		if gp.Kind == syntax.LifetimeParam {
			continue
		}
		if k >= len(typeArgs) {
			break
		}
		argAST := typeArgs[k]
		k++
		if gp.Kind != syntax.TypeParam {
			continue
		}
		pos := p.Pos
		if tp := typePos(argAST); tp.Line > 0 {
			pos = tp
		}
		bs := paramBounds(&decl.Generics, gp.Name)
		if !maybeSizedBounds(bs) {
			if u := ck.unsizedTy(argAST); u != nil {
				ck.unsizedErr(u, argAST, pos)
			}
		}
		argTy := ck.resolve(argAST)
		ck.checkTypeAgainstBounds(argTy, argAST, bs, tr.Mod, pos)
	}
}

// checkTypeAgainstBounds checks resolved type argTy (with optional syntax argAST)
// against trait bounds bs resolved in module m, reporting E0277 at pos.
func (ck *checker) checkTypeAgainstBounds(argTy *Ty, argAST syntax.Type, bs []syntax.Bound, m *Module, pos syntax.Pos) {
	if argTy == nil {
		return
	}
	for _, b := range bs {
		if b.Maybe || b.Trait == nil || b.Const || b.Async {
			continue
		}
		var btr *TraitDef
		ck.quiet(func() { btr, _ = ck.in.resolvePathIn(b.Trait, nsType, m, nil).(*TraitDef) })
		if btr == nil {
			continue
		}
		if ck.isMarker(btr) {
			if c := ck.autoCulprit(argTy, btr.Name); c != nil {
				ck.autoErr(pos, c)
			}
			continue
		}
		if btr.Mod != nil && btr.Mod.Crate == ck.in.g.std && fnTraitNames[btr.Name] {
			if ck.certainlyNotCallable(argTy, 0) || (argTy.K == TyParam && !ck.paramMayHave(argTy.Name, btr)) {
				ck.errorf(pos, "E0277", "expected an `%s` closure, found `%s`", btr.Name, diagTypeName(argTy))
			}
			continue
		}
		if b.Trait.Segments[len(b.Trait.Segments)-1].Args != nil {
			// Bound with type arguments (e.g. `Foo<usize>`).
			targs := ck.resolveBoundTypeArgs(b.Trait, m, nil)
			if len(targs) > 0 && ck.lacksTraitArgs(argTy, btr, targs) {
				ck.boundErr(pos, argTy, btr)
			}
			continue
		}
		if ck.lacksTrait(argTy, btr) {
			ck.boundErr(pos, argTy, btr)
		}
	}
}

// checkRpitTraitBounds checks that a function returning `-> impl Trait`
// returns a value satisfying the trait bounds in `it.Bounds`.
func (ck *checker) checkRpitTraitBounds(it *syntax.ImplTraitType, got *Ty, body *syntax.BlockExpr) {
	if it == nil || body == nil {
		return
	}
	hasRetExpr := false
	var bareRets []syntax.Pos
	visitSyntax(body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ClosureExpr, *syntax.FnItem:
			return false
		case *syntax.BlockExpr:
			if x != body && (x.Async || x.Const) {
				return false
			}
		case *syntax.ReturnExpr:
			if x.X == nil {
				bareRets = append(bareRets, x.Pos)
			} else {
				hasRetExpr = true
			}
		}
		return true
	})
	pos := it.Pos
	if pos.Line == 0 {
		pos = body.Pos
	}
	for _, rp := range bareRets {
		p := rp
		if pos.Line > 0 {
			p = pos
		}
		ck.checkRpitValAgainstBounds(it.Bounds, unitTy, false, p, ck.mod)
	}
	if got == nil || got.K == TyInfer || got.K == TyDyn {
		return
	}
	if isNever(got) {
		if hasRetExpr || len(bareRets) > 0 {
			return
		}
		ck.checkRpitValAgainstBounds(it.Bounds, got, true, pos, ck.mod)
		return
	}
	ck.checkRpitValAgainstBounds(it.Bounds, got, false, pos, ck.mod)
}

func (ck *checker) checkRpitValAgainstBounds(bs []syntax.Bound, val *Ty, isNeverVal bool, pos syntax.Pos, m *Module) {
	for _, b := range bs {
		if b.Maybe || b.Trait == nil || b.Const || b.Async {
			continue
		}
		var tr *TraitDef
		ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, m, nil).(*TraitDef) })
		if tr == nil {
			continue
		}
		if isNeverVal {
			// `!` implements Copy, Clone, Debug, Display, Send, Sync, Unpin,
			// PartialEq, Eq, PartialOrd, Ord, Hash, Error, etc., but NOT user
			// traits (without blanket impls) or Future / Iterator / IntoIterator.
			if tr.Mod != nil && tr.Mod.Crate == ck.in.g.main {
				if !ck.hasBlanketFor(tr) && tr.Item != nil && !tr.Item.Auto {
					ck.boundErr(pos, val, tr)
				}
			} else if tr.Mod != nil && tr.Mod.Crate == ck.in.g.std {
				switch tr.Name {
				case "Future":
					ck.errorf(pos, "E0277", "`!` is not a future")
				case "Iterator", "IntoIterator":
					ck.errorf(pos, "E0277", "`!` is not an iterator")
				}
			}
			continue
		}
		if ck.isMarker(tr) {
			if c := ck.autoCulprit(val, tr.Name); c != nil {
				ck.autoErr(pos, c)
			}
			continue
		}
		if tr.Mod != nil && tr.Mod.Crate == ck.in.g.std && fnTraitNames[tr.Name] {
			if ck.certainlyNotCallable(val, 0) {
				ck.errorf(pos, "E0277", "expected an `%s` closure, found `%s`", tr.Name, diagTypeName(val))
			}
			continue
		}
		targs := ck.resolveBoundTypeArgs(b.Trait, m, nil)
		if ck.lacksTraitArgs(val, tr, targs) {
			ck.boundErr(pos, val, tr)
		}
	}
}

// checkImplRpititBounds checks impl methods with concrete return types against
// trait methods declaring `-> impl Trait` (RPITIT).
func (ck *checker) checkImplRpititBounds(it *syntax.ImplItem, td *TraitDef) {
	if td == nil || td.Item == nil {
		return
	}
	for _, sub := range it.Items {
		fn, ok := sub.(*syntax.FnItem)
		if !ok || fn.Sig.Ret == nil || fn.Sig.Async {
			continue
		}
		if _, isImpl := unparenType(fn.Sig.Ret).(*syntax.ImplTraitType); isImpl {
			continue
		}
		decl := td.Fns[fn.Name]
		if decl == nil || decl.Item == nil || decl.Item.Sig.Ret == nil {
			continue
		}
		declImpl, ok := unparenType(decl.Item.Sig.Ret).(*syntax.ImplTraitType)
		if !ok {
			continue
		}
		retTy := ck.resolve(fn.Sig.Ret)
		if retTy == nil || retTy.K == TyInfer || retTy.K == TyDyn {
			continue
		}
		pos := typePos(fn.Sig.Ret)
		if pos.Line == 0 {
			pos = fn.Pos
		}
		ck.checkRpitValAgainstBounds(declImpl.Bounds, retTy, isNever(retTy), pos, td.Mod)
	}
}

// checkDynCoerce reports E0277 when a pointer/reference/Box/DST-struct coercion
// targets a concrete trait object `dyn Tr` (`!wantInner.IsImpl`) and the source
// inner type is either unsized or certainly does not implement `Tr`.
func (ck *checker) checkDynCoerce(pos syntax.Pos, got, want *Ty) {
	if got == nil || want == nil || isNever(got) {
		return
	}
	g, w := got, want
	peeled := false
	for range 4 {
		if !g.known() || !w.known() {
			break
		}
		switch {
		case g.Def == refDef && w.Def == refDef:
			g, w, peeled = g.arg(0), w.arg(0), true
		case g.Def == ptrDef && w.Def == ptrDef:
			g, w, peeled = g.arg(0), w.arg(0), true
		case g.Def == boxDef && w.Def == boxDef:
			g, w, peeled = g.arg(0), w.arg(0), true
		case g.Def == w.Def && g.Def.Mod != nil && g.Def.Mod.Crate == ck.in.g.main && len(g.Args) > 0 && len(g.Args) == len(w.Args):
			last := len(w.Args) - 1
			if w.Args[last] != nil && w.Args[last].K == TyDyn && !w.Args[last].IsImpl {
				g, w, peeled = g.Args[last], w.Args[last], true
				continue
			}
			return
		default:
			goto done
		}
	}
done:
	if !peeled || g == nil || w == nil || w.K != TyDyn || w.IsImpl || len(w.Traits) == 0 {
		return
	}
	if g.K == TyDyn {
		// `Box<impl Tr + ?Sized>` cannot unsize to `Box<dyn Tr>`.
		if g.IsImpl && g.MaybeUnsized {
			ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(g))
		}
		return
	}
	if g.K == TyParam {
		if ck.maybeUnsizedParam(g.Name) {
			ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", g.Name)
		}
		return
	}
	if isNever(g) {
		return
	}
	if g.known() && unsizedDef(g.Def) {
		ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(g))
		return
	}
	for i, tr := range w.Traits {
		if ck.isMarker(tr) {
			if c := ck.autoCulprit(g, tr.Name); c != nil {
				ck.autoErr(pos, c)
			}
			continue
		}
		if tr.Mod != nil && tr.Mod.Crate == ck.in.g.std && fnTraitNames[tr.Name] {
			if ck.certainlyNotCallable(g, 0) {
				ck.errorf(pos, "E0277", "expected an `%s` closure, found `%s`", tr.Name, diagTypeName(g))
			}
			continue
		}
		var targs []*Ty
		if i == 0 && len(w.TraitArgs) > 0 {
			targs = w.TraitArgs
		}
		if ck.lacksTraitArgs(g, tr, targs) {
			ck.boundErr(pos, g, tr)
		}
	}
}

// checkAdtTypeArgs checks resolved type arguments args against user ADT d's
// declared type-parameter bounds (e.g. via type alias instantiation or struct
// literal inference).
func (ck *checker) checkAdtTypeArgs(d *TypeDef, args []*Ty, pos syntax.Pos) {
	if ck.noWF || d == nil || d.Mod == nil || d.Mod.Crate != ck.in.g.main || len(args) == 0 {
		return
	}
	g := adtGenerics(d)
	if g == nil {
		return
	}
	k := 0
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			continue
		}
		if k >= len(args) {
			break
		}
		a := args[k]
		k++
		if p.Kind != syntax.TypeParam || a == nil {
			continue
		}
		bs := paramBounds(g, p.Name)
		if !maybeSizedBounds(bs) {
			if a.K == TyDyn && !a.IsImpl || a.known() && unsizedDef(a.Def) {
				ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(a))
			}
		}
		ck.checkTypeAgainstBounds(a, nil, bs, d.Mod, pos)
	}
}

// checkAssocFnBounds checks trait bounds on a call to an inherent associated
// function (`Type::new(arg)`) when there is a single inherent impl defining
// that function on Type.
func (ck *checker) checkAssocFnBounds(d *assocItem, e *syntax.CallExpr, args []*Ty) {
	if d == nil || d.Trait != nil || !d.Ty.known() {
		return
	}
	td := d.Ty.Def
	if td.Mod == nil || td.Mod.Crate != ck.in.g.main {
		return
	}
	var foundIm *Impl
	var foundFn *FnDef
	for _, im := range td.Impls {
		if im.Trait != nil {
			continue
		}
		if f, ok := im.Fns[d.Name]; ok {
			if foundFn != nil {
				return // multiple inherent impls define this name
			}
			foundIm, foundFn = im, f
		}
	}
	if foundFn == nil || foundFn.Item == nil || foundIm == nil || foundIm.Item == nil {
		return
	}
	sig := &foundFn.Item.Sig
	if sig.SelfParam != nil {
		return
	}
	// Collect all type params from impl and fn, bind them from args and d.Ty.Args.
	bound := map[string]*Ty{}
	at := map[string]syntax.Pos{}
	// Bind from explicit type args on the Self type path (`Type::<Args>::new`).
	if pt, ok := unparenType(foundIm.SelfAST).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
		if ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args; ga != nil && !ga.Paren {
			k := 0
			for _, a := range ga.Args {
				if a.Lifetime != "" || a.AssocName != "" {
					continue
				}
				if k < len(d.Ty.Args) && d.Ty.Args[k] != nil {
					if name := bareParam(a.Type); name != "" && isTypeParam(&foundIm.Item.Generics, name) {
						bound[name] = d.Ty.Args[k]
						at[name] = startPos(e.Fn)
					}
				}
				k++
			}
		}
	}
	// Bind from call arguments matching bare type params of impl or fn.
	for i, p := range sig.Params {
		if i >= len(args) {
			break
		}
		t, a := p.Type, args[i]
		for {
			if r, ok := t.(*syntax.RefType); ok && a.known() && a.Def == refDef {
				t, a = r.Elem, a.arg(0)
				continue
			}
			break
		}
		name := bareParam(t)
		if name == "" {
			continue
		}
		if isTypeParam(&foundIm.Item.Generics, name) || isTypeParam(&sig.Generics, name) {
			if _, seen := bound[name]; !seen {
				bound[name] = a
				at[name] = startPos(e.Args[i])
			}
		}
	}
	// Bind explicit turbofish on the function segment.
	if pe, ok := e.Fn.(*syntax.PathExpr); ok && len(pe.Path.Segments) > 0 {
		if ga := pe.Path.Segments[len(pe.Path.Segments)-1].Args; ga != nil && !ga.Paren {
			own := typeParamNames(&sig.Generics)
			k := 0
			for _, g := range ga.Args {
				if g.Lifetime != "" || g.AssocName != "" || g.Type == nil {
					continue
				}
				if k < len(own) {
					if _, infer := g.Type.(*syntax.InferType); !infer {
						bound[own[k]] = ck.resolve(g.Type)
						at[own[k]] = typePos(g.Type)
					}
				}
				k++
			}
		}
	}
	for name, a := range bound {
		if a == nil {
			continue
		}
		var bs []syntax.Bound
		if isTypeParam(&foundIm.Item.Generics, name) {
			bs = append(bs, paramBounds(&foundIm.Item.Generics, name)...)
		}
		if isTypeParam(&sig.Generics, name) {
			bs = append(bs, paramBounds(&sig.Generics, name)...)
		}
		ck.checkTypeAgainstBounds(a, nil, bs, foundIm.Mod, at[name])
	}
}

// checkMethodCallBounds checks method-level turbofish `Sized` and trait bounds
// as well as method `where` clauses on `Self` or concrete types when a unique
// method candidate resolves for `e`.
func (ck *checker) checkMethodCallBounds(e *syntax.MethodCallExpr, recv, b *Ty) {
	if !b.known() {
		return
	}
	d := b.Def
	var foundFn *FnDef
	var foundMod *Module
	var selfForWhere *Ty
	// 1. Check inherent impls on d first.
	for _, im := range d.Impls {
		if im.Trait != nil {
			continue
		}
		if f, ok := im.Fns[e.Method]; ok {
			if foundFn != nil {
				return
			}
			foundFn, foundMod, selfForWhere = f, im.Mod, b
		}
	}
	// 2. If no inherent method, look for a unique user-trait impl on d or blanket impl.
	if foundFn == nil {
		candDefs := []*TypeDef{d}
		if d == litIntDef {
			candDefs = nil
			for _, id := range intDefs {
				if id != nil && id != litIntDef {
					candDefs = append(candDefs, id)
				}
			}
		}
		for _, cd := range candDefs {
			for _, im := range cd.Impls {
				if im.Trait == nil || im.Trait.Mod == nil || im.Trait.Mod.Crate != ck.in.g.main {
					continue
				}
				f := im.Fns[e.Method]
				if f == nil {
					f = im.Trait.Fns[e.Method]
				}
				if f != nil {
					if foundFn != nil {
						return
					}
					st := b
					if d == litIntDef {
						st = defTy(cd)
					}
					foundFn, foundMod, selfForWhere = f, im.Mod, st
				}
			}
		}
		for _, bi := range ck.in.g.blanketImpls {
			if bi.Trait == nil || bi.Trait.Mod == nil || bi.Trait.Mod.Crate != ck.in.g.main {
				continue
			}
			f := bi.Fns[e.Method]
			if f == nil {
				f = bi.Trait.Fns[e.Method]
			}
			if f != nil {
				if foundFn != nil {
					return
				}
				// Blanket impl `impl<T> Bar for T` binds Self to recv (before autoderef
				// if recv is e.g. fnItemDef, or b otherwise).
				st := b
				if recv.known() && recv.Def == fnItemDef {
					st = recv
				}
				foundFn, foundMod, selfForWhere = f, bi.Mod, st
			}
		}
	}
	if foundFn == nil || foundFn.Item == nil {
		return
	}
	sig := &foundFn.Item.Sig
	g := &sig.Generics
	env := map[string]*Ty{"Self": selfForWhere}
	at := map[string]syntax.Pos{}
	// Bind explicit turbofish type args on the method call.
	if e.Turbo != nil && !e.Turbo.Paren {
		own := typeParamNames(g)
		k := 0
		for _, a := range e.Turbo.Args {
			if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
				continue
			}
			if k < len(own) {
				if !declaredMaybeSized(g, own[k]) {
					if u := ck.unsizedTy(a.Type); u != nil {
						ck.unsizedErr(u, a.Type, typePos(a.Type))
					} else if u := ck.maybeUnsizedArg(a.Type); u != nil {
						ck.unsizedErr(u, a.Type, typePos(a.Type))
					}
				}
				if _, infer := a.Type.(*syntax.InferType); !infer {
					env[own[k]] = ck.resolve(a.Type)
					at[own[k]] = typePos(a.Type)
				}
			}
			k++
		}
	}
	// Check inline bounds of turbofish-bound type parameters.
	for name, argTy := range env {
		if name == "Self" || argTy == nil {
			continue
		}
		pos := at[name]
		if pos.Line == 0 {
			pos = e.Pos
		}
		for _, bd := range paramBounds(g, name) {
			if bd.Maybe || bd.Trait == nil || bd.Const || bd.Async {
				continue
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(bd.Trait, nsType, foundMod, nil).(*TraitDef) })
			if tr == nil {
				continue
			}
			if ck.isMarker(tr) {
				if c := ck.autoCulprit(argTy, tr.Name); c != nil {
					ck.autoErr(pos, c)
				}
				continue
			}
			targs := ck.resolveBoundTypeArgs(bd.Trait, foundMod, env)
			if ck.lacksTraitArgs(argTy, tr, targs) {
				ck.boundErr(pos, argTy, tr)
			}
		}
	}
	// Check `where` clauses on `Self` or concrete types (e.g. `where Self: Foo`,
	// `where X: Foo<U>`).
	for _, w := range g.Where {
		if len(w.ForLifetimes) > 0 || w.Type == nil {
			continue
		}
		var subj *Ty
		ck.quiet(func() { subj = ck.in.resolveTyIn(w.Type, foundMod, env, selfForWhere) })
		if subj == nil || subj.K == TyInfer || subj.K == TyParam {
			continue
		}
		wherePos := e.Pos
		if e.Turbo != nil && !e.Turbo.Paren {
			for _, ta := range e.Turbo.Args {
				if ta.Lifetime == "" && ta.AssocName == "" && ta.Type != nil {
					if tp := typePos(ta.Type); tp.Line > 0 {
						wherePos = tp
						break
					}
				}
			}
		}
		for _, bd := range w.Bounds {
			if bd.Maybe || bd.Trait == nil || bd.Const || bd.Async {
				continue
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(bd.Trait, nsType, foundMod, nil).(*TraitDef) })
			if tr == nil {
				continue
			}
			if ck.isMarker(tr) {
				if c := ck.autoCulprit(subj, tr.Name); c != nil {
					ck.autoErr(wherePos, c)
				}
				continue
			}
			targs := ck.resolveBoundTypeArgs(bd.Trait, foundMod, env)
			if ck.lacksTraitArgs(subj, tr, targs) {
				ck.boundErr(wherePos, subj, tr)
			}
		}
	}
}

// hasPackedAttr reports whether attrs includes `#[repr(packed)]` or `#[repr(packed(N))]`.
func hasPackedAttr(attrs []syntax.Attr) bool {
	for _, a := range attrs {
		if a.Path != "repr" {
			continue
		}
		for _, t := range a.Tokens {
			if t.Kind == syntax.Ident && t.Text == "packed" {
				return true
			}
		}
	}
	return false
}

// markAPIT marks an argument-position `impl Trait` type (including behind
// references/Box) with IsAPIT = true so auto-trait checks know its auto traits
// do not leak.
func markAPIT(ast syntax.Type, ty *Ty) {
	if ast == nil || ty == nil {
		return
	}
	ast = unparenType(ast)
	switch a := ast.(type) {
	case *syntax.ImplTraitType:
		if ty.K == TyDyn && ty.IsImpl {
			ty.IsAPIT = true
		}
	case *syntax.RefType:
		if ty.known() && ty.Def == refDef {
			markAPIT(a.Elem, ty.arg(0))
		}
	case *syntax.PathType:
		if ty.known() && ty.Def == boxDef && len(a.Path.Segments) > 0 {
			if ga := a.Path.Segments[len(a.Path.Segments)-1].Args; ga != nil && !ga.Paren && len(ga.Args) == 1 && ga.Args[0].Type != nil {
				markAPIT(ga.Args[0].Type, ty.arg(0))
			}
		}
	}
}

// checkMainTermination checks that crate-root `fn main() -> Ret` has a return
// type that may implement `std::process::Termination` (E0277).
func (ck *checker) checkMainTermination(fn *syntax.FnItem) {
	if fn == nil || fn.Name != "main" || fn.Sig.Ret == nil || ck.mod != ck.in.g.main.Root {
		return
	}
	if ck.in.g.crateType != "" && ck.in.g.crateType != "bin" {
		return
	}
	for _, a := range ck.crateAttrs {
		if a.Path == "no_main" || a.Path == "crate_type" {
			return
		}
	}
	for _, a := range fn.Attrs {
		if a.Path == "test" || a.Path == "no_mangle" {
			return
		}
	}
	pos := typePos(fn.Sig.Ret)
	if pos.Line == 0 {
		pos = fn.Sig.NamePos
	}
	termTr := ck.stdTrait("process", "Termination")
	if it, ok := unparenType(fn.Sig.Ret).(*syntax.ImplTraitType); ok {
		for _, b := range it.Bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if tr == nil || (termTr != nil && (tr == termTr || ck.inherits(tr, termTr))) {
				return
			}
		}
		ck.errorf(pos, "E0277", "`main` has invalid return type `impl Trait`")
		return
	}
	ret := ck.resolve(fn.Sig.Ret)
	if ret == nil || ret.K == TyInfer || ret.K == TyParam || ret.K == TyDyn || isNever(ret) {
		return
	}
	if termTr != nil && ck.lacksStdTrait(ret, termTr) {
		ck.errorf(pos, "E0277", "`main` has invalid return type `%s`", diagTypeName(ret))
	}
}

// checkGlobalAllocator reports E0277 when a `#[global_allocator]` static has a
// type that certainly does not implement `GlobalAlloc`.
func (ck *checker) checkGlobalAllocator(it *syntax.StaticItem) {
	hasGA := false
	for _, a := range it.Attrs {
		if a.Path == "global_allocator" {
			hasGA = true
			break
		}
	}
	if !hasGA {
		return
	}
	t := ck.resolve(it.Type)
	if !t.known() {
		return
	}
	d := t.Def
	switch {
	case scalarTy(t) || d == strDef || d == stringDef || d == tupleDef || d == arrayDef || d == sliceDef || d == vecDef || d == optionDef || d == resultDef || d == fnItemDef || d == closureDef || d == futureDef || d == refDef:
		ck.errorf(typePos(it.Type), "E0277", "the trait bound `%s: GlobalAlloc` is not satisfied", diagTypeName(t))
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion):
		// Check if any impl of a trait named GlobalAlloc exists for d or blanket.
		isGA := func(im *Impl) bool {
			if im.Trait != nil && im.Trait.Name == "GlobalAlloc" {
				return true
			}
			if im.Item != nil && im.Item.Trait != nil && len(im.Item.Trait.Segments) > 0 {
				return im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1].Name == "GlobalAlloc"
			}
			return false
		}
		for _, im := range d.Impls {
			if isGA(im) {
				return
			}
		}
		for _, im := range ck.in.g.userImpls {
			if isGA(im) && (im.SelfDef == d || im.SelfDef == nil) {
				return
			}
		}
		for _, bi := range ck.in.g.blanketImpls {
			if isGA(bi) {
				return
			}
		}
		// GlobalAlloc may be an unresolved std stub (not added to d.Impls),
		// so also scan the file's AST for `impl GlobalAlloc for <d>` or blanket.
		foundAST := false
		if ck.file != nil {
			visitSyntax(ck.file, func(n any) bool {
				if foundAST {
					return false
				}
				im, ok := n.(*syntax.ImplItem)
				if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 || im.Negative {
					return true
				}
				if im.Trait.Segments[len(im.Trait.Segments)-1].Name != "GlobalAlloc" {
					return true
				}
				if !ck.in.cfgAttrs(im.Attrs) {
					return false
				}
				if pt, ok := unparenType(im.SelfTy).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
					last := pt.Path.Segments[len(pt.Path.Segments)-1].Name
					if last == d.Name || isTypeParam(&im.Generics, last) {
						foundAST = true
						return false
					}
				}
				return true
			})
		}
		if foundAST {
			return
		}
		ck.errorf(typePos(it.Type), "E0277", "the trait bound `%s: GlobalAlloc` is not satisfied", diagTypeName(t))
	}
}

// isUnsafeFnExpr reports whether expr names an unsafe function item (or
// `std::mem::transmute` / `core::mem::transmute`), which never implements
// `Fn` / `FnMut` / `FnOnce` / `AsyncFn*`.
func (ck *checker) isUnsafeFnExpr(e syntax.Expr) bool {
	if e == nil {
		return false
	}
	e = unparenExpr(e)
	for {
		r, ok := e.(*syntax.RefExpr)
		if !ok {
			break
		}
		e = unparenExpr(r.X)
	}
	pe, ok := e.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	if fd, ok := ent.(*FnDef); ok && fd.Item != nil {
		return fd.Item.Sig.Unsafe || fd.Foreign && !fd.Item.Sig.Safe
	}
	if ne, ok := ent.(*nativeFnEntity); ok {
		switch ne.Name {
		case "transmute", "transmute_copy", "zeroed", "uninitialized", "read", "write", "copy", "copy_nonoverlapping", "drop_in_place":
			return true
		}
	}
	// Fallback for `std::mem::transmute` / `core::intrinsics::transmute` even if not a nativeFnEntity.
	last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
	if last == "transmute" && len(pe.Path.Segments) >= 2 {
		prev := pe.Path.Segments[len(pe.Path.Segments)-2].Name
		if prev == "mem" || prev == "intrinsics" {
			return true
		}
	}
	return false
}

// isUnsafeFnArg checks if the argument binding generic parameter `name` in
// `sig` is an unsafe function expression.
func (ck *checker) isUnsafeFnArg(argExprs []syntax.Expr, sig *syntax.FnSig, name string) bool {
	for i, p := range sig.Params {
		if i >= len(argExprs) {
			break
		}
		t := p.Type
		for {
			if r, ok := t.(*syntax.RefType); ok {
				t = r.Elem
				continue
			}
			break
		}
		if _, isImpl := t.(*syntax.ImplTraitType); isImpl {
			if name == "impl#"+string(rune('0'+i)) || len(name) > 5 && name[:5] == "impl#" {
				if ck.isUnsafeFnExpr(argExprs[i]) {
					return true
				}
			}
		} else if bareParam(t) == name {
			return ck.isUnsafeFnExpr(argExprs[i])
		}
	}
	return false
}

// collectLet checks `let x: Want = iter.collect();`.
func (ck *checker) collectLet(init syntax.Expr, want *Ty) {
	m, ok := unparenExpr(init).(*syntax.MethodCallExpr)
	if !ok || m.Method != "collect" || len(m.Args) != 0 || m.Turbo != nil {
		return
	}
	ck.checkCollectTarget(m, want)
}

// checkCollectTarget reports E0277 when `iter.collect()` targets a type that
// certainly cannot be built from that iterator: an array `[T; N]`, a slice
// `[T]`, or `Vec<W>` when the iterator's element type certainly mismatches `W`.
func (ck *checker) checkCollectTarget(m *syntax.MethodCallExpr, want *Ty) {
	if !want.known() {
		return
	}
	switch want.Def {
	case arrayDef:
		ck.errorf(m.Pos, "E0277", "an array of type `%s` cannot be built directly from an iterator", diagTypeName(want))
	case sliceDef:
		ck.errorf(m.Pos, "E0277", "a slice of type `%s` cannot be built since `%s` has no definite size", diagTypeName(want), diagTypeName(want))
	case vecDef:
		wElem := want.arg(0)
		if !wElem.known() {
			return
		}
		gotElem := ck.collectIterItem(m.Recv)
		if !gotElem.known() {
			return
		}
		if collectElemMismatch(gotElem, wElem) {
			ck.errorf(m.Pos, "E0277", "a value of type `%s` cannot be built from an iterator over elements of type `%s`", diagTypeName(want), diagTypeName(gotElem))
		}
	}
}

// collectIterItem returns the certain element type produced by iterator expr e,
// or nil when unknown.
func (ck *checker) collectIterItem(e syntax.Expr) *Ty {
	m, ok := unparenExpr(e).(*syntax.MethodCallExpr)
	if !ok || len(m.Args) != 0 {
		return nil
	}
	rt := ck.exprTys[m.Recv]
	if !rt.known() {
		return nil
	}
	switch m.Method {
	case "iter":
		b := derefBase(rt)
		if b.known() && (b.Def == vecDef || b.Def == sliceDef || b.Def == arrayDef) && b.arg(0) != nil {
			return defTy(refDef, b.arg(0))
		}
	case "into_iter":
		if rt.Def == refDef {
			in := rt.arg(0)
			if in.known() && (in.Def == vecDef || in.Def == sliceDef || in.Def == arrayDef) && in.arg(0) != nil {
				r := defTy(refDef, in.arg(0))
				r.Mut = rt.Mut
				return r
			}
		} else if (rt.Def == vecDef || rt.Def == arrayDef) && rt.arg(0) != nil {
			return rt.arg(0)
		}
	}
	return nil
}

// collectElemMismatch reports whether iterator element type got certainly
// cannot satisfy `Vec<want>: FromIterator<got>` (no implicit coercion applies
// to `FromIterator::Item`).
func collectElemMismatch(got, want *Ty) bool {
	if !got.known() || !want.known() {
		return false
	}
	if got.Def == fnItemDef && want.Def == fnPtrDef {
		return true
	}
	if got.Def == refDef && want.Def != refDef {
		return true
	}
	if got.Def != refDef && want.Def == refDef {
		return true
	}
	if got.Def == tupleDef && want.Def == tupleDef && len(got.Args) == len(want.Args) {
		for i := range got.Args {
			if collectElemMismatch(got.Args[i], want.Args[i]) {
				return true
			}
		}
		return false
	}
	return tyHeadsDiffer(got, want)
}
