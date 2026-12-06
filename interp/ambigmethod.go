package interp

import "github.com/TechDufus/go-rust/syntax"

// Ambiguous method and associated item calls (E0034):
//   - concrete receivers (owned or through `&`/`&mut` autoderef) when two
//     in-scope user traits both implement a method of the same receiver
//     mode (by value, `&self`, `&mut self`) and no inherent method wins at
//     that or an earlier mode;
//   - generic type parameters (owned or behind `&`/`&mut`) when two traits
//     from the parameter's bounds (including supertraits) or unconditional
//     in-scope blanket impls declare the method with the same receiver mode;
//   - trait objects (`dyn T`) when an inherent impl on `dyn T` clashes with
//     a method of `T` (or its supertraits) at the same receiver mode;
//   - associated item paths (`T::item`, `<T>::item`) when two in-scope user
//     traits implemented for `T` both declare an associated fn or const of
//     that name and `T` has no inherent item of that name.

func (ck *checker) ambiguousMethod(e *syntax.MethodCallExpr, recv *Ty) {
	if recv == nil || e.Pos.Line == 0 {
		return
	}
	base, refCount := peelRefs(recv)
	if base == nil {
		return
	}
	switch base.K {
	case TyDyn:
		ck.ambiguousDynMethod(e, base)
	case TyParam:
		ck.ambiguousParamMethod(e, base, refCount)
	case TyDef:
		ck.ambiguousConcreteMethod(e, recv, base, refCount)
	}
}

func peelRefs(t *Ty) (*Ty, int) {
	n := 0
	for t.known() && t.Def == refDef && n < 8 {
		t = t.arg(0)
		n++
	}
	return t, n
}

func (ck *checker) ambiguousDynMethod(e *syntax.MethodCallExpr, dyn *Ty) {
	var traitByMode [3][]*TraitDef
	var inhByMode [3]int
	seenTrait := map[*TraitDef]bool{}
	seenImpl := map[*Impl]bool{}
	for _, root := range dyn.Traits {
		for _, tr := range ck.allSupertraits(root) {
			if tr != root && ck.anyFeature() {
				continue
			}
			if !seenTrait[tr] && tr.Item != nil {
				seenTrait[tr] = true
				mode := traitMethodMode(tr.Item, e.Method)
				if mode > 2 {
					return
				}
				if mode >= 0 {
					traitByMode[mode] = append(traitByMode[mode], tr)
				}
			}
			for _, im := range tr.dynImpls {
				if im.Trait != nil || seenImpl[im] || im.Item == nil {
					continue
				}
				if !ck.dynImplApplies(im, dyn) {
					continue
				}
				seenImpl[im] = true
				f, ok := im.Fns[e.Method]
				if !ok || f.Item == nil {
					continue
				}
				mode := fnSelfMode(f.Item)
				if mode > 2 {
					return
				}
				if mode >= 0 {
					inhByMode[mode]++
				}
			}
		}
	}
	for mode := 0; mode < 3; mode++ {
		total := len(traitByMode[mode]) + inhByMode[mode]
		if total >= 2 {
			ck.errorf(e.Pos, "E0034", "multiple applicable items in scope")
			return
		}
		if total == 1 {
			return
		}
	}
}

// dynImplApplies reports whether an inherent `impl dyn Trait + ...` applies to
// receiver trait object dyn: in Rust, inherent impls on `dyn Trait` vs
// `dyn Trait + Send` vs `dyn Trait + Send + Sync` are distinct target types,
// so the impl's trait set must match dyn's trait set exactly.
func (ck *checker) dynImplApplies(im *Impl, dyn *Ty) bool {
	ast := im.SelfAST
	for {
		pt, ok := ast.(*syntax.ParenType)
		if !ok {
			break
		}
		ast = pt.Elem
	}
	dt, ok := ast.(*syntax.DynTraitType)
	if !ok {
		return true
	}
	want := map[*TraitDef]bool{}
	for _, t := range dyn.Traits {
		want[t] = true
	}
	got := map[*TraitDef]bool{}
	for _, b := range dt.Bounds {
		if b.Trait == nil || b.Maybe {
			continue
		}
		var bt *TraitDef
		ck.quiet(func() { bt, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) })
		if bt == nil || !want[bt] {
			return false
		}
		got[bt] = true
	}
	return len(got) == len(want)
}

