package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// ============================================================================
// Wave 7 Worker B: Types, Inference & Methods Round 3
// Targets: E0620, E0607, E0617, E0614, E0368, E0689, E0599, E0284, E0283,
//          E0282, E0308.
// ============================================================================

func (ck *checker) checkTypesRound3Extra(f *syntax.File) {
	if f == nil {
		return
	}
	savedMod := ck.mod
	savedSelf := ck.selfTy
	savedImpl := ck.curImpl
	savedGenerics := ck.generics
	savedDecls := ck.genericDecls
	defer func() {
		ck.mod = savedMod
		ck.selfTy = savedSelf
		ck.curImpl = savedImpl
		ck.generics = savedGenerics
		ck.genericDecls = savedDecls
	}()

	ck.walkItemsTypesR3(f.Items, ck.in.g.main.Root)
	// Also check macro-expanded items (e.g. macro-generated enums with invalid discriminants).
	if len(ck.expandedItems) > 0 {
		ck.walkItemsTypesR3(ck.expandedItems, ck.in.g.main.Root)
	}
}

func (ck *checker) walkItemsTypesR3(items []syntax.Item, mod *Module) {
	savedMod := ck.mod
	ck.mod = mod
	defer func() { ck.mod = savedMod }()

	for _, it := range items {
		if !ck.in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		switch it := it.(type) {
		case *syntax.ModItem:
			if it.Items != nil {
				sub := mod
				if m, ok := mod.Types[it.Name].(*Module); ok {
					sub = m
				}
				ck.walkItemsTypesR3(it.Items, sub)
			}
		case *syntax.EnumItem:
			ck.checkEnumDiscrTypeE0308(it)
		case *syntax.ConstItem:
			if it.Value != nil {
				ck.walkExprTypesR3(it.Value, nil, 0)
			}
		case *syntax.StaticItem:
			if it.Value != nil {
				ck.walkExprTypesR3(it.Value, nil, 0)
			}
		case *syntax.FnItem:
			ck.checkGenericsHrtbE0582(&it.Sig.Generics)
			ck.checkFnTypesR3(it, nil, nil)
		case *syntax.ImplItem:
			ck.checkGenericsHrtbE0582(&it.Generics)
			ck.checkImplTypesR3(it)
		case *syntax.TraitItem:
			ck.checkGenericsHrtbE0582(&it.Generics)
			ck.checkBoundsHrtbE0582(it.Supertraits, nil)
			ck.checkTraitTypesR3(it)
		}
	}
}

func (ck *checker) pushGenericsR3(g *syntax.Generics) (int, int) {
	gm, dm := len(ck.generics), len(ck.genericDecls)
	if g == nil {
		return gm, dm
	}
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam || p.Kind == syntax.ConstParam {
			ck.generics = append(ck.generics, p.Name)
		}
	}
	if len(g.Params) > 0 || len(g.Where) > 0 {
		ck.genericDecls = append(ck.genericDecls, g)
	}
	return gm, dm
}

func (ck *checker) popGenericsR3(gm, dm int) {
	ck.generics = ck.generics[:gm]
	ck.genericDecls = ck.genericDecls[:dm]
}

func (ck *checker) checkImplTypesR3(it *syntax.ImplItem) {
	gm, dm := ck.pushGenericsR3(&it.Generics)
	defer ck.popGenericsR3(gm, dm)
	savedSelf, savedImpl := ck.selfTy, ck.curImpl
	ck.curImpl = it
	ck.quiet(func() { ck.selfTy = ck.resolve(it.SelfTy) })
	defer func() {
		ck.selfTy = savedSelf
		ck.curImpl = savedImpl
	}()
	ck.checkImplCompatE0308(it)
	for _, sub := range it.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		switch sub := sub.(type) {
		case *syntax.FnItem:
			ck.checkFnTypesR3(sub, it, nil)
		case *syntax.ConstItem:
			ck.checkImplConstE0308(it, sub)
			if sub.Value != nil {
				ck.walkExprTypesR3(sub.Value, nil, 0)
			}
		}
	}
}

func (ck *checker) checkTraitTypesR3(it *syntax.TraitItem) {
	gm, dm := ck.pushGenericsR3(&it.Generics)
	defer ck.popGenericsR3(gm, dm)
	ck.generics = append(ck.generics, "Self")
	savedSelf := ck.selfTy
	ck.selfTy = &Ty{K: TyParam, Name: "Self"}
	defer func() { ck.selfTy = savedSelf }()
	ck.checkTraitDeclE0308(it)
	for _, sub := range it.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		switch sub := sub.(type) {
		case *syntax.FnItem:
			ck.checkFnTypesR3(sub, nil, it)
		case *syntax.ConstItem:
			if sub.Value != nil {
				ck.walkExprTypesR3(sub.Value, nil, 0)
			}
		}
	}
}

type fnScopeR3 struct {
	fn        *syntax.FnItem
	implItem  *syntax.ImplItem
	traitItem *syntax.TraitItem
	// ambigIntVecs tracks unannotated locals initialized from `vec![int_lit, ...]` or `[int_lit, ...]`
	// whose element type is still an ambiguous `{integer}` or `{float}` at the point of use.
	ambigNumSeqs map[string]string // varName -> "{integer}" or "{float}"
	// constrainedVars tracks locals that have been given a concrete type constraint before a statement.
	constrainedVars map[string]bool
	// rawPtrVars tracks locals bound to a raw pointer (e.g. from `.as_ptr()` / `.as_mut_ptr()`).
	rawPtrVars map[string]string
	// fnInferVars tracks locals annotated as `fn(_)` (non-higher-ranked fn ptr with inferred arg).
	fnInferVars map[string]bool
	// unitShadowVars tracks locals bound to `x.m()` where `x: Box<S>` called a trait method returning `()`.
	unitShadowVars map[string]bool
	// varSynTypes maps param/local names to their written syntax.Type (cleared on shadowing).
	varSynTypes map[string]syntax.Type
	// shadowed tracks locally let-bound names (for hygiene).
	shadowed map[string]bool
	// blockItems tracks local items/uses declared inside the current block(s).
	localGlobs []*syntax.Path
	localTypes map[string]any // name -> resolved entity (*TraitDef etc.) or true for local non-trait item
	localFns   map[string]*syntax.FnItem
}

func (ck *checker) checkFnTypesR3(fn *syntax.FnItem, im *syntax.ImplItem, tr *syntax.TraitItem) {
	if fn.Body == nil {
		return
	}
	gm, dm := ck.pushGenericsR3(&fn.Sig.Generics)
	defer ck.popGenericsR3(gm, dm)

	ck.checkNestedRpitDivergingE0283(fn)
	ck.checkFnReturnMismatchE0308(fn, im, tr)
	ck.checkFnReturnClusterDE(fn, im, tr)

	sc := &fnScopeR3{
		fn:              fn,
		implItem:        im,
		traitItem:       tr,
		ambigNumSeqs:    map[string]string{},
		constrainedVars: map[string]bool{},
		rawPtrVars:      map[string]string{},
		fnInferVars:     map[string]bool{},
		unitShadowVars:  map[string]bool{},
		varSynTypes:     map[string]syntax.Type{},
		shadowed:        map[string]bool{},
		localTypes:      map[string]any{},
		localFns:        map[string]*syntax.FnItem{},
	}
	for _, p := range fn.Sig.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok && ip.Name != "_" && p.Type != nil {
			sc.varSynTypes[ip.Name] = p.Type
		}
	}
	ck.walkBlockTypesR3(fn.Body, sc, 0)
}

func (ck *checker) walkBlockTypesR3(b *syntax.BlockExpr, sc *fnScopeR3, macroDepth int) {
	if b == nil {
		return
	}
	// Pre-scan local items in this block (Rust items in a block are visible across the whole block).
	var savedGlobs []*syntax.Path
	var savedTypes map[string]any
	var savedFns map[string]*syntax.FnItem
	if sc != nil {
		savedGlobs = sc.localGlobs
		setLocalType := func(name string, val any) {
			if savedTypes == nil {
				savedTypes = map[string]any{}
			}
			if _, already := savedTypes[name]; !already {
				savedTypes[name] = sc.localTypes[name]
			}
			sc.localTypes[name] = val
		}
		for _, st := range b.Stmts {
			if is, ok := st.(*syntax.ItemStmt); ok && is.Item != nil {
				switch it := is.Item.(type) {
				case *syntax.FnItem:
					if savedFns == nil {
						savedFns = map[string]*syntax.FnItem{}
					}
					if _, already := savedFns[it.Name]; !already {
						savedFns[it.Name] = sc.localFns[it.Name]
					}
					sc.localFns[it.Name] = it
				case *syntax.UseItem:
					collectGlobPathsR3(it.Tree, nil, &sc.localGlobs)
					ck.collectExplicitUseEntitiesR3(it.Tree, nil, setLocalType)
				case *syntax.StructItem:
					setLocalType(it.Name, it)
				case *syntax.EnumItem:
					setLocalType(it.Name, it)
				case *syntax.TypeAliasItem:
					setLocalType(it.Name, it)
				case *syntax.TraitItem:
					setLocalType(it.Name, it)
				}
			}
		}
		defer func() {
			sc.localGlobs = savedGlobs
			for k, prev := range savedTypes {
				if prev == nil {
					delete(sc.localTypes, k)
				} else {
					sc.localTypes[k] = prev
				}
			}
			for k, prev := range savedFns {
				if prev == nil {
					delete(sc.localFns, k)
				} else {
					sc.localFns[k] = prev
				}
			}
		}()
	}

	for i, st := range b.Stmts {
		ck.walkStmtTypesR3(st, sc, macroDepth)
		// Block-level statement-following checks (uninferred let bindings).
		if ls, ok := st.(*syntax.LetStmt); ok && sc != nil {
			rest := b.Stmts[i+1:]
			ck.checkLetAmbigAfterR3(ls, rest, sc)
		}
	}
}

func (ck *checker) walkStmtTypesR3(st syntax.Stmt, sc *fnScopeR3, macroDepth int) {
	switch s := st.(type) {
	case *syntax.LetStmt:
		if s.Init != nil {
			ck.walkExprTypesR3(s.Init, sc, macroDepth)
		}
		if s.Else != nil {
			ck.walkBlockTypesR3(s.Else, sc, macroDepth)
		}
		ck.checkOrPatModesE0409(s.Pat)
		if sc != nil {
			ck.checkLetTypeMismatchE0308(s, sc)
			if ip, ok := s.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
				sc.shadowed[ip.Name] = true
				delete(sc.ambigNumSeqs, ip.Name)
				delete(sc.rawPtrVars, ip.Name)
				delete(sc.fnInferVars, ip.Name)
				delete(sc.unitShadowVars, ip.Name)
				delete(sc.varSynTypes, ip.Name)
				if s.Type != nil {
					sc.constrainedVars[ip.Name] = true
					sc.varSynTypes[ip.Name] = s.Type
					if isFnPtrWithInferParamR3(s.Type) {
						sc.fnInferVars[ip.Name] = true
					}
				} else if s.Init != nil {
					if kind := ck.isAmbigNumSeqExpr(s.Init); kind != "" {
						sc.ambigNumSeqs[ip.Name] = kind
					}
					if ptrDesc := ck.rawPtrExprDescR3(s.Init); ptrDesc != "" {
						sc.rawPtrVars[ip.Name] = ptrDesc
					}
					if ck.isBoxTraitUnitCallR3(s.Init) {
						sc.unitShadowVars[ip.Name] = true
					}
					if ce, ok := unparenExpr(s.Init).(*syntax.CastExpr); ok && ce.Type != nil {
						sc.varSynTypes[ip.Name] = ce.Type
					}
				}
			}
		}
	case *syntax.ExprStmt:
		if s.Expr != nil {
			ck.walkExprTypesR3(s.Expr, sc, macroDepth)
		}
	case *syntax.ItemStmt:
		if s.Item != nil {
			if ta, ok := s.Item.(*syntax.TypeAliasItem); ok && sc != nil {
				sc.localTypes[ta.Name] = true
			}
			ck.walkItemsTypesR3([]syntax.Item{s.Item}, ck.mod)
		}
	case *syntax.MacroStmt:
		if s.Mac != nil {
			ck.checkDebugAssertEqCyclicAssocE0308(s.Mac, sc)
		}
		if macroDepth < 4 && s.Mac != nil {
			var ex stmtExpansion
			ck.quiet(func() { ex = ck.in.expandStmtMacro(s.Mac, ck.frame()) })
			if ex.expr != nil {
				ck.walkExprTypesR3(ex.expr, sc, macroDepth+1)
			}
			for _, est := range ex.stmts {
				ck.walkStmtTypesR3(est, sc, macroDepth+1)
			}
		}
	}
}

func (ck *checker) walkExprTypesR3(e syntax.Expr, sc *fnScopeR3, macroDepth int) {
	if e == nil {
		return
	}
	// Run expression-level checks first.
	switch x := e.(type) {
	case *syntax.CastExpr:
		ck.checkCastUnsizedE0620(x, sc)
		ck.checkCastThinToFatE0607(x)
		ck.checkSumCastE0282(x)
	case *syntax.CallExpr:
		ck.checkVariadicCallE0617(x)
		ck.checkEdPre2021TypeParamMethodE0599(x)
		ck.checkBacktraceMissingAssocE0599(x)
		ck.checkNoneForImplTraitParamE0283(x)
		ck.checkMultiImplCallE0283(x)
		ck.checkUninferredConstGenericCallE0284(x, sc)
		ck.checkClosureInArrayCallE0282(x)
		ck.checkCallDivergingE0282(x)
		ck.checkSwapTransmuteInferE0282(x)
		ck.checkCallArgMismatchE0308(x, sc)
		ck.checkSelfCtorArgE0308(x, sc)
	case *syntax.PathExpr:
		ck.checkQSelfInferAmbigE0283(x)
	case *syntax.StructExpr:
		ck.checkGatVariantStructInferE0282(x, sc)
		ck.checkStructFieldMismatchE0308(x, sc)
	case *syntax.UnaryExpr:
		if x.Op == "*" {
			ck.checkDerefE0614(x)
		}
	case *syntax.AssignExpr:
		if x.Op != "=" {
			ck.checkCompoundAssignE0368(x, sc)
		} else {
			ck.checkShadowedBorrowMutAssignE0308(x)
		}
	case *syntax.MethodCallExpr:
		ck.checkAmbigNumericMethodE0689(x, sc)
		ck.checkShadowedGlobTraitMethodE0599(x, sc)
		ck.checkOpaqueMissingBoundMethodE0599(x)
		ck.checkTraitSelfImplicitSizedMethodE0599(x, sc)
		ck.checkIterFilterClosureMismatchE0599(x)
		ck.checkBoxRcShadowedMethodE0599(x, sc)
		ck.checkFnInferVsHRTBImplE0599(x, sc)
		ck.checkMapGetIntoE0283(x)
		ck.checkMultiImplMethodE0283(x, sc)
		ck.checkProjectionOnlyTraitParamE0284(x)
		ck.checkNoneForImplTraitMethodE0283(x)
		ck.checkOrElseDivergingUnwrapE0282(x)
		ck.checkUnconstrainedTraitParamMethodE0282(x)
		ck.checkPhantomStructMethodE0282(x)
		ck.checkMethodArgMismatchE0308(x, sc)
	case *syntax.FieldExpr:
		ck.checkBoxRcShadowedFieldE0609(x, sc)
	case *syntax.IndexExpr:
		ck.checkIndexTypeMismatchE0308(x)
	case *syntax.TryExpr:
		ck.checkCollectOrIntoTryE0283(x)
	case *syntax.IfExpr:
		ck.checkRefutableSlicePatIntoE0282(x)
		ck.checkIfBranchMismatchE0308(x)
	case *syntax.MatchExpr:
		ck.checkMatchRangePatE0308(x)
		ck.checkMatchHrtbArmsE0308(x, sc)
	case *syntax.ArrayExpr:
		ck.checkArrayFnPtrSigE0308(x)
	case *syntax.ForExpr:
		ck.checkForEmptyIterE0282(x)
	case *syntax.MacroExpr:
		ck.checkOffsetOfInferE0282(x.Mac)
		ck.checkDebugAssertEqCyclicAssocE0308(x.Mac, sc)
	case *syntax.ReturnExpr:
		ck.checkReturnAssocMismatchE0308(x, sc)
	}

	// Recurse into children.
	switch x := e.(type) {
	case *syntax.ParenExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.UnaryExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.RefExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.BinaryExpr:
		ck.walkExprTypesR3(x.L, sc, macroDepth)
		ck.walkExprTypesR3(x.R, sc, macroDepth)
	case *syntax.AssignExpr:
		ck.walkExprTypesR3(x.L, sc, macroDepth)
		ck.walkExprTypesR3(x.R, sc, macroDepth)
	case *syntax.CastExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.TypeAscribeExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.CallExpr:
		ck.walkExprTypesR3(x.Fn, sc, macroDepth)
		for _, a := range x.Args {
			ck.walkExprTypesR3(a, sc, macroDepth)
		}
	case *syntax.MethodCallExpr:
		ck.walkExprTypesR3(x.Recv, sc, macroDepth)
		for _, a := range x.Args {
			ck.walkExprTypesR3(a, sc, macroDepth)
		}
	case *syntax.FieldExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.IndexExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
		ck.walkExprTypesR3(x.Index, sc, macroDepth)
	case *syntax.TryExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.AwaitExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.RangeExpr:
		ck.walkExprTypesR3(x.Lo, sc, macroDepth)
		ck.walkExprTypesR3(x.Hi, sc, macroDepth)
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			ck.walkExprTypesR3(el, sc, macroDepth)
		}
	case *syntax.ArrayExpr:
		for _, el := range x.Elems {
			ck.walkExprTypesR3(el, sc, macroDepth)
		}
	case *syntax.ArrayRepeatExpr:
		ck.walkExprTypesR3(x.Elem, sc, macroDepth)
		ck.walkExprTypesR3(x.Len, sc, macroDepth)
	case *syntax.StructExpr:
		for _, f := range x.Fields {
			ck.walkExprTypesR3(f.Value, sc, macroDepth)
		}
		ck.walkExprTypesR3(x.Base, sc, macroDepth)
	case *syntax.BlockExpr:
		ck.walkBlockTypesR3(x, sc, macroDepth)
	case *syntax.IfExpr:
		ck.walkExprTypesR3(x.Cond, sc, macroDepth)
		ck.walkBlockTypesR3(x.Then, sc, macroDepth)
		ck.walkExprTypesR3(x.Else, sc, macroDepth)
	case *syntax.LetExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.MatchExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
		for _, arm := range x.Arms {
			ck.walkExprTypesR3(arm.Guard, sc, macroDepth)
			ck.walkExprTypesR3(arm.Body, sc, macroDepth)
		}
	case *syntax.LoopExpr:
		ck.walkBlockTypesR3(x.Body, sc, macroDepth)
	case *syntax.WhileExpr:
		ck.walkExprTypesR3(x.Cond, sc, macroDepth)
		ck.walkBlockTypesR3(x.Body, sc, macroDepth)
	case *syntax.ForExpr:
		ck.walkExprTypesR3(x.Iter, sc, macroDepth)
		ck.walkBlockTypesR3(x.Body, sc, macroDepth)
	case *syntax.ClosureExpr:
		ck.walkExprTypesR3(x.Body, sc, macroDepth)
	case *syntax.ReturnExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.BreakExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.YieldExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.YeetExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.BoxExpr:
		ck.walkExprTypesR3(x.X, sc, macroDepth)
	case *syntax.BuiltinExpr:
		for _, a := range x.Args {
			ck.walkExprTypesR3(a, sc, macroDepth)
		}
		if x.Fmt != nil {
			ck.walkExprTypesR3(x.Fmt, sc, macroDepth)
		}
	case *syntax.FormatArgsExpr:
		for _, a := range x.Args {
			ck.walkExprTypesR3(a, sc, macroDepth)
		}
	case *syntax.MacroExpr:
		if macroDepth < 4 && x.Mac != nil {
			var ex syntax.Expr
			ck.quiet(func() { ex = ck.in.expandExprMacro(x.Mac, ck.frame()) })
			if ex != nil {
				ck.walkExprTypesR3(ex, sc, macroDepth+1)
			}
		}
	}
}

// ============================================================================
// Batch 1.1: E0620 — cast to unsized type
// ============================================================================

func (ck *checker) checkCastUnsizedE0620(e *syntax.CastExpr, sc *fnScopeR3) {
	if e == nil || e.Type == nil {
		return
	}
	// Skip bare single-segment PathType shadowed by a local `type` alias (e.g. `type Fn = *mut ()`).
	if pt, ok := unparenType(e.Type).(*syntax.PathType); ok && pt.Path != nil && !pt.Path.Global && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
		nm := pt.Path.Segments[0].Name
		if ck.blockItemNamed(nm) || (sc != nil && sc.localTypes[nm] != nil) {
			return
		}
		// In Rust 2021+, bare trait names without `dyn` cannot be valid trait-object types;
		// only `Fn` shadowed by a local alias inside a macro/static can reach here.
		if nm == "Fn" || nm == "FnMut" || nm == "FnOnce" {
			return
		}
	}
	u := ck.unsizedTyOpt(e.Type, true)
	if u == nil {
		return
	}
	from := ck.exprTys[e.X]
	if from == nil {
		from = ck.exprTys[unparenExpr(e.X)]
	}
	fromStr := "_"
	if from != nil {
		fromStr = diagTypeName(from)
	}
	ck.errorf(startPos(e.X), "E0620", "cast to unsized type: `%s` as `%s`", fromStr, diagTypeName(u))
}

// ============================================================================
// Batch 1.2: E0607 — cannot cast thin pointer to wide pointer
// ============================================================================

func (ck *checker) checkCastThinToFatE0607(e *syntax.CastExpr) {
	if e == nil || e.Type == nil {
		return
	}
	pt, ok := unparenType(e.Type).(*syntax.PtrType)
	if !ok || pt.Elem == nil {
		return
	}
	targetElemSyn := unparenType(pt.Elem)
	isSliceTarget := false
	isStrTarget := false
	var sliceTargetElemSyn syntax.Type
	switch te := targetElemSyn.(type) {
	case *syntax.SliceType:
		isSliceTarget = true
		sliceTargetElemSyn = te.Elem
	case *syntax.PathType:
		if te.Path != nil && len(te.Path.Segments) == 1 && !te.Path.Global && te.Path.QSelf == nil && te.Path.Segments[0].Name == "str" {
			isStrTarget = true
		} else {
			var rt *Ty
			ck.quiet(func() { rt = ck.resolve(targetElemSyn) })
			if rt.known() && rt.Def == strDef {
				isStrTarget = true
			}
		}
	}
	if !isSliceTarget && !isStrTarget {
		return
	}
	from := ck.exprTys[e.X]
	if from == nil {
		from = ck.exprTys[unparenExpr(e.X)]
	}
	if !from.known() || from.Def != ptrDef || len(from.Args) != 1 || from.Args[0] == nil {
		return
	}
	srcElem := from.Args[0]
	if !srcElem.known() {
		return
	}
	// If srcElem is itself unsized (wide pointer -> wide pointer), casting is valid.
	if ck.unsizedComponent(srcElem, 0, true) != nil {
		return
	}
	// If srcElem is a type parameter or unknown/unresolved, skip conservatively.
	if srcElem.K == TyParam || srcElem.K == TyDyn {
		return
	}
	// For `*const [B]` / `*mut [B]`, `*const [B; N]` unsizes validly when element types match.
	if isSliceTarget && srcElem.Def == arrayDef && len(srcElem.Args) >= 1 {
		var wantElem *Ty
		ck.quiet(func() { wantElem = ck.resolve(sliceTargetElemSyn) })
		haveElem := srcElem.Args[0]
		if !haveElem.known() || !wantElem.known() {
			return
		}
		if sameConcreteTyR3(haveElem, wantElem) {
			return
		}
	}
	// Also skip structs with type args that might have a hidden unsized tail (already checked by unsizedComponent,
	// but skip if any field type didn't resolve).
	if srcElem.Def.Kind == TDStruct && len(srcElem.Def.Fields) > 0 {
		last := &srcElem.Def.Fields[len(srcElem.Def.Fields)-1]
		if ft := ck.fieldTy(srcElem.Def, last, srcElem.Args); ft == nil {
			return
		}
	}
	var toTy *Ty
	ck.quiet(func() { toTy = ck.resolve(e.Type) })
	toStr := "*const [..]"
	if toTy != nil {
		toStr = diagTypeName(toTy)
	}
	ck.errorf(startPos(e.X), "E0607", "cannot cast thin pointer `%s` to wide pointer `%s`", diagTypeName(from), toStr)
}

func sameConcreteTyR3(a, b *Ty) bool {
	if a == nil || b == nil {
		return true
	}
	if a.K != b.K {
		return false
	}
	if a.K == TyDef {
		if a.Def != b.Def {
			return false
		}
		if a.Mut != b.Mut {
			return false
		}
		if len(a.Args) != len(b.Args) {
			return false
		}
		for i := range a.Args {
			if !sameConcreteTyR3(a.Args[i], b.Args[i]) {
				return false
			}
		}
		return true
	}
	return a.Name == b.Name
}

// ============================================================================
// Batch 1.3: E0617 — can't pass type to variadic function
// ============================================================================

func (ck *checker) checkVariadicCallE0617(e *syntax.CallExpr) {
	if e == nil || len(e.Args) == 0 {
		return
	}
	fixedParams := -1
	if pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr); ok && pe.Path != nil {
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		if fd, ok := ent.(*FnDef); ok && fd != nil && fd.Item != nil && fd.Item.Sig.Variadic {
			fixedParams = len(fd.Item.Sig.Params)
		}
	}
	if fixedParams < 0 {
		return
	}
	for i := fixedParams; i < len(e.Args); i++ {
		arg := e.Args[i]
		at := ck.exprTys[arg]
		if at == nil {
			at = ck.exprTys[unparenExpr(arg)]
		}
		if at.known() {
			d := at.Def
			if d == f32Def || d == boolDef || (isIntDef(d) && (d.Name == "i8" || d.Name == "u8" || d.Name == "i16" || d.Name == "u16")) {
				ck.errorf(startPos(arg), "E0617", "can't pass `%s` to variadic function", diagTypeName(at))
				continue
			}
			if d == fnItemDef {
				ck.errorf(startPos(arg), "E0617", "can't pass a function item to a variadic function")
				continue
			}
		}
		// Fallback: direct path to a function item (e.g. extern fn like `printf`).
		if pe, ok := unparenExpr(arg).(*syntax.PathExpr); ok && pe.Path != nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
			if _, ok := ent.(*FnDef); ok {
				ck.errorf(startPos(arg), "E0617", "can't pass a function item to a variadic function")
			}
		}
	}
}

// ============================================================================
// Batch 1.4: E0614 — type cannot be dereferenced
// ============================================================================

func (ck *checker) checkDerefE0614(e *syntax.UnaryExpr) {
	if e == nil || e.Op != "*" {
		return
	}
	inner := unparenExpr(e.X)
	xt := ck.exprTys[e.X]
	if xt == nil {
		xt = ck.exprTys[inner]
	}
	if isNever(xt) {
		ck.errorf(e.Pos, "E0614", "type `!` cannot be dereferenced")
		return
	}
	switch inner.(type) {
	case *syntax.ReturnExpr, *syntax.BreakExpr, *syntax.ContinueExpr:
		ck.errorf(e.Pos, "E0614", "type `!` cannot be dereferenced")
		return
	}
	if !xt.known() {
		// Direct path to a function item (when exprTys wasn't populated).
		if pe, ok := inner.(*syntax.PathExpr); ok && pe.Path != nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
			if _, ok := ent.(*FnDef); ok {
				ck.errorf(e.Pos, "E0614", "type `fn` cannot be dereferenced")
				return
			}
		}
		return
	}
	d := xt.Def
	switch {
	case d == fnItemDef || d == fnPtrDef || d == closureDef ||
		d == tupleDef || d == arrayDef || d == sliceDef || d == strDef ||
		d == optionDef || d == resultDef:
		ck.errorf(e.Pos, "E0614", "type `%s` cannot be dereferenced", diagTypeName(xt))
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main &&
		(d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion):
		if ck.closedCrate() && !ck.hasDeref(d) && !d.hasUnresolvedTraitImpl && !d.hasRefImpls && !ck.hasBlanketDerefR3() {
			ck.errorf(e.Pos, "E0614", "type `%s` cannot be dereferenced", diagTypeName(xt))
		}
	}
}

func (ck *checker) hasBlanketDerefR3() bool {
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait != nil && (im.Trait.Name == "Deref" || im.Trait.Name == "DerefMut") {
			return true
		}
	}
	return false
}

// ============================================================================
// Batch 1.5: E0368 — binary assignment operation cannot be applied to type
// ============================================================================

var compoundAssignTrait = map[string]string{
	"+=":  "AddAssign",
	"-=":  "SubAssign",
	"*=":  "MulAssign",
	"/=":  "DivAssign",
	"%=":  "RemAssign",
	"&=":  "BitAndAssign",
	"|=":  "BitOrAssign",
	"^=":  "BitXorAssign",
	"<<=": "ShlAssign",
	">>=": "ShrAssign",
}

func (ck *checker) rawPtrExprDescR3(e syntax.Expr) string {
	e = unparenExpr(e)
	mc, ok := e.(*syntax.MethodCallExpr)
	if !ok || (mc.Method != "as_ptr" && mc.Method != "as_mut_ptr") || len(mc.Args) != 0 {
		return ""
	}
	rt := stripRefs(ck.exprTys[mc.Recv])
	if !rt.known() {
		return ""
	}
	if rt.Def == arrayDef || rt.Def == sliceDef || rt.Def == vecDef || rt.Def == strDef || rt.Def == stringDef {
		if mc.Method == "as_mut_ptr" {
			return "*mut _"
		}
		return "*const _"
	}
	return ""
}

func (ck *checker) checkCompoundAssignE0368(e *syntax.AssignExpr, sc *fnScopeR3) {
	traitName, ok := compoundAssignTrait[e.Op]
	if !ok {
		return
	}
	lt := ck.exprTys[e.L]
	if lt == nil {
		lt = ck.exprTys[unparenExpr(e.L)]
	}
	if lt == nil {
		if sc != nil {
			if pe, ok := unparenExpr(e.L).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
				if desc := sc.rawPtrVars[pe.Path.Segments[0].Name]; desc != "" {
					ck.errorf(startPos(e.L), "E0368", "binary assignment operation `%s` cannot be applied to type `%s`", e.Op, desc)
				}
			}
		}
		return
	}
	if lt.K == TyParam && ck.isGeneric(lt.Name) {
		if ck.paramHasAssignTraitBoundR3(lt.Name, traitName) {
			return
		}
		ck.errorf(startPos(e.L), "E0368", "binary assignment operation `%s` cannot be applied to type `%s`", e.Op, lt.Name)
		return
	}
	if !lt.known() {
		return
	}
	d := lt.Def
	isArith := e.Op == "+=" || e.Op == "-=" || e.Op == "*=" || e.Op == "/=" || e.Op == "%="
	isBit := e.Op == "&=" || e.Op == "|=" || e.Op == "^="
	isShift := e.Op == "<<=" || e.Op == ">>="

	switch {
	case isIntDef(d) || d == litIntDef:
		return
	case isFloatDef(d) || d == litFloatDef:
		if isBit || isShift {
			ck.errorf(startPos(e.L), "E0368", "binary assignment operation `%s` cannot be applied to type `%s`", e.Op, diagTypeName(lt))
		}
		return
	case d == boolDef:
		if isArith || isShift {
			ck.errorf(startPos(e.L), "E0368", "binary assignment operation `%s` cannot be applied to type `%s`", e.Op, diagTypeName(lt))
		}
		return
	case d == stringDef:
		if e.Op != "+=" {
			ck.errorf(startPos(e.L), "E0368", "binary assignment operation `%s` cannot be applied to type `%s`", e.Op, diagTypeName(lt))
		}
		return
	case d == charDef || d == strDef || d == ptrDef || d == tupleDef || d == arrayDef ||
		d == sliceDef || d == fnItemDef || d == fnPtrDef || d == closureDef ||
		d == optionDef || d == resultDef || d == vecDef:
		ck.errorf(startPos(e.L), "E0368", "binary assignment operation `%s` cannot be applied to type `%s`", e.Op, diagTypeName(lt))
		return
	case d == refDef:
		// Orphan rule forbids implementing foreign `*Assign` traits for `&[mut] Primitive/Std`.
		pt := lt.arg(0)
		if pt.known() && isStdNoAssignRefPointeeR3(pt.Def) {
			ck.errorf(startPos(e.L), "E0368", "binary assignment operation `%s` cannot be applied to type `%s`", e.Op, diagTypeName(lt))
		}
		return
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main &&
		(d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion):
		if ck.closedCrate() && !d.hasUnresolvedTraitImpl &&
			!ck.hasTraitImplByNameR3(d, traitName) && !ck.hasBlanketTraitImplByNameR3(traitName) {
			ck.errorf(startPos(e.L), "E0368", "binary assignment operation `%s` cannot be applied to type `%s`", e.Op, diagTypeName(lt))
		}
	}
}

func isStdNoAssignRefPointeeR3(d *TypeDef) bool {
	return isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef ||
		d == strDef || d == stringDef || d == vecDef || d == ptrDef ||
		d == tupleDef || d == arrayDef || d == sliceDef ||
		d == optionDef || d == resultDef || d == fnPtrDef || d == fnItemDef
}

func (ck *checker) paramHasAssignTraitBoundR3(param, traitName string) bool {
	tr := ck.stdTrait("ops", traitName)
	if tr != nil && ck.paramBoundsMayTransitive(param, tr) {
		return true
	}
	// Also check by name across genericDecls in case trait was imported or unresolved.
	for _, g := range ck.genericDecls {
		for _, p := range g.Params {
			if p.Name == param {
				if ck.boundsMayMentionTraitR3(p.Bounds, traitName) {
					return true
				}
			}
		}
		for _, w := range g.Where {
			if bareParam(w.Type) == param {
				if ck.boundsMayMentionTraitR3(w.Bounds, traitName) {
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) boundsMayMentionTraitR3(bs []syntax.Bound, traitName string) bool {
	for _, b := range bs {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1].Name
		if last == traitName {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil) })
		if ent == nil {
			// Unresolved external trait might have AddAssign as supertrait!
			return true
		}
		if tr, ok := ent.(*TraitDef); ok && tr != nil {
			if ck.traitSuperMentionsR3(tr, traitName, 0) {
				return true
			}
		}
	}
	return false
}

func (ck *checker) traitSuperMentionsR3(tr *TraitDef, traitName string, depth int) bool {
	if tr == nil || depth > 8 {
		return false
	}
	if tr.Name == traitName {
		return true
	}
	if tr.Item == nil {
		return false
	}
	return ck.boundsMayMentionTraitR3(tr.Item.Supertraits, traitName)
}

func (ck *checker) hasTraitImplByNameR3(d *TypeDef, traitName string) bool {
	for _, im := range d.Impls {
		if im.Trait != nil && im.Trait.Name == traitName {
			return true
		}
	}
	return false
}

func (ck *checker) hasBlanketTraitImplByNameR3(traitName string) bool {
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait != nil && im.Trait.Name == traitName {
			return true
		}
	}
	return false
}

