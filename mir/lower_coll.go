package mir

import (
	"fmt"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// Std collection and slice methods MIR lowers through Rust templates
// (lower_template.go) instead of dedicated intrinsics.

// arraySliceMethods are slice methods a `[T; N]` value takes through its
// slice view (`arr.sort()`, `out.copy_from_slice(x)`).
var arraySliceMethods = map[string]bool{
	"sort": true, "sort_unstable": true, "sort_by": true, "sort_by_key": true,
	"sort_unstable_by": true, "sort_unstable_by_key": true, "sort_by_cached_key": true,
	"copy_from_slice": true, "clone_from_slice": true, "is_sorted": true,
	"is_sorted_by": true, "is_sorted_by_key": true, "concat": true,
	"max_by_key": true, "min_by_key": true, "max_by": true, "min_by": true,
}

func (fb *fnBuilder) lowerCollMethod(base Place, bty *Type, e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	if bty.Kind == TyArray && arraySliceMethods[e.Method] {
		sl := fb.placeAsSlice(base, stdMethodNeedsMut(e.Method))
		return fb.redispatchOn(sl, e, want), true
	}
	switch bty.Kind {
	case TyHashMap, TyHashSet:
		return fb.lowerMapSetMethod(base, bty, e, want)
	case TyVec, TySlice:
		if bty.Kind == TyVec && bty.Heap {
			if op, ok := fb.lowerHeapMethod(base, bty, e, want); ok {
				return op, true
			}
		}
		if bty.Kind == TyVec && (bty.Deque || bty.Heap) && e.Method != "concat" {
			break
		}
		if op, ok := fb.lowerSeqMethod(base, bty, e, want); ok {
			return op, true
		}
	}
	return Operand{}, false
}

// redispatchOn lowers e's method on the operand recv instead of e's receiver.
func (fb *fnBuilder) redispatchOn(recv Operand, e *syntax.MethodCallExpr, want *Type) Operand {
	p := fb.toPlace(recv)
	name := fmt.Sprintf("__gr_recv_%d", p.Local)
	fb.pushScope()
	fb.bindName(name, p.Local)
	res := fb.lowerMethodCall(&syntax.MethodCallExpr{
		ExprBase: syntax.ExprBase{Pos: e.Pos},
		Recv:     &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: name}}}},
		Method:   e.Method,
		Turbo:    e.Turbo,
		Args:     e.Args,
	}, want)
	fb.popScope()
	return res
}

// seqView binds the elements of a Vec or slice place for a template: a slice
// is read through itself, a Vec through `&mut` (consuming methods pull their
// result out with swap_remove).
func (fb *fnBuilder) seqView(base Place, bty *Type) Operand {
	if bty.Kind == TySlice {
		return Operand{Kind: OpCopy, Place: base}
	}
	return Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}
}

