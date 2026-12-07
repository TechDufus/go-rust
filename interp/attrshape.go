package interp

import (
	"reflect"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// attrShapes checks every attribute of file f: those of nodes cfg strips
// too for `cfg`/`cfg_attr` themselves (rustc validates them before
// stripping), the others only where the node is kept.
func (ck *checker) attrShapes(f *syntax.File) {
	attrType := reflect.TypeOf([]syntax.Attr(nil))
	parents := collectAttrParents(f)
	visitSyntax(f, func(n any) bool {
		v := reflect.ValueOf(n)
		for v.Kind() == reflect.Pointer {
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return true
		}
		target, fn := parents.attrTarget(n)
		for _, name := range []string{"Attrs", "InnerAttrs"} {
			fv := v.FieldByName(name)
			if !fv.IsValid() || fv.Type() != attrType {
				continue
			}
			attrs := fv.Interface().([]syntax.Attr)
			kept := ck.in.cfgAttrs(attrs)
			for _, a := range attrs {
				if kept || a.Path == "cfg" || a.Path == "cfg_attr" {
					ck.attrShape(a)
					ck.attrSafety(a)
				}
				if kept {
					ck.attrTargetCheck(a, attrs, target, fn)
					if a.Path == "derive" && !a.Inner {
						ck.unknownDerives(a, parents)
					}
				}
			}
			if !kept {
				return false
			}
			if attrMacroOn(attrs) {
				// An attribute macro gorust does not expand rewrites the
				// node: what is inside is not judged.
				return false
			}
		}
		// Variants are values, not nodes of the walk.
		if e, ok := n.(*syntax.EnumItem); ok {
			for _, vr := range e.Variants {
				if ck.in.cfgAttrs(vr.Attrs) {
					for _, a := range vr.Attrs {
						ck.attrSafety(a)
						ck.attrTargetCheck(a, vr.Attrs, "enum variants", false)
					}
				}
			}
		}
		return true
	})
	ck.attrExtra(f)
}

// unsafeAttrs are the attributes that must be written `#[unsafe(..)]` in
// edition 2024 (and may be in earlier ones).
var unsafeAttrs = map[string]bool{"no_mangle": true, "export_name": true, "link_section": true, "naked": true, "ffi_pure": true, "ffi_const": true}

// attrSafety checks how an attribute is written against its safety: only
// unsafe attributes may be wrapped in `unsafe(..)`, and in edition 2024 they
// must be (before, under the unsafe_attr_outside_unsafe lint).
func (ck *checker) attrSafety(a syntax.Attr) {
	if a.UnsafePos.Line > 0 {
		if !unsafeAttrs[a.Path] && a.Path != "" && !(strings.HasPrefix(a.Path, "diagnostic::") && a.Path != "diagnostic::on_unimplemented" && a.Path != "diagnostic::do_not_recommend") {
			ck.errorf(a.UnsafePos, "", "`%s` is not an unsafe attribute", a.Path)
		}
		return
	}
	if !unsafeAttrs[a.Path] {
		return
	}
	if ck.in.g.edition >= syntax.Edition2024 {
		ck.errorf(attrNamePos(a), "", "unsafe attribute used without unsafe")
	}
}

// unsafeAttrLint reports unsafe attributes written without `unsafe` before
// edition 2024 where unsafe_attr_outside_unsafe is denied, at the lint
// levels of the enclosing items.
func (ck *checker) unsafeAttrLint(items []syntax.Item) {
	if ck.in.g.edition >= syntax.Edition2024 {
		return
	}
	for _, it := range items {
		attrs := itemAttrs(it)
		if !ck.in.cfgAttrs(attrs) {
			continue
		}
		ck.withLintAttrs(attrs, func() {
			for _, a := range attrs {
				if unsafeAttrs[a.Path] && a.UnsafePos.Line == 0 && ck.lintDenied("unsafe_attr_outside_unsafe") {
					ck.errorf(attrNamePos(a), "", "unsafe attribute used without unsafe")
				}
			}
			switch it := it.(type) {
			case *syntax.ModItem:
				ck.unsafeAttrLint(it.Items)
			case *syntax.ImplItem:
				ck.unsafeAttrLint(it.Items)
			case *syntax.TraitItem:
				ck.unsafeAttrLint(it.Items)
			case *syntax.ExternBlockItem:
				ck.unsafeAttrLint(it.Items)
			}
		})
	}
}

// Malformed built-in attribute input (E0539, E0565): attributes whose
// arguments do not have the form rustc's attribute template allows. E0565
// is a literal where none is allowed (or any argument of a word-only
// attribute), E0539 every other malformed input.

// wordOnlyAttrs take no arguments.
var wordOnlyAttrs = map[string]bool{"cold": true, "track_caller": true, "non_exhaustive": true, "no_mangle": true}

// reprHints are the `repr` hints taking no argument.
var reprHints = map[string]bool{
	"C": true, "Rust": true, "transparent": true, "simd": true, "packed": true,
	"u8": true, "u16": true, "u32": true, "u64": true, "u128": true, "usize": true,
	"i8": true, "i16": true, "i32": true, "i64": true, "i128": true, "isize": true,
}

// attrForm splits an attribute's tokens into its form: a word (no
// tokens), a list (the items between the parentheses, split at top-level
// commas) or a name-value (the tokens after `=`).
func attrForm(toks []syntax.Token) (word bool, list [][]syntax.Token, isList bool, value []syntax.Token, isValue bool) {
	switch {
	case len(toks) == 0:
		return true, nil, false, nil, false
	case toks[0].Is("=") && len(toks) > 1:
		return false, nil, false, toks[1:], true
	case toks[0].Is("(") && toks[len(toks)-1].Is(")"):
		return false, splitTopCommas(toks[1 : len(toks)-1]), true, nil, false
	}
	return false, nil, false, nil, false
}

// splitTopCommas splits tokens at commas outside any delimiter, dropping
// empty pieces (a trailing comma).
func splitTopCommas(toks []syntax.Token) [][]syntax.Token {
	var out [][]syntax.Token
	depth, start := 0, 0
	for i, t := range toks {
		switch {
		case t.Is("(") || t.Is("[") || t.Is("{"):
			depth++
		case t.Is(")") || t.Is("]") || t.Is("}"):
			depth--
		case t.Is(",") && depth == 0:
			if i > start {
				out = append(out, toks[start:i])
			}
			start = i + 1
		}
	}
	if start < len(toks) {
		out = append(out, toks[start:])
	}
	return out
}

// strValue reports whether an attribute value may be a string: a plain
// string literal, or a macro call or macro fragment (`concat!(..)`,
// `$doc`) whose expansion is not judged.
func strValue(toks []syntax.Token) bool {
	if len(toks) == 1 && toks[0].Kind == syntax.Interp {
		return true
	}
	if len(toks) >= 2 && toks[0].Kind == syntax.Ident && toks[1].Is("!") {
		return true
	}
	return len(toks) == 1 && toks[0].Kind == syntax.Str && toks[0].Suffix == ""
}

func isLit(t syntax.Token) bool { return t.IsLiteral() }

// attrShape reports a malformed built-in attribute (E0539/E0565) at the
// attribute's path, as rustc does. Only forms rustc certainly rejects are
// judged; anything else is accepted.
func (ck *checker) attrShape(a syntax.Attr) {
	code := ""
	word, list, isList, value, isValue := attrForm(a.Tokens)
	formed := word || isList || isValue
	if isValue && (builtinAttrs[a.Path] || strings.HasPrefix(a.Path, "diagnostic::")) && !attrLitValue(a.Path, a.Inner, value) {
		ck.errorf(value[0].Pos, "", "attribute value must be a literal")
		return
	}
	if a.Inner && limitAttrs[a.Path] && a.Path != "recursion_limit" {
		if badLimit(a) {
			ck.errorf(a.Pos, "", "`limit` must be a non-negative integer")
		}
		return
	}
	switch {
	case !formed:
		return
	case wordOnlyAttrs[a.Path]:
		if !word {
			code = "E0565"
		}
	case a.Path == "repr":
		code = reprShape(list, isList)
	case a.Path == "must_use":
		if isList || isValue && !strValue(value) {
			code = "E0539"
		}
	case a.Path == "inline":
		if isValue || isList && !(len(list) == 1 && len(list[0]) == 1 && (list[0][0].Is("always") || list[0][0].Is("never"))) {
			code = "E0539"
		}
	case a.Path == "deprecated":
		code = deprecatedShape(list, isList, value, isValue)
	case a.Path == "link_name" || a.Path == "crate_type" || a.Path == "recursion_limit":
		if !isValue || !strValue(value) {
			code = "E0539"
		}
	case a.Path == "windows_subsystem":
		if !isValue || !strValue(value) || value[0].Kind == syntax.Str && value[0].Val != "console" && value[0].Val != "windows" {
			code = "E0539"
		}
	case a.Path == "link":
		if word || isValue {
			code = "E0539"
		}
	case a.Path == "macro_use":
		if isValue {
			code = "E0539"
		}
	case a.Path == "cfg":
		if !isList || len(list) != 1 {
			code = "E0539"
		} else {
			code = cfgPredShape(list[0])
		}
	case a.Path == "cfg_attr":
		if !isList || len(list) == 0 {
			code = "E0539"
		} else {
			code = cfgPredShape(list[0])
		}
	}
	if c := attrE0805Code(a.Path, list, isList); c != "" {
		code = c
	}
	if code == "" {
		return
	}
	ck.errorf(attrNamePos(a), code, "malformed `%s` attribute input", a.Path)
}

// limitAttrs are the crate attributes whose value is a limit
// (`#![recursion_limit = "256"]`).
var limitAttrs = map[string]bool{"recursion_limit": true, "type_length_limit": true, "move_size_limit": true, "pattern_complexity_limit": true}

// badLimit reports whether limit attribute a has a string value that is not
// a non-negative integer fitting in 64 bits.
func badLimit(a syntax.Attr) bool {
	_, _, _, value, isValue := attrForm(a.Tokens)
	if !isValue || len(value) != 1 || value[0].Kind != syntax.Str {
		return false
	}
	v := value[0].Val
	_, err := strconv.ParseUint(v, 10, 64)
	return err != nil || v == "" || v[0] == '+'
}

func limitValue(a syntax.Attr) int {
	_, _, _, value, isValue := attrForm(a.Tokens)
	if isValue && len(value) == 1 && value[0].Kind == syntax.Str {
		if n, err := strconv.Atoi(value[0].Val); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// attrLitValue reports whether value may be the value of the built-in
// key-value attribute path: a literal (also negated), a macro fragment, or a
// macro call, which is expanded except in the crate attributes rustc reads
// before expansion (`#![crate_name = concat!(..)]`).
func attrLitValue(path string, inner bool, value []syntax.Token) bool {
	for _, t := range value {
		if t.Kind == syntax.Interp {
			return true
		}
	}
	if len(value) == 2 && value[0].Is("-") {
		value = value[1:]
	}
	if len(value) == 1 && (value[0].IsLiteral() || value[0].Is("true") || value[0].Is("false")) {
		return true
	}
	if inner && earlyCrateAttrs[path] {
		return false
	}
	// A macro call: a path (`core::include_str`) followed by `!`.
	i := 0
	if i < len(value) && value[i].Is("::") {
		i++
	}
	for i < len(value) && value[i].Kind == syntax.Ident {
		i++
		if i < len(value) && value[i].Is("::") {
			i++
			continue
		}
		break
	}
	return i > 0 && i < len(value) && value[i].Is("!")
}

// earlyCrateAttrs are read before macro expansion.
var earlyCrateAttrs = map[string]bool{"crate_name": true, "crate_type": true, "recursion_limit": true, "type_length_limit": true}

func reprShape(list [][]syntax.Token, isList bool) string {
	if !isList || len(list) == 0 {
		return "E0539"
	}
	for _, it := range list {
		switch {
		case isLit(it[0]):
			return "E0565"
		case it[0].Kind != syntax.Ident:
			return "E0539"
		case len(it) == 1:
			if !reprHints[it[0].Text] {
				return "E0539" // `align` needs its argument; unknown hints
			}
		case (it[0].Is("align") || it[0].Is("packed")) && len(it) == 4 && it[1].Is("(") && it[3].Is(")"):
			if reprAlignInvalid(it[2]) {
				return "E0589"
			}
		default:
			return "E0539"
		}
	}
	return ""
}

func deprecatedShape(list [][]syntax.Token, isList bool, value []syntax.Token, isValue bool) string {
	switch {
	case isValue:
		if !strValue(value) {
			return "E0539"
		}
	case isList:
		for _, it := range list {
			switch {
			case isLit(it[0]):
				return "E0565"
			case len(it) >= 3 && it[1].Is("=") && it[0].Kind == syntax.Ident && !strValue(it[2:]):
				return "E0539"
			}
		}
	}
	return ""
}

// cfgPredShape judges one cfg predicate: a literal or an unknown
// predicate with arguments is E0539, a path or path keyword E0565.
func cfgPredShape(p []syntax.Token) string {
	if len(p) == 0 {
		return "E0539"
	}
	t := p[0]
	switch {
	case isLit(t):
		return "E0539"
	case t.Kind != syntax.Ident:
		return ""
	case t.Is("crate") || t.Is("super") || t.Is("self") || t.Is("Self"):
		return "E0565"
	case len(p) > 1 && p[1].Is("::"):
		return "E0565"
	case len(p) > 1 && p[1].Is("("):
		switch t.Text {
		case "any", "all", "not":
			if !p[len(p)-1].Is(")") {
				return ""
			}
			if c := cfgNotE0805(p); c != "" {
				return c
			}
			for _, sub := range splitTopCommas(p[2 : len(p)-1]) {
				if c := cfgPredShape(sub); c != "" {
					return c
				}
			}
			return ""
		case "version", "target":
			return ""
		}
		if !strings.HasPrefix(t.Text, "r#") {
			return "E0539"
		}
	}
	return ""
}