// ============================================================================
// Batch 1.6: E0689 — can't call method on ambiguous numeric type
// ============================================================================

// numericInherentOnlyMethods are inherent methods on numeric primitives that are
// NOT prelude trait methods (unlike clone, to_string, cmp, min, max, clamp, eq,
// partial_cmp, default, from, into, try_into, fmt, hash, etc.).
var numericInherentOnlyMethods = map[string]bool{
	"abs": true, "abs_diff": true, "signum": true, "pow": true, "powi": true, "powf": true,
	"recip": true, "sqrt": true, "cbrt": true, "hypot": true,
	"sin": true, "cos": true, "tan": true, "asin": true, "acos": true, "atan": true, "atan2": true,
	"sinh": true, "cosh": true, "tanh": true, "asinh": true, "acosh": true, "atanh": true,
	"exp": true, "exp2": true, "exp_m1": true, "ln": true, "ln_1p": true, "log": true, "log2": true, "log10": true,
	"floor": true, "ceil": true, "round": true, "round_ties_even": true, "trunc": true, "fract": true,
	"is_nan": true, "is_infinite": true, "is_finite": true, "is_subnormal": true, "is_normal": true,
	"is_sign_positive": true, "is_sign_negative": true, "is_positive": true, "is_negative": true,
	"to_degrees": true, "to_radians": true, "mul_add": true, "copysign": true, "classify": true,
	"to_bits": true, "to_be": true, "to_le": true, "to_be_bytes": true, "to_le_bytes": true, "to_ne_bytes": true,
	"swap_bytes": true, "reverse_bits": true, "leading_zeros": true, "trailing_zeros": true,
	"leading_ones": true, "trailing_ones": true, "count_ones": true, "count_zeros": true,
	"rotate_left": true, "rotate_right": true, "div_euclid": true, "rem_euclid": true,
	"ilog": true, "ilog2": true, "ilog10": true, "isqrt": true, "midpoint": true,
	"is_power_of_two": true, "next_power_of_two": true, "next_multiple_of": true,
	"div_ceil": true, "div_floor": true, "unsigned_abs": true, "cast_signed": true, "cast_unsigned": true,
	"checked_add": true, "checked_sub": true, "checked_mul": true, "checked_div": true, "checked_rem": true,
	"checked_neg": true, "checked_abs": true, "checked_pow": true, "checked_shl": true, "checked_shr": true,
	"wrapping_add": true, "wrapping_sub": true, "wrapping_mul": true, "wrapping_div": true, "wrapping_rem": true,
	"wrapping_neg": true, "wrapping_abs": true, "wrapping_pow": true, "wrapping_shl": true, "wrapping_shr": true,
	"saturating_add": true, "saturating_sub": true, "saturating_mul": true, "saturating_div": true,
	"saturating_neg": true, "saturating_abs": true, "saturating_pow": true,
	"overflowing_add": true, "overflowing_sub": true, "overflowing_mul": true, "overflowing_div": true,
	"overflowing_rem": true, "overflowing_neg": true, "overflowing_abs": true, "overflowing_pow": true,
	"overflowing_shl": true, "overflowing_shr": true,
	"strict_add": true, "strict_sub": true, "strict_mul": true, "strict_div": true,
}

func isNumericInherentMethodR3(name string, isFloat bool) bool {
	if numericInherentOnlyMethods[name] {
		return true
	}
	if isFloat && (name == "min" || name == "max" || name == "clamp") {
		return true
	}
	return false
}

func (ck *checker) checkAmbigNumericMethodE0689(mc *syntax.MethodCallExpr, sc *fnScopeR3) {
	if mc == nil || !ck.closedCrate() {
		return
	}
	// If any user trait/impl in the crate defines this method name, don't report E0689.
	if ck.in.g.userMethods[mc.Method] {
		// Check if any user trait defines it.
		for _, im := range ck.in.g.userImpls {
			if im.Trait != nil {
				if _, ok := im.Trait.Fns[mc.Method]; ok {
					return
				}
			}
		}
		for _, im := range ck.in.g.blanketImpls {
			if im.Trait != nil {
				if _, ok := im.Trait.Fns[mc.Method]; ok {
					return
				}
			}
		}
	}

	// Case A: direct unsuffixed numeric literal receiver: `(3.).recip()`, `(1.0).pow(1.0)`, `4.signum()`.
	if kind, isFloat := unsuffixedNumLitKind(mc.Recv); kind != "" {
		if isNumericInherentMethodR3(mc.Method, isFloat) {
			ck.errorf(mc.Pos, "E0689", "can't call method `%s` on ambiguous numeric type `%s`", mc.Method, kind)
			return
		}
	}

	// Case B: iterator adapter closure over an ambiguous numeric range/vec/array:
	// `(0..10).filter(|&v| v.pow(2) > 0)` or `let v = vec![0, 1, 2]; v.iter().filter(|&&v| v.pow(2) > 0)`.
	switch mc.Method {
	case "filter", "map", "for_each", "any", "all", "find", "position", "rposition", "take_while", "skip_while", "filter_map", "flat_map":
		if len(mc.Args) == 1 {
			if cl, ok := unparenExpr(mc.Args[0]).(*syntax.ClosureExpr); ok && len(cl.Params) == 1 && cl.Params[0].Type == nil {
				if kind := ck.ambigNumIterElemKind(mc.Recv, sc); kind != "" {
					if pname := closureParamBindNameR3(cl.Params[0].Pat); pname != "" {
						isFloat := kind == "{float}"
						ck.checkClosureAmbigParamMethodE0689(cl.Body, pname, kind, isFloat)
					}
				}
			}
		}
	}
}

func unsuffixedNumLitKind(e syntax.Expr) (string, bool) {
	e = unparenExpr(e)
	if u, ok := e.(*syntax.UnaryExpr); ok && u.Op == "-" {
		e = unparenExpr(u.X)
	}
	lit, ok := e.(*syntax.LitExpr)
	if !ok || lit.Suffix != "" {
		return "", false
	}
	if lit.Kind == syntax.LitInt {
		return "{integer}", false
	}
	if lit.Kind == syntax.LitFloat {
		return "{float}", true
	}
	return "", false
}

func (ck *checker) isAmbigNumSeqExpr(e syntax.Expr) string {
	e = unparenExpr(e)
	switch x := e.(type) {
	case *syntax.ArrayExpr:
		if len(x.Elems) == 0 {
			return ""
		}
		var kind string
		for _, el := range x.Elems {
			k, _ := unsuffixedNumLitKind(el)
			if k == "" {
				return ""
			}
			if kind == "" {
				kind = k
			} else if kind != k {
				return ""
			}
		}
		return kind
	case *syntax.MacroExpr:
		if x.Mac != nil && x.Mac.Path != nil && len(x.Mac.Path.Segments) > 0 {
			name := x.Mac.Path.Segments[len(x.Mac.Path.Segments)-1].Name
			if name == "vec" {
				var ex syntax.Expr
				ck.quiet(func() { ex = ck.in.expandExprMacro(x.Mac, ck.frame()) })
				if ex != nil {
					return ck.findAmbigArrayInVecExpansion(ex)
				}
			}
		}
	}
	return ""
}

func (ck *checker) findAmbigArrayInVecExpansion(e syntax.Expr) string {
	var found string
	visitSyntax(e, func(n any) bool {
		if found != "" {
			return false
		}
		if ae, ok := n.(*syntax.ArrayExpr); ok && len(ae.Elems) > 0 {
			if k := ck.isAmbigNumSeqExpr(ae); k != "" {
				found = k
				return false
			}
		}
		return true
	})
	return found
}

func (ck *checker) ambigNumIterElemKind(recv syntax.Expr, sc *fnScopeR3) string {
	recv = unparenExpr(recv)
	switch x := recv.(type) {
	case *syntax.RangeExpr:
		if x.Lo != nil && x.Hi != nil {
			k1, _ := unsuffixedNumLitKind(x.Lo)
			k2, _ := unsuffixedNumLitKind(x.Hi)
			if k1 != "" && k1 == k2 {
				return k1
			}
		}
	case *syntax.MethodCallExpr:
		switch x.Method {
		case "iter", "iter_mut", "into_iter":
			inner := unparenExpr(x.Recv)
			if k := ck.isAmbigNumSeqExpr(inner); k != "" {
				return k
			}
			if sc != nil {
				if pe, ok := inner.(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
					name := pe.Path.Segments[0].Name
					if !sc.constrainedVars[name] {
						if k := sc.ambigNumSeqs[name]; k != "" {
							return k
						}
					}
				}
			}
		case "rev", "copied", "cloned", "skip", "take", "step_by":
			return ck.ambigNumIterElemKind(x.Recv, sc)
		}
	}
	return ""
}

func closureParamBindNameR3(p syntax.Pat) string {
	for {
		switch x := p.(type) {
		case *syntax.RefPat:
			p = x.Elem
		case *syntax.IdentPat:
			if x.Name != "_" && x.Sub == nil {
				return x.Name
			}
			return ""
		default:
			return ""
		}
	}
}

func (ck *checker) checkClosureAmbigParamMethodE0689(body syntax.Expr, paramName, kind string, isFloat bool) {
	if body == nil {
		return
	}
	visitSyntax(body, func(n any) bool {
		mc, ok := n.(*syntax.MethodCallExpr)
		if !ok {
			return true
		}
		pe, ok := unparenExpr(mc.Recv).(*syntax.PathExpr)
		if !ok || !isSimpleIdentPath(pe.Path) || pe.Path.Segments[0].Name != paramName {
			return true
		}
		if isNumericInherentMethodR3(mc.Method, isFloat) && !ck.userTraitDefinesMethodR3(mc.Method) {
			ck.errorf(mc.Pos, "E0689", "can't call method `%s` on ambiguous numeric type `%s`", mc.Method, kind)
		}
		return true
	})
}

func (ck *checker) userTraitDefinesMethodR3(method string) bool {
	if !ck.in.g.userMethods[method] {
		return false
	}
	for _, im := range ck.in.g.userImpls {
		if im.Trait != nil {
			if _, ok := im.Trait.Fns[method]; ok {
				return true
			}
		}
	}
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait != nil {
			if _, ok := im.Trait.Fns[method]; ok {
				return true
			}
		}
	}
	return false
}

// Keep strings imported for upcoming batches.
var _ = strings.HasPrefix

// ============================================================================
// Batch 2A: E0599 rules
// ============================================================================

// collectGlobPathsR3 extracts glob target module paths from a UseTree.
func collectGlobPathsR3(t *syntax.UseTree, prefix []string, out *[]*syntax.Path) {
	if t == nil {
		return
	}
	cur := append(append([]string(nil), prefix...), t.Path...)
	if t.Glob {
		var segs []syntax.PathSegment
		global := false
		for i, s := range cur {
			if i == 0 && s == "" {
				global = true
				continue
			}
			segs = append(segs, syntax.PathSegment{Name: s})
		}
		if len(segs) > 0 {
			*out = append(*out, &syntax.Path{Pos: t.Pos, Global: global, Segments: segs})
		}
		return
	}
	for _, ch := range t.Children {
		collectGlobPathsR3(ch, cur, out)
	}
}

// collectExplicitUseEntitiesR3 records explicitly imported type-namespace names and their resolved targets.
func (ck *checker) collectExplicitUseEntitiesR3(t *syntax.UseTree, prefix []string, set func(string, any)) {
	if t == nil || t.Glob {
		return
	}
	cur := append(append([]string(nil), prefix...), t.Path...)
	if len(t.Children) > 0 {
		for _, ch := range t.Children {
			ck.collectExplicitUseEntitiesR3(ch, cur, set)
		}
		return
	}
	name := t.Rename
	if name == "" && len(cur) > 0 {
		name = cur[len(cur)-1]
	}
	if name == "" || name == "_" || name == "self" {
		return
	}
	var segs []syntax.PathSegment
	global := false
	for i, s := range cur {
		if i == 0 && s == "" {
			global = true
			continue
		}
		if s == "self" && i == len(cur)-1 && len(segs) > 0 {
			continue
		}
		segs = append(segs, syntax.PathSegment{Name: s})
	}
	var ent any = true
	if len(segs) > 0 {
		var resolved any
		ck.quiet(func() {
			resolved = ck.in.resolvePathIn(&syntax.Path{Pos: t.Pos, Global: global, Segments: segs}, nsType, ck.mod, nil)
		})
		if resolved != nil {
			ent = resolved
		}
	}
	set(name, ent)
}

// 2A.1: Pre-2021 edition `T::try_from()` / `T::try_into()` / `T::from_iter()` on a type parameter.
func (ck *checker) checkEdPre2021TypeParamMethodE0599(e *syntax.CallExpr) {
	if ck.in.g.edition == 0 || ck.in.g.edition >= syntax.Edition2021 {
		return
	}
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) != 2 {
		return
	}
	paramName := pe.Path.Segments[0].Name
	methodName := pe.Path.Segments[1].Name
	if !ck.isGeneric(paramName) {
		return
	}
	var traitName string
	switch methodName {
	case "try_from":
		traitName = "TryFrom"
	case "try_into":
		traitName = "TryInto"
	case "from_iter":
		traitName = "FromIterator"
	default:
		return
	}
	// Check if traitName is explicitly in scope in ck.mod (not via 2021 prelude).
	if _, ok := ck.mod.Types[traitName]; ok {
		return
	}
	for _, g := range ck.mod.Globs {
		if g != nil {
			var ent any
			ck.quiet(func() {
				ent = ck.in.resolvePathIn(&syntax.Path{Segments: []syntax.PathSegment{{Name: traitName}}}, nsType, ck.mod, nil)
			})
			if td, ok := ent.(*TraitDef); ok && td != nil && td.Mod != nil && td.Mod.Crate == ck.in.g.main {
				return
			}
		}
	}
	if ck.paramHasAssignTraitBoundR3(paramName, traitName) {
		return
	}
	ck.errorf(pe.Path.Segments[1].Pos, "E0599", "no associated function or constant named `%s` found for type parameter `%s` in the current scope", methodName, paramName)
}

// 2A.2: Shadowed glob-imported trait method (`pub use bar::*; struct T; ().f()` or
// `use crate::m::AnotherTrick as TryIntoU32; use crate::m::*; 3u8.try_into()`).
func (ck *checker) checkShadowedGlobTraitMethodE0599(mc *syntax.MethodCallExpr, sc *fnScopeR3) {
	if mc == nil || !ck.closedCrate() {
		return
	}
	m := mc.Method
	pre2021 := ck.in.g.edition != 0 && ck.in.g.edition < syntax.Edition2021
	// In edition >= 2021, TryInto::try_into is in the std prelude.
	if m == "try_into" && !pre2021 {
		return
	}
	// Skip std universal/prelude methods (other than edition<2021 try_into).
	if m != "try_into" && (universalTable[m] != nil || universalExtra[m] != nil) {
		return
	}
	// Find all user traits that define method `m` and check if any is ONLY glob-imported AND shadowed.
	shadowedCandidate := false
	unshadowedAvailable := false
	recvTy := ck.exprTys[mc.Recv]
	if recvTy == nil {
		recvTy = ck.exprTys[unparenExpr(mc.Recv)]
	}
	if recvTy != nil {
		base := stripRefs(recvTy)
		if base.known() {
			// If receiver has an inherent method `m` or std method `m`, skip.
			for _, im := range base.Def.Impls {
				if im.Trait == nil {
					if _, ok := im.Fns[m]; ok {
						return
					}
				}
			}
			key := stdMethodKey(base.Def)
			if key != "" && realStdMethods[key][m] && !(m == "try_into" && pre2021) {
				return
			}
		}
	}

	// Collect all traits defining `m` in user crate.
	traitsWithMethod := map[*TraitDef]bool{}
	for _, im := range ck.in.g.userImpls {
		if im.Trait != nil {
			if _, ok := im.Trait.Fns[m]; ok {
				traitsWithMethod[im.Trait] = true
			}
		}
	}
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait != nil {
			if _, ok := im.Trait.Fns[m]; ok {
				traitsWithMethod[im.Trait] = true
			}
		}
	}
	if len(traitsWithMethod) == 0 {
		return
	}

	// Check each trait with method `m`: is it in scope directly, or via glob, and is its name shadowed?
	for tr := range traitsWithMethod {
		// Check block-level binding first (takes precedence over module scope!).
		if sc != nil {
			if localEnt, hasLocal := sc.localTypes[tr.Name]; hasLocal {
				if localEnt == tr {
					unshadowedAvailable = true
					continue
				}
				if ck.traitInBlockGlobsR3(tr, sc) || ck.traitInModuleGlobsR3(tr, ck.mod) {
					shadowedCandidate = true
				}
				continue
			}
		}
		// Check direct visibility in current module (not via glob).
		if ent, ok := ck.mod.Types[tr.Name]; ok {
			if ent == tr {
				unshadowedAvailable = true
				continue
			}
			// Someone else occupies tr.Name in ck.mod! Check if tr is in one of ck.mod's globs.
			if ck.traitInModuleGlobsR3(tr, ck.mod) {
				shadowedCandidate = true
			}
		} else if ck.traitInBlockGlobsR3(tr, sc) || ck.traitInModuleGlobsR3(tr, ck.mod) {
			unshadowedAvailable = true
		}
	}

	if shadowedCandidate && !unshadowedAvailable {
		// Also make sure TryInto isn't explicitly imported in ed < 2021.
		if m == "try_into" {
			if _, ok := ck.mod.Types["TryInto"]; ok {
				return
			}
		}
		ck.errorf(mc.Pos, "E0599", "no method named `%s` found in the current scope", m)
	}
}

func (ck *checker) traitInModuleGlobsR3(tr *TraitDef, mod *Module) bool {
	if mod == nil {
		return false
	}
	for _, g := range mod.Globs {
		if g == nil || len(g.Path) == 0 {
			continue
		}
		var segs []syntax.PathSegment
		for _, s := range g.Path {
			segs = append(segs, syntax.PathSegment{Name: s})
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(&syntax.Path{Segments: segs}, nsType, mod, nil) })
		if targetMod, ok := ent.(*Module); ok && targetMod != nil {
			if ck.modExportsTraitR3(targetMod, tr, 0) {
				return true
			}
		}
	}
	return false
}

func (ck *checker) traitInBlockGlobsR3(tr *TraitDef, sc *fnScopeR3) bool {
	if sc == nil {
		return false
	}
	for _, p := range sc.localGlobs {
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsType, ck.mod, nil) })
		if targetMod, ok := ent.(*Module); ok && targetMod != nil {
			if ck.modExportsTraitR3(targetMod, tr, 0) {
				return true
			}
		}
	}
	return false
}

func (ck *checker) modExportsTraitR3(mod *Module, tr *TraitDef, depth int) bool {
	if mod == nil || depth > 5 {
		return false
	}
	if ent, ok := mod.Types[tr.Name]; ok {
		if ent == tr {
			return true
		}
		if ref, ok := ent.(*importRef); ok && ref != nil {
			var resolved any
			ck.quiet(func() { resolved = ck.in.resolveImport(ref, nsType) })
			if resolved == tr {
				return true
			}
		}
	}
	return false
}

// 2A.3: Calling method from a blanket impl with unsatisfied local trait bound on an opaque `impl Trait`.
func (ck *checker) checkOpaqueMissingBoundMethodE0599(mc *syntax.MethodCallExpr) {
	if mc == nil || !ck.closedCrate() {
		return
	}
	// Resolve receiver call to a local function returning `impl B1 + B2`.
	ce, ok := unparenExpr(mc.Recv).(*syntax.CallExpr)
	if !ok {
		return
	}
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd == nil || fd.Item == nil || fd.Item.Sig.Ret == nil {
		return
	}
	it, ok := unparenType(fd.Item.Sig.Ret).(*syntax.ImplTraitType)
	if !ok {
		return
	}
	// Collect traits declared in the opaque `impl B1 + B2` return type.
	declared := map[string]bool{}
	for _, b := range it.Bounds {
		if b.Trait != nil && len(b.Trait.Segments) > 0 {
			name := b.Trait.Segments[len(b.Trait.Segments)-1].Name
			declared[name] = true
			var bent any
			ck.quiet(func() { bent = ck.in.resolvePathIn(b.Trait, nsType, fd.Mod, nil) })
			if btr, ok := bent.(*TraitDef); ok && btr != nil {
				if _, has := btr.Fns[mc.Method]; has {
					return
				}
				if btr.Item != nil {
					for _, sup := range btr.Item.Supertraits {
						if sup.Trait != nil && len(sup.Trait.Segments) > 0 {
							declared[sup.Trait.Segments[len(sup.Trait.Segments)-1].Name] = true
						}
					}
				}
			}
		}
	}
	// Skip std methods of declared bounds (e.g. Iterator methods) or universal methods.
	if universalTable[mc.Method] != nil || universalExtra[mc.Method] != nil {
		return
	}
	if declared["Iterator"] && realStdMethods["Iterator"][mc.Method] {
		return
	}
	// Check all blanket impls defining `mc.Method`.
	foundBlanket := false
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait == nil || im.Item == nil {
			continue
		}
		_, hasFn := im.Fns[mc.Method]
		_, hasTraitFn := im.Trait.Fns[mc.Method]
		if !hasFn && !hasTraitFn {
			continue
		}
		foundBlanket = true
		// Does this blanket impl require a local trait NOT in `declared`?
		if !ck.blanketImplRequiresMissingLocalTraitR3(im.Item, declared) {
			return // At least one blanket impl might be satisfied!
		}
	}
	if foundBlanket {
		ck.errorf(mc.Pos, "E0599", "the method `%s` exists for opaque type, but its trait bounds were not satisfied", mc.Method)
	}
}

func (ck *checker) blanketImplRequiresMissingLocalTraitR3(im *syntax.ImplItem, declared map[string]bool) bool {
	tp := bareParam(im.SelfTy)
	if tp == "" {
		return false
	}
	checkBounds := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil) })
			tr, ok := ent.(*TraitDef)
			if ok && tr != nil && tr.Mod != nil && tr.Mod.Crate == ck.in.g.main {
				if !declared[tr.Name] {
					return true
				}
			}
		}
		return false
	}
	for _, p := range im.Generics.Params {
		if p.Name == tp && checkBounds(p.Bounds) {
			return true
		}
	}
	for _, w := range im.Generics.Where {
		if bareParam(w.Type) == tp && checkBounds(w.Bounds) {
			return true
		}
	}
	return false
}

// 2A.4: Trait default method where `Self` is implicitly `?Sized`, calling a method on
// `Adt<..., Self, ...>` whose impl requires `T: Sized` (missing `+ ?Sized`).
func (ck *checker) checkTraitSelfImplicitSizedMethodE0599(mc *syntax.MethodCallExpr, sc *fnScopeR3) {
	if mc == nil || sc == nil || sc.traitItem == nil || !ck.closedCrate() {
		return
	}
	// If the trait or method explicitly bounds `Self: Sized`, then `Self` IS Sized.
	if traitSelfBoundedSizedR3(sc.traitItem, sc.fn) {
		return
	}
	// Determine receiver type as `Adt<..., Self, ...>`.
	adtDef, selfArgIdx := ck.recvAdtWithSelfArgR3(mc.Recv, sc.traitItem)
	if adtDef == nil || selfArgIdx < 0 {
		return
	}
	// Check all impls of `adtDef` providing `mc.Method`.
	foundImpl := false
	for _, im := range adtDef.Impls {
		if im.Item == nil {
			continue
		}
		hasFn := im.Fns[mc.Method] != nil
		if !hasFn && im.Trait != nil {
			hasFn = im.Trait.Fns[mc.Method] != nil
		}
		if !hasFn {
			continue
		}
		foundImpl = true
		// Check the type parameter at `selfArgIdx` in `im.Item.SelfTy`.
		if !implArgRequiresSizedR3(im.Item, selfArgIdx) {
			return // At least one impl accepts `?Sized`!
		}
	}
	if foundImpl {
		ck.errorf(mc.Pos, "E0599", "the method `%s` exists for `%s`, but its trait bounds were not satisfied", mc.Method, adtDef.Name)
	}
}

func isBareSelfTypeR3(t syntax.Type) bool {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || pt.Path.Global || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
		return false
	}
	return pt.Path.Segments[0].Name == "Self"
}

func traitSelfBoundedSizedR3(tr *syntax.TraitItem, fn *syntax.FnItem) bool {
	hasSizedBound := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if !b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 &&
				b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
				return true
			}
		}
		return false
	}
	if hasSizedBound(tr.Supertraits) {
		return true
	}
	for _, w := range tr.Generics.Where {
		if isBareSelfTypeR3(w.Type) && hasSizedBound(w.Bounds) {
			return true
		}
	}
	if fn != nil {
		for _, w := range fn.Sig.Generics.Where {
			if isBareSelfTypeR3(w.Type) && hasSizedBound(w.Bounds) {
				return true
			}
		}
	}
	return false
}

func (ck *checker) recvAdtWithSelfArgR3(recv syntax.Expr, tr *syntax.TraitItem) (*TypeDef, int) {
	// Check `self.method(...)` where `method` is in `tr` and returns `Adt<..., Self, ...>`.
	mc, ok := unparenExpr(recv).(*syntax.MethodCallExpr)
	if !ok {
		return nil, -1
	}
	pe, ok := unparenExpr(mc.Recv).(*syntax.PathExpr)
	if !ok || !isSimpleIdentPath(pe.Path) || pe.Path.Segments[0].Name != "self" {
		return nil, -1
	}
	for _, it := range tr.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok || fn.Name != mc.Method || fn.Sig.Ret == nil {
			continue
		}
		pt, ok := unparenType(fn.Sig.Ret).(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			continue
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
		td, ok := ent.(*TypeDef)
		if !ok || td == nil {
			continue
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Args == nil {
			continue
		}
		tyIdx := 0
		for _, a := range last.Args.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			if a.Type != nil && isBareSelfTypeR3(a.Type) {
				return td, tyIdx
			}
			tyIdx++
		}
	}
	return nil, -1
}

func implArgRequiresSizedR3(im *syntax.ImplItem, tyArgIdx int) bool {
	pt, ok := unparenType(im.SelfTy).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil {
		return false
	}
	tyIdx := 0
	for _, a := range last.Args.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if tyIdx == tyArgIdx {
			tp := bareParam(a.Type)
			if tp == "" {
				return false
			}
			return !declaredMaybeSized(&im.Generics, tp)
		}
		tyIdx++
	}
	return false
}

// 2A.5: `std::backtrace::Backtrace::nonexistent()` -> E0599.
var backtraceAssocMethods = map[string]bool{
	"capture": true, "force_capture": true, "disabled": true, "status": true, "frames": true,
	"from": true, "into": true, "try_from": true, "try_into": true, "default": true, "type_id": true,
}

func (ck *checker) checkBacktraceMissingAssocE0599(e *syntax.CallExpr) {
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) < 2 {
		return
	}
	segs := pe.Path.Segments
	n := len(segs)
	method := segs[n-1].Name
	typeSeg := segs[n-2].Name
	if typeSeg != "Backtrace" || backtraceAssocMethods[method] {
		return
	}
	isStdBacktrace := false
	if n >= 3 && segs[n-3].Name == "backtrace" {
		if (n == 4 && segs[0].Name == "std") || (n == 3 && !ck.userNamed("Backtrace")) {
			isStdBacktrace = true
		}
	}
	if isStdBacktrace {
		ck.errorf(segs[n-1].Pos, "E0599", "no associated function or constant named `%s` found for struct `std::backtrace::Backtrace` in the current scope", method)
	}
}

// 2A.6: `iter.filter(|a: WrongRefDepth| ...).count()` -> E0599 + E0631.
var iterConsumerMethodsR3 = map[string]bool{
	"count": true, "collect": true, "next": true, "for_each": true, "fold": true,
	"sum": true, "product": true, "any": true, "all": true, "find": true, "last": true,
	"nth": true, "min": true, "max": true, "map": true, "filter": true, "take": true,
	"skip": true, "enumerate": true, "zip": true, "chain": true, "fuse": true,
}

func (ck *checker) checkIterFilterClosureMismatchE0599(mc *syntax.MethodCallExpr) {
	if mc == nil || !iterConsumerMethodsR3[mc.Method] {
		return
	}
	flt, ok := unparenExpr(mc.Recv).(*syntax.MethodCallExpr)
	if !ok || flt.Method != "filter" || len(flt.Args) != 1 {
		return
	}
	cl, ok := unparenExpr(flt.Args[0]).(*syntax.ClosureExpr)
	if !ok || len(cl.Params) != 1 || cl.Params[0].Type == nil {
		return
	}
	// Require concrete param type without `_` or type aliases or generic params.
	paramDepth, paramBase := concreteRefDepthR3(cl.Params[0].Type)
	if paramBase == "" || ck.isGeneric(paramBase) {
		return
	}
	// Resolve iterator item type of `flt.Recv` (peeling `.fuse()`, `.skip()`, `.take()`, `.rev()`).
	itemDepth, itemBase := ck.knownIterItemRefDepthR3(flt.Recv, 0)
	if itemBase == "" {
		return
	}
	// `Iterator::filter` passes `&Self::Item`, so expected ref depth is `itemDepth + 1`.
	if paramDepth != itemDepth+1 {
		ck.errorf(flt.Pos, "E0631", "type mismatch in closure arguments")
		ck.errorf(mc.Pos, "E0599", "the method `%s` exists for struct `Filter`, but its trait bounds were not satisfied", mc.Method)
	}
}

func concreteRefDepthR3(t syntax.Type) (int, string) {
	depth := 0
	for {
		t = unparenType(t)
		rt, ok := t.(*syntax.RefType)
		if !ok {
			break
		}
		depth++
		t = rt.Elem
	}
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 || pt.Path.QSelf != nil {
		return 0, ""
	}
	name := pt.Path.Segments[0].Name
	switch name {
	case "str", "bool", "char", "i8", "i16", "i32", "i64", "i128", "isize",
		"u8", "u16", "u32", "u64", "u128", "usize", "f32", "f64", "String":
		return depth, name
	}
	return 0, ""
}

func (ck *checker) knownIterItemRefDepthR3(e syntax.Expr, depth int) (int, string) {
	if e == nil || depth > 6 {
		return 0, ""
	}
	e = unparenExpr(e)
	switch x := e.(type) {
	case *syntax.MethodCallExpr:
		switch x.Method {
		case "fuse", "skip", "take", "rev", "step_by", "peekable":
			return ck.knownIterItemRefDepthR3(x.Recv, depth+1)
		}
	case *syntax.CallExpr:
		pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
			return 0, ""
		}
		last := pe.Path.Segments[len(pe.Path.Segments)-1]
		if last.Name == "once" && last.Args != nil && len(last.Args.Args) == 1 && last.Args.Args[0].Type != nil {
			return concreteRefDepthR3(last.Args.Args[0].Type)
		}
	}
	return 0, ""
}

// 2A.7: Trait method on `Box<S>` or `BorrowMut` on `Rc<RefCell<T>>` shadowing inner method.
func (ck *checker) isBoxTraitUnitCallR3(e syntax.Expr) bool {
	mc, ok := unparenExpr(e).(*syntax.MethodCallExpr)
	if !ok {
		return false
	}
	rt := ck.exprTys[mc.Recv]
	if rt == nil {
		rt = ck.exprTys[unparenExpr(mc.Recv)]
	}
	if !rt.known() || rt.Def != boxDef || len(rt.Args) != 1 || !rt.Args[0].known() {
		return false
	}
	innerDef := rt.Args[0].Def
	// Check if an in-scope trait has an impl for `Box<innerDef>` whose method `mc.Method` returns `()`.
	for _, im := range ck.in.g.userImpls {
		if im.Trait == nil || im.Item == nil {
			continue
		}
		if !ck.traitInScopeR3(im.Trait) {
			continue
		}
		if !implSelfIsBoxOfR3(im.Item.SelfTy, innerDef.Name) {
			continue
		}
		fn := im.Fns[mc.Method]
		if fn == nil {
			fn = im.Trait.Fns[mc.Method]
		}
		if fn != nil && fn.Item != nil && fn.Item.Sig.Ret == nil {
			return true
		}
	}
	return false
}

func (ck *checker) traitInScopeR3(tr *TraitDef) bool {
	if tr == nil {
		return false
	}
	var ent any
	ck.quiet(func() {
		ent = ck.in.resolvePathIn(&syntax.Path{Segments: []syntax.PathSegment{{Name: tr.Name}}}, nsType, ck.mod, nil)
	})
	return ent == tr
}

func implSelfIsBoxOfR3(t syntax.Type, innerName string) bool {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Box" || last.Args == nil || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
		return false
	}
	inner, ok := unparenType(last.Args.Args[0].Type).(*syntax.PathType)
	if !ok || inner.Path == nil || len(inner.Path.Segments) == 0 {
		return false
	}
	return inner.Path.Segments[len(inner.Path.Segments)-1].Name == innerName
}

func (ck *checker) checkBoxRcShadowedMethodE0599(mc *syntax.MethodCallExpr, sc *fnScopeR3) {
	if mc == nil || !ck.closedCrate() {
		return
	}
	if universalTable[mc.Method] != nil || universalExtra[mc.Method] != nil {
		return
	}
	if ck.isBoxTraitUnitCallR3(mc.Recv) {
		ck.errorf(mc.Pos, "E0599", "no method named `%s` found for unit type `()` in the current scope", mc.Method)
		return
	}
	if sc != nil {
		if pe, ok := unparenExpr(mc.Recv).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
			if sc.unitShadowVars[pe.Path.Segments[0].Name] {
				ck.errorf(mc.Pos, "E0599", "no method named `%s` found for unit type `()` in the current scope", mc.Method)
			}
		}
	}
}

func (ck *checker) checkBoxRcShadowedFieldE0609(fe *syntax.FieldExpr, sc *fnScopeR3) {
	if fe == nil {
		return
	}
	if ck.isBoxTraitUnitCallR3(fe.X) {
		ck.errorf(fe.Pos, "E0609", "no field `%s` on type `()`", fe.Name)
		return
	}
	if sc != nil {
		if pe, ok := unparenExpr(fe.X).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
			if sc.unitShadowVars[pe.Path.Segments[0].Name] {
				ck.errorf(fe.Pos, "E0609", "no field `%s` on type `()`", fe.Name)
				return
			}
		}
	}
	// `BorrowMut` in scope + `rc.borrow_mut().field` on `Rc<RefCell<T>>` / `Arc<RefCell<T>>`.
	mc, ok := unparenExpr(fe.X).(*syntax.MethodCallExpr)
	if !ok || mc.Method != "borrow_mut" || len(mc.Args) != 0 {
		return
	}
	if _, hasBorrowMut := ck.mod.Types["BorrowMut"]; !hasBorrowMut {
		return
	}
	rt := stripRefs(ck.exprTys[mc.Recv])
	if rt.known() && (rt.Def.Name == "Rc" || rt.Def.Name == "Arc") && len(rt.Args) == 1 && rt.Args[0].known() && rt.Args[0].Def.Name == "RefCell" {
		ck.errorf(fe.Pos, "E0609", "no field `%s` on type `&mut %s`", fe.Name, diagTypeName(rt))
	}
}

