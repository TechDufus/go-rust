package mir

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

func (fb *fnBuilder) lowerExpr(e syntax.Expr, want *Type) Operand {
	if e == nil || fb.err != nil {
		return fb.unitOp()
	}
	switch x := e.(type) {
	case *syntax.ParenExpr:
		return fb.lowerExpr(x.X, want)

	case *syntax.LitExpr:
		return fb.lowerLitExpr(x, want)

	case *syntax.PathExpr:
		return fb.lowerPathExpr(x, want)

	case *syntax.BlockExpr:
		if x.Async {
			return fb.lowerAsyncBlock(x, want)
		}
		if x.Label != "" {
			return fb.lowerLabeledBlock(x, want)
		}
		return fb.lowerBlock(x, want)

	case *syntax.AwaitExpr:
		return fb.lowerAwait(x, want)

	case *syntax.UnaryExpr:
		if x.Op == "*" {
			p := fb.lowerPlace(x.X)
			if p.Type != nil && (p.Type.Kind == TyRef || p.Type.Kind == TyPtr || p.Type.Kind == TyBox || p.Type.Kind == TyRc || p.Type.Kind == TyMutexGuard || p.Type.Kind == TyRwGuard) {
				dp := Place{
					Local: p.Local,
					Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjDeref, Type: p.Type.Elem}),
					Type:  p.Type.Elem,
				}
				return Operand{Kind: OpCopy, Place: dp}
			}
			// Custom Deref trait on user struct/enum
			if fn, st, sub := fb.l.lookupTraitMethod(p.Type, "Deref", "deref"); fn != nil {
				selfArg := Operand{Kind: OpCopy, Place: fb.refOfPlace(p, false)}
				res := fb.emitUserCall(fn, st, sub, &selfArg, nil, nil, x.Pos)
				if res.Type() != nil && res.Type().Kind == TyRef {
					dp := fb.derefPlace(fb.toPlace(res))
					return Operand{Kind: OpCopy, Place: dp}
				}
				return res
			}
			return Operand{Kind: OpCopy, Place: p}
		}
		v := fb.lowerExpr(x.X, want)
		if x.Op == "-" && v.Kind == OpConst && (v.Const.Kind == ConstInt || v.Const.Kind == ConstUint) && v.Type() != nil && v.Type().Kind == TyI128 {
			if lit, ok := unwrapParens(x.X).(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt {
				// `-170141183460469231731687303715884105728i128` is i128::MIN:
				// negating the literal 2^127 in C would overflow.
				if n, ok := parseBigIntLit(lit.Text); ok {
					return Operand{Kind: OpConst, Const: const128(n.Neg(n), v.Type())}
				}
			}
		}
		if v.Type() != nil && v.Type().Kind == TyRef && (v.Type().Elem.IsNumeric() || v.Type().Elem.Kind == TyBool) {
			v = fb.coerce(v, v.Type().Elem)
		}
		// Overloaded unary Neg (-) / Not (!)
		if v.Type() != nil && !v.Type().IsNumeric() && v.Type().Kind != TyBool {
			tName, mName := "", ""
			if x.Op == "-" {
				tName, mName = "Neg", "neg"
			} else if x.Op == "!" {
				tName, mName = "Not", "not"
			}
			if tName != "" {
				if fn, st, sub := fb.l.lookupTraitMethod(v.Type(), tName, mName); fn != nil {
					return fb.emitUserCall(fn, st, sub, &v, nil, want, x.Pos)
				}
			}
		}
		tmp := fb.newTemp(v.Type())
		fb.emitAssign(tmp, Rvalue{Kind: RvUnary, Op: x.Op, Left: v, Type: v.Type()})
		return Operand{Kind: OpCopy, Place: tmp}

	case *syntax.RefExpr:
		extend := fb.extendRefTemp || fb.extendedRefs[x]
		fb.extendRefTemp = false
		// &s[lo..hi] or &mut s[lo..hi] -> slice!
		if ix, ok := x.X.(*syntax.IndexExpr); ok {
			if rng, ok2 := ix.Index.(*syntax.RangeExpr); ok2 {
				fb.extendRefTemp = extend
				return fb.lowerSliceWant(ix.X, rng, x.Mut, want)
			}
		}
		// `&(42,).0` returned as `&'static u32`: rustc promotes a borrowed
		// constant rvalue to a static. Done when the pointee type is known
		// and sized, so the static's type is final.
		if !x.Mut && !x.Raw && !fb.inStaticInit && want != nil && fb.isPromotableExpr(x.X) {
			var pointee *Type
			switch {
			case want.Kind == TyRef && want.Elem != nil && want.Elem.Kind != TySlice && want.Elem.Kind != TyStr && want.Elem.Kind != TyDynTrait:
				pointee = want.Elem
			case want.Kind == TySlice && want.Elem != nil:
				// `&["Sun", "Mon"]` returned as `&'static [&str]`.
				if arr, isArr := unwrapParens(x.X).(*syntax.ArrayExpr); isArr {
					pointee = &Type{Kind: TyArray, Elem: want.Elem, Len: int64(len(arr.Elems))}
				}
			}
			if pointee != nil {
				if op, ok := fb.promoteRef(x.X, pointee); ok {
					return fb.coerce(op, want)
				}
			}
		}
		// `&7u8` borrows a promoted constant: equal literals share one static.
		if !x.Mut && !x.Raw && !fb.inStaticInit && fb.promotedRootExpr == nil {
			if lit, ok := unwrapParens(x.X).(*syntax.LitExpr); ok && lit.Suffix != "" && lit.Kind != syntax.LitStr && lit.Kind != syntax.LitByteStr && lit.Kind != syntax.LitCStr {
				if pt := primTypeByName(lit.Suffix); pt != nil {
					if op, ok := fb.promoteRef(x.X, pt); ok {
						if want != nil && want.Kind == TyRef {
							op = fb.coerce(op, want)
						}
						return op
					}
				}
			}
		}
		if !x.Mut && !x.Raw && !fb.inStaticInit && fb.promotedRootExpr == nil {
			if cp, ok := fb.promoteConstPlace(x.X); ok {
				rt := &Type{Kind: TyRef, Elem: cp.Type}
				tmp := fb.newTemp(rt)
				fb.emitAssign(tmp, Rvalue{Kind: RvRef, Place: cp, Type: rt})
				op := Operand{Kind: OpCopy, Place: tmp}
				if want != nil {
					op = fb.coerce(op, want)
				}
				return op
			}
		}
		// Propagate expected element/pointee type into rvalue operands like `&[1, 2, 3]` or `&42`.
		var p Place
		isRvalue := false
		switch inner := unwrapParens(x.X).(type) {
		case *syntax.PathExpr:
			if len(inner.Path.Segments) == 1 && inner.Path.Segments[0].Name == "None" {
				isRvalue = true
			} else {
				p = fb.lowerPlace(x.X)
			}
		case *syntax.FieldExpr, *syntax.IndexExpr:
			if x.Mut {
				p = fb.lowerMutPlace(x.X)
			} else {
				p = fb.lowerPlace(x.X)
			}
			// `let r = &(NoisyDrop(..), 0).1;`: the borrowed field's whole
			// temporary is extended.
			if extend && !fb.termSet(fb.cur) && placeRootIsRvalue(x.X) && int(p.Local) < len(fb.fn.Locals) && fb.fn.Locals[p.Local].Name == "" && !hasDerefProj(p) {
				delete(fb.constTemps, p.Local)
				fb.holdTempExt(Operand{Kind: OpCopy, Place: Place{Local: p.Local, Type: fb.fn.Locals[p.Local].Type}})
			}
		case *syntax.UnaryExpr:
			if inner.Op == "*" {
				// `&*(p as *const _)` wanted as `&T`: the cast's `_` is T.
				if ce, ok2 := unwrapParens(inner.X).(*syntax.CastExpr); ok2 && want != nil && want.Kind == TyRef && want.Elem != nil {
					if pt, ok3 := ce.Type.(*syntax.PtrType); ok3 {
						if _, isInf := pt.Elem.(*syntax.InferType); isInf {
							ptr := fb.lowerExpr(ce, &Type{Kind: TyPtr, Elem: want.Elem, Mut: want.Mut})
							if ptr.Type() != nil && ptr.Type().Kind == TyPtr {
								p = fb.derefPlace(fb.toPlace(ptr))
								break
							}
						}
					}
				}
				if want != nil && want.Kind == TyRef && want.Elem != nil && want.Elem.IsInt() && !TypeEq(want.Elem, I32Ty) {
					if pe, ok2 := unwrapParens(inner.X).(*syntax.PathExpr); ok2 && len(pe.Path.Segments) == 1 {
						if lid, found := fb.lookupLocal(pe.Path.Segments[0].Name); found {
							lt := fb.fn.Locals[lid].Type
							if lt != nil && lt.Kind == TyBox && lt.Elem != nil && lt.Elem.Kind == TyI32 {
								fb.refineLocalType(lid, &Type{Kind: TyBox, Elem: want.Elem})
							}
						}
					}
				}
				// `&*s` with `s: String` / `s: Vec<T>` derefs to `str` / `[T]`, so the
				// reference is `&str` / `&[T]` (inner place is pure: a path or field chain).
				switch unwrapParens(inner.X).(type) {
				case *syntax.PathExpr, *syntax.FieldExpr:
					ip := fb.lowerPlace(inner.X)
					if ip.Type != nil && ip.Type.Kind == TyString {
						return fb.coerce(Operand{Kind: OpCopy, Place: ip}, StrTy)
					}
					if ip.Type != nil && ip.Type.Kind == TyVec {
						return fb.coerce(Operand{Kind: OpCopy, Place: ip}, &Type{Kind: TySlice, Elem: ip.Type.Elem, Mut: x.Mut})
					}
					// `&*s` with `s: &str` / `&[T]` (fat values in MIR): a reborrow.
					if ip.Type != nil && (ip.Type.Kind == TyStr || (ip.Type.Kind == TySlice && !ip.Type.FatPtr)) {
						return Operand{Kind: OpCopy, Place: ip}
					}
				}
				// `&**xs` with `xs: &Vec<T>` / `&String` (`ref xs` bindings):
				// the double deref reaches `[T]` / `str`.
				if u, ok := unwrapParens(inner.X).(*syntax.UnaryExpr); ok && u.Op == "*" {
					switch unwrapParens(u.X).(type) {
					case *syntax.PathExpr, *syntax.FieldExpr:
						if rt := fb.syntacticExprType(u.X); rt != nil && (rt.Kind == TyRef || rt.Kind == TyBox) && rt.Elem != nil && (rt.Elem.Kind == TyVec || rt.Elem.Kind == TyString) {
							ip := fb.derefPlace(fb.lowerPlace(u.X))
							if ip.Type != nil && ip.Type.Kind == TyString {
								return fb.coerce(Operand{Kind: OpCopy, Place: ip}, StrTy)
							}
							if ip.Type != nil && ip.Type.Kind == TyVec {
								return fb.coerce(Operand{Kind: OpCopy, Place: ip}, &Type{Kind: TySlice, Elem: ip.Type.Elem, Mut: x.Mut})
							}
						}
					}
				}
				if x.Mut {
					p = fb.lowerMutPlace(x.X)
				} else {
					p = fb.lowerPlace(x.X)
				}
			} else {
				isRvalue = true
			}
		default:
			isRvalue = true
		}
		if isRvalue {
			var innerWant *Type
			if want != nil {
				switch want.Kind {
				case TySlice:
					innerWant = &Type{Kind: TyArray, Elem: want.Elem}
				case TyRef, TyPtr:
					innerWant = want.Elem
				case TyDynTrait:
					// `&|a, b| ..` passed as `&dyn Fn(A, B) -> R` (MIR's
					// `&dyn` is the fat pointer itself): the closure takes
					// its parameter types from the trait's signature; a call
					// returning `impl Fn(..)` infers its generics from it.
					switch unwrapParens(x.X).(type) {
					case *syntax.ClosureExpr:
						innerWant = want
					case *syntax.CallExpr:
						if def := fb.l.dynMap[want.Name]; def != nil && (def.Trait == "Fn" || def.Trait == "FnMut" || def.Trait == "FnOnce") {
							innerWant = want
						}
					}
				}
			}
			if _, nested := unwrapParens(x.X).(*syntax.RefExpr); nested {
				// `let r = &&tmp;`: the inner borrow's temporary is extended too.
				fb.extendRefTemp = extend
			}
			v := fb.lowerExpr(x.X, innerWant)
			fb.extendRefTemp = false
			// `&(a as i32)` with a: i32: the cast is a new value, not a's place.
			if _, isCast := unwrapParens(x.X).(*syntax.CastExpr); isCast && v.Kind == OpCopy && v.Type() != nil {
				t := fb.newTemp(v.Type())
				fb.emitAssign(t, Rvalue{Kind: RvUse, Left: v, Type: v.Type()})
				v = Operand{Kind: OpCopy, Place: t}
			}
			p = fb.toPlace(v)
			if !fb.termSet(fb.cur) && len(p.Projs) == 0 {
				if extend {
					// `let r = &[D(1), D(2)];`: the temporary lives (and drops)
					// with the binding's scope.
					fb.holdTempExt(Operand{Kind: OpCopy, Place: p})
				} else if !x.Raw && isOwnedRvalue(x.X) {
					// `f(&D(1));` / `for _ in &[D(1)] {}`: dropped at the end
					// of the statement.
					fb.markStmtTemp(p.Local)
				}
			}
		}
		if x.Raw {
			pt := &Type{Kind: TyPtr, Elem: p.Type, Mut: x.Mut}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvAddrOf, Place: p, Mut: x.Mut, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		rt := &Type{Kind: TyRef, Elem: p.Type, Mut: x.Mut}
		var op Operand
		if fb.inStaticInit && isRvalue {
			// Promote static rvalue reference onto the heap so `'static` pointers never dangle.
			bt := &Type{Kind: TyBox, Elem: p.Type}
			boxTmp := fb.newTemp(bt)
			fb.emitAssign(boxTmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "box_new", Elems: []Operand{{Kind: OpCopy, Place: p}}, Type: bt})
			refTmp := fb.newTemp(rt)
			fb.emitAssign(refTmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: boxTmp}, CastTy: rt, Type: rt})
			op = Operand{Kind: OpCopy, Place: refTmp}
		} else {
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvRef, Place: p, Mut: x.Mut, Type: rt})
			op = Operand{Kind: OpCopy, Place: tmp}
		}
		if want != nil {
			op = fb.coerce(op, want)
		}
		// A reference is never a raw pointer: `&*(p as *const [T])` is a
		// plain slice again.
		return fb.plainSlice(op)

	case *syntax.BinaryExpr:
		return fb.lowerBinary(x, want)

	case *syntax.AssignExpr:
		return fb.lowerAssign(x)

	case *syntax.CastExpr:
		v := fb.lowerExpr(x.X, fb.castOperandHint(x))
		var toTy *Type
		if containsInfer(x.Type) {
			// Handle `x as &[_]` / `x as &mut [_]` / `x as *const _` / `x as *mut _`
			switch tx := x.Type.(type) {
			case *syntax.RefType:
				if _, isSl := tx.Elem.(*syntax.SliceType); isSl {
					var elem *Type
					vt := v.Type()
					if vt != nil && vt.Kind == TyRef {
						vt = vt.Elem
					}
					if vt != nil && (vt.Kind == TySlice || vt.Kind == TyArray || vt.Kind == TyVec) {
						elem = vt.Elem
					}
					if elem != nil {
						toTy = &Type{Kind: TySlice, Elem: elem, Mut: tx.Mut}
					}
				}
			case *syntax.InferType:
				if want != nil && want.Kind != TyUnit && want.Kind != TyNever {
					toTy = want
				} else {
					toTy = v.Type()
				}
			case *syntax.PtrType:
				vt := v.Type()
				if at, isArr := tx.Elem.(*syntax.ArrayType); isArr {
					elem := U8Ty
					if _, isInf := at.Elem.(*syntax.InferType); isInf {
						if vt != nil && (vt.Kind == TySlice || vt.Kind == TyPtr || vt.Kind == TyRef || vt.Kind == TyArray) && vt.Elem != nil {
							elem = vt.Elem
						}
					} else {
						elem = fb.l.resolveType(at.Elem, fb.mod, fb.selfTy, fb.tyArgs)
					}
					n, _ := fb.l.evalConstInt(at.Len, fb.mod, fb.selfTy, fb.tyArgs)
					toTy = &Type{Kind: TyPtr, Elem: &Type{Kind: TyArray, Elem: elem, Len: n}, Mut: tx.Mut}
				} else if _, isInf := tx.Elem.(*syntax.InferType); isInf && want != nil && want.Kind == TyPtr && want.Elem != nil && (want.Elem.Kind != TyUnit || want.RawPtr) {
					// `p as *const _` passed where `*const T` is expected: `_` is T,
					// also a written `*mut ()` (tokio's vtable `try_read_output`).
					toTy = &Type{Kind: TyPtr, Elem: want.Elem, Mut: tx.Mut}
				} else if it := fb.l.inferredExpr(fb.def, x, fb.tyArgs); isInf && it != nil && it.Kind == TyPtr && it.Elem != nil && it.Elem.Kind != TyUnit {
					// `let p = v.as_ptr() as *const _;` then `&*p` returned as
					// `&[i32; N]`: the checker fixed `_` from that later use.
					toTy = &Type{Kind: TyPtr, Elem: it.Elem, Mut: tx.Mut}
				} else if vt != nil && vt.Kind == TySlice {
					toTy = &Type{Kind: TySlice, Elem: vt.Elem, Mut: tx.Mut, FatPtr: true}
				} else if vt != nil && vt.Kind == TyStr {
					toTy = StrTy
				} else if vt != nil && vt.Kind == TyDynTrait {
					cp := *vt
					cp.Mut = tx.Mut
					toTy = &cp
				} else if vt != nil && (vt.Kind == TyRef || vt.Kind == TyPtr || vt.Kind == TyBox) {
					toTy = &Type{Kind: TyPtr, Elem: vt.Elem, Mut: tx.Mut}
				}
			}
		}
		if toTy == nil {
			toTy = fb.l.resolveType(x.Type, fb.mod, fb.selfTy, fb.tyArgs)
		}
		if toTy != nil && toTy.Kind == TySlice {
			if v.Type() != nil && v.Type().Kind == TySlice && !TypeEq(v.Type().Elem, toTy.Elem) {
				tmp := fb.newTemp(toTy)
				fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: v, CastTy: toTy, Type: toTy})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			if v.Type() != nil && v.Type().Kind == TySlice && v.Type().FatPtr != toTy.FatPtr {
				return fb.retypeSlice(v, toTy.FatPtr)
			}
			return fb.coerce(v, toTy)
		}
		if toTy != nil && toTy.Kind == TyStr {
			// `self as *const Self` with `self: &str` (`impl .. for str`): MIR
			// holds that reference as a pointer to the fat str, which is the
			// raw pointer's value.
			if vt := v.Type(); vt != nil && vt.Kind == TyRef && vt.Elem != nil && vt.Elem.Kind == TyStr {
				return Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(v))}
			}
		}
		if toTy != nil && toTy.Kind == TyDynTrait {
			return fb.coerceToDynTrait(v, toTy)
		}
		// `&Holder([..]) as &Holder<[T]>`: an unsizing cast is the coercion.
		if toTy != nil && (toTy.Kind == TyRef || toTy.Kind == TyBox) && toTy.Elem != nil && toTy.Elem.Kind == TyStruct && fb.l.hasUnsizedTail(toTy.Elem) {
			if vt := v.Type(); vt != nil && vt.Kind == toTy.Kind && vt.Elem != nil && vt.Elem.Kind == TyStruct && !TypeEq(vt.Elem, toTy.Elem) {
				return fb.coerce(v, toTy)
			}
		}
		if toTy != nil && TypeEq(v.Type(), toTy) {
			return v
		}
		if toTy != nil && toTy.Kind == TyPtr {
			if op, ok := fb.wrapSliceNewtype(v, toTy); ok {
				return op
			}
		}
		if toTy != nil && toTy.Kind == TyPtr && toTy.Elem != nil {
			// `&ZST as *const T`: a reference to a zero-sized value is the
			// type's alignment (rustc gives it no storage).
			if re, isRef := unwrapParens(x.X).(*syntax.RefExpr); isRef && !re.Raw {
				if vt := v.Type(); vt != nil && vt.Kind == TyRef && vt.Elem != nil && !vt.FatPtr {
					if size, align, ok := fb.l.rustSizeAlign(vt.Elem); ok && size == 0 {
						tmp := fb.newTemp(toTy)
						fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: fb.intOp(int64(align), UsizeTy), CastTy: toTy, Type: toTy})
						return Operand{Kind: OpCopy, Place: tmp}
					}
				}
			}
		}
		tmp := fb.newTemp(toTy)
		fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: v, CastTy: toTy, Type: toTy})
		return Operand{Kind: OpCopy, Place: tmp}

	case *syntax.TupleExpr:
		if len(x.Elems) == 0 {
			return fb.unitOp()
		}
		ops := make([]Operand, len(x.Elems))
		tys := make([]*Type, len(x.Elems))
		for i, el := range x.Elems {
			var ew *Type
			if want != nil && want.Kind == TyTuple && i < len(want.Elems) {
				ew = want.Elems[i]
			}
			ops[i] = fb.lowerExpr(el, ew)
			if fb.termSet(fb.cur) {
				return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
			}
			if ew != nil {
				ops[i] = fb.coerce(ops[i], ew)
			}
			fb.holdTemp(ops[i])
			tys[i] = ops[i].Type()
		}
		fb.releaseTemps(ops)
		tt := &Type{Kind: TyTuple, Elems: tys}
		tmp := fb.newTemp(tt)
		fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: ops, Type: tt})
		return Operand{Kind: OpCopy, Place: tmp}

	case *syntax.ArrayExpr:
		var ew *Type
		if want != nil && (want.Kind == TyArray || want.Kind == TySlice) {
			ew = want.Elem
		}
		ops := make([]Operand, len(x.Elems))
		held := make([]Operand, 0, len(x.Elems))
		if ew == nil {
			for i, el := range x.Elems {
				elWant := ew
				if isDefaultGenericTy(elWant) {
					// A `None` / `vec![]` placeholder does not type the rest.
					elWant = nil
				}
				ops[i] = fb.lowerExpr(el, elWant)
				if fb.termSet(fb.cur) {
					// `[a, { break; }, c]`: the rest is never evaluated; the
					// elements already built are dropped by the exit.
					return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
				}
				fb.holdTemp(ops[i])
				held = append(held, ops[i])
				if t := ops[i].Type(); (ew == nil || (isDefaultGenericTy(ew) && !isDefaultGenericTy(t) && t.Kind == ew.Kind)) && t != nil && t.Kind != TyNever {
					if le, isLit := unwrapParens(el).(*syntax.LitExpr); isLit && (le.Kind == syntax.LitInt || le.Kind == syntax.LitFloat) && le.Suffix == "" {
						continue
					}
					ew = t
				}
			}
			if ew == nil && len(ops) > 0 && ops[0].Type() != nil {
				ew = ops[0].Type()
			}
			if ew != nil && ew.Kind == TyResult {
				// `[Ok(2), Err(3)]`: Ok and Err each leave the other side a
				// placeholder; the elements together give the type.
				for i := range ops {
					if t := ops[i].Type(); t != nil && t.Kind == TyResult {
						if r := refineMergedType(ew, t); r != nil {
							ew = r
						}
					}
				}
			}
			if ew != nil {
				for i := range ops {
					if t := ops[i].Type(); t != nil && !TypeEq(t, ew) && (isDefaultGenericTy(t) || t.Kind == TyResult) && t.Kind == ew.Kind && ops[i].Kind != OpConst && len(ops[i].Place.Projs) == 0 {
						// `[None, Some(s)]`: the earlier placeholder takes the type.
						fb.retypeLocalEverywhere(ops[i].Place.Local, ew)
						ops[i].Place.Type = ew
					}
					ops[i] = fb.coerce(ops[i], ew)
				}
			}
		} else {
			for i, el := range x.Elems {
				ops[i] = fb.coerce(fb.lowerExpr(el, ew), ew)
				if fb.termSet(fb.cur) {
					return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
				}
				fb.holdTemp(ops[i])
				held = append(held, ops[i])
			}
		}
		fb.releaseTemps(held)
		if ew == nil {
			ew = I32Ty
		}
		at := &Type{Kind: TyArray, Elem: ew, Len: int64(len(ops))}
		tmp := fb.newTemp(at)
		fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggArray, Elems: ops, Type: at})
		return Operand{Kind: OpCopy, Place: tmp}

	case *syntax.ArrayRepeatExpr:
		var ew *Type
		if want != nil && (want.Kind == TyArray || want.Kind == TySlice) {
			ew = want.Elem
		}
		el := fb.lowerExpr(x.Elem, ew)
		if ew != nil {
			el = fb.coerce(el, ew)
		}
		var n int64
		if _, infer := unwrapParens(x.Len).(*syntax.UnderscoreExpr); infer {
			// `[2; _]`: the length is the wanted array's, else the one the
			// checker fixed from a later use (`[1u8; _] == [1, 1, 1]`).
			if want != nil && want.Kind == TyArray && want.Len > 0 {
				n = want.Len
			} else if t := fb.l.inferredExpr(fb.def, x, fb.tyArgs); t != nil && t.Kind == TyArray && t.Len >= 0 {
				n = t.Len
			}
		} else if pe, ok := unwrapParens(x.Len).(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && fb.constArgs != nil {
			if cv, ok2 := fb.constArgs[pe.Path.Segments[0].Name]; ok2 {
				n = cv
			} else {
				n, _ = fb.l.evalConstInt(x.Len, fb.mod, fb.selfTy, fb.tyArgs)
			}
		} else {
			n, _ = fb.l.evalConstInt(x.Len, fb.mod, fb.selfTy, fb.tyArgs)
		}
		at := &Type{Kind: TyArray, Elem: el.Type(), Len: n}
		tmp := fb.newTemp(at)
		fb.emitAssign(tmp, Rvalue{Kind: RvRepeat, Left: el, RepeatLen: n, Type: at})
		return Operand{Kind: OpCopy, Place: tmp}

	case *syntax.StructExpr:
		return fb.lowerStructExpr(x, want)

	case *syntax.FieldExpr:
		p := fb.lowerPlace(x)
		return Operand{Kind: OpCopy, Place: p}

	case *syntax.IndexExpr:
		if rng, ok := x.Index.(*syntax.RangeExpr); ok {
			return fb.lowerSlice(x.X, rng, false)
		}
		return fb.lowerIndexRead(x)

	case *syntax.RangeExpr:
		return fb.lowerRangeExpr(x, want)

	case *syntax.IfExpr:
		return fb.lowerIf(x, want)

	case *syntax.MatchExpr:
		return fb.lowerMatch(x, want)

	case *syntax.WhileExpr:
		return fb.lowerWhile(x)

	case *syntax.LoopExpr:
		return fb.lowerLoop(x, want)

	case *syntax.ForExpr:
		return fb.lowerFor(x)

	case *syntax.ReturnExpr:
		if len(fb.closureRets) > 0 {
			ct := fb.closureRets[len(fb.closureRets)-1]
			if x.X != nil {
				w := ct.retTy
				if w == nil || fb.l.holdsPlaceholder(w, 0) || tupleHasNilElem(w) {
					// `return Ready(None)` before the `Ready(Some(out))` that
					// fixes T (tokio's current_thread block_on): the checker
					// typed the value with every return in view; else the value
					// keeps its own type and the merge refines the placeholder.
					w = fb.l.inferredExpr(fb.def, x.X, fb.tyArgs)
				}
				v := fb.lowerExpr(x.X, w)
				fb.markMoved(v)
				fb.emitClosureReturnVal(ct, v)
			}
			fb.dropGuardTemps(0)
			fb.emitScopeDropsFrom(ct.scopeDepth)
			fb.terminate(Terminator{Kind: TermGoto, Target: ct.retBB})
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
		}
		if x.X != nil {
			v := fb.lowerExpr(x.X, fb.fn.RetType)
			fb.markMoved(v)
			v = fb.coerce(v, fb.fn.RetType)
			fb.emitAssign(Place{Local: 0, Type: fb.fn.RetType}, Rvalue{Kind: RvUse, Left: v, Type: fb.fn.RetType})
		}
		fb.dropInFlightStmtTemps(true)
		fb.dropGuardTemps(0)
		fb.emitScopeDropsFrom(0)
		fb.terminate(Terminator{Kind: TermReturn})
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}

	case *syntax.BreakExpr:
		lt := fb.findLoop(x.Label)
		if lt == nil {
			fb.fail(x.Pos, "break outside loop")
			return fb.unitOp()
		}
		keep := LocalID(-1)
		if x.X != nil && lt.breakPlace != nil {
			v := fb.lowerExpr(x.X, lt.breakPlace.Type)
			if lt.breakPlace.Type == nil || lt.breakPlace.Type.Kind == TyUnit {
				lt.breakPlace.Type = v.Type()
				fb.fn.Locals[lt.breakPlace.Local].Type = v.Type()
			}
			v = fb.coerce(v, lt.breakPlace.Type)
			if v.Kind == OpCopy && len(v.Place.Projs) == 0 {
				// `break s`: s moves out, so the scope drops below skip it.
				keep = v.Place.Local
			}
			fb.emitAssign(*lt.breakPlace, Rvalue{Kind: RvUse, Left: v, Type: lt.breakPlace.Type})
		}
		fb.dropGuardTemps(0)
		fb.emitScopeDropsExcept(lt.dropDepth, keep)
		fb.terminate(Terminator{Kind: TermGoto, Target: lt.breakBB})
		// Re-found: lowering the value may have grown fb.loops under lt.
		fb.findLoop(x.Label).broke = true
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}

	case *syntax.ContinueExpr:
		lt := fb.findLoop(x.Label)
		if lt == nil {
			fb.fail(x.Pos, "continue outside loop")
			return fb.unitOp()
		}
		fb.dropGuardTemps(0)
		fb.emitScopeDropsFrom(lt.dropDepth)
		fb.terminate(Terminator{Kind: TermGoto, Target: lt.continueBB})
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}

	case *syntax.TryExpr:
		return fb.lowerTry(x, want)

	case *syntax.CallExpr:
		return fb.lowerCall(x, want)

	case *syntax.MethodCallExpr:
		return fb.lowerMethodCall(x, want)

	case *syntax.MacroExpr:
		if bname := fb.l.cp.BuiltinMacroName(x.Mac, fb.mod); bname != "" {
			return fb.lowerBuiltinMacro(bname, x.Mac, want)
		}
		exp := fb.l.cp.ExpandExprMacro(x.Mac, fb.mod)
		return fb.lowerExpr(exp, want)

	case *syntax.FormatArgsExpr:
		return fb.lowerFormatArgs(x)

	case *syntax.BuiltinExpr:
		switch x.Name {
		case "print":
			s := fb.lowerFormatArgs(x.Fmt)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "print_str", Elems: []Operand{s}, Type: UnitTy})
			return fb.unitOp()
		case "eprint":
			s := fb.lowerFormatArgs(x.Fmt)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "eprint_str", Elems: []Operand{s}, Type: UnitTy})
			return fb.unitOp()
		case "format":
			return fb.lowerFormatArgs(x.Fmt)
		case "panic":
			var msg Operand
			static := false
			switch {
			case x.Fmt != nil:
				msg = fb.coerce(fb.lowerFormatArgs(x.Fmt), StrTy)
				static = len(x.Fmt.Args) == 0
			case x.Text != "":
				msg = fb.strOp(x.Text) // `unreachable!()`: "internal error: entered unreachable code"
				static = true
			default:
				msg = fb.strOp("explicit panic")
				static = true
			}
			fb.terminate(Terminator{Kind: TermPanic, PanicMsg: msg, PanicStatic: static})
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
		case "assert", "assert_cmp":
			if ds := desugarAssert(x); ds != nil {
				if x.Name == "assert_cmp" {
					return fb.lowerAssertCmp(x, ds.(*syntax.BlockExpr))
				}
				return fb.lowerExpr(ds, UnitTy)
			}
		case "some", "none":
			// `option_env!("X")`: Option<&'static str>.
			ot := &Type{Kind: TyOption, Elem: StrTy}
			tmp := fb.newTemp(ot)
			if x.Name == "some" && len(x.Args) == 1 {
				v := fb.coerce(fb.lowerExpr(x.Args[0], StrTy), StrTy)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{v}, Type: ot})
			} else {
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			}
			return Operand{Kind: OpCopy, Place: tmp}
		}
		return fb.unitOp()

	case *syntax.ClosureExpr:
		if x.Async {
			fb.fail(x.Pos, "async closures are unsupported in MIR")
			return fb.unitOp()
		}
		return fb.lowerCapturingClosure(x, want)

	default:
		fb.fail(e.ExprPos(), "unsupported expression %T in MIR lowering", e)
		return fb.unitOp()
	}
}

// parseBigIntLit parses a Rust integer literal (no suffix) of any width.
func parseBigIntLit(text string) (*big.Int, bool) {
	s := strings.ReplaceAll(text, "_", "")
	base := 10
	switch {
	case strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X"):
		base = 16
		s = s[2:]
	case strings.HasPrefix(s, "0o") || strings.HasPrefix(s, "0O"):
		base = 8
		s = s[2:]
	case strings.HasPrefix(s, "0b") || strings.HasPrefix(s, "0B"):
		base = 2
		s = s[2:]
	}
	v, ok := new(big.Int).SetString(s, base)
	return v, ok && v.Sign() >= 0
}

func (fb *fnBuilder) lowerLitExpr(x *syntax.LitExpr, want *Type) Operand {
	switch x.Kind {
	case syntax.LitBool:
		return fb.boolOp(x.Bool)
	case syntax.LitChar:
		r, _ := utf8.DecodeRuneInString(x.Val)
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstChar, Type: CharTy, Char: r}}
	case syntax.LitByte:
		var b byte
		if len(x.Val) > 0 {
			b = x.Val[0]
		}
		return fb.intOp(int64(b), U8Ty)
	case syntax.LitInt:
		s, u, ty := parseIntLit(x.Text+x.Suffix, want)
		if ty.Kind == TyU128 || ty.Kind == TyI128 {
			if v, ok := parseBigIntLit(x.Text); ok {
				return Operand{Kind: OpConst, Const: const128(v, ty)}
			}
		}
		// An overflowing literal (`0xca7f000d_i32`, `9223372036854775808i32`)
		// wraps to the type's width, as rustc does (overflowing_literals).
		// Only a literal whose type is known (suffix or wanted int type):
		// an unsuffixed one defaulted to i32 here may still be coerced to a
		// wider type later (`hash.wrapping_mul(0x100000001b3)` on u64).
		if bits := intTypeBits(ty); bits > 0 && bits < 64 && (x.Suffix != "" || (want != nil && want.IsInt())) {
			mask := uint64(1)<<uint(bits) - 1
			u &= mask
			if !ty.IsUnsignedInt() {
				s = int64(u<<(64-uint(bits))) >> (64 - uint(bits))
			}
		}
		if ty.IsUnsignedInt() {
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUint, Type: ty, Uint: u}}
		}
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstInt, Type: ty, Int: s}}
	case syntax.LitFloat:
		f, ty := parseFloatLit(x.Text+x.Suffix, want)
		return fb.floatOp(f, ty)
	case syntax.LitStr:
		return fb.strOp(x.Val)
	case syntax.LitByteStr:
		// b"..." -> &'static [u8; N] or &'static [u8]
		elems := make([]Operand, len(x.Val))
		for i := 0; i < len(x.Val); i++ {
			elems[i] = fb.intOp(int64(x.Val[i]), U8Ty)
		}
		at := &Type{Kind: TyArray, Elem: U8Ty, Len: int64(len(elems))}
		tmp := fb.newTemp(at)
		fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggArray, Elems: elems, Type: at})
		bt := &Type{Kind: TyBox, Elem: at}
		boxTmp := fb.newTemp(bt)
		fb.emitAssign(boxTmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "box_new", Elems: []Operand{{Kind: OpCopy, Place: tmp}}, Type: bt})
		rt := &Type{Kind: TyRef, Elem: at}
		refTmp := fb.newTemp(rt)
		fb.emitAssign(refTmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: boxTmp}, CastTy: rt, Type: rt})
		op := Operand{Kind: OpCopy, Place: refTmp}
		if want != nil {
			op = fb.coerce(op, want)
		}
		return op
	case syntax.LitCStr:
		return fb.strOp(x.Val)
	}
	return fb.unitOp()
}

// intTypeBits is the width of a fixed-size integer type, else 0.
func intTypeBits(t *Type) int {
	if t == nil {
		return 0
	}
	switch t.Kind {
	case TyI8, TyU8:
		return 8
	case TyI16, TyU16:
		return 16
	case TyI32, TyU32:
		return 32
	case TyI64, TyU64, TyIsize, TyUsize:
		return 64
	}
	return 0
}

// noneType is the type of the `None` path p: `None::<T>` gives Option<T>,
// else the wanted Option, else the Option<i32> placeholder.
func (fb *fnBuilder) noneType(p *syntax.Path, want *Type) *Type {
	if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && len(ga.Args) == 1 && ga.Args[0].Type != nil && !containsInfer(ga.Args[0].Type) {
		return &Type{Kind: TyOption, Elem: fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)}
	}
	if want != nil && want.Kind == TyOption {
		return want
	}
	return &Type{Kind: TyOption, Elem: I32Ty}
}

