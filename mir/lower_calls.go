package mir

import (
	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

func (fb *fnBuilder) lowerCall(e *syntax.CallExpr, want *Type) Operand {
	pe, ok := unwrapParens(e.Fn).(*syntax.PathExpr)
	if !ok {
		// Indirect call through expression / fn pointer
		callee := fb.lowerExpr(e.Fn, nil)
		return fb.lowerIndirectCall(callee, e.Args, want, e.Pos)
	}
	p := pe.Path
	if len(p.Segments) == 1 && p.QSelf == nil {
		name := p.Segments[0].Name
		// Local closure variable call
		if id, found := fb.lookupLocal(name); found {
			if cl, isCl := fb.closures[id]; isCl {
				return fb.lowerInlineClosure(cl, e.Args, want)
			}
			callee := Operand{Kind: OpCopy, Place: Place{Local: id, Type: fb.fn.Locals[id].Type}}
			return fb.lowerIndirectCall(callee, e.Args, want, e.Pos)
		}
		// Prelude constructors: Some(x), Ok(x), Err(e), stdout()
		if name == "stdout" && len(e.Args) == 0 {
			return fb.unitOp()
		}
		if name == "Some" && len(e.Args) == 1 {
			var ew *Type
			if want != nil && want.Kind == TyOption {
				ew = want.Elem
			}
			v := fb.lowerExpr(e.Args[0], ew)
			if ew != nil {
				v = fb.coerce(v, ew)
			}
			ot := &Type{Kind: TyOption, Elem: v.Type()}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{v}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if name == "Ok" && len(e.Args) == 1 {
			var okW, errW *Type
			if want != nil && want.Kind == TyResult {
				okW, errW = want.Ok, want.Err
			}
			v := fb.lowerExpr(e.Args[0], okW)
			if okW != nil {
				v = fb.coerce(v, okW)
			}
			if errW == nil {
				errW = StringTy
			}
			rt := &Type{Kind: TyResult, Ok: v.Type(), Err: errW}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{v}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if name == "Err" && len(e.Args) == 1 {
			var okW, errW *Type
			if want != nil && want.Kind == TyResult {
				okW, errW = want.Ok, want.Err
			}
			v := fb.lowerExpr(e.Args[0], errW)
			if errW != nil {
				v = fb.coerce(v, errW)
			}
			if okW == nil {
				okW = UnitTy
			}
			rt := &Type{Kind: TyResult, Ok: okW, Err: v.Type()}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{v}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
	}

	// Well-known std associated & free functions.
	if op, handled := fb.tryLowerStdCall(p, e.Args, want, e.Pos); handled {
		return op
	}

	// Associated function on user/prim type: `Type::fn_name(args...)`
	if len(p.Segments) >= 2 {
		last := p.Segments[len(p.Segments)-1]
		typePath := &syntax.Path{Segments: p.Segments[:len(p.Segments)-1]}
		// If the type is a generic struct/enum without explicit type args (e.g. `Pair::new(10i32, 32i32)`),
		// infer its generic args from the call arguments before instantiating!
		var t *Type
		if ent := fb.l.cp.ResolveType(typePath, fb.mod); ent != nil {
			if td, ok := ent.(*interp.TypeDef); ok && len(td.Generics) > 0 && typePath.Segments[len(typePath.Segments)-1].Args == nil {
				for _, im := range td.Impls {
					if fn, ok2 := im.Fns[last.Name]; ok2 && fn.Item != nil {
						inferred := map[string]*Type{}
						gset := map[string]bool{}
						for _, gp := range td.Generics {
							gset[gp] = true
						}
						var preArgs []Operand
						for i, ae := range e.Args {
							op := fb.lowerExpr(ae, nil)
							preArgs = append(preArgs, op)
							if i < len(fn.Item.Sig.Params) {
								if pt, ok3 := fn.Item.Sig.Params[i].Type.(*syntax.PathType); ok3 && len(pt.Path.Segments) == 1 && gset[pt.Path.Segments[0].Name] {
									inferred[pt.Path.Segments[0].Name] = op.Type()
								}
							}
						}
						var gargs []*Type
						for _, gp := range td.Generics {
							gargs = append(gargs, inferred[gp])
						}
						st := fb.l.instantiateTypeDef(td, gargs)
						mangled, err := fb.l.enqueueFn(fn, st, inferred)
						if err != nil {
							fb.fail(e.Pos, "%v", err)
							return fb.unitOp()
						}
						mfn := fb.l.fnMap[mangled]
						for i := range preArgs {
							if i < len(mfn.Params) {
								preArgs[i] = fb.coerce(preArgs[i], mfn.Locals[mfn.Params[i]].Type)
							}
						}
						nextBB := fb.newBlock()
						var dest *Place
						if mfn.RetType != nil && mfn.RetType.Kind != TyUnit && mfn.RetType.Kind != TyNever {
							tmp := fb.newTemp(mfn.RetType)
							dest = &tmp
						}
						fb.terminate(Terminator{Kind: TermCall, Callee: mangled, Args: preArgs, Dest: dest, Next: nextBB})
						fb.cur = nextBB
						if dest != nil {
							return Operand{Kind: OpCopy, Place: *dest}
						}
						return fb.unitOp()
					}
				}
			}
		}
		if t == nil {
			t = fb.l.resolvePathType(typePath, fb.mod, fb.selfTy, fb.tyArgs)
		}
		if fn, st, sub := fb.l.lookupMethod(t, last.Name); fn != nil {
			sub = fb.collectTurboArgs(fn, last.Args, sub)
			return fb.emitUserCall(fn, st, sub, nil, e.Args, want, e.Pos)
		}
		// Check `T::method(...)` where `T` is a generic type param in `fb.tyArgs`
		if len(p.Segments) == 2 {
			if subTy, ok := fb.tyArgs[p.Segments[0].Name]; ok && subTy != nil {
				if fn, st, sub := fb.l.lookupMethod(subTy, last.Name); fn != nil {
					sub = fb.collectTurboArgs(fn, last.Args, sub)
					return fb.emitUserCall(fn, st, sub, nil, e.Args, want, e.Pos)
				}
			}
		}
	}

	// Resolve direct function, extern "C" fn, tuple struct, or tuple enum variant.
	ent := fb.l.cp.ResolveValue(p, fb.mod)
	switch d := ent.(type) {
	case *interp.FnDef:
		if d.Foreign {
			ex := fb.l.ensureExtern(d)
			args := make([]Operand, len(e.Args))
			for i, a := range e.Args {
				var pw *Type
				if i < len(ex.Params) {
					pw = ex.Params[i]
				}
				args[i] = fb.coerce(fb.lowerExpr(a, pw), pw)
			}
			nextBB := fb.newBlock()
			var dest *Place
			if ex.Ret != nil && ex.Ret.Kind != TyUnit && ex.Ret.Kind != TyNever {
				tmp := fb.newTemp(ex.Ret)
				dest = &tmp
			}
			fb.terminate(Terminator{
				Kind:     TermCall,
				Callee:   ex.Name,
				IsExtern: true,
				Args:     args,
				Dest:     dest,
				Next:     nextBB,
			})
			fb.cur = nextBB
			if dest != nil {
				return Operand{Kind: OpCopy, Place: *dest}
			}
			return fb.unitOp()
		}
		last := p.Segments[len(p.Segments)-1]
		sub := fb.collectTurboArgs(d, last.Args, nil)
		// Infer generic type parameters from argument types if not specified via turbofish.
		if d.Item != nil && len(d.Item.Sig.Generics.Params) > 0 && len(sub) == 0 {
			sub = fb.inferCallGenerics(d, e.Args, want)
		}
		return fb.emitUserCall(d, nil, sub, nil, e.Args, want, e.Pos)

	case *interp.VariantDef:
		var gargs []*Type
		if want != nil && want.Kind == TyEnum {
			if sub, ok2 := fb.l.enumSubs[want.Name]; ok2 {
				for _, gp := range d.Def.Generics {
					gargs = append(gargs, sub[gp])
				}
			}
		}
		ety := fb.l.instantiateTypeDef(d.Def, gargs)
		en := fb.l.enumMap[ety.Name]
		ev := en.Variants[d.Idx]
		elems := make([]Operand, len(e.Args))
		for i, a := range e.Args {
			var fw *Type
			if i < len(ev.Fields) {
				fw = ev.Fields[i].Type
			}
			elems[i] = fb.coerce(fb.lowerExpr(a, fw), fw)
		}
		tmp := fb.newTemp(ety)
		fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: ety.Name, VariantIdx: d.Idx, Elems: elems, Type: ety})
		return Operand{Kind: OpCopy, Place: tmp}

	case *interp.TypeDef:
		// Tuple struct constructor `Foo(a, b)`
		sty := fb.l.instantiateTypeDef(d, nil)
		st := fb.l.structMap[sty.Name]
		elems := make([]Operand, len(e.Args))
		for i, a := range e.Args {
			var fw *Type
			if st != nil && i < len(st.Fields) {
				fw = st.Fields[i].Type
			}
			elems[i] = fb.coerce(fb.lowerExpr(a, fw), fw)
		}
		tmp := fb.newTemp(sty)
		fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: sty.Name, Elems: elems, Type: sty})
		return Operand{Kind: OpCopy, Place: tmp}
	}

	fb.fail(e.Pos, "unsupported call `%s` in MIR", pathString(p))
	return fb.unitOp()
}

