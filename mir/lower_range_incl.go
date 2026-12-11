package mir

import "github.com/TechDufus/go-rust/syntax"

// lowerForRangeRevInclusive lowers `for p in (lo..=hi).rev()`. The cursor
// starts at hi and ends the loop after yielding lo, so hi == MAX never
// computes hi + 1.
func (fb *fnBuilder) lowerForRangeRevInclusive(x *syntax.ForExpr, lo, hi Operand, idxTy *Type) Operand {
	loVar := fb.newTemp(idxTy)
	curVar := fb.newTemp(idxTy)
	fb.emitAssign(loVar, Rvalue{Kind: RvUse, Left: lo, Type: idxTy})
	fb.emitAssign(curVar, Rvalue{Kind: RvUse, Left: hi, Type: idxTy})
	condBB, bodyBB, stepBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: ">=", Left: Operand{Kind: OpCopy, Place: curVar}, Right: Operand{Kind: OpCopy, Place: loVar}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

	fb.loops = append(fb.loops, loopTarget{dropDepth: len(fb.scopeDropVars), label: x.Label, continueBB: stepBB, breakBB: exitBB})
	fb.cur = bodyBB
	fb.pushScope()
	fb.bindPat(x.Pat, curVar)
	fb.lowerBlock(x.Body, UnitTy)
	fb.popScope()
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
	}
	fb.loops = fb.loops[:len(fb.loops)-1]

	fb.cur = stepBB
	last := fb.newTemp(BoolTy)
	fb.emitAssign(last, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: curVar}, Right: Operand{Kind: OpCopy, Place: loVar}, Type: BoolTy})
	decBB := fb.newBlock()
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: last}, Targets: []SwitchTarget{{Value: 1, Target: exitBB}}, Otherwise: decBB})
	fb.cur = decBB
	dec := fb.newTemp(idxTy)
	fb.emitAssign(dec, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: curVar}, Right: fb.intOp(1, idxTy), Type: idxTy})
	fb.emitAssign(curVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: dec}, Type: idxTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = exitBB
	return fb.unitOp()
}
