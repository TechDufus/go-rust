package interp

import "github.com/TechDufus/go-rust/syntax"

// `as` casts (E0605, E0606, E0604, E0054). A cast converts between
// primitive types (numbers, bool and char to integers, u8 to char,
// unit-only enums to integers, pointers, references to pointers, fn items
// to integers or pointers) or performs a coercion. The checker reports a
// cast only when both types are certainly known and no coercion could
// apply.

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
	ccCEnum   // unit-only enum of the user crate
	ccADT     // struct, union, non-unit-only enum, String, Vec, Option, non-unit tuples, arrays
	ccUnit    // `()`
	ccNever   // `!`
	ccClosure // closure expression
	ccParam   // abstract type parameter (`T`, `Self`)
)

func (ck *checker) castClassOf(t *Ty) castClass {
	if t == nil {
		return ccUnknown
	}
	if t.K == TyNever {
		return ccNever
	}
	if t.K == TyParam {
		return ccParam
	}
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
	case d == closureDef:
		return ccClosure
	case d == stringDef || d == vecDef || d == optionDef || d == resultDef || d == arrayDef:
		return ccADT
	case d == tupleDef:
		if len(t.Args) == 0 {
			return ccUnit
		}
		return ccADT
	case (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion) && d.Mod != nil && d.Mod.Crate == ck.in.g.main:
		if d.Kind == TDEnum { // only unit-only enums cast to integers
			unitOnly := true
			if ei, ok := d.Item.(*syntax.EnumItem); ok {
				for _, v := range ei.Variants {
					if v.Kind != syntax.UnitStruct {
						unitOnly = false
						break
					}
				}
			} else {
				for _, v := range d.Variants {
					if len(v.Fields) > 0 {
						unitOnly = false
						break
					}
				}
			}
			if unitOnly {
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
	if f == ccNever {
		return // `!` coerces to any type
	}
	if f == ccUnknown || t == ccUnknown {
		// Still catch `&T as *mut _` where `_` left `to` partially unresolved.
		if f == ccRef && from != nil && !from.Mut {
			if pt, ok := unparenType(e.Type).(*syntax.PtrType); ok && pt.Mut {
				ck.errorf(startPos(e.X), "E0606", "casting `%s` as `*mut _` is invalid", diagTypeName(from))
			}
		}
		return
	}
	if (f == ccRef && t == ccRef) || (f == ccPtr && t == ccPtr) {
		ck.checkDynCoerce(startPos(e.X), from, to)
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
	case t == ccNever:
		nonPrimitive()
	case f == ccUnit:
		if t != ccUnit {
			nonPrimitive()
		}
	case t == ccUnit:
		if f != ccUnit {
			nonPrimitive()
		}
	case t == ccRef:
		if f != ccRef {
			nonPrimitive()
		}
	case t == ccFn:
		switch f {
		case ccInt, ccFloat, ccBool, ccChar, ccPtr, ccRef, ccCEnum, ccADT:
			nonPrimitive()
		case ccClosure:
			if cl, ok := unparenExpr(e.X).(*syntax.ClosureExpr); ok && ck.closureCapturesAny(cl) {
				nonPrimitive()
			}
		case ccFn:
			if ck.fnItemCastMismatch(e, from) {
				nonPrimitive()
			}
		}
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
		case ccPtr:
			if ck.refToPtrInvalid(from, to, e.Type) {
				invalid()
			}
		}
	case t == ccFloat:
		switch f {
		case ccBool, ccChar, ccCEnum, ccFn, ccPtr:
			invalid()
		}
	case t == ccPtr:
		switch f {
		case ccFloat, ccCEnum:
			invalid()
		case ccInt:
			if ck.isWidePtrSyntax(e.Type) {
				ck.errorf(typePos(e.Type), "E0606", "cannot cast `%s` to a pointer that is wide", fn)
			}
		}
	}
}

// isWidePtrSyntax reports whether syntax type t is `*const U` or `*mut U`
// where U is certainly unsized (`[E]`, `str`, `dyn Trait`, or a user struct
// whose last field is unsized).
func (ck *checker) isWidePtrSyntax(t syntax.Type) bool {
	pt, ok := unparenType(t).(*syntax.PtrType)
	if !ok {
		return false
	}
	return ck.isUnsizedTypeSyntax(pt.Elem, 0)
}

func (ck *checker) isUnsizedTypeSyntax(t syntax.Type, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	switch t := unparenType(t).(type) {
	case *syntax.SliceType, *syntax.DynTraitType:
		return true
	case *syntax.PathType:
		if t.Path == nil || t.Path.QSelf != nil || len(t.Path.Segments) == 0 {
			return false
		}
		if len(t.Path.Segments) == 1 && t.Path.Segments[0].Name == "str" && t.Path.Segments[0].Args == nil {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(t.Path, nsType, ck.mod, nil) })
		td, ok := ent.(*TypeDef)
		if !ok || td.Mod == nil || td.Mod.Crate != ck.in.g.main || td.Item == nil {
			return false
		}
		si, ok := td.Item.(*syntax.StructItem)
		if !ok || len(si.Fields) == 0 {
			return false
		}
		return ck.isUnsizedTypeSyntax(si.Fields[len(si.Fields)-1].Type, depth+1)
	}
	return false
}

