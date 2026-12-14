package interp

import (
	"math/big"
	"slices"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Static typing for the checker. Expressions get a type when it can be
// determined locally (literals, annotations, signatures, fields, ...);
// everything else is nil (unknown). A mismatch is reported only when both
// sides are known and no coercion rustc performs could reconcile them, so
// valid programs are never rejected for lack of inference.

// Untyped numeric literal types: `{integer}` fits any integer type and
// `{float}` any float type.
var (
	litIntDef   = &TypeDef{Name: "{integer}", Path: "{integer}", Kind: TDPrim}
	litFloatDef = &TypeDef{Name: "{float}", Path: "{float}", Kind: TDPrim}
	neverTy     = &Ty{K: TyNever}
	// Opaque types the checker only tells apart from everything else.
	closureDef = &TypeDef{Name: "closure", Path: "closure", Kind: TDPrim}
	fnItemDef  = &TypeDef{Name: "fn item", Path: "fn item", Kind: TDPrim}
	futureDef  = &TypeDef{Name: "future", Path: "future", Kind: TDPrim}
)

func isNever(t *Ty) bool { return t != nil && t.K == TyNever }

func isUnitTy(t *Ty) bool { return t.known() && t.Def == tupleDef && len(t.Args) == 0 }

func isIntDef(d *TypeDef) bool {
	return d == litIntDef || d.Kind == TDPrim && d.IntK != IUnk
}

func isFloatDef(d *TypeDef) bool {
	return d == litFloatDef || d.Kind == TDPrim && d.FloatK != 0
}

// scalarTy reports whether t is a known integer, float, bool or char type.
func scalarTy(t *Ty) bool {
	if !t.known() {
		return false
	}
	d := t.Def
	return isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef
}

// nonTupleShape reports whether t is a known type a tuple pattern can never
// match: String, Vec, Option, Result, arrays and slices, and the user
// crate's structs, enums and unions (references are left to match
// ergonomics).
func nonTupleShape(t *Ty, main *Crate) bool {
	if !t.known() {
		return false
	}
	switch d := t.Def; {
	case d == stringDef || d == vecDef || d == optionDef || d == resultDef || d == arrayDef || d == sliceDef:
		return true
	case d.Mod != nil && d.Mod.Crate == main:
		return d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion
	}
	return false
}

// quiet runs f, ignoring any failure: typing is best effort.
func (ck *checker) quiet(f func()) {
	defer func() { recover() }()
	f()
}

// env maps the generic parameters in scope to unbound parameters.
func (ck *checker) env() map[string]*Ty {
	env := make(map[string]*Ty, len(ck.generics))
	for _, g := range ck.generics {
		// A generic parameter in scope is a type parameter, not unknown:
		// TyParam is not known(), so checks still leave it alone.
		env[g] = &Ty{K: TyParam, Name: g}
	}
	return env
}

// resolve resolves a written type in the current scope (nil if unknown).
func (ck *checker) resolve(t syntax.Type) (r *Ty) {
	if t == nil || hasProjection(t, func(n string) bool { return n == "Self" || ck.isGeneric(n) }) {
		return nil
	}
	if _, ok := t.(*syntax.InferType); ok {
		return nil
	}
	ck.quiet(func() { r = ck.in.resolveTyIn(t, ck.mod, ck.env(), ck.selfTy) })
	return r
}

// holeProjections is t with each associated-type projection replaced by an
// inference hole `_` (t itself when it has none). Lowering's inference uses
// it so the rest of a signature type still links: winnow's digit1 result
// `Result<<Input as Stream>::Slice, Error>` keeps Error.
func holeProjections(t syntax.Type, isParam func(string) bool) syntax.Type {
	if t == nil || !hasProjection(t, isParam) {
		return t
	}
	hole := func(x syntax.Type) syntax.Type { return holeProjections(x, isParam) }
	switch x := t.(type) {
	case *syntax.PathType:
		p := x.Path
		if p == nil || p.QSelf != nil || len(p.Segments) > 1 && isParam(p.Segments[0].Name) {
			return &syntax.InferType{}
		}
		np := *p
		np.Segments = append([]syntax.PathSegment(nil), p.Segments...)
		for i := range np.Segments {
			a := np.Segments[i].Args
			if a == nil {
				continue
			}
			if a.Paren {
				return &syntax.InferType{}
			}
			na := *a
			na.Args = append([]syntax.GenericArg(nil), a.Args...)
			for j := range na.Args {
				if na.Args[j].Type != nil {
					if na.Args[j].AssocName != "" && hasProjection(na.Args[j].Type, isParam) {
						return &syntax.InferType{}
					}
					na.Args[j].Type = hole(na.Args[j].Type)
				}
			}
			np.Segments[i].Args = &na
		}
		nt := *x
		nt.Path = &np
		return &nt
	case *syntax.RefType:
		n := *x
		n.Elem = hole(x.Elem)
		return &n
	case *syntax.PtrType:
		n := *x
		n.Elem = hole(x.Elem)
		return &n
	case *syntax.SliceType:
		n := *x
		n.Elem = hole(x.Elem)
		return &n
	case *syntax.ArrayType:
		n := *x
		n.Elem = hole(x.Elem)
		return &n
	case *syntax.ParenType:
		n := *x
		n.Elem = hole(x.Elem)
		return &n
	case *syntax.TupleType:
		n := *x
		n.Elems = make([]syntax.Type, len(x.Elems))
		for i, e := range x.Elems {
			n.Elems[i] = hole(e)
		}
		return &n
	case *syntax.ImplTraitType:
		// `impl Parser<Input, <Input as Stream>::Slice, Error>`: the
		// bounds' trait paths, holed like a path type's.
		n := *x
		n.Bounds = make([]syntax.Bound, len(x.Bounds))
		for i, b := range x.Bounds {
			n.Bounds[i] = b
			if b.Trait == nil {
				continue
			}
			h, ok := hole(&syntax.PathType{Path: b.Trait}).(*syntax.PathType)
			if !ok {
				return &syntax.InferType{}
			}
			n.Bounds[i].Trait = h.Path
		}
		return &n
	}
	return &syntax.InferType{}
}

// hasProjection reports whether t names an associated type (`T::Item`,
// `Self::Output`, `<X as Tr>::Out`); the runtime resolves those per value,
// so the checker leaves them unknown.
func hasProjection(t syntax.Type, isParam func(string) bool) bool {
	var walk func(t syntax.Type) bool
	walkArgs := func(a *syntax.GenericArgs) bool {
		if a == nil {
			return false
		}
		for _, g := range a.Args {
			if walk(g.Type) {
				return true
			}
		}
		for _, x := range a.Inputs {
			if walk(x) {
				return true
			}
		}
		return walk(a.Output)
	}
	walkPath := func(p *syntax.Path) bool {
		if p == nil {
			return false
		}
		if p.QSelf != nil || len(p.Segments) > 1 && isParam(p.Segments[0].Name) {
			return true
		}
		for i := range p.Segments {
			if walkArgs(p.Segments[i].Args) {
				return true
			}
		}
		return false
	}
	walk = func(t syntax.Type) bool {
		switch t := t.(type) {
		case *syntax.PathType:
			return walkPath(t.Path)
		case *syntax.RefType:
			return walk(t.Elem)
		case *syntax.PtrType:
			return walk(t.Elem)
		case *syntax.SliceType:
			return walk(t.Elem)
		case *syntax.ArrayType:
			return walk(t.Elem)
		case *syntax.ParenType:
			return walk(t.Elem)
		case *syntax.TupleType:
			for _, e := range t.Elems {
				if walk(e) {
					return true
				}
			}
		case *syntax.FnPtrType:
			for _, e := range t.Params {
				if walk(e) {
					return true
				}
			}
			return walk(t.Ret)
		case *syntax.MacroType:
			return true
		}
		return false
	}
	return walk(t)
}

// cut runs f, a part of an expression that may not be evaluated (a
// branch, loop body, closure, ...): divergence inside it does not make the
// enclosing statement diverge. Moves made in f of locals declared before
// it count as "maybe moved" once the enclosing statement ends (rustc
// rejects a later use), unless f unconditionally diverges; sibling
// branches do not see each other's moves.
func (ck *checker) cut(f func()) []moveAt {
	saved := ck.div
	ck.div = false
	ck.flow.cond++
	if ck.flow.moved == nil {
		f()
		ck.flow.cond--
		ck.div = saved
		return nil
	}
	mark := len(ck.vars)
	before := make(map[int]syntax.Pos, len(ck.flow.moved))
	for k, v := range ck.flow.moved {
		before[k] = v
	}
	// The branch gets its own move lists: statements inside it commit
	// theirs, and must not commit the enclosing statement's or a sibling
	// branch's.
	outerPending, outerBranch := ck.flow.pending, ck.flow.branchMoves
	// Partial moves are tracked in straight-line code only: a branch may
	// report a use, but leaves the record as it was.
	beforeParts := make(map[int][]partMove, len(ck.flow.partMoved))
	for k, v := range ck.flow.partMoved {
		beforeParts[k] = v
	}
	ck.flow.pending, ck.flow.branchMoves = nil, nil
	f()
	ck.flow.cond--
	diverged := ck.div
	var moves []moveAt
	if !diverged {
		for k, v := range ck.flow.moved {
			if _, old := before[k]; !old && k < mark {
				moves = append(moves, moveAt{k, v})
			}
		}
		for _, m := range append(ck.flow.pending, ck.flow.branchMoves...) {
			if m.idx < mark {
				moves = append(moves, m)
			}
		}
	}
	ck.flow.pending = outerPending
	ck.flow.branchMoves = append(outerBranch, moves...)
	ck.flow.moved = before
	ck.flow.partMoved = beforeParts
	ck.div = saved
	return moves
}

// branchInits runs f as a branch (see cut) and returns the locals declared
// as `let x;` before it that f assigns (all = f diverges: it initializes
// everything vacuously). Their initialization does not outlive the branch:
// the caller marks a local initialized only when every branch of an
// if/else or match assigns it (rustc E0381 otherwise). maybe holds the
// locals f may assign, hidden from sibling branches too; the caller marks
// them maybe-assigned (E0384 on a later assignment) when the branch can
// reach the join (see setMaybe).
func (ck *checker) branchInits(f func()) (moves []moveAt, inits, maybe map[int]bool, all bool) {
	var unset, fresh []int
	for i := range ck.vars {
		if ck.vars[i].lateInit && ck.vars[i].uninit {
			unset = append(unset, i)
		}
		if ck.vars[i].lateInit && !ck.vars[i].maybeInit {
			fresh = append(fresh, i)
		}
	}
	movedBefore := make([]int, 0, len(ck.flow.moved))
	for k := range ck.flow.moved {
		movedBefore = append(movedBefore, k)
	}
	var reinit []int
	moves = ck.cut(func() {
		f()
		all = ck.div
		// Moved locals the branch assigns again (`t = task.t;`).
		for _, k := range movedBefore {
			if _, still := ck.flow.moved[k]; !still {
				reinit = append(reinit, k)
			}
		}
	})
	inits = map[int]bool{}
	for _, k := range reinit {
		inits[-k-1] = true // a reinitialized moved local (see applyInits)
	}
	for _, i := range unset {
		if i < len(ck.vars) && !ck.vars[i].uninit && !ck.vars[i].uninitReported {
			inits[i] = true
			ck.vars[i].uninit = true
		}
	}
	maybe = map[int]bool{}
	for _, i := range fresh {
		if i < len(ck.vars) && ck.vars[i].maybeInit {
			maybe[i] = true
			ck.vars[i].maybeInit = false
		}
	}
	return moves, inits, maybe, all
}

// setMaybe marks the locals of sets maybe-assigned.
func (ck *checker) setMaybe(sets ...map[int]bool) {
	for _, s := range sets {
		for i := range s {
			if i < len(ck.vars) {
				ck.vars[i].maybeInit = true
			}
		}
	}
}

// branchJoin accumulates the locals every branch so far initializes.
type branchJoin struct {
	set  map[int]bool
	seen bool // a non-diverging branch has been joined
}

func (j *branchJoin) add(inits map[int]bool, all bool) {
	if all {
		return // a diverging branch constrains nothing
	}
	if !j.seen {
		j.set, j.seen = inits, true
		return
	}
	for i := range j.set {
		if !inits[i] {
			delete(j.set, i)
		}
	}
}

// apply marks the locals initialized on every path; with only diverging
// branches, the code after is unreachable and nothing is judged.
func (ck *checker) applyInits(j *branchJoin, all []map[int]bool) {
	if !j.seen {
		for _, m := range all {
			for i := range m {
				if i >= 0 {
					ck.vars[i].uninit = false
				}
			}
		}
		return
	}
	for i := range j.set {
		if i < 0 {
			// moved before the branches, assigned again in each one
			delete(ck.flow.moved, -i-1)
			continue
		}
		ck.vars[i].uninit = false
	}
}

// loopMoves reports E0382 for moves of locals declared outside a loop
// body that survive one iteration: the next iteration uses the moved
// value (rustc: "value moved here, in previous iteration of loop").
func (ck *checker) loopMoves(moves []moveAt) {
	for _, m := range moves {
		if ck.flow.loopReported[m.pos] {
			continue // an enclosing loop sees the same move
		}
		if ck.flow.loopReported == nil {
			ck.flow.loopReported = map[syntax.Pos]bool{}
		}
		ck.flow.loopReported[m.pos] = true
		ck.errorf(m.pos, "E0382", "use of moved value: `%s`", ck.vars[m.idx].name)
	}
}

// moveAt is a move of the local at vars[idx].
type moveAt struct {
	idx int
	pos syntax.Pos
}

// varIdx returns the index in vars of the local a single-segment path
// names, or -1.
func (ck *checker) varIdx(e syntax.Expr) int {
	pe, ok := e.(*syntax.PathExpr)
	if !ok || pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 1 {
		return -1
	}
	s := pe.Path.Segments[0]
	top := len(ck.vars)
	if ck.initScope > 0 && ck.initScope < top {
		top = ck.initScope
	}
	for i := top - 1; i >= 0; i-- {
		if ck.vars[i].name == s.Name {
			if ck.vars[i].mark == s.Mark {
				return i
			}
			if s.Mark == 0 {
				return -1
			}
		}
	}
	if s.Mark != 0 && !ck.moduleMacroMark(s.Mark) {
		for m := ck.in.g.markParent[s.Mark]; ; m = ck.in.g.markParent[m] {
			for i := len(ck.vars) - 1; i >= 0; i-- {
				if ck.vars[i].name == s.Name && ck.vars[i].mark == m {
					return i
				}
			}
			if m == 0 {
				break
			}
		}
	}
	return -1
}

// noteMove records that e, evaluated by value, moves a local of a type
// that is certainly not Copy. Moves in conditionally evaluated code become
// "maybe moved" (see cut) and take no part in borrow-conflict checks.
func (ck *checker) noteMove(e syntax.Expr) {
	// `{x}` (or `unsafe { x }`) used by value moves x. Only a block of one
	// tail statement is looked through: it declares nothing that could
	// shadow the outer local.
	for {
		b, ok := e.(*syntax.BlockExpr)
		if !ok || b.Async || b.Const || b.Try || len(b.Stmts) != 1 {
			break
		}
		es, ok := b.Stmts[0].(*syntax.ExprStmt)
		if !ok || es.Semi {
			break
		}
		e = es.Expr
	}
	if ck.flow.partial {
		return // a destructuring let moves only the fields it binds
	}
	if pe, ok := e.(*syntax.PathExpr); ok && ck.varIdx(pe) < 0 && ck.movesTy(ck.exprTys[e]) {
		if cd := ck.staticItem(pe.Path); cd != nil {
			ck.errorf(e.ExprPos(), "E0507", "cannot move out of static item `%s`", cd.Name)
			return
		}
	}
	ck.moveOutOfBorrow(e)
	ck.checkStaticCopyUse(e)
	if ck.flow.moved == nil {
		return
	}
	if i := ck.varIdx(e); i >= 0 && (ck.movesTy(ck.vars[i].ty) || ck.isGuardVar(i) && isMutRefTy(ck.vars[i].ty)) {
		if g := ck.guardVars; i >= g[0] && i < g[1] || i == ck.guardScrut-1 && ck.flow.closure > 0 {
			// A match guard sees the arm's bindings and the scrutinee by
			// reference only.
			ck.errorf(e.ExprPos(), "E0507", "cannot move out of `%s` in pattern guard", ck.vars[i].name)
			return
		}
		if !ck.movesTy(ck.vars[i].ty) {
			return
		}
		ck.closureUnique(i, false)
		ck.noteClosureMove(i, e.ExprPos())
		if ck.condAllowsMoveConflict(i) {
			ck.access(i, nil, accMove, e.ExprPos())
		}
		ck.flow.pending = append(ck.flow.pending, moveAt{i, e.ExprPos()})
	} else {
		ck.notePartMove(e)
		ck.noteClosurePartMove(e)
	}
}

// commitMoves makes the moves noted so far in the current statement take
// effect at once, for operands evaluated left to right (tuple, array and
// struct-literal elements, call arguments, the operands of a by-value
// operator): a later operand using a moved local is E0382, as in rustc
// (`(x, x)`, `f(s, s.len())`).
func (ck *checker) commitMoves() {
	if ck.flow.moved == nil {
		return
	}
	for _, m := range append(ck.flow.pending, ck.flow.branchMoves...) {
		if _, ok := ck.flow.moved[m.idx]; !ok && m.idx < len(ck.vars) {
			ck.flow.moved[m.idx] = m.pos
		}
	}
	ck.flow.pending = ck.flow.pending[:0]
	ck.flow.branchMoves = ck.flow.branchMoves[:0]
	ck.commitParts()
}

// moveOutOfBorrow reports E0507 when e, evaluated by value, moves a value
// that is certainly not Copy out of a place behind a reference: `*r`,
// `r.field` (also through `self`), `v[i]` of a Vec or slice.
func (ck *checker) moveOutOfBorrow(e syntax.Expr) {
	if (ck.flow.moved == nil && ck.constCtx == "") || ck.flow.partial {
		return
	}
	et := ck.exprTys[e]
	for {
		p, ok := e.(*syntax.ParenExpr)
		if !ok {
			break
		}
		e = p.X
		et = ck.exprTys[e]
	}
	if b, ok := e.(*syntax.BlockExpr); ok && !b.Const && !b.Async && b.Label == "" {
		// `{ *r }` moves its tail out.
		if n := len(b.Stmts); n > 0 {
			if es, ok := b.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi {
				ck.moveOutOfBorrow(es.Expr)
			}
		}
		return
	}
	if ix, ok := e.(*syntax.IndexExpr); ok {
		if ck.movesTy(et) || ck.dynSized(et, 0) {
			ck.indexMove(ix)
		}
		return
	}
	if !ck.movesTy(et) {
		if ck.constCtx != "" && ck.dynSized(et, 0) && ck.behindRef(e) {
			ck.errorf(startPos(e), "E0507", "cannot move out of a shared reference")
		}
		return
	}
	if ck.unsizedValue(e) {
		return
	}
	if ck.behindRef(e) {
		ck.errorf(startPos(e), "E0507", "cannot move out of `%s` which is behind a reference", exprText(e))
		return
	}
	if ck.flow.moved == nil {
		return
	}
	// A field of a value whose type implements Drop cannot be moved out.
	for x, ok := e.(*syntax.FieldExpr); ok; x, ok = unparenExpr(x.X).(*syntax.FieldExpr) {
		if xt := ck.exprTys[x.X]; xt.known() && ck.implementsDrop(xt.Def) {
			ck.errorf(startPos(e), "E0509", "cannot move out of type `%s`, which implements the `Drop` trait", diagTypeName(xt))
			return
		}
	}
}

// indexMove reports E0507 for the value of ix moved out by value: indexing
// a Vec or slice by an integer, a std map, or a user type through its
// Index impl yields a place behind a reference.
func (ck *checker) indexMove(ix *syntax.IndexExpr) {
	if ck.indexMoveArray(ix) {
		return
	}
	xt := stripRefs(ck.exprTys[ix.X])
	if !xt.known() {
		return
	}
	d := xt.Def
	switch {
	case d == vecDef || d == sliceDef:
		if it := ck.exprTys[ix.Index]; !it.known() || !isIntDef(it.Def) {
			return
		}
	case d.Kind == TDNative && (d.Name == "HashMap" || d.Name == "BTreeMap" || d.Name == "VecDeque"):
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum):
	default:
		return
	}
	ck.errorf(startPos(ix), "E0507", "cannot move out of index of `%s`", diagTypeName(xt))
}

// implementsDrop reports whether user type d has an `impl Drop`.
func (ck *checker) implementsDrop(d *TypeDef) bool {
	if d.Mod == nil || d.Mod.Crate != ck.in.g.main {
		return false
	}
	for _, im := range d.Impls {
		if im.Trait != nil && im.Trait.Name == "Drop" && im.Trait.Mod != nil && im.Trait.Mod.Crate == ck.in.g.std {
			return true
		}
	}
	return false
}

// dropDestructure reports E0509 when a `let` pattern binds, by value, a
// non-Copy field of a struct value whose type implements Drop.
func (ck *checker) dropDestructure(p syntax.Pat, t *Ty, init syntax.Expr) {
	if !t.known() || t.K != TyDef || t.Def.Kind != TDStruct || !ck.implementsDrop(t.Def) {
		return
	}
	d := t.Def
	moves := func(i int, sub syntax.Pat) bool {
		return i >= 0 && i < len(d.Fields) && ck.bindsByValue(sub) && ck.movesTy(ck.fieldTy(d, &d.Fields[i], t.Args))
	}
	report := func() {
		ck.errorf(startPos(init), "E0509", "cannot move out of type `%s`, which implements the `Drop` trait", diagTypeName(t))
	}
	switch p := p.(type) {
	case *syntax.StructPat:
		for _, f := range p.Fields {
			if i, ok := d.FieldIdx[f.Name]; ok && moves(i, f.Pat) {
				report()
				return
			}
		}
	case *syntax.TupleStructPat:
		for i, e := range p.Elems {
			if _, rest := e.(*syntax.RestPat); rest {
				return
			}
			if moves(i, e) {
				report()
				return
			}
		}
	}
}

// behindRef reports whether place e is certainly reached through a
// reference (or an Rc/Arc), so its value cannot be moved out.
func (ck *checker) behindRef(e syntax.Expr) bool {
	switch x := e.(type) {
	case *syntax.ParenExpr:
		return ck.behindRef(x.X)
	case *syntax.UnaryExpr:
		if x.Op != "*" {
			return false
		}
		xt := ck.exprTys[x.X]
		switch {
		case !xt.known():
			return false
		case xt.Def == refDef || xt.Def == ptrDef:
			return true
		case xt.Def == boxDef:
			return ck.behindRef(x.X)
		}
		_, _, overloaded := ck.derefTargetTy(xt)
		return overloaded
	case *syntax.FieldExpr:
		xt := ck.exprTys[x.X]
		switch {
		case !xt.known():
			return false
		case xt.Def == refDef:
			return true
		case xt.Def == boxDef || xt.Def == tupleDef:
			return ck.behindRef(x.X)
		case xt.Def.Kind == TDStruct:
			if _, hasDirect := xt.Def.FieldIdx[x.Name]; hasDirect {
				return ck.behindRef(x.X)
			}
		}
		_, _, overloaded := ck.derefTargetTy(xt)
		return overloaded
	}
	return false
}

// movesTy reports whether values of type t are certainly not Copy.
// bindsByValue reports whether pattern p binds part of the matched value
// by value (so matching moves it); `_`, `ref x` and literal parts do not.
func (ck *checker) bindsByValue(p syntax.Pat) bool {
	switch p := p.(type) {
	case *syntax.IdentPat:
		if !ck.in.identIsBinding(p, ck.frame()) {
			return false
		}
		return !p.ByRef || p.Sub != nil && ck.bindsByValue(p.Sub)
	case *syntax.TuplePat:
		for _, e := range p.Elems {
			if ck.bindsByValue(e) {
				return true
			}
		}
		return false
	case *syntax.TupleStructPat:
		for _, e := range p.Elems {
			if ck.bindsByValue(e) {
				return true
			}
		}
		return false
	case *syntax.StructPat:
		for _, f := range p.Fields {
			if ck.bindsByValue(f.Pat) {
				return true
			}
		}
		return false
	case *syntax.SlicePat:
		for _, e := range p.Elems {
			if ck.bindsByValue(e) {
				return true
			}
		}
		return false
	case *syntax.ParenPat:
		return ck.bindsByValue(p.Elem)
	case *syntax.WildPat, *syntax.RestPat, *syntax.LitPat, *syntax.RangePat, *syntax.PathPat, *syntax.RefPat:
		return false
	}
	return true
}

// closureUnique marks every closure being checked that local idx was
// declared outside of as not Copy: its body writes, mutably borrows or
// moves that local. A write or mutable borrow (mutates) also makes the
// closure FnMut, a move FnOnce. A write inside a `move` closure changes
// only that closure's own copy, so enclosing closures merely capture it.
func (ck *checker) closureUnique(idx int, mutates bool) {
	for k := len(ck.closureMarks) - 1; k >= 0; k-- {
		s := &ck.closureMarks[k]
		if idx >= s.mark {
			continue
		}
		s.unique = true
		if mutates {
			s.mutates = true
			if s.move {
				mutates = false
				continue
			}
		} else {
			s.moves = true
		}
	}
}

// setClosureKind records that closure e only implements kind (FnMut or
// FnOnce), as its body fixed.
func (ck *checker) setClosureKind(e *syntax.ClosureExpr, kind string) {
	if ck.closureKinds == nil {
		ck.closureKinds = map[*syntax.ClosureExpr]string{}
	}
	ck.closureKinds[e] = kind
}

// noteClosureMove records the move at pos of local idx as the first move
// of a captured local in every closure being checked that idx was
// declared outside of.
func (ck *checker) noteClosureMove(idx int, pos syntax.Pos) {
	for k := range ck.closureMarks {
		s := &ck.closureMarks[k]
		if idx < s.mark && s.moveAt.Line == 0 {
			s.moveAt, s.moveVar = pos, ck.vars[idx].name
		}
	}
}

func (ck *checker) movesTy(t *Ty) bool {
	if t != nil && t.K == TyParam {
		return !ck.paramMayBeCopy(t.Name)
	}
	if !t.known() {
		return false
	}
	if ck.movesTyExtra(t) {
		return true
	}
	d := t.Def
	switch {
	case d == stringDef || d == vecDef || d == boxDef || d == iterDef:
		return true // std iterators are not Copy
	case d == closureDef:
		return ck.uniqueClosures[t]
	case d == optionDef || d == resultDef || d == tupleDef || d == arrayDef:
		// Copy exactly when every component is (`&mut T` is never Copy).
		for _, a := range t.Args {
			if ck.movesTy(a) || isMutRefTy(a) {
				return true
			}
		}
		return false
	case d.Kind == TDNative:
		switch d.Name {
		case "HashMap", "HashSet", "BTreeMap", "BTreeSet", "VecDeque", "BinaryHeap",
			"RefCell", "Cell", "Rc", "Arc", "Mutex", "RwLock", "OnceCell",
			"LazyLock", "OnceLock", "UnsafeCell", "PhantomPinned",
			"PathBuf", "OsString", "CString", "File", "BufReader", "BufWriter",
			"Ref", "RefMut", "MutexGuard", "RwLockReadGuard", "RwLockWriteGuard",
			"AtomicBool", "AtomicIsize", "AtomicUsize",
			"AtomicI8", "AtomicI16", "AtomicI32", "AtomicI64",
			"AtomicU8", "AtomicU16", "AtomicU32", "AtomicU64", "AtomicPtr":
			return true
		case "ManuallyDrop": // Copy exactly when its content is
			return len(t.Args) == 1 && (ck.movesTy(t.Args[0]) || isMutRefTy(t.Args[0]))
		}
	case d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion:
		if d.Mod == nil || d.Mod.Crate == ck.in.g.std || d.Derives["Copy"] {
			return false
		}
		for _, im := range d.Impls {
			if im.Trait != nil && im.Trait.Name == "Copy" && ck.copyImplMatches(im, t) {
				return false
			}
		}
		for _, bi := range ck.in.g.blanketImpls {
			if bi.Trait != nil && bi.Trait.Name == "Copy" {
				return false
			}
		}
		return true
	}
	return false
}

// expect reports code when got certainly cannot coerce to want.
func (ck *checker) expect(pos syntax.Pos, got, want *Ty, code string) {
	if ck.mismatch(got, want) {
		ck.errorf(pos, code, "mismatched types: expected `%s`, found `%s`", want, got)
	} else if want != nil && want.K == TyDyn && !want.IsImpl && got.known() && got.K != TyNever {
		ck.errorf(pos, code, "mismatched types: expected `%s`, found `%s`", diagTypeName(want), diagTypeName(got))
	} else {
		ck.checkDynCoerce(pos, got, want)
	}
}

// arrayLen checks that an array length (of a type or a repeat expression)
// is a usize; each length is judged once, as types may be checked twice.
func (ck *checker) arrayLen(e syntax.Expr) {
	ck.arrayLenTyped(e, nil, false)
}

func (ck *checker) arrayLenTyped(e syntax.Expr, got *Ty, haveGot bool) {
	if e == nil || ck.lenSeen[e] {
		return
	}
	if ck.lenSeen == nil {
		ck.lenSeen = map[syntax.Expr]bool{}
	}
	ck.lenSeen[e] = true
	macro := false
	visitSyntax(e, func(n any) bool {
		if _, ok := n.(*syntax.MacroCall); ok {
			macro = true // the checker does not see every expansion
		}
		return !macro
	})
	if !ck.inTypeAlias && !ck.exprMentionsGeneric(e) {
		// rustc evaluates every array length, also one written by a macro,
		// except in type alias bodies, which it does not check.
		if p := ck.evalPanic(e, usizeTy); p != nil {
			pos := startPos(e)
			if p.Pos.Line != 0 {
				pos = panicSite(e, p.Pos)
			}
			ck.errorf(pos, "E0080", "evaluation of constant value failed: %s", p.Msg)
			return
		}
	}
	if macro {
		return
	}
	if !haveGot {
		ck.quiet(func() { got = ck.expr(e) })
	}
	ck.expect(startPos(e), got, usizeTy, "E0308")
}

// discriminants checks the explicit discriminants of an enum against its
// representation type (`#[repr(u8)]`, else isize), as rustc types them.
func (ck *checker) discriminants(it *syntax.EnumItem) {
	d, _ := ck.in.lookupName(ck.mod, it.Name, nsType).(*TypeDef)
	if d == nil || d.Item != syntax.Item(it) {
		return
	}
	k := d.ReprInt
	if k == IUnk {
		k = Isize
	}
	want := defTy(intDefs[k])
	for _, v := range it.Variants {
		if v.Discriminant == nil || !ck.in.cfgAttrs(v.Attrs) {
			continue
		}
		var got *Ty
		ck.inConst("constants", func() { got = ck.expr(v.Discriminant) })
		ck.expect(startPos(v.Discriminant), got, want, "E0308")
		if vd := d.Variants[d.VariantIdx[v.Name]]; vd.discPanic != nil && genuinePanic(vd.discPanic) {
			ck.errorf(panicSite(v.Discriminant, vd.discPanic.Pos), "E0080", "evaluation of constant value failed: %s", vd.discPanic.Msg)
		} else if len(ck.generics) == 0 {
			if p := ck.evalPanic(v.Discriminant, want); p != nil {
				pos := startPos(v.Discriminant)
				if p.Pos.Line != 0 {
					pos = panicSite(v.Discriminant, p.Pos)
				}
				ck.errorf(pos, "E0080", "evaluation of constant value failed: %s", p.Msg)
			}
		}
	}
}

