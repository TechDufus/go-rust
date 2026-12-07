package interp

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// movesTyExtra extends movesTy for standard and derived types whose Copy-ness
// depends on their kind or type arguments.
func (ck *checker) movesTyExtra(t *Ty) bool {
	if !t.known() {
		return false
	}
	d := t.Def
	switch {
	case d == rangeDefs["Range"] || d == rangeDefs["RangeInclusive"] || d == rangeDefs["RangeFrom"]:
		return true
	case d.Kind == TDNative && (d.Name == "Sender" || d.Name == "Receiver" || d.Name == "SyncSender"):
		return true
	case d.Kind == TDNative && d.Name == "Pin":
		return len(t.Args) == 1 && (ck.movesTy(t.Args[0]) || isMutRefTy(t.Args[0]))
	case (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion) && d.Mod != nil && d.Mod.Crate == ck.in.g.main && d.Derives["Copy"] && len(t.Args) > 0:
		// `#[derive(Copy)]` adds `T: Copy` for every type parameter `T` of the
		// item, even if `T` only appears inside `PhantomData<T>`.
		for _, a := range t.Args {
			if ck.movesTy(a) || isMutRefTy(a) {
				return true
			}
		}
	}
	return false
}

// noteMutRefMove records a move of a `&mut T` local in positions where rustc
// never inserts an automatic reborrow coercion: statement values (`{r};`, `r;`),
// `for _ in r`, untyped `let r2 = r;`, `.await`, and calls to generic `T` params.
func (ck *checker) noteMutRefMove(e syntax.Expr) {
	if ck.flow.moved == nil || ck.flow.partial || e == nil {
		return
	}
	for {
		e = unparenExpr(e)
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
	i := ck.varIdx(e)
	if i < 0 || !isMutRefTy(ck.vars[i].ty) {
		return
	}
	if g := ck.guardVars; i >= g[0] && i < g[1] || i == ck.guardScrut-1 && ck.flow.closure > 0 {
		return
	}
	ck.closureUnique(i, false)
	ck.noteClosureMove(i, e.ExprPos())
	if ck.flow.cond == 0 {
		ck.access(i, nil, accMove, e.ExprPos())
	}
	ck.flow.pending = append(ck.flow.pending, moveAt{i, e.ExprPos()})
}

// noteStmtValueMove records moves for expression statements that evaluate a
// local (or `{local}` value block) by value and discard it (`x;`, `{src};`).
func (ck *checker) noteStmtValueMove(e syntax.Expr) {
	if ck.flow.moved == nil || e == nil {
		return
	}
	u := unparenExpr(e)
	switch x := u.(type) {
	case *syntax.PathExpr:
		ck.noteMove(x)
		ck.noteMutRefMove(x)
	case *syntax.BlockExpr:
		if !x.Async && !x.Const && !x.Try && len(x.Stmts) == 1 {
			if es, ok := x.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
				if _, isPath := unparenExpr(es.Expr).(*syntax.PathExpr); isPath {
					ck.noteMove(x)
					ck.noteMutRefMove(x)
				}
			}
		}
	}
}

// noteValueBlockBorrowMove records a move when `&{x}` or `&mut {x}` borrows a
// single-expression value block `{x}`: the block evaluates `x` by value into a
// temporary before borrowing the temporary.
func (ck *checker) noteValueBlockBorrowMove(x syntax.Expr) {
	if ck.flow.moved == nil || x == nil {
		return
	}
	b, ok := unparenExpr(x).(*syntax.BlockExpr)
	if !ok || b.Async || b.Const || b.Try || len(b.Stmts) != 1 {
		return
	}
	es, ok := b.Stmts[0].(*syntax.ExprStmt)
	if !ok || es.Semi {
		return
	}
	if ck.flow.inMacro > 0 || b.Pos == startPos(es.Expr) {
		return // synthetic macro expansion (e.g. `pin!(f)`)
	}
	ck.noteMove(b)
	ck.noteMutRefMove(b)
}

// noteCallGenericMutRefMoves moves `&mut T` arguments passed to bare generic
// type parameters (e.g. `fn generic<T>(_: T)`, `drop(r)`), where rustc does
// not insert an automatic reborrow.
func (ck *checker) noteCallGenericMutRefMoves(ent any, e *syntax.CallExpr) {
	if ck.flow.moved == nil {
		return
	}
	// If the call has explicit turbofish type arguments (`drop::<&mut U>(x)`),
	// the instantiated parameter type may be `&mut U`, which auto-reborrows.
	if pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
		if seg := pe.Path.Segments[len(pe.Path.Segments)-1]; seg.Args != nil {
			return
		}
	}
	if ne, ok := ent.(*nativeFnEntity); ok && (ne.Name == "drop" || ne.Name == "forget") && len(e.Args) == 1 {
		ck.noteMutRefMove(e.Args[0])
		return
	}
	// Trait associated function `Other::handle(value)` where the trait method
	// takes a generic type parameter `T` and there is a blanket impl of that trait
	// (`borrowck__mut-borrow-in-loop-2.rs`): rustc does not insert an auto-reborrow.
	if ai, ok := ent.(*assocItem); ok && ai.Trait != nil {
		if f, ok := ai.Trait.Fns[ai.Name]; ok && f.Item != nil {
			hasBlanket := false
			for _, bi := range ck.in.g.blanketImpls {
				if bi.Trait == ai.Trait {
					hasBlanket = true
					break
				}
			}
			if hasBlanket {
				sig := &f.Item.Sig
				for i, a := range e.Args {
					if i >= len(sig.Params) {
						break
					}
					pt, ok := sig.Params[i].Type.(*syntax.PathType)
					if !ok || pt.Path == nil || pt.Path.Global || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 {
						continue
					}
					name := pt.Path.Segments[0].Name
					if isTypeParam(&sig.Generics, name) || (ai.Trait.Item != nil && isTypeParam(&ai.Trait.Item.Generics, name)) {
						ck.noteMutRefMove(a)
					}
				}
			}
		}
		return
	}
	fd, ok := ent.(*FnDef)
	if !ok || fd.Item == nil {
		return
	}
	sig := &fd.Item.Sig
	for i, a := range e.Args {
		if i >= len(sig.Params) {
			break
		}
		pt, ok := sig.Params[i].Type.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.Global || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 {
			continue
		}
		name := pt.Path.Segments[0].Name
		if isTypeParam(&sig.Generics, name) {
			ck.noteMutRefMove(a)
		}
	}
}

// consumesSelfExtra extends consumesSelf for `Pin<&mut T>` methods taking self
// by value (`get_mut`, `into_inner`, etc.) and user methods with explicit
// `self: Pin<&mut Self>`.
func (ck *checker) consumesSelfExtra(recv *Ty, name string) bool {
	if !recv.known() {
		return false
	}
	if recv.Def.Kind == TDNative && recv.Def.Name == "Pin" && len(recv.Args) == 1 && isMutRefTy(recv.Args[0]) {
		switch name {
		case "get_mut", "into_inner", "into_inner_unchecked", "into_ref", "map_unchecked", "map_unchecked_mut":
			return true
		}
		// User method on `T` with `self: Pin<&mut Self>`.
		if inner := recv.Args[0].arg(0); inner.known() && inner.Def.Mod != nil && inner.Def.Mod.Crate == ck.in.g.main {
			var m *methodRef
			ck.quiet(func() { m = ck.in.staticMethodOf(inner.Def, name) })
			if m != nil && m.fn != nil && len(m.alts) == 0 && m.fn.Item != nil {
				if sp := m.fn.Item.Sig.SelfParam; sp != nil && sp.Type != nil {
					if pt, ok := sp.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 && pt.Path.Segments[len(pt.Path.Segments)-1].Name == "Pin" {
						return true
					}
				}
			}
		}
	}
	return false
}

// fnOnceParam reports whether t is a type parameter in scope bounded by FnOnce
// and not by Fn, FnMut, or Copy.
func (ck *checker) fnOnceParam(t *Ty) bool {
	if t == nil || t.K != TyParam {
		return false
	}
	fnOnce := false
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, t.Name) {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			switch b.Trait.Segments[len(b.Trait.Segments)-1].Name {
			case "FnOnce":
				fnOnce = true
			case "Fn", "FnMut", "Copy":
				return false
			}
		}
	}
	return fnOnce
}

// markFnOncePassedClosure marks a non-Copy closure passed to a function
// parameter bounded strictly by `FnOnce` (not `Fn`/`FnMut`) as `onceClosures`
// when the function returns that same type parameter `F`, matching rustc's
// closure-kind inference (`let c = to_fn_once(move || ...); c(); c();`).
func (ck *checker) fnOnceRetClosure(fd *FnDef, e *syntax.CallExpr, args []*Ty, ret *Ty) *Ty {
	if fd == nil || fd.Item == nil {
		return ret
	}
	sig := &fd.Item.Sig
	rp, ok := sig.Ret.(*syntax.PathType)
	if !ok || rp.Path == nil || rp.Path.Global || rp.Path.QSelf != nil || len(rp.Path.Segments) != 1 {
		return ret
	}
	retParam := rp.Path.Segments[0].Name
	if !isTypeParam(&sig.Generics, retParam) {
		return ret
	}
	hasOnce, hasMulti := false, false
	for _, b := range paramBounds(&sig.Generics, retParam) {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		switch b.Trait.Segments[len(b.Trait.Segments)-1].Name {
		case "FnOnce":
			hasOnce = true
		case "Fn", "FnMut":
			hasMulti = true
		}
	}
	if !hasOnce || hasMulti {
		return ret
	}
	for i, p := range sig.Params {
		if i >= len(args) {
			break
		}
		pt, ok := p.Type.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.Global || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Name != retParam {
			continue
		}
		a := args[i]
		if a.known() && a.Def == closureDef && ck.uniqueClosures[a] {
			if ck.onceClosures == nil {
				ck.onceClosures = map[*Ty]bool{}
			}
			ck.onceClosures[a] = true
			if ret == nil {
				return a
			}
		}
	}
	return ret
}

func isInferType(t syntax.Type) bool {
	_, ok := t.(*syntax.InferType)
	return ok
}

func patBindsByRef(p syntax.Pat, name string) bool {
	byRef := false
	visitSyntax(p, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok && ip.Name == name && ip.ByRef {
			byRef = true
			return false
		}
		return true
	})
	return byRef
}

// captureMovesExtra supplements captureMoves for:
//  1. `move ||` closures mentioning outer non-Copy or `&mut` locals inside macros
//     or `&mut` locals directly, or pre-2021 field projections;
//  2. non-move closures moving outer non-Copy locals via `ExprStmt` (`a;`) or
//     by-value slice patterns (`let [y, z @ ..] = x;`).
func (ck *checker) captureMovesExtra(cl *syntax.ClosureExpr) {
	if cl.Async || cl.Pos.Line == 0 || ck.flow.moved == nil || ck.flow.closure > 0 {
		return
	}
	limit := len(ck.vars)
	inner := map[string]bool{}
	for _, p := range cl.Params {
		visitSyntax(p.Pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok {
				inner[ip.Name] = true
			}
			return true
		})
	}
	visitSyntax(cl.Body, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok {
			inner[ip.Name] = true
		}
		return true
	})

	pre2021 := ck.in.g.edition != 0 && ck.in.g.edition < syntax.Edition2021
	moveVar := func(name string, mark uint32, allowMutRef bool) {
		if inner[name] {
			return
		}
		for i := limit - 1; i >= 0; i-- {
			v := ck.vars[i]
			if v.name == name && (mark == 0 || v.mark == mark) {
				if _, already := ck.flow.moved[i]; already {
					return
				}
				// Skip if already queued as pending move at this closure pos.
				for _, m := range ck.flow.pending {
					if m.idx == i && m.pos == cl.Pos {
						return
					}
				}
				pe := &syntax.PathExpr{
					ExprBase: syntax.ExprBase{Pos: cl.Pos},
					Path:     &syntax.Path{Pos: cl.Pos, Segments: []syntax.PathSegment{{Pos: cl.Pos, Name: v.name, Mark: v.mark}}},
				}
				if ck.movesTy(v.ty) {
					ck.noteMove(pe)
				} else if allowMutRef && isMutRefTy(v.ty) {
					ck.noteMutRefMove(pe)
				}
				return
			}
		}
	}

	if cl.Move {
		// Find locals only used in `let _ = x;` (not captured in Rust 2021).
		wildOnly := map[string]bool{}
		realUse := map[string]bool{}
		visitSyntax(cl.Body, func(n any) bool {
			switch x := n.(type) {
			case *syntax.LetStmt:
				if _, wild := x.Pat.(*syntax.WildPat); wild && x.Init != nil {
					if pe, ok := unparenExpr(x.Init).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
						wildOnly[pe.Path.Segments[0].Name] = true
						return false
					}
				}
			case *syntax.PathExpr:
				if x.Path != nil && !x.Path.Global && x.Path.QSelf == nil && len(x.Path.Segments) == 1 {
					realUse[x.Path.Segments[0].Name] = true
				}
			case *syntax.MacroCall:
				for _, tok := range x.Tokens {
					if tok.Kind == syntax.Ident {
						realUse[tok.Text] = true
					}
				}
			}
			return true
		})
		// Check macros for captured locals (e.g. `println!("{}", x)`, `assert_eq!((*arc_v)[3], 4)`),
		// `&mut` locals captured by value, and pre-2021 projected fields (`fancy_num.num`).
		projected := map[string]bool{}
		visitSyntax(cl.Body, func(n any) bool {
			if f, ok := n.(*syntax.FieldExpr); ok {
				if pe, ok := unparenExpr(f.X).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					projected[pe.Path.Segments[0].Name] = true
				}
			}
			return true
		})
		visitSyntax(cl.Body, func(n any) bool {
			switch x := n.(type) {
			case *syntax.MacroCall:
				for ti, tok := range x.Tokens {
					if tok.Kind != syntax.Ident {
						continue
					}
					// Skip field names right after `.` unless pre-2021 base.
					if ti > 0 && x.Tokens[ti-1].Text == "." {
						continue
					}
					// In edition 2021, skip `base.field` inside macro tokens when followed by `.`
					// (could be a Copy field like `fancy_num.num`).
					if !pre2021 && ti+1 < len(x.Tokens) && x.Tokens[ti+1].Text == "." {
						continue
					}
					moveVar(tok.Text, 0, true)
				}
			case *syntax.PathExpr:
				if x.Path == nil || x.Path.Global || x.Path.QSelf != nil || len(x.Path.Segments) != 1 {
					return true
				}
				seg := x.Path.Segments[0]
				if wildOnly[seg.Name] && !realUse[seg.Name] {
					return true
				}
				if projected[seg.Name] && !pre2021 {
					return true
				}
				moveVar(seg.Name, seg.Mark, true)
			}
			return true
		})
		return
	}

	// Non-move closure: detect ExprStmt `a;` and by-value slice pattern `let [y, z @ ..] = x;`.
	visitSyntax(cl.Body, func(n any) bool {
		if c, ok := n.(*syntax.ClosureExpr); ok && c != cl {
			return false
		}
		switch x := n.(type) {
		case *syntax.ExprStmt:
			if x.Semi {
				if pe, ok := unparenExpr(x.Expr).(*syntax.PathExpr); ok && pe.Path != nil && !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
					seg := pe.Path.Segments[0]
					moveVar(seg.Name, seg.Mark, true)
				}
			}
		case *syntax.LetStmt:
			if x.Init != nil {
				if ip, ok := x.Pat.(*syntax.IdentPat); ok && !ip.ByRef && (x.Type == nil || isInferType(x.Type)) {
					if pe, ok := unparenExpr(x.Init).(*syntax.PathExpr); ok && pe.Path != nil && !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
						seg := pe.Path.Segments[0]
						moveVar(seg.Name, seg.Mark, true)
					}
				} else if sp, ok := x.Pat.(*syntax.SlicePat); ok && patHasByValueBind(sp) {
					if pe, ok := unparenExpr(x.Init).(*syntax.PathExpr); ok && pe.Path != nil && !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
						seg := pe.Path.Segments[0]
						moveVar(seg.Name, seg.Mark, false)
					}
				}
			}
		}
		return true
	})
}

func patHasByValueBind(p syntax.Pat) bool {
	found := false
	visitSyntax(p, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok && !ip.ByRef && ip.Name != "_" {
			found = true
			return false
		}
		return true
	})
	return found
}

// fruPartMoves checks and records partial moves for struct record update
// (`Foo { a: g, ..f }`): every unmentioned field of `f` is read/moved.
func (ck *checker) fruPartMoves(e *syntax.StructExpr, def *TypeDef, fields []FieldDef, seen map[string]bool) {
	if ck.flow.moved == nil || ck.flow.cond != 0 || ck.flow.closure != 0 || e.Base == nil || def.Kind != TDStruct {
		return
	}
	i, path := ck.placePath(e.Base)
	if i < 0 || len(path) != 0 {
		return
	}
	t := ck.vars[i].ty
	if !t.known() || t.Def != def {
		return
	}
	at := startPos(e)
	for k := range fields {
		fd := &fields[k]
		if seen[fd.Name] {
			continue
		}
		proj := []string{fd.Name}
		if len(ck.flow.partMoved[i]) > 0 && !ck.flow.unreachable {
			ck.partRead(i, ck.vars[i].name, proj, at)
		}
		ft := ck.fieldTy(def, fd, t.Args)
		if ck.movesTy(ft) || isMutRefTy(ft) {
			if ck.implementsDrop(def) {
				ck.errorf(at, "E0509", "cannot move out of type `%s`, which implements the `Drop` trait", def.Name)
			}
			ck.flow.pendingParts = append(ck.flow.pendingParts, partMove{idx: i, path: proj, pos: at})
		}
	}
}

// matchPartMoves records partial moves of a single-arm irrefutable match
// scrutinee (`match x { Foo { f } => {} }`, `match a { [_, _, _x] => {} }`,
// `match x { ((y, _) | (_, y),) => () }`), and reports E0382 when an array or
// struct pattern uses an already-moved element/field.
func (ck *checker) matchPartMoves(e *syntax.MatchExpr, scrutTy *Ty) {
	if ck.flow.moved == nil || ck.flow.cond != 0 || ck.flow.closure != 0 || len(e.Arms) != 1 || e.Arms[0].Guard != nil {
		return
	}
	i, basePath := ck.placePath(unparenExpr(e.X))
	if i < 0 || len(basePath) != 0 {
		return
	}
	vt := ck.vars[i].ty
	if !vt.known() || vt.Def == refDef || vt.Def == ptrDef || vt.Def == boxDef || vt.Def.Kind == TDNative {
		return
	}
	// First check if this pattern reads/moves any already-moved part.
	ck.checkPatPartReads(i, ck.vars[i].name, nil, e.Arms[0].Pat, scrutTy)
	// Then record any new partial moves from this single-arm match.
	ck.recordPatPartMoves(i, nil, e.Arms[0].Pat, scrutTy)
}

func (ck *checker) checkPatPartReads(idx int, name string, prefix []string, p syntax.Pat, t *Ty) {
	if len(ck.flow.partMoved[idx]) == 0 || p == nil || ck.flow.unreachable {
		return
	}
	switch q := p.(type) {
	case *syntax.ParenPat:
		ck.checkPatPartReads(idx, name, prefix, q.Elem, t)
	case *syntax.OrPat:
		for _, a := range q.Alts {
			ck.checkPatPartReads(idx, name, prefix, a, t)
		}
	case *syntax.IdentPat:
		if q.Name != "_" && !ck.isUnitOrConstPat(q.Name) {
			ck.partRead(idx, name, prefix, q.Pos)
		}
		if q.Sub != nil {
			ck.checkPatPartReads(idx, name, prefix, q.Sub, t)
		}
	case *syntax.TuplePat:
		if !t.known() || t.Def != tupleDef {
			return
		}
		for k, el := range q.Elems {
			if k < len(t.Args) {
				ck.checkPatPartReads(idx, name, append(slices.Clone(prefix), strconv.Itoa(k)), el, t.Args[k])
			}
		}
	case *syntax.StructPat:
		if !t.known() || t.Def.Kind != TDStruct {
			return
		}
		for _, f := range q.Fields {
			if fi, ok := t.Def.FieldIdx[f.Name]; ok {
				ft := ck.fieldTy(t.Def, &t.Def.Fields[fi], t.Args)
				ck.checkPatPartReads(idx, name, append(slices.Clone(prefix), f.Name), f.Pat, ft)
			}
		}
	case *syntax.TupleStructPat:
		if !t.known() || t.Def.Kind != TDStruct {
			return
		}
		for k, el := range q.Elems {
			if k < len(t.Def.Fields) {
				ft := ck.fieldTy(t.Def, &t.Def.Fields[k], t.Args)
				ck.checkPatPartReads(idx, name, append(slices.Clone(prefix), strconv.Itoa(k)), el, ft)
			}
		}
	case *syntax.SlicePat:
		if !t.known() || t.Def != arrayDef || t.Len <= 0 || len(t.Args) == 0 {
			return
		}
		elemTy := t.Args[0]
		ck.walkArraySlicePat(q, t.Len, func(elemIdx int, sub syntax.Pat) {
			seg := fmt.Sprintf("[%d]", elemIdx)
			ck.checkPatPartReads(idx, name, append(slices.Clone(prefix), seg), sub, elemTy)
		})
	}
}

