package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Coherence (E0119): two impls of one trait whose self types and trait
// arguments unify would both apply to some type. Only impls whose
// parameters carry no bounds are compared, as bounds can make impls
// disjoint in ways this check does not model.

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
		self  *Ty
		targs []*Ty
		ok    bool
	}
	res := make([]resolved, len(impls))
	for i, im := range impls {
		if unboundedImpl(im) {
			self, targs, ok := ck.implTys(im, "\x00"+itoa(i)+":")
			res[i] = resolved{self, targs, ok}
		}
	}
	for j, b := range impls {
		if !res[j].ok {
			continue
		}
		if tr := b.Trait; tr.Name == "From" && tr.Mod != nil && tr.Mod.Crate == ck.in.g.std && len(res[j].targs) == 1 &&
			unifyTys(res[j].self, res[j].targs[0], map[string]*Ty{}, ck.in) {
			// core's `impl<T> From<T> for T` already covers it.
			ck.errorf(b.Item.Pos, "E0119", "conflicting implementations of trait `From<%s>` for type `%s`", coherenceName(res[j].targs[0]), coherenceName(res[j].self))
			continue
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
			if same {
				ck.errorf(b.Item.Pos, "E0119", "conflicting implementations of trait `%s` for type `%s`", b.Trait.Name, coherenceName(res[j].self))
				break
			}
		}
	}
}

// unboundedImpl reports whether im is a positive, non-specializing trait
// impl whose generic parameters have no trait bounds or where-clauses.
func unboundedImpl(im *Impl) bool {
	it := im.Item
	if it == nil || im.Trait == nil || it.Negative || it.Default || len(it.Generics.Where) > 0 {
		return false
	}
	if im.Trait.Item != nil && hasAttr(im.Trait.Item.Attrs, "marker") {
		return false
	}
	for _, p := range it.Generics.Params {
		if p.Kind == syntax.LifetimeParam {
			continue
		}
		for _, b := range p.Bounds {
			if b.Trait != nil && !b.Maybe {
				return false
			}
		}
	}
	for _, sub := range it.Items {
		if f, ok := sub.(*syntax.FnItem); ok && f.Default {
			return false
		}
	}
	return true
}

// implTys resolves im's self type and trait arguments with each of its
// parameters as a unification variable named tag+param.
func (ck *checker) implTys(im *Impl, tag string) (self *Ty, targs []*Ty, ok bool) {
	env := make(map[string]*Ty, len(im.Params))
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
		return nil, nil, false
	}
	for _, t := range targs {
		if !comparableTy(t, tag, 0) {
			return nil, nil, false
		}
	}
	return self, targs, true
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
