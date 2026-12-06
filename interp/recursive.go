package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Recursive types of infinite size (E0072): a struct, enum or union that
// contains itself by value, directly or through other types that store their
// contents inline (tuples, arrays, Option, Result, cells and the user's own
// ADTs). Any pointer, reference or heap container breaks the cycle; types the
// checker cannot see through are assumed to.

// inlineStd are std generic types that store their type arguments inline.
var inlineStd = map[string]bool{
	"Option": true, "Result": true, "Cell": true, "RefCell": true, "UnsafeCell": true,
	"ManuallyDrop": true, "MaybeUninit": true, "Mutex": true, "RwLock": true,
	"OnceCell": true, "OnceLock": true, "LazyCell": true, "LazyLock": true,
}

// sizedTy is a written type with the module and generic bindings it is read in.
type sizedTy struct {
	t   syntax.Type
	mod *Module
	env map[string]sizedTy
}

// checkRecursive reports E0072 for the user ADT def at pos when it contains
// itself by value. A cycle through several types is reported once, at the
// first of them checked.
func (ck *checker) checkRecursive(def *TypeDef, pos syntax.Pos) {
	if ck.recursiveDone[def] {
		return
	}
	ck.recursiveSeen, ck.recursiveSteps = map[*TypeDef]bool{}, 0
	env := paramEnv(def, nil)
	for _, ft := range adtFields(def) {
		path := ck.inlineCycle(sizedTy{ft, def.Mod, env}, def, []*TypeDef{def}, 0)
		if path == nil {
			continue
		}
		if ck.recursiveDone == nil {
			ck.recursiveDone = map[*TypeDef]bool{}
		}
		var names []string
		for i, d := range path {
			// A generic type instantiated with the cycle (`W<E>`) only
			// carries it; rustc names the types whose own fields recurse.
			if i > 0 && hasTypeParams(d) {
				continue
			}
			ck.recursiveDone[d] = true
			names = append(names, "`"+d.Name+"`")
		}
		if len(names) == 1 {
			ck.errorf(pos, "E0072", "recursive type %s has infinite size", names[0])
		} else {
			list := strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
			ck.errorf(pos, "E0072", "recursive types %s have infinite size", list)
		}
		return
	}
}

func hasTypeParams(d *TypeDef) bool {
	if g := adtGenerics(d); g != nil {
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam {
				return true
			}
		}
	}
	return false
}

// paramEnv binds d's type parameters to args in order. A parameter without
// an argument is bound to an empty type, so it stays opaque rather than
// resolving to an item of the same name (`struct S<T, S>`).
func paramEnv(d *TypeDef, args []sizedTy) map[string]sizedTy {
	env := map[string]sizedTy{}
	if g := adtGenerics(d); g != nil {
		i := 0
		for _, gp := range g.Params {
			if gp.Kind != syntax.TypeParam {
				continue
			}
			env[gp.Name] = sizedTy{}
			if i < len(args) {
				env[gp.Name] = args[i]
			}
			i++
		}
	}
	return env
}

// adtFields returns the field types of a user struct, enum or union.
func adtFields(def *TypeDef) []syntax.Type {
	var out []syntax.Type
	switch it := def.Item.(type) {
	case *syntax.StructItem:
		for _, f := range it.Fields {
			out = append(out, f.Type)
		}
	case *syntax.EnumItem:
		for _, v := range it.Variants {
			for _, f := range v.Fields {
				out = append(out, f.Type)
			}
		}
	}
	return out
}

// recursiveItem runs checkRecursive for the struct, enum or union item it
// declared as name in the current module.
func (ck *checker) recursiveItem(name string, it syntax.Item, pos syntax.Pos) {
	if d, ok := ck.mod.Types[name].(*TypeDef); ok && d.Item == it {
		ck.checkRecursive(d, pos)
	}
}

// inlineCycle returns the ADTs on a by-value path from st back to target
// (starting with the path so far), or nil.
func (ck *checker) inlineCycle(st sizedTy, target *TypeDef, path []*TypeDef, depth int) []*TypeDef {
	ck.recursiveSteps++
	if st.t == nil || depth > 32 || ck.recursiveSteps > 100_000 {
		return nil
	}
	switch t := st.t.(type) {
	case *syntax.ParenType:
		return ck.inlineCycle(sizedTy{t.Elem, st.mod, st.env}, target, path, depth+1)
	case *syntax.ArrayType:
		return ck.inlineCycle(sizedTy{t.Elem, st.mod, st.env}, target, path, depth+1)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			if p := ck.inlineCycle(sizedTy{e, st.mod, st.env}, target, path, depth+1); p != nil {
				return p
			}
		}
	case *syntax.PathType:
		return ck.inlinePath(t.Path, st, target, path, depth)
	}
	return nil
}

func (ck *checker) inlinePath(p *syntax.Path, st sizedTy, target *TypeDef, path []*TypeDef, depth int) []*TypeDef {
	if p == nil || p.QSelf != nil || len(p.Segments) == 0 {
		return nil
	}
	last := p.Segments[len(p.Segments)-1]
	if len(p.Segments) == 1 && !p.Global && last.Args == nil {
		if last.Name == "Self" && len(path) > 0 {
			cur := path[len(path)-1]
			if cur == target {
				return path
			}
			return nil
		}
		if b, ok := st.env[last.Name]; ok {
			return ck.inlineCycle(b, target, path, depth+1)
		}
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsType, st.mod, nil) })
	var args []sizedTy
	if last.Args != nil && !last.Args.Paren {
		for _, a := range last.Args.Args {
			if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
				args = append(args, sizedTy{a.Type, st.mod, st.env})
			}
		}
	}
	switch d := ent.(type) {
	case *TypeDef:
		if d.Mod != nil && d.Mod.Crate == ck.in.g.std {
			if !inlineStd[d.Name] {
				return nil
			}
			for _, a := range args {
				if p := ck.inlineCycle(a, target, path, depth+1); p != nil {
					return p
				}
			}
			return nil
		}
		if d.Mod == nil || d.Mod.Crate != ck.in.g.main || d.Item == nil {
			return nil
		}
		if d == target {
			return path
		}
		generic := hasTypeParams(d)
		if !generic {
			// Plain graph reachability: a non-generic type is explored once
			// per root (chains like `Foo9(Foo8, Foo8, ..)` stay linear).
			if ck.recursiveSeen[d] {
				return nil
			}
			ck.recursiveSeen[d] = true
		}
		for _, q := range path {
			if q == d {
				return nil // another cycle, reported at its own type
			}
		}
		env := paramEnv(d, args)
		next := append(append([]*TypeDef(nil), path...), d)
		for _, ft := range adtFields(d) {
			if p := ck.inlineCycle(sizedTy{ft, d.Mod, env}, target, next, depth+1); p != nil {
				return p
			}
		}
	case *TypeAlias:
		if d.Item != nil && len(d.Generics) == 0 {
			return ck.inlineCycle(sizedTy{d.Item.Type, d.Mod, nil}, target, path, depth+1)
		}
	}
	return nil
}
