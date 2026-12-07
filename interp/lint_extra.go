package interp

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/TechDufus/go-rust/syntax"
)

// lintExtra runs additional lint checks on file f from sourceLints.
// Every warn-by-default / allow-by-default lint is strictly gated on
// ck.lintDenied(...), and every deny-by-default lint on ck.lintLevelDeny(..., true).
func (ck *checker) lintExtra(f *syntax.File, toks []syntax.Token) {
	ck.lintCrateLevelAttrs(f)
	ck.lintForbiddenGroups(f)
	ck.lintUnicodeIdents(toks)
	ck.lintUnusedImportExtras(f)
	ck.lintUnusedMacros(f, toks)
	ck.lintDeadCodePubInBinary(f)
	ck.lintMissingDocsCrate(f)
	ck.lintMissingCopyImpls(f)
	ck.lintCVoidReturns(f)
	ck.lintEdition2015Paths(f)
	ck.lintExternAndUnsafe(f)
	ck.lintDeprecated(f)
	ck.lintBodyExtras(f)
}

// ---------------------------------------------------------------------------
// 1. Crate-level-only lints & reason-only lint attributes (unused_attributes)

var crateLevelOnlyLints = map[string]bool{
	"non_ascii_idents":                    true,
	"uncommon_codepoints":                 true,
	"confusable_idents":                   true,
	"mixed_script_confusables":            true,
	"text_direction_codepoint_in_literal": true,
	"text_direction_codepoint_in_comment": true,
}

func (ck *checker) lintCrateLevelAttrs(f *syntax.File) {
	checkAttrList := func(attrs []syntax.Attr, isCrate bool) {
		for _, a := range attrs {
			switch a.Path {
			case "allow", "warn", "deny", "forbid", "expect":
			default:
				continue
			}
			_, list, isList, _, _ := attrForm(a.Tokens)
			if !isList {
				continue
			}
			// Check for lint attribute containing ONLY `reason = "..."`.
			hasLint, hasReason := false, false
			for _, item := range list {
				if len(item) >= 2 && item[0].Is("reason") && item[1].Is("=") {
					hasReason = true
				} else if len(item) > 0 {
					hasLint = true
				}
			}
			if !hasLint && hasReason && ck.lintDenied("unused_attributes", attrs) {
				ck.errorf(a.Pos, "", "unused attribute")
			}
			if isCrate {
				continue
			}
			// Check crate-level-only lints specified on non-crate items/modules.
			for _, n := range lintNames(a) {
				if crateLevelOnlyLints[n] && ck.lintDenied("unused_attributes", attrs) {
					ck.errorf(a.Pos, "", "%s(%s) is ignored unless specified at crate level", a.Path, n)
				}
			}
		}
	}
	checkAttrList(f.Attrs, true)
	var walk func(items []syntax.Item)
	walk = func(items []syntax.Item) {
		for _, it := range items {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) {
				continue
			}
			ck.withLintAttrs(attrs, func() {
				checkAttrList(attrs, false)
				switch x := it.(type) {
				case *syntax.ModItem:
					if x.Inline {
						ck.withLintAttrs(x.InnerAttrs, func() {
							checkAttrList(x.InnerAttrs, false)
							walk(x.Items)
						})
					}
				case *syntax.ImplItem:
					walk(x.Items)
				case *syntax.TraitItem:
					walk(x.Items)
				case *syntax.ExternBlockItem:
					walk(x.Items)
				}
			})
		}
	}
	walk(f.Items)
}

// ---------------------------------------------------------------------------
// 2. forbidden_lint_groups (e.g. #![forbid(warnings)] + #[allow(nonstandard_style)])

var lintGroupNames = map[string]bool{
	"warnings": true, "unused": true, "nonstandard_style": true,
	"rust_2018_idioms": true, "rust_2018_compatibility": true,
	"rust_2021_compatibility": true, "rust_2024_compatibility": true,
	"future_incompatible": true, "deprecated_in_future": true,
	"unknown_or_malformed_diagnostic_attributes": true,
}

func (ck *checker) lintForbiddenGroups(f *syntax.File) {
	// Collect lint groups forbidden at crate level.
	forbidGroups := map[string]bool{}
	for _, a := range f.Attrs {
		if a.Path == "forbid" {
			for _, n := range lintNames(a) {
				if lintGroupNames[n] {
					forbidGroups[n] = true
				}
			}
		}
	}
	if len(forbidGroups) == 0 {
		return
	}
	var walk func(items []syntax.Item)
	walk = func(items []syntax.Item) {
		for _, it := range items {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) {
				continue
			}
			ck.withLintAttrs(attrs, func() {
				if ck.lintDenied("forbidden_lint_groups") {
					for _, a := range attrs {
						if a.Path == "allow" || a.Path == "warn" || a.Path == "expect" {
							for _, n := range lintNames(a) {
								if lintGroupNames[n] && (forbidGroups["warnings"] || forbidGroups[n]) {
									ck.errorf(a.Pos, "", "%s(%s) incompatible with previous forbid", a.Path, n)
								}
							}
						}
					}
				}
				if m, ok := it.(*syntax.ModItem); ok && m.Inline {
					walk(m.Items)
				}
			})
		}
	}
	walk(f.Items)
}

// ---------------------------------------------------------------------------
// 3. Unicode identifier lints (non_ascii_idents, uncommon_codepoints,
//    confusable_idents, mixed_script_confusables) — all crate-level lints.

func (ck *checker) lintUnicodeIdents(toks []syntax.Token) {
	denyNonASCII := ck.lintDenied("non_ascii_idents")
	denyUncommon := ck.lintDenied("uncommon_codepoints")
	denyConfusable := ck.lintDenied("confusable_idents")
	denyMixed := ck.lintDenied("mixed_script_confusables")
	if !denyNonASCII && !denyUncommon && !denyConfusable && !denyMixed {
		return
	}
	seenNonASCII := map[string]bool{}
	seenUncommon := map[string]bool{}
	skeletons := map[string]string{} // skeleton -> first identifier text
	reportedConf := map[string]bool{}
	// Remove unused reportedScript from lintUnicodeIdents.

	for _, t := range toks {
		if t.Kind != syntax.Ident {
			continue
		}
		name := t.Text
		hasNonASCII := false
		for _, r := range name {
			if r > 127 {
				hasNonASCII = true
				break
			}
		}
		if denyNonASCII && hasNonASCII && !seenNonASCII[name] {
			seenNonASCII[name] = true
			ck.errorf(t.Pos, "", "identifier contains non-ASCII characters")
		}
		if denyUncommon && hasNonASCII && !seenUncommon[name] {
			if r, kind := findUncommonRune(name); r != 0 {
				seenUncommon[name] = true
				if kind == "nfkc" {
					ck.errorf(t.Pos, "", "identifier contains a non normalized (NFKC) character: '%c'", r)
				} else {
					ck.errorf(t.Pos, "", "identifier contains uncommon characters: '%c'", r)
				}
			}
		}
		if denyConfusable {
			sk := identSkeleton(name)
			if prev, ok := skeletons[sk]; ok && prev != name && !reportedConf[name] {
				reportedConf[name] = true
				ck.errorf(t.Pos, "", "found both `%s` and `%s` as identifiers, which look alike", prev, name)
			} else if !ok {
				skeletons[sk] = name
			}
		}
	}
	if denyMixed {
		ck.checkMixedScriptConfusables(toks)
	}
}

var greekConfusable = map[rune]bool{
	'Α': true, 'Β': true, 'Ε': true, 'Ζ': true, 'Η': true, 'Ι': true, 'Κ': true,
	'Μ': true, 'Ν': true, 'Ο': true, 'Ρ': true, 'Τ': true, 'Υ': true, 'Χ': true,
	'α': true, 'ο': true, 'ν': true, 'ρ': true, 'υ': true, 'χ': true,
}

var cyrillicConfusable = map[rune]bool{
	'А': true, 'В': true, 'Е': true, 'К': true, 'М': true, 'Н': true, 'О': true,
	'Р': true, 'С': true, 'Т': true, 'Х': true, 'І': true, 'Ј': true, 'Ѕ': true,
	'а': true, 'е': true, 'о': true, 'р': true, 'с': true, 'у': true, 'х': true,
	'і': true, 'ј': true, 'ѕ': true, 'ѵ': true,
}

