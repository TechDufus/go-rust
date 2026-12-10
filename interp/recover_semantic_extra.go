package interp

import (
	"github.com/TechDufus/go-rust/syntax"
)

// checkRecoverSemanticExtra runs general, sound semantic checks that also fire
// after syntax-error recovery (and on clean code where existing passes skipped
// them): tuple-struct/variant pattern arity, generic args on primitive path
// patterns, Vec::from_iter(()), unconstrained closures, unannotated rest-pat
// lets, range-end mismatches, edition-2018+ `use ::local_mod::...`, non-unit
// `Self` patterns, QSelf slice/tuple associated patterns, and malformed
// expression `#[cfg]`/`#[cfg_attr]` attributes.
func (ck *checker) checkRecoverSemanticExtra(f *syntax.File) {
	if f == nil {
		return
	}
	ck.rsCheckTupleStructPatArityE0023(f)
	ck.rsCheckPathPatBuiltinArgsE0109(f)
	ck.rsCheckCollectMapUnitE0277(f)
	ck.rsCheckUnconstrainedClosureE0282(f)
	ck.rsCheckRestPatLetE0282(f)
	ck.rsCheckRangeEndMismatchE0308(f)
	ck.rsCheckGlobalLocalModUseE0432(f)
	ck.rsCheckSelfUnitPatE0533(f)
	ck.rsCheckQSelfAssocPatE0599(f)
	ck.rsCheckExprAttrShapeE0539(f)
}

// rsVisitLive walks AST node root, skipping any item or let statement whose
// `#[cfg(...)]` attributes evaluate to false.
func (ck *checker) rsVisitLive(root any, fn func(any) bool) {
	visitSyntax(root, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		if ls, ok := n.(*syntax.LetStmt); ok && !ck.in.cfgAttrs(ls.Attrs) {
			return false
		}
		return fn(n)
	})
}

// ---------------------------------------------------------------------------
// 1. E0023: TupleStructPat arity mismatch (including prelude Some/Ok/Err)

func (ck *checker) rsCheckTupleStructPatArityE0023(f *syntax.File) {
	preludeArity := map[string]int{
		"Some": 1,
		"Ok":   1,
		"Err":  1,
	}
	ck.wcWalkModItems(ck.mod, f.Items, func(m *Module, it syntax.Item) {
		ck.visitScoped(m, it, func(m *Module, n any) bool {
			if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
				return false
			}
			if ls, ok := n.(*syntax.LetStmt); ok && !ck.in.cfgAttrs(ls.Attrs) {
				return false
			}
			tp, ok := n.(*syntax.TupleStructPat)
			if !ok || tp.Path == nil || tp.Path.QSelf != nil || len(tp.Path.Segments) == 0 || tp.Path.Pos.Line == 0 {
				return true
			}
			hasRest := false
			nonRest := 0
			for _, el := range tp.Elems {
				if _, isRest := el.(*syntax.RestPat); isRest {
					hasRest = true
				} else {
					nonRest++
				}
			}
			errPos := tp.Path.Pos
			if len(tp.Elems) > 0 {
				if p0 := patStart(tp.Elems[0]); p0.Line > 0 {
					errPos = p0
				}
			}
			var def *TypeDef
			var variant *VariantDef
			ck.quiet(func() { def, variant, _ = ck.in.resolveStructPath(tp.Path, &Frame{mod: m}) })
			if variant != nil && variant.Kind == syntax.TupleFields {
				want := len(variant.Fields)
				if (!hasRest && nonRest != want) || (hasRest && nonRest > want) {
					ck.errorf(errPos, "E0023", "this pattern has %d field(s), but the corresponding tuple variant has %d field(s)", nonRest, want)
				}
				return true
			}
			if variant == nil && def != nil && def.Kind == TDStruct && def.SKind == syntax.TupleFields {
				want := len(def.Fields)
				if (!hasRest && nonRest != want) || (hasRest && nonRest > want) {
					ck.errorf(errPos, "E0023", "this pattern has %d field(s), but the corresponding tuple struct has %d field(s)", nonRest, want)
				}
				return true
			}
			// Fallback for prelude variants `Some`/`Ok`/`Err` or `Option::Some`/`Result::Ok`/`Result::Err`
			// when not shadowed in the module.
			if def == nil && variant == nil && !tp.Path.Global {
				segs := tp.Path.Segments
				want := -1
				if len(segs) == 1 {
					if a, ok := preludeArity[segs[0].Name]; ok {
						if ck.in.lookupName(m, segs[0].Name, nsValue) == nil && ck.in.lookupName(m, segs[0].Name, nsType) == nil {
							want = a
						}
					}
				} else if len(segs) == 2 {
					if (segs[0].Name == "Option" && segs[1].Name == "Some") ||
						(segs[0].Name == "Result" && (segs[1].Name == "Ok" || segs[1].Name == "Err")) {
						if ck.in.lookupName(m, segs[0].Name, nsType) == nil {
							want = 1
						}
					}
				}
				if want >= 0 && ((!hasRest && nonRest != want) || (hasRest && nonRest > want)) {
					ck.errorf(errPos, "E0023", "this pattern has %d field(s), but the corresponding tuple variant has %d field(s)", nonRest, want)
				}
			}
			return true
		})
	})
}

