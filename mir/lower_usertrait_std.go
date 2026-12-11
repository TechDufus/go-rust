package mir

import (
	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// stdOwnerRecv strips references off t and returns it when it is an owned
// std container whose `Deref` target carries the "inherent" methods that a
// user trait implemented for the container itself outranks (`Vec` over
// `[T]`, `String` over `str`).
func stdOwnerRecv(t *Type) *Type {
	for t != nil && t.Kind == TyRef {
		t = t.Elem
	}
	if t == nil {
		return nil
	}
	if t.Kind == TyVec && !t.IterView || t.Kind == TyString {
		return t
	}
	return nil
}

// userTraitOnStdLocal reports whether `local.m()` on a `Vec` / `String`
// local resolves to a user trait method on exactly that type: such a trait
// method beats iterator-style or slice/str methods reached by autoderef.
func (fb *fnBuilder) userTraitOnStdLocal(e *syntax.MethodCallExpr) bool {
	pe, ok := unwrapParens(e.Recv).(*syntax.PathExpr)
	if !ok || len(pe.Path.Segments) != 1 || pe.Path.QSelf != nil {
		return false
	}
	seg := pe.Path.Segments[0]
	id, ok := fb.lookupLocalMarked(seg.Name, seg.Mark)
	if !ok {
		return false
	}
	base := stdOwnerRecv(fb.fn.Locals[id].Type)
	if base == nil {
		return false
	}
	fn, st, _ := fb.l.lookupMethodIn(base, e.Method, fb.mod)
	return userTraitOnOwner(fn, st, base, e.Method)
}

// userTraitOnOwner: fn is a user (non-std) trait method whose Self is the
// owner type itself and that the owner does not define inherently. A
// blanket impl (`impl<T: Iterator> Itertools for T`) does not count: it
// reaches a Vec only because MIR materializes iterators as Vecs, and rustc
// picks `[T]::chunks` on a real Vec.
func userTraitOnOwner(fn *interp.FnDef, self, base *Type, method string) bool {
	if fn == nil || self == nil || self.Kind != base.Kind {
		return false
	}
	if fn.Mod != nil && fn.Mod.Crate != nil && fn.Mod.Crate.Name == "std" {
		return false
	}
	if fn.Trait == nil && (fn.Impl == nil || fn.Impl.Trait == nil) {
		return false
	}
	if fn.Impl != nil && isBlanketImpl(fn.Impl) {
		return false
	}
	if fn.Impl == nil && !hasOwnerImpl(fn.Trait, "Vec") {
		return false
	}
	if base.Kind != TyVec {
		return false
	}
	switch method {
	case "len", "is_empty", "as_ptr", "as_mut_ptr", "swap_remove", "split_off", "resize", "append", "leak", "dedup_by_key", "dedup_by", "as_mut_slice", "resize_with", "splice":
		return false
	}
	return !vecInherentMethods[method]
}

// hasOwnerImpl reports whether trait tr has an impl written for the std
// type named owner itself (`impl Tr for Vec<u8>`), not a blanket one.
func hasOwnerImpl(tr *interp.TraitDef, owner string) bool {
	for _, im := range tr.Impls {
		if isBlanketImpl(im) {
			continue
		}
		if pt, ok := im.SelfAST.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 && pt.Path.Segments[len(pt.Path.Segments)-1].Name == owner {
			return true
		}
	}
	return false
}
