package mir

import "github.com/TechDufus/go-rust/syntax"

// lowerDynAnyMethod lowers `type_id`, `is::<T>`, `downcast_ref::<T>` and
// `downcast_mut::<T>` on a `dyn Any` place: the vtable carries the concrete
// type's TypeId (the value `TypeId::of::<T>()` yields for it).
func (fb *fnBuilder) lowerDynAnyMethod(dynP Place, e *syntax.MethodCallExpr) (Operand, bool) {
	dynOp := Operand{Kind: OpCopy, Place: dynP}
	if e.Method == "type_id" && len(e.Args) == 0 {
		tmp := fb.newTemp(U64Ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "dyn_type_id", Elems: []Operand{dynOp}, Type: U64Ty})
		return Operand{Kind: OpCopy, Place: tmp}, true
	}
	if (e.Method != "is" && e.Method != "downcast_ref" && e.Method != "downcast_mut") || len(e.Args) != 0 {
		return Operand{}, false
	}
	if e.Turbo == nil || len(e.Turbo.Args) == 0 || e.Turbo.Args[0].Type == nil {
		return Operand{}, false
	}
	t := fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
	if t == nil {
		return Operand{}, false
	}
	tid := fb.newTemp(U64Ty)
	fb.emitAssign(tid, Rvalue{Kind: RvIntrinsic, Intrinsic: "dyn_type_id", Elems: []Operand{dynOp}, Type: U64Ty})
	want := Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUint, Type: U64Ty, Uint: typeIDOf(t)}}
	hit := fb.newTemp(BoolTy)
	fb.emitAssign(hit, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: tid}, Right: want, Type: BoolTy})
	if e.Method == "is" {
		return Operand{Kind: OpCopy, Place: hit}, true
	}
	refTy := &Type{Kind: TyRef, Elem: t, Mut: e.Method == "downcast_mut"}
	ot := &Type{Kind: TyOption, Elem: refTy}
	res := fb.newTemp(ot)
	someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hit}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
	fb.cur = someBB
	ref := fb.newTemp(refTy)
	fb.emitAssign(ref, Rvalue{Kind: RvIntrinsic, Intrinsic: "dyn_data_ptr", Elems: []Operand{dynOp}, Type: refTy})
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: ref}}, Type: ot})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = noneBB
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = joinBB
	return Operand{Kind: OpCopy, Place: res}, true
}
