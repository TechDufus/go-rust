package mir

import (
	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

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
		case "map", "filter", "take_while", "flat_map", "take", "skip":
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
	if mc, isMC := src.(*syntax.MethodCallExpr); isMC {
		switch mc.Method {
		case "lines", "chars", "split_whitespace":
			if len(mc.Args) == 0 {
				v := fb.lowerMethodCall(mc, nil)
				return fb.toPlace(v), false, false, true
			}
		case "split":
			if len(mc.Args) == 1 {
				v := fb.lowerMethodCall(mc, nil)
				return fb.toPlace(v), false, false, true
			}
		case "iter":
			if len(mc.Args) == 0 {
				p := fb.derefPlaceIfRef(fb.lowerPlace(mc.Recv))
				if isIndexableColl(p.Type) {
					return p, true, false, true
				}
			}
		case "iter_mut":
			if len(mc.Args) == 0 {
				p := fb.derefPlaceIfRef(fb.lowerPlace(mc.Recv))
				if isIndexableColl(p.Type) {
					return p, true, true, true
				}
			}
		case "into_iter":
			if len(mc.Args) == 0 {
				p := fb.derefPlaceIfRef(fb.lowerPlace(mc.Recv))
				if isIndexableColl(p.Type) {
					return p, false, false, true
				}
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
	return p, false, false, false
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
		if base.Type != nil {
			if op, cok := fb.lowerCustomIterCollect(base, stages, want, pos); cok {
				return op, true
			}
		}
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

	isRes := want != nil && want.Kind == TyResult && want.Ok != nil && (want.Ok.Kind == TyVec || want.Ok.Kind == TyString)
	isOpt := want != nil && want.Kind == TyOption && want.Elem != nil && (want.Elem.Kind == TyVec || want.Elem.Kind == TyString)
	innerWant := want
	if isRes {
		innerWant = want.Ok
	} else if isOpt {
		innerWant = want.Elem
	}
	isMap := innerWant != nil && innerWant.Kind == TyHashMap
	isSet := innerWant != nil && innerWant.Kind == TyHashSet
	isStr := innerWant != nil && innerWant.Kind == TyString
	var acc Place
	var outHint *Type
	var accInitBlock BlockID
	accInitIdx := -1
	if isMap {
		acc = fb.newTemp(innerWant)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_new", Type: innerWant})
		outHint = &Type{Kind: TyTuple, Elems: []*Type{innerWant.Key, innerWant.Val}}
	} else if isSet {
		acc = fb.newTemp(innerWant)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_new", Type: innerWant})
		outHint = innerWant.Elem
	} else if isStr {
		acc = fb.newTemp(StringTy)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
		outHint = CharTy
	} else {
		elemT := srcElem
		if innerWant != nil && innerWant.Kind == TyVec {
			elemT = innerWant.Elem
		}
		vt := &Type{Kind: TyVec, Elem: elemT}
		acc = fb.newTemp(vt)
		accInitBlock = fb.cur
		accInitIdx = len(fb.fn.Blocks[fb.cur].Stmts)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
		outHint = elemT
	}
	if isRes {
		outHint = &Type{Kind: TyResult, Ok: outHint, Err: want.Err}
	} else if isOpt {
		outHint = &Type{Kind: TyOption, Elem: outHint}
	}
	var wrapRes Place
	var wrapFailed Place
	if isRes || isOpt {
		wrapRes = fb.newTemp(want)
		wrapFailed = fb.newTemp(BoolTy)
		fb.emitAssign(wrapFailed, Rvalue{Kind: RvUse, Left: fb.boolOp(false), Type: BoolTy})
	}

	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	idxVar := fb.newTemp(UsizeTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
	enumVar := fb.newTemp(UsizeTy)
	fb.emitAssign(enumVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
	stageCounters := fb.initStageCounters(active)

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
		case "skip":
			rem := stageCounters[si]
			hasRem := fb.newTemp(BoolTy)
			fb.emitAssign(hasRem, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			skipBB := fb.newBlock()
			passBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hasRem}, Targets: []SwitchTarget{{Value: 1, Target: skipBB}}, Otherwise: passBB})
			fb.cur = skipBB
			dec := fb.newTemp(UsizeTy)
			fb.emitAssign(dec, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(rem, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: dec}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
			fb.cur = passBB
		case "take":
			rem := stageCounters[si]
			hasRem := fb.newTemp(BoolTy)
			fb.emitAssign(hasRem, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			takeBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hasRem}, Targets: []SwitchTarget{{Value: 1, Target: takeBB}}, Otherwise: exitBB})
			fb.cur = takeBB
			dec := fb.newTemp(UsizeTy)
			fb.emitAssign(dec, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(rem, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: dec}, Type: UsizeTy})
		case "filter":
			refItem := fb.refOfPlace(fb.toPlace(item), false)
			pred := fb.applyMapper(st.arg, Operand{Kind: OpCopy, Place: refItem}, BoolTy, pos)
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: stepBB})
			fb.cur = keepBB
		case "take_while":
			refItem := fb.refOfPlace(fb.toPlace(item), false)
			pred := fb.applyMapper(st.arg, Operand{Kind: OpCopy, Place: refItem}, BoolTy, pos)
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: exitBB})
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

	if isRes && item.Type() != nil && item.Type().Kind == TyResult {
		itemP := fb.toPlace(item)
		okBB := fb.newBlock()
		errBB := fb.newBlock()
		disc := fb.newTemp(I32Ty)
		fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: itemP, Type: I32Ty})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
		fb.cur = errBB
		errF := Place{Local: itemP.Local, Projs: append(append([]Projection{}, itemP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: itemP.Type.Err}), Type: itemP.Type.Err}
		fb.emitAssign(wrapRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{fb.coerce(Operand{Kind: OpCopy, Place: errF}, want.Err)}, Type: want})
		fb.emitAssign(wrapFailed, Rvalue{Kind: RvUse, Left: fb.boolOp(true), Type: BoolTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
		fb.cur = okBB
		okF := Place{Local: itemP.Local, Projs: append(append([]Projection{}, itemP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: itemP.Type.Ok}), Type: itemP.Type.Ok}
		item = Operand{Kind: OpCopy, Place: okF}
	} else if isOpt && item.Type() != nil && item.Type().Kind == TyOption {
		itemP := fb.toPlace(item)
		someBB := fb.newBlock()
		noneBB := fb.newBlock()
		disc := fb.newTemp(I32Ty)
		fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: itemP, Type: I32Ty})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
		fb.cur = noneBB
		fb.emitAssign(wrapRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: want})
		fb.emitAssign(wrapFailed, Rvalue{Kind: RvUse, Left: fb.boolOp(true), Type: BoolTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
		fb.cur = someBB
		valF := Place{Local: itemP.Local, Projs: append(append([]Projection{}, itemP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: itemP.Type.Elem}), Type: itemP.Type.Elem}
		item = Operand{Kind: OpCopy, Place: valF}
	}

	if isMap {
		tp := fb.toPlace(item)
		kp := Place{Local: tp.Local, Projs: append(append([]Projection{}, tp.Projs...), Projection{Kind: ProjField, FieldIdx: 0, Type: innerWant.Key}), Type: innerWant.Key}
		vp := Place{Local: tp.Local, Projs: append(append([]Projection{}, tp.Projs...), Projection{Kind: ProjField, FieldIdx: 1, Type: innerWant.Val}), Type: innerWant.Val}
		refAcc := fb.refOfPlace(acc, true)
		ign := fb.newTemp(&Type{Kind: TyOption, Elem: innerWant.Val})
		fb.emitAssign(ign, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_insert", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, {Kind: OpCopy, Place: kp}, {Kind: OpCopy, Place: vp}}, Type: ign.Type})
	} else if isSet {
		refAcc := fb.refOfPlace(acc, true)
		ign := fb.newTemp(BoolTy)
		fb.emitAssign(ign, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_insert", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, fb.coerce(item, innerWant.Elem)}, Type: BoolTy})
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
		if innerWant == nil && item.Type() != nil && !TypeEq(acc.Type.Elem, item.Type()) {
			acc.Type = &Type{Kind: TyVec, Elem: item.Type()}
			fb.fn.Locals[acc.Local].Type = acc.Type
			if accInitIdx >= 0 {
				fb.fn.Blocks[accInitBlock].Stmts[accInitIdx].Place.Type = acc.Type
				fb.fn.Blocks[accInitBlock].Stmts[accInitIdx].Rvalue.Type = acc.Type
			}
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
	if isRes || isOpt {
		okWrapBB := fb.newBlock()
		doneBB := fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: wrapFailed}, Targets: []SwitchTarget{{Value: 1, Target: doneBB}}, Otherwise: okWrapBB})
		fb.cur = okWrapBB
		if isRes {
			fb.emitAssign(wrapRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: acc}}, Type: want})
		} else {
			fb.emitAssign(wrapRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: acc}}, Type: want})
		}
		fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
		fb.cur = doneBB
		return Operand{Kind: OpCopy, Place: wrapRes}, true
	}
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
		if base.Type != nil {
			if op, cok := fb.lowerCustomIterForPlace(x, base, stages); cok {
				return op, true
			}
		}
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
	stageCounters := fb.initStageCounters(active)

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

	for si, st := range active {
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
		case "skip":
			rem := stageCounters[si]
			hasRem := fb.newTemp(BoolTy)
			fb.emitAssign(hasRem, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			skipBB := fb.newBlock()
			passBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hasRem}, Targets: []SwitchTarget{{Value: 1, Target: skipBB}}, Otherwise: passBB})
			fb.cur = skipBB
			dec := fb.newTemp(UsizeTy)
			fb.emitAssign(dec, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(rem, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: dec}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
			fb.cur = passBB
		case "take":
			rem := stageCounters[si]
			hasRem := fb.newTemp(BoolTy)
			fb.emitAssign(hasRem, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			takeBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hasRem}, Targets: []SwitchTarget{{Value: 1, Target: takeBB}}, Otherwise: exitBB})
			fb.cur = takeBB
			dec := fb.newTemp(UsizeTy)
			fb.emitAssign(dec, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(rem, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: dec}, Type: UsizeTy})
		case "filter":
			refItem := fb.refOfPlace(fb.toPlace(item), false)
			pred := fb.applyMapper(st.arg, Operand{Kind: OpCopy, Place: refItem}, BoolTy, x.Pos)
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: stepBB})
			fb.cur = keepBB
		case "take_while":
			refItem := fb.refOfPlace(fb.toPlace(item), false)
			pred := fb.applyMapper(st.arg, Operand{Kind: OpCopy, Place: refItem}, BoolTy, x.Pos)
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: exitBB})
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

