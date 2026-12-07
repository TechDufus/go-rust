package interp

import "github.com/TechDufus/go-rust/syntax"

// Patterns naming an item of the wrong kind: a tuple-struct pattern whose
// path is a unit variant, unit struct, constant, static or function
// (E0532), or a struct variant (E0164); a path pattern naming a tuple
// struct or variant, a function or a static (E0532), or a struct variant
// (E0533); an identifier pattern that would shadow a static, a tuple
// struct or a tuple variant (E0530).

// entKind describes a resolved entity as rustc names it in these errors.
func entKind(ent any) (desc string, unitLike, tupleLike, structVariant bool) {
	switch e := ent.(type) {
	case *VariantDef:
		switch e.Kind {
		case syntax.UnitStruct:
			return "unit variant", true, false, false
		case syntax.TupleFields:
			return "tuple variant", false, true, false
		case syntax.NamedFields:
			return "struct variant", false, false, true
		}
	case *TypeDef:
		if e.Kind == TDStruct {
			switch e.SKind {
			case syntax.UnitStruct:
				return "unit struct", true, false, false
			case syntax.TupleFields:
				return "tuple struct", false, true, false
			}
		}
	case *ConstDef:
		if e.Static {
			return "static", false, false, false
		}
		return "constant", true, false, false
	case *FnDef:
		if e.Item != nil && e.Impl == nil && e.Trait == nil {
			return "function", false, false, false
		}
	}
	return "", false, false, false
}

// patKindErr reports a tuple-struct pattern (tuple) or path pattern whose
// path names an item of another kind, and whether it did.
func (ck *checker) patKindErr(path *syntax.Path, ent any, tuple bool) bool {
	if path == nil || path.QSelf != nil || path.Pos.Line == 0 {
		return false
	}
	desc, unitLike, tupleLike, structVariant := entKind(ent)
	if desc == "" {
		return ck.patKindExtra(path, ent, tuple)
	}
	name := pathText(path)
	switch {
	case tuple && structVariant && (len(path.Segments) > 1 || path.Global):
		ck.errorf(path.Pos, "E0164", "expected tuple struct or tuple variant, found struct variant `%s`", name)
	case tuple && !tupleLike:
		if structVariant {
			ck.errorf(path.Pos, "E0532", "cannot find tuple struct or tuple variant `%s` in this scope", name)
		} else {
			ck.errorf(path.Pos, "E0532", "expected tuple struct or tuple variant, found %s `%s`", desc, name)
		}
	case !tuple && structVariant:
		ck.errorf(path.Pos, "E0533", "expected unit struct, unit variant or constant, found struct variant `%s`", name)
	case !tuple && !unitLike:
		ck.errorf(path.Pos, "E0532", "expected unit struct, unit variant or constant, found %s `%s`", desc, name)
	default:
		return false
	}
	return true
}

// shadowErr reports E0530 for a plain identifier pattern whose name is a
// static, a tuple struct or a tuple variant in scope, and whether it did.
func (ck *checker) shadowErr(p *syntax.IdentPat) bool {
	if p.ByRef || p.Mut || p.Sub != nil || p.Mark != 0 || p.Pos.Line == 0 || ck.hasVar(p.Name) {
		return false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.lookupName(ck.mod, p.Name, nsValue) })
	if ir, ok := ent.(*importRef); ok {
		ck.quiet(func() { ent = ck.in.resolveImport(ir, nsValue) })
	}
	var what string
	switch desc, _, _, _ := entKind(ent); desc {
	case "static":
		what = "statics"
	case "tuple struct":
		what = "tuple structs"
	case "tuple variant":
		what = "tuple variants"
	default:
		return false
	}
	src := ck.patSource
	if src == "" {
		src = "match bindings"
	}
	ck.errorf(p.Pos, "E0530", "%s cannot shadow %s", src, what)
	return true
}

// ctorPrivacy reports a tuple struct constructor used, in an expression
// or a pattern, outside the module that can see all of its fields: E0603
// through a path (at its last segment), else E0423 (expression) or E0532
// (pattern) for a bare imported name. It reports whether it did.
func (ck *checker) ctorPrivacy(path *syntax.Path, ent any, pattern bool) bool {
	d, ok := ent.(*TypeDef)
	if !ok || path == nil || path.QSelf != nil || d.Kind != TDStruct || d.SKind != syntax.TupleFields ||
		d.Mod == nil || d.Mod.Crate != ck.in.g.main || !ck.hasInaccessibleField(d, ck.mod) {
		return false
	}
	segs := path.Segments
	switch last := segs[len(segs)-1]; {
	case len(segs) > 1 || path.Global:
		if last.Pos.Line == 0 {
			return false
		}
		ck.errorf(last.Pos, "E0603", "tuple struct constructor `%s` is private", last.Name)
	case path.Pos.Line == 0:
		return false
	case pattern:
		ck.errorf(path.Pos, "E0532", "cannot match against a tuple struct which contains private fields")
	default:
		ck.errorf(path.Pos, "E0423", "cannot initialize a tuple struct which contains private fields")
	}
	return true
}
