package interp

import (
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/TechDufus/go-rust/syntax"
)

// Lints. rustc's warn-by-default lints are errors under #![deny(..)] /
// #![forbid(..)] (directly, through the `unused` group or `warnings`). The
// checker implements a few, reporting only what is certain: rustc may find
// more, never less. Lint errors carry no code, as in rustc.

// unusedGroup lists the lints of rustc's `unused` group.
var unusedGroup = map[string]bool{
	"unused_imports": true, "unused_variables": true, "unused_assignments": true,
	"dead_code": true, "unused_mut": true, "unreachable_code": true,
	"unreachable_patterns": true, "unused_must_use": true, "unused_unsafe": true,
	"path_statements": true, "unused_attributes": true, "unused_macros": true,
	"unused_macro_rules": true, "unused_allocation": true, "unused_doc_comments": true,
	"unused_extern_crates": true, "unused_features": true, "unused_labels": true,
	"unused_parens": true, "unused_braces": true, "redundant_semicolons": true,
	"map_unit_fn": true,
}

// lintNames returns the plain lint names an attribute like deny(a, b)
// names (tool lints such as clippy::x are left out).
func lintNames(a syntax.Attr) []string {
	var out []string
	toks := a.Tokens
	for i, t := range toks {
		if t.Kind != syntax.Ident {
			continue
		}
		if i > 0 && toks[i-1].Is("::") || i+1 < len(toks) && toks[i+1].Is("::") {
			continue
		}
		out = append(out, t.Text)
	}
	return out
}

// lintDenied reports whether lint is an error at the current position:
// the crate attributes, then the attributes of the enclosing items, then
// extra (statement-level) attribute lists, the last matching one winning
// (a forbid cannot be relaxed).
func (ck *checker) lintDenied(lint string, extra ...[]syntax.Attr) bool {
	return ck.lintLevelDeny(lint, false, extra...)
}

// lintGroupContains reports whether lint group name includes lint.
func lintGroupContains(group, lint string) bool {
	switch group {
	case "unused":
		return unusedGroup[lint]
	case "nonstandard_style":
		return styleLints[lint]
	case "rust_2024_compatibility":
		return lint == "unsafe_attr_outside_unsafe" || lint == "tail_expr_drop_order" || lint == "rust_2024_prelude_collisions" || lint == "static_mut_refs" || lint == "unsafe_op_in_unsafe_fn" || lint == "missing_unsafe_on_extern" || lint == "impl_trait_overcaptures" || lint == "deprecated_safe_2024"
	case "refining_impl_trait":
		return lint == "refining_impl_trait_reachable" || lint == "refining_impl_trait_internal"
	case "rust_2021_compatibility":
		return lint == "rust_2021_incompatible_closure_captures" || lint == "rust_2021_prelude_collisions" || lint == "rust_2021_prefixes_incompatible_syntax" || lint == "rust_2021_incompatible_or_patterns" || lint == "ellipsis_inclusive_range_patterns" || lint == "bare_trait_objects"
	case "rust_2018_compatibility":
		return lint == "absolute_paths_not_starting_with_crate" || lint == "anonymous_parameters" || lint == "bare_trait_objects" || lint == "ellipsis_inclusive_range_patterns" || lint == "keyword_idents" || lint == "keyword_idents_2018" || lint == "tyvar_behind_raw_pointer"
	case "rust_2018_idioms":
		return lint == "bare_trait_objects" || lint == "ellipsis_inclusive_range_patterns" || lint == "elided_lifetimes_in_paths" || lint == "explicit_outlives_requirements" || lint == "unused_extern_crates"
	case "unknown_or_malformed_diagnostic_attributes":
		return lint == "unknown_diagnostic_attributes" || lint == "malformed_diagnostic_attributes" || lint == "malformed_diagnostic_format_literals" || lint == "misplaced_diagnostic_attributes"
	case "future_incompatible":
		return lint == "ill_formed_attribute_input" || lint == "bare_trait_objects" || lint == "anonymous_parameters" || lint == "ellipsis_inclusive_range_patterns" || lint == "absolute_paths_not_starting_with_crate" || lint == "coherence_leak_check" || lint == "semicolon_in_expressions_from_macros" || lint == "invalid_doc_attributes" || lint == "ambiguous_associated_items" || lint == "macro_expanded_macro_exports_accessed_by_absolute_paths"
	case "rustdoc::all":
		return strings.HasPrefix(lint, "rustdoc::")
	case "temporary_cstring_as_ptr":
		return lint == "dangling_pointers_from_temporaries"
	case "let_underscore":
		return lint == "let_underscore_drop" || lint == "let_underscore_lock"
	}
	return false
}

// lintLevelDeny is lintDenied for a lint whose default level is deny when
// byDefault is set (overflowing_literals, ...).
func (ck *checker) lintLevelDeny(lint string, byDefault bool, extra ...[]syntax.Attr) bool {
	denied, forbidden := byDefault, false
	apply := func(attrs []syntax.Attr) {
		for _, a := range attrs {
			level := a.Path
			switch level {
			case "deny", "forbid", "allow", "warn", "expect":
			default:
				continue
			}
			for _, n := range lintNames(a) {
				// The `warnings` group covers lints at warn level, not the
				// deny-by-default ones.
				if n != lint && (n != "warnings" || byDefault) && !lintGroupContains(n, lint) {
					continue
				}
				switch {
				case level == "forbid":
					denied, forbidden = true, true
				case forbidden:
				case level == "deny":
					denied = true
				default:
					denied = false
				}
			}
		}
	}
	apply(ck.crateAttrs)
	for _, attrs := range ck.lintAttrs {
		apply(attrs)
	}
	for _, attrs := range extra {
		apply(attrs)
	}
	return denied
}