// lowerChainedForEach lowers `iter.enumerate().map(...).filter(...).for_each(f)` (any chained iterator ending in for_each).
func (fb *fnBuilder) lowerChainedForEach(recv syntax.Expr, bodyFn syntax.Expr, pos syntax.Pos) (Operand, bool) {
	root, stages := peelIterChain(recv)
	if len(stages) == 0 {
		return Operand{}, false
	}
	base, yieldRef, yieldMut, ok := fb.resolveIterSource(root)
	if !ok {
		if base.Type != nil {
			if op, cok := fb.lowerCustomIterTerminal(base, stages, "for_each", bodyFn, nil, UnitTy, pos); cok {
				return op, true
			}
		}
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
	stageCounters := fb.initStageCounters(active)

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

	for si, st := range active {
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
		case "skip":
			rem := stageCounters[si]
			hasRem := fb.newTemp(BoolTy)
			fb.emitAssign(hasRem, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			decBB, keepBB := fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hasRem}, Targets: []SwitchTarget{{Value: 1, Target: decBB}}, Otherwise: keepBB})
			fb.cur = decBB
			dec := fb.newTemp(UsizeTy)
			fb.emitAssign(dec, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(rem, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: dec}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
			fb.cur = keepBB
		case "take":
			rem := stageCounters[si]
			isZero := fb.newTemp(BoolTy)
			fb.emitAssign(isZero, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: isZero}, Targets: []SwitchTarget{{Value: 1, Target: exitBB}}, Otherwise: keepBB})
			fb.cur = keepBB
			dec := fb.newTemp(UsizeTy)
			fb.emitAssign(dec, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(rem, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: dec}, Type: UsizeTy})
		case "filter":
			pred := fb.applyMapper(st.arg, item, BoolTy, pos)
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: stepBB})
			fb.cur = keepBB
		case "take_while":
			pred := fb.applyMapper(st.arg, item, BoolTy, pos)
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: exitBB})
			fb.cur = keepBB
		case "map":
			item = fb.applyMapper(st.arg, item, nil, pos)
		}
	}

	fb.applyMapper(bodyFn, item, UnitTy, pos)
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
	}
	fb.cur = stepBB
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = exitBB
	return fb.unitOp(), true
}