func (fb *fnBuilder) lowerPathExpr(x *syntax.PathExpr, want *Type) Operand {
	p := x.Path
	if p == nil || len(p.Segments) == 0 {
		return fb.unitOp()
	}
	// Check local variable, local const, local fn, or local unit struct first for single-segment paths.
	if len(p.Segments) == 1 && p.QSelf == nil {
		seg0 := p.Segments[0]
		name := seg0.Name
		if id, ok := fb.lookupLocalMarked(name, seg0.Mark); ok {
			if cl, isCl := fb.closures[id]; isCl {
				return fb.lowerCapturingClosure(cl, want)
			}
			return Operand{Kind: OpCopy, Place: Place{Local: id, Type: fb.fn.Locals[id].Type}}
		}
		if fb.capturedPlaces != nil {
			if cp, ok := fb.capturedPlaces[name]; ok {
				return Operand{Kind: OpCopy, Place: cp}
			}
		}
		if fb.constArgs != nil {
			if cv, ok := fb.constArgs[name]; ok {
				isBoolConst := want != nil && want.Kind == TyBool
				if !isBoolConst && fb.def != nil && fb.def.Item != nil {
					for _, gp := range fb.def.Item.Sig.Generics.Params {
						if gp.Kind == syntax.ConstParam && gp.Name == name && gp.Type != nil {
							if fb.l.resolveType(gp.Type, fb.mod, fb.selfTy, fb.tyArgs).Kind == TyBool {
								isBoolConst = true
							}
						}
					}
				}
				if isBoolConst {
					return fb.boolOp(cv != 0)
				}
				ty := want
				if ty == nil || !ty.IsInt() {
					ty = UsizeTy
				}
				return fb.intOp(cv, ty)
			}
		}
		if ci, ok := fb.localConsts[name]; ok {
			ty := fb.l.resolveType(ci.Type, fb.mod, fb.selfTy, fb.tyArgs)
			return fb.lowerConstInit(ci.Value, ty)
		}
		if td, ok := fb.localTypes[name]; ok && td.Kind == interp.TDStruct && len(td.Fields) == 0 {
			sty := fb.l.instantiateTypeDef(td, nil)
			tmp := fb.newTemp(sty)
			fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: sty.Name, Type: sty})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if fn, ok := fb.localFns[name]; ok {
			// `call::<F>` (a block-local generic fn named with the enclosing
			// fn's parameter, crossbeam-epoch Deferred::new).
			var sub map[string]*Type
			if seg0.Args != nil {
				sub = fb.collectTurboArgs(fn, seg0.Args, nil)
			}
			mangled, err := fb.l.enqueueFn(fn, nil, sub)
			if err == nil {
				mfn := fb.l.fnMap[mangled]
				var ps []*Type
				for _, pid := range mfn.Params {
					ps = append(ps, mfn.Locals[pid].Type)
				}
				return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstFnPtr, Type: &Type{Kind: TyFnPtr, Elems: ps, Ret: mfn.RetType}, Fn: mangled}}
			}
		}
		if name == "None" {
			ot := fb.noneType(p, want)
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}
	}

	// Std float constants (`std::f64::consts::PI`, `f32::INFINITY`, etc.)
	if fv, fty, ok := stdConstFloat(p); ok {
		return fb.floatOp(fv, fty)
	}

	// Resolve value entity via frontend.
	ent := fb.l.cp.ResolveValue(p, fb.mod)
	switch d := ent.(type) {
	case *interp.ConstDef:
		if d.Static {
			sd := fb.l.ensureStatic(d)
			tmp := fb.newTemp(sd.Type)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "static_load", AggName: sd.Name, Type: sd.Type})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		ty := fb.l.resolveType(d.Type, d.Mod, fb.selfTy, fb.tyArgs)
		if cv, ok := fb.l.tryEvalConstScalar(d.Expr, d.Mod, ty); ok {
			return Operand{Kind: OpConst, Const: cv}
		}
		if d.Expr != nil && ty.Kind != TyUnit && !fb.l.needsDrop(ty) {
			// Computed once; each use copies the value (no drop glue to own).
			name, err := fb.l.ensureConstFn(d, ty)
			if err != nil {
				fb.err = err
				return fb.unitOp()
			}
			tmp := fb.newTemp(ty)
			nextBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermCall, Callee: name, Dest: &tmp, Next: nextBB})
			fb.cur = nextBB
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if d.Expr != nil {
			savedMod := fb.mod
			fb.mod = d.Mod
			v := fb.coerce(fb.lowerConstInit(d.Expr, ty), ty)
			fb.mod = savedMod
			return v
		}
		cv := fb.l.evalConst(d.Expr, d.Mod, ty)
		return Operand{Kind: OpConst, Const: cv}
	case *interp.VariantDef:
		// Unit enum variant (e.g. `MyEnum::A`, `Ordering::Less`, `Option::None`)
		if d.Def.Mod != nil && d.Def.Mod.Crate != nil && d.Def.Mod.Crate.Name == "std" && d.Def.Name == "Option" && d.Name == "None" {
			ot := fb.noneType(p, want)
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if len(d.Fields) > 0 && d.Kind == syntax.TupleFields {
			if d.Def.Mod != nil && d.Def.Mod.Crate != nil && d.Def.Mod.Crate.Name == "std" && (d.Def.Name == "Option" || d.Def.Name == "Result") {
				if op, ok := fb.stdVariantFnPtr(d.Name, want); ok {
					return op
				}
			}
			if op, ok := fb.tupleCtorFnPtr(fb.l.instantiateTypeDef(d.Def, fb.ctorGenericArgs(d.Def, p, want)), d.Idx); ok {
				return op
			}
		}
		var gargs []*Type
		if want != nil && want.Kind == TyEnum {
			if sub, ok := fb.l.enumSubs[want.Name]; ok {
				for _, gp := range d.Def.Generics {
					gargs = append(gargs, sub[gp])
				}
			}
		}
		ety := fb.l.instantiateTypeDef(d.Def, gargs)
		tmp := fb.newTemp(ety)
		fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: ety.Name, VariantIdx: d.Idx, Type: ety})
		return Operand{Kind: OpCopy, Place: tmp}
	case *interp.FnDef:
		var sub map[string]*Type
		if d.Item != nil && len(d.Item.Sig.Generics.Params) > 0 {
			sub = fb.collectTurboArgs(d, p.Segments[len(p.Segments)-1].Args, nil)
			gset := map[string]bool{}
			for _, gp := range d.Item.Sig.Generics.Params {
				if gp.Kind == syntax.TypeParam && sub[gp.Name] == nil {
					gset[gp.Name] = true
				}
			}
			var wantParams []*Type
			var wantRet *Type
			if want != nil && want.Kind == TyFnPtr {
				wantParams, wantRet = want.Elems, want.Ret
			} else if len(gset) > 0 {
				// `(self.by_ref(), eof)`: a generic fn item whose arguments
				// come from where it is used, which the checker inferred
				// (some parts may be open).
				wantParams, wantRet, _ = fb.l.inferredFnItem(fb.def, x, fb.tyArgs)
			}
			if len(gset) > 0 {
				for i, pm := range d.Item.Sig.Params {
					if i < len(wantParams) && wantParams[i] != nil {
						fb.inferTypeParamFromAST(pm.Type, wantParams[i], gset, sub)
					}
				}
				if d.Item.Sig.Ret != nil && wantRet != nil {
					fb.inferTypeParamFromAST(d.Item.Sig.Ret, wantRet, gset, sub)
				}
				// What is still open: the checker's result, known perhaps
				// only in part (digit1's `Result<<Input as Stream>::Slice,
				// Error>` passed as a parser: Error from the caller).
				if d.Item.Sig.Ret != nil {
					if raw := fb.l.bodyTypesOf(fb.def).exprs[x]; raw != nil && interp.TyShape(raw) == "fnptr" {
						fb.bindParamsFromInterp(d.Item.Sig.Ret, raw.Assoc["Output"], gset, sub, 0)
					}
				}
			}
		}
		mangled, err := fb.l.enqueueFn(d, nil, sub)
		if err != nil {
			fb.fail(x.Pos, "%v", err)
			return fb.unitOp()
		}
		mfn := fb.l.fnMap[mangled]
		var ps []*Type
		for _, pid := range mfn.Params {
			ps = append(ps, mfn.Locals[pid].Type)
		}
		ft := &Type{Kind: TyFnPtr, Elems: ps, Ret: mfn.RetType}
		if want != nil && want.Kind == TyFnPtr && d.TrackCallerUser() {
			mangled = fb.l.locationShim(mangled, d)
		}
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstFnPtr, Type: ft, Fn: mangled}}
	case *interp.TypeDef:
		// Unit struct value (including generic unit structs like `PhantomData<T>`)
		if d.Kind == interp.TDStruct && len(d.Fields) == 0 {
			var gargs []*Type
			lastSeg := p.Segments[len(p.Segments)-1]
			if lastSeg.Args != nil {
				for _, ga := range lastSeg.Args.Args {
					if ga.Type != nil {
						gargs = append(gargs, fb.l.resolveType(ga.Type, fb.mod, fb.selfTy, fb.tyArgs))
					}
				}
			}
			if len(gargs) == 0 && len(d.Generics) > 0 && want != nil && want.Kind == TyStruct && fb.l.structDefs[want.Name] == d {
				if ws := fb.l.structSubs[want.Name]; ws != nil {
					for _, gp := range d.Generics {
						gargs = append(gargs, ws[gp])
					}
				}
			}
			sty := fb.l.instantiateTypeDef(d, gargs)
			tmp := fb.newTemp(sty)
			fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: sty.Name, Type: sty})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if d.Kind == interp.TDStruct && len(d.Fields) > 0 {
			if si, ok := d.Item.(*syntax.StructItem); ok && si.Kind == syntax.TupleFields {
				if op, ok := fb.tupleCtorFnPtr(fb.l.instantiateTypeDef(d, fb.ctorGenericArgs(d, p, want)), -1); ok {
					return op
				}
			}
		}
	}

	// Check local enum variant (`LocalEnum::A`)
	if len(p.Segments) == 2 {
		if td, ok := fb.localTypes[p.Segments[0].Name]; ok && td.Kind == interp.TDEnum {
			if vi, ok2 := td.VariantIdx[p.Segments[1].Name]; ok2 {
				ety := fb.l.instantiateTypeDef(td, nil)
				tmp := fb.newTemp(ety)
				fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: ety.Name, VariantIdx: vi, Type: ety})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}
	}

	// Associated method path as fn item (e.g. `Shape::area`) or associated const (`Foo::C`, `Self::C`, `T::BlockSize::USIZE`, `<T as Trait>::C`)
	if len(p.Segments) >= 2 || (p.QSelf != nil && len(p.Segments) >= 1) {
		var t *Type
		constName := p.Segments[len(p.Segments)-1].Name
		if p.QSelf != nil {
			if len(p.Segments) == 1 {
				t = fb.l.resolveType(p.QSelf, fb.mod, fb.selfTy, fb.tyArgs)
			} else {
				typePath := &syntax.Path{QSelf: p.QSelf, QTrait: p.QTrait, Segments: p.Segments[:len(p.Segments)-1]}
				t = fb.l.resolvePathType(typePath, fb.mod, fb.selfTy, fb.tyArgs)
			}
		} else {
			typePath := &syntax.Path{Global: p.Global, Segments: p.Segments[:len(p.Segments)-1]}
			t = fb.l.resolvePathType(typePath, fb.mod, fb.selfTy, fb.tyArgs)
		}
		// `u8::BITS` names the inherent const, which shadows a same-named
		// trait const (`<u8 as Width>::BITS` still picks the trait's).
		if t != nil && p.QSelf == nil && len(p.Segments) == 2 && primTypeByName(p.Segments[0].Name) != nil {
			if op, ok := fb.primAssocConst(t, constName); ok {
				return op
			}
		}
		// Check associated const on struct/enum impls AND trait impls on primitives/any type (`I::MAX_STR_LEN`, `UInt<U, B>::USIZE`, `<() as Trait>::ASSOC`)
		if t != nil && (t.Kind != TyUnit || p.QSelf != nil) {
			var td *interp.TypeDef
			if t.Kind == TyStruct {
				td = fb.l.structDefs[t.Name]
			} else if t.Kind == TyEnum {
				td = fb.l.enumDefs[t.Name]
				if td != nil {
					if vi, okV := td.VariantIdx[constName]; okV && len(td.Variants[vi].Fields) == 0 {
						tmp := fb.newTemp(t)
						fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: t.Name, VariantIdx: vi, Type: t})
						return Operand{Kind: OpCopy, Place: tmp}
					}
				}
			}
			evalAssocConst := func(ci *syntax.ConstItem, im *interp.Impl, mod *interp.Module, sub map[string]*Type) (Operand, bool) {
				if ci == nil || ci.Value == nil {
					return Operand{}, false
				}
				if fb.loweringConsts == nil {
					fb.loweringConsts = map[string]bool{}
				}
				ckey := fmt.Sprintf("%p|%s", ci, t.Mangle())
				if fb.loweringConsts[ckey] {
					return Operand{}, false
				}
				fb.loweringConsts[ckey] = true
				defer delete(fb.loweringConsts, ckey)
				ct := fb.l.resolveType(ci.Type, mod, t, sub)
				savedSelf, savedMod, savedArgs, savedConsts := fb.selfTy, fb.mod, fb.tyArgs, fb.constArgs
				fb.selfTy, fb.mod, fb.tyArgs = t, mod, sub
				// `impl<const N: usize> NicheBytes<N> for Tiny<N> { const P: [u8; N] = [255; N]; }`:
				// the impl's const params come from the concrete Self.
				if cs := fb.l.implConstArgs(im, t); len(cs) > 0 {
					fb.constArgs = cs
				}
				v := fb.lowerConstInit(ci.Value, ct)
				fb.selfTy, fb.mod, fb.tyArgs, fb.constArgs = savedSelf, savedMod, savedArgs, savedConsts
				return v, true
			}
			// `T::CONST` on a generic param (or `<T as Tr>::CONST`) resolves through the
			// named/bounding traits first: a type may define same-named consts in
			// several traits (icu's EnumeratedProperty vs NamedEnumeratedProperty::SINGLETON).
			var boundTraits map[string]bool
			if p.QTrait != nil && len(p.QTrait.Segments) > 0 {
				boundTraits = map[string]bool{p.QTrait.Segments[len(p.QTrait.Segments)-1].Name: true}
			} else if p.QSelf == nil && len(p.Segments) == 2 && fb.tyArgs != nil && fb.tyArgs[p.Segments[0].Name] != nil {
				for _, b := range fb.typeParamBounds(p.Segments[0].Name) {
					if boundTraits == nil {
						boundTraits = map[string]bool{}
					}
					boundTraits[b.traitName] = true
				}
			}
			traitAllowed := func(tr *interp.TraitDef, strict bool) bool {
				if !strict || boundTraits == nil {
					return true
				}
				if tr == nil {
					return false
				}
				if boundTraits[tr.Name] {
					return true
				}
				for _, tr2 := range fb.l.allTraits {
					if boundTraits[tr2.Name] && traitInheritsMIR(tr2, tr) {
						return true
					}
				}
				return false
			}
			for _, strict := range []bool{true, false} {
				if !strict && boundTraits == nil {
					break
				}
				if td != nil {
					for _, im := range td.Impls {
						if !traitAllowed(im.Trait, strict) {
							continue
						}
						if ci, ok := im.Consts[constName]; ok {
							sub, mok := fb.l.matchImplSelf(im, t)
							if !mok {
								continue
							}
							if v, ok2 := evalAssocConst(ci, im, im.Mod, sub); ok2 {
								return v
							}
						}
					}
				}
				for _, tr := range fb.l.allTraits {
					if !traitAllowed(tr, strict) {
						continue
					}
					for _, im := range tr.Impls {
						if sub, mok := fb.l.matchImplSelf(im, t); mok {
							if ci, ok := im.Consts[constName]; ok {
								if v, ok2 := evalAssocConst(ci, im, im.Mod, sub); ok2 {
									return v
								}
							}
							if ci, ok := tr.Consts[constName]; ok {
								if v, ok2 := evalAssocConst(ci, im, tr.Mod, sub); ok2 {
									return v
								}
							}
						}
					}
				}
			}
			if op, ok := fb.primAssocConst(t, constName); ok {
				return op
			}
		}
		if (len(p.Segments) >= 2 || p.QSelf != nil) && t != nil {
			var fn *interp.FnDef
			var st *Type
			var sub map[string]*Type
			// `<T as Job>::execute` as a value (rayon-core's JobRef): the
			// named trait's method for T.
			if p.QSelf != nil && len(p.Segments) == 1 && p.QTrait != nil && len(p.QTrait.Segments) > 0 {
				fn, st, sub = fb.l.lookupTraitMethod(t, p.QTrait.Segments[len(p.QTrait.Segments)-1].Name, constName)
			}
			if fn == nil && len(p.Segments) == 2 && fb.tyArgs != nil && fb.tyArgs[p.Segments[0].Name] != nil {
				for _, b := range fb.typeParamBounds(p.Segments[0].Name) {
					if f2, st2, sub2 := fb.l.lookupTraitMethodWithTraitArgs(t, b.traitName, constName, b.args); f2 != nil {
						fn, st, sub = f2, st2, sub2
						break
					}
				}
			}
			if fn == nil {
				fn, st, sub = fb.l.lookupMethodIn(t, constName, fb.mod)
			}
			if fn != nil {
				mangled, err := fb.l.enqueueFn(fn, st, sub)
				if err != nil {
					fb.fail(x.Pos, "%v", err)
					return fb.unitOp()
				}
				mfn := fb.l.fnMap[mangled]
				var ps []*Type
				for _, pid := range mfn.Params {
					ps = append(ps, mfn.Locals[pid].Type)
				}
				ft := &Type{Kind: TyFnPtr, Elems: ps, Ret: mfn.RetType}
				if want != nil && want.Kind == TyFnPtr && fn.TrackCallerUser() {
					mangled = fb.l.locationShim(mangled, fn)
				}
				return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstFnPtr, Type: ft, Fn: mangled}}
			}
		}
	}

	if last := p.Segments[len(p.Segments)-1].Name; last == "UNIX_EPOCH" && (len(p.Segments) == 1 || p.Segments[len(p.Segments)-2].Name == "time") {
		return fb.lowerTemplate("{ ::std::time::SystemTime::UNIX_EPOCH }", nil, nil, nil, x.Pos)
	}
	// Builtin Ordering / Shutdown enum constants (`Ordering::SeqCst`, `Shutdown::Both`, etc.)
	if len(p.Segments) >= 2 {
		prev := p.Segments[len(p.Segments)-2].Name
		last := p.Segments[len(p.Segments)-1].Name
		if prev == "Ordering" {
			switch last {
			case "Relaxed":
				return fb.intOp(0, I32Ty)
			case "Release":
				return fb.intOp(1, I32Ty)
			case "Acquire":
				return fb.intOp(2, I32Ty)
			case "AcqRel":
				return fb.intOp(3, I32Ty)
			case "SeqCst":
				return fb.intOp(4, I32Ty)
			}
		}
		if prev == "Shutdown" {
			switch last {
			case "Read":
				return fb.intOp(0, I32Ty)
			case "Write":
				return fb.intOp(1, I32Ty)
			case "Both":
				return fb.intOp(2, I32Ty)
			}
		}
	}

	// Fallback: try const evaluation via frontend (handles std consts like i32::MAX, u32::MAX, etc.)
	if n, ok := fb.l.cp.EvalConstInt(x, fb.mod); ok {
		ty := want
		if ty == nil || !ty.IsInt() {
			if len(p.Segments) >= 2 {
				if pt := primTypeByName(p.Segments[len(p.Segments)-2].Name); pt != nil {
					ty = pt
				}
			}
		}
		if ty == nil {
			ty = I32Ty
		}
		return fb.intOp(n, ty)
	}
	if f, ok := fb.l.cp.EvalConstFloat(x, fb.mod); ok {
		ty := F64Ty
		if want != nil && want.IsFloat() {
			ty = want
		}
		return fb.floatOp(f, ty)
	}

	// `self.map(Clone::clone)`: a trait or type function passed as a value
	// where a callable is wanted is its eta-expansion `|a..| Path(a..)`;
	// `<_>::default` too, the call then typed by the wanted result.
	_, inferQSelf := p.QSelf.(*syntax.InferType)
	if (len(p.Segments) >= 2 || inferQSelf) && want != nil && want.Kind == TyFnPtr {
		params := make([]syntax.ClosureParam, len(want.Elems))
		args := make([]syntax.Expr, len(want.Elems))
		for i := range want.Elems {
			name := "__gr_eta" + strconv.Itoa(i)
			params[i] = syntax.ClosureParam{Pat: &syntax.IdentPat{Name: name, Pos: x.Pos}}
			args[i] = &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: x.Pos}, Path: &syntax.Path{Pos: x.Pos, Segments: []syntax.PathSegment{{Name: name, Pos: x.Pos}}}}
		}
		body := &syntax.CallExpr{ExprBase: syntax.ExprBase{Pos: x.Pos}, Fn: x, Args: args}
		return fb.lowerExpr(&syntax.ClosureExpr{ExprBase: syntax.ExprBase{Pos: x.Pos}, Params: params, Body: body}, want)
	}
	// `s.trim_matches(char::is_numeric)`: a primitive's predicate method
	// passed as a value is `|c: T| c.method()` (`&T` for the `&self` ASCII
	// predicates).
	if len(p.Segments) == 2 && p.QSelf == nil && (strings.HasPrefix(p.Segments[1].Name, "is_") || strings.HasPrefix(p.Segments[1].Name, "to_ascii")) {
		if pt := primTypeByName(p.Segments[0].Name); pt != nil && (pt.IsNumeric() || pt.Kind == TyChar) {
			var pty syntax.Type = &syntax.PathType{Path: &syntax.Path{Pos: x.Pos, Segments: []syntax.PathSegment{{Name: p.Segments[0].Name, Pos: x.Pos}}}}
			if strings.Contains(p.Segments[1].Name, "ascii") {
				pty = &syntax.RefType{Pos: x.Pos, Elem: pty}
			}
			name := "__gr_eta0"
			arg := &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: x.Pos}, Path: &syntax.Path{Pos: x.Pos, Segments: []syntax.PathSegment{{Name: name, Pos: x.Pos}}}}
			body := &syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: x.Pos}, Recv: arg, Method: p.Segments[1].Name}
			return fb.lowerExpr(&syntax.ClosureExpr{ExprBase: syntax.ExprBase{Pos: x.Pos}, Params: []syntax.ClosureParam{{Pat: &syntax.IdentPat{Name: name, Pos: x.Pos}, Type: pty}}, Body: body}, want)
		}
	}
	// `Self` as a value in a unit struct's impl (trait impls included).
	if len(p.Segments) == 1 && p.Segments[0].Name == "Self" && fb.selfTy != nil && fb.selfTy.Kind == TyStruct {
		if sd := fb.l.structMap[fb.selfTy.Name]; sd != nil && len(sd.Fields) == 0 {
			tmp := fb.newTemp(fb.selfTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: fb.selfTy.Name, Type: fb.selfTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
	}
	fb.fail(x.Pos, "unresolved path `%s` in MIR (in %s)", pathString(p), fb.fn.Name)
	return fb.unitOp()
}

// lowerConstInit lowers a const item's initializer at its use site. Rust
// promotes the rvalues it borrows (`&Struct { .. }`, `&[..]`) to statics,
// so, as in a static initializer, they are placed where the caller's
// returned `&'static` can keep pointing (not in this frame).
func (fb *fnBuilder) lowerConstInit(e syntax.Expr, ty *Type) Operand {
	saved := fb.inStaticInit
	fb.inStaticInit = true
	defer func() { fb.inStaticInit = saved }()
	return fb.lowerExpr(e, ty)
}

func (fb *fnBuilder) primAssocConst(t *Type, name string) (Operand, bool) {
	if t == nil {
		return Operand{}, false
	}
	uop := func(v uint64, ty *Type) Operand {
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUint, Type: ty, Uint: v}}
	}
	switch t.Kind {
	case TyChar:
		switch name {
		case "MAX":
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstChar, Type: CharTy, Char: '\U0010FFFF'}}, true
		case "MIN":
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstChar, Type: CharTy, Char: 0}}, true
		case "REPLACEMENT_CHARACTER":
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstChar, Type: CharTy, Char: '\uFFFD'}}, true
		}
	case TyF32:
		switch name {
		case "MANTISSA_DIGITS":
			return uop(24, U32Ty), true
		case "DIGITS":
			return uop(6, U32Ty), true
		case "RADIX":
			return uop(2, U32Ty), true
		case "MIN_EXP":
			return fb.intOp(-125, I32Ty), true
		case "MAX_EXP":
			return fb.intOp(128, I32Ty), true
		case "MIN_10_EXP":
			return fb.intOp(-37, I32Ty), true
		case "MAX_10_EXP":
			return fb.intOp(38, I32Ty), true
		case "EPSILON":
			return fb.floatOp(1.1920929e-7, F32Ty), true
		case "MAX":
			return fb.floatOp(math.MaxFloat32, F32Ty), true
		case "MIN":
			return fb.floatOp(-math.MaxFloat32, F32Ty), true
		case "MIN_POSITIVE":
			return fb.floatOp(1.17549435e-38, F32Ty), true
		case "INFINITY":
			return fb.floatOp(math.Inf(1), F32Ty), true
		case "NEG_INFINITY":
			return fb.floatOp(math.Inf(-1), F32Ty), true
		case "NAN":
			return fb.floatOp(math.NaN(), F32Ty), true
		}
	case TyF64:
		switch name {
		case "MANTISSA_DIGITS":
			return uop(53, U32Ty), true
		case "DIGITS":
			return uop(15, U32Ty), true
		case "RADIX":
			return uop(2, U32Ty), true
		case "MIN_EXP":
			return fb.intOp(-1021, I32Ty), true
		case "MAX_EXP":
			return fb.intOp(1024, I32Ty), true
		case "MIN_10_EXP":
			return fb.intOp(-307, I32Ty), true
		case "MAX_10_EXP":
			return fb.intOp(308, I32Ty), true
		case "EPSILON":
			return fb.floatOp(2.2204460492503131e-16, F64Ty), true
		case "MAX":
			return fb.floatOp(math.MaxFloat64, F64Ty), true
		case "MIN":
			return fb.floatOp(-math.MaxFloat64, F64Ty), true
		case "MIN_POSITIVE":
			return fb.floatOp(2.2250738585072014e-308, F64Ty), true
		case "INFINITY":
			return fb.floatOp(math.Inf(1), F64Ty), true
		case "NEG_INFINITY":
			return fb.floatOp(math.Inf(-1), F64Ty), true
		case "NAN":
			return fb.floatOp(math.NaN(), F64Ty), true
		}
	case TyI8:
		switch name {
		case "BITS":
			return uop(8, U32Ty), true
		case "MIN":
			return fb.intOp(math.MinInt8, I8Ty), true
		case "MAX":
			return fb.intOp(math.MaxInt8, I8Ty), true
		}
	case TyI16:
		switch name {
		case "BITS":
			return uop(16, U32Ty), true
		case "MIN":
			return fb.intOp(math.MinInt16, I16Ty), true
		case "MAX":
			return fb.intOp(math.MaxInt16, I16Ty), true
		}
	case TyI32:
		switch name {
		case "BITS":
			return uop(32, U32Ty), true
		case "MIN":
			return fb.intOp(math.MinInt32, I32Ty), true
		case "MAX":
			return fb.intOp(math.MaxInt32, I32Ty), true
		}
	case TyI64, TyIsize:
		switch name {
		case "BITS":
			return uop(64, U32Ty), true
		case "MIN":
			return fb.intOp(math.MinInt64, t), true
		case "MAX":
			return fb.intOp(math.MaxInt64, t), true
		}
	case TyU8:
		switch name {
		case "BITS":
			return uop(8, U32Ty), true
		case "MIN":
			return uop(0, U8Ty), true
		case "MAX":
			return uop(math.MaxUint8, U8Ty), true
		}
	case TyU16:
		switch name {
		case "BITS":
			return uop(16, U32Ty), true
		case "MIN":
			return uop(0, U16Ty), true
		case "MAX":
			return uop(math.MaxUint16, U16Ty), true
		}
	case TyU32:
		switch name {
		case "BITS":
			return uop(32, U32Ty), true
		case "MIN":
			return uop(0, U32Ty), true
		case "MAX":
			return uop(math.MaxUint32, U32Ty), true
		}
	case TyU64, TyUsize:
		switch name {
		case "BITS":
			return uop(64, U32Ty), true
		case "MIN":
			return uop(0, t), true
		case "MAX":
			return uop(math.MaxUint64, t), true
		}
	case TyU128:
		switch name {
		case "BITS":
			return uop(128, U32Ty), true
		case "MIN":
			return uop(0, U128Ty), true
		case "MAX":
			return Operand{Kind: OpConst, Const: const128(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1)), U128Ty)}, true
		}
	case TyI128:
		switch name {
		case "BITS":
			return uop(128, U32Ty), true
		case "MIN":
			return Operand{Kind: OpConst, Const: const128(new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 127)), I128Ty)}, true
		case "MAX":
			return Operand{Kind: OpConst, Const: const128(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 127), big.NewInt(1)), I128Ty)}, true
		}
	}
	return Operand{}, false
}

// castOperandHint types a borrowed array literal cast to a slice pointer
// (`&[] as *const [u8]`, `&[1, 2] as &[u16]`): its elements take the
// slice's element type instead of defaulting to i32. nil otherwise.
func (fb *fnBuilder) castOperandHint(x *syntax.CastExpr) *Type {
	re, ok := unwrapParens(x.X).(*syntax.RefExpr)
	if !ok {
		return nil
	}
	switch unwrapParens(re.X).(type) {
	case *syntax.ArrayExpr, *syntax.ArrayRepeatExpr:
	default:
		return nil
	}
	var elemAST syntax.Type
	switch tx := x.Type.(type) {
	case *syntax.PtrType:
		elemAST = tx.Elem
	case *syntax.RefType:
		elemAST = tx.Elem
	}
	sl, ok := elemAST.(*syntax.SliceType)
	if !ok || containsInfer(sl.Elem) {
		return nil
	}
	return &Type{Kind: TyRef, Elem: &Type{Kind: TySlice, Elem: fb.l.resolveType(sl.Elem, fb.mod, fb.selfTy, fb.tyArgs)}}
}

// isSliceNewtype reports whether t is a struct whose last field is an
// unsized slice or str and whose other fields are zero-sized
// (`struct ZeroSlice<T>([T::ULE])`, `struct Path(str)`,
// `struct VarZeroSlice<T> { marker: PhantomData<T>, entire_slice: [u8] }`).
func (l *lowerer) isSliceNewtype(t *Type) bool {
	if t == nil || t.Kind != TyStruct {
		return false
	}
	sd, td := l.structMap[t.Name], l.structDefs[t.Name]
	if sd == nil || len(sd.Fields) == 0 || td == nil {
		return false
	}
	si, ok := td.Item.(*syntax.StructItem)
	if !ok || len(si.Fields) != len(sd.Fields) {
		return false
	}
	for _, f := range sd.Fields[:len(sd.Fields)-1] {
		if !l.zeroSized(f.Type, 0) {
			return false
		}
	}
	switch ft := si.Fields[len(si.Fields)-1].Type.(type) {
	case *syntax.SliceType:
		return true
	case *syntax.PathType:
		return ft.Path != nil && len(ft.Path.Segments) == 1 && ft.Path.Segments[0].Name == "str" && ft.Path.QSelf == nil
	}
	return false
}

// zeroSized reports whether values of t carry no data: IsZeroSized types and
// structs (PhantomData, unit structs) whose fields are all zero-sized.
func (l *lowerer) zeroSized(t *Type, depth int) bool {
	if t.IsZeroSized() {
		return true
	}
	if t.Kind != TyStruct || depth > 8 {
		return false
	}
	sd := l.structMap[t.Name]
	if sd == nil || sd.IsUnion {
		return false
	}
	for _, f := range sd.Fields {
		if !l.zeroSized(f.Type, depth+1) {
			return false
		}
	}
	return true
}

// rangeBounds lowers a range written over collection place coll to its
// half-open usize bounds: a missing start is 0, a missing end coll's
// length, and an inclusive end is one past.
func (fb *fnBuilder) rangeBounds(rng *syntax.RangeExpr, coll Place) (Operand, Operand) {
	lo := fb.intOp(0, UsizeTy)
	if rng.Lo != nil {
		lo = fb.coerce(fb.lowerExpr(rng.Lo, UsizeTy), UsizeTy)
	}
	lop := fb.newTemp(UsizeTy)
	fb.emitAssign(lop, Rvalue{Kind: RvUse, Left: lo, Type: UsizeTy})
	hip := fb.newTemp(UsizeTy)
	if rng.Hi != nil {
		hi := fb.coerce(fb.lowerExpr(rng.Hi, UsizeTy), UsizeTy)
		if rng.Inclusive {
			fb.emitAssign(hip, Rvalue{Kind: RvBinary, Op: "+", Left: hi, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		} else {
			fb.emitAssign(hip, Rvalue{Kind: RvUse, Left: hi, Type: UsizeTy})
		}
	} else {
		fb.emitAssign(hip, Rvalue{Kind: RvLen, Place: coll, Type: UsizeTy})
	}
	return Operand{Kind: OpCopy, Place: lop}, Operand{Kind: OpCopy, Place: hip}
}

// dropVecTail drops the elements of Vec place v from index from to its end,
// in index order (Vec::truncate / clear drop what they remove), when the
// element type has drop glue.
func (fb *fnBuilder) dropVecTail(v Place, from Operand) {
	if v.Type == nil || v.Type.Kind != TyVec || !fb.l.needsDrop(v.Type.Elem) {
		return
	}
	idx := fb.newTemp(UsizeTy)
	fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: from, Type: UsizeTy})
	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: v, Type: UsizeTy})
	condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idx}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
	fb.cur = bodyBB
	fb.emitDropPlace(Place{Local: v.Local, Projs: append(append([]Projection{}, v.Projs...), Projection{Kind: ProjIndex, IndexLocal: idx.Local, Type: v.Type.Elem}), Type: v.Type.Elem})
	fb.emitAssign(idx, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = exitBB
}

// collectionAsVec turns an owned Vec, array or slice of elem into a Vec
// operand (a Vec passes through; arrays and slices are copied out).
func (fb *fnBuilder) collectionAsVec(v Operand, elem *Type) Operand {
	t := v.Type()
	if t == nil {
		return v
	}
	for t.Kind == TyRef && t.Elem != nil {
		v = Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(v))}
		t = t.Elem
	}
	switch t.Kind {
	case TyVec:
		return v
	case TyArray, TySlice:
		vt := &Type{Kind: TyVec, Elem: elem}
		tmp := fb.newTemp(vt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_to_vec", Elems: []Operand{fb.placeAsSlice(fb.toPlace(v), false)}, Type: vt})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	return v
}

// retypeSlice copies slice operand v into a temp whose type differs only in
// the FatPtr flag (raw `*const [T]` vs `&[T]`; one C type).
func (fb *fnBuilder) retypeSlice(v Operand, fat bool) Operand {
	t := *v.Type()
	t.FatPtr = fat
	tmp := fb.newTemp(&t)
	fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: v, Type: &t})
	return Operand{Kind: OpCopy, Place: tmp}
}

// plainSlice returns v as a reference-typed slice when it is a raw slice
// pointer.
func (fb *fnBuilder) plainSlice(v Operand) Operand {
	if t := v.Type(); t != nil && t.Kind == TySlice && t.FatPtr {
		return fb.retypeSlice(v, false)
	}
	return v
}

// wrapSliceNewtype converts a `&[T]`/`&str` fat pointer into a pointer or
// reference to a slice newtype (`slice as *const Newtype`, `transmute`). MIR
// stores the newtype's unsized field as a fat pointer, so the newtype is
// materialized on the heap around the borrowed slice.
func (fb *fnBuilder) wrapSliceNewtype(v Operand, ptrTy *Type) (Operand, bool) {
	vt := v.Type()
	if vt == nil || (vt.Kind != TySlice && vt.Kind != TyStr) || ptrTy == nil || (ptrTy.Kind != TyPtr && ptrTy.Kind != TyRef) || !fb.l.isSliceNewtype(ptrTy.Elem) {
		return Operand{}, false
	}
	st := ptrTy.Elem
	fields := fb.l.structMap[st.Name].Fields
	fieldTy := fields[len(fields)-1].Type
	if fieldTy.Kind != vt.Kind {
		return Operand{}, false
	}
	elems := make([]Operand, len(fields))
	for i, f := range fields[:len(fields)-1] {
		// Zero-sized markers (PhantomData): their value carries nothing.
		z := fb.newTemp(f.Type)
		fb.emitAssign(z, Rvalue{Kind: RvIntrinsic, Intrinsic: "maybe_uninit", Type: f.Type})
		elems[i] = Operand{Kind: OpCopy, Place: z}
	}
	elems[len(fields)-1] = fb.coerce(v, fieldTy)
	agg := fb.newTemp(st)
	fb.emitAssign(agg, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: st.Name, Elems: elems, Type: st})
	tmp := fb.newTemp(ptrTy)
	fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "box_new", Elems: []Operand{{Kind: OpCopy, Place: agg}}, Type: ptrTy})
	return Operand{Kind: OpCopy, Place: tmp}, true
}

// traitInheritsMIR reports whether trait t has super as a (transitive) supertrait.
func traitInheritsMIR(t, super *interp.TraitDef) bool {
	for _, s := range t.Supers {
		if s == super || traitInheritsMIR(s, super) {
			return true
		}
	}
	return false
}

func pathString(p *syntax.Path) string {
	if p == nil {
		return ""
	}
	parts := make([]string, len(p.Segments))
	for i, s := range p.Segments {
		parts[i] = s.Name
	}
	return strings.Join(parts, "::")
}

