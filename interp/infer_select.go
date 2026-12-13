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
// under sub (bounds of user traits with type arguments only). params, when
// given, are fd's instantiated parameter terms: an argument-position
// `impl Tr<X>` parameter's bound is an obligation on its term.
func (in *inferer) boundObligations(fd *FnDef, sub map[string]*term, params ...*term) []*obligation {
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
	var addSelf func(self *term, bs []syntax.Bound)
	add := func(name string, bs []syntax.Bound) {
		self, ok := sub[name]
		if !ok {
			return
		}
		addSelf(self, bs)
	}
	addSelf = func(self *term, bs []syntax.Bound) {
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
	if len(params) > 0 {
		off := len(params) - len(sig.Params)
		for i, p := range sig.Params {
			if it, ok := p.Type.(*syntax.ImplTraitType); ok && off+i >= 0 && off+i < len(params) {
				addSelf(params[off+i], it.Bounds)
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
	// For lowering (InferBody): the impl's bounds too, so `(p, eof)` with
	// `impl<I, O1, O2, P1: Parser<I, O1>, P2: Parser<I, O2>> .. for (P1,
	// P2)` types `eof` from I.
	if in.ck.allCrates && fd.Impl != nil && fd.Impl.Item != nil {
		g := &fd.Impl.Item.Generics
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam {
				add(p.Name, p.Bounds)
			}
		}
		for _, w := range g.Where {
			if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && len(w.ForLifetimes) == 0 {
				add(pt.Path.Segments[0].Name, w.Bounds)
			}
		}
	}
	return out
}

// tupleImplMethod is, for lowering's inference (InferBody), method name of
// the one user trait impl for tuples of base's arity that defines it:
// `(p, eof).parse_next(i)` through winnow's `impl<..> Parser<I, (O1, O2),
// E> for (P1, P2)`. nil when none or several match.
func (in *inferer) tupleImplMethod(base *term, name string) *FnDef {
	var found *FnDef
	for _, im := range in.ck.in.g.userImpls {
		fd := im.Fns[name]
		if fd == nil || fd.Item == nil {
			continue
		}
		tt, ok := im.SelfAST.(*syntax.TupleType)
		if !ok || len(tt.Elems) != len(base.args) {
			continue
		}
		snap := in.snapshot()
		_, _, ok = in.implInstance(im, base)
		in.rollback(snap)
		if !ok {
			continue
		}
		if found != nil {
			return nil
		}
		found = fd
	}
	return found
}

// selectFnBlanket resolves, for lowering's inference, an obligation whose
// self is a fn item or pointer through the one blanket impl of its trait
// for an Fn-bounded parameter (`impl<I, O, E, F: FnMut(&mut I) -> Result<O,
// E>> Parser<I, O, E> for F`): the fn's signature fixes the bound, and the
// impl's trait arguments the obligation's.
func (in *inferer) selectFnBlanket(o *obligation, s *term) {
	var cand *Impl
	var bound *term
	var sub map[string]*term
	for _, im := range o.tr.Impls {
		pt, ok := im.SelfAST.(*syntax.PathType)
		if !ok || im.Item == nil || pt.Path == nil || len(pt.Path.Segments) != 1 {
			continue
		}
		self := pt.Path.Segments[0].Name
		var bs []syntax.Bound
		for _, gp := range im.Item.Generics.Params {
			if gp.Kind == syntax.TypeParam && gp.Name == self {
				bs = append(bs, gp.Bounds...)
			}
		}
		for _, w := range im.Item.Generics.Where {
			if wp, ok := w.Type.(*syntax.PathType); ok && wp.Path != nil && len(wp.Path.Segments) == 1 && wp.Path.Segments[0].Name == self {
				bs = append(bs, w.Bounds...)
			}
		}
		isub := fresh(im.Params)
		ft := in.fnBound(bs, &FnDef{Mod: im.Mod}, isub)
		if ft == nil {
			continue
		}
		if cand != nil {
			return
		}
		cand, bound, sub = im, ft, isub
	}
	if cand == nil || cand.Item.Trait == nil || len(bound.args) != len(s.args) {
		return
	}
	ga := cand.Item.Trait.Segments[len(cand.Item.Trait.Segments)-1].Args
	if ga == nil || ga.Paren {
		return
	}
	env := map[string]*Ty{}
	for n := range sub {
		env[n] = nil
	}
	for i := range bound.args {
		in.try(bound.args[i], s.args[i])
	}
	var implArgs []*term
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if a.Type == nil {
			return
		}
		var r *Ty
		in.ck.quiet(func() { r = in.ck.in.resolveTyIn(a.Type, cand.Mod, env, nil) })
		implArgs = append(implArgs, in.fromTy(r, sub))
	}
	if len(implArgs) != len(o.args) {
		return
	}
	for i := range implArgs {
		in.try(o.args[i], implArgs[i])
	}
}

// selectImpls resolves the obligations whose self type is now known.
func (in *inferer) selectImpls(obls []*obligation) {
	if in.ck.allCrates {
		// Nominal selves first: their impls fix the arguments (`E`) a fn
		// item's blanket selection then reads.
		defer func() {
			for _, o := range obls {
				if s := find(o.self); !o.done && s.k == tFn {
					o.done = true
					in.selectFnBlanket(o, s)
				}
			}
		}()
	}
	for _, o := range obls {
		if o.done {
			continue
		}
		s := find(o.self)
		if in.selectIntoBlanket(o, s) {
			o.done = true
			continue
		}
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
		// For lowering, a direct impl for s's type is the one: coherence
		// keeps a blanket impl (`impl<F: FnMut(..)> Parser for F`) from also
		// applying in valid code.
		if blanket && !in.ck.allCrates {
			continue
		}
		var cand *Impl
		for _, im := range o.tr.Impls {
			if im.SelfDef == nil {
				if in.ck.allCrates {
					continue
				}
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
	if s.k != tCon || s.def == nil {
		return nil
	}
	// Pin<P> derefs through P (the next autoderef step strips P's own
	// reference or box): `node.waker` on a `Pin<&mut Waiter>` (tokio).
	// RefCell / lock guards and ManuallyDrop reach their value
	// (`cell.borrow_mut().take()`, tokio's worker core slot).
	isStd := (s.def.Mod == nil && s.def.Kind == TDNative) || (s.def.Mod != nil && s.def.Mod.Crate == in.ck.in.g.std)
	if isStd && len(s.args) > 0 {
		switch s.def.Name {
		case "Box", "Rc", "Arc", "Pin", "Ref", "RefMut", "MutexGuard", "RwLockReadGuard", "RwLockWriteGuard", "ManuallyDrop", "AssertUnwindSafe":
			return s.args[0]
		}
	}
	if s.def.Mod == nil {
		return nil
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

// selectIntoBlanket resolves an obligation `s: Tr<..>` whose self still has
// an open literal (`num_args(1..)`: RangeFrom<{integer}>) through Tr's one
// blanket impl `impl<I: Into<X>> Tr<..> for I`: as rustc's selection does,
// `X: From<s>` with exactly one unifying std From impl of X fixes s
// (`impl From<RangeFrom<usize>> for ValueRange`: the literal is usize).
func (in *inferer) selectIntoBlanket(o *obligation, s *term) bool {
	if !hasOpenLit(s, 0) {
		return false
	}
	var bi *Impl
	for _, im := range in.ck.in.g.blanketImpls {
		if im.Trait == o.tr {
			if bi != nil {
				return false
			}
			bi = im
		}
	}
	if bi == nil || bi.Item == nil || bi.Item.Trait == nil {
		return false
	}
	pt, ok := bi.SelfAST.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 {
		return false
	}
	self := pt.Path.Segments[0].Name
	var bs []syntax.Bound
	for _, gp := range bi.Item.Generics.Params {
		if gp.Kind == syntax.TypeParam && gp.Name == self {
			bs = append(bs, gp.Bounds...)
		}
	}
	for _, w := range bi.Item.Generics.Where {
		if wp, ok := w.Type.(*syntax.PathType); ok && wp.Path != nil && len(wp.Path.Segments) == 1 && wp.Path.Segments[0].Name == self {
			bs = append(bs, w.Bounds...)
		}
	}
	var into syntax.Type
	for _, b := range bs {
		if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Name != "Into" || last.Args == nil || last.Args.Paren || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
			continue
		}
		var tr *TraitDef
		in.ck.quiet(func() { tr, _ = in.ck.in.resolvePathIn(b.Trait, nsType, bi.Mod, nil).(*TraitDef) })
		if tr == nil || tr.Mod == nil || tr.Mod.Crate != in.ck.in.g.std {
			continue
		}
		into = last.Args.Args[0].Type
	}
	if into == nil {
		return false
	}
	snap := in.snapshot()
	isub, env, ok := in.implInstance(bi, s)
	if !ok {
		in.rollback(snap)
		return false
	}
	if ga := bi.Item.Trait.Segments[len(bi.Item.Trait.Segments)-1].Args; ga != nil && !ga.Paren {
		i := 0
		for _, a := range ga.Args {
			if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
				continue
			}
			if i < len(o.args) {
				var r *Ty
				in.ck.quiet(func() { r = in.ck.in.resolveTyIn(a.Type, bi.Mod, env, nil) })
				in.try(in.fromTy(r, isub), o.args[i])
			}
			i++
		}
	}
	var xr *Ty
	in.ck.quiet(func() { xr = in.ck.in.resolveTyIn(into, bi.Mod, env, nil) })
	xs := find(in.fromTy(xr, isub))
	in.rollback(snap)
	if xs.k != tCon || xs.def == nil {
		return false
	}
	// The From impls of X whose argument unifies with s.
	fromArg := func(im *Impl) *term {
		if im.Trait == nil || im.Trait.Name != "From" || im.Trait.Mod == nil || im.Trait.Mod.Crate != in.ck.in.g.std || im.Item == nil || im.Item.Trait == nil {
			return nil
		}
		ga := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1].Args
		if ga == nil || ga.Paren || len(ga.Args) != 1 || ga.Args[0].Type == nil {
			return nil
		}
		sub, env, ok := in.implInstance(im, xs)
		if !ok {
			return nil
		}
		var r *Ty
		in.ck.quiet(func() { r = in.ck.in.resolveTyIn(ga.Args[0].Type, im.Mod, env, nil) })
		return in.fromTy(r, sub)
	}
	var pick *Impl
	for _, im := range xs.def.Impls {
		snap := in.snapshot()
		a := fromArg(im)
		fits := a != nil && in.try(a, s)
		in.rollback(snap)
		if fits {
			if pick != nil {
				return false
			}
			pick = im
		}
	}
	if pick == nil {
		return false
	}
	return in.try(fromArg(pick), s)
}

// hasOpenLit reports whether t still contains an untyped integer or float
// literal variable.
func hasOpenLit(t *term, depth int) bool {
	t = find(t)
	if depth > 8 || t == nil {
		return false
	}
	if t.k == tVar {
		return t.lit != litNone
	}
	for _, a := range t.args {
		if hasOpenLit(a, depth+1) {
			return true
		}
	}
	return false
}