// lintAllowByDefaultDenied reports whether an allow-by-default lint (such as
// missing_copy_implementations) is denied. Unlike warn-by-default lints,
// `deny(warnings)` only promotes it to an error if it was also set to `warn`.
func (ck *checker) lintAllowByDefaultDenied(lint string, extra ...[]syntax.Attr) bool {
	level := "allow"
	warningsDenied := false
	apply := func(attrs []syntax.Attr) {
		for _, a := range attrs {
			act := a.Path
			switch act {
			case "deny", "forbid", "allow", "warn", "expect":
			default:
				continue
			}
			for _, n := range lintNames(a) {
				if n == "warnings" {
					warningsDenied = act == "deny" || act == "forbid"
					continue
				}
				if n != lint && !lintGroupContains(n, lint) {
					continue
				}
				if level == "forbid" {
					continue
				}
				level = act
			}
		}
	}
	apply(ck.crateAttrs)
	for _, attrs := range ck.lintAttrs {
		apply(attrs)
	}
	for _, attrs := range extra {
		apply(attrs)
	}
	return level == "deny" || level == "forbid" || (level == "warn" && warningsDenied)
}

// lintAllowed reports whether lint is certainly allowed at the current
// position: the last attribute naming it (or the `unused` group for its
// members) is an `allow` and none forbids it. `warnings` and `expect` are
// not judged.
func (ck *checker) lintAllowed(lint string, extra ...[]syntax.Attr) bool {
	allowed, forbidden := false, false
	apply := func(attrs []syntax.Attr) {
		for _, a := range attrs {
			for _, n := range lintNames(a) {
				if n != lint && !(n == "unused" && unusedGroup[lint]) {
					continue
				}
				switch a.Path {
				case "forbid":
					allowed, forbidden = false, true
				case "allow":
					allowed = !forbidden
				case "deny", "warn", "expect":
					allowed = false
				}
			}
		}
	}
	apply(ck.crateAttrs)
	for _, attrs := range ck.lintAttrs {
		apply(attrs)
	}
	for _, attrs := range extra {
		apply(attrs)
	}
	return allowed
}

// codedErrsSince reports whether an error with a code (a type, borrow or
// resolution error, not a lint) was reported after the first n errors.
func (ck *checker) codedErrsSince(n int) bool {
	for _, e := range ck.errs[n:] {
		if e.Code != "" {
			return true
		}
	}
	return false
}

// withLintAttrs runs f with attrs as the innermost item lint attributes.
func (ck *checker) withLintAttrs(attrs []syntax.Attr, f func()) {
	ck.lintAttrs = append(ck.lintAttrs, attrs)
	defer func() { ck.lintAttrs = ck.lintAttrs[:len(ck.lintAttrs)-1] }()
	f()
}

// stmtAttrs returns the outer attributes written on statement s.
func stmtAttrs(s syntax.Stmt) []syntax.Attr {
	switch s := s.(type) {
	case *syntax.LetStmt:
		return s.Attrs
	case *syntax.ExprStmt:
		return s.Attrs
	case *syntax.MacroStmt:
		return s.Attrs
	}
	return nil
}

// unreachableLint reports the first statement after a diverging one; it
// returns false for statements that are not code (items, empty ones), so
// the next statement is considered instead.
func (ck *checker) unreachableLint(s syntax.Stmt, last bool) bool {
	pos := syntax.Pos{}
	what := "statement"
	switch s := s.(type) {
	case *syntax.LetStmt:
		if !ck.in.cfgAttrs(s.Attrs) {
			return false
		}
		pos = s.Pos
	case *syntax.ExprStmt:
		pos = startPos(s.Expr)
		if last && !s.Semi {
			what = "expression"
		}
	case *syntax.MacroStmt:
		if !ck.in.cfgAttrs(s.Attrs) {
			return false
		}
		pos = s.Mac.Pos
	default:
		return false
	}
	ck.fnUnreachable = true
	if ck.lintDenied("unreachable_code") {
		ck.errorf(pos, "", "unreachable %s", what)
	}
	return true
}

// fnLints runs the body lints of a function: while_true and
// unused_variables.
func (ck *checker) fnLints(sig *syntax.FnSig, body *syntax.BlockExpr) {
	if body == nil {
		return
	}
	ck.parensLint(body)
	whileTrue := ck.lintDenied("while_true")
	unusedVars := ck.lintDenied("unused_variables") && !ck.fnUnreachable
	if !whileTrue && !unusedVars {
		return
	}
	type binding struct {
		p     *syntax.IdentPat
		attrs []syntax.Attr
	}
	var binds []binding
	extra := map[*syntax.IdentPat][]syntax.Attr{}
	mentioned := map[string]bool{}
	var strs []string
	// addPat records the lint attributes in force for each binding of p:
	// the statement's (let, arm, parameter) and those of enclosing struct
	// pattern fields.
	var addPat func(p syntax.Pat, attrs []syntax.Attr)
	addPat = func(p syntax.Pat, attrs []syntax.Attr) {
		visitSyntax(p, func(n any) bool {
			switch n := n.(type) {
			case *syntax.IdentPat:
				extra[n] = attrs
			case *syntax.StructPat:
				for _, f := range n.Fields {
					addPat(f.Pat, append(append([]syntax.Attr(nil), attrs...), f.Attrs...))
				}
				return false
			}
			return true
		})
	}
	for _, p := range sig.Params {
		addPat(p.Pat, p.Attrs)
		visitSyntax(p.Pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok {
				binds = append(binds, binding{ip, nil})
			}
			return true
		})
	}
	tokens := func(toks []syntax.Token) {
		for _, t := range toks {
			switch t.Kind {
			case syntax.Ident:
				mentioned[t.Text] = true
			case syntax.Str:
				strs = append(strs, t.Val)
			}
		}
	}
	visitSyntax(body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.ItemStmt:
			// Nested items cannot use the function's locals, but their
			// tokens are counted anyway (conservative).
			visitSyntax(n.Item, func(m any) bool {
				switch m := m.(type) {
				case *syntax.PathExpr:
					for _, s := range m.Path.Segments {
						mentioned[s.Name] = true
					}
				case *syntax.MacroCall:
					tokens(m.Tokens)
				case *syntax.MacroRulesItem:
					for _, r := range m.Rules {
						tokens(r.Body)
					}
				}
				return true
			})
			return false
		case *syntax.WhileExpr:
			if lit, ok := n.Cond.(*syntax.LitExpr); ok && whileTrue && lit.Kind == syntax.LitBool && lit.Bool && n.Label == "" {
				ck.errorf(n.Pos, "", "denote infinite loops with `loop { ... }`")
			}
		case *syntax.LetStmt:
			addPat(n.Pat, n.Attrs)
		case *syntax.MatchExpr:
			for _, a := range n.Arms {
				addPat(a.Pat, a.Attrs)
			}
		case *syntax.IdentPat:
			binds = append(binds, binding{n, extra[n]})
		case *syntax.PathExpr:
			for _, s := range n.Path.Segments {
				mentioned[s.Name] = true
			}
		case *syntax.MacroCall:
			tokens(n.Tokens)
			return false
		case *syntax.MacroRulesItem:
			for _, r := range n.Rules {
				tokens(r.Body)
			}
		}
		return true
	})
	if !unusedVars {
		return
	}
	seen := map[*syntax.IdentPat]bool{}
	for _, b := range binds {
		p := b.p
		if seen[p] || p.Mark != 0 || strings.HasPrefix(p.Name, "_") || p.Name == "self" || mentioned[p.Name] {
			continue
		}
		seen[p] = true
		if inFormatString(strs, p.Name) || !ck.in.identIsBinding(p, ck.frame()) {
			continue
		}
		if ck.lintDenied("unused_variables", extra[p]) {
			ck.errorf(p.Pos, "", "unused variable: `%s`", p.Name)
		}
	}
}

