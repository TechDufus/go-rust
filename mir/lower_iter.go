package mir

import (
	"fmt"
	"strings"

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
		if mc.Method == "take" && isCycleCall(mc.Recv) {
			// `src.cycle().take(n)` is the (finite) source itself.
			break
		}
		switch mc.Method {
		case "map", "filter", "filter_map", "take_while", "flat_map", "take", "skip":
			if len(mc.Args) == 1 {
				if _, _, isRep := repeatTakeParts(mc); isRep {
					// `repeat(x).take(n)` is the (finite) source itself.
					break
				}
				rev = append(rev, iterStage{kind: mc.Method, arg: mc.Args[0]})
				cur = unwrapParens(mc.Recv)
				continue
			}
		case "cloned", "copied", "enumerate", "rev", "by_ref":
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

// iterProducingMethods return iterators (which MIR may materialize as a Vec).
var iterProducingMethods = map[string]bool{
	"iter": true, "iter_mut": true, "into_iter": true, "drain": true,
	"lines": true, "split": true, "rsplit": true, "splitn": true, "rsplitn": true,
	"split_whitespace": true, "split_ascii_whitespace": true, "split_terminator": true,
	"split_inclusive": true, "rsplit_terminator": true, "encode_utf16": true, "chars": true, "bytes": true, "char_indices": true,
	"matches": true, "keys": true, "values": true, "windows": true, "chunks": true,
	"map": true, "filter": true, "filter_map": true, "flat_map": true, "flatten": true,
	"take": true, "skip": true, "take_while": true, "skip_while": true, "step_by": true,
	"rev": true, "cloned": true, "copied": true, "enumerate": true, "zip": true,
	"chain": true, "peekable": true, "inspect": true,
}

// isIterChainExpr reports whether e is a method call producing an iterator
// (`s.lines()`, `v.iter().map(f)`), as opposed to a collection.
func isIterChainExpr(e syntax.Expr) bool {
	mc, ok := unwrapParens(e).(*syntax.MethodCallExpr)
	return ok && iterProducingMethods[mc.Method]
}

// isUnnamedTemp reports whether p is a whole compiler temporary (not a user
// variable or a projection into one): a materialized iterator it may consume.
func (fb *fnBuilder) isUnnamedTemp(p Place) bool {
	return len(p.Projs) == 0 && int(p.Local) < len(fb.fn.Locals) && fb.fn.Locals[p.Local].Name == ""
}

// lowerStepBy lowers `it.step_by(n)` into a Vec of every n-th item: it is a
// range or user iterator (collected first) or an iterator MIR holds as a
// Vec. Items not taken are dropped; n == 0 panics as in std.
func (fb *fnBuilder) lowerStepBy(base Place, bty *Type, e *syntax.MethodCallExpr) (Operand, bool) {
	var src Place
	switch {
	case bty.Kind == TyVec:
		src = base
	case bty.Kind == TyStruct:
		if v, ok := fb.rangeToVec(base, bty); ok {
			src = v
			break
		}
		col, ok := fb.lowerCustomIterCollect(base, nil, nil, e.Pos)
		if !ok || col.Type() == nil || col.Type().Kind != TyVec || col.Type().Elem == nil {
			return Operand{}, false
		}
		src = fb.toPlace(col)
	default:
		return Operand{}, false
	}
	elemTy := src.Type.Elem
	step := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
	zero := fb.newTemp(BoolTy)
	fb.emitAssign(zero, Rvalue{Kind: RvBinary, Op: "==", Left: step, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
	panicBB, okBB := fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: zero}, Targets: []SwitchTarget{{Value: 1, Target: panicBB}}, Otherwise: okBB})
	fb.cur = panicBB
	fb.terminate(Terminator{Kind: TermPanic, PanicMsg: fb.strOp("assertion failed: step != 0")})
	fb.cur = okBB

	vt := &Type{Kind: TyVec, Elem: elemTy}
	out := fb.newTemp(vt)
	fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: src, Type: UsizeTy})
	idx := fb.newTemp(UsizeTy)
	fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
	next := fb.newTemp(UsizeTy)
	fb.emitAssign(next, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
	condBB, bodyBB, takeBB, skipBB, stepBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = condBB
	more := fb.newTemp(BoolTy)
	fb.emitAssign(more, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idx}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: more}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
	fb.cur = bodyBB
	elP := Place{Local: src.Local, Projs: append(append([]Projection{}, src.Projs...), Projection{Kind: ProjIndex, IndexLocal: idx.Local, Type: elemTy}), Type: elemTy}
	hit := fb.newTemp(BoolTy)
	fb.emitAssign(hit, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: idx}, Right: Operand{Kind: OpCopy, Place: next}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hit}, Targets: []SwitchTarget{{Value: 1, Target: takeBB}}, Otherwise: skipBB})
	fb.cur = takeBB
	fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(out, true)}, {Kind: OpCopy, Place: elP}}, Type: UnitTy})
	nn := fb.newTemp(UsizeTy)
	fb.emitAssign(nn, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: next}, Right: step, Type: UsizeTy})
	fb.emitAssign(next, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nn}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
	fb.cur = skipBB
	if fb.l.needsDrop(elemTy) {
		fb.emitDropPlace(elP)
	}
	fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
	fb.cur = stepBB
	ni := fb.newTemp(UsizeTy)
	fb.emitAssign(ni, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: ni}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = exitBB
	// Every item moved out or dropped: only the buffer is left.
	fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_free_buffer", Elems: []Operand{{Kind: OpCopy, Place: src}}, Type: UnitTy})
	fb.markMoved(Operand{Kind: OpCopy, Place: src})
	return Operand{Kind: OpCopy, Place: out}, true
}

// lowerRangeNext lowers `next()` / `next_back()` on a std integer `Range`
// or `RangeInclusive` place: yield the front (back) bound and step it, the
// inclusive form setting `exhausted` once its last item is taken.
func (fb *fnBuilder) lowerRangeNext(base Place, bty *Type, back bool) (Operand, bool) {
	td := fb.l.structDefs[bty.Name]
	if td == nil || td.Mod == nil || td.Mod.Crate != fb.l.cp.Std || (td.Name != "Range" && td.Name != "RangeInclusive") {
		return Operand{}, false
	}
	st := fb.l.structMap[bty.Name]
	inclusive := td.Name == "RangeInclusive"
	if st == nil || len(st.Fields) < 2 || (inclusive && len(st.Fields) < 3) || st.Fields[0].Type == nil || !(st.Fields[0].Type.IsInt() || st.Fields[0].Type.Kind == TyChar) {
		return Operand{}, false
	}
	it := st.Fields[0].Type
	field := func(i int) Place {
		f := st.Fields[i]
		return Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: f.Name, Type: f.Type}), Type: f.Type}
	}
	start, end := field(0), field(1)
	ot := &Type{Kind: TyOption, Elem: it}
	res := fb.newTemp(ot)
	someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
	cmpOp := "<"
	if inclusive {
		cmpOp = "<="
	}
	cond := fb.newTemp(BoolTy)
	fb.emitAssign(cond, Rvalue{Kind: RvBinary, Op: cmpOp, Left: Operand{Kind: OpCopy, Place: start}, Right: Operand{Kind: OpCopy, Place: end}, Type: BoolTy})
	if inclusive {
		live := fb.newTemp(BoolTy)
		fb.emitAssign(live, Rvalue{Kind: RvUnary, Op: "!", Left: Operand{Kind: OpCopy, Place: field(2)}, Type: BoolTy})
		both := fb.newTemp(BoolTy)
		fb.emitAssign(both, Rvalue{Kind: RvBinary, Op: "&", Left: Operand{Kind: OpCopy, Place: cond}, Right: Operand{Kind: OpCopy, Place: live}, Type: BoolTy})
		cond = both
	}
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cond}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})

	fb.cur = someBB
	step := func(p Place, op string) {
		fb.emitAssign(p, Rvalue{Kind: RvBinary, Op: op, Left: Operand{Kind: OpCopy, Place: p}, Right: fb.intOp(1, it), Type: it})
		if it.Kind != TyChar {
			return
		}
		// char ranges skip the surrogate gap (U+D800..=U+DFFF).
		gap, onto := uint64(0xD800), uint64(0xE000)
		if op == "-" {
			gap, onto = 0xDFFF, 0xD7FF
		}
		hit := fb.newTemp(BoolTy)
		fb.emitAssign(hit, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: p}, Right: Operand{Kind: OpConst, Const: ConstVal{Kind: ConstChar, Type: CharTy, Char: rune(gap)}}, Type: BoolTy})
		fixBB, okBB := fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hit}, Targets: []SwitchTarget{{Value: 1, Target: fixBB}}, Otherwise: okBB})
		fb.cur = fixBB
		fb.emitAssign(p, Rvalue{Kind: RvUse, Left: Operand{Kind: OpConst, Const: ConstVal{Kind: ConstChar, Type: CharTy, Char: rune(onto)}}, Type: it})
		fb.terminate(Terminator{Kind: TermGoto, Target: okBB})
		fb.cur = okBB
	}
	v := fb.newTemp(it)
	switch {
	case !inclusive && !back:
		fb.emitAssign(v, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: start}, Type: it})
		step(start, "+")
	case !inclusive:
		step(end, "-")
		fb.emitAssign(v, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: end}, Type: it})
	default:
		src := start
		if back {
			src = end
		}
		fb.emitAssign(v, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: src}, Type: it})
		more := fb.newTemp(BoolTy)
		fb.emitAssign(more, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: start}, Right: Operand{Kind: OpCopy, Place: end}, Type: BoolTy})
		stepBB, lastBB, doneBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: more}, Targets: []SwitchTarget{{Value: 1, Target: stepBB}}, Otherwise: lastBB})
		fb.cur = stepBB
		if back {
			step(end, "-")
		} else {
			step(start, "+")
		}
		fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
		fb.cur = lastBB
		fb.emitAssign(field(2), Rvalue{Kind: RvUse, Left: fb.boolOp(true), Type: BoolTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
		fb.cur = doneBB
	}
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: v}}, Type: ot})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})

	fb.cur = noneBB
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = joinBB
	return Operand{Kind: OpCopy, Place: res}, true
}

