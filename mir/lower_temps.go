package mir

import (
	"unicode"
	"unicode/utf8"

	"github.com/TechDufus/go-rust/syntax"
)

// stdMethodBorrowsRecv reports whether the std method m on an owned receiver
// of type t takes `&self` / `&mut self` (so a temporary receiver is only
// borrowed by the call and rustc drops it at the end of the statement).
func stdMethodBorrowsRecv(t *Type, m string) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case TyVec, TyString, TyHashMap, TyHashSet, TyArray:
		if m == "len" || m == "is_empty" {
			return true
		}
	}
	switch t.Kind {
	case TyOption:
		switch m {
		case "is_some", "is_none", "as_ref", "as_mut", "as_deref", "as_deref_mut", "iter", "iter_mut":
			return true
		}
	case TyResult:
		switch m {
		case "is_ok", "is_err", "as_ref", "as_mut", "as_deref", "iter", "iter_mut":
			return true
		}
	case TyVec, TyArray:
		switch m {
		case "iter", "iter_mut", "first", "last", "first_mut", "last_mut", "get", "get_mut", "contains", "capacity", "as_slice", "as_mut_slice",
			"windows", "chunks", "binary_search", "starts_with", "ends_with", "front", "back", "front_mut", "back_mut", "peek":
			return true
		}
	case TyString:
		switch m {
		case "as_str", "as_bytes", "chars", "bytes", "lines", "contains", "starts_with", "ends_with", "trim", "capacity", "split_whitespace", "find":
			return true
		}
	case TyHashMap:
		switch m {
		case "get", "get_mut", "contains_key", "keys", "values", "iter", "iter_mut", "values_mut":
			return true
		}
	case TyHashSet:
		switch m {
		case "contains", "iter", "get":
			return true
		}
	}
	return false
}

// dropInFlightStmtTemps drops, innermost first, the unnamed temporaries of the
// statements being lowered that are borrowed until their statement ends
// (constTemps), before control leaves them (`return`, `?`). forget removes
// them from the pending set: the path that returns is the only one that owned
// them.
func (fb *fnBuilder) dropInFlightStmtTemps(forget bool) {
	if fb.termSet(fb.cur) {
		return
	}
	if len(fb.constTemps) > 0 {
		for id := len(fb.fn.Locals) - 1; id >= 0; id-- {
			if !fb.constTemps[LocalID(id)] {
				continue
			}
			if !fb.movedLocals[LocalID(id)] {
				fb.emitDropLocal(LocalID(id))
			}
			if forget {
				delete(fb.constTemps, LocalID(id))
			}
		}
	}
	for i := len(fb.loopTempStack) - 1; i >= 0; i-- {
		fb.dropTempList(fb.loopTempStack[i])
	}
}

// markExtended records the `&` expressions of a `let` initializer whose
// operand temporaries live as long as the binding (rustc's extended
// temporaries): the initializer itself, and the operands of tuple, array and
// struct literals, tuple-struct / variant constructor calls, casts and block
// tails that are themselves extending.
func (fb *fnBuilder) markExtended(e syntax.Expr) {
	switch x := unwrapParens(e).(type) {
	case *syntax.RefExpr:
		if x.Raw {
			return
		}
		if fb.extendedRefs == nil {
			fb.extendedRefs = map[*syntax.RefExpr]bool{}
		}
		fb.extendedRefs[x] = true
		fb.markExtended(x.X)
	case *syntax.CastExpr:
		fb.markExtended(x.X)
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			fb.markExtended(el)
		}
	case *syntax.ArrayExpr:
		for _, el := range x.Elems {
			fb.markExtended(el)
		}
	case *syntax.StructExpr:
		for _, f := range x.Fields {
			fb.markExtended(f.Value)
		}
	case *syntax.CallExpr:
		if pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
			name := pe.Path.Segments[len(pe.Path.Segments)-1].Name
			if r, _ := utf8.DecodeRuneInString(name); unicode.IsUpper(r) {
				for _, a := range x.Args {
					fb.markExtended(a)
				}
			}
		}
	case *syntax.BlockExpr:
		if x.Async || x.Const || x.Label != "" || len(x.Stmts) == 0 {
			return
		}
		if es, ok := x.Stmts[len(x.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
			fb.markExtended(es.Expr)
		}
	}
}

