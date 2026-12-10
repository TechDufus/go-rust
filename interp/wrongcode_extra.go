package interp

import (
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// stdPtrMethods are inherent methods of `*const T` / `*mut T` in core/std,
// used to distinguish E0615 (method, not a field) from E0609 on raw pointers.
var stdPtrMethods = words(
	"is_null cast cast_const cast_mut addr with_addr map_addr " +
		"as_ref as_mut as_uninit_ref as_uninit_mut as_uninit_slice as_uninit_slice_mut " +
		"offset wrapping_offset byte_offset wrapping_byte_offset " +
		"offset_from byte_offset_from sub_ptr " +
		"add wrapping_add byte_add wrapping_byte_add " +
		"sub wrapping_sub byte_sub wrapping_byte_sub " +
		"read read_volatile read_unaligned " +
		"write write_volatile write_unaligned write_bytes " +
		"copy_to copy_to_nonoverlapping copy_from copy_from_nonoverlapping " +
		"drop_in_place replace swap align_offset is_aligned is_aligned_to " +
		"len is_empty as_ptr as_mut_ptr",
)

// rangePatIsE0029 reports whether a mismatched RangePat against non-numeric
// target type r should emit E0029 ("only char and numeric types are allowed
// in range patterns") rather than E0308 ("mismatched types").
func rangePatIsE0029(p *syntax.RangePat, r *term) bool {
	isBadLit := func(e syntax.Expr) bool {
		if e == nil {
			return false
		}
		l, ok := unparenExpr(e).(*syntax.LitExpr)
		if !ok {
			return false
		}
		return l.Kind == syntax.LitStr || l.Kind == syntax.LitByteStr || l.Kind == syntax.LitBool || l.Kind == syntax.LitCStr
	}
	isNumOrCharLit := func(e syntax.Expr) bool {
		if e == nil {
			return false
		}
		e = unparenExpr(e)
		if u, ok := e.(*syntax.UnaryExpr); ok && u.Op == "-" {
			e = unparenExpr(u.X)
		}
		l, ok := e.(*syntax.LitExpr)
		if !ok {
			return false
		}
		return l.Kind == syntax.LitInt || l.Kind == syntax.LitFloat || l.Kind == syntax.LitChar || l.Kind == syntax.LitByte
	}
	if isBadLit(p.Lo) || isBadLit(p.Hi) {
		return true
	}
	if isNumOrCharLit(p.Lo) || isNumOrCharLit(p.Hi) {
		return false
	}
	// Tuple/array/slice/ptr with a const path endpoint (e.g. `const PAT: u8 = 1; match (0, 1) { (PAT..) => {} }`)
	// is E0308; a nominal non-numeric type like `String`/`str`/`bool` with a path endpoint (e.g. `Zero::ZERO..=Zero::ZERO`) is E0029.
	return r.k == tCon && r.def != nil && (r.def == strDef || r.def == stringDef || r.def == boolDef || r.def.Kind == TDStruct || r.def.Kind == TDEnum)
}

// constParamCount returns the number of const generic parameters in g.
func constParamCount(g *syntax.Generics) int {
	n := 0
	for _, p := range g.Params {
		if p.Kind == syntax.ConstParam {
			n++
		}
	}
	return n
}

// implTraitParamCount counts APIT (`impl Trait`) occurrences in function
// parameter types of sig (excluding return type RPIT and `fn(...)` pointers).
func implTraitParamCount(sig *syntax.FnSig) int {
	n := 0
	for _, p := range sig.Params {
		if p.Type == nil {
			continue
		}
		visitSyntax(p.Type, func(node any) bool {
			switch node.(type) {
			case *syntax.FnPtrType:
				return false
			case *syntax.ImplTraitType:
				n++
				return true
			}
			return true
		})
	}
	return n
}

// reprAlignInvalid reports whether the argument token to `#[repr(align(X))]`
// or `#[repr(packed(X))]` is an invalid alignment value (E0589): not an
// unsuffixed power-of-two integer in [1, 2^29].
func reprAlignInvalid(tok syntax.Token) bool {
	if tok.Kind != syntax.Int {
		return true
	}
	txt := strings.ReplaceAll(tok.Text, "_", "")
	for i := 0; i < len(txt); i++ {
		c := txt[i]
		if c >= '0' && c <= '9' {
			continue
		}
		if i == 1 && txt[0] == '0' && (c == 'x' || c == 'X' || c == 'o' || c == 'O' || c == 'b' || c == 'B') {
			continue
		}
		if len(txt) >= 2 && txt[0] == '0' && (txt[1] == 'x' || txt[1] == 'X') && ((c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			continue
		}
		return true
	}
	v, err := strconv.ParseUint(txt, 0, 64)
	if err != nil || v == 0 || (v&(v-1)) != 0 || v > (1<<29) {
		return true
	}
	return false
}

// checkAssocTypeUnderscoreLt reports E0637 when an impl associated type
// definition uses `'_` outside a `fn(...)` or `for<...>` higher-ranked binder.
func (ck *checker) checkAssocTypeUnderscoreLt(t syntax.Type) {
	if t == nil {
		return
	}
	var walk func(n syntax.Type)
	walk = func(n syntax.Type) {
		switch x := n.(type) {
		case nil:
		case *syntax.RefType:
			if x.Lifetime == "'_" && x.LtPos.Line > 0 {
				ck.errorf(x.LtPos, "E0637", "`'_` cannot be used here")
			}
			walk(x.Elem)
		case *syntax.PtrType:
			walk(x.Elem)
		case *syntax.SliceType:
			walk(x.Elem)
		case *syntax.ArrayType:
			walk(x.Elem)
		case *syntax.ParenType:
			walk(x.Elem)
		case *syntax.TupleType:
			for _, el := range x.Elems {
				walk(el)
			}
		case *syntax.PathType:
			if x.Path == nil {
				return
			}
			if x.Path.QSelf != nil {
				walk(x.Path.QSelf)
			}
			for _, seg := range x.Path.Segments {
				if seg.Args == nil {
					continue
				}
				for _, a := range seg.Args.Args {
					if a.Lifetime == "'_" && a.LtPos.Line > 0 {
						ck.errorf(a.LtPos, "E0637", "`'_` cannot be used here")
					}
					walk(a.Type)
				}
			}
		case *syntax.FnPtrType:
			// `'_` inside `fn(&'_ T)` is allowed (higher-ranked elision).
		}
	}
	walk(t)
}

// checkGenericDefaultForwardRef reports E0128 when generic parameter i's
// default type references itself or any parameter declared after it.
func (ck *checker) checkGenericDefaultForwardRef(g *syntax.Generics, idx int) {
	p := g.Params[idx]
	if p.Default == nil {
		return
	}
	later := map[string]bool{}
	for j := idx; j < len(g.Params); j++ {
		if g.Params[j].Kind != syntax.LifetimeParam && g.Params[j].Name != "" {
			later[g.Params[j].Name] = true
		}
	}
	if len(later) == 0 {
		return
	}
	reported := false
	visitSyntax(p.Default, func(n any) bool {
		if reported {
			return false
		}
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && !pt.Path.Global && len(pt.Path.Segments) > 0 {
			name := pt.Path.Segments[0].Name
			if later[name] && pt.Path.Pos.Line > 0 {
				ck.errorf(pt.Path.Pos, "E0128", "generic parameter defaults cannot reference parameters before they are declared")
				reported = true
				return false
			}
		}
		return true
	})
}

// checkConstParamTypeGenericDep reports E0770 when a const generic parameter's
// type depends on another generic parameter of the same item or enclosing scope.
func (ck *checker) checkConstParamTypeGenericDep(g *syntax.Generics, p syntax.GenericParam) {
	if p.Type == nil {
		return
	}
	params := map[string]bool{}
	for _, gp := range g.Params {
		if gp.Name != "" && gp.Name != p.Name {
			params[gp.Name] = true
		}
	}
	for _, gn := range ck.generics {
		if gn != p.Name {
			params[gn] = true
		}
	}
	for _, ln := range ck.ltScope {
		params[ln] = true
	}
	reported := false
	visitSyntax(p.Type, func(n any) bool {
		if reported {
			return false
		}
		switch x := n.(type) {
		case *syntax.PathType:
			if x.Path != nil && x.Path.QSelf == nil && !x.Path.Global && len(x.Path.Segments) == 1 {
				name := x.Path.Segments[0].Name
				if (params[name] || name == "Self") && x.Path.Pos.Line > 0 {
					ck.errorf(x.Path.Pos, "E0770", "the type of const parameters must not depend on other generic parameters")
					reported = true
					return false
				}
			}
		case *syntax.RefType:
			if x.Lifetime != "" && x.Lifetime != "'static" && params[x.Lifetime] && x.LtPos.Line > 0 {
				ck.errorf(x.LtPos, "E0770", "the type of const parameters must not depend on other generic parameters")
				reported = true
				return false
			}
		}
		return true
	})
}

// checkWrongCodeExtra runs additional targeted static checks that emit
// rustc's exact error codes for wrong-code parity cases.
func (ck *checker) checkWrongCodeExtra(c *Crate, f *syntax.File) {
	if f == nil {
		return
	}
	ck.wcCheckOrphanImpls(c, f)
	ck.wcCheckCopyWithDrop(f)
	ck.wcCheckMainSignature(f)
	ck.wcCheckForbidOverride(f)
	ck.wcCheckBindingsWithVariantName(f)
	ck.wcCheckLocalUnionNonCopy(f)
	ck.wcCheckInlineOnMacroRules(f)
	ck.wcCheckTuplePatBindRest(f)
	ck.wcCheckLinkOrdinalArg(f)
	ck.wcCheckUnboundHrtbLifetime(f)
	ck.wcCheckHrtbAssocProjection(f)
	ck.wcCheckModulePathTypeArgs(f)
	ck.wcCheckImplTraitMissingLt(c, f)
	ck.wcCheckAssocAndMethodLifetimes(c, f)
	ck.wcCheckInvalidSelfReceiver(f)
	ck.wcCheckLateBoundMethodLtArgs(c, f)
	ck.wcCheckCompoundAssignOnRef(f)
	ck.wcCheckEnumDiscrims(f)
	ck.wcCheckStructPatAndDestructure(c, f)
	ck.wcCheckMalformedLintUnsafe(f)
	ck.wcCheckUseBareSelf(f)
	ck.wcCheckDropSpecialized(c, f)
	ck.wcCheckDynNoTrait(f)
	ck.wcCheckExternSelfPattern(f)
	ck.wcCheckManualFnImpl(f)
	ck.wcCheckConstEmptyArrayNoType(f)
	ck.wcCheckWriteStrLit(f)
	ck.wcCheckReexportPrimUse(f)
	ck.wcCheckUnstableBoundModInMacro(f)
	ck.wcCheckConstSelfInTraitImpl(f)
	ck.wcCheckRangePatWrapOrder(f)
	ck.wcCheckEarlyBoundFnCoerce(c, f)
	ck.wcCheckStructCastToGeneric(f)
	ck.wcCheckHrtbFnPtrMismatch(f)
}

// wcWalkActiveItems calls fn for every cfg-active item in items, recursing
// into inline modules and function bodies (tracking the current Module).
func (ck *checker) wcWalkModItems(m *Module, items []syntax.Item, fn func(m *Module, it syntax.Item)) {
	for _, it := range items {
		if !ck.in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		fn(m, it)
		if mi, ok := it.(*syntax.ModItem); ok && mi.Items != nil {
			sub := m
			if m != nil {
				if sm, ok := m.Types[mi.Name].(*Module); ok && sm != nil {
					sub = sm
				}
			}
			ck.wcWalkModItems(sub, mi.Items, fn)
		}
	}
}

// visitScoped walks root like visitSyntax, calling fn with the innermost
// scope at each node: nested inline modules are skipped (wcWalkModItems
// visits them with their own module) and a block declaring items (`use
// self::E::*;` in a fn body) is walked with its block module.
func (ck *checker) visitScoped(m *Module, root any, fn func(m *Module, n any) bool) {
	visitSyntax(root, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ModItem:
			if any(x) != root {
				return false
			}
		case *syntax.BlockExpr:
			if any(x) != root && m != nil {
				var bm *Module
				ck.quiet(func() { bm = ck.in.blockModule(x, &Frame{mod: m}) })
				if bm != nil {
					ck.visitScoped(bm, x, fn)
					return false
				}
			}
		}
		return fn(m, n)
	})
}

