package interp

import "github.com/TechDufus/go-rust/syntax"

// Variance of generic parameters, for region checking (rustc's variance
// inference over the field types of an ADT). A parameter that occurs only
// in covariant positions (directly, behind `&`, `*const`, in tuples, slices,
// arrays, `Box`/`Vec`/... and `PhantomData`) is covariant; behind `&mut`,
// `*mut`, `Cell`-like types it is invariant; in fn pointer arguments
// contravariant. Positions the checker cannot judge (trait objects, other
// std types, projections) make it unknown, which is judged as loosely as
// any variance allows.
type variance uint8

const (
	vBi      variance = iota // the parameter does not occur
	vCo                      // covariant
	vContra                  // contravariant
	vInv                     // invariant
	vUnknown                 // not known
)

// join combines the variances of two occurrences of a parameter.
func (a variance) join(b variance) variance {
	switch {
	case a == vBi:
		return b
	case b == vBi, a == b:
		return a
	case a == vUnknown || b == vUnknown:
		return vUnknown
	}
	return vInv // co and contra, or either invariant
}

// xform is the variance of an occurrence of variance inner inside a
// position of variance outer.
func (outer variance) xform(inner variance) variance {
	switch {
	case inner == vBi || outer == vBi:
		return vBi
	case outer == vUnknown || inner == vUnknown:
		return vUnknown
	case outer == vInv || inner == vInv:
		return vInv
	case outer == vCo:
		return inner
	case inner == vCo:
		return vContra
	}
	return vCo // contra of contra
}

// invariantStd are std types whose type parameters are invariant.
var invariantStd = words("Cell RefCell UnsafeCell OnceCell Mutex RwLock")

// varKey names a generic parameter of a user ADT: its kind and index among
// the parameters of that kind.
type varKey struct {
	d  *TypeDef
	lt bool
	k  int
}

// adtVariance returns the variance of the k-th lifetime (lt) or type
// parameter of user ADT d.
func (rc *regionCk) adtVariance(d *TypeDef, lt bool, k int) variance {
	key := varKey{d, lt, k}
	if v, ok := rc.variances[key]; ok {
		return v
	}
	if rc.variances == nil {
		rc.variances = map[varKey]variance{}
	}
	rc.variances[key] = vUnknown // a recursive mention is not judged
	v := vUnknown
	if g := adtGenerics(d); g != nil {
		name, n := "", 0
		for _, p := range g.Params {
			if (p.Kind == syntax.LifetimeParam) == lt && (lt || p.Kind == syntax.TypeParam) {
				if n == k {
					name = p.Name
				}
				n++
			}
		}
		if name != "" {
			v = vBi
			for _, fs := range adtFieldLists(d) {
				for _, f := range fs {
					v = v.join(rc.varianceIn(d, f.Type, name, lt, 0))
				}
			}
		}
	}
	rc.variances[key] = v
	return v
}

// adtFieldLists returns the field lists of a struct, union or enum item.
func adtFieldLists(d *TypeDef) [][]syntax.Field {
	switch it := d.Item.(type) {
	case *syntax.StructItem:
		return [][]syntax.Field{it.Fields}
	case *syntax.EnumItem:
		var out [][]syntax.Field
		for _, v := range it.Variants {
			out = append(out, v.Fields)
		}
		return out
	}
	return nil
}

// varianceIn is the variance of parameter name (a lifetime when lt) in
// type t, written in the definition of ADT owner.
func (rc *regionCk) varianceIn(owner *TypeDef, t syntax.Type, name string, lt bool, depth int) variance {
	if depth > 12 {
		return vUnknown
	}
	rec := func(t syntax.Type) variance { return rc.varianceIn(owner, t, name, lt, depth+1) }
	switch t := t.(type) {
	case nil:
		return vBi
	case *syntax.ParenType:
		return rec(t.Elem)
	case *syntax.RefType:
		v := vBi
		if lt && t.Lifetime == name {
			v = vCo
		}
		inner := rec(t.Elem)
		if t.Mut {
			inner = vInv.xform(inner)
		}
		return v.join(inner)
	case *syntax.PtrType:
		if t.Mut {
			return vInv.xform(rec(t.Elem))
		}
		return rec(t.Elem)
	case *syntax.TupleType:
		v := vBi
		for _, e := range t.Elems {
			v = v.join(rec(e))
		}
		return v
	case *syntax.SliceType:
		return rec(t.Elem)
	case *syntax.ArrayType:
		return rec(t.Elem)
	case *syntax.FnPtrType:
		v := rec(t.Ret)
		for _, p := range t.Params {
			v = v.join(vContra.xform(rec(p)))
		}
		return v
	case *syntax.PathType:
		return rc.pathVariance(owner, t, name, lt, depth)
	}
	if mentionsGeneric(t, name, lt) {
		return vUnknown
	}
	return vBi
}

