package interp

import "github.com/TechDufus/go-rust/syntax"

// Std methods whose element type needs a derivable comparison trait
// (E0277, E0599): `v.sort()` needs `T: Ord`, `v.contains(&x)` `T:
// PartialEq`, `v.iter().max()` `Item: Ord`, and `v.dedup()` exists only
// when `T: PartialEq` (E0599). rustc reports them at the method name.

// sliceElemTraits maps methods of Vec, slices and arrays to the trait their
// element type needs.
var sliceElemTraits = map[string]string{
	"sort": "Ord", "sort_unstable": "Ord", "binary_search": "Ord",
	"contains": "PartialEq", "dedup": "PartialEq", "starts_with": "PartialEq",
	"ends_with": "PartialEq",
}

// iterItemTraits maps iterator methods to the trait their item type needs.
var iterItemTraits = map[string]string{"max": "Ord", "min": "Ord"}

// elemBounds checks method call e on a receiver of type recv.
func (ck *checker) elemBounds(e *syntax.MethodCallExpr, recv *Ty) {
	if ck.in.g.userMethods[e.Method] {
		return
	}
	if e.Method == "clone" && len(e.Args) == 0 && ck.cloneBoundsUnmet(recv) {
		ck.errorf(e.Pos, "E0599", "the method `clone` exists for %s `%s`, but its trait bounds were not satisfied", kindWord(recv.Def), diagTypeName(recv))
		return
	}
	rb := derefBase(recv)
	if !rb.known() {
		return
	}
	var tr string
	var elem *Ty
	switch {
	case rb.Def == vecDef || rb.Def == sliceDef || rb.Def == arrayDef:
		tr, elem = sliceElemTraits[e.Method], rb.arg(0)
	case rb.Def == iterDef && len(e.Args) == 0:
		tr, elem = iterItemTraits[e.Method], rb.arg(0)
	}
	if tr == "" || !ck.cmpLacks(elem, tr) {
		return
	}
	switch {
	case e.Method == "dedup":
		ck.errorf(e.Pos, "E0599", "the method `dedup` exists for struct `%s`, but its trait bounds were not satisfied", diagTypeName(rb))
	case tr == "PartialEq":
		ck.errorf(e.Pos, "E0277", "can't compare `%s` with `%s`", diagTypeName(elem), diagTypeName(elem))
	default:
		ck.errorf(e.Pos, "E0277", "the trait bound `%s: %s` is not satisfied", diagTypeName(elem), tr)
	}
}

// cloneBoundsUnmet reports whether recv (not a reference: autoref would
// then clone the reference) is a std container whose contents certainly
// are not Clone, or a Box of a trait object (`dyn Trait` is never Clone).
// rustc picks `Clone::clone` for the container and reports its unmet bound.
func (ck *checker) cloneBoundsUnmet(recv *Ty) bool {
	if !recv.known() {
		return false
	}
	switch d := recv.Def; {
	case d == boxDef:
		if a := recv.arg(0); a != nil && a.K == TyDyn {
			return true
		}
	case d == vecDef || d == optionDef || d == resultDef || d == arrayDef || d == tupleDef && len(recv.Args) > 0:
	default:
		return false
	}
	return ck.fieldLacks(recv, "Clone")
}

// cmpLacks is fieldLacks for comparison traits, which a shared reference
// has exactly when its referent does.
func (ck *checker) cmpLacks(t *Ty, tr string) bool {
	for range 8 {
		if !t.known() || t.Def != refDef || t.Mut {
			break
		}
		t = t.arg(0)
	}
	return ck.fieldLacks(t, tr)
}

// radixTraits names the format traits of the radix and exponent specs.
var radixTraits = map[string]string{
	"x": "LowerHex", "X": "UpperHex", "o": "Octal", "b": "Binary", "e": "LowerExp", "E": "UpperExp",
}

// radixLacks returns the type (behind references) that certainly does not
// implement the format trait of spec, or nil: radix traits are implemented
// for integers only, the exponent traits for integers and floats; strings,
// bools and chars implement neither.
func radixLacks(t *Ty, spec string) *Ty {
	for range 8 {
		if !t.known() || t.Def != refDef {
			break
		}
		t = t.arg(0)
	}
	if !t.known() {
		return nil
	}
	d := t.Def
	switch {
	case isIntDef(d) || d == litIntDef:
		return nil
	case isFloatDef(d) || d == litFloatDef:
		if spec == "e" || spec == "E" {
			return nil
		}
		return t
	case d == strDef || d == stringDef || d == boolDef || d == charDef:
		return t
	}
	return nil
}
