package interp

import "github.com/TechDufus/go-rust/syntax"

// `impl Trait` outside function signatures (E0562): in field, const and
// static types, `fn` pointer types, the parameters and return type of
// `Fn`-sugar bounds, closure parameters, casts, expression paths and
// `let` types. rustc words the error after the position.

// noImplTrait reports each `impl Trait` in t (outside nested `impl`
// bounds) as not allowed in where.
func (ck *checker) noImplTrait(t syntax.Type, where string) {
	if t == nil {
		return
	}
	visitSyntax(t, func(n any) bool {
		it, ok := n.(*syntax.ImplTraitType)
		if !ok {
			return true
		}
		if it.Pos.Line > 0 && !ck.implTraitSeen[it.Pos] {
			if ck.implTraitSeen == nil {
				ck.implTraitSeen = map[syntax.Pos]bool{}
			}
			ck.implTraitSeen[it.Pos] = true
			ck.errorf(it.Pos, "E0562", "`impl Trait` is not allowed in %s", where)
		}
		return false
	})
}

// noImplTraitArgs applies noImplTrait to the generic arguments of an
// expression path ("paths").
func (ck *checker) noImplTraitArgs(path *syntax.Path) {
	if path == nil {
		return
	}
	if path.QSelf != nil {
		ck.noImplTrait(path.QSelf, "paths")
	}
	for _, seg := range path.Segments {
		if seg.Args == nil || seg.Args.Paren {
			continue
		}
		for _, a := range seg.Args.Args {
			ck.noImplTrait(a.Type, "paths")
		}
	}
}

// firstImplTrait returns the position of the first `impl Trait` in t.
func firstImplTrait(t syntax.Type) syntax.Pos {
	var pos syntax.Pos
	visitSyntax(t, func(n any) bool {
		if it, ok := n.(*syntax.ImplTraitType); ok && pos.Line == 0 {
			pos = it.Pos
		}
		return pos.Line == 0
	})
	return pos
}
