package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// checkNoncodeExtra runs additional high-precision static checks targeting
// rustc diagnostics without an E#### error code (precise capturing, GAT
// outlives, const/pattern/union/privacy/dyn/lint/NLL rules).
func (ck *checker) checkNoncodeExtra(f *syntax.File) {
	ck.checkRPITAndGATExtra(f)
	idx := buildNCCrateIndex(ck, f)
	ck.checkWave2Extra(f, idx)
	ck.checkWave3Extra(f, idx)
	ck.checkWave4LintsExtra(f, idx)
	ck.checkWave5Extra(f, idx)
}

// ---------------------------------------------------------------------------
// Wave 1: RPIT precise capturing (`use<...>`), RPITIT refinement/captures,
//         `impl Trait` in HRTB, `async fn` in trait, and GAT required bounds.
// ---------------------------------------------------------------------------

type rpitScope struct {
	inTrait      bool
	inTraitImpl  bool
	traitItem    *syntax.TraitItem
	implItem     *syntax.ImplItem
	parentTypes  []string
	parentConsts []string
	parentLts    []string
	selfLts      []string // lifetimes appearing in `impl<'a> Foo<'a>` Self type
}

func (ck *checker) checkRPITAndGATExtra(f *syntax.File) {
	traits := map[string]*syntax.TraitItem{}
	collectTraitsInItems(f.Items, traits)
	ck.walkRPITItems(f.Items, rpitScope{}, traits)
}

func collectTraitsInItems(items []syntax.Item, out map[string]*syntax.TraitItem) {
	for _, it := range items {
		switch x := it.(type) {
		case *syntax.TraitItem:
			out[x.Name] = x
		case *syntax.ModItem:
			if x.Items != nil {
				collectTraitsInItems(x.Items, out)
			}
		case *syntax.FnItem:
			if x.Body != nil {
				for _, st := range x.Body.Stmts {
					if is, ok := st.(*syntax.ItemStmt); ok {
						collectTraitsInItems([]syntax.Item{is.Item}, out)
					}
				}
			}
		}
	}
}

func (ck *checker) walkRPITItems(items []syntax.Item, sc rpitScope, traits map[string]*syntax.TraitItem) {
	for _, it := range items {
		switch x := it.(type) {
		case *syntax.ModItem:
			if x.Items != nil {
				ck.withLintAttrs(x.Attrs, func() {
					ck.walkRPITItems(x.Items, rpitScope{}, traits)
				})
			}
		case *syntax.TraitItem:
			ck.withLintAttrs(x.Attrs, func() {
				ck.checkGATRequiredOutlives(x)
				tsc := rpitScope{
					inTrait:      true,
					traitItem:    x,
					parentTypes:  ncGenericParamNames(&x.Generics, syntax.TypeParam),
					parentConsts: ncGenericParamNames(&x.Generics, syntax.ConstParam),
					parentLts:    ncGenericParamNames(&x.Generics, syntax.LifetimeParam),
				}
				ck.walkRPITItems(x.Items, tsc, traits)
			})
		case *syntax.ImplItem:
			ck.withLintAttrs(x.Attrs, func() {
				isc := rpitScope{
					inTraitImpl:  x.Trait != nil,
					implItem:     x,
					parentTypes:  ncGenericParamNames(&x.Generics, syntax.TypeParam),
					parentConsts: ncGenericParamNames(&x.Generics, syntax.ConstParam),
					parentLts:    ncGenericParamNames(&x.Generics, syntax.LifetimeParam),
				}
				if x.SelfTy != nil {
					isc.selfLts = ncCollectFreeLifetimesInType(x.SelfTy, nil)
				}
				if x.Trait != nil && len(x.Trait.Segments) > 0 {
					tname := x.Trait.Segments[len(x.Trait.Segments)-1].Name
					if tr := traits[tname]; tr != nil {
						ck.checkTraitImplRPITAndAsync(x, tr)
					}
				}
				ck.walkRPITItems(x.Items, isc, traits)
			})
		case *syntax.FnItem:
			ck.withLintAttrs(x.Attrs, func() {
				ck.checkFnRPITExtra(x, sc)
				if x.Body != nil {
					var inner []syntax.Item
					for _, st := range x.Body.Stmts {
						if is, ok := st.(*syntax.ItemStmt); ok {
							inner = append(inner, is.Item)
						}
					}
					if len(inner) > 0 {
						ck.walkRPITItems(inner, rpitScope{}, traits)
					}
				}
			})
		}
	}
}

func ncGenericParamNames(g *syntax.Generics, kind syntax.GenericParamKind) []string {
	if g == nil {
		return nil
	}
	var out []string
	for _, p := range g.Params {
		if p.Kind == kind && p.Name != "" {
			out = append(out, p.Name)
		}
	}
	return out
}

func (ck *checker) checkFnRPITExtra(fn *syntax.FnItem, sc rpitScope) {
	sig := &fn.Sig
	// 1. Check argument-position `impl Trait` for references to HRTB `for<'a>` lifetimes.
	for _, p := range sig.Params {
		if p.Type != nil {
			ck.checkImplTraitHRTBInType(p.Type, nil)
		}
	}

	// 2. Check return-position `impl Trait` for precise capturing (`use<...>`) and lints.
	if sig.Ret == nil {
		return
	}
	inScopeTypes := append([]string{}, sc.parentTypes...)
	inScopeTypes = append(inScopeTypes, ncGenericParamNames(&sig.Generics, syntax.TypeParam)...)
	inScopeConsts := append([]string{}, sc.parentConsts...)
	inScopeConsts = append(inScopeConsts, ncGenericParamNames(&sig.Generics, syntax.ConstParam)...)
	inScopeLts := append([]string{}, sc.parentLts...)
	inScopeLts = append(inScopeLts, ncGenericParamNames(&sig.Generics, syntax.LifetimeParam)...)
	hasElidedInputLt := ncFnHasElidedInputLifetime(sig)

	var implTraits []*syntax.ImplTraitType
	ncCollectReturnImplTraits(sig.Ret, &implTraits)
	for _, it := range implTraits {
		ck.checkSingleReturnImplTrait(fn, sc, it, inScopeTypes, inScopeConsts, inScopeLts, hasElidedInputLt)
	}
}

func (ck *checker) checkImplTraitHRTBInType(t syntax.Type, hrtb map[string]bool) {
	if t == nil {
		return
	}
	switch x := t.(type) {
	case *syntax.ImplTraitType:
		for _, b := range x.Bounds {
			if b.Lifetime != "" && b.Lifetime != "use" && hrtb[b.Lifetime] {
				ck.errorf(b.LtPos, "", "`impl Trait` can only mention lifetimes from an fn or impl")
			}
			inner := hrtb
			if len(b.ForLifetimes) > 0 {
				inner = copyBoolMap(hrtb)
				for _, lt := range b.ForLifetimes {
					inner[lt] = true
				}
			}
			if b.Trait != nil {
				ck.checkImplTraitHRTBInPath(b.Trait, inner)
			}
		}
	case *syntax.DynTraitType:
		for _, b := range x.Bounds {
			inner := hrtb
			if len(b.ForLifetimes) > 0 {
				inner = copyBoolMap(hrtb)
				for _, lt := range b.ForLifetimes {
					inner[lt] = true
				}
			}
			if b.Trait != nil {
				ck.checkImplTraitHRTBInPath(b.Trait, inner)
			}
		}
	case *syntax.PathType:
		ck.checkImplTraitHRTBInPath(x.Path, hrtb)
	case *syntax.RefType:
		ck.checkImplTraitHRTBInType(x.Elem, hrtb)
	case *syntax.PtrType:
		ck.checkImplTraitHRTBInType(x.Elem, hrtb)
	case *syntax.SliceType:
		ck.checkImplTraitHRTBInType(x.Elem, hrtb)
	case *syntax.ArrayType:
		ck.checkImplTraitHRTBInType(x.Elem, hrtb)
	case *syntax.ParenType:
		ck.checkImplTraitHRTBInType(x.Elem, hrtb)
	case *syntax.TupleType:
		for _, e := range x.Elems {
			ck.checkImplTraitHRTBInType(e, hrtb)
		}
	case *syntax.FnPtrType:
		inner := hrtb
		if len(x.ForLifetimes) > 0 {
			inner = copyBoolMap(hrtb)
			for _, lt := range x.ForLifetimes {
				inner[lt] = true
			}
		}
		for _, p := range x.Params {
			ck.checkImplTraitHRTBInType(p, inner)
		}
		ck.checkImplTraitHRTBInType(x.Ret, inner)
	}
}

func (ck *checker) checkImplTraitHRTBInPath(p *syntax.Path, hrtb map[string]bool) {
	if p == nil {
		return
	}
	if p.QSelf != nil {
		ck.checkImplTraitHRTBInType(p.QSelf, hrtb)
		ck.checkImplTraitHRTBInPath(p.QTrait, hrtb)
	}
	for _, seg := range p.Segments {
		if seg.Args == nil {
			continue
		}
		for _, a := range seg.Args.Args {
			if a.Type != nil {
				ck.checkImplTraitHRTBInType(a.Type, hrtb)
			}
		}
		for _, in := range seg.Args.Inputs {
			ck.checkImplTraitHRTBInType(in, hrtb)
		}
		if seg.Args.Output != nil {
			ck.checkImplTraitHRTBInType(seg.Args.Output, hrtb)
		}
	}
}

func ncCollectReturnImplTraits(t syntax.Type, out *[]*syntax.ImplTraitType) {
	if t == nil {
		return
	}
	switch x := t.(type) {
	case *syntax.ImplTraitType:
		*out = append(*out, x)
	case *syntax.RefType:
		ncCollectReturnImplTraits(x.Elem, out)
	case *syntax.PtrType:
		ncCollectReturnImplTraits(x.Elem, out)
	case *syntax.SliceType:
		ncCollectReturnImplTraits(x.Elem, out)
	case *syntax.ArrayType:
		ncCollectReturnImplTraits(x.Elem, out)
	case *syntax.ParenType:
		ncCollectReturnImplTraits(x.Elem, out)
	case *syntax.TupleType:
		for _, e := range x.Elems {
			ncCollectReturnImplTraits(e, out)
		}
	case *syntax.PathType:
		if x.Path != nil {
			for _, seg := range x.Path.Segments {
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if a.Type != nil {
							ncCollectReturnImplTraits(a.Type, out)
						}
					}
					if seg.Args.Output != nil {
						ncCollectReturnImplTraits(seg.Args.Output, out)
					}
				}
			}
		}
	}
}

func ncFnHasElidedInputLifetime(sig *syntax.FnSig) bool {
	if sig.SelfParam != nil && sig.SelfParam.Ref && (sig.SelfParam.Lifetime == "" || sig.SelfParam.Lifetime == "'_") {
		return true
	}
	for _, p := range sig.Params {
		if p.Type != nil && ncTypeHasElidedLifetime(p.Type) {
			return true
		}
	}
	return false
}

func ncTypeHasElidedLifetime(t syntax.Type) bool {
	if t == nil {
		return false
	}
	switch x := t.(type) {
	case *syntax.RefType:
		if x.Lifetime == "" || x.Lifetime == "'_" {
			return true
		}
		return ncTypeHasElidedLifetime(x.Elem)
	case *syntax.PtrType:
		return ncTypeHasElidedLifetime(x.Elem)
	case *syntax.SliceType:
		return ncTypeHasElidedLifetime(x.Elem)
	case *syntax.ArrayType:
		return ncTypeHasElidedLifetime(x.Elem)
	case *syntax.ParenType:
		return ncTypeHasElidedLifetime(x.Elem)
	case *syntax.TupleType:
		for _, e := range x.Elems {
			if ncTypeHasElidedLifetime(e) {
				return true
			}
		}
	case *syntax.PathType:
		if x.Path != nil {
			for _, seg := range x.Path.Segments {
				if seg.Args == nil {
					continue
				}
				for _, a := range seg.Args.Args {
					if a.Lifetime == "'_" {
						return true
					}
					if a.Type != nil && ncTypeHasElidedLifetime(a.Type) {
						return true
					}
				}
			}
		}
	}
	return false
}

func ncCollectFreeLifetimesInType(t syntax.Type, bound map[string]bool) []string {
	var out []string
	seen := map[string]bool{}
	add := func(lt string, b map[string]bool) {
		if lt == "" || lt == "'static" || lt == "'_" || b[lt] || seen[lt] {
			return
		}
		seen[lt] = true
		out = append(out, lt)
	}
	var walkTy func(t syntax.Type, b map[string]bool)
	var walkPath func(p *syntax.Path, b map[string]bool)
	walkPath = func(p *syntax.Path, b map[string]bool) {
		if p == nil {
			return
		}
		if p.QSelf != nil {
			walkTy(p.QSelf, b)
			walkPath(p.QTrait, b)
		}
		for _, seg := range p.Segments {
			if seg.Args == nil {
				continue
			}
			for _, a := range seg.Args.Args {
				if a.Lifetime != "" {
					add(a.Lifetime, b)
				}
				if a.Type != nil {
					walkTy(a.Type, b)
				}
			}
			for _, in := range seg.Args.Inputs {
				walkTy(in, b)
			}
			if seg.Args.Output != nil {
				walkTy(seg.Args.Output, b)
			}
		}
	}
	walkTy = func(t syntax.Type, b map[string]bool) {
		if t == nil {
			return
		}
		switch x := t.(type) {
		case *syntax.RefType:
			add(x.Lifetime, b)
			walkTy(x.Elem, b)
		case *syntax.PtrType:
			walkTy(x.Elem, b)
		case *syntax.SliceType:
			walkTy(x.Elem, b)
		case *syntax.ArrayType:
			walkTy(x.Elem, b)
		case *syntax.ParenType:
			walkTy(x.Elem, b)
		case *syntax.TupleType:
			for _, e := range x.Elems {
				walkTy(e, b)
			}
		case *syntax.PathType:
			walkPath(x.Path, b)
		case *syntax.DynTraitType:
			for _, bd := range x.Bounds {
				if bd.Lifetime != "" && bd.Lifetime != "use" {
					add(bd.Lifetime, b)
				}
				nb := b
				if len(bd.ForLifetimes) > 0 {
					nb = copyBoolMap(b)
					for _, fl := range bd.ForLifetimes {
						nb[fl] = true
					}
				}
				walkPath(bd.Trait, nb)
			}
		case *syntax.ImplTraitType:
			for _, bd := range x.Bounds {
				if bd.Lifetime != "" && bd.Lifetime != "use" {
					add(bd.Lifetime, b)
				}
				nb := b
				if len(bd.ForLifetimes) > 0 {
					nb = copyBoolMap(b)
					for _, fl := range bd.ForLifetimes {
						nb[fl] = true
					}
				}
				walkPath(bd.Trait, nb)
			}
		case *syntax.FnPtrType:
			nb := b
			if len(x.ForLifetimes) > 0 {
				nb = copyBoolMap(b)
				for _, fl := range x.ForLifetimes {
					nb[fl] = true
				}
			}
			for _, p := range x.Params {
				walkTy(p, nb)
			}
			walkTy(x.Ret, nb)
		}
	}
	walkTy(t, bound)
	return out
}

func ncBoundsMentionSelf(bounds []syntax.Bound) bool {
	var hasSelfTy func(t syntax.Type) bool
	var hasSelfPath func(p *syntax.Path) bool
	hasSelfPath = func(p *syntax.Path) bool {
		if p == nil {
			return false
		}
		if p.QSelf != nil {
			if hasSelfTy(p.QSelf) || hasSelfPath(p.QTrait) {
				return true
			}
		}
		for _, seg := range p.Segments {
			if seg.Name == "Self" {
				return true
			}
			if seg.Args != nil {
				for _, a := range seg.Args.Args {
					if a.Type != nil && hasSelfTy(a.Type) {
						return true
					}
				}
				for _, in := range seg.Args.Inputs {
					if hasSelfTy(in) {
						return true
					}
				}
				if seg.Args.Output != nil && hasSelfTy(seg.Args.Output) {
					return true
				}
			}
		}
		return false
	}
	hasSelfTy = func(t syntax.Type) bool {
		if t == nil {
			return false
		}
		switch x := t.(type) {
		case *syntax.PathType:
			return hasSelfPath(x.Path)
		case *syntax.RefType:
			return hasSelfTy(x.Elem)
		case *syntax.PtrType:
			return hasSelfTy(x.Elem)
		case *syntax.SliceType:
			return hasSelfTy(x.Elem)
		case *syntax.ArrayType:
			return hasSelfTy(x.Elem)
		case *syntax.ParenType:
			return hasSelfTy(x.Elem)
		case *syntax.TupleType:
			for _, e := range x.Elems {
				if hasSelfTy(e) {
					return true
				}
			}
		}
		return false
	}
	for _, b := range bounds {
		if b.Lifetime == "use" {
			continue
		}
		if hasSelfPath(b.Trait) {
			return true
		}
	}
	return false
}

func (ck *checker) checkSingleReturnImplTrait(
	fn *syntax.FnItem,
	sc rpitScope,
	it *syntax.ImplTraitType,
	inScopeTypes, inScopeConsts, inScopeLts []string,
	hasElidedInputLt bool,
) {
	var useBound *syntax.Bound
	for i := range it.Bounds {
		if it.Bounds[i].Lifetime == "use" {
			useBound = &it.Bounds[i]
			break
		}
	}

	if useBound != nil {
		// Precise capturing rules (`use<...>`).
		seen := map[string]bool{}
		seenNonLt := false
		hadErr := false
		for _, arg := range useBound.UseArgs {
			if seen[arg] && arg != "'_" {
				ck.errorf(useBound.LtPos, "", "cannot capture parameter `%s` twice", arg)
				hadErr = true
			}
			seen[arg] = true
			isLt := strings.HasPrefix(arg, "'")
			if isLt && seenNonLt {
				ck.errorf(useBound.LtPos, "", "lifetime parameter `%s` must be listed before non-lifetime parameters", arg)
				hadErr = true
			}
			if !isLt {
				seenNonLt = true
			}
		}

		// Must mention `Self` in a trait definition.
		if sc.inTrait && !seen["Self"] {
			ck.errorf(it.Pos, "", "`impl Trait` must mention the `Self` type of the trait in `use<...>`")
			hadErr = true
		}
		// Must mention all type parameters in scope.
		for _, tp := range inScopeTypes {
			if !seen[tp] {
				ck.errorf(it.Pos, "", "`impl Trait` must mention all type parameters in scope in `use<...>`")
				hadErr = true
				break
			}
		}
		// Must mention all const parameters in scope.
		for _, cp := range inScopeConsts {
			if !seen[cp] {
				ck.errorf(it.Pos, "", "`impl Trait` must mention all const parameters in scope in `use<...>`")
				hadErr = true
				break
			}
		}

		// Lifetimes required to be captured:
		// (a) Trait header lifetime parameters in RPITIT.
		if sc.inTrait {
			for _, lt := range sc.parentLts {
				if !seen[lt] {
					ck.errorf(it.Pos, "", "`impl Trait` captures lifetime parameter, but it is not mentioned in `use<...>` precise captures list")
					hadErr = true
					break
				}
			}
		}
		// (b) Lifetimes mentioned directly in bounds of `impl Trait`, or indirectly via `Self` in `impl<'a> W<'a>`.
		if !hadErr {
			reqLts := ncCollectFreeLifetimesInType(it, nil)
			if len(sc.selfLts) > 0 && ncBoundsMentionSelf(it.Bounds) {
				reqLts = append(reqLts, sc.selfLts...)
			}
			for _, lt := range reqLts {
				if !seen[lt] {
					ck.errorf(it.Pos, "", "`impl Trait` captures lifetime parameter, but it is not mentioned in `use<...>` precise captures list")
					hadErr = true
					break
				}
			}
		}

		// `impl_trait_redundant_captures` lint (allow-by-default, Edition >= 2024).
		if !hadErr && ck.in.g.edition >= syntax.Edition2024 && ck.lintAllowByDefaultDenied("impl_trait_redundant_captures", fn.Attrs) {
			allCaptured := true
			if sc.inTrait && !seen["Self"] {
				allCaptured = false
			}
			for _, tp := range inScopeTypes {
				if !seen[tp] {
					allCaptured = false
					break
				}
			}
			for _, cp := range inScopeConsts {
				if !seen[cp] {
					allCaptured = false
					break
				}
			}
			for _, lt := range inScopeLts {
				if !seen[lt] {
					allCaptured = false
					break
				}
			}
			if hasElidedInputLt && !seen["'_"] {
				allCaptured = false
			}
			if allCaptured {
				ck.errorf(useBound.LtPos, "", "all possible in-scope parameters are already captured, so `use<...>` syntax is redundant")
			}
		}
		return
	}

	// No `use<...>` bound: check `impl_trait_overcaptures` (allow-by-default, Edition < 2024, non-RPITIT).
	if ck.in.g.edition < syntax.Edition2024 && !sc.inTrait && !sc.inTraitImpl &&
		ck.lintAllowByDefaultDenied("impl_trait_overcaptures", fn.Attrs) {
		mentioned := map[string]bool{}
		for _, lt := range ncCollectFreeLifetimesInType(it, nil) {
			mentioned[lt] = true
		}
		elidedInBounds := ncTypeHasElidedLifetime(it)
		for _, b := range it.Bounds {
			if b.Lifetime == "'_" {
				elidedInBounds = true
			}
		}
		// If `&self` (or `&'a self`) is captured in the `impl Trait` bounds,
		// any lifetime appearing in `Self` (`impl<'tcx> Ctxt<'tcx>`) is implied
		// to outlive that captured lifetime and does not cause an overcapture.
		if fn.Sig.SelfParam != nil && fn.Sig.SelfParam.Ref && len(sc.selfLts) > 0 {
			selfLt := fn.Sig.SelfParam.Lifetime
			selfCaptured := (selfLt == "" || selfLt == "'_") && elidedInBounds || (selfLt != "" && mentioned[selfLt])
			if selfCaptured {
				for _, slt := range sc.selfLts {
					mentioned[slt] = true
				}
			}
		}
		overcaptures := false
		for _, lt := range inScopeLts {
			if !mentioned[lt] {
				overcaptures = true
				break
			}
		}
		if !overcaptures && hasElidedInputLt && !elidedInBounds {
			overcaptures = true
		}
		if overcaptures {
			ck.errorf(it.Pos, "", "`impl Trait` will capture more lifetimes than possibly intended in edition 2024")
		}
	}
}

func (ck *checker) checkTraitImplRPITAndAsync(im *syntax.ImplItem, tr *syntax.TraitItem) {
	traitMethods := map[string]*syntax.FnItem{}
	for _, ti := range tr.Items {
		if f, ok := ti.(*syntax.FnItem); ok {
			traitMethods[f.Name] = f
		}
	}
	for _, ii := range im.Items {
		m, ok := ii.(*syntax.FnItem)
		if !ok {
			continue
		}
		tm := traitMethods[m.Name]
		if tm == nil {
			continue
		}

		// 1. `async fn` in trait implemented as synchronous method returning non-Future.
		if tm.Sig.Async && !m.Sig.Async {
			if ck.isDefinitelyNonFutureRet(m.Sig.Ret) {
				pos := m.Pos
				if m.Sig.Ret != nil {
					pos = typePos(m.Sig.Ret)
				}
				ck.errorf(pos, "", "method should be `async` or return a future, but it is synchronous")
			}
		}

		// 2. RPITIT return type checks.
		trIT, trIsIT := tm.Sig.Ret.(*syntax.ImplTraitType)
		if !trIsIT || tm.Sig.Async {
			continue
		}

		// 2a. Impl captures more method lifetimes than trait definition.
		if mIT, mIsIT := m.Sig.Ret.(*syntax.ImplTraitType); mIsIT {
			trUse := ncFindUseBound(trIT)
			if trUse != nil {
				trMethLts := ncCountCapturedMethodLifetimes(&tm.Sig, trUse)
				mUse := ncFindUseBound(mIT)
				mMethLts := ncCountCapturedMethodLifetimes(&m.Sig, mUse)
				if mMethLts > trMethLts {
					ck.errorf(mIT.Pos, "", "return type captures more lifetimes than trait definition")
				}
			}
		}

		// 2b. `refining_impl_trait` lint (warn-by-default).
		if ck.lintDenied("refining_impl_trait", im.Attrs, m.Attrs) ||
			ck.lintDenied("refining_impl_trait_reachable", im.Attrs, m.Attrs) ||
			ck.lintDenied("refining_impl_trait_internal", im.Attrs, m.Attrs) {
			if mIT, mIsIT := m.Sig.Ret.(*syntax.ImplTraitType); !mIsIT {
				pos := m.Pos
				if m.Sig.Ret != nil {
					pos = typePos(m.Sig.Ret)
				}
				ck.errorf(pos, "", "impl trait in impl method signature does not match trait method signature")
			} else if ncImplBoundsRefining(trIT.Bounds, mIT.Bounds) {
				ck.errorf(mIT.Pos, "", "impl trait in impl method signature does not match trait method signature")
			}
		}
	}
}

func (ck *checker) isDefinitelyNonFutureRet(ret syntax.Type) bool {
	if ret == nil {
		return true
	}
	switch x := ret.(type) {
	case *syntax.TupleType, *syntax.RefType, *syntax.PtrType, *syntax.SliceType, *syntax.ArrayType, *syntax.FnPtrType, *syntax.NeverType:
		return true
	case *syntax.PathType:
		if x.Path != nil && len(x.Path.Segments) == 1 && x.Path.QSelf == nil {
			switch x.Path.Segments[0].Name {
			case "bool", "char", "str", "i8", "i16", "i32", "i64", "i128", "isize",
				"u8", "u16", "u32", "u64", "u128", "usize", "f32", "f64", "String", "Vec":
				return true
			}
		}
	}
	return false
}

func ncFindUseBound(it *syntax.ImplTraitType) *syntax.Bound {
	for i := range it.Bounds {
		if it.Bounds[i].Lifetime == "use" {
			return &it.Bounds[i]
		}
	}
	return nil
}

func ncCountCapturedMethodLifetimes(sig *syntax.FnSig, useBound *syntax.Bound) int {
	methLts := map[string]bool{}
	for _, lt := range ncGenericParamNames(&sig.Generics, syntax.LifetimeParam) {
		methLts[lt] = true
	}
	elided := ncCountElidedInputLifetimes(sig)
	if useBound == nil {
		return len(methLts) + elided
	}
	n := 0
	for _, a := range useBound.UseArgs {
		if a == "'_" {
			if elided > 0 {
				n += elided
			} else {
				n++
			}
		} else if methLts[a] {
			n++
		}
	}
	return n
}

func ncCountElidedInputLifetimes(sig *syntax.FnSig) int {
	n := 0
	if sig.SelfParam != nil && sig.SelfParam.Ref && (sig.SelfParam.Lifetime == "" || sig.SelfParam.Lifetime == "'_") {
		n++
	}
	for _, p := range sig.Params {
		if p.Type != nil && ncTypeHasElidedLifetime(p.Type) {
			n++
		}
	}
	return n
}

func ncImplBoundsRefining(trBounds, implBounds []syntax.Bound) bool {
	trNames := map[string]bool{}
	for _, b := range trBounds {
		if b.Trait != nil && len(b.Trait.Segments) > 0 {
			trNames[b.Trait.Segments[len(b.Trait.Segments)-1].Name] = true
		}
	}
	for _, b := range implBounds {
		if b.Trait != nil && len(b.Trait.Segments) > 0 {
			name := b.Trait.Segments[len(b.Trait.Segments)-1].Name
			if !trNames[name] {
				return true
			}
		}
	}
	return false
}

// checkGATRequiredOutlives reports missing `where Self: 'x` / `where T: 'x`
// bounds on a trait's generic associated type when a trait method signature
// projects `Self::Gat<'a>` alongside `&'a self` or `&'a T`.
func (ck *checker) checkGATRequiredOutlives(tr *syntax.TraitItem) {
	selfIsStatic := false
	for _, b := range tr.Supertraits {
		if b.Lifetime == "'static" {
			selfIsStatic = true
		}
	}
	traitTyParams := map[string]bool{}
	staticTyParams := map[string]bool{}
	for _, p := range tr.Generics.Params {
		if p.Kind == syntax.TypeParam {
			traitTyParams[p.Name] = true
			for _, b := range p.Bounds {
				if b.Lifetime == "'static" {
					staticTyParams[p.Name] = true
				}
			}
		}
	}
	for _, w := range tr.Generics.Where {
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
			for _, b := range w.Bounds {
				if b.Lifetime == "'static" {
					if pt.Path.Segments[0].Name == "Self" {
						selfIsStatic = true
					} else {
						staticTyParams[pt.Path.Segments[0].Name] = true
					}
				}
			}
		}
	}

	gats := map[string]*syntax.TypeAliasItem{}
	for _, it := range tr.Items {
		if at, ok := it.(*syntax.TypeAliasItem); ok {
			if len(ncGenericParamNames(&at.Generics, syntax.LifetimeParam)) > 0 {
				gats[at.Name] = at
			}
		}
	}
	if len(gats) == 0 {
		return
	}

	// Intersect implied `(target, gatLt)` requirements across ALL uses of
	// `Self::Gat<...>` in ALL methods of the trait (params and return type).
	type gatReq struct{ target, gatLt string }
	gatCommon := map[string]map[gatReq]bool{}
	gatUsed := map[string]bool{}
	for _, it := range tr.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok {
			continue
		}
		implied := map[string]map[string]bool{}
		addImplied := func(lt, target string) {
			if lt == "'static" {
				return
			}
			if implied[lt] == nil {
				implied[lt] = map[string]bool{}
			}
			implied[lt][target] = true
		}
		if fn.Sig.SelfParam != nil && fn.Sig.SelfParam.Ref {
			lt := fn.Sig.SelfParam.Lifetime
			if lt == "" {
				lt = "'_"
			}
			if !selfIsStatic {
				addImplied(lt, "Self")
			}
		}
		for _, p := range fn.Sig.Params {
			if p.Type != nil {
				ncCollectParamRefImplied(p.Type, selfIsStatic, traitTyParams, staticTyParams, addImplied)
			}
		}
		// Propagate `'b: 'a` outlives on the method: if `T: 'b` and `'b: 'a`, then `T: 'a`.
		outlives := map[string][]string{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				for _, b := range gp.Bounds {
					if b.Lifetime != "" && b.Lifetime != "use" {
						outlives[gp.Name] = append(outlives[gp.Name], b.Lifetime)
					}
				}
			}
		}
		for _, w := range fn.Sig.Generics.Where {
			if w.Lifetime != "" {
				for _, b := range w.Bounds {
					if b.Lifetime != "" && b.Lifetime != "use" {
						outlives[w.Lifetime] = append(outlives[w.Lifetime], b.Lifetime)
					}
				}
			}
		}
		for changed := true; changed; {
			changed = false
			for bLt, targets := range implied {
				for _, aLt := range outlives[bLt] {
					for tgt := range targets {
						if !implied[aLt][tgt] {
							addImplied(aLt, tgt)
							changed = true
						}
					}
				}
			}
		}

		var projs []*syntax.PathSegment
		for _, p := range fn.Sig.Params {
			ncCollectSelfGatProjs(p.Type, gats, &projs)
		}
		ncCollectSelfGatProjs(fn.Sig.Ret, gats, &projs)
		for _, seg := range projs {
			gat := gats[seg.Name]
			if seg.Args == nil {
				continue
			}
			gatLts := ncGenericParamNames(&gat.Generics, syntax.LifetimeParam)
			var argLts []string
			for _, a := range seg.Args.Args {
				if a.Lifetime != "" {
					argLts = append(argLts, a.Lifetime)
				}
			}
			cur := map[gatReq]bool{}
			for i, argLt := range argLts {
				if i >= len(gatLts) {
					break
				}
				gatLt := gatLts[i]
				for tgt := range implied[argLt] {
					cur[gatReq{tgt, gatLt}] = true
				}
			}
			if !gatUsed[gat.Name] {
				gatUsed[gat.Name] = true
				gatCommon[gat.Name] = cur
			} else {
				for k := range gatCommon[gat.Name] {
					if !cur[k] {
						delete(gatCommon[gat.Name], k)
					}
				}
			}
		}
	}
	for name, reqs := range gatCommon {
		gat := gats[name]
		for req := range reqs {
			if !ncGatHasOutlivesBound(gat, req.target, req.gatLt) {
				ck.errorf(gat.Pos, "", "missing required bound on `%s`", gat.Name)
				break
			}
		}
	}
}