var katakanaConfusable = map[rune]bool{
	'エ': true, 'ロ': true, '一': true, 'ノ': true, 'ヘ': true, 'ハ': true, 'ニ': true,
}

func (ck *checker) checkMixedScriptConfusables(toks []syntax.Token) {
	type scriptInfo struct {
		firstPos   syntax.Pos
		hasConf    bool
		hasNonConf bool
	}
	info := map[string]*scriptInfo{}
	record := func(grp string, pos syntax.Pos, conf bool) {
		si := info[grp]
		if si == nil {
			si = &scriptInfo{firstPos: pos}
			info[grp] = si
		}
		if conf {
			si.hasConf = true
		} else {
			si.hasNonConf = true
		}
	}
	for _, t := range toks {
		if t.Kind != syntax.Ident {
			continue
		}
		for _, r := range t.Text {
			switch {
			case unicode.Is(unicode.Greek, r):
				record("Greek", t.Pos, greekConfusable[r])
			case unicode.Is(unicode.Cyrillic, r):
				record("Cyrillic", t.Pos, cyrillicConfusable[r])
			case unicode.Is(unicode.Katakana, r):
				record("Japanese, Katakana", t.Pos, katakanaConfusable[r])
			}
		}
	}
	for _, grp := range []string{"Greek", "Cyrillic", "Japanese, Katakana"} {
		if si := info[grp]; si != nil && si.hasConf && !si.hasNonConf {
			ck.errorf(si.firstPos, "", "the usage of Script Group `%s` in this crate consists solely of mixed script confusables", grp)
		}
	}
}

func findUncommonRune(s string) (rune, string) {
	for _, r := range s {
		if r <= 127 {
			continue
		}
		// Common non-NFKC codepoints (e.g. micro sign µ, ligature ĳ, fullwidth)
		if r == '\u00B5' || r == '\u0132' || r == '\u0133' || (r >= 0xFF01 && r <= 0xFF5E) || (r >= 0xFB00 && r <= 0xFB06) {
			return r, "nfkc"
		}
		// Uncommon script ranges (e.g. Katakana Phonetic Extensions U+31F0..U+31FF)
		if r >= 0x31F0 && r <= 0x31FF {
			return r, "uncommon"
		}
	}
	return 0, ""
}

func identSkeleton(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E: // Fullwidth ASCII
			b.WriteRune(r - 0xFEE0)
		case r == '\u0391' || r == '\u0410': // Greek/Cyrillic A
			b.WriteByte('A')
		case r == '\u0392' || r == '\u0412': // B
			b.WriteByte('B')
		case r == '\u0395' || r == '\u0415': // E
			b.WriteByte('E')
		case r == '\u0397' || r == '\u041D': // H
			b.WriteByte('H')
		case r == '\u0399' || r == '\u0406': // I
			b.WriteByte('I')
		case r == '\u039A' || r == '\u041A': // K
			b.WriteByte('K')
		case r == '\u039C' || r == '\u041C': // M
			b.WriteByte('M')
		case r == '\u039F' || r == '\u041E': // O
			b.WriteByte('O')
		case r == '\u03A1' || r == '\u0420': // P
			b.WriteByte('P')
		case r == '\u03A4' || r == '\u0422': // T
			b.WriteByte('T')
		case r == '\u03A7' || r == '\u0425': // X
			b.WriteByte('X')
		case r == '\u0430': // Cyrillic а
			b.WriteByte('a')
		case r == '\u0435': // Cyrillic е
			b.WriteByte('e')
		case r == '\u043E' || r == '\u03BF': // Cyrillic/Greek o
			b.WriteByte('o')
		case r == '\u0440': // Cyrillic р
			b.WriteByte('p')
		case r == '\u0441': // Cyrillic с
			b.WriteByte('c')
		case r == '\u0443': // Cyrillic у
			b.WriteByte('y')
		case r == '\u0445': // Cyrillic х
			b.WriteByte('x')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// 4. Extra import lints: unused_import_braces, redundant_imports, empty pub
//    glob reexport, anonymous non-trait reexport (`pub use S as _;`).

var langPreludePrimitives = words("bool char str i8 i16 i32 i64 i128 isize u8 u16 u32 u64 u128 usize f16 f32 f64 f128")

var std2021PreludeItems = words(
	"Copy Send Sized Sync Unpin Drop Fn FnMut FnOnce Box ToOwned String ToString Vec " +
		"Option Some None Result Ok Err Clone PartialEq Eq PartialOrd Ord Default From Into " +
		"AsRef AsMut Iterator IntoIterator Extend DoubleEndedIterator ExactSizeIterator " +
		"TryFrom TryInto FromIterator",
)

func (ck *checker) lintUnusedImportExtras(f *syntax.File) {
	noStd := hasAttr(f.Attrs, "no_std") || hasAttr(f.Attrs, "no_core") || hasAttr(f.Attrs, "no_implicit_prelude")
	// Collect local inline modules to detect empty `pub use empty_mod::*;`.
	inlineMods := map[string]*syntax.ModItem{}
	rootItems := map[string]bool{}
	for _, it := range f.Items {
		switch x := it.(type) {
		case *syntax.ModItem:
			if x.Inline {
				inlineMods[x.Name] = x
			}
			rootItems[x.Name] = true
		case *syntax.StructItem:
			rootItems[x.Name] = true
		case *syntax.EnumItem:
			rootItems[x.Name] = true
		case *syntax.FnItem:
			rootItems[x.Name] = true
		case *syntax.ConstItem:
			rootItems[x.Name] = true
		case *syntax.StaticItem:
			rootItems[x.Name] = true
		case *syntax.TypeAliasItem:
			rootItems[x.Name] = true
		case *syntax.TraitItem:
			rootItems[x.Name] = true
		}
	}

	var checkUseTree func(t *syntax.UseTree, prefix []string, u *syntax.UseItem, inFn bool)
	checkUseTree = func(t *syntax.UseTree, prefix []string, u *syntax.UseItem, inFn bool) {
		full := append(append([]string(nil), prefix...), t.Path...)
		if t.Nested {
			// unused_import_braces: `use path::{A};` with single non-`self` child.
			if len(t.Children) == 1 && !t.Children[0].Glob && !t.Children[0].Nested &&
				len(t.Children[0].Path) == 1 && t.Children[0].Path[0] != "self" &&
				ck.lintDenied("unused_import_braces", u.Attrs) {
				ck.errorf(u.Pos, "", "braces around %s is unnecessary", t.Children[0].Path[0])
			}
			for _, ch := range t.Children {
				checkUseTree(ch, full, u, inFn)
			}
			return
		}
		if t.Glob {
			// Empty `pub use m::*;` where m is a local inline module with no pub items.
			if u.Vis.Pub && len(full) == 1 && ck.lintDenied("unused_imports", u.Attrs) {
				if m := inlineMods[full[0]]; m != nil && !modHasAnyPubItem(m) {
					ck.errorf(t.Pos, "", "unused import: `%s::*`", full[0])
				}
			}
			return
		}
		if len(full) == 0 {
			return
		}
		last := full[len(full)-1]
		// Anonymous reexport of a non-trait (`pub use my_mod::Ty as _;`)
		if t.Rename == "_" && ck.lintDenied("unused_imports", u.Attrs) {
			isTrait, resolved := false, false
			ck.quiet(func() {
				ir := &importRef{Path: full, From: ck.mod}
				ent := ck.in.resolveImport(ir, nsType)
				_, isTrait = ent.(*TraitDef)
				resolved = ent != nil || ck.in.resolveImport(ir, nsValue) != nil
			})
			if resolved && !isTrait {
				ck.errorf(t.Pos, "", "unused import: `%s as _`", strings.Join(full, "::"))
			}
		}
		// redundant_imports (allow-by-default)
		if t.Rename == "" && !u.Vis.Pub && ck.lintDenied("redundant_imports", u.Attrs) {
			// 1. Primitive type imported redundantly (`use u8;`, `use std::primitive::u8;`).
			if langPreludePrimitives[last] && !rootItems[last] {
				if len(full) == 1 || (len(full) >= 2 && full[len(full)-2] == "primitive") {
					ck.errorf(t.Pos, "", "the item `%s` is imported redundantly", last)
					return
				}
			}
			// 2. Prelude item imported redundantly in edition >= 2021.
			if !noStd && ck.in.g.edition >= syntax.Edition2021 && std2021PreludeItems[last] && !rootItems[last] &&
				(full[0] == "std" || full[0] == "core" || full[0] == "alloc") {
				ck.errorf(t.Pos, "", "the item `%s` is imported redundantly", last)
				return
			}
			// 3. Single-segment `use S;` inside a function where S is already in crate root.
			if inFn && len(full) == 1 && rootItems[last] {
				ck.errorf(t.Pos, "", "the item `%s` is imported redundantly", last)
				return
			}
		}
	}

	var walkItems func(list []syntax.Item, inFn bool)
	walkItems = func(list []syntax.Item, inFn bool) {
		for _, it := range list {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) {
				continue
			}
			ck.withLintAttrs(attrs, func() {
				switch x := it.(type) {
				case *syntax.UseItem:
					if x.Tree != nil {
						checkUseTree(x.Tree, nil, x, inFn)
					}
				case *syntax.ModItem:
					if x.Inline {
						ck.withLintAttrs(x.InnerAttrs, func() {
							walkItems(x.Items, false)
						})
					}
				case *syntax.FnItem:
					if x.Body != nil {
						visitSyntax(x.Body, func(n any) bool {
							if is, ok := n.(*syntax.ItemStmt); ok {
								if ui, ok := is.Item.(*syntax.UseItem); ok && ck.in.cfgAttrs(ui.Attrs) && ui.Tree != nil {
									checkUseTree(ui.Tree, nil, ui, true)
								}
							}
							return true
						})
					}
				}
			})
		}
	}
	walkItems(f.Items, false)
}