func (ck *checker) recordPatPartMoves(idx int, prefix []string, p syntax.Pat, t *Ty) {
	if p == nil {
		return
	}
	switch q := p.(type) {
	case *syntax.ParenPat:
		ck.recordPatPartMoves(idx, prefix, q.Elem, t)
	case *syntax.OrPat:
		// rustc considers all alternatives in an or-pattern as moving!
		for _, a := range q.Alts {
			ck.recordPatPartMoves(idx, prefix, a, t)
		}
	case *syntax.IdentPat:
		if !q.ByRef && q.Sub == nil && len(prefix) > 0 && !ck.isUnitOrConstPat(q.Name) && (ck.movesTy(t) || isMutRefTy(t)) {
			ck.flow.pendingParts = append(ck.flow.pendingParts, partMove{idx: idx, path: slices.Clone(prefix), pos: q.Pos})
		}
		if q.Sub != nil {
			ck.recordPatPartMoves(idx, prefix, q.Sub, t)
		}
	case *syntax.TuplePat:
		if !t.known() || t.Def != tupleDef {
			return
		}
		for k, el := range q.Elems {
			if k < len(t.Args) {
				ck.recordPatPartMoves(idx, append(slices.Clone(prefix), strconv.Itoa(k)), el, t.Args[k])
			}
		}
	case *syntax.StructPat:
		if !t.known() || t.Def.Kind != TDStruct {
			return
		}
		for _, f := range q.Fields {
			if fi, ok := t.Def.FieldIdx[f.Name]; ok {
				ft := ck.fieldTy(t.Def, &t.Def.Fields[fi], t.Args)
				ck.recordPatPartMoves(idx, append(slices.Clone(prefix), f.Name), f.Pat, ft)
			}
		}
	case *syntax.TupleStructPat:
		if !t.known() || t.Def.Kind != TDStruct {
			return
		}
		for k, el := range q.Elems {
			if k < len(t.Def.Fields) {
				ft := ck.fieldTy(t.Def, &t.Def.Fields[k], t.Args)
				ck.recordPatPartMoves(idx, append(slices.Clone(prefix), strconv.Itoa(k)), el, ft)
			}
		}
	case *syntax.SlicePat:
		if !t.known() || t.Def != arrayDef || t.Len <= 0 || len(t.Args) == 0 {
			return
		}
		elemTy := t.Args[0]
		ck.walkArraySlicePat(q, t.Len, func(elemIdx int, sub syntax.Pat) {
			seg := fmt.Sprintf("[%d]", elemIdx)
			ck.recordPatPartMoves(idx, append(slices.Clone(prefix), seg), sub, elemTy)
		})
	}
}

func (ck *checker) isUnitOrConstPat(name string) bool {
	var ent any
	ck.quiet(func() {
		ent = ck.in.resolvePathIn(&syntax.Path{Segments: []syntax.PathSegment{{Name: name}}}, nsValue, ck.mod, nil)
	})
	switch d := ent.(type) {
	case *ConstDef, *VariantDef:
		return true
	case *TypeDef:
		return d.Kind == TDStruct && d.SKind == syntax.UnitStruct
	}
	return false
}

// walkArraySlicePat maps each non-rest element pattern of a SlicePat over a
// fixed-size array of length n to its exact element index (supporting `..` in
// the middle or start/end, as well as `sub @ ..` covering all middle indices).
func (ck *checker) walkArraySlicePat(sp *syntax.SlicePat, n int, fn func(idx int, sub syntax.Pat)) {
	restIdx := -1
	for k, el := range sp.Elems {
		if isSliceRestPat(el) {
			restIdx = k
			break
		}
	}
	if restIdx < 0 {
		for k, el := range sp.Elems {
			if k < n {
				fn(k, el)
			}
		}
		return
	}
	// Elements before `..` have indices 0..restIdx-1.
	for k := 0; k < restIdx && k < n; k++ {
		fn(k, sp.Elems[k])
	}
	// Elements after `..` have indices from the end.
	after := len(sp.Elems) - 1 - restIdx
	for k := 0; k < after; k++ {
		idx := n - after + k
		if idx >= 0 && idx < n {
			fn(idx, sp.Elems[restIdx+1+k])
		}
	}
	// If `..` is bound (`x @ ..` or `ref x @ ..`), it covers indices restIdx..n-after-1.
	if ip, ok := sp.Elems[restIdx].(*syntax.IdentPat); ok && ip.Sub != nil {
		for idx := restIdx; idx < n-after; idx++ {
			fn(idx, &syntax.IdentPat{Pos: ip.Pos, Name: ip.Name, ByRef: ip.ByRef, Mut: ip.Mut})
		}
	}
}

func isSliceRestPat(p syntax.Pat) bool {
	if _, ok := p.(*syntax.RestPat); ok {
		return true
	}
	if ip, ok := p.(*syntax.IdentPat); ok && ip.Sub != nil {
		_, ok := ip.Sub.(*syntax.RestPat)
		return ok
	}
	return false
}

