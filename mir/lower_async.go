package mir

import (
	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// Async bodies run as stackful coroutines: an async fn or block is a closure
// over its body handed to the prelude's `__gr_async`, whose Coroutine future
// starts the closure on a stack of its own at the first poll; `x.await` is
// `__gr_await(x)`, which polls x and, while it is pending, yields back to
// whoever polled the coroutine (interp/prelude_native.rs, codegen/c gr_co_*).

// asyncFutureType is `impl Future<Output = ret>`, the type an async fn
// returns (unit when ret is nil).
func asyncFutureType(pos syntax.Pos, ret syntax.Type) syntax.Type {
	if ret == nil {
		ret = &syntax.TupleType{Pos: pos}
	}
	out := &syntax.GenericArgs{Args: []syntax.GenericArg{{AssocName: "Output", AssocPos: pos, Type: ret}}}
	path := &syntax.Path{Pos: pos, Global: true, Segments: []syntax.PathSegment{
		{Pos: pos, Name: "std"}, {Pos: pos, Name: "future"}, {Pos: pos, Name: "Future", Args: out},
	}}
	return &syntax.ImplTraitType{Pos: pos, Bounds: []syntax.Bound{{Trait: path}}}
}

// lowerAsyncBody lowers an async body (with its declared result type ret,
// nil when inferred) to its Coroutine future: `__gr_async(|| -> ret body)`,
// capturing by move when move is set.
func (fb *fnBuilder) lowerAsyncBody(body *syntax.BlockExpr, ret syntax.Type, move bool, want *Type) Operand {
	pos := body.Pos
	cl := &syntax.ClosureExpr{ExprBase: syntax.ExprBase{Pos: pos}, Move: move, Ret: ret, Body: body}
	var clWant *Type
	if ret == nil && len(body.Stmts) > 0 {
		// The output the checker settled (`let body: Pin<&mut dyn Future<Output
		// = Result<(), Box<dyn Error>>>> = body;`, tokio::main) is the tail's.
		if es, ok := body.Stmts[len(body.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
			if t := fb.l.inferredExpr(fb.def, es.Expr, fb.tyArgs); t != nil {
				clWant = &Type{Kind: TyFnPtr, Ret: t}
			}
		}
	}
	f := fb.lowerExpr(cl, clWant)
	if fb.err != nil {
		return fb.unitOp()
	}
	op, ok := fb.callShimFnOps("__gr_async", nil, []Operand{f}, nil, pos)
	if !ok {
		fb.fail(pos, "async bodies need the prelude's __gr_async")
		return fb.unitOp()
	}
	if want != nil && want.Kind == TyDynTrait {
		return fb.coerce(op, want)
	}
	return op
}

// lowerAsyncBlock lowers `async { .. }` / `async move { .. }`.
func (fb *fnBuilder) lowerAsyncBlock(x *syntax.BlockExpr, want *Type) Operand {
	body := *x
	body.Async = false
	body.Move = false
	return fb.lowerAsyncBody(&body, nil, x.Move, want)
}

// lowerAwait lowers `x.await` to `__gr_await(x)`; its result type is the
// one wanted, else the checker's.
func (fb *fnBuilder) lowerAwait(x *syntax.AwaitExpr, want *Type) Operand {
	if want == nil || isDefaultGenericTy(want) {
		if t := fb.l.inferredExpr(fb.def, x, fb.tyArgs); t != nil {
			want = t
		}
	}
	op, ok := fb.callShimFn("__gr_await", []syntax.Expr{x.X}, want, x.Pos)
	if !ok {
		fb.fail(x.Pos, "`.await` needs the prelude's __gr_await")
		return fb.unitOp()
	}
	return op
}

// lowerPinMethod lowers the methods of std's `Pin<P>`, which MIR represents
// as P itself: `as_mut` / `get_mut` / `get_unchecked_mut` borrow the pointee
// mutably, `as_ref` / `get_ref` / `into_ref` shared, and `set(v)` replaces
// it (dropping the old value). `Box<T>::as_mut()` / `as_ref()` (AsMut /
// AsRef) are the same borrow. Shared names apply only when the pointee has
// no method of that name (`opt_ref.as_mut()` stays Option's).
func (fb *fnBuilder) lowerPinMethod(e *syntax.MethodCallExpr) (Operand, bool) {
	mut := false
	switch e.Method {
	case "as_mut", "get_mut", "get_unchecked_mut", "set":
		mut = true
	case "as_ref", "get_ref", "into_ref":
	default:
		return Operand{}, false
	}
	if (e.Method == "set") != (len(e.Args) == 1) || len(e.Args) > 1 {
		return Operand{}, false
	}
	// A Pin projection receiver (`p.as_mut().get_mut()`): the projection is
	// already the pointer, a reference into the pointee.
	if mc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && len(mc.Args) == 0 && (mc.Method == "as_mut" || mc.Method == "as_ref" || mc.Method == "into_ref") && fb.recvIsPin(mc.Recv) {
		v := fb.lowerExpr(e.Recv, nil)
		if vt := v.Type(); vt != nil && vt.Kind == TyRef && vt.Elem != nil {
			dp := fb.derefPlace(fb.toPlace(v))
			if e.Method == "set" {
				nv := fb.coerce(fb.lowerExpr(e.Args[0], dp.Type), dp.Type)
				fb.markMoved(nv)
				fb.emitDropPlace(dp)
				fb.emitAssign(dp, Rvalue{Kind: RvUse, Left: nv, Type: dp.Type})
				return fb.unitOp(), true
			}
			return Operand{Kind: OpCopy, Place: fb.refOfPlace(dp, mut)}, true
		}
		return v, true
	}
	// Otherwise only a place receiver: deciding needs its type before lowering it.
	switch unwrapParens(e.Recv).(type) {
	case *syntax.PathExpr, *syntax.FieldExpr:
	default:
		return Operand{}, false
	}
	rt := fb.syntacticExprType(e.Recv)
	if rt == nil {
		return Operand{}, false
	}
	// `Pin<&mut dyn Future<..>>`: MIR's borrowed trait object is the fat
	// pointer itself, so Pin's projections are that pointer.
	if rt.Kind == TyDynTrait && !rt.DynOwned && e.Method != "set" && fb.recvIsPin(e.Recv) {
		p := fb.lowerPlace(e.Recv)
		tmp := fb.newTemp(rt)
		fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: p}, Type: rt})
		return Operand{Kind: OpCopy, Place: tmp}, true
	}
	// A reference to the Pin (`&mut Pin<&mut T>`): P is behind it.
	peel := 0
	for rt.Kind == TyRef && rt.Elem != nil && (rt.Elem.Kind == TyRef || rt.Elem.Kind == TyBox) {
		rt = rt.Elem
		peel++
	}
	if (rt.Kind != TyRef && rt.Kind != TyBox) || rt.Elem == nil {
		return Operand{}, false
	}
	pointee := rt.Elem
	unique := e.Method == "get_unchecked_mut" || e.Method == "into_ref"
	boxConv := rt.Kind == TyBox && (e.Method == "as_mut" || e.Method == "as_ref")
	// A receiver the checker typed `Pin<P>` (`p.as_mut()` on Pin<&mut
	// Option<T>>): Pin's inherent methods come before the pointee's.
	if !unique && !boxConv && fb.recvIsPin(e.Recv) {
		unique = true
	}
	if !unique && !boxConv {
		switch pointee.Kind {
		case TyStruct, TyEnum:
			if fn, _, _ := fb.l.lookupMethodIn(pointee, e.Method, fb.mod); fn != nil {
				return Operand{}, false
			}
		case TyDynTrait:
			if def := fb.l.dynMap[pointee.Name]; def != nil {
				for _, m := range def.Methods {
					if m.Name == e.Method {
						return Operand{}, false
					}
				}
			}
		case TyOption, TyResult:
			// Neither has a `set`: `slot.set(v)` on `Pin<&mut Option<T>>`
			// (tokio's Sleep) is Pin's. Their own as_mut / as_ref stay theirs.
			if e.Method != "set" {
				return Operand{}, false
			}
		default:
			return Operand{}, false
		}
	}
	p := fb.lowerPlace(e.Recv)
	for ; peel > 0; peel-- {
		p = fb.derefPlace(p)
	}
	dp := fb.derefPlace(p)
	if e.Method == "set" {
		v := fb.coerce(fb.lowerExpr(e.Args[0], dp.Type), dp.Type)
		fb.markMoved(v)
		fb.emitDropPlace(dp)
		fb.emitAssign(dp, Rvalue{Kind: RvUse, Left: v, Type: dp.Type})
		return fb.unitOp(), true
	}
	if dp.Type != nil && dp.Type.Kind == TyDynTrait {
		// A boxed trait object (`Pin<Box<dyn Future>>`): the fat pointer,
		// borrowed.
		bt := *dp.Type
		bt.DynOwned = false
		tmp := fb.newTemp(&bt)
		fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: dp}, Type: &bt})
		return Operand{Kind: OpCopy, Place: tmp}, true
	}
	return Operand{Kind: OpCopy, Place: fb.refOfPlace(dp, mut)}, true
}

// recvIsPin reports whether the checker typed e as std's Pin<P> (or a
// reference to one).
func (fb *fnBuilder) recvIsPin(e syntax.Expr) bool {
	t := fb.l.bodyTypesOf(fb.def).exprs[unwrapParens(e)]
	for i := 0; i < 4 && t != nil && t.Def != nil && interp.TyShape(t) == "ref" && len(t.Args) == 1; i++ {
		t = t.Args[0]
	}
	return t != nil && t.Def != nil && t.Def.Name == "Pin" && t.Def.Mod != nil && fb.l.cp.Std != nil && t.Def.Mod.Crate == fb.l.cp.Std
}