func (fb *fnBuilder) lowerPlace(e syntax.Expr) Place {
	switch x := e.(type) {
	case *syntax.ParenExpr:
		return fb.lowerPlace(x.X)
	case *syntax.PathExpr:
		if fb.promotedRootExpr == e {
			return *fb.promotedRoot
		}
		if len(x.Path.Segments) == 1 && x.Path.QSelf == nil {
			seg0 := x.Path.Segments[0]
			if id, ok := fb.lookupLocalMarked(seg0.Name, seg0.Mark); ok {
				return Place{Local: id, Type: fb.fn.Locals[id].Type}
			}
			if fb.capturedPlaces != nil {
				if cp, ok := fb.capturedPlaces[x.Path.Segments[0].Name]; ok {
					return cp
				}
			}
		}
		ent := fb.l.cp.ResolveValue(x.Path, fb.mod)
		if d, ok := ent.(*interp.ConstDef); ok && d.Static {
			sd := fb.l.ensureStatic(d)
			pt := &Type{Kind: TyPtr, Elem: sd.Type, Mut: true}
			addrTmp := fb.newTemp(pt)
			fb.emitAssign(addrTmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "static_addr", AggName: sd.Name, Type: pt})
			return Place{Local: addrTmp.Local, Projs: []Projection{{Kind: ProjDeref, Type: sd.Type}}, Type: sd.Type}
		}
		p := fb.toPlace(fb.lowerExpr(x, nil))
		// `BAR.0` / `A::BAZ.0` with `const BAR: A` (A: Drop), or a Drop
		// unit struct used as a place: the path is not a local, so its value
		// is a fresh temporary, dropped at the end of the statement.
		if len(p.Projs) == 0 && fb.fn.Locals[p.Local].Name == "" && fb.l.needsDrop(p.Type) {
			if fb.constTemps == nil {
				fb.constTemps = map[LocalID]bool{}
			}
			fb.constTemps[p.Local] = true
		}
		return p
	case *syntax.UnaryExpr:
		if x.Op == "*" {
			mut := fb.mutPlace
			p := fb.lowerPlace(x.X)
			if p.Type != nil && (p.Type.Kind == TyRef || p.Type.Kind == TyPtr || p.Type.Kind == TyBox || p.Type.Kind == TyRc || p.Type.Kind == TyMutexGuard || p.Type.Kind == TyRwGuard) {
				return Place{
					Local: p.Local,
					Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjDeref, Type: p.Type.Elem}),
					Type:  p.Type.Elem,
				}
			}
			// `*n = 5` / `&*n` / `&mut *n` with a user Deref(Mut) type: the
			// place is the target of deref_mut (written / mutably borrowed)
			// or deref.
			if p.Type != nil && p.Type.NoDrop && !p.Type.Uninit {
				// `*u.a = S` with `a: ManuallyDrop<S>` (erased to S): the deref
				// is the S itself, which an assignment drops.
				cp := *p.Type
				cp.NoDrop = false
				p.Type = &cp
				return p
			}
			return fb.derefStructPlace(p, mut, x.Pos)
		}
		return fb.toPlace(fb.lowerExpr(x, nil))
	case *syntax.FieldExpr:
		base := fb.lowerPlace(x.X)
		// Auto-deref through references / Box / Rc / lock guards
		for base.Type != nil && (base.Type.Kind == TyRef || base.Type.Kind == TyBox || base.Type.Kind == TyRc || base.Type.Kind == TyMutexGuard || base.Type.Kind == TyRwGuard) {
			base = Place{
				Local: base.Local,
				Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjDeref, Type: base.Type.Elem}),
				Type:  base.Type.Elem,
			}
		}
		if base.Type != nil && base.Type.Kind == TyTuple {
			idx, _ := strconv.Atoi(x.Name)
			if idx >= 0 && idx < len(base.Type.Elems) {
				ft := base.Type.Elems[idx]
				return Place{
					Local: base.Local,
					Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: idx, Type: ft}),
					Type:  ft,
				}
			}
		}
		if base.Type != nil && base.Type.Kind == TyStruct {
			for hop := 0; hop < 4 && base.Type != nil && base.Type.Kind == TyStruct; hop++ {
				if st := fb.l.structMap[base.Type.Name]; st != nil {
					// A private field outside its module is skipped in favour
					// of the Deref target's (rustc's autoderef privacy).
					var td *interp.TypeDef
					if d := fb.l.structDefs[base.Type.Name]; d != nil && !interp.VisibleFrom(d.Mod, fb.mod) {
						td = d
					}
					for fi, f := range st.Fields {
						if td != nil && fi < len(td.Fields) && td.Fields[fi].Private {
							if df, _, _ := fb.l.lookupTraitMethod(base.Type, "Deref", "deref"); df != nil {
								continue
							}
						}
						if f.Name == x.Name || (st.Tuple && strconv.Itoa(fi) == x.Name) {
							return Place{
								Local: base.Local,
								Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: fi, FieldName: f.Name, Type: f.Type}),
								Type:  f.Type,
							}
						}
					}
				}
				// Auto-Deref field lookup (`impl Deref for T`, e.g., `syn::token::Lt` -> `SingleSpan.span`);
				// a written / mutably borrowed field goes through DerefMut.
				fn, st, sub := fb.l.lookupTraitMethod(base.Type, "Deref", "deref")
				useMut := false
				if fb.mutPlace {
					if mf, ms, msub := fb.l.lookupTraitMethod(base.Type, "DerefMut", "deref_mut"); mf != nil {
						fn, st, sub, useMut = mf, ms, msub, true
					}
				}
				if fn != nil {
					selfArg := Operand{Kind: OpCopy, Place: fb.refOfPlace(base, useMut)}
					res := fb.emitUserCall(fn, st, sub, &selfArg, nil, nil, x.Pos)
					rp := fb.toPlace(res)
					if rp.Type != nil && (rp.Type.Kind == TyRef || rp.Type.Kind == TyBox || rp.Type.Kind == TyRc) {
						base = fb.derefPlace(rp)
						// The target may itself be a reference (`ScopeGuard<&mut T>`
						// derefs to `&&mut T`): keep dereferencing to the struct.
						for base.Type != nil && (base.Type.Kind == TyRef || base.Type.Kind == TyBox || base.Type.Kind == TyRc) {
							base = fb.derefPlace(base)
						}
						continue
					}
				}
				break
			}
		}
		fb.fail(x.Pos, "unknown field `%s` on type %s in MIR (in %s)", x.Name, base.Type, fb.fn.Name)
		return base
	case *syntax.IndexExpr:
		if rng, ok := x.Index.(*syntax.RangeExpr); ok {
			return fb.toPlace(fb.lowerSlice(x.X, rng, true))
		}
		base := fb.lowerPlace(x.X)
		for base.Type != nil && (base.Type.Kind == TyRef || base.Type.Kind == TyBox || base.Type.Kind == TyRc || base.Type.Kind == TyMutexGuard || base.Type.Kind == TyRwGuard) {
			base = fb.derefPlace(base)
		}
		if base.Type != nil && base.Type.Kind == TyHashMap {
			return fb.toPlace(fb.lowerIndexRead(x))
		}
		if p, ok := fb.userIndexOnBuiltin(base, x, nil); ok {
			return p
		}
		// Overloaded Index / IndexMut on user structs/enums!
		if base.Type != nil && (base.Type.Kind == TyStruct || base.Type.Kind == TyEnum) {
			if fn, st, sub := fb.userIndexMethod(base.Type, "IndexMut", "index_mut", x.Index); fn != nil {
				selfArg := Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}
				res := fb.emitUserCall(fn, st, sub, &selfArg, []syntax.Expr{x.Index}, nil, x.Pos)
				if res.Type() != nil && res.Type().Kind == TyRef {
					return fb.derefPlace(fb.toPlace(res))
				}
				return fb.toPlace(res)
			}
			if fn, st, sub := fb.userIndexMethod(base.Type, "Index", "index", x.Index); fn != nil {
				selfArg := Operand{Kind: OpCopy, Place: fb.refOfPlace(base, false)}
				res := fb.emitUserCall(fn, st, sub, &selfArg, []syntax.Expr{x.Index}, nil, x.Pos)
				if res.Type() != nil && res.Type().Kind == TyRef {
					return fb.derefPlace(fb.toPlace(res))
				}
				return fb.toPlace(res)
			}
			// DerefMut / Deref fallback for smart pointers & wrappers (e.g. `GenericArray<u8, N>[i]`)
			base = fb.derefStructPlace(base, true, x.Pos)
		}
		savedMut := fb.mutPlace
		fb.mutPlace = false
		idxOp := fb.lowerExpr(x.Index, UsizeTy)
		fb.mutPlace = savedMut
		// An index whose type only lowering reveals (`replace_with[mat.pattern()]`
		// in a closure, aho-corasick): a user `Index<PatternID> for [T]`.
		if t := idxOp.Type(); t != nil && (t.Kind == TyStruct || t.Kind == TyEnum) {
			if p, ok := fb.userIndexOnBuiltin(base, x, &idxOp); ok {
				return p
			}
		}
		if p, ok := fb.sliceByRangeValue(base, idxOp, savedMut); ok {
			return p
		}
		idxOp = fb.coerce(idxOp, UsizeTy)
		var idxLocal LocalID
		if idxOp.Kind != OpConst && len(idxOp.Place.Projs) == 0 {
			idxLocal = idxOp.Place.Local
		} else {
			idxTmp := fb.newTemp(UsizeTy)
			fb.emitAssign(idxTmp, Rvalue{Kind: RvUse, Left: idxOp, Type: UsizeTy})
			idxLocal = idxTmp.Local
		}
		var elemTy *Type
		switch base.Type.Kind {
		case TyArray, TySlice, TyVec:
			elemTy = base.Type.Elem
		case TyStr, TyString:
			elemTy = U8Ty
		default:
			elemTy = I32Ty
		}
		return Place{
			Local: base.Local,
			Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxLocal, Type: elemTy}),
			Type:  elemTy,
		}
	default:
		v := fb.lowerExpr(e, nil)
		if _, isBlock := unwrapParens(e).(*syntax.BlockExpr); isBlock && v.Kind == OpCopy && len(v.Place.Projs) == 0 && v.Type() != nil && !fb.termSet(fb.cur) && fb.fn.Locals[v.Place.Local].Name != "" && fb.l.needsDrop(v.Type()) {
			// `{ let w = w; w }.1`: the block's value is a new temporary
			// (the inner binding was moved out as the tail).
			t := fb.newTemp(v.Type())
			fb.emitAssign(t, Rvalue{Kind: RvUse, Left: v, Type: v.Type()})
			v = Operand{Kind: OpCopy, Place: t}
		}
		p := fb.toPlace(v)
		fb.markPlaceTemp(e, p)
		return p
	}
}

// sliceByRangeValue lowers `base[r]` where r is a std range value rather than
// a range literal (`&self[index.range()]`, `let r = 1..3; &v[r]`): the slice
// of base between its bounds. ok is false when r is not a std range.
func (fb *fnBuilder) sliceByRangeValue(base Place, r Operand, mut bool) (Place, bool) {
	t := r.Type()
	if t == nil || t.Kind != TyStruct || base.Type == nil {
		return Place{}, false
	}
	td, st := fb.l.structDefs[t.Name], fb.l.structMap[t.Name]
	if td == nil || st == nil || td.Mod == nil || td.Mod.Crate != fb.l.cp.Std {
		return Place{}, false
	}
	var slTy *Type
	switch base.Type.Kind {
	case TyStr, TyString:
		slTy = StrTy
	case TyArray, TySlice, TyVec:
		slTy = &Type{Kind: TySlice, Elem: base.Type.Elem, Mut: mut}
	default:
		return Place{}, false
	}
	rp := fb.toPlace(r)
	field := func(name string) Operand {
		for i, f := range st.Fields {
			if f.Name == name {
				return fb.coerce(Operand{Kind: OpCopy, Place: Place{Local: rp.Local, Projs: append(append([]Projection{}, rp.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: name, Type: f.Type}), Type: f.Type}}, UsizeTy)
			}
		}
		return fb.intOp(0, UsizeTy)
	}
	inclusiveEnd := func() Operand {
		hi := fb.newTemp(UsizeTy)
		fb.emitAssign(hi, Rvalue{Kind: RvBinary, Op: "+", Left: field("end"), Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		return Operand{Kind: OpCopy, Place: hi}
	}
	rv := Rvalue{Kind: RvSlice, Place: base, Mut: mut, Type: slTy}
	switch td.Name {
	case "Range":
		rv.Left, rv.Right, rv.HasLo, rv.HasHi = field("start"), field("end"), true, true
	case "RangeFrom":
		rv.Left, rv.HasLo = field("start"), true
	case "RangeTo":
		rv.Right, rv.HasHi = field("end"), true
	case "RangeInclusive":
		rv.Left, rv.Right, rv.HasLo, rv.HasHi = field("start"), inclusiveEnd(), true, true
	case "RangeToInclusive":
		rv.Right, rv.HasHi = inclusiveEnd(), true
	case "RangeFull":
	default:
		return Place{}, false
	}
	tmp := fb.newTemp(slTy)
	fb.emitAssign(tmp, rv)
	return tmp, true
}

func (fb *fnBuilder) lowerIndexRead(x *syntax.IndexExpr) Operand {
	base := fb.lowerPlace(x.X)
	b := fb.derefPlaceIfRef(base)
	// HashMap indexing: `map[key]`
	if b.Type != nil && b.Type.Kind == TyHashMap {
		kOp := fb.mapKeyArg(x.Index, b.Type.Key)
		refMap := fb.refOfPlace(b, false)
		resTy := &Type{Kind: TyRef, Elem: b.Type.Val}
		tmp := fb.newTemp(resTy)
		fb.emitAssign(tmp, Rvalue{
			Kind:      RvIntrinsic,
			Intrinsic: "hashmap_index",
			Elems:     []Operand{{Kind: OpCopy, Place: refMap}, kOp},
			Type:      resTy,
		})
		// The indexed value itself (`let v = m[k]` copies it).
		return Operand{Kind: OpCopy, Place: fb.derefPlace(tmp)}
	}
	// Overloaded Index on user structs/enums for immutable reads!
	if b.Type != nil && (b.Type.Kind == TyStruct || b.Type.Kind == TyEnum) {
		if fn, st, sub := fb.userIndexMethod(b.Type, "Index", "index", x.Index); fn != nil {
			selfArg := Operand{Kind: OpCopy, Place: fb.refOfPlace(b, false)}
			res := fb.emitUserCall(fn, st, sub, &selfArg, []syntax.Expr{x.Index}, nil, x.Pos)
			if res.Type() != nil && res.Type().Kind == TyRef {
				return Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(res))}
			}
			return res
		}
	}
	p := fb.lowerPlace(x)
	return Operand{Kind: OpCopy, Place: p}
}

// userIndexMethod finds the `Index` / `IndexMut` method of a user type for
// an index expression: with several impls (regex's `Captures: Index<usize>`
// and `Index<&str>`), the one whose trait argument is the index's type.
func (fb *fnBuilder) userIndexMethod(ty *Type, trait, method string, idx syntax.Expr) (*interp.FnDef, *Type, map[string]*Type) {
	it := fb.syntacticExprType(idx)
	if it == nil {
		if lit, ok := unwrapParens(idx).(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && lit.Suffix == "" {
			it = UsizeTy
		}
	}
	if it != nil {
		if fn, st, sub := fb.l.lookupTraitMethodWithTraitArgs(ty, trait, method, []*Type{it}); fn != nil {
			return fn, st, sub
		}
	}
	return fb.l.lookupTraitMethod(ty, trait, method)
}

// userIndexOnBuiltin lowers `slice[idx]` / `s[idx]` whose index is a user
// type through a user `impl Index<Idx> for [T]` / `for str` (regex-automata's
// `haystack[span]`); an array base unsizes to its slice. IndexMut is used
// when the place is written or mutably borrowed. idxOp, when set, is the
// already lowered index.
func (fb *fnBuilder) userIndexOnBuiltin(base Place, x *syntax.IndexExpr, idxOp *Operand) (Place, bool) {
	if base.Type == nil {
		return Place{}, false
	}
	var it *Type
	if idxOp != nil {
		it = idxOp.Type()
	} else {
		it = fb.syntacticExprType(x.Index)
	}
	if it == nil || (it.Kind != TyStruct && it.Kind != TyEnum) {
		return Place{}, false
	}
	mut := fb.mutPlace
	var selfTy *Type
	var self Operand
	switch base.Type.Kind {
	case TySlice, TyStr:
		selfTy, self = base.Type, Operand{Kind: OpCopy, Place: base}
		if mut && base.Type.Kind == TySlice && !base.Type.Mut {
			// `b[pid] += 1` with `b: Box<[u8]>` (a slice value in MIR): the
			// `&mut [T]` receiver of IndexMut is a full mutable reslice.
			selfTy = &Type{Kind: TySlice, Elem: base.Type.Elem, Mut: true}
			tmp := fb.newTemp(selfTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvSlice, Place: base, Mut: true, Type: selfTy})
			self = Operand{Kind: OpCopy, Place: tmp}
		}
	case TyArray:
		selfTy = &Type{Kind: TySlice, Elem: base.Type.Elem, Mut: mut}
		self = fb.placeAsSlice(base, mut)
	case TyVec:
		// `impl<T> Index<PatternID> for Vec<T>` takes `&Vec<T>`; else an
		// `impl .. for [T]` applies through the slice view.
		if fn, _, _ := fb.l.lookupTraitMethodWithTraitArgs(base.Type, "Index", "index", []*Type{it}); fn != nil {
			selfTy, self = base.Type, Operand{Kind: OpCopy, Place: fb.refOfPlace(base, mut)}
		} else {
			selfTy = &Type{Kind: TySlice, Elem: base.Type.Elem, Mut: mut}
			self = fb.placeAsSlice(base, mut)
		}
	default:
		return Place{}, false
	}
	if selfTy.Kind == TySlice {
		// An `impl .. for [T]` method takes `&self` / `&mut self`: a reference
		// to the (fat) slice value.
		self = Operand{Kind: OpCopy, Place: fb.refOfPlace(fb.toPlace(self), mut)}
	}
	try := func(trait, method string) (Place, bool) {
		fn, st, sub := fb.l.lookupTraitMethodWithTraitArgs(selfTy, trait, method, []*Type{it})
		if fn == nil {
			return Place{}, false
		}
		var res Operand
		if idxOp != nil {
			res = fb.emitUserCallOps(fn, st, sub, &self, []Operand{*idxOp}, nil, x.Pos)
		} else {
			res = fb.emitUserCall(fn, st, sub, &self, []syntax.Expr{x.Index}, nil, x.Pos)
		}
		if res.Type() != nil && res.Type().Kind == TyRef {
			return fb.derefPlace(fb.toPlace(res)), true
		}
		return fb.toPlace(res), true
	}
	if mut {
		if p, ok := try("IndexMut", "index_mut"); ok {
			return p, true
		}
	}
	return try("Index", "index")
}

func (fb *fnBuilder) derefStructPlace(base Place, mut bool, pos syntax.Pos) Place {
	if base.Type == nil || (base.Type.Kind != TyStruct && base.Type.Kind != TyEnum) {
		return base
	}
	var fn *interp.FnDef
	var st *Type
	var sub map[string]*Type
	useMut := false
	if mut {
		if f, s, sb := fb.l.lookupTraitMethod(base.Type, "DerefMut", "deref_mut"); f != nil {
			fn, st, sub, useMut = f, s, sb, true
		}
	}
	if fn == nil {
		if f, s, sb := fb.l.lookupTraitMethod(base.Type, "Deref", "deref"); f != nil {
			fn, st, sub = f, s, sb
		} else if f, s, sb := fb.l.lookupTraitMethod(base.Type, "DerefMut", "deref_mut"); f != nil {
			fn, st, sub, useMut = f, s, sb, true
		}
	}
	if fn == nil {
		return base
	}
	selfArg := Operand{Kind: OpCopy, Place: fb.refOfPlace(base, useMut)}
	res := fb.emitUserCallOps(fn, st, sub, &selfArg, nil, nil, pos)
	p := fb.toPlace(res)
	for p.Type != nil && (p.Type.Kind == TyRef || p.Type.Kind == TyBox || p.Type.Kind == TyRc) {
		p = fb.derefPlace(p)
	}
	return p
}

func (fb *fnBuilder) lowerSlice(baseExpr syntax.Expr, rng *syntax.RangeExpr, mut bool) Operand {
	return fb.lowerSliceWant(baseExpr, rng, mut, nil)
}

func (fb *fnBuilder) lowerSliceWant(baseExpr syntax.Expr, rng *syntax.RangeExpr, mut bool, want *Type) Operand {
	extend := fb.extendRefTemp
	fb.extendRefTemp = false
	var base Place
	defer func() {
		// `let r = &[D(1), D(2)][..];`: the array temporary is extended.
		if extend && !isPlaceExpr(baseExpr) && base.Type != nil && !fb.termSet(fb.cur) {
			fb.holdTemp(Operand{Kind: OpCopy, Place: base})
		}
	}()
	if want != nil && want.Kind == TySlice && want.Elem != nil {
		if _, isArr := unwrapParens(baseExpr).(*syntax.ArrayExpr); isArr {
			base = fb.toPlace(fb.lowerExpr(baseExpr, &Type{Kind: TyArray, Elem: want.Elem}))
		}
	}
	if base.Type == nil {
		base = fb.lowerPlace(baseExpr)
	}
	if fb.termSet(fb.cur) {
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
	}
	for base.Type != nil && (base.Type.Kind == TyRef || base.Type.Kind == TyBox || base.Type.Kind == TyRc) {
		base = fb.derefPlace(base)
	}
	if base.Type != nil && (base.Type.Kind == TyStruct || base.Type.Kind == TyEnum) {
		base = fb.derefStructPlace(base, mut, rng.Pos)
	}
	var elemTy *Type
	var outTy *Type
	switch base.Type.Kind {
	case TyStr, TyString:
		outTy = StrTy
	case TyVec, TySlice, TyArray:
		elemTy = base.Type.Elem
		outTy = &Type{Kind: TySlice, Elem: elemTy, Mut: mut}
	default:
		outTy = &Type{Kind: TySlice, Elem: U8Ty, Mut: mut}
	}
	rv := Rvalue{Kind: RvSlice, Place: base, Mut: mut, Inclusive: rng.Inclusive, Type: outTy}
	if rng.Lo != nil {
		rv.Left = fb.coerce(fb.lowerExpr(rng.Lo, UsizeTy), UsizeTy)
		rv.HasLo = true
	}
	if rng.Hi != nil {
		rv.Right = fb.coerce(fb.lowerExpr(rng.Hi, UsizeTy), UsizeTy)
		rv.HasHi = true
	}
	tmp := fb.newTemp(outTy)
	fb.emitAssign(tmp, rv)
	return Operand{Kind: OpCopy, Place: tmp}
}

func (fb *fnBuilder) lowerBinary(x *syntax.BinaryExpr, want *Type) Operand {
	// Short-circuiting && and ||
	if x.Op == "&&" || x.Op == "||" {
		lhs := fb.lowerTerminating(x.L, BoolTy)
		res := fb.newTemp(BoolTy)
		rhsBB := fb.newBlock()
		shortBB := fb.newBlock()
		joinBB := fb.newBlock()
		if x.Op == "&&" {
			fb.terminate(Terminator{
				Kind:      TermSwitchInt,
				Discr:     lhs,
				Targets:   []SwitchTarget{{Value: 1, Target: rhsBB}},
				Otherwise: shortBB,
			})
			fb.cur = shortBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(false), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		} else {
			fb.terminate(Terminator{
				Kind:      TermSwitchInt,
				Discr:     lhs,
				Targets:   []SwitchTarget{{Value: 1, Target: shortBB}},
				Otherwise: rhsBB,
			})
			fb.cur = shortBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(true), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		}
		fb.cur = rhsBB
		fb.condExtra++
		rhs := fb.lowerTerminating(x.R, BoolTy)
		fb.condExtra--
		fb.emitAssign(res, Rvalue{Kind: RvUse, Left: rhs, Type: BoolTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = joinBB
		return Operand{Kind: OpCopy, Place: res}
	}

	isCmp := x.Op == "==" || x.Op == "!=" || x.Op == "<" || x.Op == "<=" || x.Op == ">" || x.Op == ">="
	var opWant *Type
	if !isCmp {
		opWant = want
		if want != nil && want.Kind == TyHashSet {
			// `&a | &b`: the operands are set references, not the result type.
			opWant = nil
		}
	} else if isVecInit(x.L) || isArrayLit(x.L) {
		// `vec![17] == v` with v: Vec<u8>: the literal takes the other
		// side's element type (read syntactically, so the right operand is
		// still evaluated second).
		if rt := fb.syntacticExprType(x.R); rt != nil && !isDefaultGenericTy(rt) {
			opWant = seqLitHint(x.L, rt)
		}
		// `[1u8; _] == [1, 1, 1]`: the inferred length is the other literal's.
		if rep, ok := unwrapParens(x.L).(*syntax.ArrayRepeatExpr); ok && opWant == nil {
			if _, infer := unwrapParens(rep.Len).(*syntax.UnderscoreExpr); infer {
				if ra, ok := unwrapParens(x.R).(*syntax.ArrayExpr); ok {
					opWant = &Type{Kind: TyArray, Len: int64(len(ra.Elems))}
				}
			}
		}
	}
	lhs := fb.lowerExpr(x.L, opWant)
	if (x.Op == "==" || x.Op == "!=") && lhs.Type() != nil && lhs.Type().Kind == TyDynTrait {
		if op, ok := fb.dynEq(lhs, x); ok {
			return op
		}
	}
	// Auto-deref references / Box / Rc on numeric / cmp ops (e.g. `r * r`, `Box::new(100) < Box::new(101)`)
	for lhs.Type() != nil && (lhs.Type().Kind == TyRef || lhs.Type().Kind == TyBox || lhs.Type().Kind == TyRc) && lhs.Type().Elem != nil && (lhs.Type().Elem.IsNumeric() || lhs.Type().Elem.Kind == TyBool || lhs.Type().Elem.Kind == TyChar || lhs.Type().Elem.Kind == TyStr || lhs.Type().Elem.Kind == TyString) {
		dp := fb.derefPlace(fb.toPlace(lhs))
		lhs = Operand{Kind: OpCopy, Place: dp}
	}
	// Rust evaluates the left operand before the right (`*x + { *x = 2; 1 }`
	// reads the old *x): read a scalar place now when the right side is more
	// than a literal or path, since it may write that place.
	if lt := lhs.Type(); lhs.Kind == OpCopy && lt != nil && (lt.IsNumeric() || lt.Kind == TyBool || lt.Kind == TyChar) {
		switch unwrapParens(x.R).(type) {
		case *syntax.LitExpr, *syntax.PathExpr:
		default:
			snap := fb.newTemp(lt)
			fb.emitAssign(snap, Rvalue{Kind: RvUse, Left: lhs, Type: lt})
			lhs = Operand{Kind: OpCopy, Place: snap}
		}
	}
	rWant := lhs.Type()
	if x.Op == "<<" || x.Op == ">>" {
		rWant = U32Ty
	} else if x.Op == "+" && rWant != nil && rWant.Kind == TyString {
		// `String + &str`: an `if` / `match` operand's arms are `&str`.
		rWant = StrTy
	} else if isCmp && isDefaultGenericTy(rWant) {
		// A still-placeholder lhs (`let mut prev = None;`) is typed by the
		// right side, not the other way round.
		rWant = nil
	}
	rhs := fb.lowerExpr(x.R, rWant)
	for rhs.Type() != nil && (rhs.Type().Kind == TyRef || rhs.Type().Kind == TyBox || rhs.Type().Kind == TyRc) && rhs.Type().Elem != nil && (rhs.Type().Elem.IsNumeric() || rhs.Type().Elem.Kind == TyBool || rhs.Type().Elem.Kind == TyChar || rhs.Type().Elem.Kind == TyStr || rhs.Type().Elem.Kind == TyString) {
		dp := fb.derefPlace(fb.toPlace(rhs))
		rhs = Operand{Kind: OpCopy, Place: dp}
	}
	// `let mut prev = None; .. if prev != Some(class)`: the comparison is the
	// first use that types the local (aho-corasick sparse_iter).
	if isCmp {
		refine := func(a, b Operand) Operand {
			at, bt := a.Type(), b.Type()
			if a.Kind == OpCopy && len(a.Place.Projs) == 0 && at != nil && bt != nil && at.Kind == bt.Kind && isDefaultGenericTy(at) && !isDefaultGenericTy(bt) && completeOrNil(bt) != nil {
				fb.refineLocalType(a.Place.Local, bt)
				a.Place.Type = bt
			}
			return a
		}
		lhs = refine(lhs, rhs)
		rhs = refine(rhs, lhs)
	}
	// If lhs was an untyped-defaulted int/float constant and rhs has a concrete numeric type, coerce lhs to rhs!
	if !TypeEq(lhs.Type(), rhs.Type()) && x.Op != "<<" && x.Op != ">>" {
		if lhs.Kind == OpConst && rhs.Type() != nil && rhs.Type().IsNumeric() {
			lhs = fb.coerce(lhs, rhs.Type())
		} else if rhs.Kind == OpConst && lhs.Type() != nil && lhs.Type().IsNumeric() {
			rhs = fb.coerce(rhs, lhs.Type())
		}
	}
	if !isCmp {
		if op, ok := fb.lowerSetOperator(x.Op, lhs, rhs, x.Pos); ok {
			return op
		}
	} else if x.Op != "==" && x.Op != "!=" {
		if op, ok := fb.lowerSetCompare(x.Op, lhs, rhs, x.Pos); ok {
			return op
		}
	}
	// Auto-deref references to Wrapping<T>
	if lhs.Type() != nil && lhs.Type().Kind == TyRef && isWrappingType(lhs.Type().Elem) {
		lhs = Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(lhs))}
	}
	if rhs.Type() != nil && rhs.Type().Kind == TyRef && isWrappingType(rhs.Type().Elem) {
		rhs = Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(rhs))}
	}
	// Wrapping<T> arithmetic / bitwise / shift / comparison ops
	if isWrappingType(lhs.Type()) {
		wty := lhs.Type()
		sd := fb.l.structMap[wty.Name]
		if sd != nil && len(sd.Fields) == 1 {
			elemTy := sd.Fields[0].Type
			lp := fb.toPlace(lhs)
			lf := Place{Local: lp.Local, Projs: append(append([]Projection{}, lp.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "0", Type: elemTy}), Type: elemTy}
			lVal := Operand{Kind: OpCopy, Place: lf}
			var rVal Operand
			if isWrappingType(rhs.Type()) {
				rp := fb.toPlace(rhs)
				rf := Place{Local: rp.Local, Projs: append(append([]Projection{}, rp.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "0", Type: elemTy}), Type: elemTy}
				rVal = Operand{Kind: OpCopy, Place: rf}
			} else {
				rVal = rhs
			}
			if isCmp {
				tmp := fb.newTemp(BoolTy)
				fb.emitAssign(tmp, Rvalue{Kind: RvBinary, Op: x.Op, Left: lVal, Right: fb.coerce(rVal, elemTy), Type: BoolTy})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			var innerRes Place
			switch x.Op {
			case "+":
				innerRes = fb.newTemp(elemTy)
				fb.emitAssign(innerRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_add", Elems: []Operand{lVal, fb.coerce(rVal, elemTy)}, Type: elemTy})
			case "-":
				innerRes = fb.newTemp(elemTy)
				fb.emitAssign(innerRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_sub", Elems: []Operand{lVal, fb.coerce(rVal, elemTy)}, Type: elemTy})
			case "*":
				innerRes = fb.newTemp(elemTy)
				fb.emitAssign(innerRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_mul", Elems: []Operand{lVal, fb.coerce(rVal, elemTy)}, Type: elemTy})
			case "<<":
				innerRes = fb.newTemp(elemTy)
				fb.emitAssign(innerRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_shl", Elems: []Operand{lVal, fb.coerce(rVal, U32Ty)}, Type: elemTy})
			case ">>":
				innerRes = fb.newTemp(elemTy)
				fb.emitAssign(innerRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_shr", Elems: []Operand{lVal, fb.coerce(rVal, U32Ty)}, Type: elemTy})
			default:
				innerRes = fb.newTemp(elemTy)
				fb.emitAssign(innerRes, Rvalue{Kind: RvBinary, Op: x.Op, Left: lVal, Right: fb.coerce(rVal, elemTy), Type: elemTy})
			}
			out := fb.newTemp(wty)
			fb.emitAssign(out, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: wty.Name, Elems: []Operand{{Kind: OpCopy, Place: innerRes}}, Type: wty})
			return Operand{Kind: OpCopy, Place: out}
		}
	}
	// String + &str (Add<&str> for String)
	if x.Op == "+" && lhs.Type() != nil && lhs.Type().Kind == TyString && rhs.Type() != nil && (rhs.Type().Kind == TyStr || rhs.Type().Kind == TyString) {
		rStr := rhs
		if rhs.Type().Kind == TyString {
			rStr = fb.coerce(rhs, StrTy)
		}
		out := fb.newTemp(StringTy)
		fb.markMoved(lhs)
		fb.emitAssign(out, Rvalue{Kind: RvUse, Left: lhs, Type: StringTy})
		refP := fb.refOfPlace(out, true)
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: refP}, rStr}, Type: UnitTy})
		return Operand{Kind: OpCopy, Place: out}
	}
	// Overloaded operator traits on user structs/enums, and std types
	// compared to one (`impl PartialEq<OsStr> for str`: `*s == os`).
	isUserTy := func(t *Type) bool {
		for t != nil && t.Kind == TyRef {
			t = t.Elem
		}
		return t != nil && (t.Kind == TyStruct || t.Kind == TyEnum)
	}
	if lhs.Type() != nil && (lhs.Type().Kind == TyStruct || lhs.Type().Kind == TyEnum || (lhs.Type().Kind == TyRef && lhs.Type().Elem != nil && (lhs.Type().Elem.Kind == TyStruct || lhs.Type().Elem.Kind == TyEnum)) || isUserTy(rhs.Type())) {
		traitName, methodName := binOpTrait(x.Op)
		if traitName != "" {
			isRelOp := x.Op == "==" || x.Op == "!=" || x.Op == "<" || x.Op == "<=" || x.Op == ">" || x.Op == ">="
			matchArgTy := rhs.Type()
			if isRelOp && matchArgTy != nil && matchArgTy.Kind != TyRef && matchArgTy.Kind != TyStr && matchArgTy.Kind != TySlice {
				matchArgTy = &Type{Kind: TyRef, Elem: matchArgTy}
			}
			if fn, st, sub := fb.l.lookupTraitMethodMatching(lhs.Type(), traitName, methodName, []*Type{matchArgTy}, want); fn != nil {
				if isRelOp {
					fb.markOperandTemp(x.L, lhs)
					fb.markOperandTemp(x.R, rhs)
					var lRef Operand
					if st != nil && st.Kind == TyRef && lhs.Type() != nil && lhs.Type().Kind == TyRef {
						lRef = Operand{Kind: OpCopy, Place: fb.refOfPlace(fb.toPlace(lhs), false)}
					} else {
						lRef = Operand{Kind: OpCopy, Place: fb.refOfPlace(fb.derefPlaceIfRef(fb.toPlace(lhs)), false)}
					}
					rArg := rhs
					if rArg.Type() != nil && rArg.Type().Kind != TyStr && rArg.Type().Kind != TySlice {
						rArg = Operand{Kind: OpCopy, Place: fb.refOfPlace(fb.derefPlaceIfRef(fb.toPlace(rhs)), false)}
					}
					res := fb.emitUserCallOps(fn, st, sub, &lRef, []Operand{rArg}, BoolTy, x.Pos)
					if x.Op == "!=" {
						neg := fb.newTemp(BoolTy)
						fb.emitAssign(neg, Rvalue{Kind: RvUnary, Op: "!", Left: res, Type: BoolTy})
						return Operand{Kind: OpCopy, Place: neg}
					}
					return res
				}
				return fb.emitUserCallOps(fn, st, sub, &lhs, []Operand{rhs}, want, x.Pos)
			}
			// Fallback for `<`/`<=`/`>`/`>=` when type implements `PartialOrd::partial_cmp` without overriding `lt`/`le`/`gt`/`ge`.
			if traitName == "PartialOrd" {
				if fn, st, sub := fb.l.lookupTraitMethodMatching(lhs.Type(), "PartialOrd", "partial_cmp", []*Type{matchArgTy}, nil); fn != nil {
					var lRef Operand
					if st != nil && st.Kind == TyRef && lhs.Type() != nil && lhs.Type().Kind == TyRef {
						lRef = Operand{Kind: OpCopy, Place: fb.refOfPlace(fb.toPlace(lhs), false)}
					} else {
						lRef = Operand{Kind: OpCopy, Place: fb.refOfPlace(fb.derefPlaceIfRef(fb.toPlace(lhs)), false)}
					}
					rArg := rhs
					if rArg.Type() != nil && rArg.Type().Kind != TyStr && rArg.Type().Kind != TySlice {
						rArg = Operand{Kind: OpCopy, Place: fb.refOfPlace(fb.derefPlaceIfRef(fb.toPlace(rhs)), false)}
					}
					opt := fb.toPlace(fb.emitUserCallOps(fn, st, sub, &lRef, []Operand{rArg}, nil, x.Pos))
					if opt.Type != nil && opt.Type.Kind == TyOption {
						res := fb.newTemp(BoolTy)
						disc := fb.newTemp(I32Ty)
						fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: opt, Type: I32Ty})
						someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
						fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
						fb.cur = someBB
						valF := Place{Local: opt.Local, Projs: append(append([]Projection{}, opt.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: opt.Type.Elem}), Type: opt.Type.Elem}
						ordDisc := fb.newTemp(I64Ty)
						fb.emitAssign(ordDisc, Rvalue{Kind: RvDiscriminant, Place: valF, Type: I64Ty})
						fb.emitAssign(res, Rvalue{Kind: RvBinary, Op: x.Op, Left: Operand{Kind: OpCopy, Place: ordDisc}, Right: fb.intOp(0, I64Ty), Type: BoolTy})
						fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
						fb.cur = noneBB
						fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(false), Type: BoolTy})
						fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
						fb.cur = joinBB
						return Operand{Kind: OpCopy, Place: res}
					}
				}
			}
		}
	}
	resTy := lhs.Type()
	if isCmp {
		resTy = BoolTy
	}
	tmp := fb.newTemp(resTy)
	fb.emitAssign(tmp, Rvalue{Kind: RvBinary, Op: x.Op, Left: lhs, Right: rhs, Type: resTy})
	return Operand{Kind: OpCopy, Place: tmp}
}

func binOpTrait(op string) (string, string) {
	switch op {
	case "+":
		return "Add", "add"
	case "-":
		return "Sub", "sub"
	case "*":
		return "Mul", "mul"
	case "/":
		return "Div", "div"
	case "%":
		return "Rem", "rem"
	case "&":
		return "BitAnd", "bitand"
	case "|":
		return "BitOr", "bitor"
	case "^":
		return "BitXor", "bitxor"
	case "<<":
		return "Shl", "shl"
	case ">>":
		return "Shr", "shr"
	case "==", "!=":
		return "PartialEq", "eq"
	case "<":
		return "PartialOrd", "lt"
	case "<=":
		return "PartialOrd", "le"
	case ">":
		return "PartialOrd", "gt"
	case ">=":
		return "PartialOrd", "ge"
	}
	return "", ""
}

func assignOpTrait(op string) (string, string) {
	switch op {
	case "+=":
		return "AddAssign", "add_assign"
	case "-=":
		return "SubAssign", "sub_assign"
	case "*=":
		return "MulAssign", "mul_assign"
	case "/=":
		return "DivAssign", "div_assign"
	case "%=":
		return "RemAssign", "rem_assign"
	case "&=":
		return "BitAndAssign", "bitand_assign"
	case "|=":
		return "BitOrAssign", "bitor_assign"
	case "^=":
		return "BitXorAssign", "bitxor_assign"
	case "<<=":
		return "ShlAssign", "shl_assign"
	case ">>=":
		return "ShrAssign", "shr_assign"
	}
	return "", ""
}

func (fb *fnBuilder) lowerAssign(x *syntax.AssignExpr) Operand {
	if _, ok := unwrapParens(x.L).(*syntax.UnderscoreExpr); ok {
		fb.lowerExpr(x.R, nil)
		return fb.unitOp()
	}
	// Destructuring assignment: `(a, b) = ..`, `[x, .., y] = ..`,
	// `S { f, .. } = ..`, `T(a, _) = ..`. The rhs is evaluated first, then
	// assigned into each target.
	if x.Op == "=" && isDestructuringTarget(x.L) {
		rhs := fb.toPlace(fb.lowerExpr(x.R, nil))
		fb.destructAssign(x.L, rhs)
		return fb.unitOp()
	}
	var dst Place
	var rhs Operand
	if hasEffects(x.L) {
		dst, rhs = fb.lowerAssignOrdered(x)
	} else {
		dst = fb.lowerMutPlace(x.L)
		rhsWant := dst.Type
		if len(dst.Projs) == 0 && x.Op == "=" && (dst.Type == nil || dst.Type.Kind == TyUnit || isDefaultGenericTy(dst.Type)) {
			rhsWant = nil
		}
		loose := x.Op == "=" && fb.loosePlaceholderElemDst(dst)
		if loose {
			rhsWant = loosenTupleLiterals(dst.Type)
		}
		rhs = fb.lowerExpr(x.R, rhsWant)
		if loose && !fb.termSet(fb.cur) {
			dst = fb.refinePlaceholderElem(dst, rhs.Type())
		}
	}
	if fb.termSet(fb.cur) {
		return fb.unitOp()
	}
	if x.Op == "=" {
		fb.assignInto(dst, rhs)
		return fb.unitOp()
	}
	if len(dst.Projs) == 0 && (dst.Type == nil || dst.Type.Kind == TyUnit) && rhs.Type() != nil && rhs.Type().Kind != TyUnit && rhs.Type().Kind != TyNever {
		dst.Type = rhs.Type()
		fb.fn.Locals[dst.Local].Type = rhs.Type()
	}
	rhs = fb.coerce(rhs, dst.Type)
	// String += &str
	if x.Op == "+=" && dst.Type != nil && dst.Type.Kind == TyString && rhs.Type() != nil && (rhs.Type().Kind == TyStr || rhs.Type().Kind == TyString) {
		rStr := rhs
		if rhs.Type().Kind == TyString {
			rStr = fb.coerce(rhs, StrTy)
		}
		refP := fb.refOfPlace(dst, true)
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: refP}, rStr}, Type: UnitTy})
		return fb.unitOp()
	}
	if x.Op != "=" && isWrappingType(dst.Type) {
		sd := fb.l.structMap[dst.Type.Name]
		if sd != nil && len(sd.Fields) == 1 {
			elemTy := sd.Fields[0].Type
			df := Place{Local: dst.Local, Projs: append(append([]Projection{}, dst.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "0", Type: elemTy}), Type: elemTy}
			lVal := Operand{Kind: OpCopy, Place: df}
			var rVal Operand
			if isWrappingType(rhs.Type()) {
				rp := fb.toPlace(rhs)
				rf := Place{Local: rp.Local, Projs: append(append([]Projection{}, rp.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "0", Type: elemTy}), Type: elemTy}
				rVal = Operand{Kind: OpCopy, Place: rf}
			} else {
				rVal = rhs
			}
			op := strings.TrimSuffix(x.Op, "=")
			innerRes := fb.newTemp(elemTy)
			switch op {
			case "+":
				fb.emitAssign(innerRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_add", Elems: []Operand{lVal, fb.coerce(rVal, elemTy)}, Type: elemTy})
			case "-":
				fb.emitAssign(innerRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_sub", Elems: []Operand{lVal, fb.coerce(rVal, elemTy)}, Type: elemTy})
			case "*":
				fb.emitAssign(innerRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_mul", Elems: []Operand{lVal, fb.coerce(rVal, elemTy)}, Type: elemTy})
			case "<<":
				fb.emitAssign(innerRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_shl", Elems: []Operand{lVal, fb.coerce(rVal, U32Ty)}, Type: elemTy})
			case ">>":
				fb.emitAssign(innerRes, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_shr", Elems: []Operand{lVal, fb.coerce(rVal, U32Ty)}, Type: elemTy})
			default:
				fb.emitAssign(innerRes, Rvalue{Kind: RvBinary, Op: op, Left: lVal, Right: fb.coerce(rVal, elemTy), Type: elemTy})
			}
			fb.emitAssign(df, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: innerRes}, Type: elemTy})
			return fb.unitOp()
		}
	}
	// Compound assignment (+=, -=, *=, /=, %=, &=, |=, ^=, <<=, >>=)
	if dst.Type != nil && (dst.Type.Kind == TyStruct || dst.Type.Kind == TyEnum) {
		if tName, mName := assignOpTrait(x.Op); tName != "" {
			if fn, st, sub := fb.l.lookupTraitMethod(dst.Type, tName, mName); fn != nil {
				selfArg := Operand{Kind: OpCopy, Place: fb.refOfPlace(dst, true)}
				fb.emitUserCallOps(fn, st, sub, &selfArg, []Operand{rhs}, UnitTy, x.Pos)
				return fb.unitOp()
			}
		}
	}
	binOp := strings.TrimSuffix(x.Op, "=")
	tmp := fb.newTemp(dst.Type)
	fb.emitAssign(tmp, Rvalue{
		Kind:  RvBinary,
		Op:    binOp,
		Left:  Operand{Kind: OpCopy, Place: dst},
		Right: rhs,
		Type:  dst.Type,
	})
	fb.emitAssign(dst, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: tmp}, Type: dst.Type})
	return fb.unitOp()
}

