package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Coherence (E0119): two impls of one trait whose self types and trait
// arguments unify would both apply to some type, unless a bound of one of
// them cannot hold there. As in rustc's coherence, a bound left on a
// parameter may hold (another crate may implement it), and a bound on a
// concrete type keeps the impls apart unless this crate implements it.
// Pairs whose bounds this check cannot decide are not judged.

// coherenceFeatures are crate features that change overlap rules.
var coherenceFeatures = map[string]bool{
	"specialization": true, "min_specialization": true, "marker_trait_attr": true,
	"negative_impls": true, "with_negative_coherence": true, "rustc_attrs": true,
	"auto_traits": true,
}

func (ck *checker) coherence(crateAttrs []syntax.Attr) {
	for _, a := range crateAttrs {
		if a.Path != "feature" {
			continue
		}
		for _, t := range a.Tokens {
			if t.Kind == syntax.Ident && coherenceFeatures[t.Text] {
				return
			}
		}
	}
	impls := ck.in.g.userImpls
	type resolved struct {
		self   *Ty
		targs  []*Ty
		ok     bool
		env    map[string]*Ty
		bounds []implBound
	}
	res := make([]resolved, len(impls))
	for i, im := range impls {
		if bounds, ok := ck.coherenceBounds(im); ok {
			self, targs, env, ok := ck.implTys(im, "\x00"+itoa(i)+":")
			res[i] = resolved{self, targs, ok, env, bounds}
		}
	}
	boundsHold := func(r resolved, s map[string]*Ty) bool {
		for _, b := range r.bounds {
			v := substVars(r.env[b.param], s, 0)
			switch {
			case isUnifyVar(v):
				continue // another crate's type may satisfy it
			case hasUnifyVar(v, s, 0):
				return false // undecided
			case !ck.certainlyImplements(v, b.trait):
				return false // disjoint, or undecided
			}
		}
		return true
	}
	// paramBounded reports whether the impl parameter that unify variable
	// v stands for has a trait bound.
	paramBounded := func(r resolved, v *Ty) bool {
		for _, b := range r.bounds {
			if p := r.env[b.param]; p == v || p != nil && p.Name == v.Name {
				return true
			}
		}
		return false
	}
	for j, b := range impls {
		if !res[j].ok {
			continue
		}
		if tr := b.Trait; tr.Mod != nil && tr.Mod.Crate == ck.in.g.std && len(res[j].targs) == 1 {
			s := map[string]*Ty{}
			switch {
			case tr.Name == "From" && unifyTys(res[j].self, res[j].targs[0], s, ck.in) && boundsHold(res[j], s):
				// core's `impl<T> From<T> for T` already covers it.
				ck.errorf(b.Item.Pos, "E0119", "conflicting implementations of trait `From<%s>` for type `%s`", coherenceName(res[j].targs[0]), coherenceName(res[j].self))
				continue
			case tr.Name == "Into" && isUnifyVar(res[j].targs[0]) && !paramBounded(res[j], res[j].targs[0]):
				// core's `impl<T, U> Into<U> for T where U: From<T>`: any U
				// may implement From<Self>.
				ck.errorf(b.Item.Pos, "E0119", "conflicting implementations of trait `Into<_>` for type `%s`", coherenceName(res[j].self))
				continue
			}
		}
		for i := 0; i < j; i++ {
			a := impls[i]
			if !res[i].ok || a.Trait != b.Trait || len(res[i].targs) != len(res[j].targs) {
				continue
			}
			s := map[string]*Ty{}
			if !unifyTys(res[i].self, res[j].self, s, ck.in) {
				continue
			}
			same := true
			for k := range res[i].targs {
				if !unifyTys(res[i].targs[k], res[j].targs[k], s, ck.in) {
					same = false
					break
				}
			}
			if same && boundsHold(res[i], s) && boundsHold(res[j], s) {
				if isUnifyVar(res[j].self) {
					ck.errorf(b.Item.Pos, "E0119", "conflicting implementations of trait `%s`", b.Trait.Name)
				} else {
					ck.errorf(b.Item.Pos, "E0119", "conflicting implementations of trait `%s` for type `%s`", b.Trait.Name, coherenceName(res[j].self))
				}
				break
			}
		}
	}
}

// implBound is a trait bound `param: trait` of an impl's generic parameter.
type implBound struct {
	param string
	trait *TraitDef
}

