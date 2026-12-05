package interp

import "github.com/TechDufus/go-rust/syntax"

// `as` casts (E0605, E0606, E0604, E0054). A cast converts between
// primitive types (numbers, bool and char to integers, u8 to char,
// fieldless enums to integers, pointers, references to pointers, fn items
// to integers or pointers) or performs a coercion. The checker reports a
// cast only when both types are certainly known and no coercion could
// apply: a struct or String cast to a number, a number to String, a
// reference to a number, bool or char to a float, a non-u8 to char,
// anything but bool to bool.

type castClass uint8

const (
	ccUnknown castClass = iota
	ccInt
	ccFloat
	ccBool
	ccChar
	ccPtr
	ccRef
	ccFn
	ccCEnum // fieldless enum of the user crate
	ccADT   // struct, union, enum with fields, String, Vec, Option, tuples, arrays
)

func (ck *checker) castClassOf(t *Ty) castClass {
	if !t.known() {
		return ccUnknown
	}
	d := t.Def
	switch {
	case isIntDef(d) || d == litIntDef:
		return ccInt
	case isFloatDef(d) || d == litFloatDef:
		return ccFloat
	case d == boolDef:
		return ccBool
	case d == charDef:
		return ccChar
	case d == ptrDef:
		return ccPtr
	case d == refDef:
		return ccRef
	case d == fnItemDef || d == fnPtrDef:
		return ccFn
	case d == stringDef || d == vecDef || d == optionDef || d == resultDef || d == arrayDef:
		return ccADT
	case d == tupleDef:
		if len(t.Args) == 0 {
			return ccUnknown // `()`
		}
		return ccADT
	case (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion) && d.Mod != nil && d.Mod.Crate == ck.in.g.main:
		if d.Kind == TDEnum { // fieldless (or empty) enums cast to integers
			fieldless := true
			for _, v := range d.Variants {
				if len(v.Fields) > 0 {
					fieldless = false
				}
			}
			if fieldless {
				return ccCEnum
			}
		}
		return ccADT
	}
	return ccUnknown
}

// castCheck reports an `as` cast of a value of type from to type to that
// rustc rejects.
func (ck *checker) castCheck(e *syntax.CastExpr, from, to *Ty) {
	f, t := ck.castClassOf(from), ck.castClassOf(to)
	if f == ccUnknown || t == ccUnknown {
		return
	}
	pos := startPos(e.X)
	fn, tn := diagTypeName(from), diagTypeName(to)
	if from.Def == litIntDef {
		fn = "i32" // an unconstrained integer literal falls back to i32
	}
	nonPrimitive := func() {
		ck.errorf(pos, "E0605", "non-primitive cast: `%s` as `%s`", fn, tn)
	}
	invalid := func() {
		ck.errorf(pos, "E0606", "casting `%s` as `%s` is invalid", fn, tn)
	}
	switch {
	case f == ccADT:
		switch t {
		case ccInt, ccFloat, ccBool, ccChar, ccPtr:
			nonPrimitive()
		}
	case t == ccADT:
		switch f {
		case ccInt, ccFloat, ccBool, ccChar:
			nonPrimitive()
		}
	case t == ccBool:
		if f != ccBool && f != ccRef {
			ck.errorf(pos, "E0054", "cannot cast `%s` as `bool`", fn)
		}
	case t == ccChar:
		switch {
		case f == ccInt && from.Def != litIntDef && from.Def != intDefs[U8], f == ccFloat:
			ck.errorf(pos, "E0604", "only `u8` can be cast as `char`, not `%s`", fn)
		}
	case f == ccRef:
		switch t {
		case ccInt, ccFloat:
			invalid()
		}
	case t == ccFloat:
		switch f {
		case ccBool, ccChar, ccCEnum, ccFn:
			invalid()
		}
	}
}