// patHasRefPat reports whether p contains a reference pattern (`&p` / `&mut p`)
// that dereferences the scrutinee.
func patHasRefPat(p syntax.Pat) bool {
	found := false
	visitSyntax(p, func(n any) bool {
		if _, ok := n.(*syntax.RefPat); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

// notePatRefMutClosure marks enclosing closures as unique + mutating when a
// pattern binds `ref mut` on a scrutinee rooted at an outer local.
func (ck *checker) notePatRefMutClosure(p syntax.Pat, scrut syntax.Expr) {
	if ck.flow.closure == 0 || p == nil || scrut == nil {
		return
	}
	target := ck.rootVar(unparenExpr(scrut))
	if target < 0 {
		return
	}
	hasRefMut := false
	visitSyntax(p, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok && ip.ByRef && ip.Mut {
			hasRefMut = true
			return false
		}
		return true
	})
	if hasRefMut {
		ck.closureUnique(target, true)
	}
}

// segOverlaps reports whether two place path segments name overlapping
// projections (handling concrete array indices `[2]`, from-end slice indices
// `[-2]`, and wildcard `[_]`).
func segOverlaps(a, b string) bool {
	if a == b {
		return true
	}
	aIdx := strings.HasPrefix(a, "[") && strings.HasSuffix(a, "]")
	bIdx := strings.HasPrefix(b, "[") && strings.HasSuffix(b, "]")
	if !aIdx || !bIdx {
		return false
	}
	if a == "[_]" || b == "[_]" {
		return true
	}
	// On a dynamically-sized slice, a from-start index `[k]` and a from-end
	// index `[-m]` may refer to the same element.
	aNeg := strings.HasPrefix(a, "[-")
	bNeg := strings.HasPrefix(b, "[-")
	return aNeg != bNeg
}

// ============================================================================
// Phase 2: Wrong-code fixes & Core Borrow/Loan Propagation
// ============================================================================

const unionSeg = "\x00union"

// checkMoveAccess reports E0505 (instead of E0503) before evaluating an
// expression that certainly moves a non-Copy local (or `*box_local`), so an
// active mutable borrow is reported as a move conflict rather than a read.
func (ck *checker) checkMoveAccess(e syntax.Expr) {
	if ck.flow.moved == nil || e == nil {
		return
	}
	u := unparenExpr(e)
	if i := ck.varIdx(u); i >= 0 {
		if ck.condAllowsMoveConflict(i) && ck.movesTy(ck.vars[i].ty) {
			ck.access(i, nil, accMove, u.ExprPos())
		}
		return
	}
	if un, ok := u.(*syntax.UnaryExpr); ok && un.Op == "*" {
		if i := ck.varIdx(unparenExpr(un.X)); i >= 0 && ck.condAllowsMoveConflict(i) {
			vt := ck.vars[i].ty
			if vt.known() && vt.Def == boxDef && len(vt.Args) == 1 && (ck.movesTy(vt.Args[0]) || isMutRefTy(vt.Args[0])) {
				ck.access(i, []string{"*"}, accMove, startPos(u))
			}
		}
	}
}

// checkForIterMoveAccess checks whether moving the `for` loop iterator `e.Iter`
// conflicts with a borrow whose holder is used inside `e.Body` (or after the
// loop): `let el = &v[0]; for _ in v { println!("{}", ***el > 0); }`.
func (ck *checker) checkForIterMoveAccess(iter syntax.Expr, body *syntax.BlockExpr) {
	if ck.flow.moved == nil || ck.flow.cond != 0 || iter == nil || body == nil {
		return
	}
	u := unparenExpr(iter)
	i := ck.varIdx(u)
	if i < 0 || (!ck.movesTy(ck.vars[i].ty) && !isMutRefTy(ck.vars[i].ty)) {
		return
	}
	for bi := 0; bi < len(ck.flow.borrows); bi++ {
		b := ck.flow.borrows[bi]
		if b.target != i || b.ref < 0 || b.ref >= len(ck.vars) {
			continue
		}
		if mentions(body, ck.vars[b.ref].name) == mentionYes {
			ck.errorf(u.ExprPos(), "E0505", "cannot move out of `%s` because it is borrowed", ck.vars[i].name)
			kept := ck.flow.borrows[:0]
			for _, o := range ck.flow.borrows {
				if o.origin != b.origin {
					kept = append(kept, o)
				}
			}
			ck.flow.borrows = kept
			return
		}
	}
}

// isOverloadedIndexAssign reports whether LHS e is an index expression on an
// overloaded IndexMut container (Vec, VecDeque, String, HashMap, BTreeMap),
// where `p[0] = v` takes `&mut p` (E0502/E0499) rather than a direct write (E0506).
func (ck *checker) isOverloadedIndexAssign(lhs syntax.Expr) bool {
	ix, ok := unparenExpr(lhs).(*syntax.IndexExpr)
	if !ok {
		return false
	}
	bt := derefBase(ck.exprTys[ix.X])
	if !bt.known() {
		if pt, _ := ck.placeMut(ix.X); pt.known() {
			bt = derefBase(pt)
		}
	}
	return overloadedIndex(bt)
}

// clearRefReassignLoans drops borrows of `*r` (where `r` is a reference local)
// when `r` itself is overwritten by `r = ...`: the old referent's loans no
// longer refer to the new referent.
func (ck *checker) clearRefReassignLoans(li int) {
	if li < 0 || li >= len(ck.vars) || ck.flow.cond != 0 {
		return
	}
	t := ck.vars[li].ty
	if !t.known() {
		return
	}
	if t.Def != refDef && (t.Def == nil || t.Def.Mod == nil || t.Def.Mod.Crate != ck.in.g.main) && t.K != TyParam {
		return
	}
	kept := ck.flow.borrows[:0]
	for _, b := range ck.flow.borrows {
		if b.target == li && len(b.path) > 0 && b.path[0] == "*" {
			continue
		}
		kept = append(kept, b)
	}
	ck.flow.borrows = kept
}

// noteAssignLoans records loans transferred by reassigning a reference local
// (`_w = &v`), even inside an `if` branch (conditional borrow flow).
func (ck *checker) noteAssignLoans(lhs, rhs syntax.Expr) {
	if ck.flow.moved == nil || len(ck.flow.frames) == 0 {
		return
	}
	li := ck.varIdx(unparenExpr(lhs))
	if li < 0 || li >= len(ck.vars) {
		return
	}
	t := ck.vars[li].ty
	if !t.known() {
		if !ck.rhsCallReturnsLifetimeAssoc(rhs) {
			return
		}
	} else if t.Def != refDef && (t.Def == nil || t.Def.Mod == nil || t.Def.Mod.Crate != ck.in.g.main) && t.K != TyParam {
		return
	}
	loans := ck.loansOf(rhs, 0)
	if len(loans) == 0 {
		return
	}
	// Find the declaring frame of li (conservative: 0 if declared before current frame).
	frame := 0
	for _, b := range ck.flow.borrows {
		if b.ref == li && b.frame < len(ck.flow.frames) {
			frame = b.frame
			break
		}
	}
	for _, l := range loans {
		if l.target == li {
			continue // self-reborrow (`dst = &mut dst[n..]`) replaces `dst`, not borrows it
		}
		ck.flow.borrows = append(ck.flow.borrows, borrowRec{
			ref: li, target: l.target, path: l.path, mut: l.mut, frame: frame, origin: l.origin,
		})
	}
}

// rhsCallReturnsLifetimeAssoc reports whether rhs is a call to a user function
// whose declared return type is a qualified associated type mentioning a
// lifetime (e.g. `<T as Foo<'a>>::Bar`), so an unannotated local receiving it
// still carries the returned loans even though its resolved *Ty is unknown.
func (ck *checker) rhsCallReturnsLifetimeAssoc(rhs syntax.Expr) bool {
	ce, ok := unparenExpr(rhs).(*syntax.CallExpr)
	if !ok {
		return false
	}
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
		return false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd.Item == nil || fd.Item.Sig.Ret == nil || fd.Mod == nil || fd.Mod.Crate != ck.in.g.main {
		return false
	}
	pt, ok := unparenType(fd.Item.Sig.Ret).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf == nil {
		return false
	}
	return len(typeLifetimes(fd.Item.Sig.Ret)) > 0
}

// noteLetBorrowExtra2 supplements noteBorrow for:
//  1. explicit reborrows `let alias: &mut T = s;` / `let alias: &T = s;`
//  2. destructuring patterns `let (_, thing) = my_stuff.iter().next().unwrap();`
//  3. `let _map = BTreeMap::from_iter(...)` / `let a = display_len(&x)` where
//     type annotations or Drop holders keep loans alive.
func (ck *checker) noteLetBorrowExtra2(s *syntax.LetStmt, mark int) {
	if ck.flow.moved == nil || len(ck.flow.frames) == 0 || s.Init == nil || mark >= len(ck.vars) {
		return
	}
	frame := len(ck.flow.frames) - 1
	// Case 1: explicit `&mut T` / `&T` reborrow of a `&mut` local:
	// `let alias: &'static mut String = s;`
	if ip, ok := s.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil {
		if rt, isRef := unparenType(s.Type).(*syntax.RefType); isRef {
			ref := len(ck.vars) - 1
			if ref >= mark && ck.vars[ref].name == ip.Name {
				saved := ck.vars
				ck.vars = ck.vars[:ref]
				si := ck.varIdx(unparenExpr(s.Init))
				ck.vars = saved
				if si >= 0 && isMutRefTy(ck.vars[si].ty) {
					ck.flow.origins++
					ck.flow.borrows = append(ck.flow.borrows, borrowRec{
						ref: ref, target: si, path: []string{"*"}, mut: rt.Mut, frame: frame, origin: ck.flow.origins,
					})
				}
			}
		}
		return
	}
	// Case 2: destructuring pattern (`let (_, thing) = expr;`, `let (a, b) = expr;`)
	// attaches the initializer's loans to every bound variable (unless ByRef,
	// which is handled by noteRefBindings).
	if s.Type != nil {
		if _, isPtr := unparenType(s.Type).(*syntax.PtrType); isPtr {
			return
		}
	}
	saved := ck.vars
	ck.vars = ck.vars[:mark]
	loans := ck.loansOf(s.Init, 0)
	ck.vars = saved
	if len(loans) == 0 {
		return
	}
	// If `let (a, b) = x.method(...)` destructures a tuple returned by a user
	// `&self`/`&mut self` method whose tuple elements have distinct lifetimes
	// (e.g. `fn extend<'d>(&mut self, data: &'d [u8]) -> (Option<&Lanes>, &'d [u8])`),
	// only attach `self`'s borrow to the tuple elements that actually capture `self`.
	var elemBorrowsSelf []bool
	if tp, ok := s.Pat.(*syntax.TuplePat); ok {
		if mc, ok := unparenExpr(s.Init).(*syntax.MethodCallExpr); ok {
			elemBorrowsSelf = ck.methodRetTupleBorrowsSelf(mc, len(tp.Elems))
		}
	}
	for i := mark; i < len(ck.vars); i++ {
		if patBindsByRef(s.Pat, ck.vars[i].name) || patBindsBehindRefPat(s.Pat, ck.vars[i].name) {
			continue
		}
		if bt := ck.vars[i].ty; bt.known() && (scalarTy(bt) || bt.Def == tupleDef && len(bt.Args) == 0) {
			continue
		}
		if elemBorrowsSelf != nil {
			if tp, ok := s.Pat.(*syntax.TuplePat); ok {
				elemIdx := patTupleElemIndex(tp, ck.vars[i].name)
				if elemIdx >= 0 && elemIdx < len(elemBorrowsSelf) && !elemBorrowsSelf[elemIdx] {
					continue
				}
			}
		}
		for _, l := range loans {
			ck.flow.borrows = append(ck.flow.borrows, borrowRec{
				ref: i, target: l.target, path: l.path, mut: l.mut, frame: frame, origin: l.origin,
			})
		}
	}
}

// methodLoansExtra handles borrowing method calls that methodLoans misses:
//   - chained std methods: `.next()`, `.unwrap()`, `.expect()`, `.collect()`,
//     `.as_ref()`, `.as_mut()`, `.as_deref()`, `.as_deref_mut()`, `.as_path()`,
//     `.deref()`, `.deref_mut()`, iterAdapters, and stdBorrowMethods on nested receivers;
//   - `dyn Trait` and `Box<dyn Trait>` methods returning references;
//   - user methods returning `Option<&T>`, `Result<&T, E>`, `Struct<'a>`, `Option<Struct<'a>>`;
//   - `(&T)::clone()` when `T` does not implement `Clone` (clones the `&T` ref!).
func (ck *checker) methodLoansExtra(e *syntax.MethodCallExpr, depth int) []loan {
	if depth > 8 {
		return nil
	}
	// 1. Loan-preserving pass-through methods on any receiver expression.
	switch e.Method {
	case "next":
		// `Iterator::next(&mut self) -> Option<Self::Item>` only yields a
		// value borrowing a container when the receiver is a borrowing
		// iterator (e.g. `v.iter().next()`), NOT an owned-item iterator
		// reached via `&mut` (like `stack.last_mut()` or `self.iter`).
		if isBorrowingIterExpr(e.Recv) {
			if ls := ck.loansOf(e.Recv, depth+1); len(ls) > 0 {
				return ls
			}
		}
	case "unwrap", "expect", "unwrap_or", "ok", "err",
		"as_ref", "as_mut", "as_deref", "as_deref_mut", "as_path",
		"deref", "deref_mut":
		if ls := ck.loansOf(e.Recv, depth+1); len(ls) > 0 {
			return ls
		}
	case "collect":
		// `.collect()` only keeps the source borrowed when the iterator yields
		// borrowed items (not after `.cloned()` / `.copied()` / `.map()`).
		if !iterProducesOwned(e.Recv) {
			if ls := ck.loansOf(e.Recv, depth+1); len(ls) > 0 {
				return ls
			}
		}
	default:
		if iterAdapters[e.Method] && e.Method != "copied" && e.Method != "cloned" {
			// `take` / `map` / `filter` also exist on non-iterator types
			// (`PacketSpace::take`, `Option::map`, `Option::filter`) where
			// they are NOT lazy borrowing iterator adapters.
			if (e.Method == "take" || e.Method == "map" || e.Method == "filter") && !isBorrowingIterExpr(e.Recv) {
				break
			}
			if ls := ck.loansOf(e.Recv, depth+1); len(ls) > 0 {
				return ls
			}
		}
	}
	// 2. `(&T)::clone()` when `T` is not known to implement `Clone` clones the
	// shared reference itself and keeps the original borrow alive.
	if e.Method == "clone" && len(e.Args) == 0 {
		rt := ck.exprTys[e.Recv]
		if rt == nil {
			if i := ck.varIdx(unparenExpr(e.Recv)); i >= 0 {
				rt = ck.vars[i].ty
			}
		}
		if rt.known() && rt.Def == refDef && !rt.Mut {
			inner := rt.arg(0)
			if inner != nil && !ck.tyMayImplClone(inner) {
				return ck.loansOf(e.Recv, depth+1)
			}
		}
	}

	// 3. Method on a place/local (including `dyn Trait`, `Box<dyn Trait>`,
	//    `Option<&T>` / `Struct<'_>` return types, and `v.iter()` on nested places).
	recv := unparenExpr(e.Recv)
	i, path := ck.placePath(recv)
	if i < 0 {
		// Receiver is itself a borrowing expression (e.g. `DroppingSlice(&*v).iter()`).
		if _, isStd := stdBorrowMethods[e.Method]; isStd {
			return ck.loansOf(recv, depth+1)
		}
		return nil
	}
	t := ck.exprTys[recv]
	if t == nil {
		t, _ = ck.placeMut(recv)
	}
	if t == nil && len(path) == 0 {
		t = ck.vars[i].ty
	}
	if t == nil {
		return nil
	}
	viaRef := false
	viaSharedRef := false
	for range 4 {
		if !t.known() {
			break
		}
		if t.Def == refDef {
			if !viaRef && !t.Mut {
				viaSharedRef = true
			}
			viaRef = true
			t = t.arg(0)
			continue
		}
		if t.Def == boxDef && len(t.Args) == 1 {
			t = t.arg(0)
			continue
		}
		break
	}
	recvLoans := func(mut bool) []loan {
		// Calling a `&self` method on a Copy shared reference (`self.remaining: &'a [u8]`)
		// borrows the referent behind `'a`, not the pointer slot itself.
		if viaSharedRef && !mut {
			if len(path) == 0 {
				return ck.heldLoans(i)
			}
			return nil
		}
		p := slices.Clone(path)
		if viaRef && (len(p) == 0 || p[len(p)-1] != "*") {
			p = append(p, "*")
		}
		ck.flow.origins++
		out := []loan{{target: i, path: p, mut: mut, origin: ck.flow.origins}}
		if viaRef && len(path) == 0 {
			out = append(out, ck.heldLoans(i)...)
		}
		return out
	}

	// 3a. `dyn Trait` / `Box<dyn Trait>` method lookup.
	if t != nil && t.K == TyDyn {
		if fn := ck.dynTraitMethod(t, e.Method); fn != nil && fn.Item != nil {
			sig := &fn.Item.Sig
			if sp := sig.SelfParam; sp != nil && sp.Ref && sp.Type == nil && sig.Ret != nil {
				if retBorrowsSelf(sig) {
					return recvLoans(sp.Mut)
				}
			}
		}
		return nil
	}
	if !t.known() {
		return nil
	}
	d := t.Def
	// 3b. Std borrowing method on a projected place (e.g. `self.v.iter()`, `a.0.get_mut(0)`).
	if len(path) > 0 {
		switch {
		case d == vecDef || d == stringDef || d == strDef || d == sliceDef || d == arrayDef:
			if mut, ok := stdBorrowMethods[e.Method]; ok {
				return recvLoans(mut)
			}
		case d.Kind == TDNative && stdCollections[d.Name]:
			if mut, ok := stdBorrowMethods[e.Method]; ok {
				return recvLoans(mut)
			}
		}
	}
	// 3c. User method returning `Option<&T>`, `Result<&T, E>`, `Struct<'_>`, `impl Trait` (2024), etc.
	if d.Mod != nil && d.Mod.Crate == ck.in.g.main {
		var m *methodRef
		ck.quiet(func() { m = ck.in.staticMethodOf(d, e.Method) })
		if m == nil {
			if td := ck.derefTargetDef(d); td != nil {
				ck.quiet(func() { m = ck.in.staticMethodOf(td, e.Method) })
			}
		}
		if m != nil && m.fn != nil && len(m.alts) == 0 && m.fn.Item != nil {
			sig := &m.fn.Item.Sig
			if sp := sig.SelfParam; sp != nil && sp.Ref && sp.Type == nil && sig.Ret != nil {
				if _, isRef := sig.Ret.(*syntax.RefType); !isRef && retBorrowsSelf(sig) {
					return recvLoans(sp.Mut)
				}
			}
		}
	}
	return nil
}

func iterProducesOwned(e syntax.Expr) bool {
	for {
		m, ok := unparenExpr(e).(*syntax.MethodCallExpr)
		if !ok {
			return false
		}
		switch m.Method {
		case "cloned", "copied", "map", "filter_map", "flat_map", "into_iter":
			return true
		}
		if iterAdapters[m.Method] {
			e = m.Recv
			continue
		}
		return false
	}
}

// dynTraitMethod looks up method `name` on a `dyn Trait` type (including supertraits).
func (ck *checker) dynTraitMethod(t *Ty, name string) *FnDef {
	if t == nil || t.K != TyDyn {
		return nil
	}
	seen := map[*TraitDef]bool{}
	var search func(td *TraitDef) *FnDef
	search = func(td *TraitDef) *FnDef {
		if td == nil || seen[td] {
			return nil
		}
		seen[td] = true
		if f, ok := td.Fns[name]; ok {
			return f
		}
		for _, sup := range td.Supers {
			if f := search(sup); f != nil {
				return f
			}
		}
		return nil
	}
	for _, tr := range t.Traits {
		if f := search(tr); f != nil {
			return f
		}
	}
	return nil
}

// tyMayImplClone reports whether type t might implement `Clone` (used so
// `(&T)::clone()` is only treated as cloning the reference `&T` when `T`
// certainly does NOT implement `Clone`).
func (ck *checker) tyMayImplClone(t *Ty) bool {
	if t == nil {
		return true
	}
	if t.K == TyParam {
		for _, g := range ck.genericDecls {
			for _, b := range paramBounds(g, t.Name) {
				if b.Trait != nil && len(b.Trait.Segments) > 0 {
					n := b.Trait.Segments[len(b.Trait.Segments)-1].Name
					if n == "Clone" || n == "Copy" {
						return true
					}
				}
			}
		}
		return false
	}
	if !t.known() {
		return true
	}
	d := t.Def
	if d.Mod == nil || d.Mod.Crate == ck.in.g.std || d.Kind == TDPrim || d.Kind == TDNative {
		return true
	}
	if d.Derives["Clone"] || d.Derives["Copy"] {
		return true
	}
	for _, im := range d.Impls {
		if im.Trait != nil && (im.Trait.Name == "Clone" || im.Trait.Name == "Copy") {
			return true
		}
	}
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait != nil && (bi.Trait.Name == "Clone" || bi.Trait.Name == "Copy") {
			return true
		}
	}
	return false
}

// retBorrowsSelf reports whether a `&self` / `&mut self` method's return type
// captures self's lifetime (bare `&T`, `Option<&T>`, `Result<&T, E>`,
// `Struct<'_>`, `Struct<'a>` where `'a` is self's lifetime, or 2024 `impl Trait`).
func retBorrowsSelf(sig *syntax.FnSig) bool {
	if sig.Ret == nil || sig.SelfParam == nil || !sig.SelfParam.Ref {
		return false
	}
	selfLt := sig.SelfParam.Lifetime
	return typeCapturesLifetime(sig.Ret, selfLt, true)
}

func typeCapturesLifetime(t syntax.Type, lt string, allowElided bool) bool {
	if t == nil {
		return false
	}
	switch x := t.(type) {
	case *syntax.ParenType:
		return typeCapturesLifetime(x.Elem, lt, allowElided)
	case *syntax.RefType:
		if x.Lifetime == "'static" {
			return false
		}
		if lt != "" && x.Lifetime == lt {
			return true
		}
		if allowElided && (x.Lifetime == "" || x.Lifetime == "'_") {
			return true
		}
		return typeCapturesLifetime(x.Elem, lt, allowElided)
	case *syntax.TupleType:
		for _, el := range x.Elems {
			if typeCapturesLifetime(el, lt, allowElided) {
				return true
			}
		}
	case *syntax.ArrayType:
		return typeCapturesLifetime(x.Elem, lt, allowElided)
	case *syntax.SliceType:
		return typeCapturesLifetime(x.Elem, lt, allowElided)
	case *syntax.PathType:
		if x.Path == nil || len(x.Path.Segments) == 0 {
			return false
		}
		last := x.Path.Segments[len(x.Path.Segments)-1]
		if last.Args != nil {
			for _, a := range last.Args.Args {
				if a.Lifetime != "" && a.Lifetime != "'static" {
					if lt != "" && a.Lifetime == lt {
						return true
					}
					if allowElided && a.Lifetime == "'_" {
						return true
					}
				}
				if a.Type != nil && typeCapturesLifetime(a.Type, lt, allowElided) {
					return true
				}
			}
		}
	}
	return false
}

// callLoansExtra extends callLoans for:
//   - `Deref::deref(x)` / `DerefMut::deref_mut(x)`
//   - `BTreeMap::from_iter(x)` / `HashMap::from_iter(x)` / `Vec::from_iter(x)`
//   - immediately-invoked closures `(|| ... )()`
//   - user functions returning non-reference types containing an input lifetime
//     (e.g. `S<'a>`, `Option<&'a T>`, `impl Trait` in edition 2024, or unnormalized
//     associated types linking `&'a &'b ()` -> `&'a str`).
func (ck *checker) callLoansExtra(e *syntax.CallExpr, depth int) []loan {
	if depth > 8 {
		return nil
	}
	// Immediately-invoked closure `(|| &greeting)()`.
	if cl, ok := unparenExpr(e.Fn).(*syntax.ClosureExpr); ok && !cl.Async {
		tail := closureTailExpr(cl.Body)
		if tail != nil {
			return ck.loansOf(tail, depth+1)
		}
		return nil
	}
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return nil
	}
	last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
	// `RefCell::new(x)` / `Cell::new(x)` / `Rc::new(x)` / `Arc::new(x)` / `Mutex::new(x)` / `RwLock::new(x)`
	if len(e.Args) == 1 && len(pe.Path.Segments) >= 2 && last == "new" {
		switch pe.Path.Segments[len(pe.Path.Segments)-2].Name {
		case "RefCell", "Cell", "Rc", "Arc", "Mutex", "RwLock", "Pin":
			return ck.loansOf(e.Args[0], depth+1)
		}
	}
	// `Deref::deref(x)` / `DerefMut::deref_mut(x)`
	if len(e.Args) == 1 && len(pe.Path.Segments) >= 2 {
		prev := pe.Path.Segments[len(pe.Path.Segments)-2].Name
		if prev == "Deref" && last == "deref" || prev == "DerefMut" && last == "deref_mut" {
			mut := last == "deref_mut"
			if i, p := ck.placePath(e.Args[0]); i >= 0 {
				if t := ck.vars[i].ty; t.known() && t.Def == refDef && len(p) == 0 {
					p = []string{"*"}
				}
				ck.flow.origins++
				return append([]loan{{target: i, path: p, mut: mut, origin: ck.flow.origins}}, ck.heldLoans(i)...)
			}
			return ck.loansOf(e.Args[0], depth+1)
		}
		if last == "from_iter" && (prev == "BTreeMap" || prev == "HashMap" || prev == "Vec" || prev == "HashSet" || prev == "BTreeSet" || prev == "VecDeque") {
			return ck.loansOf(e.Args[0], depth+1)
		}
	}
	// User function returning a struct/enum/impl-Trait carrying an input lifetime,
	// or linking lifetimes via an `&'a &'b ()` implied bound in another parameter.
	if pe.Path.QSelf != nil || len(pe.Path.Segments) == 1 && !pe.Path.Global && ck.hasVar(last) {
		return nil
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd.Item == nil || fd.Item.Sig.Ret == nil {
		return nil
	}
	sig := &fd.Item.Sig
	// Edition 2024 `-> impl Trait` captures all in-scope lifetimes (RFC 3498).
	if ck.in.g.edition >= syntax.Edition2024 {
		if _, isImpl := unparenType(sig.Ret).(*syntax.ImplTraitType); isImpl {
			var out []loan
			for i, a := range e.Args {
				if i < len(sig.Params) && typeHasAnyRef(sig.Params[i].Type) {
					out = append(out, ck.loansOf(a, depth+1)...)
				}
			}
			return out
		}
	}
	// Collect lifetime parameters mentioned in the return type.
	retLts := typeLifetimes(sig.Ret)
	// Also propagate implied bounds `'b: 'a` from nested `&'a &'b T` in any param.
	if len(retLts) > 0 {
		outlives := impliedParamOutlives(sig)
		changed := true
		for changed {
			changed = false
			for a, bs := range outlives {
				if retLts[a] {
					for b := range bs {
						if !retLts[b] {
							retLts[b] = true
							changed = true
						}
					}
				}
			}
		}
		var out []loan
		for i, p := range sig.Params {
			if i >= len(e.Args) {
				break
			}
			plts := typeLifetimes(p.Type)
			match := false
			for lt := range retLts {
				if plts[lt] {
					match = true
					break
				}
			}
			if match {
				// Passing a closure to an `FnMut(&'a T) -> ...` parameter only
				// borrows the closure's captures during the call, not in the result.
				if _, isCl := unparenExpr(e.Args[i]).(*syntax.ClosureExpr); isCl {
					continue
				}
				// If `p.Type` is `&mut &'a [u8]` with elided outer lifetime `""`,
				// the return type captures `'a` (`buf`'s held loans), NOT `&mut buf`.
				if pRef, ok := unparenType(p.Type).(*syntax.RefType); ok && pRef.Lifetime == "" {
					if re, ok := unparenExpr(e.Args[i]).(*syntax.RefExpr); ok && !re.Raw {
						if si := ck.varIdx(unparenExpr(re.X)); si >= 0 {
							out = append(out, ck.heldLoans(si)...)
							continue
						}
					}
				}
				out = append(out, ck.loansOf(e.Args[i], depth+1)...)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func closureTailExpr(body syntax.Expr) syntax.Expr {
	u := unparenExpr(body)
	if b, ok := u.(*syntax.BlockExpr); ok && !b.Async && len(b.Stmts) > 0 {
		if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
			return es.Expr
		}
		return nil
	}
	return u
}

func typeHasAnyRef(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if rt, ok := n.(*syntax.RefType); ok && rt.Lifetime != "'static" {
			found = true
			return false
		}
		return true
	})
	return found
}

func typeLifetimes(t syntax.Type) map[string]bool {
	out := map[string]bool{}
	visitSyntax(t, func(n any) bool {
		switch x := n.(type) {
		case *syntax.RefType:
			if x.Lifetime != "" && x.Lifetime != "'_" && x.Lifetime != "'static" {
				out[x.Lifetime] = true
			}
		case *syntax.GenericArgs:
			for _, a := range x.Args {
				if a.Lifetime != "" && a.Lifetime != "'_" && a.Lifetime != "'static" {
					out[a.Lifetime] = true
				}
			}
		}
		return true
	})
	return out
}

// impliedParamOutlives extracts `'b: 'a` implied bounds from `&'a &'b T` nested
// references anywhere in the parameter types (including inside QSelf `<&'a &'b () as Trait>::Type`).
// Returns map[a] -> set of b such that `'b: 'a`.
func impliedParamOutlives(sig *syntax.FnSig) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, p := range sig.Params {
		visitSyntax(p.Type, func(n any) bool {
			if outer, ok := n.(*syntax.RefType); ok && outer.Lifetime != "" && outer.Lifetime != "'_" && outer.Lifetime != "'static" {
				if inner, ok := unparenType(outer.Elem).(*syntax.RefType); ok && inner.Lifetime != "" && inner.Lifetime != "'_" && inner.Lifetime != "'static" && inner.Lifetime != outer.Lifetime {
					if out[outer.Lifetime] == nil {
						out[outer.Lifetime] = map[string]bool{}
					}
					out[outer.Lifetime][inner.Lifetime] = true
				}
			}
			return true
		})
	}
	return out
}

// noteCallOutParamLoans records loans stored into a `&mut` output parameter
// when a function links a lifetime `'a` between an input parameter and a `&mut`
// parameter (`fn save_ref<'a>(refr: &'a i32, to: &mut [&'a i32])`), or when a
// method/trait call like `Push::push(&c, Box::new(|| y = 0))` stores a closure
// into a container.
func (ck *checker) noteCallOutParamLoans(fd *FnDef, e *syntax.CallExpr) {
	if ck.flow.moved == nil || len(ck.flow.frames) == 0 || fd == nil || fd.Item == nil {
		return
	}
	sig := &fd.Item.Sig
	if len(sig.Params) != len(e.Args) {
		return
	}
	// Check for `&mut` (or `&RefCell<...>`) output parameter sharing a lifetime
	// with another parameter.
	for j, dstP := range sig.Params {
		dstRef, ok := unparenType(dstP.Type).(*syntax.RefType)
		if !ok {
			continue
		}
		// Must be `&mut ...` or `&RefCell<...>` (interior mutability container).
		isInteriorMut := false
		if !dstRef.Mut {
			if pt, ok := unparenType(dstRef.Elem).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 && pt.Path.Segments[len(pt.Path.Segments)-1].Name == "RefCell" {
				isInteriorMut = true
			}
		}
		if !dstRef.Mut && !isInteriorMut {
			continue
		}
		dstLts := typeLifetimes(dstRef.Elem)
		if len(dstLts) == 0 {
			continue
		}
		// Extract the destination local from arg j (`&mut out` or `&c`).
		dstArg := unparenExpr(e.Args[j])
		if re, ok := dstArg.(*syntax.RefExpr); ok && !re.Raw {
			dstArg = unparenExpr(re.X)
		}
		dstIdx := ck.varIdx(dstArg)
		if dstIdx < 0 {
			continue
		}
		for i, srcP := range sig.Params {
			if i == j {
				continue
			}
			srcLts := typeLifetimes(srcP.Type)
			shared := false
			for lt := range dstLts {
				if srcLts[lt] {
					shared = true
					break
				}
			}
			// Also check lifetime parameter bounds `'f: 'c`.
			if !shared {
				for _, gp := range sig.Generics.Params {
					if gp.Kind == syntax.LifetimeParam && srcLts[gp.Name] {
						for _, b := range gp.Bounds {
							if b.Trait == nil && dstLts[b.Lifetime] {
								shared = true
								break
							}
						}
					}
				}
			}
			if !shared {
				continue
			}
			// If `srcP` is `&mut Wrapper<'a>` / `&Wrapper<'a>` whose outer
			// reference lifetime is elided (`""`), the outer borrow of a local
			// (`&mut iter`) does not share `'a` with `dstP` — only `iter`'s
			// held loans (if any) could escape into `dstP`.
			if srcRef, ok := unparenType(srcP.Type).(*syntax.RefType); ok && srcRef.Lifetime == "" {
				if re, ok := unparenExpr(e.Args[i]).(*syntax.RefExpr); ok && !re.Raw {
					if si := ck.varIdx(unparenExpr(re.X)); si >= 0 {
						loans := ck.heldLoans(si)
						frame := len(ck.flow.frames) - 1
						for _, l := range loans {
							ck.flow.borrows = append(ck.flow.borrows, borrowRec{
								ref: dstIdx, target: l.target, path: l.path, mut: l.mut, frame: frame, origin: l.origin,
							})
						}
						continue
					}
				}
			}
			loans := ck.loansOf(e.Args[i], 0)
			if len(loans) == 0 {
				continue
			}
			frame := len(ck.flow.frames) - 1
			for _, l := range loans {
				ck.flow.borrows = append(ck.flow.borrows, borrowRec{
					ref: dstIdx, target: l.target, path: l.path, mut: l.mut, frame: frame, origin: l.origin,
				})
			}
		}
	}
}

// userDropGlueExtra extends userDropGlue for std containers (`Vec`, `BTreeMap`,
// `HashMap`, `Option`, `Result`, tuples, `Box`) wrapping a `userDropGlue` type
// or `PeekMut` / `Ref` / `RefMut` / `MutexGuard`.
func (ck *checker) userDropGlueExtra(t *Ty, depth int) bool {
	if !t.known() || depth > 8 {
		return false
	}
	d := t.Def
	if d.Kind == TDNative {
		switch d.Name {
		case "PeekMut", "Ref", "RefMut", "MutexGuard", "RwLockReadGuard", "RwLockWriteGuard":
			return true
		case "BTreeMap", "HashMap", "BTreeSet", "HashSet", "VecDeque", "BinaryHeap":
			for _, a := range t.Args {
				if ck.userDropGlue(a, depth+1) || ck.userDropGlueExtra(a, depth+1) {
					return true
				}
			}
		}
		return false
	}
	if d == optionDef || d == resultDef || d == tupleDef || d == vecDef || d == boxDef || d == arrayDef {
		for _, a := range t.Args {
			if ck.userDropGlue(a, depth+1) || ck.userDropGlueExtra(a, depth+1) {
				return true
			}
		}
	}
	return false
}

// exprHasDropTemp reports whether expression e directly creates or returns a
// value whose type has Drop glue (e.g. `foo.f()` returning `Option<Bar<'_>>`,
// `heap.peek_mut()`, `(borrow, ())`, `DroppingSlice(&*v).iter()`).
func (ck *checker) exprHasDropTemp(e syntax.Expr) bool {
	if e == nil {
		return false
	}
	if t := ck.exprTys[e]; t.known() && (ck.userDropGlue(t, 0) || ck.userDropGlueExtra(t, 0)) {
		return true
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.MethodCallExpr:
		if x.Method == "peek_mut" {
			return true
		}
		if ck.exprHasDropTemp(x.Recv) {
			return true
		}
		// Check declared return type of user method for Drop-implementing struct.
		if rt := derefBase(ck.exprTys[x.Recv]); rt.known() && rt.Def.Mod != nil && rt.Def.Mod.Crate == ck.in.g.main {
			var m *methodRef
			ck.quiet(func() { m = ck.in.staticMethodOf(rt.Def, x.Method) })
			if m != nil && m.fn != nil && len(m.alts) == 0 && m.fn.Item != nil && m.fn.Item.Sig.Ret != nil {
				if ck.syntaxTypeHasUserDrop(m.fn.Item.Sig.Ret) {
					return true
				}
			}
		}
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			if ck.exprHasDropTemp(el) {
				return true
			}
			if i := ck.varIdx(unparenExpr(el)); i >= 0 && ck.dropHolder(i) {
				return true
			}
		}
	case *syntax.ArrayExpr:
		for _, el := range x.Elems {
			if ck.exprHasDropTemp(el) {
				return true
			}
		}
	case *syntax.CallExpr:
		if pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr); ok && pe.Path != nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
			if td, ok := ent.(*TypeDef); ok && ck.implementsDrop(td) {
				return true
			}
			if len(pe.Path.Segments) >= 2 && pe.Path.Segments[len(pe.Path.Segments)-1].Name == "from_iter" {
				for _, a := range x.Args {
					if ck.exprHasDropTemp(a) {
						return true
					}
				}
			}
		}
	}
	return false
}

