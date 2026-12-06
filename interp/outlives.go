package interp

import (
	"reflect"

	"github.com/TechDufus/go-rust/syntax"
)

// Type parameters that must outlive 'static (E0310) or a named lifetime 'a
// (E0309). A bare type parameter T (or `Self` in a trait, or an `impl Trait`
// parameter) meets `T: 'r` through its declared bounds (`T: 'r`, `T: 'static`,
// where clauses, `T: Any`, traits with `'static` or `'r` supertraits, or
// opaque bounds) or through well-formedness of types in scope.
//
// Checked sites:
// - `&'static T` and `Bar<U>` (where `struct Bar<T: 'static>`) in struct/enum
//   fields and `let` annotations (E0310);
// - impl associated types (`type Out = &'a T;`, `type Out = RefOk<'a, T>;`,
//   `type Item<'a> = &'a mut T;`) (E0309/E0310);
// - `TypeId::of::<T>()` and calls to generic functions with `T: 'static` or
//   `T: 'a` bounds, including `impl Trait` parameters passed to `impl Trait + 'static`
//   (E0309/E0310);
// - trait object coercions (`Box::new(v)`, `Box::new(v) as Box<dyn ...>`,
//   `x: Box<T>`, struct fields `Box<dyn ...>`) and `impl Trait + 'r` / `+ 'static`
//   return tails (E0309/E0310).

// staticOK reports whether the type parameter name is known to outlive
// 'static, or whether the checker cannot tell.
func (ck *checker) staticOK(name string, inBody bool) bool {
	return ck.paramOutlives(name, "'static", inBody)
}

// paramOutlives reports whether type parameter `name` (or `"Self"` in a trait
// default method) is known to outlive `targetLt`, or whether the checker
// cannot prove otherwise.
func (ck *checker) paramOutlives(name, targetLt string, inBody bool) bool {
	if targetLt == "" || targetLt == "'_" {
		return true
	}

	// Build transitive lifetime outlives relation from genericDecls.
	ltOut := map[string]map[string]bool{}
	allLts := map[string]bool{"'static": true, targetLt: true}
	addLt := func(a, b string) {
		if a == "" || b == "" {
			return
		}
		allLts[a] = true
		allLts[b] = true
		if ltOut[a] == nil {
			ltOut[a] = map[string]bool{}
		}
		ltOut[a][b] = true
	}
	for _, g := range ck.genericDecls {
		for _, p := range g.Params {
			if p.Kind == syntax.LifetimeParam {
				allLts[p.Name] = true
				for _, b := range p.Bounds {
					if b.Lifetime != "" && b.Lifetime != "use" {
						addLt(p.Name, b.Lifetime)
					}
				}
			}
		}
		for _, w := range g.Where {
			if w.Lifetime != "" {
				for _, b := range w.Bounds {
					if b.Lifetime != "" && b.Lifetime != "use" {
						addLt(w.Lifetime, b.Lifetime)
					}
				}
			}
		}
	}
	// Collect WF-implied lifetime outlives from impl SelfTy and curSig.
	if ck.implSelf != nil {
		collectTypeLtOutlives(ck.implSelf, addLt)
	}
	if inBody && ck.curSig != nil {
		if ck.curSig.SelfParam != nil && ck.curSig.SelfParam.Type != nil {
			collectTypeLtOutlives(ck.curSig.SelfParam.Type, addLt)
		}
		for _, p := range ck.curSig.Params {
			collectTypeLtOutlives(p.Type, addLt)
		}
		if ck.curSig.Ret != nil {
			collectTypeLtOutlives(ck.curSig.Ret, addLt)
		}
	}
	// Transitive closure.
	var lts []string
	for l := range allLts {
		lts = append(lts, l)
		addLt(l, l)
		addLt("'static", l)
	}
	for _, k := range lts {
		for _, i := range lts {
			if !ltOut[i][k] {
				continue
			}
			for _, j := range lts {
				if ltOut[k][j] {
					addLt(i, j)
				}
			}
		}
	}
	reaches := func(lt string) bool {
		return lt == "'static" || lt == targetLt || ltOut[lt][targetLt]
	}

	// Check WF-implied `name: 'r` from implSelf, impl Trait args, and (if inBody) curSig.
	if ck.implSelf != nil && ck.typeImpliesParamOutlives(ck.implSelf, name, targetLt, reaches) {
		return true
	}
	if ck.curImpl != nil && ck.curImpl.Trait != nil {
		for _, s := range ck.curImpl.Trait.Segments {
			if s.Args == nil {
				continue
			}
			for _, a := range s.Args.Args {
				if a.Type != nil && ck.typeImpliesParamOutlives(a.Type, name, targetLt, reaches) {
					return true
				}
			}
		}
	}
	if inBody && ck.curSig != nil {
		if ck.curSig.SelfParam != nil {
			if ck.curSig.SelfParam.Type != nil && ck.typeImpliesParamOutlives(ck.curSig.SelfParam.Type, name, targetLt, reaches) {
				return true
			}
			if ck.curSig.SelfParam.Ref && ck.curSig.SelfParam.Lifetime != "" && reaches(ck.curSig.SelfParam.Lifetime) {
				if ck.implSelf != nil && typeMentionsParamDirectly(ck.implSelf, name) {
					return true
				}
			}
		}
		for _, p := range ck.curSig.Params {
			if ck.typeImpliesParamOutlives(p.Type, name, targetLt, reaches) {
				return true
			}
		}
		if ck.curSig.Ret != nil && ck.typeImpliesParamOutlives(ck.curSig.Ret, name, targetLt, reaches) {
			return true
		}
	}

	// Check bounds on `name` (or `Self` in a trait definition / impl).
	checkBounds := func(bs []syntax.Bound, mod *Module) bool {
		for _, b := range bs {
			if b.Maybe {
				continue
			}
			if b.Lifetime != "" && b.Lifetime != "use" {
				if reaches(b.Lifetime) {
					return true
				}
				continue
			}
			if b.Trait == nil {
				continue
			}
			// `FnMut(A) -> B + 'a` parses `+ 'a` onto the paren-args Output.
			if len(b.Trait.Segments) > 0 {
				if ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args; ga != nil && ga.Paren && ga.Output != nil {
					if odt, ok := unparenType(ga.Output).(*syntax.DynTraitType); ok {
						for _, ob := range odt.Bounds {
							if ob.Trait == nil && ob.Lifetime != "" && ob.Lifetime != "use" && reaches(ob.Lifetime) {
								return true
							}
						}
					}
				}
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, mod, nil).(*TraitDef) })
			if td == nil || ck.traitPathImpliesLt(td, b.Trait, targetLt, reaches, map[*TraitDef]bool{}) {
				return true
			}
		}
		return false
	}

	declared := false
	if name == "Self" {
		if ck.scopeTrait != nil && ck.curImpl == nil && ck.scopeTrait.Item != nil {
			declared = true
			if checkBounds(ck.scopeTrait.Item.Supertraits, ck.scopeTrait.Mod) {
				return true
			}
			for _, g := range ck.genericDecls {
				for _, w := range g.Where {
					if pt, ok := unparenType(w.Type).(*syntax.PathType); ok && pt.Path != nil &&
						pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" {
						if checkBounds(w.Bounds, ck.mod) {
							return true
						}
					}
				}
			}
		} else {
			return true
		}
	} else {
		for _, g := range ck.genericDecls {
			if isTypeParam(g, name) {
				declared = true
			}
			for _, p := range g.Params {
				if p.Kind == syntax.TypeParam && p.Name == name && checkBounds(p.Bounds, ck.mod) {
					return true
				}
			}
			for _, w := range g.Where {
				if w.Type == nil {
					continue
				}
				if bp := bareParam(w.Type); bp == name {
					if len(w.ForLifetimes) > 0 {
						hr := map[string]bool{}
						for _, fl := range w.ForLifetimes {
							hr[fl] = true
						}
						for _, wb := range w.Bounds {
							if wb.Trait == nil && hr[wb.Lifetime] {
								return true // `for<'a> T: 'a` implies `T: 'static` (every lifetime)
							}
						}
					}
					if checkBounds(w.Bounds, ck.mod) {
						return true
					}
				} else {
					if ck.typeImpliesParamOutlives(w.Type, name, targetLt, reaches) {
						return true
					}
					if ck.whereTypeCoversParam(w.Type, name) {
						for _, b := range w.Bounds {
							if b.Lifetime != "" && b.Lifetime != "use" && reaches(b.Lifetime) {
								return true
							}
						}
					}
				}
			}
		}
		// Inside a trait impl, check trait-level bounds on Self / trait params
		// (e.g. `trait Tr<'a, T: 'a>` or `trait Tr: 'static` implemented for `T`).
		if ck.curImpl != nil && ck.scopeTrait != nil && ck.scopeTrait.Item != nil && ck.scopeTrait.Mod != nil && ck.scopeTrait.Mod.Crate == ck.in.g.main {
			if ck.traitImplImpliesParamOutlives(ck.curImpl, ck.scopeTrait, name, targetLt, reaches) {
				return true
			}
		}
	}
	return !declared
}

