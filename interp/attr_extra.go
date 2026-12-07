package interp

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/TechDufus/go-rust/syntax"
)

// attrExtra checks additional built-in attribute rules across file f:
// global_allocator, duplicate deprecated, crate_name/crate_type/crate-level
// attrs, no_mangle/export_name restrictions, link_ordinal, debugger_visualizer,
// ignore, wrong meta delimiters, macro_use on modules, doc attributes and
// aliases, diagnostic::* attributes, and proc-macro crate restrictions.
func (ck *checker) attrExtra(f *syntax.File) {
	isProcMacroCrate := hasCrateType(f.Attrs, "proc-macro")
	allowProcMacroAttr := isProcMacroCrate || (!hasAttr(f.Attrs, "crate_type") && !fileHasMainFn(f.Items))
	globalAllocs := 0

	// Check crate-level attributes first (in crate lint scope).
	ck.checkAttrListExtra(f, f.Attrs, "crates", false, false, nil, false, allowProcMacroAttr, &globalAllocs, nil)
	ck.checkEmptyCfgAttr(f)

	var walkItems func(items []syntax.Item, topLevel bool, enclosingImpl *syntax.ImplItem, enclosingExtern *syntax.ExternBlockItem)
	walkItems = func(items []syntax.Item, topLevel bool, enclosingImpl *syntax.ImplItem, enclosingExtern *syntax.ExternBlockItem) {
		for _, it := range items {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) {
				continue
			}
			// Proc-macro crate export rules.
			if isProcMacroCrate {
				if m, ok := it.(*syntax.MacroRulesItem); ok && hasAttr(m.Attrs, "macro_export") {
					ck.errorf(m.Pos, "", "cannot export macro_rules! macros from a `proc-macro` crate type currently")
				}
				if topLevel && itemIsPubExported(it) && !isProcMacroFn(it) {
					ck.errorf(it.ItemPos(), "", "`proc-macro` crate types currently cannot export any items other than functions tagged with `#[proc_macro]`, `#[proc_macro_derive]`, or `#[proc_macro_attribute]`")
				}
			}
			// Check item attributes under the item's own lint scope.
			levels := attrs
			if m, ok := it.(*syntax.ModItem); ok && m.Inline {
				levels = append(append([]syntax.Attr(nil), attrs...), m.InnerAttrs...)
			}
			ck.withLintAttrs(levels, func() {
				target, isFn := itemAttrTarget(it, enclosingImpl, enclosingExtern)
				inTraitImpl := enclosingImpl != nil && enclosingImpl.Trait != nil
				ck.checkAttrListExtra(it, attrs, target, isFn, inTraitImpl, enclosingImpl, enclosingExtern != nil, allowProcMacroAttr, &globalAllocs, enclosingExtern)
				switch x := it.(type) {
				case *syntax.ModItem:
					if x.Inline {
						ck.checkAttrListExtra(x, x.InnerAttrs, "modules", false, false, nil, false, allowProcMacroAttr, &globalAllocs, nil)
						walkItems(x.Items, false, nil, nil)
					}
				case *syntax.ImplItem:
					walkItems(x.Items, false, x, nil)
				case *syntax.TraitItem:
					walkItems(x.Items, false, nil, nil)
				case *syntax.ExternBlockItem:
					walkItems(x.Items, false, nil, x)
				case *syntax.FnItem:
					ck.checkFnAttrExtra(x, allowProcMacroAttr, &globalAllocs)
				case *syntax.EnumItem:
					for _, vr := range x.Variants {
						if ck.in.cfgAttrs(vr.Attrs) {
							ck.withLintAttrs(vr.Attrs, func() {
								ck.checkAttrListExtra(&vr, vr.Attrs, "enum variants", false, false, nil, false, allowProcMacroAttr, &globalAllocs, nil)
							})
						}
					}
				case *syntax.StructItem:
					for _, fld := range x.Fields {
						if ck.in.cfgAttrs(fld.Attrs) {
							ck.withLintAttrs(fld.Attrs, func() {
								ck.checkAttrListExtra(&fld, fld.Attrs, "fields", false, false, nil, false, allowProcMacroAttr, &globalAllocs, nil)
							})
						}
					}
				}
			})
		}
	}
	walkItems(f.Items, true, nil, nil)
}

