package mir

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

type loopTarget struct {
	label      string
	continueBB BlockID
	breakBB    BlockID
	breakPlace *Place // nil if loop produces unit
}

type closureRetPatch struct {
	blockID   BlockID
	assignIdx int
	srcIdx    int
	srcLocal  LocalID
	hasSrc    bool
}

type closureReturnTarget struct {
	retPlace   Place
	retBB      BlockID
	retTy      *Type
	scopeDepth int
	retPatches []closureRetPatch
}

type fnBuilder struct {
	l              *lowerer
	fn             *Function
	def            *interp.FnDef
	mod            *interp.Module
	selfTy         *Type
	tyArgs         map[string]*Type
	constArgs      map[string]int64
	cur            BlockID
	scopes         []map[string]LocalID
	scopeDropVars  [][]LocalID
	movedLocals    map[LocalID]bool
	noDropLocals   map[LocalID]bool
	loops          []loopTarget
	closureRets    []*closureReturnTarget
	terminated     map[BlockID]bool
	closures       map[LocalID]*syntax.ClosureExpr
	capturedPlaces map[string]Place
	chunkRem       map[LocalID]Place
	localFns       map[string]*interp.FnDef
	localConsts    map[string]*syntax.ConstItem
	localTypes     map[string]*interp.TypeDef
	loweringConsts map[string]bool
	inStaticInit   bool
	err            error
}

func (l *lowerer) lowerFn(w monoWork) error {
	mfn := l.fnMap[w.mangled]
	if w.fn.Item == nil || w.fn.Item.Body == nil {
		// Bodyless declaration (e.g. trait default or extern)
		bb := &BasicBlock{ID: 0, Term: Terminator{Kind: TermUnreachable}}
		mfn.Blocks = []*BasicBlock{bb}
		return nil
	}
	savedConsts := l.curConstArgs
	l.curConstArgs = w.constArgs
	defer func() { l.curConstArgs = savedConsts }()
	fb := &fnBuilder{
		l:              l,
		fn:             mfn,
		def:            w.fn,
		mod:            w.fn.Mod,
		selfTy:         w.selfTy,
		tyArgs:         w.tyArgs,
		constArgs:      w.constArgs,
		movedLocals:    map[LocalID]bool{},
		noDropLocals:   map[LocalID]bool{},
		terminated:     map[BlockID]bool{},
		closures:       map[LocalID]*syntax.ClosureExpr{},
		capturedPlaces: map[string]Place{},
		localFns:       map[string]*interp.FnDef{},
		localConsts:    map[string]*syntax.ConstItem{},
		localTypes:     map[string]*interp.TypeDef{},
	}
	if w.fn.Impl == nil {
		fb.localFns[w.fn.Name] = w.fn
	}
	fb.cur = fb.newBlock()
	fb.pushScope()

	// Bind parameter names / destructuring patterns into scope.
	paramIdx := 0
	if w.fn.Item.Sig.SelfParam != nil {
		fb.bindName("self", mfn.Params[paramIdx])
		paramIdx++
	}
	for _, p := range w.fn.Item.Sig.Params {
		pid := mfn.Params[paramIdx]
		paramIdx++
		if ip, ok := p.Pat.(*syntax.IdentPat); ok {
			fb.bindName(ip.Name, pid)
		} else {
			fb.bindPat(p.Pat, Place{Local: pid, Type: mfn.Locals[pid].Type})
		}
	}

	// Lower body block with expected type = return type.
	val := fb.lowerBlock(w.fn.Item.Body, mfn.RetType)
	if fb.err != nil {
		return fb.err
	}
	if !fb.isTerminated() {
		if mfn.RetType.Kind != TyUnit && mfn.RetType.Kind != TyNever {
			retPlace := Place{Local: 0, Type: mfn.RetType}
			if val.Type() != nil && val.Type().Kind != TyNever {
				fb.markMoved(val)
				val = fb.coerce(val, mfn.RetType)
				fb.emitAssign(retPlace, Rvalue{Kind: RvUse, Left: val, Type: mfn.RetType})
			}
		}
		fb.popScope()
		fb.terminate(Terminator{Kind: TermReturn})
		return fb.err
	}
	fb.popScope()
	return fb.err
}

func (fb *fnBuilder) fail(pos syntax.Pos, format string, args ...any) {
	if fb.err == nil {
		fb.err = fmt.Errorf("mir: %s (at %s)", fmt.Sprintf(format, args...), pos)
	}
}

func (fb *fnBuilder) newBlock() BlockID {
	id := BlockID(len(fb.fn.Blocks))
	fb.fn.Blocks = append(fb.fn.Blocks, &BasicBlock{ID: id, Term: Terminator{Kind: TermUnreachable}})
	return id
}

func (fb *fnBuilder) block() *BasicBlock {
	return fb.fn.Blocks[fb.cur]
}

func (fb *fnBuilder) isTerminated() bool {
	return fb.terminated[fb.cur]
}

func (fb *fnBuilder) termSet(id BlockID) bool {
	return fb.terminated[id]
}

func (fb *fnBuilder) terminate(t Terminator) {
	if !fb.terminated[fb.cur] {
		fb.block().Term = t
		fb.terminated[fb.cur] = true
	}
}

func (fb *fnBuilder) newLocal(name string, ty *Type, mut bool) LocalID {
	if ty == nil {
		ty = UnitTy
	}
	id := LocalID(len(fb.fn.Locals))
	fb.fn.Locals = append(fb.fn.Locals, Local{ID: id, Name: name, Type: ty, Mut: mut})
	return id
}

func (fb *fnBuilder) newTemp(ty *Type) Place {
	id := fb.newLocal("", ty, true)
	return Place{Local: id, Type: ty}
}

func (fb *fnBuilder) pushScope() {
	fb.scopes = append(fb.scopes, map[string]LocalID{})
	fb.scopeDropVars = append(fb.scopeDropVars, nil)
}

func (fb *fnBuilder) popScope() {
	if len(fb.scopes) == 0 {
		return
	}
	topDrops := fb.scopeDropVars[len(fb.scopeDropVars)-1]
	fb.scopes = fb.scopes[:len(fb.scopes)-1]
	fb.scopeDropVars = fb.scopeDropVars[:len(fb.scopeDropVars)-1]
	if !fb.termSet(fb.cur) && len(topDrops) > 0 {
		for i := len(topDrops) - 1; i >= 0; i-- {
			fb.emitDropLocal(topDrops[i])
		}
	}
}

func (fb *fnBuilder) emitDropLocal(id LocalID) {
	if fb.movedLocals != nil && fb.movedLocals[id] {
		return
	}
	ty := fb.fn.Locals[id].Type
	if !fb.l.needsDrop(ty) {
		return
	}
	fb.emitDropPlace(Place{Local: id, Type: ty})
}

func (fb *fnBuilder) emitDropPlace(p Place) {
	if p.Type == nil || !fb.l.needsDrop(p.Type) || fb.termSet(fb.cur) {
		return
	}
	dg := fb.l.ensureDropGlue(p.Type)
	rp := fb.refOfPlace(p, true)
	nextBB := fb.newBlock()
	fb.terminate(Terminator{
		Kind:   TermCall,
		Callee: dg,
		Args:   []Operand{{Kind: OpCopy, Place: rp}},
		Next:   nextBB,
	})
	fb.cur = nextBB
}

func (fb *fnBuilder) markMoved(op Operand) {
	if op.Kind == OpConst || len(op.Place.Projs) != 0 {
		return
	}
	if fb.movedLocals != nil && fb.l.needsDrop(op.Place.Type) {
		fb.movedLocals[op.Place.Local] = true
	}
}

func (fb *fnBuilder) emitScopeDropsFrom(minDepth int) {
	if fb.termSet(fb.cur) {
		return
	}
	for d := len(fb.scopeDropVars) - 1; d >= minDepth; d-- {
		vars := fb.scopeDropVars[d]
		for i := len(vars) - 1; i >= 0; i-- {
			fb.emitDropLocal(vars[i])
		}
	}
}

func (fb *fnBuilder) bindName(name string, id LocalID) {
	if name == "" || name == "_" {
		return
	}
	fb.scopes[len(fb.scopes)-1][name] = id
	if len(fb.scopeDropVars) > 0 && fb.l.needsDrop(fb.fn.Locals[id].Type) && (fb.noDropLocals == nil || !fb.noDropLocals[id]) {
		fb.scopeDropVars[len(fb.scopeDropVars)-1] = append(fb.scopeDropVars[len(fb.scopeDropVars)-1], id)
	}
}

func (fb *fnBuilder) lookupVarPlace(name string) (Place, bool) {
	if id, ok := fb.lookupLocal(name); ok {
		return Place{Local: id, Type: fb.fn.Locals[id].Type}, true
	}
	if fb.capturedPlaces != nil {
		if p, ok := fb.capturedPlaces[name]; ok {
			return p, true
		}
	}
	return Place{}, false
}

func (fb *fnBuilder) lookupLocal(name string) (LocalID, bool) {
	for i := len(fb.scopes) - 1; i >= 0; i-- {
		if id, ok := fb.scopes[i][name]; ok {
			return id, true
		}
	}
	return 0, false
}

func (fb *fnBuilder) emitAssign(dest Place, rv Rvalue) {
	if dest.Type == nil {
		dest.Type = rv.Type
	}
	fb.block().Stmts = append(fb.block().Stmts, Stmt{
		Kind:   StmtAssign,
		Place:  dest,
		Rvalue: rv,
	})
}

func (fb *fnBuilder) emitEval(rv Rvalue) {
	fb.block().Stmts = append(fb.block().Stmts, Stmt{
		Kind:   StmtEval,
		Rvalue: rv,
	})
}

func (fb *fnBuilder) unitOp() Operand {
	return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: UnitTy}}
}

func (fb *fnBuilder) boolOp(b bool) Operand {
	return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstBool, Type: BoolTy, Bool: b}}
}

func (fb *fnBuilder) intOp(n int64, ty *Type) Operand {
	if ty == nil {
		ty = I32Ty
	}
	if ty.IsUnsignedInt() {
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUint, Type: ty, Uint: uint64(n)}}
	}
	return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstInt, Type: ty, Int: n}}
}

func (fb *fnBuilder) floatOp(f float64, ty *Type) Operand {
	if ty == nil {
		ty = F64Ty
	}
	return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstFloat, Type: ty, Float: f}}
}

func (fb *fnBuilder) strOp(s string) Operand {
	return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstStr, Type: StrTy, Str: s}}
}

func (fb *fnBuilder) toPlace(op Operand) Place {
	if op.Kind != OpConst {
		return op.Place
	}
	tmp := fb.newTemp(op.Type())
	fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: op, Type: op.Type()})
	return tmp
}