func modHasAnyPubItem(m *syntax.ModItem) bool {
	for _, it := range m.Items {
		switch x := it.(type) {
		case *syntax.FnItem:
			if x.Vis.Pub {
				return true
			}
		case *syntax.StructItem:
			if x.Vis.Pub {
				return true
			}
		case *syntax.EnumItem:
			if x.Vis.Pub {
				return true
			}
		case *syntax.ConstItem:
			if x.Vis.Pub {
				return true
			}
		case *syntax.StaticItem:
			if x.Vis.Pub {
				return true
			}
		case *syntax.TypeAliasItem:
			if x.Vis.Pub {
				return true
			}
		case *syntax.TraitItem:
			if x.Vis.Pub {
				return true
			}
		case *syntax.ModItem:
			if x.Vis.Pub {
				return true
			}
		case *syntax.UseItem:
			if x.Vis.Pub {
				return true
			}
		case *syntax.MacroItem:
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// 5. unused_macros & unused_macro_rules

func (ck *checker) lintUnusedMacros(f *syntax.File, toks []syntax.Token) {
	// Collect all macro names invoked or imported anywhere in the file.
	usedNames := map[string]bool{}
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.MacroCall:
			if x.Path != nil && len(x.Path.Segments) > 0 {
				usedNames[x.Path.Segments[len(x.Path.Segments)-1].Name] = true
			}
		case *syntax.UseTree:
			if len(x.Path) > 0 {
				usedNames[x.Path[len(x.Path)-1]] = true
			}
		case *syntax.MacroRulesItem:
			for _, r := range x.Rules {
				for i := 0; i+1 < len(r.Body); i++ {
					if r.Body[i].Kind == syntax.Ident && r.Body[i+1].Is("!") {
						usedNames[r.Body[i].Text] = true
					}
				}
			}
		}
		return true
	})

	var walk func(items []syntax.Item)
	walk = func(items []syntax.Item) {
		for _, it := range items {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) {
				continue
			}
			ck.withLintAttrs(attrs, func() {
				switch x := it.(type) {
				case *syntax.MacroRulesItem:
					if hasAttr(x.Attrs, "macro_export") {
						return
					}
					if !usedNames[x.Name] {
						if ck.lintDenied("unused_macros") {
							pos := namePosAfter(toks, x.Pos, x.Name)
							if pos.Line == 0 {
								pos = x.Pos
							}
							ck.errorf(pos, "", "unused macro definition: `%s`", x.Name)
						}
						return
					}
					// unused_macro_rules (allow-by-default): check if any rule was never matched.
					if ck.lintDenied("unused_macro_rules") && len(ck.in.g.usedMacroRules[x]) > 0 {
						used := ck.in.g.usedMacroRules[x]
						for idx, r := range x.Rules {
							if !used[idx] {
								pos := x.Pos
								if len(r.Matcher) > 0 {
									pos = r.Matcher[0].Pos
									if pos.Col > 1 {
										pos.Col--
									}
								}
								ck.errorf(pos, "", "rule #%d of macro `%s` is never used", idx+1, x.Name)
							}
						}
					}
				case *syntax.ModItem:
					if x.Inline {
						ck.withLintAttrs(x.InnerAttrs, func() { walk(x.Items) })
					}
				}
			})
		}
	}
	walk(f.Items)
}

// ---------------------------------------------------------------------------
// 6. dead_code_pub_in_binary (allow-by-default)

func (ck *checker) lintDeadCodePubInBinary(f *syntax.File) {
	if !ck.lintDenied("dead_code_pub_in_binary") {
		return
	}
	// Only binary crates: must have fn main and not a library crate_type.
	hasMain := false
	for _, it := range f.Items {
		if fn, ok := it.(*syntax.FnItem); ok && fn.Name == "main" {
			hasMain = true
			break
		}
	}
	if !hasMain || hasCrateType(f.Attrs, "lib") || hasCrateType(f.Attrs, "rlib") || hasCrateType(f.Attrs, "dylib") || hasCrateType(f.Attrs, "cdylib") || hasCrateType(f.Attrs, "staticlib") || hasCrateType(f.Attrs, "proc-macro") {
		return
	}
	// Compute names reachable from main (and test/no_mangle/export_name fns,
	// NOT from #[allow(dead_code)] dead helpers).
	byName := map[string]*syntax.FnItem{}
	for _, it := range f.Items {
		if fn, ok := it.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) {
			byName[fn.Name] = fn
		}
	}
	live := map[string]bool{}
	var queue []string
	for _, it := range f.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) {
			continue
		}
		if fn.Name == "main" || hasAttr(fn.Attrs, "no_mangle") || hasAttr(fn.Attrs, "export_name") || hasAttr(fn.Attrs, "test") || hasAttr(fn.Attrs, "bench") {
			live[fn.Name] = true
			queue = append(queue, fn.Name)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		fn := byName[cur]
		if fn == nil {
			continue
		}
		sc, un := mentionedNames(fn)
		for _, n := range append(sc, un...) {
			if !live[n] {
				live[n] = true
				queue = append(queue, n)
			}
		}
	}
	for _, it := range f.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) || !fn.Vis.Pub || fn.Vis.Scope != "" || fn.Name == "main" || strings.HasPrefix(fn.Name, "_") {
			continue
		}
		if !live[fn.Name] && ck.lintDenied("dead_code_pub_in_binary", fn.Attrs) {
			pos := fn.Sig.NamePos
			if pos.Line == 0 {
				pos = fn.Pos
			}
			ck.errorf(pos, "", "function `%s` is never used", fn.Name)
		}
	}
}

// ---------------------------------------------------------------------------
// 7. missing_docs on crate (allow-by-default)

func (ck *checker) lintMissingDocsCrate(f *syntax.File) {
	if !ck.lintDenied("missing_docs") {
		return
	}
	isLib := hasCrateType(f.Attrs, "lib") || hasCrateType(f.Attrs, "rlib") || hasCrateType(f.Attrs, "dylib") || hasCrateType(f.Attrs, "cdylib") || hasCrateType(f.Attrs, "proc-macro")
	if !isLib {
		return
	}
	for _, a := range f.Attrs {
		if a.Inner && a.Path == "doc" {
			return
		}
	}
	pos := syntax.Pos{Line: 1, Col: 1}
	if len(f.Attrs) > 0 {
		pos = f.Attrs[0].Pos
	}
	ck.errorf(pos, "", "missing documentation for the crate")
}

// ---------------------------------------------------------------------------
// 8. missing_copy_implementations (allow-by-default)

var copyPrimitiveNames = words("bool char i8 i16 i32 i64 i128 isize u8 u16 u32 u64 u128 usize f16 f32 f64 f128")