func ncCollectParamRefImplied(t syntax.Type, selfIsStatic bool, traitTyParams, staticTyParams map[string]bool, add func(lt, target string)) {
	if t == nil {
		return
	}
	switch x := t.(type) {
	case *syntax.RefType:
		lt := x.Lifetime
		if lt == "" {
			lt = "'_"
		}
		if pt, ok := x.Elem.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
			name := pt.Path.Segments[0].Name
			if name == "Self" && !selfIsStatic {
				add(lt, "Self")
			} else if traitTyParams[name] && !staticTyParams[name] {
				add(lt, name)
			}
		}
		ncCollectParamRefImplied(x.Elem, selfIsStatic, traitTyParams, staticTyParams, add)
	case *syntax.TupleType:
		for _, e := range x.Elems {
			ncCollectParamRefImplied(e, selfIsStatic, traitTyParams, staticTyParams, add)
		}
	case *syntax.ParenType:
		ncCollectParamRefImplied(x.Elem, selfIsStatic, traitTyParams, staticTyParams, add)
	}
}

func ncCollectSelfGatProjs(t syntax.Type, gats map[string]*syntax.TypeAliasItem, out *[]*syntax.PathSegment) {
	if t == nil {
		return
	}
	switch x := t.(type) {
	case *syntax.PathType:
		if x.Path != nil {
			if x.Path.QSelf == nil && len(x.Path.Segments) == 2 && x.Path.Segments[0].Name == "Self" {
				if gats[x.Path.Segments[1].Name] != nil {
					*out = append(*out, &x.Path.Segments[1])
				}
			}
			for _, seg := range x.Path.Segments {
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if a.Type != nil {
							ncCollectSelfGatProjs(a.Type, gats, out)
						}
					}
					if seg.Args.Output != nil {
						ncCollectSelfGatProjs(seg.Args.Output, gats, out)
					}
				}
			}
		}
	case *syntax.ImplTraitType:
		for _, b := range x.Bounds {
			if b.Trait != nil {
				for _, seg := range b.Trait.Segments {
					if seg.Args != nil {
						for _, a := range seg.Args.Args {
							if a.Type != nil {
								ncCollectSelfGatProjs(a.Type, gats, out)
							}
						}
						if seg.Args.Output != nil {
							ncCollectSelfGatProjs(seg.Args.Output, gats, out)
						}
					}
				}
			}
		}
	case *syntax.RefType:
		ncCollectSelfGatProjs(x.Elem, gats, out)
	case *syntax.TupleType:
		for _, e := range x.Elems {
			ncCollectSelfGatProjs(e, gats, out)
		}
	case *syntax.ParenType:
		ncCollectSelfGatProjs(x.Elem, gats, out)
	}
}

func ncGatHasOutlivesBound(gat *syntax.TypeAliasItem, target, lt string) bool {
	for _, w := range gat.Generics.Where {
		pt, ok := w.Type.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Name != target {
			continue
		}
		for _, b := range w.Bounds {
			if b.Lifetime == lt || b.Lifetime == "'static" {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Wave 2: Unions, Const-in-Pattern, Const Eval & Const Fn, Const Generics,
//         Associated Consts in Type Position, and Casts.
// ---------------------------------------------------------------------------

type ncCrateIndex struct {
	unions       map[string]*syntax.StructItem
	structs      map[string]*syntax.StructItem
	enums        map[string]*syntax.EnumItem
	typeAliases  map[string]syntax.Type
	consts       map[string]*syntax.ConstItem
	assocConsts  map[string]*syntax.ConstItem // "Type::CONST" or "CONST"
	statics      map[string]*syntax.StaticItem
	externStatic map[string]bool
	constFns     map[string]*syntax.FnItem
	userFns      map[string]bool
	traits       map[string]*syntax.TraitItem
	dropTypes    map[string]bool
	macros       map[string]*syntax.MacroRulesItem
	genericsOf   map[string][]syntax.GenericParam // struct/enum/trait name -> generic params
}

func buildNCCrateIndex(ck *checker, f *syntax.File) *ncCrateIndex {
	idx := &ncCrateIndex{
		unions:       map[string]*syntax.StructItem{},
		structs:      map[string]*syntax.StructItem{},
		enums:        map[string]*syntax.EnumItem{},
		typeAliases:  map[string]syntax.Type{},
		consts:       map[string]*syntax.ConstItem{},
		assocConsts:  map[string]*syntax.ConstItem{},
		statics:      map[string]*syntax.StaticItem{},
		externStatic: map[string]bool{},
		constFns:     map[string]*syntax.FnItem{},
		userFns:      map[string]bool{},
		traits:       map[string]*syntax.TraitItem{},
		dropTypes:    map[string]bool{},
		macros:       map[string]*syntax.MacroRulesItem{},
		genericsOf:   map[string][]syntax.GenericParam{},
	}
	var walkItems func(items []syntax.Item)
	walkItems = func(items []syntax.Item) {
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			switch x := it.(type) {
			case *syntax.StructItem:
				if x.Union {
					idx.unions[x.Name] = x
				} else {
					idx.structs[x.Name] = x
				}
				idx.genericsOf[x.Name] = x.Generics.Params
			case *syntax.EnumItem:
				idx.enums[x.Name] = x
				idx.genericsOf[x.Name] = x.Generics.Params
			case *syntax.TypeAliasItem:
				if x.Type != nil {
					idx.typeAliases[x.Name] = x.Type
				}
			case *syntax.ConstItem:
				idx.consts[x.Name] = x
			case *syntax.StaticItem:
				idx.statics[x.Name] = x
			case *syntax.ExternBlockItem:
				for _, ei := range x.Items {
					if st, ok := ei.(*syntax.StaticItem); ok {
						idx.externStatic[st.Name] = true
					}
				}
			case *syntax.FnItem:
				idx.userFns[x.Name] = true
				if x.Sig.Const {
					idx.constFns[x.Name] = x
				}
				if x.Body != nil {
					for _, st := range x.Body.Stmts {
						if is, ok := st.(*syntax.ItemStmt); ok {
							walkItems([]syntax.Item{is.Item})
						}
					}
				}
			case *syntax.TraitItem:
				idx.traits[x.Name] = x
				idx.genericsOf[x.Name] = x.Generics.Params
			case *syntax.ImplItem:
				if x.Trait != nil && len(x.Trait.Segments) > 0 {
					tname := x.Trait.Segments[len(x.Trait.Segments)-1].Name
					if tname == "Drop" {
						if pt, ok := x.SelfTy.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
							idx.dropTypes[pt.Path.Segments[len(pt.Path.Segments)-1].Name] = true
						}
					}
				}
				selfName := ""
				if pt, ok := x.SelfTy.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
					selfName = pt.Path.Segments[len(pt.Path.Segments)-1].Name
				}
				for _, ii := range x.Items {
					if ci, ok := ii.(*syntax.ConstItem); ok {
						if selfName != "" {
							idx.assocConsts[selfName+"::"+ci.Name] = ci
						}
					}
					if fi, ok := ii.(*syntax.FnItem); ok && fi.Sig.Const {
						if selfName != "" {
							idx.constFns[selfName+"::"+fi.Name] = fi
						}
					}
				}
			case *syntax.MacroRulesItem:
				idx.macros[x.Name] = x
			case *syntax.ModItem:
				if x.Items != nil {
					walkItems(x.Items)
				}
			}
		}
	}
	walkItems(f.Items)
	return idx
}

func (ck *checker) checkWave2Extra(f *syntax.File, idx *ncCrateIndex) {
	ck.checkUnionsExtra(f, idx)
	ck.checkConstPatternsExtra(f, idx)
	ck.checkConstEvalExtra(f, idx)
	ck.checkConstGenericsExtra(f, idx)
	ck.checkCastsExtra(f, idx)
}

// --- 2A. Union checks ---

var unionDisallowedDerives = map[string]bool{
	"PartialEq": true, "PartialOrd": true, "Ord": true,
	"Hash": true, "Default": true, "Debug": true,
}

func (ck *checker) checkUnionsExtra(f *syntax.File, idx *ncCrateIndex) {
	var walkItems func(items []syntax.Item)
	walkItems = func(items []syntax.Item) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.StructItem:
				if x.Union {
					if len(x.Fields) == 0 {
						ck.errorf(x.Pos, "", "unions cannot have zero fields")
					}
					if ck.closedCrate() {
						for _, a := range x.Attrs {
							if a.Path != "derive" {
								continue
							}
							for _, tok := range a.Tokens {
								if tok.Kind == syntax.Ident && unionDisallowedDerives[tok.Text] && !ck.userNamed(tok.Text) {
									ck.errorf(tok.Pos, "", "this trait cannot be derived for unions")
								}
							}
						}
					}
				}
			case *syntax.ModItem:
				if x.Items != nil {
					walkItems(x.Items)
				}
			case *syntax.FnItem:
				if x.Body != nil {
					ck.checkUnionManuallyDropDeref(x.Body, idx)
					for _, st := range x.Body.Stmts {
						if is, ok := st.(*syntax.ItemStmt); ok {
							walkItems([]syntax.Item{is.Item})
						}
					}
				}
			case *syntax.ImplItem:
				walkItems(x.Items)
			}
		}
	}
	walkItems(f.Items)
}

// checkUnionManuallyDropDeref checks for implicit DerefMut on a ManuallyDrop
// union field (RFC 2514), e.g. `u.f.0 = ...`, `&mut u.f.0`, `u.f.0.push(0)`.
func (ck *checker) checkUnionManuallyDropDeref(body *syntax.BlockExpr, idx *ncCrateIndex) {
	if len(idx.unions) == 0 {
		return
	}
	// Map local variable name -> union *syntax.StructItem.
	unionVars := map[string]*syntax.StructItem{}
	for _, st := range body.Stmts {
		ls, ok := st.(*syntax.LetStmt)
		if !ok {
			continue
		}
		id, ok := ls.Pat.(*syntax.IdentPat)
		if !ok {
			continue
		}
		if u := ncUnionOfType(ls.Type, idx); u != nil {
			unionVars[id.Name] = u
		} else if se, ok := ls.Init.(*syntax.StructExpr); ok && se.Path != nil && len(se.Path.Segments) > 0 {
			if u := idx.unions[se.Path.Segments[len(se.Path.Segments)-1].Name]; u != nil {
				unionVars[id.Name] = u
			}
		}
	}
	if len(unionVars) == 0 {
		return
	}

	// isImplicitMDDeref reports whether e accesses through a ManuallyDrop field
	// of a union local without an explicit `*` dereference.
	var isImplicitMDDeref func(e syntax.Expr) bool
	isImplicitMDDeref = func(e syntax.Expr) bool {
		fe, ok := e.(*syntax.FieldExpr)
		if !ok {
			return false
		}
		// Peel nested field accesses to find the chain from base local: base.f1.f2...
		var fields []string
		cur := e
		for {
			f, ok := cur.(*syntax.FieldExpr)
			if !ok {
				break
			}
			fields = append([]string{f.Name}, fields...)
			cur = f.X
		}
		pe, ok := cur.(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 {
			return false
		}
		u := unionVars[pe.Path.Segments[0].Name]
		if u == nil || len(fields) < 2 {
			return false
		}
		// Find field type on union u for fields[0].
		var fty syntax.Type
		for _, uf := range u.Fields {
			if uf.Name == fields[0] {
				fty = uf.Type
				break
			}
		}
		if fty == nil {
			return false
		}
		// Walk fields[1:] down fty; if we pass through ManuallyDrop<...> via field access, it's an implicit deref!
		curTy := fty
		for _, fname := range fields[1:] {
			if ncIsManuallyDropType(curTy) {
				return true
			}
			if tt, ok := curTy.(*syntax.TupleType); ok {
				if idxNum, ok := ncParseTupleIdx(fname); ok && idxNum < len(tt.Elems) {
					curTy = tt.Elems[idxNum]
					continue
				}
			}
			return false
		}
		_ = fe
		return false
	}

	visitSyntax(body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.AssignExpr:
			if isImplicitMDDeref(x.L) {
				ck.errorf(x.Pos, "", "not automatically applying `DerefMut` on `ManuallyDrop` union field")
			}
		case *syntax.RefExpr:
			if x.Mut && isImplicitMDDeref(x.X) {
				ck.errorf(x.Pos, "", "not automatically applying `DerefMut` on `ManuallyDrop` union field")
			}
		case *syntax.MethodCallExpr:
			if isImplicitMDDeref(x.Recv) {
				ck.errorf(x.Pos, "", "not automatically applying `DerefMut` on `ManuallyDrop` union field")
			}
		}
		return true
	})
}

func ncUnionOfType(t syntax.Type, idx *ncCrateIndex) *syntax.StructItem {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	return idx.unions[pt.Path.Segments[len(pt.Path.Segments)-1].Name]
}

func ncIsManuallyDropType(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	return pt.Path.Segments[len(pt.Path.Segments)-1].Name == "ManuallyDrop"
}

func ncParseTupleIdx(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n, true
}

// --- 2B. Const-in-Pattern checks ---

func (ck *checker) checkConstPatternsExtra(f *syntax.File, idx *ncCrateIndex) {
	// Precompute cyclic statics (static S whose init transitively references S).
	staticRefs := map[string]map[string]bool{}
	for name, st := range idx.statics {
		refs := map[string]bool{}
		if st.Value != nil {
			visitSyntax(st.Value, func(n any) bool {
				if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					target := pe.Path.Segments[0].Name
					if idx.statics[target] != nil {
						refs[target] = true
					}
				}
				return true
			})
		}
		staticRefs[name] = refs
	}
	isCyclicStatic := func(start string) bool {
		// BFS/DFS to check if start can reach any cycle (or itself).
		visited := map[string]bool{}
		var dfs func(cur string) bool
		dfs = func(cur string) bool {
			for next := range staticRefs[cur] {
				if next == start {
					return true
				}
				if !visited[next] {
					visited[next] = true
					if dfs(next) {
						return true
					}
				}
			}
			return false
		}
		return dfs(start)
	}

	// Walk all functions and blocks, maintaining local const items in scope.
	var checkBlock func(b *syntax.BlockExpr, localConsts map[string]*syntax.ConstItem)
	var checkPat func(p syntax.Pat, scrut syntax.Expr, localConsts map[string]*syntax.ConstItem)

	lookupConst := func(path *syntax.Path, localConsts map[string]*syntax.ConstItem) *syntax.ConstItem {
		if path == nil || len(path.Segments) == 0 {
			return nil
		}
		if len(path.Segments) == 1 {
			name := path.Segments[0].Name
			if c := localConsts[name]; c != nil {
				return c
			}
			return idx.consts[name]
		}
		if len(path.Segments) == 2 {
			key := path.Segments[0].Name + "::" + path.Segments[1].Name
			if c := idx.assocConsts[key]; c != nil {
				return c
			}
		}
		return nil
	}

	checkConstAsPat := func(pos syntax.Pos, ci *syntax.ConstItem, scrut syntax.Expr, localConsts map[string]*syntax.ConstItem) {
		if ci == nil {
			return
		}
		// 1. Union in const pattern.
		if ci.Type != nil && ncTypeContainsUnion(ci.Type, idx, 0) {
			ck.errorf(pos, "", "cannot use unions in constant patterns")
			return
		}
		// 2. Trait object (`dyn ...`) in const pattern.
		if ci.Type != nil && ncTypeContainsDyn(ci.Type, idx, 0) {
			ck.errorf(pos, "", "trait object cannot be used in patterns")
			return
		}
		// 3. Function pointer in const pattern.
		if ci.Type != nil && ncTypeContainsFnPtr(ci.Type, idx, 0) {
			ck.errorf(pos, "", "function pointers and raw pointers not derived from integers in patterns behave unpredictably and should not be relied upon")
			return
		}
		// 4. Raw pointer not derived from an integer in const pattern.
		if ci.Type != nil && ncTypeContainsRawPtr(ci.Type, idx, 0) && ncExprHasNonIntRawPtr(ci.Value, idx, localConsts, 0) {
			ck.errorf(pos, "", "function pointers and raw pointers not derived from integers in patterns behave unpredictably and should not be relied upon")
			return
		}
		// 5. NaN in const pattern.
		if ci.Value != nil && ncExprContainsNaN(ci.Value, idx, localConsts, 0) {
			ck.errorf(pos, "", "cannot use NaN in patterns")
			return
		}
		// 6. Cyclic static reference in const pattern.
		if ci.Value != nil && ncExprRefsCyclicStatic(ci.Value, idx, isCyclicStatic) {
			ck.errorf(pos, "", "constant %s cannot be used as pattern", ci.Name)
			return
		}
		// 7. ManuallyDrop<&...> created via transmute(int) in const pattern.
		if ci.Type != nil && ncIsManuallyDropRef(ci.Type) && ci.Value != nil && ncExprIsIntTransmute(ci.Value) {
			ck.errorf(pos, "", "constant %s cannot be used as pattern", ci.Name)
			return
		}
		// 8. Unsized non-slice struct in const pattern (`&Username` where `struct Username(str)`).
		if ci.Type != nil {
			if name := ncUnsizedNonSliceStructInRef(ci.Type, idx, 0); name != "" {
				ck.errorf(pos, "", "cannot use unsized non-slice type `%s` in constant patterns", name)
				return
			}
		}
		// 9. Non-structural `Cow` in const pattern.
		if ci.Type != nil && !ck.userNamed("Cow") && ncTypeContainsCow(ci.Type, idx, 0) {
			ck.errorf(pos, "", "constant of non-structural type in a pattern")
			return
		}
		// 10. Generic associated const `Option<T>` matched against `Some(fn_item)` or `Some(closure)`.
		if scrut != nil && ncScrutineeHasFnOrClosureInOption(scrut, idx) {
			ck.errorf(pos, "", "constant of non-structural type in a pattern")
			return
		}
	}

	checkPat = func(p syntax.Pat, scrut syntax.Expr, localConsts map[string]*syntax.ConstItem) {
		if p == nil {
			return
		}
		switch x := p.(type) {
		case *syntax.PathPat:
			if ci := lookupConst(x.Path, localConsts); ci != nil {
				checkConstAsPat(x.Path.Pos, ci, scrut, localConsts)
			}
		case *syntax.IdentPat:
			// Single-ident patterns that match a const in scope (e.g. `NAN`, `FOO`, `C`).
			if x.Sub == nil && !x.ByRef && !x.Mut {
				if ci := localConsts[x.Name]; ci != nil {
					checkConstAsPat(x.Pos, ci, scrut, localConsts)
				} else if ci := idx.consts[x.Name]; ci != nil {
					checkConstAsPat(x.Pos, ci, scrut, localConsts)
				}
			}
			if x.Sub != nil {
				checkPat(x.Sub, scrut, localConsts)
			}
		case *syntax.RangePat:
			for _, end := range []syntax.Expr{x.Lo, x.Hi} {
				if pe, ok := end.(*syntax.PathExpr); ok {
					if ci := lookupConst(pe.Path, localConsts); ci != nil {
						if ci.Value != nil && ncExprContainsNaN(ci.Value, idx, localConsts, 0) {
							ck.errorf(pe.Pos, "", "cannot use NaN in patterns")
						}
					}
				}
			}
		case *syntax.TuplePat:
			for _, e := range x.Elems {
				checkPat(e, nil, localConsts)
			}
		case *syntax.TupleStructPat:
			for _, e := range x.Elems {
				checkPat(e, nil, localConsts)
			}
		case *syntax.StructPat:
			for _, f := range x.Fields {
				checkPat(f.Pat, nil, localConsts)
			}
		case *syntax.SlicePat:
			for _, e := range x.Elems {
				checkPat(e, nil, localConsts)
			}
		case *syntax.OrPat:
			for _, a := range x.Alts {
				checkPat(a, scrut, localConsts)
			}
		case *syntax.RefPat:
			checkPat(x.Elem, nil, localConsts)
		case *syntax.ParenPat:
			checkPat(x.Elem, scrut, localConsts)
		}
	}

	var checkExpr func(e syntax.Expr, localConsts map[string]*syntax.ConstItem)
	checkExpr = func(e syntax.Expr, localConsts map[string]*syntax.ConstItem) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *syntax.BlockExpr:
			checkBlock(x, localConsts)
		case *syntax.MatchExpr:
			checkExpr(x.X, localConsts)
			for _, arm := range x.Arms {
				checkPat(arm.Pat, x.X, localConsts)
				checkExpr(arm.Guard, localConsts)
				checkExpr(arm.Body, localConsts)
			}
		case *syntax.IfExpr:
			if le, ok := x.Cond.(*syntax.LetExpr); ok {
				checkExpr(le.X, localConsts)
				checkPat(le.Pat, le.X, localConsts)
			} else {
				checkExpr(x.Cond, localConsts)
			}
			checkBlock(x.Then, localConsts)
			checkExpr(x.Else, localConsts)
		case *syntax.WhileExpr:
			if le, ok := x.Cond.(*syntax.LetExpr); ok {
				checkExpr(le.X, localConsts)
				checkPat(le.Pat, le.X, localConsts)
			} else {
				checkExpr(x.Cond, localConsts)
			}
			checkBlock(x.Body, localConsts)
		case *syntax.LetExpr:
			checkExpr(x.X, localConsts)
			checkPat(x.Pat, x.X, localConsts)
		case *syntax.LoopExpr:
			checkBlock(x.Body, localConsts)
		case *syntax.ForExpr:
			checkExpr(x.Iter, localConsts)
			checkBlock(x.Body, localConsts)
		case *syntax.ClosureExpr:
			checkExpr(x.Body, localConsts)
		case *syntax.CallExpr:
			checkExpr(x.Fn, localConsts)
			for _, a := range x.Args {
				checkExpr(a, localConsts)
			}
		case *syntax.MethodCallExpr:
			checkExpr(x.Recv, localConsts)
			for _, a := range x.Args {
				checkExpr(a, localConsts)
			}
		case *syntax.BinaryExpr:
			checkExpr(x.L, localConsts)
			checkExpr(x.R, localConsts)
		case *syntax.ParenExpr:
			checkExpr(x.X, localConsts)
		case *syntax.RefExpr:
			checkExpr(x.X, localConsts)
		case *syntax.UnaryExpr:
			checkExpr(x.X, localConsts)
		case *syntax.TupleExpr:
			for _, el := range x.Elems {
				checkExpr(el, localConsts)
			}
		case *syntax.ArrayExpr:
			for _, el := range x.Elems {
				checkExpr(el, localConsts)
			}
		}
	}

	checkBlock = func(b *syntax.BlockExpr, outerConsts map[string]*syntax.ConstItem) {
		if b == nil {
			return
		}
		cur := map[string]*syntax.ConstItem{}
		for k, v := range outerConsts {
			cur[k] = v
		}
		for _, st := range b.Stmts {
			if is, ok := st.(*syntax.ItemStmt); ok {
				if ci, ok := is.Item.(*syntax.ConstItem); ok {
					cur[ci.Name] = ci
				}
			}
		}
		for _, st := range b.Stmts {
			switch s := st.(type) {
			case *syntax.LetStmt:
				checkExpr(s.Init, cur)
				checkBlock(s.Else, cur)
			case *syntax.ExprStmt:
				checkExpr(s.Expr, cur)
			case *syntax.ItemStmt:
				if fn, ok := s.Item.(*syntax.FnItem); ok && fn.Body != nil {
					checkBlock(fn.Body, cur)
				}
			}
		}
	}

	var walkItems func(items []syntax.Item, modConsts map[string]*syntax.ConstItem)
	walkItems = func(items []syntax.Item, modConsts map[string]*syntax.ConstItem) {
		cur := map[string]*syntax.ConstItem{}
		for k, v := range modConsts {
			cur[k] = v
		}
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			if ci, ok := it.(*syntax.ConstItem); ok {
				cur[ci.Name] = ci
			}
		}
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			switch x := it.(type) {
			case *syntax.FnItem:
				if x.Body != nil {
					checkBlock(x.Body, cur)
				}
			case *syntax.ImplItem:
				walkItems(x.Items, cur)
			case *syntax.TraitItem:
				walkItems(x.Items, cur)
			case *syntax.ModItem:
				if x.Items != nil {
					walkItems(x.Items, cur)
				}
			}
		}
	}
	walkItems(f.Items, nil)
}

func ncResolveAlias(t syntax.Type, idx *ncCrateIndex, depth int) syntax.Type {
	if depth > 8 || t == nil {
		return t
	}
	if pt, ok := t.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
		if alias := idx.typeAliases[pt.Path.Segments[0].Name]; alias != nil {
			return ncResolveAlias(alias, idx, depth+1)
		}
	}
	return t
}

func ncTypeContainsUnion(t syntax.Type, idx *ncCrateIndex, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	t = ncResolveAlias(t, idx, depth)
	switch x := t.(type) {
	case *syntax.PathType:
		if x.Path != nil && len(x.Path.Segments) > 0 {
			name := x.Path.Segments[len(x.Path.Segments)-1].Name
			if idx.unions[name] != nil {
				return true
			}
			for _, seg := range x.Path.Segments {
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if a.Type != nil && ncTypeContainsUnion(a.Type, idx, depth+1) {
							return true
						}
					}
				}
			}
			if st := idx.structs[name]; st != nil {
				for _, f := range st.Fields {
					if ncTypeContainsUnion(f.Type, idx, depth+1) {
						return true
					}
				}
			}
		}
	case *syntax.RefType:
		return ncTypeContainsUnion(x.Elem, idx, depth+1)
	case *syntax.TupleType:
		for _, e := range x.Elems {
			if ncTypeContainsUnion(e, idx, depth+1) {
				return true
			}
		}
	case *syntax.ArrayType:
		return ncTypeContainsUnion(x.Elem, idx, depth+1)
	case *syntax.SliceType:
		return ncTypeContainsUnion(x.Elem, idx, depth+1)
	case *syntax.ParenType:
		return ncTypeContainsUnion(x.Elem, idx, depth+1)
	}
	return false
}