// lowerMutPlace lowers e as a place that is written or mutably borrowed: a
// deref of a user type in it goes through DerefMut.
func (fb *fnBuilder) lowerMutPlace(e syntax.Expr) Place {
	saved := fb.mutPlace
	fb.mutPlace = true
	p := fb.lowerPlace(e)
	fb.mutPlace = saved
	return p
}

// lowerAssignOrdered lowers `place = value` / `place op= value` whose
// assignee has effects (`*{ x = z; &mut *y } = x`, `{ log(); w }.0 += v`).
// rustc evaluates the value first for `=` and for primitive compound
// assignment, the place first for an overloaded `op=` (including one on a
// generic parameter that is instantiated with a primitive). The place's
// type, known once it is lowered, picks the order: both are lowered into
// their own block chains, then wired in evaluation order. A value read
// from a place is snapshotted so the assignee's effects cannot change it.
func (fb *fnBuilder) lowerAssignOrdered(x *syntax.AssignExpr) (Place, Operand) {
	start := fb.cur
	lBB := fb.newBlock()
	fb.cur = lBB
	dst := fb.lowerMutPlace(x.L)
	lEnd := fb.cur
	rBB := fb.newBlock()
	fb.cur = rBB
	want := dst.Type
	if len(dst.Projs) == 0 && x.Op == "=" && (dst.Type == nil || dst.Type.Kind == TyUnit || isDefaultGenericTy(dst.Type)) {
		want = nil
	}
	v := fb.lowerExpr(x.R, want)
	if !fb.termSet(fb.cur) && v.Kind == OpCopy && v.Type() != nil {
		snap := fb.newTemp(v.Type())
		fb.emitAssign(snap, Rvalue{Kind: RvUse, Left: v, Type: v.Type()})
		fb.markMoved(v)
		v = Operand{Kind: OpCopy, Place: snap}
	}
	rEnd := fb.cur
	t := dst.Type
	prim := t != nil && (t.IsNumeric() || t.Kind == TyBool || t.Kind == TyChar)
	for _, ta := range fb.tyArgs {
		if prim && TypeEq(ta, t) {
			prim = false
		}
	}
	rhsFirst := x.Op == "=" || prim
	join := fb.newBlock()
	link := func(from, to BlockID) {
		fb.cur = from
		if !fb.termSet(from) {
			fb.terminate(Terminator{Kind: TermGoto, Target: to})
		}
	}
	if rhsFirst {
		link(start, rBB)
		link(rEnd, lBB)
		link(lEnd, join)
	} else {
		link(start, lBB)
		link(lEnd, rBB)
		link(rEnd, join)
	}
	fb.cur = join
	return dst, v
}

// hasEffects reports whether evaluating the assignee e may change the value
// already computed for the rhs (a block or a nested assignment inside it).
func hasEffects(e syntax.Expr) bool {
	found := false
	interp.VisitSyntax(e, func(n any) bool {
		switch n.(type) {
		case *syntax.BlockExpr, *syntax.AssignExpr:
			found = true
		}
		return !found
	})
	return found
}

// assignInto stores rhs into dst for `dst = rhs`: a late-initialized
// unannotated local adopts rhs's type, the previous value is dropped unless
// dst holds none (declared uninitialized or moved out), and rhs is moved.
func (fb *fnBuilder) assignInto(dst Place, rhs Operand) {
	wasLateInit := false
	// `let mut x; x = val;` or `let mut x = None; x = Some(val);`: adopt rhs's concrete type.
	if len(dst.Projs) == 0 && isDefaultGenericTy(dst.Type) && rhs.Type() != nil && rhs.Type().Kind == dst.Type.Kind && !isDefaultGenericTy(rhs.Type()) {
		fb.refineLocalType(dst.Local, rhs.Type())
		dst.Type = rhs.Type()
	}
	if len(dst.Projs) == 0 && (dst.Type == nil || dst.Type.Kind == TyUnit) && rhs.Type() != nil && rhs.Type().Kind != TyUnit && rhs.Type().Kind != TyNever {
		dst.Type = rhs.Type()
		fb.fn.Locals[dst.Local].Type = rhs.Type()
		wasLateInit = true
	}
	rhs = fb.coerce(rhs, dst.Type)
	fb.markMoved(rhs)
	if !wasLateInit && fb.l.needsDrop(dst.Type) {
		if len(dst.Projs) == 0 && !(fb.fn.Locals[dst.Local].Type != nil && fb.fn.Locals[dst.Local].Type.NoDrop) {
			fb.emitDropLocal(dst.Local)
		} else if len(dst.Projs) == 0 {
			// `*m = S(2)` with m: ManuallyDrop<S> (erased to S, the local
			// NoDrop): the assignment drops the old inner value.
			fb.emitDropPlace(dst)
		} else if !fb.reinitPartial(dst) {
			fb.emitDropPlace(dst)
		}
	}
	if len(dst.Projs) == 0 {
		if fb.movedLocals != nil {
			delete(fb.movedLocals, dst.Local)
		}
		delete(fb.partMoved, dst.Local)
	}
	fb.emitAssign(dst, Rvalue{Kind: RvUse, Left: rhs, Type: dst.Type})
	if len(dst.Projs) == 0 {
		if f := fb.dropFlags[dst.Local]; f != nil {
			fb.setFlag(f, false)
		}
	}
}

// isDestructuringTarget reports whether the lhs of `=` is a destructuring
// pattern written as an expression (tuple, array, struct or tuple struct,
// or `(..)`, which matches anything).
func isDestructuringTarget(e syntax.Expr) bool {
	switch x := unwrapParens(e).(type) {
	case *syntax.TupleExpr, *syntax.ArrayExpr, *syntax.StructExpr:
		return true
	case *syntax.RangeExpr:
		return x.Lo == nil && x.Hi == nil && !x.Inclusive
	case *syntax.CallExpr:
		_, isPath := unwrapParens(x.Fn).(*syntax.PathExpr)
		return isPath
	}
	return false
}

// isRestExpr reports whether e is the `..` element of a destructuring
// tuple/array/tuple-struct target (a parenthesized `(..)` is a target).
func isRestExpr(e syntax.Expr) bool {
	r, ok := e.(*syntax.RangeExpr)
	return ok && r.Lo == nil && r.Hi == nil && !r.Inclusive
}

// destructAssign assigns the parts of src to the targets of lhs, a
// destructuring assignment pattern (`_` skips a part, `..` the middle).
func (fb *fnBuilder) destructAssign(lhs syntax.Expr, src Place) {
	sub := func(pr Projection) Place {
		return Place{Local: src.Local, Projs: append(append([]Projection{}, src.Projs...), pr), Type: pr.Type}
	}
	// positional maps targets (at most one `..`) onto count parts.
	positional := func(targets []syntax.Expr, count int, part func(i int) Place) {
		rest := -1
		for i, t := range targets {
			if isRestExpr(t) {
				rest = i
			}
		}
		for i, t := range targets {
			if i == rest {
				continue
			}
			idx := i
			if rest >= 0 && i > rest {
				idx = count - (len(targets) - i)
			}
			if idx >= 0 && idx < count {
				fb.destructAssign(t, part(idx))
			}
		}
	}
	st := src.Type
	switch x := unwrapParens(lhs).(type) {
	case *syntax.UnderscoreExpr:
		return
	case *syntax.RangeExpr:
		if x.Lo == nil && x.Hi == nil && !x.Inclusive {
			return
		}
	case *syntax.TupleExpr:
		if st != nil && st.Kind == TyTuple {
			positional(x.Elems, len(st.Elems), func(i int) Place {
				return sub(Projection{Kind: ProjField, FieldIdx: i, Type: st.Elems[i]})
			})
			return
		}
	case *syntax.ArrayExpr:
		if st != nil && st.Kind == TyArray {
			positional(x.Elems, int(st.Len), func(i int) Place {
				idx := fb.newTemp(UsizeTy)
				fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: fb.intOp(int64(i), UsizeTy), Type: UsizeTy})
				return sub(Projection{Kind: ProjIndex, IndexLocal: idx.Local, Type: st.Elem})
			})
			return
		}
	case *syntax.CallExpr:
		if st != nil && st.Kind == TyStruct {
			if sd := fb.l.structMap[st.Name]; sd != nil {
				positional(x.Args, len(sd.Fields), func(i int) Place {
					f := sd.Fields[i]
					return sub(Projection{Kind: ProjField, FieldIdx: i, FieldName: f.Name, Type: f.Type})
				})
				return
			}
		}
		// `Enum::Variant(a, b) = e` (an irrefutable variant: the only one).
		if pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr); ok && st != nil && st.Kind == TyEnum {
			if en := fb.l.enumMap[st.Name]; en != nil {
				vname := pe.Path.Segments[len(pe.Path.Segments)-1].Name
				for vi, v := range en.Variants {
					if v.Name != vname {
						continue
					}
					dp := sub(Projection{Kind: ProjDowncast, VariantIdx: vi, Type: st})
					positional(x.Args, len(v.Fields), func(i int) Place {
						f := v.Fields[i]
						return Place{Local: dp.Local, Projs: append(append([]Projection{}, dp.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: f.Name, Type: f.Type}), Type: f.Type}
					})
					return
				}
			}
		}
	case *syntax.StructExpr:
		if st != nil && st.Kind == TyStruct {
			if sd := fb.l.structMap[st.Name]; sd != nil {
				for _, fi := range x.Fields {
					target := fi.Value
					if target == nil {
						target = &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: fi.Pos}, Path: &syntax.Path{Pos: fi.Pos, Segments: []syntax.PathSegment{{Name: fi.Name, Pos: fi.Pos}}}}
					}
					for i, f := range sd.Fields {
						if f.Name == fi.Name {
							fb.destructAssign(target, sub(Projection{Kind: ProjField, FieldIdx: i, FieldName: f.Name, Type: f.Type}))
						}
					}
				}
				return
			}
		}
	}
	fb.assignInto(fb.lowerPlace(lhs), Operand{Kind: OpCopy, Place: src})
}

// sizedTailType is the struct type of literal x whose wanted type sty has an
// unsized tail (`Fat<[T]>`): the tail parameter takes the array length the
// tail field's initializer shows (`[1, 2, 3]`, `[0; 4]`, a nested literal);
// nil when it does not show one.
func (fb *fnBuilder) sizedTailType(sty *Type, x *syntax.StructExpr) *Type {
	td := fb.l.structDefs[sty.Name]
	si, ok := td.Item.(*syntax.StructItem)
	if !ok || len(si.Fields) == 0 {
		return nil
	}
	name := si.Fields[len(si.Fields)-1].Name
	if name == "" {
		name = strconv.Itoa(len(si.Fields) - 1)
	}
	var init syntax.Expr
	for _, f := range x.Fields {
		if f.Name == name {
			init = f.Value
			if init == nil {
				init = &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: f.Name}}}}
			}
		}
	}
	return fb.sizedTailFor(sty, init)
}

// sizedTailFor is sty (`Fat<[T]>`) with its unsized tail parameter sized by
// the tail field's initializer init; nil when init shows no length.
func (fb *fnBuilder) sizedTailFor(sty *Type, init syntax.Expr) *Type {
	td := fb.l.structDefs[sty.Name]
	sub := fb.l.structSubs[sty.Name]
	si, ok := td.Item.(*syntax.StructItem)
	if !ok || len(si.Fields) == 0 || sub == nil || init == nil {
		return nil
	}
	param := si.Fields[len(si.Fields)-1].Type.(*syntax.PathType).Path.Segments[0].Name
	cur := sub[param]
	var sized *Type
	switch e := unwrapParens(init).(type) {
	case *syntax.ArrayExpr:
		if cur != nil && cur.Kind == TySlice {
			sized = &Type{Kind: TyArray, Elem: cur.Elem, Len: int64(len(e.Elems))}
		}
	case *syntax.ArrayRepeatExpr:
		if n, ok := fb.l.evalConstInt(e.Len, fb.mod, fb.selfTy, fb.tyArgs); ok && cur != nil && cur.Kind == TySlice {
			sized = &Type{Kind: TyArray, Elem: cur.Elem, Len: n}
		}
	case *syntax.StructExpr:
		if cur != nil && cur.Kind == TyStruct && fb.l.hasUnsizedTail(cur) {
			sized = fb.sizedTailType(cur, e)
		}
	case *syntax.CallExpr:
		if cur != nil && cur.Kind == TyStruct && fb.l.hasUnsizedTail(cur) && len(e.Args) > 0 {
			sized = fb.sizedTailFor(cur, e.Args[len(e.Args)-1])
		}
	}
	if sized == nil {
		return nil
	}
	gargs := make([]*Type, len(td.Generics))
	for i, g := range td.Generics {
		gargs[i] = sub[g]
		if g == param {
			gargs[i] = sized
		}
	}
	return fb.l.instantiateTypeDef(td, gargs)
}

func (fb *fnBuilder) lowerStructExpr(x *syntax.StructExpr, want *Type) Operand {
	p := x.Path
	// Check if this is an enum struct-variant (`Shape::Circle { r: 1.5 }`,
	// or `AllocError { .. }` after `use TryReserveErrorKind::*`).
	isVariantPath := len(p.Segments) >= 2
	if len(p.Segments) == 1 && p.QSelf == nil {
		if _, isTD := fb.localTypes[p.Segments[0].Name]; !isTD {
			if td, isTD := fb.l.cp.ResolveType(p, fb.mod).(*interp.TypeDef); !isTD || td.Kind == interp.TDEnum {
				isVariantPath = true
			}
		}
	}
	buildVariant := func(ety *Type, idx int) Operand {
		ev := fb.l.enumMap[ety.Name].Variants[idx]
		elems := make([]Operand, len(ev.Fields))
		for fi, fld := range ev.Fields {
			for _, fiInit := range x.Fields {
				if fiInit.Name == fld.Name {
					var ve syntax.Expr = fiInit.Value
					if ve == nil {
						ve = &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: fiInit.Name}}}}
					}
					elems[fi] = fb.coerce(fb.lowerExpr(ve, fld.Type), fld.Type)
					break
				}
			}
		}
		tmp := fb.newTemp(ety)
		fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: ety.Name, VariantIdx: idx, Elems: elems, Type: ety})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// `Self::Add { a, b }` in an impl of the enum (clap's derived
	// Subcommand::from_arg_matches).
	if len(p.Segments) == 2 && p.QSelf == nil && p.Segments[0].Name == "Self" && fb.selfTy != nil && fb.selfTy.Kind == TyEnum {
		if en := fb.l.enumMap[fb.selfTy.Name]; en != nil {
			for vi, ev := range en.Variants {
				if ev.Name == p.Segments[1].Name {
					return buildVariant(fb.selfTy, vi)
				}
			}
		}
	}
	if isVariantPath {
		ent := fb.l.cp.ResolveValue(p, fb.mod)
		if vd, ok := ent.(*interp.VariantDef); ok {
			var gargs []*Type
			if want != nil && want.Kind == TyEnum {
				if sub, ok2 := fb.l.enumSubs[want.Name]; ok2 {
					for _, gp := range vd.Def.Generics {
						gargs = append(gargs, sub[gp])
					}
				}
			}
			return buildVariant(fb.l.instantiateTypeDef(vd.Def, gargs), vd.Idx)
		}
	}

	var sty *Type
	var preFieldOps map[string]Operand
	if len(p.Segments) == 1 {
		if td, ok := fb.localTypes[p.Segments[0].Name]; ok && (td.Kind == interp.TDStruct || td.Kind == interp.TDUnion) {
			if len(td.Generics) == 0 {
				sty = fb.l.instantiateTypeDef(td, nil)
			} else {
				gargs := make([]*Type, len(td.Generics))
				if p.Segments[0].Args != nil {
					gi := 0
					for _, a := range p.Segments[0].Args.Args {
						if a.Type != nil && gi < len(gargs) {
							gargs[gi] = fb.l.resolveType(a.Type, fb.mod, fb.selfTy, fb.tyArgs)
							gi++
						}
					}
				}
				for i, gp := range td.Generics {
					if gargs[i] == nil && fb.tyArgs != nil && fb.tyArgs[gp] != nil {
						gargs[i] = fb.tyArgs[gp]
					}
				}
				complete := true
				for _, g := range gargs {
					if g == nil {
						complete = false
					}
				}
				if complete {
					sty = fb.l.instantiateTypeDef(td, gargs)
				} else if want != nil && want.Kind == TyStruct && fb.l.structDefs[want.Name] == td {
					// `Foo { x: 10 }` wanted as Foo<u32> (a closure parameter
					// typed by its `Bar { x }` pattern).
					sty = want
				}
				// Otherwise the generic path below infers from the fields.
			}
		}
	}
	if sty == nil {
		// If struct is generic and no explicit turbofish args were provided, infer generic args from `want` or field initializers!
		lastSeg := p.Segments[len(p.Segments)-1]
		ent := fb.l.cp.ResolveType(p, fb.mod)
		// `S4 { x: 4, y: 'a' }` with `type S4<U> = S3<U, char>`: infer the
		// target struct's arguments, the alias's fixed ones given.
		var aliasSeed map[string]*Type
		if ta, ok := ent.(*interp.TypeAlias); ok && want == nil && len(ta.Generics) > 0 && !hasTypeOrConstArgs(lastSeg.Args) && ta.Item != nil {
			if tpt, isPT := ta.Item.Type.(*syntax.PathType); isPT && tpt.Path != nil {
				if ttd, isTD := fb.l.cp.ResolveType(tpt.Path, ta.Mod).(*interp.TypeDef); isTD && (ttd.Kind == interp.TDStruct || ttd.Kind == interp.TDUnion) && len(ttd.Generics) > 0 {
					aparams := map[string]bool{}
					for _, g := range ta.Generics {
						aparams[g] = true
					}
					aliasSeed = map[string]*Type{}
					if ga := tpt.Path.Segments[len(tpt.Path.Segments)-1].Args; ga != nil {
						i := 0
						for _, a := range ga.Args {
							if a.Type == nil || a.AssocName != "" {
								continue
							}
							if i < len(ttd.Generics) && !mentionsUnboundParam(a.Type, aparams, nil) {
								aliasSeed[ttd.Generics[i]] = fb.l.resolveType(a.Type, ta.Mod, nil, nil)
							}
							i++
						}
					}
					ent = ttd
				}
			}
		}
		if ent != nil {
			if td, ok := ent.(*interp.TypeDef); ok && (td.Kind == interp.TDStruct || td.Kind == interp.TDUnion) && len(td.Generics) > 0 && !hasTypeOrConstArgs(lastSeg.Args) {
				inferred := map[string]*Type{}
				for k, v := range aliasSeed {
					inferred[k] = v
				}
				gset := map[string]bool{}
				for _, gp := range td.Generics {
					gset[gp] = true
				}
				// Const params (`Tiny { bytes: [b'u', b's', 0] }` with
				// `struct Tiny<const N: usize> { bytes: [u8; N] }`) come from
				// want or the field values too.
				cset := map[string]bool{}
				if si, isSI := td.Item.(*syntax.StructItem); isSI {
					for _, gp := range si.Generics.Params {
						if gp.Kind == syntax.ConstParam {
							cset[gp.Name] = true
							delete(gset, gp.Name)
						}
					}
				}
				consts := map[string]int64{}
				if want != nil && want.Kind == TyStruct && fb.l.structDefs[want.Name] == td {
					if csub := fb.l.structSubs[want.Name]; csub != nil {
						for k, v := range csub {
							inferred[k] = v
						}
					}
					for k, v := range fb.l.structConstSubs[want.Name] {
						consts[k] = v
					}
				}
				// `Thing { a: 1, .. }` with `struct Thing<F: Foo> { a: F }` and Foo
				// implemented only for isize: rustc types the literal (and F)
				// through the bound, not as the i32 fallback.
				if si, ok := td.Item.(*syntax.StructItem); ok {
					for _, fiInit := range x.Fields {
						lit, ok := unwrapParens(fiInit.Value).(*syntax.LitExpr)
						if !ok || lit.Suffix != "" || (lit.Kind != syntax.LitInt && lit.Kind != syntax.LitFloat) {
							continue
						}
						for _, f := range td.Fields {
							if pt, ok := f.Type.(*syntax.PathType); ok && f.Name == fiInit.Name && pt.Path != nil && len(pt.Path.Segments) == 1 && gset[pt.Path.Segments[0].Name] {
								if h := fb.litBoundHint(boundTraitNames(si.Generics, pt.Path.Segments[0].Name), lit.Kind == syntax.LitFloat); h != nil {
									inferred[pt.Path.Segments[0].Name] = h
								}
							}
						}
					}
				}
				if len(inferred) < len(gset) || len(consts) < len(cset) {
					preFieldOps = map[string]Operand{}
					for _, fiInit := range x.Fields {
						var ve syntax.Expr = fiInit.Value
						if ve == nil {
							ve = &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: fiInit.Name}}}}
						}
						var fHint *Type
						for _, f := range td.Fields {
							if f.Name == fiInit.Name {
								if !mentionsUnboundParam(f.Type, gset, inferred) {
									fHint = fb.l.resolveType(f.Type, td.Mod, nil, inferred)
								}
								break
							}
						}
						if fHint == nil {
							for _, f := range td.Fields {
								if f.Name == fiInit.Name {
									fHint = ioBoundVecHint(td, f.Type, ve)
									break
								}
							}
						}
						op := fb.lowerExpr(ve, fHint)
						preFieldOps[fiInit.Name] = op
						for _, f := range td.Fields {
							if f.Name == fiInit.Name {
								fb.inferTypeParamFromAST(f.Type, op.Type(), gset, inferred)
								// Inside `impl<const N: usize> A<N>` with N still
								// open (`let a = A::new(); let [_, _] = a.arr;`),
								// `[0; N]` says nothing about N.
								if len(cset) > 0 && !fb.mentionsUnboundConst(ve) {
									inferConstParamsFromAST(f.Type, op.Type(), cset, consts)
								}
								break
							}
						}
					}
				}
				var gargs []*Type
				for _, gp := range td.Generics {
					if cset[gp] {
						// Inside `impl<const N: usize> Tiny<N>`, `Tiny { .. }`
						// unpinned by its fields is Tiny<N>.
						if _, has := consts[gp]; !has {
							if v, ok := fb.l.curConstArgs[gp]; ok {
								consts[gp] = v
							}
						}
						continue
					}
					// A param no field pins (`OptionVisitor { marker: PhantomData }`
					// in `impl<T> Deserialize for Option<T>`): the enclosing
					// item's same-named type parameter.
					if inferred[gp] == nil && fb.tyArgs[gp] != nil {
						inferred[gp] = fb.tyArgs[gp]
					}
					gargs = append(gargs, inferred[gp])
				}
				if len(consts) > 0 {
					sty = fb.l.instantiateTypeDefWithConsts(td, gargs, consts)
				} else {
					sty = fb.l.instantiateTypeDef(td, gargs)
				}
			}
		}
	}
	if sty == nil && want != nil && want.Kind == TyStruct && !hasTypeOrConstArgs(p.Segments[len(p.Segments)-1].Args) {
		// `DedupBy { .. }` with `type DedupBy<I, P> = CoalesceBy<I, W<P>, NoCount>`
		// (itertools): a generic alias written bare takes its arguments
		// from the wanted instance of the aliased struct.
		if ta, ok := fb.l.cp.ResolveType(p, fb.mod).(*interp.TypeAlias); ok && len(ta.Generics) > 0 {
			if at := fb.l.resolvePathType(p, fb.mod, fb.selfTy, fb.tyArgs); at != nil && at.Kind == TyStruct && fb.l.structDefs[at.Name] != nil && fb.l.structDefs[at.Name] == fb.l.structDefs[want.Name] {
				sty = want
			}
		}
	}
	if sty == nil {
		sty = fb.l.resolvePathType(p, fb.mod, fb.selfTy, fb.tyArgs)
	}
	if sty.Kind == TyStruct && fb.l.hasUnsizedTail(sty) {
		// `Fat { ptr: [1, 2, 3] }` wanted as Fat<[isize]> (the value is then
		// borrowed as one): the literal itself is a Fat<[isize; 3]>.
		if sized := fb.sizedTailType(sty, x); sized != nil {
			sty = sized
		}
	}
	st := fb.l.structMap[sty.Name]
	if st == nil && sty.Kind == TyString && len(x.Fields) == 0 && x.Base == nil {
		// `core::fmt::Error {}`: a std unit struct MIR models as a String
		// (fmt::Error); the literal is the value its path names.
		return fb.lowerExpr(&syntax.PathExpr{ExprBase: x.ExprBase, Path: p}, want)
	}
	if st == nil {
		fb.fail(x.Pos, "unknown struct `%s`", pathString(p))
		return fb.unitOp()
	}
	// Field initializers run in source order, then the base (`..base`).
	var fieldVals map[string]Operand
	var tailConcrete *Type // concrete type of a trait-object tail's value
	if !st.IsUnion {
		fieldVals = map[string]Operand{}
		for _, fiInit := range x.Fields {
			if _, hasPre := preFieldOps[fiInit.Name]; hasPre {
				continue
			}
			var fty *Type
			for _, fld := range st.Fields {
				if fld.Name == fiInit.Name {
					fty = fld.Type
				}
			}
			if fty == nil {
				continue
			}
			var ve syntax.Expr = fiInit.Value
			if ve == nil {
				ve = &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: fiInit.Name}}}}
			}
			raw := fb.lowerExpr(ve, fty)
			if fty.Kind == TyDynTrait && raw.Type() != nil {
				if raw.Type().Kind != TyDynTrait {
					tailConcrete = raw.Type()
				} else if src := fb.dynMakeSource(raw); src != nil {
					// `tail: Box::new(1)` lowered straight to the trait object.
					tailConcrete = src
				}
			}
			fv := fb.coerce(raw, fty)
			if fb.termSet(fb.cur) {
				// `Foo { n0: { return x }, .. }`: fields built so far drop on exit.
				return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
			}
			fb.holdTemp(fv)
			fieldVals[fiInit.Name] = fv
		}
	}
	var basePlace *Place
	if x.Base != nil {
		bp := fb.toPlace(fb.lowerExpr(x.Base, sty))
		if fb.termSet(fb.cur) {
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
		}
		basePlace = &bp
	}
	for _, fv := range fieldVals {
		fb.releaseTemps([]Operand{fv})
	}
	if st.IsUnion {
		activeIdx := 0
		var activeVal Operand
		for fi, fld := range st.Fields {
			for _, fiInit := range x.Fields {
				if fiInit.Name == fld.Name {
					if preOp, hasPre := preFieldOps[fiInit.Name]; hasPre {
						activeVal = fb.coerce(preOp, fld.Type)
					} else {
						var ve syntax.Expr = fiInit.Value
						if ve == nil {
							ve = &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: fiInit.Name}}}}
						}
						activeVal = fb.coerce(fb.lowerExpr(ve, fld.Type), fld.Type)
					}
					activeIdx = fi
					break
				}
			}
		}
		tmp := fb.newTemp(sty)
		fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: sty.Name, VariantIdx: activeIdx, Elems: []Operand{activeVal}, Type: sty})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	elems := make([]Operand, len(st.Fields))
	for fi, fld := range st.Fields {
		found := false
		for _, fiInit := range x.Fields {
			if fiInit.Name == fld.Name {
				if preOp, hasPre := preFieldOps[fiInit.Name]; hasPre {
					elems[fi] = fb.coerce(preOp, fld.Type)
				} else {
					elems[fi] = fieldVals[fiInit.Name]
				}
				found = true
				break
			}
		}
		if !found && basePlace != nil {
			fp := Place{
				Local: basePlace.Local,
				Projs: append(append([]Projection{}, basePlace.Projs...), Projection{Kind: ProjField, FieldIdx: fi, FieldName: fld.Name, Type: fld.Type}),
				Type:  fld.Type,
			}
			elems[fi] = Operand{Kind: OpCopy, Place: fp}
		}
	}
	// `Fat { .., ptr: Bar1 { f: 42 } }` typed Fat<dyn ToBar>: the hidden
	// `__size` / `__align` fields record the tail's concrete layout (rustc's
	// when modelled, else the C sizeof / _Alignof, as for a `Box<i32>` tail).
	if tailConcrete != nil && fb.l.hasDynTail(sty) && elems[len(elems)-1].Place.Type == nil && elems[len(elems)-1].Kind != OpConst {
		elems[len(elems)-2] = fb.userSizeAlign("mem_size_of", tailConcrete)
		elems[len(elems)-1] = fb.userSizeAlign("mem_align_of", tailConcrete)
	}
	tmp := fb.newTemp(sty)
	fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: sty.Name, Elems: elems, Type: sty})
	// `S { a: x, ..S { a: y, b } }`: the base is a temporary, so the fields
	// the literal overrides (y) are dropped here; the rest moved out.
	if basePlace != nil && !isPlaceExpr(x.Base) && len(basePlace.Projs) == 0 && fb.fn.Locals[basePlace.Local].Name == "" {
		for fi, fld := range st.Fields {
			for _, fiInit := range x.Fields {
				if fiInit.Name == fld.Name && fb.l.needsDrop(fld.Type) {
					fb.emitDropPlace(Place{Local: basePlace.Local, Projs: []Projection{{Kind: ProjField, FieldIdx: fi, FieldName: fld.Name, Type: fld.Type}}, Type: fld.Type})
				}
			}
		}
	}
	return Operand{Kind: OpCopy, Place: tmp}
}

// dynMakeSource is the concrete type a trait-object temporary was made
// from (`_t = @dyn_make(x)` in the current block), or nil.
func (fb *fnBuilder) dynMakeSource(op Operand) *Type {
	if op.Kind == OpConst || len(op.Place.Projs) != 0 {
		return nil
	}
	stmts := fb.fn.Blocks[fb.cur].Stmts
	for i := len(stmts) - 1; i >= 0; i-- {
		st := stmts[i]
		if st.Kind != StmtAssign || st.Place.Local != op.Place.Local || len(st.Place.Projs) != 0 {
			continue
		}
		if st.Rvalue.Kind == RvIntrinsic && st.Rvalue.Intrinsic == "dyn_make" && len(st.Rvalue.Elems) == 1 {
			return st.Rvalue.Elems[0].Type()
		}
		return nil
	}
	return nil
}

// loosenPlaceholderElems returns t with its tuple elements that are only a
// placeholder (`None` / `vec![]` typed with the default i32) left nil, so a
// later branch given it as the expected type infers them itself (`match ..
// { A => (x, None), B => match .. { C => (y, Some(alt)), .. } }`).
func loosenPlaceholderElems(t *Type) *Type {
	if t == nil || t.Kind != TyTuple {
		return t
	}
	var out []*Type
	for i, el := range t.Elems {
		if isDefaultGenericTy(el) {
			if out == nil {
				out = append([]*Type(nil), t.Elems...)
			}
			out[i] = nil
		}
	}
	if out == nil {
		return t
	}
	return &Type{Kind: TyTuple, Elems: out}
}

// retypeIterItem is t with its default i32 replaced by the integer Item an
// `impl Iterator<Item = X>` result binds, when t's own Iterator Item is that
// placeholder i32; nil otherwise.
func (l *lowerer) retypeIterItem(t, dyn *Type) *Type {
	def := l.dynMap[dyn.Name]
	if def == nil {
		return nil
	}
	var item *Type
	for _, m := range def.Methods {
		if m.Name == "next" && m.Ret != nil && m.Ret.Kind == TyOption {
			item = m.Ret.Elem
		}
	}
	if item == nil || !item.IsInt() || item.Kind == TyI32 {
		return nil
	}
	if cur := l.resolveAssocType(t, "Iterator", "Item"); cur == nil || cur.Kind != TyI32 {
		return nil
	}
	nt := l.substIntTy(t, item, 0)
	if TypeEq(nt, t) {
		return nil
	}
	return nt
}

// substIntTy replaces i32 by to throughout t (generic ADT arguments
// included, re-instantiating the ADT).
func (l *lowerer) substIntTy(t, to *Type, depth int) *Type {
	if t == nil || depth > 8 {
		return t
	}
	switch t.Kind {
	case TyI32:
		return to
	case TyVec, TyOption, TyRef, TyBox, TySlice, TyArray:
		cp := *t
		cp.Elem = l.substIntTy(t.Elem, to, depth+1)
		return &cp
	case TyTuple:
		cp := *t
		cp.Elems = make([]*Type, len(t.Elems))
		for i, el := range t.Elems {
			cp.Elems[i] = l.substIntTy(el, to, depth+1)
		}
		return &cp
	case TyStruct, TyEnum:
		td, sub := l.structDefs[t.Name], l.structSubs[t.Name]
		if t.Kind == TyEnum {
			td, sub = l.enumDefs[t.Name], l.enumSubs[t.Name]
		}
		if td == nil || len(td.Generics) == 0 {
			return t
		}
		gargs := make([]*Type, len(td.Generics))
		for i, g := range td.Generics {
			gargs[i] = l.substIntTy(sub[g], to, depth+1)
		}
		return l.instantiateTypeDef(td, gargs)
	}
	return t
}

// loosenArmWant is loosenPlaceholderElems for the expected type of a later
// if / match arm, also dropping a generic enum instance whose arguments the
// earlier arm left unknown (`if c { E::A(filter) } else { E::B(0..4) }`:
// E<_, ()> must not force B's payload to `()`; the arms merge afterwards).
func (fb *fnBuilder) loosenArmWant(t *Type) *Type {
	if t != nil && t.Kind == TyEnum {
		if td := fb.l.enumDefs[t.Name]; td != nil {
			sub := fb.l.enumSubs[t.Name]
			for _, g := range td.Generics {
				if a := sub[g]; a == nil || a.Kind == TyUnit || a.Kind == TyNever {
					return nil
				}
			}
		}
	}
	return loosenPlaceholderElems(t)
}

// retypeLocalEverywhere is retypeArmValue over every block assigning local.
func (fb *fnBuilder) retypeLocalEverywhere(local LocalID, ty *Type) {
	for bi := range fb.fn.Blocks {
		for _, st := range fb.fn.Blocks[bi].Stmts {
			if st.Kind == StmtAssign && st.Place.Local == local && len(st.Place.Projs) == 0 {
				fb.retypeArmValue(BlockID(bi), local, ty, 0)
				break
			}
		}
	}
	fb.refineLocalType(local, ty)
}

// retypeArmValue gives local, an earlier branch's value now known to have type
// ty, that type: the local, the statements initializing it (option_none /
// vec_new / result_err), the temporary it was copied from (an arm whose
// binding drops split it across blocks: `_32 = copy _29`), and, for a tuple
// built there, its placeholder elements in turn (`(c, g, None)` merged with
// `(c, g, Some(a))`). A local has one type, so every assignment is retyped.
func (fb *fnBuilder) retypeArmValue(bb BlockID, local LocalID, ty *Type, depth int) {
	fb.refineLocalType(local, ty)
	for bi := range fb.fn.Blocks {
		for si := range fb.fn.Blocks[bi].Stmts {
			s2 := &fb.fn.Blocks[bi].Stmts[si]
			if s2.Kind != StmtAssign || s2.Place.Local != local || len(s2.Place.Projs) != 0 {
				continue
			}
			s2.Place.Type = ty
			s2.Rvalue.Type = ty
			if s2.Rvalue.Kind == RvAggregate && s2.Rvalue.AggKind == AggEnum && ty.Kind == TyEnum {
				s2.Rvalue.AggName = ty.Name
			}
			if depth > 8 {
				continue
			}
			if src := &s2.Rvalue.Left; s2.Rvalue.Kind == RvUse && src.Kind == OpCopy && len(src.Place.Projs) == 0 && src.Place.Local != local &&
				fb.fn.Locals[src.Place.Local].Name == "" && src.Place.Type != nil && !TypeEq(src.Place.Type, ty) && (sameShapeLooser(src.Place.Type, ty) || fb.l.sameGenericADT(src.Place.Type, ty) || intPlaceholderOf(src.Place.Type, ty)) {
				src.Place.Type = ty
				fb.retypeArmValue(BlockID(bi), src.Place.Local, ty, depth+1)
				continue
			}
			// `_33 = &_32` / `_32 = const 17_i32` retyped to &isize / isize.
			if s2.Rvalue.Kind == RvUse && s2.Rvalue.Left.Kind == OpConst {
				retypeIntConst(&s2.Rvalue.Left.Const, ty)
				continue
			}
			if rp := &s2.Rvalue.Place; s2.Rvalue.Kind == RvRef && ty.Kind == TyRef && len(rp.Projs) == 0 && rp.Local != local &&
				fb.fn.Locals[rp.Local].Name == "" && rp.Type != nil && intPlaceholderOf(rp.Type, ty.Elem) {
				rp.Type = ty.Elem
				fb.retypeArmValue(BlockID(bi), rp.Local, ty.Elem, depth+1)
				continue
			}
			// An enum / struct built here (`E::B(0..4)` retyped from E<(), Range<i32>>
			// to E<Vec<u32>, Range<u32>>): its payload temporaries and integer
			// constants take the new field types.
			if s2.Rvalue.Kind == RvAggregate && (s2.Rvalue.AggKind == AggEnum && ty.Kind == TyEnum || s2.Rvalue.AggKind == AggStruct && ty.Kind == TyStruct) {
				s2.Rvalue.AggName = ty.Name
				fields := fb.l.aggFieldTypes(ty, s2.Rvalue.VariantIdx)
				for i := range s2.Rvalue.Elems {
					if i >= len(fields) || fields[i] == nil {
						break
					}
					el, ft := &s2.Rvalue.Elems[i], fields[i]
					if el.Kind == OpConst {
						retypeIntConst(&el.Const, ft)
						continue
					}
					if len(el.Place.Projs) != 0 || el.Place.Type == nil || TypeEq(el.Place.Type, ft) || fb.fn.Locals[el.Place.Local].Name != "" {
						continue
					}
					if sameShapeLooser(el.Place.Type, ft) || fb.l.sameGenericADT(el.Place.Type, ft) {
						el.Place.Type = ft
						fb.retypeArmValue(BlockID(bi), el.Place.Local, ft, depth+1)
					}
				}
				continue
			}
			if s2.Rvalue.Kind != RvAggregate || s2.Rvalue.AggKind != AggTuple || ty.Kind != TyTuple || len(ty.Elems) != len(s2.Rvalue.Elems) {
				continue
			}
			for i := range s2.Rvalue.Elems {
				el := &s2.Rvalue.Elems[i]
				et := ty.Elems[i]
				if el.Kind == OpConst || len(el.Place.Projs) != 0 || et == nil || el.Place.Type == nil || TypeEq(el.Place.Type, et) || !isDefaultGenericTy(el.Place.Type) {
					continue
				}
				el.Place.Type = et
				fb.retypeArmValue(BlockID(bi), el.Place.Local, et, depth+1)
			}
		}
	}
}

