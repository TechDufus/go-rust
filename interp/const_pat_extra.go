package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Extra checks for consts, patterns, exhaustiveness, unsafe, assignments,
// closures, opaque types, and attribute argument counts.

// checkConstPatExtra runs file-level extra checks from checkCrate.
func (ck *checker) checkConstPatExtra(f *syntax.File) {
	ck.checkConstFnInTrait(f)
	ck.checkExtraAttrE0805(f)
	ck.checkRecursiveOpaque(f)
	ck.checkLifetimeInferE0803(f)
}

// ---------------------------------------------------------------------------
// E0379: functions in traits / trait impls cannot be declared const

func (ck *checker) checkConstFnInTrait(f *syntax.File) {
	if ck.anyFeature() {
		return
	}
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.TraitItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			for _, sub := range x.Items {
				if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) && fn.Sig.Const {
					ck.errorf(fn.Pos, "E0379", "functions in traits cannot be declared const")
				}
			}
		case *syntax.ImplItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			if x.Trait != nil {
				for _, sub := range x.Items {
					if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) && fn.Sig.Const {
						ck.errorf(fn.Pos, "E0379", "functions in trait impls cannot be declared const")
					}
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// E0805: malformed attribute / cfg! macro input with wrong argument count

// attrE0805Code refines E0539 -> E0805 for attributes where rustc reports
// E0805 for wrong argument count in a parenthesized list.
func attrE0805Code(path string, list [][]syntax.Token, isList bool) string {
	switch path {
	case "inline":
		if isList && len(list) != 1 {
			return "E0805"
		}
	case "cfg":
		if isList && len(list) != 1 {
			return "E0805"
		}
	}
	return ""
}

// cfgNotE0805 reports E0805 when a `not(...)` predicate inside cfg/cfg! has != 1 argument.
func cfgNotE0805(p []syntax.Token) string {
	if len(p) >= 3 && p[0].Is("not") && p[1].Is("(") && p[len(p)-1].Is(")") {
		subs := splitTopCommas(p[2 : len(p)-1])
		if len(subs) != 1 {
			return "E0805"
		}
	}
	return ""
}

// checkExtraAttrE0805 reports E0805 for:
//   - #[link(..., cfg())] / #[link(..., cfg(a, b))]
//   - #[link_ordinal()] / #[link_ordinal(a, b)]
//   - cfg!(...) macro calls with wrong argument count or not() with != 1 arg
func (ck *checker) checkExtraAttrE0805(f *syntax.File) {
	checkAttr := func(a syntax.Attr) {
		_, list, isList, _, _ := attrForm(a.Tokens)
		switch a.Path {
		case "link_ordinal":
			if isList && len(list) != 1 {
				ck.errorf(attrNamePos(a), "E0805", "malformed `link_ordinal` attribute input")
			}
		case "link":
			if !isList {
				return
			}
			for _, it := range list {
				if len(it) >= 3 && it[0].Is("cfg") && it[1].Is("(") && it[len(it)-1].Is(")") {
					subs := splitTopCommas(it[2 : len(it)-1])
					if len(subs) != 1 {
						ck.errorf(attrNamePos(a), "E0805", "malformed `link` attribute input")
						return
					}
					if cfgNotE0805(subs[0]) == "E0805" {
						ck.errorf(attrNamePos(a), "E0805", "malformed `link` attribute input")
						return
					}
				}
			}
		}
	}

	var checkCfgPred func(toks []syntax.Token) bool
	checkCfgPred = func(toks []syntax.Token) bool {
		if len(toks) >= 3 && toks[1].Is("(") && toks[len(toks)-1].Is(")") {
			subs := splitTopCommas(toks[2 : len(toks)-1])
			switch toks[0].Text {
			case "not":
				if len(subs) != 1 {
					return true
				}
				return checkCfgPred(subs[0])
			case "any", "all":
				for _, s := range subs {
					if checkCfgPred(s) {
						return true
					}
				}
			}
		}
		return false
	}

	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ExternBlockItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			for _, a := range x.Attrs {
				checkAttr(a)
			}
			for _, sub := range x.Items {
				for _, a := range itemAttrs(sub) {
					checkAttr(a)
				}
			}
		case *syntax.MacroCall:
			if x.Path != nil && len(x.Path.Segments) > 0 && x.Path.Segments[len(x.Path.Segments)-1].Name == "cfg" {
				// Avoid flagging custom user-defined macros named cfg.
				if len(x.Path.Segments) == 1 || (x.Path.Segments[0].Name == "std" || x.Path.Segments[0].Name == "core") {
					subs := splitTopCommas(x.Tokens)
					if len(subs) == 1 {
						if code := cfgPredShape(subs[0]); code != "" {
							ck.errorf(x.Pos, code, "malformed `cfg` macro input")
						} else if checkCfgPred(subs[0]) {
							ck.errorf(x.Pos, "E0805", "malformed `cfg` macro input")
						}
					} else {
						ck.errorf(x.Pos, "E0805", "malformed `cfg` macro input")
					}
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// E0529: expected an array or slice, found `T`

func (ck *checker) checkSlicePatTy(p *syntax.SlicePat, t *Ty) {
	if p == nil || !t.known() {
		return
	}
	inner := stripRefs(t)
	if !inner.known() || inner.K == TyParam || inner.K == TyInfer || inner.K == TyDyn || inner.K == TyNever {
		return
	}
	if inner.Def == nil || inner.Def == arrayDef || inner.Def == sliceDef {
		return
	}
	// Do not report on unresolved or placeholder types.
	if inner.Def == litIntDef || inner.Def == litFloatDef {
		return
	}
	ck.errorf(p.Pos, "E0529", "expected an array or slice, found `%s`", diagTypeName(inner))
}

// ---------------------------------------------------------------------------
// E0070 / E0067: invalid left-hand side of assignment / compound assignment

func (ck *checker) checkAssignLHS(e *syntax.AssignExpr) bool {
	if e == nil || e.L == nil {
		return false
	}
	if e.Op == "=" {
		return ck.checkPlainAssignLHS(e.L, e.Pos)
	}
	if !ck.isValidPlaceExpr(e.L) {
		ck.errorf(e.Pos, "E0067", "invalid left-hand side of assignment")
		return true
	}
	return false
}

// isValidPlaceExpr reports whether e is a syntactically/semantically valid
// place expression (for compound assignment LHS, or a leaf of plain assignment).
func (ck *checker) isValidPlaceExpr(e syntax.Expr) bool {
	if e == nil {
		return true
	}
	switch x := e.(type) {
	case *syntax.ParenExpr:
		return ck.isValidPlaceExpr(x.X)
	case *syntax.FieldExpr, *syntax.IndexExpr:
		return true
	case *syntax.UnaryExpr:
		return x.Op == "*"
	case *syntax.MacroExpr:
		// Macro expressions that haven't been expanded here are checked when expanded.
		return true
	case *syntax.PathExpr:
		if x.Path == nil || x.Path.QSelf != nil {
			return true
		}
		// Single-segment local variable?
		if !x.Path.Global && len(x.Path.Segments) == 1 && ck.hasVar(x.Path.Segments[0].Name) {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsValue, ck.mod, nil) })
		switch d := ent.(type) {
		case *ConstDef:
			// `static` is a place (mutability checked elsewhere); `const` is not a place!
			return d.Static
		case *FnDef, *VariantDef, *TypeDef, *nativeFnEntity:
			return false
		}
		return true
	}
	return false
}

// checkPlainAssignLHS validates the LHS of a plain `=` assignment (which allows
// both place expressions and destructuring assignee expressions) and reports
// E0070 for each invalid leaf.
func (ck *checker) checkPlainAssignLHS(e syntax.Expr, assignPos syntax.Pos) bool {
	if e == nil {
		return false
	}
	switch x := e.(type) {
	case *syntax.ParenExpr:
		if rx, ok := unparenExpr(x.X).(*syntax.RangeExpr); ok && rx.Lo == nil && rx.Hi == nil {
			return false // `(..)` is a valid rest destructuring tuple assignee
		}
		return ck.checkPlainAssignLHS(x.X, assignPos)
	case *syntax.UnderscoreExpr, *syntax.FieldExpr, *syntax.IndexExpr, *syntax.MacroExpr:
		return false
	case *syntax.UnaryExpr:
		if x.Op == "*" {
			return false
		}
		ck.errorf(assignPos, "E0070", "invalid left-hand side of assignment")
		return true
	case *syntax.PathExpr:
		if x.Path == nil || x.Path.QSelf != nil {
			return false
		}
		if !x.Path.Global && len(x.Path.Segments) == 1 && ck.hasVar(x.Path.Segments[0].Name) {
			return false
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsValue, ck.mod, nil) })
		switch d := ent.(type) {
		case *ConstDef:
			if d.Static {
				return false
			}
			ck.errorf(assignPos, "E0070", "invalid left-hand side of assignment")
			return true
		case *FnDef, *nativeFnEntity:
			ck.errorf(assignPos, "E0070", "invalid left-hand side of assignment")
			return true
		case *VariantDef, *TypeDef:
			// Unit struct/variant path in destructuring assignment (`None = ...`, `Foo::One = ...`)
			// is syntactically a valid assignee (checked for refutability E0005, not E0070).
			return false
		}
		return false
	case *syntax.TupleExpr:
		bad := false
		for _, el := range x.Elems {
			if rx, ok := unparenExpr(el).(*syntax.RangeExpr); ok && rx.Lo == nil && rx.Hi == nil {
				continue // `..` rest in destructuring tuple
			}
			if ck.checkPlainAssignLHS(el, assignPos) {
				bad = true
			}
		}
		return bad
	case *syntax.ArrayExpr:
		bad := false
		for _, el := range x.Elems {
			if rx, ok := unparenExpr(el).(*syntax.RangeExpr); ok && rx.Lo == nil && rx.Hi == nil {
				continue // `..` rest in destructuring slice/array
			}
			if ck.checkPlainAssignLHS(el, assignPos) {
				bad = true
			}
		}
		return bad
	case *syntax.StructExpr:
		bad := false
		for _, f := range x.Fields {
			if f.Value != nil && ck.checkPlainAssignLHS(f.Value, assignPos) {
				bad = true
			}
		}
		return bad
	case *syntax.CallExpr:
		// Only a tuple struct or tuple variant constructor call is valid on LHS of `=`.
		pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil {
			ck.errorf(assignPos, "E0070", "invalid left-hand side of assignment")
			return true
		}
		isTupleCtor := false
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		switch d := ent.(type) {
		case *VariantDef:
			isTupleCtor = d.Kind == syntax.TupleFields
		case *TypeDef:
			isTupleCtor = d.Kind == TDStruct && d.SKind == syntax.TupleFields
		case nil:
			// Unresolved path (e.g. from macro or unknown external crate):
			// only treat as invalid if it's clearly a known std free fn or assoc fn.
			if len(pe.Path.Segments) == 1 && !pe.Path.Global && ck.hasVar(pe.Path.Segments[0].Name) {
				isTupleCtor = false
			} else if len(pe.Path.Segments) == 1 {
				name := pe.Path.Segments[0].Name
				if name == "Some" || name == "Ok" || name == "Err" {
					isTupleCtor = true
				} else {
					return false // unknown external symbol: conservative
				}
			} else {
				// Multi-segment unresolved: if last segment starts with lowercase, it's a fn call (e.g. Foo::new()).
				last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
				if len(last) > 0 && last[0] >= 'a' && last[0] <= 'z' {
					isTupleCtor = false
				} else {
					return false
				}
			}
		}
		if !isTupleCtor {
			ck.errorf(assignPos, "E0070", "invalid left-hand side of assignment")
			return true
		}
		bad := false
		for _, a := range x.Args {
			if rx, ok := unparenExpr(a).(*syntax.RangeExpr); ok && rx.Lo == nil && rx.Hi == nil {
				continue
			}
			if ck.checkPlainAssignLHS(a, assignPos) {
				bad = true
			}
		}
		return bad
	default:
		// Literals, binary ops, method calls, refs, blocks, if/match, assignments, closures, casts, ranges, etc.
		ck.errorf(assignPos, "E0070", "invalid left-hand side of assignment")
		return true
	}
}

// ---------------------------------------------------------------------------
// E0164: expected tuple struct or tuple variant (assoc fn/const, Self, vec!)

// patKindExtra handles tuple-struct patterns whose path resolves to an
// associated function, associated constant, non-tuple Self constructor, or
// known std associated function (like Path::new).
func (ck *checker) patKindExtra(path *syntax.Path, ent any, tuple bool) bool {
	if !tuple || path == nil || path.QSelf != nil || path.Pos.Line == 0 {
		return false
	}
	name := pathText(path)
	// `Self(...)` where Self is a braced struct (not tuple struct).
	if len(path.Segments) == 1 && !path.Global && path.Segments[0].Name == "Self" {
		if ck.selfTy.known() && ck.selfTy.Def != nil && ck.selfTy.Def.Kind == TDStruct && ck.selfTy.Def.SKind != syntax.TupleFields {
			ck.errorf(path.Pos, "E0164", "expected tuple struct or tuple variant, found self constructor `Self`")
			return true
		}
		return false
	}
	switch e := ent.(type) {
	case *FnDef:
		if e.Impl != nil || e.Trait != nil {
			ck.errorf(path.Pos, "E0164", "expected tuple struct or tuple variant, found associated function `%s`", name)
			return true
		}
	case *ConstDef:
		if !e.Static && len(path.Segments) > 1 {
			ck.errorf(path.Pos, "E0164", "expected tuple struct or tuple variant, found associated constant `%s`", name)
			return true
		}
	case *assocItem:
		// Resolved as an associated item: only report E0164 when it actually
		// exists as an associated fn/const on a user type, or a std associated fn.
		if e.Ty.known() && e.Ty.Def != nil {
			d := e.Ty.Def
			if d.Mod != nil && d.Mod.Crate == ck.in.g.main {
				for _, im := range d.Impls {
					if _, ok := im.Fns[e.Name]; ok {
						ck.errorf(path.Pos, "E0164", "expected tuple struct or tuple variant, found associated function `%s`", name)
						return true
					}
					if _, ok := im.Consts[e.Name]; ok {
						ck.errorf(path.Pos, "E0164", "expected tuple struct or tuple variant, found associated constant `%s`", name)
						return true
					}
				}
			} else if d.Mod != nil && d.Mod.Crate == ck.in.g.std && d.Kind != TDEnum && len(e.Name) > 0 && e.Name[0] >= 'a' && e.Name[0] <= 'z' {
				ck.errorf(path.Pos, "E0164", "expected tuple struct or tuple variant, found associated function `%s`", name)
				return true
			}
		}
	case nil:
		// Multi-segment path whose prefix resolves to a type (struct/enum/prim) and last segment
		// is an associated fn or const on that type.
		if len(path.Segments) >= 2 {
			segs := path.Segments
			last := segs[len(segs)-1].Name
			prefix := &syntax.Path{Pos: path.Pos, Global: path.Global, Segments: segs[:len(segs)-1]}
			var pent any
			ck.quiet(func() { pent = ck.in.resolvePathIn(prefix, nsType, ck.mod, nil) })
			if td, ok := pent.(*TypeDef); ok {
				for _, im := range td.Impls {
					if _, ok := im.Fns[last]; ok {
						ck.errorf(path.Pos, "E0164", "expected tuple struct or tuple variant, found associated function `%s`", name)
						return true
					}
					if _, ok := im.Consts[last]; ok {
						ck.errorf(path.Pos, "E0164", "expected tuple struct or tuple variant, found associated constant `%s`", name)
						return true
					}
				}
				if td.Mod != nil && td.Mod.Crate == ck.in.g.std && td.Kind != TDEnum && len(last) > 0 && last[0] >= 'a' && last[0] <= 'z' {
					ck.errorf(path.Pos, "E0164", "expected tuple struct or tuple variant, found associated function `%s`", name)
					return true
				}
			}
		}
	}
	return false
}

