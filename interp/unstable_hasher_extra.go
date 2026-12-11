package interp

import "github.com/TechDufus/go-rust/syntax"

// hasherPrefixfreeExtras are the `Hasher` methods gated behind the unstable
// `hasher_prefixfree_extras` library feature.
var hasherPrefixfreeExtras = map[string]bool{"write_str": true, "write_length_prefix": true}

// checkHasherUnstableCall reports E0658 for `h.write_str(..)` /
// `h.write_length_prefix(..)` resolving to std `Hasher`'s method on a std
// hasher or a user type implementing `Hasher` (no other method of that name
// in the crate) when the crate enables no feature.
func (ck *checker) checkHasherUnstableCall(e *syntax.MethodCallExpr, recv *Ty) {
	if !hasherPrefixfreeExtras[e.Method] || ck.anyFeature() {
		return
	}
	rt := stripRefs(recv)
	if !rt.known() || rt.Def == nil {
		return
	}
	hasher := ck.stdTrait("hash", "Hasher")
	if hasher == nil {
		return
	}
	d := rt.Def
	switch {
	case d.Kind == TDNative || d.Mod != nil && d.Mod.Crate == ck.in.g.std:
		if d.Name != "DefaultHasher" && d.Name != "SipHasher" {
			return
		}
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main:
		if !ck.implementsTrait(d, hasher) {
			return
		}
	default:
		return
	}
	if ck.otherMethodNamed(d, e.Method, hasher) {
		return
	}
	ck.errorf(e.Pos, "E0658", "use of unstable library feature `hasher_prefixfree_extras`")
}

// otherMethodNamed reports whether a method name other than trait tr's may
// be the one a call on d selects: an inherent method of d, a method of
// another user trait implemented in the crate, or of a blanket impl.
func (ck *checker) otherMethodNamed(d *TypeDef, name string, tr *TraitDef) bool {
	for _, im := range d.Impls {
		if _, ok := im.Fns[name]; ok && im.Trait == nil {
			return true
		}
	}
	for _, im := range ck.in.g.userImpls {
		if _, ok := im.Fns[name]; ok && im.Trait != tr {
			return true
		}
		if im.Trait != nil && im.Trait != tr {
			if _, ok := im.Trait.Fns[name]; ok {
				return true
			}
		}
	}
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait != nil && im.Trait != tr {
			if _, ok := im.Trait.Fns[name]; ok {
				return true
			}
		}
	}
	return false
}

// checkHasherUnstableImpls reports E0658 for an `impl Hasher for T` that
// defines `write_str` / `write_length_prefix` (at the method's name).
func (ck *checker) checkHasherUnstableImpls(f *syntax.File) {
	if ck.anyFeature() {
		return
	}
	hasher := ck.stdTrait("hash", "Hasher")
	if hasher == nil {
		return
	}
	for _, im := range ck.in.g.userImpls {
		if im.Trait != hasher || im.Item == nil {
			continue
		}
		for _, it := range im.Item.Items {
			if fn, ok := it.(*syntax.FnItem); ok && hasherPrefixfreeExtras[fn.Name] {
				ck.errorf(itemPos(fn), "E0658", "use of unstable library feature `hasher_prefixfree_extras`")
			}
		}
	}
}