// parensLint reports parentheses around a whole expression in positions
// where rustc's unused_parens finds them unnecessary. Parentheses rustc
// keeps are not judged: around a jump (`(return)`), around conditions,
// scrutinees and iterators containing struct literals, blocks, closures,
// macros or jumps, and around a tail expression that starts with a
// block-like expression (`({ 0 }) + 1`). Statement attributes count.
func (ck *checker) parensLint(body *syntax.BlockExpr) {
	paren := func(e syntax.Expr, what string, head bool) {
		p, ok := e.(*syntax.ParenExpr)
		if !ok || isJump(p.X) {
			return
		}
		if head {
			keep := false
			visitSyntax(p.X, func(n any) bool {
				switch n.(type) {
				case *syntax.StructExpr, *syntax.BlockExpr, *syntax.ClosureExpr, *syntax.MacroCall,
					*syntax.ReturnExpr, *syntax.BreakExpr, *syntax.ContinueExpr, *syntax.YieldExpr:
					keep = true
				}
				return !keep
			})
			if keep {
				return
			}
		}
		ck.errorf(p.Pos, "", "unnecessary parentheses around %s", what)
	}
	if n := len(body.Stmts); n > 0 {
		if es, ok := body.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi && ck.lintDenied("unused_parens", es.Attrs) {
			if p, ok := es.Expr.(*syntax.ParenExpr); ok && !blockLikeExpr(leftmost(p.X)) {
				paren(es.Expr, "block return value", false)
			}
		}
	}
	visitSyntax(body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.ItemStmt, *syntax.MacroCall:
			return false
		case *syntax.ExprStmt:
			return ck.lintDenied("unused_parens", n.Attrs)
		case *syntax.MacroStmt:
			return false
		case *syntax.LetStmt:
			if !ck.in.cfgAttrs(n.Attrs) || !ck.lintDenied("unused_parens", n.Attrs) {
				return false
			}
			if n.Init != nil && n.Else == nil {
				paren(n.Init, "assigned value", false)
			}
		case *syntax.IfExpr:
			if ck.lintDenied("unused_parens") {
				paren(n.Cond, "`if` condition", true)
			}
		case *syntax.WhileExpr:
			if ck.lintDenied("unused_parens") {
				paren(n.Cond, "`while` condition", true)
			}
		case *syntax.MatchExpr:
			if ck.lintDenied("unused_parens") {
				paren(n.X, "`match` scrutinee expression", true)
				for _, arm := range n.Arms {
					if ck.lintDenied("unused_parens", arm.Attrs) {
						paren(arm.Body, "match arm expression", false)
					}
				}
			}
		case *syntax.ForExpr:
			if ck.lintDenied("unused_parens") {
				paren(n.Iter, "`for` iterator expression", true)
			}
		case *syntax.ReturnExpr:
			if n.X != nil && ck.lintDenied("unused_parens") {
				paren(n.X, "`return` value", false)
			}
		case *syntax.CallExpr:
			if ck.lintDenied("unused_parens") {
				for _, a := range n.Args {
					paren(a, "function argument", false)
				}
			}
		case *syntax.MethodCallExpr:
			if ck.lintDenied("unused_parens") {
				for _, a := range n.Args {
					paren(a, "function argument", false)
				}
			}
		case *syntax.IndexExpr:
			if ck.lintDenied("unused_parens") {
				paren(n.Index, "index expression", false)
			}
		case *syntax.ClosureExpr:
			if ck.lintDenied("unused_parens") {
				paren(n.Body, "closure body", false)
			}
		}
		return true
	})
}

func isJump(e syntax.Expr) bool {
	switch e.(type) {
	case *syntax.ReturnExpr, *syntax.BreakExpr, *syntax.ContinueExpr, *syntax.YieldExpr:
		return true
	}
	return false
}

// leftmost returns the expression an expression's source text starts with.
func leftmost(e syntax.Expr) syntax.Expr {
	for {
		switch x := e.(type) {
		case *syntax.BinaryExpr:
			e = x.L
		case *syntax.AssignExpr:
			e = x.L
		case *syntax.MethodCallExpr:
			e = x.Recv
		case *syntax.FieldExpr:
			e = x.X
		case *syntax.IndexExpr:
			e = x.X
		case *syntax.CallExpr:
			e = x.Fn
		case *syntax.CastExpr:
			e = x.X
		case *syntax.TryExpr:
			e = x.X
		case *syntax.AwaitExpr:
			e = x.X
		case *syntax.RangeExpr:
			if x.Lo == nil {
				return e
			}
			e = x.Lo
		default:
			return e
		}
	}
}

// blockLikeExpr reports whether e is a block-like expression (one that
// ends a statement in statement position).
func blockLikeExpr(e syntax.Expr) bool {
	switch e.(type) {
	case *syntax.BlockExpr, *syntax.IfExpr, *syntax.MatchExpr, *syntax.LoopExpr, *syntax.WhileExpr, *syntax.ForExpr:
		return true
	}
	return false
}

// inFormatString reports whether name may be an inline format argument
// (`{name}`, `{name:?}`) of one of the string literals.
func inFormatString(strs []string, name string) bool {
	for _, s := range strs {
		if strings.Contains(s, "{"+name) {
			return true
		}
	}
	return false
}