// initExpr checks a const/static initializer against its declared type.
func (ck *checker) initExpr(e syntax.Expr, t syntax.Type) {
	if e == nil {
		return
	}
	ck.markValueBlock(e)
	got := ck.expr(e)
	ck.checkStaticClosureKind(t, e)
	ck.expect(startPos(e), got, ck.resolve(t), "E0308")
}

// mismatch reports whether a value of type got certainly cannot be used
// where want is expected (after rustc's coercions).
func (ck *checker) mismatch(got, want *Ty) bool {
	if !got.known() || !want.known() {
		return false
	}
	g, w := got.Def, want.Def
	switch {
	case g == litIntDef:
		return !isIntDef(w)
	case g == litFloatDef:
		return !isFloatDef(w)
	case w == litIntDef:
		return !isIntDef(g)
	case w == litFloatDef:
		return !isFloatDef(g)
	}
	switch {
	case ck.capturing[got] && got != want && (w == fnPtrDef || w == fnItemDef || w == closureDef),
		ck.capturing[want] && got != want && (g == fnPtrDef || g == fnItemDef || g == closureDef):
		// A closure that captures locals has its own type: it does not
		// coerce to a fn pointer or unify with another closure or fn item.
		return true
	case g == closureDef || g == fnItemDef:
		// Non-capturing closures and fn items coerce to fn pointers.
		return w != fnPtrDef && w != closureDef && w != fnItemDef
	case w == closureDef || w == fnItemDef:
		return g != fnPtrDef
	case g == futureDef || w == futureDef:
		return g != w
	case w == refDef:
		if g != refDef {
			return true
		}
		if want.Mut && !got.Mut {
			return true
		}
		return ck.derefMismatch(got.arg(0), want.arg(0))
	case g == refDef:
		return w != ptrDef
	case w == ptrDef || g == ptrDef:
		return g != w
	case w == fnPtrDef || g == fnPtrDef:
		return g != w
	case g != w:
		return true
	case g == arrayDef || g == sliceDef || g == vecDef || g == boxDef:
		if g == arrayDef && got.Len > 0 && want.Len > 0 && got.Len != want.Len {
			return true
		}
		return ck.argMismatch(got.arg(0), want.arg(0))
	case g == tupleDef:
		if len(got.Args) != len(want.Args) {
			return true
		}
	}
	n := min(len(got.Args), len(want.Args))
	for i := 0; i < n; i++ {
		if ck.argMismatch(got.Args[i], want.Args[i]) {
			return true
		}
	}
	return false
}

// refIntoOwnParam reports whether a value of type got, a reference, is
// expected as want, a type parameter of the current scope (a `let`
// annotation or the function's return type, never a callee's
// unsubstituted parameter): a rigid parameter is never a reference type
// (`fn f<T>(t: &T) -> T { t.clone() }` without `T: Clone`).
func (ck *checker) refIntoOwnParam(got, want *Ty) bool {
	return want != nil && want.K == TyParam && !strings.HasPrefix(want.Name, "impl ") && want.Name != "Self" &&
		ck.isGeneric(want.Name) && got.known() && got.Def == refDef
}

// argMismatch compares generic arguments; an array may unsize to a slice.
func (ck *checker) argMismatch(got, want *Ty) bool {
	if got.known() && want.known() && got.Def == arrayDef && want.Def == sliceDef {
		return ck.argMismatch(got.arg(0), want.arg(0))
	}
	return ck.mismatch(got, want)
}

// derefMismatch reports whether &g certainly cannot coerce to &w, following
// the deref chain rustc's deref coercion uses.
func (ck *checker) derefMismatch(g, w *Ty) bool {
	for range 8 {
		if !g.known() || !w.known() {
			return false
		}
		if g.Def == w.Def && (g.Def.Kind == TDStruct || g.Def.Kind == TDEnum || g.Def.Kind == TDUnion) {
			return false // unsizing coercion of a struct's last field
		}
		if !ck.mismatch(g, w) {
			return false
		}
		d := g.Def
		switch {
		case d == arrayDef && w.Def == sliceDef:
			return ck.mismatch(g.arg(0), w.arg(0))
		case d == refDef || d == boxDef:
			g = g.arg(0)
		case d == stringDef:
			g = defTy(strDef)
		case d == vecDef:
			g = defTy(sliceDef, g.arg(0))
		case d.Kind == TDNative:
			return false // smart pointers, guards, Cow, PathBuf, ...
		case d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion:
			// A user Deref impl continues the chain to a type we do not
			// follow; without one the chain ends here.
			if ck.hasDeref(d) {
				return false
			}
			return true
		default:
			return true
		}
	}
	return false
}

func (ck *checker) hasDeref(d *TypeDef) (ok bool) {
	if d.hasDerefImpl {
		return true
	}
	ok = true
	ck.quiet(func() { ok = ck.in.userTraitMethod(d, "Deref", "deref") != nil })
	if !ok {
		for _, im := range d.Impls {
			if im.Trait != nil && im.Trait.Name == "Deref" {
				return true
			}
			if im.Item != nil && im.Item.Trait != nil && len(im.Item.Trait.Segments) > 0 && im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1].Name == "Deref" {
				return true
			}
		}
		for _, bi := range ck.in.g.blanketImpls {
			if bi.Trait != nil && bi.Trait.Name == "Deref" {
				return true
			}
		}
	}
	return ok
}

// sliceCoerceElem returns the element type of a type that deref/unsizing-coerces
// behind `&` to `&[T]` (`[T; N]`, `[T]`, `Vec<T>`), or nil. An unknown element
// type (e.g. `&[]` -> `[_; 0]`) returns a non-nil unknown `*Ty{}`.
func sliceCoerceElem(t *Ty) *Ty {
	if !t.known() {
		return nil
	}
	if t.Def == arrayDef || t.Def == sliceDef || t.Def == vecDef {
		if el := t.arg(0); el != nil {
			return el
		}
		return &Ty{K: TyInfer}
	}
	return nil
}

// strictMismatch reports types neither of which coerces to the other
// (branches of an if or match).
func (ck *checker) strictMismatch(a, b *Ty) bool {
	if !ck.mismatch(a, b) || !ck.mismatch(b, a) {
		return false
	}
	if a.known() && b.known() && a.Def == refDef && b.Def == refDef {
		ae, be := sliceCoerceElem(a.arg(0)), sliceCoerceElem(b.arg(0))
		if ae != nil && be != nil && (!ae.known() || !be.known() || !ck.strictMismatch(ae, be)) {
			return false
		}
	}
	return true
}

// join is the type of an if/match whose branches have types a and b.
func join(a, b *Ty) *Ty {
	if isNever(a) {
		return b
	}
	if isNever(b) || a == nil {
		return a
	}
	if a.known() && b.known() && a.Def == fnItemDef && b.Def == fnItemDef {
		return defTy(fnPtrDef)
	}
	if a.known() && (a.Def == litIntDef || a.Def == litFloatDef) && b.known() {
		return b
	}
	return a
}

// ---------------------------------------------------------------------------
// Patterns

// patT binds the variables pattern p introduces for a value of type t
// (nil when unknown) and checks its paths.
func (ck *checker) patT(p syntax.Pat, t *Ty) {
	switch p := p.(type) {
	case *syntax.IdentPat:
		if !p.ByRef && !p.Mut && p.Sub == nil {
			if p.Mark == 0 && ck.isConstParam(p.Name) {
				ck.errorf(p.Pos, "E0158", "constant parameters cannot be referenced in patterns")
			}
			// An identifier pattern may name an item: when the name is
			// glob-ambiguous, rustc cannot tell (unless `mut`/`ref` make it
			// a fresh binding).
			ck.globAmbiguity(&syntax.Path{Pos: p.Pos, Segments: []syntax.PathSegment{{Pos: p.Pos, Name: p.Name, Mark: p.Mark}}}, nsValue)
			ck.shadowErr(p)
		}
		if p.ByRef && p.Mut && ck.immutScrut != "" && ck.in.identIsBinding(p, ck.frame()) {
			ck.errorf(p.Pos, "E0596", "cannot borrow `%s` as mutable, as `%s` is not declared as mutable", ck.immutScrut, ck.immutScrut)
		}
		if p.ByRef && p.Mut && ck.scrutVar > 0 && ck.scrutVar <= len(ck.vars) {
			ck.vars[ck.scrutVar-1].mutUsed = true
		}
		if ck.in.identIsBinding(p, ck.frame()) {
			bt := t
			if p.ByRef || p.Sub != nil {
				bt = nil
			}
			if !bt.known() {
				if it := ck.inferredLocals[p]; it != nil {
					bt = it // fixed by the inference pass (also by later uses)
				}
			}
			if p.ByRef && !bt.known() {
				r := defTy(refDef, t)
				r.Mut = p.Mut
				bt = r
			}
			ck.bindVar(p.Name, p.Mark, bt, !p.Mut || p.ByRef)
			if p.Mut && !p.ByRef && p.Mark == 0 && p.Pos.Line > 0 {
				ck.vars[len(ck.vars)-1].mutPos = p.Pos
			}
		}
		if p.Sub != nil {
			ck.patT(p.Sub, nil)
			if ck.in.identIsBinding(p, ck.frame()) {
				ck.atConflicts(p, t)
			}
		}
		if !ck.in.identIsBinding(p, ck.frame()) {
			var ent any
			ck.quiet(func() { ent = ck.in.identEntity(p, ck.frame()) })
			ck.patEntity(p.Pos, ent, t)
		}
	case *syntax.RefPat:
		var inner *Ty
		if t.known() && t.Def == refDef {
			inner = t.arg(0)
		} else if t.known() && t.K != TyNever && t.Def != ptrDef && p.Pos.Line > 0 {
			// `&` patterns match only references (after match ergonomics).
			ck.errorf(p.Pos, "E0308", "mismatched types: expected `%s`, found `&_`", diagTypeName(t))
		}
		saved, savedVar := ck.immutScrut, ck.scrutVar
		ck.immutScrut, ck.scrutVar = "", 0 // a `&mut` reached through the pattern may be borrowed mutably
		ck.patT(p.Elem, inner)
		ck.immutScrut, ck.scrutVar = saved, savedVar
	case *syntax.RangePat:
		for _, x := range []syntax.Expr{p.Lo, p.Hi} {
			if x != nil {
				if t.known() && isIntDef(t.Def) && t.Def != litIntDef && !t.Def.IntK.Signed() {
					if u, ok := unparenExpr(x).(*syntax.UnaryExpr); ok && u.Op == "-" {
						ck.errorf(u.Pos, "E0277", "the trait bound `%s: Neg` is not satisfied", diagTypeName(t))
					}
				}
				if pe, ok := unparenExpr(x).(*syntax.PathExpr); ok {
					if len(pe.Path.Segments) == 1 && !pe.Path.Global && pe.Path.QSelf == nil {
						seg := &pe.Path.Segments[0]
						if !ck.isConstParam(seg.Name) && ck.lookupVar(seg.Name, seg.Mark) != nil {
							ck.errorf(pe.Path.Pos, "E0080", "runtime values cannot be referenced in patterns")
							continue
						}
					}
					if cd := ck.staticItem(pe.Path); cd != nil {
						ck.errorf(pe.Path.Pos, "E0158", "statics cannot be referenced in patterns")
						continue
					}
					ck.checkRangePatEndpoint(pe)
				}
				ck.litPat(&syntax.LitPat{Lit: x}, t)
			}
		}
	case *syntax.BoxPat:
		ck.patT(p.Elem, nil)
	case *syntax.ParenPat:
		ck.patT(p.Elem, t)
	case *syntax.TuplePat:
		rest := false
		for _, e := range p.Elems {
			if _, ok := e.(*syntax.RestPat); ok {
				rest = true
			}
		}
		typed := !rest && t.known() && t.Def == tupleDef && len(t.Args) == len(p.Elems)
		switch {
		case !t.known() || p.Pos.Line == 0:
		case t.Def == tupleDef && !rest && len(t.Args) != len(p.Elems):
			ck.errorf(p.Pos, "E0308", "mismatched types: expected a tuple with %d %s, found one with %d %s", len(t.Args), plural1(len(t.Args), "element"), len(p.Elems), plural1(len(p.Elems), "element"))
		case (scalarTy(t) || nonTupleShape(t, ck.in.g.main)) && (!rest || len(p.Elems) == 1):
			// `(..)` alone is matched as `()`.
			found := "()"
			if !rest {
				found = "(" + strings.TrimSuffix(strings.Repeat("_, ", len(p.Elems)), ", ") + ")"
				if len(p.Elems) == 1 {
					found = "(_,)"
				}
			}
			ck.errorf(p.Pos, "E0308", "mismatched types: expected `%s`, found `%s`", diagTypeName(t), found)
		}
		for i, e := range p.Elems {
			if typed {
				ck.patT(e, t.Args[i])
			} else {
				ck.patT(e, nil)
			}
		}
	case *syntax.SlicePat:
		ck.checkSlicePatTy(p, t)
		// Elements of an array or slice matched directly have its element
		// type (a rest binding `r @ ..` is a subslice: left untyped).
		var elem *Ty
		if t.known() && (t.Def == arrayDef || t.Def == sliceDef) {
			elem = t.arg(0)
		}
		for _, e := range p.Elems {
			if ip, ok := e.(*syntax.IdentPat); ok && ip.Sub != nil {
				if _, r := ip.Sub.(*syntax.RestPat); r {
					if t.known() && t.Def == sliceDef && !ip.ByRef {
						ck.errorf(ip.Pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(t))
					}
					var restTy *Ty
					if ip.ByRef && t.known() && t.Def == sliceDef {
						restTy = defTy(sliceDef, t.arg(0))
					}
					ck.patT(e, restTy)
					continue
				}
			}
			ck.patT(e, elem)
		}
	case *syntax.TupleStructPat:
		ck.pathPrefixIfQualified(p.Path)
		ck.globAmbiguity(p.Path, nsValue)
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(p.Path, nsValue, ck.mod, nil) })
		ck.checkTraitPatExtra(p.Path, ent)
		if ck.patKindErr(p.Path, ent, true) || ck.ctorPrivacy(p.Path, ent, true) || ck.checkTupleStructPatPrivacy(p, ent) {
			ent = nil
		} else if _, ai := ent.(*assocItem); (ent == nil || ai) && ck.patAssocMissing(p.Path, false) {
			ent = nil
		}
		def, fields := ck.patEntity(p.Path.Pos, ent, t)
		rest := false
		for _, e := range p.Elems {
			if _, ok := e.(*syntax.RestPat); ok {
				rest = true
			}
		}
		// Sub-patterns are typed only for a value matched directly (not
		// through a reference, which changes the binding mode).
		typed := def != nil && t.known() && t.Def == def && !rest && len(fields) == len(p.Elems)
		for i, e := range p.Elems {
			if typed {
				ck.patT(e, ck.fieldTy(def, &fields[i], t.Args))
			} else {
				ck.patT(e, nil)
			}
		}
	case *syntax.StructPat:
		ck.pathPrefixIfQualified(p.Path)
		ck.globAmbiguity(p.Path, nsType)
		var ent any
		ck.quiet(func() {
			d, v, _ := ck.in.resolveStructPath(p.Path, ck.frame())
			if v != nil {
				ent = v
			} else if d != nil {
				ent = d
			}
		})
		if ent == nil {
			if p.Path != nil && len(p.Path.Segments) == 1 && !p.Path.Global && p.Path.QSelf == nil {
				name := p.Path.Segments[0].Name
				if name != "Self" && !ck.typeNameKnown(name) {
					var mdef *MacroDef
					ck.quiet(func() { mdef = ck.in.findMacro(p.Path, ck.mod) })
					if mdef != nil {
						ck.errorf(p.Path.Pos, "E0574", "cannot find struct, variant or union type `%s` in this scope", name)
					} else if (ck.hasRootMain() || ck.selfContainedFile()) && !ck.scopeHasUnresolvedGlob() {
						ck.errorf(p.Path.Pos, "E0422", "cannot find struct, variant or union type `%s` in this scope", name)
					}
				}
			} else {
				ck.patAssocMissing(p.Path, true)
			}
		}
		ck.checkStructPatPrivacy(p, ent)
		def, fields := ck.patEntity(p.Path.Pos, ent, t)
		typed := def != nil && t.known() && t.Def == def
		for _, f := range p.Fields {
			var ft *Ty
			if typed {
				for i := range fields {
					if fields[i].Name == f.Name {
						ft = ck.fieldTy(def, &fields[i], t.Args)
						break
					}
				}
			}
			ck.patT(f.Pat, ft)
			if d, ok := ent.(*TypeDef); ok && d.Kind == TDUnion && !wildOnly(f.Pat) {
				ck.unionAccess(patStart(f.Pat)) // matching reads the field
			}
		}
	case *syntax.PathPat:
		if p.Path != nil && !p.Path.Global && p.Path.QSelf == nil && len(p.Path.Segments) == 1 && p.Path.Segments[0].Name == "super" {
			cur := realModule(ck.mod)
			if cur != nil && cur.Parent == nil {
				ck.errorf(p.Path.Pos, "E0433", "too many leading `super` keywords within `%s`: this `super` would go above the crate root", crateRelPath(cur))
			} else {
				ck.errorf(p.Path.Pos, "E0532", "cannot find unit struct, unit variant or constant `super` in this scope")
			}
			break
		}
		ck.pathPrefixIfQualified(p.Path)
		ck.globAmbiguity(p.Path, nsValue)
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(p.Path, nsValue, ck.mod, nil) })
		ck.checkTraitPatExtra(p.Path, ent)
		if _, ai := ent.(*assocItem); (ent == nil || ai) && ck.patAssocMissing(p.Path, false) {
			break
		}
		if !ck.patKindErr(p.Path, ent, false) {
			ck.patEntity(p.Path.Pos, ent, t)
		}
	case *syntax.LitPat:
		ck.litPat(p, t)
	case *syntax.OrPat:
		// Every alternative binds the same names, at the same types.
		mark0 := len(ck.vars)
		first := map[string]*Ty{}
		for i, a := range p.Alts {
			if i == 0 {
				ck.patT(a, t)
				for _, v := range ck.vars[mark0:] {
					first[v.name] = v.ty
				}
				continue
			}
			mark := len(ck.vars)
			ck.patT(a, t)
			for _, v := range ck.vars[mark:] {
				want := first[v.name]
				if !want.known() || !v.ty.known() || !ck.mismatch(v.ty, want) {
					continue
				}
				visitSyntax(a, func(n any) bool {
					if ip, ok := n.(*syntax.IdentPat); ok && ip.Name == v.name && ip.Pos.Line > 0 {
						ck.errorf(ip.Pos, "E0308", "mismatched types: expected `%s`, found `%s`", diagTypeName(want), diagTypeName(v.ty))
						return false
					}
					return true
				})
			}
			ck.popVars(mark)
		}
	case *syntax.MacroPat:
		if ck.checkPatMacroExtra(p) {
			return
		}
		var q syntax.Pat
		ck.guard(func() { q = ck.in.expandPatMacro(p.Mac, ck.frame()) })
		if q != nil {
			ck.patT(q, t)
		}
	}
}

// patEntity checks that a pattern naming a variant or struct matches a
// scrutinee of type t (references stripped: match ergonomics), returning
// the matched ADT and the variant's or struct's fields.
func (ck *checker) patEntity(pos syntax.Pos, ent any, t *Ty) (*TypeDef, []FieldDef) {
	var d *TypeDef
	var fields []FieldDef
	switch e := ent.(type) {
	case *VariantDef:
		d, fields = e.Def, e.Fields
	case *TypeDef:
		if e.Kind != TDStruct {
			return nil, nil
		}
		d, fields = e, e.Fields
	case *ConstDef:
		ck.nonStructuralConst(pos, e)
		return nil, nil
	default:
		return nil, nil
	}
	if u := stripRefs(t); u.known() && u.Def != d {
		ck.errorf(pos, "E0308", "mismatched types: expected `%s`, found `%s`", diagTypeName(u), d.Name)
		return nil, nil
	}
	return d, fields
}

// litPat checks a literal pattern against a primitive or string scrutinee,
// or a structured one (an ADT, Box, Vec, tuple) no literal can match.
func (ck *checker) litPat(p *syntax.LitPat, t *Ty) {
	e := p.Lit
	if u, ok := e.(*syntax.UnaryExpr); ok && u.Op == "-" {
		e = u.X
	}
	lit, ok := e.(*syntax.LitExpr)
	if !ok {
		return
	}
	u, l := stripRefs(t), stripRefs(ck.litTy(lit))
	if !u.known() || !l.known() {
		return
	}
	// A string literal pattern has type `&str`: match ergonomics does not
	// peel further references (`"a"` against `&&str` is a mismatch).
	if lit.Kind == syntax.LitStr && u.Def == strDef {
		refs := 0
		for r := t; r.known() && r.Def == refDef; r = r.arg(0) {
			refs++
		}
		if refs > 1 {
			ck.errorf(lit.Pos, "E0308", "mismatched types: expected `%s`, found `&str`", diagTypeName(t))
			return
		}
	}
	d := u.Def
	structured := d == boxDef || d == vecDef || d == optionDef || d == resultDef || d == tupleDef || (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion) && d.Mod != nil && d.Mod.Crate == ck.in.g.main
	if structured {
		ck.errorf(lit.Pos, "E0308", "mismatched types: expected `%s`, found `%s`", diagTypeName(u), diagTypeName(l))
		return
	}
	if !(scalarTy(u) || d == strDef || d == stringDef) {
		return
	}
	if ck.strictMismatch(l, u) {
		ck.errorf(lit.Pos, "E0308", "mismatched types: expected `%s`, found `%s`", diagTypeName(u), diagTypeName(l))
	}
}

func (ck *checker) pathPrefixIfQualified(path *syntax.Path) {
	if path != nil && len(path.Segments) > 1 {
		ck.pathPrefix(path)
		ck.checkPathPrivacy(ck.mod, pathSegNames(path), pathSegPos(path), path.Global, -1, path.Pos)
	}
}

// ---------------------------------------------------------------------------
// Statements and blocks

// block checks a block and returns its type.
func (ck *checker) block(b *syntax.BlockExpr) *Ty {
	saved := ck.mod
	ck.guard(func() {
		if m := ck.in.blockModule(b, ck.frame()); m != nil {
			ck.mod = m
		}
	})
	savedRet := ck.retTy
	if b.Async || b.Try {
		ck.retTy = nil // `return`/`?` leave the block, not the function
	}
	mark := len(ck.vars)
	if ck.valueBlocks[b] && !b.Async && !b.Try && !b.Const && b.Label == "" && len(b.Stmts) > 0 {
		ck.escTail = b.Stmts
	}
	delete(ck.valueBlocks, b)
	savedUnreachable := ck.flow.unreachable
	if b.Unsafe {
		ck.unsafeCtx++
		ck.unsafeBlocks++
		ck.enterUnsafe(b)
	}
	t := ck.stmts(b.Stmts)
	if !b.Async && !b.Try && len(b.Stmts) > 0 {
		if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
			if b == ck.closureBody && ck.flow.moved != nil {
				ck.checkEscape(es.Expr)
			}
			ck.recordExprLoans(b, es.Expr, mark)
		}
	}
	if b.Unsafe {
		ck.unsafeCtx--
		ck.unsafeBlocks--
		ck.exitUnsafe()
	}
	ck.flow.unreachable = savedUnreachable
	if b == ck.flow.loopBodyBlock {
		ck.endLoopBodyEscapes(ck.flow.loopBodyMark, b, ck.flow.loopCond)
	}
	ck.popVars(mark)
	ck.mod = saved
	ck.retTy = savedRet
	if b.Async {
		return defTy(futureDef)
	}
	if b.Label != "" || b.Try {
		return nil
	}
	if ck.unitCtx[b] {
		return ck.unitValue(unitTailPos(b), t)
	}
	return t
}