func (fb *fnBuilder) lowerSeqMethod(base Place, bty *Type, e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	elem := bty.Elem
	isSlice := bty.Kind == TySlice
	closure := func() map[string]syntax.Expr { return map[string]syntax.Expr{"__f": e.Args[0]} }
	switch e.Method {
	case "max_by_key", "min_by_key", "max_by", "min_by":
		if len(e.Args) != 1 {
			return Operand{}, false
		}
		// Iterator::max_by_key keeps the last maximum, min_by_key the first
		// minimum; the closures see `&Item` (`&&T` over a slice).
		isMax := e.Method[:3] == "max"
		byKey := len(e.Method) > 6 && e.Method[len(e.Method)-4:] == "_key"
		item := elem
		ref := "&"
		res := "__v.swap_remove(__bi)"
		if isSlice {
			item = &Type{Kind: TyRef, Elem: elem, Mut: bty.Mut}
			ref = "&&"
			res = "&__v[__bi]"
		}
		var src string
		if byKey {
			take := "__k < __bk"
			if isMax {
				take = "__k >= __bk"
			}
			src = fmt.Sprintf(`{ let __f = ();
if __v.len() == 0 { None } else {
let mut __bi = 0usize; let mut __bk = __f(%[1]s__v[0]); let mut __i = 1usize; let __n = __v.len();
while __i < __n { let __k = __f(%[1]s__v[__i]); if %[2]s { __bi = __i; __bk = __k; } __i += 1; }
Some(%[3]s) } }`, ref, take, res)
		} else {
			// compare(&best, &new) == Greater keeps best (max) / takes new (min).
			arm := "::core::cmp::Ordering::Greater => {}, _ => { __bi = __i; }"
			if !isMax {
				arm = "::core::cmp::Ordering::Greater => { __bi = __i; }, _ => {}"
			}
			src = fmt.Sprintf(`{ let __f = ();
if __v.len() == 0 { None } else {
let mut __bi = 0usize; let mut __i = 1usize; let __n = __v.len();
while __i < __n { match __f(%[1]s__v[__bi], %[1]s__v[__i]) { %[2]s } __i += 1; }
Some(%[3]s) } }`, ref, arm, res)
		}
		ot := &Type{Kind: TyOption, Elem: item}
		return fb.lowerTemplate(src, []tmplBind{{"__v", fb.seqView(base, bty)}}, closure(), ot, e.Pos), true
	case "partition":
		if len(e.Args) != 1 {
			return Operand{}, false
		}
		// Items are `&T` over a slice, owned over a Vec (drained front to
		// back); the predicate sees `&Item`.
		item := elem
		take := "while let Some(__x) = __v.pop() {"
		pre := "__v.reverse();"
		if isSlice {
			item = &Type{Kind: TyRef, Elem: elem, Mut: bty.Mut}
			take = "let __n = __v.len(); let mut __i = 0usize; while __i < __n { let __x = &__v[__i]; __i += 1;"
			pre = ""
		}
		src := fmt.Sprintf(`{ let __f = (); let mut __a = Vec::new(); let mut __b = Vec::new(); %s
%s if __f(&__x) { __a.push(__x); } else { __b.push(__x); } }
(__a, __b) }`, pre, take)
		vt := &Type{Kind: TyVec, Elem: item}
		tt := &Type{Kind: TyTuple, Elems: []*Type{vt, vt}}
		return fb.lowerTemplate(src, []tmplBind{{"__v", fb.seqView(base, bty)}}, closure(), tt, e.Pos), true
	case "unzip":
		// Owned pairs (a materialized iterator chain) split into two Vecs.
		if len(e.Args) != 0 || isSlice || elem == nil || elem.Kind != TyTuple || len(elem.Elems) != 2 {
			return Operand{}, false
		}
		if want != nil {
			if want.Kind != TyTuple || len(want.Elems) != 2 {
				return Operand{}, false
			}
			for _, w := range want.Elems {
				if w != nil && w.Kind != TyVec {
					return Operand{}, false
				}
			}
		}
		src := `{ let mut __a = Vec::new(); let mut __b = Vec::new(); __v.reverse();
while let Some(__x) = __v.pop() { __a.push(__x.0); __b.push(__x.1); }
(__a, __b) }`
		tt := &Type{Kind: TyTuple, Elems: []*Type{{Kind: TyVec, Elem: elem.Elems[0]}, {Kind: TyVec, Elem: elem.Elems[1]}}}
		return fb.lowerTemplate(src, []tmplBind{{"__v", fb.seqView(base, bty)}}, nil, tt, e.Pos), true
	case "scan":
		if len(e.Args) != 2 {
			return Operand{}, false
		}
		// Items are fed through the state until the closure returns None.
		pre, loop := seqEach(isSlice, `match __f(&mut __st, __x) { Some(__y) => { __o.push(__y); } None => { break; } }`)
		src := fmt.Sprintf(`{ let mut __st = (); let __f = (); let mut __o = Vec::new(); %s
%s
__o }`, pre, loop)
		return fb.lowerTemplate(src, []tmplBind{{"__v", fb.seqView(base, bty)}}, map[string]syntax.Expr{"__st": e.Args[0], "__f": e.Args[1]}, nil, e.Pos), true
	case "is_sorted":
		if len(e.Args) != 0 {
			return Operand{}, false
		}
		src := `{ let mut __i = 1usize; let __n = __v.len(); let mut __ok = true;
while __i < __n { if !(__v[__i - 1] <= __v[__i]) { __ok = false; break; } __i += 1; }
__ok }`
		return fb.lowerTemplate(src, []tmplBind{{"__v", fb.refView(base, bty)}}, nil, BoolTy, e.Pos), true
	case "is_sorted_by":
		if len(e.Args) != 1 {
			return Operand{}, false
		}
		src := `{ let __f = (); let mut __i = 1usize; let __n = __v.len(); let mut __ok = true;
while __i < __n { if !__f(&__v[__i - 1], &__v[__i]) { __ok = false; break; } __i += 1; }
__ok }`
		return fb.lowerTemplate(src, []tmplBind{{"__v", fb.refView(base, bty)}}, closure(), BoolTy, e.Pos), true
	case "is_sorted_by_key":
		if len(e.Args) != 1 {
			return Operand{}, false
		}
		src := `{ let __f = (); let __n = __v.len(); let mut __ok = true;
if __n > 1 { let mut __pk = __f(&__v[0]); let mut __i = 1usize;
while __i < __n { let __k = __f(&__v[__i]); if !(__pk <= __k) { __ok = false; break; } __pk = __k; __i += 1; } }
__ok }`
		return fb.lowerTemplate(src, []tmplBind{{"__v", fb.refView(base, bty)}}, closure(), BoolTy, e.Pos), true
	case "concat":
		if len(e.Args) != 0 {
			return Operand{}, false
		}
		inner := elem
		for inner != nil && inner.Kind == TyRef {
			inner = inner.Elem
		}
		if inner == nil {
			return Operand{}, false
		}
		switch inner.Kind {
		case TyString, TyStr:
			src := `{ let mut __s = String::new(); let mut __i = 0usize; let __n = __v.len();
while __i < __n { __s.push_str(&__v[__i]); __i += 1; }
__s }`
			return fb.lowerTemplate(src, []tmplBind{{"__v", fb.refView(base, bty)}}, nil, StringTy, e.Pos), true
		case TyVec, TySlice, TyArray:
			src := `{ let mut __o = Vec::new(); let mut __i = 0usize; let __n = __v.len();
while __i < __n { __o.extend_from_slice(&__v[__i]); __i += 1; }
__o }`
			return fb.lowerTemplate(src, []tmplBind{{"__v", fb.refView(base, bty)}}, nil, &Type{Kind: TyVec, Elem: inner.Elem}, e.Pos), true
		}
	}
	return Operand{}, false
}

