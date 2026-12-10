package mir

import (
	"fmt"

	"github.com/TechDufus/go-rust/syntax"
)

// std::hash natively: DefaultHasher is SipHash-1-3 (keys 0, 0) over the
// byte stream std's Hash impls write; RandomState is zero-sized and builds
// the same hashers (its keys are unspecified, so programs only compare).

// lowerHashMethod lowers the methods of DefaultHasher and RandomState and
// `x.hash(&mut hasher)` for a value whose Hash is derived or built in.
func (fb *fnBuilder) lowerHashMethod(base Place, bty *Type, e *syntax.MethodCallExpr) (Operand, bool) {
	switch bty.Kind {
	case TyHasher:
		hp := Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}
		switch e.Method {
		case "finish":
			if len(e.Args) != 0 {
				return Operand{}, false
			}
			tmp := fb.newTemp(U64Ty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_finish", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, false)}}, Type: U64Ty})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "write":
			if len(e.Args) != 1 {
				return Operand{}, false
			}
			b := fb.coerce(fb.lowerExpr(e.Args[0], &Type{Kind: TySlice, Elem: U8Ty}), &Type{Kind: TySlice, Elem: U8Ty})
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_write_raw", Elems: []Operand{hp, b}, Type: UnitTy})
			return fb.unitOp(), true
		case "write_str":
			if len(e.Args) != 1 {
				return Operand{}, false
			}
			s := fb.coerce(fb.lowerExpr(e.Args[0], StrTy), StrTy)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_write_str", Elems: []Operand{hp, s}, Type: UnitTy})
			return fb.unitOp(), true
		}
		if t := hasherWriteIntTy(e.Method); t != nil && len(e.Args) == 1 {
			v := fb.coerce(fb.lowerExpr(e.Args[0], t), t)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_write_val", Elems: []Operand{hp, v}, Type: UnitTy})
			return fb.unitOp(), true
		}
	case TyRandomState:
		switch {
		case e.Method == "build_hasher" && len(e.Args) == 0:
			tmp := fb.newTemp(HasherTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_new", Type: HasherTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case e.Method == "hash_one" && len(e.Args) == 1:
			v := fb.lowerExpr(e.Args[0], nil)
			h := fb.newTemp(HasherTy)
			fb.emitAssign(h, Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_new", Type: HasherTy})
			if !fb.emitHash(fb.toPlace(v), Operand{Kind: OpCopy, Place: fb.refOfPlace(h, true)}, e.Pos) {
				return fb.unitOp(), true
			}
			tmp := fb.newTemp(U64Ty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_finish", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(h, false)}}, Type: U64Ty})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
	}
	if e.Method == "hash" && len(e.Args) == 1 {
		hp := fb.lowerExpr(e.Args[0], nil)
		if ht := hp.Type(); ht != nil && ht.Kind == TyRef && ht.Elem != nil && ht.Elem.Kind == TyRef {
			// `x.hash(&mut state)` with `state: &mut H`.
			hp = Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(hp))}
		}
		if !fb.l.isHasherRef(hp.Type()) {
			fb.fail(e.Pos, "Hash::hash into `%s`, which is not a Hasher", hp.Type())
			return fb.unitOp(), true
		}
		fb.emitHash(base, hp, e.Pos)
		return fb.unitOp(), true
	}
	return Operand{}, false
}

// isHasherRef reports `&mut H` for std's DefaultHasher or a user type
// implementing Hasher.
func (l *lowerer) isHasherRef(t *Type) bool {
	if t == nil || t.Kind != TyRef || t.Elem == nil {
		return false
	}
	h := t.Elem
	if h.Kind == TyHasher {
		return true
	}
	if h.Kind != TyStruct && h.Kind != TyEnum {
		return false
	}
	fn, _, _ := l.lookupTraitMethod(h, "Hasher", "write")
	return fn != nil
}

// hasherWriteIntTy is the integer type of a `Hasher::write_<int>` method.
func hasherWriteIntTy(m string) *Type {
	switch m {
	case "write_u8":
		return U8Ty
	case "write_i8":
		return I8Ty
	case "write_u16":
		return U16Ty
	case "write_i16":
		return I16Ty
	case "write_u32":
		return U32Ty
	case "write_i32":
		return I32Ty
	case "write_u64":
		return U64Ty
	case "write_i64":
		return I64Ty
	case "write_u128":
		return U128Ty
	case "write_i128":
		return I128Ty
	case "write_usize", "write_length_prefix":
		return UsizeTy
	case "write_isize":
		return IsizeTy
	}
	return nil
}

// emitHash hashes the value at place p into the hasher hp (`&mut H`) through
// its Hash glue; false (after failing) when the type's Hash is not native.
func (fb *fnBuilder) emitHash(p Place, hp Operand, pos syntax.Pos) bool {
	name, err := fb.l.ensureHashFn(p.Type, hp.Type().Elem)
	if err != nil {
		fb.fail(pos, "%v", err)
		return false
	}
	next := fb.newBlock()
	fb.terminate(Terminator{
		Kind:   TermCall,
		Callee: name,
		Args:   []Operand{{Kind: OpCopy, Place: fb.refOfPlace(p, false)}, hp},
		Dest:   &Place{Local: fb.newTemp(UnitTy).Local, Type: UnitTy},
		Next:   next,
	})
	fb.cur = next
	return true
}

// ensureHashFn synthesizes `gr_stdhash_<T>(self: &T, state: &mut H)`,
// writing what std's `Hash for T` writes: integers, bool and char as their
// native bytes, str through write_str, sequences with a length prefix,
// tuples and derived structs field by field, Option / Result / derived enums
// with their discriminant (isize, or the repr integer) first. A user
// `impl Hash` is called instead. Into std's DefaultHasher (hty TyHasher) the
// writes are runtime intrinsics; into a user Hasher they call its `write_*`
// methods (or the trait's defaults), as std's impls do.
func (l *lowerer) ensureHashFn(ty, hty *Type) (string, error) {
	native := hty.Kind == TyHasher
	name := "gr_stdhash_" + ty.Mangle()
	if !native {
		name += "__" + hty.Mangle()
	}
	if _, ok := l.fnMap[name]; ok {
		return name, nil
	}
	ptrTy := &Type{Kind: TyRef, Elem: ty}
	hpTy := &Type{Kind: TyRef, Elem: hty, Mut: true}
	mfn := &Function{
		Name:    name,
		Rust:    "hash<" + ty.String() + ">",
		RetType: UnitTy,
		Locals: []Local{
			{ID: 0, Name: "_ret", Type: UnitTy, Mut: true},
			{ID: 1, Name: "_self", Type: ptrTy},
			{ID: 2, Name: "_state", Type: hpTy},
		},
		Params: []LocalID{1, 2},
	}
	// Registered first so recursive types terminate.
	l.fnMap[name] = mfn
	fb := &fnBuilder{
		l:           l,
		fn:          mfn,
		mod:         l.cp.Crate.Root,
		terminated:  map[BlockID]bool{},
		movedLocals: map[LocalID]bool{},
	}
	fb.cur = fb.newBlock()
	self := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: ty}}, Type: ty}
	hp := Operand{Kind: OpCopy, Place: Place{Local: 2, Type: hpTy}}
	var err error
	call := func(m string, args ...Operand) {
		if err != nil {
			return
		}
		fn, st, s := l.lookupTraitMethod(hty, "Hasher", m)
		if fn == nil || fn.Item == nil || fn.Item.Body == nil {
			err = fmt.Errorf("Hasher::%s on `%s`", m, hty)
			return
		}
		self := hp
		fb.emitUserCallOps(fn, st, s, &self, args, UnitTy, syntax.Pos{})
	}
	// writeInt writes an integer, bool or char value of type t.
	writeInt := func(v Operand, t *Type) {
		if native {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_write_val", Elems: []Operand{hp, v}, Type: UnitTy})
			return
		}
		switch t.Kind {
		case TyBool, TyChar:
			ct := U8Ty
			if t.Kind == TyChar {
				ct = U32Ty
			}
			c := fb.newTemp(ct)
			fb.emitAssign(c, Rvalue{Kind: RvCast, Left: v, CastTy: ct, Type: ct})
			call("write_"+ct.Mangle(), Operand{Kind: OpCopy, Place: c})
		default:
			call("write_"+t.Mangle(), v)
		}
	}
	writeLen := func(n Operand) {
		if native {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_write_val", Elems: []Operand{hp, n}, Type: UnitTy})
			return
		}
		call("write_length_prefix", n)
	}
	field := func(base Place, idx int, fname string, ft *Type, pre ...Projection) Place {
		projs := append(append(append([]Projection{}, base.Projs...), pre...), Projection{Kind: ProjField, FieldIdx: idx, FieldName: fname, Type: ft})
		return Place{Local: base.Local, Projs: projs, Type: ft}
	}
	sub := func(p Place) {
		if err == nil && !fb.emitHash(p, hp, syntax.Pos{}) {
			err = fb.err
		}
	}
	switch {
	case ty.IsInt() || ty.Kind == TyBool || ty.Kind == TyChar:
		writeInt(Operand{Kind: OpCopy, Place: self}, ty)
	case ty.Kind == TyUnit || ty.Kind == TyTuple && len(ty.Elems) == 0:
	case ty.Kind == TyStr || ty.Kind == TyString:
		s := fb.coerce(Operand{Kind: OpCopy, Place: self}, StrTy)
		if native {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_write_str", Elems: []Operand{hp, s}, Type: UnitTy})
		} else {
			call("write_str", s)
		}
	case ty.Kind == TyRef || ty.Kind == TyBox || ty.Kind == TyRc:
		sub(fb.derefPlace(self))
	case ty.Kind == TyTuple:
		for i, et := range ty.Elems {
			sub(field(self, i, "", et))
		}
	case (ty.Kind == TySlice || ty.Kind == TyVec || ty.Kind == TyArray) && !ty.Deque:
		sl := Operand{Kind: OpCopy, Place: self}
		if ty.Kind != TySlice {
			sl = fb.placeAsSlice(self, false)
		}
		slP := fb.toPlace(sl)
		n := fb.newTemp(UsizeTy)
		fb.emitAssign(n, Rvalue{Kind: RvLen, Place: slP, Type: UsizeTy})
		writeLen(Operand{Kind: OpCopy, Place: n})
		if et := ty.Elem; native && (et.IsInt() || et.Kind == TyBool || et.Kind == TyChar) {
			// `hash_slice` of integers writes the elements' bytes at once:
			// into SipHash the same stream as one by one.
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_write_raw", Elems: []Operand{hp, {Kind: OpCopy, Place: slP}}, Type: UnitTy})
			break
		} else if !native && et.IsInt() {
			// Integer `hash_slice` is one `write` of the elements' bytes
			// (bool and char hash element by element).
			bytesTy := &Type{Kind: TySlice, Elem: U8Ty}
			bs := Operand{Kind: OpCopy, Place: slP}
			if et.Kind != TyU8 {
				ep := fb.newTemp(&Type{Kind: TyPtr, Elem: et})
				fb.emitAssign(ep, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_as_ptr", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(slP, false)}}, Type: ep.Type})
				bpTy := &Type{Kind: TyPtr, Elem: U8Ty}
				bp := fb.newTemp(bpTy)
				fb.emitAssign(bp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: ep}, CastTy: bpTy, Type: bpTy})
				sz := fb.newTemp(UsizeTy)
				fb.emitAssign(sz, Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_size_of", TyArgs: []*Type{et}, Type: UsizeTy})
				bl := fb.newTemp(UsizeTy)
				fb.emitAssign(bl, Rvalue{Kind: RvBinary, Op: "*", Left: Operand{Kind: OpCopy, Place: n}, Right: Operand{Kind: OpCopy, Place: sz}, Type: UsizeTy})
				bt := fb.newTemp(bytesTy)
				fb.emitAssign(bt, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_from_raw_parts", Elems: []Operand{{Kind: OpCopy, Place: bp}, {Kind: OpCopy, Place: bl}}, Type: bytesTy})
				bs = Operand{Kind: OpCopy, Place: bt}
			}
			call("write", bs)
			break
		}
		idx := fb.newTemp(UsizeTy)
		fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
		condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
		fb.cur = condBB
		cmp := fb.newTemp(BoolTy)
		fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idx}, Right: Operand{Kind: OpCopy, Place: n}, Type: BoolTy})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
		fb.cur = bodyBB
		sub(Place{Local: slP.Local, Projs: append(append([]Projection{}, slP.Projs...), Projection{Kind: ProjIndex, IndexLocal: idx.Local, Type: ty.Elem}), Type: ty.Elem})
		nxt := fb.newTemp(UsizeTy)
		fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
		fb.cur = exitBB
	case ty.Kind == TyOption || ty.Kind == TyResult:
		// derive(Hash) on Option / Result: the isize discriminant (None /
		// Ok = 0), then the payload.
		intr, first := "option_is_some", int64(1)
		if ty.Kind == TyResult {
			intr, first = "result_is_ok", 0
		}
		cond := fb.newTemp(BoolTy)
		fb.emitAssign(cond, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(self, false)}}, Type: BoolTy})
		aBB, bBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cond}, Targets: []SwitchTarget{{Value: 1, Target: aBB}}, Otherwise: bBB})
		fb.cur = aBB // Some / Ok
		writeInt(fb.intOp(first, IsizeTy), IsizeTy)
		if ty.Kind == TyOption {
			sub(field(self, 0, "val", ty.Elem))
		} else {
			sub(field(self, 0, "ok", ty.Ok))
		}
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = bBB // None / Err
		writeInt(fb.intOp(1-first, IsizeTy), IsizeTy)
		if ty.Kind == TyResult {
			sub(field(self, 1, "err", ty.Err))
		}
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = joinBB
	case ty.Kind == TyStruct || ty.Kind == TyEnum:
		if fn, st, s := l.lookupTraitMethod(ty, "Hash", "hash"); fn != nil && fn.Item != nil && fn.Item.Body != nil {
			selfArg := Operand{Kind: OpCopy, Place: Place{Local: 1, Type: ptrTy}}
			fb.emitUserCallOps(fn, st, s, &selfArg, []Operand{hp}, UnitTy, syntax.Pos{})
			err = fb.err
			break
		}
		if ty.Kind == TyStruct {
			sd := l.structMap[ty.Name]
			if sd == nil {
				err = fmt.Errorf("Hash for `%s` natively", ty)
				break
			}
			for i, f := range sd.Fields {
				sub(field(self, i, f.Name, f.Type))
			}
			break
		}
		en := l.enumMap[ty.Name]
		if en == nil {
			err = fmt.Errorf("Hash for `%s` natively", ty)
			break
		}
		if len(en.Variants) == 0 {
			break
		}
		disc := fb.newTemp(I64Ty)
		fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: self, Type: I64Ty})
		if len(en.Variants) > 1 {
			dt := IsizeTy
			if en.ReprInt != nil {
				dt = en.ReprInt
			}
			dv := fb.newTemp(dt)
			fb.emitAssign(dv, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: disc}, CastTy: dt, Type: dt})
			writeInt(Operand{Kind: OpCopy, Place: dv}, dt)
		}
		exitBB := fb.newBlock()
		var targets []SwitchTarget
		var bbs []BlockID
		for vi, v := range en.Variants {
			bb := fb.newBlock()
			bbs = append(bbs, bb)
			if vi < len(en.Variants)-1 {
				targets = append(targets, SwitchTarget{Value: v.Disc, Target: bb})
			}
		}
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: targets, Otherwise: bbs[len(bbs)-1]})
		for vi, v := range en.Variants {
			fb.cur = bbs[vi]
			for fi, f := range v.Fields {
				sub(field(self, fi, f.Name, f.Type, Projection{Kind: ProjDowncast, VariantIdx: vi, Type: ty}))
			}
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
		}
		fb.cur = exitBB
	default:
		err = fmt.Errorf("Hash for `%s` natively", ty)
	}
	if err == nil && fb.err != nil {
		err = fb.err
	}
	if err != nil {
		delete(l.fnMap, name)
		return "", err
	}
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermReturn})
	}
	l.prog.Functions = append(l.prog.Functions, mfn)
	return name, nil
}