// stmts checks a statement list and returns the type of the block it
// forms: its tail expression, else `!` when a statement diverges, else ().
func (ck *checker) stmts(stmts []syntax.Stmt) *Ty {
	diverges := false
	esc := ck.escTail != nil && len(stmts) > 0 && &ck.escTail[0] == &stmts[0]
	ck.escTail = nil
	reportedUnreachable := false
	var tail *Ty
	hasTail := false
	mark := len(ck.vars) // the block's own locals are declared from here
	ck.flow.frames = append(ck.flow.frames, stmtFrame{stmts: stmts, varMark: mark})
	defer func() { ck.flow.frames = ck.flow.frames[:len(ck.flow.frames)-1] }()
	// A call argument's temporaries live to the end of the enclosing
	// statement: a statement of the block ends them, the block's tail
	// does not.
	outerArg := ck.argDepth
	defer func() { ck.argDepth = outerArg }()
	for i, s := range stmts {
		ck.flow.frames[len(ck.flow.frames)-1].i = i
		ck.flow.frames[len(ck.flow.frames)-1].varMark = len(ck.vars)
		last := i == len(stmts)-1
		ck.argDepth = 0
		if es, ok := s.(*syntax.ExprStmt); ok && last && !es.Semi {
			ck.argDepth = outerArg
		}
		if diverges && !reportedUnreachable {
			reportedUnreachable = ck.unreachableLint(s, last)
		}
		saved := ck.div
		ck.div = false
		// Lint attributes on a statement (`#[deny(..)] loop { .. }`) apply
		// to the code inside it.
		stmtLints := len(ck.lintAttrs)
		if a := stmtAttrs(s); len(a) > 0 {
			ck.lintAttrs = append(ck.lintAttrs, a)
		}
		switch s := s.(type) {
		case *syntax.LetStmt:
			if !ck.in.cfgAttrs(s.Attrs) {
				break
			}
			savedWF := ck.wfSitePos
			if ck.wfSitePos.Line == 0 {
				ck.wfSitePos = typePos(s.Type)
			}
			ck.ty(s.Type)
			ck.wfSitePos = savedWF
			ck.noImplTrait(s.Type, "the type of variable bindings")
			ck.requireSizedValue(s.Type, s.Pos)
			ck.staticRefs(s.Type, true)
			want := ck.resolve(s.Type)
			if !want.known() {
				// `let p: *const T::Target = ..;` with an unresolved pointee is
				// still a raw pointer (rather than the init's reference type).
				if pt, ok := unparenType(s.Type).(*syntax.PtrType); ok {
					want = defTy(ptrDef, inferTy)
					want.Mut = pt.Mut
				}
			}
			var got *Ty
			if s.Init != nil {
				ck.checkUnconstrainedDefaultInit(s)
				wild := wildOnly(s.Pat)
				// `let _ = x;` neither moves nor uses x.
				_, bare := s.Init.(*syntax.PathExpr)
				ck.flow.placeOnly = wild && bare
				ck.noteIfCtx(s.Init, false)
				_, whole := s.Pat.(*syntax.IdentPat)
				ck.flow.scrutRead = bare && !whole
				ck.flow.scrutAt = ck.lastBindPos(s.Pat)
				parts := ck.scrutParts(s.Init, s.Pat)
				ck.flow.partsRead = parts >= 0 || isSlicePatOrRef(s.Pat)
				ck.markValueBlock(s.Init)
				savedNoCoerce, savedRetRaw := ck.closureNoCoerce, ck.closureRetRaw
				if _, isCl := unparenExpr(s.Init).(*syntax.ClosureExpr); isCl {
					ck.closureNoCoerce = s.Type == nil
					ck.closureRetRaw = syntaxTyHasRawPtr(s.Type)
				}
				if ck.bindsByValue(s.Pat) {
					if _, whole := s.Pat.(*syntax.IdentPat); whole {
						ck.checkMoveAccess(s.Init)
					}
				}
				got = ck.expr(s.Init)
				ck.closureNoCoerce, ck.closureRetRaw = savedNoCoerce, savedRetRaw
				ck.flow.partsRead = false
				ck.flow.scrutRead = false
				if parts >= 0 {
					ck.accessParts(parts, s.Pat)
				}
				ck.checkStaticBorrow(s.Type, s.Init)
				ck.checkLetStaticExtra(s.Type, s.Init)
				ck.letClosureEscape(s)
				ck.closureSiteKind(s.Type, s.Init)
				ck.checkBoxDynFnRet(s.Type, s.Init)
				if targetLt, ok := ck.boxDynLifetime(s.Type); ok {
					ck.checkBoxDynExpr(s.Init, targetLt)
				}
				ck.flow.placeOnly = false
				if ck.bindsByValue(s.Pat) {
					// A destructuring pattern moves only the fields it binds.
					ip, whole := s.Pat.(*syntax.IdentPat)
					ck.flow.partial = !whole
					ck.noteMove(s.Init)
					if whole && !ip.ByRef && (s.Type == nil || isInferType(s.Type)) {
						ck.noteMutRefMove(s.Init)
					}
					ck.flow.partial = false
				}
				if ix, ok := unparenExpr(s.Init).(*syntax.IndexExpr); ok && !whole && ck.flow.moved != nil && ck.partsPat(s.Pat, got, 0) {
					// `let (a, b) = v[0];` moves the non-Copy parts it binds by
					// value out of the indexed place.
					moves := false
					ck.walkParts(nil, s.Pat, got, func(_ []string, q *syntax.IdentPat, t *Ty) {
						moves = moves || !q.ByRef && ck.movesTy(t)
					})
					if moves {
						ck.indexMove(ix)
					}
				}
				if _, whole := s.Pat.(*syntax.IdentPat); !whole {
					ck.patPartMoves(s.Init, got, s.Pat)
					ck.checkClosureDestructMove(s.Pat, s.Init, got)
				}
				ck.expectValue(s.Init, got, want)
				ck.intoLet(s.Init, want)
				ck.collectLet(s.Init, want)
				ip, isIdent := s.Pat.(*syntax.IdentPat)
				u, isDeref := unparenExpr(s.Init).(*syntax.UnaryExpr)
				if isIdent && isDeref && u.Op == "*" && s.Type == nil && !ip.ByRef && ip.Sub == nil && got != nil && (got.K == TyDyn || got.known() && (got.Def == strDef || got.Def == sliceDef)) {
					ck.unsizedErr(got, nil, ip.Pos) // a local holds a value of unknown size
				}
				ck.dropDestructure(s.Pat, got, s.Init)
			}
			if s.Else != nil {
				ck.cut(func() {
					if et := ck.block(s.Else); et.known() {
						ck.errorf(s.Pos, "E0308", "`else` clause of `let...else` does not diverge")
					}
				})
			}
			bt := want
			if bt == nil && !isNever(got) {
				bt = got
			} else if bt != nil && !isNever(got) {
				bt = mergePartialTy(bt, got)
			}
			scrutTy := bt
			if s.Else != nil {
				bt = nil
			}
			mark := len(ck.vars)
			ck.patSource = "let bindings"
			ck.immutScrut, ck.scrutVar = ck.immutPlaceName(s.Init), ck.mutRoot(s.Init)+1
			ck.patT(s.Pat, bt)
			ck.checkSlicePatTree(s.Pat, scrutTy)
			if s.Else != nil {
				ck.fillLetElseTupleTypes(s.Pat, got, mark)
			}
			ck.immutScrut, ck.scrutVar = "", 0
			// The initializer runs before the pattern binds: its names are
			// the enclosing scope's (`let ref mut x = &*x;`).
			ck.initScope = mark
			ck.noteRefBindings(s.Pat, s.Init, mark)
			ck.notePatBorrowExtra(s.Pat, s.Init, mark, true)
			ck.notePatRefMutClosure(s.Pat, s.Init)
			ck.noteMatchRefLoans(s.Pat, s.Init, mark)
			ck.staticPatLoans(s.Init, s.Pat)
			ck.initScope = 0
			if s.Init != nil {
				reported := ck.checkPatIndexArrayMove(s.Pat, s.Init, scrutTy)
				if !reported && isSlicePatOrRef(s.Pat) {
					reported = ck.patRefChecks(s.Pat, scrutTy, startPos(s.Init), ck.behindRef(s.Init), ck.placeBehindShared(s.Init))
				}
				if !reported {
					reported = ck.patMoveOutOfRef(s.Init, s.Pat, mark)
				}
				if !reported {
					reported = ck.patRefChecks(s.Pat, scrutTy, startPos(s.Init), ck.behindRef(s.Init), ck.placeBehindShared(s.Init))
				}
				ck.mutUnderImplicitRef(s.Init, ck.exprTys[s.Init], s.Pat, mark, reported)
			}
			ck.patSource = ""
			ck.patNames(s.Pat)
			if s.Else == nil {
				ck.refutable(s.Pat, bt, "local binding")
			}
			if ip, ok := s.Pat.(*syntax.IdentPat); ok && s.Else == nil && (bt.known() && (bt.Def == vecDef && (len(bt.Args) == 0 || bt.Args[0] == nil || bt.Args[0].K == TyInfer) || isOpenADT(bt)) || !bt.known() && isCallExpr(s.Init)) && len(ck.vars) == mark+1 && ck.vars[mark].name == ip.Name {
				ck.vars[mark].pending = s
			}
			if ip, ok := s.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil && len(ck.vars) == mark+1 && s.Init != nil {
				if re, ok := unparenExpr(s.Init).(*syntax.RefExpr); ok && ck.returnedTemp(re) {
					ck.vars[mark].tempAt = startPos(re.X)
				}
				if pName, aName := ck.exprAssocOrigin(s.Init); pName != "" {
					ck.vars[mark].assocOrigin = [2]string{pName, aName}
				}
			}
			ck.noteLetEscapeInfo(s, mark)
			if cl := closureArg(s.Init); cl != nil && len(ck.vars) == mark+1 {
				if ip, ok := s.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil {
					ck.vars[mark].closure = cl
					ck.vars[mark].closureLet = s.Type == nil && unparenExpr(s.Init) == syntax.Expr(cl)
				}
			} else if re, ok := unparenExpr(s.Init).(*syntax.RefExpr); ok && !re.Raw && len(ck.vars) == mark+1 {
				if cl := closureArg(re.X); cl != nil {
					if ip, ok := s.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil {
						ck.vars[mark].closure = cl
					}
				}
			}
			if pe, ok := unparenExpr(s.Init).(*syntax.PathExpr); ok && len(ck.vars) == mark+1 {
				if ip, ok := s.Pat.(*syntax.IdentPat); ok && !ip.ByRef && !ip.Mut && ip.Sub == nil {
					ck.vars[mark].callPath = pe.Path
				}
			}
			ck.noteUnsafeFnLocal(s, mark)
			if s.Init == nil {
				for i := mark; i < len(ck.vars); i++ {
					ck.vars[i].lateInit = true
					ck.vars[i].uninit = true
				}
			}
			if s.Init != nil {
				ck.noteBorrow(s)
				ck.noteLetBorrowExtra(s, mark)
				ck.noteLetBorrowExtra2(s, mark)
				if ip, ok := s.Pat.(*syntax.IdentPat); ok && ip.Sub == nil && len(ck.vars) == mark+1 {
					ck.tempChecks(s.Init, mark, true, ip.ByRef)
				} else if rp, ok := s.Pat.(*syntax.RefPat); ok && len(ck.vars) == mark+1 {
					if ip, ok := rp.Elem.(*syntax.IdentPat); ok && ip.ByRef && ip.Sub == nil {
						ck.tempChecks(s.Init, mark, true)
					}
				}
			}
		case *syntax.ExprStmt:
			switch {
			case s.Semi && !s.Implicit:
				ck.noteIfCtx(s.Expr, false)
			case !last:
				ck.markUnit(s.Expr) // a block-like statement is `()`
			case len(ck.flow.frames) == 1 && ck.retTy.known() && isUnitTy(ck.retTy):
				ck.markUnit(s.Expr) // a unit function's tail
			}
			if last && !s.Semi && esc {
				ck.markValueBlock(s.Expr) // a used block's tail block is used too
			}
			t := ck.expr(s.Expr)
			ck.stmtTemps(s.Expr)
			if last && !s.Semi && len(ck.flow.frames) == 1 {
				ck.closureEscape(s.Expr) // the function's returned value
				ck.checkEscapingExtra(s.Expr)
			}
			if !(last && !s.Semi) {
				ck.mustUse(s, t)
			}
			if last && !s.Semi {
				tail, hasTail = t, true
				ck.tailTemps(s.Expr, mark)
				if esc {
					ck.blockTailEscape(s.Expr, mark)
				}
				ck.div = false // the tail's own type stands for the block
				if len(ck.flow.frames) == 1 && ck.flow.moved != nil {
					ck.checkEscape(s.Expr) // the function body's tail
				}
				ck.moveOutOfBorrow(s.Expr)
			} else if s.Semi {
				ck.moveOutOfBorrow(s.Expr)
				ck.noteClosureFieldStmtMove(s.Expr)
				ck.noteStmtValueMove(s.Expr)
			}
		case *syntax.ItemStmt:
			ck.item(s.Item)
		case *syntax.MacroStmt:
			if !ck.in.cfgAttrs(s.Attrs) {
				break
			}
			ck.checkConstMacroExtra(s.Mac)
			var ex stmtExpansion
			ok := false
			ck.guard(func() {
				ex = ck.in.expandStmtMacro(s.Mac, ck.frame())
				ok = true
			})
			if !ok {
				ck.macroInits(s.Mac)
				if last && !s.Semi {
					// A tail macro the checker cannot expand (from another
					// file or crate) has a value of unknown type.
					tail, hasTail = nil, true
				}
				break
			}
			ck.flow.inMacro++
			tl := isThreadLocal(s.Mac)
			if tl {
				ck.threadLocal++
			}
			var t *Ty
			if ex.expr != nil {
				t = ck.expr(ex.expr)
			} else if t = ck.stmts(ex.stmts); isNever(t) {
				ck.div = true
			}
			if tl {
				ck.threadLocal--
			}
			ck.flow.inMacro--
			if last && !s.Semi {
				tail, hasTail = t, true
				if ex.expr != nil {
					ck.tailTemps(ex.expr, mark)
				}
				ck.div = false
			}
		}
		ck.lintAttrs = ck.lintAttrs[:stmtLints]
		if ck.div {
			diverges = true
			// Code after a diverging statement is unreachable: rustc's
			// borrow checker does not see it.
			ck.flow.unreachable = true
		}
		ck.div = saved || ck.div
		ck.commitMoves()
	}
	switch {
	case hasTail:
		if diverges && !tail.known() {
			return neverTy
		}
		return tail
	case diverges:
		return neverTy
	}
	return unitTy
}

// cond checks an if/while condition, binding the variables of its `let`s
// (they scope over the body that follows). It returns the moves its `let`
// patterns make when they match (see patternMove).
func (ck *checker) cond(e syntax.Expr) []moveAt {
	switch c := e.(type) {
	case *syntax.LetExpr:
		_, bare := c.X.(*syntax.PathExpr)
		ck.flow.placeOnly = bare && wildOnly(c.Pat) // `if let _ = x` does not read x
		ck.flow.scrutRead = bare
		ck.flow.scrutAt = ck.lastBindPos(c.Pat)
		parts := ck.scrutParts(c.X, c.Pat)
		ck.flow.partsRead = parts >= 0 || isSlicePatOrRef(c.Pat)
		x := ck.expr(c.X)
		ck.flow.partsRead = false
		if parts >= 0 {
			ck.accessParts(parts, c.Pat)
		}
		ck.flow.scrutRead = false
		ck.flow.placeOnly = false
		mark := len(ck.vars)
		ck.immutScrut, ck.scrutVar = ck.immutPlaceName(c.X), ck.mutRoot(c.X)+1
		ck.patT(c.Pat, x)
		ck.checkSlicePatTree(c.Pat, x)
		ck.immutScrut, ck.scrutVar = "", 0
		ck.patNames(c.Pat)
		reported := ck.checkPatIndexArrayMove(c.Pat, c.X, x)
		if !reported {
			reported = ck.patMoveOutOfRef(c.X, c.Pat, mark)
		}
		if !reported {
			reported = ck.patRefChecks(c.Pat, x, startPos(c.X), ck.behindRef(c.X), ck.placeBehindShared(c.X))
		}
		ck.mutUnderImplicitRef(c.X, x, c.Pat, mark, reported)
		ck.noteRefBindings(c.Pat, c.X, mark)
		ck.notePatBorrowExtra(c.Pat, c.X, mark, false)
		ck.notePatRefMutClosure(c.Pat, c.X)
		return ck.patternMove(c.X, x, c.Pat, mark)
	case *syntax.BinaryExpr:
		if c.Op == "&&" {
			return append(ck.cond(c.L), ck.cond(c.R)...)
		}
		ck.boolCond(e)
	case *syntax.ParenExpr:
		return ck.cond(c.X)
	default:
		ck.boolCond(e)
	}
	return nil
}

// patternMove returns the move a pattern makes of the local scrutinee x
// (of type xt) when it matches: a binding declared at or after mark that
// takes a non-Copy part of an enum by value (rustc: "partially moved").
// Enum payloads are only reachable by matching, so any later use of the
// local conflicts. The move is placed at the binding, as rustc reports it.
func (ck *checker) patternMove(x syntax.Expr, xt *Ty, pat syntax.Pat, mark int) []moveAt {
	// The scrutinee is a local declared before the pattern's bindings
	// (`match base { Some(base) => .. }` shadows it inside the arm).
	saved := ck.vars
	ck.vars = ck.vars[:min(mark, len(ck.vars))]
	i := ck.varIdx(x)
	ck.vars = saved
	if ck.flow.moved == nil || !xt.known() || xt.Def.Kind != TDEnum {
		return nil
	}
	for j := mark; j < len(ck.vars); j++ {
		v := ck.vars[j]
		if !ck.movesTy(v.ty) && (!isMutRefTy(v.ty) || patBindsByRef(pat, v.name)) {
			continue
		}
		if i < 0 {
			ck.notePartMove(x)
			return nil
		}
		pos := x.ExprPos()
		visitSyntax(pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok && ip.Name == v.name && !ip.ByRef {
				pos = ip.Pos
			}
			return true
		})
		ck.closureUnique(i, false)
		ck.noteClosureMove(i, pos)
		return []moveAt{{i, pos}}
	}
	return nil
}

// patMoveOutOfRef reports E0507 when a pattern matched against a place
// behind a reference (`match *s { S(v) => .. }`, `let X(t) = *s;`) binds a
// non-Copy part by value; rustc points at the matched expression. The
// bindings declared from mark on carry their types (under default binding
// modes they are references, so they do not count). It returns whether it
// reported.
func (ck *checker) patMoveOutOfRef(scrut syntax.Expr, pat syntax.Pat, mark int) bool {
	if scrut == nil || ck.flow.moved == nil || !ck.behindRef(scrut) {
		return false
	}
	for j := mark; j < len(ck.vars); j++ {
		v := ck.vars[j]
		if !ck.movesTy(v.ty) {
			continue
		}
		byValue := false
		visitSyntax(pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok && ip.Name == v.name && !ip.ByRef {
				byValue = true
			}
			return !byValue
		})
		if byValue {
			ck.errorf(startPos(scrut), "E0507", "cannot move out of `%s` which is behind a reference", exprText(unparenExpr(scrut)))
			return true
		}
	}
	return false
}

// mutUnderImplicitRef judges the `mut x` bindings of pat (matched against
// a value of type t, the value of scrut) that sit under an implicit borrow:
// a structural pattern matched against a reference, with no `&` pattern
// between. Such a binding binds by value. From edition 2024 rustc rejects
// the `mut` there; in every edition, binding a non-Copy value that way
// moves it out of the reference (E0507, at scrut, once).
func (ck *checker) mutUnderImplicitRef(scrut syntax.Expr, t *Ty, pat syntax.Pat, mark int, alreadyMoved bool) {
	if scrut == nil || ck.flow.moved == nil {
		return
	}
	var muts []*syntax.IdentPat
	var under func(p syntax.Pat)
	under = func(p syntax.Pat) { // p is matched implicitly through a reference
		switch p := p.(type) {
		case *syntax.IdentPat:
			if p.Mut && !p.ByRef && ck.in.identIsBinding(p, ck.frame()) {
				muts = append(muts, p)
			}
			if p.Sub != nil {
				under(p.Sub)
			}
		case *syntax.ParenPat:
			under(p.Elem)
		case *syntax.TuplePat:
			for _, e := range p.Elems {
				under(e)
			}
		case *syntax.TupleStructPat:
			for _, e := range p.Elems {
				under(e)
			}
		case *syntax.StructPat:
			for _, f := range p.Fields {
				under(f.Pat)
			}
		case *syntax.SlicePat:
			for _, e := range p.Elems {
				under(e)
			}
		case *syntax.OrPat:
			for _, a := range p.Alts {
				under(a)
			}
		}
	}
	var walk func(p syntax.Pat, t *Ty)
	walk = func(p syntax.Pat, t *Ty) {
		if !t.known() {
			return
		}
		switch p := p.(type) {
		case *syntax.ParenPat:
			walk(p.Elem, t)
		case *syntax.OrPat:
			for _, a := range p.Alts {
				walk(a, t)
			}
		case *syntax.TuplePat, *syntax.TupleStructPat, *syntax.StructPat, *syntax.SlicePat:
			if t.Def == refDef {
				under(p)
				return
			}
			if tp, ok := p.(*syntax.TuplePat); ok && t.Def == tupleDef && len(tp.Elems) == len(t.Args) {
				for i, e := range tp.Elems {
					walk(e, t.Args[i])
				}
			}
		}
	}
	walk(pat, t)
	moved := alreadyMoved
	for _, ip := range muts {
		if ck.in.g.edition >= syntax.Edition2024 {
			ck.errorf(ip.Pos, "", "cannot mutably bind by value within an implicitly-borrowing pattern")
		}
		if moved {
			continue
		}
		for j := mark; j < len(ck.vars); j++ {
			if v := ck.vars[j]; v.name == ip.Name && v.mark == ip.Mark && ck.movesTy(v.ty) {
				ck.errorf(startPos(scrut), "E0507", "cannot move out of a shared reference")
				moved = true
				break
			}
		}
	}
}

// wildOnly reports whether p matches anything without binding or
// inspecting it (`_`, tuples of `_`).
func wildOnly(p syntax.Pat) bool {
	switch p := p.(type) {
	case *syntax.WildPat, *syntax.RestPat:
		return true
	case *syntax.ParenPat:
		return wildOnly(p.Elem)
	case *syntax.TuplePat:
		for _, e := range p.Elems {
			if !wildOnly(e) {
				return false
			}
		}
		return true
	case *syntax.OrPat:
		for _, a := range p.Alts {
			if !wildOnly(a) {
				return false
			}
		}
		return true
	}
	return false
}

func (ck *checker) boolCond(e syntax.Expr) {
	t := ck.expr(e)
	if t.known() && t.Def != boolDef {
		pos := e.ExprPos()
		if _, ok := unparenExpr(e).(*syntax.AssignExpr); ok {
			pos = leftmost(e).ExprPos() // `if Some(_) = x`: rustc points at the whole assignment
		}
		ck.errorf(pos, "E0308", "mismatched types: expected `bool`, found `%s`", t)
	}
}

func (ck *checker) exprs(es []syntax.Expr) {
	for _, e := range es {
		ck.expr(e)
	}
}

// ---------------------------------------------------------------------------
// Expressions

func (ck *checker) primTy(name string) *Ty {
	if mk, ok := primNames[name]; ok {
		return defTy(mk())
	}
	return nil
}

func (ck *checker) litTy(e *syntax.LitExpr) *Ty {
	switch e.Kind {
	case syntax.LitInt:
		if !e.UOK && intLitTooLarge(e.Text) {
			ck.errorf(e.Pos, "", "integer literal is too large")
			return nil
		}
		if e.Suffix != "" {
			return ck.primTy(e.Suffix)
		}
		return defTy(litIntDef)
	case syntax.LitFloat:
		if e.Suffix != "" {
			return ck.primTy(e.Suffix)
		}
		return defTy(litFloatDef)
	case syntax.LitBool:
		return boolTy
	case syntax.LitChar:
		return defTy(charDef)
	case syntax.LitByte:
		return defTy(intDefs[U8])
	case syntax.LitStr:
		return defTy(refDef, defTy(strDef))
	case syntax.LitByteStr:
		a := defTy(arrayDef, defTy(intDefs[U8]))
		a.Len = len(e.Val)
		return defTy(refDef, a)
	}
	return nil
}

// intLitTooLarge reports whether integer literal text (any base, with
// underscores, no suffix) does not fit in 128 bits.
func intLitTooLarge(text string) bool {
	text = strings.ReplaceAll(text, "_", "")
	base := 10
	if len(text) > 2 && text[0] == '0' {
		switch text[1] {
		case 'x':
			base = 16
		case 'o':
			base = 8
		case 'b':
			base = 2
		}
		if base != 10 {
			text = text[2:]
		}
	}
	v, ok := new(big.Int).SetString(text, base)
	return ok && v.BitLen() > 128
}

// valuePath checks a path used as a value (`x`, `foo::bar`, `Some`) and
// returns its type when known.
func (ck *checker) valuePath(path *syntax.Path) *Ty {
	if path == nil || len(path.Segments) == 0 {
		return nil
	}
	savedWF := ck.wfSitePos
	if ck.wfSitePos.Line == 0 {
		ck.wfSitePos = path.Pos
	}
	for i := range path.Segments {
		ck.genericArgs(path.Segments[i].Args)
	}
	ck.wfSitePos = savedWF
	ck.typeSegSized(path)
	ck.checkValuePathAdtAssoc(path)
	if path.QSelf != nil {
		ck.ty(path.QSelf)
		if path.QTrait != nil {
			ck.typePath(path.QTrait, true)
			ck.checkTypeArgCount(path.QTrait)
			ck.projectionBound(path, true)
			if len(path.Segments) == 1 && path.Segments[0].Args != nil {
				var td *TraitDef
				ck.quiet(func() { td, _ = ck.in.resolvePathIn(path.QTrait, nsType, ck.mod, nil).(*TraitDef) })
				if td != nil {
					if fd := td.Fns[path.Segments[0].Name]; fd != nil {
						ck.checkFnTurbofish(path, fd)
					}
				}
			}
		} else if len(path.Segments) == 1 {
			// `<i32>::ID`
			var qt *Ty
			ck.quiet(func() { qt = ck.resolve(path.QSelf) })
			if qt.known() && qt.Def.Kind == TDPrim {
				if kind := ck.missingAssoc(qt, path.Segments[0].Name); kind != "" {
					ck.errorf(path.Segments[0].Pos, "E0599", "no %s named `%s` found for %s in the current scope", kind, path.Segments[0].Name, assocTypeWord(qt))
				}
			}
			if qt.known() {
				ck.ambiguousAssocItem(path, &assocItem{Ty: qt, Name: path.Segments[0].Name})
			}
			ck.checkQSelfAssocMissing(path, qt)
		}
		return nil
	}
	first := path.Segments[0]
	ck.argsNotAllowed(path, true)
	ck.ambiguousAssoc(path, true)
	ck.noImplTraitArgs(path)
	ck.fnTurbofish(path)
	if ck.paramAssocMissing(path) {
		return nil
	}
	if ck.checkAssocTypeAsValue(path) {
		return nil
	}
	if len(path.Segments) > 1 || path.Global || !ck.hasVar(first.Name) && !ck.isGeneric(first.Name) {
		ck.globAmbiguity(path, nsValue)
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsValue, ck.mod, nil) })
		if ck.ctorPrivacy(path, ent, false) {
			return nil
		}
	}
	if len(path.Segments) == 1 && !path.Global {
		if ck.checkValuePathSingleExtra(path) {
			return nil
		}
		if first.Mark != 0 && first.Name != "self" && ck.hasVar(first.Name) && !ck.hasMarkedVar(first.Name, first.Mark) && ck.moduleMacroMark(first.Mark) {
			// A local named in a module-level macro_rules! body sees only
			// the locals of its own expansion (mixed-site hygiene).
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsValue, ck.mod, nil) })
			if ent == nil {
				ck.errorf(path.Pos, "E0425", "cannot find value `%s` in this scope", first.Name)
				return nil
			}
		}
		if ck.hasVar(first.Name) {
			if i := ck.varIdx(&syntax.PathExpr{Path: path}); i >= 0 {
				at := path.Pos
				// rustc's fn-pointer coercion looks at every local a closure
				// mentions (even `let _ = x`), not only its precise captures.
				for k := range ck.closureMarks {
					if i < ck.closureMarks[k].mark {
						ck.closureMarks[k].captures = true // declared outside that closure
						if ck.closureMarks[k].move && ck.movesTy(ck.vars[i].ty) {
							ck.closureMarks[k].unique = true // owns a non-Copy capture
							// An inner `move` closure capturing a non-Copy local from outside
							// an enclosing closure moves that local out of the enclosing closure.
							for outer := k - 1; outer >= 0; outer-- {
								if i < ck.closureMarks[outer].mark {
									ck.closureMarks[outer].moves = true
									ck.closureMarks[outer].unique = true
									if ck.closureMarks[outer].moveAt.Line == 0 {
										ck.closureMarks[outer].moveAt = ck.closureMarks[k].pos
										ck.closureMarks[outer].moveVar = ck.vars[i].name
									}
									if ck.closureMarks[outer].move {
										break
									}
								}
							}
						}
					}
				}
				var proj []string
				if !ck.flow.placeOnly && !ck.flow.partsRead {
					if ck.flow.readSet && ck.flow.readRoot == i {
						proj, ck.flow.readSet = ck.flow.readPath, false
						if len(proj) > 0 && proj[len(proj)-1] == fruRead {
							at = ck.flow.fruPos // rustc reports at the struct literal
						}
					}
					kind := accRead
					switch ck.flow.borrowRead {
					case borrowAlways:
						kind = accShared
					case borrowUnlessScalar:
						if !scalarTy(ck.vars[i].ty) {
							kind = accShared
						}
					}
					ck.flow.borrowRead = borrowNone
					ck.access(i, proj, kind, at)
				}
				if v := &ck.vars[i]; v.uninit && !ck.flow.unreachable && !ck.flow.placeOnly {
					ck.errorf(at, "E0381", "used binding `%s` isn't initialized", first.Name)
					v.uninit, v.uninitReported = false, true // rustc reports a local once
				}
				if mv, ok := ck.flow.moved[i]; ok && !ck.flow.unreachable && !ck.flow.placeOnly {
					if ck.flow.scrutRead && ck.flow.scrutAt.Line > 0 {
						at = ck.flow.scrutAt
					}
					if ck.refAt.Line > 0 {
						at = ck.refAt
					}
					// A `move` closure takes the value where it is written:
					// rustc reports the use at the outermost such closure.
					for _, s := range ck.closureMarks {
						if s.move && i < s.mark && s.pos.Line > 0 {
							at = s.pos
							break
						}
					}
					ck.errorf(at, "E0382", "use of moved value: `%s` (moved at %d:%d)", first.Name, mv.Line, mv.Col)
					delete(ck.flow.contPending, mv) // rustc reports a move once
					delete(ck.flow.moved, i)
				} else if len(ck.flow.partMoved[i]) > 0 && !ck.flow.unreachable && !ck.flow.placeOnly && !ck.flow.scrutRead {
					if ck.refAt.Line > 0 {
						at = ck.refAt
					}
					ck.partRead(i, first.Name, proj, at)
				}
			}
			return ck.varTy(first.Name, first.Mark)
		}
		if ck.isGeneric(first.Name) {
			return nil
		}
		if first.Name == "self" && ck.checkOuterVar("self", first.Mark, path.Pos) {
			return nil
		}
		switch first.Name {
		case "super":
			cur := realModule(ck.mod)
			if cur != nil && cur.Parent == nil {
				ck.errorf(path.Pos, "E0433", "too many leading `super` keywords within `%s`: this `super` would go above the crate root", crateRelPath(cur))
			} else {
				ck.errorf(path.Pos, "E0423", "expected value, found module `super`")
			}
			return nil
		case "self", "Self", "crate":
			return nil
		}
		if ck.outerGeneric(first.Name, path.Pos) {
			return nil
		}
		if ck.checkOuterVar(first.Name, first.Mark, path.Pos) {
			return nil
		}
		if !ck.typeNameKnown(first.Name) {
			ck.errorf(path.Pos, "E0425", "cannot find value `%s` in this scope", first.Name)
			return nil
		}
		if k := ck.typeOnlyName(first.Name); k != "" {
			ck.errorf(path.Pos, "E0423", "cannot find value `%s` in this scope (found %s)", first.Name, k)
			return nil
		}
	} else {
		ck.pathPrefix(path)
		ck.checkPathPrivacy(ck.mod, pathSegNames(path), pathSegPos(path), path.Global, nsValue, path.Pos)
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsValue, ck.mod, nil) })
	if ck.checkValuePathMultiExtra(path, ent) {
		return nil
	}
	if tr, ok := ent.(*traitItemRef); ok && path.QSelf == nil {
		ck.bareTraitValuePath(path, tr)
		ck.checkTraitValuePathExtra(path, tr)
	}
	ck.checkPathExprExtra(path)
	if ai, ok := ent.(*assocItem); ok && ai.Trait == nil {
		if path.QSelf == nil {
			if kind := ck.missingAssoc(ai.Ty, ai.Name); kind != "" && !(ai.Ty.known() && ck.isOsStrMethod(ai.Ty.Def, ai.Name)) {
				at := path.Segments[len(path.Segments)-1].Pos // rustc points at the name
				if at.Line == 0 {
					at = path.Pos
				}
				ck.errorf(at, "E0599", "no %s named `%s` found for %s in the current scope", kind, ai.Name, assocTypeWord(ai.Ty))
				return nil
			}
			if ck.checkExtraMissingAssoc(path, ai) {
				return nil
			}
		}
		if path.QTrait == nil {
			ck.ambiguousAssocItem(path, ai)
		}
	}
	var t *Ty
	ck.quiet(func() {
		switch d := ent.(type) {
		case *ConstDef:
			t = ck.in.resolveTyIn(d.Type, d.Mod, nil, nil)
		case *FnDef:
			t = defTy(fnItemDef)
		case *VariantDef:
			switch d.Kind {
			case syntax.UnitStruct:
				t = defTy(d.Def)
			case syntax.TupleFields:
				t = defTy(fnItemDef)
			}
		case *TypeDef:
			if d.Kind == TDStruct && d.SKind == syntax.UnitStruct && len(d.Generics) == 0 {
				t = defTy(d)
			} else if d.Kind == TDStruct && d.SKind == syntax.TupleFields {
				t = defTy(fnItemDef)
			}
		case *assocItem:
			if d.Trait == nil {
				if ck.inherentFn(d) != nil {
					t = defTy(fnItemDef)
				} else if d.Ty.known() && realStdMethods[stdMethodKey(d.Ty.Def)][d.Name] && !hasUserAssocConst(d.Ty.Def, d.Name) {
					t = defTy(fnItemDef)
				} else if d.Ty.known() && (isIntDef(d.Ty.Def) || isFloatDef(d.Ty.Def)) && (d.Name == "MIN" || d.Name == "MAX") {
					t = d.Ty
				} else if d.Ty.known() && isIntDef(d.Ty.Def) && d.Name == "BITS" {
					t = defTy(intDefs[U32])
				}
			}
		}
	})
	if fd, ok := ent.(*FnDef); ok && (fd.Trait == nil || fd.Impl != nil) {
		ck.checkFnTurbofish(path, fd)
	} else if tr, ok := ent.(*traitItemRef); ok && tr.Trait != nil {
		if fd := tr.Trait.Fns[tr.Name]; fd != nil {
			ck.checkFnTurbofish(path, fd)
		}
	} else if ai, ok := ent.(*assocItem); ok && path.QSelf == nil {
		if fd := ck.inherentFn(ai); fd != nil {
			ck.checkFnTurbofish(path, fd)
		} else if ai.Ty.known() && isIntDef(ai.Ty.Def) && realStdMethods["int"][ai.Name] {
			last := path.Segments[len(path.Segments)-1]
			if got := suppliedArgs(last.Args); got > 0 {
				pos := last.Pos
				if pos.Line == 0 {
					pos = path.Pos
				}
				ck.errorf(pos, "E0107", "method takes 0 generic arguments but %s supplied", suppliedWord(got))
			}
		}
	}
	ck.valuePathTypeArgs(path, ent)
	if cd, ok := ent.(*ConstDef); ok && cd.Static && cd.Mut && !ck.rawBorrow {
		ck.unsafeOp(path.Pos, "use of mutable static")
	}
	return t
}

// sigTypes resolves a function's parameter and return types, with its
// generic parameters bound to the explicit type arguments of turbo
// (`f::<u32>`) and otherwise, like those of its impl, left unbound.
func (ck *checker) sigTypes(fd *FnDef, turbo *syntax.GenericArgs) (params []*Ty, ret *Ty, ok bool) {
	return ck.sigTypesAs(fd, turbo, nil)
}