// whereTypeCoversParam reports whether a where-clause LHS type `t` (e.g. `Self`
// when `implSelf` is `S<'b, T>`, or `Vec<T>`, or `&'b T`) directly contains
// type parameter `name` so that `t: 'r` implies `name: 'r`.
func (ck *checker) whereTypeCoversParam(t syntax.Type, name string) bool {
	if pt, ok := unparenType(t).(*syntax.PathType); ok && pt.Path != nil &&
		pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" {
		return ck.implSelf != nil && typeMentionsParamDirectly(ck.implSelf, name)
	}
	return typeMentionsParamDirectly(t, name)
}

func typeMentionsParamDirectly(t syntax.Type, name string) bool {
	if t == nil {
		return false
	}
	switch t := unparenType(t).(type) {
	case *syntax.RefType:
		return typeMentionsParamDirectly(t.Elem, name)
	case *syntax.PtrType:
		return typeMentionsParamDirectly(t.Elem, name)
	case *syntax.SliceType:
		return typeMentionsParamDirectly(t.Elem, name)
	case *syntax.ArrayType:
		return typeMentionsParamDirectly(t.Elem, name)
	case *syntax.TupleType:
		for _, el := range t.Elems {
			if typeMentionsParamDirectly(el, name) {
				return true
			}
		}
	case *syntax.PathType:
		if t.Path == nil || t.Path.QSelf != nil {
			return false
		}
		if len(t.Path.Segments) == 1 && t.Path.Segments[0].Args == nil {
			return t.Path.Segments[0].Name == name
		}
		if len(t.Path.Segments) == 2 && t.Path.Segments[0].Args == nil && t.Path.Segments[0].Name == name {
			return false // projection `T::Assoc: 'a` does not imply `T: 'a`
		}
		for _, s := range t.Path.Segments {
			if s.Args == nil {
				continue
			}
			for _, a := range s.Args.Args {
				if a.Type != nil && typeMentionsParamDirectly(a.Type, name) {
					return true
				}
			}
		}
	}
	return false
}

func collectTypeLtOutlives(t syntax.Type, addLt func(a, b string)) {
	if t == nil {
		return
	}
	switch t := unparenType(t).(type) {
	case *syntax.RefType:
		if t.Lifetime != "" && t.Lifetime != "'_" {
			visitRefInnerLts(t.Elem, t.Lifetime, addLt)
		}
		collectTypeLtOutlives(t.Elem, addLt)
	case *syntax.PtrType:
		collectTypeLtOutlives(t.Elem, addLt)
	case *syntax.SliceType:
		collectTypeLtOutlives(t.Elem, addLt)
	case *syntax.ArrayType:
		collectTypeLtOutlives(t.Elem, addLt)
	case *syntax.TupleType:
		for _, el := range t.Elems {
			collectTypeLtOutlives(el, addLt)
		}
	case *syntax.PathType:
		if t.Path == nil {
			return
		}
		for _, s := range t.Path.Segments {
			if s.Args == nil {
				continue
			}
			for _, a := range s.Args.Args {
				if a.Type != nil {
					collectTypeLtOutlives(a.Type, addLt)
				}
			}
		}
	}
}

func visitRefInnerLts(t syntax.Type, outer string, addLt func(a, b string)) {
	if t == nil {
		return
	}
	switch t := unparenType(t).(type) {
	case *syntax.RefType:
		if t.Lifetime != "" && t.Lifetime != "'_" {
			addLt(t.Lifetime, outer)
		}
		visitRefInnerLts(t.Elem, outer, addLt)
	case *syntax.SliceType:
		visitRefInnerLts(t.Elem, outer, addLt)
	case *syntax.ArrayType:
		visitRefInnerLts(t.Elem, outer, addLt)
	case *syntax.TupleType:
		for _, el := range t.Elems {
			visitRefInnerLts(el, outer, addLt)
		}
	case *syntax.PathType:
		if t.Path == nil || t.Path.QSelf != nil {
			return
		}
		for _, s := range t.Path.Segments {
			if s.Args == nil {
				continue
			}
			for _, a := range s.Args.Args {
				if a.Lifetime != "" && a.Lifetime != "'_" {
					addLt(a.Lifetime, outer)
				}
				if a.Type != nil {
					visitRefInnerLts(a.Type, outer, addLt)
				}
			}
		}
	}
}

// typeImpliesParamOutlives reports whether well-formedness of type `t` in the
// signature or impl header could imply `name: targetLt` (via `&'r T`, `S<'r, T>`,
// or a nominal type whose definition mentions `'static`).
func (ck *checker) typeImpliesParamOutlives(t syntax.Type, name, targetLt string, reaches func(string) bool) bool {
	if t == nil {
		return false
	}
	switch t := unparenType(t).(type) {
	case *syntax.RefType:
		if t.Lifetime != "" && t.Lifetime != "'_" && reaches(t.Lifetime) && typeMentionsParamDirectly(t.Elem, name) {
			return true
		}
		return ck.typeImpliesParamOutlives(t.Elem, name, targetLt, reaches)
	case *syntax.PtrType:
		return ck.typeImpliesParamOutlives(t.Elem, name, targetLt, reaches)
	case *syntax.SliceType:
		return ck.typeImpliesParamOutlives(t.Elem, name, targetLt, reaches)
	case *syntax.ArrayType:
		return ck.typeImpliesParamOutlives(t.Elem, name, targetLt, reaches)
	case *syntax.TupleType:
		for _, el := range t.Elems {
			if ck.typeImpliesParamOutlives(el, name, targetLt, reaches) {
				return true
			}
		}
	case *syntax.PathType:
		if t.Path == nil {
			return false
		}
		hasName := false
		hasReachingLt := false
		for _, s := range t.Path.Segments {
			if s.Args == nil {
				continue
			}
			for _, a := range s.Args.Args {
				if a.Lifetime != "" && a.Lifetime != "'_" && reaches(a.Lifetime) {
					hasReachingLt = true
				}
				if a.Type != nil {
					if typeMentionsParamDirectly(a.Type, name) {
						hasName = true
					}
					if ck.typeImpliesParamOutlives(a.Type, name, targetLt, reaches) {
						return true
					}
				}
			}
		}
		if hasName && hasReachingLt {
			return true
		}
		if hasName && targetLt == "'static" {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(t.Path, nsType, ck.mod, nil) })
			switch td := ent.(type) {
			case *TypeDef:
				if td != nil && td.Item != nil && td.Mod != nil && td.Mod.Crate == ck.in.g.main && mentionsStatic(td.Item) {
					return true
				}
			case *TypeAlias:
				if td != nil && td.Item != nil && td.Mod != nil && td.Mod.Crate == ck.in.g.main && mentionsStatic(td.Item) {
					return true
				}
			}
		}
	case *syntax.MacroType:
		return true
	}
	return false
}

