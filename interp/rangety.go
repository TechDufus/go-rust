package interp

import "github.com/TechDufus/go-rust/syntax"

// rangeTy is the type of range expression e with ends of types lo and hi
// (nil when absent or unknown): `a..b` is Range<T>, `a..=b`
// RangeInclusive<T>, `a..` RangeFrom<T>, `..b` RangeTo<T>, `..=b`
// RangeToInclusive<T>, `..` RangeFull. T is the end type, an untyped literal
// end giving way to a typed one; nil when no end is known.
func rangeTy(e *syntax.RangeExpr, lo, hi *Ty) *Ty {
	var name string
	switch {
	case e.Lo == nil && e.Hi == nil:
		if d := rangeDefs["RangeFull"]; d != nil {
			return defTy(d)
		}
		return nil
	case e.Lo == nil && e.Inclusive:
		name = "RangeToInclusive"
	case e.Lo == nil:
		name = "RangeTo"
	case e.Hi == nil:
		name = "RangeFrom"
	case e.Inclusive:
		name = "RangeInclusive"
	default:
		name = "Range"
	}
	elem := lo
	if !elem.known() || (elem.Def == litIntDef || elem.Def == litFloatDef) && hi.known() {
		elem = hi
	}
	d := rangeDefs[name]
	if d == nil || !elem.known() {
		return nil
	}
	return defTy(d, elem)
}