// sigTypesAs is sigTypes for a trait function too, with Self as selfAs
// (trait functions are not resolved when selfAs is nil).
func (ck *checker) sigTypesAs(fd *FnDef, turbo *syntax.GenericArgs, selfAs *Ty) (params []*Ty, ret *Ty, ok bool) {
	var bound []*Ty // explicit type arguments, in order (nil: `_` or a lifetime)
	if turbo != nil && !turbo.Paren {
		for _, a := range turbo.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			var t *Ty
			if a.Type != nil {
				t = ck.resolve(a.Type)
			}
			bound = append(bound, t)
		}
	}
	if fd.Item != nil {
		if params, _, _ := genericCounts(&fd.Item.Sig.Generics); len(bound) != params {
			bound = nil // a wrong count is E0107 (see checkFnTurbofish); rustc binds nothing then
		}
	}
	ck.quiet(func() {
		sig := &fd.Item.Sig
		env := map[string]*Ty{}
		var self *Ty
		if fd.Impl != nil {
			for _, p := range fd.Impl.Params {
				env[p] = nil
			}
			self = ck.in.resolveTyIn(fd.Impl.SelfAST, fd.Impl.Mod, env, nil)
		} else if fd.Trait != nil {
			if selfAs == nil {
				return
			}
			self = selfAs
		}
		k := 0
		for _, p := range sig.Generics.Params {
			if p.Kind == syntax.LifetimeParam {
				continue
			}
			env[p.Name] = nil
			if k < len(bound) && p.Kind == syntax.TypeParam && bound[k].known() {
				env[p.Name] = bound[k]
			}
			k++
		}
		isParam := func(n string) bool {
			_, ok := env[n]
			return ok || n == "Self"
		}
		res := func(t syntax.Type) *Ty {
			if hasProjection(t, isParam) {
				if !ck.allCrates {
					return nil
				}
				// For lowering, the projections are holes and the rest
				// of the type still links (see holeProjections).
				t = holeProjections(t, isParam)
				if _, isHole := t.(*syntax.InferType); isHole {
					return nil
				}
			}
			return ck.in.resolveTyIn(t, fd.Mod, env, self)
		}
		if sp := sig.SelfParam; sp != nil {
			var st *Ty
			switch {
			case sp.Type != nil:
				st = res(sp.Type)
			case sp.Ref:
				st = defTy(refDef, self)
				st.Mut = sp.Mut
			default:
				st = self
			}
			params = append(params, st)
		}
		for _, p := range sig.Params {
			params = append(params, res(p.Type))
		}
		ret = unitTy
		if sig.Ret != nil {
			ret = res(sig.Ret)
		}
		ok = true
	})
	return
}

// unifyArgs checks the arguments of a call of a free generic function
// against the type parameters earlier arguments fixed: in
// `fn f<T>(a: T, b: T)`, `f(&mut 7, &7)` binds T from the first argument
// and the second mismatches it (E0308), as in rustc.
func (ck *checker) unifyArgs(fd *FnDef, e *syntax.CallExpr, args []*Ty) {
	sig := &fd.Item.Sig
	if fd.Impl != nil || fd.Trait != nil || sig.SelfParam != nil {
		return
	}
	env := map[string]*Ty{}
	var names []string
	for _, p := range sig.Generics.Params {
		if p.Kind == syntax.TypeParam {
			env[p.Name] = nil
			names = append(names, p.Name)
		}
	}
	if len(names) == 0 {
		return
	}
	isParam := func(n string) bool { _, ok := env[n]; return ok || n == "Self" }
	for i, p := range sig.Params {
		if i >= len(args) {
			break
		}
		if !typeMentionsAny(p.Type, names) || hasProjection(p.Type, isParam) {
			continue
		}
		allBound := true
		for _, n := range names {
			if typeMentions(p.Type, n) && !env[n].known() {
				allBound = false
			}
		}
		if allBound {
			var want *Ty
			ck.quiet(func() { want = ck.in.resolveTyIn(p.Type, fd.Mod, env, nil) })
			ck.expectFixed(startPos(e.Args[i]), args[i], want)
			continue
		}
		if args[i].known() {
			ck.quiet(func() { ck.in.unifyAST(p.Type, args[i], fd.Mod, env) })
		}
	}
}

// expectFixed is expect (E0308) where want is a type already fixed, not a
// coercion target: there, two closures are distinct types even when
// neither captures (match arms instead coerce both to a fn pointer).
func (ck *checker) expectFixed(pos syntax.Pos, got, want *Ty) {
	if got.known() && want.known() && got.Def == closureDef && want.Def == closureDef && got != want {
		ck.errorf(pos, "E0308", "mismatched types: expected closure, found a different closure")
		return
	}
	ck.expect(pos, got, want, "E0308")
}

// fieldTys resolves the field types of a struct or variant of def, with
// def's generic parameters bound to args (nil entries stay unknown).
func (ck *checker) fieldTy(def *TypeDef, f *FieldDef, args []*Ty) (t *Ty) {
	ck.quiet(func() {
		env := map[string]*Ty{}
		for i, g := range def.Generics {
			if i < len(args) && args[i] != nil {
				env[g] = args[i]
			} else {
				env[g] = inferTy // unbound: unknown, not a type parameter in scope
			}
		}
		isParam := func(n string) bool {
			_, ok := env[n]
			return ok || n == "Self"
		}
		if !hasProjection(f.Type, isParam) {
			t = ck.in.resolveTyIn(f.Type, def.Mod, env, nil)
		}
	})
	return t
}

func (ck *checker) call(e *syntax.CallExpr) *Ty {
	pe, isPath := e.Fn.(*syntax.PathExpr)
	if isPath {
		ck.stdDeprecatedPath(pe)
	}
	if !isPath {
		ft := ck.expr(e.Fn)
		ck.checkUnsafeCallExtra(e)
		ck.checkConstCallExtra(e, ft)
		ck.notCallableErr(e.Fn, ft)
		ck.checkCallArityExtra(e, ft)
		fnLoanID := ck.holdCallLoans(ck.loansOf(e.Fn, 0))
		ck.reachOperands(leftmost(e).ExprPos(), "unreachable call", e.Args, func(_ int, a syntax.Expr) {
			ck.checkMoveAccess(a)
			ck.expr(a)
			ck.noteMove(a)
		})
		ck.releaseLoans(fnLoanID)
		ck.checkLoopInvariantMutCall(e, nil)
		return nil
	}
	ft := ck.valuePath(pe.Path)
	ck.checkUnsafeCallExtra(e)
	ck.checkConstCallExtra(e, ft)
	ck.fnMutCall(pe)
	ck.checkFnPtrStaticParamE0521(pe, e.Args)
	ck.typeIDOf(pe.Path, startPos(e.Fn))
	ck.callSized(pe.Path)
	var calleeLoanID int
	if i := ck.varIdx(pe); i >= 0 {
		calleeLoanID = ck.holdCallLoans(ck.heldLoans(i))
	}
	args := make([]*Ty, len(e.Args))
	evalArg := func(i int, a syntax.Expr) {
		ck.markValueBlock(a)
		ck.checkMoveAccess(a)
		args[i] = ck.expr(a)
		ck.noteMove(a)
	}
	if !ck.checkCallArgReborrows(e, evalArg) {
		ck.reachOperands(leftmost(e).ExprPos(), "unreachable call", e.Args, evalArg)
	}
	ck.releaseLoans(calleeLoanID)
	ck.fromCall(e, args)
	// Calling an FnOnce closure or FnOnce-bounded param moves it: a second call is E0382.
	if i := ck.varIdx(pe); i >= 0 && (ck.onceClosures[ck.vars[i].ty] || ck.fnOnceParam(ck.vars[i].ty)) {
		ck.noteMove(e.Fn)
	}
	p := pe.Path
	ck.checkStaticItemCall(p, e)
	ck.checkInherentUfcsForced(p, e)
	if p.QSelf != nil {
		ck.qselfForced(p, e)
		qpos := typePos(p.QSelf)
		if qpos.Line == 0 {
			qpos = startPos(e.Fn)
		}
		ck.checkQSelfImplWhereAssoc(p, qpos)
	} else if i := ck.varIdx(pe); i >= 0 && ck.vars[i].callPath != nil {
		// `let f = SomeStruct::<&'static u32>; f(&c)`
		cp := ck.vars[i].callPath
		ck.checkInherentUfcsForced(cp, e)
		if cp.QSelf != nil {
			ck.qselfForced(cp, e)
		} else {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(cp, nsValue, ck.mod, nil) })
			ck.forcedCall(ent, cp, e)
		}
	}
	if p.QSelf != nil || len(p.Segments) == 1 && !p.Global && ck.hasVar(p.Segments[0].Name) {
		if p.QSelf == nil && !ck.blockItemNamed(p.Segments[0].Name) {
			ck.notCallableErr(e.Fn, ft)
		}
		ck.checkCallArityExtra(e, ft)
		return nil
	}
	ck.checkPathCallArityExtra(e, p, nil)
	if t := ck.stdCtor(p, args); t != nil {
		ck.checkPinNewDerefExtra(p, args, e)
		if t.known() && t.Def.Kind == TDNative && t.Def.Name == "Pin" && len(p.Segments) > 0 && p.Segments[len(p.Segments)-1].Name == "new" && len(args) == 1 && args[0].known() && (args[0].Def == refDef || args[0].Def == boxDef) {
			if c := ck.unpinCulprit(args[0].arg(0)); c != nil {
				ck.unpinErr(startPos(e.Args[0]), c)
			}
		}
		return t
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsValue, ck.mod, nil) })
	if ent == nil && len(p.Segments) == 1 && p.Segments[0].Name == "Self" {
		ck.selfCtorForced(e)
	}
	if ne, ok := ent.(*nativeFnEntity); ok && len(e.Args) == 1 && ne.Name == "spawn" {
		if m := ck.in.stdModule("thread"); m != nil && m.Values["spawn"] == any(ne) {
			if cl, limit := ck.closureOf(e.Args[0]); cl != nil {
				ck.closureAuto(cl, "Send", startPos(e.Args[0]), limit) // F: FnOnce() -> T + Send
			}
			ck.closureEscape(e.Args[0]) // F: 'static
			ck.checkEscapingExtra(e.Args[0])
		}
	}
	if ne, ok := ent.(*nativeFnEntity); ok && len(args) == 0 && ne.Name == "channel" {
		if m := ck.in.stdModule("sync::mpsc"); m != nil && m.Values["channel"] == any(ne) {
			return defTy(tupleDef, defTy(nativeDefs["Sender"]), defTy(nativeDefs["Receiver"]))
		}
	}
	if ne, ok := ent.(*nativeFnEntity); ok && len(args) == 0 && (ne.Name == "null" || ne.Name == "null_mut") {
		if m := ck.in.stdModule("ptr"); m != nil && m.Values[ne.Name] == any(ne) {
			var elem *Ty
			if last := p.Segments[len(p.Segments)-1]; last.Args != nil && !last.Args.Paren && len(last.Args.Args) == 1 && last.Args.Args[0].Type != nil {
				elem = ck.resolve(last.Args.Args[0].Type)
			}
			pt := defTy(ptrDef, elem)
			pt.Mut = ne.Name == "null_mut"
			return pt
		}
	}
	if ne, ok := ent.(*nativeFnEntity); ok && len(args) == 1 && (ne.Name == "drop" || ne.Name == "forget") {
		if m := ck.in.stdModule("mem"); m != nil && m.Values[ne.Name] == any(ne) {
			ck.dropForgetLint(e, ne.Name, args[0])
		}
	}
	if chTy := ck.mpscChannelTy(ent); chTy != nil && len(args) == 0 {
		return chTy
	}
	ck.stdUnsafeAssoc(e)
	ck.noteCallGenericMutRefMoves(ent, e)
	ck.checkUfcsMutSelfAccess(ent, e)
	ck.forcedCall(ent, p, e)
	switch d := ent.(type) {
	case *FnDef:
		if d.Item.Sig.Unsafe || d.Foreign && !d.Item.Sig.Safe {
			ck.unsafeOp(e.Pos, "call to unsafe function `"+d.Name+"`")
		}
		ck.constCall(d, startPos(e.Fn))
		params, ret, ok := ck.sigTypes(d, p.Segments[len(p.Segments)-1].Args)
		if !ok {
			ck.checkCallHrtbClosureArgs(d, p, e)
			ck.checkCallStaticEscapeE0521(d, e)
			return ck.fnOnceRetClosure(d, e, args, nil)
		}
		sig := &d.Item.Sig
		if len(params) != len(args) && !sig.Variadic && sig.VarArgs == nil {
			ck.errorf(e.Pos, "E0061", "this function takes %d arguments but %d were supplied", len(params), len(args))
			return ret
		}
		for i := range min(len(params), len(args)) {
			ck.resolvePendingArg(e.Args[i], params[i])
			ck.expect(startPos(e.Args[i]), args[i], params[i], "E0308")
		}
		ck.checkImplicitMutReborrow(d, e.Args, args)
		ck.checkCallImplicitMutReborrowAccess(d, e.Args)
		ck.callBounds(d, e, args)
		ck.checkCallExtra(d, e)
		ck.noteCallOutParamLoans(d, e)
		ck.checkLoopInvariantMutCall(e, d)
		ck.checkCallHrtbClosureArgs(d, p, e)
		ck.checkCallStaticEscapeE0521(d, e)
		if sig.SelfParam == nil {
			for _, i := range staticParams(d) {
				if i < len(e.Args) {
					ck.closureEscape(e.Args[i])
					ck.checkEscapingExtra(e.Args[i])
				}
			}
		}
		if p.Segments[len(p.Segments)-1].Args == nil {
			ck.unifyArgs(d, e, args)
		}
		if sig.Async || isImplFutureRet(sig.Ret) {
			return defTy(futureDef)
		}
		return ck.fnOnceRetClosure(d, e, args, ret)
	case *VariantDef:
		if d.Kind == syntax.UnitStruct {
			ck.errorf(startPos(e.Fn), "E0618", "expected function, found enum variant `%s::%s`", d.Def.Name, d.Name)
			return nil
		}
		if d.Kind != syntax.TupleFields {
			return nil
		}
		ck.ctorArgs(e, d.Def, d.Fields, args)
		return ctorTy(d.Def, d.Fields, args)
	case *TypeDef:
		if d.Kind == TDStruct && d.SKind == syntax.UnitStruct && d.Mod != nil && d.Mod.Crate == ck.in.g.main {
			ck.errorf(startPos(e.Fn), "E0618", "expected function, found struct `%s`", d.Name)
			return nil
		}
		if d.Kind != TDStruct || d.SKind != syntax.TupleFields {
			return nil
		}
		if ck.stdPrivateCtor(e, d) {
			return nil
		}
		ck.ctorArgs(e, d, d.Fields, args)
		if len(d.Generics) > 0 && len(p.Segments) > 0 {
			if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && !ga.Paren {
				if rt := ck.resolve(&syntax.PathType{Path: p}); rt.known() && rt.Def == d && len(rt.Args) > 0 {
					return rt
				}
			}
		}
		return ctorTy(d, d.Fields, args)
	case *ConstDef:
		ck.notCallableErr(e.Fn, ft)
	case *assocItem:
		if d.Trait == nil && d.Ty.known() {
			for _, im := range d.Ty.Def.Impls {
				if f, ok := im.Fns[d.Name]; ok && im.Trait == nil {
					ck.constCall(f, startPos(e.Fn))
					if f.Item != nil && f.Item.Sig.SelfParam == nil {
						if params, _, ok := ck.sigTypes(f, p.Segments[len(p.Segments)-1].Args); ok {
							for i := range min(len(params), len(e.Args)) {
								ck.resolvePendingArg(e.Args[i], params[i])
							}
						}
					}
					break
				}
			}
			ck.checkAssocFnBounds(d, e, args)
			ck.checkPathCallArityExtra(e, p, d)
		}
	case *traitItemRef:
		if f := d.Trait.Fns[d.Name]; f != nil {
			ck.traitPathSelf(f, d.Trait, d.TraitArgs, e, args)
		}
	}
	if r := ck.indexCallRet(e, args); r != nil {
		return r
	}
	return nil
}

// inConst runs f with kind ("constants", "statics") as the constant context.
func (ck *checker) inConst(kind string, f func()) {
	saved := ck.constCtx
	ck.constCtx = kind
	defer func() { ck.constCtx = saved }()
	f()
}

// constCall reports E0015 for a call of user function fd, not declared
// const, in a constant context: a free function or an inherent associated
// function (trait methods and foreign functions are not judged).
func (ck *checker) constCall(fd *FnDef, pos syntax.Pos) {
	if ck.constCtx == "" || fd.Mod == nil || fd.Mod.Crate != ck.in.g.main || fd.Item.Sig.Const || fd.Foreign {
		return
	}
	if fd.Trait != nil {
		if !ck.anyFeature() {
			ck.errorf(pos, "E0015", "cannot call non-const fn `%s` in %s", fd.Name, ck.constCtx)
		}
		return
	}
	if fd.Impl == nil {
		ck.errorf(pos, "E0015", "cannot call non-const function `%s` in %s", fd.Name, ck.constCtx)
		return
	}
	if fd.Impl.Trait != nil {
		if !ck.anyFeature() {
			ck.errorf(pos, "E0015", "cannot call non-const associated function `%s` in %s", fd.Name, ck.constCtx)
		}
		return
	}
	if fd.Impl.SelfDef == nil {
		return
	}
	ck.errorf(pos, "E0015", "cannot call non-const associated function `%s::%s` in %s", fd.Impl.SelfDef.Name, fd.Name, ck.constCtx)
}

// blockItemNamed reports whether an enclosing block declares an item named
// name, which shadows a local of that name declared before the block.
func (ck *checker) blockItemNamed(name string) bool {
	for m := ck.mod; m != nil && m.isBlock; m = m.Parent {
		if _, ok := m.Values[name]; ok {
			return true
		}
	}
	return false
}

// notCallableErr reports a call of a value whose type certainly is not
// callable (E0618): a number, bool, char, string, collection, tuple, array
// or user ADT (users cannot implement the Fn traits on stable), or a
// reference to one.
func (ck *checker) notCallableErr(callee syntax.Expr, t *Ty) {
	u := stripRefs(t)
	if !u.known() {
		return
	}
	d := u.Def
	switch {
	case d == fnItemDef || d == fnPtrDef || d == closureDef || d == futureDef:
		return
	case scalarTy(u), d == strDef, d == stringDef, d == vecDef, d == optionDef, d == resultDef, d == tupleDef, d == arrayDef, d == sliceDef:
	case (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion) && d.Mod != nil && d.Mod.Crate == ck.in.g.main && !ck.hasDeref(d):
	default:
		return
	}
	ck.errorf(startPos(callee), "E0618", "expected function, found `%s`", diagTypeName(t))
}

// ctorTy is the type a tuple-struct or tuple-variant constructor call
// produces. Generic parameters are inferred from arguments in fields
// declared as exactly that parameter (`struct W<T>(T)`, `Some(x)`); unless
// every parameter is inferred, the type carries no arguments.
func ctorTy(d *TypeDef, fields []FieldDef, args []*Ty) *Ty {
	if len(d.Generics) == 0 {
		return defTy(d)
	}
	bound := map[string]*Ty{}
	for i, f := range fields {
		if i >= len(args) {
			break
		}
		pt, ok := f.Type.(*syntax.PathType)
		if !ok || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
			continue
		}
		a := args[i]
		if !a.known() || a.Def == litIntDef || a.Def == litFloatDef || a.Def == fnItemDef || a.Def == closureDef || a.Def == futureDef {
			continue
		}
		bound[pt.Path.Segments[0].Name] = a
	}
	targs := make([]*Ty, len(d.Generics))
	for i, g := range d.Generics {
		if targs[i] = bound[g]; targs[i] == nil {
			return defTy(d)
		}
	}
	return defTy(d, targs...)
}

// stdCtor types a few constructors of runtime-native std types
// (`String::from`, `Vec::new`, `Box::new`, ...).
func (ck *checker) stdCtor(p *syntax.Path, args []*Ty) *Ty {
	n := len(p.Segments)
	if n < 2 || p.QSelf != nil {
		return nil
	}
	for _, s := range p.Segments[:n-1] {
		if s.Args != nil {
			return nil
		}
	}
	// The type may be named through its module path (`std::cell::RefCell`).
	var ent any
	ck.quiet(func() {
		ent = ck.in.resolvePathIn(&syntax.Path{Pos: p.Pos, Global: p.Global, Segments: p.Segments[:n-1]}, nsType, ck.mod, nil)
	})
	d, _ := ent.(*TypeDef)
	if d == nil {
		return nil
	}
	switch name := p.Segments[n-1].Name; {
	case d == stringDef && (name == "new" || name == "from" || name == "with_capacity"):
		return stringTy
	case d == vecDef && (name == "new" || name == "with_capacity"):
		return defTy(vecDef)
	case d == boxDef && name == "new" && len(args) == 1:
		return defTy(boxDef, args[0])
	case d.Kind == TDPrim && d != litIntDef && d != litFloatDef && name == "from" && len(args) == 1:
		// `From::from` returns Self (`i32::from(0_u8)` is an i32).
		return defTy(d)
	case d.Kind == TDNative && d.Mod != nil && d.Mod.Crate == ck.in.g.std:
		switch d.Name {
		case "RefCell", "Cell", "Rc", "Arc", "Mutex", "RwLock", "MaybeUninit":
			if name == "new" && len(args) == 1 {
				return defTy(d, args[0])
			}
		case "Pin":
			if (name == "new" || name == "new_unchecked") && len(args) == 1 {
				return defTy(d, args[0])
			}
		case "Path":
			if name == "new" && len(args) == 1 {
				return defTy(refDef, defTy(d))
			}
		case "PathBuf":
			if name == "new" && len(args) == 0 || name == "from" && len(args) == 1 {
				return defTy(d)
			}
		case "File":
			if (name == "create" || name == "open") && len(args) == 1 {
				return defTy(resultDef, defTy(d), nil)
			}
		case "HashMap", "HashSet", "BTreeMap", "BTreeSet", "VecDeque", "BinaryHeap", "DefaultHasher":
			if name == "new" && len(args) == 0 || name == "with_capacity" && len(args) == 1 {
				return defTy(d)
			}
		}
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum) && name == "default" && len(args) == 0 && len(d.Generics) == 0 && !ck.hasDeref(d):
		return defTy(d)
	}
	return nil
}

// ctorArgs checks the arguments of a tuple struct or variant constructor.
func (ck *checker) ctorArgs(e *syntax.CallExpr, def *TypeDef, fields []FieldDef, args []*Ty) {
	if len(fields) != len(args) {
		ck.errorf(e.Pos, "E0061", "this constructor takes %d arguments but %d were supplied", len(fields), len(args))
		return
	}
	for i := range fields {
		ck.expect(startPos(e.Args[i]), args[i], ck.fieldTy(def, &fields[i], nil), "E0308")
	}
}

// derefBase strips references and boxes (autoderef for field access).
func derefBase(t *Ty) *Ty {
	for range 8 {
		if !t.known() || t.Def != refDef && t.Def != boxDef {
			return t
		}
		t = t.arg(0)
	}
	return nil
}

// tailPos is where rustc points for the value of e: the tail expression of
// a block (recursively), else the start of e.
func tailPos(e syntax.Expr) syntax.Pos {
	for {
		b, ok := e.(*syntax.BlockExpr)
		if !ok || len(b.Stmts) == 0 {
			return startPos(e)
		}
		es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
		if !ok || es.Semi {
			return startPos(e)
		}
		e = es.Expr
	}
}

// startPos returns the position of the first token of a place or call
// chain (`s.a[i]`, `v.iter().x`), where rustc reports accesses to it.
func startPos(e syntax.Expr) syntax.Pos {
	for {
		switch x := e.(type) {
		case *syntax.FieldExpr:
			e = x.X
		case *syntax.IndexExpr:
			e = x.X
		case *syntax.MethodCallExpr:
			e = x.Recv
		case *syntax.AwaitExpr:
			e = x.X
		case *syntax.RangeExpr:
			if x.Lo == nil {
				return x.ExprPos()
			}
			e = x.Lo
		default:
			return e.ExprPos()
		}
	}
}

// projBase checks the base of a field or index expression e, marking the
// read of the local at the root of the place chain as a read of e's field
// path only (reading `s.b` does not read `s.a`).
func (ck *checker) projBase(e, base syntax.Expr) *Ty {
	if !ck.flow.readSet {
		if i, p := ck.placePath(e); i >= 0 {
			ck.flow.readSet, ck.flow.readRoot, ck.flow.readPath = true, i, p
			defer func() { ck.flow.readSet = false }()
		}
	}
	return ck.expr(base)
}

func (ck *checker) field(e *syntax.FieldExpr) *Ty {
	written := ck.projBase(e, e.X)
	x := derefBase(written)
	if x != nil && (isNever(x) || x.K == TyParam) && ck.checkFieldExtra(e, written, x) {
		return nil
	}
	for range 8 {
		if !x.known() {
			return nil
		}
		if x.Def.Kind == TDStruct || x.Def.Kind == TDUnion {
			if _, hasDirect := x.Def.FieldIdx[e.Name]; hasDirect {
				break
			}
		} else if x.Def == tupleDef || isIntDef(x.Def) || isFloatDef(x.Def) || x.Def == boolDef || x.Def == charDef || x.Def == ptrDef || x.Def == strDef || x.Def == arrayDef || x.Def == sliceDef {
			break
		}
		target, _, overloaded := ck.derefTargetTy(x)
		if !overloaded || !target.known() {
			break
		}
		x = derefBase(target)
	}
	if !x.known() {
		return nil
	}
	if ck.checkFieldExtra(e, written, x) {
		return nil
	}
	d := x.Def
	if d == tupleDef {
		i := 0
		for _, c := range e.Name {
			if c < '0' || c > '9' {
				return nil
			}
			i = i*10 + int(c-'0')
		}
		if i >= len(x.Args) {
			ck.errorf(e.Pos, "E0609", "no field `%s` on type `%s`", e.Name, diagTypeName(written))
			return nil
		}
		return x.Args[i]
	}
	if isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef {
		ck.errorf(e.Pos, "E0610", "`%s` is a primitive type and therefore doesn't have fields", diagTypeName(x))
		return nil
	}
	// Raw pointers are not auto-dereferenced for fields; str, arrays and
	// slices have no fields (a std method name gets E0615).
	if d == ptrDef || d == strDef || d == arrayDef || d == sliceDef {
		if (d == ptrDef && stdPtrMethods[e.Name]) || (d != ptrDef && realStdMethods[stdMethodKey(d)][e.Name]) {
			ck.errorf(e.Pos, "E0615", "attempted to take value of method `%s` on type `%s`", e.Name, diagTypeName(written))
		} else {
			ck.errorf(e.Pos, "E0609", "no field `%s` on type `%s`", e.Name, diagTypeName(written))
		}
		return nil
	}
	user := d.Mod != nil && d.Mod.Crate == ck.in.g.main
	if d.Kind == TDEnum && user && !ck.hasDeref(d) {
		ck.errorf(e.Pos, "E0609", "no field `%s` on type `%s`", e.Name, diagTypeName(written))
		return nil
	}
	if d.Kind != TDStruct && d.Kind != TDUnion {
		return nil
	}
	i, ok := d.FieldIdx[e.Name]
	if !ok {
		if d.Kind == TDStruct && !ck.hasDeref(d) {
			if user && hasVisibleInherentFn(d, e.Name, ck.mod) {
				ck.errorf(e.Pos, "E0615", "attempted to take value of method `%s` on type `%s`", e.Name, diagTypeName(written))
			} else {
				ck.errorf(e.Pos, "E0609", "no field `%s` on type `%s`", e.Name, diagTypeName(written))
			}
		}
		return nil
	}
	if d.Kind == TDUnion && !ck.rawBorrow && !ck.unionWrite {
		ck.unionAccess(startPos(e))
	}
	if user && !ck.fieldVisAllows(d, i) {
		if ck.hasDeref(d) {
			return nil // autoderef goes on to the Deref target's field
		}
		kind := "struct"
		if d.Kind == TDUnion {
			kind = "union"
		}
		ck.errorf(e.Pos, "E0616", "field `%s` of %s `%s` is private", e.Name, kind, d.Name)
	}
	return ck.fieldTy(d, &d.Fields[i], x.Args)
}

// hasInherentFn reports whether an impl of d defines a function name.
func hasInherentFn(d *TypeDef, name string) bool {
	for _, im := range d.Impls {
		if _, ok := im.Fns[name]; ok {
			return true
		}
	}
	return false
}

func (ck *checker) structLit(e *syntax.StructExpr) *Ty {
	ck.globAmbiguity(e.Path, nsType)
	ck.argOrder(e.Path)
	if p := e.Path; p != nil && len(p.Segments) == 1 && !p.Global && p.QSelf == nil {
		ck.genericArgs(p.Segments[0].Args)
		if !ck.typeNameKnown(p.Segments[0].Name) {
			var mdef *MacroDef
			ck.quiet(func() { mdef = ck.in.findMacro(p, ck.mod) })
			if mdef != nil {
				ck.errorf(p.Pos, "E0574", "cannot find struct, variant or union type `%s` in this scope", p.Segments[0].Name)
			} else {
				ck.errorf(p.Pos, "E0422", "cannot find struct, variant or union type `%s` in this scope", p.Segments[0].Name)
			}
		}
	} else {
		ck.typePath(p, false)
		ck.checkStructAssocArgs(p)
	}
	vals := make([]*Ty, len(e.Fields))
	for i, f := range e.Fields {
		vals[i] = ck.expr(f.Value)
		ck.noteMove(f.Value)
		ck.commitMoves()
	}
	// `S { a, ..x }` reads only the fields of a place base not written
	// out: its whole-value borrow conflicts are not judged. Other bases
	// are ordinary expressions.
	var baseTy *Ty
	if i, p := ck.placePath(e.Base); i >= 0 {
		savedRead := ck.flow.readSet
		ck.flow.readSet, ck.flow.readRoot, ck.flow.readPath = true, i, append(p, fruRead)
		ck.flow.fruPos = e.Pos
		baseTy = ck.expr(e.Base)
		ck.flow.readSet = savedRead
	} else {
		baseTy = ck.expr(e.Base)
	}
	var def *TypeDef
	var variant *VariantDef
	ck.quiet(func() { def, variant, _ = ck.in.resolveStructPath(e.Path, ck.frame()) })
	if def == nil {
		return nil
	}
	fields, idx := def.Fields, def.FieldIdx
	if variant != nil {
		fields, idx = variant.Fields, variant.FieldIdx
	} else if def.Kind != TDStruct && def.Kind != TDUnion {
		ck.checkStructLitPrivacy(e, def, variant)
		return nil
	}
	ck.checkStructLitPrivacy(e, def, variant)
	var forced map[string]bool
	if p := e.Path; p != nil && len(p.Segments) > 0 {
		ga := p.Segments[len(p.Segments)-1].Args
		if ga == nil && variant != nil && len(p.Segments) >= 2 {
			ga = p.Segments[len(p.Segments)-2].Args
		}
		forced = ck.forcedOuterRefs(def.Generics, ga)
	}
	seen := map[string]bool{}
	for i, f := range e.Fields {
		j, ok := idx[f.Name]
		if !ok {
			if variant != nil {
				ck.errorf(f.Pos, "E0559", "variant `%s::%s` has no field named `%s`", def.Name, variant.Name, f.Name)
			} else {
				ck.errorf(f.Pos, "E0560", "struct `%s` has no field named `%s`", def.Name, f.Name)
			}
			continue
		}
		seen[f.Name] = true
		if ck.unsizedValue(f.Value) && e.Path != nil {
			// rustc reports a dynamically sized field value at the literal.
			ck.errorf(e.Path.Pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(ck.exprTys[f.Value]))
		}
		ck.expect(startPos(f.Value), vals[i], ck.fieldTy(def, &fields[j], nil), "E0308")
		ck.forcedBorrow(forced, fields[j].Type, f.Value)
	}
	ck.checkStructFnFields(def, e)
	if e.Base != nil {
		if variant == nil && def.Kind == TDStruct && baseTy != nil {
			ck.expect(startPos(e.Base), baseTy, defTy(def), "E0308")
		}
		ck.fruPartMoves(e, def, fields, seen)
	}
	if e.Base == nil && !e.Rest && def.Kind != TDUnion {
		for _, f := range fields {
			if !seen[f.Name] {
				ck.errorf(e.Pos, "E0063", "missing field `%s` in initializer of `%s`", f.Name, def.Name)
				break
			}
		}
	}
	if variant == nil && len(def.Generics) > 0 {
		if e.Path != nil {
			var pathEnt any
			ck.quiet(func() { pathEnt = ck.in.resolvePathIn(e.Path, nsType, ck.mod, nil) })
			if _, isAlias := pathEnt.(*TypeAlias); isAlias {
				if at := ck.resolve(&syntax.PathType{Path: e.Path}); at.known() {
					ck.checkAdtTypeArgs(at.Def, at.Args, e.Path.Pos)
				}
			}
		}
		if args := ck.structTurboArgs(def, e.Path); args != nil {
			if e.Path != nil {
				ck.checkAdtTypeArgs(def, args, e.Path.Pos)
			}
			return defTy(def, args...)
		}
		if args := ck.litTypeArgs(def, fields, idx, e, vals); args != nil {
			if e.Path != nil {
				ck.checkAdtTypeArgs(def, args, e.Path.Pos)
			}
			return defTy(def, args...)
		}
	}
	return defTy(def)
}

