package interp

import (
	"strconv"

	"github.com/TechDufus/go-rust/syntax"
)

// Trait bounds of generic function calls (E0277, "the trait bound `X: Tr`
// is not satisfied"): a free function's type parameter bound by a trait of
// the user crate, bound in turn to a primitive or user type by an argument,
// when that type certainly has no impl of the trait.

// callBounds checks the user-trait bounds of fd's type parameters against
// the argument types.
func (ck *checker) callBounds(fd *FnDef, e *syntax.CallExpr, args []*Ty) {
	ck.reborrowConflicts(fd, e)
	ck.staticArgTemps(fd, e.Args)
	if fd.Impl != nil || fd.Trait != nil {
		return
	}
	var turbo *syntax.GenericArgs
	if pe, ok := e.Fn.(*syntax.PathExpr); ok && len(pe.Path.Segments) > 0 {
		turbo = pe.Path.Segments[len(pe.Path.Segments)-1].Args
	}
	ck.argBounds(fd, e, e.Args, args, turbo)
}

// staticArgTemps reports, for an argument given to a parameter that only
// accepts 'static values (staticParamType), E0716 for `&t` when t is a
// temporary rustc does not promote to a static (`foo(&unpromotable(5))`;
// rustc points at the temporary), and E0597 for `&x` of a local or
// by-value parameter of the current function (`foo(&x)`; rustc points at
// the borrow).
func (ck *checker) staticArgTemps(fd *FnDef, args []syntax.Expr) {
	if fd.Item == nil || ck.flow.moved == nil {
		return
	}
	for i, p := range fd.Item.Sig.Params {
		if i >= len(args) {
			break
		}
		if !staticParamType(&fd.Item.Sig.Generics, p.Type) {
			continue
		}
		if re, ok := unparenExpr(args[i]).(*syntax.RefExpr); ok && ck.returnedTemp(re) {
			ck.errorf(startPos(re.X), "E0716", "temporary value dropped while borrowed")
		} else if j := ck.varIdx(unparenExpr(args[i])); j >= 0 && ck.vars[j].tempAt.Line > 0 {
			ck.errorf(ck.vars[j].tempAt, "E0716", "temporary value dropped while borrowed")
		} else if ok {
			if v := ck.escapingLocal(re, true); v != nil {
				ck.deferErr(CheckError{Pos: re.Pos, Code: "E0597", Msg: "`" + v.name + "` does not live long enough"})
			}
		}
	}
}

// staticParamType reports whether a parameter of type t only accepts
// 'static values: `&'static T`, `&'a T` with `'a: 'static`, or a type
// parameter bounded `T: 'static`.
func staticParamType(g *syntax.Generics, t syntax.Type) bool {
	switch t := t.(type) {
	case *syntax.RefType:
		if t.Lifetime == "'static" {
			return true
		}
		for _, p := range g.Params {
			if p.Kind == syntax.LifetimeParam && p.Name == t.Lifetime && t.Lifetime != "" {
				for _, b := range p.Bounds {
					if b.Lifetime == "'static" {
						return true
					}
				}
			}
		}
		return false
	case *syntax.PathType:
		if t.Path.QSelf != nil || len(t.Path.Segments) != 1 || t.Path.Segments[0].Args != nil {
			return false
		}
		name := t.Path.Segments[0].Name
		if !isTypeParam(g, name) {
			return false
		}
		for _, b := range paramBounds(g, name) {
			if b.Trait == nil && b.Lifetime == "'static" {
				return true
			}
		}
	}
	return false
}