func (ck *checker) syntaxTypeHasUserDrop(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
			if td, ok := ent.(*TypeDef); ok && td.Mod != nil && td.Mod.Crate == ck.in.g.main && ck.implementsDrop(td) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// holdScrutDropLoans keeps loans of a Drop-holding match / if-let / while-let
// scrutinee alive for the entire body of the arm/branch (even if matched by `_`).
func (ck *checker) holdScrutDropLoans(scrut syntax.Expr) int {
	if ck.flow.moved == nil || scrut == nil || !ck.exprHasDropTemp(scrut) {
		return 0
	}
	loans := ck.loansOf(scrut, 0)
	if len(loans) == 0 {
		return 0
	}
	ck.flow.calls++
	id := ck.flow.calls
	for _, l := range loans {
		ck.flow.borrows = append(ck.flow.borrows, borrowRec{
			ref: -1, target: l.target, path: l.path, mut: l.mut, origin: l.origin, call: id,
		})
	}
	return id
}

// noteCondLoans records loans on pattern bindings of `if let` / `while let`
// (and match arms) when the scrutinee expression holds loans (e.g. `foo.get()`)
// OR is a reference matched with match ergonomics (`match bar { Some(baz) => ... }`)
// OR is a slice/array/box matched with `ref` bindings (`let [ref first, ..] = *s;`,
// `match *x { Cycle::Node(ref mut y) => ... }`, `match a { [1, 2, ref tail @ ..] => tail }`).
func (ck *checker) notePatBorrowExtra(p syntax.Pat, scrut syntax.Expr, mark int, isLet bool) {
	if ck.flow.moved == nil || len(ck.flow.frames) == 0 || scrut == nil || mark >= len(ck.vars) {
		return
	}
	frame := len(ck.flow.frames) - 1
	u := unparenExpr(scrut)

	// 1. `let ref y = a;` where `a` is `&mut T` (noteRefBindings skips `refDef`).
	if ip, ok := p.(*syntax.IdentPat); ok && ip.ByRef {
		if target, path := ck.placePath(u); target >= 0 && target < mark {
			if t := ck.vars[target].ty; t.known() && t.Def == refDef {
				for i := len(ck.vars) - 1; i >= mark; i-- {
					if ck.vars[i].name == ip.Name {
						ck.flow.origins++
						ck.flow.borrows = append(ck.flow.borrows, borrowRec{
							ref: i, target: target, path: path, mut: ip.Mut, frame: frame, origin: ck.flow.origins,
						})
						break
					}
				}
				return
			}
		}
	}

	// 2. `match *x { Cycle::Node(ref mut y) => ... }` where `x: Box<T>`.
	if target, path := ck.placePath(u); target >= 0 && target < mark {
		vt := ck.vars[target].ty
		if vt.known() && vt.Def == boxDef {
			var walkBox func(q syntax.Pat)
			walkBox = func(q syntax.Pat) {
				switch k := q.(type) {
				case *syntax.ParenPat:
					walkBox(k.Elem)
				case *syntax.OrPat:
					for _, a := range k.Alts {
						walkBox(a)
					}
				case *syntax.IdentPat:
					if k.ByRef {
						for i := len(ck.vars) - 1; i >= mark; i-- {
							if ck.vars[i].name == k.Name {
								ck.flow.origins++
								ck.flow.borrows = append(ck.flow.borrows, borrowRec{
									ref: i, target: target, path: path, mut: k.Mut, frame: frame, origin: ck.flow.origins,
								})
								break
							}
						}
					}
					if k.Sub != nil {
						walkBox(k.Sub)
					}
				case *syntax.TupleStructPat:
					for _, el := range k.Elems {
						walkBox(el)
					}
				case *syntax.StructPat:
					for _, f := range k.Fields {
						walkBox(f.Pat)
					}
				case *syntax.TuplePat:
					for _, el := range k.Elems {
						walkBox(el)
					}
				}
			}
			walkBox(p)
		}

		// 3. Match ergonomics on `&mut Enum` / `&Enum` (e.g. `match bar { Some(baz) => ... }`)
		//    and `&mut Struct` / `&Struct` (`let Self { core, buffer, pos } = self;`):
		//    pattern has no leading `&` / `&mut`, and bindings are implicitly by-ref.
		if vt.known() && vt.Def == refDef && len(path) == 0 && !patStartsWithRef(p) {
			if inner := vt.arg(0); inner.known() && (inner.Def.Kind == TDEnum || inner.Def.Kind == TDStruct || inner.Def == tupleDef) {
				// Record field-specific paths for struct/tuple destructuring so
				// disjoint fields (`self.core` vs `self.buffer`) do not conflict.
				fieldPaths := map[string][]string{}
				if inner.Def.Kind == TDStruct || inner.Def == tupleDef {
					collectPatFieldPaths(p, []string{"*"}, fieldPaths)
				}
				for i := mark; i < len(ck.vars); i++ {
					if ck.vars[i].name == "_" || patBindsByRef(p, ck.vars[i].name) {
						continue
					}
					bt := ck.vars[i].ty
					isMut := vt.Mut
					if bt.known() && bt.Def == refDef {
						isMut = vt.Mut && bt.Mut
					}
					bp := []string{"*"}
					if fp, ok := fieldPaths[ck.vars[i].name]; ok {
						bp = fp
					}
					ck.flow.origins++
					ck.flow.borrows = append(ck.flow.borrows, borrowRec{
						ref: i, target: target, path: bp, mut: isMut, frame: frame, origin: ck.flow.origins,
					})
				}
			}
		}

		// 4. Slice/array patterns: `let [ref first, ref second, ..] = *s;`,
		//    `match a { [1, 2, ref tail @ ..] => tail }`, `match vb { &mut [_a, ref tail @ ..] => ... }`.
		ck.noteSlicePatRefLoans(p, target, path, u, mark, frame)
	}

	// 5. Scrutinee expression holding loans (`while let Some(Ok(string)) = foo.get()`).
	//    Skip for `let` statements, which already call `noteBorrow` / `noteLetBorrowExtra2`.
	if !isLet {
		if target, _ := ck.placePath(u); target < 0 {
			// For `match (e0, e1) { (p0, p1) => ... }`, only propagate loans
			// from element `k` to bindings inside `p.Elems[k]`.
			if te, ok := u.(*syntax.TupleExpr); ok {
				if tp, ok := p.(*syntax.TuplePat); ok && len(te.Elems) == len(tp.Elems) {
					saved := ck.vars
					ck.vars = ck.vars[:mark]
					elemLoans := make([][]loan, len(te.Elems))
					for k, el := range te.Elems {
						elemLoans[k] = ck.loansOf(el, 0)
					}
					ck.vars = saved
					for i := mark; i < len(ck.vars); i++ {
						if patBindsBehindRefPat(p, ck.vars[i].name) {
							continue
						}
						if bt := ck.vars[i].ty; bt.known() && (scalarTy(bt) || bt.Def == tupleDef && len(bt.Args) == 0) {
							continue
						}
						k := patTupleElemIndex(tp, ck.vars[i].name)
						if k < 0 || k >= len(elemLoans) {
							continue
						}
						for _, l := range elemLoans[k] {
							ck.flow.borrows = append(ck.flow.borrows, borrowRec{
								ref: i, target: l.target, path: l.path, mut: l.mut, frame: frame, origin: l.origin,
							})
						}
					}
					return
				}
			}
			saved := ck.vars
			ck.vars = ck.vars[:mark]
			loans := ck.loansOf(u, 0)
			ck.vars = saved
			if len(loans) > 0 {
				for i := mark; i < len(ck.vars); i++ {
					if patBindsBehindRefPat(p, ck.vars[i].name) {
						continue
					}
					if bt := ck.vars[i].ty; bt.known() && (scalarTy(bt) || bt.Def == tupleDef && len(bt.Args) == 0) {
						continue
					}
					for _, l := range loans {
						ck.flow.borrows = append(ck.flow.borrows, borrowRec{
							ref: i, target: l.target, path: l.path, mut: l.mut, frame: frame, origin: l.origin,
						})
					}
				}
			}
		}
	}
}

func patStartsWithRef(p syntax.Pat) bool {
	for {
		pp, ok := p.(*syntax.ParenPat)
		if !ok {
			break
		}
		p = pp.Elem
	}
	_, ok := p.(*syntax.RefPat)
	return ok
}

// noteSlicePatRefLoans records precise element/subslice loans for `ref` / `ref mut`
// bindings inside a SlicePat (or `&mut [...]` / `&[...]`) matched against an
// array or slice place, and checks for conflicts with existing borrows!
func (ck *checker) noteSlicePatRefLoans(p syntax.Pat, target int, basePath []string, scrut syntax.Expr, mark, frame int) {
	// Unwrap leading `&` / `&mut` RefPat (e.g. `match vb { &mut [_a, ref tail @ ..] => ... }`).
	innerPat := p
	extraDeref := false
	for {
		switch q := innerPat.(type) {
		case *syntax.ParenPat:
			innerPat = q.Elem
			continue
		case *syntax.RefPat:
			innerPat = q.Elem
			extraDeref = true
			continue
		}
		break
	}
	sp, ok := innerPat.(*syntax.SlicePat)
	if !ok {
		return
	}
	// Matching `**index` where `index: &mut &'a [T]` (or unknown type behind
	// two derefs) dereferences through a Copy shared reference `&'a [T]`, so
	// `ref` bindings borrow `'a`, not `*index`.
	if target >= 0 && target < len(ck.vars) && len(basePath) >= 2 && basePath[0] == "*" && basePath[1] == "*" {
		tt := ck.vars[target].ty
		if !tt.known() || (tt.Def == refDef && (!tt.Mut || !tt.arg(0).known() || (tt.arg(0).Def == refDef && !tt.arg(0).Mut))) {
			return
		}
	}
	path := slices.Clone(basePath)
	if extraDeref {
		path = append(path, "*")
	}
	st := ck.exprTys[scrut]
	if extraDeref && st.known() && st.Def == refDef {
		st = st.arg(0)
	}
	arrLen := -1
	if st.known() && st.Def == arrayDef && st.Len > 0 {
		arrLen = st.Len
	}
	held := ck.heldLoans(target)
	var pendingBorrows []borrowRec

	bindElem := func(seg string, sub syntax.Pat) {
		var walkSub func(q syntax.Pat)
		walkSub = func(q syntax.Pat) {
			switch k := q.(type) {
			case *syntax.ParenPat:
				walkSub(k.Elem)
			case *syntax.IdentPat:
				if k.ByRef {
					elemPath := append(slices.Clone(path), seg)
					kind := accShared
					if k.Mut {
						kind = accMut
					}
					ck.access(target, elemPath, kind, k.Pos)
					for i := len(ck.vars) - 1; i >= mark; i-- {
						if ck.vars[i].name == k.Name {
							ck.flow.origins++
							pendingBorrows = append(pendingBorrows, borrowRec{
								ref: i, target: target, path: elemPath, mut: k.Mut, frame: frame, origin: ck.flow.origins,
							})
							// Propagate loans held by `vb` (`let vb: &mut [isize] = &mut v;`).
							for _, hl := range held {
								pendingBorrows = append(pendingBorrows, borrowRec{
									ref: i, target: hl.target, path: hl.path, mut: hl.mut, frame: frame, origin: hl.origin,
								})
							}
							break
						}
					}
				}
				if k.Sub != nil {
					walkSub(k.Sub)
				}
			}
		}
		walkSub(sub)
	}

	if arrLen > 0 {
		ck.walkArraySlicePat(sp, arrLen, func(elemIdx int, sub syntax.Pat) {
			bindElem(fmt.Sprintf("[%d]", elemIdx), sub)
		})
		ck.flow.borrows = append(ck.flow.borrows, pendingBorrows...)
		return
	}
	// Dynamically-sized slice `[T]`:
	// From-begin elements before `..` have exact index `[k]`;
	// from-end elements after `..` have `[-k]` (from end), which overlaps any
	// unknown-length slice begin index (`[m]` vs `[-k]` overlaps for dynamic slices!).
	restIdx := -1
	for k, el := range sp.Elems {
		if isSliceRestPat(el) {
			restIdx = k
			break
		}
	}
	if restIdx < 0 {
		for k, el := range sp.Elems {
			bindElem(fmt.Sprintf("[%d]", k), el)
		}
		ck.flow.borrows = append(ck.flow.borrows, pendingBorrows...)
		return
	}
	for k := 0; k < restIdx; k++ {
		bindElem(fmt.Sprintf("[%d]", k), sp.Elems[k])
	}
	after := len(sp.Elems) - 1 - restIdx
	for k := 0; k < after; k++ {
		fromEnd := after - k
		bindElem(fmt.Sprintf("[-%d]", fromEnd), sp.Elems[restIdx+1+k])
	}
	if ip, ok := sp.Elems[restIdx].(*syntax.IdentPat); ok && ip.ByRef {
		// `ref tail @ ..` borrows `[restIdx..len-after]`, conservatively `[_]`.
		bindElem("[_]", &syntax.IdentPat{Pos: ip.Pos, Name: ip.Name, ByRef: true, Mut: ip.Mut})
	}
	ck.flow.borrows = append(ck.flow.borrows, pendingBorrows...)
}

// stdSharedSelfMethod reports whether `name` is a known std `&self` method
// (e.g. `Vec::get`, `len`, `iter`) for two-phase / receiver conflict checking
// (`vec.get({ vec.push(2); 0 })`).
func (ck *checker) stdSharedSelfMethod(t *Ty, name string) bool {
	if !t.known() {
		return false
	}
	d := t.Def
	if d == vecDef || d == stringDef || d == strDef || d == sliceDef || d == arrayDef || (d.Kind == TDNative && stdCollections[d.Name]) {
		if mut, ok := stdBorrowMethods[name]; ok && !mut {
			return true
		}
		switch name {
		case "len", "is_empty", "capacity", "contains", "contains_key":
			return true
		}
	}
	return false
}

// holdMethodRecvLoans keeps loans held by a method call's receiver temporary
// (e.g. `MyPtr(s).poke(s)`, `v[0].oh_no(&v)`, `(*v).oh_no(&v)`) live while
// evaluating the method's arguments!
func (ck *checker) holdMethodRecvLoans(e *syntax.MethodCallExpr, recv *Ty) int {
	if ck.flow.moved == nil || len(e.Args) == 0 {
		return 0
	}
	var loans []loan
	// Case 1: Temporary receiver holding loans (`MyPtr(s).poke(s)`).
	if ck.varIdx(unparenExpr(e.Recv)) < 0 {
		loans = ck.loansOf(e.Recv, 0)
	}
	// Case 2: Overloaded index / deref receiver for a `&mut self` method
	// (`v[0].oh_no(&v)`, `(*v).oh_no(&v)`): IndexMut/DerefMut borrows `v`
	// mutably BEFORE arguments are evaluated (no two-phase borrow for explicit `*v` / `v[0]`).
	if len(loans) == 0 {
		u := unparenExpr(e.Recv)
		var base syntax.Expr
		switch x := u.(type) {
		case *syntax.IndexExpr:
			if overloadedIndex(derefBase(ck.exprTys[x.X])) {
				base = x.X
			}
		case *syntax.UnaryExpr:
			if x.Op == "*" {
				if bt := derefBase(ck.exprTys[x.X]); bt.known() && (bt.Def == vecDef || bt.Def == stringDef) {
					base = x.X
				}
			}
		}
		if base != nil {
			if rb := derefBase(recv); rb.known() && (ck.needsMutSelf(rb, e.Method) || ck.traitMutSelfMethod(rb, e.Method)) {
				if i, p := ck.placePath(base); i >= 0 {
					ck.flow.origins++
					loans = []loan{{target: i, path: p, mut: true, origin: ck.flow.origins}}
				}
			}
		}
	}
	if len(loans) == 0 {
		return 0
	}
	ck.flow.calls++
	id := ck.flow.calls
	for _, l := range loans {
		ck.flow.borrows = append(ck.flow.borrows, borrowRec{
			ref: -1, target: l.target, path: l.path, mut: l.mut, origin: l.origin, call: id,
		})
	}
	return id
}

// traitMutSelfMethod reports whether `name` is a `&mut self` trait method
// implemented for type `t` (e.g., `impl OhNo for Data {}`).
func (ck *checker) traitMutSelfMethod(t *Ty, name string) bool {
	if !t.known() {
		return false
	}
	for _, im := range t.Def.Impls {
		if im.Trait == nil {
			continue
		}
		if f, ok := im.Fns[name]; ok && f.HasSelf() {
			if sp := f.Item.Sig.SelfParam; sp.Ref && sp.Mut && sp.Type == nil {
				return true
			}
		}
		if f, ok := im.Trait.Fns[name]; ok && f.HasSelf() {
			if sp := f.Item.Sig.SelfParam; sp.Ref && sp.Mut && sp.Type == nil {
				return true
			}
		}
	}
	// Also check slice trait impls (`impl OhNo for [Data] {}`).
	if t.Def == sliceDef && ck.mod != nil {
		for _, ent := range ck.mod.Types {
			if tr, ok := ent.(*TraitDef); ok {
				if f, ok := tr.Fns[name]; ok && f.HasSelf() {
					if sp := f.Item.Sig.SelfParam; sp.Ref && sp.Mut && sp.Type == nil {
						return true
					}
				}
			}
		}
	}
	return false
}

// holdCompoundIndexAssignLoan holds a mutable loan of the container while
// evaluating the RHS of `vecvec[0] += { vecvec = vec![]; 0 }` (issue #27868):
// overloaded `+=` evaluates the LHS place via `IndexMut` before the RHS.
func (ck *checker) holdCompoundIndexAssignLoan(lhs syntax.Expr) int {
	if ck.flow.moved == nil || !ck.isOverloadedIndexAssign(lhs) {
		return 0
	}
	ix := unparenExpr(lhs).(*syntax.IndexExpr)
	i, p := ck.placePath(ix.X)
	if i < 0 {
		return 0
	}
	ck.flow.calls++
	id := ck.flow.calls
	ck.flow.origins++
	ck.flow.borrows = append(ck.flow.borrows, borrowRec{
		ref: -1, target: i, path: p, mut: true, origin: ck.flow.origins, call: id,
	})
	return id
}

// checkCallSelfReborrowConflict handles `Self::foo(self, Self::bar(self))`
// where arg 0 passes a `&mut` local to a `&self` parameter while a later arg
// passes the same local to a `&mut self` method/function!
func (ck *checker) checkCallArgReborrows(e *syntax.CallExpr, evalArg func(int, syntax.Expr)) bool {
	if ck.flow.moved == nil || len(e.Args) < 2 {
		return false
	}
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil {
		return false
	}
	var fd *FnDef
	if len(pe.Path.Segments) == 2 && !pe.Path.Global && pe.Path.QSelf == nil && pe.Path.Segments[0].Name == "Self" && ck.selfTy.known() {
		var m *methodRef
		ck.quiet(func() { m = ck.in.staticMethodOf(ck.selfTy.Def, pe.Path.Segments[1].Name) })
		if m != nil && m.fn != nil && len(m.alts) == 0 {
			fd = m.fn
		}
	}
	if fd == nil {
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		switch d := ent.(type) {
		case *FnDef:
			fd = d
		case *assocItem:
			if d.Ty.known() {
				for _, im := range d.Ty.Def.Impls {
					if f, ok := im.Fns[d.Name]; ok {
						fd = f
						break
					}
				}
			}
		}
	}
	if fd == nil || fd.Item == nil {
		return false
	}
	sig := &fd.Item.Sig
	// Check if arg 0 is a `&mut` local passed to a `&T` / `&self` parameter.
	var arg0IsSharedRef bool
	if sig.SelfParam != nil && sig.SelfParam.Ref && !sig.SelfParam.Mut {
		arg0IsSharedRef = true
	} else if sig.SelfParam == nil && len(sig.Params) > 0 {
		if rt, ok := unparenType(sig.Params[0].Type).(*syntax.RefType); ok && !rt.Mut {
			arg0IsSharedRef = true
		}
	}
	if !arg0IsSharedRef {
		return false
	}
	idx := ck.varIdx(unparenExpr(e.Args[0]))
	if idx < 0 || !isMutRefTy(ck.vars[idx].ty) {
		return false
	}
	// Evaluate arg 0, then hold a shared loan of `*idx` while evaluating remaining args!
	evalArg(0, e.Args[0])
	ck.commitMoves()
	ck.flow.calls++
	id := ck.flow.calls
	ck.flow.origins++
	ck.flow.borrows = append(ck.flow.borrows, borrowRec{
		ref: -1, target: idx, path: []string{"*"}, mut: false, origin: ck.flow.origins, call: id,
	})
	for i := 1; i < len(e.Args); i++ {
		evalArg(i, e.Args[i])
		ck.commitMoves()
	}
	ck.releaseLoans(id)
	return true
}

// holdCalleeMutReborrowForArgs checks `Self::bar(self)` inside an arg when
// `self` is borrowed as shared: calling an associated `&mut self` fn via UFCS
// accesses `*self` mutably!
func (ck *checker) checkUfcsMutSelfAccess(ent any, e *syntax.CallExpr) {
	if ck.flow.moved == nil || len(e.Args) == 0 {
		return
	}
	var fd *FnDef
	if pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 2 && !pe.Path.Global && pe.Path.QSelf == nil && pe.Path.Segments[0].Name == "Self" && ck.selfTy.known() {
		var m *methodRef
		ck.quiet(func() { m = ck.in.staticMethodOf(ck.selfTy.Def, pe.Path.Segments[1].Name) })
		if m != nil && m.fn != nil && len(m.alts) == 0 {
			fd = m.fn
		}
	}
	if fd == nil {
		switch d := ent.(type) {
		case *FnDef:
			fd = d
		case *assocItem:
			if d.Ty.known() {
				for _, im := range d.Ty.Def.Impls {
					if f, ok := im.Fns[d.Name]; ok {
						fd = f
						break
					}
				}
			}
		}
	}
	if fd == nil || fd.Item == nil || fd.Item.Sig.SelfParam == nil {
		return
	}
	sp := fd.Item.Sig.SelfParam
	if !sp.Ref || !sp.Mut {
		return
	}
	if idx := ck.varIdx(unparenExpr(e.Args[0])); idx >= 0 && isMutRefTy(ck.vars[idx].ty) {
		ck.access(idx, []string{"*"}, accMut, startPos(e.Args[0]))
	}
}

// ============================================================================
// Phase 2 Polish + Phase 3: Precise RFC 2229 Closure Captures & Call Conflicts
// ============================================================================

// isSlicePatOrRef reports whether p is a SlicePat (possibly behind `&`/`&mut`).
func isSlicePatOrRef(p syntax.Pat) bool {
	for {
		switch q := p.(type) {
		case *syntax.ParenPat:
			p = q.Elem
			continue
		case *syntax.RefPat:
			p = q.Elem
			continue
		}
		break
	}
	_, ok := p.(*syntax.SlicePat)
	return ok
}

// condAllowsMoveConflict reports whether a move inside a branch (`ck.flow.cond > 0`)
// can certainly conflict with an active borrow (either the borrow was created
// inside the current branch, or the rest of the current block does not diverge).
func (ck *checker) condAllowsMoveConflict(movedIdx int) bool {
	if ck.flow.cond == 0 {
		return true
	}
	n := len(ck.flow.frames)
	if n == 0 {
		return false
	}
	fr := ck.flow.frames[n-1]
	if fr.i+1 >= len(fr.stmts) {
		return true
	}
	// Helper: reports whether expr e mentions any local holding a borrow of movedIdx.
	mentionsBorrower := func(e syntax.Expr) bool {
		if e == nil || movedIdx < 0 {
			return false
		}
		for _, b := range ck.flow.borrows {
			if b.target == movedIdx && b.ref >= 0 && b.ref < len(ck.vars) {
				if mentions(e, ck.vars[b.ref].name) == mentionYes {
					return true
				}
			}
		}
		return false
	}
	for _, s := range fr.stmts[fr.i+1:] {
		if es, ok := s.(*syntax.ExprStmt); ok {
			switch x := unparenExpr(es.Expr).(type) {
			case *syntax.ReturnExpr:
				if mentionsBorrower(x.X) {
					return true
				}
				return false
			case *syntax.BreakExpr:
				if mentionsBorrower(x.X) {
					return true
				}
				return false
			case *syntax.ContinueExpr:
				return false
			}
		}
	}
	return true
}

// methodArgsMentionVar reports whether any argument expression of a method call
// mentions local `name` (e.g. `v.push(tail[0] + tail[1])`).
func methodArgsMentionVar(args []syntax.Expr, name string) bool {
	for _, a := range args {
		if mentions(a, name) == mentionYes {
			return true
		}
	}
	return false
}

// checkCallImplicitMutReborrowAccess checks `bar(a)` when `a` is `&mut T`
// passed to a `&mut` parameter: rustc implicitly reborrows `*a` mutably, which
// conflicts with any live borrow of `a` or `*a` (`error-codes__E0502.rs`,
// `deref-and-mut-borrow-conflict.rs`).
func (ck *checker) checkCallImplicitMutReborrowAccess(fd *FnDef, args []syntax.Expr) {
	if ck.flow.moved == nil || fd == nil || fd.Item == nil {
		return
	}
	sig := &fd.Item.Sig
	for i, a := range args {
		if i >= len(sig.Params) {
			break
		}
		rt, ok := unparenType(sig.Params[i].Type).(*syntax.RefType)
		if !ok || !rt.Mut {
			continue
		}
		if idx := ck.varIdx(unparenExpr(a)); idx >= 0 && isMutRefTy(ck.vars[idx].ty) {
			ck.access(idx, []string{"*"}, accMut, startPos(a))
		}
	}
}

// checkMethodImplicitMutReborrowAccess checks `obj.poke(s)` when `s` is `&mut T`
// passed to a method parameter expecting `&mut T`.
func (ck *checker) checkMethodImplicitMutReborrowAccess(e *syntax.MethodCallExpr, recv *Ty) {
	if ck.flow.moved == nil || len(e.Args) == 0 {
		return
	}
	rb := derefBase(recv)
	if !rb.known() {
		return
	}
	var fd *FnDef
	lookupOn := func(d *TypeDef) *FnDef {
		if d == nil {
			return nil
		}
		var m *methodRef
		ck.quiet(func() { m = ck.in.staticMethodOf(d, e.Method) })
		if m != nil && m.fn != nil && len(m.alts) == 0 {
			return m.fn
		}
		for _, im := range d.Impls {
			if im.Trait != nil {
				if f, ok := im.Fns[e.Method]; ok {
					return f
				}
				if f, ok := im.Trait.Fns[e.Method]; ok {
					return f
				}
			}
		}
		return nil
	}
	fd = lookupOn(rb.Def)
	if fd == nil {
		if dt := ck.userDerefTarget(rb); dt.known() {
			fd = lookupOn(dt.Def)
		}
	}
	if fd != nil {
		ck.checkCallImplicitMutReborrowAccess(fd, e.Args)
	}
}

// optionNeedsMutSelf reports whether `name` is a `&mut self` method on `Option`.
func optionNeedsMutSelf(t *Ty, name string) bool {
	if !t.known() || t.Def != optionDef {
		return false
	}
	switch name {
	case "take", "replace", "insert", "get_or_insert", "get_or_insert_with", "get_or_insert_default", "as_mut":
		return true
	}
	return false
}

// noteMethodOutParamLoans records loans stored into the receiver of a user
// trait/inherent method like `c.push(Box::new(|| y = 0))` where `c` is a
// `RefCell<Vec<...>>` or container and the method links a lifetime `'f: 'c` or
// `'c` from the argument to `self`!
func (ck *checker) noteMethodOutParamLoans(e *syntax.MethodCallExpr, recv *Ty) {
	if ck.flow.moved == nil || len(ck.flow.frames) == 0 || len(e.Args) == 0 {
		return
	}
	ri := ck.varIdx(unparenExpr(e.Recv))
	if ri < 0 || !recv.known() {
		return
	}
	// Check `RefCell<...>` (or any crate type) calling a method (e.g. `Push::push`)
	// whose arg holds loans of outer locals.
	if recv.Def.Kind == TDNative && recv.Def.Name == "RefCell" && e.Method == "push" && len(e.Args) == 1 {
		loans := ck.loansOf(e.Args[0], 0)
		if len(loans) == 0 {
			return
		}
		frame := len(ck.flow.frames) - 1
		for _, l := range loans {
			ck.flow.borrows = append(ck.flow.borrows, borrowRec{
				ref: ri, target: l.target, path: l.path, mut: l.mut, frame: frame, origin: l.origin, dropLive: true,
			})
		}
	}
}

// holdCallLoans temporarily holds loans for the duration of a call's argument
// evaluation (e.g. calling a closure local `test(&*ptr)` or inline closure
// `(|x| f(x))(call_rec(f))`).
func (ck *checker) holdCallLoans(loans []loan) int {
	if ck.flow.moved == nil || len(loans) == 0 {
		return 0
	}
	ck.flow.calls++
	id := ck.flow.calls
	for _, l := range loans {
		ck.flow.borrows = append(ck.flow.borrows, borrowRec{
			ref: -1, target: l.target, path: l.path, mut: l.mut, origin: l.origin, call: id,
		})
	}
	return id
}

// asyncBlockLoans returns loans held by an `async { ... }` block that captures
// local variables holding loans (e.g. `let x = NeedsDrop(&v); let c = async { drop(x); };`).
func (ck *checker) asyncBlockLoans(b *syntax.BlockExpr) ([]loan, bool) {
	if b == nil || !b.Async || ck.flow.moved == nil {
		return nil, false
	}
	limit := len(ck.vars)
	inner := map[string]bool{}
	visitSyntax(b, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok {
			inner[ip.Name] = true
		}
		return true
	})
	seen := map[int]bool{}
	var out []loan
	hasDrop := false
	visitSyntax(b, func(n any) bool {
		pe, ok := n.(*syntax.PathExpr)
		if !ok || pe.Path == nil || pe.Path.Global || pe.Path.QSelf != nil || len(pe.Path.Segments) != 1 {
			return true
		}
		name := pe.Path.Segments[0].Name
		if inner[name] {
			return true
		}
		for i := limit - 1; i >= 0; i-- {
			if ck.vars[i].name == name {
				if !seen[i] {
					seen[i] = true
					if hl := ck.heldLoans(i); len(hl) > 0 {
						out = append(out, hl...)
						if ck.userDropGlue(ck.vars[i].ty, 0) || ck.userDropGlueExtra(ck.vars[i].ty, 0) {
							hasDrop = true
						}
					}
				}
				break
			}
		}
		return true
	})
	return out, hasDrop
}