// litTypeArgs binds the type parameters of a struct literal's type from
// fields declared as a bare parameter, when every parameter is bound by a
// value whose type no coercion can change (a user type without arguments,
// a scalar, String); nil otherwise.
func (ck *checker) litTypeArgs(def *TypeDef, fields []FieldDef, idx map[string]int, e *syntax.StructExpr, vals []*Ty) []*Ty {
	if p := e.Path; p == nil || len(p.Segments) == 0 || p.Segments[len(p.Segments)-1].Args != nil {
		return nil
	}
	bound := map[string]*Ty{}
	for i, f := range e.Fields {
		j, ok := idx[f.Name]
		if !ok {
			continue
		}
		pt, ok := fields[j].Type.(*syntax.PathType)
		if !ok || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
			continue
		}
		v := vals[i]
		if v != nil && v.K == TyParam {
			bound[pt.Path.Segments[0].Name] = v
			continue
		}
		if !v.known() {
			continue
		}
		d := v.Def
		plain := len(v.Args) == 0 && (d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum) ||
			isIntDef(d) || d == f32Def || d == f64Def || d == boolDef || d == charDef || d == stringDef || d == fnItemDef) ||
			d.Kind == TDNative && (d.Name == "Rc" || d.Name == "Arc" || d.Name == "Box" || d.Name == "Vec" || d.Name == "Cell" || d.Name == "RefCell")
		if plain {
			bound[pt.Path.Segments[0].Name] = v
		}
	}
	args := make([]*Ty, len(def.Generics))
	for i, g := range def.Generics {
		if args[i] = bound[g]; args[i] == nil {
			return nil
		}
	}
	return args
}

func (ck *checker) unary(e *syntax.UnaryExpr) *Ty {
	// `&raw const *p` only computes a place: the deref directly under the
	// raw borrow is safe; any other deref (inner, projected) still reads.
	exempt := ck.rawDeref == e
	ck.rawDeref = nil
	savedRaw := ck.rawBorrow
	if e.Op == "*" {
		ck.rawBorrow = false
	}
	if e.Op == "!" || e.Op == "-" {
		ck.checkMoveAccess(e.X)
	}
	x := ck.expr(e.X)
	ck.rawBorrow = savedRaw
	if e.Op == "!" || e.Op == "-" {
		ck.noteMove(e.X)
	}
	if !x.known() {
		return nil
	}
	d := x.Def
	if (e.Op == "!" || e.Op == "-") && ck.lacksUnaryOp(d, e.Op) {
		ck.errorf(e.Pos, "E0600", "cannot apply unary operator `%s` to type `%s`", e.Op, diagTypeName(x))
		return nil
	}
	switch e.Op {
	case "-":
		if isIntDef(d) && d != litIntDef && !d.IntK.Signed() || d == boolDef || d == charDef || d == strDef || d == stringDef || d == refDef && x.arg(0).known() && x.arg(0).Def == strDef {
			ck.errorf(e.Pos, "E0600", "cannot apply unary operator `-` to type `%s`", x)
			return nil
		}
		if isIntDef(d) || isFloatDef(d) {
			return x
		}
	case "!":
		if isFloatDef(d) || d == charDef || d == strDef || d == stringDef || d == refDef && x.arg(0).known() && x.arg(0).Def == strDef {
			ck.errorf(e.Pos, "E0600", "cannot apply unary operator `!` to type `%s`", x)
			return nil
		}
		if isIntDef(d) || d == boolDef {
			return x
		}
	case "*":
		if d == ptrDef && !exempt {
			ck.unsafeOp(e.Pos, "dereference of raw pointer")
		}
		if d == refDef || d == boxDef || d == ptrDef {
			return x.arg(0)
		}
		if target, _, overloaded := ck.derefTargetTy(x); overloaded && target != nil {
			return target
		}
		if d == vecDef && len(x.Args) == 1 {
			return defTy(sliceDef, x.arg(0)) // `*v`: [T]
		}
		if d == stringDef {
			return defTy(strDef)
		}
		if scalarTy(x) {
			ck.errorf(e.Pos, "E0614", "type `%s` cannot be dereferenced", x)
		}
	}
	return nil
}

func (ck *checker) binary(e *syntax.BinaryExpr) *Ty {
	divBefore := ck.div
	l := ck.expr(e.L)
	if _, cmp := cmpTraits[e.Op]; !cmp && e.Op != "&&" && e.Op != "||" {
		// Operator traits take both operands by value: the left one is
		// moved before the right one is evaluated (`a(g) + a(g)`).
		ck.noteMove(e.L)
		ck.commitMoves()
	}
	var r *Ty
	if e.Op == "&&" || e.Op == "||" {
		// The right side runs only when the left side is true (`&&`) or
		// false (`||`): the locals the left side definitely assigns on that
		// outcome are initialized there, and none of the right side's
		// assignments outlive the expression, except as facts about its
		// outcome for an enclosing chain (`true && { z = 3; true } && z == 3`).
		lf := ck.boolInits[unparenExpr(e.L)]
		pre := lf[0]
		if e.Op == "||" {
			pre = lf[1]
		}
		var tmp []int
		for i := range pre {
			if i < len(ck.vars) && ck.vars[i].uninit {
				ck.vars[i].uninit = false
				tmp = append(tmp, i)
			}
		}
		_, rInits, rMaybe, _ := ck.branchInits(func() { r = ck.expr(e.R) })
		for i := range rInits {
			if i < 0 {
				delete(rInits, i) // reinitialized moves: joined by if/match only
			}
		}
		ck.setMaybe(rMaybe)
		for _, i := range tmp {
			ck.vars[i].uninit = true
		}
		rf := ck.boolInits[unparenExpr(e.R)]
		var facts [2]map[int]bool
		if e.Op == "&&" {
			facts[0] = unionInits(lf[0], rInits, rf[0])
			facts[1] = intersectInits(lf[1], unionInits(lf[0], rInits, rf[1]))
		} else {
			facts[0] = intersectInits(lf[0], unionInits(lf[1], rInits, rf[0]))
			facts[1] = unionInits(lf[1], rInits, rf[1])
		}
		if len(facts[0]) > 0 || len(facts[1]) > 0 {
			if ck.boolInits == nil {
				ck.boolInits = map[syntax.Expr][2]map[int]bool{}
			}
			ck.boolInits[e] = facts
		}
	} else {
		lDiv := !divBefore && ck.div
		if lDiv {
			ck.unreachableExpr(startPos(e.R), "unreachable expression")
		}
		r = ck.expr(e.R)
		if !divBefore && !lDiv && ck.div {
			ck.unreachableExpr(leftmost(e).ExprPos(), "unreachable expression")
		}
	}
	if t := ck.opWithoutImpl(e.Op, l, r); t != "" {
		ck.errorf(e.Pos, "E0369", "binary operation `%s` cannot be applied to type `%s`", e.Op, t)
		return nil
	}
	if _, cmp := cmpTraits[e.Op]; !cmp && opTraits[e.Op][0] != "" && ck.stdOpLacks(e.Op, l, r) {
		ck.errorf(e.Pos, "E0369", "%s", opMismatchMsg(e.Op, l, r))
		return nil
	}
	if _, cmp := cmpTraits[e.Op]; !cmp && e.Op != "&&" && e.Op != "||" {
		ck.noteMove(e.R)
	}
	switch e.Op {
	case "&&", "||":
		for _, s := range []struct {
			t *Ty
			x syntax.Expr
		}{{l, e.L}, {r, e.R}} {
			if s.t.known() && s.t.Def != boolDef {
				ck.errorf(s.x.ExprPos(), "E0308", "mismatched types: expected `bool`, found `%s`", s.t)
			}
		}
		return boolTy
	case "==", "!=", "<", ">", "<=", ">=":
		if scalarTy(l) && scalarTy(r) && ck.strictMismatch(l, r) {
			ck.errorf(e.R.ExprPos(), "E0308", "mismatched types: expected `%s`, found `%s`", l, r)
		}
		return boolTy
	case "<<", ">>":
		if l.known() && isIntDef(l.Def) && r.known() && isIntDef(r.Def) {
			return l
		}
		return nil
	}
	if scalarTy(l) && (l.Def == charDef || l.Def == boolDef && e.Op != "&" && e.Op != "|" && e.Op != "^") {
		// char has no arithmetic, bool only the logical bit operators.
		if scalarTy(r) || r.known() && !ck.localHead(r) {
			ck.errorf(e.Pos, "E0369", "cannot apply binary operator `%s` to type `%s`", e.Op, l)
		}
		return nil
	}
	if scalarTy(l) && r.known() && (r.Def == stringDef || r.Def == refDef && r.arg(0).known() && r.arg(0).Def == strDef) {
		// Std has no arithmetic between primitives and strings; users cannot
		// add impls between two foreign types.
		ck.errorf(e.Pos, "E0277", "%s", opMismatchMsg(e.Op, l, r))
		return nil
	}
	if scalarTy(l) && r.known() && r.Def == tupleDef && len(r.Args) == 0 {
		// No primitive has arithmetic with `()`.
		ck.errorf(e.Pos, "E0277", "%s", opMismatchMsg(e.Op, l, r))
		return nil
	}
	if !scalarTy(l) || !scalarTy(r) {
		if l.known() && l.Def == stringDef && e.Op == "+" {
			return l
		}
		return nil
	}
	if ck.strictMismatch(l, r) {
		if l.Def == boolDef {
			ck.errorf(e.R.ExprPos(), "E0308", "mismatched types: expected `%s`, found `%s`", l, r)
			return nil
		}
		if isIntDef(l.Def) && isIntDef(r.Def) && l.Def != litIntDef && r.Def != litIntDef {
			ck.errorf(e.R.ExprPos(), "E0308", "mismatched types: expected `%s`, found `%s`", l, r)
		}
		ck.errorf(e.Pos, "E0277", "%s", opMismatchMsg(e.Op, l, r))
		return nil
	}
	if l.Def == boolDef {
		return l
	}
	if l.Def == litIntDef || l.Def == litFloatDef {
		return r
	}
	return l
}

// cmpTraits maps comparison operators to their std::cmp trait.
var cmpTraits = map[string]string{
	"==": "PartialEq", "!=": "PartialEq",
	"<": "PartialOrd", ">": "PartialOrd", "<=": "PartialOrd", ">=": "PartialOrd",
}

// opWithoutImpl returns the name of the left operand's type when it has no
// impl, derive, bound, or blanket impl of the operator's trait, so `a op b`
// cannot compile; else "". Comparisons see through matching references
// (`&A == &A` needs `A: PartialEq`).
func (ck *checker) opWithoutImpl(op string, l, r *Ty) string {
	mod, name := "ops", opTraits[op][0]
	cmp := false
	if c, ok := cmpTraits[op]; ok {
		mod, name = "cmp", c
		cmp = true
		for l.known() && l.Def == refDef && r.known() && r.Def == refDef {
			l, r = l.arg(0), r.arg(0)
		}
	}
	if name == "" {
		return ""
	}
	var tr *TraitDef
	ck.quiet(func() { tr, _ = ck.in.stdModule(mod).Types[name].(*TraitDef) })
	if tr != nil && l != nil {
		// Type parameter `T` (or `&T`/`&mut T` for arithmetic/bit ops) without
		// a matching trait bound or blanket impl.
		if l.K == TyParam && l.Name != "Self" && !ck.paramMayHaveOp(l.Name, tr) {
			return l.Name
		}
		if !cmp && l.known() && l.Def == refDef && l.arg(0) != nil && l.arg(0).K == TyParam && l.arg(0).Name != "Self" && !ck.paramMayHaveOp(l.arg(0).Name, tr) {
			return diagTypeName(l)
		}
	}
	if cmp && l.known() && r.known() {
		switch d := l.Def; {
		case d == fnItemDef || d == closureDef:
			return diagTypeName(l) // fn items and closures are never comparable
		case (d == arrayDef || d == sliceDef || d == vecDef || d == tupleDef || d == optionDef) && r.Def == d && (ck.fieldLacks(l, name) || tr != nil && ck.containerParamLacks(l, tr)):
			return diagTypeName(l)
		}
	}
	base, refDepth, refMut := l, 0, false
	if !cmp && l.known() && l.Def == refDef {
		refDepth, refMut, base = 1, l.Mut, l.arg(0)
	}
	if !base.known() || base.Def.Mod == nil || base.Def.Mod.Crate != ck.in.g.main {
		return ""
	}
	switch base.Def.Kind {
	case TDStruct, TDEnum, TDUnion:
	default:
		return ""
	}
	if tr == nil || (refDepth == 0 && base.Def.Derives[name]) {
		return ""
	}
	for _, i := range ck.in.g.blanketImpls {
		if i.Trait == tr && i.SelfDef == nil && ck.in.blanketApplies(i, l) {
			return ""
		}
	}
	for _, im := range base.Def.Impls {
		if im.Trait != tr || im.Item != nil && im.Item.Negative {
			continue
		}
		imDepth, imMut, ok := ck.implRefShape(im)
		if !ok {
			return "" // type alias SelfAST: leave alone
		}
		if imDepth != refDepth || (refDepth > 0 && imMut != refMut) {
			continue
		}
		if ck.implBoundsUnsatisfied(im, base) {
			continue
		}
		return ""
	}
	return diagTypeName(l)
}

// containerParamLacks reports whether a std container type contains a generic
// type parameter in scope that lacks tr (used for `==`/`<` comparisons, not
// `#[derive]` which adds bounds on type parameters).
func (ck *checker) containerParamLacks(t *Ty, tr *TraitDef) bool {
	if t == nil {
		return false
	}
	for t.known() && t.Def == refDef {
		t = t.arg(0)
	}
	if t == nil {
		return false
	}
	if t.K == TyParam {
		return t.Name != "Self" && !ck.paramMayHaveOp(t.Name, tr)
	}
	if !t.known() {
		return false
	}
	switch t.Def {
	case arrayDef, sliceDef, vecDef, tupleDef, optionDef:
		for _, a := range t.Args {
			if ck.containerParamLacks(a, tr) {
				return true
			}
		}
	}
	return false
}

// implBoundsUnsatisfied reports whether im's generic bounds require a trait on
// one of selfTy's type-parameter arguments that the argument does not have.
func (ck *checker) implBoundsUnsatisfied(im *Impl, selfTy *Ty) bool {
	if im.Item == nil || len(selfTy.Args) == 0 {
		return false
	}
	st := im.SelfAST
	for {
		rt, ok := st.(*syntax.RefType)
		if !ok {
			break
		}
		st = rt.Elem
	}
	pt, ok := st.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	if ga == nil {
		return false
	}
	var typeArgs []syntax.Type
	for _, a := range ga.Args {
		if a.Type != nil && a.AssocName == "" {
			typeArgs = append(typeArgs, a.Type)
		}
	}
	if len(typeArgs) != len(selfTy.Args) {
		return false
	}
	for i, ta := range typeArgs {
		arg := selfTy.Args[i]
		if arg == nil || arg.K != TyParam || arg.Name == "Self" {
			continue
		}
		apt, ok := ta.(*syntax.PathType)
		if !ok {
			continue
		}
		pname := bareParam(apt)
		if pname == "" {
			continue
		}
		for _, b := range paramBounds(&im.Item.Generics, pname) {
			if b.Maybe || b.Trait == nil {
				continue
			}
			var reqTr *TraitDef
			ck.quiet(func() { reqTr, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) })
			if reqTr != nil && !ck.paramMayHaveOp(arg.Name, reqTr) {
				return true
			}
		}
	}
	return false
}

// paramMayHaveOp is like paramMayHave but checks transitive supertraits
// (e.g. `FloatExt: NumExt: PartialOrd`), so operator bounds inherited
// through multi-level trait hierarchies are recognized.
func (ck *checker) paramMayHaveOp(name string, tr *TraitDef) bool {
	if ck.paramMayHave(name, tr) {
		return true
	}
	hasTrans := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var bt *TraitDef
			ck.quiet(func() { bt, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if bt == nil {
				return true
			}
			for _, s := range ck.allSupertraits(bt) {
				if s == tr {
					return true
				}
				if s.Item != nil {
					for _, sb := range s.Item.Supertraits {
						if sb.Trait == nil || sb.Maybe {
							continue
						}
						var st *TraitDef
						ck.quiet(func() { st, _ = ck.in.resolvePathIn(sb.Trait, nsType, s.Mod, nil).(*TraitDef) })
						if st == nil {
							return true
						}
					}
				}
			}
		}
		return false
	}
	for _, g := range ck.genericDecls {
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam && p.Name == name && hasTrans(p.Bounds) {
				return true
			}
		}
		for _, w := range g.Where {
			pt, simple := w.Type.(*syntax.PathType)
			simple = simple && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil
			if (!simple || pt.Path.Segments[0].Name == name) && hasTrans(w.Bounds) {
				return true
			}
		}
	}
	return false
}

func hasUserAssocConst(d *TypeDef, name string) bool {
	for _, im := range d.Impls {
		if _, ok := im.Consts[name]; ok {
			return true
		}
		if im.Trait != nil {
			if _, ok := im.Trait.Consts[name]; ok {
				return true
			}
		}
	}
	return false
}

// stdOpLacks reports whether the arithmetic or bit operator op certainly
// has no implementation for a left operand of std type l: std gives none
// to `()`, tuples, arrays, slices, Vec, Option, Result, Box, fn items,
// closures, raw pointers, to String except `+`, nor to references of these,
// of strings or of references to numbers (`&&i32 % 2`). A user crate may
// only add one with a local type as the right operand (or inside a `Box` or
// reference on the left), which is not judged.
func (ck *checker) stdOpLacks(op string, l, r *Ty) bool {
	if !l.known() || !r.known() || ck.localHead(r) {
		return false
	}
	d := l.Def
	switch {
	case d == refDef:
		in := l.arg(0)
		if !in.known() || ck.localHead(in) {
			return false
		}
		switch in.Def {
		case refDef:
			x := in.arg(0)
			return x.known() && scalarTy(x) && in.Def == refDef
		case strDef, stringDef, vecDef, tupleDef, arrayDef, sliceDef, optionDef, resultDef:
			return true
		}
		return false
	case d == stringDef:
		return op != "+"
	case d == boxDef:
		return !ck.localHead(l.arg(0))
	case d == tupleDef, d == arrayDef, d == sliceDef, d == vecDef, d == optionDef, d == resultDef,
		d == fnItemDef, d == closureDef, d == ptrDef:
		return true
	}
	return false
}

// localHead reports whether t, through references, is a type of the user
// crate or not known (either may carry user operator impls).
func (ck *checker) localHead(t *Ty) bool {
	for t.known() && t.Def == refDef {
		t = t.arg(0)
	}
	return !t.known() || t.K == TyParam || t.Def.Mod != nil && t.Def.Mod.Crate == ck.in.g.main
}

// opMismatchMsg is rustc's message for an arithmetic operator applied to
// operand types that have no implementation.
func opMismatchMsg(op string, l, r *Ty) string {
	switch op {
	case "+":
		return "cannot add `" + r.String() + "` to `" + l.String() + "`"
	case "-":
		return "cannot subtract `" + r.String() + "` from `" + l.String() + "`"
	case "*":
		return "cannot multiply `" + l.String() + "` by `" + r.String() + "`"
	case "/":
		return "cannot divide `" + l.String() + "` by `" + r.String() + "`"
	case "%":
		return "cannot calculate the remainder of `" + l.String() + "` divided by `" + r.String() + "`"
	}
	return "no implementation for `" + l.String() + " " + op + " " + r.String() + "`"
}

func (ck *checker) method(e *syntax.MethodCallExpr) *Ty {
	ck.noteStoreCall(e)
	ck.noteMapStoreTemp(e)
	placeMutFound := false
	if rt, m, why := ck.placeMutWhy(e.Recv); m >= 0 {
		placeMutFound = true
		owned := rt.known() && rt.Def != refDef
		viaRef := false
		// Autoderef through references (the last one decides, but a `&mut`
		// reached through a `&` reference stays shared), boxes, and overloaded Deref.
		for range 8 {
			if !rt.known() {
				break
			}
			if rt.Def == boxDef && len(rt.Args) == 1 && !ck.needsMutSelf(rt, e.Method) {
				rt = rt.arg(0)
				continue
			}
			if rt.Def == refDef {
				if sharedRefImplsMutMethod(rt, e.Method) && m == 1 && !viaRef {
					ck.noteMutUse(e.Recv)
					rt = nil
					break
				}
				if rt.Mut && !(m == 0 && isSharedMutReason(why)) {
					m, why = 1, mutBinding
				} else {
					m, why = 0, mutBehindRef
				}
				viaRef = true
				rt = rt.arg(0)
				continue
			}
			if ck.needsMutSelf(rt, e.Method) || ck.hasOwnMethod(rt, e.Method) {
				break
			}
			if target, canMut, overloaded := ck.derefTargetTy(rt); overloaded && target.known() {
				if !canMut {
					m, why = 0, mutDerefOnly
					viaRef = true
				}
				rt = target
				continue
			}
			break
		}
		if !viaRef && !ck.certainlySharedSelf(rt, e.Method) {
			ck.noteMutUse(e.Recv)
		}
		if ck.needsMutSelf(rt, e.Method) || optionNeedsMutSelf(rt, e.Method) {
			if m == 0 {
				if viaRef {
					ck.errorf(startPos(e.Recv), "E0596", "cannot borrow `*%s` as mutable, as it is behind a `&` reference", exprText(e.Recv))
				} else {
					ck.errorf(startPos(e.Recv), "E0596", "cannot borrow `%s` as mutable, as it is not declared as mutable", exprText(e.Recv))
				}
			}
			savedCurArgs := ck.flow.currentArgs
			ck.flow.currentArgs = e.Args
			if owned {
				i, p := ck.placePath(e.Recv)
				ck.access(i, p, accMut, startPos(e.Recv))
				ck.noteClosureMut(i, startPos(e.Recv), true)
			} else if viaRef && m == 1 {
				if i, p := ck.placePath(e.Recv); i >= 0 {
					ck.access(i, append(slices.Clone(p), "*"), accMut, startPos(e.Recv))
					ck.noteClosureMut(i, startPos(e.Recv), true)
				}
			}
			ck.flow.currentArgs = savedCurArgs
		}
	}
	if i, _ := ck.placePath(e.Recv); i >= 0 {
		ck.flow.borrowRead = borrowUnlessScalar // autoref; Copy scalars are used by value
	}
	ck.markValueBlock(e.Recv)
	recv := ck.expr(e.Recv)
	ck.checkMethodPrivacy(e, recv)
	if !placeMutFound {
		ck.checkRvalueMutMethod(e, recv)
	}
	ck.danglingTemp(e, recv, ck.argDepth > 0)
	ck.checkMethodClosureNeverRet(e, recv)
	ck.checkAnyMethodOutlives(e, recv)
	ck.flow.borrowRead = borrowNone
	if isNever(recv) && !traitProvidedUniversal[e.Method] && universalTable[e.Method] == nil && universalExtra[e.Method] == nil && !ck.in.g.userMethods[e.Method] {
		// `break.push(1)`: `!` has only the methods of the traits it implements.
		ck.errorf(e.Pos, "E0599", "no method named `%s` found for type `!` in the current scope", e.Method)
		ck.callArgs(e.Args, func(_ int, a syntax.Expr) { ck.expr(a) })
		return nil
	}
	if fnTraitCalls[e.Method] && ck.fnBoundParam(stripRefs(recv)) && !ck.in.g.userMethods[e.Method] && !ck.blanketProvides(e.Method) && !ck.anyFeature() {
		ck.errorf(e.Pos, "E0658", "use of unstable library feature `fn_traits`")
	}
	ck.checkHasherUnstableCall(e, recv)
	if ck.consumesSelf(recv, e.Method) || ck.consumesSelfExtra(recv, e.Method) {
		ck.noteMove(e.Recv) // `self` by value: the receiver is moved
	} else {
		ck.checkDerefConsumesSelf(e, recv)
	}
	ck.genericArgs(e.Turbo)
	recvLoanID := ck.holdMethodRecvLoans(e, recv)
	ck.checkMethodImplicitMutReborrowAccess(e, recv)
	ck.reachOperands(e.Pos, "unreachable call", e.Args, func(argIdx int, a syntax.Expr) {
		savedNoCoerce, savedHints := ck.closureNoCoerce, ck.closureParamHints
		if cl, ok := unparenExpr(a).(*syntax.ClosureExpr); ok {
			if (e.Method == "map" || e.Method == "filter_map") && len(e.Args) == 1 && cl.Ret == nil {
				ck.closureNoCoerce = true
			}
			if hints := ck.methodClosureHints(e, recv, argIdx); hints != nil {
				ck.closureParamHints = hints
			}
		}
		ck.expr(a)
		ck.closureNoCoerce, ck.closureParamHints = savedNoCoerce, savedHints
		ck.noteMove(a)
	})
	ck.releaseLoans(recvLoanID)
	ck.noteMethodOutParamLoans(e, recv)
	ck.checkLoopStoredMutBorrow(e)
	ck.checkSelfLifetimeLockMethod(e, recv)
	ck.checkClosureMethodPushE0521(e)
	ck.checkMethodStaticDynE0521(e, recv)
	ck.patternArgs(e, recv)
	ck.turboForced(e)
	ck.noteCellSetEscape(e)
	ck.noteChannelSendEscape(e)
	ck.checkMethodImpliedStatic(e)
	ck.elemBounds(e, recv)
	ck.stdClosureArgs(e, recv)
	ck.stdUnsafeMethod(e, recv)
	ck.stdDeprecatedMethod(e, recv)
	ck.checkUnsafeMethodExtra(e, recv, derefBase(recv))
	if rb := derefBase(recv); rb.known() {
		recvMut := ck.needsMutSelf(rb, e.Method)
		ck.recvConflicts(e, recvMut, !recvMut && (ck.refSelfMethod(rb, e.Method) || ck.stdSharedSelfMethod(rb, e.Method)))
		if recvMut || e.Method == "clone_from" {
			ck.indexMutConflicts(e.Recv)
		}
	}
	if e.Method == "push" && len(e.Args) == 1 {
		if i := ck.varIdx(e.Recv); i >= 0 && ck.vars[i].pending != nil && ck.vars[i].ty.known() && ck.vars[i].ty.Def == vecDef {
			// `let mut x = Vec::new(); ...; x.push(v)`: v's type is x's
			// element type from the start (rustc infers it statically).
			if at := ck.exprTys[e.Args[0]]; at.known() && at.Def != litIntDef && at.Def != litFloatDef && at.Def != fnItemDef && at.Def != closureDef && !mentionsParam(at, 0) {
				t := defTy(vecDef, at)
				ck.vars[i].pending.Inferred = t
				ck.vars[i].ty = t
				recv = t
			}
			ck.vars[i].pending = nil
		}
	}
	b := derefBase(recv)
	// A reference receiver implements Clone, ToOwned, comparisons, ... itself.
	viaRef := recv.known() && recv.Def == refDef && (traitProvidedUniversal[e.Method] || e.Method == "to_owned" || e.Method == "clone_from")
	if b != nil && b.K == TyParam && !viaRef && ck.paramLacksMethod(b.Name, e.Method) {
		ck.errorf(e.Pos, "E0599", "no method named `%s` found for type parameter `%s` in the current scope", e.Method, b.Name)
		return nil
	}
	e.DynRecv = b != nil && b.K == TyDyn
	if e.DynRecv && len(b.TraitArgs) > 0 {
		e.DynArgs = b.TraitArgs
	}
	if e.DynRecv && !viaRef && (ck.dynLacksMethod(b, e.Method) || ck.dynLacksMethodStrict(recv, b, e.Method)) {
		ck.errorf(e.Pos, "E0599", "no method named `%s` found for `%s` in the current scope", e.Method, rustTypeName(recv))
		return nil
	}
	if ck.checkExtraMethodE0599(e, recv, b) {
		return nil
	}
	ck.ambiguousMethod(e, recv)
	ck.checkMethodArityExtra(e, recv, b)
	if !b.known() {
		if t := ck.collectTurboTy(e); t != nil {
			return t
		}
		if b != nil && b.K == TyParam {
			return ck.paramMethodRetTy(b.Name, e.Method)
		}
		return nil
	}
	if b.Def == tupleDef && len(b.Args) == 0 && !unitMethods[e.Method] && !traitProvidedUniversal[e.Method] && universalTable[e.Method] == nil && universalExtra[e.Method] == nil && !ck.userMayProvide([]*TypeDef{tupleDef}, e.Method) {
		ck.errorf(e.Pos, "E0599", "no method named `%s` found for unit type `()` in the current scope", e.Method)
		return nil
	}
	d := b.Def
	// `(&T).clone()` clones the reference, and a where clause on a concrete
	// or projected type may supply the trait in scope: the trait-provided
	// universal methods are then not judged.
	unsure := traitProvidedUniversal[e.Method] && (recv.known() && recv.Def == refDef || ck.whereBoundsConcrete())
	// An untyped literal is judged only when it is the receiver itself:
	// a reference to it has the methods of `&T` (Deref, ...).
	litRef := d == litIntDef && recv.Def != litIntDef
	stdMissing := func() bool {
		ck.methodProbe = true
		defer func() { ck.methodProbe = false }()
		if ck.isOsStrMethod(d, e.Method) {
			return false
		}
		return ck.stdMissingMethod(d, e.Method)
	}
	if r := stripRefs(recv); !unsure && !litRef && r.known() && r.Def == d && (ck.missingMethod(d, e.Method) || stdMissing()) {
		ck.errorf(e.Pos, "E0599", "no method named `%s` found for %s `%s` in the current scope", e.Method, kindWord(d), d.Name)
		return nil
	}
	// No scalar implements AsRef/AsMut (`0u8.as_ref()`).
	if r := stripRefs(recv); (e.Method == "as_ref" || e.Method == "as_mut") && r.known() && r.Def == d && d != litIntDef && d != litFloatDef &&
		(isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef) && !ck.in.g.userMethods[e.Method] {
		ck.errorf(e.Pos, "E0599", "no method named `%s` found for type `%s` in the current scope", e.Method, d.Name)
		return nil
	}
	// Option::cloned/copied (and Result's) exist only for a reference
	// payload.
	if r := stripRefs(recv); (e.Method == "cloned" || e.Method == "copied") && r.known() && r.Def == d &&
		(d == optionDef || d == resultDef) && !ck.in.g.userMethods[e.Method] {
		if p := r.arg(0); (p.known() && p.Def != refDef && p.Def != litIntDef && p.Def != litFloatDef) || (p != nil && p.K == TyParam) {
			ck.errorf(e.Pos, "E0599", "no method named `%s` found for %s `%s` in the current scope", e.Method, kindWord(d), diagTypeName(r))
			return nil
		}
	}
	// Calling a closure or fn through its Fn trait method needs `fn_traits`.
	if fnTraitCalls[e.Method] && (d == closureDef || d == fnItemDef || d == fnPtrDef) && !ck.blanketProvides(e.Method) && !ck.anyFeature() {
		ck.errorf(e.Pos, "E0658", "use of unstable library feature `fn_traits`")
	}
	if r := stripRefs(recv); r.known() && r.Def == d && (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion) {
		refs := 0
		for t := recv; t.known() && t.Def == refDef && refs < 8; t = t.arg(0) {
			refs++
		}
		if ck.unreachableSelf(d, refs, e.Method) {
			ck.errorf(e.Pos, "E0599", "no method named `%s` found for %s `%s` in the current scope", e.Method, kindWord(d), diagTypeName(r))
			return nil
		}
	}
	if ck.traitOutOfScope(recv, d, e.Method) {
		kind, name := kindWord(d), rustTypeName(recv)
		if recv.known() && recv.Def == refDef {
			kind = "reference"
		}
		ck.errorf(e.Pos, "E0599", "no method named `%s` found for %s `%s` in the current scope", e.Method, kind, name)
		return nil
	}
	if ck.constCtx != "" && recv.known() && stripRefs(recv).Def == d && d.Mod != nil && d.Mod.Crate == ck.in.g.main {
		for _, im := range d.Impls {
			if f, ok := im.Fns[e.Method]; ok && im.Trait == nil && !f.Item.Sig.Const {
				ck.errorf(e.Pos, "E0015", "cannot call non-const method `%s::%s` in %s", d.Name, e.Method, ck.constCtx)
			}
		}
	}
	if d.Kind == TDNative && d.Name == "Pin" && e.Method == "get_mut" && len(e.Args) == 0 {
		if inner := b.arg(0); inner.known() && inner.Def == refDef {
			if c := ck.unpinCulprit(inner.arg(0)); c != nil {
				ck.unpinErr(e.Pos, c)
			}
		}
	}
	if d.Kind == TDNative && d.Name == "Mutex" && e.Method == "lock" && len(e.Args) == 0 {
		return defTy(resultDef, defTy(nativeDefs["MutexGuard"], b.arg(0)), nil)
	}
	if d.Kind == TDNative && (d.Name == "BTreeMap" || d.Name == "HashMap") && e.Method == "get" && len(e.Args) == 1 && len(b.Args) == 2 && b.Args[1] != nil {
		return defTy(optionDef, defTy(refDef, b.Args[1]))
	}
	if (d == optionDef || d == resultDef) && (e.Method == "unwrap" || e.Method == "expect") && len(b.Args) > 0 && b.Args[0] != nil {
		return b.Args[0]
	}
	if d == optionDef && (e.Method == "cloned" || e.Method == "copied") && len(e.Args) == 0 {
		return defTy(optionDef, stripRefs(b.arg(0)))
	}
	if d == optionDef && e.Method == "unwrap_or_default" && len(e.Args) == 0 && b.arg(0) != nil {
		if ck.fieldLacks(b.arg(0), "Default") {
			ck.errorf(e.Pos, "E0277", "the trait bound `%s: Default` is not satisfied", diagTypeName(b.arg(0)))
		}
		return b.arg(0)
	}
	if e.Method == "collect" && len(e.Args) == 0 && e.Turbo != nil && !e.Turbo.Paren {
		for _, a := range e.Turbo.Args {
			if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
				ck.checkCollectTarget(e, ck.resolve(a.Type))
				break
			}
		}
	}
	ck.methodTurbofish(e, recv)
	ck.checkMethodCallBounds(e, recv, b)
	if e.Turbo != nil && recv.known() && stripRefs(recv).Def == d && d.Mod != nil && d.Mod.Crate == ck.in.g.main {
		for _, im := range d.Impls {
			if f, ok := im.Fns[e.Method]; ok && im.Trait == nil {
				if forced := ck.forcedOuterRefs(typeParamNames(&f.Item.Sig.Generics), e.Turbo); forced != nil {
					for i, prm := range f.Item.Sig.Params {
						if i < len(e.Args) {
							ck.forcedBorrow(forced, prm.Type, e.Args[i])
						}
					}
				}
				break
			}
		}
	}
	if recv.known() && stripRefs(recv).Def == d && d.Mod != nil && d.Mod.Crate == ck.in.g.main {
		// Bounds of an inherent method's own type parameters (one impl
		// defining it: several would leave the choice to the receiver's
		// type arguments).
		var fd *FnDef
		n := 0
		for _, im := range d.Impls {
			if f, ok := im.Fns[e.Method]; ok && im.Trait == nil {
				fd = f
				n++
			}
		}
		if n == 1 && len(fd.Item.Sig.Params) == len(e.Args) {
			args := make([]*Ty, len(e.Args))
			for i, a := range e.Args {
				args[i] = ck.exprTys[a]
			}
			ck.argBounds(fd, e, e.Args, args, e.Turbo)
		}
		if recv.Def == d && len(recv.Args) > 0 && ck.methodBoundsUnmet(d, recv, e.Method, n == 1, fd) {
			ck.errorf(e.Pos, "E0599", "the method `%s` exists for %s `%s`, but its trait bounds were not satisfied", e.Method, kindWord(d), diagTypeName(recv))
			return nil
		}
	}
	native := d.Kind == TDPrim || d == stringDef || d == vecDef
	if !native {
		return nil
	}
	switch e.Method {
	case "len", "count_ones", "count_zeros", "leading_zeros", "trailing_zeros":
		if d == stringDef || d == strDef || d == vecDef || d == sliceDef || d == arrayDef {
			return usizeTy
		}
	case "is_empty", "contains", "starts_with", "ends_with", "is_ascii", "is_alphabetic", "is_numeric", "is_alphanumeric", "is_whitespace":
		if d == stringDef || d == strDef || d == vecDef || d == sliceDef || d == arrayDef || d == charDef {
			return boolTy
		}
	case "to_string", "to_uppercase", "to_lowercase", "repeat":
		if d == stringDef || d == strDef || (e.Method == "to_string" && scalarTy(b)) {
			return stringTy
		}
	case "to_owned":
		if d == strDef {
			return stringTy
		}
	case "as_str":
		if d == stringDef {
			return defTy(refDef, defTy(strDef))
		}
	case "as_os_str":
		if (d == stringDef || d == strDef) && ck.isOsStrMethod(d, e.Method) {
			return defTy(refDef, defTy(strDef))
		}
	case "to_str":
		if (d == stringDef || d == strDef) && ck.isOsStrMethod(d, e.Method) {
			return defTy(optionDef, defTy(refDef, defTy(strDef)))
		}
	case "to_os_string", "into_os_string":
		if (d == stringDef || d == strDef) && ck.isOsStrMethod(d, e.Method) {
			return stringTy
		}
	case "into_string":
		if d == stringDef && ck.isOsStrMethod(d, e.Method) {
			return defTy(resultDef, stringTy, stringTy)
		}
	case "into_vec":
		if d == stringDef && ck.isOsStrMethod(d, e.Method) {
			return defTy(vecDef, defTy(intDefs[U8]))
		}
	case "push", "push_str", "clear", "insert", "truncate", "sort", "reverse":
		if d == stringDef || d == vecDef {
			return unitTy
		}
	}
	return nil
}

