package mir

import (
	"fmt"
	"strings"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// typeIDKey is the string TypeId hashes: the monomorphized type's mangled
// name plus what the mangling erases but rustc's TypeId keeps: the identity
// of a closure's own type and the lifetime structure of higher-ranked fn /
// trait-object types.
func typeIDKey(t *Type) string {
	var extra strings.Builder
	collectTypeIDExtra(t, &extra, 0)
	if extra.Len() == 0 {
		return t.Mangle()
	}
	return t.Mangle() + "|" + extra.String()
}

func collectTypeIDExtra(t *Type, sb *strings.Builder, depth int) {
	if t == nil || depth > 16 {
		return
	}
	if t.ClosureID != 0 {
		fmt.Fprintf(sb, "c%d;", t.ClosureID)
	}
	if t.LtSig != "" {
		sb.WriteString(t.LtSig)
		sb.WriteByte(';')
	}
	for _, c := range []*Type{t.Elem, t.Key, t.Val, t.Ok, t.Err, t.Ret} {
		collectTypeIDExtra(c, sb, depth+1)
	}
	for _, c := range t.Elems {
		collectTypeIDExtra(c, sb, depth+1)
	}
}

// closureIDKey is non-empty when t is (or holds) a closure's own type.
func closureIDKey(t *Type) string {
	var sb strings.Builder
	collectTypeIDExtra(t, &sb, 0)
	return sb.String()
}

// paramBoundedByAny reports whether generic parameter gp of g has an `Any`
// bound (inline or in a where clause): its instances are told apart per
// closure, as the type's TypeId is observable.
func paramBoundedByAny(g *syntax.Generics, gp syntax.GenericParam) bool {
	isAny := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Any" {
				return true
			}
		}
		return false
	}
	if isAny(gp.Bounds) {
		return true
	}
	for _, w := range g.Where {
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == gp.Name && isAny(w.Bounds) {
			return true
		}
	}
	return false
}

// typeMentionsLifetime reports whether a fn-pointer or trait-object type
// is written with an explicit lifetime or `for<..>` binder somewhere.
func typeMentionsLifetime(t syntax.Type) bool {
	switch x := t.(type) {
	case nil:
		return false
	case *syntax.ParenType:
		return typeMentionsLifetime(x.Elem)
	case *syntax.RefType:
		return x.Lifetime != "" && x.Lifetime != "'_" || typeMentionsLifetime(x.Elem)
	case *syntax.PtrType:
		return typeMentionsLifetime(x.Elem)
	case *syntax.SliceType:
		return typeMentionsLifetime(x.Elem)
	case *syntax.ArrayType:
		return typeMentionsLifetime(x.Elem)
	case *syntax.TupleType:
		for _, e := range x.Elems {
			if typeMentionsLifetime(e) {
				return true
			}
		}
	case *syntax.FnPtrType:
		if len(x.ForLifetimes) > 0 || typeMentionsLifetime(x.Ret) {
			return true
		}
		for _, p := range x.Params {
			if typeMentionsLifetime(p) {
				return true
			}
		}
	case *syntax.DynTraitType:
		for _, b := range x.Bounds {
			if len(b.ForLifetimes) > 0 || (b.Lifetime != "" && b.Lifetime != "'_") || pathMentionsLifetime(b.Trait) {
				return true
			}
		}
	case *syntax.PathType:
		return pathMentionsLifetime(x.Path)
	}
	return false
}

func pathMentionsLifetime(p *syntax.Path) bool {
	if p == nil {
		return false
	}
	for _, seg := range p.Segments {
		if seg.Args == nil {
			continue
		}
		for _, a := range seg.Args.Args {
			if (a.Lifetime != "" && a.Lifetime != "'_") || typeMentionsLifetime(a.Type) {
				return true
			}
		}
		for _, in := range seg.Args.Inputs {
			if typeMentionsLifetime(in) {
				return true
			}
		}
		if typeMentionsLifetime(seg.Args.Output) {
			return true
		}
	}
	return false
}

// resolveType converts a syntax.Type to a concrete monomorphized mir.Type.
// A fn-pointer or trait-object type written with explicit lifetimes also
// records their structure (LtSig) for TypeId.
func (l *lowerer) resolveType(t syntax.Type, mod *interp.Module, selfTy *Type, tyArgs map[string]*Type) *Type {
	r := l.resolveTypeInner(t, mod, selfTy, tyArgs)
	if r == nil || (r.Kind != TyFnPtr && r.Kind != TyDynTrait) {
		return r
	}
	switch t.(type) {
	case *syntax.FnPtrType, *syntax.DynTraitType:
		if typeMentionsLifetime(t) {
			if sig := l.cp.TypeIDLtSig(t, mod); sig != "" {
				cp := *r
				cp.LtSig = sig
				return &cp
			}
		}
	}
	return r
}
