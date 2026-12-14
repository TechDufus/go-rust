package mir

import (
	"fmt"
	"reflect"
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
	// dropDepth is len(scopeDropVars) when the loop began: `break` /
	// `continue` drop the locals of the scopes opened since (the body's).
	dropDepth int
	// block marks a labeled block (`'a: { .. }`): only `break 'a` targets it.
	block bool
	// broke is set once a `break` targets this loop: a loop without one
	// never yields a value (its type is `!`).
	broke bool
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
	l             *lowerer
	fn            *Function
	def           *interp.FnDef
	mod           *interp.Module
	selfTy        *Type
	tyArgs        map[string]*Type
	constArgs     map[string]int64
	cur           BlockID
	scopes        []map[string]LocalID
	scopeDropVars [][]LocalID
	movedLocals   map[LocalID]bool
	noDropLocals  map[LocalID]bool
	// stmtDepth is the scope depth of the statement being lowered (0: none);
	// see markStmtTemp.
	stmtDepth int
	// localFnDepth is the scope depth of the block declaring each local fn:
	// a local bound in that block or deeper shadows it, one outside does not.
	localFnDepth map[*interp.FnDef]int
	// emptyVecLet is set while scanning the uses of a `let v = Vec::new()`;
	// closureArgScan counts closure-argument bodies being scanned with
	// bound-typed params (see scanClosureArgWithBound).
	emptyVecLet    bool
	closureArgScan int
	// syncVecWrap is set while scanning the uses of a `let x =
	// Arc::new(Mutex::new(Vec::new()))` (any nesting of Arc/Rc/Mutex/RwLock/
	// RefCell around an empty Vec): it builds the binding's type from an
	// element type that a `x.lock().unwrap().push(e)` shows.
	syncVecWrap func(elem *Type) *Type
	// defaultRefTemps are the borrows made for match ergonomics' default
	// by-ref binding mode (see defaultBindRef).
	defaultRefTemps map[LocalID]bool
	// extendRefTemp is set while lowering a `let` initializer `&rvalue`:
	// the borrowed temporary is extended to the binding's scope.
	extendRefTemp bool
	// mutPlace marks the place being lowered as written or mutably borrowed
	// (a user `*x` in it derefs through DerefMut); see lowerMutPlace.
	mutPlace bool
	// arrayLitInit is set while inferring the hint of a `let` initialized by an
	// array literal, the only initializer an element-only array hint can type.
	arrayLitInit bool
	// hintRecvDef is the generic type a `let` initializer constructs without
	// type arguments (`let mut b = ArrayBuilder::new();`) while its hint is
	// inferred: a later `b.m()` whose result has a known type pins it.
	hintRecvDef *interp.TypeDef
	// turboConsts holds const generic arguments written in a call's
	// turbofish (`m::<3>()`), from collectTurboArgs to the call emission.
	turboConsts map[*interp.FnDef]map[string]int64
	// turboHoles holds turbofish type arguments with `_` holes
	// (`collect::<Vec<_>>()`), from collectTurboArgs to the call site,
	// which fills them through the parameter's bounds (turboFromBound).
	turboHoles map[*interp.FnDef]map[string]syntax.Type
	// slicePatInit / slicePatLen: the initializer of `let [a, b, c] = init;`
	// (no rest, no annotation) and the pattern's length, which fixes an
	// open const parameter of the init's array type (`Foo::<_>::make_arr()`).
	slicePatInit syntax.Expr
	slicePatLen  int64
	// cloneHint is set when a let's lookahead hint came from a `x.clone()`
	// use, which types x as T and &T alike.
	cloneHint bool
	// ptrCastLet is set while a let's lookahead hint is computed for an
	// init that yields an untyped pointer (`NonNull::dangling()`,
	// `p.cast()`, possibly in if arms): a later `x.as_ptr()` argument types it.
	ptrCastLet bool
	// callee is the function expression of the call being lowered (see
	// emitUserCallWithConsts: the checker's type of a generic callee path).
	callee syntax.Expr
	// opaqueRetHint is the checker's `dyn Tr<..>` type of the call whose
	// callee is opaqueRetHintFor, a generic fn returning `impl Tr<..>`:
	// it binds the callee's generics the call's arguments leave open.
	opaqueRetHint    *Type
	opaqueRetHintFor syntax.Expr
	// iterItemHint is the item type a collect target fixes (a user
	// FromIterator<A> collection), set while the pipeline's source is lowered
	// so an owned source (`Some(Pair::End(x))`, `vec![..]`) takes A.
	iterItemHint *Type
	// constTemps are temporaries dropped at the end of their statement: a
	// dropping const's value used as a place (`BAR.0`), or an owned receiver
	// a `&self` method borrows (`make().vals()`).
	constTemps map[LocalID]bool
	// extendedRefs are the `&` expressions of a `let` initializer whose
	// operand temporary is extended to the binding's scope (markExtended).
	extendedRefs map[*syntax.RefExpr]bool
	// loopTempStack holds the scrutinee temporaries of the `while let` loops
	// whose bodies are being lowered; a `return` inside drops them.
	loopTempStack [][]LocalID
	partGroups    map[LocalID][]*partGroup
	// bindDepth is moveDepth at the binding of each named local; dropFlags,
	// partMoved and condExtra: see dropflags.go.
	bindDepth map[LocalID]int
	dropFlags map[LocalID]*dropFlag
	partMoved map[LocalID][][]Projection
	// constIndex holds the constant of an index temp a pattern made
	// (`let [x, _, z] = arr;`), so a move out of `arr[i]` is a partial move.
	constIndex map[LocalID]int64
	condExtra  int
	// promotedRoot stands for the expression promotedRootExpr (a const
	// item's path) while promoteConstPlace lowers a borrowed place on it.
	promotedRoot     *Place
	promotedRootExpr syntax.Expr
	// synBinds types names that `if let Ok(y) = <expr>` (or Some / Err) binds
	// while a `let` hint scan walks the `then` block, when <expr>'s type shows
	// syntactically (`if let Ok(tkey) = Key::try_from_utf8(s) { x = Some(tkey) }`).
	synBinds map[string]*Type
	// iterLocals marks `let` locals holding an iterator MIR materialized as
	// a Vec (`let mut it = v.into_iter();`): `&mut it` is the iterator by
	// reference (consumed as it is read), not a `&mut Vec`.
	iterLocals     map[LocalID]bool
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
	// callerLoc holds the locals a #[track_caller] function saved its
	// caller's location (file, line, column) in.
	callerLoc *[3]LocalID
	// hyg / hygScope / macroDefN drive macro hygiene (lower_hygiene.go).
	hyg       []hygBind
	hygScope  []int
	macroDefN map[*syntax.MacroRulesItem]int
	err       error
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
	defer l.pushFnBounds(w.fn)()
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
	if w.fn.Impl == nil && w.fn.Trait == nil {
		fb.localFns[w.fn.Name] = w.fn
	}
	fb.cur = fb.newBlock()
	fb.pushScope()
	fb.initCallerLoc()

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
			fb.bindNameMarked(ip.Name, ip.Mark, pid)
		} else if orBinds(p.Pat, false) {
			// `fn f((Ok(y) | Err(y)): R)`: `let (Ok(y) | Err(y)) = <param>;`.
			tmpName := fmt.Sprintf("__orparam%d", paramIdx)
			fb.bindName(tmpName, pid)
			fb.lowerStmt(&syntax.LetStmt{Pat: p.Pat, Init: &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: tmpName}}}}})
		} else {
			fb.bindPat(p.Pat, Place{Local: pid, Type: mfn.Locals[pid].Type})
		}
	}

	// Lower body block with expected type = return type.
	if fb.l.cp.BlockModule(w.fn.Item.Body, fb.mod) == nil {
		fb.canonVariantAliases(w.fn.Item.Body, fb.mod)
	}
	var val Operand
	if w.fn.Item.Sig.Async {
		val = fb.lowerAsyncBody(w.fn.Item.Body, w.fn.Item.Sig.Ret, true, mfn.RetType)
	} else {
		val = fb.lowerBlock(w.fn.Item.Body, mfn.RetType)
	}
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

// defaultBindRef borrows a sub-place matched through a reference (match
// ergonomics' default by-ref binding mode); the temp is remembered so an
// explicit `ref` binding on it does not borrow a second time.
func (fb *fnBuilder) defaultBindRef(p Place, mut bool) Place {
	r := fb.refOfPlace(p, mut)
	if len(r.Projs) == 0 {
		if fb.defaultRefTemps == nil {
			fb.defaultRefTemps = map[LocalID]bool{}
		}
		fb.defaultRefTemps[r.Local] = true
	}
	return r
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
		if t.Kind == TermCall {
			for _, a := range t.Args {
				fb.markMoved(a)
			}
		}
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
	fb.hygPush()
	fb.scopeDropVars = append(fb.scopeDropVars, nil)
}

func (fb *fnBuilder) popScope() {
	if len(fb.scopes) == 0 {
		return
	}
	topDrops := fb.scopeDropVars[len(fb.scopeDropVars)-1]
	fb.scopes = fb.scopes[:len(fb.scopes)-1]
	fb.hygPop()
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
	body := func() {
		if groups := fb.partGroups[id]; len(groups) > 0 {
			fb.emitDropGroups(id, groups)
		} else if moved := fb.partMoved[id]; len(moved) > 0 {
			fb.emitDropExcept(Place{Local: id, Type: ty}, moved)
		} else {
			fb.emitDropPlace(Place{Local: id, Type: ty})
		}
	}
	if f := fb.dropFlags[id]; f != nil {
		fb.emitDropLocalFlagged(f, body)
		return
	}
	body()
}

func (fb *fnBuilder) emitDropPlace(p Place) {
	if p.Type == nil || !fb.l.needsDrop(p.Type) || fb.termSet(fb.cur) {
		return
	}
	p = fb.alignedForDrop(p)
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

// alignedForDrop returns p, or, when p is a field (at any depth) of a
// `#[repr(packed)]` struct and so maybe misaligned, an aligned temporary
// the value is moved into: rustc drops such fields from a copy (rust#99838),
// so Drop impls see `&mut self` aligned.
func (fb *fnBuilder) alignedForDrop(p Place) Place {
	packed := false
	bt := fb.fn.Locals[p.Local].Type
	for _, pr := range p.Projs {
		switch pr.Kind {
		case ProjDeref:
			packed = false
		case ProjField:
			if bt != nil && bt.Kind == TyStruct {
				if st := fb.l.structMap[bt.Name]; st != nil && st.Pack > 0 {
					packed = true
				}
			}
		}
		bt = pr.Type
	}
	if !packed {
		return p
	}
	tmp := fb.newTemp(p.Type)
	fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: p}, Type: p.Type})
	return tmp
}

func (fb *fnBuilder) markMoved(op Operand) {
	if op.Kind == OpConst || fb.movedLocals == nil {
		return
	}
	if len(op.Place.Projs) == 0 {
		if fb.l.needsDrop(op.Place.Type) {
			fb.noteMovedWhole(op.Place.Local)
		}
		return
	}
	// Partial field move out of a local struct/enum (e.g. `Rc::new(self.inner)` in `RcVecBuilder::build(self)`).
	// Never mark a local moved through a deref projection of a reference
	// (`*ref`); moving out of a Box local (`let v = *boxed;`) consumes the box.
	if lt := fb.fn.Locals[op.Place.Local].Type; lt != nil && lt.Kind == TyBox && op.Place.Projs[0].Kind == ProjDeref {
		if fb.l.needsDrop(op.Place.Type) {
			fb.movedLocals[op.Place.Local] = true
		}
		return
	}
	for _, pr := range op.Place.Projs {
		if pr.Kind == ProjDeref {
			return
		}
	}
	if op.Place.Projs[0].Kind == ProjField || op.Place.Projs[0].Kind == ProjDowncast || fb.isConstIndexProj(op.Place.Projs[0]) {
		if fb.l.needsDrop(op.Place.Type) {
			if fb.notePartialMove(op.Place) || fb.noteCondPartial(op.Place) {
				return
			}
			fb.noteMovedWhole(op.Place.Local)
		}
	}
}

// isConstIndexProj reports whether pr indexes with a pattern's constant
// (`let [x, _, z] = arr;`).
func (fb *fnBuilder) isConstIndexProj(pr Projection) bool {
	if pr.Kind != ProjIndex {
		return false
	}
	_, ok := fb.constIndex[pr.IndexLocal]
	return ok
}

// holdTemp keeps an evaluated aggregate element (a temporary owning a
// value) in the current scope's drops until the aggregate takes it (see
// releaseTemps), so an early exit in a later element (`[D(1), { break; }]`,
// `Foo { a: D(1), b: return x }`) drops it, as rustc does.
func (fb *fnBuilder) holdTemp(op Operand) {
	if op.Kind == OpConst || len(op.Place.Projs) != 0 || len(fb.scopeDropVars) == 0 || fb.movedLocals == nil {
		return
	}
	id := op.Place.Local
	if int(id) >= len(fb.fn.Locals) || fb.fn.Locals[id].Name != "" || !fb.l.needsDrop(op.Place.Type) || fb.movedLocals[id] {
		return
	}
	d := len(fb.scopeDropVars) - 1
	if fb.constTemps[id] {
		return
	}
	for _, v := range fb.scopeDropVars[d] {
		if v == id {
			return
		}
	}
	fb.scopeDropVars[d] = append(fb.scopeDropVars[d], id)
}

// releaseTemps marks held elements moved into their aggregate.
func (fb *fnBuilder) releaseTemps(ops []Operand) {
	for _, op := range ops {
		fb.markMoved(op)
	}
}

func (fb *fnBuilder) emitScopeDropsFrom(minDepth int) {
	fb.emitScopeDropsExcept(minDepth, -1)
}

// emitScopeDropsExcept drops the locals of scopes minDepth and deeper,
// innermost first, leaving local keep alone (a value a `break` moves out).
func (fb *fnBuilder) emitScopeDropsExcept(minDepth int, keep LocalID) {
	if fb.termSet(fb.cur) {
		return
	}
	for d := len(fb.scopeDropVars) - 1; d >= minDepth; d-- {
		vars := fb.scopeDropVars[d]
		for i := len(vars) - 1; i >= 0; i-- {
			if vars[i] != keep {
				fb.emitDropLocal(vars[i])
			}
		}
	}
}

func hygKey(name string, mark uint32) string {
	return fmt.Sprintf("%s#%d", name, mark)
}

// registerScopeDrop adds the named local id to the drop list of the scope
// that binds it: a local whose type was refined after its binding
// (`let mut m = HashMap::new(); m.insert(1, Noisy)`) only then needs drop.
func (fb *fnBuilder) registerScopeDrop(id LocalID) {
	if fb.noDropLocals != nil && fb.noDropLocals[id] {
		return
	}
	for d := len(fb.scopes) - 1; d >= 0 && d < len(fb.scopeDropVars); d-- {
		bound := false
		for _, v := range fb.scopes[d] {
			if v == id {
				bound = true
				break
			}
		}
		if !bound {
			continue
		}
		for _, v := range fb.scopeDropVars[d] {
			if v == id {
				return
			}
		}
		fb.scopeDropVars[d] = append(fb.scopeDropVars[d], id)
		return
	}
}

func (fb *fnBuilder) bindName(name string, id LocalID) {
	fb.bindNameMarked(name, 0, id)
}

func (fb *fnBuilder) bindNameMarked(name string, mark uint32, id LocalID) {
	if name == "" || name == "_" {
		return
	}
	fb.scopes[len(fb.scopes)-1][hygKey(name, mark)] = id
	fb.scopes[len(fb.scopes)-1][name] = id
	fb.hyg = append(fb.hyg, hygBind{name: name, mark: mark, id: id})
	fb.noteBind(id)
	if len(fb.scopeDropVars) > 0 && (fb.noDropLocals == nil || !fb.noDropLocals[id]) {
		fb.scopeDropVars[len(fb.scopeDropVars)-1] = append(fb.scopeDropVars[len(fb.scopeDropVars)-1], id)
	}
}

func (fb *fnBuilder) lookupVarPlace(name string) (Place, bool) {
	return fb.lookupVarPlaceMarked(name, 0)
}