func (fb *fnBuilder) collectTurboArgs(fn *interp.FnDef, ga *syntax.GenericArgs, base map[string]*Type) map[string]*Type {
	out := copyTyMap(base)
	if out == nil {
		out = map[string]*Type{}
	}
	if fn.Item == nil || len(fn.Item.Sig.Generics.Params) == 0 || ga == nil {
		return out
	}
	gi := 0
	for _, gp := range fn.Item.Sig.Generics.Params {
		if gp.Kind != syntax.TypeParam {
			continue
		}
		for gi < len(ga.Args) && ga.Args[gi].Type == nil {
			gi++
		}
		if gi < len(ga.Args) {
			out[gp.Name] = fb.l.resolveType(ga.Args[gi].Type, fb.mod, fb.selfTy, fb.tyArgs)
			gi++
		}
	}
	return out
}

func (fb *fnBuilder) inferCallGenerics(fn *interp.FnDef, args []syntax.Expr, want *Type) map[string]*Type {
	sub := map[string]*Type{}
	if fn.Item == nil || len(fn.Item.Sig.Generics.Params) == 0 {
		return sub
	}
	gset := map[string]bool{}
	for _, gp := range fn.Item.Sig.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			gset[gp.Name] = true
		}
	}
	if len(gset) == 0 {
		return sub
	}
	// Quick match from return type if want is known.
	if want != nil && fn.Item.Sig.Ret != nil {
		if pt, ok := fn.Item.Sig.Ret.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && gset[pt.Path.Segments[0].Name] {
			sub[pt.Path.Segments[0].Name] = want
		}
	}
	return sub
}

func (fb *fnBuilder) emitUserCall(fn *interp.FnDef, selfTy *Type, sub map[string]*Type, selfArg *Operand, argExprs []syntax.Expr, want *Type, pos syntax.Pos) Operand {
	mangled, err := fb.l.enqueueFn(fn, selfTy, sub)
	if err != nil {
		fb.fail(pos, "%v", err)
		return fb.unitOp()
	}
	mfn := fb.l.fnMap[mangled]
	var args []Operand
	pi := 0
	if selfArg != nil {
		var sw *Type
		if pi < len(mfn.Params) {
			sw = mfn.Locals[mfn.Params[pi]].Type
		}
		args = append(args, fb.coerce(*selfArg, sw))
		pi++
	}
	for _, ae := range argExprs {
		var pw *Type
		if pi < len(mfn.Params) {
			pw = mfn.Locals[mfn.Params[pi]].Type
		}
		v := fb.lowerExpr(ae, pw)
		v = fb.coerce(v, pw)
		args = append(args, v)
		pi++
	}
	nextBB := fb.newBlock()
	var dest *Place
	if mfn.RetType != nil && mfn.RetType.Kind != TyUnit && mfn.RetType.Kind != TyNever {
		tmp := fb.newTemp(mfn.RetType)
		dest = &tmp
	}
	fb.terminate(Terminator{
		Kind:   TermCall,
		Callee: mangled,
		Args:   args,
		Dest:   dest,
		Next:   nextBB,
	})
	fb.cur = nextBB
	if mfn.RetType != nil && mfn.RetType.Kind == TyNever {
		fb.terminate(Terminator{Kind: TermUnreachable})
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
	}
	if dest != nil {
		return Operand{Kind: OpCopy, Place: *dest}
	}
	return fb.unitOp()
}

func (fb *fnBuilder) lowerIndirectCall(callee Operand, argExprs []syntax.Expr, want *Type, pos syntax.Pos) Operand {
	ft := callee.Type()
	retTy := want
	if ft != nil && ft.Kind == TyFnPtr && ft.Ret != nil {
		retTy = ft.Ret
	}
	if retTy == nil {
		retTy = UnitTy
	}
	args := make([]Operand, len(argExprs))
	for i, ae := range argExprs {
		var pw *Type
		if ft != nil && ft.Kind == TyFnPtr && i < len(ft.Elems) {
			pw = ft.Elems[i]
		}
		args[i] = fb.coerce(fb.lowerExpr(ae, pw), pw)
	}
	nextBB := fb.newBlock()
	var dest *Place
	if retTy.Kind != TyUnit && retTy.Kind != TyNever {
		tmp := fb.newTemp(retTy)
		dest = &tmp
	}
	fb.terminate(Terminator{
		Kind:     TermCall,
		Indirect: &callee,
		Args:     args,
		Dest:     dest,
		Next:     nextBB,
	})
	fb.cur = nextBB
	if dest != nil {
		return Operand{Kind: OpCopy, Place: *dest}
	}
	return fb.unitOp()
}

func (fb *fnBuilder) lowerInlineClosure(cl *syntax.ClosureExpr, argExprs []syntax.Expr, want *Type) Operand {
	fb.pushScope()
	defer fb.popScope()
	for i, p := range cl.Params {
		var pt *Type
		if p.Type != nil {
			pt = fb.l.resolveType(p.Type, fb.mod, fb.selfTy, fb.tyArgs)
		}
		if i < len(argExprs) {
			v := fb.lowerExpr(argExprs[i], pt)
			if pt != nil {
				v = fb.coerce(v, pt)
			}
			fb.bindPat(p.Pat, fb.toPlace(v))
		}
	}
	return fb.lowerExpr(cl.Body, want)
}

func (fb *fnBuilder) lowerInlineClosureWithOps(cl *syntax.ClosureExpr, args []Operand, want *Type) Operand {
	fb.pushScope()
	defer fb.popScope()
	for i, p := range cl.Params {
		if i < len(args) {
			fb.bindPat(p.Pat, fb.toPlace(args[i]))
		}
	}
	return fb.lowerExpr(cl.Body, want)
}