// retypeArmToMerged gives an arm's value, a temporary built as another
// instance of the merged generic enum / struct (`Right(n)` as Either<(),
// usize> merged into Either<u8, usize>), the merged type.
func (fb *fnBuilder) retypeArmToMerged(v Operand, resTy *Type) Operand {
	t := v.Type()
	if v.Kind == OpConst || len(v.Place.Projs) != 0 || TypeEq(t, resTy) || !fb.l.sameGenericADT(t, resTy) || fb.fn.Locals[v.Place.Local].Name != "" {
		return v
	}
	fb.retypeArmValue(fb.cur, v.Place.Local, resTy, 0)
	return Operand{Kind: v.Kind, Place: Place{Local: v.Place.Local, Type: resTy}}
}

// sameGenericADT reports whether a and b are instances of one generic
// struct or enum definition.
func (l *lowerer) sameGenericADT(a, b *Type) bool {
	if a == nil || b == nil || a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case TyEnum:
		d := l.enumDefs[a.Name]
		return d != nil && d == l.enumDefs[b.Name] && len(d.Generics) > 0
	case TyStruct:
		d := l.structDefs[a.Name]
		return d != nil && d == l.structDefs[b.Name] && len(d.Generics) > 0
	}
	return false
}

// aggFieldTypes is the field types of struct t, or of enum t's variant vi.
func (l *lowerer) aggFieldTypes(t *Type, vi int) []*Type {
	var fs []Field
	switch t.Kind {
	case TyStruct:
		if sd := l.structMap[t.Name]; sd != nil {
			fs = sd.Fields
		}
	case TyEnum:
		if ed := l.enumMap[t.Name]; ed != nil && vi >= 0 && vi < len(ed.Variants) {
			fs = ed.Variants[vi].Fields
		}
	}
	out := make([]*Type, len(fs))
	for i, f := range fs {
		out[i] = f.Type
	}
	return out
}

// retypeIntConst gives an integer constant the integer type to.
func retypeIntConst(c *ConstVal, to *Type) {
	if c.Type == nil || !c.Type.IsInt() || to == nil || !to.IsInt() || TypeEq(c.Type, to) {
		return
	}
	if to.IsUnsignedInt() && c.Kind == ConstInt {
		c.Kind, c.Uint = ConstUint, uint64(c.Int)
	} else if !to.IsUnsignedInt() && c.Kind == ConstUint {
		c.Kind, c.Int = ConstInt, int64(c.Uint)
	}
	c.Type = to
}

// sameShapeLooser reports whether from is ty with some placeholder parts
// (default-typed `None` / `vec![]` elements) still unrefined: same kind, and
// for tuples the same arity.
func sameShapeLooser(from, ty *Type) bool {
	if from.Kind != ty.Kind {
		return false
	}
	if from.Kind == TyTuple {
		if len(from.Elems) != len(ty.Elems) {
			return false
		}
		for i, el := range from.Elems {
			if el != nil && ty.Elems[i] != nil && !TypeEq(el, ty.Elems[i]) && !isDefaultGenericTy(el) && !sameShapeLooser(el, ty.Elems[i]) {
				return false
			}
		}
		return true
	}
	return isDefaultGenericTy(from)
}

// loosePlaceholderElemDst reports an assignment target `arr[i]` (an array or
// Vec local indexed once) whose element is a tuple with placeholder parts
// from untyped initializers: `[(h, 0, ptr::null()); N]` holds
// `(.., i32, *const ())` until `arr[i] = (h, 1usize, p as *const u8)` says
// otherwise (crossbeam-channel's `select!`).
func (fb *fnBuilder) loosePlaceholderElemDst(dst Place) bool {
	if len(dst.Projs) != 1 || dst.Projs[0].Kind != ProjIndex {
		return false
	}
	lt := fb.fn.Locals[dst.Local].Type
	if lt == nil || (lt.Kind != TyArray && lt.Kind != TyVec) || lt.Elem == nil {
		return false
	}
	_, ok := loosenTupleLiteralsOk(lt.Elem)
	return ok
}

// loosenTupleLiterals returns tuple t with its literal-defaulted elements
// (i32 from an untyped integer, `*const ()` from `ptr::null()`) left nil.
func loosenTupleLiterals(t *Type) *Type {
	r, _ := loosenTupleLiteralsOk(t)
	return r
}

func loosenTupleLiteralsOk(t *Type) (*Type, bool) {
	if t == nil || t.Kind != TyTuple {
		return t, false
	}
	out := make([]*Type, len(t.Elems))
	changed := false
	for i, el := range t.Elems {
		if isLiteralDefaultTy(el) {
			changed = true
			continue
		}
		out[i] = el
	}
	if !changed {
		return t, false
	}
	return &Type{Kind: TyTuple, Elems: out}, true
}

func isLiteralDefaultTy(t *Type) bool {
	return t != nil && (t.Kind == TyI32 || t.Kind == TyPtr && t.Elem != nil && t.Elem.Kind == TyUnit)
}

// refinePlaceholderElem retypes the array / Vec local behind dst (see
// loosePlaceholderElemDst) when the assigned tuple fixes a placeholder part
// to another type of the same kind, and returns dst with the new element.
func (fb *fnBuilder) refinePlaceholderElem(dst Place, rt *Type) Place {
	old := dst.Type
	if rt == nil || old == nil || rt.Kind != TyTuple || len(rt.Elems) != len(old.Elems) || TypeEq(rt, old) {
		return dst
	}
	elems := append([]*Type(nil), old.Elems...)
	changed := false
	for i, el := range old.Elems {
		r := rt.Elems[i]
		if !isLiteralDefaultTy(el) || r == nil || TypeEq(el, r) {
			continue
		}
		if el.Kind == TyI32 && !r.IsInt() || el.Kind == TyPtr && r.Kind != TyPtr {
			return dst
		}
		elems[i] = r
		changed = true
	}
	if !changed {
		return dst
	}
	ne := &Type{Kind: TyTuple, Elems: elems}
	lt := *fb.fn.Locals[dst.Local].Type
	lt.Elem = ne
	fb.refineLocalType(dst.Local, &lt)
	projs := append([]Projection(nil), dst.Projs...)
	projs[0].Type = ne
	return Place{Local: dst.Local, Projs: projs, Type: ne}
}

func tupleHasNilElem(t *Type) bool {
	if t == nil {
		return true
	}
	switch t.Kind {
	case TyTuple:
		for _, el := range t.Elems {
			if el == nil || tupleHasNilElem(el) {
				return true
			}
		}
	case TyResult:
		return t.Ok == nil || t.Err == nil || tupleHasNilElem(t.Ok) || tupleHasNilElem(t.Err)
	case TyOption:
		return t.Elem == nil || tupleHasNilElem(t.Elem)
	}
	return false
}

func refineMergedType(a, b *Type) *Type {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	if a.Kind == TyOption && b.Kind == TyOption {
		if (a.Elem == nil || a.Elem.Kind == TyUnit || (isDefaultGenericTy(a) && !isDefaultGenericTy(b))) && b.Elem != nil && b.Elem.Kind != TyUnit {
			return b
		}
		// `None` (the Option<i32> placeholder) then `Some(())`: a real unit
		// payload replaces the placeholder.
		if isDefaultGenericTy(a) && b.Elem != nil && b.Elem.Kind == TyUnit {
			return b
		}
		// `Option<Result<(), E>>` then `Option<Result<T, E>>`: the payload's
		// own placeholder is refined.
		if a.Elem != nil && b.Elem != nil && a.Elem.Kind == b.Elem.Kind && (a.Elem.Kind == TyResult || a.Elem.Kind == TyOption || a.Elem.Kind == TyTuple) {
			if e := refineMergedType(a.Elem, b.Elem); !TypeEq(e, a.Elem) {
				return &Type{Kind: TyOption, Elem: e}
			}
		}
		return a
	}
	if a.Kind == TyResult && b.Kind == TyResult {
		okT, errT := a.Ok, a.Err
		if (okT == nil || okT.Kind == TyUnit) && b.Ok != nil && b.Ok.Kind != TyUnit {
			okT = b.Ok
		}
		if (errT == nil || errT.Kind == TyUnit || (errT.Kind == TyString && b.Err != nil && b.Err.Kind != TyString && b.Err.Kind != TyUnit)) && b.Err != nil && b.Err.Kind != TyUnit {
			errT = b.Err
		}
		return &Type{Kind: TyResult, Ok: okT, Err: errT}
	}
	// `if c { ptr::without_provenance_mut(n) } else { base.as_ptr() }`: the
	// unhinted branch's `*mut ()` takes the other branch's pointee.
	if a.Kind == TyPtr && b.Kind == TyPtr && (a.Elem == nil || a.Elem.Kind == TyUnit) && b.Elem != nil && b.Elem.Kind != TyUnit {
		return &Type{Kind: TyPtr, Elem: b.Elem, Mut: a.Mut || b.Mut}
	}
	if a.Kind == TyTuple && b.Kind == TyTuple && len(a.Elems) == len(b.Elems) {
		out := make([]*Type, len(a.Elems))
		changed := false
		for i := range a.Elems {
			out[i] = refineMergedType(a.Elems[i], b.Elems[i])
			if !TypeEq(out[i], a.Elems[i]) {
				changed = true
			}
		}
		if changed {
			return &Type{Kind: TyTuple, Elems: out}
		}
	}
	return a
}

// holdsPlaceholder reports t containing the Option<i32> a bare `None`
// lowers to (isDefaultGenericTy), also inside an enum's generic arguments
// (`Poll<Option<i32>>`).
func (l *lowerer) holdsPlaceholder(t *Type, depth int) bool {
	if t == nil || depth > 4 {
		return false
	}
	if isDefaultGenericTy(t) {
		return true
	}
	if t.Kind == TyEnum {
		subs := l.enumSubs[t.Name]
		if td := l.enumDefs[t.Name]; td != nil {
			for _, g := range td.Generics {
				// A missing argument is an instance built before that
				// parameter was known (tokio's select! `Out::_0(v)` while
				// `_1` is still open).
				if subs[g] == nil {
					return true
				}
			}
		}
		for _, a := range subs {
			if l.holdsPlaceholder(a, depth+1) {
				return true
			}
		}
	}
	return false
}

// refineMerged is refineMergedType plus user generic enums: an arm built as
// `Either::Left(0u8)` (R unknown, a placeholder) merged with
// `Either::Right(n)` takes R from the other arm.
func (fb *fnBuilder) refineMerged(a, b *Type) *Type {
	r := refineMergedType(a, b)
	if a != nil && b != nil && a.Kind == TyEnum && b.Kind == TyEnum && TypeEq(r, a) {
		if e := fb.l.refineMergedEnum(a, b); e != nil {
			return e
		}
	}
	return r
}

// refineMergedEnum fills a's unknown generic arguments from b when both are
// instances of one generic enum; nil when nothing changes or they conflict.
func (l *lowerer) refineMergedEnum(a, b *Type) *Type {
	if a.Name == b.Name {
		return nil
	}
	td := l.enumDefs[a.Name]
	if td == nil || td != l.enumDefs[b.Name] || len(td.Generics) == 0 {
		return nil
	}
	sa, sb := l.enumSubs[a.Name], l.enumSubs[b.Name]
	unknown := func(t *Type) bool { return t == nil || t.Kind == TyUnit || t.Kind == TyNever }
	gargs := make([]*Type, len(td.Generics))
	changed := false
	for i, g := range td.Generics {
		ta, tb := sa[g], sb[g]
		switch {
		case ta == nil && tb != nil:
			// A missing argument (the instance was built before it was known)
			// takes the other's, `()` included (tokio's select! `Out<_0, ()>`).
			gargs[i] = tb
			changed = true
		case unknown(ta) && !unknown(tb):
			gargs[i] = tb
			changed = true
		case !unknown(ta) && !unknown(tb) && !TypeEq(ta, tb):
			// `Ready(None)` (Poll<Option<i32>> placeholder) then
			// `Ready(Some(out))`: the placeholder argument is refined.
			r := refineMergedType(ta, tb)
			if TypeEq(r, ta) && ta.Kind == TyEnum && tb.Kind == TyEnum {
				// `Poll<Out<i32, _>>` then `Poll<Out<_, ()>>`: the inner
				// enum's arguments merge.
				if e := l.refineMergedEnum(ta, tb); e != nil {
					r = e
				}
			}
			if TypeEq(r, ta) {
				return nil
			}
			gargs[i] = r
			changed = true
		default:
			gargs[i] = ta
		}
	}
	if !changed {
		return nil
	}
	return l.instantiateTypeDef(td, gargs)
}

func (fb *fnBuilder) lowerIf(x *syntax.IfExpr, want *Type) Operand {
	// `if a && let P = x && c { T } else { E }` (let chains): nested ifs that
	// share E, so each `let` binds for the conditions after it and for T.
	if conds := letChainConds(x.Cond); conds != nil {
		inner := x.Then
		for i := len(conds) - 1; i >= 1; i-- {
			ie := &syntax.IfExpr{ExprBase: x.ExprBase, Cond: conds[i], Then: inner, Else: x.Else}
			inner = &syntax.BlockExpr{ExprBase: x.ExprBase, Stmts: []syntax.Stmt{&syntax.ExprStmt{Expr: ie}}}
		}
		return fb.lowerIf(&syntax.IfExpr{ExprBase: x.ExprBase, Cond: conds[0], Then: inner, Else: x.Else}, want)
	}
	// An `impl Trait` result (MIR: an owned trait object): Rust gives both
	// arms one concrete type, so infer it across the arms (`if c {
	// Left(filter) } else { Right(0..4) }` is Either<Filter, Range>), then
	// make the trait object once.
	if want != nil && want.Kind == TyDynTrait && want.DynOwned && x.Else != nil {
		v := fb.lowerIf(x, nil)
		t := v.Type()
		if t == nil || t.Kind == TyNever || t.Kind == TyDynTrait {
			return v
		}
		// The opaque type's `Item = u32` reaches the arms' default i32s.
		if nt := fb.l.retypeIterItem(t, want); nt != nil && v.Kind != OpConst && len(v.Place.Projs) == 0 {
			fb.retypeLocalEverywhere(v.Place.Local, nt)
			v = Operand{Kind: OpCopy, Place: Place{Local: v.Place.Local, Type: nt}}
		}
		return fb.coerce(v, want)
	}
	// `if let A(v) | B(v) = e { .. } else { .. }`: each alternative binds its
	// own places, so lower it as the equivalent match.
	if le, ok := x.Cond.(*syntax.LetExpr); ok && orBinds(le.Pat, false) {
		var elseBody syntax.Expr = x.Else
		if elseBody == nil {
			elseBody = &syntax.BlockExpr{ExprBase: syntax.ExprBase{Pos: x.Pos}}
		}
		return fb.lowerMatch(&syntax.MatchExpr{ExprBase: x.ExprBase, X: le.X, Arms: []syntax.MatchArm{
			{Pat: le.Pat, Body: x.Then},
			{Pat: &syntax.WildPat{Pos: x.Pos}, Body: elseBody},
		}}, want)
	}
	thenBB := fb.newBlock()
	elseBB := fb.newBlock()
	joinBB := fb.newBlock()

	// Support `if let PAT = EXPR` as well as boolean conditions.
	var letPat syntax.Pat
	var letScrut Place
	if le, ok := x.Cond.(*syntax.LetExpr); ok {
		letPat = le.Pat
		var scrutOp Operand
		handledIntoOpt := false
		if tp, isTP := le.Pat.(*syntax.TupleStructPat); isTP && tp.Path != nil && len(tp.Path.Segments) > 0 && tp.Path.Segments[len(tp.Path.Segments)-1].Name == "Some" {
			if mc, isMC := unwrapParens(le.X).(*syntax.MethodCallExpr); isMC && mc.Method == "into" && len(mc.Args) == 0 {
				inner := fb.lowerExpr(mc.Recv, nil)
				if inner.Type() != nil && inner.Type().Kind == TyOption {
					scrutOp = inner
					handledIntoOpt = true
				} else if inner.Type() != nil {
					ot := &Type{Kind: TyOption, Elem: inner.Type()}
					tmp := fb.newTemp(ot)
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{inner}, Type: ot})
					scrutOp = Operand{Kind: OpCopy, Place: tmp}
					handledIntoOpt = true
				}
			}
		}
		if !handledIntoOpt {
			var scrutWant *Type
			if tp, isTP := le.Pat.(*syntax.TupleStructPat); isTP && tp.Path != nil && len(tp.Path.Segments) > 0 && len(tp.Elems) == 1 {
				nm := tp.Path.Segments[len(tp.Path.Segments)-1].Name
				if nm == "Ok" || nm == "Some" {
					ih := fb.inferEnumTypeFromPat(tp.Elems[0])
					if ih == nil && x.Then != nil {
						ih = fb.inferPatHintFromStmts(tp.Elems[0], x.Then.Stmts)
					}
					if ih != nil {
						if nm == "Ok" {
							scrutWant = &Type{Kind: TyResult, Ok: ih, Err: StringTy}
						} else {
							scrutWant = &Type{Kind: TyOption, Elem: ih}
						}
					}
				}
			}
			if scrutWant == nil {
				scrutWant = fb.inferEnumTypeFromPat(le.Pat)
			}
			scrutOp = fb.lowerExpr(le.X, refScrutWant(le.X, scrutWant))
		}
		letScrut = fb.toPlace(scrutOp)
		fb.matchPatBranch(letPat, letScrut, thenBB, elseBB)
	} else {
		cond := fb.lowerCondExpr(x.Cond)
		fb.terminate(Terminator{
			Kind:      TermSwitchInt,
			Discr:     cond,
			Targets:   []SwitchTarget{{Value: 1, Target: thenBB}},
			Otherwise: elseBB,
		})
	}

	resTy := want
	if resTy != nil && tupleHasNilElem(resTy) {
		resTy = nil
	}
	if x.Else == nil {
		resTy = UnitTy
	} else if resTy == nil {
		// `if c { Ok(()) } else { Err(()) }`: each arm pins half of the Result.
		resTy = fb.branchResultType(x.Then, x.Else)
	}
	var resPlace Place
	hasRes := false

	// Then branch
	fb.cur = thenBB
	fb.pushScope()
	if letPat != nil {
		fb.bindPat(letPat, letScrut)
	}
	thenWant := want
	if thenWant == nil && resTy != nil {
		thenWant = resTy
	}
	if x.Else == nil {
		thenWant = UnitTy
	}
	thenVal := fb.lowerBlock(x.Then, thenWant)
	if x.Else != nil {
		fb.markMoved(thenVal)
	}
	fb.popScope()
	thenAlive := !fb.termSet(fb.cur)
	var thenAssignBB BlockID
	thenAssignIdx := -1
	if thenAlive {
		if x.Else != nil && thenVal.Type() != nil && thenVal.Type().Kind != TyUnit && thenVal.Type().Kind != TyNever {
			if resTy == nil {
				resTy = thenVal.Type()
			}
			resPlace = fb.newTemp(resTy)
			hasRes = true
			thenAssignBB = fb.cur
			thenAssignIdx = len(fb.fn.Blocks[fb.cur].Stmts)
			fb.emitAssign(resPlace, Rvalue{Kind: RvUse, Left: fb.coerce(thenVal, resTy), Type: resTy})
		}
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	}

	// Else branch
	fb.cur = elseBB
	elseAlive := true
	if x.Else != nil {
		elseWant := resTy
		if elseWant == nil || (want == nil && isDefaultGenericTy(elseWant)) {
			elseWant = want
		} else if want == nil && elseWant.Kind == TyResult && elseWant.Ok != nil && elseWant.Ok.Kind == TyUnit && armIsBareErr(x.Then) {
			// `if c { Err(e) } else { parse(s).and_then(..) }`: the Err arm
			// left Ok unknown, so it does not type the other arm (the arms
			// merge afterwards).
			elseWant = nil
		} else if want == nil {
			elseWant = fb.loosenArmWant(elseWant)
		}
		elseVal := fb.lowerExpr(x.Else, elseWant)
		elseAlive = !fb.termSet(fb.cur)
		if elseAlive {
			if !hasRes && elseVal.Type() != nil && elseVal.Type().Kind != TyUnit && elseVal.Type().Kind != TyNever {
				if resTy == nil {
					resTy = elseVal.Type()
				}
				resPlace = fb.newTemp(resTy)
				hasRes = true
			}
			if hasRes && elseVal.Type() != nil && resTy != nil {
				if refined := fb.refineMerged(resTy, elseVal.Type()); refined != nil && !TypeEq(refined, resTy) {
					resTy = refined
					resPlace.Type = resTy
					fb.fn.Locals[resPlace.Local].Type = resTy
					if thenAssignIdx >= 0 && thenAssignIdx < len(fb.fn.Blocks[thenAssignBB].Stmts) {
						st := &fb.fn.Blocks[thenAssignBB].Stmts[thenAssignIdx]
						st.Place.Type = resTy
						st.Rvalue.Type = resTy
						if resTy.Kind == TyPtr && st.Rvalue.Kind == RvUse {
							// The then-branch's placeholder pointer is cast to the pointee.
							st.Rvalue = Rvalue{Kind: RvCast, Left: st.Rvalue.Left, CastTy: resTy, Type: resTy}
						}
					}
					if thenVal.Kind != OpConst && len(thenVal.Place.Projs) == 0 && (isDefaultGenericTy(thenVal.Type()) || (thenVal.Type() != nil && thenVal.Type().Kind == TyResult && resTy.Kind == TyResult)) {
						fb.refineLocalType(thenVal.Place.Local, resTy)
					}
					if resTy.Kind == TyEnum && thenVal.Kind != OpConst && len(thenVal.Place.Projs) == 0 && thenAssignIdx >= 0 {
						fb.retypeArmValue(thenAssignBB, thenVal.Place.Local, resTy, 0)
					}
				}
			}
			if hasRes {
				fb.markMoved(elseVal)
				elseVal = fb.retypeArmToMerged(elseVal, resTy)
				fb.emitAssign(resPlace, Rvalue{Kind: RvUse, Left: fb.coerce(elseVal, resTy), Type: resTy})
			}
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		}
	} else {
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	}

	fb.cur = joinBB
	if !thenAlive && !elseAlive {
		fb.terminate(Terminator{Kind: TermUnreachable})
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
	}
	if hasRes {
		return Operand{Kind: OpCopy, Place: resPlace}
	}
	return fb.unitOp()
}

// armIsBareErr reports whether e's value is an `Err(..)` constructor (the
// tail of its blocks): a Result whose Ok type the arm itself leaves open.
func armIsBareErr(e syntax.Expr) bool {
	for i := 0; i < 16; i++ {
		switch x := unwrapParens(e).(type) {
		case *syntax.BlockExpr:
			if x == nil || len(x.Stmts) == 0 {
				return false
			}
			es, ok := x.Stmts[len(x.Stmts)-1].(*syntax.ExprStmt)
			if !ok || es.Semi {
				return false
			}
			e = es.Expr
		case *syntax.CallExpr:
			pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr)
			return ok && pe.Path != nil && len(pe.Path.Segments) > 0 && pe.Path.Segments[len(pe.Path.Segments)-1].Name == "Err" && len(x.Args) == 1
		default:
			return false
		}
	}
	return false
}

// branchResultType returns the Result type that the Ok(..)/Err(..) tails of
// an if's branches spell out together, or nil when they do not pin both.
func (fb *fnBuilder) branchResultType(branches ...syntax.Expr) *Type {
	var ok, err *Type
	var visit func(e syntax.Expr)
	visit = func(e syntax.Expr) {
		switch x := unwrapParens(e).(type) {
		case *syntax.BlockExpr:
			if n := len(x.Stmts); n > 0 {
				if es, isES := x.Stmts[n-1].(*syntax.ExprStmt); isES && !es.Semi {
					visit(es.Expr)
				}
			}
		case *syntax.IfExpr:
			visit(x.Then)
			if x.Else != nil {
				visit(x.Else)
			}
		case *syntax.CallExpr:
			pe, isPE := unwrapParens(x.Fn).(*syntax.PathExpr)
			if !isPE || pe.Path == nil || len(pe.Path.Segments) != 1 || len(x.Args) != 1 {
				return
			}
			var t *Type
			if te, isTE := unwrapParens(x.Args[0]).(*syntax.TupleExpr); isTE && len(te.Elems) == 0 {
				t = UnitTy
			} else {
				t = fb.syntacticExprType(x.Args[0])
			}
			if t == nil {
				return
			}
			switch pe.Path.Segments[0].Name {
			case "Ok":
				if ok == nil {
					ok = t
				}
			case "Err":
				if err == nil {
					err = t
				}
			}
		}
	}
	for _, b := range branches {
		visit(b)
	}
	if ok == nil || err == nil {
		return nil
	}
	return &Type{Kind: TyResult, Ok: ok, Err: err}
}

func (fb *fnBuilder) lowerMatch(x *syntax.MatchExpr, want *Type) Operand {
	var scrutWant *Type
	if want != nil && len(x.Arms) == 2 {
		// Propagate `want` through `match e { Ok(v) => v, Err(err) => return Err(err) }`
		// and `match e { Ok(v) => Some(v), Err(_) => { ... None } }`!
		isOkUnwrap, isErrRet := false, false
		isOkSome := false
		isSomeUnwrap, isNoneDiverge, isErrDiverge := false, false, false
		for _, arm := range x.Arms {
			if tp, ok := arm.Pat.(*syntax.TupleStructPat); ok && tp.Path != nil && len(tp.Path.Segments) > 0 {
				nm := tp.Path.Segments[len(tp.Path.Segments)-1].Name
				if nm == "Ok" && len(tp.Elems) == 1 {
					if ip, isIP := tp.Elems[0].(*syntax.IdentPat); isIP {
						body := unwrapParens(arm.Body)
						if pe, isPE := body.(*syntax.PathExpr); isPE && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == ip.Name {
							isOkUnwrap = true
						} else if ce, isCE := body.(*syntax.CallExpr); isCE && len(ce.Args) == 1 {
							if cpe, okP := unwrapParens(ce.Fn).(*syntax.PathExpr); okP && len(cpe.Path.Segments) >= 1 && cpe.Path.Segments[len(cpe.Path.Segments)-1].Name == "Some" {
								if ape, okA := unwrapParens(ce.Args[0]).(*syntax.PathExpr); okA && len(ape.Path.Segments) == 1 && ape.Path.Segments[0].Name == ip.Name {
									isOkSome = true
								}
							}
						}
					}
				} else if nm == "Some" && len(tp.Elems) == 1 {
					if ip, isIP := tp.Elems[0].(*syntax.IdentPat); isIP {
						if pe, isPE := unwrapParens(arm.Body).(*syntax.PathExpr); isPE && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == ip.Name {
							isSomeUnwrap = true
						}
					}
				} else if nm == "Err" {
					if _, isRet := unwrapParens(arm.Body).(*syntax.ReturnExpr); isRet {
						isErrRet = true
					} else if armDiverges(arm.Body) {
						isErrDiverge = true
					}
				}
			} else if pp, ok := arm.Pat.(*syntax.PathPat); ok && pp.Path != nil && len(pp.Path.Segments) > 0 && pp.Path.Segments[len(pp.Path.Segments)-1].Name == "None" && armDiverges(arm.Body) {
				isNoneDiverge = true
			} else if ip, ok := arm.Pat.(*syntax.IdentPat); ok && ip.Name == "None" && armDiverges(arm.Body) {
				isNoneDiverge = true
			}
		}
		if isOkUnwrap && isErrRet {
			var errTy *Type
			if fb.fn != nil && fb.fn.RetType != nil && fb.fn.RetType.Kind == TyResult {
				errTy = fb.fn.RetType.Err
			}
			scrutWant = &Type{Kind: TyResult, Ok: want, Err: errTy}
		} else if isOkUnwrap && isErrDiverge {
			// `match e { Ok(v) => v, Err(_) => panic!(..) }`: e is a Result<want, _>.
			scrutWant = &Type{Kind: TyResult, Ok: want}
		} else if isOkSome && want.Kind == TyOption && want.Elem != nil {
			var errTy *Type
			if fb.fn != nil && fb.fn.RetType != nil && fb.fn.RetType.Kind == TyResult {
				errTy = fb.fn.RetType.Err
			}
			scrutWant = &Type{Kind: TyResult, Ok: want.Elem, Err: errTy}
		} else if isSomeUnwrap && isNoneDiverge {
			scrutWant = &Type{Kind: TyOption, Elem: want}
		}
	}
	if scrutWant == nil {
		for _, arm := range x.Arms {
			if tp, ok := arm.Pat.(*syntax.TupleStructPat); ok && tp.Path != nil && len(tp.Path.Segments) > 0 {
				nm := tp.Path.Segments[len(tp.Path.Segments)-1].Name
				if nm == "Ok" && len(tp.Elems) == 1 {
					okTy := fb.inferEnumTypeFromPat(tp.Elems[0])
					if okTy == nil {
						okTy = fb.armBindingHint(arm, tp.Elems[0])
					}
					if okTy != nil {
						errTy := StringTy
						if fb.fn != nil && fb.fn.RetType != nil && fb.fn.RetType.Kind == TyResult && fb.fn.RetType.Err != nil {
							errTy = fb.fn.RetType.Err
						}
						scrutWant = &Type{Kind: TyResult, Ok: okTy, Err: errTy}
						break
					}
				} else if nm == "Some" && len(tp.Elems) == 1 {
					elemTy := fb.inferEnumTypeFromPat(tp.Elems[0])
					if elemTy == nil {
						elemTy = fb.armBindingHint(arm, tp.Elems[0])
					}
					if elemTy != nil {
						scrutWant = &Type{Kind: TyOption, Elem: elemTy}
						break
					}
				}
			}
			if et := fb.inferEnumTypeFromPat(arm.Pat); et != nil {
				scrutWant = et
				break
			}
		}
	}
	if re, isRef := unwrapParens(x.X).(*syntax.RefExpr); isRef && scrutWant != nil && scrutWant.Kind != TyRef {
		scrutWant = &Type{Kind: TyRef, Elem: scrutWant, Mut: re.Mut}
	} else if te, isTup := unwrapParens(x.X).(*syntax.TupleExpr); isTup && scrutWant != nil && scrutWant.Kind == TyTuple && len(te.Elems) == len(scrutWant.Elems) {
		elems := append([]*Type(nil), scrutWant.Elems...)
		for i, el := range te.Elems {
			if re, isRef := unwrapParens(el).(*syntax.RefExpr); isRef && elems[i] != nil && elems[i].Kind != TyRef {
				elems[i] = &Type{Kind: TyRef, Elem: elems[i], Mut: re.Mut}
			} else if elems[i] != nil && elems[i].Kind != TyRef {
				// `match (left, right)` with `left: &Class` and enum patterns:
				// the element stays a reference (default binding mode binds
				// the payloads by reference), not a copy of the pointee.
				if st := fb.syntacticExprType(el); st != nil && st.Kind == TyRef && st.Elem != nil && st.Elem.Kind == elems[i].Kind {
					elems[i] = st
				}
			}
		}
		scrutWant = &Type{Kind: TyTuple, Elems: elems}
	}
	scrut := fb.toPlace(fb.lowerExpr(x.X, scrutWant))
	joinBB := fb.newBlock()
	resTy := want
	if resTy != nil && tupleHasNilElem(resTy) {
		resTy = nil
	}
	var resPlace Place
	// resFromArm: resTy was taken from an earlier arm's value, not from want.
	resFromArm := false
	hasRes := false
	anyAlive := false
	type armAssign struct {
		bb   BlockID
		stmt int
		val  Operand
	}
	var pendingArms []armAssign

	// Expand top-level OrPat arms (`A(x) | B(x) => body`) so each alternative binds its own variant payload cleanly.
	var arms []syntax.MatchArm
	for _, arm := range x.Arms {
		if len(arm.Attrs) > 0 && !fb.l.cp.CfgAttrs(arm.Attrs, fb.mod) {
			continue
		}
		alts := []syntax.Pat{arm.Pat}
		if op, ok := arm.Pat.(*syntax.OrPat); ok {
			alts = op.Alts
		}
		for _, alt := range alts {
			// Nested or-patterns that bind (`Some((a, _) | (_, a))`) become
			// alternatives of their own, each tried with the guard in order.
			subs := []syntax.Pat{alt}
			if orBinds(alt, false) {
				if ex := expandOrPat(alt); len(ex) <= 64 {
					subs = ex
				}
			}
			for _, sp := range subs {
				a2 := arm
				a2.Pat = sp
				arms = append(arms, a2)
			}
		}
	}

	for i, arm := range arms {
		armBB := fb.newBlock()
		nextArmBB := fb.newBlock()
		fb.matchPatBranch(arm.Pat, scrut, armBB, nextArmBB)

		fb.cur = armBB
		fb.pushScope()
		fb.bindPat(arm.Pat, scrut)
		if arm.Guard != nil {
			// `if c`, `if let P = x`, and let chains (`if let P = x && c`):
			// each operand in order, a failed test or pattern falls through
			// to the next arm; let bindings are in scope for the body.
			conds := letChainConds(arm.Guard)
			if conds == nil {
				conds = []syntax.Expr{arm.Guard}
			}
			for _, c := range conds {
				okBB := fb.newBlock()
				if le, isLet := unwrapParens(c).(*syntax.LetExpr); isLet {
					ls := fb.toPlace(fb.lowerExpr(le.X, nil))
					fb.matchPatBranch(le.Pat, ls, okBB, nextArmBB)
					fb.cur = okBB
					fb.bindPat(le.Pat, ls)
					continue
				}
				g := fb.lowerExpr(c, BoolTy)
				fb.terminate(Terminator{
					Kind:      TermSwitchInt,
					Discr:     g,
					Targets:   []SwitchTarget{{Value: 1, Target: okBB}},
					Otherwise: nextArmBB,
				})
				fb.cur = okBB
			}
		}
		armWant := resTy
		if armWant == nil {
			armWant = want
		} else if resFromArm {
			armWant = fb.loosenArmWant(armWant)
		}
		val := fb.lowerExpr(arm.Body, armWant)
		fb.markMoved(val)
		fb.popScope()
		if !fb.termSet(fb.cur) {
			anyAlive = true
			if val.Type() != nil && val.Type().Kind != TyUnit && val.Type().Kind != TyNever {
				if !hasRes {
					if resTy == nil {
						resTy = val.Type()
						resFromArm = true
					}
					resPlace = fb.newTemp(resTy)
					hasRes = true
				} else {
					var refined *Type
					if (want == nil || tupleHasNilElem(want)) && !TypeEq(val.Type(), resTy) && isDefaultGenericTy(resTy) && !isDefaultGenericTy(val.Type()) {
						refined = val.Type()
					} else if r := fb.refineMerged(resTy, val.Type()); r != nil && !TypeEq(r, resTy) {
						refined = r
					}
					if refined != nil {
						resTy = refined
						resPlace.Type = resTy
						fb.fn.Locals[resPlace.Local].Type = resTy
						for _, pa := range pendingArms {
							st := &fb.fn.Blocks[pa.bb].Stmts[pa.stmt]
							st.Place.Type = resTy
							st.Rvalue.Type = resTy
							if pa.val.Kind != OpConst && len(pa.val.Place.Projs) == 0 {
								fb.retypeArmValue(pa.bb, pa.val.Place.Local, resTy, 0)
							}
						}
					}
				}
				stmtIdx := len(fb.block().Stmts)
				val = fb.retypeArmToMerged(val, resTy)
				fb.emitAssign(resPlace, Rvalue{Kind: RvUse, Left: fb.coerce(val, resTy), Type: resTy})
				pendingArms = append(pendingArms, armAssign{bb: fb.cur, stmt: stmtIdx, val: val})
			}
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		}

		fb.cur = nextArmBB
		if i == len(arms)-1 {
			fb.terminate(Terminator{Kind: TermUnreachable})
		}
	}

	fb.cur = joinBB
	if !anyAlive {
		fb.terminate(Terminator{Kind: TermUnreachable})
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
	}
	if hasRes {
		return Operand{Kind: OpCopy, Place: resPlace}
	}
	return fb.unitOp()
}

// armBindingHint infers the type of the identifier bound by pat (the inner
// pattern of `Ok(x)` / `Some(x)`) from how the arm's guard and body use x:
// `match T::make(b) { Ok(s) => Some(W(s)), .. }` pins T's arguments from
// W's field, as rustc infers them from later uses. nil when nothing does.
func (fb *fnBuilder) armBindingHint(arm syntax.MatchArm, pat syntax.Pat) *Type {
	ip, ok := pat.(*syntax.IdentPat)
	if !ok || ip.Sub != nil || ip.ByRef {
		return nil
	}
	// The arm's value flows into the match, not out of the fn: its tail is
	// scanned as a plain statement (no return-type hint).
	var body []syntax.Stmt
	if b, isBlk := unwrapParens(arm.Body).(*syntax.BlockExpr); isBlk {
		body = append([]syntax.Stmt(nil), b.Stmts...)
		if n := len(body); n > 0 {
			if es, ok := body[n-1].(*syntax.ExprStmt); ok && !es.Semi {
				body[n-1] = &syntax.ExprStmt{Expr: es.Expr, Semi: true}
			}
		}
	} else {
		body = []syntax.Stmt{&syntax.ExprStmt{Expr: arm.Body, Semi: true}}
	}
	// Body first, then the guard; a unit "hint" (from a method call on x
	// whose type is unknown) says nothing about x.
	scans := [][]syntax.Stmt{body}
	if arm.Guard != nil {
		scans = append(scans, []syntax.Stmt{&syntax.ExprStmt{Expr: arm.Guard}})
	}
	for _, stmts := range scans {
		if h := fb.inferLetHintFromStmts(ip.Name, stmts, nil); h != nil && h.Kind != TyUnit {
			return h
		}
	}
	return nil
}