func (fb *fnBuilder) lookupVarPlaceMarked(name string, mark uint32) (Place, bool) {
	if id, ok := fb.lookupLocalMarked(name, mark); ok {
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
	return fb.lookupLocalMarked(name, 0)
}

func (fb *fnBuilder) lookupLocalMarked(name string, mark uint32) (LocalID, bool) {
	if id, ok := fb.lookupHygienic(name, mark); ok {
		return id, true
	}
	hk := hygKey(name, mark)
	for i := len(fb.scopes) - 1; i >= 0; i-- {
		if id, ok := fb.scopes[i][hk]; ok {
			return id, true
		}
	}
	for i := len(fb.scopes) - 1; i >= 0; i-- {
		if id, ok := fb.scopes[i][name]; ok {
			return id, true
		}
	}
	return 0, false
}

// localScopeDepth is the number of scopes up to and including the one that
// binds name (as lookupLocalMarked finds it), or 0.
func (fb *fnBuilder) localScopeDepth(name string, mark uint32) int {
	hk := hygKey(name, mark)
	for i := len(fb.scopes) - 1; i >= 0; i-- {
		if _, ok := fb.scopes[i][hk]; ok {
			return i + 1
		}
	}
	for i := len(fb.scopes) - 1; i >= 0; i-- {
		if _, ok := fb.scopes[i][name]; ok {
			return i + 1
		}
	}
	return 0
}

// localFnShadows reports whether the block-local fn named name wins over a
// local of that name: when no local is bound, or the local lives outside the
// block declaring the fn (`let f = 1; { fn f() {} f(); }`). A local whose
// depth relative to the fn is unknown wins (a parameter `f: F` in `fn f`).
func (fb *fnBuilder) localFnShadows(fn *interp.FnDef, name string, mark uint32) bool {
	ld := fb.localScopeDepth(name, mark)
	if ld == 0 {
		return true
	}
	fd, ok := fb.localFnDepth[fn]
	return ok && ld < fd
}

func (fb *fnBuilder) emitAssign(dest Place, rv Rvalue) {
	if dest.Type == nil {
		dest.Type = rv.Type
	}
	if rv.Kind == RvAggregate {
		for _, el := range rv.Elems {
			fb.markMoved(el)
		}
	} else if rv.Kind == RvIntrinsic {
		switch rv.Intrinsic {
		case "rc_new", "box_new", "cell_new", "refcell_new", "option_some", "result_ok", "result_err":
			if len(rv.Elems) >= 1 {
				fb.markMoved(rv.Elems[0])
			}
		case "hashmap_insert":
			if len(rv.Elems) >= 3 {
				fb.markMoved(rv.Elems[1])
				fb.markMoved(rv.Elems[2])
			}
		case "hashset_insert":
			if len(rv.Elems) >= 2 {
				fb.markMoved(rv.Elems[1])
			}
		}
	}
	fb.block().Stmts = append(fb.block().Stmts, Stmt{
		Kind:   StmtAssign,
		Place:  dest,
		Rvalue: rv,
	})
}

func (fb *fnBuilder) emitEval(rv Rvalue) {
	if rv.Kind == RvIntrinsic {
		switch rv.Intrinsic {
		case "vec_push", "hashset_insert":
			if len(rv.Elems) >= 2 {
				fb.markMoved(rv.Elems[1])
			}
		case "vec_insert", "hashmap_insert":
			if len(rv.Elems) >= 3 {
				fb.markMoved(rv.Elems[1])
				fb.markMoved(rv.Elems[2])
			}
		}
	}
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
	// Vec<T> <-> VecDeque<T> (same layout): `collect()` / conversions; a Vec
	// becoming a BinaryHeap is heapified (`collect::<BinaryHeap<_>>()`).
	if got.Kind == TyVec && want.Kind == TyVec && (got.Deque != want.Deque || got.Heap != want.Heap) && TypeEq(got.Elem, want.Elem) {
		r := fb.retypeVecKind(op, want.Deque, want.Heap)
		if want.Heap && !got.Heap {
			r = fb.heapRebuild(r)
		}
		return r
	}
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
	// `&str` / `&[T]` (fat values) wanted as `&Self` with Self = str / [T]
	// (`Q::equivalent(key, ..)` for Q = str): MIR's `&str` already is the
	// reference, so the parameter's extra level points at a copy of it.
	if want.Kind == TyRef && !want.Mut && want.Elem != nil && (want.Elem.Kind == TyStr || want.Elem.Kind == TySlice) && TypeEq(got, want.Elem) {
		return Operand{Kind: OpCopy, Place: fb.refOfPlace(fb.toPlace(op), false)}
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
	// &Box<T> / &mut Box<T> -> &T / &mut T (auto-deref Box behind reference)
	if want.Kind == TyRef && got.Kind == TyRef && got.Elem != nil && got.Elem.Kind == TyBox && TypeEq(got.Elem.Elem, want.Elem) {
		dp := fb.derefPlace(fb.toPlace(op))
		tmp := fb.newTemp(want)
		fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: dp}, CastTy: want, Type: want})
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
	// Vec<T> -> &[T] / &mut [T] (auto-deref for by-value `self: &[T]` methods like `FilterAttrs::outer`)
	if want.Kind == TySlice && got.Kind == TyVec {
		p := fb.toPlace(op)
		rp := fb.refOfPlace(p, want.Mut)
		tmp := fb.newTemp(want)
		intr := "vec_as_slice"
		if want.Mut {
			intr = "vec_as_mut_slice"
		}
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: rp}}, Type: want})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// `&Fat<[T; N]>` -> `&Fat<[T]>` (a struct whose last field is unsized):
	// a Fat<[T]> whose slice field views the array in place.
	if (want.Kind == TyRef || want.Kind == TyBox) && got.Kind == want.Kind && got.Elem != nil && want.Elem != nil &&
		got.Elem.Kind == TyStruct && want.Elem.Kind == TyStruct && got.Elem.Name != want.Elem.Name {
		if v, ok := fb.unsizeStruct(fb.derefPlace(fb.toPlace(op)), want.Elem); ok {
			p := fb.toPlace(v)
			if want.Kind == TyBox {
				bt := fb.newTemp(want)
				fb.emitAssign(bt, Rvalue{Kind: RvIntrinsic, Intrinsic: "box_new", Elems: []Operand{v}, Type: want})
				return Operand{Kind: OpCopy, Place: bt}
			}
			return Operand{Kind: OpCopy, Place: fb.refOfPlace(p, want.Mut)}
		}
	}
	// &[T; N] / &mut [T; N] / Box<[T; N]> -> &[T] / &mut [T] / Box<[T]>
	// `let s: &str = &r.read().unwrap();`: `&RwLockReadGuard<String>` (or a
	// MutexGuard) deref-coerces through the guard to the protected value.
	if got.Kind == TyRef && got.Elem != nil && (got.Elem.Kind == TyMutexGuard || got.Elem.Kind == TyRwGuard) && got.Elem.Elem != nil &&
		(want.Kind == TyStr || want.Kind == TySlice || (want.Kind == TyRef && want.Elem != nil && want.Elem.Kind != TyMutexGuard && want.Elem.Kind != TyRwGuard)) {
		inner := fb.derefPlace(fb.derefPlace(fb.toPlace(op)))
		mut := want.Mut && got.Mut
		return fb.coerce(Operand{Kind: OpCopy, Place: fb.refOfPlace(inner, mut)}, want)
	}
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
	// Option<&X> -> Option<Y> when &X coerces to Y (`Option<&&str>` returned as
	// `Option<&V>` with V = &str: MIR's `&V` is the str itself).
	if want.Kind == TyOption && got.Kind == TyOption && got.Elem != nil && want.Elem != nil && got.Elem.Kind == TyRef && !TypeEq(got.Elem, want.Elem) && !isDefaultGenericTy(want.Elem) {
		p := fb.toPlace(op)
		valP := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: got.Elem}), Type: got.Elem}
		probe := fb.newBlock()
		saved := fb.cur
		fb.cur = probe
		v := fb.coerce(Operand{Kind: OpCopy, Place: valP}, want.Elem)
		if !TypeEq(v.Type(), want.Elem) {
			fb.cur = saved
			return op
		}
		res := fb.newTemp(want)
		someBB, noneBB, joinBB := probe, fb.newBlock(), fb.newBlock()
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{v}, Type: want})
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = saved
		cond := fb.newTemp(BoolTy)
		fb.emitAssign(cond, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_is_some", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(p, false)}}, Type: BoolTy})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cond}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
		fb.cur = noneBB
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: want})
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = joinBB
		return Operand{Kind: OpCopy, Place: res}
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

// unsizeStruct builds a value of struct type want (`Fat<[T]>`) from the
// struct at place p (`Fat<[T; N]>`, same definition): fields are copied, the
// trailing array becomes a slice viewing p's array (nested structs recurse).
func (fb *fnBuilder) unsizeStruct(p Place, want *Type) (Operand, bool) {
	if p.Type == nil || p.Type.Kind != TyStruct || fb.l.structDefs[p.Type.Name] == nil || fb.l.structDefs[p.Type.Name] != fb.l.structDefs[want.Name] {
		return Operand{}, false
	}
	gs, ws := fb.l.structMap[p.Type.Name], fb.l.structMap[want.Name]
	if gs == nil || ws == nil || len(gs.Fields) == 0 || (len(ws.Fields) != len(gs.Fields) && len(ws.Fields) != len(gs.Fields)+2) {
		return Operand{}, false
	}
	elems := make([]Operand, len(ws.Fields))
	nTail := len(gs.Fields) - 1
	for i := range gs.Fields {
		wf := ws.Fields[i]
		gf := gs.Fields[i]
		fp := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: gf.Name, Type: gf.Type}), Type: gf.Type}
		switch {
		case TypeEq(gf.Type, wf.Type):
			elems[i] = Operand{Kind: OpCopy, Place: fp}
		case i == nTail && gf.Type.Kind == TyArray && wf.Type.Kind == TySlice && TypeEq(gf.Type.Elem, wf.Type.Elem):
			sl := fb.newTemp(wf.Type)
			fb.emitAssign(sl, Rvalue{Kind: RvIntrinsic, Intrinsic: "array_as_slice", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(fp, wf.Type.Mut)}}, Type: wf.Type})
			elems[i] = Operand{Kind: OpCopy, Place: sl}
		case i == nTail && wf.Type.Kind == TyDynTrait && gf.Type.Kind != TyDynTrait:
			// `P<T>` -> `P<dyn Tr>`: the tail becomes a trait object over p's field.
			elems[i] = fb.coerceToDynTrait(Operand{Kind: OpCopy, Place: fb.refOfPlace(fp, false)}, wf.Type)
		case i == nTail && gf.Type.Kind == TyStruct && wf.Type.Kind == TyStruct:
			v, ok := fb.unsizeStruct(fp, wf.Type)
			if !ok {
				return Operand{}, false
			}
			elems[i] = v
		default:
			return Operand{}, false
		}
	}
	if len(ws.Fields) == len(gs.Fields)+2 {
		// A trait-object tail hides the concrete value's size and alignment.
		elems[len(gs.Fields)] = fb.userSizeAlign("mem_size_of", p.Type)
		elems[len(gs.Fields)+1] = fb.userSizeAlign("mem_align_of", p.Type)
	}
	tmp := fb.newTemp(want)
	fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: want.Name, Elems: elems, Type: want})
	// The view shares p's fields (copied bitwise): it must not drop them.
	if fb.noDropLocals == nil {
		fb.noDropLocals = map[LocalID]bool{}
	}
	fb.noDropLocals[tmp.Local] = true
	return Operand{Kind: OpCopy, Place: tmp}, true
}

// hasUnsizedTail reports a struct instantiated with an unsized last field
// (`Fat<[T]>`, `Fat<str>`, `Fat<dyn Tr>`, nested): such a value only exists
// behind a pointer.
func (l *lowerer) hasUnsizedTail(t *Type) bool {
	td := l.structDefs[t.Name]
	sd := l.structMap[t.Name]
	if td == nil || sd == nil || len(sd.Fields) == 0 {
		return false
	}
	si, ok := td.Item.(*syntax.StructItem)
	if !ok || len(sd.Fields) < len(si.Fields) || len(si.Fields) == 0 {
		return false
	}
	pt, ok := si.Fields[len(si.Fields)-1].Type.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 {
		return false
	}
	if seg := pt.Path.Segments[0]; seg.Name == "ManuallyDrop" && seg.Args != nil && len(seg.Args.Args) == 1 {
		// `ManuallyDrop<T>` is T (erased) with its drop suppressed.
		if inner, isPath := seg.Args.Args[0].Type.(*syntax.PathType); isPath && inner.Path != nil && len(inner.Path.Segments) == 1 && inner.Path.Segments[0].Args == nil {
			pt = inner
		}
	}
	if pt.Path.Segments[0].Args != nil {
		return false
	}
	isParam := false
	for _, g := range td.Generics {
		if g == pt.Path.Segments[0].Name {
			isParam = true
		}
	}
	ft := sd.Fields[len(si.Fields)-1].Type
	switch {
	case !isParam:
		return false
	case ft.Kind == TySlice || ft.Kind == TyStr || ft.Kind == TyDynTrait:
		return true
	case ft.Kind == TyStruct:
		return l.hasUnsizedTail(ft)
	}
	return false
}

// retypeVec moves Vec-layout value op into a temporary typed as VecDeque
// (deque) or Vec; other values pass through.
func (fb *fnBuilder) retypeVec(op Operand, deque bool) Operand {
	return fb.retypeVecKind(op, deque, false)
}

// retypeVecKind moves Vec-layout value op into a temporary typed as a Vec,
// VecDeque (deque) or BinaryHeap (heap; the order is the caller's business).
func (fb *fnBuilder) retypeVecKind(op Operand, deque, heap bool) Operand {
	t := op.Type()
	if t == nil || t.Kind != TyVec || (t.Deque == deque && t.Heap == heap) {
		return op
	}
	nt := *t
	nt.Deque = deque
	nt.Heap = heap
	tmp := fb.newTemp(&nt)
	fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: op, Type: &nt})
	fb.markMoved(op)
	return Operand{Kind: OpCopy, Place: tmp}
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

// canonVariantAliases rewrites patterns naming an enum variant through a
// renamed import (`use Result::{Ok as Continue}; match r { Continue(x) => .. }`,
// itertools fold_while) to the variant's own name, which pattern lowering
// matches against the scrutinee's variants. The walk covers root under mod
// and stops at nested blocks with their own module (lowerBlock rewrites
// those); each block is rewritten once.
func (fb *fnBuilder) canonVariantAliases(root *syntax.BlockExpr, mod *interp.Module) {
	if root == nil || fb.l.canonDone[root] {
		return
	}
	if fb.l.canonDone == nil {
		fb.l.canonDone = map[*syntax.BlockExpr]bool{}
	}
	fb.l.canonDone[root] = true
	variant := func(name string, pos syntax.Pos) *interp.VariantDef {
		p := &syntax.Path{Pos: pos, Segments: []syntax.PathSegment{{Name: name, Pos: pos}}}
		vd, _ := fb.l.cp.ResolveValue(p, mod).(*interp.VariantDef)
		if vd == nil {
			vd, _ = fb.l.cp.ResolveType(p, mod).(*interp.VariantDef)
		}
		if vd == nil || vd.Name == name {
			return nil
		}
		return vd
	}
	same := func(p *syntax.Path, vd *interp.VariantDef) bool {
		if v, _ := fb.l.cp.ResolveValue(p, mod).(*interp.VariantDef); v == vd {
			return true
		}
		v, _ := fb.l.cp.ResolveType(p, mod).(*interp.VariantDef)
		return v == vd
	}
	renamePath := func(p *syntax.Path) *syntax.Path {
		if p == nil || p.QSelf != nil || p.Global || len(p.Segments) != 1 {
			return p
		}
		vd := variant(p.Segments[0].Name, p.Pos)
		if vd == nil {
			return p
		}
		// The shortest path naming the same variant from here: `Ok`,
		// `Shape::Dot`, else the enum's full module path.
		seg := p.Segments[0]
		seg.Name = vd.Name
		mk := func(names ...string) *syntax.Path {
			segs := make([]syntax.PathSegment, 0, len(names)+1)
			for _, n := range names {
				segs = append(segs, syntax.PathSegment{Name: n, Pos: p.Pos})
			}
			return &syntax.Path{Pos: p.Pos, Segments: append(segs, seg)}
		}
		cands := []*syntax.Path{mk(), mk(vd.Def.Name)}
		if dm := vd.Def.Mod; dm != nil {
			parts := strings.Split(dm.Path, "::")
			if len(parts) > 0 && parts[0] == "crate" && dm.Crate != nil && (mod == nil || dm.Crate != mod.Crate) {
				parts[0] = dm.Crate.Name
			}
			cands = append(cands, mk(append(parts, vd.Def.Name)...))
		}
		for _, c := range cands {
			if same(c, vd) {
				return c
			}
		}
		return p
	}
	interp.VisitSyntax(root, func(n any) bool {
		switch x := n.(type) {
		case *syntax.BlockExpr:
			if x != root && fb.l.cp.BlockModule(x, mod) != nil {
				return false
			}
		case *syntax.TupleStructPat:
			x.Path = renamePath(x.Path)
		case *syntax.StructPat:
			x.Path = renamePath(x.Path)
		case *syntax.PathPat:
			x.Path = renamePath(x.Path)
		case *syntax.PathExpr:
			// `Break(acc)` / `Nothing` built through the renamed import.
			x.Path = renamePath(x.Path)
		case *syntax.StructExpr:
			x.Path = renamePath(x.Path)
		case *syntax.IdentPat:
			if !x.ByRef && !x.Mut && x.Sub == nil {
				if vd := variant(x.Name, x.Pos); vd != nil && vd.Kind == syntax.UnitStruct {
					x.Name = vd.Name
				}
			}
		}
		return true
	})
}