// 2A.8: `let a: fn(_) = |_: &u8| {}; a.f();` where only `impl<T> Trait for fn(&T)` exists.
func isFnPtrWithInferParamR3(t syntax.Type) bool {
	fp, ok := unparenType(t).(*syntax.FnPtrType)
	if !ok {
		return false
	}
	for _, p := range fp.Params {
		if _, ok := unparenType(p).(*syntax.InferType); ok {
			return true
		}
	}
	return false
}

func (ck *checker) checkFnInferVsHRTBImplE0599(mc *syntax.MethodCallExpr, sc *fnScopeR3) {
	if mc == nil || sc == nil || !ck.closedCrate() {
		return
	}
	pe, ok := unparenExpr(mc.Recv).(*syntax.PathExpr)
	if !ok || !isSimpleIdentPath(pe.Path) || !sc.fnInferVars[pe.Path.Segments[0].Name] {
		return
	}
	if universalTable[mc.Method] != nil || universalExtra[mc.Method] != nil {
		return
	}
	foundHRTB := false
	for _, im := range ck.in.g.userImpls {
		if im.Item == nil {
			continue
		}
		hasFn := im.Fns[mc.Method] != nil || (im.Trait != nil && im.Trait.Fns[mc.Method] != nil)
		if !hasFn {
			continue
		}
		fp, ok := unparenType(im.Item.SelfTy).(*syntax.FnPtrType)
		if !ok {
			return
		}
		hasRefParam := false
		for _, p := range fp.Params {
			if _, ok := unparenType(p).(*syntax.RefType); ok {
				hasRefParam = true
			}
		}
		if hasRefParam {
			foundHRTB = true
		} else {
			return
		}
	}
	if foundHRTB {
		ck.errorf(mc.Pos, "E0599", "no method named `%s` found for fn pointer in the current scope", mc.Method)
	}
}

// ============================================================================
// Batch 2B: E0283 & E0284 rules
// ============================================================================

// 2B.1: Nested `impl Trait` inside return type constructor (e.g. `Vec<impl Debug>`,
// `Foo<impl Future>`, `&'static (dyn Trait<impl Sized> + Send)`) whose body has NO
// return/tail expression that can supply a hidden type (unconditionally diverges).
func (ck *checker) checkNestedRpitDivergingE0283(fn *syntax.FnItem) {
	if fn == nil || fn.Body == nil || fn.Sig.Ret == nil {
		return
	}
	ret := unparenType(fn.Sig.Ret)
	// Bare `-> impl Trait` CAN compile with `panic!()` / `loop {}`! Only NESTED `impl Trait` cannot.
	if _, ok := ret.(*syntax.ImplTraitType); ok {
		return
	}
	nestedImpl, insideDyn := findNestedImplTraitR3(ret)
	if nestedImpl == nil {
		return
	}
	// Check if body has ANY non-diverging return/tail value or recursive call to `fn.Name`.
	if fnBodyMayConstrainReturnR3(fn.Name, fn.Body) {
		return
	}
	if insideDyn {
		ck.errorf(nestedImpl.Pos, "E0282", "type annotations needed")
	} else {
		ck.errorf(nestedImpl.Pos, "E0283", "type annotations needed")
	}
}

func findNestedImplTraitR3(t syntax.Type) (*syntax.ImplTraitType, bool) {
	var found *syntax.ImplTraitType
	insideDyn := false
	var walk func(n syntax.Type, inDyn bool)
	walk = func(n syntax.Type, inDyn bool) {
		if n == nil || found != nil {
			return
		}
		switch x := unparenType(n).(type) {
		case *syntax.ImplTraitType:
			found = x
			insideDyn = inDyn
		case *syntax.RefType:
			walk(x.Elem, inDyn)
		case *syntax.PtrType:
			walk(x.Elem, inDyn)
		case *syntax.SliceType:
			walk(x.Elem, inDyn)
		case *syntax.ArrayType:
			walk(x.Elem, inDyn)
		case *syntax.TupleType:
			for _, el := range x.Elems {
				walk(el, inDyn)
			}
		case *syntax.DynTraitType:
			for _, b := range x.Bounds {
				if b.Trait != nil {
					for _, seg := range b.Trait.Segments {
						if seg.Args != nil {
							for _, a := range seg.Args.Args {
								if a.Type != nil {
									walk(a.Type, true)
								}
							}
						}
					}
				}
			}
		case *syntax.PathType:
			if x.Path != nil {
				for _, seg := range x.Path.Segments {
					if seg.Args != nil {
						for _, a := range seg.Args.Args {
							if a.Type != nil {
								walk(a.Type, inDyn)
							}
						}
					}
				}
			}
		}
	}
	walk(t, false)
	return found, insideDyn
}

func fnBodyMayConstrainReturnR3(fnName string, b *syntax.BlockExpr) bool {
	if b == nil || len(b.Stmts) == 0 {
		return true
	}
	// Check if there is any `return expr` or recursive call `fnName(...)` outside closures/nested fns.
	hasConstraint := false
	visitSyntaxNoNestedFnR3(b, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ReturnExpr:
			if x.X != nil && !isAlwaysDivergingExprR3(x.X) {
				hasConstraint = true
				return false
			}
		case *syntax.CallExpr:
			if fnName != "" {
				if pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) && pe.Path.Segments[0].Name == fnName {
					hasConstraint = true
					return false
				}
			}
		}
		return true
	})
	if hasConstraint {
		return true
	}
	// Check the last statement of the body: if it unconditionally diverges (`loop {}` with no break value,
	// `panic!()`, `todo!()`, `unimplemented!()`, `unreachable!()`), the body never produces a return value.
	last := b.Stmts[len(b.Stmts)-1]
	switch s := last.(type) {
	case *syntax.ExprStmt:
		return !isAlwaysDivergingExprR3(s.Expr)
	case *syntax.MacroStmt:
		return !isDivergingMacroCallR3(s.Mac)
	}
	return true
}

func isAlwaysDivergingExprR3(e syntax.Expr) bool {
	if e == nil {
		return false
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.LoopExpr:
		hasBreak := false
		visitSyntaxNoNestedFnR3(x.Body, func(n any) bool {
			if _, ok := n.(*syntax.BreakExpr); ok {
				hasBreak = true
				return false
			}
			return true
		})
		return !hasBreak
	case *syntax.MacroExpr:
		return isDivergingMacroCallR3(x.Mac)
	}
	return false
}

func isDivergingMacroCallR3(m *syntax.MacroCall) bool {
	if m == nil || m.Path == nil || len(m.Path.Segments) == 0 {
		return false
	}
	name := m.Path.Segments[len(m.Path.Segments)-1].Name
	return name == "panic" || name == "todo" || name == "unimplemented" || name == "unreachable"
}

func visitSyntaxNoNestedFnR3(root any, fn func(any) bool) {
	visitSyntax(root, func(n any) bool {
		switch n.(type) {
		case *syntax.FnItem, *syntax.ClosureExpr:
			return false
		}
		return fn(n)
	})
}

// 2B.2: `.sum() as f64` -> E0282.
func (ck *checker) checkSumCastE0282(e *syntax.CastExpr) {
	if e == nil || !ck.closedCrate() {
		return
	}
	mc, ok := unparenExpr(e.X).(*syntax.MethodCallExpr)
	if !ok || (mc.Method != "sum" && mc.Method != "product") || mc.Turbo != nil || len(mc.Args) != 0 {
		return
	}
	if ck.userDefinesCustomMethodR3(mc.Method) {
		return
	}
	ck.errorf(mc.Pos, "E0282", "type annotations needed: cannot infer type of the type parameter `S` declared on the method `%s`", mc.Method)
}

func (ck *checker) userDefinesCustomMethodR3(name string) bool {
	for _, im := range ck.in.g.userImpls {
		if im.Trait == nil && im.Fns[name] != nil {
			return true
		}
		if im.Trait != nil && im.Trait.Mod != nil && im.Trait.Mod.Crate == ck.in.g.main {
			if im.Trait.Fns[name] != nil || im.Fns[name] != nil {
				return true
			}
		}
	}
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait != nil && im.Trait.Mod != nil && im.Trait.Mod.Crate == ck.in.g.main {
			if im.Trait.Fns[name] != nil || im.Fns[name] != nil {
				return true
			}
		}
	}
	return false
}

// 2B.3: `.collect()?` or `.into()?` without turbofish -> E0283.
func (ck *checker) checkCollectOrIntoTryE0283(e *syntax.TryExpr) {
	if e == nil || !ck.closedCrate() {
		return
	}
	mc, ok := unparenExpr(e.X).(*syntax.MethodCallExpr)
	if !ok || (mc.Method != "collect" && mc.Method != "into") || mc.Turbo != nil || len(mc.Args) != 0 {
		return
	}
	if ck.userDefinesCustomMethodR3(mc.Method) {
		return
	}
	ck.errorf(mc.Pos, "E0283", "type annotations needed")
}

// 2B.4: Passing bare `None` to a parameter whose type mentions `impl Trait` (e.g. `Option<&impl T>`).
func (ck *checker) checkNoneForImplTraitParamE0283(e *syntax.CallExpr) {
	if e == nil || len(e.Args) == 0 {
		return
	}
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd == nil || fd.Item == nil {
		return
	}
	ck.checkArgsNoneForImplTraitR3(fd.Item.Sig.Params, e.Args, e.Pos)
}

func (ck *checker) checkNoneForImplTraitMethodE0283(mc *syntax.MethodCallExpr) {
	if mc == nil || len(mc.Args) == 0 {
		return
	}
	rt := stripRefs(ck.exprTys[mc.Recv])
	if !rt.known() {
		return
	}
	for _, im := range rt.Def.Impls {
		if fn := im.Fns[mc.Method]; fn != nil && fn.Item != nil {
			ck.checkArgsNoneForImplTraitR3(fn.Item.Sig.Params, mc.Args, mc.Pos)
			return
		}
	}
}

func (ck *checker) checkArgsNoneForImplTraitR3(params []syntax.Param, args []syntax.Expr, pos syntax.Pos) {
	for i, prm := range params {
		if i >= len(args) {
			break
		}
		if !isBareNoneExprR3(args[i]) {
			continue
		}
		// Only flag `Option<...impl Trait...>` (NOT `impl Into<Option<Concrete>>`, where `None` uniquely infers to `Option<Concrete>`).
		if _, isOuterImpl := unparenType(prm.Type).(*syntax.ImplTraitType); isOuterImpl {
			continue
		}
		if typeMentionsImplTraitR3(prm.Type) {
			ck.errorf(startPos(args[i]), "E0283", "type annotations needed")
		}
	}
}

func isBareNoneExprR3(e syntax.Expr) bool {
	pe, ok := unparenExpr(e).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
		return false
	}
	last := pe.Path.Segments[len(pe.Path.Segments)-1]
	if last.Name != "None" || last.Args != nil {
		return false
	}
	if len(pe.Path.Segments) == 1 {
		return true
	}
	prev := pe.Path.Segments[len(pe.Path.Segments)-2]
	return prev.Name == "Option" && prev.Args == nil
}

func typeMentionsImplTraitR3(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if _, ok := n.(*syntax.ImplTraitType); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

// 2B.5: `map.get(&expr.into())` on `HashMap`/`BTreeMap`/`HashSet`/`BTreeSet` -> E0283.
var mapBorrowLookupMethodsR3 = map[string]bool{
	"get": true, "get_mut": true, "get_key_value": true, "contains_key": true,
	"remove": true, "remove_entry": true, "contains": true, "take": true,
}

func (ck *checker) checkMapGetIntoE0283(mc *syntax.MethodCallExpr) {
	if mc == nil || !mapBorrowLookupMethodsR3[mc.Method] || len(mc.Args) != 1 || mc.Turbo != nil {
		return
	}
	rt := stripRefs(ck.exprTys[mc.Recv])
	if !rt.known() {
		return
	}
	switch rt.Def.Name {
	case "HashMap", "BTreeMap", "HashSet", "BTreeSet":
	default:
		return
	}
	// Only ambiguous when the key type has multiple `Borrow<Q>` impls (e.g. `String`, `Vec`, `PathBuf`, `OsString`, `CString`, `Box`, or unknown),
	// NOT a user struct `Key` whose only `Borrow` impl is `Borrow<Key>`.
	if k := rt.arg(0); k.known() && k.Def.Mod != nil && k.Def.Mod.Crate == ck.in.g.main {
		return
	}
	re, ok := unparenExpr(mc.Args[0]).(*syntax.RefExpr)
	if !ok || re.Raw {
		return
	}
	inner, ok := unparenExpr(re.X).(*syntax.MethodCallExpr)
	if !ok || inner.Method != "into" || inner.Turbo != nil || len(inner.Args) != 0 {
		return
	}
	ck.errorf(mc.Pos, "E0283", "type annotations needed: cannot infer type of the type parameter `Q` declared on the method `%s`", mc.Method)
}

// 2B.6: `<Adt<_>>::method` with multiple matching impls -> E0283.
func (ck *checker) checkQSelfInferAmbigE0283(pe *syntax.PathExpr) {
	if pe == nil || pe.Path == nil || pe.Path.QSelf == nil || pe.Path.QTrait != nil || len(pe.Path.Segments) != 1 {
		return
	}
	pt, ok := unparenType(pe.Path.QSelf).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil || !hasInferArg(last.Args) {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil {
		return
	}
	method := pe.Path.Segments[0].Name
	matches := 0
	for _, im := range td.Impls {
		if im.Fns[method] != nil || (im.Trait != nil && im.Trait.Fns[method] != nil) {
			matches++
		}
	}
	if matches >= 2 {
		ck.errorf(pe.Pos, "E0283", "type annotations needed")
	}
}

// 2B.7: `test(22, Default::default())` where `test<T, U>(_: T, _: U) where T: Tr<U>`
// and `T`'s concrete type has multiple `impl Tr<...> for T` -> E0283.
func (ck *checker) checkMultiImplCallE0283(e *syntax.CallExpr) {
	if e == nil || len(e.Args) < 2 || !ck.closedCrate() {
		return
	}
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd == nil || fd.Item == nil || len(fd.Item.Sig.Generics.Params) < 2 {
		return
	}
	sig := &fd.Item.Sig
	// Map generic type param -> argument index where it appears as bare param type.
	paramArgIdx := map[string]int{}
	for i, prm := range sig.Params {
		if i >= len(e.Args) {
			break
		}
		if tp := bareParam(prm.Type); tp != "" {
			paramArgIdx[tp] = i
		}
	}
	// Check where-clause bounds `T: Tr<U>` where arg(U) is bare `Default::default()` and arg(T) has multiple `impl Tr<...> for T`.
	for _, w := range sig.Generics.Where {
		tp := bareParam(w.Type)
		tIdx, hasT := paramArgIdx[tp]
		if !hasT {
			continue
		}
		tTy := ck.exprTys[e.Args[tIdx]]
		if tTy == nil {
			tTy = ck.exprTys[unparenExpr(e.Args[tIdx])]
		}
		if !tTy.known() {
			continue
		}
		for _, b := range w.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args == nil || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
				continue
			}
			up := bareParam(last.Args.Args[0].Type)
			uIdx, hasU := paramArgIdx[up]
			if !hasU || !isBareDefaultCallR3(e.Args[uIdx]) {
				continue
			}
			var tent any
			ck.quiet(func() { tent = ck.in.resolvePathIn(b.Trait, nsType, fd.Mod, nil) })
			tr, ok := tent.(*TraitDef)
			if !ok || tr == nil {
				continue
			}
			if ck.countConcreteTraitImplsForR3(tr, tTy.Def) >= 2 {
				ck.errorf(e.Pos, "E0283", "type annotations needed")
				return
			}
		}
	}
}

func isBareDefaultCallR3(e syntax.Expr) bool {
	ce, ok := unparenExpr(e).(*syntax.CallExpr)
	if !ok || len(ce.Args) != 0 {
		return false
	}
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) < 2 {
		return false
	}
	n := len(pe.Path.Segments)
	return pe.Path.Segments[n-1].Name == "default" && pe.Path.Segments[n-1].Args == nil &&
		pe.Path.Segments[n-2].Name == "Default" && pe.Path.Segments[n-2].Args == nil
}

func (ck *checker) countConcreteTraitImplsForR3(tr *TraitDef, selfDef *TypeDef) int {
	if tr == nil || selfDef == nil {
		return 0
	}
	count := 0
	for _, im := range ck.in.g.userImpls {
		if im.Trait != tr {
			continue
		}
		if im.SelfDef == selfDef {
			count++
		} else if selfDef == litIntDef && im.SelfDef != nil && isIntDef(im.SelfDef) {
			// For `{integer}`, count impls on i32 (or any matching int type).
			if im.SelfDef.Name == "i32" {
				count++
			}
		}
	}
	return count
}

// 2B.8: Method calls with multiple matching impls:
// - `23u64.test(xs.iter().sum())` (recv has multiple `impl Test<Rhs> for u64` and arg is `.sum()` without turbofish)
// - `a.method()` where `a: A<B>`, `impl<T, U> V<U> for A<T> where T: I<U>`, and `B` has multiple `impl I<...> for B`.
// - `s.load()` where `s: Arc<ArcSwapAny<Arc<usize>>>` and `impl<T, A: Access<T>, P: Deref<Target=A>> Access<T> for P` delegates to `A` with multiple `impl Access<...> for A`.
func (ck *checker) checkMultiImplMethodE0283(mc *syntax.MethodCallExpr, sc *fnScopeR3) {
	if mc == nil || mc.Turbo != nil || !ck.closedCrate() {
		return
	}
	rt := stripRefs(ck.exprTys[mc.Recv])
	if !rt.known() {
		return
	}

	// Case A: `23u64.test(xs.iter().sum())`
	if len(mc.Args) == 1 {
		if argMC, ok := unparenExpr(mc.Args[0]).(*syntax.MethodCallExpr); ok &&
			(argMC.Method == "sum" || argMC.Method == "product") && argMC.Turbo == nil && len(argMC.Args) == 0 {
			matches := 0
			for _, im := range rt.Def.Impls {
				if im.Trait != nil && (im.Fns[mc.Method] != nil || im.Trait.Fns[mc.Method] != nil) {
					matches++
				}
			}
			if matches >= 2 {
				ck.errorf(argMC.Pos, "E0283", "type annotations needed")
				ck.errorf(mc.Pos, "E0284", "type annotations needed")
				return
			}
		}
	}

	// Case B: `a.method()` where `a: A<B>`, `impl<T, U> V<U> for A<T> where T: I<U>`, and `B` has >= 2 impls of `I`.
	if len(rt.Args) == 1 && rt.Args[0].known() {
		innerDef := rt.Args[0].Def
		for _, im := range rt.Def.Impls {
			if im.Trait == nil || im.Item == nil {
				continue
			}
			if im.Fns[mc.Method] == nil && im.Trait.Fns[mc.Method] == nil {
				continue
			}
			if ck.implWhereHasAmbigParamBoundR3(im.Item, innerDef) {
				ck.errorf(mc.Pos, "E0283", "type annotations needed")
				return
			}
		}
	}

	// Case C: `s.load()` where `s` is a smart pointer (`Arc`/`Box`/`Rc`) whose inner `A` has >= 2 impls of `Tr`
	// and a blanket `impl<..., P: Deref<Target = A>> Tr<...> for P` delegates `mc.Method` to `A`.
	if (rt.Def.Name == "Arc" || rt.Def.Name == "Rc" || rt.Def == boxDef) && len(rt.Args) == 1 && rt.Args[0].known() {
		innerTy := rt.Args[0]
		for _, im := range ck.in.g.blanketImpls {
			if im.Trait == nil || im.Item == nil {
				continue
			}
			if im.Fns[mc.Method] == nil && im.Trait.Fns[mc.Method] == nil {
				continue
			}
			if ck.countMatchingImplsForTyR3(im.Trait, innerTy) >= 2 {
				ck.errorf(mc.Pos, "E0283", "type annotations needed")
				return
			}
		}
	}
}

func (ck *checker) implWhereHasAmbigParamBoundR3(im *syntax.ImplItem, innerDef *TypeDef) bool {
	// Extract type param name `T` from `SelfTy = Adt<T>`.
	pt, ok := unparenType(im.SelfTy).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
		return false
	}
	tp := bareParam(last.Args.Args[0].Type)
	if tp == "" {
		return false
	}
	for _, w := range im.Generics.Where {
		if bareParam(w.Type) != tp {
			continue
		}
		for _, b := range w.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			bLast := b.Trait.Segments[len(b.Trait.Segments)-1]
			if bLast.Args == nil || len(bLast.Args.Args) == 0 {
				continue
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil) })
			tr, ok := ent.(*TraitDef)
			if !ok || tr == nil {
				continue
			}
			if ck.countConcreteTraitImplsForR3(tr, innerDef) >= 2 {
				return true
			}
		}
	}
	return false
}

func (ck *checker) countMatchingImplsForTyR3(tr *TraitDef, ty *Ty) int {
	if tr == nil || !ty.known() {
		return 0
	}
	count := 0
	for _, im := range ty.Def.Impls {
		if im.Trait != tr || im.Item == nil {
			continue
		}
		if ck.implSelfMatchesConcreteTyR3(im.Item.SelfTy, ty) {
			count++
		}
	}
	return count
}

func (ck *checker) implSelfMatchesConcreteTyR3(syn syntax.Type, ty *Ty) bool {
	if syn == nil || !ty.known() {
		return false
	}
	if bareParam(syn) != "" {
		return true
	}
	pt, ok := unparenType(syn).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != ty.Def.Name {
		return false
	}
	if last.Args == nil {
		return len(ty.Args) == 0
	}
	argIdx := 0
	for _, a := range last.Args.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if argIdx >= len(ty.Args) {
			return false
		}
		if !ck.implSelfMatchesConcreteTyR3(a.Type, ty.Args[argIdx]) {
			return false
		}
		argIdx++
	}
	return argIdx == len(ty.Args)
}

// 2B.9: Trait method whose trait generic parameter `P` ONLY appears inside associated-type
// projections (e.g. `H::S`, `<u8 as Element<I>>::Array`), never directly in `Self` or params/ret -> E0284.
func (ck *checker) checkProjectionOnlyTraitParamE0284(mc *syntax.MethodCallExpr) {
	if mc == nil || mc.Turbo != nil || !ck.closedCrate() {
		return
	}
	rt := stripRefs(ck.exprTys[mc.Recv])
	if !rt.known() {
		return
	}
	// Skip if `rt.Def` has an inherent method of that name.
	for _, im := range rt.Def.Impls {
		if im.Trait == nil && im.Fns[mc.Method] != nil {
			return
		}
	}
	// Check trait impls on `rt.Def` defining `mc.Method`.
	var matchingTraits []*TraitDef
	for _, im := range rt.Def.Impls {
		if im.Trait == nil || im.Trait.Item == nil {
			continue
		}
		if im.Fns[mc.Method] == nil && im.Trait.Fns[mc.Method] == nil {
			continue
		}
		matchingTraits = append(matchingTraits, im.Trait)
	}
	if len(matchingTraits) != 1 {
		return
	}
	tr := matchingTraits[0]
	if len(tr.Item.Generics.Params) == 0 {
		return
	}
	// Find the method signature in `tr`.
	var sig *syntax.FnSig
	for _, it := range tr.Item.Items {
		if fn, ok := it.(*syntax.FnItem); ok && fn.Name == mc.Method {
			sig = &fn.Sig
			break
		}
	}
	if sig == nil {
		return
	}
	// For each type parameter P of the trait, check whether P appears directly (outside projections)
	// in any method param or return type.
	for _, gp := range tr.Item.Generics.Params {
		if gp.Kind != syntax.TypeParam {
			continue
		}
		// Check if the impl binds this param to a concrete type (if so, no inference needed!).
		if ck.implFixesTraitParamR3(rt.Def, tr, gp.Name) {
			continue
		}
		direct := false
		inProj := false
		for _, prm := range sig.Params {
			d, p := paramUsageInTypeR3(prm.Type, gp.Name, false)
			direct = direct || d
			inProj = inProj || p
		}
		if sig.Ret != nil {
			d, p := paramUsageInTypeR3(sig.Ret, gp.Name, false)
			direct = direct || d
			inProj = inProj || p
		}
		if inProj && !direct {
			ck.errorf(mc.Pos, "E0284", "type annotations needed")
			return
		}
	}
}

func (ck *checker) implFixesTraitParamR3(d *TypeDef, tr *TraitDef, paramName string) bool {
	// Find index of paramName among type params of tr.
	idx := -1
	ti := 0
	for _, gp := range tr.Item.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			if gp.Name == paramName {
				idx = ti
				break
			}
			ti++
		}
	}
	if idx < 0 {
		return false
	}
	for _, im := range d.Impls {
		if im.Trait != tr || im.Item == nil || im.Item.Trait == nil || len(im.Item.Trait.Segments) == 0 {
			continue
		}
		last := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
		if last.Args == nil {
			return false
		}
		ai := 0
		for _, a := range last.Args.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			if ai == idx {
				// If it's a bare impl type param (like `impl<H> StreamHash<H>`), check if it also appears in SelfTy!
				if bp := bareParam(a.Type); bp != "" {
					for _, igp := range im.Item.Generics.Params {
						if igp.Kind == syntax.TypeParam && igp.Name == bp {
							if exprOrTypeMentionsNameR3(im.Item.SelfTy, bp) {
								return true
							}
							return false
						}
					}
				}
				return true
			}
			ai++
		}
	}
	return false
}

// paramUsageInTypeR3 reports whether `name` appears directly (outside an associated-type projection)
// and/or inside an associated-type projection in `t`.
func paramUsageInTypeR3(t syntax.Type, name string, inProjection bool) (direct, inProj bool) {
	if t == nil {
		return false, false
	}
	switch x := unparenType(t).(type) {
	case *syntax.RefType:
		return paramUsageInTypeR3(x.Elem, name, inProjection)
	case *syntax.PtrType:
		return paramUsageInTypeR3(x.Elem, name, inProjection)
	case *syntax.SliceType:
		return paramUsageInTypeR3(x.Elem, name, inProjection)
	case *syntax.ArrayType:
		return paramUsageInTypeR3(x.Elem, name, inProjection)
	case *syntax.TupleType:
		for _, el := range x.Elems {
			d, p := paramUsageInTypeR3(el, name, inProjection)
			direct = direct || d
			inProj = inProj || p
		}
		return
	case *syntax.PathType:
		if x.Path == nil {
			return false, false
		}
		// `<T as Tr<I>>::Assoc` — everything inside QSelf/QTrait is inside a projection!
		if x.Path.QSelf != nil {
			d1, p1 := paramUsageInTypeR3(x.Path.QSelf, name, true)
			direct = direct || d1
			inProj = inProj || p1
			if x.Path.QTrait != nil {
				for _, seg := range x.Path.QTrait.Segments {
					if seg.Args != nil {
						for _, a := range seg.Args.Args {
							if a.Type != nil {
								d2, p2 := paramUsageInTypeR3(a.Type, name, true)
								direct = direct || d2
								inProj = inProj || p2
							}
						}
					}
				}
			}
			return
		}
		// `H::S` (2+ segments starting with `name`) -> projection!
		if len(x.Path.Segments) >= 2 && x.Path.Segments[0].Name == name {
			return false, true
		}
		// Bare `name` -> direct (unless already inside projection)!
		if len(x.Path.Segments) == 1 && !x.Path.Global && x.Path.Segments[0].Name == name {
			if inProjection {
				return false, true
			}
			return true, false
		}
		for _, seg := range x.Path.Segments {
			if seg.Args != nil {
				for _, a := range seg.Args.Args {
					if a.Type != nil {
						d, p := paramUsageInTypeR3(a.Type, name, inProjection)
						direct = direct || d
						inProj = inProj || p
					}
				}
			}
		}
	}
	return false, false
}

// 2B.10: `SmallCString::try_from(p)` where `SmallCString<const N: usize>` has an unconstrained const param -> E0284.
func (ck *checker) checkUninferredConstGenericCallE0284(e *syntax.CallExpr, sc *fnScopeR3) {
	if e == nil || !ck.closedCrate() {
		return
	}
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) != 2 {
		return
	}
	if pe.Path.Segments[0].Args != nil || pe.Path.Segments[1].Args != nil {
		return
	}
	typePath := &syntax.Path{Pos: pe.Path.Pos, Global: pe.Path.Global, Segments: pe.Path.Segments[:1]}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(typePath, nsType, ck.mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
		return
	}
	si, ok := td.Item.(*syntax.StructItem)
	if !ok || si == nil {
		return
	}
	// Check if struct has a const generic parameter with no default.
	constParam := ""
	for _, gp := range si.Generics.Params {
		if gp.Kind == syntax.ConstParam && gp.ConstDefault == nil {
			constParam = gp.Name
			break
		}
	}
	if constParam == "" {
		return
	}
	method := pe.Path.Segments[1].Name
	// Check impls providing `method` on `td`: does `constParam` only appear in `Self`, NOT in fn params?
	for _, im := range td.Impls {
		fn := im.Fns[method]
		if fn == nil || fn.Item == nil || im.Item == nil {
			continue
		}
		// Find the impl's const param name.
		implConst := ""
		for _, gp := range im.Item.Generics.Params {
			if gp.Kind == syntax.ConstParam {
				implConst = gp.Name
				break
			}
		}
		if implConst == "" {
			return
		}
		// Check if `implConst` appears in any parameter type of `fn`.
		inParam := false
		for _, prm := range fn.Item.Sig.Params {
			if exprOrTypeMentionsNameR3(prm.Type, implConst) {
				inParam = true
				break
			}
		}
		if inParam {
			return
		}
		// If a where-clause on the impl or method mentions `implConst`, trait solving may infer it.
		for _, w := range im.Item.Generics.Where {
			if exprOrTypeMentionsNameR3(w.Type, implConst) || exprOrTypeMentionsNameR3(w.Bounds, implConst) {
				return
			}
		}
		for _, w := range fn.Item.Sig.Generics.Where {
			if exprOrTypeMentionsNameR3(w.Type, implConst) || exprOrTypeMentionsNameR3(w.Bounds, implConst) {
				return
			}
		}
		// Only report when this call is in a statement expression or chained with `.map(|x| x)` (not constrained by a typed let/return).
		if sc != nil && sc.fn != nil && ck.callResultUnconstrainedR3(e, sc.fn.Body) {
			ck.errorf(e.Pos, "E0284", "type annotations needed")
			return
		}
	}
}