// refToPtrInvalid reports whether casting `&T` / `&mut T` directly to `*const U`
// / `*mut U` is certainly invalid (E0606).
func (ck *checker) refToPtrInvalid(from, to *Ty, toSyntax syntax.Type) bool {
	if !from.Mut && to.Mut {
		// `&T as *mut U` is never valid (Deref only yields `&`, never `&mut`).
		return true
	}
	elem := from.arg(0)
	target := to.arg(0)
	if elem == nil || target == nil || target.K == TyDyn || target.K == TyParam {
		return false
	}
	if pt, ok := unparenType(toSyntax).(*syntax.PtrType); ok {
		if _, isInfer := unparenType(pt.Elem).(*syntax.InferType); isInfer {
			return false
		}
	}
	if !target.known() {
		return false
	}
	// Collect all valid raw-pointer pointee types reachable from `elem` when
	// `elem` has a completely known deref chain (primitives, str, slices,
	// arrays, and references to them). If anything could implement `Deref`,
	// bail out conservatively.
	var cands []*Ty
	cur := elem
	for depth := 0; depth < 8; depth++ {
		if cur == nil || !cur.known() {
			return false
		}
		cands = append(cands, cur)
		switch {
		case cur.Def == refDef:
			cur = cur.arg(0)
			continue
		case cur.Def == arrayDef:
			ae := cur.arg(0)
			if ae == nil {
				// Empty array `&[]`: element type is unknown, but must be Sized.
				// A concrete unsized struct/slice/str cannot be the element type.
				if pt, ok := unparenType(toSyntax).(*syntax.PtrType); ok && ck.isUnsizedTypeSyntax(pt.Elem, 0) {
					// Could still coerce `[_; 0]` to `[_]` (a slice), NOT to an unsized struct or `str`.
					if _, isSlice := unparenType(pt.Elem).(*syntax.SliceType); !isSlice {
						return true
					}
				}
				return false
			}
			cands = append(cands, defTy(sliceDef, ae), ae)
		case isIntDef(cur.Def) || isFloatDef(cur.Def) || cur.Def == boolDef || cur.Def == charDef ||
			cur.Def == strDef || cur.Def == sliceDef || cur.Def == litIntDef || cur.Def == litFloatDef:
			// No Deref impl; chain ends here.
		default:
			// Could implement Deref (String, Vec, Box, user types).
			return false
		}
		break
	}
	for _, c := range cands {
		if !ck.castPointeeDiffers(c, target, 0) {
			return false
		}
	}
	return true
}

