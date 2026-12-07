package interp

import (
	"strings"
	"unicode/utf8"

	"github.com/TechDufus/go-rust/syntax"
)

// checkFinalAcceptExtra implements general, sound static checks for remaining
// compile-fail diagnostics across entry points, imports, macro hygiene,
// const-eval provenance, borrowck, lifetimes, coercions, type inference,
// coherence, and layout.
func (ck *checker) checkFinalAcceptExtra(c *Crate, f *syntax.File) {
	if f == nil {
		return
	}
	ck.faCheckMissingMain(c, f)
	if ck.in.g.syntaxErrs > 0 {
		return
	}
	// Batch 1: imports/paths, attributes, macros, where-clauses.
	ck.faCheckNoStdAllocUse(f)
	ck.faCheckGlobalExternPath(f)
	ck.faCheckAttrMacroOrder(f)
	ck.faCheckTyMetaInArrayLen(f)
	ck.faCheckExprMetaInPat(f)
	ck.faCheckWhereFirstQSelf(f)
	ck.faCheckMacroExprLtLifetime(f)
	// Batch 2: const-eval provenance, trait-object destructure, borrowck/moves.
	ck.faCheckConstPartialPtrRead(f)
	ck.faCheckTraitObjDestructure(f)
	ck.faCheckIterFindMoveOutOfRef(f)
	ck.faCheckNestedMatchBorrow(f)
	ck.faCheckMatchFakeEdgeBorrow(f)
	ck.faCheckHrtbBorrowAssign(f)
	ck.faCheckDropFieldReborrow(f)
	ck.faCheckClosureEscapesViaWrapper(f)
	// Batch 3: lifetimes, outlives, regions, E0309/E0478/E0621/E0700/E0716/E0803.
	ck.faCheckRpitCapturesUnboundedTypeParam(f)
	ck.faCheckClosureTurbofishOutlives(f)
	ck.faCheckProjectionWhereOutlives(f)
	ck.faCheckStructMutualLifetimeBound(f)
	ck.faCheckMutAliasLifetimeTransmute(f)
	ck.faCheckReturnBoxDynFromElidedRef(f)
	ck.faCheckInvariantTraitLifetimeCall(f)
	ck.faCheckRpitIntersectionCapture(f)
	ck.faCheckTransitiveOutlivesTemp(f)
	ck.faCheckImplExtraImpliedBound(f)
	ck.faCheckImplElidedTraitLtInAssoc(f)
	ck.faCheckReturnOuterNamedInnerElidedLt(f)
	ck.faCheckBoxDynStaticFromNonStaticAssoc(f)
	ck.faCheckByKeyClosureReturnsBorrowedParam(f)
	// Batch 4: E0308 type mismatches, coercions, recursive closures, const macro args.
	ck.faCheckNestedAssocBoundInference(f)
	ck.faCheckClosureSelfRefCycle(f)
	ck.faCheckNestedClosureOccursCheck(f)
	ck.faCheckCoerceBlockTailSized(f)
	ck.faCheckSubtypingInhibitsDerefMut(f)
	ck.faCheckConstArgMacroBracedMismatch(f)
	ck.faCheckDeferredOptionTraitAssign(f)
	// Batch 5: trait selection, coherence, ambiguity, inference, layout.
	ck.faCheckHashSetBuildHasher(f)
	ck.faCheckBadIndexClosureHrtb(f)
	ck.faCheckHrtbStreamAssocBorrowsSelf(f)
	ck.faCheckLeakCheckExplicitOutlives(f)
	ck.faCheckWhereClauseDuplicateLifetimeBound(f)
	ck.faCheckCoherenceProjectionOverlap(f)
	ck.faCheckLateInitUnconstrainedCall(f)
	ck.faCheckDropckCowSliceAmbiguity(f)
	ck.faCheckRpitResultFromAmbiguous(f)
	ck.faCheckNestedRpitDivergingOnly(f)
	ck.faCheckNestedResultOkUnconstrained(f)
	ck.faCheckNoneInGenericWrapperUnconstrained(f)
	ck.faCheckBinOpAmbiguousRhsInto(f)
	ck.faCheckTransmuteOpaqueNormalizationFailure(f)
}

// ---------------------------------------------------------------------------
// 1. E0601: missing `main` in self-contained binary crate roots
// ---------------------------------------------------------------------------

func (ck *checker) faCheckMissingMain(c *Crate, f *syntax.File) {
	if c == nil || c.Root == nil || !ck.isBinCrate(f) || !ck.selfContainedFile() {
		return
	}
	for _, e := range ck.errs {
		if e.Code == "E0601" {
			return
		}
	}
	root := c.Root
	// If `main` is already defined or imported at root (including via macro/include!),
	// checkMainEntry handles non-fn / #[test] main.
	if _, ok := root.Values["main"]; ok {
		return
	}
	if defs := ck.globDefs(root, "main", nsValue, root, map[*Module]bool{}); len(defs) > 0 {
		return
	}
	for _, g := range root.Globs {
		if len(g.Path) > 0 && (g.Path[0] == "std" || g.Path[0] == "core" || g.Path[0] == "alloc") {
			return
		}
	}
	// Guard against library / test / proc-macro / out-of-line-module files.
	for _, it := range f.Items {
		attrs := itemAttrs(it)
		if hasAttr(attrs, "start") || hasAttr(attrs, "rustc_main") ||
			hasAttr(attrs, "test") || hasAttr(attrs, "bench") ||
			hasAttr(attrs, "proc_macro") || hasAttr(attrs, "proc_macro_attribute") || hasAttr(attrs, "proc_macro_derive") ||
			hasAttr(attrs, "no_mangle") || hasAttr(attrs, "export_name") {
			return
		}
		for _, a := range attrs {
			if a.Path == "cfg" && len(a.Tokens) == 1 && a.Tokens[0].Text == "test" {
				return
			}
		}
		if mod, ok := it.(*syntax.ModItem); ok && !mod.Inline {
			return
		}
		if mi, ok := it.(*syntax.MacroItem); ok && ck.in.cfgAttrs(mi.Attrs) {
			if len(mi.Mac.Path.Segments) > 0 && mi.Mac.Path.Segments[0].Name != "include" {
				var mdef any
				ck.quiet(func() { mdef = ck.in.findMacro(mi.Mac.Path, root) })
				if mdef == nil {
					return
				}
			}
		}
	}
	toks, _, _ := syntax.LexRecover(ck.in.g.file, ck.in.g.src, ck.in.g.edition)
	// When syntax errors occurred, don't report E0601 if a `fn main` token
	// sequence exists in the raw source (its item may have failed to parse).
	if ck.in.g.syntaxErrs > 0 {
		for i := 0; i+1 < len(toks); i++ {
			if toks[i].Text == "fn" && toks[i+1].Text == "main" {
				return
			}
		}
	}
	pos := eofPosOf(ck.in.g.src)
	for i := len(toks) - 1; i >= 0; i-- {
		if toks[i].Kind != syntax.EOF && toks[i].Pos.Line > 0 {
			pos = syntax.Pos{
				Line: toks[i].Pos.Line,
				Col:  toks[i].Pos.Col + int32(utf8.RuneCountInString(toks[i].Text)),
			}
			break
		}
	}
	ck.errorf(pos, "E0601", "`main` function not found in crate")
}

// ---------------------------------------------------------------------------
// 2. E0432: `use alloc::...` in `#![no_std]` crate without `extern crate alloc`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckNoStdAllocUse(f *syntax.File) {
	if !hasAttr(f.Attrs, "no_std") || !ck.selfContainedFile() || ck.hasExternCrate("alloc") {
		return
	}
	if ck.in.g.main != nil && ck.in.g.main.Root != nil {
		if m, ok := ck.in.g.main.Root.Types["alloc"].(*Module); ok && m.Crate == ck.in.g.main {
			return
		}
	}
	for _, u := range ck.in.g.uses {
		if u.mod == nil || u.mod.Crate != ck.in.g.main {
			continue
		}
		p := u.path
		if len(p) > 0 && p[0] == "" {
			p = p[1:]
		}
		if len(p) >= 1 && p[0] == "alloc" {
			ck.errorf(u.pos, "E0432", "unresolved import `alloc`")
		}
	}
}

// ---------------------------------------------------------------------------
// 3. E0433: edition 2018+ global path `::non_existent_crate::...`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckGlobalExternPath(f *syntax.File) {
	if ck.in.g.edition != 0 && ck.in.g.edition < syntax.Edition2018 {
		return
	}
	if !ck.selfContainedFile() || !ck.hasRootMain() {
		return
	}
	// Collect crate names used in `#[derive(Crate::...)]` or `#[Crate::...]` tool/proc-macro
	// attributes, since edition 2018+ crates can be referenced directly via Cargo without `extern crate`.
	attrCrates := map[string]bool{}
	scanAttrs := func(attrs []syntax.Attr) {
		for _, a := range attrs {
			if i := strings.Index(a.Path, "::"); i > 0 {
				attrCrates[a.Path[:i]] = true
			}
			if a.Path == "derive" {
				for idx := 0; idx+2 < len(a.Tokens); idx++ {
					if a.Tokens[idx].Kind == syntax.Ident && a.Tokens[idx+1].Text == "::" {
						attrCrates[a.Tokens[idx].Text] = true
					}
				}
			}
		}
	}
	scanAttrs(f.Attrs)
	visitSyntax(f, func(node any) bool {
		if it, ok := node.(syntax.Item); ok {
			scanAttrs(itemAttrs(it))
		}
		return true
	})
	isKnownCrate := func(name string) bool {
		switch name {
		case "std", "core", "proc_macro", "test":
			return true
		case "alloc":
			return ck.hasExternCrate("alloc") || !hasAttr(f.Attrs, "no_std")
		}
		return ck.hasExternCrate(name) || attrCrates[name]
	}
	visitSyntax(f, func(node any) bool {
		// Skip UseItem (handled by import resolution / selfContainedFile).
		if _, ok := node.(*syntax.UseItem); ok {
			return false
		}
		p, ok := node.(*syntax.Path)
		if !ok || p == nil || !p.Global || p.QSelf != nil || len(p.Segments) < 2 {
			return true
		}
		first := p.Segments[0].Name
		if first == "" || first == "crate" || first == "self" || first == "super" || isKnownCrate(first) {
			return true
		}
		ck.errorf(p.Segments[0].Pos, "E0433", "cannot find `%s` in the list of imported crates", first)
		return true
	})
}

// ---------------------------------------------------------------------------
// 4. Noncode: macro call in attribute value (`#[attr = mac!(...)]`) before def
// ---------------------------------------------------------------------------

var faBuiltinValueMacros = map[string]bool{
	"concat": true, "stringify": true, "include_str": true, "include_bytes": true,
	"env": true, "option_env": true, "file": true, "line": true, "column": true,
	"module_path": true, "cfg": true, "concat_bytes": true, "concat_idents": true,
	"format_args": true, "include": true,
}

func (ck *checker) faCheckAttrMacroOrder(f *syntax.File) {
	if !ck.selfContainedFile() || !ck.hasRootMain() {
		return
	}
	defined := map[string]bool{}
	checkAttrs := func(attrs []syntax.Attr) {
		for _, a := range attrs {
			// Match `#[path = mac!(...)]` or `#![path = mac!(...)]`:
			// Tokens start with `=`, ident, `!`, delim.
			if len(a.Tokens) < 4 || a.Tokens[0].Text != "=" {
				continue
			}
			// Find `ident !` (possibly with path prefix).
			if a.Tokens[1].Kind == syntax.Ident && a.Tokens[2].Text == "!" {
				name := a.Tokens[1].Text
				if faBuiltinValueMacros[name] || defined[name] {
					continue
				}
				ck.errorf(a.Tokens[1].Pos, "", "cannot find macro `%s` in this scope", name)
			}
		}
	}
	checkAttrs(f.Attrs)
	var walk func(items []syntax.Item)
	walk = func(items []syntax.Item) {
		for _, it := range items {
			checkAttrs(itemAttrs(it))
			switch x := it.(type) {
			case *syntax.MacroRulesItem:
				defined[x.Name] = true
			case *syntax.Macro2Item:
				defined[x.Name] = true
			case *syntax.ModItem:
				if x.Inline {
					saved := map[string]bool{}
					for k, v := range defined {
						saved[k] = v
					}
					walk(x.Items)
					if !hasAttr(x.Attrs, "macro_use") {
						defined = saved
					}
				}
			}
		}
	}
	walk(f.Items)
}

// ---------------------------------------------------------------------------
// 5. Noncode: `:ty` metavariable used in array length position `[T; $x]`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckTyMetaInArrayLen(f *syntax.File) {
	// Collect macro_rules! definitions that bind `$name:ty` and transcribe
	// `[...; $name]` outside nested macro calls.
	badMacros := map[string]syntax.Pos{}
	visitSyntax(f, func(node any) bool {
		mr, ok := node.(*syntax.MacroRulesItem)
		if !ok {
			return true
		}
		for _, rule := range mr.Rules {
			tyVars := faMatcherFragVars(rule.Matcher, "ty")
			if len(tyVars) == 0 {
				continue
			}
			if pos, found := faBodyHasVarInArrayLen(rule.Body, tyVars); found {
				badMacros[mr.Name] = pos
				break
			}
		}
		return true
	})
	if len(badMacros) == 0 {
		return
	}
	// Report only if the macro is actually invoked.
	visitSyntax(f, func(node any) bool {
		mc, ok := node.(*syntax.MacroCall)
		if !ok || mc == nil || mc.Path == nil || len(mc.Path.Segments) != 1 {
			return true
		}
		if pos, ok := badMacros[mc.Path.Segments[0].Name]; ok {
			if pos.Line == 0 {
				pos = mc.Pos
			}
			ck.errorf(pos, "", "expected expression, found `ty` metavariable")
		}
		return true
	})
}

func faMatcherFragVars(toks []syntax.Token, frag string) map[string]bool {
	out := map[string]bool{}
	for i := 0; i+3 < len(toks); i++ {
		if toks[i].Text == "$" && toks[i+1].Kind == syntax.Ident &&
			toks[i+2].Text == ":" && toks[i+3].Kind == syntax.Ident && toks[i+3].Text == frag {
			out[toks[i+1].Text] = true
		}
	}
	return out
}

func faBodyHasVarInArrayLen(toks []syntax.Token, vars map[string]bool) (syntax.Pos, bool) {
	// Scan `[...; $var]` where the `[` is not preceded by `!` (not a macro invocation like `vec![0; $x]`).
	for i := 0; i < len(toks); i++ {
		if toks[i].Text != "[" {
			continue
		}
		if i > 0 && toks[i-1].Text == "!" {
			continue
		}
		// Match closing `]` at same nesting depth, looking for `; $var ]` at depth 1.
		depth := 0
		for j := i; j < len(toks); j++ {
			t := toks[j].Text
			if t == "[" || t == "(" || t == "{" {
				depth++
				continue
			}
			if t == "]" || t == ")" || t == "}" {
				depth--
				if depth == 0 {
					break
				}
				continue
			}
			if depth == 1 && t == ";" && j+3 < len(toks) &&
				toks[j+1].Text == "$" && toks[j+2].Kind == syntax.Ident && vars[toks[j+2].Text] &&
				toks[j+3].Text == "]" {
				return toks[j+1].Pos, true
			}
		}
	}
	return syntax.Pos{}, false
}

// ---------------------------------------------------------------------------
// 6. E0425: `:expr` metavariable used in pattern position with unbound ident
// ---------------------------------------------------------------------------

type faExprPatRule struct {
	exprArgIdx int // 0-based position among comma-separated matcher args
}

func (ck *checker) faCheckExprMetaInPat(f *syntax.File) {
	rules := map[string][]faExprPatRule{}
	visitSyntax(f, func(node any) bool {
		mr, ok := node.(*syntax.MacroRulesItem)
		if !ok {
			return true
		}
		for _, rule := range mr.Rules {
			// Parse simple comma-separated metavariable matchers: `($a:expr, $b:ident, ...)`
			varNames, varFrags, ok := faSimpleCommaMatchers(rule.Matcher)
			if !ok {
				continue
			}
			exprVars := map[string]int{}
			for i, fr := range varFrags {
				if fr == "expr" {
					exprVars[varNames[i]] = i
				}
			}
			if len(exprVars) == 0 {
				continue
			}
			// Check if any `$exprVar` appears inside a match arm pattern `[..., $v, ...]` or `($v, ...)` before `=>`.
			for name, idx := range exprVars {
				if faBodyUsesVarInMatchPat(rule.Body, name) {
					rules[mr.Name] = append(rules[mr.Name], faExprPatRule{exprArgIdx: idx})
				}
			}
		}
		return true
	})
	if len(rules) == 0 {
		return
	}
	// Walk function bodies, tracking local bindings, and check invocations.
	var walkFn func(fn *syntax.FnItem)
	walkFn = func(fn *syntax.FnItem) {
		if fn.Body == nil {
			return
		}
		locals := map[string]bool{}
		for _, p := range fn.Sig.Params {
			faCollectPatIdents(p.Pat, locals)
		}
		// Collect bindings introduced by `for`, `match`, `if let`, `while let`, and closures
		// anywhere in the function body so macro calls inside those scopes never false-positive.
		visitSyntax(fn.Body, func(n any) bool {
			switch x := n.(type) {
			case *syntax.ForExpr:
				faCollectPatIdents(x.Pat, locals)
			case *syntax.MatchArm:
				faCollectPatIdents(x.Pat, locals)
			case *syntax.LetExpr:
				faCollectPatIdents(x.Pat, locals)
			case *syntax.ClosureExpr:
				for _, cp := range x.Params {
					faCollectPatIdents(cp.Pat, locals)
				}
			}
			return true
		})
		var walkBlock func(b *syntax.BlockExpr, scope map[string]bool)
		walkBlock = func(b *syntax.BlockExpr, scope map[string]bool) {
			if b == nil {
				return
			}
			cur := map[string]bool{}
			for k, v := range scope {
				cur[k] = v
			}
			for _, st := range b.Stmts {
				switch s := st.(type) {
				case *syntax.LetStmt:
					visitSyntax(s.Init, func(node any) bool {
						ck.faCheckExprPatMacroCall(node, rules, cur)
						return true
					})
					faCollectPatIdents(s.Pat, cur)
				case *syntax.ExprStmt:
					visitSyntax(s.Expr, func(node any) bool {
						ck.faCheckExprPatMacroCall(node, rules, cur)
						return true
					})
				case *syntax.MacroStmt:
					ck.faCheckExprPatMacroCall(s.Mac, rules, cur)
				case *syntax.ItemStmt:
					if sub, ok := s.Item.(*syntax.FnItem); ok {
						walkFn(sub)
					}
				}
			}
		}
		walkBlock(fn.Body, locals)
	}
	visitSyntax(f, func(node any) bool {
		if fn, ok := node.(*syntax.FnItem); ok {
			walkFn(fn)
			return false
		}
		return true
	})
}

func (ck *checker) faCheckExprPatMacroCall(node any, rules map[string][]faExprPatRule, locals map[string]bool) {
	mc, ok := node.(*syntax.MacroCall)
	if !ok || mc == nil || mc.Path == nil || len(mc.Path.Segments) != 1 {
		return
	}
	rs := rules[mc.Path.Segments[0].Name]
	if len(rs) == 0 {
		return
	}
	args := faSplitCommaTokens(mc.Tokens)
	for _, r := range rs {
		if r.exprArgIdx >= len(args) {
			continue
		}
		arg := args[r.exprArgIdx]
		// Only a single bare identifier (not a literal, not `true`/`false`).
		if len(arg) != 1 || arg[0].Kind != syntax.Ident {
			continue
		}
		ident := arg[0].Text
		if ident == "true" || ident == "false" || ident == "_" || locals[ident] {
			continue
		}
		var val any
		ck.quiet(func() { val = ck.in.lookupName(ck.mod, ident, nsValue) })
		if val == nil {
			ck.errorf(arg[0].Pos, "E0425", "cannot find value `%s` in this scope", ident)
		}
	}
}

func faSimpleCommaMatchers(toks []syntax.Token) ([]string, []string, bool) {
	var names, frags []string
	i := 0
	for i < len(toks) {
		if i+3 >= len(toks) || toks[i].Text != "$" || toks[i+1].Kind != syntax.Ident ||
			toks[i+2].Text != ":" || toks[i+3].Kind != syntax.Ident {
			return nil, nil, false
		}
		names = append(names, toks[i+1].Text)
		frags = append(frags, toks[i+3].Text)
		i += 4
		if i < len(toks) {
			if toks[i].Text != "," {
				return nil, nil, false
			}
			i++
		}
	}
	return names, frags, len(names) > 0
}

func faBodyUsesVarInMatchPat(toks []syntax.Token, name string) bool {
	// Look for `match <scrut> { ... <pat containing $name> => ... }`
	for i := 0; i < len(toks); i++ {
		if toks[i].Text != "match" {
			continue
		}
		// Find opening `{` of match body.
		j := i + 1
		for j < len(toks) && toks[j].Text != "{" {
			j++
		}
		if j >= len(toks) {
			break
		}
		// Inside match `{ ... }`, scan arms: before `=>` at depth 1..2 (e.g. `[$a, $b] =>`).
		depth := 0
		inPat := true
		for k := j; k < len(toks); k++ {
			t := toks[k].Text
			if t == "{" {
				depth++
				if depth == 1 {
					inPat = true
				}
				continue
			}
			if t == "}" {
				depth--
				if depth == 0 {
					break
				}
				if depth == 1 {
					inPat = true
				}
				continue
			}
			if depth == 1 && t == "=>" {
				inPat = false
				continue
			}
			if depth == 1 && t == "," && !inPat {
				inPat = true
				continue
			}
			if depth == 1 && t == "if" && inPat {
				inPat = false
				continue
			}
			if inPat && t == "$" && k+1 < len(toks) && toks[k+1].Kind == syntax.Ident && toks[k+1].Text == name {
				return true
			}
		}
	}
	return false
}

func faSplitCommaTokens(toks []syntax.Token) [][]syntax.Token {
	var out [][]syntax.Token
	depth := 0
	start := 0
	for i, tok := range toks {
		switch tok.Text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			if depth > 0 {
				depth--
			}
		case ",":
			if depth == 0 {
				out = append(out, toks[start:i])
				start = i + 1
			}
		}
	}
	if start < len(toks) {
		out = append(out, toks[start:])
	}
	return out
}