func (rc *regionCk) pathVariance(owner *TypeDef, t *syntax.PathType, name string, lt bool, depth int) variance {
	p := t.Path
	if p.QSelf != nil || len(p.Segments) == 0 {
		if mentionsGeneric(t, name, lt) {
			return vUnknown
		}
		return vBi
	}
	last := p.Segments[len(p.Segments)-1]
	if !lt && len(p.Segments) == 1 && last.Name == name && last.Args == nil {
		return vCo
	}
	if !mentionsGeneric(t, name, lt) {
		return vBi
	}
	for _, s := range p.Segments[:len(p.Segments)-1] {
		if s.Args != nil {
			return vUnknown
		}
	}
	if last.Args == nil || last.Args.Paren {
		return vUnknown
	}
	var ent any
	rc.ck.quiet(func() { ent = rc.ck.in.resolvePathIn(p, nsType, owner.Mod, nil) })
	d, _ := ent.(*TypeDef)
	if d == nil {
		return vUnknown
	}
	user := d.Mod != nil && d.Mod.Crate != rc.ck.in.g.std
	v := vBi
	li, ti := 0, 0
	for _, a := range last.Args.Args {
		var pos variance // variance of the argument's position
		switch {
		case a.AssocName != "" || a.Const != nil:
			if mentionsGeneric(t, name, lt) {
				return vUnknown
			}
			continue
		case a.Lifetime != "":
			if !lt || a.Lifetime != name {
				li++
				continue
			}
			if !user {
				return vUnknown
			}
			v = v.join(rc.adtVariance(d, true, li))
			li++
			continue
		case user:
			pos = rc.adtVariance(d, false, ti)
		case d.Name == "PhantomData" || covariantStd(d.Name+"<"):
			pos = vCo
		case invariantStd[d.Name]:
			pos = vInv
		default:
			pos = vUnknown
		}
		ti++
		v = v.join(pos.xform(rc.varianceIn(owner, a.Type, name, lt, depth+1)))
	}
	return v
}

// mentionsParam reports whether type t mentions generic parameter name
// (a lifetime when lt).
func mentionsGeneric(t syntax.Type, name string, lt bool) bool {
	if lt {
		return mentionsLifetime(t, name)
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if p, ok := n.(*syntax.Path); ok && p.QSelf == nil && !p.Global && len(p.Segments) > 0 && p.Segments[0].Name == name {
			found = true
		}
		return true
	})
	return found
}

// unparenType strips parentheses around a type.
func unparenType(t syntax.Type) syntax.Type {
	for {
		p, ok := t.(*syntax.ParenType)
		if !ok {
			return t
		}
		t = p.Elem
	}
}

// plainField returns the type of field name of t when t is a user struct
// without generic parameters (its field types are fixed), else nil.
func (rc *regionCk) plainField(t *rty, name string) *rty {
	if t.ref || t.def == nil || len(t.lts) > 0 || len(t.args) > 0 {
		return nil
	}
	st, ok := t.def.Item.(*syntax.StructItem)
	if !ok || len(st.Generics.Params) > 0 {
		return nil
	}
	for _, f := range st.Fields {
		if f.Name == name {
			sub := &regionCk{ck: rc.ck, anon: map[string]bool{}, fresh: 1 << 20}
			ft := sub.typ(f.Type, nil, 0)
			if sub.bad {
				return nil
			}
			return ft
		}
	}
	return nil
}
