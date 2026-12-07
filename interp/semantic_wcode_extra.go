package interp

import (
	"fmt"
	"io"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// checkSemanticWCodeExtra runs Wave 8 semantic wrong-code alignment checks
// covering pattern @-bindings (E0382/E0499), struct where-clause blanket-impl
// lifetime outlives (E0623), GAT/elided lifetimes (E0637/E0106), edition-2015
// bare trait objects (E0191), const-generic array length mismatches (E0308),
// recursive impl/trait-object bounds (E0277), inference ambiguity (E0282/E0283),
// self-referential dropck borrows (E0597), inline const lifetime mismatches
// (E0597), std::vec imports (E0432), empty-crate missing main (E0601), and
// recursive RPIT non-generic defining uses (E0792).
func (ck *checker) checkSemanticWCodeExtra(c *Crate, f *syntax.File) {
	if f == nil || ck.in.g.syntaxErrs > 0 {
		return
	}
	ck.swCheckAtBindings(f)
	ck.swCheckStructWhereOutlivesE0623(f)
	ck.swCheckInlineConstEquateE0597(f)
	ck.swCheckSelfLifetimeDropckE0597(f)
	ck.swCheckGatAnonLifetime(f)
	ck.swCheckEd2015BareTraitObjectE0191(f)
	ck.swCheckConstGenericArrayLitE0308(f)
	ck.swCheckBoxDynAssocBoundE0277(f)
	ck.swCheckUnresolvedInferenceE0282(f)
	ck.swCheckAsRefAmbigE0283(f)
	ck.swCheckWhereSelfAssocMethodE0308(f)
	ck.swCheckStdVecImportsE0432()
	ck.swCheckEmptyCrateMainE0601(f)
	ck.swCheckRecursiveRpitNonParamE0792(f)
}

// ---------------------------------------------------------------------------
// Helpers for checkCallStaticEscapeE0521 (Group 2)

func typeMentionsStaticDyn(t syntax.Type) bool {
	if t == nil {
		return false
	}
	dt, ok := unparenType(t).(*syntax.DynTraitType)
	if !ok {
		return false
	}
	found := false
	visitSyntax(dt, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.GenericArgs:
			for _, a := range x.Args {
				if a.Lifetime == "'static" {
					found = true
					return false
				}
			}
		case *syntax.Bound:
			if x.Trait == nil && x.Lifetime == "'static" {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func (ck *checker) argHasNonStaticLifetime(e syntax.Expr) bool {
	u := unparenExpr(e)
	if ce, ok := u.(*syntax.CastExpr); ok {
		u = unparenExpr(ce.X)
	}
	i := ck.varIdx(u)
	if i < 0 || i >= len(ck.vars) {
		return false
	}
	if ck.vars[i].nonStaticParam {
		return true
	}
	if ck.vars[i].paramSyn != nil {
		return len(typeLifetimes(ck.vars[i].paramSyn)) > 0
	}
	return false
}

// paramHasImplicitStaticDyn reports whether pTy is `&Wrapper<dyn Trait>` (or
// `Wrapper<dyn Trait>`) where `Wrapper` is a user struct with no lifetime
// parameters and `dyn Trait` has no explicit lifetime bound (so its object
// lifetime defaults to `'static`).
func (ck *checker) paramHasImplicitStaticDyn(pTy syntax.Type, mod *Module) bool {
	if pTy == nil {
		return false
	}
	u := unparenType(pTy)
	if rt, ok := u.(*syntax.RefType); ok {
		u = unparenType(rt.Elem)
	}
	pt, ok := u.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil || last.Args.Paren {
		return false
	}
	var td *TypeDef
	ck.quiet(func() { td, _ = ck.in.resolvePathIn(pt.Path, nsType, mod, nil).(*TypeDef) })
	if td == nil || td.Item == nil {
		return false
	}
	if g, ok := declGenerics(td.Item); ok {
		for _, gp := range g.Params {
			if gp.Kind == syntax.LifetimeParam {
				return false
			}
		}
	}
	for _, a := range last.Args.Args {
		if a.Type == nil {
			continue
		}
		dt, ok := unparenType(a.Type).(*syntax.DynTraitType)
		if !ok {
			continue
		}
		hasExplicitLt := false
		for _, b := range dt.Bounds {
			if b.Trait == nil && b.Lifetime != "" {
				hasExplicitLt = true
				break
			}
		}
		if !hasExplicitLt {
			return true
		}
	}
	return false
}

func (ck *checker) argHasNonStaticExplicitDyn(e syntax.Expr) bool {
	u := unparenExpr(e)
	i := ck.varIdx(u)
	if i < 0 || i >= len(ck.vars) || ck.vars[i].paramSyn == nil {
		return false
	}
	ps := unparenType(ck.vars[i].paramSyn)
	if rt, ok := ps.(*syntax.RefType); ok {
		ps = unparenType(rt.Elem)
	}
	pt, ok := ps.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil || last.Args.Paren {
		return false
	}
	for _, a := range last.Args.Args {
		if a.Type == nil {
			continue
		}
		dt, ok := unparenType(a.Type).(*syntax.DynTraitType)
		if !ok {
			continue
		}
		for _, b := range dt.Bounds {
			if b.Trait == nil && b.Lifetime != "" && b.Lifetime != "'static" && b.Lifetime != "'_" {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Group 1: pattern bindings after `@` (E0382 / E0499)

func (ck *checker) swCheckAtBindings(f *syntax.File) {
	// Collect Copy-derived/Copy-impl user types so we only flag non-Copy moves.
	copyTypes := map[string]bool{}
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.StructItem:
			if ltDerivesTrait(x.Attrs, "Copy") {
				copyTypes[x.Name] = true
			}
		case *syntax.EnumItem:
			if ltDerivesTrait(x.Attrs, "Copy") {
				copyTypes[x.Name] = true
			}
		case *syntax.ImplItem:
			if x.Trait != nil && len(x.Trait.Segments) > 0 && x.Trait.Segments[len(x.Trait.Segments)-1].Name == "Copy" {
				if name := ltSimpleTypeName(x.SelfTy); name != "" {
					copyTypes[name] = true
				}
			}
		}
		return true
	})

	// Collect non-Copy user struct/enum names (including local ones inside fn bodies).
	nonCopyTypes := map[string]bool{}
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.StructItem:
			if !copyTypes[x.Name] {
				nonCopyTypes[x.Name] = true
			}
		case *syntax.EnumItem:
			if !copyTypes[x.Name] {
				nonCopyTypes[x.Name] = true
			}
		}
		return true
	})

	isNonCopyType := func(t syntax.Type) bool {
		if t == nil {
			return false
		}
		u := unparenType(t)
		switch x := u.(type) {
		case *syntax.RefType, *syntax.PtrType, *syntax.FnPtrType:
			return false
		case *syntax.PathType:
			if x.Path != nil && len(x.Path.Segments) > 0 {
				name := x.Path.Segments[len(x.Path.Segments)-1].Name
				return nonCopyTypes[name] || name == "String" || name == "Vec" || name == "Box"
			}
		case *syntax.TupleType:
			for _, el := range x.Elems {
				if pt, ok := unparenType(el).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
					if nonCopyTypes[pt.Path.Segments[len(pt.Path.Segments)-1].Name] {
						return true
					}
				}
			}
		case *syntax.ArrayType:
			if pt, ok := unparenType(x.Elem).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
				return nonCopyTypes[pt.Path.Segments[len(pt.Path.Segments)-1].Name]
			}
		}
		return false
	}

	// exprIsPromotedConst reports whether e is a pure constant/constructor expression
	// whose shared `ref` binding rustc promotes to `'static` (so MIR borrowck skips E0382).
	var exprIsPromotedConst func(e syntax.Expr) bool
	exprIsPromotedConst = func(e syntax.Expr) bool {
		if e == nil {
			return false
		}
		switch x := unparenExpr(e).(type) {
		case *syntax.LitExpr:
			return true
		case *syntax.PathExpr:
			if x.Path != nil && len(x.Path.Segments) == 1 && !x.Path.Global && x.Path.QSelf == nil {
				name := x.Path.Segments[0].Name
				// Unit struct/variant constructor vs local variable.
				return nonCopyTypes[name] || copyTypes[name] || name == "None"
			}
			return false
		case *syntax.TupleExpr:
			for _, el := range x.Elems {
				if !exprIsPromotedConst(el) {
					return false
				}
			}
			return true
		case *syntax.ArrayExpr:
			for _, el := range x.Elems {
				if !exprIsPromotedConst(el) {
					return false
				}
			}
			return true
		case *syntax.CallExpr:
			if pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
				name := pe.Path.Segments[len(pe.Path.Segments)-1].Name
				if name == "Some" || name == "Ok" || name == "Err" || nonCopyTypes[name] || copyTypes[name] {
					for _, a := range x.Args {
						if !exprIsPromotedConst(a) {
							return false
						}
					}
					return true
				}
			}
		case *syntax.StructExpr:
			for _, fld := range x.Fields {
				if !exprIsPromotedConst(fld.Value) {
					return false
				}
			}
			return true
		}
		return false
	}

	exprIsRefVal := func(e syntax.Expr) bool {
		if e == nil {
			return false
		}
		_, isRef := unparenExpr(e).(*syntax.RefExpr)
		return isRef
	}

	// checkPatAt inspects every `IdentPat` with `Sub != nil` inside `pat`.
	// `nonPromoted`: scrutinee is NOT a promoted constant (fn param, local var, call result).
	// `afterNodes`: AST nodes executed after the binding (to detect used `ref mut` sub-bindings for E0499).
	// `knownNonCopy`: true if we know the matched value is non-Copy (not a `&T` or Copy primitive).
	checkPatAt := func(pat syntax.Pat, nonPromoted bool, knownNonCopy bool, afterNodes []any) {
		if pat == nil {
			return
		}
		visitSyntax(pat, func(n any) bool {
			ip, ok := n.(*syntax.IdentPat)
			if !ok || !ip.ByRef || ip.Sub == nil {
				return true
			}
			if !knownNonCopy {
				// Still check `ref mut a @ ... ref mut b` regardless of Copy.
			}
			var hasByValMove bool
			var subMutRefs []string
			var walkSub func(sp syntax.Pat, underRef bool)
			walkSub = func(sp syntax.Pat, underRef bool) {
				if sp == nil {
					return
				}
				switch x := sp.(type) {
				case *syntax.ParenPat:
					walkSub(x.Elem, underRef)
				case *syntax.IdentPat:
					if x.Name != "_" && !nonCopyTypes[x.Name] && !copyTypes[x.Name] && x.Name != "None" {
						if x.ByRef {
							if x.Mut {
								subMutRefs = append(subMutRefs, x.Name)
							}
						} else if !underRef {
							hasByValMove = true
						}
					}
					if x.Sub != nil {
						walkSub(x.Sub, underRef)
					}
				case *syntax.RefPat:
					walkSub(x.Elem, true)
				case *syntax.TuplePat:
					for _, el := range x.Elems {
						walkSub(el, underRef)
					}
				case *syntax.SlicePat:
					for _, el := range x.Elems {
						walkSub(el, underRef)
					}
				case *syntax.TupleStructPat:
					for _, el := range x.Elems {
						walkSub(el, underRef)
					}
				case *syntax.StructPat:
					for _, fld := range x.Fields {
						walkSub(fld.Pat, underRef)
					}
				case *syntax.OrPat:
					for _, alt := range x.Alts {
						walkSub(alt, underRef)
					}
				}
			}
			walkSub(ip.Sub, false)

			// 1. `ref a @ b` / `ref mut a @ b` where sub moves a non-Copy value:
			//    rustc emits E0382 ("borrow of moved value") when `ref mut` OR not a promoted const.
			if knownNonCopy && hasByValMove && (ip.Mut || nonPromoted) {
				ck.errorf(ip.Pos, "E0382", "borrow of moved value")
			}

			// 2. `ref mut a @ ... ref mut b ...` where a `ref mut` sub-binding `b` is used after:
			//    rustc emits E0499 ("cannot borrow value as mutable more than once at a time").
			if ip.Mut && len(subMutRefs) > 0 && len(afterNodes) > 0 {
				subSet := map[string]bool{}
				for _, nm := range subMutRefs {
					subSet[nm] = true
				}
				used := false
				for _, an := range afterNodes {
					if used {
						break
					}
					visitSyntax(an, func(m any) bool {
						if used {
							return false
						}
						if pe, ok := m.(*syntax.PathExpr); ok && pe.Path != nil && !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
							if subSet[pe.Path.Segments[0].Name] {
								used = true
								return false
							}
						}
						return true
					})
				}
				if used {
					ck.errorf(ip.Pos, "E0499", "cannot borrow value as mutable more than once at a time")
				}
			}
			return true
		})
	}

	// Track local variables known to hold non-Copy values within each function.
	exprMentionsNonCopy := func(e syntax.Expr, localNonCopy map[string]bool) bool {
		if e == nil || exprIsRefVal(e) {
			return false
		}
		found := false
		visitSyntax(e, func(n any) bool {
			if found {
				return false
			}
			switch x := n.(type) {
			case *syntax.RefExpr:
				return false
			case *syntax.PathExpr:
				if x.Path != nil && len(x.Path.Segments) > 0 {
					nm := x.Path.Segments[len(x.Path.Segments)-1].Name
					if nonCopyTypes[nm] || localNonCopy[nm] {
						found = true
						return false
					}
				}
			case *syntax.StructExpr:
				if x.Path != nil && len(x.Path.Segments) > 0 {
					if nonCopyTypes[x.Path.Segments[len(x.Path.Segments)-1].Name] {
						found = true
						return false
					}
				}
			}
			return true
		})
		return found
	}

	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.FnItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			for _, p := range x.Sig.Params {
				checkPatAt(p.Pat, true, isNonCopyType(p.Type), nil)
			}
		case *syntax.BlockExpr:
			localNonCopy := map[string]bool{}
			// Also collect local fn return types that return non-Copy types (e.g. `fn u() -> U`).
			for _, st := range x.Stmts {
				if is, ok := st.(*syntax.ItemStmt); ok {
					if fn, ok := is.Item.(*syntax.FnItem); ok && isNonCopyType(fn.Sig.Ret) {
						localNonCopy[fn.Name] = true
					}
				}
			}
			for idx, st := range x.Stmts {
				ls, ok := st.(*syntax.LetStmt)
				if !ok || ls.Init == nil {
					continue
				}
				knownNC := isNonCopyType(ls.Type) || exprMentionsNonCopy(ls.Init, localNonCopy)
				if knownNC {
					if ip, ok := ls.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil {
						localNonCopy[ip.Name] = true
					}
				}
				var after []any
				for j := idx + 1; j < len(x.Stmts); j++ {
					after = append(after, x.Stmts[j])
				}
				checkPatAt(ls.Pat, !exprIsPromotedConst(ls.Init), knownNC, after)
			}
		case *syntax.MatchExpr:
			// Check if scrutinee is a promoted const or non-promoted (e.g. local var or call).
			nonProm := !exprIsPromotedConst(x.X)
			// Conservatively determine if scrutinee holds a non-Copy value.
			knownNC := !exprIsRefVal(x.X)
			if le, ok := unparenExpr(x.X).(*syntax.LitExpr); ok && le != nil {
				knownNC = false
			}
			if ty := ck.exprTys[x.X]; ty.known() {
				if ty.Def == refDef || !ck.movesTy(ty) {
					knownNC = false
				}
			}
			for _, arm := range x.Arms {
				checkPatAt(arm.Pat, nonProm, knownNC, []any{arm.Body})
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// Group 2: E0623 struct where-clause blanket-impl lifetime outlives requirement

func (ck *checker) swCheckStructWhereOutlivesE0623(f *syntax.File) {
	// 1. Find user traits whose ONLY blanket impl has a lifetime outlives requirement
	//    between two lifetime parameters of the trait, e.g.:
	//    `impl<'long: 'short, 'short, T> Convert<'long, 'short> for T`
	//    -> traitReq["Convert"] = [][2]int{{0, 1}} meaning ltArg[0]: ltArg[1].
	type ltPair struct{ longIdx, shortIdx int }
	traitLtReqs := map[string][]ltPair{}
	traitImplCounts := map[string]int{}
	visitSyntax(f, func(n any) bool {
		im, ok := n.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 || !ck.in.cfgAttrs(im.Attrs) {
			return true
		}
		trSeg := im.Trait.Segments[len(im.Trait.Segments)-1]
		trName := trSeg.Name
		traitImplCounts[trName]++
		if trSeg.Args == nil || len(trSeg.Args.Args) < 2 {
			return true
		}
		// Must be a blanket impl `for T` where T is a type param of im.Generics.
		selfName := ltSimpleTypeName(im.SelfTy)
		if selfName == "" || !isTypeParam(&im.Generics, selfName) {
			return true
		}
		// Map lifetime param names to their positional index in trait's lifetime args.
		ltArgIdx := map[string]int{}
		li := 0
		for _, a := range trSeg.Args.Args {
			if a.Lifetime != "" {
				ltArgIdx[a.Lifetime] = li
				li++
			}
		}
		// Extract `'long: 'short` bounds from im.Generics.Params and im.Generics.Where.
		for _, gp := range im.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				if longI, ok := ltArgIdx[gp.Name]; ok {
					for _, b := range gp.Bounds {
						if b.Trait == nil && b.Lifetime != "" {
							if shortI, ok2 := ltArgIdx[b.Lifetime]; ok2 && longI != shortI {
								traitLtReqs[trName] = append(traitLtReqs[trName], ltPair{longI, shortI})
							}
						}
					}
				}
			}
		}
		for _, wp := range im.Generics.Where {
			if wp.Lifetime != "" {
				if longI, ok := ltArgIdx[wp.Lifetime]; ok {
					for _, b := range wp.Bounds {
						if b.Trait == nil && b.Lifetime != "" {
							if shortI, ok2 := ltArgIdx[b.Lifetime]; ok2 && longI != shortI {
								traitLtReqs[trName] = append(traitLtReqs[trName], ltPair{longI, shortI})
							}
						}
					}
				}
			}
		}
		return true
	})

	// Keep only traits that have exactly 1 impl (the blanket impl with lifetime outlives req).
	for tr := range traitLtReqs {
		if traitImplCounts[tr] != 1 {
			delete(traitLtReqs, tr)
		}
	}
	if len(traitLtReqs) == 0 {
		return
	}

	// 2. Find user structs/enums whose where-clause requires `T: Tr<'a, 'b>` where
	//    `Tr` has a blanket-impl lifetime outlives requirement `(longIdx, shortIdx)`,
	//    inducing an outlives requirement between the struct's own lifetime params.
	type structReq struct {
		longIdx, shortIdx int
		traitName         string
	}
	structReqs := map[string][]structReq{}
	visitSyntax(f, func(n any) bool {
		var name string
		var gen *syntax.Generics
		switch x := n.(type) {
		case *syntax.StructItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			name, gen = x.Name, &x.Generics
		case *syntax.EnumItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			name, gen = x.Name, &x.Generics
		default:
			return true
		}
		sLtIdx := map[string]int{}
		li := 0
		for _, gp := range gen.Params {
			if gp.Kind == syntax.LifetimeParam {
				sLtIdx[gp.Name] = li
				li++
			}
		}
		if li < 2 {
			return true
		}
		for _, wp := range gen.Where {
			for _, b := range wp.Bounds {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				tSeg := b.Trait.Segments[len(b.Trait.Segments)-1]
				reqs := traitLtReqs[tSeg.Name]
				if len(reqs) == 0 || tSeg.Args == nil {
					continue
				}
				var tLts []string
				for _, a := range tSeg.Args.Args {
					if a.Lifetime != "" {
						tLts = append(tLts, a.Lifetime)
					}
				}
				for _, r := range reqs {
					if r.longIdx < len(tLts) && r.shortIdx < len(tLts) {
						sLong, ok1 := sLtIdx[tLts[r.longIdx]]
						sShort, ok2 := sLtIdx[tLts[r.shortIdx]]
						if ok1 && ok2 && sLong != sShort {
							structReqs[name] = append(structReqs[name], structReq{sLong, sShort, tSeg.Name})
						}
					}
				}
			}
		}
		return true
	})
	if len(structReqs) == 0 {
		return
	}

	// 3. Check function signatures using such structs without establishing `'long: 'short`
	//    (or explicitly bounding `T: Tr<'long, 'short>` in the fn's own generics).
	visitSyntax(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) {
			return true
		}
		// Collect explicit outlives bounds on fn.Sig.Generics (transitive closure).
		outlives := map[string]map[string]bool{}
		addOut := func(a, b string) {
			if outlives[a] == nil {
				outlives[a] = map[string]bool{}
			}
			outlives[a][b] = true
		}
		fnHasTraitBound := map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			for _, b := range gp.Bounds {
				if b.Trait == nil && b.Lifetime != "" && gp.Kind == syntax.LifetimeParam {
					addOut(gp.Name, b.Lifetime)
				}
				if b.Trait != nil && len(b.Trait.Segments) > 0 {
					fnHasTraitBound[b.Trait.Segments[len(b.Trait.Segments)-1].Name] = true
				}
			}
		}
		for _, wp := range fn.Sig.Generics.Where {
			for _, b := range wp.Bounds {
				if wp.Lifetime != "" && b.Trait == nil && b.Lifetime != "" {
					addOut(wp.Lifetime, b.Lifetime)
				}
				if b.Trait != nil && len(b.Trait.Segments) > 0 {
					fnHasTraitBound[b.Trait.Segments[len(b.Trait.Segments)-1].Name] = true
				}
			}
		}
		// Transitive closure.
		changed := true
		for changed {
			changed = false
			for a, bs := range outlives {
				for b := range bs {
					for c := range outlives[b] {
						if !outlives[a][c] {
							outlives[a][c] = true
							changed = true
						}
					}
				}
			}
		}

		for _, p := range fn.Sig.Params {
			if p.Type == nil {
				continue
			}
			pt, ok := unparenType(p.Type).(*syntax.PathType)
			if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
				continue
			}
			seg := pt.Path.Segments[len(pt.Path.Segments)-1]
			reqs := structReqs[seg.Name]
			if len(reqs) == 0 || seg.Args == nil {
				continue
			}
			var lts []string
			for _, a := range seg.Args.Args {
				if a.Lifetime != "" {
					lts = append(lts, a.Lifetime)
				}
			}
			for _, r := range reqs {
				if fnHasTraitBound[r.traitName] {
					continue
				}
				if r.longIdx >= len(lts) || r.shortIdx >= len(lts) {
					continue
				}
				longLt, shortLt := lts[r.longIdx], lts[r.shortIdx]
				if longLt == shortLt || longLt == "'static" || longLt == "'_" || shortLt == "'_" {
					continue
				}
				if outlives[longLt][shortLt] {
					continue
				}
				ck.errorf(typePos(p.Type), "E0623", "lifetime mismatch")
				break
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// Group 3: E0597 for invariant lifetime equate with explicit fn lifetime (inline const)
//          and self-referential invariant Drop/dyn struct calling `&'a self`

func (ck *checker) swCheckInlineConstEquateE0597(f *syntax.File) {
	// 1. Find user structs with an invariant lifetime parameter `'a` (appears inside
	//    `&mut` or `PhantomData<&'a mut ...>`).
	invariantStructs := map[string]bool{}
	visitSyntax(f, func(n any) bool {
		st, ok := n.(*syntax.StructItem)
		if !ok || !ck.in.cfgAttrs(st.Attrs) {
			return true
		}
		ltParams := map[string]bool{}
		for _, gp := range st.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				ltParams[gp.Name] = true
			}
		}
		if len(ltParams) == 0 {
			return true
		}
		for _, fld := range st.Fields {
			if swTypeHasInvariantLifetime(fld.Type, ltParams) {
				invariantStructs[st.Name] = true
				break
			}
		}
		return true
	})
	if len(invariantStructs) == 0 {
		return
	}

	// 2. Find functions `fn equate<T>(x: T, y: T)` that equate two arguments of the same type param.
	equateFns := map[string][2]int{}
	visitSyntax(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) || len(fn.Sig.Params) < 2 {
			return true
		}
		tparams := map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tparams[gp.Name] = true
			}
		}
		if len(tparams) == 0 {
			return true
		}
		firstIdx := map[string]int{}
		for i, p := range fn.Sig.Params {
			tn := ltSimpleTypeName(p.Type)
			if tparams[tn] {
				if j, ok := firstIdx[tn]; ok {
					equateFns[fn.Name] = [2]int{j, i}
					break
				}
				firstIdx[tn] = i
			}
		}
		return true
	})
	if len(equateFns) == 0 {
		return
	}

	// 3. In functions with named lifetime parameters, detect `equate(Inv::new(&local), const { Inv::<'a>::NEW })`
	//    where local `y` is borrowed into an invariant struct equated with a value carrying fn lifetime `'a`.
	visitSyntax(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) || fn.Body == nil {
			return true
		}
		fnLts := map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				fnLts[gp.Name] = true
			}
		}
		if len(fnLts) == 0 {
			return true
		}
		// Collect local variable bindings declared inside fn.Body.
		locals := map[string]bool{}
		visitSyntax(fn.Body, func(m any) bool {
			if ls, ok := m.(*syntax.LetStmt); ok {
				visitSyntax(ls.Pat, func(pn any) bool {
					if ip, ok := pn.(*syntax.IdentPat); ok && ip.Name != "_" {
						locals[ip.Name] = true
					}
					return true
				})
			}
			return true
		})
		if len(locals) == 0 {
			return true
		}

		// Helper: returns (structName, localName, refPos) if expr constructs an invariant struct borrowing a local.
		extractLocalInvBorrow := func(e syntax.Expr) (string, string, syntax.Pos) {
			ce, ok := unparenExpr(e).(*syntax.CallExpr)
			if !ok {
				return "", "", syntax.Pos{}
			}
			pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
				return "", "", syntax.Pos{}
			}
			sname := ""
			if len(pe.Path.Segments) >= 2 && invariantStructs[pe.Path.Segments[len(pe.Path.Segments)-2].Name] {
				sname = pe.Path.Segments[len(pe.Path.Segments)-2].Name
			} else if len(pe.Path.Segments) == 1 && invariantStructs[pe.Path.Segments[0].Name] {
				sname = pe.Path.Segments[0].Name
			}
			if sname == "" {
				return "", "", syntax.Pos{}
			}
			for _, a := range ce.Args {
				if re, ok := unparenExpr(a).(*syntax.RefExpr); ok && !re.Raw {
					if rpe, ok := unparenExpr(re.X).(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 && !rpe.Path.Global && rpe.Path.QSelf == nil {
						ln := rpe.Path.Segments[0].Name
						if locals[ln] {
							return sname, ln, re.Pos
						}
					}
				}
			}
			return "", "", syntax.Pos{}
		}

		// Helper: reports whether expr names `sname::<'a>::...` (possibly inside a `const { ... }` block)
		// with one of fn's named lifetime parameters `'a`.
		exprHasFnLifetimeForStruct := func(e syntax.Expr, sname string) bool {
			found := false
			visitSyntax(e, func(m any) bool {
				if found {
					return false
				}
				if pe, ok := m.(*syntax.PathExpr); ok && pe.Path != nil {
					for _, seg := range pe.Path.Segments {
						if seg.Name == sname && seg.Args != nil {
							for _, ga := range seg.Args.Args {
								if fnLts[ga.Lifetime] {
									found = true
									return false
								}
							}
						}
					}
				}
				return true
			})
			return found
		}

		visitSyntax(fn.Body, func(m any) bool {
			ce, ok := m.(*syntax.CallExpr)
			if !ok {
				return true
			}
			pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 || pe.Path.Global || pe.Path.QSelf != nil {
				return true
			}
			pair, ok := equateFns[pe.Path.Segments[0].Name]
			if !ok || pair[0] >= len(ce.Args) || pair[1] >= len(ce.Args) {
				return true
			}
			a0, a1 := ce.Args[pair[0]], ce.Args[pair[1]]
			if sn, ln, rpos := extractLocalInvBorrow(a0); sn != "" && exprHasFnLifetimeForStruct(a1, sn) {
				ck.errorf(rpos, "E0597", "`%s` does not live long enough", ln)
			} else if sn, ln, rpos := extractLocalInvBorrow(a1); sn != "" && exprHasFnLifetimeForStruct(a0, sn) {
				ck.errorf(rpos, "E0597", "`%s` does not live long enough", ln)
			}
			return true
		})
		return true
	})
}