func (fb *fnBuilder) tryLowerStdCall(p *syntax.Path, args []syntax.Expr, want *Type, pos syntax.Pos) (Operand, bool) {
	if p == nil || len(p.Segments) < 2 {
		return Operand{}, false
	}
	last := p.Segments[len(p.Segments)-1].Name
	prev := p.Segments[len(p.Segments)-2].Name

	switch prev {
	case "Vec":
		elem := I32Ty
		if want != nil && want.Kind == TyVec {
			elem = want.Elem
		} else if ga := p.Segments[len(p.Segments)-2].Args; ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil {
			elem = fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
		}
		vt := &Type{Kind: TyVec, Elem: elem}
		switch last {
		case "new":
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "with_capacity":
			c := fb.coerce(fb.lowerExpr(args[0], UsizeTy), UsizeTy)
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_with_capacity", Elems: []Operand{c}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "String":
		switch last {
		case "new":
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "with_capacity":
			c := fb.coerce(fb.lowerExpr(args[0], UsizeTy), UsizeTy)
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_with_capacity", Elems: []Operand{c}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "from":
			s := fb.coerce(fb.lowerExpr(args[0], StrTy), StrTy)
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{s}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "from_utf8":
			v := fb.lowerExpr(args[0], &Type{Kind: TyVec, Elem: U8Ty})
			rt := &Type{Kind: TyResult, Ok: StringTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_utf8", Elems: []Operand{v}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "str":
		if last == "from_utf8" && len(args) == 1 {
			sl := fb.coerce(fb.lowerExpr(args[0], &Type{Kind: TySlice, Elem: U8Ty}), &Type{Kind: TySlice, Elem: U8Ty})
			rt := &Type{Kind: TyResult, Ok: StrTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_from_utf8", Elems: []Operand{sl}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "HashMap":
		if last == "new" || last == "with_capacity" {
			ht := &Type{Kind: TyHashMap, Key: StrTy, Val: I32Ty}
			if want != nil && want.Kind == TyHashMap {
				ht = want
			}
			tmp := fb.newTemp(ht)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_new", Type: ht})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "Box":
		if last == "new" && len(args) == 1 {
			var ew *Type
			if want != nil && want.Kind == TyBox {
				ew = want.Elem
			}
			v := fb.lowerExpr(args[0], ew)
			bt := &Type{Kind: TyBox, Elem: v.Type()}
			tmp := fb.newTemp(bt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "box_new", Elems: []Operand{v}, Type: bt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "File":
		if last == "open" || last == "create" {
			pa := fb.coerce(fb.lowerExpr(args[0], StrTy), StrTy)
			rt := &Type{Kind: TyResult, Ok: FileTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "file_" + last, Elems: []Operand{pa}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "BufReader":
		if last == "new" && len(args) == 1 {
			f := fb.lowerExpr(args[0], FileTy)
			brt := &Type{Kind: TyBufReader, Elem: f.Type()}
			tmp := fb.newTemp(brt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "bufreader_new", Elems: []Operand{f}, Type: brt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "Instant":
		if last == "now" {
			tmp := fb.newTemp(InstantTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "instant_now", Type: InstantTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "SystemTime":
		if last == "now" {
			tmp := fb.newTemp(InstantTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "instant_now", Type: InstantTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "env":
		if last == "args" {
			vt := &Type{Kind: TyVec, Elem: StringTy}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "env_args", Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "process":
		if last == "exit" && len(args) == 1 {
			c := fb.coerce(fb.lowerExpr(args[0], I32Ty), I32Ty)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "process_exit", Elems: []Operand{c}, Type: NeverTy})
			fb.terminate(Terminator{Kind: TermUnreachable})
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}, true
		}

	case "i32", "u32", "i64", "u64", "f32", "f64", "i16", "u16":
		pt := primTypeByName(prev)
		if last == "from_le_bytes" || last == "from_be_bytes" || last == "from_ne_bytes" {
			arr := fb.lowerExpr(args[0], nil)
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: prev + "_" + last, Elems: []Operand{arr}, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "Option":
		if last == "Some" && len(args) == 1 {
			var ew *Type
			if want != nil && want.Kind == TyOption {
				ew = want.Elem
			}
			v := fb.lowerExpr(args[0], ew)
			ot := &Type{Kind: TyOption, Elem: v.Type()}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{v}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "Result":
		if last == "Ok" && len(args) == 1 {
			var okW, errW *Type
			if want != nil && want.Kind == TyResult {
				okW, errW = want.Ok, want.Err
			}
			v := fb.lowerExpr(args[0], okW)
			if errW == nil {
				errW = StringTy
			}
			rt := &Type{Kind: TyResult, Ok: v.Type(), Err: errW}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{v}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "Err" && len(args) == 1 {
			var okW, errW *Type
			if want != nil && want.Kind == TyResult {
				okW, errW = want.Ok, want.Err
			}
			v := fb.lowerExpr(args[0], errW)
			if okW == nil {
				okW = UnitTy
			}
			rt := &Type{Kind: TyResult, Ok: okW, Err: v.Type()}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{v}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
	}
	return Operand{}, false
}

func (fb *fnBuilder) lowerMethodCall(e *syntax.MethodCallExpr, want *Type) Operand {
	// Special chained HashMap pattern: `map.entry(k).or_default().push(v)` or `map.entry(k).or_insert(v)`
	if e.Method == "push" && len(e.Args) == 1 {
		if orDef, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && orDef.Method == "or_default" && len(orDef.Args) == 0 {
			if entryCall, ok2 := unwrapParens(orDef.Recv).(*syntax.MethodCallExpr); ok2 && entryCall.Method == "entry" && len(entryCall.Args) == 1 {
				mp := fb.derefPlaceIfRef(fb.lowerPlace(entryCall.Recv))
				if mp.Type != nil && mp.Type.Kind == TyHashMap && mp.Type.Val != nil && mp.Type.Val.Kind == TyVec {
					kOp := fb.coerce(fb.lowerExpr(entryCall.Args[0], mp.Type.Key), mp.Type.Key)
					vOp := fb.coerce(fb.lowerExpr(e.Args[0], mp.Type.Val.Elem), mp.Type.Val.Elem)
					refMap := fb.refOfPlace(mp, true)
					fb.emitEval(Rvalue{
						Kind:      RvIntrinsic,
						Intrinsic: "hashmap_entry_or_default_push",
						Elems:     []Operand{{Kind: OpCopy, Place: refMap}, kOp, vOp},
						Type:      UnitTy,
					})
					return fb.unitOp()
				}
			}
		}
	}

	// Iterator pipelines: `.sum()`, `.collect()`, `.count()`, `.for_each(...)`, `.reduce(...)`, `.position(...)`
	if (e.Method == "sum" || e.Method == "collect" || e.Method == "count") && len(e.Args) == 0 {
		if op, ok := fb.tryLowerIterTerminal(e, want); ok {
			return op
		}
	}
	if e.Method == "for_each" && len(e.Args) == 1 {
		if op, ok := fb.tryLowerIterForEach(e); ok {
			return op
		}
	}
	if e.Method == "reduce" && len(e.Args) == 1 {
		if op, ok := fb.tryLowerIterReduce(e); ok {
			return op
		}
	}
	if e.Method == "position" && len(e.Args) == 1 {
		if op, ok := fb.tryLowerIterPosition(e); ok {
			return op
		}
	}
	if e.Method == "find" && len(e.Args) == 1 {
		if op, ok := fb.tryLowerIterFind(e); ok {
			return op
		}
	}
	if e.Method == "fold" && len(e.Args) == 2 {
		if op, ok := fb.tryLowerIterFold(e, want); ok {
			return op
		}
	}

	// Propagate expected type into `x.parse().unwrap()` / `.expect(...)`
	var recvPlace Place
	if (e.Method == "unwrap" || e.Method == "expect") && want != nil {
		if pmc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && pmc.Method == "parse" {
			recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, &Type{Kind: TyResult, Ok: want, Err: StringTy}))
		} else {
			recvPlace = fb.lowerPlace(e.Recv)
		}
	} else {
		recvPlace = fb.lowerPlace(e.Recv)
	}
	recvTy := recvPlace.Type

	// Check user inherent/trait methods FIRST.
	if fn, st, sub := fb.l.lookupMethod(recvTy, e.Method); fn != nil {
		sub = fb.collectTurboArgs(fn, e.Turbo, sub)
		var selfArg Operand
		sp := fn.Item.Sig.SelfParam
		if sp != nil && sp.Ref {
			// Ensure we pass `&T` / `&mut T` matching receiver mutability.
			base := recvPlace
			for base.Type != nil && base.Type.Kind == TyRef {
				if base.Type.Mut == sp.Mut || !sp.Mut {
					selfArg = Operand{Kind: OpCopy, Place: base}
					goto callUser
				}
				base = fb.derefPlace(base)
			}
			rp := fb.refOfPlace(base, sp.Mut)
			selfArg = Operand{Kind: OpCopy, Place: rp}
		} else {
			base := fb.derefPlaceIfRef(recvPlace)
			selfArg = Operand{Kind: OpCopy, Place: base}
		}
	callUser:
		return fb.emitUserCall(fn, st, sub, &selfArg, e.Args, want, e.Pos)
	}

	// Builtin std methods!
	return fb.lowerStdMethod(recvPlace, e, want)
}

func (fb *fnBuilder) tryLowerIterTerminal(e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	// `env::args().collect()` -> already returns Vec<String>
	if ce, ok := unwrapParens(e.Recv).(*syntax.CallExpr); ok && e.Method == "collect" {
		if pe, ok2 := unwrapParens(ce.Fn).(*syntax.PathExpr); ok2 && pe.Path.Segments[len(pe.Path.Segments)-1].Name == "args" {
			return fb.lowerCall(ce, want), true
		}
	}

	// Recognize `(0..n).map(f).collect()` or `coll.iter().map(f).sum()` / `.collect()`
	var mapFn syntax.Expr
	src := unwrapParens(e.Recv)
	if mc, ok := src.(*syntax.MethodCallExpr); ok && mc.Method == "map" && len(mc.Args) == 1 {
		mapFn = mc.Args[0]
		src = unwrapParens(mc.Recv)
	}

	// Range source: `(lo..hi).map(f).collect()` / `.sum()`
	if rng, ok := src.(*syntax.RangeExpr); ok {
		lo := fb.lowerExpr(rng.Lo, nil)
		idxTy := lo.Type()
		hi := fb.coerce(fb.lowerExpr(rng.Hi, idxTy), idxTy)
		if lo.Kind == OpConst && hi.Type() != nil && hi.Type().IsInt() && !TypeEq(lo.Type(), hi.Type()) {
			idxTy = hi.Type()
			lo = fb.coerce(lo, idxTy)
		}
		var acc Place
		var elemTy *Type
		if e.Method == "collect" {
			elemTy = I32Ty
			if want != nil && want.Kind == TyVec {
				elemTy = want.Elem
			} else if e.Turbo != nil && len(e.Turbo.Args) > 0 && e.Turbo.Args[0].Type != nil {
				t := fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
				if t.Kind == TyVec {
					elemTy = t.Elem
				}
			}
			vt := &Type{Kind: TyVec, Elem: elemTy}
			acc = fb.newTemp(vt)
			fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
		} else {
			sumTy := want
			if sumTy == nil {
				sumTy = idxTy
			}
			acc = fb.newTemp(sumTy)
			if sumTy.IsFloat() {
				fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.floatOp(0, sumTy), Type: sumTy})
			} else {
				fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.intOp(0, sumTy), Type: sumTy})
			}
		}

		idxVar := fb.newTemp(idxTy)
		hiVar := fb.newTemp(idxTy)
		fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: lo, Type: idxTy})
		fb.emitAssign(hiVar, Rvalue{Kind: RvUse, Left: hi, Type: idxTy})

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
		fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: cmpOp, Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: hiVar}, Type: BoolTy})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

		fb.cur = bodyBB
		item := Operand{Kind: OpCopy, Place: idxVar}
		if mapFn != nil {
			item = fb.applyMapper(mapFn, item, elemTy, e.Pos)
		}
		if e.Method == "collect" {
			// Refine Vec elem type if it was default I32Ty and item has concrete type
			if want == nil && item.Type() != nil && !TypeEq(acc.Type.Elem, item.Type()) {
				acc.Type = &Type{Kind: TyVec, Elem: item.Type()}
				fb.fn.Locals[acc.Local].Type = acc.Type
			}
			refAcc := fb.refOfPlace(acc, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, item}, Type: UnitTy})
		} else {
			nv := fb.newTemp(acc.Type)
			fb.emitAssign(nv, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: acc}, Right: fb.coerce(item, acc.Type), Type: acc.Type})
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nv}, Type: acc.Type})
		}
		nxt := fb.newTemp(idxTy)
		fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, idxTy), Type: idxTy})
		fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: idxTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

		fb.cur = exitBB
		return Operand{Kind: OpCopy, Place: acc}, true
	}

	// Zipped source: `a.iter().zip(b.iter()).map(f).sum()` / `.collect()`
	if zc, ok := src.(*syntax.MethodCallExpr); ok && zc.Method == "zip" && len(zc.Args) == 1 {
		b1, r1, m1 := fb.resolveIterableCollection(zc.Recv)
		b2, r2, m2 := fb.resolveIterableCollection(zc.Args[0])
		e1, e2 := fb.iterElemType(b1), fb.iterElemType(b2)
		l1, l2 := fb.newTemp(UsizeTy), fb.newTemp(UsizeTy)
		fb.emitAssign(l1, Rvalue{Kind: RvLen, Place: b1, Type: UsizeTy})
		fb.emitAssign(l2, Rvalue{Kind: RvLen, Place: b2, Type: UsizeTy})
		minL := fb.newTemp(UsizeTy)
		fb.emitAssign(minL, Rvalue{Kind: RvIntrinsic, Intrinsic: "usize_min", Elems: []Operand{{Kind: OpCopy, Place: l1}, {Kind: OpCopy, Place: l2}}, Type: UsizeTy})
		idxVar := fb.newTemp(UsizeTy)
		fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})

		sumTy := want
		if sumTy == nil && e.Turbo != nil && len(e.Turbo.Args) > 0 && e.Turbo.Args[0].Type != nil {
			sumTy = fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
		}
		if sumTy == nil {
			sumTy = e1
		}
		acc := fb.newTemp(sumTy)
		if sumTy.IsFloat() {
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.floatOp(0, sumTy), Type: sumTy})
		} else {
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.intOp(0, sumTy), Type: sumTy})
		}
		condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
		fb.cur = condBB
		cmp := fb.newTemp(BoolTy)
		fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: minL}, Type: BoolTy})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

		fb.cur = bodyBB
		p1 := Place{Local: b1.Local, Projs: append(append([]Projection{}, b1.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: e1}), Type: e1}
		p2 := Place{Local: b2.Local, Projs: append(append([]Projection{}, b2.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: e2}), Type: e2}
		if r1 {
			p1 = fb.refOfPlace(p1, m1)
		}
		if r2 {
			p2 = fb.refOfPlace(p2, m2)
		}
		tupTy := &Type{Kind: TyTuple, Elems: []*Type{p1.Type, p2.Type}}
		tup := fb.newTemp(tupTy)
		fb.emitAssign(tup, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: p1}, {Kind: OpCopy, Place: p2}}, Type: tupTy})
		item := Operand{Kind: OpCopy, Place: tup}
		if mapFn != nil {
			item = fb.applyMapper(mapFn, item, sumTy, e.Pos)
		}
		nv := fb.newTemp(acc.Type)
		fb.emitAssign(nv, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: acc}, Right: fb.coerce(item, acc.Type), Type: acc.Type})
		fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nv}, Type: acc.Type})
		nxt := fb.newTemp(UsizeTy)
		fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

		fb.cur = exitBB
		return Operand{Kind: OpCopy, Place: acc}, true
	}

	// Collection source: `coll.iter().map(f).sum()` / `.collect()`
	base, yieldRef, yieldMut := fb.resolveIterableCollection(src)
	if base.Type == nil || (base.Type.Kind != TyVec && base.Type.Kind != TySlice && base.Type.Kind != TyArray) {
		return Operand{}, false
	}
	srcElemTy := fb.iterElemType(base)
	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	idxVar := fb.newTemp(UsizeTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})

	var acc Place
	var outElem *Type
	if e.Method == "collect" {
		outElem = srcElemTy
		if want != nil && want.Kind == TyVec {
			outElem = want.Elem
		}
		vt := &Type{Kind: TyVec, Elem: outElem}
		acc = fb.newTemp(vt)
		fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
	} else if e.Method == "count" {
		return Operand{Kind: OpCopy, Place: lenP}, true
	} else {
		sumTy := want
		if sumTy == nil && e.Turbo != nil && len(e.Turbo.Args) > 0 && e.Turbo.Args[0].Type != nil {
			sumTy = fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
		}
		if sumTy == nil {
			sumTy = srcElemTy
		}
		acc = fb.newTemp(sumTy)
		if sumTy.IsFloat() {
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.floatOp(0, sumTy), Type: sumTy})
		} else {
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.intOp(0, sumTy), Type: sumTy})
		}
	}

	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	exitBB := fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

	fb.cur = bodyBB
	elemP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: srcElemTy}), Type: srcElemTy}
	if yieldRef {
		elemP = fb.refOfPlace(elemP, yieldMut)
	}
	item := Operand{Kind: OpCopy, Place: elemP}
	if mapFn != nil {
		item = fb.applyMapper(mapFn, item, outElem, e.Pos)
	}
	if e.Method == "collect" {
		if want == nil && item.Type() != nil && !TypeEq(acc.Type.Elem, item.Type()) {
			acc.Type = &Type{Kind: TyVec, Elem: item.Type()}
			fb.fn.Locals[acc.Local].Type = acc.Type
		}
		refAcc := fb.refOfPlace(acc, true)
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, item}, Type: UnitTy})
	} else {
		if item.Type() != nil && item.Type().Kind == TyRef {
			item = fb.coerce(item, item.Type().Elem)
		}
		if want == nil && item.Type() != nil && !TypeEq(acc.Type, item.Type()) {
			acc.Type = item.Type()
			fb.fn.Locals[acc.Local].Type = acc.Type
		}
		nv := fb.newTemp(acc.Type)
		fb.emitAssign(nv, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: acc}, Right: fb.coerce(item, acc.Type), Type: acc.Type})
		fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nv}, Type: acc.Type})
	}
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = exitBB
	return Operand{Kind: OpCopy, Place: acc}, true
}