func exprOrTypeMentionsNameR3(node any, name string) bool {
	found := false
	visitSyntax(node, func(n any) bool {
		switch x := n.(type) {
		case *syntax.Path:
			for _, s := range x.Segments {
				if s.Name == name {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func (ck *checker) callResultUnconstrainedR3(ce *syntax.CallExpr, body *syntax.BlockExpr) bool {
	if body == nil {
		return false
	}
	// Conservative: true only when `ce` is the expression (or receiver of `.map(|c| c)`) of a semicolon ExprStmt!
	for _, st := range body.Stmts {
		es, ok := st.(*syntax.ExprStmt)
		if !ok || !es.Semi || es.Expr == nil {
			continue
		}
		cur := unparenExpr(es.Expr)
		if cur == ce {
			return true
		}
		if mc, ok := cur.(*syntax.MethodCallExpr); ok && mc.Method == "map" && unparenExpr(mc.Recv) == ce {
			return true
		}
	}
	return false
}

// 2B.11: Block-level `let` ambiguity checks:
// - `let sum = ...sum();` with only comparison uses (`sum > 0`) or unused -> E0283
// - `let y = x.into();` with multiple `From`/`Into` impls for `x` and `y` unused/unconstrained -> E0283
// - `let a = [elem; _];` where `a` is NEVER used in the rest of the block -> E0284
func (ck *checker) checkLetAmbigAfterR3(ls *syntax.LetStmt, rest []syntax.Stmt, sc *fnScopeR3) {
	if ls == nil || !ck.closedCrate() {
		return
	}
	if ls.Else != nil && ls.Init != nil && isSlicePatR3(ls.Pat) && isBareIntoCallR3(ls.Init) {
		ck.errorf(startPos(ls.Init), "E0282", "type annotations needed")
		return
	}
	if ls.Type != nil {
		// Check `let a: [_; 3]; let b; [a, b] = Default::default();`
		ck.checkNestedArrayDestructAmbigE0282(ls, rest)
		return
	}
	if ls.Init == nil {
		return
	}
	ck.checkLitLocalMethodE0689(ls, rest)
	// Check `let (tx, rx) = channel(); spawn(move || { tx.send(Foo { foo: PhantomData }); });`
	ck.checkChannelPhantomSendE0282(ls, rest)
	ip, ok := ls.Pat.(*syntax.IdentPat)
	if !ok || ip.Name == "_" {
		return
	}
	name := ip.Name
	init := unparenExpr(ls.Init)
	ck.checkLetInitAmbigE0282(ls, name, init, rest, sc)

	// (a) `let a = [elem; _];` where `a` is never mentioned in `rest`.
	if ar, ok := init.(*syntax.ArrayRepeatExpr); ok {
		if _, isUnder := unparenExpr(ar.Len).(*syntax.UnderscoreExpr); isUnder {
			if !identMentionedInStmtsR3(name, rest) {
				ck.errorf(patPosR3(ls.Pat), "E0284", "type annotations needed")
				return
			}
		}
	}

	// (b) `let sum = ...sum();` (or `.product()`) without turbofish where `sum` is never concretely typed in `rest`.
	if mc, ok := init.(*syntax.MethodCallExpr); ok && (mc.Method == "sum" || mc.Method == "product") && mc.Turbo == nil && len(mc.Args) == 0 {
		if !ck.userDefinesCustomMethodR3(mc.Method) && !identConstrainedInStmtsR3(name, rest) {
			ck.errorf(ls.Pos, "E0283", "type annotations needed")
			return
		}
	}

	// (c) `let y = x.into();` without turbofish where `x` has concrete user type with >= 2 `From`/`Into` impls
	// and `y` is never used/constrained in `rest`.
	if mc, ok := init.(*syntax.MethodCallExpr); ok && mc.Method == "into" && mc.Turbo == nil && len(mc.Args) == 0 {
		rt := stripRefs(ck.exprTys[mc.Recv])
		if rt.known() && rt.Def.Mod != nil && rt.Def.Mod.Crate == ck.in.g.main {
			if ck.countFromIntoTargetsForR3(rt.Def) >= 2 && !identMentionedInStmtsR3(name, rest) {
				ck.errorf(ls.Pos, "E0283", "type annotations needed")
				return
			}
		}
	}
}

func (ck *checker) countFromIntoTargetsForR3(srcDef *TypeDef) int {
	count := 0
	for _, im := range ck.in.g.userImpls {
		if im.Trait == nil || im.Item == nil {
			continue
		}
		if im.Trait.Name == "From" && im.Item.Trait != nil && len(im.Item.Trait.Segments) > 0 {
			last := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
			if last.Args != nil && len(last.Args.Args) == 1 && last.Args.Args[0].Type != nil {
				var at *Ty
				ck.quiet(func() { at = ck.resolve(last.Args.Args[0].Type) })
				if at.known() && at.Def == srcDef {
					count++
				}
			}
		} else if im.Trait.Name == "Into" && im.SelfDef == srcDef {
			count++
		}
	}
	return count
}

func identMentionedInStmtsR3(name string, stmts []syntax.Stmt) bool {
	found := false
	for _, st := range stmts {
		visitSyntax(st, func(n any) bool {
			if pe, ok := n.(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) && pe.Path.Segments[0].Name == name {
				found = true
				return false
			}
			return true
		})
		if found {
			return true
		}
	}
	return false
}

// identConstrainedInStmtsR3 reports whether `name` is used in any way OTHER than a
// comparison (`>`, `<`, `>=`, `<=`, `==`, `!=`) against a literal/var or unused.
func identConstrainedInStmtsR3(name string, stmts []syntax.Stmt) bool {
	constrained := false
	for _, st := range stmts {
		if ls, ok := st.(*syntax.LetStmt); ok && ls.Init != nil {
			if be, ok := unparenExpr(ls.Init).(*syntax.BinaryExpr); ok {
				switch be.Op {
				case ">", "<", ">=", "<=", "==", "!=":
					// Comparing `sum > 0` does NOT constrain `sum`!
					continue
				}
			}
		}
		if es, ok := st.(*syntax.ExprStmt); ok && es.Expr != nil {
			if be, ok := unparenExpr(es.Expr).(*syntax.BinaryExpr); ok {
				switch be.Op {
				case ">", "<", ">=", "<=", "==", "!=":
					continue
				}
			}
		}
		if identMentionedInStmtsR3(name, []syntax.Stmt{st}) {
			constrained = true
			break
		}
	}
	return constrained
}

// ============================================================================
// Batch 3: E0282 rules
// ============================================================================

// 3.1: Closure inside array literal `[|s| s.method()]` passed to generic `[F; N]` parameter.
func (ck *checker) checkClosureInArrayCallE0282(e *syntax.CallExpr) {
	if e == nil || len(e.Args) == 0 {
		return
	}
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd == nil || fd.Item == nil {
		return
	}
	for i, prm := range fd.Item.Sig.Params {
		if i >= len(e.Args) {
			break
		}
		at, ok := unparenType(prm.Type).(*syntax.ArrayType)
		if !ok || bareParam(at.Elem) == "" {
			continue
		}
		arr, ok := unparenExpr(e.Args[i]).(*syntax.ArrayExpr)
		if !ok || len(arr.Elems) == 0 {
			continue
		}
		for _, el := range arr.Elems {
			cl, ok := unparenExpr(el).(*syntax.ClosureExpr)
			if !ok || len(cl.Params) == 0 {
				continue
			}
			for _, cp := range cl.Params {
				if cp.Type != nil {
					continue
				}
				pname := closureParamBindNameR3(cp.Pat)
				if pname != "" && closureCallsMethodOnParamR3(cl.Body, pname) {
					ck.errorf(cl.Pos, "E0282", "type annotations needed")
					return
				}
			}
		}
	}
}

func closureCallsMethodOnParamR3(body syntax.Expr, pname string) bool {
	found := false
	visitSyntax(body, func(n any) bool {
		if mc, ok := n.(*syntax.MethodCallExpr); ok {
			if pe, ok := unparenExpr(mc.Recv).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) && pe.Path.Segments[0].Name == pname {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// 3.2: Calling a diverging expression `{ return () } ()` -> E0282.
func (ck *checker) checkCallDivergingE0282(e *syntax.CallExpr) {
	if e == nil || e.Fn == nil {
		return
	}
	fn := unparenExpr(e.Fn)
	switch fn.(type) {
	case *syntax.BlockExpr, *syntax.ReturnExpr, *syntax.BreakExpr, *syntax.ContinueExpr:
		if isNever(ck.exprTys[e.Fn]) || isNever(ck.exprTys[fn]) {
			ck.errorf(startPos(e.Fn), "E0282", "type annotations needed")
		}
	}
}

// 3.3: `swap::<&mut _>(transmute(&a), transmute(&b))` — turbofish containing `_` where all
// args are bare `transmute(...)` calls -> E0282.
func (ck *checker) checkSwapTransmuteInferE0282(e *syntax.CallExpr) {
	if e == nil || len(e.Args) == 0 {
		return
	}
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return
	}
	last := pe.Path.Segments[len(pe.Path.Segments)-1]
	if last.Args == nil || !hasInferArg(last.Args) {
		return
	}
	allTransmute := true
	for _, a := range e.Args {
		ce, ok := unparenExpr(a).(*syntax.CallExpr)
		if !ok {
			allTransmute = false
			break
		}
		fpe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
		if !ok || fpe.Path == nil || len(fpe.Path.Segments) == 0 {
			allTransmute = false
			break
		}
		flast := fpe.Path.Segments[len(fpe.Path.Segments)-1]
		if flast.Name != "transmute" || flast.Args != nil {
			allTransmute = false
			break
		}
	}
	if allTransmute {
		ck.errorf(e.Pos, "E0282", "type annotations needed")
	}
}

// 3.4: `Self::Output::Simple {}` — GAT struct/enum variant literal without GAT generic args -> E0282.
func (ck *checker) checkGatVariantStructInferE0282(se *syntax.StructExpr, sc *fnScopeR3) {
	if se == nil || se.Path == nil || se.Path.QSelf != nil || len(se.Path.Segments) != 3 {
		return
	}
	if sc == nil || sc.implItem == nil {
		return
	}
	segs := se.Path.Segments
	if segs[0].Name != "Self" || segs[1].Args != nil {
		return
	}
	assocName := segs[1].Name
	// Check if `sc.implItem` defines a GAT `type <assocName><T> = ...` with at least one type param.
	for _, it := range sc.implItem.Items {
		ta, ok := it.(*syntax.TypeAliasItem)
		if !ok || ta.Name != assocName || len(ta.Generics.Params) == 0 {
			continue
		}
		hasTyParam := false
		for _, gp := range ta.Generics.Params {
			if gp.Kind == syntax.TypeParam && gp.Default == nil {
				hasTyParam = true
				break
			}
		}
		if hasTyParam && len(se.Fields) == 0 && se.Base == nil {
			ck.errorf(se.Pos, "E0282", "type annotations needed")
			return
		}
	}
}

// 3.5: `.or_else(|e| { panic!(...); }).unwrap()` — diverging `or_else` closure leaves error type unconstrained -> E0282.
func (ck *checker) checkOrElseDivergingUnwrapE0282(mc *syntax.MethodCallExpr) {
	if mc == nil || !ck.closedCrate() {
		return
	}
	switch mc.Method {
	case "unwrap", "expect", "ok", "is_ok", "is_err", "unwrap_or", "unwrap_or_default", "unwrap_or_else":
	default:
		return
	}
	oe, ok := unparenExpr(mc.Recv).(*syntax.MethodCallExpr)
	if !ok || oe.Method != "or_else" || oe.Turbo != nil || len(oe.Args) != 1 {
		return
	}
	cl, ok := unparenExpr(oe.Args[0]).(*syntax.ClosureExpr)
	if !ok || cl.Ret != nil || cl.Body == nil {
		return
	}
	// Check if closure body unconditionally diverges (`panic!`, `todo!`, `unimplemented!`, `unreachable!`, `return`, `loop {}`).
	diverges := false
	if blk, ok := unparenExpr(cl.Body).(*syntax.BlockExpr); ok {
		diverges = !fnBodyMayConstrainReturnR3("", blk)
	} else {
		diverges = isAlwaysDivergingExprR3(cl.Body)
	}
	if !diverges {
		return
	}
	// Ensure `oe.Recv` is a Result (not Option: Option::or_else has no E param!).
	if ck.exprLooksLikeOptionR3(oe.Recv) {
		return
	}
	ck.errorf(cl.Pos, "E0282", "type annotations needed")
}

func (ck *checker) exprLooksLikeOptionR3(e syntax.Expr) bool {
	if t := stripRefs(ck.exprTys[e]); t.known() && t.Def == optionDef {
		return true
	}
	if mc, ok := unparenExpr(e).(*syntax.MethodCallExpr); ok {
		switch mc.Method {
		case "ok", "err", "next", "first", "last", "get", "pop", "find", "strip_prefix", "strip_suffix", "checked_add", "checked_sub":
			return true
		}
	}
	return false
}

// 3.6: Trait method whose trait/impl type param does NOT appear in Self, params, or ret at all -> E0282.
// Covers `().foo(|| ())` (`impl<T> Foo<T> for ()`) AND `InMemoryStore.get_raw(&String::default())`
// (`impl<K> Store<String, HashMap<K, String>> for InMemoryStore`).
func (ck *checker) checkUnconstrainedTraitParamMethodE0282(mc *syntax.MethodCallExpr) {
	if mc == nil || mc.Turbo != nil || !ck.closedCrate() {
		return
	}
	rt := stripRefs(ck.exprTys[mc.Recv])
	if !rt.known() {
		return
	}
	// Skip if `rt.Def` has an inherent method of that name.
	for _, im := range rt.Def.Impls {
		if im.Trait == nil && im.Fns[mc.Method] != nil {
			return
		}
	}
	var matchingImpls []*Impl
	for _, im := range rt.Def.Impls {
		if im.Trait == nil || im.Trait.Item == nil || im.Item == nil {
			continue
		}
		if im.Fns[mc.Method] == nil && im.Trait.Fns[mc.Method] == nil {
			continue
		}
		matchingImpls = append(matchingImpls, im)
	}
	if len(matchingImpls) != 1 {
		return
	}
	im := matchingImpls[0]
	if len(im.Item.Generics.Params) == 0 {
		return
	}
	// Find method signature in the impl or trait.
	var sig *syntax.FnSig
	if fn := im.Fns[mc.Method]; fn != nil && fn.Item != nil {
		sig = &fn.Item.Sig
	} else if fn := im.Trait.Fns[mc.Method]; fn != nil && fn.Item != nil {
		sig = &fn.Item.Sig
	}
	if sig == nil {
		return
	}
	// For each impl type parameter `P`: if `P` does NOT appear in `im.Item.SelfTy`, NOT in `sig.Params`,
	// NOT in `sig.Ret`, and NOT in any where-clause bound that might fix it via another constrained param:
	// then `P` is completely unconstrained at the call site!
	for _, gp := range im.Item.Generics.Params {
		if gp.Kind != syntax.TypeParam {
			continue
		}
		p := gp.Name
		if exprOrTypeMentionsNameR3(im.Item.SelfTy, p) {
			continue
		}
		// Check if `p` appears in method params or ret (note: in trait sig, check trait param mapped to `p`).
		if exprOrTypeMentionsNameR3(sig.Params, p) || exprOrTypeMentionsNameR3(sig.Ret, p) {
			continue
		}
		// Also check if `im.Item.Trait` maps `p` to a trait type param `TP` that appears in `trSig`!
		if traitParamForImplParamUsedR3(im.Item, im.Trait.Item, mc.Method, p) {
			continue
		}
		// Skip if `p` appears in any param bound or where-clause (could be inferred via trait solving).
		inBounds := len(gp.Bounds) > 0
		if !inBounds {
			for _, other := range im.Item.Generics.Params {
				if exprOrTypeMentionsNameR3(other.Bounds, p) {
					inBounds = true
					break
				}
			}
		}
		if !inBounds {
			for _, w := range im.Item.Generics.Where {
				if exprOrTypeMentionsNameR3(w.Type, p) || exprOrTypeMentionsNameR3(w.Bounds, p) {
					inBounds = true
					break
				}
			}
		}
		if inBounds {
			continue
		}
		ck.errorf(mc.Pos, "E0282", "type annotations needed")
		return
	}
}

func traitParamForImplParamUsedR3(im *syntax.ImplItem, tr *syntax.TraitItem, method, implParam string) bool {
	if im.Trait == nil || len(im.Trait.Segments) == 0 {
		return false
	}
	last := im.Trait.Segments[len(im.Trait.Segments)-1]
	if last.Args == nil {
		return false
	}
	// Find which trait type parameter(s) receive `implParam`.
	var trTyParams []string
	for _, gp := range tr.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			trTyParams = append(trTyParams, gp.Name)
		}
	}
	var trSig *syntax.FnSig
	for _, it := range tr.Items {
		if fn, ok := it.(*syntax.FnItem); ok && fn.Name == method {
			trSig = &fn.Sig
			break
		}
	}
	if trSig == nil {
		return false
	}
	ai := 0
	for _, a := range last.Args.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if ai < len(trTyParams) && exprOrTypeMentionsNameR3(a.Type, implParam) {
			tp := trTyParams[ai]
			if exprOrTypeMentionsNameR3(trSig.Params, tp) || exprOrTypeMentionsNameR3(trSig.Ret, tp) {
				return true
			}
		}
		ai++
	}
	return false
}

// 3.7: `S(std::marker::PhantomData).foo();` — constructing a generic tuple struct solely from
// bare `PhantomData` without turbofish and calling a method returning `Self::A` as a bare statement.
func (ck *checker) checkPhantomStructMethodE0282(mc *syntax.MethodCallExpr) {
	if mc == nil || mc.Turbo != nil || !ck.closedCrate() {
		return
	}
	ce, ok := unparenExpr(mc.Recv).(*syntax.CallExpr)
	if !ok || len(ce.Args) != 1 || !isBarePhantomDataR3(ce.Args[0]) {
		return
	}
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return
	}
	last := pe.Path.Segments[len(pe.Path.Segments)-1]
	if last.Args != nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsType, ck.mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
		return
	}
	if si, ok := td.Item.(*syntax.StructItem); ok && len(si.Generics.Params) > 0 {
		// Check that `td` has at least one unconstrained type parameter without default.
		for _, gp := range si.Generics.Params {
			if gp.Kind == syntax.TypeParam && gp.Default == nil {
				ck.errorf(mc.Pos, "E0282", "type annotations needed")
				return
			}
		}
	}
}

func isBarePhantomDataR3(e syntax.Expr) bool {
	pe, ok := unparenExpr(e).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
		return false
	}
	last := pe.Path.Segments[len(pe.Path.Segments)-1]
	return last.Name == "PhantomData" && last.Args == nil
}

// 3.8: Refutable slice pattern with `.into()` (`if let [a, b] = x.into()` or `if let &[a, b] = x.into()`).
func (ck *checker) checkRefutableSlicePatIntoE0282(ie *syntax.IfExpr) {
	if ie == nil || !ck.closedCrate() {
		return
	}
	le, ok := unparenExpr(ie.Cond).(*syntax.LetExpr)
	if !ok {
		return
	}
	if isSlicePatR3(le.Pat) && isBareIntoCallR3(le.X) {
		ck.errorf(startPos(le.X), "E0282", "type annotations needed")
	}
}

func isSlicePatR3(p syntax.Pat) bool {
	for {
		switch x := p.(type) {
		case *syntax.RefPat:
			p = x.Elem
		case *syntax.SlicePat:
			return true
		default:
			return false
		}
	}
}

func isBareIntoCallR3(e syntax.Expr) bool {
	mc, ok := unparenExpr(e).(*syntax.MethodCallExpr)
	return ok && mc.Method == "into" && mc.Turbo == nil && len(mc.Args) == 0
}

// 3.9: `for (ref i,) in [].iter() { i.clone(); }` — iterating empty array literal with unknown elem type.
func (ck *checker) checkForEmptyIterE0282(fe *syntax.ForExpr) {
	if fe == nil || fe.Iter == nil || fe.Body == nil || !ck.closedCrate() {
		return
	}
	if !isEmptyArrayIterR3(fe.Iter) {
		return
	}
	// If the loop pattern binds a variable (inside a tuple/ref/ident pat) and the body calls a method on it
	// without any concrete type annotation in the body -> E0282.
	var bound []string
	collectPatBindNamesR3(fe.Pat, &bound)
	if len(bound) == 0 {
		return
	}
	for _, b := range bound {
		if closureCallsMethodOnParamR3(fe.Body, b) && !blockAnnotatesVarR3(fe.Body, b) {
			ck.errorf(fe.Body.Pos, "E0282", "type annotations needed")
			return
		}
	}
}

func isEmptyArrayIterR3(e syntax.Expr) bool {
	e = unparenExpr(e)
	if arr, ok := e.(*syntax.ArrayExpr); ok && len(arr.Elems) == 0 {
		return true
	}
	if mc, ok := e.(*syntax.MethodCallExpr); ok && (mc.Method == "iter" || mc.Method == "iter_mut" || mc.Method == "into_iter") && len(mc.Args) == 0 {
		if arr, ok := unparenExpr(mc.Recv).(*syntax.ArrayExpr); ok && len(arr.Elems) == 0 {
			return true
		}
	}
	return false
}

func collectPatBindNamesR3(p syntax.Pat, out *[]string) {
	visitSyntax(p, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok && ip.Name != "_" {
			*out = append(*out, ip.Name)
		}
		return true
	})
}

func blockAnnotatesVarR3(b *syntax.BlockExpr, name string) bool {
	found := false
	visitSyntax(b, func(n any) bool {
		if ls, ok := n.(*syntax.LetStmt); ok && ls.Type != nil && ls.Init != nil {
			if exprMentionsIdentR3(ls.Init, name) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func exprMentionsIdentR3(e syntax.Expr, name string) bool {
	found := false
	visitSyntax(e, func(n any) bool {
		if pe, ok := n.(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) && pe.Path.Segments[0].Name == name {
			found = true
			return false
		}
		return true
	})
	return found
}

// 3.10: `core::mem::offset_of!(Foo<_>, x)` -> E0282.
func (ck *checker) checkOffsetOfInferE0282(mac *syntax.MacroCall) {
	if mac == nil || mac.Path == nil || len(mac.Path.Segments) == 0 {
		return
	}
	if mac.Path.Segments[len(mac.Path.Segments)-1].Name != "offset_of" {
		return
	}
	// Scan tokens before the first top-level comma for `_` inside `<...>`.
	angleDepth := 0
	for _, tok := range mac.Tokens {
		if angleDepth == 0 && tok.Text == "," {
			break
		}
		if tok.Text == "<" {
			angleDepth++
		} else if tok.Text == ">" && angleDepth > 0 {
			angleDepth--
		} else if angleDepth > 0 && tok.Text == "_" {
			ck.errorf(tok.Pos, "E0282", "type annotations needed")
			return
		}
	}
}

// 3.11: Block-level E0282 checks on `let` statements.
func (ck *checker) checkNestedArrayDestructAmbigE0282(ls *syntax.LetStmt, rest []syntax.Stmt) {
	// Pattern: `let a: [_; 3]; let b; [a, b] = Default::default();` with no concrete type hint in `rest`.
	ip, ok := ls.Pat.(*syntax.IdentPat)
	if !ok || ip.Name == "_" || ls.Init != nil {
		return
	}
	at, ok := unparenType(ls.Type).(*syntax.ArrayType)
	if !ok {
		return
	}
	if _, isUnder := unparenType(at.Elem).(*syntax.InferType); !isUnder {
		return
	}
	// Look for `[a, b] = Default::default();` where `b` is an unannotated `let b;` and neither `a` nor `b` is used after!
	var bName string
	assignIdx := -1
	for i, st := range rest {
		if bls, ok := st.(*syntax.LetStmt); ok && bls.Type == nil && bls.Init == nil {
			if bip, ok := bls.Pat.(*syntax.IdentPat); ok && bip.Name != "_" {
				bName = bip.Name
			}
		}
		if es, ok := st.(*syntax.ExprStmt); ok && es.Expr != nil {
			if ae, ok := unparenExpr(es.Expr).(*syntax.AssignExpr); ok && ae.Op == "=" && isBareDefaultCallR3(ae.R) {
				if arr, ok := unparenExpr(ae.L).(*syntax.ArrayExpr); ok && len(arr.Elems) == 2 {
					if exprIsIdentR3(arr.Elems[0], ip.Name) && bName != "" && exprIsIdentR3(arr.Elems[1], bName) {
						assignIdx = i
						break
					}
				}
			}
		}
	}
	if assignIdx >= 0 {
		after := rest[assignIdx+1:]
		if !identMentionedInStmtsR3(ip.Name, after) && !identMentionedInStmtsR3(bName, after) {
			ck.errorf(ls.Pos, "E0282", "type annotations needed")
		}
	}
}

func exprIsIdentR3(e syntax.Expr, name string) bool {
	pe, ok := unparenExpr(e).(*syntax.PathExpr)
	return ok && isSimpleIdentPath(pe.Path) && pe.Path.Segments[0].Name == name
}

func (ck *checker) checkChannelPhantomSendE0282(ls *syntax.LetStmt, rest []syntax.Stmt) {
	// `let (tx, rx) = channel();` followed by `tx.send(Foo { foo: PhantomData })` where `rx` is never used.
	tp, ok := ls.Pat.(*syntax.TuplePat)
	if !ok || len(tp.Elems) != 2 {
		return
	}
	txPat, ok1 := tp.Elems[0].(*syntax.IdentPat)
	rxPat, ok2 := tp.Elems[1].(*syntax.IdentPat)
	if !ok1 || !ok2 {
		return
	}
	ce, ok := unparenExpr(ls.Init).(*syntax.CallExpr)
	if !ok || len(ce.Args) != 0 {
		return
	}
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 || pe.Path.Segments[len(pe.Path.Segments)-1].Name != "channel" {
		return
	}
	if rxPat.Name != "_" && identMentionedInStmtsR3(rxPat.Name, rest) {
		return
	}
	// Check if `tx.send(Struct { field: PhantomData })` appears in `rest`.
	for _, st := range rest {
		visitSyntax(st, func(n any) bool {
			mc, ok := n.(*syntax.MethodCallExpr)
			if !ok || mc.Method != "send" || len(mc.Args) != 1 || !exprIsIdentR3(mc.Recv, txPat.Name) {
				return true
			}
			if se, ok := unparenExpr(mc.Args[0]).(*syntax.StructExpr); ok && len(se.Fields) == 1 && isBarePhantomDataR3(se.Fields[0].Value) {
				if se.Path != nil && len(se.Path.Segments) > 0 && se.Path.Segments[len(se.Path.Segments)-1].Args == nil {
					ck.errorf(mc.Pos, "E0282", "type annotations needed")
					return false
				}
			}
			return true
		})
	}
}

func (ck *checker) checkLetInitAmbigE0282(ls *syntax.LetStmt, name string, init syntax.Expr, rest []syntax.Stmt, sc *fnScopeR3) {
	// (1) `let x = &Default::default(); x[1]; ...` -> indexing an unconstrained `&Default::default()`!
	if re, ok := init.(*syntax.RefExpr); ok && !re.Raw && isBareDefaultCallR3(re.X) {
		for _, st := range rest {
			if stmtIndexesIdentR3(st, name) {
				ck.errorf(ls.Pos, "E0282", "type annotations needed")
				return
			}
			// Stop if an earlier statement constrains `name`.
			if stmtConstrainsIdentR3(st, name) {
				break
			}
		}
	}

	// (2) `let x = Vec::new();` or `let rows = vec![Vec::new()];` or `let mut buffer = ArrayVec::new();`
	if ck.isUnconstrainedEmptyContainerInitR3(init) {
		// Case 2a: `x[idx].method()` (e.g. `rows[0usize].clone()`, `values[0usize].len()`) or `x.last().unwrap().0.clone()`
		// with NO concrete element constraint in `rest`!
		if !identConstrainedByPushOrTypeR3(name, rest) {
			for _, st := range rest {
				if stmtCallsAmbigElemMethodOnR3(st, name) {
					ck.errorf(ls.Pos, "E0282", "type annotations needed")
					return
				}
			}
		}
		// Case 2b: `let mut x = Vec::new(); x.foo();` where `Vec` has >= 2 impls of trait `Foo`!
		for _, st := range rest {
			if mc := findDirectMethodCallOnR3(st, name); mc != nil && mc.Turbo == nil {
				if tr := ck.findMultiVecImplTraitForMethodR3(mc.Method); tr != nil {
					// Check if assigned to a typed `let y: WrongRet = x.foo();` (E0308!) vs bare `x.foo();` (E0282/E0283!).
					if !ck.checkMultiVecMethodRetMismatchE0308(st, mc, tr) && !identConstrainedByPushOrTypeR3(name, rest) {
						ck.errorf(ls.Pos, "E0282", "type annotations needed")
						ck.errorf(mc.Pos, "E0283", "type annotations needed")
					}
					return
				}
			}
		}
	}

	// (3) `let var_fn = Value::wrap(); let _ = var_fn.clone();` (generic ADT assoc fn with >= 2 impls and only clone/unused)
	if ce, ok := init.(*syntax.CallExpr); ok && len(ce.Args) == 0 {
		if pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && len(pe.Path.Segments) == 2 {
			if pe.Path.Segments[0].Args == nil && pe.Path.Segments[1].Args == nil {
				typePath := &syntax.Path{Pos: pe.Path.Pos, Global: pe.Path.Global, Segments: pe.Path.Segments[:1]}
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(typePath, nsType, ck.mod, nil) })
				if td, ok := ent.(*TypeDef); ok && td != nil && td.Mod != nil && td.Mod.Crate == ck.in.g.main {
					method := pe.Path.Segments[1].Name
					matches := 0
					for _, im := range td.Impls {
						if im.Fns[method] != nil || (im.Trait != nil && im.Trait.Fns[method] != nil) {
							matches++
						}
					}
					if matches >= 2 && identOnlyClonedOrUnusedR3(name, rest) {
						ck.errorf(ls.Pos, "E0282", "type annotations needed")
						return
					}
				}
			}
		}
	}

	// (4) Repeat expressions with unconstrained generic/count & non-blanket Copy impls:
	// `let b = [Foo(PhantomData); _];` / `let a = [Foo::<_>; 2];` / `let x = &[Foo::<_>; _];`
	// `let x = [Foo(PhantomData); 2]; extract(x).max(2);`
	if ck.checkRepeatExprCopyGuessAmbigE0282(ls, name, init, rest) {
		return
	}

	// (5) `let x = |r| { let v = r?; Ok(v) }; let _ = x(x(Ok(())));`
	if cl, ok := init.(*syntax.ClosureExpr); ok && len(cl.Params) == 1 && cl.Params[0].Type == nil && cl.Ret == nil {
		if isOkTryPassthroughClosureR3(cl) && closureOnlyCalledWithOkR3(name, rest) {
			ck.errorf(cl.Pos, "E0282", "type annotations needed")
			return
		}
	}

	// (6) `let f = |x: &str| x.parse().unwrap(); vec[f(s)].push(10);`
	if cl, ok := init.(*syntax.ClosureExpr); ok && len(cl.Params) == 1 && cl.Ret == nil {
		if isUnannotatedParseUnwrapClosureR3(cl) {
			for _, st := range rest {
				if stmtUsesCallAsIndexR3(st, name) {
					ck.errorf(cl.Pos, "E0282", "type annotations needed")
					return
				}
			}
		}
	}
}

func (ck *checker) isUnconstrainedEmptyContainerInitR3(e syntax.Expr) bool {
	e = unparenExpr(e)
	switch x := e.(type) {
	case *syntax.CallExpr:
		if len(x.Args) != 0 {
			return false
		}
		pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) < 2 {
			return false
		}
		n := len(pe.Path.Segments)
		tseg, mseg := pe.Path.Segments[n-2], pe.Path.Segments[n-1]
		if tseg.Args != nil || mseg.Args != nil || mseg.Name != "new" {
			return false
		}
		if tseg.Name == "Vec" {
			return true
		}
		// Generic user container struct `ArrayVec::new()` with no turbofish.
		typePath := &syntax.Path{Pos: pe.Path.Pos, Global: pe.Path.Global, Segments: pe.Path.Segments[:n-1]}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(typePath, nsType, ck.mod, nil) })
		if td, ok := ent.(*TypeDef); ok && td != nil && td.Mod != nil && td.Mod.Crate == ck.in.g.main {
			if si, ok := td.Item.(*syntax.StructItem); ok && len(si.Generics.Params) > 0 {
				return true
			}
		}
	case *syntax.MacroExpr:
		if x.Mac != nil && x.Mac.Path != nil && len(x.Mac.Path.Segments) > 0 && x.Mac.Path.Segments[len(x.Mac.Path.Segments)-1].Name == "vec" {
			var ex syntax.Expr
			ck.quiet(func() { ex = ck.in.expandExprMacro(x.Mac, ck.frame()) })
			if ex != nil {
				found := false
				visitSyntax(ex, func(n any) bool {
					if arr, ok := n.(*syntax.ArrayExpr); ok && len(arr.Elems) == 1 && ck.isUnconstrainedEmptyContainerInitR3(arr.Elems[0]) {
						found = true
						return false
					}
					return true
				})
				return found
			}
		}
	}
	return false
}

func stmtIndexesIdentR3(st syntax.Stmt, name string) bool {
	found := false
	visitSyntax(st, func(n any) bool {
		if ix, ok := n.(*syntax.IndexExpr); ok && exprIsIdentR3(ix.X, name) {
			found = true
			return false
		}
		return true
	})
	return found
}

func stmtConstrainsIdentR3(st syntax.Stmt, name string) bool {
	if ls, ok := st.(*syntax.LetStmt); ok && ls.Type != nil && ls.Init != nil && exprIsIdentR3(ls.Init, name) {
		return true
	}
	return false
}

func identConstrainedByPushOrTypeR3(name string, stmts []syntax.Stmt) bool {
	for _, st := range stmts {
		if stmtConstrainsIdentR3(st, name) {
			return true
		}
		constrained := false
		visitSyntax(st, func(n any) bool {
			if mc, ok := n.(*syntax.MethodCallExpr); ok && exprIsIdentR3(mc.Recv, name) {
				if mc.Method == "push" || mc.Method == "insert" || mc.Method == "extend" {
					constrained = true
					return false
				}
			}
			if ret, ok := n.(*syntax.ReturnExpr); ok && exprIsIdentR3(ret.X, name) {
				constrained = true
				return false
			}
			if ce, ok := n.(*syntax.CallExpr); ok {
				for _, a := range ce.Args {
					if exprIsIdentR3(a, name) {
						constrained = true
						return false
					}
					if re, ok := unparenExpr(a).(*syntax.RefExpr); ok && exprIsIdentR3(re.X, name) {
						constrained = true
						return false
					}
				}
			}
			return true
		})
		if constrained {
			return true
		}
	}
	return false
}

func stmtCallsAmbigElemMethodOnR3(st syntax.Stmt, name string) bool {
	found := false
	visitSyntax(st, func(n any) bool {
		mc, ok := n.(*syntax.MethodCallExpr)
		if !ok {
			return true
		}
		// `name[idx].clone()` or `name[idx].len()`
		if ix, ok := unparenExpr(mc.Recv).(*syntax.IndexExpr); ok && exprIsIdentR3(ix.X, name) {
			found = true
			return false
		}
		// `name.last().unwrap().0.clone()`; a field of name itself
		// (`b.items.push(x)` on a generic user struct) has a known type.
		if fe, ok := unparenExpr(mc.Recv).(*syntax.FieldExpr); ok {
			if exprMentionsIdentR3(fe.X, name) && !exprIsIdentR3(fe.X, name) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func findDirectMethodCallOnR3(st syntax.Stmt, name string) *syntax.MethodCallExpr {
	var found *syntax.MethodCallExpr
	visitSyntax(st, func(n any) bool {
		if mc, ok := n.(*syntax.MethodCallExpr); ok && exprIsIdentR3(mc.Recv, name) {
			found = mc
			return false
		}
		return true
	})
	return found
}

func (ck *checker) findMultiVecImplTraitForMethodR3(method string) *TraitDef {
	byTrait := map[*TraitDef]int{}
	for _, im := range ck.in.g.userImpls {
		if im.Trait == nil || im.SelfDef != vecDef {
			continue
		}
		if im.Fns[method] != nil || im.Trait.Fns[method] != nil {
			byTrait[im.Trait]++
		}
	}
	for tr, cnt := range byTrait {
		if cnt >= 2 {
			return tr
		}
	}
	return nil
}

func (ck *checker) checkMultiVecMethodRetMismatchE0308(st syntax.Stmt, mc *syntax.MethodCallExpr, tr *TraitDef) bool {
	ls, ok := st.(*syntax.LetStmt)
	if !ok || ls.Type == nil || unparenExpr(ls.Init) != mc {
		return false
	}
	fn := tr.Fns[mc.Method]
	if fn == nil || fn.Item == nil || fn.Item.Sig.Ret == nil {
		return false
	}
	var wantTy, gotTy *Ty
	ck.quiet(func() {
		wantTy = ck.resolve(ls.Type)
		gotTy = ck.resolve(fn.Item.Sig.Ret)
	})
	if wantTy.known() && gotTy.known() && !sameConcreteTyR3(wantTy, gotTy) {
		ck.errorf(mc.Pos, "E0308", "mismatched types: expected `%s`, found `%s`", diagTypeName(wantTy), diagTypeName(gotTy))
		return true
	}
	return false
}

func identOnlyClonedOrUnusedR3(name string, stmts []syntax.Stmt) bool {
	for _, st := range stmts {
		if !identMentionedInStmtsR3(name, []syntax.Stmt{st}) {
			continue
		}
		// Allow `let _ = name.clone();`
		if ls, ok := st.(*syntax.LetStmt); ok && ls.Type == nil && ls.Init != nil {
			if mc, ok := unparenExpr(ls.Init).(*syntax.MethodCallExpr); ok && mc.Method == "clone" && exprIsIdentR3(mc.Recv, name) {
				continue
			}
		}
		return false
	}
	return true
}

func (ck *checker) checkRepeatExprCopyGuessAmbigE0282(ls *syntax.LetStmt, name string, init syntax.Expr, rest []syntax.Stmt) bool {
	e := unparenExpr(init)
	if re, ok := e.(*syntax.RefExpr); ok && !re.Raw {
		e = unparenExpr(re.X)
	}
	ar, ok := e.(*syntax.ArrayRepeatExpr)
	if !ok {
		return false
	}
	_, lenIsUnder := unparenExpr(ar.Len).(*syntax.UnderscoreExpr)

	// Check if element is `Foo::<_>` or `Foo(PhantomData)` where `Foo` has concrete-only Copy impls (not blanket).
	elem := unparenExpr(ar.Elem)
	var elemDef *TypeDef
	elemHasInfer := false
	switch ex := elem.(type) {
	case *syntax.PathExpr:
		if ex.Path != nil && len(ex.Path.Segments) > 0 {
			last := ex.Path.Segments[len(ex.Path.Segments)-1]
			if last.Args != nil && hasInferArg(last.Args) {
				elemHasInfer = true
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(ex.Path, nsType, ck.mod, nil) })
				if td, ok := ent.(*TypeDef); ok {
					elemDef = td
				}
			}
		}
	case *syntax.CallExpr:
		if len(ex.Args) == 1 && isBarePhantomDataR3(ex.Args[0]) {
			if pe, ok := unparenExpr(ex.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 && pe.Path.Segments[len(pe.Path.Segments)-1].Args == nil {
				elemHasInfer = true
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsType, ck.mod, nil) })
				if td, ok := ent.(*TypeDef); ok {
					elemDef = td
				}
			}
		}
	}

	if elemHasInfer && elemDef != nil && elemDef.Mod != nil && elemDef.Mod.Crate == ck.in.g.main {
		if ck.hasConcreteOnlyCopyImplR3(elemDef) {
			ck.errorf(ar.Pos, "E0282", "type annotations needed")
			return true
		}
	}
	// Also `let b = ["string".to_string(); _];` when followed by `let a = [Foo::<_>; 2];` (no concrete count!)
	if lenIsUnder && !isConstRepeatElemR3(ar.Elem) {
		// Check if `rest` does NOT provide a concrete literal count via a direct type annotation on `name`.
		if !stmtListHasTypeAnnotForR3(rest, name) {
			// Check if `rest` has any `[Foo::<_>; ...]` or `tie_and_make_goal(&1, &name)` where count is tied to an infer var!
			for _, st := range rest {
				if stmtHasInferRepeatR3(st) {
					ck.errorf(ar.Pos, "E0282", "type annotations needed")
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) hasConcreteOnlyCopyImplR3(td *TypeDef) bool {
	hasConcrete := false
	for _, im := range td.Impls {
		if im.Trait != nil && im.Trait.Name == "Copy" && im.Item != nil {
			if len(im.Item.Generics.Params) == 0 {
				hasConcrete = true
			} else {
				// Has generic Copy impl; check if it's only lifetime params (still concrete type arg!).
				hasNonLt := false
				for _, gp := range im.Item.Generics.Params {
					if gp.Kind != syntax.LifetimeParam {
						hasNonLt = true
						break
					}
				}
				if hasNonLt {
					return false
				}
				hasConcrete = true
			}
		}
	}
	return hasConcrete
}

func isConstRepeatElemR3(e syntax.Expr) bool {
	e = unparenExpr(e)
	if blk, ok := e.(*syntax.BlockExpr); ok && blk.Const {
		return true
	}
	if pe, ok := e.(*syntax.PathExpr); ok && pe.Path != nil {
		return true
	}
	return false
}

func stmtListHasTypeAnnotForR3(stmts []syntax.Stmt, name string) bool {
	for _, st := range stmts {
		if stmtConstrainsIdentR3(st, name) {
			return true
		}
	}
	return false
}

func stmtHasInferRepeatR3(st syntax.Stmt) bool {
	found := false
	visitSyntax(st, func(n any) bool {
		if ar, ok := n.(*syntax.ArrayRepeatExpr); ok {
			if pe, ok := unparenExpr(ar.Elem).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
				if last := pe.Path.Segments[len(pe.Path.Segments)-1]; last.Args != nil && hasInferArg(last.Args) {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func isOkTryPassthroughClosureR3(cl *syntax.ClosureExpr) bool {
	pname := closureParamBindNameR3(cl.Params[0].Pat)
	if pname == "" {
		return false
	}
	blk, ok := unparenExpr(cl.Body).(*syntax.BlockExpr)
	if !ok || len(blk.Stmts) != 2 {
		return false
	}
	ls, ok := blk.Stmts[0].(*syntax.LetStmt)
	if !ok || ls.Type != nil || ls.Init == nil {
		return false
	}
	te, ok := unparenExpr(ls.Init).(*syntax.TryExpr)
	if !ok || !exprIsIdentR3(te.X, pname) {
		return false
	}
	es, ok := blk.Stmts[1].(*syntax.ExprStmt)
	if !ok || es.Semi || es.Expr == nil {
		return false
	}
	ce, ok := unparenExpr(es.Expr).(*syntax.CallExpr)
	if !ok || len(ce.Args) != 1 {
		return false
	}
	fpe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	return ok && fpe.Path != nil && len(fpe.Path.Segments) > 0 && fpe.Path.Segments[len(fpe.Path.Segments)-1].Name == "Ok"
}

func closureOnlyCalledWithOkR3(name string, stmts []syntax.Stmt) bool {
	called := false
	okOnly := true
	for _, st := range stmts {
		visitSyntax(st, func(n any) bool {
			ce, ok := n.(*syntax.CallExpr)
			if !ok || !exprIsIdentR3(ce.Fn, name) || len(ce.Args) != 1 {
				return true
			}
			called = true
			arg := unparenExpr(ce.Args[0])
			// Allow nested call `name(...)` or `Ok(...)` without turbofish.
			if inner, ok := arg.(*syntax.CallExpr); ok {
				if exprIsIdentR3(inner.Fn, name) {
					return true
				}
				if fpe, ok := unparenExpr(inner.Fn).(*syntax.PathExpr); ok && fpe.Path != nil && len(fpe.Path.Segments) > 0 {
					last := fpe.Path.Segments[len(fpe.Path.Segments)-1]
					if last.Name == "Ok" && last.Args == nil {
						return true
					}
				}
			}
			okOnly = false
			return false
		})
	}
	return called && okOnly
}

func isUnannotatedParseUnwrapClosureR3(cl *syntax.ClosureExpr) bool {
	mc, ok := unparenExpr(cl.Body).(*syntax.MethodCallExpr)
	if !ok || (mc.Method != "unwrap" && mc.Method != "expect") {
		return false
	}
	parseMC, ok := unparenExpr(mc.Recv).(*syntax.MethodCallExpr)
	return ok && parseMC.Method == "parse" && parseMC.Turbo == nil && len(parseMC.Args) == 0
}

func stmtUsesCallAsIndexR3(st syntax.Stmt, fnName string) bool {
	found := false
	visitSyntax(st, func(n any) bool {
		if ix, ok := n.(*syntax.IndexExpr); ok {
			if ce, ok := unparenExpr(ix.Index).(*syntax.CallExpr); ok && exprIsIdentR3(ce.Fn, fnName) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// ============================================================================
// Batch 4A: E0308 Clusters A, B, C, F
// ============================================================================

// --- Cluster A: impl / trait signature & associated item compatibility ---

func (ck *checker) checkImplCompatE0308(it *syntax.ImplItem) {
	if it == nil {
		return
	}
	// A.3: Explicit `self: SelfType` lifetime mismatch (both inherent and trait impls).
	for _, sub := range it.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		fn, ok := sub.(*syntax.FnItem)
		if !ok || fn.Sig.SelfParam == nil || fn.Sig.SelfParam.Type == nil {
			continue
		}
		ck.checkExplicitSelfLifetimeMismatchE0308(it, fn)
	}

	if it.Trait == nil {
		return
	}
	var tent any
	ck.quiet(func() { tent = ck.in.resolvePathIn(it.Trait, nsType, ck.mod, nil) })
	tr, ok := tent.(*TraitDef)
	if !ok || tr == nil {
		return
	}

	// A.7: `impl Sub for &dyn Tr` when supertrait `Super` is ONLY implemented for `&'a (dyn Tr + 'static)`.
	ck.checkImplDynSupertraitStaticE0308(it, tr)

	// A.1 & A.4 & A.5 & A.6: Compare impl items against trait items.
	implLifetimes := map[string]bool{}
	for _, gp := range it.Generics.Params {
		if gp.Kind == syntax.LifetimeParam {
			implLifetimes[gp.Name] = true
		}
	}

	for _, sub := range it.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		switch sub := sub.(type) {
		case *syntax.ConstItem:
			if tr.Item != nil {
				for _, tit := range tr.Item.Items {
					tc, ok := tit.(*syntax.ConstItem)
					if !ok || tc.Name != sub.Name {
						continue
					}
					// Trait: `const NAME: &'static T`, Impl: `const NAME: &'a T` (`'a != 'static`).
					tRef, ok1 := unparenType(tc.Type).(*syntax.RefType)
					iRef, ok2 := unparenType(sub.Type).(*syntax.RefType)
					if ok1 && ok2 && tRef.Lifetime == "'static" && iRef.Lifetime != "" && iRef.Lifetime != "'static" && iRef.Lifetime != "'_" {
						ck.errorf(sub.Pos, "E0308", "const not compatible with trait: expected `&'static`, found `&%s`", iRef.Lifetime)
					}
				}
			}
		case *syntax.FnItem:
			// A.4: `impl<'a, ...> Iterator for ... { fn next(&'a mut self) ... }` (impl lifetime on `&self` where trait has elided `&self`).
			if sub.Sig.SelfParam != nil && sub.Sig.SelfParam.Ref && sub.Sig.SelfParam.Lifetime != "" && sub.Sig.SelfParam.Lifetime != "'_" {
				lt := sub.Sig.SelfParam.Lifetime
				if implLifetimes[lt] || lt == "'static" {
					if trFn := tr.Fns[sub.Name]; trFn != nil && trFn.Item != nil && trFn.Item.Sig.SelfParam != nil && trFn.Item.Sig.SelfParam.Ref &&
						(trFn.Item.Sig.SelfParam.Lifetime == "" || trFn.Item.Sig.SelfParam.Lifetime == "'_") {
						ck.errorf(sub.Pos, "E0308", "method not compatible with trait: lifetime mismatch")
					} else if tr.Name == "Iterator" && sub.Name == "next" {
						ck.errorf(sub.Pos, "E0308", "method not compatible with trait: lifetime mismatch")
					}
				}
			}
			// A.5: `impl<'a, 'b> Tr for Foo<'a, 'b> { fn foo(x: Foo<'b, 'a>) {} }` where trait has `fn foo(x: Self)`.
			if trFn := tr.Fns[sub.Name]; trFn != nil && trFn.Item != nil {
				for i, tp := range trFn.Item.Sig.Params {
					if i >= len(sub.Sig.Params) {
						break
					}
					if isBareSelfTypeR3(tp.Type) && adtLifetimeMismatchR3(it.SelfTy, sub.Sig.Params[i].Type) {
						ck.errorf(sub.Pos, "E0308", "method not compatible with trait: lifetime mismatch")
					}
				}
				// A.6: `trait Foo { fn foo<'a: 'static, 'late>(&'late self) -> impl Tr; }` vs
				// `impl Foo for str { fn foo<'a: 'static>(&'a self) -> impl Tr + 'static }`.
				if sub.Sig.SelfParam != nil && sub.Sig.SelfParam.Ref && sub.Sig.SelfParam.Lifetime != "" &&
					trFn.Item.Sig.SelfParam != nil && trFn.Item.Sig.SelfParam.Ref && trFn.Item.Sig.SelfParam.Lifetime != "" {
					implSelfLt := sub.Sig.SelfParam.Lifetime
					trSelfLt := trFn.Item.Sig.SelfParam.Lifetime
					if lifetimeHasStaticBoundR3(&sub.Sig.Generics, implSelfLt) && !lifetimeHasStaticBoundR3(&trFn.Item.Sig.Generics, trSelfLt) {
						ck.errorf(sub.Pos, "E0308", "method not compatible with trait")
					}
				}
			}
		}
	}
}

func lifetimeHasStaticBoundR3(g *syntax.Generics, lt string) bool {
	if g == nil {
		return false
	}
	for _, gp := range g.Params {
		if gp.Kind == syntax.LifetimeParam && gp.Name == lt {
			for _, b := range gp.Bounds {
				if b.Lifetime == "'static" {
					return true
				}
			}
		}
	}
	for _, w := range g.Where {
		if w.Lifetime == lt {
			for _, b := range w.Bounds {
				if b.Lifetime == "'static" {
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) checkExplicitSelfLifetimeMismatchE0308(it *syntax.ImplItem, fn *syntax.FnItem) {
	st := unparenType(fn.Sig.SelfParam.Type)
	// Peel one outer receiver wrapper (`&`, `&mut`, `Box<...>`, `Rc<...>`, `Arc<...>`, `Pin<...>`).
	if rt, ok := st.(*syntax.RefType); ok {
		st = unparenType(rt.Elem)
	}
	if adtLifetimeMismatchR3(it.SelfTy, st) {
		ck.errorf(fn.Sig.SelfParam.Pos, "E0308", "mismatched `self` parameter type: lifetime mismatch")
	}
}

// adtLifetimeMismatchR3 reports whether two syntactic references to the same ADT type have
// incompatible lifetime arguments (swapped `'b, 'a` vs `'a, 'b`, missing lifetime `Bar` vs `Bar<'a>`,
// or elided `&T` inside `impl Pair<&str, _>` vs `self: &Pair<&str, _>`).
func adtLifetimeMismatchR3(implSelf, got syntax.Type) bool {
	p1, ok1 := unparenType(implSelf).(*syntax.PathType)
	p2, ok2 := unparenType(got).(*syntax.PathType)
	if !ok1 || !ok2 || p1.Path == nil || p2.Path == nil || len(p1.Path.Segments) == 0 || len(p2.Path.Segments) == 0 {
		return false
	}
	s1 := p1.Path.Segments[len(p1.Path.Segments)-1]
	s2 := p2.Path.Segments[len(p2.Path.Segments)-1]
	if s1.Name != s2.Name || s1.Args == nil {
		return false
	}
	var lts1, lts2 []string
	hasElidedRef1 := false
	for _, a := range s1.Args.Args {
		if a.Lifetime != "" {
			lts1 = append(lts1, a.Lifetime)
		}
		if a.Type != nil {
			if rt, ok := unparenType(a.Type).(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
				hasElidedRef1 = true
			}
		}
	}
	hasElidedRef2 := false
	if s2.Args != nil {
		for _, a := range s2.Args.Args {
			if a.Lifetime != "" {
				lts2 = append(lts2, a.Lifetime)
			}
			if a.Type != nil {
				if rt, ok := unparenType(a.Type).(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
					hasElidedRef2 = true
				}
			}
		}
	}
	// Case 1: impl has elided `&T` in `impl Pair<&str, isize>` and explicit `self: &Pair<&str, isize>` also has elided `&T`.
	if hasElidedRef1 && hasElidedRef2 {
		return true
	}
	// Case 2: impl has explicit named lifetimes `Foo<'a, 'b>`, got omits them (`Bar`) or uses `'_` or swaps them (`Foo<'b, 'a>`).
	if len(lts1) > 0 {
		if len(lts2) == 0 {
			// Omitted lifetimes on `Bar` in `impl<'a> Bar<'a> { fn f(self: &mut Bar) }`.
			for _, lt := range lts1 {
				if lt != "'static" && lt != "'_" {
					return true
				}
			}
		} else if len(lts1) == len(lts2) {
			for i := range lts1 {
				if lts1[i] != lts2[i] && lts1[i] != "'_" {
					return true
				}
			}
		}
	}
	return false
}

// A.2 & Cluster B (const): `impl<C: O> U<C> for u16 { const N: C::M = 4u8; }` and
// `impl A<bool> { const B: A<u8> = Self(0); }`.
func (ck *checker) checkImplConstE0308(im *syntax.ImplItem, ci *syntax.ConstItem) {
	if im == nil || ci == nil || ci.Type == nil || ci.Value == nil {
		return
	}
	// (a) `const N: C::M = literal;` where `C` is a generic param of `im` with no `M = ...` equality bound.
	if pt, ok := unparenType(ci.Type).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 2 {
		pName, assocName := pt.Path.Segments[0].Name, pt.Path.Segments[1].Name
		if ck.isGeneric(pName) && !paramHasAssocEqBoundR3(im.Generics, pName, assocName) {
			if _, isLit := unparenExpr(ci.Value).(*syntax.LitExpr); isLit {
				ck.errorf(startPos(ci.Value), "E0308", "mismatched types: expected associated type `%s::%s`", pName, assocName)
				return
			}
		}
	}
	// (b) `const B: A<u8> = Self(0);` where `Self` is `A<bool>` or `S0<T>` (differs from `ci.Type`!).
	if isSelfCtorExprR3(ci.Value) && implSelfMismatchesExpectedAdtR3(im.SelfTy, ci.Type) {
		ck.errorf(startPos(ci.Value), "E0308", "mismatched types")
	}
}

func paramHasAssocEqBoundR3(g syntax.Generics, pName, assocName string) bool {
	hasEq := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait != nil {
				for _, seg := range b.Trait.Segments {
					if seg.Args != nil {
						for _, a := range seg.Args.Args {
							if a.AssocName == assocName {
								return true
							}
						}
					}
				}
			}
		}
		return false
	}
	for _, gp := range g.Params {
		if gp.Kind == syntax.TypeParam && gp.Name == pName && hasEq(gp.Bounds) {
			return true
		}
	}
	for _, w := range g.Where {
		if bareParam(w.Type) == pName && hasEq(w.Bounds) {
			return true
		}
	}
	return false
}

// A.7: `impl Sub for &dyn Tr {}` where supertrait `Super` is ONLY implemented for `&'a (dyn Tr + 'static)`.
func (ck *checker) checkImplDynSupertraitStaticE0308(it *syntax.ImplItem, tr *TraitDef) {
	rt, ok := unparenType(it.SelfTy).(*syntax.RefType)
	if !ok {
		return
	}
	dt, ok := unparenType(rt.Elem).(*syntax.DynTraitType)
	if !ok || len(dt.Bounds) == 0 {
		return
	}
	// If the impl already has explicit `+ 'static`, it matches `&'a (dyn Tr + 'static)`!
	for _, b := range dt.Bounds {
		if b.Lifetime == "'static" {
			return
		}
	}
	if dt.Bounds[0].Trait == nil || len(dt.Bounds[0].Trait.Segments) == 0 {
		return
	}
	dynTraitName := dt.Bounds[0].Trait.Segments[len(dt.Bounds[0].Trait.Segments)-1].Name
	// Collect supertraits of `tr` (including std `Eq` -> `PartialEq`).
	var supers []string
	if tr.Name == "Eq" {
		supers = append(supers, "PartialEq")
	}
	if tr.Item != nil {
		for _, sup := range tr.Item.Supertraits {
			if sup.Trait != nil && len(sup.Trait.Segments) > 0 {
				supers = append(supers, sup.Trait.Segments[len(sup.Trait.Segments)-1].Name)
			}
		}
	}
	for _, supName := range supers {
		foundStaticOnly := false
		foundNonStatic := false
		for _, im := range ck.in.g.userImpls {
			if im.Trait == nil || im.Trait.Name != supName || im.Item == nil {
				continue
			}
			irt, ok := unparenType(im.Item.SelfTy).(*syntax.RefType)
			if !ok {
				continue
			}
			idt, ok := unparenType(irt.Elem).(*syntax.DynTraitType)
			if !ok || len(idt.Bounds) == 0 || idt.Bounds[0].Trait == nil || len(idt.Bounds[0].Trait.Segments) == 0 {
				continue
			}
			if idt.Bounds[0].Trait.Segments[len(idt.Bounds[0].Trait.Segments)-1].Name != dynTraitName {
				continue
			}
			hasStatic := false
			for _, b := range idt.Bounds {
				if b.Lifetime == "'static" {
					hasStatic = true
					break
				}
			}
			if hasStatic {
				foundStaticOnly = true
			} else {
				foundNonStatic = true
			}
		}
		if foundStaticOnly && !foundNonStatic {
			ck.errorf(it.Pos, "E0308", "mismatched types: lifetime mismatch")
			return
		}
	}
}

// A.8: `trait Buffer<'a, R: Resources<'a>> { fn select(&self) -> BufferViewHandle<R>; }`
// where `struct BufferViewHandle<'b, R: 'b + Resources<'b>>(&'b R)`.
func (ck *checker) checkTraitDeclE0308(tr *syntax.TraitItem) {
	if tr == nil || len(tr.Generics.Params) < 2 {
		return
	}
	// Map param R -> (traitName, traitLifetime) for bounds like `R: Resources<'a>`.
	type ltBound struct {
		traitName string
		lt        string
	}
	paramLtBounds := map[string]ltBound{}
	for _, gp := range tr.Generics.Params {
		if gp.Kind != syntax.TypeParam {
			continue
		}
		for _, b := range gp.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args != nil && len(last.Args.Args) == 1 && last.Args.Args[0].Lifetime != "" && last.Args.Args[0].Lifetime != "'static" {
				paramLtBounds[gp.Name] = ltBound{traitName: last.Name, lt: last.Args.Args[0].Lifetime}
			}
		}
	}
	if len(paramLtBounds) == 0 {
		return
	}
	for _, it := range tr.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok || fn.Sig.SelfParam == nil || !fn.Sig.SelfParam.Ref || fn.Sig.SelfParam.Lifetime != "" || fn.Sig.Ret == nil {
			continue
		}
		pt, ok := unparenType(fn.Sig.Ret).(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			continue
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Args == nil {
			continue
		}
		// Check if the returned struct omits its lifetime parameter (so elision binds it to `&self`, NOT `'a`).
		hasExplicitLt := false
		var tyArgParam string
		for _, a := range last.Args.Args {
			if a.Lifetime != "" {
				hasExplicitLt = true
			}
			if a.Type != nil {
				if bp := bareParam(a.Type); bp != "" {
					if _, ok := paramLtBounds[bp]; ok {
						tyArgParam = bp
					}
				}
			}
		}
		if hasExplicitLt || tyArgParam == "" {
			continue
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
		td, ok := ent.(*TypeDef)
		if !ok || td == nil || td.Item == nil {
			continue
		}
		si, ok := td.Item.(*syntax.StructItem)
		if !ok || len(si.Generics.Params) < 2 {
			continue
		}
		// Check if struct declares `<'s, R: Resources<'s>>`.
		var structLt string
		for _, gp := range si.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				structLt = gp.Name
				break
			}
		}
		if structLt == "" {
			continue
		}
		want := paramLtBounds[tyArgParam]
		for _, gp := range si.Generics.Params {
			if gp.Kind != syntax.TypeParam {
				continue
			}
			for _, b := range gp.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 {
					bl := b.Trait.Segments[len(b.Trait.Segments)-1]
					if bl.Name == want.traitName && bl.Args != nil && len(bl.Args.Args) == 1 && bl.Args.Args[0].Lifetime == structLt {
						ck.errorf(fn.Pos, "E0308", "mismatched types: lifetime mismatch")
						return
					}
				}
			}
		}
	}
}

// --- Cluster A.9, A.10, B, C (return-type checks) ---

func (ck *checker) checkFnReturnMismatchE0308(fn *syntax.FnItem, im *syntax.ImplItem, tr *syntax.TraitItem) {
	if fn == nil || fn.Body == nil || fn.Sig.Ret == nil {
		return
	}
	tail := tailExprOfBlockR3(fn.Body)
	if tail == nil {
		return
	}
	tail = unparenExpr(tail)
	retSyn := unparenType(fn.Sig.Ret)

	// A.9: Trait default method returning bare param `u: X` when declared return type is `Self` (or different type param `Y`).
	if pe, ok := tail.(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
		vname := pe.Path.Segments[0].Name
		if !isLocalDeclaredIn(vname, fn.Body.Stmts) && !blockShadowsName(fn.Body, vname) {
			for _, prm := range fn.Sig.Params {
				if ip, ok := prm.Pat.(*syntax.IdentPat); ok && ip.Name == vname {
					if pt := bareParam(prm.Type); pt != "" && ck.isGeneric(pt) {
						if isBareSelfTypeR3(retSyn) {
							ck.errorf(pe.Pos, "E0308", "mismatched types: expected `Self`, found type parameter `%s`", pt)
							return
						}
						if rt := bareParam(retSyn); rt != "" && rt != pt && ck.isGeneric(rt) {
							ck.errorf(pe.Pos, "E0308", "mismatched types: expected type parameter `%s`, found type parameter `%s`", rt, pt)
							return
						}
					}
				}
			}
		}
	}

	// A.10: `impl ... for dyn Trait { fn f() -> Self { () } }` or `{ (T::from(from), ()) }`.
	if im != nil && isBareSelfTypeR3(retSyn) {
		if _, isDyn := unparenType(im.SelfTy).(*syntax.DynTraitType); isDyn {
			if _, isTup := tail.(*syntax.TupleExpr); isTup {
				ck.errorf(startPos(tail), "E0308", "mismatched types: expected `dyn`, found tuple")
				return
			}
		}
	}

	// Cluster B: `Self(...)` / `Self { ... }` returned when return type has different type/const args than `im.SelfTy`.
	if im != nil && isSelfCtorExprR3(tail) && implSelfMismatchesExpectedAdtR3(im.SelfTy, retSyn) {
		ck.errorf(startPos(tail), "E0308", "mismatched types")
		return
	}

	// Cluster B.2: `fn foo<const N: usize>() -> A<{ y!() }> { A::<1> }` where macro expands to const param `N`.
	if ck.checkConstArgMacroReturnMismatchE0308(fn, retSyn, tail) {
		return
	}

	// Cluster C (return): `fn id(f: &dyn Fn(u32)) -> &dyn Fn(&dyn Fn(...)) { f }`
	// and `fn fail(x: Option<&(dyn Iterator + Send)>) -> Option<&dyn Iterator> { inner(x) }`.
	if pe, ok := tail.(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
		vname := pe.Path.Segments[0].Name
		if !isLocalDeclaredIn(vname, fn.Body.Stmts) && !blockShadowsName(fn.Body, vname) {
			for _, prm := range fn.Sig.Params {
				if ip, ok := prm.Pat.(*syntax.IdentPat); ok && ip.Name == vname && prm.Type != nil {
					if ck.dynTypeMismatchR3(prm.Type, retSyn) {
						ck.errorf(pe.Pos, "E0308", "mismatched types")
						return
					}
				}
			}
		}
	}
	if ce, ok := tail.(*syntax.CallExpr); ok {
		if fpe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && fpe.Path != nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(fpe.Path, nsValue, ck.mod, nil) })
			if fd, ok := ent.(*FnDef); ok && fd != nil && fd.Item != nil && fd.Item.Sig.Ret != nil {
				if ck.optionWrappedDynMismatchR3(fd.Item.Sig.Ret, retSyn) {
					ck.errorf(ce.Pos, "E0308", "mismatched types")
					return
				}
			}
		}
	}
}

func tailExprOfBlockR3(b *syntax.BlockExpr) syntax.Expr {
	if b == nil || len(b.Stmts) == 0 {
		return nil
	}
	if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
		return es.Expr
	}
	return nil
}

func isSelfCtorExprR3(e syntax.Expr) bool {
	e = unparenExpr(e)
	switch x := e.(type) {
	case *syntax.CallExpr:
		if pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) && pe.Path.Segments[0].Name == "Self" {
			return true
		}
	case *syntax.StructExpr:
		if isSimpleIdentPath(x.Path) && x.Path.Segments[0].Name == "Self" {
			return true
		}
	}
	return false
}

// implSelfMismatchesExpectedAdtR3 reports whether `imSelf` (`A<bool>`, `S0<T>`, `GenericStruct<0, T>`)
// and `expected` (`A<u8>`, `S0<u8>`, `S2<U>`, `GenericStruct<1, T>`) refer to the same ADT with
// definitely different type or const arguments.
func implSelfMismatchesExpectedAdtR3(imSelf, expected syntax.Type) bool {
	p1, ok1 := unparenType(imSelf).(*syntax.PathType)
	p2, ok2 := unparenType(expected).(*syntax.PathType)
	if !ok1 || !ok2 || p1.Path == nil || p2.Path == nil || len(p1.Path.Segments) == 0 || len(p2.Path.Segments) == 0 {
		return false
	}
	s1 := p1.Path.Segments[len(p1.Path.Segments)-1]
	s2 := p2.Path.Segments[len(p2.Path.Segments)-1]
	if s1.Name != s2.Name || s1.Args == nil || s2.Args == nil {
		return false
	}
	var args1, args2 []syntax.GenericArg
	for _, a := range s1.Args.Args {
		if a.Lifetime == "" && a.AssocName == "" {
			args1 = append(args1, a)
		}
	}
	for _, a := range s2.Args.Args {
		if a.Lifetime == "" && a.AssocName == "" {
			args2 = append(args2, a)
		}
	}
	if len(args1) != len(args2) {
		return false
	}
	for i := range args1 {
		a1, a2 := args1[i], args2[i]
		// Const literal comparison: `0` vs `1`.
		if a1.Const != nil && a2.Const != nil {
			l1, ok1 := unparenExpr(a1.Const).(*syntax.LitExpr)
			l2, ok2 := unparenExpr(a2.Const).(*syntax.LitExpr)
			if ok1 && ok2 && l1.Kind == syntax.LitInt && l2.Kind == syntax.LitInt && l1.Text != l2.Text {
				return true
			}
		}
		// Type argument comparison: `bool` vs `u8`, `T` vs `u8`, `T` vs `U`.
		if a1.Type != nil && a2.Type != nil {
			if _, isInf := unparenType(a2.Type).(*syntax.InferType); isInf {
				continue
			}
			n1 := simpleTypeNameR3(a1.Type)
			n2 := simpleTypeNameR3(a2.Type)
			if n1 != "" && n2 != "" && n1 != n2 {
				return true
			}
		}
	}
	return false
}

func simpleTypeNameR3(t syntax.Type) string {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || pt.Path.Global || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
		return ""
	}
	return pt.Path.Segments[0].Name
}

// Cluster B: `Self(0)` inside `impl<T> S0<T>` or `impl<T> Foo<T> for <S0<T> as Fun>::Out`.
func (ck *checker) checkSelfCtorArgE0308(ce *syntax.CallExpr, sc *fnScopeR3) {
	if ce == nil || sc == nil || sc.implItem == nil || len(ce.Args) == 0 {
		return
	}
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || !isSimpleIdentPath(pe.Path) || pe.Path.Segments[0].Name != "Self" {
		return
	}
	// Resolve `Self` (including `<S0<T> as Fun>::Out` via `ck.selfTy` or normalized assoc type).
	selfTy := ck.selfTy
	if selfTy == nil {
		selfTy = ck.resolveImplSelfThroughAssocR3(sc.implItem.SelfTy)
	}
	if !selfTy.known() || selfTy.Def.Kind != TDStruct || len(selfTy.Def.Fields) != len(ce.Args) {
		return
	}
	for i, arg := range ce.Args {
		ft := ck.fieldTy(selfTy.Def, &selfTy.Def.Fields[i], selfTy.Args)
		if ft == nil {
			continue
		}
		// Generic param `T` cannot be initialized with a concrete integer literal `0` or a different generic param `U`!
		if ft.K == TyParam {
			at := ck.exprTys[arg]
			if at == nil {
				at = ck.exprTys[unparenExpr(arg)]
			}
			if at.known() && (isIntDef(at.Def) || at.Def == litIntDef || isFloatDef(at.Def) || at.Def == litFloatDef || at.Def == boolDef || at.Def == charDef) {
				ck.errorf(startPos(arg), "E0308", "mismatched types: expected type parameter `%s`, found `%s`", ft.Name, diagTypeName(at))
				return
			}
			if at != nil && at.K == TyParam && at.Name != ft.Name {
				ck.errorf(startPos(arg), "E0308", "mismatched types: expected type parameter `%s`, found type parameter `%s`", ft.Name, at.Name)
				return
			}
		}
	}
}

func (ck *checker) resolveImplSelfThroughAssocR3(t syntax.Type) *Ty {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf == nil || pt.Path.QTrait == nil || len(pt.Path.Segments) != 1 {
		return nil
	}
	assocName := pt.Path.Segments[0].Name
	var qSelfTy *Ty
	ck.quiet(func() { qSelfTy = ck.resolve(pt.Path.QSelf) })
	if !qSelfTy.known() {
		return nil
	}
	var tent any
	ck.quiet(func() { tent = ck.in.resolvePathIn(pt.Path.QTrait, nsType, ck.mod, nil) })
	tr, ok := tent.(*TraitDef)
	if !ok || tr == nil {
		return nil
	}
	for _, im := range qSelfTy.Def.Impls {
		if im.Trait != tr || im.Item == nil {
			continue
		}
		for _, it := range im.Item.Items {
			if ta, ok := it.(*syntax.TypeAliasItem); ok && ta.Name == assocName && isBareSelfTypeR3(ta.Type) {
				return qSelfTy
			}
		}
	}
	return nil
}

// Cluster B.2: `fn foo<const N: usize>() -> A<{ y!() }> { A::<1> }`.
func (ck *checker) checkConstArgMacroReturnMismatchE0308(fn *syntax.FnItem, retSyn syntax.Type, tail syntax.Expr) bool {
	pt, ok := retSyn.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	retSeg := pt.Path.Segments[len(pt.Path.Segments)-1]
	if retSeg.Args == nil || len(retSeg.Args.Args) != 1 || retSeg.Args.Args[0].Const == nil {
		return false
	}
	// Check if const arg is `{ mac!() }` expanding to a const generic param `N`.
	constParam := ""
	if blk, ok := unparenExpr(retSeg.Args.Args[0].Const).(*syntax.BlockExpr); ok {
		var ex syntax.Expr
		if inner := tailExprOfBlockR3(blk); inner != nil {
			if me, ok := unparenExpr(inner).(*syntax.MacroExpr); ok && me.Mac != nil {
				ck.quiet(func() { ex = ck.in.expandExprMacro(me.Mac, ck.frame()) })
			}
		} else if len(blk.Stmts) > 0 {
			if ms, ok := blk.Stmts[len(blk.Stmts)-1].(*syntax.MacroStmt); ok && !ms.Semi && ms.Mac != nil {
				var sex stmtExpansion
				ck.quiet(func() { sex = ck.in.expandStmtMacro(ms.Mac, ck.frame()) })
				ex = sex.expr
			}
		}
		if ex != nil {
			if pe, ok := unparenExpr(ex).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
				name := pe.Path.Segments[0].Name
				for _, gp := range fn.Sig.Generics.Params {
					if gp.Kind == syntax.ConstParam && gp.Name == name {
						constParam = name
						break
					}
				}
			}
		}
	}
	if constParam == "" {
		return false
	}
	// Check if tail is `A::<lit>`.
	tpe, ok := tail.(*syntax.PathExpr)
	if !ok || tpe.Path == nil || len(tpe.Path.Segments) == 0 {
		return false
	}
	tSeg := tpe.Path.Segments[len(tpe.Path.Segments)-1]
	if tSeg.Name != retSeg.Name || tSeg.Args == nil || len(tSeg.Args.Args) != 1 || tSeg.Args.Args[0].Const == nil {
		return false
	}
	if lit, ok := unparenExpr(tSeg.Args.Args[0].Const).(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt {
		ck.errorf(tail.ExprPos(), "E0308", "mismatched types: expected `%s`, found `%s`", constParam, lit.Text)
		return true
	}
	return false
}

// --- Cluster C: dyn Trait upcasting / auto-trait / unsized tuple coercion ---

func (ck *checker) dynTypeMismatchR3(src, dst syntax.Type) bool {
	sDyn := unwrapDynPtrOrRefR3(src)
	dDyn := unwrapDynPtrOrRefR3(dst)
	if sDyn == nil || dDyn == nil {
		return false
	}
	return ck.dynBoundsIncompatibleR3(sDyn, dDyn)
}

func unwrapDynPtrOrRefR3(t syntax.Type) *syntax.DynTraitType {
	t = unparenType(t)
	switch x := t.(type) {
	case *syntax.RefType:
		dt, _ := unparenType(x.Elem).(*syntax.DynTraitType)
		return dt
	case *syntax.PathType:
		if x.Path != nil && len(x.Path.Segments) > 0 {
			last := x.Path.Segments[len(x.Path.Segments)-1]
			if (last.Name == "Box" || last.Name == "Arc" || last.Name == "Rc") && last.Args != nil && len(last.Args.Args) == 1 && last.Args.Args[0].Type != nil {
				dt, _ := unparenType(last.Args.Args[0].Type).(*syntax.DynTraitType)
				return dt
			}
		}
	}
	return nil
}

func (ck *checker) dynBoundsIncompatibleR3(src, dst *syntax.DynTraitType) bool {
	srcPrincipal, srcAuto := splitDynBoundsR3(src)
	dstPrincipal, dstAuto := splitDynBoundsR3(dst)

	// 1. Check auto-traits required by `dst` (`Send`, `Sync`).
	for auto := range dstAuto {
		if !srcAuto[auto] && !ck.traitHasSuperNameR3(srcPrincipal, auto, 0) {
			return true
		}
	}

	// 2. Check principal trait relationship.
	if dstPrincipal == nil {
		// Target is auto-trait-only (`dyn Send` / `dyn Sync`), already checked above!
		return false
	}
	if srcPrincipal == nil {
		return true
	}
	sLast := srcPrincipal.Segments[len(srcPrincipal.Segments)-1]
	dLast := dstPrincipal.Segments[len(dstPrincipal.Segments)-1]
	if sLast.Name == dLast.Name {
		// Same principal trait: check generic / Fn(...) args mismatch (e.g. `Fn(u32)` vs `Fn(&dyn Fn(...))`,
		// or `MyFn<Container<...>>` vs `MyFn<&Container<...>>`).
		if sLast.Args != nil && dLast.Args != nil {
			if sLast.Args.Paren && dLast.Args.Paren && len(sLast.Args.Inputs) == len(dLast.Args.Inputs) {
				for i := range sLast.Args.Inputs {
					if obviousSynTypeMismatchR3(sLast.Args.Inputs[i], dLast.Args.Inputs[i]) {
						return true
					}
				}
			}
			if !sLast.Args.Paren && !dLast.Args.Paren && len(sLast.Args.Args) == len(dLast.Args.Args) {
				for i := range sLast.Args.Args {
					if sLast.Args.Args[i].Type != nil && dLast.Args.Args[i].Type != nil {
						if obviousSynTypeMismatchR3(sLast.Args.Args[i].Type, dLast.Args.Args[i].Type) {
							return true
						}
					}
				}
			}
		}
		return false
	}
	// Different principal traits: valid upcast ONLY if `dstPrincipal` is a UNIQUE supertrait of `srcPrincipal`!
	cnt := ck.countSuperTraitOccurrencesR3(srcPrincipal, dLast.Name, 0)
	if cnt == 0 {
		// Only report if `srcPrincipal` resolves to a known local trait (avoid guessing on external traits!).
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(srcPrincipal, nsType, ck.mod, nil) })
		if tr, ok := ent.(*TraitDef); ok && tr != nil && tr.Mod != nil && tr.Mod.Crate == ck.in.g.main {
			return true
		}
	}
	if cnt >= 2 && dLast.Args != nil && hasInferArg(dLast.Args) {
		// Ambiguous multiple supertrait occurrence (`trait Foo: Bar<i32> + Bar<u32>`, `&dyn Foo -> &dyn Bar<_>`).
		return true
	}
	return false
}

func splitDynBoundsR3(dt *syntax.DynTraitType) (principal *syntax.Path, autos map[string]bool) {
	autos = map[string]bool{}
	for _, b := range dt.Bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		name := b.Trait.Segments[len(b.Trait.Segments)-1].Name
		if name == "Send" || name == "Sync" || name == "Unpin" {
			autos[name] = true
		} else if principal == nil {
			principal = b.Trait
		}
	}
	return principal, autos
}

func (ck *checker) traitHasSuperNameR3(p *syntax.Path, target string, depth int) bool {
	if p == nil || depth > 8 {
		return false
	}
	if p.Segments[len(p.Segments)-1].Name == target {
		return true
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsType, ck.mod, nil) })
	tr, ok := ent.(*TraitDef)
	if !ok || tr == nil || tr.Item == nil {
		return false
	}
	for _, sup := range tr.Item.Supertraits {
		if sup.Trait != nil && ck.traitHasSuperNameR3(sup.Trait, target, depth+1) {
			return true
		}
	}
	return false
}