func (ck *checker) checkFnAttrExtra(fn *syntax.FnItem, isProcMacroCrate bool, globalAllocs *int) {
	// Function parameters: check doc(alias) disallowed on params, etc.
	for _, p := range fn.Sig.Params {
		if !ck.in.cfgAttrs(p.Attrs) {
			continue
		}
		for _, a := range p.Attrs {
			if a.Path == "doc" && hasDocAlias(a) {
				ck.errorf(docAliasPos(a), "", "`#[doc(alias = \"...\")]` isn't allowed on function parameter")
			}
		}
	}
	if fn.Body == nil {
		return
	}
	// Walk statements/expressions/items inside function bodies.
	visitSyntax(fn.Body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ItemStmt:
			if x.Item == nil {
				return false
			}
			attrs := itemAttrs(x.Item)
			if !ck.in.cfgAttrs(attrs) {
				return false
			}
			ck.withLintAttrs(attrs, func() {
				target, isFn := itemAttrTarget(x.Item, nil, nil)
				ck.checkAttrListExtra(x.Item, attrs, target, isFn, false, nil, false, isProcMacroCrate, globalAllocs, nil)
			})
			return true
		case *syntax.LetStmt:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			for _, a := range x.Attrs {
				if a.Path == "doc" && hasDocAlias(a) {
					ck.errorf(docAliasPos(a), "", "`#[doc(alias = \"...\")]` isn't allowed on statement")
				}
			}
		case *syntax.ExprStmt:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			for _, a := range x.Attrs {
				if a.Path == "doc" && hasDocAlias(a) {
					ck.errorf(docAliasPos(a), "", "`#[doc(alias = \"...\")]` isn't allowed on expression")
				}
			}
		case *syntax.MatchExpr:
			for _, arm := range x.Arms {
				if !ck.in.cfgAttrs(arm.Attrs) {
					continue
				}
				for _, a := range arm.Attrs {
					if a.Path == "doc" && hasDocAlias(a) {
						ck.errorf(docAliasPos(a), "", "`#[doc(alias = \"...\")]` isn't allowed on match arm")
					}
				}
			}
		}
		return true
	})
}

func itemAttrTarget(it syntax.Item, enclosingImpl *syntax.ImplItem, enclosingExtern *syntax.ExternBlockItem) (string, bool) {
	switch x := it.(type) {
	case *syntax.FnItem:
		switch {
		case enclosingExtern != nil:
			return "foreign functions", true
		case enclosingImpl != nil:
			return "methods", true
		default:
			return "functions", true
		}
	case *syntax.StructItem:
		if x.Union {
			return "unions", false
		}
		return "structs", false
	case *syntax.EnumItem:
		return "enums", false
	case *syntax.ConstItem:
		if enclosingImpl != nil {
			return "associated consts", false
		}
		return "constants", false
	case *syntax.StaticItem:
		if enclosingExtern != nil {
			return "foreign statics", false
		}
		return "statics", false
	case *syntax.TypeAliasItem:
		if enclosingImpl != nil {
			return "associated types", false
		}
		return "type aliases", false
	case *syntax.ModItem:
		return "modules", false
	case *syntax.TraitItem:
		return "traits", false
	case *syntax.ImplItem:
		return "impl blocks", false
	case *syntax.ExternBlockItem:
		return "extern blocks", false
	case *syntax.MacroRulesItem:
		return "macro defs", false
	}
	return "", false
}

var validCrateTypes = map[string]bool{
	"bin": true, "lib": true, "rlib": true, "dylib": true,
	"cdylib": true, "staticlib": true, "proc-macro": true, "sdylib": true,
}

var crateLevelOnlyAttrs = map[string]bool{
	"crate_name": true, "crate_type": true, "recursion_limit": true,
	"type_length_limit": true, "windows_subsystem": true, "no_std": true,
	"no_core": true, "no_main": true, "feature": true, "register_tool": true,
	"move_size_limit": true, "pattern_complexity_limit": true,
}