// preciseCaptureLoans computes RFC 2229 disjoint-field (or pre-2021 whole-var)
// by-reference capture loans for a non-move, non-async closure `cl`.
// Each returned loan has the exact `(target, path, mut)` captured by `cl`, with
// overlapping captures of the same local merged to their common prefix and
// combined mutability (`mut = a || b`), matching rustc's min-capture pass.
func (ck *checker) preciseCaptureLoans(cl *syntax.ClosureExpr, limit int) []loan {
	if cl == nil || cl.Move || cl.Async || cl.Pos.Line == 0 || ck.flow.moved == nil {
		return nil
	}
	inner := map[string]bool{}
	for _, p := range cl.Params {
		visitSyntax(p.Pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok {
				inner[ip.Name] = true
			}
			return true
		})
	}
	visitSyntax(cl.Body, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok {
			inner[ip.Name] = true
		}
		return true
	})

	pre2021 := ck.in.g.edition != 0 && ck.in.g.edition < syntax.Edition2021

	lookupOuter := func(name string) int {
		if inner[name] {
			return -1
		}
		for i := limit - 1; i >= 0; i-- {
			if ck.vars[i].name == name {
				return i
			}
		}
		return -1
	}

	// resolveCapturePlace extracts (varIdx, normalizedPath) from a place expr
	// rooted at an outer variable `< limit`.
	resolveCapturePlace := func(e syntax.Expr) (int, []string, bool) {
		var rev []string
		hasProj := false
		for {
			switch x := e.(type) {
			case *syntax.ParenExpr:
				e = x.X
			case *syntax.FieldExpr:
				rev = append(rev, x.Name)
				hasProj = true
				e = x.X
			case *syntax.UnaryExpr:
				if x.Op != "*" {
					return -1, nil, false
				}
				rev = append(rev, "*")
				hasProj = true
				e = x.X
			case *syntax.IndexExpr:
				rev = append(rev, "[_]")
				hasProj = true
				e = x.X
			case *syntax.PathExpr:
				if x.Path == nil || x.Path.Global || x.Path.QSelf != nil || len(x.Path.Segments) != 1 {
					return -1, nil, false
				}
				idx := lookupOuter(x.Path.Segments[0].Name)
				if idx < 0 {
					return -1, nil, false
				}
				// Reconstruct forward path while normalizing through types:
				// - auto-deref through `&` / `&mut` / `Box`
				// - truncate at arrays/slices/Vecs/unions (not disjointly capturable)
				// - truncate in edition < 2021
				t := ck.vars[idx].ty
				var path []string
				isRefVar := t.known() && t.Def == refDef
				if isRefVar && hasProj && (len(rev) == 0 || rev[len(rev)-1] != "*") {
					path = append(path, "*")
					t = t.arg(0)
				}
				for k := len(rev) - 1; k >= 0; k-- {
					seg := rev[k]
					if seg == "[_]" {
						// Indexing into array/slice/Vec/String captures whole container.
						break
					}
					if seg == "*" {
						if t.known() && t.Def == ptrDef {
							// Deref of raw pointer does not borrow the referent; captures the pointer value.
							path = nil
							break
						}
						path = append(path, "*")
						if t.known() && (t.Def == refDef || t.Def == boxDef) {
							t = t.arg(0)
						} else {
							t = nil
						}
						continue
					}
					// Field step: unwrap Box/ref for field lookup.
					cur := t
					for range 4 {
						if !cur.known() {
							break
						}
						if cur.Def == refDef {
							cur = cur.arg(0)
							continue
						}
						if cur.Def == boxDef && len(cur.Args) == 1 {
							cur = cur.arg(0)
							continue
						}
						break
					}
					if cur.known() && cur.Def.Kind == TDUnion {
						// Union fields cannot be disjointly captured: capture whole union.
						break
					}
					if cur.known() && cur.Def.Kind == TDStruct && cur.Def.Mod != nil && cur.Def.Mod.Crate == ck.in.g.main {
						if fi, ok := cur.Def.FieldIdx[seg]; ok {
							path = append(path, seg)
							t = ck.fieldTy(cur.Def, &cur.Def.Fields[fi], cur.Args)
							continue
						}
						// Deref-coerced field: captures whole container.
						break
					}
					if cur.known() && cur.Def == tupleDef {
						if fi, err := strconv.Atoi(seg); err == nil && fi >= 0 && fi < len(cur.Args) {
							path = append(path, seg)
							t = cur.Args[fi]
							continue
						}
					}
					// Unknown or native type field: keep segment.
					path = append(path, seg)
					t = nil
				}
				if pre2021 {
					if isRefVar && hasProj {
						path = []string{"*"}
					} else {
						path = nil
					}
				}
				return idx, path, true
			default:
				return -1, nil, false
			}
		}
	}

	type capEntry struct {
		target int
		path   []string
		mut    bool
	}
	var caps []capEntry
	addCap := func(idx int, path []string, mut bool) {
		if idx < 0 || idx >= limit {
			return
		}
		// Skip moved-by-value non-Copy locals (those are handled by captureMoves,
		// not by-reference borrows).
		caps = append(caps, capEntry{target: idx, path: path, mut: mut})
	}

	// Track expressions already handled as part of a larger place or special form.
	skip := map[syntax.Expr]bool{}
	markSubPlaces := func(e syntax.Expr) {
		for e != nil {
			skip[e] = true
			switch x := e.(type) {
			case *syntax.ParenExpr:
				e = x.X
			case *syntax.FieldExpr:
				e = x.X
			case *syntax.UnaryExpr:
				if x.Op == "*" {
					e = x.X
				} else {
					return
				}
			case *syntax.IndexExpr:
				// Only skip the base `x.X`, NOT `x.Index`!
				e = x.X
			default:
				return
			}
		}
	}

	var walk func(node any)
	walk = func(node any) {
		visitSyntax(node, func(n any) bool {
			if ex, ok := n.(syntax.Expr); ok && skip[ex] {
				// Still visit index sub-expressions inside skipped places!
				if ix, isIdx := ex.(*syntax.IndexExpr); isIdx {
					walk(ix.Index)
				}
				return false
			}
			switch x := n.(type) {
			case *syntax.ClosureExpr:
				if x != cl {
					if !x.Move && !x.Async {
						for _, l := range ck.preciseCaptureLoans(x, limit) {
							addCap(l.target, l.path, l.mut)
						}
					}
					return false
				}
			case *syntax.LetStmt:
				// `let _ = x;` does not capture `x`.
				if _, wild := x.Pat.(*syntax.WildPat); wild && x.Init != nil {
					if _, _, ok := resolveCapturePlace(x.Init); ok {
						markSubPlaces(x.Init)
						return false
					}
				}
				// `let [ref y, ..] = x;` / `let Color::RGB(ref mut r, _, _) = color;`
				if x.Init != nil {
					if idx, path, ok := resolveCapturePlace(x.Init); ok {
						if hasRef, hasRefMut := patRefModes(x.Pat); hasRef || hasRefMut {
							// Disjoint fields of a struct, tuple, or single-variant enum in Rust 2021!
							if !pre2021 && addDisjointPatRefCaps(x.Pat, ck.vars[idx].ty, path, func(p []string, mut bool) {
								addCap(idx, p, mut)
							}) {
								markSubPlaces(x.Init)
								return false
							}
							addCap(idx, path, hasRefMut)
							markSubPlaces(x.Init)
							return false
						}
					}
				}
			case *syntax.MatchExpr:
				// Check if match inspects the scrutinee (in Rust 2021, matching a
				// single-variant unit enum with only wildcard/unit-variant patterns
				// does NOT capture it!).
				if idx, path, ok := resolveCapturePlace(x.X); ok {
					if ck.matchInspectsPlace(x, ck.vars[idx].ty) {
						hasRefMut := false
						for _, arm := range x.Arms {
							_, rm := patRefModes(arm.Pat)
							hasRefMut = hasRefMut || rm
						}
						addCap(idx, path, hasRefMut)
					}
					markSubPlaces(x.X)
				}
			case *syntax.AssignExpr:
				if idx, path, ok := resolveCapturePlace(x.L); ok {
					// If LHS is `*r` of a raw pointer, it only reads `r`.
					mut := true
					if len(path) == 0 && ck.vars[idx].ty.known() && ck.vars[idx].ty.Def == ptrDef {
						if u, isDeref := unparenExpr(x.L).(*syntax.UnaryExpr); isDeref && u.Op == "*" {
							mut = false
						}
					}
					addCap(idx, path, mut)
					markSubPlaces(x.L)
				}
			case *syntax.RefExpr:
				if !x.Raw {
					if idx, path, ok := resolveCapturePlace(x.X); ok {
						addCap(idx, path, x.Mut)
						markSubPlaces(x.X)
					}
				}
			case *syntax.CallExpr:
				// Calling an outer FnMut/Fn local captures it by `&mut` / `&`
				// (`(|x| f(x))(call_rec(f))`).
				if pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr); ok && pe.Path != nil {
					if !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
						if idx := lookupOuter(pe.Path.Segments[0].Name); idx >= 0 {
							vt := ck.vars[idx].ty
							if ck.mutClosures[vt] || ck.fnMutParam(vt) {
								addCap(idx, nil, true)
							} else if vt.known() && vt.Def == closureDef && !ck.onceClosures[vt] {
								addCap(idx, nil, false)
							}
						}
					}
					// Passing an outer `&mut T` local `a` to a user fn parameter `x: &mut U`
					// reborrows `*a` mutably (unique capture when `a` is immutable).
					var ent any
					ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
					if fd, ok := ent.(*FnDef); ok && fd.Item != nil {
						for ai, arg := range x.Args {
							if ai >= len(fd.Item.Sig.Params) {
								break
							}
							if rt, ok := unparenType(fd.Item.Sig.Params[ai].Type).(*syntax.RefType); ok && rt.Mut {
								if idx, path, ok := resolveCapturePlace(arg); ok && len(path) == 0 && isMutRefTy(ck.vars[idx].ty) {
									addCap(idx, []string{"*"}, true)
									markSubPlaces(arg)
								}
							}
						}
					}
				}
			case *syntax.MethodCallExpr:
				if idx, path, ok := resolveCapturePlace(x.Recv); ok {
					t := ck.vars[idx].ty
					// Walk type along path to see receiver type.
					rt := ck.exprTys[x.Recv]
					if !rt.known() {
						rt = ck.placePathTy(idx, path)
					}
					if rt == nil && len(path) == 0 {
						rt = t
					}
					isMut := false
					if rt != nil {
						isMut = ck.needsMutSelf(derefBase(rt), x.Method) || optionNeedsMutSelf(derefBase(rt), x.Method)
					}
					// Calling a method on a `&mut T` local reborrows `*self` / `*r`.
					if len(path) == 0 && t.known() && t.Def == refDef {
						path = []string{"*"}
					}
					addCap(idx, path, isMut)
					markSubPlaces(x.Recv)
				}
			case *syntax.MacroCall:
				// Format/assert/dbg macros borrow variables mentioned in their tokens.
				for ti, tok := range x.Tokens {
					if tok.Kind != syntax.Ident {
						continue
					}
					if ti > 0 && x.Tokens[ti-1].Text == "." {
						continue
					}
					if !pre2021 && ti+1 < len(x.Tokens) && x.Tokens[ti+1].Text == "." {
						continue
					}
					if idx := lookupOuter(tok.Text); idx >= 0 {
						addCap(idx, nil, false)
					}
				}
			case *syntax.FieldExpr, *syntax.IndexExpr, *syntax.UnaryExpr:
				ex := x.(syntax.Expr)
				if idx, path, ok := resolveCapturePlace(ex); ok {
					// Check if this is `*x` (UnaryExpr with Op != "*" already fails resolveCapturePlace).
					addCap(idx, path, false)
					markSubPlaces(ex)
				}
			case *syntax.PathExpr:
				if idx, path, ok := resolveCapturePlace(x); ok {
					// Bare path read of a non-Copy local inside a closure might be
					// a by-value move (not a borrow) if in a call arg / return / stmt.
					// Only add shared borrow here when it's Copy or borrowed; if it's
					// moved, captureMoves already handled it!
					if !ck.movesTy(ck.vars[idx].ty) {
						addCap(idx, path, false)
					}
				}
			}
			return true
		})
	}
	walk(cl.Body)

	if len(caps) == 0 {
		return nil
	}
	// Merge overlapping captures of the same target variable:
	// e.g. `(p, ["x"], true)` + `(p, nil, false)` => `(p, nil, true)`!
	// Order is preserved by first occurrence.
	var merged []capEntry
	for _, c := range caps {
		absorbed := false
		for mi := range merged {
			m := &merged[mi]
			if m.target != c.target || !overlaps(m.path, c.path) {
				continue
			}
			if len(c.path) < len(m.path) {
				m.path = c.path
			}
			m.mut = m.mut || c.mut
			absorbed = true
			break
		}
		if !absorbed {
			merged = append(merged, c)
		}
	}
	// Second pass in case an entry became shorter and now overlaps an earlier entry.
	var final []capEntry
	for _, c := range merged {
		absorbed := false
		for fi := range final {
			f := &final[fi]
			if f.target != c.target || !overlaps(f.path, c.path) {
				continue
			}
			if len(c.path) < len(f.path) {
				f.path = c.path
			}
			f.mut = f.mut || c.mut
			absorbed = true
			break
		}
		if !absorbed {
			final = append(final, c)
		}
	}
	out := make([]loan, 0, len(final))
	for _, c := range final {
		ck.flow.origins++
		clUniq := c.mut && isMutRefTy(ck.vars[c.target].ty) && ck.vars[c.target].immut
		out = append(out, loan{target: c.target, path: c.path, mut: c.mut, origin: ck.flow.origins, closureUnique: clUniq})
	}
	return out
}

