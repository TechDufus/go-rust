package mir

import "github.com/TechDufus/go-rust/syntax"

type iterStage struct {
	kind string // "map", "filter", "cloned", "copied", "enumerate", "rev"
	arg  syntax.Expr
}

// peelIterChain peels chained iterator adapters (map/filter/cloned/copied/enumerate/rev)
// off an expression, returning the root source expression and the stages in execution order.
func peelIterChain(e syntax.Expr) (syntax.Expr, []iterStage) {
	var rev []iterStage
	cur := unwrapParens(e)
	for {
		mc, ok := cur.(*syntax.MethodCallExpr)
		if !ok {
			break
		}
		switch mc.Method {
		case "map", "filter", "flat_map":
			if len(mc.Args) == 1 {
				rev = append(rev, iterStage{kind: mc.Method, arg: mc.Args[0]})
				cur = unwrapParens(mc.Recv)
				continue
			}
		case "cloned", "copied", "enumerate", "rev":
			if len(mc.Args) == 0 {
				rev = append(rev, iterStage{kind: mc.Method})
				cur = unwrapParens(mc.Recv)
				continue
			}
		}
		break
	}
	// Reverse to execution order.
	stages := make([]iterStage, len(rev))
	for i := range rev {
		stages[i] = rev[len(rev)-1-i]
	}
	return cur, stages
}

// resolveIterSource lowers a root iterator source (Vec/Slice/Array/HashSet/str.lines()/str.chars())
// into a sliceable/indexable collection Place plus yield-by-ref flags.
func (fb *fnBuilder) resolveIterSource(src syntax.Expr) (base Place, yieldRef bool, yieldMut bool, ok bool) {
	src = unwrapParens(src)
	if mc, isMC := src.(*syntax.MethodCallExpr); isMC && mc.Method == "zip" {
		return Place{}, false, false, false
	}
	if mc, isMC := src.(*syntax.MethodCallExpr); isMC && len(mc.Args) == 0 {
		switch mc.Method {
		case "lines", "chars":
			v := fb.lowerMethodCall(mc, nil)
			return fb.toPlace(v), false, false, true
		case "iter":
			p := fb.derefPlaceIfRef(fb.lowerPlace(mc.Recv))
			if isIndexableColl(p.Type) {
				return p, true, false, true
			}
		case "iter_mut":
			p := fb.derefPlaceIfRef(fb.lowerPlace(mc.Recv))
			if isIndexableColl(p.Type) {
				return p, true, true, true
			}
		case "into_iter":
			p := fb.derefPlaceIfRef(fb.lowerPlace(mc.Recv))
			if isIndexableColl(p.Type) {
				return p, false, false, true
			}
		}
	}
	if re, isRef := src.(*syntax.RefExpr); isRef {
		p := fb.derefPlaceIfRef(fb.lowerPlace(re.X))
		if isIndexableColl(p.Type) {
			return p, true, re.Mut, true
		}
	}
	if rng, isRng := src.(*syntax.RangeExpr); isRng && rng.Lo != nil && rng.Hi != nil {
		lo := fb.lowerExpr(rng.Lo, nil)
		hi := fb.lowerExpr(rng.Hi, lo.Type())
		elemTy := lo.Type()
		if elemTy == nil || !elemTy.IsInt() {
			elemTy = I32Ty
		}
		lo = fb.coerce(lo, elemTy)
		hi = fb.coerce(hi, elemTy)
		vt := &Type{Kind: TyVec, Elem: elemTy}
		vecP := fb.newTemp(vt)
		fb.emitAssign(vecP, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
		cur := fb.newTemp(elemTy)
		fb.emitAssign(cur, Rvalue{Kind: RvUse, Left: lo, Type: elemTy})
		condBB := fb.newBlock()
		bodyBB := fb.newBlock()
		exitBB := fb.newBlock()
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
		fb.cur = condBB
		cmpOp := "<"
		if rng.Inclusive {
			cmpOp = "<="
		}
		cmp := fb.newTemp(BoolTy)
		fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: cmpOp, Left: Operand{Kind: OpCopy, Place: cur}, Right: hi, Type: BoolTy})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
		fb.cur = bodyBB
		refV := fb.refOfPlace(vecP, true)
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refV}, {Kind: OpCopy, Place: cur}}, Type: UnitTy})
		nxt := fb.newTemp(elemTy)
		fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: cur}, Right: fb.intOp(1, elemTy), Type: elemTy})
		fb.emitAssign(cur, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: elemTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
		fb.cur = exitBB
		return vecP, false, false, true
	}
	p := fb.lowerPlace(src)
	if p.Type != nil && p.Type.Kind == TyRef && isIndexableColl(p.Type.Elem) {
		return fb.derefPlace(p), true, p.Type.Mut, true
	}
	if isIndexableColl(p.Type) {
		return p, p.Type.Kind == TySlice, p.Type.Mut, true
	}
	return Place{}, false, false, false
}