func (fb *fnBuilder) applyMapper(mapFn syntax.Expr, item Operand, want *Type, pos syntax.Pos) Operand {
	if cl, ok := unwrapParens(mapFn).(*syntax.ClosureExpr); ok {
		return fb.lowerInlineClosureWithOps(cl, []Operand{item}, want)
	}
	fnOp := fb.lowerExpr(mapFn, nil)
	if fnOp.Kind == OpConst && fnOp.Const.Kind == ConstFnPtr {
		mfn := fb.l.fnMap[fnOp.Const.Fn]
		if mfn != nil {
			arg := item
			if len(mfn.Params) > 0 {
				arg = fb.coerce(arg, mfn.Locals[mfn.Params[0]].Type)
			}
			nextBB := fb.newBlock()
			dest := fb.newTemp(mfn.RetType)
			fb.terminate(Terminator{Kind: TermCall, Callee: mfn.Name, Args: []Operand{arg}, Dest: &dest, Next: nextBB})
			fb.cur = nextBB
			return Operand{Kind: OpCopy, Place: dest}
		}
	}
	return item
}

func (fb *fnBuilder) tryLowerIterForEach(e *syntax.MethodCallExpr) (Operand, bool) {
	if zc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && zc.Method == "zip" && len(zc.Args) == 1 {
		b1, r1, m1 := fb.resolveIterableCollection(zc.Recv)
		b2, r2, m2 := fb.resolveIterableCollection(zc.Args[0])
		e1, e2 := fb.iterElemType(b1), fb.iterElemType(b2)
		l1, l2 := fb.newTemp(UsizeTy), fb.newTemp(UsizeTy)
		fb.emitAssign(l1, Rvalue{Kind: RvLen, Place: b1, Type: UsizeTy})
		fb.emitAssign(l2, Rvalue{Kind: RvLen, Place: b2, Type: UsizeTy})
		minL := fb.newTemp(UsizeTy)
		fb.emitAssign(minL, Rvalue{Kind: RvIntrinsic, Intrinsic: "usize_min", Elems: []Operand{{Kind: OpCopy, Place: l1}, {Kind: OpCopy, Place: l2}}, Type: UsizeTy})
		idxVar := fb.newTemp(UsizeTy)
		fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})

		condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
		fb.cur = condBB
		cmp := fb.newTemp(BoolTy)
		fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: minL}, Type: BoolTy})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

		fb.cur = bodyBB
		p1 := Place{Local: b1.Local, Projs: append(append([]Projection{}, b1.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: e1}), Type: e1}
		p2 := Place{Local: b2.Local, Projs: append(append([]Projection{}, b2.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: e2}), Type: e2}
		if r1 {
			p1 = fb.refOfPlace(p1, m1)
		}
		if r2 {
			p2 = fb.refOfPlace(p2, m2)
		}
		tupTy := &Type{Kind: TyTuple, Elems: []*Type{p1.Type, p2.Type}}
		tup := fb.newTemp(tupTy)
		fb.emitAssign(tup, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: p1}, {Kind: OpCopy, Place: p2}}, Type: tupTy})
		fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: tup}, UnitTy, e.Pos)
		nxt := fb.newTemp(UsizeTy)
		fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

		fb.cur = exitBB
		return fb.unitOp(), true
	}
	base, yieldRef, yieldMut := fb.resolveIterableCollection(e.Recv)
	if base.Type == nil || (base.Type.Kind != TyVec && base.Type.Kind != TySlice && base.Type.Kind != TyArray) {
		return Operand{}, false
	}
	elemTy := fb.iterElemType(base)
	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	idxVar := fb.newTemp(UsizeTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})

	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	exitBB := fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

	fb.cur = bodyBB
	elemP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: elemTy}), Type: elemTy}
	if yieldRef {
		elemP = fb.refOfPlace(elemP, yieldMut)
	}
	fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: elemP}, UnitTy, e.Pos)
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = exitBB
	return fb.unitOp(), true
}