func (fb *fnBuilder) initStageCounters(stages []iterStage) map[int]Place {
	var counters map[int]Place
	for si, st := range stages {
		if st.kind == "take" || st.kind == "skip" {
			if counters == nil {
				counters = map[int]Place{}
			}
			n := fb.coerce(fb.lowerExpr(st.arg, UsizeTy), UsizeTy)
			p := fb.newTemp(UsizeTy)
			fb.emitAssign(p, Rvalue{Kind: RvUse, Left: n, Type: UsizeTy})
			counters[si] = p
		}
	}
	return counters
}

// resolveCustomIter checks if `p` implements `Iterator::next` (or `IntoIterator::into_iter` -> `Iterator::next`).
func (fb *fnBuilder) resolveCustomIter(p Place, pos syntax.Pos) (Place, *interp.FnDef, *Type, map[string]*Type, bool) {
	if p.Type == nil {
		return Place{}, nil, nil, nil, false
	}
	if fn, st, sub := fb.l.lookupTraitMethod(p.Type, "Iterator", "next"); fn != nil {
		return p, fn, st, sub, true
	}
	if ifn, ist, isub := fb.l.lookupTraitMethod(p.Type, "IntoIterator", "into_iter"); ifn != nil {
		selfOp := Operand{Kind: OpCopy, Place: p}
		itOp := fb.emitUserCallOps(ifn, ist, isub, &selfOp, nil, nil, pos)
		itP := fb.toPlace(itOp)
		if fn, st, sub := fb.l.lookupTraitMethod(itP.Type, "Iterator", "next"); fn != nil {
			return itP, fn, st, sub, true
		}
	}
	return Place{}, nil, nil, nil, false
}