// holdTempExt keeps an extended temporary alive until the end of the scope of
// the `let` statement being lowered (not the nested block that made it).
func (fb *fnBuilder) holdTempExt(op Operand) {
	d := fb.stmtDepth - 1
	if d < 0 || d >= len(fb.scopeDropVars) || d == len(fb.scopeDropVars)-1 {
		fb.holdTemp(op)
		return
	}
	if op.Kind == OpConst || len(op.Place.Projs) != 0 || fb.movedLocals == nil {
		return
	}
	id := op.Place.Local
	if int(id) >= len(fb.fn.Locals) || fb.fn.Locals[id].Name != "" || !fb.l.needsDrop(op.Place.Type) || fb.movedLocals[id] {
		return
	}
	fb.scopeDropVars[d] = append(fb.scopeDropVars[d], id)
}

// markPlaceTemp handles an owned rvalue e used as a place (`make().field`,
// `(*make_box()).m()`, `make_vec()[i]`): its temporary lives until the end of
// the enclosing statement, dropping whatever a move out of it left behind.
func (fb *fnBuilder) markPlaceTemp(e syntax.Expr, p Place) {
	_, isBlock := unwrapParens(e).(*syntax.BlockExpr)
	if fb.termSet(fb.cur) || len(p.Projs) != 0 || !(isOwnedRvalue(e) || isBlock) || int(p.Local) >= len(fb.fn.Locals) || fb.fn.Locals[p.Local].Name != "" {
		return
	}
	if t := fb.fn.Locals[p.Local].Type; t != nil && (t.Kind == TyStruct || t.Kind == TyTuple || t.Kind == TyEnum || t.Kind == TyBox || t.Kind == TyVec || t.Kind == TyOption || t.Kind == TyArray) {
		fb.noteBind(p.Local)
		fb.markStmtTemp(p.Local)
	}
}

// markOperandTemp drops the owned rvalue operand e (value op) at the end of
// the statement when the operation only borrows it (`a() == b()`).
func (fb *fnBuilder) markOperandTemp(e syntax.Expr, op Operand) {
	if op.Kind != OpCopy || len(op.Place.Projs) != 0 || !isOwnedRvalue(e) || fb.termSet(fb.cur) {
		return
	}
	fb.markStmtTemp(op.Place.Local)
}

// lateTailTemps makes the temporaries the tail expression of the block being
// lowered (locals from first on) drop after the block's own locals, as
// editions before 2024 do; 2024 drops them first.
func (fb *fnBuilder) lateTailTemps(first int) {
	if fb.mod != nil && fb.mod.Crate != nil && fb.mod.Crate.Edition >= syntax.Edition2024 {
		return
	}
	if len(fb.scopeDropVars) == 0 {
		return
	}
	d := len(fb.scopeDropVars) - 1
	var tail, rest []LocalID
	for _, id := range fb.scopeDropVars[d] {
		if int(id) >= first && fb.fn.Locals[id].Name == "" {
			tail = append(tail, id)
		} else {
			rest = append(rest, id)
		}
	}
	if len(tail) == 0 {
		return
	}
	fb.scopeDropVars[d] = append(tail, rest...)
}