func (fb *fnBuilder) tryLowerIterReduce(e *syntax.MethodCallExpr) (Operand, bool) {
	cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr)
	if !ok {
		return Operand{}, false
	}
	isEnum := false
	src := unwrapParens(e.Recv)
	if mc, ok2 := src.(*syntax.MethodCallExpr); ok2 && mc.Method == "enumerate" && len(mc.Args) == 0 {
		isEnum = true
		src = mc.Recv
	}
	base, yieldRef, yieldMut := fb.resolveIterableCollection(src)
	if base.Type == nil || (base.Type.Kind != TyVec && base.Type.Kind != TySlice && base.Type.Kind != TyArray) {
		return Operand{}, false
	}
	elemTy := fb.iterElemType(base)
	itemTy := elemTy
	if yieldRef {
		itemTy = &Type{Kind: TyRef, Elem: elemTy, Mut: yieldMut}
	}
	if isEnum {
		itemTy = &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, itemTy}}
	}
	optTy := &Type{Kind: TyOption, Elem: itemTy}
	res := fb.newTemp(optTy)

	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	emptyBB := fb.newBlock()
	nonEmptyBB := fb.newBlock()
	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	doneBB := fb.newBlock()
	exitBB := fb.newBlock()

	hasAny := fb.newTemp(BoolTy)
	fb.emitAssign(hasAny, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hasAny}, Targets: []SwitchTarget{{Value: 1, Target: nonEmptyBB}}, Otherwise: emptyBB})

	fb.cur = emptyBB
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: optTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})

	fb.cur = nonEmptyBB
	zeroIdx := fb.newTemp(UsizeTy)
	fb.emitAssign(zeroIdx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
	firstElem := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: zeroIdx.Local, Type: elemTy}), Type: elemTy}
	if yieldRef {
		firstElem = fb.refOfPlace(firstElem, yieldMut)
	}
	acc := fb.newTemp(itemTy)
	if isEnum {
		fb.emitAssign(acc, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: zeroIdx}, {Kind: OpCopy, Place: firstElem}}, Type: itemTy})
	} else {
		fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: firstElem}, Type: itemTy})
	}
	idxVar := fb.newTemp(UsizeTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: doneBB})

	fb.cur = bodyBB
	curElem := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: elemTy}), Type: elemTy}
	if yieldRef {
		curElem = fb.refOfPlace(curElem, yieldMut)
	}
	var curItem Operand
	if isEnum {
		curTup := fb.newTemp(itemTy)
		fb.emitAssign(curTup, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: idxVar}, {Kind: OpCopy, Place: curElem}}, Type: itemTy})
		curItem = Operand{Kind: OpCopy, Place: curTup}
	} else {
		curItem = Operand{Kind: OpCopy, Place: curElem}
	}
	nextAcc := fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: acc}, curItem}, itemTy)
	fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: nextAcc, Type: itemTy})
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = doneBB
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: acc}}, Type: optTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})

	fb.cur = exitBB
	return Operand{Kind: OpCopy, Place: res}, true
}