// coherenceBounds reports whether im is a positive, non-specializing
// trait impl the overlap check can judge, and returns the trait bounds of
// its parameters (inline or in `where T: Trait` clauses). Bounds with
// arguments, higher-ranked binders or on other types make it unjudged.
func (ck *checker) coherenceBounds(im *Impl) ([]implBound, bool) {
	it := im.Item
	if it == nil || im.Trait == nil || it.Negative || it.Default {
		return nil, false
	}
	if im.Trait.Item != nil && hasAttr(im.Trait.Item.Attrs, "marker") {
		return nil, false
	}
	for _, sub := range it.Items {
		if f, ok := sub.(*syntax.FnItem); ok && f.Default {
			return nil, false
		}
	}
	var out []implBound
	add := func(param string, bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait == nil || b.Maybe {
				continue // lifetimes, ?Sized
			}
			if last := b.Trait.Segments[len(b.Trait.Segments)-1]; last.Name == "Sized" && last.Args == nil {
				continue // implied for every type parameter
			}
			if len(b.ForLifetimes) > 0 || len(b.Trait.Segments) == 0 || b.Trait.Segments[len(b.Trait.Segments)-1].Args != nil {
				return false
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) })
			if tr == nil {
				return false
			}
			out = append(out, implBound{param, tr})
		}
		return true
	}
	for _, p := range it.Generics.Params {
		if p.Kind == syntax.TypeParam && !add(p.Name, p.Bounds) {
			return nil, false
		}
	}
	for _, w := range it.Generics.Where {
		if w.Lifetime != "" {
			continue
		}
		pt, ok := w.Type.(*syntax.PathType)
		if !ok || len(w.ForLifetimes) > 0 || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 || !isTypeParam(&it.Generics, pt.Path.Segments[0].Name) {
			return nil, false
		}
		if !add(pt.Path.Segments[0].Name, w.Bounds) {
			return nil, false
		}
	}
	return out, true
}

// certainlyImplements reports whether concrete type t certainly
// implements tr: a user trait through a non-generic impl for t's
// definition, or a std trait t's user type derives.
func (ck *checker) certainlyImplements(t *Ty, tr *TraitDef) bool {
	if !t.known() || t.K != TyDef || len(t.Args) > 0 {
		return false
	}
	if tr.Mod != nil && tr.Mod.Crate == ck.in.g.main {
		for _, im := range tr.Impls {
			if im.SelfDef == t.Def && len(im.Params) == 0 && im.Item != nil && !im.Item.Negative && len(im.Item.Generics.Where) == 0 {
				return true
			}
		}
		return false
	}
	return tr.Mod != nil && tr.Mod.Crate == ck.in.g.std && t.Def.Mod != nil && t.Def.Mod.Crate == ck.in.g.main && t.Def.Derives[tr.Name]
}

// substVars replaces the bound unification variables of t (per s).
func substVars(t *Ty, s map[string]*Ty, depth int) *Ty {
	t = walkVar(t, s)
	if t == nil || isUnifyVar(t) || len(t.Args) == 0 || depth > 16 {
		return t
	}
	c := *t
	c.Args = make([]*Ty, len(t.Args))
	for i, a := range t.Args {
		c.Args[i] = substVars(a, s, depth+1)
	}
	return &c
}

// hasUnifyVar reports whether t still contains a unification variable.
func hasUnifyVar(t *Ty, s map[string]*Ty, depth int) bool {
	t = walkVar(t, s)
	if t == nil || depth > 16 {
		return false
	}
	if isUnifyVar(t) {
		return true
	}
	for _, a := range t.Args {
		if hasUnifyVar(a, s, depth+1) {
			return true
		}
	}
	return false
}

// implTys resolves im's self type and trait arguments with each of its
// parameters as a unification variable named tag+param.
func (ck *checker) implTys(im *Impl, tag string) (self *Ty, targs []*Ty, env map[string]*Ty, ok bool) {
	env = make(map[string]*Ty, len(im.Params))
	for _, p := range im.Params {
		mark := ""
		if maybeUnsizedParam(im.Item.Generics, p) {
			mark = "?" // `?Sized`: may stand for str, [T] or dyn Trait
		}
		env[p] = &Ty{K: TyParam, Name: tag + mark + p}
	}
	ok = true
	ck.quiet(func() {
		self = ck.in.resolveTyIn(im.SelfAST, im.Mod, env, nil)
		for _, ga := range implTraitArgs(im) {
			var t *Ty
			if ga.Type != nil {
				t = ck.in.resolveTyIn(ga.Type, im.Mod, env, nil)
			} else if name := constArgParam(ga.Const); name != "" && env[name] != nil {
				t = env[name]
			} else {
				t = constTy(ck.in.evalConstExpr(ga.Const, im.Mod, nil))
			}
			targs = append(targs, t)
		}
	})
	if !comparableTy(self, tag, 0) {
		return nil, nil, nil, false
	}
	for _, t := range targs {
		if !comparableTy(t, tag, 0) {
			return nil, nil, nil, false
		}
	}
	return self, targs, env, true
}

