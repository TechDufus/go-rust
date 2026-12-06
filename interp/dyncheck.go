package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Trait objects: `dyn Trait` must name a dyn-compatible trait (E0038) and
// give the value of each of its associated types (E0191). Only user traits
// (and the std traits that are certainly not dyn compatible) are judged.

// nonDynStdAlways lists std traits that are never dyn compatible, even with
// explicit generic arguments (Sized/Clone/Copy/Default/Eq/Ord/Hash, or GATs
// on AsyncFn/AsyncFnMut).
var nonDynStdAlways = map[string]bool{
	"Sized": true, "Clone": true, "Copy": true, "Default": true,
	"Eq": true, "Ord": true, "Hash": true,
	"AsyncFn": true, "AsyncFnMut": true,
}

// nonDynStdGAT lists std traits whose dyn-incompatibility comes from a GAT
// (rustc points at the trait path rather than the `dyn` keyword).
var nonDynStdGAT = map[string]bool{
	"AsyncFn": true, "AsyncFnMut": true,
}

// nonDynStdNoArgs lists std traits that are not dyn compatible when named
// without explicit type arguments because a defaulted parameter is `Self`.
var nonDynStdNoArgs = map[string]bool{
	"PartialEq": true, "PartialOrd": true,
}

// dynCheck checks the principal trait of a trait object type.
func (ck *checker) dynCheck(t *syntax.DynTraitType) {
	if ck.inTypeAlias || t.Pos.Line == 0 {
		return
	}
	for _, b := range t.Bounds {
		if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
			continue
		}
		var td *TraitDef
		ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
		if td == nil {
			if isStdAsyncFnTrait(b.Trait) {
				ck.errorf(b.Trait.Pos, "E0038", "the trait `AsyncFnMut` is not dyn compatible")
				return
			}
			continue
		}
		if ck.isMarker(td) || td.Item != nil && td.Item.Auto {
			continue
		}
		ck.dynCheckTrait(td, b.Trait, t.Pos)
		return // the principal trait; the others are auto traits
	}
}

// isStdAsyncFnTrait reports whether p names prelude or std/core AsyncFn or
// AsyncFnMut (which are not in prelude.rs but are never dyn compatible due
// to their CallRefFuture GAT).
func isStdAsyncFnTrait(p *syntax.Path) bool {
	if p == nil || p.QSelf != nil || len(p.Segments) == 0 {
		return false
	}
	last := p.Segments[len(p.Segments)-1].Name
	if last != "AsyncFn" && last != "AsyncFnMut" {
		return false
	}
	if len(p.Segments) == 1 && !p.Global {
		return true
	}
	return len(p.Segments) == 3 && (p.Segments[0].Name == "std" || p.Segments[0].Name == "core") && p.Segments[1].Name == "ops"
}

// dynCheckTrait checks dyn-compatibility (E0038) and, outside noWF,
// required associated types (E0191) for a trait object rooted at td.
func (ck *checker) dynCheckTrait(td *TraitDef, path *syntax.Path, pos syntax.Pos) {
	if ck.inTypeAlias || pos.Line == 0 || td == nil || ck.isMarker(td) || td.Item != nil && td.Item.Auto {
		return
	}
	args := path.Segments[len(path.Segments)-1].Args
	if ok, atPath := ck.dynCompatible(td, args, map[*TraitDef]bool{}); !ok {
		if atPath && path.Pos.Line > 0 {
			pos = path.Pos // generic associated types & supertrait Self: rustc points at the trait
		} else if ck.whereTypePos.Line > 0 {
			pos = ck.whereTypePos
		}
		ck.errorf(pos, "E0038", "the trait `%s` is not dyn compatible", td.Name)
		return
	}
	if !ck.noWF {
		ck.dynAssocSpecified(path, td, args)
	}
}

// bareTraitValuePath handles edition < 2021 `Trait::missing`: when a
// trait-qualified value path names an item that a user trait certainly does
// not have, rustc falls back to treating the prefix as a bare trait object
// and checks dyn compatibility.
func (ck *checker) bareTraitValuePath(path *syntax.Path, tr *traitItemRef) {
	if ed := ck.in.g.edition; ed == 0 || ed >= syntax.Edition2021 || path.Pos.Line == 0 || len(path.Segments) < 2 {
		return
	}
	td := tr.Trait
	if td == nil || td.Item == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
		return
	}
	if ck.traitMayHaveValueItem(td, tr.Name, map[*TraitDef]bool{}) {
		return
	}
	prefix := &syntax.Path{
		Pos:      path.Pos,
		Global:   path.Global,
		Segments: path.Segments[:len(path.Segments)-1],
	}
	ck.dynCheckTrait(td, prefix, path.Pos)
}