// lowerRangeLen lowers ExactSizeIterator::len of an integer `Range` /
// `RangeInclusive`: the count of items left, computed in u64 so a signed
// range spanning its type's width does not overflow.
func (fb *fnBuilder) lowerRangeLen(base Place, bty *Type) (Operand, bool) {
	td := fb.l.structDefs[bty.Name]
	if td == nil || td.Mod == nil || td.Mod.Crate != fb.l.cp.Std || (td.Name != "Range" && td.Name != "RangeInclusive") {
		return Operand{}, false
	}
	st := fb.l.structMap[bty.Name]
	inclusive := td.Name == "RangeInclusive"
	if st == nil || len(st.Fields) < 2 || (inclusive && len(st.Fields) < 3) || st.Fields[0].Type == nil || !st.Fields[0].Type.IsInt() {
		return Operand{}, false
	}
	field := func(i int) Operand {
		f := st.Fields[i]
		return Operand{Kind: OpCopy, Place: Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: f.Name, Type: f.Type}), Type: f.Type}}
	}
	start, end := field(0), field(1)
	res := fb.newTemp(UsizeTy)
	fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
	cmpOp := "<"
	if inclusive {
		cmpOp = "<="
	}
	live := fb.newTemp(BoolTy)
	fb.emitAssign(live, Rvalue{Kind: RvBinary, Op: cmpOp, Left: start, Right: end, Type: BoolTy})
	if inclusive {
		notDone := fb.newTemp(BoolTy)
		fb.emitAssign(notDone, Rvalue{Kind: RvUnary, Op: "!", Left: field(2), Type: BoolTy})
		both := fb.newTemp(BoolTy)
		fb.emitAssign(both, Rvalue{Kind: RvBinary, Op: "&&", Left: Operand{Kind: OpCopy, Place: live}, Right: Operand{Kind: OpCopy, Place: notDone}, Type: BoolTy})
		live = both
	}
	countBB, joinBB := fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: live}, Targets: []SwitchTarget{{Value: 1, Target: countBB}}, Otherwise: joinBB})
	fb.cur = countBB
	wide := func(op Operand) Operand {
		t := fb.newTemp(U64Ty)
		fb.emitAssign(t, Rvalue{Kind: RvCast, Left: op, CastTy: U64Ty, Type: U64Ty})
		return Operand{Kind: OpCopy, Place: t}
	}
	diff := fb.newTemp(U64Ty)
	fb.emitAssign(diff, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_sub", Elems: []Operand{wide(end), wide(start)}, Type: U64Ty})
	n := Operand{Kind: OpCopy, Place: diff}
	if inclusive {
		inc := fb.newTemp(U64Ty)
		fb.emitAssign(inc, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_add", Elems: []Operand{n, fb.intOp(1, U64Ty)}, Type: U64Ty})
		n = Operand{Kind: OpCopy, Place: inc}
	}
	fb.emitAssign(res, Rvalue{Kind: RvCast, Left: n, CastTy: UsizeTy, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = joinBB
	return Operand{Kind: OpCopy, Place: res}, true
}

// rangeToVec materializes a std integer `Range` / `RangeInclusive` value
// (base, of type bty) into a Vec of its items. ok is false for other types.
func (fb *fnBuilder) rangeToVec(base Place, bty *Type) (Place, bool) {
	td := fb.l.structDefs[bty.Name]
	if td == nil || td.Mod == nil || td.Mod.Crate != fb.l.cp.Std || (td.Name != "Range" && td.Name != "RangeInclusive") {
		return Place{}, false
	}
	st := fb.l.structMap[bty.Name]
	if st == nil || len(st.Fields) < 2 || st.Fields[0].Type == nil || !st.Fields[0].Type.IsInt() {
		return Place{}, false
	}
	inclusive := td.Name == "RangeInclusive"
	it := st.Fields[0].Type
	field := func(i int) Place {
		f := st.Fields[i]
		return Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: f.Name, Type: f.Type}), Type: f.Type}
	}
	cur := fb.newTemp(it)
	fb.emitAssign(cur, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: field(0)}, Type: it})
	end := fb.newTemp(it)
	fb.emitAssign(end, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: field(1)}, Type: it})
	vt := &Type{Kind: TyVec, Elem: it}
	out := fb.newTemp(vt)
	fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
	condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
	if inclusive {
		// An exhausted inclusive range yields nothing.
		ex := fb.newTemp(BoolTy)
		fb.emitAssign(ex, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: field(2)}, Type: BoolTy})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: ex}, Targets: []SwitchTarget{{Value: 1, Target: exitBB}}, Otherwise: condBB})
	} else {
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	}
	fb.cur = condBB
	op := "<"
	if inclusive {
		op = "<="
	}
	more := fb.newTemp(BoolTy)
	fb.emitAssign(more, Rvalue{Kind: RvBinary, Op: op, Left: Operand{Kind: OpCopy, Place: cur}, Right: Operand{Kind: OpCopy, Place: end}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: more}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
	fb.cur = bodyBB
	fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(out, true)}, {Kind: OpCopy, Place: cur}}, Type: UnitTy})
	if inclusive {
		// `start..=MAX` must stop at end without overflowing.
		last := fb.newTemp(BoolTy)
		fb.emitAssign(last, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: cur}, Right: Operand{Kind: OpCopy, Place: end}, Type: BoolTy})
		incBB := fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: last}, Targets: []SwitchTarget{{Value: 1, Target: exitBB}}, Otherwise: incBB})
		fb.cur = incBB
	}
	nx := fb.newTemp(it)
	fb.emitAssign(nx, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: cur}, Right: fb.intOp(1, it), Type: it})
	fb.emitAssign(cur, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nx}, Type: it})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = exitBB
	return out, true
}

// rangeValueBounds lowers e when it is a std integer `Range` /
// `RangeInclusive` value (`span.clone()`) and returns its start and end as
// usize operands; ok is false for other expressions.
func (fb *fnBuilder) rangeValueBounds(e syntax.Expr) (lo, hi Operand, inclusive, ok bool) {
	p := fb.toPlace(fb.lowerExpr(e, nil))
	for p.Type != nil && p.Type.Kind == TyRef {
		p = fb.derefPlace(p)
	}
	if p.Type == nil || p.Type.Kind != TyStruct {
		return Operand{}, Operand{}, false, false
	}
	td := fb.l.structDefs[p.Type.Name]
	if td == nil || td.Mod == nil || td.Mod.Crate != fb.l.cp.Std || (td.Name != "Range" && td.Name != "RangeInclusive") {
		return Operand{}, Operand{}, false, false
	}
	st := fb.l.structMap[p.Type.Name]
	if st == nil || len(st.Fields) < 2 || st.Fields[0].Type == nil || !st.Fields[0].Type.IsInt() {
		return Operand{}, Operand{}, false, false
	}
	field := func(i int) Operand {
		f := st.Fields[i]
		fp := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: f.Name, Type: f.Type}), Type: f.Type}
		return fb.coerce(Operand{Kind: OpCopy, Place: fp}, UsizeTy)
	}
	return field(0), field(1), td.Name == "RangeInclusive", true
}