func hasCrateType(attrs []syntax.Attr, want string) bool {
	for _, a := range attrs {
		if a.Inner && a.Path == "crate_type" {
			_, _, _, value, isValue := attrForm(a.Tokens)
			if isValue && len(value) == 1 && value[0].Kind == syntax.Str && value[0].Val == want {
				return true
			}
		}
	}
	return false
}

func itemIsPubExported(it syntax.Item) bool {
	switch x := it.(type) {
	case *syntax.FnItem:
		return x.Vis.Pub && x.Vis.Scope == ""
	case *syntax.StructItem:
		return x.Vis.Pub && x.Vis.Scope == ""
	case *syntax.EnumItem:
		return x.Vis.Pub && x.Vis.Scope == ""
	case *syntax.ModItem:
		return x.Vis.Pub && x.Vis.Scope == ""
	case *syntax.ConstItem:
		return x.Vis.Pub && x.Vis.Scope == ""
	case *syntax.StaticItem:
		return x.Vis.Pub && x.Vis.Scope == ""
	case *syntax.TypeAliasItem:
		return x.Vis.Pub && x.Vis.Scope == ""
	case *syntax.TraitItem:
		return x.Vis.Pub && x.Vis.Scope == ""
	case *syntax.UseItem:
		return x.Vis.Pub && x.Vis.Scope == ""
	}
	return false
}

func fileHasMainFn(items []syntax.Item) bool {
	for _, it := range items {
		if fn, ok := it.(*syntax.FnItem); ok && fn.Name == "main" && len(fn.Sig.Params) == 0 && !isProcMacroFn(fn) {
			return true
		}
	}
	return false
}

func isProcMacroFn(it syntax.Item) bool {
	fn, ok := it.(*syntax.FnItem)
	if !ok {
		return false
	}
	return hasAttr(fn.Attrs, "proc_macro") || hasAttr(fn.Attrs, "proc_macro_derive") || hasAttr(fn.Attrs, "proc_macro_attribute")
}

func hasTypeOrConstGenerics(g syntax.Generics) bool {
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam || p.Kind == syntax.ConstParam {
			return true
		}
	}
	return false
}

func itemNameForDocAlias(node any) string {
	switch x := node.(type) {
	case *syntax.StructItem:
		return x.Name
	case *syntax.EnumItem:
		return x.Name
	case *syntax.FnItem:
		return x.Name
	case *syntax.TraitItem:
		return x.Name
	case *syntax.TypeAliasItem:
		return x.Name
	case *syntax.ConstItem:
		return x.Name
	case *syntax.StaticItem:
		return x.Name
	case *syntax.ModItem:
		return x.Name
	case *syntax.MacroRulesItem:
		return x.Name
	}
	return ""
}

func nodeStartPos(node any) syntax.Pos {
	if it, ok := node.(syntax.Item); ok {
		return it.ItemPos()
	}
	return syntax.Pos{}
}