func (fb *fnBuilder) coerce(op Operand, want *Type) Operand {
	if want == nil || op.Type() == nil || TypeEq(op.Type(), want) {
		return op
	}
	got := op.Type()
	// Coerce numeric constants directly.
	if op.Kind == OpConst {
		if want.IsInt() && (op.Const.Kind == ConstInt || op.Const.Kind == ConstUint) {
			v := op.Const.Int
			if op.Const.Kind == ConstUint {
				v = int64(op.Const.Uint)
			}
			return fb.intOp(v, want)
		}
		if want.IsFloat() && op.Const.Kind == ConstFloat {
			return fb.floatOp(op.Const.Float, want)
		}
	}
	// Unsized coercion to dyn Trait (`&T` / `&mut T` / `Box<T>` / `Rc<T>` -> `TyDynTrait`)!
	if want.Kind == TyDynTrait {
		return fb.coerceToDynTrait(op, want)
	}
	// &String / &&String -> &str
	if want.Kind == TyStr {
		cur := op
		for cur.Type() != nil && cur.Type().Kind == TyRef && cur.Type().Elem != nil && cur.Type().Elem.Kind == TyRef {
			p := fb.toPlace(cur)
			dp := fb.derefPlace(p)
			cur = Operand{Kind: OpCopy, Place: dp}
		}
		if cur.Type() != nil && (cur.Type().Kind == TyString || (cur.Type().Kind == TyRef && cur.Type().Elem != nil && cur.Type().Elem.Kind == TyString)) {
			tmp := fb.newTemp(StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_as_str", Elems: []Operand{cur}, Type: StrTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
	}
	// &mut [T] <-> &[T] slice reborrow coercion
	if want.Kind == TySlice && got.Kind == TySlice && TypeEq(got.Elem, want.Elem) {
		tmp := fb.newTemp(want)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_reborrow", Elems: []Operand{op}, Type: want})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// Tuple element-wise coercion: `(A, B, i32)` -> `(A, B, usize)`
	if want.Kind == TyTuple && got.Kind == TyTuple && len(got.Elems) == len(want.Elems) {
		p := fb.toPlace(op)
		elems := make([]Operand, len(want.Elems))
		for i, wt := range want.Elems {
			fp := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjField, FieldIdx: i, Type: got.Elems[i]}), Type: got.Elems[i]}
			elems[i] = fb.coerce(Operand{Kind: OpCopy, Place: fp}, wt)
		}
		tmp := fb.newTemp(want)
		fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: elems, Type: want})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// Array element-wise numeric coercion: `[i32; N]` -> `[u16; N]`
	if want.Kind == TyArray && got.Kind == TyArray && got.Len == want.Len && got.Elem != nil && want.Elem != nil && got.Elem.IsNumeric() && want.Elem.IsNumeric() {
		tmp := fb.newTemp(want)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "array_cast", Elems: []Operand{op}, Type: want})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// Option numeric coercion: `Option<i32>` -> `Option<u8>`
	if want.Kind == TyOption && got.Kind == TyOption && got.Elem != nil && want.Elem != nil && got.Elem.IsNumeric() && want.Elem.IsNumeric() {
		tmp := fb.newTemp(want)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_cast", Elems: []Operand{op}, Type: want})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// &Vec<T> / &mut Vec<T> -> &[T] / &mut [T]
	if want.Kind == TySlice && got.Kind == TyRef && got.Elem != nil && got.Elem.Kind == TyVec {
		tmp := fb.newTemp(want)
		intr := "vec_as_slice"
		if want.Mut {
			intr = "vec_as_mut_slice"
		}
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{op}, Type: want})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// &[T; N] / &mut [T; N] / Box<[T; N]> -> &[T] / &mut [T] / Box<[T]>
	if want.Kind == TySlice && (got.Kind == TyRef || got.Kind == TyBox) && got.Elem != nil && got.Elem.Kind == TyArray {
		tmp := fb.newTemp(want)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "array_as_slice", Elems: []Operand{op}, Type: want})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// &[T; N] / &Vec<T> -> &(&[T]) and &String -> &(&str) (for `&self` methods on `[T]` / `str`!)
	if want.Kind == TyRef && want.Elem != nil && (want.Elem.Kind == TySlice || want.Elem.Kind == TyStr) && got.Kind == TyRef && got.Elem != nil {
		if (want.Elem.Kind == TySlice && (got.Elem.Kind == TyArray || got.Elem.Kind == TyVec)) ||
			(want.Elem.Kind == TyStr && got.Elem.Kind == TyString) {
			sl := fb.coerce(op, want.Elem)
			sp := fb.toPlace(sl)
			return Operand{Kind: OpCopy, Place: fb.refOfPlace(sp, want.Mut)}
		}
	}
	// Refine empty `None` / `Vec::new()` / `HashSet::new()` / `HashMap::new()` / `Box::new(lit)` temps when coerced to concrete container type!
	if op.Kind != OpConst && len(op.Place.Projs) == 0 && (want.Kind == TyOption || want.Kind == TyVec || want.Kind == TyHashSet || want.Kind == TyHashMap || want.Kind == TyBox) && got.Kind == want.Kind {
		if isDefaultGenericTy(got) || ((want.Kind == TyOption || want.Kind == TyBox) && got.Elem != nil && got.Elem.Kind == TyI32 && want.Elem != nil && want.Elem.IsInt()) {
			fb.refineLocalType(op.Place.Local, want)
			op.Place.Type = want
			return op
		}
	}
	// &mut [T] -> &[T] reborrow
	if want.Kind == TySlice && got.Kind == TySlice && TypeEq(want.Elem, got.Elem) {
		return op
	}
	// Multi-level deref coercion to &[T] or &str: &&[T], &Box<[T]>, &&Vec<T>, &&[T; N], &&str, &Box<str>, &&String
	if (want.Kind == TySlice || want.Kind == TyStr) && (got.Kind == TyRef || got.Kind == TyBox || got.Kind == TyRc) && got.Elem != nil {
		inner := got.Elem
		for inner != nil && (inner.Kind == TyRef || inner.Kind == TyBox || inner.Kind == TyRc) {
			inner = inner.Elem
		}
		if (want.Kind == TySlice && inner != nil && ((inner.Kind == TySlice && TypeEq(want.Elem, inner.Elem)) || inner.Kind == TyVec || inner.Kind == TyArray)) ||
			(want.Kind == TyStr && inner != nil && (inner.Kind == TyStr || inner.Kind == TyString)) {
			p := fb.toPlace(op)
			dp := fb.derefPlace(p)
			return fb.coerce(Operand{Kind: OpCopy, Place: dp}, want)
		}
	}
	// &Box<T> / &Rc<T> -> &T (Deref coercion!)
	if want.Kind == TyRef && got.Kind == TyRef && got.Elem != nil && (got.Elem.Kind == TyBox || got.Elem.Kind == TyRc) && TypeEq(got.Elem.Elem, want.Elem) {
		p := fb.derefPlace(fb.derefPlace(fb.toPlace(op)))
		return Operand{Kind: OpCopy, Place: fb.refOfPlace(p, want.Mut)}
	}
	// &mut T -> &T reborrow (and `&()` / `*const ()` from `*const _` infer cast -> `&T`)
	if want.Kind == TyRef && ((got.Kind == TyRef && (TypeEq(want.Elem, got.Elem) || (got.Elem != nil && got.Elem.Kind == TyUnit))) || (got.Kind == TyPtr && got.Elem != nil && got.Elem.Kind == TyUnit)) {
		tmp := fb.newTemp(want)
		fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: op, CastTy: want, Type: want})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// &T -> T when Copy / deref needed (MUST run before `&T -> *const T` so `&(*const T) -> *const T` derefs!)
	if got.Kind == TyRef && got.Elem != nil {
		if TypeEq(got.Elem, want) {
			p := fb.toPlace(op)
			dp := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjDeref, Type: got.Elem}), Type: got.Elem}
			return Operand{Kind: OpCopy, Place: dp}
		}
		if (got.Elem.IsInt() && want.IsInt()) || (got.Elem.IsFloat() && want.IsFloat()) {
			p := fb.toPlace(op)
			dp := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjDeref, Type: got.Elem}), Type: got.Elem}
			tmp := fb.newTemp(want)
			fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: dp}, CastTy: want, Type: want})
			return Operand{Kind: OpCopy, Place: tmp}
		}
	}
	// &T -> *const T or &mut T -> *mut T (only when T == want.Elem, or void ptr!)
	if want.Kind == TyPtr && got.Kind == TyRef && (TypeEq(got.Elem, want.Elem) || (want.Elem != nil && want.Elem.Kind == TyUnit)) {
		tmp := fb.newTemp(want)
		fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: op, CastTy: want, Type: want})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// *mut T -> *const T
	if want.Kind == TyPtr && got.Kind == TyPtr && TypeEq(got.Elem, want.Elem) {
		tmp := fb.newTemp(want)
		fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: op, CastTy: want, Type: want})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// &&T -> &T auto-deref (handle arbitrary nesting!)
	if want.Kind == TyRef && got.Kind == TyRef && got.Elem != nil && got.Elem.Kind == TyRef {
		cur := op
		for cur.Type() != nil && cur.Type().Kind == TyRef && cur.Type().Elem != nil && cur.Type().Elem.Kind == TyRef {
			p := fb.toPlace(cur)
			dp := fb.derefPlace(p)
			cur = Operand{Kind: OpCopy, Place: dp}
			if TypeEq(cur.Type(), want) || (cur.Type().Kind == TyRef && TypeEq(cur.Type().Elem, want.Elem)) {
				return fb.coerce(cur, want)
			}
		}
	}
	// Coerce 0-field generic unit structs (like `PhantomData<()>` -> `PhantomData<T>`)
	if got.Kind == TyStruct && want.Kind == TyStruct && got.Name != want.Name {
		if sdGot := fb.l.structMap[got.Name]; sdGot != nil && len(sdGot.Fields) == 0 {
			if sdWant := fb.l.structMap[want.Name]; sdWant != nil && len(sdWant.Fields) == 0 && fb.l.structDefs[got.Name] == fb.l.structDefs[want.Name] {
				tmp := fb.newTemp(want)
				fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: want.Name, Type: want})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}
	}
	// Deref coercion: &T -> &U / &str / &[U] when T implements `Deref` (e.g. `&Reference<'_, str>` -> `&str`)
	if got.Kind == TyRef && got.Elem != nil && (got.Elem.Kind == TyStruct || got.Elem.Kind == TyEnum) &&
		(want.Kind == TyStr || want.Kind == TySlice || (want.Kind == TyRef && !TypeEq(got.Elem, want.Elem))) {
		if fn, st, sub := fb.l.lookupTraitMethod(got.Elem, "Deref", "deref"); fn != nil {
			res := fb.emitUserCallOps(fn, st, sub, &op, nil, want, syntax.Pos{})
			if !TypeEq(res.Type(), got) {
				return fb.coerce(res, want)
			}
		}
	}
	// Integer/float widening or untyped literal mismatch
	if got.IsInt() && want.IsInt() && got.Kind != want.Kind {
		tmp := fb.newTemp(want)
		fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: op, CastTy: want, Type: want})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// Result<Ok1, E1> -> Result<Ok2, E2> (e.g. coercing E1 -> Box<dyn Error>!)
	if want.Kind == TyResult && got.Kind == TyResult {
		if !TypeEq(got.Ok, want.Ok) || !TypeEq(got.Err, want.Err) {
			p := fb.toPlace(op)
			res := fb.newTemp(want)
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: p, Type: I32Ty})
			okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
			fb.cur = okBB
			okP := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: got.Ok}), Type: got.Ok}
			okV := fb.coerce(Operand{Kind: OpCopy, Place: okP}, want.Ok)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{okV}, Type: want})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = errBB
			errP := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: got.Err}), Type: got.Err}
			errV := fb.coerce(Operand{Kind: OpCopy, Place: errP}, want.Err)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{errV}, Type: want})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}
		tmp := fb.newTemp(want)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_coerce", Elems: []Operand{op}, Type: want})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	return op
}