// traitPathImpliesLt reports whether a bound on trait `td` (written as `tp`,
// which may be nil for supertraits) implies `targetLt`, or is opaque.
func (ck *checker) traitPathImpliesLt(td *TraitDef, tp *syntax.Path, targetLt string, reaches func(string) bool, seen map[*TraitDef]bool) bool {
	if td == nil || td.Mod == nil {
		return true
	}
	if seen[td] {
		return false
	}
	seen[td] = true
	if td.Mod.Crate == ck.in.g.std {
		if td.Name == "Any" {
			return true // `Any: 'static` implies every lifetime
		}
		_, closed := closedStdSupers[td.Name]
		return !closed // non-closed std traits conservatively may imply 'static/lt
	}
	if td.Mod.Crate != ck.in.g.main || td.Item == nil {
		return true
	}
	// Map td's lifetime parameters to the lifetimes written on `tp`.
	ltMap := map[string]string{"'static": "'static"}
	if tp != nil && len(tp.Segments) > 0 {
		if args := tp.Segments[len(tp.Segments)-1].Args; args != nil && !args.Paren {
			var lts []string
			for _, a := range args.Args {
				if a.Lifetime != "" {
					lts = append(lts, a.Lifetime)
				}
			}
			li := 0
			for _, gp := range td.Item.Generics.Params {
				if gp.Kind == syntax.LifetimeParam {
					if li < len(lts) {
						ltMap[gp.Name] = lts[li]
					}
					li++
				}
			}
		}
	}
	checkSuper := func(bs []syntax.Bound) bool {
		for _, sb := range bs {
			if sb.Maybe {
				continue
			}
			if sb.Lifetime != "" && sb.Lifetime != "use" {
				if sb.Lifetime == "'static" {
					return true
				}
				if mapped, ok := ltMap[sb.Lifetime]; ok {
					if reaches(mapped) {
						return true
					}
				} else {
					// Unmapped lifetime supertrait: conservatively allow.
					return true
				}
				continue
			}
			if sb.Trait != nil {
				var sup *TraitDef
				ck.quiet(func() { sup, _ = ck.in.resolvePathIn(sb.Trait, nsType, td.Mod, nil).(*TraitDef) })
				if sup == nil || ck.traitPathImpliesLt(sup, nil, targetLt, reaches, seen) {
					return true
				}
			}
		}
		return false
	}
	if checkSuper(td.Item.Supertraits) {
		return true
	}
	for _, w := range td.Item.Generics.Where {
		if pt, ok := unparenType(w.Type).(*syntax.PathType); ok && pt.Path != nil &&
			pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" {
			if checkSuper(w.Bounds) {
				return true
			}
		}
	}
	return false
}

// traitImplImpliesParamOutlives reports whether the trait definition of an
// enclosing `impl Trait<Args> for SelfTy` implies `name: targetLt`.
func (ck *checker) traitImplImpliesParamOutlives(it *syntax.ImplItem, tr *TraitDef, name, targetLt string, reaches func(string) bool) bool {
	if it.Trait == nil || len(it.Trait.Segments) == 0 {
		return false
	}
	ltMap := map[string]string{"'static": "'static"}
	tyMap := map[string]syntax.Type{"Self": it.SelfTy}
	var traitLts []string
	var traitTys []syntax.Type
	if args := it.Trait.Segments[len(it.Trait.Segments)-1].Args; args != nil && !args.Paren {
		for _, a := range args.Args {
			if a.Lifetime != "" {
				traitLts = append(traitLts, a.Lifetime)
			} else if a.Type != nil {
				traitTys = append(traitTys, a.Type)
			}
		}
	}
	li, ti := 0, 0
	for _, gp := range tr.Item.Generics.Params {
		switch gp.Kind {
		case syntax.LifetimeParam:
			if li < len(traitLts) {
				ltMap[gp.Name] = traitLts[li]
			}
			li++
		case syntax.TypeParam:
			if ti < len(traitTys) {
				tyMap[gp.Name] = traitTys[ti]
			}
			ti++
		}
	}
	checkTraitBounds := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Lifetime != "" && b.Lifetime != "use" {
				if m, ok := ltMap[b.Lifetime]; ok && reaches(m) {
					return true
				}
			}
			if b.Trait != nil && !b.Maybe {
				var td *TraitDef
				ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, tr.Mod, nil).(*TraitDef) })
				if td == nil || ck.traitPathImpliesLt(td, nil, targetLt, reaches, map[*TraitDef]bool{}) {
					return true
				}
			}
		}
		return false
	}
	if typeMentionsParamDirectly(it.SelfTy, name) && checkTraitBounds(tr.Item.Supertraits) {
		return true
	}
	for _, gp := range tr.Item.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			if sub, ok := tyMap[gp.Name]; ok && typeMentionsParamDirectly(sub, name) && checkTraitBounds(gp.Bounds) {
				return true
			}
		}
	}
	for _, w := range tr.Item.Generics.Where {
		if w.Type != nil {
			if pt, ok := unparenType(w.Type).(*syntax.PathType); ok && pt.Path != nil &&
				pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil {
				if sub, ok := tyMap[pt.Path.Segments[0].Name]; ok && typeMentionsParamDirectly(sub, name) && checkTraitBounds(w.Bounds) {
					return true
				}
			}
		}
	}
	return false
}

// apitOutlives reports whether an `impl Bounds` parameter outlives targetLt.
func (ck *checker) apitOutlives(bs []syntax.Bound, targetLt string) bool {
	if targetLt == "'static" && ck.sigStatic {
		return true
	}
	reaches := func(lt string) bool {
		return lt == "'static" || lt == targetLt
	}
	for _, b := range bs {
		if b.Maybe {
			continue
		}
		if b.Lifetime != "" && b.Lifetime != "use" {
			if reaches(b.Lifetime) {
				return true
			}
			continue
		}
		if b.Trait != nil {
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil || ck.traitPathImpliesLt(td, b.Trait, targetLt, reaches, map[*TraitDef]bool{}) {
				return true
			}
		}
	}
	return false
}

// traitImpliesStatic reports whether a bound on td implies 'static: std's
// Any, or a trait (or supertrait) declared with a 'static supertrait bound.
func (ck *checker) traitImpliesStatic(td *TraitDef) bool {
	if td.Name == "Any" && td.Mod != nil && td.Mod.Crate == ck.in.g.std {
		return true
	}
	for _, t := range append([]*TraitDef{td}, ck.in.supertraits(td)...) {
		if t.Item == nil {
			continue
		}
		for _, b := range t.Item.Supertraits {
			if b.Lifetime == "'static" {
				return true
			}
		}
		if t.Name == "Any" && t.Mod != nil && t.Mod.Crate == ck.in.g.std {
			return true
		}
	}
	return false
}

// bareParam returns the name of the type parameter t names (`T`), or "".
func bareParam(t syntax.Type) string {
	for {
		p, ok := t.(*syntax.ParenType)
		if !ok {
			break
		}
		t = p.Elem
	}
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || pt.Path.Global || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
		return ""
	}
	if n := pt.Path.Segments[0].Name; n != "Self" {
		return n
	}
	return ""
}

// staticRefs reports E0310 once for the written type top (a field type or
// a let annotation) when it contains `&'static T`, `&'static T::Assoc<'_>`, or
// `Bar<U>` (where `struct Bar<T: 'static>`) for a type parameter not known to
// outlive 'static.
func (ck *checker) staticRefs(top syntax.Type, inBody bool) {
	if top == nil {
		return
	}
	culprit := ""
	assocCulprit := ""
	visitSyntax(top, func(n any) bool {
		if culprit != "" || assocCulprit != "" {
			return false
		}
		switch x := n.(type) {
		case *syntax.RefType:
			if x.Lifetime == "'static" {
				if name := bareParam(x.Elem); name != "" && !ck.staticOK(name, inBody) {
					culprit = name
				} else if inBody {
					if p, assoc := anonGATProjection(x.Elem); p != "" && ck.isGeneric(p) && !ck.gatDeclRequiresStatic(p, assoc) {
						assocCulprit = p + "::" + assoc
					}
				}
			}
		case *syntax.PathType:
			if inBody {
				return true // checked by wfPathBodyOutlives during ck.ty
			}
			if x.Path == nil || x.Path.QSelf != nil || len(x.Path.Segments) == 0 {
				return true
			}
			args := x.Path.Segments[len(x.Path.Segments)-1].Args
			if args == nil || args.Paren {
				return true
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsType, ck.mod, nil) })
			td, ok := ent.(*TypeDef)
			if !ok || td.Mod == nil || td.Mod.Crate != ck.in.g.main || td.Item == nil {
				return true
			}
			gen := typeDefGenerics(td)
			if gen == nil {
				return true
			}
			var tyArgs []syntax.Type
			for _, a := range args.Args {
				if a.Type != nil && a.AssocName == "" {
					tyArgs = append(tyArgs, a.Type)
				}
			}
			ti := 0
			for _, gp := range gen.Params {
				if gp.Kind != syntax.TypeParam {
					continue
				}
				if ti < len(tyArgs) && paramRequiresStatic(gen, gp.Name) {
					if name := bareParam(tyArgs[ti]); name != "" && !ck.staticOK(name, inBody) {
						culprit = name
						return false
					}
				}
				ti++
			}
		}
		return true
	})
	if culprit != "" {
		if pos := typePos(top); pos.Line > 0 {
			ck.staticErr(pos, culprit)
		}
	} else if assocCulprit != "" {
		if pos := typePos(top); pos.Line > 0 {
			ck.errorf(pos, "E0310", "the associated type `%s` may not live long enough", assocCulprit)
		}
	}
}