func (fb *fnBuilder) lowerBlock(b *syntax.BlockExpr, want *Type) Operand {
	if b == nil {
		return fb.unitOp()
	}
	savedMod := fb.mod
	if bm := fb.l.cp.BlockModule(b, fb.mod); bm != nil {
		fb.mod = bm
		defer func() { fb.mod = savedMod }()
		fb.canonVariantAliases(b, bm)
		fb.l.collectBlockTraits(bm)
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
		stmts = fb.cfgFilterStmts(stmts)
	}
	// Rust block-scoped items (`fn`, `const`, `struct`, `enum`) are visible throughout the entire
	// enclosing block, including statements appearing before the item declaration (e.g. `syn::error::new2`).
	if hasItem {
		for _, s := range stmts {
			if is, ok := s.(*syntax.ItemStmt); ok {
				switch it := is.Item.(type) {
				case *syntax.FnItem:
					if fd, ok := fb.mod.Values[it.Name].(*interp.FnDef); ok {
						fb.localFns[it.Name] = fd
					} else {
						fb.localFns[it.Name] = &interp.FnDef{Name: it.Name, Item: it, Mod: fb.mod}
					}
					if fb.localFnDepth == nil {
						fb.localFnDepth = map[*interp.FnDef]int{}
					}
					fb.localFnDepth[fb.localFns[it.Name]] = len(fb.scopes)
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
	}

	lastIdx := len(stmts) - 1
	for i, s := range stmts {
		if fb.err != nil || fb.termSet(fb.cur) {
			break
		}
		if i == lastIdx {
			var lowerTailMacro func(mac *syntax.MacroCall) Operand
			lowerTailMacro = func(mac *syntax.MacroCall) Operand {
				if bname := fb.l.cp.BuiltinMacroName(mac, fb.mod); bname != "" {
					v := fb.lowerBuiltinMacro(bname, mac, want)
					fb.markMoved(v)
					return v
				}
				expExpr, expStmts := fb.expandStmtMacro(mac)
				if expExpr != nil {
					if subMac, isSubMac := unwrapParens(expExpr).(*syntax.MacroExpr); isSubMac {
						return lowerTailMacro(subMac.Mac)
					}
					v := fb.lowerExpr(expExpr, want)
					fb.markMoved(v)
					return v
				}
				for j, es2 := range expStmts {
					if fb.err != nil || fb.termSet(fb.cur) {
						break
					}
					if j == len(expStmts)-1 {
						if exs, ok2 := es2.(*syntax.ExprStmt); ok2 && !exs.Semi {
							if subMac, isSubMac := unwrapParens(exs.Expr).(*syntax.MacroExpr); isSubMac {
								return lowerTailMacro(subMac.Mac)
							}
							v := fb.lowerExpr(exs.Expr, want)
							fb.markMoved(v)
							return fb.settleTail(v)
						}
						if subMS, ok2 := es2.(*syntax.MacroStmt); ok2 && !subMS.Semi {
							return lowerTailMacro(subMS.Mac)
						}
					}
					fb.lowerStmtWithRest(es2, expStmts[j+1:], want)
				}
				return fb.unitOp()
			}
			if es, ok := s.(*syntax.ExprStmt); ok && !es.Semi {
				if me, isMac := unwrapParens(es.Expr).(*syntax.MacroExpr); isMac {
					return lowerTailMacro(me.Mac)
				}
				firstTail := len(fb.fn.Locals)
				v := fb.lowerTail(es.Expr, want)
				fb.lateTailTemps(firstTail)
				return fb.settleTail(v)
			}
			if ms, ok := s.(*syntax.MacroStmt); ok && !ms.Semi {
				return lowerTailMacro(ms.Mac)
			}
		}
		fb.lowerStmtWithRest(s, stmts[i+1:], want)
	}
	if fb.err != nil || fb.termSet(fb.cur) {
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
	}
	return fb.unitOp()
}

// cfgFilterStmts drops the statements whose `#[cfg(..)]` is false.
func (fb *fnBuilder) cfgFilterStmts(stmts []syntax.Stmt) []syntax.Stmt {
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
	return filtered
}

// expandStmtMacro expands a statement-position macro, dropping expanded
// statements whose `#[cfg(..)]` is false (regex-automata's `instrument!`
// expands to `#[cfg(feature = "..")] { .. }`).
func (fb *fnBuilder) expandStmtMacro(mac *syntax.MacroCall) (syntax.Expr, []syntax.Stmt) {
	e, stmts := fb.l.cp.ExpandStmtMacro(mac, fb.mod)
	return e, fb.cfgFilterStmts(stmts)
}

// settleTail copies a block's value out of the place it names (`a.0`,
// `*r`) when the block's scope has drops pending: rustc evaluates the tail
// before the block's locals and extended temporaries drop.
func (fb *fnBuilder) settleTail(v Operand) Operand {
	if v.Kind != OpCopy || v.Type() == nil || fb.termSet(fb.cur) || len(fb.scopeDropVars) == 0 {
		return v
	}
	drops := fb.scopeDropVars[len(fb.scopeDropVars)-1]
	if len(drops) == 0 {
		return v
	}
	pending := false
	for _, id := range drops {
		if !fb.movedLocals[id] && fb.l.needsDrop(fb.fn.Locals[id].Type) {
			pending = true
			break
		}
	}
	if !pending || len(v.Place.Projs) == 0 && fb.fn.Locals[v.Place.Local].Name == "" {
		return v
	}
	t := v.Type()
	if t.Kind == TyUnit || t.Kind == TyNever {
		return v
	}
	tmp := fb.newTemp(t)
	fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: v, Type: t})
	return Operand{Kind: OpCopy, Place: tmp}
}

func (fb *fnBuilder) lowerStmt(s syntax.Stmt) {
	fb.lowerStmtWithRest(s, nil, nil)
}

// enterStmt marks the current scope depth as that of a statement whose
// temporaries drop at its end (see markStmtTemp); the returned func restores
// the enclosing statement's.
func (fb *fnBuilder) enterStmt() func() {
	saved := fb.stmtDepth
	fb.stmtDepth = len(fb.scopes)
	return func() { fb.stmtDepth = saved }
}

// markStmtTemp drops temporary id at the end of the enclosing statement
// (`make().vals();`, `for _ in &[D(1)] {}`), as rustc does. A temporary
// made inside a nested block (an `if` / `match` arm) may not exist on every
// path, so it drops at that block's end instead.
func (fb *fnBuilder) markStmtTemp(id LocalID) {
	if int(id) >= len(fb.fn.Locals) || fb.fn.Locals[id].Name != "" || !fb.l.needsDrop(fb.fn.Locals[id].Type) {
		return
	}
	for _, vars := range fb.scopeDropVars {
		for _, v := range vars {
			if v == id {
				return
			}
		}
	}
	if fb.stmtDepth > 0 && fb.stmtDepth == len(fb.scopes) {
		if fb.constTemps == nil {
			fb.constTemps = map[LocalID]bool{}
		}
		fb.constTemps[id] = true
		return
	}
	fb.holdTemp(Operand{Kind: OpCopy, Place: Place{Local: id, Type: fb.fn.Locals[id].Type}})
}

func (fb *fnBuilder) lowerStmtWithRest(s syntax.Stmt, rest []syntax.Stmt, blockWant *Type) {
	// Lock guards a statement creates as temporaries are released at its end
	// (a tail expression without `;` may yield its guard, so it keeps them).
	switch x := s.(type) {
	case *syntax.LetStmt, *syntax.MacroStmt:
		defer fb.dropStmtGuards(len(fb.fn.Locals))
		defer fb.enterStmt()()
	case *syntax.ExprStmt:
		switch unwrapParens(x.Expr).(type) {
		case *syntax.ForExpr, *syntax.WhileExpr:
			// A loop statement's iterable temporaries drop after the loop.
			defer fb.dropStmtGuards(len(fb.fn.Locals))
			defer fb.enterStmt()()
		default:
			if x.Semi {
				defer fb.dropStmtGuards(len(fb.fn.Locals))
				defer fb.enterStmt()()
			}
		}
	}
	switch x := s.(type) {
	case *syntax.LetStmt:
		if ds := fb.desugarOrLet(x); ds != nil {
			fb.lowerStmtWithRest(ds, rest, blockWant)
			return
		}
		var annTy *Type
		if x.Type != nil && !containsInfer(x.Type) {
			annTy = fb.l.resolveType(x.Type, fb.mod, fb.selfTy, fb.tyArgs)
		}
		// `let r: Result<T, _> = v.try_into()` / `s.parse()`: the error is
		// TryFromIntError / T's parse error.
		var inferHint *Type
		if pt, ok := x.Type.(*syntax.PathType); ok && x.Init != nil && pt.Path != nil && len(pt.Path.Segments) > 0 {
			last := pt.Path.Segments[len(pt.Path.Segments)-1]
			if mc, isMC := unwrapParens(x.Init).(*syntax.MethodCallExpr); isMC && mc.Method == "collect" && len(mc.Args) == 0 && mc.Turbo == nil &&
				last.Name == "Result" && last.Args != nil && len(last.Args.Args) == 2 && last.Args.Args[0].Type != nil && !containsInfer(last.Args.Args[0].Type) {
				if _, errInfer := last.Args.Args[1].Type.(*syntax.InferType); errInfer {
					// the error type is the items' (patched by the collect lowering)
					inferHint = &Type{Kind: TyResult, Ok: fb.l.resolveType(last.Args.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs), Err: UnitTy}
				}
			}
			if mc, isMC := unwrapParens(x.Init).(*syntax.MethodCallExpr); isMC && (mc.Method == "try_into" || mc.Method == "parse") &&
				last.Name == "Result" && last.Args != nil && len(last.Args.Args) == 2 && last.Args.Args[0].Type != nil && !containsInfer(last.Args.Args[0].Type) {
				if _, errInfer := last.Args.Args[1].Type.(*syntax.InferType); errInfer {
					okTy := fb.l.resolveType(last.Args.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
					inferHint = fb.l.parseResultType(okTy)
					if mc.Method == "try_into" && okTy != nil && okTy.IsInt() {
						inferHint = &Type{Kind: TyResult, Ok: okTy, Err: fb.l.stdErrorType("TryFromIntError")}
					}
				}
			}
		}
		if annTy == nil && inferHint == nil && x.Init != nil {
			inferHint = mapSetAnnotationHint(x.Type, x.Init)
		}
		if x.Init == nil {
			fb.declareUninit(x.Pat, annTy, rest, blockWant)
			return
		}
		// `let y = Some;` (a generic tuple-variant / tuple-struct constructor
		// whose type arguments only a later call fixes): bind it as the
		// closure `|a0, ..| Some(a0, ..)`, so `y(42)` lowers as `Some(42)` with
		// the call's expected type.
		if ip, ok := x.Pat.(*syntax.IdentPat); ok && annTy == nil && !ip.ByRef {
			if cl := fb.genericCtorClosure(x.Init); cl != nil {
				id := fb.newLocal(ip.Name, UnitTy, ip.Mut)
				fb.closures[id] = cl
				fb.bindNameMarked(ip.Name, ip.Mark, id)
				return
			}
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
					fb.bindNameMarked(ip.Name, ip.Mark, id)
					return
				}
			}
		}
		initHint := annTy
		// The checker's inference sees every later use (`let s =
		// Owned::new(Node { data: MaybeUninit::uninit(), .. });
		// q.head.store(s)`, `let r = SharedOption::default(); .. H { r }`),
		// so its type wins over lowering's own scans, unless it is only a
		// literal's fallback (then it is the last resort, below).
		var weakHint *Type
		if ip, isIdent := x.Pat.(*syntax.IdentPat); initHint == nil && isIdent {
			if h, weak := fb.l.inferredLocal(fb.def, ip, fb.tyArgs); weak {
				weakHint = h
			} else {
				initHint = h
			}
		}
		if initHint == nil {
			initHint = inferHint
		}
		if initHint == nil && len(rest) > 0 {
			switch pat := x.Pat.(type) {
			case *syntax.IdentPat:
				switch unwrapParens(x.Init).(type) {
				case *syntax.ArrayExpr, *syntax.ArrayRepeatExpr:
					fb.arrayLitInit = true
				}
				fb.hintRecvDef = fb.untypedCtorDef(x.Init)
				fb.emptyVecLet = isUntypedEmptyVec(x.Init)
				fb.syncVecWrap = syncVecWrapper(x.Init)
				fb.cloneHint = false
				fb.ptrCastLet = isPtrCastInit(x.Init)
				initHint = fb.inferLetHintFromStmts(pat.Name, rest, blockWant)
				fb.arrayLitInit = false
				fb.ptrCastLet = false
				fb.hintRecvDef = nil
				fb.emptyVecLet = false
				fb.syncVecWrap = nil
				// `let lit = match &nv.value { Expr::Lit(ExprLit { lit, .. }) =>
				// lit, .. }; f(lit.clone())` (tokio-macros): a clone use says T
				// for a binding that may be &T, and arms binding through a
				// reference are &T.
				if fb.cloneHint && initHint != nil && initHint.Kind != TyRef && bindsThroughRef(x.Init) {
					initHint = nil
				}
				fb.cloneHint = false
				// `let mut v = vec![1, 2]; f(&mut v)` with `f(&mut [usize])`:
				// the use shows the slice; the binding itself is the Vec. So
				// for a collect (no FromIterator for slices): clap_derive's
				// `let fields = ...collect::<Result<Vec<_>, _>>()?; gen(&fields)`.
				if initHint != nil && (isVecInit(x.Init) || isVecTypeAST(x.Type) || isCollectInit(x.Init)) {
					sh := initHint
					for sh.Kind == TyRef && sh.Elem != nil {
						sh = sh.Elem
					}
					if sh.Kind == TySlice && sh.Elem != nil {
						initHint = &Type{Kind: TyVec, Elem: sh.Elem}
					}
				}
				if initHint == nil {
					initHint = fb.inferGenericBuilderHint(pat.Name, x.Init, rest)
				}
				if initHint == nil && isUntypedEmptyVec(x.Init) && fb.usedAsByteVec(pat.Name, rest) {
					initHint = &Type{Kind: TyVec, Elem: U8Ty}
				}
				if lit, isLit := unwrapParens(x.Init).(*syntax.LitExpr); initHint == nil && isLit && lit.Suffix == "" && (lit.Kind == syntax.LitInt || lit.Kind == syntax.LitFloat) {
					initHint = fb.litLetBoundHint(pat.Name, rest, lit.Kind == syntax.LitFloat)
				}
				if initHint == nil && annTy == nil {
					initHint = fb.litMethodLetHint(pat.Name, x.Init, rest)
				}
			case *syntax.TuplePat:
				// Partial hints (unknown elements nil) still drive tuple literals,
				// if/match arms and generic return inference (`Kind::split_blocks(x)`).
				elemHints := make([]*Type, len(pat.Elems))
				anyHint := false
				var initElems []syntax.Expr
				if te, ok := unwrapParens(x.Init).(*syntax.TupleExpr); ok && len(te.Elems) == len(pat.Elems) {
					initElems = te.Elems
				}
				for i, ep := range pat.Elems {
					if ip, ok := ep.(*syntax.IdentPat); ok {
						// `let (tx, rx) = unbounded(); .. tx.send(i * 10)`: the
						// checker's type for a by-value element binding.
						var weakElem *Type
						if !ip.ByRef {
							h, weak := fb.l.inferredLocal(fb.def, ip, fb.tyArgs)
							if h != nil && !weak {
								elemHints[i] = h
								anyHint = true
								continue
							}
							weakElem = h
						}
						if h := fb.inferLetHintFromStmts(ip.Name, rest, blockWant); h != nil {
							// `let (a, b) = (vec![], vec![]); f(&b)` with `f(&[T])`:
							// the element is the Vec, as for a plain `let`.
							if initElems != nil && isVecInit(initElems[i]) {
								sh := h
								for sh.Kind == TyRef && sh.Elem != nil {
									sh = sh.Elem
								}
								if sh.Kind == TySlice && sh.Elem != nil {
									h = &Type{Kind: TyVec, Elem: sh.Elem}
								}
							}
							elemHints[i] = h
							anyHint = true
						} else if weakElem != nil {
							elemHints[i] = weakElem
							anyHint = true
						}
					}
				}
				if anyHint {
					initHint = &Type{Kind: TyTuple, Elems: elemHints}
				}
			}
		}
		if initHint == nil {
			// `let Foo::<i32>(a, b) = Default::default();` / `let Y { y: X { x } }
			// = ..`: the destructured struct type is the initializer's type.
			initHint = fb.structPatHint(x.Pat)
		}
		if initHint == nil {
			initHint = weakHint
		}
		if initHint != nil && annTy == nil {
			if re, isRef := unwrapParens(x.Init).(*syntax.RefExpr); isRef && !re.Raw {
				if initHint.Kind == TyPtr {
					initHint = nil
				} else if initHint.Kind != TyRef && initHint.Kind != TySlice && initHint.Kind != TyStr && initHint.Kind != TyDynTrait {
					initHint = &Type{Kind: TyRef, Elem: initHint, Mut: re.Mut}
				}
			}
		}
		// `let r = &tmp;` / `let r = &tmp as &Dyn;`: tmp lives as long as r.
		ext := unwrapParens(x.Init)
		if ce, isCast := ext.(*syntax.CastExpr); isCast {
			ext = unwrapParens(ce.X)
		}
		letFirst := len(fb.fn.Locals)
		if re, isRef := ext.(*syntax.RefExpr); isRef && !re.Raw {
			fb.extendRefTemp = true
		}
		fb.markExtended(x.Init)
		if sp, isSl := x.Pat.(*syntax.SlicePat); isSl && annTy == nil && initHint == nil && !slicePatHasRest(sp) {
			fb.slicePatInit, fb.slicePatLen = unwrapParens(x.Init), int64(len(sp.Elems))
		}
		val := fb.lowerExpr(x.Init, initHint)
		fb.slicePatInit = nil
		fb.extendRefTemp = false
		if annTy == nil && fb.err == nil {
			val = fb.collectKindFix(x.Type, x.Init, val)
		}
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
				fb.bindNameMarked(ip.Name, ip.Mark, id)
				return
			}
		}
		if _, wild := x.Pat.(*syntax.WildPat); wild && x.Init != nil {
			// `let _ = mem::replace(..);`: binds nothing, so a call's owned
			// result is dropped at the end of the statement.
			fb.dropDiscardedCall(x.Init, val)
			return
		}
		// `let Pair { a, .. } = p;` / `let (x, ref y) = make();` move only the
		// bound fields (bindPat marks them): the rest stays owned by `p` / the
		// extended temporary and drops with its scope.
		partialDestructure := false
		if x.Else == nil && val.Kind == OpCopy {
			switch sp := x.Pat.(type) {
			case *syntax.TuplePat, *syntax.StructPat, *syntax.TupleStructPat:
				partialDestructure = true
			case *syntax.SlicePat:
				// `let [x, _, z] = arr;`: constant elements move out one by
				// one; the others stay with `arr`.
				partialDestructure = val.Type() != nil && val.Type().Kind == TyArray && !slicePatHasRest(sp)
			}
		}
		if partialDestructure {
			if len(val.Place.Projs) == 0 && fb.fn.Locals[val.Place.Local].Name == "" {
				fb.holdTemp(val)
				fb.noteBind(val.Place.Local)
			}
		} else {
			fb.markMoved(val)
		}
		if x.Else != nil {
			// let PAT = init else { diverge };
			scrut := fb.toPlace(val)
			okBB := fb.newBlock()
			elseBB := fb.newBlock()
			fb.matchPatBranch(x.Pat, scrut, okBB, elseBB)
			fb.cur = elseBB
			undoElse := fb.dropInitTempsForElse(letFirst, val)
			fb.lowerBlock(x.Else, NeverTy)
			undoElse()
			if !fb.termSet(fb.cur) {
				fb.terminate(Terminator{Kind: TermUnreachable})
			}
			fb.cur = okBB
			fb.bindPat(x.Pat, scrut)
			return
		}
		if ip, ok := x.Pat.(*syntax.IdentPat); ok && ip.ByRef && ip.Sub == nil {
			// `let ref mut x = <place>;` borrows the place; an rvalue
			// (`let ref mut x = &*y;`) is first stored in a temporary.
			var p Place
			if isPlaceExpr(x.Init) && val.Kind == OpCopy {
				p = val.Place
			} else {
				t := annTy
				if t == nil {
					t = val.Type()
				}
				p = fb.newTemp(t)
				fb.emitAssign(p, Rvalue{Kind: RvUse, Left: fb.coerce(val, t), Type: t})
			}
			id := fb.newLocal(ip.Name, &Type{Kind: TyRef, Elem: p.Type, Mut: ip.Mut}, false)
			fb.emitAssign(Place{Local: id, Type: fb.fn.Locals[id].Type}, Rvalue{Kind: RvRef, Place: p, Mut: ip.Mut, Type: fb.fn.Locals[id].Type})
			fb.bindNameMarked(ip.Name, ip.Mark, id)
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
			if ty != nil && ty.Kind == TyVec && isIterChainExpr(x.Init) {
				if fb.iterLocals == nil {
					fb.iterLocals = map[LocalID]bool{}
				}
				fb.iterLocals[id] = true
			}
			fb.bindNameMarked(ip.Name, ip.Mark, id)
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
			expExpr, expStmts := fb.expandStmtMacro(me.Mac)
			if expExpr != nil {
				if subMac, isSubMac := unwrapParens(expExpr).(*syntax.MacroExpr); isSubMac {
					fb.lowerStmtWithRest(&syntax.MacroStmt{Mac: subMac.Mac}, rest, blockWant)
				} else {
					fb.lowerExpr(expExpr, nil)
				}
			}
			for j, es := range expStmts {
				if fb.err != nil || fb.termSet(fb.cur) {
					break
				}
				rem := append(append([]syntax.Stmt{}, expStmts[j+1:]...), rest...)
				fb.lowerStmtWithRest(es, rem, blockWant)
			}
			return
		}
		op := fb.lowerExpr(x.Expr, nil)
		if x.Semi {
			fb.dropDiscardedCall(x.Expr, op)
		}

	case *syntax.MacroStmt:
		if bname := fb.l.cp.BuiltinMacroName(x.Mac, fb.mod); bname != "" {
			fb.lowerBuiltinMacro(bname, x.Mac, nil)
			return
		}
		expExpr, expStmts := fb.expandStmtMacro(x.Mac)
		if expExpr != nil {
			if subMac, isSubMac := unwrapParens(expExpr).(*syntax.MacroExpr); isSubMac {
				fb.lowerStmtWithRest(&syntax.MacroStmt{Mac: subMac.Mac}, rest, blockWant)
			} else {
				fb.lowerExpr(expExpr, nil)
			}
		}
		for j, es := range expStmts {
			if fb.err != nil || fb.termSet(fb.cur) {
				break
			}
			rem := append(append([]syntax.Stmt{}, expStmts[j+1:]...), rest...)
			fb.lowerStmtWithRest(es, rem, blockWant)
		}

	case *syntax.ItemStmt:
		// BlockModule already collected local fn/struct/enum/const/impl/use into fb.mod!
		// Only record aliases when not already present in fb.mod.
		switch it := x.Item.(type) {
		case *syntax.FnItem:
			if prev, ok := fb.localFns[it.Name]; ok && prev.Item == it {
				break // hoisted by lowerBlock, with its scope depth
			}
			if fd, ok := fb.mod.Values[it.Name].(*interp.FnDef); ok {
				fb.localFns[it.Name] = fd
			} else {
				fb.localFns[it.Name] = &interp.FnDef{Name: it.Name, Item: it, Mod: fb.mod}
			}
			if fb.localFnDepth == nil {
				fb.localFnDepth = map[*interp.FnDef]int{}
			}
			fb.localFnDepth[fb.localFns[it.Name]] = len(fb.scopes)
		case *syntax.MacroRulesItem:
			fb.noteMacroDef(it)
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

// desugarOrLet rewrites a `let` whose pattern binds through an or-pattern
// (`let (Ok(y) | Err(y)) = r;`, `let (A(ref x) | B { f: ref x }) = e else {..}`)
// into `let (y,) = match r { Ok(y) | Err(y) => (y,), _ => else };`, so the
// match lowering binds each alternative's own places. Else nil.
func (fb *fnBuilder) desugarOrLet(x *syntax.LetStmt) *syntax.LetStmt {
	if x.Init == nil || !orBinds(x.Pat, false) {
		return nil
	}
	binds := fb.patBindings(x.Pat)
	pos := x.Pos
	outer := &syntax.TuplePat{Pos: pos}
	tuple := &syntax.TupleExpr{ExprBase: syntax.ExprBase{Pos: pos}}
	for _, b := range binds {
		outer.Elems = append(outer.Elems, &syntax.IdentPat{Name: b.Name, Mut: b.Mut && !b.ByRef, Pos: b.Pos, Mark: b.Mark})
		tuple.Elems = append(tuple.Elems, &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: b.Pos}, Path: &syntax.Path{Pos: b.Pos, Segments: []syntax.PathSegment{{Pos: b.Pos, Name: b.Name, Mark: b.Mark}}}})
	}
	arms := []syntax.MatchArm{{Pat: x.Pat, Body: tuple}}
	if x.Else != nil {
		arms = append(arms, syntax.MatchArm{Pat: &syntax.WildPat{Pos: pos}, Body: x.Else})
	}
	return &syntax.LetStmt{Pos: pos, Attrs: x.Attrs, Pat: outer, Init: &syntax.MatchExpr{ExprBase: syntax.ExprBase{Pos: pos}, X: x.Init, Arms: arms}}
}

