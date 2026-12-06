package interp

import (
	"reflect"

	"github.com/TechDufus/go-rust/syntax"
)

// macrosBeforeDefinition reports invocations of a user `macro_rules!`
// macro written before every definition of it: a macro_rules macro is in
// scope only after its definition in source order (textual scope).
// Judged only for single-name calls written in the source (not produced by
// an expansion, which resolves where it expands), of names std has no
// macro for and no definition exports (`#[macro_export]` macros are also
// reachable by path).
func (ck *checker) macrosBeforeDefinition(f *syntax.File) {
	type def struct {
		pos      syntax.Pos
		exported bool
	}
	defs := map[string][]def{}
	imported := map[string]bool{} // `use m;` makes a macro path-scoped
	var calls []*syntax.MacroCall
	attrType := reflect.TypeOf([]syntax.Attr(nil))
	visitSyntax(f, func(n any) bool {
		v := reflect.ValueOf(n)
		for v.Kind() == reflect.Pointer {
			v = v.Elem()
		}
		if v.Kind() == reflect.Struct {
			if fv := v.FieldByName("Attrs"); fv.IsValid() && fv.Type() == attrType && !ck.in.cfgAttrs(fv.Interface().([]syntax.Attr)) {
				return false
			}
		}
		switch x := n.(type) {
		case *syntax.MacroRulesItem:
			defs[x.Name] = append(defs[x.Name], def{x.Pos, hasAttr(x.Attrs, "macro_export")})
		case *syntax.MacroCall:
			calls = append(calls, x)
		case *syntax.UseTree:
			switch {
			case x.Glob:
				imported["*"] = true
			case len(x.Children) == 0 && x.Rename != "":
				imported[x.Rename] = true
			case len(x.Children) == 0 && len(x.Path) > 0:
				imported[x.Path[len(x.Path)-1]] = true
			}
		}
		return true
	})
	for _, c := range calls {
		p := c.Path
		if p == nil || p.Global || len(p.Segments) != 1 || p.Segments[0].Mark != 0 || c.Pos.Line == 0 {
			continue
		}
		name := p.Segments[0].Name
		ds := defs[name]
		if imported[name] || imported["*"] {
			continue // reachable by path through an import
		}
		if len(ds) == 0 || ck.in.g.std.Root.Macros[name] != nil {
			continue
		}
		before := false
		for _, d := range ds {
			if d.exported || posBefore(d.pos, c.Pos) {
				before = true
				break
			}
		}
		if !before {
			ck.errorf(c.Pos, "", "cannot find macro `%s` in this scope", name)
		}
	}
}

func posBefore(a, b syntax.Pos) bool {
	return a.Line < b.Line || a.Line == b.Line && a.Col < b.Col
}