func ncTypeContainsDyn(t syntax.Type, idx *ncCrateIndex, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	t = ncResolveAlias(t, idx, depth)
	switch x := t.(type) {
	case *syntax.DynTraitType:
		return true
	case *syntax.RefType:
		return ncTypeContainsDyn(x.Elem, idx, depth+1)
	case *syntax.PtrType:
		return ncTypeContainsDyn(x.Elem, idx, depth+1)
	case *syntax.TupleType:
		for _, e := range x.Elems {
			if ncTypeContainsDyn(e, idx, depth+1) {
				return true
			}
		}
	case *syntax.ArrayType:
		return ncTypeContainsDyn(x.Elem, idx, depth+1)
	case *syntax.SliceType:
		return ncTypeContainsDyn(x.Elem, idx, depth+1)
	case *syntax.ParenType:
		return ncTypeContainsDyn(x.Elem, idx, depth+1)
	case *syntax.PathType:
		if x.Path != nil {
			for _, seg := range x.Path.Segments {
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if a.Type != nil && ncTypeContainsDyn(a.Type, idx, depth+1) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func ncTypeContainsFnPtr(t syntax.Type, idx *ncCrateIndex, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	t = ncResolveAlias(t, idx, depth)
	switch x := t.(type) {
	case *syntax.FnPtrType:
		return true
	case *syntax.RefType:
		return ncTypeContainsFnPtr(x.Elem, idx, depth+1)
	case *syntax.TupleType:
		for _, e := range x.Elems {
			if ncTypeContainsFnPtr(e, idx, depth+1) {
				return true
			}
		}
	case *syntax.ArrayType:
		return ncTypeContainsFnPtr(x.Elem, idx, depth+1)
	case *syntax.SliceType:
		return ncTypeContainsFnPtr(x.Elem, idx, depth+1)
	case *syntax.ParenType:
		return ncTypeContainsFnPtr(x.Elem, idx, depth+1)
	case *syntax.PathType:
		if x.Path != nil {
			for _, seg := range x.Path.Segments {
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if a.Type != nil && ncTypeContainsFnPtr(a.Type, idx, depth+1) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func ncTypeContainsRawPtr(t syntax.Type, idx *ncCrateIndex, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	t = ncResolveAlias(t, idx, depth)
	switch x := t.(type) {
	case *syntax.PtrType:
		return true
	case *syntax.RefType:
		return ncTypeContainsRawPtr(x.Elem, idx, depth+1)
	case *syntax.TupleType:
		for _, e := range x.Elems {
			if ncTypeContainsRawPtr(e, idx, depth+1) {
				return true
			}
		}
	case *syntax.ArrayType:
		return ncTypeContainsRawPtr(x.Elem, idx, depth+1)
	case *syntax.SliceType:
		return ncTypeContainsRawPtr(x.Elem, idx, depth+1)
	case *syntax.ParenType:
		return ncTypeContainsRawPtr(x.Elem, idx, depth+1)
	case *syntax.PathType:
		if x.Path != nil {
			for _, seg := range x.Path.Segments {
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if a.Type != nil && ncTypeContainsRawPtr(a.Type, idx, depth+1) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func ncExprHasNonIntRawPtr(e syntax.Expr, idx *ncCrateIndex, localConsts map[string]*syntax.ConstItem, depth int) bool {
	if e == nil || depth > 8 {
		return false
	}
	switch x := e.(type) {
	case *syntax.RefExpr:
		return true
	case *syntax.LitExpr:
		return x.Kind == syntax.LitStr || x.Kind == syntax.LitByteStr
	case *syntax.CastExpr:
		if _, ok := x.Type.(*syntax.PtrType); ok {
			if _, isLit := x.X.(*syntax.LitExpr); isLit {
				return ncExprHasNonIntRawPtr(x.X, idx, localConsts, depth+1)
			}
			return ncExprHasNonIntRawPtr(x.X, idx, localConsts, depth+1)
		}
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			if ncExprHasNonIntRawPtr(el, idx, localConsts, depth+1) {
				return true
			}
		}
	case *syntax.ArrayExpr:
		for _, el := range x.Elems {
			if ncExprHasNonIntRawPtr(el, idx, localConsts, depth+1) {
				return true
			}
		}
	case *syntax.CallExpr:
		for _, a := range x.Args {
			if ncExprHasNonIntRawPtr(a, idx, localConsts, depth+1) {
				return true
			}
		}
	case *syntax.ParenExpr:
		return ncExprHasNonIntRawPtr(x.X, idx, localConsts, depth+1)
	case *syntax.PathExpr:
		if x.Path != nil && len(x.Path.Segments) == 1 {
			name := x.Path.Segments[0].Name
			if c := localConsts[name]; c != nil {
				return ncExprHasNonIntRawPtr(c.Value, idx, localConsts, depth+1)
			}
			if c := idx.consts[name]; c != nil {
				return ncExprHasNonIntRawPtr(c.Value, idx, localConsts, depth+1)
			}
		}
	}
	return false
}

func ncExprContainsNaN(e syntax.Expr, idx *ncCrateIndex, localConsts map[string]*syntax.ConstItem, depth int) bool {
	if e == nil || depth > 8 {
		return false
	}
	switch x := e.(type) {
	case *syntax.PathExpr:
		if x.Path != nil {
			n := len(x.Path.Segments)
			if n >= 2 && x.Path.Segments[n-1].Name == "NAN" && (x.Path.Segments[n-2].Name == "f32" || x.Path.Segments[n-2].Name == "f64") {
				return true
			}
			if n == 1 {
				name := x.Path.Segments[0].Name
				if c := localConsts[name]; c != nil {
					return ncExprContainsNaN(c.Value, idx, localConsts, depth+1)
				}
				if c := idx.consts[name]; c != nil {
					return ncExprContainsNaN(c.Value, idx, localConsts, depth+1)
				}
			}
		}
	case *syntax.CallExpr:
		for _, a := range x.Args {
			if ncExprContainsNaN(a, idx, localConsts, depth+1) {
				return true
			}
		}
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			if ncExprContainsNaN(el, idx, localConsts, depth+1) {
				return true
			}
		}
	case *syntax.ArrayExpr:
		for _, el := range x.Elems {
			if ncExprContainsNaN(el, idx, localConsts, depth+1) {
				return true
			}
		}
	case *syntax.StructExpr:
		for _, f := range x.Fields {
			if ncExprContainsNaN(f.Value, idx, localConsts, depth+1) {
				return true
			}
		}
	case *syntax.RefExpr:
		return ncExprContainsNaN(x.X, idx, localConsts, depth+1)
	case *syntax.ParenExpr:
		return ncExprContainsNaN(x.X, idx, localConsts, depth+1)
	}
	return false
}

func ncExprRefsCyclicStatic(e syntax.Expr, idx *ncCrateIndex, isCyclic func(string) bool) bool {
	found := false
	visitSyntax(e, func(n any) bool {
		if found {
			return false
		}
		if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
			name := pe.Path.Segments[0].Name
			if idx.statics[name] != nil && isCyclic(name) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func ncIsManuallyDropRef(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "ManuallyDrop" || last.Args == nil || len(last.Args.Args) == 0 {
		return false
	}
	_, isRef := last.Args.Args[0].Type.(*syntax.RefType)
	return isRef
}

func ncExprIsIntTransmute(e syntax.Expr) bool {
	found := false
	visitSyntax(e, func(n any) bool {
		if found {
			return false
		}
		if ce, ok := n.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
			if pe, ok := ce.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
				if pe.Path.Segments[len(pe.Path.Segments)-1].Name == "transmute" {
					if lit, ok := ce.Args[0].(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt {
						found = true
						return false
					}
				}
			}
		}
		return true
	})
	return found
}

func ncUnsizedNonSliceStructInRef(t syntax.Type, idx *ncCrateIndex, depth int) string {
	if t == nil || depth > 8 {
		return ""
	}
	t = ncResolveAlias(t, idx, depth)
	if rt, ok := t.(*syntax.RefType); ok {
		return ncIsUnsizedStruct(rt.Elem, idx, depth+1)
	}
	return ""
}

func ncIsUnsizedStruct(t syntax.Type, idx *ncCrateIndex, depth int) string {
	if t == nil || depth > 8 {
		return ""
	}
	t = ncResolveAlias(t, idx, depth)
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return ""
	}
	name := pt.Path.Segments[len(pt.Path.Segments)-1].Name
	st := idx.structs[name]
	if st == nil || len(st.Fields) == 0 {
		return ""
	}
	last := st.Fields[len(st.Fields)-1].Type
	if ncTypeIsUnsizedField(last, idx, depth+1) {
		return name
	}
	return ""
}

func ncTypeIsUnsizedField(t syntax.Type, idx *ncCrateIndex, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	t = ncResolveAlias(t, idx, depth)
	switch x := t.(type) {
	case *syntax.SliceType, *syntax.DynTraitType:
		return true
	case *syntax.PathType:
		if x.Path != nil && len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == "str" {
			return true
		}
		return ncIsUnsizedStruct(t, idx, depth+1) != ""
	}
	return false
}

func ncTypeContainsCow(t syntax.Type, idx *ncCrateIndex, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	t = ncResolveAlias(t, idx, depth)
	switch x := t.(type) {
	case *syntax.PathType:
		if x.Path != nil && len(x.Path.Segments) > 0 {
			name := x.Path.Segments[len(x.Path.Segments)-1].Name
			if name == "Cow" {
				return true
			}
			for _, seg := range x.Path.Segments {
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if a.Type != nil && ncTypeContainsCow(a.Type, idx, depth+1) {
							return true
						}
					}
				}
			}
			if st := idx.structs[name]; st != nil {
				for _, f := range st.Fields {
					if ncTypeContainsCow(f.Type, idx, depth+1) {
						return true
					}
				}
			}
			if en := idx.enums[name]; en != nil {
				for _, v := range en.Variants {
					for _, f := range v.Fields {
						if ncTypeContainsCow(f.Type, idx, depth+1) {
							return true
						}
					}
				}
			}
		}
	case *syntax.RefType:
		return ncTypeContainsCow(x.Elem, idx, depth+1)
	case *syntax.TupleType:
		for _, e := range x.Elems {
			if ncTypeContainsCow(e, idx, depth+1) {
				return true
			}
		}
	case *syntax.ArrayType:
		return ncTypeContainsCow(x.Elem, idx, depth+1)
	case *syntax.SliceType:
		return ncTypeContainsCow(x.Elem, idx, depth+1)
	case *syntax.ParenType:
		return ncTypeContainsCow(x.Elem, idx, depth+1)
	}
	return false
}

func ncScrutineeHasFnOrClosureInOption(scrut syntax.Expr, idx *ncCrateIndex) bool {
	ce, ok := scrut.(*syntax.CallExpr)
	if !ok || len(ce.Args) != 1 {
		return false
	}
	pe, ok := ce.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 || pe.Path.Segments[len(pe.Path.Segments)-1].Name != "Some" {
		return false
	}
	switch a := ce.Args[0].(type) {
	case *syntax.ClosureExpr:
		return true
	case *syntax.PathExpr:
		if a.Path != nil && len(a.Path.Segments) == 1 && idx.userFns[a.Path.Segments[0].Name] {
			return true
		}
	}
	return false
}

// --- 2C. Const Eval & Const Fn checks ---

func (ck *checker) checkConstEvalExtra(f *syntax.File, idx *ncCrateIndex) {
	checkConstExpr := func(e syntax.Expr, expectedRet syntax.Type, isConstFn bool, fnSig *syntax.FnSig, attrs []syntax.Attr) {
		if e == nil {
			return
		}
		// 1. Infinite loop / state-cycling while loop in non-fn const contexts.
		if !isConstFn {
			ck.checkInfiniteConstLoop(e)
		}

		// Collect local/param types for pointer & fn-ptr checks.
		varTypes := map[string]syntax.Type{}
		if fnSig != nil {
			for _, p := range fnSig.Params {
				if id, ok := p.Pat.(*syntax.IdentPat); ok && p.Type != nil {
					varTypes[id.Name] = p.Type
				}
			}
		}
		visitSyntax(e, func(n any) bool {
			if ls, ok := n.(*syntax.LetStmt); ok {
				if id, ok := ls.Pat.(*syntax.IdentPat); ok && ls.Type != nil {
					varTypes[id.Name] = ls.Type
				}
			}
			return true
		})

		isPtrOrFnPtrExpr := func(ex syntax.Expr) bool {
			if ex == nil {
				return false
			}
			switch v := ex.(type) {
			case *syntax.CastExpr:
				if _, ok := v.Type.(*syntax.PtrType); ok {
					return true
				}
				if _, ok := v.Type.(*syntax.FnPtrType); ok {
					return true
				}
			case *syntax.PathExpr:
				if v.Path != nil && len(v.Path.Segments) == 1 {
					if ty := varTypes[v.Path.Segments[0].Name]; ty != nil {
						ty = ncResolveAlias(ty, idx, 0)
						_, isPtr := ty.(*syntax.PtrType)
						_, isFn := ty.(*syntax.FnPtrType)
						return isPtr || isFn
					}
				}
			case *syntax.ParenExpr:
				if ce, ok := v.X.(*syntax.CastExpr); ok {
					_, isPtr := ce.Type.(*syntax.PtrType)
					_, isFn := ce.Type.(*syntax.FnPtrType)
					return isPtr || isFn
				}
			}
			return false
		}

		isFnPtrExpr := func(ex syntax.Expr) bool {
			switch v := ex.(type) {
			case *syntax.PathExpr:
				if v.Path != nil && len(v.Path.Segments) == 1 {
					if ty := varTypes[v.Path.Segments[0].Name]; ty != nil {
						_, isFn := ncResolveAlias(ty, idx, 0).(*syntax.FnPtrType)
						return isFn
					}
				}
			case *syntax.CallExpr:
				if pe, ok := v.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
					var fn *syntax.FnItem
					if len(pe.Path.Segments) == 1 {
						fn = idx.constFns[pe.Path.Segments[0].Name]
					} else if len(pe.Path.Segments) == 2 {
						fn = idx.constFns[pe.Path.Segments[0].Name+"::"+pe.Path.Segments[1].Name]
					}
					if fn != nil && fn.Sig.Ret != nil {
						_, isFn := ncResolveAlias(fn.Sig.Ret, idx, 0).(*syntax.FnPtrType)
						return isFn
					}
				}
			}
			return false
		}

		isRawPtrExpr := func(ex syntax.Expr) bool {
			switch v := ex.(type) {
			case *syntax.CastExpr:
				_, isPtr := v.Type.(*syntax.PtrType)
				return isPtr
			case *syntax.PathExpr:
				if v.Path != nil && len(v.Path.Segments) == 1 {
					if ty := varTypes[v.Path.Segments[0].Name]; ty != nil {
						_, isPtr := ncResolveAlias(ty, idx, 0).(*syntax.PtrType)
						return isPtr
					}
				}
			}
			return false
		}

		visitSyntax(e, func(n any) bool {
			if _, ok := n.(*syntax.ItemStmt); ok {
				return false
			}
			switch x := n.(type) {
			case *syntax.BinaryExpr:
				switch x.Op {
				case "==", "!=", "<", "<=", ">", ">=":
					if isPtrOrFnPtrExpr(x.L) || isPtrOrFnPtrExpr(x.R) {
						ck.errorf(x.L.ExprPos(), "", "pointers cannot be reliably compared during const eval")
					}
				}
			case *syntax.CallExpr:
				// Function pointer call in const/static/const fn.
				if isFnPtrExpr(x.Fn) {
					ck.errorf(x.Pos, "", "function pointer calls are not allowed in constants")
				}
				// `ptr_to_integer_transmute_in_consts` (warn-by-default).
				if len(x.Args) == 1 && ck.lintDenied("ptr_to_integer_transmute_in_consts", attrs) {
					if pe, ok := x.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
						if pe.Path.Segments[len(pe.Path.Segments)-1].Name == "transmute" && isRawPtrExpr(x.Args[0]) && ncIsIntType(expectedRet) {
							ck.errorf(x.Pos, "", "pointers cannot be transmuted to integers during const eval")
						}
					}
				}
			}
			return true
		})

		// Dangling pointer in final value of const/static.
		if !isConstFn && expectedRet != nil && ncTypeContainsRawPtr(expectedRet, idx, 0) {
			ck.checkConstDanglingPtr(e, idx)
		}
	}

	var walkItems func(items []syntax.Item)
	walkItems = func(items []syntax.Item) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.ConstItem:
				ck.withLintAttrs(x.Attrs, func() {
					checkConstExpr(x.Value, x.Type, false, nil, x.Attrs)
				})
			case *syntax.StaticItem:
				ck.withLintAttrs(x.Attrs, func() {
					checkConstExpr(x.Value, x.Type, false, nil, x.Attrs)
				})
			case *syntax.FnItem:
				ck.withLintAttrs(x.Attrs, func() {
					if x.Sig.Const && x.Body != nil {
						checkConstExpr(x.Body, x.Sig.Ret, true, &x.Sig, x.Attrs)
					}
					if x.Body != nil {
						// Check array lengths and inline const blocks inside any fn.
						visitSyntax(x.Body, func(n any) bool {
							switch y := n.(type) {
							case *syntax.ArrayType:
								checkConstExpr(y.Len, nil, false, nil, x.Attrs)
							case *syntax.ArrayRepeatExpr:
								checkConstExpr(y.Len, nil, false, nil, x.Attrs)
							case *syntax.BlockExpr:
								if y.Const {
									checkConstExpr(y, nil, false, nil, x.Attrs)
								}
							case *syntax.ItemStmt:
								walkItems([]syntax.Item{y.Item})
								return false
							}
							return true
						})
					}
				})
			case *syntax.ImplItem:
				ck.withLintAttrs(x.Attrs, func() { walkItems(x.Items) })
			case *syntax.TraitItem:
				ck.withLintAttrs(x.Attrs, func() { walkItems(x.Items) })
			case *syntax.ModItem:
				if x.Items != nil {
					ck.withLintAttrs(x.Attrs, func() { walkItems(x.Items) })
				}
			}
		}
	}
	walkItems(f.Items)
}

func ncIsIntType(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 {
		return false
	}
	switch pt.Path.Segments[0].Name {
	case "u8", "u16", "u32", "u64", "u128", "usize", "i8", "i16", "i32", "i64", "i128", "isize":
		return true
	}
	return false
}

// checkInfiniteConstLoop reports `loop { ... }` with no targeting `break` and
// simple integer `while` loops whose local state cycles identically.
func (ck *checker) checkInfiniteConstLoop(e syntax.Expr) {
	visitSyntax(e, func(n any) bool {
		if _, ok := n.(*syntax.ClosureExpr); ok {
			return false
		}
		if _, ok := n.(*syntax.ItemStmt); ok {
			return false
		}
		switch x := n.(type) {
		case *syntax.LoopExpr:
			if !ncLoopHasBreak(x.Body, x.Label) {
				ck.errorf(x.Pos, "", "constant evaluation is taking a long time")
			}
		case *syntax.BlockExpr:
			// Check simple integer `while` loop state-cycle inside block.
			if pos, ok := ncFindCyclingWhile(x); ok {
				ck.errorf(pos, "", "constant evaluation is taking a long time")
			}
		}
		return true
	})
}

func ncLoopHasBreak(body *syntax.BlockExpr, label string) bool {
	found := false
	var walk func(n any, nestedLoop bool)
	walk = func(n any, nestedLoop bool) {
		if found || n == nil {
			return
		}
		visitSyntax(n, func(cur any) bool {
			if found {
				return false
			}
			switch y := cur.(type) {
			case *syntax.ClosureExpr, *syntax.ItemStmt:
				return false
			case *syntax.BreakExpr:
				if y.Label == "" && !nestedLoop {
					found = true
					return false
				}
				if label != "" && y.Label == label {
					found = true
					return false
				}
			case *syntax.LoopExpr:
				if y.Body != body {
					walk(y.Body, true)
					return false
				}
			case *syntax.WhileExpr:
				walk(y.Body, true)
				return false
			case *syntax.ForExpr:
				walk(y.Body, true)
				return false
			}
			return true
		})
	}
	walk(body, false)
	return found
}

// ncFindCyclingWhile runs a sound, exact state-cycle detector on simple
// integer `while` loops inside a const block (e.g. `let mut n = 0; while n < 5 { n = (n + 1) % 5; }`).
func ncFindCyclingWhile(b *syntax.BlockExpr) (syntax.Pos, bool) {
	if b == nil {
		return syntax.Pos{}, false
	}
	env := map[string]int64{}
	var names []string
	for _, st := range b.Stmts {
		switch s := st.(type) {
		case *syntax.LetStmt:
			if id, ok := s.Pat.(*syntax.IdentPat); ok && s.Init != nil {
				if v, ok := ncEvalSimpleInt(s.Init, env); ok {
					if _, exists := env[id.Name]; !exists {
						names = append(names, id.Name)
					}
					env[id.Name] = v
				}
			}
		case *syntax.ExprStmt:
			we, ok := s.Expr.(*syntax.WhileExpr)
			if !ok || we.Body == nil || len(names) == 0 || len(names) > 4 {
				continue
			}
			if ncLoopHasBreak(we.Body, we.Label) {
				continue
			}
			// Simulate up to 256 iterations; if exact integer state repeats, it is a guaranteed infinite loop.
			seen := map[[4]int64]bool{}
			sim := map[string]int64{}
			for k, v := range env {
				sim[k] = v
			}
			okSim := true
			for step := 0; step < 256; step++ {
				cond, ok := ncEvalSimpleBool(we.Cond, sim)
				if !ok || !cond {
					okSim = false
					break
				}
				var state [4]int64
				for i, nm := range names {
					state[i] = sim[nm]
				}
				if seen[state] {
					return we.Pos, true
				}
				seen[state] = true
				for _, bst := range we.Body.Stmts {
					es, ok := bst.(*syntax.ExprStmt)
					if !ok {
						okSim = false
						break
					}
					ae, ok := es.Expr.(*syntax.AssignExpr)
					if !ok {
						continue
					}
					pe, ok := ae.L.(*syntax.PathExpr)
					if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 {
						continue
					}
					lhs := pe.Path.Segments[0].Name
					if _, tracked := sim[lhs]; !tracked {
						continue // e.g. `x = &0;` doesn't affect integer state
					}
					rv, ok := ncEvalSimpleInt(ae.R, sim)
					if !ok {
						okSim = false
						break
					}
					switch ae.Op {
					case "=":
						sim[lhs] = rv
					case "+=":
						sim[lhs] += rv
					case "-=":
						sim[lhs] -= rv
					default:
						okSim = false
					}
				}
				if !okSim {
					break
				}
			}
		}
	}
	return syntax.Pos{}, false
}

func ncEvalSimpleInt(e syntax.Expr, env map[string]int64) (int64, bool) {
	if e == nil {
		return 0, false
	}
	switch x := e.(type) {
	case *syntax.LitExpr:
		if x.Kind == syntax.LitInt && x.UOK {
			return int64(x.U), true
		}
	case *syntax.PathExpr:
		if x.Path != nil && len(x.Path.Segments) == 1 {
			v, ok := env[x.Path.Segments[0].Name]
			return v, ok
		}
	case *syntax.ParenExpr:
		return ncEvalSimpleInt(x.X, env)
	case *syntax.UnaryExpr:
		if x.Op == "-" {
			v, ok := ncEvalSimpleInt(x.X, env)
			return -v, ok
		}
	case *syntax.BinaryExpr:
		l, ok1 := ncEvalSimpleInt(x.L, env)
		r, ok2 := ncEvalSimpleInt(x.R, env)
		if !ok1 || !ok2 {
			return 0, false
		}
		switch x.Op {
		case "+":
			return l + r, true
		case "-":
			return l - r, true
		case "*":
			return l * r, true
		case "/":
			if r == 0 {
				return 0, false
			}
			return l / r, true
		case "%":
			if r == 0 {
				return 0, false
			}
			return l % r, true
		}
	}
	return 0, false
}

func ncEvalSimpleBool(e syntax.Expr, env map[string]int64) (bool, bool) {
	if e == nil {
		return false, false
	}
	switch x := e.(type) {
	case *syntax.LitExpr:
		if x.Kind == syntax.LitBool {
			return x.Bool, true
		}
	case *syntax.ParenExpr:
		return ncEvalSimpleBool(x.X, env)
	case *syntax.BinaryExpr:
		l, ok1 := ncEvalSimpleInt(x.L, env)
		r, ok2 := ncEvalSimpleInt(x.R, env)
		if !ok1 || !ok2 {
			return false, false
		}
		switch x.Op {
		case "<":
			return l < r, true
		case "<=":
			return l <= r, true
		case ">":
			return l > r, true
		case ">=":
			return l >= r, true
		case "==":
			return l == r, true
		case "!=":
			return l != r, true
		}
	}
	return false, false
}

// checkConstDanglingPtr reports `.as_ptr()` in the final value of a const/static
// called on a temporary `Cell::new(...)`, a `const` item with interior mutability,
// or an array literal referencing an `extern` static (promotion of extern statics is rejected).
func (ck *checker) checkConstDanglingPtr(e syntax.Expr, idx *ncCrateIndex) {
	// Only inspect expressions in value-producing positions (not `.as_ptr().read()`).
	var checkVal func(ex syntax.Expr)
	checkVal = func(ex syntax.Expr) {
		if ex == nil {
			return
		}
		switch x := ex.(type) {
		case *syntax.ParenExpr:
			checkVal(x.X)
		case *syntax.CallExpr:
			for _, a := range x.Args {
				checkVal(a)
			}
		case *syntax.TupleExpr:
			for _, el := range x.Elems {
				checkVal(el)
			}
		case *syntax.ArrayExpr:
			for _, el := range x.Elems {
				checkVal(el)
			}
		case *syntax.StructExpr:
			for _, f := range x.Fields {
				checkVal(f.Value)
			}
		case *syntax.MethodCallExpr:
			if x.Method != "as_ptr" {
				return
			}
			recv := x.Recv
			for {
				if fe, ok := recv.(*syntax.FieldExpr); ok {
					recv = fe.X
					continue
				}
				break
			}
			switch r := recv.(type) {
			case *syntax.CallExpr:
				if pe, ok := r.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 {
					ty := pe.Path.Segments[len(pe.Path.Segments)-2].Name
					meth := pe.Path.Segments[len(pe.Path.Segments)-1].Name
					if meth == "new" && (ty == "Cell" || ty == "UnsafeCell" || ty == "RefCell") {
						ck.errorf(x.Pos, "", "encountered dangling pointer in final value of static")
					}
				}
			case *syntax.PathExpr:
				if r.Path != nil && len(r.Path.Segments) == 1 {
					name := r.Path.Segments[0].Name
					if ci := idx.consts[name]; ci != nil && idx.statics[name] == nil && ncTypeHasInteriorMut(ci.Type) {
						ck.errorf(x.Pos, "", "encountered dangling pointer in final value of static")
					}
				}
			case *syntax.ArrayExpr:
				if ncExprRefsExternStatic(r, idx) {
					ck.errorf(x.Pos, "", "encountered dangling pointer in final value of mutable static")
				}
			}
		}
	}
	checkVal(e)
}

func ncTypeHasInteriorMut(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
			switch pt.Path.Segments[len(pt.Path.Segments)-1].Name {
			case "Cell", "UnsafeCell", "RefCell", "Mutex", "RwLock", "OnceCell":
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func ncExprRefsExternStatic(e syntax.Expr, idx *ncCrateIndex) bool {
	if len(idx.externStatic) == 0 {
		return false
	}
	found := false
	visitSyntax(e, func(n any) bool {
		if found {
			return false
		}
		if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
			if idx.externStatic[pe.Path.Segments[0].Name] {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// --- 2D. Const Generics & Associated Consts in Type Position ---

func (ck *checker) checkConstGenericsExtra(f *syntax.File, idx *ncCrateIndex) {
	type cgScope struct {
		constParamTy map[string]string // const param name -> primitive type name ("usize", "i128", "bool", ...)
		typeParams   map[string]bool
		lifetimes    map[string]bool
	}
	cloneScope := func(sc cgScope) cgScope {
		n := cgScope{
			constParamTy: map[string]string{},
			typeParams:   map[string]bool{},
			lifetimes:    map[string]bool{},
		}
		for k, v := range sc.constParamTy {
			n.constParamTy[k] = v
		}
		for k, v := range sc.typeParams {
			n.typeParams[k] = v
		}
		for k, v := range sc.lifetimes {
			n.lifetimes[k] = v
		}
		return n
	}

	primTypeName := func(t syntax.Type) string {
		pt, ok := t.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 {
			return ""
		}
		switch pt.Path.Segments[0].Name {
		case "usize", "isize", "u8", "u16", "u32", "u64", "u128", "i8", "i16", "i32", "i64", "i128", "bool", "char":
			return pt.Path.Segments[0].Name
		}
		return ""
	}

	macroMentionsConstParam := func(mname string, sc cgScope) (param string, hasBraces bool) {
		mr := idx.macros[mname]
		if mr == nil {
			return "", false
		}
		for _, rule := range mr.Rules {
			if len(rule.Body) > 0 && rule.Body[0].Text == "{" {
				hasBraces = true
			}
			for _, tok := range rule.Body {
				if tok.Kind == syntax.Ident {
					if _, ok := sc.constParamTy[tok.Text]; ok {
						param = tok.Text
					}
				}
			}
		}
		return param, hasBraces
	}

	checkConstArgExpr := func(e syntax.Expr, sc cgScope, isArrayLen bool) {
		if e == nil || ck.anyFeature() {
			return
		}
		// 1. Non-usize const param used directly as array length `[T; N]`.
		if isArrayLen {
			if pe, ok := e.(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
				name := pe.Path.Segments[0].Name
				if ty, ok := sc.constParamTy[name]; ok && ty != "" && ty != "usize" {
					ck.errorf(pe.Pos, "", "the constant `%s` is not of type `usize`", name)
					return
				}
			}
		}
		// 2. Inline `const { ... }` block in array length / const generic arg mentioning generic param.
		if blk, ok := e.(*syntax.BlockExpr); ok && blk.Const {
			found := false
			visitSyntax(blk, func(n any) bool {
				if found {
					return false
				}
				var p *syntax.Path
				switch y := n.(type) {
				case *syntax.PathExpr:
					p = y.Path
				case *syntax.PathType:
					p = y.Path
				}
				if p != nil && p.QSelf == nil && !p.Global && len(p.Segments) > 0 {
					nm := p.Segments[0].Name
					if sc.typeParams[nm] || sc.constParamTy[nm] != "" {
						found = true
						return false
					}
				}
				return true
			})
			if found {
				ck.errorf(blk.Pos, "", "constant expression depends on a generic parameter")
				return
			}
		}
		// 3. Nested braces / multi-statement blocks / macro-expanded nested braces mentioning const param `N`.
		if blk, ok := e.(*syntax.BlockExpr); ok && !blk.Const {
			if len(blk.Stmts) > 1 {
				// Multi-statement block: only non-trivial if a statement has an explicit
				// semicolon (`{ empty!{}; N }`) or >= 2 statements are non-empty (`{ arg!{} arg!{} }`).
				hasSemi := false
				nonEmptyCount := 0
				isEmptyMacroCall := func(mc *syntax.MacroCall) bool {
					if mc == nil || mc.Path == nil || len(mc.Path.Segments) != 1 {
						return false
					}
					mr := idx.macros[mc.Path.Segments[0].Name]
					if mr == nil || len(mr.Rules) == 0 {
						return false
					}
					if len(mr.Rules[0].Body) == 0 {
						return true
					}
					// Indirect empty macro: e.g. `indir!{ empty }` -> `empty!()`.
					if len(mc.Tokens) == 1 && mc.Tokens[0].Kind == syntax.Ident {
						if sub := idx.macros[mc.Tokens[0].Text]; sub != nil && len(sub.Rules) > 0 && len(sub.Rules[0].Body) == 0 {
							return true
						}
					}
					return false
				}
				for _, st := range blk.Stmts {
					switch s := st.(type) {
					case *syntax.EmptyStmt:
						hasSemi = true
					case *syntax.MacroStmt:
						if s.Semi && s.Mac != nil && (s.Mac.Delim != '{' || ncLineHasBraceSemi(ck.in.g.src, int(s.Mac.Pos.Line))) {
							hasSemi = true
						}
						if !isEmptyMacroCall(s.Mac) {
							nonEmptyCount++
						}
					case *syntax.ExprStmt:
						if s.Semi && !s.Implicit {
							hasSemi = true
						}
						if me, ok := s.Expr.(*syntax.MacroExpr); ok {
							if !isEmptyMacroCall(me.Mac) {
								nonEmptyCount++
							}
						} else {
							nonEmptyCount++
						}
					default:
						nonEmptyCount++
					}
				}
				if hasSemi || nonEmptyCount >= 2 {
					var hit string
					var hitPos syntax.Pos
					visitSyntax(blk, func(n any) bool {
						if hit != "" {
							return false
						}
						switch y := n.(type) {
						case *syntax.PathExpr:
							if y.Path != nil && len(y.Path.Segments) == 1 {
								if _, ok := sc.constParamTy[y.Path.Segments[0].Name]; ok {
									hit, hitPos = y.Path.Segments[0].Name, y.Pos
									return false
								}
							}
						case *syntax.MacroCall:
							if y.Path != nil && len(y.Path.Segments) == 1 {
								if p, _ := macroMentionsConstParam(y.Path.Segments[0].Name, sc); p != "" {
									hit, hitPos = p, y.Pos
									return false
								}
							}
						}
						return true
					})
					if hit != "" {
						ck.errorf(hitPos, "", "generic parameters may not be used in const operations: cannot perform const operation using `%s`", hit)
						return
					}
				}
			} else if len(blk.Stmts) == 1 {
				if es, ok := blk.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
					switch inner := es.Expr.(type) {
					case *syntax.BlockExpr:
						// Nested braces `{ { ... } }` containing `N` or a macro expanding to `N`.
						var hit string
						var hitPos syntax.Pos
						visitSyntax(inner, func(n any) bool {
							if hit != "" {
								return false
							}
							switch y := n.(type) {
							case *syntax.PathExpr:
								if y.Path != nil && len(y.Path.Segments) == 1 {
									if _, ok := sc.constParamTy[y.Path.Segments[0].Name]; ok {
										hit, hitPos = y.Path.Segments[0].Name, y.Pos
										return false
									}
								}
							case *syntax.MacroCall:
								if y.Path != nil && len(y.Path.Segments) == 1 {
									if p, _ := macroMentionsConstParam(y.Path.Segments[0].Name, sc); p != "" {
										hit, hitPos = p, y.Pos
										return false
									}
								}
							}
							return true
						})
						if hit != "" {
							ck.errorf(hitPos, "", "generic parameters may not be used in const operations: cannot perform const operation using `%s`", hit)
							return
						}
					case *syntax.MacroExpr:
						// `{ y!() }` where `y!()` expands to `{ N }` (nested braces via macro).
						if inner.Mac != nil && inner.Mac.Path != nil && len(inner.Mac.Path.Segments) == 1 {
							if p, hasBraces := macroMentionsConstParam(inner.Mac.Path.Segments[0].Name, sc); p != "" && hasBraces {
								ck.errorf(inner.Pos, "", "generic parameters may not be used in const operations: cannot perform const operation using `%s`", p)
								return
							}
						}
					}
				}
			}
		}
	}

	checkGenerics := func(g *syntax.Generics, parent cgScope) cgScope {
		sc := cloneScope(parent)
		for _, p := range g.Params {
			switch p.Kind {
			case syntax.LifetimeParam:
				sc.lifetimes[p.Name] = true
			case syntax.TypeParam:
				sc.typeParams[p.Name] = true
			case syntax.ConstParam:
				sc.constParamTy[p.Name] = primTypeName(p.Type)
				// Projection as type of const generic parameter: `<T as Tr>::Assoc` or `Self::Assoc`.
				if pt, ok := p.Type.(*syntax.PathType); ok && pt.Path != nil {
					if pt.Path.QSelf != nil || (len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Name == "Self") {
						ck.errorf(p.Pos, "", "forbidden as the type of a const generic parameter")
					}
				}
				// Outer lifetime in const generic default (`const N: usize = { let x: &'a (); 3 }`).
				if p.ConstDefault != nil && len(sc.lifetimes) > 0 {
					visitSyntax(p.ConstDefault, func(n any) bool {
						if _, ok := n.(*syntax.ItemStmt); ok {
							return false
						}
						if rt, ok := n.(*syntax.RefType); ok && sc.lifetimes[rt.Lifetime] {
							ck.errorf(rt.Pos, "", "generic parameters may not be used in const operations: cannot perform const operation using `%s`", rt.Lifetime)
							return false
						}
						return true
					})
				}
			}
		}
		return sc
	}

	checkTypeNode := func(t syntax.Type, sc cgScope, inTrait *syntax.TraitItem) {
		if t == nil {
			return
		}
		visitSyntax(t, func(n any) bool {
			switch x := n.(type) {
			case *syntax.ArrayType:
				checkConstArgExpr(x.Len, sc, true)
			case *syntax.Path:
				// Check Self::CONST in type position inside a trait.
				if inTrait != nil && x.QSelf == nil && len(x.Segments) == 2 && x.Segments[0].Name == "Self" {
					assoc := x.Segments[1].Name
					if ncTraitHasAssocConstOnly(inTrait, assoc, idx) {
						ck.errorf(x.Segments[1].Pos, "", "expected type, found constant")
					}
				}
				// Check const param type mismatch in generic args AND assoc const in trait bound (`Trait<K: Copy>`).
				for _, seg := range x.Segments {
					if seg.Args == nil {
						continue
					}
					// Assoc const in bound/binding: `Trait<K: Copy>` or `Trait<K = ...>`.
					if tr := idx.traits[seg.Name]; tr != nil {
						for _, a := range seg.Args.Args {
							if a.AssocName != "" && ncTraitHasAssocConstOnly(tr, a.AssocName, idx) {
								ck.errorf(a.AssocPos, "", "expected type, found constant")
							}
						}
					}
					// Const arg expressions & const param type mismatches.
					params := idx.genericsOf[seg.Name]
					nonLtIdx := 0
					var nonLtParams []syntax.GenericParam
					for _, gp := range params {
						if gp.Kind != syntax.LifetimeParam {
							nonLtParams = append(nonLtParams, gp)
						}
					}
					for _, a := range seg.Args.Args {
						if a.Lifetime != "" || a.AssocName != "" {
							continue
						}
						if a.Const != nil {
							checkConstArgExpr(a.Const, sc, false)
						}
						if nonLtIdx < len(nonLtParams) && nonLtParams[nonLtIdx].Kind == syntax.ConstParam {
							wantTy := primTypeName(nonLtParams[nonLtIdx].Type)
							var argName string
							var argPos syntax.Pos
							if a.Type != nil {
								if pt, ok := a.Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
									argName, argPos = pt.Path.Segments[0].Name, pt.Path.Pos
								}
							} else if a.Const != nil {
								if pe, ok := a.Const.(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
									argName, argPos = pe.Path.Segments[0].Name, pe.Pos
								}
							}
							if argName != "" && wantTy != "" {
								if gotTy, ok := sc.constParamTy[argName]; ok && gotTy != "" && gotTy != wantTy {
									ck.errorf(argPos, "", "the constant `%s` is not of type `%s`", argName, wantTy)
								}
							}
						}
						nonLtIdx++
					}
				}
			}
			return true
		})
	}

	var walkItems func(items []syntax.Item, sc cgScope, inTrait *syntax.TraitItem)
	walkItems = func(items []syntax.Item, sc cgScope, inTrait *syntax.TraitItem) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.StructItem:
				isc := checkGenerics(&x.Generics, sc)
				for _, f := range x.Fields {
					checkTypeNode(f.Type, isc, nil)
				}
			case *syntax.EnumItem:
				isc := checkGenerics(&x.Generics, sc)
				for _, v := range x.Variants {
					for _, f := range v.Fields {
						checkTypeNode(f.Type, isc, nil)
					}
				}
			case *syntax.TraitItem:
				tsc := checkGenerics(&x.Generics, sc)
				walkItems(x.Items, tsc, x)
			case *syntax.ImplItem:
				isc := checkGenerics(&x.Generics, sc)
				checkTypeNode(x.SelfTy, isc, nil)
				walkItems(x.Items, isc, nil)
			case *syntax.ConstItem:
				checkTypeNode(x.Type, sc, inTrait)
			case *syntax.TypeAliasItem:
				checkTypeNode(x.Type, sc, inTrait)
			case *syntax.FnItem:
				fsc := checkGenerics(&x.Sig.Generics, sc)
				for _, p := range x.Sig.Params {
					checkTypeNode(p.Type, fsc, inTrait)
				}
				checkTypeNode(x.Sig.Ret, fsc, inTrait)
				if x.Body != nil {
					visitSyntax(x.Body, func(n any) bool {
						switch y := n.(type) {
						case *syntax.ArrayType:
							checkConstArgExpr(y.Len, fsc, true)
						case *syntax.ArrayRepeatExpr:
							checkConstArgExpr(y.Len, fsc, true)
						case *syntax.ItemStmt:
							walkItems([]syntax.Item{y.Item}, fsc, nil)
							return false
						}
						return true
					})
				}
			case *syntax.ModItem:
				if x.Items != nil {
					walkItems(x.Items, cgScope{}, nil)
				}
			}
		}
	}
	walkItems(f.Items, cgScope{}, nil)
}

func ncTraitHasAssocConstOnly(tr *syntax.TraitItem, name string, idx *ncCrateIndex) bool {
	hasConst := false
	hasType := false
	var scan func(t *syntax.TraitItem, depth int)
	scan = func(t *syntax.TraitItem, depth int) {
		if t == nil || depth > 6 {
			return
		}
		for _, it := range t.Items {
			switch x := it.(type) {
			case *syntax.ConstItem:
				if x.Name == name {
					hasConst = true
				}
			case *syntax.TypeAliasItem:
				if x.Name == name {
					hasType = true
				}
			}
		}
		for _, sb := range t.Supertraits {
			if sb.Trait != nil && len(sb.Trait.Segments) > 0 {
				if st := idx.traits[sb.Trait.Segments[len(sb.Trait.Segments)-1].Name]; st != nil {
					scan(st, depth+1)
				}
			}
		}
	}
	scan(tr, 0)
	return hasConst && !hasType
}

// --- 2E. Cast checks ---

func (ck *checker) checkCastsExtra(f *syntax.File, idx *ncCrateIndex) {
	checkExprCasts := func(body any, paramTys map[string]string) {
		varTys := map[string]string{}
		for k, v := range paramTys {
			varTys[k] = v
		}
		visitSyntax(body, func(n any) bool {
			switch x := n.(type) {
			case *syntax.LetStmt:
				if id, ok := x.Pat.(*syntax.IdentPat); ok {
					if pt, ok := x.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
						varTys[id.Name] = pt.Path.Segments[len(pt.Path.Segments)-1].Name
					} else if pe, ok := x.Init.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 2 {
						if idx.enums[pe.Path.Segments[0].Name] != nil {
							varTys[id.Name] = pe.Path.Segments[0].Name
						}
					}
				}
			case *syntax.CastExpr:
				// 1. Casting an enum implementing `Drop` into an integer.
				if ncIsIntType(x.Type) {
					enumName := ""
					switch v := x.X.(type) {
					case *syntax.PathExpr:
						if v.Path != nil && len(v.Path.Segments) == 1 {
							enumName = varTys[v.Path.Segments[0].Name]
						} else if v.Path != nil && len(v.Path.Segments) == 2 && idx.enums[v.Path.Segments[0].Name] != nil {
							enumName = v.Path.Segments[0].Name
						}
					}
					if enumName != "" && idx.enums[enumName] != nil && idx.dropTypes[enumName] {
						ck.errorf(x.X.ExprPos(), "", "cannot cast enum `%s` into integer because it implements `Drop`", enumName)
					}
				}
				// 2. Casting an unsuffixed integer literal > 255 (or negative) into `char`.
				if pt, ok := x.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "char" {
					if lit, ok := x.X.(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && lit.Suffix == "" && (!lit.UOK || lit.U > 255) {
						ck.errorf(x.Pos, "", "only `u8` can be cast into `char`")
					}
				}
			}
			return true
		})
	}

	var walkItems func(items []syntax.Item)
	walkItems = func(items []syntax.Item) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.FnItem:
				ptys := map[string]string{}
				for _, p := range x.Sig.Params {
					if id, ok := p.Pat.(*syntax.IdentPat); ok {
						if pt, ok := p.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
							ptys[id.Name] = pt.Path.Segments[len(pt.Path.Segments)-1].Name
						}
					}
				}
				if x.Body != nil {
					checkExprCasts(x.Body, ptys)
				}
			case *syntax.ConstItem:
				if x.Value != nil {
					checkExprCasts(x.Value, nil)
				}
			case *syntax.StaticItem:
				if x.Value != nil {
					checkExprCasts(x.Value, nil)
				}
			case *syntax.ImplItem:
				walkItems(x.Items)
			case *syntax.ModItem:
				if x.Items != nil {
					walkItems(x.Items)
				}
			}
		}
	}
	walkItems(f.Items)
}

func ncLineHasBraceSemi(src string, line int) bool {
	if src == "" || line <= 0 {
		return false
	}
	cur := 1
	start := 0
	for i := 0; i < len(src); i++ {
		if cur == line {
			end := i
			for end < len(src) && src[end] != '\n' {
				end++
			}
			return strings.Contains(src[start:end], "};")
		}
		if src[i] == '\n' {
			cur++
			start = i + 1
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Wave 3: Privacy, Dyn Trait `where Self: Sized`, Repr `aligned_fields_in_packed`,
//         Imports, Attributes/Codegen/Macros, and Misc Hard Errors.
// ---------------------------------------------------------------------------

func (ck *checker) checkWave3Extra(f *syntax.File, idx *ncCrateIndex) {
	ck.checkPrivacyExtra(f, idx)
	ck.checkDynSizedMethodExtra(f, idx)
	ck.checkPackedAlignExtra(f, idx)
	ck.checkImportsExtra(f, idx)
	ck.checkAttrsAndMacrosExtra(f, idx)
	ck.checkMiscHardErrorsExtra(f, idx)
}

// --- 3A. Privacy checks ---

type ncModInfo struct {
	path        string // "" for crate root, "m", "m::sub"
	parent      string
	pub         bool // whether this module itself is pub
	structs     map[string]*syntax.StructItem
	enums       map[string]*syntax.EnumItem
	traits      map[string]*syntax.TraitItem
	typeAliases map[string]*syntax.TypeAliasItem
}

func ncBuildModTree(f *syntax.File) map[string]*ncModInfo {
	mods := map[string]*ncModInfo{}
	var walk func(path, parent string, pub bool, items []syntax.Item)
	walk = func(path, parent string, pub bool, items []syntax.Item) {
		mi := &ncModInfo{
			path:        path,
			parent:      parent,
			pub:         pub,
			structs:     map[string]*syntax.StructItem{},
			enums:       map[string]*syntax.EnumItem{},
			traits:      map[string]*syntax.TraitItem{},
			typeAliases: map[string]*syntax.TypeAliasItem{},
		}
		mods[path] = mi
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.StructItem:
				mi.structs[x.Name] = x
			case *syntax.EnumItem:
				mi.enums[x.Name] = x
			case *syntax.TraitItem:
				mi.traits[x.Name] = x
			case *syntax.TypeAliasItem:
				mi.typeAliases[x.Name] = x
			case *syntax.ModItem:
				if x.Items != nil {
					child := x.Name
					if path != "" {
						child = path + "::" + x.Name
					}
					walk(child, path, x.Vis.Pub && x.Vis.Scope == "", x.Items)
				}
			}
		}
	}
	walk("", "", true, f.Items)
	return mods
}

// ncVisVisibleFrom reports whether an item/field with visibility vis defined
// in defMod is accessible from useMod.
func ncVisVisibleFrom(vis syntax.Vis, defMod, useMod string) bool {
	if defMod == useMod {
		return true
	}
	// Descendants of defMod can always see private items in defMod.
	if defMod == "" || strings.HasPrefix(useMod, defMod+"::") {
		return true
	}
	if !vis.Pub {
		return false
	}
	switch vis.Scope {
	case "", "crate":
		return true
	case "super":
		parent := ""
		if i := strings.LastIndex(defMod, "::"); i >= 0 {
			parent = defMod[:i]
		}
		return useMod == parent || parent == "" || strings.HasPrefix(useMod, parent+"::")
	case "self":
		return false
	}
	return true
}

func (ck *checker) checkPrivacyExtra(f *syntax.File, idx *ncCrateIndex) {
	mods := ncBuildModTree(f)

	resolveModPath := func(curMod string, segs []syntax.PathSegment) (defMod, itemName string) {
		if len(segs) == 0 {
			return "", ""
		}
		itemName = segs[len(segs)-1].Name
		if len(segs) == 1 {
			return curMod, itemName
		}
		modPath := curMod
		start := 0
		if segs[0].Name == "crate" {
			modPath = ""
			start = 1
		} else if segs[0].Name == "self" {
			start = 1
		}
		for i := start; i < len(segs)-1; i++ {
			s := segs[i].Name
			if s == "super" {
				if j := strings.LastIndex(modPath, "::"); j >= 0 {
					modPath = modPath[:j]
				} else {
					modPath = ""
				}
			} else if modPath == "" {
				modPath = s
			} else {
				modPath = modPath + "::" + s
			}
		}
		return modPath, itemName
	}

	var walkItems func(curMod string, items []syntax.Item)
	walkItems = func(curMod string, items []syntax.Item) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Items != nil {
					child := x.Name
					if curMod != "" {
						child = curMod + "::" + x.Name
					}
					ck.withLintAttrs(x.Attrs, func() {
						walkItems(child, x.Items)
					})
				}
			case *syntax.StructItem:
				// Check private type leaked through `pub type Leak = Priv` in struct fields outside defining module.
				for _, fld := range x.Fields {
					pt, ok := fld.Type.(*syntax.PathType)
					if !ok || pt.Path == nil || len(pt.Path.Segments) < 2 {
						continue
					}
					dm, aname := resolveModPath(curMod, pt.Path.Segments)
					if dm == curMod {
						continue
					}
					if mi := mods[dm]; mi != nil {
						if ta := mi.typeAliases[aname]; ta != nil && ta.Type != nil {
							if apt, ok := ta.Type.(*syntax.PathType); ok && apt.Path != nil && len(apt.Path.Segments) == 1 {
								privName := apt.Path.Segments[0].Name
								if st := mi.structs[privName]; st != nil && !ncVisVisibleFrom(st.Vis, dm, curMod) {
									ck.errorf(fld.Pos, "", "type `%s` is private", privName)
								} else if en := mi.enums[privName]; en != nil && !ncVisVisibleFrom(en.Vis, dm, curMod) {
									ck.errorf(fld.Pos, "", "type `%s` is private", privName)
								}
							}
						}
					}
				}
			case *syntax.FnItem:
				if x.Body != nil {
					visitSyntax(x.Body, func(n any) bool {
						sp, ok := n.(*syntax.StructPat)
						if !ok || sp.Rest || sp.Path == nil || len(sp.Path.Segments) < 2 {
							return true
						}
						dm, sname := resolveModPath(curMod, sp.Path.Segments)
						mi := mods[dm]
						if mi == nil {
							return true
						}
						st := mi.structs[sname]
						if st == nil || st.Union || st.Kind != syntax.NamedFields {
							return true
						}
						named := map[string]bool{}
						for _, pf := range sp.Fields {
							named[pf.Name] = true
						}
						var missVis string
						missInacc := false
						for _, fld := range st.Fields {
							if !named[fld.Name] {
								if ncVisVisibleFrom(fld.Vis, dm, curMod) {
									if missVis == "" {
										missVis = fld.Name
									}
								} else {
									missInacc = true
								}
							}
						}
						if missVis != "" {
							ck.errorf(sp.Path.Pos, "E0027", "pattern does not mention field `%s`", missVis)
						} else if missInacc {
							ck.errorf(sp.Path.Pos, "", "pattern requires `..` due to inaccessible fields")
						}
						return true
					})
				}
			case *syntax.ImplItem:
				walkItems(curMod, x.Items)
			}
		}
	}
	walkItems("", f.Items)

	// `unnameable_types` lint (allow-by-default): pub struct/enum/trait inside a private
	// module referenced in a pub trait impl.
	if ck.lintAllowByDefaultDenied("unnameable_types") {
		// Collect re-exported names at crate root so we don't flag re-exported items.
		reexported := map[string]bool{}
		for _, it := range f.Items {
			if u, ok := it.(*syntax.UseItem); ok && u.Vis.Pub && u.Vis.Scope == "" && u.Tree != nil {
				ncCollectUseLeaves(u.Tree, reexported)
			}
		}
		// Find pub types/traits inside private modules that appear in `impl PubTrait<...> for ...`.
		reported := map[string]bool{}
		for _, it := range f.Items {
			im, ok := it.(*syntax.ImplItem)
			if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
				continue
			}
			trName := im.Trait.Segments[len(im.Trait.Segments)-1].Name
			tr := idx.traits[trName]
			if tr == nil || !tr.Vis.Pub || tr.Vis.Scope != "" {
				continue
			}
			checkPath := func(p *syntax.Path) {
				if p == nil || len(p.Segments) < 2 {
					return
				}
				dm, name := resolveModPath("", p.Segments)
				mi := mods[dm]
				if mi == nil || mi.pub || reexported[name] || reported[dm+"::"+name] {
					return
				}
				if st := mi.structs[name]; st != nil && st.Vis.Pub && st.Vis.Scope == "" {
					reported[dm+"::"+name] = true
					ck.errorf(st.Pos, "", "struct `%s` is reachable but cannot be named", name)
				} else if en := mi.enums[name]; en != nil && en.Vis.Pub && en.Vis.Scope == "" {
					reported[dm+"::"+name] = true
					ck.errorf(en.Pos, "", "enum `%s` is reachable but cannot be named", name)
				} else if tr2 := mi.traits[name]; tr2 != nil && tr2.Vis.Pub && tr2.Vis.Scope == "" {
					reported[dm+"::"+name] = true
					ck.errorf(tr2.Pos, "", "trait `%s` is reachable but cannot be named", name)
				}
			}
			visitSyntax(im.Trait, func(n any) bool {
				if p, ok := n.(*syntax.Path); ok {
					checkPath(p)
				}
				return true
			})
			for _, w := range im.Generics.Where {
				for _, b := range w.Bounds {
					checkPath(b.Trait)
				}
			}
		}
	}
}