// sourceLints runs the lints decided by counting the identifiers of the
// source: dead_code for private items whose name occurs only once (their
// declaration), and unused_imports.
func (ck *checker) sourceLints(f *syntax.File) {
	if ck.in.g.src == "" {
		return
	}
	toks, err := syntax.Lex(ck.in.g.file, ck.in.g.src, ck.in.g.edition)
	if err != nil {
		return
	}
	ck.keywordIdents(toks)
	ck.lifetimeLints(toks)
	count := map[string]int{}
	pos := map[string]syntax.Pos{}
	var strs []string
	for _, t := range toks {
		switch t.Kind {
		case syntax.Ident:
			count[t.Text]++
			pos[t.Text] = t.Pos
		case syntax.Str:
			strs = append(strs, t.Val)
		}
	}
	dead := func(name string, vis syntax.Vis) bool {
		return !vis.Pub && !strings.HasPrefix(name, "_") && count[name] == 1 && !inFormatString(strs, name)
	}
	dl := ck.liveItems(f)
	// unreached reports whether module-level item it is never reached from
	// live code (see liveItems); its name position is returned as well.
	unreached := func(it syntax.Item, name string) bool {
		if strings.HasPrefix(name, "_") || inFormatString(strs, name) || !dl.dead(it) {
			return false
		}
		pos[name] = namePosAfter(toks, it.ItemPos(), name)
		return pos[name].Line > 0
	}
	members := collectMemberUses(f)
	var items func(items []syntax.Item, root, exported bool)
	var body func(b *syntax.BlockExpr)
	report := func(kind, name, verb string) {
		if ck.lintDenied("dead_code") {
			ck.errorf(pos[name], "", "%s `%s` is never %s", kind, name, verb)
		}
	}
	items = func(list []syntax.Item, root, exported bool) {
		for _, it := range list {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) || hasAttr(attrs, "test") || hasAttr(attrs, "bench") ||
				hasAttr(attrs, "no_mangle") || hasAttr(attrs, "export_name") || hasAttr(attrs, "used") {
				continue
			}
			ck.withLintAttrs(attrs, func() {
				switch it := it.(type) {
				case *syntax.FnItem:
					if (dead(it.Name, it.Vis) || unreached(it, it.Name)) && !(root && it.Name == "main") && it.Sig.ABI == "" {
						report("function", it.Name, "used")
					}
					body(it.Body)
				case *syntax.StructItem:
					if dead(it.Name, it.Vis) || unreached(it, it.Name) {
						if it.Union {
							report("union", it.Name, "used")
						} else {
							report("struct", it.Name, "constructed")
						}
					} else {
						ck.deadFields(it, members, exported)
					}
				case *syntax.EnumItem:
					if dead(it.Name, it.Vis) || unreached(it, it.Name) {
						report("enum", it.Name, "used")
					} else {
						ck.deadVariants(it, members)
					}
				case *syntax.ConstItem:
					if dead(it.Name, it.Vis) || unreached(it, it.Name) {
						report("constant", it.Name, "used")
					}
					body(blockOf(it.Value))
				case *syntax.StaticItem:
					if dead(it.Name, it.Vis) || unreached(it, it.Name) {
						report("static", it.Name, "used")
					}
				case *syntax.TypeAliasItem:
					if dead(it.Name, it.Vis) || unreached(it, it.Name) {
						report("type alias", it.Name, "used")
					}
				case *syntax.TraitItem:
					if unreached(it, it.Name) {
						report("trait", it.Name, "used")
					}
				case *syntax.ImplItem:
					if it.Trait != nil {
						return
					}
					// rustc reports the dead items of one impl block together,
					// at the first of them.
					grouped := false
					for _, sub := range it.Items {
						sa := itemAttrs(sub)
						if !ck.in.cfgAttrs(sa) {
							continue
						}
						ck.withLintAttrs(sa, func() {
							switch m := sub.(type) {
							case *syntax.FnItem:
								if (dead(m.Name, m.Vis) || unreached(m, m.Name)) && !grouped {
									kind := "associated function"
									if m.Sig.SelfParam != nil {
										kind = "method"
									}
									report(kind, m.Name, "used")
									grouped = true
								}
								body(m.Body)
							case *syntax.ConstItem:
								if (dead(m.Name, m.Vis) || unreached(m, m.Name)) && !grouped {
									report("associated constant", m.Name, "used")
									grouped = true
								}
							}
						})
					}
				case *syntax.ModItem:
					if it.Inline {
						items(it.Items, false, exported && it.Vis.Pub && it.Vis.Scope == "")
					}
				}
			})
		}
	}
	// Items declared inside statements see the statements' attributes.
	var walk func(root any)
	walk = func(root any) {
		visitSyntax(root, func(n any) bool {
			switch n := n.(type) {
			case *syntax.ItemStmt:
				items([]syntax.Item{n.Item}, false, false)
				return false
			case *syntax.LetStmt:
				if len(n.Attrs) > 0 {
					if ck.in.cfgAttrs(n.Attrs) {
						ck.withLintAttrs(n.Attrs, func() {
							if n.Init != nil {
								walk(n.Init)
							}
							if n.Else != nil {
								walk(n.Else)
							}
						})
					}
					return false
				}
			case *syntax.ExprStmt:
				if len(n.Attrs) > 0 {
					ck.withLintAttrs(n.Attrs, func() { walk(n.Expr) })
					return false
				}
			}
			return true
		})
	}
	body = func(b *syntax.BlockExpr) {
		if b != nil {
			walk(b)
		}
	}
	items(f.Items, true, true)
	ck.unusedImports(f, count, strs)
	ck.styleLints(f, toks)
	ck.lintExtra(f, toks)
}

// namePosAfter returns the position of the first identifier token name at
// or after pos (an item's name after its start).
func namePosAfter(toks []syntax.Token, pos syntax.Pos, name string) syntax.Pos {
	i := sort.Search(len(toks), func(i int) bool {
		p := toks[i].Pos
		return p.Line > pos.Line || p.Line == pos.Line && p.Col >= pos.Col
	})
	for ; i < len(toks); i++ {
		if toks[i].Kind == syntax.Ident && toks[i].Text == name {
			return toks[i].Pos
		}
	}
	return syntax.Pos{}
}