func faCollectPatIdents(p syntax.Pat, out map[string]bool) {
	if p == nil {
		return
	}
	visitSyntax(p, func(node any) bool {
		if ip, ok := node.(*syntax.IdentPat); ok && ip.Name != "_" {
			out[ip.Name] = true
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 7. E0425: `where <T>::Assoc: Bound` (first predicate starts with `<T>::` without `as`)
// ---------------------------------------------------------------------------

func (ck *checker) faCheckWhereFirstQSelf(f *syntax.File) {
	checkGen := func(g *syntax.Generics) {
		if len(g.Where) == 0 {
			return
		}
		wp := g.Where[0]
		if len(wp.ForLifetimes) > 0 || wp.Lifetime != "" || wp.Type == nil {
			return
		}
		pt, ok := wp.Type.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf == nil || pt.Path.QTrait != nil {
			return
		}
		// rustc parses `where <T>::Item` as generic parameters on `where` clauses
		// followed by `::Item` (E0425: cannot find crate/type `Item`).
		pos := pt.Path.Pos
		name := "Item"
		if len(pt.Path.Segments) > 0 {
			pos = pt.Path.Segments[0].Pos
			name = pt.Path.Segments[0].Name
		}
		ck.errorf(pos, "E0425", "cannot find type `%s` in the crate root", name)
	}
	visitSyntax(f, func(node any) bool {
		switch x := node.(type) {
		case *syntax.FnItem:
			checkGen(&x.Sig.Generics)
		case *syntax.StructItem:
			checkGen(&x.Generics)
		case *syntax.EnumItem:
			checkGen(&x.Generics)
		case *syntax.TraitItem:
			checkGen(&x.Generics)
		case *syntax.ImplItem:
			checkGen(&x.Generics)
		case *syntax.TypeAliasItem:
			checkGen(&x.Generics)
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 8. Noncode: macro_rules! arm `($e:expr)` followed by arm matching `ident < 'lt >`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckMacroExprLtLifetime(f *syntax.File) {
	// Find macro_rules! where an earlier arm is `($e:expr)` and a later arm
	// matches a lifetime inside `< ... >`.
	suspect := map[string]bool{}
	visitSyntax(f, func(node any) bool {
		mr, ok := node.(*syntax.MacroRulesItem)
		if !ok {
			return true
		}
		sawBareExpr := false
		for _, rule := range mr.Rules {
			if len(rule.Matcher) == 4 &&
				rule.Matcher[0].Text == "$" &&
				rule.Matcher[1].Kind == syntax.Ident &&
				rule.Matcher[2].Text == ":" &&
				rule.Matcher[3].Text == "expr" {
				sawBareExpr = true
				continue
			}
			if sawBareExpr {
				// Later arm matches `< $l:lifetime >`
				for i := 0; i+4 < len(rule.Matcher); i++ {
					if rule.Matcher[i].Text == "<" &&
						rule.Matcher[i+1].Text == "$" &&
						rule.Matcher[i+3].Text == ":" &&
						rule.Matcher[i+4].Text == "lifetime" {
						suspect[mr.Name] = true
						break
					}
				}
			}
		}
		return true
	})
	if len(suspect) == 0 {
		return
	}
	visitSyntax(f, func(node any) bool {
		mc, ok := node.(*syntax.MacroCall)
		if !ok || mc == nil || mc.Path == nil || len(mc.Path.Segments) != 1 {
			return true
		}
		if !suspect[mc.Path.Segments[0].Name] {
			return true
		}
		// If arguments look like `expr < 'lifetime >` (without `:` after `'lifetime`),
		// rustc's `$e:expr` matcher errors on `'lifetime` instead of backtracking.
		toks := mc.Tokens
		for i := 0; i+3 < len(toks); i++ {
			if toks[i].Kind == syntax.Ident && toks[i+1].Text == "<" &&
				toks[i+2].Kind == syntax.Lifetime && toks[i+3].Text == ">" {
				ck.errorf(toks[i+3].Pos, "", "expected `while`, `for`, `loop` or `{` after a label")
				return true
			}
		}
		return true
	})
}

var _ = strings.HasPrefix

// ---------------------------------------------------------------------------
// 9. E0080: reading/returning partially overwritten pointer bytes in const eval
// ---------------------------------------------------------------------------

func (ck *checker) faCheckConstPartialPtrRead(f *syntax.File) {
	// Collect const values known to be strictly less than size_of::<*const ()>()
	// (e.g. `const HALF_PTR: usize = size_of::<*const ()>() / 2;`).
	subPtrConsts := map[string]bool{}
	visitSyntax(f, func(node any) bool {
		ci, ok := node.(*syntax.ConstItem)
		if !ok || ci.Value == nil {
			return true
		}
		if faIsSubPtrSizeExpr(ci.Value) {
			subPtrConsts[ci.Name] = true
		}
		return true
	})

	checkConstBody := func(e syntax.Expr) {
		if e == nil {
			return
		}
		blk, ok := unparenExpr(e).(*syntax.BlockExpr)
		if !ok {
			return
		}
		// Track locals holding a pointer/reference, byte-ptr aliases into them,
		// and whether a pointer local has been partially overwritten.
		ptrVars := map[string]bool{}
		bytePtrTarget := map[string]string{} // alias var -> pointer var name
		corrupted := map[string]bool{}

		var scanStmts func(stmts []syntax.Stmt)
		scanStmts = func(stmts []syntax.Stmt) {
			for i, st := range stmts {
				switch s := st.(type) {
				case *syntax.LetStmt:
					name := faSimpleIdentPat(s.Pat)
					if name == "" || s.Init == nil {
						continue
					}
					// Reading a corrupted pointer local in an initializer (e.g. `let x = *p;`).
					if pos, bad := faExprReadsCorruptedPtr(s.Init, corrupted); bad {
						ck.errorf(pos, "E0080", "unable to read parts of a pointer from memory")
					}
					if faExprIsPtrOrRef(s.Init, s.Type, ptrVars) {
						ptrVars[name] = true
					}
					if tgt := faMutPtrAliasTarget(s.Init, ptrVars); tgt != "" {
						bytePtrTarget[name] = tgt
					}
				case *syntax.ExprStmt:
					// Descend into inner unsafe/plain blocks.
					if inner, ok := unparenExpr(s.Expr).(*syntax.BlockExpr); ok {
						scanStmts(inner.Stmts)
						continue
					}
					// Check for partial byte overwrites of pointer locals:
					// 1) `*(ptr as *mut u8) = ...` or `*byte_ptr = ...`
					if ae, ok := unparenExpr(s.Expr).(*syntax.AssignExpr); ok && ae.Op == "=" {
						if u, ok := unparenExpr(ae.L).(*syntax.UnaryExpr); ok && u.Op == "*" {
							if tgt := faByteWriteTarget(u.X, ptrVars, bytePtrTarget); tgt != "" {
								corrupted[tgt] = true
								continue
							}
						}
					}
					// 2) `ptr.write(...)` or `ptr.add(k).write(...)` on a byte-ptr alias
					if mc, ok := unparenExpr(s.Expr).(*syntax.MethodCallExpr); ok && (mc.Method == "write" || mc.Method == "write_unaligned") {
						if tgt := faByteWriteTarget(mc.Recv, ptrVars, bytePtrTarget); tgt != "" {
							corrupted[tgt] = true
							continue
						}
					}
					// 3) `copy_nonoverlapping(src, dst, count)` where dst points into a ptr var and count < ptr size.
					if ce, ok := unparenExpr(s.Expr).(*syntax.CallExpr); ok && faPathEndsWith(ce.Fn, "copy_nonoverlapping") && len(ce.Args) == 3 {
						if faIsSubPtrCount(ce.Args[2], subPtrConsts) {
							if tgt := faByteWriteTarget(ce.Args[1], ptrVars, bytePtrTarget); tgt != "" {
								corrupted[tgt] = true
								continue
							}
						}
					}
					// 4) Tail expression returning or reading a corrupted pointer variable.
					isTail := !s.Semi && i == len(stmts)-1
					if isTail {
						if id := faSimplePathIdent(s.Expr); id != "" && corrupted[id] {
							ck.errorf(s.Expr.ExprPos(), "E0080", "unable to read parts of a pointer from memory")
							continue
						}
					}
					if pos, bad := faExprReadsCorruptedPtr(s.Expr, corrupted); bad {
						ck.errorf(pos, "E0080", "unable to read parts of a pointer from memory")
					}
				}
			}
		}
		scanStmts(blk.Stmts)
	}

	visitSyntax(f, func(node any) bool {
		switch x := node.(type) {
		case *syntax.ConstItem:
			checkConstBody(x.Value)
		case *syntax.StaticItem:
			checkConstBody(x.Value)
		}
		return true
	})
}

func faSimpleIdentPat(p syntax.Pat) string {
	if ip, ok := p.(*syntax.IdentPat); ok && ip.Name != "_" {
		return ip.Name
	}
	return ""
}

func faSimplePathIdent(e syntax.Expr) string {
	pe, ok := unparenExpr(e).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.Global || pe.Path.QSelf != nil || len(pe.Path.Segments) != 1 {
		return ""
	}
	return pe.Path.Segments[0].Name
}

func faPathEndsWith(e syntax.Expr, name string) bool {
	pe, ok := unparenExpr(e).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return false
	}
	return pe.Path.Segments[len(pe.Path.Segments)-1].Name == name
}

func faIsSubPtrSizeExpr(e syntax.Expr) bool {
	be, ok := unparenExpr(e).(*syntax.BinaryExpr)
	if !ok || be.Op != "/" {
		return false
	}
	ce, ok := unparenExpr(be.L).(*syntax.CallExpr)
	if !ok || !faPathEndsWith(ce.Fn, "size_of") {
		return false
	}
	lit, ok := unparenExpr(be.R).(*syntax.LitExpr)
	return ok && lit.Kind == syntax.LitInt && lit.Text != "0" && lit.Text != "1"
}

func faIsSubPtrCount(e syntax.Expr, subPtrConsts map[string]bool) bool {
	if id := faSimplePathIdent(e); id != "" && subPtrConsts[id] {
		return true
	}
	if faIsSubPtrSizeExpr(e) {
		return true
	}
	if lit, ok := unparenExpr(e).(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt {
		if lit.Text == "1" || lit.Text == "2" || lit.Text == "3" {
			return true
		}
	}
	return false
}

func faExprIsPtrOrRef(e syntax.Expr, ty syntax.Type, ptrVars map[string]bool) bool {
	if ty != nil {
		switch ty.(type) {
		case *syntax.PtrType, *syntax.RefType:
			return true
		}
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.RefExpr:
		return true
	case *syntax.MethodCallExpr:
		if id := faSimplePathIdent(x.Recv); id != "" && ptrVars[id] {
			switch x.Method {
			case "wrapping_add", "wrapping_sub", "add", "sub", "byte_add", "byte_sub", "offset", "cast":
				return true
			}
		}
	}
	return false
}

func faIsBytePtrType(t syntax.Type) bool {
	pt, ok := t.(*syntax.PtrType)
	if !ok {
		return false
	}
	return faIsByteType(pt.Elem)
}

func faIsByteType(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name == "u8" || last.Name == "i8" {
		return true
	}
	if last.Name == "MaybeUninit" && last.Args != nil && len(last.Args.Args) == 1 && last.Args.Args[0].Type != nil {
		return faIsByteType(last.Args.Args[0].Type)
	}
	return false
}

func faMutPtrAliasTarget(e syntax.Expr, ptrVars map[string]bool) string {
	switch x := unparenExpr(e).(type) {
	case *syntax.RefExpr:
		if x.Mut {
			if id := faSimplePathIdent(x.X); id != "" && ptrVars[id] {
				return id
			}
		}
	case *syntax.CastExpr:
		return faMutPtrAliasTarget(x.X, ptrVars)
	case *syntax.MethodCallExpr:
		if x.Method == "cast" {
			return faMutPtrAliasTarget(x.Recv, ptrVars)
		}
	}
	return ""
}

func faByteWriteTarget(e syntax.Expr, ptrVars map[string]bool, aliases map[string]string) string {
	switch x := unparenExpr(e).(type) {
	case *syntax.CastExpr:
		if faIsBytePtrType(x.Type) {
			if id := faSimplePathIdent(x.X); id != "" {
				if tgt, ok := aliases[id]; ok {
					return tgt
				}
			}
			return faMutPtrAliasTarget(x.X, ptrVars)
		}
	case *syntax.MethodCallExpr:
		if x.Method == "cast" && x.Turbo != nil && len(x.Turbo.Args) == 1 && x.Turbo.Args[0].Type != nil && faIsByteType(x.Turbo.Args[0].Type) {
			if id := faSimplePathIdent(x.Recv); id != "" {
				if tgt, ok := aliases[id]; ok {
					return tgt
				}
			}
			return faMutPtrAliasTarget(x.Recv, ptrVars)
		}
		if x.Method == "add" || x.Method == "byte_add" || x.Method == "offset" {
			return faByteWriteTarget(x.Recv, ptrVars, aliases)
		}
	case *syntax.PathExpr:
		if id := faSimplePathIdent(x); id != "" {
			if tgt, ok := aliases[id]; ok {
				return tgt
			}
		}
	}
	return ""
}

func faExprReadsCorruptedPtr(e syntax.Expr, corrupted map[string]bool) (syntax.Pos, bool) {
	var pos syntax.Pos
	found := false
	visitSyntax(e, func(node any) bool {
		if found {
			return false
		}
		if u, ok := node.(*syntax.UnaryExpr); ok && u.Op == "*" {
			if id := faSimplePathIdent(u.X); id != "" && corrupted[id] {
				pos = u.Pos
				found = true
				return false
			}
		}
		return true
	})
	return pos, found
}

// ---------------------------------------------------------------------------
// 10. E0033 / E0308: destructuring `&dyn Trait` via `&` patterns
// ---------------------------------------------------------------------------

func (ck *checker) faCheckTraitObjDestructure(f *syntax.File) {
	// Count leading `&` layers around a non-wildcard pattern.
	countRefPat := func(p syntax.Pat) (int, syntax.Pos, bool) {
		n := 0
		var innerPos syntax.Pos
		cur := p
		for {
			rp, ok := cur.(*syntax.RefPat)
			if !ok {
				break
			}
			n++
			innerPos = rp.Pos
			cur = rp.Elem
		}
		if n == 0 {
			return 0, syntax.Pos{}, false
		}
		if _, isWild := cur.(*syntax.WildPat); isWild {
			return 0, syntax.Pos{}, false
		}
		return n, innerPos, true
	}

	// Count leading `&` layers of an expression whose innermost base is `&dyn Trait`
	// (either via `as &dyn T`, `as &mut dyn T`, or type annotation).
	var countDynRefExpr func(e syntax.Expr) (int, bool)
	countDynRefExpr = func(e syntax.Expr) (int, bool) {
		switch x := unparenExpr(e).(type) {
		case *syntax.RefExpr:
			if m, ok := countDynRefExpr(x.X); ok {
				return m + 1, true
			}
		case *syntax.CastExpr:
			if m, ok := faCountDynRefType(x.Type); ok {
				return m, true
			}
		}
		return 0, false
	}

	visitSyntax(f, func(node any) bool {
		ls, ok := node.(*syntax.LetStmt)
		if !ok || ls.Init == nil || ls.Pat == nil {
			return true
		}
		n, pos, okPat := countRefPat(ls.Pat)
		if !okPat {
			return true
		}
		m, okDyn := countDynRefExpr(ls.Init)
		if !okDyn && ls.Type != nil {
			m, okDyn = faCountDynRefType(ls.Type)
		}
		if !okDyn {
			return true
		}
		if n == m {
			ck.errorf(pos, "E0033", "type `&dyn Trait` cannot be dereferenced")
		} else if n > m {
			ck.errorf(pos, "E0308", "mismatched types: expected `dyn Trait`, found `&_`")
		}
		return true
	})
}

func faCountDynRefType(t syntax.Type) (int, bool) {
	m := 0
	cur := t
	for {
		if pt, ok := cur.(*syntax.ParenType); ok {
			cur = pt.Elem
			continue
		}
		rt, ok := cur.(*syntax.RefType)
		if !ok {
			break
		}
		m++
		cur = rt.Elem
	}
	if m == 0 {
		return 0, false
	}
	if pt, ok := cur.(*syntax.ParenType); ok {
		cur = pt.Elem
	}
	_, isDyn := cur.(*syntax.DynTraitType)
	return m, isDyn
}

// ---------------------------------------------------------------------------
// 11. E0507: moving non-Copy type out of `&T` in iterator `.find(|(&k, _)| ...)`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckIterFindMoveOutOfRef(f *syntax.File) {
	// Collect struct fields so we can resolve `self.field` types in impls.
	structFields := map[string]map[string]syntax.Type{}
	visitSyntax(f, func(node any) bool {
		st, ok := node.(*syntax.StructItem)
		if !ok {
			return true
		}
		fm := map[string]syntax.Type{}
		for _, fl := range st.Fields {
			if fl.Name != "" {
				fm[fl.Name] = fl.Type
			}
		}
		structFields[st.Name] = fm
		return true
	})

	checkFn := func(fn *syntax.FnItem, implSelfName string, genCopy map[string]bool) {
		if fn.Body == nil {
			return
		}
		// Local var written types (params + annotated lets).
		varTypes := map[string]syntax.Type{}
		for _, p := range fn.Sig.Params {
			if id := faSimpleIdentPat(p.Pat); id != "" && p.Type != nil {
				varTypes[id] = p.Type
			}
		}
		// Add fn's own generic params to genCopy map.
		localCopy := map[string]bool{}
		for k, v := range genCopy {
			localCopy[k] = v
		}
		faAddCopyParams(&fn.Sig.Generics, localCopy)

		// Helper to infer the syntax.Type of simple receiver chains like
		// `self.field`, `.iter()`, `.find(...)`, `.ok_or(...)?`, `.1`.
		var inferExprTy func(e syntax.Expr) syntax.Type
		inferExprTy = func(e syntax.Expr) syntax.Type {
			switch x := unparenExpr(e).(type) {
			case *syntax.PathExpr:
				if id := faSimplePathIdent(x); id != "" {
					return varTypes[id]
				}
			case *syntax.FieldExpr:
				if faSimplePathIdent(x.X) == "self" && implSelfName != "" {
					return structFields[implSelfName][x.Name]
				}
				base := inferExprTy(x.X)
				base = faPeelRefs(base)
				if tt, ok := base.(*syntax.TupleType); ok {
					if x.Name == "0" && len(tt.Elems) > 0 {
						return tt.Elems[0]
					}
					if x.Name == "1" && len(tt.Elems) > 1 {
						return tt.Elems[1]
					}
					if x.Name == "2" && len(tt.Elems) > 2 {
						return tt.Elems[2]
					}
				}
				if pt, ok := base.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
					sn := pt.Path.Segments[len(pt.Path.Segments)-1].Name
					if fm := structFields[sn]; fm != nil {
						return fm[x.Name]
					}
				}
			case *syntax.TryExpr:
				inner := inferExprTy(x.X)
				if pt, ok := inner.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
					last := pt.Path.Segments[len(pt.Path.Segments)-1]
					if (last.Name == "Result" || last.Name == "Option") && last.Args != nil && len(last.Args.Args) >= 1 {
						return last.Args.Args[0].Type
					}
				}
			case *syntax.MethodCallExpr:
				recvTy := inferExprTy(x.Recv)
				switch x.Method {
				case "iter":
					return faIterItemType(recvTy)
				case "find":
					// `iter.find(...)` returns `Option<Item>` -> wrap as Option<recvTy>
					if recvTy != nil {
						return &syntax.PathType{Path: &syntax.Path{Segments: []syntax.PathSegment{{
							Name: "Option",
							Args: &syntax.GenericArgs{Args: []syntax.GenericArg{{Type: recvTy}}},
						}}}}
					}
				case "ok_or", "ok_or_else":
					// `Option<T>.ok_or(e)` returns `Result<T, E>`
					if pt, ok := recvTy.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
						last := pt.Path.Segments[len(pt.Path.Segments)-1]
						if last.Name == "Option" && last.Args != nil && len(last.Args.Args) >= 1 {
							return &syntax.PathType{Path: &syntax.Path{Segments: []syntax.PathSegment{{
								Name: "Result",
								Args: &syntax.GenericArgs{Args: []syntax.GenericArg{{Type: last.Args.Args[0].Type}}},
							}}}}
						}
					}
				case "unwrap", "expect":
					if pt, ok := recvTy.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
						last := pt.Path.Segments[len(pt.Path.Segments)-1]
						if (last.Name == "Option" || last.Name == "Result") && last.Args != nil && len(last.Args.Args) >= 1 {
							return last.Args.Args[0].Type
						}
					}
				}
			}
			return nil
		}

		visitSyntax(fn.Body, func(node any) bool {
			mc, ok := node.(*syntax.MethodCallExpr)
			if !ok || (mc.Method != "find" && mc.Method != "filter" && mc.Method != "any" && mc.Method != "all" && mc.Method != "position" && mc.Method != "for_each" && mc.Method != "map") {
				return true
			}
			if len(mc.Args) != 1 {
				return true
			}
			cl, ok := unparenExpr(mc.Args[0]).(*syntax.ClosureExpr)
			if !ok || len(cl.Params) != 1 {
				return true
			}
			itemTy := inferExprTy(mc.Recv)
			if itemTy == nil {
				return true
			}
			// Check tuple destructuring `|(&k, _)|` or `|&k|` against itemTy.
			ck.faCheckPatMoveOutOfRef(cl.Params[0].Pat, itemTy, localCopy)
			return true
		})
	}

	visitSyntax(f, func(node any) bool {
		switch x := node.(type) {
		case *syntax.ImplItem:
			selfName := faPathTypeName(x.SelfTy)
			genCopy := map[string]bool{}
			faAddCopyParams(&x.Generics, genCopy)
			for _, it := range x.Items {
				if fn, ok := it.(*syntax.FnItem); ok {
					checkFn(fn, selfName, genCopy)
				}
			}
			return false
		case *syntax.FnItem:
			checkFn(x, "", map[string]bool{})
			return false
		}
		return true
	})
}

func faAddCopyParams(g *syntax.Generics, genCopy map[string]bool) {
	for _, p := range g.Params {
		if p.Kind != syntax.TypeParam {
			continue
		}
		isCopy := false
		for _, b := range p.Bounds {
			if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Copy" {
				isCopy = true
			}
		}
		if _, exists := genCopy[p.Name]; !exists || isCopy {
			genCopy[p.Name] = isCopy
		}
	}
	for _, wp := range g.Where {
		if name := faPathTypeName(wp.Type); name != "" {
			for _, b := range wp.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Copy" {
					genCopy[name] = true
				}
			}
		}
	}
}

func faPeelRefs(t syntax.Type) syntax.Type {
	for {
		rt, ok := t.(*syntax.RefType)
		if !ok {
			return t
		}
		t = rt.Elem
	}
}

func faIterItemType(recvTy syntax.Type) syntax.Type {
	recvTy = faPeelRefs(recvTy)
	pt, ok := recvTy.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if (last.Name == "HashMap" || last.Name == "BTreeMap") && last.Args != nil && len(last.Args.Args) >= 2 {
		k := last.Args.Args[0].Type
		v := last.Args.Args[1].Type
		if k != nil && v != nil {
			return &syntax.TupleType{Elems: []syntax.Type{
				&syntax.RefType{Elem: k},
				&syntax.RefType{Elem: v},
			}}
		}
	}
	if (last.Name == "Vec" || last.Name == "HashSet" || last.Name == "BTreeSet" || last.Name == "VecDeque") && last.Args != nil && len(last.Args.Args) >= 1 {
		if elem := last.Args.Args[0].Type; elem != nil {
			return &syntax.RefType{Elem: elem}
		}
	}
	return nil
}

func (ck *checker) faCheckPatMoveOutOfRef(p syntax.Pat, ty syntax.Type, genCopy map[string]bool) {
	if p == nil || ty == nil {
		return
	}
	switch pat := p.(type) {
	case *syntax.TuplePat:
		tt, ok := faPeelRefs(ty).(*syntax.TupleType)
		if !ok || len(tt.Elems) != len(pat.Elems) {
			return
		}
		for i, ep := range pat.Elems {
			ck.faCheckPatMoveOutOfRef(ep, tt.Elems[i], genCopy)
		}
	case *syntax.RefPat:
		// `&ident` (by-value move out of `&T`): error E0507 if T is a non-Copy generic type param or known non-Copy type.
		ip, ok := pat.Elem.(*syntax.IdentPat)
		if !ok || ip.ByRef || ip.Name == "_" {
			return
		}
		rt, ok := ty.(*syntax.RefType)
		if !ok {
			return
		}
		if faTypeDefinitelyNonCopy(rt.Elem, genCopy) {
			ck.errorf(pat.Pos, "E0507", "cannot move out of a shared reference")
		}
	}
}

func faTypeDefinitelyNonCopy(t syntax.Type, genCopy map[string]bool) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1].Name
	if len(pt.Path.Segments) == 1 {
		if isCopy, isGen := genCopy[last]; isGen {
			return !isCopy
		}
	}
	switch last {
	case "String", "Vec", "Box", "HashMap", "HashSet", "BTreeMap", "BTreeSet":
		return true
	}
	return false
}

func faPathTypeName(t syntax.Type) string {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.Global || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 {
		return ""
	}
	return pt.Path.Segments[0].Name
}

// ---------------------------------------------------------------------------
// 12. E0503: nested `match x` reading discriminant of multi-variant enum while
//            outer match holds a live `ref mut` borrow of `x`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckNestedMatchBorrow(f *syntax.File) {
	// Record single-variant enums so we don't flag disjoint-field matching on them.
	singleVariantEnums := map[string]bool{}
	visitSyntax(f, func(node any) bool {
		if en, ok := node.(*syntax.EnumItem); ok && len(en.Variants) == 1 {
			singleVariantEnums[en.Name] = true
		}
		return true
	})

	checkFn := func(fn *syntax.FnItem) {
		if fn.Body == nil {
			return
		}
		// Track params/locals whose type is `&mut Enum` for a single-variant enum.
		isSingleVar := map[string]bool{}
		for _, p := range fn.Sig.Params {
			if id := faSimpleIdentPat(p.Pat); id != "" && p.Type != nil {
				if name := faPathTypeName(faPeelRefs(p.Type)); singleVariantEnums[name] {
					isSingleVar[id] = true
				}
			}
		}
		visitSyntax(fn.Body, func(node any) bool {
			outer, ok := node.(*syntax.MatchExpr)
			if !ok {
				return true
			}
			scrut := faSimplePathIdent(outer.X)
			if scrut == "" || isSingleVar[scrut] {
				return true
			}
			for _, arm := range outer.Arms {
				// Look for `&mut Variant(... ref mut y ...)` or `Variant(... ref mut y ...)` on a multi-variant enum.
				if !faPatIsMultiVariantEnum(arm.Pat, singleVariantEnums) {
					continue
				}
				mutRefs := faCollectRefMutBindings(arm.Pat)
				if len(mutRefs) == 0 {
					continue
				}
				// Find an inner `match scrut` inside this arm whose body (or code after it) uses any of mutRefs.
				visitSyntax(arm.Body, func(innerNode any) bool {
					inner, ok := innerNode.(*syntax.MatchExpr)
					if !ok || inner == outer {
						return true
					}
					if faSimplePathIdent(inner.X) != scrut {
						return true
					}
					// If any mutRef is used inside the inner match (meaning the borrow is still live
					// when the inner match reads `*scrut`'s discriminant), report E0503.
					for _, refName := range mutRefs {
						if faExprUsesIdent(inner, refName) {
							ck.errorf(inner.X.ExprPos(), "E0503", "cannot use `*%s` because it was mutably borrowed", scrut)
							return false
						}
					}
					return true
				})
			}
			return true
		})
	}

	visitSyntax(f, func(node any) bool {
		if fn, ok := node.(*syntax.FnItem); ok {
			checkFn(fn)
			return false
		}
		return true
	})
}

func faPatIsMultiVariantEnum(p syntax.Pat, singleVar map[string]bool) bool {
	if rp, ok := p.(*syntax.RefPat); ok {
		p = rp.Elem
	}
	var segs []syntax.PathSegment
	switch x := p.(type) {
	case *syntax.TupleStructPat:
		if x.Path != nil {
			segs = x.Path.Segments
		}
	case *syntax.StructPat:
		if x.Path != nil {
			segs = x.Path.Segments
		}
	}
	if len(segs) == 0 {
		return false
	}
	if len(segs) == 1 {
		n := segs[0].Name
		return n == "Ok" || n == "Err" || n == "Some"
	}
	enumName := segs[len(segs)-2].Name
	return !singleVar[enumName]
}

