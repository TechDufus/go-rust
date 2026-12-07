package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Wave 7 Round 3 extra static checks for traits, impls, generics, lifetimes,
// and trait bounds.
func (ck *checker) checkTraitsRound3Extra(f *syntax.File) {
	if f == nil {
		return
	}
	// Batch 1 & 2: item, generic, inherent/Drop impl, associated const, dyn default,
	// qualified-path associated item, placeholder, disallowed generic args,
	// E0726, E0195, E0657, E0582, E0212, E0228, E0477.
	ck.r3WalkModuleItems(f.Items, ck.mod, false, nil, nil)
	if len(ck.expandedItems) > 0 {
		ck.r3CheckExpandedPlaceholdersE0121(ck.expandedItems)
	}
	// Batch 3: E0311, E0310, E0271, E0275.
	ck.r3CheckBatch3(f)
	// Batch 4A & 4B: high-precision E0277 rules.
	ck.r3CheckBatch4A(f)
	ck.r3CheckBatch4B(f)
}

// r3WalkModuleItems recursively walks items while tracking the current *Module,
// whether we are inside an impl/trait body (inAssoc), enclosing generics stack,
// and local macro_rules! definitions.
func (ck *checker) r3WalkModuleItems(items []syntax.Item, mod *Module, inAssoc bool, outerLocalMacros map[string]*syntax.MacroRulesItem, outerGenerics []*syntax.Generics) {
	savedMod := ck.mod
	ck.mod = mod
	defer func() { ck.mod = savedMod }()

	// Collect local macro_rules! in this scope so type macros inside fn bodies can expand.
	localMacros := outerLocalMacros
	copiedMacros := false
	for _, it := range items {
		if mr, ok := it.(*syntax.MacroRulesItem); ok && ck.in.cfgAttrs(mr.Attrs) {
			if !copiedMacros {
				cp := make(map[string]*syntax.MacroRulesItem, len(outerLocalMacros)+2)
				for k, v := range outerLocalMacros {
					cp[k] = v
				}
				localMacros = cp
				copiedMacros = true
			}
			localMacros[mr.Name] = mr
		}
	}

	for _, it := range items {
		if it == nil || !ck.in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		// Check qualified paths (E0576), E0109, E0393, E0657, E0582, E0212, E0228 inside item.
		itemGens := outerGenerics
		if g := r3ItemGenerics(it); g != nil {
			itemGens = append(append([]*syntax.Generics(nil), outerGenerics...), g)
		}
		ck.r3CheckItemCommon(it, mod, inAssoc, localMacros, itemGens)

		switch it := it.(type) {
		case *syntax.ModItem:
			if it.Inline {
				childMod := mod
				if mod != nil {
					if cm, ok := mod.Types[it.Name].(*Module); ok {
						childMod = cm
					}
				}
				ck.r3WalkModuleItems(it.Items, childMod, false, localMacros, nil)
			}
		case *syntax.TypeAliasItem:
			if !inAssoc {
				ck.r3CheckUnusedTypeAliasParamsE0091(it, localMacros)
			}
			ck.r3CheckForwardGenericDefaultsE0128(&it.Generics)
			ck.r3CheckGenericsPlaceholdersE0121("type aliases", &it.Generics, localMacros)
			ck.r3CheckMacroPlaceholderTypeE0121("type aliases", it.Type, localMacros)
		case *syntax.StructItem:
			ck.r3CheckForwardGenericDefaultsE0128(&it.Generics)
			ck.r3CheckDeriveShadowE0109(it.Name, it.Attrs, &it.Generics)
			ck.r3CheckGenericsPlaceholdersE0121("structs", &it.Generics, localMacros)
			for _, f := range it.Fields {
				if ck.in.cfgAttrs(f.Attrs) {
					ck.r3CheckMacroPlaceholderTypeE0121("structs", f.Type, localMacros)
				}
			}
		case *syntax.EnumItem:
			ck.r3CheckForwardGenericDefaultsE0128(&it.Generics)
			ck.r3CheckDeriveShadowE0109(it.Name, it.Attrs, &it.Generics)
			ck.r3CheckGenericsPlaceholdersE0121("enums", &it.Generics, localMacros)
			for _, v := range it.Variants {
				if !ck.in.cfgAttrs(v.Attrs) {
					continue
				}
				for _, f := range v.Fields {
					if ck.in.cfgAttrs(f.Attrs) {
						ck.r3CheckMacroPlaceholderTypeE0121("variants", f.Type, localMacros)
					}
				}
			}
		case *syntax.TraitItem:
			ck.r3CheckForwardGenericDefaultsE0128(&it.Generics)
			ck.r3CheckGenericsPlaceholdersE0121("traits", &it.Generics, localMacros)
			ck.r3CheckBoundsPlaceholdersE0121("traits", it.Supertraits, localMacros)
			ck.r3WalkModuleItems(it.Items, mod, true, localMacros, itemGens)
		case *syntax.ImplItem:
			ck.r3CheckGenericsPlaceholdersE0121("implementations", &it.Generics, localMacros)
			if it.Trait != nil {
				ck.r3CheckPathPlaceholdersE0121("implementations", it.Trait, localMacros)
			}
			ck.r3CheckMacroPlaceholderTypeE0121("implementations", it.SelfTy, localMacros)
			ck.r3CheckImplElidedLifetimeE0726(it, mod)
			if it.Trait == nil {
				ck.r3CheckInherentImplE0116AndE0118(it)
			} else {
				ck.r3CheckDropImplE0120(it)
				ck.r3CheckAssocConstTypeE0326(it)
				ck.r3CheckMethodLifetimesE0195(it)
				ck.r3CheckAssocTypeOutlivesE0477(it)
			}
			ck.r3WalkModuleItems(it.Items, mod, true, localMacros, itemGens)
		case *syntax.FnItem:
			ck.r3CheckGenericsPlaceholdersE0121("functions", &it.Sig.Generics, localMacros)
			if it.Sig.SelfParam != nil {
				ck.r3CheckMacroPlaceholderTypeE0121("functions", it.Sig.SelfParam.Type, localMacros)
			}
			for _, p := range it.Sig.Params {
				ck.r3CheckMacroPlaceholderTypeE0121("functions", p.Type, localMacros)
			}
			ck.r3CheckMacroPlaceholderTypeE0121("functions", it.Sig.Ret, localMacros)
			if it.Sig.Async {
				ck.r3CheckAsyncFnElidedLifetimeE0726(it, mod)
			}
			if it.Body != nil {
				ck.r3WalkBlockItems(it.Body, mod, localMacros)
			}
		case *syntax.ConstItem:
			if it.Type == nil && it.Pos.Line > 0 {
				ck.errorf(it.Pos, "E0121", "missing type for item")
			}
			ck.r3CheckGenericsPlaceholdersE0121("constants", &it.Generics, localMacros)
			ck.r3CheckMacroPlaceholderTypeE0121("constants", it.Type, localMacros)
			if it.Value != nil {
				ck.r3WalkExprBlocks(it.Value, mod, localMacros)
			}
		case *syntax.StaticItem:
			if it.Type == nil && it.Pos.Line > 0 {
				ck.errorf(it.Pos, "E0121", "missing type for item")
			}
			ck.r3CheckMacroPlaceholderTypeE0121("statics", it.Type, localMacros)
			if it.Value != nil {
				ck.r3WalkExprBlocks(it.Value, mod, localMacros)
			}
		case *syntax.ExternBlockItem:
			for _, sub := range it.Items {
				if !ck.in.cfgAttrs(itemAttrs(sub)) {
					continue
				}
				switch s := sub.(type) {
				case *syntax.StaticItem:
					ck.placeholderErr("statics", s.Type)
					ck.r3CheckMacroPlaceholderTypeE0121("statics", s.Type, localMacros)
				case *syntax.FnItem:
					ck.fnPlaceholders(&s.Sig, false, false)
					ck.r3CheckGenericsPlaceholdersE0121("functions", &s.Sig.Generics, localMacros)
				}
			}
		}
	}
}

func (ck *checker) r3WalkBlockItems(b *syntax.BlockExpr, mod *Module, outerLocalMacros map[string]*syntax.MacroRulesItem) {
	if b == nil {
		return
	}
	var blockItems []syntax.Item
	for _, st := range b.Stmts {
		if is, ok := st.(*syntax.ItemStmt); ok && is.Item != nil {
			blockItems = append(blockItems, is.Item)
		}
	}
	if len(blockItems) > 0 {
		ck.r3WalkModuleItems(blockItems, mod, false, outerLocalMacros, nil)
	}
	// Also walk nested blocks inside expressions/statements.
	for _, st := range b.Stmts {
		switch s := st.(type) {
		case *syntax.LetStmt:
			ck.r3WalkExprBlocks(s.Init, mod, outerLocalMacros)
			ck.r3WalkExprBlocks(s.Else, mod, outerLocalMacros)
		case *syntax.ExprStmt:
			ck.r3WalkExprBlocks(s.Expr, mod, outerLocalMacros)
		}
	}
}

func (ck *checker) r3WalkExprBlocks(e syntax.Expr, mod *Module, outerLocalMacros map[string]*syntax.MacroRulesItem) {
	if e == nil {
		return
	}
	switch e := e.(type) {
	case *syntax.BlockExpr:
		ck.r3WalkBlockItems(e, mod, outerLocalMacros)
	case *syntax.IfExpr:
		ck.r3WalkExprBlocks(e.Cond, mod, outerLocalMacros)
		ck.r3WalkBlockItems(e.Then, mod, outerLocalMacros)
		ck.r3WalkExprBlocks(e.Else, mod, outerLocalMacros)
	case *syntax.WhileExpr:
		ck.r3WalkExprBlocks(e.Cond, mod, outerLocalMacros)
		ck.r3WalkBlockItems(e.Body, mod, outerLocalMacros)
	case *syntax.LoopExpr:
		ck.r3WalkBlockItems(e.Body, mod, outerLocalMacros)
	case *syntax.ForExpr:
		ck.r3WalkExprBlocks(e.Iter, mod, outerLocalMacros)
		ck.r3WalkBlockItems(e.Body, mod, outerLocalMacros)
	case *syntax.MatchExpr:
		ck.r3WalkExprBlocks(e.X, mod, outerLocalMacros)
		for _, a := range e.Arms {
			ck.r3WalkExprBlocks(a.Guard, mod, outerLocalMacros)
			ck.r3WalkExprBlocks(a.Body, mod, outerLocalMacros)
		}
	case *syntax.ClosureExpr:
		ck.r3WalkExprBlocks(e.Body, mod, outerLocalMacros)
	case *syntax.CallExpr:
		ck.r3WalkExprBlocks(e.Fn, mod, outerLocalMacros)
		for _, a := range e.Args {
			ck.r3WalkExprBlocks(a, mod, outerLocalMacros)
		}
	case *syntax.MethodCallExpr:
		ck.r3WalkExprBlocks(e.Recv, mod, outerLocalMacros)
		for _, a := range e.Args {
			ck.r3WalkExprBlocks(a, mod, outerLocalMacros)
		}
	case *syntax.ParenExpr:
		ck.r3WalkExprBlocks(e.X, mod, outerLocalMacros)
	case *syntax.RefExpr:
		ck.r3WalkExprBlocks(e.X, mod, outerLocalMacros)
	case *syntax.UnaryExpr:
		ck.r3WalkExprBlocks(e.X, mod, outerLocalMacros)
	case *syntax.BinaryExpr:
		ck.r3WalkExprBlocks(e.L, mod, outerLocalMacros)
		ck.r3WalkExprBlocks(e.R, mod, outerLocalMacros)
	case *syntax.AssignExpr:
		ck.r3WalkExprBlocks(e.L, mod, outerLocalMacros)
		ck.r3WalkExprBlocks(e.R, mod, outerLocalMacros)
	case *syntax.ReturnExpr:
		ck.r3WalkExprBlocks(e.X, mod, outerLocalMacros)
	case *syntax.BreakExpr:
		ck.r3WalkExprBlocks(e.X, mod, outerLocalMacros)
	case *syntax.TupleExpr:
		for _, el := range e.Elems {
			ck.r3WalkExprBlocks(el, mod, outerLocalMacros)
		}
	case *syntax.ArrayExpr:
		for _, el := range e.Elems {
			ck.r3WalkExprBlocks(el, mod, outerLocalMacros)
		}
	case *syntax.StructExpr:
		for _, f := range e.Fields {
			ck.r3WalkExprBlocks(f.Value, mod, outerLocalMacros)
		}
		ck.r3WalkExprBlocks(e.Base, mod, outerLocalMacros)
	case *syntax.CastExpr:
		ck.r3WalkExprBlocks(e.X, mod, outerLocalMacros)
	case *syntax.TryExpr:
		ck.r3WalkExprBlocks(e.X, mod, outerLocalMacros)
	case *syntax.AwaitExpr:
		ck.r3WalkExprBlocks(e.X, mod, outerLocalMacros)
	case *syntax.FieldExpr:
		ck.r3WalkExprBlocks(e.X, mod, outerLocalMacros)
	case *syntax.IndexExpr:
		ck.r3WalkExprBlocks(e.X, mod, outerLocalMacros)
		ck.r3WalkExprBlocks(e.Index, mod, outerLocalMacros)
	}
}

// ---------------------------------------------------------------------------
// Common item walk: E0576, E0393, E0109 (global module args, Self::<..>, alias::Variant::<..>)

func (ck *checker) r3CheckItemCommon(it syntax.Item, mod *Module, inAssoc bool, localMacros map[string]*syntax.MacroRulesItem, gens []*syntax.Generics) {
	// Avoid double-visiting child items of ModItem/ImplItem/TraitItem/FnItem bodies;
	// walk only the immediate item, skipping nested ModItem/ItemStmt/TraitItem/ImplItem sub-items.
	inSelfScope := inAssoc
	if _, ok := it.(*syntax.ImplItem); ok {
		inSelfScope = true
	}
	if _, ok := it.(*syntax.TraitItem); ok {
		inSelfScope = true
	}

	// Check E0582 on generics/where/supertraits of this item.
	if g := r3ItemGenerics(it); g != nil {
		ck.r3CheckGenericsE0582(g, mod)
	}
	if ti, ok := it.(*syntax.TraitItem); ok {
		ck.r3CheckBoundsE0582(ti.Supertraits, nil, mod)
	}

	// Signature-only checks (E0212, E0228): stop at BlockExpr / const/static Value bodies,
	// because inside function bodies Rust infers trait-object and HRTB projection lifetimes.
	visitSyntax(it, func(n any) bool {
		if n != it {
			switch n.(type) {
			case *syntax.ModItem, *syntax.ItemStmt, *syntax.TraitItem, *syntax.ImplItem, *syntax.BlockExpr:
				return false
			}
			if _, isIt := n.(syntax.Item); isIt {
				return false
			}
		}
		switch n := n.(type) {
		case *syntax.DynTraitType:
			ck.r3CheckBoundsAssocDynE0228(n.Bounds, mod)
		case *syntax.ImplTraitType:
			ck.r3CheckBoundsAssocDynE0228(n.Bounds, mod)
		case *syntax.PathType:
			ck.r3CheckPathTypeE0212AndE0228(n, mod, gens)
		}
		return true
	})

	visitSyntax(it, func(n any) bool {
		if n != it {
			switch n.(type) {
			case *syntax.ModItem, *syntax.ItemStmt, *syntax.TraitItem, *syntax.ImplItem:
				return false
			}
			// For ImplItem/TraitItem, its own Items slice will be visited via r3WalkModuleItems.
			if _, isIt := n.(syntax.Item); isIt {
				return false
			}
		}
		switch n := n.(type) {
		case *syntax.DynTraitType:
			ck.r3CheckDynDefaultSelfE0393(n, mod)
			ck.r3CheckBoundsE0582WithSelf(n.Bounds, nil, nil, true, mod)
			ck.r3CheckDynOrImplTraitHRTBE0657(n.Bounds, nil)
		case *syntax.ImplTraitType:
			ck.r3CheckBoundsE0582WithSelf(n.Bounds, nil, nil, false, mod)
			ck.r3CheckDynOrImplTraitHRTBE0657(n.Bounds, nil)
		case *syntax.Path:
			ck.r3CheckQPathAssocNotFoundE0576(n, mod)
			ck.r3CheckGlobalModuleArgsE0109(n, mod)
		case *syntax.StructExpr:
			if inSelfScope {
				ck.r3CheckSelfPathArgsE0109(n.Path)
			}
			ck.r3CheckAliasVariantArgsE0109(n.Path, mod)
		case *syntax.StructPat:
			if inSelfScope {
				ck.r3CheckSelfPathArgsE0109(n.Path)
			}
			ck.r3CheckAliasVariantArgsE0109(n.Path, mod)
		case *syntax.PathExpr:
			if inSelfScope {
				ck.r3CheckSelfPathArgsE0109(n.Path)
			}
			ck.r3CheckAliasVariantArgsE0109(n.Path, mod)
		case *syntax.PathPat:
			ck.r3CheckAliasVariantArgsE0109(n.Path, mod)
		case *syntax.TupleStructPat:
			ck.r3CheckAliasVariantArgsE0109(n.Path, mod)
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// E0091: unused type parameter in a free type alias

func (ck *checker) r3CheckUnusedTypeAliasParamsE0091(it *syntax.TypeAliasItem, localMacros map[string]*syntax.MacroRulesItem) {
	if it == nil || it.Type == nil || len(it.Generics.Params) == 0 {
		return
	}
	var tyParams []syntax.GenericParam
	for _, p := range it.Generics.Params {
		if p.Kind == syntax.TypeParam && p.Name != "" {
			tyParams = append(tyParams, p)
		}
	}
	if len(tyParams) == 0 {
		return
	}
	used := map[string]bool{}
	hasUnexpandedMacro := false
	var walkTy func(t syntax.Type)
	walkTy = func(t syntax.Type) {
		if t == nil {
			return
		}
		visitSyntax(t, func(n any) bool {
			switch n := n.(type) {
			case *syntax.MacroType:
				if exp := ck.r3ExpandTypeMacro(n.Mac, localMacros); exp != nil {
					walkTy(exp)
				} else {
					hasUnexpandedMacro = true
				}
				return false
			case *syntax.MacroExpr:
				hasUnexpandedMacro = true
				return false
			case *syntax.Path:
				if !n.Global && n.QSelf == nil && len(n.Segments) > 0 {
					used[n.Segments[0].Name] = true
				}
			}
			return true
		})
	}
	walkTy(it.Type)
	if hasUnexpandedMacro {
		return
	}
	for _, p := range tyParams {
		if !used[p.Name] {
			pos := p.Pos
			if pos.Line == 0 {
				pos = it.Pos
			}
			ck.errorf(pos, "E0091", "type parameter `%s` is never used", p.Name)
		}
	}
}

// ---------------------------------------------------------------------------
// E0128: generic parameter defaults cannot reference forward/self parameters

func (ck *checker) r3CheckForwardGenericDefaultsE0128(g *syntax.Generics) {
	if g == nil || len(g.Params) == 0 {
		return
	}
	for i, p := range g.Params {
		if p.Default == nil && p.ConstDefault == nil {
			continue
		}
		forbidden := map[string]bool{}
		for j := i; j < len(g.Params); j++ {
			if g.Params[j].Kind == syntax.TypeParam || g.Params[j].Kind == syntax.ConstParam {
				forbidden[g.Params[j].Name] = true
			}
		}
		if len(forbidden) == 0 {
			continue
		}
		if p.Kind == syntax.TypeParam && p.Default != nil {
			reported := false
			visitSyntax(p.Default, func(n any) bool {
				if reported {
					return false
				}
				if path, ok := n.(*syntax.Path); ok && !path.Global && path.QSelf == nil && len(path.Segments) > 0 {
					if forbidden[path.Segments[0].Name] {
						pos := path.Pos
						if pos.Line == 0 {
							pos = p.Pos
						}
						ck.errorf(pos, "E0128", "generic parameter defaults cannot reference parameters before they are declared")
						reported = true
						return false
					}
				}
				return true
			})
		}
		if p.Kind == syntax.ConstParam && p.ConstDefault != nil {
			reported := false
			visitSyntax(p.ConstDefault, func(n any) bool {
				if reported {
					return false
				}
				if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) > 0 {
					if forbidden[pe.Path.Segments[0].Name] {
						pos := pe.Pos
						if pos.Line == 0 {
							pos = p.Pos
						}
						ck.errorf(pos, "E0128", "generic parameter defaults cannot reference parameters before they are declared")
						reported = true
						return false
					}
				}
				return true
			})
		}
	}
}

// ---------------------------------------------------------------------------
// E0116 & E0118: inherent impls on foreign types or non-nominal types

func (ck *checker) r3CheckInherentImplE0116AndE0118(it *syntax.ImplItem) {
	if it == nil || it.Trait != nil || it.SelfTy == nil {
		return
	}
	if r3HasAttr(it.Attrs, "rustc_allow_incoherent_impl") {
		return
	}
	implParams := map[string]bool{}
	for _, p := range it.Generics.Params {
		if p.Kind == syntax.TypeParam {
			implParams[p.Name] = true
		}
	}

	ty := r3UnwrapParen(it.SelfTy)
	// E0118: direct type parameter or associated type projection.
	if pt, ok := ty.(*syntax.PathType); ok && pt.Path != nil {
		if pt.Path.QSelf != nil {
			ck.errorf(it.Pos, "E0118", "no nominal type found for inherent implementation")
			return
		}
		if !pt.Path.Global && len(pt.Path.Segments) == 1 && implParams[pt.Path.Segments[0].Name] {
			ck.errorf(it.Pos, "E0118", "no nominal type found for inherent implementation")
			return
		}
	}

	// Follow local type aliases to inspect the underlying self type.
	resolvedTy, resolvedMod, aliasParam := ck.r3FollowTypeAlias(ty, ck.mod, 0)
	if aliasParam {
		ck.errorf(it.Pos, "E0118", "no nominal type found for inherent implementation")
		return
	}
	if resolvedTy == nil {
		return
	}
	resolvedTy = r3UnwrapParen(resolvedTy)

	// E0118 after alias expansion (e.g. type A = <S as Tr>::Assoc).
	if pt, ok := resolvedTy.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf != nil {
		ck.errorf(it.Pos, "E0118", "no nominal type found for inherent implementation")
		return
	}

	// E0116: foreign nominal type or foreign principal trait in `dyn Trait`.
	if ck.mod == nil || ck.mod.Crate == ck.in.g.std {
		return
	}
	switch rt := resolvedTy.(type) {
	case *syntax.PathType:
		if rt.Path == nil || rt.Path.QSelf != nil {
			return
		}
		if !rt.Path.Global && len(rt.Path.Segments) == 1 {
			nm := rt.Path.Segments[0].Name
			if implParams[nm] {
				return
			}
			// Do not mistake an unresolved `use crate::...::Formatter` in a standalone submodule
			// for a std type of the same name.
			if resolvedMod != nil {
				if ir, ok := resolvedMod.Types[nm].(*importRef); ok && len(ir.Path) > 0 &&
					(ir.Path[0] == "crate" || ir.Path[0] == "super" || ir.Path[0] == "self") {
					return
				}
			}
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(rt.Path, nsType, resolvedMod, nil) })
		if td, ok := ent.(*TypeDef); ok && td != nil {
			if td.Mod == nil || td.Mod.Crate != ck.mod.Crate {
				ck.errorf(it.Pos, "E0116", "cannot define inherent `impl` for a type outside of the crate where the type is defined")
			}
		}
	case *syntax.DynTraitType:
		for _, b := range rt.Bounds {
			if b.Trait == nil {
				continue
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, resolvedMod, nil) })
			if tr, ok := ent.(*TraitDef); ok && tr != nil {
				if ck.isAutoTraitDef(tr) {
					continue
				}
				if tr.Mod == nil || tr.Mod.Crate != ck.mod.Crate {
					ck.errorf(it.Pos, "E0116", "cannot define inherent `impl` for a type outside of the crate where the type is defined")
				}
				return
			}
		}
	}
}

// ---------------------------------------------------------------------------
// E0120: Drop can only be implemented for local structs, enums, and unions

func (ck *checker) r3CheckDropImplE0120(it *syntax.ImplItem) {
	if it == nil || it.Trait == nil || it.Negative || it.SelfTy == nil {
		return
	}
	var trEnt any
	ck.quiet(func() { trEnt = ck.in.resolvePathIn(it.Trait, nsType, ck.mod, nil) })
	tr, ok := trEnt.(*TraitDef)
	if !ok || tr == nil || tr.Name != "Drop" || (tr.Mod != nil && tr.Mod.Crate != ck.in.g.std) {
		return
	}
	implParams := map[string]bool{}
	for _, p := range it.Generics.Params {
		if p.Kind == syntax.TypeParam {
			implParams[p.Name] = true
		}
	}
	ty := r3UnwrapParen(it.SelfTy)
	resolvedTy, resolvedMod, aliasParam := ck.r3FollowTypeAlias(ty, ck.mod, 0)
	if aliasParam {
		ck.errorf(typePos(it.SelfTy), "E0120", "the `Drop` trait may only be implemented for local structs, enums, and unions")
		return
	}
	if resolvedTy == nil {
		resolvedTy = ty
		resolvedMod = ck.mod
	}
	resolvedTy = r3UnwrapParen(resolvedTy)

	pos := typePos(it.SelfTy)
	if pos.Line == 0 {
		pos = it.Pos
	}
	switch rt := resolvedTy.(type) {
	case *syntax.DynTraitType:
		ck.errorf(pos, "E0120", "the `Drop` trait may only be implemented for local structs, enums, and unions")
	case *syntax.RefType:
		// `&Local` / `&mut Local` passes orphan check as fundamental, fails Drop check with E0120.
		if ck.r3TypeMentionsLocalType(rt.Elem, resolvedMod) {
			ck.errorf(pos, "E0120", "the `Drop` trait may only be implemented for local structs, enums, and unions")
		}
	case *syntax.PathType:
		if rt.Path == nil {
			return
		}
		if rt.Path.QSelf != nil {
			ck.errorf(pos, "E0120", "the `Drop` trait may only be implemented for local structs, enums, and unions")
			return
		}
		if !rt.Path.Global && len(rt.Path.Segments) == 1 && implParams[rt.Path.Segments[0].Name] {
			ck.errorf(pos, "E0120", "the `Drop` trait may only be implemented for local structs, enums, and unions")
			return
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(rt.Path, nsType, resolvedMod, nil) })
		if td, ok := ent.(*TypeDef); ok && td != nil {
			// Fundamental foreign `Pin<...>` (unlike `Box<...>` which is E0119, or `Vec<...>` which is E0117).
			if td.Name == "Pin" && (td.Mod == nil || td.Mod.Crate == ck.in.g.std) {
				ck.errorf(pos, "E0120", "the `Drop` trait may only be implemented for local structs, enums, and unions")
			}
		}
	}
}

func (ck *checker) r3TypeMentionsLocalType(t syntax.Type, mod *Module) bool {
	if t == nil || ck.mod == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, mod, nil) })
			switch e := ent.(type) {
			case *TypeDef:
				if e.Mod != nil && e.Mod.Crate == ck.mod.Crate {
					found = true
				}
			case *TraitDef:
				if e.Mod != nil && e.Mod.Crate == ck.mod.Crate {
					found = true
				}
			}
		}
		return true
	})
	return found
}

// ---------------------------------------------------------------------------
// E0121: placeholders `_` in generic defaults, where clauses, extern blocks,
// macro-expanded types, and missing types on macro-expanded const/static items

func (ck *checker) r3CheckExpandedPlaceholdersE0121(items []syntax.Item) {
	for _, it := range items {
		if it == nil || !ck.in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		switch it := it.(type) {
		case *syntax.ConstItem:
			if it.Type == nil && it.Pos.Line > 0 {
				ck.errorf(it.Pos, "E0121", "missing type for item")
			}
		case *syntax.StaticItem:
			if it.Type == nil && it.Pos.Line > 0 {
				ck.errorf(it.Pos, "E0121", "missing type for item")
			}
		case *syntax.ExternBlockItem:
			for _, sub := range it.Items {
				if !ck.in.cfgAttrs(itemAttrs(sub)) {
					continue
				}
				switch s := sub.(type) {
				case *syntax.StaticItem:
					ck.placeholderErr("statics", s.Type)
				case *syntax.FnItem:
					ck.fnPlaceholders(&s.Sig, false, false)
				}
			}
		}
	}
}

func (ck *checker) r3CheckGenericsPlaceholdersE0121(kind string, g *syntax.Generics, localMacros map[string]*syntax.MacroRulesItem) {
	if g == nil {
		return
	}
	for _, p := range g.Params {
		ck.r3CheckAnyPlaceholderTypeE0121(kind, p.Default, localMacros)
		ck.r3CheckAnyPlaceholderTypeE0121(kind, p.Type, localMacros)
		ck.r3CheckBoundsPlaceholdersE0121(kind, p.Bounds, localMacros)
	}
	for _, w := range g.Where {
		ck.r3CheckAnyPlaceholderTypeE0121(kind, w.Type, localMacros)
		ck.r3CheckBoundsPlaceholdersE0121(kind, w.Bounds, localMacros)
	}
}

func (ck *checker) r3CheckBoundsPlaceholdersE0121(kind string, bounds []syntax.Bound, localMacros map[string]*syntax.MacroRulesItem) {
	for _, b := range bounds {
		if b.Trait != nil {
			ck.r3CheckPathPlaceholdersE0121(kind, b.Trait, localMacros)
		}
	}
}

func (ck *checker) r3CheckPathPlaceholdersE0121(kind string, path *syntax.Path, localMacros map[string]*syntax.MacroRulesItem) {
	if path == nil {
		return
	}
	ck.r3CheckAnyPlaceholderTypeE0121(kind, path.QSelf, localMacros)
	if path.QTrait != nil {
		ck.r3CheckPathPlaceholdersE0121(kind, path.QTrait, localMacros)
	}
	for _, seg := range path.Segments {
		if seg.Args == nil {
			continue
		}
		for _, a := range seg.Args.Args {
			ck.r3CheckAnyPlaceholderTypeE0121(kind, a.Type, localMacros)
			ck.r3CheckBoundsPlaceholdersE0121(kind, a.AssocBound, localMacros)
		}
		for _, in := range seg.Args.Inputs {
			ck.r3CheckAnyPlaceholderTypeE0121(kind, in, localMacros)
		}
		ck.r3CheckAnyPlaceholderTypeE0121(kind, seg.Args.Output, localMacros)
	}
}

func (ck *checker) r3CheckAnyPlaceholderTypeE0121(kind string, t syntax.Type, localMacros map[string]*syntax.MacroRulesItem) {
	if t == nil {
		return
	}
	ck.placeholderErr(kind, t)
	ck.r3CheckMacroPlaceholderTypeE0121(kind, t, localMacros)
}

func (ck *checker) r3CheckMacroPlaceholderTypeE0121(kind string, t syntax.Type, localMacros map[string]*syntax.MacroRulesItem) {
	if t == nil {
		return
	}
	visitSyntax(t, func(n any) bool {
		if mt, ok := n.(*syntax.MacroType); ok && mt.Mac != nil {
			if exp := ck.r3ExpandTypeMacro(mt.Mac, localMacros); exp != nil {
				for _, pos := range placeholders(exp) {
					if pos.Line == 0 {
						pos = mt.Mac.Pos
					}
					ck.errorf(pos, "E0121", "the placeholder `_` is not allowed within types on item signatures for %s", kind)
				}
			}
			return false
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// E0109: disallowed generic arguments on global module paths, Self, alias variants,
// and #[derive(...)] structs whose type parameter shadows the struct name

func (ck *checker) r3CheckGlobalModuleArgsE0109(path *syntax.Path, mod *Module) {
	if path == nil || !path.Global || path.QSelf != nil || len(path.Segments) < 2 {
		return
	}
	for i := 0; i < len(path.Segments)-1; i++ {
		seg := path.Segments[i]
		if seg.Args == nil || seg.Args.Paren || len(seg.Args.Args) == 0 {
			continue
		}
		prefix := &syntax.Path{Pos: path.Pos, Global: true, Segments: path.Segments[:i+1]}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(prefix, nsType, mod, nil) })
		if _, ok := ent.(*Module); ok {
			kinds, pos := argKinds(seg.Args)
			if kinds != "" && pos.Line > 0 {
				ck.errorf(pos, "E0109", "%s arguments are not allowed on module `%s`", kinds, seg.Name)
				return
			}
		}
	}
}

func (ck *checker) r3CheckSelfPathArgsE0109(path *syntax.Path) {
	if path == nil || path.Global || path.QSelf != nil || len(path.Segments) != 1 {
		return
	}
	seg := path.Segments[0]
	if seg.Name != "Self" || seg.Args == nil || seg.Args.Paren || len(seg.Args.Args) == 0 {
		return
	}
	kinds, pos := argKinds(seg.Args)
	if kinds != "" && pos.Line > 0 {
		ck.errorf(pos, "E0109", "%s arguments are not allowed on self type", kinds)
	}
}

func (ck *checker) r3CheckAliasVariantArgsE0109(path *syntax.Path, mod *Module) {
	if path == nil || path.QSelf != nil || len(path.Segments) < 2 {
		return
	}
	last := path.Segments[len(path.Segments)-1]
	if last.Args == nil || last.Args.Paren || len(last.Args.Args) == 0 {
		return
	}
	prefix := &syntax.Path{Pos: path.Pos, Global: path.Global, Segments: path.Segments[:len(path.Segments)-1]}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(prefix, nsType, mod, nil) })
	ta, ok := ent.(*TypeAlias)
	if !ok || ta == nil || ta.Item == nil {
		return
	}
	// Verify the alias targets an enum containing variant `last.Name`.
	targetTy, targetMod, _ := ck.r3FollowTypeAlias(ta.Item.Type, ta.Mod, 0)
	pt, ok := r3UnwrapParen(targetTy).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil {
		return
	}
	var targetEnt any
	ck.quiet(func() { targetEnt = ck.in.resolvePathIn(pt.Path, nsType, targetMod, nil) })
	td, ok := targetEnt.(*TypeDef)
	if !ok || td == nil || td.Kind != TDEnum {
		return
	}
	if _, hasVar := td.VariantIdx[last.Name]; !hasVar {
		return
	}
	kinds, pos := argKinds(last.Args)
	if kinds != "" && pos.Line > 0 {
		ck.errorf(pos, "E0109", "%s arguments are not allowed on this type", kinds)
	}
}

func (ck *checker) r3CheckDeriveShadowE0109(name string, attrs []syntax.Attr, g *syntax.Generics) {
	if name == "" || g == nil || len(g.Params) == 0 {
		return
	}
	hasStdDerive := false
	for _, a := range attrs {
		if a.Path != "derive" {
			continue
		}
		for _, tok := range a.Tokens {
			switch tok.Text {
			case "Debug", "Clone", "Copy", "PartialEq", "Eq", "PartialOrd", "Ord", "Hash", "Default":
				hasStdDerive = true
			}
		}
	}
	if !hasStdDerive {
		return
	}
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam && p.Name == name {
			ck.errorf(p.Pos, "E0109", "type arguments are not allowed on type parameter `%s`", p.Name)
			return
		}
	}
}

// ---------------------------------------------------------------------------
// E0326: implemented const has an incompatible type for trait

func (ck *checker) r3CheckAssocConstTypeE0326(it *syntax.ImplItem) {
	if it == nil || it.Trait == nil || it.Negative {
		return
	}
	var trEnt any
	ck.quiet(func() { trEnt = ck.in.resolvePathIn(it.Trait, nsType, ck.mod, nil) })
	tr, ok := trEnt.(*TraitDef)
	if !ok || tr == nil || tr.Item == nil {
		return
	}
	traitConsts := map[string]*syntax.ConstItem{}
	for _, sub := range tr.Item.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		if c, ok := sub.(*syntax.ConstItem); ok && c.Type != nil {
			traitConsts[c.Name] = c
		}
	}
	if len(traitConsts) == 0 {
		return
	}

	// Build trait generic parameter -> impl argument substitution.
	subst := map[string]syntax.Type{"Self": it.SelfTy}
	var trTypeParams []string
	for _, p := range tr.Item.Generics.Params {
		if p.Kind == syntax.TypeParam {
			trTypeParams = append(trTypeParams, p.Name)
		}
	}
	var implTraitArgs []syntax.Type
	if len(it.Trait.Segments) > 0 {
		last := it.Trait.Segments[len(it.Trait.Segments)-1]
		if last.Args != nil {
			for _, a := range last.Args.Args {
				if a.Type != nil && a.AssocName == "" {
					implTraitArgs = append(implTraitArgs, a.Type)
				}
			}
		}
	}
	for i, name := range trTypeParams {
		if i < len(implTraitArgs) {
			subst[name] = implTraitArgs[i]
		}
	}
	implAssocTypes := map[string]syntax.Type{}
	for _, sub := range it.Items {
		if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Type != nil && ck.in.cfgAttrs(ta.Attrs) {
			implAssocTypes[ta.Name] = ta.Type
		}
	}
	implParams := map[string]bool{}
	for _, p := range it.Generics.Params {
		if p.Kind == syntax.TypeParam {
			implParams[p.Name] = true
		}
	}

	for _, sub := range it.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		ic, ok := sub.(*syntax.ConstItem)
		if !ok || ic.Type == nil {
			continue
		}
		tc := traitConsts[ic.Name]
		if tc == nil {
			continue
		}
		// Check projection mismatch: trait declares `Self::Assoc` (or `<Self as Sup>::Assoc`)
		// and impl `SelfTy` is a generic param `T` with no `Assoc = ...` equality bound,
		// while impl provides a concrete non-projection type.
		if ck.r3AssocConstProjMismatch(tc.Type, ic.Type, it, implParams, implAssocTypes) {
			ck.errorf(typePos(ic.Type), "E0326", "implemented const `%s` has an incompatible type for trait", ic.Name)
			continue
		}
		// Compare concrete normalized types.
		expKey := ck.r3ConcreteTypeKey(tc.Type, tr.Mod, subst, implAssocTypes, implParams, 0)
		gotKey := ck.r3ConcreteTypeKey(ic.Type, ck.mod, map[string]syntax.Type{"Self": it.SelfTy}, implAssocTypes, implParams, 0)
		if expKey != "" && gotKey != "" && expKey != gotKey {
			ck.errorf(typePos(ic.Type), "E0326", "implemented const `%s` has an incompatible type for trait", ic.Name)
		}
	}
}

func (ck *checker) r3AssocConstProjMismatch(traitTy, implTy syntax.Type, it *syntax.ImplItem, implParams map[string]bool, implAssocTypes map[string]syntax.Type) bool {
	pt, ok := r3UnwrapParen(traitTy).(*syntax.PathType)
	if !ok || pt.Path == nil {
		return false
	}
	var assocName string
	if pt.Path.QSelf == nil && !pt.Path.Global && len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Name == "Self" {
		assocName = pt.Path.Segments[1].Name
	} else if pt.Path.QSelf != nil && len(pt.Path.Segments) == 1 {
		if qpt, ok := r3UnwrapParen(pt.Path.QSelf).(*syntax.PathType); ok && qpt.Path != nil && !qpt.Path.Global && len(qpt.Path.Segments) == 1 && qpt.Path.Segments[0].Name == "Self" {
			assocName = pt.Path.Segments[0].Name
		}
	}
	if assocName == "" {
		return false
	}
	// If the impl itself defines this associated type, it can be resolved concretely.
	if _, ok := implAssocTypes[assocName]; ok {
		return false
	}
	// Check if impl SelfTy is a generic type param `T`.
	spt, ok := r3UnwrapParen(it.SelfTy).(*syntax.PathType)
	if !ok || spt.Path == nil || spt.Path.Global || spt.Path.QSelf != nil || len(spt.Path.Segments) != 1 {
		return false
	}
	paramName := spt.Path.Segments[0].Name
	if !implParams[paramName] {
		return false
	}
	// Check if any bound on `paramName` constrains `assocName = ...`.
	if r3GenericsHasAssocEq(&it.Generics, paramName, assocName) {
		return false
	}
	// If implTy is a concrete non-projection, non-param type, it cannot match `T::Assoc`.
	gotKey := ck.r3ConcreteTypeKey(implTy, ck.mod, nil, nil, implParams, 0)
	return gotKey != ""
}

func r3GenericsHasAssocEq(g *syntax.Generics, param, assoc string) bool {
	checkBounds := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args == nil {
				continue
			}
			for _, a := range last.Args.Args {
				if a.AssocName == assoc && a.Type != nil {
					return true
				}
			}
		}
		return false
	}
	for _, p := range g.Params {
		if p.Name == param && checkBounds(p.Bounds) {
			return true
		}
	}
	for _, w := range g.Where {
		if pt, ok := r3UnwrapParen(w.Type).(*syntax.PathType); ok && pt.Path != nil && !pt.Path.Global && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == param {
			if checkBounds(w.Bounds) {
				return true
			}
		}
	}
	return false
}

// r3ConcreteTypeKey returns a canonical string key for a concrete, fully known
// type (ignoring lifetime names), or "" if the type contains unresolved generics,
// projections, infer types, macros, or unknown names.
func (ck *checker) r3ConcreteTypeKey(t syntax.Type, mod *Module, subst map[string]syntax.Type, assocTypes map[string]syntax.Type, freeParams map[string]bool, depth int) string {
	if t == nil || depth > 10 {
		return ""
	}
	t = r3UnwrapParen(t)
	switch t := t.(type) {
	case *syntax.NeverType:
		return "!"
	case *syntax.TupleType:
		parts := make([]string, len(t.Elems))
		for i, e := range t.Elems {
			k := ck.r3ConcreteTypeKey(e, mod, subst, assocTypes, freeParams, depth+1)
			if k == "" {
				return ""
			}
			parts[i] = k
		}
		return "(" + strings.Join(parts, ",") + ")"
	case *syntax.RefType:
		ek := ck.r3ConcreteTypeKey(t.Elem, mod, subst, assocTypes, freeParams, depth+1)
		if ek == "" {
			return ""
		}
		if t.Mut {
			return "&mut " + ek
		}
		return "&" + ek
	case *syntax.PtrType:
		ek := ck.r3ConcreteTypeKey(t.Elem, mod, subst, assocTypes, freeParams, depth+1)
		if ek == "" {
			return ""
		}
		if t.Mut {
			return "*mut " + ek
		}
		return "*const " + ek
	case *syntax.SliceType:
		ek := ck.r3ConcreteTypeKey(t.Elem, mod, subst, assocTypes, freeParams, depth+1)
		if ek == "" {
			return ""
		}
		return "[" + ek + "]"
	case *syntax.PathType:
		if t.Path == nil || t.Path.QSelf != nil {
			return ""
		}
		if !t.Path.Global && len(t.Path.Segments) == 2 && t.Path.Segments[0].Name == "Self" {
			if at, ok := assocTypes[t.Path.Segments[1].Name]; ok {
				return ck.r3ConcreteTypeKey(at, ck.mod, subst, assocTypes, freeParams, depth+1)
			}
			return ""
		}
		if !t.Path.Global && len(t.Path.Segments) == 1 {
			name := t.Path.Segments[0].Name
			if rep, ok := subst[name]; ok {
				return ck.r3ConcreteTypeKey(rep, ck.mod, nil, assocTypes, freeParams, depth+1)
			}
			if freeParams[name] {
				return ""
			}
			if primitiveTypeNames[name] && name != "Self" {
				return "prim:" + name
			}
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(t.Path, nsType, mod, nil) })
		switch e := ent.(type) {
		case *TypeAlias:
			if e != nil && e.Item != nil && e.Item.Type != nil && len(e.Generics) == 0 {
				return ck.r3ConcreteTypeKey(e.Item.Type, e.Mod, nil, nil, nil, depth+1)
			}
			return ""
		case *TypeDef:
			if e == nil {
				return ""
			}
			var argKeys []string
			last := t.Path.Segments[len(t.Path.Segments)-1]
			if last.Args != nil {
				for _, a := range last.Args.Args {
					if a.Lifetime != "" {
						continue
					}
					if a.Type != nil && a.AssocName == "" {
						ak := ck.r3ConcreteTypeKey(a.Type, mod, subst, assocTypes, freeParams, depth+1)
						if ak == "" {
							return ""
						}
						argKeys = append(argKeys, ak)
					} else {
						return ""
					}
				}
			}
			return "adt:" + e.Path + "<" + strings.Join(argKeys, ",") + ">"
		default:
			return ""
		}
	default:
		return ""
	}
}

// ---------------------------------------------------------------------------
// E0393: type parameter with Self-referencing default must be specified in dyn Trait

func (ck *checker) r3CheckDynDefaultSelfE0393(dt *syntax.DynTraitType, mod *Module) {
	if dt == nil {
		return
	}
	for _, b := range dt.Bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
		tr, ok := ent.(*TraitDef)
		if !ok || tr == nil || tr.Item == nil {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Args != nil && last.Args.Paren {
			continue
		}
		provided := 0
		if last.Args != nil {
			for _, a := range last.Args.Args {
				if a.AssocName == "" && a.Lifetime == "" && (a.Type != nil || a.Const != nil) {
					provided++
				}
			}
		}
		idx := 0
		for _, p := range tr.Item.Generics.Params {
			if p.Kind == syntax.LifetimeParam {
				continue
			}
			if idx >= provided && p.Kind == syntax.TypeParam && p.Default != nil && r3TypeMentionsSelf(p.Default) {
				pos := b.Trait.Pos
				if pos.Line == 0 {
					pos = dt.Pos
				}
				ck.errorf(pos, "E0393", "the type parameter `%s` must be explicitly specified", p.Name)
			}
			idx++
		}
	}
}

func r3TypeMentionsSelf(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if p, ok := n.(*syntax.Path); ok && !p.Global && p.QSelf == nil && len(p.Segments) > 0 && p.Segments[0].Name == "Self" {
			found = true
			return false
		}
		return true
	})
	return found
}

// ---------------------------------------------------------------------------
// E0576: cannot find associated item in trait on qualified path `<T as Trait>::Item`

func (ck *checker) r3CheckQPathAssocNotFoundE0576(path *syntax.Path, mod *Module) {
	if path == nil || path.QSelf == nil || path.QTrait == nil || len(path.Segments) == 0 {
		return
	}
	assocName := path.Segments[0].Name
	if assocName == "" {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(path.QTrait, nsType, mod, nil) })
	tr, ok := ent.(*TraitDef)
	if !ok || tr == nil {
		return
	}
	if tr.Mod != nil && tr.Mod.Crate == ck.in.g.std {
		// Std marker traits guaranteed to have zero associated items.
		switch tr.Name {
		case "Copy", "Sized", "Send", "Sync", "Unpin", "Eq":
			pos := path.Segments[0].Pos
			if pos.Line == 0 {
				pos = path.Pos
			}
			ck.errorf(pos, "E0576", "cannot find associated item `%s` in trait `%s`", assocName, tr.Name)
		}
		return
	}
	if tr.Item == nil || tr.Item.Alias {
		return
	}
	for _, sub := range tr.Item.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		switch s := sub.(type) {
		case *syntax.MacroItem:
			return // macro could define the associated item
		case *syntax.TypeAliasItem:
			if s.Name == assocName {
				return
			}
		case *syntax.ConstItem:
			if s.Name == assocName {
				return
			}
		case *syntax.FnItem:
			if s.Name == assocName {
				return
			}
		}
	}
	pos := path.Segments[0].Pos
	if pos.Line == 0 {
		pos = path.Pos
	}
	ck.errorf(pos, "E0576", "cannot find associated item `%s` in trait `%s`", assocName, tr.Name)
}

// ---------------------------------------------------------------------------
// Shared Round 3 helpers

func r3UnwrapParen(t syntax.Type) syntax.Type {
	for {
		if p, ok := t.(*syntax.ParenType); ok && p.Elem != nil {
			t = p.Elem
			continue
		}
		return t
	}
}

func r3HasAttr(attrs []syntax.Attr, name string) bool {
	for _, a := range attrs {
		if a.Path == name {
			return true
		}
	}
	return false
}

// r3FollowTypeAlias resolves local type aliases up to 8 hops.
// Returns (resolvedType, resolvedMod, aliasTargetIsTypeParam).
func (ck *checker) r3FollowTypeAlias(t syntax.Type, mod *Module, depth int) (syntax.Type, *Module, bool) {
	if t == nil || depth > 8 {
		return t, mod, false
	}
	t = r3UnwrapParen(t)
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil {
		return t, mod, false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, mod, nil) })
	ta, ok := ent.(*TypeAlias)
	if !ok || ta == nil || ta.Item == nil || ta.Item.Type == nil {
		return t, mod, false
	}
	// Check if alias RHS is directly one of the alias's own type params (e.g. `type A<T> = T;`).
	rhs := r3UnwrapParen(ta.Item.Type)
	if rpt, ok := rhs.(*syntax.PathType); ok && rpt.Path != nil && !rpt.Path.Global && rpt.Path.QSelf == nil && len(rpt.Path.Segments) == 1 {
		for _, gp := range ta.Generics {
			if gp == rpt.Path.Segments[0].Name {
				return rhs, ta.Mod, true
			}
		}
	}
	return ck.r3FollowTypeAlias(ta.Item.Type, ta.Mod, depth+1)
}

// r3ExpandTypeMacro expands a MacroType using the macro cache, module macros,
// or local fn-block macro_rules! definitions.
func (ck *checker) r3ExpandTypeMacro(mac *syntax.MacroCall, localMacros map[string]*syntax.MacroRulesItem) syntax.Type {
	if mac == nil {
		return nil
	}
	if cached, ok := ck.in.g.macroCache[mac]; ok {
		if t, ok := cached.(syntax.Type); ok {
			return t
		}
	}
	var exp syntax.Type
	if ck.in.findMacro(mac.Path, ck.mod) != nil {
		ck.guard(func() { exp = ck.in.expandTypeMacro(mac, ck.mod) })
		if exp != nil {
			return exp
		}
	}
	if localMacros != nil && mac.Path != nil && !mac.Path.Global && len(mac.Path.Segments) == 1 {
		if mr, ok := localMacros[mac.Path.Segments[0].Name]; ok && mr != nil {
			md := ck.in.newMacroDef(mr.Name, mr.Rules, ck.mod)
			md.item = mr
			ck.guard(func() {
				toks := ck.in.expandUser(md, mac)
				p := syntax.NewParser(ck.in.g.file, toks)
				if t, err := p.ParseTypeAll(); err == nil {
					exp = t
				}
			})
		}
	}
	return exp
}

// ===========================================================================
// Batch 2: E0726, E0195, E0657, E0582, E0212, E0228, E0477
// ===========================================================================

func r3ItemGenerics(it syntax.Item) *syntax.Generics {
	switch it := it.(type) {
	case *syntax.FnItem:
		return &it.Sig.Generics
	case *syntax.ImplItem:
		return &it.Generics
	case *syntax.TraitItem:
		return &it.Generics
	case *syntax.StructItem:
		return &it.Generics
	case *syntax.EnumItem:
		return &it.Generics
	case *syntax.TypeAliasItem:
		return &it.Generics
	case *syntax.ConstItem:
		return &it.Generics
	}
	return nil
}

// ---------------------------------------------------------------------------
// E0726: implicit elided lifetime not allowed in impl headers and async fn params

func (ck *checker) r3CheckImplElidedLifetimeE0726(it *syntax.ImplItem, mod *Module) {
	if it == nil {
		return
	}
	if it.Trait != nil {
		ck.r3CheckPathElidedLifetimeE0726(it.Trait, mod)
	}
	ck.r3CheckTypeElidedLifetimeE0726(it.SelfTy, mod)
}

func (ck *checker) r3CheckAsyncFnElidedLifetimeE0726(it *syntax.FnItem, mod *Module) {
	if it == nil || !it.Sig.Async {
		return
	}
	if it.Sig.SelfParam != nil && it.Sig.SelfParam.Type != nil {
		ck.r3CheckTypeElidedLifetimeE0726(it.Sig.SelfParam.Type, mod)
	}
	for _, p := range it.Sig.Params {
		ck.r3CheckTypeElidedLifetimeE0726(p.Type, mod)
	}
}

func (ck *checker) r3CheckTypeElidedLifetimeE0726(t syntax.Type, mod *Module) {
	if t == nil {
		return
	}
	switch t := t.(type) {
	case *syntax.ParenType:
		ck.r3CheckTypeElidedLifetimeE0726(t.Elem, mod)
	case *syntax.RefType:
		ck.r3CheckTypeElidedLifetimeE0726(t.Elem, mod)
	case *syntax.PtrType:
		ck.r3CheckTypeElidedLifetimeE0726(t.Elem, mod)
	case *syntax.SliceType:
		ck.r3CheckTypeElidedLifetimeE0726(t.Elem, mod)
	case *syntax.ArrayType:
		ck.r3CheckTypeElidedLifetimeE0726(t.Elem, mod)
	case *syntax.TupleType:
		for _, el := range t.Elems {
			ck.r3CheckTypeElidedLifetimeE0726(el, mod)
		}
	case *syntax.PathType:
		if t.Path != nil {
			ck.r3CheckPathElidedLifetimeE0726(t.Path, mod)
		}
	}
}

func (ck *checker) r3CheckPathElidedLifetimeE0726(path *syntax.Path, mod *Module) {
	if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
		return
	}
	last := path.Segments[len(path.Segments)-1]
	// Recurse into any explicit type arguments first.
	if last.Args != nil {
		for _, a := range last.Args.Args {
			if a.Type != nil {
				ck.r3CheckTypeElidedLifetimeE0726(a.Type, mod)
			}
		}
	}
	// If any explicit lifetime arg (including `'_`) is present, it is not implicitly elided.
	if last.Args != nil {
		for _, a := range last.Args.Args {
			if a.Lifetime != "" {
				return
			}
		}
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsType, mod, nil) })
	ltCount := 0
	switch e := ent.(type) {
	case *TypeDef:
		if e != nil && e.Mod != nil && e.Mod.Crate != ck.in.g.std && e.Item != nil {
			ltCount = r3CountLifetimeParams(r3ItemGenerics(e.Item))
		}
	case *TypeAlias:
		if e != nil && e.Mod != nil && e.Mod.Crate != ck.in.g.std && e.Item != nil {
			ltCount = r3CountLifetimeParams(&e.Item.Generics)
		}
	case *TraitDef:
		if e != nil && e.Mod != nil && e.Mod.Crate != ck.in.g.std && e.Item != nil {
			ltCount = r3CountLifetimeParams(&e.Item.Generics)
		}
	}
	if ltCount > 0 {
		pos := last.Pos
		if pos.Line == 0 {
			pos = path.Pos
		}
		ck.errorf(pos, "E0726", "implicit elided lifetime not allowed here")
	}
}

func r3CountLifetimeParams(g *syntax.Generics) int {
	if g == nil {
		return 0
	}
	n := 0
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			n++
		}
	}
	return n
}

// ---------------------------------------------------------------------------
// E0195: lifetime parameters or bounds on method do not match trait declaration

func (ck *checker) r3CheckMethodLifetimesE0195(it *syntax.ImplItem) {
	if it == nil || it.Trait == nil || it.Negative {
		return
	}
	var trEnt any
	ck.quiet(func() { trEnt = ck.in.resolvePathIn(it.Trait, nsType, ck.mod, nil) })
	tr, ok := trEnt.(*TraitDef)
	if !ok || tr == nil || tr.Item == nil {
		return
	}
	traitFns := map[string]*syntax.FnItem{}
	for _, sub := range tr.Item.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		if fn, ok := sub.(*syntax.FnItem); ok {
			traitFns[fn.Name] = fn
		}
	}
	if len(traitFns) == 0 {
		return
	}
	for _, sub := range it.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		im, ok := sub.(*syntax.FnItem)
		if !ok {
			continue
		}
		tm := traitFns[im.Name]
		if tm == nil {
			continue
		}
		tmEarly := r3EarlyBoundLifetimes(&tm.Sig)
		imEarly := r3EarlyBoundLifetimes(&im.Sig)
		if len(tmEarly) != len(imEarly) {
			var pos syntax.Pos
			for _, p := range im.Sig.Generics.Params {
				if p.Kind == syntax.LifetimeParam && p.Pos.Line > 0 {
					pos = p.Pos
					break
				}
			}
			if pos.Line == 0 {
				pos = im.Sig.GenPos
			}
			if pos.Line == 0 {
				pos = im.Pos
			}
			ck.errorf(pos, "E0195", "lifetime parameters or bounds on method `%s` do not match the trait declaration", im.Name)
		}
	}
}

func r3EarlyBoundLifetimes(sig *syntax.FnSig) map[string]bool {
	if sig == nil {
		return nil
	}
	declared := map[string]bool{}
	for _, p := range sig.Generics.Params {
		if p.Kind == syntax.LifetimeParam && p.Name != "" {
			declared[p.Name] = true
		}
	}
	if len(declared) == 0 {
		return nil
	}
	early := map[string]bool{}
	// 1. Any lifetime with a bound ('a: 'b) or referenced in another lifetime's bound ('b: 'a).
	for _, p := range sig.Generics.Params {
		if p.Kind == syntax.LifetimeParam {
			for _, b := range p.Bounds {
				if b.Lifetime != "" {
					early[p.Name] = true
					if declared[b.Lifetime] {
						early[b.Lifetime] = true
					}
				}
			}
		} else {
			// 2. Any lifetime appearing in a type/const param's bounds (e.g. T: Bar<'b> or T: 'b).
			for _, b := range p.Bounds {
				for lt := range r3CollectLifetimesInNode(b) {
					if declared[lt] {
						early[lt] = true
					}
				}
			}
		}
	}
	// 3. Any lifetime appearing in the where clause.
	for _, w := range sig.Generics.Where {
		if declared[w.Lifetime] {
			early[w.Lifetime] = true
		}
		for lt := range r3CollectLifetimesInNode(w.Type) {
			if declared[lt] {
				early[lt] = true
			}
		}
		for _, b := range w.Bounds {
			for lt := range r3CollectLifetimesInNode(b) {
				if declared[lt] {
					early[lt] = true
				}
			}
		}
	}
	// 4. In async fn, any explicit lifetime param not appearing in input params is early-bound.
	if sig.Async {
		inInputs := map[string]bool{}
		if sig.SelfParam != nil {
			if sig.SelfParam.Lifetime != "" {
				inInputs[sig.SelfParam.Lifetime] = true
			}
			for lt := range r3CollectLifetimesInNode(sig.SelfParam.Type) {
				inInputs[lt] = true
			}
		}
		for _, p := range sig.Params {
			for lt := range r3CollectLifetimesInNode(p.Type) {
				inInputs[lt] = true
			}
		}
		for lt := range declared {
			if !inInputs[lt] {
				early[lt] = true
			}
		}
	}
	return early
}

func r3CollectLifetimesInNode(node any) map[string]bool {
	out := map[string]bool{}
	if node == nil {
		return out
	}
	var addArgs func(ga *syntax.GenericArgs)
	addArgs = func(ga *syntax.GenericArgs) {
		if ga == nil {
			return
		}
		for _, a := range ga.Args {
			if a.Lifetime != "" {
				out[a.Lifetime] = true
			}
			addArgs(a.AssocArgs)
			for _, b := range a.AssocBound {
				if b.Lifetime != "" {
					out[b.Lifetime] = true
				}
			}
		}
	}
	if b, ok := node.(syntax.Bound); ok {
		if b.Lifetime != "" {
			out[b.Lifetime] = true
		}
		if b.Trait == nil {
			return out
		}
		node = b.Trait
	}
	visitSyntax(node, func(n any) bool {
		switch n := n.(type) {
		case *syntax.RefType:
			if n.Lifetime != "" {
				out[n.Lifetime] = true
			}
		case *syntax.GenericArgs:
			addArgs(n)
		case *syntax.DynTraitType:
			for _, b := range n.Bounds {
				if b.Lifetime != "" {
					out[b.Lifetime] = true
				}
			}
		case *syntax.ImplTraitType:
			for _, b := range n.Bounds {
				if b.Lifetime != "" {
					out[b.Lifetime] = true
				}
			}
		}
		return true
	})
	return out
}

// ---------------------------------------------------------------------------
// E0657: `impl Trait` cannot capture higher-ranked lifetime from `dyn` or outer `impl Trait`

func (ck *checker) r3CheckDynOrImplTraitHRTBE0657(bounds []syntax.Bound, outerHRTB map[string]bool) {
	for _, b := range bounds {
		hrtb := outerHRTB
		if len(b.ForLifetimes) > 0 {
			cp := make(map[string]bool, len(outerHRTB)+len(b.ForLifetimes))
			for k := range outerHRTB {
				cp[k] = true
			}
			for _, lt := range b.ForLifetimes {
				cp[lt] = true
			}
			hrtb = cp
		}
		if len(hrtb) == 0 || b.Trait == nil {
			continue
		}
		ck.r3ScanPathForImplTraitE0657(b.Trait, hrtb)
	}
}

func (ck *checker) r3ScanPathForImplTraitE0657(path *syntax.Path, hrtb map[string]bool) {
	if path == nil {
		return
	}
	ck.r3ScanTypeForImplTraitE0657(path.QSelf, hrtb)
	if path.QTrait != nil {
		ck.r3ScanPathForImplTraitE0657(path.QTrait, hrtb)
	}
	for _, seg := range path.Segments {
		if seg.Args == nil {
			continue
		}
		for _, a := range seg.Args.Args {
			ck.r3ScanTypeForImplTraitE0657(a.Type, hrtb)
			ck.r3CheckDynOrImplTraitHRTBE0657(a.AssocBound, hrtb)
		}
		for _, in := range seg.Args.Inputs {
			ck.r3ScanTypeForImplTraitE0657(in, hrtb)
		}
		ck.r3ScanTypeForImplTraitE0657(seg.Args.Output, hrtb)
	}
}

func (ck *checker) r3ScanTypeForImplTraitE0657(t syntax.Type, hrtb map[string]bool) {
	if t == nil || len(hrtb) == 0 {
		return
	}
	switch t := t.(type) {
	case *syntax.ImplTraitType:
		if r3BoundsMentionUnshadowedLifetime(t.Bounds, hrtb) {
			ck.errorf(t.Pos, "E0657", "`impl Trait` cannot capture higher-ranked lifetime")
		}
		ck.r3CheckDynOrImplTraitHRTBE0657(t.Bounds, hrtb)
	case *syntax.DynTraitType:
		ck.r3CheckDynOrImplTraitHRTBE0657(t.Bounds, hrtb)
	case *syntax.PathType:
		ck.r3ScanPathForImplTraitE0657(t.Path, hrtb)
	case *syntax.RefType:
		ck.r3ScanTypeForImplTraitE0657(t.Elem, hrtb)
	case *syntax.PtrType:
		ck.r3ScanTypeForImplTraitE0657(t.Elem, hrtb)
	case *syntax.SliceType:
		ck.r3ScanTypeForImplTraitE0657(t.Elem, hrtb)
	case *syntax.ArrayType:
		ck.r3ScanTypeForImplTraitE0657(t.Elem, hrtb)
	case *syntax.TupleType:
		for _, el := range t.Elems {
			ck.r3ScanTypeForImplTraitE0657(el, hrtb)
		}
	case *syntax.ParenType:
		ck.r3ScanTypeForImplTraitE0657(t.Elem, hrtb)
	case *syntax.FnPtrType:
		inner := hrtb
		if len(t.ForLifetimes) > 0 {
			cp := make(map[string]bool, len(hrtb))
			for k := range hrtb {
				cp[k] = true
			}
			for _, lt := range t.ForLifetimes {
				delete(cp, lt)
			}
			inner = cp
		}
		for _, p := range t.Params {
			ck.r3ScanTypeForImplTraitE0657(p, inner)
		}
		ck.r3ScanTypeForImplTraitE0657(t.Ret, inner)
	}
}

func r3BoundsMentionUnshadowedLifetime(bounds []syntax.Bound, targets map[string]bool) bool {
	for _, b := range bounds {
		if b.Lifetime != "" && targets[b.Lifetime] {
			return true
		}
		if len(b.UseArgs) > 0 {
			for _, u := range b.UseArgs {
				if targets[u] {
					return true
				}
			}
		}
		sub := targets
		if len(b.ForLifetimes) > 0 {
			cp := make(map[string]bool, len(targets))
			for k := range targets {
				cp[k] = true
			}
			for _, lt := range b.ForLifetimes {
				delete(cp, lt)
			}
			sub = cp
		}
		if len(sub) > 0 && b.Trait != nil && r3PathMentionsUnshadowedLifetime(b.Trait, sub) {
			return true
		}
	}
	return false
}

func r3PathMentionsUnshadowedLifetime(path *syntax.Path, targets map[string]bool) bool {
	if path == nil || len(targets) == 0 {
		return false
	}
	if r3TypeMentionsUnshadowedLifetime(path.QSelf, targets) {
		return true
	}
	if r3PathMentionsUnshadowedLifetime(path.QTrait, targets) {
		return true
	}
	for _, seg := range path.Segments {
		if seg.Args == nil {
			continue
		}
		for _, a := range seg.Args.Args {
			if a.Lifetime != "" && targets[a.Lifetime] {
				return true
			}
			if r3TypeMentionsUnshadowedLifetime(a.Type, targets) {
				return true
			}
			if r3BoundsMentionUnshadowedLifetime(a.AssocBound, targets) {
				return true
			}
		}
		for _, in := range seg.Args.Inputs {
			if r3TypeMentionsUnshadowedLifetime(in, targets) {
				return true
			}
		}
		if r3TypeMentionsUnshadowedLifetime(seg.Args.Output, targets) {
			return true
		}
	}
	return false
}

func r3TypeMentionsUnshadowedLifetime(t syntax.Type, targets map[string]bool) bool {
	if t == nil || len(targets) == 0 {
		return false
	}
	switch t := t.(type) {
	case *syntax.RefType:
		if t.Lifetime != "" && targets[t.Lifetime] {
			return true
		}
		return r3TypeMentionsUnshadowedLifetime(t.Elem, targets)
	case *syntax.PtrType:
		return r3TypeMentionsUnshadowedLifetime(t.Elem, targets)
	case *syntax.SliceType:
		return r3TypeMentionsUnshadowedLifetime(t.Elem, targets)
	case *syntax.ArrayType:
		return r3TypeMentionsUnshadowedLifetime(t.Elem, targets)
	case *syntax.ParenType:
		return r3TypeMentionsUnshadowedLifetime(t.Elem, targets)
	case *syntax.TupleType:
		for _, el := range t.Elems {
			if r3TypeMentionsUnshadowedLifetime(el, targets) {
				return true
			}
		}
	case *syntax.PathType:
		return r3PathMentionsUnshadowedLifetime(t.Path, targets)
	case *syntax.DynTraitType:
		return r3BoundsMentionUnshadowedLifetime(t.Bounds, targets)
	case *syntax.ImplTraitType:
		return r3BoundsMentionUnshadowedLifetime(t.Bounds, targets)
	case *syntax.FnPtrType:
		sub := targets
		if len(t.ForLifetimes) > 0 {
			cp := make(map[string]bool, len(targets))
			for k := range targets {
				cp[k] = true
			}
			for _, lt := range t.ForLifetimes {
				delete(cp, lt)
			}
			sub = cp
		}
		for _, p := range t.Params {
			if r3TypeMentionsUnshadowedLifetime(p, sub) {
				return true
			}
		}
		return r3TypeMentionsUnshadowedLifetime(t.Ret, sub)
	}
	return false
}

// ---------------------------------------------------------------------------
// E0582: binding for associated type references lifetime not in trait input types

func (ck *checker) r3CheckGenericsE0582(g *syntax.Generics, mod *Module) {
	if g == nil {
		return
	}
	for _, p := range g.Params {
		ck.r3CheckBoundsE0582(p.Bounds, nil, mod)
	}
	for _, w := range g.Where {
		var selfConstrained map[string]bool
		if len(w.ForLifetimes) > 0 {
			forSet := map[string]bool{}
			for _, lt := range w.ForLifetimes {
				forSet[lt] = true
			}
			selfConstrained = r3CollectConstrainingLifetimes(w.Type, forSet)
		}
		ck.r3CheckBoundsE0582WithSelf(w.Bounds, w.ForLifetimes, selfConstrained, false, mod)
	}
}

func (ck *checker) r3CheckBoundsE0582(bounds []syntax.Bound, extraFor []string, mod *Module) {
	ck.r3CheckBoundsE0582WithSelf(bounds, extraFor, nil, false, mod)
}

func (ck *checker) r3CheckBoundsE0582WithSelf(bounds []syntax.Bound, extraFor []string, selfConstrained map[string]bool, inDyn bool, mod *Module) {
	for _, b := range bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		forSet := map[string]bool{}
		for _, lt := range extraFor {
			forSet[lt] = true
		}
		for _, lt := range b.ForLifetimes {
			forSet[lt] = true
		}

		// Case B: anonymous `'_` in Fn(...) -> ... where input only has `'_` inside a projection.
		if last.Args != nil && last.Args.Paren && last.Args.Output != nil {
			if r3InputsHaveProjAnonOnly(last.Args.Inputs) && r3TypeHasAnonOrElidedLifetime(last.Args.Output) {
				pos := typePos(last.Args.Output)
				if pos.Line == 0 {
					pos = b.Trait.Pos
				}
				ck.errorf(pos, "E0582", "binding for associated type `Output` references an anonymous lifetime, which does not appear in the trait input types")
			}
		}

		if len(forSet) == 0 {
			continue
		}

		// Collect lifetimes in forSet constrained by Self or trait input arguments.
		constrained := map[string]bool{}
		for lt := range selfConstrained {
			constrained[lt] = true
		}
		if last.Args != nil {
			if last.Args.Paren {
				for _, in := range last.Args.Inputs {
					for lt := range r3CollectConstrainingLifetimes(in, forSet) {
						constrained[lt] = true
					}
				}
				if last.Args.Output != nil {
					unconstrained := r3DiffLifetimeSets(forSet, constrained)
					if len(unconstrained) > 0 && r3TypeMentionsUnshadowedLifetime(last.Args.Output, unconstrained) {
						pos := typePos(last.Args.Output)
						if pos.Line == 0 {
							pos = b.Trait.Pos
						}
						ck.errorf(pos, "E0582", "binding for associated type `Output` references a lifetime which does not appear in the trait input types")
					}
				}
			} else {
				for _, a := range last.Args.Args {
					if a.AssocName != "" {
						continue
					}
					if a.Lifetime != "" && forSet[a.Lifetime] {
						constrained[a.Lifetime] = true
					}
					if a.Type != nil {
						for lt := range r3CollectConstrainingLifetimes(a.Type, forSet) {
							constrained[lt] = true
						}
					}
				}
				for _, a := range last.Args.Args {
					if a.AssocName != "" && a.Type != nil {
						// GAT arguments (e.g. `Item<'a> = &'a [i32]`) also constrain `'a`!
						assocConstrained := constrained
						if a.AssocArgs != nil {
							cp := make(map[string]bool, len(constrained)+len(a.AssocArgs.Args))
							for k := range constrained {
								cp[k] = true
							}
							for _, ga := range a.AssocArgs.Args {
								if ga.Lifetime != "" && forSet[ga.Lifetime] {
									cp[ga.Lifetime] = true
								}
								if ga.Type != nil {
									for lt := range r3CollectConstrainingLifetimes(ga.Type, forSet) {
										cp[lt] = true
									}
								}
							}
							assocConstrained = cp
						}
						unconstrained := r3DiffLifetimeSets(forSet, assocConstrained)
						if len(unconstrained) > 0 && r3TypeMentionsUnshadowedLifetime(a.Type, unconstrained) {
							pos := a.AssocPos
							if pos.Line == 0 {
								pos = typePos(a.Type)
							}
							ck.errorf(pos, "E0582", "binding for associated type `%s` references a lifetime which does not appear in the trait input types", a.AssocName)
						}
					}
				}
			}
		}

		// Elaborated supertrait check only applies to `dyn` trait objects
		// (e.g. `trait A<T>: B<T = T> {}` with `dyn for<'a> A<&'a _>`).
		if inDyn {
			ck.r3CheckElaboratedSupertraitE0582(b.Trait, forSet, selfConstrained, mod)
		}
	}
}

func (ck *checker) r3CheckElaboratedSupertraitE0582(traitPath *syntax.Path, forSet map[string]bool, selfConstrained map[string]bool, mod *Module) {
	if traitPath == nil || len(traitPath.Segments) == 0 || len(forSet) == 0 {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(traitPath, nsType, mod, nil) })
	tr, ok := ent.(*TraitDef)
	if !ok || tr == nil || tr.Item == nil || len(tr.Item.Supertraits) == 0 {
		return
	}
	// Map trait type/lifetime params -> provided args.
	typeSubst := map[string]syntax.Type{}
	ltSubst := map[string]string{}
	last := traitPath.Segments[len(traitPath.Segments)-1]
	if last.Args == nil || last.Args.Paren {
		return
	}
	var argTypes []syntax.Type
	var argLts []string
	for _, a := range last.Args.Args {
		if a.AssocName != "" {
			continue
		}
		if a.Lifetime != "" {
			argLts = append(argLts, a.Lifetime)
		} else if a.Type != nil {
			argTypes = append(argTypes, a.Type)
		}
	}
	ti, li := 0, 0
	for _, p := range tr.Item.Generics.Params {
		switch p.Kind {
		case syntax.LifetimeParam:
			if li < len(argLts) {
				ltSubst[p.Name] = argLts[li]
			}
			li++
		case syntax.TypeParam:
			if ti < len(argTypes) {
				typeSubst[p.Name] = argTypes[ti]
			}
			ti++
		}
	}
	for _, sb := range tr.Item.Supertraits {
		if sb.Trait == nil || len(sb.Trait.Segments) == 0 {
			continue
		}
		slast := sb.Trait.Segments[len(sb.Trait.Segments)-1]
		if slast.Args == nil || slast.Args.Paren {
			continue
		}
		superConstrained := map[string]bool{}
		for lt := range selfConstrained {
			superConstrained[lt] = true
		}
		for _, a := range slast.Args.Args {
			if a.AssocName != "" {
				continue
			}
			if a.Lifetime != "" {
				mapped := a.Lifetime
				if r, ok := ltSubst[mapped]; ok {
					mapped = r
				}
				if forSet[mapped] {
					superConstrained[mapped] = true
				}
			}
			if a.Type != nil {
				for lt := range r3CollectSubstConstrainingLifetimes(a.Type, typeSubst, ltSubst, forSet) {
					superConstrained[lt] = true
				}
			}
		}
		unconstrained := r3DiffLifetimeSets(forSet, superConstrained)
		if len(unconstrained) == 0 {
			continue
		}
		for _, a := range slast.Args.Args {
			if a.AssocName != "" && a.Type != nil {
				if r3SubstTypeMentionsLifetime(a.Type, typeSubst, ltSubst, unconstrained) {
					ck.errorf(traitPath.Pos, "E0582", "binding for associated type `%s` references a lifetime which does not appear in the trait input types", a.AssocName)
				}
			}
		}
	}
}

func r3CollectSubstConstrainingLifetimes(t syntax.Type, typeSubst map[string]syntax.Type, ltSubst map[string]string, forSet map[string]bool) map[string]bool {
	out := map[string]bool{}
	if t == nil {
		return out
	}
	if pt, ok := r3UnwrapParen(t).(*syntax.PathType); ok && pt.Path != nil && !pt.Path.Global && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
		if rep, ok := typeSubst[pt.Path.Segments[0].Name]; ok {
			return r3CollectConstrainingLifetimes(rep, forSet)
		}
	}
	// Direct lifetimes mapped via ltSubst.
	for lt := range r3CollectConstrainingLifetimes(t, nil) {
		if r, ok := ltSubst[lt]; ok && forSet[r] {
			out[r] = true
		} else if forSet[lt] {
			out[lt] = true
		}
	}
	return out
}

func r3SubstTypeMentionsLifetime(t syntax.Type, typeSubst map[string]syntax.Type, ltSubst map[string]string, targets map[string]bool) bool {
	if t == nil {
		return false
	}
	if pt, ok := r3UnwrapParen(t).(*syntax.PathType); ok && pt.Path != nil && !pt.Path.Global && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
		if rep, ok := typeSubst[pt.Path.Segments[0].Name]; ok {
			return r3TypeMentionsUnshadowedLifetime(rep, targets)
		}
	}
	for lt := range r3CollectLifetimesInNode(t) {
		if r, ok := ltSubst[lt]; ok && targets[r] {
			return true
		}
		if targets[lt] {
			return true
		}
	}
	return false
}

// r3CollectConstrainingLifetimes collects lifetimes appearing in non-projection
// positions of t (if forSet != nil, filtered to forSet).
func r3CollectConstrainingLifetimes(t syntax.Type, forSet map[string]bool) map[string]bool {
	out := map[string]bool{}
	add := func(lt string) {
		if lt != "" && (forSet == nil || forSet[lt]) {
			out[lt] = true
		}
	}
	var walk func(syntax.Type)
	walk = func(t syntax.Type) {
		if t == nil {
			return
		}
		switch t := t.(type) {
		case *syntax.RefType:
			add(t.Lifetime)
			walk(t.Elem)
		case *syntax.PtrType:
			walk(t.Elem)
		case *syntax.SliceType:
			walk(t.Elem)
		case *syntax.ArrayType:
			walk(t.Elem)
		case *syntax.ParenType:
			walk(t.Elem)
		case *syntax.TupleType:
			for _, el := range t.Elems {
				walk(el)
			}
		case *syntax.PathType:
			if t.Path == nil || t.Path.QSelf != nil {
				// Associated type projections do NOT constrain lifetimes!
				return
			}
			for _, seg := range t.Path.Segments {
				if seg.Args == nil {
					continue
				}
				for _, a := range seg.Args.Args {
					if a.AssocName != "" {
						continue
					}
					add(a.Lifetime)
					walk(a.Type)
				}
			}
		case *syntax.DynTraitType:
			for _, b := range t.Bounds {
				add(b.Lifetime)
				if b.Trait != nil {
					for _, seg := range b.Trait.Segments {
						if seg.Args == nil {
							continue
						}
						for _, a := range seg.Args.Args {
							if a.AssocName != "" {
								continue
							}
							add(a.Lifetime)
							walk(a.Type)
						}
					}
				}
			}
		case *syntax.FnPtrType:
			for _, p := range t.Params {
				walk(p)
			}
			walk(t.Ret)
		}
	}
	walk(t)
	return out
}

func r3DiffLifetimeSets(all, sub map[string]bool) map[string]bool {
	diff := map[string]bool{}
	for lt := range all {
		if !sub[lt] {
			diff[lt] = true
		}
	}
	return diff
}

// r3InputsHaveProjAnonOnly reports whether inputs contain at least one `'_`
// inside a QSelf associated type projection and NO direct constraining elided/`'_` lifetime.
func r3InputsHaveProjAnonOnly(inputs []syntax.Type) bool {
	hasProjAnon := false
	hasDirectAnon := false
	var walk func(t syntax.Type, inProj bool)
	walk = func(t syntax.Type, inProj bool) {
		if t == nil {
			return
		}
		switch t := t.(type) {
		case *syntax.RefType:
			if t.Lifetime == "" || t.Lifetime == "'_" {
				if inProj {
					hasProjAnon = true
				} else {
					hasDirectAnon = true
				}
			}
			walk(t.Elem, inProj)
		case *syntax.PtrType:
			walk(t.Elem, inProj)
		case *syntax.SliceType:
			walk(t.Elem, inProj)
		case *syntax.ArrayType:
			walk(t.Elem, inProj)
		case *syntax.ParenType:
			walk(t.Elem, inProj)
		case *syntax.TupleType:
			for _, el := range t.Elems {
				walk(el, inProj)
			}
		case *syntax.PathType:
			if t.Path == nil {
				return
			}
			if t.Path.QSelf != nil {
				walk(t.Path.QSelf, true)
				if t.Path.QTrait != nil {
					for _, seg := range t.Path.QTrait.Segments {
						if seg.Args == nil {
							continue
						}
						for _, a := range seg.Args.Args {
							if a.Lifetime == "'_" {
								hasProjAnon = true
							}
							walk(a.Type, true)
						}
					}
				}
				return
			}
			for _, seg := range t.Path.Segments {
				if seg.Args == nil {
					continue
				}
				for _, a := range seg.Args.Args {
					if a.Lifetime == "'_" {
						if inProj {
							hasProjAnon = true
						} else {
							hasDirectAnon = true
						}
					}
					walk(a.Type, inProj)
				}
			}
		}
	}
	for _, in := range inputs {
		walk(in, false)
	}
	return hasProjAnon && !hasDirectAnon
}

func r3TypeHasAnonOrElidedLifetime(t syntax.Type) bool {
	found := false
	var checkArgs func(ga *syntax.GenericArgs)
	checkArgs = func(ga *syntax.GenericArgs) {
		if ga == nil || found {
			return
		}
		for _, a := range ga.Args {
			if a.Lifetime == "'_" {
				found = true
				return
			}
			checkArgs(a.AssocArgs)
		}
	}
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		switch n := n.(type) {
		case *syntax.RefType:
			if n.Lifetime == "" || n.Lifetime == "'_" {
				found = true
				return false
			}
		case *syntax.GenericArgs:
			checkArgs(n)
		}
		return true
	})
	return found
}

// ---------------------------------------------------------------------------
// E0212 & E0228:
// - E0212: `I::Assoc` when `I` only gets `Assoc` from an HRTB bound `for<'x> Tr<...>`
// - E0228: implicit lifetime bound on `dyn Trait` when ambiguous (Ref2<dyn T>,
//          assoc binding RHS/GAT arg on trait/GAT with lifetime, type-relative GAT)

func (ck *checker) r3CheckPathTypeE0212AndE0228(pt *syntax.PathType, mod *Module, gens []*syntax.Generics) {
	if pt == nil || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return
	}
	path := pt.Path

	// Check E0212 and type-relative GAT E0228 on `Param::Assoc<...>`.
	if !path.Global && len(path.Segments) == 2 {
		paramName := path.Segments[0].Name
		assocName := path.Segments[1].Name
		if r3IsTypeParamInGenerics(paramName, gens) {
			ck.r3CheckParamAssocE0212AndE0228(pt, paramName, assocName, path.Segments[1].Args, mod, gens)
			return
		}
	}

	// Check E0228 Case 1: ADT type param with >= 2 distinct lifetime bounds (`Ref2<..., dyn Test>`).
	last := path.Segments[len(path.Segments)-1]
	if last.Args == nil || last.Args.Paren {
		return
	}
	var typeArgs []syntax.Type
	for _, a := range last.Args.Args {
		if a.AssocName == "" && a.Lifetime == "" && a.Type != nil {
			typeArgs = append(typeArgs, a.Type)
		}
	}
	if len(typeArgs) == 0 {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsType, mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil || td.Item == nil {
		return
	}
	adtGen := r3ItemGenerics(td.Item)
	if adtGen == nil {
		return
	}
	var adtTyParams []string
	for _, p := range adtGen.Params {
		if p.Kind == syntax.TypeParam {
			adtTyParams = append(adtTyParams, p.Name)
		}
	}
	for i, argTy := range typeArgs {
		if i >= len(adtTyParams) {
			break
		}
		dt, ok := r3UnwrapParen(argTy).(*syntax.DynTraitType)
		if !ok || dt == nil {
			continue
		}
		if ck.r3DynHasExplicitOrStaticLifetime(dt, mod) {
			continue
		}
		if r3CountDistinctLifetimeBounds(adtGen, adtTyParams[i]) >= 2 {
			ck.errorf(dt.Pos, "E0228", "cannot deduce the lifetime bound for this trait object type from context")
		}
	}
}

func (ck *checker) r3CheckParamAssocE0212AndE0228(pt *syntax.PathType, paramName, assocName string, assocArgs *syntax.GenericArgs, mod *Module, gens []*syntax.Generics) {
	hasHRTBMatch := false
	hasNonHRTBMatch := false
	var matchedTrait *TraitDef
	var matchedGAT *syntax.TypeAliasItem

	checkBound := func(b syntax.Bound, extraFor []string) {
		if b.Trait == nil {
			return
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
		tr, ok := ent.(*TraitDef)
		if !ok || tr == nil || tr.Item == nil {
			return
		}
		gat := ck.r3FindAssocTypeInTrait(tr, assocName, map[*TraitDef]bool{})
		if gat == nil {
			return
		}
		matchedTrait = tr
		matchedGAT = gat
		forSet := map[string]bool{}
		for _, lt := range extraFor {
			forSet[lt] = true
		}
		for _, lt := range b.ForLifetimes {
			forSet[lt] = true
		}
		if len(forSet) > 0 && r3PathMentionsUnshadowedLifetime(b.Trait, forSet) {
			hasHRTBMatch = true
		} else {
			hasNonHRTBMatch = true
		}
	}

	for _, g := range gens {
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam && p.Name == paramName {
				for _, b := range p.Bounds {
					checkBound(b, nil)
				}
			}
		}
		for _, w := range g.Where {
			if wpt, ok := r3UnwrapParen(w.Type).(*syntax.PathType); ok && wpt.Path != nil && !wpt.Path.Global && wpt.Path.QSelf == nil && len(wpt.Path.Segments) == 1 && wpt.Path.Segments[0].Name == paramName {
				for _, b := range w.Bounds {
					checkBound(b, w.ForLifetimes)
				}
			}
		}
	}

	if hasHRTBMatch && !hasNonHRTBMatch {
		ck.errorf(pt.Path.Pos, "E0212", "cannot use the associated type of a trait with uninferred generic parameters")
		return
	}

	// E0228 Case 4: type-relative GAT `T::Ty<'r, dyn Inner>` or `T::Ty<dyn Inner>`
	// where the GAT's corresponding type param has a lifetime bound (from GAT or parent trait).
	if matchedGAT != nil && assocArgs != nil && !assocArgs.Paren {
		var gatTyParams []string
		for _, p := range matchedGAT.Generics.Params {
			if p.Kind == syntax.TypeParam {
				gatTyParams = append(gatTyParams, p.Name)
			}
		}
		var providedTypes []syntax.Type
		for _, a := range assocArgs.Args {
			if a.AssocName == "" && a.Lifetime == "" && a.Type != nil {
				providedTypes = append(providedTypes, a.Type)
			}
		}
		for i, argTy := range providedTypes {
			if i >= len(gatTyParams) {
				break
			}
			dt, ok := r3UnwrapParen(argTy).(*syntax.DynTraitType)
			if !ok || dt == nil || ck.r3DynHasExplicitOrStaticLifetime(dt, mod) {
				continue
			}
			if r3CountDistinctLifetimeBounds(&matchedGAT.Generics, gatTyParams[i]) >= 1 ||
				(matchedTrait != nil && r3CountLifetimeParams(&matchedTrait.Item.Generics) > 0 && r3ParamHasAnyLifetimeBound(&matchedGAT.Generics, gatTyParams[i])) {
				ck.errorf(dt.Pos, "E0228", "cannot deduce the lifetime bound for this trait object type from context")
			}
		}
	}
}

func (ck *checker) r3CheckBoundsAssocDynE0228(bounds []syntax.Bound, mod *Module) {
	for _, b := range bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Args == nil || last.Args.Paren {
			continue
		}
		traitHasLt := false
		for _, a := range last.Args.Args {
			if a.AssocName == "" && a.Lifetime != "" {
				traitHasLt = true
				break
			}
		}
		if !traitHasLt {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
			if tr, ok := ent.(*TraitDef); ok && tr != nil && tr.Item != nil {
				if r3CountLifetimeParams(&tr.Item.Generics) > 0 {
					traitHasLt = true
				}
			}
		}
		for _, a := range last.Args.Args {
			if a.AssocName == "" {
				continue
			}
			gatHasLt := false
			if a.AssocArgs != nil {
				for _, ga := range a.AssocArgs.Args {
					if ga.Lifetime != "" {
						gatHasLt = true
						break
					}
				}
			}
			if !traitHasLt && !gatHasLt {
				continue
			}
			// Case 2: RHS of assoc binding `Item = dyn Bar` / `A<'r> = dyn Inner`.
			if a.Type != nil {
				if dt, ok := r3UnwrapParen(a.Type).(*syntax.DynTraitType); ok && dt != nil && !ck.r3DynHasExplicitOrStaticLifetime(dt, mod) {
					ck.errorf(dt.Pos, "E0228", "cannot deduce the lifetime bound for this trait object type from context")
				}
			}
			// Case 3: GAT type arg in binding `Ty<'r, dyn Inner> = ()` / `Outer<'r, Ty<dyn Inner> = ()>`.
			if a.AssocArgs != nil {
				for _, ga := range a.AssocArgs.Args {
					if ga.Type != nil {
						if dt, ok := r3UnwrapParen(ga.Type).(*syntax.DynTraitType); ok && dt != nil && !ck.r3DynHasExplicitOrStaticLifetime(dt, mod) {
							ck.errorf(dt.Pos, "E0228", "cannot deduce the lifetime bound for this trait object type from context")
						}
					}
				}
			}
		}
	}
}

func (ck *checker) r3DynHasExplicitOrStaticLifetime(dt *syntax.DynTraitType, mod *Module) bool {
	if dt == nil {
		return false
	}
	for _, b := range dt.Bounds {
		if b.Lifetime != "" {
			return true
		}
		if b.Trait != nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
			if tr, ok := ent.(*TraitDef); ok && tr != nil {
				if tr.Name == "Any" && (tr.Mod == nil || tr.Mod.Crate == ck.in.g.std) {
					return true
				}
				if tr.Item != nil {
					for _, sb := range tr.Item.Supertraits {
						if sb.Lifetime == "'static" {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func r3CountDistinctLifetimeBounds(g *syntax.Generics, param string) int {
	lts := map[string]bool{}
	addBounds := func(bs []syntax.Bound) {
		for _, b := range bs {
			if b.Lifetime != "" {
				lts[b.Lifetime] = true
			}
		}
	}
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam && p.Name == param {
			addBounds(p.Bounds)
		}
	}
	for _, w := range g.Where {
		if wpt, ok := r3UnwrapParen(w.Type).(*syntax.PathType); ok && wpt.Path != nil && !wpt.Path.Global && wpt.Path.QSelf == nil && len(wpt.Path.Segments) == 1 && wpt.Path.Segments[0].Name == param {
			addBounds(w.Bounds)
		}
	}
	return len(lts)
}

func r3ParamHasAnyLifetimeBound(g *syntax.Generics, param string) bool {
	return r3CountDistinctLifetimeBounds(g, param) > 0
}

func r3IsTypeParamInGenerics(name string, gens []*syntax.Generics) bool {
	for _, g := range gens {
		if g == nil {
			continue
		}
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam && p.Name == name {
				return true
			}
		}
	}
	return false
}

func (ck *checker) r3FindAssocTypeInTrait(tr *TraitDef, assoc string, seen map[*TraitDef]bool) *syntax.TypeAliasItem {
	if tr == nil || tr.Item == nil || seen[tr] {
		return nil
	}
	seen[tr] = true
	for _, sub := range tr.Item.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assoc {
			return ta
		}
	}
	for _, sb := range tr.Item.Supertraits {
		if sb.Trait == nil {
			continue
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(sb.Trait, nsType, tr.Mod, nil) })
		if sup, ok := ent.(*TraitDef); ok {
			if found := ck.r3FindAssocTypeInTrait(sup, assoc, seen); found != nil {
				return found
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// E0477: associated type in trait impl does not fulfill required lifetime bound

func (ck *checker) r3CheckAssocTypeOutlivesE0477(it *syntax.ImplItem) {
	if it == nil || it.Trait == nil || it.Negative {
		return
	}
	var trEnt any
	ck.quiet(func() { trEnt = ck.in.resolvePathIn(it.Trait, nsType, ck.mod, nil) })
	tr, ok := trEnt.(*TraitDef)
	if !ok || tr == nil || tr.Item == nil {
		return
	}
	traitAssocs := map[string]*syntax.TypeAliasItem{}
	for _, sub := range tr.Item.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		if ta, ok := sub.(*syntax.TypeAliasItem); ok {
			traitAssocs[ta.Name] = ta
		}
	}
	if len(traitAssocs) == 0 {
		return
	}

	// Map trait lifetime parameters to the lifetime args supplied in `impl ... Trait<'x> for ...`.
	traitLtSubst := map[string]string{}
	var traitLtParams []string
	for _, p := range tr.Item.Generics.Params {
		if p.Kind == syntax.LifetimeParam {
			traitLtParams = append(traitLtParams, p.Name)
		}
	}
	var implTraitLts []string
	if len(it.Trait.Segments) > 0 {
		last := it.Trait.Segments[len(it.Trait.Segments)-1]
		if last.Args != nil {
			for _, a := range last.Args.Args {
				if a.AssocName == "" && a.Lifetime != "" {
					implTraitLts = append(implTraitLts, a.Lifetime)
				}
			}
		}
	}
	for i, name := range traitLtParams {
		if i < len(implTraitLts) {
			traitLtSubst[name] = implTraitLts[i]
		}
	}

	// Named lifetimes declared on the impl header (non-'static).
	implDeclaredLts := map[string]bool{}
	for _, p := range it.Generics.Params {
		if p.Kind == syntax.LifetimeParam && p.Name != "" && p.Name != "'static" {
			implDeclaredLts[p.Name] = true
		}
	}

	// Concrete named lifetimes appearing directly in impl SelfTy.
	selfFreeLts := r3FreeLifetimesInType(it.SelfTy, nil)

	for _, sub := range it.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		ic, ok := sub.(*syntax.TypeAliasItem)
		if !ok || ic.Type == nil {
			continue
		}
		tc := traitAssocs[ic.Name]
		if tc == nil {
			continue
		}

		// Map GAT lifetime params of `tc` to GAT lifetime params of `ic`.
		ltSubst := make(map[string]string, len(traitLtSubst)+2)
		for k, v := range traitLtSubst {
			ltSubst[k] = v
		}
		var tcGatLts, icGatLts []string
		for _, p := range tc.Generics.Params {
			if p.Kind == syntax.LifetimeParam {
				tcGatLts = append(tcGatLts, p.Name)
			}
		}
		allScopeLts := make(map[string]bool, len(implDeclaredLts)+2)
		for k := range implDeclaredLts {
			allScopeLts[k] = true
		}
		for _, p := range ic.Generics.Params {
			if p.Kind == syntax.LifetimeParam {
				icGatLts = append(icGatLts, p.Name)
				if p.Name != "" && p.Name != "'static" {
					allScopeLts[p.Name] = true
				}
			}
		}
		for i, name := range tcGatLts {
			if i < len(icGatLts) {
				ltSubst[name] = icGatLts[i]
			}
		}

		// Build transitive outlives graph: outlives[a][b] means `'a: 'b`.
		outlives := ck.r3BuildOutlivesGraph(&it.Generics, &ic.Generics, it.SelfTy, selfFreeLts, ck.mod)

		// Check A: lifetime bounds directly on `tc.Bounds` (e.g. `type Value: 'a;` or `type Item<'a>: 'static;`).
		icFreeLts := r3FreeLifetimesInType(ic.Type, nil)
		reported := false
		for _, b := range tc.Bounds {
			if b.Lifetime == "" {
				continue
			}
			req := b.Lifetime
			if mapped, ok := ltSubst[req]; ok {
				req = mapped
			}
			if req == "'_" || req == "" {
				continue
			}
			for lt := range icFreeLts {
				if lt == "'static" || !allScopeLts[lt] {
					continue
				}
				if !r3OutlivesProves(outlives, lt, req) {
					ck.errorf(typePos(ic.Type), "E0477", "the type does not fulfill the required lifetime `%s`", req)
					reported = true
					break
				}
			}
			if reported {
				break
			}
		}
		if reported {
			continue
		}

		// Check B: `where Self: 'a` predicates on `tc.Generics.Where` omitted on `ic`.
		for _, w := range tc.Generics.Where {
			if !r3IsSelfPathType(w.Type) {
				continue
			}
			for _, b := range w.Bounds {
				if b.Lifetime == "" {
					continue
				}
				req := b.Lifetime
				if mapped, ok := ltSubst[req]; ok {
					req = mapped
				}
				if req == "'_" || req == "" {
					continue
				}
				for lt := range selfFreeLts {
					if lt == "'static" || !allScopeLts[lt] {
						continue
					}
					if !r3OutlivesProves(outlives, lt, req) {
						ck.errorf(typePos(ic.Type), "E0477", "the type does not fulfill the required lifetime `%s`", req)
						reported = true
						break
					}
				}
				if reported {
					break
				}
			}
			if reported {
				break
			}
		}
	}
}

func r3IsSelfPathType(t syntax.Type) bool {
	pt, ok := r3UnwrapParen(t).(*syntax.PathType)
	return ok && pt.Path != nil && !pt.Path.Global && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self"
}

// r3FreeLifetimesInType collects concrete free lifetimes appearing in t (skipping `for<...>` bound lifetimes).
func r3FreeLifetimesInType(t syntax.Type, bound map[string]bool) map[string]bool {
	out := map[string]bool{}
	add := func(lt string) {
		if lt != "" && lt != "'_" && !bound[lt] {
			out[lt] = true
		}
	}
	var walk func(syntax.Type, map[string]bool)
	walk = func(t syntax.Type, bnd map[string]bool) {
		if t == nil {
			return
		}
		switch t := t.(type) {
		case *syntax.RefType:
			if t.Lifetime != "" && t.Lifetime != "'_" && !bnd[t.Lifetime] {
				out[t.Lifetime] = true
			}
			walk(t.Elem, bnd)
		case *syntax.PtrType:
			walk(t.Elem, bnd)
		case *syntax.SliceType:
			walk(t.Elem, bnd)
		case *syntax.ArrayType:
			walk(t.Elem, bnd)
		case *syntax.ParenType:
			walk(t.Elem, bnd)
		case *syntax.TupleType:
			for _, el := range t.Elems {
				walk(el, bnd)
			}
		case *syntax.PathType:
			if t.Path == nil {
				return
			}
			walk(t.Path.QSelf, bnd)
			for _, seg := range t.Path.Segments {
				if seg.Args == nil {
					continue
				}
				for _, a := range seg.Args.Args {
					if a.Lifetime != "" && a.Lifetime != "'_" && !bnd[a.Lifetime] {
						out[a.Lifetime] = true
					}
					walk(a.Type, bnd)
				}
			}
		case *syntax.DynTraitType:
			for _, b := range t.Bounds {
				if b.Lifetime != "" && b.Lifetime != "'_" && !bnd[b.Lifetime] {
					out[b.Lifetime] = true
				}
				sub := bnd
				if len(b.ForLifetimes) > 0 {
					cp := make(map[string]bool, len(bnd)+len(b.ForLifetimes))
					for k := range bnd {
						cp[k] = true
					}
					for _, lt := range b.ForLifetimes {
						cp[lt] = true
					}
					sub = cp
				}
				if b.Trait != nil {
					for _, seg := range b.Trait.Segments {
						if seg.Args == nil {
							continue
						}
						for _, a := range seg.Args.Args {
							if a.Lifetime != "" && a.Lifetime != "'_" && !sub[a.Lifetime] {
								out[a.Lifetime] = true
							}
							walk(a.Type, sub)
						}
					}
				}
			}
		case *syntax.FnPtrType:
			sub := bnd
			if len(t.ForLifetimes) > 0 {
				cp := make(map[string]bool, len(bnd)+len(t.ForLifetimes))
				for k := range bnd {
					cp[k] = true
				}
				for _, lt := range t.ForLifetimes {
					cp[lt] = true
				}
				sub = cp
			}
			for _, p := range t.Params {
				walk(p, sub)
			}
			walk(t.Ret, sub)
		}
	}
	_ = add
	walk(t, bound)
	return out
}

func (ck *checker) r3BuildOutlivesGraph(implGen, itemGen *syntax.Generics, selfTy syntax.Type, selfLts map[string]bool, mod *Module) map[string]map[string]bool {
	g := map[string]map[string]bool{}
	addEdge := func(a, b string) {
		if a == "" || b == "" {
			return
		}
		if g[a] == nil {
			g[a] = map[string]bool{}
		}
		g[a][b] = true
	}
	addGenerics := func(gen *syntax.Generics) {
		if gen == nil {
			return
		}
		for _, p := range gen.Params {
			if p.Kind == syntax.LifetimeParam {
				for _, b := range p.Bounds {
					if b.Lifetime != "" {
						addEdge(p.Name, b.Lifetime)
					}
				}
			}
		}
		for _, w := range gen.Where {
			if w.Lifetime != "" {
				for _, b := range w.Bounds {
					if b.Lifetime != "" {
						addEdge(w.Lifetime, b.Lifetime)
					}
				}
			}
			if r3IsSelfPathType(w.Type) {
				for _, b := range w.Bounds {
					if b.Lifetime != "" {
						for slt := range selfLts {
							addEdge(slt, b.Lifetime)
						}
					}
				}
			}
		}
	}
	addGenerics(implGen)
	addGenerics(itemGen)
	// Implied bounds from SelfTy: `&'a &'b T` implies `'b: 'a`, and ADT definition bounds.
	ck.r3CollectImpliedOutlivesFromType(selfTy, mod, addEdge)

	// Transitive closure.
	changed := true
	for changed {
		changed = false
		for a, outs := range g {
			for b := range outs {
				for c := range g[b] {
					if !g[a][c] {
						g[a][c] = true
						changed = true
					}
				}
			}
		}
	}
	return g
}

func (ck *checker) r3CollectImpliedOutlivesFromType(t syntax.Type, mod *Module, addEdge func(a, b string)) {
	if t == nil {
		return
	}
	switch t := t.(type) {
	case *syntax.ParenType:
		ck.r3CollectImpliedOutlivesFromType(t.Elem, mod, addEdge)
	case *syntax.RefType:
		if t.Lifetime != "" && t.Lifetime != "'_" {
			// `&'a T` implies every free lifetime inside T outlives `'a` (well-formedness of `&'a T`).
			for innerLt := range r3FreeLifetimesInType(t.Elem, nil) {
				addEdge(innerLt, t.Lifetime)
			}
		}
		ck.r3CollectImpliedOutlivesFromType(t.Elem, mod, addEdge)
	case *syntax.PtrType:
		ck.r3CollectImpliedOutlivesFromType(t.Elem, mod, addEdge)
	case *syntax.SliceType:
		ck.r3CollectImpliedOutlivesFromType(t.Elem, mod, addEdge)
	case *syntax.ArrayType:
		ck.r3CollectImpliedOutlivesFromType(t.Elem, mod, addEdge)
	case *syntax.TupleType:
		for _, el := range t.Elems {
			ck.r3CollectImpliedOutlivesFromType(el, mod, addEdge)
		}
	case *syntax.PathType:
		if t.Path == nil || t.Path.QSelf != nil || len(t.Path.Segments) == 0 {
			return
		}
		last := t.Path.Segments[len(t.Path.Segments)-1]
		if last.Args == nil {
			return
		}
		var argLts []string
		for _, a := range last.Args.Args {
			if a.Lifetime != "" {
				argLts = append(argLts, a.Lifetime)
			}
			if a.Type != nil {
				ck.r3CollectImpliedOutlivesFromType(a.Type, mod, addEdge)
			}
		}
		// ADT-definition implied outlives bounds (e.g. `struct Foo<'a, 'b: 'a>`).
		if len(argLts) >= 2 {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(t.Path, nsType, mod, nil) })
			if td, ok := ent.(*TypeDef); ok && td != nil && td.Item != nil {
				if ag := r3ItemGenerics(td.Item); ag != nil {
					ltMap := map[string]string{}
					li := 0
					for _, p := range ag.Params {
						if p.Kind == syntax.LifetimeParam {
							if li < len(argLts) {
								ltMap[p.Name] = argLts[li]
							}
							li++
						}
					}
					for _, p := range ag.Params {
						if p.Kind == syntax.LifetimeParam {
							for _, b := range p.Bounds {
								if a, ok1 := ltMap[p.Name]; ok1 {
									if b2, ok2 := ltMap[b.Lifetime]; ok2 {
										addEdge(a, b2)
									}
								}
							}
						}
					}
					for _, w := range ag.Where {
						if w.Lifetime != "" {
							for _, b := range w.Bounds {
								if a, ok1 := ltMap[w.Lifetime]; ok1 {
									if b2, ok2 := ltMap[b.Lifetime]; ok2 {
										addEdge(a, b2)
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

func r3OutlivesProves(g map[string]map[string]bool, a, b string) bool {
	if a == "'static" || a == b {
		return true
	}
	return g[a] != nil && g[a][b]
}

// ===========================================================================
// Batch 3: E0311, E0310, E0271, E0275
// ===========================================================================

func (ck *checker) r3CheckBatch3(f *syntax.File) {
	if f == nil {
		return
	}
	ck.r3CheckAutoTraitProjectionCycleE0275(f)
	ck.r3WalkBatch3Items(f.Items, ck.mod, nil, nil, nil)
}

func (ck *checker) r3WalkBatch3Items(items []syntax.Item, mod *Module, curImpl *syntax.ImplItem, curTrait *syntax.TraitItem, outerGens []*syntax.Generics) {
	savedMod := ck.mod
	ck.mod = mod
	defer func() { ck.mod = savedMod }()

	for _, it := range items {
		if it == nil || !ck.in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		switch it := it.(type) {
		case *syntax.ModItem:
			if it.Inline {
				childMod := mod
				if mod != nil {
					if cm, ok := mod.Types[it.Name].(*Module); ok {
						childMod = cm
					}
				}
				ck.r3WalkBatch3Items(it.Items, childMod, nil, nil, nil)
			}
		case *syntax.ImplItem:
			gens := append(append([]*syntax.Generics(nil), outerGens...), &it.Generics)
			ck.r3WalkBatch3Items(it.Items, mod, it, nil, gens)
		case *syntax.TraitItem:
			gens := append(append([]*syntax.Generics(nil), outerGens...), &it.Generics)
			ck.r3WalkBatch3Items(it.Items, mod, nil, it, gens)
		case *syntax.FnItem:
			if it.Body != nil {
				gens := append(append([]*syntax.Generics(nil), outerGens...), &it.Sig.Generics)
				ck.r3CheckFnBodyBatch3(it, curImpl, curTrait, mod, gens)
			}
		}
	}
}

func (ck *checker) r3CheckFnBodyBatch3(fn *syntax.FnItem, curImpl *syntax.ImplItem, curTrait *syntax.TraitItem, mod *Module, gens []*syntax.Generics) {
	if fn == nil || fn.Body == nil {
		return
	}
	// Collect generic type parameters in scope that do NOT have a `'static` bound.
	freeTyParams := r3NonStaticTypeParams(gens)
	// Map parameter names to their written syntax types (including `self`).
	varTypes := map[string]syntax.Type{}
	if fn.Sig.SelfParam != nil && curImpl != nil {
		if fn.Sig.SelfParam.Type != nil {
			varTypes["self"] = fn.Sig.SelfParam.Type
		} else if fn.Sig.SelfParam.Ref {
			varTypes["self"] = &syntax.RefType{Lifetime: fn.Sig.SelfParam.Lifetime, Mut: fn.Sig.SelfParam.Mut, Elem: curImpl.SelfTy}
		} else {
			varTypes["self"] = curImpl.SelfTy
		}
	}
	for _, p := range fn.Sig.Params {
		if id, ok := p.Pat.(*syntax.IdentPat); ok && id.Name != "" && id.Name != "_" {
			varTypes[id.Name] = p.Type
		}
	}
	// Also record local `let x: Ty = ...` and `let x = ...` written types/init exprs.
	varInits := map[string]syntax.Expr{}
	for _, st := range fn.Body.Stmts {
		if ls, ok := st.(*syntax.LetStmt); ok {
			if id, ok := ls.Pat.(*syntax.IdentPat); ok && id.Name != "" && id.Name != "_" {
				if ls.Type != nil {
					varTypes[id.Name] = ls.Type
				}
				if ls.Init != nil {
					varInits[id.Name] = ls.Init
				}
			}
		}
	}

	// E0311 checks (outlives against non-'static elided/invariant caller lifetime).
	if len(freeTyParams) > 0 {
		ck.r3CheckFnE0311(fn, curImpl, mod, gens, freeTyParams, varTypes)
		ck.r3CheckFnE0310(fn, curImpl, mod, gens, freeTyParams, varTypes, varInits)
	}
	// E0271 checks (Pin == Pin, RPIT assoc mismatch, closure return mismatch, impl method bound mismatch).
	ck.r3CheckFnE0271(fn, curImpl, mod, gens, varTypes, varInits)
	// E0275 checks (inductive blanket impl, recursive slice impl, occurs-check cycles).
	ck.r3CheckFnE0275(fn, mod, gens, varTypes, varInits)
}

func r3NonStaticTypeParams(gens []*syntax.Generics) map[string]bool {
	params := map[string]bool{}
	hasStatic := map[string]bool{}
	for _, g := range gens {
		if g == nil {
			continue
		}
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam && p.Name != "" {
				params[p.Name] = true
				for _, b := range p.Bounds {
					if b.Lifetime == "'static" {
						hasStatic[p.Name] = true
					}
				}
			}
		}
		for _, w := range g.Where {
			if pt, ok := r3UnwrapParen(w.Type).(*syntax.PathType); ok && pt.Path != nil && !pt.Path.Global && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
				for _, b := range w.Bounds {
					if b.Lifetime == "'static" {
						hasStatic[pt.Path.Segments[0].Name] = true
					}
				}
			}
		}
	}
	for k := range hasStatic {
		delete(params, k)
	}
	return params
}

// r3TypeParamImpliedByAnyRef checks whether type parameter T appears inside a
// reference `&T` / `&mut T` or ADT with lifetime in any of the given types.
func r3TypeParamMentionsInType(t syntax.Type, param string) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && !pt.Path.Global && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == param {
			found = true
			return false
		}
		return true
	})
	return found
}

// r3ADTHasInvariantLifetime reports whether the ltIdx-th lifetime parameter of
// user ADT `td` appears in an invariant position (`&mut ...` or `*mut ...`,
// recursively through fields).
func (ck *checker) r3ADTHasInvariantLifetime(td *TypeDef, ltIdx int, depth int) bool {
	if td == nil || td.Item == nil || depth > 5 {
		return false
	}
	g := r3ItemGenerics(td.Item)
	if g == nil {
		return false
	}
	ltName := ""
	li := 0
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			if li == ltIdx {
				ltName = p.Name
				break
			}
			li++
		}
	}
	if ltName == "" {
		return false
	}
	var fieldTypes []syntax.Type
	switch item := td.Item.(type) {
	case *syntax.StructItem:
		for _, f := range item.Fields {
			if ck.in.cfgAttrs(f.Attrs) {
				fieldTypes = append(fieldTypes, f.Type)
			}
		}
	case *syntax.EnumItem:
		for _, v := range item.Variants {
			if !ck.in.cfgAttrs(v.Attrs) {
				continue
			}
			for _, f := range v.Fields {
				if ck.in.cfgAttrs(f.Attrs) {
					fieldTypes = append(fieldTypes, f.Type)
				}
			}
		}
	}
	var walk func(t syntax.Type, underMut bool) bool
	walk = func(t syntax.Type, underMut bool) bool {
		if t == nil {
			return false
		}
		switch t := t.(type) {
		case *syntax.ParenType:
			return walk(t.Elem, underMut)
		case *syntax.RefType:
			if underMut && t.Lifetime == ltName {
				return true
			}
			return walk(t.Elem, underMut || t.Mut)
		case *syntax.PtrType:
			return walk(t.Elem, underMut || t.Mut)
		case *syntax.SliceType:
			return walk(t.Elem, underMut)
		case *syntax.ArrayType:
			return walk(t.Elem, underMut)
		case *syntax.TupleType:
			for _, el := range t.Elems {
				if walk(el, underMut) {
					return true
				}
			}
		case *syntax.PathType:
			if t.Path == nil || t.Path.QSelf != nil || len(t.Path.Segments) == 0 {
				return false
			}
			last := t.Path.Segments[len(t.Path.Segments)-1]
			if last.Args == nil {
				return false
			}
			// Check if ltName is passed to a nested ADT in an invariant lifetime slot or under mut.
			var subEnt any
			ck.quiet(func() { subEnt = ck.in.resolvePathIn(t.Path, nsType, td.Mod, nil) })
			subTd, _ := subEnt.(*TypeDef)
			argLtIdx := 0
			for _, a := range last.Args.Args {
				if a.Lifetime != "" {
					if a.Lifetime == ltName {
						if underMut {
							return true
						}
						if subTd != nil && ck.r3ADTHasInvariantLifetime(subTd, argLtIdx, depth+1) {
							return true
						}
					}
					argLtIdx++
				}
				if a.Type != nil && walk(a.Type, underMut) {
					return true
				}
			}
		}
		return false
	}
	for _, ft := range fieldTypes {
		if walk(ft, false) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// E0311 checks

func (ck *checker) r3CheckFnE0311(fn *syntax.FnItem, curImpl *syntax.ImplItem, mod *Module, gens []*syntax.Generics, freeTyParams map[string]bool, varTypes map[string]syntax.Type) {
	// Rule 311-A: caller returns an elided ref (`&T`) derived from an elided ref param `x: &...`,
	// and tail-returns `callee::<..., T, ...>(x)` where `callee<'a, U: 'a>(&'a ...) -> &'a ...`.
	callerHasElidedRetRef := false
	if rt, ok := r3UnwrapParen(fn.Sig.Ret).(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
		callerHasElidedRetRef = true
	}
	elidedRefParams := map[string]bool{}
	for _, p := range fn.Sig.Params {
		if id, ok := p.Pat.(*syntax.IdentPat); ok && id.Name != "" {
			if rt, ok := r3UnwrapParen(p.Type).(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
				elidedRefParams[id.Name] = true
			}
		}
	}
	if callerHasElidedRetRef && len(elidedRefParams) > 0 {
		for _, retExpr := range r3ReturnExprs(fn.Body) {
			ce, ok := retExpr.(*syntax.CallExpr)
			if !ok {
				continue
			}
			pe, ok := ce.Fn.(*syntax.PathExpr)
			if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
				continue
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, mod, nil) })
			callee, ok := ent.(*FnDef)
			if !ok || callee == nil || callee.Item == nil {
				continue
			}
			// Check if any arg is an elidedRefParam and callee binds a lifetime `'a` from that param to its return type,
			// AND a generic param `U: 'a` of callee is instantiated with `T` in freeTyParams!
			last := pe.Path.Segments[len(pe.Path.Segments)-1]
			if last.Args == nil {
				continue
			}
			var turboTypes []syntax.Type
			for _, a := range last.Args.Args {
				if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
					turboTypes = append(turboTypes, a.Type)
				}
			}
			var calleeTyParams []syntax.GenericParam
			for _, p := range callee.Item.Sig.Generics.Params {
				if p.Kind == syntax.TypeParam {
					calleeTyParams = append(calleeTyParams, p)
				}
			}
			// Find which callee lifetime appears in both a ref param (matched by elidedRefParams) and return type.
			retRef, ok := r3UnwrapParen(callee.Item.Sig.Ret).(*syntax.RefType)
			if !ok || retRef.Lifetime == "" || retRef.Lifetime == "'static" {
				continue
			}
			retLt := retRef.Lifetime
			matchedParam := false
			for i, arg := range ce.Args {
				if i >= len(callee.Item.Sig.Params) {
					break
				}
				if ape, ok := arg.(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 && elidedRefParams[ape.Path.Segments[0].Name] {
					if prt, ok := r3UnwrapParen(callee.Item.Sig.Params[i].Type).(*syntax.RefType); ok && prt.Lifetime == retLt {
						matchedParam = true
						break
					}
				}
			}
			if !matchedParam {
				continue
			}
			for i, tp := range calleeTyParams {
				if i >= len(turboTypes) {
					break
				}
				if !r3ParamOutlivesLifetimeInGenerics(&callee.Item.Sig.Generics, tp.Name, retLt) {
					continue
				}
				if tpt, ok := r3UnwrapParen(turboTypes[i]).(*syntax.PathType); ok && tpt.Path != nil && !tpt.Path.Global && tpt.Path.QSelf == nil && len(tpt.Path.Segments) == 1 {
					tName := tpt.Path.Segments[0].Name
					if freeTyParams[tName] && !r3ParamMentionedInCallerParams(fn, tName) {
						ck.errorf(ce.Pos, "E0311", "the parameter type `%s` may not live long enough", tName)
					}
				}
			}
		}
	}

	// Rule 311-B: Invariant elided lifetime in method call `foo.bar(move |_| ... t ...)`
	// or function call `check_bound(arg, inv_lt)` where callee requires `U: 'a`.
	visitSyntax(fn.Body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.MethodCallExpr:
			ck.r3CheckMethodInvariantE0311(n, fn, mod, gens, freeTyParams, varTypes)
		case *syntax.CallExpr:
			ck.r3CheckCallInvariantE0311(n, fn, curImpl, mod, gens, freeTyParams, varTypes)
		}
		return true
	})
}

func (ck *checker) r3CheckMethodInvariantE0311(mc *syntax.MethodCallExpr, fn *syntax.FnItem, mod *Module, gens []*syntax.Generics, freeTyParams map[string]bool, varTypes map[string]syntax.Type) {
	// Check receiver `foo` has type `&Adt` / `Adt` where `Adt` has an invariant elided lifetime.
	recvPath, ok := mc.Recv.(*syntax.PathExpr)
	if !ok || recvPath.Path == nil || len(recvPath.Path.Segments) != 1 {
		return
	}
	recvSyn := varTypes[recvPath.Path.Segments[0].Name]
	if recvSyn == nil {
		return
	}
	adtTy := r3StripRefs(recvSyn)
	adtPt, ok := r3UnwrapParen(adtTy).(*syntax.PathType)
	if !ok || adtPt.Path == nil || adtPt.Path.QSelf != nil || len(adtPt.Path.Segments) == 0 {
		return
	}
	// Must have an elided lifetime (0 explicit lifetime args, or explicit `'_`).
	if !r3PathHasElidedLifetimeArg(adtPt.Path) {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(adtPt.Path, nsType, mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil || !ck.r3ADTHasInvariantLifetime(td, 0, 0) {
		return
	}
	// Find inherent method `mc.Method` on `td` whose impl declares `<'a>` and method requires `F: 'a`.
	for _, im := range td.Impls {
		if im == nil || im.Item == nil || im.Trait != nil {
			continue
		}
		implItem := im.Item
		implLt := r3FirstLifetimeParam(&implItem.Generics)
		if implLt == "" {
			continue
		}
		for _, sub := range implItem.Items {
			mfn, ok := sub.(*syntax.FnItem)
			if !ok || mfn.Name != mc.Method {
				continue
			}
			for argIdx, arg := range mc.Args {
				if argIdx >= len(mfn.Sig.Params) {
					break
				}
				cl, ok := arg.(*syntax.ClosureExpr)
				if !ok || !cl.Move {
					continue
				}
				// Check if param type is a generic param `F` with bound `F: implLt`.
				pPt, ok := r3UnwrapParen(mfn.Sig.Params[argIdx].Type).(*syntax.PathType)
				if !ok || pPt.Path == nil || len(pPt.Path.Segments) != 1 {
					continue
				}
				fParam := pPt.Path.Segments[0].Name
				if !r3ParamOutlivesLifetimeInGenerics(&mfn.Sig.Generics, fParam, implLt) {
					continue
				}
				// Check if `move` closure captures any variable `t` whose type is a `T` in freeTyParams!
				for vName := range r3CollectReferencedIdents(cl.Body) {
					if vSyn, ok := varTypes[vName]; ok {
						if tName := r3BareTypeParamName(vSyn, freeTyParams); tName != "" && !r3TypeParamMentionsInType(recvSyn, tName) {
							ck.errorf(cl.Pos, "E0311", "the parameter type `%s` may not live long enough", tName)
							return
						}
					}
				}
			}
		}
	}
}

func (ck *checker) r3CheckCallInvariantE0311(ce *syntax.CallExpr, fn *syntax.FnItem, curImpl *syntax.ImplItem, mod *Module, gens []*syntax.Generics, freeTyParams map[string]bool, varTypes map[string]syntax.Type) {
	pe, ok := ce.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, mod, nil) })
	callee, ok := ent.(*FnDef)
	if !ok || callee == nil || callee.Item == nil {
		return
	}
	if len(ce.Args) < 2 || len(callee.Item.Sig.Params) != len(ce.Args) {
		return
	}
	// Find callee pairs (paramA with type `A`, paramInv with type `Inv<'a>`) where `A: 'a`.
	calleeLts := map[string]bool{}
	for _, p := range callee.Item.Sig.Generics.Params {
		if p.Kind == syntax.LifetimeParam {
			calleeLts[p.Name] = true
		}
	}
	if len(calleeLts) == 0 {
		return
	}
	for i, pA := range callee.Item.Sig.Params {
		aPt, ok := r3UnwrapParen(pA.Type).(*syntax.PathType)
		if !ok || aPt.Path == nil || aPt.Path.Global || aPt.Path.QSelf != nil || len(aPt.Path.Segments) != 1 {
			continue
		}
		aParam := aPt.Path.Segments[0].Name
		// Check if ce.Args[i] is a variable of type `T` in freeTyParams.
		tName := r3ExprBareTypeParam(ce.Args[i], varTypes, freeTyParams)
		if tName == "" {
			continue
		}
		for j, pInv := range callee.Item.Sig.Params {
			if j == i {
				continue
			}
			invPt, ok := r3UnwrapParen(r3StripRefs(pInv.Type)).(*syntax.PathType)
			if !ok || invPt.Path == nil || invPt.Path.QSelf != nil || len(invPt.Path.Segments) == 0 {
				continue
			}
			invLast := invPt.Path.Segments[len(invPt.Path.Segments)-1]
			if invLast.Args == nil {
				continue
			}
			// Find which callee lifetime `'a` is passed in `Inv<'a>` and required by `A: 'a`.
			reqLt := ""
			ltSlot := 0
			for _, a := range invLast.Args.Args {
				if a.Lifetime != "" {
					if calleeLts[a.Lifetime] && r3ParamOutlivesLifetimeInGenerics(&callee.Item.Sig.Generics, aParam, a.Lifetime) {
						reqLt = a.Lifetime
						break
					}
					ltSlot++
				}
			}
			if reqLt == "" {
				continue
			}
			var invEnt any
			ck.quiet(func() { invEnt = ck.in.resolvePathIn(invPt.Path, nsType, callee.Mod, nil) })
			invTd, ok := invEnt.(*TypeDef)
			if !ok || invTd == nil || !ck.r3ADTHasInvariantLifetime(invTd, ltSlot, 0) {
				continue
			}
			// Now check if ce.Args[j] carries an elided caller/impl lifetime (e.g. `lt: Inv<'_>` or `self.0.0` where impl has `Elided<'_, X>`).
			if ck.r3ExprHasElidedExternalLifetime(ce.Args[j], varTypes, curImpl, mod) {
				// Make sure T doesn't appear inside that same argument's root type (implied outlives).
				if rootVar := r3ExprRootIdent(ce.Args[j]); rootVar != "" {
					if rootTy := varTypes[rootVar]; rootTy != nil && r3TypeParamMentionsInType(rootTy, tName) {
						// Only skip if rootTy actually links T to the same elided lifetime (e.g. `&'a T`).
						// For `MyTy<(A, &'a ())>` or `MyTy<Elided<'_, X>>`, `arg: A` is separate from `lt: Inv<'_>`!
						if rootVar != "self" {
							continue
						}
					}
				}
				ck.errorf(ce.Pos, "E0311", "the parameter type `%s` may not live long enough", tName)
				return
			}
		}
	}
}

func (ck *checker) r3ExprHasElidedExternalLifetime(e syntax.Expr, varTypes map[string]syntax.Type, curImpl *syntax.ImplItem, mod *Module) bool {
	if e == nil {
		return false
	}
	switch e := e.(type) {
	case *syntax.PathExpr:
		if e.Path != nil && len(e.Path.Segments) == 1 {
			if ty := varTypes[e.Path.Segments[0].Name]; ty != nil {
				return r3TypeContainsElidedLifetime(ty, mod, ck)
			}
		}
	case *syntax.FieldExpr:
		return ck.r3ExprHasElidedExternalLifetime(e.X, varTypes, curImpl, mod)
	}
	return false
}

func r3TypeContainsElidedLifetime(t syntax.Type, mod *Module, ck *checker) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		switch n := n.(type) {
		case *syntax.RefType:
			if n.Lifetime == "" || n.Lifetime == "'_" {
				found = true
				return false
			}
		case *syntax.PathType:
			if n.Path != nil && n.Path.QSelf == nil && len(n.Path.Segments) > 0 {
				last := n.Path.Segments[len(n.Path.Segments)-1]
				if last.Args != nil {
					for _, a := range last.Args.Args {
						if a.Lifetime == "'_" {
							found = true
							return false
						}
					}
				}
				if r3PathHasElidedLifetimeArg(n.Path) {
					var ent any
					ck.quiet(func() { ent = ck.in.resolvePathIn(n.Path, nsType, mod, nil) })
					if td, ok := ent.(*TypeDef); ok && td != nil && td.Item != nil && r3CountLifetimeParams(r3ItemGenerics(td.Item)) > 0 {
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

// ---------------------------------------------------------------------------
// E0310 checks

func (ck *checker) r3CheckFnE0310(fn *syntax.FnItem, curImpl *syntax.ImplItem, mod *Module, gens []*syntax.Generics, freeTyParams map[string]bool, varTypes map[string]syntax.Type, varInits map[string]syntax.Expr) {
	// Collect local traits/impls/aliases declared inside this fn body (for Rule 310-C).
	localTraits, localImpls, localAliases := r3CollectLocalTraitImpls(fn.Body)

	// Rule 310-C: user annotation `<(_,) as Tr>::Ty` or `Alias<_, _>` whose matching impl requires `T: 'static`.
	ck.r3CheckUserAnnotationE0310(fn.Body, mod, freeTyParams, varTypes, localTraits, localImpls, localAliases)

	visitSyntax(fn.Body, func(n any) bool {
		ce, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		pe, ok := ce.Fn.(*syntax.PathExpr)
		if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, mod, nil) })
		callee, ok := ent.(*FnDef)
		if !ok || callee == nil || callee.Item == nil {
			return true
		}

		// Rule 310-A: `f(data, identity)` where `f<T, S>(..., impl Fn(&T) -> S)` expects non-ref `S`.
		ck.r3CheckIdentityToHRTBFnE0310(ce, callee, mod, varTypes)

		// Rule 310-B: Closure passed to `for<'hr> Fn*(...)` calling method/fn requiring outer `T: 'hr`.
		ck.r3CheckClosureHRTBOutlivesE0310(ce, callee, mod, freeTyParams, varTypes)

		// Rule 310-D: `assert_static(opaque(move || { t; }).next())` where RPIT captures non-'static `T`.
		ck.r3CheckRPITCaptureStaticE0310(ce, callee, mod, freeTyParams, varTypes)

		return true
	})
}

func (ck *checker) r3CheckIdentityToHRTBFnE0310(ce *syntax.CallExpr, callee *FnDef, mod *Module, varTypes map[string]syntax.Type) {
	calleeTyParams := map[string]bool{}
	for _, p := range callee.Item.Sig.Generics.Params {
		if p.Kind == syntax.TypeParam {
			calleeTyParams[p.Name] = true
		}
	}
	for i, arg := range ce.Args {
		if i >= len(callee.Item.Sig.Params) {
			break
		}
		fnBounds := r3ParamFnTraitBounds(callee.Item.Sig.Params[i].Type, &callee.Item.Sig.Generics)
		if len(fnBounds) == 0 {
			continue
		}
		// Check if Fn bound takes a single elided/HRTB ref `&T` and returns a bare callee type param `S`.
		expectsRefToTyParam := false
		for _, fb := range fnBounds {
			if fb.Args != nil && fb.Args.Paren && len(fb.Args.Inputs) == 1 && fb.Args.Output != nil {
				if rt, ok := r3UnwrapParen(fb.Args.Inputs[0]).(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_" || fb.ForLts[rt.Lifetime]) {
					if opt, ok := r3UnwrapParen(fb.Args.Output).(*syntax.PathType); ok && opt.Path != nil && !opt.Path.Global && opt.Path.QSelf == nil && len(opt.Path.Segments) == 1 && calleeTyParams[opt.Path.Segments[0].Name] {
						expectsRefToTyParam = true
						break
					}
				}
			}
		}
		if !expectsRefToTyParam {
			continue
		}
		// Check if `arg` is `std::convert::identity` or a user `fn<U>(U) -> U`.
		ape, ok := arg.(*syntax.PathExpr)
		if !ok || ape.Path == nil || ape.Path.QSelf != nil || len(ape.Path.Segments) == 0 {
			continue
		}
		lastSeg := ape.Path.Segments[len(ape.Path.Segments)-1]
		var aEnt any
		ck.quiet(func() { aEnt = ck.in.resolvePathIn(ape.Path, nsValue, mod, nil) })
		if lastSeg.Name == "identity" {
			if afd, ok := aEnt.(*FnDef); ok && afd != nil && afd.Mod != nil && afd.Mod.Crate != ck.in.g.std {
				// User-defined fn named `identity`: fall through to check its signature.
			} else if _, isLocal := varTypes["identity"]; !isLocal {
				// `std::convert::identity` (native/std fn or unresolved std import).
				ck.errorf(arg.ExprPos(), "E0310", "the parameter type may not live long enough")
				return
			}
		}
		if afd, ok := aEnt.(*FnDef); ok && afd != nil && afd.Item != nil && len(afd.Item.Sig.Params) == 1 && afd.Item.Sig.Ret != nil {
			uParams := map[string]bool{}
			for _, p := range afd.Item.Sig.Generics.Params {
				if p.Kind == syntax.TypeParam {
					uParams[p.Name] = true
				}
			}
			inN := r3BareTypeParamName(afd.Item.Sig.Params[0].Type, uParams)
			outN := r3BareTypeParamName(afd.Item.Sig.Ret, uParams)
			if inN != "" && inN == outN {
				ck.errorf(arg.ExprPos(), "E0310", "the parameter type may not live long enough")
				return
			}
		}
	}
}

func (ck *checker) r3CheckClosureHRTBOutlivesE0310(ce *syntax.CallExpr, callee *FnDef, mod *Module, freeTyParams map[string]bool, varTypes map[string]syntax.Type) {
	for i, arg := range ce.Args {
		if i >= len(callee.Item.Sig.Params) {
			break
		}
		cl, ok := arg.(*syntax.ClosureExpr)
		if !ok {
			continue
		}
		fnBounds := r3ParamFnTraitBounds(callee.Item.Sig.Params[i].Type, &callee.Item.Sig.Generics)
		if len(fnBounds) == 0 {
			continue
		}
		for _, fb := range fnBounds {
			if fb.Args == nil || !fb.Args.Paren || len(fb.Args.Inputs) != len(cl.Params) {
				continue
			}
			// Map each closure param name to its expected input type + whether it has an explicit/elided HRTB lifetime.
			type clParamInfo struct {
				synTy  syntax.Type
				hrLts  map[string]bool
				argIdx int
			}
			clParams := map[string]clParamInfo{}
			for k, cp := range cl.Params {
				id, ok := cp.Pat.(*syntax.IdentPat)
				if !ok || id.Name == "" || id.Name == "_" {
					continue
				}
				inTy := fb.Args.Inputs[k]
				hrLts := map[string]bool{}
				for lt := range fb.ForLts {
					if r3CollectLifetimesInNode(inTy)[lt] {
						hrLts[lt] = true
					}
				}
				clParams[id.Name] = clParamInfo{synTy: inTy, hrLts: hrLts, argIdx: k}
			}
			// Walk closure body for method calls (`proof.outlives_hr::<T>()`) and function calls (`invoke2(value_ref, item)`).
			visitSyntax(cl.Body, func(n any) bool {
				switch n := n.(type) {
				case *syntax.MethodCallExpr:
					// Subcase B1: `proof.outlives_hr::<T>()` where `proof: Outlives<'hr, 'scope>` and `outlives_hr<U: 'hr>`.
					rpe, ok := n.Recv.(*syntax.PathExpr)
					if !ok || rpe.Path == nil || len(rpe.Path.Segments) != 1 {
						return true
					}
					info, ok := clParams[rpe.Path.Segments[0].Name]
					if !ok || len(info.hrLts) == 0 || (len(n.Args) == 0 && n.Turbo == nil) {
						return true
					}
					adtPt, ok := r3UnwrapParen(r3StripRefs(info.synTy)).(*syntax.PathType)
					if !ok || adtPt.Path == nil || adtPt.Path.QSelf != nil || len(adtPt.Path.Segments) == 0 {
						return true
					}
					last := adtPt.Path.Segments[len(adtPt.Path.Segments)-1]
					if last.Args == nil {
						return true
					}
					// Find which lifetime slot of `adt` holds a higher-ranked lifetime `'hr`.
					hrSlot := -1
					li := 0
					for _, a := range last.Args.Args {
						if a.Lifetime != "" {
							if info.hrLts[a.Lifetime] {
								hrSlot = li
								break
							}
							li++
						}
					}
					if hrSlot < 0 {
						return true
					}
					var adtEnt any
					ck.quiet(func() { adtEnt = ck.in.resolvePathIn(adtPt.Path, nsType, callee.Mod, nil) })
					td, ok := adtEnt.(*TypeDef)
					if !ok || td == nil {
						return true
					}
					// Respect ADT-definition implied outlives bounds: if an outer non-HRTB lifetime
					// in `Outlives<'hr, 'scope>` is bounded by `'scope: 'hr` on the struct definition,
					// then `T: 'scope` + `'scope: 'hr` implies `T: 'hr` (thread::scope pattern).
					if ck.r3ADTImpliesOuterOutlivesHR(td, hrSlot, last.Args, info.hrLts) {
						return true
					}
					for _, im := range td.Impls {
						if im == nil || im.Item == nil || im.Trait != nil {
							continue
						}
						implLt := r3NthLifetimeParam(&im.Item.Generics, hrSlot)
						if implLt == "" {
							continue
						}
						for _, sub := range im.Item.Items {
							mfn, ok := sub.(*syntax.FnItem)
							if !ok || mfn.Name != n.Method {
								continue
							}
							// Check turbofish args on `proof.outlives_hr::<T>()`.
							if n.Turbo != nil {
								var methodTyParams []syntax.GenericParam
								for _, p := range mfn.Sig.Generics.Params {
									if p.Kind == syntax.TypeParam {
										methodTyParams = append(methodTyParams, p)
									}
								}
								ti := 0
								for _, a := range n.Turbo.Args {
									if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
										continue
									}
									if ti < len(methodTyParams) && r3ParamOutlivesLifetimeInGenerics(&mfn.Sig.Generics, methodTyParams[ti].Name, implLt) {
										if tName := r3BareTypeParamName(a.Type, freeTyParams); tName != "" {
											ck.errorf(n.Pos, "E0310", "the parameter type `%s` may not live long enough", tName)
											return false
										}
									}
									ti++
								}
							}
						}
					}
				case *syntax.CallExpr:
					// Subcase B2: `invoke2(value_ref, item)` where `value_ref: &T` (elided `'r1`)
					// and `item: Cell<&Option<T::Item>>` (distinct elided `'r2`), and `invoke2<'a, T, U>(&T, Cell<&'a Option<U>>) where T: 'a`.
					if len(n.Args) < 2 {
						return true
					}
					cpe, ok := n.Fn.(*syntax.PathExpr)
					if !ok || cpe.Path == nil || cpe.Path.QSelf != nil || len(cpe.Path.Segments) == 0 {
						return true
					}
					var cEnt any
					ck.quiet(func() { cEnt = ck.in.resolvePathIn(cpe.Path, nsValue, mod, nil) })
					subCallee, ok := cEnt.(*FnDef)
					if !ok || subCallee == nil || subCallee.Item == nil || len(subCallee.Item.Sig.Params) != len(n.Args) {
						return true
					}
					// Check for (argA = clParam with `&T`, argB = different clParam with elided `&...` NOT mentioning bare `T`)
					// where subCallee requires `ParamOfA: 'a` and `'a` is the lifetime inside `ParamOfB`.
					for ai := 0; ai < len(n.Args); ai++ {
						ap, ok := n.Args[ai].(*syntax.PathExpr)
						if !ok || ap.Path == nil || len(ap.Path.Segments) != 1 {
							continue
						}
						infoA, ok := clParams[ap.Path.Segments[0].Name]
						if !ok {
							continue
						}
						// infoA.synTy should be `&T` where T is a callee type param instantiated with an outer freeTyParam.
						refA, ok := r3UnwrapParen(infoA.synTy).(*syntax.RefType)
						if !ok {
							continue
						}
						// Map callee type param of `refA.Elem` to caller arg type (e.g. `twice(value, ...)` where `value: T`).
						outerT := ck.r3ResolveCalleeParamToCallerTypeParam(refA.Elem, ce, callee, varTypes, freeTyParams)
						if outerT == "" {
							continue
						}
						// Match subCallee param `ai` (`&P`) to get `P`.
						subRefA, ok := r3UnwrapParen(subCallee.Item.Sig.Params[ai].Type).(*syntax.RefType)
						if !ok {
							continue
						}
						subTyParams := map[string]bool{}
						for _, p := range subCallee.Item.Sig.Generics.Params {
							if p.Kind == syntax.TypeParam {
								subTyParams[p.Name] = true
							}
						}
						pName := r3BareTypeParamName(subRefA.Elem, subTyParams)
						if pName == "" {
							continue
						}
						for bi := 0; bi < len(n.Args); bi++ {
							if bi == ai {
								continue
							}
							bp, ok := n.Args[bi].(*syntax.PathExpr)
							if !ok || bp.Path == nil || len(bp.Path.Segments) != 1 {
								continue
							}
							infoB, ok := clParams[bp.Path.Segments[0].Name]
							if !ok {
								continue
							}
							// Check if infoB has an elided reference lifetime (distinct from infoA's elided lifetime!).
							if !r3TypeHasElidedRef(infoB.synTy) {
								continue
							}
							// Check if subCallee param `bi` mentions a lifetime `'a` that `pName` must outlive (`P: 'a`),
							// while `subRefA` does NOT have lifetime `'a`!
							for lt := range r3CollectLifetimesInNode(subCallee.Item.Sig.Params[bi].Type) {
								if lt == "'static" || lt == "'_" || lt == subRefA.Lifetime {
									continue
								}
								if r3ParamOutlivesLifetimeInGenerics(&subCallee.Item.Sig.Generics, pName, lt) {
									// Verify `infoB.synTy` does NOT mention bare `refA.Elem` directly (only e.g. `T::Item`).
									if !r3TypeMentionsBareIdentNotAssocBase(infoB.synTy, r3BarePathName(refA.Elem)) {
										ck.errorf(n.Pos, "E0310", "the parameter type `%s` may not live long enough", outerT)
										return false
									}
								}
							}
						}
					}
				}
				return true
			})
		}
	}
}

func (ck *checker) r3CheckUserAnnotationE0310(body *syntax.BlockExpr, mod *Module, freeTyParams map[string]bool, varTypes map[string]syntax.Type, localTraits map[string]*syntax.TraitItem, localImpls []*syntax.ImplItem, localAliases map[string]*syntax.TypeAliasItem) {
	if len(localTraits) == 0 && len(localImpls) == 0 {
		return
	}
	// Check `let _: Ty = val;` and `Some::<Ty>(val)` and `|| -> Ty { val }`.
	checkPair := func(annTy syntax.Type, valExpr syntax.Expr, pos syntax.Pos) {
		if annTy == nil || valExpr == nil {
			return
		}
		// Unpack local type alias `Alias<_, _>` -> `(<(X, Y) as Tr>::Ty, X)`.
		expanded := r3ExpandLocalAlias(annTy, localAliases)
		// Check tuple pair `(<(X, Y) as Tr>::Ty, X)` vs `(a, 0u8)` or direct `<(_,) as Tr>::Ty` vs `a`.
		if tt, ok := r3UnwrapParen(expanded).(*syntax.TupleType); ok {
			if te, ok := valExpr.(*syntax.TupleExpr); ok && len(tt.Elems) == len(te.Elems) && len(tt.Elems) == 2 {
				// Find concrete discriminator in elem 1 (e.g. `0u8` vs `0i8`) and projection in elem 0.
				discTy := r3LiteralSuffixType(te.Elems[1])
				tName := r3ExprBareTypeParam(te.Elems[0], varTypes, freeTyParams)
				if tName != "" && discTy != "" {
					if pt, ok := r3UnwrapParen(tt.Elems[0]).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf != nil && pt.Path.QTrait != nil {
						trName := pt.Path.QTrait.Segments[len(pt.Path.QTrait.Segments)-1].Name
						if r3MatchingLocalImplRequiresStatic(trName, discTy, 2, localImpls) {
							ck.errorf(pos, "E0310", "the parameter type `%s` may not live long enough", tName)
						}
					}
				}
			}
			return
		}
		if pt, ok := r3UnwrapParen(expanded).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf != nil && pt.Path.QTrait != nil {
			tName := r3ExprBareTypeParam(valExpr, varTypes, freeTyParams)
			if tName == "" {
				return
			}
			trName := pt.Path.QTrait.Segments[len(pt.Path.QTrait.Segments)-1].Name
			if r3MatchingLocalImplRequiresStatic(trName, "", 1, localImpls) {
				ck.errorf(pos, "E0310", "the parameter type `%s` may not live long enough", tName)
			}
		}
	}
	visitSyntax(body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.LetStmt:
			if n.Type != nil && n.Init != nil {
				checkPair(n.Type, n.Init, n.Pos)
			}
		case *syntax.CallExpr:
			if pe, ok := n.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 && len(n.Args) == 1 {
				last := pe.Path.Segments[len(pe.Path.Segments)-1]
				if last.Args != nil {
					for _, a := range last.Args.Args {
						if a.Type != nil && a.AssocName == "" {
							checkPair(a.Type, n.Args[0], n.Pos)
							break
						}
					}
				}
			}
		case *syntax.ClosureExpr:
			if n.Ret != nil && n.Body != nil {
				if be, ok := n.Body.(*syntax.BlockExpr); ok {
					for _, re := range r3ReturnExprs(be) {
						checkPair(n.Ret, re, n.Pos)
					}
				} else {
					checkPair(n.Ret, n.Body, n.Pos)
				}
			}
		}
		return true
	})
}

func (ck *checker) r3CheckRPITCaptureStaticE0310(ce *syntax.CallExpr, callee *FnDef, mod *Module, freeTyParams map[string]bool, varTypes map[string]syntax.Type) {
	// Check if callee requires `T: 'static` on param `i`.
	for i, arg := range ce.Args {
		if i >= len(callee.Item.Sig.Params) {
			break
		}
		pTy := callee.Item.Sig.Params[i].Type
		pPt, ok := r3UnwrapParen(pTy).(*syntax.PathType)
		if !ok || pPt.Path == nil || len(pPt.Path.Segments) != 1 {
			continue
		}
		if !r3ParamOutlivesLifetimeInGenerics(&callee.Item.Sig.Generics, pPt.Path.Segments[0].Name, "'static") {
			continue
		}
		// Check if `arg` (peeling `.next()` / method calls) calls a generic RPIT fn passing a move closure/async block capturing a freeTyParam!
		if ck.r3ExprCapturesNonStaticViaRPIT(arg, mod, freeTyParams, varTypes, 0) {
			ck.errorf(ce.Pos, "E0310", "the associated type may not live long enough")
			return
		}
	}
}

func (ck *checker) r3ExprCapturesNonStaticViaRPIT(e syntax.Expr, mod *Module, freeTyParams map[string]bool, varTypes map[string]syntax.Type, depth int) bool {
	if e == nil || depth > 8 {
		return false
	}
	switch e := e.(type) {
	case *syntax.ParenExpr:
		return ck.r3ExprCapturesNonStaticViaRPIT(e.X, mod, freeTyParams, varTypes, depth+1)
	case *syntax.MethodCallExpr:
		return ck.r3ExprCapturesNonStaticViaRPIT(e.Recv, mod, freeTyParams, varTypes, depth+1)
	case *syntax.CallExpr:
		pe, ok := e.Fn.(*syntax.PathExpr)
		if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
			return false
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, mod, nil) })
		fd, ok := ent.(*FnDef)
		if !ok || fd == nil || fd.Item == nil {
			return false
		}
		// Check if fd returns `impl Trait` (without explicit `+ 'static`) and takes a generic param `F`.
		it, ok := r3UnwrapParen(fd.Item.Sig.Ret).(*syntax.ImplTraitType)
		if !ok || it == nil {
			return false
		}
		for _, b := range it.Bounds {
			if b.Lifetime == "'static" {
				return false
			}
		}
		for idx, a := range e.Args {
			if idx >= len(fd.Item.Sig.Params) {
				break
			}
			// Must correspond to a generic type parameter of `fd`.
			fdParams := map[string]bool{}
			for _, gp := range fd.Item.Sig.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					fdParams[gp.Name] = true
				}
			}
			if r3BareTypeParamName(fd.Item.Sig.Params[idx].Type, fdParams) == "" {
				continue
			}
			if ck.r3ArgCapturesNonStatic(a, mod, freeTyParams, varTypes, depth+1) {
				return true
			}
		}
	}
	return false
}

func (ck *checker) r3ArgCapturesNonStatic(e syntax.Expr, mod *Module, freeTyParams map[string]bool, varTypes map[string]syntax.Type, depth int) bool {
	if e == nil || depth > 8 {
		return false
	}
	switch e := e.(type) {
	case *syntax.ClosureExpr:
		for v := range r3CollectReferencedIdents(e.Body) {
			if ty, ok := varTypes[v]; ok && r3BareTypeParamName(ty, freeTyParams) != "" {
				return true
			}
		}
	case *syntax.BlockExpr:
		if e.Async {
			for v := range r3CollectReferencedIdents(e) {
				if ty, ok := varTypes[v]; ok && r3BareTypeParamName(ty, freeTyParams) != "" {
					return true
				}
			}
		}
	case *syntax.MethodCallExpr, *syntax.CallExpr:
		return ck.r3ExprCapturesNonStaticViaRPIT(e, mod, freeTyParams, varTypes, depth+1)
	}
	return false
}

// ---------------------------------------------------------------------------
// E0271 checks

func (ck *checker) r3CheckFnE0271(fn *syntax.FnItem, curImpl *syntax.ImplItem, mod *Module, gens []*syntax.Generics, varTypes map[string]syntax.Type, varInits map[string]syntax.Expr) {
	// Rule 271-B: `fn frob<A, B>(pair: impl Pair<Left = A>) -> impl Pair<Left = A, Right = B>`
	// returning `(left, right)` where `let (left, right) = pair.split();`.
	ck.r3CheckRPITAssocMismatchE0271(fn, mod, gens)

	// Rule 271-C1: Trait impl method calling `self.method(arg)` where trait method has
	// `for<'b> &'b I: Iterator<Item = ...>` that impl method omits.
	if curImpl != nil && curImpl.Trait != nil {
		ck.r3CheckImplWeakenedAssocBoundCallE0271(fn, curImpl, mod)
	}

	visitSyntax(fn.Body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.BinaryExpr:
			// Rule 271-A: `Pin::new(Apple) == Rc::pin(Apple)` where `Apple: PartialEq<Rc<Apple>>` but `Rc<Apple>::Target = Apple`.
			if n.Op == "==" || n.Op == "!=" {
				ck.r3CheckPinPartialEqE0271(n, mod, varTypes, varInits)
			}
		case *syntax.MethodCallExpr:
			// Rule 271-C2: `Unit2.m(L { f: |x| { ... Unit4 } })` where `L<T>: T0` requires `T: FnMut(A) -> Unit3`.
			ck.r3CheckClosureStructRetMismatchE0271(n, mod)
		}
		return true
	})
}

func (ck *checker) r3CheckPinPartialEqE0271(be *syntax.BinaryExpr, mod *Module, varTypes map[string]syntax.Type, varInits map[string]syntax.Expr) {
	pInner := ck.r3ExtractPinPointerType(be.L, mod, varTypes, varInits)
	qInner := ck.r3ExtractPinPointerType(be.R, mod, varTypes, varInits)
	if pInner == nil || qInner == nil {
		return
	}
	pTarget := ck.r3ResolveDerefTarget(pInner, mod)
	qTarget := ck.r3ResolveDerefTarget(qInner, mod)
	if pTarget == nil || qTarget == nil || pTarget.Mod == nil || pTarget.Mod.Crate == ck.in.g.std {
		return
	}
	// Check PartialEq impls for `pTarget`: if it has user PartialEq impls and NONE accepts `qTarget` -> E0271!
	peqTd := ck.r3LookupStdTrait("PartialEq")
	if peqTd == nil {
		return
	}
	hasAnyPeqImpl := false
	for _, im := range peqTd.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		// Skip blanket impls `impl<T> PartialEq... for T`.
		if r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			continue
		}
		selfTd := ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod)
		if selfTd != pTarget {
			continue
		}
		hasAnyPeqImpl = true
		// Check RHS arg of `PartialEq<Rhs>` (default is `Self`, i.e., `pTarget`).
		rhsTy := im.Item.SelfTy
		if im.Item.Trait != nil && len(im.Item.Trait.Segments) > 0 {
			last := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
			if last.Args != nil {
				for _, a := range last.Args.Args {
					if a.Type != nil && a.AssocName == "" {
						rhsTy = a.Type
						break
					}
				}
			}
		}
		if r3IsBareImplTypeParam(rhsTy, &im.Item.Generics) {
			return // generic RHS could match qTarget
		}
		if ck.r3ResolvePathTypeDef(rhsTy, im.Mod) == qTarget {
			return // matches!
		}
	}
	// Also check `#[derive(PartialEq)]` on `pTarget`.
	if pTarget.Item != nil && r3HasDerive(itemAttrs(pTarget.Item), "PartialEq") && pTarget == qTarget {
		return
	}
	if hasAnyPeqImpl {
		ck.errorf(be.Pos, "E0271", "type mismatch resolving `Deref::Target` in `Pin` comparison")
	}
}

type r3PinPtrInfo struct {
	wrapper string   // "", "Rc", "Box", "Arc", "&"
	td      *TypeDef // underlying user TypeDef
}

func (ck *checker) r3ExtractPinPointerType(e syntax.Expr, mod *Module, varTypes map[string]syntax.Type, varInits map[string]syntax.Expr) *r3PinPtrInfo {
	ce, ok := e.(*syntax.CallExpr)
	if !ok || len(ce.Args) != 1 {
		return nil
	}
	pe, ok := ce.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
		return nil
	}
	recv := pe.Path.Segments[len(pe.Path.Segments)-2].Name
	meth := pe.Path.Segments[len(pe.Path.Segments)-1].Name
	if recv == "Pin" && meth == "new" {
		if td := ck.r3ExprConcreteUserTypeDef(ce.Args[0], mod, varTypes); td != nil {
			return &r3PinPtrInfo{wrapper: "", td: td}
		}
	}
	if (recv == "Rc" || recv == "Box" || recv == "Arc") && meth == "pin" {
		if td := ck.r3ExprConcreteUserTypeDef(ce.Args[0], mod, varTypes); td != nil {
			return &r3PinPtrInfo{wrapper: recv, td: td}
		}
	}
	return nil
}

func (ck *checker) r3ResolveDerefTarget(info *r3PinPtrInfo, mod *Module) *TypeDef {
	if info == nil || info.td == nil {
		return nil
	}
	if info.wrapper == "Rc" || info.wrapper == "Box" || info.wrapper == "Arc" {
		return info.td
	}
	derefTd := ck.r3LookupStdTrait("Deref")
	if derefTd == nil {
		return nil
	}
	for _, im := range derefTd.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) == info.td {
			for _, sub := range im.Item.Items {
				if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == "Target" && ta.Type != nil {
					return ck.r3ResolvePathTypeDef(ta.Type, im.Mod)
				}
			}
		}
	}
	return nil
}

func (ck *checker) r3CheckRPITAssocMismatchE0271(fn *syntax.FnItem, mod *Module, gens []*syntax.Generics) {
	retIT, ok := r3UnwrapParen(fn.Sig.Ret).(*syntax.ImplTraitType)
	if !ok || retIT == nil || len(retIT.Bounds) == 0 {
		return
	}
	// Find expected associated type bindings `Assoc = ExpectedParam` on return `impl Trait<...>`.
	var retTrait *TraitDef
	expectedAssocs := map[string]string{}
	fnTyParams := map[string]bool{}
	for _, g := range gens {
		if g == nil {
			continue
		}
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam {
				fnTyParams[p.Name] = true
			}
		}
	}
	for _, b := range retIT.Bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
		tr, ok := ent.(*TraitDef)
		if !ok || tr == nil || tr.Item == nil {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Args == nil {
			continue
		}
		for _, a := range last.Args.Args {
			if a.AssocName != "" && a.Type != nil {
				if name := r3BareTypeParamName(a.Type, fnTyParams); name != "" {
					retTrait = tr
					expectedAssocs[a.AssocName] = name
				}
			}
		}
	}
	if retTrait == nil || len(expectedAssocs) == 0 {
		return
	}

	// Track APIT parameters `pair: impl Trait<Left = A>` and which assocs they constrain!
	type apitParam struct {
		tr          *TraitDef
		constrained map[string]string // assocName -> paramName
	}
	apitParams := map[string]*apitParam{}
	for _, p := range fn.Sig.Params {
		id, ok := p.Pat.(*syntax.IdentPat)
		if !ok || id.Name == "" {
			continue
		}
		pit, ok := r3UnwrapParen(p.Type).(*syntax.ImplTraitType)
		if !ok || pit == nil {
			continue
		}
		for _, b := range pit.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
			tr, ok := ent.(*TraitDef)
			if !ok || tr != retTrait {
				continue
			}
			cm := map[string]string{}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args != nil {
				for _, a := range last.Args.Args {
					if a.AssocName != "" && a.Type != nil {
						if name := r3BareTypeParamName(a.Type, fnTyParams); name != "" {
							cm[a.AssocName] = name
						}
					}
				}
			}
			apitParams[id.Name] = &apitParam{tr: tr, constrained: cm}
		}
	}
	if len(apitParams) == 0 {
		return
	}

	// Track destructured bindings `let (left, right) = pair.split();` -> `right` comes from `pair`'s unconstrained assoc `Right`!
	unconstrainedVar := map[string]string{} // localVar -> assocName
	for _, st := range fn.Body.Stmts {
		ls, ok := st.(*syntax.LetStmt)
		if !ok || ls.Init == nil {
			continue
		}
		mc, ok := ls.Init.(*syntax.MethodCallExpr)
		if !ok {
			continue
		}
		rpe, ok := mc.Recv.(*syntax.PathExpr)
		if !ok || rpe.Path == nil || len(rpe.Path.Segments) != 1 {
			continue
		}
		ap := apitParams[rpe.Path.Segments[0].Name]
		if ap == nil {
			continue
		}
		// Find method signature on `retTrait` returning `(Self::Assoc1, Self::Assoc2, ...)`.
		for _, sub := range retTrait.Item.Items {
			mfn, ok := sub.(*syntax.FnItem)
			if !ok || mfn.Name != mc.Method {
				continue
			}
			if rtt, ok := r3UnwrapParen(mfn.Sig.Ret).(*syntax.TupleType); ok {
				if tp, ok := ls.Pat.(*syntax.TuplePat); ok && len(tp.Elems) == len(rtt.Elems) {
					for i, elemPat := range tp.Elems {
						id, ok := elemPat.(*syntax.IdentPat)
						if !ok || id.Name == "" {
							continue
						}
						if assoc := r3SelfAssocName(rtt.Elems[i]); assoc != "" {
							if _, constrained := ap.constrained[assoc]; !constrained {
								unconstrainedVar[id.Name] = assoc
							}
						}
					}
				}
			}
		}
	}
	if len(unconstrainedVar) == 0 {
		return
	}

	// Check if any return expr returns a tuple `(left, right)` where `retTrait` has a tuple impl
	// mapping elem `i` to an assoc constrained in `expectedAssocs`!
	for _, re := range r3ReturnExprs(fn.Body) {
		te, ok := re.(*syntax.TupleExpr)
		if !ok {
			continue
		}
		for _, im := range retTrait.Impls {
			if im == nil || im.Item == nil {
				continue
			}
			stt, ok := r3UnwrapParen(im.Item.SelfTy).(*syntax.TupleType)
			if !ok || len(stt.Elems) != len(te.Elems) {
				continue
			}
			// Map impl type param -> tuple element index.
			paramIdx := map[string]int{}
			for i, el := range stt.Elems {
				if name := r3BarePathName(el); name != "" {
					paramIdx[name] = i
				}
			}
			for _, sub := range im.Item.Items {
				ta, ok := sub.(*syntax.TypeAliasItem)
				if !ok || ta.Type == nil {
					continue
				}
				if _, wantExpected := expectedAssocs[ta.Name]; !wantExpected {
					continue
				}
				if idx, ok := paramIdx[r3BarePathName(ta.Type)]; ok && idx < len(te.Elems) {
					if epe, ok := te.Elems[idx].(*syntax.PathExpr); ok && epe.Path != nil && len(epe.Path.Segments) == 1 {
						if _, isUnconstrained := unconstrainedVar[epe.Path.Segments[0].Name]; isUnconstrained {
							ck.errorf(typePos(fn.Sig.Ret), "E0271", "type mismatch resolving associated type `%s`", ta.Name)
							return
						}
					}
				}
			}
		}
	}
}

func (ck *checker) r3CheckImplWeakenedAssocBoundCallE0271(fn *syntax.FnItem, curImpl *syntax.ImplItem, mod *Module) {
	var trEnt any
	ck.quiet(func() { trEnt = ck.in.resolvePathIn(curImpl.Trait, nsType, mod, nil) })
	tr, ok := trEnt.(*TraitDef)
	if !ok || tr == nil || tr.Item == nil {
		return
	}
	var traitFn *syntax.FnItem
	for _, sub := range tr.Item.Items {
		if f, ok := sub.(*syntax.FnItem); ok && f.Name == fn.Name {
			traitFn = f
			break
		}
	}
	if traitFn == nil {
		return
	}
	// Check if traitFn has a `where for<'b> &'b I: Iterator<Item = ...>` that `fn` omits.
	hasTraitAssocConstraint := false
	for _, w := range traitFn.Sig.Generics.Where {
		for _, b := range w.Bounds {
			if b.Trait != nil && len(b.Trait.Segments) > 0 {
				last := b.Trait.Segments[len(b.Trait.Segments)-1]
				if last.Args != nil {
					for _, a := range last.Args.Args {
						if a.AssocName != "" && a.Type != nil {
							hasTraitAssocConstraint = true
						}
					}
				}
			}
		}
	}
	if !hasTraitAssocConstraint {
		return
	}
	hasImplAssocConstraint := false
	for _, w := range fn.Sig.Generics.Where {
		for _, b := range w.Bounds {
			if b.Trait != nil && len(b.Trait.Segments) > 0 {
				last := b.Trait.Segments[len(b.Trait.Segments)-1]
				if last.Args != nil {
					for _, a := range last.Args.Args {
						if a.AssocName != "" && a.Type != nil {
							hasImplAssocConstraint = true
						}
					}
				}
			}
		}
	}
	if hasImplAssocConstraint {
		return
	}
	// Inside `fn.Body`, calling `self.<fn.Name>(...)` triggers E0271 when trait's assoc constraint isn't satisfied!
	visitSyntax(fn.Body, func(n any) bool {
		if mc, ok := n.(*syntax.MethodCallExpr); ok && mc.Method == fn.Name {
			if pe, ok := mc.Recv.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "self" {
				ck.errorf(mc.Pos, "E0271", "type mismatch resolving associated type in trait method bound")
				return false
			}
		}
		return true
	})
}

func (ck *checker) r3CheckClosureStructRetMismatchE0271(mc *syntax.MethodCallExpr, mod *Module) {
	// Look for arguments that are struct literals `L { f: |...| { ... Unit4 } }` passed to a method
	// expecting `F: Trait<...>`, where the ONLY impl of `Trait` for `L<T>` requires `T: Fn*(...) -> Unit3`.
	for _, arg := range mc.Args {
		se, ok := arg.(*syntax.StructExpr)
		if !ok || se.Path == nil || len(se.Fields) != 1 {
			continue
		}
		cl, ok := se.Fields[0].Value.(*syntax.ClosureExpr)
		if !ok {
			continue
		}
		// Find concrete user TypeDef returned by closure body.
		retTd := ck.r3ClosureDefiniteReturnTypeDef(cl, mod)
		if retTd == nil {
			continue
		}
		var sEnt any
		ck.quiet(func() { sEnt = ck.in.resolvePathIn(se.Path, nsType, mod, nil) })
		structTd, ok := sEnt.(*TypeDef)
		if !ok || structTd == nil {
			continue
		}
		// Find which method is being called on receiver's concrete TypeDef (via trait impl).
		recvTd := ck.r3ExprConcreteUserTypeDef(mc.Recv, mod, nil)
		if recvTd == nil {
			continue
		}
		// Look across user traits implemented for `recvTd` for method `mc.Method`.
		for _, traitDef := range ck.r3TraitsImplementedBy(recvTd) {
			if traitDef.Item == nil {
				continue
			}
			for _, sub := range traitDef.Item.Items {
				mfn, ok := sub.(*syntax.FnItem)
				if !ok || mfn.Name != mc.Method {
					continue
				}
				// Find trait bound on the generic param matching this argument.
				for _, w := range mfn.Sig.Generics.Where {
					for _, b := range w.Bounds {
						if b.Trait == nil {
							continue
						}
						var btEnt any
						ck.quiet(func() { btEnt = ck.in.resolvePathIn(b.Trait, nsType, traitDef.Mod, nil) })
						reqTr, ok := btEnt.(*TraitDef)
						if !ok || reqTr == nil {
							continue
						}
						// Check all impls of `reqTr` for `structTd`: if ALL require `T: Fn*(...) -> ExpectedRet`
						// where `ExpectedRet` is a concrete user TypeDef != `retTd` -> E0271!
						matchedImpls := 0
						mismatchedImpls := 0
						for _, im := range reqTr.Impls {
							if im == nil || im.Item == nil {
								continue
							}
							if ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) != structTd {
								continue
							}
							matchedImpls++
							if expRet := ck.r3ImplFnBoundConcreteRet(im, im.Mod); expRet != nil && expRet != retTd {
								mismatchedImpls++
							}
						}
						if matchedImpls > 0 && matchedImpls == mismatchedImpls {
							ck.errorf(se.Pos, "E0271", "type mismatch resolving closure return type: found `%s`", retTd.Name)
							return
						}
					}
				}
			}
		}
	}
}

// ---------------------------------------------------------------------------
// E0275 checks

func (ck *checker) r3CheckFnE0275(fn *syntax.FnItem, mod *Module, gens []*syntax.Generics, varTypes map[string]syntax.Type, varInits map[string]syntax.Expr) {
	// Rule 275-D1: Direct tuple/pointer assignment occurs-check (`subtype-recursion-limit.rs`).
	ck.r3CheckAssignOccursCycleE0275(fn.Body)

	visitSyntax(fn.Body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.CallExpr:
			// Rule 275-A: `wizard::<*mut ()>()` where `wizard<T: Magic>()` and `impl<T: Magic> Magic for T`.
			ck.r3CheckInductiveBlanketCallE0275(n, mod)
			// Rule 275-D2: `iso(left, right)` mutual closure Option<_> occurs-check.
			ck.r3CheckMutualClosureOccursCycleE0275(n, mod, varInits)
			// Rule 275-D3: `Race::new(|race| race.when())` method where-clause occurs-check.
			ck.r3CheckClosureMethodOccursCycleE0275(n, mod)
		case *syntax.MethodCallExpr:
			// Rule 275-B: `0.contains(bits)` where `impl<T, S> Set<&[T]> for S where S: Set<T>` has no base impl.
			ck.r3CheckRecursiveSliceMethodE0275(n, mod, varTypes)
		}
		return true
	})
}

// Rule 275-A: inductive self-recursive blanket impl `impl<T: Tr> Tr for T` instantiated at concrete type.
func (ck *checker) r3CheckInductiveBlanketCallE0275(ce *syntax.CallExpr, mod *Module) {
	pe, ok := ce.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
		return
	}
	last := pe.Path.Segments[len(pe.Path.Segments)-1]
	if last.Args == nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, mod, nil) })
	callee, ok := ent.(*FnDef)
	if !ok || callee == nil || callee.Item == nil {
		return
	}
	var turboTypes []syntax.Type
	for _, a := range last.Args.Args {
		if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
			turboTypes = append(turboTypes, a.Type)
		}
	}
	var calleeTyParams []syntax.GenericParam
	for _, p := range callee.Item.Sig.Generics.Params {
		if p.Kind == syntax.TypeParam {
			calleeTyParams = append(calleeTyParams, p)
		}
	}
	for i, tp := range calleeTyParams {
		if i >= len(turboTypes) {
			break
		}
		argTy := turboTypes[i]
		// Only concrete non-generic types (e.g. `*mut ()`, `i32`, concrete structs).
		if ck.r3ConcreteTypeKey(argTy, mod, nil, nil, nil, 0) == "" {
			continue
		}
		for _, b := range r3AllBoundsForParam(&callee.Item.Sig.Generics, tp.Name) {
			if b.Trait == nil {
				continue
			}
			var trEnt any
			ck.quiet(func() { trEnt = ck.in.resolvePathIn(b.Trait, nsType, callee.Mod, nil) })
			tr, ok := trEnt.(*TraitDef)
			if !ok || tr == nil || tr.Mod == nil || tr.Mod.Crate == ck.in.g.std {
				continue
			}
			if ck.r3TraitHasSelfRecursiveBlanketImplOnly(tr, argTy, mod) {
				ck.errorf(ce.Pos, "E0275", "overflow evaluating the requirement `%s`", tr.Name)
				return
			}
		}
	}
}

func (ck *checker) r3TraitHasSelfRecursiveBlanketImplOnly(tr *TraitDef, concreteTy syntax.Type, mod *Module) bool {
	hasSelfRecBlanket := false
	argKey := ck.r3ConcreteTypeKey(concreteTy, mod, nil, nil, nil, 0)
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			paramName := r3BarePathName(im.Item.SelfTy)
			// Check if `paramName: tr` is in impl's own bounds!
			selfRec := false
			for _, b := range r3AllBoundsForParam(&im.Item.Generics, paramName) {
				if b.Trait == nil {
					continue
				}
				var bEnt any
				ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil) })
				if btr, ok := bEnt.(*TraitDef); ok && btr == tr {
					selfRec = true
					break
				}
			}
			if selfRec {
				hasSelfRecBlanket = true
			} else {
				return false // another non-self-recursive blanket impl exists
			}
		} else {
			if ck.r3ConcreteTypeKey(im.Item.SelfTy, im.Mod, nil, nil, nil, 0) == argKey {
				return false // concrete impl exists for this type
			}
		}
	}
	return hasSelfRecBlanket
}

// Rule 275-B: `impl<'a, T, S> Set<&'a [T]> for S where T: Copy, S: Set<T>` called on concrete receiver
// with no non-recursive impl for that trait.
func (ck *checker) r3CheckRecursiveSliceMethodE0275(mc *syntax.MethodCallExpr, mod *Module, varTypes map[string]syntax.Type) {
	if len(mc.Args) != 1 {
		return
	}
	// Check if receiver is a primitive literal (e.g. `0.contains(bits)`).
	if _, isLit := mc.Recv.(*syntax.LitExpr); !isLit {
		return
	}
	// Look for a user trait in scope defining method `mc.Method` whose ONLY impl is a recursive
	// blanket impl `impl<..., T, S> Tr<&[T]> for S where ..., S: Tr<T>`.
	for _, tr := range ck.r3AllUserTraitsInMod(mod) {
		if tr == nil || tr.Item == nil {
			continue
		}
		hasMethod := false
		for _, sub := range tr.Item.Items {
			if fn, ok := sub.(*syntax.FnItem); ok && fn.Name == mc.Method {
				hasMethod = true
				break
			}
		}
		if !hasMethod || len(tr.Impls) != 1 {
			continue
		}
		im := tr.Impls[0]
		if im == nil || im.Item == nil || !r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			continue
		}
		sParam := r3BarePathName(im.Item.SelfTy)
		// Trait arg must wrap a type param (e.g. `&'a [T]`), and `S: Tr<T>` must be in where bounds.
		if im.Item.Trait == nil || len(im.Item.Trait.Segments) == 0 {
			continue
		}
		last := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
		if last.Args == nil || len(last.Args.Args) == 0 {
			continue
		}
		wrapsSlice := false
		for _, a := range last.Args.Args {
			if rt, ok := r3UnwrapParen(a.Type).(*syntax.RefType); ok {
				if _, ok := r3UnwrapParen(rt.Elem).(*syntax.SliceType); ok {
					wrapsSlice = true
				}
			}
		}
		if !wrapsSlice {
			continue
		}
		for _, b := range r3AllBoundsForParam(&im.Item.Generics, sParam) {
			if b.Trait == nil {
				continue
			}
			var bEnt any
			ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil) })
			if btr, ok := bEnt.(*TraitDef); ok && btr == tr {
				ck.errorf(mc.Pos, "E0275", "overflow evaluating the requirement `%s`", tr.Name)
				return
			}
		}
	}
}

// Rule 275-C: Non-coinductive cycle between an auto trait (RefUnwindSafe/Send/Sync/Unpin/UnwindSafe)
// and a non-auto trait via ADT field projections (`traits__cycle-cache-err-60010.rs`).
func (ck *checker) r3CheckAutoTraitProjectionCycleE0275(f *syntax.File) {
	// Collect all user TraitDefs and TypeDefs in the crate root module.
	autoNames := map[string]bool{"Send": true, "Sync": true, "Unpin": true, "UnwindSafe": true, "RefUnwindSafe": true}
	userTraits := ck.r3AllUserTraitsInMod(ck.mod)
	// Find non-auto user traits `NonAuto` with a blanket impl `impl<T> NonAuto for T where T: AutoTrait`.
	nonAutoRequiresAuto := map[*TraitDef]string{}
	for _, tr := range userTraits {
		for _, im := range tr.Impls {
			if im == nil || im.Item == nil || !r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
				continue
			}
			tParam := r3BarePathName(im.Item.SelfTy)
			for _, b := range r3AllBoundsForParam(&im.Item.Generics, tParam) {
				if b.Trait != nil && len(b.Trait.Segments) > 0 {
					bn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
					if autoNames[bn] {
						nonAutoRequiresAuto[tr] = bn
					}
				}
			}
		}
	}
	if len(nonAutoRequiresAuto) == 0 {
		return
	}
	// For each user struct `Root`, check if traversing its fields (following `Box<...>`, ADTs, and
	// associated type projections `<P as Q<Root>>::Assoc` / `DB::Storage`) reaches a trait bound
	// `Root: NonAuto` where `NonAuto` is in `nonAutoRequiresAuto`!
	for _, it := range f.Items {
		if !ck.in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		si, ok := it.(*syntax.StructItem)
		if !ok || len(si.Generics.Params) > 0 {
			continue
		}
		ent := ck.mod.Types[si.Name]
		rootTd, ok := ent.(*TypeDef)
		if !ok || rootTd == nil {
			continue
		}
		visited := map[*TypeDef]bool{}
		if ck.r3StructFieldsReachNonAutoOnRoot(rootTd, rootTd, nonAutoRequiresAuto, visited, 0) {
			ck.errorf(si.Pos, "E0275", "overflow evaluating auto-trait requirement for `%s`", rootTd.Name)
			return
		}
	}
}

func (ck *checker) r3StructFieldsReachNonAutoOnRoot(curTd, rootTd *TypeDef, nonAutoRequiresAuto map[*TraitDef]string, visited map[*TypeDef]bool, depth int) bool {
	if curTd == nil || curTd.Item == nil || depth > 12 || visited[curTd] {
		return false
	}
	visited[curTd] = true
	si, ok := curTd.Item.(*syntax.StructItem)
	if !ok {
		return false
	}
	for _, fld := range si.Fields {
		if !ck.in.cfgAttrs(fld.Attrs) {
			continue
		}
		if ck.r3FieldTypeReachesNonAutoOnRoot(fld.Type, curTd.Mod, nil, rootTd, nonAutoRequiresAuto, visited, depth+1) {
			return true
		}
	}
	return false
}

func (ck *checker) r3FieldTypeReachesNonAutoOnRoot(t syntax.Type, mod *Module, subst map[string]*TypeDef, rootTd *TypeDef, nonAutoRequiresAuto map[*TraitDef]string, visited map[*TypeDef]bool, depth int) bool {
	if t == nil || depth > 12 {
		return false
	}
	t = r3UnwrapParen(t)
	switch t := t.(type) {
	case *syntax.RefType:
		return ck.r3FieldTypeReachesNonAutoOnRoot(t.Elem, mod, subst, rootTd, nonAutoRequiresAuto, visited, depth+1)
	case *syntax.PtrType:
		return ck.r3FieldTypeReachesNonAutoOnRoot(t.Elem, mod, subst, rootTd, nonAutoRequiresAuto, visited, depth+1)
	case *syntax.TupleType:
		for _, el := range t.Elems {
			if ck.r3FieldTypeReachesNonAutoOnRoot(el, mod, subst, rootTd, nonAutoRequiresAuto, visited, depth+1) {
				return true
			}
		}
	case *syntax.PathType:
		if t.Path == nil {
			return false
		}
		// Case 1: Qualified projection `<ParseQuery as Query<RootDatabase>>::Data`.
		if t.Path.QSelf != nil && t.Path.QTrait != nil && len(t.Path.Segments) >= 1 {
			var trEnt any
			ck.quiet(func() { trEnt = ck.in.resolvePathIn(t.Path.QTrait, nsType, mod, nil) })
			qTr, ok := trEnt.(*TraitDef)
			if !ok || qTr == nil {
				return false
			}
			// Check if any arg of `QTrait` resolves to `rootTd` and matching impl requires `DB: NonAuto`!
			qSelfTd := ck.r3ResolvePathTypeDefSubst(t.Path.QSelf, mod, subst)
			if qSelfTd == nil {
				return false
			}
			qArgIsRoot := false
			qLast := t.Path.QTrait.Segments[len(t.Path.QTrait.Segments)-1]
			if qLast.Args != nil {
				for _, a := range qLast.Args.Args {
					if a.Type != nil && ck.r3ResolvePathTypeDefSubst(a.Type, mod, subst) == rootTd {
						qArgIsRoot = true
					}
				}
			}
			for _, im := range qTr.Impls {
				if im == nil || im.Item == nil {
					continue
				}
				if ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) != qSelfTd {
					continue
				}
				if qArgIsRoot && im.Item.Trait != nil && len(im.Item.Trait.Segments) > 0 {
					imLast := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
					if imLast.Args != nil {
						for _, a := range imLast.Args.Args {
							if dp := r3BarePathName(a.Type); dp != "" {
								for _, b := range r3AllBoundsForParam(&im.Item.Generics, dp) {
									if b.Trait == nil {
										continue
									}
									var bEnt any
									ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil) })
									if btr, ok := bEnt.(*TraitDef); ok && nonAutoRequiresAuto[btr] != "" {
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
		// Case 2: Type-relative projection `DB::Storage` where `DB` -> `rootTd`.
		if !t.Path.Global && len(t.Path.Segments) == 2 {
			if baseTd, ok := subst[t.Path.Segments[0].Name]; ok && baseTd != nil {
				assocName := t.Path.Segments[1].Name
				// Find trait impl for `baseTd` defining `type <assocName> = Rhs;`.
				for _, tr := range ck.r3TraitsImplementedBy(baseTd) {
					for _, im := range tr.Impls {
						if im == nil || im.Item == nil || ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) != baseTd {
							continue
						}
						for _, sub := range im.Item.Items {
							if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assocName && ta.Type != nil {
								if ck.r3FieldTypeReachesNonAutoOnRoot(ta.Type, im.Mod, nil, rootTd, nonAutoRequiresAuto, visited, depth+1) {
									return true
								}
							}
						}
					}
				}
			}
			return false
		}
		// Case 3: `Box<Inner>` or user ADT `Runtime<RootDatabase>` or `SalsaStorage`.
		last := t.Path.Segments[len(t.Path.Segments)-1]
		if last.Name == "Box" && last.Args != nil {
			for _, a := range last.Args.Args {
				if a.Type != nil && ck.r3FieldTypeReachesNonAutoOnRoot(a.Type, mod, subst, rootTd, nonAutoRequiresAuto, visited, depth+1) {
					return true
				}
			}
			return false
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(t.Path, nsType, mod, nil) })
		td, ok := ent.(*TypeDef)
		if !ok || td == nil || td.Item == nil {
			return false
		}
		if td == rootTd {
			return false // direct recursion without projection is coinductive
		}
		// Build substitution for `td`'s generic params if args are provided.
		nextSubst := map[string]*TypeDef{}
		if last.Args != nil {
			if tg := r3ItemGenerics(td.Item); tg != nil {
				var tps []string
				for _, p := range tg.Params {
					if p.Kind == syntax.TypeParam {
						tps = append(tps, p.Name)
					}
				}
				ti := 0
				for _, a := range last.Args.Args {
					if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
						continue
					}
					if ti < len(tps) {
						if argTd := ck.r3ResolvePathTypeDefSubst(a.Type, mod, subst); argTd != nil {
							nextSubst[tps[ti]] = argTd
						}
					}
					ti++
				}
			}
		}
		if si, ok := td.Item.(*syntax.StructItem); ok {
			if visited[td] {
				return false
			}
			visited[td] = true
			for _, fld := range si.Fields {
				if ck.in.cfgAttrs(fld.Attrs) {
					if ck.r3FieldTypeReachesNonAutoOnRoot(fld.Type, td.Mod, nextSubst, rootTd, nonAutoRequiresAuto, visited, depth+1) {
						return true
					}
				}
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Unified Occurs-Check Solver for E0275 Rules 275-D1, D2, D3

type r3UType struct {
	varName string     // non-empty if type variable
	ctor    string     // e.g. "*const", "Option", "tuple", "Never"
	args    []*r3UType // arguments of ctor
}

// r3HasOccursCycle unifies equations `eqs` and reports true iff unifying them
// forces an infinite recursive type (`X = C<... X ...>`).
func r3HasOccursCycle(eqs [][2]*r3UType) bool {
	bindings := map[string]*r3UType{}
	var resolve func(*r3UType, int) *r3UType
	resolve = func(t *r3UType, depth int) *r3UType {
		if t == nil || depth > 32 {
			return t
		}
		if t.varName != "" {
			if b, ok := bindings[t.varName]; ok {
				return resolve(b, depth+1)
			}
		}
		return t
	}
	var occurs func(v string, t *r3UType, depth int) bool
	occurs = func(v string, t *r3UType, depth int) bool {
		if t == nil || depth > 32 {
			return false
		}
		t = resolve(t, 0)
		if t.varName != "" {
			return t.varName == v
		}
		for _, a := range t.args {
			if occurs(v, a, depth+1) {
				return true
			}
		}
		return false
	}
	var unify func(a, b *r3UType, depth int) bool // returns true on occurs-cycle!
	unify = func(a, b *r3UType, depth int) bool {
		if depth > 32 {
			return true
		}
		a = resolve(a, 0)
		b = resolve(b, 0)
		if a == nil || b == nil {
			return false
		}
		if a.varName != "" && b.varName != "" && a.varName == b.varName {
			return false
		}
		if a.varName != "" {
			if occurs(a.varName, b, 0) {
				return true
			}
			bindings[a.varName] = b
			return false
		}
		if b.varName != "" {
			if occurs(b.varName, a, 0) {
				return true
			}
			bindings[b.varName] = a
			return false
		}
		if a.ctor == b.ctor && len(a.args) == len(b.args) {
			for i := range a.args {
				if unify(a.args[i], b.args[i], depth+1) {
					return true
				}
			}
		}
		return false
	}
	for _, eq := range eqs {
		if unify(eq[0], eq[1], 0) {
			return true
		}
	}
	return false
}

// Rule 275-D1: `let x = return; let y = return; let mut w = (x, y); let a = (addr_of!(y), addr_of!(x)); w = a;`
func (ck *checker) r3CheckAssignOccursCycleE0275(body *syntax.BlockExpr) {
	if body == nil {
		return
	}
	// Map local variable name -> r3UType expression.
	localUType := map[string]*r3UType{}
	var exprToUType func(syntax.Expr) *r3UType
	exprToUType = func(e syntax.Expr) *r3UType {
		switch e := e.(type) {
		case *syntax.PathExpr:
			if e.Path != nil && len(e.Path.Segments) == 1 {
				name := e.Path.Segments[0].Name
				if u, ok := localUType[name]; ok {
					return u
				}
				return &r3UType{varName: "v:" + name}
			}
		case *syntax.TupleExpr:
			args := make([]*r3UType, len(e.Elems))
			for i, el := range e.Elems {
				args[i] = exprToUType(el)
			}
			return &r3UType{ctor: "tuple", args: args}
		case *syntax.RefExpr:
			return &r3UType{ctor: "&", args: []*r3UType{exprToUType(e.X)}}
		case *syntax.MacroExpr:
			if e.Mac != nil && e.Mac.Path != nil && len(e.Mac.Path.Segments) > 0 {
				mName := e.Mac.Path.Segments[len(e.Mac.Path.Segments)-1].Name
				if (mName == "addr_of" || mName == "addr_of_mut") && len(e.Mac.Tokens) == 1 && e.Mac.Tokens[0].Kind == syntax.Ident {
					target := e.Mac.Tokens[0].Text
					if u, ok := localUType[target]; ok {
						return &r3UType{ctor: "*const", args: []*r3UType{u}}
					}
					return &r3UType{ctor: "*const", args: []*r3UType{{varName: "v:" + target}}}
				}
			}
		}
		return nil
	}
	var eqs [][2]*r3UType
	var assignPos syntax.Pos
	for _, st := range body.Stmts {
		switch s := st.(type) {
		case *syntax.LetStmt:
			id, ok := s.Pat.(*syntax.IdentPat)
			if !ok || id.Name == "" || id.Name == "_" {
				continue
			}
			if s.Type != nil {
				continue // annotated locals are fixed
			}
			if _, isRet := s.Init.(*syntax.ReturnExpr); isRet {
				localUType[id.Name] = &r3UType{varName: "v:" + id.Name}
			} else if s.Init != nil {
				if u := exprToUType(s.Init); u != nil {
					localUType[id.Name] = u
				}
			}
		case *syntax.ExprStmt:
			if ae, ok := s.Expr.(*syntax.AssignExpr); ok && ae.Op == "=" {
				lu := exprToUType(ae.L)
				ru := exprToUType(ae.R)
				if lu != nil && ru != nil {
					eqs = append(eqs, [2]*r3UType{lu, ru})
					assignPos = ae.Pos
				}
			}
		}
	}
	if len(eqs) > 0 && r3HasOccursCycle(eqs) {
		ck.errorf(assignPos, "E0275", "overflow assigning recursive type")
	}
}

// Rule 275-D2: `iso(left, right)` where `iso<A, B, F1, F2>` requires `F1: Fn(A) -> B, F2: Fn(B) -> A`
// and closures impose `A = Option<B>` and `B = Option<A>`.
func (ck *checker) r3CheckMutualClosureOccursCycleE0275(ce *syntax.CallExpr, mod *Module, varInits map[string]syntax.Expr) {
	if len(ce.Args) < 2 {
		return
	}
	pe, ok := ce.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, mod, nil) })
	callee, ok := ent.(*FnDef)
	if !ok || callee == nil || callee.Item == nil || len(callee.Item.Sig.Params) != len(ce.Args) {
		return
	}
	var eqs [][2]*r3UType
	for i, arg := range ce.Args {
		cl := r3ResolveClosureExpr(arg, varInits)
		if cl == nil || len(cl.Params) != 1 {
			continue
		}
		// Check if closure is `|p: Option<_>| p.unwrap()` (imposing `In = Option<Out>`).
		wrapperCtor := r3ClosureUnwrapWrapper(cl)
		if wrapperCtor == "" {
			continue
		}
		fnBounds := r3ParamFnTraitBounds(callee.Item.Sig.Params[i].Type, &callee.Item.Sig.Generics)
		for _, fb := range fnBounds {
			if fb.Args != nil && fb.Args.Paren && len(fb.Args.Inputs) == 1 && fb.Args.Output != nil {
				inName := r3BarePathName(fb.Args.Inputs[0])
				outName := r3BarePathName(fb.Args.Output)
				if inName != "" && outName != "" {
					eqs = append(eqs, [2]*r3UType{
						{varName: inName},
						{ctor: wrapperCtor, args: []*r3UType{{varName: outName}}},
					})
				}
			}
		}
	}
	if len(eqs) >= 2 && r3HasOccursCycle(eqs) {
		ck.errorf(ce.Pos, "E0275", "overflow evaluating recursive closure types")
	}
}

// Rule 275-D3: `Race::new(|race| race.when())` where `Race::new` constrains `race: RaceBuilder<T, Never<T>>`,
// `race.when()` requires `F: StatefulFuture<Option<T>>`, and `impl<U> StatefulFuture<U> for Never<U>` forces `T = Option<T>`.
func (ck *checker) r3CheckClosureMethodOccursCycleE0275(ce *syntax.CallExpr, mod *Module) {
	if len(ce.Args) != 1 {
		return
	}
	cl, ok := ce.Args[0].(*syntax.ClosureExpr)
	if !ok || len(cl.Params) != 1 {
		return
	}
	clParamId, ok := cl.Params[0].Pat.(*syntax.IdentPat)
	if !ok || clParamId.Name == "" {
		return
	}
	pe, ok := ce.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) < 2 {
		return
	}
	// Resolve `Type::method` (inherent associated fn on user TypeDef).
	prefix := &syntax.Path{Pos: pe.Path.Pos, Global: pe.Path.Global, Segments: pe.Path.Segments[:len(pe.Path.Segments)-1]}
	methName := pe.Path.Segments[len(pe.Path.Segments)-1].Name
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(prefix, nsType, mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil {
		return
	}
	for _, im := range td.Impls {
		if im == nil || im.Item == nil || im.Trait != nil {
			continue
		}
		implItem := im.Item
		for _, sub := range implItem.Items {
			mfn, ok := sub.(*syntax.FnItem)
			if !ok || mfn.Name != methName || len(mfn.Sig.Params) != 1 {
				continue
			}
			fnBounds := r3ParamFnTraitBounds(mfn.Sig.Params[0].Type, &implItem.Generics)
			if len(fnBounds) == 0 {
				fnBounds = r3ParamFnTraitBounds(mfn.Sig.Params[0].Type, &mfn.Sig.Generics)
			}
			for _, fb := range fnBounds {
				if fb.Args == nil || !fb.Args.Paren || len(fb.Args.Inputs) != 1 {
					continue
				}
				// Expect input type `RaceBuilder<T, Never<T>>`.
				inPt, ok := r3UnwrapParen(fb.Args.Inputs[0]).(*syntax.PathType)
				if !ok || inPt.Path == nil || len(inPt.Path.Segments) == 0 {
					continue
				}
				inLast := inPt.Path.Segments[len(inPt.Path.Segments)-1]
				if inLast.Args == nil || len(inLast.Args.Args) < 2 {
					continue
				}
				var inEnt any
				ck.quiet(func() { inEnt = ck.in.resolvePathIn(inPt.Path, nsType, td.Mod, nil) })
				inTd, ok := inEnt.(*TypeDef)
				if !ok || inTd == nil {
					continue
				}
				// Check closure body for method call `race.when()`.
				var calledMethod string
				visitSyntax(cl.Body, func(n any) bool {
					if mc, ok := n.(*syntax.MethodCallExpr); ok {
						if rpe, ok := mc.Recv.(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 && rpe.Path.Segments[0].Name == clParamId.Name {
							calledMethod = mc.Method
							return false
						}
					}
					return true
				})
				if calledMethod == "" {
					continue
				}
				// Find impl of `calledMethod` on `inTd` and extract its where bounds!
				for _, mim := range inTd.Impls {
					if mim == nil || mim.Item == nil || mim.Trait != nil {
						continue
					}
					mImpl := mim.Item
					hasMethod := false
					for _, msub := range mImpl.Items {
						if mf, ok := msub.(*syntax.FnItem); ok && mf.Name == calledMethod {
							hasMethod = true
							break
						}
					}
					if !hasMethod {
						continue
					}
					// Map `mImpl.SelfTy`'s args (`T`, `F`) to `inLast.Args` (`T`, `Never<T>`).
					mSelfPt, ok := r3UnwrapParen(mImpl.SelfTy).(*syntax.PathType)
					if !ok || mSelfPt.Path == nil || len(mSelfPt.Path.Segments) == 0 {
						continue
					}
					mSelfLast := mSelfPt.Path.Segments[len(mSelfPt.Path.Segments)-1]
					if mSelfLast.Args == nil || len(mSelfLast.Args.Args) != len(inLast.Args.Args) {
						continue
					}
					paramToActual := map[string]syntax.Type{}
					for k := range mSelfLast.Args.Args {
						if pn := r3BarePathName(mSelfLast.Args.Args[k].Type); pn != "" && inLast.Args.Args[k].Type != nil {
							paramToActual[pn] = inLast.Args.Args[k].Type
						}
					}
					// For each where bound `F: Tr<Arg>` on `mImpl`, substitute `F` -> `Never<T>`, `Arg` -> `Option<T>`,
					// then unify with `Tr`'s matching impl `impl<U> Tr<U> for Never<U>`!
					for _, w := range mImpl.Generics.Where {
						fp := r3BarePathName(w.Type)
						actualSelf, ok := paramToActual[fp]
						if !ok {
							continue
						}
						for _, b := range w.Bounds {
							if b.Trait == nil || len(b.Trait.Segments) == 0 {
								continue
							}
							var trEnt any
							ck.quiet(func() { trEnt = ck.in.resolvePathIn(b.Trait, nsType, inTd.Mod, nil) })
							tr, ok := trEnt.(*TraitDef)
							if !ok || tr == nil {
								continue
							}
							bLast := b.Trait.Segments[len(b.Trait.Segments)-1]
							if bLast.Args == nil || len(bLast.Args.Args) != 1 || bLast.Args.Args[0].Type == nil {
								continue
							}
							reqArg := bLast.Args.Args[0].Type
							// Convert actualSelf and reqArg (with substitution) into r3UType.
							uActualSelf := r3SyntaxToUType(actualSelf, nil, "a:")
							uReqArg := r3SyntaxToUType(reqArg, paramToActual, "a:")
							if uActualSelf == nil || uReqArg == nil {
								continue
							}
							// Match against single matching impl of `tr` for `actualSelf`'s head type!
							for _, tim := range tr.Impls {
								if tim == nil || tim.Item == nil || tim.Item.Trait == nil {
									continue
								}
								tLast := tim.Item.Trait.Segments[len(tim.Item.Trait.Segments)-1]
								if tLast.Args == nil || len(tLast.Args.Args) != 1 || tLast.Args.Args[0].Type == nil {
									continue
								}
								uImplSelf := r3SyntaxToUType(tim.Item.SelfTy, nil, "b:")
								uImplArg := r3SyntaxToUType(tLast.Args.Args[0].Type, nil, "b:")
								if uImplSelf != nil && uImplArg != nil && uImplSelf.ctor == uActualSelf.ctor {
									eqs := [][2]*r3UType{{uActualSelf, uImplSelf}, {uReqArg, uImplArg}}
									if r3HasOccursCycle(eqs) {
										ck.errorf(ce.Pos, "E0275", "overflow evaluating recursive type requirement")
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

// ---------------------------------------------------------------------------
// Batch 3 Helpers

type r3FnBound struct {
	ForLts map[string]bool
	Args   *syntax.GenericArgs
}

func r3ParamFnTraitBounds(paramTy syntax.Type, g *syntax.Generics) []r3FnBound {
	var out []r3FnBound
	addBound := func(b syntax.Bound, extraFor []string) {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			return
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		switch last.Name {
		case "Fn", "FnMut", "FnOnce":
			if last.Args != nil && last.Args.Paren {
				fl := map[string]bool{}
				for _, lt := range extraFor {
					fl[lt] = true
				}
				for _, lt := range b.ForLifetimes {
					fl[lt] = true
				}
				out = append(out, r3FnBound{ForLts: fl, Args: last.Args})
			}
		}
	}
	if it, ok := r3UnwrapParen(paramTy).(*syntax.ImplTraitType); ok && it != nil {
		for _, b := range it.Bounds {
			addBound(b, nil)
		}
		return out
	}
	if name := r3BarePathName(paramTy); name != "" && g != nil {
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam && p.Name == name {
				for _, b := range p.Bounds {
					addBound(b, nil)
				}
			}
		}
		for _, w := range g.Where {
			if r3BarePathName(w.Type) == name {
				for _, b := range w.Bounds {
					addBound(b, w.ForLifetimes)
				}
			}
		}
	}
	return out
}

func r3ReturnExprs(b *syntax.BlockExpr) []syntax.Expr {
	if b == nil {
		return nil
	}
	var out []syntax.Expr
	if len(b.Stmts) > 0 {
		switch last := b.Stmts[len(b.Stmts)-1].(type) {
		case *syntax.ExprStmt:
			if !last.Semi && last.Expr != nil {
				out = append(out, last.Expr)
			}
		case *syntax.MacroStmt:
			if !last.Semi && last.Mac != nil {
				out = append(out, &syntax.MacroExpr{ExprBase: syntax.ExprBase{Pos: last.Mac.Pos}, Mac: last.Mac})
			}
		}
	}
	visitSyntax(b, func(n any) bool {
		if _, isCl := n.(*syntax.ClosureExpr); isCl {
			return false
		}
		if re, ok := n.(*syntax.ReturnExpr); ok && re.X != nil {
			out = append(out, re.X)
		}
		return true
	})
	return out
}

func r3ParamOutlivesLifetimeInGenerics(g *syntax.Generics, param, lt string) bool {
	if g == nil || param == "" || lt == "" {
		return false
	}
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam && p.Name == param {
			for _, b := range p.Bounds {
				if b.Lifetime == lt {
					return true
				}
			}
		}
	}
	for _, w := range g.Where {
		if r3BarePathName(w.Type) == param {
			for _, b := range w.Bounds {
				if b.Lifetime == lt {
					return true
				}
			}
		}
	}
	return false
}

func r3ParamMentionedInCallerParams(fn *syntax.FnItem, param string) bool {
	if fn.Sig.SelfParam != nil && r3TypeParamMentionsInType(fn.Sig.SelfParam.Type, param) {
		return true
	}
	for _, p := range fn.Sig.Params {
		if r3TypeParamMentionsInType(p.Type, param) {
			return true
		}
	}
	return false
}

func r3StripRefs(t syntax.Type) syntax.Type {
	for {
		t = r3UnwrapParen(t)
		if rt, ok := t.(*syntax.RefType); ok && rt.Elem != nil {
			t = rt.Elem
			continue
		}
		return t
	}
}

func r3PathHasElidedLifetimeArg(path *syntax.Path) bool {
	if path == nil || len(path.Segments) == 0 {
		return false
	}
	last := path.Segments[len(path.Segments)-1]
	if last.Args == nil {
		return true
	}
	hasLt := false
	for _, a := range last.Args.Args {
		if a.Lifetime != "" {
			hasLt = true
			if a.Lifetime == "'_" {
				return true
			}
		}
	}
	return !hasLt
}

func (ck *checker) r3FindInherentImplForMethod(td *TypeDef, targetFn *syntax.FnItem) *syntax.ImplItem {
	if ck.file == nil || targetFn == nil {
		return nil
	}
	var found *syntax.ImplItem
	visitSyntax(ck.file, func(n any) bool {
		if found != nil {
			return false
		}
		if im, ok := n.(*syntax.ImplItem); ok && im.Trait == nil {
			for _, sub := range im.Items {
				if f, ok := sub.(*syntax.FnItem); ok && f == targetFn {
					found = im
					return false
				}
			}
		}
		return true
	})
	return found
}

func r3FirstLifetimeParam(g *syntax.Generics) string {
	return r3NthLifetimeParam(g, 0)
}

func r3NthLifetimeParam(g *syntax.Generics, n int) string {
	if g == nil {
		return ""
	}
	i := 0
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			if i == n {
				return p.Name
			}
			i++
		}
	}
	return ""
}

func r3CollectReferencedIdents(node any) map[string]bool {
	out := map[string]bool{}
	visitSyntax(node, func(n any) bool {
		if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
			out[pe.Path.Segments[0].Name] = true
		}
		return true
	})
	return out
}

func r3BarePathName(t syntax.Type) string {
	pt, ok := r3UnwrapParen(t).(*syntax.PathType)
	if ok && pt.Path != nil && !pt.Path.Global && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
		return pt.Path.Segments[0].Name
	}
	return ""
}

func r3BareTypeParamName(t syntax.Type, params map[string]bool) string {
	name := r3BarePathName(t)
	if name != "" && params[name] {
		return name
	}
	return ""
}

func r3ExprBareTypeParam(e syntax.Expr, varTypes map[string]syntax.Type, freeTyParams map[string]bool) string {
	if pe, ok := e.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
		if ty, ok := varTypes[pe.Path.Segments[0].Name]; ok {
			return r3BareTypeParamName(ty, freeTyParams)
		}
	}
	return ""
}

func r3ExprRootIdent(e syntax.Expr) string {
	for {
		switch x := e.(type) {
		case *syntax.PathExpr:
			if x.Path != nil && len(x.Path.Segments) == 1 {
				return x.Path.Segments[0].Name
			}
			return ""
		case *syntax.FieldExpr:
			e = x.X
		case *syntax.ParenExpr:
			e = x.X
		default:
			return ""
		}
	}
}

func (ck *checker) r3ResolveCalleeParamToCallerTypeParam(elem syntax.Type, ce *syntax.CallExpr, callee *FnDef, varTypes map[string]syntax.Type, freeTyParams map[string]bool) string {
	cName := r3BarePathName(elem)
	if cName == "" {
		return ""
	}
	for i, p := range callee.Item.Sig.Params {
		if i >= len(ce.Args) {
			break
		}
		if r3BarePathName(p.Type) == cName {
			return r3ExprBareTypeParam(ce.Args[i], varTypes, freeTyParams)
		}
	}
	return ""
}

func r3TypeHasElidedRef(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if rt, ok := n.(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
			found = true
			return false
		}
		return true
	})
	return found
}

func r3TypeMentionsBareIdentNotAssocBase(t syntax.Type, name string) bool {
	if t == nil || name == "" {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && !pt.Path.Global && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == name {
			found = true
			return false
		}
		return true
	})
	return found
}

func r3CollectLocalTraitImpls(body *syntax.BlockExpr) (map[string]*syntax.TraitItem, []*syntax.ImplItem, map[string]*syntax.TypeAliasItem) {
	traits := map[string]*syntax.TraitItem{}
	var impls []*syntax.ImplItem
	aliases := map[string]*syntax.TypeAliasItem{}
	if body == nil {
		return traits, impls, aliases
	}
	for _, st := range body.Stmts {
		is, ok := st.(*syntax.ItemStmt)
		if !ok || is.Item == nil {
			continue
		}
		switch it := is.Item.(type) {
		case *syntax.TraitItem:
			traits[it.Name] = it
		case *syntax.ImplItem:
			impls = append(impls, it)
		case *syntax.TypeAliasItem:
			aliases[it.Name] = it
		}
	}
	return traits, impls, aliases
}

func r3ExpandLocalAlias(t syntax.Type, aliases map[string]*syntax.TypeAliasItem) syntax.Type {
	pt, ok := r3UnwrapParen(t).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.Global || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 {
		return t
	}
	if ta, ok := aliases[pt.Path.Segments[0].Name]; ok && ta != nil && ta.Type != nil {
		return ta.Type
	}
	return t
}

func r3LiteralSuffixType(e syntax.Expr) string {
	if lit, ok := e.(*syntax.LitExpr); ok && lit.Suffix != "" {
		return lit.Suffix
	}
	return ""
}

func r3MatchingLocalImplRequiresStatic(trName, discTy string, tupleArity int, impls []*syntax.ImplItem) bool {
	matched := 0
	allStatic := true
	for _, im := range impls {
		if im.Trait == nil || len(im.Trait.Segments) == 0 {
			continue
		}
		if im.Trait.Segments[len(im.Trait.Segments)-1].Name != trName {
			continue
		}
		tt, ok := r3UnwrapParen(im.SelfTy).(*syntax.TupleType)
		if !ok || len(tt.Elems) != tupleArity {
			continue
		}
		var tParam string
		if tupleArity == 1 {
			tParam = r3BarePathName(tt.Elems[0])
		} else if tupleArity == 2 {
			if r3BarePathName(tt.Elems[0]) != discTy {
				continue
			}
			tParam = r3BarePathName(tt.Elems[1])
		}
		if tParam == "" {
			continue
		}
		matched++
		if !r3ParamOutlivesLifetimeInGenerics(&im.Generics, tParam, "'static") {
			allStatic = false
		}
	}
	return matched > 0 && allStatic
}

func (ck *checker) r3LookupStdTrait(name string) *TraitDef {
	if ck.in == nil || ck.in.g == nil || ck.in.g.std == nil {
		return nil
	}
	if tr, ok := ck.in.g.std.Root.Types[name].(*TraitDef); ok {
		return tr
	}
	// Search common std submodules.
	for _, sub := range []string{"cmp", "ops", "marker", "convert", "iter", "fmt", "clone", "default", "hash", "io", "net"} {
		if m, ok := ck.in.g.std.Root.Types[sub].(*Module); ok && m != nil {
			if tr, ok := m.Types[name].(*TraitDef); ok {
				return tr
			}
		}
	}
	return nil
}

func (ck *checker) r3ResolvePathTypeDef(t syntax.Type, mod *Module) *TypeDef {
	pt, ok := r3UnwrapParen(t).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil {
		return nil
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, mod, nil) })
	if td, ok := ent.(*TypeDef); ok {
		return td
	}
	return nil
}

func (ck *checker) r3ResolvePathTypeDefSubst(t syntax.Type, mod *Module, subst map[string]*TypeDef) *TypeDef {
	if subst != nil {
		if name := r3BarePathName(t); name != "" {
			if td, ok := subst[name]; ok {
				return td
			}
		}
	}
	return ck.r3ResolvePathTypeDef(t, mod)
}

func (ck *checker) r3ExprConcreteUserTypeDef(e syntax.Expr, mod *Module, varTypes map[string]syntax.Type) *TypeDef {
	switch e := e.(type) {
	case *syntax.PathExpr:
		if e.Path == nil || e.Path.QSelf != nil {
			return nil
		}
		if len(e.Path.Segments) == 1 && varTypes != nil {
			if ty, ok := varTypes[e.Path.Segments[0].Name]; ok {
				return ck.r3ResolvePathTypeDef(ty, mod)
			}
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(e.Path, nsType, mod, nil) })
		if td, ok := ent.(*TypeDef); ok {
			return td
		}
	case *syntax.StructExpr:
		if e.Path != nil && e.Path.QSelf == nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(e.Path, nsType, mod, nil) })
			if td, ok := ent.(*TypeDef); ok {
				return td
			}
		}
	}
	return nil
}

func r3IsBareImplTypeParam(t syntax.Type, g *syntax.Generics) bool {
	name := r3BarePathName(t)
	if name == "" || g == nil {
		return false
	}
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam && p.Name == name {
			return true
		}
	}
	return false
}

func r3HasDerive(attrs []syntax.Attr, name string) bool {
	for _, a := range attrs {
		if a.Path != "derive" {
			continue
		}
		for _, tok := range a.Tokens {
			if tok.Text == name {
				return true
			}
		}
	}
	return false
}

func r3SelfAssocName(t syntax.Type) string {
	pt, ok := r3UnwrapParen(t).(*syntax.PathType)
	if !ok || pt.Path == nil {
		return ""
	}
	if pt.Path.QSelf == nil && !pt.Path.Global && len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Name == "Self" {
		return pt.Path.Segments[1].Name
	}
	return ""
}

func (ck *checker) r3ClosureDefiniteReturnTypeDef(cl *syntax.ClosureExpr, mod *Module) *TypeDef {
	if cl == nil || cl.Body == nil {
		return nil
	}
	if be, ok := cl.Body.(*syntax.BlockExpr); ok {
		rets := r3ReturnExprs(be)
		if len(rets) == 1 {
			return ck.r3ExprConcreteUserTypeDef(rets[0], mod, nil)
		}
		return nil
	}
	return ck.r3ExprConcreteUserTypeDef(cl.Body, mod, nil)
}

func (ck *checker) r3TraitsImplementedBy(td *TypeDef) []*TraitDef {
	if td == nil || td.Mod == nil {
		return nil
	}
	var out []*TraitDef
	for _, tr := range ck.r3AllUserTraitsInMod(td.Mod) {
		for _, im := range tr.Impls {
			if im != nil && im.Item != nil && ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) == td {
				out = append(out, tr)
				break
			}
		}
	}
	return out
}

func (ck *checker) r3AllUserTraitsInMod(mod *Module) []*TraitDef {
	if mod == nil {
		return nil
	}
	var out []*TraitDef
	for _, v := range mod.Types {
		if tr, ok := v.(*TraitDef); ok && tr != nil && tr.Mod != nil && tr.Mod.Crate != ck.in.g.std {
			out = append(out, tr)
		}
	}
	return out
}

func (ck *checker) r3ImplFnBoundConcreteRet(im *Impl, mod *Module) *TypeDef {
	if im == nil || im.Item == nil {
		return nil
	}
	for _, w := range im.Item.Generics.Where {
		for _, b := range w.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if (last.Name == "Fn" || last.Name == "FnMut" || last.Name == "FnOnce") && last.Args != nil && last.Args.Paren && last.Args.Output != nil {
				if td := ck.r3ResolvePathTypeDef(last.Args.Output, mod); td != nil {
					return td
				}
			}
		}
	}
	return nil
}

func r3AllBoundsForParam(g *syntax.Generics, param string) []syntax.Bound {
	if g == nil || param == "" {
		return nil
	}
	var out []syntax.Bound
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam && p.Name == param {
			out = append(out, p.Bounds...)
		}
	}
	for _, w := range g.Where {
		if r3BarePathName(w.Type) == param {
			out = append(out, w.Bounds...)
		}
	}
	return out
}

func r3ResolveClosureExpr(e syntax.Expr, varInits map[string]syntax.Expr) *syntax.ClosureExpr {
	if cl, ok := e.(*syntax.ClosureExpr); ok {
		return cl
	}
	if pe, ok := e.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
		if init, ok := varInits[pe.Path.Segments[0].Name]; ok {
			if cl, ok := init.(*syntax.ClosureExpr); ok {
				return cl
			}
		}
	}
	return nil
}

func r3ClosureUnwrapWrapper(cl *syntax.ClosureExpr) string {
	if cl == nil || len(cl.Params) != 1 || cl.Params[0].Type == nil {
		return ""
	}
	id, ok := cl.Params[0].Pat.(*syntax.IdentPat)
	if !ok || id.Name == "" {
		return ""
	}
	pt, ok := r3UnwrapParen(cl.Params[0].Type).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return ""
	}
	ctor := pt.Path.Segments[len(pt.Path.Segments)-1].Name
	if ctor != "Option" && ctor != "Result" {
		return ""
	}
	if mc, ok := cl.Body.(*syntax.MethodCallExpr); ok && mc.Method == "unwrap" {
		if rpe, ok := mc.Recv.(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 && rpe.Path.Segments[0].Name == id.Name {
			return ctor
		}
	}
	return ""
}

func r3SyntaxToUType(t syntax.Type, subst map[string]syntax.Type, varPrefix string) *r3UType {
	if t == nil {
		return nil
	}
	t = r3UnwrapParen(t)
	if pt, ok := t.(*syntax.PathType); ok && pt.Path != nil && !pt.Path.Global && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
		seg := pt.Path.Segments[0]
		if seg.Args == nil || len(seg.Args.Args) == 0 {
			if subst != nil {
				if rep, ok := subst[seg.Name]; ok {
					return r3SyntaxToUType(rep, nil, varPrefix)
				}
			}
			return &r3UType{varName: varPrefix + seg.Name}
		}
		var args []*r3UType
		for _, a := range seg.Args.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			if a.Type != nil {
				u := r3SyntaxToUType(a.Type, subst, varPrefix)
				if u == nil {
					return nil
				}
				args = append(args, u)
			}
		}
		return &r3UType{ctor: seg.Name, args: args}
	}
	return nil
}

// r3ADTImpliesOuterOutlivesHR reports whether `td`'s definition declares an
// outlives bound `'other: 'hr` where `'hr` is the `hrSlot`-th lifetime param
// and `'other` is instantiated with a non-higher-ranked lifetime in `args`.
func (ck *checker) r3ADTImpliesOuterOutlivesHR(td *TypeDef, hrSlot int, args *syntax.GenericArgs, hrLts map[string]bool) bool {
	if td == nil || td.Item == nil || args == nil {
		return false
	}
	g := r3ItemGenerics(td.Item)
	if g == nil {
		return false
	}
	var ltParams []string
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			ltParams = append(ltParams, p.Name)
		}
	}
	if hrSlot < 0 || hrSlot >= len(ltParams) {
		return false
	}
	hrParamName := ltParams[hrSlot]
	var argLts []string
	for _, a := range args.Args {
		if a.Lifetime != "" {
			argLts = append(argLts, a.Lifetime)
		}
	}
	paramToArg := map[string]string{}
	for i, pn := range ltParams {
		if i < len(argLts) {
			paramToArg[pn] = argLts[i]
		}
	}
	// Build outlives edges declared on the ADT definition (`'a: 'b` in param bounds or where clause).
	outlives := map[string]map[string]bool{}
	add := func(a, b string) {
		if outlives[a] == nil {
			outlives[a] = map[string]bool{}
		}
		outlives[a][b] = true
	}
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			for _, b := range p.Bounds {
				if b.Lifetime != "" {
					add(p.Name, b.Lifetime)
				}
			}
		}
	}
	for _, w := range g.Where {
		if w.Lifetime != "" {
			for _, b := range w.Bounds {
				if b.Lifetime != "" {
					add(w.Lifetime, b.Lifetime)
				}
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
	for otherParam, otherArg := range paramToArg {
		if otherParam == hrParamName || hrLts[otherArg] {
			continue
		}
		if outlives[otherParam] != nil && outlives[otherParam][hrParamName] {
			return true
		}
	}
	return false
}

// ===========================================================================
// Batch 4A: High-precision E0277 rules
// ===========================================================================

func (ck *checker) r3CheckBatch4A(f *syntax.File) {
	if f == nil {
		return
	}
	ck.r3WalkBatch4AItems(f.Items, ck.mod, nil, nil, nil)
}

func (ck *checker) r3WalkBatch4AItems(items []syntax.Item, mod *Module, curImpl *syntax.ImplItem, curTrait *syntax.TraitItem, outerGens []*syntax.Generics) {
	savedMod := ck.mod
	ck.mod = mod
	defer func() { ck.mod = savedMod }()

	for _, it := range items {
		if it == nil || !ck.in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		itemGens := outerGens
		if g := r3ItemGenerics(it); g != nil {
			itemGens = append(append([]*syntax.Generics(nil), outerGens...), g)
		}

		// Item-level E0277 checks:
		// 1. Qualified paths `<SelfTy as Trait<Args>>::Item` in item signatures & bodies.
		// Free type alias bodies are not checked for WF bounds in Rust until instantiated.
		if _, isTA := it.(*syntax.TypeAliasItem); !isTA {
			effTrait := curTrait
			if ti, ok := it.(*syntax.TraitItem); ok {
				effTrait = ti
			}
			ck.r3CheckQPathsE0277(it, mod, curImpl, effTrait, itemGens)
		}
		// 2. Concrete where-clause bounds & non-Self trait where bounds & assoc-eq bound propagation.
		if g := r3ItemGenerics(it); g != nil {
			ck.r3CheckGenericsBoundsE0277(it, g, mod, itemGens)
		}

		switch it := it.(type) {
		case *syntax.ModItem:
			if it.Inline {
				childMod := mod
				if mod != nil {
					if cm, ok := mod.Types[it.Name].(*Module); ok {
						childMod = cm
					}
				}
				ck.r3WalkBatch4AItems(it.Items, childMod, nil, nil, nil)
			}
		case *syntax.StructItem:
			ck.r3CheckDeriveEqE0277(it.Name, it.Attrs, &it.Generics, mod, it.Pos)
		case *syntax.EnumItem:
			ck.r3CheckDeriveEqE0277(it.Name, it.Attrs, &it.Generics, mod, it.Pos)
		case *syntax.TraitItem:
			ck.r3WalkBatch4AItems(it.Items, mod, nil, it, itemGens)
		case *syntax.ImplItem:
			ck.r3CheckImplHeaderE0277(it, mod)
			ck.r3WalkBatch4AItems(it.Items, mod, it, nil, itemGens)
		case *syntax.FnItem:
			ck.r3CheckFnSigAssocBoundsE0277(it, mod, itemGens)
			if it.Body != nil {
				ck.r3CheckFnBodyBatch4A(it, curImpl, curTrait, mod, itemGens)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Uninhabited user trait detection (sound in closed crate)

func (ck *checker) r3TraitIsUninhabited(tr *TraitDef, seen map[*TraitDef]bool) bool {
	if tr == nil || tr.Mod == nil || tr.Mod.Crate == ck.in.g.std || !ck.closedCrate() {
		return false
	}
	if seen[tr] {
		return false
	}
	seen[tr] = true
	defer delete(seen, tr)
	if len(tr.Impls) == 0 {
		return true
	}
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		// Check if ANY where/param bound of this impl requires an uninhabited trait.
		implBlocked := false
		checkBound := func(b syntax.Bound) {
			if implBlocked || b.Trait == nil {
				return
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil) })
			if btr, ok := ent.(*TraitDef); ok && btr != nil && btr != tr && ck.r3TraitIsUninhabited(btr, seen) {
				implBlocked = true
			}
		}
		for _, p := range im.Item.Generics.Params {
			for _, b := range p.Bounds {
				checkBound(b)
			}
		}
		for _, w := range im.Item.Generics.Where {
			for _, b := range w.Bounds {
				checkBound(b)
			}
		}
		if !implBlocked {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Rule 4A-1: Qualified paths `<QSelf as QTrait>::Item` well-formedness (E0277)

func (ck *checker) r3CheckQPathsE0277(it syntax.Item, mod *Module, curImpl *syntax.ImplItem, curTrait *syntax.TraitItem, gens []*syntax.Generics) {
	tyParams := r3CollectTypeParamsSet(gens)
	constParams := r3CollectConstParamsSet(gens)
	// Skip generic param defaults (e.g. `struct M<O, V, F = fn(&<V as T>::A)>`),
	// which Rust does not WF-check at item definition time.
	skipDefaults := map[syntax.Type]bool{}
	if g := r3ItemGenerics(it); g != nil {
		for _, p := range g.Params {
			if p.Default != nil {
				skipDefaults[p.Default] = true
			}
		}
	}
	visitSyntax(it, func(n any) bool {
		if n != it {
			switch n.(type) {
			case *syntax.ModItem, *syntax.ItemStmt, *syntax.TraitItem, *syntax.ImplItem:
				return false
			}
			if _, isIt := n.(syntax.Item); isIt {
				return false
			}
		}
		if t, ok := n.(syntax.Type); ok && skipDefaults[t] {
			return false
		}
		path, ok := n.(*syntax.Path)
		if !ok || path == nil || path.QSelf == nil || path.QTrait == nil || len(path.Segments) == 0 {
			return true
		}
		ck.r3CheckSingleQPathE0277(path, mod, curImpl, curTrait, gens, tyParams, constParams)
		return true
	})
}

func (ck *checker) r3CheckSingleQPathE0277(path *syntax.Path, mod *Module, curImpl *syntax.ImplItem, curTrait *syntax.TraitItem, gens []*syntax.Generics, tyParams, constParams map[string]bool) {
	var trEnt any
	ck.quiet(func() { trEnt = ck.in.resolvePathIn(path.QTrait, nsType, mod, nil) })
	tr, ok := trEnt.(*TraitDef)
	if !ok || tr == nil {
		return
	}
	qSelf := r3UnwrapParen(path.QSelf)

	// Subcase 1a: `<i32 as Add<u32>>::add` — primitive arithmetic ops with mismatched concrete primitives.
	if tr.Mod == nil || tr.Mod.Crate == ck.in.g.std {
		switch tr.Name {
		case "Add", "Sub", "Mul", "Div", "Rem", "BitAnd", "BitOr", "BitXor":
			lName := r3BarePathName(qSelf)
			if r3IsNumericPrim(lName) && len(path.QTrait.Segments) > 0 {
				last := path.QTrait.Segments[len(path.QTrait.Segments)-1]
				if last.Args != nil {
					for _, a := range last.Args.Args {
						if a.Type != nil && a.AssocName == "" {
							rName := r3BarePathName(a.Type)
							if r3IsNumericPrim(rName) && rName != lName {
								ck.errorf(path.Pos, "E0277", "the trait bound `%s: %s<%s>` is not satisfied", lName, tr.Name, rName)
								return
							}
						}
					}
				}
			}
		case "Borrow":
			// `<&'static String as Borrow<str>>::borrow`: `&String` does NOT implement `Borrow<str>`!
			if rt, ok := qSelf.(*syntax.RefType); ok && !rt.Mut && len(path.QTrait.Segments) > 0 {
				inner := r3BarePathName(rt.Elem)
				last := path.QTrait.Segments[len(path.QTrait.Segments)-1]
				if last.Args != nil {
					for _, a := range last.Args.Args {
						if a.Type != nil && a.AssocName == "" {
							target := r3BarePathName(a.Type)
							if inner == "String" && target == "str" {
								pos := typePos(path.QSelf)
								if pos.Line == 0 {
									pos = path.Pos
								}
								ck.errorf(pos, "E0277", "the trait bound `&String: Borrow<str>` is not satisfied")
								return
							}
						}
					}
				}
			}
		}
		return
	}

	// Subcase 1b: Concrete array `<[(); 0] as Foo>::foo()` where no impl matches array length.
	if arr, ok := qSelf.(*syntax.ArrayType); ok && arr.Len != nil {
		arrLen, okLen := r3ConstIntLiteral(arr.Len)
		if okLen && ck.closedCrate() {
			elemKey := ck.r3ConcreteTypeKey(arr.Elem, mod, nil, nil, tyParams, 0)
			if elemKey != "" && !ck.r3TraitHasArrayImpl(tr, elemKey, arrLen) {
				pos := typePos(path.QSelf)
				if pos.Line == 0 {
					pos = path.Pos
				}
				ck.errorf(pos, "E0277", "the trait bound `[_; %d]: %s` is not satisfied", arrLen, tr.Name)
				return
			}
		}
	}

	// Subcase 1c: `<() as Foo<N>>::test()` where `N` is a const generic param and `Foo` has no generic-const impl
	// and no `(): Foo<N>` bound in scope!
	if tt, ok := qSelf.(*syntax.TupleType); ok && len(tt.Elems) == 0 && len(path.QTrait.Segments) > 0 {
		last := path.QTrait.Segments[len(path.QTrait.Segments)-1]
		if last.Args != nil {
			for _, a := range last.Args.Args {
				cName := r3GenericArgConstParam(a, constParams)
				if cName != "" && !ck.r3TraitHasGenericConstImplForUnit(tr) && !r3GenericsHasBoundForUnitTrait(gens, tr.Name) {
					ck.errorf(path.Pos, "E0277", "the trait bound `(): %s<%s>` is not satisfied", tr.Name, cName)
					return
				}
			}
		}
	}

	// Subcase 1d: Generic type param `<T as Trait<Args>>::Assoc` where `T` lacks matching bound (or `Self: Sized` on assoc type).
	if pName := r3BarePathName(qSelf); pName != "" && tyParams[pName] {
		// Check `where Self: Sized` on associated type when `T: ?Sized` (`dyn-compatibility__assoc_type_bounds_sized_used.rs`).
		assocName := path.Segments[0].Name
		if tr.Item != nil && r3ParamIsExplicitlyMaybeSized(gens, pName) {
			for _, sub := range tr.Item.Items {
				if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assocName {
					if r3WhereHasSelfSized(&ta.Generics) {
						ck.errorf(path.Pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", pName)
						return
					}
				}
			}
		}
		// Check if `tr` has any blanket impl for a bare type param.
		if !ck.r3TraitHasBlanketImpl(tr) {
			// Check whether `pName` has a bound matching `tr` (including supertraits) AND matching concrete type args!
			if !ck.r3ParamSatisfiesTraitPath(pName, tr, path.QTrait, mod, gens, tyParams) {
				ck.errorf(path.Pos, "E0277", "the trait bound `%s: %s` is not satisfied", pName, tr.Name)
				return
			}
		}
		return
	}

	// Subcase 1e: Projection QSelf `<Self::Container as Container<...>>::IDContainer` or
	// `<<Self::TypeC<'a> as TraitB>::TypeB as TraitA>::TypeA` or `<Col::SqlType as IntoNullable>::Nullable`.
	if qpt, ok := qSelf.(*syntax.PathType); ok && qpt.Path != nil {
		isProj := qpt.Path.QSelf != nil ||
			(!qpt.Path.Global && len(qpt.Path.Segments) == 2 && (qpt.Path.Segments[0].Name == "Self" || tyParams[qpt.Path.Segments[0].Name]))
		if isProj && !ck.r3TraitHasUnconditionalBlanketImpl(tr) {
			// Check if any bound on the projected associated type OR any where clause in `gens` satisfies `tr`!
			if !ck.r3ProjectionSatisfiesTrait(qpt.Path, tr, curImpl, curTrait, mod, gens) {
				if ck.r3TraitIsUninhabited(tr, map[*TraitDef]bool{}) || !ck.r3TraitHasBlanketImpl(tr) {
					ck.errorf(path.Pos, "E0277", "the trait bound for `%s` is not satisfied", tr.Name)
					return
				}
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Rule 4A-2: Generics/Where-clause bounds & impl header checks (E0277)

func (ck *checker) r3CheckGenericsBoundsE0277(it syntax.Item, g *syntax.Generics, mod *Module, gens []*syntax.Generics) {
	tyParams := r3CollectTypeParamsSet(gens)
	// Check concrete / normalized projection where clauses on traits/structs/enums/impls
	// (`const-generics__issues__issue-67185-2.rs`, `issue-89118.rs`).
	// Note: fn definitions trust caller-asserted where clauses until called.
	if _, isFn := it.(*syntax.FnItem); !isFn {
		for _, w := range g.Where {
			for _, b := range w.Bounds {
				if b.Trait == nil {
					continue
				}
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
				tr, ok := ent.(*TraitDef)
				if !ok || tr == nil || tr.Mod == nil || tr.Mod.Crate == ck.in.g.std {
					continue
				}
				// Neither `w.Type` nor `b.Trait` may mention any generic param, `Self`, or non-'static lifetime param.
				if !r3TypeMentionsAnyParamOrSelf(w.Type, tyParams) && !r3PathMentionsAnyParamOrSelf(b.Trait, tyParams) && !r3TypeMentionsNamedLifetime(w.Type, gens) {
					if ck.r3TraitIsUninhabited(tr, map[*TraitDef]bool{}) {
						ck.errorf(typePos(w.Type), "E0277", "the trait bound for `%s` is not satisfied", tr.Name)
						continue
					}
					// Check concrete normalized array/projection type against user trait impls!
					if normKey := ck.r3NormalizeConcreteKeyWithArrayLen(w.Type, mod, 0); normKey != "" && ck.closedCrate() {
						if !ck.r3ConcreteKeySatisfiesUserTrait(normKey, tr) {
							ck.errorf(typePos(w.Type), "E0277", "the trait bound for `%s` is not satisfied", tr.Name)
							continue
						}
					}
				}
			}
		}
	}

	// Check non-Self where clauses on traits bounded on generic params (`suggestions__correct-binder-for-arbitrary-bound-sugg.rs`)
	// and assoc equality bound propagation (`dropck__dropck-only-error-gat.rs`: `T2: Trait2<Associated = T1::Associated>`).
	checkParamBounds := func(paramName string, bs []syntax.Bound, pos syntax.Pos) {
		for _, b := range bs {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
			tr, ok := ent.(*TraitDef)
			if !ok || tr == nil || tr.Item == nil || tr.Mod == nil || tr.Mod.Crate == ck.in.g.std {
				continue
			}
			// Non-Self where clause on trait (e.g. `trait Foo where for<'a> &'a Self: Bar` on `fn foo<T: Foo>()`).
			if _, isTrait := it.(*syntax.TraitItem); !isTrait && paramName != "" && tyParams[paramName] {
				for _, tw := range tr.Item.Generics.Where {
					if rt, ok := r3UnwrapParen(tw.Type).(*syntax.RefType); ok && r3IsSelfPathType(rt.Elem) {
						for _, tb := range tw.Bounds {
							if tb.Trait == nil {
								continue
							}
							var bEnt any
							ck.quiet(func() { bEnt = ck.in.resolvePathIn(tb.Trait, nsType, tr.Mod, nil) })
							reqTr, ok := bEnt.(*TraitDef)
							if !ok || reqTr == nil || reqTr.Mod == nil || reqTr.Mod.Crate == ck.in.g.std {
								continue
							}
							if !ck.r3TraitHasBlanketImplForRef(reqTr) && !r3GenericsHasRefParamBound(gens, paramName, reqTr.Name) {
								ck.errorf(pos, "E0277", "the trait bound `for<'a> &'a %s: %s` is not satisfied", paramName, reqTr.Name)
							}
						}
					}
				}
			}

			// Associated type equality constraint `T2: Trait2<Associated = T1::Associated>`
			// where `Trait2::Associated: Clone` requires `T1::Associated: Clone`!
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args == nil {
				continue
			}
			for _, a := range last.Args.Args {
				if a.AssocName == "" || a.Type == nil {
					continue
				}
				// Find bounds on `tr`'s associated type `a.AssocName`.
				ta := ck.r3FindAssocTypeInTrait(tr, a.AssocName, map[*TraitDef]bool{})
				if ta == nil || len(ta.Bounds) == 0 {
					continue
				}
				// Check if RHS is `T1::Assoc1`!
				rhsPt, ok := r3UnwrapParen(a.Type).(*syntax.PathType)
				if !ok || rhsPt.Path == nil || rhsPt.Path.QSelf != nil || rhsPt.Path.Global || len(rhsPt.Path.Segments) != 2 {
					continue
				}
				rhsParam := rhsPt.Path.Segments[0].Name
				rhsAssoc := rhsPt.Path.Segments[1].Name
				if !tyParams[rhsParam] {
					continue
				}
				for _, reqB := range ta.Bounds {
					if reqB.Trait == nil || reqB.Maybe {
						continue
					}
					var reqEnt any
					ck.quiet(func() { reqEnt = ck.in.resolvePathIn(reqB.Trait, nsType, tr.Mod, nil) })
					reqTr, ok := reqEnt.(*TraitDef)
					if !ok || reqTr == nil {
						continue
					}
					if reqTr.Name == "Sized" {
						continue
					}
					if !ck.r3ParamAssocHasBound(rhsParam, rhsAssoc, reqTr, mod, gens) {
						ck.errorf(a.AssocPos, "E0277", "the trait bound `%s::%s: %s` is not satisfied", rhsParam, rhsAssoc, reqTr.Name)
					}
				}
			}
		}
	}

	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam {
			checkParamBounds(p.Name, p.Bounds, p.Pos)
		}
	}
	for _, w := range g.Where {
		pName := r3BarePathName(w.Type)
		checkParamBounds(pName, w.Bounds, typePos(w.Type))
	}
}

// Check `fn run_query<User: Authz>(auth: AuthSession<User::AuthnBackend>)` where
// `Authz::AuthnBackend: AuthnBackend<User = Self>` and `AuthnBackend::User: AuthUser`,
// requiring `User: AuthUser`!
func (ck *checker) r3CheckFnSigAssocBoundsE0277(fn *syntax.FnItem, mod *Module, gens []*syntax.Generics) {
	tyParams := r3CollectTypeParamsSet(gens)
	checkTy := func(t syntax.Type) {
		if t == nil {
			return
		}
		visitSyntax(t, func(n any) bool {
			pt, ok := n.(*syntax.PathType)
			if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
				return true
			}
			last := pt.Path.Segments[len(pt.Path.Segments)-1]
			if last.Args == nil {
				return true
			}
			// Check any type arg of form `User::AuthnBackend`.
			for _, a := range last.Args.Args {
				apt, ok := r3UnwrapParen(a.Type).(*syntax.PathType)
				if !ok || apt.Path == nil || apt.Path.QSelf != nil || apt.Path.Global || len(apt.Path.Segments) != 2 {
					continue
				}
				uParam := apt.Path.Segments[0].Name
				uAssoc := apt.Path.Segments[1].Name
				if !tyParams[uParam] {
					continue
				}
				// Find bound trait on `uParam` declaring `type uAssoc: TargetTrait<SubAssoc = Self>`.
				for _, b := range r3AllBoundsInStack(gens, uParam) {
					if b.Trait == nil {
						continue
					}
					var bEnt any
					ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
					uTr, ok := bEnt.(*TraitDef)
					if !ok || uTr == nil {
						continue
					}
					ta := ck.r3FindAssocTypeInTrait(uTr, uAssoc, map[*TraitDef]bool{})
					if ta == nil {
						continue
					}
					for _, tab := range ta.Bounds {
						if tab.Trait == nil || len(tab.Trait.Segments) == 0 {
							continue
						}
						tabLast := tab.Trait.Segments[len(tab.Trait.Segments)-1]
						if tabLast.Args == nil {
							continue
						}
						var tEnt any
						ck.quiet(func() { tEnt = ck.in.resolvePathIn(tab.Trait, nsType, uTr.Mod, nil) })
						tTr, ok := tEnt.(*TraitDef)
						if !ok || tTr == nil {
							continue
						}
						for _, ga := range tabLast.Args.Args {
							if ga.AssocName != "" && r3IsSelfPathType(ga.Type) {
								// `tTr::ga.AssocName` is equated to `Self` (= `uParam`)!
								// Check every bound on `tTr::ga.AssocName` against `uParam`!
								subTA := ck.r3FindAssocTypeInTrait(tTr, ga.AssocName, map[*TraitDef]bool{})
								if subTA == nil {
									continue
								}
								for _, subB := range subTA.Bounds {
									if subB.Trait == nil || subB.Maybe {
										continue
									}
									var subEnt any
									ck.quiet(func() { subEnt = ck.in.resolvePathIn(subB.Trait, nsType, tTr.Mod, nil) })
									reqTr, ok := subEnt.(*TraitDef)
									if !ok || reqTr == nil || reqTr.Mod == nil || reqTr.Mod.Crate == ck.in.g.std {
										continue
									}
									if !ck.r3TraitHasBlanketImpl(reqTr) && !ck.r3ParamSatisfiesTrait(uParam, reqTr, mod, gens) {
										ck.errorf(typePos(a.Type), "E0277", "the trait bound `%s: %s` is not satisfied", uParam, reqTr.Name)
									}
								}
							}
						}
					}
				}
			}
			return true
		})
	}
	for _, p := range fn.Sig.Params {
		checkTy(p.Type)
	}
	checkTy(fn.Sig.Ret)
}

// Check impl header:
// - `impl<T> Overlap<for<'a> fn(&'a (), Assoc<'a, T>)> for T {}` where `Assoc` expands to `<T as ToUnit<'a>>::Unit` without `T: ToUnit`!
// - `impl HasComponent<<Foo as Component<Foo>>::Interface> for Foo {}` where `Component<M>` requires `M: HasComponent<()>`.
func (ck *checker) r3CheckImplHeaderE0277(it *syntax.ImplItem, mod *Module) {
	if it == nil || it.Trait == nil || it.Negative {
		return
	}
	gens := []*syntax.Generics{&it.Generics}
	tyParams := r3CollectTypeParamsSet(gens)
	// Expand any local type alias inside `it.Trait` args and check resulting QPaths!
	visitSyntax(it.Trait, func(n any) bool {
		pt, ok := n.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, mod, nil) })
		ta, ok := ent.(*TypeAlias)
		if !ok || ta == nil || ta.Item == nil || ta.Item.Type == nil {
			return true
		}
		// Substitute type args of `pt.Path` into `ta.Item.Type` if it's a QPath `<T as Tr>::Assoc`!
		qpt, ok := r3UnwrapParen(ta.Item.Type).(*syntax.PathType)
		if !ok || qpt.Path == nil || qpt.Path.QSelf == nil || qpt.Path.QTrait == nil {
			return true
		}
		qSelfParam := r3BarePathName(qpt.Path.QSelf)
		if qSelfParam == "" {
			return true
		}
		// Find which type param index of `ta` is `qSelfParam`.
		taIdx := -1
		ti := 0
		for _, p := range ta.Item.Generics.Params {
			if p.Kind == syntax.TypeParam {
				if p.Name == qSelfParam {
					taIdx = ti
					break
				}
				ti++
			}
		}
		if taIdx < 0 {
			return true
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Args == nil {
			return true
		}
		ai := 0
		var actualSelf syntax.Type
		for _, a := range last.Args.Args {
			if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
				continue
			}
			if ai == taIdx {
				actualSelf = a.Type
				break
			}
			ai++
		}
		if actualName := r3BarePathName(actualSelf); actualName != "" && tyParams[actualName] {
			var trEnt any
			ck.quiet(func() { trEnt = ck.in.resolvePathIn(qpt.Path.QTrait, nsType, ta.Mod, nil) })
			if tr, ok := trEnt.(*TraitDef); ok && tr != nil && !ck.r3TraitHasBlanketImpl(tr) {
				if !ck.r3ParamSatisfiesTrait(actualName, tr, mod, gens) {
					ck.errorf(it.Pos, "E0277", "the trait bound `%s: %s` is not satisfied", actualName, tr.Name)
				}
			}
		}
		return true
	})

	// Check QPath inside `it.Trait` args whose trait impl requires a bound not satisfied by `it` itself
	// (`traits__issue-91594.rs`: `impl HasComponent<<Foo as Component<Foo>>::Interface> for Foo {}`).
	if len(it.Trait.Segments) > 0 {
		last := it.Trait.Segments[len(it.Trait.Segments)-1]
		if last.Args != nil {
			for _, a := range last.Args.Args {
				qpt, ok := r3UnwrapParen(a.Type).(*syntax.PathType)
				if !ok || qpt.Path == nil || qpt.Path.QSelf == nil || qpt.Path.QTrait == nil {
					continue
				}
				qSelfTd := ck.r3ResolvePathTypeDef(qpt.Path.QSelf, mod)
				if qSelfTd == nil {
					continue
				}
				var qTrEnt any
				ck.quiet(func() { qTrEnt = ck.in.resolvePathIn(qpt.Path.QTrait, nsType, mod, nil) })
				qTr, ok := qTrEnt.(*TraitDef)
				if !ok || qTr == nil || len(qTr.Impls) == 0 {
					continue
				}
				// If every impl of `qTr` for `qSelfTd` has a where bound `M: ReqTr<ConcreteArg>`
				// where `ReqTr` is the very trait `it` implements with a DIFFERENT (projection) arg,
				// and `qSelfTd` has no impl of `ReqTr<ConcreteArg>` -> E0277!
				var implTrEnt any
				ck.quiet(func() { implTrEnt = ck.in.resolvePathIn(it.Trait, nsType, mod, nil) })
				implTr, _ := implTrEnt.(*TraitDef)
				if implTr == nil || len(implTr.Impls) != 1 {
					continue
				}
				allFail := true
				checked := 0
				for _, qim := range qTr.Impls {
					if qim == nil || qim.Item == nil || ck.r3ResolvePathTypeDef(qim.Item.SelfTy, qim.Mod) != qSelfTd {
						continue
					}
					checked++
					// Look for bound `M: implTr<()>` on `qim` where `qim`'s assoc type is concrete and != `()`.
					var qimAssocKey string
					if len(qpt.Path.Segments) > 0 {
						assocName := qpt.Path.Segments[0].Name
						for _, sub := range qim.Item.Items {
							if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assocName && ta.Type != nil {
								qimAssocKey = ck.r3ConcreteTypeKey(ta.Type, qim.Mod, nil, nil, nil, 0)
							}
						}
					}
					implFails := false
					for _, p := range qim.Item.Generics.Params {
						for _, b := range p.Bounds {
							if b.Trait == nil {
								continue
							}
							var bEnt any
							ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, qim.Mod, nil) })
							if btr, ok := bEnt.(*TraitDef); ok && btr == implTr {
								bLast := b.Trait.Segments[len(b.Trait.Segments)-1]
								if bLast.Args != nil {
									for _, ba := range bLast.Args.Args {
										reqKey := ck.r3ConcreteTypeKey(ba.Type, qim.Mod, nil, nil, nil, 0)
										if reqKey != "" && qimAssocKey != "" && reqKey != qimAssocKey && !ck.r3TraitHasConcreteArgImplFor(implTr, qSelfTd, reqKey) {
											implFails = true
										}
									}
								}
							}
						}
					}
					if !implFails {
						allFail = false
					}
				}
				if checked > 0 && allFail {
					ck.errorf(it.Pos, "E0277", "the trait bound for `%s` is not satisfied", implTr.Name)
				}
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Rule 4A-3: `#[derive(Eq)]` with conditional `PartialEq` impl

func (ck *checker) r3CheckDeriveEqE0277(name string, attrs []syntax.Attr, g *syntax.Generics, mod *Module, pos syntax.Pos) {
	if !r3HasDerive(attrs, "Eq") || r3HasDerive(attrs, "PartialEq") || g == nil || len(g.Params) == 0 {
		return
	}
	var tyParams []string
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam {
			tyParams = append(tyParams, p.Name)
		}
	}
	if len(tyParams) == 0 {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.lookupName(mod, name, nsType) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil {
		return
	}
	peqTd := ck.r3LookupStdTrait("PartialEq")
	if peqTd == nil {
		return
	}
	// Check all `PartialEq` impls for `td`: if ALL of them require a bound on `td`'s type param
	// that is NOT implied by `Eq` (such as `Clone`, `Copy`, `Ord`, `Debug`, `Hash`, `Default`) -> E0277!
	matched := 0
	allNeedExtra := true
	for _, im := range peqTd.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) != td {
			continue
		}
		matched++
		needsExtra := false
		for _, p := range im.Item.Generics.Params {
			if p.Kind != syntax.TypeParam {
				continue
			}
			for _, b := range r3AllBoundsForParam(&im.Item.Generics, p.Name) {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				bn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
				if bn == "Clone" || bn == "Copy" || bn == "Ord" || bn == "Debug" || bn == "Hash" || bn == "Default" || bn == "Send" || bn == "Sync" {
					// If the struct/enum/union definition itself already requires this bound on its type param,
					// `#[derive(Eq)]` inherits it (e.g. `union W<T: Copy>`).
					if r3GenericsHasNamedTraitBound(g, bn) {
						continue
					}
					needsExtra = true
				}
			}
		}
		if !needsExtra {
			allNeedExtra = false
		}
	}
	if matched > 0 && allNeedExtra {
		ck.errorf(pos, "E0277", "the trait bound for `PartialEq` required by `#[derive(Eq)]` is not satisfied")
	}
}

// ---------------------------------------------------------------------------
// Function body Batch 4A checks

func (ck *checker) r3CheckFnBodyBatch4A(fn *syntax.FnItem, curImpl *syntax.ImplItem, curTrait *syntax.TraitItem, mod *Module, gens []*syntax.Generics) {
	tyParams := r3CollectTypeParamsSet(gens)
	varTypes := map[string]syntax.Type{}
	varInits := map[string]syntax.Expr{}
	if fn.Sig.SelfParam != nil && curImpl != nil {
		if fn.Sig.SelfParam.Type != nil {
			varTypes["self"] = fn.Sig.SelfParam.Type
		} else if fn.Sig.SelfParam.Ref {
			varTypes["self"] = &syntax.RefType{Lifetime: fn.Sig.SelfParam.Lifetime, Mut: fn.Sig.SelfParam.Mut, Elem: curImpl.SelfTy}
		} else {
			varTypes["self"] = curImpl.SelfTy
		}
	}
	for _, p := range fn.Sig.Params {
		if id, ok := p.Pat.(*syntax.IdentPat); ok && id.Name != "" && id.Name != "_" {
			varTypes[id.Name] = p.Type
		}
	}
	visitSyntax(fn.Body, func(n any) bool {
		if ls, ok := n.(*syntax.LetStmt); ok {
			if id, ok := ls.Pat.(*syntax.IdentPat); ok && id.Name != "" && id.Name != "_" {
				if ls.Type != nil {
					varTypes[id.Name] = ls.Type
				}
				if ls.Init != nil {
					varInits[id.Name] = ls.Init
				}
			}
		}
		return true
	})

	// Rule 4A-5: RPIT return checks:
	// - returning `!` (`unimplemented!()` / `todo!()` / `loop {}`) where `!` doesn't implement the RPIT trait.
	// - returning `[a]` where `Item = &u8` doesn't implement nested `IntoIterator`.
	// - returning `Uwu::<10, 12>` or `1_u64` with const generic default mismatch (`const-generics__defaults__rp_impl_trait_fail.rs`).
	ck.r3CheckRPITReturnE0277(fn, mod, varTypes)

	visitSyntax(fn.Body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.AssignExpr:
			// Rule 4A-4: DST assignment to unsized field (`f5.ptr = ...`, `f5.2 = ...`).
			ck.r3CheckDSTFieldAssignE0277(n, mod, varTypes)
		case *syntax.CallExpr:
			// Rule 4A-5 & 4A-6: call-site Fn* mismatch, closure trailing semicolon, uninhabited/HRTB/derive/From bounds.
			ck.r3CheckCallSiteE0277(n, mod, gens, tyParams, varTypes, varInits)
		case *syntax.MethodCallExpr:
			// Rule 4A-6: method call-site where bounds (`self.unsatisfied()`, `(&mut EmptyIter).consume(())`, `wrapper.do_something_wrapper(...)`, `((),).into()`, `S.run(|| { 5u8; })`).
			ck.r3CheckMethodCallSiteE0277(n, curImpl, mod, gens, tyParams, varTypes, varInits)
		}
		return true
	})
}

// Rule 4A-4: DST assignment `f5.ptr = ...` or `f5.2 = ...` where `f5: &mut Fat<dyn Trait>`.
func (ck *checker) r3CheckDSTFieldAssignE0277(ae *syntax.AssignExpr, mod *Module, varTypes map[string]syntax.Type) {
	if ae.Op != "=" {
		return
	}
	fe, ok := ae.L.(*syntax.FieldExpr)
	if !ok {
		return
	}
	rpe, ok := fe.X.(*syntax.PathExpr)
	if !ok || rpe.Path == nil || len(rpe.Path.Segments) != 1 {
		return
	}
	recvTy := varTypes[rpe.Path.Segments[0].Name]
	if recvTy == nil {
		return
	}
	pt, ok := r3UnwrapParen(r3StripRefs(recvTy)).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil || td.Item == nil {
		return
	}
	si, ok := td.Item.(*syntax.StructItem)
	if !ok {
		return
	}
	// Map struct type params -> provided args.
	paramArgs := map[string]syntax.Type{}
	var tps []string
	for _, p := range si.Generics.Params {
		if p.Kind == syntax.TypeParam {
			tps = append(tps, p.Name)
		}
	}
	ti := 0
	for _, a := range last.Args.Args {
		if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
			continue
		}
		if ti < len(tps) {
			paramArgs[tps[ti]] = a.Type
		}
		ti++
	}
	// Find field `fe.Name` (by name or tuple index).
	var fieldTy syntax.Type
	for idx, f := range si.Fields {
		if f.Name == fe.Name || (f.Name == "" && fe.Name == r3IntStr(idx)) {
			fieldTy = f.Type
			break
		}
	}
	if fieldTy == nil {
		return
	}
	if pName := r3BarePathName(fieldTy); pName != "" {
		if actual, ok := paramArgs[pName]; ok {
			actual = r3UnwrapParen(actual)
			if _, isDyn := actual.(*syntax.DynTraitType); isDyn {
				ck.errorf(ae.Pos, "E0277", "the size for values of type `dyn ...` cannot be known at compilation time")
			} else if _, isSlice := actual.(*syntax.SliceType); isSlice {
				ck.errorf(ae.Pos, "E0277", "the size for values of type `[_]` cannot be known at compilation time")
			} else if r3BarePathName(actual) == "str" {
				ck.errorf(ae.Pos, "E0277", "the size for values of type `str` cannot be known at compilation time")
			}
		}
	}
}

// Rule 4A-5: RPIT return checks (`impl Add<u32>` returning `!`, nested `IntoIterator`, const default mismatch).
func (ck *checker) r3CheckRPITReturnE0277(fn *syntax.FnItem, mod *Module, varTypes map[string]syntax.Type) {
	retIT, ok := r3UnwrapParen(fn.Sig.Ret).(*syntax.ImplTraitType)
	if !ok || retIT == nil || len(retIT.Bounds) == 0 {
		return
	}
	rets := r3ReturnExprs(fn.Body)
	if len(rets) == 0 {
		return
	}

	// Subcase 5a: All return expressions diverge (`unimplemented!()`, `todo!()`, `panic!()`, `loop {}` without break value).
	allDiverge := true
	for _, re := range rets {
		if !r3ExprAlwaysDiverges(re) {
			allDiverge = false
			break
		}
	}
	if allDiverge {
		for _, b := range retIT.Bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
			tr, ok := ent.(*TraitDef)
			if !ok || tr == nil {
				continue
			}
			if tr.Mod == nil || tr.Mod.Crate == ck.in.g.std {
				switch tr.Name {
				case "Add", "Sub", "Mul", "Div", "Rem", "Iterator", "IntoIterator", "Future", "Default", "Display", "Fn", "FnMut", "FnOnce":
					ck.errorf(typePos(fn.Sig.Ret), "E0277", "the trait bound `!: %s` is not satisfied", tr.Name)
					return
				}
			} else if !ck.r3TraitHasBlanketImpl(tr) {
				ck.errorf(typePos(fn.Sig.Ret), "E0277", "the trait bound `!: %s` is not satisfied", tr.Name)
				return
			}
		}
	}

	// Subcase 5b: `-> impl IntoIterator<Item = impl ... + IntoIterator<...>>` returning `[a]` where `a: &u8`.
	if len(rets) == 1 {
		if ae, ok := rets[0].(*syntax.ArrayExpr); ok && len(ae.Elems) > 0 {
			for _, b := range retIT.Bounds {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				last := b.Trait.Segments[len(b.Trait.Segments)-1]
				if last.Name != "IntoIterator" || last.Args == nil {
					continue
				}
				for _, a := range last.Args.Args {
					if a.AssocName == "Item" && a.Type != nil {
						if itemIT, ok := r3UnwrapParen(a.Type).(*syntax.ImplTraitType); ok {
							needsIntoIter := false
							for _, ib := range itemIT.Bounds {
								if ib.Trait != nil && len(ib.Trait.Segments) > 0 && ib.Trait.Segments[len(ib.Trait.Segments)-1].Name == "IntoIterator" {
									needsIntoIter = true
								}
							}
							if needsIntoIter {
								// Check if element `ae.Elems[0]` has type `&prim` (e.g. `&u8`)!
								if epe, ok := ae.Elems[0].(*syntax.PathExpr); ok && epe.Path != nil && len(epe.Path.Segments) == 1 {
									if elemTy := varTypes[epe.Path.Segments[0].Name]; elemTy != nil {
										if rt, ok := r3UnwrapParen(elemTy).(*syntax.RefType); ok && primitiveTypeNames[r3BarePathName(rt.Elem)] {
											ck.errorf(typePos(fn.Sig.Ret), "E0277", "the trait bound `&%s: IntoIterator` is not satisfied", r3BarePathName(rt.Elem))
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

	// Subcase 5c: Const generic default mismatch (`Uwu::<10, 12>` against `impl<const N: u32> Trait for Uwu<N>`,
	// or `1_u64` against `impl Traitor<1, 2> for u64` when return is `impl Traitor` with defaults `<1, 1>`).
	if len(rets) == 1 {
		for _, b := range retIT.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
			tr, ok := ent.(*TraitDef)
			if !ok || tr == nil || tr.Item == nil || tr.Mod == nil || tr.Mod.Crate == ck.in.g.std {
				continue
			}
			// Returning `Uwu::<10, 12>` (struct with 2 distinct const args) when `impl<const N> Trait for Uwu<N>` defaults `M = N`!
			if pe, ok := rets[0].(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
				pLast := pe.Path.Segments[len(pe.Path.Segments)-1]
				if pLast.Args != nil && len(pLast.Args.Args) >= 2 {
					var sEnt any
					ck.quiet(func() { sEnt = ck.in.resolvePathIn(pe.Path, nsType, mod, nil) })
					if td, ok := sEnt.(*TypeDef); ok && td != nil && td.Item != nil {
						if ck.r3StructConstArgsFailTraitImpls(td, pLast.Args, tr) {
							ck.errorf(typePos(fn.Sig.Ret), "E0277", "the trait bound for `%s` is not satisfied", tr.Name)
							return
						}
					}
				}
			}
			// Returning `1_u64` against `impl Traitor` whose const defaults `<1, 1>` don't match `impl Traitor<1, 2> for u64`!
			if litTy := r3LiteralSuffixType(rets[0]); litTy != "" {
				if ck.r3PrimReturnFailsTraitConstDefaults(litTy, b.Trait, tr) {
					ck.errorf(typePos(fn.Sig.Ret), "E0277", "the trait bound `%s: %s` is not satisfied", litTy, tr.Name)
					return
				}
			}
		}
	}
}

// Rule 4A-6: Call-site E0277 checks.
func (ck *checker) r3CheckCallSiteE0277(ce *syntax.CallExpr, mod *Module, gens []*syntax.Generics, tyParams map[string]bool, varTypes map[string]syntax.Type, varInits map[string]syntax.Expr) {
	pe, ok := ce.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, mod, nil) })
	callee, ok := ent.(*FnDef)
	if !ok || callee == nil || callee.Item == nil {
		return
	}
	calleeGen := &callee.Item.Sig.Generics

	// 6a. `impl Fn*` signature/trait mismatch (`trait-bounds__mismatch-fn-trait.rs`).
	for i, arg := range ce.Args {
		if i >= len(callee.Item.Sig.Params) {
			break
		}
		calleeFns := r3ParamFnTraitBounds(callee.Item.Sig.Params[i].Type, calleeGen)
		if len(calleeFns) == 0 {
			continue
		}
		if ape, ok := arg.(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
			if argTy := varTypes[ape.Path.Segments[0].Name]; argTy != nil {
				argFns := r3ParamFnTraitBoundsWithName(argTy, gens)
				if len(argFns) > 0 {
					calleeFnNames := r3ParamFnTraitBoundsWithName(callee.Item.Sig.Params[i].Type, []*syntax.Generics{calleeGen})
					if len(calleeFnNames) == 1 && len(argFns) == 1 {
						if !r3FnBoundSatisfies(argFns[0], calleeFnNames[0], mod, ck) {
							ck.errorf(arg.ExprPos(), "E0277", "expected a closure implementing `%s`", calleeFnNames[0].Name)
							return
						}
					}
				}
			}
		}
		// 6b. Closure argument returning `()` (trailing semicolon) when `R: Trait` and `(): !Trait` (`suggestions__closure-arg-trailing-semicolon.rs`).
		cl := r3ResolveClosureExpr(arg, varInits)
		if cl != nil && r3ClosureDefinitelyReturnsUnit(cl) {
			for _, cf := range calleeFns {
				if cf.Args != nil && cf.Args.Paren && cf.Args.Output != nil {
					rParam := r3BarePathName(cf.Args.Output)
					if rParam != "" {
						for _, rb := range r3AllBoundsForParam(calleeGen, rParam) {
							if rb.Trait == nil || rb.Maybe {
								continue
							}
							var rEnt any
							ck.quiet(func() { rEnt = ck.in.resolvePathIn(rb.Trait, nsType, callee.Mod, nil) })
							if rTr, ok := rEnt.(*TraitDef); ok && rTr != nil && rTr.Mod != nil && rTr.Mod.Crate != ck.in.g.std {
								if !ck.r3ConcreteKeySatisfiesUserTrait("()", rTr) {
									ck.errorf(arg.ExprPos(), "E0277", "the trait bound `(): %s` is not satisfied", rTr.Name)
									return
								}
							}
						}
					}
				}
			}
		}
	}

	// 6c. Concrete where-clause `for<'a> Foo: From<&'a String>` (`traits__explicit-reference-cast-hrtb.rs`).
	for _, w := range calleeGen.Where {
		wTd := ck.r3ResolvePathTypeDef(w.Type, callee.Mod)
		if wTd == nil || wTd.Mod == nil || wTd.Mod.Crate == ck.in.g.std {
			continue
		}
		for _, b := range w.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			var trEnt any
			ck.quiet(func() { trEnt = ck.in.resolvePathIn(b.Trait, nsType, callee.Mod, nil) })
			tr, ok := trEnt.(*TraitDef)
			if !ok || tr == nil {
				continue
			}
			if tr.Name == "From" && (tr.Mod == nil || tr.Mod.Crate == ck.in.g.std) {
				// `Foo: From<&'a String>` where `Foo` has no `From` impl for `&String` (and `From<T> for T` doesn't match!).
				last := b.Trait.Segments[len(b.Trait.Segments)-1]
				if last.Args != nil {
					for _, a := range last.Args.Args {
						if a.Type != nil && a.AssocName == "" {
							argKey := ck.r3ConcreteTypeKey(a.Type, callee.Mod, nil, nil, nil, 0)
							selfKey := "adt:" + wTd.Path + "<>"
							if argKey != "" && argKey != selfKey && !ck.r3UserTypeHasFromImplFor(wTd, argKey, tr) {
								ck.errorf(ce.Pos, "E0277", "the trait bound `%s: From<...>` is not satisfied", wTd.Name)
								return
							}
						}
					}
				}
			}
		}
	}

	// 6d. Callee has a where-clause bound requiring an **uninhabited** user trait
	// (`higher-ranked__hrtb-with-assoc-type-projection.rs`, `issue-60218`, `issue-89333`, `where-clause-doesnt-apply.rs`).
	// Skip when any arg/turbofish is `dyn Trait` (since `dyn Tr: Tr` even with 0 impls) or mentions outer generic params.
	if r3CallArgsAndTurboAreConcreteNonDyn(ce, pe.Path, varTypes, tyParams) {
		calleeGens := []*syntax.Generics{calleeGen}
		for _, w := range calleeGen.Where {
			// If w.Type is a ?Sized param, `dyn Tr` could satisfy Tr without any impl blocks.
			if wp := r3BarePathName(w.Type); wp != "" && r3ParamIsExplicitlyMaybeSized(calleeGens, wp) {
				continue
			}
			for _, b := range w.Bounds {
				if b.Trait == nil {
					continue
				}
				var trEnt any
				ck.quiet(func() { trEnt = ck.in.resolvePathIn(b.Trait, nsType, callee.Mod, nil) })
				if tr, ok := trEnt.(*TraitDef); ok && tr != nil && ck.r3TraitIsUninhabited(tr, map[*TraitDef]bool{}) {
					ck.errorf(ce.Pos, "E0277", "the trait bound for `%s` is not satisfied", tr.Name)
					return
				}
			}
		}
		for _, p := range calleeGen.Params {
			if r3ParamIsExplicitlyMaybeSized(calleeGens, p.Name) {
				continue
			}
			for _, b := range p.Bounds {
				if b.Trait == nil {
					continue
				}
				var trEnt any
				ck.quiet(func() { trEnt = ck.in.resolvePathIn(b.Trait, nsType, callee.Mod, nil) })
				if tr, ok := trEnt.(*TraitDef); ok && tr != nil && ck.r3TraitIsUninhabited(tr, map[*TraitDef]bool{}) {
					ck.errorf(ce.Pos, "E0277", "the trait bound for `%s` is not satisfied", tr.Name)
					return
				}
			}
		}
		// Check APIT `impl Foo` param bounds for uninhabited traits (`needs_foo(())`).
		for _, p := range callee.Item.Sig.Params {
			if pit, ok := r3UnwrapParen(p.Type).(*syntax.ImplTraitType); ok {
				hasMaybeSized := false
				for _, b := range pit.Bounds {
					if b.Maybe {
						hasMaybeSized = true
					}
				}
				if hasMaybeSized {
					continue
				}
				for _, b := range pit.Bounds {
					if b.Trait == nil {
						continue
					}
					var trEnt any
					ck.quiet(func() { trEnt = ck.in.resolvePathIn(b.Trait, nsType, callee.Mod, nil) })
					if tr, ok := trEnt.(*TraitDef); ok && tr != nil && ck.r3TraitIsUninhabited(tr, map[*TraitDef]bool{}) {
						ck.errorf(ce.Pos, "E0277", "the trait bound for `%s` is not satisfied", tr.Name)
						return
					}
				}
			}
		}
	}

	// 6e. Turbofish `require::<&'static mut u8>()` (`derives__imperfect-derive-higher-ranked.rs`)
	// and `foo::<S>(s)` (`suggestions__imm-ref-trait-object-literal-bound-regions.rs`).
	last := pe.Path.Segments[len(pe.Path.Segments)-1]
	if last.Args != nil {
		var turboTypes []syntax.Type
		for _, a := range last.Args.Args {
			if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
				turboTypes = append(turboTypes, a.Type)
			}
		}
		var cTyParams []string
		for _, p := range calleeGen.Params {
			if p.Kind == syntax.TypeParam {
				cTyParams = append(cTyParams, p.Name)
			}
		}
		subst := map[string]syntax.Type{}
		for i, pn := range cTyParams {
			if i < len(turboTypes) {
				subst[pn] = turboTypes[i]
			}
		}
		for _, w := range calleeGen.Where {
			// Check `for<'a> S<'a, T>: Clone` where `S` has `#[derive(Clone)]` and `T = &'static mut u8` (not Clone!).
			if pt, ok := r3UnwrapParen(w.Type).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil {
				var sEnt any
				ck.quiet(func() { sEnt = ck.in.resolvePathIn(pt.Path, nsType, callee.Mod, nil) })
				if stdDef, ok := sEnt.(*TypeDef); ok && stdDef != nil && stdDef.Item != nil && r3HasDerive(itemAttrs(stdDef.Item), "Clone") {
					hasCloneBound := false
					for _, b := range w.Bounds {
						if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Clone" {
							hasCloneBound = true
						}
					}
					if hasCloneBound {
						pLast := pt.Path.Segments[len(pt.Path.Segments)-1]
						if pLast.Args != nil {
							for _, a := range pLast.Args.Args {
								if pn := r3BarePathName(a.Type); pn != "" {
									if actual, ok := subst[pn]; ok {
										if rt, ok := r3UnwrapParen(actual).(*syntax.RefType); ok && rt.Mut {
											ck.errorf(ce.Pos, "E0277", "the trait bound `&mut _: Clone` is not satisfied")
											return
										}
									}
								}
							}
						}
					}
				}
			}
			// Check `for<'b> &'b X: Trait` where `X = S`, and `Trait` is NOT implemented for `&S` (only `&mut S`!).
			if rt, ok := r3UnwrapParen(w.Type).(*syntax.RefType); ok && !rt.Mut {
				if xName := r3BarePathName(rt.Elem); xName != "" {
					if actual, ok := subst[xName]; ok {
						actualTd := ck.r3ResolvePathTypeDef(actual, mod)
						if actualTd != nil {
							for _, b := range w.Bounds {
								if b.Trait == nil {
									continue
								}
								var trEnt any
								ck.quiet(func() { trEnt = ck.in.resolvePathIn(b.Trait, nsType, callee.Mod, nil) })
								if tr, ok := trEnt.(*TraitDef); ok && tr != nil && tr.Mod != nil && tr.Mod.Crate != ck.in.g.std {
									if !ck.r3TraitImplementedForSharedRef(tr, actualTd) {
										ck.errorf(ce.Pos, "E0277", "the trait bound `for<'b> &'b %s: %s` is not satisfied", actualTd.Name, tr.Name)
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

	// 6f. `process(Test(0, 1))` conditional impl with unsatisfiable assoc equality bound (`conditionally-implemented-trait-158423.rs`)
	// and `icey_bounds(&p)` where `Empty: Dummy<EmptyMarker>` requires `EmptyBis: Foo` (`suggestions__issue-96223.rs`).
	for i, arg := range ce.Args {
		if i >= len(callee.Item.Sig.Params) {
			break
		}
		pTy := r3StripRefs(callee.Item.Sig.Params[i].Type)
		pName := r3BarePathName(pTy)
		if pName == "" {
			continue
		}
		argExpr := arg
		if re, ok := arg.(*syntax.RefExpr); ok {
			argExpr = re.X
		}
		argTd := ck.r3ExprConcreteUserTypeDefOrCallCtor(argExpr, mod, varTypes, varInits)
		if argTd == nil {
			continue
		}
		for _, b := range r3AllBoundsForParam(calleeGen, pName) {
			if b.Trait == nil {
				continue
			}
			var trEnt any
			ck.quiet(func() { trEnt = ck.in.resolvePathIn(b.Trait, nsType, callee.Mod, nil) })
			tr, ok := trEnt.(*TraitDef)
			if !ok || tr == nil || tr.Mod == nil || tr.Mod.Crate == ck.in.g.std {
				continue
			}
			if ck.r3ConcreteTypeFailsConditionalTraitImpl(argTd, tr, b.Trait, callee.Mod) {
				ck.errorf(ce.Pos, "E0277", "the trait bound `%s: %s` is not satisfied", argTd.Name, tr.Name)
				return
			}
		}
	}
}

// Rule 4A-6 (Method calls):
func (ck *checker) r3CheckMethodCallSiteE0277(mc *syntax.MethodCallExpr, curImpl *syntax.ImplItem, mod *Module, gens []*syntax.Generics, tyParams map[string]bool, varTypes map[string]syntax.Type, varInits map[string]syntax.Expr) {
	// M1: `self.unsatisfied()` where inherent method has `where T: Bar<N>` not satisfied by impl/fn bounds (`consts__ct-var-in-collect_all_mismatches.rs`).
	if curImpl != nil && curImpl.Trait == nil {
		if rpe, ok := mc.Recv.(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 && rpe.Path.Segments[0].Name == "self" {
			for _, sub := range curImpl.Items {
				mfn, ok := sub.(*syntax.FnItem)
				if !ok || mfn.Name != mc.Method {
					continue
				}
				for _, w := range mfn.Sig.Generics.Where {
					pName := r3BarePathName(w.Type)
					if pName == "" || !tyParams[pName] {
						continue
					}
					for _, b := range w.Bounds {
						if b.Trait == nil {
							continue
						}
						var trEnt any
						ck.quiet(func() { trEnt = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
						if tr, ok := trEnt.(*TraitDef); ok && tr != nil && tr.Mod != nil && tr.Mod.Crate != ck.in.g.std {
							if !ck.r3TraitHasBlanketImpl(tr) && !ck.r3ParamSatisfiesTrait(pName, tr, mod, gens) {
								ck.errorf(mc.Pos, "E0277", "the trait bound `%s: %s` is not satisfied", pName, tr.Name)
								return
							}
						}
					}
				}
			}
		}
	}

	// M2: `S.run(|| { 5u8; })` (closure returning `()` when method requires `R: Bar` and `(): !Bar`),
	// and `wrapper.do_something_wrapper(|value| ())` / `(&mut EmptyIter).consume(())` (method bound requires uninhabited trait!).
	recvExpr := mc.Recv
	if pe, ok := recvExpr.(*syntax.ParenExpr); ok {
		recvExpr = pe.X
	}
	if re, ok := recvExpr.(*syntax.RefExpr); ok {
		recvExpr = re.X
	}
	recvTd := ck.r3ExprConcreteUserTypeDefOrCallCtor(recvExpr, mod, varTypes, varInits)
	if recvTd != nil {
		// Check inherent methods on `recvTd` and trait methods implemented for `recvTd`.
		var candidateFns []*syntax.FnItem
		var candidateMods []*Module
		for _, im := range recvTd.Impls {
			if im == nil || im.Item == nil {
				continue
			}
			for _, sub := range im.Item.Items {
				if mfn, ok := sub.(*syntax.FnItem); ok && mfn.Name == mc.Method {
					candidateFns = append(candidateFns, mfn)
					candidateMods = append(candidateMods, im.Mod)
				}
			}
		}
		for _, tr := range ck.r3TraitsImplementedBy(recvTd) {
			if tr.Item == nil {
				continue
			}
			for _, sub := range tr.Item.Items {
				if mfn, ok := sub.(*syntax.FnItem); ok && mfn.Name == mc.Method {
					candidateFns = append(candidateFns, mfn)
					candidateMods = append(candidateMods, tr.Mod)
				}
			}
		}
		for idx, mfn := range candidateFns {
			mMod := candidateMods[idx]
			// Check uninhabited trait bounds in method's where clause!
			for _, w := range mfn.Sig.Generics.Where {
				for _, b := range w.Bounds {
					if b.Trait == nil {
						continue
					}
					var trEnt any
					ck.quiet(func() { trEnt = ck.in.resolvePathIn(b.Trait, nsType, mMod, nil) })
					if tr, ok := trEnt.(*TraitDef); ok && tr != nil && ck.r3TraitIsUninhabited(tr, map[*TraitDef]bool{}) {
						ck.errorf(mc.Pos, "E0277", "the trait bound for `%s` is not satisfied", tr.Name)
						return
					}
				}
			}
			// Check closure arg returning `()` when method requires `R: Bar` and `(): !Bar`!
			for ai, arg := range mc.Args {
				if ai >= len(mfn.Sig.Params) {
					break
				}
				cl := r3ResolveClosureExpr(arg, varInits)
				if cl == nil || !r3ClosureDefinitelyReturnsUnit(cl) {
					continue
				}
				for _, cf := range r3ParamFnTraitBounds(mfn.Sig.Params[ai].Type, &mfn.Sig.Generics) {
					if cf.Args != nil && cf.Args.Paren && cf.Args.Output != nil {
						rParam := r3BarePathName(cf.Args.Output)
						for _, rb := range r3AllBoundsForParam(&mfn.Sig.Generics, rParam) {
							if rb.Trait == nil || rb.Maybe {
								continue
							}
							var rEnt any
							ck.quiet(func() { rEnt = ck.in.resolvePathIn(rb.Trait, nsType, mMod, nil) })
							if rTr, ok := rEnt.(*TraitDef); ok && rTr != nil && rTr.Mod != nil && rTr.Mod.Crate != ck.in.g.std {
								if !ck.r3ConcreteKeySatisfiesUserTrait("()", rTr) {
									ck.errorf(arg.ExprPos(), "E0277", "the trait bound `(): %s` is not satisfied", rTr.Name)
									return
								}
							}
						}
					}
				}
			}
		}
	}

	// M3: `let _: Bar = ((),).into();` where `impl<T: Foo> From<T> for Bar` and `((),)` doesn't implement `Foo`!
	if mc.Method == "into" && len(mc.Args) == 0 {
		if te, ok := mc.Recv.(*syntax.TupleExpr); ok && len(te.Elems) > 0 {
			// Check if this `.into()` is the initializer of a typed `let _: Target = ...`.
			for _, st := range ck.r3FindLetStmtsWithInit(mc) {
				if st.Type == nil {
					continue
				}
				dstTd := ck.r3ResolvePathTypeDef(st.Type, mod)
				if dstTd == nil || dstTd.Mod == nil || dstTd.Mod.Crate == ck.in.g.std {
					continue
				}
				fromTd := ck.r3LookupStdTrait("From")
				if fromTd == nil {
					continue
				}
				// Check all `From` impls for `dstTd`: if every impl is `impl<T: ReqTr> From<T> for dstTd`
				// where `ReqTr` is a user trait that has NO tuple impl -> E0277!
				matched := 0
				allFail := true
				for _, im := range fromTd.Impls {
					if im == nil || im.Item == nil || ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) != dstTd {
						continue
					}
					matched++
					if im.Item.Trait != nil && len(im.Item.Trait.Segments) > 0 {
						tLast := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
						if tLast.Args != nil && len(tLast.Args.Args) == 1 {
							srcParam := r3BarePathName(tLast.Args.Args[0].Type)
							if srcParam != "" {
								implFails := false
								for _, b := range r3AllBoundsForParam(&im.Item.Generics, srcParam) {
									if b.Trait == nil {
										continue
									}
									var bEnt any
									ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil) })
									if reqTr, ok := bEnt.(*TraitDef); ok && reqTr != nil && reqTr.Mod != nil && reqTr.Mod.Crate != ck.in.g.std {
										if !ck.r3TraitHasTupleImplOfArity(reqTr, len(te.Elems)) && !ck.r3TraitHasBlanketImpl(reqTr) {
											implFails = true
										}
									}
								}
								if !implFails {
									allFail = false
								}
								continue
							}
						}
					}
					allFail = false
				}
				if matched > 0 && allFail {
					ck.errorf(mc.Pos, "E0277", "the trait bound for `Into<%s>` is not satisfied", dstTd.Name)
					return
				}
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Batch 4A Helpers

func r3CollectTypeParamsSet(gens []*syntax.Generics) map[string]bool {
	out := map[string]bool{}
	for _, g := range gens {
		if g == nil {
			continue
		}
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam && p.Name != "" {
				out[p.Name] = true
			}
		}
	}
	return out
}

func r3CollectConstParamsSet(gens []*syntax.Generics) map[string]bool {
	out := map[string]bool{}
	for _, g := range gens {
		if g == nil {
			continue
		}
		for _, p := range g.Params {
			if p.Kind == syntax.ConstParam && p.Name != "" {
				out[p.Name] = true
			}
		}
	}
	return out
}

func r3IsNumericPrim(s string) bool {
	switch s {
	case "i8", "i16", "i32", "i64", "i128", "isize", "u8", "u16", "u32", "u64", "u128", "usize", "f32", "f64":
		return true
	}
	return false
}

func r3ConstIntLiteral(e syntax.Expr) (int64, bool) {
	if lit, ok := e.(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && lit.UOK {
		return int64(lit.U), true
	}
	return 0, false
}

func r3GenericArgConstParam(a syntax.GenericArg, constParams map[string]bool) string {
	if a.Const != nil {
		if pe, ok := a.Const.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && constParams[pe.Path.Segments[0].Name] {
			return pe.Path.Segments[0].Name
		}
	}
	if a.Type != nil {
		if name := r3BarePathName(a.Type); name != "" && constParams[name] {
			return name
		}
	}
	return ""
}

func (ck *checker) r3TraitHasArrayImpl(tr *TraitDef, elemKey string, wantLen int64) bool {
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			return true
		}
		arr, ok := r3UnwrapParen(im.Item.SelfTy).(*syntax.ArrayType)
		if !ok {
			continue
		}
		imElemKey := ck.r3ConcreteTypeKey(arr.Elem, im.Mod, nil, nil, nil, 0)
		if imElemKey != "" && imElemKey != elemKey {
			continue
		}
		imLen, okLen := r3ConstIntLiteral(arr.Len)
		if !okLen || imLen == wantLen {
			return true
		}
	}
	return false
}

func (ck *checker) r3TraitHasGenericConstImplForUnit(tr *TraitDef) bool {
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			return true
		}
		for _, p := range im.Item.Generics.Params {
			if p.Kind == syntax.ConstParam {
				return true
			}
		}
	}
	return false
}

func r3GenericsHasBoundForUnitTrait(gens []*syntax.Generics, trName string) bool {
	for _, g := range gens {
		if g == nil {
			continue
		}
		for _, w := range g.Where {
			if tt, ok := r3UnwrapParen(w.Type).(*syntax.TupleType); ok && len(tt.Elems) == 0 {
				for _, b := range w.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == trName {
						return true
					}
				}
			}
		}
	}
	return false
}

func r3ParamIsExplicitlyMaybeSized(gens []*syntax.Generics, param string) bool {
	for _, b := range r3AllBoundsInStack(gens, param) {
		if b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
			return true
		}
	}
	return false
}

func r3WhereHasSelfSized(g *syntax.Generics) bool {
	if g == nil {
		return false
	}
	for _, w := range g.Where {
		if r3IsSelfPathType(w.Type) {
			for _, b := range w.Bounds {
				if !b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) r3TraitHasBlanketImpl(tr *TraitDef) bool {
	for _, im := range tr.Impls {
		if im != nil && im.Item != nil && !im.Item.Negative && r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			return true
		}
	}
	return false
}

func (ck *checker) r3TraitHasUnconditionalBlanketImpl(tr *TraitDef) bool {
	for _, im := range tr.Impls {
		if im != nil && im.Item != nil && !im.Item.Negative && r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			hasBounds := len(im.Item.Generics.Where) > 0
			for _, p := range im.Item.Generics.Params {
				for _, b := range p.Bounds {
					if !b.Maybe {
						hasBounds = true
					}
				}
			}
			if !hasBounds {
				return true
			}
		}
	}
	return false
}

func r3AllBoundsInStack(gens []*syntax.Generics, param string) []syntax.Bound {
	var out []syntax.Bound
	for _, g := range gens {
		out = append(out, r3AllBoundsForParam(g, param)...)
	}
	return out
}

func (ck *checker) r3ParamSatisfiesTrait(param string, target *TraitDef, mod *Module, gens []*syntax.Generics) bool {
	for _, b := range r3AllBoundsInStack(gens, param) {
		if b.Trait == nil || b.Maybe {
			continue
		}
		var bEnt any
		ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
		if btr, ok := bEnt.(*TraitDef); ok && btr != nil {
			if btr == target || ck.traitHasSupertrait(btr, target, map[*TraitDef]bool{}) {
				return true
			}
		}
	}
	return false
}

func (ck *checker) r3ParamSatisfiesTraitPath(param string, target *TraitDef, qTrait *syntax.Path, mod *Module, gens []*syntax.Generics, tyParams map[string]bool) bool {
	// Extract concrete type args from `qTrait` (e.g. `Foo<usize>`).
	var wantArgs []string
	if len(qTrait.Segments) > 0 {
		last := qTrait.Segments[len(qTrait.Segments)-1]
		if last.Args != nil {
			for _, a := range last.Args.Args {
				if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
					wantArgs = append(wantArgs, ck.r3ConcreteTypeKey(a.Type, mod, nil, nil, tyParams, 0))
				}
			}
		}
	}
	for _, b := range r3AllBoundsInStack(gens, param) {
		if b.Trait == nil || b.Maybe {
			continue
		}
		var bEnt any
		ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
		btr, ok := bEnt.(*TraitDef)
		if !ok || btr == nil {
			continue
		}
		if btr != target {
			if ck.traitHasSupertrait(btr, target, map[*TraitDef]bool{}) {
				return true
			}
			continue
		}
		// Same trait: check if all concrete type args match!
		if len(wantArgs) == 0 {
			return true
		}
		var haveArgs []string
		bLast := b.Trait.Segments[len(b.Trait.Segments)-1]
		if bLast.Args != nil {
			for _, a := range bLast.Args.Args {
				if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
					haveArgs = append(haveArgs, ck.r3ConcreteTypeKey(a.Type, mod, nil, nil, tyParams, 0))
				}
			}
		}
		match := true
		for i, wk := range wantArgs {
			if wk != "" && i < len(haveArgs) && haveArgs[i] != "" && haveArgs[i] != wk {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func (ck *checker) r3ProjectionSatisfiesTrait(projPath *syntax.Path, target *TraitDef, curImpl *syntax.ImplItem, curTrait *syntax.TraitItem, mod *Module, gens []*syntax.Generics) bool {
	// 1. Check any where clause or inline associated-type bound (`T: Tr1<As1: Tr2>`) in `gens` that bounds this projection by `target`!
	tailAssoc := r3ProjTailName(projPath)
	for _, g := range gens {
		if g == nil {
			continue
		}
		for _, w := range g.Where {
			if wpt, ok := r3UnwrapParen(w.Type).(*syntax.PathType); ok && wpt.Path != nil {
				if r3ProjTailName(wpt.Path) == tailAssoc {
					for _, b := range w.Bounds {
						if b.Trait == nil {
							continue
						}
						var bEnt any
						ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
						if btr, ok := bEnt.(*TraitDef); ok && btr != nil && (btr == target || ck.traitHasSupertrait(btr, target, map[*TraitDef]bool{})) {
							return true
						}
					}
				}
			}
			// Check associated-type bounds `T: Tr1<As1: Tr2>` inside where bounds!
			if ck.r3BoundsContainAssocBoundFor(w.Bounds, tailAssoc, target, mod) {
				return true
			}
		}
		for _, p := range g.Params {
			if ck.r3BoundsContainAssocBoundFor(p.Bounds, tailAssoc, target, mod) {
				return true
			}
		}
	}
	// 2. Check declared bounds on the associated type itself (in QTrait, curTrait, curImpl's trait, or param bounds)!
	var ta *syntax.TypeAliasItem
	var taMod *Module
	if projPath.QSelf != nil && projPath.QTrait != nil && len(projPath.Segments) >= 1 {
		var trEnt any
		ck.quiet(func() { trEnt = ck.in.resolvePathIn(projPath.QTrait, nsType, mod, nil) })
		if tr, ok := trEnt.(*TraitDef); ok && tr != nil {
			ta = ck.r3FindAssocTypeInTrait(tr, projPath.Segments[0].Name, map[*TraitDef]bool{})
			taMod = tr.Mod
		}
	} else if !projPath.Global && len(projPath.Segments) == 2 && projPath.Segments[0].Name == "Self" {
		if curTrait != nil {
			for _, sub := range curTrait.Items {
				if a, ok := sub.(*syntax.TypeAliasItem); ok && a.Name == projPath.Segments[1].Name {
					ta = a
					taMod = mod
					break
				}
			}
		}
		if ta == nil && curImpl != nil && curImpl.Trait != nil {
			var implTrEnt any
			ck.quiet(func() { implTrEnt = ck.in.resolvePathIn(curImpl.Trait, nsType, mod, nil) })
			if implTr, ok := implTrEnt.(*TraitDef); ok && implTr != nil {
				ta = ck.r3FindAssocTypeInTrait(implTr, projPath.Segments[1].Name, map[*TraitDef]bool{})
				taMod = implTr.Mod
			}
		}
	} else if !projPath.Global && len(projPath.Segments) == 2 {
		pName := projPath.Segments[0].Name
		assocName := projPath.Segments[1].Name
		for _, b := range r3AllBoundsInStack(gens, pName) {
			if b.Trait == nil {
				continue
			}
			var bEnt any
			ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
			if btr, ok := bEnt.(*TraitDef); ok && btr != nil {
				if found := ck.r3FindAssocTypeInTrait(btr, assocName, map[*TraitDef]bool{}); found != nil {
					ta = found
					taMod = btr.Mod
					break
				}
			}
		}
	}
	if ta != nil {
		for _, b := range ta.Bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var bEnt any
			ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, taMod, nil) })
			if btr, ok := bEnt.(*TraitDef); ok && btr != nil && (btr == target || ck.traitHasSupertrait(btr, target, map[*TraitDef]bool{})) {
				return true
			}
		}
	}
	return false
}

func r3ProjTailName(p *syntax.Path) string {
	if p == nil || len(p.Segments) == 0 {
		return ""
	}
	return p.Segments[len(p.Segments)-1].Name
}

func r3TypeMentionsAnyParamOrSelf(t syntax.Type, tyParams map[string]bool) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if p, ok := n.(*syntax.Path); ok && !p.Global && p.QSelf == nil && len(p.Segments) > 0 {
			s0 := p.Segments[0].Name
			if s0 == "Self" || tyParams[s0] {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// r3NormalizeConcreteKeyWithArrayLen normalizes concrete array/projection types like `[<u8 as Baz>::Quaks; 2]`
// into canonical strings like `[[prim:u16;3];2]`!
func (ck *checker) r3NormalizeConcreteKeyWithArrayLen(t syntax.Type, mod *Module, depth int) string {
	if t == nil || depth > 8 {
		return ""
	}
	t = r3UnwrapParen(t)
	switch t := t.(type) {
	case *syntax.ArrayType:
		ek := ck.r3NormalizeConcreteKeyWithArrayLen(t.Elem, mod, depth+1)
		n, ok := r3ConstIntLiteral(t.Len)
		if ek == "" || !ok {
			return ""
		}
		return "[" + ek + ";" + r3IntStr(int(n)) + "]"
	case *syntax.PathType:
		if t.Path == nil {
			return ""
		}
		if t.Path.QSelf != nil && t.Path.QTrait != nil && len(t.Path.Segments) == 1 {
			// Normalize `<u8 as Baz>::Quaks` via matching concrete impl!
			selfKey := ck.r3NormalizeConcreteKeyWithArrayLen(t.Path.QSelf, mod, depth+1)
			if selfKey == "" {
				return ""
			}
			var trEnt any
			ck.quiet(func() { trEnt = ck.in.resolvePathIn(t.Path.QTrait, nsType, mod, nil) })
			tr, ok := trEnt.(*TraitDef)
			if !ok || tr == nil {
				return ""
			}
			assocName := t.Path.Segments[0].Name
			for _, im := range tr.Impls {
				if im == nil || im.Item == nil {
					continue
				}
				if ck.r3NormalizeConcreteKeyWithArrayLen(im.Item.SelfTy, im.Mod, depth+1) == selfKey {
					for _, sub := range im.Item.Items {
						if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assocName && ta.Type != nil {
							return ck.r3NormalizeConcreteKeyWithArrayLen(ta.Type, im.Mod, depth+1)
						}
					}
				}
			}
			return ""
		}
		return ck.r3ConcreteTypeKey(t, mod, nil, nil, nil, depth+1)
	default:
		return ck.r3ConcreteTypeKey(t, mod, nil, nil, nil, depth+1)
	}
}

func (ck *checker) r3ConcreteKeySatisfiesUserTrait(key string, tr *TraitDef) bool {
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			// If blanket impl has no uninhabited bounds, assume it could match.
			if !ck.r3TraitIsUninhabited(tr, map[*TraitDef]bool{}) {
				return true
			}
			continue
		}
		imKey := ck.r3NormalizeConcreteKeyWithArrayLen(im.Item.SelfTy, im.Mod, 0)
		if imKey == "" || imKey == key {
			return true
		}
	}
	return false
}

func (ck *checker) r3TraitHasBlanketImplForRef(tr *TraitDef) bool {
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			return true
		}
		if rt, ok := r3UnwrapParen(im.Item.SelfTy).(*syntax.RefType); ok && r3IsBareImplTypeParam(rt.Elem, &im.Item.Generics) {
			return true
		}
	}
	return false
}

func r3GenericsHasRefParamBound(gens []*syntax.Generics, param, trName string) bool {
	for _, g := range gens {
		if g == nil {
			continue
		}
		for _, w := range g.Where {
			if rt, ok := r3UnwrapParen(w.Type).(*syntax.RefType); ok && r3BarePathName(rt.Elem) == param {
				for _, b := range w.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == trName {
						return true
					}
				}
			}
		}
	}
	return false
}

func (ck *checker) r3ParamAssocHasBound(param, assoc string, reqTr *TraitDef, mod *Module, gens []*syntax.Generics) bool {
	// Check where clauses bounding `param::assoc: reqTr`.
	for _, g := range gens {
		if g == nil {
			continue
		}
		for _, w := range g.Where {
			if wpt, ok := r3UnwrapParen(w.Type).(*syntax.PathType); ok && wpt.Path != nil && r3ProjTailName(wpt.Path) == assoc {
				for _, b := range w.Bounds {
					if b.Trait == nil {
						continue
					}
					var bEnt any
					ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
					if btr, ok := bEnt.(*TraitDef); ok && btr != nil && (btr == reqTr || ck.traitHasSupertrait(btr, reqTr, map[*TraitDef]bool{})) {
						return true
					}
				}
			}
		}
	}
	// Check declared bounds on `assoc` in any trait bound on `param`.
	for _, b := range r3AllBoundsInStack(gens, param) {
		if b.Trait == nil {
			continue
		}
		var bEnt any
		ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
		if btr, ok := bEnt.(*TraitDef); ok && btr != nil {
			if ta := ck.r3FindAssocTypeInTrait(btr, assoc, map[*TraitDef]bool{}); ta != nil {
				for _, tb := range ta.Bounds {
					if tb.Trait == nil {
						continue
					}
					var tbEnt any
					ck.quiet(func() { tbEnt = ck.in.resolvePathIn(tb.Trait, nsType, btr.Mod, nil) })
					if tbtr, ok := tbEnt.(*TraitDef); ok && tbtr != nil && (tbtr == reqTr || ck.traitHasSupertrait(tbtr, reqTr, map[*TraitDef]bool{})) {
						return true
					}
				}
			}
		}
	}
	return false
}

func (ck *checker) r3TraitHasConcreteArgImplFor(tr *TraitDef, selfTd *TypeDef, wantArgKey string) bool {
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if !r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) && ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) != selfTd {
			continue
		}
		if im.Item.Trait != nil && len(im.Item.Trait.Segments) > 0 {
			last := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
			if last.Args != nil {
				for _, a := range last.Args.Args {
					if a.Type != nil && a.AssocName == "" {
						if r3IsBareImplTypeParam(a.Type, &im.Item.Generics) {
							return true
						}
						if ck.r3ConcreteTypeKey(a.Type, im.Mod, nil, nil, nil, 0) == wantArgKey {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func r3IntStr(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func r3ExprAlwaysDiverges(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.MacroExpr:
		if e.Mac != nil && e.Mac.Path != nil && len(e.Mac.Path.Segments) > 0 {
			name := e.Mac.Path.Segments[len(e.Mac.Path.Segments)-1].Name
			if name == "unimplemented" || name == "todo" || name == "unreachable" || name == "panic" {
				return true
			}
		}
	case *syntax.LoopExpr:
		hasBreakVal := false
		visitSyntax(e.Body, func(n any) bool {
			if br, ok := n.(*syntax.BreakExpr); ok && br.X != nil {
				hasBreakVal = true
				return false
			}
			return true
		})
		return !hasBreakVal
	case *syntax.BlockExpr:
		if len(e.Stmts) == 1 {
			if es, ok := e.Stmts[0].(*syntax.ExprStmt); ok {
				return r3ExprAlwaysDiverges(es.Expr)
			}
		}
	}
	return false
}

func (ck *checker) r3StructConstArgsFailTraitImpls(td *TypeDef, args *syntax.GenericArgs, tr *TraitDef) bool {
	// Extract literal int args (e.g. `Uwu::<10, 12>`).
	var got []int64
	for _, a := range args.Args {
		if a.Const != nil {
			if v, ok := r3ConstIntLiteral(a.Const); ok {
				got = append(got, v)
				continue
			}
		}
		return false
	}
	if len(got) < 2 {
		return false
	}
	si, ok := td.Item.(*syntax.StructItem)
	if !ok {
		return false
	}
	var constParamNames []string
	for _, p := range si.Generics.Params {
		if p.Kind == syntax.ConstParam {
			constParamNames = append(constParamNames, p.Name)
		}
	}
	if len(constParamNames) != len(got) {
		return false
	}
	// Check if EVERY impl of `tr` for `td` requires equal const args (e.g. `Uwu<N>` where default `M = N`), while `got[0] != got[1]`!
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			return false
		}
		if ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) != td {
			continue
		}
		// Inspect impl's SelfTy args.
		pt, ok := r3UnwrapParen(im.Item.SelfTy).(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return false
		}
		imLast := pt.Path.Segments[len(pt.Path.Segments)-1]
		if imLast.Args == nil {
			return false
		}
		if len(imLast.Args.Args) == 1 && len(constParamNames) == 2 {
			// Default of param 1 is `constParamNames[0]` (e.g. `const M: u32 = N`)!
			p1 := si.Generics.Params[1]
			if p1.Kind == syntax.ConstParam && p1.ConstDefault != nil {
				if pe, ok := p1.ConstDefault.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == constParamNames[0] {
					if got[0] == got[1] {
						return false
					}
					continue // this impl requires got[0] == got[1], which fails!
				}
			}
		}
		return false
	}
	return len(tr.Impls) > 0
}

func (ck *checker) r3PrimReturnFailsTraitConstDefaults(prim string, retTraitPath *syntax.Path, tr *TraitDef) bool {
	if tr.Item == nil {
		return false
	}
	// Only when trait has >= 2 const params with defaults and `retTraitPath` omits them (`impl Traitor`).
	var defaults []int64
	var cNames []string
	for _, p := range tr.Item.Generics.Params {
		if p.Kind != syntax.ConstParam {
			return false
		}
		cNames = append(cNames, p.Name)
		if p.ConstDefault == nil {
			return false
		}
		if v, ok := r3ConstIntLiteral(p.ConstDefault); ok {
			defaults = append(defaults, v)
		} else if pe, ok := p.ConstDefault.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && len(defaults) > 0 && pe.Path.Segments[0].Name == cNames[0] {
			defaults = append(defaults, defaults[0])
		} else {
			return false
		}
	}
	if len(defaults) < 2 {
		return false
	}
	last := retTraitPath.Segments[len(retTraitPath.Segments)-1]
	if last.Args != nil && len(last.Args.Args) > 0 {
		return false
	}
	// Check if ANY impl of `tr` for `prim` matches `defaults`!
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			return false
		}
		if r3BarePathName(im.Item.SelfTy) != prim {
			continue
		}
		if im.Item.Trait == nil || len(im.Item.Trait.Segments) == 0 {
			return false
		}
		imLast := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
		if imLast.Args == nil || len(imLast.Args.Args) != len(defaults) {
			return false
		}
		match := true
		for i, a := range imLast.Args.Args {
			v, ok := r3ConstIntLiteral(a.Const)
			if !ok || v != defaults[i] {
				if ok {
					match = false
				}
			}
		}
		if match {
			return false
		}
	}
	return true
}

type r3NamedFnBound struct {
	Name string
	Args *syntax.GenericArgs
}

func r3ParamFnTraitBoundsWithName(paramTy syntax.Type, gens []*syntax.Generics) []r3NamedFnBound {
	var out []r3NamedFnBound
	add := func(b syntax.Bound) {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			return
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if (last.Name == "Fn" || last.Name == "FnMut" || last.Name == "FnOnce") && last.Args != nil && last.Args.Paren {
			out = append(out, r3NamedFnBound{Name: last.Name, Args: last.Args})
		}
	}
	if it, ok := r3UnwrapParen(paramTy).(*syntax.ImplTraitType); ok && it != nil {
		for _, b := range it.Bounds {
			add(b)
		}
		return out
	}
	if name := r3BarePathName(paramTy); name != "" {
		for _, b := range r3AllBoundsInStack(gens, name) {
			add(b)
		}
	}
	return out
}

func r3FnBoundSatisfies(have, want r3NamedFnBound, mod *Module, ck *checker) bool {
	// Trait hierarchy: Fn > FnMut > FnOnce.
	rank := func(n string) int {
		switch n {
		case "Fn":
			return 3
		case "FnMut":
			return 2
		case "FnOnce":
			return 1
		}
		return 0
	}
	if rank(have.Name) < rank(want.Name) {
		return false
	}
	if len(have.Args.Inputs) != len(want.Args.Inputs) {
		return false
	}
	for i := range have.Args.Inputs {
		hk := ck.r3ConcreteTypeKey(have.Args.Inputs[i], mod, nil, nil, nil, 0)
		wk := ck.r3ConcreteTypeKey(want.Args.Inputs[i], mod, nil, nil, nil, 0)
		if hk != "" && wk != "" && hk != wk {
			return false
		}
	}
	return true
}

func r3ClosureDefinitelyReturnsUnit(cl *syntax.ClosureExpr) bool {
	if cl == nil || cl.Body == nil {
		return false
	}
	be, ok := cl.Body.(*syntax.BlockExpr)
	if !ok || len(be.Stmts) == 0 {
		return false
	}
	hasReturn := false
	visitSyntax(be, func(n any) bool {
		if _, isCl := n.(*syntax.ClosureExpr); isCl {
			return false
		}
		if re, ok := n.(*syntax.ReturnExpr); ok && re.X != nil {
			hasReturn = true
			return false
		}
		return true
	})
	if hasReturn {
		return false
	}
	last := be.Stmts[len(be.Stmts)-1]
	if es, ok := last.(*syntax.ExprStmt); ok && es.Semi {
		return true
	}
	return false
}

func (ck *checker) r3UserTypeHasFromImplFor(dst *TypeDef, srcKey string, fromTd *TraitDef) bool {
	for _, im := range fromTd.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) != dst {
			continue
		}
		if im.Item.Trait != nil && len(im.Item.Trait.Segments) > 0 {
			last := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
			if last.Args != nil {
				for _, a := range last.Args.Args {
					if a.Type != nil && a.AssocName == "" {
						if r3IsBareImplTypeParam(a.Type, &im.Item.Generics) {
							return true
						}
						if ck.r3ConcreteTypeKey(a.Type, im.Mod, nil, nil, nil, 0) == srcKey {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func r3PathMentionsAnyParamOrSelf(p *syntax.Path, tyParams map[string]bool) bool {
	if p == nil {
		return false
	}
	found := false
	visitSyntax(p, func(n any) bool {
		if found {
			return false
		}
		if sub, ok := n.(*syntax.Path); ok && !sub.Global && sub.QSelf == nil && len(sub.Segments) > 0 {
			s0 := sub.Segments[0].Name
			if s0 == "Self" || tyParams[s0] {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func r3TypeContainsDyn(t syntax.Type) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if _, ok := n.(*syntax.DynTraitType); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

func r3CallArgsAndTurboAreConcreteNonDyn(ce *syntax.CallExpr, fnPath *syntax.Path, varTypes map[string]syntax.Type, tyParams map[string]bool) bool {
	// Check turbofish args on fnPath.
	if fnPath != nil {
		for _, seg := range fnPath.Segments {
			if seg.Args == nil {
				continue
			}
			for _, a := range seg.Args.Args {
				if a.Type != nil {
					if r3TypeContainsDyn(a.Type) || r3TypeMentionsAnyParamOrSelf(a.Type, tyParams) {
						return false
					}
				}
			}
		}
	}
	// Check call argument expressions.
	for _, a := range ce.Args {
		if len(tyParams) > 0 {
			// Inside a generic function, only trust definitely concrete literals, unit tuples, or closures!
			// Any method call (e.g. `f.get_b()`, `both.clone()`) or generic variable could satisfy the bound via caller where clauses.
			switch x := a.(type) {
			case *syntax.LitExpr:
				// concrete
			case *syntax.TupleExpr:
				if len(x.Elems) > 0 {
					return false
				}
			case *syntax.ClosureExpr:
				// concrete closure
			default:
				return false
			}
		}
		if pe, ok := a.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
			if ty := varTypes[pe.Path.Segments[0].Name]; ty != nil {
				if r3TypeContainsDyn(ty) || r3TypeMentionsAnyParamOrSelf(ty, tyParams) {
					return false
				}
			}
		}
	}
	return true
}

func (ck *checker) r3TraitImplementedForSharedRef(tr *TraitDef, targetTd *TypeDef) bool {
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			return true
		}
		if rt, ok := r3UnwrapParen(im.Item.SelfTy).(*syntax.RefType); ok && !rt.Mut {
			if r3IsBareImplTypeParam(rt.Elem, &im.Item.Generics) || ck.r3ResolvePathTypeDef(rt.Elem, im.Mod) == targetTd {
				return true
			}
		}
	}
	return false
}

func (ck *checker) r3ExprConcreteUserTypeDefOrCallCtor(e syntax.Expr, mod *Module, varTypes map[string]syntax.Type, varInits map[string]syntax.Expr) *TypeDef {
	if td := ck.r3ExprConcreteUserTypeDef(e, mod, varTypes); td != nil {
		return td
	}
	if ce, ok := e.(*syntax.CallExpr); ok {
		if pe, ok := ce.Fn.(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsType, mod, nil) })
			if td, ok := ent.(*TypeDef); ok {
				return td
			}
		}
	}
	if pe, ok := e.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
		if init, ok := varInits[pe.Path.Segments[0].Name]; ok && init != nil {
			return ck.r3ExprConcreteUserTypeDefOrCallCtor(init, mod, varTypes, nil)
		}
	}
	return nil
}

// Check conditional impls for concrete `argTd` implementing `tr` (e.g., `Test: Foo<'_>` with
// `where i64: Foo<'a, Assoc = i64>`, or `Empty: Dummy<EmptyMarker>` with `where Baz<EmptyBis>: Foo`).
func (ck *checker) r3ConcreteTypeFailsConditionalTraitImpl(argTd *TypeDef, tr *TraitDef, boundTraitPath *syntax.Path, mod *Module) bool {
	matched := 0
	allFail := true
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			// Blanket impl `impl<T: SimpleFoo> Foo for T`: check if `argTd` implements `SimpleFoo`!
			pName := r3BarePathName(im.Item.SelfTy)
			blanketBlocked := false
			for _, b := range r3AllBoundsForParam(&im.Item.Generics, pName) {
				if b.Trait == nil {
					continue
				}
				var bEnt any
				ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil) })
				if btr, ok := bEnt.(*TraitDef); ok && btr != nil && btr.Mod != nil && btr.Mod.Crate != ck.in.g.std {
					if !ck.r3ConcreteKeySatisfiesUserTrait("adt:"+argTd.Path+"<>", btr) {
						blanketBlocked = true
					}
				}
			}
			if !blanketBlocked {
				return false
			}
			continue
		}
		if ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) != argTd {
			continue
		}
		matched++
		// Check if any where clause of `im` has a concrete assoc equality mismatch (`i64: Foo<'a, Assoc = i64>`)
		// OR a concrete bound `Baz<...>: Foo` whose inner type lacks `Foo`!
		implFails := false
		for _, w := range im.Item.Generics.Where {
			// Case 1: concrete `w.Type` (like `i64`) with `Foo<'a, Assoc = i64>` where normalized `Assoc` is `i32`!
			if wKey := ck.r3ConcreteTypeKey(w.Type, im.Mod, nil, nil, nil, 0); wKey != "" {
				for _, b := range w.Bounds {
					if b.Trait == nil || len(b.Trait.Segments) == 0 {
						continue
					}
					last := b.Trait.Segments[len(b.Trait.Segments)-1]
					if last.Args == nil {
						continue
					}
					var bEnt any
					ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil) })
					btr, ok := bEnt.(*TraitDef)
					if !ok || btr == nil {
						continue
					}
					for _, a := range last.Args.Args {
						if a.AssocName != "" && a.Type != nil {
							wantKey := ck.r3ConcreteTypeKey(a.Type, im.Mod, nil, nil, nil, 0)
							actualKey := ck.r3ResolveAssocKeyForConcrete(w.Type, wKey, btr, a.AssocName, im.Mod, 0)
							if wantKey != "" && actualKey != "" && wantKey != actualKey {
								implFails = true
							}
						}
					}
				}
			}
			// Case 2: `for<'de> Baz<<M::Bar as Bar<'de>>::Inner>: Foo<'de>` where `M = EmptyMarker`!
			if !implFails && boundTraitPath != nil && len(boundTraitPath.Segments) > 0 {
				if wpt, ok := r3UnwrapParen(w.Type).(*syntax.PathType); ok && wpt.Path != nil && wpt.Path.QSelf == nil && len(wpt.Path.Segments) > 0 {
					wLast := wpt.Path.Segments[len(wpt.Path.Segments)-1]
					if wLast.Args != nil && len(wLast.Args.Args) == 1 {
						// Check if arg is `<M::Bar as Bar<'de>>::Inner` and `boundTraitPath` supplies concrete `M = EmptyMarker`!
						if innerQpt, ok := r3UnwrapParen(wLast.Args.Args[0].Type).(*syntax.PathType); ok && innerQpt.Path != nil && innerQpt.Path.QSelf != nil && innerQpt.Path.QTrait != nil {
							if ck.r3NestedProjBoundFails(wpt.Path, innerQpt.Path, w.Bounds, im, boundTraitPath, mod) {
								implFails = true
							}
						}
					}
				}
			}
		}
		if !implFails {
			allFail = false
		}
	}
	return matched > 0 && allFail
}

func (ck *checker) r3ResolveAssocKeyForConcrete(selfSyn syntax.Type, selfKey string, tr *TraitDef, assoc string, mod *Module, depth int) string {
	if depth > 6 {
		return ""
	}
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if r3IsBareImplTypeParam(im.Item.SelfTy, &im.Item.Generics) {
			pName := r3BarePathName(im.Item.SelfTy)
			// Find `type Assoc = T::SimpleAssoc;`
			for _, sub := range im.Item.Items {
				ta, ok := sub.(*syntax.TypeAliasItem)
				if !ok || ta.Name != assoc || ta.Type == nil {
					continue
				}
				if tpt, ok := r3UnwrapParen(ta.Type).(*syntax.PathType); ok && tpt.Path != nil && !tpt.Path.Global && tpt.Path.QSelf == nil && len(tpt.Path.Segments) == 2 && tpt.Path.Segments[0].Name == pName {
					subAssoc := tpt.Path.Segments[1].Name
					for _, b := range r3AllBoundsForParam(&im.Item.Generics, pName) {
						if b.Trait == nil {
							continue
						}
						var bEnt any
						ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil) })
						if btr, ok := bEnt.(*TraitDef); ok && btr != nil {
							if k := ck.r3ResolveAssocKeyForConcrete(selfSyn, selfKey, btr, subAssoc, im.Mod, depth+1); k != "" {
								return k
							}
						}
					}
				}
			}
			continue
		}
		if ck.r3ConcreteTypeKey(im.Item.SelfTy, im.Mod, nil, nil, nil, 0) == selfKey {
			for _, sub := range im.Item.Items {
				if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assoc && ta.Type != nil {
					return ck.r3ConcreteTypeKey(ta.Type, im.Mod, nil, nil, nil, 0)
				}
			}
		}
	}
	return ""
}

func (ck *checker) r3NestedProjBoundFails(outerPt, innerQPath *syntax.Path, bounds []syntax.Bound, im *Impl, boundTraitPath *syntax.Path, mod *Module) bool {
	// Resolve concrete M from `boundTraitPath` (e.g. `Dummy<EmptyMarker>`).
	btLast := boundTraitPath.Segments[len(boundTraitPath.Segments)-1]
	if btLast.Args == nil || len(btLast.Args.Args) == 0 || btLast.Args.Args[0].Type == nil {
		return false
	}
	mTd := ck.r3ResolvePathTypeDef(btLast.Args.Args[0].Type, mod)
	if mTd == nil {
		return false
	}
	// Resolve `M::Bar` on `mTd`, then `<M::Bar as Bar<'de>>::Inner` -> `EmptyBis`.
	qSelfPt, ok := r3UnwrapParen(innerQPath.QSelf).(*syntax.PathType)
	if !ok || qSelfPt.Path == nil || len(qSelfPt.Path.Segments) != 2 {
		return false
	}
	barAssoc := qSelfPt.Path.Segments[1].Name
	var barTd *TypeDef
	for _, tr := range ck.r3TraitsImplementedBy(mTd) {
		for _, tim := range tr.Impls {
			if tim != nil && tim.Item != nil && ck.r3ResolvePathTypeDef(tim.Item.SelfTy, tim.Mod) == mTd {
				for _, sub := range tim.Item.Items {
					if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == barAssoc && ta.Type != nil {
						barTd = ck.r3ResolvePathTypeDef(ta.Type, tim.Mod)
					}
				}
			}
		}
	}
	if barTd == nil {
		return false
	}
	var innerTrEnt any
	ck.quiet(func() { innerTrEnt = ck.in.resolvePathIn(innerQPath.QTrait, nsType, im.Mod, nil) })
	innerTr, ok := innerTrEnt.(*TraitDef)
	if !ok || innerTr == nil {
		return false
	}
	innerAssoc := innerQPath.Segments[0].Name
	var leafTd *TypeDef
	for _, iim := range innerTr.Impls {
		if iim != nil && iim.Item != nil && ck.r3ResolvePathTypeDef(iim.Item.SelfTy, iim.Mod) == barTd {
			for _, sub := range iim.Item.Items {
				if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == innerAssoc && ta.Type != nil {
					leafTd = ck.r3ResolvePathTypeDef(ta.Type, iim.Mod)
				}
			}
		}
	}
	if leafTd == nil {
		return false
	}
	// Now check if `Baz<leafTd>: Foo` (via `impl<T: Foo> Foo for Baz<T>`) fails because `leafTd` has no `Foo` impl!
	var outerTdEnt any
	ck.quiet(func() { outerTdEnt = ck.in.resolvePathIn(outerPt, nsType, im.Mod, nil) })
	outerTd, _ := outerTdEnt.(*TypeDef)
	for _, b := range bounds {
		if b.Trait == nil {
			continue
		}
		var reqEnt any
		ck.quiet(func() { reqEnt = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil) })
		reqTr, ok := reqEnt.(*TraitDef)
		if !ok || reqTr == nil || reqTr.Mod == nil || reqTr.Mod.Crate == ck.in.g.std {
			continue
		}
		// Check if `reqTr` only has `impl<T: reqTr> reqTr for outerTd<T>` and NO impl for `leafTd`!
		hasLeafImpl := false
		for _, rim := range reqTr.Impls {
			if rim == nil || rim.Item == nil {
				continue
			}
			if r3IsBareImplTypeParam(rim.Item.SelfTy, &rim.Item.Generics) || ck.r3ResolvePathTypeDef(rim.Item.SelfTy, rim.Mod) == leafTd {
				hasLeafImpl = true
			}
		}
		if outerTd != nil && !hasLeafImpl {
			return true
		}
	}
	return false
}

func (ck *checker) r3FindLetStmtsWithInit(target syntax.Expr) []*syntax.LetStmt {
	if ck.file == nil {
		return nil
	}
	var out []*syntax.LetStmt
	visitSyntax(ck.file, func(n any) bool {
		if ls, ok := n.(*syntax.LetStmt); ok && ls.Init == target {
			out = append(out, ls)
		}
		return true
	})
	return out
}

func (ck *checker) r3TraitHasTupleImplOfArity(tr *TraitDef, arity int) bool {
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if tt, ok := r3UnwrapParen(im.Item.SelfTy).(*syntax.TupleType); ok && len(tt.Elems) == arity {
			return true
		}
	}
	return false
}

func r3TypeMentionsNamedLifetime(t syntax.Type, gens []*syntax.Generics) bool {
	if t == nil {
		return false
	}
	declaredLts := map[string]bool{}
	for _, g := range gens {
		if g == nil {
			continue
		}
		for _, p := range g.Params {
			if p.Kind == syntax.LifetimeParam && p.Name != "" && p.Name != "'static" {
				declaredLts[p.Name] = true
			}
		}
	}
	if len(declaredLts) == 0 {
		return false
	}
	for lt := range r3CollectLifetimesInNode(t) {
		if declaredLts[lt] {
			return true
		}
	}
	return false
}

func r3GenericsHasNamedTraitBound(g *syntax.Generics, traitName string) bool {
	if g == nil {
		return false
	}
	check := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if !b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == traitName {
				return true
			}
		}
		return false
	}
	for _, p := range g.Params {
		if check(p.Bounds) {
			return true
		}
	}
	for _, w := range g.Where {
		if check(w.Bounds) {
			return true
		}
	}
	return false
}

func (ck *checker) r3BoundsContainAssocBoundFor(bounds []syntax.Bound, assocName string, target *TraitDef, mod *Module) bool {
	for _, b := range bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Args == nil {
			continue
		}
		for _, a := range last.Args.Args {
			if a.AssocName == assocName && len(a.AssocBound) > 0 {
				for _, ab := range a.AssocBound {
					if ab.Trait == nil || ab.Maybe {
						continue
					}
					var abEnt any
					ck.quiet(func() { abEnt = ck.in.resolvePathIn(ab.Trait, nsType, mod, nil) })
					if abTr, ok := abEnt.(*TraitDef); ok && abTr != nil && (abTr == target || ck.traitHasSupertrait(abTr, target, map[*TraitDef]bool{})) {
						return true
					}
				}
			}
			// Nested assoc bounds like `T: Tr1<As1: Tr2<As2: Tr3>>`!
			if len(a.AssocBound) > 0 && ck.r3BoundsContainAssocBoundFor(a.AssocBound, assocName, target, mod) {
				return true
			}
		}
	}
	return false
}

// ===========================================================================
// Batch 4B: Async/Auto-trait, Std/Method, and Remaining Trait-System E0277 rules
// ===========================================================================

func (ck *checker) r3CheckBatch4B(f *syntax.File) {
	if f == nil {
		return
	}
	ck.r3WalkBatch4BItems(f.Items, ck.mod, nil, nil, nil, false)
}

func (ck *checker) r3WalkBatch4BItems(items []syntax.Item, mod *Module, curImpl *syntax.ImplItem, curTrait *syntax.TraitItem, outerGens []*syntax.Generics, outerBorrowImported bool) {
	savedMod := ck.mod
	ck.mod = mod
	defer func() { ck.mod = savedMod }()

	// Track whether `std::borrow::Borrow` is explicitly imported in this module (or enclosing impl/trait scope).
	borrowImported := outerBorrowImported || r3ModImportsBorrow(items)

	for _, it := range items {
		if it == nil || !ck.in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		itemGens := outerGens
		if g := r3ItemGenerics(it); g != nil {
			itemGens = append(append([]*syntax.Generics(nil), outerGens...), g)
		}
		switch it := it.(type) {
		case *syntax.ModItem:
			if it.Inline {
				childMod := mod
				if mod != nil {
					if cm, ok := mod.Types[it.Name].(*Module); ok {
						childMod = cm
					}
				}
				ck.r3WalkBatch4BItems(it.Items, childMod, nil, nil, nil, false)
			}
		case *syntax.TraitItem:
			ck.r3CheckTraitNormalizedWhereE0277(it, mod)
			ck.r3WalkBatch4BItems(it.Items, mod, nil, it, itemGens, borrowImported)
		case *syntax.ImplItem:
			ck.r3CheckManualFnSupertraitE0277(it, mod)
			ck.r3WalkBatch4BItems(it.Items, mod, it, nil, itemGens, borrowImported)
		case *syntax.FnItem:
			if it.Body != nil {
				ck.r3CheckFnBodyBatch4B(it, curImpl, curTrait, mod, itemGens, borrowImported)
			}
		}
	}
}

func r3ModImportsBorrow(items []syntax.Item) bool {
	found := false
	var checkTree func(t *syntax.UseTree, prefix []string)
	checkTree = func(t *syntax.UseTree, prefix []string) {
		if t == nil || found {
			return
		}
		full := append(append([]string(nil), prefix...), t.Path...)
		if len(t.Children) == 0 {
			if len(full) >= 3 && (full[0] == "std" || full[0] == "core") && full[1] == "borrow" && full[len(full)-1] == "Borrow" {
				found = true
			}
			return
		}
		for _, ch := range t.Children {
			checkTree(ch, full)
		}
	}
	for _, it := range items {
		if ui, ok := it.(*syntax.UseItem); ok && ui.Tree != nil {
			checkTree(ui.Tree, nil)
		}
	}
	return found
}

// `trait AliasNormalizesToSelf where Self: HasAssoc1<Assoc = Self>, <Self as HasAssoc1>::Assoc: HasAssoc2<Assoc = Self>, ...`
func (ck *checker) r3CheckTraitNormalizedWhereE0277(ti *syntax.TraitItem, mod *Module) {
	if ti == nil || len(ti.Generics.Where) < 2 {
		return
	}
	// Detect `Self: Tr1<Assoc = NormTy>` where another where predicate has `<Self as Tr1>::Assoc: Tr2<...>`
	// AND a third where predicate nests `<<Self as Tr1>::Assoc as Tr2>::Assoc` while `Tr2` is uninhabited!
	assocNorms := map[string]bool{}
	for _, w := range ti.Generics.Where {
		if !r3IsSelfPathType(w.Type) {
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
				if a.AssocName != "" && a.Type != nil {
					assocNorms[a.AssocName] = true
				}
			}
		}
	}
	if len(assocNorms) == 0 {
		return
	}
	for _, w := range ti.Generics.Where {
		for _, b := range w.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args == nil {
				continue
			}
			for _, a := range last.Args.Args {
				qpt, ok := r3UnwrapParen(a.Type).(*syntax.PathType)
				if !ok || qpt.Path == nil || qpt.Path.QSelf == nil || qpt.Path.QTrait == nil {
					continue
				}
				innerQpt, ok := r3UnwrapParen(qpt.Path.QSelf).(*syntax.PathType)
				if !ok || innerQpt.Path == nil || innerQpt.Path.QSelf == nil || !r3IsSelfPathType(innerQpt.Path.QSelf) || len(innerQpt.Path.Segments) == 0 {
					continue
				}
				if !assocNorms[innerQpt.Path.Segments[0].Name] {
					continue
				}
				var tr2Ent any
				ck.quiet(func() { tr2Ent = ck.in.resolvePathIn(qpt.Path.QTrait, nsType, mod, nil) })
				if tr2, ok := tr2Ent.(*TraitDef); ok && tr2 != nil && ck.r3TraitIsUninhabited(tr2, map[*TraitDef]bool{}) {
					ck.errorf(ti.Pos, "E0277", "the trait bound for `%s` is not satisfied", tr2.Name)
					return
				}
			}
		}
	}
}

// `impl Fn(&isize) for Error {}` without `FnMut`/`FnOnce` impl (`traits__issue-87558.rs`).
func (ck *checker) r3CheckManualFnSupertraitE0277(it *syntax.ImplItem, mod *Module) {
	if it == nil || it.Trait == nil || it.Negative || len(it.Trait.Segments) == 0 {
		return
	}
	last := it.Trait.Segments[len(it.Trait.Segments)-1]
	if last.Name != "Fn" && last.Name != "FnMut" {
		return
	}
	var trEnt any
	ck.quiet(func() { trEnt = ck.in.resolvePathIn(it.Trait, nsType, mod, nil) })
	tr, ok := trEnt.(*TraitDef)
	if !ok || tr == nil || (tr.Mod != nil && tr.Mod.Crate != ck.in.g.std) {
		return
	}
	selfTd := ck.r3ResolvePathTypeDef(it.SelfTy, mod)
	if selfTd == nil || selfTd.Mod == nil || selfTd.Mod.Crate == ck.in.g.std {
		return
	}
	need := "FnOnce"
	if last.Name == "Fn" {
		need = "FnMut"
	}
	needTr := ck.r3LookupStdTrait(need)
	if needTr != nil {
		for _, im := range needTr.Impls {
			if im != nil && im.Item != nil && ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) == selfTd {
				return
			}
		}
	}
	ck.errorf(it.Pos, "E0277", "the trait bound `%s: %s` is not satisfied", selfTd.Name, need)
}

func (ck *checker) r3CheckFnBodyBatch4B(fn *syntax.FnItem, curImpl *syntax.ImplItem, curTrait *syntax.TraitItem, mod *Module, gens []*syntax.Generics, borrowImported bool) {
	tyParams := r3CollectTypeParamsSet(gens)
	varTypes := map[string]syntax.Type{}
	varInits := map[string]syntax.Expr{}
	if fn.Sig.SelfParam != nil && curImpl != nil {
		if fn.Sig.SelfParam.Type != nil {
			varTypes["self"] = fn.Sig.SelfParam.Type
		} else if fn.Sig.SelfParam.Ref {
			varTypes["self"] = &syntax.RefType{Lifetime: fn.Sig.SelfParam.Lifetime, Mut: fn.Sig.SelfParam.Mut, Elem: curImpl.SelfTy}
		} else {
			varTypes["self"] = curImpl.SelfTy
		}
	}
	for _, p := range fn.Sig.Params {
		if id, ok := p.Pat.(*syntax.IdentPat); ok && id.Name != "" && id.Name != "_" {
			varTypes[id.Name] = p.Type
		}
	}
	// Collect local bindings (including `let Stuff { inner, .. } = t;` field bindings).
	fieldBindings := map[string]syntax.Type{}
	visitSyntax(fn.Body, func(n any) bool {
		if ls, ok := n.(*syntax.LetStmt); ok {
			switch pat := ls.Pat.(type) {
			case *syntax.IdentPat:
				if pat.Name != "" && pat.Name != "_" {
					if ls.Type != nil {
						varTypes[pat.Name] = ls.Type
					}
					if ls.Init != nil {
						varInits[pat.Name] = ls.Init
					}
				}
			case *syntax.StructPat:
				if ls.Init != nil && pat.Path != nil {
					var sEnt any
					ck.quiet(func() { sEnt = ck.in.resolvePathIn(pat.Path, nsType, mod, nil) })
					if td, ok := sEnt.(*TypeDef); ok && td != nil {
						if si, ok := td.Item.(*syntax.StructItem); ok {
							// Check if init is a `&mut Struct` variable.
							isMutRef := false
							if pe, ok := ls.Init.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
								if rt, ok := r3UnwrapParen(varTypes[pe.Path.Segments[0].Name]).(*syntax.RefType); ok && rt.Mut {
									isMutRef = true
								}
							}
							for _, fp := range pat.Fields {
								for _, sf := range si.Fields {
									if sf.Name == fp.Name {
										bName := fp.Name
										if id, ok := fp.Pat.(*syntax.IdentPat); ok && id.Name != "" {
											bName = id.Name
										}
										if isMutRef {
											fieldBindings[bName] = &syntax.RefType{Mut: true, Elem: sf.Type}
										} else {
											fieldBindings[bName] = sf.Type
										}
									}
								}
							}
						}
					}
				}
			}
		}
		return true
	})

	// 1. Async fn `?` operator when return type is a bare generic param `O` (`async-closures__wrong-suggestion-result.rs`).
	if fn.Sig.Async && fn.Sig.Ret != nil {
		if rName := r3BareTypeParamName(fn.Sig.Ret, tyParams); rName != "" {
			// Ensure `rName` has no `Try` bound.
			hasTry := false
			for _, b := range r3AllBoundsInStack(gens, rName) {
				if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Try" {
					hasTry = true
				}
			}
			if !hasTry {
				visitSyntax(fn.Body, func(n any) bool {
					if _, isCl := n.(*syntax.ClosureExpr); isCl {
						return false
					}
					if te, ok := n.(*syntax.TryExpr); ok {
						ck.errorf(te.Pos, "E0277", "the `?` operator can only be used in an async function that returns `Result` or `Option`")
						return false
					}
					return true
				})
			}
		}
	}

	// 2. `-> impl Future + Send` returning `async move` capturing `&NotSync` across `.await` (`issue-70935-complex-spans.rs`).
	ck.r3CheckReturnFutureSendE0277(fn, mod, varTypes)

	// 3. `let _: AssertSync<Foo> = ...` (recursive `*const` field `!Sync`, `recursion__recursive-requirements.rs`).
	ck.r3CheckLocalAutoTraitAnnotationE0277(fn.Body, mod)

	// 4. `let s: Rc<RefCell<S>> = ...; let sb: &S = &s.borrow();` with `use std::borrow::Borrow;` (`shadowed-intrinsic-method-deref.rs`).
	if borrowImported {
		ck.r3CheckBorrowShadowedE0277(fn.Body, curImpl, mod, varTypes, varInits)
	}

	// 5. `let v = (0..10).collect(); process_slice(&v);` (`iterators__collect-into-slice.rs`).
	ck.r3CheckCollectIntoSliceE0277(fn.Body, mod, varInits)

	// 6. `t.run()?` in fn returning `Result<_, MyError>` where `t: T` (`T: Trait`) and `MyError` lacks `From<T::Error>` (`suggest-complex-bound-on-method.rs`).
	ck.r3CheckTryAssocErrorE0277(fn, mod, gens, tyParams, varTypes)

	// Walk expressions inside fn.Body.
	visitSyntax(fn.Body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.TryExpr:
			// `.collect::<Vec<_>>()?` (applying `?` directly to a std collection that does not implement `Try`).
			if mc, ok := n.X.(*syntax.MethodCallExpr); ok && mc.Method == "collect" && mc.Turbo != nil {
				for _, a := range mc.Turbo.Args {
					if a.Type != nil {
						if pt, ok := r3UnwrapParen(a.Type).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
							switch pt.Path.Segments[len(pt.Path.Segments)-1].Name {
							case "Vec", "String", "HashSet", "HashMap", "BTreeSet", "BTreeMap", "VecDeque", "LinkedList", "BinaryHeap":
								pos := startPos(n.X)
								if pos.Line == 0 {
									pos = n.Pos
								}
								ck.errorf(pos, "E0277", "the `?` operator can only be applied to values that implement `Try`")
							}
						}
					}
				}
			}
		case *syntax.CallExpr:
			ck.r3CheckBatch4BCallE0277(n, fn, curImpl, curTrait, mod, gens, tyParams, varTypes, varInits, fieldBindings)
		case *syntax.MethodCallExpr:
			ck.r3CheckBatch4BMethodE0277(n, fn, curImpl, mod, gens, tyParams, varTypes, varInits)
		case *syntax.BinaryExpr:
			ck.r3CheckBatch4BBinaryE0277(n, curTrait, mod, varTypes, varInits)
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// Async & Auto-trait helpers (Batch 4B)

func (ck *checker) r3CheckReturnFutureSendE0277(fn *syntax.FnItem, mod *Module, varTypes map[string]syntax.Type) {
	retIT, ok := r3UnwrapParen(fn.Sig.Ret).(*syntax.ImplTraitType)
	if !ok || retIT == nil {
		return
	}
	requiresSend := false
	for _, b := range retIT.Bounds {
		if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Send" {
			requiresSend = true
		}
	}
	if !requiresSend {
		return
	}
	for _, re := range r3ReturnExprs(fn.Body) {
		be, ok := re.(*syntax.BlockExpr)
		if !ok || !be.Async {
			continue
		}
		// Check if `be` contains a non-move closure passed to an awaited call that references a `!Sync` param!
		visitSyntax(be, func(n any) bool {
			aw, ok := n.(*syntax.AwaitExpr)
			if !ok {
				return true
			}
			ce, ok := aw.X.(*syntax.CallExpr)
			if !ok {
				return true
			}
			for _, a := range ce.Args {
				cl, ok := a.(*syntax.ClosureExpr)
				if !ok || cl.Move {
					continue
				}
				for ident := range r3CollectReferencedIdents(cl.Body) {
					if vTy, ok := varTypes[ident]; ok {
						if td := ck.r3ResolvePathTypeDef(vTy, mod); td != nil && ck.r3UserTypeIsNotSync(td, map[*TypeDef]bool{}) {
							ck.errorf(typePos(fn.Sig.Ret), "E0277", "`%s` cannot be shared between threads safely", td.Name)
							return false
						}
					}
				}
			}
			return true
		})
	}
}

func (ck *checker) r3CheckLocalAutoTraitAnnotationE0277(body *syntax.BlockExpr, mod *Module) {
	visitSyntax(body, func(n any) bool {
		ls, ok := n.(*syntax.LetStmt)
		if !ok || ls.Type == nil {
			return true
		}
		pt, ok := r3UnwrapParen(ls.Type).(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
			return true
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Args == nil {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, mod, nil) })
		td, ok := ent.(*TypeDef)
		if !ok || td == nil || td.Item == nil {
			return true
		}
		ag := r3ItemGenerics(td.Item)
		if ag == nil {
			return true
		}
		var tyParams []syntax.GenericParam
		for _, p := range ag.Params {
			if p.Kind == syntax.TypeParam {
				tyParams = append(tyParams, p)
			}
		}
		ti := 0
		for _, a := range last.Args.Args {
			if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
				continue
			}
			if ti < len(tyParams) {
				argTd := ck.r3ResolvePathTypeDef(a.Type, mod)
				if argTd != nil {
					for _, b := range r3AllBoundsForParam(ag, tyParams[ti].Name) {
						if b.Trait == nil || len(b.Trait.Segments) == 0 {
							continue
						}
						bn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
						if bn == "Sync" && ck.r3UserTypeIsNotSync(argTd, map[*TypeDef]bool{}) {
							pos := typePos(ls.Type)
							if pos.Line == 0 {
								pos = ls.Pos
							}
							ck.errorf(pos, "E0277", "`%s` cannot be shared between threads safely", argTd.Name)
							return false
						}
						if bn == "Send" && ck.r3UserTypeIsNotSend(argTd, map[*TypeDef]bool{}) {
							pos := typePos(ls.Type)
							if pos.Line == 0 {
								pos = ls.Pos
							}
							ck.errorf(pos, "E0277", "`%s` cannot be sent between threads safely", argTd.Name)
							return false
						}
					}
				}
			}
			ti++
		}
		return true
	})
}

func (ck *checker) r3UserTypeHasManualAutoImpl(td *TypeDef, traitName string) bool {
	autoTr := ck.r3LookupStdTrait(traitName)
	if autoTr == nil {
		return false
	}
	for _, im := range autoTr.Impls {
		if im != nil && im.Item != nil && !im.Item.Negative && ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) == td {
			return true
		}
	}
	return false
}

// r3UserTypeIsNotSync reports whether user struct/enum `td` definitely contains a raw pointer
// (`*const`/`*mut`) or `!Sync` std type (`RefCell`/`Cell`/`Rc`/`UnsafeCell`) without a manual `unsafe impl Sync`.
func (ck *checker) r3UserTypeIsNotSync(td *TypeDef, seen map[*TypeDef]bool) bool {
	if td == nil || td.Item == nil || td.Mod == nil || td.Mod.Crate == ck.in.g.std || seen[td] {
		return false
	}
	if ck.r3UserTypeHasManualAutoImpl(td, "Sync") {
		return false
	}
	seen[td] = true
	var fieldTypes []syntax.Type
	switch item := td.Item.(type) {
	case *syntax.StructItem:
		for _, f := range item.Fields {
			if ck.in.cfgAttrs(f.Attrs) {
				fieldTypes = append(fieldTypes, f.Type)
			}
		}
	case *syntax.EnumItem:
		for _, v := range item.Variants {
			if ck.in.cfgAttrs(v.Attrs) {
				for _, f := range v.Fields {
					if ck.in.cfgAttrs(f.Attrs) {
						fieldTypes = append(fieldTypes, f.Type)
					}
				}
			}
		}
	}
	for _, ft := range fieldTypes {
		if ck.r3TypeIsDefinitelyNotSync(ft, td.Mod, seen) {
			return true
		}
	}
	return false
}

func (ck *checker) r3TypeIsDefinitelyNotSync(t syntax.Type, mod *Module, seen map[*TypeDef]bool) bool {
	if t == nil {
		return false
	}
	switch t := r3UnwrapParen(t).(type) {
	case *syntax.PtrType:
		return true
	case *syntax.TupleType:
		for _, el := range t.Elems {
			if ck.r3TypeIsDefinitelyNotSync(el, mod, seen) {
				return true
			}
		}
	case *syntax.PathType:
		if t.Path == nil || t.Path.QSelf != nil || len(t.Path.Segments) == 0 {
			return false
		}
		last := t.Path.Segments[len(t.Path.Segments)-1]
		switch last.Name {
		case "Rc", "RefCell", "Cell", "UnsafeCell":
			return true
		case "PhantomData", "Option", "Box", "Vec", "Arc":
			if last.Args != nil {
				for _, a := range last.Args.Args {
					if a.Type != nil && ck.r3TypeIsDefinitelyNotSync(a.Type, mod, seen) {
						return true
					}
				}
			}
			return false
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(t.Path, nsType, mod, nil) })
		if subTd, ok := ent.(*TypeDef); ok && subTd != nil {
			return ck.r3UserTypeIsNotSync(subTd, seen)
		}
	}
	return false
}

func (ck *checker) r3UserTypeIsNotSend(td *TypeDef, seen map[*TypeDef]bool) bool {
	if td == nil || td.Item == nil || td.Mod == nil || td.Mod.Crate == ck.in.g.std || seen[td] {
		return false
	}
	if ck.r3UserTypeHasManualAutoImpl(td, "Send") {
		return false
	}
	seen[td] = true
	if si, ok := td.Item.(*syntax.StructItem); ok {
		for _, f := range si.Fields {
			if ck.in.cfgAttrs(f.Attrs) {
				if _, isPtr := r3UnwrapParen(f.Type).(*syntax.PtrType); isPtr {
					return true
				}
			}
		}
	}
	return false
}

// Check if an `async` block / `async fn` body holds an `Rc::new(...)` or non-Send RPIT future across an `.await`.
func (ck *checker) r3AsyncBodyHoldsNonSendAcrossAwait(body *syntax.BlockExpr, mod *Module) bool {
	if body == nil {
		return false
	}
	found := false
	var walkBlock func(b *syntax.BlockExpr)
	walkBlock = func(b *syntax.BlockExpr) {
		if b == nil || found {
			return
		}
		nonSendLocals := map[string]bool{}
		for _, st := range b.Stmts {
			if found {
				return
			}
			// Check if this statement contains `.await` while a non-Send local is live (not dropped before).
			if len(nonSendLocals) > 0 && r3NodeContainsAwait(st) {
				found = true
				return
			}
			switch s := st.(type) {
			case *syntax.LetStmt:
				if s.Else != nil {
					walkBlock(s.Else)
				}
				if s.Init != nil {
					if ck.r3ExprHasNonSendAcrossAwait(s.Init, mod) {
						found = true
						return
					}
					if id, ok := s.Pat.(*syntax.IdentPat); ok && id.Name != "" && id.Name != "_" {
						if ck.r3ExprProducesNonSendValue(s.Init, mod) {
							nonSendLocals[id.Name] = true
						}
					}
				}
			case *syntax.ExprStmt:
				if s.Expr != nil {
					// `drop(r)` ends liveness of `r` before subsequent `.await`!
					if ce, ok := s.Expr.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
						if pe, ok := ce.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "drop" {
							if ape, ok := ce.Args[0].(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
								delete(nonSendLocals, ape.Path.Segments[0].Name)
							}
						}
					}
					if ck.r3ExprHasNonSendAcrossAwait(s.Expr, mod) {
						found = true
						return
					}
					if subB, ok := s.Expr.(*syntax.BlockExpr); ok {
						walkBlock(subB)
					}
					if ifE, ok := s.Expr.(*syntax.IfExpr); ok {
						walkBlock(ifE.Then)
						if eb, ok := ifE.Else.(*syntax.BlockExpr); ok {
							walkBlock(eb)
						}
					}
				}
			}
		}
	}
	walkBlock(body)
	return found
}

func (ck *checker) r3ExprProducesNonSendValue(e syntax.Expr, mod *Module) bool {
	if e == nil {
		return false
	}
	switch e := e.(type) {
	case *syntax.CallExpr:
		if pe, ok := e.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 1 {
			if len(pe.Path.Segments) >= 2 && pe.Path.Segments[len(pe.Path.Segments)-2].Name == "Rc" {
				return true
			}
			// Call to user fn returning `impl Future<Output = Arc<RefCell<...>>>` (no `+ Send`)!
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, mod, nil) })
			if fd, ok := ent.(*FnDef); ok && fd != nil && fd.Item != nil {
				if it, ok := r3UnwrapParen(fd.Item.Sig.Ret).(*syntax.ImplTraitType); ok {
					hasSend := false
					hasNonSendFutureOut := false
					for _, b := range it.Bounds {
						if b.Trait == nil || len(b.Trait.Segments) == 0 {
							continue
						}
						last := b.Trait.Segments[len(b.Trait.Segments)-1]
						if last.Name == "Send" {
							hasSend = true
						}
						if last.Name == "Future" && last.Args != nil {
							for _, a := range last.Args.Args {
								if a.AssocName == "Output" && a.Type != nil && ck.r3TypeIsDefinitelyNotSync(a.Type, fd.Mod, map[*TypeDef]bool{}) {
									hasNonSendFutureOut = true
								}
							}
						}
					}
					if hasNonSendFutureOut && !hasSend {
						return true
					}
				}
			}
		}
	}
	return false
}

func (ck *checker) r3ExprHasNonSendAcrossAwait(e syntax.Expr, mod *Module) bool {
	if e == nil {
		return false
	}
	switch e := e.(type) {
	case *syntax.AwaitExpr:
		// `bar2(Rc::new(())).await` or `make_non_send_future1().await`!
		if ce, ok := e.X.(*syntax.CallExpr); ok {
			if ck.r3ExprProducesNonSendValue(ce, mod) {
				return true
			}
			for _, a := range ce.Args {
				if ck.r3ExprProducesNonSendValue(a, mod) {
					return true
				}
			}
		}
	case *syntax.TupleExpr:
		// `(Rc::new(()), bar().await)`!
		seenNonSend := false
		for _, el := range e.Elems {
			if seenNonSend && r3NodeContainsAwait(el) {
				return true
			}
			if ck.r3ExprProducesNonSendValue(el, mod) {
				seenNonSend = true
			}
		}
	}
	return false
}

func r3NodeContainsAwait(node any) bool {
	found := false
	visitSyntax(node, func(n any) bool {
		if found {
			return false
		}
		if _, isCl := n.(*syntax.ClosureExpr); isCl {
			return false
		}
		if b, isBlk := n.(*syntax.BlockExpr); isBlk && b.Async {
			return false
		}
		if _, ok := n.(*syntax.AwaitExpr); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

// Check if an `async` block holds a `&mut local` across `.await` (`async-is-unwindsafe.rs`).
func r3AsyncBlockHoldsMutRefAcrossAwait(b *syntax.BlockExpr) bool {
	if b == nil {
		return false
	}
	mutRefLocals := map[string]bool{}
	seenAwaitWithMutRef := false
	for _, st := range b.Stmts {
		switch s := st.(type) {
		case *syntax.LetStmt:
			if s.Init != nil {
				if re, ok := s.Init.(*syntax.RefExpr); ok && re.Mut {
					if id, ok := s.Pat.(*syntax.IdentPat); ok && id.Name != "" && id.Name != "_" {
						mutRefLocals[id.Name] = true
					}
				}
			}
			if len(mutRefLocals) > 0 && r3NodeContainsAwait(s) {
				seenAwaitWithMutRef = true
			}
		case *syntax.ExprStmt:
			if len(mutRefLocals) > 0 && r3NodeContainsAwait(s) {
				seenAwaitWithMutRef = true
				continue
			}
			if seenAwaitWithMutRef {
				for ident := range r3CollectReferencedIdents(s) {
					if mutRefLocals[ident] {
						return true
					}
				}
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Std & Method E0277 checks (Batch 4B)

func (ck *checker) r3CheckBorrowShadowedE0277(body *syntax.BlockExpr, curImpl *syntax.ImplItem, mod *Module, varTypes map[string]syntax.Type, varInits map[string]syntax.Expr) {
	// Track locals initialized from `.borrow()` on an `Rc<RefCell<...>>` or `MutexGuard` (`.lock().unwrap()`).
	shadowedGuardLocals := map[string]bool{}
	visitSyntax(body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.LetStmt:
			if n.Init == nil {
				return true
			}
			// Case 1: `let sb: &S = &s.borrow();` where `s: SCell` (alias to `Rc<RefCell<S>>`) or `Rc<RefCell<S>>`.
			initExpr := n.Init
			if re, ok := initExpr.(*syntax.RefExpr); ok {
				initExpr = re.X
			}
			if mc, ok := initExpr.(*syntax.MethodCallExpr); ok && mc.Method == "borrow" && len(mc.Args) == 0 {
				if rpe, ok := mc.Recv.(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 {
					rName := rpe.Path.Segments[0].Name
					if rTy := varTypes[rName]; rTy != nil && ck.r3TypeIsRcRefCell(rTy, mod) {
						if n.Type != nil {
							if _, isRef := r3UnwrapParen(n.Type).(*syntax.RefType); isRef {
								ck.errorf(mc.Pos, "E0277", "the trait bound `Rc<RefCell<_>>: Borrow<_>` is not satisfied")
								return false
							}
						}
					}
					// Case 2: `let cell = self.child.lock().unwrap(); let opt_target = cell.borrow();`
					if rInit := varInits[rName]; rInit != nil && r3ExprIsMutexLockUnwrap(rInit) {
						if id, ok := n.Pat.(*syntax.IdentPat); ok && id.Name != "" {
							shadowedGuardLocals[id.Name] = true
						}
					}
				}
			}
		case *syntax.BinaryExpr:
			if len(shadowedGuardLocals) > 0 && (n.Op == "<" || n.Op == ">" || n.Op == "<=" || n.Op == ">=" || n.Op == "==") {
				checkSide := func(e syntax.Expr) bool {
					if ue, ok := e.(*syntax.UnaryExpr); ok && ue.Op == "*" {
						if pe, ok := ue.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && shadowedGuardLocals[pe.Path.Segments[0].Name] {
							return true
						}
					}
					return false
				}
				if (checkSide(n.L) && r3IsIntLit(n.R)) || (r3IsIntLit(n.L) && checkSide(n.R)) {
					ck.errorf(n.Pos, "E0277", "can't compare `{integer}` with `MutexGuard`")
					return false
				}
			}
		}
		return true
	})
}

func (ck *checker) r3TypeIsRcRefCell(t syntax.Type, mod *Module) bool {
	resolved, _, _ := ck.r3FollowTypeAlias(t, mod, 0)
	pt, ok := r3UnwrapParen(resolved).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Rc" || last.Args == nil || len(last.Args.Args) == 0 || last.Args.Args[0].Type == nil {
		return false
	}
	inner, ok := r3UnwrapParen(last.Args.Args[0].Type).(*syntax.PathType)
	return ok && inner.Path != nil && len(inner.Path.Segments) > 0 && inner.Path.Segments[len(inner.Path.Segments)-1].Name == "RefCell"
}

func r3ExprIsMutexLockUnwrap(e syntax.Expr) bool {
	mc, ok := e.(*syntax.MethodCallExpr)
	if !ok || (mc.Method != "unwrap" && mc.Method != "expect") {
		return false
	}
	mc2, ok := mc.Recv.(*syntax.MethodCallExpr)
	return ok && mc2.Method == "lock"
}

func r3IsIntLit(e syntax.Expr) bool {
	lit, ok := e.(*syntax.LitExpr)
	return ok && lit.Kind == syntax.LitInt
}

// `let v = (0..10).collect(); process_slice(&v);` / `process_slice(v);` (`iterators__collect-into-slice.rs`).
func (ck *checker) r3CheckCollectIntoSliceE0277(body *syntax.BlockExpr, mod *Module, varInits map[string]syntax.Expr) {
	untypedCollectLocals := map[string]syntax.Pos{}
	visitSyntax(body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.LetStmt:
			if n.Type == nil && n.Init != nil {
				if id, ok := n.Pat.(*syntax.IdentPat); ok && id.Name != "" && id.Name != "_" {
					if mc, ok := n.Init.(*syntax.MethodCallExpr); ok && mc.Method == "collect" && mc.Turbo == nil {
						untypedCollectLocals[id.Name] = mc.Pos
					}
				}
			}
		case *syntax.CallExpr:
			if len(untypedCollectLocals) == 0 {
				return true
			}
			pe, ok := n.Fn.(*syntax.PathExpr)
			if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
				return true
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, mod, nil) })
			callee, ok := ent.(*FnDef)
			if !ok || callee == nil || callee.Item == nil {
				return true
			}
			for i, a := range n.Args {
				if i >= len(callee.Item.Sig.Params) {
					break
				}
				// Check if param type is `&[T]`.
				rt, ok := r3UnwrapParen(callee.Item.Sig.Params[i].Type).(*syntax.RefType)
				if !ok {
					continue
				}
				if _, isSlice := r3UnwrapParen(rt.Elem).(*syntax.SliceType); !isSlice {
					continue
				}
				// Check if arg is `v` or `&v` where `v` is an untyped `.collect()` local!
				argExpr := a
				if re, ok := a.(*syntax.RefExpr); ok {
					argExpr = re.X
				}
				if ape, ok := argExpr.(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
					if pos, ok := untypedCollectLocals[ape.Path.Segments[0].Name]; ok {
						ck.errorf(pos, "E0277", "a slice cannot be built from an iterator")
					}
				}
			}
		}
		return true
	})
}

// `fn thing<T: Trait>(&self, t: T) -> Result<(), ApplicationError> { t.run()?; Ok(()) }`
func (ck *checker) r3CheckTryAssocErrorE0277(fn *syntax.FnItem, mod *Module, gens []*syntax.Generics, tyParams map[string]bool, varTypes map[string]syntax.Type) {
	if fn.Sig.Ret == nil || len(tyParams) == 0 {
		return
	}
	retPt, ok := r3UnwrapParen(fn.Sig.Ret).(*syntax.PathType)
	if !ok || retPt.Path == nil || len(retPt.Path.Segments) == 0 {
		return
	}
	retLast := retPt.Path.Segments[len(retPt.Path.Segments)-1]
	if retLast.Name != "Result" || retLast.Args == nil || len(retLast.Args.Args) < 2 || retLast.Args.Args[1].Type == nil {
		return
	}
	errTd := ck.r3ResolvePathTypeDef(retLast.Args.Args[1].Type, mod)
	if errTd == nil || errTd.Mod == nil || errTd.Mod.Crate == ck.in.g.std {
		return
	}
	// If `errTd` has any generic `impl<E> From<E> for MyError` or `gens` bounds `MyError: From<...>`, skip!
	fromTd := ck.r3LookupStdTrait("From")
	if fromTd != nil {
		for _, im := range fromTd.Impls {
			if im != nil && im.Item != nil && ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) == errTd {
				return // user defined a From impl for errTd; be conservative
			}
		}
	}
	for _, g := range gens {
		if g == nil {
			continue
		}
		for _, w := range g.Where {
			for _, b := range w.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 {
					bn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
					if bn == "From" || bn == "Into" {
						return
					}
				}
			}
		}
	}
	visitSyntax(fn.Body, func(n any) bool {
		te, ok := n.(*syntax.TryExpr)
		if !ok {
			return true
		}
		mc, ok := te.X.(*syntax.MethodCallExpr)
		if !ok {
			return true
		}
		rpe, ok := mc.Recv.(*syntax.PathExpr)
		if !ok || rpe.Path == nil || len(rpe.Path.Segments) != 1 {
			return true
		}
		pName := r3BareTypeParamName(r3StripRefs(varTypes[rpe.Path.Segments[0].Name]), tyParams)
		if pName == "" {
			return true
		}
		// Check if `pName`'s trait bound declares method `mc.Method` returning `Result<_, Self::Error>`!
		for _, b := range r3AllBoundsInStack(gens, pName) {
			if b.Trait == nil {
				continue
			}
			var bEnt any
			ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
			tr, ok := bEnt.(*TraitDef)
			if !ok || tr == nil || tr.Item == nil {
				continue
			}
			for _, sub := range tr.Item.Items {
				mfn, ok := sub.(*syntax.FnItem)
				if !ok || mfn.Name != mc.Method || mfn.Sig.Ret == nil {
					continue
				}
				mpt, ok := r3UnwrapParen(mfn.Sig.Ret).(*syntax.PathType)
				if ok && mpt.Path != nil && len(mpt.Path.Segments) > 0 {
					mlast := mpt.Path.Segments[len(mpt.Path.Segments)-1]
					if mlast.Name == "Result" && mlast.Args != nil && len(mlast.Args.Args) >= 2 {
						if r3SelfAssocName(mlast.Args.Args[1].Type) != "" {
							ck.errorf(te.Pos, "E0277", "the trait bound `%s: From<...>` is not satisfied", errTd.Name)
							return false
						}
					}
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// Call-site Batch 4B checks

func (ck *checker) r3CheckBatch4BCallE0277(ce *syntax.CallExpr, fn *syntax.FnItem, curImpl *syntax.ImplItem, curTrait *syntax.TraitItem, mod *Module, gens []*syntax.Generics, tyParams map[string]bool, varTypes map[string]syntax.Type, varInits map[string]syntax.Expr, fieldBindings map[string]syntax.Type) {
	pe, ok := ce.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
		return
	}
	segs := pe.Path.Segments

	// C1: Std associated constructors (`BufWriter::new`, `BufReader::new`, `TcpListener::bind`).
	if len(segs) >= 2 && len(ce.Args) == 1 {
		recvName := segs[len(segs)-2].Name
		methName := segs[len(segs)-1].Name
		arg := ce.Args[0]
		switch {
		case recvName == "BufWriter" && methName == "new":
			// `BufWriter::new(fp)` where `fp: &dyn Write` (immutable ref, not `&mut dyn Write`).
			if ape, ok := arg.(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
				if rt, ok := r3UnwrapParen(varTypes[ape.Path.Segments[0].Name]).(*syntax.RefType); ok && !rt.Mut {
					if dt, ok := r3UnwrapParen(rt.Elem).(*syntax.DynTraitType); ok {
						for _, b := range dt.Bounds {
							if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Write" {
								ck.errorf(ce.Pos, "E0277", "the trait bound `&dyn Write: Write` is not satisfied")
								return
							}
						}
					}
				}
			}
		case recvName == "BufReader" && methName == "new":
			// `BufReader::new(&stream)` where `stream: T` (`T: Read`, no `&T: Read` bound!).
			if re, ok := arg.(*syntax.RefExpr); ok && !re.Mut {
				if ape, ok := re.X.(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
					if pName := r3BareTypeParamName(varTypes[ape.Path.Segments[0].Name], tyParams); pName != "" {
						if !r3GenericsHasRefParamBound(gens, pName, "Read") {
							ck.errorf(ce.Pos, "E0277", "the trait bound `&%s: Read` is not satisfied", pName)
							return
						}
					}
				}
			}
		case recvName == "TcpListener" && methName == "bind":
			// `TcpListener::bind(&bad)` where `bad` is a user struct with NO `ToSocketAddrs` impl.
			argExpr := arg
			if re, ok := arg.(*syntax.RefExpr); ok {
				argExpr = re.X
			}
			if td := ck.r3ExprConcreteUserTypeDefOrCallCtor(argExpr, mod, varTypes, varInits); td != nil && td.Mod != nil && td.Mod.Crate != ck.in.g.std {
				hasImpl := false
				if tsa := ck.r3LookupStdTrait("ToSocketAddrs"); tsa != nil {
					for _, im := range tsa.Impls {
						if im != nil && im.Item != nil && ck.r3ResolvePathTypeDef(r3StripRefs(im.Item.SelfTy), im.Mod) == td {
							hasImpl = true
						}
					}
				}
				if !hasImpl {
					ck.errorf(ce.Pos, "E0277", "the trait bound `%s: ToSocketAddrs` is not satisfied", td.Name)
					return
				}
			}
		}
	}

	// C2: Type-alias associated fn `WrongImpl::foo(...)` where `type WrongImpl<T> = SafeImpl<T, RawImpl<T>>`
	// fails `RawImpl<T>: Raw<T>` (`impl-trait__issues__issue-62742.rs`).
	if len(segs) >= 2 {
		prefix := &syntax.Path{Pos: pe.Path.Pos, Global: pe.Path.Global, Segments: segs[:len(segs)-1]}
		var prefEnt any
		ck.quiet(func() { prefEnt = ck.in.resolvePathIn(prefix, nsType, mod, nil) })
		if ta, ok := prefEnt.(*TypeAlias); ok && ta != nil && ta.Item != nil && ta.Item.Type != nil {
			if ck.r3TypeAliasTargetFailsImplBounds(ta) {
				ck.errorf(ce.Pos, "E0277", "the trait bound on type alias `%s` is not satisfied", ta.Name)
				return
			}
		}
		// C3: Trait associated fn `ToInt::to_int(&g.get())`, `Tr::op(u)`, `Trait::do_stuff({ fun(&mut *inner) })`,
		// `CompareTo::same_as(c, 22)`.
		if tr, ok := prefEnt.(*TraitDef); ok && tr != nil && tr.Item != nil && tr.Mod != nil && tr.Mod.Crate != ck.in.g.std {
			methName := segs[len(segs)-1].Name
			ck.r3CheckTraitAssocFnCallE0277(ce, tr, methName, fn, curTrait, mod, gens, tyParams, varTypes, fieldBindings)
		}
	}

	// C4: Direct user function call `callee(...)`.
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, mod, nil) })
	callee, ok := ent.(*FnDef)
	if !ok || callee == nil || callee.Item == nil {
		return
	}
	calleeGen := &callee.Item.Sig.Generics

	for i, arg := range ce.Args {
		if i >= len(callee.Item.Sig.Params) {
			break
		}
		pTy := callee.Item.Sig.Params[i].Type

		// 4a. `is_send(async_fn_call)` / `require_send(send_fut)` / `check_send(f())` / `foo(v)` (specialized Send impl).
		if r3ParamRequiresNamedTrait(pTy, calleeGen, "Send") {
			// Async fn call `foo(...)` holding `Rc` across `.await` (`async-await-let-else.rs`).
			if ace, ok := arg.(*syntax.CallExpr); ok {
				if ape, ok := ace.Fn.(*syntax.PathExpr); ok && ape.Path != nil && ape.Path.QSelf == nil {
					// `f()` where `f: AsyncFn() + Send` (`async-fn__suggest-constrain.rs`).
					if len(ape.Path.Segments) == 1 {
						if fTy := varTypes[ape.Path.Segments[0].Name]; fTy != nil {
							if fParam := r3BareTypeParamName(fTy, tyParams); fParam != "" && r3ParamHasTraitNameInStack(gens, fParam, "AsyncFn") {
								ck.errorf(ace.Pos, "E0277", "future returned by `AsyncFn` cannot be sent between threads safely")
								return
							}
						}
					}
					var aEnt any
					ck.quiet(func() { aEnt = ck.in.resolvePathIn(ape.Path, nsValue, mod, nil) })
					if afd, ok := aEnt.(*FnDef); ok && afd != nil && afd.Item != nil && afd.Item.Sig.Async {
						if ck.r3AsyncBodyHoldsNonSendAcrossAwait(afd.Item.Body, afd.Mod) {
							ck.errorf(arg.ExprPos(), "E0277", "future cannot be sent between threads safely")
							return
						}
					}
				}
			}
			// `let send_fut = async { ... }; require_send(send_fut);` (`issue-68112.rs`).
			var asyncBlk *syntax.BlockExpr
			if b, ok := arg.(*syntax.BlockExpr); ok && b.Async {
				asyncBlk = b
			} else if ape, ok := arg.(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
				if b, ok := varInits[ape.Path.Segments[0].Name].(*syntax.BlockExpr); ok && b.Async {
					asyncBlk = b
				}
			}
			if asyncBlk != nil && ck.r3AsyncBodyHoldsNonSendAcrossAwait(asyncBlk, mod) {
				ck.errorf(arg.ExprPos(), "E0277", "future cannot be sent between threads safely")
				return
			}
			// `foo(v)` where `v: Foo<T, U>` and `Foo` has a specialized `unsafe impl<U: False> Send for Foo<u32, U>` (`auto-traits__issue-83857-ub.rs`).
			if ape, ok := arg.(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
				if vTy := varTypes[ape.Path.Segments[0].Name]; vTy != nil && r3TypeMentionsAnyParamOrSelf(vTy, tyParams) {
					if vTd := ck.r3ResolvePathTypeDef(vTy, mod); vTd != nil && ck.r3TypeHasSpecializedAutoImpl(vTd, "Send") {
						ck.errorf(ce.Pos, "E0277", "`%s` cannot be sent between threads safely", vTd.Name)
						return
					}
				}
			}
		}

		// 4b. `is_unwindsafe(async { ... &mut cx ... .await ... drop(cx_ref) })` (`async-is-unwindsafe.rs`).
		if r3ParamRequiresNamedTrait(pTy, calleeGen, "UnwindSafe") {
			if b, ok := arg.(*syntax.BlockExpr); ok && b.Async {
				if r3AsyncBlockHoldsMutRefAcrossAwait(b) {
					ck.errorf(arg.ExprPos(), "E0277", "type `&mut _` may not be safely transferred across an unwind boundary")
					return
				}
			}
		}

		// 4c. `test(unsafety)` where `test(f: impl AsyncFn())` and `unsafety` is an `unsafe fn` (`async-closures__fn-exception.rs`).
		if r3ParamRequiresNamedTrait(pTy, calleeGen, "AsyncFn") || r3ParamRequiresNamedTrait(pTy, calleeGen, "Fn") {
			if ape, ok := arg.(*syntax.PathExpr); ok && ape.Path != nil && ape.Path.QSelf == nil {
				var aEnt any
				ck.quiet(func() { aEnt = ck.in.resolvePathIn(ape.Path, nsValue, mod, nil) })
				if afd, ok := aEnt.(*FnDef); ok && afd != nil && afd.Item != nil && afd.Item.Sig.Unsafe {
					ck.errorf(arg.ExprPos(), "E0277", "unsafe fn does not implement `Fn`/`AsyncFn`")
					return
				}
			}
		}

		// 4d. `func(path.to_string_lossy(), ...)` where `path: impl Into<PathBuf>` (`typeck__issue-90101.rs`).
		if r3ParamIsImplInto(pTy, "PathBuf") {
			if mc, ok := arg.(*syntax.MethodCallExpr); ok && mc.Method == "to_string_lossy" {
				ck.errorf(arg.ExprPos(), "E0277", "the trait bound `PathBuf: From<Cow<'_, str>>` is not satisfied")
				return
			}
		}

		// 4e. `foo(&[String::from("a")])` where param is `impl IntoIterator<Item = impl Borrow<str>>` (`issue-155088.rs`).
		if r3ParamIsIntoIterBorrowStr(pTy) {
			if re, ok := arg.(*syntax.RefExpr); ok {
				if ae, ok := re.X.(*syntax.ArrayExpr); ok && len(ae.Elems) > 0 {
					if r3ExprIsStringCtor(ae.Elems[0]) {
						ck.errorf(arg.ExprPos(), "E0277", "the trait bound `&String: Borrow<str>` is not satisfied")
						return
					}
				}
			}
		}

		// 4f. `drops_impl_owned(thing.clone())` where `thing: &impl DoesAThing` (without `+ Clone`!) (`clone-bounds-121524.rs`).
		if mc, ok := arg.(*syntax.MethodCallExpr); ok && mc.Method == "clone" && len(mc.Args) == 0 {
			if rpe, ok := mc.Recv.(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 {
				if rt, ok := r3UnwrapParen(varTypes[rpe.Path.Segments[0].Name]).(*syntax.RefType); ok && !rt.Mut {
					if pit, ok := r3UnwrapParen(rt.Elem).(*syntax.ImplTraitType); ok {
						if !r3BoundsHaveTraitName(pit.Bounds, "Clone") && !r3BoundsHaveTraitName(pit.Bounds, "Copy") {
							if wantIT, ok := r3UnwrapParen(pTy).(*syntax.ImplTraitType); ok {
								for _, wb := range wantIT.Bounds {
									if wb.Trait == nil {
										continue
									}
									var wEnt any
									ck.quiet(func() { wEnt = ck.in.resolvePathIn(wb.Trait, nsType, callee.Mod, nil) })
									if wTr, ok := wEnt.(*TraitDef); ok && wTr != nil && wTr.Mod != nil && wTr.Mod.Crate != ck.in.g.std {
										if !ck.r3TraitHasBlanketImplForRef(wTr) {
											ck.errorf(arg.ExprPos(), "E0277", "the trait bound `&impl %s: %s` is not satisfied", wTr.Name, wTr.Name)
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

		// 4g. `real_dispatch(f)` where callee wants `F: FnOnce(&mut UIView<T>)` (elided HRTB) and caller `f` only has fixed `'a`:
		// `F: FnOnce(&mut UIView<'a, T>)` (`implied-bounds__issue-100690.rs`).
		if ape, ok := arg.(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
			if fParam := r3BareTypeParamName(varTypes[ape.Path.Segments[0].Name], tyParams); fParam != "" {
				calleeFns := r3ParamFnTraitBounds(pTy, calleeGen)
				callerFns := r3ParamFnTraitBoundsWithName(varTypes[ape.Path.Segments[0].Name], gens)
				if len(calleeFns) == 1 && len(callerFns) == 1 && len(calleeFns[0].Args.Inputs) == 1 && len(callerFns[0].Args.Inputs) == 1 {
					if r3TypeHasElidedADTArgLifetime(calleeFns[0].Args.Inputs[0], callee.Mod, ck) && r3TypeHasNamedADTArgLifetime(callerFns[0].Args.Inputs[0], gens) {
						ck.errorf(ce.Pos, "E0277", "expected higher-ranked `FnOnce` signature, found `%s`", fParam)
						return
					}
				}
			}
		}

		// 4h. `call(f, ())` in `impl WithDefault for ()` (`issue-62529-3.rs`):
		// callee has `F: for<'a> Fn(<T as ATC<'a>>::Type)` and second arg `x: <T as ATC<'b>>::Type`,
		// called with `f: for<'a> Fn(<Self as ATC<'a>>::Type)` and `()` (concrete) -> ambiguity / mismatch!
		if i == 0 && len(ce.Args) == 2 && curImpl != nil {
			if ape, ok := arg.(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
				if fParam := r3BareTypeParamName(varTypes[ape.Path.Segments[0].Name], tyParams); fParam != "" {
					if r3ParamHasHRTBFnOverSelfProj(gens, fParam) && r3ParamHasHRTBFnOverParamProj(calleeGen, r3BarePathName(pTy)) {
						if tt, ok := ce.Args[1].(*syntax.TupleExpr); ok && len(tt.Elems) == 0 {
							ck.errorf(ce.Pos, "E0277", "expected `Fn` signature over associated type projection")
							return
						}
					}
				}
			}
		}
	}
}

func (ck *checker) r3CheckTraitAssocFnCallE0277(ce *syntax.CallExpr, tr *TraitDef, methName string, fn *syntax.FnItem, curTrait *syntax.TraitItem, mod *Module, gens []*syntax.Generics, tyParams map[string]bool, varTypes map[string]syntax.Type, fieldBindings map[string]syntax.Type) {
	// Case A: `ToInt::to_int(&g.get())` where `g: G` (`G: GetToInt`), `g.get()` returns `G::R`, and `G::R` lacks `ToInt`!
	if len(ce.Args) == 1 && !ck.r3TraitHasBlanketImpl(tr) {
		arg := ce.Args[0]
		if re, ok := arg.(*syntax.RefExpr); ok {
			arg = re.X
		}
		if mc, ok := arg.(*syntax.MethodCallExpr); ok {
			if rpe, ok := mc.Recv.(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 {
				if gParam := r3BareTypeParamName(r3StripRefs(varTypes[rpe.Path.Segments[0].Name]), tyParams); gParam != "" {
					for _, b := range r3AllBoundsInStack(gens, gParam) {
						if b.Trait == nil {
							continue
						}
						var bEnt any
						ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
						btr, ok := bEnt.(*TraitDef)
						if !ok || btr == nil || btr.Item == nil {
							continue
						}
						for _, sub := range btr.Item.Items {
							if mfn, ok := sub.(*syntax.FnItem); ok && mfn.Name == mc.Method && mfn.Sig.Ret != nil {
								assoc := r3SelfAssocOrQSelfAssocName(mfn.Sig.Ret)
								if assoc != "" && !ck.r3ParamAssocHasBound(gParam, assoc, tr, mod, gens) {
									ck.errorf(ce.Pos, "E0277", "the trait bound `%s::%s: %s` is not satisfied", gParam, assoc, tr.Name)
									return
								}
							}
						}
					}
				}
			}
		}
	}

	// Case B: `Tr::op(u)` inside `trait A: Tr<Self> { fn test<U>(u: U) -> Self }` (`type-params-in-different-spaces-2.rs`).
	if curTrait != nil && len(ce.Args) == 1 {
		if ape, ok := ce.Args[0].(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
			if uParam := r3BareTypeParamName(varTypes[ape.Path.Segments[0].Name], r3CollectTypeParamsSet([]*syntax.Generics{&fn.Sig.Generics})); uParam != "" {
				// Check if `curTrait` has supertrait `tr<Arg>` where `Arg != uParam` and `tr` has no blanket impl!
				if !ck.r3TraitHasBlanketImpl(tr) {
					hasSuper := false
					matchesU := false
					for _, sb := range curTrait.Supertraits {
						if sb.Trait == nil || len(sb.Trait.Segments) == 0 {
							continue
						}
						var sbEnt any
						ck.quiet(func() { sbEnt = ck.in.resolvePathIn(sb.Trait, nsType, mod, nil) })
						if sbTr, ok := sbEnt.(*TraitDef); ok && sbTr == tr {
							hasSuper = true
							sbLast := sb.Trait.Segments[len(sb.Trait.Segments)-1]
							if sbLast.Args != nil {
								for _, a := range sbLast.Args.Args {
									if r3BarePathName(a.Type) == uParam {
										matchesU = true
									}
								}
							}
						}
					}
					if hasSuper && !matchesU {
						ck.errorf(ce.Pos, "E0277", "the trait bound `Self: %s<%s>` is not satisfied", tr.Name, uParam)
						return
					}
				}
			}
		}
	}

	// Case C: `Trait::do_stuff({ fun(&mut *inner) })` where `inner: &mut *mut ()` (`suggestions__issue-101623.rs`).
	if len(ce.Args) == 1 && !ck.r3TraitHasBlanketImpl(tr) {
		var innerPtr *syntax.PtrType
		visitSyntax(ce.Args[0], func(n any) bool {
			if innerPtr != nil {
				return false
			}
			if re, ok := n.(*syntax.RefExpr); ok && re.Mut {
				if ue, ok := re.X.(*syntax.UnaryExpr); ok && ue.Op == "*" {
					if ipe, ok := ue.X.(*syntax.PathExpr); ok && ipe.Path != nil && len(ipe.Path.Segments) == 1 {
						if fbTy, ok := fieldBindings[ipe.Path.Segments[0].Name]; ok {
							if rt, ok := r3UnwrapParen(fbTy).(*syntax.RefType); ok {
								if pt, ok := r3UnwrapParen(rt.Elem).(*syntax.PtrType); ok {
									innerPtr = pt
									return false
								}
							}
						}
					}
				}
			}
			return true
		})
		if innerPtr != nil {
			// Check if `tr` has any impl for `*mut ...` or `*const ...`!
			hasPtrImpl := false
			for _, im := range tr.Impls {
				if im != nil && im.Item != nil {
					if _, isP := r3UnwrapParen(im.Item.SelfTy).(*syntax.PtrType); isP {
						hasPtrImpl = true
					}
				}
			}
			if !hasPtrImpl {
				ck.errorf(ce.Pos, "E0277", "the trait bound `*mut _: %s` is not satisfied", tr.Name)
				return
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Method-call Batch 4B checks

func (ck *checker) r3CheckBatch4BMethodE0277(mc *syntax.MethodCallExpr, fn *syntax.FnItem, curImpl *syntax.ImplItem, mod *Module, gens []*syntax.Generics, tyParams map[string]bool, varTypes map[string]syntax.Type, varInits map[string]syntax.Expr) {
	// M1: `not_clone.clone()` where `not_clone = async move || { ... z ... }` capturing non-Clone `z` (`not-clone-closure.rs`).
	if mc.Method == "clone" && len(mc.Args) == 0 {
		if rpe, ok := mc.Recv.(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 {
			if cl, ok := varInits[rpe.Path.Segments[0].Name].(*syntax.ClosureExpr); ok && cl.Move {
				for ident := range r3CollectReferencedIdents(cl.Body) {
					if initE, ok := varInits[ident]; ok {
						if td := ck.r3ExprConcreteUserTypeDefOrCallCtor(initE, mod, varTypes, nil); td != nil && td.Mod != nil && td.Mod.Crate != ck.in.g.std {
							if !ck.r3UserTypeImplementsClone(td) {
								ck.errorf(mc.Pos, "E0277", "the trait bound `%s: Clone` is not satisfied", td.Name)
								return
							}
						}
					}
				}
				// Also check FormatArgs / println!("{z:?}") macro tokens for captured non-Clone locals!
				for ident := range r3CollectMacroFormatIdents(cl.Body) {
					if initE, ok := varInits[ident]; ok {
						if td := ck.r3ExprConcreteUserTypeDefOrCallCtor(initE, mod, varTypes, nil); td != nil && td.Mod != nil && td.Mod.Crate != ck.in.g.std {
							if !ck.r3UserTypeImplementsClone(td) {
								ck.errorf(mc.Pos, "E0277", "the trait bound `%s: Clone` is not satisfied", td.Name)
								return
							}
						}
					}
				}
			}
		}
	}

	// M2: `foos.for_each(|foo| ...)` where `foos: impl Iterator<Item = dyn Foo>` (`closures__issue-111932.rs`).
	if mc.Method == "for_each" {
		if rpe, ok := mc.Recv.(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 {
			if pit, ok := r3UnwrapParen(varTypes[rpe.Path.Segments[0].Name]).(*syntax.ImplTraitType); ok {
				for _, b := range pit.Bounds {
					if b.Trait == nil || len(b.Trait.Segments) == 0 {
						continue
					}
					last := b.Trait.Segments[len(b.Trait.Segments)-1]
					if last.Name == "Iterator" && last.Args != nil {
						for _, a := range last.Args.Args {
							if a.AssocName == "Item" && a.Type != nil {
								if _, isDyn := r3UnwrapParen(a.Type).(*syntax.DynTraitType); isDyn {
									ck.errorf(mc.Pos, "E0277", "the size for values of type `dyn ...` cannot be known at compilation time")
									return
								}
							}
						}
					}
				}
			}
		}
	}

	// M3: `c.same_as(22)` / `22_i64.same_as(22)` where receiver implements trait for 2+ distinct int types (not `i32`)
	// (`traits__inheritance__repeated-supertrait-ambig.rs`).
	if len(mc.Args) == 1 {
		if lit, ok := mc.Args[0].(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && lit.Suffix == "" {
			if ck.r3RecvHasAmbigIntSupertraitForMethod(mc.Recv, mc.Method, mod, gens, varTypes) {
				ck.errorf(mc.Pos, "E0277", "the trait bound for `i32` is not satisfied")
				return
			}
		}
	}

	// M4: Chained GAT method call `input.fmap(f1).fmap(f2)` where `fmap<B>` requires `Self::Base<B>: Functor<B>`
	// and caller's where clause lacks `T::Base<C>: Functor<C>` (`typeck__method-chain-gats.rs`).
	if innerMC, ok := mc.Recv.(*syntax.MethodCallExpr); ok && innerMC.Method == mc.Method && fn.Sig.Ret != nil {
		if retPt, ok := r3UnwrapParen(fn.Sig.Ret).(*syntax.PathType); ok && retPt.Path != nil && !retPt.Path.Global && retPt.Path.QSelf == nil && len(retPt.Path.Segments) == 2 {
			tParam := retPt.Path.Segments[0].Name
			gatName := retPt.Path.Segments[1].Name
			if tyParams[tParam] && retPt.Path.Segments[1].Args != nil && len(retPt.Path.Segments[1].Args.Args) == 1 {
				cArg := r3BarePathName(retPt.Path.Segments[1].Args.Args[0].Type)
				if cArg != "" && tyParams[cArg] {
					// Check if `tParam`'s bound trait declares method `mc.Method` with `where Self::<gatName><B>: Trait<B>`.
					for _, b := range r3AllBoundsInStack(gens, tParam) {
						if b.Trait == nil {
							continue
						}
						var bEnt any
						ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
						tr, ok := bEnt.(*TraitDef)
						if !ok || tr == nil || tr.Item == nil {
							continue
						}
						for _, sub := range tr.Item.Items {
							mfn, ok := sub.(*syntax.FnItem)
							if !ok || mfn.Name != mc.Method {
								continue
							}
							needsSelfGatBound := false
							for _, w := range mfn.Sig.Generics.Where {
								if wpt, ok := r3UnwrapParen(w.Type).(*syntax.PathType); ok && wpt.Path != nil && len(wpt.Path.Segments) == 2 && wpt.Path.Segments[0].Name == "Self" && wpt.Path.Segments[1].Name == gatName {
									for _, wb := range w.Bounds {
										if wb.Trait != nil && len(wb.Trait.Segments) > 0 && wb.Trait.Segments[len(wb.Trait.Segments)-1].Name == tr.Name {
											needsSelfGatBound = true
										}
									}
								}
							}
							if needsSelfGatBound && !r3GenericsHasGATBound(gens, tParam, gatName, cArg, tr.Name) {
								ck.errorf(mc.Pos, "E0277", "the trait bound `%s::%s<%s>: %s<%s>` is not satisfied", tParam, gatName, cArg, tr.Name, cArg)
								return
							}
						}
					}
				}
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Binary-expr Batch 4B checks

func (ck *checker) r3CheckBatch4BBinaryE0277(be *syntax.BinaryExpr, curTrait *syntax.TraitItem, mod *Module, varTypes map[string]syntax.Type, varInits map[string]syntax.Expr) {
	// B1: `b + 3` where `b: Bob`, `impl<RHS: Scalar> Add<RHS> for Bob`, `Scalar` only implemented for floats (`block-result__issue-22645.rs`).
	if be.Op == "+" || be.Op == "-" || be.Op == "*" || be.Op == "/" {
		if lit, ok := be.R.(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && lit.Suffix == "" {
			var lhsTd *TypeDef
			if lpe, ok := be.L.(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 {
				if initE, ok := varInits[lpe.Path.Segments[0].Name]; ok {
					// `let b = Bob + 3.5;` -> follow LHS of `+` to `Bob`!
					if ibe, ok := initE.(*syntax.BinaryExpr); ok {
						lhsTd = ck.r3ExprConcreteUserTypeDef(ibe.L, mod, varTypes)
					} else {
						lhsTd = ck.r3ExprConcreteUserTypeDef(initE, mod, varTypes)
					}
				} else {
					lhsTd = ck.r3ExprConcreteUserTypeDef(be.L, mod, varTypes)
				}
			}
			if lhsTd != nil && lhsTd.Mod != nil && lhsTd.Mod.Crate != ck.in.g.std {
				opTrait := map[string]string{"+": "Add", "-": "Sub", "*": "Mul", "/": "Div"}[be.Op]
				if opTd := ck.r3LookupStdTrait(opTrait); opTd != nil {
					matched := 0
					allFailInt := true
					for _, im := range opTd.Impls {
						if im == nil || im.Item == nil || ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) != lhsTd {
							continue
						}
						matched++
						if im.Item.Trait != nil && len(im.Item.Trait.Segments) > 0 {
							tLast := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
							if tLast.Args != nil && len(tLast.Args.Args) == 1 {
								rhsParam := r3BarePathName(tLast.Args.Args[0].Type)
								if rhsParam != "" {
									failsInt := false
									for _, b := range r3AllBoundsForParam(&im.Item.Generics, rhsParam) {
										if b.Trait == nil {
											continue
										}
										var bEnt any
										ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil) })
										if reqTr, ok := bEnt.(*TraitDef); ok && reqTr != nil && reqTr.Mod != nil && reqTr.Mod.Crate != ck.in.g.std {
											if !ck.r3TraitHasAnyIntImpl(reqTr) && !ck.r3TraitHasBlanketImpl(reqTr) {
												failsInt = true
											}
										}
									}
									if !failsInt {
										allFailInt = false
									}
									continue
								}
							}
						}
						allFailInt = false
					}
					if matched > 0 && allFailInt {
						ck.errorf(be.Pos, "E0277", "cannot apply `%s` with `{integer}` to `%s`", be.Op, lhsTd.Name)
						return
					}
				}
			}
		}
	}

	// B2: `[0u8; ...] == Self::P` inside a trait where `Self::P: Self::A` (`failing_goal_with_repeat_expr_anon_const.rs`).
	if curTrait != nil && (be.Op == "==" || be.Op == "!=") {
		if _, isRepeat := be.L.(*syntax.ArrayRepeatExpr); isRepeat {
			if rpe, ok := be.R.(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 2 && rpe.Path.Segments[0].Name == "Self" {
				cName := rpe.Path.Segments[1].Name
				for _, sub := range curTrait.Items {
					if ci, ok := sub.(*syntax.ConstItem); ok && ci.Name == cName && ci.Type != nil {
						if r3SelfAssocName(ci.Type) != "" {
							ck.errorf(be.Pos, "E0277", "can't compare `[_; _]` with associated type")
							return
						}
					}
				}
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Batch 4B Small Helpers

func r3ParamRequiresNamedTrait(pTy syntax.Type, g *syntax.Generics, traitName string) bool {
	if pit, ok := r3UnwrapParen(pTy).(*syntax.ImplTraitType); ok {
		return r3BoundsHaveTraitName(pit.Bounds, traitName)
	}
	if pName := r3BarePathName(pTy); pName != "" && g != nil {
		return r3BoundsHaveTraitName(r3AllBoundsForParam(g, pName), traitName)
	}
	return false
}

func r3BoundsHaveTraitName(bs []syntax.Bound, name string) bool {
	for _, b := range bs {
		if !b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == name {
			return true
		}
	}
	return false
}

func r3ParamHasTraitNameInStack(gens []*syntax.Generics, param, name string) bool {
	return r3BoundsHaveTraitName(r3AllBoundsInStack(gens, param), name)
}

func (ck *checker) r3TypeHasSpecializedAutoImpl(td *TypeDef, autoName string) bool {
	autoTr := ck.r3LookupStdTrait(autoName)
	if autoTr == nil {
		return false
	}
	for _, im := range autoTr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) != td {
			continue
		}
		// Specialized if SelfTy has at least one concrete (non-param) generic argument like `Foo<u32, U>`!
		pt, ok := r3UnwrapParen(im.Item.SelfTy).(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			continue
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Args == nil {
			continue
		}
		for _, a := range last.Args.Args {
			if a.Type != nil && !r3IsBareImplTypeParam(a.Type, &im.Item.Generics) {
				return true
			}
		}
	}
	return false
}

func r3ParamIsImplInto(pTy syntax.Type, targetName string) bool {
	pit, ok := r3UnwrapParen(pTy).(*syntax.ImplTraitType)
	if !ok {
		return false
	}
	for _, b := range pit.Bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Name == "Into" && last.Args != nil && len(last.Args.Args) == 1 && r3BarePathName(last.Args.Args[0].Type) == targetName {
			return true
		}
	}
	return false
}

func r3ParamIsIntoIterBorrowStr(pTy syntax.Type) bool {
	pit, ok := r3UnwrapParen(pTy).(*syntax.ImplTraitType)
	if !ok {
		return false
	}
	for _, b := range pit.Bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Name != "IntoIterator" || last.Args == nil {
			continue
		}
		for _, a := range last.Args.Args {
			if a.AssocName == "Item" && a.Type != nil {
				if itemIT, ok := r3UnwrapParen(a.Type).(*syntax.ImplTraitType); ok {
					for _, ib := range itemIT.Bounds {
						if ib.Trait != nil && len(ib.Trait.Segments) > 0 {
							il := ib.Trait.Segments[len(ib.Trait.Segments)-1]
							if il.Name == "Borrow" && il.Args != nil && len(il.Args.Args) == 1 && r3BarePathName(il.Args.Args[0].Type) == "str" {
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

func r3ExprIsStringCtor(e syntax.Expr) bool {
	ce, ok := e.(*syntax.CallExpr)
	if !ok {
		return false
	}
	pe, ok := ce.Fn.(*syntax.PathExpr)
	return ok && pe.Path != nil && len(pe.Path.Segments) >= 2 && pe.Path.Segments[len(pe.Path.Segments)-2].Name == "String"
}

func (ck *checker) r3TypeAliasTargetFailsImplBounds(ta *TypeAlias) bool {
	// e.g. `type WrongImpl<T> = SafeImpl<T, RawImpl<T>>;` where `SafeImpl<T: ?Sized, A: Raw<T>>`
	// and `RawImpl<T>` ONLY implements `Raw<[T]>` (slice `[T]`, NOT bare `T`)!
	pt, ok := r3UnwrapParen(ta.Item.Type).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil || len(last.Args.Args) < 2 {
		return false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ta.Mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil || td.Item == nil {
		return false
	}
	ag := r3ItemGenerics(td.Item)
	if ag == nil {
		return false
	}
	var tyParams []syntax.GenericParam
	for _, p := range ag.Params {
		if p.Kind == syntax.TypeParam {
			tyParams = append(tyParams, p)
		}
	}
	var argTypes []syntax.Type
	for _, a := range last.Args.Args {
		if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
			argTypes = append(argTypes, a.Type)
		}
	}
	if len(tyParams) != len(argTypes) {
		return false
	}
	paramMap := map[string]syntax.Type{}
	for i, p := range tyParams {
		paramMap[p.Name] = argTypes[i]
	}
	for i, p := range tyParams {
		actualTd := ck.r3ResolvePathTypeDef(argTypes[i], ta.Mod)
		if actualTd == nil {
			continue
		}
		for _, b := range r3AllBoundsForParam(ag, p.Name) {
			if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
				continue
			}
			var trEnt any
			ck.quiet(func() { trEnt = ck.in.resolvePathIn(b.Trait, nsType, td.Mod, nil) })
			reqTr, ok := trEnt.(*TraitDef)
			if !ok || reqTr == nil || reqTr.Mod == nil || reqTr.Mod.Crate == ck.in.g.std {
				continue
			}
			bLast := b.Trait.Segments[len(b.Trait.Segments)-1]
			if bLast.Args == nil || len(bLast.Args.Args) != 1 {
				continue
			}
			reqArgParam := r3BarePathName(bLast.Args.Args[0].Type)
			actualReqArg := paramMap[reqArgParam]
			if actualReqArg == nil {
				continue
			}
			// Check if `actualReqArg` is a bare alias param `T` while EVERY impl of `reqTr` for `actualTd`
			// implements `reqTr<[T]>` (a slice, NOT bare `T`)!
			if r3BarePathName(actualReqArg) != "" && len(reqTr.Impls) > 0 {
				matched := 0
				allSliceOnly := true
				for _, im := range reqTr.Impls {
					if im == nil || im.Item == nil || ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) != actualTd {
						continue
					}
					matched++
					if im.Item.Trait != nil && len(im.Item.Trait.Segments) > 0 {
						imLast := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
						if imLast.Args != nil && len(imLast.Args.Args) == 1 {
							if _, isSlice := r3UnwrapParen(imLast.Args.Args[0].Type).(*syntax.SliceType); isSlice {
								continue
							}
						}
					}
					allSliceOnly = false
				}
				if matched > 0 && allSliceOnly {
					return true
				}
			}
		}
	}
	return false
}

func r3SelfAssocOrQSelfAssocName(t syntax.Type) string {
	if s := r3SelfAssocName(t); s != "" {
		return s
	}
	pt, ok := r3UnwrapParen(t).(*syntax.PathType)
	if ok && pt.Path != nil && pt.Path.QSelf != nil && r3IsSelfPathType(pt.Path.QSelf) && len(pt.Path.Segments) == 1 {
		return pt.Path.Segments[0].Name
	}
	return ""
}

func (ck *checker) r3UserTypeImplementsClone(td *TypeDef) bool {
	if td == nil || td.Item == nil {
		return true
	}
	if r3HasDerive(itemAttrs(td.Item), "Clone") || r3HasDerive(itemAttrs(td.Item), "Copy") {
		return true
	}
	if clTr := ck.r3LookupStdTrait("Clone"); clTr != nil {
		for _, im := range clTr.Impls {
			if im != nil && im.Item != nil && !im.Item.Negative && ck.r3ResolvePathTypeDef(im.Item.SelfTy, im.Mod) == td {
				return true
			}
		}
	}
	return false
}

func r3CollectMacroFormatIdents(node any) map[string]bool {
	out := map[string]bool{}
	visitSyntax(node, func(n any) bool {
		if me, ok := n.(*syntax.MacroCall); ok && me != nil {
			for _, tok := range me.Tokens {
				if tok.Kind == syntax.Str {
					// Scan `{ident` inside format string like `"{z:?}"`.
					s := tok.Text
					for i := 0; i < len(s); i++ {
						if s[i] == '{' {
							j := i + 1
							for j < len(s) && ((s[j] >= 'a' && s[j] <= 'z') || (s[j] >= 'A' && s[j] <= 'Z') || (s[j] >= '0' && s[j] <= '9') || s[j] == '_') {
								j++
							}
							if j > i+1 {
								out[s[i+1:j]] = true
							}
						}
					}
				}
			}
		}
		return true
	})
	return out
}

func (ck *checker) r3RecvHasAmbigIntSupertraitForMethod(recv syntax.Expr, methName string, mod *Module, gens []*syntax.Generics, varTypes map[string]syntax.Type) bool {
	// Check `c: &dyn CompareToInts` or `c: &C` (`C: CompareToInts`) where `CompareToInts: CompareTo<i64> + CompareTo<u64>`.
	checkTrait := func(tr *TraitDef) bool {
		if tr == nil || tr.Item == nil {
			return false
		}
		// Group supertraits by TraitDef and check if any supertrait defining `methName` appears with >=2 distinct int types (none `i32`).
		supArgs := map[*TraitDef]map[string]bool{}
		for _, sb := range tr.Item.Supertraits {
			if sb.Trait == nil || len(sb.Trait.Segments) == 0 {
				continue
			}
			var sbEnt any
			ck.quiet(func() { sbEnt = ck.in.resolvePathIn(sb.Trait, nsType, tr.Mod, nil) })
			sbTr, ok := sbEnt.(*TraitDef)
			if !ok || sbTr == nil || sbTr.Item == nil {
				continue
			}
			hasMeth := false
			for _, sub := range sbTr.Item.Items {
				if f, ok := sub.(*syntax.FnItem); ok && f.Name == methName {
					hasMeth = true
					break
				}
			}
			if !hasMeth {
				continue
			}
			sbLast := sb.Trait.Segments[len(sb.Trait.Segments)-1]
			if sbLast.Args != nil && len(sbLast.Args.Args) == 1 {
				argPrim := r3BarePathName(sbLast.Args.Args[0].Type)
				if r3IsIntPrim(argPrim) {
					if supArgs[sbTr] == nil {
						supArgs[sbTr] = map[string]bool{}
					}
					supArgs[sbTr][argPrim] = true
				}
			}
		}
		for _, prims := range supArgs {
			if len(prims) >= 2 && !prims["i32"] {
				return true
			}
		}
		return false
	}
	if rpe, ok := recv.(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 {
		rTy := r3StripRefs(varTypes[rpe.Path.Segments[0].Name])
		if dt, ok := r3UnwrapParen(rTy).(*syntax.DynTraitType); ok {
			for _, b := range dt.Bounds {
				if b.Trait != nil {
					var bEnt any
					ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
					if btr, ok := bEnt.(*TraitDef); ok && checkTrait(btr) {
						return true
					}
				}
			}
		}
		if pName := r3BarePathName(rTy); pName != "" {
			for _, b := range r3AllBoundsInStack(gens, pName) {
				if b.Trait != nil {
					var bEnt any
					ck.quiet(func() { bEnt = ck.in.resolvePathIn(b.Trait, nsType, mod, nil) })
					if btr, ok := bEnt.(*TraitDef); ok && checkTrait(btr) {
						return true
					}
				}
			}
		}
	}
	return false
}

func r3IsIntPrim(s string) bool {
	switch s {
	case "i8", "i16", "i32", "i64", "i128", "isize", "u8", "u16", "u32", "u64", "u128", "usize":
		return true
	}
	return false
}

func (ck *checker) r3TraitHasAnyIntImpl(tr *TraitDef) bool {
	for _, im := range tr.Impls {
		if im == nil || im.Item == nil || im.Item.Negative {
			continue
		}
		if r3IsIntPrim(r3BarePathName(im.Item.SelfTy)) {
			return true
		}
	}
	return false
}

func r3GenericsHasGATBound(gens []*syntax.Generics, param, gat, arg, trName string) bool {
	for _, g := range gens {
		if g == nil {
			continue
		}
		for _, w := range g.Where {
			if wpt, ok := r3UnwrapParen(w.Type).(*syntax.PathType); ok && wpt.Path != nil && len(wpt.Path.Segments) == 2 && wpt.Path.Segments[0].Name == param && wpt.Path.Segments[1].Name == gat {
				if wpt.Path.Segments[1].Args != nil && len(wpt.Path.Segments[1].Args.Args) == 1 && r3BarePathName(wpt.Path.Segments[1].Args.Args[0].Type) == arg {
					for _, b := range w.Bounds {
						if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == trName {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func r3TypeHasElidedADTArgLifetime(t syntax.Type, mod *Module, ck *checker) bool {
	inner := r3StripRefs(t)
	pt, ok := r3UnwrapParen(inner).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return false
	}
	if !r3PathHasElidedLifetimeArg(pt.Path) {
		return false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, mod, nil) })
	td, ok := ent.(*TypeDef)
	return ok && td != nil && td.Item != nil && r3CountLifetimeParams(r3ItemGenerics(td.Item)) > 0
}

func r3TypeHasNamedADTArgLifetime(t syntax.Type, gens []*syntax.Generics) bool {
	inner := r3StripRefs(t)
	pt, ok := r3UnwrapParen(inner).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil {
		return false
	}
	for _, a := range last.Args.Args {
		if a.Lifetime != "" && a.Lifetime != "'_" && a.Lifetime != "'static" {
			return r3TypeMentionsNamedLifetime(inner, gens)
		}
	}
	return false
}

func r3ParamHasHRTBFnOverSelfProj(gens []*syntax.Generics, param string) bool {
	for _, b := range r3AllBoundsInStack(gens, param) {
		if len(b.ForLifetimes) > 0 && b.Trait != nil && len(b.Trait.Segments) > 0 {
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if (last.Name == "Fn" || last.Name == "FnMut" || last.Name == "FnOnce") && last.Args != nil && last.Args.Paren && len(last.Args.Inputs) == 1 {
				if qpt, ok := r3UnwrapParen(last.Args.Inputs[0]).(*syntax.PathType); ok && qpt.Path != nil && qpt.Path.QSelf != nil && r3IsSelfPathType(qpt.Path.QSelf) {
					return true
				}
			}
		}
	}
	return false
}

func r3ParamHasHRTBFnOverParamProj(g *syntax.Generics, param string) bool {
	if g == nil || param == "" {
		return false
	}
	for _, b := range r3AllBoundsForParam(g, param) {
		if len(b.ForLifetimes) > 0 && b.Trait != nil && len(b.Trait.Segments) > 0 {
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if (last.Name == "Fn" || last.Name == "FnMut" || last.Name == "FnOnce") && last.Args != nil && last.Args.Paren && len(last.Args.Inputs) == 1 {
				if qpt, ok := r3UnwrapParen(last.Args.Inputs[0]).(*syntax.PathType); ok && qpt.Path != nil && qpt.Path.QSelf != nil && !r3IsSelfPathType(qpt.Path.QSelf) {
					return true
				}
			}
		}
	}
	return false
}