func (fb *fnBuilder) tryLowerIterFind(e *syntax.MethodCallExpr) (Operand, bool) {
	cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr)
	if !ok {
		return Operand{}, false
	}
	isEnum := false
	src := unwrapParens(e.Recv)
	if mc, ok2 := src.(*syntax.MethodCallExpr); ok2 && mc.Method == "enumerate" && len(mc.Args) == 0 {
		isEnum = true
		src = mc.Recv
	}
	base, yieldRef, yieldMut := fb.resolveIterableCollection(src)
	if base.Type == nil || (base.Type.Kind != TyVec && base.Type.Kind != TySlice && base.Type.Kind != TyArray) {
		return Operand{}, false
	}
	elemTy := fb.iterElemType(base)
	itemTy := elemTy
	if yieldRef {
		itemTy = &Type{Kind: TyRef, Elem: elemTy, Mut: yieldMut}
	}
	if isEnum {
		itemTy = &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, itemTy}}
	}
	optTy := &Type{Kind: TyOption, Elem: itemTy}
	res := fb.newTemp(optTy)
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: optTy})

	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	idxVar := fb.newTemp(UsizeTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})

	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	foundBB := fb.newBlock()
	stepBB := fb.newBlock()
	exitBB := fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

	fb.cur = bodyBB
	elemP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: elemTy}), Type: elemTy}
	if yieldRef {
		elemP = fb.refOfPlace(elemP, yieldMut)
	}
	itemPlace := elemP
	if isEnum {
		tup := fb.newTemp(itemTy)
		fb.emitAssign(tup, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: idxVar}, {Kind: OpCopy, Place: elemP}}, Type: itemTy})
		itemPlace = tup
	}
	// Note: Iterator::find passes `&Self::Item` to its predicate closure!
	refItem := fb.refOfPlace(itemPlace, false)
	pred := fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: refItem}}, BoolTy)
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: foundBB}}, Otherwise: stepBB})

	fb.cur = foundBB
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: itemPlace}}, Type: optTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})

	fb.cur = stepBB
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = exitBB
	return Operand{Kind: OpCopy, Place: res}, true
}

func (fb *fnBuilder) tryLowerIterPosition(e *syntax.MethodCallExpr) (Operand, bool) {
	cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr)
	if !ok {
		return Operand{}, false
	}
	base, yieldRef, yieldMut := fb.resolveIterableCollection(e.Recv)
	if base.Type == nil || (base.Type.Kind != TyVec && base.Type.Kind != TySlice && base.Type.Kind != TyArray) {
		return Operand{}, false
	}
	elemTy := fb.iterElemType(base)
	optTy := &Type{Kind: TyOption, Elem: UsizeTy}
	res := fb.newTemp(optTy)
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: optTy})

	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	idxVar := fb.newTemp(UsizeTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})

	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	foundBB := fb.newBlock()
	stepBB := fb.newBlock()
	exitBB := fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

	fb.cur = bodyBB
	elemP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: elemTy}), Type: elemTy}
	if yieldRef {
		elemP = fb.refOfPlace(elemP, yieldMut)
	}
	pred := fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: elemP}}, BoolTy)
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: foundBB}}, Otherwise: stepBB})

	fb.cur = foundBB
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: idxVar}}, Type: optTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})

	fb.cur = stepBB
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = exitBB
	return Operand{Kind: OpCopy, Place: res}, true
}

func (fb *fnBuilder) tryLowerIterFold(e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	cl, ok := unwrapParens(e.Args[1]).(*syntax.ClosureExpr)
	if !ok {
		return Operand{}, false
	}
	base, yieldRef, yieldMut := fb.resolveIterableCollection(e.Recv)
	if base.Type == nil || (base.Type.Kind != TyVec && base.Type.Kind != TySlice && base.Type.Kind != TyArray) {
		return Operand{}, false
	}
	elemTy := fb.iterElemType(base)
	initOp := fb.lowerExpr(e.Args[0], want)
	accTy := initOp.Type()
	if want != nil {
		accTy = want
		initOp = fb.coerce(initOp, accTy)
	}
	acc := fb.newTemp(accTy)
	fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: initOp, Type: accTy})

	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	idxVar := fb.newTemp(UsizeTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})

	condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

	fb.cur = bodyBB
	elemP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: elemTy}), Type: elemTy}
	if yieldRef {
		elemP = fb.refOfPlace(elemP, yieldMut)
	}
	nextAcc := fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: acc}, {Kind: OpCopy, Place: elemP}}, accTy)
	fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.coerce(nextAcc, accTy), Type: accTy})
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = exitBB
	return Operand{Kind: OpCopy, Place: acc}, true
}