// refView binds a Vec place as `&Vec` (a slice as itself) for a read-only
// template.
func (fb *fnBuilder) refView(base Place, bty *Type) Operand {
	if bty.Kind == TySlice {
		return Operand{Kind: OpCopy, Place: base}
	}
	return Operand{Kind: OpCopy, Place: fb.refOfPlace(base, false)}
}

// seqEach returns the template text that visits each item of the bound
// sequence `__v` as `__x` (a reference over a slice, the owned item over a
// Vec, front to back) running body, and any setup that must precede it.
func seqEach(isSlice bool, body string) (pre, loop string) {
	if isSlice {
		return "", "let __n = __v.len(); let mut __i = 0usize; while __i < __n { let __x = &__v[__i]; __i += 1; " + body + " }"
	}
	return "__v.reverse();", "while let Some(__x) = __v.pop() { " + body + " }"
}

// lowerCycleTake lowers `src.cycle().take(n)`: MIR iterators are
// materialized, so the infinite cycle is only expressible bounded by its take.
func (fb *fnBuilder) lowerCycleTake(e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	if e.Method != "take" || len(e.Args) != 1 {
		return Operand{}, false
	}
	cyc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr)
	if !ok || cyc.Method != "cycle" || len(cyc.Args) != 0 {
		return Operand{}, false
	}
	srcP := fb.toPlace(fb.lowerExpr(cyc.Recv, nil))
	for srcP.Type != nil && srcP.Type.Kind == TyRef {
		srcP = fb.derefPlace(srcP)
	}
	st := srcP.Type
	if st == nil || (st.Kind != TyVec && st.Kind != TySlice && st.Kind != TyArray) {
		return Operand{}, false
	}
	n := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
	item, pick := st.Elem, "__v[__i % __m].clone()"
	vop := Operand{Kind: OpCopy, Place: fb.refOfPlace(srcP, false)}
	if st.Kind == TySlice {
		item, pick = &Type{Kind: TyRef, Elem: st.Elem, Mut: st.Mut}, "&__v[__i % __m]"
		vop = Operand{Kind: OpCopy, Place: srcP}
	}
	src := fmt.Sprintf(`{ let mut __o = Vec::new(); let __m = __v.len(); let mut __i = 0usize;
if __m > 0 { while __i < __n { __o.push(%s); __i += 1; } }
__o }`, pick)
	return fb.lowerTemplate(src, []tmplBind{{"__v", vop}, {"__n", n}}, nil, &Type{Kind: TyVec, Elem: item}, e.Pos), true
}

