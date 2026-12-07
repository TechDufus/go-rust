package interp

import (
	"reflect"

	"github.com/TechDufus/go-rust/syntax"
)

// unusedParams reports E0392 for the type and lifetime parameters of a
// struct, enum or union that none of its field types mention (const
// parameters may go unused). A parameter mentioned in the bounds of
// another (`A: Trait<Item = B>`, a where clause) is constrained, so used;
// a field mentioning `Self` or containing a macro uses every parameter.
func (ck *checker) unusedParams(g *syntax.Generics, fieldLists [][]syntax.Field) {
	if len(g.Params) == 0 {
		return
	}
	used := map[string]bool{}
	macro := false
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Interface, reflect.Pointer:
			if v.IsNil() {
				return
			}
			if v.CanInterface() {
				if _, ok := v.Interface().(*syntax.MacroType); ok {
					macro = true
					return
				}
				if at, ok := v.Interface().(*syntax.ArrayType); ok {
					// Array length is an anonymous constant; mentions of
					// type/lifetime params or `Self` there do not count as uses.
					walk(reflect.ValueOf(at.Elem))
					return
				}
			}
			walk(v.Elem())
		case reflect.Struct:
			if v.Type() == reflect.TypeOf(syntax.Pos{}) {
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
			used[v.String()] = true
		}
	}
	for _, fs := range fieldLists {
		for _, f := range fs {
			if ck.in.cfgAttrs(f.Attrs) {
				walk(reflect.ValueOf(f.Type))
			}
		}
	}
	if macro || used["Self"] {
		return
	}
	for _, p := range g.Params {
		walk(reflect.ValueOf(p.Bounds))
	}
	for _, w := range g.Where {
		walk(reflect.ValueOf(w.Bounds))
		if pt, ok := w.Type.(*syntax.PathType); !ok || pt.Path == nil || len(pt.Path.Segments) != 1 || pt.Path.QSelf != nil || pt.Path.Segments[0].Args != nil {
			walk(reflect.ValueOf(w.Type)) // a projection or other type, not a bare parameter
		}
	}
	if macro {
		return
	}
	for _, p := range g.Params {
		if used[p.Name] || p.Pos.Line == 0 || p.Name == "'_" {
			continue
		}
		switch p.Kind {
		case syntax.TypeParam:
			ck.errorf(p.Pos, "E0392", "type parameter `%s` is never used", p.Name)
		case syntax.LifetimeParam:
			ck.errorf(p.Pos, "E0392", "lifetime parameter `%s` is never used", p.Name)
		}
	}
}