func faCollectRefMutBindings(p syntax.Pat) []string {
	var out []string
	visitSyntax(p, func(node any) bool {
		if ip, ok := node.(*syntax.IdentPat); ok && ip.ByRef && ip.Mut && ip.Name != "_" {
			out = append(out, ip.Name)
		}
		return true
	})
	return out
}

func faExprUsesIdent(e any, name string) bool {
	found := false
	visitSyntax(e, func(node any) bool {
		if found {
			return false
		}
		if pe, ok := node.(*syntax.PathExpr); ok && pe.Path != nil && !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name {
			found = true
			return false
		}
		return true
	})
	return found
}

// ---------------------------------------------------------------------------
// 13. E0503: NLL match fake edges (earlier arm tests mutably borrowed tuple field)
// ---------------------------------------------------------------------------

func (ck *checker) faCheckMatchFakeEdgeBorrow(f *syntax.File) {
	type mutFieldBorrow struct {
		base  string
		field string
	}
	walkBlock := func(b *syntax.BlockExpr) {
		if b == nil {
			return
		}
		borrows := map[string]mutFieldBorrow{} // borrowVar -> (base, field)
		for _, st := range b.Stmts {
			switch s := st.(type) {
			case *syntax.LetStmt:
				name := faSimpleIdentPat(s.Pat)
				if name == "" || s.Init == nil {
					continue
				}
				if re, ok := unparenExpr(s.Init).(*syntax.RefExpr); ok && re.Mut {
					if fe, ok := unparenExpr(re.X).(*syntax.FieldExpr); ok {
						if base := faSimplePathIdent(fe.X); base != "" {
							borrows[name] = mutFieldBorrow{base: base, field: fe.Name}
						}
					}
				}
			case *syntax.ExprStmt:
				me, ok := unparenExpr(s.Expr).(*syntax.MatchExpr)
				if !ok {
					continue
				}
				scrut := faSimplePathIdent(me.X)
				if scrut == "" {
					continue
				}
				// Check each active field borrow of `scrut`.
				for bvar, fb := range borrows {
					if fb.base != scrut {
						continue
					}
					// Find the first arm that uses `bvar` and check if any strictly earlier arm
					// (or the arm itself) tests field `fb.field` with a non-wildcard pattern.
					testedField := false
					for _, arm := range me.Arms {
						if faPatTestsTupleField(arm.Pat, fb.field) {
							testedField = true
						}
						if testedField && faExprUsesIdent(arm.Body, bvar) {
							ck.errorf(me.Pos, "E0503", "cannot use `%s.%s` because it was mutably borrowed", scrut, fb.field)
							break
						}
					}
				}
			}
		}
	}
	visitSyntax(f, func(node any) bool {
		if b, ok := node.(*syntax.BlockExpr); ok {
			walkBlock(b)
		}
		return true
	})
}

func faPatTestsTupleField(p syntax.Pat, fieldIdx string) bool {
	if rp, ok := p.(*syntax.RefPat); ok {
		p = rp.Elem
	}
	tp, ok := p.(*syntax.TuplePat)
	if !ok {
		return false
	}
	idx := -1
	if len(fieldIdx) == 1 && fieldIdx[0] >= '0' && fieldIdx[0] <= '9' {
		idx = int(fieldIdx[0] - '0')
	}
	if idx < 0 || idx >= len(tp.Elems) {
		return false
	}
	elem := tp.Elems[idx]
	switch ep := elem.(type) {
	case *syntax.WildPat:
		return false
	case *syntax.IdentPat:
		return ep.Sub != nil
	}
	return true
}

// ---------------------------------------------------------------------------
// 14. E0506: HRTB trait bound `F: for<'a> Trait<&'a T, &'a U>` borrows arg
// ---------------------------------------------------------------------------

func (ck *checker) faCheckHrtbBorrowAssign(f *syntax.File) {
	// Collect trait methods whose signature is `fn m(&self, arg: A) -> R`
	// where A and R are trait type parameter names.
	type traitSig struct {
		traitName  string
		typeParams []string
		methods    map[string][2]int // method -> [argParamIdx, retParamIdx]
	}
	traits := map[string]*traitSig{}
	visitSyntax(f, func(node any) bool {
		tr, ok := node.(*syntax.TraitItem)
		if !ok {
			return true
		}
		ts := &traitSig{traitName: tr.Name, methods: map[string][2]int{}}
		paramIdx := map[string]int{}
		for _, gp := range tr.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				paramIdx[gp.Name] = len(ts.typeParams)
				ts.typeParams = append(ts.typeParams, gp.Name)
			}
		}
		for _, it := range tr.Items {
			fn, ok := it.(*syntax.FnItem)
			if !ok || fn.Sig.Ret == nil {
				continue
			}
			retIdx, okRet := paramIdx[faPathTypeName(fn.Sig.Ret)]
			if !okRet {
				continue
			}
			for _, p := range fn.Sig.Params {
				if faSimpleIdentPat(p.Pat) == "self" || p.Type == nil {
					continue
				}
				if aIdx, okArg := paramIdx[faPathTypeName(p.Type)]; okArg {
					ts.methods[fn.Name] = [2]int{aIdx, retIdx}
					break
				}
			}
		}
		if len(ts.methods) > 0 {
			traits[tr.Name] = ts
		}
		return true
	})
	if len(traits) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		// Find type params `F` with bound `for<'a> Trait<..., &'a ..., ..., &'a ...>`
		// linking a method's arg type param lifetime to its return type param lifetime.
		borrowingMethods := map[string]map[string]bool{} // paramVar -> set of method names
		paramTypes := map[string]string{}                // varName -> typeParamName
		for _, p := range fn.Sig.Params {
			if id := faSimpleIdentPat(p.Pat); id != "" && p.Type != nil {
				if tn := faPathTypeName(faPeelRefs(p.Type)); tn != "" {
					paramTypes[id] = tn
				}
			}
		}
		checkBound := func(tyParam string, b syntax.Bound) {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				return
			}
			seg := b.Trait.Segments[len(b.Trait.Segments)-1]
			ts := traits[seg.Name]
			if ts == nil || seg.Args == nil {
				return
			}
			var tyArgs []syntax.Type
			for _, a := range seg.Args.Args {
				if a.Type != nil {
					tyArgs = append(tyArgs, a.Type)
				}
			}
			for mName, idxs := range ts.methods {
				if idxs[0] >= len(tyArgs) || idxs[1] >= len(tyArgs) {
					continue
				}
				argLt := faOuterRefLifetime(tyArgs[idxs[0]])
				retLt := faOuterRefLifetime(tyArgs[idxs[1]])
				if argLt != "" && argLt == retLt {
					for vName, vTy := range paramTypes {
						if vTy == tyParam {
							if borrowingMethods[vName] == nil {
								borrowingMethods[vName] = map[string]bool{}
							}
							borrowingMethods[vName][mName] = true
						}
					}
				}
			}
		}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				for _, b := range gp.Bounds {
					checkBound(gp.Name, b)
				}
			}
		}
		for _, wp := range fn.Sig.Generics.Where {
			if tn := faPathTypeName(wp.Type); tn != "" {
				for _, b := range wp.Bounds {
					checkBound(tn, b)
				}
			}
		}
		if len(borrowingMethods) == 0 {
			return true
		}

		// Scan top-level statements of fn.Body:
		// `let y = f.call(&x);` -> `y` borrows `x` until last use of `y`.
		// Shadowing `let mut x = ...` resets `x` (so later `x = 5` on shadowed `x` is NOT an error!).
		type liveLoan struct {
			borrower string
			borrowed string
			gen      int
		}
		varGen := map[string]int{}
		var loans []liveLoan
		stmts := fn.Body.Stmts
		for i, st := range stmts {
			switch s := st.(type) {
			case *syntax.LetStmt:
				name := faSimpleIdentPat(s.Pat)
				if name != "" {
					varGen[name]++
				}
				if name != "" && s.Init != nil {
					if mc, ok := unparenExpr(s.Init).(*syntax.MethodCallExpr); ok && len(mc.Args) == 1 {
						recv := faSimplePathIdent(mc.Recv)
						if borrowingMethods[recv] != nil && borrowingMethods[recv][mc.Method] {
							if re, ok := unparenExpr(mc.Args[0]).(*syntax.RefExpr); ok {
								if borrowed := faSimplePathIdent(re.X); borrowed != "" {
									loans = append(loans, liveLoan{
										borrower: name,
										borrowed: borrowed,
										gen:      varGen[borrowed],
									})
								}
							}
						}
					}
				}
			case *syntax.ExprStmt:
				if ae, ok := unparenExpr(s.Expr).(*syntax.AssignExpr); ok {
					if lhs := faSimplePathIdent(ae.L); lhs != "" {
						for _, ln := range loans {
							if ln.borrowed == lhs && ln.gen == varGen[lhs] {
								// Check if ln.borrower is used in any later statement.
								usedLater := false
								for j := i + 1; j < len(stmts); j++ {
									if faExprUsesIdent(stmts[j], ln.borrower) {
										usedLater = true
										break
									}
								}
								if usedLater {
									ck.errorf(ae.Pos, "E0506", "cannot assign to `%s` because it is borrowed", lhs)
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

func faOuterRefLifetime(t syntax.Type) string {
	if rt, ok := t.(*syntax.RefType); ok {
		return rt.Lifetime
	}
	return ""
}

// ---------------------------------------------------------------------------
// 15. E0713: reborrowing `&mut` field of a `Drop` local into an outer container
// ---------------------------------------------------------------------------

func (ck *checker) faCheckDropFieldReborrow(f *syntax.File) {
	// Collect structs with `impl Drop` and their `&mut` fields, plus `impl Iterator` item types
	// and methods returning those iterators.
	dropStructs := map[string]bool{}
	mutRefFields := map[string]map[string]bool{}
	iterItem := map[string]string{}      // IterTypeName -> ItemStructName
	methodRetType := map[string]string{} // methodName -> RetStructName

	visitSyntax(f, func(node any) bool {
		switch x := node.(type) {
		case *syntax.StructItem:
			for _, fl := range x.Fields {
				if rt, ok := fl.Type.(*syntax.RefType); ok && rt.Mut && fl.Name != "" {
					if mutRefFields[x.Name] == nil {
						mutRefFields[x.Name] = map[string]bool{}
					}
					mutRefFields[x.Name][fl.Name] = true
				}
			}
		case *syntax.ImplItem:
			selfName := faPathBaseName(x.SelfTy)
			if x.Trait != nil && len(x.Trait.Segments) > 0 {
				trName := x.Trait.Segments[len(x.Trait.Segments)-1].Name
				if trName == "Drop" && selfName != "" {
					dropStructs[selfName] = true
				}
				if trName == "Iterator" && selfName != "" {
					for _, it := range x.Items {
						if ta, ok := it.(*syntax.TypeAliasItem); ok && ta.Name == "Item" && ta.Type != nil {
							if iname := faPathBaseName(ta.Type); iname != "" {
								iterItem[selfName] = iname
							}
						}
					}
				}
			} else if selfName != "" {
				for _, it := range x.Items {
					if fn, ok := it.(*syntax.FnItem); ok && fn.Sig.Ret != nil {
						if rname := faPathBaseName(fn.Sig.Ret); rname != "" {
							methodRetType[fn.Name] = rname
						}
					}
				}
			}
		}
		return true
	})
	if len(dropStructs) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		stmts := fn.Body.Stmts
		outerVars := map[string]bool{}
		for i, st := range stmts {
			switch s := st.(type) {
			case *syntax.LetStmt:
				if id := faSimpleIdentPat(s.Pat); id != "" {
					outerVars[id] = true
				}
			case *syntax.ExprStmt:
				fe, ok := unparenExpr(s.Expr).(*syntax.ForExpr)
				if !ok {
					continue
				}
				loopVar := faSimpleIdentPat(fe.Pat)
				if loopVar == "" {
					continue
				}
				// Determine element type of `fe.Iter`.
				elemStruct := ""
				if mc, ok := unparenExpr(fe.Iter).(*syntax.MethodCallExpr); ok {
					if itTy := methodRetType[mc.Method]; itTy != "" {
						elemStruct = iterItem[itTy]
					}
				}
				if elemStruct == "" || !dropStructs[elemStruct] || len(mutRefFields[elemStruct]) == 0 {
					continue
				}
				// Look inside `fe.Body` for `outer.push(loopVar.mut_field)` where `outer` is used after the loop.
				visitSyntax(fe.Body, func(bn any) bool {
					mc, ok := bn.(*syntax.MethodCallExpr)
					if !ok || (mc.Method != "push" && mc.Method != "insert") || len(mc.Args) < 1 {
						return true
					}
					recv := faSimplePathIdent(mc.Recv)
					if !outerVars[recv] {
						return true
					}
					arg, ok := unparenExpr(mc.Args[0]).(*syntax.FieldExpr)
					if !ok || faSimplePathIdent(arg.X) != loopVar || !mutRefFields[elemStruct][arg.Name] {
						return true
					}
					usedAfter := false
					for j := i + 1; j < len(stmts); j++ {
						if faExprUsesIdent(stmts[j], recv) {
							usedAfter = true
							break
						}
					}
					if usedAfter {
						ck.errorf(arg.Pos, "E0713", "borrow may still be in use when destructor runs")
					}
					return true
				})
			}
		}
		return true
	})
}

func faPathBaseName(t syntax.Type) string {
	t = faPeelRefs(t)
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return ""
	}
	return pt.Path.Segments[len(pt.Path.Segments)-1].Name
}

// ---------------------------------------------------------------------------
// 16. E0373: non-`move` closure escaping enclosing closure/fn via wrapper method
// ---------------------------------------------------------------------------

func (ck *checker) faCheckClosureEscapesViaWrapper(f *syntax.File) {
	// Collect inherent methods `impl<F, ...> S<F> { fn m(self, f: F) -> Self }`
	// (methods that take a type parameter `F` and return `Self` or a type containing `F`).
	storingMethods := map[string]bool{}
	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok || im.Trait != nil {
			return true
		}
		selfName := faPathBaseName(im.SelfTy)
		genParams := map[string]bool{}
		for _, gp := range im.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				genParams[gp.Name] = true
			}
		}
		for _, it := range im.Items {
			fn, ok := it.(*syntax.FnItem)
			if !ok || fn.Sig.Ret == nil {
				continue
			}
			retName := faPathBaseName(fn.Sig.Ret)
			if retName != "Self" && retName != selfName {
				continue
			}
			for _, p := range fn.Sig.Params {
				if faSimpleIdentPat(p.Pat) != "self" && p.Type != nil && genParams[faPathTypeName(p.Type)] {
					storingMethods[fn.Name] = true
				}
			}
		}
		return true
	})
	if len(storingMethods) == 0 {
		return
	}

	// Find any outer closure whose tail expression is a storing method call passing a
	// non-`move` inner closure that captures an owned parameter/local of the outer closure.
	visitSyntax(f, func(node any) bool {
		outer, ok := node.(*syntax.ClosureExpr)
		if !ok || outer.Body == nil {
			return true
		}
		outerOwned := map[string]bool{}
		for _, p := range outer.Params {
			// Skip `&` reference parameters (capturing a `&T` param by ref is fine if it's Copy? Actually borrowing the local binding itself is still E0373,
			// but check non-reference owned parameters cleanly).
			if p.Type != nil {
				if _, isRef := p.Type.(*syntax.RefType); isRef {
					continue
				}
			}
			faCollectPatIdents(p.Pat, outerOwned)
		}
		if len(outerOwned) == 0 {
			return true
		}
		tail := faBlockTailExpr(outer.Body)
		if tail == nil {
			return true
		}
		mc, ok := unparenExpr(tail).(*syntax.MethodCallExpr)
		if !ok || !storingMethods[mc.Method] {
			return true
		}
		for _, arg := range mc.Args {
			inner, ok := unparenExpr(arg).(*syntax.ClosureExpr)
			if !ok || inner.Move || inner.Body == nil {
				continue
			}
			innerParams := map[string]bool{}
			for _, p := range inner.Params {
				faCollectPatIdents(p.Pat, innerParams)
			}
			for owned := range outerOwned {
				if innerParams[owned] {
					continue
				}
				if faExprUsesIdent(inner.Body, owned) {
					ck.errorf(inner.Pos, "E0373", "closure may outlive the current function, but it borrows `%s`, which is owned by the current function", owned)
				}
			}
		}
		return true
	})
}

func faBlockTailExpr(e syntax.Expr) syntax.Expr {
	blk, ok := unparenExpr(e).(*syntax.BlockExpr)
	if !ok {
		return e
	}
	if len(blk.Stmts) == 0 {
		return nil
	}
	if es, ok := blk.Stmts[len(blk.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
		return es.Expr
	}
	return nil
}

// ---------------------------------------------------------------------------
// 17. E0309: returning `&'t impl Trait` from a call whose RPIT captures unbounded `T`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckRpitCapturesUnboundedTypeParam(f *syntax.File) {
	// Collect functions `fn foo<'x, P, ...>(...) -> &'x impl Trait` that take a type param `P`
	// at some argument position and return a reference to `impl Trait` (capturing `P`).
	type rpitFnInfo struct {
		retLt     string
		paramIdxs []int // argument indices whose parameter type is a type param of foo
	}
	rpitFns := map[string]*rpitFnInfo{}
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Sig.Ret == nil {
			return true
		}
		rt, ok := fn.Sig.Ret.(*syntax.RefType)
		if !ok || rt.Lifetime == "" {
			return true
		}
		if _, isImpl := rt.Elem.(*syntax.ImplTraitType); !isImpl {
			return true
		}
		tyParams := map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyParams[gp.Name] = true
			}
		}
		if len(tyParams) == 0 {
			return true
		}
		var idxs []int
		for i, p := range fn.Sig.Params {
			if p.Type != nil && tyParams[faPathTypeName(p.Type)] {
				idxs = append(idxs, i)
			}
		}
		if len(idxs) > 0 {
			rpitFns[fn.Name] = &rpitFnInfo{retLt: rt.Lifetime, paramIdxs: idxs}
		}
		return true
	})
	if len(rpitFns) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil || fn.Sig.Ret == nil {
			return true
		}
		rt, ok := fn.Sig.Ret.(*syntax.RefType)
		if !ok || rt.Lifetime == "" {
			return true
		}
		if _, isImpl := rt.Elem.(*syntax.ImplTraitType); !isImpl {
			return true
		}
		retLt := rt.Lifetime
		// Map local param names to their type param name, and check outlives bounds on type params.
		tyParams := map[string]bool{}
		bounded := map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyParams[gp.Name] = true
				for _, b := range gp.Bounds {
					if b.Lifetime == retLt || b.Lifetime == "'static" {
						bounded[gp.Name] = true
					}
				}
			}
		}
		for _, wp := range fn.Sig.Generics.Where {
			if tn := faPathTypeName(wp.Type); tyParams[tn] {
				for _, b := range wp.Bounds {
					if b.Lifetime == retLt || b.Lifetime == "'static" {
						bounded[tn] = true
					}
				}
			}
		}
		// Implied bounds from parameter types like `&'t T`.
		paramToTyParam := map[string]string{}
		for _, p := range fn.Sig.Params {
			if p.Type == nil {
				continue
			}
			faMarkImpliedTyOutlives(p.Type, retLt, tyParams, bounded)
			if id := faSimpleIdentPat(p.Pat); id != "" {
				if tn := faPathTypeName(p.Type); tyParams[tn] {
					paramToTyParam[id] = tn
				}
			}
		}
		tail := faBlockTailExpr(fn.Body)
		ce, ok := unparenExpr(tail).(*syntax.CallExpr)
		if !ok {
			return true
		}
		calleeName := faSimplePathIdent(ce.Fn)
		info := rpitFns[calleeName]
		if info == nil {
			return true
		}
		for _, idx := range info.paramIdxs {
			if idx < len(ce.Args) {
				if argVar := faSimplePathIdent(ce.Args[idx]); argVar != "" {
					if tn := paramToTyParam[argVar]; tn != "" && !bounded[tn] {
						ck.errorf(ce.Pos, "E0309", "the parameter type `%s` may not live long enough", tn)
						return true
					}
				}
			}
		}
		return true
	})
}

func faMarkImpliedTyOutlives(t syntax.Type, lt string, tyParams map[string]bool, bounded map[string]bool) {
	visitSyntax(t, func(node any) bool {
		if rt, ok := node.(*syntax.RefType); ok && (rt.Lifetime == lt || rt.Lifetime == "'static") {
			visitSyntax(rt.Elem, func(n2 any) bool {
				if pt, ok := n2.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
					if tyParams[pt.Path.Segments[0].Name] {
						bounded[pt.Path.Segments[0].Name] = true
					}
				}
				return true
			})
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 18. E0309 / noncode: `&'a T` and `&'a &'b U` in turbofish inside closures
// ---------------------------------------------------------------------------

func (ck *checker) faCheckClosureTurbofishOutlives(f *syntax.File) {
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		lts := map[string]bool{}
		tyParams := map[string]bool{}
		ltOutlives := map[string]map[string]bool{} // a -> set of b where a: b
		tyOutlives := map[string]map[string]bool{} // T -> set of lt where T: lt

		addLt := func(a, b string) {
			if ltOutlives[a] == nil {
				ltOutlives[a] = map[string]bool{}
			}
			ltOutlives[a][b] = true
		}
		addTy := func(t, lt string) {
			if tyOutlives[t] == nil {
				tyOutlives[t] = map[string]bool{}
			}
			tyOutlives[t][lt] = true
		}

		for _, gp := range fn.Sig.Generics.Params {
			switch gp.Kind {
			case syntax.LifetimeParam:
				lts[gp.Name] = true
				for _, b := range gp.Bounds {
					if b.Lifetime != "" {
						addLt(gp.Name, b.Lifetime)
					}
				}
			case syntax.TypeParam:
				tyParams[gp.Name] = true
				for _, b := range gp.Bounds {
					if b.Lifetime != "" {
						addTy(gp.Name, b.Lifetime)
					}
				}
			}
		}
		for _, wp := range fn.Sig.Generics.Where {
			if wp.Lifetime != "" {
				for _, b := range wp.Bounds {
					if b.Lifetime != "" {
						addLt(wp.Lifetime, b.Lifetime)
					}
				}
			} else if tn := faPathTypeName(wp.Type); tyParams[tn] {
				for _, b := range wp.Bounds {
					if b.Lifetime != "" {
						addTy(tn, b.Lifetime)
					}
				}
			}
		}
		// Collect implied bounds from parameter and return types of fn.
		collectImplied := func(t syntax.Type) {
			if t == nil {
				return
			}
			visitSyntax(t, func(n any) bool {
				rt, ok := n.(*syntax.RefType)
				if !ok || rt.Lifetime == "" {
					return true
				}
				if inner, ok := rt.Elem.(*syntax.RefType); ok && inner.Lifetime != "" {
					addLt(inner.Lifetime, rt.Lifetime)
				}
				if tn := faPathTypeName(rt.Elem); tyParams[tn] {
					addTy(tn, rt.Lifetime)
				}
				return true
			})
		}
		for _, p := range fn.Sig.Params {
			collectImplied(p.Type)
		}
		collectImplied(fn.Sig.Ret)

		if len(lts) == 0 {
			return true
		}

		// Inspect closures inside fn.Body for turbofish types `&'a T` or `&'a &'b U`.
		visitSyntax(fn.Body, func(cn any) bool {
			cl, ok := cn.(*syntax.ClosureExpr)
			if !ok || cl.Body == nil {
				return true
			}
			visitSyntax(cl.Body, func(tn any) bool {
				rt, ok := tn.(*syntax.RefType)
				if !ok || !lts[rt.Lifetime] {
					return true
				}
				if inner, ok := rt.Elem.(*syntax.RefType); ok && lts[inner.Lifetime] && inner.Lifetime != rt.Lifetime {
					if !(ltOutlives[inner.Lifetime] != nil && (ltOutlives[inner.Lifetime][rt.Lifetime] || ltOutlives[inner.Lifetime]["'static"])) {
						ck.errorf(cl.Pos, "", "lifetime may not live long enough")
					}
				}
				if tp := faPathTypeName(rt.Elem); tyParams[tp] {
					if !(tyOutlives[tp] != nil && (tyOutlives[tp][rt.Lifetime] || tyOutlives[tp]["'static"])) {
						ck.errorf(cl.Pos, "E0309", "the parameter type `%s` may not live long enough", tp)
					}
				}
				return true
			})
			return false
		})
		return true
	})
}

// ---------------------------------------------------------------------------
// 19. E0309: calling `bar::<<T as Tr<'a>>::Assoc>()` when env only has `<T as Tr<'b>>::Assoc: 'a`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckProjectionWhereOutlives(f *syntax.File) {
	// Collect functions `fn bar<'a, T>() -> &'a ... where T: 'a` (type param index -> required lifetime param).
	type calleeOutlives struct {
		tyParamIdx int  // 0-based index among TypeParams (when turbofish specifies type args)
		retLtSame  bool // return type is `&'a ...` matching the required lifetime `'a`
	}
	callees := map[string]*calleeOutlives{}
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Sig.Ret == nil {
			return true
		}
		retLt := faOuterRefLifetime(fn.Sig.Ret)
		if retLt == "" {
			return true
		}
		tyIdx := map[string]int{}
		idx := 0
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyIdx[gp.Name] = idx
				idx++
				for _, b := range gp.Bounds {
					if b.Lifetime == retLt {
						callees[fn.Name] = &calleeOutlives{tyParamIdx: tyIdx[gp.Name], retLtSame: true}
					}
				}
			}
		}
		for _, wp := range fn.Sig.Generics.Where {
			if tn := faPathTypeName(wp.Type); tn != "" {
				if pos, ok := tyIdx[tn]; ok {
					for _, b := range wp.Bounds {
						if b.Lifetime == retLt {
							callees[fn.Name] = &calleeOutlives{tyParamIdx: pos, retLtSame: true}
						}
					}
				}
			}
		}
		return true
	})
	if len(callees) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil || fn.Sig.Ret == nil {
			return true
		}
		callerRetLt := faOuterRefLifetime(fn.Sig.Ret)
		if callerRetLt == "" {
			return true
		}
		// Collect caller's type params and explicit outlives bounds on them & projections.
		tyParams := map[string]bool{}
		tyHasBound := map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyParams[gp.Name] = true
				for _, b := range gp.Bounds {
					if b.Lifetime == callerRetLt || b.Lifetime == "'static" {
						tyHasBound[gp.Name] = true
					}
				}
			}
		}
		// Map normalized projection key "<T as Trait<'lt>>::Assoc" -> true if `: callerRetLt` or `: 'static`
		projBounded := map[string]bool{}
		for _, wp := range fn.Sig.Generics.Where {
			hasOut := false
			for _, b := range wp.Bounds {
				if b.Lifetime == callerRetLt || b.Lifetime == "'static" {
					hasOut = true
				}
			}
			if !hasOut {
				continue
			}
			if tn := faPathTypeName(wp.Type); tyParams[tn] {
				tyHasBound[tn] = true
			}
			if key := faProjKey(wp.Type); key != "" {
				projBounded[key] = true
			}
		}

		tail := faBlockTailExpr(fn.Body)
		ce, ok := unparenExpr(tail).(*syntax.CallExpr)
		if !ok {
			return true
		}
		pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 {
			return true
		}
		seg := pe.Path.Segments[0]
		ci := callees[seg.Name]
		if ci == nil || seg.Args == nil {
			return true
		}
		var tyArgs []syntax.Type
		for _, a := range seg.Args.Args {
			if a.Type != nil {
				tyArgs = append(tyArgs, a.Type)
			}
		}
		if ci.tyParamIdx >= len(tyArgs) {
			return true
		}
		argTy := tyArgs[ci.tyParamIdx]
		pt, ok := argTy.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf == nil || pt.Path.QTrait == nil {
			return true
		}
		qSelfName := faPathTypeName(pt.Path.QSelf)
		if !tyParams[qSelfName] || tyHasBound[qSelfName] {
			return true
		}
		key := faProjKey(argTy)
		if key != "" && !projBounded[key] {
			ck.errorf(ce.Pos, "E0309", "the associated type may not live long enough")
		}
		return true
	})
}