// anonGATProjection reports `(param, assoc)` when `t` is `T::Assoc<'_>` or
// `<T as Tr>::Assoc<'_>` with an elided lifetime `'_` in the GAT arguments.
func anonGATProjection(t syntax.Type) (string, string) {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return "", ""
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil || last.Args.Paren {
		return "", ""
	}
	hasAnonLt := false
	for _, a := range last.Args.Args {
		if a.Lifetime == "'_" {
			hasAnonLt = true
			break
		}
	}
	if !hasAnonLt {
		return "", ""
	}
	if pt.Path.QSelf != nil && len(pt.Path.Segments) == 1 {
		return bareParam(pt.Path.QSelf), last.Name
	}
	if pt.Path.QSelf == nil && len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Args == nil {
		return pt.Path.Segments[0].Name, last.Name
	}
	return "", ""
}

// gatDeclRequiresStatic reports whether any trait bound on `param` declares
// `type assoc<...>: 'static`.
func (ck *checker) gatDeclRequiresStatic(param, assoc string) bool {
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, param) {
			if b.Maybe || b.Trait == nil {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main || td.Item == nil {
				return true // conservative for unresolved / std traits
			}
			for _, sup := range ck.allSupertraits(td) {
				if sup.Item == nil {
					continue
				}
				if decl := assocTypeDecl(sup, assoc); decl != nil {
					for _, db := range decl.Bounds {
						if db.Lifetime == "'static" {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func typeDefGenerics(td *TypeDef) *syntax.Generics {
	switch it := td.Item.(type) {
	case *syntax.StructItem:
		return &it.Generics
	case *syntax.EnumItem:
		return &it.Generics
	}
	return nil
}

func paramRequiresStatic(g *syntax.Generics, name string) bool {
	for _, b := range paramBounds(g, name) {
		if b.Lifetime == "'static" {
			return true
		}
	}
	return false
}

// checkImplAssocOutlives reports E0309/E0310 for an associated type definition
// inside an `impl` block whose RHS contains `&'a T` or `RefOk<'a, T>` (where
// `struct RefOk<'a, T: 'a>`) without `T: 'a`.
func (ck *checker) checkImplAssocOutlives(it *syntax.TypeAliasItem) {
	if ck.curImpl == nil || it.Type == nil || it.Pos.Line == 0 {
		return
	}
	reported := false
	var walk func(t syntax.Type, bound map[string]bool)
	walk = func(t syntax.Type, bound map[string]bool) {
		if t == nil || reported {
			return
		}
		switch t := unparenType(t).(type) {
		case *syntax.RefType:
			if t.Lifetime != "" && t.Lifetime != "'_" && !bound[t.Lifetime] {
				if name := bareParam(t.Elem); name != "" && !ck.paramOutlives(name, t.Lifetime, false) {
					ck.outlivesErr(it.Pos, name, t.Lifetime)
					reported = true
					return
				}
			}
			walk(t.Elem, bound)
		case *syntax.PtrType:
			walk(t.Elem, bound)
		case *syntax.SliceType:
			walk(t.Elem, bound)
		case *syntax.ArrayType:
			walk(t.Elem, bound)
		case *syntax.TupleType:
			for _, el := range t.Elems {
				walk(el, bound)
			}
		case *syntax.PathType:
			if t.Path == nil || t.Path.QSelf != nil || len(t.Path.Segments) == 0 {
				return
			}
			args := t.Path.Segments[len(t.Path.Segments)-1].Args
			if args != nil && !args.Paren {
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(t.Path, nsType, ck.mod, nil) })
				if td, ok := ent.(*TypeDef); ok && td.Mod != nil && td.Mod.Crate == ck.in.g.main && td.Item != nil {
					if gen := typeDefGenerics(td); gen != nil {
						var lts []string
						var tys []syntax.Type
						for _, a := range args.Args {
							if a.Lifetime != "" {
								lts = append(lts, a.Lifetime)
							} else if a.Type != nil && a.AssocName == "" {
								tys = append(tys, a.Type)
							}
						}
						ltMap := map[string]string{"'static": "'static"}
						li, ti := 0, 0
						for _, gp := range gen.Params {
							if gp.Kind == syntax.LifetimeParam {
								if li < len(lts) {
									ltMap[gp.Name] = lts[li]
								}
								li++
							}
						}
						for _, gp := range gen.Params {
							if gp.Kind != syntax.TypeParam {
								continue
							}
							if ti < len(tys) {
								if name := bareParam(tys[ti]); name != "" {
									for _, b := range paramBounds(gen, gp.Name) {
										if b.Lifetime != "" && b.Lifetime != "use" {
											if target, ok := ltMap[b.Lifetime]; ok && target != "" && target != "'_" && !bound[target] {
												if !ck.paramOutlives(name, target, false) {
													ck.outlivesErr(it.Pos, name, target)
													reported = true
													return
												}
											}
										}
									}
								}
							}
							ti++
						}
					}
				}
				for _, a := range args.Args {
					if a.Type != nil {
						walk(a.Type, bound)
					}
				}
			}
		case *syntax.FnPtrType:
			nb := map[string]bool{}
			for k := range bound {
				nb[k] = true
			}
			for _, fl := range t.ForLifetimes {
				nb[fl] = true
			}
			for _, prm := range t.Params {
				walk(prm, nb)
			}
			walk(t.Ret, nb)
		}
	}
	walk(it.Type, nil)
}

func (ck *checker) staticErr(pos syntax.Pos, name string) {
	ck.errorf(pos, "E0310", "the parameter type `%s` may not live long enough", name)
}

func (ck *checker) outlivesErr(pos syntax.Pos, name, lt string) {
	if lt == "'static" {
		ck.staticErr(pos, name)
	} else {
		ck.errorf(pos, "E0309", "the parameter type `%s` may not live long enough", name)
	}
}

// typeIDOf reports E0310 for an explicit `TypeId::of::<T>()`.
func (ck *checker) typeIDOf(p *syntax.Path, pos syntax.Pos) {
	n := len(p.Segments)
	if n < 2 || p.Segments[n-1].Name != "of" || p.Segments[n-2].Name != "TypeId" {
		return
	}
	ga := p.Segments[n-1].Args
	if ga == nil || ga.Paren || len(ga.Args) != 1 {
		return
	}
	if name := bareParam(ga.Args[0].Type); name != "" && !ck.staticOK(name, true) {
		ck.staticErr(pos, name)
	}
}

// callOutlivesBounds checks `T: 'static` (E0310) and `T: 'a` (E0309) bounds
// on generic function calls, including `impl Trait` parameters.
func (ck *checker) callOutlivesBounds(fd *FnDef, site syntax.Expr, argExprs []syntax.Expr, args []*Ty, bound map[string]*Ty, implBounds map[string][]syntax.Bound) {
	sig := &fd.Item.Sig
	// Map callee lifetime params to caller signature lifetimes from arguments.
	calleeLtMap := map[string]string{"'static": "'static"}
	if ck.curSig != nil {
		for i, prm := range sig.Params {
			if i >= len(argExprs) {
				break
			}
			callerTy := ck.callerParamType(argExprs[i])
			if callerTy != nil {
				matchSigLifetimes(prm.Type, callerTy, calleeLtMap)
			}
		}
	}

	reported := false
	for name, a := range bound {
		if reported {
			break
		}
		bs := paramBounds(&sig.Generics, name)
		if ib, ok := implBounds[name]; ok {
			bs = ib
		}
		// Check whether the argument passed for `name` is an APIT parameter in caller.
		var apitBs []syntax.Bound
		for i, prm := range sig.Params {
			if i >= len(argExprs) {
				break
			}
			matchesParam := false
			if _, ok := implBounds[name]; ok {
				if _, isImpl := unparenType(prm.Type).(*syntax.ImplTraitType); isImpl {
					matchesParam = true
				}
			} else if bareParam(prm.Type) == name {
				matchesParam = true
			}
			if matchesParam {
				if ct := ck.callerParamType(argExprs[i]); ct != nil {
					if it, ok := unparenType(ct).(*syntax.ImplTraitType); ok {
						apitBs = it.Bounds
					}
				}
			}
		}

		for _, b := range bs {
			if b.Trait != nil || b.Lifetime == "" || b.Lifetime == "use" {
				continue
			}
			targetLt, ok := calleeLtMap[b.Lifetime]
			if !ok || targetLt == "" || targetLt == "'_" {
				continue
			}
			if a != nil && a.K == TyParam {
				if !ck.paramOutlives(a.Name, targetLt, true) {
					ck.outlivesErr(startPos(site), a.Name, targetLt)
					reported = true
					break
				}
			} else if len(apitBs) > 0 {
				if !ck.apitOutlives(apitBs, targetLt) {
					ck.outlivesErr(startPos(site), "impl Trait", targetLt)
					reported = true
					break
				}
			}
		}
		// Higher-ranked `where for<'a> T: 'a` requires `T: 'static`.
		if !reported && a != nil && a.K == TyParam {
			for _, w := range sig.Generics.Where {
				if len(w.ForLifetimes) == 0 || bareParam(w.Type) != name {
					continue
				}
				hrBound := map[string]bool{}
				for _, fl := range w.ForLifetimes {
					hrBound[fl] = true
				}
				for _, wb := range w.Bounds {
					if wb.Trait == nil && hrBound[wb.Lifetime] {
						if !ck.paramOutlives(a.Name, "'static", true) {
							ck.staticErr(startPos(site), a.Name)
							reported = true
							break
						}
					}
				}
				if reported {
					break
				}
			}
		}
	}
}

// callerParamType returns the written signature type of expr if expr is an
// unshadowed parameter (or `self`) of ck.curSig.
func (ck *checker) callerParamType(e syntax.Expr) syntax.Type {
	if ck.curSig == nil {
		return nil
	}
	pe, ok := unparenExpr(e).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) != 1 || pe.Path.Segments[0].Args != nil {
		return nil
	}
	name := pe.Path.Segments[0].Name
	for _, p := range ck.curSig.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil && ip.Name == name {
			return p.Type
		}
	}
	return nil
}

// matchSigLifetimes matches callee parameter type `callee` against caller
// parameter type `caller` and records named lifetime bindings in `out`.
func matchSigLifetimes(callee, caller syntax.Type, out map[string]string) {
	if callee == nil || caller == nil {
		return
	}
	callee = unparenType(callee)
	caller = unparenType(caller)
	switch ct := callee.(type) {
	case *syntax.RefType:
		if rt, ok := caller.(*syntax.RefType); ok {
			if ct.Lifetime != "" && ct.Lifetime != "'_" && rt.Lifetime != "" && rt.Lifetime != "'_" {
				if _, exists := out[ct.Lifetime]; !exists {
					out[ct.Lifetime] = rt.Lifetime
				}
			}
			matchSigLifetimes(ct.Elem, rt.Elem, out)
		}
	case *syntax.SliceType:
		if st, ok := caller.(*syntax.SliceType); ok {
			matchSigLifetimes(ct.Elem, st.Elem, out)
		}
	case *syntax.ArrayType:
		if at, ok := caller.(*syntax.ArrayType); ok {
			matchSigLifetimes(ct.Elem, at.Elem, out)
		}
	case *syntax.TupleType:
		if tt, ok := caller.(*syntax.TupleType); ok && len(ct.Elems) == len(tt.Elems) {
			for i := range ct.Elems {
				matchSigLifetimes(ct.Elems[i], tt.Elems[i], out)
			}
		}
	case *syntax.PathType:
		pt, ok := caller.(*syntax.PathType)
		if !ok || ct.Path == nil || pt.Path == nil || len(ct.Path.Segments) == 0 || len(pt.Path.Segments) == 0 {
			return
		}
		cs := ct.Path.Segments[len(ct.Path.Segments)-1]
		ps := pt.Path.Segments[len(pt.Path.Segments)-1]
		if cs.Name != ps.Name || cs.Args == nil || ps.Args == nil || cs.Args.Paren || ps.Args.Paren {
			return
		}
		var clts, plts []string
		var ctys, ptys []syntax.Type
		for _, a := range cs.Args.Args {
			if a.Lifetime != "" {
				clts = append(clts, a.Lifetime)
			} else if a.Type != nil && a.AssocName == "" {
				ctys = append(ctys, a.Type)
			}
		}
		for _, a := range ps.Args.Args {
			if a.Lifetime != "" {
				plts = append(plts, a.Lifetime)
			} else if a.Type != nil && a.AssocName == "" {
				ptys = append(ptys, a.Type)
			}
		}
		for i := 0; i < len(clts) && i < len(plts); i++ {
			if clts[i] != "'_" && plts[i] != "'_" {
				if _, exists := out[clts[i]]; !exists {
					out[clts[i]] = plts[i]
				}
			}
		}
		for i := 0; i < len(ctys) && i < len(ptys); i++ {
			matchSigLifetimes(ctys[i], ptys[i], out)
		}
	}
}

// boxedTail reports E0310/E0309 for:
//   - `Box::new(v)` (or `Box::new(v) as Box<dyn ...>`) or `x: Box<T>` returned as
//     `Box<dyn Trait>` / `Box<dyn Trait + 'a>`,
//   - values of type containing `T` returned as `impl Trait + 'static` / `+ 'a`,
//   - struct literal fields initialized with `Box::new(v)` where the field type is
//     `Box<dyn Trait>` / `Box<dyn Trait + 'a>`.
func (ck *checker) boxedTail(ret syntax.Type, body *syntax.BlockExpr) {
	if body == nil || len(body.Stmts) == 0 {
		return
	}
	es, ok := body.Stmts[len(body.Stmts)-1].(*syntax.ExprStmt)
	if !ok || es.Semi {
		return
	}
	tail := unparenExpr(es.Expr)

	// 1. Return type is `Box<dyn Trait>` or `Box<dyn Trait + 'a>` (possibly via type alias).
	if targetLt, ok := ck.boxDynLifetime(ret); ok {
		ck.checkBoxDynExpr(tail, targetLt)
		return
	}

	// 2. Return type is `impl Trait + 'static` or `impl Trait + 'a`.
	if targetLt, ok := rpitExplicitLifetime(ret); ok {
		if name := ck.firstParamInExpr(tail, 0); name != "" && !ck.paramOutlives(name, targetLt, true) {
			ck.outlivesErr(startPos(tail), name, targetLt)
		}
		return
	}

	// 3. Struct literal tail (e.g. `Self { value: Box::new(value) }`) with a
	// `Box<dyn Trait>` field.
	if se, ok := tail.(*syntax.StructExpr); ok && se.Path != nil {
		ck.checkStructBoxDynFields(se)
	}
}

func (ck *checker) firstParamInExpr(e syntax.Expr, depth int) string {
	if e == nil || depth > 8 {
		return ""
	}
	if name := firstParamInTy(ck.exprTys[e], 0); name != "" {
		return name
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.RefExpr:
		return ck.firstParamInExpr(x.X, depth+1)
	case *syntax.UnaryExpr:
		if x.Op == "*" {
			return ck.firstParamInExpr(x.X, depth+1)
		}
	case *syntax.CallExpr:
		if pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
			if _, ok := ent.(*TypeDef); ok {
				for _, a := range x.Args {
					if name := ck.firstParamInExpr(a, depth+1); name != "" {
						return name
					}
				}
			}
		}
	case *syntax.StructExpr:
		for _, f := range x.Fields {
			if f.Value != nil {
				if name := ck.firstParamInExpr(f.Value, depth+1); name != "" {
					return name
				}
			}
		}
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			if name := ck.firstParamInExpr(el, depth+1); name != "" {
				return name
			}
		}
	}
	return ""
}