func ncCollectUseLeaves(t *syntax.UseTree, out map[string]bool) {
	if t == nil {
		return
	}
	if len(t.Children) > 0 {
		for _, c := range t.Children {
			ncCollectUseLeaves(c, out)
		}
		return
	}
	if t.Rename != "" {
		out[t.Rename] = true
	} else if len(t.Path) > 0 {
		out[t.Path[len(t.Path)-1]] = true
	}
}

// --- 3B. Dyn Trait `where Self: Sized` method calls ---

var iteratorSizedMethods = map[string]bool{
	"min": true, "max": true, "min_by": true, "max_by": true, "min_by_key": true, "max_by_key": true,
	"collect": true, "count": true, "sum": true, "product": true, "fold": true, "try_fold": true,
	"reduce": true, "map": true, "filter": true, "filter_map": true, "flat_map": true, "flatten": true,
	"cloned": true, "copied": true, "zip": true, "chain": true, "enumerate": true, "take": true,
	"skip": true, "take_while": true, "skip_while": true, "step_by": true, "peekable": true,
	"fuse": true, "inspect": true, "rev": true, "cycle": true, "last": true, "unzip": true,
	"partition": true, "eq": true, "ne": true, "lt": true, "le": true, "gt": true, "ge": true,
	"cmp": true, "partial_cmp": true, "is_sorted": true, "for_each": true, "try_for_each": true,
}

func (ck *checker) checkDynSizedMethodExtra(f *syntax.File, idx *ncCrateIndex) {
	// Precompute user trait methods that have `where Self: Sized`.
	traitSizedMethods := map[string]map[string]bool{}
	for name, tr := range idx.traits {
		for _, it := range tr.Items {
			fn, ok := it.(*syntax.FnItem)
			if !ok {
				continue
			}
			hasSelfSized := false
			for _, w := range fn.Sig.Generics.Where {
				if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" {
					for _, b := range w.Bounds {
						if !b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
							hasSelfSized = true
						}
					}
				}
			}
			if hasSelfSized {
				if traitSizedMethods[name] == nil {
					traitSizedMethods[name] = map[string]bool{}
				}
				traitSizedMethods[name][fn.Name] = true
			}
		}
	}

	type dynVarInfo struct {
		traitName  string
		isMutOrBox bool
	}
	dynTraitInfoOfType := func(t syntax.Type) dynVarInfo {
		if t == nil {
			return dynVarInfo{}
		}
		mutOrBox := false
		for {
			switch x := t.(type) {
			case *syntax.RefType:
				if x.Mut {
					mutOrBox = true
				}
				t = x.Elem
				continue
			case *syntax.ParenType:
				t = x.Elem
				continue
			case *syntax.PathType:
				if x.Path != nil && len(x.Path.Segments) > 0 {
					last := x.Path.Segments[len(x.Path.Segments)-1]
					if (last.Name == "Box" || last.Name == "Rc" || last.Name == "Arc" || last.Name == "Pin") && last.Args != nil && len(last.Args.Args) > 0 && last.Args.Args[0].Type != nil {
						if last.Name == "Box" {
							mutOrBox = true
						}
						t = last.Args.Args[0].Type
						continue
					}
				}
			case *syntax.DynTraitType:
				for _, b := range x.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 {
						return dynVarInfo{traitName: b.Trait.Segments[len(b.Trait.Segments)-1].Name, isMutOrBox: mutOrBox}
					}
				}
			}
			break
		}
		return dynVarInfo{}
	}

	checkFn := func(fn *syntax.FnItem) {
		if fn.Body == nil {
			return
		}
		dynVars := map[string]dynVarInfo{}
		for _, p := range fn.Sig.Params {
			if id, ok := p.Pat.(*syntax.IdentPat); ok {
				if info := dynTraitInfoOfType(p.Type); info.traitName != "" {
					dynVars[id.Name] = info
				}
			}
		}
		visitSyntax(fn.Body, func(n any) bool {
			switch x := n.(type) {
			case *syntax.LetStmt:
				if id, ok := x.Pat.(*syntax.IdentPat); ok && x.Type != nil {
					if info := dynTraitInfoOfType(x.Type); info.traitName != "" {
						dynVars[id.Name] = info
					}
				}
			case *syntax.MethodCallExpr:
				var info dynVarInfo
				recv := x.Recv
				for {
					if pe, ok := recv.(*syntax.ParenExpr); ok {
						recv = pe.X
						continue
					}
					break
				}
				switch r := recv.(type) {
				case *syntax.CastExpr:
					info = dynTraitInfoOfType(r.Type)
				case *syntax.PathExpr:
					if r.Path != nil && len(r.Path.Segments) == 1 {
						info = dynVars[r.Path.Segments[0].Name]
					}
				}
				if info.traitName == "" {
					return true
				}
				if traitSizedMethods[info.traitName][x.Method] {
					ck.errorf(x.Pos, "", "the `%s` method cannot be invoked on a trait object", x.Method)
				} else if info.traitName == "Iterator" && !info.isMutOrBox && !ck.userNamed("Iterator") && iteratorSizedMethods[x.Method] {
					ck.errorf(x.Pos, "", "the `%s` method cannot be invoked on `&dyn Iterator`", x.Method)
				}
			}
			return true
		})
	}

	var walkItems func(items []syntax.Item)
	walkItems = func(items []syntax.Item) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.FnItem:
				checkFn(x)
				if x.Body != nil {
					for _, st := range x.Body.Stmts {
						if is, ok := st.(*syntax.ItemStmt); ok {
							walkItems([]syntax.Item{is.Item})
						}
					}
				}
			case *syntax.ImplItem:
				walkItems(x.Items)
			case *syntax.ModItem:
				if x.Items != nil {
					walkItems(x.Items)
				}
			}
		}
	}
	walkItems(f.Items)
}

// --- 3C. Repr `aligned_fields_in_packed` ---

func ncReprFlags(attrs []syntax.Attr) (hasC, hasPacked, hasAlign bool) {
	for _, a := range attrs {
		if a.Path != "repr" {
			continue
		}
		for _, tok := range a.Tokens {
			if tok.Kind == syntax.Ident {
				switch tok.Text {
				case "C":
					hasC = true
				case "packed":
					hasPacked = true
				case "align":
					hasAlign = true
				}
			}
		}
	}
	return
}

func (ck *checker) checkPackedAlignExtra(f *syntax.File, idx *ncCrateIndex) {
	allADTs := map[string]*syntax.StructItem{}
	for k, v := range idx.structs {
		allADTs[k] = v
	}
	for k, v := range idx.unions {
		allADTs[k] = v
	}

	var hasCAlign func(t syntax.Type, depth int) bool
	hasCAlign = func(t syntax.Type, depth int) bool {
		if t == nil || depth > 12 {
			return false
		}
		switch x := t.(type) {
		case *syntax.PathType:
			if x.Path != nil && len(x.Path.Segments) > 0 {
				name := x.Path.Segments[len(x.Path.Segments)-1].Name
				st := allADTs[name]
				if st == nil {
					return false
				}
				c, _, al := ncReprFlags(st.Attrs)
				if c && al {
					return true
				}
				for _, fld := range st.Fields {
					if hasCAlign(fld.Type, depth+1) {
						return true
					}
				}
			}
		case *syntax.ArrayType:
			return hasCAlign(x.Elem, depth+1)
		case *syntax.TupleType:
			for _, e := range x.Elems {
				if hasCAlign(e, depth+1) {
					return true
				}
			}
		}
		return false
	}

	var walkItems func(items []syntax.Item)
	walkItems = func(items []syntax.Item) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.StructItem:
				c, pk, _ := ncReprFlags(x.Attrs)
				if c && pk && ck.lintLevelDeny("aligned_fields_in_packed", true, x.Attrs) {
					for _, fld := range x.Fields {
						if hasCAlign(fld.Type, 0) {
							ck.errorf(x.Pos, "", "packed type cannot transitively contain a `#[repr(align)]` type")
							break
						}
					}
				}
			case *syntax.ModItem:
				if x.Items != nil {
					walkItems(x.Items)
				}
			}
		}
	}
	walkItems(f.Items)
}

// --- 3D. Import checks ---

// stdPreludeMacros are std-prelude (non-builtin) macros disabled by `#[no_implicit_prelude]`.
var stdPreludeMacros = map[string]bool{
	"print": true, "println": true, "eprint": true, "eprintln": true,
	"vec": true, "format": true, "dbg": true,
	"assert_eq": true, "assert_ne": true, "debug_assert_eq": true, "debug_assert_ne": true,
	"todo": true, "unimplemented": true, "write": true, "writeln": true, "matches": true,
}

func (ck *checker) checkImportsExtra(f *syntax.File, idx *ncCrateIndex) {
	// 1. `use crate::{self};`, `use self::{self};`, `use super::{self};`, `use $crate;`
	var checkUseTree func(t *syntax.UseTree, prefix []string, tyParams, localVars map[string]bool)
	checkUseTree = func(t *syntax.UseTree, prefix []string, tyParams, localVars map[string]bool) {
		if t == nil {
			return
		}
		full := append(append([]string{}, prefix...), t.Path...)
		if len(t.Children) > 0 {
			for _, c := range t.Children {
				checkUseTree(c, full, tyParams, localVars)
			}
			return
		}
		// Check `use crate::{self}`, `use self::{self}`, `use super::{self}`, `use $crate`.
		if t.Rename == "" && !t.Glob && len(full) > 0 {
			last := full[len(full)-1]
			if last == "$crate" {
				ck.errorf(t.Pos, "", "imports need to be explicitly named")
			} else if last == "self" {
				// `use crate::{self}`, `use self::{self}`, `use super::{self}`, `use self;`
				allKeywords := true
				for _, seg := range full {
					if seg != "" && seg != "crate" && seg != "self" && seg != "super" {
						allKeywords = false
						break
					}
				}
				if allKeywords {
					ck.errorf(t.Pos, "", "imports need to be explicitly named")
				}
			}
		}
		// Check `use T::...` / `use T` referring to a type parameter in scope.
		if len(full) > 0 && full[0] != "" && tyParams[full[0]] {
			ck.errorf(t.Pos, "", "imports cannot refer to type parameters")
		}
		// Check single-segment `use x` / `use x as _` referring to a local variable in scope.
		if len(full) == 1 && !t.Glob && localVars[full[0]] {
			ck.errorf(t.Pos, "", "imports cannot refer to local variables")
		}
	}

	// Track `use ... as derive;` shadowing `#[derive(...)]`.
	deriveShadowed := false

	var checkBlock func(b *syntax.BlockExpr, tyParams, outerLocals map[string]bool, noPrelude bool, modMacros map[string]bool)
	checkBlock = func(b *syntax.BlockExpr, tyParams, outerLocals map[string]bool, noPrelude bool, modMacros map[string]bool) {
		if b == nil {
			return
		}
		locals := copyBoolMap(outerLocals)
		blockMacros := copyBoolMap(modMacros)
		for _, st := range b.Stmts {
			switch s := st.(type) {
			case *syntax.LetStmt:
				ncCollectPatIdents(s.Pat, locals)
			case *syntax.ItemStmt:
				if u, ok := s.Item.(*syntax.UseItem); ok {
					ncCollectUseLeaves(u.Tree, blockMacros)
					checkUseTree(u.Tree, nil, tyParams, locals)
				} else if mr, ok := s.Item.(*syntax.MacroRulesItem); ok {
					blockMacros[mr.Name] = true
				} else if fn, ok := s.Item.(*syntax.FnItem); ok {
					ftp := copyBoolMap(tyParams)
					for _, gp := range fn.Sig.Generics.Params {
						if gp.Kind == syntax.TypeParam {
							ftp[gp.Name] = true
						}
					}
					floc := map[string]bool{}
					for _, p := range fn.Sig.Params {
						ncCollectPatIdents(p.Pat, floc)
					}
					checkBlock(fn.Body, ftp, floc, noPrelude, blockMacros)
				}
			case *syntax.ExprStmt:
				visitSyntax(s.Expr, func(n any) bool {
					switch y := n.(type) {
					case *syntax.MatchExpr:
						for _, arm := range y.Arms {
							armLoc := copyBoolMap(locals)
							ncCollectPatIdents(arm.Pat, armLoc)
							if blk, ok := arm.Body.(*syntax.BlockExpr); ok {
								checkBlock(blk, tyParams, armLoc, noPrelude, blockMacros)
							}
						}
						return false
					case *syntax.MacroCall:
						if noPrelude && y.Path != nil && !y.Path.Global && len(y.Path.Segments) == 1 {
							nm := y.Path.Segments[0].Name
							if stdPreludeMacros[nm] && !blockMacros[nm] && idx.macros[nm] == nil {
								ck.errorf(y.Pos, "", "cannot find macro `%s` in this scope", nm)
							}
						}
					}
					return true
				})
			case *syntax.MacroStmt:
				if noPrelude && s.Mac != nil && s.Mac.Path != nil && !s.Mac.Path.Global && len(s.Mac.Path.Segments) == 1 {
					nm := s.Mac.Path.Segments[0].Name
					if stdPreludeMacros[nm] && !blockMacros[nm] && idx.macros[nm] == nil {
						ck.errorf(s.Mac.Pos, "", "cannot find macro `%s` in this scope", nm)
					}
				}
			}
		}
	}

	var walkItems func(items []syntax.Item, tyParams map[string]bool, noPrelude bool)
	walkItems = func(items []syntax.Item, tyParams map[string]bool, noPrelude bool) {
		modMacros := map[string]bool{}
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.UseItem:
				if x.Tree != nil {
					if x.Tree.Rename == "derive" {
						deriveShadowed = true
					}
					ncCollectUseLeaves(x.Tree, modMacros)
					checkUseTree(x.Tree, nil, tyParams, nil)
				}
			case *syntax.MacroRulesItem:
				modMacros[x.Name] = true
			}
		}
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.StructItem:
				if deriveShadowed {
					for _, a := range x.Attrs {
						if a.Path == "derive" {
							ck.errorf(a.Pos, "", "cannot determine resolution for the attribute macro `derive`")
						}
					}
				}
			case *syntax.ModItem:
				if x.Items != nil {
					np := noPrelude
					for _, a := range x.Attrs {
						if a.Path == "no_implicit_prelude" {
							np = true
						}
					}
					walkItems(x.Items, nil, np)
				}
			case *syntax.FnItem:
				ftp := copyBoolMap(tyParams)
				for _, gp := range x.Sig.Generics.Params {
					if gp.Kind == syntax.TypeParam {
						ftp[gp.Name] = true
					}
				}
				floc := map[string]bool{}
				for _, p := range x.Sig.Params {
					ncCollectPatIdents(p.Pat, floc)
				}
				checkBlock(x.Body, ftp, floc, noPrelude, modMacros)
			case *syntax.ImplItem:
				itp := copyBoolMap(tyParams)
				for _, gp := range x.Generics.Params {
					if gp.Kind == syntax.TypeParam {
						itp[gp.Name] = true
					}
				}
				walkItems(x.Items, itp, noPrelude)
			}
		}
	}
	crateNoPrelude := false
	for _, a := range f.Attrs {
		if a.Path == "no_implicit_prelude" {
			crateNoPrelude = true
		}
	}
	walkItems(f.Items, nil, crateNoPrelude)
}

func ncCollectPatIdents(p syntax.Pat, out map[string]bool) {
	if p == nil {
		return
	}
	switch x := p.(type) {
	case *syntax.IdentPat:
		if x.Name != "" && x.Name != "_" {
			out[x.Name] = true
		}
		ncCollectPatIdents(x.Sub, out)
	case *syntax.TuplePat:
		for _, e := range x.Elems {
			ncCollectPatIdents(e, out)
		}
	case *syntax.TupleStructPat:
		for _, e := range x.Elems {
			ncCollectPatIdents(e, out)
		}
	case *syntax.StructPat:
		for _, f := range x.Fields {
			ncCollectPatIdents(f.Pat, out)
		}
	case *syntax.RefPat:
		ncCollectPatIdents(x.Elem, out)
	case *syntax.ParenPat:
		ncCollectPatIdents(x.Elem, out)
	}
}

// --- 3E. Attributes, Codegen, and Macro checks ---

var invalidGenericParamAttrs = map[string]bool{
	"inline": true, "cold": true, "repr": true, "no_mangle": true, "export_name": true,
	"must_use": true, "track_caller": true, "naked": true, "test": true,
}