func swTypeHasInvariantLifetime(t syntax.Type, lts map[string]bool) bool {
	if t == nil {
		return false
	}
	found := false
	var walk func(ty syntax.Type, inInv bool)
	walk = func(ty syntax.Type, inInv bool) {
		if ty == nil || found {
			return
		}
		switch x := unparenType(ty).(type) {
		case *syntax.RefType:
			if inInv && lts[x.Lifetime] {
				found = true
				return
			}
			walk(x.Elem, inInv || x.Mut)
		case *syntax.PtrType:
			walk(x.Elem, inInv || x.Mut)
		case *syntax.PathType:
			if x.Path == nil {
				return
			}
			for _, seg := range x.Path.Segments {
				invSeg := inInv || seg.Name == "RefCell" || seg.Name == "Cell" || seg.Name == "UnsafeCell" || seg.Name == "Mutex" || seg.Name == "RwLock"
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if invSeg && lts[a.Lifetime] {
							found = true
							return
						}
						if a.Type != nil {
							walk(a.Type, invSeg)
						}
					}
				}
			}
		case *syntax.DynTraitType:
			for _, b := range x.Bounds {
				if inInv && b.Trait == nil && lts[b.Lifetime] {
					found = true
					return
				}
				if b.Trait != nil {
					for _, seg := range b.Trait.Segments {
						if seg.Args != nil {
							for _, a := range seg.Args.Args {
								if inInv && lts[a.Lifetime] {
									found = true
									return
								}
								if a.Type != nil {
									walk(a.Type, inInv)
								}
							}
						}
					}
				}
			}
		case *syntax.TupleType:
			for _, el := range x.Elems {
				walk(el, inInv)
			}
		case *syntax.ArrayType:
			walk(x.Elem, inInv)
		case *syntax.SliceType:
			walk(x.Elem, inInv)
		}
	}
	walk(t, false)
	return found
}