func (ck *checker) checkStructBoxDynFields(se *syntax.StructExpr) {
	var td *TypeDef
	if len(se.Path.Segments) == 1 && se.Path.Segments[0].Name == "Self" {
		if ck.selfTy != nil && ck.selfTy.Def != nil {
			td = ck.selfTy.Def
		}
	} else {
		ck.quiet(func() { td, _ = ck.in.resolvePathIn(se.Path, nsType, ck.mod, nil).(*TypeDef) })
	}
	if td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main || td.Item == nil {
		return
	}
	si, ok := td.Item.(*syntax.StructItem)
	if !ok {
		return
	}
	fieldTys := map[string]syntax.Type{}
	for _, f := range si.Fields {
		if f.Name != "" {
			fieldTys[f.Name] = f.Type
		}
	}
	for _, fi := range se.Fields {
		ft, ok := fieldTys[fi.Name]
		if !ok || fi.Value == nil {
			continue
		}
		targetLt, ok := ck.boxDynLifetime(ft)
		if !ok || targetLt != "'static" {
			continue
		}
		if arg, ok := boxNewArg(unparenExpr(fi.Value)); ok {
			if name := firstParamInTy(ck.exprTys[arg], 0); name != "" && !ck.paramOutlives(name, targetLt, true) {
				ck.outlivesErr(startPos(fi.Value), name, targetLt)
			}
		}
	}
}

func boxNewArg(e syntax.Expr) (syntax.Expr, bool) {
	call, ok := e.(*syntax.CallExpr)
	if !ok || len(call.Args) != 1 {
		return nil, false
	}
	pe, ok := call.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
		return nil, false
	}
	n := len(pe.Path.Segments)
	if pe.Path.Segments[n-2].Name == "Box" && pe.Path.Segments[n-1].Name == "new" {
		return call.Args[0], true
	}
	return nil, false
}

