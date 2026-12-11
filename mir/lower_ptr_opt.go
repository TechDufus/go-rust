package mir

// lowerRawPtrAsRef lowers `p.as_ref()` / `p.as_mut()` on a raw pointer
// written as one (`*const T` / `*mut T`): `Option<&T>`, `None` when null.
// (NonNull's methods return the reference itself and are not RawPtr.)
func (fb *fnBuilder) lowerRawPtrAsRef(base Place, mut bool) Operand {
	bty := base.Type
	rt := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: bty.Elem, Mut: mut}}
	isNull := fb.newTemp(BoolTy)
	fb.emitAssign(isNull, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_is_null", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: BoolTy})
	res := fb.newTemp(rt)
	nullBB, someBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: isNull}, Targets: []SwitchTarget{{Value: 1, Target: nullBB}}, Otherwise: someBB})
	fb.cur = nullBB
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: rt})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = someBB
	ref := fb.refOfPlace(fb.derefPlace(base), mut)
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: ref}}, Type: rt})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = joinBB
	return Operand{Kind: OpCopy, Place: res}
}