func isCycleCall(e syntax.Expr) bool {
	mc, ok := unwrapParens(e).(*syntax.MethodCallExpr)
	return ok && mc.Method == "cycle" && len(mc.Args) == 0
}

func hasStageKind(stages []iterStage, kind string) bool {
	for _, s := range stages {
		if s.kind == kind {
			return true
		}
	}
	return false
}

// lowerCharFromDigit lowers `char::from_digit(d, radix)`.
func (fb *fnBuilder) lowerCharFromDigit(args []syntax.Expr, pos syntax.Pos) Operand {
	d := fb.coerce(fb.lowerExpr(args[0], U32Ty), U32Ty)
	r := fb.coerce(fb.lowerExpr(args[1], U32Ty), U32Ty)
	src := `{ if __r > 36 { panic!("from_digit: radix is too high (maximum 36)"); }
if __d < __r { let __b = if __d < 10 { b'0' + __d as u8 } else { b'a' + (__d - 10) as u8 }; Some(__b as char) } else { None } }`
	return fb.lowerTemplate(src, []tmplBind{{"__d", d}, {"__r", r}}, nil, &Type{Kind: TyOption, Elem: CharTy}, pos)
}

// BinaryHeap<T> is a Vec<T> (flagged Heap) kept in std's max-heap order. The
// heap algorithms are the standard library's, written in Rust in the prelude's
// __gorust_mir module (heap_*); these helpers call them.

func (fb *fnBuilder) heapShimMod() *interp.Module {
	m, _ := fb.l.cp.Std.Root.Types["__gorust_mir"].(*interp.Module)
	return m
}

// heapVecRef is `&mut` to the heap place h typed as a plain `&mut Vec<elem>`.
func (fb *fnBuilder) heapVecRef(h Place, elem *Type) Operand {
	rt := &Type{Kind: TyRef, Elem: &Type{Kind: TyVec, Elem: elem}, Mut: true}
	tmp := fb.newTemp(rt)
	fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: fb.refOfPlace(h, true)}, Type: rt})
	return Operand{Kind: OpCopy, Place: tmp}
}

// heapCall calls the shim fn name on the heap place h with extra arguments.
func (fb *fnBuilder) heapCall(name string, h Place, elem *Type, extra []Operand, want *Type, pos syntax.Pos) Operand {
	m := fb.heapShimMod()
	var fn *interp.FnDef
	if m != nil {
		fn, _ = m.Values[name].(*interp.FnDef)
	}
	if fn == nil {
		fb.fail(pos, "BinaryHeap support function `%s` is missing", name)
		return fb.unitOp()
	}
	args := append([]Operand{fb.heapVecRef(h, elem)}, extra...)
	return fb.emitUserCallOps(fn, nil, map[string]*Type{"T": elem}, nil, args, want, pos)
}

// heapRebuild restores the heap order of the Vec-layout value op (std's
// `rebuild`: sift down from the last parent) and returns it.
func (fb *fnBuilder) heapRebuild(op Operand) Operand {
	t := op.Type()
	if t == nil || t.Kind != TyVec {
		return op
	}
	fb.heapCall("heap_rebuild", fb.toPlace(op), t.Elem, nil, UnitTy, syntax.Pos{})
	return op
}