// iterLocalByMutRef returns the place of `it` when e is `&mut it` and it is
// an iterator local (see fnBuilder.iterLocals).
func (fb *fnBuilder) iterLocalByMutRef(e syntax.Expr) (Place, bool) {
	re, ok := unwrapParens(e).(*syntax.RefExpr)
	if !ok || !re.Mut || fb.iterLocals == nil {
		return Place{}, false
	}
	pe, ok := unwrapParens(re.X).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 {
		return Place{}, false
	}
	p, found := fb.lookupVarPlace(pe.Path.Segments[0].Name)
	if !found || len(p.Projs) != 0 || !fb.iterLocals[p.Local] || p.Type == nil || p.Type.Kind != TyVec {
		return Place{}, false
	}
	return p, true
}

// resolveIterSource lowers a root iterator source (Vec/Slice/Array/HashSet/str.lines()/str.chars())
// into a sliceable/indexable collection Place plus yield-by-ref flags.
// derefRefsAndGuards derefs p through references and lock guards
// (`m.lock().unwrap().iter()` iterates the guarded collection).
func (fb *fnBuilder) derefRefsAndGuards(p Place) Place {
	for p.Type != nil && (p.Type.Kind == TyRef || p.Type.Kind == TyMutexGuard || p.Type.Kind == TyRwGuard) {
		p = fb.derefPlace(p)
	}
	return p
}

func (fb *fnBuilder) resolveIterSource(src syntax.Expr) (base Place, yieldRef bool, yieldMut bool, ok bool) {
	defer func() {
		if ok && !yieldRef && base.Type != nil && (base.Type.Kind == TyVec || base.Type.Kind == TyArray) {
			fb.markMoved(Operand{Kind: OpCopy, Place: base})
		}
	}()
	src = unwrapParens(src)
	if mc, isMC := src.(*syntax.MethodCallExpr); isMC && mc.Method == "zip" {
		v := fb.lowerMethodCall(mc, nil)
		return fb.toPlace(v), false, false, true
	}
	if mc, isMC := src.(*syntax.MethodCallExpr); isMC {
		switch mc.Method {
		case "lines", "chars", "split_whitespace", "split":
			if (mc.Method == "split") == (len(mc.Args) == 1) && len(mc.Args) <= 1 {
				// std's versions materialize to a Vec; a user method of the
				// same name (e.g. Cursor::lines) returns its own iterator.
				p := fb.toPlace(fb.lowerMethodCall(mc, nil))
				return p, false, false, isIndexableColl(p.Type)
			}
		case "iter":
			if len(mc.Args) == 0 {
				p := fb.derefRefsAndGuards(fb.lowerPlace(mc.Recv))
				if isIndexableColl(p.Type) {
					return p, true, false, true
				}
			}
		case "iter_mut":
			if len(mc.Args) == 0 {
				p := fb.derefRefsAndGuards(fb.lowerPlace(mc.Recv))
				if isIndexableColl(p.Type) {
					return p, true, true, true
				}
			}
		case "into_iter":
			if len(mc.Args) == 0 {
				// `(&v).into_iter()` / `slice.into_iter()` yield references.
				var rp Place
				if h := fb.ownedSourceHint(mc.Recv); h != nil {
					rp = fb.toPlace(fb.lowerExpr(mc.Recv, h))
				} else {
					rp = fb.lowerPlace(mc.Recv)
				}
				p := fb.derefPlaceIfRef(rp)
				if isIndexableColl(p.Type) {
					if rp.Type != nil && rp.Type.Kind == TyRef {
						return p, true, rp.Type.Mut, true
					}
					return p, p.Type.Kind == TySlice, p.Type.Kind == TySlice && p.Type.Mut, true
				}
				if len(rp.Projs) == 0 && !isPlaceExpr(mc.Recv) {
					// The receiver is evaluated already (`side().into_iter()`):
					// call into_iter on that value, not on a second evaluation.
					synName := fmt.Sprintf("__gr_iter_src_%d", rp.Local)
					fb.pushScope()
					fb.bindName(synName, rp.Local)
					res := fb.lowerMethodCall(&syntax.MethodCallExpr{
						ExprBase: mc.ExprBase,
						Recv:     &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: synName}}}},
						Method:   mc.Method,
					}, nil)
					fb.popScope()
					return fb.iterSourceTail(fb.toPlace(res))
				}
			}
		}
	}
	if re, isRef := src.(*syntax.RefExpr); isRef {
		p := fb.derefPlaceIfRef(fb.lowerPlace(re.X))
		if isIndexableColl(p.Type) {
			return p, true, re.Mut, true
		}
		if p.Type != nil && p.Type.Kind == TyHashSet {
			return fb.sortedSetView(p, true), false, false, true
		}
	}
	if rng, isRng := src.(*syntax.RangeExpr); isRng && rng.Lo != nil && rng.Hi != nil {
		// `(0..5).map(|i| ..)`: an unsuffixed bound takes the type the checker
		// settled from later uses (`Vec<u64>` of the results), not i32.
		var loHint *Type
		if t := fb.l.inferredExpr(fb.def, rng.Lo, fb.tyArgs); t != nil && t.IsInt() {
			loHint = t
		}
		lo := fb.lowerExpr(rng.Lo, loHint)
		hi := fb.lowerExpr(rng.Hi, lo.Type())
		elemTy := lo.Type()
		if lo.Kind == OpConst && hi.Type() != nil && hi.Type().IsInt() && !TypeEq(lo.Type(), hi.Type()) {
			elemTy = hi.Type()
		}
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
		if rng.Inclusive {
			// `0u8..=255`: the last item is the type's MAX, so stop there
			// rather than step past it (which overflows).
			atEnd := fb.newTemp(BoolTy)
			fb.emitAssign(atEnd, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: cur}, Right: hi, Type: BoolTy})
			stepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: atEnd}, Targets: []SwitchTarget{{Value: 1, Target: exitBB}}, Otherwise: stepBB})
			fb.cur = stepBB
		}
		nxt := fb.newTemp(elemTy)
		fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: cur}, Right: fb.intOp(1, elemTy), Type: elemTy})
		fb.emitAssign(cur, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: elemTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
		fb.cur = exitBB
		return vecP, false, false, true
	}
	return fb.iterSourceTail(fb.lowerPlace(src))
}

// iterSourceTail classifies p, an evaluated iterator source, as resolveIterSource does.
func (fb *fnBuilder) iterSourceTail(p Place) (base Place, yieldRef bool, yieldMut bool, ok bool) {
	if p.Type != nil && p.Type.Kind == TyRef && isIndexableColl(p.Type.Elem) {
		return fb.derefPlace(p), true, p.Type.Mut, true
	}
	if isIndexableColl(p.Type) {
		return p, p.Type.Kind == TySlice, p.Type.Mut, true
	}
	if p.Type != nil && p.Type.Kind == TyRef && p.Type.Elem != nil && p.Type.Elem.Kind == TyHashSet {
		return fb.sortedSetView(fb.derefPlace(p), true), false, false, true
	}
	if p.Type != nil && p.Type.Kind == TyHashSet {
		return fb.sortedSetView(p, false), false, false, true
	}
	// An integer `Range` value (`r.clone().map(f).collect()` with r a binding
	// or field): its items, materialized.
	if p.Type != nil && p.Type.Kind == TyStruct {
		if vp, ok := fb.rangeToVec(p, p.Type); ok {
			return vp, false, false, true
		}
	}
	// An `impl Iterator` / `Box<dyn Iterator>` source (`f().map(g).collect()`):
	// run it through its vtable `next` into a Vec first.
	if dp := fb.derefRefsAndGuards(p); dp.Type != nil && dp.Type.Kind == TyDynTrait {
		if vp, ok := fb.drainDynIter(dp); ok {
			return vp, false, false, true
		}
	}
	return p, false, false, false
}

// ownedSourceHint is the type wanted of an owned pipeline source when the
// collect target fixed the items (fb.iterItemHint): `Some(x)` is Option<A>,
// `vec![..]` Vec<A>, an array literal [A; N].
func (fb *fnBuilder) ownedSourceHint(e syntax.Expr) *Type {
	a := fb.iterItemHint
	if a == nil {
		return nil
	}
	switch x := unwrapParens(e).(type) {
	case *syntax.CallExpr:
		if pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "Some" && len(x.Args) == 1 {
			return &Type{Kind: TyOption, Elem: a}
		}
	case *syntax.MacroExpr:
		if x.Mac != nil && x.Mac.Path != nil && len(x.Mac.Path.Segments) > 0 && x.Mac.Path.Segments[len(x.Mac.Path.Segments)-1].Name == "vec" {
			return &Type{Kind: TyVec, Elem: a}
		}
	case *syntax.ArrayExpr:
		return &Type{Kind: TyArray, Elem: a, Len: int64(len(x.Elems))}
	}
	return nil
}

