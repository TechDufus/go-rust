package interp

import (
	"slices"

	"github.com/TechDufus/go-rust/syntax"
)

// Methods with an explicit self type the receiver cannot reach (E0599):
// `fn foo(self: Box<Self>)` called on a plain value, or `fn len(self:
// &&A)` called on `A` (method probing autorefs once). Judged only when every
// method of that name for the receiver's user type has such a self type.
// An associated function (no self) is never a method: `a.new(1)` is E0599
// when nothing else may provide the name (derives, std traits).

// unreachableSelf reports whether calling name on recv (a user type d,
// behind refs references) cannot reach any method of that name.
func (ck *checker) unreachableSelf(d *TypeDef, refs int, name string) bool {
	if d.Mod == nil || d.Mod.Crate != ck.in.g.main || traitProvidedUniversal[name] || universalTable[name] != nil || universalExtra[name] != nil {
		return false
	}
	for _, bi := range ck.in.g.blanketImpls {
		if _, ok := bi.Fns[name]; ok || bi.Trait != nil && ck.in.traitDefaultFn(bi.Trait, name) != nil {
			return false
		}
	}
	found, assoc := false, false
	for _, im := range d.Impls {
		f, ok := im.Fns[name]
		if !ok && im.Trait != nil {
			f = ck.in.traitDefaultFn(im.Trait, name)
		}
		if f == nil || f.Item == nil {
			continue
		}
		sp := f.Item.Sig.SelfParam
		if sp == nil {
			found, assoc = true, true
			continue
		}
		if sp.Type == nil || selfTypeReachable(sp.Type, d, refs) {
			return false
		}
		found = true
	}
	if assoc && !ck.onlyUserProvides(d, name) {
		return false
	}
	return found
}

// onlyUserProvides reports whether every source of methods for user type d
// other than its own impls is known not to provide name: its derives are
// known and lack it, it has no impls on references, and every trait it
// implements (with supertraits) is the user crate's.
func (ck *checker) onlyUserProvides(d *TypeDef, name string) bool {
	if d.hasRefImpls {
		return false
	}
	for k := range d.Derives {
		ms, known := deriveMethods[k]
		if !known || slices.Contains(ms, name) {
			return false
		}
	}
	for _, im := range d.Impls {
		if im.Trait == nil {
			continue
		}
		if im.Trait.Mod == nil || im.Trait.Mod.Crate != ck.in.g.main {
			return false
		}
		for _, s := range ck.in.supertraits(im.Trait) {
			if s.Mod == nil || s.Mod.Crate != ck.in.g.main {
				return false
			}
		}
	}
	return true
}

// selfTypeReachable reports whether a receiver of user type d behind refs
// references may reach the explicit self type t: a wrapper (`Box<Self>`,
// `Rc<Self>`, `Pin<..>`) never, `&&Self` when autoref adds the one
// reference missing. Unknown shapes are reachable.
func selfTypeReachable(t syntax.Type, d *TypeDef, refs int) bool {
	k := 0
	for {
		r, ok := t.(*syntax.RefType)
		if !ok {
			break
		}
		k++
		t = r.Elem
	}
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return true
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	switch {
	case len(pt.Path.Segments) == 1 && last.Args == nil && (last.Name == "Self" || last.Name == d.Name):
		return refs >= k-1
	case k == 0 && last.Args != nil && (last.Name == "Box" || last.Name == "Rc" || last.Name == "Arc" || last.Name == "Pin"):
		return false
	}
	return true
}

// anyMethodNamed reports whether name is a method some impl or trait of
// the user crate provides, or a universal or trait-provided std method:
// such a method may reach any receiver.
func (ck *checker) anyMethodNamed(name string) bool {
	return ck.in.g.userMethods[name] || traitProvidedUniversal[name] || universalTable[name] != nil || universalExtra[name] != nil
}

// unitMethods are the methods of the std traits `()` implements (Clone,
// Copy, comparisons, Hash, Debug, Default, Extend, ...).
var unitMethods = map[string]bool{
	"clone": true, "clone_from": true, "eq": true, "ne": true, "cmp": true, "partial_cmp": true,
	"lt": true, "le": true, "gt": true, "ge": true, "max": true, "min": true, "clamp": true,
	"hash": true, "fmt": true, "extend": true, "extend_one": true, "extend_reserve": true,
	"to_owned": true, "clone_into": true, "into": true, "try_into": true, "borrow": true,
	"borrow_mut": true, "type_id": true, "report": true,
}

// dynLacksMethod reports whether a trait object of type t certainly has no
// method name: its traits (with their supertraits) are all of the user
// crate and none declares it, no `impl dyn Trait` block defines it, and
// no user, universal or trait-provided method of that name exists.
func (ck *checker) dynLacksMethod(t *Ty, name string) bool {
	if len(t.Traits) == 0 || ck.anyMethodNamed(name) {
		return false
	}
	for _, tr := range t.Traits {
		if tr == nil {
			return false
		}
		for _, s := range append([]*TraitDef{tr}, ck.in.supertraits(tr)...) {
			if s.Mod == nil || s.Mod.Crate != ck.in.g.main {
				if s.Name == "Send" || s.Name == "Sync" || s.Name == "Unpin" {
					continue // auto traits have no methods
				}
				return false
			}
			if _, ok := s.Fns[name]; ok {
				return false
			}
			for _, im := range s.dynImpls {
				if _, ok := im.Fns[name]; ok {
					return false
				}
			}
		}
	}
	return true
}

// dynNeedsMutSelf reports whether calling method name on a trait object of
// type t certainly borrows it mutably: every method of that name its traits
// (with their supertraits, all of the user crate) declare takes `&mut self`,
// at least one does, and no `impl dyn Trait` block, universal or
// trait-provided std method has that name.
func (ck *checker) dynNeedsMutSelf(t *Ty, name string) bool {
	if len(t.Traits) == 0 || traitProvidedUniversal[name] || universalTable[name] != nil || universalExtra[name] != nil {
		return false
	}
	found := false
	for _, tr := range t.Traits {
		if tr == nil {
			return false
		}
		for _, s := range append([]*TraitDef{tr}, ck.in.supertraits(tr)...) {
			if s.Mod == nil || s.Mod.Crate != ck.in.g.main {
				if s.Name == "Send" || s.Name == "Sync" || s.Name == "Unpin" {
					continue
				}
				return false
			}
			for _, im := range s.dynImpls {
				if _, ok := im.Fns[name]; ok {
					return false
				}
			}
			f, ok := s.Fns[name]
			if !ok {
				continue
			}
			sp := f.Item.Sig.SelfParam
			if sp == nil || !sp.Ref || !sp.Mut || sp.Type != nil {
				return false
			}
			found = true
		}
	}
	return found
}