// armDiverges reports whether a match arm body never yields a value:
// `return`, `break`, `continue`, `panic!`-like macros, or a block ending in
// one of those.
func armDiverges(e syntax.Expr) bool {
	switch x := unwrapParens(e).(type) {
	case *syntax.ReturnExpr, *syntax.BreakExpr, *syntax.ContinueExpr:
		return true
	case *syntax.MacroExpr:
		if x.Mac != nil && x.Mac.Path != nil && len(x.Mac.Path.Segments) > 0 {
			switch x.Mac.Path.Segments[len(x.Mac.Path.Segments)-1].Name {
			case "panic", "unreachable", "todo", "unimplemented":
				return true
			}
		}
	case *syntax.BlockExpr:
		if n := len(x.Stmts); n > 0 {
			if es, ok := x.Stmts[n-1].(*syntax.ExprStmt); ok {
				return armDiverges(es.Expr)
			}
		}
	}
	return false
}

func isDefaultGenericTy(t *Type) bool {
	if t == nil {
		return true
	}
	if t.Kind == TyHashMap && t.Key != nil && t.Key.Kind == TyStr && t.Val != nil && t.Val.Kind == TyI32 {
		return true
	}
	return (t.Kind == TyOption || t.Kind == TyVec || t.Kind == TyHashSet) && t.Elem != nil && t.Elem.Kind == TyI32
}

// refineTupleElem gives element idx of the tuple local tup the refined type
// newTy when it holds a placeholder of the same kind (`Vec<i32>` for an
// untyped `vec![]`), and refines the local that built that element.
func (fb *fnBuilder) refineTupleElem(tup LocalID, idx int, newTy *Type) {
	tt := fb.fn.Locals[tup].Type
	if tt == nil || tt.Kind != TyTuple || idx >= len(tt.Elems) {
		return
	}
	old := tt.Elems[idx]
	if old == nil || TypeEq(old, newTy) || old.Kind != newTy.Kind || !isDefaultGenericTy(old) {
		return
	}
	elems := append([]*Type(nil), tt.Elems...)
	elems[idx] = newTy
	nt := &Type{Kind: TyTuple, Elems: elems}
	fb.fn.Locals[tup].Type = nt
	for _, bb := range fb.fn.Blocks {
		for si := range bb.Stmts {
			st := &bb.Stmts[si]
			if st.Kind != StmtAssign || st.Place.Local != tup || len(st.Place.Projs) != 0 {
				continue
			}
			st.Place.Type = nt
			st.Rvalue.Type = nt
			if st.Rvalue.Kind == RvAggregate && st.Rvalue.AggKind == AggTuple && idx < len(st.Rvalue.Elems) {
				if el := st.Rvalue.Elems[idx]; el.Kind != OpConst && len(el.Place.Projs) == 0 {
					st.Rvalue.Elems[idx].Place.Type = newTy
					fb.refineLocalType(el.Place.Local, newTy)
				}
			}
		}
	}
}

// refineLocalType updates an unannotated local (`let mut v = Vec::new();`) and
// its initializing statements to a newly inferred concrete type `newTy`.
func (fb *fnBuilder) refineLocalType(lid LocalID, newTy *Type) {
	oldTy := fb.fn.Locals[lid].Type
	if TypeEq(oldTy, newTy) {
		return
	}
	fb.fn.Locals[lid].Type = newTy
	if !fb.l.needsDrop(oldTy) && fb.l.needsDrop(newTy) {
		fb.registerScopeDrop(lid)
	}
	// Also refine any temp that fed directly into `lid = tmp` (e.g. `_t = vec_new(); _lid = _t;`),
	// any `&refined` / `&mut refined` temps, and any prior `vec_push` / `box_new` const ints!
	refined := map[LocalID]bool{lid: true}
	refTemps := map[LocalID]bool{}
	sliceTemps := map[LocalID]bool{}
	elemRefTemps := map[LocalID]bool{}
	optElemRefTemps := map[LocalID]bool{}
	type tupField struct {
		local LocalID
		idx   int
	}
	var tupFields []tupField
	defer func() {
		for _, tf := range tupFields {
			fb.refineTupleElem(tf.local, tf.idx, newTy)
		}
	}()
	for pass := 0; pass < 4; pass++ {
		for _, bb := range fb.fn.Blocks {
			for si := range bb.Stmts {
				st := &bb.Stmts[si]
				if st.Kind == StmtAssign {
					if len(st.Place.Projs) == 0 && refined[st.Place.Local] {
						st.Place.Type = newTy
						st.Rvalue.Type = newTy
						if st.Rvalue.Kind == RvUse && st.Rvalue.Left.Kind == OpConst && newTy.IsInt() && (st.Rvalue.Left.Const.Kind == ConstInt || st.Rvalue.Left.Const.Kind == ConstUint) {
							st.Rvalue.Left.Const.Type = newTy
							if newTy.IsUnsignedInt() && st.Rvalue.Left.Const.Kind == ConstInt {
								st.Rvalue.Left.Const.Kind = ConstUint
								st.Rvalue.Left.Const.Uint = uint64(st.Rvalue.Left.Const.Int)
							}
						} else if st.Rvalue.Kind == RvAggregate && st.Rvalue.AggKind == AggTuple && newTy.Kind == TyTuple && len(st.Rvalue.Elems) == len(newTy.Elems) {
							for ei := range st.Rvalue.Elems {
								if st.Rvalue.Elems[ei].Kind == OpConst && st.Rvalue.Elems[ei].Const.Kind == ConstInt && newTy.Elems[ei] != nil && newTy.Elems[ei].IsInt() {
									st.Rvalue.Elems[ei].Const.Type = newTy.Elems[ei]
									if newTy.Elems[ei].IsUnsignedInt() {
										st.Rvalue.Elems[ei].Const.Kind = ConstUint
										st.Rvalue.Elems[ei].Const.Uint = uint64(st.Rvalue.Elems[ei].Const.Int)
									}
								} else if el := st.Rvalue.Elems[ei]; el.Kind != OpConst && len(el.Place.Projs) == 0 && literalLooser(fb.fn.Locals[el.Place.Local].Type, newTy.Elems[ei]) {
									// `(h, 0, ptr::null())` refined to `(.., usize, *const u8)`:
									// the `null()` temp takes the pointer type.
									fb.refineLocalType(el.Place.Local, newTy.Elems[ei])
									st.Rvalue.Elems[ei].Place.Type = newTy.Elems[ei]
								}
							}
						} else if st.Rvalue.Kind == RvUse && st.Rvalue.Left.Kind != OpConst && len(st.Rvalue.Left.Place.Projs) == 1 && st.Rvalue.Left.Place.Projs[0].Kind == ProjField {
							// `let (mut a, mut b) = (vec![], vec![]);`: `_a = _t.0`, the tuple
							// temp and its element initializer take the refined type too.
							tupFields = append(tupFields, tupField{st.Rvalue.Left.Place.Local, st.Rvalue.Left.Place.Projs[0].FieldIdx})
							st.Rvalue.Left.Place.Type = newTy
							st.Rvalue.Left.Place.Projs[0].Type = newTy
						} else if st.Rvalue.Kind == RvUse && st.Rvalue.Left.Kind != OpConst && len(st.Rvalue.Left.Place.Projs) == 0 {
							srcID := st.Rvalue.Left.Place.Local
							srcTy := fb.fn.Locals[srcID].Type
							if isDefaultGenericTy(srcTy) || ((srcTy.Kind == TyBox || srcTy.Kind == TyOption) && srcTy.Elem != nil && srcTy.Elem.Kind == TyI32) || (srcTy.Kind == newTy.Kind && (srcTy.Kind == TyHashSet || srcTy.Kind == TyVec || srcTy.Kind == TyHashMap)) ||
								(srcTy.Kind == TyArray && newTy.Kind == TyArray && srcTy.Len == newTy.Len && srcTy.Elem != nil && srcTy.Elem.Kind == TyI32) || literalLooser(srcTy, newTy) {
								fb.fn.Locals[srcID].Type = newTy
								st.Rvalue.Left.Place.Type = newTy
								refined[srcID] = true
							}
						}
						if st.Rvalue.Kind == RvIntrinsic && st.Rvalue.Intrinsic == "box_new" && newTy.Kind == TyBox && len(st.Rvalue.Elems) == 1 && st.Rvalue.Elems[0].Kind == OpConst && st.Rvalue.Elems[0].Const.Kind == ConstInt && newTy.Elem != nil && newTy.Elem.IsInt() {
							st.Rvalue.Elems[0].Const.Type = newTy.Elem
							if newTy.Elem.IsUnsignedInt() {
								st.Rvalue.Elems[0].Const.Kind = ConstUint
								st.Rvalue.Elems[0].Const.Uint = uint64(st.Rvalue.Elems[0].Const.Int)
							}
						}
						// `[0; N]` refined to [u8; N]: the repeated literal takes the element type.
						if st.Rvalue.Kind == RvRepeat && newTy.Kind == TyArray && newTy.Elem != nil && newTy.Elem.IsInt() && st.Rvalue.Left.Kind == OpConst && st.Rvalue.Left.Const.Kind == ConstInt {
							st.Rvalue.Left.Const.Type = newTy.Elem
							if newTy.Elem.IsUnsignedInt() {
								st.Rvalue.Left.Const.Kind = ConstUint
								st.Rvalue.Left.Const.Uint = uint64(st.Rvalue.Left.Const.Int)
							}
						}
						// `[(h, 0, ptr::null()); N]` refined: the repeated tuple temp too.
						if st.Rvalue.Kind == RvRepeat && newTy.Kind == TyArray && st.Rvalue.Left.Kind != OpConst && len(st.Rvalue.Left.Place.Projs) == 0 && literalLooser(fb.fn.Locals[st.Rvalue.Left.Place.Local].Type, newTy.Elem) {
							fb.refineLocalType(st.Rvalue.Left.Place.Local, newTy.Elem)
							st.Rvalue.Left.Place.Type = newTy.Elem
						}
					}
					if st.Rvalue.Kind == RvUse && st.Rvalue.Left.Kind != OpConst && len(st.Rvalue.Left.Place.Projs) == 0 && refined[st.Rvalue.Left.Place.Local] && len(st.Place.Projs) == 0 {
						dstID := st.Place.Local
						dstTy := fb.fn.Locals[dstID].Type
						if isDefaultGenericTy(dstTy) && dstTy.Kind == newTy.Kind {
							fb.fn.Locals[dstID].Type = newTy
							st.Place.Type = newTy
							st.Rvalue.Type = newTy
							st.Rvalue.Left.Place.Type = newTy
							refined[dstID] = true
						}
					}
					// `match (r, g)` built from `let mut r = None;` before a
					// later `r = Some(b)` typed r: the scrutinee tuple's element
					// takes the refined type too (anstream csi_dispatch).
					if st.Rvalue.Kind == RvAggregate && st.Rvalue.AggKind == AggTuple && len(st.Place.Projs) == 0 && !refined[st.Place.Local] {
						for ei, el := range st.Rvalue.Elems {
							if el.Kind != OpConst && len(el.Place.Projs) == 0 && refined[el.Place.Local] {
								st.Rvalue.Elems[ei].Place.Type = newTy
								tupFields = append(tupFields, tupField{st.Place.Local, ei})
							}
						}
					}
					if st.Rvalue.Kind == RvRef && len(st.Rvalue.Place.Projs) == 0 && refined[st.Rvalue.Place.Local] {
						st.Rvalue.Place.Type = newTy
						refTy := &Type{Kind: TyRef, Elem: newTy, Mut: st.Rvalue.Mut}
						st.Rvalue.Type = refTy
						if len(st.Place.Projs) == 0 {
							st.Place.Type = refTy
							fb.fn.Locals[st.Place.Local].Type = refTy
							refTemps[st.Place.Local] = true
						}
					}
					if newTy.Kind == TyVec && newTy.Elem != nil && st.Rvalue.Kind == RvIntrinsic && (st.Rvalue.Intrinsic == "vec_as_slice" || st.Rvalue.Intrinsic == "vec_as_mut_slice") && len(st.Rvalue.Elems) == 1 && st.Rvalue.Elems[0].Kind != OpConst && refTemps[st.Rvalue.Elems[0].Place.Local] {
						st.Rvalue.Elems[0].Place.Type = fb.fn.Locals[st.Rvalue.Elems[0].Place.Local].Type
						slTy := &Type{Kind: TySlice, Elem: newTy.Elem, Mut: st.Rvalue.Intrinsic == "vec_as_mut_slice"}
						st.Rvalue.Type = slTy
						if len(st.Place.Projs) == 0 {
							st.Place.Type = slTy
							fb.fn.Locals[st.Place.Local].Type = slTy
							sliceTemps[st.Place.Local] = true
						}
					}
					if newTy.Kind == TyVec && newTy.Elem != nil && st.Rvalue.Kind == RvIntrinsic && (st.Rvalue.Intrinsic == "slice_last" || st.Rvalue.Intrinsic == "slice_first" || st.Rvalue.Intrinsic == "slice_last_mut" || st.Rvalue.Intrinsic == "slice_first_mut") && len(st.Rvalue.Elems) == 1 && st.Rvalue.Elems[0].Kind != OpConst && sliceTemps[st.Rvalue.Elems[0].Place.Local] {
						slTy := fb.fn.Locals[st.Rvalue.Elems[0].Place.Local].Type
						st.Rvalue.Elems[0].Place.Type = slTy
						optTy := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: newTy.Elem, Mut: slTy.Mut}}
						st.Rvalue.Type = optTy
						if len(st.Place.Projs) == 0 {
							st.Place.Type = optTy
							fb.fn.Locals[st.Place.Local].Type = optTy
							optElemRefTemps[st.Place.Local] = true
						}
					}
					if newTy.Kind == TyVec && newTy.Elem != nil && st.Rvalue.Kind == RvRef && len(st.Rvalue.Place.Projs) == 1 && st.Rvalue.Place.Projs[0].Kind == ProjIndex && (refined[st.Rvalue.Place.Local] || sliceTemps[st.Rvalue.Place.Local]) {
						st.Rvalue.Place.Projs[0].Type = newTy.Elem
						st.Rvalue.Place.Type = newTy.Elem
						refTy := &Type{Kind: TyRef, Elem: newTy.Elem, Mut: st.Rvalue.Mut}
						st.Rvalue.Type = refTy
						if len(st.Place.Projs) == 0 {
							st.Place.Type = refTy
							fb.fn.Locals[st.Place.Local].Type = refTy
							elemRefTemps[st.Place.Local] = true
						}
					}
					if newTy.Kind == TyVec && newTy.Elem != nil && st.Rvalue.Kind == RvIntrinsic && st.Rvalue.Intrinsic == "option_some" && len(st.Rvalue.Elems) == 1 && st.Rvalue.Elems[0].Kind != OpConst && elemRefTemps[st.Rvalue.Elems[0].Place.Local] {
						refTy := fb.fn.Locals[st.Rvalue.Elems[0].Place.Local].Type
						optTy := &Type{Kind: TyOption, Elem: refTy}
						st.Rvalue.Elems[0].Place.Type = refTy
						st.Rvalue.Type = optTy
						if len(st.Place.Projs) == 0 {
							st.Place.Type = optTy
							fb.fn.Locals[st.Place.Local].Type = optTy
							optElemRefTemps[st.Place.Local] = true
						}
					}
					if len(st.Place.Projs) == 0 && optElemRefTemps[st.Place.Local] {
						optTy := fb.fn.Locals[st.Place.Local].Type
						st.Place.Type = optTy
						st.Rvalue.Type = optTy
					}
					if st.Rvalue.Kind == RvIntrinsic && st.Rvalue.Intrinsic == "hashset_insert" && newTy.Kind == TyHashSet && len(st.Rvalue.Elems) == 2 {
						if st.Rvalue.Elems[0].Kind != OpConst && refTemps[st.Rvalue.Elems[0].Place.Local] {
							st.Rvalue.Elems[0].Place.Type = fb.fn.Locals[st.Rvalue.Elems[0].Place.Local].Type
							if st.Rvalue.Elems[1].Kind != OpConst && len(st.Rvalue.Elems[1].Place.Projs) == 0 && newTy.Elem != nil && !TypeEq(st.Rvalue.Elems[1].Place.Type, newTy.Elem) {
								st.Rvalue.Elems[1].Place.Type = newTy.Elem
								fb.refineLocalType(st.Rvalue.Elems[1].Place.Local, newTy.Elem)
							}
						}
					}
					if st.Rvalue.Kind == RvUse && st.Rvalue.Left.Kind != OpConst && len(st.Rvalue.Left.Place.Projs) == 1 && st.Rvalue.Left.Place.Projs[0].FieldName == "val" && optElemRefTemps[st.Rvalue.Left.Place.Local] {
						if optTy := fb.fn.Locals[st.Rvalue.Left.Place.Local].Type; optTy != nil && optTy.Kind == TyOption && optTy.Elem != nil {
							st.Rvalue.Left.Place.Projs[0].Type = optTy.Elem
							st.Rvalue.Left.Place.Type = optTy.Elem
							st.Rvalue.Type = optTy.Elem
							if len(st.Place.Projs) == 0 {
								st.Place.Type = optTy.Elem
								fb.fn.Locals[st.Place.Local].Type = optTy.Elem
							}
						}
					}
				} else if st.Kind == StmtEval && st.Rvalue.Kind == RvIntrinsic && st.Rvalue.Intrinsic == "vec_push" && newTy.Kind == TyVec && len(st.Rvalue.Elems) == 2 {
					if st.Rvalue.Elems[0].Kind != OpConst && refTemps[st.Rvalue.Elems[0].Place.Local] {
						st.Rvalue.Elems[0].Place.Type = fb.fn.Locals[st.Rvalue.Elems[0].Place.Local].Type
						if st.Rvalue.Elems[1].Kind == OpConst && st.Rvalue.Elems[1].Const.Kind == ConstInt && newTy.Elem != nil && newTy.Elem.IsInt() {
							st.Rvalue.Elems[1].Const.Type = newTy.Elem
							if newTy.Elem.IsUnsignedInt() {
								st.Rvalue.Elems[1].Const.Kind = ConstUint
								st.Rvalue.Elems[1].Const.Uint = uint64(st.Rvalue.Elems[1].Const.Int)
							}
						}
					}
				}
			}
		}
	}
}

// literalLooser reports whether from is to with some literal-defaulted parts
// (i32 from an untyped integer, `*const ()` from `ptr::null()`) where to has
// another integer / pointer type, through tuples, arrays and Vecs.
func literalLooser(from, to *Type) bool {
	if from == nil || to == nil || TypeEq(from, to) {
		return false
	}
	if isLiteralDefaultTy(from) {
		return from.Kind == TyI32 && to.IsInt() || from.Kind == TyPtr && to.Kind == TyPtr
	}
	if from.Kind != to.Kind {
		return false
	}
	switch from.Kind {
	case TyTuple:
		if len(from.Elems) != len(to.Elems) {
			return false
		}
		for i, el := range from.Elems {
			if !TypeEq(el, to.Elems[i]) && !literalLooser(el, to.Elems[i]) {
				return false
			}
		}
		return true
	case TyArray:
		return from.Len == to.Len && literalLooser(from.Elem, to.Elem)
	case TyVec:
		return literalLooser(from.Elem, to.Elem)
	}
	return false
}

func (fb *fnBuilder) findLoop(label string) *loopTarget {
	if lt := fb.findLoopExact(label); lt != nil || label == "" {
		return lt
	}
	// A label written in a macro body carries the expansion's mark; it names
	// the label visible where the macro was defined (`'a#M` -> `'a`).
	i := strings.LastIndexByte(label, '#')
	if i < 0 {
		return nil
	}
	base := label[:i]
	m, err := strconv.ParseUint(label[i+1:], 10, 32)
	for err == nil && m != 0 {
		m = uint64(fb.l.cp.MarkParent(uint32(m)))
		cand := base
		if m != 0 {
			cand = base + "#" + strconv.FormatUint(m, 10)
		}
		if lt := fb.findLoopExact(cand); lt != nil {
			return lt
		}
	}
	return nil
}

func (fb *fnBuilder) findLoopExact(label string) *loopTarget {
	for i := len(fb.loops) - 1; i >= 0; i-- {
		if fb.loops[i].block && label == "" {
			continue
		}
		if label == "" || fb.loops[i].label == label {
			return &fb.loops[i]
		}
	}
	return nil
}

// lowerLabeledBlock lowers `'a: { .. }`: `break 'a v` leaves the block with v.
func (fb *fnBuilder) lowerLabeledBlock(x *syntax.BlockExpr, want *Type) Operand {
	exitBB := fb.newBlock()
	resTy := want
	if resTy != nil && tupleHasNilElem(resTy) {
		resTy = nil
	}
	if resTy == nil {
		resTy = UnitTy
	}
	resPlace := fb.newTemp(resTy)
	fb.loops = append(fb.loops, loopTarget{dropDepth: len(fb.scopeDropVars), label: x.Label, breakBB: exitBB, breakPlace: &resPlace, block: true})
	inner := *x
	inner.Label = ""
	v := fb.lowerBlock(&inner, want)
	fb.loops = fb.loops[:len(fb.loops)-1]
	if !fb.termSet(fb.cur) {
		if t := v.Type(); t != nil && t.Kind != TyUnit && t.Kind != TyNever && (resPlace.Type == nil || resPlace.Type.Kind == TyUnit) {
			resPlace.Type = t
			fb.fn.Locals[resPlace.Local].Type = t
		}
		if resPlace.Type != nil && resPlace.Type.Kind != TyUnit {
			v = fb.coerce(v, resPlace.Type)
			fb.markMoved(v)
			fb.emitAssign(resPlace, Rvalue{Kind: RvUse, Left: v, Type: resPlace.Type})
		}
		fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
	}
	fb.cur = exitBB
	if resPlace.Type != nil && resPlace.Type.Kind != TyUnit {
		return Operand{Kind: OpCopy, Place: resPlace}
	}
	return fb.unitOp()
}

func (fb *fnBuilder) lowerWhile(x *syntax.WhileExpr) Operand {
	// `while let P = x && c { B }` (let chain): `loop { if CHAIN { B } else { break } }`.
	if letChainConds(x.Cond) != nil {
		brk := &syntax.BlockExpr{ExprBase: x.ExprBase, Stmts: []syntax.Stmt{&syntax.ExprStmt{Expr: &syntax.BreakExpr{ExprBase: x.ExprBase, Label: x.Label}, Semi: true}}}
		ie := &syntax.IfExpr{ExprBase: x.ExprBase, Cond: x.Cond, Then: x.Body, Else: brk}
		body := &syntax.BlockExpr{ExprBase: x.ExprBase, Stmts: []syntax.Stmt{&syntax.ExprStmt{Expr: ie}}}
		return fb.lowerExpr(&syntax.LoopExpr{ExprBase: x.ExprBase, Label: x.Label, Body: body}, nil)
	}
	// `while let A(v) | B(v) = e { B }`: `loop { match e { A(v) | B(v) => B, _ => break } }`.
	if le, ok := x.Cond.(*syntax.LetExpr); ok && orBinds(le.Pat, false) {
		brk := &syntax.BlockExpr{ExprBase: x.ExprBase, Stmts: []syntax.Stmt{&syntax.ExprStmt{Expr: &syntax.BreakExpr{ExprBase: x.ExprBase, Label: x.Label}, Semi: true}}}
		m := &syntax.MatchExpr{ExprBase: x.ExprBase, X: le.X, Arms: []syntax.MatchArm{{Pat: le.Pat, Body: x.Body}, {Pat: &syntax.WildPat{Pos: x.Pos}, Body: brk}}}
		body := &syntax.BlockExpr{ExprBase: x.ExprBase, Stmts: []syntax.Stmt{&syntax.ExprStmt{Expr: m, Semi: true}}}
		return fb.lowerExpr(&syntax.LoopExpr{ExprBase: x.ExprBase, Label: x.Label, Body: body}, nil)
	}
	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	exitBB := fb.newBlock()

	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = condBB
	var letPat syntax.Pat
	var loopTemps []LocalID
	var letScrut Place
	if le, ok := x.Cond.(*syntax.LetExpr); ok {
		letPat = le.Pat
		var patHint *Type
		if tp, isTP := le.Pat.(*syntax.TupleStructPat); isTP && tp.Path != nil && len(tp.Path.Segments) > 0 && len(tp.Elems) == 1 {
			nm := tp.Path.Segments[len(tp.Path.Segments)-1].Name
			if nm == "Ok" || nm == "Some" {
				if ih := fb.inferEnumTypeFromPat(tp.Elems[0]); ih != nil {
					if nm == "Ok" {
						patHint = &Type{Kind: TyResult, Ok: ih, Err: StringTy}
					} else {
						patHint = &Type{Kind: TyOption, Elem: ih}
					}
				}
			}
		}
		if patHint == nil {
			patHint = fb.inferEnumTypeFromPat(le.Pat)
		}
		if patHint == nil && x.Body != nil {
			patHint = fb.inferPatHintFromStmts(le.Pat, x.Body.Stmts)
		}
		first := len(fb.fn.Locals)
		restoreStmt := fb.enterStmt()
		letScrut = fb.toPlace(fb.lowerExpr(le.X, refScrutWant(le.X, patHint)))
		restoreStmt()
		loopTemps = fb.takeStmtTemps(first)
		// Lock / RefCell guards among them (`while let Some(w) =
		// self.deferred.borrow_mut().pop()`, tokio's Defer::wake) live for
		// one iteration too, not until the enclosing statement ends.
		for id := len(fb.fn.Locals) - 1; id >= first; id-- {
			loc := fb.fn.Locals[id]
			if loc.Name != "" || loc.Type == nil || fb.movedLocals[LocalID(id)] || slices.Contains(loopTemps, LocalID(id)) {
				continue
			}
			if isGuardTy(loc.Type) || (loc.Type.Kind == TyResult && isGuardTy(loc.Type.Ok)) || (loc.Type.Kind == TyOption && isGuardTy(loc.Type.Elem)) {
				loopTemps = append(loopTemps, LocalID(id))
			}
		}
		// Innermost (latest created) first, as temporaries drop.
		slices.SortFunc(loopTemps, func(a, b LocalID) int { return int(b) - int(a) })
		fb.matchPatBranch(letPat, letScrut, bodyBB, exitBB)
	} else {
		cond := fb.lowerCondExpr(x.Cond)
		fb.terminate(Terminator{
			Kind:      TermSwitchInt,
			Discr:     cond,
			Targets:   []SwitchTarget{{Value: 1, Target: bodyBB}},
			Otherwise: exitBB,
		})
	}

	contBB := condBB
	if len(loopTemps) > 0 {
		contBB = fb.newBlock()
	}
	fb.loops = append(fb.loops, loopTarget{dropDepth: len(fb.scopeDropVars), label: x.Label, continueBB: contBB, breakBB: exitBB})
	fb.cur = bodyBB
	fb.pushScope()
	if letPat != nil {
		fb.bindPat(letPat, letScrut)
	}
	fb.loopTempStack = append(fb.loopTempStack, loopTemps)
	fb.lowerBlock(x.Body, UnitTy)
	fb.loopTempStack = fb.loopTempStack[:len(fb.loopTempStack)-1]
	fb.popScope()
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: contBB})
	}
	fb.loops = fb.loops[:len(fb.loops)-1]
	if len(loopTemps) > 0 {
		// The scrutinee's temporaries drop at the end of each iteration
		// (also on `continue`) and when the pattern fails or the loop breaks.
		fb.cur = contBB
		fb.dropTempList(loopTemps)
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	}
	fb.cur = exitBB
	fb.dropTempList(loopTemps)
	return fb.unitOp()
}

func (fb *fnBuilder) lowerLoop(x *syntax.LoopExpr, want *Type) Operand {
	bodyBB := fb.newBlock()
	exitBB := fb.newBlock()
	resTy := want
	if resTy != nil && tupleHasNilElem(resTy) {
		resTy = nil
	}
	if resTy == nil {
		resTy = UnitTy
	}
	resPlace := fb.newTemp(resTy)

	fb.terminate(Terminator{Kind: TermGoto, Target: bodyBB})
	fb.loops = append(fb.loops, loopTarget{dropDepth: len(fb.scopeDropVars), label: x.Label, continueBB: bodyBB, breakBB: exitBB, breakPlace: &resPlace})
	fb.cur = bodyBB
	fb.lowerBlock(x.Body, UnitTy)
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: bodyBB})
	}
	broke := fb.loops[len(fb.loops)-1].broke
	fb.loops = fb.loops[:len(fb.loops)-1]
	fb.cur = exitBB
	if !broke {
		// `'outer: loop { .. return .. continue 'outer .. }` (tokio's
		// current_thread block_on): no break, so the loop is `!` and its
		// exit is unreachable; a closure tail must not assign it.
		fb.terminate(Terminator{Kind: TermUnreachable})
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
	}
	if resPlace.Type != nil && resPlace.Type.Kind != TyUnit {
		return Operand{Kind: OpCopy, Place: resPlace}
	}
	return fb.unitOp()
}

func (fb *fnBuilder) lowerFor(x *syntax.ForExpr) Operand {
	// `for Ok(i) | Err(i) in v` / `for &(Ok(i) | Err(i)) in &v`: bind the item
	// to a fresh name and match the or-pattern in the body.
	if orBinds(x.Pat, false) {
		name := fmt.Sprintf("__gr_for_or_%d", len(fb.fn.Locals))
		item := &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: x.Pos}, Path: &syntax.Path{Pos: x.Pos, Segments: []syntax.PathSegment{{Name: name, Pos: x.Pos}}}}
		body := &syntax.BlockExpr{ExprBase: syntax.ExprBase{Pos: x.Body.Pos}, Stmts: []syntax.Stmt{&syntax.ExprStmt{Expr: &syntax.MatchExpr{
			ExprBase: syntax.ExprBase{Pos: x.Pos},
			X:        item,
			Arms:     []syntax.MatchArm{{Pat: x.Pat, Body: x.Body}},
		}}}}
		nx := *x
		nx.Pat = &syntax.IdentPat{Name: name, Pos: x.Pos}
		nx.Body = body
		return fb.lowerFor(&nx)
	}
	// Temporaries of the iterator expression (`m.lock().unwrap().iter()`)
	// live until the loop ends, then guards among them unlock.
	defer fb.dropStmtGuards(len(fb.fn.Locals))
	// Case 1: `for pat in lo..hi` or `lo..=hi` or `(lo..hi).rev()`
	if rng, ok := unwrapParens(x.Iter).(*syntax.RangeExpr); ok {
		return fb.lowerForRange(x, rng, false)
	}
	if mc, ok := unwrapParens(x.Iter).(*syntax.MethodCallExpr); ok && mc.Method == "rev" && len(mc.Args) == 0 {
		if rng, ok2 := unwrapParens(mc.Recv).(*syntax.RangeExpr); ok2 {
			return fb.lowerForRange(x, rng, true)
		}
	}
	// Case 2: `for (i, v) in expr.iter().enumerate()` or `expr.iter_mut().enumerate()`
	// (let `lowerCustomIterFor` handle lazy custom-iterator chains like `segments.by_ref().take(pos).enumerate()` first!)
	if mc, ok := unwrapParens(x.Iter).(*syntax.MethodCallExpr); ok && mc.Method == "enumerate" && len(mc.Args) == 0 {
		_, stgs := peelIterChain(x.Iter)
		hasLazy := false
		for _, st := range stgs {
			if st.kind == "by_ref" || st.kind == "take" || st.kind == "take_while" {
				hasLazy = true
				break
			}
		}
		if hasLazy {
			if op, ok2 := fb.lowerCustomIterFor(x); ok2 {
				return op
			}
		}
		return fb.lowerForEnumerate(x, mc.Recv)
	}
	// Case 3: `for (a, b) in iter1.zip(iter2)` (with optional trailing `.skip(n)` / `.take(n)`)
	if zipCur, skipExpr, takeExpr, isZip := peelZipWithSkipTake(x.Iter); isZip {
		return fb.lowerForZip(x, zipCur.Recv, zipCur.Args[0], skipExpr, takeExpr)
	}
	// Case 3b: chained iterator pipelines (`.rev()`, `.chars()`, `.lines()`, `.filter()`, `.map()`, `.cloned()`)
	// or custom `Iterator` / `IntoIterator` user structs!
	if op, ok := fb.lowerChainedFor(x); ok {
		return op
	}
	if op, ok := fb.lowerCustomIterFor(x); ok {
		return op
	}
	// Case 4: `for x in &vec` / `for x in &mut vec` / `for x in vec.iter()` / `for x in slice` / `for x in vec`
	return fb.lowerForSliceLike(x, x.Iter)
}

func (fb *fnBuilder) lowerRangeExpr(x *syntax.RangeExpr, want *Type) Operand {
	var ew *Type
	if want != nil && want.Kind == TyRange {
		ew = want.Elem
	} else if want != nil && want.Kind == TyStruct {
		if st := fb.l.structMap[want.Name]; st != nil && len(st.Fields) > 0 {
			for _, f := range st.Fields {
				if f.Name == "start" || f.Name == "end" {
					ew = f.Type
					break
				}
			}
		}
	}
	if ew == nil {
		// `num_args(1..)`: the checker settled the end type through the
		// callee's bound (`impl From<RangeFrom<usize>> for ValueRange`).
		end := x.Lo
		if end == nil {
			end = x.Hi
		}
		if end != nil {
			if t := fb.l.inferredExpr(fb.def, end, fb.tyArgs); t != nil && t.IsNumeric() {
				ew = t
			}
		}
	}
	var lo, hi Operand
	if x.Lo != nil {
		lo = fb.lowerExpr(x.Lo, ew)
		if ew == nil {
			ew = lo.Type()
		}
	}
	if x.Hi != nil {
		hi = fb.lowerExpr(x.Hi, ew)
		if ew == nil {
			ew = hi.Type()
		} else if x.Lo != nil && lo.Kind == OpConst && hi.Type() != nil && hi.Type().IsNumeric() && !TypeEq(lo.Type(), hi.Type()) {
			ew = hi.Type()
			lo = fb.coerce(lo, ew)
		} else {
			hi = fb.coerce(hi, ew)
		}
	}
	// Construct the real std::ops::{Range, RangeInclusive, RangeFrom, RangeTo, RangeToInclusive, RangeFull}
	// so `.start`, `.end`, `RangeBounds::{start_bound, end_bound, contains}`, `{:?}`, and `==` all work natively!
	if fb.l.cp.Std != nil {
		if opsMod, ok := fb.l.cp.Std.Root.Types["ops"].(*interp.Module); ok && opsMod != nil {
			var typeName string
			var elems []Operand
			var gargs []*Type
			switch {
			case x.Lo != nil && x.Hi != nil && !x.Inclusive:
				typeName = "Range"
				gargs = []*Type{ew}
				elems = []Operand{lo, hi}
			case x.Lo != nil && x.Hi != nil && x.Inclusive:
				typeName = "RangeInclusive"
				gargs = []*Type{ew}
				elems = []Operand{lo, hi, fb.boolOp(false)}
			case x.Lo != nil && x.Hi == nil:
				typeName = "RangeFrom"
				gargs = []*Type{ew}
				elems = []Operand{lo}
			case x.Lo == nil && x.Hi != nil && !x.Inclusive:
				typeName = "RangeTo"
				gargs = []*Type{ew}
				elems = []Operand{hi}
			case x.Lo == nil && x.Hi != nil && x.Inclusive:
				typeName = "RangeToInclusive"
				gargs = []*Type{ew}
				elems = []Operand{hi}
			default:
				typeName = "RangeFull"
			}
			if td, ok := opsMod.Types[typeName].(*interp.TypeDef); ok {
				rt := fb.l.instantiateTypeDef(td, gargs)
				tmp := fb.newTemp(rt)
				fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: rt.Name, Elems: elems, Type: rt})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}
	}
	if ew == nil {
		ew = UsizeTy
	}
	rt := &Type{Kind: TyRange, Elem: ew, Inclusive: x.Inclusive}
	tmp := fb.newTemp(rt)
	fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "range_new", Elems: []Operand{lo, hi}, Type: rt})
	return Operand{Kind: OpCopy, Place: tmp}
}

func unwrapParens(e syntax.Expr) syntax.Expr {
	for {
		if p, ok := e.(*syntax.ParenExpr); ok {
			e = p.X
			continue
		}
		return e
	}
}

func (fb *fnBuilder) lowerForRange(x *syntax.ForExpr, rng *syntax.RangeExpr, rev bool) Operand {
	lo := fb.lowerExpr(rng.Lo, nil)
	idxTy := lo.Type()
	hi := fb.coerce(fb.lowerExpr(rng.Hi, idxTy), idxTy)
	// Align integer types if hi is usize/i32 and lo was a literal
	if lo.Kind == OpConst && hi.Type() != nil && hi.Type().IsInt() && !TypeEq(lo.Type(), hi.Type()) {
		idxTy = hi.Type()
		lo = fb.coerce(lo, idxTy)
	}
	if rev && rng.Inclusive {
		return fb.lowerForRangeRevInclusive(x, lo, hi, idxTy)
	}
	if rev {
		loVar := fb.newTemp(idxTy)
		hiVar := fb.newTemp(idxTy)
		fb.emitAssign(loVar, Rvalue{Kind: RvUse, Left: lo, Type: idxTy})
		fb.emitAssign(hiVar, Rvalue{Kind: RvUse, Left: hi, Type: idxTy})
		// Maintain cursor `cur` starting at hi (or hi+1 for inclusive); while cur > lo: cur -= 1; body(cur)
		curVar := fb.newTemp(idxTy)
		if rng.Inclusive {
			fb.emitAssign(curVar, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: hiVar}, Right: fb.intOp(1, idxTy), Type: idxTy})
		} else {
			fb.emitAssign(curVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: hiVar}, Type: idxTy})
		}
		condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
		fb.cur = condBB
		cmp := fb.newTemp(BoolTy)
		fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: curVar}, Right: Operand{Kind: OpCopy, Place: loVar}, Type: BoolTy})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

		fb.cur = bodyBB
		dec := fb.newTemp(idxTy)
		fb.emitAssign(dec, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: curVar}, Right: fb.intOp(1, idxTy), Type: idxTy})
		fb.emitAssign(curVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: dec}, Type: idxTy})

		fb.loops = append(fb.loops, loopTarget{dropDepth: len(fb.scopeDropVars), label: x.Label, continueBB: condBB, breakBB: exitBB})
		fb.pushScope()
		fb.bindPat(x.Pat, curVar)
		fb.lowerBlock(x.Body, UnitTy)
		fb.popScope()
		if !fb.termSet(fb.cur) {
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
		}
		fb.loops = fb.loops[:len(fb.loops)-1]
		fb.cur = exitBB
		return fb.unitOp()
	}
	idxVar := fb.newTemp(idxTy)
	hiVar := fb.newTemp(idxTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: lo, Type: idxTy})
	fb.emitAssign(hiVar, Rvalue{Kind: RvUse, Left: hi, Type: idxTy})

	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	stepBB := fb.newBlock()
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

	fb.loops = append(fb.loops, loopTarget{dropDepth: len(fb.scopeDropVars), label: x.Label, continueBB: stepBB, breakBB: exitBB})
	fb.cur = bodyBB
	fb.pushScope()
	fb.bindPat(x.Pat, idxVar)
	fb.lowerBlock(x.Body, UnitTy)
	fb.popScope()
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
	}
	fb.loops = fb.loops[:len(fb.loops)-1]

	fb.cur = stepBB
	if rng.Inclusive {
		// idx == hi ends the loop before the increment can overflow.
		last := fb.newTemp(BoolTy)
		fb.emitAssign(last, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: hiVar}, Type: BoolTy})
		incBB := fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: last}, Targets: []SwitchTarget{{Value: 1, Target: exitBB}}, Otherwise: incBB})
		fb.cur = incBB
	}
	nextVal := fb.newTemp(idxTy)
	fb.emitAssign(nextVal, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, idxTy), Type: idxTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nextVal}, Type: idxTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = exitBB
	return fb.unitOp()
}