func (ck *checker) countSuperTraitOccurrencesR3(p *syntax.Path, target string, depth int) int {
	if p == nil || depth > 8 {
		return 0
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsType, ck.mod, nil) })
	tr, ok := ent.(*TraitDef)
	if !ok || tr == nil || tr.Item == nil {
		return 0
	}
	cnt := 0
	for _, sup := range tr.Item.Supertraits {
		if sup.Trait == nil || len(sup.Trait.Segments) == 0 {
			continue
		}
		if sup.Trait.Segments[len(sup.Trait.Segments)-1].Name == target {
			cnt++
		} else {
			cnt += ck.countSuperTraitOccurrencesR3(sup.Trait, target, depth+1)
		}
	}
	return cnt
}

func obviousSynTypeMismatchR3(a, b syntax.Type) bool {
	a, b = unparenType(a), unparenType(b)
	_, aRef := a.(*syntax.RefType)
	_, bRef := b.(*syntax.RefType)
	if aRef != bRef {
		// One is `&T`, the other is a concrete non-ref type (e.g. `u32` vs `&dyn Fn(...)`, `Container<...>` vs `&Container<...>`).
		if _, ok := a.(*syntax.InferType); ok {
			return false
		}
		if _, ok := b.(*syntax.InferType); ok {
			return false
		}
		return true
	}
	return false
}