// ---------------------------------------------------------------------------
// 2. E0109: Type or const generic arguments on builtin primitive in PathPat

func (ck *checker) rsCheckPathPatBuiltinArgsE0109(f *syntax.File) {
	ck.wcWalkModItems(ck.mod, f.Items, func(m *Module, it syntax.Item) {
		ck.rsVisitLive(it, func(n any) bool {
			pp, ok := n.(*syntax.PathPat)
			if !ok || pp.Path == nil || pp.Path.Global || pp.Path.QSelf != nil || len(pp.Path.Segments) == 0 {
				return true
			}
			seg := pp.Path.Segments[0]
			if !primitiveTypeNames[seg.Name] || seg.Args == nil || seg.Args.Paren {
				return true
			}
			hasTyOrConst := false
			for _, a := range seg.Args.Args {
				if a.Type != nil || a.Const != nil {
					hasTyOrConst = true
					break
				}
			}
			if !hasTyOrConst {
				return true
			}
			// Make sure no user item in module shadows the builtin primitive name.
			if d := ck.in.lookupName(m, seg.Name, nsType); d != nil {
				if td, ok := d.(*TypeDef); ok && td.Mod != nil && td.Mod.Crate == ck.in.g.main {
					return true
				}
				if md, ok := d.(*Module); ok && md.Crate == ck.in.g.main {
					return true
				}
				if ta, ok := d.(*TypeAlias); ok && ta.Mod != nil && ta.Mod.Crate == ck.in.g.main {
					return true
				}
			}
			if d := ck.in.lookupName(m, seg.Name, nsValue); d != nil {
				if fd, ok := d.(*FnDef); ok && fd.Mod != nil && fd.Mod.Crate == ck.in.g.main {
					return true
				}
			}
			ck.errorf(seg.Pos, "E0109", "const and type arguments are not allowed on builtin type `%s`", seg.Name)
			return true
		})
	})
}

// ---------------------------------------------------------------------------
// 3. E0277: `let x: Vec<NonUnit> = ...map(|...| {}).collect()`

func (ck *checker) rsCheckCollectMapUnitE0277(f *syntax.File) {
	// Skip if the crate defines a custom `fn map` or shadows `Vec`.
	hasUserMap := false
	hasUserVec := false
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.FnItem:
			if x.Name == "map" {
				hasUserMap = true
			}
		case *syntax.StructItem:
			if x.Name == "Vec" {
				hasUserVec = true
			}
		case *syntax.EnumItem:
			if x.Name == "Vec" {
				hasUserVec = true
			}
		case *syntax.TypeAliasItem:
			if x.Name == "Vec" {
				hasUserVec = true
			}
		}
		return !hasUserMap && !hasUserVec
	})
	if hasUserMap || hasUserVec {
		return
	}
	ck.rsVisitLive(f, func(n any) bool {
		ls, ok := n.(*syntax.LetStmt)
		if !ok || ls.Type == nil || ls.Init == nil {
			return true
		}
		// Check target type is `Vec<Elem>` where Elem cannot unify with `()`.
		pt, ok := unparenType(ls.Type).(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
			return true
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Name != "Vec" || last.Args == nil || last.Args.Paren || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
			return true
		}
		elemTy := unparenType(last.Args.Args[0].Type)
		nonUnit := false
		switch et := elemTy.(type) {
		case *syntax.TupleType:
			nonUnit = len(et.Elems) > 0
		case *syntax.PathType:
			if et.Path != nil && !et.Path.Global && et.Path.QSelf == nil && len(et.Path.Segments) == 1 && primitiveTypeNames[et.Path.Segments[0].Name] {
				nonUnit = true
			}
		}
		if !nonUnit {
			return true
		}
		// Check init is `...map(|...| <unit_body>).collect()`.
		col, ok := unparenExpr(ls.Init).(*syntax.MethodCallExpr)
		if !ok || col.Method != "collect" || len(col.Args) != 0 {
			return true
		}
		mp, ok := unparenExpr(col.Recv).(*syntax.MethodCallExpr)
		if !ok || mp.Method != "map" || len(mp.Args) != 1 {
			return true
		}
		cl, ok := unparenExpr(mp.Args[0]).(*syntax.ClosureExpr)
		if !ok || cl.Ret != nil || cl.Async || !rsBlockReturnsUnit(cl.Body) {
			return true
		}
		ck.errorf(col.Pos, "E0277", "a value of type `Vec<...>` cannot be built from an iterator over elements of type `()`")
		return true
	})
}

