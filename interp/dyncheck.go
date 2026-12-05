package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Trait objects: `dyn Trait` must name a dyn-compatible trait (E0038) and
// give the value of each of its associated types (E0191). Only user traits
// (and the std traits that are certainly not dyn compatible) are judged.

// nonDynStd lists std traits that are not dyn compatible when named
// without generic arguments: Sized (or Clone, Copy, Default) as a
// supertrait, `Self` as the default of a type parameter, generic methods.
var nonDynStd = map[string]bool{
	"Sized": true, "Clone": true, "Copy": true, "Default": true,
	"PartialEq": true, "Eq": true, "PartialOrd": true, "Ord": true, "Hash": true,
}

// dynCheck checks the principal trait of a trait object type.
func (ck *checker) dynCheck(t *syntax.DynTraitType) {
	if ck.noWF || t.Pos.Line == 0 {
		return
	}
	for _, b := range t.Bounds {
		if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
			continue
		}
		var td *TraitDef
		ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
		if td == nil || ck.isMarker(td) || td.Item != nil && td.Item.Auto {
			continue
		}
		args := b.Trait.Segments[len(b.Trait.Segments)-1].Args
		if ok, atPath := ck.dynCompatible(td, args, map[*TraitDef]bool{}); !ok {
			pos := t.Pos
			if atPath {
				pos = b.Trait.Pos // generic associated types: rustc points at the trait
			}
			ck.errorf(pos, "E0038", "the trait `%s` is not dyn compatible", td.Name)
			return
		}
		ck.dynAssocSpecified(b.Trait, td, args)
		return // the principal trait; the others are auto traits
	}
}

// dynCompatible reports whether td is (as far as the checker can tell) dyn
// compatible: false only when certainly not. atPath reports that the reason
// is one rustc points at the trait path for (a generic associated type).
func (ck *checker) dynCompatible(td *TraitDef, args *syntax.GenericArgs, seen map[*TraitDef]bool) (ok, atPath bool) {
	if seen[td] {
		return true, false
	}
	seen[td] = true
	if td.Mod != nil && td.Mod.Crate == ck.in.g.std {
		return !(nonDynStd[td.Name] && args == nil), false
	}
	if td.Item == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
		return true, false
	}
	it := td.Item
	if ck.selfSized(it.Generics.Where, td.Mod, false) {
		return false, false
	}
	for _, b := range it.Supertraits {
		if b.Trait == nil || b.Maybe {
			continue
		}
		var st *TraitDef
		ck.quiet(func() { st, _ = ck.in.resolvePathIn(b.Trait, nsType, td.Mod, nil).(*TraitDef) })
		if st != nil {
			if ok, atPath := ck.dynCompatible(st, b.Trait.Segments[len(b.Trait.Segments)-1].Args, seen); !ok {
				return false, atPath
			}
		}
	}
	for _, sub := range it.Items {
		switch s := sub.(type) {
		case *syntax.ConstItem:
			return false, false
		case *syntax.TypeAliasItem:
			if len(s.Generics.Params) > 0 && !ck.selfSized(s.Generics.Where, td.Mod, true) {
				return false, true
			}
		case *syntax.FnItem:
			if !ck.in.cfgAttrs(s.Attrs) || ck.selfSized(s.Sig.Generics.Where, td.Mod, true) {
				continue
			}
			if !dynMethod(&s.Sig) {
				return false, false
			}
		}
	}
	return true, false
}