func firstParamInTy(t *Ty, depth int) string {
	if t == nil || depth > 8 {
		return ""
	}
	if t.K == TyParam {
		return t.Name
	}
	for _, a := range t.Args {
		if n := firstParamInTy(a, depth+1); n != "" {
			return n
		}
	}
	for _, a := range t.TraitArgs {
		if n := firstParamInTy(a, depth+1); n != "" {
			return n
		}
	}
	return ""
}

// boxDynLifetime returns the object lifetime of `Box<dyn Trait>` / `Box<dyn Trait + 'a>`
// (or 2015 bare `Box<Trait + 'a>`), following type aliases. If the trait itself
// implies `'static` (e.g. `Any`), returns `"'static"`.
func (ck *checker) boxDynLifetime(t syntax.Type) (string, bool) {
	t, _ = ck.unwrapTypeAlias(t, ck.mod)
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 || pt.Path.Segments[len(pt.Path.Segments)-1].Name != "Box" {
		return "", false
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	if ga == nil || ga.Paren || len(ga.Args) != 1 {
		return "", false
	}
	dt, ok := unparenType(ga.Args[0].Type).(*syntax.DynTraitType)
	if !ok {
		return "", false
	}
	lt := "'static"
	hasExplicit := false
	for _, b := range dt.Bounds {
		if b.Trait == nil && b.Lifetime != "" && b.Lifetime != "use" {
			if b.Lifetime == "'_" {
				return "", false
			}
			lt = b.Lifetime
			hasExplicit = true
		}
		if b.Trait != nil {
			// `dyn FnMut(A) -> B + 'b` parses `+ 'b` onto the paren-args Output.
			if len(b.Trait.Segments) > 0 {
				if ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args; ga != nil && ga.Paren && ga.Output != nil {
					if odt, ok := unparenType(ga.Output).(*syntax.DynTraitType); ok {
						for _, ob := range odt.Bounds {
							if ob.Trait == nil && ob.Lifetime != "" && ob.Lifetime != "use" {
								if ob.Lifetime == "'_" {
									return "", false
								}
								lt = ob.Lifetime
								hasExplicit = true
							}
						}
					}
				}
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td != nil && ck.traitImpliesStatic(td) {
				return "'static", true
			}
		}
	}
	_ = hasExplicit
	return lt, true
}

func rpitExplicitLifetime(t syntax.Type) (string, bool) {
	it, ok := unparenType(t).(*syntax.ImplTraitType)
	if !ok {
		return "", false
	}
	for _, b := range it.Bounds {
		if b.Trait == nil && b.Lifetime != "" && b.Lifetime != "use" && b.Lifetime != "'_" {
			return b.Lifetime, true
		}
	}
	return "", false
}

// sigImpliesStatic reports whether sig's generics, parameters, or non-object
// return type mention 'static (excluding `Box<dyn ... + 'static>` and `impl ... + 'static`,
// which constrain the returned opaque/object type rather than a parameter `T`).
func (ck *checker) sigImpliesStatic(sig *syntax.FnSig) bool {
	if ck.impliesStatic(&sig.Generics) {
		return true
	}
	if sig.SelfParam != nil && ck.impliesStatic(sig.SelfParam) {
		return true
	}
	for _, p := range sig.Params {
		if ck.impliesStatic(p.Type) {
			return true
		}
	}
	if sig.Ret != nil {
		if _, ok := ck.boxDynLifetime(sig.Ret); ok {
			return false
		}
		if _, ok := unparenType(sig.Ret).(*syntax.ImplTraitType); ok {
			return false
		}
		if ck.impliesStatic(sig.Ret) {
			return true
		}
	}
	return false
}

// mentionsStatic reports whether syntax node mentions the lifetime 'static
// anywhere (a reference, a bound, a generic argument).
func mentionsStatic(node any) bool {
	found := false
	seen := map[uintptr]bool{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		if found {
			return
		}
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() || seen[v.Pointer()] {
				return
			}
			seen[v.Pointer()] = true
			walk(v.Elem())
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Struct:
			if v.Type().PkgPath() != syntaxPkg || v.Type() == reflect.TypeOf(syntax.Token{}) {
				return
			}
			for i := 0; i < v.NumField(); i++ {
				if v.Type().Field(i).IsExported() {
					walk(v.Field(i))
				}
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		case reflect.String:
			found = v.String() == "'static"
		}
	}
	walk(reflect.ValueOf(node))
	return found
}

// impliesStatic reports whether the signature node may imply a 'static
// bound on a type parameter: it mentions 'static, or names a type of the
// crate whose definition does (`struct Token<T: 'static>`).
func (ck *checker) impliesStatic(node any) bool {
	if mentionsStatic(node) {
		return true
	}
	found := false
	visitSyntax(node, func(n any) bool {
		if found {
			return false
		}
		pt, ok := n.(*syntax.PathType)
		if !ok || pt.Path == nil {
			return true
		}
		var td *TypeDef
		ck.quiet(func() { td, _ = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil).(*TypeDef) })
		if td != nil && td.Item != nil && td.Mod != nil && td.Mod.Crate == ck.in.g.main && mentionsStatic(td.Item) {
			found = true
		}
		return true
	})
	return found
}

// checkBoxDynExpr checks `Box::new(v)` / `Box::new(v) as Box<dyn ...>` / `x: Box<T>`
// coerced to `Box<dyn Trait + targetLt>` for outlives violations (E0310 / E0309).
func (ck *checker) checkBoxDynExpr(expr syntax.Expr, targetLt string) {
	inner := unparenExpr(expr)
	if ce, ok := inner.(*syntax.CastExpr); ok {
		if castLt, cok := ck.boxDynLifetime(ce.Type); cok {
			targetLt = castLt
			inner = unparenExpr(ce.X)
		}
	}
	if arg, ok := boxNewArg(inner); ok {
		if name := ck.firstParamInExpr(arg, 0); name != "" && !ck.paramOutlives(name, targetLt, true) {
			ck.outlivesErr(startPos(inner), name, targetLt)
			return
		}
		if cl, ok := unparenExpr(arg).(*syntax.ClosureExpr); ok {
			if ck.checkBoxDynClosure(cl, targetLt, startPos(inner)) {
				return
			}
		}
		if ck.checkBoxDynRpitit(arg, targetLt, startPos(inner)) {
			return
		}
		ck.checkBoxDynAssoc(arg, targetLt, startPos(inner))
		return
	}
	if at := ck.exprTys[inner]; at != nil && at.Def == boxDef {
		if name := firstParamInTy(at.arg(0), 0); name != "" && !ck.paramOutlives(name, targetLt, true) {
			ck.outlivesErr(startPos(inner), name, targetLt)
			return
		}
	}
}

// checkBoxDynClosure reports E0310/E0309 when a closure boxed into
// `Box<dyn ... + targetLt>` captures a parameter whose type is an APIT
// (`impl Trait`) or mentions a type parameter not known to outlive `targetLt`.
func (ck *checker) checkBoxDynClosure(cl *syntax.ClosureExpr, targetLt string, pos syntax.Pos) bool {
	if cl == nil || cl.Body == nil || ck.curSig == nil {
		return false
	}
	// Collect closure's own parameter names so we don't confuse shadowed locals.
	clParams := map[string]bool{}
	for _, p := range cl.Params {
		visitSyntax(p.Pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok {
				clParams[ip.Name] = true
			}
			return true
		})
	}
	// Map outer fn parameter names to their written types.
	outerParams := map[string]syntax.Type{}
	for _, p := range ck.curSig.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok && ip.Name != "_" && !clParams[ip.Name] {
			outerParams[ip.Name] = p.Type
		}
	}
	if len(outerParams) == 0 {
		return false
	}
	reported := false
	visitSyntax(cl.Body, func(n any) bool {
		if reported {
			return false
		}
		pe, ok := n.(*syntax.PathExpr)
		if !ok || pe.Path == nil || pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 1 || pe.Path.Segments[0].Args != nil {
			return true
		}
		pt, ok := outerParams[pe.Path.Segments[0].Name]
		if !ok {
			return true
		}
		if it, ok := unparenType(pt).(*syntax.ImplTraitType); ok {
			if !ck.apitOutlives(it.Bounds, targetLt) {
				ck.outlivesErr(pos, "impl Trait", targetLt)
				reported = true
				return false
			}
		}
		if name := firstParamInTy(ck.resolve(pt), 0); name != "" && !ck.paramOutlives(name, targetLt, true) {
			ck.outlivesErr(pos, name, targetLt)
			reported = true
			return false
		}
		return true
	})
	return reported
}