// runCustomIterLoop drives a `while let Some(item) = iter.next()` loop over any user struct implementing `Iterator`,
// applying all iterator adapter stages before invoking `onItem(item, stepBB, exitBB)`.
func (fb *fnBuilder) runCustomIterLoop(
	iterPlace Place,
	nextFn *interp.FnDef,
	nextSelf *Type,
	nextSub map[string]*Type,
	stages []iterStage,
	outHint *Type,
	pos syntax.Pos,
	onItem func(item Operand, stepBB, exitBB BlockID),
) {
	enumVar := fb.newTemp(UsizeTy)
	fb.emitAssign(enumVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
	stageCounters := fb.initStageCounters(stages)

	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	exitBB := fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = condBB
	var selfArg Operand
	if iterPlace.Type != nil && iterPlace.Type.Kind == TyRef {
		selfArg = Operand{Kind: OpCopy, Place: iterPlace}
	} else {
		selfArg = Operand{Kind: OpCopy, Place: fb.refOfPlace(iterPlace, true)}
	}
	optOp := fb.emitUserCallOps(nextFn, nextSelf, nextSub, &selfArg, nil, nil, pos)
	optP := fb.toPlace(optOp)
	if optP.Type == nil || optP.Type.Kind != TyOption {
		fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
		fb.cur = exitBB
		return
	}
	disc := fb.newTemp(I32Ty)
	fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: optP, Type: I32Ty})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

	fb.cur = bodyBB
	itemTy := optP.Type.Elem
	valF := Place{Local: optP.Local, Projs: append(append([]Projection{}, optP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: itemTy}), Type: itemTy}
	item := Operand{Kind: OpCopy, Place: valF}

	for si, st := range stages {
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
		case "skip":
			rem := stageCounters[si]
			hasRem := fb.newTemp(BoolTy)
			fb.emitAssign(hasRem, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			skipBB := fb.newBlock()
			passBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hasRem}, Targets: []SwitchTarget{{Value: 1, Target: skipBB}}, Otherwise: passBB})
			fb.cur = skipBB
			dec := fb.newTemp(UsizeTy)
			fb.emitAssign(dec, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(rem, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: dec}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = passBB
		case "take":
			rem := stageCounters[si]
			hasRem := fb.newTemp(BoolTy)
			fb.emitAssign(hasRem, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			takeBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hasRem}, Targets: []SwitchTarget{{Value: 1, Target: takeBB}}, Otherwise: exitBB})
			fb.cur = takeBB
			dec := fb.newTemp(UsizeTy)
			fb.emitAssign(dec, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(rem, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: dec}, Type: UsizeTy})
		case "filter":
			refItem := fb.refOfPlace(fb.toPlace(item), false)
			pred := fb.applyMapper(st.arg, Operand{Kind: OpCopy, Place: refItem}, BoolTy, pos)
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: condBB})
			fb.cur = keepBB
		case "take_while":
			refItem := fb.refOfPlace(fb.toPlace(item), false)
			pred := fb.applyMapper(st.arg, Operand{Kind: OpCopy, Place: refItem}, BoolTy, pos)
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: exitBB})
			fb.cur = keepBB
		case "map":
			var mapHint *Type
			if si == len(stages)-1 {
				mapHint = outHint
			}
			item = fb.applyMapper(st.arg, item, mapHint, pos)
		}
	}

	onItem(item, condBB, exitBB)
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	}
	fb.cur = exitBB
}

