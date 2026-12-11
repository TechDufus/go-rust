package mir

import (
	"strings"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// lowerJoinHandle lowers `handle.join()`: the thread's result, or the panic
// payload boxed as `Box<dyn Any + Send>` (a `&'static str` for a literal
// panic message, a `String` for a formatted one).
func (fb *fnBuilder) lowerJoinHandle(base Place, bty *Type, pos syntax.Pos) Operand {
	rawTy := &Type{Kind: TyResult, Ok: bty.Elem, Err: &Type{Kind: TyTuple, Elems: []*Type{BoolTy, StrTy}}}
	raw := fb.newTemp(rawTy)
	fb.emitAssign(raw, Rvalue{Kind: RvIntrinsic, Intrinsic: "thread_join", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: rawTy})
	rt := &Type{Kind: TyResult, Ok: bty.Elem, Err: fb.stdSrcType("Box<dyn std::any::Any + std::marker::Send>")}
	return fb.lowerTemplate(`{ match __gr_r {
		Ok(v) => Ok(v),
		Err((s, m)) => if s {
			Err(Box::new(m) as Box<dyn std::any::Any + std::marker::Send>)
		} else {
			Err(Box::new(m.to_string()) as Box<dyn std::any::Any + std::marker::Send>)
		},
	} }`, []tmplBind{{"__gr_r", Operand{Kind: OpCopy, Place: raw}}}, nil, rt, pos)
}

// lowerLockPoison lowers `is_poisoned` / `clear_poison` on a Mutex (RwLocks
// are never poisoned here).
func (fb *fnBuilder) lowerLockPoison(base Place, bty *Type, method string) Operand {
	if bty.Kind != TyMutex {
		if method == "is_poisoned" {
			return fb.boolOp(false)
		}
		return fb.unitOp()
	}
	refP := fb.refOfPlace(base, method == "clear_poison")
	if method == "is_poisoned" {
		tmp := fb.newTemp(BoolTy)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "mutex_is_poisoned", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: BoolTy})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "mutex_clear_poison", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: UnitTy})
	return fb.unitOp()
}

// shimType instantiates the prelude's __gorust_mir type name.
func (fb *fnBuilder) shimType(name string, targs []*Type) *Type {
	td := fb.l.stdTypeDef("__gorust_mir", name)
	if td == nil {
		return nil
	}
	return fb.l.instantiateTypeDef(td, targs)
}

// threadStruct builds a prelude `Thread` from its pthread id, ThreadId and name.
func (fb *fnBuilder) threadStruct(tid, uid, name Operand) Operand {
	tt := fb.shimType("Thread", nil)
	tmp := fb.newTemp(tt)
	fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: tt.Name, Elems: []Operand{tid, uid, name}, Type: tt})
	return Operand{Kind: OpCopy, Place: tmp}
}

var threadNameTy = &Type{Kind: TyOption, Elem: StrTy}

// lowerThreadCurrent lowers `thread::current()`.
func (fb *fnBuilder) lowerThreadCurrent() Operand {
	tid := fb.newTemp(U64Ty)
	fb.emitAssign(tid, Rvalue{Kind: RvIntrinsic, Intrinsic: "thread_current_id", Type: U64Ty})
	uid := fb.newTemp(U64Ty)
	fb.emitAssign(uid, Rvalue{Kind: RvIntrinsic, Intrinsic: "thread_cur_uid", Type: U64Ty})
	name := fb.newTemp(threadNameTy)
	fb.emitAssign(name, Rvalue{Kind: RvIntrinsic, Intrinsic: "thread_cur_name", Type: threadNameTy})
	return fb.threadStruct(Operand{Kind: OpCopy, Place: tid}, Operand{Kind: OpCopy, Place: uid}, Operand{Kind: OpCopy, Place: name})
}

// lowerJoinHandleThread lowers `handle.thread()`: a reference to the
// spawned thread's handle.
func (fb *fnBuilder) lowerJoinHandleThread(base Place) Operand {
	h := Operand{Kind: OpCopy, Place: base}
	tid := fb.newTemp(U64Ty)
	fb.emitAssign(tid, Rvalue{Kind: RvIntrinsic, Intrinsic: "join_handle_thread", Elems: []Operand{h}, Type: U64Ty})
	uid := fb.newTemp(U64Ty)
	fb.emitAssign(uid, Rvalue{Kind: RvIntrinsic, Intrinsic: "join_handle_uid", Elems: []Operand{h}, Type: U64Ty})
	name := fb.newTemp(threadNameTy)
	fb.emitAssign(name, Rvalue{Kind: RvIntrinsic, Intrinsic: "join_handle_name", Elems: []Operand{h}, Type: threadNameTy})
	t := fb.toPlace(fb.threadStruct(Operand{Kind: OpCopy, Place: tid}, Operand{Kind: OpCopy, Place: uid}, Operand{Kind: OpCopy, Place: name}))
	return Operand{Kind: OpCopy, Place: fb.refOfPlace(t, false)}
}