// swCheckSelfLifetimeDropckE0597 reports E0597 when a local variable of a user
// struct `S<'a>` whose `'a` is invariant (via RefCell/Cell/UnsafeCell/&mut) and
// whose destructor can observe `'a` (either `S` implements `Drop` or contains a
// `dyn Trait + 'a` field) calls an inherent method taking `&'a self` (or `&'a mut self`),
// which borrows the local for its entire lifetime `'a` across its own drop.
func (ck *checker) swCheckSelfLifetimeDropckE0597(f *syntax.File) {
	dropStructs := map[string]bool{}
	visitSyntax(f, func(n any) bool {
		im, ok := n.(*syntax.ImplItem)
		if !ok || !ck.in.cfgAttrs(im.Attrs) || im.Trait == nil || len(im.Trait.Segments) == 0 {
			return true
		}
		if im.Trait.Segments[len(im.Trait.Segments)-1].Name == "Drop" {
			if sn := ltSimpleTypeName(im.SelfTy); sn != "" {
				dropStructs[sn] = true
			}
		}
		return true
	})

	// Map struct name -> set of invariant drop-observing lifetime param names (by index).
	invDropStructLtIdx := map[string]map[int]bool{}
	visitSyntax(f, func(n any) bool {
		st, ok := n.(*syntax.StructItem)
		if !ok || !ck.in.cfgAttrs(st.Attrs) {
			return true
		}
		var lts []string
		for _, gp := range st.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				lts = append(lts, gp.Name)
			}
		}
		if len(lts) == 0 {
			return true
		}
		for idx, lt := range lts {
			ltSet := map[string]bool{lt: true}
			isInv := false
			hasDynLt := dropStructs[st.Name]
			for _, fld := range st.Fields {
				if swTypeHasInvariantLifetime(fld.Type, ltSet) {
					isInv = true
				}
				if !hasDynLt {
					visitSyntax(fld.Type, func(m any) bool {
						if dt, ok := m.(*syntax.DynTraitType); ok {
							for _, b := range dt.Bounds {
								if b.Trait == nil && b.Lifetime == lt {
									hasDynLt = true
									return false
								}
							}
						}
						return true
					})
				}
			}
			if isInv && hasDynLt {
				if invDropStructLtIdx[st.Name] == nil {
					invDropStructLtIdx[st.Name] = map[int]bool{}
				}
				invDropStructLtIdx[st.Name][idx] = true
			}
		}
		return true
	})
	if len(invDropStructLtIdx) == 0 {
		return
	}

	// Collect inherent methods taking `&'a self` / `&'a mut self` where `'a` is an
	// invariant drop-observing lifetime of the struct.
	selfBorrowMethods := map[string]map[string]bool{} // structName -> methodName -> true
	visitSyntax(f, func(n any) bool {
		im, ok := n.(*syntax.ImplItem)
		if !ok || !ck.in.cfgAttrs(im.Attrs) || im.Trait != nil {
			return true
		}
		pt, ok := unparenType(im.SelfTy).(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return true
		}
		seg := pt.Path.Segments[len(pt.Path.Segments)-1]
		idxSet := invDropStructLtIdx[seg.Name]
		if len(idxSet) == 0 || seg.Args == nil {
			return true
		}
		lockedLts := map[string]bool{}
		li := 0
		for _, a := range seg.Args.Args {
			if a.Lifetime != "" {
				if idxSet[li] {
					lockedLts[a.Lifetime] = true
				}
				li++
			}
		}
		if len(lockedLts) == 0 {
			return true
		}
		for _, sub := range im.Items {
			fn, ok := sub.(*syntax.FnItem)
			if !ok || fn.Sig.SelfParam == nil {
				continue
			}
			sp := fn.Sig.SelfParam
			if sp.Ref && sp.Type == nil && lockedLts[sp.Lifetime] {
				if selfBorrowMethods[seg.Name] == nil {
					selfBorrowMethods[seg.Name] = map[string]bool{}
				}
				selfBorrowMethods[seg.Name][fn.Name] = true
			}
		}
		return true
	})
	if len(selfBorrowMethods) == 0 {
		return
	}

	// Find local variables initialized to `S::...` or `S { ... }` calling a self-locking method.
	visitSyntax(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) || fn.Body == nil {
			return true
		}
		localStruct := map[string]string{} // varName -> structName
		visitSyntax(fn.Body, func(m any) bool {
			switch x := m.(type) {
			case *syntax.LetStmt:
				if x.Init == nil {
					return true
				}
				ip, ok := x.Pat.(*syntax.IdentPat)
				if !ok || ip.ByRef {
					return true
				}
				sname := ""
				if x.Type != nil {
					if sn := ltSimpleTypeName(x.Type); selfBorrowMethods[sn] != nil {
						sname = sn
					}
				}
				if sname == "" {
					switch init := unparenExpr(x.Init).(type) {
					case *syntax.StructExpr:
						if init.Path != nil && len(init.Path.Segments) > 0 {
							sn := init.Path.Segments[len(init.Path.Segments)-1].Name
							if selfBorrowMethods[sn] != nil {
								sname = sn
							}
						}
					case *syntax.CallExpr:
						if pe, ok := unparenExpr(init.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
							if len(pe.Path.Segments) >= 2 && selfBorrowMethods[pe.Path.Segments[len(pe.Path.Segments)-2].Name] != nil {
								sname = pe.Path.Segments[len(pe.Path.Segments)-2].Name
							} else if len(pe.Path.Segments) == 1 && selfBorrowMethods[pe.Path.Segments[0].Name] != nil {
								sname = pe.Path.Segments[0].Name
							}
						}
					}
				}
				if sname != "" {
					localStruct[ip.Name] = sname
				}
			case *syntax.MethodCallExpr:
				if pe, ok := unparenExpr(x.Recv).(*syntax.PathExpr); ok && pe.Path != nil && !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
					vn := pe.Path.Segments[0].Name
					if sn := localStruct[vn]; sn != "" && selfBorrowMethods[sn][x.Method] {
						ck.errorf(startPos(x.Recv), "E0597", "`%s` does not live long enough", vn)
					}
				}
			}
			return true
		})
		return true
	})
}