func itemAttrs(it syntax.Item) []syntax.Attr {
	switch x := it.(type) {
	case *syntax.FnItem:
		return x.Attrs
	case *syntax.ConstItem:
		return x.Attrs
	case *syntax.StaticItem:
		return x.Attrs
	case *syntax.StructItem:
		return x.Attrs
	case *syntax.EnumItem:
		return x.Attrs
	case *syntax.TypeAliasItem:
		return x.Attrs
	case *syntax.TraitItem:
		return x.Attrs
	case *syntax.ImplItem:
		return x.Attrs
	case *syntax.ModItem:
		return x.Attrs
	case *syntax.UseItem:
		return x.Attrs
	case *syntax.MacroItem:
		return x.Attrs
	}
	return nil
}

func (fb *fnBuilder) lowerBlock(b *syntax.BlockExpr, want *Type) Operand {
	if b == nil {
		return fb.unitOp()
	}
	savedMod := fb.mod
	if bm := fb.l.cp.BlockModule(b, fb.mod); bm != nil {
		fb.mod = bm
		defer func() { fb.mod = savedMod }()
	}
	fb.pushScope()
	defer fb.popScope()

	// Filter #[cfg(...)] statements so cfg'd-out tail expressions/items don't shadow active ones,
	// and isolate block-local items (const/fn/struct/enum) so inner shadowing never leaks out.
	stmts := b.Stmts
	hasCfg := false
	hasItem := false
	for _, s := range stmts {
		switch x := s.(type) {
		case *syntax.LetStmt:
			if len(x.Attrs) > 0 {
				hasCfg = true
			}
		case *syntax.ExprStmt:
			if len(x.Attrs) > 0 {
				hasCfg = true
			}
		case *syntax.MacroStmt:
			if len(x.Attrs) > 0 {
				hasCfg = true
			}
		case *syntax.ItemStmt:
			hasItem = true
			if len(itemAttrs(x.Item)) > 0 {
				hasCfg = true
			}
		}
	}
	if hasItem {
		savedFns := make(map[string]*interp.FnDef, len(fb.localFns))
		for k, v := range fb.localFns {
			savedFns[k] = v
		}
		savedConsts := make(map[string]*syntax.ConstItem, len(fb.localConsts))
		for k, v := range fb.localConsts {
			savedConsts[k] = v
		}
		savedTypes := make(map[string]*interp.TypeDef, len(fb.localTypes))
		for k, v := range fb.localTypes {
			savedTypes[k] = v
		}
		defer func() {
			fb.localFns = savedFns
			fb.localConsts = savedConsts
			fb.localTypes = savedTypes
		}()
	}
	if hasCfg {
		filtered := make([]syntax.Stmt, 0, len(stmts))
		for _, s := range stmts {
			var attrs []syntax.Attr
			switch x := s.(type) {
			case *syntax.LetStmt:
				attrs = x.Attrs
			case *syntax.ExprStmt:
				attrs = x.Attrs
			case *syntax.MacroStmt:
				attrs = x.Attrs
			case *syntax.ItemStmt:
				attrs = itemAttrs(x.Item)
			}
			if len(attrs) > 0 && !fb.l.cp.CfgAttrs(attrs, fb.mod) {
				continue
			}
			filtered = append(filtered, s)
		}
		stmts = filtered
	}

	lastIdx := len(stmts) - 1
	for i, s := range stmts {
		if fb.err != nil || fb.termSet(fb.cur) {
			break
		}
		if i == lastIdx {
			if es, ok := s.(*syntax.ExprStmt); ok && !es.Semi {
				v := fb.lowerExpr(es.Expr, want)
				fb.markMoved(v)
				return v
			}
			if ms, ok := s.(*syntax.MacroStmt); ok && !ms.Semi {
				if bname := fb.l.cp.BuiltinMacroName(ms.Mac, fb.mod); bname != "" {
					v := fb.lowerBuiltinMacro(bname, ms.Mac, want)
					fb.markMoved(v)
					return v
				}
				expExpr, expStmts := fb.l.cp.ExpandStmtMacro(ms.Mac, fb.mod)
				if expExpr != nil {
					v := fb.lowerExpr(expExpr, want)
					fb.markMoved(v)
					return v
				}
				for j, es2 := range expStmts {
					if j == len(expStmts)-1 {
						if exs, ok2 := es2.(*syntax.ExprStmt); ok2 && !exs.Semi {
							return fb.lowerExpr(exs.Expr, want)
						}
					}
					fb.lowerStmt(es2)
				}
				return fb.unitOp()
			}
		}
		fb.lowerStmtWithRest(s, stmts[i+1:])
	}
	if fb.err != nil || fb.termSet(fb.cur) {
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
	}
	return fb.unitOp()
}

func (fb *fnBuilder) lowerStmt(s syntax.Stmt) {
	fb.lowerStmtWithRest(s, nil)
}

func (fb *fnBuilder) lowerStmtWithRest(s syntax.Stmt, rest []syntax.Stmt) {
	switch x := s.(type) {
	case *syntax.LetStmt:
		var annTy *Type
		if x.Type != nil && !containsInfer(x.Type) {
			annTy = fb.l.resolveType(x.Type, fb.mod, fb.selfTy, fb.tyArgs)
		}
		if x.Init == nil {
			if ip, ok := x.Pat.(*syntax.IdentPat); ok {
				id := fb.newLocal(ip.Name, annTy, ip.Mut)
				fb.bindName(ip.Name, id)
			}
			return
		}
		// Track unannotated closure let-bindings so direct calls work seamlessly;
		// typed/capturing closures can also materialize cleanly on demand.
		if cl, ok := x.Init.(*syntax.ClosureExpr); ok {
			if ip, ok2 := x.Pat.(*syntax.IdentPat); ok2 {
				allTyped := annTy != nil
				if !allTyped {
					allTyped = true
					for _, cp := range cl.Params {
						if cp.Type == nil {
							allTyped = false
							break
						}
					}
				}
				if !allTyped {
					id := fb.newLocal(ip.Name, UnitTy, ip.Mut)
					fb.closures[id] = cl
					fb.bindName(ip.Name, id)
					return
				}
			}
		}
		initHint := annTy
		if initHint == nil && len(rest) > 0 {
			switch pat := x.Pat.(type) {
			case *syntax.IdentPat:
				initHint = fb.inferLetHintFromStmts(pat.Name, rest)
				if initHint == nil {
					initHint = fb.inferGenericBuilderHint(pat.Name, x.Init, rest)
				}
			case *syntax.TuplePat:
				elemHints := make([]*Type, len(pat.Elems))
				anyHint := false
				for i, ep := range pat.Elems {
					if ip, ok := ep.(*syntax.IdentPat); ok {
						if h := fb.inferLetHintFromStmts(ip.Name, rest); h != nil {
							elemHints[i] = h
							anyHint = true
						}
					}
				}
				if anyHint {
					initHint = &Type{Kind: TyTuple, Elems: elemHints}
				}
			}
		}
		if initHint != nil && initHint.Kind == TyPtr && annTy == nil {
			if re, isRef := unwrapParens(x.Init).(*syntax.RefExpr); isRef && !re.Raw {
				initHint = nil
			}
		}
		val := fb.lowerExpr(x.Init, initHint)
		if fb.err != nil {
			return
		}
		if annTy != nil {
			val = fb.coerce(val, annTy)
		}
		if val.Kind == OpCopy && len(val.Place.Projs) == 0 && fb.noDropLocals != nil && fb.noDropLocals[val.Place.Local] {
			if ip, isID := x.Pat.(*syntax.IdentPat); isID {
				id := fb.newLocal(ip.Name, val.Type(), ip.Mut)
				fb.noDropLocals[id] = true
				fb.emitAssign(Place{Local: id, Type: val.Type()}, Rvalue{Kind: RvUse, Left: val, Type: val.Type()})
				fb.bindName(ip.Name, id)
				return
			}
		}
		fb.markMoved(val)
		if x.Else != nil {
			// let PAT = init else { diverge };
			scrut := fb.toPlace(val)
			okBB := fb.newBlock()
			elseBB := fb.newBlock()
			fb.matchPatBranch(x.Pat, scrut, okBB, elseBB)
			fb.cur = elseBB
			fb.lowerBlock(x.Else, NeverTy)
			if !fb.termSet(fb.cur) {
				fb.terminate(Terminator{Kind: TermUnreachable})
			}
			fb.cur = okBB
			fb.bindPat(x.Pat, scrut)
			return
		}
		if ip, ok := x.Pat.(*syntax.IdentPat); ok {
			ty := annTy
			if ty == nil {
				ty = val.Type()
			}
			id := fb.newLocal(ip.Name, ty, ip.Mut)
			fb.emitAssign(Place{Local: id, Type: ty}, Rvalue{Kind: RvUse, Left: val, Type: ty})
			if val.Kind != OpConst && len(val.Place.Projs) == 0 && fb.chunkRem != nil {
				if remP, ok2 := fb.chunkRem[val.Place.Local]; ok2 {
					fb.chunkRem[id] = remP
				}
			}
			fb.bindName(ip.Name, id)
			return
		}
		scrut := fb.toPlace(val)
		fb.bindPat(x.Pat, scrut)

	case *syntax.ExprStmt:
		if me, ok := x.Expr.(*syntax.MacroExpr); ok && me.Mac != nil {
			if bname := fb.l.cp.BuiltinMacroName(me.Mac, fb.mod); bname != "" {
				fb.lowerBuiltinMacro(bname, me.Mac, nil)
				return
			}
			expExpr, expStmts := fb.l.cp.ExpandStmtMacro(me.Mac, fb.mod)
			if expExpr != nil {
				fb.lowerExpr(expExpr, nil)
			}
			for j, es := range expStmts {
				if fb.err != nil || fb.termSet(fb.cur) {
					break
				}
				rem := append(append([]syntax.Stmt{}, expStmts[j+1:]...), rest...)
				fb.lowerStmtWithRest(es, rem)
			}
			return
		}
		fb.lowerExpr(x.Expr, nil)

	case *syntax.MacroStmt:
		if bname := fb.l.cp.BuiltinMacroName(x.Mac, fb.mod); bname != "" {
			fb.lowerBuiltinMacro(bname, x.Mac, nil)
			return
		}
		expExpr, expStmts := fb.l.cp.ExpandStmtMacro(x.Mac, fb.mod)
		if expExpr != nil {
			fb.lowerExpr(expExpr, nil)
		}
		for j, es := range expStmts {
			if fb.err != nil || fb.termSet(fb.cur) {
				break
			}
			rem := append(append([]syntax.Stmt{}, expStmts[j+1:]...), rest...)
			fb.lowerStmtWithRest(es, rem)
		}

	case *syntax.ItemStmt:
		// BlockModule already collected local fn/struct/enum/const/impl/use into fb.mod!
		// Only record aliases when not already present in fb.mod.
		switch it := x.Item.(type) {
		case *syntax.FnItem:
			if fd, ok := fb.mod.Values[it.Name].(*interp.FnDef); ok {
				fb.localFns[it.Name] = fd
			} else {
				fb.localFns[it.Name] = &interp.FnDef{Name: it.Name, Item: it, Mod: fb.mod}
			}
		case *syntax.ConstItem:
			fb.localConsts[it.Name] = it
		case *syntax.StructItem:
			if td, ok := fb.mod.Types[it.Name].(*interp.TypeDef); ok {
				fb.localTypes[it.Name] = td
			}
		case *syntax.EnumItem:
			if td, ok := fb.mod.Types[it.Name].(*interp.TypeDef); ok {
				fb.localTypes[it.Name] = td
			}
		}
	}
}

