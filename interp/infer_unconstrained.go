package interp

import "github.com/TechDufus/go-rust/syntax"

// Unconstrained generic parameters (E0282). A type parameter of a user
// function that no parameter type, return type, bound or where clause
// mentions can only be fixed by a turbofish: `foo()` with `fn foo<X>()`
// leaves X ambiguous, and rustc reports it at the function's name.

// unconstrainedParams records, for the function path at pos ending in
// segment last that names fd, an ambiguity for each such parameter the
// path does not supply explicitly.
func (in *inferer) unconstrainedParams(fd *FnDef, last syntax.PathSegment, pos syntax.Pos, sub map[string]*term) {
	if fd.Mod == nil || fd.Mod.Crate != in.ck.in.g.main || pos.Line == 0 {
		return
	}
	sig := &fd.Item.Sig
	explicit := 0
	if last.Args != nil && !last.Args.Paren {
		for _, a := range last.Args.Args {
			if a.Lifetime == "" && a.AssocName == "" {
				explicit++
			}
		}
	}
	if explicit > 0 {
		return // a turbofish names them all (or is wrong: reported elsewhere)
	}
	for _, gp := range sig.Generics.Params {
		if (gp.Kind != syntax.TypeParam && gp.Kind != syntax.ConstParam) || gp.Default != nil {
			continue
		}
		if sigMentions(sig, gp.Name) {
			continue
		}
		v, ok := sub[gp.Name]
		if !ok {
			continue
		}
		in.ambigs = append(in.ambigs, &ambig{pos: pos, t: v, constParam: gp.Kind == syntax.ConstParam})
		return // rustc names the first one
	}
}

// unconstrainedMethodParams checks a user method call for unconstrained type
// or const generic parameters (not supplied via turbofish and not mentioned
// anywhere in the signature).
func (in *inferer) unconstrainedMethodParams(fd *FnDef, turbo *syntax.GenericArgs, pos syntax.Pos, sub map[string]*term) {
	if fd == nil || fd.Item == nil || fd.Mod == nil || fd.Mod.Crate != in.ck.in.g.main || pos.Line == 0 {
		return
	}
	sig := &fd.Item.Sig
	explicit := 0
	if turbo != nil && !turbo.Paren {
		for _, a := range turbo.Args {
			if a.Lifetime == "" && a.AssocName == "" {
				explicit++
			}
		}
	}
	if explicit > 0 {
		return
	}
	for _, gp := range sig.Generics.Params {
		if (gp.Kind != syntax.TypeParam && gp.Kind != syntax.ConstParam) || gp.Default != nil {
			continue
		}
		if sigMentions(sig, gp.Name) {
			continue
		}
		v, ok := sub[gp.Name]
		if !ok {
			continue
		}
		forceCode := ""
		if gp.Kind == syntax.TypeParam && methodParamHasTraitBound(fd, gp.Name) {
			forceCode = "E0283"
		}
		in.ambigs = append(in.ambigs, &ambig{pos: pos, t: v, constParam: gp.Kind == syntax.ConstParam, forceCode: forceCode})
		return
	}
}

func methodParamHasTraitBound(fd *FnDef, name string) bool {
	hasNonSized := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Maybe || b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			if b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
				continue
			}
			return true
		}
		return false
	}
	checkSig := func(sig *syntax.FnSig, paramIdx int) bool {
		if sig == nil {
			return false
		}
		pname := name
		if paramIdx >= 0 {
			k := 0
			for _, gp := range sig.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					if k == paramIdx {
						pname = gp.Name
						break
					}
					k++
				}
			}
		}
		for _, gp := range sig.Generics.Params {
			if gp.Kind == syntax.TypeParam && gp.Name == pname && hasNonSized(gp.Bounds) {
				return true
			}
		}
		for _, wp := range sig.Generics.Where {
			if ltSimpleTypeName(wp.Type) == pname && hasNonSized(wp.Bounds) {
				return true
			}
		}
		return false
	}
	if checkSig(&fd.Item.Sig, -1) {
		return true
	}
	// If fd is a trait impl method, also check the corresponding trait method's bounds.
	if fd.Impl != nil && fd.Impl.Trait != nil {
		if tf, ok := fd.Impl.Trait.Fns[fd.Name]; ok && tf != nil && tf.Item != nil {
			idx := 0
			for _, gp := range fd.Item.Sig.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					if gp.Name == name {
						return checkSig(&tf.Item.Sig, idx)
					}
					idx++
				}
			}
		}
	}
	return false
}

// unconstrainedImplParams records an ambiguity for a type parameter of
// fd's impl (`impl<T> Ty<T>`) that a call through a path without type
// arguments (`Ty::new()`, also through a type alias) leaves unfixed: fd
// takes no `self`, and neither its signature nor `Self` mentions it. Only
// unbounded parameters of impls without where clauses are judged.
func (in *inferer) unconstrainedImplParams(fd *FnDef, pos syntax.Pos, sub map[string]*term) {
	if fd.Impl == nil || fd.Impl.Item == nil || fd.Mod == nil || fd.Mod.Crate != in.ck.in.g.main || pos.Line == 0 {
		return
	}
	sig := &fd.Item.Sig
	g := &fd.Impl.Item.Generics
	if sig.SelfParam != nil || len(g.Where) > 0 || sigMentions(sig, "Self") {
		return
	}
	for _, gp := range g.Params {
		if gp.Kind != syntax.TypeParam || len(gp.Bounds) > 0 || gp.Default != nil || sigMentions(sig, gp.Name) {
			continue
		}
		v, ok := sub[gp.Name]
		if !ok || !hasUnboundNonLitVar(v, 0) {
			continue
		}
		markGen(v, 0)
		in.ambigs = append(in.ambigs, &ambig{pos: pos, t: v})
		return
	}
}

// sigMentions reports whether a parameter type, the return type, a bound
// of another generic parameter or a where clause of sig mentions the type
// name.
func sigMentions(sig *syntax.FnSig, name string) bool {
	var nodes []any
	for _, p := range sig.Params {
		nodes = append(nodes, p.Type)
	}
	if sig.SelfParam != nil && sig.SelfParam.Type != nil {
		nodes = append(nodes, sig.SelfParam.Type)
	}
	if sig.Ret != nil {
		nodes = append(nodes, sig.Ret)
	}
	for i := range sig.Generics.Params {
		nodes = append(nodes, sig.Generics.Params[i].Bounds, sig.Generics.Params[i].Default)
	}
	for i := range sig.Generics.Where {
		nodes = append(nodes, &sig.Generics.Where[i])
	}
	for _, n := range nodes {
		found := false
		visitSyntax(n, func(x any) bool {
			if found {
				return false
			}
			switch x := x.(type) {
			case *syntax.Path:
				if x.QSelf == nil && len(x.Segments) > 0 && x.Segments[0].Name == name {
					found = true
				}
			case *syntax.MacroType:
				found = true // unknown contents
			}
			return !found
		})
		if found {
			return true
		}
	}
	return false
}