// ---------------------------------------------------------------------------
// Group 4: GAT `'_` (E0637/E0106), ed2015 bare trait object (E0191),
// const-generic array literal length (E0308), Box<dyn> assoc-type bound (E0277),
// unresolved inference (E0282/E0283), and where Self: Trait method chains (E0308)

// swCheckGatAnonLifetime reports:
//   - E0637 when `'_` is used as a lifetime argument of a GAT in an associated
//     type binding (`impl Doc<Cursor<'_> = ...>`).
//   - E0106 when a function with no input references/lifetimes returns an
//     `impl Trait<...>` containing `'_` in an associated type RHS.
func (ck *checker) swCheckGatAnonLifetime(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) || fn.Sig.Ret == nil {
			return true
		}
		itt, ok := unparenType(fn.Sig.Ret).(*syntax.ImplTraitType)
		if !ok {
			return true
		}
		hasInputLifetime := fn.Sig.SelfParam != nil && fn.Sig.SelfParam.Ref
		if !hasInputLifetime {
			for _, p := range fn.Sig.Params {
				if typeHasAnyRef(p.Type) || len(typeLifetimes(p.Type)) > 0 {
					hasInputLifetime = true
					break
				}
			}
		}
		for _, b := range itt.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args == nil {
				continue
			}
			for _, a := range last.Args.Args {
				if a.AssocName == "" {
					continue
				}
				if a.AssocArgs != nil {
					for _, aa := range a.AssocArgs.Args {
						if aa.Lifetime == "'_" {
							pos := aa.LtPos
							if pos.Line == 0 {
								pos = a.AssocPos
							}
							ck.errorf(pos, "E0637", "`'_` cannot be used here")
						}
					}
				}
				if !hasInputLifetime && a.Type != nil {
					visitSyntax(a.Type, func(m any) bool {
						switch x := m.(type) {
						case *syntax.RefType:
							if x.Lifetime == "'_" {
								pos := x.Pos
								if pos.Line > 0 {
									pos.Col++ // point at `'_` right after `&`
								}
								ck.errorf(pos, "E0106", "missing lifetime specifier")
							}
						case *syntax.GenericArgs:
							for _, ga := range x.Args {
								if ga.Lifetime == "'_" {
									pos := ga.LtPos
									if pos.Line == 0 {
										pos = typePos(a.Type)
									}
									ck.errorf(pos, "E0106", "missing lifetime specifier")
								}
							}
						}
						return true
					})
				}
			}
		}
		return true
	})
}

