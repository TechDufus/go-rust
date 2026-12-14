package syntax

import "reflect"

// FieldOnlyUses reports, for each single-segment name used in body only as
// the base of a field access (`x.f`, `x.0`, also inside macro tokens), the
// fields accessed. Names used any other way (bare, `x.method()`, `&x`) are
// absent. Edition 2021 closures capture such names field by field, so a
// `move` closure that only reads Copy fields does not move the variable.
func FieldOnlyUses(body Expr) map[string][]string {
	fields := map[string][]string{}
	bare := map[string]bool{}
	addField := func(name, f string) {
		for _, g := range fields[name] {
			if g == f {
				return
			}
		}
		fields[name] = append(fields[name], f)
	}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		if !v.IsValid() {
			return
		}
		switch v.Kind() {
		case reflect.Interface, reflect.Pointer:
			if v.IsNil() {
				return
			}
			// Only the syntax tree: annotations the checker attaches to
			// nodes (`MethodCallExpr.DynArgs` holds types, whose
			// definitions point back into the tree) are not walked.
			et := v.Elem().Type()
			if et.Kind() == reflect.Pointer {
				et = et.Elem()
			}
			if et.PkgPath() != syntaxPkg && et.PkgPath() != "" {
				return
			}
			switch n := v.Interface().(type) {
			case *FieldExpr:
				if pe, ok := n.X.(*PathExpr); ok && singleName(pe) != "" {
					addField(singleName(pe), n.Name)
					return
				}
			case *PathExpr:
				if name := singleName(n); name != "" {
					bare[name] = true
				}
				return
			case *MacroCall:
				macroFieldUses(n.Tokens, addField, bare)
				return
			}
			walk(v.Elem())
		case reflect.Struct:
			for i := range v.NumField() {
				if v.Type().Field(i).IsExported() {
					walk(v.Field(i))
				}
			}
		case reflect.Slice:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(body))
	for name := range bare {
		delete(fields, name)
	}
	return fields
}

var syntaxPkg = reflect.TypeOf(PathExpr{}).PkgPath()

func singleName(pe *PathExpr) string {
	if pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 1 || pe.Path.Segments[0].Args != nil {
		return ""
	}
	return pe.Path.Segments[0].Name
}

// macroFieldUses classifies identifiers in macro tokens: `x . f` (not followed
// by `(`, a method call) is a field use, any other identifier a bare use.
func macroFieldUses(toks []Token, addField func(name, f string), bare map[string]bool) {
	for i, t := range toks {
		if t.Kind != Ident {
			continue
		}
		if i > 0 && toks[i-1].Kind == Punct && toks[i-1].Text == "." {
			continue // a field or method name, not a variable
		}
		if i+2 < len(toks) && toks[i+1].Kind == Punct && toks[i+1].Text == "." &&
			(toks[i+2].Kind == Ident || toks[i+2].Kind == Int) &&
			!(i+3 < len(toks) && toks[i+3].Kind == Punct && toks[i+3].Text == "(") {
			addField(t.Text, toks[i+2].Text)
			continue
		}
		bare[t.Text] = true
	}
}