// argBounds checks the bounds of fd's own type parameters (a free
// function's, or an inherent method's: the impl's are not judged) against
// the types of the arguments argExprs (typed args) and the explicit type
// arguments turbo, of the call site.
func (ck *checker) argBounds(fd *FnDef, site syntax.Expr, argExprs []syntax.Expr, args []*Ty, turbo *syntax.GenericArgs) {
	sig := &fd.Item.Sig
	// `impl Trait` argument positions act as anonymous type parameters
	// whose bounds are the written ones.
	implBounds := map[string][]syntax.Bound{}
	if len(sig.Generics.Params) == 0 {
		anon := false
		for _, p := range sig.Params {
			t := p.Type
			for {
				r, ok := t.(*syntax.RefType)
				if !ok {
					break
				}
				t = r.Elem
			}
			if _, ok := t.(*syntax.ImplTraitType); ok {
				anon = true
			}
		}
		if !anon {
			return
		}
	}
	bound := map[string]*Ty{}
	at := map[string]syntax.Pos{}     // the argument that binds each parameter
	refArg := map[string]syntax.Pos{} // a `&x` argument binding it: where x starts
	type closureRef struct {
		cl    *syntax.ClosureExpr
		limit int
	}
	clArg := map[string]closureRef{}
	// kindArg holds, per parameter, a closure passed through a local (`c`
	// or `&c`), whose kind its body fixed before the call (E0525).
	type kindRef struct {
		cl     *syntax.ClosureExpr
		viaRef bool
	}
	kindArg := map[string]kindRef{}
	litArg := map[string]*syntax.ClosureExpr{} // a closure written as the argument
	letArg := map[string]*syntax.ClosureExpr{} // one bound by an unannotated `let`
	generalReported := false
	for i, p := range sig.Params {
		if i >= len(args) {
			break
		}
		t, a := p.Type, args[i]
		for {
			if r, ok := t.(*syntax.RefType); ok && a.known() && a.Def == refDef {
				t, a = r.Elem, a.arg(0)
				continue
			}
			if pt, ok := unparenType(t).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 &&
				pt.Path.Segments[len(pt.Path.Segments)-1].Name == "Box" && a.known() && a.Def == boxDef && len(a.Args) == 1 {
				if ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args; ga != nil && !ga.Paren && len(ga.Args) == 1 && ga.Args[0].Type != nil {
					t, a = ga.Args[0].Type, a.arg(0)
					continue
				}
			}
			break
		}
		var name string
		if it, ok := t.(*syntax.ImplTraitType); ok {
			name = "impl#" + strconv.Itoa(i)
			implBounds[name] = it.Bounds
		} else {
			pt, ok := t.(*syntax.PathType)
			if !ok || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
				continue
			}
			name = pt.Path.Segments[0].Name
			if !isTypeParam(&sig.Generics, name) {
				continue
			}
		}
		if _, seen := bound[name]; !seen {
			bound[name] = a
			at[name] = startPos(argExprs[i])
			if r, ok := argExprs[i].(*syntax.RefExpr); ok {
				refArg[name] = startPos(r.X) // rustc points past the `&`
			}
			if t == p.Type {
				if cl, limit := ck.closureOf(argExprs[i]); cl != nil {
					clArg[name] = closureRef{cl, limit}
				}
				if cl, ok := unparenExpr(argExprs[i]).(*syntax.ClosureExpr); ok {
					litArg[name] = cl
				}
			}
			x, viaRef := argExprs[i], false
			if r, ok := x.(*syntax.RefExpr); ok && !r.Mut && !r.Raw {
				x, viaRef = r.X, true
			}
			if _, local := x.(*syntax.PathExpr); local {
				if cl, i := ck.closureOf(x); cl != nil {
					kindArg[name] = kindRef{cl, viaRef}
					if !viaRef && i < len(ck.vars) && ck.vars[i].closureLet {
						letArg[name] = cl
					}
				}
			}
		}
	}
	// Explicit type arguments bind the function's own type parameters; an
	// argument is coerced to them (`length::<_, &[i32]>(&arr)`), so they
	// take the place of the argument's own type (`_` leaves it).
	if ga := turbo; ga != nil && !ga.Paren {
		k := 0
		var own []string
		for _, p := range sig.Generics.Params {
			if p.Kind == syntax.TypeParam {
				own = append(own, p.Name)
			}
		}
		for _, g := range ga.Args {
			if g.Lifetime != "" || g.AssocName != "" || g.Type == nil {
				continue
			}
			if k < len(own) {
				_, infer := g.Type.(*syntax.InferType)
				if _, seen := bound[own[k]]; !seen || !infer {
					bound[own[k]] = ck.resolve(g.Type)
					at[own[k]] = typePos(g.Type)
					delete(refArg, own[k])
				}
			}
			k++
		}
	}
	// A type parameter not declared ?Sized (also an `impl Trait` argument)
	// bound to `str` or a slice, through a reference argument (`foo("")`
	// for `fn foo<T>(_: &T)`) or a type argument. Trait objects are left
	// out: the checker types an `impl Trait` value like one.
	for name, t := range bound {
		if !t.known() || !unsizedDef(t.Def) {
			continue
		}
		if bs, anon := implBounds[name]; anon && maybeSizedBounds(bs) || !anon && declaredMaybeSized(&sig.Generics, name) {
			continue
		}
		ck.errorf(at[name], "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(t))
	}
	ck.callOutlivesBounds(fd, site, argExprs, args, bound, implBounds)
	for name, a := range bound {
		bs := paramBounds(&sig.Generics, name)
		if ib, ok := implBounds[name]; ok {
			bs = ib
		}
		for _, b := range bs {
			if b.Maybe || b.Trait == nil {
				continue
			}
			if cl := litArg[name]; cl != nil && isStdAsyncFnTrait(b.Trait) {
				trName := b.Trait.Segments[len(b.Trait.Segments)-1].Name
				if mv, ok := ck.closureMoves[cl]; ok {
					ck.errorf(mv.moveAt, "E0507", "cannot move out of `%s`, a captured variable in an `%s` closure", mv.moveVar, trName)
				}
				if trName == "AsyncFn" {
					if mb, ok := ck.closureMutBorrows[cl]; ok && (mb.mutBorrow || cl.Async) {
						ck.errorf(mb.mutAt, "E0596", "cannot borrow `%s` as mutable, as it is a captured variable in a `Fn` closure", mb.mutVar)
					}
				}
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, fd.Mod, nil).(*TraitDef) })
			if tr == nil {
				continue
			}
			if k, ok := kindArg[name]; ok && tr.Mod != nil && tr.Mod.Crate == ck.in.g.std {
				ck.closureKindErr(k.cl, tr.Name, k.viaRef)
			}
			if cl := litArg[name]; cl != nil && tr.Mod != nil && tr.Mod.Crate == ck.in.g.std && fnTraitNames[tr.Name] {
				ck.argClosureEscape(cl, b.Trait.Segments[len(b.Trait.Segments)-1].Args, &sig.Generics)
				ck.checkClosureBoundRet(cl, name, b.Trait.Segments[len(b.Trait.Segments)-1].Args, fd.Mod)
			}
			if cl := letArg[name]; cl != nil && !generalReported && tr.Mod != nil && tr.Mod.Crate == ck.in.g.std && fnTraitNames[tr.Name] && inferredRefParam(cl, b.Trait.Segments[len(b.Trait.Segments)-1].Args) {
				generalReported = true
				ck.errorf(startPos(site), "", "implementation of `%s` is not general enough", tr.Name)
			}
			if cl := litArg[name]; cl != nil && tr.Mod != nil && tr.Mod.Crate == ck.in.g.std && (tr.Name == "Fn" || tr.Name == "FnMut") {
				// A closure written where Fn/FnMut is required takes that
				// kind: moving a captured local in it is E0507 at the move
				// (deferred like borrowck so type/trait errors take precedence).
				if mv, ok := ck.closureMoves[cl]; ok {
					ck.deferErr(CheckError{Pos: mv.moveAt, Code: "E0507", Msg: "cannot move out of `" + mv.moveVar + "`, a captured variable in an `" + tr.Name + "` closure"})
				}
				if tr.Name == "Fn" {
					if mb, ok := ck.closureMutBorrows[cl]; ok && (mb.mutBorrow || cl.Async) {
						ck.errorf(mb.mutAt, "E0596", "cannot borrow `%s` as mutable, as it is a captured variable in a `Fn` closure", mb.mutVar)
					}
				}
			}
			lacks := false
			switch {
			case ck.isMarker(tr) && clArg[name].cl != nil:
				ck.closureAuto(clArg[name].cl, tr.Name, at[name], clArg[name].limit)
				continue
			case ck.isMarker(tr):
				if c := ck.autoCulprit(a, tr.Name); c != nil {
					pos := at[name]
					if p, ok := refArg[name]; ok && c.t == a {
						pos = p
					}
					ck.autoErr(pos, c)
				}
				continue
			case ck.isUnpin(tr):
				if c := ck.unpinCulprit(a); c != nil {
					ck.unpinErr(at[name], c)
				}
				continue
			case ck.isUnwindTrait(tr):
				if c := ck.unwindCulprit(a, tr.Name); c != nil {
					ck.unwindErr(at[name], c)
				}
				continue
			case isStdConvTrait(ck, tr, "Into"):
				// `impl Into<T>` / `U: Into<T>`: T must have a From
				// conversion from the argument's type.
				if ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args; ga != nil && len(ga.Args) == 1 && ga.Args[0].Type != nil {
					var target *Ty
					ck.quiet(func() { target = ck.in.resolveTyIn(ga.Args[0].Type, fd.Mod, nil, nil) })
					if ck.fromMissing(target, a) {
						ck.errorf(at[name], "E0277", "the trait bound `%s: From<%s>` is not satisfied", diagTypeName(target), diagTypeName(a))
					}
				}
				continue
			case tr.Mod != nil && tr.Mod.Crate == ck.in.g.std && fnTraitNames[tr.Name]:
				// `F: Fn(..)` / `impl FnMut(..)`: a value that is certainly not
				// callable (E0277 "expected an `Fn()` closure, found `T`"), or
				// an unsafe fn item (unsafe fns never implement Fn*).
				if ck.certainlyNotCallable(a, 0) || ck.isUnsafeFnArg(argExprs, sig, name) {
					ck.errorf(at[name], "E0277", "expected an `%s` closure, found `%s`", tr.Name, diagTypeName(a))
				}
				continue
			default:
				// Derivable std traits by derives and field types; user traits by
				// their impls; type parameters by their declared bounds.
				// Only pass concrete bound type args (not callee type params
				// inferred from another argument, where unique-impl selection
				// reports E0308 instead of E0277).
				targs := ck.resolveBoundTypeArgs(b.Trait, fd.Mod, nil)
				lacks = ck.lacksTraitArgs(a, tr, targs)
			}
			if lacks {
				ck.errorf(at[name], "E0277", "the trait bound `%s: %s` is not satisfied", diagTypeName(a), tr.Name)
			} else {
				ck.assocBindingsEnv(b, tr, a, at[name], fd.Mod, nil, bound)
				if a != nil && a.K == TyDyn {
					ck.checkDynSelfAssocs(a, tr, at[name])
					ck.checkDynAssocBounds(a, tr, at[name])
				}
				if a != nil && a.known() && tr.Mod != nil && tr.Mod.Crate == ck.in.g.main {
					if !ck.checkBlanketCycle(a, tr, startPos(site)) {
						ck.checkBlanketWhereAssoc(tr, a, at[name])
					}
				}
			}
		}
	}
	ck.checkCallWhereAssoc(fd, site, bound, at, litArg)
	ck.checkCallClosureKindExtra(sig, argExprs)
}