// bindPat binds all pattern variables from place p into the current scope.
func isZeroSizedType(t *Type) bool {
	if t == nil {
		return false
	}
	if t.Kind == TyUnit {
		return true
	}
	if t.Kind == TyArray && t.Len == 0 {
		return true
	}
	if t.Kind == TyTuple && len(t.Elems) == 0 {
		return true
	}
	return false
}

func (fb *fnBuilder) isConstIdentPat(x *syntax.IdentPat) bool {
	if x == nil || x.ByRef || x.Mut || x.Sub != nil || x.Name == "" || x.Name == "_" {
		return false
	}
	if fb.localConsts != nil {
		if _, ok := fb.localConsts[x.Name]; ok {
			return true
		}
	}
	if fb.constArgs != nil {
		if _, ok := fb.constArgs[x.Name]; ok {
			return true
		}
	}
	p := &syntax.Path{Segments: []syntax.PathSegment{{Name: x.Name}}}
	if ent := fb.l.cp.ResolveValue(p, fb.mod); ent != nil {
		if cd, ok := ent.(*interp.ConstDef); ok && !cd.Static {
			return true
		}
	}
	return false
}

func (fb *fnBuilder) bindPat(pat syntax.Pat, p Place) {
	if pat == nil {
		return
	}
	switch x := pat.(type) {
	case *syntax.WildPat:
		return
	case *syntax.ParenPat:
		fb.bindPat(x.Elem, p)
	case *syntax.RefPat:
		elem := p.Type
		if elem != nil && elem.Kind == TyRef {
			elem = elem.Elem
			dp := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjDeref, Type: elem}), Type: elem}
			fb.bindPat(x.Elem, dp)
		} else {
			fb.bindPat(x.Elem, p)
		}
	case *syntax.IdentPat:
		// If ident matches a unit enum variant (e.g. `None`) or a `const` in pattern, don't bind a variable.
		if p.Type != nil && p.Type.Kind == TyOption && x.Name == "None" {
			return
		}
		if p.Type != nil && p.Type.Kind == TyEnum {
			if en := fb.l.enumMap[p.Type.Name]; en != nil {
				for _, v := range en.Variants {
					if v.Name == x.Name && len(v.Fields) == 0 {
						return
					}
				}
			}
		}
		if fb.isConstIdentPat(x) {
			return
		}
		ty := p.Type
		var val Operand
		if x.ByRef {
			refTy := &Type{Kind: TyRef, Elem: ty, Mut: x.Mut}
			tmp := fb.newTemp(refTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvRef, Place: p, Mut: x.Mut, Type: refTy})
			ty = refTy
			val = Operand{Kind: OpCopy, Place: tmp}
		} else {
			val = Operand{Kind: OpCopy, Place: p}
		}
		id := fb.newLocal(x.Name, ty, x.Mut)
		fb.emitAssign(Place{Local: id, Type: ty}, Rvalue{Kind: RvUse, Left: val, Type: ty})
		fb.bindName(x.Name, id)
		if x.Sub != nil {
			fb.bindPat(x.Sub, p)
		}
	case *syntax.TuplePat:
		p = fb.derefPlaceIfRef(p)
		if p.Type != nil && p.Type.Kind == TyTuple {
			restIdx := -1
			for i, ep := range x.Elems {
				if _, ok := ep.(*syntax.RestPat); ok {
					restIdx = i
					break
				}
			}
			n := len(p.Type.Elems)
			for i, ep := range x.Elems {
				if _, ok := ep.(*syntax.RestPat); ok {
					continue
				}
				fi := i
				if restIdx >= 0 && i > restIdx {
					fi = n - (len(x.Elems) - i)
				}
				if fi >= 0 && fi < n {
					fp := Place{
						Local: p.Local,
						Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjField, FieldIdx: fi, Type: p.Type.Elems[fi]}),
						Type:  p.Type.Elems[fi],
					}
					fb.bindPat(ep, fp)
				}
			}
		}
	case *syntax.TupleStructPat:
		// Auto-deref &Enum / &Option / &Result (match ergonomics!)
		refMut := false
		wasRef := false
		if p.Type != nil && p.Type.Kind == TyRef {
			wasRef = true
			refMut = p.Type.Mut
			p = fb.derefPlace(p)
		}
		vname := x.Path.Segments[len(x.Path.Segments)-1].Name
		if p.Type != nil && p.Type.Kind == TyOption && vname == "Some" && len(x.Elems) == 1 {
			fp := Place{
				Local: p.Local,
				Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: p.Type.Elem}),
				Type:  p.Type.Elem,
			}
			if wasRef {
				fp = fb.refOfPlace(fp, refMut)
			}
			fb.bindPat(x.Elems[0], fp)
			return
		}
		if p.Type != nil && p.Type.Kind == TyResult && (vname == "Ok" || vname == "Err") && len(x.Elems) == 1 {
			ft := p.Type.Ok
			fname := "ok"
			if vname == "Err" {
				ft = p.Type.Err
				fname = "err"
			}
			fp := Place{
				Local: p.Local,
				Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: fname, Type: ft}),
				Type:  ft,
			}
			if wasRef {
				fp = fb.refOfPlace(fp, refMut)
			}
			fb.bindPat(x.Elems[0], fp)
			return
		}
		if p.Type != nil && p.Type.Kind == TyEnum {
			if en := fb.l.enumMap[p.Type.Name]; en != nil {
				for vi, v := range en.Variants {
					if v.Name == vname {
						dp := Place{
							Local: p.Local,
							Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjDowncast, VariantIdx: vi, Type: p.Type}),
							Type:  p.Type,
						}
						for i, ep := range x.Elems {
							if i < len(v.Fields) {
								fp := Place{
									Local: dp.Local,
									Projs: append(append([]Projection{}, dp.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: v.Fields[i].Name, Type: v.Fields[i].Type}),
									Type:  v.Fields[i].Type,
								}
								if wasRef {
									fp = fb.refOfPlace(fp, refMut)
								}
								fb.bindPat(ep, fp)
							}
						}
						return
					}
				}
			}
		}
		if p.Type != nil && p.Type.Kind == TyStruct {
			if st := fb.l.structMap[p.Type.Name]; st != nil {
				for i, ep := range x.Elems {
					if i < len(st.Fields) {
						fp := Place{
							Local: p.Local,
							Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: st.Fields[i].Name, Type: st.Fields[i].Type}),
							Type:  st.Fields[i].Type,
						}
						if wasRef {
							fp = fb.refOfPlace(fp, refMut)
						}
						fb.bindPat(ep, fp)
					}
				}
			}
		}
	case *syntax.StructPat:
		wasRef := false
		refMut := false
		if p.Type != nil && p.Type.Kind == TyRef {
			wasRef = true
			refMut = p.Type.Mut
			p = fb.derefPlace(p)
		}
		vname := x.Path.Segments[len(x.Path.Segments)-1].Name
		if p.Type != nil && p.Type.Kind == TyEnum {
			if en := fb.l.enumMap[p.Type.Name]; en != nil {
				for vi, v := range en.Variants {
					if v.Name == vname {
						dp := Place{
							Local: p.Local,
							Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjDowncast, VariantIdx: vi, Type: p.Type}),
							Type:  p.Type,
						}
						for _, fpat := range x.Fields {
							for fi, fld := range v.Fields {
								if fld.Name == fpat.Name {
									fp := Place{
										Local: dp.Local,
										Projs: append(append([]Projection{}, dp.Projs...), Projection{Kind: ProjField, FieldIdx: fi, FieldName: fld.Name, Type: fld.Type}),
										Type:  fld.Type,
									}
									if wasRef {
										fp = fb.refOfPlace(fp, refMut)
									}
									if fpat.Pat != nil {
										fb.bindPat(fpat.Pat, fp)
									} else {
										id := fb.newLocal(fpat.Name, fp.Type, false)
										fb.emitAssign(Place{Local: id, Type: fp.Type}, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: fp}, Type: fp.Type})
										fb.bindName(fpat.Name, id)
									}
									break
								}
							}
						}
						return
					}
				}
			}
		}
		if p.Type != nil && p.Type.Kind == TyStruct {
			if st := fb.l.structMap[p.Type.Name]; st != nil {
				for _, fpat := range x.Fields {
					for fi, fld := range st.Fields {
						if fld.Name == fpat.Name {
							fp := Place{
								Local: p.Local,
								Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjField, FieldIdx: fi, FieldName: fld.Name, Type: fld.Type}),
								Type:  fld.Type,
							}
							if wasRef {
								fp = fb.refOfPlace(fp, refMut)
							}
							if fpat.Pat != nil {
								fb.bindPat(fpat.Pat, fp)
							} else {
								id := fb.newLocal(fpat.Name, fp.Type, false)
								fb.emitAssign(Place{Local: id, Type: fp.Type}, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: fp}, Type: fp.Type})
								fb.bindName(fpat.Name, id)
							}
							break
						}
					}
				}
			}
		}
	case *syntax.SlicePat:
		p = fb.derefPlaceIfRef(p)
		elemTy := fb.iterElemType(p)
		restIdx := -1
		for i, ep := range x.Elems {
			if _, ok := ep.(*syntax.RestPat); ok {
				restIdx = i
				break
			}
			if ip, ok := ep.(*syntax.IdentPat); ok {
				if _, ok2 := ip.Sub.(*syntax.RestPat); ok2 {
					restIdx = i
					break
				}
			}
		}
		if restIdx < 0 {
			for i, ep := range x.Elems {
				idxT := fb.newTemp(UsizeTy)
				fb.emitAssign(idxT, Rvalue{Kind: RvUse, Left: fb.intOp(int64(i), UsizeTy), Type: UsizeTy})
				fp := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxT.Local, Type: elemTy}), Type: elemTy}
				fb.bindPat(ep, fp)
			}
			return
		}
		for i := 0; i < restIdx; i++ {
			idxT := fb.newTemp(UsizeTy)
			fb.emitAssign(idxT, Rvalue{Kind: RvUse, Left: fb.intOp(int64(i), UsizeTy), Type: UsizeTy})
			fp := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxT.Local, Type: elemTy}), Type: elemTy}
			fb.bindPat(x.Elems[i], fp)
		}
		after := len(x.Elems) - 1 - restIdx
		lenP := fb.newTemp(UsizeTy)
		fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: p, Type: UsizeTy})
		if ip, ok := x.Elems[restIdx].(*syntax.IdentPat); ok {
			hiT := fb.newTemp(UsizeTy)
			fb.emitAssign(hiT, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(int64(after), UsizeTy), Type: UsizeTy})
			st := &Type{Kind: TySlice, Elem: elemTy}
			slTmp := fb.newTemp(st)
			fb.emitAssign(slTmp, Rvalue{Kind: RvSlice, Place: p, Left: fb.intOp(int64(restIdx), UsizeTy), Right: Operand{Kind: OpCopy, Place: hiT}, HasLo: true, HasHi: true, Type: st})
			id := fb.newLocal(ip.Name, st, ip.Mut)
			fb.emitAssign(Place{Local: id, Type: st}, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: slTmp}, Type: st})
			fb.bindName(ip.Name, id)
		}
		for j := 0; j < after; j++ {
			ep := x.Elems[restIdx+1+j]
			off := int64(after - j)
			idxT := fb.newTemp(UsizeTy)
			fb.emitAssign(idxT, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(off, UsizeTy), Type: UsizeTy})
			fp := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxT.Local, Type: elemTy}), Type: elemTy}
			fb.bindPat(ep, fp)
		}
	}
}