func isIndexableColl(t *Type) bool {
	if t == nil {
		return false
	}
	return t.Kind == TyVec || t.Kind == TySlice || t.Kind == TyArray || t.Kind == TyHashSet
}

func (fb *fnBuilder) collElemType(t *Type) *Type {
	if t == nil {
		return I32Ty
	}
	switch t.Kind {
	case TyVec, TySlice, TyArray, TyHashSet:
		return t.Elem
	case TyStr, TyString:
		return U8Ty
	}
	return I32Ty
}

// lowerChainedCollect lowers any chained iterator pipeline ending in `.collect()`
// into either `Vec<T>` or `HashMap<K, V>`.
func (fb *fnBuilder) lowerChainedCollect(recv syntax.Expr, want *Type, pos syntax.Pos) (Operand, bool) {
	root, stages := peelIterChain(recv)
	// Handle `(lo..hi)` range root with stages via existing path if simple; handle collection roots here!
	base, yieldRef, yieldMut, ok := fb.resolveIterSource(root)
	if !ok {
		return Operand{}, false
	}
	srcElem := fb.collElemType(base.Type)

	// Check if any stage is `rev`
	isRev := false
	var active []iterStage
	for _, st := range stages {
		if st.kind == "rev" {
			isRev = !isRev
		} else {
			active = append(active, st)
		}
	}

	isMap := want != nil && want.Kind == TyHashMap
	isStr := want != nil && want.Kind == TyString
	var acc Place
	var outHint *Type
	if isMap {
		acc = fb.newTemp(want)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_new", Type: want})
		outHint = &Type{Kind: TyTuple, Elems: []*Type{want.Key, want.Val}}
	} else if isStr {
		acc = fb.newTemp(StringTy)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
		outHint = CharTy
	} else {
		elemT := srcElem
		if want != nil && want.Kind == TyVec {
			elemT = want.Elem
		}
		vt := &Type{Kind: TyVec, Elem: elemT}
		acc = fb.newTemp(vt)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
		outHint = elemT
	}

	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	idxVar := fb.newTemp(UsizeTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
	enumVar := fb.newTemp(UsizeTy)
	fb.emitAssign(enumVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})

	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	stepBB := fb.newBlock()
	exitBB := fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

	fb.cur = bodyBB
	realIdx := idxVar
	if isRev {
		// realIdx = len - 1 - idx
		t1 := fb.newTemp(UsizeTy)
		fb.emitAssign(t1, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		realIdx = fb.newTemp(UsizeTy)
		fb.emitAssign(realIdx, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: t1}, Right: Operand{Kind: OpCopy, Place: idxVar}, Type: UsizeTy})
	}
	elemP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: realIdx.Local, Type: srcElem}), Type: srcElem}
	if yieldRef {
		elemP = fb.refOfPlace(elemP, yieldMut)
	}
	item := Operand{Kind: OpCopy, Place: elemP}

	// Execute iterator stages sequentially
	for si, st := range active {
		switch st.kind {
		case "cloned", "copied":
			if item.Type() != nil && item.Type().Kind == TyRef {
				if item.Type().Elem != nil && item.Type().Elem.Kind == TyRc {
					rcVal := fb.coerce(item, item.Type().Elem)
					tmp := fb.newTemp(rcVal.Type())
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_clone", Elems: []Operand{rcVal}, Type: rcVal.Type()})
					item = Operand{Kind: OpCopy, Place: tmp}
				} else {
					item = fb.coerce(item, item.Type().Elem)
				}
			}
		case "enumerate":
			tt := &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, item.Type()}}
			tup := fb.newTemp(tt)
			fb.emitAssign(tup, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: enumVar}, item}, Type: tt})
			nxtE := fb.newTemp(UsizeTy)
			fb.emitAssign(nxtE, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: enumVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(enumVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxtE}, Type: UsizeTy})
			item = Operand{Kind: OpCopy, Place: tup}
		case "filter":
			refItem := fb.refOfPlace(fb.toPlace(item), false)
			pred := fb.applyMapper(st.arg, Operand{Kind: OpCopy, Place: refItem}, BoolTy, pos)
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: stepBB})
			fb.cur = keepBB
		case "map":
			var mapHint *Type
			if si == len(active)-1 {
				mapHint = outHint
			}
			item = fb.applyMapper(st.arg, item, mapHint, pos)
		case "flat_map":
			subColl := fb.applyMapper(st.arg, item, nil, pos)
			subP := fb.toPlace(subColl)
			if subP.Type != nil && subP.Type.Kind == TyVec {
				if want == nil && !TypeEq(acc.Type.Elem, subP.Type.Elem) {
					acc.Type = &Type{Kind: TyVec, Elem: subP.Type.Elem}
					fb.fn.Locals[acc.Local].Type = acc.Type
				}
				refAcc := fb.refOfPlace(acc, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_extend", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, {Kind: OpCopy, Place: subP}}, Type: UnitTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
				goto finishLoop
			}
		}
	}

	if isMap {
		tp := fb.toPlace(item)
		kp := Place{Local: tp.Local, Projs: append(append([]Projection{}, tp.Projs...), Projection{Kind: ProjField, FieldIdx: 0, Type: want.Key}), Type: want.Key}
		vp := Place{Local: tp.Local, Projs: append(append([]Projection{}, tp.Projs...), Projection{Kind: ProjField, FieldIdx: 1, Type: want.Val}), Type: want.Val}
		refAcc := fb.refOfPlace(acc, true)
		ign := fb.newTemp(&Type{Kind: TyOption, Elem: want.Val})
		fb.emitAssign(ign, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_insert", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, {Kind: OpCopy, Place: kp}, {Kind: OpCopy, Place: vp}}, Type: ign.Type})
	} else if isStr {
		refAcc := fb.refOfPlace(acc, true)
		if item.Type() != nil && item.Type().Kind == TyRef {
			item = fb.coerce(item, item.Type().Elem)
		}
		if item.Type() != nil && item.Type().Kind == TyChar {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_char", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, item}, Type: UnitTy})
		} else {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, fb.coerce(item, StrTy)}, Type: UnitTy})
		}
	} else {
		if want == nil && item.Type() != nil && !TypeEq(acc.Type.Elem, item.Type()) {
			acc.Type = &Type{Kind: TyVec, Elem: item.Type()}
			fb.fn.Locals[acc.Local].Type = acc.Type
		}
		refAcc := fb.refOfPlace(acc, true)
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, fb.coerce(item, acc.Type.Elem)}, Type: UnitTy})
	}
	fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})