// unusedImports reports imports of the crate root whose name occurs only
// once in the source (the import itself). Traits are not judged: their
// methods are used without naming them.
func (ck *checker) unusedImports(f *syntax.File, count map[string]int, strs []string) {
	scopes := importScopes(f)
	for _, u := range ck.in.g.uses {
		if u.glob || u.item == nil || (u.item.Vis.Pub && u.item.Vis.Scope == "") || u.mod == nil || u.mod.Crate != ck.in.g.main || u.mod.File != ck.in.g.file || strings.HasPrefix(u.path[0], "$") {
			continue
		}
		name := u.rename
		if name == "" {
			name = u.path[len(u.path)-1]
		}
		if name == "_" || name == "" || inFormatString(strs, name) {
			continue
		}
		// Named nowhere else in the source, or not by the code of the
		// module the import is in (its items, nested modules and the
		// crate's macro definitions).
		if count[name] != 1 {
			used, ok := scopes.mentions(u.item)[name]
			if !ok || used {
				continue
			}
		}
		if !ck.in.cfgAttrs(u.item.Attrs) {
			continue
		}
		trait, resolved := false, false
		ck.quiet(func() {
			ir := &importRef{Path: u.path, From: u.mod}
			t := ck.in.resolveImport(ir, nsType)
			_, trait = t.(*TraitDef)
			resolved = t != nil || ck.in.resolveImport(ir, nsValue) != nil
		})
		if trait || !resolved {
			continue
		}
		// Lint levels of the enclosing modules apply, then the item's own.
		denied := false
		var under func(i int)
		mods := scopes.modsOf[u.item]
		under = func(i int) {
			if i == len(mods) {
				denied = ck.lintDenied("unused_imports", u.item.Attrs)
				return
			}
			ck.withLintAttrs(append(append([]syntax.Attr(nil), mods[i].Attrs...), mods[i].InnerAttrs...), func() { under(i + 1) })
		}
		under(0)
		if denied {
			ck.errorf(u.leaf, "", "unused import: `%s`", strings.Join(u.path, "::"))
		}
	}
}

// importScope holds, per module of the main file, the names its code
// mentions (see unusedImports).
type importScope struct {
	listOf map[*syntax.UseItem][]syntax.Item
	modsOf map[*syntax.UseItem][]*syntax.ModItem // enclosing modules, outermost first
	cache  map[*syntax.UseItem]map[string]bool
	macros map[string]bool // identifiers of every macro definition
	bail   bool
}

func importScopes(f *syntax.File) *importScope {
	s := &importScope{listOf: map[*syntax.UseItem][]syntax.Item{}, modsOf: map[*syntax.UseItem][]*syntax.ModItem{}, cache: map[*syntax.UseItem]map[string]bool{}, macros: map[string]bool{}}
	var walk func(list []syntax.Item, mods []*syntax.ModItem)
	walk = func(list []syntax.Item, mods []*syntax.ModItem) {
		for _, it := range list {
			switch it := it.(type) {
			case *syntax.UseItem:
				s.listOf[it] = list
				s.modsOf[it] = mods
			case *syntax.ModItem:
				if !it.Inline {
					s.bail = true
				}
				walk(it.Items, append(mods[:len(mods):len(mods)], it))
			case *syntax.MacroRulesItem, *syntax.Macro2Item:
				sc, un := mentionedNames(it)
				for _, n := range append(sc, un...) {
					s.macros[n] = true
				}
			}
		}
	}
	walk(f.Items, nil)
	return s
}

// mentions returns, for the module holding use item u, a set whose entry
// for a name is present with value "mentioned"; nil when unknown (the
// crate has out-of-line modules).
func (s *importScope) mentions(u *syntax.UseItem) map[string]bool {
	if s.bail {
		return nil
	}
	list, ok := s.listOf[u]
	if !ok {
		return nil
	}
	if m, ok := s.cache[u]; ok {
		return m
	}
	m := map[string]bool{}
	for n := range s.macros {
		m[n] = true
	}
	for _, it := range list {
		if ui, ok := it.(*syntax.UseItem); ok {
			// Another import naming this one by its first segment
			// (`use a::b; use b::c;`).
			prefixes(ui.Tree, func(n string) { m[n] = true })
			continue
		}
		sc, un := mentionedNames(it)
		for _, n := range sc {
			m[n] = true
		}
		for _, n := range un {
			m[n] = true
		}
	}
	// Present-but-false entries mark names the module does not mention.
	out := map[string]bool{}
	for _, it := range list {
		if ui, ok := it.(*syntax.UseItem); ok {
			leaves(ui.Tree, func(n string) { out[n] = m[n] })
		}
	}
	for _, it := range list {
		if ui, ok := it.(*syntax.UseItem); ok {
			s.cache[ui] = out
		}
	}
	return out
}

// prefixes calls f with the first segment of every path in use tree t that
// imports something under it (not `use x;` itself).
func prefixes(t *syntax.UseTree, f func(string)) {
	if len(t.Path) > 1 || len(t.Path) == 1 && (t.Glob || len(t.Children) > 0) {
		f(t.Path[0])
		return
	}
	for _, c := range t.Children {
		prefixes(c, f)
	}
}

// leaves calls f with the name each import of use tree t binds.
func leaves(t *syntax.UseTree, f func(string)) {
	if len(t.Children) > 0 || t.Glob {
		for _, c := range t.Children {
			leaves(c, f)
		}
		return
	}
	switch {
	case t.Rename != "":
		f(t.Rename)
	case len(t.Path) > 0:
		f(t.Path[len(t.Path)-1])
	}
}

// blockOf returns e when it is a block expression (nil otherwise).
func blockOf(e syntax.Expr) *syntax.BlockExpr {
	b, _ := e.(*syntax.BlockExpr)
	return b
}

