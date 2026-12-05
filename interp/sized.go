package interp

import (
	"regexp"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// stdMissingMethod reports whether a std receiver type (Vec, String, str,
// slice, array, Option, Result, a primitive) certainly has no method name:
// Rust's std does not provide it (realStdMethods, generated from rustdoc;
// a real std method gorust lacks is left to fail at run time, if reached),
// neither does gorust's runtime (also through Vec -> [T], String -> str,
// [T; N] -> [T]) or a blanket impl, it is not universal, and no impl or
// implemented trait of the user crate has a method of that name.
func (ck *checker) stdMissingMethod(d *TypeDef, name string) bool {
	in := ck.in
	if in.g.userMethods[name] || universalTable[name] != nil || universalExtra[name] != nil {
		return false
	}
	// An untyped literal misses a method no type it may become has.
	switch d {
	case litIntDef:
		for _, c := range intDefs {
			if c != nil && c != litIntDef && !ck.stdMissingMethod(c, name) {
				return false
			}
		}
		return true
	case litFloatDef:
		return false // rustc reports E0689 (ambiguous numeric type) there
	}
	key := stdMethodKey(d)
	if key == "" || realStdMethods[key][name] {
		return false
	}
	chain := []*TypeDef{d}
	switch d {
	case vecDef, arrayDef:
		chain = append(chain, sliceDef)
	case stringDef:
		chain = append(chain, strDef)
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

// stdMethodKey is d's key in realStdMethods, or "" for types not covered.
func stdMethodKey(d *TypeDef) string {
	switch d {
	case vecDef:
		return "Vec"
	case stringDef:
		return "String"
	case strDef:
		return "str"
	case sliceDef:
		return "slice"
	case arrayDef:
		return "array"
	case optionDef:
		return "Option"
	case resultDef:
		return "Result"
	case boolDef:
		return "bool"
	case charDef:
		return "char"
	case f32Def:
		return "f32"
	case f64Def:
		return "f64"
	}
	if isIntDef(d) && d != litIntDef {
		if _, ok := realStdMethods[d.Name]; ok {
			return d.Name
		}
	}
	return ""
}

// words builds a set from space-separated names.
func words(s string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(s) {
		set[w] = true
	}
	return set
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

// requireSizedValue is requireSized for a function parameter or let
// annotation, which also must not be a type parameter declared ?Sized.
func (ck *checker) requireSizedValue(t syntax.Type, pos syntax.Pos) {
	if name := bareParam(t); name != "" && ck.maybeUnsizedParam(name) {
		ck.unsizedErr(&Ty{K: TyParam, Name: name}, t, pos)
		return
	}
	ck.requireSized(t, pos)
}

func (ck *checker) unsizedErr(u *Ty, t syntax.Type, pos syntax.Pos) {
	if p := typePos(t); p.Line != 0 {
		pos = p
	}
	ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(u))
}

// maybeUnsizedParam reports whether the type parameter name in scope is
// declared ?Sized (inline or in a where clause).
func (ck *checker) maybeUnsizedParam(name string) bool {
	for _, g := range ck.genericDecls {
		if !isTypeParam(g, name) {
			continue
		}
		for _, b := range paramBounds(g, name) {
			if b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
				return true
			}
		}
	}
	return false
}

// sizedTurbofish reports E0277 for an explicit generic argument naming a
// ?Sized type parameter where the callee's parameter is implicitly Sized:
// own lists the callee's type parameters, maybe those declared ?Sized.
func (ck *checker) sizedTurbofish(ga *syntax.GenericArgs, own []string, maybe map[string]bool) {
	if ga == nil || ga.Paren {
		return
	}
	k := 0
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
			continue
		}
		if k >= len(own) {
			return
		}
		if name := bareParam(a.Type); name != "" && !maybe[own[k]] && ck.maybeUnsizedParam(name) {
			ck.unsizedErr(&Ty{K: TyParam, Name: name}, a.Type, typePos(a.Type))
		}
		k++
	}
}

// callSized checks the explicit generic arguments of a called function
// path against the Sized bounds of its type parameters (std's size_of and
// align_of require Sized).
func (ck *checker) callSized(p *syntax.Path) {
	if p == nil || p.QSelf != nil || len(p.Segments) == 0 {
		return
	}
	last := p.Segments[len(p.Segments)-1]
	if last.Args == nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsValue, ck.mod, nil) })
	if fd, ok := ent.(*FnDef); ok {
		if fd.Item == nil || fd.Impl != nil || fd.Trait != nil {
			return
		}
		g := &fd.Item.Sig.Generics
		own := typeParamNames(g)
		maybe := map[string]bool{}
		for _, n := range own {
			for _, b := range paramBounds(g, n) {
				if b.Maybe {
					maybe[n] = true
				}
			}
		}
		ck.sizedTurbofish(last.Args, own, maybe)
		return
	}
	if ent != nil && (last.Name == "size_of" || last.Name == "align_of") {
		ck.sizedTurbofish(last.Args, []string{"T"}, nil)
	}
}