func (ck *checker) checkAttrListExtra(
	node any,
	attrs []syntax.Attr,
	target string,
	isFn bool,
	inTraitImpl bool,
	enclosingImpl *syntax.ImplItem,
	inExtern bool,
	isProcMacroCrate bool,
	globalAllocs *int,
	enclosingExtern *syntax.ExternBlockItem,
) {
	if attrMacroOn(attrs) {
		return
	}
	deprecatedCount := 0
	docAliases := map[string]bool{}
	hasLinkName := hasAttr(attrs, "link_name")

	for _, a := range attrs {
		word, list, isList, value, isValue := attrForm(a.Tokens)

		// 1. Wrong meta list delimiters: #[allow { ... }] or #[allow [ ... ]]
		if builtinAttrs[a.Path] && len(a.Tokens) >= 2 &&
			((a.Tokens[0].Is("{") && a.Tokens[len(a.Tokens)-1].Is("}")) ||
				(a.Tokens[0].Is("[") && a.Tokens[len(a.Tokens)-1].Is("]"))) {
			ck.errorf(a.Tokens[0].Pos, "", "wrong meta list delimiters")
			continue
		}

		// 2. Duplicate #[deprecated]
		if a.Path == "deprecated" {
			deprecatedCount++
			if deprecatedCount >= 2 {
				pos := a.Pos
				if a.NamePos.Line > 0 {
					pos = a.NamePos
				}
				ck.errorf(pos, "", "multiple `deprecated` attributes")
			}
		}

		// 3. #[global_allocator]
		if a.Path == "global_allocator" {
			if !word {
				ck.errorf(a.Pos, "", "malformed `global_allocator` attribute input")
			}
			if target != "statics" {
				pos := nodeStartPos(node)
				if pos.Line == 0 {
					pos = a.Pos
				}
				ck.errorf(pos, "", "allocators must be statics")
			} else {
				*globalAllocs++
				if *globalAllocs >= 2 {
					ck.errorf(a.Pos, "", "cannot define multiple global allocators")
				}
			}
		}

		// 4. #[crate_name = ""]
		if a.Path == "crate_name" && isValue && len(value) == 1 && value[0].Kind == syntax.Str && value[0].Val == "" {
			ck.errorf(value[0].Pos, "", "crate name must not be empty")
		}

		// 5. #![crate_type = "..."] (unknown_crate_types is deny-by-default)
		if a.Path == "crate_type" && isValue && len(value) == 1 && value[0].Kind == syntax.Str && !validCrateTypes[value[0].Val] {
			if ck.lintLevelDeny("unknown_crate_types", true, attrs) {
				ck.errorf(value[0].Pos, "", "invalid `crate_type` value")
			}
		}

		// 6. Crate-level-only attributes (unused_attributes, warn-by-default)
		if crateLevelOnlyAttrs[a.Path] && target != "crates" {
			if !a.Inner {
				if ck.lintDenied("unused_attributes", attrs) {
					ck.errorf(a.Pos, "", "crate-level attribute should be an inner attribute")
				}
			} else if target != "" {
				if ck.lintDenied("unused_attributes", attrs) {
					ck.errorf(a.Pos, "", "the `#![%s]` attribute can only be used at the crate root", a.Path)
				}
			}
		}

		// 7. #[no_mangle] on const items
		if a.Path == "no_mangle" && (target == "constants" || target == "associated consts") {
			pos := nodeStartPos(node)
			if pos.Line == 0 {
				pos = a.Pos
			}
			ck.errorf(pos, "", "const items should never be `#[no_mangle]`")
		}

		// 8. #[no_mangle] / #[export_name] on functions generic over types or consts
		if (a.Path == "no_mangle" || a.Path == "export_name") && isFn && !inExtern {
			if fn, ok := node.(*syntax.FnItem); ok {
				generic := hasTypeOrConstGenerics(fn.Sig.Generics)
				if !generic && enclosingImpl != nil && hasTypeOrConstGenerics(enclosingImpl.Generics) {
					generic = true
				}
				if generic {
					ck.errorf(fn.Pos, "", "functions generic over types or consts must be mangled")
				}
			}
		}

		// 9. #[debugger_visualizer(...)] target
		if a.Path == "debugger_visualizer" && target != "" && target != "crates" && target != "modules" {
			ck.errorf(attrNamePos(a), "", "the `debugger_visualizer` attribute cannot be used on %s", target)
		}

		// 10. #[link_ordinal(...)]
		if a.Path == "link_ordinal" {
			if target != "" && target != "foreign functions" && target != "foreign statics" {
				ck.errorf(attrNamePos(a), "", "the `link_ordinal` attribute cannot be used on %s", target)
			} else {
				if hasLinkName {
					ck.errorf(a.Pos, "", "cannot use `#[link_name]` with `#[link_ordinal]`")
				}
				if isList && len(list) == 1 && len(list[0]) == 1 && list[0][0].Kind == syntax.Int {
					raw := strings.ReplaceAll(list[0][0].Text, "_", "")
					if v, err := strconv.ParseUint(raw, 0, 64); err != nil || v > 65535 {
						ck.errorf(a.Pos, "", "ordinal value in `link_ordinal` is too large: `%s`", list[0][0].Text)
					}
				}
				if enclosingExtern != nil && externBlockHasNonRawDylibLink(enclosingExtern) {
					ck.errorf(a.Pos, "", "`#[link_ordinal]` is only supported if link kind is `raw-dylib`")
				}
			}
		}

		// 11. #[ignore(...)] (deny-by-default ill_formed_attribute_input)
		if a.Path == "ignore" && !word && !(isValue && strValue(value)) {
			if ck.lintLevelDeny("ill_formed_attribute_input", true, attrs) {
				ck.errorf(attrNamePos(a), "", "valid forms for the attribute are `ignore` and `ignore = \"reason\"`")
			}
		}

		// 12. #[macro_use(...)] on modules
		if a.Path == "macro_use" && target == "modules" && isList {
			ck.errorf(a.Pos, "", "arguments to `macro_use` are not allowed here")
		}

		// 13. #[proc_macro], #[proc_macro_derive], #[proc_macro_attribute]
		if a.Path == "proc_macro" || a.Path == "proc_macro_derive" || a.Path == "proc_macro_attribute" {
			if target != "" && target != "functions" {
				ck.errorf(attrNamePos(a), "", "the `%s` attribute cannot be used on %s", a.Path, target)
			} else if !isProcMacroCrate {
				ck.errorf(attrNamePos(a), "", "the `%s` attribute is only usable with crates of the `proc-macro` crate type", a.Path)
			}
		}

		// 14. #[doc(...)] checks
		if a.Path == "doc" {
			ck.checkDocAttr(a, node, attrs, target, inTraitImpl, docAliases)
		}

		// 15. #[diagnostic::...] checks (warn-by-default)
		if strings.HasPrefix(a.Path, "diagnostic::") {
			ck.checkDiagnosticAttr(a, node, attrs)
		}
	}
}

