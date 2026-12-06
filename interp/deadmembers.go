package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// memberUses collects, for the dead_code lint of enum variants and struct
// fields, the names the source certainly constructs (value and struct
// literal paths) and reads (field accesses, struct patterns). Every
// identifier inside a macro call or macro definition counts as both, since
// the lint cannot see what it expands to.
type memberUses struct {
	constructed map[string]bool
	read        map[string]bool
}

func collectMemberUses(f *syntax.File) memberUses {
	u := memberUses{constructed: map[string]bool{}, read: map[string]bool{}}
	both := func(toks []syntax.Token) {
		for _, t := range toks {
			if t.Kind == syntax.Ident {
				u.constructed[t.Text] = true
				u.read[t.Text] = true
			}
		}
	}
	visitSyntax(f, func(n any) bool {
		switch n := n.(type) {
		case *syntax.PathExpr:
			if p := n.Path; p != nil && len(p.Segments) > 0 {
				u.constructed[p.Segments[len(p.Segments)-1].Name] = true
			}
		case *syntax.StructExpr:
			if p := n.Path; p != nil && len(p.Segments) > 0 {
				u.constructed[p.Segments[len(p.Segments)-1].Name] = true
			}
		case *syntax.FieldExpr:
			u.read[n.Name] = true
		case *syntax.StructPat:
			for _, fp := range n.Fields {
				u.read[fp.Name] = true
			}
		case *syntax.MacroCall:
			both(n.Tokens)
		case *syntax.MacroRulesItem:
			for _, r := range n.Rules {
				both(r.Matcher)
				both(r.Body)
			}
		case *syntax.Macro2Item:
			for _, r := range n.Rules {
				both(r.Matcher)
				both(r.Body)
			}
		}
		return true
	})
	return u
}

// namesList renders names as rustc lists them: `a`, `a` and `b`, or `a`,
// `b`, and `c`.
func namesList(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = "`" + n + "`"
	}
	switch len(q) {
	case 1:
		return q[0]
	case 2:
		return q[0] + " and " + q[1]
	}
	return strings.Join(q[:len(q)-1], ", ") + ", and " + q[len(q)-1]
}

// memberReport reports, as one dead_code diagnostic at the first of them,
// the members (variants or fields) that are dead and whose lint level
// denies dead_code.
func (ck *checker) memberReport(kind, verb string, names []string, pos []syntax.Pos, attrs [][]syntax.Attr, dead func(int) bool) {
	var out []string
	var at syntax.Pos
	for i, n := range names {
		if strings.HasPrefix(n, "_") || !dead(i) {
			continue
		}
		denied := false
		ck.withLintAttrs(attrs[i], func() { denied = ck.lintDenied("dead_code") })
		if !denied {
			continue
		}
		if len(out) == 0 {
			at = pos[i]
		}
		out = append(out, n)
	}
	if len(out) == 0 || at.Line == 0 {
		return
	}
	be := "is"
	if len(out) > 1 {
		kind += "s"
		be = "are"
	}
	ck.errorf(at, "", "%s %s %s never %s", kind, namesList(out), be, verb)
}

// deadVariants reports the variants of a private enum no expression
// constructs (matching one in a pattern does not construct it).
func (ck *checker) deadVariants(it *syntax.EnumItem, u memberUses) {
	if it.Vis.Pub {
		return
	}
	var names []string
	var pos []syntax.Pos
	var attrs [][]syntax.Attr
	for _, v := range it.Variants {
		if !ck.in.cfgAttrs(v.Attrs) || hasAttr(v.Attrs, "default") {
			continue
		}
		names, pos, attrs = append(names, v.Name), append(pos, v.Pos), append(attrs, v.Attrs)
	}
	ck.memberReport("variant", "constructed", names, pos, attrs, func(i int) bool { return !u.constructed[names[i]] })
}

// deadFields reports the named fields of a struct or union that nothing
// reads, unless the type is public with the field public, has a repr, or
// derives a trait whose impl reads fields (rustc ignores derived Debug and
// Clone, not PartialEq, Hash, ...).
func (ck *checker) deadFields(it *syntax.StructItem, u memberUses) {
	if it.Kind != syntax.NamedFields || hasAttr(it.Attrs, "repr") {
		return
	}
	for _, d := range deriveNames(it.Attrs) {
		switch d {
		case "Debug", "Clone", "Copy":
		default:
			return
		}
	}
	var names []string
	var pos []syntax.Pos
	var attrs [][]syntax.Attr
	for _, fl := range it.Fields {
		if !ck.in.cfgAttrs(fl.Attrs) || it.Vis.Pub && fl.Vis.Pub {
			continue
		}
		names, pos, attrs = append(names, fl.Name), append(pos, fl.Pos), append(attrs, fl.Attrs)
	}
	ck.memberReport("field", "read", names, pos, attrs, func(i int) bool { return !u.read[names[i]] })
}

// deriveNames returns the last path segment of every trait named in the
// derive attributes of attrs.
func deriveNames(attrs []syntax.Attr) []string {
	var out []string
	for _, a := range attrs {
		if a.Path != "derive" {
			continue
		}
		for i, t := range a.Tokens {
			if t.Kind == syntax.Ident && (i+1 == len(a.Tokens) || !a.Tokens[i+1].Is("::")) {
				out = append(out, t.Text)
			}
		}
	}
	return out
}