// checkPatMacroExtra reports E0164 for `vec![...]` used in pattern position
// (which in rustc expands to a function call in pattern position).
func (ck *checker) checkPatMacroExtra(p *syntax.MacroPat) bool {
	if p == nil || p.Mac == nil || p.Mac.Path == nil || len(p.Mac.Path.Segments) == 0 {
		return false
	}
	last := p.Mac.Path.Segments[len(p.Mac.Path.Segments)-1].Name
	if last == "vec" && (len(p.Mac.Path.Segments) == 1 || p.Mac.Path.Segments[0].Name == "std" || p.Mac.Path.Segments[0].Name == "alloc") {
		ck.errorf(p.Mac.Pos, "E0164", "expected tuple struct or tuple variant, found associated function `vec!`")
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// E0720: cannot resolve opaque type (recursive `impl Trait` return types)

type rpitFnInfo struct {
	fn       *syntax.FnItem
	name     string
	retPos   syntax.Pos
	typePars map[string]bool
	paramTys map[string]syntax.Type // param name -> declared syntax type
}

type rpitEdge struct {
	to      string
	wrapped bool
}

func (ck *checker) checkRecursiveOpaque(f *syntax.File) {
	// Collect functions per lexical scope (file/mod/block) that return an `impl Trait`.
	var walkItems func(items []syntax.Item)
	walkItems = func(items []syntax.Item) {
		rpitFns := map[string]*rpitFnInfo{}
		allFns := map[string]*syntax.FnItem{}
		for _, it := range items {
			switch x := it.(type) {
			case *syntax.FnItem:
				if !ck.in.cfgAttrs(x.Attrs) {
					continue
				}
				allFns[x.Name] = x
				if x.Body != nil && typeContainsImplTrait(x.Sig.Ret) {
					tp := map[string]bool{}
					for _, gp := range x.Sig.Generics.Params {
						if gp.Kind == syntax.TypeParam {
							tp[gp.Name] = true
						}
					}
					pt := map[string]syntax.Type{}
					for _, prm := range x.Sig.Params {
						if ip, ok := prm.Pat.(*syntax.IdentPat); ok && prm.Type != nil {
							pt[ip.Name] = prm.Type
						}
					}
					rpitFns[x.Name] = &rpitFnInfo{
						fn:       x,
						name:     x.Name,
						retPos:   typePos(x.Sig.Ret),
						typePars: tp,
						paramTys: pt,
					}
				}
				if x.Body != nil {
					ck.walkBlockItemsForOpaque(x.Body, walkItems)
				}
			case *syntax.ModItem:
				if ck.in.cfgAttrs(x.Attrs) {
					walkItems(x.Items)
				}
			}
		}
		if len(rpitFns) == 0 {
			return
		}
		ck.analyzeRpitGroup(rpitFns, allFns)
	}
	walkItems(f.Items)
}

func (ck *checker) walkBlockItemsForOpaque(b *syntax.BlockExpr, walkItems func([]syntax.Item)) {
	var nested []syntax.Item
	for _, st := range b.Stmts {
		if is, ok := st.(*syntax.ItemStmt); ok {
			nested = append(nested, is.Item)
		}
	}
	if len(nested) > 0 {
		walkItems(nested)
	}
}

func typeContainsImplTrait(t syntax.Type) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		switch n.(type) {
		case *syntax.ImplTraitType:
			found = true
			return false
		case *syntax.FnPtrType, *syntax.DynTraitType:
			return false
		}
		return !found
	})
	return found
}

func (ck *checker) analyzeRpitGroup(rpitFns map[string]*rpitFnInfo, allFns map[string]*syntax.FnItem) {
	edges := map[string][]rpitEdge{}
	reported := map[string]bool{}

	for name, info := range rpitFns {
		// Collect helper bindings inside the body that wrap a type-param parameter
		// e.g. `if let Some(t) = maybe(t)` where `maybe<T>(_: T) -> Option<&'static T>`.
		wrappedLocals := findWrappedParamBindings(info, allFns)

		var retExprs []syntax.Expr
		collectReturnExprs(info.fn.Body, &retExprs)

		for _, re := range retExprs {
			// Check direct polymorphic self-recursion: `opaque(Some(t))` or `_g(t_wrapped)`.
			if ce, ok := unparenExpr(re).(*syntax.CallExpr); ok {
				if callee := directCalleeName(ce); callee == name {
					if polyRecursiveCall(ce, info, wrappedLocals) {
						if !reported[name] {
							reported[name] = true
							ck.errorf(info.retPos, "E0720", "cannot resolve opaque type")
						}
					}
				}
			}
			// Collect edges to RPIT functions reachable in this return expression.
			collectRpitReturnEdges(re, false, rpitFns, &edges, name)
		}
	}

	// For each RPIT function, check if it participates in a cycle with at least one wrapped edge.
	for start, info := range rpitFns {
		if reported[start] {
			continue
		}
		if hasWrappedCycle(start, edges) {
			reported[start] = true
			ck.errorf(info.retPos, "E0720", "cannot resolve opaque type")
		}
	}
}

func directCalleeName(ce *syntax.CallExpr) string {
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.Global || pe.Path.QSelf != nil || len(pe.Path.Segments) != 1 {
		return ""
	}
	return pe.Path.Segments[0].Name
}

// collectReturnExprs gathers the tail expression and all `return expr` expressions
// of a function body (not descending into nested fn items or closures).
func collectReturnExprs(b *syntax.BlockExpr, out *[]syntax.Expr) {
	if b == nil {
		return
	}
	var walkTail func(e syntax.Expr)
	walkTail = func(e syntax.Expr) {
		if e == nil {
			return
		}
		switch x := unparenExpr(e).(type) {
		case *syntax.BlockExpr:
			if len(x.Stmts) > 0 {
				if es, ok := x.Stmts[len(x.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
					walkTail(es.Expr)
				}
			}
		case *syntax.IfExpr:
			walkTail(x.Then)
			if x.Else != nil {
				walkTail(x.Else)
			}
		case *syntax.MatchExpr:
			for _, arm := range x.Arms {
				walkTail(arm.Body)
			}
		default:
			*out = append(*out, x)
		}
	}
	walkTail(b)

	// Also walk for explicit `return expr` statements.
	var walkRets func(n any)
	walkRets = func(n any) {
		visitSyntax(n, func(cur any) bool {
			switch x := cur.(type) {
			case *syntax.FnItem, *syntax.ClosureExpr:
				return false
			case *syntax.ReturnExpr:
				if x.X != nil {
					*out = append(*out, x.X)
				}
				return false
			}
			return true
		})
	}
	walkRets(b)
}

// collectRpitReturnEdges records edges from src to RPIT functions called in e.
// wrapped=true means the return value of the call is embedded inside a type
// constructor, tuple, closure, or passed as an argument to another RPIT call.
func collectRpitReturnEdges(e syntax.Expr, wrapped bool, rpitFns map[string]*rpitFnInfo, edges *map[string][]rpitEdge, src string) {
	if e == nil {
		return
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.CallExpr:
		callee := directCalleeName(x)
		if _, isRpit := rpitFns[callee]; isRpit {
			(*edges)[src] = append((*edges)[src], rpitEdge{to: callee, wrapped: wrapped})
			// Passing an RPIT call's result into another RPIT call wraps its opaque type!
			for _, arg := range x.Args {
				collectRpitReturnEdges(arg, true, rpitFns, edges, src)
			}
			return
		}
		// Any other call (e.g. tuple struct constructor `Foo(bar())`, `Some(bar())`):
		// wraps its argument's type in the result type.
		for _, arg := range x.Args {
			collectRpitReturnEdges(arg, true, rpitFns, edges, src)
		}
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			collectRpitReturnEdges(el, true, rpitFns, edges, src)
		}
	case *syntax.ArrayExpr:
		for _, el := range x.Elems {
			collectRpitReturnEdges(el, true, rpitFns, edges, src)
		}
	case *syntax.StructExpr:
		for _, f := range x.Fields {
			collectRpitReturnEdges(f.Value, true, rpitFns, edges, src)
		}
	case *syntax.RefExpr:
		collectRpitReturnEdges(x.X, true, rpitFns, edges, src)
	case *syntax.ClosureExpr:
		collectRpitReturnEdges(x.Body, true, rpitFns, edges, src)
	case *syntax.BlockExpr:
		if len(x.Stmts) > 0 {
			if es, ok := x.Stmts[len(x.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
				collectRpitReturnEdges(es.Expr, wrapped, rpitFns, edges, src)
			}
		}
	case *syntax.IfExpr:
		collectRpitReturnEdges(x.Then, wrapped, rpitFns, edges, src)
		if x.Else != nil {
			collectRpitReturnEdges(x.Else, wrapped, rpitFns, edges, src)
		}
	case *syntax.MatchExpr:
		for _, arm := range x.Arms {
			collectRpitReturnEdges(arm.Body, wrapped, rpitFns, edges, src)
		}
	}
}

// hasWrappedCycle reports whether start can reach start again along edges using
// at least one wrapped=true edge.
func hasWrappedCycle(start string, edges map[string][]rpitEdge) bool {
	type state struct {
		node    string
		wrapped bool
	}
	visited := map[state]bool{}
	var dfs func(cur string, seenWrapped bool) bool
	dfs = func(cur string, seenWrapped bool) bool {
		for _, ed := range edges[cur] {
			nw := seenWrapped || ed.wrapped
			if ed.to == start && nw {
				return true
			}
			st := state{ed.to, nw}
			if !visited[st] {
				visited[st] = true
				if dfs(ed.to, nw) {
					return true
				}
			}
		}
		return false
	}
	return dfs(start, false)
}

// findWrappedParamBindings detects locals rebound from a helper call like
// `if let Some(t) = maybe(t)` where `maybe<T>(_: T) -> Option<&'static T>`
// adds a type layer around the argument's type.
func findWrappedParamBindings(info *rpitFnInfo, allFns map[string]*syntax.FnItem) map[string]bool {
	out := map[string]bool{}
	if len(info.typePars) == 0 {
		return out
	}
	visitSyntax(info.fn.Body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.FnItem, *syntax.ClosureExpr:
			return false
		case *syntax.LetExpr:
			if ce, ok := unparenExpr(x.X).(*syntax.CallExpr); ok {
				hname := directCalleeName(ce)
				hfn := allFns[hname]
				if hfn != nil && len(ce.Args) == 1 {
					if argPe, ok := unparenExpr(ce.Args[0]).(*syntax.PathExpr); ok && len(argPe.Path.Segments) == 1 {
						argName := argPe.Path.Segments[0].Name
						if _, isParam := info.paramTys[argName]; isParam && helperWrapsInOptionRef(hfn) {
							if tsp, ok := x.Pat.(*syntax.TupleStructPat); ok && len(tsp.Elems) == 1 {
								if ip, ok := tsp.Elems[0].(*syntax.IdentPat); ok {
									out[ip.Name] = true
								}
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

func helperWrapsInOptionRef(fn *syntax.FnItem) bool {
	if len(fn.Sig.Generics.Params) == 0 || fn.Sig.Ret == nil {
		return false
	}
	tp := ""
	for _, gp := range fn.Sig.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			tp = gp.Name
			break
		}
	}
	if tp == "" {
		return false
	}
	pt, ok := fn.Sig.Ret.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Option" || last.Args == nil || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
		return false
	}
	// Check if Option's inner type wraps T (e.g. `&'static T`, `Box<T>`, `Vec<T>`).
	inner := last.Args.Args[0].Type
	if p, ok := inner.(*syntax.PathType); ok && len(p.Path.Segments) == 1 && p.Path.Segments[0].Name == tp {
		return false
	}
	mentionsT := false
	visitSyntax(inner, func(n any) bool {
		if p, ok := n.(*syntax.PathType); ok && len(p.Path.Segments) == 1 && p.Path.Segments[0].Name == tp {
			mentionsT = true
			return false
		}
		return !mentionsT
	})
	return mentionsT
}

// polyRecursiveCall reports whether a self-recursive call passes a wrapped version
// of one of its generic parameters (expanding the type parameter on each recursion).
func polyRecursiveCall(ce *syntax.CallExpr, info *rpitFnInfo, wrappedLocals map[string]bool) bool {
	if len(info.typePars) == 0 {
		return false
	}
	for _, arg := range ce.Args {
		switch a := unparenExpr(arg).(type) {
		case *syntax.PathExpr:
			if len(a.Path.Segments) == 1 && wrappedLocals[a.Path.Segments[0].Name] {
				return true
			}
		case *syntax.CallExpr, *syntax.TupleExpr, *syntax.ArrayExpr, *syntax.StructExpr, *syntax.RefExpr:
			// Check if this wrapping expression mentions a parameter whose type uses a type param.
			mentionsGenericParam := false
			visitSyntax(a, func(n any) bool {
				if pe, ok := n.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 {
					if pt, ok := info.paramTys[pe.Path.Segments[0].Name]; ok && rpitTypeMentionsAny(pt, info.typePars) {
						mentionsGenericParam = true
						return false
					}
				}
				return !mentionsGenericParam
			})
			if mentionsGenericParam {
				return true
			}
		}
	}
	return false
}

func rpitTypeMentionsAny(t syntax.Type, names map[string]bool) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if pt, ok := n.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && names[pt.Path.Segments[0].Name] {
			found = true
			return false
		}
		return !found
	})
	return found
}

// ---------------------------------------------------------------------------
// E0133: extra unsafe operation checks

// stdUnsafeExtra maps std type names (beyond realStdUnsafeMethods) to unsafe
// inherent methods / associated functions.
var stdUnsafeExtra = map[string]map[string]bool{
	"Pin":         {"new_unchecked": true, "get_unchecked_mut": true, "map_unchecked": true, "map_unchecked_mut": true, "into_inner_unchecked": true},
	"NonNull":     {"new_unchecked": true, "as_ref": true, "as_mut": true},
	"MaybeUninit": {"assume_init": true, "assume_init_ref": true, "assume_init_mut": true, "assume_init_drop": true, "assume_init_read": true},
	"Box":         {"from_raw": true, "from_raw_in": true},
	"Rc":          {"from_raw": true},
	"Arc":         {"from_raw": true},
}

// stdUnsafeFreeFns maps std module paths to unsafe free functions.
var stdUnsafeFreeFns = map[string]map[string]bool{
	"ptr":  {"read": true, "read_unaligned": true, "read_volatile": true, "write": true, "write_bytes": true, "write_unaligned": true, "write_volatile": true, "copy": true, "copy_nonoverlapping": true, "swap": true, "swap_nonoverlapping": true, "replace": true, "drop_in_place": true},
	"mem":  {"transmute": true, "transmute_copy": true, "zeroed": true, "uninitialized": true},
	"hint": {"unreachable_unchecked": true},
}

// checkUnsafeMethodExtra reports E0133 when calling a user-defined `unsafe fn`
// method on receiver type d.
func (ck *checker) checkUnsafeMethodExtra(e *syntax.MethodCallExpr, recv, b *Ty) {
	if !b.known() || b.Def == nil {
		return
	}
	d := b.Def
	// Check user inherent and trait impl unsafe methods.
	if d.Mod != nil && d.Mod.Crate == ck.in.g.main {
		for _, im := range d.Impls {
			if f, ok := im.Fns[e.Method]; ok && f.Item != nil && f.Item.Sig.Unsafe {
				ck.unsafeOp(startPos(e), "call to unsafe function `"+d.Name+"::"+e.Method+"`")
				return
			}
		}
	}
	// Check extra std unsafe methods (Pin, NonNull, MaybeUninit, ...).
	if d.Mod != nil && d.Mod.Crate == ck.in.g.std && stdUnsafeExtra[d.Name][e.Method] && !ck.in.g.userMethods[e.Method] {
		ck.unsafeOp(startPos(e), "call to unsafe function `"+d.Name+"::"+e.Method+"`")
	}
}

// checkUnsafeCallExtra reports E0133 for:
//   - calls to extra std unsafe associated fns (`Pin::new_unchecked`, ...)
//   - calls through a local variable bound to an unsafe fn (`let x = f; x()`) or
//     a match/if arm unifying an unsafe fn with a closure (`match ... { "+" => add, "-" => |a, b| ... }`)
//   - calls through a reference to an unsafe fn (`(&ptr::write)(...)`, `(&unsafe_fn)()`)
func (ck *checker) checkUnsafeCallExtra(e *syntax.CallExpr) {
	if e == nil || e.Fn == nil {
		return
	}
	// Case 1: direct path call (`Pin::new_unchecked`, `let x = unsafe_fn; x()`).
	if pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr); ok && pe.Path != nil {
		// Local variable bound to an unsafe fn via callPath.
		if i := ck.varIdx(pe); i >= 0 && ck.vars[i].callPath != nil {
			if what := ck.pathUnsafeFnDesc(ck.vars[i].callPath); what != "" {
				ck.unsafeOp(e.Pos, what)
				return
			}
		}
		// Extra std unsafe assoc fn or free fn (`::std::pin::Pin::new_unchecked`, `ptr::write`).
		if what := ck.stdUnsafePathDesc(pe.Path); what != "" {
			ck.unsafeOp(e.Pos, what)
			return
		}
		return
	}
	// Case 2: call through a reference or parenthesized expression `(&ptr::write)(...)` / `(&f)(...)`.
	cur := unparenExpr(e.Fn)
	for {
		re, ok := cur.(*syntax.RefExpr)
		if !ok || re.Raw {
			break
		}
		cur = unparenExpr(re.X)
	}
	if pe, ok := cur.(*syntax.PathExpr); ok && pe.Path != nil {
		if i := ck.varIdx(pe); i >= 0 && ck.vars[i].callPath != nil {
			if what := ck.pathUnsafeFnDesc(ck.vars[i].callPath); what != "" {
				ck.unsafeOp(e.Pos, what)
				return
			}
		}
		if what := ck.pathUnsafeFnDesc(pe.Path); what != "" {
			ck.unsafeOp(e.Pos, what)
			return
		}
	}
}

func (ck *checker) pathUnsafeFnDesc(p *syntax.Path) string {
	if p == nil {
		return ""
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsValue, ck.mod, nil) })
	if fd, ok := ent.(*FnDef); ok && fd.Item != nil && (fd.Item.Sig.Unsafe || (fd.Foreign && !fd.Item.Sig.Safe)) {
		return "call to unsafe function `" + fd.Name + "`"
	}
	return ck.stdUnsafePathDesc(p)
}