// lowerThreadHidden lowers the `std::thread::__gr_*` functions the prelude's
// native shims (Condvar, Once, Scope, Builder, Thread) are written against.
func (fb *fnBuilder) lowerThreadHidden(last string, args []syntax.Expr) (Operand, bool) {
	op := func(i int, ty *Type) Operand { return fb.coerce(fb.lowerExpr(args[i], ty), ty) }
	switch {
	case last == "__gr_unpark" && len(args) == 1:
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "thread_unpark", Elems: []Operand{op(0, U64Ty)}, Type: UnitTy})
		return fb.unitOp(), true
	case last == "__gr_set_name" && len(args) == 1:
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "thread_next_name", Elems: []Operand{op(0, StrTy)}, Type: UnitTy})
		return fb.unitOp(), true
	case last == "__gr_park_wait" && len(args) == 3:
		a := fb.lowerExpr(args[0], nil)
		e, secs := op(1, U32Ty), op(2, F64Ty)
		tmp := fb.newTemp(BoolTy)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "park_wait", Elems: []Operand{a, e, secs}, Type: BoolTy})
		return Operand{Kind: OpCopy, Place: tmp}, true
	case last == "__gr_park_wake" && len(args) == 1:
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "park_wake", Elems: []Operand{fb.lowerExpr(args[0], nil)}, Type: UnitTy})
		return fb.unitOp(), true
	case (last == "__gr_guard_unlock" || last == "__gr_guard_relock") && len(args) == 1:
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: last[len("__gr_"):], Elems: []Operand{fb.lowerExpr(args[0], nil)}, Type: UnitTy})
		return fb.unitOp(), true
	case last == "__gr_scope_new" && len(args) == 0:
		tmp := fb.newTemp(UsizeTy)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "scope_new", Type: UsizeTy})
		return Operand{Kind: OpCopy, Place: tmp}, true
	case last == "__gr_scope_register" && len(args) == 2:
		reg := op(0, UsizeTy)
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "scope_register", Elems: []Operand{reg, fb.lowerExpr(args[1], nil)}, Type: UnitTy})
		return fb.unitOp(), true
	case last == "__gr_scope_finish" && len(args) == 1:
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "scope_finish", Elems: []Operand{op(0, UsizeTy)}, Type: UnitTy})
		return fb.unitOp(), true
	}
	return Operand{}, false
}

// lowerShimFnCall calls the prelude's __gorust_mir free function name.
func (fb *fnBuilder) lowerShimFnCall(name string, args []syntax.Expr, want *Type, pos syntax.Pos) (Operand, bool) {
	m, _ := fb.l.cp.Std.Root.Types["__gorust_mir"].(*interp.Module)
	if m == nil {
		return Operand{}, false
	}
	fn, _ := m.Values[name].(*interp.FnDef)
	if fn == nil {
		return Operand{}, false
	}
	return fb.emitUserCall(fn, nil, nil, nil, args, want, pos), true
}

// lowerShimAssocCall lowers `Type::name(args)` for a std type that native
// code implements in the prelude's __gorust_mir module (`Condvar::new()`).
func (fb *fnBuilder) lowerShimAssocCall(typeName, name string, args []syntax.Expr, want *Type, pos syntax.Pos) (Operand, bool) {
	td := fb.l.stdTypeDef("__gorust_mir", typeName)
	if td == nil {
		return Operand{}, false
	}
	var targs []*Type
	if len(td.Generics) > 0 {
		elem := I32Ty
		if want != nil && want.Kind == TyStruct {
			if sd := fb.l.structMap[want.Name]; sd != nil && sd.Rust == typeName {
				for _, f := range sd.Fields {
					if f.Name == "value" && f.Type != nil && f.Type.Kind == TyUnsafeCell && f.Type.Elem != nil && f.Type.Elem.Kind == TyOption {
						elem = f.Type.Elem.Elem
					}
				}
			}
		}
		targs = []*Type{elem}
	}
	ty := fb.l.instantiateTypeDef(td, targs)
	fn, st, sub := fb.l.lookupMethodIn(ty, name, fb.mod)
	if fn == nil {
		return Operand{}, false
	}
	return fb.emitUserCall(fn, st, sub, nil, args, ty, pos), true
}

// isStdNativeType reports whether the type path p (without its last
// segment) names the std type typeName that the interpreter implements
// natively (and native code implements in __gorust_mir).
func (fb *fnBuilder) isStdNativeType(p *syntax.Path, typeName, modPath string) bool {
	tp := &syntax.Path{Global: p.Global, Segments: p.Segments[:len(p.Segments)-1]}
	td, ok := fb.l.cp.ResolveType(tp, fb.mod).(*interp.TypeDef)
	return ok && td.Kind == interp.TDNative && td.Name == typeName && td.Mod != nil && td.Mod.Crate == fb.l.cp.Std && (modPath == "" || stdModIs(td.Mod, modPath))
}

// stdModIs reports whether m is the std module named name (`sync`).
func stdModIs(m *interp.Module, name string) bool {
	return m != nil && (m.Path == name || strings.HasSuffix(m.Path, "::"+name))
}
