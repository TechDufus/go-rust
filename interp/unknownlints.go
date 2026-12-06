package interp

import "github.com/TechDufus/go-rust/syntax"

// unknownLints reports the lint names of allow/warn/deny/forbid/expect
// attributes rustc does not know (`#![allow(nonex_lint)]`, a bare tool name
// such as `clippy`), where unknown_lints is denied (also through
// `warnings`): on the crate and on items, inline modules and the members of
// impls, traits and extern blocks. Tool lints (`clippy::x`) are not judged,
// nor crates that enable unstable features (which may add lints).
func (ck *checker) unknownLints(f *syntax.File) {
	if ck.anyFeature() {
		return
	}
	ck.lintNamesKnown(f.Attrs)
	ck.unknownLintItems(f.Items)
}

func (ck *checker) unknownLintItems(items []syntax.Item) {
	for _, it := range items {
		attrs := itemAttrs(it)
		if !ck.in.cfgAttrs(attrs) {
			continue
		}
		levels := attrs
		if m, ok := it.(*syntax.ModItem); ok && m.Inline {
			levels = append(append([]syntax.Attr(nil), attrs...), m.InnerAttrs...)
		}
		ck.withLintAttrs(levels, func() {
			ck.lintNamesKnown(levels)
			switch it := it.(type) {
			case *syntax.ModItem:
				ck.unknownLintItems(it.Items)
			case *syntax.ImplItem:
			case *syntax.ExternBlockItem:
				ck.unknownLintItems(it.Items)
			}
		})
	}
}

// lintNamesKnown checks the lint names of the lint-level attributes attrs.
func (ck *checker) lintNamesKnown(attrs []syntax.Attr) {
	for _, a := range attrs {
		switch a.Path {
		case "allow", "warn", "deny", "forbid", "expect":
		default:
			continue
		}
		toks := a.Tokens
		for i, t := range toks {
			if t.Kind != syntax.Ident || i > 0 && toks[i-1].Is("::") {
				continue
			}
			if i+1 < len(toks) && toks[i+1].Is("::") {
				if !lintTools[t.Text] {
					path := t.Text
					for j := i + 1; j+1 < len(toks) && toks[j].Is("::") && toks[j+1].Kind == syntax.Ident; j += 2 {
						path += "::" + toks[j+1].Text
					}
					ck.errorf(t.Pos, "E0710", "unknown tool name `%s` found in scoped lint: `%s`", t.Text, path)
				}
				continue
			}
			if i > 0 && toks[i-1].Is("=") || i+1 < len(toks) && toks[i+1].Is("=") {
				continue // `reason = ".."`
			}
			if !rustcLints[t.Text] && ck.lintDenied("unknown_lints") {
				ck.errorf(t.Pos, "", "unknown lint: `%s`", t.Text)
			}
		}
	}
}

// lintTools are the tools whose scoped lints (`clippy::x`) rustc accepts.
var lintTools = map[string]bool{"clippy": true, "rustdoc": true, "rustc": true}