// lowerTerminating lowers e, an operand of `&&` / `||`, as a terminating
// scope: its temporaries drop as soon as the operand has produced its value.
// An operand holding a `let` condition keeps them for the guarded body.
func (fb *fnBuilder) lowerTerminating(e syntax.Expr, want *Type) Operand {
	if hasLetCond(e) {
		return fb.lowerExpr(e, want)
	}
	first := len(fb.fn.Locals)
	restore := fb.enterStmt()
	v := fb.lowerExpr(e, want)
	restore()
	if fb.termSet(fb.cur) || v.Kind != OpCopy || v.Type() == nil || v.Type().Kind != TyBool {
		return v
	}
	pending := false
	for id := first; id < len(fb.fn.Locals); id++ {
		if fb.constTemps[LocalID(id)] {
			pending = true
			break
		}
	}
	if !pending {
		return v
	}
	snap := fb.newTemp(BoolTy)
	fb.emitAssign(snap, Rvalue{Kind: RvUse, Left: v, Type: BoolTy})
	fb.dropStmtGuards(first)
	return Operand{Kind: OpCopy, Place: snap}
}

// hasLetCond reports whether e is, or chains with `&&`, a `let` condition.
func hasLetCond(e syntax.Expr) bool {
	switch x := unwrapParens(e).(type) {
	case *syntax.LetExpr:
		return true
	case *syntax.BinaryExpr:
		return x.Op == "&&" && (hasLetCond(x.L) || hasLetCond(x.R))
	}
	return false
}

// takeStmtTemps removes and returns the statement temporaries (constTemps)
// created from local first on, innermost first, for a construct that drops
// them itself (a `while let` scrutinee's, once per iteration).
func (fb *fnBuilder) takeStmtTemps(first int) []LocalID {
	var ids []LocalID
	for id := len(fb.fn.Locals) - 1; id >= first; id-- {
		if fb.constTemps[LocalID(id)] && !fb.movedLocals[LocalID(id)] {
			ids = append(ids, LocalID(id))
			delete(fb.constTemps, LocalID(id))
		}
	}
	return ids
}

func (fb *fnBuilder) dropTempList(ids []LocalID) {
	for _, id := range ids {
		fb.emitDropLocal(id)
	}
}

// dropInitTempsForElse runs at the start of a `let .. else` block: rustc drops
// the initializer's temporaries (and an owned scrutinee value) before the
// else block runs, extended ones included. Those temporaries are hidden from
// the scope and statement drop lists while the else block is lowered (it
// diverges, and its exits must not drop them again); the returned func puts
// them back for the matching path.
func (fb *fnBuilder) dropInitTempsForElse(first int, val Operand) func() {
	pending := map[LocalID]bool{}
	for id := range fb.constTemps {
		if int(id) >= first && !fb.movedLocals[id] {
			pending[id] = true
		}
	}
	saved := make([][]LocalID, len(fb.scopeDropVars))
	for d, vars := range fb.scopeDropVars {
		saved[d] = vars
		var keep []LocalID
		for _, id := range vars {
			if int(id) >= first && fb.fn.Locals[id].Name == "" && !fb.movedLocals[id] {
				pending[id] = true
			} else {
				keep = append(keep, id)
			}
		}
		fb.scopeDropVars[d] = keep
	}
	valRoot := LocalID(-1)
	if val.Kind == OpCopy && int(val.Place.Local) >= first && fb.fn.Locals[val.Place.Local].Name == "" {
		valRoot = val.Place.Local
		pending[valRoot] = true
	}
	savedConst := map[LocalID]bool{}
	for id := range pending {
		if fb.constTemps[id] {
			savedConst[id] = true
			delete(fb.constTemps, id)
		}
	}
	for id := len(fb.fn.Locals) - 1; id >= first; id-- {
		if pending[LocalID(id)] {
			if LocalID(id) == valRoot {
				fb.emitDropPlace(Place{Local: LocalID(id), Type: fb.fn.Locals[id].Type})
			} else {
				fb.emitDropLocal(LocalID(id))
			}
		}
	}
	return func() {
		copy(fb.scopeDropVars, saved)
		for id := range savedConst {
			if fb.constTemps == nil {
				fb.constTemps = map[LocalID]bool{}
			}
			fb.constTemps[id] = true
		}
	}
}