// comparableTy reports whether t is fully resolved: every part a concrete
// type, a const, or one of this impl's variables.
func comparableTy(t *Ty, tag string, depth int) bool {
	if t == nil || depth > 16 {
		return false
	}
	if t.Const != nil {
		return true
	}
	switch t.K {
	case TyParam:
		return strings.HasPrefix(t.Name, tag)
	case TyDef:
		if t.Def == fnPtrDef {
			return false // return types and higher-ranked binders are not modelled
		}
		for _, a := range t.Args {
			if !comparableTy(a, tag, depth+1) {
				return false
			}
		}
		return true
	case TyDyn:
		return len(t.Traits) > 0 && len(t.Assoc) == 0
	case TyNever:
		return true
	}
	return false
}

func isUnifyVar(t *Ty) bool { return t.K == TyParam && strings.HasPrefix(t.Name, "\x00") }

func walkVar(t *Ty, s map[string]*Ty) *Ty {
	for t != nil && isUnifyVar(t) {
		b, ok := s[t.Name]
		if !ok {
			return t
		}
		t = b
	}
	return t
}

func occurs(name string, t *Ty, s map[string]*Ty) bool {
	t = walkVar(t, s)
	if isUnifyVar(t) {
		return t.Name == name
	}
	for _, a := range t.Args {
		if occurs(name, a, s) {
			return true
		}
	}
	return false
}

// unifyTys unifies two resolved impl types, binding variables in s.
func unifyTys(a, b *Ty, s map[string]*Ty, in *Interp) bool {
	a, b = walkVar(a, s), walkVar(b, s)
	if isUnifyVar(a) {
		if isUnifyVar(b) && a.Name == b.Name {
			return true
		}
		if occurs(a.Name, b, s) {
			return false
		}
		if !strings.Contains(a.Name, ":?") && unsizedTy(b) {
			return false // a plain parameter is implicitly Sized
		}
		s[a.Name] = b
		return true
	}
	if isUnifyVar(b) {
		return unifyTys(b, a, s, in)
	}
	if a.Const != nil || b.Const != nil {
		return a.Const != nil && b.Const != nil && in.valEq(*a.Const, *b.Const, syntax.Pos{})
	}
	if a.K != b.K {
		return false
	}
	switch a.K {
	case TyDef:
		if a.Def != b.Def || a.Mut != b.Mut || len(a.Args) != len(b.Args) {
			return false
		}
		if a.Def == arrayDef && a.Len != b.Len {
			return false
		}
		for i := range a.Args {
			if !unifyTys(a.Args[i], b.Args[i], s, in) {
				return false
			}
		}
		return true
	case TyDyn:
		if len(a.Traits) != len(b.Traits) {
			return false
		}
	outer:
		for _, x := range a.Traits {
			for _, y := range b.Traits {
				if x == y {
					continue outer
				}
			}
			return false
		}
		return true
	case TyNever:
		return true
	}
	return false
}

// maybeUnsizedParam reports whether generic parameter name is `?Sized`.
func maybeUnsizedParam(g syntax.Generics, name string) bool {
	for _, p := range g.Params {
		if p.Name == name {
			for _, b := range p.Bounds {
				if b.Maybe {
					return true
				}
			}
		}
	}
	return false
}

// unsizedTy reports whether t is certainly a dynamically sized type.
func unsizedTy(t *Ty) bool {
	return t.K == TyDyn || t.K == TyDef && (t.Def == strDef || t.Def == sliceDef)
}

// coherenceName renders an impl type for the E0119 message, with its
// parameters shown as `_` as rustc does.
func coherenceName(t *Ty) string {
	if t == nil {
		return "_"
	}
	if isUnifyVar(t) {
		return "_"
	}
	if t.K == TyDef && len(t.Args) > 0 {
		c := *t
		c.Args = make([]*Ty, len(t.Args))
		for i, a := range t.Args {
			if isUnifyVar(a) {
				c.Args[i] = &Ty{K: TyInfer, Name: "_"}
			} else {
				c.Args[i] = a
			}
		}
		return diagTypeName(&c)
	}
	return diagTypeName(t)
}