// checkBoxDynRpitit reports E0310/E0309 when `Box::new(<T as Trait>::f(...))`
// boxes the return value of a trait method returning `impl Bounds` (RPITIT)
// without `+ targetLt` on a type parameter `T` not known to outlive `targetLt`.
func (ck *checker) checkBoxDynRpitit(arg syntax.Expr, targetLt string, pos syntax.Pos) bool {
	call, ok := unparenExpr(arg).(*syntax.CallExpr)
	if !ok {
		return false
	}
	pe, ok := unparenExpr(call.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf == nil || pe.Path.QTrait == nil || len(pe.Path.Segments) != 1 {
		return false
	}
	paramName := bareParam(pe.Path.QSelf)
	if paramName == "" || ck.paramOutlives(paramName, targetLt, true) {
		return false
	}
	var tr *TraitDef
	ck.quiet(func() { tr, _ = ck.in.resolvePathIn(pe.Path.QTrait, nsType, ck.mod, nil).(*TraitDef) })
	if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
		return false
	}
	fd := tr.Fns[pe.Path.Segments[0].Name]
	if fd == nil || fd.Item == nil || fd.Item.Sig.Ret == nil {
		return false
	}
	it, ok := unparenType(fd.Item.Sig.Ret).(*syntax.ImplTraitType)
	if !ok {
		return false
	}
	if ck.apitOutlives(it.Bounds, targetLt) {
		return false
	}
	if targetLt == "'static" {
		ck.errorf(pos, "E0310", "the associated type `impl Trait` may not live long enough")
	} else {
		ck.errorf(pos, "E0309", "the associated type `impl Trait` may not live long enough")
	}
	return true
}

// exprAssocOrigin returns `(paramName, assocName)` if `e` holds an associated
// type `T::Assoc` (either directly from a method call `v.into_item()`, via
// `Box::new(...)`, or via a local variable bound to one).
func (ck *checker) exprAssocOrigin(e syntax.Expr) (string, string) {
	e = unparenExpr(e)
	if inner, ok := boxNewArg(e); ok {
		return ck.exprAssocOrigin(inner)
	}
	if ck.exprAssoc != nil {
		if orig, ok := ck.exprAssoc[e]; ok && orig[0] != "" {
			return orig[0], orig[1]
		}
	}
	if i := ck.varIdx(e); i >= 0 && ck.vars[i].assocOrigin[0] != "" {
		return ck.vars[i].assocOrigin[0], ck.vars[i].assocOrigin[1]
	}
	mc, ok := e.(*syntax.MethodCallExpr)
	if !ok {
		return "", ""
	}
	rt := stripRefs(ck.exprTys[mc.Recv])
	if rt == nil || rt.K != TyParam || rt.Name == "Self" {
		return "", ""
	}
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, rt.Name) {
			if b.Maybe || b.Trait == nil {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
				continue
			}
			for _, sup := range ck.allSupertraits(td) {
				fd := sup.Fns[mc.Method]
				if fd == nil || fd.Item == nil || fd.Item.Sig.Ret == nil {
					continue
				}
				if p, assoc := splitParamProj(fd.Item.Sig.Ret); p == "Self" && assoc != "" {
					// If the trait's associated type declaration itself implies `'static`, skip.
					if decl := assocTypeDecl(sup, assoc); decl != nil {
						for _, db := range decl.Bounds {
							if db.Lifetime == "'static" {
								return "", ""
							}
						}
					}
					return rt.Name, assoc
				}
			}
		}
	}
	return "", ""
}

// projOutlives reports whether `<paramName>::<assocName>` is known to outlive
// `targetLt` via an explicit `where T::Assoc: 'r` bound or a signature type
// like `&'r T::Assoc`.
func (ck *checker) projOutlives(paramName, assocName, targetLt string) bool {
	if targetLt == "" || targetLt == "'_" {
		return true
	}
	reaches := func(lt string) bool {
		return lt == "'static" || lt == targetLt
	}
	isThisProj := func(t syntax.Type) bool {
		p, a := splitParamProj(t)
		return p == paramName && a == assocName
	}
	// Check explicit where-clauses `T::Assoc: 'r`.
	for _, g := range ck.genericDecls {
		for _, w := range g.Where {
			if w.Type != nil && isThisProj(w.Type) {
				for _, b := range w.Bounds {
					if b.Lifetime != "" && b.Lifetime != "use" && reaches(b.Lifetime) {
						return true
					}
					if b.Trait != nil && !b.Maybe {
						var td *TraitDef
						ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
						if td != nil && ck.traitPathImpliesLt(td, b.Trait, targetLt, reaches, map[*TraitDef]bool{}) {
							return true
						}
					}
				}
			}
		}
	}
	// Check WF-implied `&'r T::Assoc` in curSig.
	if ck.curSig != nil {
		var hasRef func(t syntax.Type) bool
		hasRef = func(t syntax.Type) bool {
			if t == nil {
				return false
			}
			switch x := unparenType(t).(type) {
			case *syntax.RefType:
				if x.Lifetime != "" && x.Lifetime != "'_" && reaches(x.Lifetime) && isThisProj(x.Elem) {
					return true
				}
				return hasRef(x.Elem)
			case *syntax.TupleType:
				for _, el := range x.Elems {
					if hasRef(el) {
						return true
					}
				}
			case *syntax.PathType:
				if x.Path != nil {
					for _, s := range x.Path.Segments {
						if s.Args != nil {
							for _, a := range s.Args.Args {
								if a.Type != nil && hasRef(a.Type) {
									return true
								}
							}
						}
					}
				}
			}
			return false
		}
		for _, p := range ck.curSig.Params {
			if hasRef(p.Type) {
				return true
			}
		}
		if hasRef(ck.curSig.Ret) {
			return true
		}
	}
	return false
}

func (ck *checker) checkBoxDynAssoc(arg syntax.Expr, targetLt string, pos syntax.Pos) {
	paramName, assocName := ck.exprAssocOrigin(arg)
	if paramName == "" || assocName == "" {
		return
	}
	if ck.paramOutlives(paramName, targetLt, true) || ck.projOutlives(paramName, assocName, targetLt) {
		return
	}
	if targetLt == "'static" {
		ck.errorf(pos, "E0310", "the associated type `%s::%s` may not live long enough", paramName, assocName)
	} else {
		ck.errorf(pos, "E0309", "the associated type `%s::%s` may not live long enough", paramName, assocName)
	}
}

// checkAssignBoxDyn checks `self.field = Box::new(...)` when the struct field
// has type `Box<dyn Trait + 'r>`.
func (ck *checker) checkAssignBoxDyn(e *syntax.AssignExpr) {
	if e.Op != "=" {
		return
	}
	fe, ok := unparenExpr(e.L).(*syntax.FieldExpr)
	if !ok {
		return
	}
	recv := stripRefs(ck.exprTys[fe.X])
	if !recv.known() || recv.Def.Item == nil {
		return
	}
	si, ok := recv.Def.Item.(*syntax.StructItem)
	if !ok {
		return
	}
	for _, f := range si.Fields {
		if f.Name == fe.Name && f.Type != nil {
			if targetLt, ok := ck.boxDynLifetime(f.Type); ok {
				ck.checkBoxDynExpr(e.R, targetLt)
			}
			return
		}
	}
}

// implSupertraitOutlives reports E0310/E0309 when `impl Trait for T` fails a
// lifetime supertrait bound declared on `Trait` (e.g. `trait Foo: 'static`).
func (ck *checker) implSupertraitOutlives(it *syntax.ImplItem, td *TraitDef) {
	if it == nil || it.SelfTy == nil || td == nil || td.Item == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main || it.Negative {
		return
	}
	name := bareParam(it.SelfTy)
	if name == "" {
		return
	}
	// Check if td (or any transitive supertrait) requires `'static`.
	requiresStatic := ck.traitImpliesStatic(td)
	if !requiresStatic {
		for _, w := range td.Item.Generics.Where {
			if pt, ok := unparenType(w.Type).(*syntax.PathType); ok && pt.Path != nil &&
				pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" {
				for _, b := range w.Bounds {
					if b.Lifetime == "'static" {
						requiresStatic = true
						break
					}
				}
			}
		}
	}
	if !requiresStatic {
		return
	}
	// Do not use the trait currently being implemented to prove its own supertrait!
	savedImpl := ck.curImpl
	ck.curImpl = nil
	ok := ck.paramOutlives(name, "'static", false)
	ck.curImpl = savedImpl
	if !ok {
		pos := typePos(it.SelfTy)
		if it.Trait != nil && it.Trait.Pos.Line > 0 {
			pos = it.Trait.Pos
		}
		ck.staticErr(pos, name)
	}
}