func (fb *fnBuilder) derefPlace(p Place) Place {
	elem := p.Type.Elem
	return Place{
		Local: p.Local,
		Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjDeref, Type: elem}),
		Type:  elem,
	}
}

func (fb *fnBuilder) derefPlaceIfRef(p Place) Place {
	for p.Type != nil && p.Type.Kind == TyRef {
		p = fb.derefPlace(p)
	}
	return p
}

func (fb *fnBuilder) refOfPlace(p Place, mut bool) Place {
	rt := &Type{Kind: TyRef, Elem: p.Type, Mut: mut}
	tmp := fb.newTemp(rt)
	fb.emitAssign(tmp, Rvalue{Kind: RvRef, Place: p, Mut: mut, Type: rt})
	return tmp
}

// matchPatBranch emits a branch from fb.cur to matchBB if pat matches scrut, else failBB.
func (fb *fnBuilder) matchPatBranch(pat syntax.Pat, scrut Place, matchBB, failBB BlockID) {
	switch x := pat.(type) {
	case *syntax.WildPat:
		fb.terminate(Terminator{Kind: TermGoto, Target: matchBB})
	case *syntax.ParenPat:
		fb.matchPatBranch(x.Elem, scrut, matchBB, failBB)
	case *syntax.RefPat:
		s := scrut
		if s.Type != nil && s.Type.Kind == TyRef {
			s = fb.derefPlace(s)
		}
		fb.matchPatBranch(x.Elem, s, matchBB, failBB)
	case *syntax.OrPat:
		for i, alt := range x.Alts {
			if i == len(x.Alts)-1 {
				fb.matchPatBranch(alt, scrut, matchBB, failBB)
			} else {
				nextTry := fb.newBlock()
				fb.matchPatBranch(alt, scrut, matchBB, nextTry)
				fb.cur = nextTry
			}
		}
	case *syntax.IdentPat:
		s := fb.derefPlaceIfRef(scrut)
		if s.Type != nil && s.Type.Kind == TyOption && x.Name == "None" {
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: s, Type: I32Ty})
			fb.terminate(Terminator{
				Kind:      TermSwitchInt,
				Discr:     Operand{Kind: OpCopy, Place: disc},
				Targets:   []SwitchTarget{{Value: 0, Target: matchBB}},
				Otherwise: failBB,
			})
			return
		}
		if s.Type != nil && s.Type.Kind == TyEnum {
			if en := fb.l.enumMap[s.Type.Name]; en != nil {
				for _, v := range en.Variants {
					if v.Name == x.Name && len(v.Fields) == 0 {
						disc := fb.newTemp(I32Ty)
						fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: s, Type: I32Ty})
						fb.terminate(Terminator{
							Kind:      TermSwitchInt,
							Discr:     Operand{Kind: OpCopy, Place: disc},
							Targets:   []SwitchTarget{{Value: v.Disc, Target: matchBB}},
							Otherwise: failBB,
						})
						return
					}
				}
			}
		}
		if fb.isConstIdentPat(x) {
			if isZeroSizedType(s.Type) {
				fb.terminate(Terminator{Kind: TermGoto, Target: matchBB})
				return
			}
			p := &syntax.Path{Segments: []syntax.PathSegment{{Name: x.Name}}}
			val := fb.coerce(fb.lowerPathExpr(&syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: x.Pos}, Path: p}, s.Type), s.Type)
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: s}, Right: val, Type: BoolTy})
			fb.terminate(Terminator{
				Kind:      TermSwitchInt,
				Discr:     Operand{Kind: OpCopy, Place: cmp},
				Targets:   []SwitchTarget{{Value: 1, Target: matchBB}},
				Otherwise: failBB,
			})
			return
		}
		if x.Sub != nil {
			fb.matchPatBranch(x.Sub, scrut, matchBB, failBB)
			return
		}
		fb.terminate(Terminator{Kind: TermGoto, Target: matchBB})
	case *syntax.PathPat:
		s := fb.derefPlaceIfRef(scrut)
		vname := x.Path.Segments[len(x.Path.Segments)-1].Name
		if s.Type != nil && s.Type.Kind == TyOption && vname == "None" {
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: s, Type: I32Ty})
			fb.terminate(Terminator{
				Kind:      TermSwitchInt,
				Discr:     Operand{Kind: OpCopy, Place: disc},
				Targets:   []SwitchTarget{{Value: 0, Target: matchBB}},
				Otherwise: failBB,
			})
			return
		}
		if s.Type != nil && s.Type.Kind == TyEnum {
			if en := fb.l.enumMap[s.Type.Name]; en != nil {
				for _, v := range en.Variants {
					if v.Name == vname {
						disc := fb.newTemp(I32Ty)
						fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: s, Type: I32Ty})
						fb.terminate(Terminator{
							Kind:      TermSwitchInt,
							Discr:     Operand{Kind: OpCopy, Place: disc},
							Targets:   []SwitchTarget{{Value: v.Disc, Target: matchBB}},
							Otherwise: failBB,
						})
						return
					}
				}
			}
		}
		// Const path comparison
		val := fb.lowerPathExpr(&syntax.PathExpr{Path: x.Path}, s.Type)
		cmp := fb.newTemp(BoolTy)
		fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: s}, Right: val, Type: BoolTy})
		fb.terminate(Terminator{
			Kind:      TermSwitchInt,
			Discr:     Operand{Kind: OpCopy, Place: cmp},
			Targets:   []SwitchTarget{{Value: 1, Target: matchBB}},
			Otherwise: failBB,
		})
	case *syntax.LitPat:
		s := fb.derefPlaceIfRef(scrut)
		litOp := fb.lowerExpr(x.Lit, s.Type)
		cmp := fb.newTemp(BoolTy)
		fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: s}, Right: litOp, Type: BoolTy})
		fb.terminate(Terminator{
			Kind:      TermSwitchInt,
			Discr:     Operand{Kind: OpCopy, Place: cmp},
			Targets:   []SwitchTarget{{Value: 1, Target: matchBB}},
			Otherwise: failBB,
		})
	case *syntax.RangePat:
		s := fb.derefPlaceIfRef(scrut)
		var cond Place
		hasCond := false
		if x.Lo != nil {
			loOp := fb.lowerExpr(x.Lo, s.Type)
			c := fb.newTemp(BoolTy)
			fb.emitAssign(c, Rvalue{Kind: RvBinary, Op: ">=", Left: Operand{Kind: OpCopy, Place: s}, Right: loOp, Type: BoolTy})
			cond, hasCond = c, true
		}
		if x.Hi != nil {
			hiOp := fb.lowerExpr(x.Hi, s.Type)
			op := "<"
			if x.Inclusive {
				op = "<="
			}
			c := fb.newTemp(BoolTy)
			fb.emitAssign(c, Rvalue{Kind: RvBinary, Op: op, Left: Operand{Kind: OpCopy, Place: s}, Right: hiOp, Type: BoolTy})
			if hasCond {
				both := fb.newTemp(BoolTy)
				fb.emitAssign(both, Rvalue{Kind: RvBinary, Op: "&", Left: Operand{Kind: OpCopy, Place: cond}, Right: Operand{Kind: OpCopy, Place: c}, Type: BoolTy})
				cond = both
			} else {
				cond, hasCond = c, true
			}
		}
		if !hasCond {
			fb.terminate(Terminator{Kind: TermGoto, Target: matchBB})
			return
		}
		fb.terminate(Terminator{
			Kind:      TermSwitchInt,
			Discr:     Operand{Kind: OpCopy, Place: cond},
			Targets:   []SwitchTarget{{Value: 1, Target: matchBB}},
			Otherwise: failBB,
		})
	case *syntax.TupleStructPat:
		s := fb.derefPlaceIfRef(scrut)
		vname := x.Path.Segments[len(x.Path.Segments)-1].Name
		if s.Type != nil && s.Type.Kind == TyOption {
			wantDisc := int64(0)
			if vname == "Some" {
				wantDisc = 1
			}
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: s, Type: I32Ty})
			innerBB := matchBB
			if vname == "Some" && len(x.Elems) == 1 && !isIrrefutable(x.Elems[0]) {
				innerBB = fb.newBlock()
			}
			fb.terminate(Terminator{
				Kind:      TermSwitchInt,
				Discr:     Operand{Kind: OpCopy, Place: disc},
				Targets:   []SwitchTarget{{Value: wantDisc, Target: innerBB}},
				Otherwise: failBB,
			})
			if innerBB != matchBB {
				fb.cur = innerBB
				fp := Place{
					Local: s.Local,
					Projs: append(append([]Projection{}, s.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: s.Type.Elem}),
					Type:  s.Type.Elem,
				}
				fb.matchPatBranch(x.Elems[0], fp, matchBB, failBB)
			}
			return
		}
		if s.Type != nil && s.Type.Kind == TyResult {
			wantDisc := int64(1)
			fname := "ok"
			ft := s.Type.Ok
			if vname == "Err" {
				wantDisc = 0
				fname = "err"
				ft = s.Type.Err
			}
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: s, Type: I32Ty})
			innerBB := matchBB
			if len(x.Elems) == 1 && !isIrrefutable(x.Elems[0]) {
				innerBB = fb.newBlock()
			}
			fb.terminate(Terminator{
				Kind:      TermSwitchInt,
				Discr:     Operand{Kind: OpCopy, Place: disc},
				Targets:   []SwitchTarget{{Value: wantDisc, Target: innerBB}},
				Otherwise: failBB,
			})
			if innerBB != matchBB {
				fb.cur = innerBB
				fp := Place{
					Local: s.Local,
					Projs: append(append([]Projection{}, s.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: fname, Type: ft}),
					Type:  ft,
				}
				fb.matchPatBranch(x.Elems[0], fp, matchBB, failBB)
			}
			return
		}
		if s.Type != nil && s.Type.Kind == TyEnum {
			if en := fb.l.enumMap[s.Type.Name]; en != nil {
				for vi, v := range en.Variants {
					if v.Name == vname {
						disc := fb.newTemp(I32Ty)
						fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: s, Type: I32Ty})
						checkFields := false
						for _, ep := range x.Elems {
							if !isIrrefutable(ep) {
								checkFields = true
							}
						}
						nextBB := matchBB
						if checkFields {
							nextBB = fb.newBlock()
						}
						fb.terminate(Terminator{
							Kind:      TermSwitchInt,
							Discr:     Operand{Kind: OpCopy, Place: disc},
							Targets:   []SwitchTarget{{Value: v.Disc, Target: nextBB}},
							Otherwise: failBB,
						})
						if checkFields {
							fb.cur = nextBB
							dp := Place{
								Local: s.Local,
								Projs: append(append([]Projection{}, s.Projs...), Projection{Kind: ProjDowncast, VariantIdx: vi, Type: s.Type}),
								Type:  s.Type,
							}
							for i, ep := range x.Elems {
								if i < len(v.Fields) && !isIrrefutable(ep) {
									fp := Place{
										Local: dp.Local,
										Projs: append(append([]Projection{}, dp.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: v.Fields[i].Name, Type: v.Fields[i].Type}),
										Type:  v.Fields[i].Type,
									}
									nxt := fb.newBlock()
									fb.matchPatBranch(ep, fp, nxt, failBB)
									fb.cur = nxt
								}
							}
							fb.terminate(Terminator{Kind: TermGoto, Target: matchBB})
						}
						return
					}
				}
			}
		}
		if s.Type != nil && s.Type.Kind == TyStruct {
			if st := fb.l.structMap[s.Type.Name]; st != nil {
				for i, ep := range x.Elems {
					if i < len(st.Fields) && !isIrrefutable(ep) {
						fp := Place{
							Local: s.Local,
							Projs: append(append([]Projection{}, s.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: st.Fields[i].Name, Type: st.Fields[i].Type}),
							Type:  st.Fields[i].Type,
						}
						nxt := fb.newBlock()
						fb.matchPatBranch(ep, fp, nxt, failBB)
						fb.cur = nxt
					}
				}
			}
		}
		fb.terminate(Terminator{Kind: TermGoto, Target: matchBB})
	case *syntax.StructPat:
		s := fb.derefPlaceIfRef(scrut)
		vname := x.Path.Segments[len(x.Path.Segments)-1].Name
		if s.Type != nil && s.Type.Kind == TyStruct {
			if st := fb.l.structMap[s.Type.Name]; st != nil {
				for _, fpat := range x.Fields {
					if fpat.Pat == nil || isIrrefutable(fpat.Pat) {
						continue
					}
					for fi, fld := range st.Fields {
						if fld.Name == fpat.Name {
							fp := Place{
								Local: s.Local,
								Projs: append(append([]Projection{}, s.Projs...), Projection{Kind: ProjField, FieldIdx: fi, FieldName: fld.Name, Type: fld.Type}),
								Type:  fld.Type,
							}
							nxt := fb.newBlock()
							fb.matchPatBranch(fpat.Pat, fp, nxt, failBB)
							fb.cur = nxt
							break
						}
					}
				}
			}
			fb.terminate(Terminator{Kind: TermGoto, Target: matchBB})
			return
		}
		if s.Type != nil && s.Type.Kind == TyEnum {
			if en := fb.l.enumMap[s.Type.Name]; en != nil {
				for vi, v := range en.Variants {
					if v.Name == vname {
						disc := fb.newTemp(I32Ty)
						fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: s, Type: I32Ty})
						checkFields := false
						for _, fpat := range x.Fields {
							if fpat.Pat != nil && !isIrrefutable(fpat.Pat) {
								checkFields = true
							}
						}
						nextBB := matchBB
						if checkFields {
							nextBB = fb.newBlock()
						}
						fb.terminate(Terminator{
							Kind:      TermSwitchInt,
							Discr:     Operand{Kind: OpCopy, Place: disc},
							Targets:   []SwitchTarget{{Value: v.Disc, Target: nextBB}},
							Otherwise: failBB,
						})
						if checkFields {
							fb.cur = nextBB
							dp := Place{
								Local: s.Local,
								Projs: append(append([]Projection{}, s.Projs...), Projection{Kind: ProjDowncast, VariantIdx: vi, Type: s.Type}),
								Type:  s.Type,
							}
							for _, fpat := range x.Fields {
								if fpat.Pat == nil || isIrrefutable(fpat.Pat) {
									continue
								}
								for fi, fld := range v.Fields {
									if fld.Name == fpat.Name {
										fp := Place{
											Local: dp.Local,
											Projs: append(append([]Projection{}, dp.Projs...), Projection{Kind: ProjField, FieldIdx: fi, FieldName: fld.Name, Type: fld.Type}),
											Type:  fld.Type,
										}
										nxt := fb.newBlock()
										fb.matchPatBranch(fpat.Pat, fp, nxt, failBB)
										fb.cur = nxt
										break
									}
								}
							}
							fb.terminate(Terminator{Kind: TermGoto, Target: matchBB})
						}
						return
					}
				}
			}
		}
		fb.terminate(Terminator{Kind: TermGoto, Target: matchBB})
	case *syntax.TuplePat:
		s := fb.derefPlaceIfRef(scrut)
		if s.Type != nil && s.Type.Kind == TyTuple {
			restIdx := -1
			for i, ep := range x.Elems {
				if _, ok := ep.(*syntax.RestPat); ok {
					restIdx = i
					break
				}
			}
			n := len(s.Type.Elems)
			for i, ep := range x.Elems {
				if _, ok := ep.(*syntax.RestPat); ok || isIrrefutable(ep) {
					continue
				}
				fi := i
				if restIdx >= 0 && i > restIdx {
					fi = n - (len(x.Elems) - i)
				}
				if fi >= 0 && fi < n {
					fp := Place{
						Local: s.Local,
						Projs: append(append([]Projection{}, s.Projs...), Projection{Kind: ProjField, FieldIdx: fi, Type: s.Type.Elems[fi]}),
						Type:  s.Type.Elems[fi],
					}
					nxt := fb.newBlock()
					fb.matchPatBranch(ep, fp, nxt, failBB)
					fb.cur = nxt
				}
			}
		}
		fb.terminate(Terminator{Kind: TermGoto, Target: matchBB})
	case *syntax.SlicePat:
		s := fb.derefPlaceIfRef(scrut)
		elemTy := fb.iterElemType(s)
		restIdx := -1
		for i, ep := range x.Elems {
			if _, ok := ep.(*syntax.RestPat); ok {
				restIdx = i
				break
			}
			if ip, ok := ep.(*syntax.IdentPat); ok {
				if _, ok2 := ip.Sub.(*syntax.RestPat); ok2 {
					restIdx = i
					break
				}
			}
		}
		lenP := fb.newTemp(UsizeTy)
		fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: s, Type: UsizeTy})
		cmp := fb.newTemp(BoolTy)
		if restIdx < 0 {
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(int64(len(x.Elems)), UsizeTy), Type: BoolTy})
		} else {
			minLen := int64(len(x.Elems) - 1)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: ">=", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(minLen, UsizeTy), Type: BoolTy})
		}
		lenOkBB := fb.newBlock()
		fb.terminate(Terminator{
			Kind:      TermSwitchInt,
			Discr:     Operand{Kind: OpCopy, Place: cmp},
			Targets:   []SwitchTarget{{Value: 1, Target: lenOkBB}},
			Otherwise: failBB,
		})
		fb.cur = lenOkBB
		// Now check every non-irrefutable element sub-pattern!
		beforeEnd := len(x.Elems)
		if restIdx >= 0 {
			beforeEnd = restIdx
		}
		for i := 0; i < beforeEnd; i++ {
			ep := x.Elems[i]
			if isIrrefutable(ep) {
				continue
			}
			idxT := fb.newTemp(UsizeTy)
			fb.emitAssign(idxT, Rvalue{Kind: RvUse, Left: fb.intOp(int64(i), UsizeTy), Type: UsizeTy})
			fp := Place{Local: s.Local, Projs: append(append([]Projection{}, s.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxT.Local, Type: elemTy}), Type: elemTy}
			nxt := fb.newBlock()
			fb.matchPatBranch(ep, fp, nxt, failBB)
			fb.cur = nxt
		}
		if restIdx >= 0 {
			after := len(x.Elems) - 1 - restIdx
			for j := 0; j < after; j++ {
				ep := x.Elems[restIdx+1+j]
				if isIrrefutable(ep) {
					continue
				}
				off := int64(after - j)
				idxT := fb.newTemp(UsizeTy)
				fb.emitAssign(idxT, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(off, UsizeTy), Type: UsizeTy})
				fp := Place{Local: s.Local, Projs: append(append([]Projection{}, s.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxT.Local, Type: elemTy}), Type: elemTy}
				nxt := fb.newBlock()
				fb.matchPatBranch(ep, fp, nxt, failBB)
				fb.cur = nxt
			}
		}
		fb.terminate(Terminator{Kind: TermGoto, Target: matchBB})
	default:
		fb.terminate(Terminator{Kind: TermGoto, Target: matchBB})
	}
}