func (fb *fnBuilder) lowerCustomIterCollect(base Place, stages []iterStage, want *Type, pos syntax.Pos) (Operand, bool) {
	iterP, nextFn, nextSelf, nextSub, ok := fb.resolveCustomIter(base, pos)
	if !ok {
		return Operand{}, false
	}
	isMap := want != nil && want.Kind == TyHashMap
	isSet := want != nil && want.Kind == TyHashSet
	isStr := want != nil && want.Kind == TyString
	var acc Place
	var outHint *Type
	if isMap {
		acc = fb.newTemp(want)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_new", Type: want})
		outHint = &Type{Kind: TyTuple, Elems: []*Type{want.Key, want.Val}}
	} else if isSet {
		acc = fb.newTemp(want)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_new", Type: want})
		outHint = want.Elem
	} else if isStr {
		acc = fb.newTemp(StringTy)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
		outHint = CharTy
	} else {
		elemT := I32Ty
		if want != nil && want.Kind == TyVec {
			elemT = want.Elem
		}
		vt := &Type{Kind: TyVec, Elem: elemT}
		acc = fb.newTemp(vt)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
		outHint = elemT
	}

	fb.runCustomIterLoop(iterP, nextFn, nextSelf, nextSub, stages, outHint, pos, func(item Operand, stepBB, exitBB BlockID) {
		if isMap {
			tp := fb.toPlace(item)
			kp := Place{Local: tp.Local, Projs: append(append([]Projection{}, tp.Projs...), Projection{Kind: ProjField, FieldIdx: 0, Type: want.Key}), Type: want.Key}
			vp := Place{Local: tp.Local, Projs: append(append([]Projection{}, tp.Projs...), Projection{Kind: ProjField, FieldIdx: 1, Type: want.Val}), Type: want.Val}
			refAcc := fb.refOfPlace(acc, true)
			ign := fb.newTemp(&Type{Kind: TyOption, Elem: want.Val})
			fb.emitAssign(ign, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_insert", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, {Kind: OpCopy, Place: kp}, {Kind: OpCopy, Place: vp}}, Type: ign.Type})
		} else if isSet {
			refAcc := fb.refOfPlace(acc, true)
			ign := fb.newTemp(BoolTy)
			fb.emitAssign(ign, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_insert", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, fb.coerce(item, want.Elem)}, Type: BoolTy})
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
			if (want == nil || want.Kind != TyVec) && item.Type() != nil && !TypeEq(acc.Type.Elem, item.Type()) {
				acc.Type = &Type{Kind: TyVec, Elem: item.Type()}
				fb.fn.Locals[acc.Local].Type = acc.Type
			}
			refAcc := fb.refOfPlace(acc, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, fb.coerce(item, acc.Type.Elem)}, Type: UnitTy})
		}
	})

	return Operand{Kind: OpCopy, Place: acc}, true
}

