package interp

import "github.com/TechDufus/go-rust/syntax"

// Ambiguous associated types (E0223): a path naming an associated type
// of a concrete type without saying which trait provides it. In a type,
// `S::Ty` or `<S>::Ty` where S is a struct, union or primitive, and
// `Self::Ty` in an inherent impl; in an expression, a path that continues
// past such a type's second segment (`f32::consts::PI`). rustc points at
// the start of the path. Crates enabling a feature are not judged
// (`inherent_associated_types` makes these paths valid).
func (ck *checker) ambiguousAssoc(path *syntax.Path, value bool) {
	if path == nil || path.Global || path.QTrait != nil {
		return
	}
	for _, a := range ck.crateAttrs {
		if a.Inner && a.Path == "feature" {
			return
		}
	}
	segs := path.Segments
	if path.QSelf != nil {
		// `<S>::Ty`: a qualified self type without a trait.
		if value || len(segs) == 0 {
			return
		}
		if t := ck.resolve(path.QSelf); ck.concreteAssocBase(t) {
			ck.errorf(path.Pos, "E0223", "ambiguous associated type")
		}
		return
	}
	if value && len(segs) < 3 || !value && len(segs) != 2 {
		return
	}
	first := segs[0]
	if first.Name == "Self" {
		if !value && ck.implSelf != nil && ck.scopeTrait == nil {
			if st := ck.selfTy; st.known() && st.K == TyDef && ck.concreteAssocBase(st) {
				ck.errorf(path.Pos, "E0223", "ambiguous associated type")
			}
		}
		return
	}
	if ck.isGeneric(first.Name) || ck.hasVar(first.Name) {
		return
	}
	var ent any
	ck.quiet(func() {
		ent = ck.in.resolvePathIn(&syntax.Path{Pos: path.Pos, Segments: segs[:1]}, nsType, ck.mod, nil)
	})
	d, ok := ent.(*TypeDef)
	if !ok || !ck.concreteAssocBase(defTy(d)) {
		return
	}
	if value {
		// `S::new` is a value; only a path going on past it names an
		// associated type. A module of the same name (`std::f32`) wins.
		var m any
		ck.quiet(func() {
			m = ck.in.resolvePathIn(&syntax.Path{Pos: path.Pos, Segments: segs[:1]}, nsValue, ck.mod, nil)
		})
		if _, isMod := m.(*Module); isMod {
			return
		}
	}
	ck.errorf(path.Pos, "E0223", "ambiguous associated type")
}

// concreteAssocBase reports whether t is a type whose associated types
// must be named through a trait: a struct or union (user or std) or a
// primitive scalar.
func (ck *checker) concreteAssocBase(t *Ty) bool {
	if !t.known() || t.K != TyDef {
		return false
	}
	d := t.Def
	switch {
	case isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef:
		return d != litIntDef && d != litFloatDef
	case d.Kind == TDStruct || d.Kind == TDUnion:
		return d.Mod != nil
	case d.Kind == TDNative:
		return nativeDefs[d.Name] == d // String, Vec, HashMap, ...
	}
	return false
}
