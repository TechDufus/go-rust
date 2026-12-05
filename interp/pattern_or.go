package interp

import "github.com/TechDufus/go-rust/syntax"

// guardAlts returns the patterns to try for a match arm: the pattern
// itself, or for a guarded arm with nested or-patterns its expansion into
// alternative-free patterns, so a failing guard backtracks into the next
// alternative (leftmost or-pattern varying slowest, as rustc does).
func (in *Interp) guardAlts(arm *syntax.MatchArm) []syntax.Pat {
	if arm.Guard == nil {
		return []syntax.Pat{arm.Pat}
	}
	if alts, ok := in.g.armAlts[arm]; ok {
		return alts
	}
	alts := orAlternatives(arm.Pat)
	if len(alts) > maxOrAlts {
		alts = []syntax.Pat{arm.Pat}
	}
	if in.g.armAlts == nil {
		in.g.armAlts = map[*syntax.MatchArm][]syntax.Pat{}
	}
	in.g.armAlts[arm] = alts
	return alts
}

const maxOrAlts = 256

func orAlternatives(p syntax.Pat) []syntax.Pat {
	switch p := p.(type) {
	case *syntax.OrPat:
		var out []syntax.Pat
		for _, a := range p.Alts {
			out = append(out, orAlternatives(a)...)
		}
		return out
	case *syntax.ParenPat:
		return orAlternatives(p.Elem)
	case *syntax.TuplePat:
		return patProduct(p.Elems, p, func(e []syntax.Pat) syntax.Pat { return &syntax.TuplePat{Elems: e} })
	case *syntax.SlicePat:
		return patProduct(p.Elems, p, func(e []syntax.Pat) syntax.Pat { return &syntax.SlicePat{Elems: e} })
	case *syntax.TupleStructPat:
		return patProduct(p.Elems, p, func(e []syntax.Pat) syntax.Pat {
			return &syntax.TupleStructPat{Path: p.Path, Elems: e}
		})
	case *syntax.StructPat:
		elems := make([]syntax.Pat, len(p.Fields))
		for i, f := range p.Fields {
			elems[i] = f.Pat
		}
		return patProduct(elems, p, func(e []syntax.Pat) syntax.Pat {
			fs := make([]syntax.FieldPat, len(p.Fields))
			copy(fs, p.Fields)
			for i := range fs {
				fs[i].Pat = e[i]
			}
			return &syntax.StructPat{Path: p.Path, Fields: fs, Rest: p.Rest}
		})
	case *syntax.RefPat:
		return patProduct([]syntax.Pat{p.Elem}, p, func(e []syntax.Pat) syntax.Pat {
			return &syntax.RefPat{Mut: p.Mut, Elem: e[0]}
		})
	case *syntax.BoxPat:
		return patProduct([]syntax.Pat{p.Elem}, p, func(e []syntax.Pat) syntax.Pat {
			return &syntax.BoxPat{Elem: e[0]}
		})
	case *syntax.IdentPat:
		if p.Sub != nil {
			return patProduct([]syntax.Pat{p.Sub}, p, func(e []syntax.Pat) syntax.Pat {
				q := *p
				q.Sub = e[0]
				return &q
			})
		}
	}
	return []syntax.Pat{p}
}

// patProduct builds every combination of the elements' alternatives, the
// first element varying slowest; orig is returned when there is only one.
func patProduct(elems []syntax.Pat, orig syntax.Pat, build func([]syntax.Pat) syntax.Pat) []syntax.Pat {
	alts := make([][]syntax.Pat, len(elems))
	total := 1
	for i, e := range elems {
		if e == nil {
			alts[i] = []syntax.Pat{nil}
			continue
		}
		alts[i] = orAlternatives(e)
		total *= len(alts[i])
		if total > maxOrAlts {
			return []syntax.Pat{orig}
		}
	}
	if total == 1 {
		return []syntax.Pat{orig}
	}
	out := make([]syntax.Pat, 0, total)
	cur := make([]syntax.Pat, len(elems))
	var rec func(i int)
	rec = func(i int) {
		if i == len(elems) {
			out = append(out, build(append([]syntax.Pat(nil), cur...)))
			return
		}
		for _, a := range alts[i] {
			cur[i] = a
			rec(i + 1)
		}
	}
	rec(0)
	return out
}