func (ck *checker) lintMissingCopyImpls(f *syntax.File) {
	hasImpl := map[string]bool{} // types with manual Copy, Drop, Iterator, or Future impl
	visitSyntax(f, func(n any) bool {
		if im, ok := n.(*syntax.ImplItem); ok && im.Trait != nil && len(im.Trait.Segments) > 0 {
			tn := im.Trait.Segments[len(im.Trait.Segments)-1].Name
			if tn == "Copy" || tn == "Drop" || tn == "Iterator" || tn == "Future" {
				if sn := selfName(im.SelfTy); sn != "" {
					hasImpl[sn] = true
				}
			}
		}
		return true
	})

	isTriviallyCopyType := func(t syntax.Type) bool {
		switch x := t.(type) {
		case *syntax.PathType:
			if x.Path != nil && len(x.Path.Segments) == 1 && copyPrimitiveNames[x.Path.Segments[0].Name] {
				return true
			}
		case *syntax.TupleType:
			return len(x.Elems) == 0
		}
		return false
	}

	var walk func(items []syntax.Item)
	walk = func(items []syntax.Item) {
		for _, it := range items {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) {
				continue
			}
			ck.withLintAttrs(attrs, func() {
				switch x := it.(type) {
				case *syntax.StructItem:
					if !x.Vis.Pub || x.Union || len(x.Generics.Params) > 0 || hasImpl[x.Name] || hasAttr(x.Attrs, "non_exhaustive") {
						return
					}
					for _, d := range deriveNames(x.Attrs) {
						if d == "Copy" {
							return
						}
					}
					allCopy := true
					for _, fl := range x.Fields {
						if !isTriviallyCopyType(fl.Type) {
							allCopy = false
							break
						}
					}
					if allCopy && ck.lintAllowByDefaultDenied("missing_copy_implementations") {
						ck.errorf(x.Pos, "", "type could implement `Copy`; consider adding `impl Copy`")
					}
				case *syntax.ModItem:
					if x.Inline {
						ck.withLintAttrs(x.InnerAttrs, func() { walk(x.Items) })
					}
				}
			})
		}
	}
	walk(f.Items)
}

// ---------------------------------------------------------------------------
// 9. c_void_returns (warn-by-default)

func isCVoidType(t syntax.Type) (syntax.Pos, bool) {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return syntax.Pos{}, false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name == "c_void" {
		return pt.Path.Pos, true
	}
	return syntax.Pos{}, false
}

func (ck *checker) lintCVoidReturns(f *syntax.File) {
	var walk func(items []syntax.Item)
	walk = func(items []syntax.Item) {
		for _, it := range items {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) {
				continue
			}
			ck.withLintAttrs(attrs, func() {
				switch x := it.(type) {
				case *syntax.FnItem:
					if pos, ok := isCVoidType(x.Sig.Ret); ok && ck.lintDenied("c_void_returns") {
						ck.errorf(pos, "", "`c_void` should not be used as a return type")
					}
				case *syntax.TypeAliasItem:
					if fp, ok := x.Type.(*syntax.FnPtrType); ok {
						if pos, ok := isCVoidType(fp.Ret); ok && ck.lintDenied("c_void_returns") {
							ck.errorf(pos, "", "`c_void` should not be used as a return type")
						}
					}
				case *syntax.ModItem:
					if x.Inline {
						ck.withLintAttrs(x.InnerAttrs, func() { walk(x.Items) })
					}
				case *syntax.ExternBlockItem:
					walk(x.Items)
				case *syntax.ImplItem:
					walk(x.Items)
				case *syntax.TraitItem:
					walk(x.Items)
				}
			})
		}
	}
	walk(f.Items)
}

// ---------------------------------------------------------------------------
// 10. absolute_paths_not_starting_with_crate (edition 2015, allow-by-default)

func (ck *checker) lintEdition2015Paths(f *syntax.File) {
	if ck.in.g.edition != syntax.Edition2015 || !ck.lintDenied("absolute_paths_not_starting_with_crate") {
		return
	}
	localMods := map[string]bool{}
	for _, it := range f.Items {
		if m, ok := it.(*syntax.ModItem); ok {
			localMods[m.Name] = true
		}
	}
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.Path:
			if x.Global && len(x.Segments) > 0 && localMods[x.Segments[0].Name] {
				ck.errorf(x.Pos, "", "absolute paths must start with `self`, `super`, `crate`, or an external crate name in the 2018 edition")
			}
		case *syntax.UseItem:
			if x.Tree != nil && len(x.Tree.Path) > 0 && ck.lintDenied("absolute_paths_not_starting_with_crate", x.Attrs) {
				first := x.Tree.Path[0]
				if first == "" && len(x.Tree.Path) > 1 {
					first = x.Tree.Path[1]
				}
				if localMods[first] {
					ck.errorf(x.Tree.Pos, "", "absolute paths must start with `self`, `super`, `crate`, or an external crate name in the 2018 edition")
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 11. unsafe_code on `unsafe extern` & missing_unsafe_on_extern &
//     internal_eq_trait_method_impls

func (ck *checker) lintExternAndUnsafe(f *syntax.File) {
	var walk func(items []syntax.Item)
	walk = func(items []syntax.Item) {
		for _, it := range items {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) {
				continue
			}
			ck.withLintAttrs(attrs, func() {
				switch x := it.(type) {
				case *syntax.ExternBlockItem:
					if x.Unsafe {
						if ck.lintDenied("unsafe_code") {
							ck.errorf(x.Pos, "", "usage of an `unsafe extern` block")
						}
					} else if ck.in.g.edition < syntax.Edition2024 && ck.lintDenied("missing_unsafe_on_extern") {
						ck.errorf(x.Pos, "", "extern blocks should be unsafe")
					}
				case *syntax.ImplItem:
					if x.Trait != nil && len(x.Trait.Segments) > 0 && x.Trait.Segments[len(x.Trait.Segments)-1].Name == "Eq" {
						for _, sub := range x.Items {
							if fn, ok := sub.(*syntax.FnItem); ok && fn.Name == "assert_receiver_is_total_eq" &&
								ck.lintDenied("internal_eq_trait_method_impls", fn.Attrs) {
								ck.errorf(fn.Pos, "", "`Eq::assert_receiver_is_total_eq` should never be implemented by hand")
							}
						}
					}
				case *syntax.ModItem:
					if x.Inline {
						ck.withLintAttrs(x.InnerAttrs, func() { walk(x.Items) })
					}
				}
			})
		}
	}
	walk(f.Items)
}

// ---------------------------------------------------------------------------
// 12. deprecated lint (warn-by-default)

func (ck *checker) lintDeprecated(f *syntax.File) {
	if !ck.lintDenied("deprecated") {
		return
	}
	// Collect deprecated items (qualified as `mod::item` or `item`).
	depMods := map[string]bool{}
	depItems := map[string]bool{}
	var collect func(items []syntax.Item, prefix string, inDep bool)
	collect = func(items []syntax.Item, prefix string, inDep bool) {
		for _, it := range items {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) {
				continue
			}
			dep := inDep || hasAttr(attrs, "deprecated")
			switch x := it.(type) {
			case *syntax.ModItem:
				if dep {
					depMods[x.Name] = true
				}
				if x.Inline {
					p := x.Name
					if prefix != "" {
						p = prefix + "::" + x.Name
					}
					collect(x.Items, p, dep)
				}
			case *syntax.StructItem:
				if dep {
					depItems[qualName(prefix, x.Name)] = true
				}
			case *syntax.EnumItem:
				if dep {
					depItems[qualName(prefix, x.Name)] = true
				}
			case *syntax.TypeAliasItem:
				if dep {
					depItems[qualName(prefix, x.Name)] = true
				}
			case *syntax.FnItem:
				if dep {
					depItems[qualName(prefix, x.Name)] = true
				}
			}
		}
	}
	collect(f.Items, "", false)
	if len(depMods) == 0 && len(depItems) == 0 {
		return
	}
	// Walk items, skipping anything inside a #[deprecated] item/module (rustc allows
	// deprecated code to use deprecated items without warning).
	var walk func(items []syntax.Item, inDep bool)
	walk = func(items []syntax.Item, inDep bool) {
		for _, it := range items {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) {
				continue
			}
			dep := inDep || hasAttr(attrs, "deprecated")
			if dep {
				continue
			}
			ck.withLintAttrs(attrs, func() {
				if !ck.lintDenied("deprecated") {
					return
				}
				switch x := it.(type) {
				case *syntax.UseItem:
					if x.Tree != nil && len(x.Tree.Path) >= 2 && depMods[x.Tree.Path[0]] {
						ck.errorf(x.Tree.Pos, "", "use of deprecated item `%s`", strings.Join(x.Tree.Path, "::"))
					}
				case *syntax.ModItem:
					if x.Inline {
						ck.withLintAttrs(x.InnerAttrs, func() { walk(x.Items, false) })
					}
				case *syntax.FnItem:
					if x.Body != nil {
						visitSyntax(x.Body, func(n any) bool {
							if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 && depMods[pe.Path.Segments[0].Name] {
								ck.errorf(pe.Pos, "", "use of deprecated item")
							}
							if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) >= 2 && depMods[pt.Path.Segments[0].Name] {
								ck.errorf(pt.Path.Pos, "", "use of deprecated item")
							}
							return true
						})
					}
				}
			})
		}
	}
	walk(f.Items, false)
}