func (fb *fnBuilder) lowerCustomIterForPlace(x *syntax.ForExpr, base Place, stages []iterStage) (Operand, bool) {
	// Support `for x in dyn_iter` where `dyn_iter: &mut dyn Iterator<Item = T>` or `Box<dyn Iterator<Item = T>>`
	dynP := base
	for dynP.Type != nil && (dynP.Type.Kind == TyRef || dynP.Type.Kind == TyBox) {
		dynP = fb.derefPlace(dynP)
	}
	if dynP.Type != nil && dynP.Type.Kind == TyDynTrait && len(stages) == 0 {
		if def := fb.l.dynMap[dynP.Type.Name]; def != nil {
			for _, m := range def.Methods {
				if m.Name == "next" && m.Ret != nil && m.Ret.Kind == TyOption {
					loopBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
					fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
					fb.cur = loopBB
					dynVal := Operand{Kind: OpCopy, Place: dynP}
					optP := fb.newTemp(m.Ret)
					afterCallBB := fb.newBlock()
					fb.terminate(Terminator{
						Kind:      TermCall,
						DynRecv:   &dynVal,
						DynMethod: "next",
						Dest:      &optP,
						Next:      afterCallBB,
					})
					fb.cur = afterCallBB
					disc := fb.newTemp(I32Ty)
					fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: optP, Type: I32Ty})
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
					fb.cur = bodyBB
					itemTy := m.Ret.Elem
					itemP := Place{Local: optP.Local, Projs: []Projection{{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: itemTy}}, Type: itemTy}
					fb.loops = append(fb.loops, loopTarget{label: x.Label, continueBB: loopBB, breakBB: exitBB})
					fb.pushScope()
					fb.bindPat(x.Pat, itemP)
					fb.lowerBlock(x.Body, UnitTy)
					fb.popScope()
					fb.loops = fb.loops[:len(fb.loops)-1]
					if !fb.isTerminated() {
						fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
					}
					fb.cur = exitBB
					return fb.unitOp(), true
				}
			}
		}
	}
	iterP, nextFn, nextSelf, nextSub, ok := fb.resolveCustomIter(base, x.Pos)
	if !ok {
		return Operand{}, false
	}
	fb.runCustomIterLoop(iterP, nextFn, nextSelf, nextSub, stages, nil, x.Pos, func(item Operand, stepBB, exitBB BlockID) {
		fb.loops = append(fb.loops, loopTarget{label: x.Label, continueBB: stepBB, breakBB: exitBB})
		fb.pushScope()
		fb.bindPat(x.Pat, fb.toPlace(item))
		fb.lowerBlock(x.Body, UnitTy)
		fb.popScope()
		fb.loops = fb.loops[:len(fb.loops)-1]
	})
	return fb.unitOp(), true
}

func (fb *fnBuilder) lowerCustomIterFor(x *syntax.ForExpr) (Operand, bool) {
	root, stages := peelIterChain(x.Iter)
	if mc, ok := root.(*syntax.MethodCallExpr); ok && len(mc.Args) == 0 && (mc.Method == "iter" || mc.Method == "iter_mut" || mc.Method == "into_iter") {
		p := fb.derefPlaceIfRef(fb.lowerPlace(mc.Recv))
		if isIndexableColl(p.Type) {
			return Operand{}, false
		}
		if mc.Method == "into_iter" {
			return fb.lowerCustomIterForPlace(x, p, stages)
		}
		itOp := fb.lowerMethodCall(mc, nil)
		return fb.lowerCustomIterForPlace(x, fb.toPlace(itOp), stages)
	}
	if _, isRef := root.(*syntax.RefExpr); isRef {
		return Operand{}, false
	}
	p := fb.lowerPlace(root)
	if p.Type == nil || isIndexableColl(p.Type) || (p.Type.Kind == TyRef && isIndexableColl(p.Type.Elem)) {
		return Operand{}, false
	}
	return fb.lowerCustomIterForPlace(x, p, stages)
}

