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

// bindIterItemBounds unifies the `Item` binding of fd's type parameters
// bounded by std's IntoIterator or Iterator (`I: IntoIterator<Item = T>`)
// with the items of what each parameter was instantiated to: clap's
// `FlatSet::extend(group_members)` fixes the set's T from the Vec<Id>.
func (in *inferer) bindIterItemBounds(fd *FnDef, sub map[string]*term) {
	if fd.Item == nil {
		return
	}
	env := map[string]*Ty{}
	for n := range sub {
		env[n] = nil
	}
	visit := func(name string, bs []syntax.Bound) {
		self, ok := sub[name]
		if !ok {
			return
		}
		for _, b := range bs {
			if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if (last.Name != "IntoIterator" && last.Name != "Iterator") || last.Args == nil || last.Args.Paren {
				continue
			}
			var tr *TraitDef
			in.ck.quiet(func() { tr, _ = in.ck.in.resolvePathIn(b.Trait, nsType, fd.Mod, nil).(*TraitDef) })
			if tr == nil || tr.Mod == nil || tr.Mod.Crate != in.ck.in.g.std {
				continue
			}
			for _, a := range last.Args.Args {
				if a.AssocName != "Item" || a.Type == nil {
					continue
				}
				item := in.intoIterItem(self)
				if item.k == tErr {
					continue
				}
				var r *Ty
				in.ck.quiet(func() { r = in.ck.in.resolveTyIn(a.Type, fd.Mod, env, nil) })
				in.try(in.fromTy(r, sub), item)
			}
		}
	}
	g := &fd.Item.Sig.Generics
	for _, gp := range g.Params {
		if gp.Kind == syntax.TypeParam {
			visit(gp.Name, gp.Bounds)
		}
	}
	for _, w := range g.Where {
		if wp, ok := w.Type.(*syntax.PathType); ok && wp.Path != nil && len(wp.Path.Segments) == 1 {
			visit(wp.Path.Segments[0].Name, w.Bounds)
		}
	}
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
		out = append(out, in.boundObls(fd.Mod, res, self, bs)...)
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

// boundObls is the obligations `self: Tr<args>` of bounds bs written in mod
// (user traits with type arguments only); res resolves an argument type.
func (in *inferer) boundObls(mod *Module, res func(syntax.Type) *term, self *term, bs []syntax.Bound) []*obligation {
	var out []*obligation
	for _, b := range bs {
		if b.Trait == nil || b.Maybe || len(b.ForLifetimes) > 0 {
			continue
		}
		ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
		if ga == nil || ga.Paren {
			continue
		}
		var tr *TraitDef
		in.ck.quiet(func() { tr, _ = in.ck.in.resolvePathIn(b.Trait, nsType, mod, nil).(*TraitDef) })
		if tr == nil || tr.Mod == nil {
			continue
		}
		// std's Into too, for lowering: selectImpls fixes an open literal
		// argument through the target's From impls.
		stdInto := in.ck.allCrates && tr.Name == "Into" && tr.Mod.Crate == in.ck.in.g.std
		if !stdInto && !in.ck.ownCrate(tr.Mod.Crate) {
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
	return out
}

// superTraitArgs is the arguments with which trait sub, instantiated with
// args, has supertrait tr (directly), or nil.
func (in *inferer) superTraitArgs(sub *TraitDef, args []*term, tr *TraitDef) []*term {
	if sub == nil || sub.Item == nil || len(args) != len(sub.Params) {
		return nil
	}
	ti := sub.Item
	tsub := map[string]*term{}
	env := map[string]*Ty{}
	for i, p := range sub.Params {
		tsub[p] = args[i]
		env[p] = nil
	}
	for _, b := range ti.Supertraits {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		var btr *TraitDef
		in.ck.quiet(func() { btr, _ = in.ck.in.resolvePathIn(b.Trait, nsType, sub.Mod, nil).(*TraitDef) })
		if btr != tr {
			continue
		}
		ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
		if ga == nil || ga.Paren {
			return nil
		}
		var out []*term
		for _, a := range ga.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			if a.Type == nil {
				return nil
			}
			var r *Ty
			in.ck.quiet(func() { r = in.ck.in.resolveTyIn(a.Type, sub.Mod, env, nil) })
			out = append(out, in.fromTy(r, tsub))
		}
		return out
	}
	return nil
}

// scopeBoundArgs is the trait arguments of the in-scope bound `name: tr<..>`
// (the enclosing fn's generics; `Self` in a trait's own body is bounded by
// the trait with its parameters), or nil.
func (in *inferer) scopeBoundArgs(name string, tr *TraitDef) []*term {
	ck := in.ck
	if name == "Self" && ck.scopeTrait == tr {
		var out []*term
		for _, p := range tr.Params {
			t, ok := in.sub[p]
			if !ok {
				return nil
			}
			out = append(out, t)
		}
		return out
	}
	if in.sig == nil {
		return nil
	}
	env := map[string]*Ty{}
	for n := range in.sub {
		env[n] = nil
	}
	var found []*term
	check := func(bs []syntax.Bound) {
		for _, b := range bs {
			if found != nil || b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			var btr *TraitDef
			ck.quiet(func() { btr, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if btr != tr {
				continue
			}
			ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
			if ga == nil || ga.Paren {
				continue
			}
			var args []*term
			for _, a := range ga.Args {
				if a.Lifetime != "" || a.AssocName != "" {
					continue
				}
				if a.Type == nil {
					return
				}
				var r *Ty
				ck.quiet(func() { r = ck.in.resolveTyIn(a.Type, ck.mod, env, nil) })
				args = append(args, in.fromTy(r, in.sub))
			}
			found = args
		}
	}
	g := &in.sig.Generics
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam && p.Name == name {
			check(p.Bounds)
		}
	}
	for _, w := range g.Where {
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == name {
			check(w.Bounds)
		}
	}
	return found
}

// implBoundObls is the obligations of a selected impl's own bounds on its
// instantiated parameters sub: winnow's `impl<P: Parser<I, O, E>, ..>
// Parser<I, O2, E> for ParseTo<P, I, O, O2, E>` puts `digit1: Parser<I, ..>`
// in play, whose fn blanket ties digit1's Input to I.
func (in *inferer) implBoundObls(im *Impl, sub map[string]*term, env map[string]*Ty) []*obligation {
	if im.Item == nil || len(sub) == 0 {
		return nil
	}
	res := func(t syntax.Type) *term {
		var r *Ty
		in.ck.quiet(func() { r = in.ck.in.resolveTyIn(t, im.Mod, env, nil) })
		return in.fromTy(r, sub)
	}
	var out []*obligation
	g := &im.Item.Generics
	for _, p := range g.Params {
		if self, ok := sub[p.Name]; ok && p.Kind == syntax.TypeParam {
			out = append(out, in.boundObls(im.Mod, res, self, p.Bounds)...)
		}
	}
	for _, w := range g.Where {
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && len(w.ForLifetimes) == 0 {
			if self, ok := sub[pt.Path.Segments[0].Name]; ok {
				out = append(out, in.boundObls(im.Mod, res, self, w.Bounds)...)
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
	if len(in.pendingProjs) > 0 && in.selDepth == 0 {
		in.retryProjs()
	}
	if len(in.pendingObls) > 0 && in.selDepth == 0 {
		obls = append(append([]*obligation(nil), obls...), in.pendingObls...)
	}
	if in.ck.allCrates {
		// Nominal selves first: their impls fix the arguments (`E`) a fn
		// item's blanket selection then reads.
		defer func() {
			for _, o := range obls {
				if s := find(o.self); !o.done && s.k == tFn {
					o.done = true
					if bi := in.soleNonFnBlanket(o.tr); bi != nil && !in.hasFnBlanket(o.tr) {
						// A callable through a trait whose one blanket impl
						// is over another bound (a closure returned as
						// winnow's `impl ModalParser<..>`: `P: Parser<I, O,
						// ErrMode<E>>`, then Parser's Fn blanket).
						in.applyImplArgs(o, bi, s, false)
						continue
					}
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
		if o.tr.Name == "Into" && o.tr.Mod != nil && o.tr.Mod.Crate == in.ck.in.g.std {
			// `occurrences: impl Into<Range>` given `1..` (winnow): X's From
			// impls decide the literal (lowering only, see boundObls).
			if len(o.args) == 1 && hasOpenLit(s, 0) {
				o.done = in.selectFromImplFor(o.args[0], s)
			} else if !hasOpenLit(s, 0) {
				o.done = true
			}
			continue
		}
		if s.k == tParam && in.ck.allCrates {
			// A rigid parameter: the bound in scope names the arguments
			// (`Self: Parser<I, O, E>` in Parser's provided `parse`, the
			// trait's own I, O, E; or `P: Parser<I, O, E>` on the fn).
			if args := in.scopeBoundArgs(s.name, o.tr); len(args) == len(o.args) {
				o.done = true
				for i := range o.args {
					in.try(o.args[i], args[i])
				}
			}
			continue
		}
		if s.k == tErr && s.dynTr == o.tr && len(s.dynArgs) == len(o.args) {
			// An opaque `impl Tr<A..>` (winnow's `separated(..)` passed to
			// `delimited`) implements Tr with its own arguments.
			o.done = true
			for i := range o.args {
				in.try(o.args[i], s.dynArgs[i])
			}
			continue
		}
		if s.k == tErr && s.dynTr != nil && in.ck.allCrates {
			// An opaque `impl Sub<A..>` implements Sub's supertraits with
			// the arguments Sub's declaration gives them (winnow's
			// `ModalParser<I, O, E>: Parser<I, O, ErrMode<E>>`).
			if args := in.superTraitArgs(s.dynTr, s.dynArgs, o.tr); len(args) == len(o.args) {
				o.done = true
				for i := range o.args {
					in.try(o.args[i], args[i])
				}
			}
			continue
		}
		if (s.k == tTuple || s.k == tRef) && in.ck.allCrates {
			// A tuple self (winnow's `alt((a, b))`: `(A, B): Alt<I, O, E>`
			// through the macro-generated impl for that arity), or a
			// reference (`"#": Parser<I, O, E>` through `impl<'s, I, E>
			// Parser<I, <I as Stream>::Slice, E> for &'s str`).
			var cand *Impl
			for _, im := range in.ck.in.g.userImpls {
				if im.Trait != o.tr {
					continue
				}
				if s.k == tTuple {
					tt, ok := im.SelfAST.(*syntax.TupleType)
					if !ok || len(tt.Elems) != len(s.args) {
						continue
					}
				} else if _, ok := im.SelfAST.(*syntax.RefType); !ok {
					continue
				}
				snap := in.snapshot()
				_, _, ok := in.implInstance(im, s)
				in.rollback(snap)
				if !ok {
					continue
				}
				if cand != nil {
					cand = nil
					break
				}
				cand = im
			}
			if cand != nil {
				o.done = true
				in.applyImplArgs(o, cand, s, false)
			}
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
		var cands []*Impl
		for _, im := range o.tr.Impls {
			if im.SelfDef == nil {
				if in.ck.allCrates {
					continue
				}
				cands = nil
				break
			}
			if im.SelfDef == s.def {
				cands = append(cands, im)
			}
		}
		if len(cands) > 1 {
			// Several impls for s's type (clap's `IntoResettable<StyledStr>`
			// and `IntoResettable<OsStr>` for `Option<&'static str>`): the one
			// whose self type and trait arguments fit the obligation's.
			var fit *Impl
			for _, im := range cands {
				snap := in.snapshot()
				ok := in.applyImplArgs(o, im, s, true)
				in.rollback(snap)
				if ok {
					if fit != nil {
						fit = nil
						break
					}
					fit = im
				}
			}
			cands = nil
			if fit != nil {
				cands = []*Impl{fit}
			}
		}
		if len(cands) == 0 && in.ck.allCrates {
			// No direct impl: the trait's one blanket impl over a bounded
			// parameter (winnow's `impl<I, O, E, P: Parser<I, O, ErrMode<E>>>
			// ModalParser<I, O, E> for P`), whose bound the impl's own
			// obligations then select. Fn-bounded blankets cover callables,
			// not nominal types.
			if pick := in.soleNonFnBlanket(o.tr); pick != nil {
				cands = []*Impl{pick}
			}
		}
		if len(cands) == 1 {
			in.applyImplArgs(o, cands[0], s, false)
		}
	}
}

// pendingProj is an impl's trait argument awaiting the impl parameters it
// projects from (see applyImplArgs).
type pendingProj struct {
	arg *term
	im  *Impl
	ast syntax.Type
	sub map[string]*term
}

// retryProjs resolves the pending projections whose impl parameters are now
// known, reporting whether any did.
func (in *inferer) retryProjs() bool {
	progress := false
	kept := in.pendingProjs[:0]
	for _, p := range in.pendingProjs {
		env := map[string]*Ty{}
		for n, t := range p.sub {
			env[n] = toTy(t, 0)
		}
		var r *Ty
		in.ck.quiet(func() { r = in.ck.in.resolveTyIn(p.ast, p.im.Mod, env, nil) })
		if !r.known() {
			kept = append(kept, p)
			continue
		}
		in.try(p.arg, in.fromTy(r, p.sub))
		progress = true
	}
	in.pendingProjs = kept
	return progress
}

// soleNonFnBlanket is tr's one blanket impl whose self parameter has bounds
// and none of the Fn family, or nil.
func (in *inferer) soleNonFnBlanket(tr *TraitDef) *Impl {
	var pick *Impl
	for _, bi := range in.ck.in.g.blanketImpls {
		if bi.Trait != tr || bi.Item == nil {
			continue
		}
		if b := blanketSelfBounds(bi); b == nil || boundsAreFn(b) {
			continue
		}
		if pick != nil {
			return nil
		}
		pick = bi
	}
	return pick
}

// hasFnBlanket reports whether tr has a blanket impl over an Fn-bounded
// parameter.
func (in *inferer) hasFnBlanket(tr *TraitDef) bool {
	for _, bi := range in.ck.in.g.blanketImpls {
		if bi.Trait == tr && bi.Item != nil {
			if b := blanketSelfBounds(bi); b != nil && boundsAreFn(b) {
				return true
			}
		}
	}
	return false
}

// blanketSelfBounds is the bounds on the self parameter of blanket impl bi
// (`impl<P: Tr> X for P`), nil when its self is no bare parameter.
func blanketSelfBounds(bi *Impl) []syntax.Bound {
	pt, ok := bi.SelfAST.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 {
		return nil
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
	return bs
}

// boundsAreFn reports whether bs names an Fn-family trait.
func boundsAreFn(bs []syntax.Bound) bool {
	for _, b := range bs {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		switch b.Trait.Segments[len(b.Trait.Segments)-1].Name {
		case "Fn", "FnMut", "FnOnce", "AsyncFn", "AsyncFnMut", "AsyncFnOnce":
			return true
		}
	}
	return false
}

// applyImplArgs unifies obligation o (self s) with impl im: its self type,
// then its trait arguments against o's. With strict, every argument must
// unify; otherwise each is tried on its own. It reports whether all fit.
func (in *inferer) applyImplArgs(o *obligation, im *Impl, s *term, strict bool) bool {
	if im.Item == nil || im.Item.Trait == nil {
		return false
	}
	implSub, env, ok := in.implInstance(im, s)
	if !ok {
		return false
	}
	ga := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1].Args
	if ga == nil || ga.Paren {
		return !strict
	}
	var implArgs []*term
	var projs []int
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if a.Type == nil {
			return false
		}
		var r *Ty
		in.ck.quiet(func() { r = in.ck.in.resolveTyIn(a.Type, im.Mod, env, nil) })
		if !r.known() && in.ck.allCrates {
			projs = append(projs, len(implArgs))
		}
		implArgs = append(implArgs, in.fromTy(r, implSub))
	}
	if len(implArgs) != len(o.args) {
		return false
	}
	if !strict {
		// An argument naming a projection of an impl parameter (winnow's
		// `impl<'s, I, E> Parser<I, <I as Stream>::Slice, E> for &'s str`)
		// resolves once the parameter is known.
		k := 0
		for _, a := range ga.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			for _, p := range projs {
				if p == k {
					in.pendingProjs = append(in.pendingProjs, &pendingProj{arg: o.args[k], im: im, ast: a.Type, sub: implSub})
				}
			}
			k++
		}
	}
	all := true
	for i := range implArgs {
		if strict {
			if !in.unify(o.args[i], implArgs[i]) {
				return false
			}
		} else if !in.try(o.args[i], implArgs[i]) {
			all = false
		}
	}
	if !strict && in.ck.allCrates && in.selDepth < 8 {
		// The impl's own bounds become obligations (on its parameters as
		// this match instantiated them), selected now when their selves
		// are known, otherwise on a later round.
		if extra := in.implBoundObls(im, implSub, env); len(extra) > 0 {
			in.selDepth++
			in.selectImpls(extra)
			in.selDepth--
			for _, x := range extra {
				if !x.done {
					in.pendingObls = append(in.pendingObls, x)
				}
			}
		}
	}
	return all
}

// implInstance matches im's self type against s. A generic impl
// (`impl<T> Pointer<T> for Shared<T>`) gets fresh variables for its
// parameters, fixed by that match; sub maps them and env names them for
// resolving the impl's other types. ok is false when s is not an instance.
func (in *inferer) implInstance(im *Impl, s *term) (sub map[string]*term, env map[string]*Ty, ok bool) {
	sub = map[string]*term{}
	env = map[string]*Ty{}
	for _, p := range im.Params {
		sub[p] = newVar(litNone)
		env[p] = nil
	}
	var st *Ty
	in.ck.quiet(func() { st = in.ck.in.resolveTyIn(im.SelfAST, im.Mod, env, nil) })
	// A non-generic impl still fixes s's open arguments (clap's `impl
	// IntoResettable<StyledStr> for Option<&'static str>` types a `None`).
	if st == nil {
		return sub, env, len(im.Params) == 0
	}
	if !in.try(in.fromTy(st, sub), s) {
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
	// The blanket impl of the obligation's trait whose trait arguments fit
	// (clap has `impl<I: Into<X>> IntoResettable<X> for I` for several X;
	// `num_args(0..)` wants IntoResettable<ValueRange>), and its X.
	intoTarget := func(bi *Impl) *term {
		if bi.Item == nil || bi.Item.Trait == nil {
			return nil
		}
		pt, ok := bi.SelfAST.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 {
			return nil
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
			return nil
		}
		snap := in.snapshot()
		defer in.rollback(snap)
		isub, env, ok := in.implInstance(bi, s)
		if !ok {
			return nil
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
					if !in.try(in.fromTy(r, isub), o.args[i]) {
						return nil
					}
				}
				i++
			}
		}
		var xr *Ty
		in.ck.quiet(func() { xr = in.ck.in.resolveTyIn(into, bi.Mod, env, nil) })
		if xr == nil || !xr.known() || xr.Def == nil {
			return nil
		}
		// Resolved before the rollback: X's own type is concrete here.
		return in.fromTy(xr, map[string]*term{})
	}
	var xs *term
	for _, im := range in.ck.in.g.blanketImpls {
		if im.Trait != o.tr {
			continue
		}
		if x := intoTarget(im); x != nil {
			if xs != nil {
				return false
			}
			xs = find(x)
		}
	}
	return in.selectFromImplFor(xs, s)
}

// selectFromImplFor fixes s's open literals through the one From impl of X
// (xs) whose argument unifies with s: `RangeFrom<{integer}>: Into<Range>`
// with `impl From<RangeFrom<usize>> for Range` makes the literal usize.
func (in *inferer) selectFromImplFor(xs *term, s *term) bool {
	if xs == nil {
		return false
	}
	xs = find(xs)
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
