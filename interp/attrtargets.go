package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Attribute targets: built-in attributes on a kind of node they do not
// apply to. rustc reports most as errors without a code ("the `inline`
// attribute cannot be used on structs"), and some as unused_attributes
// warnings (`cold` off functions, `must_use` on modules, `inline` on a
// required trait method), at the attribute's name.

// attrParents records which items sit in a trait, an impl or an extern
// block (their target names differ), and what may supply derive macros:
// the names `use` imports, and deriveOff when an `extern crate` of another
// crate or a glob import (whose names are not known here) may (derives
// then are not judged).
type attrParents struct {
	trait, impl, foreign map[syntax.Item]bool
	imported             map[string]bool
	deriveOff            bool
}

func collectAttrParents(f *syntax.File) attrParents {
	ps := attrParents{trait: map[syntax.Item]bool{}, impl: map[syntax.Item]bool{}, foreign: map[syntax.Item]bool{}, imported: map[string]bool{}}
	visitSyntax(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.TraitItem:
			for _, it := range x.Items {
				ps.trait[it] = true
			}
		case *syntax.ImplItem:
			for _, it := range x.Items {
				ps.impl[it] = true
			}
		case *syntax.ExternBlockItem:
			for _, it := range x.Items {
				ps.foreign[it] = true
			}
		case *syntax.ExternCrateItem:
			switch x.Name {
			case "std", "core", "alloc", "test":
			default:
				ps.deriveOff = true
			}
		case *syntax.UseTree:
			switch {
			case x.Glob:
				ps.deriveOff = true
			case len(x.Children) == 0 && x.Rename != "":
				ps.imported[x.Rename] = true
			case len(x.Children) == 0 && len(x.Path) > 0:
				ps.imported[x.Path[len(x.Path)-1]] = true
			}
		}
		return true
	})
	return ps
}

// stdDerives are the derive macros of std's prelude.
var stdDerives = words("Clone Copy Debug Default Eq Hash Ord PartialEq PartialOrd")

// unknownDerives reports each single-name derive of a that names no derive
// macro in scope ("cannot find derive macro `X` in this scope", at the
// name).
func (ck *checker) unknownDerives(a syntax.Attr, ps attrParents) {
	_, list, isList, _, _ := attrForm(a.Tokens)
	if !isList {
		return
	}
	for _, h := range list {
		// Derive trait paths cannot have arguments: `#[derive(Foo(bar))]` or `#[derive(Foo = 1)]`.
		for _, t := range h {
			if t.Is("(") || t.Is("[") || t.Is("{") || t.Is("=") {
				ck.errorf(t.Pos, "", "traits in `#[derive(...)]` don't accept arguments")
				break
			}
		}
		if len(h) == 1 && h[0].Kind == syntax.Ident && !h[0].Raw {
			if !ps.deriveOff {
				if name := h[0].Text; !stdDerives[name] && !ps.imported[name] && ck.in.g.procMacroDerives[name] == nil && h[0].Pos.Line > 0 {
					ck.errorf(h[0].Pos, "", "cannot find derive macro `%s` in this scope", name)
				}
			}
			continue
		}
		// Multi-segment derive path (`Foo::Anything`, `core::RustcDecodable`).
		if len(h) == 3 && h[0].Kind == syntax.Ident && h[1].Kind == syntax.Punct && h[1].Text == "::" && h[2].Kind == syntax.Ident {
			head, tail := h[0].Text, h[2].Text
			if (head == "core" || head == "std") && (tail == "RustcDecodable" || tail == "RustcEncodable") {
				ck.errorf(h[2].Pos, "E0433", "cannot find `%s` in `%s`", tail, head)
				continue
			}
			switch e := ck.in.lookupName(ck.mod, head, nsType).(type) {
			case *TraitDef, *TypeDef, *TypeAlias:
				ck.errorf(h[0].Pos, "E0433", "cannot find derive macro `%s` in %s", tail, describeEntity(e))
			}
		}
	}
}

// attrTarget names the kind of node n as rustc's messages do, with fn set
// for functions and methods ("" when the node is not judged).
func (ps attrParents) attrTarget(n any) (target string, fn bool) {
	switch x := n.(type) {
	case *syntax.FnItem:
		switch {
		case ps.foreign[x]:
			return "foreign functions", true
		case ps.trait[x] && x.Body == nil:
			return "required trait methods", true
		case ps.trait[x]:
			return "provided trait methods", true
		case ps.impl[x]:
			return "methods", true
		}
		return "functions", true
	case *syntax.StructItem:
		if x.Union {
			return "unions", false
		}
		return "structs", false
	case *syntax.EnumItem:
		return "enums", false
	case *syntax.ConstItem:
		if ps.trait[x] || ps.impl[x] {
			return "associated consts", false
		}
		return "constants", false
	case *syntax.StaticItem:
		if ps.foreign[x] {
			return "foreign statics", false
		}
		return "statics", false
	case *syntax.TypeAliasItem:
		if ps.trait[x] || ps.impl[x] {
			return "associated types", false
		}
		return "type aliases", false
	case *syntax.ModItem:
		return "modules", false
	case *syntax.TraitItem:
		return "traits", false
	case *syntax.Variant:
		return "enum variants", false
	case *syntax.File:
		return "crates", false
	}
	return "", false
}