func patRefModes(p syntax.Pat) (hasRef, hasRefMut bool) {
	visitSyntax(p, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok && ip.ByRef {
			if ip.Mut {
				hasRefMut = true
			} else {
				hasRef = true
			}
		}
		return true
	})
	return
}

// matchInspectsPlace reports whether `match scrut { arms... }` actually reads
// any bytes of `scrut` (returns false for a single-variant unit enum matched
// only against wildcards / its unit variant, as in RFC 2229).
func (ck *checker) matchInspectsPlace(m *syntax.MatchExpr, t *Ty) bool {
	if t.known() && t.Def.Kind == TDEnum && len(t.Def.Variants) == 1 && len(t.Def.Variants[0].Fields) == 0 {
		for _, arm := range m.Arms {
			if patHasRefOrFieldOrLit(arm.Pat) {
				return true
			}
		}
		return false
	}
	for _, arm := range m.Arms {
		if !isWildOnlyPat(arm.Pat) {
			return true
		}
	}
	return false
}

func isWildOnlyPat(p syntax.Pat) bool {
	switch q := p.(type) {
	case *syntax.ParenPat:
		return isWildOnlyPat(q.Elem)
	case *syntax.WildPat, *syntax.RestPat:
		return true
	case *syntax.TuplePat:
		for _, el := range q.Elems {
			if !isWildOnlyPat(el) {
				return false
			}
		}
		return true
	case *syntax.SlicePat:
		for _, el := range q.Elems {
			if !isWildOnlyPat(el) {
				return false
			}
		}
		return true
	}
	return false
}

func patHasRefOrFieldOrLit(p syntax.Pat) bool {
	found := false
	visitSyntax(p, func(n any) bool {
		switch q := n.(type) {
		case *syntax.LitPat, *syntax.RangePat, *syntax.StructPat, *syntax.TuplePat, *syntax.SlicePat:
			found = true
			return false
		case *syntax.IdentPat:
			if q.ByRef {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// placePathTy resolves the type reached by following `path` from `ck.vars[idx]`.
func (ck *checker) placePathTy(idx int, path []string) *Ty {
	if idx < 0 || idx >= len(ck.vars) {
		return nil
	}
	t := ck.vars[idx].ty
	for _, seg := range path {
		if !t.known() {
			return nil
		}
		if seg == "*" {
			if t.Def == refDef || t.Def == boxDef || t.Def == ptrDef {
				t = t.arg(0)
				continue
			}
			return nil
		}
		if seg == "[_]" || strings.HasPrefix(seg, "[") {
			if t.Def == arrayDef || t.Def == sliceDef || t.Def == vecDef {
				t = t.arg(0)
				continue
			}
			return nil
		}
		for range 4 {
			if !t.known() || (t.Def != refDef && t.Def != boxDef) {
				break
			}
			t = t.arg(0)
		}
		if !t.known() {
			return nil
		}
		if t.Def == tupleDef {
			if fi, err := strconv.Atoi(seg); err == nil && fi >= 0 && fi < len(t.Args) {
				t = t.Args[fi]
				continue
			}
			return nil
		}
		if t.Def.Kind == TDStruct {
			if fi, ok := t.Def.FieldIdx[seg]; ok {
				t = ck.fieldTy(t.Def, &t.Def.Fields[fi], t.Args)
				continue
			}
		}
		return nil
	}
	return t
}

// captureAccessExtra runs preciseCaptureLoans to check by-reference captures
// of a non-move closure against currently live borrows.
func (ck *checker) captureAccessExtra(cl *syntax.ClosureExpr) {
	if cl.Move || cl.Async || cl.Pos.Line == 0 || ck.flow.moved == nil || ck.flow.closure > 0 {
		return
	}
	for _, l := range ck.preciseCaptureLoans(cl, len(ck.vars)) {
		kind := accShared
		if l.closureUnique {
			kind = accClosureUnique
		} else if l.mut {
			kind = accMut
		}
		ck.access(l.target, l.path, kind, cl.Pos)
	}
}

// addDisjointPatRefCaps emits disjoint field capture paths for `let` patterns
// over tuples, structs, and single-variant enums (`let Color::RGB(ref mut r, _, _) = color;`).
// Returns true if handled disjointly.
func addDisjointPatRefCaps(p syntax.Pat, t *Ty, base []string, add func(path []string, mut bool)) bool {
	for {
		pp, ok := p.(*syntax.ParenPat)
		if !ok {
			break
		}
		p = pp.Elem
	}
	if !t.known() {
		return false
	}
	if t.Def == refDef || t.Def == boxDef {
		t = t.arg(0)
		if !t.known() {
			return false
		}
	}
	switch q := p.(type) {
	case *syntax.TuplePat:
		if t.Def != tupleDef {
			return false
		}
		added := false
		for k, el := range q.Elems {
			if hasRef, hasRefMut := patRefModes(el); hasRef || hasRefMut {
				add(append(slices.Clone(base), strconv.Itoa(k)), hasRefMut)
				added = true
			}
		}
		return added
	case *syntax.TupleStructPat:
		if t.Def.Kind != TDStruct && !(t.Def.Kind == TDEnum && len(t.Def.Variants) == 1) {
			return false
		}
		added := false
		for k, el := range q.Elems {
			if hasRef, hasRefMut := patRefModes(el); hasRef || hasRefMut {
				add(append(slices.Clone(base), strconv.Itoa(k)), hasRefMut)
				added = true
			}
		}
		return added
	case *syntax.StructPat:
		if t.Def.Kind != TDStruct && !(t.Def.Kind == TDEnum && len(t.Def.Variants) == 1) {
			return false
		}
		added := false
		for _, f := range q.Fields {
			if hasRef, hasRefMut := patRefModes(f.Pat); hasRef || hasRefMut {
				add(append(slices.Clone(base), f.Name), hasRefMut)
				added = true
			}
		}
		return added
	}
	return false
}

// collectTurboTy returns the container type for `.collect::<Vec<_>>()` /
// `.collect::<String>()` / `.collect::<HashSet<_>>()` when turbofish names a
// known non-Copy std collection.
func (ck *checker) collectTurboTy(e *syntax.MethodCallExpr) *Ty {
	if e.Method != "collect" || e.Turbo == nil || len(e.Turbo.Args) != 1 || e.Turbo.Args[0].Type == nil {
		return nil
	}
	pt, ok := unparenType(e.Turbo.Args[0].Type).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	name := pt.Path.Segments[len(pt.Path.Segments)-1].Name
	switch name {
	case "Vec":
		return defTy(vecDef)
	case "String":
		return stringTy
	}
	return nil
}

// ============================================================================
// Phase 4: Loop-Carried Mutable Borrows & Lifetime-Lock E0499 Rules
// ============================================================================

// checkLoopStoredMutBorrow reports E0499 when a loop body pushes/stores a
// mutable borrow of an outer local (declared outside the loop) into an outer
// container (also declared outside the loop) and the loop can run another
// iteration without re-pointing the borrowed place or clearing the container.
func (ck *checker) checkLoopStoredMutBorrow(e *syntax.MethodCallExpr) {
	if ck.flow.moved == nil || ck.flow.loopBodyBlock == nil || ck.flow.closure > 0 {
		return
	}
	if e.Method != "push" && e.Method != "push_back" && e.Method != "push_front" && e.Method != "insert" {
		return
	}
	ci := ck.varIdx(unparenExpr(e.Recv))
	loopMark := ck.flow.loopBodyMark
	if ci < 0 || ci >= loopMark || loopMark <= 0 {
		return
	}
	// If the container itself is cleared or reassigned in the loop body, skip.
	if containerResetInBlock(ck.flow.loopBodyBlock, ck.vars[ci].name) {
		return
	}
	// If the current straight-line block unconditionally exits the loop right
	// after this statement (`push(&mut x); break;`), no second iteration runs.
	if ck.currentBlockExitsLoop() {
		return
	}
	for _, a := range e.Args {
		for _, l := range ck.loansOf(a, 0) {
			if !l.mut || l.target < 0 || l.target >= loopMark {
				continue
			}
			// Check if the borrowed `&mut` pointer (or exact field path) is
			// reassigned in the loop body (`list = n`, `list.0 = n`), which
			// advances the pointer on each iteration. Note: assigning to an
			// array index `list[0] = n` does NOT kill borrows of `list[_]` (issue #62007)!
			if ck.mutBorrowReboundInLoop(ck.flow.loopBodyBlock, l.target, l.path) {
				continue
			}
			// If the borrow is of a `&mut` local through a field/deref and the
			// local itself is NOT rebound, or of an owned local, report E0499!
			name := placeName(ck.vars[l.target].name, l.path)
			ck.errorf(startPos(a), "E0499", "cannot borrow `%s` as mutable more than once at a time", name)
			return
		}
	}
}

func containerResetInBlock(b *syntax.BlockExpr, name string) bool {
	reset := false
	visitSyntax(b, func(n any) bool {
		if reset {
			return false
		}
		switch x := n.(type) {
		case *syntax.AssignExpr:
			if x.Op == "=" {
				if pe, ok := unparenExpr(x.L).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name {
					reset = true
					return false
				}
			}
		case *syntax.MethodCallExpr:
			if x.Method == "clear" || x.Method == "truncate" || x.Method == "pop" || x.Method == "drain" {
				if pe, ok := unparenExpr(x.Recv).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name {
					reset = true
					return false
				}
			}
		}
		return true
	})
	return reset
}

func (ck *checker) currentBlockExitsLoop() bool {
	if len(ck.flow.frames) == 0 {
		return false
	}
	fr := ck.flow.frames[len(ck.flow.frames)-1]
	for _, s := range fr.stmts[fr.i+1:] {
		if es, ok := s.(*syntax.ExprStmt); ok {
			switch unparenExpr(es.Expr).(type) {
			case *syntax.BreakExpr, *syntax.ReturnExpr:
				return true
			}
		}
	}
	return false
}

// mutBorrowReboundInLoop reports whether the loop body contains an assignment
// that re-points the exact `&mut` reference from which `(target, path)` was
// borrowed (e.g. `cur = n` for `&mut cur.value`, `list.0 = n` for `&mut list.0.value`),
// excluding array index assignments `list[0] = n` (issue #62007).
func (ck *checker) mutBorrowReboundInLoop(b *syntax.BlockExpr, target int, path []string) bool {
	tname := ck.vars[target].name
	rebound := false
	visitSyntax(b, func(n any) bool {
		if rebound {
			return false
		}
		a, ok := n.(*syntax.AssignExpr)
		if !ok || a.Op != "=" {
			return true
		}
		li, lp := ck.placePath(a.L)
		if li != target {
			// Also match by name if placePath couldn't resolve.
			if pe, ok := unparenExpr(a.L).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == tname {
				rebound = true
				return false
			}
			return true
		}
		// Assigning to an array index (`list[0] = n`) does NOT kill borrows of `list[_]`.
		for _, s := range lp {
			if s == "[_]" || strings.HasPrefix(s, "[") {
				return true
			}
		}
		// Assigning `*list = n` where `list: Box<&mut T>` re-points the inner `&mut T`
		// and kills borrows of `list.value` (issue #62007).
		if len(lp) == 1 && lp[0] == "*" {
			if vt := ck.vars[target].ty; vt.known() && vt.Def == boxDef {
				rebound = true
				return false
			}
		}
		// Assigning to a prefix of the borrowed path (e.g. `list = n` for `list.value`,
		// or `list.0 = n` for `list.0.value`, NOT `list.1 = n` for `list.0.value`!)
		// re-points the `&mut` reference if the assigned place is a `&mut` ref or whole local.
		if len(lp) <= len(path) && overlaps(lp, path) {
			rebound = true
			return false
		}
		return true
	})
	return rebound
}

// checkSelfLifetimeLockMethod reports/locks a receiver borrowed for its own
// lifetime `'a` (`impl<'a> Foo<'a> { fn insert(&'a mut self) {} }`): calling
// `foo.insert()` borrows `foo` mutably for its entire remaining scope, so a
// second `foo.insert()` (or any other borrow of `foo`) is E0499/E0502!
func (ck *checker) checkSelfLifetimeLockMethod(e *syntax.MethodCallExpr, recv *Ty) {
	if ck.flow.moved == nil || ck.flow.closure > 0 || !recv.known() {
		return
	}
	rb := derefBase(recv)
	if !rb.known() || rb.Def.Mod == nil || rb.Def.Mod.Crate != ck.in.g.main {
		return
	}
	var matchedImpl *Impl
	var matchedFn *FnDef
	for _, im := range rb.Def.Impls {
		if im.Trait != nil {
			continue
		}
		if f, ok := im.Fns[e.Method]; ok && f.HasSelf() && f.Item != nil {
			if matchedFn != nil {
				return // ambiguous
			}
			matchedImpl, matchedFn = im, f
		}
	}
	if matchedFn == nil || matchedImpl == nil || matchedImpl.Item == nil {
		return
	}
	sp := matchedFn.Item.Sig.SelfParam
	if sp == nil || !sp.Ref || !sp.Mut || sp.Type != nil || sp.Lifetime == "" || sp.Lifetime == "'_" || sp.Lifetime == "'static" {
		return
	}
	// Check if `sp.Lifetime` appears as a lifetime argument of the impl's SelfTy (`impl<'a> Foo<'a>`).
	selfLts := typeLifetimes(matchedImpl.Item.SelfTy)
	if !selfLts[sp.Lifetime] {
		return
	}
	i, p := ck.placePath(e.Recv)
	if i < 0 {
		return
	}
	// Lock `(i, p)` mutably for the remainder of `i`'s scope!
	ck.flow.calls++
	ck.flow.origins++
	ck.flow.borrows = append(ck.flow.borrows, borrowRec{
		ref: i, target: i, path: p, mut: true, origin: ck.flow.origins, dropLive: true,
		frame: len(ck.flow.frames) - 1,
	})
}

// checkLoopInvariantMutCall reports E0499 when a call inside a loop passes an
// outer `&'a mut` local/place to a function whose parameter ties the outer
// `&'a mut` lifetime `'a` to an invariant inner `'a` (e.g.
// `fn test2<'a>(disks: &'a mut [Option<(P, &'a mut Vec<u8>)>])`) OR passes an
// outer `&'a mut T` parameter to a function pointer `fn(&'a mut T)` with that
// same enclosing lifetime `'a` (`borrowck__mut-borrow-in-loop.rs`,
// `borrowck__wrong-loop-explain-borrow-error-issue-164169.rs`).
func (ck *checker) checkLoopInvariantMutCall(e *syntax.CallExpr, ent any) {
	if ck.flow.moved == nil || ck.flow.loopBodyBlock == nil || ck.flow.closure > 0 {
		return
	}
	if ck.currentBlockExitsLoop() {
		return
	}
	loopMark := ck.flow.loopBodyMark
	// Case 1: Function with self-referential invariant `&'a mut ... &'a mut ...` parameter.
	if fd, ok := ent.(*FnDef); ok && fd.Item != nil {
		sig := &fd.Item.Sig
		for i, p := range sig.Params {
			if i >= len(e.Args) {
				break
			}
			rt, ok := unparenType(p.Type).(*syntax.RefType)
			if !ok || !rt.Mut || rt.Lifetime == "" || rt.Lifetime == "'_" || rt.Lifetime == "'static" {
				continue
			}
			// Does `rt.Lifetime` also appear inside `rt.Elem`? (Invariant in `'a`!)
			if !typeLifetimes(rt.Elem)[rt.Lifetime] {
				continue
			}
			arg := unparenExpr(e.Args[i])
			var target int
			var path []string
			if re, ok := arg.(*syntax.RefExpr); ok && re.Mut && !re.Raw {
				target, path = ck.placePath(re.X)
			} else if vi := ck.varIdx(arg); vi >= 0 && isMutRefTy(ck.vars[vi].ty) {
				target, path = vi, []string{"*"}
			} else {
				continue
			}
			if target >= 0 && target < loopMark && !ck.mutBorrowReboundInLoop(ck.flow.loopBodyBlock, target, path) {
				ck.errorf(startPos(e.Args[i]), "E0499", "cannot borrow `%s` as mutable more than once at a time", placeName(ck.vars[target].name, path))
				return
			}
		}
		return
	}
	// Case 2: Calling a function pointer field `(self.func)(arg)` where `self.func`
	// has type `fn(&'a mut T)` and `'a` is in `ck.ltScope` (enclosing fn/impl lifetime).
	if ent == nil && len(e.Args) > 0 {
		fnField, ok := unparenExpr(e.Fn).(*syntax.FieldExpr)
		if !ok {
			return
		}
		bt := derefBase(ck.exprTys[fnField.X])
		if !bt.known() || bt.Def.Kind != TDStruct {
			return
		}
		fi, ok := bt.Def.FieldIdx[fnField.Name]
		if !ok {
			return
		}
		fpt, ok := unparenType(bt.Def.Fields[fi].Type).(*syntax.FnPtrType)
		if !ok {
			return
		}
		for i, p := range fpt.Params {
			if i >= len(e.Args) {
				break
			}
			rt, ok := unparenType(p).(*syntax.RefType)
			if !ok || !rt.Mut || rt.Lifetime == "" || rt.Lifetime == "'_" || rt.Lifetime == "'static" {
				continue
			}
			if !slices.Contains(ck.ltScope, rt.Lifetime) {
				continue
			}
			if vi := ck.varIdx(unparenExpr(e.Args[i])); vi >= 0 && vi < loopMark && isMutRefTy(ck.vars[vi].ty) {
				if !ck.mutBorrowReboundInLoop(ck.flow.loopBodyBlock, vi, []string{"*"}) {
					ck.errorf(startPos(e.Args[i]), "E0499", "cannot borrow `*%s` as mutable more than once at a time", ck.vars[vi].name)
					return
				}
			}
		}
	}
}

// ============================================================================
// Phase 5: E0521 (Borrowed Data Escapes Outside of Function/Method/Closure)
// ============================================================================

// markParamNonStatic records paramSyn and nonStaticParam on function/method
// parameters whose written type carries a non-'static lifetime (e.g., `&T`,
// `&'a T`, `Box<dyn Trait + 'a>`, `&dyn Error`).
func (ck *checker) markParamNonStatic(syn syntax.Type, mark int) {
	if syn == nil {
		return
	}
	nonStatic := ck.syntaxTypeIsNonStaticBorrowed(syn)
	for i := mark; i < len(ck.vars); i++ {
		ck.vars[i].paramSyn = syn
		if nonStatic {
			ck.vars[i].nonStaticParam = true
		}
	}
}

func (ck *checker) syntaxTypeIsNonStaticBorrowed(t syntax.Type) bool {
	if t == nil {
		return false
	}
	switch x := unparenType(t).(type) {
	case *syntax.RefType:
		if x.Lifetime == "'static" {
			return ck.syntaxTypeIsNonStaticBorrowed(x.Elem)
		}
		return true
	case *syntax.DynTraitType:
		for _, b := range x.Bounds {
			if b.Trait == nil && b.Lifetime == "'static" {
				return false
			}
			if b.Trait == nil && b.Lifetime != "" && b.Lifetime != "'static" {
				return true
			}
		}
		return false
	case *syntax.PathType:
		if x.Path == nil || len(x.Path.Segments) == 0 {
			return false
		}
		last := x.Path.Segments[len(x.Path.Segments)-1]
		if last.Args != nil {
			for _, a := range last.Args.Args {
				if a.Lifetime != "" && a.Lifetime != "'static" {
					return true
				}
				if a.Type != nil && ck.syntaxTypeIsNonStaticBorrowed(a.Type) {
					return true
				}
			}
		}
	case *syntax.TupleType:
		for _, el := range x.Elems {
			if ck.syntaxTypeIsNonStaticBorrowed(el) {
				return true
			}
		}
	case *syntax.ArrayType:
		return ck.syntaxTypeIsNonStaticBorrowed(x.Elem)
	case *syntax.SliceType:
		return ck.syntaxTypeIsNonStaticBorrowed(x.Elem)
	}
	return false
}

// isHrtbClosureParamType reports whether a closure parameter's explicit written
// type introduces a higher-ranked lifetime (`|x: &T|`, `|x: &mut T|`, `|x: &'_ T|`)
// as opposed to `'static` or a named outer lifetime in `ck.ltScope`.
func (ck *checker) isHrtbClosureParamType(t syntax.Type) bool {
	if t == nil {
		return false
	}
	rt, ok := unparenType(t).(*syntax.RefType)
	if !ok {
		return false
	}
	if rt.Lifetime == "'static" {
		return false
	}
	if rt.Lifetime != "" && rt.Lifetime != "'_" && slices.Contains(ck.ltScope, rt.Lifetime) {
		return false
	}
	return true
}

// checkCallHrtbClosureArg checks a closure argument passed to a function/method
// parameter expecting a higher-ranked `Fn`/`FnMut`/`FnOnce` with an elided or
// `for<'r>` lifetime on parameter `k` (`F: FnOnce(&isize)`, `F: for<'r> FnOnce(&'r ())`,
// `&mut dyn FnMut(&isize)`, `Box<dyn for<'z> FnMut(&'z isize)>`).
// When the closure body lets that parameter escape into an outer variable (via
// assignment or `.push(...)`), reports E0521.
func (ck *checker) checkCallHrtbClosureArgs(fd *FnDef, p *syntax.Path, e *syntax.CallExpr) {
	if fd == nil || fd.Item == nil {
		return
	}
	sig := &fd.Item.Sig
	for i, a := range e.Args {
		if i >= len(sig.Params) {
			break
		}
		cl := unwrapClosureArg(a)
		if cl == nil {
			continue
		}
		var hrtbParams []bool
		// First check turbofish on the callee (`ignore::<Box<dyn for<'z> FnMut(&'z isize)>>(Box::new(|z| ...))`).
		if p != nil && len(p.Segments) > 0 && p.Segments[len(p.Segments)-1].Args != nil {
			ga := p.Segments[len(p.Segments)-1].Args
			if pt, ok := unparenType(sig.Params[i].Type).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
				tname := pt.Path.Segments[0].Name
				for gi, gp := range sig.Generics.Params {
					if gp.Kind == syntax.TypeParam && gp.Name == tname && gi < len(ga.Args) && ga.Args[gi].Type != nil {
						hrtbParams = fnTraitHrtbParamMask(ga.Args[gi].Type, nil)
					}
				}
			}
		}
		if len(hrtbParams) == 0 {
			hrtbParams = fnTraitHrtbParamMask(sig.Params[i].Type, &sig.Generics)
		}
		if len(hrtbParams) == 0 {
			continue
		}
		ck.checkClosureHrtbEscapes(cl, hrtbParams)
	}
}

func unwrapClosureArg(e syntax.Expr) *syntax.ClosureExpr {
	for {
		u := unparenExpr(e)
		switch x := u.(type) {
		case *syntax.ClosureExpr:
			return x
		case *syntax.RefExpr:
			e = x.X
			continue
		case *syntax.CallExpr:
			// `Box::new(|z| ...)`
			if pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr); ok && len(x.Args) == 1 && isLoanPreservingStdCtor(pe.Path) {
				e = x.Args[0]
				continue
			}
		}
		return nil
	}
}

// fnTraitHrtbParamMask inspects a parameter type (like `F` with `F: FnOnce(&isize)`,
// `F: for<'r> FnOnce(&'r ())`, `&mut dyn FnMut(&isize)`, `Box<dyn for<'z> FnMut(&'z isize)>`)
// and returns a bool slice marking which closure parameters are higher-ranked references.
func fnTraitHrtbParamMask(t syntax.Type, g *syntax.Generics) []bool {
	if t == nil {
		return nil
	}
	// Collect free lifetime parameters of `g` (NOT higher-ranked!).
	freeLts := map[string]bool{}
	if g != nil {
		for _, gp := range g.Params {
			if gp.Kind == syntax.LifetimeParam {
				freeLts[gp.Name] = true
			}
		}
	}
	checkBounds := func(bs []syntax.Bound) []bool {
		for _, b := range bs {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Name != "Fn" && last.Name != "FnMut" && last.Name != "FnOnce" {
				continue
			}
			if last.Args == nil || !last.Args.Paren || len(last.Args.Inputs) == 0 {
				continue
			}
			forLts := map[string]bool{}
			for _, fl := range b.ForLifetimes {
				forLts[fl] = true
			}
			mask := make([]bool, len(last.Args.Inputs))
			anyTrue := false
			for k, inp := range last.Args.Inputs {
				if rt, ok := unparenType(inp).(*syntax.RefType); ok {
					if rt.Lifetime == "'static" {
						continue
					}
					if rt.Lifetime == "" || rt.Lifetime == "'_" || forLts[rt.Lifetime] || !freeLts[rt.Lifetime] {
						mask[k] = true
						anyTrue = true
					}
				}
			}
			if anyTrue {
				return mask
			}
		}
		return nil
	}
	switch x := unparenType(t).(type) {
	case *syntax.RefType:
		return fnTraitHrtbParamMask(x.Elem, g)
	case *syntax.DynTraitType:
		return checkBounds(x.Bounds)
	case *syntax.ImplTraitType:
		return checkBounds(x.Bounds)
	case *syntax.PathType:
		if x.Path == nil || len(x.Path.Segments) == 0 {
			return nil
		}
		last := x.Path.Segments[len(x.Path.Segments)-1]
		// `Box<dyn FnMut(...)>`
		if last.Name == "Box" && last.Args != nil && len(last.Args.Args) == 1 && last.Args.Args[0].Type != nil {
			return fnTraitHrtbParamMask(last.Args.Args[0].Type, g)
		}
		if g != nil && len(x.Path.Segments) == 1 && !x.Path.Global && x.Path.QSelf == nil {
			if isTypeParam(g, last.Name) {
				return checkBounds(paramBounds(g, last.Name))
			}
		}
	}
	return nil
}

// checkClosureHrtbEscapes scans `cl.Body` for escapes of closure parameters
// whose index is marked true in `hrtbMask` into variables declared outside `cl`.
func (ck *checker) checkClosureHrtbEscapes(cl *syntax.ClosureExpr, hrtbMask []bool) {
	hrtbNames := map[string]bool{}
	for idx, p := range cl.Params {
		if idx < len(hrtbMask) && hrtbMask[idx] {
			if ip, ok := p.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
				hrtbNames[ip.Name] = true
			}
		}
	}
	if len(hrtbNames) == 0 {
		return
	}
	inner := map[string]bool{}
	for _, p := range cl.Params {
		visitSyntax(p.Pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok {
				inner[ip.Name] = true
			}
			return true
		})
	}
	visitSyntax(cl.Body, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok {
			inner[ip.Name] = true
		}
		return true
	})
	isOuterVar := func(name string) bool {
		if inner[name] {
			return false
		}
		return ck.hasVar(name)
	}
	visitSyntax(cl.Body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ClosureExpr:
			return x == cl
		case *syntax.AssignExpr:
			if x.Op == "=" {
				if pe, ok := unparenExpr(x.L).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					if isOuterVar(pe.Path.Segments[0].Name) && exprEscapesRefName(x.R, hrtbNames) {
						ck.errorf(startPos(x.L), "E0521", "borrowed data escapes outside of closure")
						return false
					}
				}
			}
		case *syntax.MethodCallExpr:
			if x.Method == "push" || x.Method == "push_back" || x.Method == "push_front" || x.Method == "insert" || x.Method == "set" || x.Method == "replace" {
				if pe, ok := unparenExpr(x.Recv).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					if isOuterVar(pe.Path.Segments[0].Name) {
						for _, a := range x.Args {
							if exprEscapesRefName(a, hrtbNames) {
								ck.errorf(startPos(x), "E0521", "borrowed data escapes outside of closure")
								return false
							}
						}
					}
				}
			}
		}
		return true
	})
}

