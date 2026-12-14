package mir

import "strings"

// nicheOptPayload reports whether t is `Option<P>` for a non-null pointer-like
// P (`&T`, `Box<T>`, `fn(..)`): rustc stores such an Option as a bare pointer,
// None being null. MIR's Option is a flag plus payload, so a transmute to or
// from a pointer-sized scalar needs a real conversion.
func nicheOptPayload(t *Type) (*Type, bool) {
	if t == nil || t.Kind != TyOption || t.Elem == nil {
		return nil, false
	}
	p := t.Elem
	if NicheOptionElem(p) && p.Kind != TyStruct {
		return p, true
	}
	return nil, false
}

// NicheOptionElem reports whether Option<p> is stored as p alone, None being
// zero (rustc's layout for a thin non-null pointer: `&T`, `Box<T>`, `Rc<T>`
// / `Arc<T>`, `NonNull<T>`, `fn(..)`; and for `NonZero<intN>`). A pointer
// written as raw (`*mut T`, RawPtr) is not: `Some(null)` is valid for it.
func NicheOptionElem(p *Type) bool {
	if p == nil {
		return false
	}
	switch p.Kind {
	case TyRef, TyBox, TyRc:
		return p.Elem != nil && p.Elem.Kind != TySlice && p.Elem.Kind != TyStr && p.Elem.Kind != TyDynTrait
	case TyPtr:
		// tokio's `Option<NonNull<Header>>` links: its task cell offsets
		// (`get_trailer_offset`) assume the 8-byte layout.
		return !p.RawPtr && !p.FatPtr && p.Elem != nil && p.Elem.Kind != TySlice && p.Elem.Kind != TyStr && p.Elem.Kind != TyDynTrait
	case TyFnPtr:
		return true
	case TyStruct:
		return NonZeroBits(p) > 0
	}
	return false
}

// NonZeroBits is the integer width of std's `NonZero<intN>` (the prelude's
// `struct NonZero<T>(T)`), 0 for any other type (or a 128-bit one, whose
// niche Option is not modelled).
func NonZeroBits(p *Type) int {
	if p == nil || p.Kind != TyStruct {
		return 0
	}
	suffix, ok := strings.CutPrefix(p.Name, "gr_ty_std__NonZero__")
	if !ok {
		return 0
	}
	switch suffix {
	case "u8", "i8":
		return 8
	case "u16", "i16":
		return 16
	case "u32", "i32":
		return 32
	case "u64", "i64", "usize", "isize":
		return 64
	}
	return 0
}

// thinWord reports whether t is a pointer-sized scalar or thin raw pointer.
func thinWord(t *Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case TyUsize, TyIsize, TyU64, TyI64:
		return true
	case TyPtr:
		return t.Elem != nil && t.Elem.Kind != TySlice && t.Elem.Kind != TyStr && t.Elem.Kind != TyDynTrait
	}
	return false
}

// transmuteNiche lowers `transmute::<word, Option<&T>>` and the reverse.
func (fb *fnBuilder) transmuteNiche(v Operand, toTy *Type) (Operand, bool) {
	vt := v.Type()
	if p, ok := nicheOptPayload(toTy); ok && thinWord(vt) {
		pv := fb.newTemp(p)
		fb.emitAssign(pv, Rvalue{Kind: RvCast, Left: v, CastTy: p, Type: p})
		isNull := fb.newTemp(BoolTy)
		fb.emitAssign(isNull, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_is_null", Elems: []Operand{{Kind: OpCopy, Place: pv}}, Type: BoolTy})
		res := fb.newTemp(toTy)
		nullBB, someBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: isNull}, Targets: []SwitchTarget{{Value: 1, Target: nullBB}}, Otherwise: someBB})
		fb.cur = nullBB
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: toTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = someBB
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: pv}}, Type: toTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = joinBB
		return Operand{Kind: OpCopy, Place: res}, true
	}
	if p, ok := nicheOptPayload(vt); ok && thinWord(toTy) {
		zero := fb.newTemp(p)
		fb.emitAssign(zero, Rvalue{Kind: RvCast, Left: fb.intOp(0, UsizeTy), CastTy: p, Type: p})
		got := fb.newTemp(p)
		fb.emitAssign(got, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_unwrap_or", Elems: []Operand{v, {Kind: OpCopy, Place: zero}}, Type: p})
		out := fb.newTemp(toTy)
		fb.emitAssign(out, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: got}, CastTy: toTy, Type: toTy})
		return Operand{Kind: OpCopy, Place: out}, true
	}
	return Operand{}, false
}