// dynMethod reports whether a trait method (without `where Self: Sized`)
// is dispatchable: it has a receiver, no type parameters, no `impl Trait`,
// is not async, and mentions `Self` in its parameters and return type
// only through projections (`Self::Out`).
func dynMethod(sig *syntax.FnSig) bool {
	if sig.SelfParam == nil || sig.Async {
		return false
	}
	for _, p := range sig.Generics.Params {
		if p.Kind != syntax.LifetimeParam {
			return false
		}
	}
	ok := true
	check := func(t syntax.Type) {
		visitSyntax(t, func(n any) bool {
			switch n := n.(type) {
			case *syntax.ImplTraitType:
				ok = false
			case *syntax.PathType:
				if n.Path == nil {
					return true
				}
				if n.Path.QSelf != nil {
					return false // `<Self as Tr>::X` is a projection
				}
				if len(n.Path.Segments) == 1 && n.Path.Segments[0].Name == "Self" {
					ok = false
				}
			}
			return ok
		})
	}
	for _, p := range sig.Params {
		check(p.Type)
	}
	check(sig.Ret)
	return ok
}

// selfSized reports whether where clauses ws (resolved in m) bound `Self`
// by Sized or by a trait implying it (`trait Tr: Sized`); a bound the
// checker cannot resolve counts as unknown.
func (ck *checker) selfSized(ws []syntax.WherePredicate, m *Module, unknown bool) bool {
	for _, w := range ws {
		pt, ok := w.Type.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Name != "Self" {
			continue
		}
		for _, b := range w.Bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			if b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
				return true
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, m, nil).(*TraitDef) })
			if tr == nil {
				if unknown {
					return true
				}
				continue
			}
			for _, s := range ck.in.supertraits(tr) {
				if s.Name == "Sized" && s.Mod != nil && s.Mod.Crate == ck.in.g.std {
					return true
				}
			}
		}
	}
	return false
}

// dynAssocSpecified reports E0191 when a trait object of user trait td
// leaves associated types of td or its user supertraits unspecified.
func (ck *checker) dynAssocSpecified(path *syntax.Path, td *TraitDef, args *syntax.GenericArgs) {
	given := map[string]bool{}
	bindings := func(a *syntax.GenericArgs) {
		if a == nil {
			return
		}
		for _, g := range a.Args {
			if g.AssocName != "" && g.Type != nil {
				given[g.AssocName] = true
			}
		}
	}
	bindings(args)
	type need struct{ name, trait string }
	var needs []need
	sure := true
	seen := map[*TraitDef]bool{}
	var collect func(t *TraitDef)
	collect = func(t *TraitDef) {
		if seen[t] || !sure {
			return
		}
		seen[t] = true
		if t.Mod == nil || t.Mod.Crate != ck.in.g.main || t.Item == nil {
			if t.Mod != nil && t.Mod.Crate == ck.in.g.std {
				return // std supertraits: not judged
			}
			sure = false
			return
		}
		for _, sub := range t.Item.Items {
			switch s := sub.(type) {
			case *syntax.TypeAliasItem:
				if len(s.Generics.Params) == 0 && !ck.selfSized(s.Generics.Where, t.Mod, true) && s.Type == nil {
					needs = append(needs, need{s.Name, t.Name})
				}
			case *syntax.MacroItem:
				sure = false
			}
		}
		for _, b := range t.Item.Supertraits {
			if b.Trait == nil || b.Maybe {
				continue
			}
			bindings(b.Trait.Segments[len(b.Trait.Segments)-1].Args)
			var st *TraitDef
			ck.quiet(func() { st, _ = ck.in.resolvePathIn(b.Trait, nsType, t.Mod, nil).(*TraitDef) })
			if st == nil {
				sure = false
				return
			}
			collect(st)
		}
	}
	collect(td)
	if !sure {
		return
	}
	var missing []string
	trait := ""
	for _, n := range needs {
		if !given[n.name] {
			if trait == "" {
				trait = n.trait
			}
			missing = append(missing, "`"+n.name+"`")
		}
	}
	switch len(missing) {
	case 0:
	case 1:
		ck.errorf(path.Pos, "E0191", "the value of the associated type %s in `%s` must be specified", missing[0], trait)
	default:
		ck.errorf(path.Pos, "E0191", "the value of the associated types %s and %s in `%s` must be specified",
			strings.Join(missing[:len(missing)-1], ", "), missing[len(missing)-1], trait)
	}
}