// ---------------------------------------------------------------------------
// 1. Orphan rules: E0117, E0120, E0210

func (ck *checker) wcCheckOrphanImpls(c *Crate, f *syntax.File) {
	if c == nil || c.Root == nil {
		return
	}
	dropTr := ck.stdTrait("ops", "Drop")
	ck.wcWalkModItems(c.Root, f.Items, func(m *Module, it syntax.Item) {
		im, ok := it.(*syntax.ImplItem)
		if !ok || im.Trait == nil || im.SelfTy == nil {
			return
		}
		var tr *TraitDef
		ck.quiet(func() { tr, _ = ck.in.resolvePathIn(im.Trait, nsType, m, nil).(*TraitDef) })
		if tr == nil || (tr.Mod != nil && tr.Mod.Crate == ck.in.g.main) {
			return // local trait or unresolved
		}
		genParams := map[string]bool{}
		for _, gp := range im.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				genParams[gp.Name] = true
			}
		}
		// E0120: Drop may only be implemented for local structs, enums, and unions.
		if dropTr != nil && tr == dropTr {
			if ck.wcIsDefinitelyNonLocalOrNonADT(m, im.SelfTy, genParams) {
				ck.errorf(typePos(im.SelfTy), "E0120", "the `Drop` trait may only be implemented for local structs, enums, and unions")
				return
			}
		}
		// E0210: bare uncovered type parameter as Self type for a foreign trait (`impl<T> Deref for T`).
		if pt, ok := unparenType(im.SelfTy).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && !pt.Path.Global && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil {
			if genParams[pt.Path.Segments[0].Name] {
				ck.errorf(pt.Path.Pos, "E0210", "type parameter `%s` must be used as an argument to some local type", pt.Path.Segments[0].Name)
				return
			}
		}
		// E0117: foreign trait implemented for definitely non-local Self type
		// and all trait type arguments are also definitely non-local.
		if ck.wcTypeDefinitelyForeign(m, im.SelfTy, genParams) && ck.wcTraitArgsDefinitelyForeign(m, im.Trait, genParams) {
			ck.errorf(im.Pos, "E0117", "only traits defined in the current crate can be implemented for arbitrary types")
		}
	})
}

func (ck *checker) wcIsDefinitelyNonLocalOrNonADT(m *Module, t syntax.Type, genParams map[string]bool) bool {
	switch x := unparenType(t).(type) {
	case *syntax.TupleType, *syntax.ArrayType, *syntax.SliceType, *syntax.RefType, *syntax.PtrType, *syntax.FnPtrType, *syntax.NeverType, *syntax.DynTraitType:
		return true
	case *syntax.PathType:
		if x.Path == nil {
			return false
		}
		if x.Path.QSelf != nil {
			return true
		}
		if len(x.Path.Segments) == 1 && !x.Path.Global {
			name := x.Path.Segments[0].Name
			if primitiveTypeNames[name] && name != "Self" {
				return true
			}
			if genParams[name] {
				return true
			}
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsType, m, nil) })
		if td, ok := ent.(*TypeDef); ok && td != nil {
			return td.Mod == nil || td.Mod.Crate != ck.in.g.main
		}
	}
	return false
}

// wcTypeDefinitelyForeign reports true ONLY when every type constructor in t
// is proven to be a primitive, built-in compound, generic param, foreign/std
// TypeDef, or associated type projection (never a local struct/enum/union/alias).
func (ck *checker) wcTypeDefinitelyForeign(m *Module, t syntax.Type, genParams map[string]bool) bool {
	if t == nil {
		return false
	}
	switch x := unparenType(t).(type) {
	case *syntax.NeverType:
		return true
	case *syntax.TupleType:
		for _, el := range x.Elems {
			if !ck.wcTypeDefinitelyForeign(m, el, genParams) {
				return false
			}
		}
		return true
	case *syntax.ArrayType:
		return ck.wcTypeDefinitelyForeign(m, x.Elem, genParams)
	case *syntax.SliceType:
		return ck.wcTypeDefinitelyForeign(m, x.Elem, genParams)
	case *syntax.RefType:
		return ck.wcTypeDefinitelyForeign(m, x.Elem, genParams)
	case *syntax.PtrType:
		return ck.wcTypeDefinitelyForeign(m, x.Elem, genParams)
	case *syntax.FnPtrType:
		for _, p := range x.Params {
			if !ck.wcTypeDefinitelyForeign(m, p, genParams) {
				return false
			}
		}
		return x.Ret == nil || ck.wcTypeDefinitelyForeign(m, x.Ret, genParams)
	case *syntax.PathType:
		if x.Path == nil || len(x.Path.Segments) == 0 {
			return false
		}
		// Associated type projection `<Base as Trait>::Item` is not local
		// if Base itself is definitely foreign.
		if x.Path.QSelf != nil {
			return ck.wcTypeDefinitelyForeign(m, x.Path.QSelf, genParams)
		}
		if len(x.Path.Segments) == 1 && !x.Path.Global {
			name := x.Path.Segments[0].Name
			if primitiveTypeNames[name] && name != "Self" {
				return true
			}
			if genParams[name] {
				return true
			}
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsType, m, nil) })
		td, ok := ent.(*TypeDef)
		if !ok || td == nil || (td.Mod != nil && td.Mod.Crate == ck.in.g.main) {
			return false
		}
		for _, seg := range x.Path.Segments {
			if seg.Args == nil {
				continue
			}
			for _, a := range seg.Args.Args {
				if a.Type != nil && !ck.wcTypeDefinitelyForeign(m, a.Type, genParams) {
					return false
				}
			}
		}
		return true
	}
	return false
}