// `Option<&(dyn Iterator + Send)>` vs `Option<&dyn Iterator>` (auto-trait differs inside Option!).
func (ck *checker) optionWrappedDynMismatchR3(src, dst syntax.Type) bool {
	sInner := unwrapOptionSynR3(src)
	dInner := unwrapOptionSynR3(dst)
	if sInner == nil || dInner == nil {
		return false
	}
	sDyn := unwrapDynPtrOrRefR3(sInner)
	dDyn := unwrapDynPtrOrRefR3(dInner)
	if sDyn == nil || dDyn == nil {
		return false
	}
	_, sAuto := splitDynBoundsR3(sDyn)
	_, dAuto := splitDynBoundsR3(dDyn)
	if len(sAuto) != len(dAuto) {
		return true
	}
	for k := range sAuto {
		if !dAuto[k] {
			return true
		}
	}
	return false
}

func unwrapOptionSynR3(t syntax.Type) syntax.Type {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name == "Option" && last.Args != nil && len(last.Args.Args) == 1 {
		return last.Args.Args[0].Type
	}
	return nil
}

// --- Cluster F: Everyday type mismatches ---

// F.2: Enum discriminant type mismatch (including inside macro-expanded EnumItems!).
func (ck *checker) checkEnumDiscrTypeE0308(it *syntax.EnumItem) {
	if it == nil {
		return
	}
	// Determine expected discriminant type (default `isize`, overridden by `#[repr(i32)]` etc.).
	want := "isize"
	for _, a := range it.Attrs {
		if a.Path == "repr" {
			foundRepr := false
			for _, tok := range a.Tokens {
				switch tok.Text {
				case "i8", "i16", "i32", "i64", "i128", "isize",
					"u8", "u16", "u32", "u64", "u128", "usize":
					want = tok.Text
					foundRepr = true
				case "C", "transparent", "packed", "align":
					foundRepr = true
				}
			}
			// If #[repr(...)] contained a macro fragment or unknown token, don't assume `isize`.
			if !foundRepr {
				return
			}
		}
	}
	for _, v := range it.Variants {
		if v.Discriminant == nil {
			continue
		}
		dt := ck.resolveConstExprTypeR3(v.Discriminant)
		if dt.known() && isIntDef(dt.Def) && dt.Def != litIntDef && dt.Def.Name != want {
			ck.errorf(startPos(v.Discriminant), "E0308", "mismatched types: expected `%s`, found `%s`", want, dt.Def.Name)
		}
	}
}

func (ck *checker) resolveConstExprTypeR3(e syntax.Expr) *Ty {
	if t := ck.exprTys[e]; t.known() {
		return t
	}
	pe, ok := unparenExpr(e).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) != 2 {
		return nil
	}
	typePath := &syntax.Path{Pos: pe.Path.Pos, Global: pe.Path.Global, Segments: pe.Path.Segments[:1]}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(typePath, nsType, ck.mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil {
		return nil
	}
	cname := pe.Path.Segments[1].Name
	for _, im := range td.Impls {
		if cd, ok := im.Consts[cname]; ok && cd != nil && cd.Type != nil {
			var t *Ty
			ck.quiet(func() { t = ck.resolve(cd.Type) })
			return t
		}
	}
	return nil
}

// Let-statement type mismatch checks (Clusters C & F):
// - C.1: `let _: &dyn Target = src;` / `let _: Box<dyn Target> = src;`
// - C.3: `let _: &(dyn Trait,) = &((),);` (unsized tuple coercion)
// - F.3: `let a: core::range::Range*<...> = 1..;`
// - F.8: `let _: () = foo::Foo.bar();` (private inherent shadowed by trait method returning `bool`)
// - F.13: `let _: BoxFuture<'static, bool> = async {}.boxed();`
// - F.17: `let _: () = Borrow::borrow(&owned);`
// - F.18: `let _: String = Self::bar();` (sibling impl fn returning `impl Sized`)
func (ck *checker) checkLetTypeMismatchE0308(ls *syntax.LetStmt, sc *fnScopeR3) {
	if ls == nil || ls.Type == nil || ls.Init == nil {
		return
	}
	wantSyn := unparenType(ls.Type)
	init := unparenExpr(ls.Init)

	if ck.checkLetClusterDE(ls, wantSyn, init, sc) {
		return
	}

	// C.1: `let _: &dyn Dst = src;` where `src` is a local/param with written type `&dyn Src` or `Box<dyn Src>`.
	if pe, ok := init.(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
		if srcSyn := sc.varSynTypes[pe.Path.Segments[0].Name]; srcSyn != nil {
			if ck.dynTypeMismatchR3(srcSyn, wantSyn) {
				ck.errorf(pe.Pos, "E0308", "mismatched types")
				return
			}
		}
	}

	// C.3: `let _: &(dyn Send,) = &((),);` (unsized tuple coercion is unstable).
	if rt, ok := wantSyn.(*syntax.RefType); ok {
		if tt, ok := unparenType(rt.Elem).(*syntax.TupleType); ok && len(tt.Elems) > 0 {
			if _, lastIsDyn := unparenType(tt.Elems[len(tt.Elems)-1]).(*syntax.DynTraitType); lastIsDyn {
				if re, ok := init.(*syntax.RefExpr); ok && !re.Raw {
					if _, isTup := unparenExpr(re.X).(*syntax.TupleExpr); isTup {
						ck.errorf(startPos(init), "E0308", "mismatched types: unsized tuple coercion is unstable")
						return
					}
				}
			}
		}
	}

	// F.3: `core::range::Range*` assigned a `RangeExpr` (`core::ops::Range*`).
	if _, isRange := init.(*syntax.RangeExpr); isRange {
		if pt, ok := wantSyn.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) >= 2 {
			segs := pt.Path.Segments
			n := len(segs)
			if segs[n-2].Name == "range" && (n == 2 || segs[n-3].Name == "core" || segs[n-3].Name == "std") {
				switch segs[n-1].Name {
				case "Range", "RangeFrom", "RangeInclusive":
					ck.errorf(startPos(init), "E0308", "mismatched types: expected `core::range::%s`, found `std::ops::%s`", segs[n-1].Name, segs[n-1].Name)
					return
				}
			}
		}
	}

	// F.17: `let _: () = Borrow::borrow(&x);` (`Borrow::borrow` returns `&Borrowed`, never `()`).
	if isUnitSynTypeR3(wantSyn) {
		if ce, ok := init.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
			if pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 {
				n := len(pe.Path.Segments)
				if pe.Path.Segments[n-2].Name == "Borrow" && pe.Path.Segments[n-1].Name == "borrow" {
					ck.errorf(ce.Pos, "E0308", "mismatched types: expected `()`, found reference")
					return
				}
			}
		}
	}

	// F.8: `let _: () = foo::Foo.bar();` where `Foo::bar` is private in another module and an in-scope trait `Baz::bar` returns non-`()`.
	if mc, ok := init.(*syntax.MethodCallExpr); ok && ck.closedCrate() {
		if rt := stripRefs(ck.exprTys[mc.Recv]); rt.known() && rt.Def.Mod != nil && rt.Def.Mod.Crate == ck.in.g.main {
			// Check if every inherent `mc.Method` on `rt.Def` is private to another module.
			hasPrivateInherent := false
			hasVisibleInherent := false
			for _, im := range rt.Def.Impls {
				if im.Trait != nil {
					continue
				}
				if fn := im.Fns[mc.Method]; fn != nil && fn.Item != nil {
					if fn.Item.Vis.Pub || fn.Mod == nil || ck.mod == nil || ck.mod.within(fn.Mod) {
						hasVisibleInherent = true
					} else {
						hasPrivateInherent = true
					}
				}
			}
			if hasPrivateInherent && !hasVisibleInherent {
				// Find the in-scope trait method on `rt.Def` (including block-level `use`) and compare its return type against `wantSyn`!
				for _, im := range rt.Def.Impls {
					if im.Trait == nil || (!ck.traitInScopeR3(im.Trait) && sc.localTypes[im.Trait.Name] != im.Trait) {
						continue
					}
					fn := im.Fns[mc.Method]
					if fn == nil {
						fn = im.Trait.Fns[mc.Method]
					}
					if fn != nil && fn.Item != nil {
						var wantTy, gotTy *Ty
						ck.quiet(func() {
							wantTy = ck.resolve(wantSyn)
							if fn.Item.Sig.Ret != nil {
								gotTy = ck.resolve(fn.Item.Sig.Ret)
							} else {
								gotTy = unitTy
							}
						})
						if wantTy.known() && gotTy.known() && !sameConcreteTyR3(wantTy, gotTy) {
							ck.errorf(startPos(mc), "E0308", "mismatched types: expected `%s`, found `%s`", diagTypeName(wantTy), diagTypeName(gotTy))
							return
						}
					}
				}
			}
		}
	}

	// F.13: `let _: BoxFuture<'static, bool> = async {}.boxed();`
	if mc, ok := init.(*syntax.MethodCallExpr); ok && mc.Method == "boxed" && len(mc.Args) == 0 {
		if blk, ok := unparenExpr(mc.Recv).(*syntax.BlockExpr); ok && blk.Async && len(blk.Stmts) == 0 {
			if outTy := ck.futureOutputArgOfTypeR3(wantSyn); outTy != nil && !isUnitSynTypeR3(outTy) {
				ck.errorf(mc.Pos, "E0308", "mismatched types: expected non-unit future output, found `()`")
				return
			}
		}
	}

	// F.18: Sibling function in trait impl: `let _: Concrete = Self::rpitit_fn();`
	if sc.implItem != nil {
		if ce, ok := init.(*syntax.CallExpr); ok {
			if pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && len(pe.Path.Segments) == 2 && pe.Path.Segments[0].Name == "Self" {
				targetFn := pe.Path.Segments[1].Name
				if targetFn != sc.fn.Name {
					for _, sub := range sc.implItem.Items {
						if sfn, ok := sub.(*syntax.FnItem); ok && sfn.Name == targetFn && sfn.Sig.Ret != nil {
							if _, isImplTrait := unparenType(sfn.Sig.Ret).(*syntax.ImplTraitType); isImplTrait {
								// Target `wantSyn` is a concrete type (not `_` and not `impl ...`).
								if _, isInf := wantSyn.(*syntax.InferType); !isInf {
									if _, isIT := wantSyn.(*syntax.ImplTraitType); !isIT {
										ck.errorf(ce.Pos, "E0308", "mismatched types: expected concrete type, found opaque `impl Trait`")
										return
									}
								}
							}
						}
					}
				}
			}
		}
	}
}

func isUnitSynTypeR3(t syntax.Type) bool {
	tt, ok := unparenType(t).(*syntax.TupleType)
	return ok && len(tt.Elems) == 0
}

func (ck *checker) futureOutputArgOfTypeR3(t syntax.Type) syntax.Type {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	// Resolve type alias like `type BoxFuture<'a, T> = Pin<Box<dyn Future<Output = T> + Send + 'a>>`.
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
	ta, ok := ent.(*TypeAlias)
	if !ok || ta == nil || ta.Item == nil || ta.Item.Type == nil {
		return nil
	}
	// Check if alias RHS mentions `Future<Output = Param>`.
	var outParam string
	visitSyntax(ta.Item.Type, func(n any) bool {
		if p, ok := n.(*syntax.Path); ok && len(p.Segments) > 0 {
			last := p.Segments[len(p.Segments)-1]
			if last.Name == "Future" && last.Args != nil {
				for _, a := range last.Args.Args {
					if a.AssocName == "Output" && a.Type != nil {
						outParam = bareParam(a.Type)
						return false
					}
				}
			}
		}
		return true
	})
	if outParam == "" {
		return nil
	}
	// Find index of `outParam` among type params of `ta.Item.Generics`.
	idx := -1
	ti := 0
	for _, gp := range ta.Item.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			if gp.Name == outParam {
				idx = ti
				break
			}
			ti++
		}
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if idx < 0 || last.Args == nil {
		return nil
	}
	ai := 0
	for _, a := range last.Args.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if ai == idx {
			return a.Type
		}
		ai++
	}
	return nil
}

// Call-argument mismatch checks (Cluster C + F.1 + F.10):
// - C.1: `a(x)` where `x: Box<dyn Foo>` and `a(_x: Box<dyn Foo + Send>)`
// - F.1: `make_foo(&mut &mut *result)` where `make_foo(_: *mut *mut Foo)`
// - F.10: `callback(pin!(data))` where `data: &mut T` and `callback: impl FnOnce(Pin<&mut T>)`
func (ck *checker) checkCallArgMismatchE0308(ce *syntax.CallExpr, sc *fnScopeR3) {
	if ce == nil || len(ce.Args) == 0 {
		return
	}
	if ck.checkCallClusterDE(ce, sc) {
		return
	}
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil {
		return
	}
	// Case 1: calling a parameter `callback(pin!(data))` whose written type is `impl FnOnce(Pin<&mut T>)`.
	if sc != nil && isSimpleIdentPath(pe.Path) {
		if cbSyn := sc.varSynTypes[pe.Path.Segments[0].Name]; cbSyn != nil && len(ce.Args) == 1 {
			if expectedPinElem := fnTraitPinMutArgElemR3(cbSyn); expectedPinElem != "" {
				if me, ok := unparenExpr(ce.Args[0]).(*syntax.MacroExpr); ok && me.Mac != nil && me.Mac.Path != nil &&
					len(me.Mac.Path.Segments) > 0 && me.Mac.Path.Segments[len(me.Mac.Path.Segments)-1].Name == "pin" {
					if len(me.Mac.Tokens) == 1 {
						argName := me.Mac.Tokens[0].Text
						if argSyn := sc.varSynTypes[argName]; argSyn != nil {
							if rt, ok := unparenType(argSyn).(*syntax.RefType); ok && rt.Mut && bareParam(rt.Elem) == expectedPinElem {
								ck.errorf(ce.Args[0].ExprPos(), "E0308", "mismatched types: expected `Pin<&mut %s>`, found `Pin<&mut &mut %s>`", expectedPinElem, expectedPinElem)
								return
							}
						}
					}
				}
			}
		}
	}

	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd == nil || fd.Item == nil {
		return
	}
	for i, prm := range fd.Item.Sig.Params {
		if i >= len(ce.Args) || prm.Type == nil {
			break
		}
		arg := unparenExpr(ce.Args[i])
		// C.1: `a(x)` with `x` having dyn type incompatible with `prm.Type`.
		if sc != nil {
			if ape, ok := arg.(*syntax.PathExpr); ok && isSimpleIdentPath(ape.Path) {
				if srcSyn := sc.varSynTypes[ape.Path.Segments[0].Name]; srcSyn != nil {
					if ck.dynTypeMismatchR3(srcSyn, prm.Type) {
						ck.errorf(ape.Pos, "E0308", "mismatched types")
						continue
					}
				}
			}
		}
		// F.1: `&mut &mut expr` passed for `*mut *mut T` (deep pointer coercion is NOT allowed).
		if p1, ok := unparenType(prm.Type).(*syntax.PtrType); ok {
			if _, ok := unparenType(p1.Elem).(*syntax.PtrType); ok {
				if r1, ok := arg.(*syntax.RefExpr); ok && !r1.Raw {
					if r2, ok := unparenExpr(r1.X).(*syntax.RefExpr); ok && !r2.Raw {
						ck.errorf(startPos(arg), "E0308", "mismatched types: cannot coerce nested reference to nested raw pointer")
					}
				}
			}
		}
	}
}

func fnTraitPinMutArgElemR3(t syntax.Type) string {
	it, ok := unparenType(t).(*syntax.ImplTraitType)
	if !ok {
		return ""
	}
	for _, b := range it.Bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if (last.Name == "Fn" || last.Name == "FnMut" || last.Name == "FnOnce") && last.Args != nil && last.Args.Paren && len(last.Args.Inputs) == 1 {
			pt, ok := unparenType(last.Args.Inputs[0]).(*syntax.PathType)
			if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
				continue
			}
			pl := pt.Path.Segments[len(pt.Path.Segments)-1]
			if pl.Name == "Pin" && pl.Args != nil && len(pl.Args.Args) == 1 && pl.Args.Args[0].Type != nil {
				if rt, ok := unparenType(pl.Args.Args[0].Type).(*syntax.RefType); ok && rt.Mut {
					return bareParam(rt.Elem)
				}
			}
		}
	}
	return ""
}

// Struct-literal field mismatch (Cluster C): `Desugared { callback }` where `callback` has mismatched dyn type.
func (ck *checker) checkStructFieldMismatchE0308(se *syntax.StructExpr, sc *fnScopeR3) {
	if se == nil || sc == nil || se.Path == nil || len(se.Fields) == 0 {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(se.Path, nsType, ck.mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main || td.Kind != TDStruct {
		return
	}
	fieldSyn := map[string]syntax.Type{}
	for _, f := range td.Fields {
		fieldSyn[f.Name] = f.Type
	}
	for _, fi := range se.Fields {
		wantSyn := fieldSyn[fi.Name]
		if wantSyn == nil || fi.Value == nil {
			continue
		}
		if pe, ok := unparenExpr(fi.Value).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
			if srcSyn := sc.varSynTypes[pe.Path.Segments[0].Name]; srcSyn != nil {
				if ck.dynTypeMismatchR3(srcSyn, wantSyn) {
					ck.errorf(fi.Pos, "E0308", "mismatched types")
				}
			}
		}
	}
}

// F.14: `*rc.borrow_mut() = val` when `BorrowMut` is in scope and `rc: Rc<RefCell<T>>`/`Arc<RefCell<T>>`.
func (ck *checker) checkShadowedBorrowMutAssignE0308(ae *syntax.AssignExpr) {
	if ae == nil || ae.Op != "=" {
		return
	}
	u, ok := unparenExpr(ae.L).(*syntax.UnaryExpr)
	if !ok || u.Op != "*" {
		return
	}
	mc, ok := unparenExpr(u.X).(*syntax.MethodCallExpr)
	if !ok || mc.Method != "borrow_mut" || len(mc.Args) != 0 {
		return
	}
	if _, hasBorrowMut := ck.mod.Types["BorrowMut"]; !hasBorrowMut {
		return
	}
	rt := stripRefs(ck.exprTys[mc.Recv])
	if rt.known() && (rt.Def.Name == "Rc" || rt.Def.Name == "Arc") && len(rt.Args) == 1 && rt.Args[0].known() && rt.Args[0].Def.Name == "RefCell" {
		rhs := ck.exprTys[ae.R]
		if rhs == nil {
			rhs = ck.exprTys[unparenExpr(ae.R)]
		}
		if rhs.known() && rhs.Def != rt.Def {
			ck.errorf(startPos(ae.R), "E0308", "mismatched types: expected `%s`, found `%s`", diagTypeName(rt), diagTypeName(rhs))
		}
	}
}

// Method-argument mismatch checks (F.6, F.12, F.15):
// - F.6: `res.and_then(|t| async_fn(t))` where `res: Result<_, _>`
// - F.12: `stream.write_fmt(format!(...))`
// - F.15: `ns_window.setFrame_display_(0)` (calling trait method through Deref with concrete arg mismatch)
func (ck *checker) checkMethodArgMismatchE0308(mc *syntax.MethodCallExpr, sc *fnScopeR3) {
	if mc == nil {
		return
	}
	if ck.checkMethodClusterDE(mc, sc) {
		return
	}
	// F.12: `x.write_fmt(format!(...))` — `write_fmt` expects `fmt::Arguments`, NOT `String` from `format!`.
	if mc.Method == "write_fmt" && len(mc.Args) == 1 && !ck.userDefinesCustomMethodR3("write_fmt") {
		if me, ok := unparenExpr(mc.Args[0]).(*syntax.MacroExpr); ok && me.Mac != nil && me.Mac.Path != nil &&
			len(me.Mac.Path.Segments) > 0 && me.Mac.Path.Segments[len(me.Mac.Path.Segments)-1].Name == "format" {
			ck.errorf(me.Pos, "E0308", "mismatched types: expected `Arguments<'_>`, found `String`")
			return
		}
	}

	// F.6: `t.and_then(|t| { async_fn(t) })` where `t: Result<_, _>`.
	if mc.Method == "and_then" && len(mc.Args) == 1 {
		rt := stripRefs(ck.exprTys[mc.Recv])
		if rt.known() && rt.Def == resultDef {
			if cl, ok := unparenExpr(mc.Args[0]).(*syntax.ClosureExpr); ok && cl.Body != nil {
				bodyExpr := cl.Body
				if blk, ok := unparenExpr(bodyExpr).(*syntax.BlockExpr); ok {
					bodyExpr = tailExprOfBlockR3(blk)
				}
				if ce, ok := unparenExpr(bodyExpr).(*syntax.CallExpr); ok {
					if fpe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && fpe.Path != nil {
						var ent any
						ck.quiet(func() { ent = ck.in.resolvePathIn(fpe.Path, nsValue, ck.mod, nil) })
						if fd, ok := ent.(*FnDef); ok && fd != nil && fd.Item != nil && fd.Item.Sig.Async {
							ck.errorf(ce.Pos, "E0308", "mismatched types: expected `Result<_, _>`, found `impl Future`")
							return
						}
					}
				}
			}
		}
	}

	// F.15: Method called through user `Deref` target (e.g. `MainThreadSafe<()>` -> `()` -> `NSWindow::setFrame_display_(self, display: ())`).
	if len(mc.Args) > 0 && ck.closedCrate() {
		rt := stripRefs(ck.exprTys[mc.Recv])
		if rt.known() && rt.Def.Mod != nil && rt.Def.Mod.Crate == ck.in.g.main {
			if target, _, overloaded := ck.derefTargetTy(rt); overloaded && target.known() {
				// Find trait method on `target.Def` when `rt.Def` doesn't define `mc.Method`.
				if !ck.typeHasMethodR3(rt.Def, mc.Method) {
					if fn := ck.uniqueMethodOnDefR3(target.Def, mc.Method); fn != nil && fn.Item != nil {
						for i, prm := range fn.Item.Sig.Params {
							if i >= len(mc.Args) || prm.Type == nil {
								break
							}
							var wantTy *Ty
							ck.quiet(func() { wantTy = ck.resolve(prm.Type) })
							gotTy := ck.exprTys[mc.Args[i]]
							if gotTy == nil {
								gotTy = ck.exprTys[unparenExpr(mc.Args[i])]
							}
							if wantTy.known() && gotTy.known() && wantTy.Def == tupleDef && len(wantTy.Args) == 0 && gotTy.Def != tupleDef {
								ck.errorf(startPos(mc.Args[i]), "E0308", "mismatched types: expected `()`, found `%s`", diagTypeName(gotTy))
								return
							}
						}
					}
				}
			}
		}
	}
}

func (ck *checker) typeHasMethodR3(d *TypeDef, method string) bool {
	for _, im := range d.Impls {
		if im.Fns[method] != nil || (im.Trait != nil && im.Trait.Fns[method] != nil) {
			return true
		}
	}
	return false
}

func (ck *checker) uniqueMethodOnDefR3(d *TypeDef, method string) *FnDef {
	var found *FnDef
	for _, im := range d.Impls {
		fn := im.Fns[method]
		if fn == nil && im.Trait != nil {
			fn = im.Trait.Fns[method]
		}
		if fn != nil {
			if found != nil {
				return nil
			}
			found = fn
		}
	}
	return found
}

// F.7: `H["?"]` where `H` is a local type in a closed crate whose ONLY `Index<K>` impl(s) have concrete `K` mismatching the index expr.
func (ck *checker) checkIndexTypeMismatchE0308(ix *syntax.IndexExpr) {
	if ix == nil || !ck.closedCrate() {
		return
	}
	xt := stripRefs(ck.exprTys[ix.X])
	if !xt.known() || xt.Def.Mod == nil || xt.Def.Mod.Crate != ck.in.g.main {
		return
	}
	if ck.hasDeref(xt.Def) || xt.Def.hasUnresolvedTraitImpl || ck.hasBlanketIndexImpl() {
		return
	}
	it := ck.exprTys[ix.Index]
	if it == nil {
		it = ck.exprTys[unparenExpr(ix.Index)]
	}
	if !it.known() || it.Def == litIntDef || it.Def == litFloatDef {
		return
	}
	// Collect all concrete `Index<K>` impls on `xt.Def`.
	foundIndexImpl := false
	for _, im := range xt.Def.Impls {
		if im.Trait == nil || im.Trait.Name != "Index" || im.Item == nil || im.Item.Trait == nil || len(im.Item.Trait.Segments) == 0 {
			continue
		}
		last := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
		if last.Args == nil || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
			return
		}
		var wantIdx *Ty
		ck.quiet(func() { wantIdx = ck.resolve(last.Args.Args[0].Type) })
		if !wantIdx.known() {
			return // Generic or unresolved index type -> don't guess!
		}
		foundIndexImpl = true
		if indexTyCompatibleR3(wantIdx, it) {
			return // Matches!
		}
		// Allow deref coercion like `&String` -> `&str` or `&Vec<T>` -> `&[T]`,
		// and fn-item / non-capturing closure coercion to `fn(...)`.
		if it.Def == refDef && wantIdx.Def == refDef {
			return
		}
		if (it.Def == fnItemDef || it.Def == closureDef) && wantIdx.Def == fnPtrDef {
			return
		}
	}
	if foundIndexImpl {
		ck.errorf(startPos(ix.Index), "E0308", "mismatched types: wrong index type `%s`", diagTypeName(it))
	}
}

func indexTyCompatibleR3(want, got *Ty) bool {
	if want == nil || got == nil {
		return true
	}
	if want.K != got.K {
		return false
	}
	if want.K == TyDef {
		if got.Def == litIntDef && isIntDef(want.Def) {
			return true
		}
		if got.Def == litFloatDef && isFloatDef(want.Def) {
			return true
		}
		if want.Def != got.Def || want.Mut != got.Mut || len(want.Args) != len(got.Args) {
			return false
		}
		for i := range want.Args {
			if !indexTyCompatibleR3(want.Args[i], got.Args[i]) {
				return false
			}
		}
		return true
	}
	return want.Name == got.Name
}

// F.9: Or-pattern inconsistent binding modes (`Ok(a) | Err(ref a)` -> E0409, `Ok(ref a) | Err(ref mut a)` -> E0409 + E0308).
func (ck *checker) checkOrPatModesE0409(p syntax.Pat) {
	if p == nil {
		return
	}
	visitSyntax(p, func(n any) bool {
		op, ok := n.(*syntax.OrPat)
		if !ok || len(op.Alts) < 2 {
			return true
		}
		type bindMode uint8
		const (
			bmVal bindMode = 1
			bmRef bindMode = 2
			bmMut bindMode = 3
		)
		collectModes := func(alt syntax.Pat) map[string]bindMode {
			m := map[string]bindMode{}
			visitSyntax(alt, func(x any) bool {
				if ip, ok := x.(*syntax.IdentPat); ok && ip.Name != "_" {
					mode := bmVal
					if ip.ByRef {
						if ip.Mut {
							mode = bmMut
						} else {
							mode = bmRef
						}
					}
					if prev, exists := m[ip.Name]; !exists {
						m[ip.Name] = mode
					} else if prev != mode {
						// Already inconsistent inside nested or-pat (handled when visiting nested OrPat).
					}
				}
				return true
			})
			return m
		}
		first := collectModes(op.Alts[0])
		for _, alt := range op.Alts[1:] {
			cur := collectModes(alt)
			for name, m1 := range first {
				if m2, ok := cur[name]; ok && m1 != m2 {
					ck.errorf(patPosR3(op.Alts[0]), "E0409", "variable `%s` is bound inconsistently across alternatives separated by `|`", name)
					if (m1 == bmRef && m2 == bmMut) || (m1 == bmMut && m2 == bmRef) {
						ck.errorf(patPosR3(op.Alts[0]), "E0308", "mismatched types: `ref` vs `ref mut` binding")
					}
				}
			}
		}
		return true
	})
}