func externBlockHasNonRawDylibLink(eb *syntax.ExternBlockItem) bool {
	hasLink := false
	for _, a := range eb.Attrs {
		if a.Path != "link" {
			continue
		}
		hasLink = true
		_, list, isList, _, _ := attrForm(a.Tokens)
		if !isList {
			continue
		}
		for _, item := range list {
			if len(item) == 3 && item[0].Is("kind") && item[1].Is("=") && item[2].Kind == syntax.Str && item[2].Val == "raw-dylib" {
				return false
			}
		}
	}
	return hasLink
}

// validDocAttrs are the known #[doc(...)] sub-attributes in stable rustc.
var validDocAttrs = map[string]bool{
	"hidden": true, "inline": true, "no_inline": true, "cfg": true, "cfg_hide": true,
	"alias": true, "spotlight": true, "notable_trait": true, "masked": true,
	"auto_cfg": true, "fake_variadic": true, "search_unbox": true, "test": true,
	"html_favicon_url": true, "html_logo_url": true, "html_playground_url": true,
	"issue_tracker_base_url": true, "html_root_url": true, "html_no_source": true,
	"document_private_items": true, "keyword": true, "attribute": true,
	"include": true, "rust_logo": true,
}

func hasDocAlias(a syntax.Attr) bool {
	_, list, isList, _, _ := attrForm(a.Tokens)
	if !isList {
		return false
	}
	for _, item := range list {
		if len(item) > 0 && item[0].Is("alias") {
			return true
		}
	}
	return false
}

func docAliasPos(a syntax.Attr) syntax.Pos {
	_, list, isList, _, _ := attrForm(a.Tokens)
	if isList {
		for _, item := range list {
			if len(item) > 0 && item[0].Is("alias") {
				return item[0].Pos
			}
		}
	}
	return attrNamePos(a)
}