// collectItemHint is the item type A of `impl FromIterator<A> for C` when
// want is such a user collection C and stages keep the source's item type.
// With several impls (syn's Punctuated collects T and Pair<T, P>), the one
// whose A is the nominal type the source's first item constructs is chosen.
func (fb *fnBuilder) collectItemHint(want *Type, root syntax.Expr, stages []iterStage) *Type {
	if want == nil || (want.Kind != TyStruct && want.Kind != TyEnum) {
		return nil
	}
	for _, st := range stages {
		switch st.kind {
		case "into_iter", "filter", "take", "skip", "take_while", "skip_while", "rev", "peekable", "fuse", "inspect", "step_by":
		default:
			return nil
		}
	}
	var cands []*Type
	for _, tr := range fb.l.allTraits {
		if tr.Name != "FromIterator" {
			continue
		}
		for _, im := range tr.Impls {
			if im.TraitPath == nil || im.Item == nil || len(im.TraitPath.Segments) == 0 {
				continue
			}
			sub, ok := fb.l.matchImplSelf(im, want)
			if !ok {
				continue
			}
			ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
			if ga == nil || len(ga.Args) != 1 || ga.Args[0].Type == nil {
				continue
			}
			gset := map[string]bool{}
			for _, gp := range im.Item.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					gset[gp.Name] = true
				}
			}
			if mentionsUnboundParam(ga.Args[0].Type, gset, sub) {
				continue
			}
			if a := fb.l.resolveType(ga.Args[0].Type, im.Mod, want, sub); a != nil && a.Kind != TyUnit {
				cands = append(cands, a)
			}
		}
	}
	if len(cands) == 1 {
		return cands[0]
	}
	head := fb.sourceItemHead(root)
	if head == "" {
		return nil
	}
	var pick *Type
	for _, a := range cands {
		name := ""
		if a.Kind == TyEnum {
			if ed := fb.l.enumDefs[a.Name]; ed != nil {
				name = ed.Name
			}
		} else if a.Kind == TyStruct {
			if sd := fb.l.structDefs[a.Name]; sd != nil {
				name = sd.Name
			}
		}
		if name == head {
			if pick != nil {
				return nil
			}
			pick = a
		}
	}
	return pick
}

// sourceItemHead names the type the first item of an owned source literal
// constructs (`Some(Pair::End(x))`, `[Pair::End(x), ..]` -> "Pair"), or "".
func (fb *fnBuilder) sourceItemHead(root syntax.Expr) string {
	if mc, ok := unwrapParens(root).(*syntax.MethodCallExpr); ok && mc.Method == "into_iter" {
		root = mc.Recv
	}
	var item syntax.Expr
	switch x := unwrapParens(root).(type) {
	case *syntax.CallExpr:
		if pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "Some" && len(x.Args) == 1 {
			item = x.Args[0]
		}
	case *syntax.ArrayExpr:
		if len(x.Elems) > 0 {
			item = x.Elems[0]
		}
	}
	var p *syntax.Path
	switch x := unwrapParens(item).(type) {
	case *syntax.CallExpr:
		if pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr); ok {
			p = pe.Path
		}
	case *syntax.PathExpr:
		p = x.Path
	}
	if p == nil {
		return ""
	}
	switch d := fb.l.cp.ResolveValue(p, fb.mod).(type) {
	case *interp.VariantDef:
		if d.Def != nil {
			return d.Def.Name
		}
	case *interp.TypeDef:
		return d.Name
	}
	return ""
}

func isIndexableColl(t *Type) bool {
	if t == nil {
		return false
	}
	return t.Kind == TyVec || t.Kind == TySlice || t.Kind == TyArray
}