// swCheckEd2015BareTraitObjectE0191 reports E0191 in edition < 2021 for bare
// trait objects in type position inside a `QSelf` (e.g.
// `<IntoIterator<Item: ...>::IntoIterator as Item>::Core`) that omit required
// associated type equality bindings (`Item = ...`, `IntoIter = ...`).
func (ck *checker) swCheckEd2015BareTraitObjectE0191(f *syntax.File) {
	if ck.in.g.edition >= syntax.Edition2021 {
		return
	}
	visitSyntax(f, func(n any) bool {
		pt, ok := n.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf == nil {
			return true
		}
		qpt, ok := unparenType(pt.Path.QSelf).(*syntax.PathType)
		if !ok || qpt.Path == nil || len(qpt.Path.Segments) == 0 {
			return true
		}
		for _, seg := range qpt.Path.Segments {
			req, ok := dynStdAssocTypes[seg.Name]
			if !ok || seg.Args == nil {
				continue
			}
			// Must have at least one assoc constraint or generic arg (not a module/type name).
			given := map[string]bool{}
			hasAssocBound := false
			for _, a := range seg.Args.Args {
				if a.AssocName != "" && a.Type != nil {
					given[a.AssocName] = true
				}
				if a.AssocName != "" && len(a.AssocBound) > 0 {
					hasAssocBound = true
				}
			}
			if !hasAssocBound {
				continue
			}
			var missing []string
			for _, r := range req {
				if !given[r] {
					missing = append(missing, "`"+r+"`")
				}
			}
			if len(missing) > 0 {
				pos := seg.Pos
				if pos.Line == 0 {
					pos = pt.Path.Pos
				}
				ck.errorf(pos, "E0191", "the value of the associated type %s in `%s` must be specified", strings.Join(missing, ", "), seg.Name)
			}
		}
		return true
	})
}

// swCheckConstGenericArrayLitE0308 reports E0308 when a struct literal
// `S::<K> { arr: [e1, ..., eM] }` initializes a `[T; N]` field (where `N` is a
// const generic parameter of `S`) with an array literal whose length `M != K`.
func (ck *checker) swCheckConstGenericArrayLitE0308(f *syntax.File) {
	type arrayFieldInfo struct {
		fieldName string
		paramIdx  int // index among non-lifetime generic params of the struct
	}
	structArrFields := map[string][]arrayFieldInfo{}
	visitSyntax(f, func(n any) bool {
		st, ok := n.(*syntax.StructItem)
		if !ok || !ck.in.cfgAttrs(st.Attrs) || len(st.Generics.Params) == 0 {
			return true
		}
		constParamIdx := map[string]int{}
		idx := 0
		for _, gp := range st.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				continue
			}
			if gp.Kind == syntax.ConstParam {
				constParamIdx[gp.Name] = idx
			}
			idx++
		}
		if len(constParamIdx) == 0 {
			return true
		}
		for _, fld := range st.Fields {
			at, ok := unparenType(fld.Type).(*syntax.ArrayType)
			if !ok || at.Len == nil {
				continue
			}
			if pe, ok := unparenExpr(at.Len).(*syntax.PathExpr); ok && pe.Path != nil && !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
				if pi, ok := constParamIdx[pe.Path.Segments[0].Name]; ok {
					structArrFields[st.Name] = append(structArrFields[st.Name], arrayFieldInfo{fld.Name, pi})
				}
			}
		}
		return true
	})
	if len(structArrFields) == 0 {
		return
	}

	visitSyntax(f, func(n any) bool {
		se, ok := n.(*syntax.StructExpr)
		if !ok || se.Path == nil || len(se.Path.Segments) == 0 {
			return true
		}
		last := se.Path.Segments[len(se.Path.Segments)-1]
		infos := structArrFields[last.Name]
		if len(infos) == 0 || last.Args == nil || last.Args.Paren {
			return true
		}
		// Collect non-lifetime generic arguments.
		var gargs []syntax.GenericArg
		for _, a := range last.Args.Args {
			if a.Lifetime == "" && a.AssocName == "" {
				gargs = append(gargs, a)
			}
		}
		for _, info := range infos {
			if info.paramIdx >= len(gargs) {
				continue
			}
			ga := gargs[info.paramIdx]
			if ga.Const == nil {
				continue
			}
			lit, ok := unparenExpr(ga.Const).(*syntax.LitExpr)
			if !ok || lit.Kind != syntax.LitInt || !lit.UOK {
				continue
			}
			wantLen := lit.U
			for _, fld := range se.Fields {
				if fld.Name != info.fieldName {
					continue
				}
				switch v := unparenExpr(fld.Value).(type) {
				case *syntax.ArrayExpr:
					gotLen := uint64(len(v.Elems))
					if gotLen != wantLen {
						ck.errorf(startPos(fld.Value), "E0308", "mismatched types: expected an array with a size of %d, found one with a size of %d", wantLen, gotLen)
					}
				case *syntax.ArrayRepeatExpr:
					if rl, ok := unparenExpr(v.Len).(*syntax.LitExpr); ok && rl.Kind == syntax.LitInt && rl.UOK && rl.U != wantLen {
						ck.errorf(startPos(fld.Value), "E0308", "mismatched types: expected an array with a size of %d, found one with a size of %d", wantLen, rl.U)
					}
				}
			}
		}
		return true
	})
}