// closureKindErr reports E0525 when closure cl, passed (by value, or by
// reference when viaRef) where trait want (Fn or FnMut) is required, has a
// body that makes it only FnMut or FnOnce. `&F` is FnMut only when F is
// Fn, a case not judged.
func (ck *checker) closureKindErr(cl *syntax.ClosureExpr, want string, viaRef bool) {
	kind := ck.closureKinds[cl]
	switch {
	case kind == "":
		return
	case want == "Fn":
	case want == "FnMut" && kind == "FnOnce" && !viaRef:
	default:
		return
	}
	ck.errorf(cl.Pos, "E0525", "expected a closure that implements the `%s` trait, but this closure only implements `%s`", want, kind)
}

// closureSiteKind reports E0507 for a closure literal e (also inside
// `Box::new(..)`) whose value must have the written type t: `impl Fn..`,
// `Box<dyn FnMut..>`. Written there, the closure takes that kind, so a
// move of a captured local in its body is an error at the move.
func (ck *checker) closureSiteKind(t syntax.Type, e syntax.Expr) {
	ck.checkSiteClosureKindExtra(t, e, nil)
	if t == nil || e == nil {
		return
	}
	var bounds []syntax.Bound
	cl, _ := unparenExpr(e).(*syntax.ClosureExpr)
	switch x := t.(type) {
	case *syntax.ImplTraitType:
		bounds = x.Bounds
	case *syntax.PathType:
		segs := x.Path.Segments
		if len(segs) == 0 || segs[len(segs)-1].Name != "Box" || segs[len(segs)-1].Args == nil || len(segs[len(segs)-1].Args.Args) != 1 {
			return
		}
		dt, ok := segs[len(segs)-1].Args.Args[0].Type.(*syntax.DynTraitType)
		if !ok {
			return
		}
		bounds = dt.Bounds
		cl = nil
		if c, ok := unparenExpr(e).(*syntax.CallExpr); ok && len(c.Args) == 1 {
			if pe, ok := c.Fn.(*syntax.PathExpr); ok && pathText(pe.Path) == "Box::new" {
				cl, _ = unparenExpr(c.Args[0]).(*syntax.ClosureExpr)
			}
		}
	}
	if cl == nil {
		return
	}
	mv, ok := ck.closureMoves[cl]
	if !ok {
		return
	}
	for _, b := range bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		switch name := b.Trait.Segments[len(b.Trait.Segments)-1].Name; name {
		case "Fn", "FnMut":
			ck.errorf(mv.moveAt, "E0507", "cannot move out of `%s`, a captured variable in an `%s` closure", mv.moveVar, name)
			return
		}
	}
}