// byRefStdRoot returns the place of a std iterator (slice / vec / range
// iterator held in a local or field) that a chain borrows with `by_ref()`:
// the chain must pull from it lazily (see resolveLoopIter), not materialize
// a copy, so the items it does not take stay in it.
func (fb *fnBuilder) byRefStdRoot(root syntax.Expr, stages []iterStage) (Place, bool) {
	if !hasByRefStage(stages) {
		return Place{}, false
	}
	switch unwrapParens(root).(type) {
	case *syntax.PathExpr, *syntax.FieldExpr:
	default:
		return Place{}, false
	}
	p := fb.derefRefsAndGuards(fb.lowerPlace(root))
	if !fb.isStdIterPlace(p.Type) {
		return Place{}, false
	}
	return p, true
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
	if p, ok := fb.byRefStdRoot(root, stages); ok {
		return fb.lowerCustomIterCollect(p, stages, want, pos)
	}
	savedHint := fb.iterItemHint
	fb.iterItemHint = fb.collectItemHint(want, root, stages)
	base, yieldRef, yieldMut, ok := fb.resolveIterSource(root)
	fb.iterItemHint = savedHint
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

	// `collect::<Result<ShortBoxSlice<_>, _>>()`: a user FromIterator type
	// collects through a Vec, converted by its from_iter once all items are in.
	isRes := want != nil && want.Kind == TyResult && want.Ok != nil && (want.Ok.Kind == TyVec || want.Ok.Kind == TyString || fb.isUserCollection(want.Ok))
	isOpt := want != nil && want.Kind == TyOption && want.Elem != nil && (want.Elem.Kind == TyVec || want.Elem.Kind == TyString || fb.isUserCollection(want.Elem))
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
	hasConcreteElem := false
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
		// No item hint: a String collects char, &str or String items.
	} else {
		elemT := srcElem
		// A Box<[T]> target is a slice in MIR: its element types the items too.
		hasConcreteElem = innerWant != nil && (innerWant.Kind == TyVec || innerWant.Kind == TySlice) && innerWant.Elem != nil && innerWant.Elem.Kind != TyUnit && !isDefaultGenericTy(innerWant)
		if hasConcreteElem {
			elemT = innerWant.Elem
		}
		vt := &Type{Kind: TyVec, Elem: elemT}
		acc = fb.newTemp(vt)
		accInitBlock = fb.cur
		accInitIdx = len(fb.fn.Blocks[fb.cur].Stmts)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
		if hasConcreteElem {
			outHint = elemT
		}
	}
	if isRes && outHint != nil {
		outHint = &Type{Kind: TyResult, Ok: outHint, Err: want.Err}
	} else if isOpt && outHint != nil {
		outHint = &Type{Kind: TyOption, Elem: outHint}
	}
	var wrapRes Place
	var wrapFailed Place
	var wrapErrBB BlockID
	wrapErrIdx := -1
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
	// take_while over owned items that need drop: once it fails, the rest of
	// the source drops (rustc drops the inner iterator with them).
	var taking Place
	drain := !yieldRef && hasStageKind(active, "take_while") && fb.l.needsDrop(srcElem)
	if drain {
		taking = fb.newTemp(BoolTy)
		fb.emitAssign(taking, Rvalue{Kind: RvUse, Left: fb.boolOp(true), Type: BoolTy})
	}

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
	if drain {
		liveBB, restBB := fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: taking}, Targets: []SwitchTarget{{Value: 1, Target: liveBB}}, Otherwise: restBB})
		fb.cur = restBB
		fb.emitDropPlace(elemP)
		fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
		fb.cur = liveBB
	}
	item := Operand{Kind: OpCopy, Place: elemP}

	// Execute iterator stages sequentially. A flat_map followed by more
	// stages opens an inner loop and makes its step the stages' continue
	// target; the outer index step stays outerStepBB.
	outerStepBB := stepBB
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
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: fb.rejectTarget(item, stepBB)})
			fb.cur = keepBB
		case "take_while":
			refItem := fb.refOfPlace(fb.toPlace(item), false)
			pred := fb.applyMapper(st.arg, Operand{Kind: OpCopy, Place: refItem}, BoolTy, pos)
			keepBB := fb.newBlock()
			stopBB := fb.rejectTarget(item, exitBB)
			if drain {
				stopBB = fb.newBlock()
				saved := fb.cur
				fb.cur = stopBB
				if t := item.Type(); t != nil && t.Kind != TyRef && fb.l.needsDrop(t) {
					fb.emitDropPlace(fb.toPlace(item))
				}
				fb.emitAssign(taking, Rvalue{Kind: RvUse, Left: fb.boolOp(false), Type: BoolTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
				fb.cur = saved
			}
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: stopBB})
			fb.cur = keepBB
		case "map":
			var mapHint *Type
			if si == len(active)-1 {
				mapHint = outHint
			}
			item = fb.applyMapper(st.arg, item, mapHint, pos)
		case "filter_map":
			var fmHint *Type
			if si == len(active)-1 && outHint != nil {
				fmHint = &Type{Kind: TyOption, Elem: outHint}
			}
			mapped := fb.applyMapper(st.arg, item, fmHint, pos)
			mp := fb.toPlace(mapped)
			if mp.Type != nil && mp.Type.Kind == TyOption {
				someBB := fb.newBlock()
				disc2 := fb.newTemp(I32Ty)
				fb.emitAssign(disc2, Rvalue{Kind: RvDiscriminant, Place: mp, Type: I32Ty})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc2}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: stepBB})
				fb.cur = someBB
				valF2 := Place{Local: mp.Local, Projs: append(append([]Projection{}, mp.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: mp.Type.Elem}), Type: mp.Type.Elem}
				item = Operand{Kind: OpCopy, Place: valF2}
			} else {
				item = mapped
			}
		case "flat_map":
			subColl := fb.applyMapper(st.arg, item, nil, pos)
			subP := fb.toPlace(subColl)
			if subP.Type != nil && subP.Type.Kind == TyArray {
				// `flat_map(|r| r.0)` with an array result: its elements, moved
				// out bitwise through a slice view of the temporary.
				slTy := &Type{Kind: TyVec, Elem: subP.Type.Elem}
				sl := fb.placeAsSlice(subP, false)
				v := fb.newTemp(slTy)
				fb.emitAssign(v, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_to_vec", Elems: []Operand{sl}, Type: slTy})
				subP = v
			}
			switch {
			case subP.Type != nil && (subP.Type.Kind == TyStruct || subP.Type.Kind == TyEnum):
				// A user iterator (syn's `punctuated::Iter`): drained through
				// its `next` into a Vec.
				if col, ok := fb.lowerCustomIterCollect(subP, nil, nil, pos); ok {
					subP = fb.toPlace(col)
				}
			case subP.Type != nil && subP.Type.Kind == TyDynTrait:
				if vp, ok := fb.drainDynIter(subP); ok {
					subP = vp
				}
			}
			if subP.Type != nil && subP.Type.Kind == TyOption {
				// An Option yields its payload, as in filter_map.
				someBB := fb.newBlock()
				disc2 := fb.newTemp(I32Ty)
				fb.emitAssign(disc2, Rvalue{Kind: RvDiscriminant, Place: subP, Type: I32Ty})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc2}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: stepBB})
				fb.cur = someBB
				item = Operand{Kind: OpCopy, Place: Place{Local: subP.Local, Projs: append(append([]Projection{}, subP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: subP.Type.Elem}), Type: subP.Type.Elem}}
				continue
			}
			if subP.Type != nil && subP.Type.Kind == TyVec && si < len(active)-1 {
				// Later stages see each inner item: loop over the result, then
				// free its buffer (items moved out) and continue the outer loop.
				fb.markMoved(Operand{Kind: OpCopy, Place: subP})
				innerLen := fb.newTemp(UsizeTy)
				fb.emitAssign(innerLen, Rvalue{Kind: RvLen, Place: subP, Type: UsizeTy})
				innerIdx := fb.newTemp(UsizeTy)
				fb.emitAssign(innerIdx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				innerCond, innerBody, innerStep, innerDone := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermGoto, Target: innerCond})
				fb.cur = innerCond
				more := fb.newTemp(BoolTy)
				fb.emitAssign(more, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: innerIdx}, Right: Operand{Kind: OpCopy, Place: innerLen}, Type: BoolTy})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: more}, Targets: []SwitchTarget{{Value: 1, Target: innerBody}}, Otherwise: innerDone})
				fb.cur = innerDone
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_free_buffer", Elems: []Operand{{Kind: OpCopy, Place: subP}}, Type: UnitTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
				fb.cur = innerStep
				nxt := fb.newTemp(UsizeTy)
				fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: innerIdx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
				fb.emitAssign(innerIdx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: innerCond})
				fb.cur = innerBody
				elT := subP.Type.Elem
				item = Operand{Kind: OpCopy, Place: Place{Local: subP.Local, Projs: append(append([]Projection{}, subP.Projs...), Projection{Kind: ProjIndex, IndexLocal: innerIdx.Local, Type: elT}), Type: elT}}
				stepBB = innerStep
				continue
			}
			if subP.Type != nil && subP.Type.Kind == TyVec {
				if !hasConcreteElem && !TypeEq(acc.Type.Elem, subP.Type.Elem) {
					acc.Type = &Type{Kind: TyVec, Elem: subP.Type.Elem}
					fb.fn.Locals[acc.Local].Type = acc.Type
					if accInitIdx >= 0 {
						fb.fn.Blocks[accInitBlock].Stmts[accInitIdx].Place.Type = acc.Type
						fb.fn.Blocks[accInitBlock].Stmts[accInitIdx].Rvalue.Type = acc.Type
					}
				}
				refAcc := fb.refOfPlace(acc, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_extend", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, {Kind: OpCopy, Place: subP}}, Type: UnitTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
				goto finishLoop
			}
			// Never fall through with the outer item: that is wrong output.
			fb.fail(pos, "unsupported flat_map closure result %s in MIR", typeName(subP.Type))
		}
	}

	if isRes && item.Type() != nil && item.Type().Kind == TyResult && item.Type().Err != nil && item.Type().Err.Kind != TyUnit && (want.Err == nil || want.Err.Kind == TyUnit) {
		// `Result<_, _>` hint: the error type is the items'.
		want = &Type{Kind: TyResult, Ok: want.Ok, Err: item.Type().Err}
		wrapRes.Type = want
		fb.fn.Locals[wrapRes.Local].Type = want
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
		wrapErrBB = fb.cur
		wrapErrIdx = len(fb.fn.Blocks[fb.cur].Stmts)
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
		wrapErrBB = fb.cur
		wrapErrIdx = len(fb.fn.Blocks[fb.cur].Stmts)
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
		if !hasConcreteElem && item.Type() != nil && !TypeEq(acc.Type.Elem, item.Type()) {
			acc.Type = &Type{Kind: TyVec, Elem: item.Type()}
			fb.fn.Locals[acc.Local].Type = acc.Type
			if accInitIdx >= 0 {
				fb.fn.Blocks[accInitBlock].Stmts[accInitIdx].Place.Type = acc.Type
				fb.fn.Blocks[accInitBlock].Stmts[accInitIdx].Rvalue.Type = acc.Type
			}
			// The wanted Result/Option follows the Vec's new element type; a
			// user collection (`Result<Small<_>, _>`) keeps its own type.
			userOk := innerWant != nil && (innerWant.Kind == TyStruct || innerWant.Kind == TyEnum)
			if isRes && !userOk {
				want = &Type{Kind: TyResult, Ok: acc.Type, Err: want.Err}
				wrapRes.Type = want
				fb.fn.Locals[wrapRes.Local].Type = want
				if wrapErrIdx >= 0 {
					fb.fn.Blocks[wrapErrBB].Stmts[wrapErrIdx].Place.Type = want
					fb.fn.Blocks[wrapErrBB].Stmts[wrapErrIdx].Rvalue.Type = want
				}
			} else if isOpt && !userOk {
				want = &Type{Kind: TyOption, Elem: acc.Type}
				wrapRes.Type = want
				fb.fn.Locals[wrapRes.Local].Type = want
				if wrapErrIdx >= 0 {
					fb.fn.Blocks[wrapErrBB].Stmts[wrapErrIdx].Place.Type = want
					fb.fn.Blocks[wrapErrBB].Stmts[wrapErrIdx].Rvalue.Type = want
				}
			}
		}
		refAcc := fb.refOfPlace(acc, true)
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, fb.coerce(item, acc.Type.Elem)}, Type: UnitTy})
	}
	fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})

