package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// isSelfType reports whether t names the self type of a method: `Self`, or
// the self type of the enclosing impl written out (`impl P { .. *const P }`).
func (g *gateWalker) isSelfType(t syntax.Type) bool {
	name := func(t syntax.Type) string {
		pt, ok := t.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
			return ""
		}
		return pt.Path.Segments[0].Name
	}
	n := name(t)
	return n != "" && (n == "Self" || g.implSelf != nil && name(g.implSelf) == n)
}

// fnSig checks a function signature: its ABI, and a raw pointer to Self
// as the type of `self`.
func (g *gateWalker) fnSig(n *syntax.FnSig) {
	g.abi(n.ABI, n.ABIPos)
	if sp := n.SelfParam; sp != nil {
		if pt, ok := sp.Type.(*syntax.PtrType); ok && g.isSelfType(pt.Elem) {
			kind := "*const"
			if pt.Mut {
				kind = "*mut"
			}
			g.report(pt.Pos, "`%s Self` cannot be used as the type of `self` without the `arbitrary_self_types_pointers` feature", kind)
		}
	}
}

// reprHas reports whether attrs hold `#[repr(.., hint, ..)]`.
func reprHas(attrs []syntax.Attr, hint string) bool {
	for _, a := range attrs {
		if a.Path != "repr" {
			continue
		}
		for _, t := range a.Tokens {
			if t.Kind == syntax.Ident && t.Text == hint {
				return true
			}
		}
	}
	return false
}

// halfOpenRangePat reports whether slice pattern element p is a half-open
// range `X..` (also bound, `a @ X..`), and where it starts.
func halfOpenRangePat(p syntax.Pat) (syntax.Pos, bool) {
	switch x := p.(type) {
	case *syntax.RangePat:
		if x.Lo != nil && x.Hi == nil && !x.Inclusive {
			return x.Lo.ExprPos(), true
		}
	case *syntax.IdentPat:
		if x.Sub != nil {
			if _, ok := halfOpenRangePat(x.Sub); ok {
				return x.Pos, true
			}
		}
	case *syntax.ParenPat:
		return halfOpenRangePat(x.Elem)
	}
	return syntax.Pos{}, false
}

// metavarExprs reports the meta-variable expressions (`${count($x)}`,
// `$$`) in the tokens of a macro_rules matcher or transcriber.
func (g *gateWalker) metavarExprs(toks []syntax.Token) {
	for i := 0; i+1 < len(toks); i++ {
		if !toks[i].Is("$") {
			continue
		}
		next := toks[i+1]
		switch {
		case next.Is("$"):
			g.report(next.Pos, "meta-variable expressions are unstable")
			i++
		case next.Is("{"):
			if i+2 < len(toks) && toks[i+2].Kind == syntax.Ident && strings.HasPrefix(toks[i+2].Text, "concat") {
				g.report(next.Pos, "the `%s` meta-variable expression is unstable", toks[i+2].Text)
			} else {
				g.report(next.Pos, "meta-variable expressions are unstable")
			}
		}
	}
}

// docGates are the gated `#[doc(..)]` items and their messages.
var docGates = map[string]string{
	"cfg":           "the `doc(cfg)` and `doc(auto_cfg)` attributes are experimental",
	"auto_cfg":      "the `doc(cfg)` and `doc(auto_cfg)` attributes are experimental",
	"notable_trait": "the `doc(notable_trait)` attribute is experimental",
	"masked":        "the `doc(masked)` attribute is experimental",
	"keyword":       "this subset of the `doc` attribute is meant for internal use only",
	"attribute":     "this subset of the `doc` attribute is meant for internal use only",
	"fake_variadic": "this subset of the `doc` attribute is meant for internal use only",
	"search_unbox":  "this subset of the `doc` attribute is meant for internal use only",
	"rust_logo":     "this subset of the `doc` attribute is meant for internal use only",
}

// attrListGates reports the gated items of `#[used(..)]`, `#[link(..)]`
// and `#[doc(..)]` lists.
func (g *gateWalker) attrListGates(a syntax.Attr) {
	_, list, isList, _, _ := attrForm(a.Tokens)
	if !isList {
		return
	}
	for _, h := range list {
		if len(h) == 0 || h[0].Kind != syntax.Ident {
			continue
		}
		switch a.Path {
		case "used":
			if h[0].Text == "linker" || h[0].Text == "compiler" {
				g.report(a.Pos, "`#[used(%s)]` is currently unstable", h[0].Text)
			}
		case "link":
			if h[0].Text == "cfg" {
				g.report(h[0].Pos, "link cfg is unstable")
			}
		case "doc":
			// `rust_logo` outside the crate root is only a warning.
			if msg := docGates[h[0].Text]; msg != "" && (a.Inner || h[0].Text != "rust_logo") {
				g.report(h[0].Pos, "%s", msg)
			}
		}
	}
}