func isTypeParam(g *syntax.Generics, name string) bool {
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam && p.Name == name {
			return true
		}
	}
	return false
}

// paramBounds collects the bounds of type parameter name, inline and from
// where clauses.
func paramBounds(g *syntax.Generics, name string) []syntax.Bound {
	var out []syntax.Bound
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam && p.Name == name {
			out = append(out, p.Bounds...)
		}
	}
	for _, w := range g.Where {
		if pt, ok := w.Type.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == name && len(w.ForLifetimes) == 0 {
			out = append(out, w.Bounds...)
		}
	}
	return out
}

// concreteForBounds reports whether t is a type whose trait impls the
// checker can enumerate: a primitive (not an untyped literal) or an ADT of
// the user crate.
func (ck *checker) concreteForBounds(t *Ty) bool {
	if !t.known() {
		return false
	}
	d := t.Def
	switch {
	case d == litIntDef || d == litFloatDef:
		return false
	case d.Kind == TDPrim:
		return isIntDef(d) || d == f32Def || d == f64Def || d == boolDef || d == charDef || d == strDef
	case d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion:
		return d.Mod != nil && d.Mod.Crate == ck.in.g.main
	}
	return false
}

// certainlyNotImpl reports whether user trait tr certainly has no impl for
// t: no impl names t's type, no impl has a generic or blanket self type,
// and the trait is not an auto trait.
func (ck *checker) certainlyNotImpl(t *Ty, tr *TraitDef) bool {
	return ck.certainlyNotImplArgs(t, tr, nil)
}