func (ck *checker) wcTraitArgsDefinitelyForeign(m *Module, tp *syntax.Path, genParams map[string]bool) bool {
	if tp == nil {
		return true
	}
	for _, seg := range tp.Segments {
		if seg.Args == nil {
			continue
		}
		for _, a := range seg.Args.Args {
			if a.Type != nil && !ck.wcTypeDefinitelyForeign(m, a.Type, genParams) {
				return false
			}
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// 2. E0184: Copy + Drop on the same type

func (ck *checker) wcCheckCopyWithDrop(f *syntax.File) {
	ck.wcWalkModItems(ck.mod, f.Items, func(m *Module, it syntax.Item) {
		var name string
		var pos syntax.Pos
		var attrs []syntax.Attr
		switch x := it.(type) {
		case *syntax.StructItem:
			name, pos, attrs = x.Name, x.NamePos, x.Attrs
			if pos.Line == 0 {
				pos = x.Pos
			}
		case *syntax.EnumItem:
			name, pos, attrs = x.Name, x.NamePos, x.Attrs
			if pos.Line == 0 {
				pos = x.Pos
			}
		default:
			return
		}
		if m == nil {
			return
		}
		td, ok := m.Types[name].(*TypeDef)
		if !ok || td == nil || !ck.implementsDrop(td) {
			return
		}
		hasCopy := false
		for _, a := range attrs {
			if a.Path != "derive" {
				continue
			}
			_, list, isList, _, _ := attrForm(a.Tokens)
			if !isList {
				continue
			}
			for _, h := range list {
				if len(h) > 0 && h[len(h)-1].Kind == syntax.Ident && h[len(h)-1].Text == "Copy" {
					hasCopy = true
					break
				}
			}
		}
		if !hasCopy {
			for _, im := range td.Impls {
				if im.Trait != nil && im.Trait.Name == "Copy" && (im.Trait.Mod == nil || im.Trait.Mod.Crate != ck.in.g.main) {
					hasCopy = true
					break
				}
			}
		}
		if hasCopy && pos.Line > 0 {
			ck.errorf(pos, "E0184", "the trait `Copy` cannot be implemented for this type; the type has a destructor")
		}
	})
}

// ---------------------------------------------------------------------------
// 3. E0131: `main` function is not allowed to have generic parameters or parameters

func (ck *checker) wcCheckMainSignature(f *syntax.File) {
	if !ck.isBinCrate(f) || !ck.selfContainedFile() {
		return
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
	for _, it := range f.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok || fn.Name != "main" || !ck.in.cfgAttrs(fn.Attrs) {
			continue
		}
		if hasAttr(fn.Attrs, "test") || hasAttr(fn.Attrs, "no_mangle") || hasAttr(fn.Attrs, "start") {
			continue
		}
		if len(fn.Sig.Generics.Params) > 0 && fn.Pos.Line > 0 {
			ck.errorf(fn.Pos, "E0131", "`main` function is not allowed to have generic parameters")
		} else if len(fn.Sig.Params) > 0 && fn.Pos.Line > 0 {
			ck.errorf(fn.Pos, "E0580", "`main` function is not allowed to have parameters")
		}
	}
}

// ---------------------------------------------------------------------------
// 4. E0453: allow/warn/deny incompatible with previous forbid (including lint groups)

func (ck *checker) wcCheckForbidOverride(f *syntax.File) {
	var checkAttrs func(forbidden map[string]bool, attrs []syntax.Attr) map[string]bool
	checkAttrs = func(forbidden map[string]bool, attrs []syntax.Attr) map[string]bool {
		next := forbidden
		cloned := false
		for _, a := range attrs {
			switch a.Path {
			case "forbid":
				names := lintNames(a)
				if len(names) > 0 {
					if !cloned {
						cp := map[string]bool{}
						for k := range forbidden {
							cp[k] = true
						}
						next = cp
						cloned = true
					}
					for _, n := range names {
						next[n] = true
					}
				}
			case "allow", "warn", "expect":
				if len(next) == 0 {
					continue
				}
				for _, n := range lintNames(a) {
					if n == "warnings" {
						continue
					}
					pos := a.Pos
					for _, tok := range a.Tokens {
						if tok.Text == n && tok.Pos.Line > 0 {
							pos = tok.Pos
							break
						}
					}
					if next[n] {
						ck.errorf(pos, "E0453", "%s(%s) incompatible with previous forbid", a.Path, n)
						continue
					}
					for fName := range next {
						if lintGroupContains(n, fName) {
							ck.errorf(pos, "E0453", "%s(%s) incompatible with previous forbid", a.Path, n)
							break
						}
					}
				}
			}
		}
		return next
	}

	rootForbidden := checkAttrs(nil, f.Attrs)
	var walkItems func(forbidden map[string]bool, items []syntax.Item)
	walkItems = func(forbidden map[string]bool, items []syntax.Item) {
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			sub := checkAttrs(forbidden, itemAttrs(it))
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Items != nil {
					walkItems(sub, x.Items)
				}
			case *syntax.ImplItem:
				walkItems(sub, x.Items)
			case *syntax.TraitItem:
				walkItems(sub, x.Items)
			case *syntax.FnItem:
				if x.Body != nil && len(sub) > 0 {
					visitSyntax(x.Body, func(n any) bool {
						if s, ok := n.(syntax.Stmt); ok {
							switch y := s.(type) {
							case *syntax.LetStmt:
								checkAttrs(sub, y.Attrs)
							case *syntax.ExprStmt:
								checkAttrs(sub, y.Attrs)
							case *syntax.ItemStmt:
								walkItems(sub, []syntax.Item{y.Item})
								return false
							}
						}
						return true
					})
				}
			}
		}
	}
	walkItems(rootForbidden, f.Items)
}

// ---------------------------------------------------------------------------
// 5. E0170: bindings_with_variant_name (deny-by-default lint)

func (ck *checker) wcCheckBindingsWithVariantName(f *syntax.File) {
	// Walk every match and let whose scrutinee type is a user enum.
	var walkItems func(m *Module, attrs [][]syntax.Attr, items []syntax.Item)
	walkItems = func(m *Module, attrs [][]syntax.Attr, items []syntax.Item) {
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			curAttrs := append(attrs, itemAttrs(it))
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Items != nil {
					sub := m
					if m != nil {
						if sm, ok := m.Types[x.Name].(*Module); ok && sm != nil {
							sub = sm
						}
					}
					walkItems(sub, curAttrs, x.Items)
				}
			case *syntax.ImplItem:
				walkItems(m, curAttrs, x.Items)
			case *syntax.TraitItem:
				walkItems(m, curAttrs, x.Items)
			case *syntax.FnItem:
				if x.Body == nil {
					continue
				}
				if !ck.lintLevelDeny("bindings_with_variant_name", true, curAttrs...) {
					continue
				}
				// Skip if the function body contains local `use` items that may import enum variants.
				hasLocalUse := false
				visitSyntax(x.Body, func(n any) bool {
					if _, ok := n.(*syntax.UseItem); ok {
						hasLocalUse = true
						return false
					}
					return true
				})
				if hasLocalUse {
					continue
				}
				visitSyntax(x.Body, func(n any) bool {
					switch y := n.(type) {
					case *syntax.MatchExpr:
						st := stripRefs(ck.exprTys[y.X])
						if !st.known() || st.Def.Kind != TDEnum || st.Def.Mod == nil || st.Def.Mod.Crate != ck.in.g.main {
							return true
						}
						for _, arm := range y.Arms {
							if !ck.in.cfgAttrs(arm.Attrs) {
								continue
							}
							if !ck.lintLevelDeny("bindings_with_variant_name", true, append(curAttrs, arm.Attrs)...) {
								continue
							}
							ck.wcCheckIdentPatVsEnum(m, arm.Pat, st.Def)
						}
					case *syntax.LetStmt:
						if y.Init == nil || !ck.lintLevelDeny("bindings_with_variant_name", true, append(curAttrs, y.Attrs)...) {
							return true
						}
						st := stripRefs(ck.exprTys[y.Init])
						if !st.known() || st.Def.Kind != TDEnum || st.Def.Mod == nil || st.Def.Mod.Crate != ck.in.g.main {
							return true
						}
						ck.wcCheckIdentPatVsEnum(m, y.Pat, st.Def)
					}
					return true
				})
			}
		}
	}
	walkItems(ck.mod, nil, f.Items)
}

func (ck *checker) wcCheckIdentPatVsEnum(m *Module, p syntax.Pat, ed *TypeDef) {
	switch q := p.(type) {
	case *syntax.ParenPat:
		ck.wcCheckIdentPatVsEnum(m, q.Elem, ed)
	case *syntax.OrPat:
		for _, a := range q.Alts {
			ck.wcCheckIdentPatVsEnum(m, a, ed)
		}
	case *syntax.IdentPat:
		if q.ByRef || q.Mut || q.Sub != nil || q.Mark != 0 || q.Name == "_" || q.Pos.Line == 0 {
			return
		}
		// Only flag if q.Name is a unit variant of ed AND does not resolve to an imported variant/const in m.
		v, ok := ed.VariantIdx[q.Name]
		if !ok || len(ed.Variants[v].Fields) != 0 {
			return
		}
		if m != nil && ck.in.lookupName(m, q.Name, nsValue) != nil {
			return
		}
		ck.errorf(q.Pos, "E0170", "pattern binding `%s` is named the same as one of the variants of the type `%s`", q.Name, ed.Name)
	}
}

// ---------------------------------------------------------------------------
// 6. E0740: union (including local unions in fn bodies) with non-Copy field

func (ck *checker) wcCheckLocalUnionNonCopy(f *syntax.File) {
	// Collect local StructItem/EnumItem definitions by scope as we walk, plus crate-level defs.
	ck.wcWalkModItems(ck.mod, f.Items, func(m *Module, it syntax.Item) {
		visitSyntax(it, func(n any) bool {
			u, ok := n.(*syntax.StructItem)
			if !ok || !u.Union || !ck.in.cfgAttrs(u.Attrs) {
				return true
			}
			for _, fld := range u.Fields {
				if !ck.in.cfgAttrs(fld.Attrs) || fld.Type == nil {
					continue
				}
				pt, ok := unparenType(fld.Type).(*syntax.PathType)
				if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
					continue
				}
				last := pt.Path.Segments[len(pt.Path.Segments)-1].Name
				if last == "ManuallyDrop" || primitiveTypeNames[last] {
					continue
				}
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, m, nil) })
				td, ok := ent.(*TypeDef)
				if !ok || td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
					continue
				}
				if td.Kind != TDStruct && td.Kind != TDEnum {
					continue
				}
				if ck.movesTy(defTy(td)) && fld.Pos.Line > 0 {
					ck.errorf(fld.Pos, "E0740", "field must implement `Copy` or be wrapped in `ManuallyDrop<...>` to be used in a union")
				}
			}
			return true
		})
	})
}

// ---------------------------------------------------------------------------
// 7. E0518: `#[inline]` on `macro_rules!`

