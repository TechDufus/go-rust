package mir

import "github.com/TechDufus/go-rust/syntax"

// lowerCellMethod lowers the methods of std::cell::{Cell, RefCell}. A RefCell
// keeps a borrow flag: borrow()/borrow_mut() yield guard references
// (TyRef with Guard set) whose drop releases the borrow, and the other
// mutating methods check the flag the way std's do (panicking like rustc).
func (fb *fnBuilder) lowerCellMethod(base Place, bty *Type, e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	isRC := bty.Kind == TyRefCell
	// valPtr is a `&mut T` / `&T` to the value inside cell.
	valPtr := func(cell Place, mut bool) Place {
		pt := &Type{Kind: TyRef, Elem: bty.Elem, Mut: mut}
		tmp := fb.newTemp(pt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_val_ptr", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(cell, mut)}}, Type: pt})
		return tmp
	}
	assertFree := func(cell Place) {
		if isRC {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_assert_free", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(cell, true)}}, Type: UnitTy})
		}
	}
	// otherCell lowers a `&Cell<T>` / `&RefCell<T>` argument to the cell place.
	otherCell := func(arg syntax.Expr) Place {
		o := fb.toPlace(fb.lowerExpr(arg, &Type{Kind: TyRef, Elem: bty}))
		for o.Type != nil && o.Type.Kind == TyRef {
			o = fb.derefPlace(o)
		}
		return o
	}
	switch {
	case isRC && (e.Method == "borrow" || e.Method == "borrow_mut") && len(e.Args) == 0:
		mut := e.Method == "borrow_mut"
		rt := &Type{Kind: TyRef, Elem: bty.Elem, Mut: mut, Guard: true}
		tmp := fb.newTemp(rt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_" + e.Method + "_guard", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, mut)}}, Type: rt})
		return Operand{Kind: OpCopy, Place: tmp}, true
	case isRC && (e.Method == "try_borrow" || e.Method == "try_borrow_mut") && len(e.Args) == 0:
		mut := e.Method == "try_borrow_mut"
		errName := "BorrowError"
		if mut {
			errName = "BorrowMutError"
		}
		errTy := fb.l.stdErrorType(errName)
		if errTy == nil {
			return Operand{}, false
		}
		gt := &Type{Kind: TyRef, Elem: bty.Elem, Mut: mut, Guard: true}
		rt := &Type{Kind: TyResult, Ok: gt, Err: errTy}
		tmp := fb.newTemp(rt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, mut)}}, Type: rt})
		return Operand{Kind: OpCopy, Place: tmp}, true
	case isRC && e.Method == "replace" && len(e.Args) == 1:
		v := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
		fb.markMoved(v)
		assertFree(base)
		p := valPtr(base, true)
		old := fb.newTemp(bty.Elem)
		fb.emitAssign(old, Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_replace", Elems: []Operand{{Kind: OpCopy, Place: p}, v}, Type: bty.Elem})
		return Operand{Kind: OpCopy, Place: old}, true
	case isRC && e.Method == "take" && len(e.Args) == 0:
		assertFree(base)
		p := valPtr(base, true)
		def := fb.lowerDefaultValue(bty.Elem, e.Pos)
		old := fb.newTemp(bty.Elem)
		fb.emitAssign(old, Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_replace", Elems: []Operand{{Kind: OpCopy, Place: p}, def}, Type: bty.Elem})
		return Operand{Kind: OpCopy, Place: old}, true
	case isRC && e.Method == "replace_with" && len(e.Args) == 1:
		// The value stays mutably borrowed while the closure runs.
		gt := &Type{Kind: TyRef, Elem: bty.Elem, Mut: true, Guard: true}
		g := fb.newTemp(gt)
		fb.emitAssign(g, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_borrow_mut_guard", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}}, Type: gt})
		mt := &Type{Kind: TyRef, Elem: bty.Elem, Mut: true}
		arg := fb.newTemp(mt)
		fb.emitAssign(arg, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: g}, Type: mt})
		repl := fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: arg}, bty.Elem, e.Pos)
		repl = fb.coerce(repl, bty.Elem)
		fb.markMoved(repl)
		old := fb.newTemp(bty.Elem)
		fb.emitAssign(old, Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_replace", Elems: []Operand{{Kind: OpCopy, Place: arg}, repl}, Type: bty.Elem})
		fb.emitDropPlace(g)
		return Operand{Kind: OpCopy, Place: old}, true
	case e.Method == "swap" && len(e.Args) == 1:
		other := otherCell(e.Args[0])
		if other.Type == nil || other.Type.Kind != bty.Kind {
			return Operand{}, false
		}
		assertFree(base)
		assertFree(other)
		pa, pb := valPtr(base, true), valPtr(other, true)
		t := fb.newTemp(bty.Elem)
		da, db := fb.derefPlace(pa), fb.derefPlace(pb)
		fb.emitAssign(t, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: da}, Type: bty.Elem})
		fb.emitAssign(da, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: db}, Type: bty.Elem})
		fb.emitAssign(db, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: t}, Type: bty.Elem})
		return fb.unitOp(), true
	case !isRC && e.Method == "update" && len(e.Args) == 1:
		p := valPtr(base, true)
		old := fb.newTemp(bty.Elem)
		fb.emitAssign(old, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: fb.derefPlace(p)}, Type: bty.Elem})
		nv := fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: old}, bty.Elem, e.Pos)
		nv = fb.coerce(nv, bty.Elem)
		fb.emitAssign(fb.derefPlace(p), Rvalue{Kind: RvUse, Left: nv, Type: bty.Elem})
		return fb.unitOp(), true
	case !isRC && e.Method == "as_array_of_cells" && len(e.Args) == 0 && bty.Elem != nil && bty.Elem.Kind == TyArray:
		at := &Type{Kind: TyArray, Elem: &Type{Kind: TyCell, Elem: bty.Elem.Elem}, Len: bty.Elem.Len}
		rt := &Type{Kind: TyRef, Elem: at}
		tmp := fb.newTemp(rt)
		fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: fb.refOfPlace(base, false)}, CastTy: rt, Type: rt})
		return Operand{Kind: OpCopy, Place: tmp}, true
	}
	return Operand{}, false
}