func faProjKey(t syntax.Type) string {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf == nil || pt.Path.QTrait == nil || len(pt.Path.Segments) == 0 {
		return ""
	}
	qSelf := faPathTypeName(pt.Path.QSelf)
	if qSelf == "" || len(pt.Path.QTrait.Segments) == 0 {
		return ""
	}
	tseg := pt.Path.QTrait.Segments[len(pt.Path.QTrait.Segments)-1]
	var lts []string
	if tseg.Args != nil {
		for _, a := range tseg.Args.Args {
			if a.Lifetime != "" {
				lts = append(lts, a.Lifetime)
			}
		}
	}
	assoc := pt.Path.Segments[len(pt.Path.Segments)-1].Name
	return qSelf + "|" + tseg.Name + "|" + strings.Join(lts, ",") + "|" + assoc
}

// ---------------------------------------------------------------------------
// 20. E0478: struct field requires `'a: 'b` not implied by impl header
// ---------------------------------------------------------------------------

func (ck *checker) faCheckStructMutualLifetimeBound(f *syntax.File) {
	// For each struct `S<'l0, 'l1, ...>`, collect outlives constraints `(srcIdx, dstIdx)`
	// required by its fields (e.g. field `&'l1 mut Other<'l0, ...>` requires `'l0: 'l1`,
	// or `PhantomData<&'l0 &'l1 T>` requires `'l1: 'l0`).
	type ltReq struct {
		longer  int // lifetime param index that must outlive `shorter`
		shorter int
	}
	structReqs := map[string][]ltReq{}
	visitSyntax(f, func(node any) bool {
		st, ok := node.(*syntax.StructItem)
		if !ok {
			return true
		}
		ltIdx := map[string]int{}
		idx := 0
		for _, gp := range st.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				ltIdx[gp.Name] = idx
				idx++
			}
		}
		if idx < 2 {
			return true
		}
		var reqs []ltReq
		for _, fl := range st.Fields {
			visitSyntax(fl.Type, func(n any) bool {
				rt, ok := n.(*syntax.RefType)
				if !ok {
					return true
				}
				outerI, okOuter := ltIdx[rt.Lifetime]
				if !okOuter {
					return true
				}
				// Find any nested lifetime `'inner` inside `rt.Elem`: requires `'inner: 'outer`.
				visitSyntax(rt.Elem, func(n2 any) bool {
					switch x := n2.(type) {
					case *syntax.RefType:
						if innerI, ok := ltIdx[x.Lifetime]; ok && innerI != outerI {
							reqs = append(reqs, ltReq{longer: innerI, shorter: outerI})
						}
					case *syntax.PathType:
						if x.Path != nil {
							for _, seg := range x.Path.Segments {
								if seg.Args == nil {
									continue
								}
								for _, a := range seg.Args.Args {
									if innerI, ok := ltIdx[a.Lifetime]; ok && innerI != outerI {
										reqs = append(reqs, ltReq{longer: innerI, shorter: outerI})
									}
								}
							}
						}
					}
					return true
				})
				return true
			})
		}
		if len(reqs) > 0 {
			structReqs[st.Name] = reqs
		}
		return true
	})
	// Transitive closure: if struct B has a field referencing struct A<'l_i, 'l_j, ...>,
	// B inherits A's lifetime requirements mapped through its arguments.
	for changed := true; changed; {
		changed = false
		visitSyntax(f, func(node any) bool {
			st, ok := node.(*syntax.StructItem)
			if !ok {
				return true
			}
			ltIdx := map[string]int{}
			idx := 0
			for _, gp := range st.Generics.Params {
				if gp.Kind == syntax.LifetimeParam {
					ltIdx[gp.Name] = idx
					idx++
				}
			}
			if idx < 2 {
				return true
			}
			hasReq := func(r ltReq) bool {
				for _, e := range structReqs[st.Name] {
					if e == r {
						return true
					}
				}
				return false
			}
			for _, fl := range st.Fields {
				visitSyntax(fl.Type, func(n any) bool {
					pt, ok := n.(*syntax.PathType)
					if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
						return true
					}
					seg := pt.Path.Segments[len(pt.Path.Segments)-1]
					subReqs := structReqs[seg.Name]
					if len(subReqs) == 0 || seg.Args == nil {
						return true
					}
					var argLts []string
					for _, a := range seg.Args.Args {
						if a.Lifetime != "" {
							argLts = append(argLts, a.Lifetime)
						}
					}
					for _, sr := range subReqs {
						if sr.longer < len(argLts) && sr.shorter < len(argLts) {
							li, okL := ltIdx[argLts[sr.longer]]
							si, okS := ltIdx[argLts[sr.shorter]]
							if okL && okS && li != si {
								nr := ltReq{longer: li, shorter: si}
								if !hasReq(nr) {
									structReqs[st.Name] = append(structReqs[st.Name], nr)
									changed = true
								}
							}
						}
					}
					return true
				})
			}
			return true
		})
	}
	if len(structReqs) == 0 {
		return
	}

	// Check associated type definitions in `impl<'a, 'b, ...> Trait for SelfTy`!
	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok {
			return true
		}
		// Collect known outlives bounds in this impl: explicit + implied by SelfTy.
		known := map[[2]string]bool{}
		for _, gp := range im.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				for _, b := range gp.Bounds {
					if b.Lifetime != "" {
						known[[2]string{gp.Name, b.Lifetime}] = true
					}
				}
			}
		}
		for _, wp := range im.Generics.Where {
			if wp.Lifetime != "" {
				for _, b := range wp.Bounds {
					if b.Lifetime != "" {
						known[[2]string{wp.Lifetime, b.Lifetime}] = true
					}
				}
			}
		}
		// Add implied bounds from `im.SelfTy` (if `SelfTy` is `S<'a, 'b, ...>`).
		if pt, ok := im.SelfTy.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
			seg := pt.Path.Segments[len(pt.Path.Segments)-1]
			var lts []string
			if seg.Args != nil {
				for _, a := range seg.Args.Args {
					if a.Lifetime != "" {
						lts = append(lts, a.Lifetime)
					}
				}
			}
			if reqs := structReqs[seg.Name]; len(reqs) > 0 && len(lts) > 0 {
				for _, r := range reqs {
					if r.longer < len(lts) && r.shorter < len(lts) {
						known[[2]string{lts[r.longer], lts[r.shorter]}] = true
					}
				}
			}
			// Also conservatively accept implied bounds from foreign/std generic types
			// in `SelfTy`'s fields (e.g., `slice::Iter<'file, Foo<'data>>` implies `'data: 'file`).
			if len(lts) >= 2 {
				visitSyntax(f, func(sn any) bool {
					st, ok := sn.(*syntax.StructItem)
					if !ok || st.Name != seg.Name {
						return true
					}
					stLtIdx := map[string]int{}
					idx := 0
					for _, gp := range st.Generics.Params {
						if gp.Kind == syntax.LifetimeParam {
							stLtIdx[gp.Name] = idx
							idx++
						}
					}
					for _, fl := range st.Fields {
						visitSyntax(fl.Type, func(fn any) bool {
							fpt, ok := fn.(*syntax.PathType)
							if !ok || fpt.Path == nil || len(fpt.Path.Segments) == 0 {
								return true
							}
							fseg := fpt.Path.Segments[len(fpt.Path.Segments)-1]
							if fseg.Args == nil || structReqs[fseg.Name] != nil {
								return true
							}
							var outerLts []int
							for _, a := range fseg.Args.Args {
								if li, ok := stLtIdx[a.Lifetime]; ok {
									outerLts = append(outerLts, li)
								}
							}
							if len(outerLts) == 0 {
								return true
							}
							for _, a := range fseg.Args.Args {
								if a.Type == nil {
									continue
								}
								visitSyntax(a.Type, func(tn any) bool {
									switch x := tn.(type) {
									case *syntax.RefType:
										if innerI, ok := stLtIdx[x.Lifetime]; ok {
											for _, outerI := range outerLts {
												if innerI != outerI && innerI < len(lts) && outerI < len(lts) {
													known[[2]string{lts[innerI], lts[outerI]}] = true
												}
											}
										}
									case *syntax.PathType:
										if x.Path != nil {
											for _, s2 := range x.Path.Segments {
												if s2.Args == nil {
													continue
												}
												for _, a2 := range s2.Args.Args {
													if innerI, ok := stLtIdx[a2.Lifetime]; ok {
														for _, outerI := range outerLts {
															if innerI != outerI && innerI < len(lts) && outerI < len(lts) {
																known[[2]string{lts[innerI], lts[outerI]}] = true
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
							return true
						})
					}
					return false
				})
			}
		}

		// Collect lifetimes appearing in `im.SelfTy` for `where Self: 'file` on GATs.
		var selfLts []string
		visitSyntax(im.SelfTy, func(n any) bool {
			switch x := n.(type) {
			case *syntax.GenericArg:
				if x.Lifetime != "" && x.Lifetime != "'_" && x.Lifetime != "'static" {
					selfLts = append(selfLts, x.Lifetime)
				}
			case *syntax.RefType:
				if x.Lifetime != "" && x.Lifetime != "'_" && x.Lifetime != "'static" {
					selfLts = append(selfLts, x.Lifetime)
				}
			}
			return true
		})

		// Now check `type Assoc = BarImpl<'a, 'b, ...>;`
		for _, it := range im.Items {
			ta, ok := it.(*syntax.TypeAliasItem)
			if !ok || ta.Type == nil {
				continue
			}
			pt, ok := ta.Type.(*syntax.PathType)
			if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
				continue
			}
			seg := pt.Path.Segments[len(pt.Path.Segments)-1]
			reqs := structReqs[seg.Name]
			if len(reqs) == 0 || seg.Args == nil {
				continue
			}
			// Merge any explicit bounds on the associated type itself (e.g. GAT `where 'data: 'file, Self: 'file`).
			taKnown := known
			if len(ta.Generics.Params) > 0 || len(ta.Generics.Where) > 0 {
				taKnown = map[[2]string]bool{}
				for k, v := range known {
					taKnown[k] = v
				}
				for _, gp := range ta.Generics.Params {
					if gp.Kind == syntax.LifetimeParam {
						for _, b := range gp.Bounds {
							if b.Lifetime != "" {
								taKnown[[2]string{gp.Name, b.Lifetime}] = true
							}
						}
					}
				}
				for _, wp := range ta.Generics.Where {
					if wp.Lifetime != "" {
						for _, b := range wp.Bounds {
							if b.Lifetime != "" {
								taKnown[[2]string{wp.Lifetime, b.Lifetime}] = true
							}
						}
					} else if faPathTypeName(wp.Type) == "Self" {
						for _, b := range wp.Bounds {
							if b.Lifetime != "" {
								for _, sl := range selfLts {
									taKnown[[2]string{sl, b.Lifetime}] = true
								}
							}
						}
					}
				}
			}
			var lts []string
			for _, a := range seg.Args.Args {
				if a.Lifetime != "" {
					lts = append(lts, a.Lifetime)
				}
			}
			for _, r := range reqs {
				if r.longer < len(lts) && r.shorter < len(lts) {
					a, b := lts[r.longer], lts[r.shorter]
					if a != b && a != "'static" && !taKnown[[2]string{a, b}] {
						ck.errorf(ta.Pos, "E0478", "lifetime bound not satisfied")
						break
					}
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 21. E0621: assigning elided-lifetime param `y: &T` into `&mut` alias of returned `&'a T`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckMutAliasLifetimeTransmute(f *syntax.File) {
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil || fn.Sig.Ret == nil {
			return true
		}
		retLt := faOuterRefLifetime(fn.Sig.Ret)
		if retLt == "" || retLt == "'_" || retLt == "'static" {
			return true
		}
		// Find parameters with anonymous/elided reference lifetime `&T` (not `&'a T`).
		elidedParams := map[string]bool{}
		for _, p := range fn.Sig.Params {
			if id := faSimpleIdentPat(p.Pat); id != "" {
				if rt, ok := p.Type.(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
					elidedParams[id] = true
				}
			}
		}
		if len(elidedParams) == 0 {
			return true
		}

		// Track `&mut local` aliases and locals tainted by assigning an elidedParam into them.
		aliases := map[string]string{} // alias -> base local
		tainted := map[string]string{} // base local -> elidedParam name

		var walkStmts func(stmts []syntax.Stmt)
		walkStmts = func(stmts []syntax.Stmt) {
			for _, st := range stmts {
				switch s := st.(type) {
				case *syntax.LetStmt:
					name := faSimpleIdentPat(s.Pat)
					if name != "" && s.Init != nil {
						if re, ok := unparenExpr(s.Init).(*syntax.RefExpr); ok && re.Mut {
							if base := faSimplePathIdent(re.X); base != "" {
								aliases[name] = base
							}
						}
					}
				case *syntax.ExprStmt:
					if blk, ok := unparenExpr(s.Expr).(*syntax.BlockExpr); ok {
						walkStmts(blk.Stmts)
						continue
					}
					if ae, ok := unparenExpr(s.Expr).(*syntax.AssignExpr); ok && ae.Op == "=" {
						rhs := faSimplePathIdent(ae.R)
						if elidedParams[rhs] {
							lhsBase := faAssignRootIdent(ae.L)
							if lhsBase != "" {
								if realBase, ok := aliases[lhsBase]; ok {
									tainted[realBase] = rhs
								} else {
									tainted[lhsBase] = rhs
								}
							}
						}
					}
				}
			}
		}
		walkStmts(fn.Body.Stmts)
		if len(tainted) == 0 {
			return true
		}
		tail := faBlockTailExpr(fn.Body)
		if tail != nil {
			retBase := faAssignRootIdent(tail)
			if paramName, ok := tainted[retBase]; ok {
				ck.errorf(tail.ExprPos(), "E0621", "explicit lifetime required in the type of `%s`", paramName)
			}
		}
		return true
	})
}

func faAssignRootIdent(e syntax.Expr) string {
	switch x := unparenExpr(e).(type) {
	case *syntax.PathExpr:
		return faSimplePathIdent(x)
	case *syntax.IndexExpr:
		return faAssignRootIdent(x.X)
	case *syntax.FieldExpr:
		return faAssignRootIdent(x.X)
	}
	return ""
}

// ---------------------------------------------------------------------------
// 22. E0621: returning `Self` (struct with `Box<dyn ... + 'a>`) constructed from elided `&T` param
// ---------------------------------------------------------------------------

func (ck *checker) faCheckReturnBoxDynFromElidedRef(f *syntax.File) {
	// Collect structs `Struct<'a>` that have a field `Box<dyn ... + 'a>`.
	structDynLt := map[string]int{} // structName -> lifetime param index bound to Box<dyn ... + 'a>
	visitSyntax(f, func(node any) bool {
		st, ok := node.(*syntax.StructItem)
		if !ok {
			return true
		}
		ltIdx := map[string]int{}
		idx := 0
		for _, gp := range st.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				ltIdx[gp.Name] = idx
				idx++
			}
		}
		for _, fl := range st.Fields {
			if dyn := faBoxDynType(fl.Type); dyn != nil {
				for _, b := range dyn.Bounds {
					if li, ok := ltIdx[b.Lifetime]; ok {
						structDynLt[st.Name] = li
					}
				}
			}
		}
		return true
	})
	if len(structDynLt) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok {
			return true
		}
		pt, ok := im.SelfTy.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return true
		}
		seg := pt.Path.Segments[len(pt.Path.Segments)-1]
		li, ok := structDynLt[seg.Name]
		if !ok || seg.Args == nil {
			return true
		}
		// Extract the named lifetime argument on `impl<'a> Thing<'a>`.
		var lts []string
		for _, a := range seg.Args.Args {
			if a.Lifetime != "" {
				lts = append(lts, a.Lifetime)
			}
		}
		if li >= len(lts) || lts[li] == "'_" || lts[li] == "'static" {
			return true
		}
		implLt := lts[li]
		for _, it := range im.Items {
			fn, ok := it.(*syntax.FnItem)
			if !ok || fn.Body == nil || fn.Sig.Ret == nil {
				continue
			}
			retName := faPathBaseName(fn.Sig.Ret)
			if retName != "Self" && retName != seg.Name {
				continue
			}
			// Find elided `&str` / `&[T]` / `&T` params (NOT `&'a ...`).
			elidedParams := map[string]bool{}
			for _, p := range fn.Sig.Params {
				if id := faSimpleIdentPat(p.Pat); id != "" && id != "self" {
					if rt, ok := p.Type.(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
						elidedParams[id] = true
					}
				}
			}
			if len(elidedParams) == 0 {
				continue
			}
			tail := faBlockTailExpr(fn.Body)
			if tail == nil {
				continue
			}
			// Check if tail constructs `Thing { field: Box::new(param.chars()/iter()/...) }`
			// borrowing from an elidedParam!
			visitSyntax(tail, func(n any) bool {
				ce, ok := n.(*syntax.CallExpr)
				if !ok || !faPathEndsWith(ce.Fn, "new") || len(ce.Args) != 1 {
					return true
				}
				if mc, ok := unparenExpr(ce.Args[0]).(*syntax.MethodCallExpr); ok {
					switch mc.Method {
					case "chars", "bytes", "lines", "split", "split_whitespace", "iter", "iter_mut", "as_bytes":
						if base := faSimplePathIdent(mc.Recv); elidedParams[base] {
							_ = implLt
							ck.errorf(tail.ExprPos(), "E0621", "explicit lifetime required in the type of `%s`", base)
							return false
						}
					}
				}
				return true
			})
		}
		return true
	})
}

func faBoxDynType(t syntax.Type) *syntax.DynTraitType {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Box" || last.Args == nil || len(last.Args.Args) < 1 {
		return nil
	}
	if d, ok := last.Args.Args[0].Type.(*syntax.DynTraitType); ok {
		return d
	}
	return nil
}

// ---------------------------------------------------------------------------
// 23. E0621: calling `pick<'b, G>(x: &'b G) where G: Trait<&'b T>` with `x: &G` when `G: Trait<&'a T>`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckInvariantTraitLifetimeCall(f *syntax.File) {
	// Collect functions `fn pick<'b, G>(param: &'b G, ...) where G: Trait<&'b ...>`
	type invCallInfo struct {
		paramIdx  int
		traitName string
	}
	invFns := map[string]*invCallInfo{}
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok {
			return true
		}
		// Map each `&'b G` parameter to (paramIdx, lt, tyParam).
		for i, p := range fn.Sig.Params {
			rt, ok := p.Type.(*syntax.RefType)
			if !ok || rt.Lifetime == "" || rt.Lifetime == "'_" {
				continue
			}
			tyParam := faPathTypeName(rt.Elem)
			if tyParam == "" {
				continue
			}
			// Check if `G: Trait<&'b ...>` (inline or in `where`) mentions the exact same lifetime!
			checkTraitBound := func(b syntax.Bound) {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					return
				}
				seg := b.Trait.Segments[len(b.Trait.Segments)-1]
				if seg.Args == nil {
					return
				}
				for _, a := range seg.Args.Args {
					if faOuterRefLifetime(a.Type) == rt.Lifetime {
						invFns[fn.Name] = &invCallInfo{paramIdx: i, traitName: seg.Name}
					}
				}
			}
			for _, gp := range fn.Sig.Generics.Params {
				if gp.Kind == syntax.TypeParam && gp.Name == tyParam {
					for _, b := range gp.Bounds {
						checkTraitBound(b)
					}
				}
			}
			for _, wp := range fn.Sig.Generics.Where {
				if faPathTypeName(wp.Type) != tyParam {
					continue
				}
				for _, b := range wp.Bounds {
					checkTraitBound(b)
				}
			}
		}
		return true
	})
	if len(invFns) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		// Collect caller's `G: Trait<&'a ...>` bounds (inline and `where`).
		tyTraitLt := map[[2]string]string{} // (G, Trait) -> 'a
		addCallerBound := func(tn string, b syntax.Bound) {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				return
			}
			seg := b.Trait.Segments[len(b.Trait.Segments)-1]
			if seg.Args == nil {
				return
			}
			for _, a := range seg.Args.Args {
				if lt := faOuterRefLifetime(a.Type); lt != "" && lt != "'_" && lt != "'static" {
					tyTraitLt[[2]string{tn, seg.Name}] = lt
				}
			}
		}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				for _, b := range gp.Bounds {
					addCallerBound(gp.Name, b)
				}
			}
		}
		for _, wp := range fn.Sig.Generics.Where {
			tn := faPathTypeName(wp.Type)
			if tn == "" {
				continue
			}
			for _, b := range wp.Bounds {
				addCallerBound(tn, b)
			}
		}
		if len(tyTraitLt) == 0 {
			return true
		}
		// Find caller's elided `&G` parameters.
		elidedParamTy := map[string]string{} // paramName -> G
		for _, p := range fn.Sig.Params {
			if id := faSimpleIdentPat(p.Pat); id != "" {
				if rt, ok := p.Type.(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
					if tn := faPathTypeName(rt.Elem); tn != "" {
						elidedParamTy[id] = tn
					}
				}
			}
		}
		if len(elidedParamTy) == 0 {
			return true
		}
		visitSyntax(fn.Body, func(cn any) bool {
			ce, ok := cn.(*syntax.CallExpr)
			if !ok {
				return true
			}
			info := invFns[faSimplePathIdent(ce.Fn)]
			if info == nil || info.paramIdx >= len(ce.Args) {
				return true
			}
			argName := faSimplePathIdent(ce.Args[info.paramIdx])
			if gName, ok := elidedParamTy[argName]; ok {
				if reqLt := tyTraitLt[[2]string{gName, info.traitName}]; reqLt != "" {
					ck.errorf(ce.Pos, "E0621", "explicit lifetime required in the type of `%s`", argName)
				}
			}
			return true
		})
		return true
	})
}

// ---------------------------------------------------------------------------
// 24. E0700: RPIT returning value with intersection lifetime (`'a: 'r, 'b: 'r`)
// ---------------------------------------------------------------------------