// wrapperSelf reports whether impl im is written for a reference, a raw
// pointer or a std Box of its registered self type (`impl Tr for &A`).
func wrapperSelf(im *Impl) bool {
	if im.Item == nil {
		return false
	}
	st := im.Item.SelfTy
	for {
		p, ok := st.(*syntax.ParenType)
		if !ok {
			break
		}
		st = p.Elem
	}
	switch s := st.(type) {
	case *syntax.RefType, *syntax.PtrType:
		return true
	case *syntax.PathType:
		segs := s.Path.Segments
		// std's Box<A> is registered under A; a self type itself named Box
		// is a user type of that name.
		return im.SelfDef != boxDef && im.SelfDef.Name != "Box" && len(segs) > 0 &&
			segs[len(segs)-1].Name == "Box" && segs[len(segs)-1].Args != nil
	}
	return false
}

// derivedMethodTraits maps methods of derivable std traits to the trait.
var derivedMethodTraits = map[string]string{
	"clone": "Clone", "clone_from": "Clone", "eq": "PartialEq", "ne": "PartialEq",
	"partial_cmp": "PartialOrd", "lt": "PartialOrd", "le": "PartialOrd", "gt": "PartialOrd", "ge": "PartialOrd",
	"cmp": "Ord", "max": "Ord", "min": "Ord", "clamp": "Ord", "hash": "Hash",
}