finishLoop:
	fb.cur = outerStepBB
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
		payload := fb.fromIterCollection(acc, innerWant, pos)
		if isRes {
			fb.emitAssign(wrapRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{payload}, Type: want})
		} else {
			fb.emitAssign(wrapRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{payload}, Type: want})
		}
		fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
		fb.cur = doneBB
		return Operand{Kind: OpCopy, Place: wrapRes}, true
	}
	return fb.fromIterCollection(acc, innerWant, pos), true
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
	if p, ok := fb.byRefStdRoot(root, stages); ok {
		return fb.lowerCustomIterForPlace(x, p, stages)
	}
	// A flat_map stage the index loop below cannot apply goes to the
	// general paths, decided before the source is lowered (once).
	for _, st := range stages {
		if st.kind == "flat_map" {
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
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: fb.rejectTarget(item, stepBB)})
			fb.cur = keepBB
		case "take_while":
			refItem := fb.refOfPlace(fb.toPlace(item), false)
			pred := fb.applyMapper(st.arg, Operand{Kind: OpCopy, Place: refItem}, BoolTy, x.Pos)
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: fb.rejectTarget(item, exitBB)})
			fb.cur = keepBB
		case "map":
			item = fb.applyMapper(st.arg, item, nil, x.Pos)
		case "filter_map":
			// `for r in v.iter().filter_map(&func)` (clap's
			// unroll_arg_requires): only the Some payloads reach the body.
			mp := fb.toPlace(fb.applyMapper(st.arg, item, nil, x.Pos))
			if mp.Type == nil || mp.Type.Kind != TyOption {
				fb.fail(x.Pos, "filter_map closure result %s is not an Option in MIR", typeName(mp.Type))
				return fb.unitOp(), true
			}
			someBB := fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: mp, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: stepBB})
			fb.cur = someBB
			item = Operand{Kind: OpCopy, Place: Place{Local: mp.Local, Projs: append(append([]Projection{}, mp.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: mp.Type.Elem}), Type: mp.Type.Elem}}
		}
	}

	fb.loops = append(fb.loops, loopTarget{dropDepth: len(fb.scopeDropVars), label: x.Label, continueBB: stepBB, breakBB: exitBB})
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
	if p, ok := fb.byRefStdRoot(root, stages); ok {
		return fb.lowerCustomIterTerminal(p, stages, "for_each", bodyFn, nil, UnitTy, pos)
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
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: fb.rejectTarget(item, stepBB)})
			fb.cur = keepBB
		case "take_while":
			pred := fb.applyMapper(st.arg, item, BoolTy, pos)
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: fb.rejectTarget(item, exitBB)})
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
	if p.Type.Kind == TyRef && p.Type.Elem != nil {
		if fn, st, sub := fb.l.lookupTraitMethod(p.Type.Elem, "Iterator", "next"); fn != nil {
			return p, fn, st, sub, true
		}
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

// resolveLoopIter is resolveCustomIter, plus a std iterator held in a place
// and borrowed by `by_ref()` (stages): such a chain pulls items lazily, so
// `it.by_ref().take(n)` leaves the rest in `it`. nextFn is nil for those.
func (fb *fnBuilder) resolveLoopIter(base Place, stages []iterStage, pos syntax.Pos) (Place, *interp.FnDef, *Type, map[string]*Type, bool) {
	if p, fn, st, sub, ok := fb.resolveCustomIter(base, pos); ok {
		return p, fn, st, sub, true
	}
	if hasByRefStage(stages) {
		if p := fb.derefRefsAndGuards(base); fb.isStdIterPlace(p.Type) {
			return p, nil, nil, nil, true
		}
	}
	// A `dyn Iterator` (`impl Iterator` returns, `Box<dyn Iterator>`): its
	// vtable `next`, called lazily, so short-circuiting consumers (`find_map`,
	// `any`) stop where rustc's do.
	if p := fb.derefRefsAndGuards(base); p.Type != nil && p.Type.Kind == TyDynTrait {
		if def := fb.l.dynMap[p.Type.Name]; def != nil && def.Trait == "Iterator" {
			return p, nil, nil, nil, true
		}
	}
	return Place{}, nil, nil, nil, false
}

func hasByRefStage(stages []iterStage) bool {
	for _, st := range stages {
		if st.kind == "by_ref" {
			return true
		}
	}
	return false
}

// isStdIterPlace reports whether t is how MIR holds a std iterator whose
// `next` advances in place: slice::Iter(Mut) (a slice), vec::IntoIter (a
// Vec) or an integer / char Range.
func (fb *fnBuilder) isStdIterPlace(t *Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case TySlice, TyVec:
		return true
	case TyStruct:
		return strings.HasPrefix(t.Name, "gr_ty_std__Range") && !strings.HasPrefix(t.Name, "gr_ty_std__RangeTo") && !strings.HasPrefix(t.Name, "gr_ty_std__RangeFull")
	}
	return false
}

// reverseCustomIter handles `.rev()` over a user iterator: when every stage
// before the last `rev` maps items one by one (map, filter, cloned, ..) and
// the source implements DoubleEndedIterator, the loop calls `next_back`
// instead of `next` and the rev stages are dropped (an even number cancel).
func (fb *fnBuilder) reverseCustomIter(iterPlace Place, nextFn *interp.FnDef, nextSelf *Type, nextSub map[string]*Type, stages []iterStage) (*interp.FnDef, *Type, map[string]*Type, []iterStage) {
	lastRev, revs := -1, 0
	for i, st := range stages {
		if st.kind == "rev" {
			lastRev, revs = i, revs+1
		}
	}
	if lastRev < 0 {
		return nextFn, nextSelf, nextSub, stages
	}
	for _, st := range stages[:lastRev] {
		switch st.kind {
		case "rev", "map", "filter", "cloned", "copied", "filter_map", "inspect", "by_ref":
		default:
			return nextFn, nextSelf, nextSub, stages
		}
	}
	kept := make([]iterStage, 0, len(stages)-revs)
	for _, st := range stages {
		if st.kind != "rev" {
			kept = append(kept, st)
		}
	}
	if revs%2 == 0 {
		return nextFn, nextSelf, nextSub, kept
	}
	t := iterPlace.Type
	for t != nil && t.Kind == TyRef {
		t = t.Elem
	}
	if fn, st, sub := fb.l.lookupTraitMethod(t, "DoubleEndedIterator", "next_back"); fn != nil {
		return fn, st, sub, kept
	}
	return nextFn, nextSelf, nextSub, stages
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
	nextFn, nextSelf, nextSub, stages = fb.reverseCustomIter(iterPlace, nextFn, nextSelf, nextSub, stages)
	enumVar := fb.newTemp(UsizeTy)
	fb.emitAssign(enumVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
	stageCounters := fb.initStageCounters(stages)

	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	exitBB := fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	// Leading `take(n)` must check and decrement `n` BEFORE calling `iter.next()`
	// (matching `std::iter::Take::next`, critical for `iter.by_ref().take(n)`!).
	leadingTakeIdx := -1
	for si, st := range stages {
		if st.kind == "by_ref" {
			continue
		}
		if st.kind == "take" {
			leadingTakeIdx = si
		}
		break
	}

	fb.cur = condBB
	// `Take::next` with nothing left returns None without pulling: a later
	// take (`it.by_ref().filter(p).take(2)`) that is used up ends the loop
	// before the source is advanced again.
	for si, st := range stages {
		if st.kind != "take" || si == leadingTakeIdx {
			continue
		}
		hasRem := fb.newTemp(BoolTy)
		fb.emitAssign(hasRem, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: stageCounters[si]}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
		goBB := fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hasRem}, Targets: []SwitchTarget{{Value: 1, Target: goBB}}, Otherwise: exitBB})
		fb.cur = goBB
	}
	if leadingTakeIdx >= 0 {
		rem := stageCounters[leadingTakeIdx]
		hasRem := fb.newTemp(BoolTy)
		fb.emitAssign(hasRem, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
		callNextBB := fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hasRem}, Targets: []SwitchTarget{{Value: 1, Target: callNextBB}}, Otherwise: exitBB})
		fb.cur = callNextBB
		dec := fb.newTemp(UsizeTy)
		fb.emitAssign(dec, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		fb.emitAssign(rem, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: dec}, Type: UsizeTy})
	}
	var optOp Operand
	if nextFn == nil && iterPlace.Type != nil && iterPlace.Type.Kind == TyDynTrait {
		var optT *Type
		if def := fb.l.dynMap[iterPlace.Type.Name]; def != nil {
			for _, m := range def.Methods {
				if m.Name == "next" && m.Ret != nil && m.Ret.Kind == TyOption {
					optT = m.Ret
				}
			}
		}
		if optT == nil {
			fb.fail(pos, "dyn iterator without next in MIR (in %s)", fb.fn.Name)
			return
		}
		optP := fb.newTemp(optT)
		afterBB := fb.newBlock()
		dynVal := Operand{Kind: OpCopy, Place: iterPlace}
		fb.terminate(Terminator{Kind: TermCall, DynRecv: &dynVal, DynMethod: "next", Dest: &optP, Next: afterBB})
		fb.cur = afterBB
		optOp = Operand{Kind: OpCopy, Place: optP}
	} else if nextFn == nil {
		// A std iterator place (`it.by_ref()` over a slice / vec / range
		// iterator): its native `next` advances it in place.
		optOp = fb.lowerStdMethod(iterPlace, &syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Method: "next"}, nil)
	} else {
		var selfArg Operand
		if iterPlace.Type != nil && iterPlace.Type.Kind == TyRef {
			selfArg = Operand{Kind: OpCopy, Place: iterPlace}
		} else {
			selfArg = Operand{Kind: OpCopy, Place: fb.refOfPlace(iterPlace, true)}
		}
		optOp = fb.emitUserCallOps(nextFn, nextSelf, nextSub, &selfArg, nil, nil, pos)
	}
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
			if si == leadingTakeIdx {
				continue
			}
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
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: fb.rejectTarget(item, condBB)})
			fb.cur = keepBB
		case "take_while":
			refItem := fb.refOfPlace(fb.toPlace(item), false)
			pred := fb.applyMapper(st.arg, Operand{Kind: OpCopy, Place: refItem}, BoolTy, pos)
			keepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: fb.rejectTarget(item, exitBB)})
			fb.cur = keepBB
		case "map":
			var mapHint *Type
			if si == len(stages)-1 {
				mapHint = outHint
			}
			item = fb.applyMapper(st.arg, item, mapHint, pos)
		case "flat_map", "filter_map":
			var fmHint *Type
			if st.kind == "filter_map" && si == len(stages)-1 && outHint != nil {
				fmHint = &Type{Kind: TyOption, Elem: outHint}
			}
			mapped := fb.applyMapper(st.arg, item, fmHint, pos)
			mp := fb.toPlace(mapped)
			if mp.Type != nil && mp.Type.Kind == TyOption {
				someBB := fb.newBlock()
				disc2 := fb.newTemp(I32Ty)
				fb.emitAssign(disc2, Rvalue{Kind: RvDiscriminant, Place: mp, Type: I32Ty})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc2}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: condBB})
				fb.cur = someBB
				valF2 := Place{Local: mp.Local, Projs: append(append([]Projection{}, mp.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: mp.Type.Elem}), Type: mp.Type.Elem}
				item = Operand{Kind: OpCopy, Place: valF2}
			} else if st.kind == "flat_map" {
				// Only an Option result is a single item here; a collection
				// would need a nested loop, so refuse rather than yield it whole.
				fb.fail(pos, "unsupported flat_map closure result %s in MIR", typeName(mp.Type))
			} else {
				item = mapped
			}
		}
	}

	onItem(item, condBB, exitBB)
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	}
	fb.cur = exitBB
}