// patBindings lists the names pattern p binds, in order (an or-pattern's
// alternatives bind the same names; the first is read).
func (fb *fnBuilder) patBindings(p syntax.Pat) []*syntax.IdentPat {
	var out []*syntax.IdentPat
	var walk func(p syntax.Pat)
	walk = func(p syntax.Pat) {
		switch x := p.(type) {
		case *syntax.IdentPat:
			if x.Name != "_" && !fb.isConstIdentPat(x) && !fb.isUnitVariantIdent(x) {
				out = append(out, x)
			}
			if x.Sub != nil {
				walk(x.Sub)
			}
		case *syntax.OrPat:
			if len(x.Alts) > 0 {
				walk(x.Alts[0])
			}
		case *syntax.ParenPat:
			walk(x.Elem)
		case *syntax.RefPat:
			walk(x.Elem)
		case *syntax.BoxPat:
			walk(x.Elem)
		case *syntax.TuplePat:
			for _, e := range x.Elems {
				walk(e)
			}
		case *syntax.SlicePat:
			for _, e := range x.Elems {
				walk(e)
			}
		case *syntax.TupleStructPat:
			for _, e := range x.Elems {
				walk(e)
			}
		case *syntax.StructPat:
			for _, f := range x.Fields {
				if f.Pat != nil {
					walk(f.Pat)
				} else {
					out = append(out, &syntax.IdentPat{Name: f.Name})
				}
			}
		}
	}
	walk(p)
	return out
}

// isPlaceExpr reports whether e denotes a place (a variable, field,
// index or dereference) rather than a value.
func isPlaceExpr(e syntax.Expr) bool {
	switch x := unwrapParens(e).(type) {
	case *syntax.PathExpr:
		return len(x.Path.Segments) == 1
	case *syntax.FieldExpr:
		return isPlaceExpr(x.X)
	case *syntax.IndexExpr:
		return isPlaceExpr(x.X)
	case *syntax.UnaryExpr:
		return x.Op == "*"
	}
	return false
}

// litLetBoundHint types `let a = 42;` from a later call `f(a)` / `f(&a)`
// to a generic fn whose parameter T (or &T) is bounded by a trait one
// numeric type implements (`fn foo2<I: Foo>(x: I)` with only `impl Foo
// for isize`), as rustc's inference does; else nil.
func (fb *fnBuilder) litLetBoundHint(name string, rest []syntax.Stmt, float bool) *Type {
	isName := func(e syntax.Expr) bool {
		pe, ok := unwrapParens(e).(*syntax.PathExpr)
		return ok && pe.Path != nil && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name
	}
	var out *Type
	var visit func(node any)
	visit = func(node any) {
		interp.VisitSyntax(node, func(n any) bool {
			if out != nil {
				return false
			}
			// `println!("{}", foo2(a))`: look into the expansion.
			switch m := n.(type) {
			case *syntax.MacroStmt:
				if m.Mac != nil {
					e, ss := fb.l.cp.ExpandStmtMacro(m.Mac, fb.mod)
					if e != nil {
						visit(e)
					}
					for _, s := range ss {
						visit(s)
					}
				}
				return false
			case *syntax.MacroExpr:
				if m.Mac != nil {
					if e := fb.l.cp.ExpandExprMacro(m.Mac, fb.mod); e != nil {
						visit(e)
					}
				}
				return false
			}
			ce, ok := n.(*syntax.CallExpr)
			if !ok {
				return true
			}
			pe, ok := unwrapParens(ce.Fn).(*syntax.PathExpr)
			if !ok {
				return true
			}
			fd, ok := fb.l.cp.ResolveValue(pe.Path, fb.mod).(*interp.FnDef)
			if !ok || fd.Item == nil || fd.Item.Sig.SelfParam != nil {
				return true
			}
			for i, ae := range ce.Args {
				if i >= len(fd.Item.Sig.Params) {
					break
				}
				pTy := fd.Item.Sig.Params[i].Type
				if re, isRe := unwrapParens(ae).(*syntax.RefExpr); isRe && isName(re.X) {
					rt, isRef := pTy.(*syntax.RefType)
					if !isRef {
						continue
					}
					pTy = rt.Elem
				} else if !isName(ae) {
					continue
				}
				pt, isPT := pTy.(*syntax.PathType)
				if !isPT || len(pt.Path.Segments) != 1 {
					continue
				}
				if h := fb.litTraitBoundHint(fd, pt.Path.Segments[0].Name, float); h != nil {
					out = h
					return false
				}
			}
			return true
		})
	}
	for _, st := range rest {
		if visit(st); out != nil {
			break
		}
	}
	return out
}

// isVecInit reports whether e builds a Vec (`vec![..]`, `Vec::new()`,
// `Vec::with_capacity(n)`, `.to_vec()`, `.collect::<Vec<_>>()`).
func isVecInit(e syntax.Expr) bool {
	switch x := unwrapParens(e).(type) {
	case *syntax.MacroExpr:
		return x.Mac != nil && x.Mac.Path != nil && len(x.Mac.Path.Segments) > 0 && x.Mac.Path.Segments[len(x.Mac.Path.Segments)-1].Name == "vec"
	case *syntax.CallExpr:
		if pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr); ok && len(pe.Path.Segments) >= 2 {
			segs := pe.Path.Segments
			return segs[len(segs)-2].Name == "Vec" && (segs[len(segs)-1].Name == "new" || segs[len(segs)-1].Name == "with_capacity")
		}
	case *syntax.MethodCallExpr:
		if x.Method == "collect" && x.Turbo != nil && len(x.Turbo.Args) == 1 {
			return isVecTypeAST(x.Turbo.Args[0].Type)
		}
		return x.Method == "to_vec"
	}
	return false
}