// swCheckBoxDynAssocBoundE0277 reports E0277 when `Box::new(Wrapper(x))` is
// coerced to `Box<dyn ... Wrap<...>>` where `Wrapper<P>`'s only impl of `Wrap`
// requires an associated-type trait bound (`<P as Proc<...>>::Item: ReqTrait`)
// that the enclosing function's bounds on `P` do not satisfy.
func (ck *checker) swCheckBoxDynAssocBoundE0277(f *syntax.File) {
	type assocReq struct {
		procTrait string
		assocName string
		reqTrait  string
		paramIdx  int
	}
	type implKey struct {
		traitName  string
		structName string
	}
	implCounts := map[implKey]int{}
	implReqs := map[implKey][]assocReq{}

	visitSyntax(f, func(n any) bool {
		im, ok := n.(*syntax.ImplItem)
		if !ok || !ck.in.cfgAttrs(im.Attrs) || im.Trait == nil || len(im.Trait.Segments) == 0 {
			return true
		}
		trName := im.Trait.Segments[len(im.Trait.Segments)-1].Name
		pt, ok := unparenType(im.SelfTy).(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return true
		}
		seg := pt.Path.Segments[len(pt.Path.Segments)-1]
		key := implKey{trName, seg.Name}
		implCounts[key]++
		if seg.Args == nil {
			return true
		}
		tparamIdx := map[string]int{}
		k := 0
		for _, a := range seg.Args.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			if nm := ltSimpleTypeName(a.Type); nm != "" && isTypeParam(&im.Generics, nm) {
				tparamIdx[nm] = k
			}
			k++
		}
		if len(tparamIdx) == 0 {
			return true
		}
		for _, wp := range im.Generics.Where {
			wpt, ok := unparenType(wp.Type).(*syntax.PathType)
			if !ok || wpt.Path == nil || wpt.Path.QSelf == nil || wpt.Path.QTrait == nil || len(wpt.Path.Segments) == 0 {
				continue
			}
			pn := ltSimpleTypeName(wpt.Path.QSelf)
			pi, ok := tparamIdx[pn]
			if !ok {
				continue
			}
			procName := wpt.Path.QTrait.Segments[len(wpt.Path.QTrait.Segments)-1].Name
			assocName := wpt.Path.Segments[len(wpt.Path.Segments)-1].Name
			for _, b := range wp.Bounds {
				if b.Maybe || b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				reqName := b.Trait.Segments[len(b.Trait.Segments)-1].Name
				if reqName == "Sized" {
					continue
				}
				implReqs[key] = append(implReqs[key], assocReq{procName, assocName, reqName, pi})
			}
		}
		return true
	})

	for k := range implReqs {
		if implCounts[k] != 1 {
			delete(implReqs, k)
		}
	}
	if len(implReqs) == 0 {
		return
	}

	visitSyntax(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) || fn.Body == nil || len(fn.Sig.Generics.Params) == 0 {
			return true
		}
		// Map fn params -> type param name.
		fnTParams := map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				fnTParams[gp.Name] = true
			}
		}
		if len(fnTParams) == 0 {
			return true
		}
		varTParam := map[string]string{}
		for _, p := range fn.Sig.Params {
			if ip, ok := p.Pat.(*syntax.IdentPat); ok {
				if tn := ltSimpleTypeName(p.Type); fnTParams[tn] {
					varTParam[ip.Name] = tn
				}
			}
		}
		// Collect where/inline bounds on fn's type params (specifically assoc-type bounds).
		hasAssocBound := func(tp, assoc, req string) bool {
			for _, wp := range fn.Sig.Generics.Where {
				if wpt, ok := unparenType(wp.Type).(*syntax.PathType); ok && wpt.Path != nil && len(wpt.Path.Segments) > 0 {
					if wpt.Path.Segments[len(wpt.Path.Segments)-1].Name == assoc {
						for _, b := range wp.Bounds {
							if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == req {
								return true
							}
						}
					}
				}
				if ltSimpleTypeName(wp.Type) == tp {
					for _, b := range wp.Bounds {
						if b.Trait != nil && len(b.Trait.Segments) > 0 {
							if seg := b.Trait.Segments[len(b.Trait.Segments)-1]; seg.Args != nil {
								for _, a := range seg.Args.Args {
									if a.AssocName == assoc {
										if a.Type != nil {
											return true // concrete assoc type might satisfy req
										}
										for _, ab := range a.AssocBound {
											if ab.Trait != nil && len(ab.Trait.Segments) > 0 && ab.Trait.Segments[len(ab.Trait.Segments)-1].Name == req {
												return true
											}
										}
									}
								}
							}
						}
					}
				}
			}
			for _, gp := range fn.Sig.Generics.Params {
				if gp.Kind == syntax.TypeParam && gp.Name == tp {
					for _, b := range gp.Bounds {
						if b.Trait != nil && len(b.Trait.Segments) > 0 {
							if seg := b.Trait.Segments[len(b.Trait.Segments)-1]; seg.Args != nil {
								for _, a := range seg.Args.Args {
									if a.AssocName == assoc && (a.Type != nil || len(a.AssocBound) > 0) {
										return true
									}
								}
							}
						}
					}
				}
			}
			return false
		}

		visitSyntax(fn.Body, func(m any) bool {
			ls, ok := m.(*syntax.LetStmt)
			if !ok || ls.Type == nil || ls.Init == nil {
				return true
			}
			// Check `let _: Box<dyn ... Wrap<...>> = Box::new(Wrapper(arg))`.
			pt, ok := unparenType(ls.Type).(*syntax.PathType)
			if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
				return true
			}
			last := pt.Path.Segments[len(pt.Path.Segments)-1]
			if last.Name != "Box" || last.Args == nil || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
				return true
			}
			dt, ok := unparenType(last.Args.Args[0].Type).(*syntax.DynTraitType)
			if !ok || len(dt.Bounds) == 0 || dt.Bounds[0].Trait == nil {
				return true
			}
			dynTrName := dt.Bounds[0].Trait.Segments[len(dt.Bounds[0].Trait.Segments)-1].Name
			// Check `Box::new(Wrapper(arg))`.
			ce, ok := unparenExpr(ls.Init).(*syntax.CallExpr)
			if !ok || len(ce.Args) != 1 {
				return true
			}
			bpe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
			if !ok || bpe.Path == nil || len(bpe.Path.Segments) < 2 || bpe.Path.Segments[len(bpe.Path.Segments)-2].Name != "Box" || bpe.Path.Segments[len(bpe.Path.Segments)-1].Name != "new" {
				return true
			}
			inner, ok := unparenExpr(ce.Args[0]).(*syntax.CallExpr)
			if !ok {
				return true
			}
			wpe, ok := unparenExpr(inner.Fn).(*syntax.PathExpr)
			if !ok || wpe.Path == nil || len(wpe.Path.Segments) == 0 {
				return true
			}
			wName := wpe.Path.Segments[len(wpe.Path.Segments)-1].Name
			reqs := implReqs[implKey{dynTrName, wName}]
			if len(reqs) == 0 {
				return true
			}
			for _, r := range reqs {
				if r.paramIdx >= len(inner.Args) {
					continue
				}
				ape, ok := unparenExpr(inner.Args[r.paramIdx]).(*syntax.PathExpr)
				if !ok || ape.Path == nil || len(ape.Path.Segments) != 1 || ape.Path.Global || ape.Path.QSelf != nil {
					continue
				}
				tp := varTParam[ape.Path.Segments[0].Name]
				if tp == "" {
					continue
				}
				if !hasAssocBound(tp, r.assocName, r.reqTrait) {
					ck.errorf(startPos(ls.Init), "E0277", "the trait bound `<%s as %s>::%s: %s` is not satisfied", tp, r.procTrait, r.assocName, r.reqTrait)
					return true
				}
			}
			return true
		})
		return true
	})
}

// swCheckUnresolvedInferenceE0282 reports E0282 for two patterns where borrowck
// errors (E0596) in gorust suppressed the earlier typeck E0282:
//  1. `let mut x = None;` where `x` is never assigned `Some(...)` and only
//     assigned a non-Option closure or read via `.take()` calling the inner value.
//  2. `let x = Default::default();` iterated via nested `for a in &mut x { for b in a { *b = <int>; } }`
//     before `x` is constrained by a later binding.
func (ck *checker) swCheckUnresolvedInferenceE0282(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) || fn.Body == nil {
			return true
		}
		// 1. Unannotated `let [mut] x = None;` later assigned a closure `x = || ...`.
		noneVars := map[string]syntax.Pos{}
		visitSyntax(fn.Body, func(m any) bool {
			ls, ok := m.(*syntax.LetStmt)
			if !ok || ls.Type != nil || ls.Init == nil {
				return true
			}
			ip, ok := ls.Pat.(*syntax.IdentPat)
			if !ok || ip.ByRef {
				return true
			}
			if pe, ok := unparenExpr(ls.Init).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "None" {
				noneVars[ip.Name] = ip.Pos
			}
			return true
		})
		if len(noneVars) > 0 {
			for vname, vpos := range noneVars {
				assignedClosure := false
				assignedSome := false
				visitSyntax(fn.Body, func(m any) bool {
					ae, ok := m.(*syntax.AssignExpr)
					if !ok || ae.Op != "=" {
						return true
					}
					lpe, ok := unparenExpr(ae.L).(*syntax.PathExpr)
					if !ok || lpe.Path == nil || len(lpe.Path.Segments) != 1 || lpe.Path.Segments[0].Name != vname {
						return true
					}
					if _, isCl := unparenExpr(ae.R).(*syntax.ClosureExpr); isCl {
						assignedClosure = true
					} else {
						assignedSome = true
					}
					return true
				})
				if assignedClosure && !assignedSome {
					ck.errorf(vpos, "E0282", "type annotations needed for `Option<_>`")
				}
			}
		}

		// 2. Unannotated `let x = Default::default();` followed by nested `for row in &mut x { for tile in row { *tile = 0; } }`
		//    where `x` is not constrained before the loop.
		stmts := fn.Body.Stmts
		defVars := map[string]int{} // varName -> stmt idx
		for idx, st := range stmts {
			if ls, ok := st.(*syntax.LetStmt); ok && ls.Type == nil && ls.Init != nil {
				if ip, ok := ls.Pat.(*syntax.IdentPat); ok && !ip.ByRef {
					if ce, ok := unparenExpr(ls.Init).(*syntax.CallExpr); ok && len(ce.Args) == 0 {
						if pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 &&
							pe.Path.Segments[len(pe.Path.Segments)-2].Name == "Default" && pe.Path.Segments[len(pe.Path.Segments)-1].Name == "default" {
							defVars[ip.Name] = idx
						}
					}
				}
			}
			if es, ok := st.(*syntax.ExprStmt); ok {
				if fe, ok := unparenExpr(es.Expr).(*syntax.ForExpr); ok {
					var targetVar string
					switch it := unparenExpr(fe.Iter).(type) {
					case *syntax.RefExpr:
						if pe, ok := unparenExpr(it.X).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
							targetVar = pe.Path.Segments[0].Name
						}
					case *syntax.PathExpr:
						if it.Path != nil && len(it.Path.Segments) == 1 {
							targetVar = it.Path.Segments[0].Name
						}
					}
					if declIdx, ok := defVars[targetVar]; ok && declIdx < idx {
						// Check if any statement between declIdx and idx already constrained targetVar.
						if idx == declIdx+1 {
							outerPat, ok := fe.Pat.(*syntax.IdentPat)
							if ok && fe.Body != nil {
								visitSyntax(fe.Body, func(m any) bool {
									innerFor, ok := m.(*syntax.ForExpr)
									if !ok || innerFor.Body == nil {
										return true
									}
									if ipe, ok := unparenExpr(innerFor.Iter).(*syntax.PathExpr); ok && ipe.Path != nil && len(ipe.Path.Segments) == 1 && ipe.Path.Segments[0].Name == outerPat.Name {
										if innerPat, ok := innerFor.Pat.(*syntax.IdentPat); ok {
											visitSyntax(innerFor.Body, func(m2 any) bool {
												if ae, ok := m2.(*syntax.AssignExpr); ok && ae.Op == "=" {
													if ue, ok := unparenExpr(ae.L).(*syntax.UnaryExpr); ok && ue.Op == "*" {
														if tpe, ok := unparenExpr(ue.X).(*syntax.PathExpr); ok && tpe.Path != nil && len(tpe.Path.Segments) == 1 && tpe.Path.Segments[0].Name == innerPat.Name {
															ck.errorf(startPos(ae.L), "E0282", "type annotations needed")
															return false
														}
													}
												}
												return true
											})
										}
									}
									return true
								})
							}
						}
					}
				}
			}
		}
		return true
	})
}

