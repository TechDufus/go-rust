package interp

import "github.com/TechDufus/go-rust/syntax"

// mismatched_lifetime_syntaxes (warn by default; reported where denied):
// a function whose output lifetime comes, by elision, from an input
// lifetime written by name (`'a`, `'static`) but is itself elided (`&u8`),
// hidden (`Brackets` for `Brackets<'a>`) or `'_`. rustc points at the first
// such output lifetime. Only the elision source rustc picks for certain is
// judged: a `self` reference, or the single lifetime of the inputs.

// ltOcc is a lifetime position in a type.
type ltOcc struct {
	kind uint8 // ltElided, ltHidden, ltAnon or ltNamed
	name string
	pos  syntax.Pos
}

const (
	ltElided uint8 = iota // `&T`
	ltHidden              // a path type whose lifetime parameters are not written
	ltAnon                // `'_`
	ltNamed               // `'a`, `'static`
)

func ltKind(name string) uint8 {
	switch name {
	case "":
		return ltElided
	case "'_":
		return ltAnon
	}
	return ltNamed
}

// ltOccs appends the lifetime positions of t; ok is false when t holds
// something whose lifetimes are not judged (fn pointers, trait objects,
// `impl Trait`, macros, Fn sugar).
func (ck *checker) ltOccs(t syntax.Type, out *[]ltOcc, depth int) bool {
	if depth > 16 {
		return false
	}
	switch t := t.(type) {
	case nil:
		return true
	case *syntax.ParenType:
		return ck.ltOccs(t.Elem, out, depth+1)
	case *syntax.RefType:
		pos := t.Pos
		if t.Lifetime != "" {
			pos = t.LtPos
		}
		*out = append(*out, ltOcc{kind: ltKind(t.Lifetime), name: t.Lifetime, pos: pos})
		return ck.ltOccs(t.Elem, out, depth+1)
	case *syntax.PtrType:
		return ck.ltOccs(t.Elem, out, depth+1)
	case *syntax.SliceType:
		return ck.ltOccs(t.Elem, out, depth+1)
	case *syntax.ArrayType:
		return ck.ltOccs(t.Elem, out, depth+1)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			if !ck.ltOccs(e, out, depth+1) {
				return false
			}
		}
		return true
	case *syntax.NeverType:
		return true
	case *syntax.PathType:
		p := t.Path
		if p == nil || p.QSelf != nil {
			return false
		}
		written := 0
		for _, s := range p.Segments {
			if s.Args == nil {
				continue
			}
			if s.Args.Paren {
				return false
			}
			for _, a := range s.Args.Args {
				switch {
				case a.Lifetime != "":
					written++
					*out = append(*out, ltOcc{kind: ltKind(a.Lifetime), name: a.Lifetime, pos: a.LtPos})
				case a.Type != nil:
					if !ck.ltOccs(a.Type, out, depth+1) {
						return false
					}
				case a.AssocName != "" || a.Const != nil:
					return false
				}
			}
		}
		if len(p.Segments) == 1 && (p.Segments[0].Name == "Self" || ck.isGeneric(p.Segments[0].Name)) {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsType, ck.mod, nil) })
		switch d := ent.(type) {
		case *TypeDef:
			if n := defLifetimeParams(d); n > 0 && written == 0 {
				*out = append(*out, ltOcc{kind: ltHidden, pos: p.Pos})
			}
			return true
		case *TypeAlias:
			return written > 0 || d.Item == nil || !hasLifetimeParam(&d.Item.Generics)
		}
		return false
	}
	return false
}

// defLifetimeParams counts the lifetime parameters of a struct or enum.
func defLifetimeParams(d *TypeDef) int {
	var g *syntax.Generics
	switch it := d.Item.(type) {
	case *syntax.StructItem:
		g = &it.Generics
	case *syntax.EnumItem:
		g = &it.Generics
	default:
		return 0
	}
	n := 0
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			n++
		}
	}
	return n
}

func hasLifetimeParam(g *syntax.Generics) bool {
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			return true
		}
	}
	return false
}

// lifetimeSyntaxes runs mismatched_lifetime_syntaxes over a function
// signature (its generics in scope). The group of a lifetime is its elision
// source and the output lifetimes elided to it (or naming it); writing it
// by name and without (`&'a u8 -> &u8`), or hidden in a path and as `&` or
// `'_` (`&u8 -> Foo`), is confusing. rustc points at the first lifetime of
// the group not written by name.
func (ck *checker) lifetimeSyntaxes(sig *syntax.FnSig) {
	if sig.Ret == nil || !ck.lintDenied("mismatched_lifetime_syntaxes") {
		return
	}
	var src *ltOcc
	if sp := sig.SelfParam; sp != nil {
		switch {
		case sp.Ref:
			pos := sp.Pos
			if sp.Lifetime != "" {
				pos = sp.LtPos
			}
			src = &ltOcc{kind: ltKind(sp.Lifetime), name: sp.Lifetime, pos: pos}
		case sp.Type != nil:
			if rt, ok := sp.Type.(*syntax.RefType); ok {
				pos := rt.Pos
				if rt.Lifetime != "" {
					pos = rt.LtPos
				}
				src = &ltOcc{kind: ltKind(rt.Lifetime), name: rt.Lifetime, pos: pos}
			}
		}
	}
	if src == nil {
		var in []ltOcc
		for _, p := range sig.Params {
			if !ck.ltOccs(p.Type, &in, 0) {
				return
			}
		}
		if sp := sig.SelfParam; sp != nil && sp.Type != nil && !ck.ltOccs(sp.Type, &in, 0) {
			return
		}
		if len(in) != 1 {
			return
		}
		src = &in[0]
	}
	var out []ltOcc
	if !ck.ltOccs(sig.Ret, &out, 0) {
		return
	}
	group := []ltOcc{*src}
	for _, o := range out {
		if o.kind != ltNamed || src.kind == ltNamed && o.name == src.name {
			group = append(group, o)
		}
	}
	var named, hidden, elided bool
	for _, o := range group {
		switch o.kind {
		case ltNamed:
			named = true
		case ltHidden:
			hidden = true
		default:
			elided = true
		}
	}
	if !(named && (hidden || elided) || hidden && elided) {
		return
	}
	var first *ltOcc
	for i := range group {
		o := &group[i]
		if o.kind == ltNamed || o.pos.Line == 0 {
			continue
		}
		if first == nil || o.pos.Line < first.pos.Line || o.pos.Line == first.pos.Line && o.pos.Col < first.pos.Col {
			first = o
		}
	}
	if first != nil {
		ck.errorf(first.pos, "", "eliding a lifetime that's named elsewhere is confusing")
	}
}