func (ck *checker) stdUnsafePathDesc(p *syntax.Path) string {
	if p == nil || p.QSelf != nil || len(p.Segments) < 2 {
		return ""
	}
	segs := p.Segments
	last := segs[len(segs)-1].Name
	if ck.in.g.userMethods[last] {
		return ""
	}
	// Check std unsafe assoc fn (`Pin::new_unchecked`, `::std::pin::Pin::new_unchecked`).
	prefix := &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: segs[:len(segs)-1]}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(prefix, nsType, ck.mod, nil) })
	if d, ok := ent.(*TypeDef); ok && d.Mod != nil && d.Mod.Crate == ck.in.g.std {
		if stdUnsafeExtra[d.Name][last] {
			return "call to unsafe function `" + d.Name + "::" + last + "`"
		}
	}
	// Check std unsafe free fn (`ptr::write`, `std::ptr::write`, `core::mem::transmute`).
	prev := segs[len(segs)-2].Name
	if stdUnsafeFreeFns[prev][last] {
		// Verify it's not a user module item.
		var vent any
		ck.quiet(func() { vent = ck.in.resolvePathIn(p, nsValue, ck.mod, nil) })
		if fd, ok := vent.(*FnDef); ok && fd.Mod != nil && fd.Mod.Crate == ck.in.g.main {
			return ""
		}
		return "call to unsafe function `" + prev + "::" + last + "`"
	}
	return ""
}

// noteUnsafeFnLocal records an unsafe fn path on a local bound from a `match`
// or `if` expression whose arms coerce an unsafe fn with closures (e.g.
// `let foo = match "+" { "+" => add, "-" => |a, b| ... };`).
func (ck *checker) noteUnsafeFnLocal(s *syntax.LetStmt, mark int) {
	if s.Init == nil || len(ck.vars) != mark+1 || ck.vars[mark].callPath != nil {
		return
	}
	ip, ok := s.Pat.(*syntax.IdentPat)
	if !ok || ip.ByRef || ip.Sub != nil {
		return
	}
	if p := ck.findUnsafeFnBranchPath(s.Init); p != nil {
		ck.vars[mark].callPath = p
	}
}

func (ck *checker) findUnsafeFnBranchPath(e syntax.Expr) *syntax.Path {
	switch x := unparenExpr(e).(type) {
	case *syntax.MatchExpr:
		for _, arm := range x.Arms {
			if p := ck.findUnsafeFnLeafPath(arm.Body); p != nil {
				return p
			}
		}
	case *syntax.IfExpr:
		if p := ck.findUnsafeFnLeafPath(x.Then); p != nil {
			return p
		}
		if x.Else != nil {
			if p := ck.findUnsafeFnLeafPath(x.Else); p != nil {
				return p
			}
		}
	}
	return nil
}

func (ck *checker) findUnsafeFnLeafPath(e syntax.Expr) *syntax.Path {
	cur := unparenExpr(e)
	if b, ok := cur.(*syntax.BlockExpr); ok && len(b.Stmts) == 1 {
		if es, ok := b.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
			cur = unparenExpr(es.Expr)
		}
	}
	if pe, ok := cur.(*syntax.PathExpr); ok && pe.Path != nil {
		if ck.pathUnsafeFnDesc(pe.Path) != "" {
			return pe.Path
		}
	}
	return nil
}

// keep strings imported for upcoming batches
var _ = strings.HasPrefix

// ---------------------------------------------------------------------------
// E0529 (deep tree check for let-else, match, if-let, struct fields behind refs)

func (ck *checker) checkSlicePatTree(pat syntax.Pat, t *Ty) {
	if pat == nil || !t.known() {
		return
	}
	var walk func(p syntax.Pat, ty *Ty)
	walk = func(p syntax.Pat, ty *Ty) {
		if p == nil || !ty.known() {
			return
		}
		switch q := p.(type) {
		case *syntax.ParenPat:
			walk(q.Elem, ty)
		case *syntax.OrPat:
			for _, a := range q.Alts {
				walk(a, ty)
			}
		case *syntax.IdentPat:
			if q.Sub != nil {
				walk(q.Sub, ty)
			}
		case *syntax.RefPat:
			if ty.Def == refDef {
				walk(q.Elem, ty.arg(0))
			}
		case *syntax.SlicePat:
			ck.checkSlicePatTy(q, ty)
			inner := stripRefs(ty)
			if inner.known() && (inner.Def == arrayDef || inner.Def == sliceDef) {
				elTy := inner.arg(0)
				for _, el := range q.Elems {
					if !isRestPat(el) {
						walk(el, elTy)
					}
				}
			}
		case *syntax.TuplePat:
			inner := stripRefs(ty)
			if !inner.known() || inner.Def != tupleDef {
				return
			}
			rest := -1
			for i, el := range q.Elems {
				if isRestPat(el) {
					rest = i
					break
				}
			}
			n := len(inner.Args)
			for i, el := range q.Elems {
				var et *Ty
				switch {
				case rest < 0 && i < n:
					et = inner.Args[i]
				case rest >= 0 && i < rest && i < n:
					et = inner.Args[i]
				case rest >= 0 && i > rest:
					idx := n - (len(q.Elems) - i)
					if idx >= 0 && idx < n {
						et = inner.Args[idx]
					}
				}
				walk(el, et)
			}
		case *syntax.TupleStructPat:
			inner := stripRefs(ty)
			if !inner.known() {
				return
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(q.Path, nsValue, ck.mod, nil) })
			def, fields := patEntFields(ent)
			if def == nil || inner.Def != def {
				return
			}
			rest := -1
			for i, el := range q.Elems {
				if isRestPat(el) {
					rest = i
					break
				}
			}
			for i, el := range q.Elems {
				fi := -1
				switch {
				case rest < 0 && i < len(fields):
					fi = i
				case rest >= 0 && i < rest && i < len(fields):
					fi = i
				case rest >= 0 && i > rest:
					idx := len(fields) - (len(q.Elems) - i)
					if idx >= 0 && idx < len(fields) {
						fi = idx
					}
				}
				if fi >= 0 {
					var ft *Ty
					ck.quiet(func() { ft = ck.fieldTy(def, &fields[fi], inner.Args) })
					walk(el, ft)
				}
			}
		case *syntax.StructPat:
			inner := stripRefs(ty)
			if !inner.known() {
				return
			}
			var ent any
			ck.quiet(func() {
				d, v, _ := ck.in.resolveStructPath(q.Path, ck.frame())
				if v != nil {
					ent = v
				} else if d != nil {
					ent = d
				}
			})
			def, fields := patEntFields(ent)
			if def == nil || inner.Def != def {
				return
			}
			for _, f := range q.Fields {
				for i := range fields {
					if fields[i].Name == f.Name {
						var ft *Ty
						ck.quiet(func() { ft = ck.fieldTy(def, &fields[i], inner.Args) })
						walk(f.Pat, ft)
						break
					}
				}
			}
		}
	}
	walk(pat, t)
}

// ---------------------------------------------------------------------------
// E0510: cannot assign / mutably borrow in match guard & slice index invalidation

type guardPlace struct {
	varIdx int
	fields []string // field path under varIdx (empty means whole local)
}

// checkMatchGuardMut checks arm i's guard in match expression e for E0510:
// assigning to or mutably borrowing a place of e.X that has been inspected
// by arms 0..=i (or bound by arm i, or bounds-checked in e.X via slice indexing).
func (ck *checker) checkMatchGuardMut(e *syntax.MatchExpr, armIdx int) {
	arm := e.Arms[armIdx]
	if arm.Guard == nil || e.X == nil {
		return
	}
	rootIdx, basePath := ck.scrutPlacePath(e.X)
	if rootIdx < 0 {
		return
	}
	// Collect inspected/bound field paths relative to rootIdx.
	var protected [][]string
	// If e.X contains an index expression (e.g. `match s[0]`), the indexed
	// base's length has already been bounds-checked before arm matching.
	if hasIndexInExpr(e.X) {
		protected = append(protected, nil) // root itself is protected
	}
	for j := 0; j <= armIdx; j++ {
		if !ck.in.cfgAttrs(e.Arms[j].Attrs) {
			continue
		}
		isThis := j == armIdx
		collectInspectedPaths(ck, e.Arms[j].Pat, basePath, isThis, &protected)
	}
	if len(protected) == 0 {
		return
	}
	rootName := ck.vars[rootIdx].name
	ck.walkGuardMutations(arm.Guard, rootIdx, rootName, protected)
}

// scrutPlacePath extracts the root local index and field path (ignoring derefs
// and indices, since mutating a pointer/slice invalidates derefs/indices through it)
// of a match scrutinee expression.
func (ck *checker) scrutPlacePath(e syntax.Expr) (int, []string) {
	var fields []string
	cur := unparenExpr(e)
	for {
		switch x := cur.(type) {
		case *syntax.FieldExpr:
			fields = append(fields, x.Name)
			cur = unparenExpr(x.X)
		case *syntax.UnaryExpr:
			if x.Op == "*" {
				fields = nil // deref means the root pointer/ref itself is read
				cur = unparenExpr(x.X)
				continue
			}
			return -1, nil
		case *syntax.IndexExpr:
			fields = nil
			cur = unparenExpr(x.X)
		case *syntax.PathExpr:
			idx := ck.varIdx(x)
			if idx < 0 {
				return -1, nil
			}
			// Reverse fields
			for i, j := 0, len(fields)-1; i < j; i, j = i+1, j-1 {
				fields[i], fields[j] = fields[j], fields[i]
			}
			return idx, fields
		default:
			return -1, nil
		}
	}
}

func hasIndexInExpr(e syntax.Expr) bool {
	cur := unparenExpr(e)
	for {
		switch x := cur.(type) {
		case *syntax.IndexExpr:
			return true
		case *syntax.FieldExpr:
			cur = unparenExpr(x.X)
		case *syntax.UnaryExpr:
			if x.Op == "*" {
				cur = unparenExpr(x.X)
				continue
			}
			return false
		default:
			return false
		}
	}
}

// collectInspectedPaths records every place path inspected by pattern p (or
// bound by p when includeBinds is true).
func collectInspectedPaths(ck *checker, p syntax.Pat, prefix []string, includeBinds bool, out *[][]string) {
	if p == nil {
		return
	}
	addPrefix := func(path []string) {
		cp := make([]string, len(path))
		copy(cp, path)
		*out = append(*out, cp)
	}
	switch q := p.(type) {
	case *syntax.WildPat, *syntax.RestPat:
		return
	case *syntax.ParenPat:
		collectInspectedPaths(ck, q.Elem, prefix, includeBinds, out)
	case *syntax.OrPat:
		for _, a := range q.Alts {
			collectInspectedPaths(ck, a, prefix, includeBinds, out)
		}
	case *syntax.IdentPat:
		if !ck.in.identIsBinding(q, ck.frame()) {
			// Constant or unit variant pattern: inspects the value!
			addPrefix(prefix)
			return
		}
		if includeBinds {
			addPrefix(prefix)
		}
		if q.Sub != nil {
			collectInspectedPaths(ck, q.Sub, prefix, includeBinds, out)
		}
	case *syntax.LitPat, *syntax.RangePat, *syntax.PathPat, *syntax.SlicePat:
		addPrefix(prefix)
	case *syntax.RefPat:
		// Matching `&pat` dereferences the reference (reads the pointer) when
		// it inspects or binds inside, or even `&_` on `&bool` reads the pointer.
		addPrefix(prefix)
		collectInspectedPaths(ck, q.Elem, prefix, includeBinds, out)
	case *syntax.TuplePat:
		for i, el := range q.Elems {
			if isRestPat(el) {
				break
			}
			next := append(append([]string(nil), prefix...), itoaSimple(i))
			collectInspectedPaths(ck, el, next, includeBinds, out)
		}
	case *syntax.TupleStructPat:
		// Enum variant inspects the discriminant at prefix.
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(q.Path, nsValue, ck.mod, nil) })
		if _, isVar := ent.(*VariantDef); isVar {
			addPrefix(prefix)
		}
		for i, el := range q.Elems {
			if isRestPat(el) {
				break
			}
			next := append(append([]string(nil), prefix...), itoaSimple(i))
			collectInspectedPaths(ck, el, next, includeBinds, out)
		}
	case *syntax.StructPat:
		var isVar bool
		ck.quiet(func() {
			_, v, _ := ck.in.resolveStructPath(q.Path, ck.frame())
			isVar = v != nil
		})
		if isVar {
			addPrefix(prefix)
		}
		for _, f := range q.Fields {
			next := append(append([]string(nil), prefix...), f.Name)
			collectInspectedPaths(ck, f.Pat, next, includeBinds, out)
		}
	}
}

