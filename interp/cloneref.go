package interp

import "github.com/TechDufus/go-rust/syntax"

// cloneOfRef returns the type of `r.clone()` when r is a shared reference
// `&X` to a type that certainly does not implement Clone: method lookup
// then finds `Clone for &X`, which copies the reference, so the call's
// value is `&X`, not X (`fn f(x: &NotClone) -> NotClone { x.clone() }` is
// E0308 in rustc). X qualifies when it is a type parameter with no Clone
// bound, a slice or `str`, or a user type without a Clone derive or impl.
// nil leaves the method's own result type.
func (ck *checker) cloneOfRef(e *syntax.MethodCallExpr) *Ty {
	if e.Method != "clone" || len(e.Args) != 0 || e.Turbo != nil {
		return nil
	}
	recv := ck.exprTys[e.Recv]
	if !recv.known() || recv.Def != refDef || recv.Mut || len(recv.Args) != 1 {
		return nil
	}
	clone := ck.stdTrait("clone", "Clone")
	if clone == nil {
		return nil
	}
	// A user method named clone other than a Clone impl's (of another
	// trait, here or provided; inherent ones are checked on the type) may be
	// the one called.
	other := func(im *Impl) bool {
		if im.Trait == clone {
			return false
		}
		if _, ok := im.Fns["clone"]; ok {
			return true
		}
		return im.Trait != nil && im.Trait.Fns["clone"] != nil // a provided method
	}
	for _, im := range ck.in.g.userImpls {
		if other(im) {
			return nil
		}
	}
	for _, im := range ck.in.g.blanketImpls {
		if other(im) {
			return nil
		}
	}
	inner := recv.arg(0)
	if inner == nil {
		return nil
	}
	switch {
	case inner.K == TyParam:
		// No impl can give a bare parameter Clone (coherence forbids a
		// blanket `impl<T> Clone for T`): only its bounds can.
		if !ck.paramBoundsMay(inner.Name, clone) {
			return recv
		}
	case !inner.known():
	case inner.Def == sliceDef || inner.Def == strDef:
		return recv
	case inner.Def == vecDef || inner.Def == optionDef || inner.Def == resultDef ||
		(inner.Def.Kind == TDNative && (inner.Def.Name == "HashMap" || inner.Def.Name == "BTreeMap" || inner.Def.Name == "HashSet" || inner.Def.Name == "BTreeSet" || inner.Def.Name == "VecDeque")):
		for _, a := range inner.Args {
			if a != nil && a.K == TyParam && ck.isGeneric(a.Name) && !ck.paramBoundsMay(a.Name, clone) {
				return recv
			}
			if a.known() && a.Def.Mod != nil && a.Def.Mod.Crate == ck.in.g.main && ck.lacksTrait(a, clone) {
				return recv
			}
		}
	case inner.Def.Mod != nil && inner.Def.Mod.Crate == ck.in.g.main:
		for _, im := range inner.Def.Impls {
			if _, ok := im.Fns["clone"]; ok && im.Trait == nil {
				return nil // an inherent clone is found first
			}
		}
		if ck.lacksTrait(inner, clone) {
			return recv
		}
		// `#[derive(Clone)]` implements Clone only when every type argument
		// is Clone: a parameter of the current scope without that bound
		// leaves `ContainsRc<T>` without it.
		if inner.Def.Derives["Clone"] {
			for _, a := range inner.Args {
				if a != nil && a.K == TyParam && ck.isGeneric(a.Name) && !ck.paramBoundsMay(a.Name, clone) {
					return recv
				}
			}
		}
	}
	return nil
}