func (ck *checker) checkAttrsAndMacrosExtra(f *syntax.File, idx *ncCrateIndex) {
	// 1. `#![recursion_limit = "0"]` when any user macro is invoked.
	zeroRecLimit := false
	for _, a := range f.Attrs {
		if a.Inner && a.Path == "recursion_limit" && ncAttrIsZeroString(a) {
			zeroRecLimit = true
		}
	}
	if zeroRecLimit && len(idx.macros) > 0 {
		// Check if any user macro is invoked in the source (macros may already be expanded in AST).
		if ck.in.g.src != "" {
			for mname := range idx.macros {
				if strings.Contains(ck.in.g.src, mname+"!(") || strings.Contains(ck.in.g.src, mname+"!{") || strings.Contains(ck.in.g.src, mname+"![") {
					ck.errorf(f.Attrs[0].Pos, "", "recursion limit reached while expanding `%s!`", mname)
					break
				}
			}
		}
	}

	// 2. Macro-expanded `#[macro_export]` accessed by absolute path `crate::name`.
	macroExpandedExports := map[string]bool{}
	for _, mr := range idx.macros {
		for _, rule := range mr.Rules {
			for i := 0; i+4 < len(rule.Body); i++ {
				if rule.Body[i].Text == "macro_export" {
					for j := i + 1; j+2 < len(rule.Body) && j < i+10; j++ {
						if rule.Body[j].Text == "macro_rules" && rule.Body[j+1].Text == "!" && rule.Body[j+2].Kind == syntax.Ident {
							macroExpandedExports[rule.Body[j+2].Text] = true
						}
					}
				}
			}
		}
	}
	if len(macroExpandedExports) > 0 && ck.lintLevelDeny("macro_expanded_macro_exports_accessed_by_absolute_paths", true) {
		visitSyntax(f, func(n any) bool {
			switch x := n.(type) {
			case *syntax.UseTree:
				if len(x.Path) >= 2 && x.Path[0] == "crate" && macroExpandedExports[x.Path[len(x.Path)-1]] {
					ck.errorf(x.Pos, "", "macro-expanded `macro_export` macros from the current crate cannot be referred to by absolute paths")
				}
			case *syntax.MacroCall:
				if x.Path != nil && len(x.Path.Segments) >= 2 && x.Path.Segments[0].Name == "crate" && macroExpandedExports[x.Path.Segments[len(x.Path.Segments)-1].Name] {
					ck.errorf(x.Pos, "", "macro-expanded `macro_export` macros from the current crate cannot be referred to by absolute paths")
				}
			}
			return true
		})
	}

	// Helper: check key-value `#[doc = compile_error!("...")]` or `#[crate_type = foo!()]`
	checkAttrList := func(attrs []syntax.Attr) {
		for _, a := range attrs {
			// `#[doc = compile_error!("...")]`
			if len(a.Tokens) >= 4 && a.Tokens[0].Text == "=" && a.Tokens[1].Kind == syntax.Ident && a.Tokens[2].Text == "!" {
				mname := a.Tokens[1].Text
				if mname == "compile_error" {
					msg := "compile_error!"
					for _, t := range a.Tokens[3:] {
						if t.Kind == syntax.Str {
							msg = t.Text
							break
						}
					}
					ck.errorf(a.Pos, "", "%s", msg)
				} else if ck.closedCrate() && idx.macros[mname] == nil && ck.in.g.main.Root.Macros[mname] == nil && !ck.hasMacroInScope(mname) && !stdPreludeMacros[mname] && !ncBuiltinMacros[mname] {
					ck.errorf(a.Tokens[1].Pos, "", "cannot find macro `%s` in this scope", mname)
				}
			}
			// `#[derive(foo(bar))]` - traits in `#[derive(...)]` don't accept arguments.
			if a.Path == "derive" && len(a.Tokens) >= 2 {
				for i := 0; i+1 < len(a.Tokens); i++ {
					if a.Tokens[i].Kind == syntax.Ident && a.Tokens[i+1].Text == "(" {
						ck.errorf(a.Tokens[i].Pos, "", "traits in `#[derive(...)]` don't accept arguments")
						break
					}
				}
			}
		}
	}

	checkGenericsAttrs := func(g *syntax.Generics) {
		for _, gp := range g.Params {
			for _, a := range gp.Attrs {
				if invalidGenericParamAttrs[a.Path] {
					ck.errorf(a.Pos, "", "the `%s` attribute cannot be used on generic parameters", a.Path)
				}
			}
		}
	}

	checkAttrList(f.Attrs)

	var walkItems func(items []syntax.Item)
	walkItems = func(items []syntax.Item) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.FnItem:
				checkAttrList(x.Attrs)
				checkGenericsAttrs(&x.Sig.Generics)
				// `#[no_mangle]` / `#[export_name]` on `#[panic_handler]` / `#[lang = ...]`.
				hasNoMangle, hasLang := false, false
				var noManglePos syntax.Pos
				for _, a := range x.Attrs {
					if a.Path == "no_mangle" || a.Path == "export_name" {
						hasNoMangle = true
						noManglePos = a.Pos
					}
					if a.Path == "panic_handler" || a.Path == "lang" {
						hasLang = true
					}
				}
				if hasNoMangle && hasLang {
					ck.errorf(noManglePos, "", "`#[no_mangle]` cannot be used on internal language items")
				}
				// `#[test]` / `#[derive]` on fn parameter.
				for _, p := range x.Sig.Params {
					for _, a := range p.Attrs {
						if a.Path == "test" || a.Path == "derive" || a.Path == "bench" {
							ck.errorf(a.Pos, "", "expected non-macro attribute, found attribute macro `%s`", a.Path)
						}
					}
				}
				if x.Body != nil {
					for _, st := range x.Body.Stmts {
						if is, ok := st.(*syntax.ItemStmt); ok {
							walkItems([]syntax.Item{is.Item})
						}
					}
				}
			case *syntax.StructItem:
				checkAttrList(x.Attrs)
				checkGenericsAttrs(&x.Generics)
				// `#[derive(...)]` on struct field is invalid (expected non-macro attribute).
				for _, fld := range x.Fields {
					for _, a := range fld.Attrs {
						if a.Path == "derive" || a.Path == "test" {
							ck.errorf(a.Pos, "", "expected non-macro attribute, found attribute macro `%s`", a.Path)
						}
					}
				}
			case *syntax.EnumItem:
				checkAttrList(x.Attrs)
				checkGenericsAttrs(&x.Generics)
				// `#[default]` on enum variant without `#[derive(Default)]`.
				hasDeriveDefault := false
				for _, a := range x.Attrs {
					if a.Path == "derive" {
						for _, tok := range a.Tokens {
							if tok.Kind == syntax.Ident && tok.Text == "Default" {
								hasDeriveDefault = true
							}
						}
					}
				}
				if !hasDeriveDefault && ck.closedCrate() {
					for _, v := range x.Variants {
						for _, a := range v.Attrs {
							if a.Path == "default" {
								ck.errorf(a.Pos, "", "cannot find attribute `default` in this scope")
							}
						}
					}
				}
			case *syntax.TraitItem:
				checkAttrList(x.Attrs)
				checkGenericsAttrs(&x.Generics)
				walkItems(x.Items)
			case *syntax.ImplItem:
				checkAttrList(x.Attrs)
				checkGenericsAttrs(&x.Generics)
				walkItems(x.Items)
			case *syntax.ExternBlockItem:
				checkAttrList(x.Attrs)
				walkItems(x.Items)
			case *syntax.ModItem:
				checkAttrList(x.Attrs)
				if x.Items != nil {
					walkItems(x.Items)
				}
			}
		}
	}
	walkItems(f.Items)
}

func ncAttrIsZeroString(a syntax.Attr) bool {
	for _, t := range a.Tokens {
		if t.Kind == syntax.Str && (t.Text == `"0"` || t.Text == "0") {
			return true
		}
	}
	return false
}

// --- 3F. Misc Hard Errors ---

func (ck *checker) checkMiscHardErrorsExtra(f *syntax.File, idx *ncCrateIndex) {
	isLibOrNoMain := false
	for _, a := range f.Attrs {
		if a.Inner && a.Path == "no_main" {
			isLibOrNoMain = true
		}
		if a.Inner && a.Path == "crate_type" {
			for _, t := range a.Tokens {
				if t.Kind == syntax.Str && (strings.Contains(t.Text, "lib") || strings.Contains(t.Text, "dylib") || strings.Contains(t.Text, "cdylib") || strings.Contains(t.Text, "proc-macro")) {
					isLibOrNoMain = true
				}
			}
		}
	}

	// 1. Unicode bidi control codepoint in doc comments (`///` or `//!`), deny-by-default `text_direction_codepoint_in_literal`.
	if ck.in.g.src != "" && ck.lintLevelDeny("text_direction_codepoint_in_literal", true) {
		lines := strings.Split(ck.in.g.src, "\n")
		for i, line := range lines {
			trim := strings.TrimSpace(line)
			if strings.HasPrefix(trim, "///") || strings.HasPrefix(trim, "//!") {
				for _, r := range trim {
					if (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
						ck.errorf(syntax.Pos{Line: int32(i + 1), Col: 1}, "", "unicode codepoint changing visible direction of text present in doc comment")
						break
					}
				}
			}
		}
	}

	// 2. Walk items for extern main, extern static size overflow, associated const _,
	//    missing type for const item, >65535 fn params, Self ctor on enum/braced struct,
	//    <E>::V in type position, ?for<'a> bound placement, &10..=15 range pat,
	//    and enum discriminant / range pattern / range expr overflowing_literals.
	var walkItems func(items []syntax.Item, inTraitOrImpl bool, implSelf *syntax.ImplItem)
	walkItems = func(items []syntax.Item, inTraitOrImpl bool, implSelf *syntax.ImplItem) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.ExternBlockItem:
				for _, ei := range x.Items {
					switch ex := ei.(type) {
					case *syntax.FnItem:
						if ex.Name == "main" && !isLibOrNoMain && (ck.in.g.crateType == "" || ck.in.g.crateType == "bin") {
							ck.errorf(ex.Pos, "", "the `main` function cannot be declared in an `extern` block")
						}
					case *syntax.StaticItem:
						if ncTypeExceedsMaxObjSize(ex.Type, idx, 0) {
							ck.errorf(ex.Pos, "", "extern static is too large for the target architecture")
						}
					}
				}
			case *syntax.ConstItem:
				if inTraitOrImpl && x.Name == "_" && !ck.anyFeature() {
					ck.errorf(x.Pos, "", "`const` items in this context need a name")
				}
				if x.Type == nil {
					ck.errorf(x.Pos, "", "missing type for `const` item")
				}
			case *syntax.EnumItem:
				ck.checkEnumDiscrimOverflow(x)
			case *syntax.FnItem:
				if len(x.Sig.Params) > 65535 {
					ck.errorf(x.Pos, "", "function can not have more than 65535 arguments")
				}
				ck.checkForBinderPlacement(&x.Sig.Generics)
				ck.checkTypeVariantPaths(x.Sig.Ret, idx)
				for _, p := range x.Sig.Params {
					ck.checkTypeVariantPaths(p.Type, idx)
				}
				if x.Body != nil {
					// Check `Self` / `Self()` constructor inside impl for enum or braced struct.
					if implSelf != nil && implSelf.Trait == nil {
						ck.checkInvalidSelfConstructor(x.Body, implSelf, idx)
					}
					// Check `&10..=15` ambiguous ref+range pattern and range endpoint overflows.
					ck.withLintAttrs(x.Attrs, func() {
						ck.checkFnPatternsAndRangesExtra(x.Body)
					})
					for _, st := range x.Body.Stmts {
						if is, ok := st.(*syntax.ItemStmt); ok {
							walkItems([]syntax.Item{is.Item}, false, nil)
						}
					}
				}
			case *syntax.TraitItem:
				ck.checkForBinderPlacement(&x.Generics)
				walkItems(x.Items, true, nil)
			case *syntax.ImplItem:
				ck.checkForBinderPlacement(&x.Generics)
				walkItems(x.Items, true, x)
			case *syntax.StructItem:
				ck.checkForBinderPlacement(&x.Generics)
			case *syntax.ModItem:
				if x.Items != nil {
					ck.withLintAttrs(x.Attrs, func() {
						walkItems(x.Items, false, nil)
					})
				}
			}
		}
	}
	walkItems(f.Items, false, nil)
}

func (ck *checker) checkForBinderPlacement(g *syntax.Generics) {
	for _, p := range g.Params {
		for _, b := range p.Bounds {
			if b.Maybe && len(b.ForLifetimes) > 0 {
				ck.errorf(p.Pos, "", "`for<...>` binder should be placed before trait bound modifiers")
			}
		}
	}
	for _, w := range g.Where {
		for _, b := range w.Bounds {
			if b.Maybe && len(b.ForLifetimes) > 0 {
				ck.errorf(w.LtPos, "", "`for<...>` binder should be placed before trait bound modifiers")
			}
		}
	}
}

func (ck *checker) checkTypeVariantPaths(t syntax.Type, idx *ncCrateIndex) {
	if t == nil {
		return
	}
	visitSyntax(t, func(n any) bool {
		pt, ok := n.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf == nil || pt.Path.QTrait != nil || len(pt.Path.Segments) != 1 {
			return true
		}
		if qpt, ok := pt.Path.QSelf.(*syntax.PathType); ok && qpt.Path != nil && len(qpt.Path.Segments) == 1 {
			if en := idx.enums[qpt.Path.Segments[0].Name]; en != nil {
				vname := pt.Path.Segments[0].Name
				for _, v := range en.Variants {
					if v.Name == vname {
						ck.errorf(pt.Path.Pos, "", "expected type, found variant `%s`", vname)
						return true
					}
				}
			}
		}
		return true
	})
}

func (ck *checker) checkInvalidSelfConstructor(body *syntax.BlockExpr, im *syntax.ImplItem, idx *ncCrateIndex) {
	pt, ok := im.SelfTy.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return
	}
	sname := pt.Path.Segments[len(pt.Path.Segments)-1].Name
	isBad := false
	if idx.enums[sname] != nil {
		isBad = true
	} else if st := idx.structs[sname]; st != nil && st.Kind == syntax.NamedFields {
		isBad = true
	}
	if !isBad {
		return
	}
	visitSyntax(body, func(n any) bool {
		if _, ok := n.(*syntax.ItemStmt); ok {
			return false
		}
		// Only value expressions `Self` (not `Self::...`, not `Self { ... }`, not type position).
		if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "Self" {
			ck.errorf(pe.Pos, "", "the `Self` constructor can only be used with tuple or unit structs")
		}
		return true
	})
}

func (ck *checker) checkEnumDiscrimOverflow(en *syntax.EnumItem) {
	if !ck.lintLevelDeny("overflowing_literals", true, en.Attrs) {
		return
	}
	reprInt := ""
	for _, a := range en.Attrs {
		if a.Path != "repr" {
			continue
		}
		for _, tok := range a.Tokens {
			if tok.Kind == syntax.Ident {
				switch tok.Text {
				case "i8", "i16", "i32", "i64", "u8", "u16", "u32":
					reprInt = tok.Text
				}
			}
		}
	}
	if reprInt == "" {
		return
	}
	for _, v := range en.Variants {
		if v.Discriminant == nil {
			continue
		}
		neg := false
		ex := v.Discriminant
		if ue, ok := ex.(*syntax.UnaryExpr); ok && ue.Op == "-" {
			neg = true
			ex = ue.X
		}
		lit, ok := ex.(*syntax.LitExpr)
		if !ok || lit.Kind != syntax.LitInt || !lit.UOK {
			continue
		}
		if ncIntOutOfRange(lit.U, neg, reprInt) {
			ck.errorf(v.Discriminant.ExprPos(), "", "literal out of range for `%s`", reprInt)
		}
	}
}

func ncIntOutOfRange(u uint64, neg bool, ty string) bool {
	switch ty {
	case "u8":
		return neg || u > 255
	case "u16":
		return neg || u > 65535
	case "u32":
		return neg || u > 4294967295
	case "i8":
		if neg {
			return u > 128
		}
		return u > 127
	case "i16":
		if neg {
			return u > 32768
		}
		return u > 32767
	case "i32":
		if neg {
			return u > 2147483648
		}
		return u > 2147483647
	case "i64":
		if neg {
			return u > 9223372036854775808
		}
		return u > 9223372036854775807
	}
	return false
}

func (ck *checker) checkFnPatternsAndRangesExtra(body *syntax.BlockExpr) {
	overflowDenied := ck.lintLevelDeny("overflowing_literals", true)
	visitSyntax(body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.RefPat:
			// `&10..=15` without parens around the range pattern.
			if rp, ok := x.Elem.(*syntax.RangePat); ok && rp.Inclusive {
				ck.errorf(x.Pos, "", "the range pattern here has ambiguous interpretation")
			}
		case *syntax.MatchExpr:
			if !overflowDenied {
				return true
			}
			// Check match on suffixed integer literal like `match 0u8 { 251..257 => {} }`.
			scrutTy := ""
			if lit, ok := x.X.(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && lit.Suffix != "" {
				scrutTy = lit.Suffix
			}
			if scrutTy != "" {
				for _, arm := range x.Arms {
					visitSyntax(arm.Pat, func(pn any) bool {
						if rp, ok := pn.(*syntax.RangePat); ok {
							for _, end := range []syntax.Expr{rp.Lo, rp.Hi} {
								if end == nil {
									continue
								}
								neg := false
								cur := end
								if ue, ok := cur.(*syntax.UnaryExpr); ok && ue.Op == "-" {
									neg = true
									cur = ue.X
								}
								if elit, ok := cur.(*syntax.LitExpr); ok && elit.Kind == syntax.LitInt && elit.UOK && elit.Suffix == "" {
									if !(neg && strings.HasPrefix(scrutTy, "u")) && ncIntOutOfRange(elit.U, neg, scrutTy) {
										ck.errorf(elit.Pos, "", "literal out of range for `%s`", scrutTy)
									}
								}
							}
						}
						return true
					})
				}
			}
		case *syntax.RangeExpr:
			// `0..256 as u8` or `0..(256 as u8)`: range endpoint cast from out-of-range unsuffixed int literal!
			if !overflowDenied {
				return true
			}
			for _, end := range []syntax.Expr{x.Lo, x.Hi} {
				cur := end
				for {
					if pe, ok := cur.(*syntax.ParenExpr); ok {
						cur = pe.X
						continue
					}
					break
				}
				ce, ok := cur.(*syntax.CastExpr)
				if !ok {
					continue
				}
				pt, ok := ce.Type.(*syntax.PathType)
				if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 {
					continue
				}
				ty := pt.Path.Segments[0].Name
				lit, ok := ce.X.(*syntax.LitExpr)
				if !ok || lit.Kind != syntax.LitInt || lit.Suffix != "" || !lit.UOK {
					continue
				}
				if ncIntOutOfRange(lit.U, false, ty) {
					ck.errorf(ce.Pos, "", "range endpoint is out of range for `%s`", ty)
				}
			}
		}
		return true
	})
}

func ncTypeExceedsMaxObjSize(t syntax.Type, idx *ncCrateIndex, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	switch x := t.(type) {
	case *syntax.ArrayType:
		if pe, ok := x.Len.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 2 {
			if pe.Path.Segments[0].Name == "usize" && pe.Path.Segments[1].Name == "MAX" {
				return true
			}
		}
	case *syntax.PathType:
		if x.Path != nil && len(x.Path.Segments) == 1 {
			if st := idx.structs[x.Path.Segments[0].Name]; st != nil {
				for _, fld := range st.Fields {
					if ncTypeExceedsMaxObjSize(fld.Type, idx, depth+1) {
						return true
					}
				}
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Wave 4: High-Precision Lints (Allow-by-default, Warn-by-default, Deny-by-default)
//         + `#[track_caller]` on `main`.
// ---------------------------------------------------------------------------

func (ck *checker) checkWave4LintsExtra(f *syntax.File, idx *ncCrateIndex) {
	ck.checkAllowByDefaultLintsExtra(f, idx)
	ck.checkWarnByDefaultLintsExtra(f, idx)
	ck.checkDenyByDefaultLintsExtra(f, idx)
}

// --- 4A. Allow-by-default lints (MUST use lintAllowByDefaultDenied) ---

func (ck *checker) checkAllowByDefaultLintsExtra(f *syntax.File, idx *ncCrateIndex) {
	// Precompute structs/enums that have lifetime parameters (for elided_lifetimes_in_paths).
	ltTypes := map[string]bool{}
	for name, st := range idx.structs {
		if len(ncGenericParamNames(&st.Generics, syntax.LifetimeParam)) > 0 {
			ltTypes[name] = true
		}
	}
	for name, en := range idx.enums {
		if len(ncGenericParamNames(&en.Generics, syntax.LifetimeParam)) > 0 {
			ltTypes[name] = true
		}
	}

	// Precompute async fns that construct a type with a Drop-bearing field (like Box<...>).
	asyncFnHasDrop := map[string]bool{}
	for _, it := range f.Items {
		if fn, ok := it.(*syntax.FnItem); ok && fn.Sig.Async && fn.Body != nil {
			if ncAsyncBodyHoldsDrop(fn.Body, idx) {
				asyncFnHasDrop[fn.Name] = true
			}
		}
	}

	// Check if any user trait defines `fn poll(...)` (for rust_2024_prelude_collisions).
	hasUserPollTrait := false
	for _, tr := range idx.traits {
		for _, ti := range tr.Items {
			if fn, ok := ti.(*syntax.FnItem); ok && fn.Name == "poll" {
				hasUserPollTrait = true
			}
		}
	}

	var walkItems func(items []syntax.Item, inImplSelf string)
	walkItems = func(items []syntax.Item, inImplSelf string) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.EnumItem:
				// `variant_size_differences` (allow-by-default).
				if ck.lintAllowByDefaultDenied("variant_size_differences", x.Attrs) && len(x.Variants) >= 2 {
					var max1, max2 uint64
					var maxPos syntax.Pos
					for _, v := range x.Variants {
						sz := ncEstimateVariantSize(v)
						if sz > max1 {
							max2 = max1
							max1 = sz
							maxPos = v.Pos
						} else if sz > max2 {
							max2 = sz
						}
					}
					if max1 > 0 && max1 > 3*max2 && (max2 > 0 || max1 >= 24) {
						ck.errorf(maxPos, "", "enum variant is more than three times larger (%d bytes) than the next largest", max1)
					}
				}
			case *syntax.StructItem:
				// `explicit_outlives_requirements` (allow-by-default).
				if ck.lintAllowByDefaultDenied("explicit_outlives_requirements", x.Attrs) {
					ck.checkExplicitOutlivesStruct(x)
				}
			case *syntax.ModItem:
				if x.Items != nil {
					ck.withLintAttrs(x.Attrs, func() {
						walkItems(x.Items, "")
					})
				}
			case *syntax.ImplItem:
				ck.withLintAttrs(x.Attrs, func() {
					// `redundant_lifetimes` on `impl<'a: 'static> ...`.
					if ck.lintAllowByDefaultDenied("redundant_lifetimes", x.Attrs) {
						ck.checkRedundantLifetimesGenerics(&x.Generics, nil, x.Attrs)
					}
					walkItems(x.Items, "")
				})
			case *syntax.FnItem:
				ck.withLintAttrs(x.Attrs, func() {
					// `redundant_lifetimes` (allow-by-default).
					if ck.lintAllowByDefaultDenied("redundant_lifetimes", x.Attrs) {
						ck.checkRedundantLifetimesGenerics(&x.Sig.Generics, x.Sig.Params, x.Attrs)
					}
					// `elided_lifetimes_in_paths` (allow-by-default).
					if ck.lintAllowByDefaultDenied("elided_lifetimes_in_paths", x.Attrs) {
						checkElidedPath := func(t syntax.Type) {
							if t == nil {
								return
							}
							visitSyntax(t, func(n any) bool {
								pt, ok := n.(*syntax.PathType)
								if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
									return true
								}
								last := pt.Path.Segments[len(pt.Path.Segments)-1]
								if ltTypes[last.Name] && (last.Args == nil || !ncArgsHaveLifetime(last.Args)) {
									ck.errorf(pt.Path.Pos, "", "hidden lifetime parameters in types are deprecated")
								}
								return true
							})
						}
						for _, p := range x.Sig.Params {
							checkElidedPath(p.Type)
						}
						checkElidedPath(x.Sig.Ret)
					}
					if x.Body != nil {
						ck.checkFnBodyAllowByDefaultLints(x, idx, asyncFnHasDrop, hasUserPollTrait)
						for _, st := range x.Body.Stmts {
							if is, ok := st.(*syntax.ItemStmt); ok {
								walkItems([]syntax.Item{is.Item}, "")
							}
						}
					}
				})
			}
		}
	}
	walkItems(f.Items, "")
}

func ncEstimateVariantSize(v syntax.Variant) uint64 {
	var total uint64
	for _, f := range v.Fields {
		total += ncEstimateTypeSize(f.Type)
	}
	return total
}

func ncEstimateTypeSize(t syntax.Type) uint64 {
	if t == nil {
		return 0
	}
	switch x := t.(type) {
	case *syntax.PathType:
		if x.Path != nil && len(x.Path.Segments) == 1 {
			switch x.Path.Segments[0].Name {
			case "bool", "u8", "i8":
				return 1
			case "u16", "i16":
				return 2
			case "u32", "i32", "f32", "char":
				return 4
			case "u64", "i64", "f64", "usize", "isize":
				return 8
			case "u128", "i128":
				return 16
			}
		}
	case *syntax.ArrayType:
		if lit, ok := x.Len.(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && lit.UOK {
			return lit.U * ncEstimateTypeSize(x.Elem)
		}
	case *syntax.TupleType:
		var s uint64
		for _, e := range x.Elems {
			s += ncEstimateTypeSize(e)
		}
		return s
	}
	return 8
}

func ncArgsHaveLifetime(args *syntax.GenericArgs) bool {
	if args == nil {
		return false
	}
	for _, a := range args.Args {
		if a.Lifetime != "" {
			return true
		}
	}
	return false
}

func (ck *checker) checkExplicitOutlivesStruct(st *syntax.StructItem) {
	// Skip type parameters with `?Sized` (RFC 599: `T: 'a` sets object lifetime default).
	maybeUnsized := map[string]bool{}
	for _, gp := range st.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			for _, b := range gp.Bounds {
				if b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
					maybeUnsized[gp.Name] = true
				}
			}
		}
	}
	for _, w := range st.Generics.Where {
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
			for _, b := range w.Bounds {
				if b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
					maybeUnsized[pt.Path.Segments[0].Name] = true
				}
			}
		}
	}
	// Collect pairs `(T, 'a)` implied by `&'a T` (or `&'a mut T`) in struct fields.
	implied := map[string]bool{}
	for _, fld := range st.Fields {
		visitSyntax(fld.Type, func(n any) bool {
			if rt, ok := n.(*syntax.RefType); ok && rt.Lifetime != "" && rt.Lifetime != "'static" && rt.Lifetime != "'_" {
				if pt, ok := rt.Elem.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
					if !maybeUnsized[pt.Path.Segments[0].Name] {
						implied[pt.Path.Segments[0].Name+":"+rt.Lifetime] = true
					}
				}
			}
			return true
		})
	}
	if len(implied) == 0 {
		return
	}
	for _, gp := range st.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			for _, b := range gp.Bounds {
				if b.Lifetime != "" && b.Lifetime != "use" && implied[gp.Name+":"+b.Lifetime] {
					pos := b.LtPos
					if gp.Pos.Line > 0 && gp.Pos.Line == b.LtPos.Line {
						pos = gp.Pos
						pos.Col += int32(len(gp.Name))
					}
					ck.errorf(pos, "", "outlives requirements can be inferred")
					return
				}
			}
		}
	}
	for _, w := range st.Generics.Where {
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
			for _, b := range w.Bounds {
				if b.Lifetime != "" && b.Lifetime != "use" && implied[pt.Path.Segments[0].Name+":"+b.Lifetime] {
					ck.errorf(b.LtPos, "", "outlives requirements can be inferred")
					return
				}
			}
		}
	}
}

func (ck *checker) checkRedundantLifetimesGenerics(g *syntax.Generics, params []syntax.Param, attrs []syntax.Attr) {
	outlives := map[string]map[string]bool{}
	addEdge := func(a, b string) {
		if a == "" || b == "" || a == b {
			return
		}
		if outlives[a] == nil {
			outlives[a] = map[string]bool{}
		}
		outlives[a][b] = true
	}
	ltPos := map[string]syntax.Pos{}
	for _, gp := range g.Params {
		if gp.Kind == syntax.LifetimeParam {
			ltPos[gp.Name] = gp.Pos
			for _, b := range gp.Bounds {
				if b.Lifetime != "" && b.Lifetime != "use" {
					addEdge(gp.Name, b.Lifetime)
				}
			}
		}
	}
	for _, w := range g.Where {
		if w.Lifetime != "" {
			for _, b := range w.Bounds {
				if b.Lifetime != "" && b.Lifetime != "use" {
					addEdge(w.Lifetime, b.Lifetime)
				}
			}
		}
	}
	// Implied bounds from nested references `&'a &'b &'a ()` => `'b: 'a` and `'a: 'b`.
	for _, p := range params {
		visitSyntax(p.Type, func(n any) bool {
			if r1, ok := n.(*syntax.RefType); ok && r1.Lifetime != "" {
				if r2, ok := r1.Elem.(*syntax.RefType); ok && r2.Lifetime != "" {
					addEdge(r2.Lifetime, r1.Lifetime)
				}
			}
			return true
		})
	}
	// Report `'a: 'static` or mutual `'a: 'b` + `'b: 'a`.
	for lt, targets := range outlives {
		if targets["'static"] {
			ck.errorf(ltPos[lt], "", "unnecessary lifetime parameter `%s`", lt)
			continue
		}
		for other := range targets {
			if outlives[other][lt] && lt > other {
				ck.errorf(ltPos[lt], "", "unnecessary lifetime parameter `%s`", lt)
			}
		}
	}
}

func ncAsyncBodyHoldsDrop(body *syntax.BlockExpr, idx *ncCrateIndex) bool {
	found := false
	visitSyntax(body, func(n any) bool {
		if found {
			return false
		}
		if se, ok := n.(*syntax.StructExpr); ok && se.Path != nil && len(se.Path.Segments) > 0 {
			sname := se.Path.Segments[len(se.Path.Segments)-1].Name
			if idx.dropTypes[sname] {
				found = true
				return false
			}
			if st := idx.structs[sname]; st != nil {
				for _, fld := range st.Fields {
					if ncTypeHasDrop(fld.Type, idx) {
						found = true
						return false
					}
				}
			}
		}
		return true
	})
	return found
}