func itoaSimple(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func pathsOverlap(a, b []string) bool {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func formatGuardPlace(rootName string, fields []string) string {
	if len(fields) == 0 {
		return rootName
	}
	return rootName + "." + strings.Join(fields, ".")
}

func (ck *checker) walkGuardMutations(guard syntax.Expr, rootIdx int, rootName string, protected [][]string) {
	overlaps := func(fields []string) bool {
		for _, p := range protected {
			if pathsOverlap(p, fields) {
				return true
			}
		}
		return false
	}

	var walk func(e syntax.Expr, inClosure bool, closurePos syntax.Pos)
	walk = func(e syntax.Expr, inClosure bool, closurePos syntax.Pos) {
		if e == nil {
			return
		}
		visitSyntax(e, func(n any) bool {
			switch x := n.(type) {
			case *syntax.FnItem:
				return false
			case *syntax.BlockExpr:
				if !inClosure && blockDivergesUnconditionally(x) {
					return false
				}
			case *syntax.ClosureExpr:
				// A closure in a guard that mutates the scrutinee mutably borrows it at closure creation!
				pos := x.Pos
				if inClosure {
					pos = closurePos
				}
				walk(x.Body, true, pos)
				return false
			case *syntax.AssignExpr:
				li, lp := ck.scrutPlacePath(x.L)
				if li == rootIdx && overlaps(lp) {
					if inClosure {
						ck.errorf(closurePos, "E0510", "cannot mutably borrow `%s` in match guard", rootName)
					} else {
						ck.errorf(startPos(x.L), "E0510", "cannot assign `%s` in match guard", formatGuardPlace(rootName, lp))
					}
				}
			case *syntax.RefExpr:
				if x.Mut && !x.Raw {
					li, lp := ck.scrutPlacePath(x.X)
					if li == rootIdx && overlaps(lp) {
						at := x.Pos
						if inClosure {
							at = closurePos
						}
						ck.errorf(at, "E0510", "cannot mutably borrow `%s` in match guard", formatGuardPlace(rootName, lp))
					}
				}
			}
			return true
		})
	}
	walk(guard, false, syntax.Pos{})
}

// blockDivergesUnconditionally reports whether block b certainly diverges
// (returns, breaks, continues, or panics) without ever producing a value.
func blockDivergesUnconditionally(b *syntax.BlockExpr) bool {
	if b == nil || len(b.Stmts) == 0 {
		return false
	}
	for _, st := range b.Stmts {
		switch s := st.(type) {
		case *syntax.ExprStmt:
			if exprDivergesUnconditionally(s.Expr) {
				return true
			}
		case *syntax.MacroStmt:
			if s.Mac != nil && s.Mac.Path != nil && len(s.Mac.Path.Segments) > 0 {
				name := s.Mac.Path.Segments[len(s.Mac.Path.Segments)-1].Name
				if name == "panic" || name == "unreachable" || name == "todo" || name == "unimplemented" {
					return true
				}
			}
		}
	}
	return false
}

func exprDivergesUnconditionally(e syntax.Expr) bool {
	if e == nil {
		return false
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.ReturnExpr, *syntax.BreakExpr, *syntax.ContinueExpr:
		return true
	case *syntax.MacroExpr:
		if x.Mac != nil && x.Mac.Path != nil && len(x.Mac.Path.Segments) > 0 {
			name := x.Mac.Path.Segments[len(x.Mac.Path.Segments)-1].Name
			return name == "panic" || name == "unreachable" || name == "todo" || name == "unimplemented"
		}
	case *syntax.BlockExpr:
		return blockDivergesUnconditionally(x)
	}
	return false
}

// checkSliceIndexInvalidation reports E0510 when an indexing expression
// `x[i1][i2]` modifies `x` inside `i2` after `x[i1]` has bounds-checked a
// dynamically-sized slice `x` (NOT a fixed-size array).
func (ck *checker) checkSliceIndexInvalidation(e *syntax.IndexExpr) {
	if e == nil || e.X == nil || e.Index == nil {
		return
	}
	// Walk through outer indexing base `e.X`: if any inner IndexExpr indexes
	// a slice (not an array) rooted in local variable v, mutating v in e.Index is E0510.
	cur := unparenExpr(e.X)
	for {
		ix, ok := cur.(*syntax.IndexExpr)
		if !ok {
			break
		}
		bt := stripRefs(ck.exprTys[ix.X])
		if bt.known() && bt.Def == sliceDef {
			if rootIdx, _ := ck.scrutPlacePath(ix.X); rootIdx >= 0 {
				rootName := ck.vars[rootIdx].name
				visitSyntax(e.Index, func(n any) bool {
					switch x := n.(type) {
					case *syntax.FnItem:
						return false
					case *syntax.AssignExpr:
						if li, _ := ck.scrutPlacePath(x.L); li == rootIdx {
							ck.errorf(startPos(x.L), "E0510", "cannot assign `%s` in indexing expression", rootName)
						}
					case *syntax.RefExpr:
						if x.Mut && !x.Raw {
							if li, _ := ck.scrutPlacePath(x.X); li == rootIdx {
								ck.errorf(x.Pos, "E0510", "cannot mutably borrow `%s` in indexing expression", rootName)
							}
						}
					}
					return true
				})
			}
		}
		cur = unparenExpr(ix.X)
	}
}

// ---------------------------------------------------------------------------
// E0508: cannot move out of type `[T; N]`, a non-copy array (and `[T]` slice)

// indexMoveArray reports E0508 when indexing an array `[T; N]` (directly or
// through Deref like `Wrap<[T; N]>`) moves out a non-Copy element.
func (ck *checker) indexMoveArray(ix *syntax.IndexExpr) bool {
	if ix == nil {
		return false
	}
	it := ck.exprTys[ix.Index]
	if it.known() && !isIntDef(it.Def) {
		return false
	}
	if _, isRange := unparenExpr(ix.Index).(*syntax.RangeExpr); isRange {
		return false
	}
	xt := ck.exprTys[ix.X]
	arrTy := ck.peelToArrayOrSlice(xt)
	if !arrTy.known() {
		return false
	}
	if arrTy.Def == arrayDef {
		ck.errorf(startPos(ix), "E0508", "cannot move out of type `%s`, a non-copy array", diagTypeName(arrTy))
		return true
	}
	return false
}

// peelToArrayOrSlice peels references, Box, and overloaded Deref to find an
// underlying `[T; N]` array or `[T]` slice.
func (ck *checker) peelToArrayOrSlice(t *Ty) *Ty {
	cur := t
	for range 6 {
		if !cur.known() {
			return nil
		}
		if cur.Def == arrayDef || cur.Def == sliceDef {
			return cur
		}
		if cur.Def == refDef || cur.Def == boxDef {
			cur = cur.arg(0)
			continue
		}
		if target, _, overloaded := ck.derefTargetTy(cur); overloaded && target.known() {
			cur = target
			continue
		}
		return nil
	}
	return nil
}

// checkPatIndexArrayMove reports E0508 when a pattern (`if let Some(mut val) = wrap[0]`,
// `let Some(x) = arr[0]`, `match arr[0] { Some(x) => ... }`) moves a non-Copy value
// by value out of an indexed array `[T; N]` (including through Deref).
func (ck *checker) checkPatIndexArrayMove(pat syntax.Pat, scrut syntax.Expr, scrutTy *Ty) bool {
	if pat == nil || scrut == nil {
		return false
	}
	ix, ok := unparenExpr(scrut).(*syntax.IndexExpr)
	if !ok {
		return false
	}
	arrTy := ck.peelToArrayOrSlice(ck.exprTys[ix.X])
	if !arrTy.known() || arrTy.Def != arrayDef {
		return false
	}
	if _, isRange := unparenExpr(ix.Index).(*syntax.RangeExpr); isRange {
		return false
	}
	if !scrutTy.known() {
		scrutTy = arrTy.arg(0)
	}
	if !ck.patMovesNonCopyValue(pat, scrutTy) {
		return false
	}
	ck.errorf(startPos(ix), "E0508", "cannot move out of type `%s`, a non-copy array", diagTypeName(arrTy))
	return true
}

func (ck *checker) patMovesNonCopyValue(pat syntax.Pat, t *Ty) bool {
	found := false
	var walk func(p syntax.Pat, ty *Ty, mode patBindMode)
	walk = func(p syntax.Pat, ty *Ty, mode patBindMode) {
		if p == nil || found {
			return
		}
		switch q := p.(type) {
		case *syntax.ParenPat:
			walk(q.Elem, ty, mode)
		case *syntax.OrPat:
			for _, a := range q.Alts {
				walk(a, ty, mode)
			}
		case *syntax.IdentPat:
			if !ck.in.identIsBinding(q, ck.frame()) {
				return
			}
			if !q.ByRef && (mode == patBMValue || q.Mut) && ck.movesTy(ty) {
				found = true
				return
			}
			if q.Sub != nil {
				walk(q.Sub, ty, mode)
			}
		case *syntax.RefPat:
			if ty.known() && ty.Def == refDef {
				walk(q.Elem, ty.arg(0), patBMValue)
			}
		case *syntax.TuplePat:
			inner, m, _, _ := peelPatRefs(ty, mode, false, false)
			if inner.known() && inner.Def == tupleDef {
				for i, el := range q.Elems {
					if i < len(inner.Args) {
						walk(el, inner.Args[i], m)
					}
				}
			}
		case *syntax.SlicePat:
			inner, m, _, _ := peelPatRefs(ty, mode, false, false)
			if inner.known() && (inner.Def == arrayDef || inner.Def == sliceDef) {
				elTy := inner.arg(0)
				for _, el := range q.Elems {
					if !isRestPat(el) {
						walk(el, elTy, m)
					}
				}
			}
		case *syntax.TupleStructPat:
			inner, m, _, _ := peelPatRefs(ty, mode, false, false)
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(q.Path, nsValue, ck.mod, nil) })
			def, fields := patEntFields(ent)
			if def != nil && inner.known() && inner.Def == def {
				for i, el := range q.Elems {
					if i < len(fields) {
						var ft *Ty
						ck.quiet(func() { ft = ck.fieldTy(def, &fields[i], inner.Args) })
						walk(el, ft, m)
					}
				}
			}
		case *syntax.StructPat:
			inner, m, _, _ := peelPatRefs(ty, mode, false, false)
			var ent any
			ck.quiet(func() {
				d, v, _ := ck.in.resolveStructPath(q.Path, ck.frame())
				if v != nil {
					ent = v
				} else if d != nil {
					ent = d
				}
			})
			def, fields := patEntFields(ent)
			if def != nil && inner.known() && inner.Def == def {
				for _, f := range q.Fields {
					for i := range fields {
						if fields[i].Name == f.Name {
							var ft *Ty
							ck.quiet(func() { ft = ck.fieldTy(def, &fields[i], inner.Args) })
							walk(f.Pat, ft, m)
							break
						}
					}
				}
			}
		}
	}
	walk(pat, t, patBMValue)
	return found
}

// ---------------------------------------------------------------------------
// E0004 & E0005 helpers: constValue expansion, associated const resolution,
// destructuring assignment refutability, and extra for-loop iterator element types

// resolveAssocConst resolves `Type::CONST` (e.g. `Opcode::OP1`, `Tag::ExifIFDPointer`)
// to its *ConstDef if it is an associated const on a user type.
func (ck *checker) resolveAssocConst(p *syntax.Path) *ConstDef {
	if p == nil || p.QSelf != nil || len(p.Segments) < 2 {
		return nil
	}
	segs := p.Segments
	last := segs[len(segs)-1].Name
	prefix := &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: segs[:len(segs)-1]}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(prefix, nsType, ck.mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok {
		return nil
	}
	for _, im := range td.Impls {
		if c, ok := im.Consts[last]; ok && c != nil {
			return &ConstDef{Name: c.Name, Mod: im.Mod, Type: c.Type, Expr: c.Value}
		}
	}
	return nil
}

// constValueExtra lowers richer constant initializers in patterns:
// tuples, tuple struct/variant calls, struct literals, unit variants, and
// references to other constants (including associated constants).
func (ex *exh) constValueExtra(e syntax.Expr, t *Ty, mod *Module, depth int) *dpat {
	if e == nil || depth > 16 {
		abortExh()
	}
	ck := ex.ck
	if mod == nil {
		mod = ck.mod
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.LitExpr:
		return ex.lit(x, t)
	case *syntax.UnaryExpr:
		if x.Op == "-" {
			return ex.lit(x, t)
		}
	case *syntax.RefExpr:
		if x.Mut || x.Raw {
			abortExh()
		}
		if t.known() && t.Def == refDef {
			return &dpat{k: cSingle, shape: "ref", fields: []*dpat{ex.constValueExtra(x.X, t.arg(0), mod, depth+1)}}
		}
		return ex.constValueExtra(x.X, t, mod, depth+1)
	case *syntax.ArrayExpr:
		if !t.known() {
			abortExh()
		}
		elems := make([]*dpat, len(x.Elems))
		for i, el := range x.Elems {
			elems[i] = ex.constValueExtra(el, t.arg(0), mod, depth+1)
		}
		switch t.Def {
		case arrayDef:
			if t.Len == len(elems) {
				return &dpat{k: cSingle, shape: "array", fields: elems}
			}
		case sliceDef:
			return &dpat{k: cSlice, pre: elems}
		}
	case *syntax.TupleExpr:
		var tys []*Ty
		if t.known() && t.Def == tupleDef && len(t.Args) == len(x.Elems) {
			tys = t.Args
		}
		fields := make([]*dpat, len(x.Elems))
		for i, el := range x.Elems {
			var et *Ty
			if i < len(tys) {
				et = tys[i]
			}
			fields[i] = ex.constValueExtra(el, et, mod, depth+1)
		}
		return &dpat{k: cSingle, shape: "tuple", fields: fields}
	case *syntax.PathExpr:
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsValue, mod, nil) })
		if ent == nil {
			if ac := ck.resolveAssocConstIn(x.Path, mod); ac != nil {
				ent = ac
			}
		}
		switch d := ent.(type) {
		case *VariantDef:
			if d.Kind != syntax.UnitStruct {
				abortExh()
			}
			if d.Def.Mod == nil || (d.Def.Mod.Crate != ck.in.g.main && !(d.Def.Mod.Crate == ck.in.g.std && exhaustiveStd[d.Def.Name])) {
				abortExh()
			}
			var args []*Ty
			if t.known() && t.K == TyDef && t.Def == d.Def {
				args = t.Args
			}
			return &dpat{k: cVar, idx: d.Idx, def: d.Def, args: args, behindRef: ex.behindRef}
		case *TypeDef:
			if d.Kind != TDStruct || d.SKind != syntax.UnitStruct {
				abortExh()
			}
			return &dpat{k: cSingle, shape: d.Name}
		case *ConstDef:
			if !d.Static && d.Expr != nil {
				ct := t
				if (!ct.known() || ct.Def == litIntDef) && d.Type != nil {
					ck.quiet(func() { ct = ck.in.resolveTyIn(d.Type, d.Mod, nil, nil) })
				}
				return ex.constValueExtra(d.Expr, ct, d.Mod, depth+1)
			}
		}
	case *syntax.CallExpr:
		pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil {
			abortExh()
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, mod, nil) })
		var def *TypeDef
		var fields []FieldDef
		p := &dpat{}
		switch d := ent.(type) {
		case *VariantDef:
			if d.Kind != syntax.TupleFields || len(d.Fields) != len(x.Args) {
				abortExh()
			}
			if d.Def.Mod == nil || (d.Def.Mod.Crate != ck.in.g.main && !(d.Def.Mod.Crate == ck.in.g.std && exhaustiveStd[d.Def.Name])) {
				abortExh()
			}
			def, fields = d.Def, d.Fields
			p.k, p.idx, p.def, p.behindRef = cVar, d.Idx, def, ex.behindRef
		case *TypeDef:
			if d.Kind != TDStruct || d.SKind != syntax.TupleFields || len(d.Fields) != len(x.Args) {
				abortExh()
			}
			def, fields = d, d.Fields
			p.k, p.shape, p.tuple = cSingle, d.Name, true
		default:
			abortExh()
		}
		var args []*Ty
		if t.known() && t.K == TyDef && t.Def == def {
			args = t.Args
		}
		if p.k == cVar {
			p.args = args
		}
		p.fields = make([]*dpat, len(fields))
		for i := range fields {
			ft := ck.fieldTy(def, &fields[i], args)
			p.fields[i] = ex.constValueExtra(x.Args[i], ft, mod, depth+1)
		}
		return p
	case *syntax.StructExpr:
		var def *TypeDef
		var fields []FieldDef
		p := &dpat{}
		var sd *TypeDef
		var vd *VariantDef
		ck.quiet(func() { sd, vd, _ = ck.in.resolveStructPath(x.Path, &Frame{mod: mod}) })
		if vd != nil {
			if vd.Def.Mod == nil || (vd.Def.Mod.Crate != ck.in.g.main && !(vd.Def.Mod.Crate == ck.in.g.std && exhaustiveStd[vd.Def.Name])) {
				abortExh()
			}
			def, fields = vd.Def, vd.Fields
			p.k, p.idx, p.def, p.behindRef = cVar, vd.Idx, def, ex.behindRef
		} else if sd != nil && sd.Kind == TDStruct {
			def, fields = sd, sd.Fields
			p.k, p.shape = cSingle, sd.Name
		} else {
			abortExh()
		}
		var args []*Ty
		if t.known() && t.K == TyDef && t.Def == def {
			args = t.Args
		}
		if p.k == cVar {
			p.args = args
		}
		byName := map[string]syntax.Expr{}
		for _, f := range x.Fields {
			byName[f.Name] = f.Value
		}
		p.fields = make([]*dpat, len(fields))
		for i := range fields {
			fv, ok := byName[fields[i].Name]
			if !ok {
				abortExh()
			}
			ft := ck.fieldTy(def, &fields[i], args)
			p.fields[i] = ex.constValueExtra(fv, ft, mod, depth+1)
		}
		return p
	}
	abortExh()
	return nil
}

