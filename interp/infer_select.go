package interp

import "github.com/TechDufus/go-rust/syntax"

// Impl selection for the inference pass. A user-trait bound with type
// arguments on a function's type parameter (`T: Convert<U>`) is an
// obligation. Once its self type is a concrete type for which the trait
// has exactly one impl, and that impl is not generic, the bound's
// arguments are the impl's: `test(22i32, 44i32)` with only
// `impl Convert<u32> for i32` fixes U = u32 before the second argument is
// checked, as rustc's trait selection does.

// obligation is a pending `self: tr<args>` bound.
type obligation struct {
	self *term
	tr   *TraitDef
	args []*term
	done bool
}

// boundObligations returns the obligations of fd's own type parameters
// under sub (bounds of user traits with type arguments only).
func (in *inferer) boundObligations(fd *FnDef, sub map[string]*term) []*obligation {
	sig := &fd.Item.Sig
	env := map[string]*Ty{}
	for n := range sub {
		env[n] = nil
	}
	res := func(t syntax.Type) *term {
		var r *Ty
		in.ck.quiet(func() { r = in.ck.in.resolveTyIn(t, fd.Mod, env, nil) })
		return in.fromTy(r, sub)
	}
	var out []*obligation
	add := func(name string, bs []syntax.Bound) {
		self, ok := sub[name]
		if !ok {
			return
		}
		for _, b := range bs {
			if b.Trait == nil || b.Maybe || len(b.ForLifetimes) > 0 {
				continue
			}
			ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
			if ga == nil || ga.Paren {
				continue
			}
			var tr *TraitDef
			in.ck.quiet(func() { tr, _ = in.ck.in.resolvePathIn(b.Trait, nsType, fd.Mod, nil).(*TraitDef) })
			if tr == nil || tr.Mod == nil || !in.ck.ownCrate(tr.Mod.Crate) {
				continue
			}
			var args []*term
			for _, a := range ga.Args {
				if a.Lifetime != "" || a.AssocName != "" {
					continue
				}
				if a.Type == nil {
					args = nil
					break
				}
				args = append(args, res(a.Type))
			}
			if len(args) > 0 {
				out = append(out, &obligation{self: self, tr: tr, args: args})
			}
		}
	}
	for _, p := range sig.Generics.Params {
		if p.Kind == syntax.TypeParam {
			add(p.Name, p.Bounds)
		}
	}
	for _, w := range sig.Generics.Where {
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && len(w.ForLifetimes) == 0 {
			add(pt.Path.Segments[0].Name, w.Bounds)
		}
	}
	return out
}

// selectImpls resolves the obligations whose self type is now known.
func (in *inferer) selectImpls(obls []*obligation) {
	for _, o := range obls {
		if o.done {
			continue
		}
		s := find(o.self)
		if s.k != tCon || s.def == nil {
			continue
		}
		o.done = true
		blanket := false
		for _, bi := range in.ck.in.g.blanketImpls {
			if bi.Trait == o.tr {
				blanket = true
			}
		}
		if blanket {
			continue
		}
		var cand *Impl
		for _, im := range o.tr.Impls {
			if im.SelfDef == nil {
				cand = nil
				break
			}
			if im.SelfDef == s.def {
				if cand != nil {
					cand = nil
					break
				}
				cand = im
			}
		}
		if cand == nil || cand.Item == nil || cand.Item.Trait == nil {
			continue
		}
		implSub, env, ok := in.implInstance(cand, s)
		if !ok {
			continue
		}
		ga := cand.Item.Trait.Segments[len(cand.Item.Trait.Segments)-1].Args
		if ga == nil || ga.Paren {
			continue
		}
		var implArgs []*term
		for _, a := range ga.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			if a.Type == nil {
				implArgs = nil
				break
			}
			var r *Ty
			in.ck.quiet(func() { r = in.ck.in.resolveTyIn(a.Type, cand.Mod, env, nil) })
			implArgs = append(implArgs, in.fromTy(r, implSub))
		}
		if len(implArgs) != len(o.args) {
			continue
		}
		for i := range implArgs {
			in.try(o.args[i], implArgs[i])
		}
	}
}

// implInstance matches im's self type against s. A generic impl
// (`impl<T> Pointer<T> for Shared<T>`) gets fresh variables for its
// parameters, fixed by that match; sub maps them and env names them for
// resolving the impl's other types. ok is false when s is not an instance.
func (in *inferer) implInstance(im *Impl, s *term) (sub map[string]*term, env map[string]*Ty, ok bool) {
	if len(im.Params) == 0 {
		return nil, nil, true
	}
	sub = map[string]*term{}
	env = map[string]*Ty{}
	for _, p := range im.Params {
		sub[p] = newVar(litNone)
		env[p] = nil
	}
	var st *Ty
	in.ck.quiet(func() { st = in.ck.in.resolveTyIn(im.SelfAST, im.Mod, env, nil) })
	if st == nil || !in.try(in.fromTy(st, sub), s) {
		return nil, nil, false
	}
	return sub, env, true
}

// derefTarget is `<s as Deref>::Target` for a source-inferred type s: the
// first argument of std's Box / Rc / Arc (`Arc<SegQueue<T>>` reaching
// `push`), or through a user Deref impl (crossbeam's `CachePadded<Atomic<T>>`
// reaching `Atomic::store`); nil otherwise.
func (in *inferer) derefTarget(s *term) *term {
	if s.k != tCon || s.def == nil || s.def.Mod == nil {
		return nil
	}
	if s.def.Mod.Crate == in.ck.in.g.std && (s.def.Name == "Box" || s.def.Name == "Rc" || s.def.Name == "Arc") && len(s.args) > 0 {
		return s.args[0]
	}
	if !in.ck.ownCrate(s.def.Mod.Crate) {
		return nil
	}
	for _, im := range s.def.Impls {
		if im.Trait == nil || im.Trait.Name != "Deref" || im.Trait.Mod == nil || im.Trait.Mod.Crate != in.ck.in.g.std {
			continue
		}
		tt, ok := im.Types["Target"]
		if !ok {
			return nil
		}
		sub, env, ok := in.implInstance(im, s)
		if !ok {
			return nil
		}
		var r *Ty
		in.ck.quiet(func() { r = in.ck.in.resolveTyIn(tt, im.Mod, env, nil) })
		if r == nil {
			return nil
		}
		return in.fromTy(r, sub)
	}
	return nil
}