// methodBoundsUnmet reports whether method name, called on recv (a value
// of user ADT d with type arguments, not a reference), exists for d only
// under bounds recv's type arguments certainly break (E0599): a derived
// trait's method (the derive bounds every type parameter by the trait),
// or the method of the single inherent impl defining it (fd, when single)
// whose bounds on its own parameters the arguments break.
func (ck *checker) methodBoundsUnmet(d *TypeDef, recv *Ty, name string, single bool, fd *FnDef) bool {
	g, ok := declGenerics(d.Item)
	if !ok {
		return false
	}
	if tr := derivedMethodTraits[name]; tr != "" && d.Derives[tr] && fd == nil {
		for _, im := range d.Impls {
			if _, ok := im.Fns[name]; ok {
				return false
			}
		}
		for _, bi := range ck.in.g.blanketImpls {
			if _, ok := bi.Fns[name]; ok {
				return false
			}
		}
		k := 0
		for _, p := range g.Params {
			if p.Kind == syntax.LifetimeParam {
				continue
			}
			if p.Kind == syntax.TypeParam && k < len(recv.Args) && ck.fieldLacks(recv.Args[k], tr) {
				return true
			}
			k++
		}
		return false
	}
	if !single || fd.Impl == nil || fd.Impl.Item == nil {
		return false
	}
	im := fd.Impl
	pt, ok := im.SelfAST.(*syntax.PathType)
	if !ok || len(pt.Path.Segments) == 0 {
		return false
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	if ga == nil || ga.Paren {
		return false
	}
	bound := map[string]*Ty{}
	k := 0
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if at, ok := a.Type.(*syntax.PathType); ok && at.Path.QSelf == nil && len(at.Path.Segments) == 1 && at.Path.Segments[0].Args == nil && k < len(recv.Args) {
			if n := at.Path.Segments[0].Name; isTypeParam(&im.Item.Generics, n) {
				bound[n] = recv.Args[k]
			}
		}
		k++
	}
	for n, a := range bound {
		for _, b := range paramBounds(&im.Item.Generics, n) {
			if b.Maybe || b.Trait == nil {
				continue
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) })
			if tr != nil && !ck.isMarker(tr) && ck.lacksTrait(a, tr) {
				return true
			}
		}
	}
	return false
}