// resolveIterableCollection unwraps `.iter()` / `.iter_mut()` / `&` / `&mut` and returns (basePlace, yieldRef, yieldMut).
func (fb *fnBuilder) resolveIterableCollection(e syntax.Expr) (base Place, yieldRef bool, yieldMut bool) {
	defer func() {
		if !yieldRef && base.Type != nil && (base.Type.Kind == TyVec || base.Type.Kind == TyArray) {
			fb.markMoved(Operand{Kind: OpCopy, Place: base})
		}
		// `for x in &[D(1)]` / `for x in vec![..].iter()`: the borrowed
		// temporary drops when the loop statement ends.
		if yieldRef && len(base.Projs) == 0 && base.Type != nil {
			var src syntax.Expr
			switch ie := unwrapParens(e).(type) {
			case *syntax.RefExpr:
				src = ie.X
			case *syntax.MethodCallExpr:
				if (ie.Method == "iter" || ie.Method == "iter_mut") && len(ie.Args) == 0 {
					src = ie.Recv
				}
			}
			if src != nil && (isOwnedRvalue(src) || isVecInit(src)) {
				fb.markStmtTemp(base.Local)
			}
		}
	}()
	wrapMap := func(p Place, method string, mutRef bool) (Place, bool, bool) {
		var elemTy *Type
		switch method {
		case "iter":
			elemTy = &Type{Kind: TyTuple, Elems: []*Type{{Kind: TyRef, Elem: p.Type.Key}, {Kind: TyRef, Elem: p.Type.Val}}}
		case "iter_mut":
			elemTy = &Type{Kind: TyTuple, Elems: []*Type{{Kind: TyRef, Elem: p.Type.Key}, {Kind: TyRef, Elem: p.Type.Val, Mut: true}}}
		default:
			elemTy = &Type{Kind: TyTuple, Elems: []*Type{p.Type.Key, p.Type.Val}}
		}
		vt := &Type{Kind: TyVec, Elem: elemTy}
		refP := fb.refOfPlace(p, mutRef)
		tmp := fb.newTemp(vt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_" + method, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: vt})
		return tmp, false, false
	}
	wrapSet := func(p Place, isRef bool) (Place, bool, bool) {
		var elemTy *Type
		intr := "hashset_into_iter"
		if isRef {
			elemTy = &Type{Kind: TyRef, Elem: p.Type.Elem}
			intr = "hashset_iter"
		} else {
			elemTy = p.Type.Elem
		}
		vt := &Type{Kind: TyVec, Elem: elemTy}
		refP := fb.refOfPlace(p, false)
		tmp := fb.newTemp(vt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: vt})
		return tmp, false, false
	}
	wrapOpt := func(p Place, isRef bool, isMut bool) (Place, bool, bool) {
		elemTy := p.Type.Elem
		if isRef {
			elemTy = &Type{Kind: TyRef, Elem: p.Type.Elem, Mut: isMut}
		} else {
			fb.markMoved(Operand{Kind: OpCopy, Place: p})
		}
		vt := &Type{Kind: TyVec, Elem: elemTy}
		tmp := fb.newTemp(vt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
		disc := fb.newTemp(I32Ty)
		fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: p, Type: I32Ty})
		someBB, doneBB := fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: doneBB})
		fb.cur = someBB
		valF := Place{Local: p.Local, Projs: append(append([]Projection{}, p.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: p.Type.Elem}), Type: p.Type.Elem}
		var pushOp Operand
		if isRef {
			pushOp = Operand{Kind: OpCopy, Place: fb.refOfPlace(valF, isMut)}
		} else {
			pushOp = Operand{Kind: OpCopy, Place: valF}
		}
		refV := fb.refOfPlace(tmp, true)
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refV}, pushOp}, Type: UnitTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
		fb.cur = doneBB
		return tmp, false, false
	}
	e = unwrapParens(e)
	if mc, ok := e.(*syntax.MethodCallExpr); ok && len(mc.Args) == 0 {
		if mc.Method == "iter" {
			p := fb.derefPlaceIfRef(fb.lowerPlace(mc.Recv))
			if p.Type != nil && p.Type.Kind == TyHashMap {
				return wrapMap(p, "iter", false)
			}
			if p.Type != nil && p.Type.Kind == TyHashSet {
				return wrapSet(p, true)
			}
			if isIndexableColl(p.Type) {
				return p, true, false
			}
			v := fb.lowerMethodCall(mc, nil)
			vp := fb.toPlace(v)
			if col, ok2 := fb.lowerCustomIterCollect(vp, nil, nil, mc.Pos); ok2 {
				return fb.toPlace(col), false, false
			}
			return vp, vp.Type != nil && vp.Type.Kind == TySlice, false
		}
		if mc.Method == "iter_mut" {
			p := fb.derefPlaceIfRef(fb.lowerPlace(mc.Recv))
			if p.Type != nil && p.Type.Kind == TyHashMap {
				return wrapMap(p, "iter_mut", true)
			}
			if isIndexableColl(p.Type) {
				return p, true, true
			}
			v := fb.lowerMethodCall(mc, nil)
			vp := fb.toPlace(v)
			if col, ok2 := fb.lowerCustomIterCollect(vp, nil, nil, mc.Pos); ok2 {
				return fb.toPlace(col), false, false
			}
			return vp, vp.Type != nil && vp.Type.Kind == TySlice, vp.Type != nil && vp.Type.Mut
		}
		if mc.Method == "into_iter" {
			rp := fb.lowerPlace(mc.Recv)
			p := fb.derefPlaceIfRef(rp)
			refRecv := rp.Type != nil && rp.Type.Kind == TyRef
			refMut := refRecv && rp.Type.Mut
			if p.Type != nil && p.Type.Kind == TyHashMap {
				if refRecv {
					if refMut {
						return wrapMap(p, "iter_mut", true)
					}
					return wrapMap(p, "iter", false)
				}
				return wrapMap(p, "into_iter", true)
			}
			if p.Type != nil && p.Type.Kind == TyHashSet {
				return wrapSet(p, refRecv)
			}
			if isIndexableColl(p.Type) {
				// `(&v).into_iter()` / `slice.into_iter()` yield references.
				if refRecv {
					return p, true, refMut
				}
				return p, p.Type.Kind == TySlice, p.Type.Kind == TySlice && p.Type.Mut
			}
			v := fb.lowerMethodCall(mc, nil)
			vp := fb.toPlace(v)
			if col, ok2 := fb.lowerCustomIterCollect(vp, nil, nil, mc.Pos); ok2 {
				return fb.toPlace(col), false, false
			}
			return vp, vp.Type != nil && vp.Type.Kind == TySlice, vp.Type != nil && vp.Type.Mut
		}
		if mc.Method == "chars" || mc.Method == "lines" {
			v := fb.lowerMethodCall(mc, nil)
			return fb.toPlace(v), false, false
		}
		if mc.Method == "bytes" {
			p := fb.derefPlaceIfRef(fb.lowerPlace(mc.Recv))
			if p.Type != nil && (p.Type.Kind == TyStr || p.Type.Kind == TyString) {
				s := Operand{Kind: OpCopy, Place: p}
				if p.Type.Kind == TyString {
					s = fb.coerce(s, StrTy)
				}
				st := &Type{Kind: TySlice, Elem: U8Ty}
				tmp := fb.newTemp(st)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_as_bytes", Elems: []Operand{s}, Type: st})
				return tmp, false, false
			}
			return fb.toPlace(fb.lowerMethodCall(mc, nil)), false, false
		}
	}
	if re, ok := e.(*syntax.RefExpr); ok {
		p := fb.derefPlaceIfRef(fb.lowerPlace(re.X))
		if p.Type != nil && p.Type.Kind == TyHashSet {
			return wrapSet(p, true)
		}
		if p.Type != nil && p.Type.Kind == TyHashMap {
			if re.Mut {
				return wrapMap(p, "iter_mut", true)
			}
			return wrapMap(p, "iter", false)
		}
		if p.Type != nil && (p.Type.Kind == TyStruct || p.Type.Kind == TyEnum) {
			// `(0..9).zip(&wrapper)` with `impl IntoIterator for &Wrapper`.
			if vp, ok2 := fb.userIntoIterColl(fb.refOfPlace(p, re.Mut)); ok2 {
				return vp, false, false
			}
		}
		return p, true, re.Mut
	}
	p := fb.lowerPlace(e)
	if p.Type != nil && p.Type.Kind == TyRef {
		dp := fb.derefPlace(p)
		if dp.Type != nil && dp.Type.Kind == TyHashSet {
			return wrapSet(dp, true)
		}
		if dp.Type != nil && dp.Type.Kind == TyHashMap {
			if p.Type.Mut {
				return wrapMap(dp, "iter_mut", true)
			}
			return wrapMap(dp, "iter", false)
		}
		// `b_flags.iter().zip(b)` with b: &StringWrapper and a user
		// `impl IntoIterator for &StringWrapper` (strsim): its items.
		if dp.Type != nil && (dp.Type.Kind == TyStruct || dp.Type.Kind == TyEnum) {
			if vp, ok2 := fb.userIntoIterColl(p); ok2 {
				return vp, false, false
			}
		}
		return dp, true, p.Type.Mut
	}
	if p.Type != nil && p.Type.Kind == TyHashSet {
		return wrapSet(p, false)
	}
	if p.Type != nil && p.Type.Kind == TyHashMap {
		return wrapMap(p, "into_iter", true)
	}
	if p.Type != nil && p.Type.Kind == TyOption {
		return wrapOpt(p, false, false)
	}
	if p.Type != nil && p.Type.Kind == TySlice {
		return p, true, p.Type.Mut
	}
	if p.Type != nil && p.Type.Kind == TyStruct {
		// An integer `Range` value (`(0..5).zip(..)`): its items, materialized.
		if vp, ok := fb.rangeToVec(p, p.Type); ok {
			return vp, false, false
		}
	}
	if p.Type != nil && (p.Type.Kind == TyStruct || p.Type.Kind == TyEnum) {
		// An owned user `impl IntoIterator for T` that is no Iterator
		// itself (clap's FlatSet, `IntoIter = vec::IntoIter<T>`): its items.
		if nf, _, _ := fb.l.lookupTraitMethod(p.Type, "Iterator", "next"); nf == nil {
			if vp, ok2 := fb.userIntoIterColl(p); ok2 {
				return vp, false, false
			}
		}
	}
	if p.Type != nil && (p.Type.Kind == TyStruct || p.Type.Kind == TyEnum) {
		if col, ok2 := fb.lowerCustomIterCollect(p, nil, nil, syntax.Pos{}); ok2 {
			return fb.toPlace(col), false, false
		}
	}
	if p.Type != nil && p.Type.Kind == TyDynTrait {
		// `impl Iterator` / `Box<dyn Iterator>`: run it into a Vec first.
		if vp, ok := fb.drainDynIter(p); ok {
			return vp, false, false
		}
	}
	return p, false, false
}

// userIntoIterColl runs a user `impl IntoIterator for &T` on refP (a
// `&T`) and materializes its items: a std iterator (`Chars`) is already a
// collection in MIR, a user iterator is driven by its `next`.
func (fb *fnBuilder) userIntoIterColl(refP Place) (Place, bool) {
	fn, st, sub := fb.l.lookupTraitMethod(refP.Type, "IntoIterator", "into_iter")
	if fn == nil || fn.Mod == nil || fn.Mod.Crate == fb.l.cp.Std {
		return Place{}, false
	}
	selfArg := Operand{Kind: OpCopy, Place: refP}
	it := fb.toPlace(fb.emitUserCallOps(fn, st, sub, &selfArg, nil, nil, syntax.Pos{}))
	if it.Type == nil {
		return Place{}, false
	}
	if isIndexableColl(it.Type) {
		return it, true
	}
	if it.Type.Kind == TyStruct || it.Type.Kind == TyEnum {
		if col, ok := fb.lowerCustomIterCollect(it, nil, nil, syntax.Pos{}); ok {
			return fb.toPlace(col), true
		}
	}
	// `type IntoIter = Box<dyn Iterator<Item = &'a V> + 'a>` (toml_edit's
	// `&Array`): run it through its vtable `next`.
	if dp := fb.derefRefsAndGuards(it); dp.Type != nil && dp.Type.Kind == TyDynTrait {
		if vp, ok := fb.drainDynIter(dp); ok {
			return vp, true
		}
	}
	return Place{}, false
}

func (fb *fnBuilder) iterElemType(base Place) *Type {
	if base.Type == nil {
		return I32Ty
	}
	switch base.Type.Kind {
	case TyVec, TySlice, TyArray:
		return base.Type.Elem
	case TyStr, TyString:
		return U8Ty
	}
	return I32Ty
}

func (fb *fnBuilder) lowerForSliceLike(x *syntax.ForExpr, iterExpr syntax.Expr) Operand {
	base, yieldRef, yieldMut := fb.resolveIterableCollection(iterExpr)
	return fb.lowerForSlicePlace(x, base, yieldRef, yieldMut)
}

// lowerForSlicePlace loops over the elements of an indexable collection place,
// binding each element (or a reference to it when yieldRef) to the loop pattern.
func (fb *fnBuilder) lowerForSlicePlace(x *syntax.ForExpr, base Place, yieldRef, yieldMut bool) Operand {
	elemTy := fb.iterElemType(base)
	owned := fb.ownedElemLoop(base, yieldRef, elemTy)

	lenPlace := fb.newTemp(UsizeTy)
	fb.emitAssign(lenPlace, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	idxVar := fb.newTemp(UsizeTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})

	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	stepBB := fb.newBlock()
	exitBB := fb.newBlock()
	// Consuming loop: the elements a `break` leaves unvisited drop at loop end.
	breakBB, drainBB := exitBB, exitBB
	if owned {
		breakBB, drainBB = fb.newBlock(), fb.newBlock()
	}

	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenPlace}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: drainBB})

	fb.loops = append(fb.loops, loopTarget{dropDepth: len(fb.scopeDropVars), label: x.Label, continueBB: stepBB, breakBB: breakBB})
	fb.cur = bodyBB
	fb.pushScope()
	elemPlace := Place{
		Local: base.Local,
		Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: elemTy}),
		Type:  elemTy,
	}
	itemPlace := elemPlace
	if yieldRef {
		itemPlace = fb.refOfPlace(elemPlace, yieldMut)
	} else if owned && !isPlainIdentPat(x.Pat) {
		// A destructuring pattern leaves the unbound parts of the item
		// owned by the iteration: they drop after its bindings.
		item := fb.newTemp(elemTy)
		fb.emitAssign(item, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: elemPlace}, Type: elemTy})
		fb.holdTemp(Operand{Kind: OpCopy, Place: item})
		fb.noteBind(item.Local)
		itemPlace = item
	}
	fb.bindPat(x.Pat, itemPlace)
	fb.lowerBlock(x.Body, UnitTy)
	fb.popScope()
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
	}
	fb.loops = fb.loops[:len(fb.loops)-1]

	fb.cur = stepBB
	nextIdx := fb.newTemp(UsizeTy)
	fb.emitAssign(nextIdx, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nextIdx}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	if owned {
		// `break` leaves the current element consumed: drain from the next.
		fb.cur = breakBB
		nb := fb.newTemp(UsizeTy)
		fb.emitAssign(nb, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nb}, Type: UsizeTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: drainBB})
		fb.cur = drainBB
		fb.drainElems(base, idxVar, lenPlace, elemTy, exitBB)
	}
	fb.cur = exitBB
	return fb.unitOp()
}

// ownedElemLoop reports whether a by-value `for` over base owns elements whose
// drop matters: a Vec or array place, not reached through a pointer.
func (fb *fnBuilder) ownedElemLoop(base Place, yieldRef bool, elemTy *Type) bool {
	if yieldRef || base.Type == nil || (base.Type.Kind != TyVec && base.Type.Kind != TyArray) || !fb.l.needsDrop(elemTy) {
		return false
	}
	for _, pr := range base.Projs {
		if pr.Kind == ProjDeref {
			return false
		}
	}
	return true
}

func isPlainIdentPat(p syntax.Pat) bool {
	ip, ok := p.(*syntax.IdentPat)
	return ok && !ip.ByRef && ip.Sub == nil
}

// drainElems drops base[idx..len) and continues at exitBB.
func (fb *fnBuilder) drainElems(base Place, idxVar, lenPlace Place, elemTy *Type, exitBB BlockID) {
	condBB, bodyBB := fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenPlace}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
	fb.cur = bodyBB
	fb.emitDropPlace(Place{
		Local: base.Local,
		Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: elemTy}),
		Type:  elemTy,
	})
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
}

func (fb *fnBuilder) lowerForEnumerate(x *syntax.ForExpr, inner syntax.Expr) Operand {
	base, yieldRef, yieldMut := fb.resolveIterableCollection(inner)
	elemTy := fb.iterElemType(base)

	lenPlace := fb.newTemp(UsizeTy)
	fb.emitAssign(lenPlace, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	idxVar := fb.newTemp(UsizeTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})

	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	stepBB := fb.newBlock()
	exitBB := fb.newBlock()

	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenPlace}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

	fb.loops = append(fb.loops, loopTarget{dropDepth: len(fb.scopeDropVars), label: x.Label, continueBB: stepBB, breakBB: exitBB})
	fb.cur = bodyBB
	fb.pushScope()
	elemPlace := Place{
		Local: base.Local,
		Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: elemTy}),
		Type:  elemTy,
	}
	itemPlace := elemPlace
	if yieldRef {
		itemPlace = fb.refOfPlace(elemPlace, yieldMut)
	}
	tupTy := &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, itemPlace.Type}}
	tupTmp := fb.newTemp(tupTy)
	fb.emitAssign(tupTmp, Rvalue{
		Kind:    RvAggregate,
		AggKind: AggTuple,
		Elems:   []Operand{{Kind: OpCopy, Place: idxVar}, {Kind: OpCopy, Place: itemPlace}},
		Type:    tupTy,
	})
	fb.bindPat(x.Pat, tupTmp)
	fb.lowerBlock(x.Body, UnitTy)
	fb.popScope()
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
	}
	fb.loops = fb.loops[:len(fb.loops)-1]

	fb.cur = stepBB
	nextIdx := fb.newTemp(UsizeTy)
	fb.emitAssign(nextIdx, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nextIdx}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = exitBB
	return fb.unitOp()
}

func peelZipWithSkipTake(e syntax.Expr) (zipMC *syntax.MethodCallExpr, skipExpr syntax.Expr, takeExpr syntax.Expr, ok bool) {
	cur := unwrapParens(e)
	for {
		mc, isMC := cur.(*syntax.MethodCallExpr)
		if !isMC {
			return nil, nil, nil, false
		}
		if mc.Method == "skip" && len(mc.Args) == 1 && skipExpr == nil {
			skipExpr = mc.Args[0]
			cur = unwrapParens(mc.Recv)
			continue
		}
		if mc.Method == "take" && len(mc.Args) == 1 && takeExpr == nil {
			takeExpr = mc.Args[0]
			cur = unwrapParens(mc.Recv)
			continue
		}
		if mc.Method == "zip" && len(mc.Args) == 1 {
			return mc, skipExpr, takeExpr, true
		}
		return nil, nil, nil, false
	}
}

type zipLeaf struct {
	base Place
	ref  bool
	mut  bool
	elem *Type
	skip *Place
	take *Place
	// rangeLo is set for an integer range leaf (`lo..hi`, `lo..=hi`, `lo..`):
	// item i is lo + i; rangeHi is nil for an unbounded range.
	rangeLo   *Place
	rangeHi   *Place
	inclusive bool
}

type zipTree struct {
	leaf  *zipLeaf
	left  *zipTree
	right *zipTree
}

func (fb *fnBuilder) parseZipTree(e syntax.Expr) *zipTree {
	e = unwrapParens(e)
	if mc, ok := e.(*syntax.MethodCallExpr); ok && mc.Method == "zip" && len(mc.Args) == 1 {
		return &zipTree{left: fb.parseZipTree(mc.Recv), right: fb.parseZipTree(mc.Args[0])}
	}
	var skipP, takeP *Place
	for {
		mc, isMC := e.(*syntax.MethodCallExpr)
		if !isMC {
			break
		}
		if mc.Method == "skip" && len(mc.Args) == 1 && skipP == nil {
			s := fb.toPlace(fb.coerce(fb.lowerExpr(mc.Args[0], UsizeTy), UsizeTy))
			skipP = &s
			e = unwrapParens(mc.Recv)
			continue
		}
		if mc.Method == "take" && len(mc.Args) == 1 && takeP == nil {
			t := fb.toPlace(fb.coerce(fb.lowerExpr(mc.Args[0], UsizeTy), UsizeTy))
			takeP = &t
			e = unwrapParens(mc.Recv)
			continue
		}
		break
	}
	if re, ok := e.(*syntax.RangeExpr); ok && re.Lo != nil {
		if leaf := fb.zipRangeLeaf(re); leaf != nil {
			leaf.skip, leaf.take = skipP, takeP
			return &zipTree{leaf: leaf}
		}
	}
	b, r, m := fb.resolveIterableCollection(e)
	return &zipTree{leaf: &zipLeaf{base: b, ref: r, mut: m, elem: fb.iterElemType(b), skip: skipP, take: takeP}}
}

// zipRangeLeaf lowers the bounds of an integer range zipped in a `for`
// (`(start..end).zip(xs)`, `(10..).zip(xs)`); nil for other ranges.
func (fb *fnBuilder) zipRangeLeaf(re *syntax.RangeExpr) *zipLeaf {
	var lo, hi Operand
	if lit, isLit := unwrapParens(re.Lo).(*syntax.LitExpr); re.Hi != nil && isLit && lit.Kind == syntax.LitInt && lit.Suffix == "" {
		// `0..n`: the literal takes the bound's type (literals have no effects).
		hi = fb.lowerExpr(re.Hi, nil)
		lo = fb.lowerExpr(re.Lo, hi.Type())
	} else {
		lo = fb.lowerExpr(re.Lo, nil)
		if re.Hi != nil {
			hi = fb.lowerExpr(re.Hi, lo.Type())
		}
	}
	et := lo.Type()
	if et == nil || !et.IsInt() {
		return nil
	}
	loP := fb.toPlace(fb.coerce(lo, et))
	leaf := &zipLeaf{rangeLo: &loP, inclusive: re.Inclusive, elem: et}
	if re.Hi != nil {
		hiP := fb.toPlace(fb.coerce(hi, et))
		leaf.rangeHi = &hiP
	}
	return leaf
}

// zipRangeLen is the item count of a range leaf: 0 when empty, else
// hi - lo (+1 inclusive), computed on the bits as usize; unbounded ranges
// count usize::MAX.
func (fb *fnBuilder) zipRangeLen(lf *zipLeaf) Place {
	lp := fb.newTemp(UsizeTy)
	if lf.rangeHi == nil {
		fb.emitAssign(lp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUint, Type: UsizeTy, Uint: math.MaxUint64}}, Type: UsizeTy})
		return lp
	}
	op := ">"
	if lf.inclusive {
		op = ">="
	}
	nonEmpty := fb.newTemp(BoolTy)
	fb.emitAssign(nonEmpty, Rvalue{Kind: RvBinary, Op: op, Left: Operand{Kind: OpCopy, Place: *lf.rangeHi}, Right: Operand{Kind: OpCopy, Place: *lf.rangeLo}, Type: BoolTy})
	hu, lu := fb.newTemp(UsizeTy), fb.newTemp(UsizeTy)
	fb.emitAssign(hu, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: *lf.rangeHi}, CastTy: UsizeTy, Type: UsizeTy})
	fb.emitAssign(lu, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: *lf.rangeLo}, CastTy: UsizeTy, Type: UsizeTy})
	diff := fb.newTemp(UsizeTy)
	fb.emitAssign(diff, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_sub", Elems: []Operand{{Kind: OpCopy, Place: hu}, {Kind: OpCopy, Place: lu}}, Type: UsizeTy})
	if lf.inclusive {
		inc := fb.newTemp(UsizeTy)
		fb.emitAssign(inc, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_add", Elems: []Operand{{Kind: OpCopy, Place: diff}, fb.intOp(1, UsizeTy)}, Type: UsizeTy})
		diff = inc
	}
	ne := fb.newTemp(UsizeTy)
	fb.emitAssign(ne, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: nonEmpty}, CastTy: UsizeTy, Type: UsizeTy})
	fb.emitAssign(lp, Rvalue{Kind: RvBinary, Op: "*", Left: Operand{Kind: OpCopy, Place: ne}, Right: Operand{Kind: OpCopy, Place: diff}, Type: UsizeTy})
	return lp
}

func (fb *fnBuilder) zipMinLen(t *zipTree) Place {
	if t.leaf != nil {
		var lp Place
		if t.leaf.rangeLo != nil {
			lp = fb.zipRangeLen(t.leaf)
		} else {
			lp = fb.newTemp(UsizeTy)
			fb.emitAssign(lp, Rvalue{Kind: RvLen, Place: t.leaf.base, Type: UsizeTy})
		}
		if t.leaf.skip != nil {
			sub := fb.newTemp(UsizeTy)
			fb.emitAssign(sub, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_saturating_sub", Elems: []Operand{{Kind: OpCopy, Place: lp}, {Kind: OpCopy, Place: *t.leaf.skip}}, Type: UsizeTy})
			lp = sub
		}
		if t.leaf.take != nil {
			m := fb.newTemp(UsizeTy)
			fb.emitAssign(m, Rvalue{Kind: RvIntrinsic, Intrinsic: "usize_min", Elems: []Operand{{Kind: OpCopy, Place: lp}, {Kind: OpCopy, Place: *t.leaf.take}}, Type: UsizeTy})
			lp = m
		}
		return lp
	}
	l1 := fb.zipMinLen(t.left)
	l2 := fb.zipMinLen(t.right)
	m := fb.newTemp(UsizeTy)
	fb.emitAssign(m, Rvalue{Kind: RvIntrinsic, Intrinsic: "usize_min", Elems: []Operand{{Kind: OpCopy, Place: l1}, {Kind: OpCopy, Place: l2}}, Type: UsizeTy})
	return m
}

func (fb *fnBuilder) zipIndexItem(t *zipTree, idx LocalID) Place {
	if t.leaf != nil {
		b := t.leaf.base
		useIdx := idx
		if t.leaf.skip != nil {
			adj := fb.newTemp(UsizeTy)
			fb.emitAssign(adj, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: Place{Local: idx, Type: UsizeTy}}, Right: Operand{Kind: OpCopy, Place: *t.leaf.skip}, Type: UsizeTy})
			useIdx = adj.Local
		}
		if t.leaf.rangeLo != nil {
			// lo + i in the range's type (wrapping on the bits, as the count is).
			et := t.leaf.elem
			off := fb.newTemp(et)
			fb.emitAssign(off, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: Place{Local: useIdx, Type: UsizeTy}}, CastTy: et, Type: et})
			v := fb.newTemp(et)
			fb.emitAssign(v, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_add", Elems: []Operand{{Kind: OpCopy, Place: *t.leaf.rangeLo}, {Kind: OpCopy, Place: off}}, Type: et})
			return v
		}
		p := Place{Local: b.Local, Projs: append(append([]Projection{}, b.Projs...), Projection{Kind: ProjIndex, IndexLocal: useIdx, Type: t.leaf.elem}), Type: t.leaf.elem}
		if t.leaf.ref {
			p = fb.refOfPlace(p, t.leaf.mut)
		}
		return p
	}
	p1 := fb.zipIndexItem(t.left, idx)
	p2 := fb.zipIndexItem(t.right, idx)
	tt := &Type{Kind: TyTuple, Elems: []*Type{p1.Type, p2.Type}}
	tup := fb.newTemp(tt)
	fb.emitAssign(tup, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: p1}, {Kind: OpCopy, Place: p2}}, Type: tt})
	return tup
}

func (fb *fnBuilder) lowerForZip(x *syntax.ForExpr, lhsExpr, rhsExpr, skipExpr, takeExpr syntax.Expr) Operand {
	tree := &zipTree{left: fb.parseZipTree(lhsExpr), right: fb.parseZipTree(rhsExpr)}
	minLen := fb.zipMinLen(tree)

	idxVar := fb.newTemp(UsizeTy)
	if skipExpr != nil {
		sk := fb.coerce(fb.lowerExpr(skipExpr, UsizeTy), UsizeTy)
		fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: sk, Type: UsizeTy})
	} else {
		fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
	}
	if takeExpr != nil {
		tk := fb.coerce(fb.lowerExpr(takeExpr, UsizeTy), UsizeTy)
		lim := fb.newTemp(UsizeTy)
		fb.emitAssign(lim, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_saturating_add", Elems: []Operand{{Kind: OpCopy, Place: idxVar}, tk}, Type: UsizeTy})
		clamped := fb.newTemp(UsizeTy)
		fb.emitAssign(clamped, Rvalue{Kind: RvIntrinsic, Intrinsic: "usize_min", Elems: []Operand{{Kind: OpCopy, Place: minLen}, {Kind: OpCopy, Place: lim}}, Type: UsizeTy})
		minLen = clamped
	}

	condBB := fb.newBlock()
	bodyBB := fb.newBlock()
	stepBB := fb.newBlock()
	exitBB := fb.newBlock()

	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: minLen}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})

	fb.loops = append(fb.loops, loopTarget{dropDepth: len(fb.scopeDropVars), label: x.Label, continueBB: stepBB, breakBB: exitBB})
	fb.cur = bodyBB
	fb.pushScope()
	item := fb.zipIndexItem(tree, idxVar.Local)
	fb.bindPat(x.Pat, item)
	fb.lowerBlock(x.Body, UnitTy)
	fb.popScope()
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
	}
	fb.loops = fb.loops[:len(fb.loops)-1]

	fb.cur = stepBB
	nextIdx := fb.newTemp(UsizeTy)
	fb.emitAssign(nextIdx, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nextIdx}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = exitBB
	return fb.unitOp()
}

func (fb *fnBuilder) lowerTry(x *syntax.TryExpr, want *Type) Operand {
	var tryWant *Type
	if want != nil && want.Kind != TyUnit && want.Kind != TyNever {
		retTy := fb.fn.RetType
		if len(fb.closureRets) > 0 && fb.closureRets[len(fb.closureRets)-1].retTy != nil {
			retTy = fb.closureRets[len(fb.closureRets)-1].retTy
		}
		if inner, _ := fb.pollReadyPayload(retTy); inner != nil {
			retTy = inner
			if retTy.Kind == TyOption && retTy.Elem != nil && retTy.Elem.Kind == TyResult {
				retTy = retTy.Elem
			}
		}
		if retTy != nil && retTy.Kind == TyOption {
			tryWant = &Type{Kind: TyOption, Elem: want}
		} else if retTy != nil && retTy.Kind == TyResult {
			tryWant = &Type{Kind: TyResult, Ok: want, Err: retTy.Err}
		} else {
			tryWant = &Type{Kind: TyResult, Ok: want, Err: StringTy}
		}
	}
	v := fb.toPlace(fb.lowerExpr(x.X, tryWant))
	if v.Type == nil {
		return fb.unitOp()
	}
	// `r?` consumes r: its payload moves on (Ok value or converted Err).
	fb.markMoved(Operand{Kind: OpCopy, Place: v})
	okBB := fb.newBlock()
	errBB := fb.newBlock()
	disc := fb.newTemp(I32Ty)
	fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: v, Type: I32Ty})
	fb.terminate(Terminator{
		Kind:      TermSwitchInt,
		Discr:     Operand{Kind: OpCopy, Place: disc},
		Targets:   []SwitchTarget{{Value: 1, Target: okBB}},
		Otherwise: errBB,
	})
	fb.cur = errBB
	var ct *closureReturnTarget
	retTy := fb.fn.RetType
	if len(fb.closureRets) > 0 {
		ct = fb.closureRets[len(fb.closureRets)-1]
		retTy = ct.retTy
		if retTy == nil {
			if v.Type.Kind == TyResult {
				// `|s| { let v = parse(s)?; Ok(v * 2) }` collected into
				// `Result<Vec<_>, _>`: the first `?` fixes the closure's error
				// type, which the later `Ok(..)` takes (not a String default).
				retTy = &Type{Kind: TyResult, Ok: UnitTy, Err: v.Type.Err}
				ct.retTy = retTy
			} else if v.Type.Kind == TyOption {
				retTy = &Type{Kind: TyOption, Elem: UnitTy}
			}
		} else if retTy.Kind == TyResult && retTy.Err == nil && v.Type.Kind == TyResult {
			// `F: FnMut(..) -> Result<(), E>` with E unbound: the first `?`
			// fixes the closure's error type.
			retTy = &Type{Kind: TyResult, Ok: retTy.Ok, Err: v.Type.Err}
			if retTy.Ok == nil {
				retTy.Ok = UnitTy
			}
			ct.retTy = retTy
		}
	}
	// `r?` in a fn returning `Poll<Result<T, E>>` (or `Poll<Option<Result<..>>>`,
	// a poll_next): the residual returns as `Ready(Err(e))` / `Ready(Some(Err(e)))`
	// (tokio's Acquire::poll).
	wrap := func(op Operand) Operand { return op }
	if inner, vi := fb.pollReadyPayload(retTy); inner != nil {
		pollTy := retTy
		retTy = inner
		someWrap := false
		if v.Type.Kind == TyResult && retTy.Kind == TyOption && retTy.Elem != nil && retTy.Elem.Kind == TyResult {
			someWrap, retTy = true, retTy.Elem
		}
		optTy := inner
		wrap = func(op Operand) Operand {
			if someWrap {
				st := fb.newTemp(optTy)
				fb.emitAssign(st, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{op}, Type: optTy})
				op = Operand{Kind: OpCopy, Place: st}
			}
			pt := fb.newTemp(pollTy)
			fb.emitAssign(pt, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: pollTy.Name, VariantIdx: vi, Elems: []Operand{op}, Type: pollTy})
			return Operand{Kind: OpCopy, Place: pt}
		}
	}
	if v.Type.Kind == TyResult {
		errField := Place{
			Local: v.Local,
			Projs: append(append([]Projection{}, v.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: v.Type.Err}),
			Type:  v.Type.Err,
		}
		errOp := Operand{Kind: OpCopy, Place: errField}
		if retTy != nil && retTy.Kind == TyResult && retTy.Err != nil {
			if !TypeEq(errOp.Type(), retTy.Err) {
				if fn, st, sub := fb.l.lookupTraitMethodMatching(retTy.Err, "From", "from", []*Type{errOp.Type()}, retTy.Err); fn != nil {
					errOp = fb.emitUserCallOps(fn, st, sub, nil, []Operand{errOp}, retTy.Err, x.Pos)
				} else {
					errOp = fb.coerce(errOp, retTy.Err)
				}
			}
		}
		retErr := fb.newTemp(retTy)
		fb.emitAssign(retErr, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{errOp}, Type: retTy})
		res := wrap(Operand{Kind: OpCopy, Place: retErr})
		if ct != nil {
			fb.emitClosureReturnVal(ct, res)
		} else {
			fb.emitAssign(Place{Local: 0, Type: fb.fn.RetType}, Rvalue{Kind: RvUse, Left: res, Type: fb.fn.RetType})
		}
	} else if v.Type.Kind == TyOption {
		retNone := fb.newTemp(retTy)
		fb.emitAssign(retNone, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: retTy})
		res := wrap(Operand{Kind: OpCopy, Place: retNone})
		if ct != nil {
			fb.emitClosureReturnVal(ct, res)
		} else {
			fb.emitAssign(Place{Local: 0, Type: fb.fn.RetType}, Rvalue{Kind: RvUse, Left: res, Type: fb.fn.RetType})
		}
	}
	if ct != nil {
		fb.dropGuardTemps(0)
		fb.emitScopeDropsFrom(ct.scopeDepth)
		fb.terminate(Terminator{Kind: TermGoto, Target: ct.retBB})
	} else {
		fb.dropInFlightStmtTemps(false)
		fb.dropGuardTemps(0)
		fb.emitScopeDropsFrom(0)
		fb.terminate(Terminator{Kind: TermReturn})
	}

	fb.cur = okBB
	if v.Type.Kind == TyResult {
		okField := Place{
			Local: v.Local,
			Projs: append(append([]Projection{}, v.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: v.Type.Ok}),
			Type:  v.Type.Ok,
		}
		return Operand{Kind: OpCopy, Place: okField}
	}
	if v.Type.Kind == TyOption {
		valField := Place{
			Local: v.Local,
			Projs: append(append([]Projection{}, v.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: v.Type.Elem}),
			Type:  v.Type.Elem,
		}
		return Operand{Kind: OpCopy, Place: valField}
	}
	return Operand{Kind: OpCopy, Place: v}
}

// pollReadyPayload is the payload type and variant index of `Ready` when t
// is std's `Poll<..>`, else nil.
func (fb *fnBuilder) pollReadyPayload(t *Type) (*Type, int) {
	if t == nil || t.Kind != TyEnum || !strings.HasPrefix(t.Name, "gr_ty_std__Poll__") {
		return nil, 0
	}
	en := fb.l.enumMap[t.Name]
	if en == nil {
		return nil, 0
	}
	for vi, vr := range en.Variants {
		if vr.Name == "Ready" && len(vr.Fields) == 1 && vr.Fields[0].Type != nil {
			return vr.Fields[0].Type, vi
		}
	}
	return nil, 0
}

func (fb *fnBuilder) lowerFormatArgs(fa *syntax.FormatArgsExpr) Operand {
	args := make([]Operand, len(fa.Args))
	debugSeen := map[string]bool{}
	for i, a := range fa.Args {
		args[i] = fb.lowerExpr(a, nil)
		if args[i].Kind == OpCopy && len(args[i].Place.Projs) == 0 && isOwnedRvalue(a) && !fb.termSet(fb.cur) {
			// `println!("{:?}", w.upgrade())`: the argument is borrowed by the
			// formatting; its temporary drops at the end of the statement.
			fb.markStmtTemp(args[i].Place.Local)
		}
		// Enqueue user Display/Debug impls the format pieces reach so codegen has them ready.
		if fn, st, sub := fb.l.lookupFmtImpl(args[i].Type(), "Display"); fn != nil {
			_, _ = fb.l.enqueueFn(fn, st, sub)
		}
		for _, pc := range fa.Pieces {
			if !pc.IsArg || pc.Arg != i {
				continue
			}
			if pc.Spec.Trait == "?" {
				fb.l.enqueueDebugImpls(args[i].Type(), debugSeen)
			} else if tr := FmtSpecTrait(pc.Spec.Trait); tr != "" {
				if fn, st, sub := fb.l.lookupFmtImpl(args[i].Type(), tr); fn != nil {
					_, _ = fb.l.enqueueFn(fn, st, sub)
				}
			}
		}
	}
	tmp := fb.newTemp(StringTy)
	fb.emitAssign(tmp, Rvalue{
		Kind:      RvIntrinsic,
		Intrinsic: "format_args",
		Elems:     args,
		FmtPieces: fa.Pieces,
		Type:      StringTy,
	})
	return Operand{Kind: OpCopy, Place: tmp}
}