func isIrrefutable(pat syntax.Pat) bool {
	if pat == nil {
		return true
	}
	switch x := pat.(type) {
	case *syntax.WildPat:
		return true
	case *syntax.IdentPat:
		return x.Sub == nil && x.Name != "None" && (len(x.Name) == 0 || x.Name[0] < 'A' || x.Name[0] > 'Z')
	case *syntax.ParenPat:
		return isIrrefutable(x.Elem)
	case *syntax.RefPat:
		return isIrrefutable(x.Elem)
	}
	return false
}

// parseIntLit parses a Rust integer literal text (supports 0x, 0o, 0b, underscores, and type suffix).
func parseIntLit(text string, want *Type) (int64, uint64, *Type) {
	s := strings.ReplaceAll(text, "_", "")
	var suffix string
	// Check type suffixes (longest first).
	for _, suf := range []string{"isize", "usize", "i128", "u128", "i64", "u64", "i32", "u32", "i16", "u16", "i8", "u8"} {
		if strings.HasSuffix(s, suf) {
			// Avoid mis-parsing hex digits 'a'-'f' before suffix? None of i/u start with a-f!
			suffix = suf
			s = strings.TrimSuffix(s, suf)
			break
		}
	}
	base := 10
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		base = 16
		s = s[2:]
	} else if strings.HasPrefix(s, "0o") || strings.HasPrefix(s, "0O") {
		base = 8
		s = s[2:]
	} else if strings.HasPrefix(s, "0b") || strings.HasPrefix(s, "0B") {
		base = 2
		s = s[2:]
	}
	u, _ := strconv.ParseUint(s, base, 64)
	ty := primTypeByName(suffix)
	if ty == nil {
		if want != nil && want.IsInt() {
			ty = want
		} else {
			ty = I32Ty
		}
	}
	return int64(u), u, ty
}

func parseFloatLit(text string, want *Type) (float64, *Type) {
	s := strings.ReplaceAll(text, "_", "")
	var suffix string
	if strings.HasSuffix(s, "f32") {
		suffix = "f32"
		s = strings.TrimSuffix(s, "f32")
	} else if strings.HasSuffix(s, "f64") {
		suffix = "f64"
		s = strings.TrimSuffix(s, "f64")
	}
	f, _ := strconv.ParseFloat(s, 64)
	ty := primTypeByName(suffix)
	if ty == nil {
		if want != nil && want.IsFloat() {
			ty = want
		} else {
			ty = F64Ty
		}
	}
	return f, ty
}

