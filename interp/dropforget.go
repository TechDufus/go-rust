package interp

import "github.com/TechDufus/go-rust/syntax"

// dropForgetLint reports the dropping_/forgetting_ copy_types and
// references lints: `std::mem::drop(x)` / `forget(x)` does nothing when x is
// a reference or a value of a Copy type. They are warnings by default and
// errors only under `#![deny(..)]`.
func (ck *checker) dropForgetLint(e *syntax.CallExpr, name string, t *Ty) {
	if !t.known() {
		return
	}
	verb := "dropping"
	if name == "forget" {
		verb = "forgetting"
	}
	switch {
	case t.Def == refDef:
		if ck.lintDenied(verb + "_references") {
			ck.errorf(startPos(e.Fn), "", "calls to `std::mem::%s` with a reference instead of an owned value does nothing", name)
		}
	case ck.certainlyCopy(t, 0):
		if ck.lintDenied(verb + "_copy_types") {
			ck.errorf(startPos(e.Fn), "", "calls to `std::mem::%s` with a value that implements `Copy` does nothing", name)
		}
	}
}

// certainlyCopy reports whether t is certainly Copy: a scalar, the unit
// type, a raw pointer, or a tuple, array, Option or Copy user type of Copy
// types.
func (ck *checker) certainlyCopy(t *Ty, depth int) bool {
	if !t.known() || depth > 8 {
		return false
	}
	d := t.Def
	switch {
	case isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef || d == ptrDef:
		return true
	case d == tupleDef || d == arrayDef || d == optionDef || d.Mod != nil && d.Mod.Crate == ck.in.g.main && ck.userImplements(d, "Copy"):
		for _, a := range t.Args {
			if !ck.certainlyCopy(a, depth+1) {
				return false
			}
		}
		return true
	}
	return false
}