func (ck *checker) checkDocAttr(a syntax.Attr, node any, attrs []syntax.Attr, target string, inTraitImpl bool, docAliases map[string]bool) {
	_, list, isList, _, _ := attrForm(a.Tokens)
	if !isList {
		return
	}
	invalidDenied := ck.lintDenied("invalid_doc_attributes", attrs)
	unusedDenied := ck.lintDenied("unused_attributes", attrs)
	itemName := itemNameForDocAlias(node)

	for _, item := range list {
		if len(item) == 0 {
			continue
		}
		if isLit(item[0]) {
			if invalidDenied {
				ck.errorf(item[0].Pos, "", "malformed `doc` attribute input")
			}
			continue
		}
		if item[0].Kind != syntax.Ident {
			continue
		}
		// Path like foo::bar or crate::bar::baz
		if len(item) > 1 && item[1].Is("::") {
			if invalidDenied {
				ck.errorf(item[0].Pos, "", "unknown `doc` attribute `%s`", docItemPath(item))
			}
			continue
		}
		key := item[0].Text
		if !validDocAttrs[key] {
			if invalidDenied {
				ck.errorf(item[0].Pos, "", "unknown `doc` attribute `%s`", key)
			}
			continue
		}
		switch key {
		case "test":
			if !invalidDenied {
				continue
			}
			if len(item) < 3 || !item[1].Is("(") || !item[len(item)-1].Is(")") {
				ck.errorf(item[0].Pos, "", "`#[doc(test(...)]` takes a list of attributes")
				continue
			}
			subList := splitTopCommas(item[2 : len(item)-1])
			for _, sub := range subList {
				if len(sub) == 0 {
					continue
				}
				if isLit(sub[0]) {
					ck.errorf(sub[0].Pos, "", "malformed `doc` attribute input")
				} else if sub[0].Kind == syntax.Ident && sub[0].Text != "no_crate_inject" && sub[0].Text != "attr" {
					ck.errorf(sub[0].Pos, "", "unknown `doc(test)` attribute `%s`", sub[0].Text)
				}
			}
		case "alias":
			// Check disallowed locations for doc(alias) (hard errors).
			if target == "extern blocks" {
				ck.errorf(item[0].Pos, "", "`#[doc(alias = \"...\")]` isn't allowed on foreign module")
				continue
			}
			if target == "impl blocks" {
				ck.errorf(item[0].Pos, "", "`#[doc(alias = \"...\")]` isn't allowed on impl block")
				continue
			}
			if inTraitImpl {
				ck.errorf(item[0].Pos, "", "`#[doc(alias = \"...\")]` isn't allowed on trait impl item")
				continue
			}
			// Extract alias strings: `alias = "X"` or `alias("X", "Y")`.
			var vals []syntax.Token
			if len(item) == 3 && item[1].Is("=") && item[2].Kind == syntax.Str {
				vals = append(vals, item[2])
			} else if len(item) >= 3 && item[1].Is("(") && item[len(item)-1].Is(")") {
				for _, sub := range splitTopCommas(item[2 : len(item)-1]) {
					if len(sub) == 1 && sub[0].Kind == syntax.Str {
						vals = append(vals, sub[0])
					}
				}
			}
			for _, v := range vals {
				if itemName != "" && v.Val == itemName {
					ck.errorf(v.Pos, "", "`#[doc(alias = %q]` is the same as the item's name", v.Val)
				}
				if docAliases[v.Val] {
					if unusedDenied {
						ck.errorf(v.Pos, "", "doc alias is duplicated")
					}
				} else {
					docAliases[v.Val] = true
				}
			}
		}
	}
}

func docItemPath(toks []syntax.Token) string {
	var b strings.Builder
	for _, t := range toks {
		if t.Is("=") || t.Is("(") {
			break
		}
		b.WriteString(t.Text)
	}
	return b.String()
}

var knownDiagnosticAttrs = map[string]bool{
	"diagnostic::on_unimplemented": true,
	"diagnostic::do_not_recommend": true,
}