// inferGenericBuilderHint infers generic type arguments for `let mut x = Builder::new(); ... x.into_inner()`
// by matching the consuming method's return type AST against the enclosing function's return type.
func (fb *fnBuilder) inferGenericBuilderHint(varName string, initExpr syntax.Expr, rest []syntax.Stmt) *Type {
	if fb.fn == nil || fb.fn.RetType == nil || initExpr == nil || len(rest) == 0 {
		return nil
	}
	ce, ok := unwrapParens(initExpr).(*syntax.CallExpr)
	if !ok {
		return nil
	}
	pe, ok := unwrapParens(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
		return nil
	}
	typePath := &syntax.Path{Global: pe.Path.Global, Segments: pe.Path.Segments[:len(pe.Path.Segments)-1]}
	if typePath.Segments[len(typePath.Segments)-1].Args != nil {
		return nil
	}
	ent := fb.l.cp.ResolveType(typePath, fb.mod)
	td, ok := ent.(*interp.TypeDef)
	if !ok || td == nil || len(td.Generics) == 0 {
		return nil
	}
	// Find `varName.method()` in tail expr or `return varName.method()`.
	var findMethod func(stmts []syntax.Stmt) string
	findMethod = func(stmts []syntax.Stmt) string {
		for i, s := range stmts {
			if es, okS := s.(*syntax.ExprStmt); okS {
				e := unwrapParens(es.Expr)
				if re, isRet := e.(*syntax.ReturnExpr); isRet && re.X != nil {
					e = unwrapParens(re.X)
				} else if i != len(stmts)-1 || es.Semi {
					if be, isBlk := e.(*syntax.BlockExpr); isBlk {
						if m := findMethod(be.Stmts); m != "" {
							return m
						}
					}
					continue
				}
				if mc, isMC := e.(*syntax.MethodCallExpr); isMC && len(mc.Args) == 0 {
					if rpe, isP := unwrapParens(mc.Recv).(*syntax.PathExpr); isP && len(rpe.Path.Segments) == 1 && rpe.Path.Segments[0].Name == varName {
						return mc.Method
					}
				}
			}
		}
		return ""
	}
	methodName := findMethod(rest)
	if methodName == "" {
		return nil
	}
	gset := map[string]bool{}
	for _, gp := range td.Generics {
		gset[gp] = true
	}
	for _, im := range td.Impls {
		fn, has := im.Fns[methodName]
		if !has || fn == nil || fn.Item == nil || fn.Item.Sig.Ret == nil {
			continue
		}
		inferred := map[string]*Type{}
		// Map impl param names to td.Generics if they differ.
		implGset := map[string]bool{}
		for _, p := range im.Params {
			implGset[p] = true
		}
		for gp := range gset {
			implGset[gp] = true
		}
		fb.inferTypeParamFromAST(fn.Item.Sig.Ret, fb.fn.RetType, implGset, inferred)
		if len(inferred) == 0 {
			continue
		}
		gargs := make([]*Type, len(td.Generics))
		allFound := true
		for i, gp := range td.Generics {
			if inferred[gp] != nil {
				gargs[i] = inferred[gp]
			} else if i < len(im.Params) && inferred[im.Params[i]] != nil {
				gargs[i] = inferred[im.Params[i]]
			} else {
				allFound = false
				break
			}
		}
		if allFound {
			return fb.l.instantiateTypeDef(td, gargs)
		}
	}
	return nil
}