// swCheckAsRefAmbigE0283 reports E0283 when `"str".as_ref()` is used without
// a concrete target type (e.g. `let _ = "x".as_ref();` or `String::from("x".as_ref())`),
// because `str` implements `AsRef<T>` for multiple types (`str`, `[u8]`, `OsStr`, `Path`).
func (ck *checker) swCheckAsRefAmbigE0283(f *syntax.File) {
	isStrLitAsRef := func(e syntax.Expr) (*syntax.MethodCallExpr, bool) {
		mc, ok := unparenExpr(e).(*syntax.MethodCallExpr)
		if !ok || mc.Method != "as_ref" || len(mc.Args) != 0 || mc.Turbo != nil {
			return nil, false
		}
		lit, ok := unparenExpr(mc.Recv).(*syntax.LitExpr)
		return mc, ok && lit.Kind == syntax.LitStr
	}
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.LetStmt:
			if x.Type == nil && x.Init != nil {
				if wp, ok := x.Pat.(*syntax.WildPat); ok {
					if _, ok := isStrLitAsRef(x.Init); ok {
						ck.errorf(wp.Pos, "E0283", "type annotations needed")
					}
				}
			}
		case *syntax.CallExpr:
			if len(x.Args) == 1 {
				if pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 {
					nseg := len(pe.Path.Segments)
					if pe.Path.Segments[nseg-2].Name == "String" && pe.Path.Segments[nseg-1].Name == "from" {
						if mc, ok := isStrLitAsRef(x.Args[0]); ok {
							ck.errorf(mc.Pos, "E0283", "type annotations needed")
						}
					}
				}
			}
		}
		return true
	})
}

// swCheckWhereSelfAssocMethodE0308 checks method chains inside `impl` blocks
// whose where-clause chains associated types from `Self` (e.g.
// `Self: At<Name>, <Self as At<Name>>::AtRes: Push<F>, <<Self as At<Name>>::AtRes as Push<F>>::PushRes: ToRef<RefRes = Self> + Push<F>`),
// reporting E0308 when a call passes `Self` where a distinct type parameter `F` is expected.
func (ck *checker) swCheckWhereSelfAssocMethodE0308(f *syntax.File) {
	// Index user traits: traitName -> TraitItem.
	traits := map[string]*syntax.TraitItem{}
	visitSyntax(f, func(n any) bool {
		if ti, ok := n.(*syntax.TraitItem); ok && ck.in.cfgAttrs(ti.Attrs) {
			traits[ti.Name] = ti
		}
		return true
	})
	if len(traits) == 0 {
		return
	}

	var normTy func(t syntax.Type) string
	normTy = func(t syntax.Type) string {
		if t == nil {
			return ""
		}
		switch x := unparenType(t).(type) {
		case *syntax.PathType:
			if x.Path == nil {
				return ""
			}
			var sb strings.Builder
			if x.Path.QSelf != nil {
				sb.WriteByte('<')
				sb.WriteString(normTy(x.Path.QSelf))
				if x.Path.QTrait != nil {
					sb.WriteString(" as ")
					sb.WriteString(normPath(x.Path.QTrait, normTy))
				}
				sb.WriteString(">::")
			}
			sb.WriteString(normPath(x.Path, normTy))
			return sb.String()
		}
		return ""
	}

	type traitBoundInfo struct {
		traitName string
		typeArgs  []string
		assocs    map[string]string // assocName -> normalized RHS type
	}

	visitSyntax(f, func(n any) bool {
		im, ok := n.(*syntax.ImplItem)
		if !ok || !ck.in.cfgAttrs(im.Attrs) || len(im.Generics.Where) == 0 {
			return true
		}
		implTParams := map[string]bool{}
		for _, gp := range im.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				implTParams[gp.Name] = true
			}
		}
		// Build map: normalized subject type -> []traitBoundInfo.
		whereBounds := map[string][]traitBoundInfo{}
		for _, wp := range im.Generics.Where {
			subj := normTy(wp.Type)
			if subj == "" {
				continue
			}
			for _, b := range wp.Bounds {
				if b.Maybe || b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				seg := b.Trait.Segments[len(b.Trait.Segments)-1]
				if traits[seg.Name] == nil {
					continue
				}
				bi := traitBoundInfo{traitName: seg.Name, assocs: map[string]string{}}
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if a.AssocName != "" && a.Type != nil {
							bi.assocs[a.AssocName] = normTy(a.Type)
						} else if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
							bi.typeArgs = append(bi.typeArgs, normTy(a.Type))
						}
					}
				}
				whereBounds[subj] = append(whereBounds[subj], bi)
			}
		}
		if len(whereBounds["Self"]) == 0 {
			return true
		}

		// Walk each method in the impl block.
		for _, sub := range im.Items {
			fn, ok := sub.(*syntax.FnItem)
			if !ok || fn.Body == nil || fn.Sig.SelfParam == nil {
				continue
			}
			varTy := map[string]string{"self": "Self"}
			for _, p := range fn.Sig.Params {
				if ip, ok := p.Pat.(*syntax.IdentPat); ok {
					if nt := normTy(p.Type); nt != "" {
						varTy[ip.Name] = nt
					}
				}
			}

			var evalExpr func(e syntax.Expr) string
			evalExpr = func(e syntax.Expr) string {
				if e == nil {
					return ""
				}
				switch x := unparenExpr(e).(type) {
				case *syntax.PathExpr:
					if x.Path != nil && !x.Path.Global && x.Path.QSelf == nil && len(x.Path.Segments) == 1 {
						return varTy[x.Path.Segments[0].Name]
					}
				case *syntax.MethodCallExpr:
					rt := evalExpr(x.Recv)
					if rt == "" {
						return ""
					}
					for _, bi := range whereBounds[rt] {
						ti := traits[bi.traitName]
						if ti == nil {
							continue
						}
						// Map trait type params to bi.typeArgs.
						trSubst := map[string]string{}
						k := 0
						for _, gp := range ti.Generics.Params {
							if gp.Kind == syntax.TypeParam {
								if k < len(bi.typeArgs) {
									trSubst[gp.Name] = bi.typeArgs[k]
								}
								k++
							}
						}
						for _, tit := range ti.Items {
							mfn, ok := tit.(*syntax.FnItem)
							if !ok || mfn.Name != x.Method {
								continue
							}
							// Check argument types against parameter types.
							for ai, a := range x.Args {
								if ai >= len(mfn.Sig.Params) {
									break
								}
								got := evalExpr(a)
								want := normTy(mfn.Sig.Params[ai].Type)
								if subWant, ok := trSubst[want]; ok {
									want = subWant
								}
								if got == "Self" && implTParams[want] && want != "Self" {
									ck.errorf(startPos(a), "E0308", "mismatched types: expected type parameter `%s`, found `Self`", want)
								}
							}
							// Compute return type.
							if mfn.Sig.Ret == nil {
								return ""
							}
							ret := normTy(mfn.Sig.Ret)
							if strings.HasPrefix(ret, "Self::") {
								assoc := strings.TrimPrefix(ret, "Self::")
								if eq, ok := bi.assocs[assoc]; ok && eq != "" {
									return eq
								}
								// Build `<rt as Trait<args>>::assoc`.
								trPart := bi.traitName
								if len(bi.typeArgs) > 0 {
									trPart += "<" + strings.Join(bi.typeArgs, ",") + ">"
								}
								return "<" + rt + " as " + trPart + ">::" + assoc
							}
							if subRet, ok := trSubst[ret]; ok {
								return subRet
							}
							return ret
						}
					}
				}
				return ""
			}

			for _, st := range fn.Body.Stmts {
				switch s := st.(type) {
				case *syntax.LetStmt:
					t := evalExpr(s.Init)
					if ip, ok := s.Pat.(*syntax.IdentPat); ok && t != "" {
						varTy[ip.Name] = t
					}
				case *syntax.ExprStmt:
					evalExpr(s.Expr)
				}
			}
		}
		return true
	})
}

func normPath(p *syntax.Path, normTy func(syntax.Type) string) string {
	var parts []string
	for _, seg := range p.Segments {
		s := seg.Name
		if seg.Args != nil && !seg.Args.Paren {
			var as []string
			for _, a := range seg.Args.Args {
				if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
					as = append(as, normTy(a.Type))
				}
			}
			if len(as) > 0 {
				s += "<" + strings.Join(as, ",") + ">"
			}
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "::")
}

// ---------------------------------------------------------------------------
// Group 5: const-generic load-fail E0425, std::vec E0432, empty-crate E0601,
// and recursive RPIT non-type-parameter defining use E0792

