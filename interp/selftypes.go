package interp

import "github.com/TechDufus/go-rust/syntax"

// Methods with an explicit self type the receiver cannot reach (E0599):
// `fn foo(self: Box<Self>)` called on a plain value, or `fn len(self:
// &&A)` called on `A` (method probing autorefs once). Judged only when every
// method of that name for the receiver's user type has such a self type.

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
	found := false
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
			continue // an associated function: other checks judge it
		}
		if sp.Type == nil || selfTypeReachable(sp.Type, d, refs) {
			return false
		}
		found = true
	}
	return found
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