// inferLetHintFromStmts performs a side-effect-free forward AST lookahead over subsequent
// statements in the same block to infer a concrete type hint for an unannotated `let x = ...;`
// (e.g. `let i = &Cell::new(0); r(i);` or `let state = Rc::new(Cell::new(0)); Field::new(1, state.clone());`).
func (fb *fnBuilder) inferLetHintFromStmts(varName string, rest []syntax.Stmt) *Type {
	// Match how `e` references `varName`:
	// kind: 0 = no match, 1 = direct `x` or `x.clone()`, 2 = `&x` / `&mut x`, 3 = `&*x`
	matchVarUse := func(e syntax.Expr) int {
		e = unwrapParens(e)
		if pe, ok := e.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == varName {
			return 1
		}
		if mc, ok := e.(*syntax.MethodCallExpr); ok && mc.Method == "clone" && len(mc.Args) == 0 {
			if pe, ok2 := unwrapParens(mc.Recv).(*syntax.PathExpr); ok2 && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == varName {
				return 1
			}
		}
		if re, ok := e.(*syntax.RefExpr); ok {
			inner := unwrapParens(re.X)
			if pe, ok2 := inner.(*syntax.PathExpr); ok2 && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == varName {
				return 2
			}
			if ue, ok2 := inner.(*syntax.UnaryExpr); ok2 && ue.Op == "*" {
				if pe, ok3 := unwrapParens(ue.X).(*syntax.PathExpr); ok3 && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == varName {
					return 3
				}
			}
		}
		return 0
	}

	unwrapHint := func(paramTy *Type, kind int) *Type {
		if paramTy == nil || paramTy.Kind == TyUnit || paramTy.Kind == TyNever {
			return nil
		}
		switch kind {
		case 1:
			return paramTy
		case 2:
			if paramTy.Kind == TyRef && paramTy.Elem != nil {
				return paramTy.Elem
			}
			if paramTy.Kind == TySlice {
				return paramTy
			}
		case 3:
			if paramTy.Kind == TyRef && paramTy.Elem != nil {
				return &Type{Kind: TyBox, Elem: paramTy.Elem}
			}
		}
		return nil
	}

	hasUnboundGeneric := func(t syntax.Type, fn *interp.FnDef) bool {
		if t == nil || fn == nil || fn.Item == nil {
			return false
		}
		gps := map[string]bool{}
		for _, gp := range fn.Item.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				gps[gp.Name] = true
			}
		}
		if fn.Impl != nil {
			for _, gp := range fn.Impl.Params {
				gps[gp] = true
			}
		}
		if len(gps) == 0 {
			return false
		}
		var check func(ty syntax.Type) bool
		check = func(ty syntax.Type) bool {
			if ty == nil {
				return false
			}
			switch x := ty.(type) {
			case *syntax.PathType:
				if len(x.Path.Segments) == 1 && gps[x.Path.Segments[0].Name] {
					return true
				}
				for _, seg := range x.Path.Segments {
					if seg.Args != nil {
						for _, ga := range seg.Args.Args {
							if check(ga.Type) {
								return true
							}
						}
					}
				}
			case *syntax.RefType:
				return check(x.Elem)
			case *syntax.PtrType:
				return check(x.Elem)
			case *syntax.SliceType:
				return check(x.Elem)
			case *syntax.ArrayType:
				return check(x.Elem)
			case *syntax.TupleType:
				for _, el := range x.Elems {
					if check(el) {
						return true
					}
				}
			}
			return false
		}
		return check(t)
	}

	matchRetHint := func(retExpr syntax.Expr) *Type {
		if retExpr == nil || fb.fn == nil || fb.fn.RetType == nil {
			return nil
		}
		retExpr = unwrapParens(retExpr)
		if kind := matchVarUse(retExpr); kind != 0 {
			if h := unwrapHint(fb.fn.RetType, kind); h != nil {
				return h
			}
		}
		if ce, ok := retExpr.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
			if pe, ok2 := unwrapParens(ce.Fn).(*syntax.PathExpr); ok2 && len(pe.Path.Segments) >= 1 {
				last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
				if kind := matchVarUse(ce.Args[0]); kind != 0 {
					if last == "Ok" && fb.fn.RetType.Kind == TyResult && fb.fn.RetType.Ok != nil {
						if h := unwrapHint(fb.fn.RetType.Ok, kind); h != nil {
							return h
						}
					} else if last == "Err" && fb.fn.RetType.Kind == TyResult && fb.fn.RetType.Err != nil {
						if h := unwrapHint(fb.fn.RetType.Err, kind); h != nil {
							return h
						}
					} else if last == "Some" && fb.fn.RetType.Kind == TyOption && fb.fn.RetType.Elem != nil {
						if h := unwrapHint(fb.fn.RetType.Elem, kind); h != nil {
							return h
						}
					}
				}
			}
		}
		if me, ok := retExpr.(*syntax.MatchExpr); ok && matchVarUse(me.X) == 1 && len(me.Arms) == 2 {
			// Pattern: `match varName { Ok(v) => Ok(v), Err(err) => Err(self.fix_position(err)) }`
			if fb.fn.RetType.Kind == TyResult {
				hasOk, hasErr := false, false
				for _, arm := range me.Arms {
					if tp, isTP := arm.Pat.(*syntax.TupleStructPat); isTP && tp.Path != nil && len(tp.Path.Segments) > 0 {
						nm := tp.Path.Segments[len(tp.Path.Segments)-1].Name
						if nm == "Ok" {
							hasOk = true
						} else if nm == "Err" {
							hasErr = true
						}
					}
				}
				if hasOk && hasErr {
					return fb.fn.RetType
				}
			}
		}
		return nil
	}

	var scanExpr func(e syntax.Expr) *Type
	var scanStmts func(stmts []syntax.Stmt) *Type

	scanExpr = func(e syntax.Expr) *Type {
		if e == nil {
			return nil
		}
		switch x := e.(type) {
		case *syntax.ParenExpr:
			return scanExpr(x.X)
		case *syntax.BlockExpr:
			if x != nil {
				return scanStmts(x.Stmts)
			}
		case *syntax.CallExpr:
			if pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr); ok && len(pe.Path.Segments) >= 1 {
				var fn *interp.FnDef
				var fnSelf *Type
				if len(pe.Path.Segments) == 1 {
					nm := pe.Path.Segments[0].Name
					if lf, ok2 := fb.localFns[nm]; ok2 {
						fn = lf
					} else if ent := fb.l.cp.ResolveValue(pe.Path, fb.mod); ent != nil {
						if fd, ok3 := ent.(*interp.FnDef); ok3 {
							fn = fd
						}
					}
				} else {
					last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
					typePath := &syntax.Path{Segments: pe.Path.Segments[:len(pe.Path.Segments)-1]}
					if ent := fb.l.cp.ResolveType(typePath, fb.mod); ent != nil {
						if td, ok2 := ent.(*interp.TypeDef); ok2 && len(td.Generics) == 0 {
							st := fb.l.instantiateTypeDef(td, nil)
							if fd, _, _ := fb.l.lookupMethod(st, last); fd != nil {
								fn = fd
								fnSelf = st
							}
						}
					}
				}
				if fn != nil && fn.Item != nil && fn.Item.Sig.SelfParam == nil {
					for i, ae := range x.Args {
						if kind := matchVarUse(ae); kind != 0 && i < len(fn.Item.Sig.Params) {
							ptAst := fn.Item.Sig.Params[i].Type
							if !containsInfer(ptAst) && !hasUnboundGeneric(ptAst, fn) {
								pt := fb.l.resolveType(ptAst, fn.Mod, fnSelf, nil)
								if h := unwrapHint(pt, kind); h != nil {
									return h
								}
							}
						}
					}
				}
				// Also check local fn-ptr / closure variables (e.g. `compress(blocks)` where `compress: impl FnMut(&[Block<U64>])`)!
				if fn == nil && len(pe.Path.Segments) == 1 {
					if lp, found := fb.lookupVarPlace(pe.Path.Segments[0].Name); found && lp.Type != nil {
						lt := lp.Type
						for lt != nil && lt.Kind == TyRef {
							lt = lt.Elem
						}
						var paramTys []*Type
						if lt != nil && lt.Kind == TyFnPtr {
							paramTys = lt.Elems
						} else if lt != nil && lt.Kind == TyStruct {
							if ci := fb.l.closureTypes[lt.Name]; ci != nil {
								paramTys = ci.Params
							}
						}
						for i, ae := range x.Args {
							if kind := matchVarUse(ae); kind != 0 && i < len(paramTys) {
								if h := unwrapHint(paramTys[i], kind); h != nil {
									return h
								}
							}
						}
					}
				}
				// Also check enum tuple-variant constructors (e.g. `Value::Array(vec)` -> `vec: Vec<Value>`)!
				if fn == nil {
					if ent := fb.l.cp.ResolveValue(pe.Path, fb.mod); ent != nil {
						if vd, okV := ent.(*interp.VariantDef); okV && vd.Def != nil && len(vd.Def.Generics) == 0 {
							for i, ae := range x.Args {
								if kind := matchVarUse(ae); kind != 0 && i < len(vd.Fields) {
									ftAst := vd.Fields[i].Type
									if !containsInfer(ftAst) {
										ft := fb.l.resolveType(ftAst, vd.Def.Mod, nil, nil)
										if h := unwrapHint(ft, kind); h != nil {
											return h
										}
									}
								}
							}
						} else if td, okT := ent.(*interp.TypeDef); okT && td.Kind == interp.TDStruct && len(td.Generics) == 0 {
							for i, ae := range x.Args {
								if kind := matchVarUse(ae); kind != 0 && i < len(td.Fields) {
									ftAst := td.Fields[i].Type
									if !containsInfer(ftAst) {
										ft := fb.l.resolveType(ftAst, td.Mod, nil, nil)
										if h := unwrapHint(ft, kind); h != nil {
											return h
										}
									}
								}
							}
						}
					}
				}
			}
			for _, ae := range x.Args {
				if h := scanExpr(ae); h != nil {
					return h
				}
			}
		case *syntax.MethodCallExpr:
			// Infer argument hints from method calls on already-typed local/field receivers
			// (e.g. `vec.push(elem)`, `values.insert(k, v)`, `self.inner.finalize_variable_core(buf, &mut full_res)`).
			var resolveRecvTy func(re syntax.Expr) *Type
			resolveRecvTy = func(re syntax.Expr) *Type {
				re = unwrapParens(re)
				switch rx := re.(type) {
				case *syntax.PathExpr:
					if len(rx.Path.Segments) == 1 {
						if rp, found := fb.lookupVarPlace(rx.Path.Segments[0].Name); found {
							return rp.Type
						}
					}
				case *syntax.FieldExpr:
					bt := resolveRecvTy(rx.X)
					for bt != nil && (bt.Kind == TyRef || bt.Kind == TyBox || bt.Kind == TyRc) {
						bt = bt.Elem
					}
					if bt != nil && bt.Kind == TyStruct {
						if sd := fb.l.structMap[bt.Name]; sd != nil {
							for _, fld := range sd.Fields {
								if fld.Name == rx.Name {
									return fld.Type
								}
							}
						}
					}
				}
				return nil
			}
			if rty := resolveRecvTy(x.Recv); rty != nil {
				for rty != nil && (rty.Kind == TyRef || rty.Kind == TyBox || rty.Kind == TyRc) {
					rty = rty.Elem
				}
				if rty != nil {
					if rty.Kind == TyVec && x.Method == "push" && len(x.Args) == 1 {
						if kind := matchVarUse(x.Args[0]); kind != 0 {
							if h := unwrapHint(rty.Elem, kind); h != nil {
								return h
							}
						}
					} else if rty.Kind == TyHashMap && x.Method == "insert" && len(x.Args) == 2 {
						if kind := matchVarUse(x.Args[0]); kind != 0 {
							if h := unwrapHint(rty.Key, kind); h != nil {
								return h
							}
						}
						if kind := matchVarUse(x.Args[1]); kind != 0 {
							if h := unwrapHint(rty.Val, kind); h != nil {
								return h
							}
						}
					} else if rty.Kind == TyStruct || rty.Kind == TyEnum {
						if mfn, mst, msub := fb.l.lookupMethod(rty, x.Method); mfn != nil && mfn.Item != nil {
							for i, ae := range x.Args {
								if kind := matchVarUse(ae); kind != 0 && i < len(mfn.Item.Sig.Params) {
									ptAst := mfn.Item.Sig.Params[i].Type
									if !containsInfer(ptAst) && !hasUnboundGeneric(ptAst, mfn) {
										pt := fb.l.resolveType(ptAst, mfn.Mod, mst, msub)
										if h := unwrapHint(pt, kind); h != nil {
											return h
										}
									}
								}
							}
						}
					}
				}
			}
			if h := scanExpr(x.Recv); h != nil {
				return h
			}
			for _, ae := range x.Args {
				if h := scanExpr(ae); h != nil {
					return h
				}
			}
		case *syntax.StructExpr:
			if x.Path != nil {
				if ent := fb.l.cp.ResolveType(x.Path, fb.mod); ent != nil {
					if td, ok := ent.(*interp.TypeDef); ok && td.Kind == interp.TDStruct && len(td.Generics) == 0 {
						st := fb.l.instantiateTypeDef(td, nil)
						if sdef := fb.l.structMap[st.Name]; sdef != nil {
							for _, fi := range x.Fields {
								if kind := matchVarUse(fi.Value); kind != 0 {
									for _, sf := range sdef.Fields {
										if sf.Name == fi.Name {
											if h := unwrapHint(sf.Type, kind); h != nil {
												return h
											}
										}
									}
								}
							}
						}
					}
				}
			}
			for _, fi := range x.Fields {
				if h := scanExpr(fi.Value); h != nil {
					return h
				}
			}
		case *syntax.ClosureExpr:
			return scanExpr(x.Body)
		case *syntax.IfExpr:
			if h := scanExpr(x.Cond); h != nil {
				return h
			}
			if h := scanExpr(x.Then); h != nil {
				return h
			}
			if x.Else != nil {
				return scanExpr(x.Else)
			}
		case *syntax.LoopExpr:
			return scanExpr(x.Body)
		case *syntax.WhileExpr:
			if h := scanExpr(x.Cond); h != nil {
				return h
			}
			return scanExpr(x.Body)
		case *syntax.ForExpr:
			if h := scanExpr(x.Iter); h != nil {
				return h
			}
			return scanExpr(x.Body)
		case *syntax.MatchExpr:
			if h := scanExpr(x.X); h != nil {
				return h
			}
			for _, arm := range x.Arms {
				if h := scanExpr(arm.Body); h != nil {
					return h
				}
			}
		case *syntax.TupleExpr:
			for _, el := range x.Elems {
				if h := scanExpr(el); h != nil {
					return h
				}
			}
		case *syntax.ArrayExpr:
			for _, el := range x.Elems {
				if h := scanExpr(el); h != nil {
					return h
				}
			}
		case *syntax.RefExpr:
			return scanExpr(x.X)
		case *syntax.UnaryExpr:
			return scanExpr(x.X)
		case *syntax.BinaryExpr:
			if h := scanExpr(x.L); h != nil {
				return h
			}
			return scanExpr(x.R)
		case *syntax.ReturnExpr:
			if h := matchRetHint(x.X); h != nil {
				return h
			}
			return scanExpr(x.X)
		case *syntax.FormatArgsExpr:
			for _, ae := range x.Args {
				if h := scanExpr(ae); h != nil {
					return h
				}
			}
		case *syntax.BuiltinExpr:
			if x.Fmt != nil {
				return scanExpr(x.Fmt)
			}
		case *syntax.MacroExpr:
			if x.Mac != nil {
				if exp := fb.l.cp.ExpandExprMacro(x.Mac, fb.mod); exp != nil {
					return scanExpr(exp)
				}
			}
		}
		return nil
	}

	scanStmts = func(stmts []syntax.Stmt) *Type {
		for _, s := range stmts {
			switch st := s.(type) {
			case *syntax.LetStmt:
				if st.Type != nil && !containsInfer(st.Type) && st.Init != nil {
					if kind := matchVarUse(st.Init); kind != 0 {
						lt := fb.l.resolveType(st.Type, fb.mod, fb.selfTy, fb.tyArgs)
						if h := unwrapHint(lt, kind); h != nil {
							return h
						}
					}
				}
				if h := scanExpr(st.Init); h != nil {
					return h
				}
				// Stop if `varName` is shadowed in this block!
				if ip, ok := st.Pat.(*syntax.IdentPat); ok && ip.Name == varName {
					return nil
				}
			case *syntax.ExprStmt:
				if !st.Semi {
					if h := matchRetHint(st.Expr); h != nil {
						return h
					}
				}
				if h := scanExpr(st.Expr); h != nil {
					return h
				}
			case *syntax.MacroStmt:
				if st.Mac != nil {
					if exp := fb.l.cp.ExpandExprMacro(st.Mac, fb.mod); exp != nil {
						if h := scanExpr(exp); h != nil {
							return h
						}
					}
				}
			}
		}
		return nil
	}

	return scanStmts(rest)
}

func (fb *fnBuilder) inferPatHintFromStmts(pat syntax.Pat, stmts []syntax.Stmt) *Type {
	if pat == nil || len(stmts) == 0 {
		return nil
	}
	switch p := pat.(type) {
	case *syntax.ParenPat:
		return fb.inferPatHintFromStmts(p.Elem, stmts)
	case *syntax.IdentPat:
		if p.Name == "" || p.Name == "_" {
			return nil
		}
		return fb.inferLetHintFromStmts(p.Name, stmts)
	case *syntax.TuplePat:
		elems := make([]*Type, len(p.Elems))
		anyFound := false
		for i, el := range p.Elems {
			elems[i] = fb.inferPatHintFromStmts(el, stmts)
			if elems[i] != nil {
				anyFound = true
			}
		}
		if !anyFound {
			return nil
		}
		for i, et := range elems {
			if et == nil {
				return nil
			}
			elems[i] = et
		}
		return &Type{Kind: TyTuple, Elems: elems}
	case *syntax.TupleStructPat:
		if p.Path != nil && len(p.Path.Segments) > 0 && len(p.Elems) == 1 {
			nm := p.Path.Segments[len(p.Path.Segments)-1].Name
			inner := fb.inferPatHintFromStmts(p.Elems[0], stmts)
			if inner != nil {
				switch nm {
				case "Some":
					return &Type{Kind: TyOption, Elem: inner}
				case "Ok":
					return &Type{Kind: TyResult, Ok: inner, Err: nil}
				case "Err":
					return &Type{Kind: TyResult, Ok: nil, Err: inner}
				}
			}
		}
	}
	return nil
}