func (ck *checker) traitMayHaveValueItem(td *TraitDef, name string, seen map[*TraitDef]bool) bool {
	if seen[td] {
		return false
	}
	seen[td] = true
	if td.Item == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
		return true // std / external supertrait: conservative
	}
	for _, sub := range td.Item.Items {
		switch s := sub.(type) {
		case *syntax.FnItem:
			if s.Name == name {
				return true
			}
		case *syntax.ConstItem:
			if s.Name == name {
				return true
			}
		case *syntax.MacroItem:
			return true
		}
	}
	for _, b := range td.Item.Supertraits {
		if b.Trait == nil || b.Maybe {
			continue
		}
		var st *TraitDef
		ck.quiet(func() { st, _ = ck.in.resolvePathIn(b.Trait, nsType, td.Mod, nil).(*TraitDef) })
		if st == nil || ck.traitMayHaveValueItem(st, name, seen) {
			return true
		}
	}
	return false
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
		if nonDynStdAlways[td.Name] {
			return false, nonDynStdGAT[td.Name]
		}
		if nonDynStdNoArgs[td.Name] && !hasPositionalTypeArg(args) {
			return false, false
		}
		return true, false
	}
	if td.Item == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
		return true, false
	}
	it := td.Item
	if ck.selfSized(it.Generics.Where, td.Mod, false) {
		return false, false
	}
	checkSuperBound := func(b syntax.Bound) (bool, bool) {
		if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
			return true, false
		}
		if positionalArgsMentionSelf(b.Trait) {
			return false, true
		}
		var st *TraitDef
		ck.quiet(func() { st, _ = ck.in.resolvePathIn(b.Trait, nsType, td.Mod, nil).(*TraitDef) })
		if st != nil {
			lastArgs := b.Trait.Segments[len(b.Trait.Segments)-1].Args
			if superDefaultMentionsSelf(st, lastArgs) {
				return false, true
			}
			if ok, atPath := ck.dynCompatible(st, lastArgs, seen); !ok {
				return false, atPath
			}
		}
		return true, false
	}
	for _, b := range it.Supertraits {
		if ok, atPath := checkSuperBound(b); !ok {
			return false, atPath
		}
	}
	for _, w := range it.Generics.Where {
		if isBareSelfType(w.Type) {
			for _, b := range w.Bounds {
				if ok, atPath := checkSuperBound(b); !ok {
					return false, atPath
				}
			}
			continue
		}
		// A non-supertrait where clause on the trait with a trait bound
		// mentioning bare `Self` (e.g. `where u32: Q<Self>`) is not dyn compatible.
		hasTraitBound := false
		for _, b := range w.Bounds {
			if b.Trait != nil && !b.Maybe {
				hasTraitBound = true
				if boundArgsHaveBareSelf(b.Trait) {
					return false, false
				}
			}
		}
		if hasTraitBound && typeHasBareSelf(w.Type) {
			return false, false
		}
	}
	for _, sub := range it.Items {
		switch s := sub.(type) {
		case *syntax.ConstItem:
			return false, false
		case *syntax.TypeAliasItem:
			if !ck.selfSized(s.Generics.Where, td.Mod, true) {
				if len(s.Generics.Params) > 0 {
					return false, true
				}
				for _, b := range s.Bounds {
					if b.Trait != nil && !b.Maybe && boundArgsHaveBareSelf(b.Trait) {
						return false, false
					}
				}
			}
		case *syntax.FnItem:
			if !ck.in.cfgAttrs(s.Attrs) || ck.selfSized(s.Sig.Generics.Where, td.Mod, true) {
				continue
			}
			if !ck.dynMethod(td, &s.Sig) {
				return false, false
			}
		}
	}
	return true, false
}