func qualName(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "::" + name
}

// ---------------------------------------------------------------------------
// 13. Body-level lints:
//   - rust_2021_incompatible_closure_captures (edition < 2021, allow-by-default)
//   - non_shorthand_field_patterns (warn-by-default)
//   - redundant_semicolons on item statements (warn-by-default)
//   - trivial_casts & trivial_numeric_casts (allow-by-default)
//   - function_casts_as_integer (warn-by-default)
//   - undropped_manually_drops (deny-by-default, non-Copy inner)
//   - let_underscore_lock (deny-by-default)
//   - deref_nullptr (deny-by-default, non-ZST)
//   - invalid_null_arguments (deny-by-default)
//   - invalid_reference_casting (deny-by-default)
//   - unconditional_recursion (warn-by-default)
//   - ambiguous_negative_literals (allow-by-default)
//   - for_loops_over_fallibles (warn-by-default)
//   - map_unit_fn (warn-by-default)
//   - static_mut_refs (edition 2024 deny-by-default / earlier warn-by-default)
//   - irrefutable_let_patterns (warn-by-default)
//   - overlapping_range_endpoints & non_contiguous_range_endpoints (warn-by-default)
//   - unreachable_code in `while { return }` / `if { return }` (warn-by-default)

func (ck *checker) lintBodyExtras(f *syntax.File) {
	// Precompute crate-level info: structs/enums with Drop impl, Copy structs,
	// unit-returning functions, mutable statics, and function/constructor names.
	dropTypes := map[string]bool{"String": true, "Vec": true, "Box": true, "File": true, "CString": true}
	copyTypes := map[string]bool{}
	unitFns := map[string]bool{"drop": true}
	fnNames := map[string]bool{}
	mutStatics := map[string]bool{}
	sendWrapperTypes := map[string]bool{}
	structFieldTypes := map[string][]string{}

	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ImplItem:
			if x.Trait != nil && len(x.Trait.Segments) > 0 {
				tn := x.Trait.Segments[len(x.Trait.Segments)-1].Name
				sn := selfName(x.SelfTy)
				if sn != "" {
					switch tn {
					case "Drop":
						dropTypes[sn] = true
					case "Copy":
						copyTypes[sn] = true
					case "Send", "Sync":
						sendWrapperTypes[sn] = true
					}
				}
			}
		case *syntax.StructItem:
			for _, d := range deriveNames(x.Attrs) {
				if d == "Copy" {
					copyTypes[x.Name] = true
				}
			}
			if x.Kind == syntax.TupleFields {
				fnNames[x.Name] = true
			}
			for _, fl := range x.Fields {
				if pt, ok := fl.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
					structFieldTypes[x.Name] = append(structFieldTypes[x.Name], pt.Path.Segments[len(pt.Path.Segments)-1].Name)
				}
			}
		case *syntax.EnumItem:
			for _, v := range x.Variants {
				if v.Kind == syntax.TupleFields {
					fnNames[v.Name] = true
				}
			}
		case *syntax.FnItem:
			fnNames[x.Name] = true
			if x.Sig.Ret == nil {
				unitFns[x.Name] = true
			}
		case *syntax.StaticItem:
			if x.Mut {
				mutStatics[x.Name] = true
			}
		}
		return true
	})
	// Propagate Drop transitively through struct fields (1-2 passes).
	for pass := 0; pass < 3; pass++ {
		for s, fts := range structFieldTypes {
			for _, ft := range fts {
				if dropTypes[ft] {
					dropTypes[s] = true
				}
			}
		}
	}

	var walkItems func(items []syntax.Item)
	walkItems = func(items []syntax.Item) {
		for _, it := range items {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) {
				continue
			}
			ck.withLintAttrs(attrs, func() {
				switch x := it.(type) {
				case *syntax.FnItem:
					if x.Body != nil {
						ck.lintOneFnExtra(x, dropTypes, copyTypes, sendWrapperTypes, unitFns, fnNames, mutStatics)
					}
				case *syntax.ImplItem:
					walkItems(x.Items)
				case *syntax.TraitItem:
					walkItems(x.Items)
				case *syntax.ModItem:
					if x.Inline {
						ck.withLintAttrs(x.InnerAttrs, func() { walkItems(x.Items) })
					}
				}
			})
		}
	}
	walkItems(f.Items)
}