// checkLoadFailConstParamE0425 runs ONLY when `in.loadProgram` already failed
// with a non-syntax compile error (e.g. `cannot find value N in this scope`
// while evaluating a const-generic `{ N }` argument during crate loading).
// It reports E0425 for unbound identifiers in const-generic `{ Ident }` or
// `[T; Ident]` positions without affecting any valid file.
func (in *Interp) checkLoadFailConstParamE0425(file, src string, stderr io.Writer) {
	f, errs, err := syntax.ParseFileRecover(file, src, in.g.edition)
	if err != nil || len(errs) > 0 || f == nil || !in.isRootMainFile(f) {
		return
	}
	// Only judge standalone files without external/relative imports or item macros
	// that could define the referenced constant.
	for _, it := range f.Items {
		switch x := it.(type) {
		case *syntax.UseItem:
			if x.Tree != nil && len(x.Tree.Path) > 0 && x.Tree.Path[0] != "std" && x.Tree.Path[0] != "core" {
				return
			}
		case *syntax.MacroItem:
			return
		}
	}
	// Collect declared const/static names across the file so we never flag valid constants.
	consts := map[string]bool{}
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ConstItem:
			consts[x.Name] = true
		case *syntax.StaticItem:
			consts[x.Name] = true
		}
		return true
	})

	reported := map[syntax.Pos]bool{}
	reportConst := func(pos syntax.Pos, name string) {
		if pos.Line == 0 || reported[pos] || consts[name] {
			return
		}
		reported[pos] = true
		fmt.Fprintf(stderr, "error[E0425]: cannot find value `%s` in this scope (at %d:%d)\n", name, pos.Line, pos.Col)
	}

	checkType := func(ty syntax.Type, scopeConsts map[string]bool) {
		if ty == nil {
			return
		}
		visitSyntax(ty, func(m any) bool {
			switch x := m.(type) {
			case *syntax.GenericArgs:
				for _, ga := range x.Args {
					if ga.Const == nil {
						continue
					}
					u := unparenExpr(ga.Const)
					if be, ok := u.(*syntax.BlockExpr); ok && len(be.Stmts) == 1 {
						if es, ok := be.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
							u = unparenExpr(es.Expr)
						}
					}
					if pe, ok := u.(*syntax.PathExpr); ok && pe.Path != nil && !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
						nm := pe.Path.Segments[0].Name
						if !scopeConsts[nm] {
							reportConst(pe.Path.Pos, nm)
						}
					}
				}
			case *syntax.ArrayType:
				if x.Len != nil {
					if pe, ok := unparenExpr(x.Len).(*syntax.PathExpr); ok && pe.Path != nil && !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
						nm := pe.Path.Segments[0].Name
						if !scopeConsts[nm] {
							reportConst(pe.Path.Pos, nm)
						}
					}
				}
			}
			return true
		})
	}

	mergeConstParams := func(parent map[string]bool, g *syntax.Generics) map[string]bool {
		m := map[string]bool{}
		for k, v := range parent {
			m[k] = v
		}
		for _, gp := range g.Params {
			if gp.Kind == syntax.ConstParam {
				m[gp.Name] = true
			}
		}
		return m
	}

	var walkItems func(items []syntax.Item, outer map[string]bool)
	walkItems = func(items []syntax.Item, outer map[string]bool) {
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Inline {
					walkItems(x.Items, nil)
				}
			case *syntax.ImplItem:
				sc := mergeConstParams(outer, &x.Generics)
				checkType(x.SelfTy, sc)
				if x.Trait != nil {
					checkType(&syntax.PathType{Path: x.Trait}, sc)
				}
				walkItems(x.Items, sc)
			case *syntax.TraitItem:
				sc := mergeConstParams(outer, &x.Generics)
				walkItems(x.Items, sc)
			case *syntax.FnItem:
				sc := mergeConstParams(outer, &x.Sig.Generics)
				for _, p := range x.Sig.Params {
					checkType(p.Type, sc)
				}
				checkType(x.Sig.Ret, sc)
			case *syntax.StructItem:
				sc := mergeConstParams(outer, &x.Generics)
				for _, fld := range x.Fields {
					checkType(fld.Type, sc)
				}
			}
		}
	}
	walkItems(f.Items, nil)
}

var stdVecKnownItems = map[string]bool{
	"Vec": true, "IntoIter": true, "Drain": true, "Splice": true,
	"ExtractIf": true, "DrainFilter": true, "TryReserveError": true,
	"FromElem": true, "SpecExtend": true, "PlaceBack": true,
	"ResizeWith": true, "SetLenOnDrop": true, "IsZero": true,
}

// swCheckStdVecImportsE0432 reports E0432 for `use std::vec::NonExistent;`
// (or `alloc::vec::NonExistent`), where `vec` is a closed std module with a
// small, fixed set of public items.
func (ck *checker) swCheckStdVecImportsE0432() {
	for _, u := range ck.in.g.uses {
		if u.glob {
			continue
		}
		p := u.path
		if len(p) > 0 && p[0] == "" {
			p = p[1:]
		}
		if len(p) == 3 && (p[0] == "std" || p[0] == "alloc") && p[1] == "vec" {
			name := p[2]
			if name != "" && !stdVecKnownItems[name] {
				ck.errorf(ck.unresolvedImportPos(u), "E0432", "unresolved import `%s`", strings.Join(u.path, "::"))
			}
		}
	}
}

// swCheckEmptyCrateMainE0601 reports E0601 for a self-contained crate with no
// items and an inner-attribute error (e.g. `#![u=||{...}]`) and no `#![no_main]`
// or non-bin `#![crate_type = ...]`. Guarded by `len(ck.errs) > 0` and
// `ck.selfContainedFile()` so valid crates.io library files are never flagged.
func (ck *checker) swCheckEmptyCrateMainE0601(f *syntax.File) {
	if !ck.isBinCrate(f) || !ck.selfContainedFile() || len(f.Items) != 0 || len(f.Attrs) == 0 || len(ck.errs) == 0 {
		return
	}
	for _, e := range ck.errs {
		if e.Code == "E0601" {
			return
		}
	}
	for _, a := range f.Attrs {
		if a.Path == "no_main" || a.Path == "rustc_main" {
			return
		}
		if a.Path == "crate_type" {
			val := attrString([]syntax.Attr{a}, "crate_type")
			if val != "" && val != "bin" {
				return
			}
			for _, tok := range a.Tokens {
				if tok.Kind == syntax.Str && tok.Val != "bin" {
					return
				}
			}
		}
	}
	ck.errorf(eofPosOf(ck.in.g.src), "E0601", "`main` function not found in crate")
}

// swCheckRecursiveRpitNonParamE0792 reports E0792 when a generic function
// `fn f<T, ...>(x: T, ...) -> impl Trait` calls itself recursively with an
// argument whose type is certainly not a generic type parameter (e.g. `&f`
// or `wrap(x)` returning `impl Sized`), violating the defining-use rule for
// opaque `impl Trait` types.
func (ck *checker) swCheckRecursiveRpitNonParamE0792(f *syntax.File) {
	// Collect top-level functions returning `impl Trait` so we recognize calls like `wrap(x)`.
	rpitFns := map[string]bool{}
	visitSyntax(f, func(n any) bool {
		if fn, ok := n.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) && fn.Sig.Ret != nil {
			if _, ok := unparenType(fn.Sig.Ret).(*syntax.ImplTraitType); ok {
				rpitFns[fn.Name] = true
			}
		}
		return true
	})

	visitSyntax(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) || fn.Body == nil || fn.Sig.Ret == nil || len(fn.Sig.Generics.Params) == 0 {
			return true
		}
		if _, isImplRet := unparenType(fn.Sig.Ret).(*syntax.ImplTraitType); !isImplRet {
			return true
		}
		tparams := map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tparams[gp.Name] = true
			}
		}
		if len(tparams) == 0 {
			return true
		}
		// Map parameter index -> type param name for parameters typed directly as a type param `T`.
		paramIsTParam := map[int]string{}
		for i, p := range fn.Sig.Params {
			if tn := ltSimpleTypeName(p.Type); tparams[tn] {
				paramIsTParam[i] = tn
			}
		}
		if len(paramIsTParam) == 0 {
			return true
		}

		visitSyntax(fn.Body, func(m any) bool {
			ce, ok := m.(*syntax.CallExpr)
			if !ok {
				return true
			}
			pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
			if !ok || pe.Path == nil || pe.Path.Global || pe.Path.QSelf != nil || len(pe.Path.Segments) != 1 || pe.Path.Segments[0].Name != fn.Name {
				return true
			}
			for i, a := range ce.Args {
				if paramIsTParam[i] == "" {
					continue
				}
				u := unparenExpr(a)
				nonParam := ""
				switch ax := u.(type) {
				case *syntax.RefExpr:
					nonParam = "&_"
				case *syntax.LitExpr:
					nonParam = "literal"
				case *syntax.TupleExpr:
					nonParam = "tuple"
				case *syntax.ArrayExpr, *syntax.ArrayRepeatExpr:
					nonParam = "array"
				case *syntax.ClosureExpr:
					nonParam = "closure"
				case *syntax.CallExpr:
					if ape, ok := unparenExpr(ax.Fn).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 && !ape.Path.Global && ape.Path.QSelf == nil {
						if rpitFns[ape.Path.Segments[0].Name] {
							nonParam = "impl Trait"
						}
					}
				}
				if nonParam != "" {
					// Rustc reports E0792 at the recursive defining use rather than E0720 on the signature.
					retPos := typePos(fn.Sig.Ret)
					if retPos.Line > 0 {
						kept := ck.errs[:0]
						for _, err := range ck.errs {
							if err.Code == "E0720" && err.Pos == retPos {
								continue
							}
							kept = append(kept, err)
						}
						ck.errs = kept
					}
					ck.errorf(startPos(ce), "E0792", "expected generic type parameter, found `%s`", nonParam)
					return false
				}
			}
			return true
		})
		return true
	})
}