func (ck *checker) checkDiagnosticAttr(a syntax.Attr, node any, attrs []syntax.Attr) {
	if !knownDiagnosticAttrs[a.Path] {
		if ck.lintDenied("unknown_diagnostic_attributes", attrs) {
			pos := attrNamePos(a)
			pos.Col += int32(len("diagnostic::"))
			ck.errorf(pos, "", "unknown diagnostic attribute")
		}
		return
	}
	if a.Path != "diagnostic::on_unimplemented" {
		return
	}
	if !ck.lintDenied("malformed_diagnostic_format_literals", attrs) {
		return
	}
	_, list, isList, _, _ := attrForm(a.Tokens)
	if !isList {
		return
	}
	// Collect trait generic parameter names if attached to a TraitItem.
	var traitName string
	var traitParams map[string]bool
	if tr, ok := node.(*syntax.TraitItem); ok {
		traitName = tr.Name
		traitParams = map[string]bool{"Self": true, "This": true}
		for _, p := range tr.Generics.Params {
			if p.Name != "" {
				traitParams[p.Name] = true
			}
		}
	}
	for _, item := range list {
		if len(item) != 3 || item[0].Kind != syntax.Ident || !item[1].Is("=") || item[2].Kind != syntax.Str {
			continue
		}
		key := item[0].Text
		if key != "message" && key != "label" && key != "note" {
			continue
		}
		ck.checkDiagnosticFmtStr(item[2].Pos, item[2].Val, traitName, traitParams)
	}
}

func (ck *checker) checkDiagnosticFmtStr(pos syntax.Pos, s string, traitName string, traitParams map[string]bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == '{' {
			if i+1 < len(s) && s[i+1] == '{' {
				i++
				continue
			}
			end := strings.IndexByte(s[i+1:], '}')
			if end < 0 {
				break
			}
			inside := s[i+1 : i+1+end]
			i = i + 1 + end
			name, spec, hasSpec := strings.Cut(inside, ":")
			isPositional := name == "" || (len(name) > 0 && unicode.IsDigit(rune(name[0])))
			if isPositional {
				ck.errorf(pos, "", "positional arguments are not permitted in diagnostic attributes")
			}
			if hasSpec && spec != "" {
				ck.errorf(pos, "", "format specifiers are not permitted in diagnostic attributes")
			}
			if !isPositional && traitParams != nil && !traitParams[name] {
				p := pos
				// Point at `name` inside `{name}` in single-line plain string literals.
				if !strings.Contains(s[:i-len(inside)-1], "\n") {
					p.Col += int32(i - len(inside) + 1)
				}
				ck.errorf(p, "", "there is no parameter `%s` on trait `%s`", name, traitName)
			}
		} else if s[i] == '}' && i+1 < len(s) && s[i+1] == '}' {
			i++
		}
	}
}

// checkEmptyCfgAttr reports `#[cfg_attr(pred,)]` where unused_attributes is
// denied at crate level (the parser strips empty cfg_attr before AST).
func (ck *checker) checkEmptyCfgAttr(f *syntax.File) {
	if !ck.lintDenied("unused_attributes") || ck.in.g.src == "" {
		return
	}
	toks, err := syntax.Lex(ck.in.g.file, ck.in.g.src, ck.in.g.edition)
	if err != nil {
		return
	}
	for i := 0; i+4 < len(toks); i++ {
		if !toks[i].Is("#") {
			continue
		}
		j := i + 1
		if j < len(toks) && toks[j].Is("!") {
			j++
		}
		if j+3 >= len(toks) || !toks[j].Is("[") || !toks[j+1].Is("cfg_attr") || !toks[j+2].Is("(") {
			continue
		}
		end := groupEnd(toks, j+2)
		if end <= j+2 {
			continue
		}
		parts := splitTopCommas(toks[j+3 : end])
		if len(parts) == 1 {
			// Check if there was a comma after the predicate (e.g. `cfg_attr(pred,)`).
			hasComma := false
			depth := 0
			for k := j + 3; k < end; k++ {
				switch {
				case toks[k].Is("(") || toks[k].Is("[") || toks[k].Is("{"):
					depth++
				case toks[k].Is(")") || toks[k].Is("]") || toks[k].Is("}"):
					depth--
				case toks[k].Is(",") && depth == 0:
					hasComma = true
				}
			}
			if hasComma {
				ck.errorf(toks[i].Pos, "", "`#[cfg_attr]` does not expand to any attributes")
			}
		}
	}
}