func (fb *fnBuilder) lowerHeapMethod(base Place, bty *Type, e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	elem := bty.Elem
	lenOf := func() Place {
		l := fb.newTemp(UsizeTy)
		fb.emitAssign(l, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
		return l
	}
	asVec := func(method string, args []syntax.Expr) Operand {
		ne := *e
		ne.Method, ne.Args = method, args
		return fb.lowerStdMethod(fb.toPlace(fb.heapVecRef(base, elem)), &ne, want)
	}
	switch e.Method {
	case "push":
		if len(e.Args) != 1 {
			return Operand{}, false
		}
		var hint *Type
		if !isDefaultGenericTy(bty) {
			hint = elem
		}
		v := fb.lowerExpr(e.Args[0], hint)
		if len(base.Projs) == 0 && isDefaultGenericTy(bty) && v.Type() != nil && v.Type() != I32Ty {
			nt := *bty
			nt.Elem = v.Type()
			bty, elem = &nt, nt.Elem
			base.Type = bty
			fb.refineLocalType(base.Local, bty)
		}
		item := fb.coerce(v, elem)
		fb.heapCall("heap_push", base, elem, []Operand{item}, UnitTy, e.Pos)
		return fb.unitOp(), true
	case "pop":
		if len(e.Args) != 0 {
			return Operand{}, false
		}
		return fb.heapCall("heap_pop", base, elem, nil, &Type{Kind: TyOption, Elem: elem}, e.Pos), true
	case "peek":
		if len(e.Args) != 0 {
			return Operand{}, false
		}
		return asVec("first", nil), true
	case "into_vec", "into_sorted_vec":
		if len(e.Args) != 0 {
			return Operand{}, false
		}
		if e.Method == "into_sorted_vec" {
			fb.heapCall("heap_into_sorted", base, elem, nil, UnitTy, e.Pos)
		}
		return fb.retypeVecKind(Operand{Kind: OpCopy, Place: base}, false, false), true
	case "extend":
		if len(e.Args) != 1 {
			return Operand{}, false
		}
		start := lenOf()
		asVec("extend", e.Args)
		fb.heapCall("heap_rebuild_tail", base, elem, []Operand{{Kind: OpCopy, Place: start}}, UnitTy, e.Pos)
		return fb.unitOp(), true
	case "append":
		if len(e.Args) != 1 {
			return Operand{}, false
		}
		other := fb.lowerExpr(e.Args[0], nil)
		ot := other.Type()
		if ot == nil || ot.Kind != TyRef || ot.Elem == nil || ot.Elem.Kind != TyVec {
			return Operand{}, false
		}
		rt := &Type{Kind: TyRef, Elem: &Type{Kind: TyVec, Elem: elem}, Mut: true}
		ov := fb.newTemp(rt)
		fb.emitAssign(ov, Rvalue{Kind: RvUse, Left: other, Type: rt})
		fb.heapCall("heap_append", base, elem, []Operand{{Kind: OpCopy, Place: ov}}, UnitTy, e.Pos)
		return fb.unitOp(), true
	case "retain":
		if len(e.Args) != 1 {
			return Operand{}, false
		}
		// Compact the kept items in order; rebuild from the first removed index.
		src := `{ let __f = (); let __n = __h.len(); let mut __from = __n; let mut __i = 0usize; let mut __j = 0usize;
while __i < __n { if __f(&__h[__i]) { if __i != __j { __h.swap(__i, __j); } __j += 1; } else if __i < __from { __from = __i; } __i += 1; }
__h.truncate(__j);
__from }`
		from := fb.lowerTemplate(src, []tmplBind{{"__h", fb.heapVecRef(base, elem)}}, map[string]syntax.Expr{"__f": e.Args[0]}, UsizeTy, e.Pos)
		fb.heapCall("heap_rebuild_tail", base, elem, []Operand{from}, UnitTy, e.Pos)
		return fb.unitOp(), true
	case "drain":
		if len(e.Args) != 0 {
			return Operand{}, false
		}
		return asVec("drain", []syntax.Expr{&syntax.RangeExpr{}}), true
	case "peek_mut":
		if len(e.Args) != 0 {
			return Operand{}, false
		}
		m := fb.heapShimMod()
		var td *interp.TypeDef
		if m != nil {
			td, _ = m.Types["PeekMut"].(*interp.TypeDef)
		}
		if td == nil {
			return Operand{}, false
		}
		ct := fb.l.instantiateTypeDef(td, []*Type{elem})
		ot := &Type{Kind: TyOption, Elem: ct}
		res := fb.newTemp(ot)
		nonEmpty := fb.newTemp(BoolTy)
		fb.emitAssign(nonEmpty, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: lenOf()}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
		someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: nonEmpty}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
		fb.cur = someBB
		guard := fb.newTemp(ct)
		fb.emitAssign(guard, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: ct.Name, Elems: []Operand{fb.heapVecRef(base, elem), fb.boolOp(false)}, Type: ct})
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: guard}}, Type: ot})
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = noneBB
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = joinBB
		return Operand{Kind: OpCopy, Place: res}, true
	}
	return Operand{}, false
}
