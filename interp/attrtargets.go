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
// block (their target names differ).
type attrParents struct {
	trait, impl, foreign map[syntax.Item]bool
}

func collectAttrParents(f *syntax.File) attrParents {
	ps := attrParents{trait: map[syntax.Item]bool{}, impl: map[syntax.Item]bool{}, foreign: map[syntax.Item]bool{}}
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
		}
		return true
	})
	return ps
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
	if target == "crates" && (a.Path == "derive" || a.Path == "test") {
		ck.errorf(a.Pos, "", "`%s` attribute cannot be used at crate level", a.Path)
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
