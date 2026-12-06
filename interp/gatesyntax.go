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
	if n.Const && n.Variadic {
		g.report(g.pos, "c-variadic const function definitions are unstable")
	}
	if sp := n.SelfParam; sp != nil {
		if pt, ok := sp.Type.(*syntax.PtrType); ok && g.isSelfType(pt.Elem) {
			kind := "*const"
			if pt.Mut {
				kind = "*mut"
			}
			g.report(pt.Pos, "`%s Self` cannot be used as the type of `self` without the `arbitrary_self_types_pointers` feature", kind)
		}
		if sp.Type != nil && g.userReceiver(sp.Type, 0) {
			g.report(typePos(sp.Type), "a user type wrapping `Self` cannot be used as the type of `self` without the `arbitrary_self_types` feature")
		}
	}
}

// userReceiver reports whether receiver type t (through references and
// std's Box, Rc, Arc and Pin) is a user type wrapping Self (`Ptr<Self>`),
// which needs `arbitrary_self_types` even when it derefs to Self.
func (g *gateWalker) userReceiver(t syntax.Type, depth int) bool {
	if depth > 8 {
		return false
	}
	switch t := t.(type) {
	case *syntax.RefType:
		return g.userReceiver(t.Elem, depth+1)
	case *syntax.PathType:
		if t.Path == nil || t.Path.QSelf != nil || len(t.Path.Segments) != 1 {
			return false
		}
		seg := t.Path.Segments[0]
		if seg.Args == nil || seg.Args.Paren || len(seg.Args.Args) != 1 || seg.Args.Args[0].Type == nil {
			return false
		}
		arg := seg.Args.Args[0].Type
		switch seg.Name {
		case "Box", "Rc", "Arc", "Pin":
			if !g.ck.userNamed(seg.Name) {
				return g.userReceiver(arg, depth+1)
			}
		}
		if !g.ck.userNamed(seg.Name) {
			return false
		}
		var ent any
		g.ck.quiet(func() { ent = g.ck.in.lookupName(g.ck.mod, seg.Name, nsType) })
		d, ok := ent.(*TypeDef)
		return ok && (d.Kind == TDStruct || d.Kind == TDEnum) && g.isSelfType(arg)
	}
	return false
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