// dynMethod reports whether a trait method (without `where Self: Sized`)
// is dispatchable: it has a valid receiver, is not async or C-variadic,
// has no type/const parameters, no `impl Trait`, no where-clauses mentioning
// bare `Self` in trait bounds, and mentions `Self` in its parameters and
// return type only through valid supertrait projections.
func (ck *checker) dynMethod(td *TraitDef, sig *syntax.FnSig) bool {
	if sig.SelfParam == nil || sig.Async || sig.Variadic || sig.VarArgs != nil {
		return false
	}
	if sig.SelfParam.Type != nil && !ck.anyFeature() {
		if !ck.dynReceiverOK(sig.SelfParam.Type, td.Mod, false) {
			return false
		}
	}
	for _, p := range sig.Generics.Params {
		if p.Kind != syntax.LifetimeParam {
			return false
		}
	}
	for _, w := range sig.Generics.Where {
		hasTraitBound := false
		for _, b := range w.Bounds {
			if b.Trait != nil && !b.Maybe {
				hasTraitBound = true
				if boundArgsHaveBareSelf(b.Trait) {
					return false
				}
			}
		}
		if hasTraitBound && typeHasBareSelf(w.Type) {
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
					if isBareSelfType(n.Path.QSelf) && n.Path.QTrait != nil {
						if !ck.dynSuperProjOK(td, n.Path.QTrait) {
							ok = false
						}
					}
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

// dynReceiverOK reports whether an explicit `self: Type` receiver is
// dispatchable on stable Rust: `Self`, `&Self`, `&mut Self`, `Box<Self>`,
// `Rc<Self>`, `Arc<Self>`, or `Pin<P>` where `P` is a pointer receiver.
// Unresolved types or type aliases are conservatively accepted.
func (ck *checker) dynReceiverOK(t syntax.Type, mod *Module, needPtr bool) bool {
	for {
		p, ok := t.(*syntax.ParenType)
		if !ok {
			break
		}
		t = p.Elem
	}
	if isBareSelfType(t) {
		return !needPtr
	}
	switch t := t.(type) {
	case *syntax.RefType:
		elem := t.Elem
		for {
			p, ok := elem.(*syntax.ParenType)
			if !ok {
				break
			}
			elem = p.Elem
		}
		if isBareSelfType(elem) {
			return true
		}
		return !ck.certainlyNotSelf(elem, mod)
	case *syntax.PathType:
		if t.Path == nil || t.Path.QSelf != nil || len(t.Path.Segments) == 0 {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(t.Path, nsType, mod, nil) })
		def, ok := ent.(*TypeDef)
		if !ok {
			return true // type alias, generic param, or unresolved: conservative
		}
		last := t.Path.Segments[len(t.Path.Segments)-1]
		if def.Mod != nil && def.Mod.Crate == ck.in.g.std {
			arg := firstPositionalTypeArg(last.Args)
			switch def.Name {
			case "Pin":
				if arg == nil {
					return false
				}
				return ck.dynReceiverOK(arg, mod, true)
			case "Box", "Rc", "Arc":
				if arg == nil {
					return false
				}
				for {
					p, ok := arg.(*syntax.ParenType)
					if !ok {
						break
					}
					arg = p.Elem
				}
				if isBareSelfType(arg) {
					return true
				}
				return !ck.certainlyNotSelf(arg, mod)
			}
		}
		return false
	case *syntax.PtrType, *syntax.TupleType, *syntax.SliceType, *syntax.ArrayType, *syntax.FnPtrType:
		return false
	}
	return true
}

// certainlyNotSelf reports whether t is definitely not `Self` (not a type alias
// or generic parameter that could resolve to `Self`).
func (ck *checker) certainlyNotSelf(t syntax.Type, mod *Module) bool {
	switch t := t.(type) {
	case *syntax.RefType, *syntax.PtrType, *syntax.TupleType, *syntax.SliceType, *syntax.ArrayType, *syntax.FnPtrType:
		return true
	case *syntax.PathType:
		if t.Path == nil || t.Path.QSelf != nil || len(t.Path.Segments) == 0 {
			return false
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(t.Path, nsType, mod, nil) })
		_, ok := ent.(*TypeDef)
		return ok
	}
	return false
}

// dynSuperProjOK reports whether `<Self as qtrait>::Assoc` in a method of td
// refers to a supertrait of td (or td itself). Only user traits are judged.
func (ck *checker) dynSuperProjOK(td *TraitDef, qtrait *syntax.Path) bool {
	var qt *TraitDef
	ck.quiet(func() { qt, _ = ck.in.resolvePathIn(qtrait, nsType, td.Mod, nil).(*TraitDef) })
	if qt == nil || qt == td || qt.Mod == nil || qt.Mod.Crate != ck.in.g.main {
		return true
	}
	type superEntry struct {
		td   *TraitDef
		path *syntax.Path
		mod  *Module
	}
	var matches []superEntry
	seen := map[*TraitDef]bool{}
	var walk func(cur *TraitDef)
	walk = func(cur *TraitDef) {
		if seen[cur] || cur.Item == nil || cur.Mod == nil || cur.Mod.Crate != ck.in.g.main {
			return
		}
		seen[cur] = true
		addBound := func(b syntax.Bound) {
			if b.Trait == nil || b.Maybe {
				return
			}
			var st *TraitDef
			ck.quiet(func() { st, _ = ck.in.resolvePathIn(b.Trait, nsType, cur.Mod, nil).(*TraitDef) })
			if st == nil {
				return
			}
			if st == qt {
				matches = append(matches, superEntry{st, b.Trait, cur.Mod})
			}
			walk(st)
		}
		for _, b := range cur.Item.Supertraits {
			addBound(b)
		}
		for _, w := range cur.Item.Generics.Where {
			if isBareSelfType(w.Type) {
				for _, b := range w.Bounds {
					addBound(b)
				}
			}
		}
	}
	walk(td)
	if len(matches) == 0 {
		return false
	}
	// If qtrait supplies concrete positional type arguments (like
	// `Super<NotActuallySuper>`), ensure at least one matching supertrait
	// entry does not contradict them.
	qArgs := positionalTypeArgs(qtrait)
	if len(qArgs) == 0 {
		return true
	}
	for _, m := range matches {
		mArgs := positionalTypeArgs(m.path)
		if len(mArgs) != len(qArgs) {
			return true
		}
		conflict := false
		for i := range qArgs {
			qd := ck.concreteTypeDef(qArgs[i], td.Mod)
			md := ck.concreteTypeDef(mArgs[i], m.mod)
			if qd != nil && md != nil && qd != md {
				conflict = true
				break
			}
		}
		if !conflict {
			return true
		}
	}
	return false
}

func (ck *checker) concreteTypeDef(t syntax.Type, mod *Module) *TypeDef {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil {
		return nil
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, mod, nil) })
	def, _ := ent.(*TypeDef)
	return def
}