func (fb *fnBuilder) lowerCustomIterTerminal(base Place, stages []iterStage, mode string, arg syntax.Expr, initExpr syntax.Expr, want *Type, pos syntax.Pos) (Operand, bool) {
	iterP, nextFn, nextSelf, nextSub, ok := fb.resolveCustomIter(base, pos)
	if !ok {
		return Operand{}, false
	}
	switch mode {
	case "count":
		cnt := fb.newTemp(UsizeTy)
		fb.emitAssign(cnt, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
		fb.runCustomIterLoop(iterP, nextFn, nextSelf, nextSub, stages, nil, pos, func(item Operand, stepBB, exitBB BlockID) {
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: cnt}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(cnt, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
		})
		return Operand{Kind: OpCopy, Place: cnt}, true
	case "sum":
		sumTy := want
		if sumTy == nil {
			sumTy = I32Ty
		}
		acc := fb.newTemp(sumTy)
		if sumTy.IsFloat() {
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.floatOp(0, sumTy), Type: sumTy})
		} else {
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.intOp(0, sumTy), Type: sumTy})
		}
		fb.runCustomIterLoop(iterP, nextFn, nextSelf, nextSub, stages, sumTy, pos, func(item Operand, stepBB, exitBB BlockID) {
			if item.Type() != nil && item.Type().Kind == TyRef {
				item = fb.coerce(item, item.Type().Elem)
			}
			if want == nil && item.Type() != nil && !TypeEq(acc.Type, item.Type()) {
				acc.Type = item.Type()
				fb.fn.Locals[acc.Local].Type = acc.Type
			}
			nv := fb.newTemp(acc.Type)
			fb.emitAssign(nv, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: acc}, Right: fb.coerce(item, acc.Type), Type: acc.Type})
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nv}, Type: acc.Type})
		})
		return Operand{Kind: OpCopy, Place: acc}, true
	case "for_each":
		fb.runCustomIterLoop(iterP, nextFn, nextSelf, nextSub, stages, nil, pos, func(item Operand, stepBB, exitBB BlockID) {
			fb.applyMapper(arg, item, UnitTy, pos)
		})
		return fb.unitOp(), true
	case "fold":
		initOp := fb.lowerExpr(initExpr, want)
		acc := fb.newTemp(initOp.Type())
		fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: initOp, Type: acc.Type})
		fb.runCustomIterLoop(iterP, nextFn, nextSelf, nextSub, stages, nil, pos, func(item Operand, stepBB, exitBB BlockID) {
			var nextVal Operand
			if cl, isCl := unwrapParens(arg).(*syntax.ClosureExpr); isCl {
				nextVal = fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: acc}, item}, acc.Type)
			} else {
				nextVal = Operand{Kind: OpCopy, Place: acc}
			}
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.coerce(nextVal, acc.Type), Type: acc.Type})
		})
		return Operand{Kind: OpCopy, Place: acc}, true
	case "find":
		initOptTy := &Type{Kind: TyOption, Elem: I32Ty}
		res := fb.newTemp(initOptTy)
		initBlock := fb.cur
		initStmtIdx := len(fb.fn.Blocks[initBlock].Stmts)
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: initOptTy})
		fb.runCustomIterLoop(iterP, nextFn, nextSelf, nextSub, stages, nil, pos, func(item Operand, stepBB, exitBB BlockID) {
			if item.Type() != nil && !TypeEq(res.Type.Elem, item.Type()) {
				optT := &Type{Kind: TyOption, Elem: item.Type()}
				res.Type = optT
				fb.fn.Locals[res.Local].Type = optT
				fb.fn.Blocks[initBlock].Stmts[initStmtIdx].Place.Type = optT
				fb.fn.Blocks[initBlock].Stmts[initStmtIdx].Rvalue.Type = optT
			}
			refItem := fb.refOfPlace(fb.toPlace(item), false)
			pred := fb.applyMapper(arg, Operand{Kind: OpCopy, Place: refItem}, BoolTy, pos)
			foundBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: foundBB}}, Otherwise: stepBB})
			fb.cur = foundBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{item}, Type: res.Type})
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
		})
		return Operand{Kind: OpCopy, Place: res}, true
	case "position":
		optT := &Type{Kind: TyOption, Elem: UsizeTy}
		res := fb.newTemp(optT)
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: optT})
		idx := fb.newTemp(UsizeTy)
		fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
		fb.runCustomIterLoop(iterP, nextFn, nextSelf, nextSub, stages, nil, pos, func(item Operand, stepBB, exitBB BlockID) {
			pred := fb.applyMapper(arg, item, BoolTy, pos)
			foundBB := fb.newBlock()
			incBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: foundBB}}, Otherwise: incBB})
			fb.cur = foundBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: idx}}, Type: optT})
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = incBB
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
		})
		return Operand{Kind: OpCopy, Place: res}, true
	case "any", "all":
		isAny := mode == "any"
		res := fb.newTemp(BoolTy)
		fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(!isAny), Type: BoolTy})
		fb.runCustomIterLoop(iterP, nextFn, nextSelf, nextSub, stages, nil, pos, func(item Operand, stepBB, exitBB BlockID) {
			pred := fb.applyMapper(arg, item, BoolTy, pos)
			hitBB := fb.newBlock()
			if isAny {
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: hitBB}}, Otherwise: stepBB})
			} else {
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: stepBB}}, Otherwise: hitBB})
			}
			fb.cur = hitBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(isAny), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
		})
		return Operand{Kind: OpCopy, Place: res}, true
	}
	return Operand{}, false
}