func (ck *checker) wcCheckInlineOnMacroRules(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		mr, ok := n.(*syntax.MacroRulesItem)
		if !ok || !ck.in.cfgAttrs(mr.Attrs) {
			return true
		}
		if hasAttr(mr.Attrs, "macro_export") {
			return true // `#[macro_export] #[inline]` is a warn-only lint in rustc
		}
		for _, a := range mr.Attrs {
			if a.Path == "inline" && a.Pos.Line > 0 {
				ck.errorf(a.Pos, "E0518", "attribute should be applied to function or closure")
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 9. E0023: tuple struct/variant pattern with `x @ ..` (bound rest is not a wildcard rest)

func (ck *checker) wcCheckTuplePatBindRest(f *syntax.File) {
	isBindRest := func(p syntax.Pat) bool {
		ip, ok := p.(*syntax.IdentPat)
		if !ok || ip.Sub == nil {
			return false
		}
		_, isRest := ip.Sub.(*syntax.RestPat)
		return isRest
	}
	ck.wcWalkModItems(ck.mod, f.Items, func(m *Module, it syntax.Item) {
		visitSyntax(it, func(n any) bool {
			tp, ok := n.(*syntax.TupleStructPat)
			if !ok || tp.Path == nil || tp.Path.Pos.Line == 0 {
				return true
			}
			hasBoundRest := false
			hasPlainRest := false
			for _, el := range tp.Elems {
				if _, ok := el.(*syntax.RestPat); ok {
					hasPlainRest = true
				} else if isBindRest(el) {
					hasBoundRest = true
				}
			}
			if !hasBoundRest || hasPlainRest {
				return true
			}
			var def *TypeDef
			var variant *VariantDef
			ck.quiet(func() { def, variant, _ = ck.in.resolveStructPath(tp.Path, &Frame{mod: m}) })
			if def == nil {
				return true
			}
			want := len(def.Fields)
			if variant != nil {
				want = len(variant.Fields)
			}
			if len(tp.Elems) != want {
				ck.errorf(tp.Path.Pos, "E0023", "this pattern has %d field(s), but the corresponding tuple struct/variant has %d field(s)", len(tp.Elems), want)
			}
			return true
		})
	})
}

// ---------------------------------------------------------------------------
// 10. E0539: `#[link_ordinal(...)]` with non-integer argument

func (ck *checker) wcCheckLinkOrdinalArg(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		eb, ok := n.(*syntax.ExternBlockItem)
		if !ok || !ck.in.cfgAttrs(eb.Attrs) {
			return true
		}
		for _, sub := range eb.Items {
			for _, a := range itemAttrs(sub) {
				if a.Path != "link_ordinal" {
					continue
				}
				_, list, isList, _, _ := attrForm(a.Tokens)
				if !isList || len(list) != 1 || len(list[0]) != 1 || list[0][0].Kind != syntax.Int {
					ck.errorf(attrNamePos(a), "E0539", "malformed `link_ordinal` attribute input")
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 11. E0582: HRTB `for<'a>` lifetime used ONLY in assoc type / return type, not inputs

func (ck *checker) wcCheckUnboundHrtbLifetime(f *syntax.File) {
	checkBound := func(b syntax.Bound) {
		if len(b.ForLifetimes) == 0 || b.Trait == nil || len(b.Trait.Segments) == 0 {
			return
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Args == nil {
			return
		}
		boundLts := map[string]bool{}
		for _, lt := range b.ForLifetimes {
			if strings.HasPrefix(lt, "'") {
				boundLts[lt] = true
			}
		}
		if len(boundLts) == 0 {
			return
		}
		inputLts := map[string]bool{}
		collectLts := func(t syntax.Type, dst map[string]bool) {
			if t == nil {
				return
			}
			visitSyntax(t, func(n any) bool {
				switch x := n.(type) {
				case *syntax.RefType:
					if x.Lifetime != "" {
						dst[x.Lifetime] = true
					}
				case *syntax.PathType:
					if x.Path != nil {
						for _, seg := range x.Path.Segments {
							if seg.Args == nil {
								continue
							}
							for _, a := range seg.Args.Args {
								if a.Lifetime != "" {
									dst[a.Lifetime] = true
								}
							}
						}
					}
				case *syntax.DynTraitType:
					for _, bd := range x.Bounds {
						if bd.Lifetime != "" {
							dst[bd.Lifetime] = true
						}
					}
				}
				return true
			})
		}
		for _, a := range last.Args.Args {
			if a.AssocName != "" {
				// GAT input args on associated type binding (`Y<'a> = &'a ()`) count as inputs.
				if a.AssocArgs != nil {
					for _, aa := range a.AssocArgs.Args {
						if aa.Lifetime != "" {
							inputLts[aa.Lifetime] = true
						}
						collectLts(aa.Type, inputLts)
					}
				}
				continue
			}
			if a.Lifetime != "" {
				inputLts[a.Lifetime] = true
			}
			collectLts(a.Type, inputLts)
		}
		for _, inp := range last.Args.Inputs {
			collectLts(inp, inputLts)
		}
		// Check return type (Fn(...) -> Output) and assoc bindings (Assoc = Ty).
		checkOut := func(t syntax.Type, pos syntax.Pos) {
			if t == nil {
				return
			}
			outLts := map[string]bool{}
			collectLts(t, outLts)
			for lt := range outLts {
				if boundLts[lt] && !inputLts[lt] {
					p := typePos(t)
					if p.Line == 0 {
						p = pos
					}
					ck.errorf(p, "E0582", "binding for associated type references lifetime `%s`, which does not appear in the trait input types", lt)
					return
				}
			}
		}
		if last.Args.Paren && last.Args.Output != nil {
			checkOut(last.Args.Output, b.Trait.Pos)
		}
		for _, a := range last.Args.Args {
			if a.AssocName != "" && a.Type != nil {
				checkOut(a.Type, a.AssocPos)
			}
		}
	}

	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.DynTraitType:
			for _, b := range x.Bounds {
				checkBound(b)
			}
		case *syntax.ImplTraitType:
			for _, b := range x.Bounds {
				checkBound(b)
			}
		case *syntax.GenericParam:
			for _, b := range x.Bounds {
				checkBound(b)
			}
		case *syntax.WherePredicate:
			for _, b := range x.Bounds {
				checkBound(b)
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 12. E0212: associated type projection `I::A` from a trait with a `for<'a>` HRTB bound

func (ck *checker) wcCheckHrtbAssocProjection(f *syntax.File) {
	checkItem := func(g *syntax.Generics, fieldLists [][]syntax.Field) {
		if len(g.Params) == 0 {
			return
		}
		// Collect type params that have ONLY a `for<...>` HRTB trait bound with a lifetime-bearing arg.
		hrtbParam := map[string]bool{}
		for _, p := range g.Params {
			if p.Kind != syntax.TypeParam {
				continue
			}
			for _, b := range p.Bounds {
				if len(b.ForLifetimes) > 0 && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Args != nil {
					hrtbParam[p.Name] = true
				}
			}
		}
		for _, w := range g.Where {
			pt, ok := unparenType(w.Type).(*syntax.PathType)
			if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 {
				continue
			}
			pname := pt.Path.Segments[0].Name
			for _, b := range w.Bounds {
				if len(b.ForLifetimes) > 0 && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Args != nil {
					hrtbParam[pname] = true
				}
			}
		}
		if len(hrtbParam) == 0 {
			return
		}
		for _, fs := range fieldLists {
			for _, fld := range fs {
				if !ck.in.cfgAttrs(fld.Attrs) || fld.Type == nil {
					continue
				}
				visitSyntax(fld.Type, func(n any) bool {
					if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && !pt.Path.Global && len(pt.Path.Segments) == 2 {
						if hrtbParam[pt.Path.Segments[0].Name] && pt.Path.Pos.Line > 0 {
							ck.errorf(pt.Path.Pos, "E0212", "cannot use the associated type of a trait with uninferred generic parameters")
						}
					}
					return true
				})
			}
		}
	}
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.StructItem:
			if ck.in.cfgAttrs(x.Attrs) {
				checkItem(&x.Generics, [][]syntax.Field{x.Fields})
			}
		case *syntax.EnumItem:
			if ck.in.cfgAttrs(x.Attrs) {
				var fls [][]syntax.Field
				for _, v := range x.Variants {
					fls = append(fls, v.Fields)
				}
				checkItem(&x.Generics, fls)
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 13. E0109: type/const arguments on module segment (`self::<i32>::Trait`, `crate::<T>::...`)

func (ck *checker) wcCheckModulePathTypeArgs(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		p, ok := n.(*syntax.Path)
		if !ok || p == nil || len(p.Segments) < 2 {
			return true
		}
		for i := 0; i < len(p.Segments)-1; i++ {
			seg := p.Segments[i]
			if seg.Args == nil || len(seg.Args.Args) == 0 {
				continue
			}
			if seg.Name == "self" || seg.Name == "super" || seg.Name == "crate" {
				for _, a := range seg.Args.Args {
					if a.Type != nil {
						pos := typePos(a.Type)
						if pos.Line == 0 {
							pos = seg.Pos
						}
						ck.errorf(pos, "E0109", "type arguments are not allowed on module `%s`", seg.Name)
						break
					}
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 14. E0726: implicit elided lifetime in trait impl header (`impl<T> ToUnit for T` where `trait ToUnit<'a>`)

func (ck *checker) wcCheckImplTraitMissingLt(c *Crate, f *syntax.File) {
	if c == nil || c.Root == nil {
		return
	}
	ck.wcWalkModItems(c.Root, f.Items, func(m *Module, it syntax.Item) {
		im, ok := it.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
			return
		}
		var tr *TraitDef
		ck.quiet(func() { tr, _ = ck.in.resolvePathIn(im.Trait, nsType, m, nil).(*TraitDef) })
		if tr == nil || tr.Item == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
			return
		}
		wantLts := 0
		for _, gp := range tr.Item.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				wantLts++
			}
		}
		if wantLts == 0 {
			return
		}
		last := im.Trait.Segments[len(im.Trait.Segments)-1]
		gotLts := 0
		if last.Args != nil {
			for _, a := range last.Args.Args {
				if a.Lifetime != "" {
					gotLts++
				}
			}
		}
		if gotLts == 0 && im.Trait.Pos.Line > 0 {
			ck.errorf(im.Trait.Pos, "E0726", "implicit elided lifetime not allowed here")
		}
	})
}

// ---------------------------------------------------------------------------
// 15. E0195: lifetime parameter mismatch on impl associated types and methods

func (ck *checker) wcCheckAssocAndMethodLifetimes(c *Crate, f *syntax.File) {
	if c == nil || c.Root == nil {
		return
	}
	countLtParams := func(g *syntax.Generics) int {
		n := 0
		for _, p := range g.Params {
			if p.Kind == syntax.LifetimeParam {
				n++
			}
		}
		return n
	}
	ck.wcWalkModItems(c.Root, f.Items, func(m *Module, it syntax.Item) {
		im, ok := it.(*syntax.ImplItem)
		if !ok || im.Trait == nil {
			return
		}
		var tr *TraitDef
		ck.quiet(func() { tr, _ = ck.in.resolvePathIn(im.Trait, nsType, m, nil).(*TraitDef) })
		if tr == nil {
			return
		}
		// Build maps of trait assoc types & trait methods (also cover std Iterator/IntoIterator).
		traitAssocLts := map[string]int{}
		traitMethods := map[string]*syntax.FnItem{}
		if tr.Item != nil {
			for _, ti := range tr.Item.Items {
				switch tx := ti.(type) {
				case *syntax.TypeAliasItem:
					traitAssocLts[tx.Name] = countLtParams(&tx.Generics)
				case *syntax.FnItem:
					traitMethods[tx.Name] = tx
				}
			}
		} else if tr.Name == "Iterator" {
			traitAssocLts["Item"] = 0
		} else if tr.Name == "IntoIterator" {
			traitAssocLts["Item"] = 0
			traitAssocLts["IntoIter"] = 0
		}

		for _, sub := range im.Items {
			if !ck.in.cfgAttrs(itemAttrs(sub)) {
				continue
			}
			switch sx := sub.(type) {
			case *syntax.TypeAliasItem:
				wantLts, ok := traitAssocLts[sx.Name]
				if !ok {
					continue
				}
				gotLts := countLtParams(&sx.Generics)
				if gotLts != wantLts && sx.Pos.Line > 0 {
					ck.errorf(sx.Pos, "E0195", "lifetime parameters or bounds on associated type `%s` do not match the trait declaration", sx.Name)
				}
			case *syntax.FnItem:
				tm := traitMethods[sx.Name]
				if tm == nil {
					continue
				}
				// Compare explicit lifetime parameters when the trait method declares
				// early-bound lifetime parameters (e.g. `fn get<'p, T: Test<'p>>(&self)`)
				// and the impl method has a different count (e.g. 0).
				tLts := countLtParams(&tm.Sig.Generics)
				iLts := countLtParams(&sx.Sig.Generics)
				if tLts != iLts && sx.Pos.Line > 0 {
					// Verify at least one of those lifetimes is early-bound (appears in a generic bound/where clause)
					// so we don't flag valid elided late-bound lifetimes (`fn f<'a>(&'a self)` vs `fn f(&self)`).
					if hasEarlyBoundLifetime(&tm.Sig) || hasEarlyBoundLifetime(&sx.Sig) {
						ck.errorf(sx.Pos, "E0195", "lifetime parameters or bounds on method `%s` do not match the trait declaration", sx.Name)
					}
				}
			}
		}
	})
}

func hasEarlyBoundLifetime(sig *syntax.FnSig) bool {
	lts := map[string]bool{}
	for _, p := range sig.Generics.Params {
		if p.Kind == syntax.LifetimeParam {
			lts[p.Name] = true
		}
	}
	if len(lts) == 0 {
		return false
	}
	// A lifetime is early-bound if it appears in a generic param bound or where clause.
	found := false
	checkBounds := func(bs []syntax.Bound) {
		for _, b := range bs {
			if lts[b.Lifetime] {
				found = true
				return
			}
			if b.Trait != nil {
				for _, seg := range b.Trait.Segments {
					if seg.Args == nil {
						continue
					}
					for _, a := range seg.Args.Args {
						if lts[a.Lifetime] {
							found = true
							return
						}
					}
				}
				visitSyntax(b.Trait, func(n any) bool {
					switch x := n.(type) {
					case *syntax.RefType:
						if lts[x.Lifetime] {
							found = true
						}
					case *syntax.PathType:
						if x.Path != nil {
							for _, seg := range x.Path.Segments {
								if seg.Args == nil {
									continue
								}
								for _, a := range seg.Args.Args {
									if lts[a.Lifetime] {
										found = true
									}
								}
							}
						}
					}
					return !found
				})
			}
		}
	}
	for _, p := range sig.Generics.Params {
		checkBounds(p.Bounds)
	}
	for _, w := range sig.Generics.Where {
		if lts[w.Lifetime] {
			found = true
		}
		checkBounds(w.Bounds)
	}
	// Lifetimes mentioned in `impl Trait` parameters (APITs) are early-bound.
	if !found {
		for _, p := range sig.Params {
			if p.Type == nil {
				continue
			}
			visitSyntax(p.Type, func(n any) bool {
				if _, ok := n.(*syntax.ImplTraitType); ok {
					found = true
					return false
				}
				return true
			})
			if found {
				break
			}
		}
	}
	return found
}

// ---------------------------------------------------------------------------
// 16. E0307: invalid `self` parameter type (e.g. `self: &Cell<dyn Bar>`)

func (ck *checker) wcCheckInvalidSelfReceiver(f *syntax.File) {
	checkFn := func(fn *syntax.FnItem, selfName string) {
		sp := fn.Sig.SelfParam
		if sp == nil || sp.Type == nil {
			return
		}
		// Unwrap valid pointer/smart-pointer receiver wrappers (`&T`, `&mut T`, `Box<T>`, `Rc<T>`, `Arc<T>`, `Pin<T>`),
		// stopping if any layer matches `Self` or the impl's SelfTy outer constructor (e.g. `impl for Box<usize>`).
		cur := sp.Type
		for range 8 {
			cur = unparenType(cur)
			if pt, ok := cur.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
				last := pt.Path.Segments[len(pt.Path.Segments)-1]
				if last.Name == "Self" || (selfName != "" && last.Name == selfName) {
					return
				}
			}
			if rt, ok := cur.(*syntax.RefType); ok {
				cur = rt.Elem
				continue
			}
			if pt, ok := cur.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
				last := pt.Path.Segments[len(pt.Path.Segments)-1]
				if (last.Name == "Box" || last.Name == "Rc" || last.Name == "Arc" || last.Name == "Pin") && last.Args != nil && len(last.Args.Args) >= 1 && last.Args.Args[0].Type != nil {
					cur = last.Args.Args[0].Type
					continue
				}
			}
			break
		}
		// Check whether `cur` mentions `Self` (or the impl's own type name).
		mentionsSelf := false
		visitSyntax(cur, func(n any) bool {
			if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil {
				for _, s := range pt.Path.Segments {
					if s.Name == "Self" || (selfName != "" && s.Name == selfName) {
						mentionsSelf = true
						return false
					}
				}
			}
			return true
		})
		if !mentionsSelf {
			// Skip if `cur` is a type alias or generic param that might resolve to Self.
			if pt, ok := unparenType(cur).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
				last := pt.Path.Segments[len(pt.Path.Segments)-1].Name
				// Known std non-receiver containers like Cell, RefCell, Vec, Option, etc.
				if last == "Cell" || last == "RefCell" || last == "UnsafeCell" || last == "Option" || last == "Result" || last == "Vec" || primitiveTypeNames[last] {
					pos := typePos(sp.Type)
					if pos.Line == 0 {
						pos = sp.Pos
					}
					ck.errorf(pos, "E0307", "invalid `self` parameter type")
				}
			}
		}
	}
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.TraitItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			for _, sub := range x.Items {
				if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) {
					checkFn(fn, "")
				}
			}
		case *syntax.ImplItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			sname := ""
			if pt, ok := unparenType(x.SelfTy).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
				sname = pt.Path.Segments[len(pt.Path.Segments)-1].Name
			}
			for _, sub := range x.Items {
				if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) {
					checkFn(fn, sname)
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 17. E0794: explicit lifetime arguments on method/fn with late-bound lifetimes

func (ck *checker) wcCheckLateBoundMethodLtArgs(c *Crate, f *syntax.File) {
	if c == nil || c.Root == nil {
		return
	}
	// Check `S::method::<'static>(...)` path calls where `method` has late-bound lifetimes.
	hasLateBoundLt := func(sig *syntax.FnSig) bool {
		if hasEarlyBoundLifetime(sig) {
			return false
		}
		// Any explicit lifetime param not in bounds/where is late-bound;
		// any elided `&T` param introduces a late-bound lifetime.
		for _, p := range sig.Generics.Params {
			if p.Kind == syntax.LifetimeParam {
				return true
			}
		}
		if sig.SelfParam != nil && sig.SelfParam.Ref && sig.SelfParam.Lifetime == "" {
			return true
		}
		for _, p := range sig.Params {
			if p.Type == nil {
				continue
			}
			hasRef := false
			visitSyntax(p.Type, func(n any) bool {
				if rt, ok := n.(*syntax.RefType); ok && rt.Lifetime == "" {
					hasRef = true
					return false
				}
				return true
			})
			if hasRef {
				return true
			}
		}
		return false
	}

	ck.wcWalkModItems(c.Root, f.Items, func(m *Module, it syntax.Item) {
		visitSyntax(it, func(n any) bool {
			pe, ok := n.(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
				return true
			}
			last := pe.Path.Segments[len(pe.Path.Segments)-1]
			if last.Args == nil {
				return true
			}
			hasLtArg := false
			for _, a := range last.Args.Args {
				if a.Lifetime != "" {
					hasLtArg = true
					break
				}
			}
			if !hasLtArg {
				return true
			}
			// Resolve `Type::method` or `fn_name`.
			var fnItem *syntax.FnItem
			if len(pe.Path.Segments) >= 2 {
				typePath := &syntax.Path{Global: pe.Path.Global, Segments: pe.Path.Segments[:len(pe.Path.Segments)-1]}
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(typePath, nsType, m, nil) })
				if td, ok := ent.(*TypeDef); ok && td != nil {
					for _, im := range td.Impls {
						if fd, ok := im.Fns[last.Name]; ok && fd.Item != nil {
							fnItem = fd.Item
							break
						}
					}
				}
			} else {
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, m, nil) })
				if fd, ok := ent.(*FnDef); ok && fd.Item != nil {
					fnItem = fd.Item
				}
			}
			if fnItem != nil && hasLateBoundLt(&fnItem.Sig) {
				ck.errorf(last.Pos, "E0794", "cannot specify lifetime arguments explicitly if late bound lifetime parameters are present")
			}
			return true
		})
	})
}

// ---------------------------------------------------------------------------
// 18. E0368: compound assignment (`+=`, `-=`, ...) on `&T` (shared reference to primitive)

func (ck *checker) wcCheckCompoundAssignOnRef(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		ae, ok := n.(*syntax.AssignExpr)
		if !ok || ae.Op == "=" || ae.Op == "" {
			return true
		}
		lt := ck.exprTys[ae.L]
		if !lt.known() || lt.Def != refDef || lt.Mut {
			return true
		}
		inner := lt.arg(0)
		if inner.known() && (isIntDef(inner.Def) || isFloatDef(inner.Def) || inner.Def == boolDef || inner.Def == charDef || inner.Def == strDef) {
			ck.errorf(startPos(ae.L), "E0368", "binary assignment operation `%s` cannot be applied to type `%s`", ae.Op, diagTypeName(lt))
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 19. E0081 (duplicate enum discriminant) and E0600 (unary `-` on unsigned enum repr)

func (ck *checker) wcCheckEnumDiscrims(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		en, ok := n.(*syntax.EnumItem)
		if !ok || !ck.in.cfgAttrs(en.Attrs) || len(en.Variants) == 0 {
			return true
		}
		// Detect repr integer type (including cfg_attr for non-32-bit targets).
		bits := 64
		signed := true
		reprName := "isize"
		checkReprToks := func(toks []syntax.Token) {
			_, list, isList, _, _ := attrForm(toks)
			if !isList {
				return
			}
			for _, h := range list {
				if len(h) != 1 || h[0].Kind != syntax.Ident {
					continue
				}
				switch h[0].Text {
				case "u8":
					bits, signed, reprName = 8, false, "u8"
				case "u16":
					bits, signed, reprName = 16, false, "u16"
				case "u32":
					bits, signed, reprName = 32, false, "u32"
				case "u64":
					bits, signed, reprName = 64, false, "u64"
				case "u128":
					bits, signed, reprName = 64, false, "u128"
				case "usize":
					bits, signed, reprName = 64, false, "usize"
				case "i8":
					bits, signed, reprName = 8, true, "i8"
				case "i16":
					bits, signed, reprName = 16, true, "i16"
				case "i32":
					bits, signed, reprName = 32, true, "i32"
				case "i64":
					bits, signed, reprName = 64, true, "i64"
				case "i128":
					bits, signed, reprName = 64, true, "i128"
				case "isize":
					bits, signed, reprName = 64, true, "isize"
				}
			}
		}
		for _, a := range en.Attrs {
			if a.Path == "repr" {
				checkReprToks(a.Tokens)
			} else if a.Path == "cfg_attr" {
				_, list, isList, _, _ := attrForm(a.Tokens)
				if isList && len(list) >= 2 {
					condToks := append([]syntax.Token{{Kind: syntax.Punct, Text: "("}}, list[0]...)
					condToks = append(condToks, syntax.Token{Kind: syntax.Punct, Text: ")"})
					if syntax.CfgTrue([]syntax.Attr{{Path: "cfg", Tokens: condToks}}) {
						for _, sub := range list[1:] {
							if len(sub) >= 4 && sub[0].Is("repr") && sub[1].Is("(") {
								checkReprToks(sub[1:])
							}
						}
					}
				}
			}
		}

		// E0600: unary `-` on unsigned repr enum discriminant.
		if !signed {
			for _, v := range en.Variants {
				if !ck.in.cfgAttrs(v.Attrs) || v.Discriminant == nil {
					continue
				}
				if u, ok := unparenExpr(v.Discriminant).(*syntax.UnaryExpr); ok && u.Op == "-" {
					ck.errorf(u.Pos, "E0600", "cannot apply unary operator `-` to type `%s`", reprName)
				}
			}
		}

		// E0081: track discriminant values (modulo 2^bits, wrapping as rustc does).
		mask := uint64(^uint64(0))
		if bits < 64 {
			mask = (uint64(1) << bits) - 1
		}
		seen := map[uint64]bool{}
		var next uint64
		known := true
		for _, v := range en.Variants {
			if !ck.in.cfgAttrs(v.Attrs) {
				continue
			}
			if v.Discriminant != nil {
				val, ok := evalSimpleDiscrim(v.Discriminant)
				if !ok {
					known = false
					continue
				}
				next = val
				known = true
			}
			if !known {
				continue
			}
			wrapped := next & mask
			if seen[wrapped] {
				ck.errorf(en.Pos, "E0081", "discriminant value `%d` assigned more than once", wrapped)
				break
			}
			seen[wrapped] = true
			next++
		}
		return true
	})
}

func evalSimpleDiscrim(e syntax.Expr) (uint64, bool) {
	e = unparenExpr(e)
	switch x := e.(type) {
	case *syntax.LitExpr:
		if x.Kind == syntax.LitInt && x.UOK {
			return x.U, true
		}
	case *syntax.UnaryExpr:
		if x.Op == "-" {
			if v, ok := evalSimpleDiscrim(x.X); ok {
				return uint64(-int64(v)), true
			}
		}
	}
	return 0, false
}

// ---------------------------------------------------------------------------
// 20. E0026 & E0027: StructPat & destructuring StructExpr missing/unknown fields

func (ck *checker) wcCheckStructPatAndDestructure(c *Crate, f *syntax.File) {
	if c == nil || c.Root == nil {
		return
	}
	ck.wcWalkModItems(c.Root, f.Items, func(m *Module, it syntax.Item) {
		ck.visitScoped(m, it, func(m *Module, n any) bool {
			switch x := n.(type) {
			case *syntax.StructPat:
				if x.Path == nil || x.Path.Pos.Line == 0 {
					return true
				}
				var def *TypeDef
				var variant *VariantDef
				ck.quiet(func() { def, variant, _ = ck.in.resolveStructPath(x.Path, &Frame{mod: m}) })
				if def == nil {
					return true
				}
				if variant != nil && len(variant.Fields) > 0 && variant.Fields[0].Name == "0" {
					// Tuple variant written with struct-pattern braces (`Enum::V {}` or `Enum::V { x }`),
					// unless all fields use valid numeric indices (`Enum::V { 0: x, .. }`) or `Enum::V { .. }`.
					badBrace := len(x.Fields) == 0 && !x.Rest
					for _, pf := range x.Fields {
						if _, err := strconv.Atoi(pf.Name); err != nil {
							badBrace = true
							break
						}
					}
					if badBrace {
						ck.errorf(x.Path.Pos, "E0769", "tuple variant `%s::%s` written as struct variant", def.Name, variant.Name)
						return true
					}
				}
				if variant == nil && def.Kind == TDStruct && len(def.Fields) > 0 && def.Fields[0].Name == "0" {
					// Tuple struct written with struct-pattern braces (`S {}` or `S { a, b }`),
					// unless all fields use valid numeric indices (`S { 0: x, .. }`).
					badBrace := len(x.Fields) == 0 && !x.Rest
					for _, pf := range x.Fields {
						if _, err := strconv.Atoi(pf.Name); err != nil {
							badBrace = true
							break
						}
					}
					if badBrace {
						ck.errorf(x.Path.Pos, "E0769", "tuple variant `%s` written as struct variant", def.Name)
						return true
					}
				}
				fields, idx := def.Fields, def.FieldIdx
				if variant != nil {
					fields, idx = variant.Fields, variant.FieldIdx
				} else if def.Kind != TDStruct {
					return true
				}
				if len(x.Path.Segments) > 1 && x.Path.Segments[0].Name == "crate" && !ck.selfContainedFile() {
					return true
				}
				named := map[string]bool{}
				for _, pf := range x.Fields {
					if hasAttr(pf.Attrs, "cfg") {
						named[pf.Name] = true
						continue
					}
					if _, ok := idx[pf.Name]; !ok {
						pos := patStart(pf.Pat)
						if pos.Line == 0 {
							pos = x.Path.Pos
						}
						ck.errorf(pos, "E0026", "struct `%s` does not have a field named `%s`", def.Name, pf.Name)
						continue
					}
					named[pf.Name] = true
				}
				if !x.Rest {
					for i, fld := range fields {
						if !named[fld.Name] && (variant != nil || ck.wcFieldVisAllows(def, i, m)) {
							ck.errorf(x.Path.Pos, "E0027", "pattern does not mention field `%s`", fld.Name)
							break
						}
					}
				}
			case *syntax.AssignExpr:
				// Destructuring assignment `Struct { a, b, c } = rhs;` parses LHS as StructExpr.
				if x.Op != "=" {
					return true
				}
				se, ok := unparenExpr(x.L).(*syntax.StructExpr)
				if !ok || se.Path == nil || se.Path.Pos.Line == 0 {
					return true
				}
				var def *TypeDef
				var variant *VariantDef
				ck.quiet(func() { def, variant, _ = ck.in.resolveStructPath(se.Path, &Frame{mod: m}) })
				if def == nil || variant != nil || def.Kind != TDStruct {
					return true
				}
				named := map[string]bool{}
				for _, sf := range se.Fields {
					if _, ok := def.FieldIdx[sf.Name]; !ok {
						if sf.Pos.Line > 0 {
							ck.errorf(sf.Pos, "E0026", "struct `%s` does not have a field named `%s`", def.Name, sf.Name)
						}
						continue
					}
					named[sf.Name] = true
				}
				if !se.Rest && se.Base == nil {
					for i, fld := range def.Fields {
						if !named[fld.Name] && ck.wcFieldVisAllows(def, i, m) {
							ck.errorf(se.Path.Pos, "E0027", "pattern does not mention field `%s`", fld.Name)
							break
						}
					}
				}
			}
			return true
		})
	})
}

func (ck *checker) wcFieldVisAllows(def *TypeDef, fieldIdx int, from *Module) bool {
	if def.Mod == nil || from == nil || def.Mod == from {
		return true
	}
	v := fieldVis(def, fieldIdx)
	if v.Pub && v.Scope == "" {
		return true
	}
	return ck.visAllows(from, def.Mod, v)
}

// ---------------------------------------------------------------------------
// 21. E0452: malformed lint attribute input (e.g. `#[allow(unsafe(dead_code))]`)

func (ck *checker) wcCheckMalformedLintUnsafe(f *syntax.File) {
	checkAttr := func(a syntax.Attr) {
		switch a.Path {
		case "allow", "warn", "deny", "forbid", "expect":
		default:
			return
		}
		_, list, isList, _, _ := attrForm(a.Tokens)
		if !isList {
			return
		}
		for _, h := range list {
			if len(h) >= 1 && h[0].Is("unsafe") {
				ck.errorf(h[0].Pos, "E0452", "malformed lint attribute input")
			}
		}
	}
	for _, a := range f.Attrs {
		checkAttr(a)
	}
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok {
			for _, a := range itemAttrs(it) {
				checkAttr(a)
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 22. E0431: bare `use {self};` (deferred from load.go under recoverParse)

func (ck *checker) wcCheckUseBareSelf(f *syntax.File) {
	var checkTree func(t *syntax.UseTree, prefix []string, pos syntax.Pos)
	checkTree = func(t *syntax.UseTree, prefix []string, pos syntax.Pos) {
		if t == nil {
			return
		}
		full := append(append([]string{}, prefix...), t.Path...)
		if len(t.Children) > 0 {
			for _, ch := range t.Children {
				checkTree(ch, full, pos)
			}
			return
		}
		if len(full) == 1 && full[0] == "self" && t.Rename == "" && !t.Glob {
			ck.errorf(pos, "E0431", "`self` import can only appear in an import list with a non-empty prefix")
		}
	}
	visitSyntax(f, func(n any) bool {
		if u, ok := n.(*syntax.UseItem); ok && ck.in.cfgAttrs(u.Attrs) && u.Tree != nil {
			checkTree(u.Tree, nil, u.Pos)
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 23. E0366: specialized `Drop` impl (`impl Drop for N<'static>`, `impl Drop for P<i8>`, `impl<T> Drop for V<T, T>`)

func (ck *checker) wcCheckDropSpecialized(c *Crate, f *syntax.File) {
	if c == nil || c.Root == nil {
		return
	}
	dropTr := ck.stdTrait("ops", "Drop")
	if dropTr == nil {
		return
	}
	ck.wcWalkModItems(c.Root, f.Items, func(m *Module, it syntax.Item) {
		im, ok := it.(*syntax.ImplItem)
		if !ok || im.Trait == nil || im.SelfTy == nil {
			return
		}
		var tr *TraitDef
		ck.quiet(func() { tr, _ = ck.in.resolvePathIn(im.Trait, nsType, m, nil).(*TraitDef) })
		if tr != dropTr {
			return
		}
		pt, ok := unparenType(im.SelfTy).(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
			return
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Args == nil || len(last.Args.Args) == 0 {
			return
		}
		implParams := map[string]bool{}
		for _, gp := range im.Generics.Params {
			if gp.Name != "" {
				implParams[gp.Name] = true
			}
		}
		seenArg := map[string]bool{}
		for _, a := range last.Args.Args {
			switch {
			case a.Lifetime != "":
				if a.Lifetime == "'static" || (a.Lifetime != "'_" && (!implParams[a.Lifetime] || seenArg[a.Lifetime])) {
					ck.errorf(im.Pos, "E0366", "`Drop` impls cannot be specialized")
					return
				}
				if a.Lifetime != "'_" {
					seenArg[a.Lifetime] = true
				}
			case a.Type != nil:
				apt, ok := unparenType(a.Type).(*syntax.PathType)
				if !ok || apt.Path == nil || apt.Path.QSelf != nil || apt.Path.Global || len(apt.Path.Segments) != 1 || apt.Path.Segments[0].Args != nil {
					ck.errorf(im.Pos, "E0366", "`Drop` impls cannot be specialized")
					return
				}
				nm := apt.Path.Segments[0].Name
				if !implParams[nm] || seenArg[nm] {
					ck.errorf(im.Pos, "E0366", "`Drop` impls cannot be specialized")
					return
				}
				seenArg[nm] = true
			case a.Const != nil:
				pe, ok := unparenExpr(a.Const).(*syntax.PathExpr)
				if !ok || pe.Path == nil || pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 1 || !implParams[pe.Path.Segments[0].Name] || seenArg[pe.Path.Segments[0].Name] {
					ck.errorf(im.Pos, "E0366", "`Drop` impls cannot be specialized")
					return
				}
				seenArg[pe.Path.Segments[0].Name] = true
			}
		}
	})
}

// ---------------------------------------------------------------------------
// 24. E0224: `dyn ?Sized` (trait object with zero non-relaxed trait bounds)

func (ck *checker) wcCheckDynNoTrait(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		dt, ok := n.(*syntax.DynTraitType)
		if !ok || dt.Pos.Line == 0 {
			return true
		}
		hasTrait := false
		for _, b := range dt.Bounds {
			if b.Trait != nil && !b.Maybe {
				hasTrait = true
				break
			}
		}
		if !hasTrait {
			ck.errorf(dt.Pos, "E0224", "at least one trait is required for an object type")
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 25. E0130: `mut self` pattern in foreign function declaration (`extern { fn f(mut self); }`)

func (ck *checker) wcCheckExternSelfPattern(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		eb, ok := n.(*syntax.ExternBlockItem)
		if !ok {
			return true
		}
		if !ck.in.cfgAttrs(eb.Attrs) {
			return false
		}
		for _, sub := range eb.Items {
			fn, ok := sub.(*syntax.FnItem)
			if !ok || !ck.in.cfgAttrs(fn.Attrs) || fn.Sig.SelfParam == nil {
				continue
			}
			sp := fn.Sig.SelfParam
			if sp.Mut && !sp.Ref && sp.Pos.Line > 0 {
				ck.errorf(sp.Pos, "E0130", "patterns aren't allowed in foreign function declarations")
			}
		}
		return false
	})
}

// ---------------------------------------------------------------------------
// 26. E0183: manual implementations of `Fn` / `FnMut` / `FnOnce` without feature(unboxed_closures)

func (ck *checker) wcCheckManualFnImpl(f *syntax.File) {
	if ck.anyFeature() {
		return
	}
	visitSyntax(f, func(n any) bool {
		im, ok := n.(*syntax.ImplItem)
		if !ok || !ck.in.cfgAttrs(im.Attrs) || im.Trait == nil || len(im.Trait.Segments) == 0 {
			return true
		}
		last := im.Trait.Segments[len(im.Trait.Segments)-1]
		if last.Name != "Fn" && last.Name != "FnMut" && last.Name != "FnOnce" {
			return true
		}
		var tr *TraitDef
		ck.quiet(func() { tr, _ = ck.in.resolvePathIn(im.Trait, nsType, ck.mod, nil).(*TraitDef) })
		if tr == nil || (tr.Mod != nil && tr.Mod.Crate == ck.in.g.main) {
			return true
		}
		if im.Pos.Line > 0 {
			ck.errorf(im.Pos, "E0183", "manual implementations of `%s` are experimental", last.Name)
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 27. E0282: `const X = [];` (missing type with empty array initializer)

func (ck *checker) wcCheckConstEmptyArrayNoType(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		ci, ok := n.(*syntax.ConstItem)
		if !ok || !ck.in.cfgAttrs(ci.Attrs) || ci.Type != nil || ci.Value == nil {
			return true
		}
		if ae, ok := unparenExpr(ci.Value).(*syntax.ArrayExpr); ok && len(ae.Elems) == 0 && ci.Pos.Line > 0 {
			ck.errorf(ci.Pos, "E0282", "type annotations needed")
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 28. E0599: `write!("{}_{}", ...)` / `writeln!("{}_{}", ...)` with string literal as writer

func (ck *checker) wcCheckWriteStrLit(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		mc, ok := n.(*syntax.MacroCall)
		if !ok || mc.Path == nil || len(mc.Path.Segments) == 0 {
			return true
		}
		name := mc.Path.Segments[len(mc.Path.Segments)-1].Name
		if name != "write" && name != "writeln" {
			return true
		}
		if len(mc.Path.Segments) > 1 && mc.Path.Segments[0].Name != "std" && mc.Path.Segments[0].Name != "core" {
			return true
		}
		if len(mc.Tokens) > 0 && mc.Tokens[0].Kind == syntax.Str {
			ck.errorf(mc.Tokens[0].Pos, "E0599", "cannot write into `&'static str`: no method named `write_fmt` found")
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 29. E0365: `use str; pub use str as b;` (re-exporting private import of primitive type)

func (ck *checker) wcCheckReexportPrimUse(f *syntax.File) {
	privPrims := map[string]bool{}
	for _, it := range f.Items {
		u, ok := it.(*syntax.UseItem)
		if !ok || !ck.in.cfgAttrs(u.Attrs) || u.Tree == nil {
			continue
		}
		t := u.Tree
		if len(t.Children) == 0 && !t.Glob && len(t.Path) == 1 && primitiveTypeNames[t.Path[0]] && t.Path[0] != "Self" {
			if !u.Vis.Pub && t.Rename == "" {
				privPrims[t.Path[0]] = true
			} else if u.Vis.Pub && u.Vis.Scope == "" && privPrims[t.Path[0]] {
				ck.errorf(u.Pos, "E0365", "`%s` is only public within the crate, and cannot be re-exported outside", t.Path[0])
			}
		}
	}
}

// ---------------------------------------------------------------------------
// 30. E0658: unstable `impl async Trait` / `dyn async Trait` / `impl const Trait` / `dyn const Trait` in macro calls

func (ck *checker) wcCheckUnstableBoundModInMacro(f *syntax.File) {
	if ck.anyFeature() {
		return
	}
	visitSyntax(f, func(n any) bool {
		mc, ok := n.(*syntax.MacroCall)
		if !ok || len(mc.Tokens) < 3 {
			return true
		}
		for i := 0; i+2 < len(mc.Tokens); i++ {
			t0, t1, t2 := mc.Tokens[i], mc.Tokens[i+1], mc.Tokens[i+2]
			if (t0.Is("impl") || t0.Is("dyn")) && t2.Kind == syntax.Ident {
				if t1.Is("async") {
					ck.errorf(t1.Pos, "E0658", "`async` trait bounds are unstable")
					break
				}
				if t1.Is("const") {
					ck.errorf(t1.Pos, "E0658", "`const` trait bounds are unstable")
					break
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 31. E0053: `Self` used as const generic parameter type in trait impl method

func (ck *checker) wcCheckConstSelfInTraitImpl(f *syntax.File) {
	if ck.anyFeature() {
		return
	}
	visitSyntax(f, func(n any) bool {
		im, ok := n.(*syntax.ImplItem)
		if !ok || !ck.in.cfgAttrs(im.Attrs) || im.Trait == nil {
			return true
		}
		for _, sub := range im.Items {
			fn, ok := sub.(*syntax.FnItem)
			if !ok || !ck.in.cfgAttrs(fn.Attrs) {
				continue
			}
			for _, gp := range fn.Sig.Generics.Params {
				if gp.Kind == syntax.ConstParam && gp.Type != nil {
					if pt, ok := unparenType(gp.Type).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" {
						ck.errorf(fn.Pos, "E0053", "associated function `%s` has an incompatible generic parameter for trait", fn.Name)
					}
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 32. E0030: range pattern `lo..=CONST` where overflowing const wraps below `lo`

func (ck *checker) wcCheckRangePatWrapOrder(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) || fn.Body == nil {
			return true
		}
		consts := map[string]uint64{}
		constBits := map[string]int{}
		visitSyntax(fn.Body, func(x any) bool {
			if ci, ok := x.(*syntax.ConstItem); ok && ci.Type != nil && ci.Value != nil {
				if pt, ok := unparenType(ci.Type).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
					bits := 0
					switch pt.Path.Segments[0].Name {
					case "u8":
						bits = 8
					case "u16":
						bits = 16
					case "u32":
						bits = 32
					}
					if bits > 0 {
						if l, ok := unparenExpr(ci.Value).(*syntax.LitExpr); ok && l.Kind == syntax.LitInt && l.UOK {
							consts[ci.Name] = l.U
							constBits[ci.Name] = bits
						}
					}
				}
			}
			return true
		})
		if len(consts) == 0 {
			return true
		}
		visitSyntax(fn.Body, func(x any) bool {
			rp, ok := x.(*syntax.RangePat)
			if !ok || rp.Lo == nil || rp.Hi == nil {
				return true
			}
			loLit, ok1 := unparenExpr(rp.Lo).(*syntax.LitExpr)
			hiPath, ok2 := unparenExpr(rp.Hi).(*syntax.PathExpr)
			if !ok1 || !ok2 || loLit.Kind != syntax.LitInt || !loLit.UOK || hiPath.Path == nil || len(hiPath.Path.Segments) != 1 {
				return true
			}
			name := hiPath.Path.Segments[0].Name
			raw, found := consts[name]
			if !found {
				return true
			}
			mask := (uint64(1) << constBits[name]) - 1
			wrapped := raw & mask
			if loLit.U > wrapped {
				ck.errorf(patStart(rp), "E0030", "lower bound for range pattern must be less than or equal to upper bound")
			}
			return true
		})
		return true
	})
}

// ---------------------------------------------------------------------------
// 33. E0308: coercing a fn item with early-bound lifetime constraints to a
// higher-ranked `fn(&mut &T, &mut &T)` pointer type

func (ck *checker) wcCheckEarlyBoundFnCoerce(c *Crate, f *syntax.File) {
	if c == nil || c.Root == nil {
		return
	}
	countElidedNestedRefs := func(fp *syntax.FnPtrType) int {
		n := 0
		for _, p := range fp.Params {
			if r1, ok := unparenType(p).(*syntax.RefType); ok && r1.Lifetime == "" {
				if r2, ok := unparenType(r1.Elem).(*syntax.RefType); ok && r2.Lifetime == "" {
					n++
				}
			}
		}
		return n
	}
	ck.wcWalkModItems(c.Root, f.Items, func(m *Module, it syntax.Item) {
		visitSyntax(it, func(n any) bool {
			ls, ok := n.(*syntax.LetStmt)
			if !ok || ls.Type == nil || ls.Init == nil {
				return true
			}
			fp, ok := unparenType(ls.Type).(*syntax.FnPtrType)
			if !ok || countElidedNestedRefs(fp) < 2 {
				return true
			}
			pe, ok := unparenExpr(ls.Init).(*syntax.PathExpr)
			if !ok || pe.Path == nil || pe.Path.QSelf != nil {
				return true
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, m, nil) })
			fd, ok := ent.(*FnDef)
			if !ok || fd == nil || fd.Item == nil {
				return true
			}
			// Early-bound lifetime constraint (e.g. `'b: 'a` in generic params or where clause).
			hasLtOutlives := false
			for _, gp := range fd.Item.Sig.Generics.Params {
				if gp.Kind == syntax.LifetimeParam && len(gp.Bounds) > 0 {
					hasLtOutlives = true
					break
				}
			}
			for _, w := range fd.Item.Sig.Generics.Where {
				if w.Lifetime != "" && len(w.Bounds) > 0 {
					hasLtOutlives = true
					break
				}
			}
			if hasLtOutlives {
				ck.errorf(pe.Path.Pos, "E0308", "mismatched types: cannot coerce early-bound function to higher-ranked function pointer")
			}
			return true
		})
	})
}

// ---------------------------------------------------------------------------
// 34. E0605: non-primitive `as` cast from user struct to a generic type parameter (`*self as T`)

func (ck *checker) wcCheckStructCastToGeneric(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) || fn.Body == nil {
			return true
		}
		fnTypeParams := map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				fnTypeParams[gp.Name] = true
			}
		}
		if len(fnTypeParams) == 0 {
			return true
		}
		visitSyntax(fn.Body, func(x any) bool {
			ce, ok := x.(*syntax.CastExpr)
			if !ok || ce.X == nil || ce.Type == nil {
				return true
			}
			pt, ok := unparenType(ce.Type).(*syntax.PathType)
			if !ok || pt.Path == nil || pt.Path.QSelf != nil || pt.Path.Global || len(pt.Path.Segments) != 1 {
				return true
			}
			if !fnTypeParams[pt.Path.Segments[0].Name] {
				return true
			}
			xt := ck.exprTys[ce.X]
			if xt.known() && xt.Def.Kind == TDStruct && xt.Def.Mod != nil && xt.Def.Mod.Crate == ck.in.g.main {
				ck.errorf(ce.Pos, "E0605", "non-primitive cast: `%s` as `%s`", diagTypeName(xt), pt.Path.Segments[0].Name)
			}
			return true
		})
		return true
	})
}

// ---------------------------------------------------------------------------
// 35. E0308: higher-ranked fn pointer subtype mismatch (`for<'a> fn(Inv<'a>, Inv<'a>)` -> `for<'a, 'b> fn(Inv<'a>, Inv<'b>)`)

func (ck *checker) wcCheckHrtbFnPtrMismatch(f *syntax.File) {
	isInvariantParam := func(t syntax.Type) bool {
		if rt, ok := unparenType(t).(*syntax.RefType); ok && rt.Mut {
			return true
		}
		pt, ok := unparenType(t).(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
			return false
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
		td, ok := ent.(*TypeDef)
		if !ok || td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
			return false
		}
		// Check if any field of td has `&mut`, `*mut`, `Cell`, `RefCell`, `UnsafeCell`, or `fn(&'a ...)` (invariant in lifetime).
		inv := false
		for _, fld := range td.Fields {
			visitSyntax(fld.Type, func(n any) bool {
				switch y := n.(type) {
				case *syntax.RefType:
					if y.Mut {
						inv = true
						return false
					}
				case *syntax.PtrType:
					if y.Mut {
						inv = true
						return false
					}
				case *syntax.FnPtrType:
					inv = true
					return false
				case *syntax.PathType:
					if y.Path != nil && len(y.Path.Segments) > 0 {
						nm := y.Path.Segments[len(y.Path.Segments)-1].Name
						if nm == "Cell" || nm == "RefCell" || nm == "UnsafeCell" {
							inv = true
							return false
						}
					}
				}
				return true
			})
			if inv {
				break
			}
		}
		return inv
	}

	visitSyntax(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) || fn.Body == nil {
			return true
		}
		localFnPtrs := map[string]*syntax.FnPtrType{}
		visitSyntax(fn.Body, func(x any) bool {
			ls, ok := x.(*syntax.LetStmt)
			if !ok || ls.Type == nil {
				return true
			}
			fp, ok := unparenType(ls.Type).(*syntax.FnPtrType)
			if !ok {
				return true
			}
			if ip, ok := ls.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
				localFnPtrs[ip.Name] = fp
			}
			if ls.Init != nil && len(fp.ForLifetimes) >= 2 {
				if pe, ok := unparenExpr(ls.Init).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
					if src := localFnPtrs[pe.Path.Segments[0].Name]; src != nil && len(src.ForLifetimes) == 1 && len(src.Params) == len(fp.Params) && len(fp.Params) >= 2 {
						if isInvariantParam(fp.Params[0]) {
							ck.errorf(pe.Path.Pos, "E0308", "mismatched types: one type is more general than the other")
						}
					}
				}
			}
			return true
		})
		return true
	})
}