func (fb *fnBuilder) lowerCustomIterCollect(base Place, stages []iterStage, want *Type, pos syntax.Pos) (Operand, bool) {
	iterP, nextFn, nextSelf, nextSub, ok := fb.resolveLoopIter(base, stages, pos)
	if !ok {
		return Operand{}, false
	}
	isRes := want != nil && want.Kind == TyResult && want.Ok != nil && (want.Ok.Kind == TyVec || want.Ok.Kind == TyString || fb.isUserCollection(want.Ok))
	isOpt := want != nil && want.Kind == TyOption && want.Elem != nil && (want.Elem.Kind == TyVec || want.Elem.Kind == TyString || fb.isUserCollection(want.Elem))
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
	hasConcreteElem := false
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
		// No item hint: a String collects char, &str or String items.
	} else {
		elemT := I32Ty
		hasConcreteElem = innerWant != nil && innerWant.Kind == TyVec && innerWant.Elem != nil && innerWant.Elem.Kind != TyUnit && !isDefaultGenericTy(innerWant)
		if hasConcreteElem {
			elemT = innerWant.Elem
		}
		vt := &Type{Kind: TyVec, Elem: elemT}
		acc = fb.newTemp(vt)
		accInitBlock = fb.cur
		accInitIdx = len(fb.fn.Blocks[fb.cur].Stmts)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
		if hasConcreteElem {
			outHint = elemT
		}
	}
	if isRes && outHint != nil {
		outHint = &Type{Kind: TyResult, Ok: outHint, Err: want.Err}
	} else if isOpt && outHint != nil {
		outHint = &Type{Kind: TyOption, Elem: outHint}
	}

	var wrapRes Place
	var wrapFailed Place
	var wrapErrBlock BlockID
	wrapErrIdx := -1
	if isRes || isOpt {
		wrapRes = fb.newTemp(want)
		wrapFailed = fb.newTemp(BoolTy)
		fb.emitAssign(wrapFailed, Rvalue{Kind: RvUse, Left: fb.boolOp(false), Type: BoolTy})
	}

	fb.runCustomIterLoop(iterP, nextFn, nextSelf, nextSub, stages, outHint, pos, func(item Operand, stepBB, exitBB BlockID) {
		if isRes && item.Type() != nil && item.Type().Kind == TyResult {
			itP := fb.toPlace(item)
			okBB, errBB := fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: itP, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
			fb.cur = errBB
			errF := Place{Local: itP.Local, Projs: append(append([]Projection{}, itP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: itP.Type.Err}), Type: itP.Type.Err}
			fb.emitAssign(wrapFailed, Rvalue{Kind: RvUse, Left: fb.boolOp(true), Type: BoolTy})
			wrapErrBlock = fb.cur
			wrapErrIdx = len(fb.fn.Blocks[fb.cur].Stmts)
			fb.emitAssign(wrapRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{fb.coerce(Operand{Kind: OpCopy, Place: errF}, wrapRes.Type.Err)}, Type: wrapRes.Type})
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = okBB
			okF := Place{Local: itP.Local, Projs: append(append([]Projection{}, itP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: itP.Type.Ok}), Type: itP.Type.Ok}
			item = Operand{Kind: OpCopy, Place: okF}
		} else if isOpt && item.Type() != nil && item.Type().Kind == TyOption {
			itP := fb.toPlace(item)
			someBB, noneBB := fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: itP, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = noneBB
			fb.emitAssign(wrapFailed, Rvalue{Kind: RvUse, Left: fb.boolOp(true), Type: BoolTy})
			wrapErrBlock = fb.cur
			wrapErrIdx = len(fb.fn.Blocks[fb.cur].Stmts)
			fb.emitAssign(wrapRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: wrapRes.Type})
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = someBB
			valF := Place{Local: itP.Local, Projs: append(append([]Projection{}, itP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: itP.Type.Elem}), Type: itP.Type.Elem}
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
			unrefinedWant := innerWant == nil || innerWant.Kind != TyVec || innerWant.Elem == nil || innerWant.Elem.Kind == TyUnit || isDefaultGenericTy(innerWant)
			if unrefinedWant && item.Type() != nil && !TypeEq(acc.Type.Elem, item.Type()) {
				acc.Type = &Type{Kind: TyVec, Elem: item.Type()}
				fb.fn.Locals[acc.Local].Type = acc.Type
				if accInitIdx >= 0 && accInitIdx < len(fb.fn.Blocks[accInitBlock].Stmts) {
					fb.fn.Blocks[accInitBlock].Stmts[accInitIdx].Place.Type = acc.Type
					fb.fn.Blocks[accInitBlock].Stmts[accInitIdx].Rvalue.Type = acc.Type
				}
				// A user collection (`Result<Small<_>, _>`) keeps its own type.
				userOk := fb.isUserCollection(innerWant)
				if isRes && !userOk {
					wrapRes.Type = &Type{Kind: TyResult, Ok: acc.Type, Err: wrapRes.Type.Err}
					fb.fn.Locals[wrapRes.Local].Type = wrapRes.Type
					if wrapErrIdx >= 0 && wrapErrIdx < len(fb.fn.Blocks[wrapErrBlock].Stmts) {
						fb.fn.Blocks[wrapErrBlock].Stmts[wrapErrIdx].Place.Type = wrapRes.Type
						fb.fn.Blocks[wrapErrBlock].Stmts[wrapErrIdx].Rvalue.Type = wrapRes.Type
					}
				} else if isOpt && !userOk {
					wrapRes.Type = &Type{Kind: TyOption, Elem: acc.Type}
					fb.fn.Locals[wrapRes.Local].Type = wrapRes.Type
					if wrapErrIdx >= 0 && wrapErrIdx < len(fb.fn.Blocks[wrapErrBlock].Stmts) {
						fb.fn.Blocks[wrapErrBlock].Stmts[wrapErrIdx].Place.Type = wrapRes.Type
						fb.fn.Blocks[wrapErrBlock].Stmts[wrapErrIdx].Rvalue.Type = wrapRes.Type
					}
				}
			}
			refAcc := fb.refOfPlace(acc, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, fb.coerce(item, acc.Type.Elem)}, Type: UnitTy})
		}
	})

	if isRes || isOpt {
		okBB, joinBB := fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: wrapFailed}, Targets: []SwitchTarget{{Value: 0, Target: okBB}}, Otherwise: joinBB})
		fb.cur = okBB
		intr := "result_ok"
		if isOpt {
			intr = "option_some"
		}
		payload := fb.fromIterCollection(acc, innerWant, pos)
		fb.emitAssign(wrapRes, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{payload}, Type: wrapRes.Type})
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = joinBB
		return Operand{Kind: OpCopy, Place: wrapRes}, true
	}
	return fb.fromIterCollection(acc, innerWant, pos), true
}

// isUserCollection reports whether t is a user struct or enum implementing
// FromIterator, which `collect` builds from a Vec of the items.
func (fb *fnBuilder) isUserCollection(t *Type) bool {
	if t == nil || (t.Kind != TyStruct && t.Kind != TyEnum) {
		return false
	}
	fn, _, _ := fb.l.lookupTraitMethod(t, "FromIterator", "from_iter")
	return fn != nil
}

