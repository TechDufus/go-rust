package interp

import "github.com/TechDufus/go-rust/syntax"

// InferLocals runs the static checker's type inference over fd's body (any
// crate, dependencies included) and returns the final type of each binding
// pattern, as `gorust check` infers it: a local typed only by a later use
// (`let s = Owned::new(Node { data: MaybeUninit::uninit(), .. });
// q.head.store(s.into_shared(g))`) gets that use's type. Types may mention
// fd's (and its impl's) generic parameters as TyParam. nil when the body
// cannot be inferred (no body, local item declarations, or a failure).
func (p *CheckedProgram) InferLocals(fd *FnDef) map[*syntax.IdentPat]*Ty {
	if fd == nil || fd.Item == nil || fd.Item.Body == nil || fd.Mod == nil {
		return nil
	}
	var out map[*syntax.IdentPat]*Ty
	p.quiet(func() {
		p.withCrateCfg(fd.Mod, func() {
			ck := &checker{in: p.in, mod: fd.Mod}
			run := func() {
				ck.withGenerics(&fd.Item.Sig.Generics, func() {
					ck.preInfer(&fd.Item.Sig, fd.Item.Body)
				})
			}
			if im := fd.Impl; im != nil && im.Item != nil {
				if im.Mod != nil {
					ck.mod = im.Mod
				}
				if im.Trait != nil {
					ck.scopeTrait = im.Trait
				}
				ck.withGenerics(&im.Item.Generics, func() {
					ck.selfTy = ck.resolve(im.Item.SelfTy)
					ck.implSelf = im.Item.SelfTy
					run()
				})
			} else {
				run()
			}
			out = ck.inferredLocals
		})
	})
	return out
}

// TyShape classifies t's built-in structural types for lowering: "ref",
// "ptr", "slice", "array", "tuple", "fnptr", or "" for a nominal (or
// primitive) type.
func TyShape(t *Ty) string {
	if t == nil || t.K != TyDef {
		return ""
	}
	switch t.Def {
	case refDef:
		return "ref"
	case ptrDef:
		return "ptr"
	case sliceDef:
		return "slice"
	case arrayDef:
		return "array"
	case tupleDef:
		return "tuple"
	case fnPtrDef:
		return "fnptr"
	}
	return ""
}