// castPointeeDiffers reports whether two concrete pointee types certainly differ
// (ignoring integer/float literal flexibility).
func (ck *checker) castPointeeDiffers(a, b *Ty, depth int) bool {
	if a == nil || b == nil || depth > 8 || !a.known() || !b.known() {
		return false
	}
	if a.Def == litIntDef && (isIntDef(b.Def) || b.Def == litIntDef) ||
		b.Def == litIntDef && (isIntDef(a.Def) || a.Def == litIntDef) {
		return false
	}
	if a.Def == litFloatDef && (isFloatDef(b.Def) || b.Def == litFloatDef) ||
		b.Def == litFloatDef && (isFloatDef(a.Def) || a.Def == litFloatDef) {
		return false
	}
	if a.Def != b.Def {
		return true
	}
	if a.Def == arrayDef && a.Len >= 0 && b.Len >= 0 && a.Len != b.Len {
		return true
	}
	for i := 0; i < len(a.Args) && i < len(b.Args); i++ {
		if ck.castPointeeDiffers(a.Args[i], b.Args[i], depth+1) {
			return true
		}
	}
	return false
}

// closureCapturesAny reports whether closure `cl` references any local variable
// currently in scope in `ck.vars` (not shadowed by `cl`'s parameters or inner lets).
func (ck *checker) closureCapturesAny(cl *syntax.ClosureExpr) bool {
	locals := map[string]bool{}
	for _, v := range ck.vars {
		locals[v.name] = true
	}
	if len(locals) == 0 {
		return false
	}
	bound := map[string]bool{}
	for _, prm := range cl.Params {
		collectPatNames(prm.Pat, bound)
	}
	found := false
	var scan func(e syntax.Expr, b map[string]bool)
	scan = func(e syntax.Expr, b map[string]bool) {
		if e == nil || found {
			return
		}
		switch x := e.(type) {
		case *syntax.PathExpr:
			if x.Path != nil && x.Path.QSelf == nil && len(x.Path.Segments) == 1 && x.Path.Segments[0].Args == nil {
				n := x.Path.Segments[0].Name
				if locals[n] && !b[n] {
					found = true
				}
			}
		case *syntax.BlockExpr:
			if x == nil {
				return
			}
			sub := map[string]bool{}
			for k := range b {
				sub[k] = true
			}
			for _, st := range x.Stmts {
				switch s := st.(type) {
				case *syntax.LetStmt:
					scan(s.Init, sub)
					if s.Else != nil {
						scan(s.Else, sub)
					}
					collectPatNames(s.Pat, sub)
				case *syntax.ExprStmt:
					scan(s.Expr, sub)
				}
			}
		case *syntax.ClosureExpr:
			sub := map[string]bool{}
			for k := range b {
				sub[k] = true
			}
			for _, prm := range x.Params {
				collectPatNames(prm.Pat, sub)
			}
			scan(x.Body, sub)
		case *syntax.MacroExpr:
			return
		default:
			visitDirectExprs(e, func(child syntax.Expr) { scan(child, b) })
		}
	}
	scan(cl.Body, bound)
	return found
}

// fnItemCastMismatch reports whether casting a user `fn` item to a `fn(...)`
// pointer type certainly fails because of ABI or parameter-count mismatch.
func (ck *checker) fnItemCastMismatch(e *syntax.CastExpr, from *Ty) bool {
	if from.Def != fnItemDef {
		return false
	}
	fp, ok := unparenType(e.Type).(*syntax.FnPtrType)
	if !ok {
		return false
	}
	pe, ok := unparenExpr(e.X).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil {
		return false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd.Item == nil {
		return false
	}
	fnABI := fd.Item.Sig.ABI
	if fnABI == "" {
		fnABI = "Rust"
	}
	ptrABI := fp.ABI
	if ptrABI == "" {
		ptrABI = "Rust"
	}
	if fnABI != ptrABI {
		return true
	}
	if fd.Item.Sig.Variadic || fp.Variadic {
		return false
	}
	nParams := len(fd.Item.Sig.Params)
	if fd.Item.Sig.SelfParam != nil {
		nParams++
	}
	return nParams != len(fp.Params)
}