// attrTargetCheck reports attribute a of a node of the given target kind
// where rustc rejects it.
func (ck *checker) attrTargetCheck(a syntax.Attr, attrs []syntax.Attr, target string, fn bool) {
	if target == "" || a.Pos.Line == 0 || a.Inner && target != "crates" && target != "modules" {
		return
	}
	name := a.Path
	if i := strings.LastIndex(name, "::"); i >= 0 && preludePath(name[:i]) {
		name = name[i+2:]
	}
	if a.Inner && (name == "derive" || name == "test" || name == "bench") && (target == "modules" || name != a.Path) && !hasAttr(ck.crateAttrs, "feature") {
		ck.errorf(attrNamePos(a), "E0658", "inner macro attributes are unstable")
	}
	if target == "crates" && (a.Path == "derive" || a.Path == "test") {
		ck.errorf(a.Pos, "", "`%s` attribute cannot be used at crate level", a.Path)
		return
	}
	switch {
	case (name == "derive" || name == "test") && attrMacroOn(attrs):
		// An attribute macro (`#[wasm_bindgen]`) expands first and may turn
		// the item into one the derive or test applies to.
	case name == "derive" && target != "structs" && target != "enums" && target != "unions":
		ck.errorf(a.Pos, "E0774", "`derive` may only be applied to `struct`s, `enum`s and `union`s")
		return
	case name == "test" && !fn:
		ck.errorf(a.Pos, "", "the `test` attribute may only be used on a free function")
		return
	}
	pos := attrNamePos(a)
	bad := func(name string) {
		ck.errorf(pos, "", "the `%s` attribute cannot be used on %s", name, target)
	}
	unused := func(name string) {
		if ck.lintDenied("unused_attributes", attrs) {
			ck.errorf(pos, "", "the `%s` attribute cannot be used on %s", name, target)
		}
	}
	switch a.Path {
	case "inline":
		switch {
		case target == "required trait methods":
			unused("inline")
		case !fn || target == "foreign functions":
			bad("inline")
		}
	case "track_caller":
		if !fn {
			bad("track_caller")
		}
	case "used":
		if target != "statics" {
			bad("used")
		}
	case "cold":
		if !fn || target == "required trait methods" {
			unused("cold")
		}
	case "must_use":
		if target == "modules" {
			unused("must_use")
		}
	case "repr":
		_, list, isList, _, _ := attrForm(a.Tokens)
		if !isList {
			return
		}
		for _, h := range list {
			if len(h) == 0 || h[0].Kind != syntax.Ident {
				continue
			}
			name := h[0].Text
			if !reprOn(name, target) {
				if name == "align" {
					name = "align(...)"
				}
				bad("repr(" + name + ")")
			}
		}
	}
}

// reprOn reports whether repr hint name applies to target (hints it does
// not know are left to the hint checks).
func reprOn(name, target string) bool {
	adt := target == "structs" || target == "enums" || target == "unions"
	switch {
	case name == "C" || name == "transparent" || name == "Rust":
		return adt
	case name == "align":
		return adt || strings.HasSuffix(target, "functions") || strings.HasSuffix(target, "methods")
	case name == "packed":
		return target == "structs" || target == "unions"
	case name == "simd":
		return target == "structs"
	case reprHints[name]: // the integer types
		return target == "enums"
	}
	return true
}

// preludePath reports whether p is a path to std's prelude module, where
// the built-in attribute macros live (`core::prelude::v1`).
func preludePath(p string) bool {
	p = strings.TrimPrefix(p, "::")
	for _, root := range []string{"core", "std"} {
		if p == root+"::prelude::v1" || strings.HasPrefix(p, root+"::prelude::rust_") {
			return true
		}
	}
	return false
}

// attrMacroOn reports whether attrs hold an attribute that is not a
// built-in one (a path, or a name rustc does not know): an attribute macro
// gorust does not expand.
func attrMacroOn(attrs []syntax.Attr) bool {
	for _, a := range attrs {
		name := a.Path
		if i := strings.LastIndex(name, "::"); i >= 0 && preludePath(name[:i]) {
			name = name[i+2:]
		}
		if first, _, _ := strings.Cut(name, "::"); toolAttrs[first] {
			continue
		}
		if name != "" && (strings.Contains(name, "::") || !builtinAttrs[name]) {
			return true
		}
	}
	return false
}