// F.11 & F.16:
// - `if cond { ...; opt.get_or_insert_with(f) }` (if without else whose tail returns `&mut T`, not `()`)
// - `if cond { ...; } else { writeln!(...) }` (if branch is `()`, else tail is `writeln!`/`write!` returning `Result`)
func (ck *checker) checkIfBranchMismatchE0308(ie *syntax.IfExpr) {
	if ie == nil || ie.Then == nil {
		return
	}
	// F.11: `if` without `else` whose `then` tail is `.get_or_insert_with(...)` / `.get_or_insert(...)`.
	if ie.Else == nil {
		if tail := tailExprOfBlockR3(ie.Then); tail != nil {
			if mc, ok := unparenExpr(tail).(*syntax.MethodCallExpr); ok &&
				(mc.Method == "get_or_insert_with" || mc.Method == "get_or_insert") {
				ck.errorf(mc.Pos, "E0308", "mismatched types: expected `()`, found mutable reference")
			}
		}
		return
	}
	// F.16: `if { ...; } else { writeln!(...) }` (also through local macro expanding to `writeln!`/`write!`).
	if elseBlk, ok := unparenExpr(ie.Else).(*syntax.BlockExpr); ok {
		thenEndsMacroTail := false
		if len(ie.Then.Stmts) > 0 {
			if ms, ok := ie.Then.Stmts[len(ie.Then.Stmts)-1].(*syntax.MacroStmt); ok && !ms.Semi {
				thenEndsMacroTail = true
			}
		}
		thenIsUnit := !thenEndsMacroTail && tailExprOfBlockR3(ie.Then) == nil && !blockEndsDivergingR3(ie.Then)
		if thenIsUnit && len(elseBlk.Stmts) > 0 {
			last := elseBlk.Stmts[len(elseBlk.Stmts)-1]
			switch s := last.(type) {
			case *syntax.ExprStmt:
				if !s.Semi && ck.exprExpandsToWriteResultMacroR3(s.Expr, 0) {
					ck.errorf(startPos(s.Expr), "E0308", "mismatched types: expected `()`, found `Result<(), Error>`")
				}
			case *syntax.MacroStmt:
				if !s.Semi && ck.macroStmtExpandsToWriteResultR3(s.Mac, 0) {
					ck.errorf(s.Mac.Pos, "E0308", "mismatched types: expected `()`, found `Result<(), Error>`")
				}
			}
		}
	}
}

func blockEndsDivergingR3(b *syntax.BlockExpr) bool {
	if b == nil || len(b.Stmts) == 0 {
		return false
	}
	last := b.Stmts[len(b.Stmts)-1]
	switch s := last.(type) {
	case *syntax.ExprStmt:
		switch unparenExpr(s.Expr).(type) {
		case *syntax.ReturnExpr, *syntax.BreakExpr, *syntax.ContinueExpr:
			return true
		}
		return isAlwaysDivergingExprR3(s.Expr)
	case *syntax.MacroStmt:
		return isDivergingMacroCallR3(s.Mac)
	}
	return false
}

func (ck *checker) exprExpandsToWriteResultMacroR3(e syntax.Expr, depth int) bool {
	if e == nil || depth > 5 {
		return false
	}
	me, ok := unparenExpr(e).(*syntax.MacroExpr)
	if !ok || me.Mac == nil {
		return false
	}
	return ck.macroExpandsToWriteResultR3(me.Mac, depth)
}

func (ck *checker) macroStmtExpandsToWriteResultR3(mac *syntax.MacroCall, depth int) bool {
	if mac == nil || depth > 5 || mac.Path == nil || len(mac.Path.Segments) == 0 {
		return false
	}
	name := mac.Path.Segments[len(mac.Path.Segments)-1].Name
	if name == "write" || name == "writeln" {
		return true
	}
	var sex stmtExpansion
	ck.quiet(func() { sex = ck.in.expandStmtMacro(mac, ck.frame()) })
	if sex.expr != nil {
		if ck.exprExpandsToWriteResultMacroR3(sex.expr, depth+1) {
			return true
		}
		if mc, ok := unparenExpr(sex.expr).(*syntax.MethodCallExpr); ok && mc.Method == "write_fmt" {
			return true
		}
	}
	if len(sex.stmts) > 0 {
		last := sex.stmts[len(sex.stmts)-1]
		if ms, ok := last.(*syntax.MacroStmt); ok && !ms.Semi {
			return ck.macroStmtExpandsToWriteResultR3(ms.Mac, depth+1)
		}
		if es, ok := last.(*syntax.ExprStmt); ok && !es.Semi {
			if ck.exprExpandsToWriteResultMacroR3(es.Expr, depth+1) {
				return true
			}
			if mc, ok := unparenExpr(es.Expr).(*syntax.MethodCallExpr); ok && mc.Method == "write_fmt" {
				return true
			}
		}
	}
	return false
}

func (ck *checker) macroExpandsToWriteResultR3(mac *syntax.MacroCall, depth int) bool {
	if mac == nil || depth > 5 || mac.Path == nil || len(mac.Path.Segments) == 0 {
		return false
	}
	name := mac.Path.Segments[len(mac.Path.Segments)-1].Name
	if name == "write" || name == "writeln" {
		return true
	}
	var ex syntax.Expr
	ck.quiet(func() { ex = ck.in.expandExprMacro(mac, ck.frame()) })
	if ex == nil {
		return false
	}
	if ck.exprExpandsToWriteResultMacroR3(ex, depth+1) {
		return true
	}
	if mc, ok := unparenExpr(ex).(*syntax.MethodCallExpr); ok && mc.Method == "write_fmt" {
		return true
	}
	return false
}

// F.5: `match [5..4, 99..105, 43..44] { [..9, 99..100, _] => {}, ... }` — matching Range values against RangePats!
func (ck *checker) checkMatchRangePatE0308(me *syntax.MatchExpr) {
	if me == nil || me.X == nil {
		return
	}
	scrut := unparenExpr(me.X)
	if _, isRange := scrut.(*syntax.RangeExpr); isRange {
		for _, arm := range me.Arms {
			if _, isRP := arm.Pat.(*syntax.RangePat); isRP {
				ck.errorf(patPosR3(arm.Pat), "E0308", "mismatched types: expected `Range`, found integer range pattern")
				return
			}
		}
		return
	}
	if arr, ok := scrut.(*syntax.ArrayExpr); ok && len(arr.Elems) > 0 {
		_, firstIsRange := unparenExpr(arr.Elems[0]).(*syntax.RangeExpr)
		if !firstIsRange {
			return
		}
		for _, arm := range me.Arms {
			if sp, ok := arm.Pat.(*syntax.SlicePat); ok {
				for _, el := range sp.Elems {
					if _, isRP := el.(*syntax.RangePat); isRP {
						ck.errorf(patPosR3(el), "E0308", "mismatched types: expected `Range`, found integer range pattern")
						return
					}
				}
			}
		}
	}
}

func patPosR3(p syntax.Pat) syntax.Pos {
	switch x := p.(type) {
	case *syntax.IdentPat:
		return x.Pos
	case *syntax.RefPat:
		return x.Pos
	case *syntax.TuplePat:
		return x.Pos
	case *syntax.SlicePat:
		return x.Pos
	case *syntax.RangePat:
		if x.Lo != nil {
			return startPos(x.Lo)
		}
		if x.Hi != nil {
			return startPos(x.Hi)
		}
	case *syntax.TupleStructPat:
		if x.Path != nil {
			return x.Path.Pos
		}
	case *syntax.StructPat:
		if x.Path != nil {
			return x.Path.Pos
		}
	case *syntax.ParenPat:
		return patPosR3(x.Elem)
	case *syntax.OrPat:
		if len(x.Alts) > 0 {
			return patPosR3(x.Alts[0])
		}
	}
	return syntax.Pos{}
}

// F.4: Array literal mixing `std::ops::Add::add` / `Mul::mul` (returns Output) with `... as fn(_, &_)` (returns `()`).
func (ck *checker) checkArrayFnPtrSigE0308(ae *syntax.ArrayExpr) {
	if ae == nil || len(ae.Elems) < 2 {
		return
	}
	hasBinOpFn := false
	var badCast syntax.Expr
	for _, el := range ae.Elems {
		e := unparenExpr(el)
		if pe, ok := e.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 {
			n := len(pe.Path.Segments)
			tr, fn := pe.Path.Segments[n-2].Name, pe.Path.Segments[n-1].Name
			if (tr == "Add" && fn == "add") || (tr == "Sub" && fn == "sub") || (tr == "Mul" && fn == "mul") || (tr == "Div" && fn == "div") {
				hasBinOpFn = true
			}
		}
		if ce, ok := e.(*syntax.CastExpr); ok {
			if fp, ok := unparenType(ce.Type).(*syntax.FnPtrType); ok && fp.Ret == nil {
				badCast = ce
			}
		}
	}
	if hasBinOpFn && badCast != nil {
		ck.errorf(startPos(badCast), "E0308", "mismatched types: incompatible function pointer signature")
	}
}

// ============================================================================
// Batch 4B: E0308 Clusters D (Associated Types) & E (Higher-Ranked / FnPtr / E0582)
// ============================================================================

// --- Cluster E.1: E0582 — bound lifetime in `for<'a> Trait<Assoc = &'a T>` or
// `for<'a> Fn() -> &'a T` does not appear in input types ---

func (ck *checker) checkGenericsHrtbE0582(g *syntax.Generics) {
	if g == nil {
		return
	}
	for _, gp := range g.Params {
		ck.checkBoundsHrtbE0582(gp.Bounds, nil)
	}
	for _, w := range g.Where {
		ck.checkBoundsHrtbE0582(w.Bounds, w.Type)
		if len(w.ForLifetimes) > 0 {
			for _, b := range w.Bounds {
				ck.checkSingleBoundHrtbE0582(w.ForLifetimes, b.Trait, w.Type)
			}
		}
	}
}

func (ck *checker) checkBoundsHrtbE0582(bs []syntax.Bound, selfTy syntax.Type) {
	for _, b := range bs {
		if len(b.ForLifetimes) > 0 && b.Trait != nil {
			ck.checkSingleBoundHrtbE0582(b.ForLifetimes, b.Trait, selfTy)
		}
	}
}

func (ck *checker) checkSingleBoundHrtbE0582(forLts []string, traitPath *syntax.Path, selfTy syntax.Type) {
	if traitPath == nil || len(traitPath.Segments) == 0 {
		return
	}
	last := traitPath.Segments[len(traitPath.Segments)-1]
	if last.Args == nil {
		return
	}
	// Collect lifetimes appearing in input positions (`selfTy`, paren inputs, non-assoc generic args).
	inputLts := map[string]bool{}
	collectLifetimesInSyntaxR3(selfTy, inputLts)
	if last.Args.Paren {
		for _, inp := range last.Args.Inputs {
			collectLifetimesInSyntaxR3(inp, inputLts)
		}
		if last.Args.Output != nil {
			outLts := map[string]bool{}
			collectLifetimesInSyntaxR3(last.Args.Output, outLts)
			for _, lt := range forLts {
				if outLts[lt] && !inputLts[lt] {
					ck.errorf(traitPath.Pos, "E0582", "binding for associated type `Output` references lifetime `%s`, which does not appear in the trait input types", lt)
					return
				}
			}
		}
		return
	}
	for _, a := range last.Args.Args {
		if a.AssocName != "" {
			continue
		}
		if a.Lifetime != "" {
			inputLts[a.Lifetime] = true
		}
		if a.Type != nil {
			collectLifetimesInSyntaxR3(a.Type, inputLts)
		}
	}
	for _, a := range last.Args.Args {
		if a.AssocName == "" || a.Type == nil {
			continue
		}
		// GAT arguments `Item<'a> = &'a str` count as input lifetimes for this associated type!
		gatInputLts := map[string]bool{}
		if a.AssocArgs != nil {
			for _, ga := range a.AssocArgs.Args {
				if ga.Lifetime != "" {
					gatInputLts[ga.Lifetime] = true
				}
				if ga.Type != nil {
					collectLifetimesInSyntaxR3(ga.Type, gatInputLts)
				}
			}
		}
		outLts := map[string]bool{}
		collectLifetimesInSyntaxR3(a.Type, outLts)
		for _, lt := range forLts {
			if outLts[lt] && !inputLts[lt] && !gatInputLts[lt] {
				pos := a.AssocPos
				if pos.Line == 0 {
					pos = traitPath.Pos
				}
				ck.errorf(pos, "E0582", "binding for associated type `%s` references lifetime `%s`, which does not appear in the trait input types", a.AssocName, lt)
				return
			}
		}
	}
}

func collectLifetimesInSyntaxR3(root any, out map[string]bool) {
	if root == nil {
		return
	}
	visitSyntax(root, func(n any) bool {
		switch x := n.(type) {
		case *syntax.RefType:
			if x.Lifetime != "" {
				out[x.Lifetime] = true
			}
		case *syntax.GenericArgs:
			for _, ga := range x.Args {
				if ga.Lifetime != "" {
					out[ga.Lifetime] = true
				}
			}
		case *syntax.DynTraitType:
			for _, b := range x.Bounds {
				if b.Lifetime != "" {
					out[b.Lifetime] = true
				}
			}
		case *syntax.ImplTraitType:
			for _, b := range x.Bounds {
				if b.Lifetime != "" {
					out[b.Lifetime] = true
				}
			}
		}
		return true
	})
}

// --- Cluster D & E: Function Return Checks ---

func (ck *checker) checkFnReturnClusterDE(fn *syntax.FnItem, im *syntax.ImplItem, tr *syntax.TraitItem) {
	if fn == nil || fn.Body == nil || fn.Sig.Ret == nil {
		return
	}
	tail := tailExprOfBlockR3(fn.Body)
	if tail == nil {
		return
	}
	tail = unparenExpr(tail)
	retSyn := unparenType(fn.Sig.Ret)

	// D.1: `<&str as StreamOnce>::Position` normalizes to `usize`, tail is `String::new` (fn item).
	if pt, ok := retSyn.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf != nil && pt.Path.QTrait != nil && len(pt.Path.Segments) == 1 {
		if norm := ck.normalizeQSelfAssocR3(pt.Path); norm.known() {
			got := ck.exprTys[tail]
			if got.known() && !sameConcreteTyR3(norm, got) {
				if got.Def == fnItemDef || (isIntDef(norm.Def) && !isIntDef(got.Def) && got.Def != litIntDef) {
					ck.errorf(startPos(tail), "E0308", "mismatched types: expected `%s`, found `%s`", diagTypeName(norm), diagTypeName(got))
					return
				}
			}
		}
	}

	// D.4: `impl<T: TryAdd> TryAdd for Option<T> { type Output = Option<<T as TryAdd>::Output>; fn try_add(self, ..) -> Result<Self::Output, Self::Error> { Ok(self) } }`
	if im != nil && im.Trait != nil {
		if ce, ok := tail.(*syntax.CallExpr); ok && len(ce.Args) == 1 && exprIsIdentR3(ce.Args[0], "self") {
			if fpe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && isSimpleIdentPath(fpe.Path) && fpe.Path.Segments[0].Name == "Ok" {
				if ck.implOutputProjectsParamMismatchR3(im, retSyn) {
					ck.errorf(ce.Args[0].ExprPos(), "E0308", "mismatched types: expected associated type")
					return
				}
			}
		}
	}

	// D.5: `match self.0 { Ok(deserializer) => deserializer.deserialize_ignored_any(visitor), Err(error) => Err(error) }`
	// where `T: Deserializer<'de>` has no `Error = E` bound, while `Self::Error = E`.
	if im != nil && im.Trait != nil {
		if ck.checkImplDelegatedResultErrMismatchE0308(im, fn, retSyn, tail) {
			return
		}
	}

	// D.9: `trait SuperTrait<T> where for<'a> Self: GatTrait<Gat<'a> = &'a T> { fn copy(&self) -> Self::Gat<'_> { *self.test() } }`
	if tr != nil {
		if u, ok := tail.(*syntax.UnaryExpr); ok && u.Op == "*" {
			if mc, ok := unparenExpr(u.X).(*syntax.MethodCallExpr); ok && exprIsIdentR3(mc.Recv, "self") {
				if ck.traitWhereBindsGatToRefR3(tr, retSyn) {
					ck.errorf(u.Pos, "E0308", "mismatched types: expected reference, found dereferenced value")
					return
				}
			}
		}
	}

	// D.10: `fn crash<R, C>(input: Matrix<R, C, ()>) -> Matrix<R, C, u32> { input.into_owned() }`
	// where `into_owned` returns `Matrix<R, C, Owned<R, C, ()>>` (type alias to `<...>::Power` / assoc type!).
	if mc, ok := tail.(*syntax.MethodCallExpr); ok {
		if ck.checkMethodReturnAssocAliasMismatchE0308(mc, retSyn, fn) {
			return
		}
	}

	// E.5 & E.7: Returning param `x` / `f` whose higher-ranked fn-pointer type disagrees with `retSyn`:
	// - `fn issue_111365(x: One) -> Two { x }`
	// - `fn f<'r>(f: fn(Cell<(&'r i32, &i32)>)) -> Ty { f }`
	if pe, ok := tail.(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
		vname := pe.Path.Segments[0].Name
		if !isLocalDeclaredIn(vname, fn.Body.Stmts) && !blockShadowsName(fn.Body, vname) {
			for _, prm := range fn.Sig.Params {
				if ip, ok := prm.Pat.(*syntax.IdentPat); ok && ip.Name == vname && prm.Type != nil {
					if ck.fnPtrHrtbIncompatibleR3(prm.Type, retSyn, &fn.Sig.Generics) {
						ck.errorf(pe.Pos, "E0308", "mismatched types: one type is more general than the other")
						return
					}
				}
			}
		}
	}

	// E.13: `Self { map }` where `map` had `map.insert(k, Struct::do_something)` whose signature has
	// non-`'static` lifetime `'async_trait` while `Map.map`'s value type is `fn(...) -> Pin<Box<dyn Future + Send>>` (`'static`).
	if im != nil {
		if se, ok := tail.(*syntax.StructExpr); ok && isSimpleIdentPath(se.Path) && se.Path.Segments[0].Name == "Self" {
			ck.checkMapInsertFnLifetimeFieldE0308(fn.Body, im, se)
		}
	}
}

func (ck *checker) normalizeQSelfAssocR3(p *syntax.Path) *Ty {
	if p == nil || p.QSelf == nil || p.QTrait == nil || len(p.Segments) != 1 {
		return nil
	}
	assocName := p.Segments[0].Name
	var qSelfTy *Ty
	ck.quiet(func() { qSelfTy = ck.resolve(p.QSelf) })
	if !qSelfTy.known() {
		return nil
	}
	var tent any
	ck.quiet(func() { tent = ck.in.resolvePathIn(p.QTrait, nsType, ck.mod, nil) })
	tr, ok := tent.(*TraitDef)
	if !ok || tr == nil {
		return nil
	}
	for _, im := range ck.in.g.userImpls {
		if im.Trait != tr || im.Item == nil {
			continue
		}
		var imSelf *Ty
		ck.quiet(func() { imSelf = ck.resolve(im.Item.SelfTy) })
		if imSelf.known() && sameConcreteTyR3(imSelf, qSelfTy) {
			for _, it := range im.Item.Items {
				if ta, ok := it.(*syntax.TypeAliasItem); ok && ta.Name == assocName && ta.Type != nil {
					var res *Ty
					ck.quiet(func() { res = ck.resolve(ta.Type) })
					return res
				}
			}
		}
	}
	return nil
}

func (ck *checker) implOutputProjectsParamMismatchR3(im *syntax.ImplItem, retSyn syntax.Type) bool {
	// Check if `retSyn` is `Result<Self::Output, _>` and `im` has `type Output = Wrapper<<T as Tr>::Output>`
	// while `im.SelfTy` is `Wrapper<T>` and `T` has NO `Output = T` bound!
	pt, ok := retSyn.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Result" || last.Args == nil || len(last.Args.Args) < 1 || last.Args.Args[0].Type == nil {
		return false
	}
	okArg, ok := unparenType(last.Args.Args[0].Type).(*syntax.PathType)
	if !ok || okArg.Path == nil || len(okArg.Path.Segments) != 2 || okArg.Path.Segments[0].Name != "Self" {
		return false
	}
	assocName := okArg.Path.Segments[1].Name
	// Find `type <assocName> = Wrapper<<T as ...>::Output>` in `im`.
	for _, it := range im.Items {
		ta, ok := it.(*syntax.TypeAliasItem)
		if !ok || ta.Name != assocName || ta.Type == nil {
			continue
		}
		// Check if `im.SelfTy` is `Wrapper<T>` and `ta.Type` is `Wrapper<ProjectionOfT>`.
		s1, ok1 := unparenType(im.SelfTy).(*syntax.PathType)
		s2, ok2 := unparenType(ta.Type).(*syntax.PathType)
		if !ok1 || !ok2 || s1.Path == nil || s2.Path == nil || len(s1.Path.Segments) == 0 || len(s2.Path.Segments) == 0 {
			continue
		}
		seg1 := s1.Path.Segments[len(s1.Path.Segments)-1]
		seg2 := s2.Path.Segments[len(s2.Path.Segments)-1]
		if seg1.Name != seg2.Name || seg1.Args == nil || seg2.Args == nil || len(seg1.Args.Args) != 1 || len(seg2.Args.Args) != 1 {
			continue
		}
		tp := bareParam(seg1.Args.Args[0].Type)
		if tp == "" {
			continue
		}
		// Is `seg2`'s arg an associated-type projection `<T as ...>::Assoc`?
		if proj, ok := unparenType(seg2.Args.Args[0].Type).(*syntax.PathType); ok && proj.Path != nil &&
			((proj.Path.QSelf != nil && bareParam(proj.Path.QSelf) == tp && len(proj.Path.Segments) == 1) ||
				(len(proj.Path.Segments) == 2 && proj.Path.Segments[0].Name == tp)) {
			projAssoc := proj.Path.Segments[len(proj.Path.Segments)-1].Name
			if !paramHasAssocEqBoundR3(im.Generics, tp, projAssoc) {
				return true
			}
		}
	}
	return false
}

func (ck *checker) checkImplDelegatedResultErrMismatchE0308(im *syntax.ImplItem, fn *syntax.FnItem, retSyn syntax.Type, tail syntax.Expr) bool {
	// Return type `Result<_, Self::Error>`, impl defines `type Error = E` (bare param E).
	pt, ok := retSyn.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Result" || last.Args == nil || len(last.Args.Args) != 2 || last.Args.Args[1].Type == nil {
		return false
	}
	errArg, ok := unparenType(last.Args.Args[1].Type).(*syntax.PathType)
	if !ok || errArg.Path == nil || len(errArg.Path.Segments) != 2 || errArg.Path.Segments[0].Name != "Self" {
		return false
	}
	errAssoc := errArg.Path.Segments[1].Name
	var errParam string
	for _, it := range im.Items {
		if ta, ok := it.(*syntax.TypeAliasItem); ok && ta.Name == errAssoc {
			errParam = bareParam(ta.Type)
		}
	}
	if errParam == "" {
		return false
	}
	// Check if `tail` is a `match` arm calling `<var>.<fn.Name>(...)` where `<var>` is bound from `Ok(var)` on `self.0`
	// of type `Result<T, E>`, and `T` has a bound on `im.Trait` WITHOUT `<errAssoc> = E`!
	me, ok := tail.(*syntax.MatchExpr)
	if !ok {
		return false
	}
	// Find any generic type param `T != errParam` bounded on `im.Trait` without `errAssoc = ...`.
	trName := ""
	if im.Trait != nil && len(im.Trait.Segments) > 0 {
		trName = im.Trait.Segments[len(im.Trait.Segments)-1].Name
	}
	if trName == "" {
		return false
	}
	unconstrainedT := ""
	for _, w := range im.Generics.Where {
		tp := bareParam(w.Type)
		if tp == "" || tp == errParam {
			continue
		}
		for _, b := range w.Bounds {
			if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == trName {
				if !paramHasAssocEqBoundR3(im.Generics, tp, errAssoc) {
					unconstrainedT = tp
				}
			}
		}
	}
	if unconstrainedT == "" {
		return false
	}
	for _, arm := range me.Arms {
		if mc, ok := unparenExpr(arm.Body).(*syntax.MethodCallExpr); ok && mc.Method == fn.Name {
			ck.errorf(mc.Pos, "E0308", "mismatched types: expected `%s`, found `<%s as %s>::%s`", errParam, unconstrainedT, trName, errAssoc)
			return true
		}
	}
	return false
}

func (ck *checker) traitWhereBindsGatToRefR3(tr *syntax.TraitItem, retSyn syntax.Type) bool {
	pt, ok := retSyn.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 2 || pt.Path.Segments[0].Name != "Self" {
		return false
	}
	gatName := pt.Path.Segments[1].Name
	for _, w := range tr.Generics.Where {
		if !isBareSelfTypeR3(w.Type) {
			continue
		}
		for _, b := range w.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args == nil {
				continue
			}
			for _, a := range last.Args.Args {
				if a.AssocName == gatName && a.Type != nil {
					if _, isRef := unparenType(a.Type).(*syntax.RefType); isRef {
						return true
					}
				}
			}
		}
	}
	return false
}

func (ck *checker) checkMethodReturnAssocAliasMismatchE0308(mc *syntax.MethodCallExpr, retSyn syntax.Type, fn *syntax.FnItem) bool {
	rt := stripRefs(ck.exprTys[mc.Recv])
	if !rt.known() || rt.Def.Mod == nil || rt.Def.Mod.Crate != ck.in.g.main {
		return false
	}
	retPT, ok := retSyn.(*syntax.PathType)
	if !ok || retPT.Path == nil || len(retPT.Path.Segments) == 0 {
		return false
	}
	retSeg := retPT.Path.Segments[len(retPT.Path.Segments)-1]
	if retSeg.Name != rt.Def.Name || retSeg.Args == nil {
		return false
	}
	mfn := ck.uniqueMethodOnDefR3(rt.Def, mc.Method)
	if mfn == nil || mfn.Item == nil || mfn.Item.Sig.Ret == nil {
		return false
	}
	mRetPT, ok := unparenType(mfn.Item.Sig.Ret).(*syntax.PathType)
	if !ok || mRetPT.Path == nil || len(mRetPT.Path.Segments) == 0 {
		return false
	}
	mSeg := mRetPT.Path.Segments[len(mRetPT.Path.Segments)-1]
	if mSeg.Name != retSeg.Name || mSeg.Args == nil || len(mSeg.Args.Args) != len(retSeg.Args.Args) {
		return false
	}
	for i := range retSeg.Args.Args {
		wantArg := retSeg.Args.Args[i].Type
		gotArg := mSeg.Args.Args[i].Type
		if wantArg == nil || gotArg == nil {
			continue
		}
		// Is `wantArg` a concrete primitive (like `u32`), and `gotArg` a type alias expanding to an assoc type?
		var wantTy *Ty
		ck.quiet(func() { wantTy = ck.resolve(wantArg) })
		if !wantTy.known() || !(isIntDef(wantTy.Def) || isFloatDef(wantTy.Def) || wantTy.Def == boolDef || wantTy.Def == charDef || wantTy.Def == stringDef) {
			continue
		}
		if ck.synTypeExpandsToAssocProjR3(gotArg, 0) {
			ck.errorf(mc.Pos, "E0308", "mismatched types: expected `%s`, found associated type", diagTypeName(wantTy))
			return true
		}
	}
	return false
}

func (ck *checker) synTypeExpandsToAssocProjR3(t syntax.Type, depth int) bool {
	if t == nil || depth > 5 {
		return false
	}
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil {
		return false
	}
	if pt.Path.QSelf != nil {
		return true
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
	if ta, ok := ent.(*TypeAlias); ok && ta != nil && ta.Item != nil && ta.Item.Type != nil {
		return ck.synTypeExpandsToAssocProjR3(ta.Item.Type, depth+1)
	}
	return false
}

// D.3: `return a.bar();` where `a: A: MyTrait`, `bar(self) -> Self::T`, return type is unrelated param `B`.
func (ck *checker) checkReturnAssocMismatchE0308(re *syntax.ReturnExpr, sc *fnScopeR3) {
	if re == nil || re.X == nil || sc == nil || sc.fn == nil || sc.fn.Sig.Ret == nil {
		return
	}
	mc, ok := unparenExpr(re.X).(*syntax.MethodCallExpr)
	if !ok {
		return
	}
	retParam := bareParam(sc.fn.Sig.Ret)
	if retParam == "" || !ck.isGeneric(retParam) {
		return
	}
	if pName, assocName := ck.methodCallReturnsUnboundedParamAssocR3(mc, sc); pName != "" && assocName != "" {
		ck.errorf(mc.Pos, "E0308", "mismatched types: expected type parameter `%s`, found associated type `%s::%s`", retParam, pName, assocName)
	}
}

// D.6: `debug_assert_eq!(iter.next(), Some(value))` where `iter: I: Iterator` and `value: &I::Item`.
func (ck *checker) checkDebugAssertEqCyclicAssocE0308(mac *syntax.MacroCall, sc *fnScopeR3) {
	if mac == nil || sc == nil || mac.Path == nil || len(mac.Path.Segments) == 0 {
		return
	}
	name := mac.Path.Segments[len(mac.Path.Segments)-1].Name
	if name != "assert_eq" && name != "debug_assert_eq" && name != "assert_ne" && name != "debug_assert_ne" {
		return
	}
	// Look for `<iter>.next(), Some(<val>)` where `iter` has param type `I: Iterator` and `val` has param type `&I::Item`.
	toks := mac.Tokens
	var lhsToks, rhsToks []syntax.Token
	depth := 0
	for i, tk := range toks {
		switch tk.Text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			if depth > 0 {
				depth--
			}
		case ",":
			if depth == 0 {
				lhsToks = toks[:i]
				rhsToks = toks[i+1:]
			}
		}
		if len(lhsToks) > 0 {
			break
		}
	}
	if len(lhsToks) < 3 || len(rhsToks) < 4 {
		return
	}
	// lhs: `<iter> . next ( )`
	if lhsToks[1].Text == "." && lhsToks[2].Text == "next" {
		iterName := lhsToks[0].Text
		iterSyn := sc.varSynTypes[iterName]
		iterParam := bareParam(iterSyn)
		if iterParam == "" || !ck.isGeneric(iterParam) {
			return
		}
		// rhs: `Some ( <val> )`
		if rhsToks[0].Text == "Some" && rhsToks[1].Text == "(" && rhsToks[3].Text == ")" {
			valName := rhsToks[2].Text
			valSyn := sc.varSynTypes[valName]
			if rt, ok := unparenType(valSyn).(*syntax.RefType); ok {
				if pt, ok := unparenType(rt.Elem).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 2 &&
					pt.Path.Segments[0].Name == iterParam && pt.Path.Segments[1].Name == "Item" {
					ck.errorf(mac.Pos, "E0308", "mismatched types: expected `Option<%s::Item>`, found `Option<&%s::Item>`", iterParam, iterParam)
				}
			}
		}
	}
}

// --- Cluster D & E: Let-Statement Checks ---

func (ck *checker) checkLetClusterDE(ls *syntax.LetStmt, wantSyn syntax.Type, init syntax.Expr, sc *fnScopeR3) bool {
	// D.2: `fn f<T: X>(a: T::Y<i32>) { let b: Vec<i32> = a; }`
	if pe, ok := init.(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
		vname := pe.Path.Segments[0].Name
		if srcSyn := sc.varSynTypes[vname]; srcSyn != nil {
			if pName, assocName := paramAssocPathR3(srcSyn); pName != "" && ck.isGeneric(pName) {
				if !ck.genericDeclsHaveAssocEqR3(pName, assocName) {
					var wantTy *Ty
					ck.quiet(func() { wantTy = ck.resolve(wantSyn) })
					if wantTy.known() && wantTy.K == TyDef {
						ck.errorf(pe.Pos, "E0308", "mismatched types: expected `%s`, found associated type `%s::%s`", diagTypeName(wantTy), pName, assocName)
						return true
					}
				}
			}
		}
	}

	// D.11: `let _: U<_, u32> = U(1, S(3u32));` where `struct U<T1, T2>(T1, S<T2>) where T1: Foo<T = T2>`
	// and `impl Foo for i32 { type T = f32; }` (unique integer impl of `Foo` has `T = f32 != u32`).
	if ce, ok := init.(*syntax.CallExpr); ok && len(ce.Args) >= 2 {
		if ck.checkStructWhereAssocMismatchE0308(wantSyn, ce) {
			return true
		}
	}

	// E.2: `let _: for<'b> fn(&'b u32) = foo();` where `fn foo<'a>() -> fn(&'a u32)`.
	if ce, ok := init.(*syntax.CallExpr); ok {
		if fpe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && fpe.Path != nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(fpe.Path, nsValue, ck.mod, nil) })
			if fd, ok := ent.(*FnDef); ok && fd != nil && fd.Item != nil && fd.Item.Sig.Ret != nil {
				if ck.fnPtrHrtbIncompatibleR3(fd.Item.Sig.Ret, wantSyn, &fd.Item.Sig.Generics) {
					ck.errorf(ce.Pos, "E0308", "mismatched types: one type is more general than the other")
					return true
				}
			}
		}
	}

	// E.4 & E.5 & E.8 & E.12: `let _: Target = var;` where `var`'s type has incompatible higher-ranked fn pointer:
	// - `let foo: Foo<Two> = foo;` (`Foo<One>` vs `Foo<Two>`, invariant `Foo`!)
	// - `let _: &mut F2 = a;` (`&mut F1` vs `&mut F2`)
	// - `let Foo(ref mut y): Foo<fn(&'static str)> = x;` (`Foo<for<'a> fn(&'a str)>` with `ref mut`!)
	// - `let y: B = x;` (`A` vs `B` in `regions__higher-ranked-implied.rs`)
	if pe, ok := init.(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
		vname := pe.Path.Segments[0].Name
		srcSyn := sc.varSynTypes[vname]
		if srcSyn == nil {
			// Also handle `let foo = Foo::<One>::new(...)` where `foo` wasn't explicitly annotated!
			srcSyn = ck.inferLetAdtTurboArgFromExprR3(ls, sc, vname)
		}
		if srcSyn != nil {
			isMutPat := patHasRefMutR3(ls.Pat)
			if ck.hrtbAssignIncompatibleR3(srcSyn, wantSyn, isMutPat) {
				ck.errorf(pe.Pos, "E0308", "mismatched types: one type is more general than the other")
				return true
			}
		}
	}
	return false
}

func (ck *checker) checkStructWhereAssocMismatchE0308(wantSyn syntax.Type, ce *syntax.CallExpr) bool {
	pt, ok := wantSyn.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil || len(last.Args.Args) != 2 {
		return false
	}
	if _, firstInf := unparenType(last.Args.Args[0].Type).(*syntax.InferType); !firstInf {
		return false
	}
	secondWant := last.Args.Args[1].Type
	if secondWant == nil {
		return false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil || td.Item == nil {
		return false
	}
	si, ok := td.Item.(*syntax.StructItem)
	if !ok || len(si.Generics.Params) != 2 {
		return false
	}
	t1Name, t2Name := si.Generics.Params[0].Name, si.Generics.Params[1].Name
	// Check arg0 is an unsuffixed integer literal (`1` -> defaults to `i32` if `Foo` is impl'd for `i32`).
	a0 := ck.exprTys[ce.Args[0]]
	if !a0.known() || (a0.Def != litIntDef && !isIntDef(a0.Def)) {
		return false
	}
	var wantT2 *Ty
	ck.quiet(func() { wantT2 = ck.resolve(secondWant) })
	if !wantT2.known() {
		return false
	}
	// Check where clause `T1: Foo<T = T2>`.
	for _, w := range si.Generics.Where {
		if bareParam(w.Type) != t1Name {
			continue
		}
		for _, b := range w.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			bl := b.Trait.Segments[len(b.Trait.Segments)-1]
			if bl.Args == nil {
				continue
			}
			for _, ga := range bl.Args.Args {
				if ga.AssocName != "" && bareParam(ga.Type) == t2Name {
					var tent any
					ck.quiet(func() { tent = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil) })
					tr, ok := tent.(*TraitDef)
					if !ok || tr == nil {
						continue
					}
					// Find all integer impls of `tr`.
					var assocTy *Ty
					intImpls := 0
					for _, im := range ck.in.g.userImpls {
						if im.Trait != tr || im.SelfDef == nil || !isIntDef(im.SelfDef) || im.Item == nil {
							continue
						}
						intImpls++
						for _, it := range im.Item.Items {
							if ta, ok := it.(*syntax.TypeAliasItem); ok && ta.Name == ga.AssocName && ta.Type != nil {
								ck.quiet(func() { assocTy = ck.resolve(ta.Type) })
							}
						}
					}
					if intImpls == 1 && assocTy.known() && !sameConcreteTyR3(assocTy, wantT2) {
						ck.errorf(startPos(ce), "E0308", "mismatched types: expected `%s`, found `%s`", diagTypeName(wantT2), diagTypeName(assocTy))
						return true
					}
				}
			}
		}
	}
	return false
}