finishLoop:
	fb.cur = stepBB
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = exitBB
	return Operand{Kind: OpCopy, Place: acc}, true
}

// lowerChainedFor lowers `for pat in expr.iter().rev()` / `.cloned()` / `.chars()` / `.lines()` / etc.
func (fb *fnBuilder) lowerChainedFor(x *syntax.ForExpr) (Operand, bool) {
	root, stages := peelIterChain(x.Iter)
	if len(stages) == 0 {
		// Also handle `for ch in doc.chars()` / `for line in content.lines()`
		if mc, ok := root.(*syntax.MethodCallExpr); ok && (mc.Method == "chars" || mc.Method == "lines") && len(mc.Args) == 0 {
			// fall through to loop below
		} else {
			return Operand{}, false
		}
	}
	base, yieldRef, yieldMut, ok := fb.resolveIterSource(root)
	if !ok {
		return Operand{}, false
	}
	srcElem := fb.collElemType(base.Type)

	isRev := false
	var active []iterStage
	for _, st := range stages {
		if st.kind == "rev" {
			isRev = !isRev
		} else {
			active = append(active, st)
		}
	}

	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	idxVar := fb.newTemp(UsizeTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
	enumVar := fb.newTemp(UsizeTy)
	fb.emitAssign(enumVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})

	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	stepBB := fb.newBlock()
	exitBB := fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

	fb.cur = bodyBB
	realIdx := idxVar
	if isRev {
		t1 := fb.newTemp(UsizeTy)
		fb.emitAssign(t1, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		realIdx = fb.newTemp(UsizeTy)
		fb.emitAssign(realIdx, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: t1}, Right: Operand{Kind: OpCopy, Place: idxVar}, Type: UsizeTy})
	}
	elemP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: realIdx.Local, Type: srcElem}), Type: srcElem}
	if yieldRef {
		elemP = fb.refOfPlace(elemP, yieldMut)
	}
	item := Operand{Kind: OpCopy, Place: elemP}

	for _, st := range active {
		switch st.kind {
		case "cloned", "copied":
			if item.Type() != nil && item.Type().Kind == TyRef {
				item = fb.coerce(item, item.Type().Elem)
			}
		case "enumerate":
			tt := &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, item.Type()}}
			tup := fb.newTemp(tt)
			fb.emitAssign(tup, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: enumVar}, item}, Type: tt})
			nxtE := fb.newTemp(UsizeTy)
			fb.emitAssign(nxtE, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: enumVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(enumVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxtE}, Type: UsizeTy})
			item = Operand{Kind: OpCopy, Place: tup}
		case "filter":
			refItem := fb.refOfPlace(fb.toPlace(item), false)
			pred := fb.applyMapper(st.arg, Operand{Kind: OpCopy, Place: refItem}, BoolTy, x.Pos)
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: stepBB})
			fb.cur = keepBB
		case "map":
			item = fb.applyMapper(st.arg, item, nil, x.Pos)
		}
	}

	fb.loops = append(fb.loops, loopTarget{label: x.Label, continueBB: stepBB, breakBB: exitBB})
	fb.pushScope()
	fb.bindPat(x.Pat, fb.toPlace(item))
	fb.lowerBlock(x.Body, UnitTy)
	fb.popScope()
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
	}
	fb.loops = fb.loops[:len(fb.loops)-1]

	fb.cur = stepBB
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = exitBB
	return fb.unitOp(), true
}