func (fb *fnBuilder) lowerStandaloneClosure(cl *syntax.ClosureExpr, want *Type) Operand {
	if sig := fb.l.dynFnSig(want); sig != nil && want.Kind == TyDynTrait {
		// Signature only: the closure's own type is still the fn item.
		want = sig
	}
	fb.l.closureSeq++
	closureID := fb.l.closureSeq
	mangled := fmt.Sprintf("gr_closure_%d", fb.l.closureSeq)
	mfn := &Function{Name: mangled, Rust: mangled}
	var paramTys []*Type
	for i, p := range cl.Params {
		var pt *Type
		if p.Type != nil {
			pt = fb.l.resolveType(p.Type, fb.mod, fb.selfTy, fb.tyArgs)
		} else if want != nil && (want.Kind == TyFnPtr || want.Kind == TyDynTrait) && i < len(want.Elems) && want.Elems[i] != nil {
			pt = want.Elems[i]
		} else {
			pt = I32Ty
		}
		paramTys = append(paramTys, pt)
	}
	retTy := UnitTy
	// A wanted result with unknown parts (`Result<u32, ?>` for an
	// `fn(&str) -> Result<T, E>` parameter with E open) guides the body; the
	// closure's result type is then the body's.
	var partialRet *Type
	checkerRet := false
	if cl.Ret != nil {
		retTy = fb.l.resolveType(cl.Ret, fb.mod, fb.selfTy, fb.tyArgs)
	} else if want != nil && (want.Kind == TyFnPtr || want.Kind == TyDynTrait) && want.Ret != nil && want.Ret.Kind != TyUnit {
		if tupleHasNilElem(want.Ret) {
			partialRet = want.Ret
		} else {
			retTy = want.Ret
		}
	} else if t := fb.l.inferredExpr(fb.def, cl.Body, fb.tyArgs); t != nil && t.Kind != TyUnit && t.Kind != TyNever && !fb.l.holdsPlaceholder(t, 0) {
		// No annotation and no usable wanted result: the checker's type of
		// the body (tokio's `repeat_with(|| UnsafeCell::new(MaybeUninit::uninit()))`,
		// whose T only the later `collect()` target fixes). A closure
		// truly wanted as `-> ()` has a `()` body.
		retTy, checkerRet = t, true
	} else if want != nil && (want.Kind == TyFnPtr || want.Kind == TyDynTrait) && want.Ret != nil {
		retTy = want.Ret
	}
	mfn.RetType = retTy
	mfn.Locals = append(mfn.Locals, Local{ID: 0, Name: "_ret", Type: retTy, Mut: true})
	for i, pt := range paramTys {
		pname := fmt.Sprintf("arg%d", i)
		if ip, ok := cl.Params[i].Pat.(*syntax.IdentPat); ok {
			pname = ip.Name
		}
		id := LocalID(len(mfn.Locals))
		mfn.Locals = append(mfn.Locals, Local{ID: id, Name: pname, Type: pt, Mut: false})
		mfn.Params = append(mfn.Params, id)
	}
	sub := &fnBuilder{
		l:           fb.l,
		fn:          mfn,
		def:         fb.def,
		mod:         fb.mod,
		selfTy:      fb.selfTy,
		tyArgs:      fb.tyArgs,
		movedLocals: map[LocalID]bool{},
		terminated:  map[BlockID]bool{},
		closures:    map[LocalID]*syntax.ClosureExpr{},
		localFns:    map[string]*interp.FnDef{},
		localConsts: map[string]*syntax.ConstItem{},
		localTypes:  map[string]*interp.TypeDef{},
	}
	sub.cur = sub.newBlock()
	sub.pushScope()
	for i, p := range cl.Params {
		pid := mfn.Params[i]
		sub.bindPat(p.Pat, Place{Local: pid, Type: mfn.Locals[pid].Type})
	}
	bodyWant := retTy
	if cl.Ret == nil && !checkerRet && (want == nil || want.Ret == nil || partialRet != nil) {
		bodyWant = nil
	}
	tailWant := bodyWant
	if partialRet != nil {
		tailWant = partialRet
	}
	retBB := sub.newBlock()
	ct := &closureReturnTarget{
		retPlace:   Place{Local: 0, Type: retTy},
		retBB:      retBB,
		retTy:      bodyWant,
		scopeDepth: 0,
	}
	sub.closureRets = append(sub.closureRets, ct)
	v := sub.lowerTail(cl.Body, tailWant)
	sub.closureRets = sub.closureRets[:len(sub.closureRets)-1]
	if !sub.termSet(sub.cur) {
		if v.Type() != nil && v.Type().Kind != TyNever {
			sub.emitClosureReturnVal(ct, v)
		}
		sub.emitScopeDropsFrom(0)
		sub.terminate(Terminator{Kind: TermGoto, Target: retBB})
	}
	if ct.retTy != nil && ct.retTy.Kind != TyNever {
		mfn.RetType = ct.retTy
		sub.patchClosureRetType(ct, ct.retTy)
	}
	sub.cur = retBB
	sub.terminate(Terminator{Kind: TermReturn})
	sub.popScope()
	if sub.err != nil && fb.err == nil {
		fb.err = sub.err
	}
	fb.l.fnMap[mangled] = mfn
	fb.l.prog.Functions = append(fb.l.prog.Functions, mfn)
	ft := &Type{Kind: TyFnPtr, Elems: paramTys, Ret: mfn.RetType, ClosureID: closureID}
	return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstFnPtr, Type: ft, Fn: mangled}}
}

// orBinds reports whether p contains an or-pattern (below its top, or
// anywhere when inOr) with a binding inside.
func orBinds(p syntax.Pat, inOr bool) bool {
	switch x := p.(type) {
	case *syntax.IdentPat:
		return inOr || (x.Sub != nil && orBinds(x.Sub, inOr))
	case *syntax.OrPat:
		for _, a := range x.Alts {
			if orBinds(a, true) {
				return true
			}
		}
	case *syntax.ParenPat:
		return orBinds(x.Elem, inOr)
	case *syntax.RefPat:
		return orBinds(x.Elem, inOr)
	case *syntax.BoxPat:
		return orBinds(x.Elem, inOr)
	case *syntax.TuplePat:
		return anyOrBinds(x.Elems, inOr)
	case *syntax.SlicePat:
		return anyOrBinds(x.Elems, inOr)
	case *syntax.TupleStructPat:
		return anyOrBinds(x.Elems, inOr)
	case *syntax.StructPat:
		for _, f := range x.Fields {
			if f.Pat != nil && orBinds(f.Pat, inOr) {
				return true
			}
		}
	}
	return false
}

func anyOrBinds(ps []syntax.Pat, inOr bool) bool {
	for _, p := range ps {
		if orBinds(p, inOr) {
			return true
		}
	}
	return false
}

// expandOrPat returns the or-free alternatives of p, in the order rustc
// tries them (left to right, outer positions first).
func expandOrPat(p syntax.Pat) []syntax.Pat {
	// product expands each element and rebuilds via mk for every combination.
	product := func(elems []syntax.Pat, mk func([]syntax.Pat) syntax.Pat) []syntax.Pat {
		combos := [][]syntax.Pat{nil}
		for _, e := range elems {
			var next [][]syntax.Pat
			for _, c := range combos {
				for _, a := range expandOrPat(e) {
					next = append(next, append(append([]syntax.Pat{}, c...), a))
				}
			}
			combos = next
			if len(combos) > 64 {
				break
			}
		}
		out := make([]syntax.Pat, len(combos))
		for i, c := range combos {
			out[i] = mk(c)
		}
		return out
	}
	switch x := p.(type) {
	case *syntax.OrPat:
		var out []syntax.Pat
		for _, a := range x.Alts {
			out = append(out, expandOrPat(a)...)
		}
		return out
	case *syntax.ParenPat:
		return expandOrPat(x.Elem)
	case *syntax.IdentPat:
		if x.Sub == nil {
			return []syntax.Pat{p}
		}
		return product([]syntax.Pat{x.Sub}, func(e []syntax.Pat) syntax.Pat { c := *x; c.Sub = e[0]; return &c })
	case *syntax.RefPat:
		return product([]syntax.Pat{x.Elem}, func(e []syntax.Pat) syntax.Pat { c := *x; c.Elem = e[0]; return &c })
	case *syntax.BoxPat:
		return product([]syntax.Pat{x.Elem}, func(e []syntax.Pat) syntax.Pat { c := *x; c.Elem = e[0]; return &c })
	case *syntax.TuplePat:
		return product(x.Elems, func(e []syntax.Pat) syntax.Pat { c := *x; c.Elems = e; return &c })
	case *syntax.SlicePat:
		return product(x.Elems, func(e []syntax.Pat) syntax.Pat { c := *x; c.Elems = e; return &c })
	case *syntax.TupleStructPat:
		return product(x.Elems, func(e []syntax.Pat) syntax.Pat { c := *x; c.Elems = e; return &c })
	case *syntax.StructPat:
		pats := make([]syntax.Pat, len(x.Fields))
		for i, f := range x.Fields {
			pats[i] = f.Pat
			if pats[i] == nil {
				pats[i] = &syntax.IdentPat{Name: f.Name}
			}
		}
		return product(pats, func(e []syntax.Pat) syntax.Pat {
			c := *x
			c.Fields = append([]syntax.FieldPat{}, x.Fields...)
			for i := range c.Fields {
				if x.Fields[i].Pat != nil {
					c.Fields[i].Pat = e[i]
				}
			}
			return &c
		})
	}
	return []syntax.Pat{p}
}

// dynEq lowers `*d == rhs` / `!=` on a trait object whose trait has
// PartialEq as a supertrait (`trait Foo: PartialEq<i32>`): the call goes
// through the vtable's eq (ne) slot with `&rhs`.
func (fb *fnBuilder) dynEq(lhs Operand, x *syntax.BinaryExpr) (Operand, bool) {
	def := fb.l.dynMap[lhs.Type().Name]
	if def == nil {
		return Operand{}, false
	}
	method := ""
	for _, m := range def.Methods {
		if m.Name == "ne" && x.Op == "!=" {
			method = "ne"
			break
		}
		if m.Name == "eq" {
			method = "eq"
		}
	}
	if method == "" {
		return Operand{}, false
	}
	tmp := fb.newTemp(lhs.Type())
	fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: lhs, Type: lhs.Type()})
	name := fmt.Sprintf("__gr_dyneq%d", tmp.Local)
	fb.bindName(name, tmp.Local)
	var arg syntax.Expr = &syntax.RefExpr{ExprBase: x.ExprBase, X: x.R}
	// `job_b_id == job.id()` with both sides an `impl Eq` of one fn (rayon's
	// JobRef::id): `other: &Self` is the rhs's concrete value, its data pointer.
	if def.Trait == "Eq" || def.Trait == "PartialEq" {
		rhs := fb.lowerExpr(x.R, lhs.Type())
		var argLocal Place
		if rt := rhs.Type(); rt != nil && rt.Kind == TyDynTrait && rt.Name == lhs.Type().Name {
			refTy := &Type{Kind: TyRef, Elem: UnitTy}
			argLocal = fb.newTemp(refTy)
			fb.emitAssign(argLocal, Rvalue{Kind: RvIntrinsic, Intrinsic: "dyn_data_ptr", Elems: []Operand{rhs}, Type: refTy})
		} else {
			argLocal = fb.refOfPlace(fb.toPlace(rhs), false)
		}
		aname := fmt.Sprintf("__gr_dyneqr%d", argLocal.Local)
		fb.bindName(aname, argLocal.Local)
		arg = &syntax.PathExpr{ExprBase: x.ExprBase, Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: aname, Pos: x.Pos}}}}
	}
	call := &syntax.MethodCallExpr{ExprBase: x.ExprBase, Recv: &syntax.PathExpr{ExprBase: x.ExprBase, Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: name, Pos: x.Pos}}}}, Method: method,
		Args: []syntax.Expr{arg}}
	r := fb.lowerExpr(call, BoolTy)
	if x.Op == "!=" && method == "eq" {
		neg := fb.newTemp(BoolTy)
		fb.emitAssign(neg, Rvalue{Kind: RvUnary, Op: "!", Left: r, Type: BoolTy})
		return Operand{Kind: OpCopy, Place: neg}, true
	}
	return r, true
}

// letChainConds flattens a let-chain condition (`a && let P = x && c`) into
// its `&&` operands, or returns nil when cond holds no `let`.
func letChainConds(cond syntax.Expr) []syntax.Expr {
	var out []syntax.Expr
	hasLet := false
	var walk func(e syntax.Expr)
	walk = func(e syntax.Expr) {
		if b, ok := e.(*syntax.BinaryExpr); ok && b.Op == "&&" {
			walk(b.L)
			walk(b.R)
			return
		}
		if _, ok := e.(*syntax.LetExpr); ok {
			hasLet = true
		}
		out = append(out, e)
	}
	walk(cond)
	if !hasLet || len(out) < 2 {
		return nil
	}
	return out
}

// hasTypeOrConstArgs reports whether generic args name any type or const
// (lifetimes alone, `S::<'a> { .. }`, leave the type parameters inferred).
func hasTypeOrConstArgs(ga *syntax.GenericArgs) bool {
	if ga == nil {
		return false
	}
	for _, a := range ga.Args {
		if a.Type != nil || a.Const != nil {
			return true
		}
	}
	return false
}

// constParamUnbound reports whether name is a const generic parameter of the
// function being lowered or its impl that this instance leaves unbound.
func (fb *fnBuilder) constParamUnbound(name string) bool {
	if _, ok := fb.l.curConstArgs[name]; ok || fb.def == nil || fb.def.Item == nil {
		return false
	}
	scopes := []*syntax.Generics{&fb.def.Item.Sig.Generics}
	if fb.def.Impl != nil && fb.def.Impl.Item != nil {
		scopes = append(scopes, &fb.def.Impl.Item.Generics)
	}
	for _, g := range scopes {
		for _, gp := range g.Params {
			if gp.Kind == syntax.ConstParam && gp.Name == name {
				return true
			}
		}
	}
	return false
}

// isPromotable reports a constant expression rustc promotes to a static
// when borrowed (`&5`, `&(42,).0`, `&[1, 2]`): literals, negated
// literals, and tuples / arrays / field reads built only from those.
func isPromotable(e syntax.Expr) bool {
	switch x := e.(type) {
	case *syntax.ParenExpr:
		return isPromotable(x.X)
	case *syntax.LitExpr:
		return x.Kind != syntax.LitByteStr && x.Kind != syntax.LitCStr
	case *syntax.UnaryExpr:
		return x.Op == "-" && isPromotable(x.X)
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			if !isPromotable(el) {
				return false
			}
		}
		return len(x.Elems) > 0
	case *syntax.ArrayExpr:
		for _, el := range x.Elems {
			if !isPromotable(el) {
				return false
			}
		}
		return len(x.Elems) > 0
	case *syntax.FieldExpr:
		return isPromotable(x.X)
	}
	return false
}

// isPromotableExpr is isPromotable plus struct literals (no `..base`)
// whose fields are promotable, fn items, and const items or associated
// consts: tokio's `vtable::<T, S>()` returns `&Vtable { poll: poll::<T, S>,
// .., trailer_offset: OffsetHelper::<T, S>::TRAILER_OFFSET }` as `&'static`.
func (fb *fnBuilder) isPromotableExpr(e syntax.Expr) bool {
	if isPromotable(e) {
		return true
	}
	switch x := unwrapParens(e).(type) {
	case *syntax.StructExpr:
		if x.Base != nil || len(x.Fields) == 0 {
			return false
		}
		for _, f := range x.Fields {
			if f.Value == nil || !fb.isPromotableOperand(f.Value) {
				return false
			}
		}
		return true
	case *syntax.CallExpr:
		// `&RawWakerVTable::new(clone::<W>, wake::<W>, ..)`: a
		// #[rustc_promotable] const fn (tokio's waker_vtable).
		pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
			return false
		}
		segs := pe.Path.Segments
		if segs[len(segs)-1].Name != "new" || segs[len(segs)-2].Name != "RawWakerVTable" {
			return false
		}
		for _, a := range x.Args {
			if !fb.isPromotableOperand(a) {
				return false
			}
		}
		return true
	case *syntax.ArrayExpr:
		// `&[Self::Fast, Self::Slow]` returned as `&'a [Self]` (clap's
		// derived ValueEnum::value_variants).
		for _, el := range x.Elems {
			if !fb.isPromotableOperand(el) {
				return false
			}
		}
		return len(x.Elems) > 0
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			if !fb.isPromotableOperand(el) {
				return false
			}
		}
		return len(x.Elems) > 0
	}
	return false
}

func (fb *fnBuilder) isPromotableOperand(e syntax.Expr) bool {
	if isPromotable(e) {
		return true
	}
	switch x := unwrapParens(e).(type) {
	case *syntax.StructExpr, *syntax.ArrayExpr, *syntax.TupleExpr:
		return fb.isPromotableExpr(x)
	case *syntax.PathExpr:
		if x.Path == nil || x.Path.QSelf != nil || len(x.Path.Segments) == 0 {
			return false
		}
		if len(x.Path.Segments) == 1 {
			seg := x.Path.Segments[0]
			if _, isLocal := fb.lookupLocalMarked(seg.Name, seg.Mark); isLocal {
				return false
			}
		}
		if len(x.Path.Segments) == 2 && x.Path.Segments[0].Name == "Self" && fb.selfTy != nil && fb.selfTy.Kind == TyEnum {
			// `Self::Fast`: a unit variant of the impl's enum.
			if en := fb.l.enumMap[fb.selfTy.Name]; en != nil {
				for _, v := range en.Variants {
					if v.Name == x.Path.Segments[1].Name {
						return len(v.Fields) == 0 && !v.Tuple
					}
				}
			}
			return false
		}
		switch ent := fb.l.cp.ResolveValue(x.Path, fb.mod).(type) {
		case *interp.FnDef:
			return ent != nil
		case *interp.ConstDef:
			return ent != nil && !ent.Static
		case *interp.VariantDef:
			// A unit variant (`Mode::Fast`).
			return ent != nil && ent.Kind == syntax.UnitStruct
		case nil:
			// `OffsetHelper::<T, S>::TRAILER_OFFSET`: an associated const.
			last := x.Path.Segments[len(x.Path.Segments)-1].Name
			return len(x.Path.Segments) >= 2 && last != "" && strings.ToUpper(last) == last && last[0] >= 'A' && last[0] <= 'Z'
		}
	}
	return false
}

// promoKey identifies a promoted constant: its expression and type.
type promoKey struct {
	e syntax.Expr
	t string
}

// promoteConstPlace is the place `CONST`, `CONST[..]` / `CONST.f` borrows
// when its root is a non-static const item of a freeze type with no drop
// glue: the const's value promoted to a static (`&ALL_THE_NUMS[i]` is
// `'static`; hashbrown's `&ALIGNED_TAGS.tags` outlives the fn returning it).
func (fb *fnBuilder) promoteConstPlace(e syntax.Expr) (Place, bool) {
	var projs []syntax.Expr
	root := unwrapParens(e)
	for {
		switch x := root.(type) {
		case *syntax.IndexExpr:
			projs = append(projs, x)
			root = unwrapParens(x.X)
			continue
		case *syntax.FieldExpr:
			projs = append(projs, x)
			root = unwrapParens(x.X)
			continue
		}
		break
	}
	pe, ok := root.(*syntax.PathExpr)
	if !ok {
		return Place{}, false
	}
	if len(pe.Path.Segments) == 1 {
		if _, isLocal := fb.lookupLocalMarked(pe.Path.Segments[0].Name, pe.Path.Segments[0].Mark); isLocal {
			return Place{}, false
		}
	}
	cd, ok := fb.l.cp.ResolveValue(pe.Path, fb.mod).(*interp.ConstDef)
	if !ok || cd.Static || cd.Expr == nil || cd.Type == nil {
		return Place{}, false
	}
	t := fb.l.resolveType(cd.Type, cd.Mod, nil, nil)
	if t == nil || fb.l.needsDrop(t) || !fb.l.isFreezeTy(t, 0) {
		return Place{}, false
	}
	key := promoKey{e: root, t: t.Mangle()}
	sd := fb.l.promoted[key]
	if sd == nil {
		fnName, err := fb.l.ensureConstFn(cd, t)
		if err != nil {
			return Place{}, false
		}
		sd = &StaticDef{Name: "gr_static_" + strings.TrimPrefix(fnName, "gr_const_") + "_promoted", Type: t, InitFn: fnName}
		if fb.l.promoted == nil {
			fb.l.promoted = map[promoKey]*StaticDef{}
		}
		fb.l.promoted[key] = sd
		fb.l.staticMap[sd.Name] = sd
		fb.l.prog.Statics = append(fb.l.prog.Statics, sd)
	}
	pt := &Type{Kind: TyPtr, Elem: sd.Type, Mut: true}
	addr := fb.newTemp(pt)
	fb.emitAssign(addr, Rvalue{Kind: RvIntrinsic, Intrinsic: "static_addr", AggName: sd.Name, Type: pt})
	fb.promotedRoot = &Place{Local: addr.Local, Projs: []Projection{{Kind: ProjDeref, Type: sd.Type}}, Type: sd.Type}
	fb.promotedRootExpr = root
	defer func() { fb.promotedRoot, fb.promotedRootExpr = nil, nil }()
	return fb.lowerPlace(e), true
}

// isFreezeTy reports whether t has no interior mutability (no Cell,
// RefCell, UnsafeCell, locks or atomics), so a shared static can stand in
// for each use of a const of type t. Structs and enums are freeze when all
// their fields are.
func (l *lowerer) isFreezeTy(t *Type, depth int) bool {
	if t == nil || depth > 16 {
		return false
	}
	switch t.Kind {
	case TyCell, TyRefCell, TyUnsafeCell, TyMutex, TyRwLock, TyAtomic:
		return false
	case TyArray:
		return l.isFreezeTy(t.Elem, depth+1)
	case TyOption:
		// `Option<Color>` fields (clap's `&STYLES` of anstyle Styles).
		return l.isFreezeTy(t.Elem, depth+1)
	case TyResult:
		return l.isFreezeTy(t.Ok, depth+1) && l.isFreezeTy(t.Err, depth+1)
	case TyTuple:
		for _, el := range t.Elems {
			if !l.isFreezeTy(el, depth+1) {
				return false
			}
		}
		return true
	case TyStruct:
		st := l.structMap[t.Name]
		if st == nil || st.IsUnion {
			return false
		}
		for _, f := range st.Fields {
			if !l.isFreezeTy(f.Type, depth+1) {
				return false
			}
		}
		return true
	case TyEnum:
		en := l.enumMap[t.Name]
		if en == nil {
			return false
		}
		for _, v := range en.Variants {
			for _, f := range v.Fields {
				if !l.isFreezeTy(f.Type, depth+1) {
					return false
				}
			}
		}
		return true
	}
	// Pointers, references and fn pointers are Freeze whatever they point to.
	return t.IsNumeric() || t.Kind == TyBool || t.Kind == TyChar || t.Kind == TyStr || t.Kind == TyUnit ||
		t.Kind == TyFnPtr || t.Kind == TyPtr || t.Kind == TyRef
}

// promoteRef lowers `&e` for a promotable e as a reference to a static
// initialised (once, on first use) with e's value.
func (fb *fnBuilder) promoteRef(e syntax.Expr, want *Type) (Operand, bool) {
	if lit, ok := unwrapParens(e).(*syntax.LitExpr); ok && lit.Kind != syntax.LitStr && lit.Kind != syntax.LitByteStr && lit.Kind != syntax.LitCStr {
		// Equal scalar literals promote to one shared static.
		ck := fmt.Sprintf("%d|%s|%s|%v|%s|%s", lit.Kind, lit.Text, lit.Val, lit.Bool, lit.Suffix, want.Mangle())
		if fb.l.promoLits == nil {
			fb.l.promoLits = map[string]syntax.Expr{}
		}
		if prev, ok := fb.l.promoLits[ck]; ok {
			e = prev
		} else {
			fb.l.promoLits[ck] = e
		}
	}
	key := promoKey{e: e, t: want.Mangle()}
	generic := !isPromotable(e)
	if generic {
		// Fn items and associated consts depend on this instance's type
		// arguments: one static per monomorphized function.
		key.t += "|" + fb.fn.Name
	}
	sd := fb.l.promoted[key]
	if sd == nil {
		t := want
		// A placeholder part (`&[_]` partially inferred as `[(); 3]`) is not
		// the literal's type: lower it the ordinary way.
		if fb.l.needsDrop(t) || hasUnitPart(t) || (generic && !fb.l.isFreezeTy(t, 0)) {
			return Operand{}, false
		}
		cd := &interp.ConstDef{Name: fmt.Sprintf("promoted%d", len(fb.l.promoted)), Expr: e, Mod: fb.mod}
		var fnName string
		var err error
		if generic {
			fnName, err = fb.l.ensureConstFnIn(cd, t, fb.selfTy, fb.tyArgs, fb.l.curConstArgs)
		} else {
			fnName, err = fb.l.ensureConstFn(cd, t)
		}
		if err != nil {
			return Operand{}, false
		}
		fb.l.fnMap[fnName].Memo = false
		sd = &StaticDef{Name: "gr_static_" + strings.TrimPrefix(fnName, "gr_const_"), Type: t, InitFn: fnName}
		if fb.l.promoted == nil {
			fb.l.promoted = map[promoKey]*StaticDef{}
		}
		fb.l.promoted[key] = sd
		fb.l.staticMap[sd.Name] = sd
		fb.l.prog.Statics = append(fb.l.prog.Statics, sd)
	}
	pt := &Type{Kind: TyPtr, Elem: sd.Type, Mut: true}
	addr := fb.newTemp(pt)
	fb.emitAssign(addr, Rvalue{Kind: RvIntrinsic, Intrinsic: "static_addr", AggName: sd.Name, Type: pt})
	p := Place{Local: addr.Local, Projs: []Projection{{Kind: ProjDeref, Type: sd.Type}}, Type: sd.Type}
	rt := &Type{Kind: TyRef, Elem: sd.Type}
	tmp := fb.newTemp(rt)
	fb.emitAssign(tmp, Rvalue{Kind: RvRef, Place: p, Type: rt})
	return Operand{Kind: OpCopy, Place: tmp}, true
}

// hasUnitPart reports whether t is, or has an element / field type that is,
// unit or unknown: a not-yet-inferred placeholder.
func hasUnitPart(t *Type) bool {
	if t == nil || t.Kind == TyUnit {
		return true
	}
	switch t.Kind {
	case TyArray, TySlice, TyRef:
		return hasUnitPart(t.Elem)
	case TyTuple:
		for _, el := range t.Elems {
			if hasUnitPart(el) {
				return true
			}
		}
	}
	return false
}

// mentionsUnboundConst reports whether e names a const generic parameter of
// the function being lowered, or of its impl, that this instance leaves unbound.
func (fb *fnBuilder) mentionsUnboundConst(e syntax.Expr) bool {
	found := false
	interp.VisitSyntax(e, func(n any) bool {
		if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && fb.constParamUnbound(pe.Path.Segments[0].Name) {
			found = true
		}
		return !found
	})
	return found
}

// lowerCondExpr lowers the boolean condition of an `if` / `while`. Its
// temporaries (`while borrow().do_stuff()`) are dropped once it is
// evaluated, as rustc does, so each loop iteration drops its own. A
// condition with inner control flow (`&&`, `||`, blocks, if, match) may
// leave some temporaries unset, so those keep the enclosing scope's drops.
func (fb *fnBuilder) lowerCondExpr(c syntax.Expr) Operand {
	branchy := false
	interp.VisitSyntax(c, func(n any) bool {
		switch x := n.(type) {
		case *syntax.BinaryExpr:
			if x.Op == "&&" || x.Op == "||" {
				branchy = true
			}
		case *syntax.BlockExpr, *syntax.IfExpr, *syntax.MatchExpr, *syntax.ClosureExpr, *syntax.MacroExpr, *syntax.TryExpr:
			branchy = true
		}
		return !branchy
	})
	if branchy {
		first := len(fb.fn.Locals)
		v := fb.lowerExpr(c, BoolTy)
		fb.dropGuardTemps(first)
		return v
	}
	firstTemp := len(fb.fn.Locals)
	v := fb.lowerExpr(c, BoolTy)
	if fb.termSet(fb.cur) {
		return v
	}
	if v.Kind == OpCopy {
		snap := fb.newTemp(BoolTy)
		fb.emitAssign(snap, Rvalue{Kind: RvUse, Left: v, Type: BoolTy})
		v = Operand{Kind: OpCopy, Place: snap}
	}
	for id := firstTemp; id < len(fb.fn.Locals); id++ {
		loc := fb.fn.Locals[id]
		if loc.Name != "" || fb.movedLocals[LocalID(id)] || !fb.l.needsDrop(loc.Type) {
			continue
		}
		fb.emitDropLocal(LocalID(id))
		fb.markMoved(Operand{Kind: OpCopy, Place: Place{Local: LocalID(id), Type: loc.Type}})
	}
	return v
}

// desugarAssert rewrites the builtin `assert` / `assert_cmp` expansions as
// plain syntax: `if !(c) { panic }`, and for assert_eq! / assert_ne!
// `{ let l = &L; let r = &R; if !(*l OP *r) { panic!(..) } }` with rustc's
// message (`assertion `left == right` failed[: msg]\n  left: ..\n right: ..`).
func desugarAssert(x *syntax.BuiltinExpr) syntax.Expr {
	pos := x.Pos
	base := syntax.ExprBase{Pos: pos}
	name := func(s string) syntax.Expr {
		return &syntax.PathExpr{ExprBase: base, Path: &syntax.Path{Pos: pos, Segments: []syntax.PathSegment{{Name: s, Pos: pos}}}}
	}
	not := func(e syntax.Expr) syntax.Expr {
		return &syntax.UnaryExpr{ExprBase: base, Op: "!", X: &syntax.ParenExpr{ExprBase: base, X: e}}
	}
	block := func(stmts ...syntax.Stmt) *syntax.BlockExpr {
		return &syntax.BlockExpr{ExprBase: base, Stmts: stmts}
	}
	switch x.Name {
	case "assert":
		if len(x.Args) != 1 {
			return nil
		}
		p := &syntax.BuiltinExpr{ExprBase: base, Name: "panic", Text: x.Text, Fmt: x.Fmt}
		return &syntax.IfExpr{ExprBase: base, Cond: not(x.Args[0]), Then: block(&syntax.ExprStmt{Expr: p, Semi: true})}
	case "assert_cmp":
		if len(x.Args) != 2 {
			return nil
		}
		const ln, rn = "__gr_assert_left", "__gr_assert_right"
		deref := func(s string) syntax.Expr { return &syntax.UnaryExpr{ExprBase: base, Op: "*", X: name(s)} }
		ref := func(e syntax.Expr) syntax.Expr { return &syntax.RefExpr{ExprBase: base, X: e} }
		f := &syntax.FormatArgsExpr{ExprBase: base}
		f.Pieces = append(f.Pieces, syntax.FmtPiece{Lit: "assertion `left " + x.Text + " right` failed"})
		if x.Fmt != nil {
			f.Pieces = append(f.Pieces, syntax.FmtPiece{Lit: ": "})
			f.Pieces = append(f.Pieces, x.Fmt.Pieces...)
			f.Args = append(f.Args, x.Fmt.Args...)
		}
		n := len(f.Args)
		f.Args = append(f.Args, deref(ln), deref(rn))
		f.Pieces = append(f.Pieces,
			syntax.FmtPiece{Lit: "\n  left: "}, syntax.FmtPiece{IsArg: true, Arg: n, Spec: syntax.FmtSpec{Trait: "?", WidthArg: -1, Prec: -1, PrecArg: -1}},
			syntax.FmtPiece{Lit: "\n right: "}, syntax.FmtPiece{IsArg: true, Arg: n + 1, Spec: syntax.FmtSpec{Trait: "?", WidthArg: -1, Prec: -1, PrecArg: -1}})
		p := &syntax.BuiltinExpr{ExprBase: base, Name: "panic", Fmt: f}
		cmp := &syntax.BinaryExpr{ExprBase: base, Op: x.Text, L: deref(ln), R: deref(rn)}
		return block(
			&syntax.LetStmt{Pos: pos, Pat: &syntax.IdentPat{Name: ln, Pos: pos}, Init: ref(x.Args[0])},
			&syntax.LetStmt{Pos: pos, Pat: &syntax.IdentPat{Name: rn, Pos: pos}, Init: ref(x.Args[1])},
			&syntax.ExprStmt{Expr: &syntax.IfExpr{ExprBase: base, Cond: not(cmp), Then: block(&syntax.ExprStmt{Expr: p, Semi: true})}},
		)
	}
	return nil
}

// lowerAssertCmp lowers assert_eq! / assert_ne! (desugared as ds): the
// operands are evaluated left to right, each typed by the other as rustc
// unifies them (`assert_eq!((b.f)(), 0xca7f000d)` makes the literal an
// isize; an unsuffixed literal on the left takes the right's type), then
// bound by reference to the names ds's comparison and message use.
func (fb *fnBuilder) lowerAssertCmp(x *syntax.BuiltinExpr, ds *syntax.BlockExpr) Operand {
	lE, rE := x.Args[0], x.Args[1]
	var l, r Operand
	if isLitLike(lE) && !isLitLike(rE) {
		r = fb.lowerExpr(rE, nil)
		l = fb.lowerExpr(lE, seqLitHint(lE, r.Type()))
	} else {
		l = fb.lowerExpr(lE, nil)
		r = fb.lowerExpr(rE, seqLitHint(rE, l.Type()))
	}
	if fb.termSet(fb.cur) {
		return fb.unitOp()
	}
	if lt, rt := l.Type(), r.Type(); lt != nil && rt != nil && !TypeEq(lt, rt) && lt.IsNumeric() && rt.IsNumeric() {
		if r.Kind == OpConst {
			r = fb.coerce(r, lt)
		} else if l.Kind == OpConst {
			l = fb.coerce(l, rt)
		}
	}
	fb.pushScope()
	for i, op := range []Operand{l, r} {
		name := []string{"__gr_assert_left", "__gr_assert_right"}[i]
		p := fb.toPlace(op)
		rt := &Type{Kind: TyRef, Elem: p.Type}
		id := fb.newLocal(name, rt, false)
		fb.emitAssign(Place{Local: id, Type: rt}, Rvalue{Kind: RvRef, Place: p, Type: rt})
		fb.bindNameMarked(name, 0, id)
	}
	if es, ok := ds.Stmts[len(ds.Stmts)-1].(*syntax.ExprStmt); ok {
		fb.lowerExpr(es.Expr, UnitTy)
	}
	fb.popScope()
	return fb.unitOp()
}

// isUnsuffixedNumLit reports an unsuffixed (possibly negated) numeric literal.
func isUnsuffixedNumLit(e syntax.Expr) bool {
	switch x := unwrapParens(e).(type) {
	case *syntax.LitExpr:
		return (x.Kind == syntax.LitInt || x.Kind == syntax.LitFloat) && x.Suffix == ""
	case *syntax.UnaryExpr:
		return x.Op == "-" && isUnsuffixedNumLit(x.X)
	}
	return false
}

// isLitLike reports an expression whose type comes from what it is
// compared with: an unsuffixed numeric literal, an array literal, or
// `Some` / `Ok` / `Err` / `None` around such (`assert_eq!(Ok(1), r)`).
// It has no side effects, so it may be lowered after the other side.
func isLitLike(e syntax.Expr) bool {
	switch x := unwrapParens(e).(type) {
	case *syntax.CallExpr:
		pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr)
		if !ok || len(pe.Path.Segments) != 1 || len(x.Args) != 1 {
			return false
		}
		switch pe.Path.Segments[0].Name {
		case "Some", "Ok", "Err":
			a := unwrapParens(x.Args[0])
			if l, isLit := a.(*syntax.LitExpr); isLit {
				return l.Suffix == "" || l.Kind == syntax.LitStr
			}
			return isLitLike(a)
		}
		return false
	case *syntax.PathExpr:
		return len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == "None"
	case *syntax.MacroExpr:
		// `vec![17, 2]` / `vec![0; 3]` of unsuffixed integer literals.
		if x.Mac == nil || x.Mac.Path == nil || len(x.Mac.Path.Segments) == 0 || x.Mac.Path.Segments[len(x.Mac.Path.Segments)-1].Name != "vec" || len(x.Mac.Tokens) == 0 {
			return false
		}
		for _, t := range x.Mac.Tokens {
			switch {
			case t.Kind == syntax.Int && !strings.ContainsAny(t.Text, "iu"):
			case t.Kind == syntax.Punct && (t.Text == "," || t.Text == ";"):
			default:
				return false
			}
		}
		return true
	}
	return isUnsuffixedNumLit(e) || isArrayLit(e)
}

// isArrayLit reports an array literal, possibly borrowed (`[1, 2]`, `&[0; 3]`).
func isArrayLit(e syntax.Expr) bool {
	switch x := unwrapParens(e).(type) {
	case *syntax.ArrayExpr, *syntax.ArrayRepeatExpr:
		return true
	case *syntax.RefExpr:
		return isArrayLit(x.X)
	}
	return false
}

// seqLitHint is the expected type for e compared against a value of type
// other: an array literal compared with a Vec / slice / array takes its
// element type (`assert_eq!(v, [0, 1, 2])` with v: Vec<usize>); otherwise
// other itself.
func seqLitHint(e syntax.Expr, other *Type) *Type {
	if other == nil || !isArrayLit(e) {
		return other
	}
	o := other
	for o != nil && o.Kind == TyRef {
		o = o.Elem
	}
	if o == nil || (o.Kind != TyVec && o.Kind != TySlice && o.Kind != TyArray) || o.Elem == nil {
		return other
	}
	var arr *syntax.ArrayExpr
	inner := unwrapParens(e)
	refs := 0
	for {
		re, ok := inner.(*syntax.RefExpr)
		if !ok {
			break
		}
		refs++
		inner = unwrapParens(re.X)
	}
	n := int64(-1)
	if a, ok := inner.(*syntax.ArrayExpr); ok {
		arr = a
		n = int64(len(arr.Elems))
	} else if o.Kind == TyArray {
		n = o.Len
	}
	if n < 0 {
		return nil
	}
	h := &Type{Kind: TyArray, Elem: o.Elem, Len: n}
	for ; refs > 0; refs-- {
		h = &Type{Kind: TyRef, Elem: h}
	}
	return h
}

// placeRootIsRvalue reports whether the field / index chain e (`(a, b).1`,
// `[x][0].f`) starts at an owned rvalue rather than a named place.
func placeRootIsRvalue(e syntax.Expr) bool {
	for {
		switch x := unwrapParens(e).(type) {
		case *syntax.FieldExpr:
			e = x.X
		case *syntax.IndexExpr:
			e = x.X
		default:
			return isOwnedRvalue(e)
		}
	}
}

// hasDerefProj reports whether p goes through a pointer.
func hasDerefProj(p Place) bool {
	for _, pr := range p.Projs {
		if pr.Kind == ProjDeref {
			return true
		}
	}
	return false
}

// refScrutWant puts a pattern's hinted type behind the reference a `&x` /
// `&mut x` scrutinee makes (`if let Pat::Ident(i) = &mut p`): wanting the
// enum itself would lower a copy, and writes through `i` would miss p.
func refScrutWant(x syntax.Expr, want *Type) *Type {
	if re, ok := unwrapParens(x).(*syntax.RefExpr); ok && !re.Raw && want != nil && want.Kind != TyRef {
		return &Type{Kind: TyRef, Elem: want, Mut: re.Mut}
	}
	return want
}