// diagTypeName renders a type for a compile error as rustc does: without
// module paths (`Vec<String>`, `Rock`, `dyn Shape`).
func diagTypeName(t *Ty) string {
	return modulePath.ReplaceAllString(rustTypeName(t), "")
}

var modulePath = regexp.MustCompile(`\b[a-z_][a-z0-9_]*::`)

// typePos is the position of the first token of a written type (zero when
// it carries none), where rustc's span of the type starts.
func typePos(t syntax.Type) syntax.Pos {
	switch t := t.(type) {
	case *syntax.PathType:
		return t.Path.Pos
	case *syntax.ParenType:
		return t.Pos
	case *syntax.SliceType:
		return t.Pos
	case *syntax.ArrayType:
		return t.Pos
	case *syntax.RefType:
		return t.Pos
	case *syntax.PtrType:
		return t.Pos
	case *syntax.TupleType:
		return t.Pos
	case *syntax.NeverType:
		return t.Pos
	case *syntax.InferType:
		return t.Pos
	case *syntax.ImplTraitType:
		return t.Pos
	case *syntax.DynTraitType:
		return t.Pos
	case *syntax.FnPtrType:
		return t.Pos
	}
	return syntax.Pos{}
}

// sizedElems checks the element positions of a written type that require
// Sized: array and slice elements, tuple elements but the last, and the
// type arguments of std containers and of user ADT parameters not
// declared ?Sized. Errors are reported at the start of t, as rustc does
// (pos when t carries no position).
func (ck *checker) sizedElems(t syntax.Type, pos syntax.Pos) {
	if ck.noWF {
		return // rustc does not check the bodies of type aliases
	}
	if p := typePos(t); p.Line != 0 {
		pos = p
	}
	elem := func(e syntax.Type) {
		if u := ck.unsizedTy(e); u != nil {
			ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(u))
		}
	}
	switch t := t.(type) {
	case *syntax.SliceType:
		elem(t.Elem)
	case *syntax.ArrayType:
		elem(t.Elem)
	case *syntax.TupleType:
		for i := 0; i+1 < len(t.Elems); i++ {
			elem(t.Elems[i])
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
				if u := ck.maybeUnsizedArg(a.Type); u != nil {
					ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", u.Name)
				} else {
					elem(a.Type)
				}
			}
			i++
		}
	}
}

// implSized checks an impl of a user trait for dynamically sized types
// where the trait requires Sized: a type argument for a trait parameter
// not declared ?Sized (reported at the trait path), and a self type when
// the trait has Sized as a supertrait (reported at the self type).
func (ck *checker) implSized(it *syntax.ImplItem) {
	if it.Trait == nil || it.Negative {
		return
	}
	var tr *TraitDef
	ck.quiet(func() { tr, _ = ck.in.resolvePathIn(it.Trait, nsType, ck.mod, nil).(*TraitDef) })
	if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main || tr.Item == nil {
		return
	}
	if args := it.Trait.Segments[len(it.Trait.Segments)-1].Args; args != nil && !args.Paren {
		var params []string
		for _, p := range tr.Item.Generics.Params {
			if p.Kind == syntax.TypeParam {
				params = append(params, p.Name)
			}
		}
		i := 0
		for _, a := range args.Args {
			if a.Type == nil || a.AssocName != "" {
				continue
			}
			if i < len(params) && !declaredMaybeSized(&tr.Item.Generics, params[i]) {
				if u := ck.unsizedTy(a.Type); u != nil {
					ck.errorf(it.Trait.Pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(u))
				}
			}
			i++
		}
	}
	if sized := ck.stdTrait("marker", "Sized"); sized != nil && ck.inherits(tr, sized) {
		if u := ck.unsizedTy(it.SelfTy); u != nil {
			pos := typePos(it.SelfTy)
			if st, ok := it.SelfTy.(*syntax.SliceType); ok {
				pos = st.Pos // rustc points at the `[`
			}
			ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(u))
		}
	}
}

// declaredMaybeSized reports whether type parameter name of g is declared
// ?Sized (inline or in a where clause).
func declaredMaybeSized(g *syntax.Generics, name string) bool {
	for _, b := range paramBounds(g, name) {
		if b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
			return true
		}
	}
	return false
}

// maybeUnsizedArg returns the type parameter t names when it may be
// unsized: one declared ?Sized, or `Self` inside a trait definition that
// does not imply Sized (through a supertrait or `where Self: Sized`).
func (ck *checker) maybeUnsizedArg(t syntax.Type) *Ty {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path.QSelf != nil || pt.Path.Global || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
		return nil
	}
	switch name := pt.Path.Segments[0].Name; {
	case name == "Self":
		if ck.scopeTrait == nil || ck.selfTy == nil || ck.selfTy.K != TyParam || ck.implSelf != nil {
			return nil
		}
		if sized := ck.stdTrait("marker", "Sized"); sized == nil || ck.paramMayHave("Self", sized) {
			return nil
		}
		return &Ty{K: TyParam, Name: name}
	case ck.maybeUnsizedParam(name):
		return &Ty{K: TyParam, Name: name}
	}
	return nil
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