// wfPathOutlives checks two outlives WF requirements on a user struct/enum `S<Args>`:
//  1. Inside a body (`inBody`), direct `P: 'static` bounds on `S` (`struct Static<T: 'static>`).
//  2. Everywhere (signatures, impl headers, bodies), `'static` bounds on a unique
//     trait impl needed to satisfy `P: Trait` on `S` (since implied bounds do not
//     look through trait impls).
func (ck *checker) wfPathOutlives(pt *syntax.PathType, d *TypeDef, g *syntax.Generics, args []syntax.Type) {
	if d == nil || g == nil || len(args) == 0 {
		return
	}
	inBody := ck.flow.moved != nil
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
		// 1. Direct `P: 'static` bound on the struct/enum (checked in bodies only).
		if inBody && paramRequiresStatic(g, p.Name) {
			if name := bareParam(at); name != "" && !ck.staticOK(name, true) {
				pos := pt.Path.Pos
				if ck.wfSitePos.Line > 0 {
					pos = ck.wfSitePos
				}
				ck.staticErr(pos, name)
			}
		}
		// 2. Trait impl `'static` bounds required to prove `at: Tr` for `P: Tr`.
		if bareParam(at) != "" {
			continue
		}
		for _, b := range paramBounds(g, p.Name) {
			if b.Maybe || b.Trait == nil {
				continue
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, d.Mod, nil).(*TraitDef) })
			if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
				continue
			}
			ck.checkTraitImplOutlivesWF(tr, at, pt.Path.Pos, inBody)
		}
	}
}

// checkTraitImplOutlivesWF checks whether proving `at: tr` selects a unique
// impl whose `'static` bounds (on type parameters or projections like `P::Error`)
// are not satisfied in the current scope.
func (ck *checker) checkTraitImplOutlivesWF(tr *TraitDef, at syntax.Type, pos syntax.Pos, inBody bool) {
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait == tr {
			return
		}
	}
	var cand *Impl
	var candMap map[string]syntax.Type
	for _, im := range tr.Impls {
		if im.Item == nil || im.Item.SelfTy == nil {
			return
		}
		m, ok := ck.matchSyntaxSelfTy(im.Item.SelfTy, im.Mod, im.Params, at)
		if !ok {
			continue
		}
		if cand != nil {
			return
		}
		cand = im
		candMap = m
	}
	if cand == nil || len(candMap) == 0 {
		return
	}
	// Check `X: 'static` bounds on cand's type parameters.
	for _, gp := range cand.Item.Generics.Params {
		if gp.Kind != syntax.TypeParam {
			continue
		}
		if !paramRequiresStatic(&cand.Item.Generics, gp.Name) {
			continue
		}
		if sub, ok := candMap[gp.Name]; ok {
			if name := bareParam(sub); name != "" && !ck.paramOutlives(name, "'static", inBody) {
				ck.staticErr(pos, name)
				return
			}
		}
	}
	// Check `P::Error: 'static` projection bounds in cand's where-clauses.
	for _, w := range cand.Item.Generics.Where {
		if w.Type == nil {
			continue
		}
		pName, pAssoc := splitParamProj(w.Type)
		if pName == "" || pAssoc == "" {
			continue
		}
		needsStatic := false
		for _, wb := range w.Bounds {
			if wb.Lifetime == "'static" {
				needsStatic = true
				break
			}
		}
		if !needsStatic {
			continue
		}
		if sub, ok := candMap[pName]; ok {
			if name := bareParam(sub); name != "" && ck.isGeneric(name) {
				if !ck.paramOutlives(name, "'static", inBody) && !ck.projOutlives(name, pAssoc, "'static") {
					ck.errorf(pos, "E0310", "the associated type `%s::%s` may not live long enough", name, pAssoc)
					return
				}
			}
		}
	}
}

// matchSyntaxSelfTy syntactically matches an impl's `SelfTy` (e.g. `(X,)` or
// `ServiceChain<P, S>`) against a written type argument `at`, returning a map
// from impl type parameter names to the matched syntax types.
func (ck *checker) matchSyntaxSelfTy(selfTy syntax.Type, selfMod *Module, implParams []string, at syntax.Type) (map[string]syntax.Type, bool) {
	isImplParam := map[string]bool{}
	for _, p := range implParams {
		isImplParam[p] = true
	}
	out := map[string]syntax.Type{}
	var walk func(pat, arg syntax.Type) bool
	walk = func(pat, arg syntax.Type) bool {
		if pat == nil || arg == nil {
			return false
		}
		pat = unparenType(pat)
		arg = unparenType(arg)
		if p := bareParam(pat); p != "" && isImplParam[p] {
			out[p] = arg
			return true
		}
		switch pt := pat.(type) {
		case *syntax.TupleType:
			at, ok := arg.(*syntax.TupleType)
			if !ok || len(pt.Elems) != len(at.Elems) {
				return false
			}
			for i := range pt.Elems {
				if !walk(pt.Elems[i], at.Elems[i]) {
					return false
				}
			}
			return true
		case *syntax.PathType:
			at, ok := arg.(*syntax.PathType)
			if !ok || pt.Path == nil || at.Path == nil || pt.Path.QSelf != nil || at.Path.QSelf != nil {
				return false
			}
			var pd, ad *TypeDef
			ck.quiet(func() { pd, _ = ck.in.resolvePathIn(pt.Path, nsType, selfMod, nil).(*TypeDef) })
			ck.quiet(func() { ad, _ = ck.in.resolvePathIn(at.Path, nsType, ck.mod, nil).(*TypeDef) })
			if pd == nil || pd != ad {
				return false
			}
			pga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
			aga := at.Path.Segments[len(at.Path.Segments)-1].Args
			if (pga == nil) != (aga == nil) {
				return false
			}
			if pga == nil {
				return true
			}
			var pArgs, aArgs []syntax.Type
			for _, a := range pga.Args {
				if a.Type != nil && a.AssocName == "" {
					pArgs = append(pArgs, a.Type)
				}
			}
			for _, a := range aga.Args {
				if a.Type != nil && a.AssocName == "" {
					aArgs = append(aArgs, a.Type)
				}
			}
			if len(pArgs) != len(aArgs) {
				return false
			}
			for i := range pArgs {
				if !walk(pArgs[i], aArgs[i]) {
					return false
				}
			}
			return true
		}
		return false
	}
	if !walk(selfTy, at) {
		return nil, false
	}
	return out, true
}

// checkAnyMethodOutlives reports E0310 for `e.is::<T>()`, `e.downcast_ref::<T>()`,
// `e.downcast_mut::<T>()`, and `e.downcast::<T>()` on `dyn Any` / `dyn Error`
// when `T` is a type parameter not known to outlive `'static`.
func (ck *checker) checkAnyMethodOutlives(e *syntax.MethodCallExpr, recv *Ty) {
	switch e.Method {
	case "is", "downcast_ref", "downcast_mut", "downcast":
	default:
		return
	}
	if len(e.Args) != 0 || ck.in.g.userMethods[e.Method] || e.Turbo == nil || e.Turbo.Paren || len(e.Turbo.Args) != 1 || e.Turbo.Args[0].Type == nil {
		return
	}
	if recv != nil {
		base := stripRefs(recv)
		if base.known() && base.Def == boxDef && len(base.Args) == 1 {
			base = base.Args[0]
		}
		if base != nil && base.K != TyDyn {
			return
		}
	}
	if name := bareParam(e.Turbo.Args[0].Type); name != "" && !ck.staticOK(name, true) {
		ck.staticErr(e.Pos, name)
	}
}

// checkAsyncTraitRetRefImpl reports E0310 for `async fn foo() -> &'static impl T`
// in a trait definition when `impl T` does not outlive `'static`.
func (ck *checker) checkAsyncTraitRetRefImpl(sig *syntax.FnSig) {
	if !sig.Async || ck.scopeTrait == nil || ck.curImpl != nil || sig.Ret == nil {
		return
	}
	rt, ok := unparenType(sig.Ret).(*syntax.RefType)
	if !ok || rt.Lifetime != "'static" {
		return
	}
	it, ok := unparenType(rt.Elem).(*syntax.ImplTraitType)
	if !ok {
		return
	}
	if !ck.apitOutlives(it.Bounds, "'static") {
		ck.errorf(typePos(sig.Ret), "E0310", "the associated type `impl Trait` may not live long enough")
	}
}