func (ck *checker) lintOneFnExtra(
	fn *syntax.FnItem,
	dropTypes, copyTypes, sendWrapperTypes, unitFns, fnNames, mutStatics map[string]bool,
) {
	// 1. unconditional_recursion (warn-by-default)
	if ck.lintDenied("unconditional_recursion") && fn.Sig.SelfParam == nil && alwaysRecurses(fn.Body, fn.Name) {
		ck.errorf(fn.Pos, "", "function cannot return without recursing")
	}

	// Track simple local variable origins inside this function body for high-precision lints.
	mdLocals := map[string]bool{}     // `let x = ManuallyDrop::new(non_copy);`
	nullLocals := map[string]bool{}   // `let p = ptr::null();` / `ptr::null_mut()`
	lockLocals := map[string]bool{}   // `let m = Mutex::new(...);` / `Arc::new(Mutex::new(...))`
	localTypes := map[string]string{} // simple known type name for local variables
	refLocals := map[string]string{}  // `let r: &T = ...`

	// Check fn params for simple types.
	for _, p := range fn.Sig.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok {
			if tn := simpleTypeName(p.Type); tn != "" {
				localTypes[ip.Name] = tn
			}
		}
	}

	// Helper: does expr construct a ManuallyDrop of a non-Copy value?
	isNonCopyManuallyDrop := func(e syntax.Expr) bool {
		e = unwrapBlockOrParen(e)
		if pe, ok := e.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
			return mdLocals[pe.Path.Segments[0].Name]
		}
		ce, ok := e.(*syntax.CallExpr)
		if !ok {
			return false
		}
		pe, ok := ce.Fn.(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
			return false
		}
		n := len(pe.Path.Segments)
		if pe.Path.Segments[n-2].Name != "ManuallyDrop" || pe.Path.Segments[n-1].Name != "new" || len(ce.Args) != 1 {
			return false
		}
		// Check that the argument is NOT a known Copy literal/type.
		arg := ce.Args[0]
		if _, isLit := arg.(*syntax.LitExpr); isLit {
			return false
		}
		if ape, ok := arg.(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
			name := ape.Path.Segments[0].Name
			if copyTypes[name] || copyTypes[localTypes[name]] || copyPrimitiveNames[localTypes[name]] {
				return false
			}
		}
		return true
	}

	isNullPtrExpr := func(e syntax.Expr) bool {
		if pe, ok := e.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
			return nullLocals[pe.Path.Segments[0].Name]
		}
		if ce, ok := e.(*syntax.CastExpr); ok {
			if isNullPtrCall(ce.X) {
				return true
			}
			if lit, ok := ce.X.(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && isZeroInt(lit.Text) {
				if ptr, ok := ce.Type.(*syntax.PtrType); ok && !isKnownZST(ptr.Elem) {
					return true
				}
			}
		}
		return isNullPtrCall(e)
	}

	isLockCall := func(e syntax.Expr) bool {
		return exprIsLockGuard(e, lockLocals)
	}

	visitSyntax(fn.Body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ItemStmt:
			// Nested items handled separately; skip descending into nested fn bodies for outer locals.
			if _, isFn := x.Item.(*syntax.FnItem); isFn {
				return false
			}
		case *syntax.BlockExpr:
			// redundant_semicolons: empty stmt `;` immediately after an ItemStmt (`fn inner() {};`)
			if ck.lintDenied("redundant_semicolons") {
				for i := 1; i < len(x.Stmts); i++ {
					if _, ok := x.Stmts[i].(*syntax.EmptyStmt); ok {
						if prev, prevItem := x.Stmts[i-1].(*syntax.ItemStmt); prevItem && prev.Item != nil {
							ck.errorf(prev.Item.ItemPos(), "", "unnecessary trailing semicolon")
						}
					}
				}
			}
		case *syntax.LetStmt:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			// Record simple local bindings.
			if ip, ok := x.Pat.(*syntax.IdentPat); ok && x.Init != nil {
				if isNonCopyManuallyDrop(x.Init) {
					mdLocals[ip.Name] = true
				}
				if isNullPtrExpr(x.Init) {
					nullLocals[ip.Name] = true
				}
				if isMutexOrRwLockInit(x.Init) {
					lockLocals[ip.Name] = true
				}
				if tn := simpleExprTypeName(x.Init, dropTypes); tn != "" {
					localTypes[ip.Name] = tn
				}
				if x.Type != nil {
					if rt, ok := x.Type.(*syntax.RefType); ok && !rt.Mut {
						if tn := simpleTypeName(rt.Elem); tn != "" {
							refLocals[ip.Name] = tn
						}
					}
					if tn := simpleTypeName(x.Type); tn != "" {
						localTypes[ip.Name] = tn
					}
				}
			}
			// let_underscore_lock (deny-by-default)
			if x.Init != nil && ck.lintLevelDeny("let_underscore_lock", true, x.Attrs) {
				if checkLetUnderscoreLock(x.Pat, x.Init, isLockCall) {
					pos := patStart(x.Pat)
					if pos.Line == 0 {
						pos = x.Pos
					}
					ck.errorf(pos, "", "non-binding let on a synchronization lock")
				}
			}
		case *syntax.StructPat:
			// non_shorthand_field_patterns (warn-by-default)
			if ck.lintDenied("non_shorthand_field_patterns") {
				for _, fp := range x.Fields {
					if fp.Shorthand {
						continue
					}
					if ip, ok := fp.Pat.(*syntax.IdentPat); ok && ip.Name == fp.Name && ip.Sub == nil {
						pos := ip.Pos
						if back := int32(len(fp.Name) + 2); pos.Col > back {
							pos.Col -= back
						}
						ck.errorf(pos, "", "the `%s:` in this pattern is redundant", fp.Name)
					}
				}
			}
		case *syntax.CastExpr:
			// trivial_numeric_casts (allow-by-default): `12i32 as i32`
			if ck.lintDenied("trivial_numeric_casts") {
				if lit, ok := x.X.(*syntax.LitExpr); ok && (lit.Kind == syntax.LitInt || lit.Kind == syntax.LitFloat) && lit.Suffix != "" {
					if tn := simpleTypeName(x.Type); tn == lit.Suffix {
						ck.errorf(startPos(x.X), "", "trivial numeric cast: `%s` as `%s`", tn, tn)
					}
				}
			}
			// trivial_casts (allow-by-default): `r as *const T` where `r: &T`
			if ck.lintDenied("trivial_casts") {
				if ptr, ok := x.Type.(*syntax.PtrType); ok && !ptr.Mut {
					if pe, ok := x.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
						if refT := refLocals[pe.Path.Segments[0].Name]; refT != "" && refT == simpleTypeName(ptr.Elem) {
							ck.errorf(x.Pos, "", "trivial cast: `&%s` as `*const %s`", refT, refT)
						}
					}
				}
			}
			// function_casts_as_integer (warn-by-default)
			if ck.lintDenied("function_casts_as_integer") {
				if tn := simpleTypeName(x.Type); tn == "usize" || tn == "isize" || tn == "u64" || tn == "i64" || tn == "u32" || tn == "i32" || tn == "u128" || tn == "i128" {
					if pe, ok := x.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
						last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
						if fnNames[last] || (len(pe.Path.Segments) >= 2 && (last == "len" || last == "new" || last == "default")) {
							ck.errorf(x.Pos, "", "direct cast of function item into an integer")
						}
					}
				}
			}
		case *syntax.CallExpr:
			// undropped_manually_drops (deny-by-default)
			if isDropCall(x.Fn) && len(x.Args) == 1 && isNonCopyManuallyDrop(x.Args[0]) &&
				ck.lintLevelDeny("undropped_manually_drops", true) {
				ck.errorf(x.Pos, "", "calls to `std::mem::drop` with `std::mem::ManuallyDrop` instead of the inner value does nothing")
			}
			// invalid_null_arguments (deny-by-default)
			if isNonNullPtrFn(x.Fn) && len(x.Args) >= 1 && isNullPtrExpr(x.Args[0]) &&
				ck.lintLevelDeny("invalid_null_arguments", true) {
				ck.errorf(x.Pos, "", "calling this function with a null pointer is undefined behavior")
			}
		case *syntax.UnaryExpr:
			// deref_nullptr (deny-by-default, non-ZST)
			if x.Op == "*" && ck.lintLevelDeny("deref_nullptr", true) {
				inner := unwrapParen(x.X)
				if isNullPtrDeref(inner) {
					ck.errorf(x.Pos, "", "dereferencing a null pointer")
				}
			}
			// ambiguous_negative_literals (allow-by-default): `-1f32.abs()`
			if x.Op == "-" && ck.lintDenied("ambiguous_negative_literals") {
				if mc, ok := x.X.(*syntax.MethodCallExpr); ok {
					if lit, ok := mc.Recv.(*syntax.LitExpr); ok && (lit.Kind == syntax.LitInt || lit.Kind == syntax.LitFloat) {
						ck.errorf(x.Pos, "", "`-` has lower precedence than method calls, which might be unexpected")
					}
				}
			}
		case *syntax.RefExpr:
			// invalid_reference_casting (deny-by-default): `&mut *(&x as *const T as *mut T)`
			if x.Mut && !x.Raw && ck.lintLevelDeny("invalid_reference_casting", true) {
				if un, ok := x.X.(*syntax.UnaryExpr); ok && un.Op == "*" && isConstRefCastToMutPtr(un.X) {
					ck.errorf(x.Pos, "", "casting `&T` to `&mut T` is undefined behavior")
				}
			}
		case *syntax.MethodCallExpr:
			// static_mut_refs (edition 2024 deny-by-default): `MUT_STATIC.method()`
			if pe, ok := x.Recv.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && mutStatics[pe.Path.Segments[0].Name] {
				if ck.lintLevelDeny("static_mut_refs", ck.in.g.edition >= syntax.Edition2024) {
					ck.errorf(pe.Pos, "", "creating a shared reference to mutable static")
				}
			}
		case *syntax.ExprStmt:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			// map_unit_fn (warn-by-default): `iter.map(unit_fn);`
			if x.Semi && ck.lintDenied("map_unit_fn", x.Attrs) {
				if mc, ok := x.Expr.(*syntax.MethodCallExpr); ok && mc.Method == "map" && len(mc.Args) == 1 {
					if isUnitFnArg(mc.Args[0], unitFns) {
						ck.errorf(mc.Pos, "", "`Iterator::map` call that discard the iterator's values")
					}
				}
			}
		case *syntax.ForExpr:
			// for_loops_over_fallibles (warn-by-default)
			if ck.lintDenied("for_loops_over_fallibles") && ck.isFallibleIterExpr(x.Iter) {
				ck.errorf(startPos(x.Iter), "", "for loop over an `Option`. This is more readably written as an `if let` statement")
			}
		case *syntax.IfExpr:
			// irrefutable_let_patterns (warn-by-default)
			if ck.lintDenied("irrefutable_let_patterns") {
				if lp, ok := x.Cond.(*syntax.LetExpr); ok && isTriviallyIrrefutablePat(lp.Pat) {
					ck.errorf(lp.Pos, "", "irrefutable `if let` pattern")
				}
			}
		case *syntax.WhileExpr:
			// irrefutable_let_patterns (warn-by-default)
			if ck.lintDenied("irrefutable_let_patterns") {
				if lp, ok := x.Cond.(*syntax.LetExpr); ok && isTriviallyIrrefutablePat(lp.Pat) {
					ck.errorf(lp.Pos, "", "irrefutable `while let` pattern")
				}
			}
			// unreachable_code: `while { return } { ... }`
			if ck.lintDenied("unreachable_code") && exprAlwaysDiverges(x.Cond) {
				ck.errorf(x.Body.Pos, "", "unreachable block in `if` or `while` expression")
			}
		case *syntax.MatchExpr:
			// overlapping_range_endpoints & non_contiguous_range_endpoints (warn-by-default)
			if ck.lintDenied("overlapping_range_endpoints") || ck.lintDenied("non_contiguous_range_endpoints") {
				ck.checkMatchRangeEndpoints(x)
			}
		case *syntax.ClosureExpr:
			// rust_2021_incompatible_closure_captures (edition < 2021, allow-by-default)
			if ck.in.g.edition < syntax.Edition2021 && ck.lintDenied("rust_2021_incompatible_closure_captures") {
				if closureTriggers2021CaptureLint(x, localTypes, dropTypes, sendWrapperTypes) {
					ck.errorf(x.Pos, "", "changes to closure capture in Rust 2021 will affect drop order")
				}
			}
		}
		return true
	})
}