func (ck *checker) resolveAssocConstIn(p *syntax.Path, mod *Module) *ConstDef {
	if p == nil || p.QSelf != nil || len(p.Segments) < 2 {
		return nil
	}
	segs := p.Segments
	last := segs[len(segs)-1].Name
	prefix := &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: segs[:len(segs)-1]}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(prefix, nsType, mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok {
		return nil
	}
	for _, im := range td.Impls {
		if c, ok := im.Consts[last]; ok && c != nil {
			return &ConstDef{Name: c.Name, Mod: im.Mod, Type: c.Type, Expr: c.Value}
		}
	}
	return nil
}

// checkDestructAssignRefutable reports E0005 when the LHS of a plain `=`
// destructuring assignment is a refutable pattern (e.g. `None = Some(3);`,
// `Foo::One = Foo::One;`).
func (ck *checker) checkDestructAssignRefutable(lhs syntax.Expr, rhsTy *Ty) {
	if lhs == nil {
		return
	}
	pat := ck.exprToAssigneePat(lhs)
	if pat == nil {
		return
	}
	ex := &exh{ck: ck}
	var useful bool
	var w []string
	if !catchAbort(func() { useful, w = ex.useful([][]*dpat{{ex.lower(pat, rhsTy)}}, 1) }) || !useful {
		return
	}
	ck.deferErr(CheckError{
		Pos:  patStart(pat),
		Code: "E0005",
		Msg:  "refutable pattern in assignment: pattern `" + w[0] + "` not covered",
	})
}

// exprToAssigneePat converts a destructuring assignment LHS into a syntax.Pat
// for refutability checking (only when it contains a destructuring pattern such
// as an enum variant, tuple, array, or struct literal; plain place expressions
// return nil).
func (ck *checker) exprToAssigneePat(e syntax.Expr) syntax.Pat {
	if e == nil {
		return nil
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.PathExpr:
		if x.Path == nil || x.Path.QSelf != nil {
			return nil
		}
		if !x.Path.Global && len(x.Path.Segments) == 1 && ck.hasVar(x.Path.Segments[0].Name) {
			return nil // plain local variable assignment
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsValue, ck.mod, nil) })
		if _, ok := ent.(*VariantDef); ok {
			return &syntax.PathPat{Path: x.Path}
		}
		return nil
	case *syntax.CallExpr:
		pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil {
			return nil
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		switch d := ent.(type) {
		case *VariantDef:
			if d.Kind != syntax.TupleFields {
				return nil
			}
		case *TypeDef:
			if d.Kind != TDStruct || d.SKind != syntax.TupleFields {
				return nil
			}
		default:
			return nil
		}
		elems := make([]syntax.Pat, len(x.Args))
		for i, a := range x.Args {
			if rx, ok := unparenExpr(a).(*syntax.RangeExpr); ok && rx.Lo == nil && rx.Hi == nil {
				elems[i] = &syntax.RestPat{Pos: rx.Pos}
			} else if sp := ck.exprToAssigneePat(a); sp != nil {
				elems[i] = sp
			} else {
				elems[i] = &syntax.WildPat{Pos: startPos(a)}
			}
		}
		return &syntax.TupleStructPat{Path: pe.Path, Elems: elems}
	case *syntax.TupleExpr:
		hasSub := false
		elems := make([]syntax.Pat, len(x.Elems))
		for i, el := range x.Elems {
			if rx, ok := unparenExpr(el).(*syntax.RangeExpr); ok && rx.Lo == nil && rx.Hi == nil {
				elems[i] = &syntax.RestPat{Pos: rx.Pos}
			} else if sp := ck.exprToAssigneePat(el); sp != nil {
				elems[i] = sp
				hasSub = true
			} else {
				elems[i] = &syntax.WildPat{Pos: startPos(el)}
			}
		}
		if !hasSub {
			return nil
		}
		return &syntax.TuplePat{Elems: elems, Pos: x.Pos}
	case *syntax.ArrayExpr:
		elems := make([]syntax.Pat, len(x.Elems))
		for i, el := range x.Elems {
			if rx, ok := unparenExpr(el).(*syntax.RangeExpr); ok && rx.Lo == nil && rx.Hi == nil {
				elems[i] = &syntax.RestPat{Pos: rx.Pos}
			} else if sp := ck.exprToAssigneePat(el); sp != nil {
				elems[i] = sp
			} else {
				elems[i] = &syntax.WildPat{Pos: startPos(el)}
			}
		}
		return &syntax.SlicePat{Elems: elems, Pos: x.Pos}
	case *syntax.StructExpr:
		var vd *VariantDef
		var sd *TypeDef
		ck.quiet(func() { sd, vd, _ = ck.in.resolveStructPath(x.Path, ck.frame()) })
		if vd == nil && sd == nil {
			return nil
		}
		hasSub := vd != nil
		var fps []syntax.FieldPat
		for _, f := range x.Fields {
			var fp syntax.Pat
			if sp := ck.exprToAssigneePat(f.Value); sp != nil {
				fp = sp
				hasSub = true
			} else {
				fp = &syntax.WildPat{Pos: startPos(f.Value)}
			}
			fps = append(fps, syntax.FieldPat{Name: f.Name, Pat: fp})
		}
		if !hasSub {
			return nil
		}
		return &syntax.StructPat{Path: x.Path, Fields: fps, Rest: x.Rest}
	}
	return nil
}

// forItemTyExtra infers the iterator item type for common slice/iterator
// adapter chains like `values.chunks(3).filter(...)` -> `&[u8]`.
func (ck *checker) forItemTyExtra(iter syntax.Expr) *Ty {
	cur := unparenExpr(iter)
	for range 8 {
		mc, ok := cur.(*syntax.MethodCallExpr)
		if !ok {
			return nil
		}
		switch mc.Method {
		case "filter", "take", "skip", "rev", "step_by", "inspect", "peekable", "fuse", "cycle":
			cur = unparenExpr(mc.Recv)
			continue
		case "chunks", "chunks_exact", "rchunks", "rchunks_exact", "windows", "chunks_mut", "chunks_exact_mut", "rchunks_mut", "rchunks_exact_mut":
			rt := stripRefs(ck.exprTys[mc.Recv])
			if rt.known() && (rt.Def == vecDef || rt.Def == sliceDef || rt.Def == arrayDef) && rt.arg(0).known() {
				r := defTy(refDef, defTy(sliceDef, rt.arg(0)))
				r.Mut = strings.HasSuffix(mc.Method, "_mut")
				return r
			}
			return nil
		default:
			return nil
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// E0015: extra non-const operations in const / static / const fn contexts

var nonConstAlwaysMacros = map[string]bool{
	"println": true, "print": true, "eprintln": true, "eprint": true,
	"format": true, "dbg": true, "todo": false, "unimplemented": false,
}

// checkConstCallExtra reports E0015 when calling a closure or function pointer
// in a constant context (`constants`, `statics`, `constant functions`).
func (ck *checker) checkConstCallExtra(e *syntax.CallExpr, ft *Ty) {
	if ck.constCtx == "" || ck.anyFeature() || e == nil || e.Fn == nil {
		return
	}
	if _, isCl := unparenExpr(e.Fn).(*syntax.ClosureExpr); isCl {
		ck.errorf(startPos(e), "E0015", "cannot call non-const closure in %s", ck.constCtx)
		return
	}
	if ft.known() && ft.Def == fnPtrDef {
		ck.errorf(startPos(e), "", "function pointer calls are not allowed in %s", ck.constCtx)
		return
	}
	// Associated function on a user type via trait impl (e.g. `Dim3::dim()`):
	// resolvePathIn may return *assocItem rather than *FnDef.
	if pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && len(pe.Path.Segments) >= 2 {
		segs := pe.Path.Segments
		last := segs[len(segs)-1].Name
		prefix := &syntax.Path{Pos: pe.Path.Pos, Global: pe.Path.Global, Segments: segs[:len(segs)-1]}
		var pent any
		ck.quiet(func() { pent = ck.in.resolvePathIn(prefix, nsType, ck.mod, nil) })
		if td, ok := pent.(*TypeDef); ok && td.Mod != nil && td.Mod.Crate == ck.in.g.main {
			// Inherent methods shadow trait methods; if an inherent `const fn` of
			// the same name exists, the call resolves to it and is valid.
			for _, im := range td.Impls {
				if im.Trait == nil {
					if fn, ok := im.Fns[last]; ok && fn.Item != nil && fn.Item.Sig.Const {
						return
					}
				}
			}
			for _, im := range td.Impls {
				if fn, ok := im.Fns[last]; ok && fn.Item != nil && !fn.Item.Sig.Const {
					ck.errorf(startPos(e.Fn), "E0015", "cannot call non-const associated function `%s::%s` in %s", td.Name, last, ck.constCtx)
					return
				}
			}
		}
	}
}

// checkConstForExtra reports E0015 for a `for` loop in a constant context.
func (ck *checker) checkConstForExtra(e *syntax.ForExpr) {
	if ck.constCtx == "" || ck.anyFeature() || e == nil {
		return
	}
	at := e.Pos
	if e.Iter != nil {
		at = startPos(e.Iter)
	}
	ck.errorf(at, "E0015", "cannot use `for` loop in %s", ck.constCtx)
}

// checkConstMacroExtra reports E0015 for non-const formatting macros in a
// constant context (`println!`, `format!`, `panic!("{:?}", 0)`, `format_args!("{}", 0)`).
func (ck *checker) checkConstMacroExtra(mac *syntax.MacroCall) {
	if ck.constCtx == "" || ck.anyFeature() || mac == nil || mac.Path == nil || len(mac.Path.Segments) == 0 {
		return
	}
	segs := mac.Path.Segments
	name := segs[len(segs)-1].Name
	if len(segs) > 1 && segs[0].Name != "std" && segs[0].Name != "core" && segs[0].Name != "alloc" {
		return
	}
	if nonConstAlwaysMacros[name] {
		ck.errorf(mac.Pos, "E0015", "cannot call non-const formatting macro in %s", ck.constCtx)
		return
	}
	if name == "panic" || name == "format_args" {
		args := splitTopCommas(mac.Tokens)
		if len(args) >= 2 && len(args[0]) == 1 && args[0][0].Kind == syntax.Str {
			fmtStr := args[0][0].Val
			// `{:?}`, `{:#?}`, `{:x}`, etc. are never const-formatting.
			if strings.Contains(fmtStr, "{:") {
				ck.errorf(mac.Pos, "E0015", "cannot call non-const formatting macro in %s", ck.constCtx)
				return
			}
			// `format_args!("{}", 0)` or `panic!("{}", 0)` with non-string literal arg.
			for _, arg := range args[1:] {
				if len(arg) == 1 && (arg[0].Kind == syntax.Int || arg[0].Kind == syntax.Float || arg[0].Kind == syntax.Char || arg[0].Is("true") || arg[0].Is("false")) {
					ck.errorf(mac.Pos, "E0015", "cannot call non-const formatting macro in %s", ck.constCtx)
					return
				}
			}
		}
	}
}

// checkConstDerefCoerce reports E0015 when a `const` or `static` initializer
// performs a non-const Deref coercion (`static S: &B = &A;` where `A: Deref<Target = B>`).
func (ck *checker) checkConstDerefCoerce(val syntax.Expr, wantTy syntax.Type, ctx string) {
	if ck.anyFeature() || val == nil || wantTy == nil {
		return
	}
	re, ok := unparenExpr(val).(*syntax.RefExpr)
	if !ok || re.Raw {
		return
	}
	wt := ck.resolve(wantTy)
	if !wt.known() || wt.Def != refDef {
		return
	}
	gt := ck.exprTys[re.X]
	if !gt.known() {
		return
	}
	gtBase := stripRefs(gt)
	if !gtBase.known() || gtBase.Def.Mod == nil || gtBase.Def.Mod.Crate != ck.in.g.main {
		return
	}
	wantInner := wt.arg(0)
	if !wantInner.known() || wantInner.Def == gtBase.Def {
		return
	}
	if target, _, overloaded := ck.derefTargetTy(gtBase); overloaded && target.known() && target.Def == wantInner.Def {
		ck.errorf(startPos(val), "E0015", "cannot perform non-const deref coercion on `%s` in %s", diagTypeName(gtBase), ctx)
	}
}

// ---------------------------------------------------------------------------
// E0493: destructor of `T` cannot be evaluated at compile-time

var constDropStdTypes = map[string]bool{
	"Box": true, "String": true, "Vec": true, "VecDeque": true,
	"HashMap": true, "HashSet": true, "BTreeMap": true, "BTreeSet": true,
	"Rc": true, "Arc": true, "CString": true, "OsString": true, "PathBuf": true,
}

var constNoDropStdTypes = map[string]bool{
	"ManuallyDrop": true, "MaybeUninit": true, "PhantomData": true, "PhantomPinned": true,
}

// constTyNeedsDrop reports whether a value of type t certainly (or for an
// unconstrained generic/impl-Trait parameter, potentially) needs drop at compile time.
func (ck *checker) constTyNeedsDrop(t *Ty, copyParams map[string]bool, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	switch t.K {
	case TyParam:
		if copyParams[t.Name] {
			return false
		}
		return true
	case TyDyn:
		if t.IsImpl {
			for _, tr := range t.Traits {
				if tr != nil && tr.Name == "Copy" {
					return false
				}
			}
			return true
		}
		return false
	}
	if !t.known() || t.Def == nil {
		return false
	}
	d := t.Def
	switch {
	case d == refDef || d == ptrDef || d == fnPtrDef || d == fnItemDef || d == boolDef || d == charDef || isIntDef(d) || isFloatDef(d):
		return false
	case d.Mod != nil && d.Mod.Crate == ck.in.g.std && constNoDropStdTypes[d.Name]:
		return false
	case d == boxDef || d == stringDef || d == vecDef || (d.Mod != nil && d.Mod.Crate == ck.in.g.std && constDropStdTypes[d.Name]):
		return true
	case d == arrayDef:
		if t.Len == 0 {
			return false // zero-length array `[T; 0]` has no elements to drop
		}
		for _, a := range t.Args {
			if ck.constTyNeedsDrop(a, copyParams, depth+1) {
				return true
			}
		}
		return false
	case d == tupleDef || d == optionDef || d == resultDef:
		for _, a := range t.Args {
			if ck.constTyNeedsDrop(a, copyParams, depth+1) {
				return true
			}
		}
		return false
	}
	if d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum) {
		if ck.implementsDrop(d) {
			return true
		}
		if d.Derives["Copy"] || ck.userImplements(d, "Copy") {
			return false
		}
		// If d has a valid `const N: usize` generic parameter and an array field `[T; N]`,
		// `N` might be instantiated to `0` (zero elements -> no drop!). Only treat `[T; N]`
		// as needing drop when its length is not zero (or when the const param is invalid, e.g. `const N: u16`).
		hasZeroConstArg := ck.structHasZeroUsizeConst(d, t)
		for i := range d.Fields {
			if hasZeroConstArg && isArrayOfConstParam(d.Fields[i].Type) {
				continue
			}
			var ft *Ty
			ck.quiet(func() { ft = ck.fieldTy(d, &d.Fields[i], t.Args) })
			if ck.constTyNeedsDrop(ft, copyParams, depth+1) {
				return true
			}
		}
		for _, v := range d.Variants {
			for i := range v.Fields {
				var ft *Ty
				ck.quiet(func() { ft = ck.fieldTy(d, &v.Fields[i], t.Args) })
				if ck.constTyNeedsDrop(ft, copyParams, depth+1) {
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) constCopyParams(g *syntax.Generics) map[string]bool {
	out := map[string]bool{}
	if g == nil {
		return out
	}
	boundImpliesCopy := func(b syntax.Bound) bool {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			return false
		}
		if b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Copy" {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil) })
		if tr, ok := ent.(*TraitDef); ok && tr != nil {
			return ck.traitImpliesCopy(tr, 0)
		}
		return false
	}
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam {
			for _, b := range p.Bounds {
				if boundImpliesCopy(b) {
					out[p.Name] = true
				}
			}
		}
	}
	for _, w := range g.Where {
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
			for _, b := range w.Bounds {
				if boundImpliesCopy(b) {
					out[pt.Path.Segments[0].Name] = true
				}
			}
		}
	}
	return out
}

func (ck *checker) traitImpliesCopy(tr *TraitDef, depth int) bool {
	if tr == nil || depth > 8 {
		return false
	}
	if tr.Name == "Copy" {
		return true
	}
	if tr.Item == nil {
		return false
	}
	for _, sb := range tr.Item.Supertraits {
		if sb.Trait == nil || len(sb.Trait.Segments) == 0 {
			continue
		}
		if sb.Trait.Segments[len(sb.Trait.Segments)-1].Name == "Copy" {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(sb.Trait, nsType, tr.Mod, nil) })
		if sup, ok := ent.(*TraitDef); ok && ck.traitImpliesCopy(sup, depth+1) {
			return true
		}
	}
	return false
}

func (ck *checker) structHasZeroUsizeConst(d *TypeDef, t *Ty) bool {
	if d == nil {
		return false
	}
	si, ok := d.Item.(*syntax.StructItem)
	if !ok || si == nil {
		return false
	}
	for i, gp := range si.Generics.Params {
		if gp.Kind != syntax.ConstParam {
			continue
		}
		// Only treat as valid zero-len const if the const param has type `usize`!
		if pt, ok := gp.Type.(*syntax.PathType); !ok || pt.Path == nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Name != "usize" {
			continue
		}
		// Check if t.Args[i] is 0 (or if it's an instantiated Blorb<0>, whose Const may be 0 or unresolved).
		if i < len(t.Args) && t.Args[i] != nil {
			if t.Args[i].Const != nil && t.Args[i].Const.N == 0 {
				return true
			}
			if t.Args[i].K == TyInfer || t.Args[i].Def == nil {
				return true
			}
		}
	}
	return false
}

func isArrayOfConstParam(t syntax.Type) bool {
	at, ok := t.(*syntax.ArrayType)
	if !ok || at.Len == nil {
		return false
	}
	if pe, ok := unparenExpr(at.Len).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
		return true
	}
	return false
}

// syntaxTyHasImplNonCopy reports whether syntax type t contains an `impl Trait`
// without a `Copy` bound (e.g. `impl Debug`, `AlanTuring<impl Debug>`).
func syntaxTyHasImplNonCopy(t syntax.Type) bool {
	if t == nil {
		return false
	}
	found := false
	var walk func(ty syntax.Type)
	walk = func(ty syntax.Type) {
		if ty == nil || found {
			return
		}
		switch x := ty.(type) {
		case *syntax.RefType, *syntax.PtrType, *syntax.FnPtrType, *syntax.DynTraitType:
			return
		case *syntax.ParenType:
			walk(x.Elem)
		case *syntax.TupleType:
			for _, el := range x.Elems {
				walk(el)
			}
		case *syntax.ArrayType:
			walk(x.Elem)
		case *syntax.PathType:
			if x.Path != nil && len(x.Path.Segments) > 0 {
				last := x.Path.Segments[len(x.Path.Segments)-1]
				if constNoDropStdTypes[last.Name] {
					return
				}
				if last.Args != nil {
					for _, a := range last.Args.Args {
						walk(a.Type)
					}
				}
			}
		case *syntax.ImplTraitType:
			hasCopy := false
			for _, b := range x.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Copy" {
					hasCopy = true
				}
			}
			if !hasCopy {
				found = true
			}
		}
	}
	walk(t)
	return found
}

