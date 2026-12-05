package interp

import (
	"reflect"

	"github.com/TechDufus/go-rust/syntax"
)

// Type parameters that must outlive 'static (E0310). A bare type parameter
// T meets `T: 'static` only through its declared bounds (`T: 'static`, a
// where clause, `T: Any`, a trait with a 'static supertrait) or, inside a
// function body, through bounds the signature implies. Three places need
// it: a written `&'static T` (a field type or a let annotation), an
// explicit call of a function whose parameter is bounded by 'static
// (`assert_static::<T>()`, `TypeId::of::<T>()`), and a `Box::new(v)` with
// `v: T` returned as a `Box<dyn Trait>`, whose object lifetime is 'static.

// staticOK reports whether the type parameter name is known to outlive
// 'static, or whether the checker cannot tell. inBody marks a function
// body, where any 'static in the signature may imply the bound.
func (ck *checker) staticOK(name string, inBody bool) bool {
	if inBody && ck.sigStatic {
		return true
	}
	declared := false
	for _, g := range ck.genericDecls {
		if !isTypeParam(g, name) {
			continue
		}
		declared = true
		for _, b := range paramBounds(g, name) {
			if b.Lifetime == "'static" {
				return true
			}
			if b.Trait == nil {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil || ck.traitImpliesStatic(td) {
				return true
			}
		}
	}
	return !declared
}

// traitImpliesStatic reports whether a bound on td implies 'static: std's
// Any, or a trait (or supertrait) declared with a 'static supertrait bound.
func (ck *checker) traitImpliesStatic(td *TraitDef) bool {
	if td.Name == "Any" && td.Mod != nil && td.Mod.Crate == ck.in.g.std {
		return true
	}
	for _, t := range append([]*TraitDef{td}, ck.in.supertraits(td)...) {
		if t.Item == nil {
			continue
		}
		for _, b := range t.Item.Supertraits {
			if b.Lifetime == "'static" {
				return true
			}
		}
		if t.Name == "Any" && t.Mod != nil && t.Mod.Crate == ck.in.g.std {
			return true
		}
	}
	return false
}

// bareParam returns the name of the type parameter t names (`T`), or "".
func bareParam(t syntax.Type) string {
	for {
		p, ok := t.(*syntax.ParenType)
		if !ok {
			break
		}
		t = p.Elem
	}
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || pt.Path.Global || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
		return ""
	}
	if n := pt.Path.Segments[0].Name; n != "Self" {
		return n
	}
	return ""
}

// typeStart is the position of the first token of a written type.
func typeStart(t syntax.Type) syntax.Pos {
	switch t := t.(type) {
	case *syntax.RefType:
		if t.Pos.Line > 0 {
			return t.Pos
		}
	case *syntax.FnPtrType:
		return t.Pos
	}
	return typePos(t)
}

// staticRefs reports E0310 once for the written type top (a field type or
// a let annotation) when it contains `&'static T` for a type parameter T
// not known to outlive 'static.
func (ck *checker) staticRefs(top syntax.Type, inBody bool) {
	if top == nil {
		return
	}
	culprit := ""
	visitSyntax(top, func(n any) bool {
		if culprit != "" {
			return false
		}
		if rt, ok := n.(*syntax.RefType); ok && rt.Lifetime == "'static" {
			if name := bareParam(rt.Elem); name != "" && !ck.staticOK(name, inBody) {
				culprit = name
			}
		}
		return true
	})
	if culprit != "" {
		if pos := typeStart(top); pos.Line > 0 {
			ck.staticErr(pos, culprit)
		}
	}
}

func (ck *checker) staticErr(pos syntax.Pos, name string) {
	ck.errorf(pos, "E0310", "the parameter type `%s` may not live long enough", name)
}

// typeIDOf reports E0310 for an explicit `TypeId::of::<T>()`.
func (ck *checker) typeIDOf(p *syntax.Path, pos syntax.Pos) {
	n := len(p.Segments)
	if n < 2 || p.Segments[n-1].Name != "of" || p.Segments[n-2].Name != "TypeId" {
		return
	}
	ga := p.Segments[n-1].Args
	if ga == nil || ga.Paren || len(ga.Args) != 1 {
		return
	}
	if name := bareParam(ga.Args[0].Type); name != "" && !ck.staticOK(name, true) {
		ck.staticErr(pos, name)
	}
}

// boxedTail reports E0310 for a function body whose tail is `Box::new(v)`,
// v of a type parameter T not known to outlive 'static, when the declared
// return type is `Box<dyn Trait>` (object lifetime 'static).
func (ck *checker) boxedTail(ret syntax.Type, body *syntax.BlockExpr) {
	if body == nil || len(body.Stmts) == 0 || !staticBoxDyn(ret) {
		return
	}
	es, ok := body.Stmts[len(body.Stmts)-1].(*syntax.ExprStmt)
	if !ok || es.Semi {
		return
	}
	call, ok := unparenExpr(es.Expr).(*syntax.CallExpr)
	if !ok || len(call.Args) != 1 {
		return
	}
	pe, ok := call.Fn.(*syntax.PathExpr)
	if !ok || len(pe.Path.Segments) != 2 || pe.Path.Segments[0].Name != "Box" || pe.Path.Segments[1].Name != "new" {
		return
	}
	at := ck.exprTys[call.Args[0]]
	if at == nil || at.K != TyParam || ck.staticOK(at.Name, true) {
		return
	}
	ck.staticErr(startPos(call), at.Name)
}

// staticBoxDyn reports whether t is `Box<dyn Trait>` whose object lifetime
// is 'static (no lifetime bound, or `+ 'static`).
func staticBoxDyn(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Name != "Box" {
		return false
	}
	ga := pt.Path.Segments[0].Args
	if ga == nil || ga.Paren || len(ga.Args) != 1 {
		return false
	}
	dt, ok := ga.Args[0].Type.(*syntax.DynTraitType)
	if !ok {
		return false
	}
	for _, b := range dt.Bounds {
		if b.Trait == nil && b.Lifetime != "" && b.Lifetime != "'static" {
			return false
		}
	}
	return true
}

// mentionsStatic reports whether syntax node mentions the lifetime 'static
// anywhere (a reference, a bound, a generic argument).
func mentionsStatic(node any) bool {
	found := false
	seen := map[uintptr]bool{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		if found {
			return
		}
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() || seen[v.Pointer()] {
				return
			}
			seen[v.Pointer()] = true
			walk(v.Elem())
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Struct:
			if v.Type().PkgPath() != syntaxPkg || v.Type() == reflect.TypeOf(syntax.Token{}) {
				return
			}
			for i := 0; i < v.NumField(); i++ {
				if v.Type().Field(i).IsExported() {
					walk(v.Field(i))
				}
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		case reflect.String:
			found = v.String() == "'static"
		}
	}
	walk(reflect.ValueOf(node))
	return found
}

// impliesStatic reports whether the signature node may imply a 'static
// bound on a type parameter: it mentions 'static, or names a type of the
// crate whose definition does (`struct Token<T: 'static>`).
func (ck *checker) impliesStatic(node any) bool {
	if mentionsStatic(node) {
		return true
	}
	found := false
	visitSyntax(node, func(n any) bool {
		if found {
			return false
		}
		pt, ok := n.(*syntax.PathType)
		if !ok || pt.Path == nil {
			return true
		}
		var td *TypeDef
		ck.quiet(func() { td, _ = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil).(*TypeDef) })
		if td != nil && td.Item != nil && td.Mod != nil && td.Mod.Crate == ck.in.g.main && mentionsStatic(td.Item) {
			found = true
		}
		return true
	})
	return found
}
