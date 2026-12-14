package mir

import "github.com/TechDufus/go-rust/syntax"

// lowerDynAnyMethod lowers `type_id`, `is::<T>`, `downcast_ref::<T>`,
// `downcast_mut::<T>` and (on an owned `Box` / `Rc` / `Arc<dyn Any>`)
// `downcast::<T>` on a `dyn Any` place: the vtable carries the concrete
// type's TypeId (the value `TypeId::of::<T>()` yields for it).
func (fb *fnBuilder) lowerDynAnyMethod(dynP Place, e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	dynOp := Operand{Kind: OpCopy, Place: dynP}
	if e.Method == "type_id" && len(e.Args) == 0 {
		tmp := fb.newTemp(U64Ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "dyn_type_id", Elems: []Operand{dynOp}, Type: U64Ty})
		return Operand{Kind: OpCopy, Place: tmp}, true
	}
	if e.Method == "downcast" && len(e.Args) == 0 && (dynP.Type.DynOwned || dynP.Type.DynRc) {
		return fb.lowerDynAnyDowncast(dynP, e, want)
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
	wantID := Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUint, Type: U64Ty, Uint: typeIDOf(t)}}
	hit := fb.newTemp(BoolTy)
	fb.emitAssign(hit, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: tid}, Right: wantID, Type: BoolTy})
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

// lowerDynAnyDowncast lowers `Box::<dyn Any>::downcast::<T>()` /
// `Arc::downcast::<T>(arc)`: Ok(the same allocation as a Box<T> / Rc<T>)
// when the vtable's TypeId is T's, else Err(the trait object back). T comes
// from the turbofish or the wanted `Result<Box<T>, _>` (clap's AnyValue).
func (fb *fnBuilder) lowerDynAnyDowncast(dynP Place, e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	var t *Type
	if e.Turbo != nil && len(e.Turbo.Args) > 0 && e.Turbo.Args[0].Type != nil {
		t = fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
	} else {
		if want == nil || want.Kind != TyResult {
			// `let got: Rc<Vec<u8>> = r.downcast().unwrap()`: the checker
			// typed the call's Ok from the later use (its Err, the trait
			// object, it leaves open).
			if raw := fb.l.bodyTypesOf(fb.def).exprs[e]; raw != nil && len(raw.Args) == 2 {
				if ok := fb.l.typeFromInterp(raw.Args[0], fnTypeMod(fb.def), fb.tyArgs, 0); ok != nil {
					want = &Type{Kind: TyResult, Ok: ok, Err: dynP.Type}
				}
			}
		}
		if want != nil && want.Kind == TyResult && want.Ok != nil && (want.Ok.Kind == TyBox || want.Ok.Kind == TyRc) {
			t = want.Ok.Elem
		}
	}
	if t == nil || isDefaultGenericTy(t) {
		return Operand{}, false
	}
	dynOp := Operand{Kind: OpCopy, Place: dynP}
	okTy := &Type{Kind: TyBox, Elem: t}
	conv := "dyn_data_ptr"
	if dynP.Type.DynRc {
		okTy = &Type{Kind: TyRc, Elem: t}
		conv = "dyn_rc_box"
	}
	rt := &Type{Kind: TyResult, Ok: okTy, Err: dynP.Type}
	tid := fb.newTemp(U64Ty)
	fb.emitAssign(tid, Rvalue{Kind: RvIntrinsic, Intrinsic: "dyn_type_id", Elems: []Operand{dynOp}, Type: U64Ty})
	hit := fb.newTemp(BoolTy)
	fb.emitAssign(hit, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: tid}, Right: Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUint, Type: U64Ty, Uint: typeIDOf(t)}}, Type: BoolTy})
	fb.markMoved(dynOp)
	res := fb.newTemp(rt)
	okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hit}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
	fb.cur = okBB
	p := fb.newTemp(okTy)
	fb.emitAssign(p, Rvalue{Kind: RvIntrinsic, Intrinsic: conv, Elems: []Operand{dynOp}, Type: okTy})
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: p}}, Type: rt})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = errBB
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{dynOp}, Type: rt})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = joinBB
	return Operand{Kind: OpCopy, Place: res}, true
}