// checkConstFnDrops reports E0493 for `const fn` parameters and bodies that
// evaluate a destructor at compile time.
func (ck *checker) checkConstFnDrops(sig *syntax.FnSig, body *syntax.BlockExpr) {
	if sig == nil || !sig.Const || body == nil || ck.anyFeature() {
		return
	}
	copyParams := ck.constCopyParams(&sig.Generics)
	// Also inherit enclosing impl Copy bounds.
	if ck.curImpl != nil {
		for k := range ck.constCopyParams(&ck.curImpl.Generics) {
			copyParams[k] = true
		}
	}
	// Check self parameter (`self: R` or `mut self`).
	if sig.SelfParam != nil && !sig.SelfParam.Ref {
		var selfParamTy *Ty
		if sig.SelfParam.Type != nil {
			selfParamTy = ck.resolve(sig.SelfParam.Type)
		} else {
			selfParamTy = ck.selfTy
		}
		if ck.constTyNeedsDrop(selfParamTy, copyParams, 0) {
			if !exprMovesName(body, "self") {
				ck.errorf(sig.SelfParam.Pos, "E0493", "destructor of `%s` cannot be evaluated at compile-time", diagTypeName(selfParamTy))
			}
		}
	}
	// Check regular parameters.
	for _, p := range sig.Params {
		pTy := ck.resolve(p.Type)
		needsDrop := ck.constTyNeedsDrop(pTy, copyParams, 0) || syntaxTyHasImplNonCopy(p.Type)
		if !needsDrop {
			continue
		}
		switch q := p.Pat.(type) {
		case *syntax.WildPat:
			ck.errorf(q.Pos, "E0493", "destructor of `%s` cannot be evaluated at compile-time", diagTypeName(pTy))
		case *syntax.IdentPat:
			if !q.ByRef && !exprMovesName(body, q.Name) {
				ck.errorf(q.Pos, "E0493", "destructor of `%s` cannot be evaluated at compile-time", diagTypeName(pTy))
			}
		}
	}
	// Check body for dropped temporaries and overwritten/live Drop locals.
	ck.checkConstExprDrops(body, copyParams)
}

// exprMovesName conservatively reports whether identifier `name` appears in any
// by-value position inside body (return, call arg, tuple/struct/array element
// NOT immediately projected away, let RHS, assignment RHS, match scrutinee, etc.).
func exprMovesName(body *syntax.BlockExpr, name string) bool {
	moved := false
	var walk func(e syntax.Expr, inPlace bool)
	walk = func(e syntax.Expr, inPlace bool) {
		if e == nil || moved {
			return
		}
		switch x := unparenExpr(e).(type) {
		case *syntax.PathExpr:
			if !inPlace && x.Path != nil && !x.Path.Global && x.Path.QSelf == nil && len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == name {
				moved = true
			}
		case *syntax.FieldExpr:
			// `(x, ()).1` drops `x`, does NOT move `x` out!
			if te, ok := unparenExpr(x.X).(*syntax.TupleExpr); ok {
				for i, el := range te.Elems {
					if itoaSimple(i) == x.Name {
						walk(el, inPlace)
					}
				}
				return
			}
			// `self.0` where self is a parameter: reading a field does not consume self whole unless self itself is moved.
			walk(x.X, true)
		case *syntax.IndexExpr:
			walk(x.X, true)
			walk(x.Index, false)
		case *syntax.RefExpr:
			walk(x.X, true)
		case *syntax.UnaryExpr:
			if x.Op == "*" {
				walk(x.X, true)
			} else {
				walk(x.X, false)
			}
		case *syntax.BlockExpr:
			for _, st := range x.Stmts {
				switch s := st.(type) {
				case *syntax.LetStmt:
					walk(s.Init, false)
					if s.Else != nil {
						walk(s.Else, false)
					}
				case *syntax.ExprStmt:
					walk(s.Expr, s.Semi)
				case *syntax.MacroStmt:
					if s.Mac != nil {
						for _, tok := range s.Mac.Tokens {
							if tok.Kind == syntax.Ident && tok.Text == name {
								moved = true
								return
							}
						}
					}
				}
			}
		case *syntax.ReturnExpr:
			walk(x.X, false)
		case *syntax.BreakExpr:
			walk(x.X, false)
		case *syntax.CallExpr:
			walk(x.Fn, false)
			for _, a := range x.Args {
				walk(a, false)
			}
		case *syntax.MethodCallExpr:
			walk(x.Recv, true)
			for _, a := range x.Args {
				walk(a, false)
			}
		case *syntax.TupleExpr:
			for _, el := range x.Elems {
				walk(el, false)
			}
		case *syntax.ArrayExpr:
			for _, el := range x.Elems {
				walk(el, false)
			}
		case *syntax.StructExpr:
			for _, f := range x.Fields {
				walk(f.Value, false)
			}
			walk(x.Base, false)
		case *syntax.AssignExpr:
			walk(x.L, true)
			walk(x.R, false)
		case *syntax.IfExpr:
			walk(x.Cond, false)
			walk(x.Then, inPlace)
			walk(x.Else, inPlace)
		case *syntax.MatchExpr:
			walk(x.X, false)
			for _, arm := range x.Arms {
				walk(arm.Guard, false)
				walk(arm.Body, inPlace)
			}
		case *syntax.LoopExpr:
			walk(x.Body, false)
		case *syntax.WhileExpr:
			walk(x.Cond, false)
			walk(x.Body, false)
		case *syntax.BinaryExpr:
			walk(x.L, false)
			walk(x.R, false)
		case *syntax.CastExpr:
			walk(x.X, false)
		case *syntax.MacroExpr:
			if x.Mac != nil {
				for _, tok := range x.Mac.Tokens {
					if tok.Kind == syntax.Ident && tok.Text == name {
						moved = true
						return
					}
				}
			}
		}
	}
	walk(body, false)
	return moved
}

// checkConstExprDrops reports E0493 for:
//  1. Discarded tuple elements that need drop: `(WithDtor, 0).1`, `(U::X, 42).1`, `(x, ()).1`
//  2. Local variables in const/static/const fn overwritten after holding a Drop value
//     (`let mut x = FakeNeedsDrop; x = FakeNeedsDrop;`, `a[0] = String::new()`, loop overwrite)
//     or live with a constructed Drop value at end of block (`let mut x = None; x = Some(FakeNeedsDrop);`)
func (ck *checker) checkConstExprDrops(e syntax.Expr, copyParams map[string]bool) {
	if e == nil || ck.anyFeature() {
		return
	}
	// 1. Discarded tuple elements: `(e0, e1, ...).k`.
	visitSyntax(e, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ClosureExpr, *syntax.FnItem:
			return false
		case *syntax.FieldExpr:
			te, ok := unparenExpr(x.X).(*syntax.TupleExpr)
			if !ok {
				return true
			}
			for i, el := range te.Elems {
				if itoaSimple(i) == x.Name {
					continue
				}
				if ck.constExprValueNeedsDrop(el, copyParams, 0) {
					ck.errorf(startPos(x.X), "E0493", "destructor cannot be evaluated at compile-time")
				}
			}
		}
		return true
	})

	// 2. Local variable overwrite / live-drop tracking in blocks.
	if b, ok := unparenExpr(e).(*syntax.BlockExpr); ok {
		ck.checkConstBlockDrops(b, copyParams)
	}
}