func (ck *checker) ambiguousParamMethod(e *syntax.MethodCallExpr, param *Ty, refCount int) {
	if param.Name == "Self" {
		return
	}
	// If called on `&T` / `&mut T`, first check step 0 (unconditional blanket
	// impls apply directly to `&T`, which is Sized).
	if refCount > 0 {
		var step0 [3][]*TraitDef
		seen0 := map[*TraitDef]bool{}
		if !ck.addUnconditionalBlankets(e.Method, false, seen0, &step0) {
			return
		}
		for _, cands := range step0 {
			if len(cands) >= 2 {
				ck.errorf(e.Pos, "E0034", "multiple applicable items in scope")
				return
			}
			if len(cands) == 1 {
				return
			}
		}
		// A where clause on `&T` / `&mut T` may provide a step-0 candidate.
		for _, g := range ck.genericDecls {
			for _, w := range g.Where {
				if pt, ok := w.Type.(*syntax.PathType); !ok || bareParam(pt) != param.Name {
					if mentionsName(w.Type, param.Name) {
						return
					}
				}
			}
		}
	}

	var byMode [3][]*TraitDef
	seen := map[*TraitDef]bool{}
	maybeUnsized := false
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, param.Name) {
			if b.Maybe {
				if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
					maybeUnsized = true
				}
				continue
			}
			if b.Trait == nil {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil {
				return
			}
			for _, tr := range ck.allSupertraits(td) {
				if tr != td && ck.anyFeature() {
					continue
				}
				if seen[tr] || tr.Item == nil {
					continue
				}
				mode := traitMethodMode(tr.Item, e.Method)
				if mode > 2 {
					return
				}
				if mode >= 0 {
					seen[tr] = true
					byMode[mode] = append(byMode[mode], tr)
				}
			}
		}
	}
	if !ck.addUnconditionalBlankets(e.Method, maybeUnsized, seen, &byMode) {
		return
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

func (ck *checker) ambiguousConcreteMethod(e *syntax.MethodCallExpr, recv, base *Ty, refCount int) {
	d := base.Def
	switch {
	case d == ptrDef || d == litIntDef || d == litFloatDef:
		return
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main:
		if d.Kind != TDStruct && d.Kind != TDEnum && d.Kind != TDUnion {
			return
		}
	case !(isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef):
		return // std types: their inherent and trait methods are not all modelled
	case realStdMethods[stdMethodKey(d)][e.Method]:
		return // an inherent (or std trait) method of that name
	}

	// Walk built-in reference autoderef steps from recv down to base.
	cur := recv
	for step := refCount; step >= 0; step-- {
		curMut := step > 0 && cur.Mut
		var inhMode [3]bool
		if step == 0 {
			var ok bool
			inhMode, ok = inherentMethodModes(d, e.Method)
			if !ok {
				return // typed inherent self receiver: not judged
			}
		}
		var byMode [3][]*TraitDef
		seen := map[*TraitDef]bool{}
		for _, im := range ck.in.g.userImpls {
			tr := im.Trait
			if tr == nil || im.SelfDef != d || im.Item == nil || im.Item.Negative ||
				tr.Item == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
				continue
			}
			imDepth, imMut, ok := ck.implRefShape(im)
			if !ok {
				return // type alias SelfAST: leave alone
			}
			if imDepth != step || (step > 0 && imMut != curMut) {
				continue
			}
			if len(im.Params) > 0 {
				if step > 0 && traitMethodMode(tr.Item, e.Method) >= 0 {
					return // generic impl on &T may win at this step
				}
				continue
			}
			if seen[tr] {
				continue
			}
			mode := traitMethodMode(tr.Item, e.Method)
			if mode < 0 {
				continue
			}
			if mode > 2 {
				return // `self: Box<Self>` and other typed receivers: not judged
			}
			if !ck.traitInScope(tr) {
				continue
			}
			seen[tr] = true
			byMode[mode] = append(byMode[mode], tr)
		}
		if !ck.addUnconditionalBlankets(e.Method, false, seen, &byMode) {
			return
		}
		for mode := 0; mode < 3; mode++ {
			if inhMode[mode] {
				return // inherent method wins at this receiver mode
			}
			if len(byMode[mode]) >= 2 {
				ck.errorf(e.Pos, "E0034", "multiple applicable items in scope")
				return
			}
			if len(byMode[mode]) == 1 {
				return
			}
		}
		if step > 0 {
			cur = cur.arg(0)
		}
	}
}

// ambiguousAssocItem reports E0034 for `Type::item` or `<Type>::item` when
// two in-scope user traits implemented for Type both declare an associated
// function or constant of that name and Type has no inherent item of that name.
func (ck *checker) ambiguousAssocItem(path *syntax.Path, ai *assocItem) {
	if path == nil || path.QTrait != nil || len(path.Segments) == 0 || !ai.Ty.known() || ai.Ty.K != TyDef {
		return
	}
	d := ai.Ty.Def
	switch {
	case d == refDef || d == ptrDef || d == litIntDef || d == litFloatDef:
		return
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main:
		if d.Kind != TDStruct && d.Kind != TDEnum && d.Kind != TDUnion {
			return
		}
		if d.Kind == TDEnum {
			if _, isVar := d.VariantIdx[ai.Name]; isVar {
				return
			}
		}
	case !(isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef):
		return
	case realStdMethods[stdMethodKey(d)][ai.Name]:
		return
	}
	if hasTrueInherentItem(d, ai.Name) {
		return
	}
	seen := map[*TraitDef]bool{}
	count := 0
	for _, im := range ck.in.g.userImpls {
		tr := im.Trait
		if tr == nil || seen[tr] || im.SelfDef != d || len(im.Params) > 0 || im.Item == nil || im.Item.Negative ||
			tr.Item == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
			continue
		}
		imDepth, _, ok := ck.implRefShape(im)
		if !ok || imDepth != 0 {
			continue
		}
		if !traitHasAssocItem(tr, ai.Name) || !ck.traitInScope(tr) {
			continue
		}
		seen[tr] = true
		count++
		if count >= 2 {
			at := path.Segments[len(path.Segments)-1].Pos
			if at.Line == 0 {
				at = path.Pos
			}
			ck.errorf(at, "E0034", "multiple applicable items in scope")
			return
		}
	}
}