func ncTypeHasDrop(t syntax.Type, idx *ncCrateIndex) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
			nm := pt.Path.Segments[len(pt.Path.Segments)-1].Name
			switch nm {
			case "Box", "Vec", "String", "File", "MutexGuard", "CString", "PathBuf":
				found = true
				return false
			}
			if idx.dropTypes[nm] {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func (ck *checker) checkFnBodyAllowByDefaultLints(fn *syntax.FnItem, idx *ncCrateIndex, asyncFnHasDrop map[string]bool, hasUserPollTrait bool) {
	body := fn.Body
	// 1. `closure_returning_async_block` (allow-by-default).
	if ck.lintAllowByDefaultDenied("closure_returning_async_block", fn.Attrs) {
		visitSyntax(body, func(n any) bool {
			cl, ok := n.(*syntax.ClosureExpr)
			if !ok || cl.Async {
				return true
			}
			cur := cl.Body
			for {
				blk, ok := cur.(*syntax.BlockExpr)
				if !ok {
					break
				}
				if blk.Async {
					ck.errorf(cl.Pos, "", "closure returning async block can be made into an async closure")
					break
				}
				if len(blk.Stmts) == 1 {
					if es, ok := blk.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
						cur = es.Expr
						continue
					}
				}
				break
			}
			return true
		})
	}

	// 2. `let_underscore_drop` (allow-by-default).
	if ck.lintAllowByDefaultDenied("let_underscore_drop", fn.Attrs) {
		visitSyntax(body, func(n any) bool {
			ls, ok := n.(*syntax.LetStmt)
			if !ok || ls.Init == nil {
				return true
			}
			if _, ok := ls.Pat.(*syntax.WildPat); !ok {
				return true
			}
			if ce, ok := ls.Init.(*syntax.CallExpr); ok {
				if pe, ok := ce.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					if asyncFnHasDrop[pe.Path.Segments[0].Name] {
						ck.errorf(ls.Pos, "", "non-binding let on a type that has a destructor")
					}
				}
			}
			return true
		})
	}

	// 3. `unused_qualifications` (allow-by-default).
	if ck.lintAllowByDefaultDenied("unused_qualifications", fn.Attrs) {
		// Collect local `use a::b;` imported leaf names.
		imported := map[string]string{} // leaf -> full module prefix
		visitSyntax(body, func(n any) bool {
			if u, ok := n.(*syntax.UseItem); ok && u.Tree != nil && u.Tree.Rename == "" && !u.Tree.Glob && len(u.Tree.Path) >= 2 && len(u.Tree.Children) == 0 {
				leaf := u.Tree.Path[len(u.Tree.Path)-1]
				imported[leaf] = strings.Join(u.Tree.Path[:len(u.Tree.Path)-1], "::")
			}
			return true
		})
		preludeFull := map[string]bool{
			"std::string::String": true, "std::vec::Vec": true, "std::boxed::Box": true,
			"std::option::Option": true, "std::result::Result": true, "std::default::Default": true,
			"std::clone::Clone": true, "std::marker::Copy": true, "std::marker::Send": true,
			"std::marker::Sync": true, "std::convert::From": true, "std::convert::Into": true,
		}
		checkQualPath := func(p *syntax.Path) {
			if p == nil || p.Global || len(p.Segments) < 2 {
				return
			}
			var parts []string
			for _, seg := range p.Segments {
				parts = append(parts, seg.Name)
			}
			joined := strings.Join(parts, "::")
			if preludeFull[joined] {
				ck.errorf(p.Pos, "", "unnecessary qualification")
				return
			}
			if len(parts) >= 3 && preludeFull[strings.Join(parts[:3], "::")] {
				ck.errorf(p.Pos, "", "unnecessary qualification")
				return
			}
			last := parts[len(parts)-1]
			if modPref, ok := imported[last]; ok {
				pref := strings.Join(parts[:len(parts)-1], "::")
				if pref == modPref || pref == "crate::"+modPref {
					ck.errorf(p.Pos, "", "unnecessary qualification")
				}
			}
		}
		visitSyntax(body, func(n any) bool {
			if _, ok := n.(*syntax.UseItem); ok {
				return false
			}
			switch x := n.(type) {
			case *syntax.PathExpr:
				checkQualPath(x.Path)
			case *syntax.PathType:
				checkQualPath(x.Path)
			}
			return true
		})
	}

	// 4. `tail_expr_drop_order` (allow-by-default, Edition < 2024).
	if ck.in.g.edition < syntax.Edition2024 && ck.lintAllowByDefaultDenied("tail_expr_drop_order", fn.Attrs) {
		isDropTemp := func(e syntax.Expr) bool {
			found := false
			visitSyntax(e, func(n any) bool {
				if found {
					return false
				}
				switch y := n.(type) {
				case *syntax.CallExpr:
					if pe, ok := y.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 1 {
						if len(pe.Path.Segments) >= 2 && pe.Path.Segments[len(pe.Path.Segments)-2].Name == "String" && pe.Path.Segments[len(pe.Path.Segments)-1].Name == "new" {
							found = true
							return false
						}
						if idx.dropTypes[pe.Path.Segments[len(pe.Path.Segments)-1].Name] {
							found = true
							return false
						}
					}
				case *syntax.PathExpr:
					if y.Path != nil && len(y.Path.Segments) == 1 && idx.dropTypes[y.Path.Segments[0].Name] {
						found = true
						return false
					}
				case *syntax.AwaitExpr:
					found = true
					return false
				}
				return true
			})
			return found
		}
		visitSyntax(body, func(n any) bool {
			blk, ok := n.(*syntax.BlockExpr)
			if !ok || len(blk.Stmts) == 0 {
				return true
			}
			last, ok := blk.Stmts[len(blk.Stmts)-1].(*syntax.ExprStmt)
			if !ok || last.Semi {
				return true
			}
			if isDropTemp(last.Expr) {
				// Either a block creating a String temporary (`{ String::new().as_str() }`)
				// or a block with a local Drop binding AND a Drop temporary in the tail expression.
				hasLocal := len(blk.Stmts) >= 2
				hasMethodOnTemp := false
				if _, isMC := last.Expr.(*syntax.MethodCallExpr); isMC {
					hasMethodOnTemp = true
				}
				if hasLocal || hasMethodOnTemp {
					ck.errorf(last.Expr.ExprPos(), "", "relative drop order changing in Rust 2024")
				}
			}
			return true
		})
	}

	// 5. `deprecated_safe_2024` (allow-by-default, Edition < 2024): `env::set_var` / `env::remove_var` outside unsafe.
	if ck.in.g.edition < syntax.Edition2024 && ck.lintAllowByDefaultDenied("deprecated_safe_2024", fn.Attrs) {
		var walkUnsafe func(n any, inUnsafe bool)
		walkUnsafe = func(n any, inUnsafe bool) {
			if n == nil {
				return
			}
			visitSyntax(n, func(cur any) bool {
				switch y := cur.(type) {
				case *syntax.BlockExpr:
					if y.Unsafe && !inUnsafe {
						for _, st := range y.Stmts {
							walkUnsafe(st, true)
						}
						return false
					}
				case *syntax.CallExpr:
					if !inUnsafe {
						if pe, ok := y.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 {
							segN := len(pe.Path.Segments)
							mod := pe.Path.Segments[segN-2].Name
							fnNm := pe.Path.Segments[segN-1].Name
							if mod == "env" && (fnNm == "set_var" || fnNm == "remove_var") {
								ck.errorf(y.Pos, "", "call to deprecated safe function `std::env::%s` is unsafe and requires unsafe block", fnNm)
							}
						}
					}
				}
				return true
			})
		}
		walkUnsafe(body, fn.Sig.Unsafe)
	}

	// 6. `rust_2024_prelude_collisions` (allow-by-default, Edition < 2024): `pin!(...).poll(...)` with user `trait { fn poll }`.
	if ck.in.g.edition < syntax.Edition2024 && hasUserPollTrait && ck.lintAllowByDefaultDenied("rust_2024_prelude_collisions", fn.Attrs) {
		visitSyntax(body, func(n any) bool {
			if mc, ok := n.(*syntax.MethodCallExpr); ok && mc.Method == "poll" {
				if me, ok := mc.Recv.(*syntax.MacroExpr); ok && me.Mac != nil && me.Mac.Path != nil && len(me.Mac.Path.Segments) > 0 {
					if me.Mac.Path.Segments[len(me.Mac.Path.Segments)-1].Name == "pin" {
						ck.errorf(mc.Pos, "", "trait method `poll` will become ambiguous in Rust 2024")
					}
				}
			}
			return true
		})
	}

	// 7. `rust_2021_incompatible_closure_captures` (allow-by-default, Edition < 2021): `move || { let _ = drop_var; }`.
	if ck.in.g.edition < syntax.Edition2021 && ck.lintAllowByDefaultDenied("rust_2021_incompatible_closure_captures", fn.Attrs) {
		dropVars := map[string]bool{}
		visitSyntax(body, func(n any) bool {
			if ls, ok := n.(*syntax.LetStmt); ok {
				if id, ok := ls.Pat.(*syntax.IdentPat); ok && ls.Init != nil {
					if ce, ok := ls.Init.(*syntax.CallExpr); ok {
						if pe, ok := ce.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 && idx.dropTypes[pe.Path.Segments[len(pe.Path.Segments)-1].Name] {
							dropVars[id.Name] = true
						}
					}
				}
			}
			return true
		})
		if len(dropVars) > 0 {
			visitSyntax(body, func(n any) bool {
				cl, ok := n.(*syntax.ClosureExpr)
				if !ok || !cl.Move {
					return true
				}
				visitSyntax(cl.Body, func(cn any) bool {
					if ls, ok := cn.(*syntax.LetStmt); ok {
						if _, isWild := ls.Pat.(*syntax.WildPat); isWild {
							if pe, ok := ls.Init.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && dropVars[pe.Path.Segments[0].Name] {
								ck.errorf(cl.Pos, "", "changes to closure capture in Rust 2021 will affect drop order")
							}
						}
					}
					return true
				})
				return true
			})
		}
	}
}

// --- 4B. Warn-by-default lints (MUST use lintDenied) + `#[track_caller] fn main` ---

func (ck *checker) checkWarnByDefaultLintsExtra(f *syntax.File, idx *ncCrateIndex) {
	// 1. `unfulfilled_lint_expectations`: `#![crate_type = "lib"] #![expect(dead_code_pub_in_binary)]`.
	isLib := false
	for _, a := range f.Attrs {
		if a.Inner && a.Path == "crate_type" {
			for _, t := range a.Tokens {
				if t.Kind == syntax.Str && strings.Contains(t.Text, "lib") {
					isLib = true
				}
			}
		}
	}
	if isLib && ck.lintDenied("unfulfilled_lint_expectations") {
		for _, a := range f.Attrs {
			if a.Path == "expect" {
				for _, nm := range lintNames(a) {
					if nm == "dead_code_pub_in_binary" {
						ck.errorf(a.Pos, "", "this lint expectation is unfulfilled")
					}
				}
			}
		}
	}

	// 2. `coherence_leak_check` (warn-by-default): overlapping `fn(&'a T)` vs `fn(&T)` or `for<'a, 'b> fn(...)` vs `for<'c> fn(...)` impls.
	if ck.lintDenied("coherence_leak_check") {
		ck.checkCoherenceLeakCheckExtra(f)
	}

	// 3. `dead_code` (warn-by-default) on struct fields when ONLY derived Clone/Debug exist,
	//    or on enum variants only constructed in `impl Clone`, or unused private fns called only from unused trait impls.
	ck.checkDeadCodeExtra(f, idx)

	// 4. Walk items for:
	//    - `#[track_caller] fn main()` (hard error!)
	//    - `drop_bounds` (`T: Drop`, `where U: Drop`, `impl Drop`, `trait Baz: Drop`)
	//    - `async_fn_in_trait` (`pub trait` at reachable pub path)
	//    - `non_upper_case_globals` on const generic parameters (`const x: u32`)
	//    - `deprecated` on items explicitly annotated `#[deprecated]` even inside `#[deprecated] mod`
	//    - Fn-body warn-by-default lints: `dangling_pointers_from_temporaries`, `dropping_copy_types`,
	//      `for_loops_over_fallibles`, `break_with_label_and_loop`, `unused_assignments`,
	//      `unused_variables` (match arm attrs & closure params), `named_arguments_used_positionally`,
	//      `irrefutable_let_patterns` (if-let guard), `unreachable_patterns`.
	checkDropBoundsInGenerics := func(g *syntax.Generics, attrs []syntax.Attr) {
		if !ck.lintDenied("drop_bounds", attrs) {
			return
		}
		for _, gp := range g.Params {
			for _, b := range gp.Bounds {
				if ncBoundIsStdDrop(b, idx) {
					ck.errorf(b.Trait.Pos, "", "bounds on `%s: Drop` are most likely incorrect", gp.Name)
				}
			}
		}
		for _, w := range g.Where {
			for _, b := range w.Bounds {
				if ncBoundIsStdDrop(b, idx) {
					ck.errorf(b.Trait.Pos, "", "bounds on `Drop` are most likely incorrect")
				}
			}
		}
	}

	checkConstParamUpperCase := func(g *syntax.Generics, attrs []syntax.Attr) {
		if !ck.lintDenied("non_upper_case_globals", attrs) {
			return
		}
		for _, gp := range g.Params {
			if gp.Kind == syntax.ConstParam && gp.Name != "" && gp.Name != "_" && strings.ToUpper(gp.Name) != gp.Name {
				pos := gp.Pos
				if pos.Col > 0 {
					pos.Col += int32(len("const "))
				}
				ck.errorf(pos, "", "const parameter `%s` should have an upper case name", gp.Name)
			}
		}
	}

	var walkItems func(items []syntax.Item, modPub bool)
	walkItems = func(items []syntax.Item, modPub bool) {
		// Check explicitly-`#[deprecated]` items within this module.
		explicitDeprecated := map[string]bool{}
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.TypeAliasItem:
				if ncHasAttr(x.Attrs, "deprecated") {
					explicitDeprecated[x.Name] = true
				}
			case *syntax.StructItem:
				if ncHasAttr(x.Attrs, "deprecated") {
					explicitDeprecated[x.Name] = true
				}
			case *syntax.FnItem:
				if ncHasAttr(x.Attrs, "deprecated") {
					explicitDeprecated[x.Name] = true
				}
			case *syntax.TraitItem:
				if ncHasAttr(x.Attrs, "deprecated") {
					explicitDeprecated[x.Name] = true
				}
			case *syntax.ConstItem:
				if ncHasAttr(x.Attrs, "deprecated") {
					explicitDeprecated[x.Name] = true
				}
			case *syntax.StaticItem:
				if ncHasAttr(x.Attrs, "deprecated") {
					explicitDeprecated[x.Name] = true
				}
			}
		}

		for _, it := range items {
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Items != nil {
					ck.withLintAttrs(x.Attrs, func() {
						walkItems(x.Items, modPub && x.Vis.Pub && x.Vis.Scope == "")
					})
				}
			case *syntax.TraitItem:
				ck.withLintAttrs(x.Attrs, func() {
					checkDropBoundsInGenerics(&x.Generics, x.Attrs)
					checkConstParamUpperCase(&x.Generics, x.Attrs)
					if ck.lintDenied("drop_bounds", x.Attrs) {
						for _, b := range x.Supertraits {
							if ncBoundIsStdDrop(b, idx) {
								ck.errorf(b.Trait.Pos, "", "bounds on `Drop` are most likely incorrect")
							}
						}
					}
					if modPub && x.Vis.Pub && x.Vis.Scope == "" && ck.lintDenied("async_fn_in_trait", x.Attrs) {
						for _, ti := range x.Items {
							if fn, ok := ti.(*syntax.FnItem); ok && fn.Sig.Async {
								ck.errorf(fn.Pos, "", "use of `async fn` in public traits is discouraged as auto trait bounds cannot be specified")
							}
						}
					}
					walkItems(x.Items, false)
				})
			case *syntax.StructItem:
				ck.withLintAttrs(x.Attrs, func() {
					checkDropBoundsInGenerics(&x.Generics, x.Attrs)
					checkConstParamUpperCase(&x.Generics, x.Attrs)
					if len(explicitDeprecated) > 0 && ck.lintDenied("deprecated", x.Attrs) && !ncHasAttr(x.Attrs, "deprecated") {
						for _, fld := range x.Fields {
							visitSyntax(fld.Type, func(n any) bool {
								if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && explicitDeprecated[pt.Path.Segments[0].Name] {
									ck.errorf(pt.Path.Pos, "", "use of deprecated item `%s`", pt.Path.Segments[0].Name)
								}
								return true
							})
						}
					}
				})
			case *syntax.ImplItem:
				ck.withLintAttrs(x.Attrs, func() {
					checkDropBoundsInGenerics(&x.Generics, x.Attrs)
					checkConstParamUpperCase(&x.Generics, x.Attrs)
					walkItems(x.Items, false)
				})
			case *syntax.FnItem:
				ck.withLintAttrs(x.Attrs, func() {
					if x.Name == "main" && ncHasAttr(x.Attrs, "track_caller") && (ck.in.g.crateType == "" || ck.in.g.crateType == "bin") {
						ck.errorf(x.Pos, "", "`main` function is not allowed to be `#[track_caller]`")
					}
					checkDropBoundsInGenerics(&x.Sig.Generics, x.Attrs)
					checkConstParamUpperCase(&x.Sig.Generics, x.Attrs)
					if ck.lintDenied("drop_bounds", x.Attrs) {
						for _, p := range x.Sig.Params {
							if itTy, ok := p.Type.(*syntax.ImplTraitType); ok {
								for _, b := range itTy.Bounds {
									if ncBoundIsStdDrop(b, idx) {
										ck.errorf(b.Trait.Pos, "", "bounds on `Drop` are most likely incorrect")
									}
								}
							}
						}
					}
					if x.Body != nil {
						ck.checkFnBodyWarnByDefaultLints(x, idx)
						for _, st := range x.Body.Stmts {
							if is, ok := st.(*syntax.ItemStmt); ok {
								walkItems([]syntax.Item{is.Item}, false)
							}
						}
					}
				})
			}
		}
	}
	walkItems(f.Items, true)
}

func ncBoundIsStdDrop(b syntax.Bound, idx *ncCrateIndex) bool {
	if b.Trait == nil || len(b.Trait.Segments) == 0 {
		return false
	}
	last := b.Trait.Segments[len(b.Trait.Segments)-1].Name
	if last != "Drop" {
		return false
	}
	return idx.traits["Drop"] == nil
}

func ncHasAttr(attrs []syntax.Attr, name string) bool {
	for _, a := range attrs {
		if a.Path == name {
			return true
		}
	}
	return false
}

func (ck *checker) checkCoherenceLeakCheckExtra(f *syntax.File) {
	// Group trait impls by trait name and check overlapping fn-pointer self types
	// with different higher-ranked / free lifetime binders.
	type fnImpl struct {
		im    *syntax.ImplItem
		fnPtr *syntax.FnPtrType
	}
	byTrait := map[string][]fnImpl{}
	for _, it := range f.Items {
		im, ok := it.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
			continue
		}
		fp, ok := im.SelfTy.(*syntax.FnPtrType)
		if !ok {
			continue
		}
		tname := im.Trait.Segments[len(im.Trait.Segments)-1].Name
		for _, prev := range byTrait[tname] {
			if ncFnPtrsOverlapIgnoringLifetimes(prev.fnPtr, fp) {
				ck.errorf(im.Pos, "", "conflicting implementations of trait `%s`", tname)
				break
			}
		}
		byTrait[tname] = append(byTrait[tname], fnImpl{im: im, fnPtr: fp})
	}
}

func ncFnPtrsOverlapIgnoringLifetimes(a, b *syntax.FnPtrType) bool {
	if len(a.Params) != len(b.Params) {
		return false
	}
	for i := range a.Params {
		if !ncTypesShapeEqualNoLt(a.Params[i], b.Params[i]) {
			return false
		}
	}
	return ncTypesShapeEqualNoLt(a.Ret, b.Ret)
}

func ncTypesShapeEqualNoLt(a, b syntax.Type) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	switch x := a.(type) {
	case *syntax.RefType:
		y, ok := b.(*syntax.RefType)
		return ok && x.Mut == y.Mut && ncTypesShapeEqualNoLt(x.Elem, y.Elem)
	case *syntax.PathType:
		y, ok := b.(*syntax.PathType)
		if !ok || x.Path == nil || y.Path == nil || len(x.Path.Segments) != len(y.Path.Segments) {
			return false
		}
		for i := range x.Path.Segments {
			if x.Path.Segments[i].Name != y.Path.Segments[i].Name {
				return false
			}
		}
		return true
	}
	return false
}

func (ck *checker) checkDeadCodeExtra(f *syntax.File, idx *ncCrateIndex) {
	if !ck.lintDenied("dead_code") || !ck.closedCrate() {
		return
	}
	// Only run on binary crates (has `fn main`) without pub re-exports, to avoid false positives on lib crates.
	hasMain := false
	for _, it := range f.Items {
		if fn, ok := it.(*syntax.FnItem); ok && fn.Name == "main" {
			hasMain = true
		}
	}
	if !hasMain {
		return
	}

	// 1. Private struct fields that are NEVER read when `offset_of!` is used, or when
	//    only constructed as `let _ = S { ... }` (where `deadmembers.go` did not report).
	alreadyReportedLine := map[int32]bool{}
	for _, e := range ck.errs {
		alreadyReportedLine[e.Pos.Line] = true
	}
	fieldRead := map[string]bool{}
	hasOffsetOf := false
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.FieldExpr:
			fieldRead[x.Name] = true
		case *syntax.StructPat:
			for _, fp := range x.Fields {
				fieldRead[fp.Name] = true
			}
		case *syntax.MacroCall:
			// `offset_of!(Alpha, c.b)` reads fields `c` and `b`.
			if x.Path != nil && len(x.Path.Segments) > 0 && x.Path.Segments[len(x.Path.Segments)-1].Name == "offset_of" {
				hasOffsetOf = true
				for _, tok := range x.Tokens {
					if tok.Kind == syntax.Ident {
						fieldRead[tok.Text] = true
					}
				}
			}
		}
		return true
	})
	for _, it := range f.Items {
		st, ok := it.(*syntax.StructItem)
		if !ok || st.Union || st.Vis.Pub || st.Kind != syntax.NamedFields || !ck.lintDenied("dead_code", st.Attrs) {
			continue
		}
		if ncHasAttr(st.Attrs, "repr") {
			continue
		}
		skipDerive := false
		for _, a := range st.Attrs {
			if a.Path == "derive" {
				for _, tok := range a.Tokens {
					if tok.Kind == syntax.Ident && tok.Text != "Debug" && tok.Text != "Clone" && tok.Text != "Copy" {
						skipDerive = true
					}
				}
			}
		}
		if skipDerive {
			continue
		}
		anyReported := false
		for _, fld := range st.Fields {
			if alreadyReportedLine[fld.Pos.Line] {
				anyReported = true
				break
			}
		}
		if anyReported {
			continue
		}
		// Only report when `offset_of!` is used in the crate or struct has `#[derive(Clone)]`/`#[derive(Debug)]`
		// or custom `impl Clone` not reading the field.
		if !hasOffsetOf && !ncHasAttr(st.Attrs, "derive") {
			continue
		}
		for _, fld := range st.Fields {
			if fld.Vis.Pub || strings.HasPrefix(fld.Name, "_") {
				continue
			}
			if !fieldRead[fld.Name] {
				ck.errorf(fld.Pos, "", "field `%s` is never read", fld.Name)
				break
			}
		}
	}

	// 2. Private enum whose variants are ONLY constructed inside `impl Clone for Enum` (never constructed in main/other fns).
	constructedOutsideClone := map[string]bool{}
	for _, it := range f.Items {
		if im, ok := it.(*syntax.ImplItem); ok && im.Trait != nil && len(im.Trait.Segments) > 0 && im.Trait.Segments[len(im.Trait.Segments)-1].Name == "Clone" {
			continue
		}
		visitSyntax(it, func(n any) bool {
			switch x := n.(type) {
			case *syntax.PathExpr:
				if x.Path != nil && len(x.Path.Segments) == 2 {
					constructedOutsideClone[x.Path.Segments[0].Name+"::"+x.Path.Segments[1].Name] = true
				}
			case *syntax.StructExpr:
				if x.Path != nil && len(x.Path.Segments) == 2 {
					constructedOutsideClone[x.Path.Segments[0].Name+"::"+x.Path.Segments[1].Name] = true
				}
			}
			return true
		})
	}
	for _, it := range f.Items {
		en, ok := it.(*syntax.EnumItem)
		if !ok || en.Vis.Pub || len(en.Variants) == 0 || !ck.lintDenied("dead_code", en.Attrs) {
			continue
		}
		// Only check enums that have a manual `impl Clone for Enum` (and zero non-Clone constructions).
		hasManualClone := false
		for _, it2 := range f.Items {
			if im, ok := it2.(*syntax.ImplItem); ok && im.Trait != nil && len(im.Trait.Segments) > 0 && im.Trait.Segments[len(im.Trait.Segments)-1].Name == "Clone" {
				if pt, ok := im.SelfTy.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == en.Name {
					hasManualClone = true
				}
			}
		}
		if !hasManualClone {
			continue
		}
		anyConstructed := false
		for _, v := range en.Variants {
			if constructedOutsideClone[en.Name+"::"+v.Name] {
				anyConstructed = true
				break
			}
		}
		if !anyConstructed {
			ck.errorf(en.Variants[0].Pos, "", "variants of `%s` are never constructed", en.Name)
		}
	}
}

func (ck *checker) checkFnBodyWarnByDefaultLints(fn *syntax.FnItem, idx *ncCrateIndex) {
	body := fn.Body

	// 1. `dangling_pointers_from_temporaries` (alias `temporary_cstring_as_ptr`):
	//    Only when stored in a `let` binding or assignment (passing directly as a call argument is valid).
	if ck.lintDenied("dangling_pointers_from_temporaries", fn.Attrs) || ck.lintDenied("temporary_cstring_as_ptr", fn.Attrs) {
		isCStringAsPtr := func(e syntax.Expr) (syntax.Pos, bool) {
			mc, ok := e.(*syntax.MethodCallExpr)
			if !ok || mc.Method != "as_ptr" {
				return syntax.Pos{}, false
			}
			recv := mc.Recv
			if unwrapMC, ok := recv.(*syntax.MethodCallExpr); ok && (unwrapMC.Method == "unwrap" || unwrapMC.Method == "expect") {
				recv = unwrapMC.Recv
			}
			if ce, ok := recv.(*syntax.CallExpr); ok {
				if pe, ok := ce.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 {
					nseg := len(pe.Path.Segments)
					if pe.Path.Segments[nseg-2].Name == "CString" && pe.Path.Segments[nseg-1].Name == "new" {
						return mc.Pos, true
					}
				}
			}
			return syntax.Pos{}, false
		}
		visitSyntax(body, func(n any) bool {
			switch x := n.(type) {
			case *syntax.LetStmt:
				if pos, ok := isCStringAsPtr(x.Init); ok {
					ck.errorf(pos, "", "this creates a dangling pointer because temporary `CString` is dropped at end of statement")
				}
			case *syntax.AssignExpr:
				if pos, ok := isCStringAsPtr(x.R); ok {
					ck.errorf(pos, "", "this creates a dangling pointer because temporary `CString` is dropped at end of statement")
				}
			}
			return true
		})
	}

	// 2. `dropping_copy_types`: `drop(writeln!(...))` or `drop(format_args!(...))`.
	if ck.lintDenied("dropping_copy_types", fn.Attrs) {
		visitSyntax(body, func(n any) bool {
			ce, ok := n.(*syntax.CallExpr)
			if !ok || len(ce.Args) != 1 {
				return true
			}
			pe, ok := ce.Fn.(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 || pe.Path.Segments[len(pe.Path.Segments)-1].Name != "drop" {
				return true
			}
			if me, ok := ce.Args[0].(*syntax.MacroExpr); ok && me.Mac != nil && me.Mac.Path != nil && len(me.Mac.Path.Segments) > 0 {
				mname := me.Mac.Path.Segments[len(me.Mac.Path.Segments)-1].Name
				if mname == "writeln" || mname == "write" || mname == "format_args" {
					ck.errorf(ce.Pos, "", "calls to `std::mem::drop` with a value that implements `Copy` does nothing")
				}
			}
			return true
		})
	}

	// 3. `for_loops_over_fallibles`: `for _ in None::<T> {}` / `for _ in x.iter().next() {}` (even via macro).
	if ck.lintDenied("for_loops_over_fallibles", fn.Attrs) {
		visitSyntax(body, func(n any) bool {
			fe, ok := n.(*syntax.ForExpr)
			if !ok {
				return true
			}
			isFallible := false
			switch it := fe.Iter.(type) {
			case *syntax.PathExpr:
				if it.Path != nil && len(it.Path.Segments) > 0 && it.Path.Segments[len(it.Path.Segments)-1].Name == "None" {
					isFallible = true
				}
			case *syntax.MethodCallExpr:
				if it.Method == "next" {
					isFallible = true
				}
			case *syntax.CallExpr:
				if pe, ok := it.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
					nm := pe.Path.Segments[len(pe.Path.Segments)-1].Name
					if nm == "Some" || nm == "Ok" || nm == "Err" {
						isFallible = true
					}
				}
			case *syntax.MacroExpr:
				if it.Mac != nil && it.Mac.Path != nil && len(it.Mac.Path.Segments) == 1 {
					if mr := idx.macros[it.Mac.Path.Segments[0].Name]; mr != nil {
						for _, r := range mr.Rules {
							for _, tok := range r.Body {
								if tok.Kind == syntax.Ident && (tok.Text == "None" || tok.Text == "next") {
									isFallible = true
								}
							}
						}
					}
				}
			}
			if isFallible {
				ck.errorf(fe.Iter.ExprPos(), "", "for loop over an `Option`. This is more readably written as an `if let` statement")
			}
			return true
		})
	}

	// 4. `break_with_label_and_loop`: `break 'l { ... }` (plain block, not `unsafe`/`async`/`const` block).
	if ck.lintDenied("break_with_label_and_loop", fn.Attrs) {
		visitSyntax(body, func(n any) bool {
			if be, ok := n.(*syntax.BreakExpr); ok && be.Label != "" {
				if blk, isBlk := be.X.(*syntax.BlockExpr); isBlk && !blk.Unsafe && !blk.Async && !blk.Const && blk.Label == "" {
					ck.errorf(be.Pos, "", "this labeled break expression is easy to confuse with an unlabeled break with a labeled value expression")
				}
			}
			return true
		})
	}

	// 5. `named_arguments_used_positionally`: `println!("hello {:?}", world = "world")`.
	if ck.lintDenied("named_arguments_used_positionally", fn.Attrs) {
		visitSyntax(body, func(n any) bool {
			mc, ok := n.(*syntax.MacroCall)
			if !ok || mc.Path == nil || len(mc.Path.Segments) == 0 {
				return true
			}
			mname := mc.Path.Segments[len(mc.Path.Segments)-1].Name
			switch mname {
			case "print", "println", "eprint", "eprintln", "format", "format_args", "panic":
			default:
				return true
			}
			if len(mc.Tokens) < 4 || mc.Tokens[0].Kind != syntax.Str {
				return true
			}
			fmtStr := mc.Tokens[0].Text
			// Look for `, ident = expr` where `ident` is NOT inside `{ident` in fmtStr.
			for i := 1; i+2 < len(mc.Tokens); i++ {
				if mc.Tokens[i].Text == "," && mc.Tokens[i+1].Kind == syntax.Ident && mc.Tokens[i+2].Text == "=" {
					argName := mc.Tokens[i+1].Text
					if !strings.Contains(fmtStr, "{"+argName+"}") && !strings.Contains(fmtStr, "{"+argName+":") && !strings.Contains(fmtStr, argName+"$") {
						ck.errorf(mc.Tokens[i+1].Pos, "", "named argument `%s` is not used by name", argName)
					}
				}
			}
			return true
		})
	}

	// 6. `unused_assignments`: straight-line overwrite without intermediate read, or final dead assignment.
	if ck.lintDenied("unused_assignments", fn.Attrs) {
		ck.checkUnusedAssignmentsInBlock(fn)
	}

	// 7. `unused_variables` on match arms with per-arm `#[deny(unused_variables)]` AND closure params.
	ck.checkUnusedVarsArmAndClosure(fn)

	// 8. `irrefutable_let_patterns` on `if let` match guards (`_ if let y = 0 => ...`).
	if ck.lintDenied("irrefutable_let_patterns", fn.Attrs) {
		visitSyntax(body, func(n any) bool {
			me, ok := n.(*syntax.MatchExpr)
			if !ok {
				return true
			}
			for _, arm := range me.Arms {
				if le, ok := arm.Guard.(*syntax.LetExpr); ok && ncPatIsIrrefutable(le.Pat, idx) {
					ck.errorf(le.Pos, "", "irrefutable `if let` guard pattern")
				}
			}
			return true
		})
	}

	// 9. `unreachable_patterns`:
	//    (a) Duplicate wrapped integer literal patterns (e.g. `256` & `512` on `u8`).
	//    (b) Duplicate const/literal patterns (expanding simple consts) or wildcard-subsumed tuple-struct patterns.
	if ck.lintDenied("unreachable_patterns", fn.Attrs) {
		ck.checkUnreachablePatternsExtra(fn, idx)
	}
}

func ncPatIsIrrefutable(p syntax.Pat, idx *ncCrateIndex) bool {
	if p == nil {
		return false
	}
	switch x := p.(type) {
	case *syntax.WildPat:
		return true
	case *syntax.IdentPat:
		if idx.consts[x.Name] != nil || x.Name == "None" {
			return false
		}
		if x.Sub != nil {
			return ncPatIsIrrefutable(x.Sub, idx)
		}
		return true
	case *syntax.TuplePat:
		for _, e := range x.Elems {
			if !ncPatIsIrrefutable(e, idx) {
				return false
			}
		}
		return true
	case *syntax.ParenPat:
		return ncPatIsIrrefutable(x.Elem, idx)
	}
	return false
}

func (ck *checker) checkUnusedAssignmentsInBlock(fn *syntax.FnItem) {
	if fn.Body == nil || len(fn.Body.Stmts) == 0 {
		return
	}
	// Track simple straight-line local mut variables & mut params in top-level block of fn.
	// Skip functions with loops/if/match/closures touching the variable to guarantee zero false positives.
	hasControlFlow := false
	visitSyntax(fn.Body, func(n any) bool {
		switch n.(type) {
		case *syntax.IfExpr, *syntax.WhileExpr, *syntax.LoopExpr, *syntax.ForExpr, *syntax.MatchExpr, *syntax.ClosureExpr:
			hasControlFlow = true
			return false
		}
		return true
	})
	if hasControlFlow {
		return
	}
	type varState struct {
		pos     syntax.Pos
		unread  bool
		tracked bool
	}
	vars := map[string]*varState{}
	for _, p := range fn.Sig.Params {
		if id, ok := p.Pat.(*syntax.IdentPat); ok && id.Mut && !strings.HasPrefix(id.Name, "_") {
			vars[id.Name] = &varState{pos: id.Pos, unread: true, tracked: true}
		}
	}
	markReads := func(n any) {
		visitSyntax(n, func(cur any) bool {
			if pe, ok := cur.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
				if vs := vars[pe.Path.Segments[0].Name]; vs != nil {
					vs.unread = false
				}
			}
			if mc, ok := cur.(*syntax.MacroCall); ok {
				for _, tok := range mc.Tokens {
					if tok.Kind == syntax.Ident {
						if vs := vars[tok.Text]; vs != nil {
							vs.unread = false
						}
					}
				}
			}
			return true
		})
	}
	for _, st := range fn.Body.Stmts {
		switch s := st.(type) {
		case *syntax.LetStmt:
			markReads(s.Init)
			if id, ok := s.Pat.(*syntax.IdentPat); ok && id.Mut && !strings.HasPrefix(id.Name, "_") && s.Init != nil {
				vars[id.Name] = &varState{pos: id.Pos, unread: true, tracked: true}
			}
		case *syntax.ExprStmt:
			if ae, ok := s.Expr.(*syntax.AssignExpr); ok && ae.Op == "=" {
				markReads(ae.R)
				if pe, ok := ae.L.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					if vs := vars[pe.Path.Segments[0].Name]; vs != nil {
						if vs.unread {
							ck.errorf(vs.pos, "", "value assigned to `%s` is never read", pe.Path.Segments[0].Name)
						}
						vs.pos = ae.L.ExprPos()
						vs.unread = true
						continue
					}
				}
				markReads(ae.L)
			} else {
				markReads(s.Expr)
			}
		default:
			markReads(s)
		}
	}
	for name, vs := range vars {
		if vs.unread {
			ck.errorf(vs.pos, "", "value assigned to `%s` is never read", name)
		}
	}
}