// constExprValueNeedsDrop reports whether expression e certainly evaluates to a
// value whose destructor would run if dropped (conservative: returns false for
// `None`, `&T`, Copy values, unknown calls).
func (ck *checker) constExprValueNeedsDrop(e syntax.Expr, copyParams map[string]bool, depth int) bool {
	if e == nil || depth > 8 {
		return false
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.RefExpr, *syntax.LitExpr:
		return false
	case *syntax.StructExpr:
		if et := ck.exprTys[e]; ck.constTyNeedsDrop(et, copyParams, 0) {
			return true
		}
		var d *TypeDef
		ck.quiet(func() {
			sd, vd, _ := ck.in.resolveStructPath(x.Path, ck.frame())
			if vd != nil {
				d = vd.Def
			} else {
				d = sd
			}
		})
		if d != nil && ck.implementsDrop(d) {
			return true
		}
		for _, f := range x.Fields {
			if ck.constExprValueNeedsDrop(f.Value, copyParams, depth+1) {
				return true
			}
		}
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			if ck.constExprValueNeedsDrop(el, copyParams, depth+1) {
				return true
			}
		}
	case *syntax.ArrayExpr:
		for _, el := range x.Elems {
			if ck.constExprValueNeedsDrop(el, copyParams, depth+1) {
				return true
			}
		}
	case *syntax.PathExpr:
		if x.Path == nil {
			return false
		}
		// `None` never runs a destructor!
		if len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == "None" {
			return false
		}
		// Local variable or param of Drop / unconstrained generic type.
		if i := ck.varIdx(x); i >= 0 {
			return ck.constTyNeedsDrop(ck.vars[i].ty, copyParams, 0)
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsValue, ck.mod, nil) })
		switch d := ent.(type) {
		case *TypeDef:
			// Unit struct with Drop (`WithDtor`, `FakeNeedsDrop`).
			return d.Kind == TDStruct && ck.implementsDrop(d)
		case *ConstDef:
			if !d.Static && d.Expr != nil {
				return ck.constExprValueNeedsDrop(d.Expr, copyParams, depth+1)
			}
		case *assocItem:
			// Associated const on a type parameter (e.g. `U::X` where `U: Foo<T>` and `const X: T`).
			if d.Ty != nil && d.Ty.K == TyParam {
				if et := ck.exprTys[e]; et == nil || ck.constTyNeedsDrop(et, copyParams, 0) {
					return true
				}
			}
		case nil:
			// Unresolved associated const like `U::X` on generic param `U`.
			if len(x.Path.Segments) == 2 && ck.isGeneric(x.Path.Segments[0].Name) {
				return true
			}
		}
	case *syntax.CallExpr:
		pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil {
			return false
		}
		segs := pe.Path.Segments
		last := segs[len(segs)-1].Name
		// `Vec::new()`, `String::new()`, `Box::new(...)`, etc.
		if len(segs) >= 2 && last == "new" && constDropStdTypes[segs[len(segs)-2].Name] {
			return true
		}
		// `Some(drop_val)`, `Ok(drop_val)`, `Err(drop_val)`, or tuple struct ctor `Wrap(drop_val)`.
		if last == "Some" || last == "Ok" || last == "Err" {
			for _, a := range x.Args {
				if ck.constExprValueNeedsDrop(a, copyParams, depth+1) {
					return true
				}
			}
			return false
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		if td, ok := ent.(*TypeDef); ok && td.Kind == TDStruct {
			if ck.implementsDrop(td) {
				return true
			}
			for _, a := range x.Args {
				if ck.constExprValueNeedsDrop(a, copyParams, depth+1) {
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) checkConstBlockDrops(b *syntax.BlockExpr, copyParams map[string]bool) {
	// Track locals declared in this block: whether they have a Drop type,
	// whether they currently hold a live Drop value, and their declaration pos.
	type localDrop struct {
		pos       syntax.Pos
		dropTy    bool // declared type needs drop (even if currently None or uninit)
		holdsDrop bool // definitely initialized with a Drop value
		inited    bool // definitely initialized (even with None)
		movedOut  bool
	}
	locals := map[string]*localDrop{}

	var tailExpr syntax.Expr
	if len(b.Stmts) > 0 {
		if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
			tailExpr = unparenExpr(es.Expr)
		}
	}

	var scanStmts func(stmts []syntax.Stmt, inLoop bool)
	scanStmts = func(stmts []syntax.Stmt, inLoop bool) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *syntax.LetStmt:
				ip, ok := s.Pat.(*syntax.IdentPat)
				if !ok || ip.ByRef {
					continue
				}
				var declTy *Ty
				if s.Type != nil {
					declTy = ck.resolve(s.Type)
				} else if s.Init != nil {
					declTy = ck.exprTys[s.Init]
				}
				isDropTy := ck.constTyNeedsDrop(declTy, copyParams, 0)
				holdsDrop := s.Init != nil && ck.constExprValueNeedsDrop(s.Init, copyParams, 0)
				if holdsDrop {
					isDropTy = true
				}
				locals[ip.Name] = &localDrop{
					pos:       ip.Pos,
					dropTy:    isDropTy,
					holdsDrop: holdsDrop,
					inited:    s.Init != nil,
				}
				// `let _this = self;` where `self` is a Drop param -> `_this` holds Drop.
				if s.Init != nil {
					if pe, ok := unparenExpr(s.Init).(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 {
						if src, exists := locals[pe.Path.Segments[0].Name]; exists && src.holdsDrop {
							locals[ip.Name].holdsDrop = true
							locals[ip.Name].dropTy = true
							src.movedOut = true
						}
					}
				}
			case *syntax.ExprStmt:
				switch x := unparenExpr(s.Expr).(type) {
				case *syntax.AssignExpr:
					if x.Op == "=" {
						// Direct overwrite `x = rhs`.
						if pe, ok := unparenExpr(x.L).(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 {
							lname := pe.Path.Segments[0].Name
							if ld, ok := locals[lname]; ok {
								rhsDrop := ck.constExprValueNeedsDrop(x.R, copyParams, 0)
								rhsFromDropLocal := false
								if rpe, ok := unparenExpr(x.R).(*syntax.PathExpr); ok && len(rpe.Path.Segments) == 1 {
									if rld, ok := locals[rpe.Path.Segments[0].Name]; ok && rld.holdsDrop {
										rhsFromDropLocal = true
										rld.movedOut = true
									}
								}
								// Overwriting a local that already holds a live Drop value, OR
								// reassigning a Drop-typed local inside a loop (which drops on 2nd iteration)!
								if ld.holdsDrop || (inLoop && ld.dropTy && (rhsDrop || rhsFromDropLocal)) {
									ck.errorf(ld.pos, "E0493", "destructor cannot be evaluated at compile-time")
								}
								ld.inited = true
								if rhsDrop || rhsFromDropLocal {
									ld.holdsDrop = true
									ld.dropTy = true
									ld.movedOut = false
								}
							}
						} else if ix, ok := unparenExpr(x.L).(*syntax.IndexExpr); ok {
							// `a[0] = String::new()` or `self.0[0] = other`: assigning into an array
							// of Drop elements drops the previous slot at compile time!
							if ck.constExprValueNeedsDrop(x.R, copyParams, 0) {
								ck.errorf(startPos(x), "E0493", "destructor cannot be evaluated at compile-time")
							} else if rootName := rootIdentName(ix.X); rootName != "" {
								if ld, ok := locals[rootName]; ok && ld.dropTy {
									ck.errorf(startPos(x), "E0493", "destructor cannot be evaluated at compile-time")
								}
							}
						}
					}
				case *syntax.LoopExpr:
					if x.Body != nil {
						scanStmts(x.Body.Stmts, true)
					}
				case *syntax.WhileExpr:
					if x.Body != nil {
						scanStmts(x.Body.Stmts, true)
					}
				}
			}
		}
	}

	scanStmts(b.Stmts, false)

	// Mark locals returned as tail expr or via `break local` / `return local` / `forget(local)`.
	if tailExpr != nil {
		if pe, ok := tailExpr.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 {
			if ld, ok := locals[pe.Path.Segments[0].Name]; ok {
				ld.movedOut = true
			}
		}
	}
	visitSyntax(b, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ClosureExpr, *syntax.FnItem:
			return false
		case *syntax.BreakExpr:
			if pe, ok := unparenExpr(x.X).(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 {
				if ld, ok := locals[pe.Path.Segments[0].Name]; ok {
					ld.movedOut = true
				}
			}
		case *syntax.ReturnExpr:
			if pe, ok := unparenExpr(x.X).(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 {
				if ld, ok := locals[pe.Path.Segments[0].Name]; ok {
					ld.movedOut = true
				}
			}
		case *syntax.CallExpr:
			for _, a := range x.Args {
				if pe, ok := unparenExpr(a).(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 {
					if ld, ok := locals[pe.Path.Segments[0].Name]; ok {
						ld.movedOut = true
					}
				}
			}
		case *syntax.MacroExpr:
			if x.Mac != nil {
				for _, tok := range x.Mac.Tokens {
					if tok.Kind == syntax.Ident {
						if ld, ok := locals[tok.Text]; ok {
							ld.movedOut = true
						}
					}
				}
			}
		case *syntax.MacroStmt:
			if x.Mac != nil {
				for _, tok := range x.Mac.Tokens {
					if tok.Kind == syntax.Ident {
						if ld, ok := locals[tok.Text]; ok {
							ld.movedOut = true
						}
					}
				}
			}
		}
		return true
	})

	for _, ld := range locals {
		if ld.holdsDrop && !ld.movedOut {
			ck.errorf(ld.pos, "E0493", "destructor cannot be evaluated at compile-time")
		}
	}
}

func rootIdentName(e syntax.Expr) string {
	cur := unparenExpr(e)
	for {
		switch x := cur.(type) {
		case *syntax.FieldExpr:
			cur = unparenExpr(x.X)
		case *syntax.IndexExpr:
			cur = unparenExpr(x.X)
		case *syntax.PathExpr:
			if x.Path != nil && len(x.Path.Segments) == 1 {
				return x.Path.Segments[0].Name
			}
			return ""
		default:
			return ""
		}
	}
}

// ---------------------------------------------------------------------------
// E0492: constants cannot refer to interior mutable data

var interiorMutStdTypes = map[string]bool{
	"UnsafeCell": true, "SyncUnsafeCell": true, "Cell": true, "RefCell": true,
	"AtomicBool": true, "AtomicI8": true, "AtomicI16": true, "AtomicI32": true,
	"AtomicI64": true, "AtomicI128": true, "AtomicIsize": true,
	"AtomicU8": true, "AtomicU16": true, "AtomicU32": true, "AtomicU64": true,
	"AtomicU128": true, "AtomicUsize": true, "AtomicPtr": true,
	"Mutex": true, "RwLock": true, "OnceCell": true, "OnceLock": true,
}

// checkConstInteriorMut reports E0492 when a `const` or `static` initializer
// takes a shared reference to a temporary, local, or `const` (NOT a `static`)
// containing active interior-mutable data (`UnsafeCell`, `Cell`, `Atomic*`, ...).
func (ck *checker) checkConstInteriorMut(val syntax.Expr) {
	if val == nil || ck.anyFeature() || ck.threadLocal > 0 {
		return
	}
	// Track locals inside block initializers that are ever initialized/assigned
	// an interior-mutable value (const qualification is sticky, not cleared by overwrite).
	imLocals := map[string]bool{}
	visitSyntax(val, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ClosureExpr, *syntax.FnItem:
			return false
		case *syntax.LetStmt:
			if ip, ok := x.Pat.(*syntax.IdentPat); ok && x.Init != nil && ck.exprHasInteriorMutValue(x.Init, imLocals, 0) {
				imLocals[ip.Name] = true
			}
		case *syntax.AssignExpr:
			if ck.exprHasInteriorMutValue(x.R, imLocals, 0) {
				if rn := rootIdentName(x.L); rn != "" {
					imLocals[rn] = true
				}
			}
		}
		return true
	})

	// Only check shared references that escape into the final constant/static value
	// (not local borrows like `let p = &x as *const _; *p = 1;` whose value is `()`).
	var checkFinal func(e syntax.Expr)
	checkFinal = func(e syntax.Expr) {
		if e == nil {
			return
		}
		switch x := unparenExpr(e).(type) {
		case *syntax.BlockExpr:
			if len(x.Stmts) > 0 {
				if es, ok := x.Stmts[len(x.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
					checkFinal(es.Expr)
				}
			}
		case *syntax.IfExpr:
			checkFinal(x.Then)
			checkFinal(x.Else)
		case *syntax.MatchExpr:
			for _, arm := range x.Arms {
				checkFinal(arm.Body)
			}
		case *syntax.TupleExpr:
			for _, el := range x.Elems {
				checkFinal(el)
			}
		case *syntax.ArrayExpr:
			for _, el := range x.Elems {
				checkFinal(el)
			}
		case *syntax.StructExpr:
			for _, f := range x.Fields {
				checkFinal(f.Value)
			}
		case *syntax.CallExpr:
			for _, a := range x.Args {
				checkFinal(a)
			}
		case *syntax.CastExpr:
			checkFinal(x.X)
		case *syntax.RefExpr:
			if x.Raw || x.Mut {
				return
			}
			if ck.isStaticPlaceExtra(x.X) {
				return
			}
			if ck.exprHasInteriorMutValue(x.X, imLocals, 0) {
				ck.errorf(x.Pos, "E0492", "constants cannot refer to interior mutable data")
			}
		}
	}
	checkFinal(val)
}

func (ck *checker) isStaticPlaceExtra(e syntax.Expr) bool {
	cur := unparenExpr(e)
	for {
		switch x := cur.(type) {
		case *syntax.FieldExpr:
			cur = unparenExpr(x.X)
		case *syntax.IndexExpr:
			cur = unparenExpr(x.X)
		case *syntax.PathExpr:
			if x.Path == nil {
				return false
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsValue, ck.mod, nil) })
			cd, ok := ent.(*ConstDef)
			return ok && cd.Static
		default:
			return false
		}
	}
}