// unreachableArms reports match arms (or alternatives) that certainly
// cannot match: every arm after an unguarded catch-all, and a literal or
// path pattern repeating an alternative of an earlier unguarded arm.
func (ck *checker) unreachableArms(e *syntax.MatchExpr) {
	if !ck.lintDenied("unreachable_patterns") {
		return
	}
	caught := false
	seen := map[string]bool{}
	for _, arm := range e.Arms {
		if !ck.in.cfgAttrs(arm.Attrs) {
			continue
		}
		report := func(p syntax.Pat) {
			if pos := patStart(p); pos.Line > 0 && ck.lintDenied("unreachable_patterns", arm.Attrs) {
				ck.errorf(pos, "", "unreachable pattern")
			}
		}
		if caught {
			report(arm.Pat)
			continue
		}
		var keys []string
		for _, alt := range orAlts(arm.Pat) {
			k := ck.patKey(alt)
			if k != "" && seen[k] {
				report(alt)
			}
			keys = append(keys, k)
		}
		if arm.Guard != nil {
			continue
		}
		for _, k := range keys {
			if k != "" {
				seen[k] = true
			}
		}
		if ck.catchAll(arm.Pat) {
			caught = true
		}
	}
}

// orAlts flattens the alternatives of an or-pattern.
func orAlts(p syntax.Pat) []syntax.Pat {
	switch p := p.(type) {
	case *syntax.OrPat:
		var out []syntax.Pat
		for _, a := range p.Alts {
			out = append(out, orAlts(a)...)
		}
		return out
	case *syntax.ParenPat:
		return orAlts(p.Elem)
	}
	return []syntax.Pat{p}
}

// catchAll reports whether p matches every value of its type.
func (ck *checker) catchAll(p syntax.Pat) bool {
	switch p := p.(type) {
	case *syntax.WildPat:
		return true
	case *syntax.ParenPat:
		return ck.catchAll(p.Elem)
	case *syntax.IdentPat:
		if p.Sub != nil {
			return ck.catchAll(p.Sub)
		}
		return ck.in.identIsBinding(p, ck.frame())
	case *syntax.TuplePat:
		for _, e := range p.Elems {
			if _, rest := e.(*syntax.RestPat); !rest && !ck.catchAll(e) {
				return false
			}
		}
		return true
	case *syntax.OrPat:
		for _, a := range p.Alts {
			if ck.catchAll(a) {
				return true
			}
		}
	}
	return false
}

// patKey identifies a literal or path pattern ("" for other patterns).
// A single identifier naming a unit variant, unit struct or constant is a
// path pattern.
func (ck *checker) patKey(p syntax.Pat) string {
	switch p := p.(type) {
	case *syntax.LitPat:
		switch l := p.Lit.(type) {
		case *syntax.LitExpr:
			return "lit:" + l.Text + l.Suffix
		case *syntax.UnaryExpr:
			if v, ok := l.X.(*syntax.LitExpr); ok && l.Op == "-" {
				return "lit:-" + v.Text + v.Suffix
			}
		}
	case *syntax.PathPat:
		if p.Path.QSelf == nil {
			return "path:" + pathText(p.Path)
		}
	case *syntax.IdentPat:
		if p.Sub == nil && !p.ByRef && !p.Mut && !ck.in.identIsBinding(p, ck.frame()) {
			return "path:" + p.Name
		}
	}
	return ""
}

// patStart returns the position of the start of p, when known.
func patStart(p syntax.Pat) syntax.Pos {
	switch p := p.(type) {
	case *syntax.WildPat:
		return p.Pos
	case *syntax.IdentPat:
		return p.Pos
	case *syntax.LitPat:
		return startPos(p.Lit)
	case *syntax.PathPat:
		return p.Path.Pos
	case *syntax.TupleStructPat:
		return p.Path.Pos
	case *syntax.TuplePat:
		return p.Pos
	case *syntax.RefPat:
		return p.Pos
	case *syntax.StructPat:
		return p.Path.Pos
	case *syntax.SlicePat:
		return p.Pos
	case *syntax.BoxPat:
		return p.Pos
	case *syntax.ParenPat:
		return patStart(p.Elem)
	case *syntax.RangePat:
		if p.Lo != nil {
			return startPos(p.Lo)
		}
	case *syntax.OrPat:
		if len(p.Alts) > 0 {
			return patStart(p.Alts[0])
		}
	}
	return syntax.Pos{}
}

// mustUse reports a call statement discarding a value rustc's
// unused_must_use requires to be used: a Result, a user type marked
// #[must_use], or the result of a user fn marked #[must_use].
func (ck *checker) mustUse(s *syntax.ExprStmt, t *Ty) {
	if !ck.lintDenied("unused_must_use", s.Attrs) {
		return
	}
	pos := startPos(s.Expr)
	var fnPath *syntax.Path
	switch e := s.Expr.(type) {
	case *syntax.RefExpr:
		ck.errorf(pos, "", "unused borrow that must be used")
		return
	case *syntax.BinaryExpr:
		if e.Op == "&&" || e.Op == "||" {
			ck.errorf(pos, "", "unused logical operation that must be used")
		}
		return
	case *syntax.CallExpr:
		if pe, ok := e.Fn.(*syntax.PathExpr); ok {
			fnPath = pe.Path
		}
	case *syntax.MethodCallExpr:
	default:
		return
	}
	if fnPath != nil {
		var fd *FnDef
		ck.quiet(func() { fd, _ = ck.in.resolvePathIn(fnPath, nsValue, ck.mod, nil).(*FnDef) })
		if fd != nil && fd.Item != nil && fd.Mod != nil && fd.Mod.Crate == ck.in.g.main {
			if hasAttr(fd.Item.Attrs, "must_use") {
				ck.errorf(pos, "", "unused return value of `%s` that must be used", fd.Name)
				return
			}
			// RPIT returning `impl MustUseTrait` (e.g. Iterator or user #[must_use] trait).
			if it, ok := fd.Item.Sig.Ret.(*syntax.ImplTraitType); ok {
				if tn := ck.mustUseTraitInBounds(it.Bounds); tn != "" {
					ck.errorf(pos, "", "unused implementer of `%s` that must be used", tn)
					return
				}
			}
		}
	}
	if !t.known() {
		return
	}
	if msg := ck.mustUseTypeMsg(t); msg != "" {
		ck.errorf(pos, "", "%s", msg)
	}
}