func isBareSelfType(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	return ok && pt.Path != nil && pt.Path.QSelf == nil && !pt.Path.Global &&
		len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self"
}

// typeMentionsSelf reports whether t contains `Self` anywhere (including
// inside associated-type projections like `<Self as Map>::Key` or `Self::A`).
func typeMentionsSelf(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil &&
			len(pt.Path.Segments) >= 1 && pt.Path.Segments[0].Name == "Self" {
			found = true
			return false
		}
		return !found
	})
	return found
}

// typeHasBareSelf reports whether t mentions `Self` outside an associated
// type projection (`Self::A` or `<Self as Tr>::A`).
func typeHasBareSelf(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil {
			if pt.Path.QSelf != nil {
				return false
			}
			if len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" {
				found = true
				return false
			}
		}
		return !found
	})
	return found
}

func boundArgsHaveBareSelf(p *syntax.Path) bool {
	if p == nil {
		return false
	}
	for _, seg := range p.Segments {
		if seg.Args == nil {
			continue
		}
		for _, a := range seg.Args.Args {
			if a.Type != nil && typeHasBareSelf(a.Type) {
				return true
			}
		}
		if seg.Args.Output != nil && typeHasBareSelf(seg.Args.Output) {
			return true
		}
	}
	return false
}

// positionalArgsMentionSelf reports whether any positional (non-associated)
// type argument on path mentions `Self` anywhere (including in projections).
func positionalArgsMentionSelf(p *syntax.Path) bool {
	if p == nil {
		return false
	}
	for _, seg := range p.Segments {
		if seg.Args == nil {
			continue
		}
		for _, a := range seg.Args.Args {
			if a.AssocName == "" && a.Type != nil && typeMentionsSelf(a.Type) {
				return true
			}
		}
	}
	return false
}

// superDefaultMentionsSelf reports whether st has a defaulted type parameter
// whose default mentions `Self` and args does not supply an explicit argument
// for it (e.g. `trait Foo<RHS = Self> {} trait Bar: Foo {}`).
func superDefaultMentionsSelf(st *TraitDef, args *syntax.GenericArgs) bool {
	if st == nil || st.Item == nil {
		return false
	}
	supplied := 0
	if args != nil {
		for _, a := range args.Args {
			if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
				supplied++
			}
		}
	}
	idx := 0
	for _, p := range st.Item.Generics.Params {
		if p.Kind == syntax.LifetimeParam {
			continue
		}
		if p.Kind == syntax.TypeParam && idx >= supplied && p.Default != nil && typeMentionsSelf(p.Default) {
			return true
		}
		idx++
	}
	return false
}

func hasPositionalTypeArg(args *syntax.GenericArgs) bool {
	return firstPositionalTypeArg(args) != nil
}

func firstPositionalTypeArg(args *syntax.GenericArgs) syntax.Type {
	if args == nil {
		return nil
	}
	for _, a := range args.Args {
		if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
			return a.Type
		}
	}
	return nil
}

func positionalTypeArgs(p *syntax.Path) []syntax.Type {
	if p == nil || len(p.Segments) == 0 {
		return nil
	}
	args := p.Segments[len(p.Segments)-1].Args
	if args == nil {
		return nil
	}
	var out []syntax.Type
	for _, a := range args.Args {
		if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
			out = append(out, a.Type)
		}
	}
	return out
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