func (fb *fnBuilder) lowerStdMethod(recvPlace Place, e *syntax.MethodCallExpr, want *Type) Operand {
	base := fb.derefPlaceIfRef(recvPlace)
	bty := base.Type
	if bty == nil {
		fb.fail(e.Pos, "method `%s` on unknown type", e.Method)
		return fb.unitOp()
	}

	switch e.Method {
	case "len":
		tmp := fb.newTemp(UsizeTy)
		fb.emitAssign(tmp, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
		return Operand{Kind: OpCopy, Place: tmp}

	case "is_empty":
		l := fb.newTemp(UsizeTy)
		fb.emitAssign(l, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
		tmp := fb.newTemp(BoolTy)
		fb.emitAssign(tmp, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: l}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
		return Operand{Kind: OpCopy, Place: tmp}

	case "clone":
		if bty.Kind == TyVec || bty.Kind == TyString {
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(bty)
			intr := "vec_clone"
			if bty.Kind == TyString {
				intr = "string_clone"
			}
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		// Copy / shallow clone for primitives, structs, enums, refs
		return Operand{Kind: OpCopy, Place: base}

	case "push":
		if bty.Kind == TyVec && len(e.Args) == 1 {
			v := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refP}, v}, Type: UnitTy})
			return fb.unitOp()
		}
		if bty.Kind == TyString && len(e.Args) == 1 {
			c := fb.coerce(fb.lowerExpr(e.Args[0], CharTy), CharTy)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_char", Elems: []Operand{{Kind: OpCopy, Place: refP}, c}, Type: UnitTy})
			return fb.unitOp()
		}

	case "push_str":
		if bty.Kind == TyString && len(e.Args) == 1 {
			s := fb.coerce(fb.lowerExpr(e.Args[0], StrTy), StrTy)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: refP}, s}, Type: UnitTy})
			return fb.unitOp()
		}

	case "pop":
		if bty.Kind == TyVec {
			ot := &Type{Kind: TyOption, Elem: bty.Elem}
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_pop", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "remove":
		if bty.Kind == TyVec && len(e.Args) == 1 {
			idx := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(bty.Elem)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_remove", Elems: []Operand{{Kind: OpCopy, Place: refP}, idx}, Type: bty.Elem})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "clear":
		if bty.Kind == TyVec {
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_clear", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: UnitTy})
			return fb.unitOp()
		}
		if bty.Kind == TyString {
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_clear", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: UnitTy})
			return fb.unitOp()
		}

	case "get":
		if (bty.Kind == TyVec || bty.Kind == TySlice) && len(e.Args) == 1 {
			idx := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			refP := fb.refOfPlace(base, false)
			ot := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: bty.Elem}}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_get", Elems: []Operand{{Kind: OpCopy, Place: refP}, idx}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "as_slice", "as_mut_slice":
		if bty.Kind == TyVec {
			isMut := e.Method == "as_mut_slice"
			st := &Type{Kind: TySlice, Elem: bty.Elem, Mut: isMut}
			refP := fb.refOfPlace(base, isMut)
			tmp := fb.newTemp(st)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: st})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "as_bytes":
		if bty.Kind == TyStr || bty.Kind == TyString {
			st := &Type{Kind: TySlice, Elem: U8Ty}
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			tmp := fb.newTemp(st)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_as_bytes", Elems: []Operand{s}, Type: st})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "as_str":
		if bty.Kind == TyString {
			tmp := fb.newTemp(StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_as_str", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: StrTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "trim":
		if bty.Kind == TyStr || bty.Kind == TyString {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			tmp := fb.newTemp(StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_trim", Elems: []Operand{s}, Type: StrTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "to_string", "to_owned":
		if bty.Kind == TyStr {
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyString {
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_clone", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "parse":
		if bty.Kind == TyStr || bty.Kind == TyString {
			target := I32Ty
			if e.Turbo != nil && len(e.Turbo.Args) > 0 && e.Turbo.Args[0].Type != nil {
				target = fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			} else if want != nil && want.Kind == TyResult {
				target = want.Ok
			} else if want != nil && (want.IsNumeric()) {
				target = want
			}
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			rt := &Type{Kind: TyResult, Ok: target, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_parse", Elems: []Operand{s}, TyArgs: []*Type{target}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "unwrap", "expect":
		var msg Operand
		if e.Method == "expect" && len(e.Args) == 1 {
			msg = fb.coerce(fb.lowerExpr(e.Args[0], StrTy), StrTy)
		} else {
			msg = fb.strOp("called unwrap() on None/Err")
		}
		if bty.Kind == TyOption {
			tmp := fb.newTemp(bty.Elem)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_unwrap", Elems: []Operand{{Kind: OpCopy, Place: base}, msg}, Type: bty.Elem})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyResult {
			tmp := fb.newTemp(bty.Ok)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_unwrap", Elems: []Operand{{Kind: OpCopy, Place: base}, msg}, Type: bty.Ok})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "map":
		if bty.Kind == TyOption && len(e.Args) == 1 {
			valF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: bty.Elem}), Type: bty.Elem}
			someBB := fb.newBlock()
			noneBB := fb.newBlock()
			joinBB := fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})

			fb.cur = someBB
			var elemW *Type
			if want != nil && want.Kind == TyOption {
				elemW = want.Elem
			}
			mapped := fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: valF}, elemW, e.Pos)
			outOpt := &Type{Kind: TyOption, Elem: mapped.Type()}
			res := fb.newTemp(outOpt)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{mapped}, Type: outOpt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})

			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: outOpt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})

			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "map_or":
		if bty.Kind == TyOption && len(e.Args) == 2 {
			defVal := fb.lowerExpr(e.Args[0], want)
			resTy := want
			if resTy == nil {
				resTy = defVal.Type()
			}
			res := fb.newTemp(resTy)
			someBB := fb.newBlock()
			noneBB := fb.newBlock()
			joinBB := fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})

			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(defVal, resTy), Type: resTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})

			fb.cur = someBB
			valF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: bty.Elem}), Type: bty.Elem}
			mapped := fb.applyMapper(e.Args[1], Operand{Kind: OpCopy, Place: valF}, resTy, e.Pos)
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(mapped, resTy), Type: resTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})

			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "unwrap_or":
		if bty.Kind == TyOption && len(e.Args) == 1 {
			defVal := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			tmp := fb.newTemp(bty.Elem)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_unwrap_or", Elems: []Operand{{Kind: OpCopy, Place: base}, defVal}, Type: bty.Elem})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "is_some", "is_none":
		if bty.Kind == TyOption {
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			wantV := int64(1)
			if e.Method == "is_none" {
				wantV = 0
			}
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: disc}, Right: fb.intOp(wantV, I32Ty), Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "as_ref":
		if bty.Kind == TyOption {
			ot := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: bty.Elem}}
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_as_ref", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "insert":
		if bty.Kind == TyHashMap && len(e.Args) == 2 {
			k := fb.coerce(fb.lowerExpr(e.Args[0], bty.Key), bty.Key)
			v := fb.coerce(fb.lowerExpr(e.Args[1], bty.Val), bty.Val)
			refP := fb.refOfPlace(base, true)
			ot := &Type{Kind: TyOption, Elem: bty.Val}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_insert", Elems: []Operand{{Kind: OpCopy, Place: refP}, k, v}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "read_exact":
		if (bty.Kind == TyFile || bty.Kind == TyBufReader) && len(e.Args) == 1 {
			buf := fb.coerce(fb.lowerExpr(e.Args[0], &Type{Kind: TySlice, Elem: U8Ty, Mut: true}), &Type{Kind: TySlice, Elem: U8Ty, Mut: true})
			refP := fb.refOfPlace(base, true)
			rt := &Type{Kind: TyResult, Ok: UnitTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "read_exact", Elems: []Operand{{Kind: OpCopy, Place: refP}, buf}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "elapsed":
		if bty.Kind == TyInstant {
			// SystemTime::elapsed returns Result<Duration, SystemTimeError>; Instant::elapsed returns Duration.
			// Here Duration is f64 seconds. If caller calls .unwrap() next, wrapping in Result works cleanly for SystemTime!
			rt := &Type{Kind: TyResult, Ok: F64Ty, Err: StringTy}
			tmp := fb.newTemp(F64Ty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "instant_elapsed", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: F64Ty})
			res := fb.newTemp(rt)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: tmp}}, Type: rt})
			return Operand{Kind: OpCopy, Place: res}
		}

	case "as_secs":
		tmp := fb.newTemp(U64Ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: base}, CastTy: U64Ty, Type: U64Ty})
		return Operand{Kind: OpCopy, Place: tmp}

	case "subsec_millis":
		tmp := fb.newTemp(U32Ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "dur_subsec_millis", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: U32Ty})
		return Operand{Kind: OpCopy, Place: tmp}

	case "flush":
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "stdout_flush", Type: UnitTy})
		rt := &Type{Kind: TyResult, Ok: UnitTy, Err: StringTy}
		tmp := fb.newTemp(rt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
		return Operand{Kind: OpCopy, Place: tmp}

	case "as_secs_f32":
		tmp := fb.newTemp(F32Ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: base}, CastTy: F32Ty, Type: F32Ty})
		return Operand{Kind: OpCopy, Place: tmp}

	case "as_secs_f64":
		return Operand{Kind: OpCopy, Place: base}

	case "copy_from_slice":
		if (bty.Kind == TyVec || bty.Kind == TySlice) && len(e.Args) == 1 {
			src := fb.coerce(fb.lowerExpr(e.Args[0], &Type{Kind: TySlice, Elem: bty.Elem}), &Type{Kind: TySlice, Elem: bty.Elem})
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "copy_from_slice", Elems: []Operand{{Kind: OpCopy, Place: refP}, src}, Type: UnitTy})
			return fb.unitOp()
		}

	case "fill":
		if (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray) && len(e.Args) == 1 {
			val := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_fill", Elems: []Operand{{Kind: OpCopy, Place: refP}, val}, Type: UnitTy})
			return fb.unitOp()
		}

	case "abs", "sqrt", "exp", "ln", "sin", "cos", "floor", "ceil", "round":
		if bty.IsNumeric() && len(e.Args) == 0 {
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "math_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "powf", "min", "max":
		if bty.IsNumeric() && len(e.Args) == 1 {
			rhs := fb.coerce(fb.lowerExpr(e.Args[0], bty), bty)
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "math_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}, rhs}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "powi", "pow":
		if bty.IsNumeric() && len(e.Args) == 1 {
			expT := I32Ty
			if e.Method == "pow" {
				expT = U32Ty
			}
			rhs := fb.coerce(fb.lowerExpr(e.Args[0], expT), expT)
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "math_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}, rhs}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "wrapping_mul", "wrapping_add", "wrapping_sub", "rotate_right", "rotate_left":
		if bty.IsInt() && len(e.Args) == 1 {
			rT := bty
			if e.Method == "rotate_right" || e.Method == "rotate_left" {
				rT = U32Ty
			}
			rhs := fb.coerce(fb.lowerExpr(e.Args[0], rT), rT)
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}, rhs}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "to_le_bytes", "to_be_bytes", "to_ne_bytes":
		if bty.IsNumeric() {
			n := int64(4)
			if bty.Kind == TyF64 || bty.Kind == TyI64 || bty.Kind == TyU64 {
				n = 8
			} else if bty.Kind == TyI16 || bty.Kind == TyU16 {
				n = 2
			}
			at := &Type{Kind: TyArray, Elem: U8Ty, Len: n}
			tmp := fb.newTemp(at)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "num_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: at})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "write_fmt":
		// Result of `write!(f, ...)` macro expansion!
		if len(e.Args) == 1 {
			s := fb.lowerExpr(e.Args[0], StringTy)
			if bty.Kind == TyFormatter {
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "fmt_write_str", Elems: []Operand{{Kind: OpCopy, Place: base}, s}, Type: UnitTy})
			} else {
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "print_str", Elems: []Operand{s}, Type: UnitTy})
			}
			rt := &Type{Kind: TyResult, Ok: UnitTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
	}

	fb.fail(e.Pos, "unsupported method `%s` on type %s in MIR", e.Method, bty)
	return fb.unitOp()
}