func (ck *checker) exprHasInteriorMutValue(e syntax.Expr, imLocals map[string]bool, depth int) bool {
	if e == nil || depth > 10 {
		return false
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.BlockExpr:
		if len(x.Stmts) > 0 {
			if es, ok := x.Stmts[len(x.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
				return ck.exprHasInteriorMutValue(es.Expr, imLocals, depth+1)
			}
		}
		return false
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			if ck.exprHasInteriorMutValue(el, imLocals, depth+1) {
				return true
			}
		}
	case *syntax.ArrayExpr:
		for _, el := range x.Elems {
			if ck.exprHasInteriorMutValue(el, imLocals, depth+1) {
				return true
			}
		}
	case *syntax.StructExpr:
		for _, f := range x.Fields {
			if ck.exprHasInteriorMutValue(f.Value, imLocals, depth+1) {
				return true
			}
		}
	case *syntax.FieldExpr:
		// `&D.a` where `const D: C = C { a: UnsafeCell::new(1) }` or `&{a.0}`.
		if rn := rootIdentName(x); rn != "" && imLocals[rn] {
			return true
		}
		if ck.exprHasInteriorMutValue(x.X, imLocals, depth+1) {
			return true
		}
	case *syntax.PathExpr:
		if x.Path == nil {
			return false
		}
		if len(x.Path.Segments) == 1 && !x.Path.Global && x.Path.QSelf == nil {
			name := x.Path.Segments[0].Name
			if name == "None" {
				return false
			}
			if imLocals[name] {
				return true
			}
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsValue, ck.mod, nil) })
		if cd, ok := ent.(*ConstDef); ok && !cd.Static && cd.Expr != nil {
			return ck.exprHasInteriorMutValue(cd.Expr, nil, depth+1)
		}
	case *syntax.CallExpr:
		pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil {
			return false
		}
		segs := pe.Path.Segments
		if len(segs) >= 2 && interiorMutStdTypes[segs[len(segs)-2].Name] {
			return true
		}
		for _, a := range x.Args {
			if ck.exprHasInteriorMutValue(a, imLocals, depth+1) {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// E0525: extra closure kind mismatches (Box<dyn Fn>, impl AsyncFn, &mut/& closure)

// closureKindFor returns the effective closure trait kind of cl ("Fn", "FnMut",
// "FnOnce", or "AsyncFn", "AsyncFnMut", "AsyncFnOnce" for async closures).
func (ck *checker) closureKindFor(cl *syntax.ClosureExpr) string {
	if cl == nil {
		return ""
	}
	k := ck.closureKinds[cl]
	// Also check if cl is an async closure that calls an `&mut self` method or
	// moves a captured variable (e.g. `self.an_async_fn().await`, `foo.into()`).
	if k == "" {
		if _, hasMove := ck.closureMoves[cl]; hasMove {
			k = "FnOnce"
		} else if _, hasMut := ck.closureMutBorrows[cl]; hasMut {
			k = "FnMut"
		} else if cl.Async {
			if ck.asyncClosureMutatesSelf(cl) {
				k = "FnMut"
			} else if ck.asyncClosureMovesCapture(cl) {
				k = "FnOnce"
			}
		}
	}
	if cl.Async && k != "" && !strings.HasPrefix(k, "Async") {
		return "Async" + k
	}
	return k
}

func (ck *checker) asyncClosureMutatesSelf(cl *syntax.ClosureExpr) bool {
	if !cl.Async || cl.Body == nil {
		return false
	}
	found := false
	visitSyntax(cl.Body, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.ClosureExpr, *syntax.FnItem:
			if x != cl {
				return false
			}
		case *syntax.MethodCallExpr:
			if pe, ok := unparenExpr(x.Recv).(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "self" {
				if ck.selfTy.known() && ck.needsMutSelf(ck.selfTy, x.Method) {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func (ck *checker) asyncClosureMovesCapture(cl *syntax.ClosureExpr) bool {
	if !cl.Async || !cl.Move || cl.Body == nil {
		return false
	}
	found := false
	visitSyntax(cl.Body, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.ClosureExpr, *syntax.FnItem:
			if x != cl {
				return false
			}
		case *syntax.MethodCallExpr:
			if x.Method == "into" {
				if pe, ok := unparenExpr(x.Recv).(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 {
					if v := ck.lookupVar(pe.Path.Segments[0].Name, pe.Path.Segments[0].Mark); v != nil && v.param && !ck.isCopyTy(v.ty) {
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

func (ck *checker) isCopyTy(t *Ty) bool {
	if !t.known() {
		return false
	}
	return !ck.movesTy(t)
}

// checkClosureDestructMove marks enclosing closures as FnOnce when a
// destructuring `let` (`let [_, _s] = s;`) moves a non-Copy element out of a
// captured outer local `s`.
func (ck *checker) checkClosureDestructMove(pat syntax.Pat, init syntax.Expr, initTy *Ty) {
	if len(ck.closureMarks) == 0 || pat == nil || init == nil {
		return
	}
	i := ck.varIdx(unparenExpr(init))
	if i < 0 {
		return
	}
	if !ck.patMovesNonCopyValue(pat, initTy) {
		return
	}
	ck.noteClosureMove(i, startPos(init))
}

// checkSiteClosureKindExtra reports E0525 when a closure (bound to a local
// variable, or an async closure) is coerced to `Box<dyn Fn..>` or `impl Fn..` /
// `impl AsyncFn..` at a return or `let` site.
func (ck *checker) checkSiteClosureKindExtra(t syntax.Type, e syntax.Expr, body *syntax.BlockExpr) {
	if t == nil || e == nil {
		return
	}
	var bounds []syntax.Bound
	var target syntax.Expr
	switch x := t.(type) {
	case *syntax.ImplTraitType:
		bounds = x.Bounds
		target = e
	case *syntax.PathType:
		segs := x.Path.Segments
		if len(segs) == 0 || segs[len(segs)-1].Name != "Box" || segs[len(segs)-1].Args == nil || len(segs[len(segs)-1].Args.Args) != 1 {
			return
		}
		dt, ok := segs[len(segs)-1].Args.Args[0].Type.(*syntax.DynTraitType)
		if !ok {
			return
		}
		bounds = dt.Bounds
		if c, ok := unparenExpr(e).(*syntax.CallExpr); ok && len(c.Args) == 1 {
			if pe, ok := c.Fn.(*syntax.PathExpr); ok && pathText(pe.Path) == "Box::new" {
				target = c.Args[0]
			}
		}
	default:
		return
	}
	if target == nil {
		return
	}
	// Only handle local-variable closures; inline sync closures are already
	// handled by closureSiteKind with E0507.
	pe, isLocal := unparenExpr(target).(*syntax.PathExpr)
	if !isLocal || pe.Path == nil || len(pe.Path.Segments) != 1 {
		return
	}
	cl, _ := ck.closureOf(pe)
	if cl == nil && body != nil {
		// After ck.block(body) returns, locals have been popped from ck.vars;
		// look up the `let name = closure;` binding directly in body.Stmts.
		wantName := pe.Path.Segments[0].Name
		for i := len(body.Stmts) - 1; i >= 0; i-- {
			if ls, ok := body.Stmts[i].(*syntax.LetStmt); ok && ls.Init != nil {
				if ip, ok := ls.Pat.(*syntax.IdentPat); ok && ip.Name == wantName {
					cl = closureArg(ls.Init)
					break
				}
			}
		}
	}
	if cl == nil {
		return
	}
	kind := ck.closureKindFor(cl)
	if kind == "" {
		return
	}
	for _, b := range bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		want := b.Trait.Segments[len(b.Trait.Segments)-1].Name
		if closureKindFails(want, kind, false, false) {
			ck.errorf(cl.Pos, "E0525", "expected a closure that implements the `%s` trait, but this closure only implements `%s`", want, kind)
			return
		}
	}
}

func closureKindFails(want, kind string, viaSharedRef, viaMutRef bool) bool {
	if kind == "" {
		return false
	}
	// Passing `&FnOnce` or `&mut FnOnce` to `FnOnce` / `AsyncFnOnce`:
	if (viaSharedRef || viaMutRef) && (want == "FnOnce" || want == "AsyncFnOnce") {
		return kind == "FnOnce" || kind == "AsyncFnOnce"
	}
	// Passing `&closure` to `FnMut` / `AsyncFnMut` requires the closure to implement `Fn` / `AsyncFn`:
	if viaSharedRef && (want == "FnMut" || want == "AsyncFnMut") {
		return kind == "FnMut" || kind == "FnOnce" || kind == "AsyncFnMut" || kind == "AsyncFnOnce"
	}
	// Passing `&mut closure` to `Fn` / `AsyncFn` fails with E0525 when closure is only FnMut/FnOnce:
	// Passing `&mut closure` to `FnMut` / `AsyncFnMut` fails with E0525 when closure is only FnOnce:
	switch want {
	case "Fn":
		return kind == "FnMut" || kind == "FnOnce"
	case "FnMut":
		return kind == "FnOnce"
	case "AsyncFn":
		return kind == "AsyncFnMut" || kind == "AsyncFnOnce"
	case "AsyncFnMut":
		return kind == "AsyncFnOnce"
	}
	return false
}

// peelClosureArgRef unwraps `&`, `&mut`, and `Box::new(...)` around a closure
// argument, returning the closure expression and whether it passed through
// shared or mutable references.
func (ck *checker) peelClosureArgRef(e syntax.Expr) (cl *syntax.ClosureExpr, viaShared, viaMut, viaBox bool) {
	cur := unparenExpr(e)
	for range 4 {
		switch x := cur.(type) {
		case *syntax.RefExpr:
			if x.Raw {
				return nil, false, false, false
			}
			if x.Mut {
				viaMut = true
			} else {
				viaShared = true
			}
			cur = unparenExpr(x.X)
		case *syntax.CallExpr:
			if pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr); ok && pathText(pe.Path) == "Box::new" && len(x.Args) == 1 {
				viaBox = true
				cur = unparenExpr(x.Args[0])
				continue
			}
			return nil, false, false, false
		default:
			if pe, ok := cur.(*syntax.PathExpr); ok {
				if c, _ := ck.closureOf(pe); c != nil {
					// Also check if the local itself was initialized with `&closure` or `&mut closure`!
					if i := ck.varIdx(pe); i >= 0 && ck.vars[i].ty.known() && ck.vars[i].ty.Def == refDef {
						if ck.vars[i].ty.Mut {
							viaMut = true
						} else {
							viaShared = true
						}
					}
					return c, viaShared, viaMut, viaBox
				}
			}
			if c, ok := cur.(*syntax.ClosureExpr); ok {
				return c, viaShared, viaMut, viaBox
			}
			return nil, false, false, false
		}
	}
	return nil, false, false, false
}

// checkCallClosureKindExtra reports E0525 for closure arguments passed via
// `&mut closure`, `&closure`, `Box::new(async || ...)`, or `&once` where
// `Fn` / `FnMut` / `FnOnce` / `AsyncFn*` is required.
func (ck *checker) checkCallClosureKindExtra(sig *syntax.FnSig, argExprs []syntax.Expr) {
	if sig == nil {
		return
	}
	for i, p := range sig.Params {
		if i >= len(argExprs) {
			break
		}
		// Collect Fn* / AsyncFn* trait bounds on parameter p.
		var bounds []syntax.Bound
		switch pt := unparenType(p.Type).(type) {
		case *syntax.ImplTraitType:
			bounds = pt.Bounds
		case *syntax.PathType:
			if pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil {
				name := pt.Path.Segments[0].Name
				if isTypeParam(&sig.Generics, name) {
					bounds = paramBounds(&sig.Generics, name)
				}
			}
		}
		if len(bounds) == 0 {
			continue
		}
		cl, viaShared, viaMut, viaBox := ck.peelClosureArgRef(argExprs[i])
		if cl == nil {
			continue
		}
		// Only trigger here for cases bounds.go doesn't already cover:
		// &mut ref, & ref to FnMut/FnOnce, Box::new(async ||), or AsyncFn* traits.
		if !viaShared && !viaMut && !viaBox && !cl.Async {
			continue
		}
		kind := ck.closureKindFor(cl)
		if kind == "" {
			continue
		}
		for _, b := range bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			want := b.Trait.Segments[len(b.Trait.Segments)-1].Name
			if closureKindFails(want, kind, viaShared, viaMut) {
				at := cl.Pos
				if (viaShared || viaMut) && (want == "FnOnce" || want == "AsyncFnOnce") {
					at = startPos(argExprs[i])
				}
				ck.errorf(at, "E0525", "expected a closure that implements the `%s` trait, but this closure only implements `%s`", want, kind)
				break
			}
		}
	}
}

// checkStdClosureKindExtra reports E0525 when a shared reference `&func` to an
// `FnMut`/`FnOnce` closure is passed to a std iterator/slice/option method
// requiring `FnMut` (e.g. `(0..100).for_each(&func)`).
func (ck *checker) checkStdClosureKindExtra(e *syntax.MethodCallExpr, recv *Ty) {
	if e == nil || len(e.Args) == 0 || ck.in.g.userMethods[e.Method] {
		return
	}
	want := ""
	switch e.Method {
	case "for_each", "map", "filter", "filter_map", "flat_map", "find", "any", "all", "fold", "try_fold", "try_for_each", "retain", "sort_by", "sort_by_key":
		want = "FnMut"
	default:
		return
	}
	for _, a := range e.Args {
		cl, viaShared, viaMut, _ := ck.peelClosureArgRef(a)
		if cl == nil || (!viaShared && !viaMut) {
			continue
		}
		kind := ck.closureKindFor(cl)
		if closureKindFails(want, kind, viaShared, viaMut) {
			ck.errorf(cl.Pos, "E0525", "expected a closure that implements the `%s` trait, but this closure only implements `%s`", want, kind)
		}
	}
}

// ---------------------------------------------------------------------------
// E0803: cannot infer an appropriate lifetime for lifetime parameter

func (ck *checker) checkLifetimeInferE0803(f *syntax.File) {
	// Index user traits and impls across top-level items.
	traits := map[string]*syntax.TraitItem{}
	var impls []*syntax.ImplItem
	var fns []*syntax.FnItem
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.TraitItem:
			if ck.in.cfgAttrs(x.Attrs) {
				traits[x.Name] = x
			}
		case *syntax.ImplItem:
			if ck.in.cfgAttrs(x.Attrs) {
				impls = append(impls, x)
			}
		case *syntax.FnItem:
			if ck.in.cfgAttrs(x.Attrs) {
				fns = append(fns, x)
			}
		}
		return true
	})

	// Rule 1 & Rule 2: check trait impls against supertrait lifetime requirements.
	for _, im := range impls {
		if im.Trait == nil || len(im.Trait.Segments) == 0 {
			continue
		}
		trSeg := im.Trait.Segments[len(im.Trait.Segments)-1]
		tr := traits[trSeg.Name]
		if tr == nil {
			continue
		}
		implBounds := collectLifetimeOutlives(&im.Generics)
		// Rule 2: `trait Arbitrary: Sized + 'static {}` implemented for `Cow<'a, A>` without `'a: 'static`.
		traitNeedsStatic := false
		for _, sb := range tr.Supertraits {
			if sb.Lifetime == "'static" {
				traitNeedsStatic = true
			}
		}
		if traitNeedsStatic {
			selfLts := collectNamedLifetimesInType(im.SelfTy)
			for _, lt := range selfLts {
				if lt != "'static" && lt != "'_" && !hasStaticOutlives(lt, implBounds, &im.Generics) {
					ck.errorf(im.Pos, "E0803", "cannot infer an appropriate lifetime for lifetime parameter `%s`", lt)
					break
				}
			}
		}
		// Rule 1: `trait T2<'x, 'y>: T1<'x> {}`, `impl<'a, 'b> T1<'b> for S<'a, 'b>`, `impl<'a, 'b> T2<'a, 'b> for S<'a, 'b>`.
		trParamLts := traitLifetimeParamNames(&tr.Generics)
		imArgLts := pathLifetimeArgs(trSeg.Args)
		if len(trParamLts) > 0 && len(trParamLts) == len(imArgLts) {
			subst := map[string]string{}
			for i, p := range trParamLts {
				subst[p] = imArgLts[i]
			}
			selfName := outerTypeName(im.SelfTy)
			for _, sb := range tr.Supertraits {
				if sb.Trait == nil || len(sb.Trait.Segments) == 0 {
					continue
				}
				superSeg := sb.Trait.Segments[len(sb.Trait.Segments)-1]
				wantSuperLts := pathLifetimeArgs(superSeg.Args)
				if len(wantSuperLts) == 0 {
					continue
				}
				// Find unique matching impl of superSeg.Name for selfName.
				var matchImpl *syntax.ImplItem
				matches := 0
				for _, cand := range impls {
					if cand.Trait != nil && len(cand.Trait.Segments) > 0 &&
						cand.Trait.Segments[len(cand.Trait.Segments)-1].Name == superSeg.Name &&
						outerTypeName(cand.SelfTy) == selfName {
						matchImpl = cand
						matches++
					}
				}
				if matches != 1 || matchImpl == nil {
					continue
				}
				// Map matchImpl's SelfTy lifetime params to im's SelfTy lifetime args.
				candSelfLts := collectNamedLifetimesInType(matchImpl.SelfTy)
				imSelfLts := collectNamedLifetimesInType(im.SelfTy)
				if len(candSelfLts) != len(imSelfLts) {
					continue
				}
				candSubst := map[string]string{}
				for i, clt := range candSelfLts {
					candSubst[clt] = imSelfLts[i]
				}
				gotSuperLts := pathLifetimeArgs(matchImpl.Trait.Segments[len(matchImpl.Trait.Segments)-1].Args)
				if len(gotSuperLts) != len(wantSuperLts) {
					continue
				}
				for i := range wantSuperLts {
					w := subst[wantSuperLts[i]]
					g := candSubst[gotSuperLts[i]]
					if w != "" && g != "" && w != g && w != "'static" && g != "'static" &&
						!lifetimeOutlives(implBounds, w, g) && !lifetimeOutlives(implBounds, g, w) {
						at := typePos(im.SelfTy)
						if at.Line == 0 {
							at = im.Pos
						}
						ck.errorf(at, "E0803", "cannot infer an appropriate lifetime for lifetime parameter `%s`", w)
						break
					}
				}
			}
		}
	}

	// Rule 3: Associated type projections `<SelfTy as Trait<lt...>>::Assoc` in fn
	// signatures and where clauses whose unique matching impl requires `'p: 'q`.
	for _, fn := range fns {
		fnBounds := collectLifetimeOutlives(&fn.Sig.Generics)
		var checkProj func(t syntax.Type, reportPos syntax.Pos)
		checkProj = func(t syntax.Type, reportPos syntax.Pos) {
			if t == nil {
				return
			}
			visitSyntax(t, func(n any) bool {
				pt, ok := n.(*syntax.PathType)
				if !ok || pt.Path == nil || pt.Path.QSelf == nil || pt.Path.QTrait == nil || len(pt.Path.QTrait.Segments) == 0 {
					return true
				}
				qasSeg := pt.Path.QTrait.Segments[len(pt.Path.QTrait.Segments)-1]
				projSelfName := outerTypeName(pt.Path.QSelf)
				projTraitLts := pathLifetimeArgs(qasSeg.Args)
				projSelfLts := collectNamedLifetimesInType(pt.Path.QSelf)

				var matchImpl *syntax.ImplItem
				matches := 0
				for _, im := range impls {
					if im.Trait != nil && len(im.Trait.Segments) > 0 &&
						im.Trait.Segments[len(im.Trait.Segments)-1].Name == qasSeg.Name &&
						outerTypeName(im.SelfTy) == projSelfName {
						matchImpl = im
						matches++
					}
				}
				if matches != 1 || matchImpl == nil {
					return true
				}
				imBounds := collectLifetimeOutlives(&matchImpl.Generics)
				if len(imBounds) == 0 {
					return true
				}
				// Build substitution from matchImpl's lifetime params to projection's lifetime args.
				imSubst := map[string]string{}
				imTraitLts := pathLifetimeArgs(matchImpl.Trait.Segments[len(matchImpl.Trait.Segments)-1].Args)
				if len(imTraitLts) == len(projTraitLts) {
					for i, ilt := range imTraitLts {
						imSubst[ilt] = projTraitLts[i]
					}
				}
				imSelfLts := collectNamedLifetimesInType(matchImpl.SelfTy)
				if len(imSelfLts) == len(projSelfLts) {
					for i, ilt := range imSelfLts {
						imSubst[ilt] = projSelfLts[i]
					}
				}
				// Check every required `'p: 'q` bound of the impl.
				for p, qs := range imBounds {
					sp := imSubst[p]
					if sp == "" || sp == "'static" || sp == "'_" {
						continue
					}
					for q := range qs {
						sq := imSubst[q]
						if sq == "" || sq == "'_" || sp == sq {
							continue
						}
						if !lifetimeOutlives(fnBounds, sp, sq) {
							at := reportPos
							if at.Line == 0 {
								at = typePos(pt)
							}
							ck.errorf(at, "E0803", "cannot infer an appropriate lifetime for lifetime parameter `%s`", sp)
							return false
						}
					}
				}
				return true
			})
		}
		for _, prm := range fn.Sig.Params {
			checkProj(prm.Type, syntax.Pos{})
		}
		checkProj(fn.Sig.Ret, syntax.Pos{})
		for _, w := range fn.Sig.Generics.Where {
			var wp syntax.Pos
			if len(w.Bounds) > 0 && w.Bounds[0].Trait != nil {
				wp = w.Bounds[0].Trait.Pos
			}
			checkProj(w.Type, wp)
		}
	}
}

func collectLifetimeOutlives(g *syntax.Generics) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	add := func(a, b string) {
		if a == "" || b == "" {
			return
		}
		if out[a] == nil {
			out[a] = map[string]bool{}
		}
		out[a][b] = true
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
	return out
}

func lifetimeOutlives(bounds map[string]map[string]bool, a, b string) bool {
	if a == b || a == "'static" {
		return true
	}
	visited := map[string]bool{a: true}
	queue := []string{a}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for next := range bounds[cur] {
			if next == b || next == "'static" {
				return true
			}
			if !visited[next] {
				visited[next] = true
				queue = append(queue, next)
			}
		}
	}
	return false
}

func hasStaticOutlives(lt string, bounds map[string]map[string]bool, g *syntax.Generics) bool {
	if lifetimeOutlives(bounds, lt, "'static") {
		return true
	}
	// If any type param or where predicate mentions `'static`, stay conservative.
	for _, p := range g.Params {
		for _, b := range p.Bounds {
			if b.Lifetime == "'static" {
				return true
			}
		}
	}
	for _, w := range g.Where {
		for _, b := range w.Bounds {
			if b.Lifetime == "'static" {
				return true
			}
		}
	}
	return false
}

func traitLifetimeParamNames(g *syntax.Generics) []string {
	var out []string
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			out = append(out, p.Name)
		}
	}
	return out
}

func pathLifetimeArgs(ga *syntax.GenericArgs) []string {
	if ga == nil {
		return nil
	}
	var out []string
	for _, a := range ga.Args {
		if a.Lifetime != "" {
			out = append(out, a.Lifetime)
		}
	}
	return out
}

func collectNamedLifetimesInType(t syntax.Type) []string {
	var out []string
	if t == nil {
		return out
	}
	visitSyntax(t, func(n any) bool {
		switch x := n.(type) {
		case *syntax.RefType:
			if x.Lifetime != "" {
				out = append(out, x.Lifetime)
			}
		case *syntax.GenericArgs:
			for _, a := range x.Args {
				if a.Lifetime != "" {
					out = append(out, a.Lifetime)
				}
			}
		}
		return true
	})
	return out
}

func outerTypeName(t syntax.Type) string {
	switch x := unparenType(t).(type) {
	case *syntax.PathType:
		if x.Path != nil && len(x.Path.Segments) > 0 {
			return x.Path.Segments[len(x.Path.Segments)-1].Name
		}
	case *syntax.TupleType:
		if len(x.Elems) == 0 {
			return "()"
		}
		return "tuple"
	case *syntax.RefType:
		return "&" + outerTypeName(x.Elem)
	}
	return ""
}