// exprEscapesRefName reports whether `e` passes through a reference named in
// `names` without dereferencing it to a non-reference value (e.g. `y`, `Some(y)`,
// `(y,)`, `&*y` -> true; `*y` -> false).
func exprEscapesRefName(e syntax.Expr, names map[string]bool) bool {
	if e == nil {
		return false
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.PathExpr:
		return x.Path != nil && !x.Path.Global && x.Path.QSelf == nil && len(x.Path.Segments) == 1 && names[x.Path.Segments[0].Name]
	case *syntax.RefExpr:
		if x.Raw {
			return false
		}
		// `&*y` reborrows `y`!
		if u, ok := unparenExpr(x.X).(*syntax.UnaryExpr); ok && u.Op == "*" {
			return exprEscapesRefName(u.X, names)
		}
		return exprEscapesRefName(x.X, names)
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			if exprEscapesRefName(el, names) {
				return true
			}
		}
	case *syntax.ArrayExpr:
		for _, el := range x.Elems {
			if exprEscapesRefName(el, names) {
				return true
			}
		}
	case *syntax.CallExpr:
		// `Some(y)`, `Ok(y)`, `Box::new(y)`, tuple struct ctor `Wrap(y)` —
		// NOT an arbitrary function or closure call like `f(y)`.
		if isWrapperCall(x.Fn) {
			for _, a := range x.Args {
				if exprEscapesRefName(a, names) {
					return true
				}
			}
		}
	case *syntax.StructExpr:
		for _, f := range x.Fields {
			if exprEscapesRefName(f.Value, names) {
				return true
			}
		}
	}
	return false
}

// checkClosureDirectEscapes checks inside a closure body when:
//  1. An explicit higher-ranked closure param (`|x: &T|`) is assigned/pushed to
//     an outer variable (`lines_to_use.push(installed_id)`, `f = Some(x)`) or
//     passed to a `fn(&'static T)` param (`b(x)` -> E0521);
//  2. Inside a `move ||` closure, a reference `&a` to a moved-in outer local `a`
//     is stored into another moved-in outer local `b` (`b = Some(&a)` -> E0521).
func (ck *checker) checkClosureAssignE0521(e *syntax.AssignExpr) {
	if ck.flow.closure == 0 || len(ck.closureMarks) == 0 || e.Op != "=" {
		return
	}
	scope := ck.closureMarks[len(ck.closureMarks)-1]
	li := ck.varIdx(unparenExpr(e.L))
	if li < 0 || li >= scope.mark {
		return // LHS is local to the closure, does not escape
	}
	// 1. Check if RHS carries an hrtbParam of this closure.
	hrtbNames := map[string]bool{}
	for i := scope.mark; i < len(ck.vars); i++ {
		if ck.vars[i].hrtbParam {
			shadowed := false
			for j := i + 1; j < len(ck.vars); j++ {
				if ck.vars[j].name == ck.vars[i].name {
					shadowed = true
					break
				}
			}
			if !shadowed {
				hrtbNames[ck.vars[i].name] = true
			}
		}
	}
	if len(hrtbNames) > 0 && exprEscapesRefName(e.R, hrtbNames) {
		ck.errorf(startPos(e.L), "E0521", "borrowed data escapes outside of closure")
		return
	}
	// 2. Inside a `move ||` closure, storing `&a` (borrowing an owned upvar `a < scope.mark`)
	//    into another upvar `b < scope.mark` (`b = Some(&a)`) escapes the closure call!
	if scope.move && ck.exprBorrowsMovedUpvar(e.R, scope.mark) {
		ck.errorf(startPos(e.L), "E0521", "borrowed data escapes outside of closure")
	}
}

func (ck *checker) exprBorrowsMovedUpvar(e syntax.Expr, mark int) bool {
	found := false
	visitSyntax(e, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.ClosureExpr:
			return false
		case *syntax.RefExpr:
			if !x.Raw {
				if ri := ck.rootVar(x.X); ri >= 0 && ri < mark {
					vt := ck.vars[ri].ty
					if vt.known() && vt.Def != refDef && vt.Def != ptrDef {
						found = true
						return false
					}
				}
			}
		}
		return true
	})
	return found
}

// checkClosureMethodPushE0521 reports E0521 when a closure pushes an explicit
// higher-ranked closure parameter (`|id: &CrateId|`) into an outer container.
func (ck *checker) checkClosureMethodPushE0521(e *syntax.MethodCallExpr) {
	if ck.flow.closure == 0 || len(ck.closureMarks) == 0 {
		return
	}
	if e.Method != "push" && e.Method != "push_back" && e.Method != "push_front" && e.Method != "insert" && e.Method != "set" && e.Method != "replace" {
		return
	}
	scope := ck.closureMarks[len(ck.closureMarks)-1]
	ri := ck.varIdx(unparenExpr(e.Recv))
	if ri < 0 || ri >= scope.mark {
		return
	}
	hrtbNames := map[string]bool{}
	for i := scope.mark; i < len(ck.vars); i++ {
		if ck.vars[i].hrtbParam {
			shadowed := false
			for j := i + 1; j < len(ck.vars); j++ {
				if ck.vars[j].name == ck.vars[i].name {
					shadowed = true
					break
				}
			}
			if !shadowed {
				hrtbNames[ck.vars[i].name] = true
			}
		}
	}
	if len(hrtbNames) == 0 {
		return
	}
	for _, a := range e.Args {
		if exprEscapesRefName(a, hrtbNames) {
			ck.errorf(startPos(e), "E0521", "borrowed data escapes outside of closure")
			return
		}
	}
}

// checkFnPtrStaticParamE0521 reports E0521 when a higher-ranked closure
// parameter (`|x: &i32, b: fn(&'static i32)| { b(x); }`) is passed to a
// function pointer local expecting `&'static T`.
func (ck *checker) checkFnPtrStaticParamE0521(callee *syntax.PathExpr, args []syntax.Expr) {
	if ck.flow.closure == 0 || len(args) == 0 {
		return
	}
	ci := ck.varIdx(callee)
	if ci < 0 || ck.vars[ci].paramSyn == nil {
		return
	}
	fpt, ok := unparenType(ck.vars[ci].paramSyn).(*syntax.FnPtrType)
	if !ok {
		return
	}
	for i, a := range args {
		if i >= len(fpt.Params) {
			break
		}
		if rt, ok := unparenType(fpt.Params[i]).(*syntax.RefType); ok && rt.Lifetime == "'static" {
			if ai := ck.varIdx(unparenExpr(a)); ai >= 0 && ck.vars[ai].hrtbParam {
				ck.errorf(startPos(a), "E0521", "borrowed data escapes outside of closure")
				return
			}
		}
	}
}

// checkCallStaticEscapeE0521 reports E0521 when calling a function/method that
// requires `'static` on an argument (via `T: 'static`, `F: FnOnce() + 'static`,
// `&'static ...`, or a trait whose only impl for `Box<dyn T>` has implicit `+'static`)
// with an argument that is or captures a non-`'static` function/method parameter
// (`&self`, `x: &'a T`, `x: Box<dyn Debug + 'a>`).
func (ck *checker) checkCallStaticEscapeE0521(fd *FnDef, e *syntax.CallExpr) {
	if fd == nil || fd.Item == nil || ck.flow.closure > 0 {
		return
	}
	sig := &fd.Item.Sig
	if sig.SelfParam != nil {
		return
	}
	// 1. Parameters explicitly requiring `'static` (`T: 'static`, `F: FnOnce() + 'static`).
	for _, pi := range staticParams(fd) {
		if pi < len(e.Args) && ck.exprCapturesNonStaticParam(e.Args[pi], 0) {
			ck.errorf(startPos(e), "E0521", "borrowed data escapes outside of function")
			return
		}
	}
	// 2. Parameter typed directly as `&'static ...` receiving a non-'static param,
	//    or `&'static &'a ...` implying `'a: 'static`, or explicit `where 'a: 'static`
	//    (directly or transitively `'a: 'b, 'b: 'static`), or `*const/*mut dyn Trait<'static>`
	//    or `&Wrapper<dyn Trait>` (implicit `+'static` object-lifetime default).
	staticLts := map[string]bool{"'static": true}
	for _, gp := range sig.Generics.Params {
		if gp.Kind == syntax.LifetimeParam {
			for _, b := range gp.Bounds {
				if b.Trait == nil && b.Lifetime == "'static" {
					staticLts[gp.Name] = true
				}
			}
		}
	}
	// Propagate transitive lifetime outlives bounds to `'static` (`'a: 'b, 'b: 'static`).
	ltChanged := true
	for ltChanged {
		ltChanged = false
		for _, gp := range sig.Generics.Params {
			if gp.Kind != syntax.LifetimeParam || staticLts[gp.Name] {
				continue
			}
			for _, b := range gp.Bounds {
				if b.Trait == nil && staticLts[b.Lifetime] {
					staticLts[gp.Name] = true
					ltChanged = true
				}
			}
		}
		for _, wp := range sig.Generics.Where {
			if wp.Lifetime == "" || staticLts[wp.Lifetime] {
				continue
			}
			for _, b := range wp.Bounds {
				if b.Trait == nil && staticLts[b.Lifetime] {
					staticLts[wp.Lifetime] = true
					ltChanged = true
				}
			}
		}
	}
	for i, p := range sig.Params {
		if i >= len(e.Args) {
			break
		}
		if rt, ok := unparenType(p.Type).(*syntax.RefType); ok && rt.Lifetime == "'static" {
			if ck.exprCapturesNonStaticParam(e.Args[i], 0) {
				ck.errorf(startPos(e.Args[i]), "E0521", "borrowed data escapes outside of function")
				return
			}
			for lt := range typeLifetimes(rt.Elem) {
				staticLts[lt] = true
			}
		}
		// Raw pointer to `dyn Trait<'static>` (e.g. `require_static(ptr as _)`).
		if pt, ok := unparenType(p.Type).(*syntax.PtrType); ok && typeMentionsStaticDyn(pt.Elem) {
			if ck.argHasNonStaticLifetime(e.Args[i]) {
				ck.errorf(startPos(e), "E0521", "borrowed data escapes outside of function")
				return
			}
		}
		// `&Wrapper<dyn Trait>` where `Wrapper<T>` has no lifetime parameters so
		// `dyn Trait` defaults to `'static`, called with `&Wrapper<dyn Trait + 'a>`.
		if ck.paramHasImplicitStaticDyn(p.Type, fd.Mod) && ck.argHasNonStaticExplicitDyn(e.Args[i]) {
			ck.errorf(startPos(e), "E0521", "borrowed data escapes outside of function")
			return
		}
	}
	if len(staticLts) > 1 {
		for i, p := range sig.Params {
			if i >= len(e.Args) {
				break
			}
			for lt := range typeLifetimes(p.Type) {
				if staticLts[lt] && ck.exprCapturesNonStaticParam(e.Args[i], 0) {
					ck.errorf(startPos(e), "E0521", "borrowed data escapes outside of function")
					return
				}
			}
		}
	}
	// 3. Generic parameter `T: SomeTrait` where arg is `Box<dyn Debug + 'a>`
	//    (non-'static) and `SomeTrait`'s impl for `Box<dyn Debug>` has implicit `+'static`!
	for i, p := range sig.Params {
		if i >= len(e.Args) {
			break
		}
		pt, ok := unparenType(p.Type).(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.Global || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 {
			continue
		}
		tname := pt.Path.Segments[0].Name
		if !isTypeParam(&sig.Generics, tname) {
			continue
		}
		ai := ck.varIdx(unparenExpr(e.Args[i]))
		if ai < 0 || !ck.vars[ai].nonStaticParam || ck.vars[ai].paramSyn == nil {
			continue
		}
		// Check if `ai` is `Box<dyn Trait + 'a>` (non-'static dyn inside Box).
		if !isNonStaticBoxDyn(ck.vars[ai].paramSyn) {
			continue
		}
		for _, b := range paramBounds(&sig.Generics, tname) {
			if b.Trait == nil {
				continue
			}
			var tent any
			ck.quiet(func() { tent = ck.in.resolvePathIn(b.Trait, nsType, fd.Mod, nil) })
			td, ok := tent.(*TraitDef)
			if !ok || td == nil {
				continue
			}
			if ck.traitImplForBoxDynRequiresStatic(td) {
				ck.errorf(startPos(e.Args[i]), "E0521", "borrowed data escapes outside of function")
				return
			}
		}
	}
}

func isNonStaticBoxDyn(t syntax.Type) bool {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Box" || last.Args == nil || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
		return false
	}
	to, ok := unparenType(last.Args.Args[0].Type).(*syntax.DynTraitType)
	if !ok {
		return false
	}
	for _, b := range to.Bounds {
		if b.Trait == nil && b.Lifetime != "" && b.Lifetime != "'static" {
			return true
		}
	}
	return false
}

