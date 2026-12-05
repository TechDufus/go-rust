package interp

import (
	"regexp"

	"github.com/TechDufus/go-rust/syntax"
)

// stdMissingMethod reports whether a std receiver type (Vec, String, str,
// slice, array, Option, Result, a primitive) certainly has no method name:
// neither the runtime nor the Rust-source std provides it (also through
// Vec -> [T], String -> str, [T; N] -> [T]), no blanket impl does, it is
// not universal, and no impl or implemented trait of the user crate has a
// method of that name.
func (ck *checker) stdMissingMethod(d *TypeDef, name string) bool {
	in := ck.in
	if in.g.userMethods[name] || universalTable[name] != nil || universalExtra[name] != nil {
		return false
	}
	var chain []*TypeDef
	switch {
	case d == vecDef || d == arrayDef:
		chain = []*TypeDef{d, sliceDef}
	case d == stringDef:
		chain = []*TypeDef{d, strDef}
	case d == sliceDef || d == strDef || d == optionDef || d == resultDef || d == boolDef || d == charDef ||
		isIntDef(d) && d != litIntDef || isFloatDef(d) && d != litFloatDef:
		chain = []*TypeDef{d}
	default:
		return false
	}
	for _, c := range chain {
		found := true
		ck.quiet(func() {
			found = in.staticMethodOf(c, name) != nil || in.dynamicMethod(c, name, Value{}) != nil
		})
		if found {
			return false
		}
	}
	return true
}

// Sizedness (E0277, "the size for values of type `T` cannot be known at
// compilation time"): a dynamically sized type (`str`, `[T]`, `dyn Trait`)
// written where a value of known size is required. Only written types the
// checker resolves with certainty are judged; generic parameters (which may
// be ?Sized) and projections are never reported.

// unsizedTy returns the dynamically sized type t certainly denotes, or nil.
func (ck *checker) unsizedTy(t syntax.Type) *Ty {
	for {
		p, ok := t.(*syntax.ParenType)
		if !ok {
			break
		}
		t = p.Elem
	}
	switch t := t.(type) {
	case nil, *syntax.InferType, *syntax.ImplTraitType, *syntax.MacroType:
		return nil
	case *syntax.PathType:
		// `Self` may be bounded `where Self: Sized`.
		if s := t.Path.Segments; len(s) > 0 && s[0].Name == "Self" {
			return nil
		}
	}
	r := ck.resolve(t)
	if r == nil {
		return nil
	}
	if r.K == TyDyn || r.known() && (r.Def == strDef || r.Def == sliceDef) {
		return r
	}
	return nil
}

// requireSized reports t when it is certainly dynamically sized, in a
// position that holds a value of it (parameter, field, local, ...).
func (ck *checker) requireSized(t syntax.Type, pos syntax.Pos) {
	if u := ck.unsizedTy(t); u != nil {
		ck.unsizedErr(u, t, pos)
	}
}

func (ck *checker) unsizedErr(u *Ty, t syntax.Type, pos syntax.Pos) {
	if p := typePos(t); p.Line != 0 {
		pos = p
	}
	ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(u))
}

// diagTypeName renders a type for a compile error as rustc does: without
// module paths (`Vec<String>`, `Rock`, `dyn Shape`).
func diagTypeName(t *Ty) string {
	return modulePath.ReplaceAllString(rustTypeName(t), "")
}

var modulePath = regexp.MustCompile(`\b[a-z_][a-z0-9_]*::`)

// typePos is the position of the first path in a written type, if any.
func typePos(t syntax.Type) syntax.Pos {
	switch t := t.(type) {
	case *syntax.PathType:
		return t.Path.Pos
	case *syntax.ParenType:
		return typePos(t.Elem)
	case *syntax.SliceType:
		return typePos(t.Elem)
	case *syntax.ArrayType:
		return typePos(t.Elem)
	case *syntax.RefType:
		return typePos(t.Elem)
	case *syntax.DynTraitType:
		if len(t.Bounds) > 0 && t.Bounds[0].Trait != nil {
			return t.Bounds[0].Trait.Pos
		}
	}
	return syntax.Pos{}
}

// sizedElems checks the element positions of a written type that require
// Sized: array and slice elements, tuple elements but the last, and the
// type arguments of std containers and of user ADT parameters not
// declared ?Sized. pos is used when the type carries no position.
func (ck *checker) sizedElems(t syntax.Type, pos syntax.Pos) {
	if ck.noWF {
		return // rustc does not check the bodies of type aliases
	}
	switch t := t.(type) {
	case *syntax.SliceType:
		ck.requireSized(t.Elem, pos)
	case *syntax.ArrayType:
		ck.requireSized(t.Elem, pos)
	case *syntax.TupleType:
		for i := 0; i+1 < len(t.Elems); i++ {
			ck.requireSized(t.Elems[i], pos)
		}
	case *syntax.PathType:
		p := t.Path
		if p.QSelf != nil || len(p.Segments) == 0 {
			return
		}
		args := p.Segments[len(p.Segments)-1].Args
		if args == nil || args.Paren {
			return
		}
		r := ck.resolve(t)
		if !r.known() {
			return
		}
		i := 0
		for _, a := range args.Args {
			if a.Type == nil || a.AssocName != "" {
				continue
			}
			if ck.paramNeedsSized(r.Def, i) {
				ck.requireSized(a.Type, p.Pos)
			}
			i++
		}
	}
}

// sizedContainers are std types whose type parameters are all Sized.
var sizedContainers = map[string]bool{
	"VecDeque": true, "HashMap": true, "HashSet": true, "BTreeMap": true,
	"BTreeSet": true, "BinaryHeap": true, "LinkedList": true,
}

// paramNeedsSized reports whether the i-th type parameter of d certainly
// requires a Sized argument.
func (ck *checker) paramNeedsSized(d *TypeDef, i int) bool {
	switch {
	case d == vecDef || d == optionDef || d == resultDef:
		return true
	case d.Kind == TDNative:
		return sizedContainers[d.Name]
	case d.Mod == nil || d.Mod.Crate != ck.in.g.main:
		return false
	}
	var g *syntax.Generics
	switch it := d.Item.(type) {
	case *syntax.StructItem:
		g = &it.Generics
	case *syntax.EnumItem:
		g = &it.Generics
	default:
		return false
	}
	n := 0
	for _, p := range g.Params {
		switch p.Kind {
		case syntax.LifetimeParam:
			continue
		case syntax.ConstParam:
			if n == i {
				return false
			}
			n++
			continue
		}
		if n == i {
			return !maybeSized(g, p)
		}
		n++
	}
	return false
}

// maybeSized reports whether type parameter p is declared ?Sized.
func maybeSized(g *syntax.Generics, p syntax.GenericParam) bool {
	for _, b := range p.Bounds {
		if b.Maybe {
			return true
		}
	}
	for _, w := range g.Where {
		pt, ok := w.Type.(*syntax.PathType)
		if !ok || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Name != p.Name {
			continue
		}
		for _, b := range w.Bounds {
			if b.Maybe {
				return true
			}
		}
	}
	return false
}