// addUnconditionalBlankets adds in-scope user traits with an unconditional
// blanket impl `impl<T> Tr for T` (no trait bounds or where clauses) that
// declare method name. Returns false if a typed receiver is encountered.
func (ck *checker) addUnconditionalBlankets(name string, recvMaybeUnsized bool, seen map[*TraitDef]bool, byMode *[3][]*TraitDef) bool {
	for _, im := range ck.in.g.blanketImpls {
		tr := im.Trait
		if tr == nil || seen[tr] || im.Item == nil || im.Item.Negative ||
			tr.Item == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
			continue
		}
		allowUnsized, ok := isUnconditionalBlanket(im)
		if !ok || (recvMaybeUnsized && !allowUnsized) {
			continue
		}
		mode := traitMethodMode(tr.Item, name)
		if mode < 0 {
			continue
		}
		if mode > 2 {
			return false
		}
		if !ck.traitInScope(tr) {
			continue
		}
		seen[tr] = true
		byMode[mode] = append(byMode[mode], tr)
	}
	return true
}

// isUnconditionalBlanket reports whether im is `impl<T> Tr for T` with no
// bounds (other than optional `?Sized`) and no where clauses.
func isUnconditionalBlanket(im *Impl) (allowUnsized bool, ok bool) {
	if im.Item == nil || len(im.Item.Generics.Where) > 0 {
		return false, false
	}
	pt, isPath := im.SelfAST.(*syntax.PathType)
	if !isPath {
		return false, false
	}
	selfParam := bareParam(pt)
	if selfParam == "" {
		return false, false
	}
	found := false
	for _, p := range im.Item.Generics.Params {
		if p.Kind == syntax.LifetimeParam {
			continue
		}
		if p.Kind != syntax.TypeParam || p.Name != selfParam {
			return false, false
		}
		found = true
		for _, b := range p.Bounds {
			if b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
				allowUnsized = true
				continue
			}
			if b.Trait != nil || b.Lifetime != "" {
				return false, false
			}
		}
	}
	return allowUnsized, found
}

// implRefShape returns the reference depth and outer mutability written on
// im.SelfAST, or ok=false if the underlying type is a type alias.
func (ck *checker) implRefShape(im *Impl) (depth int, outerMut bool, ok bool) {
	t := im.SelfAST
	for {
		rt, isRef := t.(*syntax.RefType)
		if !isRef {
			break
		}
		if depth == 0 {
			outerMut = rt.Mut
		}
		depth++
		t = rt.Elem
	}
	if pt, isPath := t.(*syntax.PathType); isPath && pt.Path != nil && pt.Path.QSelf == nil {
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, im.Mod, nil) })
		if _, isAlias := ent.(*TypeAlias); isAlias {
			return 0, false, false
		}
	}
	return depth, outerMut, true
}

// inherentMethodModes returns which receiver modes (0: self, 1: &self,
// 2: &mut self) an inherent impl (`im.Trait == nil`) of d declares for name.
// Returns ok=false if an inherent method uses a typed receiver (`self: Box<Self>`).
func inherentMethodModes(d *TypeDef, name string) (modes [3]bool, ok bool) {
	for _, im := range d.Impls {
		if im.Trait != nil {
			continue
		}
		f, exists := im.Fns[name]
		if !exists || f.Item == nil {
			continue
		}
		m := fnSelfMode(f.Item)
		if m > 2 {
			return modes, false
		}
		if m >= 0 {
			modes[m] = true
		}
	}
	return modes, true
}

// hasTrueInherentItem reports whether an inherent impl (`im.Trait == nil`)
// of d declares a function or constant named name.
func hasTrueInherentItem(d *TypeDef, name string) bool {
	for _, im := range d.Impls {
		if im.Trait != nil {
			continue
		}
		if _, ok := im.Fns[name]; ok {
			return true
		}
		if _, ok := im.Consts[name]; ok {
			return true
		}
	}
	return false
}

func traitHasAssocItem(tr *TraitDef, name string) bool {
	if _, ok := tr.Fns[name]; ok {
		return true
	}
	if _, ok := tr.Consts[name]; ok {
		return true
	}
	return false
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
		return fnSelfMode(f)
	}
	return -1
}

func fnSelfMode(f *syntax.FnItem) int {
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