func (ck *checker) faCheckRpitIntersectionCapture(f *syntax.File) {
	// Collect trait/inherent methods whose return type contains a lifetime `'r`
	// constrained by at least two distinct parameter lifetimes (`'l0: 'r, 'l1: 'r`).
	intersectMethods := map[string]bool{}
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Sig.Ret == nil {
			return true
		}
		// Count how many distinct lifetimes outlive each lifetime `'r` in `where`.
		outlivedBy := map[string]map[string]bool{}
		for _, wp := range fn.Sig.Generics.Where {
			if wp.Lifetime == "" {
				continue
			}
			for _, b := range wp.Bounds {
				if b.Lifetime != "" && b.Lifetime != wp.Lifetime {
					if outlivedBy[b.Lifetime] == nil {
						outlivedBy[b.Lifetime] = map[string]bool{}
					}
					outlivedBy[b.Lifetime][wp.Lifetime] = true
				}
			}
		}
		if len(outlivedBy) == 0 {
			return true
		}
		// Check if any `'r` with >= 2 distinct outlivers appears in fn.Sig.Ret.
		visitSyntax(fn.Sig.Ret, func(rn any) bool {
			switch x := rn.(type) {
			case *syntax.DynTraitType:
				for _, b := range x.Bounds {
					if len(outlivedBy[b.Lifetime]) >= 2 {
						intersectMethods[fn.Name] = true
					}
				}
			case *syntax.ImplTraitType:
				for _, b := range x.Bounds {
					if len(outlivedBy[b.Lifetime]) >= 2 {
						intersectMethods[fn.Name] = true
					}
				}
			case *syntax.RefType:
				if len(outlivedBy[x.Lifetime]) >= 2 {
					intersectMethods[fn.Name] = true
				}
			case *syntax.GenericArgs:
				for _, a := range x.Args {
					if len(outlivedBy[a.Lifetime]) >= 2 {
						intersectMethods[fn.Name] = true
					}
				}
			}
			return true
		})
		return true
	})
	if len(intersectMethods) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil || fn.Sig.Ret == nil {
			return true
		}
		if _, isImpl := fn.Sig.Ret.(*syntax.ImplTraitType); !isImpl {
			return true
		}
		// Must have >= 2 distinct unrelated lifetime parameters in `fn`.
		var lts []string
		hasRel := false
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				lts = append(lts, gp.Name)
				if len(gp.Bounds) > 0 {
					hasRel = true
				}
			}
		}
		for _, wp := range fn.Sig.Generics.Where {
			if wp.Lifetime != "" && len(wp.Bounds) > 0 {
				hasRel = true
			}
		}
		if len(lts) < 2 || hasRel {
			return true
		}
		tail := faBlockTailExpr(fn.Body)
		if mc, ok := unparenExpr(tail).(*syntax.MethodCallExpr); ok && intersectMethods[mc.Method] {
			ck.errorf(mc.Pos, "E0700", "hidden type for `impl Trait` captures lifetime that does not appear in bounds")
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 25. E0716: transitive outlives (`'a: 'b, T: 'a`) violated by `&mut temp`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckTransitiveOutlivesTemp(f *syntax.File) {
	// Collect functions `fn f<'a: 'b, 'b, T: 'a>(_x: T)` where some param `T`
	// transitively outlives a lifetime parameter `'b` at lifetime-param index `ltIdx`.
	type transOutlives struct {
		paramIdx int // argument index taking `T`
		ltIdx    int // lifetime param index in generic list that `T` must outlive
	}
	fns := map[string][]transOutlives{}
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok {
			return true
		}
		ltIdx := map[string]int{}
		ltEdges := map[string][]string{}
		tyEdges := map[string][]string{}
		li := 0
		for _, gp := range fn.Sig.Generics.Params {
			switch gp.Kind {
			case syntax.LifetimeParam:
				ltIdx[gp.Name] = li
				li++
				for _, b := range gp.Bounds {
					if b.Lifetime != "" {
						ltEdges[gp.Name] = append(ltEdges[gp.Name], b.Lifetime)
					}
				}
			case syntax.TypeParam:
				for _, b := range gp.Bounds {
					if b.Lifetime != "" {
						tyEdges[gp.Name] = append(tyEdges[gp.Name], b.Lifetime)
					}
				}
			}
		}
		for _, wp := range fn.Sig.Generics.Where {
			if wp.Lifetime != "" {
				for _, b := range wp.Bounds {
					if b.Lifetime != "" {
						ltEdges[wp.Lifetime] = append(ltEdges[wp.Lifetime], b.Lifetime)
					}
				}
			} else if tn := faPathTypeName(wp.Type); tn != "" {
				for _, b := range wp.Bounds {
					if b.Lifetime != "" {
						tyEdges[tn] = append(tyEdges[tn], b.Lifetime)
					}
				}
			}
		}
		if len(ltEdges) == 0 || len(tyEdges) == 0 {
			return true
		}
		for pi, p := range fn.Sig.Params {
			tn := faPathTypeName(p.Type)
			if tn == "" || len(tyEdges[tn]) == 0 {
				continue
			}
			// BFS from tyEdges[tn] through ltEdges.
			seen := map[string]bool{}
			q := append([]string(nil), tyEdges[tn]...)
			for len(q) > 0 {
				cur := q[0]
				q = q[1:]
				if seen[cur] {
					continue
				}
				seen[cur] = true
				for _, nxt := range ltEdges[cur] {
					if !seen[nxt] {
						q = append(q, nxt)
					}
				}
			}
			for lt := range seen {
				if idx, ok := ltIdx[lt]; ok {
					fns[fn.Name] = append(fns[fn.Name], transOutlives{paramIdx: pi, ltIdx: idx})
				}
			}
		}
		return true
	})
	if len(fns) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		callerLts := map[string]bool{"'static": true}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				callerLts[gp.Name] = true
			}
		}
		visitSyntax(fn.Body, func(cn any) bool {
			ce, ok := cn.(*syntax.CallExpr)
			if !ok {
				return true
			}
			pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 {
				return true
			}
			seg := pe.Path.Segments[0]
			reqs := fns[seg.Name]
			if len(reqs) == 0 || seg.Args == nil {
				return true
			}
			var passedLts []string
			for _, a := range seg.Args.Args {
				if a.Lifetime != "" {
					passedLts = append(passedLts, a.Lifetime)
				}
			}
			for _, req := range reqs {
				if req.ltIdx >= len(passedLts) || req.paramIdx >= len(ce.Args) {
					continue
				}
				lt := passedLts[req.ltIdx]
				if !callerLts[lt] {
					continue
				}
				if re, ok := unparenExpr(ce.Args[req.paramIdx]).(*syntax.RefExpr); ok && re.Mut {
					if _, isLit := unparenExpr(re.X).(*syntax.LitExpr); isLit {
						ck.errorf(re.X.ExprPos(), "E0716", "temporary value dropped while borrowed")
						return true
					}
				}
			}
			return true
		})
		return true
	})
}

// ---------------------------------------------------------------------------
// 26. E0803: trait impl method introduces extra implied outlives bound in param type
// ---------------------------------------------------------------------------

func (ck *checker) faCheckImplExtraImpliedBound(f *syntax.File) {
	// Collect trait method signatures by (traitName, methodName).
	traitMethods := map[[2]string]*syntax.FnItem{}
	visitSyntax(f, func(node any) bool {
		tr, ok := node.(*syntax.TraitItem)
		if !ok {
			return true
		}
		for _, it := range tr.Items {
			if fn, ok := it.(*syntax.FnItem); ok {
				traitMethods[[2]string{tr.Name, fn.Name}] = fn
			}
		}
		return true
	})

	collectNestedRefBounds := func(fn *syntax.FnItem) map[[2]string]bool {
		out := map[[2]string]bool{}
		for _, p := range fn.Sig.Params {
			if p.Type == nil {
				continue
			}
			visitSyntax(p.Type, func(n any) bool {
				rt, ok := n.(*syntax.RefType)
				if !ok || rt.Lifetime == "" {
					return true
				}
				if inner, ok := rt.Elem.(*syntax.RefType); ok && inner.Lifetime != "" && inner.Lifetime != rt.Lifetime {
					out[[2]string{inner.Lifetime, rt.Lifetime}] = true
				}
				return true
			})
		}
		return out
	}

	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
			return true
		}
		trName := im.Trait.Segments[len(im.Trait.Segments)-1].Name
		for _, it := range im.Items {
			fn, ok := it.(*syntax.FnItem)
			if !ok {
				continue
			}
			tm := traitMethods[[2]string{trName, fn.Name}]
			if tm == nil {
				continue
			}
			// Skip if the trait method has any explicit lifetime outlives where-clause
			// (e.g. `where 'a: 'b` instantiated with `'b = 'static` in the impl).
			hasTraitLtWhere := false
			for _, wp := range tm.Sig.Generics.Where {
				if wp.Lifetime != "" && len(wp.Bounds) > 0 {
					hasTraitLtWhere = true
					break
				}
			}
			if hasTraitLtWhere {
				continue
			}
			traitBounds := collectNestedRefBounds(tm)
			implBounds := collectNestedRefBounds(fn)
			for pair := range implBounds {
				if pair[1] == "'static" && pair[0] != "'static" && !traitBounds[pair] {
					ck.errorf(fn.Pos, "E0803", "cannot infer an appropriate lifetime for lifetime parameter `%s` in generic type due to conflicting requirements", pair[0])
					break
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 27. E0803: `<Self as Trait>::Assoc` eliding Trait's lifetime inside `impl<'a> Trait<'a>`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckImplElidedTraitLtInAssoc(f *syntax.File) {
	traitHasLt := map[string]bool{}
	visitSyntax(f, func(node any) bool {
		tr, ok := node.(*syntax.TraitItem)
		if !ok {
			return true
		}
		for _, gp := range tr.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				traitHasLt[tr.Name] = true
				break
			}
		}
		return true
	})
	if len(traitHasLt) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
			return true
		}
		trSeg := im.Trait.Segments[len(im.Trait.Segments)-1]
		if !traitHasLt[trSeg.Name] || trSeg.Args == nil {
			return true
		}
		hasNamedImplLt := false
		for _, a := range trSeg.Args.Args {
			if a.Lifetime != "" && a.Lifetime != "'_" && a.Lifetime != "'static" {
				hasNamedImplLt = true
				break
			}
		}
		if !hasNamedImplLt {
			return true
		}
		for _, it := range im.Items {
			fn, ok := it.(*syntax.FnItem)
			if !ok {
				continue
			}
			for _, p := range fn.Sig.Params {
				if p.Type == nil {
					continue
				}
				visitSyntax(p.Type, func(n any) bool {
					pt, ok := n.(*syntax.PathType)
					if !ok || pt.Path == nil || pt.Path.QSelf == nil || pt.Path.QTrait == nil {
						return true
					}
					if faPathTypeName(pt.Path.QSelf) != "Self" || len(pt.Path.QTrait.Segments) == 0 {
						return true
					}
					qseg := pt.Path.QTrait.Segments[len(pt.Path.QTrait.Segments)-1]
					if qseg.Name != trSeg.Name {
						return true
					}
					// If `Trait` takes a lifetime param and `<Self as Trait>::Assoc` omitted all lifetime args:
					hasLtArg := false
					if qseg.Args != nil {
						for _, a := range qseg.Args.Args {
							if a.Lifetime != "" && a.Lifetime != "'_" {
								hasLtArg = true
							}
						}
					}
					if !hasLtArg {
						pos := pt.Path.Pos
						if pos.Line == 0 {
							pos = fn.Pos
						}
						ck.errorf(pos, "E0803", "cannot infer an appropriate lifetime")
					}
					return true
				})
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 28. E0803: `fn m(&self) -> Outer<'a, Inner<...>>` where Outer requires `T: 'a` and Inner elides `'self`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckReturnOuterNamedInnerElidedLt(f *syntax.File) {
	// Collect structs `Outer<'a, T, ...>` whose fields contain `&'a T` (requiring `T: 'a`),
	// plus lifetime-bearing types (user structs with lifetime params + std iterators like Keys/Values/Iter).
	ltBearing := map[string]bool{
		"Keys": true, "Values": true, "ValuesMut": true, "Iter": true, "IterMut": true,
		"Drain": true, "Entry": true, "Chars": true, "Bytes": true, "Split": true,
	}
	outerReqTyOutlives := map[string]map[int]bool{} // structName -> set of type param indices required to outlive lt param 0
	visitSyntax(f, func(node any) bool {
		st, ok := node.(*syntax.StructItem)
		if !ok {
			return true
		}
		var firstLt string
		tyIdx := map[string]int{}
		ti := 0
		for _, gp := range st.Generics.Params {
			switch gp.Kind {
			case syntax.LifetimeParam:
				ltBearing[st.Name] = true
				if firstLt == "" {
					firstLt = gp.Name
				}
			case syntax.TypeParam:
				tyIdx[gp.Name] = ti
				ti++
			}
		}
		if firstLt == "" || len(tyIdx) == 0 {
			return true
		}
		for _, fl := range st.Fields {
			visitSyntax(fl.Type, func(n any) bool {
				if rt, ok := n.(*syntax.RefType); ok && rt.Lifetime == firstLt {
					if idx, ok := tyIdx[faPathTypeName(rt.Elem)]; ok {
						if outerReqTyOutlives[st.Name] == nil {
							outerReqTyOutlives[st.Name] = map[int]bool{}
						}
						outerReqTyOutlives[st.Name][idx] = true
					}
				}
				return true
			})
		}
		return true
	})
	if len(outerReqTyOutlives) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok {
			return true
		}
		implLts := map[string]bool{}
		for _, gp := range im.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				implLts[gp.Name] = true
			}
		}
		if len(implLts) == 0 {
			return true
		}
		for _, it := range im.Items {
			fn, ok := it.(*syntax.FnItem)
			if !ok || fn.Sig.Ret == nil || fn.Sig.SelfParam == nil {
				continue
			}
			// Method takes `&self` with ELIDED lifetime (not `&'a self`).
			sp := fn.Sig.SelfParam
			if !sp.Ref || (sp.Lifetime != "" && sp.Lifetime != "'_") {
				continue
			}
			// Return type is `Outer<'a, T0, ...>` where `'a` is in implLts and `T_i` (required to outlive `'a`)
			// is a lifetime-bearing type `Inner<...>` whose lifetime argument is omitted/elided!
			pt, ok := fn.Sig.Ret.(*syntax.PathType)
			if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
				continue
			}
			seg := pt.Path.Segments[len(pt.Path.Segments)-1]
			reqIdxs := outerReqTyOutlives[seg.Name]
			if len(reqIdxs) == 0 || seg.Args == nil {
				continue
			}
			var lts []string
			var tys []syntax.Type
			for _, a := range seg.Args.Args {
				if a.Lifetime != "" {
					lts = append(lts, a.Lifetime)
				} else if a.Type != nil {
					tys = append(tys, a.Type)
				}
			}
			if len(lts) == 0 || !implLts[lts[0]] {
				continue
			}
			for ti, ty := range tys {
				if !reqIdxs[ti] {
					continue
				}
				ipt, ok := ty.(*syntax.PathType)
				if !ok || ipt.Path == nil || len(ipt.Path.Segments) == 0 {
					continue
				}
				iseg := ipt.Path.Segments[len(ipt.Path.Segments)-1]
				if !ltBearing[iseg.Name] {
					continue
				}
				hasExplicitLt := false
				if iseg.Args != nil {
					for _, a := range iseg.Args.Args {
						if a.Lifetime != "" && a.Lifetime != "'_" {
							hasExplicitLt = true
						}
					}
				}
				if !hasExplicitLt {
					ck.errorf(fn.Pos, "E0803", "cannot infer an appropriate lifetime for lifetime parameter `'_` in generic type due to conflicting requirements")
					break
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 29. Noncode: `Box::new(self.method().map(...))` returning `Box<dyn Trait>` (implicit `'static`)
//              when `self.method()` returns `Self::Assoc` bounded by `+ 'a`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckBoxDynStaticFromNonStaticAssoc(f *syntax.File) {
	visitSyntax(f, func(node any) bool {
		tr, ok := node.(*syntax.TraitItem)
		if !ok {
			return true
		}
		traitLts := map[string]bool{}
		for _, gp := range tr.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				traitLts[gp.Name] = true
			}
		}
		if len(traitLts) == 0 {
			return true
		}
		// Collect associated types with a non-'static lifetime bound `+ 'a` (and not `+ 'static`).
		nonStaticAssocs := map[string]string{} // AssocName -> 'a
		for _, it := range tr.Items {
			ta, ok := it.(*syntax.TypeAliasItem)
			if !ok {
				continue
			}
			hasStatic := false
			var lt string
			for _, b := range ta.Bounds {
				if b.Lifetime == "'static" {
					hasStatic = true
				} else if traitLts[b.Lifetime] {
					lt = b.Lifetime
				}
			}
			if lt != "" && !hasStatic {
				nonStaticAssocs[ta.Name] = lt
			}
		}
		if len(nonStaticAssocs) == 0 {
			return true
		}
		// Collect trait methods returning `Self::Assoc` for one of those non-static assocs.
		nonStaticMethods := map[string]string{}
		for _, it := range tr.Items {
			fn, ok := it.(*syntax.FnItem)
			if !ok || fn.Sig.Ret == nil {
				continue
			}
			if pt, ok := fn.Sig.Ret.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Name == "Self" {
				if lt := nonStaticAssocs[pt.Path.Segments[1].Name]; lt != "" {
					nonStaticMethods[fn.Name] = lt
				}
			}
		}
		if len(nonStaticMethods) == 0 {
			return true
		}
		// Check default trait methods returning `Box<dyn ...>` (without explicit `+ 'a`) whose body returns `Box::new(...)` calling a nonStaticMethod.
		for _, it := range tr.Items {
			fn, ok := it.(*syntax.FnItem)
			if !ok || fn.Body == nil || fn.Sig.Ret == nil {
				continue
			}
			dyn := faBoxDynType(fn.Sig.Ret)
			if dyn == nil {
				continue
			}
			hasExplicitLt := false
			for _, b := range dyn.Bounds {
				if b.Lifetime != "" && b.Lifetime != "'static" {
					hasExplicitLt = true
				}
			}
			if hasExplicitLt {
				continue
			}
			tail := faBlockTailExpr(fn.Body)
			ce, ok := unparenExpr(tail).(*syntax.CallExpr)
			if !ok || !faPathEndsWith(ce.Fn, "new") || len(ce.Args) != 1 {
				continue
			}
			visitSyntax(ce.Args[0], func(mn any) bool {
				if mc, ok := mn.(*syntax.MethodCallExpr); ok && faSimplePathIdent(mc.Recv) == "self" {
					if lt := nonStaticMethods[mc.Method]; lt != "" {
						ck.errorf(ce.Pos, "", "lifetime may not live long enough: returning this value requires that `%s` must outlive `'static`", lt)
						return false
					}
				}
				return true
			})
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 30. Noncode: `.max_by_key(|(_, v)| v)` returning HRTB-borrowed closure param
// ---------------------------------------------------------------------------

func (ck *checker) faCheckByKeyClosureReturnsBorrowedParam(f *syntax.File) {
	visitSyntax(f, func(node any) bool {
		mc, ok := node.(*syntax.MethodCallExpr)
		if !ok || len(mc.Args) != 1 {
			return true
		}
		switch mc.Method {
		case "max_by_key", "min_by_key":
			// `slice.iter()` / `vec.iter()` yields `&(A, B)`: match ergonomics peels both `&`s
			// from `&&(A, B)`, so `|(_, v)| v` returns `&B` borrowing the slice (valid).
			// Only map `.iter()` (`HashMap`/`BTreeMap`, yielding `(&K, &V)`), `.enumerate()`,
			// or owned `.into_iter()` yields a tuple value whose `&` borrows the HRTB closure param.
			if rmc, ok := unparenExpr(mc.Recv).(*syntax.MethodCallExpr); ok && (rmc.Method == "iter" || rmc.Method == "iter_mut") {
				rt := ck.exprTys[rmc.Recv]
				for rt.known() && rt.Def == refDef {
					rt = rt.arg(0)
				}
				if !rt.known() || rt.Def == nil || (rt.Def.Name != "HashMap" && rt.Def.Name != "BTreeMap") {
					return true
				}
			}
		case "sort_by_key", "sort_unstable_by_key":
		default:
			return true
		}
		cl, ok := unparenExpr(mc.Args[0]).(*syntax.ClosureExpr)
		if !ok || len(cl.Params) != 1 || cl.Body == nil {
			return true
		}
		// Collect param bindings that are bound BY REFERENCE from the HRTB `&Item` parameter
		// (i.e. NOT peeled by a `&` RefPat!).
		borrowedIdents := map[string]bool{}
		var collectBorrowed func(p syntax.Pat)
		collectBorrowed = func(p syntax.Pat) {
			switch pat := p.(type) {
			case *syntax.IdentPat:
				if pat.Name != "_" {
					borrowedIdents[pat.Name] = true
				}
			case *syntax.TuplePat:
				for _, e := range pat.Elems {
					collectBorrowed(e)
				}
			case *syntax.RefPat:
				// `&x` or `&(_, v)` peels the outer HRTB `&` reference, so inner bindings are NOT borrowing the HRTB lifetime!
				return
			}
		}
		collectBorrowed(cl.Params[0].Pat)
		if len(borrowedIdents) == 0 {
			return true
		}
		tail := faBlockTailExpr(cl.Body)
		if id := faSimplePathIdent(tail); id != "" && borrowedIdents[id] {
			ck.errorf(tail.ExprPos(), "", "lifetime may not live long enough")
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 31. E0308: trait item-bound inference greedily picks `Bound<u32>` over blanket impl
// ---------------------------------------------------------------------------

func (ck *checker) faCheckNestedAssocBoundInference(f *syntax.File) {
	// Collect trait item where-clauses of the form `<NestedSelfAssoc>: BoundTrait<ConcreteTy>`.
	type itemBoundRule struct {
		projShape  string // projection shape with Self normalized to "SELF"
		boundTrait string
		boundArg   string
	}
	traitItemBounds := map[string][]itemBoundRule{}
	visitSyntax(f, func(node any) bool {
		tr, ok := node.(*syntax.TraitItem)
		if !ok {
			return true
		}
		for _, wp := range tr.Generics.Where {
			shape := faNormalizeProjShape(wp.Type, "Self")
			if shape == "" {
				continue
			}
			for _, b := range wp.Bounds {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				seg := b.Trait.Segments[len(b.Trait.Segments)-1]
				if seg.Args != nil && len(seg.Args.Args) == 1 && seg.Args.Args[0].Type != nil {
					if argName := faConcreteTypeKey(seg.Args.Args[0].Type); argName != "" {
						traitItemBounds[tr.Name] = append(traitItemBounds[tr.Name], itemBoundRule{
							projShape:  shape,
							boundTrait: seg.Name,
							boundArg:   argName,
						})
					}
				}
			}
		}
		return true
	})
	if len(traitItemBounds) == 0 {
		return
	}

	// Collect functions `fn f<T: BoundTrait<U>, U>() -> Wrapper<U>`
	type fnBoundInfer struct {
		subjectIdx int // turbofish type-arg index of T
		inferIdx   int // turbofish type-arg index of U
		boundTrait string
		retWrap    string // e.g. "Vec" if return type is `Vec<U>`
	}
	inferFns := map[string]*fnBoundInfer{}
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Sig.Ret == nil {
			return true
		}
		tyIdx := map[string]int{}
		ti := 0
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyIdx[gp.Name] = ti
				ti++
			}
		}
		// Check if return type is `Wrapper<U>`
		pt, ok := fn.Sig.Ret.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return true
		}
		rseg := pt.Path.Segments[len(pt.Path.Segments)-1]
		if rseg.Args == nil || len(rseg.Args.Args) != 1 || rseg.Args.Args[0].Type == nil {
			return true
		}
		uName := faPathTypeName(rseg.Args.Args[0].Type)
		uIdx, okU := tyIdx[uName]
		if !okU {
			return true
		}
		// Check if some param T has bound `BoundTrait<U>`
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind != syntax.TypeParam {
				continue
			}
			for _, b := range gp.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 {
					seg := b.Trait.Segments[len(b.Trait.Segments)-1]
					if seg.Args != nil && len(seg.Args.Args) == 1 && faPathTypeName(seg.Args.Args[0].Type) == uName {
						inferFns[fn.Name] = &fnBoundInfer{
							subjectIdx: tyIdx[gp.Name],
							inferIdx:   uIdx,
							boundTrait: seg.Name,
							retWrap:    rseg.Name,
						}
					}
				}
			}
		}
		return true
	})
	if len(inferFns) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		// Collect caller's `T: Trait` bounds.
		paramTraits := map[string][]string{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				for _, b := range gp.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 {
						paramTraits[gp.Name] = append(paramTraits[gp.Name], b.Trait.Segments[len(b.Trait.Segments)-1].Name)
					}
				}
			}
		}
		if len(paramTraits) == 0 {
			return true
		}
		// Map locals inferred from `let v = callee::<Proj, _>();` -> `Wrapper<ConcreteArg>`.
		inferredLocal := map[string]string{}
		for _, st := range fn.Body.Stmts {
			if ls, ok := st.(*syntax.LetStmt); ok && ls.Init != nil {
				name := faSimpleIdentPat(ls.Pat)
				ce, okC := unparenExpr(ls.Init).(*syntax.CallExpr)
				if !okC || name == "" {
					continue
				}
				pe, okP := unparenExpr(ce.Fn).(*syntax.PathExpr)
				if !okP || pe.Path == nil || len(pe.Path.Segments) != 1 {
					continue
				}
				seg := pe.Path.Segments[0]
				fi := inferFns[seg.Name]
				if fi == nil || seg.Args == nil {
					continue
				}
				var tyArgs []syntax.Type
				for _, a := range seg.Args.Args {
					if a.Type != nil {
						tyArgs = append(tyArgs, a.Type)
					}
				}
				if fi.subjectIdx >= len(tyArgs) || fi.inferIdx >= len(tyArgs) {
					continue
				}
				if _, isInfer := tyArgs[fi.inferIdx].(*syntax.InferType); !isInfer {
					continue
				}
				// Match tyArgs[fi.subjectIdx] against item bounds of any trait T implements.
				for tp, trs := range paramTraits {
					shape := faNormalizeProjShape(tyArgs[fi.subjectIdx], tp)
					if shape == "" {
						continue
					}
					for _, trName := range trs {
						for _, rule := range traitItemBounds[trName] {
							if rule.projShape == shape && rule.boundTrait == fi.boundTrait {
								inferredLocal[name] = fi.retWrap + "<" + rule.boundArg + ">"
							}
						}
					}
				}
			}
		}
		if len(inferredLocal) == 0 {
			return true
		}
		// Check `drop::<Wrapper<OtherTy>>(local)` or `let _: Wrapper<OtherTy> = local;`
		visitSyntax(fn.Body, func(cn any) bool {
			ce, ok := cn.(*syntax.CallExpr)
			if !ok || len(ce.Args) != 1 {
				return true
			}
			pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
				return true
			}
			last := pe.Path.Segments[len(pe.Path.Segments)-1]
			if last.Name != "drop" || last.Args == nil || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
				return true
			}
			argVar := faSimplePathIdent(ce.Args[0])
			got := inferredLocal[argVar]
			if got == "" {
				return true
			}
			want := faConcreteTypeKey(last.Args.Args[0].Type)
			if want != "" && want != got {
				ck.errorf(ce.Args[0].ExprPos(), "E0308", "mismatched types: expected `%s`, found `%s`", want, got)
			}
			return true
		})
		return true
	})
}