func (ck *checker) mustUseTypeMsg(t *Ty) string {
	if !t.known() {
		return ""
	}
	switch {
	case t.Def == resultDef:
		return "unused `Result` that must be used"
	case t.Def.Mod != nil && t.Def.Mod.Crate == ck.in.g.main && t.Def.Item != nil && hasAttr(itemAttrs(t.Def.Item), "must_use"):
		return "unused `" + t.Def.Name + "` that must be used"
	case t.Def == arrayDef && len(t.Args) >= 1 && ck.mustUseTypeMsg(t.Args[0]) != "":
		return "unused array of `" + t.Args[0].Def.Name + "` that must be used"
	case t.Def == tupleDef:
		for i, a := range t.Args {
			if a.known() && ck.mustUseTypeMsg(a) != "" {
				return "unused `" + a.Def.Name + "` in tuple element " + string(rune('0'+i)) + " that must be used"
			}
		}
	case t.Def.Name == "Pin" && len(t.Args) == 1 && t.Args[0].known() && ck.mustUseTypeMsg(t.Args[0]) != "":
		return "unused pinned `" + t.Args[0].Def.Name + "` that must be used"
	}
	return ""
}

func (ck *checker) mustUseTraitInBounds(bounds []syntax.Bound) string {
	for _, b := range bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1].Name
		if last == "Iterator" || last == "Future" {
			return last
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil) })
		if td, ok := ent.(*TraitDef); ok && td.Item != nil {
			if hasAttr(td.Item.Attrs, "must_use") {
				return td.Name
			}
			// Check supertraits of user trait.
			if sup := ck.mustUseTraitInBounds(td.Item.Supertraits); sup != "" {
				return sup
			}
		}
	}
	return ""
}

// styleLints are the lints of rustc's nonstandard_style group.
var styleLints = map[string]bool{"non_camel_case_types": true, "non_snake_case": true, "non_upper_case_globals": true}

// isCamelCase, isSnakeCase and hasLower follow rustc's definitions.
func isCamelCase(name string) bool {
	name = strings.Trim(name, "_")
	if name == "" {
		return true
	}
	rs := []rune(name)
	if unicode.IsLower(rs[0]) || strings.Contains(name, "__") {
		return false
	}
	hasCase := func(r rune) bool { return unicode.IsLower(r) || unicode.IsUpper(r) }
	for i := 0; i+1 < len(rs); i++ {
		if hasCase(rs[i]) && rs[i+1] == '_' || hasCase(rs[i+1]) && rs[i] == '_' {
			return false
		}
	}
	return true
}

func isSnakeCase(name string) bool {
	name = strings.Trim(strings.TrimLeft(name, "'"), "_")
	allowUnderscore := true
	for _, r := range name {
		switch {
		case r == '_':
			if !allowUnderscore {
				return false
			}
			allowUnderscore = false
		case unicode.IsUpper(r):
			return false
		default:
			allowUnderscore = true
		}
	}
	return true
}

func hasLower(name string) bool { return strings.IndexFunc(name, unicode.IsLower) >= 0 }