func (fb *fnBuilder) lowerBuiltinMacro(name string, mac *syntax.MacroCall, want *Type) Operand {
	switch name {
	case "println", "print", "eprintln", "eprint":
		exp := fb.l.cp.ExpandExprMacro(mac, fb.mod)
		fa := findFormatArgs(exp)
		if fa == nil {
			if name == "println" {
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "print_str", Elems: []Operand{fb.strOp("\n")}, Type: UnitTy})
			} else if name == "eprintln" {
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "eprint_str", Elems: []Operand{fb.strOp("\n")}, Type: UnitTy})
			}
			return fb.unitOp()
		}
		strOp := fb.lowerFormatArgs(fa)
		intr := "print_str"
		if name == "eprint" || name == "eprintln" {
			intr = "eprint_str"
		}
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{strOp}, Type: UnitTy})
		return fb.unitOp()

	case "format":
		exp := fb.l.cp.ExpandExprMacro(mac, fb.mod)
		if fa := findFormatArgs(exp); fa != nil {
			return fb.lowerFormatArgs(fa)
		}
		return fb.lowerExpr(exp, StringTy)

	case "write", "writeln":
		exp := fb.l.cp.ExpandExprMacro(mac, fb.mod)
		return fb.lowerExpr(exp, want)

	case "vec":
		// Parse vec![a, b, c] or vec![val; count] cleanly via syntax parser!
		return fb.lowerVecMacro(mac, want)

	case "matches":
		exp := fb.l.cp.ExpandExprMacro(mac, fb.mod)
		return fb.lowerExpr(exp, BoolTy)

	case "assert", "assert_eq", "assert_ne", "debug_assert", "debug_assert_eq", "debug_assert_ne":
		exp := fb.l.cp.ExpandExprMacro(mac, fb.mod)
		return fb.lowerExpr(exp, UnitTy)

	case "panic", "unreachable", "todo", "unimplemented":
		fb.terminate(Terminator{Kind: TermPanic, PanicMsg: fb.strOp("explicit panic (" + name + "!)")})
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}

	default:
		exp := fb.l.cp.ExpandExprMacro(mac, fb.mod)
		return fb.lowerExpr(exp, want)
	}
}

func (fb *fnBuilder) lowerVecMacro(mac *syntax.MacroCall, want *Type) Operand {
	if len(mac.Tokens) == 0 {
		elem := I32Ty
		if want != nil && want.Kind == TyVec {
			elem = want.Elem
		}
		vt := &Type{Kind: TyVec, Elem: elem}
		tmp := fb.newTemp(vt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// Wrap tokens in `[ ... ]` and parse as ArrayExpr or ArrayRepeatExpr!
	toks := make([]syntax.Token, 0, len(mac.Tokens)+2)
	toks = append(toks, syntax.Token{Kind: syntax.Punct, Text: "[", Pos: mac.Pos})
	toks = append(toks, mac.Tokens...)
	toks = append(toks, syntax.Token{Kind: syntax.Punct, Text: "]", Pos: mac.Pos})
	p := syntax.NewParser("", toks)
	arrExpr, err := p.ParseExprAll()
	if err != nil {
		fb.fail(mac.Pos, "vec! parse error: %v", err)
		return fb.unitOp()
	}
	var ew *Type
	if want != nil && want.Kind == TyVec {
		ew = want.Elem
	}
	switch a := arrExpr.(type) {
	case *syntax.ArrayRepeatExpr:
		el := fb.lowerExpr(a.Elem, ew)
		if ew != nil {
			el = fb.coerce(el, ew)
		}
		cnt := fb.coerce(fb.lowerExpr(a.Len, UsizeTy), UsizeTy)
		vt := &Type{Kind: TyVec, Elem: el.Type()}
		tmp := fb.newTemp(vt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_from_elem", Elems: []Operand{el, cnt}, Type: vt})
		return Operand{Kind: OpCopy, Place: tmp}
	case *syntax.ArrayExpr:
		ops := make([]Operand, len(a.Elems))
		for i, el := range a.Elems {
			ops[i] = fb.lowerExpr(el, ew)
			if ew == nil && ops[i].Type() != nil {
				ew = ops[i].Type()
			} else if ew != nil {
				ops[i] = fb.coerce(ops[i], ew)
			}
		}
		if ew == nil {
			ew = I32Ty
		}
		vt := &Type{Kind: TyVec, Elem: ew}
		tmp := fb.newTemp(vt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
		refTmp := fb.refOfPlace(tmp, true)
		for _, op := range ops {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refTmp}, op}, Type: UnitTy})
		}
		return Operand{Kind: OpCopy, Place: tmp}
	}
	fb.fail(mac.Pos, "unsupported vec! expansion")
	return fb.unitOp()
}

func findFormatArgs(e syntax.Expr) *syntax.FormatArgsExpr {
	if e == nil {
		return nil
	}
	switch x := e.(type) {
	case *syntax.FormatArgsExpr:
		return x
	case *syntax.BuiltinExpr:
		return x.Fmt
	case *syntax.CallExpr:
		for _, a := range x.Args {
			if fa := findFormatArgs(a); fa != nil {
				return fa
			}
		}
	case *syntax.MethodCallExpr:
		for _, a := range x.Args {
			if fa := findFormatArgs(a); fa != nil {
				return fa
			}
		}
	case *syntax.BlockExpr:
		for _, st := range x.Stmts {
			if es, ok := st.(*syntax.ExprStmt); ok {
				if fa := findFormatArgs(es.Expr); fa != nil {
					return fa
				}
			}
		}
	}
	return nil
}
