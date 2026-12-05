package interp

import (
	"fmt"

	"github.com/TechDufus/go-rust/syntax"
)

// Bindings of patterns: a name bound twice in one pattern (E0416) or one
// parameter list (E0415), and or-pattern alternatives that do not all
// bind the same names (E0408).

// lastBindPos returns the position of the last binding of p in written
// order (zero when it binds nothing).
func (ck *checker) lastBindPos(p syntax.Pat) syntax.Pos {
	var bs []patBind
	ck.patBinds(p, &bs)
	if len(bs) == 0 {
		return syntax.Pos{}
	}
	return bs[len(bs)-1].pos
}

type patBind struct {
	name string
	mark uint32 // hygiene: same-named bindings of different expansions differ
	pos  syntax.Pos
}

func (b patBind) key() string {
	return fmt.Sprintf("%s\x00%d", b.name, b.mark)
}

// patBinds appends the bindings of p, in source order, to out. Inner
// or-patterns contribute their first alternative's bindings after their
// alternatives are checked against each other (E0408). It returns false
// when p has a part whose bindings the checker cannot see (a macro).
func (ck *checker) patBinds(p syntax.Pat, out *[]patBind) bool {
	switch p := p.(type) {
	case *syntax.IdentPat:
		if ck.in.identIsBinding(p, ck.frame()) {
			*out = append(*out, patBind{p.Name, p.Mark, p.Pos})
		}
		if p.Sub != nil {
			return ck.patBinds(p.Sub, out)
		}
	case *syntax.TuplePat:
		return ck.patBindsAll(p.Elems, out)
	case *syntax.SlicePat:
		return ck.patBindsAll(p.Elems, out)
	case *syntax.TupleStructPat:
		return ck.patBindsAll(p.Elems, out)
	case *syntax.StructPat:
		for _, f := range p.Fields {
			if !ck.patBinds(f.Pat, out) {
				return false
			}
		}
	case *syntax.RefPat:
		return ck.patBinds(p.Elem, out)
	case *syntax.BoxPat:
		return ck.patBinds(p.Elem, out)
	case *syntax.ParenPat:
		return ck.patBinds(p.Elem, out)
	case *syntax.OrPat:
		sets := make([][]patBind, len(p.Alts))
		for i, a := range p.Alts {
			if !ck.patBinds(a, &sets[i]) {
				return false
			}
		}
		var union []patBind
		have := make([]map[string]bool, len(sets))
		seen := map[string]bool{}
		for i, s := range sets {
			have[i] = map[string]bool{}
			for _, b := range s {
				have[i][b.key()] = true
				if !seen[b.key()] {
					seen[b.key()] = true
					union = append(union, b)
				}
			}
		}
		for _, u := range union {
			for i, a := range p.Alts {
				if !have[i][u.key()] {
					if pos := patStart(a); pos.Line > 0 {
						ck.errorf(pos, "E0408", "variable `%s` is not bound in all patterns", u.name)
					}
				}
			}
		}
		if len(sets) > 0 {
			*out = append(*out, sets[0]...)
		}
	case *syntax.MacroPat:
		return false
	}
	return true
}

func (ck *checker) patBindsAll(ps []syntax.Pat, out *[]patBind) bool {
	for _, p := range ps {
		if !ck.patBinds(p, out) {
			return false
		}
	}
	return true
}

// patNames checks one pattern (a let, match arm, `if let`/`while let` or
// `for` pattern): a name bound twice is E0416.
func (ck *checker) patNames(p syntax.Pat) {
	var bs []patBind
	if !ck.patBinds(p, &bs) {
		return
	}
	dupBinds(ck, bs, "E0416", "identifier `%s` is bound more than once in the same pattern")
}

// paramNames checks the patterns of a parameter list: a name bound twice
// across them (or within one) is E0415.
func (ck *checker) paramNames(ps []syntax.Pat) {
	var bs []patBind
	for _, p := range ps {
		if !ck.patBinds(p, &bs) {
			return
		}
	}
	dupBinds(ck, bs, "E0415", "identifier `%s` is bound more than once in this parameter list")
}

func dupBinds(ck *checker, bs []patBind, code, format string) {
	seen := map[string]bool{}
	for _, b := range bs {
		if seen[b.key()] && b.pos.Line > 0 {
			ck.errorf(b.pos, code, format, b.name)
		}
		seen[b.key()] = true
	}
}

// dupGenericParams reports a generic parameter name declared twice in one
// list (E0403).
func (ck *checker) dupGenericParams(g *syntax.Generics) {
	seen := map[string]bool{}
	for _, p := range g.Params {
		if seen[p.Name] && p.Pos.Line > 0 {
			ck.errorf(p.Pos, "E0403", "the name `%s` is already used for a generic parameter in this item's generic parameters", p.Name)
		}
		seen[p.Name] = true
	}
}

// dupFields reports a named field declared twice (E0124).
func (ck *checker) dupFields(fs []syntax.Field) {
	seen := map[string]bool{}
	for _, f := range fs {
		if f.Name == "" || !ck.in.cfgAttrs(f.Attrs) {
			continue
		}
		if seen[f.Name] && f.Pos.Line > 0 {
			ck.errorf(f.Pos, "E0124", "field `%s` is already declared", f.Name)
		}
		seen[f.Name] = true
	}
}

// dupImplItems reports two functions or constants (or two associated
// types) of one impl block with the same name: E0201 in a trait impl,
// E0592 in an inherent impl.
func (ck *checker) dupImplItems(it *syntax.ImplItem) {
	code, msg := "E0592", "duplicate definitions with name `%s`"
	if it.Trait != nil {
		code = "E0201"
	}
	seen := map[string]uint8{}
	for _, sub := range it.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		var name string
		var ns uint8
		switch s := sub.(type) {
		case *syntax.FnItem:
			name, ns = s.Name, 1<<nsValue
		case *syntax.ConstItem:
			name, ns = s.Name, 1<<nsValue
		case *syntax.TypeAliasItem:
			name, ns = s.Name, 1<<nsType
		default:
			continue
		}
		if seen[name]&ns != 0 {
			ck.errorf(itemPos(sub), code, msg, name)
		}
		seen[name] |= ns
	}
}