// rsBlockReturnsUnit reports whether e is a block expression that definitely
// evaluates to `()` (no tail expression, and no `return expr` returning a
// non-unit value inside the block).
func rsBlockReturnsUnit(e syntax.Expr) bool {
	b, ok := unparenExpr(e).(*syntax.BlockExpr)
	if !ok || b.Async || b.Try {
		return false
	}
	if len(b.Stmts) > 0 {
		if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
			return false
		}
		// Guard against macros that might expand to a tail expression.
		if _, ok := b.Stmts[len(b.Stmts)-1].(*syntax.MacroStmt); ok {
			return false
		}
	}
	hasValReturn := false
	visitSyntax(b, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ClosureExpr, *syntax.FnItem:
			return false
		case *syntax.ReturnExpr:
			if x.X != nil {
				hasValReturn = true
				return false
			}
		}
		return !hasValReturn
	})
	return !hasValReturn
}

// ---------------------------------------------------------------------------
// 4. E0282: Unconstrained closure in discarded statement or `[cl].len()`

func (ck *checker) rsCheckUnconstrainedClosureE0282(f *syntax.File) {
	checkClosure := func(cl *syntax.ClosureExpr) {
		if cl == nil || len(cl.Params) == 0 {
			return
		}
		for _, p := range cl.Params {
			infPos, hasInf := rsTypeInferPos(p.Type)
			if p.Type != nil && !hasInf {
				continue
			}
			if rsClosurePatUnconstrained(p.Pat, cl.Body) {
				pos := infPos
				if pos.Line == 0 {
					pos = patStart(p.Pat)
				}
				if pos.Line == 0 {
					pos = cl.Pos
				}
				dup := false
				for _, er := range ck.errs {
					if er.Code == "E0282" && er.Pos.Line == pos.Line {
						dup = true
						break
					}
				}
				if !dup {
					ck.errorf(pos, "E0282", "type annotations needed")
				}
				return
			}
		}
	}
	ck.rsVisitLive(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ExprStmt:
			if x.Semi {
				if cl, ok := unparenExpr(x.Expr).(*syntax.ClosureExpr); ok {
					checkClosure(cl)
				}
			}
		case *syntax.MethodCallExpr:
			if x.Method == "len" && len(x.Args) == 0 {
				switch arr := unparenExpr(x.Recv).(type) {
				case *syntax.ArrayExpr:
					for _, el := range arr.Elems {
						if cl, ok := unparenExpr(el).(*syntax.ClosureExpr); ok {
							checkClosure(cl)
						}
					}
				case *syntax.ArrayRepeatExpr:
					if cl, ok := unparenExpr(arr.Elem).(*syntax.ClosureExpr); ok {
						checkClosure(cl)
					}
				}
			}
		}
		return true
	})
}

func rsTypeInferPos(t syntax.Type) (syntax.Pos, bool) {
	if t == nil {
		return syntax.Pos{}, false
	}
	var pos syntax.Pos
	found := false
	visitSyntax(t, func(n any) bool {
		if inf, ok := n.(*syntax.InferType); ok {
			pos = inf.Pos
			found = true
			return false
		}
		return !found
	})
	return pos, found
}

