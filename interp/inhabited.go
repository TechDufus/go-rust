package interp

import "github.com/TechDufus/go-rust/syntax"

// certainlyInhabited reports whether type t certainly has a value, so an
// empty `match x {}` on it is E0004 ("type `T` is non-empty"). Scalars,
// `()`, references (even to empty types), raw and fn pointers, strings,
// vectors and `Option` always have one; a tuple, array, struct or enum
// variant of the user crate has one when all its fields do. Anything else
// (foreign ADTs, type parameters, `Pin`, `Box`, ...) is not judged.
func (ck *checker) certainlyInhabited(t *Ty, depth int) bool {
	if depth > 8 || !t.known() {
		return false
	}
	d := t.Def
	switch {
	case isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef || d == strDef:
		return true
	case d == refDef || d == ptrDef || d == fnPtrDef || d == stringDef || d == vecDef || d == optionDef || (d.Kind == TDNative && d.Name == "Pin"):
		return true
	case d == tupleDef || d == arrayDef:
		for _, a := range t.Args {
			if !ck.certainlyInhabited(a, depth+1) {
				return false
			}
		}
		return true
	}
	if d.Mod == nil || d.Mod.Crate != ck.in.g.main {
		return false
	}
	fieldsOK := func(fs []FieldDef) bool {
		for i := range fs {
			var ft *Ty
			ck.quiet(func() { ft = ck.fieldTy(d, &fs[i], t.Args) })
			if ft == nil || !ck.certainlyInhabited(ft, depth+1) {
				return false
			}
		}
		return true
	}
	switch d.Kind {
	case TDStruct:
		return fieldsOK(d.Fields)
	case TDEnum:
		for _, v := range d.Variants {
			if fieldsOK(v.Fields) {
				return true
			}
		}
	}
	return false
}

// plainIntArms reports whether every unguarded arm pattern of e matches an
// integer only through unsuffixed literals (and ranges of them), wildcards,
// bindings and alternatives, so nothing in the arms fixes the type of an
// untyped integer scrutinee: it is then i32.
func (ck *checker) plainIntArms(e *syntax.MatchExpr) bool {
	var plain func(p syntax.Pat) bool
	lit := func(x syntax.Expr) bool {
		if u, ok := x.(*syntax.UnaryExpr); ok && u.Op == "-" {
			x = u.X
		}
		l, ok := x.(*syntax.LitExpr)
		return ok && l.Kind == syntax.LitInt && l.Suffix == ""
	}
	plain = func(p syntax.Pat) bool {
		switch q := p.(type) {
		case *syntax.WildPat:
			return true
		case *syntax.IdentPat:
			return ck.in.identIsBinding(q, ck.frame()) && (q.Sub == nil || plain(q.Sub))
		case *syntax.ParenPat:
			return plain(q.Elem)
		case *syntax.OrPat:
			for _, a := range q.Alts {
				if !plain(a) {
					return false
				}
			}
			return true
		case *syntax.LitPat:
			return lit(q.Lit)
		case *syntax.RangePat:
			return (q.Lo == nil || lit(q.Lo)) && (q.Hi == nil || lit(q.Hi))
		}
		return false
	}
	for _, arm := range e.Arms {
		if ck.in.cfgAttrs(arm.Attrs) && arm.Guard == nil && !plain(arm.Pat) {
			return false
		}
	}
	return true
}