func (ck *checker) checkUnusedVarsArmAndClosure(fn *syntax.FnItem) {
	if fn.Body == nil {
		return
	}
	identUsedIn := func(name string, node any) bool {
		used := false
		visitSyntax(node, func(n any) bool {
			if used {
				return false
			}
			switch x := n.(type) {
			case *syntax.PathExpr:
				if x.Path != nil && len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == name {
					used = true
					return false
				}
			case *syntax.MacroCall:
				for _, tok := range x.Tokens {
					if tok.Kind == syntax.Ident && tok.Text == name {
						used = true
						return false
					}
				}
			}
			return true
		})
		return used
	}

	visitSyntax(fn.Body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.MatchExpr:
			for _, arm := range x.Arms {
				if len(arm.Attrs) > 0 && ck.lintDenied("unused_variables", fn.Attrs, arm.Attrs) {
					binds := map[string]syntax.Pos{}
					ncCollectPatIdentPos(arm.Pat, binds)
					for nm, pos := range binds {
						if !strings.HasPrefix(nm, "_") && !identUsedIn(nm, arm.Guard) && !identUsedIn(nm, arm.Body) {
							ck.errorf(pos, "", "unused variable: `%s`", nm)
						}
					}
				}
			}
		case *syntax.ClosureExpr:
			if ck.lintDenied("unused_variables", fn.Attrs) {
				for _, cp := range x.Params {
					binds := map[string]syntax.Pos{}
					ncCollectPatIdentPos(cp.Pat, binds)
					for nm, pos := range binds {
						if !strings.HasPrefix(nm, "_") && !identUsedIn(nm, x.Body) {
							ck.errorf(pos, "", "unused variable: `%s`", nm)
						}
					}
				}
			}
		}
		return true
	})
}

func ncCollectPatIdentPos(p syntax.Pat, out map[string]syntax.Pos) {
	if p == nil {
		return
	}
	switch x := p.(type) {
	case *syntax.IdentPat:
		if x.Name != "" && x.Name != "_" && x.Name[0] >= 'a' && x.Name[0] <= 'z' {
			out[x.Name] = x.Pos
		}
		ncCollectPatIdentPos(x.Sub, out)
	case *syntax.TuplePat:
		for _, e := range x.Elems {
			ncCollectPatIdentPos(e, out)
		}
	case *syntax.TupleStructPat:
		for _, e := range x.Elems {
			ncCollectPatIdentPos(e, out)
		}
	case *syntax.StructPat:
		for _, f := range x.Fields {
			ncCollectPatIdentPos(f.Pat, out)
		}
	case *syntax.RefPat:
		ncCollectPatIdentPos(x.Elem, out)
	case *syntax.ParenPat:
		ncCollectPatIdentPos(x.Elem, out)
	}
}

func (ck *checker) checkUnreachablePatternsExtra(fn *syntax.FnItem, idx *ncCrateIndex) {
	if fn.Body == nil {
		return
	}
	paramIntTy := map[string]string{}
	for _, p := range fn.Sig.Params {
		if id, ok := p.Pat.(*syntax.IdentPat); ok {
			if pt, ok := p.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
				paramIntTy[id.Name] = pt.Path.Segments[0].Name
			}
		}
	}

	// Normalize a pattern into a canonical string (expanding simple constants) for duplicate detection.
	var patKey func(p syntax.Pat, intTy string) string
	var exprKey func(e syntax.Expr) string
	exprKey = func(e syntax.Expr) string {
		if e == nil {
			return ""
		}
		switch x := e.(type) {
		case *syntax.LitExpr:
			if x.Kind == syntax.LitBool {
				if x.Bool {
					return "true"
				}
				return "false"
			}
			if x.Kind == syntax.LitInt && x.UOK {
				return x.Text
			}
		case *syntax.PathExpr:
			if x.Path != nil && len(x.Path.Segments) > 0 {
				nm := x.Path.Segments[len(x.Path.Segments)-1].Name
				if ci := idx.consts[nm]; ci != nil && ci.Value != nil {
					return exprKey(ci.Value)
				}
				return nm
			}
		case *syntax.TupleExpr:
			parts := make([]string, len(x.Elems))
			for i, el := range x.Elems {
				parts[i] = exprKey(el)
			}
			return "(" + strings.Join(parts, ",") + ")"
		case *syntax.CallExpr:
			if pe, ok := x.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
				parts := make([]string, len(x.Args))
				for i, a := range x.Args {
					parts[i] = exprKey(a)
				}
				return pe.Path.Segments[len(pe.Path.Segments)-1].Name + "(" + strings.Join(parts, ",") + ")"
			}
		}
		return ""
	}
	patKey = func(p syntax.Pat, intTy string) string {
		if p == nil {
			return ""
		}
		switch x := p.(type) {
		case *syntax.WildPat:
			return "_"
		case *syntax.LitPat:
			if lit, ok := x.Lit.(*syntax.LitExpr); ok {
				if lit.Kind == syntax.LitBool {
					if lit.Bool {
						return "true"
					}
					return "false"
				}
				if lit.Kind == syntax.LitInt && lit.UOK {
					u := lit.U
					switch intTy {
					case "u8":
						u &= 0xff
					case "u16":
						u &= 0xffff
					case "u32":
						u &= 0xffffffff
					}
					return "int:" + string(rune('0'+u%10)) + ":" + ncUintStr(u)
				}
			}
		case *syntax.IdentPat:
			if x.Sub == nil && !x.ByRef && !x.Mut {
				if ci := idx.consts[x.Name]; ci != nil && ci.Value != nil {
					if k := exprKey(ci.Value); k != "" {
						return k
					}
				}
				if x.Name == "None" || (len(x.Name) > 0 && x.Name[0] >= 'A' && x.Name[0] <= 'Z') {
					return x.Name
				}
			}
			return "_"
		case *syntax.PathPat:
			if x.Path != nil && len(x.Path.Segments) > 0 {
				nm := x.Path.Segments[len(x.Path.Segments)-1].Name
				if ci := idx.consts[nm]; ci != nil && ci.Value != nil {
					if k := exprKey(ci.Value); k != "" {
						return k
					}
				}
				return nm
			}
		case *syntax.TuplePat:
			parts := make([]string, len(x.Elems))
			for i, el := range x.Elems {
				k := patKey(el, "")
				if k == "" {
					return ""
				}
				parts[i] = k
			}
			return "(" + strings.Join(parts, ",") + ")"
		case *syntax.TupleStructPat:
			if x.Path != nil && len(x.Path.Segments) > 0 {
				parts := make([]string, len(x.Elems))
				for i, el := range x.Elems {
					k := patKey(el, "")
					if k == "" {
						return ""
					}
					parts[i] = k
				}
				return x.Path.Segments[len(x.Path.Segments)-1].Name + "(" + strings.Join(parts, ",") + ")"
			}
		case *syntax.StructPat:
			// `Box { .. }` matches any value just like `_`!
			if x.Rest && len(x.Fields) == 0 && x.Path != nil && len(x.Path.Segments) > 0 {
				return "_"
			}
		}
		return ""
	}

	visitSyntax(fn.Body, func(n any) bool {
		me, ok := n.(*syntax.MatchExpr)
		if !ok {
			return true
		}
		intTy := ""
		if pe, ok := me.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
			intTy = paramIntTy[pe.Path.Segments[0].Name]
		}
		seen := map[string]bool{}
		for _, arm := range me.Arms {
			if arm.Guard != nil {
				continue
			}
			var alts []syntax.Pat
			if op, ok := arm.Pat.(*syntax.OrPat); ok {
				alts = op.Alts
			} else {
				alts = []syntax.Pat{arm.Pat}
			}
			for _, alt := range alts {
				k := patKey(alt, intTy)
				if k == "" || k == "_" {
					continue
				}
				if seen[k] {
					ck.errorf(ncPatPos(alt), "", "unreachable pattern")
				}
				seen[k] = true
			}
		}
		return true
	})
}

func ncUintStr(u uint64) string {
	if u == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for u > 0 {
		i--
		buf[i] = byte('0' + u%10)
		u /= 10
	}
	return string(buf[i:])
}

// --- 4C. Deny-by-default lints (`lintLevelDeny(..., true, ...)`) ---

func (ck *checker) checkDenyByDefaultLintsExtra(f *syntax.File, idx *ncCrateIndex) {
	// 1. `ambiguous_associated_items` (deny-by-default): `Self::V` inside `impl Trait for Enum`
	//    where `Trait` has associated type `V` AND `Enum` has variant `V`.
	for _, it := range f.Items {
		im, ok := it.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
			continue
		}
		if !ck.lintLevelDeny("ambiguous_associated_items", true, im.Attrs) {
			continue
		}
		tr := idx.traits[im.Trait.Segments[len(im.Trait.Segments)-1].Name]
		pt, ok := im.SelfTy.(*syntax.PathType)
		if tr == nil || !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			continue
		}
		en := idx.enums[pt.Path.Segments[len(pt.Path.Segments)-1].Name]
		if en == nil {
			continue
		}
		variants := map[string]bool{}
		for _, v := range en.Variants {
			variants[v.Name] = true
		}
		ambig := map[string]bool{}
		for _, ti := range tr.Items {
			if at, ok := ti.(*syntax.TypeAliasItem); ok && variants[at.Name] {
				ambig[at.Name] = true
			}
		}
		if len(ambig) == 0 {
			continue
		}
		visitSyntax(im, func(n any) bool {
			if pt2, ok := n.(*syntax.PathType); ok && pt2.Path != nil && pt2.Path.QSelf == nil && len(pt2.Path.Segments) == 2 {
				if pt2.Path.Segments[0].Name == "Self" && ambig[pt2.Path.Segments[1].Name] {
					ck.errorf(pt2.Path.Pos, "", "ambiguous associated item")
				}
			}
			return true
		})
	}

	// 2. `dangerous_implicit_autorefs` (deny-by-default): `(*raw_ptr)[...]` or `(*raw_ptr).field.len()`
	//    where `raw_ptr` is a `*const` / `*mut` parameter.
	var walkAutoref func(items []syntax.Item)
	walkAutoref = func(items []syntax.Item) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.FnItem:
				if x.Body == nil || !ck.lintLevelDeny("dangerous_implicit_autorefs", true, x.Attrs) {
					continue
				}
				rawPtrParams := map[string]bool{}
				for _, p := range x.Sig.Params {
					if id, ok := p.Pat.(*syntax.IdentPat); ok {
						if _, isPtr := p.Type.(*syntax.PtrType); isPtr {
							rawPtrParams[id.Name] = true
						}
					}
				}
				if len(rawPtrParams) == 0 {
					continue
				}
				isDerefOfRawPtr := func(e syntax.Expr) bool {
					for {
						if pe, ok := e.(*syntax.ParenExpr); ok {
							e = pe.X
							continue
						}
						if fe, ok := e.(*syntax.FieldExpr); ok {
							e = fe.X
							continue
						}
						break
					}
					ue, ok := e.(*syntax.UnaryExpr)
					if !ok || ue.Op != "*" {
						return false
					}
					pe, ok := ue.X.(*syntax.PathExpr)
					return ok && pe.Path != nil && len(pe.Path.Segments) == 1 && rawPtrParams[pe.Path.Segments[0].Name]
				}
				visitSyntax(x.Body, func(n any) bool {
					if y, ok := n.(*syntax.IndexExpr); ok {
						if _, isRange := y.Index.(*syntax.RangeExpr); isRange && isDerefOfRawPtr(y.X) {
							ck.errorf(y.Pos, "", "implicit autoref creates a reference to the dereference of a raw pointer")
						}
					}
					return true
				})
			case *syntax.ImplItem:
				walkAutoref(x.Items)
			case *syntax.ModItem:
				if x.Items != nil {
					walkAutoref(x.Items)
				}
			}
		}
	}
	walkAutoref(f.Items)

	// 3. `static_mut_refs` (deny-by-default in Edition >= 2024): method call taking `&self`
	//    on a `static mut` item (including one declared via macro expansion, e.g. `Mutex::lock`).
	if ck.in.g.edition >= syntax.Edition2024 && ck.lintLevelDeny("static_mut_refs", true) {
		mutStatics := map[string]bool{}
		for name, st := range idx.statics {
			if st.Mut && ncTypeHasInteriorMut(st.Type) {
				mutStatics[name] = true
			}
		}
		if len(mutStatics) > 0 {
			visitSyntax(f, func(n any) bool {
				if mc, ok := n.(*syntax.MethodCallExpr); ok {
					if pe, ok := mc.Recv.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && mutStatics[pe.Path.Segments[0].Name] {
						ck.errorf(mc.Pos, "", "creating a shared reference to mutable static")
					}
				}
				return true
			})
		}
	}
}

func ncPatPos(p syntax.Pat) syntax.Pos {
	switch x := p.(type) {
	case *syntax.IdentPat:
		return x.Pos
	case *syntax.PathPat:
		if x.Path != nil {
			return x.Path.Pos
		}
	case *syntax.LitPat:
		if x.Lit != nil {
			return x.Lit.ExprPos()
		}
	case *syntax.TuplePat:
		return x.Pos
	case *syntax.TupleStructPat:
		if x.Path != nil {
			return x.Path.Pos
		}
	case *syntax.StructPat:
		if x.Path != nil {
			return x.Path.Pos
		}
	case *syntax.RefPat:
		return x.Pos
	case *syntax.ParenPat:
		return ncPatPos(x.Elem)
	}
	return syntax.Pos{}
}

var ncBuiltinMacros = map[string]bool{
	"concat": true, "stringify": true, "include_str": true, "include_bytes": true,
	"env": true, "option_env": true, "line": true, "file": true, "column": true,
	"module_path": true, "cfg": true, "format_args": true, "assert": true,
	"panic": true, "unreachable": true, "compile_error": true,
}

// ---------------------------------------------------------------------------
// Wave 5: Async `Send` Futures, Trait-Impl Lifetime Mismatch, Dyn Supertrait
//         `'static`, Variance on Trait Matching, Closure Return Lifetimes,
//         GAT `dyn + 'a` vs `'static`, Implied-Bounds Overflow, & Invariant Static.
// ---------------------------------------------------------------------------

func (ck *checker) checkWave5Extra(f *syntax.File, idx *ncCrateIndex) {
	ck.checkAsyncSendExtra(f, idx)
	ck.checkTraitImplLifetimeMismatchExtra(f, idx)
	ck.checkDynSupertraitStaticExtra(f, idx)
	ck.checkVarianceTraitMatchExtra(f, idx)
	ck.checkClosureReturnLifetimeExtra(f, idx)
	ck.checkGATDynStaticExtra(f, idx)
	ck.checkImpliedBoundsOverflowExtra(f, idx)
	ck.checkInvariantStaticBranchExtra(f, idx)
}

// --- 5A. Async `Send` Futures & Capturing `async ||` as `FnMut` ---

func (ck *checker) checkAsyncSendExtra(f *syntax.File, idx *ncCrateIndex) {
	// Index functions by name:
	// - fns whose param i requires `Send` (e.g. `fn spawn<T: Send>(_: T)`, `fn assert_is_send(_: impl Send)`)
	// - fns whose param i requires `FnMut` (for capturing `async ||`)
	// - fns whose param i requires a trait `H` whose blanket impl has `F: FnOnce() -> Fut, Fut: Send`
	// - fns returning non-Send `Box<dyn Trait>` (without `+ Send`)
	// - async fns holding a non-Send raw pointer across `.await`, or awaiting an un-Send RPITIT `T::bar().await`
	fnByName := map[string]*syntax.FnItem{}
	sendParamIdx := map[string]map[int]bool{}
	fnMutParamIdx := map[string]map[int]bool{}
	nonSendRetFn := map[string]bool{}
	unsendAsyncFn := map[string]bool{}
	rpititAsyncAwaitFn := map[string]bool{}
	sendFutureTraits := map[string]bool{}

	// Find traits with `impl<F, Fut> Tr for F where Fut: Send, F: FnOnce() -> Fut`.
	for _, it := range f.Items {
		im, ok := it.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
			continue
		}
		hasFutSend := false
		hasFnOnce := false
		for _, w := range im.Generics.Where {
			for _, b := range w.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 {
					nm := b.Trait.Segments[len(b.Trait.Segments)-1].Name
					if nm == "Send" {
						hasFutSend = true
					}
					if nm == "FnOnce" || nm == "Fn" || nm == "FnMut" {
						hasFnOnce = true
					}
				}
			}
		}
		if hasFutSend && hasFnOnce {
			sendFutureTraits[im.Trait.Segments[len(im.Trait.Segments)-1].Name] = true
		}
	}

	// Find traits with `async fn` methods (RPITIT futures are not `Send` by default).
	asyncTraitMethods := map[string]bool{}
	for _, tr := range idx.traits {
		for _, ti := range tr.Items {
			if fn, ok := ti.(*syntax.FnItem); ok && fn.Sig.Async {
				asyncTraitMethods[tr.Name+"::"+fn.Name] = true
			}
		}
	}

	var indexFns func(items []syntax.Item)
	indexFns = func(items []syntax.Item) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.FnItem:
				fnByName[x.Name] = x
				sendTyParams := map[string]bool{}
				sendFutHandlerParams := map[string]bool{}
				for _, gp := range x.Sig.Generics.Params {
					if gp.Kind == syntax.TypeParam {
						for _, b := range gp.Bounds {
							if b.Trait != nil && len(b.Trait.Segments) > 0 {
								tn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
								if tn == "Send" {
									sendTyParams[gp.Name] = true
								}
								if sendFutureTraits[tn] {
									sendFutHandlerParams[gp.Name] = true
								}
							}
						}
					}
				}
				for _, w := range x.Sig.Generics.Where {
					if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
						for _, b := range w.Bounds {
							if b.Trait != nil && len(b.Trait.Segments) > 0 {
								tn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
								if tn == "Send" {
									sendTyParams[pt.Path.Segments[0].Name] = true
								}
								if sendFutureTraits[tn] {
									sendFutHandlerParams[pt.Path.Segments[0].Name] = true
								}
							}
						}
					}
				}
				for i, p := range x.Sig.Params {
					if ncTypeRequiresSend(p.Type, sendTyParams) {
						if sendParamIdx[x.Name] == nil {
							sendParamIdx[x.Name] = map[int]bool{}
						}
						sendParamIdx[x.Name][i] = true
					}
					if pt, ok := p.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && sendFutHandlerParams[pt.Path.Segments[0].Name] {
						if sendParamIdx[x.Name] == nil {
							sendParamIdx[x.Name] = map[int]bool{}
						}
						sendParamIdx[x.Name][i] = true
					}
					if ncTypeIsFnMutImpl(p.Type) {
						if fnMutParamIdx[x.Name] == nil {
							fnMutParamIdx[x.Name] = map[int]bool{}
						}
						fnMutParamIdx[x.Name][i] = true
					}
				}
				if ncTypeIsNonSendBoxDyn(x.Sig.Ret) {
					nonSendRetFn[x.Name] = true
				}
				if x.Sig.Async && x.Body != nil {
					if ncAsyncBlockHoldsNonSendAcrossAwait(x.Body, nonSendRetFn) {
						unsendAsyncFn[x.Name] = true
					}
					// Check if async fn awaits `T::bar().await` where `T: Foo` and `Foo::bar` is an async fn.
					paramTrait := map[string]string{}
					for _, gp := range x.Sig.Generics.Params {
						if gp.Kind == syntax.TypeParam {
							for _, b := range gp.Bounds {
								if b.Trait != nil && len(b.Trait.Segments) > 0 {
									paramTrait[gp.Name] = b.Trait.Segments[len(b.Trait.Segments)-1].Name
								}
							}
						}
					}
					if len(paramTrait) > 0 {
						visitSyntax(x.Body, func(n any) bool {
							if aw, ok := n.(*syntax.AwaitExpr); ok {
								if ce, ok := aw.X.(*syntax.CallExpr); ok {
									if pe, ok := ce.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 2 {
										if trName := paramTrait[pe.Path.Segments[0].Name]; trName != "" {
											if asyncTraitMethods[trName+"::"+pe.Path.Segments[1].Name] {
												rpititAsyncAwaitFn[x.Name] = true
											}
										}
									}
								}
							}
							return true
						})
					}
				}
				if x.Body != nil {
					for _, st := range x.Body.Stmts {
						if is, ok := st.(*syntax.ItemStmt); ok {
							indexFns([]syntax.Item{is.Item})
						}
					}
				}
			case *syntax.ImplItem:
				indexFns(x.Items)
			case *syntax.ModItem:
				if x.Items != nil {
					indexFns(x.Items)
				}
			}
		}
	}
	indexFns(f.Items)

	checkAsyncBlockSend := func(blk *syntax.BlockExpr, fn *syntax.FnItem, errPos syntax.Pos) {
		if blk == nil || !blk.Async {
			return
		}
		// 1. Holds non-Send local across `.await`.
		if ncAsyncBlockHoldsNonSendAcrossAwait(blk, nonSendRetFn) {
			ck.errorf(errPos, "", "future cannot be sent between threads safely")
			return
		}
		// 2. Captures a generic param `U` without `Send`, or `&T` where `T` has `Send` but NOT `Sync`.
		if fn != nil {
			tpSend := map[string]bool{}
			tpSync := map[string]bool{}
			tyParams := map[string]bool{}
			for _, gp := range fn.Sig.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					tyParams[gp.Name] = true
					for _, b := range gp.Bounds {
						if b.Trait != nil && len(b.Trait.Segments) > 0 {
							switch b.Trait.Segments[len(b.Trait.Segments)-1].Name {
							case "Send":
								tpSend[gp.Name] = true
							case "Sync":
								tpSync[gp.Name] = true
							}
						}
					}
				}
			}
			for _, w := range fn.Sig.Generics.Where {
				if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
					for _, b := range w.Bounds {
						if b.Trait != nil && len(b.Trait.Segments) > 0 {
							switch b.Trait.Segments[len(b.Trait.Segments)-1].Name {
							case "Send":
								tpSend[pt.Path.Segments[0].Name] = true
							case "Sync":
								tpSync[pt.Path.Segments[0].Name] = true
							}
						}
					}
				}
			}
			// Map param name -> whether param itself is NOT Send.
			nonSendParam := map[string]bool{}
			for _, p := range fn.Sig.Params {
				id, ok := p.Pat.(*syntax.IdentPat)
				if !ok || p.Type == nil {
					continue
				}
				switch pt := p.Type.(type) {
				case *syntax.PathType:
					if pt.Path != nil && len(pt.Path.Segments) == 1 {
						tn := pt.Path.Segments[0].Name
						if tyParams[tn] && !tpSend[tn] {
							nonSendParam[id.Name] = true
						}
					}
				case *syntax.RefType:
					if !pt.Mut {
						if inner, ok := pt.Elem.(*syntax.PathType); ok && inner.Path != nil && len(inner.Path.Segments) == 1 {
							tn := inner.Path.Segments[0].Name
							if tyParams[tn] && !tpSync[tn] {
								nonSendParam[id.Name] = true
							}
						}
					}
				}
			}
			if len(nonSendParam) > 0 {
				captured := false
				visitSyntax(blk, func(n any) bool {
					if captured {
						return false
					}
					if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && nonSendParam[pe.Path.Segments[0].Name] {
						captured = true
						return false
					}
					return true
				})
				if captured {
					ck.errorf(errPos, "", "future cannot be sent between threads safely")
				}
			}
		}
	}

	checkFn := func(fn *syntax.FnItem) {
		if fn.Body == nil {
			return
		}
		// Track local variables bound to `async { ... }` blocks and mutable locals.
		asyncLocals := map[string]*syntax.BlockExpr{}
		outerLocals := map[string]bool{}
		visitSyntax(fn.Body, func(n any) bool {
			if ls, ok := n.(*syntax.LetStmt); ok {
				if id, ok := ls.Pat.(*syntax.IdentPat); ok {
					outerLocals[id.Name] = true
					if blk, ok := ls.Init.(*syntax.BlockExpr); ok && blk.Async {
						asyncLocals[id.Name] = blk
					}
					// `let _: Box<dyn Send> = Box::new(fut);`
					if ls.Type != nil && ncTypeIsBoxDynSend(ls.Type) {
						if ce, ok := ls.Init.(*syntax.CallExpr); ok && len(ce.Args) == 1 && ncIsBoxNewOrPin(ce) {
							if blk, ok := ce.Args[0].(*syntax.BlockExpr); ok && blk.Async {
								checkAsyncBlockSend(blk, fn, ce.Pos)
							} else if pe, ok := ce.Args[0].(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
								if blk := asyncLocals[pe.Path.Segments[0].Name]; blk != nil {
									checkAsyncBlockSend(blk, fn, ce.Pos)
								}
							}
						}
					}
				}
			}
			return true
		})

		// Check function return type requiring `+ Send` (`impl Future + Send`, `Box<dyn Send>`, `Pin<Box<dyn Future + Send>>`).
		if fn.Sig.Ret != nil && ncRetRequiresSend(fn.Sig.Ret) {
			if len(fn.Body.Stmts) > 0 {
				if es, ok := fn.Body.Stmts[len(fn.Body.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
					switch tail := es.Expr.(type) {
					case *syntax.BlockExpr:
						if tail.Async {
							checkAsyncBlockSend(tail, fn, typePos(fn.Sig.Ret))
						}
					case *syntax.CallExpr:
						if len(tail.Args) == 1 && ncIsBoxNewOrPin(tail) {
							if blk, ok := tail.Args[0].(*syntax.BlockExpr); ok && blk.Async {
								checkAsyncBlockSend(blk, fn, tail.Pos)
							}
						}
					}
				}
			}
		}

		// Check calls to `spawn(async { ... })`, `assert_is_send(test::<T>())`, `require_handler(handler)`, `needs_fn(async || { ... })`.
		visitSyntax(fn.Body, func(n any) bool {
			ce, ok := n.(*syntax.CallExpr)
			if !ok {
				return true
			}
			pe, ok := ce.Fn.(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
				return true
			}
			callee := pe.Path.Segments[len(pe.Path.Segments)-1].Name
			for i, arg := range ce.Args {
				if sendParamIdx[callee][i] {
					switch a := arg.(type) {
					case *syntax.BlockExpr:
						if a.Async {
							checkAsyncBlockSend(a, fn, a.Pos)
						}
					case *syntax.PathExpr:
						if a.Path != nil && len(a.Path.Segments) == 1 {
							nm := a.Path.Segments[0].Name
							if unsendAsyncFn[nm] {
								ck.errorf(a.Pos, "", "future cannot be sent between threads safely")
							}
						}
					case *syntax.CallExpr:
						if ape, ok := a.Fn.(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
							nm := ape.Path.Segments[0].Name
							if unsendAsyncFn[nm] || rpititAsyncAwaitFn[nm] {
								ck.errorf(a.Pos, "", "future cannot be sent between threads safely")
							}
						}
					}
				}
				if fnMutParamIdx[callee][i] {
					if cl, ok := arg.(*syntax.ClosureExpr); ok && cl.Async {
						// Check if async closure mutates or captures an outer local variable.
						capturesOuter := false
						visitSyntax(cl.Body, func(cn any) bool {
							if capturesOuter {
								return false
							}
							if ae, ok := cn.(*syntax.AssignExpr); ok {
								if lpe, ok := ae.L.(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 && outerLocals[lpe.Path.Segments[0].Name] {
									capturesOuter = true
									return false
								}
							}
							return true
						})
						if capturesOuter {
							ck.errorf(cl.Pos, "", "async closure does not implement `FnMut` because it captures state from its environment")
						}
					}
				}
			}
			return true
		})
	}

	var walkItems func(items []syntax.Item)
	walkItems = func(items []syntax.Item) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.FnItem:
				checkFn(x)
				if x.Body != nil {
					for _, st := range x.Body.Stmts {
						if is, ok := st.(*syntax.ItemStmt); ok {
							walkItems([]syntax.Item{is.Item})
						}
					}
				}
			case *syntax.ImplItem:
				walkItems(x.Items)
			case *syntax.ModItem:
				if x.Items != nil {
					walkItems(x.Items)
				}
			}
		}
	}
	walkItems(f.Items)
}

func ncTypeRequiresSend(t syntax.Type, sendTyParams map[string]bool) bool {
	switch x := t.(type) {
	case *syntax.PathType:
		if x.Path != nil && len(x.Path.Segments) == 1 {
			return sendTyParams[x.Path.Segments[0].Name]
		}
	case *syntax.ImplTraitType:
		for _, b := range x.Bounds {
			if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Send" {
				return true
			}
		}
	}
	return false
}

func ncTypeIsFnMutImpl(t syntax.Type) bool {
	it, ok := t.(*syntax.ImplTraitType)
	if !ok {
		return false
	}
	for _, b := range it.Bounds {
		if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "FnMut" {
			return true
		}
	}
	return false
}

func ncTypeIsNonSendBoxDyn(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Box" || last.Args == nil || len(last.Args.Args) == 0 {
		return false
	}
	dt, ok := last.Args.Args[0].Type.(*syntax.DynTraitType)
	if !ok {
		return false
	}
	for _, b := range dt.Bounds {
		if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Send" {
			return false
		}
	}
	return true
}

func ncTypeIsBoxDynSend(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Box" || last.Args == nil || len(last.Args.Args) == 0 {
		return false
	}
	dt, ok := last.Args.Args[0].Type.(*syntax.DynTraitType)
	if !ok {
		return false
	}
	for _, b := range dt.Bounds {
		if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Send" {
			return true
		}
	}
	return false
}

func ncRetRequiresSend(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.ImplTraitType:
			for _, b := range x.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Send" {
					found = true
					return false
				}
			}
		case *syntax.DynTraitType:
			for _, b := range x.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Send" {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func ncIsBoxNewOrPin(ce *syntax.CallExpr) bool {
	pe, ok := ce.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
		return false
	}
	n := len(pe.Path.Segments)
	return pe.Path.Segments[n-2].Name == "Box" && (pe.Path.Segments[n-1].Name == "new" || pe.Path.Segments[n-1].Name == "pin")
}

func ncAsyncBlockHoldsNonSendAcrossAwait(blk *syntax.BlockExpr, nonSendRetFn map[string]bool) bool {
	if blk == nil || len(blk.Stmts) < 2 {
		return false
	}
	isNonSendInit := func(e syntax.Expr) bool {
		if e == nil {
			return false
		}
		switch x := e.(type) {
		case *syntax.CastExpr:
			_, isPtr := x.Type.(*syntax.PtrType)
			return isPtr
		case *syntax.CallExpr:
			if pe, ok := x.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
				nm := pe.Path.Segments[len(pe.Path.Segments)-1].Name
				if nm == "null" || nm == "null_mut" || nonSendRetFn[nm] {
					return true
				}
			}
		}
		return false
	}
	// Check if a non-Send local is declared before an `.await` statement and either
	// named `_x` (dropped at end of block, after `.await`!) or used after `.await` or borrowed before `.await`.
	nonSendLive := map[string]bool{}
	seenAwait := false
	for _, st := range blk.Stmts {
		hasAwait := false
		visitSyntax(st, func(n any) bool {
			if _, ok := n.(*syntax.AwaitExpr); ok {
				hasAwait = true
				return false
			}
			return true
		})
		if hasAwait {
			// Any `_x` (with Drop, like `Box<dyn Trait>`) or previously-referenced local live across this await makes the future !Send.
			for nm, liveAcross := range nonSendLive {
				if liveAcross {
					return true
				}
				_ = nm
			}
			seenAwait = true
			continue
		}
		if ls, ok := st.(*syntax.LetStmt); ok {
			if id, ok := ls.Pat.(*syntax.IdentPat); ok && id.Name != "_" && isNonSendInit(ls.Init) {
				// If it's a Box<dyn Trait> (has Drop!), even `let _x = foo(); await;` keeps `_x` alive across await!
				hasDrop := false
				if ce, ok := ls.Init.(*syntax.CallExpr); ok {
					if pe, ok := ce.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 && nonSendRetFn[pe.Path.Segments[len(pe.Path.Segments)-1].Name] {
						hasDrop = true
					}
				}
				nonSendLive[id.Name] = hasDrop
			}
		}
		// If a non-Send raw ptr is referenced via `&non_send` before await or used after await, it lives across await!
		visitSyntax(st, func(n any) bool {
			if re, ok := n.(*syntax.RefExpr); ok {
				if pe, ok := re.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					if _, exists := nonSendLive[pe.Path.Segments[0].Name]; exists {
						nonSendLive[pe.Path.Segments[0].Name] = true
					}
				}
			}
			if seenAwait {
				if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					if _, exists := nonSendLive[pe.Path.Segments[0].Name]; exists {
						nonSendLive[pe.Path.Segments[0].Name] = true
					}
				}
			}
			return true
		})
		if seenAwait {
			for _, live := range nonSendLive {
				if live {
					return true
				}
			}
		}
	}
	return false
}

// --- 5B. Trait-Impl Method Lifetime Signature Mismatch ---