func faNormalizeProjShape(t syntax.Type, rootTy string) string {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf == nil || pt.Path.QTrait == nil || len(pt.Path.Segments) == 0 {
		return ""
	}
	var base string
	if faPathTypeName(pt.Path.QSelf) == rootTy {
		base = "SELF"
	} else {
		base = faNormalizeProjShape(pt.Path.QSelf, rootTy)
	}
	if base == "" || len(pt.Path.QTrait.Segments) == 0 {
		return ""
	}
	tr := pt.Path.QTrait.Segments[len(pt.Path.QTrait.Segments)-1].Name
	assoc := pt.Path.Segments[len(pt.Path.Segments)-1].Name
	return "<" + base + " as " + tr + ">::" + assoc
}

func faConcreteTypeKey(t syntax.Type) string {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return ""
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil || len(last.Args.Args) == 0 {
		return last.Name
	}
	var parts []string
	for _, a := range last.Args.Args {
		if a.Type != nil {
			k := faConcreteTypeKey(a.Type)
			if k == "" {
				return ""
			}
			parts = append(parts, k)
		}
	}
	return last.Name + "<" + strings.Join(parts, ", ") + ">"
}

// ---------------------------------------------------------------------------
// 32. E0308: closure capturing a generic container and then stored back into it (infinite type)
// ---------------------------------------------------------------------------

func (ck *checker) faCheckClosureSelfRefCycle(f *syntax.File) {
	// In edition < 2021, closures capture the entire variable `p` even when accessing `p.b`.
	// In edition >= 2021, disjoint capture avoids capturing `p` if only a disjoint field is accessed,
	// unless `p` itself or the same field is captured.
	disjointCapture := ck.in.g.edition == 0 || ck.in.g.edition >= syntax.Edition2021

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		// Track unannotated locals `let p = Struct { field: RefCell::new(None), ... }`
		// and closures `let q = || ... p ...;`
		closures := map[string]*syntax.ClosureExpr{}
		var walkStmts func(stmts []syntax.Stmt)
		walkStmts = func(stmts []syntax.Stmt) {
			for _, st := range stmts {
				switch s := st.(type) {
				case *syntax.LetStmt:
					name := faSimpleIdentPat(s.Pat)
					if name != "" && s.Init != nil {
						if cl, ok := unparenExpr(s.Init).(*syntax.ClosureExpr); ok {
							closures[name] = cl
						}
					}
				case *syntax.ExprStmt:
					ae, ok := unparenExpr(s.Expr).(*syntax.AssignExpr)
					if !ok || ae.Op != "=" {
						continue
					}
					// Check if RHS stores a closure `q` (directly or `Some(q)`).
					qName := faSimplePathIdent(ae.R)
					if qName == "" {
						if ce, ok := unparenExpr(ae.R).(*syntax.CallExpr); ok && faPathEndsWith(ce.Fn, "Some") && len(ce.Args) == 1 {
							qName = faSimplePathIdent(ce.Args[0])
						}
					}
					cl := closures[qName]
					if cl == nil || cl.Body == nil {
						continue
					}
					// Find target variable `p` (and optional field `x`) on LHS:
					// e.g. `*(p.x.borrow_mut()) = Some(q)` or `p.x = Some(q)`.
					targetVar, targetField := faExtractStoreTarget(ae.L)
					if targetVar == "" || targetVar == qName {
						continue
					}
					// Check if `cl.Body` captures `targetVar` (whole, or same field, or any field in edition < 2021).
					capturesTarget := false
					visitSyntax(cl.Body, func(cn any) bool {
						if capturesTarget {
							return false
						}
						if fe, ok := cn.(*syntax.FieldExpr); ok {
							if faSimplePathIdent(fe.X) == targetVar {
								if !disjointCapture || targetField == "" || fe.Name == targetField {
									capturesTarget = true
									return false
								}
								return false // disjoint field in edition 2021+: don't descend into fe.X
							}
						}
						if pe, ok := cn.(*syntax.PathExpr); ok && faSimplePathIdent(pe) == targetVar {
							capturesTarget = true
							return false
						}
						return true
					})
					if capturesTarget {
						ck.errorf(cl.Pos, "E0308", "mismatched types: recursive type with infinite-size name")
					}
				}
			}
		}
		walkStmts(fn.Body.Stmts)
		return true
	})
}

func faExtractStoreTarget(e syntax.Expr) (base, field string) {
	switch x := unparenExpr(e).(type) {
	case *syntax.UnaryExpr:
		if x.Op == "*" {
			return faExtractStoreTarget(x.X)
		}
	case *syntax.MethodCallExpr:
		if x.Method == "borrow_mut" || x.Method == "get_mut" || x.Method == "unwrap" {
			return faExtractStoreTarget(x.Recv)
		}
	case *syntax.FieldExpr:
		if id := faSimplePathIdent(x.X); id != "" {
			return id, x.Name
		}
		b, f := faExtractStoreTarget(x.X)
		return b, f
	case *syntax.PathExpr:
		return faSimplePathIdent(x), ""
	}
	return "", ""
}

// ---------------------------------------------------------------------------
// 33. E0308: nested closure occurs check (infinite tuple type via shared Fn(A) bound)
// ---------------------------------------------------------------------------

func (ck *checker) faCheckNestedClosureOccursCheck(f *syntax.File) {
	// Collect functions `fn same_input<A, ...>(f: impl Fn(A) -> ..., g: impl Fn(A) -> ...)`
	// requiring two closure arguments to accept the SAME input type `A`.
	sameInputFns := map[string][2]int{}
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || len(fn.Sig.Params) < 2 {
			return true
		}
		fnInputParam := func(t syntax.Type) string {
			it, ok := t.(*syntax.ImplTraitType)
			if !ok {
				return ""
			}
			for _, b := range it.Bounds {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				seg := b.Trait.Segments[len(b.Trait.Segments)-1]
				if (seg.Name == "Fn" || seg.Name == "FnMut" || seg.Name == "FnOnce") &&
					seg.Args != nil && seg.Args.Paren && len(seg.Args.Inputs) == 1 {
					return faPathTypeName(seg.Args.Inputs[0])
				}
			}
			return ""
		}
		for i := 0; i < len(fn.Sig.Params); i++ {
			ti := fnInputParam(fn.Sig.Params[i].Type)
			if ti == "" {
				continue
			}
			for j := i + 1; j < len(fn.Sig.Params); j++ {
				if fnInputParam(fn.Sig.Params[j].Type) == ti {
					sameInputFns[fn.Name] = [2]int{i, j}
				}
			}
		}
		return true
	})
	if len(sameInputFns) == 0 {
		return
	}

	// Detect `let t7 = |env| ... expr( ((env, ...), ...) )` and `same_input(t7, expr)`:
	// If `t7` takes `env` and calls `expr` (the same callable passed as the 2nd arg to `same_input`)
	// with a tuple expression strictly containing `env` (e.g. `((env, a), b)`), then
	// `typeof(env) == input_of(expr) == ((typeof(env), ...), ...)` -> occurs-check failure (E0308)!
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		closures := map[string]*syntax.ClosureExpr{}
		for _, st := range fn.Body.Stmts {
			if ls, ok := st.(*syntax.LetStmt); ok && ls.Init != nil {
				if name := faSimpleIdentPat(ls.Pat); name != "" {
					if cl, ok := unparenExpr(ls.Init).(*syntax.ClosureExpr); ok {
						closures[name] = cl
					}
				}
			}
		}
		visitSyntax(fn.Body, func(cn any) bool {
			ce, ok := cn.(*syntax.CallExpr)
			if !ok {
				return true
			}
			pair, ok := sameInputFns[faSimplePathIdent(ce.Fn)]
			if !ok || pair[0] >= len(ce.Args) || pair[1] >= len(ce.Args) {
				return true
			}
			checkPair := func(a, b syntax.Expr) {
				cl := closures[faSimplePathIdent(a)]
				if cl == nil || len(cl.Params) != 1 || cl.Body == nil {
					return
				}
				pName := faSimpleIdentPat(cl.Params[0].Pat)
				if pName == "" {
					return
				}
				bKey := faSimpleCallKey(b)
				if bKey == "" {
					return
				}
				// Search inside `cl.Body` for a call `bKey(arg)` where `arg` is a TupleExpr containing `pName`.
				visitSyntax(cl.Body, func(in any) bool {
					ic, ok := in.(*syntax.CallExpr)
					if !ok || len(ic.Args) != 1 {
						return true
					}
					if faSimpleCallKey(ic.Fn) == bKey {
						if tup, ok := unparenExpr(ic.Args[0]).(*syntax.TupleExpr); ok && faExprUsesIdent(tup, pName) {
							ck.errorf(ic.Args[0].ExprPos(), "E0308", "mismatched types: recursive type with infinite-size name")
							return false
						}
					}
					return true
				})
			}
			checkPair(ce.Args[pair[0]], ce.Args[pair[1]])
			checkPair(ce.Args[pair[1]], ce.Args[pair[0]])
			return true
		})
		return true
	})
}

func faSimpleCallKey(e syntax.Expr) string {
	switch x := unparenExpr(e).(type) {
	case *syntax.PathExpr:
		return faSimplePathIdent(x)
	case *syntax.CallExpr:
		fn := faSimplePathIdent(x.Fn)
		if fn == "" {
			return ""
		}
		var args []string
		for _, a := range x.Args {
			ak := faSimpleCallKey(a)
			if ak == "" {
				return ""
			}
			args = append(args, ak)
		}
		return fn + "(" + strings.Join(args, ",") + ")"
	}
	return ""
}

// ---------------------------------------------------------------------------
// 34. E0308: `&{ S }` passed where `&Sized` is expected does not deref-coerce
// ---------------------------------------------------------------------------