func rsClosurePatUnconstrained(p syntax.Pat, body syntax.Expr) bool {
	for {
		switch x := p.(type) {
		case *syntax.ParenPat:
			p = x.Elem
			continue
		case *syntax.RefPat:
			p = x.Elem
			continue
		case *syntax.WildPat:
			return true
		case *syntax.IdentPat:
			if x.Sub != nil {
				return false
			}
			// Check whether the identifier is referenced in the closure body.
			used := false
			visitSyntax(body, func(n any) bool {
				switch y := n.(type) {
				case *syntax.PathExpr:
					if y.Path != nil && !y.Path.Global && y.Path.QSelf == nil && len(y.Path.Segments) == 1 && y.Path.Segments[0].Name == x.Name {
						used = true
						return false
					}
				case *syntax.MacroExpr, *syntax.MacroStmt:
					// A macro invocation might mention the binding.
					used = true
					return false
				}
				return !used
			})
			return !used
		}
		return false
	}
}

// ---------------------------------------------------------------------------
// 5. E0282: Unannotated, uninitialized `let x @ ..;`

func (ck *checker) rsCheckRestPatLetE0282(f *syntax.File) {
	ck.rsVisitLive(f, func(n any) bool {
		ls, ok := n.(*syntax.LetStmt)
		if !ok || ls.Type != nil || ls.Init != nil {
			return true
		}
		if ip, ok := ls.Pat.(*syntax.IdentPat); ok && ip.Sub != nil {
			if _, isRest := ip.Sub.(*syntax.RestPat); isRest {
				ck.errorf(ip.Pos, "E0282", "type annotations needed")
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 6. E0308: RangeExpr with mismatched literal vs nested range end (`0..=..e`)

func (ck *checker) rsCheckRangeEndMismatchE0308(f *syntax.File) {
	isScalarLit := func(e syntax.Expr) bool {
		u := unparenExpr(e)
		if un, ok := u.(*syntax.UnaryExpr); ok && un.Op == "-" {
			u = unparenExpr(un.X)
		}
		_, ok := u.(*syntax.LitExpr)
		return ok
	}
	isRange := func(e syntax.Expr) bool {
		_, ok := unparenExpr(e).(*syntax.RangeExpr)
		return ok
	}
	ck.rsVisitLive(f, func(n any) bool {
		re, ok := n.(*syntax.RangeExpr)
		if !ok || re.Lo == nil || re.Hi == nil {
			return true
		}
		if (isScalarLit(re.Lo) && isRange(re.Hi)) || (isRange(re.Lo) && isScalarLit(re.Hi)) {
			ck.errorf(startPos(re.Hi), "E0308", "mismatched types: expected range endpoint of matching type")
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 7. E0432: Edition 2018+ `use ::local_mod::...` referring to a crate-root mod

func (ck *checker) rsCheckGlobalLocalModUseE0432(f *syntax.File) {
	if ck.in.g.edition != 0 && ck.in.g.edition < syntax.Edition2018 {
		return
	}
	if !ck.hasRootMain() {
		return
	}
	localMods := map[string]bool{}
	for _, it := range f.Items {
		if m, ok := it.(*syntax.ModItem); ok && m.Inline && ck.in.cfgAttrs(m.Attrs) {
			localMods[m.Name] = true
		}
	}
	if len(localMods) == 0 {
		return
	}
	for _, it := range f.Items {
		ui, ok := it.(*syntax.UseItem)
		if !ok || ui.Tree == nil || !ck.in.cfgAttrs(ui.Attrs) {
			continue
		}
		// Global `use ::foo::...` encodes leading `::` as Path[0] == "".
		if len(ui.Tree.Path) >= 2 && ui.Tree.Path[0] == "" {
			first := ui.Tree.Path[1]
			switch first {
			case "", "std", "core", "alloc", "proc_macro", "test", "crate", "self", "super":
				continue
			}
			if !ck.hasExternCrate(first) && localMods[first] {
				pos := ui.Pos
				if len(ui.Tree.SegPos) >= 2 && ui.Tree.SegPos[1].Line > 0 {
					pos = ui.Tree.SegPos[1]
				}
				ck.errorf(pos, "E0432", "unresolved import `%s`", first)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// 8. E0533: `Self` unit pattern in inherent impl of a non-unit struct

func (ck *checker) rsCheckSelfUnitPatE0533(f *syntax.File) {
	ck.wcWalkModItems(ck.mod, f.Items, func(m *Module, it syntax.Item) {
		im, ok := it.(*syntax.ImplItem)
		if !ok || im.Trait != nil || im.SelfTy == nil || !ck.in.cfgAttrs(im.Attrs) {
			return
		}
		pt, ok := unparenType(im.SelfTy).(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil {
			return
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, m, nil) })
		td, ok := ent.(*TypeDef)
		if !ok || td == nil || td.Kind != TDStruct || td.SKind == syntax.UnitStruct {
			return
		}
		for _, sub := range im.Items {
			ck.rsVisitLive(sub, func(n any) bool {
				switch x := n.(type) {
				case *syntax.ImplItem, *syntax.TraitItem, *syntax.StructItem, *syntax.EnumItem, *syntax.ModItem:
					return false
				case *syntax.PathPat:
					if x.Path != nil && !x.Path.Global && x.Path.QSelf == nil && len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == "Self" {
						ck.errorf(x.Path.Pos, "E0533", "expected unit struct, found self constructor `Self`")
					}
				}
				return true
			})
		}
	})
}

// ---------------------------------------------------------------------------
// 9. E0599: `<[T]>::Assoc` / `<(T, ...)>::Assoc` in pattern without matching trait const

func (ck *checker) rsCheckQSelfAssocPatE0599(f *syntax.File) {
	// Collect all trait associated constant names defined anywhere in the crate.
	traitConsts := map[string]bool{}
	hasExtUse := false
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.TraitItem:
			for _, sub := range x.Items {
				if ci, ok := sub.(*syntax.ConstItem); ok {
					traitConsts[ci.Name] = true
				}
			}
		case *syntax.UseItem:
			if x.Tree != nil && x.Tree.Glob {
				hasExtUse = true
			}
		}
		return true
	})
	ck.rsVisitLive(f, func(n any) bool {
		pp, ok := n.(*syntax.PathPat)
		if !ok || pp.Path == nil || pp.Path.QSelf == nil || pp.Path.QTrait != nil || len(pp.Path.Segments) != 1 {
			return true
		}
		name := pp.Path.Segments[0].Name
		if traitConsts[name] || hasExtUse {
			return true
		}
		switch unparenType(pp.Path.QSelf).(type) {
		case *syntax.SliceType, *syntax.TupleType, *syntax.ArrayType:
			ck.errorf(pp.Path.Segments[0].Pos, "E0599", "no associated function or constant named `%s` found in the current scope", name)
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 10. E0539: Malformed `#[cfg]` / `#[cfg_attr]` attached to expressions

func (ck *checker) rsCheckExprAttrShapeE0539(f *syntax.File) {
	for _, a := range f.ExprAttrList {
		if a.Path == "cfg" || a.Path == "cfg_attr" {
			ck.attrShape(a)
		}
	}
}

func (ck *checker) scopeHasUnresolvedGlob() bool {
	for scope := ck.mod; scope != nil; scope = scope.Parent {
		if len(scope.Globs) > 0 {
			return true
		}
		if !scope.isBlock {
			break
		}
	}
	return false
}

// rangePatDefinitelyRefutableInt reports whether an integer range pattern p
// cannot cover the full domain of ANY Rust integer type (e.g. `..=0` always
// leaves `1..=i8::MAX` uncovered, and `1..` always leaves `0` uncovered).
func rangePatDefinitelyRefutableInt(p *syntax.RangePat) bool {
	if p == nil {
		return false
	}
	intLit := func(e syntax.Expr) (int64, bool) {
		if e == nil {
			return 0, false
		}
		u := unparenExpr(e)
		neg := false
		if un, ok := u.(*syntax.UnaryExpr); ok && un.Op == "-" {
			neg = true
			u = unparenExpr(un.X)
		}
		le, ok := u.(*syntax.LitExpr)
		if !ok || le.Kind != syntax.LitInt || !le.UOK || le.U > 1<<30 {
			return 0, false
		}
		v := int64(le.U)
		if neg {
			v = -v
		}
		return v, true
	}
	if p.Hi != nil {
		if v, ok := intLit(p.Hi); ok && v < 127 {
			return p.Lo == nil || func() bool { _, ok := intLit(p.Lo); return ok }()
		}
	}
	if p.Lo != nil {
		if v, ok := intLit(p.Lo); ok && v > 0 {
			return p.Hi == nil || func() bool { _, ok := intLit(p.Hi); return ok }()
		}
	}
	return false
}