func (ck *checker) checkTraitImplLifetimeMismatchExtra(f *syntax.File, idx *ncCrateIndex) {
	// Map struct/enum name -> number of lifetime params (for elided lifetimes like `Re` -> `Re<'_>`).
	ltArity := map[string]int{}
	for name, st := range idx.structs {
		if n := len(ncGenericParamNames(&st.Generics, syntax.LifetimeParam)); n > 0 {
			ltArity[name] = n
		}
	}
	for name, en := range idx.enums {
		if n := len(ncGenericParamNames(&en.Generics, syntax.LifetimeParam)); n > 0 {
			ltArity[name] = n
		}
	}

	// Collect ordered list of input lifetime slots for a method signature:
	// each anonymous/elided lifetime gets a unique fresh tag `"#1"`, `"#2"`, ...
	// while explicit named lifetimes keep their name `"'a"`.
	collectInputLtSlots := func(sig *syntax.FnSig) []string {
		var slots []string
		fresh := 0
		newFresh := func() string {
			fresh++
			return "#" + ncUintStr(uint64(fresh))
		}
		var walkTy func(t syntax.Type)
		walkTy = func(t syntax.Type) {
			if t == nil {
				return
			}
			switch x := t.(type) {
			case *syntax.RefType:
				if x.Lifetime == "" || x.Lifetime == "'_" {
					slots = append(slots, newFresh())
				} else {
					slots = append(slots, x.Lifetime)
				}
				walkTy(x.Elem)
			case *syntax.PtrType:
				walkTy(x.Elem)
			case *syntax.SliceType:
				walkTy(x.Elem)
			case *syntax.ArrayType:
				walkTy(x.Elem)
			case *syntax.ParenType:
				walkTy(x.Elem)
			case *syntax.TupleType:
				for _, e := range x.Elems {
					walkTy(e)
				}
			case *syntax.PathType:
				if x.Path != nil && len(x.Path.Segments) > 0 {
					last := x.Path.Segments[len(x.Path.Segments)-1]
					explicitLts := 0
					if last.Args != nil {
						for _, a := range last.Args.Args {
							if a.Lifetime != "" {
								explicitLts++
								if a.Lifetime == "'_" {
									slots = append(slots, newFresh())
								} else {
									slots = append(slots, a.Lifetime)
								}
							}
							if a.Type != nil {
								walkTy(a.Type)
							}
						}
					}
					if arity := ltArity[last.Name]; arity > explicitLts {
						for k := explicitLts; k < arity; k++ {
							slots = append(slots, newFresh())
						}
					}
				}
			}
		}
		if sig.SelfParam != nil && sig.SelfParam.Ref {
			if sig.SelfParam.Lifetime == "" || sig.SelfParam.Lifetime == "'_" {
				slots = append(slots, newFresh())
			} else {
				slots = append(slots, sig.SelfParam.Lifetime)
			}
		}
		for _, p := range sig.Params {
			walkTy(p.Type)
		}
		return slots
	}

	checkImpl := func(im *syntax.ImplItem, tr *syntax.TraitItem) {
		traitMethods := map[string]*syntax.FnItem{}
		for _, ti := range tr.Items {
			if fn, ok := ti.(*syntax.FnItem); ok {
				traitMethods[fn.Name] = fn
			}
		}
		// Check if impl header supplies an anonymous `&T` for a trait type param `To`:
		// e.g. `impl HaveRelationship<&ProofReader> for Article` where `fn get_relation(&self) -> To`.
		traitTyParamIsElidedRef := map[string]bool{}
		if im.Trait != nil && len(im.Trait.Segments) > 0 {
			last := im.Trait.Segments[len(im.Trait.Segments)-1]
			if last.Args != nil {
				var tyParams []string
				for _, gp := range tr.Generics.Params {
					if gp.Kind == syntax.TypeParam {
						tyParams = append(tyParams, gp.Name)
					}
				}
				ti := 0
				for _, a := range last.Args.Args {
					if a.Lifetime != "" || a.AssocName != "" {
						continue
					}
					if ti < len(tyParams) {
						if rt, ok := a.Type.(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
							traitTyParamIsElidedRef[tyParams[ti]] = true
						}
					}
					ti++
				}
			}
		}

		for _, ii := range im.Items {
			m, ok := ii.(*syntax.FnItem)
			if !ok {
				continue
			}
			tm := traitMethods[m.Name]
			if tm == nil {
				continue
			}
			// (a) Impl merges two distinct input lifetime slots of the trait method into one
			//     non-'static lifetime parameter.
			trSlots := collectInputLtSlots(&tm.Sig)
			imSlots := collectInputLtSlots(&m.Sig)
			if len(trSlots) == len(imSlots) && len(trSlots) >= 2 {
				merged := false
				for i := 0; i < len(trSlots) && !merged; i++ {
					for j := i + 1; j < len(trSlots); j++ {
						if trSlots[i] != trSlots[j] && imSlots[i] == imSlots[j] && imSlots[i] != "'static" {
							merged = true
							break
						}
					}
				}
				if merged {
					ck.errorf(m.Pos, "", "`impl` item signature doesn't match `trait` item signature")
					continue
				}
			}
			// (b) Trait returns `Box<dyn Tr<...>>` (implicit `'static`), impl returns `Box<dyn Tr<...> + '_>`.
			if ncIsBoxDynImplicitStatic(tm.Sig.Ret) && ncIsBoxDynNonStatic(m.Sig.Ret) {
				ck.errorf(typePos(m.Sig.Ret), "", "`impl` item signature doesn't match `trait` item signature")
				continue
			}
			// (c) Trait returns bare type param `To` substituted with elided `&ProofReader` in impl header,
			//     while impl method has `&self` and returns elided `&ProofReader` (tied to `&self`!).
			if m.Sig.SelfParam != nil && m.Sig.SelfParam.Ref && tm.Sig.Ret != nil && m.Sig.Ret != nil {
				if tpt, ok := tm.Sig.Ret.(*syntax.PathType); ok && tpt.Path != nil && len(tpt.Path.Segments) == 1 && traitTyParamIsElidedRef[tpt.Path.Segments[0].Name] {
					if mrt, ok := m.Sig.Ret.(*syntax.RefType); ok && (mrt.Lifetime == "" || mrt.Lifetime == "'_") {
						ck.errorf(m.Pos, "", "`impl` item signature doesn't match `trait` item signature")
					}
				}
			}
		}
	}

	var walkItems func(items []syntax.Item, localTraits map[string]*syntax.TraitItem)
	walkItems = func(items []syntax.Item, localTraits map[string]*syntax.TraitItem) {
		curTraits := map[string]*syntax.TraitItem{}
		for k, v := range localTraits {
			curTraits[k] = v
		}
		for _, it := range items {
			if tr, ok := it.(*syntax.TraitItem); ok {
				curTraits[tr.Name] = tr
			}
		}
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.ImplItem:
				if x.Trait != nil && len(x.Trait.Segments) > 0 {
					tname := x.Trait.Segments[len(x.Trait.Segments)-1].Name
					if tr := curTraits[tname]; tr != nil {
						checkImpl(x, tr)
					} else if tr := idx.traits[tname]; tr != nil {
						checkImpl(x, tr)
					}
				}
			case *syntax.ModItem:
				if x.Items != nil {
					walkItems(x.Items, curTraits)
				}
			}
		}
	}
	walkItems(f.Items, nil)
}

func ncIsBoxDynImplicitStatic(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Box" || last.Args == nil || len(last.Args.Args) == 0 {
		return false
	}
	dt, ok := last.Args.Args[0].Type.(*syntax.DynTraitType)
	if !ok {
		return false
	}
	for _, b := range dt.Bounds {
		if b.Lifetime != "" && b.Lifetime != "'static" {
			return false
		}
	}
	return true
}

func ncIsBoxDynNonStatic(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Box" || last.Args == nil || len(last.Args.Args) == 0 {
		return false
	}
	dt, ok := last.Args.Args[0].Type.(*syntax.DynTraitType)
	if !ok {
		return false
	}
	for _, b := range dt.Bounds {
		if b.Lifetime != "" && b.Lifetime != "'static" && b.Lifetime != "use" {
			return true
		}
	}
	return false
}

// --- 5C. `dyn Trait<...>` with transitive `: 'static` supertrait ---

func (ck *checker) checkDynSupertraitStaticExtra(f *syntax.File, idx *ncCrateIndex) {
	// Determine which traits transitively require `'static`.
	traitRequiresStatic := map[string]bool{}
	var checkStatic func(name string, depth int) bool
	checkStatic = func(name string, depth int) bool {
		if v, ok := traitRequiresStatic[name]; ok {
			return v
		}
		if depth > 8 {
			return false
		}
		tr := idx.traits[name]
		if tr == nil {
			return false
		}
		for _, b := range tr.Supertraits {
			if b.Lifetime == "'static" {
				traitRequiresStatic[name] = true
				return true
			}
			if b.Trait != nil && len(b.Trait.Segments) > 0 {
				if checkStatic(b.Trait.Segments[len(b.Trait.Segments)-1].Name, depth+1) {
					traitRequiresStatic[name] = true
					return true
				}
			}
		}
		traitRequiresStatic[name] = false
		return false
	}
	for name := range idx.traits {
		checkStatic(name, 0)
	}

	// Collect which fn type params have a bound on a `: 'static`-supertrait trait.
	fnParamBoundedByStaticTrait := map[string]map[int]string{}
	for _, it := range f.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok {
			continue
		}
		tyParamIdx := map[string]int{}
		ti := 0
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyParamIdx[gp.Name] = ti
				for _, b := range gp.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 {
						tn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
						if traitRequiresStatic[tn] {
							if fnParamBoundedByStaticTrait[fn.Name] == nil {
								fnParamBoundedByStaticTrait[fn.Name] = map[int]string{}
							}
							fnParamBoundedByStaticTrait[fn.Name][ti] = tn
						}
					}
				}
				ti++
			}
		}
		for _, w := range fn.Sig.Generics.Where {
			if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
				if pi, ok := tyParamIdx[pt.Path.Segments[0].Name]; ok {
					for _, b := range w.Bounds {
						if b.Trait != nil && len(b.Trait.Segments) > 0 {
							tn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
							if traitRequiresStatic[tn] {
								if fnParamBoundedByStaticTrait[fn.Name] == nil {
									fnParamBoundedByStaticTrait[fn.Name] = map[int]string{}
								}
								fnParamBoundedByStaticTrait[fn.Name][pi] = tn
							}
						}
					}
				}
			}
		}
	}

	if len(fnParamBoundedByStaticTrait) == 0 {
		return
	}
	for _, it := range f.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			continue
		}
		staticLts := map[string]bool{"'static": true}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				for _, b := range gp.Bounds {
					if b.Lifetime == "'static" {
						staticLts[gp.Name] = true
					}
				}
			}
		}
		visitSyntax(fn.Body, func(n any) bool {
			ce, ok := n.(*syntax.CallExpr)
			if !ok {
				return true
			}
			pe, ok := ce.Fn.(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
				return true
			}
			last := pe.Path.Segments[len(pe.Path.Segments)-1]
			bounded := fnParamBoundedByStaticTrait[last.Name]
			if len(bounded) == 0 || last.Args == nil {
				return true
			}
			ti := 0
			for _, a := range last.Args.Args {
				if a.Lifetime != "" || a.AssocName != "" {
					continue
				}
				if bounded[ti] != "" && a.Type != nil {
					if dt, ok := a.Type.(*syntax.DynTraitType); ok {
						lts := ncCollectFreeLifetimesInType(dt, nil)
						for _, lt := range lts {
							if !staticLts[lt] {
								ck.errorf(ce.Pos, "", "lifetime may not live long enough")
								return true
							}
						}
					}
				}
				ti++
			}
			return true
		})
	}
}

// --- 5D. Variance on Trait Self/Arg Matching (`variance-*-trait-match.rs`) ---

func (ck *checker) checkVarianceTraitMatchExtra(f *syntax.File, idx *ncCrateIndex) {
	// Only consider traits that have NO `impl` blocks in the crate (so the ONLY way
	// a bound `SelfTy: Tr<Args...>` can be satisfied is from the caller's `where` bounds).
	hasImpl := map[string]bool{}
	for _, it := range f.Items {
		if im, ok := it.(*syntax.ImplItem); ok && im.Trait != nil && len(im.Trait.Segments) > 0 {
			hasImpl[im.Trait.Segments[len(im.Trait.Segments)-1].Name] = true
		}
	}

	// Record each fn's type param list and `where` trait bounds `Param: Tr<Args...>`.
	type fnTraitReq struct {
		tyParams []string
		selfTy   syntax.Type
		trait    *syntax.Path
	}
	fnReqs := map[string][]fnTraitReq{}
	for _, it := range f.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok {
			continue
		}
		var tps []string
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tps = append(tps, gp.Name)
			}
		}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				for _, b := range gp.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) == 1 && idx.traits[b.Trait.Segments[0].Name] != nil && !hasImpl[b.Trait.Segments[0].Name] {
						pTy := &syntax.PathType{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: gp.Name}}}}
						fnReqs[fn.Name] = append(fnReqs[fn.Name], fnTraitReq{tyParams: tps, selfTy: pTy, trait: b.Trait})
					}
				}
			}
		}
		for _, w := range fn.Sig.Generics.Where {
			if w.Type == nil {
				continue
			}
			for _, b := range w.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) == 1 && idx.traits[b.Trait.Segments[0].Name] != nil && !hasImpl[b.Trait.Segments[0].Name] {
					fnReqs[fn.Name] = append(fnReqs[fn.Name], fnTraitReq{tyParams: tps, selfTy: w.Type, trait: b.Trait})
				}
			}
		}
	}
	if len(fnReqs) == 0 {
		return
	}

	// Render a type into `(skeletonWithoutLifetimes, orderedLifetimes)` after substituting type params.
	var renderTy func(t syntax.Type, sub map[string]syntax.Type, lts *[]string) string
	renderTy = func(t syntax.Type, sub map[string]syntax.Type, lts *[]string) string {
		if t == nil {
			return ""
		}
		switch x := t.(type) {
		case *syntax.RefType:
			*lts = append(*lts, x.Lifetime)
			m := "&"
			if x.Mut {
				m = "&mut "
			}
			return m + renderTy(x.Elem, sub, lts)
		case *syntax.PathType:
			if x.Path != nil && len(x.Path.Segments) == 1 && x.Path.QSelf == nil {
				nm := x.Path.Segments[0].Name
				if rep := sub[nm]; rep != nil {
					return renderTy(rep, nil, lts)
				}
				return nm
			}
		}
		return "?"
	}
	renderBound := func(selfTy syntax.Type, tr *syntax.Path, sub map[string]syntax.Type) (skel string, lts []string) {
		s := renderTy(selfTy, sub, &lts) + ":" + tr.Segments[0].Name
		if tr.Segments[0].Args != nil {
			s += "<"
			for _, a := range tr.Segments[0].Args.Args {
				if a.Type != nil {
					s += renderTy(a.Type, sub, &lts) + ","
				}
			}
			s += ">"
		}
		return s, lts
	}

	for _, it := range f.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok || fn.Body == nil || len(fn.Sig.Generics.Where) == 0 {
			continue
		}
		// Collect caller's lifetime equivalence (`'a: 'b && 'b: 'a`) and caller's trait bounds.
		outlives := map[string]map[string]bool{}
		addOut := func(a, b string) {
			if outlives[a] == nil {
				outlives[a] = map[string]bool{}
			}
			outlives[a][b] = true
		}
		type callerBound struct {
			skel string
			lts  []string
		}
		var cbounds []callerBound
		for _, w := range fn.Sig.Generics.Where {
			if w.Lifetime != "" {
				for _, b := range w.Bounds {
					if b.Lifetime != "" {
						addOut(w.Lifetime, b.Lifetime)
					}
				}
			}
			if w.Type != nil {
				for _, b := range w.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) == 1 && idx.traits[b.Trait.Segments[0].Name] != nil && !hasImpl[b.Trait.Segments[0].Name] {
						sk, lts := renderBound(w.Type, b.Trait, nil)
						cbounds = append(cbounds, callerBound{skel: sk, lts: lts})
					}
				}
			}
		}
		if len(cbounds) == 0 {
			continue
		}
		visitSyntax(fn.Body, func(n any) bool {
			ce, ok := n.(*syntax.CallExpr)
			if !ok {
				return true
			}
			pe, ok := ce.Fn.(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 {
				return true
			}
			seg := pe.Path.Segments[0]
			reqs := fnReqs[seg.Name]
			if len(reqs) == 0 || seg.Args == nil {
				return true
			}
			var argTys []syntax.Type
			for _, a := range seg.Args.Args {
				if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
					argTys = append(argTys, a.Type)
				}
			}
			for _, req := range reqs {
				if len(argTys) != len(req.tyParams) {
					continue
				}
				sub := map[string]syntax.Type{}
				for i, tp := range req.tyParams {
					sub[tp] = argTys[i]
				}
				wantSkel, wantLts := renderBound(req.selfTy, req.trait, sub)
				if len(wantLts) == 0 {
					continue
				}
				matchedExact := false
				matchedDiffLt := false
				for _, cb := range cbounds {
					if cb.skel != wantSkel || len(cb.lts) != len(wantLts) {
						continue
					}
					allEq := true
					for i := range wantLts {
						a, b := cb.lts[i], wantLts[i]
						if a != b && !(outlives[a][b] && outlives[b][a]) {
							allEq = false
							break
						}
					}
					if allEq {
						matchedExact = true
						break
					}
					matchedDiffLt = true
				}
				if !matchedExact && matchedDiffLt {
					ck.errorf(ce.Pos, "", "lifetime may not live long enough")
					return true
				}
			}
			return true
		})
	}
}

// --- 5E. Closure Return Lifetime Mismatch ---

func (ck *checker) checkClosureReturnLifetimeExtra(f *syntax.File, idx *ncCrateIndex) {
	// Index functions expecting a closure parameter `Fn`/`FnMut`/`FnOnce`:
	// record (a) param index, (b) whether return type requires a specific param's lifetime
	// while another param has a distinct lifetime, and (c) whether `for<'a> FnOnce(&'a T) -> R`
	// has a free return type param `R` outside `for<'a>`.
	type fnClosureSpec struct {
		argIdx       int
		paramLts     []map[string]bool // lifetimes in each closure param
		retLts       map[string]bool   // lifetimes in closure return type
		retFreeParam bool              // return type is a free generic type param outside `for<'a>`
		hasHrtbInput bool
	}
	specs := map[string][]fnClosureSpec{}

	extractFnBound := func(b syntax.Bound, fnTyParams map[string]bool) *fnClosureSpec {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			return nil
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Name != "Fn" && last.Name != "FnMut" && last.Name != "FnOnce" {
			return nil
		}
		if last.Args == nil || !last.Args.Paren || last.Args.Output == nil {
			return nil
		}
		sp := &fnClosureSpec{retLts: map[string]bool{}}
		hrtb := map[string]bool{}
		for _, fl := range b.ForLifetimes {
			hrtb[fl] = true
		}
		fresh := 0
		for _, inTy := range last.Args.Inputs {
			m := map[string]bool{}
			for _, lt := range ncCollectFreeLifetimesInType(inTy, nil) {
				m[lt] = true
				if hrtb[lt] {
					sp.hasHrtbInput = true
				}
			}
			if ncTypeHasElidedLifetime(inTy) {
				fresh++
				m["#e"+ncUintStr(uint64(fresh))] = true
				sp.hasHrtbInput = true
			}
			sp.paramLts = append(sp.paramLts, m)
		}
		for _, lt := range ncCollectFreeLifetimesInType(last.Args.Output, nil) {
			sp.retLts[lt] = true
		}
		if pt, ok := last.Args.Output.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && fnTyParams[pt.Path.Segments[0].Name] {
			sp.retFreeParam = true
		}
		return sp
	}

	for _, it := range f.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok {
			continue
		}
		tyParams := map[string]bool{}
		paramBounds := map[string][]syntax.Bound{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyParams[gp.Name] = true
				paramBounds[gp.Name] = append(paramBounds[gp.Name], gp.Bounds...)
			}
		}
		for _, w := range fn.Sig.Generics.Where {
			if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
				paramBounds[pt.Path.Segments[0].Name] = append(paramBounds[pt.Path.Segments[0].Name], w.Bounds...)
			}
		}
		for i, p := range fn.Sig.Params {
			switch pt := p.Type.(type) {
			case *syntax.ImplTraitType:
				for _, b := range pt.Bounds {
					if sp := extractFnBound(b, tyParams); sp != nil {
						sp.argIdx = i
						specs[fn.Name] = append(specs[fn.Name], *sp)
					}
				}
			case *syntax.PathType:
				if pt.Path != nil && len(pt.Path.Segments) == 1 {
					for _, b := range paramBounds[pt.Path.Segments[0].Name] {
						if sp := extractFnBound(b, tyParams); sp != nil {
							sp.argIdx = i
							specs[fn.Name] = append(specs[fn.Name], *sp)
						}
					}
				}
			}
		}
	}

	// Helper: collect simple returned variable names from a closure body (direct ident or if/else branches).
	var collectReturnedIdents func(e syntax.Expr, out *[]string)
	collectReturnedIdents = func(e syntax.Expr, out *[]string) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *syntax.PathExpr:
			if x.Path != nil && len(x.Path.Segments) == 1 {
				*out = append(*out, x.Path.Segments[0].Name)
			}
		case *syntax.ParenExpr:
			collectReturnedIdents(x.X, out)
		case *syntax.BlockExpr:
			if len(x.Stmts) > 0 {
				if es, ok := x.Stmts[len(x.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
					collectReturnedIdents(es.Expr, out)
				}
			}
		case *syntax.IfExpr:
			collectReturnedIdents(x.Then, out)
			collectReturnedIdents(x.Else, out)
		}
	}

	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.CallExpr:
			pe, ok := x.Fn.(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
				return true
			}
			sps := specs[pe.Path.Segments[len(pe.Path.Segments)-1].Name]
			for _, sp := range sps {
				if sp.argIdx >= len(x.Args) {
					continue
				}
				cl, ok := x.Args[sp.argIdx].(*syntax.ClosureExpr)
				if !ok {
					continue
				}
				var rets []string
				collectReturnedIdents(cl.Body, &rets)
				if len(rets) == 0 {
					continue
				}
				// Map closure param ident name -> param index.
				paramIdx := map[string]int{}
				for pi, cp := range cl.Params {
					if id, ok := cp.Pat.(*syntax.IdentPat); ok {
						paramIdx[id.Name] = pi
					}
				}
				for _, rname := range rets {
					pi, ok := paramIdx[rname]
					if !ok || pi >= len(sp.paramLts) {
						continue
					}
					// Case (b): `for<'a> FnOnce(&'a T) -> R` returning `&'a` param `o`.
					if sp.retFreeParam && sp.hasHrtbInput && len(sp.paramLts[pi]) > 0 {
						ck.errorf(cl.Body.ExprPos(), "", "lifetime may not live long enough")
						return true
					}
					// Case (a): return requires `'b`, param `pi` has a distinct lifetime not in `sp.retLts`.
					if len(sp.retLts) > 0 && len(sp.paramLts[pi]) > 0 {
						hasMismatch := false
						for plt := range sp.paramLts[pi] {
							if !sp.retLts[plt] {
								hasMismatch = true
								break
							}
						}
						if hasMismatch {
							ck.errorf(cl.Body.ExprPos(), "", "lifetime may not live long enough")
							return true
						}
					}
				}
			}
		case *syntax.MethodCallExpr:
			// `.max_by_key(|(_, v)| v)` / `.min_by_key(|(_, v)| v)` returning a borrowed binding!
			// Skip borrowing iterators (`.iter()`, `.iter_mut()`, `.values()`, etc.) whose
			// `Item` is already a reference `&'a T` (not the HRTB `&Self::Item` borrow).
			if (x.Method == "max_by_key" || x.Method == "min_by_key") && len(x.Args) == 1 {
				if rmc, ok := x.Recv.(*syntax.MethodCallExpr); ok {
					switch rmc.Method {
					case "iter", "iter_mut", "keys", "values", "values_mut", "lines", "split", "rsplit":
						return true
					}
				}
				cl, ok := x.Args[0].(*syntax.ClosureExpr)
				if !ok || len(cl.Params) != 1 {
					return true
				}
				// Collect bindings NOT behind a `&` pattern (which copies/dereferences).
				borrowedBinds := map[string]bool{}
				var collectNonDeref func(p syntax.Pat)
				collectNonDeref = func(p syntax.Pat) {
					switch y := p.(type) {
					case *syntax.IdentPat:
						if y.Name != "" && y.Name != "_" {
							borrowedBinds[y.Name] = true
						}
					case *syntax.TuplePat:
						for _, e := range y.Elems {
							collectNonDeref(e)
						}
					case *syntax.RefPat:
						// `&v` copies/derefs out of the reference, so stop!
					}
				}
				collectNonDeref(cl.Params[0].Pat)
				if len(borrowedBinds) > 0 {
					if rpe, ok := cl.Body.(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 && borrowedBinds[rpe.Path.Segments[0].Name] {
						ck.errorf(cl.Body.ExprPos(), "", "lifetime may not live long enough")
					}
				}
			}
		}
		return true
	})
}

// --- 5F. GAT `Box<dyn A + 'a>` vs `impl Tr for Box<dyn A>` (implicit `'static`) ---

func (ck *checker) checkGATDynStaticExtra(f *syntax.File, idx *ncCrateIndex) {
	// For each trait `Tr`, check if it has an impl for `Box<dyn A>` (or tuple thereof)
	// with ONLY implicit/explicit `'static` object lifetime (and NO impl with a generic `'a` / `'_`).
	hasStaticBoxDynImpl := map[string]bool{}
	hasGenericBoxDynImpl := map[string]bool{}
	for _, it := range f.Items {
		im, ok := it.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
			continue
		}
		tname := im.Trait.Segments[len(im.Trait.Segments)-1].Name
		if ncTypeHasBoxDynWithNonStatic(im.SelfTy) {
			hasGenericBoxDynImpl[tname] = true
		} else if ncTypeHasBoxDyn(im.SelfTy) {
			hasStaticBoxDynImpl[tname] = true
		}
	}

	for _, it := range f.Items {
		im, ok := it.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
			continue
		}
		tr := idx.traits[im.Trait.Segments[len(im.Trait.Segments)-1].Name]
		if tr == nil {
			continue
		}
		// Map trait GAT name -> required bound trait names.
		gatBounds := map[string][]string{}
		for _, ti := range tr.Items {
			if at, ok := ti.(*syntax.TypeAliasItem); ok && len(ncGenericParamNames(&at.Generics, syntax.LifetimeParam)) > 0 {
				for _, b := range at.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 {
						gatBounds[at.Name] = append(gatBounds[at.Name], b.Trait.Segments[len(b.Trait.Segments)-1].Name)
					}
				}
			}
		}
		for _, ii := range im.Items {
			at, ok := ii.(*syntax.TypeAliasItem)
			if !ok || at.Type == nil || len(gatBounds[at.Name]) == 0 {
				continue
			}
			if !ncTypeHasBoxDynWithNonStatic(at.Type) {
				continue
			}
			for _, btr := range gatBounds[at.Name] {
				if hasStaticBoxDynImpl[btr] && !hasGenericBoxDynImpl[btr] {
					ck.errorf(at.Pos, "", "incompatible lifetime on type")
					break
				}
			}
		}
	}
}

func ncTypeHasBoxDyn(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if ty, ok := n.(syntax.Type); ok && ncIsBoxDynImplicitStatic(ty) {
			found = true
			return false
		}
		return true
	})
	return found
}

func ncTypeHasBoxDynWithNonStatic(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if ty, ok := n.(syntax.Type); ok && ncIsBoxDynNonStatic(ty) {
			found = true
			return false
		}
		return true
	})
	return found
}

// --- 5G. Cyclic / Overflowing Implied Lifetime Bounds on Recursive Structs ---

func (ck *checker) checkImpliedBoundsOverflowExtra(f *syntax.File, idx *ncCrateIndex) {
	// Find traits `Tr` that have an associated type `Assoc: Tr` (recursive associated type bound).
	recursiveAssocTraits := map[string]map[string]bool{}
	for name, tr := range idx.traits {
		for _, ti := range tr.Items {
			if at, ok := ti.(*syntax.TypeAliasItem); ok {
				for _, b := range at.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == name {
						if recursiveAssocTraits[name] == nil {
							recursiveAssocTraits[name] = map[string]bool{}
						}
						recursiveAssocTraits[name][at.Name] = true
					}
				}
			}
		}
	}
	if len(recursiveAssocTraits) == 0 {
		return
	}

	for _, it := range f.Items {
		st, ok := it.(*syntax.StructItem)
		if !ok || st.Union || len(st.Fields) == 0 {
			continue
		}
		// Find type params `T` bounded by a recursive-assoc trait.
		tpTrait := map[string]string{}
		for _, gp := range st.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				for _, b := range gp.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 {
						tn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
						if len(recursiveAssocTraits[tn]) > 0 {
							tpTrait[gp.Name] = tn
						}
					}
				}
			}
		}
		for _, w := range st.Generics.Where {
			if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
				for _, b := range w.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 {
						tn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
						if len(recursiveAssocTraits[tn]) > 0 {
							tpTrait[pt.Path.Segments[0].Name] = tn
						}
					}
				}
			}
		}
		if len(tpTrait) == 0 {
			continue
		}
		// Check if struct has BOTH a field `&'a T` AND a recursive field `S<'a, T::Assoc>`.
		hasRefT := false
		hasRecProj := false
		for _, fld := range st.Fields {
			visitSyntax(fld.Type, func(n any) bool {
				switch x := n.(type) {
				case *syntax.RefType:
					if pt, ok := x.Elem.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && tpTrait[pt.Path.Segments[0].Name] != "" {
						hasRefT = true
					}
				case *syntax.PathType:
					if x.Path != nil && len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == st.Name && x.Path.Segments[0].Args != nil {
						for _, a := range x.Path.Segments[0].Args.Args {
							if apt, ok := a.Type.(*syntax.PathType); ok && apt.Path != nil && len(apt.Path.Segments) == 2 {
								tp := apt.Path.Segments[0].Name
								assoc := apt.Path.Segments[1].Name
								if trName := tpTrait[tp]; trName != "" && recursiveAssocTraits[trName][assoc] {
									hasRecProj = true
								}
							}
						}
					}
				}
				return true
			})
		}
		if hasRefT && hasRecProj {
			ck.errorf(st.Pos, "", "overflow computing implied lifetime bounds for `%s`", st.Name)
		}
	}
}

// --- 5H. Invariant<'a> unified with Invariant<'static> ---

func (ck *checker) checkInvariantStaticBranchExtra(f *syntax.File, idx *ncCrateIndex) {
	// Find structs `S<'a>` that are invariant in `'a` (field contains `&'a mut` or `&mut ... 'a`).
	invStructs := map[string]bool{}
	for name, st := range idx.structs {
		lts := ncGenericParamNames(&st.Generics, syntax.LifetimeParam)
		if len(lts) != 1 {
			continue
		}
		lt := lts[0]
		isInv := false
		for _, fld := range st.Fields {
			visitSyntax(fld.Type, func(n any) bool {
				if rt, ok := n.(*syntax.RefType); ok && rt.Mut {
					for _, fl := range ncCollectFreeLifetimesInType(rt.Elem, nil) {
						if fl == lt {
							isInv = true
						}
					}
				}
				return true
			})
		}
		if isInv {
			invStructs[name] = true
		}
	}
	if len(invStructs) == 0 {
		return
	}
	// Map fns returning `Inv<'static>`.
	staticRetFns := map[string]string{}
	for _, it := range f.Items {
		if fn, ok := it.(*syntax.FnItem); ok && fn.Sig.Ret != nil {
			if pt, ok := fn.Sig.Ret.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
				seg := pt.Path.Segments[0]
				if invStructs[seg.Name] && seg.Args != nil && len(seg.Args.Args) == 1 && seg.Args.Args[0].Lifetime == "'static" {
					staticRetFns[fn.Name] = seg.Name
				}
			}
		}
	}
	if len(staticRetFns) == 0 {
		return
	}
	for _, it := range f.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			continue
		}
		// Check params holding `Inv<'a>` or `Option<Inv<'a>>` where `'a` is non-static.
		invNonStaticParam := map[string]string{} // param -> struct name
		for _, p := range fn.Sig.Params {
			id, ok := p.Pat.(*syntax.IdentPat)
			if !ok || p.Type == nil {
				continue
			}
			visitSyntax(p.Type, func(n any) bool {
				if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
					seg := pt.Path.Segments[0]
					if invStructs[seg.Name] && seg.Args != nil && len(seg.Args.Args) == 1 && seg.Args.Args[0].Lifetime != "" && seg.Args.Args[0].Lifetime != "'static" {
						invNonStaticParam[id.Name] = seg.Name
					}
				}
				return true
			})
		}
		if len(invNonStaticParam) == 0 {
			continue
		}
		visitSyntax(fn.Body, func(n any) bool {
			ie, ok := n.(*syntax.IfExpr)
			if !ok || ie.Else == nil {
				return true
			}
			thenUsesInv := ""
			visitSyntax(ie.Then, func(tn any) bool {
				if pe, ok := tn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					if sn := invNonStaticParam[pe.Path.Segments[0].Name]; sn != "" {
						thenUsesInv = sn
					}
				}
				return true
			})
			if thenUsesInv == "" {
				return true
			}
			visitSyntax(ie.Else, func(en any) bool {
				if ce, ok := en.(*syntax.CallExpr); ok {
					if pe, ok := ce.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && staticRetFns[pe.Path.Segments[0].Name] == thenUsesInv {
						ck.errorf(ce.Pos, "", "lifetime may not live long enough")
					}
				}
				return true
			})
			return true
		})
	}
}
