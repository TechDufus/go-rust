package interp

import "github.com/TechDufus/go-rust/syntax"

// InferBody runs the static checker's type inference over fd's body (any
// crate, dependencies included) and returns the final type of each binding
// pattern and expression, as `gorust check` infers them: a local typed only
// by a later use (`let s = Owned::new(Node { data: MaybeUninit::uninit(), .. });
// q.head.store(s.into_shared(g))`) gets that use's type, a generic call's
// result its type fixed downstream (`let n: u32 = a.value_from_str().unwrap()`).
// Types may mention fd's (and its impl's) generic parameters as TyParam.
// nil maps when the body cannot be inferred (no body, local item
// declarations, or a failure).
func (p *CheckedProgram) InferBody(fd *FnDef) (map[*syntax.IdentPat]*Ty, map[syntax.Expr]*Ty) {
	if fd == nil || fd.Item == nil || fd.Item.Body == nil || fd.Mod == nil {
		return nil, nil
	}
	var locals map[*syntax.IdentPat]*Ty
	var exprs map[syntax.Expr]*Ty
	p.quiet(func() {
		p.withCrateCfg(fd.Mod, func() {
			ck := &checker{in: p.in, mod: fd.Mod, allCrates: true}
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
			} else if tr := fd.Trait; tr != nil && tr.Item != nil {
				// A provided method: the trait's parameters are in scope.
				if tr.Mod != nil {
					ck.mod = tr.Mod
				}
				ck.scopeTrait = tr
				ck.withGenerics(&tr.Item.Generics, run)
			} else {
				run()
			}
			locals, exprs = ck.inferredLocals, ck.inferredExprs
		})
	})
	return locals, exprs
}

// ownCrate reports whether c's signatures are inferred from source: the
// user crate, or with allCrates any crate but gorust's std (written to run,
// not to match std's signatures).
func (ck *checker) ownCrate(c *Crate) bool {
	return c == ck.in.g.main || ck.allCrates && c != nil && c != ck.in.g.std
}

// TyShape classifies t's built-in structural types for lowering: "ref",
// "ptr", "slice", "array", "tuple", "fnptr", "int" / "float" for an
// unsuffixed literal's type left open, or "" for a nominal (or primitive) type.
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
	case litIntDef:
		return "int"
	case litFloatDef:
		return "float"
	}
	return ""
}