// isVecTypeAST reports whether t is written `Vec<..>`.
func isVecTypeAST(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	return ok && pt.Path != nil && len(pt.Path.Segments) > 0 && pt.Path.Segments[len(pt.Path.Segments)-1].Name == "Vec"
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
	case *syntax.MacroPat:
		fb.bindPat(fb.patMacro(x.Mac), p)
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
		// Matched through a reference (`match last { None => .. }` with
		// `last: &mut Option<_>`): the pointee decides.
		vt := p.Type
		for vt != nil && vt.Kind == TyRef {
			vt = vt.Elem
		}
		if vt != nil && vt.Kind == TyOption && x.Name == "None" {
			return
		}
		if vt != nil && vt.Kind == TyEnum {
			if en := fb.l.enumMap[vt.Name]; en != nil {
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
		if x.ByRef && len(p.Projs) == 0 && fb.defaultRefTemps[p.Local] {
			// `Cap { ref sub }` matched through a reference: the default
			// binding mode is already by-ref, so `sub` is that reference.
			val = Operand{Kind: OpCopy, Place: p}
		} else if x.Mut && !x.ByRef && len(p.Projs) == 0 && fb.defaultRefTemps[p.Local] && ty != nil && ty.Kind == TyRef && ty.Elem != nil {
			// `let (mut a, _) = &pair;`: `mut` resets the default binding
			// mode, so `a` is a copy of the pointee.
			ty = ty.Elem
			val = Operand{Kind: OpCopy, Place: Place{Local: p.Local, Projs: []Projection{{Kind: ProjDeref, Type: ty}}, Type: ty}}
		} else if x.ByRef {
			refTy := &Type{Kind: TyRef, Elem: ty, Mut: x.Mut}
			tmp := fb.newTemp(refTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvRef, Place: p, Mut: x.Mut, Type: refTy})
			ty = refTy
			val = Operand{Kind: OpCopy, Place: tmp}
		} else {
			val = Operand{Kind: OpCopy, Place: p}
			// Binding a droppable value by value moves it out of the matched
			// place (`match e { E::Fine(g) => .. }`, and a whole local bound
			// by a catch-all arm, `match kind { .., kind => v.push(kind) }`):
			// the place must not be dropped again at scope end.
			fb.markMoved(val)
		}
		id := fb.newLocal(x.Name, ty, x.Mut)
		fb.emitAssign(Place{Local: id, Type: ty}, Rvalue{Kind: RvUse, Left: val, Type: ty})
		fb.bindNameMarked(x.Name, x.Mark, id)
		if x.Sub != nil {
			fb.bindPat(x.Sub, p)
		}
	case *syntax.TuplePat:
		wasRef := p.Type != nil && p.Type.Kind == TyRef
		refMut := wasRef && p.Type.Mut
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
					if wasRef {
						fp = fb.defaultBindRef(fp, refMut)
					}
					fb.bindPat(ep, fp)
				}
			}
		}
	case *syntax.TupleStructPat:
		// Auto-deref &Enum / &&Enum / &Option / &Result (match ergonomics!)
		refMut := false
		wasRef := false
		for p.Type != nil && p.Type.Kind == TyRef {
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
				fp = fb.defaultBindRef(fp, refMut)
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
				fp = fb.defaultBindRef(fp, refMut)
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
						for i, ep := range expandRest(x.Elems, len(v.Fields)) {
							if i < len(v.Fields) {
								fp := Place{
									Local: dp.Local,
									Projs: append(append([]Projection{}, dp.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: v.Fields[i].Name, Type: v.Fields[i].Type}),
									Type:  v.Fields[i].Type,
								}
								if wasRef {
									fp = fb.defaultBindRef(fp, refMut)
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
				for i, ep := range expandRest(x.Elems, len(st.Fields)) {
					if i < len(st.Fields) {
						fp := Place{
							Local: p.Local,
							Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: st.Fields[i].Name, Type: st.Fields[i].Type}),
							Type:  st.Fields[i].Type,
						}
						if wasRef {
							fp = fb.defaultBindRef(fp, refMut)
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
		if tp := stdVariantStructPat(x, p.Type); tp != nil {
			if wasRef {
				fb.bindPat(tp, fb.refOfPlace(p, refMut))
			} else {
				fb.bindPat(tp, p)
			}
			return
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
										fp = fb.defaultBindRef(fp, refMut)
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
								fp = fb.defaultBindRef(fp, refMut)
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
		// Default binding mode: matching through a reference (`&mut [T]`,
		// `&[T; N]`, a borrowed slice) binds each element as `&T` / `&mut T`.
		byRef, refMut := false, false
		if p.Type != nil && (p.Type.Kind == TyRef || p.Type.Kind == TySlice) {
			byRef, refMut = true, p.Type.Mut
		}
		p = fb.derefPlaceIfRef(p)
		elemTy := fb.iterElemType(p)
		bindElem := func(ep syntax.Pat, fp Place) {
			if byRef {
				fp = fb.defaultBindRef(fp, refMut)
			}
			fb.bindPat(ep, fp)
		}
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
				fb.noteConstIndex(idxT.Local, int64(i))
				fp := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxT.Local, Type: elemTy}), Type: elemTy}
				bindElem(ep, fp)
			}
			return
		}
		for i := 0; i < restIdx; i++ {
			idxT := fb.newTemp(UsizeTy)
			fb.emitAssign(idxT, Rvalue{Kind: RvUse, Left: fb.intOp(int64(i), UsizeTy), Type: UsizeTy})
			fb.noteConstIndex(idxT.Local, int64(i))
			fp := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxT.Local, Type: elemTy}), Type: elemTy}
			bindElem(x.Elems[i], fp)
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
			fb.bindNameMarked(ip.Name, ip.Mark, id)
		}
		for j := 0; j < after; j++ {
			ep := x.Elems[restIdx+1+j]
			off := int64(after - j)
			idxT := fb.newTemp(UsizeTy)
			fb.emitAssign(idxT, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(off, UsizeTy), Type: UsizeTy})
			fp := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxT.Local, Type: elemTy}), Type: elemTy}
			bindElem(ep, fp)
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
	case *syntax.MacroPat:
		fb.matchPatBranch(fb.patMacro(x.Mac), scrut, matchBB, failBB)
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
		s := scrut
		for s.Type != nil && s.Type.Kind == TyRef {
			s = fb.derefPlace(s)
		}
		vname := x.Path.Segments[len(x.Path.Segments)-1].Name
		if s.Type != nil && s.Type.Kind == TyOption {
			wantDisc := int64(0)
			if vname == "Some" {
				wantDisc = 1
			}
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: s, Type: I32Ty})
			innerBB := matchBB
			if vname == "Some" && len(x.Elems) == 1 && !fb.irrefutable(x.Elems[0]) {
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
			if len(x.Elems) == 1 && !fb.irrefutable(x.Elems[0]) {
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
							if !fb.irrefutable(ep) {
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
							for i, ep := range expandRest(x.Elems, len(v.Fields)) {
								if i < len(v.Fields) && !fb.irrefutable(ep) {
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
				for i, ep := range expandRest(x.Elems, len(st.Fields)) {
					if i < len(st.Fields) && !fb.irrefutable(ep) {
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
		if tp := stdVariantStructPat(x, s.Type); tp != nil {
			fb.matchPatBranch(tp, scrut, matchBB, failBB)
			return
		}
		vname := x.Path.Segments[len(x.Path.Segments)-1].Name
		if s.Type != nil && s.Type.Kind == TyStruct {
			if st := fb.l.structMap[s.Type.Name]; st != nil {
				for _, fpat := range x.Fields {
					if fpat.Pat == nil || fb.irrefutable(fpat.Pat) {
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
							if fpat.Pat != nil && !fb.irrefutable(fpat.Pat) {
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
								if fpat.Pat == nil || fb.irrefutable(fpat.Pat) {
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
				if _, ok := ep.(*syntax.RestPat); ok || fb.irrefutable(ep) {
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
			if fb.irrefutable(ep) {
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
				if fb.irrefutable(ep) {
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

// patMacro returns the pattern a macro in pattern position expands to
// (`id!(Some(a))`), expanded once per call site.
func (fb *fnBuilder) patMacro(mac *syntax.MacroCall) syntax.Pat {
	if p, ok := fb.l.patMacros[mac]; ok {
		return p
	}
	if fb.l.patMacros == nil {
		fb.l.patMacros = map[*syntax.MacroCall]syntax.Pat{}
	}
	p := fb.l.cp.ExpandPatMacro(mac, fb.mod)
	fb.l.patMacros[mac] = p
	return p
}

// expandRest lays the element patterns of a tuple(-struct) pattern out over
// its n fields: a `..` stands for as many wildcards as the fields it skips
// (`S(a, .., b, c)` over 5 fields binds fields 0, 3 and 4).
func expandRest(elems []syntax.Pat, n int) []syntax.Pat {
	for i, ep := range elems {
		if _, ok := ep.(*syntax.RestPat); !ok {
			continue
		}
		out := make([]syntax.Pat, 0, n)
		out = append(out, elems[:i]...)
		for len(out) < n-(len(elems)-i-1) {
			out = append(out, &syntax.WildPat{})
		}
		return append(out, elems[i+1:]...)
	}
	return elems
}

// irrefutable reports whether pat matches every value. A lowercase name is
// a binding unless it names a unit enum variant or const in scope (`use
// Color::cyan;` makes `(cyan, cyan)` a refutable pattern).
func (fb *fnBuilder) irrefutable(pat syntax.Pat) bool {
	if pat == nil {
		return true
	}
	switch x := pat.(type) {
	case *syntax.WildPat:
		return true
	case *syntax.IdentPat:
		if x.Sub != nil || x.Name == "None" || (len(x.Name) > 0 && x.Name[0] >= 'A' && x.Name[0] <= 'Z') {
			return false
		}
		return !fb.isConstIdentPat(x) && !fb.isUnitVariantIdent(x)
	case *syntax.ParenPat:
		return fb.irrefutable(x.Elem)
	case *syntax.RefPat:
		return fb.irrefutable(x.Elem)
	}
	return false
}

// isUnitVariantIdent reports whether the pattern name x resolves to a
// fieldless enum variant in scope (imported by `use Enum::Variant`).
func (fb *fnBuilder) isUnitVariantIdent(x *syntax.IdentPat) bool {
	if x.ByRef || x.Mut || x.Name == "" || x.Name == "_" {
		return false
	}
	p := &syntax.Path{Segments: []syntax.PathSegment{{Name: x.Name}}}
	vd, ok := fb.l.cp.ResolveValue(p, fb.mod).(*interp.VariantDef)
	return ok && vd.Kind == syntax.UnitStruct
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
	if ty.Kind == TyF32 {
		// Round the decimal text straight to f32: through f64 first the value
		// can round twice (`9007199791611905.0f32`, rust#32805).
		f, _ = strconv.ParseFloat(s, 32)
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
	targetRetTy := fb.fn.RetType
	if methodName == "" {
		// Also handle `let v2 = varName.method().unwrap_or_default();` where `v2`'s type is inferred from `rest[j+1:]`,
		// and `Struct { f: varName.method()... }`!
		peelUnwrap := func(e syntax.Expr) (string, bool) {
			e = unwrapParens(e)
			unwrapped := false
			if mc, ok := e.(*syntax.MethodCallExpr); ok && (mc.Method == "unwrap_or_default" || mc.Method == "unwrap" || mc.Method == "unwrap_or" || mc.Method == "expect") {
				unwrapped = true
				e = unwrapParens(mc.Recv)
			}
			if mc, ok := e.(*syntax.MethodCallExpr); ok && len(mc.Args) == 0 {
				if rpe, isP := unwrapParens(mc.Recv).(*syntax.PathExpr); isP && len(rpe.Path.Segments) == 1 && rpe.Path.Segments[0].Name == varName {
					return mc.Method, unwrapped
				}
			}
			return "", false
		}
		var scanExprForStruct func(ex syntax.Expr)
		scanExprForStruct = func(ex syntax.Expr) {
			if ex == nil || methodName != "" {
				return
			}
			ex = unwrapParens(ex)
			switch sx := ex.(type) {
			case *syntax.ReturnExpr:
				scanExprForStruct(sx.X)
			case *syntax.StructExpr:
				if sx.Path != nil {
					if ent2 := fb.l.cp.ResolveType(sx.Path, fb.mod); ent2 != nil {
						if td2, okT := ent2.(*interp.TypeDef); okT && td2.Kind == interp.TDStruct && len(td2.Generics) == 0 {
							st2 := fb.l.instantiateTypeDef(td2, nil)
							if sdef2 := fb.l.structMap[st2.Name]; sdef2 != nil {
								for _, fi := range sx.Fields {
									if mn, unwr := peelUnwrap(fi.Value); mn != "" {
										for _, sf := range sdef2.Fields {
											if sf.Name == fi.Name {
												methodName = mn
												if unwr {
													targetRetTy = &Type{Kind: TyOption, Elem: sf.Type}
												} else {
													targetRetTy = sf.Type
												}
												return
											}
										}
									}
								}
							}
						}
					}
				}
				for _, fi := range sx.Fields {
					scanExprForStruct(fi.Value)
				}
			case *syntax.CallExpr:
				for _, a := range sx.Args {
					scanExprForStruct(a)
				}
			case *syntax.MethodCallExpr:
				scanExprForStruct(sx.Recv)
				for _, a := range sx.Args {
					scanExprForStruct(a)
				}
			case *syntax.TupleExpr:
				for _, el := range sx.Elems {
					scanExprForStruct(el)
				}
			case *syntax.BlockExpr:
				for _, st := range sx.Stmts {
					if ls2, okL := st.(*syntax.LetStmt); okL {
						scanExprForStruct(ls2.Init)
					} else if es2, okE := st.(*syntax.ExprStmt); okE {
						scanExprForStruct(es2.Expr)
					}
				}
			case *syntax.IfExpr:
				scanExprForStruct(sx.Then)
				scanExprForStruct(sx.Else)
			case *syntax.MatchExpr:
				for _, arm := range sx.Arms {
					scanExprForStruct(arm.Body)
				}
			}
		}
		for j, s := range rest {
			if ls, okL := s.(*syntax.LetStmt); okL && ls.Init != nil {
				if mn, unwr := peelUnwrap(ls.Init); mn != "" {
					var h *Type
					if ls.Type != nil && !containsInfer(ls.Type) {
						h = fb.l.resolveType(ls.Type, fb.mod, fb.selfTy, fb.tyArgs)
					} else if ip, okI := ls.Pat.(*syntax.IdentPat); okI {
						h = fb.inferLetHintFromStmts(ip.Name, rest[j+1:], nil)
					}
					if h != nil {
						methodName = mn
						if unwr {
							targetRetTy = &Type{Kind: TyOption, Elem: h}
						} else {
							targetRetTy = h
						}
						break
					}
				}
				scanExprForStruct(ls.Init)
			}
			if es, okE := s.(*syntax.ExprStmt); okE {
				scanExprForStruct(es.Expr)
			}
			if methodName != "" {
				break
			}
		}
	}
	if methodName == "" || targetRetTy == nil {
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
		fb.inferTypeParamFromAST(fn.Item.Sig.Ret, targetRetTy, implGset, inferred)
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
func (fb *fnBuilder) inferLetHintFromStmts(varName string, rest []syntax.Stmt, blockWant *Type) *Type {
	// Match how `e` references `varName`:
	// kind: 0 = no match, 1 = direct `x`, 2 = `&x` / `&mut x`, 3 = `&*x`,
	// 6 = `x.clone()` (x is T or &T: the hint is T, flagged in cloneHint)
	matchVarUse := func(e syntax.Expr) int {
		e = unwrapParens(e)
		if pe, ok := e.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == varName {
			return 1
		}
		if mc, ok := e.(*syntax.MethodCallExpr); ok && mc.Method == "clone" && len(mc.Args) == 0 {
			if pe, ok2 := unwrapParens(mc.Recv).(*syntax.PathExpr); ok2 && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == varName {
				return 6
			}
		}
		// 7 = `x.as_ptr()` / `x.as_mut_ptr()` of a NonNull/raw-pointer binding
		// whose init only casts (fb.ptrCastLet): the pointer param's type.
		if mc, ok := e.(*syntax.MethodCallExpr); ok && fb.ptrCastLet && (mc.Method == "as_ptr" || mc.Method == "as_mut_ptr") && len(mc.Args) == 0 {
			if pe, ok2 := unwrapParens(mc.Recv).(*syntax.PathExpr); ok2 && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == varName {
				return 7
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
		// `x[i]` (element use) hints the element type of an array literal `x`.
		if ix, ok := e.(*syntax.IndexExpr); ok {
			if _, isRange := unwrapParens(ix.Index).(*syntax.RangeExpr); !isRange {
				if pe, ok2 := unwrapParens(ix.X).(*syntax.PathExpr); ok2 && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == varName {
					return 4
				}
			}
		}
		// `Box::new(v.into_iter())` / `&mut v.into_iter()` passed as a
		// `dyn Iterator<Item = X>`: v is a Vec<X>.
		if ce, ok := e.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
			if pe, ok2 := unwrapParens(ce.Fn).(*syntax.PathExpr); ok2 && len(pe.Path.Segments) == 2 && pe.Path.Segments[0].Name == "Box" && pe.Path.Segments[1].Name == "new" {
				e = unwrapParens(ce.Args[0])
			}
		}
		if re, ok := e.(*syntax.RefExpr); ok {
			e = unwrapParens(re.X)
		}
		if mc, ok := e.(*syntax.MethodCallExpr); ok && mc.Method == "into_iter" && len(mc.Args) == 0 {
			if pe, ok2 := unwrapParens(mc.Recv).(*syntax.PathExpr); ok2 && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == varName {
				return 5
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
		case 6:
			fb.cloneHint = true
			return paramTy
		case 7:
			if paramTy.Kind == TyPtr && paramTy.Elem != nil {
				return paramTy
			}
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
		case 4:
			// Len -1 marks an element-only hint, valid only for array-literal initializers.
			return &Type{Kind: TyArray, Elem: paramTy, Len: -1}
		case 5:
			if paramTy.Kind == TyDynTrait {
				if def := fb.l.dynMap[paramTy.Name]; def != nil {
					for _, m := range def.Methods {
						if m.Name == "next" && m.Ret != nil && m.Ret.Kind == TyOption && m.Ret.Elem != nil {
							return &Type{Kind: TyVec, Elem: m.Ret.Elem}
						}
					}
				}
			}
		}
		return nil
	}

	hasUnboundGeneric := func(t syntax.Type, fn *interp.FnDef, sub map[string]*Type) bool {
		if t == nil || fn == nil || fn.Item == nil {
			return false
		}
		gps := map[string]bool{}
		for _, gp := range fn.Item.Sig.Generics.Params {
			if (gp.Kind == syntax.TypeParam || gp.Kind == syntax.ConstParam) && (sub == nil || sub[gp.Name] == nil) {
				gps[gp.Name] = true
			}
		}
		if fn.Impl != nil {
			for _, gp := range fn.Impl.Params {
				if sub == nil || sub[gp] == nil {
					gps[gp] = true
				}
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
				// `T`, and `T::Assoc` (an associated type of an unbound param).
				if len(x.Path.Segments) >= 1 && gps[x.Path.Segments[0].Name] {
					return true
				}
				if x.Path.QSelf != nil && check(x.Path.QSelf) {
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
				if pt, ok := x.Len.(*syntax.PathExpr); ok && len(pt.Path.Segments) == 1 && gps[pt.Path.Segments[0].Name] {
					return true
				}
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

	var matchHintInExpr func(expr syntax.Expr, expected *Type) *Type
	matchHintInExpr = func(expr syntax.Expr, expected *Type) *Type {
		if expr == nil || expected == nil {
			return nil
		}
		expr = unwrapParens(expr)
		if kind := matchVarUse(expr); kind != 0 {
			if h := unwrapHint(expected, kind); h != nil {
				return h
			}
		}
		switch ex := expr.(type) {
		case *syntax.MethodCallExpr:
			// `x.lower()` where the expected type's `lower` returns Self (and takes
			// &self / self): x has the expected type.
			if matchVarUse(ex.Recv) == 1 && (expected.Kind == TyStruct || expected.Kind == TyEnum) {
				if fd, _, _ := fb.l.lookupMethod(expected, ex.Method); fd != nil && fd.Item != nil && fd.Item.Sig.SelfParam != nil && isSelfTypeAST(fd.Item.Sig.Ret) {
					return expected
				}
			}
			// `b.into_inner()` (ret `GenericArray<T, N>`) wanted as a known type,
			// b built by an untyped `ArrayBuilder::new()`: the impl's params
			// follow from the return type, and b is the impl's self type.
			if matchVarUse(ex.Recv) == 1 && fb.hintRecvDef != nil {
				if h := fb.recvFromMethodRet(fb.hintRecvDef, ex.Method, expected); h != nil {
					return h
				}
				// `tfields.into()` wanted as `Fields` (`impl From<LiteMap<Key,
				// Value>> for Fields`): the From impl's source type.
				if ex.Method == "into" && len(ex.Args) == 0 {
					if h := fb.recvFromInto(fb.hintRecvDef, expected); h != nil {
						return h
					}
				}
			}
		case *syntax.MatchExpr:
			// `match var { Some(y) => <uses y with type expected>, .. }`
			// pins var as Option<..>; otherwise arms flow `expected` on.
			if matchVarUse(ex.X) == 1 {
				for _, arm := range ex.Arms {
					if tp, ok := arm.Pat.(*syntax.TupleStructPat); ok && tp.Path != nil && len(tp.Path.Segments) > 0 && tp.Path.Segments[len(tp.Path.Segments)-1].Name == "Some" && len(tp.Elems) == 1 {
						if ip, ok := tp.Elems[0].(*syntax.IdentPat); ok {
							if h := fb.inferLetHintFromStmts(ip.Name, []syntax.Stmt{&syntax.ExprStmt{Expr: arm.Body}}, expected); h != nil && h.Kind != TyUnit {
								return &Type{Kind: TyOption, Elem: h}
							}
						}
					}
				}
			} else if matchVarUse(ex.X) == 0 {
				for _, arm := range ex.Arms {
					if !patBindsName(arm.Pat, varName) {
						if h := matchHintInExpr(arm.Body, expected); h != nil {
							return h
						}
					}
				}
			}
		case *syntax.BlockExpr:
			if n := len(ex.Stmts); n > 0 {
				if es, ok := ex.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi {
					return matchHintInExpr(es.Expr, expected)
				}
			}
		case *syntax.IfExpr:
			// Both branches yield the expected type.
			if h := matchHintInExpr(ex.Then, expected); h != nil {
				return h
			}
			if ex.Else != nil {
				return matchHintInExpr(ex.Else, expected)
			}
		case *syntax.RefExpr:
			if expected.Kind == TyRef && expected.Elem != nil {
				return matchHintInExpr(ex.X, expected.Elem)
			}
		case *syntax.BinaryExpr:
			// `Some(major * 10000 + minor)` wanted as Option<u64> (libc
			// build.rs): arithmetic operands have the result's numeric type.
			if expected.IsNumeric() {
				switch ex.Op {
				case "+", "-", "*", "/", "%", "&", "|", "^":
					if h := matchHintInExpr(ex.L, expected); h != nil {
						return h
					}
					return matchHintInExpr(ex.R, expected)
				case "<<", ">>":
					return matchHintInExpr(ex.L, expected)
				}
			}
		case *syntax.TupleExpr:
			if expected.Kind == TyTuple && len(ex.Elems) == len(expected.Elems) {
				for i, el := range ex.Elems {
					if h := matchHintInExpr(el, expected.Elems[i]); h != nil {
						return h
					}
				}
			}
		case *syntax.ArrayExpr:
			// `[k, k, k, k]` passed where `[W; 4]` is expected.
			if (expected.Kind == TyArray || expected.Kind == TySlice) && expected.Elem != nil {
				for _, el := range ex.Elems {
					if h := matchHintInExpr(el, expected.Elem); h != nil {
						return h
					}
				}
			}
		case *syntax.CallExpr:
			if pe, ok2 := unwrapParens(ex.Fn).(*syntax.PathExpr); ok2 && len(pe.Path.Segments) >= 1 {
				last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
				if len(ex.Args) == 1 {
					if last == "Ok" && expected.Kind == TyResult && expected.Ok != nil {
						if h := matchHintInExpr(ex.Args[0], expected.Ok); h != nil {
							return h
						}
					} else if last == "Err" && expected.Kind == TyResult && expected.Err != nil {
						if h := matchHintInExpr(ex.Args[0], expected.Err); h != nil {
							return h
						}
					} else if last == "Some" && expected.Kind == TyOption && expected.Elem != nil {
						if h := matchHintInExpr(ex.Args[0], expected.Elem); h != nil {
							return h
						}
					} else if last == "new" && len(pe.Path.Segments) >= 2 && pe.Path.Segments[len(pe.Path.Segments)-2].Name == "Box" && expected.Kind == TyBox && expected.Elem != nil {
						if h := matchHintInExpr(ex.Args[0], expected.Elem); h != nil {
							return h
						}
					}
				}
				if expected.Kind == TyEnum {
					if en := fb.l.enumMap[expected.Name]; en != nil {
						for _, v := range en.Variants {
							if v.Name == last && len(v.Fields) == len(ex.Args) {
								for i, ae := range ex.Args {
									if h := matchHintInExpr(ae, v.Fields[i].Type); h != nil {
										return h
									}
								}
							}
						}
					}
				}
			}
		case *syntax.StructExpr:
			if expected.Kind == TyStruct {
				if sd := fb.l.structMap[expected.Name]; sd != nil {
					for _, ef := range ex.Fields {
						val := ef.Value
						if val == nil {
							val = &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: ef.Name}}}}
						}
						for _, sf := range sd.Fields {
							if sf.Name == ef.Name {
								if h := matchHintInExpr(val, sf.Type); h != nil {
									return h
								}
							}
						}
					}
				}
			}
		}
		return nil
	}

	matchRetHint := func(retExpr syntax.Expr) *Type {
		if retExpr == nil {
			return nil
		}
		if blockWant != nil && blockWant.Kind != TyUnit {
			if h := matchHintInExpr(retExpr, blockWant); h != nil {
				return h
			}
		}
		if fb.fn == nil || fb.fn.RetType == nil {
			return nil
		}
		if h := matchHintInExpr(retExpr, fb.fn.RetType); h != nil {
			return h
		}
		retExpr = unwrapParens(retExpr)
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
	// nested counts the blocks scanExpr has entered: a nested block's tail is
	// the value of its enclosing expression (`let w = if c { w } else { .. }`),
	// not the function's return, so matchRetHint applies only at depth 0.
	nested := 0
	// laterLetTy is the written type of `let name: T = ..` among the
	// statements scanned (a comparison partner declared after varName).
	laterLetTy := func(e syntax.Expr) *Type {
		pe, ok := unwrapParens(e).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 {
			return nil
		}
		for _, s := range rest {
			if ls, isLet := s.(*syntax.LetStmt); isLet && ls.Type != nil && !containsInfer(ls.Type) {
				if ip, isIP := ls.Pat.(*syntax.IdentPat); isIP && ip.Name == pe.Path.Segments[0].Name {
					return fb.l.resolveType(ls.Type, fb.mod, fb.selfTy, fb.tyArgs)
				}
			}
		}
		return nil
	}

	scanExpr = func(e syntax.Expr) *Type {
		if e == nil {
			return nil
		}
		switch x := e.(type) {
		case *syntax.ParenExpr:
			return scanExpr(x.X)
		case *syntax.TryExpr:
			return scanExpr(x.X)
		case *syntax.BlockExpr:
			if x != nil {
				nested++
				h := scanStmts(x.Stmts)
				nested--
				return h
			}
		case *syntax.CallExpr:
			if pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr); ok && len(pe.Path.Segments) >= 1 {
				// `Cursor::new(v)` / `Cursor::new(&mut v)`: Cursor<Vec<T>> only
				// implements Read/Write/Seek for u8, so v is a Vec<u8>.
				if segs := pe.Path.Segments; len(x.Args) == 1 && len(segs) >= 2 && segs[len(segs)-1].Name == "new" && segs[len(segs)-2].Name == "Cursor" {
					if kind := matchVarUse(x.Args[0]); kind == 1 || kind == 2 || kind == 6 {
						return &Type{Kind: TyVec, Elem: U8Ty}
					}
				}
				var fn *interp.FnDef
				var fnSelf *Type
				var fnSub map[string]*Type
				if len(pe.Path.Segments) == 1 {
					nm := pe.Path.Segments[0].Name
					if lf, ok2 := fb.localFns[nm]; ok2 {
						fn = lf
					} else if ent := fb.l.cp.ResolveValue(pe.Path, fb.mod); ent != nil {
						if fd, ok3 := ent.(*interp.FnDef); ok3 {
							fn = fd
						}
					}
				} else if fd, ok2 := fb.l.cp.ResolveValue(pe.Path, fb.mod).(*interp.FnDef); ok2 && fd.Impl == nil {
					// `crate::internal::sel(&mut s)` (crossbeam-channel's
					// `$crate::internal::try_select(&mut $sel, ..)`): a free fn.
					fn = fd
				} else {
					last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
					typePath := &syntax.Path{Segments: pe.Path.Segments[:len(pe.Path.Segments)-1]}
					if ent := fb.l.cp.ResolveType(typePath, fb.mod); ent != nil {
						if td, ok2 := ent.(*interp.TypeDef); ok2 {
							if len(td.Generics) == 0 {
								st := fb.l.instantiateTypeDef(td, nil)
								if fd, _, _ := fb.l.lookupMethod(st, last); fd != nil {
									fn = fd
									fnSelf = st
								}
							} else {
								for _, im := range td.Impls {
									if im.Trait == nil {
										if fd, okF := im.Fns[last]; okF {
											fn = fd
											// Inside a generic impl, `Other::f(..)` without type
											// arguments usually shares the enclosing params
											// (`SmallVecData::from_heap` in `SmallVec<A>`).
											if sub := sameNamedSubs(im.Params, fb.tyArgs); sub != nil {
												fnSub = sub
												var gargs []*Type
												for _, g := range td.Generics {
													gargs = append(gargs, sub[g])
												}
												if len(gargs) == len(td.Generics) && sameNamedSubs(td.Generics, fb.tyArgs) != nil {
													fnSelf = fb.l.instantiateTypeDef(td, gargs)
												}
											}
											break
										}
									}
								}
							}
						}
					} else if len(pe.Path.Segments) == 2 && pe.Path.Segments[0].Name == "Self" && pe.Path.Segments[0].Args == nil && fb.selfTy != nil {
						// `Self::store(ptr.as_ptr(), v)` in an impl: the enclosing
						// impl's Self (allocator_api2's `Self::from_raw_in`).
						if fd, fs, sub := fb.l.lookupMethod(fb.selfTy, last); fd != nil {
							fn, fnSelf, fnSub = fd, fs, sub
						}
					} else if len(pe.Path.Segments) == 2 && fb.tyArgs != nil && fb.tyArgs[pe.Path.Segments[0].Name] != nil {
						// `T::f(args)` with T a generic param bound to a concrete type.
						st := fb.tyArgs[pe.Path.Segments[0].Name]
						if fd, _, _ := fb.l.lookupMethod(st, last); fd != nil {
							fn = fd
							fnSelf = st
						}
					} else if len(typePath.Segments) >= 2 && fb.tyArgs != nil && fb.tyArgs[typePath.Segments[0].Name] != nil {
						// `Mach::u32x4x4::from_lanes([k, k, k, k])` (rand_chacha): an
						// associated type of a bound param names the callee's Self.
						if st := fb.l.resolvePathType(typePath, fb.mod, fb.selfTy, fb.tyArgs); st != nil && st.Kind != TyUnit {
							if fd, fs, sub := fb.l.lookupMethod(st, last); fd != nil {
								fn, fnSelf, fnSub = fd, fs, sub
							}
						}
					}
				}
				if fn != nil && fn.Item != nil && fn.Item.Sig.SelfParam == nil {
					for i, ae := range x.Args {
						if i < len(fn.Item.Sig.Params) {
							ptAst := fn.Item.Sig.Params[i].Type
							if !containsInfer(ptAst) && !hasUnboundGeneric(ptAst, fn, fnSub) {
								if kind := matchVarUse(ae); kind != 0 {
									pt := fb.l.resolveType(ptAst, fn.Mod, fnSelf, fnSub)
									if h := unwrapHint(pt, kind); h != nil {
										return h
									}
								} else if pt := fb.l.resolveType(ptAst, fn.Mod, fnSelf, fnSub); pt != nil {
									if h := matchHintInExpr(ae, pt); h != nil {
										return h
									}
								}
							}
						}
					}
					// `visit(.., &mut |t, p, a| { tables.push((t, p.clone(), a)) })`
					// (toml_edit): the closure's params take the types of the
					// callee's `F: FnMut(&Table, &Vec<Key>, bool)` bound, so pushes
					// in its body type the let.
					for i, ae := range x.Args {
						if i >= len(fn.Item.Sig.Params) {
							break
						}
						if h := fb.scanClosureArgWithBound(ae, fn.Item.Sig.Params[i].Type, fn, fnSub, fnSelf, scanExpr); h != nil {
							return h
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
								if i >= len(td.Fields) || containsInfer(td.Fields[i].Type) {
									continue
								}
								ft := fb.l.resolveType(td.Fields[i].Type, td.Mod, nil, nil)
								if kind := matchVarUse(ae); kind != 0 {
									if h := unwrapHint(ft, kind); h != nil {
										return h
									}
								} else if h := matchHintInExpr(ae, ft); h != nil {
									return h
								}
							}
						}
					} else if len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "Self" && fb.selfTy != nil && fb.selfTy.Kind == TyStruct {
						// `Self(a, b)` in an impl of a concrete tuple struct.
						if sd := fb.l.structMap[fb.selfTy.Name]; sd != nil {
							for i, ae := range x.Args {
								if i >= len(sd.Fields) {
									break
								}
								if kind := matchVarUse(ae); kind != 0 {
									if h := unwrapHint(sd.Fields[i].Type, kind); h != nil {
										return h
									}
								} else if h := matchHintInExpr(ae, sd.Fields[i].Type); h != nil {
									return h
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
			// `m.try_insert("a", 1i64)` on an untyped `Map::new()`: arguments
			// whose types show syntactically pin the method's impl params.
			if matchVarUse(x.Recv) == 1 && fb.hintRecvDef != nil {
				if h := fb.recvFromMethodArgs(fb.hintRecvDef, x.Method, x.Args); h != nil {
					return h
				}
			}
			// `ch.encode_utf8(&mut buf)` / `encode_utf16(&mut buf)`: buf is a
			// u8 / u16 buffer (`let mut buf = [0; 4];`).
			if (x.Method == "encode_utf8" || x.Method == "encode_utf16") && len(x.Args) == 1 {
				if k := matchVarUse(x.Args[0]); k == 2 || k == 3 {
					el := U8Ty
					if x.Method == "encode_utf16" {
						el = U16Ty
					}
					return &Type{Kind: TyArray, Elem: el, Len: -1}
				}
			}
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
			if x.Method == "clone_from" && matchVarUse(x.Recv) == 1 && len(x.Args) == 1 {
				arg := unwrapParens(x.Args[0])
				if re, isRef := arg.(*syntax.RefExpr); isRef {
					arg = re.X
				}
				if aty := resolveRecvTy(arg); aty != nil {
					for aty != nil && aty.Kind == TyRef {
						aty = aty.Elem
					}
					if aty != nil && aty.Kind != TyUnit {
						return aty
					}
				}
			}
			// `tables.push((pos, t, p.clone(), a))` inside a closure argument whose
			// params are typed by the callee's Fn bound (toml_edit): an empty
			// `Vec::new()` let lowered inside the closure keeps its placeholder,
			// so the pushed value's evident type names the element.
			if fb.syncVecWrap != nil && (x.Method == "push" || x.Method == "push_back") && len(x.Args) == 1 && matchVarUse(lockChainBase(x.Recv)) == 1 {
				if et := fb.guessPushType(x.Args[0]); et != nil {
					return fb.syncVecWrap(et)
				}
			}
			if fb.emptyVecLet && x.Method == "push" && len(x.Args) == 1 && matchVarUse(x.Recv) == 1 {
				if et := fb.syntacticExprType(x.Args[0]); et != nil && et.Kind != TyUnit && !isDefaultGenericTy(et) && completeOrNil(et) != nil {
					return &Type{Kind: TyVec, Elem: et}
				}
			}
			if rty := resolveRecvTy(x.Recv); rty != nil {
				for rty != nil && (rty.Kind == TyRef || rty.Kind == TyBox || rty.Kind == TyRc) {
					rty = rty.Elem
				}
				if rty != nil {
					if rty.Kind == TyVec && !isDefaultGenericTy(rty) && x.Method == "push" && len(x.Args) == 1 {
						if kind := matchVarUse(x.Args[0]); kind != 0 {
							if h := unwrapHint(rty.Elem, kind); h != nil {
								return h
							}
						}
					} else if rty.Kind == TyVec && !isDefaultGenericTy(rty) && x.Method == "extend" && len(x.Args) == 1 {
						// `scratch.extend(enclosing.take())` (serde_json ignore_value):
						// the Option the take empties holds the Vec's items.
						if tk, ok := unwrapParens(x.Args[0]).(*syntax.MethodCallExpr); ok && tk.Method == "take" && len(tk.Args) == 0 && matchVarUse(tk.Recv) == 1 {
							return &Type{Kind: TyOption, Elem: rty.Elem}
						}
					} else if rty.Kind == TyHashMap && !isDefaultGenericTy(rty) && x.Method == "insert" && len(x.Args) == 2 {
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
									if !containsInfer(ptAst) && !hasUnboundGeneric(ptAst, mfn, msub) {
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
		case *syntax.AssignExpr:
			// `m |= one` / `total += x` (not shifts): the operand is the
			// place's type.
			compound := x.Op != "=" && x.Op != "<<=" && x.Op != ">>="
			if (x.Op == "=" || compound) && matchVarUse(x.R) == 1 {
				var resolveLhsTy func(le syntax.Expr) *Type
				resolveLhsTy = func(le syntax.Expr) *Type {
					le = unwrapParens(le)
					switch lx := le.(type) {
					case *syntax.PathExpr:
						if len(lx.Path.Segments) == 1 {
							if rp, found := fb.lookupVarPlace(lx.Path.Segments[0].Name); found {
								return rp.Type
							}
						}
					case *syntax.FieldExpr:
						bt := resolveLhsTy(lx.X)
						for bt != nil && (bt.Kind == TyRef || bt.Kind == TyBox || bt.Kind == TyRc) {
							bt = bt.Elem
						}
						if bt != nil && bt.Kind == TyStruct {
							if sd := fb.l.structMap[bt.Name]; sd != nil {
								for _, fld := range sd.Fields {
									if fld.Name == lx.Name {
										return fld.Type
									}
								}
							}
						}
					}
					return nil
				}
				if lty := resolveLhsTy(x.L); lty != nil && lty.Kind != TyUnit {
					return lty
				}
			}
			// `x = Some(d as u16)` / `x = 5u8` / `x = other_local` (or
			// `*(&mut x) = ..`): the assigned value's type.
			if x.Op == "=" && matchVarUse(stripDerefOfRef(x.L)) == 1 {
				if rt := fb.syntacticExprType(x.R); rt != nil {
					return rt
				}
			}
			if h := scanExpr(x.R); h != nil {
				return h
			}
		case *syntax.ClosureExpr:
			for _, cp := range x.Params {
				if patBindsName(cp.Pat, varName) {
					return nil
				}
			}
			// `|p: &Vec<String>| keep.push(p.clone())`: annotated params type
			// the body's pushes into an empty Vec let.
			var typed map[string]*Type
			for _, cp := range x.Params {
				if ip, ok := cp.Pat.(*syntax.IdentPat); ok && cp.Type != nil && !containsInfer(cp.Type) {
					if typed == nil {
						typed = map[string]*Type{}
					}
					typed[ip.Name] = fb.l.resolveType(cp.Type, fb.mod, fb.selfTy, fb.tyArgs)
				}
			}
			if typed == nil {
				return scanExpr(x.Body)
			}
			saved := fb.synBinds
			binds := make(map[string]*Type, len(saved)+len(typed))
			for k, v := range saved {
				binds[k] = v
			}
			for k, v := range typed {
				binds[k] = v
			}
			fb.synBinds = binds
			fb.closureArgScan++
			h := scanExpr(x.Body)
			fb.closureArgScan--
			fb.synBinds = saved
			return h
		case *syntax.IfExpr:
			if le, ok := x.Cond.(*syntax.LetExpr); ok {
				if kind := matchVarUse(le.X); kind == 1 || kind == 2 || kind == 6 {
					if kind == 6 {
						fb.cloneHint = true
					}
					if ep := fb.inferEnumTypeFromPat(le.Pat); ep != nil {
						return ep
					}
				}
			}
			if h := scanExpr(x.Cond); h != nil {
				return h
			}
			// `if let Some(waker) = waker { push(waker) }` (tokio's
			// Semaphore::close): the body's name is the new binding.
			if !condBindsName(x.Cond, varName) {
				if h := fb.scanWithLetBinds(x.Cond, func() *Type { return scanExpr(x.Then) }); h != nil {
					return h
				}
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
			if condBindsName(x.Cond, varName) {
				return nil
			}
			return scanExpr(x.Body)
		case *syntax.ForExpr:
			if h := scanExpr(x.Iter); h != nil {
				return h
			}
			if patBindsName(x.Pat, varName) {
				return nil
			}
			return scanExpr(x.Body)
		case *syntax.MatchExpr:
			if kind := matchVarUse(x.X); kind == 1 || kind == 2 || kind == 6 {
				if kind == 6 {
					fb.cloneHint = true
				}
				hasSomeIdentity := false
				var otherArmTy *Type
				for _, arm := range x.Arms {
					if ep := fb.inferEnumTypeFromPat(arm.Pat); ep != nil {
						return ep
					}
					if tp, isTP := arm.Pat.(*syntax.TupleStructPat); isTP && tp.Path != nil && len(tp.Path.Segments) > 0 && tp.Path.Segments[len(tp.Path.Segments)-1].Name == "Some" && len(tp.Elems) == 1 {
						if ip, isIP := tp.Elems[0].(*syntax.IdentPat); isIP {
							if pe, isPE := unwrapParens(arm.Body).(*syntax.PathExpr); isPE && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == ip.Name {
								hasSomeIdentity = true
								continue
							}
						}
					}
					if otherArmTy == nil {
						body := unwrapParens(arm.Body)
						if blk, isBlk := body.(*syntax.BlockExpr); isBlk && len(blk.Stmts) > 0 {
							if es, isES := blk.Stmts[len(blk.Stmts)-1].(*syntax.ExprStmt); isES && !es.Semi {
								body = unwrapParens(es.Expr)
							}
						}
						if ce, isCE := body.(*syntax.CallExpr); isCE {
							if cpe, isPE := unwrapParens(ce.Fn).(*syntax.PathExpr); isPE && cpe.Path != nil {
								if ent := fb.l.cp.ResolveValue(cpe.Path, fb.mod); ent != nil {
									if vd, isVD := ent.(*interp.VariantDef); isVD && len(vd.Def.Generics) == 0 {
										otherArmTy = fb.l.instantiateTypeDef(vd.Def, nil)
									}
								}
							}
						} else if se, isSE := body.(*syntax.StructExpr); isSE && se.Path != nil {
							if ent := fb.l.cp.ResolveType(se.Path, fb.mod); ent != nil {
								if td, isTD := ent.(*interp.TypeDef); isTD && len(td.Generics) == 0 {
									otherArmTy = fb.l.instantiateTypeDef(td, nil)
								}
							}
						}
					}
				}
				if hasSomeIdentity && otherArmTy != nil {
					return &Type{Kind: TyOption, Elem: otherArmTy}
				}
			}
			if h := scanExpr(x.X); h != nil {
				return h
			}
			scrutTy := fb.syntacticExprType(x.X)
			for _, arm := range x.Arms {
				if patBindsName(arm.Pat, varName) {
					continue
				}
				body := arm.Body
				if h := fb.scanWithPatBinds(arm.Pat, scrutTy, func() *Type { return scanExpr(body) }); h != nil {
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
			// `self.bitset[i] & x != 0` with `bitset: Vec<usize>`: both
			// operands of an arithmetic, bitwise or comparison operator share
			// a type (shift amounts excepted).
			switch x.Op {
			case "+", "-", "*", "/", "%", "&", "|", "^", "==", "!=", "<", "<=", ">", ">=":
				for i, side := range [2]syntax.Expr{x.L, x.R} {
					if matchVarUse(side) != 1 {
						continue
					}
					other := x.R
					if i == 1 {
						other = x.L
					}
					if ot := fb.syntacticExprType(other); ot != nil && ot.IsNumeric() {
						return ot
					}
				}
			}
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
			// `assert_eq!(x, expected)` with `expected: &[usize]`: x's
			// element type is the other side's (a slice hint becomes the
			// Vec at a Vec-building let).
			if x.Name == "assert_cmp" && len(x.Args) == 2 {
				for i := range 2 {
					if kind := matchVarUse(x.Args[i]); kind == 1 || kind == 6 {
						if kind == 6 {
							fb.cloneHint = true
						}
						ot := fb.syntacticExprType(x.Args[1-i])
						if ot == nil {
							ot = laterLetTy(x.Args[1-i])
						}
						if ot != nil && !isDefaultGenericTy(ot) {
							for ot.Kind == TyRef && ot.Elem != nil {
								ot = ot.Elem
							}
							if ot.Kind == TyArray && ot.Elem != nil {
								ot = &Type{Kind: TySlice, Elem: ot.Elem}
							}
							return ot
						}
					}
				}
			}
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
				if patBindsName(st.Pat, varName) && !(fb.syncVecWrap != nil && isCloneOfVar(st.Init, varName)) {
					return nil
				}
			case *syntax.ExprStmt:
				if !st.Semi && nested == 0 {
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

	h := scanStmts(rest)
	if h != nil && h.Kind == TyArray && h.Len < 0 && !fb.arrayLitInit {
		return nil
	}
	return h
}

// condBindsName reports an `if` / `while` condition whose `let` patterns
// (`let P = e`, `let A = a && let B = b`) bind name.
func condBindsName(cond syntax.Expr, name string) bool {
	switch c := unwrapParens(cond).(type) {
	case *syntax.LetExpr:
		return patBindsName(c.Pat, name)
	case *syntax.BinaryExpr:
		return c.Op == "&&" && (condBindsName(c.L, name) || condBindsName(c.R, name))
	}
	return false
}

func patBindsName(pat syntax.Pat, name string) bool {
	if pat == nil || name == "" {
		return false
	}
	switch p := pat.(type) {
	case *syntax.IdentPat:
		if p.Name == name {
			return true
		}
		return patBindsName(p.Sub, name)
	case *syntax.TuplePat:
		for _, el := range p.Elems {
			if patBindsName(el, name) {
				return true
			}
		}
	case *syntax.TupleStructPat:
		for _, el := range p.Elems {
			if patBindsName(el, name) {
				return true
			}
		}
	case *syntax.StructPat:
		for _, f := range p.Fields {
			if f.Pat != nil {
				if patBindsName(f.Pat, name) {
					return true
				}
			} else if f.Name == name {
				return true
			}
		}
	case *syntax.RefPat:
		return patBindsName(p.Elem, name)
	case *syntax.ParenPat:
		return patBindsName(p.Elem, name)
	case *syntax.SlicePat:
		for _, el := range p.Elems {
			if patBindsName(el, name) {
				return true
			}
		}
	case *syntax.OrPat:
		for _, el := range p.Alts {
			if patBindsName(el, name) {
				return true
			}
		}
	}
	return false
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
		return fb.inferLetHintFromStmts(p.Name, stmts, nil)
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

func (fb *fnBuilder) inferEnumTypeFromPat(pat syntax.Pat) *Type {
	if pat == nil {
		return nil
	}
	switch p := pat.(type) {
	case *syntax.ParenPat:
		return fb.inferEnumTypeFromPat(p.Elem)
	case *syntax.RefPat:
		return fb.inferEnumTypeFromPat(p.Elem)
	case *syntax.TuplePat:
		elems := make([]*Type, len(p.Elems))
		any := false
		for i, el := range p.Elems {
			elems[i] = fb.inferEnumTypeFromPat(el)
			if elems[i] != nil {
				any = true
			}
		}
		if any {
			return &Type{Kind: TyTuple, Elems: elems}
		}
	case *syntax.SlicePat:
		hasRest := false
		var elemTy *Type
		for _, el := range p.Elems {
			if _, isRest := el.(*syntax.RestPat); isRest {
				hasRest = true
			} else if elemTy == nil {
				elemTy = fb.inferEnumTypeFromPat(el)
			}
		}
		if !hasRest {
			return &Type{Kind: TyArray, Elem: elemTy, Len: int64(len(p.Elems))}
		}
	case *syntax.TupleStructPat:
		if p.Path != nil && len(p.Path.Segments) >= 2 {
			tp := &syntax.Path{Global: p.Path.Global, Segments: p.Path.Segments[:len(p.Path.Segments)-1]}
			if ent := fb.l.cp.ResolveType(tp, fb.mod); ent != nil {
				if td, ok := ent.(*interp.TypeDef); ok && td.Kind == interp.TDEnum && len(td.Generics) == 0 {
					return fb.l.instantiateTypeDef(td, nil)
				}
			}
		}
	case *syntax.StructPat:
		if p.Path != nil && len(p.Path.Segments) >= 2 {
			tp := &syntax.Path{Global: p.Path.Global, Segments: p.Path.Segments[:len(p.Path.Segments)-1]}
			if ent := fb.l.cp.ResolveType(tp, fb.mod); ent != nil {
				if td, ok := ent.(*interp.TypeDef); ok && td.Kind == interp.TDEnum && len(td.Generics) == 0 {
					return fb.l.instantiateTypeDef(td, nil)
				}
			}
		}
		if p.Path != nil && p.Path.Segments[len(p.Path.Segments)-1].Args != nil {
			// `S4::<u8> { x, y }`: a turbofish on the struct names its type.
			return fb.structPatHint(p)
		}
	case *syntax.PathPat:
		if p.Path != nil && len(p.Path.Segments) >= 2 {
			tp := &syntax.Path{Global: p.Path.Global, Segments: p.Path.Segments[:len(p.Path.Segments)-1]}
			if ent := fb.l.cp.ResolveType(tp, fb.mod); ent != nil {
				if td, ok := ent.(*interp.TypeDef); ok && td.Kind == interp.TDEnum && len(td.Generics) == 0 {
					return fb.l.instantiateTypeDef(td, nil)
				}
			}
		}
	}
	return nil
}

// structPatHint is the struct type a tuple-struct or struct pattern names,
// its generic arguments from the turbofish or from nested patterns that name
// types themselves; nil when not fully known.
func (fb *fnBuilder) structPatHint(pat syntax.Pat) *Type {
	var path *syntax.Path
	var subs []syntax.Pat
	var fieldIdx []string
	switch p := pat.(type) {
	case *syntax.ParenPat:
		return fb.structPatHint(p.Elem)
	case *syntax.TupleStructPat:
		path, subs = p.Path, p.Elems
		for i := range p.Elems {
			fieldIdx = append(fieldIdx, strconv.Itoa(i))
		}
	case *syntax.StructPat:
		path = p.Path
		for _, f := range p.Fields {
			sp := f.Pat
			if sp == nil {
				continue
			}
			subs = append(subs, sp)
			fieldIdx = append(fieldIdx, f.Name)
		}
	default:
		return nil
	}
	if path == nil {
		return nil
	}
	ent := fb.l.cp.ResolveType(path, fb.mod)
	if _, isAlias := ent.(*interp.TypeAlias); isAlias {
		// `Bar { x }` with `type Bar = Foo<u32>`; `S4::<u8> { .. }` with
		// `type S4<U> = S3<U, char>`.
		if t := fb.l.resolvePathType(path, fb.mod, fb.selfTy, fb.tyArgs); t != nil && t.Kind == TyStruct && completeOrNil(t) != nil {
			return t
		}
		return nil
	}
	td, ok := ent.(*interp.TypeDef)
	if !ok || td.Kind != interp.TDStruct {
		return nil
	}
	if len(td.Generics) == 0 {
		return fb.l.instantiateTypeDef(td, nil)
	}
	var gargs []*Type
	if last := path.Segments[len(path.Segments)-1]; last.Args != nil {
		for _, a := range last.Args.Args {
			if a.Type != nil {
				gargs = append(gargs, fb.l.resolveType(a.Type, fb.mod, fb.selfTy, fb.tyArgs))
			}
		}
		if len(gargs) == len(td.Generics) {
			return fb.l.instantiateTypeDef(td, gargs)
		}
	}
	si, ok := td.Item.(*syntax.StructItem)
	if !ok {
		return nil
	}
	gset := map[string]bool{}
	for _, g := range td.Generics {
		gset[g] = true
	}
	sub := map[string]*Type{}
	for i, sp := range subs {
		h := fb.structPatHint(sp)
		if h == nil {
			continue
		}
		for fi, f := range si.Fields {
			name := f.Name
			if name == "" {
				name = strconv.Itoa(fi)
			}
			if name == fieldIdx[i] {
				fb.inferTypeParamFromAST(f.Type, h, gset, sub)
			}
		}
	}
	for _, g := range td.Generics {
		if sub[g] == nil {
			return nil
		}
		gargs = append(gargs, sub[g])
	}
	return fb.l.instantiateTypeDef(td, gargs)
}

// stdVariantStructPat rewrites a brace pattern on an Option / Result variant
// (`None::<u8> { .. }`, `Some { 0: v }`) as the tuple-variant pattern it
// means (`None`, `Some(v)`); nil for other patterns or scrutinee types.
func stdVariantStructPat(x *syntax.StructPat, t *Type) syntax.Pat {
	if t == nil || (t.Kind != TyOption && t.Kind != TyResult) || x.Path == nil || len(x.Path.Segments) == 0 {
		return nil
	}
	last := x.Path.Segments[len(x.Path.Segments)-1]
	path := &syntax.Path{Pos: x.Path.Pos, Segments: []syntax.PathSegment{{Name: last.Name, Pos: last.Pos}}}
	switch last.Name {
	case "None":
		return &syntax.PathPat{Path: path}
	case "Some", "Ok", "Err":
		var inner syntax.Pat = &syntax.WildPat{}
		for _, f := range x.Fields {
			if f.Name == "0" && f.Pat != nil {
				inner = f.Pat
			}
		}
		return &syntax.TupleStructPat{Path: path, Elems: []syntax.Pat{inner}}
	}
	return nil
}

// scanClosureArgWithBound runs scan over the body of closure argument ae
// (possibly `&mut |..| ..`) with its parameters syntactically typed from the
// callee parameter type ptAst: a generic `F` (or `&mut F`) bounded by an Fn
// trait in fn's generics.
func (fb *fnBuilder) scanClosureArgWithBound(ae syntax.Expr, ptAst syntax.Type, fn *interp.FnDef, sub map[string]*Type, selfTy *Type, scan func(syntax.Expr) *Type) *Type {
	e := unwrapParens(ae)
	if r, ok := e.(*syntax.RefExpr); ok {
		e = unwrapParens(r.X)
	}
	cl, ok := e.(*syntax.ClosureExpr)
	if !ok {
		return nil
	}
	for {
		rt, isRef := ptAst.(*syntax.RefType)
		if !isRef {
			break
		}
		ptAst = rt.Elem
	}
	pt, ok := ptAst.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 {
		return nil
	}
	unbound := map[string]bool{}
	for _, gp := range fn.Item.Sig.Generics.Params {
		if gp.Kind == syntax.TypeParam && sub[gp.Name] == nil {
			unbound[gp.Name] = true
		}
	}
	ft := fb.fnBoundHint(fn, pt.Path.Segments[0].Name, unbound, sub, selfTy)
	fb.closureArgScan++
	defer func() { fb.closureArgScan-- }()
	if ft == nil || ft.Kind != TyFnPtr || len(ft.Elems) != len(cl.Params) {
		return nil
	}
	saved := fb.synBinds
	binds := make(map[string]*Type, len(saved)+len(cl.Params))
	for k, v := range saved {
		binds[k] = v
	}
	for i, p := range cl.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok && ft.Elems[i] != nil {
			binds[ip.Name] = ft.Elems[i]
		}
	}
	fb.synBinds = binds
	defer func() { fb.synBinds = saved }()
	return scan(cl.Body)
}

// syntacticExprType returns the type of e when it is evident without lowering:
// casts, suffixed literals, locals in scope, references to them, and
// `Some(..)` / `Box::new(..)` around such expressions.
func (fb *fnBuilder) syntacticExprType(e syntax.Expr) *Type {
	switch x := unwrapParens(e).(type) {
	case *syntax.CastExpr:
		if !containsInfer(x.Type) {
			return fb.l.resolveType(x.Type, fb.mod, fb.selfTy, fb.tyArgs)
		}
	case *syntax.TryExpr:
		// `Key::try_from_utf8(s)?`: the Ok (or Some) payload.
		if inner := fb.syntacticExprType(x.X); inner != nil {
			switch inner.Kind {
			case TyResult:
				return inner.Ok
			case TyOption:
				return inner.Elem
			}
		}
	case *syntax.LitExpr:
		if x.Suffix != "" {
			if t := primTypeByName(x.Suffix); t != nil {
				return t
			}
		}
		// Literals whose type no later use can change.
		switch x.Kind {
		case syntax.LitStr:
			return StrTy
		case syntax.LitChar:
			return CharTy
		case syntax.LitBool:
			return BoolTy
		case syntax.LitByte:
			return U8Ty
		}
	case *syntax.PathExpr:
		if len(x.Path.Segments) == 1 && x.Path.QSelf == nil {
			if t := fb.synBinds[x.Path.Segments[0].Name]; t != nil {
				return t
			}
			if rp, found := fb.lookupVarPlace(x.Path.Segments[0].Name); found && rp.Type != nil && rp.Type.Kind != TyUnit {
				return rp.Type
			}
		}
		if t := fb.syntacticVariantType(x.Path); t != nil {
			return t
		}
		// `StateID::ZERO`: an inherent associated const of a non-generic type.
		if segs := x.Path.Segments; len(segs) >= 2 && x.Path.QSelf == nil && segs[len(segs)-2].Args == nil {
			tp := &syntax.Path{Global: x.Path.Global, Segments: segs[:len(segs)-1]}
			if td, ok := fb.l.cp.ResolveType(tp, fb.mod).(*interp.TypeDef); ok && len(td.Generics) == 0 && (td.Kind == interp.TDStruct || td.Kind == interp.TDEnum) {
				for _, im := range td.Impls {
					if im.Trait != nil {
						continue
					}
					if ci := im.Consts[segs[len(segs)-1].Name]; ci != nil && ci.Type != nil {
						return fb.l.resolveType(ci.Type, im.Mod, fb.l.instantiateTypeDef(td, nil), nil)
					}
				}
			}
		}
		// `MAX_SAFE_MILLIS_DURATION`: a const or static item's declared type.
		if cd, ok := fb.l.cp.ResolveValue(x.Path, fb.mod).(*interp.ConstDef); ok && cd.Type != nil {
			return fb.l.resolveType(cd.Type, cd.Mod, nil, nil)
		}
		return nil
	case *syntax.CallExpr:
		pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || pe.Path.QSelf != nil {
			return nil
		}
		segs := pe.Path.Segments
		if len(segs) == 2 && segs[0].Name == "String" && (segs[1].Name == "from" || segs[1].Name == "new") && len(x.Args) <= 1 {
			return StringTy
		}
		if len(x.Args) == 1 && (len(segs) == 1 && segs[0].Name == "Some" || len(segs) == 2 && segs[0].Name == "Box" && segs[1].Name == "new") {
			inner := fb.syntacticExprType(x.Args[0])
			if inner == nil {
				return nil
			}
			if segs[0].Name == "Some" {
				return &Type{Kind: TyOption, Elem: inner}
			}
			return &Type{Kind: TyBox, Elem: inner}
		}
		if t := fb.syntacticVariantType(pe.Path); t != nil {
			return t
		}
		// A non-generic tuple struct's constructor (`S(1, x)`).
		if td, ok := fb.l.cp.ResolveValue(pe.Path, fb.mod).(*interp.TypeDef); ok && td.Kind == interp.TDStruct && len(td.Generics) == 0 {
			return fb.l.instantiateTypeDef(td, nil)
		}
		// A non-generic free fn with a written return type.
		if len(segs) == 1 {
			if _, local := fb.lookupVarPlace(segs[0].Name); local {
				return nil
			}
		}
		if ent := fb.l.cp.ResolveValue(pe.Path, fb.mod); ent != nil {
			if fd, ok := ent.(*interp.FnDef); ok && fd.Item != nil && fd.Impl == nil && fd.Item.Sig.Ret != nil &&
				len(fd.Item.Sig.Generics.Params) == 0 && !containsInfer(fd.Item.Sig.Ret) && !astMentionsSelf(fd.Item.Sig.Ret) {
				return fb.l.resolveType(fd.Item.Sig.Ret, fd.Mod, nil, nil)
			}
		}
		// `Key::try_from_utf8(..)` on a non-generic type: Self is that type.
		if len(segs) >= 2 && segs[len(segs)-2].Args == nil {
			tp := &syntax.Path{Global: pe.Path.Global, Segments: segs[:len(segs)-1]}
			if td, ok := fb.l.cp.ResolveType(tp, fb.mod).(*interp.TypeDef); ok && len(td.Generics) == 0 && (td.Kind == interp.TDStruct || td.Kind == interp.TDEnum) {
				st := fb.l.instantiateTypeDef(td, nil)
				if fd, fself, _ := fb.l.lookupMethodIn(st, segs[len(segs)-1].Name, fb.mod); fd != nil && fd.Item != nil && fd.Item.Sig.Ret != nil &&
					fd.Impl != nil && fd.Impl.Trait == nil && len(fd.Item.Sig.Generics.Params) == 0 && !containsInfer(fd.Item.Sig.Ret) {
					return fb.l.resolveType(fd.Item.Sig.Ret, fd.Mod, fself, nil)
				}
			}
		}
	case *syntax.UnaryExpr:
		// `-1i64`: a negated suffixed literal.
		if x.Op == "-" {
			if t := fb.syntacticExprType(x.X); t != nil && t.IsNumeric() {
				return t
			}
		}
		// `remap[*next]` with `next: &mut StateID` (aho-corasick).
		if x.Op == "*" {
			if inner := fb.syntacticExprType(x.X); inner != nil && (inner.Kind == TyRef || inner.Kind == TyBox) {
				return inner.Elem
			}
		}
	case *syntax.RefExpr:
		// `&mut input` with `input: &str` (a method argument binding a fn
		// item's generics, winnow's `f.parse_next(&mut input)`). The inner
		// types here are sized values (a `str` local is already `&str`).
		if x.Raw {
			return nil
		}
		if inner := fb.syntacticExprType(x.X); inner != nil {
			return &Type{Kind: TyRef, Elem: inner, Mut: x.Mut}
		}
	case *syntax.IndexExpr:
		// `self.bitset[i]` with `bitset: Vec<usize>` (regex-automata Visited).
		if _, isRange := unwrapParens(x.Index).(*syntax.RangeExpr); isRange {
			return nil
		}
		if it := fb.syntacticExprType(x.Index); it != nil && !it.IsInt() {
			return nil
		}
		bt := fb.syntacticExprType(x.X)
		for bt != nil && (bt.Kind == TyRef || bt.Kind == TyBox) {
			bt = bt.Elem
		}
		if bt != nil && (bt.Kind == TyVec || bt.Kind == TySlice || bt.Kind == TyArray) {
			return bt.Elem
		}
	case *syntax.BlockExpr:
		// `|l| { Some((l, x?)) }`: a block that is only its tail expression.
		if len(x.Stmts) == 1 {
			if es, ok := x.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
				return fb.syntacticExprType(es.Expr)
			}
		}
	case *syntax.StructExpr:
		if x.Path != nil && x.Path.QSelf == nil {
			if td, ok := fb.l.cp.ResolveType(x.Path, fb.mod).(*interp.TypeDef); ok && td.Kind == interp.TDStruct && len(td.Generics) == 0 {
				return fb.l.instantiateTypeDef(td, nil)
			}
		}
	case *syntax.FieldExpr:
		// `props.total` with props a local of a known struct type (through
		// references / boxes).
		bt := fb.syntacticExprType(x.X)
		for bt != nil && (bt.Kind == TyRef || bt.Kind == TyBox) {
			bt = bt.Elem
		}
		if bt != nil && bt.Kind == TyStruct {
			if st := fb.l.structMap[bt.Name]; st != nil {
				for _, f := range st.Fields {
					if f.Name == x.Name {
						return f.Type
					}
				}
			}
		}
	case *syntax.TupleExpr:
		if len(x.Elems) == 0 {
			return UnitTy
		}
		elems := make([]*Type, len(x.Elems))
		for i, el := range x.Elems {
			if elems[i] = fb.syntacticExprType(el); elems[i] == nil {
				return nil
			}
		}
		return &Type{Kind: TyTuple, Elems: elems}
	case *syntax.MethodCallExpr:
		// `p.clone()` with `p: &Vec<Key>`: the clone is a Vec<Key>.
		if (x.Method == "clone" || x.Method == "to_owned") && len(x.Args) == 0 {
			if rt := fb.syntacticExprType(x.Recv); rt != nil {
				for rt.Kind == TyRef && rt.Elem != nil && rt.Elem.Kind != TyStr && rt.Elem.Kind != TySlice {
					rt = rt.Elem
				}
				if rt.Kind != TyRef {
					return rt
				}
			}
		}
	}
	return nil
}

// declareUninit binds the names of `let PAT;` (optionally `let PAT: T;`) as
// declared but uninitialized locals: idents directly, and the idents of
// tuple patterns (`let (mut a, mut b);`, later destructuring-assigned).
// Unannotated names take the type hinted by later statements.
func (fb *fnBuilder) declareUninit(pat syntax.Pat, annTy *Type, rest []syntax.Stmt, blockWant *Type) {
	switch p := pat.(type) {
	case *syntax.ParenPat:
		fb.declareUninit(p.Elem, annTy, rest, blockWant)
	case *syntax.TuplePat:
		for i, el := range p.Elems {
			var et *Type
			if annTy != nil && annTy.Kind == TyTuple && i < len(annTy.Elems) {
				et = annTy.Elems[i]
			}
			fb.declareUninit(el, et, rest, blockWant)
		}
	case *syntax.IdentPat:
		if p.Sub != nil || p.ByRef {
			return
		}
		inferred := false
		if annTy == nil && len(rest) > 0 {
			annTy = fb.inferLetHintFromStmts(p.Name, rest, blockWant)
			inferred = annTy != nil
		}
		var id LocalID
		if inferred {
			// Like an unhinted late-init local (typed at its first assignment), a
			// hinted one is not scope-dropped: without drop flags it may be
			// uninitialized or moved-from on some exit paths.
			id = fb.newLocal(p.Name, nil, p.Mut)
			fb.bindNameMarked(p.Name, p.Mark, id)
			fb.fn.Locals[id].Type = annTy
		} else {
			id = fb.newLocal(p.Name, annTy, p.Mut)
			fb.bindNameMarked(p.Name, p.Mark, id)
		}
		// Declared but uninitialized: the first assignment must not drop a prior value.
		if fb.movedLocals == nil {
			fb.movedLocals = map[LocalID]bool{}
		}
		fb.movedLocals[id] = true
		if ty := fb.fn.Locals[id].Type; ty == nil || ty.Kind == TyUnit || isDefaultGenericTy(ty) || fb.l.needsDrop(ty) {
			fb.setFlag(fb.flagFor(id, true), true)
		}
	}
}

// syntacticVariantType returns the enum type a path to a variant of a
// non-generic enum (`E::A`, the callee of `E::B(..)`) names, or nil.
func (fb *fnBuilder) syntacticVariantType(p *syntax.Path) *Type {
	if p == nil || p.QSelf != nil || len(p.Segments) < 2 {
		return nil
	}
	tp := &syntax.Path{Global: p.Global, Segments: p.Segments[:len(p.Segments)-1]}
	if ent := fb.l.cp.ResolveType(tp, fb.mod); ent != nil {
		if td, ok := ent.(*interp.TypeDef); ok && td.Kind == interp.TDEnum && len(td.Generics) == 0 {
			if _, isVariant := td.VariantIdx[p.Segments[len(p.Segments)-1].Name]; isVariant {
				return fb.l.instantiateTypeDef(td, nil)
			}
		}
	}
	return nil
}

// usedAsByteVec reports whether a later statement calls, on the local name,
// a method that exists for Vec<u8> but not Vec<i32> (io::Write and its
// extension traits such as byteorder's WriteBytesExt): an untyped empty Vec
// receiving such calls can only be a Vec<u8>.
func (fb *fnBuilder) usedAsByteVec(name string, rest []syntax.Stmt) bool {
	byteVec := &Type{Kind: TyVec, Elem: U8Ty}
	ioWrite := map[string]bool{"write": true, "write_all": true, "write_fmt": true, "flush": true}
	found := false
	var walk func(v reflect.Value)
	seen := map[uintptr]bool{}
	walk = func(v reflect.Value) {
		if found || !v.IsValid() {
			return
		}
		switch v.Kind() {
		case reflect.Interface, reflect.Pointer:
			if v.IsNil() {
				return
			}
			if v.Kind() == reflect.Pointer {
				// The AST shares nodes (resolved macro and use data), so
				// walk each pointer once.
				if seen[v.Pointer()] {
					return
				}
				seen[v.Pointer()] = true
			}
			switch m := v.Interface().(type) {
			case *syntax.MacroStmt:
				if m.Mac != nil {
					e, ss := fb.l.cp.ExpandStmtMacro(m.Mac, fb.mod)
					if e != nil {
						walk(reflect.ValueOf(e))
					}
					for _, s := range ss {
						walk(reflect.ValueOf(s))
					}
				}
				return
			case *syntax.MacroExpr:
				if m.Mac != nil {
					if e := fb.l.cp.ExpandExprMacro(m.Mac, fb.mod); e != nil {
						walk(reflect.ValueOf(e))
					}
				}
				return
			}
			// `&mut w as &mut dyn Write` (or `Box<dyn Write>`): only Vec<u8>
			// implements Write.
			if ce, ok := v.Interface().(*syntax.CastExpr); ok && isNameRef(ce.X, name) && castsToDynWrite(ce.Type) {
				found = true
				return
			}
			if mc, ok := v.Interface().(*syntax.MethodCallExpr); ok {
				if isNameRef(mc.Recv, name) && !isNameExpr(mc.Recv, name) && ioWrite[mc.Method] {
					// `write!(&mut w, ..)`: `(&mut w).write_fmt(..)`.
					found = true
					return
				}
				if pe, ok := unwrapParens(mc.Recv).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name {
					if ioWrite[mc.Method] {
						found = true
						return
					}
					// A blanket extension trait over io::Read/Write (byteorder's
					// WriteBytesExt): a Vec implements Write only as Vec<u8>.
					if fn, _, _ := fb.l.lookupMethod(byteVec, mc.Method); fn != nil && implBoundedByIo(fn.Impl) {
						found = true
						return
					}
				}
			}
			walk(v.Elem())
		case reflect.Struct:
			// Only the AST itself: checker annotations (`Inferred`) and
			// other packages' values hold no statements of this block.
			if v.Type().PkgPath() != syntaxPkgPath {
				return
			}
			for i := 0; i < v.NumField(); i++ {
				if v.Type().Field(i).IsExported() {
					walk(v.Field(i))
				}
			}
		case reflect.Slice:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		}
	}
	for _, s := range rest {
		walk(reflect.ValueOf(s))
	}
	return found
}

// isNameExpr reports e (in parens) is the single-segment path name.
func isNameExpr(e syntax.Expr, name string) bool {
	pe, ok := unwrapParens(e).(*syntax.PathExpr)
	return ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name
}

// isNameRef reports e is name or a borrow of it (`&mut name`, `&name`).
func isNameRef(e syntax.Expr, name string) bool {
	if re, ok := unwrapParens(e).(*syntax.RefExpr); ok {
		return isNameRef(re.X, name)
	}
	return isNameExpr(e, name)
}

// castsToDynWrite reports a cast target `&mut dyn Write` / `&mut dyn io::Write`.
func castsToDynWrite(t syntax.Type) bool {
	if rt, ok := t.(*syntax.RefType); ok {
		t = rt.Elem
	}
	if pt, ok := t.(*syntax.ParenType); ok {
		t = pt.Elem
	}
	dt, ok := t.(*syntax.DynTraitType)
	if !ok {
		return false
	}
	for _, b := range dt.Bounds {
		if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Write" {
			return !(len(b.Trait.Segments) >= 2 && b.Trait.Segments[len(b.Trait.Segments)-2].Name == "fmt")
		}
	}
	return false
}

// implBoundedByIo reports whether im is a blanket impl whose type parameter
// is bounded by io::Read / io::Write / io::BufRead (an extension trait like
// byteorder's ReadBytesExt / WriteBytesExt).
func implBoundedByIo(im *interp.Impl) bool {
	if im == nil || im.Item == nil {
		return false
	}
	isIo := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait != nil && len(b.Trait.Segments) > 0 {
				switch b.Trait.Segments[len(b.Trait.Segments)-1].Name {
				case "Write", "Read", "BufRead":
					return true
				}
			}
		}
		return false
	}
	for _, gp := range im.Item.Generics.Params {
		if isIo(gp.Bounds) {
			return true
		}
	}
	for _, wp := range im.Item.Generics.Where {
		if isIo(wp.Bounds) {
			return true
		}
	}
	return false
}

var syntaxPkgPath = reflect.TypeOf(syntax.Pos{}).PkgPath()

// sameNamedSubs binds each of names to the enclosing fn's type argument of
// the same name, or returns nil unless every name is bound that way.
func sameNamedSubs(names []string, tyArgs map[string]*Type) map[string]*Type {
	if len(names) == 0 || tyArgs == nil {
		return nil
	}
	sub := make(map[string]*Type, len(names))
	for _, n := range names {
		t := tyArgs[n]
		if t == nil {
			return nil
		}
		sub[n] = t
	}
	return sub
}

// dropDiscardedCall drops the owned result op of a value expression e
// whose value a statement discards (`v.drain(1..2);`, `let _ = f();`,
// `let _ = Foo;`, `let _ = Bar { x };`): rustc drops such temporaries at
// the end of the statement. Place expressions (locals, statics) are not
// temporaries and keep their value.
func (fb *fnBuilder) dropDiscardedCall(e syntax.Expr, op Operand) {
	switch x := unwrapParens(e).(type) {
	case *syntax.CallExpr, *syntax.MethodCallExpr, *syntax.StructExpr, *syntax.TupleExpr, *syntax.ArrayExpr, *syntax.ArrayRepeatExpr:
	case *syntax.PathExpr:
		switch d := fb.l.cp.ResolveValue(x.Path, fb.mod).(type) {
		case *interp.TypeDef, *interp.VariantDef:
		case *interp.ConstDef:
			if d.Static {
				return
			}
		default:
			return
		}
	default:
		return
	}
	if op.Kind != OpCopy || len(op.Place.Projs) != 0 || fb.termSet(fb.cur) {
		return
	}
	id := op.Place.Local
	if int(id) < len(fb.fn.Locals) && fb.fn.Locals[id].Name == "" && !fb.movedLocals[id] && fb.l.needsDrop(fb.fn.Locals[id].Type) {
		fb.emitDropLocal(id)
	}
}

// dropStmtGuards unlocks the lock guards a statement created as unnamed
// temporaries (`m.lock().unwrap().push(x);`): rustc drops them at the end of
// the statement. Guard drops are idempotent (the mutex pointer is cleared),
// so guards already dropped on some path are safe to drop again.
func (fb *fnBuilder) dropStmtGuards(firstTemp int) {
	fb.dropTempGuardsExcept(firstTemp, Operand{})
}

// lowerTail lowers a block's or closure's value expression, then releases
// the lock guards its temporaries hold (`m.lock().unwrap().len()`), keeping
// the value itself when it is a guard (or a Result / Option of one). The
// value moves out of the place it names (`|stream| stream.inner`), which then
// does not drop at scope end.
func (fb *fnBuilder) lowerTail(e syntax.Expr, want *Type) Operand {
	first := len(fb.fn.Locals)
	v := fb.lowerExpr(e, want)
	fb.markMoved(v)
	fb.dropTempGuardsExcept(first, v)
	return v
}

func (fb *fnBuilder) dropTempGuardsExcept(firstTemp int, keep Operand) {
	if fb.termSet(fb.cur) {
		return
	}
	keepID := -1
	if keep.Kind == OpCopy {
		keepID = int(keep.Place.Local)
	}
	// Temporaries drop in reverse order of creation.
	for id := len(fb.fn.Locals) - 1; id >= firstTemp; id-- {
		loc := fb.fn.Locals[id]
		if id == keepID || loc.Name != "" || loc.Type == nil || fb.movedLocals[LocalID(id)] {
			continue
		}
		if isGuardTy(loc.Type) || (loc.Type.Kind == TyResult && isGuardTy(loc.Type.Ok)) || (loc.Type.Kind == TyOption && isGuardTy(loc.Type.Elem)) || fb.constTemps[LocalID(id)] {
			fb.emitDropLocal(LocalID(id))
			// Nested statement ends (a loop and its statement) drop it once.
			delete(fb.constTemps, LocalID(id))
		}
	}
}

// dropGuardTemps releases the lock / RefCell guards still held by unnamed
// temporaries from local first on, before control leaves the statement that
// created them (`return`, `break`, `?`, the end of a branchy condition). A
// guard release clears the guard, so releasing one already released (or never
// taken on this path) is a no-op.
func (fb *fnBuilder) dropGuardTemps(first int) {
	if fb.termSet(fb.cur) {
		return
	}
	for id := len(fb.fn.Locals) - 1; id >= first; id-- {
		loc := fb.fn.Locals[id]
		if loc.Name != "" || loc.Type == nil || fb.movedLocals[LocalID(id)] {
			continue
		}
		if isGuardTy(loc.Type) || (loc.Type.Kind == TyResult && isGuardTy(loc.Type.Ok)) || (loc.Type.Kind == TyOption && isGuardTy(loc.Type.Elem)) {
			fb.emitDropLocal(LocalID(id))
		}
	}
}

func isGuardTy(t *Type) bool {
	return t != nil && (t.Kind == TyMutexGuard || t.Kind == TyRwGuard || t.Kind == TyRef && t.Guard)
}

// isSelfTypeAST reports whether t is the bare type `Self`.
func isSelfTypeAST(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	return ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self"
}

// isBoxSelfAST reports whether t is `Box<Self>`.
func isBoxSelfAST(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return false
	}
	seg := pt.Path.Segments[len(pt.Path.Segments)-1]
	return seg.Name == "Box" && seg.Args != nil && len(seg.Args.Args) == 1 && seg.Args.Args[0].Type != nil && isSelfTypeAST(seg.Args.Args[0].Type)
}

// untypedCtorDef returns the generic type an expression `Type::f(..)` calls
// an associated fn of when the type is written without arguments, else nil.
func (fb *fnBuilder) untypedCtorDef(e syntax.Expr) *interp.TypeDef {
	ce, ok := unwrapParens(e).(*syntax.CallExpr)
	if !ok {
		return nil
	}
	pe, ok := unwrapParens(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) < 2 {
		return nil
	}
	segs := pe.Path.Segments
	if segs[len(segs)-2].Args != nil {
		return nil
	}
	ent := fb.l.cp.ResolveType(&syntax.Path{Global: pe.Path.Global, Segments: segs[:len(segs)-1]}, fb.mod)
	if td, ok := ent.(*interp.TypeDef); ok && len(td.Generics) > 0 {
		return td
	}
	return nil
}

// recvFromMethodRet returns the instance of td on which a `self` method named
// method returns a value of type expected: the impl's parameters are inferred
// from the method's return type, then substituted into its self type. nil
// when no impl of td declares the method or some self parameter stays open.
func (fb *fnBuilder) recvFromMethodRet(td *interp.TypeDef, method string, expected *Type) *Type {
	for _, im := range td.Impls {
		fd, ok := im.Fns[method]
		if !ok || fd.Item == nil || fd.Item.Sig.SelfParam == nil || fd.Item.Sig.Ret == nil || im.Item == nil || im.SelfAST == nil {
			continue
		}
		gset := map[string]bool{}
		for _, gp := range im.Item.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				gset[gp.Name] = true
			}
		}
		if len(gset) == 0 {
			continue
		}
		inferred := map[string]*Type{}
		fb.inferTypeParamFromAST(fd.Item.Sig.Ret, expected, gset, inferred)
		if mentionsUnboundParam(im.SelfAST, gset, inferred) {
			continue
		}
		if t := fb.l.resolveType(im.SelfAST, im.Mod, nil, inferred); t != nil && (t.Kind == TyStruct || t.Kind == TyEnum) {
			return t
		}
	}
	return nil
}

// recvFromMethodArgs returns the instance of td whose `self` method named
// method accepts args: the impl's parameters are inferred from the arguments'
// syntactic types against the method's parameter types, then substituted into
// its self type (which also fixes defaulted params such as LiteMap's store).
func (fb *fnBuilder) recvFromMethodArgs(td *interp.TypeDef, method string, args []syntax.Expr) *Type {
	for _, im := range td.Impls {
		fd, ok := im.Fns[method]
		if !ok || fd.Item == nil || fd.Item.Sig.SelfParam == nil || im.Item == nil || im.SelfAST == nil {
			continue
		}
		gset := map[string]bool{}
		for _, gp := range im.Item.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				gset[gp.Name] = true
			}
		}
		if len(gset) == 0 {
			continue
		}
		inferred := map[string]*Type{}
		params := fd.Item.Sig.Params
		for i, a := range args {
			if i >= len(params) {
				break
			}
			if st := fb.syntacticExprType(a); st != nil {
				fb.inferTypeParamFromAST(params[i].Type, st, gset, inferred)
			}
		}
		if mentionsUnboundParam(im.SelfAST, gset, inferred) {
			// An unsuffixed literal argument with nothing else pinning the
			// parameter takes the literal's default type (`w.add(1)` -> i32).
			for i, a := range args {
				if i >= len(params) {
					break
				}
				if lit, ok := unwrapParens(a).(*syntax.LitExpr); ok && lit.Suffix == "" {
					switch lit.Kind {
					case syntax.LitInt:
						fb.inferTypeParamFromAST(params[i].Type, I32Ty, gset, inferred)
					case syntax.LitFloat:
						fb.inferTypeParamFromAST(params[i].Type, F64Ty, gset, inferred)
					}
				}
			}
		}
		if mentionsUnboundParam(im.SelfAST, gset, inferred) {
			continue
		}
		if t := fb.l.resolveType(im.SelfAST, im.Mod, nil, inferred); t != nil && (t.Kind == TyStruct || t.Kind == TyEnum) {
			return t
		}
	}
	return nil
}

// recvFromInto returns the instance of td that `.into()` converts into
// expected: expected itself when it is an instance of td, else the source type
// of an `impl From<Src> for Expected` whose Src is an instance of td.
func (fb *fnBuilder) recvFromInto(td *interp.TypeDef, expected *Type) *Type {
	if expected == nil {
		return nil
	}
	defOf := func(t *Type) *interp.TypeDef {
		switch t.Kind {
		case TyStruct:
			return fb.l.structDefs[t.Name]
		case TyEnum:
			return fb.l.enumDefs[t.Name]
		}
		return nil
	}
	ed := defOf(expected)
	if ed == nil {
		return nil
	}
	if ed == td {
		return expected
	}
	for _, im := range ed.Impls {
		if im.Trait == nil || im.Trait.Name != "From" || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 || im.SelfAST == nil {
			continue
		}
		ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
		if ga == nil || len(ga.Args) != 1 || ga.Args[0].Type == nil {
			continue
		}
		gset := map[string]bool{}
		if im.Item != nil {
			for _, gp := range im.Item.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					gset[gp.Name] = true
				}
			}
		}
		inferred := map[string]*Type{}
		fb.inferTypeParamFromAST(im.SelfAST, expected, gset, inferred)
		if mentionsUnboundParam(ga.Args[0].Type, gset, inferred) {
			continue
		}
		if t := fb.l.resolveType(ga.Args[0].Type, im.Mod, nil, inferred); t != nil && defOf(t) == td {
			return t
		}
	}
	return nil
}

// scanWithLetBinds runs scan with the names an `if let PAT = EXPR` condition
// binds typed, when EXPR's type shows syntactically (see scanWithPatBinds).
func (fb *fnBuilder) scanWithLetBinds(cond syntax.Expr, scan func() *Type) *Type {
	le, ok := cond.(*syntax.LetExpr)
	if !ok {
		return scan()
	}
	return fb.scanWithPatBinds(le.Pat, fb.syntacticExprType(le.X), scan)
}

// scanWithPatBinds runs scan with the names pat binds out of a value of type
// ty (`Ok(Some(t))` over `Result<Option<Value>, E>` binds t: Value) recorded in
// fb.synBinds, then restores the previous bindings. ty nil binds nothing.
func (fb *fnBuilder) scanWithPatBinds(pat syntax.Pat, ty *Type, scan func() *Type) *Type {
	if ty == nil {
		return scan()
	}
	binds := map[string]*Type{}
	patBindTypes(pat, ty, binds)
	if len(binds) == 0 {
		return scan()
	}
	if fb.synBinds == nil {
		fb.synBinds = map[string]*Type{}
	}
	saved := map[string]*Type{}
	for n, t := range binds {
		if prev, had := fb.synBinds[n]; had {
			saved[n] = prev
		}
		fb.synBinds[n] = t
	}
	defer func() {
		for n := range binds {
			if prev, had := saved[n]; had {
				fb.synBinds[n] = prev
			} else {
				delete(fb.synBinds, n)
			}
		}
	}()
	return scan()
}

// patBindTypes records in out the type of each by-value identifier pat binds
// when matched against a value of type ty, through Ok / Err / Some and tuples.
func patBindTypes(pat syntax.Pat, ty *Type, out map[string]*Type) {
	if ty == nil {
		return
	}
	switch p := pat.(type) {
	case *syntax.ParenPat:
		patBindTypes(p.Elem, ty, out)
	case *syntax.IdentPat:
		if !p.ByRef && p.Sub == nil {
			out[p.Name] = ty
		}
	case *syntax.TuplePat:
		if ty.Kind == TyTuple && len(ty.Elems) == len(p.Elems) {
			for i, el := range p.Elems {
				patBindTypes(el, ty.Elems[i], out)
			}
		}
	case *syntax.TupleStructPat:
		if p.Path == nil || len(p.Path.Segments) == 0 || len(p.Elems) != 1 {
			return
		}
		switch p.Path.Segments[len(p.Path.Segments)-1].Name {
		case "Ok":
			if ty.Kind == TyResult {
				patBindTypes(p.Elems[0], ty.Ok, out)
			}
		case "Err":
			if ty.Kind == TyResult {
				patBindTypes(p.Elems[0], ty.Err, out)
			}
		case "Some":
			if ty.Kind == TyOption {
				patBindTypes(p.Elems[0], ty.Elem, out)
			}
		}
	}
}

// stripDerefOfRef peels `*&x` / `*(&mut x)` down to x (the same place).
func stripDerefOfRef(e syntax.Expr) syntax.Expr {
	for {
		u, ok := unwrapParens(e).(*syntax.UnaryExpr)
		if !ok || u.Op != "*" {
			return e
		}
		r, ok := unwrapParens(u.X).(*syntax.RefExpr)
		if !ok || r.Raw {
			return e
		}
		e = r.X
	}
}

// genericCtorClosure returns `|a0, ..| P(a0, ..)` when init is a path P naming
// a tuple variant or tuple struct of a generic type (`Some`, `Ok`,
// `Wrapper`), else nil.
func (fb *fnBuilder) genericCtorClosure(init syntax.Expr) *syntax.ClosureExpr {
	pe, ok := unwrapParens(init).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil {
		return nil
	}
	if len(pe.Path.Segments) == 1 {
		if _, isLocal := fb.lookupLocalMarked(pe.Path.Segments[0].Name, pe.Path.Segments[0].Mark); isLocal {
			return nil
		}
	}
	n := 0
	switch d := fb.l.cp.ResolveValue(pe.Path, fb.mod).(type) {
	case *interp.VariantDef:
		if d.Kind != syntax.TupleFields || len(d.Def.Generics) == 0 {
			return nil
		}
		n = len(d.Fields)
	case *interp.TypeDef:
		if d.Kind != interp.TDStruct || len(d.Generics) == 0 || d.SKind != syntax.TupleFields {
			return nil
		}
		n = len(d.Fields)
	default:
		return nil
	}
	if n == 0 {
		return nil
	}
	pos := pe.Pos
	cl := &syntax.ClosureExpr{ExprBase: syntax.ExprBase{Pos: pos}}
	call := &syntax.CallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Fn: pe}
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("__ctor_a%d", i)
		cl.Params = append(cl.Params, syntax.ClosureParam{Pat: &syntax.IdentPat{Name: name, Pos: pos}})
		call.Args = append(call.Args, &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: pos}, Path: &syntax.Path{Pos: pos, Segments: []syntax.PathSegment{{Name: name, Pos: pos}}}})
	}
	cl.Body = call
	return cl
}

// slicePatHasRest reports whether a slice pattern has a `..` element.
func slicePatHasRest(sp *syntax.SlicePat) bool {
	for _, ep := range sp.Elems {
		if _, ok := ep.(*syntax.RestPat); ok {
			return true
		}
		if ip, ok := ep.(*syntax.IdentPat); ok {
			if _, ok2 := ip.Sub.(*syntax.RestPat); ok2 {
				return true
			}
		}
	}
	return false
}

// isCollectInit reports whether e is `.collect()` (turbofish or not),
// optionally behind `?`.
func isCollectInit(e syntax.Expr) bool {
	e = unwrapParens(e)
	if te, ok := e.(*syntax.TryExpr); ok {
		e = unwrapParens(te.X)
	}
	mc, ok := e.(*syntax.MethodCallExpr)
	return ok && mc.Method == "collect" && len(mc.Args) == 0
}

// bindsThroughRef reports whether e is a `match &x { .. }` / `if let P =
// &x { .. }`: its arms' bindings are references (default binding mode).
func bindsThroughRef(e syntax.Expr) bool {
	switch x := unwrapParens(e).(type) {
	case *syntax.MatchExpr:
		_, ok := unwrapParens(x.X).(*syntax.RefExpr)
		return ok
	case *syntax.IfExpr:
		if le, ok := x.Cond.(*syntax.LetExpr); ok {
			_, isRef := unwrapParens(le.X).(*syntax.RefExpr)
			return isRef
		}
	}
	return false
}

// isPtrCastInit reports whether e yields a pointer whose pointee only later
// uses fix: `NonNull::dangling()`, `ptr::null()`, `p.cast()`, or an if /
// block whose results all are.
func isPtrCastInit(e syntax.Expr) bool {
	switch x := unwrapParens(e).(type) {
	case *syntax.MethodCallExpr:
		return x.Method == "cast" && x.Turbo == nil && len(x.Args) == 0
	case *syntax.CallExpr:
		pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 || len(x.Args) != 0 {
			return false
		}
		last := pe.Path.Segments[len(pe.Path.Segments)-1]
		return last.Args == nil && (last.Name == "dangling" || last.Name == "null" || last.Name == "null_mut")
	case *syntax.IfExpr:
		if x.Else == nil || x.Then == nil || len(x.Then.Stmts) == 0 {
			return false
		}
		es, ok := x.Then.Stmts[len(x.Then.Stmts)-1].(*syntax.ExprStmt)
		return ok && !es.Semi && isPtrCastInit(es.Expr) && isPtrCastInit(x.Else)
	case *syntax.BlockExpr:
		if len(x.Stmts) == 0 {
			return false
		}
		es, ok := x.Stmts[len(x.Stmts)-1].(*syntax.ExprStmt)
		return ok && !es.Semi && isPtrCastInit(es.Expr)
	}
	return false
}