// mentionsParam reports whether t contains a type parameter or an unknown
// part, so it cannot be recorded as a concrete type.
func mentionsParam(t *Ty, depth int) bool {
	if t == nil || t.K != TyDef || depth > 16 {
		return true
	}
	for _, a := range t.Args {
		if mentionsParam(a, depth+1) {
			return true
		}
	}
	return false
}

// stripRefs removes references (not Box: Box has methods of its own).
func stripRefs(t *Ty) *Ty {
	for range 8 {
		if !t.known() || t.Def != refDef {
			return t
		}
		t = t.arg(0)
	}
	return nil
}

func kindWord(d *TypeDef) string {
	switch d.Kind {
	case TDEnum:
		return "enum"
	case TDUnion:
		return "union"
	case TDPrim:
		if d != vecDef && d != stringDef {
			return "type"
		}
	}
	return "struct"
}

// deriveMethods lists the methods each std derive provides.
var deriveMethods = map[string][]string{
	"Clone":      {"clone", "clone_from", "to_owned"},
	"Copy":       nil,
	"Debug":      {"fmt"},
	"Default":    nil,
	"PartialEq":  {"eq", "ne"},
	"Eq":         {"assert_receiver_is_total_eq"},
	"PartialOrd": {"partial_cmp", "lt", "le", "gt", "ge"},
	"Ord":        {"cmp", "max", "min", "clamp"},
	"Hash":       {"hash"},
}

// traitProvidedUniversal are universal methods that exist only when the
// type implements a std trait (Clone, PartialEq, PartialOrd, Ord, Hash,
// Display): for user ADTs their derives and impls decide.
var traitProvidedUniversal = map[string]bool{
	"clone": true, "clone_from": true, "eq": true, "ne": true,
	"partial_cmp": true, "lt": true, "le": true, "gt": true, "ge": true,
	"cmp": true, "max": true, "min": true, "clamp": true, "hash": true,
	"to_string": true,
}

// whereBoundsConcrete reports whether an enclosing where clause bounds a
// type that is not a bare generic parameter (`S: Clone`,
// `<S as Tr<Q>>::T: Clone`): such bounds are assumed in the item's body.
func (ck *checker) whereBoundsConcrete() bool {
	for _, g := range ck.genericDecls {
		for _, w := range g.Where {
			pt, ok := w.Type.(*syntax.PathType)
			if !ok || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 || !ck.isGeneric(pt.Path.Segments[0].Name) {
				return true
			}
		}
	}
	return false
}

// missingMethod reports whether a user ADT certainly has no method name:
// none of its impls, the defaults and supertraits of the traits it
// implements, blanket impls, derives, or the universal methods provide it.
// Any std trait impl, unknown derive or impl on a reference makes the
// answer unknown (false).
func (ck *checker) missingMethod(d *TypeDef, name string) bool {
	in := ck.in
	if d.Kind != TDStruct && d.Kind != TDEnum && d.Kind != TDUnion || d.Mod == nil || d.Mod.Crate != in.g.main {
		return false
	}
	if universalTable[name] != nil && !traitProvidedUniversal[name] || d.hasRefImpls || d.hasUnresolvedTraitImpl {
		return false
	}
	for k := range d.Derives {
		ms, known := deriveMethods[k]
		if !known {
			return false
		}
		for _, m := range ms {
			if m == name {
				return false
			}
		}
	}
	for _, im := range d.Impls {
		if _, ok := im.Fns[name]; ok {
			return false
		}
		if im.Trait == nil {
			continue
		}
		if im.Trait.Mod == nil || im.Trait.Mod.Crate != in.g.main || in.traitDefaultFn(im.Trait, name) != nil {
			return false
		}
		for _, s := range in.supertraits(im.Trait) {
			if s.Mod == nil || s.Mod.Crate != in.g.main {
				return false
			}
		}
	}
	for _, bi := range in.g.blanketImpls {
		if _, ok := bi.Fns[name]; ok {
			return false
		}
		if bi.Trait != nil && (bi.Trait.Mod == nil || bi.Trait.Mod.Crate != in.g.main || in.traitDefaultFn(bi.Trait, name) != nil) {
			return false
		}
	}
	return true
}

// traitOutOfScope reports a method call on a user ADT (through references)
// whose method only traits provide, none of them in scope: rustc
// only considers the traits declared or imported in the current scope
// (and the trait of an enclosing impl or trait definition).
func (ck *checker) traitOutOfScope(recv *Ty, d *TypeDef, name string) bool {
	in := ck.in
	if d.Kind != TDStruct && d.Kind != TDEnum && d.Kind != TDUnion || d.Mod == nil || d.Mod.Crate != in.g.main || d.hasRefImpls {
		return false
	}
	for t := recv; t.known() && t.Def != d; t = t.arg(0) {
		switch {
		case t.Def == refDef:
		default:
			return false
		}
	}
	if universalTable[name] != nil || universalExtra[name] != nil {
		return false
	}
	for k := range d.Derives {
		for _, m := range deriveMethods[k] {
			if m == name {
				return false
			}
		}
	}
	var providers []*TraitDef
	for _, im := range d.Impls {
		_, own := im.Fns[name]
		switch {
		case im.Trait == nil && own:
			return false // inherent
		case im.Trait != nil && (own || in.traitDefaultFn(im.Trait, name) != nil):
			providers = append(providers, im.Trait)
		}
	}
	for _, bi := range in.g.blanketImpls {
		if bi.Trait == nil {
			continue
		}
		if _, own := bi.Fns[name]; own || in.traitDefaultFn(bi.Trait, name) != nil {
			providers = append(providers, bi.Trait)
		}
	}
	if len(providers) == 0 {
		return false
	}
	for _, td := range providers {
		if ck.traitInScope(td) {
			return false
		}
	}
	return true
}

// traitInScope reports whether trait td's methods may be called in the
// current scope: it is named there (declared, imported, glob-imported or
// in the prelude), imported under another name or `as _`, or it is the
// trait of the enclosing impl or trait definition.
func (ck *checker) traitInScope(td *TraitDef) bool {
	in := ck.in
	if ck.scopeTrait != nil && (ck.scopeTrait == td || slices.Contains(in.supertraits(ck.scopeTrait), td)) {
		return true
	}
	if in.lookupName(ck.mod, td.Name, nsType) == any(td) {
		return true
	}
	for _, u := range in.g.uses {
		if u.glob || u.rename == "" {
			continue
		}
		visible := false
		for m := ck.mod; m != nil; m = m.Parent {
			if u.mod == m {
				visible = true
				break
			}
			if !m.isBlock {
				break
			}
		}
		if !visible {
			continue
		}
		var ent any
		ck.quiet(func() { ent = in.resolveImport(&importRef{Path: u.path, From: u.mod}, nsType) })
		if ent == any(td) {
			return true
		}
	}
	return false
}

func (ck *checker) index(e *syntax.IndexExpr) *Ty {
	ck.checkMoveAccess(e.Index)
	x, i := derefBase(ck.projBase(e, e.X)), ck.expr(e.Index)
	ck.checkSliceIndexInvalidation(e)
	ck.noteMove(e.Index)
	if ck.checkIndexNonIndexableExtra(e, x) {
		return nil
	}
	if _, ok := unparenExpr(e.Index).(*syntax.RangeExpr); ok && x.known() {
		// `v[a..b]` is the unsized `[T]` (or `str`) the range selects.
		switch x.Def {
		case arrayDef, sliceDef, vecDef:
			return defTy(sliceDef, x.arg(0))
		case strDef, stringDef:
			return defTy(strDef)
		}
		return nil
	}
	if x.known() {
		switch d := x.Def; {
		case d.Kind == TDNative && (d.Name == "HashMap" || d.Name == "BTreeMap") && len(x.Args) == 2:
			return x.Args[1]
		case d.Kind == TDNative && d.Name == "VecDeque" && len(x.Args) == 1 && i.known() && isIntDef(i.Def):
			return x.Args[0]
		case d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum):
			return ck.userIndexOutput(x)
		}
	}
	if !x.known() || !i.known() {
		return nil
	}
	at := startPos(e.Index) // rustc points at the index expression
	if !isIntDef(i.Def) {
		if (x.Def == arrayDef || x.Def == sliceDef || x.Def == vecDef) && (i.Def == refDef || i.Def == boolDef || i.Def == charDef || i.Def == strDef || i.Def == stringDef || isFloatDef(i.Def)) {
			ck.errorf(at, "E0277", "the type `[%s]` cannot be indexed by `%s`", diagTypeName(x.arg(0)), diagTypeName(i))
		}
		return nil
	}
	switch x.Def {
	case arrayDef, sliceDef, vecDef:
		if u, ok := unparenExpr(e.Index).(*syntax.UnaryExpr); ok && u.Op == "-" && (i.Def == litIntDef || i.Def.IntK.Signed()) {
			if _, lit := unparenExpr(u.X).(*syntax.LitExpr); lit {
				ck.errorf(at, "", "negative integers cannot be used to index on a `%s`", diagTypeName(x))
				return x.arg(0)
			}
		}
		if i.Def != litIntDef && i.Def != intDefs[Usize] {
			// Std's own Index impls take usize; none can be added for these
			// std types (orphan rules).
			ck.errorf(at, "E0277", "the type `[%s]` cannot be indexed by `%s`", diagTypeName(x.arg(0)), i)
		}
		return x.arg(0)
	case strDef, stringDef:
		ck.errorf(at, "E0277", "the type `str` cannot be indexed by `%s`", i)
	}
	return nil
}

// userIndexOutput returns `<X as Index<_>>::Output` for user type x when x
// has exactly one `impl Index`, whose self type names its parameters in
// order (`impl<T> Index<usize> for MyVec<T>`), or nil.
func (ck *checker) userIndexOutput(x *Ty) *Ty {
	var found *Impl
	for _, im := range x.Def.Impls {
		if im.Trait == nil || im.Trait.Name != "Index" || im.Trait.Mod == nil || im.Trait.Mod.Crate != ck.in.g.std {
			continue
		}
		if found != nil {
			return nil // several Index impls: the key type selects one
		}
		found = im
	}
	if found == nil {
		return nil
	}
	out, ok := found.Types["Output"]
	if !ok {
		return nil
	}
	env := map[string]*Ty{}
	if len(found.Params) > 0 {
		pt, ok := found.SelfAST.(*syntax.PathType)
		if !ok || len(pt.Path.Segments) == 0 {
			return nil
		}
		ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
		if ga == nil || len(ga.Args) != len(x.Args) {
			return nil
		}
		for k, a := range ga.Args {
			apt, ok := a.Type.(*syntax.PathType)
			if !ok || len(apt.Path.Segments) != 1 {
				return nil
			}
			env[apt.Path.Segments[0].Name] = x.Args[k]
		}
		for _, p := range found.Params {
			if env[p] == nil {
				return nil
			}
		}
	}
	var t *Ty
	ck.quiet(func() { t = ck.in.resolveTyIn(out, found.Mod, env, nil) })
	if !t.known() {
		return nil
	}
	return t
}

func (ck *checker) ifExpr(e *syntax.IfExpr) *Ty {
	mark := len(ck.vars)
	moves := ck.cond(e.Cond)
	var th, el *Ty
	var join2 branchJoin
	facts := ck.boolInits[unparenExpr(e.Cond)]
	assume := func(set map[int]bool) {
		for i := range set {
			if i < len(ck.vars) {
				ck.vars[i].uninit = false
			}
		}
	}
	_, thInits, thMaybe, thAll := ck.branchInits(func() {
		ck.flow.pending = append(ck.flow.pending, moves...)
		assume(facts[0]) // the condition held: its true-outcome assignments ran
		var scrutLoanID int
		if le, ok := unparenExpr(e.Cond).(*syntax.LetExpr); ok {
			scrutLoanID = ck.holdScrutDropLoans(le.X)
		}
		th = ck.block(e.Then)
		ck.releaseLoans(scrutLoanID)
	})
	ck.popVars(mark)
	if e.Else == nil {
		join2.add(thInits, thAll)
		if !thAll { // a diverging `then` does not reach the join
			ck.setMaybe(thMaybe)
		}
		join2.add(facts[1], false) // the implicit `else`
		if join2.seen {
			for i := range join2.set {
				ck.vars[i].uninit = false
			}
		}
		unit, judged := ck.ifCtx[e]
		if judged && th.known() && th.K != TyNever && !isUnitTy(th) {
			if unit {
				ck.errorf(tailPos(e.Then), "E0308", "mismatched types: expected `()`, found `%s`", diagTypeName(th))
			} else {
				ck.errorf(e.Pos, "E0317", "`if` may be missing an `else` clause: expected `%s`, found `()`", diagTypeName(th))
				return nil
			}
		}
		return unitTy
	}
	_, elInits, elMaybe, elAll := ck.branchInits(func() {
		assume(facts[1])
		el = ck.expr(e.Else)
	})
	if ck.flow.closure > 0 {
		ck.noteClosureIfMutRefMove(e.Then)
		ck.noteClosureIfMutRefMove(e.Else)
	}
	join2.add(thInits, thAll)
	join2.add(elInits, elAll)
	ck.applyInits(&join2, []map[int]bool{thInits, elInits})
	if !thAll {
		ck.setMaybe(thMaybe)
	}
	if !elAll {
		ck.setMaybe(elMaybe)
	}
	if ck.strictMismatch(th, el) {
		ck.errorf(tailPos(e.Else), "E0308", "`if` and `else` have incompatible types: `%s` and `%s`", th, el)
		return nil
	}
	return join(th, el)
}

// noteIfCtx records the expectation of e when it is an `if` without
// `else` (see checker.ifCtx).
func (ck *checker) noteIfCtx(e syntax.Expr, unit bool) {
	ie, ok := unparenExpr(e).(*syntax.IfExpr)
	for ok && ie.Else != nil {
		ie, ok = unparenExpr(ie.Else).(*syntax.IfExpr)
	}
	if ok && ie.Else == nil {
		if ck.ifCtx == nil {
			ck.ifCtx = map[*syntax.IfExpr]bool{}
		}
		ck.ifCtx[ie] = unit
	}
}

func (ck *checker) match(e *syntax.MatchExpr) *Ty {
	ck.unreachableArms(e)
	_, bare := e.X.(*syntax.PathExpr)
	allWild := bare
	for _, arm := range e.Arms {
		if !wildOnly(arm.Pat) {
			allWild = false
		}
	}
	ck.flow.placeOnly = allWild // `match x { _ => .. }` does not read x
	ck.flow.scrutRead = bare
	ck.flow.scrutAt = syntax.Pos{}
	for _, arm := range e.Arms {
		if at := ck.lastBindPos(arm.Pat); at.Line > 0 {
			ck.flow.scrutAt = at
			break
		}
	}
	var pats []syntax.Pat
	for _, arm := range e.Arms {
		if ck.in.cfgAttrs(arm.Attrs) {
			pats = append(pats, arm.Pat)
		}
	}
	parts := ck.scrutParts(e.X, pats...)
	ck.flow.partsRead = parts >= 0
	ck.markValueBlock(e.X) // the scrutinee's value is used
	x := ck.expr(e.X)
	ck.flow.partsRead = false
	if parts >= 0 {
		for _, p := range pats {
			ck.accessParts(parts, p)
		}
	}
	ck.flow.scrutRead = false
	ck.flow.placeOnly = false
	res := neverTy
	errs := len(ck.errs)
	reportedRefMove := false
	var armJoin branchJoin
	var armInits []map[int]bool
	var armMaybe []map[int]bool
	for armIdx, arm := range e.Arms {
		if !ck.in.cfgAttrs(arm.Attrs) {
			continue
		}
		mark := len(ck.vars)
		if si := ck.varIdx(unparenExpr(e.X)); si >= 0 && !ck.flow.unreachable {
			// An earlier arm's guard moved the scrutinee: a binding of this
			// arm reads it (rustc reports at the first binding).
			if _, gone := ck.flow.moved[si]; gone {
				var bs []patBind
				ck.patBinds(arm.Pat, &bs)
				if len(bs) > 0 {
					ck.errorf(bs[0].pos, "E0382", "use of moved value: `%s`", ck.vars[si].name)
				} else if isMutRefTy(ck.vars[si].ty) && patHasRefPat(arm.Pat) {
					ck.errorf(startPos(e.X), "E0382", "use of moved value: `%s`", ck.vars[si].name)
				}
			}
		}
		ck.immutScrut, ck.scrutVar = ck.immutPlaceName(e.X), ck.mutRoot(e.X)+1
		ck.patT(arm.Pat, x)
		ck.checkSlicePatTree(arm.Pat, x)
		ck.immutScrut, ck.scrutVar = "", 0
		ck.noteRefBindings(arm.Pat, e.X, mark)
		ck.notePatBorrowExtra(arm.Pat, e.X, mark, false)
		ck.notePatRefMutClosure(arm.Pat, e.X)
		ck.noteMatchRefLoans(arm.Pat, e.X, mark)
		ck.noteMatchArrayElemLoans(e.X, arm.Pat, mark)
		ck.noteMatchTempRefBindings(e.X, arm.Pat, mark)
		if arm.Guard != nil {
			for i := mark; i < len(ck.vars); i++ {
				ck.vars[i].guardedArm = true
			}
		}
		ck.staticPatLoans(e.X, arm.Pat)
		if !reportedRefMove {
			reportedRefMove = ck.checkPatIndexArrayMove(arm.Pat, e.X, x)
		}
		if !reportedRefMove {
			reportedRefMove = ck.patMoveOutOfRef(e.X, arm.Pat, mark)
		}
		if !reportedRefMove {
			reportedRefMove = ck.patRefChecks(arm.Pat, x, startPos(e.X), ck.behindRef(e.X), ck.placeBehindShared(e.X))
		}
		ck.mutUnderImplicitRef(e.X, x, arm.Pat, mark, reportedRefMove)
		ck.patNames(arm.Pat)
		moves := ck.patternMove(e.X, x, arm.Pat, mark)
		var t *Ty
		// A guard runs whenever its pattern matches, true or not: the moves
		// it makes of locals declared before the arm reach its body, the
		// later arms and the code after the match.
		var guardMoves []moveAt
		markMoved := func() {
			for _, m := range guardMoves {
				if m.idx < mark {
					ck.flow.moved[m.idx] = m.pos
				}
			}
		}
		_, inits, maybe, all := ck.branchInits(func() {
			ck.flow.pending = append(ck.flow.pending, moves...)
			if arm.Guard != nil {
				ck.checkMatchGuardMut(e, armIdx)
				// A guard may not move the arm's bindings or the scrutinee.
				saved := ck.guardVars
				ck.guardVars = [2]int{mark, len(ck.vars)}
				ck.guardScrut = ck.varIdx(unparenExpr(e.X)) + 1
				guardMoves = ck.cut(func() { ck.cond(arm.Guard) })
				ck.checkIfLetGuardRefEscape(arm, mark, ck.guardVars[1])
				ck.guardVars, ck.guardScrut = saved, 0
				if ck.flow.moved != nil {
					markMoved()
				}
				if or, ok := arm.Pat.(*syntax.OrPat); ok && len(or.Alts) > 1 {
					// The guard runs again for a later alternative.
					for _, m := range guardMoves {
						if m.idx < mark {
							ck.errorf(m.pos, "E0382", "use of moved value: `%s`", ck.vars[m.idx].name)
						}
					}
				}
			}
			scrutLoanID := ck.holdScrutDropLoans(e.X)
			t = ck.expr(arm.Body)
			ck.releaseLoans(scrutLoanID)
		})
		if ck.flow.moved != nil {
			markMoved()
		}
		armJoin.add(inits, all)
		armInits = append(armInits, inits)
		if !all {
			armMaybe = append(armMaybe, maybe)
		}
		ck.recordExprLoans(e, arm.Body, mark)
		if !ck.unitCtx[e] && ck.flow.moved != nil {
			ck.blockTailEscape(arm.Body, mark)
		}
		ck.popVars(mark)
		if res != nil && ck.strictMismatch(t, res) {
			ck.errorf(arm.Body.ExprPos(), "E0308", "`match` arms have incompatible types: `%s` and `%s`", res, t)
			res = nil
			continue
		}
		if res != nil {
			res = join(res, t)
		}
	}
	ck.applyInits(&armJoin, armInits)
	ck.setMaybe(armMaybe...)
	ck.matchPartMoves(e, x)
	if len(ck.errs) == errs { // ill-typed arms are not judged for coverage
		ck.exhaustive(e, x)
		ck.unreachableAlts(e, x)
	}
	if ck.unitCtx[e] {
		return ck.unitValue(e.Pos, res)
	}
	return res
}