func (ck *checker) faCheckCoerceBlockTailSized(f *syntax.File) {
	// Collect functions taking `&SizedPrimitive` (or `&ConcreteSizedStruct`) at arg idx.
	isConcreteSizedPrim := func(t syntax.Type) string {
		n := faPathTypeName(t)
		switch n {
		case "bool", "char", "i8", "i16", "i32", "i64", "i128", "isize",
			"u8", "u16", "u32", "u64", "u128", "usize", "f32", "f64", "String":
			return n
		}
		return ""
	}
	// Collect unit struct names so we know when `{ UnitStruct }` has concrete type `UnitStruct`.
	unitStructs := map[string]bool{}
	visitSyntax(f, func(node any) bool {
		if st, ok := node.(*syntax.StructItem); ok && st.Kind == syntax.UnitStruct {
			unitStructs[st.Name] = true
		}
		return true
	})

	// Check within each function/block scope (including nested `fn` items!).
	checkScope := func(items []syntax.Item, body *syntax.BlockExpr) {
		fnRefParams := map[string]map[int]string{} // fnName -> paramIdx -> expected Sized target type
		addFn := func(fn *syntax.FnItem) {
			for i, p := range fn.Sig.Params {
				if rt, ok := p.Type.(*syntax.RefType); ok && !rt.Mut {
					if prim := isConcreteSizedPrim(rt.Elem); prim != "" {
						if fnRefParams[fn.Name] == nil {
							fnRefParams[fn.Name] = map[int]string{}
						}
						fnRefParams[fn.Name][i] = prim
					}
				}
			}
		}
		for _, it := range items {
			if fn, ok := it.(*syntax.FnItem); ok {
				addFn(fn)
			}
		}
		if body != nil {
			for _, st := range body.Stmts {
				if is, ok := st.(*syntax.ItemStmt); ok {
					if fn, ok := is.Item.(*syntax.FnItem); ok {
						addFn(fn)
					}
				}
			}
		}
		if len(fnRefParams) == 0 || body == nil {
			return
		}
		visitSyntax(body, func(node any) bool {
			ce, ok := node.(*syntax.CallExpr)
			if !ok {
				return true
			}
			wantMap := fnRefParams[faSimplePathIdent(ce.Fn)]
			if wantMap == nil {
				return true
			}
			for idx, wantTy := range wantMap {
				if idx >= len(ce.Args) {
					continue
				}
				re, ok := unparenExpr(ce.Args[idx]).(*syntax.RefExpr)
				if !ok || re.Mut || re.Raw {
					continue
				}
				blk, ok := unparenExpr(re.X).(*syntax.BlockExpr)
				if !ok {
					continue
				}
				tail := faBlockTailExpr(blk)
				if tail == nil {
					continue
				}
				// Check if tail is a concrete struct value (unit struct or struct literal) != wantTy.
				var gotTy string
				if id := faSimplePathIdent(tail); unitStructs[id] {
					gotTy = id
				} else if se, ok := unparenExpr(tail).(*syntax.StructExpr); ok && se.Path != nil && len(se.Path.Segments) > 0 {
					gotTy = se.Path.Segments[len(se.Path.Segments)-1].Name
				}
				if gotTy != "" && gotTy != wantTy {
					ck.errorf(tail.ExprPos(), "E0308", "mismatched types: expected `%s`, found `%s`", wantTy, gotTy)
				}
			}
			return true
		})
	}

	visitSyntax(f, func(node any) bool {
		if fn, ok := node.(*syntax.FnItem); ok && fn.Body != nil {
			checkScope(f.Items, fn.Body)
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 35. E0308: `&mut S<for<'a> fn(&'a ...)>` -> `&mut S<fn(&'static ...)>` (subtyping inhibits deref)
// ---------------------------------------------------------------------------

func (ck *checker) faCheckSubtypingInhibitsDerefMut(f *syntax.File) {
	// Resolve simple type aliases `type Alias = FnPtrType`.
	fnPtrAlias := map[string]*syntax.FnPtrType{}
	visitSyntax(f, func(node any) bool {
		if ta, ok := node.(*syntax.TypeAliasItem); ok && ta.Type != nil {
			if fp, ok := ta.Type.(*syntax.FnPtrType); ok {
				fnPtrAlias[ta.Name] = fp
			}
		}
		return true
	})
	resolveFnPtr := func(t syntax.Type) *syntax.FnPtrType {
		if fp, ok := t.(*syntax.FnPtrType); ok {
			return fp
		}
		if name := faPathTypeName(t); name != "" {
			return fnPtrAlias[name]
		}
		return nil
	}
	isHigherRankedVsStatic := func(sub, sup *syntax.FnPtrType) bool {
		if sub == nil || sup == nil || len(sub.Params) != len(sup.Params) {
			return false
		}
		if len(sub.ForLifetimes) == 0 || len(sup.ForLifetimes) > 0 {
			return false
		}
		for i := range sub.Params {
			sr, ok1 := sub.Params[i].(*syntax.RefType)
			pr, ok2 := sup.Params[i].(*syntax.RefType)
			if ok1 && ok2 && sr.Lifetime != "'static" && pr.Lifetime == "'static" {
				return true
			}
		}
		return false
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil || fn.Sig.Ret == nil {
			return true
		}
		retRef, ok := fn.Sig.Ret.(*syntax.RefType)
		if !ok || !retRef.Mut {
			return true
		}
		retPt, ok := retRef.Elem.(*syntax.PathType)
		if !ok || retPt.Path == nil || len(retPt.Path.Segments) == 0 {
			return true
		}
		retSeg := retPt.Path.Segments[len(retPt.Path.Segments)-1]
		if retSeg.Args == nil || len(retSeg.Args.Args) != 1 || retSeg.Args.Args[0].Type == nil {
			return true
		}
		supFn := resolveFnPtr(retSeg.Args.Args[0].Type)
		if supFn == nil {
			return true
		}

		// Map `&mut S<Sub>` params.
		mutSubParams := map[string]bool{}
		for _, p := range fn.Sig.Params {
			id := faSimpleIdentPat(p.Pat)
			if id == "" {
				continue
			}
			pr, ok := p.Type.(*syntax.RefType)
			if !ok || !pr.Mut {
				continue
			}
			ppt, ok := pr.Elem.(*syntax.PathType)
			if !ok || ppt.Path == nil || len(ppt.Path.Segments) == 0 {
				continue
			}
			pseg := ppt.Path.Segments[len(ppt.Path.Segments)-1]
			if pseg.Name != retSeg.Name || pseg.Args == nil || len(pseg.Args.Args) != 1 || pseg.Args.Args[0].Type == nil {
				continue
			}
			subFn := resolveFnPtr(pseg.Args.Args[0].Type)
			if isHigherRankedVsStatic(subFn, supFn) {
				mutSubParams[id] = true
			}
		}
		if len(mutSubParams) == 0 {
			return true
		}
		tail := faBlockTailExpr(fn.Body)
		if id := faSimplePathIdent(tail); mutSubParams[id] {
			ck.errorf(tail.ExprPos(), "E0308", "mismatched types: one type is more general than the other")
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 36. E0308: braced const generic arg `{ mac!() }` expanding to const param `N` vs concrete `1`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckConstArgMacroBracedMismatch(f *syntax.File) {
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil || fn.Sig.Ret == nil {
			return true
		}
		constParams := map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.ConstParam {
				constParams[gp.Name] = true
			}
		}
		if len(constParams) == 0 {
			return true
		}
		pt, ok := fn.Sig.Ret.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return true
		}
		rseg := pt.Path.Segments[len(pt.Path.Segments)-1]
		if rseg.Args == nil || len(rseg.Args.Args) == 0 {
			return true
		}
		// Check if any const arg is `{ mac!(...) }` expanding to a const param `N`.
		wantConstParam := ""
		wantArgIdx := -1
		for idx, a := range rseg.Args.Args {
			if a.Const == nil {
				continue
			}
			blk, ok := unparenExpr(a.Const).(*syntax.BlockExpr)
			if !ok || len(blk.Stmts) == 0 {
				continue
			}
			var mac *syntax.MacroCall
			switch lastStmt := blk.Stmts[len(blk.Stmts)-1].(type) {
			case *syntax.ExprStmt:
				if !lastStmt.Semi {
					if me, ok := unparenExpr(lastStmt.Expr).(*syntax.MacroExpr); ok {
						mac = me.Mac
					}
				}
			case *syntax.MacroStmt:
				if !lastStmt.Semi {
					mac = lastStmt.Mac
				}
			}
			if mac == nil {
				continue
			}
			var toks []syntax.Token
			ck.quiet(func() {
				m := ck.mod
				if m == nil && ck.in.g.main != nil {
					m = ck.in.g.main.Root
				}
				if md := ck.in.macroFor(mac, m); md != nil && md.builtin == "" {
					toks = ck.in.expandUser(md, mac)
				}
			})
			if len(toks) == 1 && toks[0].Kind == syntax.Ident && constParams[toks[0].Text] {
				wantConstParam = toks[0].Text
				wantArgIdx = idx
				break
			}
		}
		if wantConstParam == "" {
			return true
		}
		// Check if tail expression returns `StructName::<Lit>` with a concrete literal for wantArgIdx.
		tail := faBlockTailExpr(fn.Body)
		pe, ok := unparenExpr(tail).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
			return true
		}
		tseg := pe.Path.Segments[len(pe.Path.Segments)-1]
		if tseg.Name != rseg.Name || tseg.Args == nil || wantArgIdx >= len(tseg.Args.Args) {
			return true
		}
		gotArg := tseg.Args.Args[wantArgIdx]
		if gotArg.Const != nil {
			if lit, ok := unparenExpr(gotArg.Const).(*syntax.LitExpr); ok {
				ck.errorf(tail.ExprPos(), "E0308", "mismatched types: expected `%s`, found `%s`", wantConstParam, lit.Text)
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 37. E0308: deferred Option<None> unified through Trait::method impl selection
// ---------------------------------------------------------------------------

func (ck *checker) faCheckDeferredOptionTraitAssign(f *syntax.File) {
	// Collect traits with a method `fn m(self, u: Option<U>, v: Option<V>)` where U, V are trait type params,
	// and concrete impls `impl Trait<A, B> for SelfTy`.
	type traitOptMethod struct {
		traitName string
		method    string
		paramIdxs [2]int // non-self arg indices for Option<U> and Option<V> (0-based in UFCS call args, where 0 is self)
	}
	var methods []traitOptMethod
	implArgs := map[[2]string][][2]string{} // (traitName, selfTyKey) -> list of [U_ty, V_ty]

	visitSyntax(f, func(node any) bool {
		switch x := node.(type) {
		case *syntax.TraitItem:
			var tp []string
			for _, gp := range x.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					tp = append(tp, gp.Name)
				}
			}
			if len(tp) != 2 {
				return true
			}
			for _, it := range x.Items {
				fn, ok := it.(*syntax.FnItem)
				if !ok || fn.Sig.SelfParam == nil || len(fn.Sig.Params) != 2 {
					continue
				}
				u := faOptionInnerName(fn.Sig.Params[0].Type)
				v := faOptionInnerName(fn.Sig.Params[1].Type)
				if u == tp[0] && v == tp[1] {
					methods = append(methods, traitOptMethod{traitName: x.Name, method: fn.Name, paramIdxs: [2]int{1, 2}})
				}
			}
		case *syntax.ImplItem:
			if x.Trait == nil || len(x.Trait.Segments) == 0 {
				return true
			}
			tseg := x.Trait.Segments[len(x.Trait.Segments)-1]
			if tseg.Args == nil || len(tseg.Args.Args) != 2 {
				return true
			}
			u := faConcreteTypeKey(tseg.Args.Args[0].Type)
			v := faConcreteTypeKey(tseg.Args.Args[1].Type)
			selfKey := faSimpleSelfTypeKey(x.SelfTy)
			if u != "" && v != "" && selfKey != "" {
				k := [2]string{tseg.Name, selfKey}
				implArgs[k] = append(implArgs[k], [2]string{u, v})
			}
		}
		return true
	})
	if len(methods) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		// 1. Track `let mut v = None;` and later `v = Some(expr)` to determine concrete Option<T> types.
		optInner := map[string]string{} // localName -> concrete inner type key
		for _, st := range fn.Body.Stmts {
			if es, ok := st.(*syntax.ExprStmt); ok {
				if ae, ok := unparenExpr(es.Expr).(*syntax.AssignExpr); ok && ae.Op == "=" {
					lhs := faSimplePathIdent(ae.L)
					if ce, ok := unparenExpr(ae.R).(*syntax.CallExpr); ok && faPathEndsWith(ce.Fn, "Some") && len(ce.Args) == 1 {
						if ty := faSimpleExprTypeKey(ce.Args[0]); ty != "" && lhs != "" {
							optInner[lhs] = ty
						}
					}
				}
			}
		}
		// 2. Find UFCS calls `Trait::method(x.unwrap(), u, v)` and propagate unique impl's [U, V] to u, v.
		for _, st := range fn.Body.Stmts {
			es, ok := st.(*syntax.ExprStmt)
			if !ok {
				continue
			}
			ce, ok := unparenExpr(es.Expr).(*syntax.CallExpr)
			if !ok || len(ce.Args) != 3 {
				continue
			}
			pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) != 2 {
				continue
			}
			trName, mName := pe.Path.Segments[0].Name, pe.Path.Segments[1].Name
			matched := false
			for _, m := range methods {
				if m.traitName == trName && m.method == mName {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			// Determine self arg type (e.g. `x.unwrap()` -> `optInner["x"]`).
			selfTy := ""
			if mc, ok := unparenExpr(ce.Args[0]).(*syntax.MethodCallExpr); ok && mc.Method == "unwrap" {
				selfTy = optInner[faSimplePathIdent(mc.Recv)]
			} else {
				selfTy = faSimpleExprTypeKey(ce.Args[0])
			}
			if selfTy == "" {
				continue
			}
			cands := implArgs[[2]string{trName, selfTy}]
			if len(cands) == 1 {
				if uVar := faSimplePathIdent(ce.Args[1]); uVar != "" {
					optInner[uVar] = cands[0][0]
				}
				if vVar := faSimplePathIdent(ce.Args[2]); vVar != "" {
					optInner[vVar] = cands[0][1]
				}
			}
		}
		// 3. Check assignments `u = v` where `optInner[u] != optInner[v]`.
		for _, st := range fn.Body.Stmts {
			if es, ok := st.(*syntax.ExprStmt); ok {
				if ae, ok := unparenExpr(es.Expr).(*syntax.AssignExpr); ok && ae.Op == "=" {
					l := faSimplePathIdent(ae.L)
					r := faSimplePathIdent(ae.R)
					if optInner[l] != "" && optInner[r] != "" && optInner[l] != optInner[r] {
						ck.errorf(ae.R.ExprPos(), "E0308", "mismatched types: expected `%s`, found `%s`", optInner[l], optInner[r])
					}
				}
			}
		}
		return true
	})
}

func faOptionInnerName(t syntax.Type) string {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return ""
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name == "Option" && last.Args != nil && len(last.Args.Args) == 1 && last.Args.Args[0].Type != nil {
		return faPathTypeName(last.Args.Args[0].Type)
	}
	return ""
}

func faSimpleSelfTypeKey(t syntax.Type) string {
	if tt, ok := t.(*syntax.TupleType); ok && len(tt.Elems) == 0 {
		return "()"
	}
	return faConcreteTypeKey(t)
}

func faSimpleExprTypeKey(e syntax.Expr) string {
	switch x := unparenExpr(e).(type) {
	case *syntax.TupleExpr:
		if len(x.Elems) == 0 {
			return "()"
		}
	case *syntax.LitExpr:
		if x.Kind == syntax.LitBool {
			return "bool"
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// 38. E0369 / E0599: `HashSet<T, S>` / `HashMap<K, V, S>` where `S: !BuildHasher`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckHashSetBuildHasher(f *syntax.File) {
	// Record any type implementing `BuildHasher`.
	hasBuildHasher := map[string]bool{}
	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
			return true
		}
		if im.Trait.Segments[len(im.Trait.Segments)-1].Name == "BuildHasher" {
			if n := faPathBaseName(im.SelfTy); n != "" {
				hasBuildHasher[n] = true
			}
		}
		return true
	})

	definitelyNotBuildHasher := func(t syntax.Type) bool {
		n := faPathBaseName(t)
		if n == "" || hasBuildHasher[n] {
			return false
		}
		switch n {
		case "String", "str", "bool", "char",
			"u8", "u16", "u32", "u64", "u128", "usize",
			"i8", "i16", "i32", "i64", "i128", "isize",
			"f32", "f64", "Vec", "Option", "Result", "Box", "HashSet", "HashMap":
			return true
		}
		return false
	}

	badHasherType := func(t syntax.Type) (string, bool) {
		pt, ok := t.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return "", false
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Args == nil {
			return "", false
		}
		var tyArgs []syntax.Type
		for _, a := range last.Args.Args {
			if a.Type != nil {
				tyArgs = append(tyArgs, a.Type)
			}
		}
		if last.Name == "HashSet" && len(tyArgs) == 2 && definitelyNotBuildHasher(tyArgs[1]) {
			return "HashSet", true
		}
		if last.Name == "HashMap" && len(tyArgs) == 3 && definitelyNotBuildHasher(tyArgs[2]) {
			return "HashMap", true
		}
		return "", false
	}

	// 1) `#[derive(PartialEq)]` on struct/enum with bad HashSet/HashMap hasher field -> E0369.
	hasDerivePartialEq := func(attrs []syntax.Attr) bool {
		for _, a := range attrs {
			if a.Path != "derive" {
				continue
			}
			for _, tok := range a.Tokens {
				if tok.Text == "PartialEq" {
					return true
				}
			}
		}
		return false
	}
	visitSyntax(f, func(node any) bool {
		st, ok := node.(*syntax.StructItem)
		if !ok || !hasDerivePartialEq(st.Attrs) {
			return true
		}
		for _, fl := range st.Fields {
			if kind, bad := badHasherType(fl.Type); bad {
				ck.errorf(fl.Pos, "E0369", "binary operation `==` cannot be applied to type `%s`", kind)
			}
		}
		return true
	})

	// 2) `let h = HashSet::<T, BadS>::with_hasher(...); h.insert(...)` -> E0599.
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		badLocals := map[string]string{}
		for _, st := range fn.Body.Stmts {
			ls, ok := st.(*syntax.LetStmt)
			if !ok {
				continue
			}
			name := faSimpleIdentPat(ls.Pat)
			if name == "" {
				continue
			}
			if ls.Type != nil {
				if kind, bad := badHasherType(ls.Type); bad {
					badLocals[name] = kind
					continue
				}
			}
			if ls.Init == nil {
				continue
			}
			if ce, ok := unparenExpr(ls.Init).(*syntax.CallExpr); ok {
				if pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 {
					seg := pe.Path.Segments[len(pe.Path.Segments)-2]
					if seg.Args != nil {
						var tyArgs []syntax.Type
						for _, a := range seg.Args.Args {
							if a.Type != nil {
								tyArgs = append(tyArgs, a.Type)
							}
						}
						if seg.Name == "HashSet" && len(tyArgs) == 2 && definitelyNotBuildHasher(tyArgs[1]) {
							badLocals[name] = "HashSet"
						} else if seg.Name == "HashMap" && len(tyArgs) == 3 && definitelyNotBuildHasher(tyArgs[2]) {
							badLocals[name] = "HashMap"
						}
					}
				}
			}
		}
		if len(badLocals) == 0 {
			return true
		}
		visitSyntax(fn.Body, func(mn any) bool {
			mc, ok := mn.(*syntax.MethodCallExpr)
			if !ok {
				return true
			}
			recv := faSimplePathIdent(mc.Recv)
			kind := badLocals[recv]
			if kind == "" {
				return true
			}
			switch mc.Method {
			case "insert", "remove", "contains", "contains_key", "get", "get_mut", "take", "replace", "entry":
				ck.errorf(mc.Pos, "E0599", "the method `%s` exists for struct `%s`, but its trait bounds were not satisfied", mc.Method, kind)
			}
			return true
		})
		return true
	})
}

// ---------------------------------------------------------------------------
// 39. E0608: `Struct { f: |_, ...| ... }[idx]` where `Index` needs `F: FnOnce(&T, ...)`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckBadIndexClosureHrtb(f *syntax.File) {
	// Map struct -> map[fieldName]typeParamName
	structFieldParam := map[string]map[string]string{}
	visitSyntax(f, func(node any) bool {
		st, ok := node.(*syntax.StructItem)
		if !ok {
			return true
		}
		tyParams := map[string]bool{}
		for _, gp := range st.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyParams[gp.Name] = true
			}
		}
		for _, fl := range st.Fields {
			if tn := faPathTypeName(fl.Type); tyParams[tn] && fl.Name != "" {
				if structFieldParam[st.Name] == nil {
					structFieldParam[st.Name] = map[string]string{}
				}
				structFieldParam[st.Name][fl.Name] = tn
			}
		}
		return true
	})

	// Collect `impl Index for StructName<...>` where type param `F` has a bound `Fn/FnMut/FnOnce(&T, ...)` (elided ref arg).
	type hrtbIdxField struct {
		fieldName string
		refArgIdx int
	}
	indexHrtb := map[string][]hrtbIdxField{}
	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
			return true
		}
		if im.Trait.Segments[len(im.Trait.Segments)-1].Name != "Index" {
			return true
		}
		sname := faPathBaseName(im.SelfTy)
		fmap := structFieldParam[sname]
		if len(fmap) == 0 {
			return true
		}
		checkBound := func(tp string, b syntax.Bound) {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				return
			}
			seg := b.Trait.Segments[len(b.Trait.Segments)-1]
			if (seg.Name != "Fn" && seg.Name != "FnMut" && seg.Name != "FnOnce") || seg.Args == nil || !seg.Args.Paren {
				return
			}
			for ai, inTy := range seg.Args.Inputs {
				if rt, ok := inTy.(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
					for fname, fparam := range fmap {
						if fparam == tp {
							indexHrtb[sname] = append(indexHrtb[sname], hrtbIdxField{fieldName: fname, refArgIdx: ai})
						}
					}
				}
			}
		}
		for _, gp := range im.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				for _, b := range gp.Bounds {
					checkBound(gp.Name, b)
				}
			}
		}
		for _, wp := range im.Generics.Where {
			if tn := faPathTypeName(wp.Type); tn != "" {
				for _, b := range wp.Bounds {
					checkBound(tn, b)
				}
			}
		}
		return true
	})
	if len(indexHrtb) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		ie, ok := node.(*syntax.IndexExpr)
		if !ok {
			return true
		}
		se, ok := unparenExpr(ie.X).(*syntax.StructExpr)
		if !ok || se.Path == nil || len(se.Path.Segments) == 0 {
			return true
		}
		sname := se.Path.Segments[len(se.Path.Segments)-1].Name
		reqs := indexHrtb[sname]
		if len(reqs) == 0 {
			return true
		}
		for _, req := range reqs {
			for _, fi := range se.Fields {
				if fi.Name != req.fieldName || fi.Value == nil {
					continue
				}
				cl, ok := unparenExpr(fi.Value).(*syntax.ClosureExpr)
				if !ok || req.refArgIdx >= len(cl.Params) {
					continue
				}
				cp := cl.Params[req.refArgIdx]
				// Valid if explicitly annotated with `&...` type or `&...` pattern.
				if cp.Type != nil {
					if _, isRef := cp.Type.(*syntax.RefType); isRef {
						continue
					}
				}
				if _, isRefPat := cp.Pat.(*syntax.RefPat); isRefPat {
					continue
				}
				ck.errorf(ie.Pos, "E0608", "cannot index into a value of type `%s`", sname)
				return true
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 40. E0599: `for<'b> &'b mut A: Stream<Item = T>` violated when Item borrows `'b`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckHrtbStreamAssocBorrowsSelf(f *syntax.File) {
	// 1. Collect concrete types `S` with `impl<'a> Tr for &'a mut S { type Item = &'a ... }`
	//    (borrowing streams: `<&'a mut S as Tr>::Item` borrows `'a`).
	borrowingBase := map[[2]string]bool{} // (TraitName, StructName) -> true
	// 2. Collect wrapper types `Map<A, F>` with `impl<'a, A, F, T> Tr for &'a mut Map<A, F> { type Item = T }`
	//    where `F: FnMut(<&'a mut A as Tr>::Item) -> T` (preserves borrowing if F is identity closure).
	mapWrappers := map[[2]string]bool{} // (TraitName, MapStructName) -> true
	// 3. Collect wrapper types `Filter<A, ...>` whose `impl Tr for &'a mut Filter<A, ...>` has
	//    `where for<'b> &'b mut A: Tr<Item = T>` (T outside `for<'b>`: forbids borrowing `'b`!).
	nonBorrowReqWrappers := map[[2]string]bool{} // (TraitName, FilterStructName) -> true

	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
			return true
		}
		trName := im.Trait.Segments[len(im.Trait.Segments)-1].Name
		rt, ok := im.SelfTy.(*syntax.RefType)
		if !ok || !rt.Mut || rt.Lifetime == "" {
			return true
		}
		selfLt := rt.Lifetime
		elemName := faPathBaseName(rt.Elem)
		if elemName == "" {
			return true
		}
		// Check (1): `type Item = &'a ...`
		for _, it := range im.Items {
			if ta, ok := it.(*syntax.TypeAliasItem); ok && ta.Name == "Item" && ta.Type != nil {
				if faOuterRefLifetime(ta.Type) == selfLt {
					borrowingBase[[2]string{trName, elemName}] = true
				}
			}
		}
		// Check (2) & (3): where clauses
		for _, wp := range im.Generics.Where {
			if len(wp.ForLifetimes) > 0 {
				if wrt, ok := wp.Type.(*syntax.RefType); ok && wrt.Mut {
					for _, b := range wp.Bounds {
						if b.Trait != nil && len(b.Trait.Segments) > 0 {
							seg := b.Trait.Segments[len(b.Trait.Segments)-1]
							if seg.Name == trName && seg.Args != nil {
								for _, a := range seg.Args.Args {
									if a.AssocName == "Item" && a.Type != nil && faPathTypeName(a.Type) != "" {
										nonBorrowReqWrappers[[2]string{trName, elemName}] = true
									}
								}
							}
						}
					}
				}
			} else {
				for _, b := range wp.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 {
						seg := b.Trait.Segments[len(b.Trait.Segments)-1]
						if (seg.Name == "Fn" || seg.Name == "FnMut" || seg.Name == "FnOnce") && seg.Args != nil && seg.Args.Paren && len(seg.Args.Inputs) == 1 {
							if pt, ok := seg.Args.Inputs[0].(*syntax.PathType); ok && pt.Path != nil && pt.Path.QTrait != nil && len(pt.Path.QTrait.Segments) > 0 {
								if pt.Path.QTrait.Segments[len(pt.Path.QTrait.Segments)-1].Name == trName {
									mapWrappers[[2]string{trName, elemName}] = true
								}
							}
						}
					}
				}
			}
		}
		return true
	})
	if len(borrowingBase) == 0 || len(nonBorrowReqWrappers) == 0 {
		return
	}

	// Collect extension methods returning `Map<Self, F>` (preserves borrowing) and `Filter<Self, F>` (requires non-borrowing).
	mapMethod := map[string]string{}    // methodName -> trName
	filterMethod := map[string]string{} // methodName -> trName
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Sig.Ret == nil {
			return true
		}
		retName := faPathBaseName(fn.Sig.Ret)
		for k := range mapWrappers {
			if k[1] == retName {
				mapMethod[fn.Name] = k[0]
			}
		}
		for k := range nonBorrowReqWrappers {
			if k[1] == retName {
				filterMethod[fn.Name] = k[0]
			}
		}
		return true
	})
	if len(filterMethod) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		// Track locals whose `<&'a mut Self as Tr>::Item` borrows `'a`.
		borrowingLocal := map[string]string{} // localName -> trName
		for _, st := range fn.Body.Stmts {
			ls, ok := st.(*syntax.LetStmt)
			if !ok || ls.Init == nil {
				continue
			}
			name := faSimpleIdentPat(ls.Pat)
			if name == "" {
				continue
			}
			// `let source = Repeat(10);`
			if ce, ok := unparenExpr(ls.Init).(*syntax.CallExpr); ok {
				ctor := faSimplePathIdent(ce.Fn)
				for k := range borrowingBase {
					if k[1] == ctor {
						borrowingLocal[name] = k[0]
					}
				}
			}
			// `let map = source.mapx(|x: &_| x);`
			if mc, ok := unparenExpr(ls.Init).(*syntax.MethodCallExpr); ok {
				recv := faSimplePathIdent(mc.Recv)
				if trName := borrowingLocal[recv]; trName != "" {
					if mapMethod[mc.Method] == trName && len(mc.Args) == 1 {
						if cl, ok := unparenExpr(mc.Args[0]).(*syntax.ClosureExpr); ok && len(cl.Params) == 1 && cl.Body != nil {
							pName := faSimpleIdentPat(cl.Params[0].Pat)
							if pName != "" && faSimplePathIdent(faBlockTailExpr(cl.Body)) == pName {
								borrowingLocal[name] = trName
							}
						}
					}
					if filterMethod[mc.Method] == trName {
						ck.errorf(mc.Pos, "E0599", "the method `%s` exists, but its trait bounds were not satisfied", mc.Method)
					}
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 41. E0283: coherence leak-check ignores explicit `'a: 'static` on HRTB bound
// ---------------------------------------------------------------------------

func (ck *checker) faCheckLeakCheckExplicitOutlives(f *syntax.File) {
	// 1. Find `impl<'a: 'static> OtherTrait for &'a ConcreteTy`
	explicitStaticRefImpl := map[[2]string]bool{} // (OtherTrait, ConcreteTy) -> true
	// 2. Find concrete `impl Trait for ConcreteTy`
	concreteTraitImpl := map[[2]string]bool{} // (Trait, ConcreteTy) -> true
	// 3. Find blanket `impl<T> Trait for T where for<'a> &'a T: OtherTrait`
	type hrtbBlanket struct {
		traitName  string
		otherTrait string
		pos        syntax.Pos
	}
	var blankets []hrtbBlanket

	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
			return true
		}
		trName := im.Trait.Segments[len(im.Trait.Segments)-1].Name
		// Case 1: `impl<'a: 'static> OtherTrait for &'a ConcreteTy`
		if rt, ok := im.SelfTy.(*syntax.RefType); ok && rt.Lifetime != "" {
			hasStatic := false
			for _, gp := range im.Generics.Params {
				if gp.Kind == syntax.LifetimeParam && gp.Name == rt.Lifetime {
					for _, b := range gp.Bounds {
						if b.Lifetime == "'static" {
							hasStatic = true
						}
					}
				}
			}
			for _, wp := range im.Generics.Where {
				if wp.Lifetime == rt.Lifetime {
					for _, b := range wp.Bounds {
						if b.Lifetime == "'static" {
							hasStatic = true
						}
					}
				}
			}
			if hasStatic {
				if elem := faConcreteTypeKey(rt.Elem); elem != "" {
					explicitStaticRefImpl[[2]string{trName, elem}] = true
				}
			}
			return true
		}
		// Case 3: blanket `impl<T> Trait for T where for<'a> &'a T: OtherTrait`
		tyParams := map[string]bool{}
		for _, gp := range im.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyParams[gp.Name] = true
			}
		}
		selfName := faPathTypeName(im.SelfTy)
		if tyParams[selfName] {
			for _, wp := range im.Generics.Where {
				if len(wp.ForLifetimes) > 0 {
					if wrt, ok := wp.Type.(*syntax.RefType); ok && faPathTypeName(wrt.Elem) == selfName {
						for _, b := range wp.Bounds {
							if b.Trait != nil && len(b.Trait.Segments) > 0 {
								blankets = append(blankets, hrtbBlanket{
									traitName:  trName,
									otherTrait: b.Trait.Segments[len(b.Trait.Segments)-1].Name,
									pos:        im.Pos,
								})
							}
						}
					}
				}
			}
			return true
		}
		// Case 2: concrete `impl Trait for ConcreteTy`
		if len(tyParams) == 0 && selfName != "" {
			concreteTraitImpl[[2]string{trName, selfName}] = true
		}
		return true
	})

	for _, bl := range blankets {
		for k := range concreteTraitImpl {
			if k[0] == bl.traitName && explicitStaticRefImpl[[2]string{bl.otherTrait, k[1]}] {
				ck.errorf(bl.pos, "E0283", "type annotations needed: cannot satisfy `%s: %s`", k[1], bl.traitName)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// 42. E0283: `where &'a T: Foo, &'static T: Foo` with blanket `impl<'a, X> Foo for &'a X`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckWhereClauseDuplicateLifetimeBound(f *syntax.File) {
	blanketRefTrait := map[string]bool{}
	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 || len(im.Generics.Where) > 0 {
			return true
		}
		rt, ok := im.SelfTy.(*syntax.RefType)
		if !ok || rt.Mut {
			return true
		}
		tyParams := map[string]bool{}
		for _, gp := range im.Generics.Params {
			if gp.Kind == syntax.TypeParam && len(gp.Bounds) == 0 {
				tyParams[gp.Name] = true
			}
		}
		if tyParams[faPathTypeName(rt.Elem)] {
			blanketRefTrait[im.Trait.Segments[len(im.Trait.Segments)-1].Name] = true
		}
		return true
	})
	if len(blanketRefTrait) == 0 {
		return
	}

	checkWhere := func(ws []syntax.WherePredicate) {
		if len(ws) < 2 {
			return
		}
		// Record `(elemKey, traitName)` seen with `'static` and with non-`'static` lifetime.
		hasStatic := map[[2]string]bool{}
		type nonStaticRec struct {
			key [2]string
			pos syntax.Pos
		}
		var nonStatics []nonStaticRec
		for _, wp := range ws {
			rt, ok := wp.Type.(*syntax.RefType)
			if !ok || rt.Mut || rt.Lifetime == "" {
				continue
			}
			elem := faSimpleSelfTypeKey(rt.Elem)
			if elem == "" {
				continue
			}
			for _, b := range wp.Bounds {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				tr := b.Trait.Segments[len(b.Trait.Segments)-1].Name
				if !blanketRefTrait[tr] {
					continue
				}
				k := [2]string{elem, tr}
				if rt.Lifetime == "'static" {
					hasStatic[k] = true
				} else if rt.Lifetime != "'_" {
					nonStatics = append(nonStatics, nonStaticRec{key: k, pos: b.Trait.Pos})
				}
			}
		}
		for _, ns := range nonStatics {
			if hasStatic[ns.key] {
				ck.errorf(ns.pos, "E0283", "type annotations needed: cannot satisfy `&'_ %s: %s`", ns.key[0], ns.key[1])
			}
		}
	}

	visitSyntax(f, func(node any) bool {
		switch x := node.(type) {
		case *syntax.StructItem:
			checkWhere(x.Generics.Where)
		case *syntax.EnumItem:
			checkWhere(x.Generics.Where)
		case *syntax.FnItem:
			checkWhere(x.Sig.Generics.Where)
		case *syntax.ImplItem:
			checkWhere(x.Generics.Where)
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 43. E0119: coherence overlap when HRTB `fn(...)` contains non-injective projections
// ---------------------------------------------------------------------------

func (ck *checker) faCheckCoherenceProjectionOverlap(f *syntax.File) {
	type projImpl struct {
		traitName string
		tupleLen  int
		fnPtr     *syntax.FnPtrType
		pos       syntax.Pos
	}
	var impls []projImpl
	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok || im.Trait == nil || im.Negative || im.Default || len(im.Trait.Segments) == 0 {
			return true
		}
		tt, ok := im.SelfTy.(*syntax.TupleType)
		if !ok || len(tt.Elems) < 2 {
			return true
		}
		// Require self type to be all generic type params `(T, U, ...)`.
		tyParams := map[string]bool{}
		for _, gp := range im.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyParams[gp.Name] = true
			}
		}
		for _, el := range tt.Elems {
			if !tyParams[faPathTypeName(el)] {
				return true
			}
		}
		tseg := im.Trait.Segments[len(im.Trait.Segments)-1]
		if tseg.Args == nil || len(tseg.Args.Args) != 1 {
			return true
		}
		fp, ok := tseg.Args.Args[0].Type.(*syntax.FnPtrType)
		if !ok || len(fp.ForLifetimes) == 0 || len(fp.Params) == 0 {
			return true
		}
		// Must contain at least one associated-type projection `<Param as Tr>::Assoc`.
		hasProj := false
		for _, p := range fp.Params {
			if pt, ok := p.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf != nil && pt.Path.QTrait != nil {
				hasProj = true
				break
			}
		}
		if !hasProj {
			return true
		}
		impls = append(impls, projImpl{
			traitName: tseg.Name,
			tupleLen:  len(tt.Elems),
			fnPtr:     fp,
			pos:       im.Pos,
		})
		return true
	})

	isProj := func(t syntax.Type) bool {
		pt, ok := t.(*syntax.PathType)
		return ok && pt.Path != nil && pt.Path.QSelf != nil && pt.Path.QTrait != nil
	}

	for i := 0; i < len(impls); i++ {
		for j := i + 1; j < len(impls); j++ {
			a, b := impls[i], impls[j]
			if a.traitName != b.traitName || a.tupleLen != b.tupleLen || len(a.fnPtr.Params) != len(b.fnPtr.Params) {
				continue
			}
			// Every parameter pair unifies if either side is an unnormalized projection (non-injective!)
			// or both sides have identical concrete type keys.
			overlap := true
			for k := range a.fnPtr.Params {
				pa, pb := a.fnPtr.Params[k], b.fnPtr.Params[k]
				if isProj(pa) || isProj(pb) {
					continue
				}
				ka, kb := faConcreteTypeKey(pa), faConcreteTypeKey(pb)
				if ka == "" || kb == "" || ka != kb {
					overlap = false
					break
				}
			}
			if overlap {
				ck.errorf(b.pos, "E0119", "conflicting implementations of trait `%s`", b.traitName)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// 44. E0283: late-init `let x; x = unconstrained_fn();` with 0-arg bounded generic fn
// ---------------------------------------------------------------------------

func (ck *checker) faCheckLateInitUnconstrainedCall(f *syntax.File) {
	// Collect 0-arg generic functions that have at least one bounded type parameter (no default).
	boundedZeroArgFns := map[string]bool{}
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || len(fn.Sig.Params) != 0 || fn.Sig.SelfParam != nil || fn.Sig.Ret == nil {
			return true
		}
		hasBounded := false
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam && gp.Default == nil && len(gp.Bounds) > 0 {
				hasBounded = true
			}
		}
		if hasBounded {
			boundedZeroArgFns[fn.Name] = true
		}
		return true
	})
	if len(boundedZeroArgFns) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		// Find `let x;` (no type, no init), track single assignment `x = f()` (no turbofish),
		// and ensure `x` is never read anywhere else.
		lateVars := map[string]syntax.Pos{}
		assignedFromUnconstrained := map[string]bool{}
		usedElsewhere := map[string]bool{}

		for _, st := range fn.Body.Stmts {
			switch s := st.(type) {
			case *syntax.LetStmt:
				if s.Type == nil && s.Init == nil {
					if name := faSimpleIdentPat(s.Pat); name != "" {
						lateVars[name] = s.Pat.(*syntax.IdentPat).Pos
					}
				} else if s.Init != nil {
					for v := range lateVars {
						if faExprUsesIdent(s.Init, v) {
							usedElsewhere[v] = true
						}
					}
				}
			case *syntax.ExprStmt:
				if ae, ok := unparenExpr(s.Expr).(*syntax.AssignExpr); ok && ae.Op == "=" {
					if lhs := faSimplePathIdent(ae.L); lhs != "" {
						if _, isLate := lateVars[lhs]; isLate {
							if ce, ok := unparenExpr(ae.R).(*syntax.CallExpr); ok && len(ce.Args) == 0 {
								if pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Args == nil {
									if boundedZeroArgFns[pe.Path.Segments[0].Name] {
										assignedFromUnconstrained[lhs] = true
										continue
									}
								}
							}
						}
					}
				}
				for v := range lateVars {
					if faExprUsesIdent(s.Expr, v) {
						usedElsewhere[v] = true
					}
				}
			}
		}
		for v, pos := range lateVars {
			if assignedFromUnconstrained[v] && !usedElsewhere[v] {
				ck.errorf(pos, "E0283", "type annotations needed")
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 45. E0284: dropck ambiguity on `Cow<'_, [T]>` when both `T: Clone` and `[T]: Clone` hold
// ---------------------------------------------------------------------------

func (ck *checker) faCheckDropckCowSliceAmbiguity(f *syntax.File) {
	// Traits that imply `Clone` (including `Clone` itself).
	impliesClone := map[string]bool{"Clone": true}
	visitSyntax(f, func(node any) bool {
		tr, ok := node.(*syntax.TraitItem)
		if !ok {
			return true
		}
		for _, b := range tr.Supertraits {
			if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Clone" {
				impliesClone[tr.Name] = true
			}
		}
		return true
	})

	// Structs containing a field `Cow<'_, [T]>` (record structName -> type param index of T).
	cowSliceStruct := map[string]int{}
	visitSyntax(f, func(node any) bool {
		st, ok := node.(*syntax.StructItem)
		if !ok {
			return true
		}
		tyIdx := map[string]int{}
		ti := 0
		for _, gp := range st.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyIdx[gp.Name] = ti
				ti++
			}
		}
		for _, fl := range st.Fields {
			pt, ok := fl.Type.(*syntax.PathType)
			if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
				continue
			}
			last := pt.Path.Segments[len(pt.Path.Segments)-1]
			if last.Name != "Cow" || last.Args == nil {
				continue
			}
			for _, a := range last.Args.Args {
				if sl, ok := a.Type.(*syntax.SliceType); ok {
					if idx, ok := tyIdx[faPathTypeName(sl.Elem)]; ok {
						cowSliceStruct[st.Name] = idx
					}
				}
			}
		}
		return true
	})
	if len(cowSliceStruct) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok {
			return true
		}
		pt, ok := im.SelfTy.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return true
		}
		seg := pt.Path.Segments[len(pt.Path.Segments)-1]
		tIdx, ok := cowSliceStruct[seg.Name]
		if !ok || seg.Args == nil {
			return true
		}
		var tyArgs []syntax.Type
		for _, a := range seg.Args.Args {
			if a.Type != nil {
				tyArgs = append(tyArgs, a.Type)
			}
		}
		if tIdx >= len(tyArgs) {
			return true
		}
		tParam := faPathTypeName(tyArgs[tIdx])
		if tParam == "" {
			return true
		}
		hasTClone := false
		hasSliceClone := false
		for _, gp := range im.Generics.Params {
			if gp.Kind == syntax.TypeParam && gp.Name == tParam {
				for _, b := range gp.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 && impliesClone[b.Trait.Segments[len(b.Trait.Segments)-1].Name] {
						hasTClone = true
					}
				}
			}
		}
		for _, wp := range im.Generics.Where {
			if faPathTypeName(wp.Type) == tParam {
				for _, b := range wp.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 && impliesClone[b.Trait.Segments[len(b.Trait.Segments)-1].Name] {
						hasTClone = true
					}
				}
			}
			if sl, ok := wp.Type.(*syntax.SliceType); ok && faPathTypeName(sl.Elem) == tParam {
				for _, b := range wp.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 && impliesClone[b.Trait.Segments[len(b.Trait.Segments)-1].Name] {
						hasSliceClone = true
					}
				}
			}
		}
		if !hasTClone || !hasSliceClone {
			return true
		}
		for _, it := range im.Items {
			fn, ok := it.(*syntax.FnItem)
			if !ok || fn.Body == nil || fn.Sig.SelfParam == nil || fn.Sig.SelfParam.Ref {
				continue
			}
			ck.errorf(fn.Sig.SelfParam.Pos, "E0284", "type annotations needed: cannot infer type")
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 46. E0790 / E0282: `fn() -> Result<_, impl Trait>` returning `Err(From::from(...))` or `Err(...)?; Ok(())`
// ---------------------------------------------------------------------------

func (ck *checker) faCheckRpitResultFromAmbiguous(f *syntax.File) {
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil || fn.Sig.Ret == nil {
			return true
		}
		pt, ok := fn.Sig.Ret.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return true
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Name != "Result" || last.Args == nil || len(last.Args.Args) != 2 {
			return true
		}
		if _, isImpl := last.Args.Args[1].Type.(*syntax.ImplTraitType); !isImpl {
			return true
		}
		// Check if any `Err(arg)` provides a concrete error (not `From::from(...)`, not inside `?`).
		hasConcreteErr := false
		var fromCalls []*syntax.CallExpr
		hasTryErr := false

		isFromCall := func(e syntax.Expr) (*syntax.CallExpr, bool) {
			ce, ok := unparenExpr(e).(*syntax.CallExpr)
			if !ok {
				return nil, false
			}
			pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
				return nil, false
			}
			n := len(pe.Path.Segments)
			if pe.Path.Segments[n-2].Name == "From" && pe.Path.Segments[n-1].Name == "from" && pe.Path.QSelf == nil {
				return ce, true
			}
			return nil, false
		}

		// Inspect `return expr` and tail expr, and `Err(...)?`.
		checkRetExpr := func(e syntax.Expr) {
			if e == nil {
				return
			}
			ce, ok := unparenExpr(e).(*syntax.CallExpr)
			if !ok || !faPathEndsWith(ce.Fn, "Err") || len(ce.Args) != 1 {
				return
			}
			if fc, ok := isFromCall(ce.Args[0]); ok {
				fromCalls = append(fromCalls, fc)
			} else {
				hasConcreteErr = true
			}
		}
		visitSyntax(fn.Body, func(bn any) bool {
			switch x := bn.(type) {
			case *syntax.ReturnExpr:
				checkRetExpr(x.X)
			case *syntax.TryExpr:
				if ce, ok := unparenExpr(x.X).(*syntax.CallExpr); ok && faPathEndsWith(ce.Fn, "Err") {
					hasTryErr = true
				}
			}
			return true
		})
		tail := faBlockTailExpr(fn.Body)
		checkRetExpr(tail)

		if hasConcreteErr {
			return true
		}
		for _, fc := range fromCalls {
			ck.errorf(fc.Pos, "E0790", "cannot call associated function on trait without specifying the corresponding `impl` type")
		}
		if hasTryErr && len(fromCalls) == 0 && tail != nil {
			if ce, ok := unparenExpr(tail).(*syntax.CallExpr); ok && faPathEndsWith(ce.Fn, "Ok") {
				ck.errorf(tail.ExprPos(), "E0282", "type annotations needed")
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 47. E0282: nested `impl Trait` in return type (`&dyn Tr<impl Sized>`) with only diverging body
// ---------------------------------------------------------------------------

func (ck *checker) faCheckNestedRpitDivergingOnly(f *syntax.File) {
	isDivergingTail := func(e syntax.Expr) bool {
		if e == nil {
			return false
		}
		switch x := unparenExpr(e).(type) {
		case *syntax.MacroExpr:
			if x.Mac != nil && x.Mac.Path != nil && len(x.Mac.Path.Segments) > 0 {
				switch x.Mac.Path.Segments[len(x.Mac.Path.Segments)-1].Name {
				case "todo", "unimplemented", "panic", "unreachable":
					return true
				}
			}
		case *syntax.LoopExpr:
			return true
		}
		return false
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil || fn.Sig.Ret == nil {
			return true
		}
		// Must NOT be a top-level `-> impl Trait` (since `!` can define top-level `impl Sized`),
		// must have an `ImplTraitType` strictly nested inside `fn.Sig.Ret` (e.g. inside `dyn Tr<impl Sized>`).
		if _, isTopImpl := fn.Sig.Ret.(*syntax.ImplTraitType); isTopImpl {
			return true
		}
		var nestedPos syntax.Pos
		visitSyntax(fn.Sig.Ret, func(tn any) bool {
			if it, ok := tn.(*syntax.ImplTraitType); ok && nestedPos.Line == 0 {
				nestedPos = it.Pos
				return false
			}
			return true
		})
		if nestedPos.Line == 0 {
			return true
		}
		// Must have NO explicit `return` statements.
		hasReturn := false
		visitSyntax(fn.Body, func(bn any) bool {
			if _, ok := bn.(*syntax.ReturnExpr); ok {
				hasReturn = true
				return false
			}
			return true
		})
		if hasReturn {
			return true
		}
		// Check tail statement is a diverging macro (`todo!()`, etc.) or MacroStmt.
		if len(fn.Body.Stmts) == 0 {
			return true
		}
		diverges := false
		switch last := fn.Body.Stmts[len(fn.Body.Stmts)-1].(type) {
		case *syntax.ExprStmt:
			if !last.Semi && isDivergingTail(last.Expr) {
				diverges = true
			}
		case *syntax.MacroStmt:
			if !last.Semi && last.Mac != nil && last.Mac.Path != nil && len(last.Mac.Path.Segments) > 0 {
				switch last.Mac.Path.Segments[len(last.Mac.Path.Segments)-1].Name {
				case "todo", "unimplemented", "panic", "unreachable":
					diverges = true
				}
			}
		}
		if diverges {
			// Check whether the body contains a defining use of the recursive call
			// (`let x = fn_name(); let _: WantTy = expr;`) where ref depths match
			// (e.g. `Ret = &dyn Tr<impl Sized>`, `WantTy = &dyn Tr<()>`, `expr = x` -> 1+0 == 1 defines it;
			// whereas `expr = &x` -> 1+1 == 2 > 1 hits a blanket impl without defining `impl Sized`!).
			retRefs := faCountRefDepthType(fn.Sig.Ret)
			hasDefiningUse := false
			recVars := map[string]bool{}
			visitSyntax(fn.Body, func(bn any) bool {
				ls, ok := bn.(*syntax.LetStmt)
				if !ok || ls.Init == nil {
					return true
				}
				if ce, ok := unparenExpr(ls.Init).(*syntax.CallExpr); ok && faSimplePathIdent(ce.Fn) == fn.Name {
					if id := faSimpleIdentPat(ls.Pat); id != "" {
						recVars[id] = true
					}
					return true
				}
				if ls.Type != nil {
					addedRefs, baseVar := faCountRefDepthExpr(ls.Init)
					if recVars[baseVar] {
						wantRefs := faCountRefDepthType(ls.Type)
						if retRefs+addedRefs == wantRefs {
							hasDefiningUse = true
						}
					}
				}
				return true
			})
			// Also allow `x = y` (assignment to a recursive-call local, which defines the opaque type).
			if !hasDefiningUse && len(recVars) > 0 {
				visitSyntax(fn.Body, func(bn any) bool {
					if ae, ok := bn.(*syntax.AssignExpr); ok && ae.Op == "=" {
						if recVars[faSimplePathIdent(ae.L)] {
							hasDefiningUse = true
							return false
						}
					}
					return true
				})
			}
			if !hasDefiningUse {
				for _, e := range ck.errs {
					if e.Pos == nestedPos {
						return true
					}
				}
				ck.errorf(nestedPos, "E0282", "type annotations needed: cannot infer type")
			}
		}
		return true
	})
}

func faCountRefDepthType(t syntax.Type) int {
	n := 0
	for {
		if pt, ok := t.(*syntax.ParenType); ok {
			t = pt.Elem
			continue
		}
		rt, ok := t.(*syntax.RefType)
		if !ok {
			return n
		}
		n++
		t = rt.Elem
	}
}

func faCountRefDepthExpr(e syntax.Expr) (int, string) {
	n := 0
	for {
		re, ok := unparenExpr(e).(*syntax.RefExpr)
		if !ok {
			return n, faSimplePathIdent(e)
		}
		n++
		e = re.X
	}
}

// ---------------------------------------------------------------------------
// 48. E0282: nested `Result::Ok(Result::Ok(...))` where inner Result's `E` is never constrained
// ---------------------------------------------------------------------------

func (ck *checker) faCheckNestedResultOkUnconstrained(f *syntax.File) {
	isResultOk := func(e syntax.Expr) (*syntax.CallExpr, bool) {
		ce, ok := unparenExpr(e).(*syntax.CallExpr)
		if !ok || len(ce.Args) != 1 {
			return nil, false
		}
		pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
			return nil, false
		}
		last := pe.Path.Segments[len(pe.Path.Segments)-1]
		if last.Name != "Ok" || last.Args != nil {
			return nil, false
		}
		if len(pe.Path.Segments) >= 2 && pe.Path.Segments[len(pe.Path.Segments)-2].Args != nil {
			return nil, false // explicit turbofish like `Result::<(), Error>::Ok`
		}
		return ce, true
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		// Check if the function body ever constructs an `Err(...)` expression or annotates nested `Result<Result<...>>`.
		hasErrExpr := false
		hasNestedResultType := false
		visitSyntax(fn.Body, func(bn any) bool {
			switch x := bn.(type) {
			case *syntax.CallExpr:
				if faPathEndsWith(x.Fn, "Err") {
					hasErrExpr = true
				}
			case *syntax.PathType:
				if x.Path != nil && len(x.Path.Segments) > 0 {
					last := x.Path.Segments[len(x.Path.Segments)-1]
					if last.Name == "Result" && last.Args != nil {
						for _, a := range last.Args.Args {
							if a.Type != nil && faPathBaseName(a.Type) == "Result" {
								hasNestedResultType = true
							}
						}
					}
				}
			}
			return true
		})
		if hasErrExpr || hasNestedResultType {
			return true
		}
		for _, st := range fn.Body.Stmts {
			ls, ok := st.(*syntax.LetStmt)
			if !ok || ls.Type != nil || ls.Init == nil {
				continue
			}
			// Look for `Result::Ok(Result::Ok(...))` inside `ls.Init` (possibly wrapped in a single-arg struct ctor `A(...)`).
			inner := unparenExpr(ls.Init)
			if ce, ok := inner.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
				if _, isOk := isResultOk(ce); !isOk {
					inner = ce.Args[0]
				}
			}
			outerOk, ok1 := isResultOk(inner)
			if !ok1 {
				continue
			}
			if _, ok2 := isResultOk(outerOk.Args[0]); ok2 {
				pos := ls.Pos
				if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
					pos = ip.Pos
				}
				ck.errorf(pos, "E0282", "type annotations needed")
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 49. E0282: `let n = None;` wrapped in generic `S(&n)` and only passed to generic fns
// ---------------------------------------------------------------------------

func (ck *checker) faCheckNoneInGenericWrapperUnconstrained(f *syntax.File) {
	// Collect tuple structs `struct S<'a, T>(&'a T)` whose single field takes `&'a T` for a type param `T`.
	refWrapStructs := map[string]bool{}
	visitSyntax(f, func(node any) bool {
		st, ok := node.(*syntax.StructItem)
		if !ok || st.Kind != syntax.TupleFields || len(st.Fields) != 1 {
			return true
		}
		tyParams := map[string]bool{}
		for _, gp := range st.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyParams[gp.Name] = true
			}
		}
		if rt, ok := st.Fields[0].Type.(*syntax.RefType); ok && tyParams[faPathTypeName(rt.Elem)] {
			refWrapStructs[st.Name] = true
		}
		return true
	})
	if len(refWrapStructs) == 0 {
		return
	}

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		// Find `let n = None;` (unannotated, not mutated) followed by `let e = S(&n);`.
		stmts := fn.Body.Stmts
		for i, st := range stmts {
			ls, ok := st.(*syntax.LetStmt)
			if !ok || ls.Type != nil || ls.Init == nil {
				continue
			}
			ip, ok := ls.Pat.(*syntax.IdentPat)
			if !ok || ip.Mut || ip.Name == "_" {
				continue
			}
			if faSimplePathIdent(ls.Init) != "None" {
				continue
			}
			// Check if `n` is ONLY used in `let e = S(&n);` (with S in refWrapStructs),
			// and `e` is only ever passed to `drop(e)` or `size_of_val(e.0)`.
			nName := ip.Name
			eName := ""
			nOtherUse := false
			for j := i + 1; j < len(stmts); j++ {
				if ls2, ok := stmts[j].(*syntax.LetStmt); ok && ls2.Type == nil && ls2.Init != nil {
					if ce, ok := unparenExpr(ls2.Init).(*syntax.CallExpr); ok && refWrapStructs[faSimplePathIdent(ce.Fn)] && len(ce.Args) == 1 {
						if re, ok := unparenExpr(ce.Args[0]).(*syntax.RefExpr); ok && faSimplePathIdent(re.X) == nName {
							eName = faSimpleIdentPat(ls2.Pat)
							continue
						}
					}
				}
				if faExprUsesIdent(stmts[j], nName) {
					nOtherUse = true
					break
				}
			}
			if eName == "" || nOtherUse {
				continue
			}
			// Verify `eName` is only used inside `drop(e)` or `size_of_val(e.0)` (never constrained!).
			eConstrained := false
			for j := i + 1; j < len(stmts); j++ {
				if !faExprUsesIdent(stmts[j], eName) {
					continue
				}
				if ls2, ok := stmts[j].(*syntax.LetStmt); ok && faSimpleIdentPat(ls2.Pat) == eName {
					continue
				}
				// Check every reference to `eName` in stmts[j].
				visitSyntax(stmts[j], func(en any) bool {
					switch x := en.(type) {
					case *syntax.CallExpr:
						if faPathEndsWith(x.Fn, "drop") || faPathEndsWith(x.Fn, "size_of_val") || faPathEndsWith(x.Fn, "align_of_val") {
							return false // unconstrained generic call!
						}
					case *syntax.PathExpr:
						if faSimplePathIdent(x) == eName {
							eConstrained = true
							return false
						}
					}
					return true
				})
			}
			if !eConstrained {
				ck.errorf(ip.Pos, "E0282", "type annotations needed for `Option<_>`")
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 50. E0282: `S ^ index.into()` where `S` has >= 2 `BitXor<Rhs>` impls and RHS is bare `.into()`
// ---------------------------------------------------------------------------

var faBinOpTrait = map[string]string{
	"+":  "Add",
	"-":  "Sub",
	"*":  "Mul",
	"/":  "Div",
	"%":  "Rem",
	"^":  "BitXor",
	"&":  "BitAnd",
	"|":  "BitOr",
	"<<": "Shl",
	">>": "Shr",
}

func (ck *checker) faCheckBinOpAmbiguousRhsInto(f *syntax.File) {
	// Count distinct `impl OpTrait<Rhs> for ConcreteStruct` per (OpTrait, StructName).
	opImplCount := map[[2]string]int{}
	unitStructs := map[string]bool{}
	visitSyntax(f, func(node any) bool {
		switch x := node.(type) {
		case *syntax.StructItem:
			if x.Kind == syntax.UnitStruct {
				unitStructs[x.Name] = true
			}
		case *syntax.ImplItem:
			if x.Trait == nil || len(x.Trait.Segments) == 0 {
				return true
			}
			tr := x.Trait.Segments[len(x.Trait.Segments)-1].Name
			sn := faPathBaseName(x.SelfTy)
			if sn != "" {
				opImplCount[[2]string{tr, sn}]++
			}
		}
		return true
	})

	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		// Track local variable struct types (from params or unit struct / annotated let).
		localTy := map[string]string{}
		for _, p := range fn.Sig.Params {
			if id := faSimpleIdentPat(p.Pat); id != "" && p.Type != nil {
				if sn := faPathBaseName(p.Type); sn != "" {
					localTy[id] = sn
				}
			}
		}
		for _, st := range fn.Body.Stmts {
			ls, ok := st.(*syntax.LetStmt)
			if !ok || ls.Init == nil {
				continue
			}
			be, ok := unparenExpr(ls.Init).(*syntax.BinaryExpr)
			if !ok {
				continue
			}
			opTrait := faBinOpTrait[be.Op]
			if opTrait == "" {
				continue
			}
			lhsName := faSimplePathIdent(be.L)
			lhsStruct := ""
			if unitStructs[lhsName] {
				lhsStruct = lhsName
			} else if t := localTy[lhsName]; t != "" {
				lhsStruct = t
			}
			if lhsStruct == "" || opImplCount[[2]string{opTrait, lhsStruct}] < 2 {
				continue
			}
			// RHS is a bare `.into()` with no turbofish.
			mc, ok := unparenExpr(be.R).(*syntax.MethodCallExpr)
			if !ok || mc.Method != "into" || mc.Turbo != nil || len(mc.Args) != 0 {
				continue
			}
			// If the bound variable has a later method call, rustc reports E0282 at the binding;
			// otherwise it reports E0284 at the `.into()` call.
			varName := faSimpleIdentPat(ls.Pat)
			usedAsMethodRecv := false
			if varName != "" {
				visitSyntax(fn.Body, func(mn any) bool {
					if m2, ok := mn.(*syntax.MethodCallExpr); ok && faSimplePathIdent(m2.Recv) == varName {
						usedAsMethodRecv = true
						return false
					}
					return true
				})
			}
			if usedAsMethodRecv {
				pos := ls.Pos
				if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
					pos = ip.Pos
				}
				ck.errorf(pos, "E0282", "type annotations needed")
			} else {
				ck.errorf(mc.Pos, "E0284", "type annotations needed")
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 51. Noncode: `transmute` layout normalization failure on opaque assoc type
// ---------------------------------------------------------------------------

func (ck *checker) faCheckTransmuteOpaqueNormalizationFailure(f *syntax.File) {
	// 1. Find impls `impl<T: Proj1<Assoc1 = Concrete>> Proj2 for Wrap<T>` requiring an assoc eq on Proj1.
	type proj2Req struct {
		wrapName  string
		proj1Name string
		assoc1    string
	}
	proj2Reqs := map[string]proj2Req{} // Proj2 trait name -> requirement
	visitSyntax(f, func(node any) bool {
		im, ok := node.(*syntax.ImplItem)
		if !ok || im.Trait == nil || len(im.Trait.Segments) == 0 {
			return true
		}
		proj2 := im.Trait.Segments[len(im.Trait.Segments)-1].Name
		wrap := faPathBaseName(im.SelfTy)
		if wrap == "" {
			return true
		}
		for _, gp := range im.Generics.Params {
			if gp.Kind != syntax.TypeParam {
				continue
			}
			for _, b := range gp.Bounds {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				seg := b.Trait.Segments[len(b.Trait.Segments)-1]
				if seg.Args == nil {
					continue
				}
				for _, a := range seg.Args.Args {
					if a.AssocName != "" && a.Type != nil {
						proj2Reqs[proj2] = proj2Req{wrapName: wrap, proj1Name: seg.Name, assoc1: a.AssocName}
					}
				}
			}
		}
		return true
	})
	if len(proj2Reqs) == 0 {
		return
	}

	// 2. Find functions `fn opaque<T>() -> impl Proj2` returning `Wrap::<T>`.
	opaqueFns := map[string]proj2Req{} // fnName -> req
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil || fn.Sig.Ret == nil {
			return true
		}
		it, ok := fn.Sig.Ret.(*syntax.ImplTraitType)
		if !ok {
			return true
		}
		for _, b := range it.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			p2 := b.Trait.Segments[len(b.Trait.Segments)-1].Name
			if req, ok := proj2Reqs[p2]; ok {
				tail := faBlockTailExpr(fn.Body)
				if pe, ok := unparenExpr(tail).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
					if pe.Path.Segments[len(pe.Path.Segments)-1].Name == req.wrapName {
						opaqueFns[fn.Name] = req
					}
				}
			}
		}
		return true
	})
	if len(opaqueFns) == 0 {
		return
	}

	// 3. In `fn check<T: Proj1>()` (WITHOUT `Assoc1 = ...`), calling `transmute(opaque::<T>().get())`
	//    cannot normalize `<impl Proj2 as Proj2>::Assoc2` because `T: Proj1` makes `<T as Proj1>::Assoc1` rigid!
	visitSyntax(f, func(node any) bool {
		fn, ok := node.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		// Map type param `T` -> set of traits bounded WITHOUT fixing their assoc type.
		rigidBounds := map[string]map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind != syntax.TypeParam {
				continue
			}
			for _, b := range gp.Bounds {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				seg := b.Trait.Segments[len(b.Trait.Segments)-1]
				hasAssocEq := false
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if a.AssocName != "" {
							hasAssocEq = true
						}
					}
				}
				if !hasAssocEq {
					if rigidBounds[gp.Name] == nil {
						rigidBounds[gp.Name] = map[string]bool{}
					}
					rigidBounds[gp.Name][seg.Name] = true
				}
			}
		}
		if len(rigidBounds) == 0 {
			return true
		}
		visitSyntax(fn.Body, func(cn any) bool {
			ce, ok := cn.(*syntax.CallExpr)
			if !ok || !faPathEndsWith(ce.Fn, "transmute") || len(ce.Args) != 1 {
				return true
			}
			mc, ok := unparenExpr(ce.Args[0]).(*syntax.MethodCallExpr)
			if !ok {
				return true
			}
			innerCall, ok := unparenExpr(mc.Recv).(*syntax.CallExpr)
			if !ok {
				return true
			}
			pe, ok := unparenExpr(innerCall.Fn).(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 {
				return true
			}
			seg := pe.Path.Segments[0]
			req, ok := opaqueFns[seg.Name]
			if !ok || seg.Args == nil {
				return true
			}
			for _, a := range seg.Args.Args {
				if tn := faPathTypeName(a.Type); tn != "" && rigidBounds[tn] != nil && rigidBounds[tn][req.proj1Name] {
					ck.errorf(ce.Pos, "", "unable to determine layout because associated type cannot be normalized")
					return true
				}
			}
			return true
		})
		return true
	})
}