func unwrapParen(e syntax.Expr) syntax.Expr {
	for {
		p, ok := e.(*syntax.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

func unwrapBlockOrParen(e syntax.Expr) syntax.Expr {
	for {
		switch x := e.(type) {
		case *syntax.ParenExpr:
			e = x.X
		case *syntax.BlockExpr:
			if len(x.Stmts) == 1 {
				if es, ok := x.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
					e = es.Expr
					continue
				}
			}
			return e
		default:
			return e
		}
	}
}

func simpleTypeName(t syntax.Type) string {
	if pt, ok := t.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
		return pt.Path.Segments[len(pt.Path.Segments)-1].Name
	}
	return ""
}

func simpleExprTypeName(e syntax.Expr, dropTypes map[string]bool) string {
	switch x := e.(type) {
	case *syntax.CallExpr:
		if pe, ok := x.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
			if len(pe.Path.Segments) >= 2 && (pe.Path.Segments[len(pe.Path.Segments)-1].Name == "new" || pe.Path.Segments[len(pe.Path.Segments)-1].Name == "from") {
				return pe.Path.Segments[len(pe.Path.Segments)-2].Name
			}
			return pe.Path.Segments[len(pe.Path.Segments)-1].Name
		}
	case *syntax.StructExpr:
		if x.Path != nil && len(x.Path.Segments) > 0 {
			return x.Path.Segments[len(x.Path.Segments)-1].Name
		}
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			if tn := simpleExprTypeName(el, dropTypes); tn != "" && dropTypes[tn] {
				return tn
			}
		}
	}
	return ""
}

func isZeroInt(s string) bool {
	s = strings.ReplaceAll(s, "_", "")
	v, err := strconv.ParseUint(s, 0, 64)
	return err == nil && v == 0
}

func isKnownZST(t syntax.Type) bool {
	if tt, ok := t.(*syntax.TupleType); ok && len(tt.Elems) == 0 {
		return true
	}
	return false
}

func isNullPtrCall(e syntax.Expr) bool {
	ce, ok := e.(*syntax.CallExpr)
	if !ok || len(ce.Args) != 0 {
		return false
	}
	pe, ok := ce.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
		return false
	}
	n := len(pe.Path.Segments)
	seg := pe.Path.Segments[n-1]
	if pe.Path.Segments[n-2].Name != "ptr" || (seg.Name != "null" && seg.Name != "null_mut") {
		return false
	}
	if seg.Args != nil && len(seg.Args.Args) == 1 && seg.Args.Args[0].Type != nil && isKnownZST(seg.Args.Args[0].Type) {
		return false
	}
	return true
}

func isNullPtrDeref(e syntax.Expr) bool {
	if ce, ok := e.(*syntax.CastExpr); ok {
		if lit, ok := ce.X.(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && isZeroInt(lit.Text) {
			if ptr, ok := ce.Type.(*syntax.PtrType); ok && !isKnownZST(ptr.Elem) {
				// Only judge known primitive/non-ZST pointee types to avoid ZST false positives.
				tn := simpleTypeName(ptr.Elem)
				if copyPrimitiveNames[tn] {
					return true
				}
			}
		}
	}
	if ce, ok := e.(*syntax.CallExpr); ok && len(ce.Args) == 0 {
		if pe, ok := ce.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 {
			n := len(pe.Path.Segments)
			seg := pe.Path.Segments[n-1]
			if pe.Path.Segments[n-2].Name == "ptr" && (seg.Name == "null" || seg.Name == "null_mut") {
				if seg.Args != nil && len(seg.Args.Args) == 1 && seg.Args.Args[0].Type != nil {
					if copyPrimitiveNames[simpleTypeName(seg.Args.Args[0].Type)] {
						return true
					}
				}
			}
		}
	}
	return false
}

func isDropCall(fn syntax.Expr) bool {
	pe, ok := fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return false
	}
	last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
	if last != "drop" {
		return false
	}
	return len(pe.Path.Segments) == 1 || pe.Path.Segments[len(pe.Path.Segments)-2].Name == "mem"
}

func isNonNullPtrFn(fn syntax.Expr) bool {
	pe, ok := fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
		return false
	}
	n := len(pe.Path.Segments)
	if pe.Path.Segments[n-2].Name != "ptr" {
		return false
	}
	switch pe.Path.Segments[n-1].Name {
	case "write", "write_volatile", "write_unaligned", "read", "read_volatile", "read_unaligned",
		"copy", "copy_nonoverlapping", "swap", "swap_nonoverlapping", "replace":
		return true
	}
	return false
}

func isConstRefCastToMutPtr(e syntax.Expr) bool {
	// Matches `(&x as *const T) as *mut T` or `(&x as *const T as *mut T)`.
	c1, ok := unwrapParen(e).(*syntax.CastExpr)
	if !ok {
		return false
	}
	p1, ok := c1.Type.(*syntax.PtrType)
	if !ok || !p1.Mut {
		return false
	}
	c2, ok := unwrapParen(c1.X).(*syntax.CastExpr)
	if !ok {
		return false
	}
	p2, ok := c2.Type.(*syntax.PtrType)
	if !ok || p2.Mut {
		return false
	}
	re, ok := unwrapParen(c2.X).(*syntax.RefExpr)
	return ok && !re.Mut && !re.Raw
}

func isMutexOrRwLockInit(e syntax.Expr) bool {
	ce, ok := e.(*syntax.CallExpr)
	if !ok {
		return false
	}
	pe, ok := ce.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
		return false
	}
	n := len(pe.Path.Segments)
	ty := pe.Path.Segments[n-2].Name
	if ty == "Mutex" || ty == "RwLock" {
		return true
	}
	if (ty == "Arc" || ty == "Rc" || ty == "Box") && len(ce.Args) == 1 {
		return isMutexOrRwLockInit(ce.Args[0])
	}
	return false
}

func exprIsLockGuard(e syntax.Expr, lockLocals map[string]bool) bool {
	switch x := e.(type) {
	case *syntax.MethodCallExpr:
		switch x.Method {
		case "unwrap", "expect":
			return exprIsLockGuard(x.Recv, lockLocals)
		case "lock", "try_lock", "read", "try_read", "write", "try_write":
			if pe, ok := x.Recv.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
				return lockLocals[pe.Path.Segments[0].Name]
			}
		}
	case *syntax.MacroExpr:
		if x.Mac != nil && x.Mac.Path != nil && len(x.Mac.Path.Segments) == 1 && x.Mac.Path.Segments[0].Name == "dbg" {
			// Check tokens inside dbg!(m.lock()...)
			for i := 0; i+2 < len(x.Mac.Tokens); i++ {
				if x.Mac.Tokens[i].Kind == syntax.Ident && lockLocals[x.Mac.Tokens[i].Text] &&
					x.Mac.Tokens[i+1].Is(".") &&
					(x.Mac.Tokens[i+2].Is("lock") || x.Mac.Tokens[i+2].Is("try_lock") || x.Mac.Tokens[i+2].Is("read") || x.Mac.Tokens[i+2].Is("write")) {
					return true
				}
			}
		}
	}
	return false
}

func checkLetUnderscoreLock(pat syntax.Pat, init syntax.Expr, isLock func(syntax.Expr) bool) bool {
	switch p := pat.(type) {
	case *syntax.WildPat:
		return isLock(init)
	case *syntax.TuplePat:
		if te, ok := init.(*syntax.TupleExpr); ok && len(p.Elems) == len(te.Elems) {
			for i := range p.Elems {
				if checkLetUnderscoreLock(p.Elems[i], te.Elems[i], isLock) {
					return true
				}
			}
		}
	}
	return false
}