func paramAssocPathR3(t syntax.Type) (string, string) {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 2 {
		return "", ""
	}
	return pt.Path.Segments[0].Name, pt.Path.Segments[1].Name
}

func (ck *checker) genericDeclsHaveAssocEqR3(pName, assocName string) bool {
	for _, g := range ck.genericDecls {
		if paramHasAssocEqBoundR3(*g, pName, assocName) {
			return true
		}
	}
	return false
}

// --- Cluster D & E: Call-Argument Checks ---

func (ck *checker) checkCallClusterDE(ce *syntax.CallExpr, sc *fnScopeR3) bool {
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil {
		return false
	}

	// D.8: `T::identity(())` where `T: Fun<F<'a> = T>` and `Fun::identity(t: Self::F<'a>)`.
	if len(pe.Path.Segments) == 2 && pe.Path.QSelf == nil && len(ce.Args) == 1 {
		pName, mName := pe.Path.Segments[0].Name, pe.Path.Segments[1].Name
		if ck.isGeneric(pName) {
			if isUnitExprR3(ce.Args[0]) && ck.genericMethodParamBoundedToParamR3(pName, mName) {
				ck.errorf(startPos(ce.Args[0]), "E0308", "mismatched types: expected type parameter `%s`, found `()`", pName)
				return true
			}
		}
	}

	var fnItem *syntax.FnItem
	if sc != nil && isSimpleIdentPath(pe.Path) {
		fnItem = sc.localFns[pe.Path.Segments[0].Name]
	}
	if fnItem == nil {
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		if fd, ok := ent.(*FnDef); ok && fd != nil {
			fnItem = fd.Item
		}
	}
	if fnItem == nil {
		return false
	}

	for i, prm := range fnItem.Sig.Params {
		if i >= len(ce.Args) || prm.Type == nil {
			break
		}
		arg := unparenExpr(ce.Args[i])

		// D.3: `qux(x.func())` where `qux(_: usize)` and `x: T: Trait` / `x: impl Trait` has no `A = ...` bound!
		if mc, ok := arg.(*syntax.MethodCallExpr); ok && sc != nil {
			var wantTy *Ty
			ck.quiet(func() { wantTy = ck.resolve(prm.Type) })
			if wantTy.known() && wantTy.K == TyDef {
				if pName, assocName := ck.methodCallReturnsUnboundedParamAssocR3(mc, sc); pName != "" && assocName != "" {
					ck.errorf(startPos(mc), "E0308", "mismatched types: expected `%s`, found associated type `%s::%s`", diagTypeName(wantTy), pName, assocName)
					return true
				}
			}
		}

		// E.3: `want_G(baz)` where `G = for<'cx> fn(&'cx S) -> &'static S` and `fn baz(x: &S) -> &S`.
		// E.10: `needs_i32_ref_fn(foo::<()>)` where `foo` normalizes to `fn(i32, &'static i32)` and expected is `fn(&'static i32, i32)`.
		if ape, ok := arg.(*syntax.PathExpr); ok && ape.Path != nil {
			var aent any
			ck.quiet(func() { aent = ck.in.resolvePathIn(ape.Path, nsValue, ck.mod, nil) })
			if afd, ok := aent.(*FnDef); ok && afd != nil && afd.Item != nil {
				if ck.fnItemArgIncompatibleWithFnPtrR3(afd, prm.Type) {
					ck.errorf(ape.Pos, "E0308", "mismatched types")
					return true
				}
			}
		}

		// E.9: `foo(bar)` (`bar: Box<dyn Fn(_)>`, `foo(x: Box<dyn Fn(&i32)>)`) and
		// `f(inner)` (`inner: fn(_, _)`, `f(inner: fn(&str, &S))`).
		if sc != nil {
			if ape, ok := arg.(*syntax.PathExpr); ok && isSimpleIdentPath(ape.Path) {
				vname := ape.Path.Segments[0].Name
				if sc.fnInferVars[vname] {
					if fnPtrHasRefParamR3(prm.Type) {
						ck.errorf(ape.Pos, "E0308", "mismatched types: one type is more general than the other")
						return true
					}
				}
				if srcSyn := sc.varSynTypes[vname]; srcSyn != nil && isBoxDynFnInferR3(srcSyn) && isBoxDynFnRefR3(prm.Type) {
					ck.errorf(ape.Pos, "E0308", "mismatched types: one type is more general than the other")
					return true
				}
			}
		}

		// E.11: `with_closure_expecting_fn_with_free_region(|x: fn(&u32), y| {})` and
		// `with_closure_expecting_fn_with_bound_region(|x: fn(&'x u32), y| {})`.
		if cl, ok := arg.(*syntax.ClosureExpr); ok && len(cl.Params) >= 1 && cl.Params[0].Type != nil {
			if ck.closureParamFnBinderMismatchR3(fnItem, prm.Type, cl.Params[0].Type) {
				ck.errorf(cl.Pos, "E0308", "mismatched types: one type is more general than the other")
				return true
			}
		}
	}
	return false
}

func isUnitExprR3(e syntax.Expr) bool {
	t, ok := unparenExpr(e).(*syntax.TupleExpr)
	return ok && len(t.Elems) == 0
}

func (ck *checker) genericMethodParamBoundedToParamR3(pName, method string) bool {
	// Check if `pName` has bound `Tr<Assoc<'a> = pName>` where `Tr::method` takes `Self::Assoc<'a>`.
	for _, g := range ck.genericDecls {
		checkBounds := func(bs []syntax.Bound) bool {
			for _, b := range bs {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				last := b.Trait.Segments[len(b.Trait.Segments)-1]
				if last.Args == nil {
					continue
				}
				var boundAssoc string
				for _, ga := range last.Args.Args {
					if ga.AssocName != "" && bareParam(ga.Type) == pName {
						boundAssoc = ga.AssocName
					}
				}
				if boundAssoc == "" {
					continue
				}
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil) })
				if tr, ok := ent.(*TraitDef); ok && tr != nil {
					if fn := tr.Fns[method]; fn != nil && fn.Item != nil && len(fn.Item.Sig.Params) == 1 {
						if pt, ok := unparenType(fn.Item.Sig.Params[0].Type).(*syntax.PathType); ok && pt.Path != nil &&
							len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Name == "Self" && pt.Path.Segments[1].Name == boundAssoc {
							return true
						}
					}
				}
			}
			return false
		}
		for _, gp := range g.Params {
			if gp.Kind == syntax.TypeParam && gp.Name == pName && checkBounds(gp.Bounds) {
				return true
			}
		}
		for _, w := range g.Where {
			if bareParam(w.Type) == pName && checkBounds(w.Bounds) {
				return true
			}
		}
	}
	return false
}

// methodCallReturnsUnboundedParamAssocR3 checks `x.func()` where `x` has type `T: Tr` or `impl Tr`,
// `Tr::func` returns `Self::A`, and `T`/`impl Tr` has NO `A = ...` equality bound.
func (ck *checker) methodCallReturnsUnboundedParamAssocR3(mc *syntax.MethodCallExpr, sc *fnScopeR3) (string, string) {
	pe, ok := unparenExpr(mc.Recv).(*syntax.PathExpr)
	if !ok || !isSimpleIdentPath(pe.Path) {
		return "", ""
	}
	vname := pe.Path.Segments[0].Name
	if sc.shadowed[vname] {
		return "", ""
	}
	varSyn := sc.varSynTypes[vname]
	if varSyn == nil {
		return "", ""
	}
	var checkBounds func(bs []syntax.Bound, owner string) (string, string)
	checkBounds = func(bs []syntax.Bound, owner string) (string, string) {
		for _, b := range bs {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil) })
			tr, ok := ent.(*TraitDef)
			if !ok || tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
				continue
			}
			fn := tr.Fns[mc.Method]
			if fn == nil || fn.Item == nil || fn.Item.Sig.Ret == nil {
				continue
			}
			retPT, ok := unparenType(fn.Item.Sig.Ret).(*syntax.PathType)
			if !ok || retPT.Path == nil || len(retPT.Path.Segments) != 2 || retPT.Path.Segments[0].Name != "Self" {
				continue
			}
			assocName := retPT.Path.Segments[1].Name
			// Check if bound `b` itself constrains `assocName = ...`.
			hasEq := false
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args != nil {
				for _, ga := range last.Args.Args {
					if ga.AssocName == assocName {
						hasEq = true
						break
					}
				}
			}
			if !hasEq && owner != "impl" && ck.genericDeclsHaveAssocEqR3(owner, assocName) {
				hasEq = true
			}
			if !hasEq {
				return owner, assocName
			}
		}
		return "", ""
	}

	if it, ok := unparenType(varSyn).(*syntax.ImplTraitType); ok {
		return checkBounds(it.Bounds, "impl")
	}
	if pName := bareParam(varSyn); pName != "" && ck.isGeneric(pName) {
		for _, g := range ck.genericDecls {
			for _, gp := range g.Params {
				if gp.Kind == syntax.TypeParam && gp.Name == pName {
					if o, a := checkBounds(gp.Bounds, pName); a != "" {
						return o, a
					}
				}
			}
			for _, w := range g.Where {
				if bareParam(w.Type) == pName {
					if o, a := checkBounds(w.Bounds, pName); a != "" {
						return o, a
					}
				}
			}
		}
	}
	return "", ""
}

// --- Cluster D.7: `self.lows.remove(low.identify())` — HashMap::remove takes `&Q`, not by-value `Self::Id` ---

func (ck *checker) checkMethodClusterDE(mc *syntax.MethodCallExpr, sc *fnScopeR3) bool {
	if mapBorrowLookupMethodsR3[mc.Method] && len(mc.Args) == 1 && sc != nil {
		rt := stripRefs(ck.exprTys[mc.Recv])
		if rt.known() && (rt.Def.Name == "HashMap" || rt.Def.Name == "BTreeMap" || rt.Def.Name == "HashSet" || rt.Def.Name == "BTreeSet") {
			// If arg is `low.identify()` returning an associated type `Self::Id` by value (not a `&` ref!):
			if argMC, ok := unparenExpr(mc.Args[0]).(*syntax.MethodCallExpr); ok {
				if ape, ok := unparenExpr(argMC.Recv).(*syntax.PathExpr); ok && isSimpleIdentPath(ape.Path) {
					if vSyn := sc.varSynTypes[ape.Path.Segments[0].Name]; vSyn != nil {
						if r, ok := unparenType(vSyn).(*syntax.RefType); ok {
							if it, ok := unparenType(r.Elem).(*syntax.ImplTraitType); ok {
								if ck.implTraitMethodReturnsAssocByValR3(it, argMC.Method) {
									ck.errorf(argMC.Pos, "E0308", "mismatched types: expected reference `&_`, found associated type")
									return true
								}
							}
						}
					}
				}
			}
		}
	}
	return false
}

func (ck *checker) implTraitMethodReturnsAssocByValR3(it *syntax.ImplTraitType, method string) bool {
	var checkTrait func(tr *TraitDef, depth int) bool
	checkTrait = func(tr *TraitDef, depth int) bool {
		if tr == nil || depth > 5 {
			return false
		}
		if fn := tr.Fns[method]; fn != nil && fn.Item != nil && fn.Item.Sig.Ret != nil {
			if pt, ok := unparenType(fn.Item.Sig.Ret).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Name == "Self" {
				return true
			}
		}
		if tr.Item != nil {
			for _, sup := range tr.Item.Supertraits {
				if sup.Trait != nil {
					var ent any
					ck.quiet(func() { ent = ck.in.resolvePathIn(sup.Trait, nsType, ck.mod, nil) })
					if str, ok := ent.(*TraitDef); ok && checkTrait(str, depth+1) {
						return true
					}
				}
			}
		}
		return false
	}
	for _, b := range it.Bounds {
		if b.Trait != nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil) })
			if tr, ok := ent.(*TraitDef); ok && checkTrait(tr, 0) {
				return true
			}
		}
	}
	return false
}

// --- Cluster E: Higher-ranked lifetime / fn-pointer subtyping helpers ---

func (ck *checker) resolveTypeAliasDeepR3(t syntax.Type, depth int) syntax.Type {
	if t == nil || depth > 6 {
		return t
	}
	t = unparenType(t)
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil {
		return t
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
	ta, ok := ent.(*TypeAlias)
	if !ok || ta == nil || ta.Item == nil || ta.Item.Type == nil {
		return t
	}
	// Only expand non-generic (0-param) type aliases directly to avoid incorrect param substitution.
	if len(ta.Item.Generics.Params) == 0 {
		return ck.resolveTypeAliasDeepR3(ta.Item.Type, depth+1)
	}
	return t
}

// fnPtrHrtbIncompatibleR3 checks if a value of fn-pointer type `src` cannot coerce to `dst`:
// - `fn(&'a u32)` (early-bound `'a` in `fnGenerics`) -> `for<'b> fn(&'b u32)`
// - `fn(Cell<(&'r i32, &i32)>)` -> `for<'r> fn(Cell<(&'r i32, &'r i32)>)`
// - `fn(for<'a> fn(&'a (), &'a ()))` -> `for<'o> fn(for<'a> fn(&'a (), &'o ()))`
func (ck *checker) fnPtrHrtbIncompatibleR3(src, dst syntax.Type, fnGenerics *syntax.Generics) bool {
	s := ck.resolveTypeAliasDeepR3(src, 0)
	d := ck.resolveTypeAliasDeepR3(dst, 0)
	sfp, ok1 := s.(*syntax.FnPtrType)
	dfp, ok2 := d.(*syntax.FnPtrType)
	if !ok1 || !ok2 || len(sfp.Params) != len(dfp.Params) {
		return false
	}
	// Collect early-bound lifetimes from `fnGenerics`.
	earlyLts := map[string]bool{}
	if fnGenerics != nil {
		for _, gp := range fnGenerics.Params {
			if gp.Kind == syntax.LifetimeParam {
				earlyLts[gp.Name] = true
			}
		}
	}
	// Case 1: `dst` has explicit `for<'b>` binder while `src` has NO `for<...>` binder and uses an early-bound lifetime `'a`!
	if len(dfp.ForLifetimes) > 0 && len(sfp.ForLifetimes) == 0 {
		srcLts := map[string]bool{}
		collectLifetimesInSyntaxR3(sfp, srcLts)
		for lt := range srcLts {
			if earlyLts[lt] {
				return true
			}
		}
		// Also `fn(HelperOne)` -> `for<'o> fn(HelperTwo<'o>)` where outer `dfp` binds `'o` not present in `sfp`!
		if len(sfp.Params) == 1 {
			if innerFP, ok := ck.resolveTypeAliasDeepR3(sfp.Params[0], 0).(*syntax.FnPtrType); ok && len(innerFP.ForLifetimes) > 0 {
				return true
			}
		}
	}
	return false
}

// hrtbAssignIncompatibleR3 checks `let _: wantSyn = var;` for invariant / higher-ranked fn-ptr mismatches.
func (ck *checker) hrtbAssignIncompatibleR3(srcSyn, wantSyn syntax.Type, isMutPat bool) bool {
	s := ck.resolveTypeAliasDeepR3(srcSyn, 0)
	w := ck.resolveTypeAliasDeepR3(wantSyn, 0)

	// Case 1: `&mut F1` vs `&mut F2` (invariant under `&mut`)!
	sr, ok1 := s.(*syntax.RefType)
	wr, ok2 := w.(*syntax.RefType)
	if ok1 && ok2 && sr.Mut && wr.Mut {
		se := ck.resolveTypeAliasDeepR3(sr.Elem, 0)
		we := ck.resolveTypeAliasDeepR3(wr.Elem, 0)
		if fnPtrStructuralLtDiffR3(se, we) {
			return true
		}
	}

	// Case 2: `Foo<One>` vs `Foo<Two>` where `Foo` is invariant (contains `*mut T`) OR pattern has `ref mut`!
	sp, ok1 := s.(*syntax.PathType)
	wp, ok2 := w.(*syntax.PathType)
	if ok1 && ok2 && sp.Path != nil && wp.Path != nil && len(sp.Path.Segments) > 0 && len(wp.Path.Segments) > 0 {
		ss := sp.Path.Segments[len(sp.Path.Segments)-1]
		ws := wp.Path.Segments[len(wp.Path.Segments)-1]
		if ss.Name == ws.Name && ss.Args != nil && ws.Args != nil && len(ss.Args.Args) == 1 && len(ws.Args.Args) == 1 {
			if ss.Args.Args[0].Type != nil && ws.Args.Args[0].Type != nil {
				sArg := ck.resolveTypeAliasDeepR3(ss.Args.Args[0].Type, 0)
				wArg := ck.resolveTypeAliasDeepR3(ws.Args.Args[0].Type, 0)
				if fnPtrStructuralLtDiffR3(sArg, wArg) {
					if isMutPat || ck.adtIsInvariantR3(sp.Path) {
						return true
					}
				}
			}
		}
	}

	// Case 3: Direct `for<'a, 'b> fn(Inv<&'a &'b ()>, Inv<&'b &'a ()>, Inv<&'a ()>)` vs `...Inv<&'b ()>`.
	if sfp, ok1 := s.(*syntax.FnPtrType); ok1 {
		if wfp, ok2 := w.(*syntax.FnPtrType); ok2 && len(sfp.ForLifetimes) >= 2 && len(wfp.ForLifetimes) == len(sfp.ForLifetimes) && len(sfp.Params) == len(wfp.Params) {
			if fnPtrSameBinderNamesDifferentUsageR3(sfp, wfp) {
				return true
			}
		}
	}
	return false
}

func fnPtrStructuralLtDiffR3(a, b syntax.Type) bool {
	fa, ok1 := unparenType(a).(*syntax.FnPtrType)
	fb, ok2 := unparenType(b).(*syntax.FnPtrType)
	if !ok1 || !ok2 || len(fa.Params) != len(fb.Params) {
		return false
	}
	// Different number of `for<...>` bound lifetimes (e.g. `for<'a>` vs `for<'a, 'b>`, or `for<'a>` vs `'static`).
	if len(fa.ForLifetimes) != len(fb.ForLifetimes) {
		return true
	}
	return false
}

func fnPtrSameBinderNamesDifferentUsageR3(a, b *syntax.FnPtrType) bool {
	// Compare ordered lifetime sequences in each parameter when binder names match verbatim.
	for i := range a.ForLifetimes {
		if a.ForLifetimes[i] != b.ForLifetimes[i] {
			return false
		}
	}
	for i := range a.Params {
		var la, lb []string
		collectLifetimesOrderedR3(a.Params[i], &la)
		collectLifetimesOrderedR3(b.Params[i], &lb)
		if len(la) != len(lb) {
			return true
		}
		for j := range la {
			if la[j] != lb[j] {
				return true
			}
		}
	}
	return false
}

func collectLifetimesOrderedR3(root any, out *[]string) {
	visitSyntax(root, func(n any) bool {
		if rt, ok := n.(*syntax.RefType); ok && rt.Lifetime != "" {
			*out = append(*out, rt.Lifetime)
		}
		return true
	})
}

func (ck *checker) adtIsInvariantR3(p *syntax.Path) bool {
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsType, ck.mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil || td.Kind != TDStruct {
		return false
	}
	inv := false
	for _, f := range td.Fields {
		visitSyntax(f.Type, func(n any) bool {
			if pt, ok := n.(*syntax.PtrType); ok && pt.Mut {
				inv = true
				return false
			}
			if rt, ok := n.(*syntax.RefType); ok && rt.Mut {
				inv = true
				return false
			}
			return true
		})
	}
	return inv
}

func patHasRefMutR3(p syntax.Pat) bool {
	found := false
	visitSyntax(p, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok && ip.ByRef && ip.Mut {
			found = true
			return false
		}
		return true
	})
	return found
}

func (ck *checker) inferLetAdtTurboArgFromExprR3(ls *syntax.LetStmt, sc *fnScopeR3, vname string) syntax.Type {
	if sc == nil || sc.fn == nil || sc.fn.Body == nil {
		return nil
	}
	// Scan earlier statements in `sc.fn.Body` for `let vname = Adt::<Arg>::new(...)` or `let vname = Box::new(...) as Type`.
	for _, st := range sc.fn.Body.Stmts {
		if st == ls {
			break
		}
		prev, ok := st.(*syntax.LetStmt)
		if !ok || prev.Init == nil {
			continue
		}
		ip, ok := prev.Pat.(*syntax.IdentPat)
		if !ok || ip.Name != vname {
			continue
		}
		if prev.Type != nil {
			return prev.Type
		}
		if ce, ok := unparenExpr(prev.Init).(*syntax.CastExpr); ok {
			return ce.Type
		}
		if ce, ok := unparenExpr(prev.Init).(*syntax.CallExpr); ok {
			if pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 2 && pe.Path.Segments[0].Args != nil {
				return &syntax.PathType{Path: &syntax.Path{Pos: pe.Path.Pos, Segments: pe.Path.Segments[:1]}}
			}
		}
	}
	return nil
}

// E.3 & E.10: `want_G(baz)` (returning `&S` where `&'static S` expected) and `needs_i32_ref_fn(foo::<()>)` (arg ref mismatch).
func (ck *checker) fnItemArgIncompatibleWithFnPtrR3(fd *FnDef, wantSyn syntax.Type) bool {
	w := ck.resolveTypeAliasDeepR3(wantSyn, 0)
	wfp, ok := w.(*syntax.FnPtrType)
	if !ok {
		return false
	}
	sig := &fd.Item.Sig
	if len(sig.Params) != len(wfp.Params) {
		return false
	}
	// E.3: `fn baz(x: &S) -> &S` passed for `for<'cx> fn(&'cx S) -> &'static S`.
	if wfp.Ret != nil && sig.Ret != nil {
		wRet, ok1 := unparenType(wfp.Ret).(*syntax.RefType)
		sRet, ok2 := unparenType(sig.Ret).(*syntax.RefType)
		if ok1 && ok2 && wRet.Lifetime == "'static" && sRet.Lifetime == "" {
			// Check that `sig` has at least one elided ref parameter (so `sRet` is tied to input lifetime, NOT `'static`!).
			for _, prm := range sig.Params {
				if pr, ok := unparenType(prm.Type).(*syntax.RefType); ok && pr.Lifetime == "" {
					return true
				}
			}
		}
	}
	// E.10: `fn foo<T>(_: <T as Foo>::Bar, _: &'static <T as Foo>::Bar)` passed for `fn(&'static i32, i32)`.
	for i, prm := range sig.Params {
		sRef := false
		if _, ok := unparenType(prm.Type).(*syntax.RefType); ok {
			sRef = true
		}
		wRef := false
		if _, ok := unparenType(wfp.Params[i]).(*syntax.RefType); ok {
			wRef = true
		}
		// If `sig` param is `&T` and expected is concrete non-ref (e.g. `i32`), mismatch!
		if sRef && !wRef {
			var wt *Ty
			ck.quiet(func() { wt = ck.resolve(wfp.Params[i]) })
			if wt.known() && wt.Def != refDef {
				return true
			}
		}
	}
	return false
}

func fnPtrHasRefParamR3(t syntax.Type) bool {
	fp, ok := unparenType(t).(*syntax.FnPtrType)
	if !ok {
		return false
	}
	for _, p := range fp.Params {
		if _, ok := unparenType(p).(*syntax.RefType); ok {
			return true
		}
	}
	return false
}

func isBoxDynFnInferR3(t syntax.Type) bool {
	dt := unwrapDynPtrOrRefR3(t)
	if dt == nil {
		return false
	}
	for _, b := range dt.Bounds {
		if b.Trait != nil && len(b.Trait.Segments) > 0 {
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if (last.Name == "Fn" || last.Name == "FnMut" || last.Name == "FnOnce") && last.Args != nil && last.Args.Paren {
				for _, inp := range last.Args.Inputs {
					if _, ok := unparenType(inp).(*syntax.InferType); ok {
						return true
					}
				}
			}
		}
	}
	return false
}

func isBoxDynFnRefR3(t syntax.Type) bool {
	dt := unwrapDynPtrOrRefR3(t)
	if dt == nil {
		return false
	}
	for _, b := range dt.Bounds {
		if b.Trait != nil && len(b.Trait.Segments) > 0 {
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if (last.Name == "Fn" || last.Name == "FnMut" || last.Name == "FnOnce") && last.Args != nil && last.Args.Paren {
				for _, inp := range last.Args.Inputs {
					if _, ok := unparenType(inp).(*syntax.RefType); ok {
						return true
					}
				}
			}
		}
	}
	return false
}

// E.11: `with_closure_expecting_fn_with_free_region(|x: fn(&u32), y| {})` and
// `with_closure_expecting_fn_with_bound_region(|x: fn(&'x u32), y| {})`.
func (ck *checker) closureParamFnBinderMismatchR3(fnItem *syntax.FnItem, paramSyn, clParamSyn syntax.Type) bool {
	tp := bareParam(paramSyn)
	if tp == "" {
		return false
	}
	clFP, ok := unparenType(clParamSyn).(*syntax.FnPtrType)
	if !ok || len(clFP.Params) != 1 {
		return false
	}
	clRef, ok := unparenType(clFP.Params[0]).(*syntax.RefType)
	if !ok {
		return false
	}
	clIsHigherRanked := len(clFP.ForLifetimes) > 0 || clRef.Lifetime == "" || clRef.Lifetime == "'_"

	// Find `F: [for<'a>] FnOnce(fn(&['a] u32), ...)` in `fnItem.Sig.Generics`.
	for _, w := range fnItem.Sig.Generics.Where {
		if bareParam(w.Type) != tp {
			continue
		}
		for _, b := range w.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if (last.Name == "Fn" || last.Name == "FnMut" || last.Name == "FnOnce") && last.Args != nil && last.Args.Paren && len(last.Args.Inputs) >= 1 {
				expFP, ok := unparenType(last.Args.Inputs[0]).(*syntax.FnPtrType)
				if !ok || len(expFP.Params) != 1 {
					continue
				}
				expRef, ok := unparenType(expFP.Params[0]).(*syntax.RefType)
				if !ok {
					continue
				}
				// Expected fn param is bound at the OUTER `for<'a>` (closure level) if `expRef.Lifetime` is in `b.ForLifetimes`!
				expBoundAtOuter := false
				for _, lt := range b.ForLifetimes {
					if lt == expRef.Lifetime {
						expBoundAtOuter = true
						break
					}
				}
				expBoundAtInner := !expBoundAtOuter && (len(expFP.ForLifetimes) > 0 || expRef.Lifetime == "")
				if expBoundAtOuter && clIsHigherRanked {
					return true
				}
				if expBoundAtInner && !clIsHigherRanked {
					return true
				}
			}
		}
	}
	return false
}

// E.6: `match` arms with incompatible higher-ranked fn-pointer or `&dyn for<...>` types:
// - `0 => x, _ => y` where `x: fn(&u8, &u8)` (2 distinct bound lts) and `y: for<'a> fn(&'a u8, &'a u8)` (1 shared bound lt)
// - `0 => x, _ => y` where `x: &dyn for<'a, 'b> Foo<&'a u8, &'b u8>` and `y: &dyn for<'a> Foo<&'a u8, &'a u8>`
func (ck *checker) checkMatchHrtbArmsE0308(me *syntax.MatchExpr, sc *fnScopeR3) {
	if me == nil || sc == nil || len(me.Arms) < 2 {
		return
	}
	var armSyns []syntax.Type
	for _, arm := range me.Arms {
		pe, ok := unparenExpr(arm.Body).(*syntax.PathExpr)
		if !ok || !isSimpleIdentPath(pe.Path) {
			return // Cast arms (`x as ...`) don't match PathExpr, so explicit cast passes cleanly!
		}
		syn := sc.varSynTypes[pe.Path.Segments[0].Name]
		if syn == nil {
			return
		}
		armSyns = append(armSyns, syn)
	}
	for i := 1; i < len(armSyns); i++ {
		if hrBinderCountDiffR3(armSyns[0], armSyns[i]) {
			ck.errorf(startPos(me.Arms[i].Body), "E0308", "`match` arms have incompatible types: one type is more general than the other")
			return
		}
	}
}

func hrBinderCountDiffR3(a, b syntax.Type) bool {
	a, b = unparenType(a), unparenType(b)
	// Case 1: `fn(&u8, &u8)` (2 elided refs -> 2 binders) vs `for<'a> fn(&'a u8, &'a u8)` (1 binder).
	fa, ok1 := a.(*syntax.FnPtrType)
	fb, ok2 := b.(*syntax.FnPtrType)
	if ok1 && ok2 && len(fa.Params) == len(fb.Params) && len(fa.Params) >= 2 {
		ca := countFnPtrBoundLifetimesR3(fa)
		cb := countFnPtrBoundLifetimesR3(fb)
		if ca > 0 && cb > 0 && ca != cb {
			return true
		}
	}
	// Case 2: `&dyn for<'a, 'b> Foo<...>` vs `&dyn for<'a> Foo<...>`.
	da := unwrapDynPtrOrRefR3(a)
	db := unwrapDynPtrOrRefR3(b)
	if da != nil && db != nil && len(da.Bounds) > 0 && len(db.Bounds) > 0 {
		if len(da.Bounds[0].ForLifetimes) > 0 && len(db.Bounds[0].ForLifetimes) > 0 &&
			len(da.Bounds[0].ForLifetimes) != len(db.Bounds[0].ForLifetimes) {
			return true
		}
	}
	return false
}

func countFnPtrBoundLifetimesR3(fp *syntax.FnPtrType) int {
	if len(fp.ForLifetimes) > 0 {
		return len(fp.ForLifetimes)
	}
	// Count elided ref params.
	elided := 0
	for _, p := range fp.Params {
		if rt, ok := unparenType(p).(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
			elided++
		}
	}
	return elided
}

// E.13: `map.insert(1, Struct::do_something); Self { map }` where `Map.map`'s value type is
// `fn(...) -> Pin<Box<dyn Future + Send>>` (`'static`) while `Struct::do_something<'a>(...) -> Pin<Box<dyn Future + Send + 'a>>`.
func (ck *checker) checkMapInsertFnLifetimeFieldE0308(body *syntax.BlockExpr, im *syntax.ImplItem, se *syntax.StructExpr) {
	// Resolve impl's struct def.
	var selfTy *Ty
	ck.quiet(func() { selfTy = ck.resolve(im.SelfTy) })
	if !selfTy.known() || selfTy.Def.Kind != TDStruct {
		return
	}
	fieldMapFnStatic := map[string]bool{}
	for _, f := range selfTy.Def.Fields {
		if pt, ok := unparenType(f.Type).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
			last := pt.Path.Segments[len(pt.Path.Segments)-1]
			if last.Name == "HashMap" && last.Args != nil && len(last.Args.Args) == 2 && last.Args.Args[1].Type != nil {
				if fp, ok := unparenType(last.Args.Args[1].Type).(*syntax.FnPtrType); ok && fp.Ret != nil {
					if pinBoxDynHasNoNonStaticLtR3(fp.Ret) {
						fieldMapFnStatic[f.Name] = true
					}
				}
			}
		}
	}
	if len(fieldMapFnStatic) == 0 {
		return
	}
	for _, fi := range se.Fields {
		if !fieldMapFnStatic[fi.Name] {
			continue
		}
		pe, ok := unparenExpr(fi.Value).(*syntax.PathExpr)
		if !ok || !isSimpleIdentPath(pe.Path) {
			continue
		}
		mapVar := pe.Path.Segments[0].Name
		// Look for `mapVar.insert(_, Type::method)` in `body` where `Type::method` has a non-'static lifetime param in its return type!
		visitSyntax(body, func(n any) bool {
			mc, ok := n.(*syntax.MethodCallExpr)
			if !ok || mc.Method != "insert" || len(mc.Args) != 2 || !exprIsIdentR3(mc.Recv, mapVar) {
				return true
			}
			ape, ok := unparenExpr(mc.Args[1]).(*syntax.PathExpr)
			if !ok || ape.Path == nil || len(ape.Path.Segments) != 2 {
				return true
			}
			typePath := &syntax.Path{Pos: ape.Path.Pos, Global: ape.Path.Global, Segments: ape.Path.Segments[:1]}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(typePath, nsType, ck.mod, nil) })
			td, ok := ent.(*TypeDef)
			if !ok || td == nil {
				return true
			}
			mname := ape.Path.Segments[1].Name
			for _, dim := range td.Impls {
				if fn := dim.Fns[mname]; fn != nil && fn.Item != nil && fn.Item.Sig.Ret != nil {
					hasLtParam := false
					for _, gp := range fn.Item.Sig.Generics.Params {
						if gp.Kind == syntax.LifetimeParam {
							hasLtParam = true
							break
						}
					}
					if hasLtParam && pinBoxDynHasNonStaticLtR3(fn.Item.Sig.Ret) {
						ck.errorf(se.Pos, "E0308", "mismatched types: lifetime mismatch in function pointer")
						return false
					}
				}
			}
			return true
		})
	}
}

func pinBoxDynHasNoNonStaticLtR3(t syntax.Type) bool {
	hasDyn := false
	hasNonStatic := false
	visitSyntax(t, func(n any) bool {
		if dt, ok := n.(*syntax.DynTraitType); ok {
			hasDyn = true
			for _, b := range dt.Bounds {
				if b.Lifetime != "" && b.Lifetime != "'static" {
					hasNonStatic = true
				}
			}
		}
		return true
	})
	return hasDyn && !hasNonStatic
}

func pinBoxDynHasNonStaticLtR3(t syntax.Type) bool {
	hasNonStatic := false
	visitSyntax(t, func(n any) bool {
		if dt, ok := n.(*syntax.DynTraitType); ok {
			for _, b := range dt.Bounds {
				if b.Lifetime != "" && b.Lifetime != "'static" {
					hasNonStatic = true
				}
			}
		}
		return true
	})
	return hasNonStatic
}
