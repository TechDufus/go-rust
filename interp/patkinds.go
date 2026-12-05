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
		return false
	}
	name := pathText(path)
	switch {
	case tuple && structVariant:
		ck.errorf(path.Pos, "E0164", "expected tuple struct or tuple variant, found struct variant `%s`", name)
	case tuple && !tupleLike:
		ck.errorf(path.Pos, "E0532", "expected tuple struct or tuple variant, found %s `%s`", desc, name)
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