// fromIterCollection converts acc, the Vec a collect gathered, into want when
// want is a user FromIterator type (`impl FromIterator<T> for Small<T>`, by
// its from_iter); otherwise acc itself is the result.
func (fb *fnBuilder) fromIterCollection(acc Place, want *Type, pos syntax.Pos) Operand {
	if want != nil && (want.Kind == TyStruct || want.Kind == TyEnum) && acc.Type != nil && acc.Type.Kind == TyVec {
		var fn *interp.FnDef
		var st *Type
		var sub map[string]*Type
		if acc.Type.Elem != nil {
			fn, st, sub = fb.l.lookupTraitMethodWithTraitArgs(want, "FromIterator", "from_iter", []*Type{acc.Type.Elem})
		}
		if fn == nil {
			fn, st, sub = fb.l.lookupTraitMethod(want, "FromIterator", "from_iter")
		}
		if fn != nil {
			// A target left open (`collect::<FlatSet<_>>()`, clap): the impl's
			// self type under the binding the item type gave its parameters.
			if fn.Impl != nil && fn.Impl.SelfAST != nil && len(fn.Impl.Params) > 0 {
				bound := true
				for _, p := range fn.Impl.Params {
					if sub[p] == nil {
						bound = false
					}
				}
				if bound {
					if t := fb.l.resolveType(fn.Impl.SelfAST, fn.Impl.Mod, nil, sub); t != nil && t.Kind == want.Kind && !TypeEq(t, want) {
						want, st = t, t
					}
				}
			}
			return fb.emitUserCallOps(fn, st, sub, nil, []Operand{{Kind: OpCopy, Place: acc}}, want, pos)
		}
	}
	return Operand{Kind: OpCopy, Place: acc}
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
					fb.loops = append(fb.loops, loopTarget{dropDepth: len(fb.scopeDropVars), label: x.Label, continueBB: loopBB, breakBB: exitBB})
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
	iterP, nextFn, nextSelf, nextSub, ok := fb.resolveLoopIter(base, stages, x.Pos)
	if !ok {
		return Operand{}, false
	}
	fb.runCustomIterLoop(iterP, nextFn, nextSelf, nextSub, stages, nil, x.Pos, func(item Operand, stepBB, exitBB BlockID) {
		fb.loops = append(fb.loops, loopTarget{dropDepth: len(fb.scopeDropVars), label: x.Label, continueBB: stepBB, breakBB: exitBB})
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
		p := fb.derefRefsAndGuards(fb.lowerPlace(mc.Recv))
		if p.Type != nil && p.Type.Kind == TyHashSet {
			return Operand{}, false
		}
		if isIndexableColl(p.Type) {
			if len(stages) == 0 && mc.Method != "into_iter" {
				// The receiver is already lowered (it may lock or call):
				// loop over it here rather than lowering it again.
				return fb.lowerForSlicePlace(x, p, true, mc.Method == "iter_mut"), true
			}
			return Operand{}, false
		}
		if mc.Method == "into_iter" {
			return fb.lowerCustomIterForPlace(x, p, stages)
		}
		itOp := fb.lowerMethodCall(mc, nil)
		return fb.lowerCustomIterForPlace(x, fb.toPlace(itOp), stages)
	}
	if re, isRef := root.(*syntax.RefExpr); isRef {
		innerP := fb.derefPlaceIfRef(fb.lowerPlace(re.X))
		if innerP.Type == nil {
			return Operand{}, false
		}
		if innerP.Type.Kind == TyHashSet {
			return Operand{}, false
		}
		if isIndexableColl(innerP.Type) {
			if len(stages) != 0 {
				return Operand{}, false
			}
			// The operand is already lowered (it may call or build
			// temporaries): loop over it here rather than lowering it again.
			// A borrowed temporary (`&[D(1)]`) drops after the loop.
			if len(innerP.Projs) == 0 && (isOwnedRvalue(re.X) || isVecInit(re.X)) {
				fb.markStmtTemp(innerP.Local)
			}
			return fb.lowerForSlicePlace(x, innerP, true, re.Mut), true
		}
		refP := fb.refOfPlace(innerP, re.Mut)
		// `for x in &mut wrapper` where `impl IntoIterator for &mut Wrapper` yields a std
		// slice iterator (e.g. smallvec's `iter_mut()` through DerefMut): loop over the slice.
		if len(stages) == 0 {
			if nextFn, _, _ := fb.l.lookupTraitMethod(innerP.Type, "Iterator", "next"); nextFn == nil {
				if ifn, ist, isub := fb.l.lookupTraitMethod(refP.Type, "IntoIterator", "into_iter"); ifn != nil {
					selfOp := Operand{Kind: OpCopy, Place: refP}
					itP := fb.toPlace(fb.emitUserCallOps(ifn, ist, isub, &selfOp, nil, nil, x.Pos))
					if isIndexableColl(itP.Type) {
						return fb.lowerForSlicePlace(x, itP, itP.Type.Kind == TySlice, itP.Type.Mut), true
					}
					return fb.lowerCustomIterForPlace(x, itP, stages)
				}
			}
		}
		return fb.lowerCustomIterForPlace(x, refP, stages)
	}
	p := fb.lowerPlace(root)
	if p.Type == nil {
		return Operand{}, false
	}
	coll := p.Type
	if coll.Kind == TyRef {
		coll = coll.Elem
	}
	if isIndexableColl(coll) {
		if len(stages) != 0 || coll.Kind == TyHashSet {
			return Operand{}, false
		}
		// The root is already lowered (`for t in c.take_inner().inner` calls):
		// loop over it here rather than evaluating it a second time.
		yieldRef, yieldMut := false, false
		if p.Type.Kind == TyRef {
			yieldRef, yieldMut = true, p.Type.Mut
			p = fb.derefPlace(p)
		} else if p.Type.Kind == TySlice {
			yieldRef, yieldMut = true, p.Type.Mut
		} else {
			fb.markMoved(Operand{Kind: OpCopy, Place: p})
		}
		return fb.lowerForSlicePlace(x, p, yieldRef, yieldMut), true
	}
	return fb.lowerCustomIterForPlace(x, p, stages)
}

func (fb *fnBuilder) lowerCustomIterTerminal(base Place, stages []iterStage, mode string, arg syntax.Expr, initExpr syntax.Expr, want *Type, pos syntax.Pos) (Operand, bool) {
	iterP, nextFn, nextSelf, nextSub, ok := fb.resolveLoopIter(base, stages, pos)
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
	case "sum", "product":
		accOp, accID := foldOpFor(mode)
		sumTy := want
		if sumTy == nil {
			sumTy = I32Ty
		}
		acc := fb.newTemp(sumTy)
		if sumTy.IsFloat() {
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.floatOp(float64(accID), sumTy), Type: sumTy})
		} else {
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.intOp(accID, sumTy), Type: sumTy})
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
			fb.emitAssign(nv, Rvalue{Kind: RvBinary, Op: accOp, Left: Operand{Kind: OpCopy, Place: acc}, Right: fb.coerce(item, acc.Type), Type: acc.Type})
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
	case "find_map":
		// The first item the closure maps to Some, stopping there.
		initOptTy := &Type{Kind: TyOption, Elem: I32Ty}
		var mapWant *Type
		if want != nil && want.Kind == TyOption && want.Elem != nil {
			initOptTy, mapWant = want, want
		}
		res := fb.newTemp(initOptTy)
		initBlock := fb.cur
		initStmtIdx := len(fb.fn.Blocks[initBlock].Stmts)
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: initOptTy})
		fb.runCustomIterLoop(iterP, nextFn, nextSelf, nextSub, stages, nil, pos, func(item Operand, stepBB, exitBB BlockID) {
			r := fb.applyMapper(arg, item, mapWant, pos)
			if rt := r.Type(); rt != nil && rt.Kind == TyOption && !TypeEq(res.Type, rt) {
				res.Type = rt
				fb.fn.Locals[res.Local].Type = rt
				fb.fn.Blocks[initBlock].Stmts[initStmtIdx].Place.Type = rt
				fb.fn.Blocks[initBlock].Stmts[initStmtIdx].Rvalue.Type = rt
			}
			rp := fb.toPlace(r)
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: rp, Type: I32Ty})
			foundBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: foundBB}}, Otherwise: stepBB})
			fb.cur = foundBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: rp}, Type: res.Type})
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

// rejectTarget is where an iterator stage sends an item it rejects
// (filter / take_while): a block dropping the item first when it is an owned
// value that needs drop, else target itself.
func (fb *fnBuilder) rejectTarget(item Operand, target BlockID) BlockID {
	t := item.Type()
	if item.Kind == OpConst || t == nil || t.Kind == TyRef || !fb.l.needsDrop(t) {
		return target
	}
	bb := fb.newBlock()
	saved := fb.cur
	fb.cur = bb
	fb.emitDropPlace(fb.toPlace(item))
	fb.terminate(Terminator{Kind: TermGoto, Target: target})
	fb.cur = saved
	return bb
}

// typeName renders t for a diagnostic, "_" when unknown.
func typeName(t *Type) string {
	if t == nil {
		return "_"
	}
	return t.String()
}