// traitImplForBoxDynRequiresStatic reports whether trait `td` has an impl for
// `Box<dyn Trait>` with an IMPLICIT `+'static` (no explicit lifetime bound like `'_`
// or `'a`), and NO impl allowing a non-'static lifetime.
func (ck *checker) traitImplForBoxDynRequiresStatic(td *TraitDef) bool {
	foundStatic := false
	for _, ims := range [][]*Impl{ck.in.g.userImpls, ck.in.g.blanketImpls} {
		for _, im := range ims {
			if im.Trait != td || im.Item == nil {
				continue
			}
			pt, ok := unparenType(im.Item.SelfTy).(*syntax.PathType)
			if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
				continue
			}
			last := pt.Path.Segments[len(pt.Path.Segments)-1]
			if last.Name != "Box" || last.Args == nil || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
				continue
			}
			to, ok := unparenType(last.Args.Args[0].Type).(*syntax.DynTraitType)
			if !ok {
				continue
			}
			hasExplicitNonStatic := false
			for _, b := range to.Bounds {
				if b.Trait == nil && b.Lifetime != "" && b.Lifetime != "'static" {
					hasExplicitNonStatic = true
				}
			}
			if hasExplicitNonStatic {
				return false
			}
			foundStatic = true
		}
	}
	return foundStatic
}

// exprCapturesNonStaticParam reports whether `e` directly is, or is a closure /
// async block / local closure capturing, a non-'static function/method parameter
// (`&self`, `used_arg: &'a u8`, `x: &()`).
func (ck *checker) exprCapturesNonStaticParam(e syntax.Expr, depth int) bool {
	if e == nil || depth > 6 {
		return false
	}
	u := unparenExpr(e)
	switch x := u.(type) {
	case *syntax.PathExpr:
		i := ck.varIdx(x)
		if i < 0 {
			return false
		}
		if ck.vars[i].nonStaticParam {
			return true
		}
		if ck.vars[i].closure != nil {
			return ck.exprCapturesNonStaticParam(ck.vars[i].closure, depth+1)
		}
		return false
	case *syntax.RefExpr:
		if !x.Raw {
			return ck.exprCapturesNonStaticParam(x.X, depth+1)
		}
	case *syntax.ClosureExpr:
		return ck.bodyCapturesNonStaticParam(x.Body, x.Params)
	case *syntax.BlockExpr:
		if x.Async {
			return ck.bodyCapturesNonStaticParam(x, nil)
		}
	}
	return false
}

func (ck *checker) bodyCapturesNonStaticParam(body syntax.Expr, params []syntax.ClosureParam) bool {
	inner := map[string]bool{}
	for _, p := range params {
		visitSyntax(p.Pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok {
				inner[ip.Name] = true
			}
			return true
		})
	}
	visitSyntax(body, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok {
			inner[ip.Name] = true
		}
		return true
	})
	found := false
	visitSyntax(body, func(n any) bool {
		if found {
			return false
		}
		pe, ok := n.(*syntax.PathExpr)
		if !ok || pe.Path == nil || pe.Path.Global || pe.Path.QSelf != nil || len(pe.Path.Segments) != 1 {
			return true
		}
		name := pe.Path.Segments[0].Name
		if inner[name] {
			return true
		}
		if i := ck.varIdx(pe); i >= 0 && ck.vars[i].nonStaticParam {
			found = true
			return false
		}
		return true
	})
	return found
}

// checkMethodStaticDynE0521 reports E0521 for methods requiring `dyn Trait + 'static`
// called on a non-'static `&dyn Trait`:
//  1. `(&dyn Error)::is::<T>()` / `downcast_ref::<T>()` / `downcast_mut::<T>()`
//     where `err: &dyn Error` has no `+'static` bound (`regions-static-bound-on-type-param.rs`);
//  2. `impl<T> MyTrait<T> for dyn ObjectTrait<T>` (implicit `+'static` on `dyn`)
//     called on `val: &'a dyn ObjectTrait<T>` (`impl-on-dyn-trait-with-implicit-static-bound.rs`);
//  3. `bar.debug_with(cx)` where `cx: &dyn DebugContext` (non-'static) is passed to
//     a method whose impl header has implicit `+'static` on `dyn DebugContext`
//     (`nll__issue-54779-anon-static-lifetime.rs`).
func (ck *checker) checkMethodStaticDynE0521(e *syntax.MethodCallExpr, recv *Ty) {
	if ck.flow.closure > 0 {
		return
	}
	ri := ck.varIdx(unparenExpr(e.Recv))
	if ri >= 0 && ck.vars[ri].nonStaticParam && ck.vars[ri].paramSyn != nil {
		if isNonStaticRefDyn(ck.vars[ri].paramSyn) {
			// Case 1: `err.is::<T>()` / `err.downcast_ref::<T>()` on `&dyn Error` (without `+'static`).
			if e.Method == "is" || e.Method == "downcast_ref" || e.Method == "downcast_mut" {
				if refDynTraitName(ck.vars[ri].paramSyn) == "Error" {
					ck.errorf(startPos(e), "E0521", "borrowed data escapes outside of function")
					return
				}
			}
			// Case 2: Trait impl `impl MyTrait for dyn ObjectTrait` with implicit `+'static`.
			objTrait := refDynTraitName(ck.vars[ri].paramSyn)
			if objTrait != "" && ck.dynImplMethodRequiresStatic(objTrait, e.Method) {
				ck.errorf(startPos(e), "E0521", "borrowed data escapes outside of function")
				return
			}
		}
	}
	// Case 3: `bar.debug_with(cx)` where `cx` is `&dyn DebugContext` (non-'static)
	// and `impl DebugWith<dyn DebugContext>` has implicit `+'static` on `dyn DebugContext`.
	if len(e.Args) == 1 {
		if ai := ck.varIdx(unparenExpr(e.Args[0])); ai >= 0 && ck.vars[ai].nonStaticParam && ck.vars[ai].paramSyn != nil {
			if isNonStaticRefDyn(ck.vars[ai].paramSyn) {
				argDyn := refDynTraitName(ck.vars[ai].paramSyn)
				if rb := derefBase(recv); rb.known() && argDyn != "" && ck.receiverImplArgDynRequiresStatic(rb.Def, e.Method, argDyn) {
					ck.errorf(e.Pos, "E0521", "borrowed data escapes outside of method")
					return
				}
			}
		}
	}
}

func isNonStaticRefDyn(t syntax.Type) bool {
	rt, ok := unparenType(t).(*syntax.RefType)
	if !ok || rt.Lifetime == "'static" {
		return false
	}
	to, ok := unparenType(rt.Elem).(*syntax.DynTraitType)
	if !ok {
		return false
	}
	for _, b := range to.Bounds {
		if b.Trait == nil && b.Lifetime == "'static" {
			return false
		}
	}
	return true
}

func refDynTraitName(t syntax.Type) string {
	rt, ok := unparenType(t).(*syntax.RefType)
	if !ok {
		return ""
	}
	to, ok := unparenType(rt.Elem).(*syntax.DynTraitType)
	if !ok {
		return ""
	}
	for _, b := range to.Bounds {
		if b.Trait != nil && len(b.Trait.Segments) > 0 {
			return b.Trait.Segments[len(b.Trait.Segments)-1].Name
		}
	}
	return ""
}

func (ck *checker) dynImplMethodRequiresStatic(objTrait, method string) bool {
	foundStatic := false
	for _, ims := range [][]*Impl{ck.in.g.userImpls, ck.in.g.blanketImpls} {
		for _, im := range ims {
			if im.Item == nil {
				continue
			}
			to, ok := unparenType(im.Item.SelfTy).(*syntax.DynTraitType)
			if !ok {
				continue
			}
			matchesObj := false
			hasNonStaticLt := false
			for _, b := range to.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == objTrait {
					matchesObj = true
				}
				if b.Trait == nil && b.Lifetime != "" && b.Lifetime != "'static" {
					hasNonStaticLt = true
				}
			}
			if !matchesObj {
				continue
			}
			_, hasFn := im.Fns[method]
			if !hasFn && im.Trait != nil {
				_, hasFn = im.Trait.Fns[method]
			}
			if !hasFn {
				continue
			}
			if hasNonStaticLt {
				return false
			}
			foundStatic = true
		}
	}
	return foundStatic
}

func (ck *checker) receiverImplArgDynRequiresStatic(d *TypeDef, method, dynTrait string) bool {
	foundStatic := false
	for _, im := range d.Impls {
		if im.Trait == nil || im.Item == nil || im.Item.Trait == nil {
			continue
		}
		_, hasFn := im.Fns[method]
		if !hasFn {
			_, hasFn = im.Trait.Fns[method]
		}
		if !hasFn {
			continue
		}
		last := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
		if last.Args == nil {
			continue
		}
		for _, a := range last.Args.Args {
			to, ok := unparenType(a.Type).(*syntax.DynTraitType)
			if !ok {
				continue
			}
			matches := false
			hasNonStatic := false
			for _, b := range to.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == dynTrait {
					matches = true
				}
				if b.Trait == nil && b.Lifetime != "" && b.Lifetime != "'static" {
					hasNonStatic = true
				}
			}
			if matches {
				if hasNonStatic {
					return false
				}
				foundStatic = true
			}
		}
	}
	return foundStatic
}

// checkCastStaticDynE0521 reports E0521 when casting `&RefCell<...>` holding a
// non-'static borrow to `&RefCell<dyn Read>` (where `dyn Read` inside `RefCell`
// defaults to `dyn Read + 'static`, `lifetimes__issue-90600-expected-return-static-indirect.rs`).
func (ck *checker) checkCastStaticDynE0521(e *syntax.CastExpr) {
	rt, ok := unparenType(e.Type).(*syntax.RefType)
	if !ok {
		return
	}
	pt, ok := unparenType(rt.Elem).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "RefCell" || last.Args == nil || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
		return
	}
	to, ok := unparenType(last.Args.Args[0].Type).(*syntax.DynTraitType)
	if !ok {
		return
	}
	for _, b := range to.Bounds {
		if b.Trait == nil && b.Lifetime != "" && b.Lifetime != "'static" {
			return // explicit non-'static bound like `RefCell<dyn Read + '_>`
		}
	}
	// Check if cast source `&refcell` borrows a local whose held loans borrow
	// a local or non-'static parameter!
	re, ok := unparenExpr(e.X).(*syntax.RefExpr)
	if !ok || re.Raw {
		return
	}
	vi := ck.varIdx(unparenExpr(re.X))
	if vi < 0 {
		return
	}
	for _, b := range ck.flow.borrows {
		if b.ref == vi {
			ck.errorf(e.Pos, "E0521", "borrowed data escapes outside of function")
			return
		}
	}
	for _, b := range ck.flow.heldLoans {
		if b.ref == vi {
			ck.errorf(e.Pos, "E0521", "borrowed data escapes outside of function")
			return
		}
	}
}

// mpscChannelTy returns `(Sender, Receiver)` for `std::sync::mpsc::channel()`
// so `tx` and `rx` get their non-Copy types in borrow/move checking.
func (ck *checker) mpscChannelTy(ent any) *Ty {
	ne, ok := ent.(*nativeFnEntity)
	if !ok || ne.Name != "channel" {
		return nil
	}
	m := ck.in.stdModule("sync::mpsc")
	if m == nil || m.Values["channel"] != any(ne) {
		return nil
	}
	sDef, _ := m.Types["Sender"].(*TypeDef)
	rDef, _ := m.Types["Receiver"].(*TypeDef)
	if sDef == nil || rDef == nil {
		return nil
	}
	return defTy(tupleDef, defTy(sDef), defTy(rDef))
}

// checkIfLetGuardRefEscape reports E0505 when a match arm's `if let` guard
// takes a `ref` binding to a by-move pattern binding of the same arm and that
// reference is used in the arm body (`Some(mut y) if let Some(ref z) = y => { ... z ... }`):
// moving the scrutinee into `y` invalidates `z`.
func (ck *checker) checkIfLetGuardRefEscape(arm syntax.MatchArm, mark, patEnd int) {
	if arm.Guard == nil || arm.Body == nil || patEnd <= mark {
		return
	}
	var checkGuard func(e syntax.Expr)
	checkGuard = func(e syntax.Expr) {
		switch x := unparenExpr(e).(type) {
		case *syntax.BinaryExpr:
			if x.Op == "&&" {
				checkGuard(x.L)
				checkGuard(x.R)
			}
		case *syntax.LetExpr:
			si := ck.varIdx(unparenExpr(x.X))
			if si < mark || si >= patEnd {
				return
			}
			// `y` is a by-move binding of the match arm (`!ByRef`, non-Copy).
			if patBindsByRef(arm.Pat, ck.vars[si].name) || !ck.movesTy(ck.vars[si].ty) {
				return
			}
			// Check if `x.Pat` binds any `ref` variable that is mentioned in `arm.Body`!
			visitSyntax(x.Pat, func(n any) bool {
				if ip, ok := n.(*syntax.IdentPat); ok && ip.ByRef && ip.Name != "_" {
					if mentions(arm.Body, ip.Name) == mentionYes {
						ck.errorf(ip.Pos, "E0505", "cannot move out of `%s` because it is borrowed", ck.vars[si].name)
						return false
					}
				}
				return true
			})
		}
	}
	checkGuard(arm.Guard)
}

func collectPatFieldPaths(p syntax.Pat, prefix []string, out map[string][]string) {
	switch q := p.(type) {
	case *syntax.ParenPat:
		collectPatFieldPaths(q.Elem, prefix, out)
	case *syntax.IdentPat:
		if q.Name != "_" && q.Sub == nil {
			out[q.Name] = slices.Clone(prefix)
		}
		if q.Sub != nil {
			collectPatFieldPaths(q.Sub, prefix, out)
		}
	case *syntax.StructPat:
		for _, f := range q.Fields {
			collectPatFieldPaths(f.Pat, append(slices.Clone(prefix), f.Name), out)
		}
	case *syntax.TupleStructPat:
		for k, el := range q.Elems {
			collectPatFieldPaths(el, append(slices.Clone(prefix), strconv.Itoa(k)), out)
		}
	case *syntax.TuplePat:
		for k, el := range q.Elems {
			collectPatFieldPaths(el, append(slices.Clone(prefix), strconv.Itoa(k)), out)
		}
	}
}

func isWrapperCall(fn syntax.Expr) bool {
	pe, ok := unparenExpr(fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return false
	}
	last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
	if last == "" {
		return false
	}
	// Uppercase constructor (`Some`, `Ok`, `Err`, `Wrap`, `EntryIo::Pad`).
	if last[0] >= 'A' && last[0] <= 'Z' {
		return true
	}
	// Smart pointer constructors (`Box::new`, `Rc::new`, `Arc::new`, `Cell::new`, `RefCell::new`).
	if last == "new" && len(pe.Path.Segments) >= 2 {
		switch pe.Path.Segments[len(pe.Path.Segments)-2].Name {
		case "Box", "Rc", "Arc", "Cell", "RefCell", "Pin", "ManuallyDrop":
			return true
		}
	}
	return false
}

func stmtUncondDiverges(s syntax.Stmt) bool {
	es, ok := s.(*syntax.ExprStmt)
	if !ok {
		return false
	}
	switch unparenExpr(es.Expr).(type) {
	case *syntax.ReturnExpr, *syntax.BreakExpr, *syntax.ContinueExpr:
		return true
	}
	return false
}

func stmtsUncondDiverge(stmts []syntax.Stmt) bool {
	for _, s := range stmts {
		if stmtUncondDiverges(s) {
			return true
		}
	}
	return false
}

// isBorrowingIterExpr reports whether e is a borrowing iterator chain
// (`v.iter()`, `v.iter_mut()`, `m.values()`, `s.chars()`, etc., optionally
// wrapped in lazy iterator adapters).
func isBorrowingIterExpr(e syntax.Expr) bool {
	for range 8 {
		mc, ok := unparenExpr(e).(*syntax.MethodCallExpr)
		if !ok {
			return false
		}
		switch mc.Method {
		case "iter", "iter_mut", "values", "values_mut", "keys",
			"chars", "bytes", "lines", "split_whitespace", "split",
			"windows", "chunks", "chunks_mut", "drain":
			return true
		}
		if iterAdapters[mc.Method] && mc.Method != "copied" && mc.Method != "cloned" {
			e = mc.Recv
			continue
		}
		return false
	}
	return false
}

// patBindsBehindRefPat reports whether `name` is bound by value inside a
// `*syntax.RefPat` (`Some(&cached_id)`, `Some(&(a, b))`), meaning the
// reference was dereferenced and copied out rather than kept as a borrow.
func patBindsBehindRefPat(p syntax.Pat, name string) bool {
	found := false
	var walk func(q syntax.Pat, inRef bool)
	walk = func(q syntax.Pat, inRef bool) {
		if q == nil || found {
			return
		}
		switch x := q.(type) {
		case *syntax.ParenPat:
			walk(x.Elem, inRef)
		case *syntax.RefPat:
			walk(x.Elem, true)
		case *syntax.IdentPat:
			if x.Name == name && inRef && !x.ByRef {
				found = true
				return
			}
			if x.Sub != nil {
				walk(x.Sub, inRef)
			}
		case *syntax.TuplePat:
			for _, el := range x.Elems {
				walk(el, inRef)
			}
		case *syntax.TupleStructPat:
			for _, el := range x.Elems {
				walk(el, inRef)
			}
		case *syntax.StructPat:
			for _, f := range x.Fields {
				walk(f.Pat, inRef)
			}
		case *syntax.SlicePat:
			for _, el := range x.Elems {
				walk(el, inRef)
			}
		case *syntax.OrPat:
			for _, a := range x.Alts {
				walk(a, inRef)
			}
		}
	}
	walk(p, false)
	return found
}

// pathCrossesSharedRefField reports whether walking `path` from local `idx`
// dereferences through a field whose type is a Copy shared reference `&T`
// (e.g. `&self.aux.import_map[&adapter]` where `self.aux: &'a Aux`).
func (ck *checker) pathCrossesSharedRefField(idx int, path []string) bool {
	if idx < 0 || idx >= len(ck.vars) {
		return false
	}
	t := ck.vars[idx].ty
	for k, seg := range path {
		if !t.known() {
			return false
		}
		if seg == "*" {
			if t.Def == refDef || t.Def == boxDef {
				t = t.arg(0)
				continue
			}
			return false
		}
		// Auto-deref before field lookup.
		for range 4 {
			if t.known() && (t.Def == refDef || t.Def == boxDef) {
				t = t.arg(0)
				continue
			}
			break
		}
		if !t.known() || (t.Def.Kind != TDStruct && t.Def.Kind != TDUnion) {
			return false
		}
		fi, ok := t.Def.FieldIdx[seg]
		if !ok {
			return false
		}
		ft := ck.fieldTy(t.Def, &t.Def.Fields[fi], t.Args)
		if ft.known() && ft.Def == refDef && !ft.Mut && k < len(path)-1 {
			return true
		}
		t = ft
	}
	return false
}

func patTupleElemIndex(tp *syntax.TuplePat, name string) int {
	for k, el := range tp.Elems {
		if patBinds(el, name) {
			return k
		}
	}
	return -1
}

func (ck *checker) methodRetTupleBorrowsSelf(e *syntax.MethodCallExpr, arity int) []bool {
	recv := unparenExpr(e.Recv)
	t := ck.exprTys[recv]
	if t == nil {
		t, _ = ck.placeMut(recv)
	}
	t = derefBase(t)
	if !t.known() || t.Def.Mod == nil || t.Def.Mod.Crate != ck.in.g.main {
		return nil
	}
	var m *methodRef
	ck.quiet(func() { m = ck.in.staticMethodOf(t.Def, e.Method) })
	if m == nil || m.fn == nil || len(m.alts) > 0 || m.fn.Item == nil {
		return nil
	}
	sig := &m.fn.Item.Sig
	if sig.SelfParam == nil || !sig.SelfParam.Ref || sig.Ret == nil {
		return nil
	}
	tt, ok := unparenType(sig.Ret).(*syntax.TupleType)
	if !ok || len(tt.Elems) != arity {
		return nil
	}
	selfLt := sig.SelfParam.Lifetime
	out := make([]bool, arity)
	for k, el := range tt.Elems {
		out[k] = typeCapturesLifetime(el, selfLt, true)
	}
	return out
}