func isUnitFnArg(e syntax.Expr, unitFns map[string]bool) bool {
	switch x := e.(type) {
	case *syntax.PathExpr:
		if x.Path != nil && len(x.Path.Segments) > 0 {
			return unitFns[x.Path.Segments[len(x.Path.Segments)-1].Name]
		}
	case *syntax.ClosureExpr:
		if b, ok := x.Body.(*syntax.BlockExpr); ok {
			if len(b.Stmts) == 0 {
				return true
			}
			last := b.Stmts[len(b.Stmts)-1]
			if es, ok := last.(*syntax.ExprStmt); ok && es.Semi {
				return true
			}
		}
	}
	return false
}

func (ck *checker) isFallibleIterExpr(e syntax.Expr) bool {
	if me, ok := e.(*syntax.MacroExpr); ok && ck.in.findMacro(me.Mac.Path, ck.mod) != nil {
		var exp syntax.Expr
		ck.quiet(func() { exp = ck.in.expandExprMacro(me.Mac, ck.frame()) })
		if exp != nil {
			e = exp
		}
	}
	switch x := e.(type) {
	case *syntax.PathExpr:
		if x.Path != nil && len(x.Path.Segments) > 0 && x.Path.Segments[len(x.Path.Segments)-1].Name == "None" {
			return true
		}
	case *syntax.CallExpr:
		if pe, ok := x.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
			n := pe.Path.Segments[len(pe.Path.Segments)-1].Name
			if n == "Some" || n == "Ok" || n == "Err" {
				return true
			}
		}
	case *syntax.MethodCallExpr:
		if x.Method == "next" && len(x.Args) == 0 {
			return true
		}
	}
	return false
}

func isTriviallyIrrefutablePat(p syntax.Pat) bool {
	switch x := p.(type) {
	case *syntax.WildPat:
		return true
	case *syntax.IdentPat:
		// Only lowercase ident with no subpat (avoid matching consts/unit variants).
		if x.Sub != nil || x.Name == "" {
			return false
		}
		r := rune(x.Name[0])
		return unicode.IsLower(r) || r == '_'
	case *syntax.TuplePat:
		for _, el := range x.Elems {
			if !isTriviallyIrrefutablePat(el) {
				return false
			}
		}
		return true
	}
	return false
}

func exprAlwaysDiverges(e syntax.Expr) bool {
	switch x := e.(type) {
	case *syntax.ReturnExpr, *syntax.BreakExpr, *syntax.ContinueExpr:
		return true
	case *syntax.BlockExpr:
		for _, s := range x.Stmts {
			if es, ok := s.(*syntax.ExprStmt); ok && exprAlwaysDiverges(es.Expr) {
				return true
			}
		}
	}
	return false
}

func alwaysRecurses(e syntax.Expr, name string) bool {
	if e == nil {
		return false
	}
	switch x := e.(type) {
	case *syntax.CallExpr:
		if pe, ok := x.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name {
			return true
		}
		for _, a := range x.Args {
			if alwaysRecurses(a, name) {
				return true
			}
		}
	case *syntax.BlockExpr:
		for _, s := range x.Stmts {
			switch s := s.(type) {
			case *syntax.ExprStmt:
				if alwaysRecurses(s.Expr, name) {
					return true
				}
			case *syntax.LetStmt:
				if s.Init != nil && alwaysRecurses(s.Init, name) {
					return true
				}
			}
		}
	case *syntax.IfExpr:
		if alwaysRecurses(x.Cond, name) {
			return true
		}
		if x.Else != nil && alwaysRecurses(x.Then, name) && alwaysRecurses(x.Else, name) {
			return true
		}
	case *syntax.ReturnExpr:
		return alwaysRecurses(x.X, name)
	case *syntax.UnaryExpr:
		return alwaysRecurses(x.X, name)
	case *syntax.BinaryExpr:
		return alwaysRecurses(x.L, name) || (x.Op != "&&" && x.Op != "||" && alwaysRecurses(x.R, name))
	case *syntax.ParenExpr:
		return alwaysRecurses(x.X, name)
	}
	return false
}

func (ck *checker) checkMatchRangeEndpoints(m *syntax.MatchExpr) {
	type rng struct {
		lo, hi int64
		incl   bool
		pos    syntax.Pos
	}
	var ranges []rng
	parseIntLit := func(e syntax.Expr) (int64, bool) {
		lit, ok := e.(*syntax.LitExpr)
		if !ok || lit.Kind != syntax.LitInt {
			return 0, false
		}
		v, err := strconv.ParseInt(strings.ReplaceAll(lit.Text, "_", ""), 0, 64)
		return v, err == nil
	}
	for _, arm := range m.Arms {
		if arm.Guard != nil {
			continue
		}
		p := arm.Pat
		if mp, ok := p.(*syntax.MacroPat); ok && ck.in.findMacro(mp.Mac.Path, ck.mod) != nil {
			ck.quiet(func() { p = ck.in.expandPatMacro(mp.Mac, ck.frame()) })
		}
		rp, ok := p.(*syntax.RangePat)
		if !ok || rp.Lo == nil || rp.Hi == nil {
			continue
		}
		lo, ok1 := parseIntLit(rp.Lo)
		hi, ok2 := parseIntLit(rp.Hi)
		if ok1 && ok2 {
			ranges = append(ranges, rng{lo: lo, hi: hi, incl: rp.Inclusive, pos: startPos(rp.Lo)})
		}
	}
	denyOverlap := ck.lintDenied("overlapping_range_endpoints")
	denyGap := ck.lintDenied("non_contiguous_range_endpoints")
	for i := 0; i < len(ranges); i++ {
		for j := i + 1; j < len(ranges); j++ {
			a, b := ranges[i], ranges[j]
			if denyOverlap && a.incl && b.incl && (a.hi == b.lo || b.hi == a.lo) {
				ck.errorf(b.pos, "", "multiple patterns overlap on their endpoints")
			}
			if denyGap {
				if !a.incl && a.hi+1 == b.lo {
					ck.errorf(a.pos, "", "multiple ranges are one apart")
				} else if !b.incl && b.hi+1 == a.lo {
					ck.errorf(b.pos, "", "multiple ranges are one apart")
				}
			}
		}
	}
}

// closureTriggers2021CaptureLint checks whether a closure in edition < 2021
// accesses a projection (field/deref) of a captured local whose type (or a
// sibling field) has a Drop impl or manual Send/Sync impl, which changes drop
// order or auto-trait impls in Rust 2021.
func closureTriggers2021CaptureLint(
	cl *syntax.ClosureExpr,
	localTypes map[string]string,
	dropTypes, sendWrapperTypes map[string]bool,
) bool {
	params := map[string]bool{}
	for _, p := range cl.Params {
		visitSyntax(p.Pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok {
				params[ip.Name] = true
			}
			return true
		})
	}
	// Collect local variables declared inside the closure itself.
	innerLocals := map[string]bool{}
	visitSyntax(cl.Body, func(n any) bool {
		if ls, ok := n.(*syntax.LetStmt); ok {
			visitSyntax(ls.Pat, func(m any) bool {
				if ip, ok := m.(*syntax.IdentPat); ok {
					innerLocals[ip.Name] = true
				}
				return true
			})
		}
		return true
	})
	interesting := func(name string) bool {
		if params[name] || innerLocals[name] {
			return false
		}
		tn := localTypes[name]
		return tn != "" && (dropTypes[tn] || sendWrapperTypes[tn])
	}
	triggered := false
	visitSyntax(cl.Body, func(n any) bool {
		if triggered {
			return false
		}
		switch x := n.(type) {
		case *syntax.FieldExpr:
			if pe, ok := x.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
				if interesting(pe.Path.Segments[0].Name) {
					triggered = true
				}
			}
		case *syntax.UnaryExpr:
			if x.Op == "*" {
				if pe, ok := x.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					if interesting(pe.Path.Segments[0].Name) {
						triggered = true
					}
				}
			}
		case *syntax.MacroCall:
			// E.g. `dbg!(a.0)` inside closure body.
			for i := 0; i+1 < len(x.Tokens); i++ {
				if x.Tokens[i].Kind == syntax.Ident && x.Tokens[i+1].Is(".") && interesting(x.Tokens[i].Text) {
					triggered = true
					break
				}
			}
		}
		return !triggered
	})
	return triggered
}