func strconvBool(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func (ck *checker) builtin(e *syntax.BuiltinExpr) *Ty {
	args := make([]*Ty, len(e.Args))
	savedVec := ck.inVec
	ck.inVec = e.Name == "vec" // vec![x; n] clones x: no Copy needed
	for i, a := range e.Args {
		if e.Name == "dbg" {
			// rustc reports a use of a moved local at the dbg! call.
			saved := ck.refAt
			ck.refAt = e.Pos
			args[i] = ck.expr(a)
			ck.refAt = saved
			continue
		}
		args[i] = ck.expr(a)
	}
	ck.inVec = savedVec
	if e.Fmt != nil {
		ck.fmtArgs(e.Fmt)
	}
	switch e.Name {
	case "format":
		return stringTy
	case "format_args", "const_format_args":
		return defTy(nativeDefs["Arguments"])
	case "print", "eprint":
		return unitTy
	case "dbg":
		// dbg!(x) takes its arguments by value, requires Debug, and returns them.
		for i, a := range e.Args {
			ck.noteMove(a)
			if i < len(args) && !ck.implsFmt(args[i], "Debug", 0) {
				ck.errorf(e.Pos, "E0277", "`%s` doesn't implement `Debug`", diagTypeName(args[i]))
			}
		}
		if len(args) == 1 {
			return args[0]
		}
		return nil
	case "panic":
		return neverTy
	case "assert":
		// assert!(x) expands to `if !x { ... }`: integers implement `!` (giving
		// E0308 against `bool`), `&bool` implements `!` -> `bool` (valid), and
		// other non-bool primitives / `&str` / `String` / tuples fail `!x` with E0600.
		if len(args) > 0 && args[0].known() && args[0].Def != boolDef {
			a0 := args[0]
			if isIntDef(a0.Def) {
				ck.errorf(e.Args[0].ExprPos(), "E0308", "mismatched types: expected `bool`, found `%s`", a0)
			} else if a0.Def == refDef && a0.arg(0).known() && a0.arg(0).Def == boolDef {
				// `&bool` implements `Not<Output = bool>` in std.
			} else if scalarTy(a0) || a0.Def == stringDef || a0.Def == refDef || a0.Def == tupleDef {
				ck.errorf(e.Args[0].ExprPos(), "E0600", "cannot apply unary operator `!` to type `%s`", diagTypeName(a0))
			}
		}
		return unitTy
	case "assert_cmp":
		if len(args) == 2 {
			if scalarTy(args[0]) && scalarTy(args[1]) && ck.strictMismatch(args[0], args[1]) {
				ck.errorf(e.Args[1].ExprPos(), "E0308", "mismatched types: expected `%s`, found `%s`", args[0], args[1])
			}
			if t := ck.opWithoutImpl("==", args[0], args[1]); t != "" {
				ck.errorf(e.Pos, "E0369", "binary operation `==` cannot be applied to type `%s`", t)
			}
		}
		for i, a := range args {
			if !ck.implsFmt(a, "Debug", 0) {
				ck.errorf(e.Args[i].ExprPos(), "E0277", "`%s` doesn't implement `Debug`", a)
			}
		}
		return unitTy
	case "vec":
		if len(args) == 1 && args[0].known() && args[0].Def == arrayDef {
			return defTy(vecDef, args[0].arg(0))
		}
		return defTy(vecDef)
	}
	return nil
}

// loopBody checks the body of a loop, whose value must be `()`: a tail
// expression (not an if/match/block, whose arms are judged on their own)
// of a scalar type is a mismatch.
func (ck *checker) loopBody(b *syntax.BlockExpr) {
	t := ck.block(b)
	n := len(b.Stmts)
	if n == 0 || t == nil || !t.known() || !scalarTy(t) {
		return
	}
	es, ok := b.Stmts[n-1].(*syntax.ExprStmt)
	if !ok || es.Semi {
		return
	}
	switch es.Expr.(type) {
	case *syntax.IfExpr, *syntax.MatchExpr, *syntax.BlockExpr, *syntax.LoopExpr, *syntax.WhileExpr, *syntax.ForExpr, *syntax.MacroExpr:
		return
	}
	ck.errorf(tailPos(es.Expr), "E0308", "mismatched types: expected `()`, found `%s`", diagTypeName(t))
}

// expr checks an expression and returns its type (nil when unknown). An
// expression of type `!` marks the enclosing statement as diverging.
func (ck *checker) expr(e syntax.Expr) *Ty {
	t := ck.expr0(e)
	if t == nil {
		// The inference pass types std method calls the checker does not
		// (other expressions may be coerced by context it does not model).
		if _, ok := e.(*syntax.MethodCallExpr); ok {
			t = ck.inferredExprs[e]
		}
	}
	if t != nil {
		if ck.exprTys == nil {
			ck.exprTys = map[syntax.Expr]*Ty{}
		}
		ck.exprTys[e] = t
	}
	if isNever(t) {
		ck.div = true
	}
	return t
}

func (ck *checker) expr0(e syntax.Expr) *Ty {
	switch e := e.(type) {
	case nil:
		return nil
	case *syntax.PathExpr:
		if i := ck.varIdx(e); i >= 0 && ck.vars[i].assocOrigin[0] != "" {
			if ck.exprAssoc == nil {
				ck.exprAssoc = map[syntax.Expr][2]string{}
			}
			ck.exprAssoc[e] = ck.vars[i].assocOrigin
		}
		return ck.valuePath(e.Path)
	case *syntax.LitExpr:
		return ck.litTy(e)
	case *syntax.UnderscoreExpr:
		return nil
	case *syntax.ContinueExpr:
		ck.jumpOutside(e.Pos, "continue", e.Label)
		ck.noteContinue(e.Label)
		return neverTy
	case *syntax.UnaryExpr:
		return ck.unary(e)
	case *syntax.RefExpr:
		if e.Mut {
			ck.noteMutUse(e.X)
			if _, m, why := ck.placeMutWhy(e.X); m == 0 {
				if why == mutMapIndex {
					ck.errorf(e.Pos, "E0596", "cannot borrow data in an index of a map as mutable (`HashMap`/`BTreeMap` have no `IndexMut`)")
				} else {
					at := e.Pos
					if !e.Raw && why != mutDerefOnly && why != mutRc && ck.isOverloadedAssignPlace(e.X) {
						if u, ok := unparenExpr(e.X).(*syntax.UnaryExpr); ok && u.Op == "*" {
							at = startPos(u.X)
						}
					}
					ck.errorf(at, "E0596", "cannot borrow `%s` as mutable, as it is not declared as mutable", exprText(e.X))
				}
			}
			i, p := ck.placePath(e.X)
			ck.access(i, p, accMut, e.Pos)
			if !e.Raw {
				ck.noteClosureMut(i, e.Pos, true)
			}
		} else {
			i, p := ck.placePath(e.X)
			ck.access(i, p, accShared, e.Pos)
		}
		savedRaw, savedDeref := ck.rawBorrow, ck.rawDeref
		ck.rawBorrow, ck.rawDeref = e.Raw, nil
		if e.Raw {
			ck.rawDeref = rawDerefOperand(e.X)
		}
		// rustc reports a borrow of a moved local, or of a field of one, at
		// the `&`.
		savedRefAt := ck.refAt
		if i, path := ck.placePath(e.X); i >= 0 && !slices.ContainsFunc(path, func(s string) bool { return s == "*" || s == "[_]" }) {
			ck.refAt = e.Pos
		}
		x := ck.expr(e.X)
		ck.refAt = savedRefAt
		if !e.Raw {
			ck.noteValueBlockBorrowMove(e.X)
		}
		if e.Mut && !e.Raw {
			ck.indexMutConflicts(e.X)
		}
		ck.rawBorrow, ck.rawDeref = savedRaw, savedDeref
		if e.Raw {
			return nil
		}
		r := defTy(refDef, x)
		r.Mut = e.Mut
		return r
	case *syntax.BinaryExpr:
		t := ck.binary(e)
		ck.checkBinaryExtra(e, ck.exprTys[e.L], ck.exprTys[e.R])
		return t
	case *syntax.AssignExpr:
		badLHS := ck.checkAssignLHS(e)
		var compLoanID int
		if e.Op != "=" {
			compLoanID = ck.holdCompoundIndexAssignLoan(e.L)
		}
		ck.markValueBlock(e.R)
		r := ck.expr(e.R)
		ck.releaseLoans(compLoanID)
		if lt, ok := unparenExpr(e.L).(*syntax.TupleExpr); ok && e.Op == "=" && r.known() && r.Def == tupleDef && len(r.Args) != len(lt.Elems) {
			rest := false
			for _, x := range lt.Elems {
				if rx, ok := x.(*syntax.RangeExpr); ok && rx.Lo == nil && rx.Hi == nil {
					rest = true // `(a, ..) = t`
				}
			}
			if !rest {
				ck.errorf(startPos(e.L), "E0308", "mismatched types: expected a tuple with %d elements, found one with %d elements", len(r.Args), len(lt.Elems))
			}
		}
		if e.Op == "=" {
			savedArgs, savedAll := ck.flow.currentArgs, ck.flow.currentArgsAll
			ck.flow.currentArgs, ck.flow.currentArgsAll = []syntax.Expr{e.L}, true
			ck.noteMove(e.R)
			ck.flow.currentArgs, ck.flow.currentArgsAll = savedArgs, savedAll
			ck.noteEscape(e.L, e.R)
			ck.checkClosureAssignE0521(e)
		}
		li, lp := ck.placePath(e.L)
		wk := accWrite
		if e.Op != "=" {
			wk = accUpdate
		} else if ck.isOverloadedIndexAssign(e.L) {
			wk = accMut
		}
		ck.access(li, lp, wk, startPos(e.L))
		if e.Op == "=" && len(lp) == 0 {
			ck.clearRefReassignLoans(li)
			ck.noteAssignLoans(e.L, e.R)
		}
		ck.noteClosureMut(li, startPos(e.L), false)
		if e.Op == "=" && li >= 0 && ck.flow.closure > 1 && (ck.movesTy(ck.vars[li].ty) || ck.movesTy(r)) {
			for k := len(ck.closureMarks) - 1; k >= 1; k-- {
				if ck.closureMarks[k].move && li < ck.closureMarks[k].mark {
					for outer := k - 1; outer >= 0; outer-- {
						if li < ck.closureMarks[outer].mark {
							ck.closureMarks[outer].moves = true
							ck.closureMarks[outer].unique = true
							if ck.closureMarks[outer].moveAt.Line == 0 {
								ck.closureMarks[outer].moveAt = ck.closureMarks[k].pos
								ck.closureMarks[outer].moveVar = ck.vars[li].name
							}
							if ck.closureMarks[outer].move {
								break
							}
						}
					}
				}
			}
		}
		if !badLHS {
			ck.assignTarget(e.L, e.Op)
		}
		// `x = v` writes x without reading it (compound `x += v` reads).
		savedPlace := ck.flow.placeOnly
		if _, bare := unparenExpr(e.L).(*syntax.PathExpr); bare && e.Op == "=" {
			ck.flow.placeOnly = true
		}
		ck.unionWrite = e.Op == "="
		l, plain := ck.assignee(e.L)
		ck.unionWrite = false
		ck.flow.placeOnly = savedPlace
		ck.indexMutConflicts(e.L)
		if e.Op == "=" {
			if !plain && l != nil && (l.K == TyDyn && !l.IsImpl || l.known() && unsizedDef(l.Def)) {
				ck.errorf(startPos(e.L), "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(l))
			} else if r != nil && (r.K == TyDyn && !r.IsImpl || r.known() && unsizedDef(r.Def)) {
				ck.errorf(startPos(e.R), "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(r))
			}
		}
		e.LhsFirst = e.Op != "=" && (l.known() && !scalarTy(l) && l.Def != litIntDef && l.Def != litFloatDef || l != nil && l.K == TyParam)
		if e.Op == "=" {
			if plain {
				ck.expectFixed(startPos(e.R), r, l)
			}
			ck.checkAssignBoxDyn(e)
		} else if e.Op != "<<=" && e.Op != ">>=" && scalarTy(l) && scalarTy(r) && ck.strictMismatch(l, r) {
			ck.errorf(e.R.ExprPos(), "E0308", "mismatched types: expected `%s`, found `%s`", l, r)
		}
		if e.Op == "=" && !badLHS {
			ck.checkDestructAssignRefutable(e.L, r)
		}
		return unitTy
	case *syntax.CastExpr:
		from := ck.expr(e.X)
		ck.moveOutOfBorrow(e.X)
		ck.checkStaticBorrow(e.Type, e.X)
		ck.checkBoxDynFnRet(e.Type, e.X)
		ck.checkCastStaticDyn(e)
		ck.checkCastStaticDynE0521(e)
		ck.noImplTrait(e.Type, "cast expression types")
		ck.ty(e.Type)
		to := ck.resolve(e.Type)
		ck.castCheck(e, from, to)
		ck.checkCastExtra(e, from, to)
		if ck.constCtx != "" && from.known() && to.known() && isIntDef(to.Def) && (from.Def == ptrDef || from.Def == fnPtrDef || from.Def == fnItemDef) {
			ck.errorf(leftmost(e).ExprPos(), "", "pointers cannot be cast to integers during const eval")
		}
		return to
	case *syntax.TypeAscribeExpr:
		ck.expr(e.X)
		return nil
	case *syntax.CallExpr:
		t := ck.call(e)
		ck.checkCallE0277Extra(e)
		ck.noteMonoClosureCall(e)
		if ck.neverCall(e, false) {
			ck.div = true
			if t == nil {
				return neverTy
			}
		}
		return t
	case *syntax.MethodCallExpr:
		t := ck.method(e)
		ck.checkMethodExtra(e)
		if r := ck.cloneOfRef(e); r != nil {
			return r
		}
		if t == nil && e.Method == "clone" && len(e.Args) == 0 && e.Turbo == nil {
			if rt := ck.exprTys[e.Recv]; rt.known() && (rt.Def == vecDef || rt.Def == stringDef) {
				return rt
			}
		}
		if rt := stripRefs(ck.exprTys[e.Recv]); t == nil && e.Method == "write_fmt" && len(e.Args) == 1 && !ck.in.g.userMethods["write_fmt"] && rt.known() {
			// `write!`/`writeln!`: io::Write and fmt::Write both return
			// `Result<(), Error>` (the error type depends on the writer).
			return defTy(resultDef, unitTy, nil)
		}
		return t
	case *syntax.FieldExpr:
		return ck.field(e)
	case *syntax.IndexExpr:
		t := ck.index(e)
		ck.checkIndexExtra(e)
		return t
	case *syntax.TryExpr:
		x := ck.expr(e.X)
		ck.checkTryExtra(e, x)
		ck.noteMove(e.X)
		ck.checkTryEscape(e)
		if x.known() && (x.Def == optionDef || x.Def == resultDef) {
			if r := ck.retTy; r.known() && (scalarTy(r) || r.Def == tupleDef || r.Def == stringDef) {
				ck.errorf(e.Pos, "E0277", "the `?` operator can only be used in a function that returns `Result` or `Option`")
			} else if r.known() && x.Def == optionDef && r.Def == resultDef {
				ck.errorf(e.Pos, "E0277", "the `?` operator can only be used on `Result`s, not `Option`s, in a function that returns `Result`")
			} else if r.known() && x.Def == resultDef && r.Def == optionDef {
				ck.errorf(e.Pos, "E0277", "the `?` operator can only be used on `Option`s, not `Result`s, in a function that returns `Option`")
			} else if r.known() && r.Def.Name == "Poll" && r.Def == ck.in.stdType("task", "Poll") && pollTryMismatch(x, r) {
				// Poll implements FromResidual only for `Poll<Result<T, F>>`
				// and `Poll<Option<Result<T, F>>>`, from a Result.
				ck.errorf(e.Pos, "E0277", "the `?` operator can only be used in a function that returns `Result` or `Option`")
			}
			return x.arg(0)
		}
		if b := derefBase(x); scalarTy(b) || b.known() && (b.Def == stringDef || b.Def == strDef || b.Def == tupleDef || b.Def == arrayDef || b.Def == vecDef || b.Def == closureDef || b.Def == fnItemDef || b.Def == futureDef) {
			ck.errorf(startPos(e.X), "E0277", "the `?` operator can only be applied to values that implement `Try`: `%s`", x)
		}
		return nil
	case *syntax.AwaitExpr:
		if !ck.inAsync && e.Pos.Line > 0 {
			ck.errorf(syntax.Pos{Line: e.Pos.Line, Col: e.Pos.Col + 1}, "E0728", "`await` is only allowed inside `async` functions and blocks")
		}
		x := ck.expr(e.X)
		ck.noteMove(e.X)
		ck.noteMutRefMove(e.X)
		if x != nil && (x.known() && (x.Def == tupleDef && len(x.Args) == 0 || x.Def == refDef && !x.Mut) || ck.lacksStdTrait(x, ck.stdTrait("future", "Future"))) {
			ck.errorf(syntax.Pos{Line: e.Pos.Line, Col: e.Pos.Col + 1}, "E0277", "`%s` is not a future", diagTypeName(x))
		}
		if c, ok := unparenExpr(e.X).(*syntax.CallExpr); ok && ck.neverCall(c, true) {
			ck.div = true // awaiting an `async fn ... -> !`
		}
		return nil
	case *syntax.RangeExpr:
		lo, hi := ck.expr(e.Lo), ck.expr(e.Hi)
		if lo != nil && hi != nil && scalarTy(lo) && scalarTy(hi) && ck.strictMismatch(hi, lo) {
			// Both ends are one type parameter of the range struct.
			ck.errorf(startPos(e.Hi), "E0308", "mismatched types: expected `%s`, found `%s`", diagTypeName(lo), diagTypeName(hi))
		}
		return rangeTy(e, lo, hi)
	case *syntax.TupleExpr:
		args := make([]*Ty, len(e.Elems))
		divBefore, reported := ck.div, false
		for i, x := range e.Elems {
			if !divBefore && ck.div && !reported {
				reported = true
				ck.unreachableExpr(startPos(x), "unreachable expression")
			}
			args[i] = ck.expr(x)
			ck.noteMove(x)
			ck.commitMoves()
		}
		if !divBefore && ck.div && !reported && len(e.Elems) > 0 {
			ck.unreachableExpr(e.Pos, "unreachable expression")
		}
		return defTy(tupleDef, args...)
	case *syntax.ParenExpr:
		return ck.expr(e.X)
	case *syntax.ArrayExpr:
		var elem *Ty
		for _, x := range e.Elems {
			t := ck.expr(x)
			ck.noteMove(x)
			ck.commitMoves()
			switch {
			case elem == nil:
				elem = t
			case scalarTy(elem) && scalarTy(t) && ck.strictMismatch(elem, t):
				ck.errorf(x.ExprPos(), "E0308", "mismatched types: expected `%s`, found `%s`", elem, t)
			case ck.strictMismatch(elem, t):
				elem = nil // elements may coerce to an expected type we do not see
			default:
				elem = join(elem, t)
			}
		}
		a := defTy(arrayDef, elem)
		a.Len = len(e.Elems)
		return a
	case *syntax.ArrayRepeatExpr:
		isVec := ck.inVec
		ck.inVec = false
		elem := ck.expr(e.Elem)
		var lenTy *Ty
		if isVec {
			ck.expr(e.Len)
		} else {
			ck.withOuterVars(true, func() {
				ck.inBody("", func() {
					ck.inConst("constants", func() { lenTy = ck.expr(e.Len) })
				})
			})
		}
		ck.inVec = isVec
		ck.repeatCopy(e, elem)
		if !isVec {
			ck.constOperand(e.Len, false)
			ck.arrayLenTyped(e.Len, lenTy, true)
		}
		ck.inVec = false
		a := defTy(arrayDef, elem)
		if l, ok := e.Len.(*syntax.LitExpr); ok && l.Kind == syntax.LitInt && l.UOK {
			a.Len = int(l.U)
		}
		ck.inVec = isVec
		return a
	case *syntax.StructExpr:
		ck.checkStructExprExtra(e)
		return ck.structLit(e)
	case *syntax.BlockExpr:
		if e.Const {
			var t *Ty
			savedAsync := ck.inAsync
			ck.inAsync = false
			ck.withOuterVars(true, func() {
				ck.inBody("const", func() { ck.inConst("constants", func() { t = ck.block(e) }) })
			})
			ck.inAsync = savedAsync
			return t
		}
		if e.Async {
			var t *Ty
			savedAsync := ck.inAsync
			ck.inAsync = true
			ck.inBody("async block", func() { t = ck.block(e) })
			ck.inAsync = savedAsync
			return t
		}
		if e.Label != "" {
			ck.loop.labeled++
			defer func() { ck.loop.labeled-- }()
			mark := len(ck.vars)
			var t *Ty
			var end map[int]bool
			fr := ck.breakTarget(e.Label, false, func() {
				ck.restoreInits(func() {
					t = ck.block(e)
					if !ck.div {
						end = ck.initializedLate()
					}
				})
			})
			ck.applyBreakInits(fr, mark, end)
			return t
		}
		return ck.block(e)
	case *syntax.IfExpr:
		return ck.ifExpr(e)
	case *syntax.LetExpr:
		ck.expr(e.X)
		ck.patT(e.Pat, nil)
		ck.patNames(e.Pat)
		return boolTy
	case *syntax.WhileExpr:
		var end map[int]bool
		fr := ck.breakTarget(e.Label, true, func() {
			ck.loopMoves(ck.cut(func() {
				mark := len(ck.vars)
				savedWC := ck.loop.whileCond
				ck.loop.whileCond = true
				ck.flow.pending = append(ck.flow.pending, ck.cond(e.Cond)...)
				ck.loop.whileCond = savedWC
				savedLB, savedLC, savedLM := ck.flow.loopBodyBlock, ck.flow.loopCond, ck.flow.loopBodyMark
				ck.flow.loopBodyBlock, ck.flow.loopCond, ck.flow.loopBodyMark = e.Body, e.Cond, mark
				var scrutLoanID int
				if le, ok := unparenExpr(e.Cond).(*syntax.LetExpr); ok {
					scrutLoanID = ck.holdScrutDropLoans(le.X)
				}
				ck.inLoop(func() { ck.loopBody(e.Body) })
				ck.releaseLoans(scrutLoanID)
				ck.flow.loopBodyBlock, ck.flow.loopCond, ck.flow.loopBodyMark = savedLB, savedLC, savedLM
				if !ck.div {
					end = ck.maybeAssigned()
				}
				ck.popVars(mark)
			}))
		})
		ck.contMovesAfter(fr, len(ck.vars), e.Cond, e.Body)
		ck.loopRepeat(fr, end)
		return unitTy
	case *syntax.LoopExpr:
		mark := len(ck.vars)
		var end map[int]bool
		fr := ck.breakTarget(e.Label, true, func() {
			ck.restoreInits(func() {
				ck.loopMoves(ck.cut(func() {
					savedLB, savedLC, savedLM := ck.flow.loopBodyBlock, ck.flow.loopCond, ck.flow.loopBodyMark
					ck.flow.loopBodyBlock, ck.flow.loopCond, ck.flow.loopBodyMark = e.Body, nil, len(ck.vars)
					ck.inLoop(func() { ck.loopBody(e.Body) })
					ck.flow.loopBodyBlock, ck.flow.loopCond, ck.flow.loopBodyMark = savedLB, savedLC, savedLM
					if !ck.div {
						end = ck.maybeAssigned()
					}
				}))
			})
		})
		ck.contMovesAfter(fr, len(ck.vars), e.Body)
		ck.loopRepeat(fr, end)
		ck.applyBreakInits(fr, mark, nil)
		if !breaksOut(e.Body, e.Label, false) {
			ck.div = true // nothing leaves the loop but return, panic or exit
		}
		return nil
	case *syntax.ForExpr:
		ck.checkConstForExtra(e)
		ck.checkMoveAccess(e.Iter)
		ck.checkForIterMoveAccess(e.Iter, e.Body)
		it := ck.expr(e.Iter)
		if ck.notIterable(it) {
			ck.errorf(startPos(e.Iter), "E0277", "`%s` is not an iterator", diagTypeName(it))
		} else if rx, ok := unparenExpr(e.Iter).(*syntax.RangeExpr); ok && rx.Lo == nil {
			// `..n`, `..=n` and `..` have no start to count from.
			ck.errorf(startPos(e.Iter), "E0277", "range without a start is not an iterator")
		}
		ck.checkForExtra(e, it)
		ck.noteMove(e.Iter)
		ck.noteMutRefMove(e.Iter)
		ck.commitMoves() // the iterator is moved before the body runs
		var item *Ty
		if _, ok := e.Pat.(*syntax.IdentPat); ok {
			item = ck.forItemTy(it, e.Iter)
		} else if rp, ok := e.Pat.(*syntax.RefPat); ok {
			if ip, ok := rp.Elem.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil {
				item = ck.forItemTy(it, e.Iter)
			}
		}
		id := ck.holdLoansDrop(ck.iterLoans(e.Iter), ck.exprHasDropTemp(e.Iter))
		var forFrame *breakFrame
		forMark := len(ck.vars)                           // the loop pattern's bindings are fresh each iteration
		moves, _, bodyMaybe, _ := ck.branchInits(func() { // the body may not run
			mark := len(ck.vars)
			ck.patT(e.Pat, item)
			ck.noteForRefTemp(e.Pat, item, e.Iter, mark)
			ck.noteForStaticPointee(e.Iter, e.Pat, mark)
			forTy := ck.forItemTy(it, e.Iter)
			if forTy == nil {
				forTy = item
			}
			if forTy == nil {
				forTy = ck.forItemTyExtra(e.Iter)
			}
			reported := ck.patRefChecks(e.Pat, forTy, startPos(e.Iter), false, false)
			ck.mutUnderImplicitRef(e.Iter, forTy, e.Pat, mark, reported)
			ck.patNames(e.Pat)
			ck.refutable(e.Pat, forTy, "`for` loop binding")
			var end map[int]bool
			fr := ck.breakTarget(e.Label, true, func() {
				savedLB, savedLC, savedLM := ck.flow.loopBodyBlock, ck.flow.loopCond, ck.flow.loopBodyMark
				ck.flow.loopBodyBlock, ck.flow.loopCond, ck.flow.loopBodyMark = e.Body, nil, mark
				ck.inLoop(func() { ck.loopBody(e.Body) })
				ck.flow.loopBodyBlock, ck.flow.loopCond, ck.flow.loopBodyMark = savedLB, savedLC, savedLM
				if !ck.div {
					end = ck.maybeAssigned()
				}
			})
			forFrame = fr
			ck.loopRepeat(fr, end)
			ck.popVars(mark)
		})
		ck.loopMoves(moves)
		if forFrame != nil {
			ck.contMovesAfter(forFrame, forMark, e.Body)
		}
		ck.setMaybe(bodyMaybe)
		ck.releaseLoans(id)
		return unitTy
	case *syntax.MatchExpr:
		return ck.match(e)
	case *syntax.ClosureExpr:
		ck.captureAccessExtra(e)
		ck.captureMoves(e)
		ck.captureMovesExtra(e)
		mark := len(ck.vars)
		savedLoop := ck.loop
		ck.loop = loopState{ctx: "closure", outerLabels: ck.collectLabels()}
		defer func() { ck.loop = savedLoop }()
		paramHints := ck.closureParamHints
		ck.closureParamHints = nil
		ck.withBinder(e.BinderNames, func() {
			savedSigParams := ck.sigParamNames
			ck.sigParamNames = nil
			for _, p := range e.Params {
				ck.sigParamNames = collectPatIdentNames(p.Pat, ck.sigParamNames)
			}
			defer func() { ck.sigParamNames = savedSigParams }()
			pats := make([]syntax.Pat, 0, len(e.Params))
			for idx, p := range e.Params {
				pMark := len(ck.vars)
				ck.noImplTrait(p.Type, "closure parameters")
				ck.ty(p.Type)
				ck.requireSizedValue(p.Type, e.Pos)
				pTy := ck.resolve(p.Type)
				if pTy == nil && idx < len(paramHints) && paramHints[idx] != nil {
					pTy = paramHints[idx]
				}
				ck.patT(p.Pat, pTy)
				ck.refutable(p.Pat, pTy, "closure argument")
				ck.patRefChecks(p.Pat, pTy, patStart(p.Pat), false, false)
				ck.noteParamRefs(p.Pat, pTy, pMark)
				if p.Type != nil {
					isHrtb := ck.isHrtbClosureParamType(p.Type)
					for vi := pMark; vi < len(ck.vars); vi++ {
						ck.vars[vi].paramSyn = p.Type
						if isHrtb {
							ck.vars[vi].hrtbParam = true
						}
					}
				}
				pats = append(pats, p.Pat)
			}
			ck.paramNames(pats)
			ck.ty(e.Ret)
			ck.requireSizedRet(e.Ret, e.Pos)
		})
		for i := mark; i < len(ck.vars); i++ {
			ck.vars[i].param = true
		}
		savedRet, savedRetSyntax := ck.retTy, ck.retSyntax
		savedClBody := ck.closureBody
		ck.retTy = ck.resolve(e.Ret)
		ck.retSyntax = e.Ret
		if e.Async {
			ck.retTy = nil
			ck.retSyntax = nil
		}
		var bodyBlock *syntax.BlockExpr
		if b, ok := unparenExpr(e.Body).(*syntax.BlockExpr); ok && !b.Async && !b.Try && !b.Const && b.Label == "" {
			bodyBlock = b
		}
		ck.closureBody = bodyBlock
		var t *Ty
		ck.flow.closure++
		ck.closureMarks = append(ck.closureMarks, closureScope{mark: mark, move: e.Move, pos: e.Pos})
		savedConst := ck.constCtx
		ck.constCtx = "" // a closure's body runs when called, not here
		savedAsync := ck.inAsync
		ck.inAsync = e.Async
		savedFlow := ck.flow
		if ck.flow.moved == nil {
			ck.flow = flowState{moved: map[int]syntax.Pos{}, closure: savedFlow.closure}
		}
		ck.cut(func() {
			t = ck.expr(e.Body)
			if t != nil && (t.K == TyDyn && !t.IsImpl || t.known() && unsizedDef(t.Def)) {
				ck.errorf(startPos(e.Body), "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(t))
			}
			if bodyBlock == nil && ck.flow.moved != nil {
				ck.checkEscape(e.Body)
			}
			// The closure's value moves a captured local it names: `move || x`.
			tail := unparenExpr(e.Body)
			if b, ok := tail.(*syntax.BlockExpr); ok && !b.Unsafe && !b.Async && !b.Const && b.Label == "" {
				tail = nil
				if n := len(b.Stmts); n > 0 {
					if es, ok := b.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi {
						tail = unparenExpr(es.Expr)
					}
				}
			}
			if pe, ok := tail.(*syntax.PathExpr); ok {
				if i := ck.varIdx(pe); i >= 0 && i < mark {
					ck.noteMove(pe)
				}
			}
		})
		if savedFlow.moved == nil {
			ck.flow = savedFlow
		}
		ck.constCtx = savedConst
		ck.inAsync = savedAsync
		scope := ck.closureMarks[len(ck.closureMarks)-1]
		ck.closureMarks = ck.closureMarks[:len(ck.closureMarks)-1]
		ck.flow.closure--
		ck.expect(e.Body.ExprPos(), t, ck.retTy, "E0308")
		ck.retTy, ck.retSyntax = savedRet, savedRetSyntax
		ck.closureBody = savedClBody
		ck.popVars(mark)
		if scope.moves && scope.moveAt.Line > 0 {
			if ck.closureMoves == nil {
				ck.closureMoves = map[*syntax.ClosureExpr]closureScope{}
			}
			ck.closureMoves[e] = scope
		}
		if scope.mutAt.Line > 0 {
			if ck.closureMutBorrows == nil {
				ck.closureMutBorrows = map[*syntax.ClosureExpr]closureScope{}
			}
			ck.closureMutBorrows[e] = scope
		}
		if e.Async {
			return nil
		}
		ct := defTy(closureDef)
		if scope.captures {
			if ck.capturing == nil {
				ck.capturing = map[*Ty]bool{}
			}
			ck.capturing[ct] = true
		}
		if scope.unique {
			if ck.uniqueClosures == nil {
				ck.uniqueClosures = map[*Ty]bool{}
			}
			ck.uniqueClosures[ct] = true
		}
		switch {
		case scope.moves:
			ck.setClosureKind(e, "FnOnce")
			if scope.moveAt.Line > 0 {
				if ck.closureMoves == nil {
					ck.closureMoves = map[*syntax.ClosureExpr]closureScope{}
				}
				ck.closureMoves[e] = scope
			}
			if ck.onceClosures == nil {
				ck.onceClosures = map[*Ty]bool{}
			}
			ck.onceClosures[ct] = true
		case scope.mutates:
			ck.setClosureKind(e, "FnMut")
		}
		if scope.mutates && !scope.moves {
			if ck.mutClosures == nil {
				ck.mutClosures = map[*Ty]bool{}
			}
			ck.mutClosures[ct] = true
		}
		return ct
	case *syntax.ReturnExpr:
		if ck.constCtx == "constants" || ck.constCtx == "statics" {
			ck.errorf(e.Pos, "E0572", "return statement outside of function body")
		}
		t := unitTy
		if e.X != nil {
			divBefore := ck.div
			savedRetExpr := ck.flow.inReturnExpr
			ck.flow.inReturnExpr = e.X
			t = ck.expr(e.X)
			if !divBefore && ck.div {
				ck.unreachableExpr(e.Pos, "unreachable expression")
			}
			ck.noteMove(e.X)
			ck.flow.inReturnExpr = savedRetExpr
			ck.closureEscape(e.X)
			ck.checkEscapingExtra(e.X)
			if ck.flow.moved != nil {
				ck.checkEscape(e.X)
			}
		}
		at := e.Pos
		if e.X != nil {
			at = startPos(e.X) // rustc points at the returned value
		}
		switch {
		case e.X == nil && ck.mismatch(unitTy, ck.retTy):
			ck.errorf(at, "E0069", "`return;` in a function whose return type is not `()`")
		case isNever(ck.retTy) && e.X != nil && t.known() && !isNever(t) && !isUnitTy(t):
			// Nothing but `!` coerces to `!` (`fn f() -> ! { return "x"; }`).
			ck.errorf(at, "E0308", "mismatched types: expected `!`, found `%s`", t)
		default:
			if !ck.mutRefCoerceCheck(at, t, ck.retTy) {
				ck.expect(at, t, ck.retTy, "E0308")
			}
		}
		return neverTy
	case *syntax.BreakExpr:
		ck.jumpOutside(e.Pos, "break", e.Label)
		ck.expr(e.X)
		ck.noteBreak(e.Label)
		return neverTy
	case *syntax.YeetExpr:
		ck.expr(e.X) // `do yeet x` returns the residual of x: diverges
		return neverTy
	case *syntax.YieldExpr:
		ck.expr(e.X)
		return nil
	case *syntax.BoxExpr:
		return defTy(boxDef, ck.expr(e.X))
	case *syntax.MacroExpr:
		ck.checkConstMacroExtra(e.Mac)
		var x syntax.Expr
		ck.guard(func() { x = ck.in.expandExprMacro(e.Mac, ck.frame()) })
		if x == nil {
			ck.macroInits(e.Mac)
		}
		return ck.expr(x)
	case *syntax.BuiltinExpr:
		return ck.builtin(e)
	case *syntax.FormatArgsExpr:
		ck.fmtArgs(e)
		return defTy(nativeDefs["Arguments"])
	}
	return nil
}

// assignee checks the left side of an assignment. Destructuring targets
// (tuples, arrays, struct and tuple-struct patterns, `_`, `..`) are walked
// for their names only; plain reports a place expression, whose type is
// returned.
func (ck *checker) assignee(e syntax.Expr) (t *Ty, plain bool) {
	switch e := e.(type) {
	case *syntax.UnderscoreExpr:
		return nil, false
	case *syntax.RangeExpr:
		if e.Lo == nil && e.Hi == nil {
			return nil, false
		}
	case *syntax.ParenExpr:
		return ck.assignee(e.X)
	case *syntax.TupleExpr:
		for _, x := range e.Elems {
			ck.assignee(x)
		}
		return nil, false
	case *syntax.ArrayExpr:
		for _, x := range e.Elems {
			ck.assignee(x)
		}
		return nil, false
	case *syntax.CallExpr:
		if pe, ok := e.Fn.(*syntax.PathExpr); ok {
			ck.valuePath(pe.Path)
			for _, x := range e.Args {
				ck.assignee(x)
			}
			return nil, false
		}
	case *syntax.StructExpr:
		ck.typePath(e.Path, false)
		for _, f := range e.Fields {
			ck.assignee(f.Value)
		}
		return nil, false
	}
	return ck.expr(e), true
}

// unparenExpr strips parentheses.
func unparenExpr(e syntax.Expr) syntax.Expr {
	for {
		p, ok := e.(*syntax.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

// fmtArgs checks format arguments against the traits their placeholders
// require (`{}` Display, `{:?}` Debug).
func (ck *checker) fmtArgs(fa *syntax.FormatArgsExpr) {
	tys := make([]*Ty, len(fa.Args))
	for i, a := range fa.Args {
		if i, _ := ck.placePath(a); i >= 0 {
			ck.flow.borrowRead = borrowAlways // format macros take references to places
		}
		tys[i] = ck.expr(a)
		ck.flow.borrowRead = borrowNone
	}
	for _, p := range fa.Pieces {
		if !p.IsArg || p.Arg < 0 || p.Arg >= len(tys) {
			continue
		}
		trait := ""
		switch p.Spec.Trait {
		case "":
			trait = "Display"
		case "?", "x?", "X?":
			trait = "Debug"
		case "x", "X", "o", "b", "e", "E":
			if t := radixLacks(tys[p.Arg], p.Spec.Trait); t != nil {
				ck.errorf(fa.Args[p.Arg].ExprPos(), "E0277", "the trait bound `%s: %s` is not satisfied", diagTypeName(t), radixTraits[p.Spec.Trait])
			}
			continue
		default:
			continue
		}
		if t := tys[p.Arg]; !ck.implsFmt(t, trait, 0) {
			ck.errorf(fa.Args[p.Arg].ExprPos(), "E0277", "`%s` doesn't implement `%s`", t, trait)
		}
	}
}

// implsFmt reports whether t may implement fmt::Display or fmt::Debug;
// it answers false only when it is certain.
func (ck *checker) implsFmt(t *Ty, trait string, depth int) bool {
	if t == nil || depth > 8 {
		return true
	}
	if t.K == TyParam {
		if td := ck.stdTrait("fmt", trait); td != nil && !ck.paramMayHave(t.Name, td) {
			return false
		}
		return true
	}
	if t.K == TyDyn && t.IsAPIT {
		if td := ck.stdTrait("fmt", trait); td != nil && !ck.hasBlanketFor(td) {
			for _, dt := range t.Traits {
				if dt == td || ck.inherits(dt, td) {
					return true
				}
			}
			return false
		}
		return true
	}
	if !t.known() {
		return true
	}
	d := t.Def
	debug := trait == "Debug"
	switch {
	case d == refDef || d == boxDef:
		return ck.implsFmt(t.arg(0), trait, depth+1)
	case scalarTy(t) || d == strDef || d == stringDef:
		return true
	case d == closureDef || d == fnItemDef || d == futureDef:
		return false
	case d == tupleDef || d == arrayDef || d == sliceDef || d == vecDef || d == optionDef || d == resultDef:
		if !debug {
			return false
		}
		for _, a := range t.Args {
			if !ck.implsFmt(a, trait, depth+1) {
				return false
			}
		}
		return true
	case d.Kind == TDNative:
		switch d.Name {
		case "Rc", "Arc", "Ref", "RefMut", "MutexGuard", "Pin", "Wrapping", "Saturating":
			return ck.implsFmt(t.arg(0), trait, depth+1)
		}
		return debug || !nativeNoDisplay[d.Name]
	case d.Mod != nil && d.Mod.Crate == ck.in.g.std:
		return true // prelude types get Debug natively
	case d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion:
		if debug && d.Derives["Debug"] {
			if len(t.Args) > 0 {
				td := ck.stdTrait("fmt", "Debug")
				if td != nil && !ck.in.typeImplementsDirect(d, td) && !ck.hasBlanketFor(td) {
					if g := adtGenerics(d); g != nil {
						k := 0
						for _, p := range g.Params {
							if p.Kind == syntax.LifetimeParam {
								continue
							}
							if p.Kind == syntax.TypeParam && k < len(t.Args) {
								if !ck.implsFmt(t.Args[k], "Debug", depth+1) {
									return false
								}
							}
							k++
						}
					}
				}
			}
			return true
		}
		for _, im := range d.Impls {
			if im.Trait != nil && im.Trait.Name == trait {
				return true
			}
		}
		for _, bi := range ck.in.g.blanketImpls {
			if bi.Trait != nil && bi.Trait.Name == trait {
				return true
			}
		}
		return false
	}
	return true
}

// nativeNoDisplay lists runtime-native std types that implement Debug but
// not Display.
var nativeNoDisplay = map[string]bool{
	"HashMap": true, "HashSet": true, "BTreeMap": true, "BTreeSet": true, "VecDeque": true,
	"BinaryHeap": true, "LinkedList": true, "RefCell": true, "Cell": true, "OnceCell": true,
	"Mutex": true, "RwLock": true, "Weak": true, "Sender": true, "SyncSender": true,
	"Receiver": true, "JoinHandle": true, "Instant": true, "Duration": true, "SystemTime": true,
	"Path": true, "PathBuf": true, "File": true, "TypeId": true, "CString": true,
	"CStr": true, "Stdin": true, "Stdout": true, "Stderr": true, "AtomicUsize": true,
	"AtomicIsize": true, "AtomicU64": true, "AtomicI64": true, "AtomicU32": true,
	"AtomicI32": true, "AtomicBool": true,
}

// placeMut describes a place expression: its type (nil when unknown) and
// whether it may be mutated (1), certainly may not (0), or is unknown (-1).
// It is pure: no errors are reported.
func (ck *checker) placeMut(e syntax.Expr) (*Ty, int) {
	t, m, _ := ck.placeMutWhy(e)
	return t, m
}

// mutReason says why placeMutWhy found a place immutable.
type mutReason uint8

const (
	mutBinding   mutReason = iota // a local not declared mut
	mutBehindRef                  // reached through a `&` reference
	mutBehindPtr                  // through a `*const` pointer
	mutStatic                     // an immutable static item
	mutMapIndex                   // an index of a HashMap or BTreeMap (no IndexMut)
	mutRc                         // through an `Rc` or `Arc` (no DerefMut)
	mutGuard                      // a match-arm binding inside its pattern guard
	mutDerefOnly                  // through a Deref type without DerefMut
	mutIndexOnly                  // through an Index type without IndexMut
)

// rcName returns "Rc" or "Arc" when t is one of them, else "".
func rcName(t *Ty) string {
	if t.known() && t.Def.Kind == TDNative && (t.Def.Name == "Rc" || t.Def.Name == "Arc") && nativeDefs[t.Def.Name] == t.Def {
		return t.Def.Name
	}
	return ""
}

// placeMutWhy is placeMut with the reason an immutable place (m == 0) is
// immutable. A `&mut` reached through a `&` reference stays immutable.
func (ck *checker) placeMutWhy(e syntax.Expr) (*Ty, int, mutReason) {
	switch e := e.(type) {
	case *syntax.ParenExpr:
		return ck.placeMutWhy(e.X)
	case *syntax.PathExpr:
		p := e.Path
		if p.QSelf != nil {
			return nil, -1, 0
		}
		if !p.Global && len(p.Segments) == 1 {
			if i := ck.varIdx(e); i >= 0 {
				v := &ck.vars[i]
				if ck.isGuardVar(i) {
					return v.ty, 0, mutGuard
				}
				if v.immut && !v.lateInit {
					return v.ty, 0, mutBinding
				}
				return v.ty, 1, mutBinding
			}
		}
		if cd := ck.staticItem(p); cd != nil {
			var t *Ty
			ck.quiet(func() { t = ck.in.resolveTyIn(cd.Type, cd.Mod, nil, nil) })
			if cd.Mut {
				return t, 1, mutStatic
			}
			return t, 0, mutStatic
		}
		return nil, -1, 0
	case *syntax.UnaryExpr:
		if e.Op != "*" {
			return nil, -1, 0
		}
		t, m, why := ck.placeMutWhy(e.X)
		switch {
		case !t.known():
			return nil, -1, 0
		case t.Def == refDef:
			if !t.Mut || m == 0 && isSharedMutReason(why) {
				if m == 0 && isSharedMutReason(why) && why != mutBehindRef {
					return t.arg(0), 0, why
				}
				return t.arg(0), 0, mutBehindRef
			}
			return t.arg(0), 1, mutBinding
		case t.Def == boxDef:
			return t.arg(0), m, why
		case rcName(t) != "":
			return t.arg(0), 0, mutRc
		case t.Def == ptrDef:
			if t.Mut {
				return t.arg(0), 1, mutBinding
			}
			return t.arg(0), 0, mutBehindPtr
		}
		if target, canMut, overloaded := ck.derefTargetTy(t); overloaded {
			if !canMut {
				return target, 0, mutDerefOnly
			}
			return target, m, why
		}
		return nil, -1, 0
	case *syntax.FieldExpr, *syntax.IndexExpr:
		var base syntax.Expr
		if f, ok := e.(*syntax.FieldExpr); ok {
			base = f.X
		} else {
			base = e.(*syntax.IndexExpr).X
		}
		t, m, why := ck.placeMutWhy(base)
		if m < 0 {
			return nil, -1, 0
		}
		for range 8 {
			if !t.known() {
				return nil, -1, 0
			}
			if t.Def == refDef {
				if !t.Mut || m == 0 && isSharedMutReason(why) {
					if !(m == 0 && isSharedMutReason(why) && why != mutBehindRef) {
						why = mutBehindRef
					}
					m = 0
				} else {
					m, why = 1, mutBinding
				}
				t = t.arg(0)
				continue
			}
			if t.Def == boxDef {
				t = t.arg(0)
				continue
			}
			if rcName(t) != "" {
				m, why = 0, mutRc
				t = t.arg(0)
				continue
			}
			if f, isF := e.(*syntax.FieldExpr); isF && (t.Def.Kind == TDStruct || t.Def.Kind == TDUnion) {
				if _, ok := t.Def.FieldIdx[f.Name]; ok {
					break
				}
			}
			if _, isIx := e.(*syntax.IndexExpr); isIx && (t.Def == arrayDef || t.Def == sliceDef || t.Def == vecDef || ck.hasIndex(t.Def)) {
				break
			}
			if target, canMut, overloaded := ck.derefTargetTy(t); overloaded && target.known() {
				if !canMut {
					m, why = 0, mutDerefOnly
				}
				t = target
				continue
			}
			break
		}
		d := t.Def
		if f, ok := e.(*syntax.FieldExpr); ok {
			switch {
			case d == tupleDef:
				i := 0
				for _, c := range f.Name {
					if c < '0' || c > '9' {
						return nil, -1, 0
					}
					i = i*10 + int(c-'0')
				}
				return t.arg(i), m, why
			case d.Kind == TDStruct || d.Kind == TDUnion:
				i, ok := d.FieldIdx[f.Name]
				if !ok {
					return nil, -1, 0
				}
				return ck.fieldTy(d, &d.Fields[i], t.Args), m, why
			}
			return nil, -1, 0
		}
		switch d {
		case arrayDef, sliceDef, vecDef:
			return t.arg(0), m, why
		}
		if d.Kind == TDNative && (d.Name == "HashMap" || d.Name == "BTreeMap") && nativeDefs[d.Name] == d {
			return t.arg(1), 0, mutMapIndex
		}
		if ck.hasIndex(d) {
			out := ck.userIndexOutput(t)
			if ck.hasIndexMut(d) {
				return out, m, why
			}
			return out, 0, mutIndexOnly
		}
		return nil, -1, 0
	}
	return nil, -1, 0
}

// staticItem returns the static item a value path names, if any.
func (ck *checker) staticItem(p *syntax.Path) *ConstDef {
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsValue, ck.mod, nil) })
	if cd, ok := ent.(*ConstDef); ok && cd.Static && cd.Type != nil {
		return cd
	}
	return nil
}

// assignTarget checks that the left side of an assignment may be written:
// E0384 for a second assignment to an immutable local, E0594 for a field
// or element of an immutable place.
func (ck *checker) assignTarget(e syntax.Expr, op string) {
	if pe, ok := e.(*syntax.PathExpr); ok && op == "=" {
		// The first assignment of a `let x;` initializes it: no `mut` needed.
		if i := ck.varIdx(pe); i >= 0 && !(ck.vars[i].lateInit && ck.vars[i].uninit) {
			ck.vars[i].mutUsed = true
		}
	} else {
		ck.noteMutUse(e)
	}
	switch x := e.(type) {
	case *syntax.ParenExpr:
		ck.assignTarget(x.X, op)
		return
	case *syntax.PathExpr:
		p := x.Path
		if p.QSelf == nil && !p.Global && len(p.Segments) == 1 {
			if v := ck.lookupVar(p.Segments[0].Name, p.Segments[0].Mark); v != nil && v.immut && !v.lateInit {
				captured := len(ck.closureMarks) > 0 && ck.varIdx(x) >= 0 && ck.varIdx(x) < ck.closureMarks[len(ck.closureMarks)-1].mark
				if op != "=" && v.ty.known() && v.ty.Def.Mod != nil && v.ty.Def.Mod.Crate == ck.in.g.main && (v.ty.Def.Kind == TDStruct || v.ty.Def.Kind == TDEnum) {
					ck.errorf(p.Pos, "E0596", "cannot borrow `%s` as mutable, as it is not declared as mutable", v.name)
				} else if captured {
					ck.errorf(p.Pos, "E0594", "cannot assign to `%s`, as it is not declared as mutable", v.name)
				} else {
					ck.errorf(p.Pos, "E0384", "cannot assign twice to immutable variable `%s`", v.name)
				}
			} else if v != nil && v.immut && v.maybeInit && !ck.flow.unreachable {
				// A `let x;` may be assigned once: not where an earlier
				// assignment may have run (see maybeInit). Like rustc's
				// borrow checker, judged only in bodies that type-check.
				ck.deferErr(CheckError{Pos: p.Pos, Code: "E0384", Msg: "cannot assign twice to immutable variable `" + v.name + "`"})
			}
			if i := ck.varIdx(x); i >= 0 && ck.vars[i].lateInit && ck.vars[i].immut {
				ck.noteLoopAssign(i, p.Pos)
			}
			if i := ck.varIdx(x); i >= 0 && op == "=" {
				delete(ck.flow.moved, i) // reinitialized
				delete(ck.flow.partMoved, i)
				ck.vars[i].uninit = false
				ck.vars[i].maybeInit = true
				kept := ck.flow.pending[:0]
				for _, m := range ck.flow.pending {
					if m.idx != i {
						kept = append(kept, m)
					}
				}
				ck.flow.pending = kept
				ck.reinitPendingParts(i, nil)
			}
			if ck.lookupVar(p.Segments[0].Name, p.Segments[0].Mark) != nil {
				return
			}
		}
		if p.QSelf == nil {
			if cd := ck.staticItem(p); cd != nil && !cd.Mut {
				ck.errorf(p.Pos, "E0594", "cannot assign to immutable static item `%s`", cd.Name)
			}
		}
		return
	case *syntax.TupleExpr:
		for _, x := range x.Elems {
			ck.assignTarget(x, op)
		}
	case *syntax.ArrayExpr:
		for _, x := range x.Elems {
			ck.assignTarget(x, op)
		}
	case *syntax.CallExpr:
		for _, x := range x.Args {
			ck.assignTarget(x, op)
		}
	case *syntax.StructExpr:
		for _, f := range x.Fields {
			ck.assignTarget(f.Value, op)
		}
	case *syntax.FieldExpr, *syntax.IndexExpr, *syntax.UnaryExpr:
		if i, path := ck.placePath(e); i >= 0 && op == "=" {
			ck.reinitParts(i, path)
			ck.reinitPendingParts(i, path)
		}
		_, m, why := ck.placeMutWhy(e)
		if m != 0 {
			return
		}
		if why != mutMapIndex && why != mutIndexOnly && why != mutDerefOnly && why != mutRc && ck.isOverloadedAssignPlace(e) {
			at := startPos(e)
			if u, ok := unparenExpr(e).(*syntax.UnaryExpr); ok && u.Op == "*" {
				at = startPos(u.X)
			}
			ck.errorf(at, "E0596", "cannot borrow `%s` as mutable, as it is not declared as mutable", exprText(e))
			return
		}
		switch why {
		case mutBehindRef:
			if ck.ed2021ClosureRefAssign(e) {
				return
			}
			ck.errorf(startPos(e), "E0594", "cannot assign to `%s`, which is behind a `&` reference", exprText(e))
		case mutBehindPtr:
			ck.errorf(startPos(e), "E0594", "cannot assign to `%s`, which is behind a `*const` pointer", exprText(e))
		case mutStatic:
			ck.errorf(startPos(e), "E0594", "cannot assign to `%s`, as it is an immutable static item", exprText(e))
		case mutMapIndex:
			ck.errorf(startPos(e), "E0594", "cannot assign to data in an index of a map (`HashMap`/`BTreeMap` have no `IndexMut`)")
		default:
			ck.errorf(startPos(e), "E0594", "cannot assign to `%s`, as it is not declared as mutable", exprText(e))
		}
	}
}

// mutatingNatives lists runtime-provided methods taking `&mut self`.
var mutatingNatives = map[string]bool{
	"push": true, "push_str": true, "pop": true, "insert": true, "remove": true, "clear": true,
	"truncate": true, "sort": true, "sort_by": true, "sort_by_key": true, "sort_unstable": true,
	"dedup": true, "reverse": true, "retain": true, "extend": true, "append": true, "drain": true,
	"push_back": true, "push_front": true, "pop_back": true, "pop_front": true, "iter_mut": true,
	"get_mut": true, "resize": true, "fill": true, "swap": true, "entry": true, "swap_remove": true,
}

// needsMutSelf reports whether calling method name on a value of type t
// certainly takes `&mut self`.
func (ck *checker) needsMutSelf(t *Ty, name string) bool {
	if t != nil && t.K == TyDyn {
		return ck.dynNeedsMutSelf(t, name)
	}
	if !t.known() {
		return false
	}
	if stdMutMethod(t, name) {
		return true
	}
	d := t.Def
	switch {
	case d == vecDef || d == stringDef || d == sliceDef || d == arrayDef:
		return mutatingNatives[name]
	case d.Kind == TDNative:
		switch d.Name {
		case "VecDeque", "HashMap", "HashSet", "BTreeMap", "BTreeSet", "BinaryHeap":
			return mutatingNatives[name]
		}
		return false
	case d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion:
		if d.Mod != nil && d.Mod.Crate == ck.in.g.std {
			return false
		}
		found := false
		for _, im := range d.Impls {
			if im.Trait != nil {
				continue
			}
			f, ok := im.Fns[name]
			if !ok || !f.HasSelf() {
				continue
			}
			sp := f.Item.Sig.SelfParam
			if !(sp.Ref && sp.Mut) || sp.Type != nil {
				return false
			}
			found = true
		}
		return found
	}
	return false
}

// exprText renders a place expression for messages.
func exprText(e syntax.Expr) string {
	switch e := e.(type) {
	case *syntax.PathExpr:
		if len(e.Path.Segments) > 0 {
			return e.Path.Segments[len(e.Path.Segments)-1].Name
		}
	case *syntax.FieldExpr:
		return exprText(e.X) + "." + e.Name
	case *syntax.IndexExpr:
		return exprText(e.X) + "[..]"
	case *syntax.UnaryExpr:
		return e.Op + exprText(e.X)
	case *syntax.ParenExpr:
		return exprText(e.X)
	}
	return "_"
}

// rawDerefOperand returns the `*p` that is the direct operand (through
// parentheses) of a raw borrow, or nil.
func rawDerefOperand(x syntax.Expr) *syntax.UnaryExpr {
	for {
		switch e := x.(type) {
		case *syntax.ParenExpr:
			x = e.X
		case *syntax.UnaryExpr:
			if e.Op == "*" {
				return e
			}
			return nil
		default:
			return nil
		}
	}
}

// unsafeOp reports an unsafe operation outside unsafe code (E0133), and
// one directly in an unsafe fn body when unsafe_op_in_unsafe_fn is denied
// (rustc reports that lint with the same code).
func (ck *checker) unsafeOp(pos syntax.Pos, what string) {
	ck.provenUnsafe()
	switch {
	case ck.unsafeCtx == 0:
		ck.errorf(pos, "E0133", "%s is unsafe and requires unsafe function or block", what)
	case ck.unsafeBlocks == 0 && ck.lintDenied("unsafe_op_in_unsafe_fn"):
		ck.errorf(pos, "E0133", "%s is unsafe and requires unsafe block", what)
	}
}

// unionAccess records a read of a union field outside unsafe code
// (E0133), reported once the function body type-checks.
func (ck *checker) unionAccess(pos syntax.Pos) {
	ck.provenUnsafe()
	msg := "access to union field is unsafe and requires unsafe function or block"
	switch {
	case ck.unsafeCtx == 0:
	case ck.unsafeBlocks == 0 && ck.lintDenied("unsafe_op_in_unsafe_fn"):
		msg = "access to union field is unsafe and requires unsafe block"
	default:
		return
	}
	ck.deferred = append(ck.deferred, CheckError{Pos: pos, Code: "E0133", Msg: msg})
}

// immutPlaceName returns the local a `match`/`let` scrutinee names when it
// is a place of a non-reference type rooted at a local not declared mut
// (a `ref mut` binding in the pattern then cannot borrow it), else "".
func (ck *checker) immutPlaceName(e syntax.Expr) string {
	if e == nil {
		return ""
	}
	t, m, why := ck.placeMutWhy(e)
	if m != 0 || (why != mutBinding && why != mutGuard) || !t.known() || t.Def == refDef || t.Def == ptrDef {
		return ""
	}
	if i := ck.rootVar(e); i >= 0 {
		return ck.vars[i].name
	}
	return ""
}

// captureAccess checks the by-reference captures of a non-move closure as
// borrows taken where the closure is written: a capture conflicting with a
// live loan is reported at the closure, as in rustc.
func (ck *checker) captureAccess(cl *syntax.ClosureExpr) {
	if cl.Move || cl.Async || cl.Pos.Line == 0 || ck.flow.moved == nil || ck.flow.closure > 0 {
		return
	}
	names, muts := ck.captureBorrows(cl, len(ck.vars))
	for _, n := range names {
		for i := len(ck.vars) - 1; i >= 0; i-- {
			if ck.vars[i].name == n {
				kind := accShared
				if muts[n] {
					kind = accMut
				}
				ck.access(i, nil, kind, cl.Pos)
				break
			}
		}
	}
}

// expectValue checks the value of e (of type got) against the expected
// type want (E0308). A tuple expression checked against a tuple type of
// its arity is checked element by element, as rustc reports the elements.
func (ck *checker) expectValue(e syntax.Expr, got, want *Ty) {
	if te, ok := unparenExpr(e).(*syntax.TupleExpr); ok && want.known() && want.Def == tupleDef && len(want.Args) == len(te.Elems) && got.known() && got.Def == tupleDef && len(got.Args) == len(te.Elems) {
		for i, el := range te.Elems {
			ck.expectValue(el, got.Args[i], want.Args[i])
		}
		return
	}
	if ck.mutRefCoerceCheck(startPos(e), got, want) {
		return
	}
	if ck.refIntoOwnParam(got, want) {
		ck.errorf(startPos(e), "E0308", "mismatched types: expected `%s`, found `%s`", want, got)
		return
	}
	ck.expect(startPos(e), got, want, "E0308")
}

// reinitPendingParts drops any pending partial moves of local i recorded while
// evaluating the RHS of an assignment whose LHS re-initializes path
// (e.g. `self.inner = self.inner.allow_nul(allow)`).
func (ck *checker) reinitPendingParts(i int, path []string) {
	if len(ck.flow.pendingParts) == 0 {
		return
	}
	if t := ck.vars[i].ty; t.known() && t.Def.Kind == TDUnion {
		path = nil
	}
	kept := ck.flow.pendingParts[:0]
	for _, m := range ck.flow.pendingParts {
		if m.idx == i && len(path) <= len(m.path) && overlaps(path, m.path) {
			continue
		}
		kept = append(kept, m)
	}
	ck.flow.pendingParts = kept
}

// osStringMethods and osStrMethods are std::ffi::OsString / OsStr (and
// OsStringExt / OsStrExt) methods not already on String / str. Because gorust
// aliases OsString to String and OsStr to str on Linux, crates that use
// OsString/OsStr/Path/args_os call these on String/str values.
var (
	osStringMethods = words("as_encoded_bytes as_os_str clamp_to display from_encoded_bytes_unchecked from_vec from_wide into_boxed_os_str into_encoded_bytes into_string into_vec slice_encoded_bytes to_os_string to_str to_string_lossy")
	osStrMethods    = words("as_encoded_bytes as_os_str display encode_wide from_bytes from_encoded_bytes_unchecked into_os_string new slice_encoded_bytes to_os_string to_str to_string_lossy")
	osStrTriggers   = words("OsString OsStr OsStringExt OsStrExt args_os var_os vars_os Path PathBuf")
)

// isOsStrMethod reports whether name is a std::ffi::OsString / OsStr method
// called on String / str in a crate that uses OsString / OsStr APIs.
func (ck *checker) isOsStrMethod(d *TypeDef, name string) bool {
	switch d {
	case stringDef:
		if !osStringMethods[name] {
			return false
		}
	case strDef:
		if !osStrMethods[name] {
			return false
		}
	default:
		return false
	}
	return ck.crateUsesOsStr()
}

func (ck *checker) crateUsesOsStr() bool {
	for m := ck.mod; m != nil; m = m.Parent {
		for k := range osStrTriggers {
			if _, ok := m.Types[k]; ok {
				return true
			}
			if _, ok := m.Values[k]; ok {
				return true
			}
		}
	}
	if ck.file == nil {
		return false
	}
	found := false
	var checkTree func(t *syntax.UseTree)
	checkTree = func(t *syntax.UseTree) {
		if found || t == nil {
			return
		}
		for _, seg := range t.Path {
			if osStrTriggers[seg] || seg == "ffi" {
				found = true
				return
			}
		}
		for _, g := range t.Children {
			checkTree(g)
		}
	}
	visitSyntax(ck.file, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.Path:
			for _, seg := range x.Segments {
				if osStrTriggers[seg.Name] {
					found = true
					return false
				}
			}
		case *syntax.UseItem:
			checkTree(x.Tree)
		}
		return !found
	})
	return found
}

// isOpenADT reports whether t is a user struct or enum with an argument still
// unknown (`let result = a.concat(b);` typed TinyAsciiStr<_> until a later use).
func isOpenADT(t *Ty) bool {
	if !t.known() || t.Def == nil || (t.Def.Kind != TDStruct && t.Def.Kind != TDEnum) || len(t.Args) == 0 {
		return false
	}
	for _, a := range t.Args {
		if a == nil || (!a.known() && a.Const == nil) {
			return true
		}
	}
	return false
}

// resolvePendingArg fixes the type of a pending `let` binding (an open user
// type, or unknown after a call the checker could not type) when it is passed
// as a whole to a by-value parameter of a concrete user struct or enum type:
// that admits no coercion, so the parameter's type is the binding's
// (`Subtag::from_tinystr_unvalidated(result)` pins result's const argument),
// and the interpreter evaluates the initializer with it.
func (ck *checker) resolvePendingArg(arg syntax.Expr, param *Ty) {
	i := ck.varIdx(arg)
	if i < 0 || ck.vars[i].pending == nil || !param.known() || !isConcrete(param) || param.Def == nil || (param.Def.Kind != TDStruct && param.Def.Kind != TDEnum) || param.Def == vecDef {
		return
	}
	if vt := ck.vars[i].ty; vt.known() && vt.Def != param.Def {
		return
	}
	ck.vars[i].pending.Inferred = param
	ck.vars[i].ty = param
	ck.vars[i].pending = nil
}

// isCallExpr reports whether e is a function or method call.
func isCallExpr(e syntax.Expr) bool {
	switch unparenExpr(e).(type) {
	case *syntax.CallExpr, *syntax.MethodCallExpr:
		return true
	}
	return false
}

// pollTryMismatch reports `x?` (x an Option or Result) in a function
// returning Poll r that has no FromResidual impl for it: certain only when
// r's payload is known.
func pollTryMismatch(x, r *Ty) bool {
	a := r.arg(0)
	if !a.known() {
		return false
	}
	if x.Def == optionDef {
		return true
	}
	switch a.Def {
	case resultDef:
		return false
	case optionDef:
		b := a.arg(0)
		return b.known() && b.Def != resultDef
	}
	return true
}