// styleLints reports names that break rustc's naming conventions.
// Positions come from the source tokens: the first identifier token
// spelling the name at or after the item's start.
func (ck *checker) styleLints(f *syntax.File, toks []syntax.Token) {
	if !ck.lintDenied("non_camel_case_types") && !ck.lintDenied("non_snake_case") && !ck.lintDenied("non_upper_case_globals") &&
		len(ck.in.g.src) > 0 && !strings.Contains(ck.in.g.src, "non_") && !strings.Contains(ck.in.g.src, "nonstandard_style") {
		return // no attribute anywhere can enable these lints
	}
	nameAt := func(from syntax.Pos, name string) syntax.Pos {
		for _, t := range toks {
			if t.Kind == syntax.Ident && t.Text == name && (t.Pos.Line > from.Line || t.Pos.Line == from.Line && t.Pos.Col >= from.Col) {
				return t.Pos
			}
		}
		return syntax.Pos{}
	}
	report := func(lint string, pos syntax.Pos, format string, args ...any) {
		if pos.Line > 0 && ck.lintDenied(lint) {
			ck.errorf(pos, "", format, args...)
		}
	}
	camel := func(kind, name string, from syntax.Pos) {
		if !isCamelCase(name) {
			report("non_camel_case_types", nameAt(from, name), "%s `%s` should have an upper camel case name", kind, name)
		}
	}
	snake := func(kind, name string, pos syntax.Pos) {
		if !isSnakeCase(name) {
			report("non_snake_case", pos, "%s `%s` should have a snake case name", kind, name)
		}
	}
	upper := func(kind, name string, from syntax.Pos) {
		if name != "_" && hasLower(name) {
			report("non_upper_case_globals", nameAt(from, name), "%s `%s` should have an upper case name", kind, name)
		}
	}
	typeParams := func(g *syntax.Generics, from syntax.Pos) {
		for _, p := range g.Params {
			switch p.Kind {
			case syntax.TypeParam:
				camel("type parameter", p.Name, from)
			case syntax.LifetimeParam:
				if p.Name != "" && p.Name != "'static" && p.Name != "'_" {
					ln := strings.TrimPrefix(p.Name, "'")
					if !isSnakeCase(ln) {
						report("non_snake_case", p.Pos, "lifetime `%s` should have a snake case name", p.Name)
					}
				}
			}
		}
	}
	fields := func(fs []syntax.Field, from syntax.Pos) {
		for _, fd := range fs {
			if fd.Name != "" && ck.in.cfgAttrs(fd.Attrs) {
				ck.withLintAttrs(fd.Attrs, func() { snake("structure field", fd.Name, nameAt(from, fd.Name)) })
			}
		}
	}
	var items func(list []syntax.Item)
	fnBody := func(sig *syntax.FnSig, body *syntax.BlockExpr) {
		var bind func(p syntax.Pat, attrs []syntax.Attr)
		bind = func(p syntax.Pat, attrs []syntax.Attr) {
			visitSyntax(p, func(n any) bool {
				switch n := n.(type) {
				case *syntax.IdentPat:
					if n.Mark == 0 {
						if ck.in.identIsBinding(n, ck.frame()) {
							if !isSnakeCase(n.Name) {
								ck.withLintAttrs(attrs, func() { snake("variable", n.Name, n.Pos) })
							}
						} else if hasLower(n.Name) && n.Name != "_" {
							if _, isConst := ck.in.lookupName(ck.mod, n.Name, nsValue).(*ConstDef); isConst {
								ck.withLintAttrs(attrs, func() {
									report("non_upper_case_globals", n.Pos, "constant in pattern `%s` should have an upper case name", n.Name)
								})
							}
						}
					}
				case *syntax.StructPat:
					for _, fp := range n.Fields {
						if fp.Shorthand {
							continue // named after the field, whose definition decides
						}
						bind(fp.Pat, append(append([]syntax.Attr(nil), attrs...), fp.Attrs...))
					}
					return false
				}
				return true
			})
		}
		for _, p := range sig.Params {
			bind(p.Pat, p.Attrs)
		}
		if body == nil {
			return
		}
		// Statement attributes apply to everything inside the statement,
		// items declared in it included.
		var walk func(root any)
		walk = func(root any) {
			visitSyntax(root, func(n any) bool {
				switch n := n.(type) {
				case *syntax.ItemStmt:
					items([]syntax.Item{n.Item})
					return false
				case *syntax.MacroCall:
					return false
				case *syntax.LetStmt:
					if !ck.in.cfgAttrs(n.Attrs) {
						return false
					}
					ck.withLintAttrs(n.Attrs, func() {
						bind(n.Pat, nil)
						if n.Init != nil {
							walk(n.Init)
						}
						if n.Else != nil {
							walk(n.Else)
						}
					})
					return false
				case *syntax.ExprStmt:
					if len(n.Attrs) > 0 {
						ck.withLintAttrs(n.Attrs, func() { walk(n.Expr) })
						return false
					}
				case *syntax.MatchExpr:
					walk(n.X)
					for _, a := range n.Arms {
						ck.withLintAttrs(a.Attrs, func() {
							bind(a.Pat, nil)
							if a.Guard != nil {
								walk(a.Guard)
							}
							walk(a.Body)
						})
					}
					return false
				case *syntax.ClosureExpr:
					for _, p := range n.Params {
						bind(p.Pat, nil)
					}
				case *syntax.ForExpr:
					bind(n.Pat, nil)
				case *syntax.LetExpr:
					bind(n.Pat, nil)
				}
				return true
			})
		}
		walk(body)
	}
	items = func(list []syntax.Item) {
		for _, it := range list {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) || hasAttr(attrs, "no_mangle") || hasAttr(attrs, "export_name") {
				continue
			}
			ck.withLintAttrs(attrs, func() {
				switch it := it.(type) {
				case *syntax.StructItem:
					camel("type", it.Name, it.Pos)
					typeParams(&it.Generics, it.Pos)
					fields(it.Fields, it.Pos)
				case *syntax.EnumItem:
					camel("type", it.Name, it.Pos)
					typeParams(&it.Generics, it.Pos)
					for _, v := range it.Variants {
						if ck.in.cfgAttrs(v.Attrs) {
							ck.withLintAttrs(v.Attrs, func() {
								camel("variant", v.Name, it.Pos)
								fields(v.Fields, it.Pos)
							})
						}
					}
				case *syntax.TraitItem:
					camel("trait", it.Name, it.Pos)
					typeParams(&it.Generics, it.Pos)
					for _, sub := range it.Items {
						sa := itemAttrs(sub)
						if !ck.in.cfgAttrs(sa) {
							continue
						}
						ck.withLintAttrs(sa, func() {
							switch m := sub.(type) {
							case *syntax.FnItem:
								snake("trait method", m.Name, nameAt(m.Pos, m.Name))
								fnBody(&m.Sig, m.Body)
							case *syntax.ConstItem:
								upper("associated constant", m.Name, m.Pos)
							}
						})
					}
				case *syntax.TypeAliasItem:
					camel("type", it.Name, it.Pos)
				case *syntax.ConstItem:
					upper("constant", it.Name, it.Pos)
				case *syntax.StaticItem:
					upper("static variable", it.Name, it.Pos)
				case *syntax.ModItem:
					snake("module", it.Name, nameAt(it.Pos, it.Name))
					if it.Inline {
						items(it.Items)
					}
				case *syntax.FnItem:
					if it.Sig.ABI == "" {
						snake("function", it.Name, nameAt(it.Pos, it.Name))
					}
					typeParams(&it.Sig.Generics, it.Pos)
					fnBody(&it.Sig, it.Body)
				case *syntax.ImplItem:
					for _, sub := range it.Items {
						sa := itemAttrs(sub)
						if !ck.in.cfgAttrs(sa) {
							continue
						}
						ck.withLintAttrs(sa, func() {
							switch m := sub.(type) {
							case *syntax.FnItem:
								if it.Trait == nil && m.Sig.ABI == "" && !hasAttr(sa, "no_mangle") && !hasAttr(sa, "export_name") {
									snake("method", m.Name, nameAt(m.Pos, m.Name))
								}
								fnBody(&m.Sig, m.Body)
							case *syntax.ConstItem:
								if it.Trait == nil {
									upper("associated constant", m.Name, m.Pos)
								}
							}
						})
					}
				}
			})
		}
	}
	items(f.Items)
}

// overflowingLits reports integer literals whose value does not fit their
// inferred type (overflowing_literals, an error by default). Literals whose
// type stayed an inference variable are not judged.
func (in *inferer) overflowingLits() {
	for _, l := range in.lits {
		t := find(l.t)
		if t.k != tCon || t.def == nil || t.def.Kind != TDPrim {
			continue
		}
		if l.e.Kind == syntax.LitFloat {
			// A float literal that parses to infinity in its type.
			f := l.e.F
			inf := l.e.FOK && (math.IsInf(f, 0) || t.def == f32Def && math.IsInf(float64(float32(f)), 0))
			if inf && in.ck.lintLevelDeny("overflowing_literals", true) {
				in.ck.errorf(l.pos, "", "literal out of range for `%s`", t.def.Name)
			}
			continue
		}
		k := t.def.IntK
		if !isIntDef(t.def) || k == I128 || k == U128 {
			continue
		}
		bits := k.Bits()
		if !l.e.UOK {
			continue // 128-bit literal text: left to the 128-bit types
		}
		v := l.e.U
		var over bool
		switch {
		case !k.Signed():
			over = !l.neg && bits < 64 && v > 1<<bits-1
		case l.neg:
			over = v > 1<<(bits-1)
		default:
			over = v > 1<<(bits-1)-1
		}
		if over && in.ck.lintLevelDeny("overflowing_literals", true) {
			in.ck.errorf(l.pos, "", "literal out of range for `%s`", t.def.Name)
		}
	}
}
