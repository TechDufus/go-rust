package mir

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// completeOrNil returns t when every component type is known, else nil: a
// partially inferred hint (`(T, <unknown>)`) cannot type a result temporary.
func completeOrNil(t *Type) *Type {
	var complete func(t *Type) bool
	complete = func(t *Type) bool {
		if t == nil {
			return false
		}
		for _, el := range t.Elems {
			if !complete(el) {
				return false
			}
		}
		switch t.Kind {
		case TyRef, TyPtr, TySlice, TyArray, TyVec, TyBox, TyOption, TyRc, TyRange, TyHashSet:
			return complete(t.Elem)
		case TyResult:
			return complete(t.Ok) && complete(t.Err)
		case TyHashMap:
			return complete(t.Key) && complete(t.Val)
		}
		return true
	}
	if complete(t) {
		return t
	}
	return nil
}

// pickImplByArg chooses, for `Type::f(arg)` where several trait impls of
// Type declare f (`From<&[A]>` and `From<VarZeroVecOwned<T, F>>`), the impl
// whose trait argument matches arg's type. The argument is lowered once to
// decide and returned for reuse; with a single candidate nothing is lowered.
func (fb *fnBuilder) pickImplByArg(td *interp.TypeDef, name string, args []syntax.Expr) (*interp.Impl, map[int]Operand) {
	if len(args) != 1 {
		return nil, nil
	}
	var cands []*interp.Impl
	for _, im := range td.Impls {
		if fn, ok := im.Fns[name]; ok && fn.Item != nil && im.Item != nil && im.Item.Trait != nil && len(im.Item.Trait.Segments) > 0 {
			cands = append(cands, im)
		}
	}
	if len(cands) < 2 {
		return nil, nil
	}
	op := fb.lowerExpr(args[0], nil)
	pre := map[int]Operand{0: op}
	at := op.Type()
	if at == nil {
		return nil, pre
	}
	for _, im := range cands {
		seg := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
		if seg.Args == nil || len(seg.Args.Args) != 1 || seg.Args.Args[0].Type == nil {
			continue
		}
		pset := map[string]bool{}
		for _, gp := range im.Item.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				pset[gp.Name] = true
			}
		}
		if fb.l.matchTypePattern(seg.Args.Args[0].Type, im.Mod, at, pset, map[string]*Type{}) {
			return im, pre
		}
	}
	return nil, pre
}

// callRetWrapper names the outer type ("Result", "Option", or another
// name) a function path returns, from its free fn or, for `Type::f`, the
// first impl of Type declaring f. Unresolvable paths give "?", "" when
// the return is not a plain path type.
func (fb *fnBuilder) callRetWrapper(p *syntax.Path) string {
	var ret syntax.Type
	if ent := fb.l.cp.ResolveValue(p, fb.mod); ent != nil {
		if fd, ok := ent.(*interp.FnDef); ok && fd.Item != nil {
			ret = fd.Item.Sig.Ret
		} else if len(p.Segments) >= 2 {
			tp := &syntax.Path{Global: p.Global, Segments: p.Segments[:len(p.Segments)-1]}
			if td, ok := fb.l.cp.ResolveType(tp, fb.mod).(*interp.TypeDef); ok {
				for _, im := range td.Impls {
					if fn, ok := im.Fns[p.Segments[len(p.Segments)-1].Name]; ok && fn.Item != nil {
						ret = fn.Item.Sig.Ret
						break
					}
				}
			}
		}
	} else {
		return "?"
	}
	if rpt, ok := ret.(*syntax.PathType); ok && rpt.Path != nil && len(rpt.Path.Segments) > 0 {
		return rpt.Path.Segments[len(rpt.Path.Segments)-1].Name
	}
	return ""
}

// selfFromWrappedWant returns the wanted type of Self when ret is
// `Result<Self, _>` / `Option<Self>` / `&Self` and want the matching
// Result/Option/reference.
func selfFromWrappedWant(ret syntax.Type, want *Type) *Type {
	if want == nil {
		return nil
	}
	if r, ok := ret.(*syntax.RefType); ok {
		if pt, ok := r.Elem.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" && want.Kind == TyRef {
			return want.Elem
		}
		return nil
	}
	rt, ok := ret.(*syntax.PathType)
	if !ok || rt.Path == nil || len(rt.Path.Segments) == 0 {
		return nil
	}
	seg := rt.Path.Segments[len(rt.Path.Segments)-1]
	if seg.Args == nil || len(seg.Args.Args) == 0 || seg.Args.Args[0].Type == nil {
		return nil
	}
	at, ok := seg.Args.Args[0].Type.(*syntax.PathType)
	if !ok || at.Path == nil || len(at.Path.Segments) != 1 || at.Path.Segments[0].Name != "Self" {
		return nil
	}
	switch {
	case seg.Name == "Result" && want.Kind == TyResult:
		return want.Ok
	case seg.Name == "Option" && want.Kind == TyOption:
		return want.Elem
	}
	return nil
}

// selfFromParamPattern returns the type Self stands for when a parameter
// written as pat (`Self`, `&Self`, `&[Self]`, `Arc<Self>`, `Pin<&mut Self>`)
// receives an argument of type at, or nil.
func selfFromParamPattern(pat syntax.Type, at *Type) *Type {
	if at == nil {
		return nil
	}
	switch p := pat.(type) {
	case *syntax.PathType:
		if p.Path != nil && p.Path.QSelf == nil && len(p.Path.Segments) == 1 && p.Path.Segments[0].Name == "Self" && p.Path.Segments[0].Args == nil {
			return at
		}
		// `fn wake(arc_self: Arc<Self>)` (tokio's Wake): Self is the pointee.
		if p.Path != nil && p.Path.QSelf == nil && len(p.Path.Segments) >= 1 {
			last := p.Path.Segments[len(p.Path.Segments)-1]
			if last.Args == nil || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
				return nil
			}
			inner := last.Args.Args[0].Type
			switch last.Name {
			case "Rc", "Arc":
				if at.Kind == TyRc {
					return selfFromParamPattern(inner, at.Elem)
				}
			case "Box":
				if at.Kind == TyBox {
					return selfFromParamPattern(inner, at.Elem)
				}
			case "Pin":
				return selfFromParamPattern(inner, at)
			}
		}
	case *syntax.RefType:
		if at.Kind == TyRef {
			return selfFromParamPattern(p.Elem, at.Elem)
		}
	case *syntax.PtrType:
		// `Latch::set(&latch)` with `fn set(this: *const Self)`: the
		// reference coerces to the raw pointer.
		if at.Kind == TyPtr || at.Kind == TyRef {
			return selfFromParamPattern(p.Elem, at.Elem)
		}
	case *syntax.SliceType:
		if at.Kind == TySlice || at.Kind == TyArray || at.Kind == TyVec {
			return selfFromParamPattern(p.Elem, at.Elem)
		}
	}
	return nil
}

// intoRecvHintFor is intoRecvHint for a `recv.into()` call e, else nil.
func (fb *fnBuilder) intoRecvHintFor(e *syntax.MethodCallExpr, want *Type) *Type {
	if e.Method != "into" || len(e.Args) != 0 {
		return nil
	}
	return fb.intoRecvHint(want, e.Recv)
}

// intoRecvHint is the expected type of recv in `Type::f(..).into()` when
// Type is generic and written without arguments: want's impl
// `From<&Type<..>>` (or `From<Type<..>>`), instantiated with want's
// arguments, fixes them (`VarZeroSlice::new_empty().into()` into a
// `VarZeroVec<str>` is a `&VarZeroSlice<str>`). nil when undetermined.
func (fb *fnBuilder) intoRecvHint(want *Type, recv syntax.Expr) *Type {
	if want == nil || (want.Kind != TyStruct && want.Kind != TyEnum) {
		return nil
	}
	ce, ok := unwrapParens(recv).(*syntax.CallExpr)
	if !ok {
		return nil
	}
	pe, ok := unwrapParens(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) < 2 || pe.Path.Segments[len(pe.Path.Segments)-2].Args != nil {
		return nil
	}
	rtd, ok := fb.l.cp.ResolveType(&syntax.Path{Global: pe.Path.Global, Segments: pe.Path.Segments[:len(pe.Path.Segments)-1]}, fb.mod).(*interp.TypeDef)
	if !ok || len(rtd.Generics) == 0 {
		return nil
	}
	wtd := fb.l.structDefs[want.Name]
	if want.Kind == TyEnum {
		wtd = fb.l.enumDefs[want.Name]
	}
	if wtd == nil {
		return nil
	}
	for _, im := range wtd.Impls {
		if im.Item == nil || im.Item.Trait == nil || len(im.Item.Trait.Segments) == 0 || im.SelfAST == nil {
			continue
		}
		seg := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
		if seg.Name != "From" || seg.Args == nil || len(seg.Args.Args) != 1 || seg.Args.Args[0].Type == nil {
			continue
		}
		pat := seg.Args.Args[0].Type
		inner := pat
		if r, ok := pat.(*syntax.RefType); ok {
			inner = r.Elem
		}
		ipt, ok := inner.(*syntax.PathType)
		if !ok || ipt.Path == nil {
			continue
		}
		if itd, ok := fb.l.cp.ResolveType(ipt.Path, im.Mod).(*interp.TypeDef); !ok || itd != rtd {
			continue
		}
		gset := map[string]bool{}
		for _, gp := range im.Item.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				gset[gp.Name] = true
			}
		}
		sub := map[string]*Type{}
		fb.inferTypeParamFromAST(im.SelfAST, want, gset, sub)
		if mentionsUnboundParam(pat, gset, sub) {
			continue
		}
		return fb.l.resolveType(pat, im.Mod, nil, sub)
	}
	return nil
}

// lowerBlanketConversion lowers the std blanket conversions `impl<T> From<T> for T`
// (`T::from(x)`) and `impl<T, U: Into<T>> TryFrom<U> for T` with `Error = Infallible`
// (`T::try_from(x)` where `x: T`), once no user impl matched.
func (fb *fnBuilder) lowerBlanketConversion(t *Type, name string, e *syntax.CallExpr, want *Type) (Operand, bool) {
	if t == nil || t.Kind == TyUnit || len(e.Args) != 1 {
		return Operand{}, false
	}
	switch {
	case name == "from":
		arg := fb.lowerExpr(e.Args[0], t)
		if TypeEq(arg.Type(), t) {
			return arg, true
		}
		return fb.coerce(arg, t), true
	case name == "try_from" && !t.IsNumeric():
		argWant := t
		if t.Kind == TyChar {
			argWant = U32Ty // `impl TryFrom<u32> for char`
		}
		arg := fb.lowerExpr(e.Args[0], argWant)
		if t.Kind == TyChar && arg.Type() != nil && arg.Type().Kind == TyU32 {
			return fb.lowerCharTryFrom(arg), true
		}
		if t.Kind == TyChar && arg.Type() != nil && arg.Type().Kind == TyU8 {
			// `impl From<u8> for char`, so TryFrom<u8> is the blanket,
			// infallible one.
			c := fb.newTemp(CharTy)
			fb.emitAssign(c, Rvalue{Kind: RvCast, Left: arg, CastTy: CharTy, Type: CharTy})
			arg = Operand{Kind: OpCopy, Place: c}
		} else if !TypeEq(arg.Type(), t) {
			fb.fail(e.Pos, "unsupported call `try_from` from %s to %s in MIR (in %s)", arg.Type(), t, fb.fn.Name)
			return fb.unitOp(), true
		}
		errTy := fb.l.resolvePathType(&syntax.Path{Global: true, Segments: []syntax.PathSegment{{Name: "core"}, {Name: "convert"}, {Name: "Infallible"}}}, fb.mod, nil, nil)
		if want != nil && want.Kind == TyResult && want.Err != nil {
			errTy = want.Err
		}
		if errTy == nil {
			errTy = UnitTy
		}
		rt := &Type{Kind: TyResult, Ok: t, Err: errTy}
		tmp := fb.newTemp(rt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{arg}, Type: rt})
		return Operand{Kind: OpCopy, Place: tmp}, true
	}
	return Operand{}, false
}

// hasUserMethod reports whether a user impl declares method name for t.
func (fb *fnBuilder) hasUserMethod(t *Type, name string) bool {
	fn, _, _ := fb.l.lookupMethodIn(t, name, fb.mod)
	return fn != nil
}

// lowerPrimConversion lowers `T::from(x)` / `T::try_from(x)` for a primitive
// T that also has user impls (`impl From<PotentialCodePoint> for u32`). By
// the orphan rule those take a user type, so x's type picks the impl: a
// struct or enum argument calls the impl declared for it, a primitive one
// the std conversion.
func (fb *fnBuilder) lowerPrimConversion(t *Type, name string, e *syntax.CallExpr, want *Type) (Operand, bool) {
	hint := t
	if name == "try_from" && t.Kind == TyChar {
		hint = U32Ty // `impl TryFrom<u32> for char`
	} else if name == "try_from" {
		hint = nil
	}
	v := fb.lowerExpr(e.Args[0], hint)
	at := v.Type()
	if at == nil {
		return Operand{}, false
	}
	trait := "From"
	if name == "try_from" {
		trait = "TryFrom"
	}
	if at.Kind == TyStruct || at.Kind == TyEnum {
		fn, st, sub := fb.l.lookupTraitMethodWithTraitArgs(t, trait, name, []*Type{at})
		if fn == nil {
			fb.fail(e.Pos, "no impl of `%s<%s>` for %s in MIR (in %s)", trait, at, t, fb.fn.Name)
			return fb.unitOp(), true
		}
		return fb.emitUserCallOps(fn, st, sub, nil, []Operand{v}, want, e.Pos), true
	}
	switch {
	case name == "from" && TypeEq(at, t):
		return v, true
	case name == "from":
		tmp := fb.newTemp(t)
		fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: v, CastTy: t, Type: t})
		return Operand{Kind: OpCopy, Place: tmp}, true
	case t.Kind == TyChar && at.Kind == TyU32:
		return fb.lowerCharTryFrom(v), true
	case t.IsInt() && at.IsInt():
		return fb.lowerIntTryConvert(v, t), true
	}
	fb.fail(e.Pos, "unsupported call `%s` from %s to %s in MIR (in %s)", name, at, t, fb.fn.Name)
	return fb.unitOp(), true
}

// lowerIntTryConvert lowers `T::try_from(v)` / `v.try_into()` between integer
// types: Ok(v as T) when the value survives the round trip and keeps its sign,
// otherwise Err(TryFromIntError).
func (fb *fnBuilder) lowerIntTryConvert(v Operand, target *Type) Operand {
	src := v.Type()
	rt := &Type{Kind: TyResult, Ok: target, Err: fb.l.stdErrorType("TryFromIntError")}
	res := fb.newTemp(rt)
	if src == nil || !src.IsInt() {
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.coerce(v, target)}, Type: rt})
		return Operand{Kind: OpCopy, Place: res}
	}
	srcP := fb.newTemp(src)
	fb.emitAssign(srcP, Rvalue{Kind: RvUse, Left: v, Type: src})
	cast := fb.newTemp(target)
	fb.emitAssign(cast, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: srcP}, CastTy: target, Type: target})
	back := fb.newTemp(src)
	fb.emitAssign(back, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: cast}, CastTy: src, Type: src})
	ok := fb.newTemp(BoolTy)
	fb.emitAssign(ok, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: back}, Right: Operand{Kind: OpCopy, Place: srcP}, Type: BoolTy})
	// Same bits, different sign: -1i32 -> u32 or u32::MAX -> i32.
	var signed Place
	switch {
	case src.IsSignedInt() && target.IsUnsignedInt():
		signed = srcP
	case src.IsUnsignedInt() && target.IsSignedInt():
		signed = cast
	}
	if signed.Type != nil {
		nonNeg := fb.newTemp(BoolTy)
		fb.emitAssign(nonNeg, Rvalue{Kind: RvBinary, Op: ">=", Left: Operand{Kind: OpCopy, Place: signed}, Right: fb.intOp(0, signed.Type), Type: BoolTy})
		both := fb.newTemp(BoolTy)
		fb.emitAssign(both, Rvalue{Kind: RvBinary, Op: "&", Left: Operand{Kind: OpCopy, Place: ok}, Right: Operand{Kind: OpCopy, Place: nonNeg}, Type: BoolTy})
		ok = both
	}
	okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: ok}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
	fb.cur = okBB
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: cast}}, Type: rt})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = errBB
	// TryFromIntError records the overflow direction: negative sources underflow.
	setErr := func(kind string) {
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{fb.stdErrorValue("TryFromIntError", kind)}, Type: rt})
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	}
	if src.IsSignedInt() {
		neg := fb.newTemp(BoolTy)
		fb.emitAssign(neg, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: srcP}, Right: fb.intOp(0, src), Type: BoolTy})
		smallBB, largeBB := fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: neg}, Targets: []SwitchTarget{{Value: 1, Target: smallBB}}, Otherwise: largeBB})
		fb.cur = smallBB
		setErr("NegOverflow")
		fb.cur = largeBB
	}
	setErr("PosOverflow")
	fb.cur = joinBB
	return Operand{Kind: OpCopy, Place: res}
}

// implTraitArgsDiffer reports whether im's trait arguments are concrete and
// some differs from the corresponding one of args (a bound's).
func (l *lowerer) implTraitArgsDiffer(im *interp.Impl, args []*Type) bool {
	if interp.ImplTraitArgsMentionParams(im) || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
		return false
	}
	ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
	if ga == nil || im.SelfAST == nil {
		return false
	}
	self := l.resolveType(im.SelfAST, im.Mod, nil, nil) // `impl IntoResettable<Self> for char`
	i := 0
	for _, a := range ga.Args {
		if a.Type == nil || a.AssocName != "" {
			continue
		}
		if i < len(args) && args[i] != nil {
			if t := l.resolveType(a.Type, im.Mod, self, nil); t != nil && !TypeEq(t, args[i]) {
				return true
			}
		}
		i++
	}
	return false
}

// inferFromDynTraitArgs binds generics in the trait arguments of bounds
// (`dyn Tr<A, B>` / `impl Tr<A, B>`) from those of the trait object
// concrete.
func (fb *fnBuilder) inferFromDynTraitArgs(bounds []syntax.Bound, concrete *Type, gset map[string]bool, out map[string]*Type) {
	if concrete == nil || concrete.Kind != TyDynTrait {
		return
	}
	def := fb.l.dynMap[concrete.Name]
	if def == nil || len(def.TraitArgs) == 0 {
		return
	}
	for _, b := range bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Args == nil {
			continue
		}
		ti := 0
		for _, ga := range last.Args.Args {
			if ga.AssocName != "" || ga.Type == nil {
				continue
			}
			if ti < len(def.TraitArgs) && def.TraitArgs[ti] != nil {
				fb.inferTypeParamFromAST(ga.Type, def.TraitArgs[ti], gset, out)
			}
			ti++
		}
	}
}

func (fb *fnBuilder) lowerCall(e *syntax.CallExpr, want *Type) Operand {
	savedHint, savedHintFor := fb.opaqueRetHint, fb.opaqueRetHintFor
	fb.opaqueRetHint, fb.opaqueRetHintFor = nil, nil
	if want == nil {
		// A generic fn returning `impl Tr<A..>` whose arguments only a
		// later use fixes (winnow's `literal(*self).parse_next(i)`: Input,
		// `cut_err(p)`: Error): the checker's type of the call, a `dyn
		// Tr<..>`, binds them. It is only a hint: the call's value keeps
		// the callee's concrete opaque type.
		if pe, ok := unwrapParens(e.Fn).(*syntax.PathExpr); ok && pe.Path != nil {
			if fd, ok := fb.l.cp.ResolveValue(pe.Path, fb.mod).(*interp.FnDef); ok && fd.Item != nil && len(fd.Item.Sig.Generics.Params) > 0 {
				if _, opaque := fd.Item.Sig.Ret.(*syntax.ImplTraitType); opaque {
					if t := fb.l.inferredExpr(fb.def, e, fb.tyArgs); t != nil && t.Kind == TyDynTrait {
						fb.opaqueRetHint, fb.opaqueRetHintFor = t, e.Fn
					}
				}
			}
		}
	}
	savedCallee := fb.callee
	fb.callee = e.Fn
	defer func() {
		fb.callee = savedCallee
		fb.opaqueRetHint, fb.opaqueRetHintFor = savedHint, savedHintFor
	}()
	fnExpr := unwrapParens(e.Fn)
	if me, isMac := fnExpr.(*syntax.MacroExpr); isMac {
		if exp := fb.l.cp.ExpandExprMacro(me.Mac, fb.mod); exp != nil {
			fnExpr = unwrapParens(exp)
		}
	}
	// `(if is_err { Err } else { Ok })(v)` (icu_locale_core): evaluate the
	// condition, then the arguments, then call the chosen path.
	if ie, isIf := fnExpr.(*syntax.IfExpr); isIf {
		if ds := desugarIfCallee(ie, e); ds != nil {
			return fb.lowerExpr(ds, want)
		}
	}
	pe, ok := fnExpr.(*syntax.PathExpr)
	if !ok {
		if cl, isCl := fnExpr.(*syntax.ClosureExpr); isCl {
			return fb.lowerInlineClosure(cl, e.Args, want)
		}
		// Indirect call through expression / fn pointer
		callee := fb.lowerExpr(fnExpr, nil)
		return fb.lowerIndirectCall(callee, e.Args, want, e.Pos)
	}
	p := pe.Path
	if len(p.Segments) == 1 && p.QSelf == nil {
		name := p.Segments[0].Name
		// Local nested function, local tuple struct, or local closure variable call
		// (a local bound inside the fn's block, such as a parameter `f: F`
		// inside `fn f`, shadows the item; an outer `let f` does not).
		if fn, ok := fb.localFns[name]; ok && fb.localFnShadows(fn, name, p.Segments[0].Mark) {
			sub := fb.collectTurboArgs(fn, p.Segments[0].Args, nil)
			return fb.emitUserCall(fn, nil, sub, nil, e.Args, want, e.Pos)
		}
		if td, ok := fb.localTypes[name]; ok && td.Kind == interp.TDStruct {
			if len(td.Generics) > 0 {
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
				if want != nil && want.Kind == TyStruct && fb.l.structDefs[want.Name] == td {
					if ws := fb.l.structSubs[want.Name]; ws != nil {
						for i, gp := range td.Generics {
							if gargs[i] == nil && ws[gp] != nil {
								gargs[i] = ws[gp]
							}
						}
					}
				}
				preOps := make([]Operand, len(e.Args))
				gset := map[string]bool{}
				sub := map[string]*Type{}
				for i, gp := range td.Generics {
					if gargs[i] == nil {
						gset[gp] = true
					} else {
						sub[gp] = gargs[i]
					}
				}
				for i, a := range e.Args {
					preOps[i] = fb.lowerExpr(a, nil)
					if si, isSI := td.Item.(*syntax.StructItem); isSI && i < len(si.Fields) && len(gset) > 0 {
						fb.inferTypeParamFromAST(si.Fields[i].Type, preOps[i].Type(), gset, sub)
					}
				}
				for i, gp := range td.Generics {
					if gargs[i] == nil && sub[gp] != nil {
						gargs[i] = sub[gp]
					}
					if gargs[i] == nil && fb.tyArgs != nil && fb.tyArgs[gp] != nil {
						gargs[i] = fb.tyArgs[gp]
					}
				}
				sty := fb.l.instantiateTypeDef(td, gargs)
				st := fb.l.structMap[sty.Name]
				for i := range preOps {
					if st != nil && i < len(st.Fields) {
						preOps[i] = fb.coerce(preOps[i], st.Fields[i].Type)
					}
				}
				tmp := fb.newTemp(sty)
				fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: sty.Name, Elems: preOps, Type: sty})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			sty := fb.l.instantiateTypeDef(td, nil)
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
		if id, found := fb.lookupLocalMarked(name, p.Segments[0].Mark); found {
			if cl, isCl := fb.closures[id]; isCl {
				var hiddenScope map[string]LocalID
				for si := len(fb.scopes) - 1; si >= 0; si-- {
					if v, ok := fb.scopes[si][name]; ok && v == id {
						hiddenScope = fb.scopes[si]
						delete(hiddenScope, name)
						break
					}
				}
				res := fb.lowerInlineClosure(cl, e.Args, want)
				if hiddenScope != nil {
					hiddenScope[name] = id
				}
				return res
			}
			callee := Operand{Kind: OpCopy, Place: Place{Local: id, Type: fb.fn.Locals[id].Type}}
			res := fb.lowerIndirectCall(callee, e.Args, want, e.Pos)
			if fb.calledByValue(id, name) {
				// Calling an FnOnce consumes it: what it still owns drops now.
				fb.emitDropLocal(id)
				fb.markMoved(callee)
			}
			return res
		}
		if fb.capturedPlaces != nil {
			if cp, ok := fb.capturedPlaces[name]; ok {
				callee := Operand{Kind: OpCopy, Place: cp}
				return fb.lowerIndirectCall(callee, e.Args, want, e.Pos)
			}
		}
		// Self(...) tuple struct constructor inside `impl`
		if name == "Self" && fb.selfTy != nil && fb.selfTy.Kind == TyStruct {
			st := fb.l.structMap[fb.selfTy.Name]
			elems := make([]Operand, len(e.Args))
			for i, a := range e.Args {
				var fw *Type
				if st != nil && i < len(st.Fields) {
					fw = st.Fields[i].Type
				}
				v := fb.coerce(fb.lowerExpr(a, fw), fw)
				fb.markMoved(v)
				elems[i] = v
			}
			tmp := fb.newTemp(fb.selfTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: fb.selfTy.Name, Elems: elems, Type: fb.selfTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		// Prelude free functions: drop, size_of, align_of, stdout
		if name == "drop" && len(e.Args) == 1 {
			v := fb.lowerExpr(e.Args[0], nil)
			fb.markMoved(v)
			if fb.l.needsDrop(v.Type()) {
				fb.emitDropPlace(fb.toPlace(v))
			}
			return fb.unitOp()
		}
		if (name == "size_of" || name == "align_of") && len(e.Args) == 0 {
			targ := UnitTy
			if p.Segments[0].Args != nil && len(p.Segments[0].Args.Args) > 0 && p.Segments[0].Args.Args[0].Type != nil {
				targ = fb.l.resolveType(p.Segments[0].Args.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			}
			return fb.userSizeAlign("mem_"+name, targ)
		}
		if (name == "size_of_val" || name == "align_of_val") && len(e.Args) == 1 {
			v := fb.lowerExpr(e.Args[0], nil)
			vt := v.Type()
			// `size_of_val(self)` with `self: &str` / `&[T]` measures the unsized value.
			for vt != nil && vt.Kind == TyRef && vt.Elem != nil && (vt.Elem.Kind == TyStr || vt.Elem.Kind == TySlice) {
				p := fb.derefPlace(fb.toPlace(v))
				v, vt = Operand{Kind: OpCopy, Place: p}, p.Type
			}
			if name == "size_of_val" {
				if vt != nil && vt.Kind == TyStr {
					tmp := fb.newTemp(UsizeTy)
					fb.emitAssign(tmp, Rvalue{Kind: RvLen, Place: fb.toPlace(v), Type: UsizeTy})
					return Operand{Kind: OpCopy, Place: tmp}
				}
				if vt != nil && vt.Kind == TySlice {
					lenP := fb.newTemp(UsizeTy)
					fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: fb.toPlace(v), Type: UsizeTy})
					es := fb.userSizeAlign("mem_size_of", vt.Elem)
					tmp := fb.newTemp(UsizeTy)
					fb.emitAssign(tmp, Rvalue{Kind: RvBinary, Op: "*", Left: Operand{Kind: OpCopy, Place: lenP}, Right: es, Type: UsizeTy})
					return Operand{Kind: OpCopy, Place: tmp}
				}
			}
			targ := vt
			if targ != nil && (targ.Kind == TyRef || targ.Kind == TyPtr) && targ.Elem != nil {
				targ = targ.Elem
			} else if targ != nil && targ.Kind == TyStr {
				targ = U8Ty
			} else if targ != nil && targ.Kind == TySlice && targ.Elem != nil {
				targ = targ.Elem
			}
			if targ == nil {
				targ = UnitTy
			}
			intr := "mem_size_of"
			if name == "align_of_val" {
				intr = "mem_align_of"
			}
			return fb.userSizeAlign(intr, targ)
		}
		// Prelude constructors: Some(x), Ok(x), Err(e), stdout()
		if (name == "stdout" || name == "stderr") && len(e.Args) == 0 {
			if name == "stderr" {
				return fb.stdioNew(StderrTy)
			}
			return fb.stdioNew(StdoutTy)
		}
		if name == "Self" && fb.selfTy != nil && fb.selfTy.Kind == TyStruct {
			if st := fb.l.structMap[fb.selfTy.Name]; st != nil {
				var elems []Operand
				for i, ae := range e.Args {
					var fw *Type
					if i < len(st.Fields) {
						fw = st.Fields[i].Type
					}
					v := fb.lowerExpr(ae, fw)
					if fw != nil {
						v = fb.coerce(v, fw)
					}
					elems = append(elems, v)
				}
				tmp := fb.newTemp(fb.selfTy)
				fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: fb.selfTy.Name, Elems: elems, Type: fb.selfTy})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}
		if name == "Some" && len(e.Args) == 1 && fb.isPreludeCtor(p) {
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
		if name == "unreachable_unchecked" && len(e.Args) == 0 {
			fb.terminate(Terminator{Kind: TermUnreachable})
			fb.cur = fb.newBlock()
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
		}
		if name == "black_box" && len(e.Args) == 1 {
			return fb.lowerExpr(e.Args[0], want)
		}
		if name == "Ok" && len(e.Args) == 1 && fb.isPreludeCtor(p) {
			var okW, errW *Type
			if p.Segments[0].Args != nil && len(p.Segments[0].Args.Args) >= 1 && p.Segments[0].Args.Args[0].Type != nil {
				okW = fb.l.resolveType(p.Segments[0].Args.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			}
			if p.Segments[0].Args != nil && len(p.Segments[0].Args.Args) >= 2 && p.Segments[0].Args.Args[1].Type != nil {
				errW = fb.l.resolveType(p.Segments[0].Args.Args[1].Type, fb.mod, fb.selfTy, fb.tyArgs)
			}
			if want != nil && want.Kind == TyResult {
				if okW == nil {
					okW = want.Ok
				}
				if errW == nil {
					errW = want.Err
				}
			}
			v := fb.lowerExpr(e.Args[0], okW)
			if okW != nil {
				v = fb.coerce(v, okW)
			}
			if errW == nil && len(fb.closureRets) > 0 {
				ct := fb.closureRets[len(fb.closureRets)-1]
				if ct.retTy != nil && ct.retTy.Kind == TyResult && ct.retTy.Err != nil {
					errW = ct.retTy.Err
				}
			}
			if errW == nil && fb.fn != nil && fb.fn.RetType != nil && fb.fn.RetType.Kind == TyResult && fb.fn.RetType.Err != nil {
				errW = fb.fn.RetType.Err
			}
			if errW == nil {
				errW = StringTy
			}
			rt := &Type{Kind: TyResult, Ok: v.Type(), Err: errW}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{v}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if name == "Err" && len(e.Args) == 1 && fb.isPreludeCtor(p) {
			var okW, errW *Type
			if p.Segments[0].Args != nil && len(p.Segments[0].Args.Args) >= 1 && p.Segments[0].Args.Args[0].Type != nil {
				okW = fb.l.resolveType(p.Segments[0].Args.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			}
			if p.Segments[0].Args != nil && len(p.Segments[0].Args.Args) >= 2 && p.Segments[0].Args.Args[1].Type != nil {
				errW = fb.l.resolveType(p.Segments[0].Args.Args[1].Type, fb.mod, fb.selfTy, fb.tyArgs)
			}
			if want != nil && want.Kind == TyResult {
				if okW == nil {
					okW = want.Ok
				}
				if errW == nil {
					errW = want.Err
				}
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

	if len(p.Segments) >= 1 && p.QSelf == nil && p.Segments[len(p.Segments)-1].Name == "Wrapping" && len(e.Args) == 1 {
		var innerWant *Type
		if want != nil && isWrappingType(want) {
			if sd := fb.l.structMap[want.Name]; sd != nil && len(sd.Fields) == 1 {
				innerWant = sd.Fields[0].Type
			}
		}
		if ga := p.Segments[len(p.Segments)-1].Args; innerWant == nil && ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil {
			innerWant = fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
		}
		v := fb.lowerExpr(e.Args[0], innerWant)
		if innerWant != nil {
			v = fb.coerce(v, innerWant)
		}
		wty := fb.l.ensureWrappingStruct(v.Type())
		tmp := fb.newTemp(wty)
		fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: wty.Name, Elems: []Operand{v}, Type: wty})
		return Operand{Kind: OpCopy, Place: tmp}
	}

	// Local enum tuple variant (`LocalEnum::Var(x)`)
	if len(p.Segments) == 2 {
		if td, ok := fb.localTypes[p.Segments[0].Name]; ok && td.Kind == interp.TDEnum {
			if vi, ok2 := td.VariantIdx[p.Segments[1].Name]; ok2 {
				ety := fb.l.instantiateTypeDef(td, nil)
				en := fb.l.enumMap[ety.Name]
				ev := en.Variants[vi]
				elems := make([]Operand, len(e.Args))
				for i, a := range e.Args {
					var fw *Type
					if i < len(ev.Fields) {
						fw = ev.Fields[i].Type
					}
					elems[i] = fb.coerce(fb.lowerExpr(a, fw), fw)
				}
				tmp := fb.newTemp(ety)
				fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: ety.Name, VariantIdx: vi, Elems: elems, Type: ety})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}
	}

	// Qualified trait call: `<T as Trait>::method(args...)` or `<_ as Trait>::method(args...)`
	if p.QSelf != nil && len(p.Segments) >= 1 {
		last := p.Segments[len(p.Segments)-1]
		// `<Self as OutputSizeUser>::OutputSize::to_usize()`: the call's type is
		// the projection before the last segment.
		if len(p.Segments) >= 2 {
			projPath := &syntax.Path{Pos: p.Pos, Global: p.Global, QSelf: p.QSelf, QTrait: p.QTrait, Segments: p.Segments[:len(p.Segments)-1]}
			if pt := fb.l.resolveType(&syntax.PathType{Path: projPath}, fb.mod, fb.selfTy, fb.tyArgs); pt != nil && pt.Kind != TyUnit {
				if fn, st, sub := fb.l.lookupMethodIn(pt, last.Name, fb.mod); fn != nil {
					sub = fb.collectTurboArgs(fn, last.Args, sub)
					return fb.emitUserCall(fn, st, sub, nil, e.Args, want, e.Pos)
				}
				if last.Name == "default" && len(e.Args) == 0 {
					// `<S as Tr>::Rotator::<{3}>::default()` with a derived
					// (or builtin) Default: the projected type's default.
					return fb.lowerDefaultValue(pt, e.Pos)
				}
			}
		}
		var qSelf *Type
		var preArg0 *Operand
		if _, isInf := p.QSelf.(*syntax.InferType); isInf && len(e.Args) >= 1 {
			op0 := fb.lowerExpr(e.Args[0], nil)
			preArg0 = &op0
			qSelf = op0.Type()
		} else if isInf && want != nil {
			// `<_>::default()` passed where an `S` is expected: Self is S.
			qSelf = want
		} else {
			qSelf = fb.l.resolveType(p.QSelf, fb.mod, fb.selfTy, fb.tyArgs)
		}
		traitName := ""
		if p.QTrait != nil && len(p.QTrait.Segments) > 0 {
			traitName = p.QTrait.Segments[len(p.QTrait.Segments)-1].Name
		}
		callQSelf := func(fn *interp.FnDef, st *Type, sub map[string]*Type) Operand {
			sub = fb.collectTurboArgs(fn, last.Args, sub)
			if fn.Item != nil && fn.Item.Sig.SelfParam != nil && len(e.Args) >= 1 {
				var selfArg Operand
				if preArg0 != nil {
					selfArg = *preArg0
				} else {
					// `<u8 as Unit>::is_ascii(&1)`: the receiver is Self (or a
					// reference to it), which types its literals.
					var selfWant *Type
					if sp := fn.Item.Sig.SelfParam; st != nil && sp.Type == nil {
						selfWant = st
						if sp.Ref {
							selfWant = &Type{Kind: TyRef, Elem: st, Mut: sp.Mut}
						}
					}
					selfArg = fb.lowerExpr(e.Args[0], selfWant)
				}
				return fb.emitUserCall(fn, st, sub, &selfArg, e.Args[1:], want, e.Pos)
			}
			if preArg0 != nil {
				ops := make([]Operand, len(e.Args))
				ops[0] = *preArg0
				for i := 1; i < len(e.Args); i++ {
					ops[i] = fb.lowerExpr(e.Args[i], nil)
				}
				return fb.emitUserCallOps(fn, st, sub, nil, ops, want, e.Pos)
			}
			return fb.emitUserCall(fn, st, sub, nil, e.Args, want, e.Pos)
		}
		// `<S as T<5>>::l()` / `<W as T<1>>::l()`: const trait arguments pick
		// the impl (`impl T<1> for W`) or bind its const parameters
		// (`impl<const N: usize> T<N> for S`).
		if p.QTrait != nil && len(p.QTrait.Segments) > 0 {
			if ta := p.QTrait.Segments[len(p.QTrait.Segments)-1].Args; ta != nil && !ta.Paren && len(ta.Args) > 0 {
				if fn, st, sub, consts := fb.lookupTraitMethodConstArgs(qSelf, traitName, last.Name, ta); fn != nil && fn.Item != nil && fn.Item.Sig.SelfParam == nil {
					sub = fb.collectTurboArgs(fn, last.Args, sub)
					return fb.emitUserCallWithConsts(fn, st, sub, consts, nil, e.Args, want, e.Pos)
				}
				// `<S2 as Bar<bool>>::bar(&s2)`: type trait arguments pick the
				// impl and bind a provided method's trait parameters.
				if tys := fb.traitTypeArgs(ta); tys != nil {
					if fn, st, sub := fb.l.lookupTraitMethodWithTraitArgs(qSelf, traitName, last.Name, tys); fn != nil {
						return callQSelf(fn, st, sub)
					}
				}
			}
		}
		// `<u8>::checked_add(a, b)` (no trait): the primitive's inherent
		// method comes before any trait's of that name.
		qPrimInherent := p.QTrait == nil && qSelf != nil && (qSelf.IsNumeric() || qSelf.Kind == TyChar) && isInherentPrimMethod(qSelf, last.Name)
		if !qPrimInherent {
			if fn, st, sub := fb.l.lookupTraitMethod(qSelf, traitName, last.Name); fn != nil {
				return callQSelf(fn, st, sub)
			}
			if fn, st, sub := fb.l.lookupMethod(qSelf, last.Name); fn != nil {
				return callQSelf(fn, st, sub)
			}
		}
		// `<Type>::f(args)` with no trait (macro-expanded `<$ty>::from_le_bytes(..)`) is `Type::f(args)`.
		if pt, ok := p.QSelf.(*syntax.PathType); ok && p.QTrait == nil && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) > 0 {
			segs := append(append([]syntax.PathSegment{}, pt.Path.Segments...), p.Segments...)
			return fb.lowerCall(&syntax.CallExpr{
				ExprBase: e.ExprBase,
				Fn:       &syntax.PathExpr{Path: &syntax.Path{Pos: p.Pos, Global: pt.Path.Global, Segments: segs}},
				Args:     e.Args,
			}, want)
		}
		if traitName == "" || traitName == "From" || traitName == "TryFrom" {
			if op, ok := fb.lowerBlanketConversion(qSelf, last.Name, e, want); ok {
				return op
			}
		}
		if last.Name == "default" && len(e.Args) == 0 && qSelf != nil && qSelf.Kind != TyUnit {
			return fb.lowerDefaultValue(qSelf, e.Pos)
		}
	}

	// Well-known std associated & free functions.
	// `u32::from(x)` / `char::try_from(x)` with user impls on the primitive:
	// the argument's type picks the impl (before std's own conversions).
	if len(p.Segments) == 2 && p.QSelf == nil && len(e.Args) == 1 && (p.Segments[1].Name == "from" || p.Segments[1].Name == "try_from") {
		if t := primTypeByName(p.Segments[0].Name); t != nil && (t.IsNumeric() || t.Kind == TyChar) && fb.hasUserMethod(t, p.Segments[1].Name) {
			if td, isTD := fb.l.cp.ResolveType(&syntax.Path{Segments: p.Segments[:1]}, fb.mod).(*interp.TypeDef); !isTD || td.Kind == interp.TDPrim {
				if op, ok := fb.lowerPrimConversion(t, p.Segments[1].Name, e, want); ok {
					return op
				}
			}
		}
	}
	// `SharedOption::default()` for `type SharedOption<T> = Arc<Mutex<Option<T>>>`
	// wanted as a known type: the default of that type. Only a generic alias
	// leaves arguments open; `sha2::Sha224::default()` boxed as `dyn DynDigest`
	// is the alias's own type.
	if n := len(p.Segments); n >= 2 && p.QSelf == nil && len(e.Args) == 0 && p.Segments[n-1].Name == "default" && p.Segments[n-1].Args == nil && p.Segments[n-2].Args == nil && want != nil && want.Kind != TyUnit && want.Kind != TyDynTrait {
		if ta, isAlias := fb.l.cp.ResolveType(&syntax.Path{Global: p.Global, Segments: p.Segments[:n-1]}, fb.mod).(*interp.TypeAlias); isAlias && len(ta.Generics) > 0 {
			return fb.lowerDefaultValue(want, e.Pos)
		}
	}
	if op, handled := fb.tryLowerStdCall(p, e.Args, want, e.Pos); handled {
		return op
	}

	// Associated function on user/prim type or trait: `Type::fn_name(args...)` or `Trait::fn_name(args...)`
	if len(p.Segments) >= 2 {
		last := p.Segments[len(p.Segments)-1]
		typePath := &syntax.Path{Segments: p.Segments[:len(p.Segments)-1]}
		// Check if `typePath` is a Trait (UFCS: `Trait::method(self, ...)` or `Trait::assoc_fn()`).
		if ent := fb.l.cp.ResolveType(typePath, fb.mod); ent != nil {
			if tr, isTr := ent.(*interp.TraitDef); isTr {
				isStdTr := tr.Mod != nil && tr.Mod.Crate == fb.l.cp.Std
				tf, hasTf := tr.Fns[last.Name]
				if isStdTr && tr.Name == "FromStr" && last.Name == "from_str" && len(e.Args) == 1 {
					// std implements FromStr natively: `FromStr::from_str(s)`
					// (also an eta-expanded `FromStr::from_str` value) is
					// `s.parse()` with the same expected result.
					return fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: e.ExprBase, Recv: e.Args[0], Method: "parse"}, want)
				}
				if isStdTr && typePath.Segments[len(typePath.Segments)-1].Args == nil {
					if be, ok := interp.CmpTraitCallAsBinary(tr.Name, last.Name, e.Args, e.Pos); ok {
						return fb.lowerExpr(be, want)
					}
				}
				if isStdTr && !hasTf && len(e.Args) >= 1 {
					// A std trait's provided method the prelude does not
					// declare (`Iterator::cmp(a, b)`): the method call form.
					return fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: e.ExprBase, Recv: e.Args[0], Method: last.Name, Turbo: last.Args, Args: e.Args[1:]}, want)
				}
				if hasTf && tf.Item != nil && tf.Item.Sig.SelfParam != nil && len(e.Args) >= 1 {
					selfOp := fb.lowerExpr(e.Args[0], nil)
					// `Bar::<bool>::bar(&s2)`: the trait's arguments pick the impl.
					if tys := fb.traitTypeArgs(typePath.Segments[len(typePath.Segments)-1].Args); tys != nil {
						if fn, st, sub := fb.l.lookupTraitMethodWithTraitArgs(selfOp.Type(), tr.Name, last.Name, tys); fn != nil {
							sub = fb.collectTurboArgs(fn, last.Args, sub)
							return fb.emitUserCall(fn, st, sub, &selfOp, e.Args[1:], want, e.Pos)
						}
					}
					// Self is the argument's type, not an autoderef of it
					// (`ToTokens::to_tokens(&ret_type, ..)` with ret_type:
					// &Box<Type> calls the `&T` impl). Fall back to autoderef
					// for impls MIR does not model.
					if sp, at := tf.Item.Sig.SelfParam, selfOp.Type(); sp.Type == nil && at != nil {
						exact := at
						if sp.Ref {
							exact = nil
							if at.Kind == TyRef && at.Mut == sp.Mut || at.Kind == TyRef && !sp.Mut {
								exact = at.Elem
							}
						}
						if exact != nil {
							if fn, st, sub := fb.l.lookupTraitMethodExact(exact, tr.Name, last.Name); fn != nil {
								sub = fb.collectTurboArgs(fn, last.Args, sub)
								return fb.emitUserCall(fn, st, sub, &selfOp, e.Args[1:], want, e.Pos)
							}
						}
					}
					if fn, st, sub := fb.l.lookupTraitMethod(selfOp.Type(), tr.Name, last.Name); fn != nil {
						sub = fb.collectTurboArgs(fn, last.Args, sub)
						return fb.emitUserCall(fn, st, sub, &selfOp, e.Args[1:], want, e.Pos)
					}
					if isStdTr {
						// Builtin receivers implement std traits natively: call
						// the method on the evaluated receiver.
						name := "__ufcs_self_" + strconv.Itoa(len(fb.fn.Locals))
						tmp := fb.newTemp(selfOp.Type())
						fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: selfOp, Type: selfOp.Type()})
						fb.pushScope()
						fb.bindName(name, tmp.Local)
						recv := &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Path: &syntax.Path{Pos: e.Pos, Segments: []syntax.PathSegment{{Name: name, Pos: e.Pos}}}}
						res := fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: e.ExprBase, Recv: recv, Method: last.Name, Turbo: last.Args, Args: e.Args[1:]}, want)
						fb.popScope()
						return res
					}
					fb.fail(e.Pos, "no impl of `%s::%s` for type %s in MIR (in %s)", tr.Name, last.Name, selfOp.Type(), fb.fn.Name)
					return fb.unitOp()
				} else {
					var candTys []*Type
					addCand := func(ct *Type) {
						if ct == nil {
							return
						}
						candTys = append(candTys, ct)
						if ct.Kind == TyResult {
							if ct.Ok != nil {
								candTys = append(candTys, ct.Ok)
							}
							if ct.Err != nil {
								candTys = append(candTys, ct.Err)
							}
						} else if ct.Kind == TyOption && ct.Elem != nil {
							candTys = append(candTys, ct.Elem)
						}
					}
					addCand(want)
					if fb.fn != nil {
						addCand(fb.fn.RetType)
					}
					var preOps []Operand
					var argTys []*Type
					lowered := false
					lowerArgs := func() {
						if lowered {
							return
						}
						lowered = true
						for _, ae := range e.Args {
							op := fb.lowerExpr(ae, nil)
							preOps = append(preOps, op)
							argTys = append(argTys, op.Type())
						}
					}
					// `Ule::slice_as_bytes(&[x])` (`fn slice_as_bytes(s: &[Self])`):
					// Self shows in the arguments.
					selfFromArgs := false
					if hasTf && tf.Item != nil {
						for i, p := range tf.Item.Sig.Params {
							if i < len(e.Args) && astMentionsSelf(p.Type) {
								lowerArgs()
								if st := selfFromParamPattern(p.Type, argTys[i]); st != nil {
									candTys = append([]*Type{st}, candTys...)
									selfFromArgs = true
								}
							}
						}
					}
					if len(candTys) > 0 {
						lowerArgs()
						// `return Err(ParserError::incomplete(input, ..))` (winnow):
						// a constructor returning Self wanted as a user type is
						// that type's impl, even when an argument only
						// coerces (`&mut I` for `&I`).
						if want != nil && !selfFromArgs && (want.Kind == TyStruct || want.Kind == TyEnum) && hasTf && tf.Item != nil && isPlainSelfType(tf.Item.Sig.Ret) {
							shared := make([]*Type, len(argTys))
							for i, at := range argTys {
								shared[i] = at
								if at != nil && at.Kind == TyRef && at.Mut {
									shared[i] = &Type{Kind: TyRef, Elem: at.Elem}
								}
							}
							if fn, st, sub := fb.l.lookupTraitMethod(want, tr.Name, last.Name); fn != nil && fn.Item != nil {
								// The impl's parameters Self does not fix
								// (ParserError's I): from the arguments.
								{
									var params []string
									if fn.Impl != nil {
										params = fn.Impl.Params
									} else {
										params = tr.Params
									}
									open := map[string]bool{}
									for _, pn := range params {
										if sub == nil || sub[pn] == nil {
											open[pn] = true
										}
									}
									if len(open) > 0 {
										if sub == nil {
											sub = map[string]*Type{}
										}
										for i, pm := range fn.Item.Sig.Params {
											if i < len(shared) && shared[i] != nil {
												fb.inferTypeParamFromAST(pm.Type, shared[i], open, sub)
											}
										}
									}
								}
								sub = fb.collectTurboArgs(fn, last.Args, sub)
								return fb.emitUserCallOps(fn, st, sub, nil, preOps, want, e.Pos)
							}
						}
						for _, ct := range candTys {
							if fn, st, sub := fb.l.lookupTraitMethodMatching(ct, tr.Name, last.Name, argTys, want); fn != nil {
								sub = fb.collectTurboArgs(fn, last.Args, sub)
								return fb.emitUserCallOps(fn, st, sub, nil, preOps, want, e.Pos)
							}
						}
						// Self from an argument the parameter's type is not
						// literally (`&latch` for `this: *const Self`).
						if selfFromArgs {
							if fn, st, sub := fb.l.lookupTraitMethod(candTys[0], tr.Name, last.Name); fn != nil {
								sub = fb.collectTurboArgs(fn, last.Args, sub)
								return fb.emitUserCallOps(fn, st, sub, nil, preOps, want, e.Pos)
							}
						}
					}
					if selfFromArgs || (lowered && len(candTys) == 0) {
						// The arguments are evaluated: no other path may lower them again.
						fb.fail(e.Pos, "no impl of `%s::%s` for the argument types in MIR (in %s)", tr.Name, last.Name, fb.fn.Name)
						return fb.unitOp()
					}
					// `Default::default()` for a type whose Default is derived
					// (or builtin): the expected type's default value.
					if tr.Name == "Default" && last.Name == "default" && len(e.Args) == 0 && want != nil && want.Kind != TyUnit {
						return fb.lowerDefaultValue(want, e.Pos)
					}
				}
			}
		}
		// An alias used without arguments (`type Bucket<T> = inner::Bucket<T, ()>;
		// Bucket::key_ref`) names its target with the alias's own parameters
		// left to inference: `inner::Bucket::<_, ()>::key_ref`.
		if ta, ok := fb.l.cp.ResolveType(typePath, fb.mod).(*interp.TypeAlias); ok && len(ta.Generics) > 0 && typePath.Segments[len(typePath.Segments)-1].Args == nil {
			if tp := aliasTargetInferPath(ta); tp != nil {
				if _, isTD := fb.l.cp.ResolveType(tp, ta.Mod).(*interp.TypeDef); isTD {
					savedMod := fb.mod
					fb.mod = ta.Mod
					np := &syntax.Path{Pos: p.Pos, Global: tp.Global, Segments: append(append([]syntax.PathSegment{}, tp.Segments...), last)}
					res := fb.lowerCall(&syntax.CallExpr{ExprBase: e.ExprBase, Fn: &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Path: np}, Args: e.Args}, want)
					fb.mod = savedMod
					return res
				}
			}
		}
		// If the type is a generic struct/enum without explicit type args (e.g. `Pair::new(10i32, 32i32)`
		// or `AArch64Mem::new()` with const generic from `want`), infer its generic args before instantiating!
		// Explicit arguments with `_` holes (`Bucket::<_, ()>::f`) pin the rest.
		var t *Type
		if ent := fb.l.cp.ResolveType(typePath, fb.mod); ent != nil {
			tyArgsAST := typePath.Segments[len(typePath.Segments)-1].Args
			if td, ok := ent.(*interp.TypeDef); ok && len(td.Generics) > 0 && (tyArgsAST == nil || genericArgsHaveInfer(tyArgsAST)) {
				// `Elem::default()` wanted as Elem<RowId> (strsim
				// `vec![GrowingHashmapMapElemChar::default(); 8]`): the
				// wanted instance supplies the generic arguments.
				if last.Name == "default" && len(e.Args) == 0 && tyArgsAST == nil && want != nil && (want.Kind == TyStruct || want.Kind == TyEnum) && (fb.l.structDefs[want.Name] == td || fb.l.enumDefs[want.Name] == td) {
					return fb.lowerDefaultValue(want, e.Pos)
				}
				chosenIm, preLowered := fb.pickImplByArg(td, last.Name, e.Args)
				for _, im := range td.Impls {
					if chosenIm != nil && im != chosenIm {
						continue
					}
					if fn, ok2 := im.Fns[last.Name]; ok2 && fn.Item != nil {
						inferred := map[string]*Type{}
						if tyArgsAST != nil {
							gi := 0
							for _, a := range tyArgsAST.Args {
								if a.Lifetime != "" || a.AssocName != "" {
									continue
								}
								if gi < len(td.Generics) && a.Type != nil {
									if _, isInfer := a.Type.(*syntax.InferType); !isInfer {
										inferred[td.Generics[gi]] = fb.l.resolveType(a.Type, fb.mod, fb.selfTy, fb.tyArgs)
									}
								}
								gi++
							}
						}
						var inferredConsts map[string]int64
						gset := map[string]bool{}
						for _, gp := range td.Generics {
							gset[gp] = true
						}
						for _, gp := range fn.Item.Sig.Generics.Params {
							if gp.Kind == syntax.TypeParam {
								gset[gp.Name] = true
							}
						}
						// The impl's own params (`impl<A, T> From<&[A]> for VZV<T>`): A is
						// bound only through the arguments.
						if im.Item != nil {
							for _, gp := range im.Item.Generics.Params {
								if gp.Kind == syntax.TypeParam {
									gset[gp.Name] = true
								}
							}
						}
						if want == nil {
							// `Foo::new().0 == [0; 4]`: no expected type, but the
							// checker fixed the instance (const args included) from
							// later uses; only an instance of this same type.
							if it := fb.l.inferredExpr(fb.def, e, fb.tyArgs); it != nil && it.Kind == TyStruct && fb.l.structDefs[it.Name] == td {
								want = it
							}
						}
						if want != nil {
							if want.Kind == TyStruct && fb.l.structDefs[want.Name] == td {
								if ws := fb.l.structSubs[want.Name]; ws != nil {
									for _, gp := range td.Generics {
										if ws[gp] != nil {
											inferred[gp] = ws[gp]
										}
									}
								}
								if wcs := fb.l.structConstSubs[want.Name]; len(wcs) > 0 {
									inferredConsts = map[string]int64{}
									for k, v := range wcs {
										inferredConsts[k] = v
									}
								}
							} else if want.Kind == TyEnum && fb.l.enumDefs[want.Name] == td {
								if ws := fb.l.enumSubs[want.Name]; ws != nil {
									for _, gp := range td.Generics {
										if ws[gp] != nil {
											inferred[gp] = ws[gp]
										}
									}
								}
							} else if fn.Item.Sig.Ret != nil {
								fb.inferTypeParamFromAST(fn.Item.Sig.Ret, want, gset, inferred)
								// `fn f(..) -> Result<Self, E>` / `Option<Self>` unwrapped into
								// a wanted instance of the type: Self's arguments are its.
								if sw := selfFromWrappedWant(fn.Item.Sig.Ret, want); sw != nil {
									var ws map[string]*Type
									if sw.Kind == TyStruct && fb.l.structDefs[sw.Name] == td {
										ws = fb.l.structSubs[sw.Name]
										if wcs := fb.l.structConstSubs[sw.Name]; len(wcs) > 0 && inferredConsts == nil {
											inferredConsts = map[string]int64{}
											for k, v := range wcs {
												inferredConsts[k] = v
											}
										}
									} else if sw.Kind == TyEnum && fb.l.enumDefs[sw.Name] == td {
										ws = fb.l.enumSubs[sw.Name]
									}
									for _, gp := range td.Generics {
										if inferred[gp] == nil && ws[gp] != nil {
											inferred[gp] = ws[gp]
										}
									}
								}
							}
							// The impl may name the type's parameters differently
							// (`struct GenericArray<T, U>` / `impl<T, N> GenericArray<T, N>`):
							// bind its names by matching its self type against the instance.
							if im.SelfAST != nil {
								inst := want
								if sw := selfFromWrappedWant(fn.Item.Sig.Ret, want); sw != nil {
									inst = sw
								}
								if inst.Kind == TyStruct && fb.l.structDefs[inst.Name] == td || inst.Kind == TyEnum && fb.l.enumDefs[inst.Name] == td {
									fb.inferTypeParamFromAST(im.SelfAST, inst, gset, inferred)
								}
							}
						}
						// `Foo::<_>::make_arr()` with `fn make_arr() -> [u8; N]`
						// wanted as `[u8; 4]` (or, unannotated, typed by the
						// checker from a later slice pattern): the impl's const
						// params come from the return type, not their defaults.
						if fn.Item.Sig.Ret != nil && im.Item != nil && inferredConsts == nil {
							cset := map[string]bool{}
							for _, gp := range im.Item.Generics.Params {
								if gp.Kind == syntax.ConstParam {
									cset[gp.Name] = true
								}
							}
							cw := want
							if cw == nil {
								cw = fb.l.inferredExpr(fb.def, e, fb.tyArgs)
							}
							if cw == nil && fb.slicePatInit == syntax.Expr(e) {
								// `let [a, b, c] = Foo::<_>::make_arr();`
								cw = &Type{Kind: TyArray, Len: fb.slicePatLen}
							}
							if len(cset) > 0 && cw != nil {
								out := map[string]int64{}
								inferConstParamsFromAST(fn.Item.Sig.Ret, cw, cset, out)
								if len(out) > 0 {
									inferredConsts = out
								}
							}
						}
						var preArgs []Operand
						paramOffset := 0
						if fn.Item.Sig.SelfParam != nil && len(e.Args) > 0 {
							paramOffset = 1
						}
						params := fn.Item.Sig.Params
						// Args whose type shows syntactically (`Enum::Variant`, literals
						// with suffixes) pin params before any arg is lowered, so the
						// others get a typed hint (icu's `CodePointTrie::from_parts(..,
						// ZeroVec::from_bytes_unchecked(..), .., T::Variant, ..)`).
						for i, ae := range e.Args {
							if pi := i - paramOffset; pi >= 0 && pi < len(params) {
								if st := fb.syntacticExprType(ae); st != nil {
									fb.inferTypeParamFromAST(params[pi].Type, st, gset, inferred)
								}
							}
						}
						for i, ae := range e.Args {
							var hint *Type
							if pi := i - paramOffset; pi >= 0 && pi < len(params) && !astMentionsSelf(params[pi].Type) && !mentionsUnboundParam(params[pi].Type, gset, inferred) {
								hint = fb.l.resolveType(params[pi].Type, fn.Mod, nil, inferred)
							} else if pi >= 0 && pi < len(params) {
								// `f: F` with `F: FnOnce(&<C as Deref>::Target) -> ..`
								// (yoke's attach_to_cart): the closure's params come
								// from the bound once the other arguments fix C.
								if pt, ok := params[pi].Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && gset[pt.Path.Segments[0].Name] && inferred[pt.Path.Segments[0].Name] == nil {
									hint = fb.fnBoundHint(fn, pt.Path.Segments[0].Name, gset, inferred, nil)
									if hint == nil {
										// `StripStream::new(Vec::new())` with `S: Write`.
										hint = fb.traitArgBoundHint(fn, pt.Path.Segments[0].Name, gset, inferred, nil, ae)
									}
								}
							}
							op, pre := preLowered[i]
							if !pre {
								op = fb.lowerExpr(ae, hint)
							}
							preArgs = append(preArgs, op)
							if paramOffset == 1 && i == 0 {
								selfOpTy := op.Type()
								for selfOpTy != nil && (selfOpTy.Kind == TyRef || selfOpTy.Kind == TyBox || selfOpTy.Kind == TyRc) {
									selfOpTy = selfOpTy.Elem
								}
								if im.SelfAST != nil && selfOpTy != nil {
									fb.inferTypeParamFromAST(im.SelfAST, selfOpTy, gset, inferred)
								}
							} else if i-paramOffset < len(fn.Item.Sig.Params) {
								fb.inferTypeParamFromAST(fn.Item.Sig.Params[i-paramOffset].Type, op.Type(), gset, inferred)
							}
						}
						// `B::new([M(1), M(2)])` with `fn new(data: [T; N])` in
						// `impl<const N: usize, T> B<N, T>`: the arguments pin the
						// impl's const params, which name the type's through its self type.
						if im.Item != nil && im.SelfAST != nil {
							if implConsts := implConstsFromArgs(&im.Item.Generics, params, preArgs, paramOffset); len(implConsts) > 0 {
								for k, v := range implConstsToTypeDef(im.SelfAST, td, implConsts) {
									if inferredConsts == nil {
										inferredConsts = map[string]int64{}
									}
									if _, set := inferredConsts[k]; !set {
										inferredConsts[k] = v
									}
								}
							}
						}
						// Back-infer remaining generic params from default type params (e.g., `struct Lazy<T, F = fn() -> T>`)!
						if si, okS := td.Item.(*syntax.StructItem); okS && si != nil {
							for _, gp := range si.Generics.Params {
								if gp.Default != nil {
									if bound := inferred[gp.Name]; bound != nil {
										fb.inferTypeParamFromAST(gp.Default, bound, gset, inferred)
									}
								}
							}
						}
						// `J: IntoIterator<IntoIter = I>` (serde's SeqDeserializer::new)
						// and `I: Iterator<Item = T>`: bound params pin the bound ones.
						var implGenerics *syntax.Generics
						if im.Item != nil {
							implGenerics = &im.Item.Generics
						}
						for _, gs := range []*syntax.Generics{&fn.Item.Sig.Generics, implGenerics} {
							fb.inferFromAssocBindings(gs, gset, inferred)
						}
						// `StackJob::new(call_b(f), latch)` in `impl<L, F, R> StackJob<L, F, R>
						// where F: FnOnce(bool) -> R` (rayon-core): R is the closure's result.
						if implGenerics != nil {
							unbound := map[string]bool{}
							for gp := range gset {
								if inferred[gp] == nil {
									unbound[gp] = true
								}
							}
							if len(unbound) > 0 {
								fb.inferFromBounds(im.Mod, *implGenerics, unbound, inferred, 0)
							}
						}
						// `Type::new(..)` inside an impl of the same generic Type
						// (serde's `ContentDeserializer::new(v)` in its own impl):
						// params the arguments leave open are Self's, as rustc infers
						// from the surrounding signature.
						if fb.selfTy != nil {
							var selfSubs map[string]*Type
							if fb.selfTy.Kind == TyStruct && fb.l.structDefs[fb.selfTy.Name] == td {
								selfSubs = fb.l.structSubs[fb.selfTy.Name]
							} else if fb.selfTy.Kind == TyEnum && fb.l.enumDefs[fb.selfTy.Name] == td {
								selfSubs = fb.l.enumSubs[fb.selfTy.Name]
							}
							for _, gp := range td.Generics {
								if inferred[gp] == nil && selfSubs[gp] != nil {
									inferred[gp] = selfSubs[gp]
								}
							}
							if selfSubs != nil && im.SelfAST != nil {
								fb.inferTypeParamFromAST(im.SelfAST, fb.selfTy, gset, inferred)
							}
						}
						// Still open (only later uses would pin it, e.g. serde's
						// `let mut seq = SeqDeserializer::new(v); ...; seq.end()?`
						// inside `fn visit_content_seq<V, E>`): the enclosing fn's
						// same-named type parameter, the usual source of that type.
						for _, gp := range td.Generics {
							if inferred[gp] == nil && fb.tyArgs[gp] != nil {
								inferred[gp] = fb.tyArgs[gp]
							}
						}
						var st *Type
						if len(inferredConsts) > 0 && want != nil && want.Kind == TyStruct && fb.l.structDefs[want.Name] == td {
							st = want
						} else if im.SelfAST != nil && len(inferredConsts) == 0 {
							// With const args inferred (`Tiny::make(..)` wanted as
							// `Result<Tiny<3>, _>`), resolving the impl's self type
							// would drop them: instantiate the definition below instead.
							st = fb.l.resolveType(im.SelfAST, im.Mod, nil, inferred)
						}
						if st == nil || (st.Kind != TyStruct && st.Kind != TyEnum) {
							var gargs []*Type
							for _, gp := range td.Generics {
								// Const params take no type-argument slot.
								if _, isConst := inferredConsts[gp]; !isConst {
									gargs = append(gargs, inferred[gp])
								}
							}
							st = fb.l.instantiateTypeDefWithConsts(td, gargs, inferredConsts)
						}
						mangled, err := fb.l.enqueueFnWithConsts(fn, st, inferred, inferredConsts)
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
		isModPath := false
		if t == nil {
			if _, isMod := fb.l.cp.ResolveType(typePath, fb.mod).(*interp.Module); isMod {
				isModPath = true
			} else {
				t = fb.l.resolvePathType(typePath, fb.mod, fb.selfTy, fb.tyArgs)
			}
		}
		if !isModPath && t != nil {
			if t.Kind == TyEnum && len(p.Segments) == 2 && p.Segments[0].Name == "Self" {
				if td := fb.l.enumDefs[t.Name]; td != nil {
					if vi, okV := td.VariantIdx[last.Name]; okV {
						en := fb.l.enumMap[t.Name]
						ev := en.Variants[vi]
						elems := make([]Operand, len(e.Args))
						for i, a := range e.Args {
							var fw *Type
							if i < len(ev.Fields) {
								fw = ev.Fields[i].Type
							}
							arg := fb.lowerExpr(a, fw)
							if fb.termSet(fb.cur) || (arg.Type() != nil && arg.Type().Kind == TyNever) {
								return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
							}
							elems[i] = fb.coerce(arg, fw)
						}
						if fb.termSet(fb.cur) {
							return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
						}
						tmp := fb.newTemp(t)
						fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: t.Name, VariantIdx: vi, Elems: elems, Type: t})
						return Operand{Kind: OpCopy, Place: tmp}
					}
				}
			}
			if t.IsNumeric() && last.Name == "from" && len(e.Args) == 1 {
				v := fb.lowerExpr(e.Args[0], t)
				if TypeEq(v.Type(), t) {
					return v
				}
				tmp := fb.newTemp(t)
				fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: v, CastTy: t, Type: t})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			if len(e.Args) > 0 && fb.l.hasMultipleTraitImpls(t, last.Name) {
				var preOps []Operand
				var argTys []*Type
				for _, ae := range e.Args {
					op := fb.lowerExpr(ae, nil)
					preOps = append(preOps, op)
					argTys = append(argTys, op.Type())
				}
				if fn, st, sub := fb.l.lookupTraitMethodMatching(t, "", last.Name, argTys, want); fn != nil {
					sub = fb.collectTurboArgs(fn, last.Args, sub)
					return fb.emitUserCallOps(fn, st, sub, nil, preOps, want, e.Pos)
				}
			}
			if len(typePath.Segments) == 1 && fb.tyArgs != nil && fb.tyArgs[typePath.Segments[0].Name] != nil {
				for _, b := range fb.typeParamBounds(typePath.Segments[0].Name) {
					if fn, st, sub := fb.l.lookupTraitMethodWithTraitArgs(t, b.traitName, last.Name, b.args); fn != nil {
						sub = fb.collectTurboArgs(fn, last.Args, sub)
						return fb.emitUserCall(fn, st, sub, nil, e.Args, want, e.Pos)
					}
				}
			}
			if seg := typePath.Segments[len(typePath.Segments)-1].Name; (seg == "Rc" || seg == "Arc" || seg == "Box") && last.Name == "from" && len(e.Args) == 1 {
				if t.Kind == TyStr {
					return fb.lowerOwnedStrFrom(e.Args[0])
				}
				if t.Kind == TySlice {
					return fb.lowerOwnedSliceFrom(e.Args[0], t.Elem)
				}
			}
			// `<u8>::checked_add(*self, *v)` inside num-traits' `impl
			// CheckedAdd for u8`: the primitive's inherent method, not the
			// trait's (inherent associated items come first). Only for a
			// written primitive: `I::Bound::min_value()` (regex-syntax's
			// `Bound` trait, I::Bound = u8) resolves through the bound.
			primInherent := (t.IsNumeric() || t.Kind == TyChar) && isInherentPrimMethod(t, last.Name) &&
				len(typePath.Segments) == 1 && primTypeByName(typePath.Segments[0].Name) != nil
			if fn, st, sub := fb.l.lookupMethodIn(t, last.Name, fb.mod); fn != nil && !primInherent && !fb.fromImplArgMismatch(fn, last.Name, e.Args) && !refImplViaStrPath(typePath, fn) {
				sub = fb.collectTurboArgs(fn, last.Args, sub)
				return fb.emitUserCall(fn, st, sub, nil, e.Args, want, e.Pos)
			}
			if op, ok := fb.lowerBlanketConversion(t, last.Name, e, want); ok {
				return op
			}
			if last.Name == "default" && len(e.Args) == 0 && t.Kind != TyUnit {
				return fb.lowerDefaultValue(t, e.Pos)
			}
			if last.Name == "new" && len(e.Args) == 0 {
				nt := t
				if want != nil && want.Kind == t.Kind {
					nt = want
				}
				switch nt.Kind {
				case TyVec:
					tmp := fb.newTemp(nt)
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: nt})
					return Operand{Kind: OpCopy, Place: tmp}
				case TyString:
					tmp := fb.newTemp(StringTy)
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
					return Operand{Kind: OpCopy, Place: tmp}
				case TyHashMap:
					tmp := fb.newTemp(nt)
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_new", Type: nt})
					return Operand{Kind: OpCopy, Place: tmp}
				case TyHashSet:
					tmp := fb.newTemp(nt)
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_new", Type: nt})
					return Operand{Kind: OpCopy, Place: tmp}
				}
			}
			if t.IsNumeric() {
				if last.Name == "from" && len(e.Args) == 1 {
					v := fb.lowerExpr(e.Args[0], nil)
					tmp := fb.newTemp(t)
					fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: v, CastTy: t, Type: t})
					return Operand{Kind: OpCopy, Place: tmp}
				}
				if last.Name == "try_from" && len(e.Args) == 1 {
					return fb.lowerIntTryConvert(fb.lowerExpr(e.Args[0], nil), t)
				}
				if len(e.Args) >= 1 {
					return fb.lowerMethodCall(&syntax.MethodCallExpr{
						ExprBase: syntax.ExprBase{Pos: e.Pos},
						Recv:     e.Args[0],
						Method:   last.Name,
						Args:     e.Args[1:],
					}, want)
				}
			}
			// Methods called as functions: `char::is_whitespace(c)`, `bool::then(b, f)`,
			// and `Vec::push(&mut v, x)` / `String::len(&s)` on builtin collections.
			firstIsRef := false
			if len(e.Args) > 0 {
				_, firstIsRef = unwrapParens(e.Args[0]).(*syntax.RefExpr)
			}
			builtinRecv := t.Kind == TyVec || t.Kind == TyString || t.Kind == TyStr || t.Kind == TySlice ||
				t.Kind == TyHashMap || t.Kind == TyHashSet || t.Kind == TyOption || t.Kind == TyResult
			if ((t.Kind == TyChar || t.Kind == TyBool) && len(e.Args) >= 1) || (builtinRecv && firstIsRef) {
				return fb.lowerMethodCall(&syntax.MethodCallExpr{
					ExprBase: syntax.ExprBase{Pos: e.Pos},
					Recv:     e.Args[0],
					Method:   last.Name,
					Args:     e.Args[1:],
				}, want)
			}
		}
		// Check `T::method(...)` where `T` is a generic type param in `fb.tyArgs`
		if len(p.Segments) == 2 {
			if subTy, ok := fb.tyArgs[p.Segments[0].Name]; ok && subTy != nil {
				if fn, st, sub := fb.l.lookupMethod(subTy, last.Name); fn != nil {
					sub = fb.collectTurboArgs(fn, last.Args, sub)
					return fb.emitUserCall(fn, st, sub, nil, e.Args, want, e.Pos)
				}
				if last.Name == "default" && len(e.Args) == 0 {
					return fb.lowerDefaultValue(subTy, e.Pos)
				}
			}
		}
	}

	// Resolve direct function, extern "C" fn, tuple struct, or tuple enum variant.
	ent := fb.l.cp.ResolveValue(p, fb.mod)
	if ent == nil {
		if tent := fb.l.cp.ResolveType(p, fb.mod); tent != nil {
			if td, ok := tent.(*interp.TypeDef); ok && td.Kind == interp.TDNative && td.Name == "Wrapping" {
				ent = td
			}
		}
	}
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
		consts := fb.collectTurboConsts(d, last.Args)
		// Infer generic type parameters from argument types if not specified via turbofish.
		if d.Item != nil && len(d.Item.Sig.Generics.Params) > 0 && len(sub) == 0 {
			sub = fb.inferCallGenerics(d, e.Args, want)
		}
		return fb.emitUserCallWithConsts(d, nil, sub, consts, nil, e.Args, want, e.Pos)

	case *interp.VariantDef:
		var gargs []*Type
		var preOps []Operand
		if len(d.Def.Generics) > 0 {
			inferred := map[string]*Type{}
			gset := map[string]bool{}
			for _, gp := range d.Def.Generics {
				gset[gp] = true
			}
			// `Left::<i32, u8>(1)` (an imported variant) / `Either::<i32, u8>::Left(1)`:
			// explicit arguments on the variant or the enum segment.
			var turbo *syntax.GenericArgs
			if n := len(p.Segments); n > 0 && p.Segments[n-1].Args != nil {
				turbo = p.Segments[n-1].Args
			} else if n > 1 && p.Segments[n-2].Args != nil {
				turbo = p.Segments[n-2].Args
			}
			if turbo != nil {
				gi := 0
				for _, a := range turbo.Args {
					if a.Type == nil || a.AssocName != "" || a.Lifetime != "" {
						continue
					}
					if gi < len(d.Def.Generics) && !containsInfer(a.Type) {
						inferred[d.Def.Generics[gi]] = fb.l.resolveType(a.Type, fb.mod, fb.selfTy, fb.tyArgs)
					}
					gi++
				}
			}
			if want != nil && want.Kind == TyEnum {
				if sub, ok2 := fb.l.enumSubs[want.Name]; ok2 && fb.l.enumDefs[want.Name] == d.Def {
					for _, gp := range d.Def.Generics {
						if sub[gp] != nil {
							inferred[gp] = sub[gp]
						}
					}
				}
			} else if want != nil && want.Kind == TyResult && d.Def.Name == "Result" && len(d.Def.Generics) >= 2 {
				if want.Ok != nil {
					inferred[d.Def.Generics[0]] = want.Ok
				}
				if want.Err != nil {
					inferred[d.Def.Generics[1]] = want.Err
				}
			} else if want != nil && want.Kind == TyOption && d.Def.Name == "Option" && len(d.Def.Generics) >= 1 {
				if want.Elem != nil {
					inferred[d.Def.Generics[0]] = want.Elem
				}
			}
			if len(inferred) < len(d.Def.Generics) {
				vdef := d.Def.Variants[d.Idx]
				preOps = make([]Operand, len(e.Args))
				for i, a := range e.Args {
					op := fb.lowerExpr(a, nil)
					preOps[i] = op
					if i < len(vdef.Fields) {
						fb.inferTypeParamFromAST(vdef.Fields[i].Type, op.Type(), gset, inferred)
					}
				}
			}
			for _, gp := range d.Def.Generics {
				gargs = append(gargs, inferred[gp])
			}
		}
		ety := fb.l.instantiateTypeDef(d.Def, gargs)
		if ety.Kind == TyOption && d.Name == "Some" && len(e.Args) == 1 {
			var v Operand
			if preOps != nil {
				v = fb.coerce(preOps[0], ety.Elem)
			} else {
				v = fb.coerce(fb.lowerExpr(e.Args[0], ety.Elem), ety.Elem)
			}
			tmp := fb.newTemp(ety)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{v}, Type: ety})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if ety.Kind == TyResult && (d.Name == "Ok" || d.Name == "Err") && len(e.Args) == 1 {
			fw := ety.Ok
			intr := "result_ok"
			if d.Name == "Err" {
				fw = ety.Err
				intr = "result_err"
			}
			var v Operand
			if preOps != nil {
				v = fb.coerce(preOps[0], fw)
			} else {
				v = fb.coerce(fb.lowerExpr(e.Args[0], fw), fw)
			}
			tmp := fb.newTemp(ety)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{v}, Type: ety})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		en := fb.l.enumMap[ety.Name]
		ev := en.Variants[d.Idx]
		elems := make([]Operand, len(e.Args))
		for i, a := range e.Args {
			var fw *Type
			if i < len(ev.Fields) {
				fw = ev.Fields[i].Type
			}
			if preOps != nil {
				elems[i] = fb.coerce(preOps[i], fw)
			} else {
				fb.refineIntPathArg(a, fw)
				arg := fb.lowerExpr(a, fw)
				if fb.termSet(fb.cur) || (arg.Type() != nil && arg.Type().Kind == TyNever) {
					return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
				}
				elems[i] = fb.coerce(arg, fw)
			}
		}
		if fb.termSet(fb.cur) {
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
		}
		tmp := fb.newTemp(ety)
		fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: ety.Name, VariantIdx: d.Idx, Elems: elems, Type: ety})
		return Operand{Kind: OpCopy, Place: tmp}

	case *interp.TypeDef:
		if d.Kind == interp.TDNative && d.Name == "Wrapping" && len(e.Args) == 1 {
			var innerWant *Type
			if want != nil && isWrappingType(want) {
				if sd := fb.l.structMap[want.Name]; sd != nil && len(sd.Fields) == 1 {
					innerWant = sd.Fields[0].Type
				}
			}
			v := fb.lowerExpr(e.Args[0], innerWant)
			if innerWant != nil {
				v = fb.coerce(v, innerWant)
			}
			wty := fb.l.ensureWrappingStruct(v.Type())
			tmp := fb.newTemp(wty)
			fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: wty.Name, Elems: []Operand{v}, Type: wty})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		// `Test([1, 2, 3])` wanted as Test<[i32]> (borrowed as one later): the
		// value itself is a Test<[i32; 3]>.
		if want != nil && want.Kind == TyStruct && fb.l.structDefs[want.Name] == d && fb.l.hasUnsizedTail(want) && len(e.Args) > 0 {
			if sized := fb.sizedTailFor(want, e.Args[len(e.Args)-1]); sized != nil {
				want = sized
			}
		}
		// Tuple struct constructor `Foo(a, b)` — infer generic args from args or want!
		var gargs []*Type
		var preOps []Operand
		// Const params (`struct R<const N: usize>([u8; N])`) come from want or
		// from the argument types.
		cset := map[string]bool{}
		if si, ok := d.Item.(*syntax.StructItem); ok && si != nil {
			for _, gp := range si.Generics.Params {
				if gp.Kind == syntax.ConstParam {
					cset[gp.Name] = true
				}
			}
		}
		consts := map[string]int64{}
		if len(cset) > 0 && want != nil && want.Kind == TyStruct && fb.l.structDefs[want.Name] == d {
			for k, v := range fb.l.structConstSubs[want.Name] {
				consts[k] = v
			}
		}
		if len(d.Generics) > 0 || len(consts) < len(cset) {
			inferred := map[string]*Type{}
			gset := map[string]bool{}
			for _, gp := range d.Generics {
				gset[gp] = true
			}
			if want != nil && want.Kind == TyStruct {
				if sub, ok2 := fb.l.structSubs[want.Name]; ok2 && fb.l.structDefs[want.Name] == d {
					for _, gp := range d.Generics {
						if sub[gp] != nil {
							inferred[gp] = sub[gp]
						}
					}
				}
			}
			// `Foo::<usize>(5)`: explicit type arguments.
			if ga := p.Segments[len(p.Segments)-1].Args; ga != nil {
				if si, ok := d.Item.(*syntax.StructItem); ok && si != nil {
					ai := 0
					for _, gp := range si.Generics.Params {
						if gp.Kind == syntax.LifetimeParam {
							continue
						}
						for ai < len(ga.Args) && ga.Args[ai].Lifetime != "" {
							ai++
						}
						if ai >= len(ga.Args) {
							break
						}
						a := ga.Args[ai]
						ai++
						if gp.Kind == syntax.TypeParam && a.Type != nil && !containsInfer(a.Type) && inferred[gp.Name] == nil {
							inferred[gp.Name] = fb.l.resolveType(a.Type, fb.mod, fb.selfTy, fb.tyArgs)
						}
					}
				}
			}
			if (len(inferred) < len(d.Fields) && len(inferred) < len(d.Generics)) || len(consts) < len(cset) {
				preOps = make([]Operand, len(e.Args))
				for i, a := range e.Args {
					var fHint *Type
					if i < len(d.Fields) && !mentionsUnboundParam(d.Fields[i].Type, gset, inferred) && !mentionsUnboundConst(d.Fields[i].Type, cset, consts) {
						fHint = fb.l.resolveType(d.Fields[i].Type, d.Mod, nil, inferred)
					}
					op := fb.lowerExpr(a, fHint)
					preOps[i] = op
					if i < len(d.Fields) {
						fb.inferTypeParamFromAST(d.Fields[i].Type, op.Type(), gset, inferred)
						inferConstParamsFromAST(d.Fields[i].Type, op.Type(), cset, consts)
					}
				}
			}
			for _, gp := range d.Generics {
				// Const params take no type-argument slot.
				if _, isConst := consts[gp]; !isConst {
					gargs = append(gargs, inferred[gp])
				}
			}
		}
		var sty *Type
		if len(consts) > 0 {
			sty = fb.l.instantiateTypeDefWithConsts(d, gargs, consts)
		} else {
			sty = fb.l.instantiateTypeDef(d, gargs)
		}
		st := fb.l.structMap[sty.Name]
		elems := make([]Operand, len(e.Args))
		for i, a := range e.Args {
			var fw *Type
			if st != nil && i < len(st.Fields) {
				fw = st.Fields[i].Type
			}
			if preOps != nil {
				elems[i] = fb.coerce(preOps[i], fw)
			} else {
				arg := fb.lowerExpr(a, fw)
				if fb.termSet(fb.cur) || (arg.Type() != nil && arg.Type().Kind == TyNever) {
					return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
				}
				elems[i] = fb.coerce(arg, fw)
			}
		}
		if fb.termSet(fb.cur) {
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}
		}
		tmp := fb.newTemp(sty)
		fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: sty.Name, Elems: elems, Type: sty})
		return Operand{Kind: OpCopy, Place: tmp}
	}

	// `String::len(s)` / `str::trim(s)` / `T::eq(a, b)` / `P::eq(..)` (derived)
	// / `<str as PartialEq>::eq(..)`: a method called through its type's path
	// (with no associated fn of that name found above) is the method call on
	// the first argument.
	if len(e.Args) >= 1 && (p.QSelf != nil && len(p.Segments) == 1 || p.QSelf == nil && len(p.Segments) >= 2) {
		isType := p.QSelf != nil
		if !isType {
			// The type may be module-qualified (`thread::JoinHandle::join`).
			tp := &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: p.Segments[:len(p.Segments)-1]}
			_, isDef := fb.l.cp.ResolveType(tp, fb.mod).(*interp.TypeDef)
			isType = isDef
			if len(p.Segments) == 2 {
				first := p.Segments[0].Name
				isType = isType || primTypeByName(first) != nil || first == "Self" && fb.selfTy != nil || fb.tyArgs[first] != nil
			}
		}
		if isType {
			last := p.Segments[len(p.Segments)-1]
			return fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: e.ExprBase, Recv: e.Args[0], Method: last.Name, Turbo: last.Args, Args: e.Args[1:]}, want)
		}
	}
	// `F(42)` with `static F: fn(isize) -> isize = f;` or a const holding a
	// closure / `&dyn Fn`: call the item's value.
	if _, ok := ent.(*interp.ConstDef); ok {
		callee := fb.lowerPathExpr(&syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Path: p}, nil)
		if fb.err != nil {
			return fb.unitOp()
		}
		return fb.lowerIndirectCall(callee, e.Args, want, e.Pos)
	}
	fb.fail(e.Pos, "unsupported call `%s` in MIR (in %s)", pathString(p), fb.fn.Name)
	return fb.unitOp()
}

func (fb *fnBuilder) inferTypeParamFromAST(pat syntax.Type, concrete *Type, gset map[string]bool, out map[string]*Type) {
	if pat == nil || concrete == nil {
		return
	}
	switch x := pat.(type) {
	case *syntax.ParenType:
		fb.inferTypeParamFromAST(x.Elem, concrete, gset, out)
	case *syntax.TupleType:
		if concrete.Kind == TyTuple && len(concrete.Elems) == len(x.Elems) {
			for i, el := range x.Elems {
				fb.inferTypeParamFromAST(el, concrete.Elems[i], gset, out)
			}
		}
	case *syntax.ArrayType:
		if concrete.Kind == TyArray {
			fb.inferTypeParamFromAST(x.Elem, concrete.Elem, gset, out)
		}
	case *syntax.PtrType:
		if concrete.Kind == TyPtr || concrete.Kind == TyRef {
			fb.inferTypeParamFromAST(x.Elem, concrete.Elem, gset, out)
		}
	case *syntax.FnPtrType:
		if concrete.Kind == TyFnPtr {
			for i, p := range x.Params {
				if i < len(concrete.Elems) {
					fb.inferTypeParamFromAST(p, concrete.Elems[i], gset, out)
				}
			}
			if x.Ret != nil && concrete.Ret != nil {
				fb.inferTypeParamFromAST(x.Ret, concrete.Ret, gset, out)
			}
		} else if concrete.Kind == TyStruct {
			if ci := fb.l.closureTypes[concrete.Name]; ci != nil {
				for i, p := range x.Params {
					if i < len(ci.Params) {
						fb.inferTypeParamFromAST(p, ci.Params[i], gset, out)
					}
				}
				if x.Ret != nil && ci.Ret != nil {
					fb.inferTypeParamFromAST(x.Ret, ci.Ret, gset, out)
				}
			}
		}
	case *syntax.PathType:
		if len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == "Self" {
			var csub map[string]*Type
			if concrete.Kind == TyStruct {
				csub = fb.l.structSubs[concrete.Name]
			} else if concrete.Kind == TyEnum {
				csub = fb.l.enumSubs[concrete.Name]
			}
			for gp, ct := range csub {
				if gset[gp] && ct != nil {
					if _, exists := out[gp]; !exists {
						out[gp] = ct
					}
				}
			}
			return
		}
		if len(x.Path.Segments) == 1 && gset[x.Path.Segments[0].Name] {
			// A partial hint (`let (core, ret) = set_scheduler(..)` with
			// core's type unknown: a tuple with a nil element) does not bind
			// R; the arguments (the closure's return) do.
			if _, exists := out[x.Path.Segments[0].Name]; !exists && !tupleHasNilElem(concrete) {
				out[x.Path.Segments[0].Name] = concrete
			}
			return
		}
		if len(x.Path.Segments) == 2 && gset[x.Path.Segments[0].Name] {
			key := "__assoc_" + x.Path.Segments[0].Name
			if _, exists := out[key]; !exists {
				out[key] = concrete
			}
			return
		}
		last := x.Path.Segments[len(x.Path.Segments)-1]
		var argASTs []syntax.Type
		if last.Args != nil {
			for _, a := range last.Args.Args {
				if a.Type != nil {
					argASTs = append(argASTs, a.Type)
				}
			}
		}
		if last.Name == "Pin" && len(argASTs) == 1 && concrete.Kind != TyStruct && concrete.Kind != TyEnum {
			// MIR's Pin<P> is P itself (`fn block_on<F>(f: Pin<&mut F>)`
			// called with a `&mut Count`, tokio's CoreGuard).
			fb.inferTypeParamFromAST(argASTs[0], concrete, gset, out)
			return
		}
		if last.Name == "NonNull" && len(argASTs) == 1 {
			// NonNull<T> is a raw pointer; NonNull<[U]> the fat slice itself.
			switch concrete.Kind {
			case TyPtr:
				fb.inferTypeParamFromAST(argASTs[0], concrete.Elem, gset, out)
			case TySlice, TyStr:
				fb.inferTypeParamFromAST(argASTs[0], concrete, gset, out)
			}
			return
		}
		// MIR erases MaybeUninit<X> / ManuallyDrop<X> to X (flagged), so the
		// concrete type is X itself (crossbeam-epoch `Node { data:
		// MaybeUninit::new(t), .. }`).
		if (last.Name == "MaybeUninit" || last.Name == "ManuallyDrop") && len(argASTs) == 1 {
			fb.inferTypeParamFromAST(argASTs[0], concrete, gset, out)
			return
		}
		if len(argASTs) > 0 {
			switch concrete.Kind {
			case TyRc:
				if last.Name != "Rc" && last.Name != "Arc" {
					if concrete.Elem != nil {
						fb.inferTypeParamFromAST(x, concrete.Elem, gset, out)
					}
					return
				}
				if concrete.Elem != nil {
					fb.inferTypeParamFromAST(argASTs[0], concrete.Elem, gset, out)
				}
			case TyBox:
				if last.Name != "Box" {
					if concrete.Elem != nil {
						fb.inferTypeParamFromAST(x, concrete.Elem, gset, out)
					}
					return
				}
				if concrete.Elem != nil {
					fb.inferTypeParamFromAST(argASTs[0], concrete.Elem, gset, out)
				}
			case TyVec, TySlice, TyOption, TyRefCell, TyCell, TyUnsafeCell, TyMutex, TyRwLock, TyMutexGuard, TyRwGuard, TyHashSet, TyWeak:
				if concrete.Elem != nil {
					elem := concrete.Elem
					if (last.Name == "Iter" || last.Name == "IterMut") && elem.Kind == TyRef && elem.Elem != nil {
						if _, isRefAST := argASTs[0].(*syntax.RefType); !isRefAST {
							elem = elem.Elem
						}
					}
					fb.inferTypeParamFromAST(argASTs[0], elem, gset, out)
				}
			case TyResult:
				if len(argASTs) >= 1 && concrete.Ok != nil {
					fb.inferTypeParamFromAST(argASTs[0], concrete.Ok, gset, out)
				}
				if len(argASTs) >= 2 && concrete.Err != nil {
					fb.inferTypeParamFromAST(argASTs[1], concrete.Err, gset, out)
				}
			case TyHashMap:
				if len(argASTs) >= 1 && concrete.Key != nil {
					fb.inferTypeParamFromAST(argASTs[0], concrete.Key, gset, out)
				}
				if len(argASTs) >= 2 && concrete.Val != nil {
					fb.inferTypeParamFromAST(argASTs[1], concrete.Val, gset, out)
				}
			case TyStruct:
				if ent := fb.l.cp.ResolveType(x.Path, fb.mod); ent != nil {
					if ta, isTA := ent.(*interp.TypeAlias); isTA && ta.Item != nil && ta.Item.Type != nil {
						taGset := map[string]bool{}
						for _, gp := range ta.Generics {
							taGset[gp] = true
						}
						taOut := map[string]*Type{}
						savedMod := fb.mod
						fb.mod = ta.Mod
						fb.inferTypeParamFromAST(ta.Item.Type, concrete, taGset, taOut)
						fb.mod = savedMod
						for i, gp := range ta.Generics {
							if i < len(argASTs) && taOut[gp] != nil {
								fb.inferTypeParamFromAST(argASTs[i], taOut[gp], gset, out)
							}
						}
						return
					}
				}
				if td := fb.l.structDefs[concrete.Name]; td != nil {
					csub := fb.l.structSubs[concrete.Name]
					for i, gp := range td.Generics {
						if i < len(argASTs) && csub[gp] != nil {
							fb.inferTypeParamFromAST(argASTs[i], csub[gp], gset, out)
						}
					}
				}
			case TyEnum:
				if td := fb.l.enumDefs[concrete.Name]; td != nil {
					csub := fb.l.enumSubs[concrete.Name]
					for i, gp := range td.Generics {
						if i < len(argASTs) && csub[gp] != nil {
							fb.inferTypeParamFromAST(argASTs[i], csub[gp], gset, out)
						}
					}
				}
			case TyDynTrait:
				if (last.Name == "Box" || last.Name == "Rc" || last.Name == "Arc") && len(argASTs) > 0 {
					fb.inferTypeParamFromAST(argASTs[0], concrete, gset, out)
				}
			}
		}
	case *syntax.ImplTraitType:
		if fb.inferFnSugarBounds(x.Bounds, concrete, gset, out) {
			return
		}
		// The checker's type of a call returning `impl Parser<I, O, E>`
		// (winnow's `cut_err(p)`) is a `dyn Parser<..>` with the arguments.
		fb.inferFromDynTraitArgs(x.Bounds, concrete, gset, out)
	case *syntax.DynTraitType:
		if fb.inferFnSugarBounds(x.Bounds, concrete, gset, out) {
			return
		}
		fb.inferFromDynTraitArgs(x.Bounds, concrete, gset, out)
	case *syntax.RefType:
		if st, ok := x.Elem.(*syntax.SliceType); ok {
			if concrete.Kind == TySlice {
				fb.inferTypeParamFromAST(st.Elem, concrete.Elem, gset, out)
			} else if concrete.Kind == TyRef && concrete.Elem != nil && (concrete.Elem.Kind == TyVec || concrete.Elem.Kind == TySlice || concrete.Elem.Kind == TyArray) {
				fb.inferTypeParamFromAST(st.Elem, concrete.Elem.Elem, gset, out)
			}
			return
		}
		if concrete.Kind == TyRef {
			fb.inferTypeParamFromAST(x.Elem, concrete.Elem, gset, out)
		} else if concrete.Kind == TyDynTrait || concrete.Kind == TyStr || concrete.Kind == TySlice || concrete.Kind == TyFormatter {
			// These MIR types already are the reference (`&mut Formatter` is
			// FormatterTy), so `&mut W` binds W to the whole type.
			fb.inferTypeParamFromAST(x.Elem, concrete, gset, out)
		}
	case *syntax.SliceType:
		if concrete.Kind == TySlice || concrete.Kind == TyVec || concrete.Kind == TyArray {
			fb.inferTypeParamFromAST(x.Elem, concrete.Elem, gset, out)
		}
	}
}

// inferFnSugarBounds unifies `Fn(A, ..) -> R` (or FnMut / FnOnce) bounds of
// an `impl` / `dyn` type with a concrete callable type, a fn pointer or a
// `dyn Fn*` (`-> impl Fn(&(K, V)) -> bool` wanted as `&dyn Fn(&(String, u32))
// -> bool` binds K and V). False when concrete is not callable.
func (fb *fnBuilder) inferFnSugarBounds(bounds []syntax.Bound, concrete *Type, gset map[string]bool, out map[string]*Type) bool {
	var params []*Type
	var ret *Type
	// `&F` is callable as F (`opt_fold(&op)` with `op: impl Fn(T, T) -> T`).
	for concrete.Kind == TyRef && concrete.Elem != nil && concrete.Elem.Kind != TyDynTrait {
		concrete = concrete.Elem
	}
	switch concrete.Kind {
	case TyFnPtr:
		params, ret = concrete.Elems, concrete.Ret
	case TyDynTrait:
		def := fb.l.dynMap[concrete.Name]
		if def == nil || (def.Trait != "Fn" && def.Trait != "FnMut" && def.Trait != "FnOnce") || len(def.Methods) != 1 {
			return false
		}
		params, ret = def.Methods[0].Params, def.Methods[0].Ret
	case TyStruct:
		// A closure (`f: impl FnOnce(*mut T) -> R` given `|b| &mut *b`).
		ci := fb.l.closureTypes[concrete.Name]
		if ci == nil {
			return false
		}
		params, ret = ci.Params, ci.Ret
	default:
		return false
	}
	for _, b := range bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if (last.Name != "Fn" && last.Name != "FnMut" && last.Name != "FnOnce") || last.Args == nil || !last.Args.Paren {
			continue
		}
		for i, in := range last.Args.Inputs {
			if i < len(params) {
				fb.inferTypeParamFromAST(in, params[i], gset, out)
			}
		}
		if last.Args.Output != nil && ret != nil {
			fb.inferTypeParamFromAST(last.Args.Output, ret, gset, out)
		}
	}
	return true
}

// blanketTraitArgSub binds blanket impl im's parameters from the known
// arguments of the bound trait path (seg its last segment) written in mod:
// each argument resolved under sub is matched against im's trait path.
func (fb *fnBuilder) blanketTraitArgSub(trait *syntax.Path, seg syntax.PathSegment, im *interp.Impl, mod *interp.Module, unbound map[string]bool, sub map[string]*Type, selfTy *Type, imUnbound map[string]bool) map[string]*Type {
	isub := map[string]*Type{}
	if seg.Args == nil || seg.Args.Paren || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
		return isub
	}
	iga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
	if iga == nil || iga.Paren {
		return isub
	}
	var outer, inner []syntax.Type
	for _, a := range seg.Args.Args {
		if a.Type != nil && a.AssocName == "" && a.Lifetime == "" {
			outer = append(outer, a.Type)
		}
	}
	for _, a := range iga.Args {
		if a.Type != nil && a.AssocName == "" && a.Lifetime == "" {
			inner = append(inner, a.Type)
		}
	}
	if len(outer) != len(inner) {
		return isub
	}
	for i := range outer {
		if mentionsUnboundParam(outer[i], unbound, sub) {
			continue
		}
		if t := fb.l.resolveType(outer[i], mod, selfTy, sub); t != nil {
			fb.inferTypeParamFromAST(inner[i], t, imUnbound, isub)
		}
	}
	return isub
}

func (fb *fnBuilder) fnBoundsToHint(bounds []syntax.Bound, mod *interp.Module, unbound map[string]bool, sub map[string]*Type, selfTy *Type) *Type {
	return fb.fnBoundsToHintDepth(bounds, mod, unbound, sub, selfTy, 0)
}

func (fb *fnBuilder) fnBoundsToHintDepth(bounds []syntax.Bound, mod *interp.Module, unbound map[string]bool, sub map[string]*Type, selfTy *Type, depth int) *Type {
	for _, b := range bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		seg := b.Trait.Segments[len(b.Trait.Segments)-1]
		if seg.Name != "Fn" && seg.Name != "FnMut" && seg.Name != "FnOnce" {
			// Also check blanket impls of trait `b.Trait` whose self type param has an Fn/FnMut/FnOnce bound
			// (e.g. `syn::parse::Peek` implemented for `F: FnOnce(TokenMarker) -> T`)!
			if depth < 2 {
				if ent := fb.l.cp.ResolveType(b.Trait, mod); ent != nil {
					if tr, ok := ent.(*interp.TraitDef); ok {
						for _, im := range tr.Impls {
							if im.Item == nil {
								continue
							}
							pt, isPT := im.SelfAST.(*syntax.PathType)
							if !isPT || len(pt.Path.Segments) != 1 {
								continue
							}
							selfParam := pt.Path.Segments[0].Name
							imUnbound := map[string]bool{}
							for _, gp := range im.Item.Generics.Params {
								if gp.Kind == syntax.TypeParam {
									imUnbound[gp.Name] = true
								}
							}
							if !imUnbound[selfParam] {
								continue
							}
							// The bound's known trait arguments fix the impl's
							// (`Set: ContainsToken<char>` against `impl<C, F:
							// Fn(C) -> bool> ContainsToken<C> for F`: C = char).
							isub := fb.blanketTraitArgSub(b.Trait, seg, im, mod, unbound, sub, selfTy, imUnbound)
							hint := func(bs []syntax.Bound) *Type {
								for _, fbd := range bs {
									if fbd.Trait == nil || len(fbd.Trait.Segments) == 0 {
										continue
									}
									fs := fbd.Trait.Segments[len(fbd.Trait.Segments)-1]
									if fs.Args != nil && fs.Args.Paren {
										for _, in := range fs.Args.Inputs {
											if mentionsUnboundParam(in, imUnbound, isub) {
												return nil
											}
										}
									}
								}
								return fb.fnBoundsToHintDepth(bs, im.Mod, imUnbound, isub, nil, depth+1)
							}
							for _, gp := range im.Item.Generics.Params {
								if gp.Kind == syntax.TypeParam && gp.Name == selfParam {
									if ft := hint(gp.Bounds); ft != nil {
										return ft
									}
								}
							}
							for _, wp := range im.Item.Generics.Where {
								if wpt, ok2 := wp.Type.(*syntax.PathType); ok2 && len(wpt.Path.Segments) == 1 && wpt.Path.Segments[0].Name == selfParam {
									if ft := hint(wp.Bounds); ft != nil {
										return ft
									}
								}
							}
						}
					}
				}
			}
			continue
		}
		if seg.Args != nil && seg.Args.Paren {
			ps := make([]*Type, len(seg.Args.Inputs))
			for i, pt := range seg.Args.Inputs {
				ps[i] = fb.l.resolveType(pt, mod, selfTy, sub)
			}
			var ret *Type
			if seg.Args.Output != nil {
				if !mentionsUnboundParam(seg.Args.Output, unbound, sub) {
					ret = fb.l.resolveType(seg.Args.Output, mod, selfTy, sub)
				} else if pt, ok := seg.Args.Output.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && unbound[pt.Path.Segments[0].Name] {
					// A bare unbound parameter, even one named like a std
					// type (winnow's `fold<Init, Op, Result>` with `Init:
					// FnMut() -> Result`): no hint.
				} else {
					partial := fb.l.resolveType(seg.Args.Output, mod, selfTy, sub)
					if partial != nil && partial.Kind == TyResult {
						// `F: FnMut(..) -> Result<(), E>` with E unbound: only
						// the bound side is a hint; the closure body (its `?`)
						// types the other.
						okTy, errTy := partial.Ok, partial.Err
						if pt, ok := seg.Args.Output.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
							if ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args; ga != nil && len(ga.Args) == 2 {
								if ga.Args[0].Type == nil || mentionsUnboundParam(ga.Args[0].Type, unbound, sub) {
									okTy = nil
								}
								if ga.Args[1].Type == nil || mentionsUnboundParam(ga.Args[1].Type, unbound, sub) {
									errTy = nil
								}
							} else if ga != nil && len(ga.Args) == 1 {
								// `syn::Result<(R, Cursor)>`: an alias fixing the error.
								if ga.Args[0].Type == nil || mentionsUnboundParam(ga.Args[0].Type, unbound, sub) {
									okTy = nil
								}
							} else {
								okTy = nil
							}
						} else {
							okTy = nil
						}
						if errTy != nil || okTy != nil {
							ret = &Type{Kind: TyResult, Ok: okTy, Err: errTy}
						}
					}
				}
			}
			return &Type{Kind: TyFnPtr, Elems: ps, Ret: ret}
		}
	}
	return nil
}

func (fb *fnBuilder) fnBoundHint(fn *interp.FnDef, paramName string, unbound map[string]bool, sub map[string]*Type, selfTy *Type) *Type {
	if fn == nil || fn.Item == nil {
		return nil
	}
	for _, gp := range fn.Item.Sig.Generics.Params {
		if gp.Kind == syntax.TypeParam && gp.Name == paramName {
			if ft := fb.fnBoundsToHint(gp.Bounds, fn.Mod, unbound, sub, selfTy); ft != nil {
				return ft
			}
		}
	}
	for _, wp := range fn.Item.Sig.Generics.Where {
		if pt, ok := wp.Type.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == paramName {
			if ft := fb.fnBoundsToHint(wp.Bounds, fn.Mod, unbound, sub, selfTy); ft != nil {
				return ft
			}
		}
	}
	return nil
}

// argTypeNoLower is the type of argument a without lowering it: a local
// (or a reference to one) has its place's type; otherwise the checker's
// type, unless that rests on an unresolved projection (unit).
func (fb *fnBuilder) argTypeNoLower(a syntax.Expr) *Type {
	e := unwrapParens(a)
	ref, mut := false, false
	if re, ok := e.(*syntax.RefExpr); ok && !re.Raw {
		ref, mut = true, re.Mut
		e = unwrapParens(re.X)
	}
	if pe, ok := e.(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
		if p, found := fb.lookupVarPlace(pe.Path.Segments[0].Name); found && p.Type != nil {
			if ref {
				return &Type{Kind: TyRef, Elem: p.Type, Mut: mut}
			}
			return p.Type
		}
	}
	t := fb.l.inferredExpr(fb.def, a, fb.tyArgs)
	if t == nil || fb.l.holdsPlaceholder(t, 0) || t.Kind == TyUnit || (t.Kind == TyRef && t.Elem != nil && t.Elem.Kind == TyUnit) {
		return nil
	}
	return t
}

// traitArgBoundHint types an argument whose parameter type is a bare type
// parameter bounded by a generic trait with known arguments: `range: R`
// with `R: SampleRange<T>` and T = u32 is one of the self types of the
// trait's impls for <u32> (`Range<u32>`, `RangeInclusive<u32>`); the
// argument expression picks among several (a range literal its kind).
func (fb *fnBuilder) traitArgBoundHint(fn *interp.FnDef, paramName string, unbound map[string]bool, sub map[string]*Type, selfTy *Type, arg syntax.Expr) *Type {
	if fn == nil || fn.Item == nil {
		return nil
	}
	var bounds []syntax.Bound
	collect := func(g syntax.Generics) {
		for _, gp := range g.Params {
			if gp.Kind == syntax.TypeParam && gp.Name == paramName {
				bounds = append(bounds, gp.Bounds...)
			}
		}
		for _, wp := range g.Where {
			if pt, ok := wp.Type.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == paramName {
				bounds = append(bounds, wp.Bounds...)
			}
		}
	}
	collect(fn.Item.Sig.Generics)
	if fn.Impl != nil && fn.Impl.Item != nil {
		// `impl<S> StripStream<S> where S: Write { fn new(raw: S) }`.
		collect(fn.Impl.Item.Generics)
	}
	for _, b := range bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		// `StripStream::new(Vec::new())` with `S: io::Write`: of the Vecs only
		// Vec<u8> is a writer (anstream). A user trait implemented for exactly
		// one Vec instance (`impl RawStream for Vec<u8>`) pins it the same way.
		if isUntypedEmptyVec(arg) {
			if tr, ok := fb.l.cp.ResolveType(b.Trait, fn.Mod).(*interp.TraitDef); ok {
				if tr.Mod != nil && tr.Mod.Crate == fb.l.cp.Std && tr.Name == "Write" {
					return &Type{Kind: TyVec, Elem: U8Ty}
				}
				if t := fb.uniqueVecImpl(tr); t != nil {
					return t
				}
			}
		}
		ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
		if ga == nil || len(ga.Args) == 0 {
			continue
		}
		// `Literal::exact(vec![])` with `B: Into<Vec<u8>>`: the untyped empty
		// Vec can only be Vec<u8> (through `impl<T> From<T> for T`).
		last := b.Trait.Segments[len(b.Trait.Segments)-1].Name
		if last == "Into" && len(ga.Args) == 1 && ga.Args[0].Type != nil && isUntypedEmptyVec(arg) && !mentionsUnboundParam(ga.Args[0].Type, unbound, sub) {
			if t := fb.l.resolveType(ga.Args[0].Type, fn.Mod, selfTy, sub); t != nil && t.Kind == TyVec {
				return t
			}
		}
		// `ClassUnicode::new(vec![])` with `I: IntoIterator<Item = X>`: the
		// untyped empty Vec is a Vec<X>.
		if last == "IntoIterator" && isUntypedEmptyVec(arg) {
			for _, a := range ga.Args {
				if a.AssocName == "Item" && a.Type != nil && !mentionsUnboundParam(a.Type, unbound, sub) {
					if t := fb.l.resolveType(a.Type, fn.Mod, selfTy, sub); t != nil {
						return &Type{Kind: TyVec, Elem: t}
					}
				}
			}
		}
		var targs []*Type
		for _, a := range ga.Args {
			if a.Type == nil || mentionsUnboundParam(a.Type, unbound, sub) {
				targs = nil
				break
			}
			t := fb.l.resolveType(a.Type, fn.Mod, selfTy, sub)
			if t == nil {
				targs = nil
				break
			}
			targs = append(targs, t)
		}
		if targs == nil {
			continue
		}
		tr, ok := fb.l.cp.ResolveType(b.Trait, fn.Mod).(*interp.TraitDef)
		if !ok {
			continue
		}
		var cands []*Type
		for _, im := range tr.Impls {
			if im.Item == nil || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
				continue
			}
			iga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
			if iga == nil || len(iga.Args) != len(targs) {
				continue
			}
			gset := map[string]bool{}
			for _, gp := range im.Item.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					gset[gp.Name] = true
				}
			}
			isub := map[string]*Type{}
			match := true
			for i, a := range iga.Args {
				if a.Type == nil {
					match = false
					break
				}
				fb.inferTypeParamFromAST(a.Type, targs[i], gset, isub)
				if mentionsUnboundParam(a.Type, gset, isub) || !TypeEq(fb.l.resolveType(a.Type, im.Mod, nil, isub), targs[i]) {
					match = false
					break
				}
			}
			if !match || im.SelfAST == nil {
				continue
			}
			// `impl<C: AsChar, F: Fn(C) -> bool> ContainsToken<C> for F`
			// given a fn path or closure (winnow's `take_while(1..,
			// AsChar::is_dec_digit)`): the bound's fn type, C now known.
			if pt, isPT := im.SelfAST.(*syntax.PathType); isPT && pt.Path != nil && len(pt.Path.Segments) == 1 && gset[pt.Path.Segments[0].Name] && isFnLikeArg(arg) {
				fname := pt.Path.Segments[0].Name
				var fbs []syntax.Bound
				for _, gp := range im.Item.Generics.Params {
					if gp.Name == fname {
						fbs = append(fbs, gp.Bounds...)
					}
				}
				for _, wp := range im.Item.Generics.Where {
					if wpt, ok := wp.Type.(*syntax.PathType); ok && wpt.Path != nil && len(wpt.Path.Segments) == 1 && wpt.Path.Segments[0].Name == fname {
						fbs = append(fbs, wp.Bounds...)
					}
				}
				if ft := fb.fnBoundsToHint(fbs, im.Mod, gset, isub, nil); ft != nil {
					cands = append(cands, ft)
				}
				continue
			}
			if mentionsUnboundParam(im.SelfAST, gset, isub) {
				continue
			}
			if st := fb.l.resolveType(im.SelfAST, im.Mod, nil, isub); st != nil {
				cands = append(cands, st)
			}
		}
		if len(cands) > 1 {
			if re, isRange := unwrapParens(arg).(*syntax.RangeExpr); isRange {
				var kept []*Type
				for _, c := range cands {
					if isRangeKind(c, re.Inclusive) {
						kept = append(kept, c)
					}
				}
				cands = kept
			}
		}
		if len(cands) == 1 {
			return cands[0]
		}
	}
	return nil
}

// isPlainSelfType reports whether t is written `Self`.
func isPlainSelfType(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	return ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" && pt.Path.Segments[0].Args == nil
}

// isFnLikeArg reports whether arg is a closure or a path (a fn item, maybe a
// trait method like `AsChar::is_dec_digit`): an argument a Fn-bounded
// blanket impl, not a nominal one, applies to.
func isFnLikeArg(arg syntax.Expr) bool {
	switch unwrapParens(arg).(type) {
	case *syntax.ClosureExpr, *syntax.PathExpr:
		return true
	}
	return false
}

// uniqueVecImpl is the Vec instance (`Vec<u8>`) of the only impl of the
// user trait tr written for a concrete Vec, or nil.
func (fb *fnBuilder) uniqueVecImpl(tr *interp.TraitDef) *Type {
	if tr.Mod != nil && tr.Mod.Crate == fb.l.cp.Std {
		return nil
	}
	var found *Type
	for _, im := range tr.Impls {
		if isBlanketImpl(im) || len(im.Params) > 0 {
			continue
		}
		pt, ok := im.SelfAST.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 || pt.Path.Segments[len(pt.Path.Segments)-1].Name != "Vec" {
			continue
		}
		t := fb.l.resolveType(im.SelfAST, im.Mod, nil, nil)
		if t == nil || t.Kind != TyVec {
			continue
		}
		if found != nil {
			return nil
		}
		found = t
	}
	return found
}

// isRangeKind reports whether t is a std half-open (or, when inclusive,
// closed) range type.
func isRangeKind(t *Type, inclusive bool) bool {
	switch t.Kind {
	case TyRange:
		return t.Inclusive == inclusive
	case TyStruct:
		if inclusive {
			return strings.Contains(t.Name, "RangeInclusive")
		}
		return strings.Contains(t.Name, "Range__") && !strings.Contains(t.Name, "RangeInclusive")
	}
	return false
}

func mentionsUnboundParam(t syntax.Type, gset map[string]bool, bound map[string]*Type) bool {
	if t == nil {
		return false
	}
	switch x := t.(type) {
	case *syntax.InferType:
		return true
	case *syntax.ParenType:
		return mentionsUnboundParam(x.Elem, gset, bound)
	case *syntax.RefType:
		return mentionsUnboundParam(x.Elem, gset, bound)
	case *syntax.PtrType:
		return mentionsUnboundParam(x.Elem, gset, bound)
	case *syntax.SliceType:
		return mentionsUnboundParam(x.Elem, gset, bound)
	case *syntax.ArrayType:
		return mentionsUnboundParam(x.Elem, gset, bound)
	case *syntax.TupleType:
		for _, el := range x.Elems {
			if mentionsUnboundParam(el, gset, bound) {
				return true
			}
		}
	case *syntax.FnPtrType:
		for _, p := range x.Params {
			if mentionsUnboundParam(p, gset, bound) {
				return true
			}
		}
		return mentionsUnboundParam(x.Ret, gset, bound)
	case *syntax.PathType:
		if x.Path == nil {
			return false
		}
		if mentionsUnboundParam(x.Path.QSelf, gset, bound) {
			return true
		}
		if len(x.Path.Segments) >= 1 && gset[x.Path.Segments[0].Name] {
			if bound == nil || bound[x.Path.Segments[0].Name] == nil {
				return true
			}
		}
		for _, seg := range x.Path.Segments {
			if seg.Args != nil {
				for _, a := range seg.Args.Args {
					if mentionsUnboundParam(a.Type, gset, bound) {
						return true
					}
				}
			}
		}
	}
	return false
}

// astMentionsSelf reports whether t names `Self` (or `_`), which a hint
// resolved without the callee's Self type cannot express.
func astMentionsSelf(t syntax.Type) bool {
	if _, isImpl := t.(*syntax.ImplTraitType); isImpl {
		return true
	}
	return mentionsUnboundParam(t, map[string]bool{"Self": true}, nil)
}

func (fb *fnBuilder) collectTurboConsts(fn *interp.FnDef, ga *syntax.GenericArgs) map[string]int64 {
	if fn.Item == nil || len(fn.Item.Sig.Generics.Params) == 0 || ga == nil {
		return nil
	}
	var out map[string]int64
	gi := 0
	for _, gp := range fn.Item.Sig.Generics.Params {
		if gp.Kind == syntax.LifetimeParam {
			continue
		}
		for gi < len(ga.Args) && ga.Args[gi].Lifetime != "" {
			gi++
		}
		if gi >= len(ga.Args) {
			break
		}
		arg := ga.Args[gi]
		gi++
		if gp.Kind == syntax.ConstParam {
			if arg.Const != nil {
				if lit, isLit := unwrapParens(arg.Const).(*syntax.LitExpr); isLit && lit.Kind == syntax.LitBool {
					if out == nil {
						out = map[string]int64{}
					}
					if lit.Bool {
						out[gp.Name] = 1
					} else {
						out[gp.Name] = 0
					}
				} else if n, ok := fb.l.cp.EvalConstInt(arg.Const, fb.mod); ok {
					if out == nil {
						out = map[string]int64{}
					}
					out[gp.Name] = n
				} else if n, ok := fb.l.evalConstInt(arg.Const, fb.mod, fb.selfTy, fb.tyArgs); ok {
					if out == nil {
						out = map[string]int64{}
					}
					out[gp.Name] = n
				}
			} else if pt, ok := arg.Type.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && fb.constArgs != nil {
				if cv, ok2 := fb.constArgs[pt.Path.Segments[0].Name]; ok2 {
					if out == nil {
						out = map[string]int64{}
					}
					out[gp.Name] = cv
				}
			}
		}
	}
	return out
}

// mentionsUnboundConst reports whether t uses a const param of cset that
// consts does not bind yet (`[u8; N]`, `R<N>`).
func mentionsUnboundConst(t syntax.Type, cset map[string]bool, consts map[string]int64) bool {
	if len(cset) == 0 || t == nil {
		return false
	}
	unbound := func(e syntax.Expr) bool {
		if pe, ok := unwrapParens(e).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
			n := pe.Path.Segments[0].Name
			_, bound := consts[n]
			return cset[n] && !bound
		}
		return false
	}
	switch x := t.(type) {
	case *syntax.ParenType:
		return mentionsUnboundConst(x.Elem, cset, consts)
	case *syntax.RefType:
		return mentionsUnboundConst(x.Elem, cset, consts)
	case *syntax.PtrType:
		return mentionsUnboundConst(x.Elem, cset, consts)
	case *syntax.SliceType:
		return mentionsUnboundConst(x.Elem, cset, consts)
	case *syntax.ArrayType:
		return unbound(x.Len) || mentionsUnboundConst(x.Elem, cset, consts)
	case *syntax.TupleType:
		for _, el := range x.Elems {
			if mentionsUnboundConst(el, cset, consts) {
				return true
			}
		}
	case *syntax.PathType:
		if x.Path == nil {
			return false
		}
		for _, seg := range x.Path.Segments {
			if seg.Args == nil {
				continue
			}
			for _, a := range seg.Args.Args {
				if a.Const != nil && unbound(a.Const) {
					return true
				}
				if pt, ok := a.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
					n := pt.Path.Segments[0].Name
					if _, bound := consts[n]; cset[n] && !bound {
						return true
					}
				}
				if mentionsUnboundConst(a.Type, cset, consts) {
					return true
				}
			}
		}
	}
	return false
}

func inferConstParamsFromAST(pat syntax.Type, concrete *Type, cset map[string]bool, out map[string]int64) {
	if pat == nil || concrete == nil || len(cset) == 0 {
		return
	}
	switch x := pat.(type) {
	case *syntax.ParenType:
		inferConstParamsFromAST(x.Elem, concrete, cset, out)
	case *syntax.RefType:
		c := concrete
		for c != nil && (c.Kind == TyRef || c.Kind == TyBox || c.Kind == TyRc) {
			c = c.Elem
			inferConstParamsFromAST(x.Elem, c, cset, out)
		}
	case *syntax.ArrayType:
		if concrete.Kind == TyArray {
			if pe, ok := unwrapParens(x.Len).(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && cset[pe.Path.Segments[0].Name] {
				if _, exists := out[pe.Path.Segments[0].Name]; !exists {
					out[pe.Path.Segments[0].Name] = concrete.Len
				}
			}
			inferConstParamsFromAST(x.Elem, concrete.Elem, cset, out)
		}
	case *syntax.TupleType:
		if concrete.Kind == TyTuple && len(concrete.Elems) == len(x.Elems) {
			for i, el := range x.Elems {
				inferConstParamsFromAST(el, concrete.Elems[i], cset, out)
			}
		}
	case *syntax.PathType:
		if x.Path != nil && len(x.Path.Segments) > 0 {
			last := x.Path.Segments[len(x.Path.Segments)-1]
			if last.Args != nil {
				var typeArgs []syntax.Type
				for _, a := range last.Args.Args {
					if a.Type != nil {
						typeArgs = append(typeArgs, a.Type)
					}
				}
				switch last.Name {
				case "Result":
					if concrete.Kind == TyResult {
						if len(typeArgs) >= 1 && concrete.Ok != nil {
							inferConstParamsFromAST(typeArgs[0], concrete.Ok, cset, out)
						}
						if len(typeArgs) >= 2 && concrete.Err != nil {
							inferConstParamsFromAST(typeArgs[1], concrete.Err, cset, out)
						}
					}
				case "Option":
					if concrete.Kind == TyOption && len(typeArgs) >= 1 && concrete.Elem != nil {
						inferConstParamsFromAST(typeArgs[0], concrete.Elem, cset, out)
					}
				case "Vec", "Box", "Rc", "Arc", "Cell", "RefCell":
					if len(typeArgs) >= 1 && concrete.Elem != nil {
						inferConstParamsFromAST(typeArgs[0], concrete.Elem, cset, out)
					}
				}
			}
		}
	}
}

// collectTurboArgs binds fn's generic parameters from an explicit turbofish
// (`f::<u8, 3>()`, `x.method::<1u8>()`), in declaration order (lifetimes
// skipped). Type arguments go into the returned map; const arguments are
// stashed in fb.turboConsts[fn] for the call emission that follows.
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
		if gp.Kind == syntax.LifetimeParam {
			continue
		}
		for gi < len(ga.Args) && ga.Args[gi].Type == nil && ga.Args[gi].Const == nil {
			gi++
		}
		if gi >= len(ga.Args) {
			break
		}
		arg := ga.Args[gi]
		gi++
		if gp.Kind == syntax.ConstParam {
			if v, ok := fb.turboConstValue(arg); ok {
				if fb.turboConsts == nil {
					fb.turboConsts = map[*interp.FnDef]map[string]int64{}
				}
				if fb.turboConsts[fn] == nil {
					fb.turboConsts[fn] = map[string]int64{}
				}
				fb.turboConsts[fn][gp.Name] = v
			}
			continue
		}
		if arg.Type == nil || containsInfer(arg.Type) {
			// `tuple_windows::<(_, _)>()`: only the arity is written; the
			// elements come from a bound (see inferTupleTurbo).
			if tt, ok := arg.Type.(*syntax.TupleType); ok && len(tt.Elems) > 0 {
				allInfer := true
				for _, el := range tt.Elems {
					if _, isInf := el.(*syntax.InferType); !isInf {
						allInfer = false
					}
				}
				if allInfer {
					out["__tuple_arity_"+gp.Name] = &Type{Kind: TyTuple, Elems: make([]*Type, len(tt.Elems))}
				}
			}
			if arg.Type != nil {
				if fb.turboHoles == nil {
					fb.turboHoles = map[*interp.FnDef]map[string]syntax.Type{}
				}
				if fb.turboHoles[fn] == nil {
					fb.turboHoles[fn] = map[string]syntax.Type{}
				}
				fb.turboHoles[fn][gp.Name] = arg.Type
			}
			continue
		}
		var resolved *Type
		if pt, isPT := arg.Type.(*syntax.PathType); isPT && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.QSelf == nil {
			if td, isLocal := fb.localTypes[pt.Path.Segments[0].Name]; isLocal {
				resolved = fb.l.instantiateTypeDef(td, nil)
			}
		}
		if resolved == nil {
			resolved = fb.l.resolveType(arg.Type, fb.mod, fb.selfTy, fb.tyArgs)
		}
		out[gp.Name] = resolved
	}
	return out
}

// fillTurboHoles binds a parameter written with `_` holes in fn's turbofish
// (rayon's `.collect::<Vec<_>>()` with `C: FromParallelIterator<Self::Item>`)
// through the impl of the parameter's bound trait whose self type has the
// written head and whose trait arguments match the resolved bound's.
func (fb *fnBuilder) fillTurboHoles(fn *interp.FnDef, selfTy *Type, sub map[string]*Type) {
	holes := fb.turboHoles[fn]
	if len(holes) == 0 || fn.Item == nil {
		return
	}
	delete(fb.turboHoles, fn)
	for name, ast := range holes {
		if sub[name] != nil {
			continue
		}
		if t := fb.turboFromBound(fn, selfTy, name, ast, sub); t != nil {
			sub[name] = t
		}
	}
}

func (fb *fnBuilder) turboFromBound(fn *interp.FnDef, selfTy *Type, name string, ast syntax.Type, sub map[string]*Type) *Type {
	head := ""
	if pt, ok := ast.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
		head = pt.Path.Segments[len(pt.Path.Segments)-1].Name
	}
	if head == "" {
		return nil
	}
	var bounds []syntax.Bound
	g := &fn.Item.Sig.Generics
	for _, gp := range g.Params {
		if gp.Name == name {
			bounds = append(bounds, gp.Bounds...)
		}
	}
	for _, wp := range g.Where {
		if pt, ok := wp.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == name {
			bounds = append(bounds, wp.Bounds...)
		}
	}
	mod := fnTypeMod(fn)
	var found *Type
	for _, b := range bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		seg := b.Trait.Segments[len(b.Trait.Segments)-1]
		if seg.Args == nil || seg.Args.Paren {
			continue
		}
		var targs []*Type
		for _, a := range seg.Args.Args {
			if a.Type == nil || a.AssocName != "" {
				continue
			}
			t := fb.l.resolveType(a.Type, mod, selfTy, sub)
			if t == nil {
				targs = nil
				break
			}
			targs = append(targs, t)
		}
		if len(targs) == 0 {
			continue
		}
		tr, ok := fb.l.cp.ResolveType(b.Trait, mod).(*interp.TraitDef)
		if !ok || tr == nil {
			continue
		}
		for _, im := range tr.Impls {
			if im.Item == nil || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
				continue
			}
			sp, ok := im.SelfAST.(*syntax.PathType)
			if !ok || sp.Path == nil || len(sp.Path.Segments) == 0 || sp.Path.Segments[len(sp.Path.Segments)-1].Name != head {
				continue
			}
			iga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
			if iga == nil {
				continue
			}
			igset := map[string]bool{}
			for _, gp := range im.Item.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					igset[gp.Name] = true
				}
			}
			isub := map[string]*Type{}
			i := 0
			for _, a := range iga.Args {
				if a.Type == nil || a.AssocName != "" {
					continue
				}
				if i < len(targs) {
					fb.inferTypeParamFromAST(a.Type, targs[i], igset, isub)
				}
				i++
			}
			t := fb.l.resolveType(im.SelfAST, im.Mod, nil, isub)
			if t == nil || mentionsUnboundParam(im.SelfAST, igset, isub) {
				continue
			}
			if found != nil && !TypeEq(found, t) {
				return nil
			}
			found = t
		}
	}
	return found
}

// turboConstValue evaluates a const generic argument: an expression
// (`{ 1 + 2 }`, `3u8`) or a path that parsed as a type (`N`, `MAX`).
func (fb *fnBuilder) turboConstValue(arg syntax.GenericArg) (int64, bool) {
	if arg.Const != nil {
		return fb.l.evalConstInt(arg.Const, fb.mod, fb.selfTy, fb.tyArgs)
	}
	pt, ok := arg.Type.(*syntax.PathType)
	if !ok || pt.Path == nil {
		return 0, false
	}
	if len(pt.Path.Segments) == 1 && fb.l.curConstArgs != nil {
		if v, ok := fb.l.curConstArgs[pt.Path.Segments[0].Name]; ok {
			return v, true
		}
	}
	return fb.l.evalConstInt(&syntax.PathExpr{Path: pt.Path}, fb.mod, fb.selfTy, fb.tyArgs)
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
	if want != nil && fn.Item.Sig.Ret != nil {
		fb.inferTypeParamFromAST(fn.Item.Sig.Ret, want, gset, sub)
	}
	return sub
}

func (fb *fnBuilder) emitUserCall(fn *interp.FnDef, selfTy *Type, sub map[string]*Type, selfArg *Operand, argExprs []syntax.Expr, want *Type, pos syntax.Pos) Operand {
	return fb.emitUserCallWithConsts(fn, selfTy, sub, nil, selfArg, argExprs, want, pos)
}

func (fb *fnBuilder) emitUserCallWithConsts(fn *interp.FnDef, selfTy *Type, sub map[string]*Type, constArgs map[string]int64, selfArg *Operand, argExprs []syntax.Expr, want *Type, pos syntax.Pos) Operand {
	if tc := fb.turboConsts[fn]; tc != nil {
		delete(fb.turboConsts, fn)
		merged := make(map[string]int64, len(constArgs)+len(tc))
		for k, v := range constArgs {
			merged[k] = v
		}
		for k, v := range tc {
			merged[k] = v
		}
		constArgs = merged
	}
	// Check if any generic type/const parameters or argument-position `impl Trait` params on `fn` are still unbound;
	// if so, infer them from lowered arguments BEFORE enqueueFn!
	var unbound map[string]bool
	var unboundConsts map[string]bool
	hasAPIT := false
	if fn.Impl != nil && fn.Impl.Item != nil {
		for _, gp := range fn.Impl.Item.Generics.Params {
			if gp.Kind == syntax.TypeParam && (sub == nil || sub[gp.Name] == nil) {
				if unbound == nil {
					unbound = map[string]bool{}
				}
				unbound[gp.Name] = true
			} else if gp.Kind == syntax.ConstParam {
				if constArgs == nil {
					if unboundConsts == nil {
						unboundConsts = map[string]bool{}
					}
					unboundConsts[gp.Name] = true
				} else if _, ok := constArgs[gp.Name]; !ok {
					if unboundConsts == nil {
						unboundConsts = map[string]bool{}
					}
					unboundConsts[gp.Name] = true
				}
			}
		}
	}
	// A provided trait method: the trait's parameters the impl left open
	// (winnow's default `ParserError::append(self, input: &I, ..)` on an
	// `impl<I: Stream, C> ParserError<I> for ContextError<C>`) come from
	// the arguments.
	if fn.Impl == nil && fn.Trait != nil {
		for _, p := range fn.Trait.Params {
			if sub == nil || sub[p] == nil {
				if unbound == nil {
					unbound = map[string]bool{}
				}
				unbound[p] = true
			}
		}
	}
	if fn.Item != nil {
		for _, gp := range fn.Item.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam && (sub == nil || sub[gp.Name] == nil) {
				if unbound == nil {
					unbound = map[string]bool{}
				}
				unbound[gp.Name] = true
			} else if gp.Kind == syntax.ConstParam {
				if constArgs == nil {
					if unboundConsts == nil {
						unboundConsts = map[string]bool{}
					}
					unboundConsts[gp.Name] = true
				} else if _, ok := constArgs[gp.Name]; !ok {
					if unboundConsts == nil {
						unboundConsts = map[string]bool{}
					}
					unboundConsts[gp.Name] = true
				}
			}
		}
		for i, p := range fn.Item.Sig.Params {
			if isAPITParam(p.Type) {
				key := fmt.Sprintf("__apit_%d", i)
				if sub == nil || sub[key] == nil {
					hasAPIT = true
				}
			}
		}
	}
	if len(unbound) > 0 || len(unboundConsts) > 0 || hasAPIT {
		if sub == nil {
			sub = map[string]*Type{}
		}
		if len(unboundConsts) > 0 && constArgs == nil {
			constArgs = map[string]int64{}
		}
		if want != nil && fn.Item.Sig.Ret != nil {
			fb.inferTypeParamFromAST(fn.Item.Sig.Ret, want, unbound, sub)
			inferConstParamsFromAST(fn.Item.Sig.Ret, want, unboundConsts, constArgs)
			// `-> TinyAsciiStr<Q>` wanted as `TinyAsciiStr<8>`: Q = 8.
			fb.l.inferImplConstsFromStruct(fn.Item.Sig.Ret, want, unboundConsts, constArgs)
		} else if h := fb.opaqueRetHint; h != nil && fb.callee != nil && fb.callee == fb.opaqueRetHintFor && fn.Item.Sig.Ret != nil {
			fb.inferTypeParamFromAST(fn.Item.Sig.Ret, h, unbound, sub)
		}
		// Parameters only the call's later use fixes (digit1's
		// `take_while(1.., AsChar::is_dec_digit)`: Input from the
		// `impl Parser<Input, ..>` result's `.parse_next(input)`): the
		// checker's type of the callee path, its result in part.
		if callee := fb.callee; callee != nil && len(unbound) > 0 && fn.Item.Sig.Ret != nil {
			if pe, ok := unwrapParens(callee).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 && pe.Path.Segments[len(pe.Path.Segments)-1].Name == fn.Name {
				raw := fb.l.bodyTypesOf(fb.def).exprs[callee]
				if raw != nil && interp.TyShape(raw) == "fnptr" {
					fb.bindParamsFromInterp(fn.Item.Sig.Ret, raw.Assoc["Output"], unbound, sub, 0)
				}
			}
		}
		preArgs := make([]Operand, len(argExprs))
		// `NFA::remap(self, map)`: in UFCS form the first argument is the
		// receiver, so argument i is Sig.Params[i-1].
		off := 0
		if selfArg == nil && fn.Item.Sig.SelfParam != nil {
			off = 1
		}
		for _, i := range inferQSelfLast(argExprs) {
			ae := argExprs[i]
			var hint *Type
			if pi := i - off; pi >= 0 && pi < len(fn.Item.Sig.Params) {
				pTy := fn.Item.Sig.Params[pi].Type
				if pt, ok := pTy.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && unbound[pt.Path.Segments[0].Name] {
					pname := pt.Path.Segments[0].Name
					hint = fb.fnBoundHint(fn, pname, unbound, sub, selfTy)
					if hint == nil {
						hint = fb.traitArgBoundHint(fn, pname, unbound, sub, selfTy, ae)
					}
					if hint == nil {
						hint = fb.ioParamVecHint(fn, pname, ae)
					}
					if hint == nil {
						hint = fb.intoIterItemHint(fn, pname, ae, unbound, sub, selfTy)
					}
					if hint == nil {
						if assocT := sub["__assoc_"+pname]; assocT != nil {
							if pe, isPE := unwrapParens(ae).(*syntax.PathExpr); isPE {
								ent := fb.l.cp.ResolveValue(pe.Path, fb.mod)
								if ent == nil {
									ent = fb.l.cp.ResolveType(pe.Path, fb.mod)
								}
								if td, isTD := ent.(*interp.TypeDef); isTD && td.Kind == interp.TDStruct && len(td.Fields) == 0 && len(td.Generics) == 1 {
									hint = fb.l.instantiateTypeDef(td, []*Type{assocT})
								}
							}
						}
					}
					if hint == nil {
						if lit, isLit := unwrapParens(ae).(*syntax.LitExpr); isLit && (lit.Kind == syntax.LitInt || lit.Kind == syntax.LitFloat) && lit.Suffix == "" {
							// `f(0, 2)` for `fn f<T, V: A<T>>(i: V, j: T)` with V = isize
							// and `impl A<isize> for isize`: T is the bound's argument.
							probe := make(map[string]*Type, len(sub))
							for k, v := range sub {
								probe[k] = v
							}
							fb.inferFromFnBounds(fn, unbound, probe)
							if t := probe[pname]; t != nil && t.IsNumeric() {
								hint = t
							} else {
								hint = fb.litTraitBoundHint(fn, pname, lit.Kind == syntax.LitFloat)
							}
						}
					}
					if hint == nil {
						switch unwrapParens(ae).(type) {
						case *syntax.CallExpr, *syntax.MethodCallExpr:
							// `test(22_i16, Default::default())` with `T: Convert<U>`
							// and `impl Convert<u32> for i16`: U comes from T's impl.
							probe := make(map[string]*Type, len(sub))
							for k, v := range sub {
								probe[k] = v
							}
							fb.inferFromFnBounds(fn, unbound, probe)
							if t := probe[pname]; t != nil && completeOrNil(t) != nil {
								hint = t
							}
						}
					}
				} else if h := fb.refLitBoundHint(fn, pTy, ae, unbound); h != nil {
					// `with_trait(&22)` for `c: &C` with `C: CompareToInts`
					// implemented only by i64: the literal is an i64.
					hint = h
				} else if h := fb.refFnBoundHint(fn, pTy, unbound, sub, selfTy); h != nil {
					hint = h
				} else if h := collParamHint(pTy, unbound, sub); h != nil {
					// `f(&it.collect())` for `s: &HashSet<T>`: collect into a
					// set whose element type is the items'.
					hint = h
				} else if at, isArr := pTy.(*syntax.ArrayType); isArr && len(unboundConsts) > 0 && !mentionsUnboundParam(at.Elem, unbound, sub) {
					elemT := fb.l.resolveType(at.Elem, fn.Mod, selfTy, sub)
					hint = &Type{Kind: TySlice, Elem: elemT}
				} else if _, isTop := pTy.(*syntax.ImplTraitType); !isTop && isAPITParam(pTy) {
					// `&impl Writeable`, `Option<impl AsRef<str>>`: the argument
					// keeps its own concrete type.
				} else if it, isAPIT := pTy.(*syntax.ImplTraitType); isAPIT {
					hint = fb.fnBoundsToHint(it.Bounds, fn.Mod, unbound, sub, selfTy)
					if hint == nil {
						hint = fb.apitArgHint(ae)
					}
				} else if !mentionsUnboundParam(pTy, unbound, sub) && len(unboundConsts) == 0 {
					hint = fb.l.resolveType(pTy, fn.Mod, selfTy, sub)
				}
			}
			if hint != nil {
				fb.maybeRefineRefArg(ae, hint)
			} else if pi := i - off; pi >= 0 && pi < len(fn.Item.Sig.Params) && len(unboundConsts) > 0 {
				// `to_ascii_byte_array(&out)` for `bytes: &[u8; N]` with N
				// inferred: `let mut out = [0; N]` takes the element type now,
				// before the borrow is lowered.
				if rt, isRef := fn.Item.Sig.Params[pi].Type.(*syntax.RefType); isRef {
					if at, isArr := rt.Elem.(*syntax.ArrayType); isArr && !mentionsUnboundParam(at.Elem, unbound, sub) {
						if elemT := fb.l.resolveType(at.Elem, fn.Mod, selfTy, sub); elemT != nil && elemT.IsInt() {
							fb.refineIntArrayArg(ae, elemT)
						}
					}
				}
			}
			v := fb.lowerExpr(ae, hint)
			preArgs[i] = v
			if pi := i - off; pi >= 0 && pi < len(fn.Item.Sig.Params) {
				if isAPITParam(fn.Item.Sig.Params[pi].Type) {
					sub[fmt.Sprintf("__apit_%d", pi)] = v.Type()
					fb.inferAPITTraitArgs(fn.Mod, fn.Item.Sig.Params[pi].Type, v.Type(), unbound, sub)
					// `f: impl FnOnce(*mut T) -> R` given a closure binds R.
					if len(unbound) > 0 {
						fb.inferTypeParamFromAST(fn.Item.Sig.Params[pi].Type, v.Type(), unbound, sub)
					}
				} else {
					if len(unbound) > 0 {
						fb.inferTypeParamFromAST(fn.Item.Sig.Params[pi].Type, v.Type(), unbound, sub)
					}
					if len(unboundConsts) > 0 {
						inferConstParamsFromAST(fn.Item.Sig.Params[pi].Type, v.Type(), unboundConsts, constArgs)
						fb.l.inferImplConstsFromStruct(fn.Item.Sig.Params[pi].Type, v.Type(), unboundConsts, constArgs)
					}
				}
			}
			// A later argument's hint may need what this one fixed through
			// a bound (`init: Init` with `Init: FnMut() -> R` types R before
			// `op: Op` with `Op: FnMut(R, O) -> R` is lowered).
			if len(unbound) > 0 && len(argExprs) > 1 {
				fb.inferFromFnBounds(fn, unbound, sub)
			}
		}
		fb.inferTupleTurbo(fn, selfTy, unbound, sub)
		fb.inferFromFnBounds(fn, unbound, sub)
		for k := range sub {
			if len(k) > 8 && k[:8] == "__assoc_" || strings.HasPrefix(k, "__tuple_arity_") {
				delete(sub, k)
			}
		}
		return fb.emitUserCallOpsWithConsts(fn, selfTy, sub, constArgs, selfArg, preArgs, want, pos)
	}
	mangled, err := fb.l.enqueueFnWithConsts(fn, selfTy, sub, constArgs)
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
		sa := fb.coerce(*selfArg, sw)
		if sw == nil || sw.Kind != TyRef {
			fb.markMoved(sa)
		}
		args = append(args, sa)
		pi++
	}
	for _, ae := range argExprs {
		var pw *Type
		if pi < len(mfn.Params) {
			pw = mfn.Locals[mfn.Params[pi]].Type
		}
		// Refine unannotated `let mut v = Vec::new(); foo(&mut v)` / `vec![0; n]` from callee's `&mut Container<T>` or `&mut [T]` param!
		fb.maybeRefineRefArg(ae, pw)
		v := fb.lowerExpr(ae, pw)
		v = fb.coerce(v, pw)
		fb.markMoved(v)
		args = append(args, v)
		pi++
	}
	fb.emitCallerLocFor(mfn, pos)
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

func (fb *fnBuilder) maybeRefineRefArg(ae syntax.Expr, pw *Type) {
	if pw == nil {
		return
	}
	if !((pw.Kind == TyRef && pw.Elem != nil && (pw.Elem.Kind == TyVec || pw.Elem.Kind == TyHashSet || pw.Elem.Kind == TyHashMap || pw.Elem.Kind == TyOption || pw.Elem.Kind == TyBox || pw.Elem.Kind == TyArray || pw.Elem.IsInt())) || (pw.Kind == TySlice && pw.Elem != nil)) {
		return
	}
	// `&Vec<impl Display>` given `&v`: the parameter's element is the
	// caller's type, not a refinement of it.
	if mentionsDynTrait(pw.Elem, 0) {
		return
	}
	re, ok := unwrapParens(ae).(*syntax.RefExpr)
	if !ok {
		return
	}
	target := unwrapParens(re.X)
	if ix, isIx := target.(*syntax.IndexExpr); isIx {
		target = unwrapParens(ix.X)
	}
	pe, ok2 := target.(*syntax.PathExpr)
	if !ok2 || len(pe.Path.Segments) != 1 {
		return
	}
	lid, found := fb.lookupLocal(pe.Path.Segments[0].Name)
	if !found {
		return
	}
	lt := fb.fn.Locals[lid].Type
	if pw.Kind == TySlice && lt != nil && lt.Kind == TyVec && isDefaultGenericTy(lt) && !TypeEq(lt.Elem, pw.Elem) {
		fb.refineLocalType(lid, &Type{Kind: TyVec, Elem: pw.Elem})
	} else if pw.Kind == TyRef && pw.Elem.Kind == TyArray {
		// `let mut out = [0; N]; .. to_ascii_byte_array(&out)` with
		// `bytes: &[u8; N]` (tinystr): the literal array takes the elements.
		if lt != nil && lt.Kind == TyArray && lt.Len == pw.Elem.Len && lt.Elem != nil && lt.Elem.Kind == TyI32 && pw.Elem.Elem != nil && pw.Elem.Elem.IsInt() && !TypeEq(lt, pw.Elem) {
			fb.refineLocalType(lid, pw.Elem)
		}
	} else if pw.Kind == TyRef && (isDefaultGenericTy(lt) || ((lt.Kind == TyOption || lt.Kind == TyBox) && lt.Elem != nil && lt.Elem.Kind == TyI32) || (lt != nil && lt.Kind == TyI32 && pw.Elem.IsInt())) && !TypeEq(lt, pw.Elem) {
		fb.refineLocalType(lid, pw.Elem)
	}
}

// mentionsDynTrait reports whether t contains a trait object type.
func mentionsDynTrait(t *Type, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	if t.Kind == TyDynTrait {
		return true
	}
	if mentionsDynTrait(t.Elem, depth+1) || mentionsDynTrait(t.Key, depth+1) || mentionsDynTrait(t.Val, depth+1) || mentionsDynTrait(t.Ok, depth+1) || mentionsDynTrait(t.Err, depth+1) {
		return true
	}
	for _, el := range t.Elems {
		if mentionsDynTrait(el, depth+1) {
			return true
		}
	}
	return false
}

// refineIntPathArg gives a local passed by name where the parameter type is
// known (`E::Thing::<&isize>(23, e)` with `let e = &17;`) that type, when the
// local is it with the default i32 in place of the integer (rustc infers the
// literal from this use).
func (fb *fnBuilder) refineIntPathArg(ae syntax.Expr, pw *Type) {
	pe, ok := unwrapParens(ae).(*syntax.PathExpr)
	if !ok || pw == nil || pe.Path == nil || len(pe.Path.Segments) != 1 {
		return
	}
	lid, found := fb.lookupLocal(pe.Path.Segments[0].Name)
	if !found {
		return
	}
	if lt := fb.fn.Locals[lid].Type; !TypeEq(lt, pw) && intPlaceholderOf(lt, pw) {
		fb.retypeArmValue(fb.cur, lid, pw, 0)
	}
}

// intPlaceholderOf reports whether from is to with i32 where to has another
// integer type, through references, boxes and options.
func intPlaceholderOf(from, to *Type) bool {
	for from != nil && to != nil && from.Kind == to.Kind && (from.Kind == TyRef || from.Kind == TyBox || from.Kind == TyOption) {
		if from.Kind == TyRef && from.Mut != to.Mut {
			return false
		}
		from, to = from.Elem, to.Elem
	}
	return from != nil && to != nil && from.Kind == TyI32 && to.IsInt() && to.Kind != TyI32
}

// refineIntArrayArg gives a borrowed local array built from untyped integer
// literals (`[0; N]`, typed [i32; N] so far) the element type elemT.
func (fb *fnBuilder) refineIntArrayArg(ae syntax.Expr, elemT *Type) {
	re, ok := unwrapParens(ae).(*syntax.RefExpr)
	if !ok {
		return
	}
	pe, ok := unwrapParens(re.X).(*syntax.PathExpr)
	if !ok || len(pe.Path.Segments) != 1 {
		return
	}
	lid, found := fb.lookupLocal(pe.Path.Segments[0].Name)
	if !found {
		return
	}
	if lt := fb.fn.Locals[lid].Type; lt != nil && lt.Kind == TyArray && lt.Elem != nil && lt.Elem.Kind == TyI32 && !TypeEq(lt.Elem, elemT) {
		fb.refineLocalType(lid, &Type{Kind: TyArray, Elem: elemT, Len: lt.Len})
	}
}

func (fb *fnBuilder) emitUserCallOps(fn *interp.FnDef, selfTy *Type, sub map[string]*Type, selfArg *Operand, argOps []Operand, want *Type, pos syntax.Pos) Operand {
	return fb.emitUserCallOpsWithConsts(fn, selfTy, sub, nil, selfArg, argOps, want, pos)
}

// refLitBoundHint is the hint for a borrowed unsuffixed numeric literal
// argument (`&22`) to a `&T` parameter whose T is an unbound type param
// with a trait bound one numeric type implements, else nil.
func (fb *fnBuilder) refLitBoundHint(fn *interp.FnDef, pTy syntax.Type, ae syntax.Expr, unbound map[string]bool) *Type {
	rt, ok := pTy.(*syntax.RefType)
	if !ok {
		return nil
	}
	pt, ok := rt.Elem.(*syntax.PathType)
	if !ok || len(pt.Path.Segments) != 1 || !unbound[pt.Path.Segments[0].Name] {
		return nil
	}
	re, ok := unwrapParens(ae).(*syntax.RefExpr)
	if !ok {
		return nil
	}
	lit, ok := unwrapParens(re.X).(*syntax.LitExpr)
	if !ok || lit.Suffix != "" || (lit.Kind != syntax.LitInt && lit.Kind != syntax.LitFloat) {
		return nil
	}
	h := fb.litTraitBoundHint(fn, pt.Path.Segments[0].Name, lit.Kind == syntax.LitFloat)
	if h == nil {
		return nil
	}
	return &Type{Kind: TyRef, Elem: h, Mut: re.Mut}
}

// litTraitBoundHint types an unsuffixed literal argument for generic
// parameter paramName the way rustc's inference does: when a bound trait is
// not implemented for the literal's default type (i32 / f64) but for
// exactly one other numeric type of its kind, that type.
func (fb *fnBuilder) litTraitBoundHint(fn *interp.FnDef, paramName string, float bool) *Type {
	if fn == nil {
		return nil
	}
	var traitNames []string
	if fn.Item != nil {
		traitNames = append(traitNames, boundTraitNames(fn.Item.Sig.Generics, paramName)...)
	}
	if fn.Impl != nil && fn.Impl.Item != nil {
		traitNames = append(traitNames, boundTraitNames(fn.Impl.Item.Generics, paramName)...)
	}
	return fb.litBoundHint(traitNames, float)
}

// litBoundHint is litTraitBoundHint for a parameter bounded by traitNames.
func (fb *fnBuilder) litBoundHint(traitNames []string, float bool) *Type {
	// `v[1]` through `impl<I: SliceIndex<[T]>> Index<I>`: of the integers
	// only usize indexes slices.
	if !float && slices.Contains(traitNames, "SliceIndex") {
		return UsizeTy
	}
	// implFor reports whether trait trName is implemented for ty, by a
	// concrete impl or a blanket `impl<T: B> Tr for T` whose bounds ty
	// meets (`impl<T: Foo> Quux for T` with `impl Foo for isize`).
	var implFor func(ty *Type, trName string, depth int) bool
	implFor = func(ty *Type, trName string, depth int) bool {
		if depth > 4 {
			return false
		}
		for _, tr := range fb.l.allTraits {
			if tr.Name != trName {
				continue
			}
			for _, im := range tr.Impls {
				if im.SelfDef != nil {
					if _, ok := fb.l.matchImplSelf(im, ty); ok {
						return true
					}
					continue
				}
				pt, ok := im.SelfAST.(*syntax.PathType)
				if !ok || im.Item == nil || len(pt.Path.Segments) != 1 || !slices.Contains(im.Params, pt.Path.Segments[0].Name) {
					continue
				}
				all := true
				for _, b := range boundTraitNames(im.Item.Generics, pt.Path.Segments[0].Name) {
					if !implFor(ty, b, depth+1) {
						all = false
						break
					}
				}
				if all {
					return true
				}
			}
		}
		return false
	}
	hasConcreteImpl := func(ty *Type, trName string) bool { return implFor(ty, trName, 0) }
	cands, dflt := []*Type{UsizeTy, IsizeTy, U64Ty, I64Ty, U32Ty, U16Ty, I16Ty, U8Ty, I8Ty, U128Ty, I128Ty}, I32Ty
	if float {
		cands, dflt = []*Type{F32Ty}, F64Ty
	}
	for _, trName := range traitNames {
		if hasConcreteImpl(dflt, trName) {
			continue
		}
		var matches []*Type
		for _, c := range cands {
			if hasConcreteImpl(c, trName) {
				matches = append(matches, c)
			}
		}
		if len(matches) == 1 {
			return matches[0]
		}
	}
	return nil
}

// boundTraitNames lists the trait names bounding type parameter name in g
// (inline bounds and where clauses).
func boundTraitNames(g syntax.Generics, name string) []string {
	var out []string
	add := func(bs []syntax.Bound) {
		for _, b := range bs {
			if b.Trait != nil && len(b.Trait.Segments) > 0 {
				out = append(out, b.Trait.Segments[len(b.Trait.Segments)-1].Name)
			}
		}
	}
	for _, gp := range g.Params {
		if gp.Kind == syntax.TypeParam && gp.Name == name {
			add(gp.Bounds)
		}
	}
	for _, wp := range g.Where {
		if pt, ok := wp.Type.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == name {
			add(wp.Bounds)
		}
	}
	return out
}

// intoIterItemHint types an untyped `vec![..]` passed for a type parameter of
// fn (or of its impl) bounded `IntoIterator<Item = X>` with X known:
// `first_even(vec![3, 5], ..)` with `I: IntoIterator<Item = u64>` is a
// Vec<u64>, which rustc infers through the bound.
func (fb *fnBuilder) intoIterItemHint(fn *interp.FnDef, pname string, arg syntax.Expr, unbound map[string]bool, sub map[string]*Type, selfTy *Type) *Type {
	if fn == nil || fn.Item == nil {
		return nil
	}
	if me, ok := unwrapParens(arg).(*syntax.MacroExpr); !ok || me.Mac == nil || me.Mac.Path == nil || len(me.Mac.Path.Segments) != 1 || me.Mac.Path.Segments[0].Name != "vec" {
		return nil
	}
	gens := []*syntax.Generics{&fn.Item.Sig.Generics}
	if fn.Impl != nil && fn.Impl.Item != nil {
		gens = append(gens, &fn.Impl.Item.Generics)
	}
	for _, g := range gens {
		var bounds []syntax.Bound
		for _, gp := range g.Params {
			if gp.Kind == syntax.TypeParam && gp.Name == pname {
				bounds = append(bounds, gp.Bounds...)
			}
		}
		for _, wp := range g.Where {
			if pt, ok := wp.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == pname {
				bounds = append(bounds, wp.Bounds...)
			}
		}
		for _, b := range bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Name != "IntoIterator" || last.Args == nil {
				continue
			}
			for _, a := range last.Args.Args {
				if a.AssocName != "Item" || a.Type == nil || mentionsUnboundParam(a.Type, unbound, sub) {
					continue
				}
				if t := fb.l.resolveType(a.Type, fn.Mod, selfTy, sub); t != nil && t.Kind != TyUnit {
					return &Type{Kind: TyVec, Elem: t}
				}
			}
		}
	}
	return nil
}

// ioParamVecHint types an untyped empty `Vec` passed for a type parameter
// of fn (or of its impl) bounded by io::Write / Read / BufRead
// (`BufWriter::with_capacity(16, Vec::new())`): the only std Vec
// implementing them is Vec<u8>. An untyped Vec local passed there (`let mut
// out = Vec::new(); ac.try_stream_replace_all(rdr, &mut out, ..)`, through
// `&mut W: Write`) is refined to Vec<u8> in place.
func (fb *fnBuilder) ioParamVecHint(fn *interp.FnDef, pname string, arg syntax.Expr) *Type {
	if fn == nil || fn.Item == nil {
		return nil
	}
	untyped := isUntypedEmptyVec(arg)
	var local *syntax.PathExpr
	if !untyped {
		e := unwrapParens(arg)
		if r, ok := e.(*syntax.RefExpr); ok && r.Mut {
			e = unwrapParens(r.X)
		}
		if pe, ok := e.(*syntax.PathExpr); ok && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
			local = pe
		}
		if local == nil {
			return nil
		}
	}
	names := boundTraitNames(fn.Item.Sig.Generics, pname)
	if fn.Impl != nil && fn.Impl.Item != nil {
		names = append(names, boundTraitNames(fn.Impl.Item.Generics, pname)...)
	}
	io := false
	for _, b := range names {
		io = io || b == "Write" || b == "Read" || b == "BufRead"
	}
	if !io {
		return nil
	}
	vu8 := &Type{Kind: TyVec, Elem: U8Ty}
	if untyped {
		return vu8
	}
	// Vec<i32> is the untyped placeholder: no Vec<i32> implements io traits.
	seg := local.Path.Segments[0]
	if id, ok := fb.lookupLocalMarked(seg.Name, seg.Mark); ok {
		if lt := fb.fn.Locals[id].Type; lt != nil && lt.Kind == TyVec && !lt.Deque && !lt.Heap && isDefaultGenericTy(lt) {
			fb.refineLocalType(id, vu8)
		}
	}
	return nil
}

// inferTupleTurbo binds a type parameter given as `::<(_, _)>` and bounded
// by `Self: Iterator<Item = T::Item>` (itertools' HomogeneousTuple): a tuple
// of that many receiver items.
func (fb *fnBuilder) inferTupleTurbo(fn *interp.FnDef, selfTy *Type, unbound map[string]bool, sub map[string]*Type) {
	if fn == nil || fn.Item == nil || selfTy == nil {
		return
	}
	for name := range unbound {
		ar := sub["__tuple_arity_"+name]
		if ar == nil || sub[name] != nil {
			continue
		}
		for _, wp := range fn.Item.Sig.Generics.Where {
			pt, ok := wp.Type.(*syntax.PathType)
			if !ok || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Name != "Self" {
				continue
			}
			for _, b := range wp.Bounds {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				seg := b.Trait.Segments[len(b.Trait.Segments)-1]
				if seg.Name != "Iterator" || seg.Args == nil {
					continue
				}
				for _, a := range seg.Args.Args {
					ip, ok := a.Type.(*syntax.PathType)
					if a.AssocName != "Item" || !ok || len(ip.Path.Segments) != 2 || ip.Path.Segments[0].Name != name || ip.Path.Segments[1].Name != "Item" {
						continue
					}
					item := fb.l.resolveAssocType(selfTy, "Iterator", "Item")
					if item == nil || item.Kind == TyUnit {
						continue
					}
					elems := make([]*Type, len(ar.Elems))
					for i := range elems {
						elems[i] = item
					}
					sub[name] = &Type{Kind: TyTuple, Elems: elems}
				}
			}
		}
	}
}

func (fb *fnBuilder) inferFromFnBounds(fn *interp.FnDef, unbound map[string]bool, sub map[string]*Type) {
	if len(unbound) == 0 || fn == nil || fn.Item == nil {
		return
	}
	fb.inferFromBounds(fn.Mod, fn.Item.Sig.Generics, unbound, sub, 0)
	// A method's impl params that the self type leaves open (`impl<I, O1,
	// O2, P1: Parser<I, O1>, ..> Parser<I, (O1, O2)> for (P1, P2)`).
	if fn.Impl != nil && fn.Impl.Item != nil {
		fb.inferFromBounds(fn.Impl.Mod, fn.Impl.Item.Generics, unbound, sub, 0)
	}
}

// inferFromBounds binds unbound generic params of an item (a fn, or an impl
// being selected) from the bounds on its params whose types sub knows:
// Fn-sugar outputs and inputs, Into targets, associated types, and trait
// arguments fixed by the one matching impl (recursively, depth-limited).
func (fb *fnBuilder) inferFromBounds(mod *interp.Module, generics syntax.Generics, unbound map[string]bool, sub map[string]*Type, depth int) {
	check := func(paramName string, bounds []syntax.Bound) {
		boundTy := sub[paramName]
		if boundTy == nil {
			return
		}
		var retTy *Type
		var paramTys []*Type
		if boundTy.Kind == TyFnPtr {
			retTy = boundTy.Ret
			paramTys = boundTy.Elems
		} else if boundTy.Kind == TyStruct {
			if ci := fb.l.closureTypes[boundTy.Name]; ci != nil {
				retTy = ci.Ret
				paramTys = ci.Params
			}
		} else if boundTy.Kind == TyDynTrait {
			// `call_now(k)` with `k: Box<dyn FnOnce() -> u8>`: the trait
			// object's call signature.
			if def := fb.l.dynMap[boundTy.Name]; def != nil && (def.Trait == "Fn" || def.Trait == "FnMut" || def.Trait == "FnOnce") && len(def.Methods) == 1 {
				retTy = def.Methods[0].Ret
			}
		}
		for _, b := range bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			seg := b.Trait.Segments[len(b.Trait.Segments)-1]
			if retTy != nil && (seg.Name == "Fn" || seg.Name == "FnMut" || seg.Name == "FnOnce") && seg.Args != nil && seg.Args.Paren && seg.Args.Output != nil {
				fb.inferTypeParamFromAST(seg.Args.Output, retTy, unbound, sub)
				if len(seg.Args.Inputs) == len(paramTys) {
					for i, in := range seg.Args.Inputs {
						if paramTys[i] != nil {
							fb.inferTypeParamFromAST(in, paramTys[i], unbound, sub)
						}
					}
				}
			} else if seg.Name == "Into" && seg.Args != nil && len(seg.Args.Args) == 1 && seg.Args.Args[0].Type != nil {
				targetAST := seg.Args.Args[0].Type
				if boundTy.Kind == TyOption {
					fb.inferTypeParamFromAST(targetAST, boundTy, unbound, sub)
				} else if pt, isPT := targetAST.(*syntax.PathType); isPT && pt.Path != nil && len(pt.Path.Segments) > 0 && pt.Path.Segments[len(pt.Path.Segments)-1].Name == "Option" {
					last := pt.Path.Segments[len(pt.Path.Segments)-1]
					if last.Args != nil && len(last.Args.Args) == 1 && last.Args.Args[0].Type != nil {
						fb.inferTypeParamFromAST(last.Args.Args[0].Type, boundTy, unbound, sub)
					}
				} else {
					fb.inferTypeParamFromAST(targetAST, boundTy, unbound, sub)
				}
			}
			// `I: IntoIterator<Item = T>` / `I: Iterator<Item = T>` with I
			// known: T is I's associated type.
			if seg.Args != nil && !seg.Args.Paren {
				for _, a := range seg.Args.Args {
					if a.AssocName == "" || a.Type == nil || a.AssocArgs != nil {
						continue
					}
					if at := fb.l.resolveAssocType(boundTy, seg.Name, a.AssocName); at != nil && at.Kind != TyUnit {
						fb.inferTypeParamFromAST(a.Type, at, unbound, sub)
					}
				}
			}
			// `R: SampleRange<T>` with R = RangeInclusive<u8>: T is the
			// trait argument of the impl of the trait for R.
			if seg.Args != nil && !seg.Args.Paren && len(seg.Args.Args) > 0 {
				fb.inferTraitArgsFromImplDepth(b.Trait, mod, boundTy, seg.Args.Args, unbound, sub, depth)
			}
		}
	}
	for pass := 0; pass < 2; pass++ {
		for _, gp := range generics.Params {
			if gp.Kind == syntax.TypeParam {
				check(gp.Name, gp.Bounds)
			}
		}
		for _, wp := range generics.Where {
			if pt, ok := wp.Type.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 {
				check(pt.Path.Segments[0].Name, wp.Bounds)
			}
		}
	}
}

// inferAPITTraitArgs binds unbound params in the trait arguments of an
// argument-position `impl Trait<..>` from the argument's type
// (`p: impl Parser<&'a str, O>` given `'('`: O is char, from the one impl of
// Parser for char).
func (fb *fnBuilder) inferAPITTraitArgs(mod *interp.Module, pTy syntax.Type, argTy *Type, unbound map[string]bool, sub map[string]*Type) {
	it, ok := pTy.(*syntax.ImplTraitType)
	if !ok || argTy == nil || len(unbound) == 0 {
		return
	}
	for _, b := range it.Bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		seg := b.Trait.Segments[len(b.Trait.Segments)-1]
		if seg.Args != nil && !seg.Args.Paren && len(seg.Args.Args) > 0 {
			fb.inferTraitArgsFromImpl(b.Trait, mod, argTy, seg.Args.Args, unbound, sub)
		}
	}
}

// inferTraitArgsFromImpl binds unbound params in a bound's trait arguments
// (`Trait<T>`) from the one impl of the trait whose self type matches
// selfTy; several matching impls leave them unbound.
func (fb *fnBuilder) inferTraitArgsFromImpl(trait *syntax.Path, mod *interp.Module, selfTy *Type, args []syntax.GenericArg, unbound map[string]bool, sub map[string]*Type) {
	fb.inferTraitArgsFromImplDepth(trait, mod, selfTy, args, unbound, sub, 0)
}

func (fb *fnBuilder) inferTraitArgsFromImplDepth(trait *syntax.Path, mod *interp.Module, selfTy *Type, args []syntax.GenericArg, unbound map[string]bool, sub map[string]*Type, depth int) {
	need := false
	for _, a := range args {
		if a.AssocName == "" && a.Type != nil && mentionsUnboundParam(a.Type, unbound, sub) {
			need = true
		}
	}
	if !need {
		return
	}
	tr, ok := fb.l.cp.ResolveType(trait, mod).(*interp.TraitDef)
	if !ok {
		return
	}
	var found []*Type
	impls := tr.Impls
	// `dyn Parser<&str, char>` (an `-> impl Parser<..>` value) implements
	// the trait with its own arguments.
	if selfTy != nil && selfTy.Kind == TyDynTrait {
		if def := fb.l.dynMap[selfTy.Name]; def != nil && def.Trait == tr.Name && len(def.TraitArgs) > 0 {
			found, impls = def.TraitArgs, nil
		} else if def != nil && len(def.TraitArgs) > 0 {
			// `dyn ModalParser<I, O, E>` (an `-> impl ModalParser<..>`
			// value) implements its supertrait `Parser<I, O, ErrMode<E>>`.
			if sa := fb.l.dynSuperTraitArgs(def, tr); sa != nil {
				found, impls = sa, nil
			}
		}
	}
	for _, im := range impls {
		if im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
			continue
		}
		isub, ok := fb.l.matchImplSelf(im, selfTy)
		if !ok {
			continue
		}
		iga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
		if iga == nil {
			continue
		}
		igset := map[string]bool{}
		if im.Item != nil {
			for _, gp := range im.Item.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					igset[gp.Name] = true
				}
			}
		}
		// The bound's arguments the caller already knows fix the impl's
		// matching parameters (`P: Parser<I, O, E>` with I = &str: the
		// tuple impl's I), before its own bounds are consulted.
		if im.Item != nil {
			k := 0
			for _, a := range args {
				if a.AssocName != "" || a.Type == nil {
					continue
				}
				for k < len(iga.Args) && (iga.Args[k].AssocName != "" || iga.Args[k].Type == nil) {
					k++
				}
				if k >= len(iga.Args) {
					break
				}
				if !mentionsUnboundParam(a.Type, unbound, sub) {
					if t := fb.l.resolveType(a.Type, mod, nil, sub); t != nil {
						try := map[string]*Type{}
						for n, v := range isub {
							try[n] = v
						}
						if fb.l.matchTypePattern(iga.Args[k].Type, im.Mod, t, igset, try) {
							isub = try
						}
					}
				}
				k++
			}
		}
		// Impl params the self type leaves open (`impl<I, O1, O2, P1:
		// Parser<I, O1>, P2: Parser<I, O2>> Parser<I, (O1, O2)> for (P1,
		// P2)`): inferred from the impl's own bounds on the bound params.
		if im.Item != nil && depth < 4 {
			open := map[string]bool{}
			for n := range igset {
				if isub == nil || isub[n] == nil {
					open[n] = true
				}
			}
			if len(open) > 0 {
				if isub == nil {
					isub = map[string]*Type{}
				}
				fb.inferFromBounds(im.Mod, im.Item.Generics, open, isub, depth+1)
			}
		}
		// An argument the impl leaves open (winnow's `impl<I, E> Parser<I,
		// char, E> for char`: I and E) stays nil; the fixed ones still bind
		// (`S: Parser<I, O2, E>` with S = char gives O2 = char).
		var targs []*Type
		fixed := false
		for _, a := range iga.Args {
			if a.AssocName != "" || a.Type == nil {
				continue
			}
			var t *Type
			if !mentionsUnboundParam(a.Type, igset, isub) {
				t = fb.l.resolveType(a.Type, im.Mod, selfTy, isub)
			}
			fixed = fixed || t != nil
			targs = append(targs, t)
		}
		if !fixed {
			continue
		}
		if found != nil {
			return
		}
		found = targs
	}
	i := 0
	for _, a := range args {
		if a.AssocName != "" || a.Type == nil {
			continue
		}
		if i < len(found) && found[i] != nil {
			fb.inferTypeParamFromAST(a.Type, found[i], unbound, sub)
		}
		i++
	}
}

func (fb *fnBuilder) emitUserCallOpsWithConsts(fn *interp.FnDef, selfTy *Type, sub map[string]*Type, constArgs map[string]int64, selfArg *Operand, argOps []Operand, want *Type, pos syntax.Pos) Operand {
	if fn != nil && fn.Item != nil {
		var unbound map[string]bool
		var unboundConsts map[string]bool
		addParams := func(params []syntax.GenericParam) {
			for _, gp := range params {
				if gp.Kind == syntax.TypeParam && (sub == nil || sub[gp.Name] == nil) {
					if unbound == nil {
						unbound = map[string]bool{}
					}
					unbound[gp.Name] = true
				} else if gp.Kind == syntax.ConstParam {
					if constArgs == nil {
						if unboundConsts == nil {
							unboundConsts = map[string]bool{}
						}
						unboundConsts[gp.Name] = true
					} else if _, ok := constArgs[gp.Name]; !ok {
						if unboundConsts == nil {
							unboundConsts = map[string]bool{}
						}
						unboundConsts[gp.Name] = true
					}
				}
			}
		}
		if fn.Impl != nil && fn.Impl.Item != nil {
			addParams(fn.Impl.Item.Generics.Params)
		}
		addParams(fn.Item.Sig.Generics.Params)
		if len(unbound) > 0 || len(unboundConsts) > 0 {
			if sub == nil {
				sub = map[string]*Type{}
			}
			if len(unboundConsts) > 0 && constArgs == nil {
				constArgs = map[string]int64{}
			}
			if want != nil && fn.Item.Sig.Ret != nil {
				fb.inferTypeParamFromAST(fn.Item.Sig.Ret, want, unbound, sub)
				inferConstParamsFromAST(fn.Item.Sig.Ret, want, unboundConsts, constArgs)
				fb.l.inferImplConstsFromStruct(fn.Item.Sig.Ret, want, unboundConsts, constArgs)
			}
			for i, op := range argOps {
				if i < len(fn.Item.Sig.Params) {
					if len(unbound) > 0 {
						fb.inferTypeParamFromAST(fn.Item.Sig.Params[i].Type, op.Type(), unbound, sub)
						fb.inferAPITTraitArgs(fn.Mod, fn.Item.Sig.Params[i].Type, op.Type(), unbound, sub)
					}
					if len(unboundConsts) > 0 {
						inferConstParamsFromAST(fn.Item.Sig.Params[i].Type, op.Type(), unboundConsts, constArgs)
						fb.l.inferImplConstsFromStruct(fn.Item.Sig.Params[i].Type, op.Type(), unboundConsts, constArgs)
					}
				}
			}
			fb.inferFromFnBounds(fn, unbound, sub)
		}
	}
	mangled, err := fb.l.enqueueFnWithConsts(fn, selfTy, sub, constArgs)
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
		sa := fb.coerce(*selfArg, sw)
		if sw == nil || sw.Kind != TyRef {
			fb.markMoved(sa)
		}
		args = append(args, sa)
		pi++
	}
	for _, v := range argOps {
		var pw *Type
		if pi < len(mfn.Params) {
			pw = mfn.Locals[mfn.Params[pi]].Type
		}
		cv := fb.coerce(v, pw)
		fb.markMoved(cv)
		args = append(args, cv)
		pi++
	}
	fb.emitCallerLocFor(mfn, pos)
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
	// Unwrap refs/boxes to check if callee is a capturing closure struct or dyn Fn trait object!
	baseP := fb.toPlace(callee)
	curP := baseP
	for curP.Type != nil && (curP.Type.Kind == TyRef || curP.Type.Kind == TyBox || curP.Type.Kind == TyRc) {
		curP = fb.derefPlace(curP)
	}
	if curP.Type != nil && curP.Type.Kind == TyStruct {
		if ci, ok := fb.l.closureTypes[curP.Type.Name]; ok {
			envPtr := fb.refOfPlace(curP, true)
			args := make([]Operand, 0, len(argExprs)+1)
			args = append(args, Operand{Kind: OpCopy, Place: envPtr})
			for i, ae := range argExprs {
				var pw *Type
				if i < len(ci.Params) {
					pw = ci.Params[i]
				}
				args = append(args, fb.coerce(fb.lowerExpr(ae, pw), pw))
			}
			retTy := ci.Ret
			if retTy == nil {
				retTy = UnitTy
			}
			nextBB := fb.newBlock()
			var dest *Place
			if retTy.Kind != TyUnit && retTy.Kind != TyNever {
				tmp := fb.newTemp(retTy)
				dest = &tmp
			}
			fb.terminate(Terminator{
				Kind:   TermCall,
				Callee: ci.CallFn,
				Args:   args,
				Dest:   dest,
				Next:   nextBB,
			})
			fb.cur = nextBB
			if dest != nil {
				return Operand{Kind: OpCopy, Place: *dest}
			}
			return fb.unitOp()
		}
	}
	if curP.Type != nil && curP.Type.Kind == TyDynTrait {
		dynVal := Operand{Kind: OpCopy, Place: curP}
		def := fb.l.dynMap[curP.Type.Name]
		var paramTys []*Type
		retTy := want
		if def != nil && len(def.Methods) > 0 {
			paramTys = def.Methods[0].Params
			retTy = def.Methods[0].Ret
		}
		if retTy == nil {
			retTy = UnitTy
		}
		args := make([]Operand, len(argExprs))
		for i, ae := range argExprs {
			var pw *Type
			if i < len(paramTys) {
				pw = paramTys[i]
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
			Kind:      TermCall,
			DynRecv:   &dynVal,
			DynMethod: "call",
			Args:      args,
			Dest:      dest,
			Next:      nextBB,
		})
		fb.cur = nextBB
		if dest != nil {
			return Operand{Kind: OpCopy, Place: *dest}
		}
		return fb.unitOp()
	}

	ft := callee.Type()
	// Deref `&fn(...)` if needed.
	if ft != nil && ft.Kind == TyRef && ft.Elem != nil && ft.Elem.Kind == TyFnPtr {
		dp := fb.derefPlace(fb.toPlace(callee))
		callee = Operand{Kind: OpCopy, Place: dp}
		ft = dp.Type
	}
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
	fb.emitCallerLoc(pos)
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

func (fb *fnBuilder) lowerIndirectCallOps(callee Operand, argOps []Operand, want *Type, pos syntax.Pos) Operand {
	baseP := fb.toPlace(callee)
	curP := baseP
	for curP.Type != nil && (curP.Type.Kind == TyRef || curP.Type.Kind == TyBox || curP.Type.Kind == TyRc) {
		curP = fb.derefPlace(curP)
	}
	if curP.Type != nil && curP.Type.Kind == TyStruct {
		if ci, ok := fb.l.closureTypes[curP.Type.Name]; ok {
			envPtr := fb.refOfPlace(curP, true)
			args := make([]Operand, 0, len(argOps)+1)
			args = append(args, Operand{Kind: OpCopy, Place: envPtr})
			for i, a := range argOps {
				var pw *Type
				if i < len(ci.Params) {
					pw = ci.Params[i]
				}
				args = append(args, fb.coerce(a, pw))
			}
			retTy := ci.Ret
			if retTy == nil {
				retTy = UnitTy
			}
			nextBB := fb.newBlock()
			var dest *Place
			if retTy.Kind != TyUnit && retTy.Kind != TyNever {
				tmp := fb.newTemp(retTy)
				dest = &tmp
			}
			fb.terminate(Terminator{Kind: TermCall, Callee: ci.CallFn, Args: args, Dest: dest, Next: nextBB})
			fb.cur = nextBB
			if dest != nil {
				return Operand{Kind: OpCopy, Place: *dest}
			}
			return fb.unitOp()
		}
	}
	if curP.Type != nil && curP.Type.Kind == TyDynTrait {
		dynVal := Operand{Kind: OpCopy, Place: curP}
		def := fb.l.dynMap[curP.Type.Name]
		var paramTys []*Type
		retTy := want
		if def != nil && len(def.Methods) > 0 {
			paramTys = def.Methods[0].Params
			retTy = def.Methods[0].Ret
		}
		if retTy == nil {
			retTy = UnitTy
		}
		args := make([]Operand, len(argOps))
		for i, a := range argOps {
			var pw *Type
			if i < len(paramTys) {
				pw = paramTys[i]
			}
			args[i] = fb.coerce(a, pw)
		}
		nextBB := fb.newBlock()
		var dest *Place
		if retTy.Kind != TyUnit && retTy.Kind != TyNever {
			tmp := fb.newTemp(retTy)
			dest = &tmp
		}
		fb.terminate(Terminator{Kind: TermCall, DynRecv: &dynVal, DynMethod: "call", Args: args, Dest: dest, Next: nextBB})
		fb.cur = nextBB
		if dest != nil {
			return Operand{Kind: OpCopy, Place: *dest}
		}
		return fb.unitOp()
	}
	ft := callee.Type()
	if ft != nil && ft.Kind == TyRef && ft.Elem != nil && ft.Elem.Kind == TyFnPtr {
		dp := fb.derefPlace(fb.toPlace(callee))
		callee = Operand{Kind: OpCopy, Place: dp}
		ft = dp.Type
	}
	retTy := want
	if ft != nil && ft.Kind == TyFnPtr && ft.Ret != nil {
		retTy = ft.Ret
	}
	if retTy == nil {
		retTy = UnitTy
	}
	args := make([]Operand, len(argOps))
	for i, a := range argOps {
		var pw *Type
		if ft != nil && ft.Kind == TyFnPtr && i < len(ft.Elems) {
			pw = ft.Elems[i]
		}
		args[i] = fb.coerce(a, pw)
	}
	fb.emitCallerLoc(pos)
	nextBB := fb.newBlock()
	var dest *Place
	if retTy.Kind != TyUnit && retTy.Kind != TyNever {
		tmp := fb.newTemp(retTy)
		dest = &tmp
	}
	fb.terminate(Terminator{Kind: TermCall, Indirect: &callee, Args: args, Dest: dest, Next: nextBB})
	fb.cur = nextBB
	if dest != nil {
		return Operand{Kind: OpCopy, Place: *dest}
	}
	return fb.unitOp()
}

func (fb *fnBuilder) lowerInlineClosure(cl *syntax.ClosureExpr, argExprs []syntax.Expr, want *Type) Operand {
	fb.pushScope()
	for i, p := range cl.Params {
		var pt *Type
		if p.Type != nil {
			pt = fb.closureParamType(p)
		} else if ip, isId := p.Pat.(*syntax.IdentPat); isId {
			if ce, isCall := unwrapParens(cl.Body).(*syntax.CallExpr); isCall {
				if cpe, isP := unwrapParens(ce.Fn).(*syntax.PathExpr); isP {
					if ent := fb.l.cp.ResolveValue(cpe.Path, fb.mod); ent != nil {
						if fn, isFn := ent.(*interp.FnDef); isFn && fn.Item != nil {
							for ai, a := range ce.Args {
								if ape, isAP := unwrapParens(a).(*syntax.PathExpr); isAP && len(ape.Path.Segments) == 1 && ape.Path.Segments[0].Name == ip.Name && ai < len(fn.Item.Sig.Params) {
									pt = fb.l.resolveType(fn.Item.Sig.Params[ai].Type, fn.Mod, nil, nil)
									break
								}
							}
						}
					}
				}
			}
		} else if h := fb.structPatHint(p.Pat); h != nil {
			// `|Bar { x }| ..` with `type Bar = Foo<u32>`: the pattern names
			// the parameter type.
			pt = h
		}
		if i < len(argExprs) {
			v := fb.lowerExpr(argExprs[i], pt)
			if pt != nil {
				v = fb.coerce(v, pt)
			}
			fb.bindPat(p.Pat, fb.toPlace(v))
		}
	}
	res := fb.lowerInlineClosureBody(cl, want)
	fb.markMoved(res)
	fb.popScope()
	return res
}

func (fb *fnBuilder) lowerInlineClosureWithOps(cl *syntax.ClosureExpr, args []Operand, want *Type) Operand {
	fb.pushScope()
	for i, p := range cl.Params {
		if i < len(args) {
			fb.bindPat(p.Pat, fb.toPlace(args[i]))
		}
	}
	res := fb.lowerInlineClosureBody(cl, want)
	fb.markMoved(res)
	if res.Kind == OpCopy && len(res.Place.Projs) > 0 && res.Type() != nil && !fb.termSet(fb.cur) {
		// `|g| *g`: the result is read before the guard parameter drops.
		t := fb.newTemp(res.Type())
		fb.emitAssign(t, Rvalue{Kind: RvUse, Left: res, Type: res.Type()})
		res = Operand{Kind: OpCopy, Place: t}
	}
	fb.popScope()
	return res
}

func exprHasClosureReturn(e syntax.Expr) bool {
	if e == nil {
		return false
	}
	switch x := e.(type) {
	case *syntax.ReturnExpr, *syntax.TryExpr:
		return true
	case *syntax.ClosureExpr:
		return false
	case *syntax.ParenExpr:
		return exprHasClosureReturn(x.X)
	case *syntax.BlockExpr:
		for _, s := range x.Stmts {
			if stmtHasClosureReturn(s) {
				return true
			}
		}
		return false
	case *syntax.IfExpr:
		return exprHasClosureReturn(x.Cond) || exprHasClosureReturn(x.Then) || exprHasClosureReturn(x.Else)
	case *syntax.MatchExpr:
		if exprHasClosureReturn(x.X) {
			return true
		}
		for _, a := range x.Arms {
			if exprHasClosureReturn(a.Guard) || exprHasClosureReturn(a.Body) {
				return true
			}
		}
	case *syntax.LoopExpr:
		return exprHasClosureReturn(x.Body)
	case *syntax.WhileExpr:
		return exprHasClosureReturn(x.Cond) || exprHasClosureReturn(x.Body)
	case *syntax.ForExpr:
		return exprHasClosureReturn(x.Iter) || exprHasClosureReturn(x.Body)
	case *syntax.BinaryExpr:
		return exprHasClosureReturn(x.L) || exprHasClosureReturn(x.R)
	case *syntax.AssignExpr:
		return exprHasClosureReturn(x.L) || exprHasClosureReturn(x.R)
	case *syntax.UnaryExpr:
		return exprHasClosureReturn(x.X)
	case *syntax.CallExpr:
		if exprHasClosureReturn(x.Fn) {
			return true
		}
		for _, a := range x.Args {
			if exprHasClosureReturn(a) {
				return true
			}
		}
	case *syntax.MethodCallExpr:
		if exprHasClosureReturn(x.Recv) {
			return true
		}
		for _, a := range x.Args {
			if exprHasClosureReturn(a) {
				return true
			}
		}
	case *syntax.MacroExpr:
		// Macro bodies may expand to blocks containing `return` or `?`.
		return true
	default:
		// Tuples, struct literals, fields, indexing, casts, refs, ..: a `?`
		// or `return` anywhere outside a nested closure or item
		// (`Some((len1, props.total?))`).
		found := false
		interp.VisitSyntax(e, func(n any) bool {
			if found {
				return false
			}
			switch n.(type) {
			case *syntax.ClosureExpr, *syntax.ItemStmt:
				return false
			case *syntax.ReturnExpr, *syntax.TryExpr, *syntax.MacroExpr, *syntax.MacroStmt:
				found = true
				return false
			}
			return true
		})
		return found
	}
	return false
}

func stmtHasClosureReturn(s syntax.Stmt) bool {
	switch x := s.(type) {
	case *syntax.LetStmt:
		if exprHasClosureReturn(x.Init) {
			return true
		}
		if x.Else != nil {
			return exprHasClosureReturn(x.Else)
		}
	case *syntax.ExprStmt:
		return exprHasClosureReturn(x.Expr)
	}
	return false
}

func mergeClosureRetTypes(cur, next *Type) *Type {
	if next == nil || next.Kind == TyNever {
		return cur
	}
	if cur == nil || cur.Kind == TyNever || cur.Kind == TyUnit {
		return next
	}
	if cur.Kind == TyResult && next.Kind == TyResult {
		okTy := cur.Ok
		if (okTy == nil || okTy.Kind == TyUnit || okTy.Kind == TyNever) && next.Ok != nil && next.Ok.Kind != TyUnit && next.Ok.Kind != TyNever {
			okTy = next.Ok
		}
		errTy := cur.Err
		if (errTy == nil || errTy.Kind == TyUnit || errTy.Kind == TyNever) && next.Err != nil && next.Err.Kind != TyUnit && next.Err.Kind != TyNever {
			errTy = next.Err
		}
		return &Type{Kind: TyResult, Ok: okTy, Err: errTy}
	}
	if cur.Kind == TyOption && next.Kind == TyOption {
		elem := cur.Elem
		if (elem == nil || elem.Kind == TyUnit || elem.Kind == TyNever || (isDefaultGenericTy(cur) && !isDefaultGenericTy(next))) && next.Elem != nil && next.Elem.Kind != TyUnit && next.Elem.Kind != TyNever {
			// `return None;` (the Option<i32> placeholder) then `Some(x)`.
			elem = next.Elem
		}
		return &Type{Kind: TyOption, Elem: elem}
	}
	if r := refineMergedType(cur, next); r != nil {
		return r
	}
	return cur
}

func (fb *fnBuilder) lowerInlineClosureBody(cl *syntax.ClosureExpr, want *Type) Operand {
	if !exprHasClosureReturn(cl.Body) {
		return fb.lowerTail(cl.Body, want)
	}
	var retTy *Type
	if cl.Ret != nil {
		retTy = fb.l.resolveType(cl.Ret, fb.mod, fb.selfTy, fb.tyArgs)
	}
	if retTy == nil {
		// `x.and_then(|l| Some((l, t?))).and_then(..)`: the chain's wanted type
		// belongs to the last adapter; a body whose type is evident (here
		// Option<(usize, usize)>) types the closure.
		if st := completeOrNil(fb.syntacticExprType(cl.Body)); st != nil && st.Kind != TyUnit && st.Kind != TyNever {
			retTy = st
		}
	}
	if retTy == nil && want != nil && want.Kind != TyUnit && want.Kind != TyNever {
		retTy = want
	}
	initTy := retTy
	if initTy == nil {
		initTy = UnitTy
	}
	retPlace := fb.newTemp(initTy)
	retBB := fb.newBlock()
	ct := &closureReturnTarget{
		retPlace:   retPlace,
		retBB:      retBB,
		retTy:      retTy,
		scopeDepth: len(fb.scopes),
	}
	fb.closureRets = append(fb.closureRets, ct)
	res := fb.lowerTail(cl.Body, ct.retTy)
	fb.closureRets = fb.closureRets[:len(fb.closureRets)-1]
	if !fb.isTerminated() {
		fb.emitClosureReturnVal(ct, res)
		fb.terminate(Terminator{Kind: TermGoto, Target: retBB})
	}
	if ct.retTy != nil && len(ct.retPatches) > 0 {
		fb.patchClosureRetType(ct, ct.retTy)
	}
	fb.cur = retBB
	return Operand{Kind: OpCopy, Place: ct.retPlace}
}

func (fb *fnBuilder) emitClosureReturnVal(ct *closureReturnTarget, v Operand) {
	if v.Type() != nil && v.Type().Kind != TyNever {
		merged := mergeClosureRetTypes(ct.retTy, v.Type())
		if ct.retTy != nil && v.Type() != nil && ct.retTy.Kind == TyEnum && TypeEq(merged, ct.retTy) {
			if e := fb.l.refineMergedEnum(ct.retTy, v.Type()); e != nil {
				merged = e
			}
		}
		if merged != nil {
			ct.retTy = merged
			ct.retPlace.Type = merged
			fb.fn.Locals[ct.retPlace.Local].Type = merged
		}
	}
	if ct.retTy != nil {
		v = fb.coerce(v, ct.retTy)
	}
	bb := fb.fn.Blocks[fb.cur]
	// Track if `v` came directly from an intrinsic temp (e.g. result_err / result_ok / option_none)
	// so we can patch its type if a later return refines Result<Ok, Err> / Option<T>.
	srcIdx := -1
	var srcLocal LocalID
	hasSrc := false
	if v.Kind == OpCopy && len(v.Place.Projs) == 0 && len(bb.Stmts) > 0 {
		lastIdx := len(bb.Stmts) - 1
		last := &bb.Stmts[lastIdx]
		if last.Kind == StmtAssign && last.Place.Local == v.Place.Local && (last.Rvalue.Kind == RvIntrinsic &&
			(last.Rvalue.Intrinsic == "result_ok" || last.Rvalue.Intrinsic == "result_err" || last.Rvalue.Intrinsic == "option_some" || last.Rvalue.Intrinsic == "option_none") ||
			last.Rvalue.Kind == RvAggregate && last.Rvalue.AggKind == AggEnum) {
			srcIdx = lastIdx
			srcLocal = v.Place.Local
			hasSrc = true
		}
	}
	fb.emitAssign(ct.retPlace, Rvalue{Kind: RvUse, Left: v, Type: ct.retPlace.Type})
	assignIdx := len(fb.fn.Blocks[fb.cur].Stmts) - 1
	ct.retPatches = append(ct.retPatches, closureRetPatch{
		blockID:   fb.cur,
		assignIdx: assignIdx,
		srcIdx:    srcIdx,
		srcLocal:  srcLocal,
		hasSrc:    hasSrc,
	})
}

func (fb *fnBuilder) patchClosureRetType(ct *closureReturnTarget, finalTy *Type) {
	ct.retPlace.Type = finalTy
	fb.fn.Locals[ct.retPlace.Local].Type = finalTy
	for _, p := range ct.retPatches {
		bb := fb.fn.Blocks[p.blockID]
		if p.assignIdx >= 0 && p.assignIdx < len(bb.Stmts) {
			st := &bb.Stmts[p.assignIdx]
			st.Place.Type = finalTy
			st.Rvalue.Type = finalTy
			if p.hasSrc && st.Rvalue.Kind == RvUse && st.Rvalue.Left.Kind == OpCopy {
				st.Rvalue.Left.Place.Type = finalTy
			}
		}
		if p.hasSrc && p.srcIdx >= 0 && p.srcIdx < len(bb.Stmts) {
			fb.fn.Locals[p.srcLocal].Type = finalTy
			st := &bb.Stmts[p.srcIdx]
			st.Place.Type = finalTy
			st.Rvalue.Type = finalTy
			if st.Rvalue.Kind == RvAggregate && st.Rvalue.AggKind == AggEnum && finalTy.Kind == TyEnum {
				// `return Either::Right(v)` before R's partner is known.
				st.Rvalue.AggName = finalTy.Name
				fb.retypeNoneFields(bb, p.srcIdx, finalTy)
			}
		}
	}
	fb.retypePartialInstances(finalTy)
}

// retypePartialInstances retypes the locals of the function being built
// whose type is an instance of one of final's enums (final or an enum
// argument of it, recursively) built before some of its type arguments were
// known (a nil argument): tokio's select! returns `Ready(Out::_0(v))`,
// `Ready(Out::_1(()))` and a tail `if p { Pending } else { Ready(Out::Disabled) }`
// from one closure, each a partial `Out`, all of them the final `Out<i32, ()>`.
func (fb *fnBuilder) retypePartialInstances(final *Type) {
	var targets []*Type
	var collect func(t *Type, depth int)
	collect = func(t *Type, depth int) {
		if t == nil || t.Kind != TyEnum || depth > 4 {
			return
		}
		targets = append(targets, t)
		for _, a := range fb.l.enumSubs[t.Name] {
			collect(a, depth+1)
		}
	}
	collect(final, 0)
	if len(targets) == 0 {
		return
	}
	retyped := map[LocalID]*Type{}
	for id := range fb.fn.Locals {
		lt := fb.fn.Locals[id].Type
		for _, c := range targets {
			if fb.l.partialInstanceOf(lt, c, 0) {
				fb.fn.Locals[id].Type = c
				retyped[LocalID(id)] = c
				break
			}
		}
	}
	if len(retyped) == 0 {
		return
	}
	for _, bb := range fb.fn.Blocks {
		for si := range bb.Stmts {
			st := &bb.Stmts[si]
			c, ok := retyped[st.Place.Local]
			if !ok || st.Kind != StmtAssign || len(st.Place.Projs) != 0 {
				continue
			}
			st.Place.Type = c
			st.Rvalue.Type = c
			if st.Rvalue.Kind == RvAggregate && st.Rvalue.AggKind == AggEnum {
				st.Rvalue.AggName = c.Name
			}
		}
	}
}

// partialInstanceOf reports whether t is a different instance of c's enum
// whose type arguments are c's except for some that are still nil (or are
// themselves partial instances of c's).
func (l *lowerer) partialInstanceOf(t, c *Type, depth int) bool {
	if t == nil || c == nil || t.Kind != TyEnum || c.Kind != TyEnum || t.Name == c.Name || depth > 4 {
		return false
	}
	td := l.enumDefs[c.Name]
	if td == nil || l.enumDefs[t.Name] != td || len(td.Generics) == 0 {
		return false
	}
	st, sc := l.enumSubs[t.Name], l.enumSubs[c.Name]
	for _, g := range td.Generics {
		a, b := st[g], sc[g]
		switch {
		case a == nil:
		case b == nil:
			return false
		case TypeEq(a, b):
		case l.partialInstanceOf(a, b, depth+1):
		default:
			return false
		}
	}
	return true
}

// retypeNoneFields gives the payload operands of the enum aggregate at
// bb.Stmts[idx] that are bare `None` temps (`option_none` built earlier in
// bb) the variant's field type in final: `return Ready(None)` before a later
// `Ready(Some(out))` fixes T (tokio's current_thread block_on).
func (fb *fnBuilder) retypeNoneFields(bb *BasicBlock, idx int, final *Type) {
	ed := fb.l.enumMap[final.Name]
	agg := bb.Stmts[idx].Rvalue
	if ed == nil || agg.VariantIdx < 0 || agg.VariantIdx >= len(ed.Variants) {
		return
	}
	fields := ed.Variants[agg.VariantIdx].Fields
	for i, op := range agg.Elems {
		if i >= len(fields) || op.Kind != OpCopy || len(op.Place.Projs) != 0 {
			continue
		}
		ft := fields[i].Type
		if ft == nil || TypeEq(op.Place.Type, ft) {
			continue
		}
		if ft.Kind == TyResult {
			// `return Ready(o.err().map(Result::Err).unwrap())` before the
			// `Ready(Ok((a, b)))` that fixes the Ok type (tokio's
			// try_join!): the temps the value went through take it too.
			if fb.retypeLocalDeep(op.Place.Local, ft, 0) {
				bb.Stmts[idx].Rvalue.Elems[i].Place.Type = ft
			}
			continue
		}
		if ft.Kind != TyOption && ft.Kind != TyEnum {
			continue
		}
		for j := idx - 1; j >= 0; j-- {
			s := &bb.Stmts[j]
			if s.Kind != StmtAssign || s.Place.Local != op.Place.Local || len(s.Place.Projs) != 0 {
				continue
			}
			retype := func() {
				fb.fn.Locals[op.Place.Local].Type = ft
				s.Place.Type = ft
				s.Rvalue.Type = ft
				bb.Stmts[idx].Rvalue.Elems[i].Place.Type = ft
			}
			switch {
			case ft.Kind == TyOption && s.Rvalue.Kind == RvIntrinsic && s.Rvalue.Intrinsic == "option_none":
				retype()
			case ft.Kind == TyEnum && s.Rvalue.Kind == RvAggregate && s.Rvalue.AggKind == AggEnum && s.Rvalue.AggName != ft.Name &&
				fb.l.enumDefs[s.Rvalue.AggName] != nil && fb.l.enumDefs[s.Rvalue.AggName] == fb.l.enumDefs[ft.Name]:
				// `Ready(Out::_0(v))` built while Out's other argument was
				// open (tokio's select!): the inner instance is the final one.
				retype()
				s.Rvalue.AggName = ft.Name
				fb.retypeNoneFields(bb, j, ft)
			}
			break
		}
	}
}

// retypeLocalDeep gives local id type t when t refines its current type
// (a `()` Ok / Option payload placeholder filled in), along with every
// statement assigning it and, through option_unwrap / option_some /
// result_ok / result_err / plain copies, the temps its value came from.
func (fb *fnBuilder) retypeLocalDeep(id LocalID, t *Type, depth int) bool {
	if depth > 8 || int(id) >= len(fb.fn.Locals) || t == nil {
		return false
	}
	old := fb.fn.Locals[id].Type
	if TypeEq(old, t) {
		return true
	}
	if old == nil || old.Kind != t.Kind || !TypeEq(fb.refineMerged(old, t), t) {
		return false
	}
	fb.fn.Locals[id].Type = t
	src := func(op Operand, want *Type) {
		if op.Kind == OpCopy && len(op.Place.Projs) == 0 && want != nil {
			fb.retypeLocalDeep(op.Place.Local, want, depth+1)
		}
	}
	for _, bb := range fb.fn.Blocks {
		for si := range bb.Stmts {
			st := &bb.Stmts[si]
			if st.Kind != StmtAssign || st.Place.Local != id || len(st.Place.Projs) != 0 {
				continue
			}
			st.Place.Type = t
			st.Rvalue.Type = t
			rv := &st.Rvalue
			switch {
			case rv.Kind == RvUse:
				src(rv.Left, t)
				if rv.Left.Kind == OpCopy && len(rv.Left.Place.Projs) == 0 {
					rv.Left.Place.Type = fb.fn.Locals[rv.Left.Place.Local].Type
				}
			case rv.Kind == RvIntrinsic && len(rv.Elems) > 0:
				switch rv.Intrinsic {
				case "option_unwrap", "option_expect":
					src(rv.Elems[0], &Type{Kind: TyOption, Elem: t})
				case "option_some":
					if t.Kind == TyOption {
						src(rv.Elems[0], t.Elem)
					}
				case "result_ok":
					if t.Kind == TyResult {
						src(rv.Elems[0], t.Ok)
					}
				case "result_err":
					if t.Kind == TyResult {
						src(rv.Elems[0], t.Err)
					}
				}
				for k := range rv.Elems {
					if op := rv.Elems[k]; op.Kind == OpCopy && len(op.Place.Projs) == 0 {
						rv.Elems[k].Place.Type = fb.fn.Locals[op.Place.Local].Type
					}
				}
			}
		}
	}
	return true
}

// sliceToVec builds a Vec from an array or slice operand v (place vp): an
// owned array's elements move into the Vec; a borrowed slice's elements are
// cloned (bitwise for Copy-like types, the Vec clone fn otherwise).
func (fb *fnBuilder) sliceToVec(v Operand, vp Place) Operand {
	sl := fb.placeAsSlice(vp, false)
	vt := &Type{Kind: TyVec, Elem: vp.Type.Elem}
	tmp := fb.newTemp(vt)
	fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_to_vec", Elems: []Operand{sl}, Type: vt})
	if vp.Type.Kind == TyArray {
		fb.markMoved(v)
		return Operand{Kind: OpCopy, Place: tmp}
	}
	if !fb.l.needsDrop(vt.Elem) {
		return Operand{Kind: OpCopy, Place: tmp}
	}
	// The bitwise copy only views the borrowed elements: clone it, then
	// free just its buffer.
	if fb.noDropLocals == nil {
		fb.noDropLocals = map[LocalID]bool{}
	}
	fb.noDropLocals[tmp.Local] = true
	out := fb.newTemp(vt)
	nextBB := fb.newBlock()
	fb.terminate(Terminator{Kind: TermCall, Callee: fb.l.ensureCloneFn(vt), Args: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(tmp, false)}}, Dest: &out, Next: nextBB})
	fb.cur = nextBB
	fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_free_buffer", Elems: []Operand{{Kind: OpCopy, Place: tmp}}, Type: UnitTy})
	return Operand{Kind: OpCopy, Place: out}
}

func (fb *fnBuilder) tryLowerStdCall(p *syntax.Path, args []syntax.Expr, want *Type, pos syntax.Pos) (Operand, bool) {
	if p == nil || len(p.Segments) == 0 {
		return Operand{}, false
	}
	if len(p.Segments) == 1 {
		nm := p.Segments[0].Name
		if (nm == "from_ref" || nm == "from_mut") && len(args) == 1 {
			return fb.lowerSliceFromRef(args[0], nm == "from_mut", want), true
		}
		if nm == "alloc" && len(args) == 1 {
			szP := fb.layoutArgSize(args[0])
			pt := &Type{Kind: TyPtr, Elem: U8Ty, Mut: true}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "alloc_alloc", Elems: []Operand{{Kind: OpCopy, Place: szP}}, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if nm == "alloc_zeroed" && len(args) == 1 {
			szP := fb.layoutArgSize(args[0])
			pt := &Type{Kind: TyPtr, Elem: U8Ty, Mut: true}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "alloc_zeroed", Elems: []Operand{{Kind: OpCopy, Place: szP}}, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if nm == "realloc" && len(args) == 3 {
			ptrOp := fb.coerce(fb.lowerExpr(args[0], &Type{Kind: TyPtr, Elem: U8Ty, Mut: true}), &Type{Kind: TyPtr, Elem: U8Ty, Mut: true})
			_ = fb.lowerExpr(args[1], fb.layoutTy())
			newSz := fb.coerce(fb.lowerExpr(args[2], UsizeTy), UsizeTy)
			pt := &Type{Kind: TyPtr, Elem: U8Ty, Mut: true}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "alloc_realloc", Elems: []Operand{ptrOp, newSz}, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if nm == "dealloc" && len(args) == 2 {
			ptrOp := fb.coerce(fb.lowerExpr(args[0], &Type{Kind: TyPtr, Elem: U8Ty, Mut: true}), &Type{Kind: TyPtr, Elem: U8Ty, Mut: true})
			_ = fb.lowerExpr(args[1], fb.layoutTy())
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "alloc_dealloc", Elems: []Operand{ptrOp}, Type: UnitTy})
			return fb.unitOp(), true
		}
		// `use std::sync::mpsc::channel; channel()` (or a renamed `use
		// core::mem::size_of as s; s::<T>()`): lower as the full path the
		// import names (turbofish args stay on the last segment).
		if ip := fb.mod.ImportPath(nm); len(ip) >= 2 && (ip[0] == "std" || ip[0] == "core" || ip[0] == "alloc") {
			q := &syntax.Path{Pos: p.Pos, Global: true}
			for _, s := range ip[:len(ip)-1] {
				q.Segments = append(q.Segments, syntax.PathSegment{Name: s, Pos: p.Segments[0].Pos})
			}
			lastSeg := p.Segments[0]
			lastSeg.Name = ip[len(ip)-1]
			q.Segments = append(q.Segments, lastSeg)
			return fb.tryLowerStdCall(q, args, want, pos)
		}
		// `{ use std::mem::*; swap(&mut x, &mut y); }`: a glob import of a
		// std module; the name resolves to that module's native fn.
		if np := fb.l.cp.NativeFnPath(p, fb.mod); strings.HasPrefix(np, "std::") || strings.HasPrefix(np, "core::") {
			q := &syntax.Path{Pos: p.Pos, Global: true}
			segs := strings.Split(np, "::")
			for _, s := range segs[:len(segs)-1] {
				q.Segments = append(q.Segments, syntax.PathSegment{Name: s, Pos: p.Segments[0].Pos})
			}
			lastSeg := p.Segments[0]
			lastSeg.Name = segs[len(segs)-1]
			q.Segments = append(q.Segments, lastSeg)
			return fb.tryLowerStdCall(q, args, want, pos)
		}
		return Operand{}, false
	}
	// A path naming a function of a non-std crate is that function, even
	// when its last segments read like std (`crossbeam_utils::thread::scope`
	// imported as `thread`).
	if fd, ok := fb.l.cp.ResolveValue(p, fb.mod).(*interp.FnDef); ok && fd.Mod != nil && fd.Mod.Crate != fb.l.cp.Std {
		return Operand{}, false
	}
	last := p.Segments[len(p.Segments)-1].Name
	prev := p.Segments[len(p.Segments)-2].Name
	if prev == "TypeId" && last == "of" && len(args) == 0 {
		// `TypeId::of::<T>()`: TypeId is a u64, an FNV-64 hash of the
		// monomorphized type (equal exactly for equal types).
		if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && len(ga.Args) == 1 && ga.Args[0].Type != nil {
			if t := fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs); t != nil {
				return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUint, Type: U64Ty, Uint: typeIDOf(t)}}, true
			}
		}
	}
	if prev == "Location" && last == "caller" && len(args) == 0 {
		// `Location::caller()`: the call site, as a `&'static Location`.
		// Inside a #[track_caller] fn this is the location its caller saved.
		lt := fb.l.locationTy()
		loc := fb.newTemp(lt)
		fb.emitAssign(loc, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: lt.Name, Elems: fb.callerLocOps(pos), Type: lt})
		bt := &Type{Kind: TyBox, Elem: lt}
		bx := fb.newTemp(bt)
		fb.emitAssign(bx, Rvalue{Kind: RvIntrinsic, Intrinsic: "box_new", Elems: []Operand{{Kind: OpCopy, Place: loc}}, Type: bt})
		rt := &Type{Kind: TyRef, Elem: lt}
		ref := fb.newTemp(rt)
		fb.emitAssign(ref, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: bx}, CastTy: rt, Type: rt})
		return Operand{Kind: OpCopy, Place: ref}, true
	}
	if prev == "panic" && (last == "resume_unwind" || last == "panic_any") && len(args) == 1 {
		// Unwinding is not modelled natively: the payload's panic ends the
		// process with exit 101, as an uncaught panic does.
		_ = fb.lowerExpr(args[0], nil)
		fb.terminate(Terminator{Kind: TermPanic, PanicMsg: fb.strOp("Box<dyn Any>")})
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}, true
	}
	if prev == "panic" && last == "catch_unwind" && len(args) == 1 {
		// Native panics abort the process (exit 101, as an uncaught
		// panic), so a call that returns is always Ok.
		f := unwrapParens(args[0])
		if ce, ok := f.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
			if fp, ok2 := unwrapParens(ce.Fn).(*syntax.PathExpr); ok2 && len(fp.Path.Segments) > 0 && fp.Path.Segments[len(fp.Path.Segments)-1].Name == "AssertUnwindSafe" {
				f = ce.Args[0]
			}
		}
		var okWant *Type
		errTy := StringTy
		if want != nil && want.Kind == TyResult {
			okWant, errTy = want.Ok, want.Err
		}
		v := fb.lowerExpr(&syntax.CallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Fn: f}, okWant)
		if fb.termSet(fb.cur) {
			return v, true
		}
		okTy := v.Type()
		if okTy == nil {
			okTy = UnitTy
		}
		rt := &Type{Kind: TyResult, Ok: okTy, Err: errTy}
		res := fb.newTemp(rt)
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{v}, Type: rt})
		return Operand{Kind: OpCopy, Place: res}, true
	}
	// A type segment naming a user crate's struct / enum / union (hashbrown's
	// `HashMap::new()`, a local `struct Cell`) is never a std call, whatever
	// its name.
	if p.QSelf == nil && prev != "Self" && primTypeByName(prev) == nil && (fb.tyArgs == nil || fb.tyArgs[prev] == nil || len(p.Segments) > 2) {
		tpath := &syntax.Path{Global: p.Global, Segments: p.Segments[:len(p.Segments)-1]}
		if td, ok := fb.l.cp.ResolveType(tpath, fb.mod).(*interp.TypeDef); ok && td.Mod != nil && td.Mod.Crate != nil && td.Mod.Crate != fb.l.cp.Std &&
			(td.Kind == interp.TDStruct || td.Kind == interp.TDEnum || td.Kind == interp.TDUnion) {
			return Operand{}, false
		}
	}
	// `Pin<P>` is P in MIR: its constructors and `into_inner` are the
	// pointer itself, and `Box::pin(x)` is `Box::new(x)`.
	if prev == "Pin" && len(args) == 1 && (last == "new" || last == "new_unchecked" || last == "into_inner" || last == "into_inner_unchecked") {
		return fb.lowerExpr(args[0], want), true
	}
	if prev == "Box" && last == "pin" && len(args) == 1 {
		// The checker does not type `Box::pin(..)`; the boxed value's own
		// type is the element (a generic enum literal needs it).
		if want == nil || want.Kind != TyBox {
			if et := fb.l.inferredExpr(fb.def, args[0], fb.tyArgs); et != nil {
				want = &Type{Kind: TyBox, Elem: et}
			}
		}
		np := &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: append(append([]syntax.PathSegment{}, p.Segments[:len(p.Segments)-1]...), syntax.PathSegment{Name: "new", Pos: p.Segments[len(p.Segments)-1].Pos})}
		return fb.lowerCall(&syntax.CallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Fn: &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: pos}, Path: np}, Args: args}, want), true
	}
	// Resolve type aliases / generic type params / Self pointing to primitives or std containers
	// (e.g. `type Chunk = usize; Chunk::from_le_bytes(...)`, `type MapImpl = BTreeMap<...>; MapImpl::new()`).
	if primTypeByName(prev) == nil && prev != "Vec" && prev != "String" && prev != "Box" && prev != "Option" && prev != "Result" && prev != "HashMap" && prev != "BTreeMap" && prev != "HashSet" && prev != "BTreeSet" {
		var resolved *Type
		if prev == "Self" && fb.selfTy != nil {
			resolved = fb.selfTy
		} else if len(p.Segments) == 2 && fb.tyArgs != nil && fb.tyArgs[prev] != nil {
			resolved = fb.tyArgs[prev]
		} else {
			tpath := &syntax.Path{Segments: p.Segments[:len(p.Segments)-1]}
			if ent := fb.l.cp.ResolveType(tpath, fb.mod); ent != nil {
				if ta, isTA := ent.(*interp.TypeAlias); isTA && ta.Item != nil {
					resolved = fb.l.resolveType(ta.Item.Type, ta.Mod, fb.selfTy, fb.tyArgs)
				}
			}
		}
		if resolved != nil {
			if resolved.IsNumeric() {
				prev = resolved.String()
			} else if resolved.Kind == TyVec {
				prev = "Vec"
				if resolved.Heap {
					prev = "BinaryHeap"
				} else if resolved.Deque {
					prev = "VecDeque"
				}
			} else if resolved.Kind == TyString {
				prev = "String"
			} else if resolved.Kind == TyHashMap {
				prev = "HashMap"
			} else if resolved.Kind == TyHashSet {
				prev = "HashSet"
			} else if resolved.Kind == TyAtomic && resolved.Elem != nil {
				// `type AtomicIndex = AtomicU64; AtomicIndex::new(0)`.
				switch {
				case resolved.Elem.Kind == TyBool:
					prev = "AtomicBool"
				case resolved.Elem.Kind == TyPtr:
					prev = "AtomicPtr"
				case resolved.Elem.IsInt():
					n := resolved.Elem.String()
					prev = "Atomic" + strings.ToUpper(n[:1]) + n[1:]
				}
			}
		}
	}

	if prev == "VecDeque" || prev == "LinkedList" || prev == "BinaryHeap" {
		// These collections' constructors are Vec's (same layout), retyped; a
		// BinaryHeap built from items is heapified.
		vw := want
		if vw != nil && vw.Kind == TyVec {
			c := *vw
			c.Deque, c.Heap = false, false
			vw = &c
		}
		q := *p
		n := len(p.Segments)
		q.Segments = append(append([]syntax.PathSegment{}, p.Segments[:n-2]...), syntax.PathSegment{Name: "Vec", Args: p.Segments[n-2].Args, Pos: p.Segments[n-2].Pos}, p.Segments[n-1])
		if op, ok := fb.tryLowerStdCall(&q, args, vw, pos); ok {
			if prev == "BinaryHeap" {
				r := fb.retypeVecKind(op, false, true)
				if last == "from" || last == "from_iter" {
					r = fb.heapRebuild(r)
				}
				return r, true
			}
			return fb.retypeVec(op, true), true
		}
		return Operand{}, false
	}
	switch prev {
	case "IsTerminal":
		// `std::io::IsTerminal::is_terminal(x)`: the std trait, never a user
		// trait of the same name (is_terminal_polyfill delegates to it).
		if last == "is_terminal" && len(args) == 1 {
			p := fb.derefRefsAndGuards(fb.toPlace(fb.lowerExpr(args[0], nil)))
			return fb.lowerIsTerminal(p)
		}
	case "arch":
		// prelude core::arch::x86_64 is built on these two natives.
		switch {
		case last == "__gorust_cpuid" && len(args) == 2:
			tt := &Type{Kind: TyTuple, Elems: []*Type{U32Ty, U32Ty, U32Ty, U32Ty}}
			tmp := fb.newTemp(tt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "arch_cpuid", Elems: []Operand{fb.coerce(fb.lowerExpr(args[0], U32Ty), U32Ty), fb.coerce(fb.lowerExpr(args[1], U32Ty), U32Ty)}, Type: tt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case last == "__gorust_xgetbv" && len(args) == 1:
			tmp := fb.newTemp(U64Ty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "arch_xgetbv", Elems: []Operand{fb.coerce(fb.lowerExpr(args[0], U32Ty), U32Ty)}, Type: U64Ty})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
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
		case "from":
			if len(args) == 1 {
				var fromHint *Type
				if want != nil && want.Kind == TyVec && want.Elem != nil {
					// `BinaryHeap::<i64>::from(vec![1, 2])`: the literals are i64.
					fromHint = &Type{Kind: TyVec, Elem: want.Elem}
				}
				v := fb.lowerExpr(args[0], fromHint)
				vp := fb.toPlace(v)
				if vp.Type != nil && vp.Type.Kind == TyVec {
					fb.markMoved(v)
					tmp := fb.newTemp(vp.Type)
					fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: v, Type: vp.Type})
					return Operand{Kind: OpCopy, Place: tmp}, true
				}
				if vp.Type != nil && (vp.Type.Kind == TySlice || vp.Type.Kind == TyArray || vp.Type.Kind == TyStr) {
					if vp.Type.Kind == TyStr {
						vt2 := &Type{Kind: TyVec, Elem: U8Ty}
						tmp := fb.newTemp(vt2)
						fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_to_vec_u8", Elems: []Operand{v}, Type: vt2})
						return Operand{Kind: OpCopy, Place: tmp}, true
					}
					return fb.sliceToVec(v, vp), true
				}
				if vp.Type != nil && vp.Type.Kind == TyString {
					vt2 := &Type{Kind: TyVec, Elem: U8Ty}
					tmp := fb.newTemp(vt2)
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_into_bytes", Elems: []Operand{v}, Type: vt2})
					fb.markMoved(v)
					return Operand{Kind: OpCopy, Place: tmp}, true
				}
			}
		case "clone":
			if len(args) == 1 {
				v := fb.lowerExpr(args[0], nil)
				vp := fb.toPlace(v)
				for vp.Type != nil && (vp.Type.Kind == TyRef || vp.Type.Kind == TyRc || vp.Type.Kind == TyBox) {
					vp = fb.derefPlace(vp)
				}
				if vp.Type != nil && vp.Type.Kind == TyVec {
					refV := fb.refOfPlace(vp, false)
					cfn := fb.l.ensureCloneFn(vp.Type)
					tmp := fb.newTemp(vp.Type)
					nextBB := fb.newBlock()
					fb.terminate(Terminator{Kind: TermCall, Callee: cfn, Args: []Operand{{Kind: OpCopy, Place: refV}}, Dest: &tmp, Next: nextBB})
					fb.cur = nextBB
					return Operand{Kind: OpCopy, Place: tmp}, true
				}
				return fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: args[0], Method: "clone"}, want), true
			}
		case "from_iter":
			if len(args) == 1 {
				if col, ok := fb.lowerChainedCollect(args[0], want, pos); ok {
					return col, true
				}
				it := fb.toPlace(fb.lowerExpr(args[0], nil))
				if it.Type != nil && it.Type.Kind == TyVec {
					return Operand{Kind: OpCopy, Place: it}, true
				}
				if it.Type != nil && (it.Type.Kind == TySlice || it.Type.Kind == TyArray) {
					return fb.sliceToVec(Operand{Kind: OpCopy, Place: it}, it), true
				}
				if col, ok := fb.lowerCustomIterCollect(it, nil, want, pos); ok {
					return col, true
				}
				return Operand{Kind: OpCopy, Place: it}, true
			}
		case "from_raw_parts":
			if len(args) == 3 {
				ptr := fb.lowerExpr(args[0], nil)
				length := fb.coerce(fb.lowerExpr(args[1], UsizeTy), UsizeTy)
				capOp := fb.coerce(fb.lowerExpr(args[2], UsizeTy), UsizeTy)
				elemT := U8Ty
				if ptr.Type() != nil && ptr.Type().Kind == TyPtr && ptr.Type().Elem != nil {
					elemT = ptr.Type().Elem
				} else if want != nil && want.Kind == TyVec && want.Elem != nil {
					elemT = want.Elem
				}
				vt := &Type{Kind: TyVec, Elem: elemT}
				tmp := fb.newTemp(vt)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_from_raw_parts", Elems: []Operand{ptr, length, capOp}, Type: vt})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		}
		// `Vec::push(&mut v, x)` / `Vec::len(&v)`: methods called as functions.
		if len(args) >= 1 {
			if _, isRef := unwrapParens(args[0]).(*syntax.RefExpr); isRef {
				return fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: args[0], Method: last, Args: args[1:]}, want), true
			}
		}

	case "CStr":
		// `CStr::from_ptr(p)`: MIR models CStr as str, the bytes up to the NUL.
		if last == "from_ptr" && len(args) == 1 {
			p := fb.coerce(fb.lowerExpr(args[0], nil), &Type{Kind: TyPtr, Elem: I8Ty})
			tmp := fb.newTemp(StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "cstr_from_ptr", Elems: []Operand{p}, Type: StrTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "CString":
		if last == "new" && len(args) == 1 {
			v := fb.lowerExpr(args[0], nil)
			if v.Type() != nil && v.Type().Kind == TyRef {
				v = Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(v))}
			}
			rt := &Type{Kind: TyResult, Ok: StringTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "cstring_new", Elems: []Operand{v}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "String":
		switch last {
		case "clone":
			if len(args) == 1 {
				v := fb.lowerExpr(args[0], nil)
				vp := fb.toPlace(v)
				for vp.Type != nil && (vp.Type.Kind == TyRef || vp.Type.Kind == TyRc || vp.Type.Kind == TyBox) {
					vp = fb.derefPlace(vp)
				}
				if vp.Type != nil && vp.Type.Kind == TyVec {
					refV := fb.refOfPlace(vp, false)
					cfn := fb.l.ensureCloneFn(vp.Type)
					tmp := fb.newTemp(vp.Type)
					nextBB := fb.newBlock()
					fb.terminate(Terminator{Kind: TermCall, Callee: cfn, Args: []Operand{{Kind: OpCopy, Place: refV}}, Dest: &tmp, Next: nextBB})
					fb.cur = nextBB
					return Operand{Kind: OpCopy, Place: tmp}, true
				}
				return fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: args[0], Method: "clone"}, want), true
			}
		case "as_str", "as_ref":
			if len(args) == 1 {
				s := fb.lowerExpr(args[0], nil)
				if want != nil && want.Kind == TySlice && want.Elem != nil && want.Elem.Kind == TyU8 {
					st := &Type{Kind: TySlice, Elem: U8Ty}
					tmp := fb.newTemp(st)
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_as_bytes", Elems: []Operand{fb.coerce(s, StrTy)}, Type: st})
					return Operand{Kind: OpCopy, Place: tmp}, true
				}
				return fb.coerce(s, StrTy), true
			}
		case "new":
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "from_iter":
			if len(args) == 1 {
				it := &syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: args[0], Method: "into_iter"}
				return fb.lowerExpr(&syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: it, Method: "collect"}, StringTy), true
			}
		case "with_capacity":
			c := fb.coerce(fb.lowerExpr(args[0], UsizeTy), UsizeTy)
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_with_capacity", Elems: []Operand{c}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "from":
			a := fb.lowerExpr(args[0], StrTy)
			tmp := fb.newTemp(StringTy)
			if a.Type() != nil && a.Type().Kind == TyChar {
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(tmp, true)}, a}, Type: UnitTy})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
			s := fb.coerce(a, StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{s}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "from_utf8":
			v := fb.lowerExpr(args[0], &Type{Kind: TyVec, Elem: U8Ty})
			rt := &Type{Kind: TyResult, Ok: StringTy, Err: fb.l.stdErrorType("FromUtf8Error")}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_utf8", Elems: []Operand{v}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "from_utf8_unchecked":
			v := fb.lowerExpr(args[0], &Type{Kind: TyVec, Elem: U8Ty})
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_utf8_unchecked", Elems: []Operand{v}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "from_utf8_lossy":
			sl := fb.coerce(fb.lowerExpr(args[0], &Type{Kind: TySlice, Elem: U8Ty}), &Type{Kind: TySlice, Elem: U8Ty})
			if want != nil && want.Kind == TyString {
				tmp := fb.newTemp(StringTy)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_utf8_lossy", Elems: []Operand{sl}, Type: StringTy})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
			// Return Cow<'_, str> (Borrowed if valid UTF-8, Owned otherwise)
			cowPath := &syntax.Path{Segments: []syntax.PathSegment{{Name: "std"}, {Name: "borrow"}, {Name: "Cow"}}}
			if ent := fb.l.cp.ResolveType(cowPath, fb.mod); ent != nil {
				if td, ok := ent.(*interp.TypeDef); ok && td.Kind == interp.TDEnum {
					cowTy := fb.l.instantiateTypeDef(td, []*Type{StrTy})
					rt := &Type{Kind: TyResult, Ok: StrTy, Err: StringTy}
					chk := fb.newTemp(rt)
					fb.emitAssign(chk, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_from_utf8", Elems: []Operand{sl}, Type: rt})
					out := fb.newTemp(cowTy)
					disc := fb.newTemp(I32Ty)
					fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: chk, Type: I32Ty})
					okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
					fb.cur = okBB
					sVal := Place{Local: chk.Local, Projs: []Projection{{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: StrTy}}, Type: StrTy}
					fb.emitAssign(out, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: cowTy.Name, VariantIdx: 0, Elems: []Operand{{Kind: OpCopy, Place: sVal}}, Type: cowTy})
					fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
					fb.cur = errBB
					owned := fb.newTemp(StringTy)
					fb.emitAssign(owned, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_utf8_lossy", Elems: []Operand{sl}, Type: StringTy})
					fb.emitAssign(out, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: cowTy.Name, VariantIdx: 1, Elems: []Operand{{Kind: OpCopy, Place: owned}}, Type: cowTy})
					fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
					fb.cur = joinBB
					return Operand{Kind: OpCopy, Place: out}, true
				}
			}
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_utf8_unchecked", Elems: []Operand{sl}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "Display", "Debug":
		if last == "fmt" && len(args) == 2 {
			val := fb.lowerExpr(args[0], nil)
			vt := val.Type()
			innerT := vt
			for innerT != nil && innerT.Kind == TyRef {
				innerT = innerT.Elem
			}
			if innerT != nil && (innerT.Kind == TyStruct || innerT.Kind == TyEnum) {
				if fn, st, sub := fb.l.lookupTraitMethod(innerT, prev, "fmt"); fn != nil {
					vp := fb.derefPlaceIfRef(fb.toPlace(val))
					vr := Operand{Kind: OpCopy, Place: fb.refOfPlace(vp, false)}
					return fb.emitUserCall(fn, st, sub, &vr, args[1:], want, pos), true
				}
			}
			fOp := fb.lowerExpr(args[1], FormatterTy)
			fspec := syntax.FmtSpec{WidthArg: -1, Prec: -1, PrecArg: -1}
			if prev == "Debug" {
				fspec.Trait = "?"
			}
			// Deref ref-to-primitive/str/String so format intrinsic gets the value directly
			fv := val
			if fv.Type() != nil && fv.Type().Kind == TyRef && fv.Type().Elem != nil &&
				(fv.Type().Elem.IsNumeric() || fv.Type().Elem.Kind == TyBool || fv.Type().Elem.Kind == TyChar || fv.Type().Elem.Kind == TyStr || fv.Type().Elem.Kind == TyString) {
				fv = Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(fv))}
			}
			st := fb.newTemp(StringTy)
			fb.emitAssign(st, Rvalue{
				Kind:      RvIntrinsic,
				Intrinsic: "format_args",
				Elems:     []Operand{fv},
				FmtPieces: []syntax.FmtPiece{{IsArg: true, Arg: 0, Spec: fspec}},
				Type:      StringTy,
			})
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "fmt_write_str", Elems: []Operand{fOp, {Kind: OpCopy, Place: st}}, Type: UnitTy})
			rt := fb.l.fmtResultTy()
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "PeekMut":
		if last == "pop" && len(args) == 1 {
			if m := fb.heapShimMod(); m != nil {
				if fn, _ := m.Values["heap_peek_pop"].(*interp.FnDef); fn != nil {
					g := fb.toPlace(fb.lowerExpr(args[0], nil))
					return fb.emitUserCallOps(fn, nil, nil, nil, []Operand{{Kind: OpCopy, Place: g}}, want, pos), true
				}
			}
		}

	case "char":
		if last == "from" && len(args) == 1 {
			v := fb.lowerExpr(args[0], U8Ty)
			tmp := fb.newTemp(CharTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: v, CastTy: CharTy, Type: CharTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "from_digit" && len(args) == 2 {
			n := fb.coerce(fb.lowerExpr(args[0], U32Ty), U32Ty)
			r := fb.coerce(fb.lowerExpr(args[1], U32Ty), U32Ty)
			ot := &Type{Kind: TyOption, Elem: CharTy}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "char_from_digit", Elems: []Operand{n, r}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "from_u32_unchecked" && len(args) == 1 {
			v := fb.lowerExpr(args[0], U32Ty)
			tmp := fb.newTemp(CharTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: v, CastTy: CharTy, Type: CharTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "from_digit" && len(args) == 2 {
			return fb.lowerCharFromDigit(args, pos), true
		}
		if last == "from_u32" && len(args) == 1 {
			v := fb.coerce(fb.lowerExpr(args[0], U32Ty), U32Ty)
			ot := &Type{Kind: TyOption, Elem: CharTy}
			res := fb.newTemp(ot)
			// Valid Unicode scalar value: v <= 0x10FFFF && !(0xD800 <= v && v <= 0xDFFF)
			okMax := fb.newTemp(BoolTy)
			fb.emitAssign(okMax, Rvalue{Kind: RvBinary, Op: "<=", Left: v, Right: fb.intOp(0x10FFFF, U32Ty), Type: BoolTy})
			surLo := fb.newTemp(BoolTy)
			fb.emitAssign(surLo, Rvalue{Kind: RvBinary, Op: ">=", Left: v, Right: fb.intOp(0xD800, U32Ty), Type: BoolTy})
			surHi := fb.newTemp(BoolTy)
			fb.emitAssign(surHi, Rvalue{Kind: RvBinary, Op: "<=", Left: v, Right: fb.intOp(0xDFFF, U32Ty), Type: BoolTy})
			isSur := fb.newTemp(BoolTy)
			fb.emitAssign(isSur, Rvalue{Kind: RvBinary, Op: "&", Left: Operand{Kind: OpCopy, Place: surLo}, Right: Operand{Kind: OpCopy, Place: surHi}, Type: BoolTy})
			notSur := fb.newTemp(BoolTy)
			fb.emitAssign(notSur, Rvalue{Kind: RvUnary, Op: "!", Left: Operand{Kind: OpCopy, Place: isSur}, Type: BoolTy})
			valid := fb.newTemp(BoolTy)
			fb.emitAssign(valid, Rvalue{Kind: RvBinary, Op: "&", Left: Operand{Kind: OpCopy, Place: okMax}, Right: Operand{Kind: OpCopy, Place: notSur}, Type: BoolTy})
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: valid}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			cv := fb.newTemp(CharTy)
			fb.emitAssign(cv, Rvalue{Kind: RvCast, Left: v, CastTy: CharTy, Type: CharTy})
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: cv}}, Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}, true
		}

	case "str":
		if (last == "as_str" || last == "as_ref") && len(args) == 1 {
			s := fb.lowerExpr(args[0], nil)
			if want != nil && want.Kind == TySlice && want.Elem != nil && want.Elem.Kind == TyU8 {
				st := &Type{Kind: TySlice, Elem: U8Ty}
				tmp := fb.newTemp(st)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_as_bytes", Elems: []Operand{fb.coerce(s, StrTy)}, Type: st})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
			return fb.coerce(s, StrTy), true
		}
		if last == "from_utf8" && len(args) == 1 {
			sl := fb.coerce(fb.lowerExpr(args[0], &Type{Kind: TySlice, Elem: U8Ty}), &Type{Kind: TySlice, Elem: U8Ty})
			rt := &Type{Kind: TyResult, Ok: StrTy, Err: fb.l.stdErrorType("Utf8Error")}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_from_utf8", Elems: []Operand{sl}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if (last == "from_utf8_unchecked" || last == "from_utf8_unchecked_mut") && len(args) == 1 {
			sl := fb.coerce(fb.lowerExpr(args[0], &Type{Kind: TySlice, Elem: U8Ty}), &Type{Kind: TySlice, Elem: U8Ty})
			tmp := fb.newTemp(StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_from_utf8_unchecked", Elems: []Operand{sl}, Type: StrTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "Self":
		// `Self::from_encoded_bytes_unchecked(b)` in an `impl .. for OsStr`
		// (clap_lex OsStrExt): OsStr is str in MIR.
		if last == "from_encoded_bytes_unchecked" && len(args) == 1 && fb.selfTy != nil && fb.selfTy.Kind == TyStr {
			sl := fb.coerce(fb.lowerExpr(args[0], &Type{Kind: TySlice, Elem: U8Ty}), &Type{Kind: TySlice, Elem: U8Ty})
			tmp := fb.newTemp(StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_from_utf8_unchecked", Elems: []Operand{sl}, Type: StrTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "slice":
		if (last == "from_raw_parts" || last == "from_raw_parts_mut") && len(args) == 2 {
			// `from_raw_parts_mut(p.cast(), n)` wanted as `&mut [U]`: the
			// pointer argument is a `*U` (`cast` takes its target from it).
			var ptrWant *Type
			if want != nil && want.Kind == TySlice && want.Elem != nil {
				ptrWant = &Type{Kind: TyPtr, Elem: want.Elem, Mut: last == "from_raw_parts_mut"}
			}
			ptr := fb.lowerExpr(args[0], ptrWant)
			length := fb.coerce(fb.lowerExpr(args[1], UsizeTy), UsizeTy)
			elemT := U8Ty
			if ptr.Type() != nil && ptr.Type().Kind == TyPtr && ptr.Type().Elem != nil {
				elemT = ptr.Type().Elem
			} else if want != nil && want.Kind == TySlice && want.Elem != nil {
				elemT = want.Elem
			}
			st := &Type{Kind: TySlice, Elem: elemT, Mut: last == "from_raw_parts_mut"}
			tmp := fb.newTemp(st)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_from_raw_parts", Elems: []Operand{ptr, length}, Type: st})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

		if (last == "from_ref" || last == "from_mut") && len(args) == 1 {
			return fb.lowerSliceFromRef(args[0], last == "from_mut", want), true
		}

	case "HashMap", "BTreeMap":
		if last == "from" || last == "from_iter" {
			if op, ok := fb.lowerMapSetFrom(p, TyHashMap, args, want, pos); ok {
				return op, true
			}
		}
		if last == "new" || last == "with_capacity" || last == "default" || last == "with_hasher" || last == "with_capacity_and_hasher" {
			ht := &Type{Kind: TyHashMap, Key: StrTy, Val: I32Ty}
			if want != nil && want.Kind == TyHashMap {
				ht = want
			} else if ga := p.Segments[len(p.Segments)-2].Args; ga != nil && len(ga.Args) >= 2 && ga.Args[0].Type != nil && ga.Args[1].Type != nil && !containsInfer(ga.Args[0].Type) && !containsInfer(ga.Args[1].Type) {
				ht = &Type{Kind: TyHashMap, Key: fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs), Val: fb.l.resolveType(ga.Args[1].Type, fb.mod, fb.selfTy, fb.tyArgs)}
			}
			fb.lowerUnusedHasherArgs(last, args)
			tmp := fb.newTemp(ht)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_new", Type: ht})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "HashSet", "BTreeSet":
		if last == "from" || last == "from_iter" {
			if op, ok := fb.lowerMapSetFrom(p, TyHashSet, args, want, pos); ok {
				return op, true
			}
		}
		if last == "new" || last == "with_capacity" || last == "default" || last == "with_hasher" || last == "with_capacity_and_hasher" {
			st := &Type{Kind: TyHashSet, Elem: I32Ty}
			if want != nil && want.Kind == TyHashSet {
				st = want
			} else if ga := p.Segments[len(p.Segments)-2].Args; ga != nil && len(ga.Args) >= 1 && ga.Args[0].Type != nil && !containsInfer(ga.Args[0].Type) {
				st = &Type{Kind: TyHashSet, Elem: fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)}
			}
			fb.lowerUnusedHasherArgs(last, args)
			tmp := fb.newTemp(st)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_new", Type: st})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "Rc", "Arc":
		switch last {
		case "new":
			var ew *Type
			if want != nil && want.Kind == TyRc {
				ew = want.Elem
			} else if _, isCl := unwrapParens(args[0]).(*syntax.ClosureExpr); isCl && want != nil && want.Kind == TyDynTrait && want.DynRc {
				// `Arc::new(|| "x".into())` wanted as `Arc<dyn Fn() -> String>`
				// (tokio's ThreadNameFn): the closure takes the Fn signature.
				d := *want
				d.DynRc = false
				ew = &d
			}
			v := fb.lowerExpr(args[0], ew)
			rt := &Type{Kind: TyRc, Elem: v.Type()}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_new", Elems: []Operand{v}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "from":
			if want != nil && want.Kind == TyStr && len(args) == 1 {
				return fb.lowerOwnedStrFrom(args[0]), true
			}
			if want != nil && want.Kind == TySlice && len(args) == 1 {
				return fb.lowerOwnedSliceFrom(args[0], want.Elem), true
			}
		case "clone":
			v := fb.lowerExpr(args[0], nil)
			if v.Type() != nil && v.Type().Kind == TyRef && v.Type().Elem != nil && (v.Type().Elem.Kind == TyRc || v.Type().Elem.Kind == TyDynTrait && v.Type().Elem.DynRc || v.Type().Elem.Kind == TyStr) {
				v = fb.coerce(v, v.Type().Elem)
			}
			if v.Type() != nil && v.Type().Kind == TyStr {
				// Rc<str> / Arc<str> (the fat str, uncounted): the clone shares it.
				return v, true
			}
			tmp := fb.newTemp(v.Type())
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_clone", Elems: []Operand{v}, Type: v.Type()})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "as_ptr":
			v := fb.lowerExpr(args[0], nil)
			if v.Type() != nil && v.Type().Kind == TyRef && v.Type().Elem != nil && v.Type().Elem.Kind == TyRc {
				v = fb.coerce(v, v.Type().Elem)
			}
			pt := &Type{Kind: TyPtr, Elem: v.Type().Elem}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_as_ptr", Elems: []Operand{v}, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "from_raw", "increment_strong_count", "decrement_strong_count":
			// The raw pointer is `&box->val` (Rc::as_ptr / into_raw): the box
			// is recovered from it (tokio's Arc-backed RawWaker vtable).
			if len(args) != 1 {
				break
			}
			var ew *Type
			if want != nil && want.Kind == TyRc {
				ew = want.Elem
			} else if ga := p.Segments[len(p.Segments)-2].Args; ga != nil && len(ga.Args) == 1 && ga.Args[0].Type != nil && !containsInfer(ga.Args[0].Type) {
				ew = fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			}
			var pw *Type
			if ew != nil {
				pw = &Type{Kind: TyPtr, Elem: ew}
			}
			ptr := fb.lowerExpr(args[0], pw)
			pt := ptr.Type()
			if pt == nil || (pt.Kind != TyPtr && pt.Kind != TyRef) || pt.Elem == nil {
				break
			}
			if ew == nil {
				ew = pt.Elem
			}
			if ew.Kind == TyDynTrait || ew.Kind == TySlice || ew.Kind == TyStr {
				break
			}
			if pt.Kind != TyPtr || !TypeEq(pt.Elem, ew) {
				pw = &Type{Kind: TyPtr, Elem: ew}
				c := fb.newTemp(pw)
				fb.emitAssign(c, Rvalue{Kind: RvCast, Left: ptr, CastTy: pw})
				ptr = Operand{Kind: OpCopy, Place: c}
			}
			rt := &Type{Kind: TyRc, Elem: ew}
			rc := fb.newTemp(rt)
			fb.emitAssign(rc, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_from_ptr", Elems: []Operand{ptr}, Type: rt})
			switch last {
			case "increment_strong_count":
				// A clone left undropped: the count goes up by one.
				extra := fb.newTemp(rt)
				fb.emitAssign(extra, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_clone", Elems: []Operand{{Kind: OpCopy, Place: rc}}, Type: rt})
				return fb.unitOp(), true
			case "decrement_strong_count":
				fb.emitDropPlace(rc)
				return fb.unitOp(), true
			}
			return Operand{Kind: OpCopy, Place: rc}, true
		case "into_raw":
			// `Arc::into_raw(a)`: the value's address; the count stays.
			if len(args) != 1 {
				break
			}
			v := fb.lowerExpr(args[0], nil)
			if v.Type() == nil || v.Type().Kind != TyRc || v.Type().Elem == nil {
				break
			}
			fb.markMoved(v)
			pt := &Type{Kind: TyPtr, Elem: v.Type().Elem}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_as_ptr", Elems: []Operand{v}, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "strong_count":
			v := fb.lowerExpr(args[0], nil)
			if v.Type() != nil && v.Type().Kind == TyRef && v.Type().Elem != nil && (v.Type().Elem.Kind == TyRc || v.Type().Elem.Kind == TyDynTrait && v.Type().Elem.DynRc) {
				v = fb.coerce(v, v.Type().Elem)
			}
			tmp := fb.newTemp(UsizeTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_strong_count", Elems: []Operand{v}, Type: UsizeTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "ptr_eq":
			a := fb.lowerExpr(args[0], nil)
			b := fb.lowerExpr(args[1], nil)
			if a.Type() != nil && a.Type().Kind == TyRef {
				a = fb.coerce(a, a.Type().Elem)
			}
			if b.Type() != nil && b.Type().Kind == TyRef {
				b = fb.coerce(b, b.Type().Elem)
			}
			tmp := fb.newTemp(BoolTy)
			if at, bt := a.Type(), b.Type(); at != nil && bt != nil && (at.Kind == TyRc || at.Kind == TyWeak) && (bt.Kind == TyRc || bt.Kind == TyWeak) {
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_eq", Elems: []Operand{a, b}, Type: BoolTy})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
			fb.emitAssign(tmp, Rvalue{Kind: RvBinary, Op: "==", Left: a, Right: b, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "downgrade":
			if len(args) == 1 {
				v := fb.lowerExpr(args[0], nil)
				if v.Type() != nil && v.Type().Kind == TyRef && v.Type().Elem != nil && v.Type().Elem.Kind == TyRc {
					v = fb.coerce(v, v.Type().Elem)
				}
				if v.Type() != nil && v.Type().Kind == TyRc {
					wt := &Type{Kind: TyWeak, Elem: v.Type().Elem}
					tmp := fb.newTemp(wt)
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_downgrade", Elems: []Operand{v}, Type: wt})
					return Operand{Kind: OpCopy, Place: tmp}, true
				}
			}
		case "weak_count":
			if len(args) == 1 {
				v := fb.lowerExpr(args[0], nil)
				if v.Type() != nil && v.Type().Kind == TyRef && v.Type().Elem != nil && v.Type().Elem.Kind == TyRc {
					v = fb.coerce(v, v.Type().Elem)
				}
				if v.Type() != nil && v.Type().Kind == TyRc {
					tmp := fb.newTemp(UsizeTy)
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_weak_count", Elems: []Operand{v}, Type: UsizeTy})
					return Operand{Kind: OpCopy, Place: tmp}, true
				}
			}
		case "try_unwrap", "into_inner":
			if len(args) == 1 {
				v := fb.lowerExpr(args[0], nil)
				if v.Type() != nil && v.Type().Kind == TyRc {
					fb.markMoved(v)
					var rt *Type
					intr := "rc_try_unwrap"
					if last == "try_unwrap" {
						rt = &Type{Kind: TyResult, Ok: v.Type().Elem, Err: v.Type()}
					} else {
						intr = "rc_into_inner"
						rt = &Type{Kind: TyOption, Elem: v.Type().Elem}
					}
					tmp := fb.newTemp(rt)
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{v}, Type: rt})
					return Operand{Kind: OpCopy, Place: tmp}, true
				}
			}
		case "get_mut":
			if len(args) == 1 {
				rcRef := fb.toPlace(fb.lowerExpr(args[0], nil))
				rcPlace := rcRef
				if rcPlace.Type != nil && rcPlace.Type.Kind == TyRef {
					rcPlace = fb.derefPlace(rcPlace)
				}
				elemTy := I32Ty
				if rcPlace.Type != nil && rcPlace.Type.Kind == TyRc && rcPlace.Type.Elem != nil {
					elemTy = rcPlace.Type.Elem
				}
				refTy := &Type{Kind: TyRef, Elem: elemTy, Mut: true}
				ot := &Type{Kind: TyOption, Elem: refTy}
				isOne := fb.newTemp(BoolTy)
				fb.emitAssign(isOne, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_is_unique", Elems: []Operand{{Kind: OpCopy, Place: rcPlace}}, Type: BoolTy})
				res := fb.newTemp(ot)
				someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: isOne}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
				fb.cur = someBB
				valP := fb.derefPlace(rcPlace)
				mutRef := fb.refOfPlace(valP, true)
				fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: mutRef}}, Type: ot})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
				fb.cur = noneBB
				fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
				fb.cur = joinBB
				return Operand{Kind: OpCopy, Place: res}, true
			}
		case "make_mut":
			if len(args) == 1 {
				rcRef := fb.toPlace(fb.lowerExpr(args[0], nil))
				rcPlace := rcRef
				if rcPlace.Type != nil && rcPlace.Type.Kind == TyRef {
					rcPlace = fb.derefPlace(rcPlace)
				}
				elemTy := I32Ty
				if rcPlace.Type != nil && rcPlace.Type.Kind == TyRc && rcPlace.Type.Elem != nil {
					elemTy = rcPlace.Type.Elem
				}
				cnt := fb.newTemp(UsizeTy)
				fb.emitAssign(cnt, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_strong_count", Elems: []Operand{{Kind: OpCopy, Place: rcPlace}}, Type: UsizeTy})
				shared := fb.newTemp(BoolTy)
				fb.emitAssign(shared, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: cnt}, Right: fb.intOp(1, UsizeTy), Type: BoolTy})
				cloneBB, doneBB := fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: shared}, Targets: []SwitchTarget{{Value: 1, Target: cloneBB}}, Otherwise: doneBB})
				fb.cur = cloneBB
				valP := fb.derefPlace(rcPlace)
				var cloned Operand
				if fb.l.needsDeepClone(elemTy) {
					cfn := fb.l.ensureCloneFn(elemTy)
					vr := fb.refOfPlace(valP, false)
					ct := fb.newTemp(elemTy)
					nextBB := fb.newBlock()
					fb.terminate(Terminator{Kind: TermCall, Callee: cfn, Args: []Operand{{Kind: OpCopy, Place: vr}}, Dest: &ct, Next: nextBB})
					fb.cur = nextBB
					cloned = Operand{Kind: OpCopy, Place: ct}
				} else {
					cloned = Operand{Kind: OpCopy, Place: valP}
				}
				newRc := fb.newTemp(rcPlace.Type)
				fb.emitAssign(newRc, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_new", Elems: []Operand{cloned}, Type: rcPlace.Type})
				fb.emitDropPlace(rcPlace)
				fb.emitAssign(rcPlace, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: newRc}, Type: rcPlace.Type})
				fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
				fb.cur = doneBB
				valP2 := fb.derefPlace(rcPlace)
				return Operand{Kind: OpCopy, Place: fb.refOfPlace(valP2, true)}, true
			}
		}

	case "Weak":
		if last == "new" && len(args) == 0 {
			wt := &Type{Kind: TyWeak, Elem: I32Ty}
			if want != nil && want.Kind == TyWeak {
				wt = want
			}
			tmp := fb.newTemp(wt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "weak_new", Type: wt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "RefCell":
		// `RefCell::default()` for a `RefCell<Vec<Waker>>` field (tokio's
		// Defer): the wanted cell's element type.
		if last == "default" && len(args) == 0 && want != nil && want.Kind == TyRefCell {
			return fb.lowerDefaultValue(want, pos), true
		}
		if last == "new" && len(args) == 1 {
			var ew *Type
			if want != nil && want.Kind == TyRefCell {
				ew = want.Elem
			}
			v := fb.lowerExpr(args[0], ew)
			rt := &Type{Kind: TyRefCell, Elem: v.Type()}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_new", Elems: []Operand{v}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "Cell":
		if last == "default" && len(args) == 0 && want != nil && want.Kind == TyCell {
			return fb.lowerDefaultValue(want, pos), true
		}
		if last == "new" && len(args) == 1 {
			var ew *Type
			if want != nil && want.Kind == TyCell {
				ew = want.Elem
			}
			v := fb.lowerExpr(args[0], ew)
			ct := &Type{Kind: TyCell, Elem: v.Type()}
			tmp := fb.newTemp(ct)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_new", Elems: []Operand{v}, Type: ct})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "from_mut" && len(args) == 1 {
			v := fb.lowerExpr(args[0], nil)
			vt := v.Type()
			if vt != nil && vt.Kind == TySlice {
				st := &Type{Kind: TySlice, Elem: vt.Elem}
				ct := &Type{Kind: TyCell, Elem: st}
				tmp := fb.newTemp(ct)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_new", Elems: []Operand{fb.coerce(v, st)}, Type: ct})
				return Operand{Kind: OpCopy, Place: fb.refOfPlace(tmp, false)}, true
			}
			if vt != nil && vt.Kind == TyRef {
				rt := &Type{Kind: TyRef, Elem: &Type{Kind: TyCell, Elem: vt.Elem}}
				tmp := fb.newTemp(rt)
				fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: v, CastTy: rt, Type: rt})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		}

	case "UnsafeCell":
		if last == "default" && len(args) == 0 && want != nil && want.Kind == TyUnsafeCell {
			return fb.lowerDefaultValue(want, pos), true
		}
		switch last {
		case "new":
			if len(args) == 1 {
				var ew *Type
				if want != nil && want.Kind == TyUnsafeCell {
					ew = want.Elem
				}
				v := fb.lowerExpr(args[0], ew)
				ut := &Type{Kind: TyUnsafeCell, Elem: v.Type()}
				tmp := fb.newTemp(ut)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_new", Elems: []Operand{v}, Type: ut})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		case "raw_get":
			if len(args) == 1 {
				ptrOp := fb.lowerExpr(args[0], nil)
				var et *Type = UnitTy
				if ptrOp.Type() != nil && (ptrOp.Type().Kind == TyPtr || ptrOp.Type().Kind == TyRef) && ptrOp.Type().Elem != nil && ptrOp.Type().Elem.Kind == TyUnsafeCell {
					et = ptrOp.Type().Elem.Elem
				}
				pt := &Type{Kind: TyPtr, Elem: et, Mut: true}
				tmp := fb.newTemp(pt)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_borrow_mut", Elems: []Operand{ptrOp}, Type: pt})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		}

	case "Mutex":
		if last == "new" && len(args) == 1 {
			var ew *Type
			if want != nil && want.Kind == TyMutex {
				ew = want.Elem
			}
			v := fb.lowerExpr(args[0], ew)
			fb.markMoved(v)
			mt := &Type{Kind: TyMutex, Elem: v.Type()}
			tmp := fb.newTemp(mt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "mutex_new", Elems: []Operand{v}, Type: mt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "RwLock":
		if last == "new" && len(args) == 1 {
			var ew *Type
			if want != nil && want.Kind == TyRwLock {
				ew = want.Elem
			}
			v := fb.lowerExpr(args[0], ew)
			fb.markMoved(v)
			rt := &Type{Kind: TyRwLock, Elem: v.Type()}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rwlock_new", Elems: []Operand{v}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "AtomicPtr":
		if last == "new" && len(args) == 1 {
			var ew *Type
			if want != nil && want.Kind == TyAtomic {
				ew = want.Elem
			} else if ga := p.Segments[len(p.Segments)-2].Args; ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil {
				et := fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
				ew = &Type{Kind: TyPtr, Elem: et, Mut: true}
			}
			v := fb.lowerExpr(args[0], ew)
			elemT := v.Type()
			if ew != nil {
				v = fb.coerce(v, ew)
				elemT = ew
			}
			at := &Type{Kind: TyAtomic, Elem: elemT}
			tmp := fb.newTemp(at)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "atomic_new", Elems: []Operand{v}, Type: at})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "AtomicBool", "AtomicI8", "AtomicU8", "AtomicI16", "AtomicU16", "AtomicI32", "AtomicU32", "AtomicI64", "AtomicU64", "AtomicIsize", "AtomicUsize":
		if last == "new" && len(args) == 1 {
			elemT := atomicElemByName(prev)
			v := fb.coerce(fb.lowerExpr(args[0], elemT), elemT)
			at := &Type{Kind: TyAtomic, Elem: elemT}
			tmp := fb.newTemp(at)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "atomic_new", Elems: []Operand{v}, Type: at})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "thread":
		if strings.HasPrefix(last, "__gr_") {
			if op, ok := fb.lowerThreadHidden(last, args); ok {
				return op, true
			}
		}
		switch last {
		case "current":
			if len(args) == 0 {
				return fb.lowerThreadCurrent(), true
			}
		case "scope":
			if len(args) == 1 {
				if op, ok := fb.lowerShimFnCall("thread_scope", args, want, pos); ok {
					return op, true
				}
			}
		case "park":
			if len(args) == 0 {
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "thread_park", Type: UnitTy})
				return fb.unitOp(), true
			}
		case "panicking":
			if len(args) == 0 {
				return fb.boolOp(false), true
			}
		case "available_parallelism":
			if len(args) == 0 {
				nzTy := fb.l.resolvePathType(&syntax.Path{Global: true, Segments: []syntax.PathSegment{{Name: "std"}, {Name: "num"}, {Name: "NonZeroUsize"}}}, fb.mod, nil, nil)
				if nzTy != nil && nzTy.Kind == TyStruct {
					n := fb.newTemp(UsizeTy)
					fb.emitAssign(n, Rvalue{Kind: RvIntrinsic, Intrinsic: "available_parallelism", Type: UsizeTy})
					nz := fb.newTemp(nzTy)
					fb.emitAssign(nz, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: nzTy.Name, Elems: []Operand{{Kind: OpCopy, Place: n}}, Type: nzTy})
					rt := &Type{Kind: TyResult, Ok: nzTy, Err: StringTy}
					res := fb.newTemp(rt)
					fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: nz}}, Type: rt})
					return Operand{Kind: OpCopy, Place: res}, true
				}
			}
		case "spawn":
			if len(args) == 1 {
				var envOp Operand
				var envTy *Type
				var callFn string
				var retTy *Type
				if cl, ok := unwrapParens(args[0]).(*syntax.ClosureExpr); ok {
					op := fb.lowerCapturingClosure(cl, nil)
					if op.Type() != nil && op.Type().Kind == TyStruct {
						if ci := fb.l.closureTypes[op.Type().Name]; ci != nil {
							envOp = op
							envTy = op.Type()
							callFn = ci.CallFn
							retTy = ci.Ret
						}
					} else if op.Kind == OpConst && op.Const.Kind == ConstFnPtr {
						callFn = op.Const.Fn
						if mfn := fb.l.fnMap[callFn]; mfn != nil {
							retTy = mfn.RetType
						}
					}
				} else {
					fnOp := fb.lowerExpr(args[0], nil)
					if fnOp.Kind == OpConst && fnOp.Const.Kind == ConstFnPtr {
						callFn = fnOp.Const.Fn
						if mfn := fb.l.fnMap[callFn]; mfn != nil {
							retTy = mfn.RetType
						}
					} else if fnOp.Type() != nil && fnOp.Type().Kind == TyStruct {
						if ci := fb.l.closureTypes[fnOp.Type().Name]; ci != nil {
							// The thread owns the env (its trampoline drops it):
							// `f` passed on by `Scope::spawn(f)` does not drop here too.
							envOp = fnOp
							fb.markMoved(fnOp)
							envTy = fnOp.Type()
							callFn = ci.CallFn
							retTy = ci.Ret
						}
					}
				}
				if callFn != "" {
					if retTy == nil {
						retTy = UnitTy
					}
					fb.l.closureSeq++
					spName := fmt.Sprintf("gr_spawn_tramp_%d", fb.l.closureSeq)
					dropEnvFn := ""
					if envTy != nil && fb.l.needsDrop(envTy) {
						dropEnvFn = fb.l.ensureDropGlue(envTy)
					}
					fb.l.prog.Spawns = append(fb.l.prog.Spawns, &SpawnDef{
						Name:      spName,
						EnvType:   envTy,
						CallFn:    callFn,
						RetType:   retTy,
						DropEnvFn: dropEnvFn,
					})
					jhTy := &Type{Kind: TyJoinHandle, Elem: retTy}
					tmp := fb.newTemp(jhTy)
					var elems []Operand
					if envTy != nil {
						elems = []Operand{envOp}
					}
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "thread_spawn", AggName: spName, Elems: elems, Type: jhTy})
					return Operand{Kind: OpCopy, Place: tmp}, true
				}
			}
		case "sleep":
			if len(args) == 1 {
				if op, ok := fb.callShimFn("thread_sleep", args, nil, pos); ok {
					return op, true
				}
			}
		case "park_timeout":
			if len(args) == 1 {
				if op, ok := fb.callShimFn("thread_park_timeout", args, nil, pos); ok {
					return op, true
				}
			}
		case "yield_now":
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "thread_yield_now", Type: UnitTy})
			return fb.unitOp(), true
		}

	case "mpsc":
		if (last == "channel" && len(args) == 0) || (last == "sync_channel" && len(args) == 1) {
			var sub map[string]*Type
			if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil {
				sub = map[string]*Type{"T": fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)}
			} else {
				// The element type comes from the wanted (Sender, Receiver)
				// pair; with nothing known it is an integer literal's i32.
				elem := I32Ty
				if want != nil && want.Kind == TyTuple {
					for _, w := range want.Elems {
						if w != nil && w.Kind == TyStruct {
							if t := fb.l.structSubs[w.Name]["T"]; t != nil && !isDefaultGenericTy(t) {
								elem = t
								break
							}
						}
					}
				}
				sub = map[string]*Type{"T": elem}
			}
			var ops []Operand
			if len(args) == 1 {
				ops = []Operand{fb.coerce(fb.lowerExpr(args[0], UsizeTy), UsizeTy)}
			}
			if op, ok := fb.callShimFnOps("mpsc_"+last, sub, ops, want, pos); ok {
				return op, true
			}
		}

	case "TcpListener":
		if last == "bind" && len(args) == 1 {
			addr := fb.coerce(fb.lowerExpr(args[0], StrTy), StrTy)
			rt := &Type{Kind: TyResult, Ok: TcpListenerTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "tcp_bind", Elems: []Operand{addr}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "TcpStream":
		if last == "connect" && len(args) == 1 {
			addr := fb.coerce(fb.lowerExpr(args[0], StrTy), StrTy)
			rt := &Type{Kind: TyResult, Ok: TcpStreamTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "tcp_connect", Elems: []Operand{addr}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "MaybeUninit":
		switch last {
		case "uninit", "zeroed", "uninit_array":
			t := want
			if ga := p.Segments[len(p.Segments)-2].Args; t == nil && ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil {
				t = fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			}
			if t == nil {
				t = UnitTy
			}
			t = uninitTy(t)
			tmp := fb.newTemp(t)
			if fb.noDropLocals != nil {
				fb.noDropLocals[tmp.Local] = true
			}
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "maybe_uninit", Type: t})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "new":
			if len(args) == 1 {
				v := fb.lowerExpr(args[0], want)
				fb.markMoved(v)
				tmp := fb.newTemp(uninitTy(v.Type()))
				if fb.noDropLocals != nil {
					fb.noDropLocals[tmp.Local] = true
				}
				fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: v, Type: tmp.Type})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		}

	case "ManuallyDrop":
		if last == "new" && len(args) == 1 {
			v := fb.lowerExpr(args[0], want)
			fb.markMoved(v)
			vt := v.Type()
			if vt != nil {
				cp := *vt
				cp.NoDrop = true
				vt = &cp
			}
			tmp := fb.newTemp(vt)
			if fb.noDropLocals != nil {
				fb.noDropLocals[tmp.Local] = true
			}
			fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: v, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "into_inner" && len(args) == 1 {
			v := fb.lowerExpr(args[0], want)
			fb.markMoved(v)
			vt := v.Type()
			if vt != nil && vt.NoDrop {
				cp := *vt
				cp.NoDrop = false
				vt = &cp
			}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: v, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "take" && len(args) == 1 {
			// ManuallyDrop::take(&mut slot): the value, bitwise, now owned (and dropped) again.
			r := fb.lowerExpr(args[0], nil)
			if r.Type() != nil && r.Type().Kind == TyRef && r.Type().Elem != nil {
				inner := fb.derefPlace(fb.toPlace(r))
				vt := inner.Type
				if vt.NoDrop {
					cp := *vt
					cp.NoDrop = false
					vt = &cp
				}
				tmp := fb.newTemp(vt)
				fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: inner}, Type: vt})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		}
		if last == "drop" && len(args) == 1 {
			// ManuallyDrop::drop(&mut slot): run the value's drop glue in place.
			r := fb.lowerExpr(args[0], nil)
			if r.Type() != nil && (r.Type().Kind == TyRef || r.Type().Kind == TyPtr) && r.Type().Elem != nil {
				inner := fb.derefPlace(fb.toPlace(r))
				if inner.Type != nil && inner.Type.NoDrop {
					cp := *inner.Type
					cp.NoDrop = false
					inner.Type = &cp
				}
				fb.emitDropPlace(inner)
				return fb.unitOp(), true
			}
		}

	case "alloc":
		layTy := fb.layoutTy()
		pt := &Type{Kind: TyPtr, Elem: U8Ty, Mut: true}
		switch last {
		case "alloc":
			if len(args) == 1 {
				szP := fb.layoutArgSize(args[0])
				tmp := fb.newTemp(pt)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "alloc_alloc", Elems: []Operand{{Kind: OpCopy, Place: szP}}, Type: pt})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		case "alloc_zeroed":
			if len(args) == 1 {
				szP := fb.layoutArgSize(args[0])
				tmp := fb.newTemp(pt)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "alloc_zeroed", Elems: []Operand{{Kind: OpCopy, Place: szP}}, Type: pt})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		case "realloc":
			if len(args) == 3 {
				ptrOp := fb.coerce(fb.lowerExpr(args[0], pt), pt)
				_ = fb.lowerExpr(args[1], layTy)
				newSz := fb.coerce(fb.lowerExpr(args[2], UsizeTy), UsizeTy)
				tmp := fb.newTemp(pt)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "alloc_realloc", Elems: []Operand{ptrOp, newSz}, Type: pt})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		case "dealloc":
			if len(args) == 2 {
				ptrOp := fb.coerce(fb.lowerExpr(args[0], pt), pt)
				_ = fb.lowerExpr(args[1], layTy)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "alloc_dealloc", Elems: []Operand{ptrOp}, Type: UnitTy})
				return fb.unitOp(), true
			}
		case "handle_alloc_error":
			if len(args) == 1 {
				_ = fb.lowerExpr(args[0], layTy)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "process_abort", Type: NeverTy})
				fb.terminate(Terminator{Kind: TermUnreachable})
				fb.cur = fb.newBlock()
				return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}, true
			}
		}

	case "NonNull":
		elem := U8Ty
		elemKnown := true
		if ga := p.Segments[len(p.Segments)-2].Args; ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil {
			elem = fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
		} else if want != nil && want.Kind == TyPtr && want.Elem != nil {
			elem = want.Elem
		} else if want != nil && want.Kind == TyOption && want.Elem != nil && want.Elem.Kind == TyPtr && want.Elem.Elem != nil {
			elem = want.Elem.Elem
		} else {
			elemKnown = false
		}
		// The argument of new / new_unchecked is the `*mut T` itself:
		// `NonNull::new_unchecked(ptr.cast())` stored as `NonNull<Header>`
		// (tokio's RawTask::new) casts to `*mut Header`.
		var rawWant *Type
		if elemKnown && elem != nil && elem.Kind != TyUnit && elem.Kind != TyDynTrait && elem.Kind != TySlice && elem.Kind != TyStr {
			rawWant = &Type{Kind: TyPtr, Elem: elem, Mut: true, RawPtr: true}
		}
		switch last {
		case "dangling":
			if len(args) == 0 {
				pt := &Type{Kind: TyPtr, Elem: elem, Mut: true}
				alignTmp := fb.newTemp(UsizeTy)
				fb.emitAssign(alignTmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_align_of", TyArgs: []*Type{elem}, Type: UsizeTy})
				tmp := fb.newTemp(pt)
				fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: alignTmp}, CastTy: pt, Type: pt})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		case "new_unchecked", "from":
			if len(args) == 1 {
				aw := rawWant
				if last == "from" {
					aw = nil
				}
				if want != nil && (want.Kind == TyDynTrait || want.Kind == TySlice || want.Kind == TyStr) {
					aw = want
				}
				v := fb.lowerExpr(args[0], aw)
				vt := v.Type()
				if vt != nil && (vt.Kind == TyStr || vt.Kind == TySlice || vt.Kind == TyDynTrait) {
					// `NonNull<str / [T] / dyn Tr>` is the fat pointer.
					return fb.coerce(v, nonNullTy(vt)), true
				}
				if vt != nil && vt.Kind == TyRef && vt.Elem != nil && (vt.Elem.Kind == TyStr || vt.Elem.Kind == TySlice || vt.Elem.Kind == TyDynTrait) {
					return fb.coerce(v, nonNullTy(vt.Elem)), true
				}
				if vt != nil && (vt.Kind == TyPtr || vt.Kind == TyRef) && vt.Elem != nil {
					elem = vt.Elem
				}
				pt := &Type{Kind: TyPtr, Elem: elem, Mut: true}
				if vt != nil && vt.Kind == TyRef {
					tmp := fb.newTemp(pt)
					fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: v, CastTy: pt, Type: pt})
					v = Operand{Kind: OpCopy, Place: tmp}
				}
				if want != nil && want.Kind == TyDynTrait {
					// `NonNull<dyn Tr>` wanted from a thin pointer: unsize.
					return fb.coerce(v, want), true
				}
				v = fb.coerce(v, pt)
				if vt != nil && vt.RawPtr {
					// From a raw pointer (`ptr as *mut Header`): the result is
					// a NonNull, whose `as_ref` is `&T`, not Option<&T>.
					tmp := fb.newTemp(pt)
					fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: v, Type: pt})
					v = Operand{Kind: OpCopy, Place: tmp}
				}
				return v, true
			}
		case "new":
			if len(args) == 1 {
				v := fb.lowerExpr(args[0], rawWant)
				if v.Type() != nil && v.Type().Kind == TyPtr && v.Type().Elem != nil {
					elem = v.Type().Elem
				}
				pt := &Type{Kind: TyPtr, Elem: elem, Mut: true}
				v = fb.coerce(v, pt)
				ot := &Type{Kind: TyOption, Elem: pt}
				isNull := fb.newTemp(BoolTy)
				fb.emitAssign(isNull, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_is_null", Elems: []Operand{v}, Type: BoolTy})
				res := fb.newTemp(ot)
				nullBB, someBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: isNull}, Targets: []SwitchTarget{{Value: 1, Target: nullBB}}, Otherwise: someBB})
				fb.cur = nullBB
				fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
				fb.cur = someBB
				fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{v}, Type: ot})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
				fb.cur = joinBB
				return Operand{Kind: OpCopy, Place: res}, true
			}
		case "slice_from_raw_parts":
			if len(args) == 2 {
				ptrOp := fb.lowerExpr(args[0], nil)
				lenOp := fb.coerce(fb.lowerExpr(args[1], UsizeTy), UsizeTy)
				if ptrOp.Type() != nil && ptrOp.Type().Kind == TyPtr && ptrOp.Type().Elem != nil {
					elem = ptrOp.Type().Elem
				}
				st := &Type{Kind: TySlice, Elem: elem, Mut: true}
				tmp := fb.newTemp(st)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_from_raw_parts", Elems: []Operand{ptrOp, lenOp}, Type: st})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		}

	case "atomic":
		// `atomic::fence(ord)` / `compiler_fence(ord)`: a sequentially
		// consistent fence is valid for every Ordering (crossbeam deque/queue).
		if (last == "fence" || last == "compiler_fence") && len(args) == 1 {
			_ = fb.lowerExpr(args[0], nil)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "atomic_" + last, Type: UnitTy})
			return fb.unitOp(), true
		}

	case "hint":
		if last == "unreachable_unchecked" && len(args) == 0 {
			fb.terminate(Terminator{Kind: TermUnreachable})
			fb.cur = fb.newBlock()
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}, true
		}
		if last == "black_box" && len(args) == 1 {
			return fb.lowerExpr(args[0], want), true
		}
		if last == "spin_loop" && len(args) == 0 {
			return fb.unitOp(), true
		}
		if last == "assert_unchecked" && len(args) == 1 {
			_ = fb.lowerExpr(args[0], BoolTy)
			return fb.unitOp(), true
		}
		if last == "select_unpredictable" && len(args) == 3 {
			cond := fb.coerce(fb.lowerExpr(args[0], BoolTy), BoolTy)
			tv := fb.lowerExpr(args[1], want)
			resTy := completeOrNil(want)
			if resTy == nil {
				resTy = tv.Type()
			}
			fv := fb.coerce(fb.lowerExpr(args[2], resTy), resTy)
			tv = fb.coerce(tv, resTy)
			res := fb.newTemp(resTy)
			tBB, fBB, jBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: cond, Targets: []SwitchTarget{{Value: 1, Target: tBB}}, Otherwise: fBB})
			fb.cur = tBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: tv, Type: resTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: jBB})
			fb.cur = fBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fv, Type: resTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: jBB})
			fb.cur = jBB
			return Operand{Kind: OpCopy, Place: res}, true
		}

	case "ptr":
		switch last {
		case "write", "write_unaligned", "write_volatile":
			if len(args) == 2 {
				var dstP, val Operand
				var ew *Type
				if isPureUntypedCast(args[0]) {
					// `ptr::write(p.cast(), word)`: the value fixes the pointee;
					// the destination has no effects, so it may be lowered second.
					val = fb.lowerExpr(args[1], nil)
					ew = val.Type()
					var dw *Type
					if ew != nil {
						dw = &Type{Kind: TyPtr, Elem: ew, Mut: true}
					}
					dstP = fb.lowerExpr(args[0], dw)
				} else {
					dstP = fb.lowerExpr(args[0], nil)
					if dstP.Type() != nil && (dstP.Type().Kind == TyPtr || dstP.Type().Kind == TyRef) {
						ew = dstP.Type().Elem
					}
					val = fb.lowerExpr(args[1], ew)
				}
				if ew != nil {
					val = fb.coerce(val, ew)
				}
				fb.markMoved(val)
				intr := "ptr_write"
				if last == "write_unaligned" {
					intr = "ptr_write_unaligned"
				}
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{dstP, val}, Type: UnitTy})
				return fb.unitOp(), true
			}
		case "write_bytes":
			if len(args) == 3 {
				dstP := fb.lowerExpr(args[0], nil)
				val := fb.coerce(fb.lowerExpr(args[1], U8Ty), U8Ty)
				cnt := fb.coerce(fb.lowerExpr(args[2], UsizeTy), UsizeTy)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_write_bytes", Elems: []Operand{dstP, val, cnt}, Type: UnitTy})
				return fb.unitOp(), true
			}
		case "read", "read_unaligned", "read_volatile":
			if len(args) == 1 {
				// `ptr::read(p.cast())` wanted as W reads a W.
				var sw *Type
				if want != nil && want.Kind != TyUnit {
					sw = &Type{Kind: TyPtr, Elem: want}
				}
				srcP := fb.lowerExpr(args[0], sw)
				et := I32Ty
				if srcP.Type() != nil && (srcP.Type().Kind == TyPtr || srcP.Type().Kind == TyRef) && srcP.Type().Elem != nil {
					et = srcP.Type().Elem
				}
				intr := "ptr_read"
				if last == "read_unaligned" {
					intr = "ptr_read_unaligned"
				}
				tmp := fb.newTemp(et)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{srcP}, Type: et})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		case "copy_nonoverlapping", "copy":
			if len(args) == 3 {
				srcP := fb.lowerExpr(args[0], nil)
				dstP := fb.lowerExpr(args[1], nil)
				cnt := fb.coerce(fb.lowerExpr(args[2], UsizeTy), UsizeTy)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_" + last, Elems: []Operand{srcP, dstP, cnt}, Type: UnitTy})
				return fb.unitOp(), true
			}
		case "slice_from_raw_parts", "slice_from_raw_parts_mut":
			// `*const [T]` / `*mut [T]` from a thin pointer and a length.
			if len(args) == 2 {
				var ptrWant *Type
				if want != nil && want.Kind == TySlice && want.Elem != nil {
					ptrWant = &Type{Kind: TyPtr, Elem: want.Elem, Mut: last == "slice_from_raw_parts_mut"}
				}
				ptrOp := fb.lowerExpr(args[0], ptrWant)
				lenOp := fb.coerce(fb.lowerExpr(args[1], UsizeTy), UsizeTy)
				elem := UnitTy
				if pt := ptrOp.Type(); pt != nil && pt.Kind == TyPtr && pt.Elem != nil {
					elem = pt.Elem
				} else if want != nil && want.Kind == TySlice && want.Elem != nil {
					elem = want.Elem
				}
				st := &Type{Kind: TySlice, Elem: elem, Mut: last == "slice_from_raw_parts_mut", FatPtr: true}
				tmp := fb.newTemp(st)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_from_raw_parts", Elems: []Operand{ptrOp, lenOp}, Type: st})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		case "replace":
			// `ptr::replace(dst, src)`: read the old value, then write the new one.
			if len(args) == 2 {
				dstP := fb.lowerExpr(args[0], nil)
				var ew *Type
				if t := dstP.Type(); t != nil && (t.Kind == TyPtr || t.Kind == TyRef) {
					ew = t.Elem
				}
				val := fb.lowerExpr(args[1], ew)
				if ew != nil {
					val = fb.coerce(val, ew)
				}
				if ew == nil {
					ew = val.Type()
				}
				fb.markMoved(val)
				old := fb.newTemp(ew)
				fb.emitAssign(old, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_read", Elems: []Operand{dstP}, Type: ew})
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_write", Elems: []Operand{dstP, val}, Type: UnitTy})
				return Operand{Kind: OpCopy, Place: old}, true
			}
		case "swap_nonoverlapping":
			if len(args) == 3 {
				a := fb.lowerExpr(args[0], nil)
				b := fb.lowerExpr(args[1], a.Type())
				cnt := fb.coerce(fb.lowerExpr(args[2], UsizeTy), UsizeTy)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_swap_nonoverlapping", Elems: []Operand{a, b, cnt}, Type: UnitTy})
				return fb.unitOp(), true
			}
		case "swap":
			if len(args) == 2 {
				a := fb.lowerExpr(args[0], nil)
				b := fb.lowerExpr(args[1], a.Type())
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_swap", Elems: []Operand{a, b}, Type: UnitTy})
				return fb.unitOp(), true
			}
		case "null", "null_mut":
			et := UnitTy
			if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil {
				et = fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			} else if want != nil && want.Kind == TyPtr && want.Elem != nil {
				et = want.Elem
			}
			pt := &Type{Kind: TyPtr, Elem: et, Mut: last == "null_mut", RawPtr: true}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_null", Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "without_provenance", "without_provenance_mut", "with_exposed_provenance", "with_exposed_provenance_mut", "dangling", "dangling_mut":
			// A pointer from an address (`dangling`: the type's alignment).
			et := UnitTy
			if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil {
				et = fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			} else if want != nil && want.Kind == TyPtr && want.Elem != nil {
				et = want.Elem
			}
			pt := &Type{Kind: TyPtr, Elem: et, Mut: strings.HasSuffix(last, "_mut")}
			var addr Operand
			if strings.HasPrefix(last, "dangling") {
				if len(args) != 0 {
					break
				}
				addr = fb.userSizeAlign("mem_align_of", et)
			} else {
				if len(args) != 1 {
					break
				}
				addr = fb.coerce(fb.lowerExpr(args[0], UsizeTy), UsizeTy)
			}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: addr, CastTy: pt, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "eq", "addr_eq":
			if len(args) == 2 {
				a := fb.lowerExpr(args[0], nil)
				b := fb.lowerExpr(args[1], a.Type())
				tmp := fb.newTemp(BoolTy)
				intr := "ptr_eq"
				if last == "addr_eq" {
					intr = "ptr_addr_eq"
				}
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{a, b}, Type: BoolTy})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		case "drop_in_place":
			if len(args) == 1 {
				_ = fb.lowerExpr(args[0], nil)
				return fb.unitOp(), true
			}
		}

	case "OsStr":
		if last == "new" && len(args) == 1 {
			return fb.coerce(fb.lowerExpr(args[0], StrTy), StrTy), true
		}
		if (last == "from_bytes" || last == "from_encoded_bytes_unchecked") && len(args) == 1 {
			sl := fb.coerce(fb.lowerExpr(args[0], &Type{Kind: TySlice, Elem: U8Ty}), &Type{Kind: TySlice, Elem: U8Ty})
			tmp := fb.newTemp(StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_from_utf8_unchecked", Elems: []Operand{sl}, Type: StrTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "OsString":
		if (last == "from_vec" || last == "from_encoded_bytes_unchecked") && len(args) == 1 {
			v := fb.lowerExpr(args[0], &Type{Kind: TyVec, Elem: U8Ty})
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_utf8_unchecked", Elems: []Operand{v}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "new" && len(args) == 0 {
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "from" && len(args) == 1 {
			s := fb.lowerExpr(args[0], nil)
			if s.Type() != nil && s.Type().Kind == TyString {
				return s, true
			}
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{fb.coerce(s, StrTy)}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "Path":
		if last == "new" && len(args) == 1 {
			s := fb.coerce(fb.lowerExpr(args[0], StrTy), StrTy)
			return s, true
		}

	case "PathBuf":
		if last == "new" && len(args) == 0 {
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "from" && len(args) == 1 {
			s := fb.lowerExpr(args[0], nil)
			if s.Type() != nil && s.Type().Kind == TyString {
				return s, true
			}
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{fb.coerce(s, StrTy)}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "io":
		if (last == "stdout" || last == "stderr") && len(args) == 0 {
			if last == "stderr" {
				return fb.stdioNew(StderrTy), true
			}
			return fb.stdioNew(StdoutTy), true
		}
		switch last {
		case "stdin", "empty", "sink", "repeat", "copy", "read_to_string":
			if op, ok := fb.callShimFn(last, args, want, pos); ok {
				return op, true
			}
		}

	case "fs":
		// std::fs free functions are the prelude's `__gorust_io::fs_*` shims
		// (io::Error results); paths lower to `&str`, contents to `&[u8]`.
		var ops []Operand
		switch last {
		case "read_to_string", "read", "exists", "metadata", "symlink_metadata", "canonicalize",
			"create_dir", "create_dir_all", "remove_file", "remove_dir", "remove_dir_all":
			if len(args) == 1 {
				ops = []Operand{fb.coerce(fb.lowerExpr(args[0], StrTy), StrTy)}
			}
		case "rename", "copy":
			if len(args) == 2 {
				ops = []Operand{fb.coerce(fb.lowerExpr(args[0], StrTy), StrTy), fb.coerce(fb.lowerExpr(args[1], StrTy), StrTy)}
			}
		case "write":
			if len(args) == 2 {
				ops = []Operand{fb.coerce(fb.lowerExpr(args[0], StrTy), StrTy), fb.bytesArg(fb.lowerExpr(args[1], nil))}
			}
		case "set_permissions":
			if len(args) == 2 {
				ops = []Operand{fb.coerce(fb.lowerExpr(args[0], StrTy), StrTy), fb.lowerExpr(args[1], nil)}
			}
		}
		if ops != nil {
			if op, ok := fb.callShimFnOps("fs_"+last, nil, ops, want, pos); ok {
				return op, true
			}
		}

	case "mem":
		switch last {
		case "discriminant":
			// `mem::discriminant(&e)`: a Discriminant<T>, modelled as the
			// variant's tag (equal exactly for equal variants).
			if len(args) == 1 {
				v := fb.lowerExpr(args[0], nil)
				p := fb.toPlace(v)
				for p.Type != nil && p.Type.Kind == TyRef {
					p = fb.derefPlace(p)
				}
				if p.Type != nil && (p.Type.Kind == TyEnum || p.Type.Kind == TyOption || p.Type.Kind == TyResult) {
					tmp := fb.newTemp(I32Ty)
					fb.emitAssign(tmp, Rvalue{Kind: RvDiscriminant, Place: p, Type: I32Ty})
					return Operand{Kind: OpCopy, Place: tmp}, true
				}
				// A non-enum (`mem::discriminant(&10)`) has discriminant 0.
				return fb.intOp(0, I32Ty), true
			}
		case "size_of", "align_of":
			targ := UnitTy
			if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil {
				targ = fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			}
			return fb.userSizeAlign("mem_"+last, targ), true
		case "size_of_val", "align_of_val", "size_of_val_raw", "align_of_val_raw":
			if len(args) == 1 {
				last := strings.TrimSuffix(last, "_raw")
				v := fb.lowerExpr(args[0], nil)
				vt := v.Type()
				if op, ok := fb.dynTailSizeAlign(v, last == "align_of_val"); ok {
					return op, true
				}
				for vt != nil && vt.Kind == TyRef && vt.Elem != nil && (vt.Elem.Kind == TyStr || vt.Elem.Kind == TySlice) {
					p := fb.derefPlace(fb.toPlace(v))
					v, vt = Operand{Kind: OpCopy, Place: p}, p.Type
				}
				if vt != nil && (vt.Kind == TyDynTrait || vt.Kind == TyRef && vt.Elem != nil && vt.Elem.Kind == TyDynTrait) {
					dp := fb.toPlace(v)
					if dp.Type.Kind == TyRef {
						dp = fb.derefPlace(dp)
					}
					intr := "dyn_size_of_val"
					if last == "align_of_val" {
						intr = "dyn_align_of_val"
					}
					tmp := fb.newTemp(UsizeTy)
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: dp}}, Type: UsizeTy})
					return Operand{Kind: OpCopy, Place: tmp}, true
				}
				if last == "size_of_val" {
					if vt != nil && vt.Kind == TyStr {
						tmp := fb.newTemp(UsizeTy)
						fb.emitAssign(tmp, Rvalue{Kind: RvLen, Place: fb.toPlace(v), Type: UsizeTy})
						return Operand{Kind: OpCopy, Place: tmp}, true
					}
					if vt != nil && vt.Kind == TySlice {
						lenP := fb.newTemp(UsizeTy)
						fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: fb.toPlace(v), Type: UsizeTy})
						es := fb.userSizeAlign("mem_size_of", vt.Elem)
						tmp := fb.newTemp(UsizeTy)
						fb.emitAssign(tmp, Rvalue{Kind: RvBinary, Op: "*", Left: Operand{Kind: OpCopy, Place: lenP}, Right: es, Type: UsizeTy})
						return Operand{Kind: OpCopy, Place: tmp}, true
					}
				}
				targ := vt
				if targ != nil && (targ.Kind == TyRef || targ.Kind == TyPtr) && targ.Elem != nil {
					targ = targ.Elem
				} else if targ != nil && targ.Kind == TyStr {
					targ = U8Ty
				} else if targ != nil && targ.Kind == TySlice && targ.Elem != nil {
					targ = targ.Elem
				}
				if targ == nil {
					targ = UnitTy
				}
				intr := "mem_size_of"
				if last == "align_of_val" {
					intr = "mem_align_of"
				}
				return fb.userSizeAlign(intr, targ), true
			}
		case "zeroed", "uninitialized":
			// All-zero bytes of T (from the turbofish, else the expected type).
			t := want
			if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil && !containsInfer(ga.Args[0].Type) {
				t = fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			}
			if t == nil || len(args) != 0 {
				break
			}
			tmp := fb.newTemp(t)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "maybe_uninit", Type: t})
			return Operand{Kind: OpCopy, Place: tmp}, true
		case "needs_drop":
			targ := UnitTy
			if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil {
				targ = fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			}
			return fb.boolOp(fb.l.typeNeedsDropGlue(targ, map[string]bool{})), true
		case "drop":
			if len(args) == 1 {
				v := fb.lowerExpr(args[0], nil)
				fb.markMoved(v)
				if fb.l.needsDrop(v.Type()) {
					fb.emitDropPlace(fb.toPlace(v))
				}
			}
			return fb.unitOp(), true
		case "forget":
			if len(args) == 1 {
				v := fb.lowerExpr(args[0], nil)
				fb.markMoved(v)
			}
			return fb.unitOp(), true
		case "swap":
			if len(args) == 2 {
				a := fb.lowerExpr(args[0], nil)
				// `mem::swap(self, &mut guard)`: the second `&mut` deref-coerces
				// to the first's type (through the guard's DerefMut).
				b := fb.coerce(fb.lowerExpr(args[1], a.Type()), a.Type())
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_swap", Elems: []Operand{a, b}, Type: UnitTy})
			}
			return fb.unitOp(), true
		case "replace":
			if len(args) == 2 {
				a := fb.lowerExpr(args[0], nil)
				et := a.Type().Elem
				// `stack.push(mem::replace(&mut x.sub, Hir::empty()))` with
				// `sub: Box<Hir>`: T is Hir (the expected type), so the
				// `&mut Box<Hir>` deref-coerces to `&mut Hir` (regex-syntax).
				if et != nil && et.Kind == TyBox && et.Elem != nil && want != nil && TypeEq(want, et.Elem) {
					inner := fb.derefPlace(fb.derefPlace(fb.toPlace(a)))
					a = Operand{Kind: OpCopy, Place: fb.refOfPlace(inner, true)}
					et = et.Elem
				}
				b := fb.coerce(fb.lowerExpr(args[1], et), et)
				// The new value moves into the place: its source is not dropped again.
				fb.markMoved(b)
				tmp := fb.newTemp(et)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_replace", Elems: []Operand{a, b}, Type: et})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		case "take":
			if len(args) == 1 {
				a := fb.lowerExpr(args[0], nil)
				et := a.Type().Elem
				def := fb.lowerDefaultValue(et, pos)
				tmp := fb.newTemp(et)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_replace", Elems: []Operand{a, def}, Type: et})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		case "transmute", "transmute_copy":
			if len(args) == 1 {
				toTy := want
				if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && len(ga.Args) > 0 {
					lastArg := ga.Args[len(ga.Args)-1]
					if lastArg.Type != nil && !containsInfer(lastArg.Type) {
						toTy = fb.l.resolveType(lastArg.Type, fb.mod, fb.selfTy, fb.tyArgs)
					}
				}
				if toTy == nil {
					toTy = U64Ty
				}
				var fromHint *Type
				if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && len(ga.Args) == 2 && last == "transmute" {
					if ft := ga.Args[0].Type; ft != nil && !containsInfer(ft) {
						fromHint = fb.l.resolveType(ft, fb.mod, fb.selfTy, fb.tyArgs)
					}
				}
				v := fb.lowerExpr(args[0], fromHint)
				if last == "transmute_copy" {
					// transmute_copy(&src) reinterprets the referent by value.
					if vt := v.Type(); vt != nil && (vt.Kind == TyRef || vt.Kind == TyPtr) {
						v = Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(v))}
					}
				}
				if op, ok := fb.transmuteNiche(v, toTy); ok {
					return op, true
				}
				if op, ok := fb.wrapSliceNewtype(v, toTy); ok {
					return op, true
				}
				// transmute takes its argument by value: the source does not
				// drop again (crossbeam's `transmute::<Box<dyn FnOnce + 'env>, ..>`).
				if last == "transmute" {
					fb.markMoved(v)
				}
				tmp := fb.newTemp(toTy)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_transmute", Elems: []Operand{v}, Type: toTy})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		}

	case "convert":
		if last == "identity" && len(args) == 1 {
			return fb.lowerExpr(args[0], want), true
		}

	case "Default":
		if last == "default" && len(args) == 0 && want != nil {
			return fb.lowerDefaultValue(want, pos), true
		}

	case "From":
		// `let e: Box<dyn Error> = From::from(s)`: the target is the wanted
		// type, exactly `s.into()`.
		if last == "from" && len(args) == 1 && want != nil && len(p.Segments) == 2 {
			if tr, ok := fb.l.cp.ResolveType(&syntax.Path{Segments: p.Segments[:1]}, fb.mod).(*interp.TraitDef); ok && tr.Mod != nil && tr.Mod.Crate == fb.l.cp.Std {
				return fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: args[0], Method: "into"}, want), true
			}
		}

	case "cmp":
		if (last == "min" || last == "max") && len(args) == 2 {
			a := fb.lowerExpr(args[0], want)
			if at := a.Type(); at != nil && !at.IsNumeric() && at.Kind != TyChar && at.Kind != TyBool {
				// `cmp::min("b", "a")`, user Ord types: compare through `<` / `>`.
				return fb.lowerOrdSelect(fb.toPlace(a), at, &syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: args[0], Method: last, Args: args[1:]}), true
			}
			b := fb.coerce(fb.lowerExpr(args[1], a.Type()), a.Type())
			tmp := fb.newTemp(a.Type())
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "math_" + last, Elems: []Operand{a, b}, Type: a.Type()})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "any":
		if last == "type_name" {
			tname := ""
			if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil {
				tname = rustTypeName(fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs))
			}
			return fb.strOp(tname), true
		}

	case "Write":
		if (last == "write" || last == "write_all" || last == "flush") && len(args) >= 1 {
			return fb.lowerMethodCall(&syntax.MethodCallExpr{
				ExprBase: syntax.ExprBase{Pos: pos},
				Recv:     args[0],
				Method:   last,
				Args:     args[1:],
			}, want), true
		}

	case "Condvar", "Barrier", "Once", "OnceLock", "Builder":
		modPath := "sync"
		if prev == "Builder" {
			modPath = "thread"
		}
		if fb.isStdNativeType(p, prev, modPath) {
			if op, ok := fb.lowerShimAssocCall(prev, last, args, want, pos); ok {
				return op, true
			}
		}
	case "OnceCell":
		if (last == "new" || last == "default") && len(args) == 0 {
			if m, ok := fb.l.cp.Std.Root.Types["__gorust_mir"].(*interp.Module); ok {
				if cd, ok := m.Types["OnceCell"].(*interp.TypeDef); ok {
					elem := I32Ty
					if want != nil && want.Kind == TyStruct {
						if sd := fb.l.structMap[want.Name]; sd != nil && sd.Rust == "OnceCell" && len(sd.Fields) == 1 && sd.Fields[0].Type != nil && sd.Fields[0].Type.Kind == TyUnsafeCell {
							if opt := sd.Fields[0].Type.Elem; opt != nil && opt.Kind == TyOption {
								elem = opt.Elem
							}
						}
					}
					ty := fb.l.instantiateTypeDef(cd, []*Type{elem})
					if fn, st, sub := fb.l.lookupMethodIn(ty, "new", fb.mod); fn != nil {
						return fb.emitUserCall(fn, st, sub, nil, nil, ty, pos), true
					}
				}
			}
		}

	case "Cursor":
		if last == "new" && len(args) == 1 && fb.isStdIoTypePath(p, "Cursor") {
			return fb.lowerCursorNew(args[0], want), true
		}

	case "Box":
		if last == "from" && len(args) == 1 {
			v := fb.lowerExpr(args[0], nil)
			vt := v.Type()
			if vt != nil && (vt.Kind == TyStr || vt.Kind == TyString) {
				var sOp Operand
				if vt.Kind == TyString {
					sOp = v
				} else {
					stmp := fb.newTemp(StringTy)
					fb.emitAssign(stmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{v}, Type: StringTy})
					sOp = Operand{Kind: OpCopy, Place: stmp}
				}
				// Leak/transfer heap buffer into `Box<str>` (represented as StrTy).
				if want != nil && want.Kind == TyString {
					return sOp, true
				}
				return fb.coerce(sOp, StrTy), true
			}
			if vt != nil && (vt.Kind == TySlice || vt.Kind == TyVec || vt.Kind == TyArray) {
				var vOp Operand
				if vt.Kind == TyVec {
					vOp = v
				} else {
					slOp := fb.placeAsSlice(fb.toPlace(v), false)
					vecTy := &Type{Kind: TyVec, Elem: vt.Elem}
					vtmp := fb.newTemp(vecTy)
					fb.emitAssign(vtmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_to_vec", Elems: []Operand{slOp}, Type: vecTy})
					vOp = Operand{Kind: OpCopy, Place: vtmp}
				}
				if want != nil && want.Kind == TyVec {
					return vOp, true
				}
				return fb.coerce(vOp, &Type{Kind: TySlice, Elem: vt.Elem}), true
			}
			fb.markMoved(v)
			bt := &Type{Kind: TyBox, Elem: vt}
			tmp := fb.newTemp(bt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "box_new", Elems: []Operand{v}, Type: bt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "from_raw" && len(args) == 1 {
			ptrOp := fb.lowerExpr(args[0], nil)
			// `Box::from_raw(ptr::slice_from_raw_parts_mut(p, n))`: MIR's
			// Box<[T]> / Box<str> is the fat slice / str itself.
			if pt := ptrOp.Type(); pt != nil && (pt.Kind == TySlice || pt.Kind == TyStr) {
				return ptrOp, true
			}
			var elem *Type
			if want != nil && want.Kind == TyBox {
				elem = want.Elem
			} else if ptrOp.Type() != nil && (ptrOp.Type().Kind == TyPtr || ptrOp.Type().Kind == TyRef) {
				elem = ptrOp.Type().Elem
			}
			if elem == nil {
				elem = UnitTy
			}
			bt := &Type{Kind: TyBox, Elem: elem}
			tmp := fb.newTemp(bt)
			fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: ptrOp, CastTy: bt, Type: bt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if (last == "as_ref" || last == "as_mut") && len(args) == 1 {
			bOp := fb.lowerExpr(args[0], nil)
			bp := fb.toPlace(bOp)
			for bp.Type != nil && (bp.Type.Kind == TyRef || bp.Type.Kind == TyBox) {
				bp = fb.derefPlace(bp)
			}
			return Operand{Kind: OpCopy, Place: fb.refOfPlace(bp, last == "as_mut")}, true
		}
		if (last == "into_raw" || last == "leak") && len(args) == 1 {
			// `let s: &'static OnceLock<usize> = Box::leak(Box::new(OnceLock::new()))`:
			// the wanted pointee is the box's element.
			var bWant *Type
			if want != nil && (want.Kind == TyRef || want.Kind == TyPtr) && want.Elem != nil {
				bWant = boxOfType(want.Elem)
			}
			bOp := fb.lowerExpr(args[0], bWant)
			fb.markMoved(bOp)
			// `collect::<Box<[_]>>()` materializes a Vec: its raw pointer is
			// the (leaked) buffer as a mutable slice.
			if bt := bOp.Type(); bt != nil && bt.Kind == TyVec && !bt.Deque && !bt.Heap && (want == nil || want.Kind != TyPtr || want.Elem == nil || want.Elem.Kind != TyVec) {
				st := &Type{Kind: TySlice, Elem: bt.Elem, Mut: true, FatPtr: last == "into_raw"}
				src := fb.toPlace(bOp)
				tmp := fb.newTemp(st)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_as_mut_slice", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(src, true)}}, Type: st})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
			// MIR's Box<[T]> / Box<str> is the fat slice / str: its raw
			// pointer (`*mut [T]`) or leaked `&mut [T]` is that slice.
			if bt := bOp.Type(); bt != nil && (bt.Kind == TySlice || bt.Kind == TyStr) {
				if bt.Kind == TySlice && (!bt.Mut || bt.FatPtr != (last == "into_raw")) {
					cp := *bt
					cp.Mut = true
					cp.FatPtr = last == "into_raw"
					tmp := fb.newTemp(&cp)
					fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: bOp, CastTy: &cp, Type: &cp})
					return Operand{Kind: OpCopy, Place: tmp}, true
				}
				return bOp, true
			}
			elem := UnitTy
			if bOp.Type() != nil && bOp.Type().Elem != nil {
				elem = bOp.Type().Elem
			}
			// `Box::leak` is `into_raw` typed as `&'static mut T`.
			pt := &Type{Kind: TyPtr, Elem: elem, Mut: true}
			if last == "leak" {
				pt = &Type{Kind: TyRef, Elem: elem, Mut: true}
			}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: bOp, CastTy: pt, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "default" && len(args) == 0 {
			var elem *Type
			if want != nil && want.Kind == TyBox {
				elem = want.Elem
			} else if ga := p.Segments[len(p.Segments)-2].Args; ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil {
				elem = fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			}
			if elem == nil {
				elem = UnitTy
			}
			return fb.lowerDefaultValue(&Type{Kind: TyBox, Elem: elem}, pos), true
		}
		if last == "new" && len(args) == 1 {
			var ew *Type
			if want != nil && want.Kind == TyBox {
				ew = want.Elem
			} else if want != nil && want.Kind == TySlice {
				ew = &Type{Kind: TyArray, Elem: want.Elem}
			} else if want != nil && want.Kind == TyDynTrait {
				ew = want
			}
			v := fb.lowerExpr(args[0], ew)
			fb.markMoved(v)
			bt := &Type{Kind: TyBox, Elem: v.Type()}
			tmp := fb.newTemp(bt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "box_new", Elems: []Operand{v}, Type: bt})
			op := Operand{Kind: OpCopy, Place: tmp}
			if want != nil && want.Kind == TyDynTrait {
				return fb.coerceToDynTrait(op, want), true
			}
			if want != nil && want.Kind == TySlice {
				return fb.coerce(op, want), true
			}
			return op, true
		}

	case "DefaultHasher":
		if (last == "new" || last == "default") && len(args) == 0 {
			return fb.lowerDefaultValue(HasherTy, pos), true
		}

	case "SipHasher":
		// The deprecated std::hash::SipHasher: SipHash-2-4, same interface.
		if (last == "new" || last == "default") && len(args) == 0 {
			tmp := fb.newTemp(HasherTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_new24", Type: HasherTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}

	case "RandomState":
		if (last == "new" || last == "default") && len(args) == 0 {
			return fb.lowerDefaultValue(RandomStateTy, pos), true
		}

	case "fmt":
		// `fmt::write(&mut out, args)`: the args rendered through out's
		// fmt::Write (`write_str`), never an inherent `write_fmt` of out
		// (anstream's `Adapter::write_fmt` calls `fmt::write(&mut self, ..)`).
		isStd := func() bool {
			first := p.Segments[0].Name
			if first == "std" || first == "core" {
				return true
			}
			ip := fb.mod.ImportPath(first)
			return len(ip) >= 1 && (ip[0] == "std" || ip[0] == "core")
		}
		if last == "write" && len(args) == 2 && len(p.Segments) >= 2 && isStd() {
			recv := fb.derefPlaceIfRef(fb.toPlace(fb.lowerExpr(args[0], nil)))
			return fb.lowerStdMethod(recv, &syntax.MethodCallExpr{
				ExprBase: syntax.ExprBase{Pos: pos},
				Recv:     args[0],
				Method:   "write_fmt",
				Args:     args[1:],
			}, want), true
		}

	case "env":
		if last == "args" {
			vt := &Type{Kind: TyVec, Elem: StringTy}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "env_args", Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if (last == "vars" || last == "vars_os") && len(args) == 0 {
			// The (name, value) pairs as a Vec, which MIR iterates like
			// std's Vars (OsString is a String in MIR).
			if op, ok := fb.callShimFnOps("env_vars", nil, nil, want, pos); ok {
				return op, true
			}
		}
		if last == "temp_dir" && len(args) == 0 {
			// PathBuf is a String in MIR.
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "env_temp_dir", Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if (last == "var" || last == "var_os") && len(args) == 1 {
			k := fb.coerce(fb.lowerExpr(args[0], StrTy), StrTy)
			// Err is `std::env::VarError` (NotPresent), matched by build scripts
			// (`Err(VarError::NotPresent) => ..`, libc).
			errTy := StringTy
			if vt := fb.l.resolvePathType(&syntax.Path{Global: true, Segments: []syntax.PathSegment{{Name: "std"}, {Name: "env"}, {Name: "VarError"}}}, fb.mod, nil, nil); vt != nil && vt.Kind == TyEnum {
				errTy = vt
			}
			rt := &Type{Kind: TyResult, Ok: StringTy, Err: errTy}
			if last == "var_os" {
				rt = &Type{Kind: TyOption, Elem: StringTy}
			}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "env_" + last, Elems: []Operand{k}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		// `env::set_var(k, v)` / `env::remove_var(k)`: setenv / unsetenv.
		if (last == "set_var" && len(args) == 2) || (last == "remove_var" && len(args) == 1) {
			ops := make([]Operand, len(args))
			for i, a := range args {
				ops[i] = fb.coerce(fb.lowerExpr(a, StrTy), StrTy)
			}
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "env_" + last, Elems: ops, Type: UnitTy})
			return fb.unitOp(), true
		}

	case "array":
		if last == "from_fn" && len(args) == 1 {
			// `array::from_fn(|i| ..)`: N calls of the closure, in index
			// order, into one array; [T; N] from want or `from_fn::<T, N, _>`.
			var ew *Type
			n := int64(-1)
			if want != nil && want.Kind == TyArray {
				ew, n = want.Elem, want.Len
			} else if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && len(ga.Args) >= 2 && ga.Args[0].Type != nil && ga.Args[1].Const != nil {
				ew = fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
				if v, ok := fb.l.evalConstInt(ga.Args[1].Const, fb.mod, fb.selfTy, fb.tyArgs); ok {
					n = v
				}
			}
			if ew != nil && n >= 0 {
				f := fb.lowerExpr(args[0], &Type{Kind: TyFnPtr, Elems: []*Type{UsizeTy}, Ret: ew})
				if fb.err != nil {
					return fb.unitOp(), true
				}
				fp := fb.toPlace(f)
				fb.markMoved(f)
				ops := make([]Operand, n)
				for i := range ops {
					ops[i] = fb.coerce(fb.lowerIndirectCallOps(Operand{Kind: OpCopy, Place: fp}, []Operand{fb.intOp(int64(i), UsizeTy)}, ew, pos), ew)
					if fb.termSet(fb.cur) || fb.err != nil {
						return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}, true
					}
					fb.holdTemp(ops[i])
				}
				fb.releaseTemps(ops)
				at := &Type{Kind: TyArray, Elem: ew, Len: n}
				tmp := fb.newTemp(at)
				fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggArray, Elems: ops, Type: at})
				fb.emitDropPlace(fp)
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		}

	case "iter":
		if (last == "from_fn" || last == "repeat_with") && len(args) == 1 {
			var fw *Type
			if want != nil && want.Kind == TyDynTrait && last == "from_fn" {
				// `fn f() -> impl Iterator<Item = u64> { from_fn(..) }`: the
				// closure returns Option<Item>.
				if def := fb.l.dynMap[want.Name]; def != nil {
					for _, m := range def.Methods {
						if m.Name == "next" && m.Ret != nil {
							fw = &Type{Kind: TyFnPtr, Ret: m.Ret}
						}
					}
				}
			}
			f := fb.lowerExpr(args[0], fw)
			sname := "FromFn"
			if last == "repeat_with" {
				sname = "RepeatWith"
			}
			tp := &syntax.Path{Global: true, Segments: []syntax.PathSegment{{Name: "core"}, {Name: "iter"}, {Name: sname}}}
			if td, ok := fb.l.cp.ResolveType(tp, fb.mod).(*interp.TypeDef); ok && f.Type() != nil {
				sty := fb.l.instantiateTypeDef(td, []*Type{f.Type()})
				fb.markMoved(f)
				tmp := fb.newTemp(sty)
				fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: sty.Name, Elems: []Operand{f}, Type: sty})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		}
		if last == "once" && len(args) == 1 {
			v := fb.lowerExpr(args[0], nil)
			vt := &Type{Kind: TyVec, Elem: v.Type()}
			vec := fb.newTemp(vt)
			fb.emitAssign(vec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			refP := fb.refOfPlace(vec, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refP}, v}, Type: UnitTy})
			return Operand{Kind: OpCopy, Place: vec}, true
		}
		if last == "repeat_n" && len(args) == 2 {
			return fb.lowerRepeatN(args[0], args[1], want), true
		}
		if last == "empty" && len(args) == 0 {
			elem := I32Ty
			if ga := p.Segments[len(p.Segments)-1].Args; ga != nil && len(ga.Args) > 0 && ga.Args[0].Type != nil && !containsInfer(ga.Args[0].Type) {
				elem = fb.l.resolveType(ga.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			} else if want != nil && want.Kind == TyVec && want.Elem != nil {
				elem = want.Elem
			}
			vt := &Type{Kind: TyVec, Elem: elem}
			vec := fb.newTemp(vt)
			fb.emitAssign(vec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			return Operand{Kind: OpCopy, Place: vec}, true
		}

	case "process":
		// The prelude's std::process leaves are the `__gorust_io::proc_*`
		// shims natively.
		if rest, ok := strings.CutPrefix(last, "__gr_proc_"); ok {
			if op, ok := fb.callShimFn("proc_"+rest, args, want, pos); ok {
				return op, true
			}
		}
		if last == "exit" && len(args) == 1 {
			c := fb.coerce(fb.lowerExpr(args[0], I32Ty), I32Ty)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "process_exit", Elems: []Operand{c}, Type: NeverTy})
			fb.terminate(Terminator{Kind: TermUnreachable})
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}, true
		}
		if last == "abort" && len(args) == 0 {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "process_abort", Type: NeverTy})
			fb.terminate(Terminator{Kind: TermUnreachable})
			return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstUnit, Type: NeverTy}}, true
		}

	case "i8", "u8", "i16", "u16", "i32", "u32", "i64", "u64", "i128", "u128", "isize", "usize", "f32", "f64":
		pt := primTypeByName(prev)
		if last == "from" && len(args) == 1 {
			v := fb.lowerExpr(args[0], nil)
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: v, CastTy: pt, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if (last == "max_value" || last == "min_value") && len(args) == 0 && pt.IsNumeric() {
			c := "MAX"
			if last == "min_value" {
				c = "MIN"
			}
			return fb.lowerExpr(&syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: pos}, Path: &syntax.Path{Pos: pos, Segments: []syntax.PathSegment{{Name: prev, Pos: pos}, {Name: c, Pos: pos}}}}, pt), true
		}
		if last == "try_from" && len(args) == 1 && pt.IsInt() {
			return fb.lowerIntTryConvert(fb.lowerExpr(args[0], nil), pt), true
		}
		if last == "checked_next_power_of_two" && len(args) == 1 && pt.IsUnsignedInt() {
			v := fb.coerce(fb.lowerExpr(args[0], pt), pt)
			ot := &Type{Kind: TyOption, Elem: pt}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_checked_next_power_of_two", Elems: []Operand{v}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "from_bits" && len(args) == 1 && pt.IsFloat() {
			intT := U64Ty
			if pt.Kind == TyF32 {
				intT = U32Ty
			}
			v := fb.coerce(fb.lowerExpr(args[0], intT), intT)
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "float_from_bits", Elems: []Operand{v}, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "from_str" && len(args) == 1 {
			s := fb.coerce(fb.lowerExpr(args[0], StrTy), StrTy)
			rt := fb.l.parseResultType(pt)
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_parse", Elems: []Operand{s}, TyArgs: []*Type{pt}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "from_str_radix" && len(args) == 2 && pt.IsInt() {
			s := fb.coerce(fb.lowerExpr(args[0], StrTy), StrTy)
			r := fb.coerce(fb.lowerExpr(args[1], U32Ty), U32Ty)
			rt := fb.l.parseResultType(pt)
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_parse_radix", Elems: []Operand{s, r}, TyArgs: []*Type{pt}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		if last == "from_le_bytes" || last == "from_be_bytes" || last == "from_ne_bytes" {
			n := int64(4)
			switch pt.Kind {
			case TyI8, TyU8:
				n = 1
			case TyI16, TyU16:
				n = 2
			case TyI64, TyU64, TyF64, TyIsize, TyUsize:
				n = 8
			case TyI128, TyU128:
				n = 16
			}
			arrWant := &Type{Kind: TyArray, Elem: U8Ty, Len: n}
			arr := fb.coerce(fb.lowerExpr(args[0], arrWant), arrWant)
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: prev + "_" + last, Elems: []Operand{arr}, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		// `<u8>::checked_add(*self, *v)` inside `impl CheckedAdd for u8`
		// (num-traits): the primitive's inherent method comes first.
		if fn, st, sub := fb.l.lookupMethod(pt, last); fn != nil && !((pt.IsNumeric() || pt.Kind == TyChar) && isInherentPrimMethod(pt, last)) {
			sub = fb.collectTurboArgs(fn, p.Segments[len(p.Segments)-1].Args, sub)
			if fn.Item != nil && fn.Item.Sig.SelfParam != nil && len(args) >= 1 {
				// The operand has the self parameter's type: `&self` takes `&T`
				// (`Q::equiv(key, ..)` with Q = u8 and `key: &u8`).
				selfWant := st
				if sp := fn.Item.Sig.SelfParam; sp.Ref {
					selfWant = &Type{Kind: TyRef, Elem: st, Mut: sp.Mut}
				} else if sp.Type != nil {
					selfWant = fb.l.resolveType(sp.Type, fn.Mod, st, sub)
				}
				selfOp := fb.coerce(fb.lowerExpr(args[0], selfWant), selfWant)
				return fb.emitUserCall(fn, st, sub, &selfOp, args[1:], want, pos), true
			}
			return fb.emitUserCall(fn, st, sub, nil, args, want, pos), true
		}
		if len(args) >= 1 {
			return fb.lowerMethodCall(&syntax.MethodCallExpr{
				ExprBase: syntax.ExprBase{Pos: pos},
				Recv:     args[0],
				Method:   last,
				Args:     args[1:],
			}, want), true
		}

	case "Formatter":
		if len(args) >= 1 {
			return fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: args[0], Method: last, Args: args[1:]}, want), true
		}

	case "Option":
		if (last == "is_some" || last == "is_none" || last == "unwrap" || last == "cloned" || last == "copied" || last == "as_ref" || last == "as_mut") && len(args) == 1 {
			return fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: args[0], Method: last}, want), true
		}
		if (last == "map" || last == "and_then" || last == "or_else" || last == "unwrap_or" || last == "unwrap_or_else") && len(args) == 2 {
			return fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: args[0], Method: last, Args: args[1:]}, want), true
		}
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
		if (last == "is_ok" || last == "is_err" || last == "ok" || last == "err" || last == "unwrap") && len(args) == 1 {
			return fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: args[0], Method: last}, want), true
		}
		if (last == "map" || last == "map_err" || last == "and_then" || last == "or_else" || last == "unwrap_or" || last == "unwrap_or_else") && len(args) == 2 {
			return fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: args[0], Method: last, Args: args[1:]}, want), true
		}
		if last == "Ok" && len(args) == 1 {
			var okW, errW *Type
			if want != nil && want.Kind == TyResult {
				okW, errW = want.Ok, want.Err
			}
			v := fb.lowerExpr(args[0], okW)
			if errW == nil && len(fb.closureRets) > 0 {
				ct := fb.closureRets[len(fb.closureRets)-1]
				if ct.retTy != nil && ct.retTy.Kind == TyResult && ct.retTy.Err != nil {
					errW = ct.retTy.Err
				}
			}
			if errW == nil && fb.fn != nil && fb.fn.RetType != nil && fb.fn.RetType.Kind == TyResult && fb.fn.RetType.Err != nil {
				errW = fb.fn.RetType.Err
			}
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

// isStdIoTypePath reports whether p (`io::T::f`, or `T::f` with `T`
// imported) names an associated function of the std::io type name.
func (fb *fnBuilder) isStdIoTypePath(p *syntax.Path, name string) bool {
	n := len(p.Segments)
	if n >= 3 && p.Segments[n-3].Name == "io" && p.Segments[n-2].Name == name {
		return true
	}
	tp := &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: p.Segments[:n-1]}
	td, ok := fb.l.cp.ResolveType(tp, fb.mod).(*interp.TypeDef)
	return ok && td.Name == name && td.Mod != nil && td.Mod.Name == "io" && td.Mod.Crate != nil && td.Mod.Crate.Name == "std"
}

// lowerCursorNew lowers `Cursor::new(inner)`. An untyped empty `Vec`
// (`Vec::new()`, `Vec::with_capacity(n)`, `vec![]`) is a `Vec<u8>`: the
// only Cursor<Vec<T>> impls (Read, Write, Seek, BufRead) are for u8.
func (fb *fnBuilder) lowerCursorNew(arg syntax.Expr, want *Type) Operand {
	var hint *Type
	if want != nil && want.Kind == TyStruct {
		if sd := fb.l.structMap[want.Name]; sd != nil && len(sd.Fields) == 2 && sd.Fields[0].Name == "inner" {
			hint = sd.Fields[0].Type
		}
	}
	if hint == nil && isUntypedEmptyVec(arg) {
		hint = &Type{Kind: TyVec, Elem: U8Ty}
	}
	inner := fb.lowerExpr(arg, hint)
	if hint != nil {
		inner = fb.coerce(inner, hint)
	}
	ioMod, _ := fb.l.cp.Std.Root.Types["io"].(*interp.Module)
	cd, _ := ioMod.Types["Cursor"].(*interp.TypeDef)
	ct := fb.l.instantiateTypeDef(cd, []*Type{inner.Type()})
	tmp := fb.newTemp(ct)
	fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: ct.Name, Elems: []Operand{inner, fb.intOp(0, U64Ty)}, Type: ct})
	return Operand{Kind: OpCopy, Place: tmp}
}

// lowerOwnedStrFrom lowers `Arc::<str>::from(s)` / `Rc::from(s)` /
// `Box::<str>::from(s)`: MIR models these as the fat str itself (no count),
// so the value is a copy of the bytes, kept for the program's life.
func (fb *fnBuilder) lowerOwnedStrFrom(arg syntax.Expr) Operand {
	s := fb.coerce(fb.lowerExpr(arg, StrTy), StrTy)
	own := fb.newTemp(StringTy)
	fb.emitAssign(own, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{s}, Type: StringTy})
	if fb.noDropLocals == nil {
		fb.noDropLocals = map[LocalID]bool{}
	}
	fb.noDropLocals[own.Local] = true
	return fb.coerce(Operand{Kind: OpCopy, Place: own}, StrTy)
}

// lowerOwnedSliceFrom lowers `Arc::<[T]>::from(x)` / `Rc::from(x)` /
// `Box::<[T]>::from(x)`: MIR models these as the slice itself, so the value
// owns a copy of the elements (regex-automata's `State(Arc::from(&*repr))`
// outlives the reused builder buffer). A Vec argument is moved in.
func (fb *fnBuilder) lowerOwnedSliceFrom(arg syntax.Expr, elem *Type) Operand {
	var hint *Type
	if elem != nil {
		hint = &Type{Kind: TySlice, Elem: elem}
	}
	v := fb.lowerExpr(arg, hint)
	vt := v.Type()
	for vt != nil && vt.Kind == TyRef && vt.Elem != nil && (vt.Elem.Kind == TyVec || vt.Elem.Kind == TyArray) {
		v = Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(v))}
		vt = v.Type()
	}
	var own Operand
	switch {
	case vt != nil && vt.Kind == TyVec:
		fb.markMoved(v)
		own = v
	case vt != nil && (vt.Kind == TySlice || vt.Kind == TyArray):
		vp := fb.toPlace(v)
		own = fb.sliceToVec(Operand{Kind: OpCopy, Place: vp}, vp)
	default:
		return v
	}
	op := fb.toPlace(own)
	if fb.noDropLocals == nil {
		fb.noDropLocals = map[LocalID]bool{}
	}
	if len(op.Projs) == 0 {
		fb.noDropLocals[op.Local] = true
	}
	return fb.coerce(Operand{Kind: OpCopy, Place: op}, &Type{Kind: TySlice, Elem: op.Type.Elem})
}

// fromImplArgMismatch reports that fn is a `From<X>::from` whose X plainly is
// not the argument's type (regex's `impl From<Match<'h>> for &'h str` is no
// candidate for `<&str>::from(other_str)`).
func (fb *fnBuilder) fromImplArgMismatch(fn *interp.FnDef, name string, args []syntax.Expr) bool {
	if name != "from" || len(args) != 1 || fn.Impl == nil || fn.Impl.TraitPath == nil || len(fn.Impl.TraitPath.Segments) == 0 {
		return false
	}
	ga := fn.Impl.TraitPath.Segments[len(fn.Impl.TraitPath.Segments)-1].Args
	if ga == nil || len(ga.Args) != 1 || ga.Args[0].Type == nil {
		return false
	}
	at := fb.syntacticExprType(args[0])
	if at == nil {
		return false
	}
	sub := map[string]*Type{}
	for _, gp := range fn.Impl.Item.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			return false
		}
	}
	xt := fb.l.resolveType(ga.Args[0].Type, fn.Mod, nil, sub)
	if xt == nil {
		return false
	}
	for at.Kind == TyRef && at.Elem != nil && xt.Kind != TyRef {
		at = at.Elem
	}
	return xt.Kind != at.Kind || ((xt.Kind == TyStruct || xt.Kind == TyEnum) && xt.Name != at.Name)
}

// lowerChainByRef lowers `a.chain(&mut it)` with `it` a std iterator held in
// a place (slice / vec / range iterator) to the prelude's lazy ChainByRef:
// a materialized chain would copy `it` and leave it unadvanced.
func (fb *fnBuilder) lowerChainByRef(base Place, e *syntax.MethodCallExpr) (Operand, bool) {
	re, ok := unwrapParens(e.Args[0]).(*syntax.RefExpr)
	if !ok || !re.Mut {
		return Operand{}, false
	}
	switch unwrapParens(re.X).(type) {
	case *syntax.PathExpr, *syntax.FieldExpr:
	default:
		return Operand{}, false
	}
	if base.Type == nil || !fb.isStdIterPlace(base.Type) && !(base.Type.Kind == TyStruct && fb.hasIterNext(base.Type)) {
		return Operand{}, false
	}
	tp := &syntax.Path{Global: true, Segments: []syntax.PathSegment{{Name: "core"}, {Name: "iter"}, {Name: "ChainByRef"}}}
	td, ok := fb.l.cp.ResolveType(tp, fb.mod).(*interp.TypeDef)
	if !ok {
		return Operand{}, false
	}
	xp := fb.derefRefsAndGuards(fb.lowerPlace(re.X))
	if !fb.isStdIterPlace(xp.Type) {
		return Operand{}, false
	}
	a := Operand{Kind: OpCopy, Place: base}
	fb.markMoved(a)
	b := Operand{Kind: OpCopy, Place: fb.refOfPlace(xp, true)}
	sty := fb.l.instantiateTypeDef(td, []*Type{base.Type, b.Type()})
	tmp := fb.newTemp(sty)
	fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: sty.Name, Elems: []Operand{a, b}, Type: sty})
	return Operand{Kind: OpCopy, Place: tmp}, true
}

func (fb *fnBuilder) hasIterNext(t *Type) bool {
	fn, _, _ := fb.l.lookupTraitMethod(t, "Iterator", "next")
	return fn != nil
}

// wrapBorrowedKey turns a map lookup by the borrowed form of a newtype key
// (`HashMap<State, _>::get(&[u8])` with `struct State(Arc<[u8]>)` and
// `impl Borrow<[u8]> for State`, regex-automata) into the key type itself:
// the single field holds the same value, so hashing and equality agree.
func (fb *fnBuilder) wrapBorrowedKey(k Operand, keyTy *Type) Operand {
	kt := k.Type()
	if kt != nil && keyTy != nil && keyTy.Kind == TyEnum && !TypeEq(kt, keyTy) {
		// `HashMap<Cow<str>, _>::get("abc")`: a borrowed Cow over the lookup
		// value (std's Borrow<str> for Cow<str>; hashing and equality agree).
		if en := fb.l.enumMap[keyTy.Name]; en != nil && strings.HasPrefix(keyTy.Name, "gr_ty_std__Cow") {
			for vi, v := range en.Variants {
				if v.Name == "Borrowed" && len(v.Fields) == 1 && TypeEq(v.Fields[0].Type, kt) {
					tmp := fb.newTemp(keyTy)
					fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: keyTy.Name, VariantIdx: vi, Elems: []Operand{k}, Type: keyTy})
					if fb.noDropLocals == nil {
						fb.noDropLocals = map[LocalID]bool{}
					}
					fb.noDropLocals[tmp.Local] = true
					return Operand{Kind: OpCopy, Place: tmp}
				}
			}
		}
		return k
	}
	if kt == nil || keyTy == nil || keyTy.Kind != TyStruct || TypeEq(kt, keyTy) {
		return k
	}
	st := fb.l.structMap[keyTy.Name]
	if st == nil || len(st.Fields) != 1 {
		return k
	}
	ft := st.Fields[0].Type
	same := TypeEq(ft, kt) || ft.Kind == TySlice && kt.Kind == TySlice && TypeEq(ft.Elem, kt.Elem) || ft.Kind == TyStr && kt.Kind == TyStr
	if !same {
		return k
	}
	tmp := fb.newTemp(keyTy)
	fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: keyTy.Name, Elems: []Operand{fb.coerce(k, ft)}, Type: keyTy})
	// The key view borrows the caller's bytes; it owns nothing.
	if fb.noDropLocals == nil {
		fb.noDropLocals = map[LocalID]bool{}
	}
	fb.noDropLocals[tmp.Local] = true
	return Operand{Kind: OpCopy, Place: tmp}
}

// lowerSliceFromRef lowers `slice::from_ref(r)` / `from_mut(r)`: a
// one-element slice viewing *r. With the slice wanted as `&[T]` and r a
// `&Box<T>` (regex-syntax HirKind::subs), r deref-coerces to `&T` first.
func (fb *fnBuilder) lowerSliceFromRef(arg syntax.Expr, mut bool, want *Type) Operand {
	v := fb.lowerExpr(arg, nil)
	elemT := U8Ty
	if v.Type() != nil && (v.Type().Kind == TyRef || v.Type().Kind == TyPtr) && v.Type().Elem != nil {
		elemT = v.Type().Elem
		if want != nil && want.Kind == TySlice && want.Elem != nil && v.Type().Kind == TyRef {
			p := fb.derefPlace(fb.toPlace(v))
			moved := false
			for !TypeEq(elemT, want.Elem) && (elemT.Kind == TyBox || elemT.Kind == TyRef) && elemT.Elem != nil {
				p = fb.derefPlace(p)
				elemT = elemT.Elem
				moved = true
			}
			if moved {
				v = Operand{Kind: OpCopy, Place: fb.refOfPlace(p, mut)}
			}
		}
	} else if v.Type() != nil {
		elemT = v.Type()
		vp := fb.toPlace(v)
		v = Operand{Kind: OpCopy, Place: fb.refOfPlace(vp, mut)}
	}
	pt := &Type{Kind: TyPtr, Elem: elemT, Mut: mut}
	ptrTmp := fb.newTemp(pt)
	fb.emitAssign(ptrTmp, Rvalue{Kind: RvCast, Left: v, CastTy: pt, Type: pt})
	st := &Type{Kind: TySlice, Elem: elemT, Mut: mut}
	tmp := fb.newTemp(st)
	fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_from_raw_parts", Elems: []Operand{{Kind: OpCopy, Place: ptrTmp}, fb.intOp(1, UsizeTy)}, Type: st})
	return Operand{Kind: OpCopy, Place: tmp}
}

func isUntypedEmptyVec(e syntax.Expr) bool {
	switch x := unwrapParens(e).(type) {
	case *syntax.CallExpr:
		pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
			return false
		}
		segs := pe.Path.Segments
		ty, fn := segs[len(segs)-2], segs[len(segs)-1].Name
		return ty.Name == "Vec" && ty.Args == nil && (fn == "new" || fn == "with_capacity")
	case *syntax.MacroExpr:
		m := x.Mac
		return m != nil && m.Path != nil && len(m.Path.Segments) == 1 && m.Path.Segments[0].Name == "vec" && len(m.Tokens) == 0
	}
	return false
}

// unsignedOf is the unsigned integer type of t's width (t itself when
// already unsigned).
func unsignedOf(t *Type) *Type {
	switch t.Kind {
	case TyI8:
		return U8Ty
	case TyI16:
		return U16Ty
	case TyI32:
		return U32Ty
	case TyI64:
		return U64Ty
	case TyI128:
		return U128Ty
	case TyIsize:
		return UsizeTy
	}
	return t
}

// aliasTargetInferPath returns the path of a type alias's target with every
// argument that mentions one of the alias's parameters replaced by `_`
// (`type Bucket<T> = inner::Bucket<T, ()>` gives `inner::Bucket<_, ()>`);
// nil when the target is not a plain path.
func aliasTargetInferPath(ta *interp.TypeAlias) *syntax.Path {
	pt, ok := ta.Item.Type.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	params := map[string]bool{}
	for _, g := range ta.Generics {
		params[g] = true
	}
	segs := append([]syntax.PathSegment{}, pt.Path.Segments...)
	lastSeg := &segs[len(segs)-1]
	if lastSeg.Args != nil && !lastSeg.Args.Paren {
		ga := &syntax.GenericArgs{Args: append([]syntax.GenericArg{}, lastSeg.Args.Args...)}
		for i, a := range ga.Args {
			if a.Type == nil {
				continue
			}
			mentions := false
			interp.VisitSyntax(a.Type, func(n any) bool {
				if p, ok := n.(*syntax.PathType); ok && p.Path != nil && len(p.Path.Segments) == 1 && params[p.Path.Segments[0].Name] {
					mentions = true
				}
				return !mentions
			})
			if mentions {
				ga.Args[i].Type = &syntax.InferType{}
			}
		}
		lastSeg.Args = ga
	}
	return &syntax.Path{Pos: pt.Path.Pos, Global: pt.Path.Global, Segments: segs}
}

// isPureUntypedCast reports `x.cast()` without a turbofish whose receiver is
// a chain of paths, fields and argument-less method calls (`ptr`,
// `self.ctrl.as_ptr()`): no effects, its target type left to inference.
func isPureUntypedCast(e syntax.Expr) bool {
	mc, ok := unwrapParens(e).(*syntax.MethodCallExpr)
	if !ok || mc.Method != "cast" || mc.Turbo != nil || len(mc.Args) != 0 {
		return false
	}
	for r := unwrapParens(mc.Recv); ; {
		switch x := r.(type) {
		case *syntax.PathExpr:
			return true
		case *syntax.FieldExpr:
			r = unwrapParens(x.X)
		case *syntax.MethodCallExpr:
			if len(x.Args) != 0 {
				return false
			}
			r = unwrapParens(x.Recv)
		default:
			return false
		}
	}
}

// genericArgsHaveInfer reports whether ga holds a `_` type argument.
func genericArgsHaveInfer(ga *syntax.GenericArgs) bool {
	for _, a := range ga.Args {
		if _, ok := a.Type.(*syntax.InferType); ok {
			return true
		}
	}
	return false
}

// isCharPredPattern reports a str pattern that is a char predicate: a
// closure, a `char::is_*` function, or an array (or borrowed array) of chars.
func isCharPredPattern(e syntax.Expr) bool {
	switch x := unwrapParens(e).(type) {
	case *syntax.ClosureExpr:
		return true
	case *syntax.PathExpr:
		p := x.Path
		return p != nil && p.QSelf == nil && len(p.Segments) == 2 && p.Segments[0].Name == "char" && strings.HasPrefix(p.Segments[1].Name, "is_")
	case *syntax.ArrayExpr:
		return len(x.Elems) > 0
	case *syntax.RefExpr:
		return isCharPredPattern(x.X)
	case *syntax.IndexExpr:
		if _, isRange := x.Index.(*syntax.RangeExpr); isRange {
			return isCharPredPattern(x.X)
		}
	}
	return false
}

// charPredMatchExpr is the loop `str::matches` / `match_indices` run for a
// char predicate pattern over the local `__gr_split_s`: the matched chars as
// &str slices (with their offsets when indices) in a Vec, left to right.
func charPredMatchExpr(pat syntax.Expr, pos syntax.Pos, indices bool) syntax.Expr {
	test := charPredTest(pat)
	elemTy, item := "&str", "&__gr_split_s[__gr_split_i..__gr_split_i + __gr_split_c.len_utf8()]"
	if indices {
		elemTy, item = "(usize, &str)", "(__gr_split_i, "+item+")"
	}
	src := "fn __gr_t() { {\n" +
		"let __gr_split_p = ();\n" +
		"let mut __gr_split_v: Vec<" + elemTy + "> = Vec::new();\n" +
		"for (__gr_split_i, __gr_split_c) in __gr_split_s.char_indices() {\n" +
		"if " + test + " { __gr_split_v.push(" + item + "); }\n" +
		"}\n" +
		"__gr_split_v\n" +
		"} }\n"
	f, err := syntax.ParseFile("<matches>", src, syntax.Edition2021)
	if err != nil || len(f.Items) != 1 {
		panic(fmt.Sprintf("mir: matches template: %v", err))
	}
	body := f.Items[0].(*syntax.FnItem).Body
	blk := body.Stmts[0].(*syntax.ExprStmt).Expr.(*syntax.BlockExpr)
	blk.Stmts[0].(*syntax.LetStmt).Init = pat
	return blk
}

// lowerStrPredTemplate lowers a template over the str receiver (`__gr_split_s`).
func (fb *fnBuilder) lowerStrPredTemplate(base Place, bty *Type, blk syntax.Expr, vt *Type) Operand {
	s := Operand{Kind: OpCopy, Place: base}
	if bty.Kind == TyString {
		s = fb.coerce(s, StrTy)
	}
	sP := fb.toPlace(s)
	fb.pushScope()
	sID := fb.newLocal("__gr_split_s", StrTy, false)
	fb.emitAssign(Place{Local: sID, Type: StrTy}, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: sP}, Type: StrTy})
	fb.bindName("__gr_split_s", sID)
	v := fb.lowerExpr(blk, vt)
	fb.popScope()
	return v
}

// charPredSplitExpr builds the loop `str::split` runs for a char predicate
// pattern pat over the local `__gr_split_s`, yielding the parts as a Vec.
func charPredSplitExpr(pat syntax.Expr, pos syntax.Pos) syntax.Expr {
	test := charPredTest(pat)
	src := "fn __gr_t() { {\n" +
		"let __gr_split_p = ();\n" +
		"let mut __gr_split_v: Vec<&str> = Vec::new();\n" +
		"let mut __gr_split_st: usize = 0;\n" +
		"for (__gr_split_i, __gr_split_c) in __gr_split_s.char_indices() {\n" +
		"if " + test + " { __gr_split_v.push(&__gr_split_s[__gr_split_st..__gr_split_i]); __gr_split_st = __gr_split_i + __gr_split_c.len_utf8(); }\n" +
		"}\n" +
		"__gr_split_v.push(&__gr_split_s[__gr_split_st..]);\n" +
		"__gr_split_v\n" +
		"} }\n"
	f, err := syntax.ParseFile("<split>", src, syntax.Edition2021)
	if err != nil || len(f.Items) != 1 {
		panic(fmt.Sprintf("mir: split template: %v", err))
	}
	body := f.Items[0].(*syntax.FnItem).Body
	blk := body.Stmts[0].(*syntax.ExprStmt).Expr.(*syntax.BlockExpr)
	blk.Stmts[0].(*syntax.LetStmt).Init = pat
	return blk
}

// charPredTest is the test a char predicate pattern runs on `__gr_split_c`:
// a call for a closure or `char::is_*` fn, else membership in the char array.
func charPredTest(pat syntax.Expr) string {
	switch unwrapParens(pat).(type) {
	case *syntax.ClosureExpr, *syntax.PathExpr:
		return "__gr_split_p(__gr_split_c)"
	}
	return "__gr_split_p.contains(&__gr_split_c)"
}

// isInherentPrimMethod reports whether the primitive t (behind references)
// has an inherent method name: float-only methods (`to_bits`, `sqrt`, ..)
// are not inherent on integers, integer-only ones (`wrapping_add`,
// `count_ones`, ..) not on floats, and the ASCII ones only on u8 and char,
// so a user trait's same-named method applies there (regex-automata's
// `I32::to_bits`).
func isInherentPrimMethod(t *Type, name string) bool {
	for t != nil && t.Kind == TyRef {
		t = t.Elem
	}
	if t == nil {
		return false
	}
	isFloat, isInt := t.IsFloat(), t.IsInt()
	switch name {
	case "wrapping_add", "wrapping_sub", "wrapping_mul", "wrapping_div", "wrapping_rem", "wrapping_neg", "wrapping_abs", "wrapping_shl", "wrapping_shr",
		"saturating_add", "saturating_sub", "saturating_mul", "saturating_div", "saturating_neg", "saturating_abs",
		"checked_add", "checked_sub", "checked_mul", "checked_div", "checked_rem", "checked_neg", "checked_shl", "checked_shr",
		"overflowing_add", "overflowing_sub", "overflowing_mul", "overflowing_neg", "overflowing_shl", "overflowing_shr",
		"carrying_add", "borrowing_sub", "widening_mul", "unsigned_abs", "abs_diff",
		"checked_rem_euclid", "checked_div_euclid", "wrapping_rem_euclid", "wrapping_div_euclid", "div_ceil",
		"leading_zeros", "trailing_zeros", "count_ones", "count_zeros", "leading_ones", "trailing_ones",
		"reverse_bits", "swap_bytes", "rotate_left", "rotate_right", "to_le", "to_be",
		"is_power_of_two", "next_power_of_two", "from_str_radix", "from_le_bytes", "from_be_bytes", "from_ne_bytes",
		"checked_pow", "saturating_pow", "wrapping_pow", "overflowing_pow", "isqrt", "ilog", "ilog2", "ilog10",
		"checked_ilog2", "checked_ilog10", "min_value", "max_value":
		return isInt
	case "to_bits", "is_nan", "is_infinite", "is_finite", "is_normal", "is_subnormal", "is_sign_positive", "is_sign_negative", "classify",
		"mul_add", "hypot", "atan2", "copysign", "cbrt", "exp2", "log", "log2", "log10",
		"sqrt", "floor", "ceil", "round", "trunc", "fract", "sin", "cos", "tan", "tanh", "exp", "ln", "powi", "powf":
		return isFloat
	case "is_positive", "is_negative":
		// Signed integers only (floats have is_sign_positive / negative):
		// `F::is_negative(bits)` on a float param is a trait's (zmij).
		return isInt && !t.IsUnsignedInt()
	case "pow":
		return isInt
	case "rem_euclid", "div_euclid", "signum", "abs", "min", "max", "clamp",
		"to_le_bytes", "to_be_bytes", "to_ne_bytes":
		return isInt || isFloat
	case "is_ascii", "is_ascii_digit", "is_ascii_hexdigit", "is_ascii_alphabetic", "is_ascii_alphanumeric", "is_ascii_whitespace", "is_ascii_lowercase", "is_ascii_uppercase", "to_ascii_lowercase", "to_ascii_uppercase":
		return t.Kind == TyU8 || t.Kind == TyChar
	}
	return false
}

// refImplViaStrPath reports whether `str::m` (typePath `str`) would reach fn
// through an impl for `&str`: MIR's one TyStr is both, but the path names
// `str`'s own methods (`str::len(self)` inside `impl Len for &str` is the
// inherent len, not the impl's).
func refImplViaStrPath(typePath *syntax.Path, fn *interp.FnDef) bool {
	if len(typePath.Segments) != 1 || typePath.Segments[0].Name != "str" || fn == nil || fn.Impl == nil || fn.Impl.Item == nil {
		return false
	}
	_, isRef := fn.Impl.Item.SelfTy.(*syntax.RefType)
	return isRef
}

// boundParamOffers reports whether t (behind references) is the instantiation
// of one of the current fn's type params whose bounds provide method: there the
// receiver was typed as the param (`|x: &T| x.is_ascii()` with `T: Unit`), so
// rustc picks the bound trait's method, not the primitive's inherent one.
func (fb *fnBuilder) boundParamOffers(t *Type, method string) bool {
	for t != nil && t.Kind == TyRef {
		t = t.Elem
	}
	if t == nil {
		return false
	}
	for name, ty := range fb.tyArgs {
		if ty == nil || !TypeEq(ty, t) {
			continue
		}
		for _, b := range fb.typeParamBounds(name) {
			if fn, _, _ := fb.l.lookupTraitMethod(t, b.traitName, method); fn != nil {
				return true
			}
		}
	}
	return false
}

// isPrimRecv reports whether t, behind any references, is a numeric, char or
// bool type: their inherent methods (`is_ascii`, `abs`, ..) win over a user
// trait's method of the same name (idna's `PunycodeCodeUnit::is_ascii` for
// char) unless a generic bound picks the trait.
func isPrimRecv(t *Type) bool {
	for t != nil && t.Kind == TyRef {
		t = t.Elem
	}
	return t != nil && (t.IsNumeric() || t.Kind == TyChar || t.Kind == TyBool)
}

// Stable inherent methods of str/String and slices/Vec that user extension traits
// commonly shadow by name. Rust resolves the inherent method first, so these win
// over trait methods on those receivers. (Unstable inherent methods such as
// `<[T]>::take` do not: rustc keeps the stable trait method.)
var (
	strInherentMethods = map[string]bool{
		"as_bytes": true, "as_ptr": true, "len": true, "is_empty": true, "chars": true, "char_indices": true,
		"bytes": true, "lines": true, "split_whitespace": true, "starts_with": true, "ends_with": true,
		"contains": true, "find": true, "rfind": true, "split": true, "rsplit": true, "splitn": true,
		"trim": true, "trim_start": true, "trim_end": true, "to_lowercase": true, "to_uppercase": true,
		"to_ascii_lowercase": true, "to_ascii_uppercase": true, "parse": true, "get": true,
		"is_char_boundary": true, "split_at": true, "repeat": true, "replace": true,
		"eq_ignore_ascii_case": true, "encode_utf16": true, "strip_prefix": true, "strip_suffix": true,
		"split_once": true, "rsplit_once": true,
	}
	stringInherentMethods = map[string]bool{
		"as_str": true, "push": true, "push_str": true, "capacity": true, "clear": true, "truncate": true,
		"pop": true, "insert": true, "remove": true, "as_mut_str": true, "into_bytes": true,
	}
	sliceInherentMethods = map[string]bool{
		"iter": true, "iter_mut": true, "first": true, "last": true, "get": true, "get_mut": true,
		"split_at": true, "split_first": true, "split_last": true, "contains": true, "to_vec": true,
		"windows": true, "chunks": true, "sort": true, "sort_by": true, "binary_search": true,
		"reverse": true, "swap": true, "copy_from_slice": true, "fill": true, "len": true,
		"is_empty": true, "starts_with": true, "ends_with": true, "as_ptr": true,
	}
	vecInherentMethods = map[string]bool{
		"push": true, "pop": true, "insert": true, "remove": true, "extend_from_slice": true,
		"truncate": true, "clear": true, "capacity": true, "reserve": true, "drain": true,
		"retain": true, "dedup": true, "as_slice": true,
	}
)

// stdInherentMethod reports whether name is a stable inherent std method of the
// builtin receiver t (seen through references).
func stdInherentMethod(t *Type, name string) bool {
	for t != nil && t.Kind == TyRef {
		t = t.Elem
	}
	if t == nil {
		return false
	}
	switch t.Kind {
	case TyStr:
		return strInherentMethods[name]
	case TyString:
		return strInherentMethods[name] || stringInherentMethods[name]
	case TySlice, TyArray:
		return sliceInherentMethods[name]
	case TyVec:
		if t.IterView {
			// vec::IntoIter and friends: only the slice views are inherent.
			return name == "as_slice" || name == "as_mut_slice"
		}
		return sliceInherentMethods[name] || vecInherentMethods[name]
	}
	return false
}

// literalRecvType types an unsuffixed numeric literal receiver (`5.meow()`)
// the way rustc's inference does: when the method comes from a user impl
// on exactly one numeric type of the literal's kind (and not on its
// default i32 / f64), the literal takes that type. Else nil.
func (fb *fnBuilder) literalRecvType(e *syntax.MethodCallExpr) *Type {
	r := unwrapParens(e.Recv)
	if u, ok := r.(*syntax.UnaryExpr); ok && u.Op == "-" {
		r = unwrapParens(u.X)
	}
	lit, ok := r.(*syntax.LitExpr)
	if !ok || lit.Suffix != "" || lit.Kind != syntax.LitInt && lit.Kind != syntax.LitFloat {
		return nil
	}
	return fb.uniqueNumericImplType(e.Method, lit.Kind == syntax.LitFloat)
}

// uniqueNumericImplType is the one numeric type (integer, or float when
// float) whose user impls provide method, when that is not the literal
// default (i32 / f64). Else nil.
func (fb *fnBuilder) uniqueNumericImplType(method string, float bool) *Type {
	cands := []*Type{I32Ty, I8Ty, I16Ty, I64Ty, I128Ty, IsizeTy, U8Ty, U16Ty, U32Ty, U64Ty, U128Ty, UsizeTy}
	if float {
		cands = []*Type{F64Ty, F32Ty}
	}
	var found *Type
	for i, t := range cands {
		fn, _, _ := fb.l.lookupMethodIn(t, method, fb.mod)
		if fn == nil || fn.Item == nil {
			continue
		}
		if i == 0 || found != nil {
			return nil
		}
		found = t
	}
	return found
}

// litMethodLetHint types `let x = Box::new(3)` (any `Box::new` / `Rc::new`
// nesting around an unsuffixed literal) from a later `x.m()`: the literal
// takes the one numeric type whose user impls provide m, as rustc's method
// probe through the boxes does. Else nil.
func (fb *fnBuilder) litMethodLetHint(name string, init syntax.Expr, rest []syntax.Stmt) *Type {
	var shape func(e syntax.Expr) (wrap []TypeKind, lit *syntax.LitExpr)
	shape = func(e syntax.Expr) ([]TypeKind, *syntax.LitExpr) {
		switch x := unwrapParens(e).(type) {
		case *syntax.LitExpr:
			if x.Suffix == "" && (x.Kind == syntax.LitInt || x.Kind == syntax.LitFloat) {
				return nil, x
			}
		case *syntax.CallExpr:
			pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr)
			if !ok || len(x.Args) != 1 || len(pe.Path.Segments) != 2 || pe.Path.Segments[1].Name != "new" {
				return nil, nil
			}
			k := TyBox
			switch pe.Path.Segments[0].Name {
			case "Box":
			case "Rc":
				k = TyRc
			default:
				return nil, nil
			}
			w, l := shape(x.Args[0])
			return append(w, k), l
		}
		return nil, nil
	}
	wrap, lit := shape(init)
	if lit == nil {
		return nil
	}
	var method string
	var visit func(node any)
	visit = func(node any) {
		interp.VisitSyntax(node, func(n any) bool {
			if method != "" {
				return false
			}
			switch m := n.(type) {
			case *syntax.MacroStmt:
				// `assert_eq!(x.double(), 6)`: look into the expansion.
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
			case *syntax.MethodCallExpr:
				if pe, ok := unwrapParens(m.Recv).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name {
					method = m.Method
				}
			}
			return method == ""
		})
	}
	for _, st := range rest {
		if visit(st); method != "" {
			break
		}
	}
	if method == "" {
		return nil
	}
	// K qualifies when K, or K under some of the receiver's boxes (`impl
	// double for Box<usize>`), has a user method of that name.
	cands := []*Type{I32Ty, I8Ty, I16Ty, I64Ty, I128Ty, IsizeTy, U8Ty, U16Ty, U32Ty, U64Ty, U128Ty, UsizeTy}
	if lit.Kind == syntax.LitFloat {
		cands = []*Type{F64Ty, F32Ty}
	}
	var found *Type
	for i, c := range cands {
		t, ok := c, false
		for d := 0; d <= len(wrap) && !ok; d++ {
			if fn, _, _ := fb.l.lookupMethodIn(t, method, fb.mod); fn != nil && fn.Item != nil {
				ok = true
			}
			if d < len(wrap) {
				t = &Type{Kind: wrap[d], Elem: t}
			}
		}
		if !ok {
			continue
		}
		if i == 0 || found != nil {
			return nil
		}
		found = c
	}
	if found == nil {
		return nil
	}
	t := found
	for _, k := range wrap {
		t = &Type{Kind: k, Elem: t}
	}
	return t
}

// isTraitAssocCall reports `Trait::f(..)`: a call whose path names a trait's
// function (so its Self comes from the expected type).
func (fb *fnBuilder) isTraitAssocCall(e syntax.Expr) bool {
	ce, ok := unwrapParens(e).(*syntax.CallExpr)
	if !ok {
		return false
	}
	pe, ok := unwrapParens(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) < 2 {
		return false
	}
	_, isTr := fb.l.cp.ResolveType(&syntax.Path{Segments: pe.Path.Segments[:len(pe.Path.Segments)-1]}, fb.mod).(*interp.TraitDef)
	return isTr
}

// refRecvProbe finds, for a reference receiver, a trait method implemented
// for a reference type (`impl Trait for &&Foo`) at the autoderef step whose
// type it names, by value (`self`) or autoref (`&self`) - the steps rustc's
// probe tries before reaching Foo's own methods. Impls whose Self is not
// written as a reference are left to the ordinary lookup.
func (l *lowerer) refRecvProbe(recv *Type, name string, mod *interp.Module) (*interp.FnDef, *Type, map[string]*Type, int) {
	find := func(self *Type, byRef bool) (*interp.FnDef, map[string]*Type) {
		for _, tr := range l.allTraits {
			if !l.traitInScope(tr, mod) {
				continue
			}
			tf := tr.Fns[name]
			for _, im := range tr.Impls {
				if _, isRef := im.SelfAST.(*syntax.RefType); !isRef {
					continue
				}
				fn := im.Fns[name]
				if fn == nil {
					fn = tf
				}
				if fn == nil || fn.Item == nil || fn.Item.Sig.SelfParam == nil {
					continue
				}
				sp := fn.Item.Sig.SelfParam
				if sp.Type != nil || sp.Ref != byRef {
					continue
				}
				if sub, ok := l.matchImplSelf(im, self); ok && l.implBoundsMatch(im, sub) {
					return fn, sub
				}
			}
		}
		return nil, nil
	}
	u := recv
	for steps := 0; u != nil && u.Kind == TyRef && steps < 8; steps++ {
		// At step U = &T the by-value receivers include T's own `&self`
		// methods, inherent or trait (`Foo::tag(&self)` on `f: &Foo` beats
		// `impl Tag for &Foo`; `impl Writeable for str` beats `impl<T>
		// Writeable for &T` on a `&str`): T's method, called on *U.
		if fn, st, sub := l.lookupMethodIn(u.Elem, name, mod); fn != nil && st != nil && TypeEq(st, u.Elem) &&
			fn.Item != nil && fn.Item.Sig.SelfParam != nil && fn.Item.Sig.SelfParam.Ref && fn.Item.Sig.SelfParam.Type == nil {
			return fn, st, sub, steps + 1
		}
		if fn, sub := find(u, false); fn != nil {
			return fn, u, sub, steps
		}
		if fn, sub := find(u, true); fn != nil {
			return fn, u, sub, steps
		}
		u = u.Elem
	}
	return nil, nil, nil, 0
}

// boxRecvProbe finds the trait method `name` for a Box receiver the way
// rustc's probe does: for each autoderef step U (recv, *recv, ..), first a
// by-value receiver (`self` with Self = U, `self: Box<Self>` with U =
// Box<Self>), then `&self` / `&mut self` with Self = U. It returns the
// method, its Self, the impl substitution and the number of derefs to U.
// Only traits in scope at the call (mod) are candidates.
func (l *lowerer) boxRecvProbe(recv *Type, name string, mod *interp.Module) (*interp.FnDef, *Type, map[string]*Type, int) {
	find := func(self *Type, want func(sp *syntax.SelfParam) bool) (*interp.FnDef, map[string]*Type) {
		for _, tr := range l.allTraits {
			if !l.traitInScope(tr, mod) {
				continue
			}
			tf := tr.Fns[name]
			for _, im := range tr.Impls {
				fn := im.Fns[name]
				if fn == nil {
					fn = tf
				}
				if fn == nil || fn.Item == nil || fn.Item.Sig.SelfParam == nil || !want(fn.Item.Sig.SelfParam) {
					continue
				}
				if sub, ok := l.matchImplSelf(im, self); ok {
					return fn, sub
				}
			}
		}
		return nil, nil
	}
	isBoxSelf := func(t syntax.Type) bool {
		pt, ok := t.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return false
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Name != "Box" || last.Args == nil || len(last.Args.Args) != 1 {
			return false
		}
		in, ok := last.Args.Args[0].Type.(*syntax.PathType)
		return ok && in.Path != nil && len(in.Path.Segments) == 1 && in.Path.Segments[0].Name == "Self"
	}
	u := recv
	for steps := 0; u != nil && steps < 8; steps++ {
		if fn, sub := find(u, func(sp *syntax.SelfParam) bool { return sp.Type == nil && !sp.Ref }); fn != nil {
			return fn, u, sub, steps
		}
		if u.Kind == TyBox && u.Elem != nil {
			if fn, sub := find(u.Elem, func(sp *syntax.SelfParam) bool { return sp.Type != nil && isBoxSelf(sp.Type) }); fn != nil {
				return fn, u.Elem, sub, steps
			}
		}
		// Other typed receivers (`self: Box<Box<usize>>` in `impl T for
		// Box<usize>`): for a non-generic impl, the declared type with Self
		// = the impl's type must be U.
		for _, tr := range l.allTraits {
			if !l.traitInScope(tr, mod) {
				continue
			}
			for _, im := range tr.Impls {
				fn := im.Fns[name]
				if fn == nil || fn.Item == nil || fn.Item.Sig.SelfParam == nil || fn.Item.Sig.SelfParam.Type == nil || isBoxSelf(fn.Item.Sig.SelfParam.Type) ||
					im.Item == nil || len(im.Item.Generics.Params) > 0 || im.SelfAST == nil {
					continue
				}
				st := l.resolveType(im.SelfAST, im.Mod, nil, nil)
				if st != nil && TypeEq(l.resolveType(fn.Item.Sig.SelfParam.Type, fn.Mod, st, nil), u) {
					return fn, st, map[string]*Type{}, steps
				}
			}
		}
		if fn, sub := find(u, func(sp *syntax.SelfParam) bool { return sp.Type == nil && sp.Ref }); fn != nil {
			return fn, u, sub, steps
		}
		if u.Kind != TyBox {
			break
		}
		u = u.Elem
	}
	return nil, nil, nil, 0
}

// repeatTakeParts matches `repeat(x).take(n)` (`iter::repeat`, through any
// `std::` / `core::` prefix or a `use` of it) and returns x and n.
func repeatTakeParts(e *syntax.MethodCallExpr) (elem, count syntax.Expr, ok bool) {
	if e.Method != "take" || len(e.Args) != 1 {
		return nil, nil, false
	}
	ce, isCall := unwrapParens(e.Recv).(*syntax.CallExpr)
	if !isCall || len(ce.Args) != 1 {
		return nil, nil, false
	}
	pe, isPath := unwrapParens(ce.Fn).(*syntax.PathExpr)
	if !isPath || pe.Path == nil || pe.Path.QSelf != nil {
		return nil, nil, false
	}
	segs := pe.Path.Segments
	if segs[len(segs)-1].Name != "repeat" || (len(segs) >= 2 && segs[len(segs)-2].Name != "iter") {
		return nil, nil, false
	}
	return ce.Args[0], e.Args[0], true
}

// lowerRepeatN lowers n clones of elem into the materialized iterator (a Vec).
func (fb *fnBuilder) lowerRepeatN(elem, count syntax.Expr, want *Type) Operand {
	var ew *Type
	if want != nil && want.Kind == TyVec {
		ew = want.Elem
	}
	el := fb.lowerExpr(elem, ew)
	if ew != nil {
		el = fb.coerce(el, ew)
	}
	cnt := fb.coerce(fb.lowerExpr(count, UsizeTy), UsizeTy)
	return fb.fillVec(el, cnt, false)
}

// fillVec builds a Vec of cnt copies of el. A type whose clone is more than a
// bitwise copy gets a clone loop calling its Clone: `vec![x; n]` (moveLast)
// clones n-1 times and moves x in last, `repeat(x).take(n)` clones n times
// and drops x; either drops x when n is 0.
func (fb *fnBuilder) fillVec(el, cnt Operand, moveLast bool) Operand {
	et := el.Type()
	vt := &Type{Kind: TyVec, Elem: et}
	tmp := fb.newTemp(vt)
	if !fb.l.needsDeepClone(et) {
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_from_elem", Elems: []Operand{el, cnt}, Type: vt})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	fb.markMoved(el)
	xP := fb.newTemp(et)
	fb.emitAssign(xP, Rvalue{Kind: RvUse, Left: el, Type: et})
	nP := fb.newTemp(UsizeTy)
	fb.emitAssign(nP, Rvalue{Kind: RvUse, Left: cnt, Type: UsizeTy})
	fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_with_capacity", Elems: []Operand{{Kind: OpCopy, Place: nP}}, Type: vt})
	// clones = n - 1 when the last slot takes x itself (n > 0), else n.
	clones := fb.newTemp(UsizeTy)
	fb.emitAssign(clones, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nP}, Type: UsizeTy})
	if moveLast {
		nz := fb.newTemp(BoolTy)
		fb.emitAssign(nz, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: nP}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
		decBB, loopInit := fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: nz}, Targets: []SwitchTarget{{Value: 1, Target: decBB}}, Otherwise: loopInit})
		fb.cur = decBB
		fb.emitAssign(clones, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: nP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: loopInit})
		fb.cur = loopInit
	}
	iP := fb.newTemp(UsizeTy)
	fb.emitAssign(iP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
	condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = condBB
	lt := fb.newTemp(BoolTy)
	fb.emitAssign(lt, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: iP}, Right: Operand{Kind: OpCopy, Place: clones}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: lt}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
	fb.cur = bodyBB
	ct := fb.newTemp(et)
	nextBB := fb.newBlock()
	fb.terminate(Terminator{Kind: TermCall, Callee: fb.l.ensureCloneFn(et), Args: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(xP, false)}}, Dest: &ct, Next: nextBB})
	fb.cur = nextBB
	vecRef := fb.refOfPlace(tmp, true)
	fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: vecRef}, {Kind: OpCopy, Place: ct}}, Type: UnitTy})
	fb.emitAssign(iP, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: iP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = exitBB
	// x itself: pushed as the last element when it fills a slot, else dropped.
	dropBB, doneBB := fb.newBlock(), fb.newBlock()
	if moveLast {
		pushBB := fb.newBlock()
		more := fb.newTemp(BoolTy)
		fb.emitAssign(more, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: clones}, Right: Operand{Kind: OpCopy, Place: nP}, Type: BoolTy})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: more}, Targets: []SwitchTarget{{Value: 1, Target: pushBB}}, Otherwise: dropBB})
		fb.cur = pushBB
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(tmp, true)}, {Kind: OpCopy, Place: xP}}, Type: UnitTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
	} else {
		fb.terminate(Terminator{Kind: TermGoto, Target: dropBB})
	}
	fb.cur = dropBB
	if fb.l.needsDrop(et) {
		fb.emitDropPlace(xP)
	}
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
	}
	fb.cur = doneBB
	return Operand{Kind: OpCopy, Place: tmp}
}

func (fb *fnBuilder) lowerMethodCall(e *syntax.MethodCallExpr, want *Type) Operand {
	if op, ok := fb.lowerPinMethod(e); ok {
		return op
	}
	if (want == nil || want.Kind == TyFnPtr) && fb.l.isProvidedGenericTraitMethod(e.Method) {
		// A provided method of a generic user trait whose trait arguments
		// only a later use fixes (winnow's `".".void()` on `&str`, whose
		// impl leaves I open): the checker's type of the call. A struct
		// result never coerces to the fn-pointer hint a `P: Parser<..>`
		// argument position gives (`cut_err(".".void())`).
		if t := fb.l.inferredExpr(fb.def, e, fb.tyArgs); t != nil && t.Kind == TyStruct && !fb.l.holdsPlaceholder(t, 0) {
			want = t
		}
	}
	if fb.isTLSRecv(e.Recv) {
		if op, ok := fb.lowerLocalKeyMethod(e, want); ok {
			return op
		}
	}
	if op, ok := fb.lowerCycleTake(e, want); ok {
		return op
	}
	// `iter::repeat(x).take(n)`: n clones of x, the way `vec![x; n]` builds
	// them (MIR materializes iterators, and the bare repeat is infinite).
	if el, n, ok := repeatTakeParts(e); ok {
		return fb.lowerRepeatN(el, n, want)
	}
	if e.Method == "unwrap" || e.Method == "expect" || e.Method == "unwrap_unchecked" || e.Method == "unwrap_or_default" {
		if want != nil {
			recv := unwrapParens(e.Recv)
			if mc, ok := recv.(*syntax.MethodCallExpr); ok && (mc.Method == "try_into" || mc.Method == "parse") {
				resOp := fb.lowerMethodCall(mc, &Type{Kind: TyResult, Ok: want, Err: StringTy})
				return fb.lowerStdMethod(fb.toPlace(resOp), e, want)
			}
			if ce, ok := recv.(*syntax.CallExpr); ok {
				var callWant *Type
				if pe, isPE := unwrapParens(ce.Fn).(*syntax.PathExpr); isPE && len(pe.Path.Segments) > 0 {
					switch fb.callRetWrapper(pe.Path) {
					case "Result", "?":
						callWant = &Type{Kind: TyResult, Ok: want, Err: nil}
					case "Option":
						callWant = &Type{Kind: TyOption, Elem: want}
					}
				}
				if callWant == nil && fb.isTraitAssocCall(ce) {
					// `NumCast::from(1).unwrap()` wanted as f32: Self is the
					// payload type.
					callWant = &Type{Kind: TyOption, Elem: want}
				}
				resOp := fb.lowerCall(ce, callWant)
				return fb.lowerStdMethod(fb.toPlace(resOp), e, want)
			}
		}
	}
	if e.Method == "try_into" && len(e.Args) == 0 && want != nil {
		target := want
		if want.Kind == TyResult && want.Ok != nil {
			target = want.Ok
		}
		if mc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && mc.Method == "into_boxed_slice" && len(mc.Args) == 0 {
			var elem *Type
			if target.Kind == TyBox && target.Elem != nil && target.Elem.Kind == TyArray {
				elem = target.Elem.Elem
			} else if target.Kind == TyArray {
				elem = target.Elem
			}
			if elem != nil {
				slOp := fb.lowerMethodCall(mc, &Type{Kind: TySlice, Elem: elem, Mut: true})
				return fb.lowerStdMethod(fb.toPlace(slOp), e, want)
			}
		}
	}
	if e.Method == "into_boxed_slice" && len(e.Args) == 0 && want != nil && want.Kind == TySlice && want.Elem != nil {
		vOp := fb.lowerExpr(e.Recv, &Type{Kind: TyVec, Elem: want.Elem})
		return fb.lowerStdMethod(fb.toPlace(vOp), e, want)
	}

	// Special chained HashMap pattern: `map.entry(k).or_default().push(v)` or `map.entry(k).or_insert(v)`
	if e.Method == "push" && len(e.Args) == 1 {
		if orDef, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && orDef.Method == "or_default" && len(orDef.Args) == 0 {
			if entryCall, ok2 := unwrapParens(orDef.Recv).(*syntax.MethodCallExpr); ok2 && entryCall.Method == "entry" && len(entryCall.Args) == 1 {
				mp := fb.derefPlaceIfRef(fb.lowerPlace(entryCall.Recv))
				if mp.Type != nil && mp.Type.Kind == TyHashMap && mp.Type.Val != nil && mp.Type.Val.Kind == TyVec && !mp.Type.Val.Heap {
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
	if (e.Method == "find" || e.Method == "position" || e.Method == "any" || e.Method == "all") && len(e.Args) == 1 {
		// `self.iter.find(p)` on a slice / vec / range iterator held in a
		// place: pull lazily so the items after the hit stay in it.
		switch unwrapParens(e.Recv).(type) {
		case *syntax.PathExpr, *syntax.FieldExpr:
			if p := fb.derefRefsAndGuards(fb.lowerPlace(e.Recv)); fb.isStdIterPlace(p.Type) {
				if op, ok := fb.lowerCustomIterTerminal(p, []iterStage{{kind: "by_ref"}}, e.Method, e.Args[0], nil, want, e.Pos); ok {
					return op
				}
			}
		}
	}

	// Iterator pipelines: `.sum()`, `.collect()`, `.count()`, `.for_each(...)`, `.reduce(...)`, `.position(...)`
	if (e.Method == "sum" || e.Method == "product" || e.Method == "collect" || e.Method == "count") && len(e.Args) == 0 && !fb.userTraitOnStdLocal(e) {
		if op, ok := fb.tryLowerIterTerminal(e, want); ok {
			return op
		}
	}
	if e.Method == "for_each" && len(e.Args) == 1 {
		if op, ok := fb.tryLowerIterForEach(e); ok {
			return op
		}
	}
	if e.Method == "try_for_each" && len(e.Args) == 1 {
		if op, ok := fb.tryLowerIterTryForEach(e, want); ok {
			return op
		}
	}
	if e.Method == "try_fold" && len(e.Args) == 2 {
		if op, ok := fb.tryLowerIterTryFold(e, want); ok {
			return op
		}
	}
	if e.Method == "reduce" && len(e.Args) == 1 {
		if op, ok := fb.tryLowerIterReduce(e); ok {
			return op
		}
	}
	if (e.Method == "position" || e.Method == "rposition") && len(e.Args) == 1 {
		if op, ok := fb.tryLowerIterPosition(e); ok {
			return op
		}
	}
	if e.Method == "find" && len(e.Args) == 1 {
		if op, ok := fb.tryLowerIterFind(e); ok {
			return op
		}
	}
	if (e.Method == "fold" || e.Method == "rfold") && len(e.Args) == 2 {
		if op, ok := fb.tryLowerIterFold(e, want); ok {
			return op
		}
	}

	// Propagate expected type into `x.parse().unwrap()`, `x.parse_args().expect(...)`, `x.base10_parse().ok()`, `x.parse().map(Some)`, `x.try_into().unwrap()`, etc.
	// `let ms = d.as_millis().try_into().unwrap_or(MAX)` (tokio's
	// TimeSource): with no expected type the conversion's target is what
	// the checker inferred for the call, or the default's own type.
	if (want == nil || want.Kind == TyUnit) && (e.Method == "unwrap" || e.Method == "expect" || e.Method == "unwrap_or" || e.Method == "unwrap_or_default" || e.Method == "unwrap_or_else") {
		if pmc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && (pmc.Method == "parse" || pmc.Method == "try_into") && len(pmc.Args) == 0 {
			if t := fb.l.inferredExpr(fb.def, e, fb.tyArgs); t != nil && t.Kind != TyUnit {
				want = t
			} else if e.Method == "unwrap_or" && len(e.Args) == 1 {
				want = fb.syntacticExprType(e.Args[0])
			}
		}
	}
	var recvPlace Place
	if pmc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && (e.Method == "as_ptr" || e.Method == "as_mut_ptr") && len(e.Args) == 0 && want != nil && want.Kind == TyPtr && want.Elem != nil && pmc.Method == "cast" && len(pmc.Args) == 0 && pmc.Turbo == nil {
		// `NonNull::new_unchecked(ptr.cast().as_ptr())` into a `NonNull<T>`
		// (allocator_api2's RawVec): NonNull<U>::as_ptr is `*mut U`, so the
		// wanted pointer fixes the cast's U.
		recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, want))
	} else if isBareNonePath(e.Recv) && (e.Method == "unwrap_or" || e.Method == "or" || e.Method == "xor") && len(e.Args) == 1 && fb.noneRecvHint(e) != nil {
		// `None.unwrap_or(N(..))`, with or without an expected type: the
		// argument types the Option (its payload for unwrap_or, the Option
		// itself for or).
		recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, fb.noneRecvHint(e)))
	} else if pmc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && e.Method == "next" && len(e.Args) == 0 && pmc.Method == "map" && len(pmc.Args) == 1 && want != nil && want.Kind == TyOption && want.Elem != nil && !isDefaultGenericTy(want.Elem) && !fb.l.holdsPlaceholder(want.Elem, 0) {
		// `vals.into_iter().flatten().map(unwrap_downcast_into).next()`
		// wanted as Option<T> (clap's try_remove_one): the generic fn item
		// mapper's result is the wanted item.
		recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, &Type{Kind: TyVec, Elem: want.Elem}))
	} else if (e.Method == "unwrap" || e.Method == "expect" || e.Method == "unwrap_or" || e.Method == "unwrap_or_default" || e.Method == "unwrap_or_else") && want != nil {
		if pmc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && (pmc.Method == "parse" || pmc.Method == "parse_args" || pmc.Method == "parse_body" || pmc.Method == "try_into" || pmc.Method == "base10_parse") {
			recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, &Type{Kind: TyResult, Ok: want, Err: StringTy}))
		} else if fb.isTraitAssocCall(e.Recv) {
			// `NumCast::from(1).unwrap()` wanted as f32: the trait's impl for
			// the payload type (Self comes from the Option / Result payload).
			recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, &Type{Kind: TyOption, Elem: want}))
		} else if pmc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && (pmc.Method == "and_then" || pmc.Method == "or_else" || pmc.Method == "filter") && len(pmc.Args) == 1 {
			// `it.next().and_then(|x| x.parse().ok()).unwrap_or(0)` wanted as
			// u64 (libc build.rs): the closure's Option carries the payload.
			recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, &Type{Kind: TyOption, Elem: want}))
		} else if isBareNonePath(e.Recv) {
			// `None.unwrap_or_else(String::new)` wanted as String: the
			// payload is the wanted type.
			recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, &Type{Kind: TyOption, Elem: want}))
		} else if pmc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && pmc.Method == "ok" && len(pmc.Args) == 0 {
			// `s.parse().ok().unwrap()` returned as T: `.ok()` is wanted as
			// Option<T>, which types the parse.
			recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, &Type{Kind: TyOption, Elem: want}))
		} else if pmc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && pmc.Method == "map" && len(pmc.Args) == 1 {
			// `opt.map(|a| Err(Error::conflict(..))).unwrap_or(Ok(()))`
			// returned as Result<(), Error> (clap's validate_exclusive): the
			// mapper's result is the wanted type, which fixes Error's F. The
			// map's source is lowered first (once) to learn it is an Option.
			src := fb.lowerExpr(pmc.Recv, nil)
			srcTmp := fb.newTemp(src.Type())
			fb.emitAssign(srcTmp, Rvalue{Kind: RvUse, Left: src, Type: src.Type()})
			const synthSrc = "__gr_map_src"
			fb.pushScope()
			fb.scopes[len(fb.scopes)-1][synthSrc] = srcTmp.Local
			m := &syntax.MethodCallExpr{ExprBase: pmc.ExprBase, Recv: &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: pmc.Pos}, Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: synthSrc}}}}, Method: "map", Turbo: pmc.Turbo, Args: pmc.Args}
			var mw *Type
			if st := src.Type(); st != nil && st.Kind == TyOption {
				mw = &Type{Kind: TyOption, Elem: want}
			}
			recvPlace = fb.toPlace(fb.lowerExpr(m, mw))
			fb.popScope()
		} else {
			recvPlace = fb.lowerPlace(e.Recv)
		}
	} else if w := fb.selfReturningRecvWant(e, want); w != nil {
		recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, w))
	} else if h := fb.intoRecvHintFor(e, want); h != nil {
		recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, h))
	} else if e.Method == "ok" && len(e.Args) == 0 && want != nil && want.Kind == TyOption && want.Elem != nil {
		if pmc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && (pmc.Method == "parse" || pmc.Method == "parse_args" || pmc.Method == "parse_body" || pmc.Method == "try_into" || pmc.Method == "base10_parse") {
			recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, &Type{Kind: TyResult, Ok: want.Elem, Err: StringTy}))
		} else {
			recvPlace = fb.lowerPlace(e.Recv)
		}
	} else if (e.Method == "ok_or" || e.Method == "ok_or_else") && len(e.Args) == 1 && want != nil && want.Kind == TyResult && want.Ok != nil {
		// `o.ok_or(e)` wanted as Result<T, E>: o is Option<T>.
		recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, &Type{Kind: TyOption, Elem: want.Ok}))
	} else if inner := fb.mapCtorRecvWant(e, want); inner != nil {
		recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, inner))
	} else if e.Method == "map" && len(e.Args) == 1 && want != nil && want.Kind == TyResult && want.Ok != nil {
		recvPlace = fb.lowerPlace(e.Recv)
	} else if e.Method == "map_err" && len(e.Args) == 1 && want != nil && want.Kind == TyResult && want.Ok != nil {
		// The receiver keeps the Ok type; its Err is whatever the mapper
		// takes (`match .. { .. }.map_err(|e| match e { Timeout(m) => SendError(m) })`),
		// known when the closure annotates it (toml_edit's
		// `match .. { None => visitor.visit_none(), .. }.map_err(|e: Self::Error| ..)`).
		rw := &Type{Kind: TyResult, Ok: want.Ok}
		if cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); ok && len(cl.Params) == 1 && cl.Params[0].Type != nil {
			if et := fb.l.resolveType(cl.Params[0].Type, fb.mod, fb.selfTy, fb.tyArgs); et != nil && et.Kind != TyUnit {
				rw.Err = et
			}
		}
		recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, rw))
	} else if (e.Method == "assume_init" || e.Method == "assume_init_read") && len(e.Args) == 0 && want != nil {
		// MaybeUninit<T> is erased to T, so `MaybeUninit::uninit().assume_init()` wants T.
		recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, want))
	} else if e.Method == "build" && len(e.Args) == 0 && want != nil && want.Kind == TyStruct {
		if ce, isCE := unwrapParens(e.Recv).(*syntax.CallExpr); isCE && len(ce.Args) == 0 {
			if pe, isPE := unwrapParens(ce.Fn).(*syntax.PathExpr); isPE && len(pe.Path.Segments) >= 2 {
				tpath := &syntax.Path{Segments: pe.Path.Segments[:len(pe.Path.Segments)-1]}
				if ent := fb.l.cp.ResolveType(tpath, fb.mod); ent != nil {
					if btd, isTD := ent.(*interp.TypeDef); isTD && len(btd.Generics) > 0 {
						if wtd := fb.l.structDefs[want.Name]; wtd != nil && len(wtd.Generics) == len(btd.Generics) {
							wsub := fb.l.structSubs[want.Name]
							var bgargs []*Type
							for _, gp := range wtd.Generics {
								bgargs = append(bgargs, wsub[gp])
							}
							bty := fb.l.instantiateTypeDef(btd, bgargs)
							recvPlace = fb.toPlace(fb.lowerCall(ce, bty))
						}
					}
				}
			}
		}
		if recvPlace.Type == nil {
			recvPlace = fb.lowerPlace(e.Recv)
		}
	} else if fw := fb.fnItemRecvWant(e); fw != nil {
		recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, fw))
	} else if lt := fb.literalRecvType(e); lt != nil {
		recvPlace = fb.toPlace(fb.lowerExpr(e.Recv, lt))
	} else if fb.derefRecvWantsMut(e) {
		recvPlace = fb.lowerMutPlace(e.Recv)
	} else {
		recvPlace = fb.lowerPlace(e.Recv)
	}
	recvTy := recvPlace.Type

	// Check user inherent/trait methods FIRST (preferring trait bounds on generic/APIT receiver params!).
	var foundFn *interp.FnDef
	var foundSelf *Type
	var foundSub map[string]*Type
	if e.Method == "extend" && len(e.Args) == 1 && recvTy != nil && fb.l.hasMultipleTraitImpls(recvTy, "extend") {
		argOp := fb.lowerExpr(e.Args[0], nil)
		var itemTy *Type
		if at := argOp.Type(); at != nil {
			switch at.Kind {
			case TyVec, TySlice, TyArray:
				itemTy = at.Elem
			case TyStruct, TyEnum:
				if it := fb.l.resolveAssocType(at, "Iterator", "Item"); it != nil && it.Kind != TyUnit {
					itemTy = it
				} else if it := fb.l.resolveAssocType(at, "IntoIterator", "Item"); it != nil && it.Kind != TyUnit {
					itemTy = it
				}
			}
		}
		if itemTy != nil {
			if fn, st, sub := fb.l.lookupTraitMethodWithTraitArgs(recvTy, "Extend", "extend", []*Type{itemTy}); fn != nil {
				selfArg := Operand{Kind: OpCopy, Place: fb.refOfPlace(fb.derefPlaceIfRef(recvPlace), true)}
				return fb.emitUserCallOps(fn, st, sub, &selfArg, []Operand{argOp}, want, e.Pos)
			}
		}
	}
	primInherentRecv := isPrimRecv(recvTy) && isInherentPrimMethod(recvTy, e.Method) && !fb.boundParamOffers(recvTy, e.Method)
	// Traits a bound on the receiver names with arguments no impl for its
	// type has: another instance of the trait is not the bound's.
	var boundMiss map[string][]*Type
	if bounds := fb.recvTraitBounds(e.Recv); len(bounds) > 0 && !primInherentRecv {
		for _, b := range bounds {
			if fn, st, sub := fb.l.lookupTraitMethodWithTraitArgs(recvTy, b.traitName, e.Method, b.args); fn != nil {
				foundFn, foundSelf, foundSub = fn, st, sub
				boundMiss = nil
				break
			}
			if len(b.args) > 0 {
				if boundMiss == nil {
					boundMiss = map[string][]*Type{}
				}
				boundMiss[b.traitName] = b.args
			}
		}
	}
	if fb.dynOwnTraitImpl(recvTy, foundFn) {
		foundFn, foundSelf, foundSub = nil, nil, nil
	}
	skipUserClone := false
	if e.Method == "clone" && len(e.Args) == 0 && recvTy != nil {
		baseRT := recvTy
		for baseRT != nil && baseRT.Kind == TyRef {
			baseRT = baseRT.Elem
		}
		if baseRT != nil && (baseRT.Kind == TyBox || baseRT.Kind == TyRc || baseRT.Kind == TyVec || baseRT.Kind == TyString) {
			skipUserClone = true
		}
	}
	if !skipUserClone && foundFn == nil && !(isPrimRecv(recvTy) && isInherentPrimMethod(recvTy, e.Method) && !fb.boundParamOffers(recvTy, e.Method)) {
		foundFn, foundSelf, foundSub = fb.l.lookupMethodIn(recvTy, e.Method, fb.mod)
		if fb.dynOwnTraitImpl(recvTy, foundFn) {
			foundFn, foundSelf, foundSub = nil, nil, nil
		}
		// `bytes.as_ref()` in `fn new<B: AsRef<[u8]>>(bytes: &B)` with B =
		// [u8] (winnow's BStr): the user's `AsRef<BStr> for [u8]` is not
		// the bound's instance; std's `AsRef<[T]> for [T]` lowers below.
		if foundFn != nil && foundFn.Impl != nil && foundFn.Impl.Trait != nil && foundFn.Mod != nil && foundFn.Mod.Crate != fb.l.cp.Std {
			if args, ok := boundMiss[foundFn.Impl.Trait.Name]; ok && fb.l.implTraitArgsDiffer(foundFn.Impl, args) {
				foundFn, foundSelf, foundSub = nil, nil, nil
			}
		}
		// A boxed receiver probes like rustc: at each autoderef step U the
		// trait method whose declared receiver is U wins (`impl T for
		// Box<usize>` over `impl T for usize`; `self: Box<Self>` reached
		// through `Box<Box<usize>>`). Inherent methods keep priority.
		if recvTy != nil && recvTy.Kind == TyBox && (foundFn == nil || foundFn.Impl != nil && foundFn.Impl.Trait != nil || foundFn.Trait != nil) {
			if fn, st, sub, steps := fb.l.boxRecvProbe(recvTy, e.Method, fb.mod); fn != nil {
				for range steps {
					recvPlace = fb.derefPlace(recvPlace)
				}
				recvTy = recvPlace.Type
				foundFn, foundSelf, foundSub = fn, st, sub
			}
		}
		// `x.foo()` with x: &&&Foo and `impl Trait for &&&Foo`: rustc's probe
		// meets that impl at the first step, before Foo's inherent foo.
		// Only an inherent pick (or none) can be pre-empted this way; a trait
		// method found by the ordinary lookup stays.
		if recvTy != nil && recvTy.Kind == TyRef && (foundFn == nil || foundFn.Impl != nil && foundFn.Impl.Trait == nil) {
			if fn, st, sub, steps := fb.l.refRecvProbe(recvTy, e.Method, fb.mod); fn != nil {
				for range steps {
					recvPlace = fb.derefPlace(recvPlace)
				}
				recvTy = recvPlace.Type
				foundFn, foundSelf, foundSub = fn, st, sub
			}
		}
		// Several impls of one generic trait define the method
		// (`Distribution<u32>` / `Distribution<f64>` / `Distribution<[T; N]>`
		// for `Standard`): the wanted result type picks the impl.
		if foundFn != nil && want != nil && fb.l.hasMultipleTraitImpls(recvTy, e.Method) {
			trName := ""
			if foundFn.Impl != nil && foundFn.Impl.Trait != nil {
				trName = foundFn.Impl.Trait.Name
			} else if foundFn.Trait != nil {
				trName = foundFn.Trait.Name
			}
			if trName != "" {
				if fn, st, sub := fb.l.lookupTraitMethodMatching(recvTy, trName, e.Method, nil, want); fn != nil {
					foundFn, foundSelf, foundSub = fn, st, sub
				}
			}
		}
		// Several impls of one generic trait for the same self type
		// (winnow's `Offset<Checkpoint<&str, &str>> for &str` beside
		// `Offset for &str`, `Compare<char>` beside `Compare<&[u8]>` for
		// `&[u8]`): the checker-typed arguments pick the impl.
		if foundFn != nil && foundSelf != nil && len(e.Args) > 0 && foundFn.Impl != nil && foundFn.Impl.Trait != nil && len(foundFn.Impl.Trait.Params) > 0 && fb.l.traitImplsForSelf(foundFn.Impl.Trait, foundSelf, e.Method) > 1 {
			argTys := make([]*Type, len(e.Args))
			known := true
			for i, a := range e.Args {
				if argTys[i] = fb.argTypeNoLower(a); argTys[i] == nil {
					known = false
				}
			}
			if known {
				if fn, st, sub := fb.l.lookupTraitMethodMatching(foundSelf, foundFn.Impl.Trait.Name, e.Method, argTys, want); fn != nil && fn.Impl != nil && !isBlanketImpl(fn.Impl) && TypeEq(st, foundSelf) {
					foundFn, foundSelf, foundSub = fn, st, sub
				}
			}
		}
	}
	// `self.output_size()` names a method: an associated fn without `self`
	// of the same name (digest's `Digest::output_size()` beside
	// `DynDigest::output_size(&self)`) is not a candidate.
	if foundFn != nil && foundFn.Item != nil && foundFn.Item.Sig.SelfParam == nil {
		foundFn, foundSelf, foundSub = nil, nil, nil
		for _, tr := range fb.l.allTraits {
			if tf := tr.Fns[e.Method]; tf == nil || tf.Item == nil || tf.Item.Sig.SelfParam == nil {
				continue
			}
			if fn, st, sub := fb.l.lookupTraitMethod(recvTy, tr.Name, e.Method); fn != nil && fn.Item != nil && fn.Item.Sig.SelfParam != nil {
				foundFn, foundSelf, foundSub = fn, st, sub
				break
			}
		}
	}
	// A by-value `self` method found for T on a `&T` receiver: rustc's
	// by-value probe step (receiver type &T) takes the same trait's impl
	// for `&T` first (syn's Spanned: `self.into_token_stream()` on
	// `&Field` through quote's `impl<T: ToTokens + ?Sized> ToTokens for
	// &T`); passing `*self` by value would move (and drop) the referent.
	if foundFn != nil && foundFn.Item != nil && recvTy != nil && recvTy.Kind == TyRef && recvTy.Elem != nil {
		if sp := foundFn.Item.Sig.SelfParam; sp != nil && !sp.Ref && sp.Type == nil && foundSelf != nil && foundSelf.Kind != TyRef && TypeEq(foundSelf, recvTy.Elem) {
			var tr *interp.TraitDef
			if foundFn.Impl != nil && foundFn.Impl.Trait != nil {
				tr = foundFn.Impl.Trait
			} else if foundFn.Trait != nil {
				tr = foundFn.Trait
			}
			if tr != nil {
				if fn, sub := fb.l.refImplMethod(tr, recvTy, e.Method); fn != nil {
					foundFn, foundSelf, foundSub = fn, recvTy, sub
				}
			}
		}
	}
	// Self = `[T]` whatever place the receiver came from: `a[..].f()` views
	// the array mutably, but the impl's Self (and its `&self`) is `[T]`. A
	// `&mut self` method keeps the mutable view, MIR's `&mut [T]` (hashbrown
	// `ctrl_slice().fill_empty()`).
	if foundFn != nil && foundFn.Item != nil && (foundFn.Item.Sig.SelfParam == nil || !foundFn.Item.Sig.SelfParam.Mut) {
		foundSelf = immutSliceTy(foundSelf)
		copied := false
		for k, v := range foundSub {
			if nv := immutSliceTy(v); nv != v {
				if !copied {
					foundSub, copied = copyTyMap(foundSub), true
				}
				foundSub[k] = nv
			}
		}
		if foundSelf != nil && foundSelf.Kind == TySlice && recvPlace.Type != nil && recvPlace.Type.Kind == TySlice && recvPlace.Type.Mut &&
			foundFn.Item != nil && foundFn.Item.Sig.SelfParam != nil && !foundFn.Item.Sig.SelfParam.Mut {
			recvPlace = fb.toPlace(fb.coerce(Operand{Kind: OpCopy, Place: recvPlace}, foundSelf))
			recvTy = recvPlace.Type
		}
	}
	// Inherent std methods beat trait methods: `s.as_bytes()` on `str` is
	// `str::as_bytes`, not a user trait's default `as_bytes` implemented for `str`.
	// An iterator receiver MIR holds as a slice / Vec (`v.iter().chunks(2)`)
	// is no slice in Rust: the trait method (itertools' chunks) applies.
	isStdFn := foundFn != nil && foundFn.Mod != nil && foundFn.Mod.Crate != nil && foundFn.Mod.Crate.Name == "std"
	iterRecv := false
	if isIterChainExpr(e.Recv) {
		rt := recvTy
		for rt != nil && rt.Kind == TyRef {
			rt = rt.Elem
		}
		iterRecv = rt != nil && (rt.Kind == TySlice || rt.Kind == TyVec)
	}
	if foundFn != nil && !isStdFn && !iterRecv && (foundFn.Trait != nil || (foundFn.Impl != nil && foundFn.Impl.Trait != nil)) && stdInherentMethod(recvTy, e.Method) && !(stdOwnerRecv(recvTy) != nil && userTraitOnOwner(foundFn, foundSelf, stdOwnerRecv(recvTy), e.Method)) {
		foundFn = nil
	}
	// A candidate whose parameter count differs from the call's is not the
	// method being called: `.take_while(..).find(op)` on an iterator MIR models
	// as a slice is Iterator::find, not rayon's `Fissile::find(&self, &P,
	// usize, usize)` implemented for `[T]`.
	if foundFn != nil && foundFn.Item != nil && len(foundFn.Item.Sig.Params) != len(e.Args) {
		foundFn = nil
	}
	// If `MaybeUninit<T>` erased to `T` and `.write(val: T)` is called (`buf[i].write(b'-')` or `(*ptr).write(b'-')`),
	// avoid hijacking it with an unrelated trait method `write(self, buf: &mut [...])`.
	if foundFn != nil && e.Method == "write" && len(e.Args) == 1 && foundFn.Item != nil && len(foundFn.Item.Sig.Params) == 1 {
		if _, isRefParam := foundFn.Item.Sig.Params[0].Type.(*syntax.RefType); isRefParam {
			isMutRefInt := recvTy != nil && recvTy.Kind == TyRef && recvTy.Mut && recvTy.Elem != nil && recvTy.Elem.IsInt()
			r := unwrapParens(e.Recv)
			_, isIdx := r.(*syntax.IndexExpr)
			ue, isUn := r.(*syntax.UnaryExpr)
			if isMutRefInt || (recvTy != nil && recvTy.IsInt() && (isIdx || (isUn && ue.Op == "*"))) {
				foundFn = nil
			}
		}
	}
	if foundFn != nil {
		fn, st, sub := foundFn, foundSelf, foundSub
		// `make().vals()` with `fn vals(&self)`: the receiver is a temporary
		// borrowed by the call; rustc drops it at the end of the statement.
		if fn.Item != nil && fn.Item.Sig.SelfParam != nil && fn.Item.Sig.SelfParam.Ref && len(recvPlace.Projs) == 0 && isOwnedRvalue(e.Recv) {
			fb.markStmtTemp(recvPlace.Local)
		}
		var refMode, refMut bool
		sub = fb.collectTurboArgs(fn, e.Turbo, sub)
		fb.fillTurboHoles(fn, st, sub)
		// If method itself has generic type params not supplied via turbofish (e.g. `rng.shuffle(&mut docs)`),
		// infer them from call argument types!
		if fn.Item != nil && len(fn.Item.Sig.Generics.Params) > 0 {
			gset := map[string]bool{}
			for _, gp := range fn.Item.Sig.Generics.Params {
				if gp.Kind == syntax.TypeParam && sub[gp.Name] == nil {
					gset[gp.Name] = true
				}
			}
			// `impl<T> PoolIndex<T> for Vec<usize>` (itertools): T is not in the
			// self type, so it is inferred with the method's own parameters.
			if fn.Impl != nil && fn.Impl.Item != nil {
				for _, gp := range fn.Impl.Item.Generics.Params {
					if gp.Kind == syntax.TypeParam && sub[gp.Name] == nil {
						gset[gp.Name] = true
					}
				}
			}
			if len(gset) > 0 {
				if sub == nil {
					sub = map[string]*Type{}
				}
				retWant := want
				if retWant == nil {
					// `let n: u32 = args.value_from_str().unwrap();`: the
					// checker fixed the result from what consumes it.
					retWant = fb.l.inferredExpr(fb.def, e, fb.tyArgs)
				}
				if retWant != nil && fn.Item.Sig.Ret != nil {
					fb.inferTypeParamFromAST(fn.Item.Sig.Ret, retWant, gset, sub)
				}
				preArgs := make([]Operand, len(e.Args))
				for _, i := range inferQSelfLast(e.Args) {
					ae := e.Args[i]
					var hint *Type
					if i < len(fn.Item.Sig.Params) {
						pTy := fn.Item.Sig.Params[i].Type
						if pt, ok := pTy.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && gset[pt.Path.Segments[0].Name] {
							pname := pt.Path.Segments[0].Name
							hint = fb.fnBoundHint(fn, pname, gset, sub, st)
							if hint == nil {
								hint = fb.traitArgBoundHint(fn, pname, gset, sub, st, ae)
							}
							if hint == nil {
								hint = fb.ioParamVecHint(fn, pname, ae)
							}
							if hint == nil {
								hint = fb.intoIterItemHint(fn, pname, ae, gset, sub, st)
							}
							if hint == nil {
								if assocT := sub["__assoc_"+pname]; assocT != nil {
									if pe, isPE := unwrapParens(ae).(*syntax.PathExpr); isPE {
										ent := fb.l.cp.ResolveValue(pe.Path, fb.mod)
										if ent == nil {
											ent = fb.l.cp.ResolveType(pe.Path, fb.mod)
										}
										if td, isTD := ent.(*interp.TypeDef); isTD && td.Kind == interp.TDStruct && len(td.Fields) == 0 && len(td.Generics) == 1 {
											hint = fb.l.instantiateTypeDef(td, []*Type{assocT})
										}
									}
								}
							}
						} else if h := fb.refFnBoundHint(fn, pTy, gset, sub, st); h != nil {
							hint = h
						} else if _, isTop := pTy.(*syntax.ImplTraitType); !isTop && isAPITParam(pTy) {
							// `&impl Display`, `&Vec<impl Display>`: the argument keeps its type.
						} else if it, isAPIT := pTy.(*syntax.ImplTraitType); isAPIT {
							// `cb: impl FnOnce(&[&[u8]]) -> R`: the closure's params are
							// known even while R is not.
							hint = fb.fnBoundsToHint(it.Bounds, fn.Mod, gset, sub, st)
							if hint == nil {
								hint = fb.apitArgHint(ae)
							}
						} else if !mentionsUnboundParam(pTy, gset, sub) {
							hint = fb.l.resolveType(pTy, fn.Mod, st, sub)
						} else if fp, isFnPtr := pTy.(*syntax.FnPtrType); isFnPtr {
							// `f: fn(&str) -> Result<T, E>` given `FromStr::from_str`
							// with E unknown: the pointer's parameter types, its
							// result left to the argument (which then fixes E).
							hint = fb.fnPtrParamsHint(fp, fn.Mod, st, gset, sub)
						}
					}
					op := fb.lowerExpr(ae, hint)
					preArgs[i] = op
					if i < len(fn.Item.Sig.Params) {
						if isAPITParam(fn.Item.Sig.Params[i].Type) {
							sub[fmt.Sprintf("__apit_%d", i)] = op.Type()
							fb.inferAPITTraitArgs(fn.Mod, fn.Item.Sig.Params[i].Type, op.Type(), gset, sub)
							// `f: impl FnOnce(*mut T) -> R` given a closure binds R.
							fb.inferTypeParamFromAST(fn.Item.Sig.Params[i].Type, op.Type(), gset, sub)
						} else {
							fb.inferTypeParamFromAST(fn.Item.Sig.Params[i].Type, op.Type(), gset, sub)
						}
					}
					if len(e.Args) > 1 {
						fb.inferFromFnBounds(fn, gset, sub)
					}
				}
				selfForTurbo := st
				if selfForTurbo == nil {
					selfForTurbo = fb.derefPlaceIfRef(recvPlace).Type
				}
				fb.inferTupleTurbo(fn, selfForTurbo, gset, sub)
				fb.inferFromFnBounds(fn, gset, sub)
				for k := range sub {
					if len(k) > 8 && k[:8] == "__assoc_" || strings.HasPrefix(k, "__tuple_arity_") {
						delete(sub, k)
					}
				}
				// Emit call using preArgs!
				var selfArg Operand
				sp := fn.Item.Sig.SelfParam
				if sp != nil && sp.Ref {
					if st != nil && TypeEq(recvPlace.Type, st) {
						selfArg = Operand{Kind: OpCopy, Place: fb.refOfPlace(recvPlace, sp.Mut)}
					} else {
						base := recvPlace
						for base.Type != nil && isAutoderefPtr(base.Type.Kind) {
							if base.Type.Kind == TyRef && base.Type.Elem != nil && ((st != nil && TypeEq(base.Type.Elem, st)) || (st == nil && base.Type.Elem.Kind != TyRc && base.Type.Elem.Kind != TyBox)) && (base.Type.Mut == sp.Mut || !sp.Mut) {
								selfArg = Operand{Kind: OpCopy, Place: base}
								goto preCallReady
							}
							if st != nil && TypeEq(base.Type, st) {
								break
							}
							base = fb.derefPlace(base)
						}
						rp := fb.refOfPlace(base, sp.Mut)
						selfArg = Operand{Kind: OpCopy, Place: rp}
					}
				} else if st != nil && TypeEq(recvPlace.Type, st) {
					selfArg = Operand{Kind: OpCopy, Place: recvPlace}
				} else if st != nil && st.Kind == TyRef && st.Elem != nil && recvPlace.Type != nil && TypeEq(recvPlace.Type, st.Elem) {
					// Autoref: `impl Foo for &S`, `s.foo()` passes `&s`.
					selfArg = Operand{Kind: OpCopy, Place: fb.refOfPlace(recvPlace, st.Mut)}
				} else {
					base := fb.derefPlaceIfRef(recvPlace)
					selfArg = Operand{Kind: OpCopy, Place: base}
				}
			preCallReady:
				if fn.Name == "parse" && st != nil && st.Name == "gr_ty_syn__ParseBuffer" && sub["T"] == nil {
					fb.fail(e.Pos, "uninferred ParseBuffer::parse in %s (want=%v)", fb.fn.Name, want)
					return fb.unitOp()
				}
				mangled, err := fb.l.enqueueFn(fn, st, sub)
				if err != nil {
					fb.fail(e.Pos, "%v", err)
					return fb.unitOp()
				}
				mfn := fb.l.fnMap[mangled]
				sa := fb.coerce(selfArg, mfn.Locals[mfn.Params[0]].Type)
				if mfn.Locals[mfn.Params[0]].Type == nil || mfn.Locals[mfn.Params[0]].Type.Kind != TyRef {
					fb.markMoved(sa)
				}
				allArgs := []Operand{sa}
				for i, pa := range preArgs {
					if i+1 < len(mfn.Params) {
						pa = fb.coerce(pa, mfn.Locals[mfn.Params[i+1]].Type)
					}
					allArgs = append(allArgs, pa)
				}
				nextBB := fb.newBlock()
				var dest *Place
				if mfn.RetType != nil && mfn.RetType.Kind != TyUnit && mfn.RetType.Kind != TyNever {
					tmp := fb.newTemp(mfn.RetType)
					dest = &tmp
				}
				fb.terminate(Terminator{Kind: TermCall, Callee: mangled, Args: allArgs, Dest: dest, Next: nextBB})
				fb.cur = nextBB
				if dest != nil {
					return Operand{Kind: OpCopy, Place: *dest}
				}
				return fb.unitOp()
			}
		}
		var selfArg Operand
		sp := fn.Item.Sig.SelfParam
		if sp != nil && sp.Type != nil {
			// Arbitrary self type: e.g. `self: &Rc<Self>` or `self: Rc<Self>`
			wantSelf := fb.l.resolveType(sp.Type, fn.Mod, st, sub)
			if wantSelf != nil && wantSelf.Kind == TyRef && wantSelf.Elem != nil && (wantSelf.Elem.Kind == TyRc || wantSelf.Elem.Kind == TyBox) {
				base := recvPlace
				for base.Type != nil && base.Type.Kind == TyRef {
					if base.Type.Elem != nil && base.Type.Elem.Kind == wantSelf.Elem.Kind {
						selfArg = Operand{Kind: OpCopy, Place: base}
						goto callUser
					}
					base = fb.derefPlace(base)
				}
				rp := fb.refOfPlace(base, wantSelf.Mut)
				selfArg = Operand{Kind: OpCopy, Place: rp}
				goto callUser
			}
		}
		refMode, refMut = sp != nil && sp.Ref, sp != nil && sp.Mut
		if sp != nil && sp.Type != nil && !sp.Ref {
			// `self: &mut Self` / `self: &Test` take a reference; `self:
			// Rc<Self>` / `Box<Self>` take that smart pointer by value.
			if wantSelf := fb.l.resolveType(sp.Type, fn.Mod, st, sub); wantSelf != nil {
				switch {
				case wantSelf.Kind == TyRef && wantSelf.Elem != nil && st != nil && TypeEq(wantSelf.Elem, st):
					refMode, refMut = true, wantSelf.Mut
				case wantSelf.Kind == TyRc || wantSelf.Kind == TyBox:
					base := recvPlace
					for base.Type != nil && base.Type.Kind == TyRef && !TypeEq(base.Type, wantSelf) {
						base = fb.derefPlace(base)
					}
					if TypeEq(base.Type, wantSelf) {
						fb.markMoved(Operand{Kind: OpCopy, Place: base})
						selfArg = Operand{Kind: OpCopy, Place: base}
						goto callUser
					}
				}
			}
		}
		if refMode {
			// Ensure we pass `&T` / `&mut T` matching receiver mutability and `st` (`Self`).
			if st != nil && TypeEq(recvPlace.Type, st) {
				selfArg = Operand{Kind: OpCopy, Place: fb.refOfPlace(recvPlace, refMut)}
			} else {
				base := recvPlace
				for base.Type != nil && isAutoderefPtr(base.Type.Kind) {
					if base.Type.Kind == TyRef && base.Type.Elem != nil && ((st != nil && TypeEq(base.Type.Elem, st)) || (st == nil && base.Type.Elem.Kind != TyRc && base.Type.Elem.Kind != TyBox)) && (base.Type.Mut == refMut || !refMut) {
						selfArg = Operand{Kind: OpCopy, Place: base}
						goto callUser
					}
					if st != nil && TypeEq(base.Type, st) {
						break
					}
					base = fb.derefPlace(base)
				}
				rp := fb.refOfPlace(base, refMut)
				selfArg = Operand{Kind: OpCopy, Place: rp}
			}
		} else if st != nil && TypeEq(recvPlace.Type, st) {
			selfArg = Operand{Kind: OpCopy, Place: recvPlace}
		} else if st != nil && st.Kind == TyRef && st.Elem != nil && recvPlace.Type != nil && TypeEq(recvPlace.Type, st.Elem) {
			// Autoref: `impl Foo for &S`, `s.foo()` passes `&s`.
			selfArg = Operand{Kind: OpCopy, Place: fb.refOfPlace(recvPlace, st.Mut)}
		} else {
			base := fb.derefPlaceIfRef(recvPlace)
			for base.Type != nil && (base.Type.Kind == TyRc || base.Type.Kind == TyBox || base.Type.Kind == TyMutexGuard || base.Type.Kind == TyRwGuard) {
				base = fb.derefPlace(base)
			}
			selfArg = Operand{Kind: OpCopy, Place: base}
		}
	callUser:
		return fb.emitUserCall(fn, st, sub, &selfArg, e.Args, want, e.Pos)
	}

	// Dynamic dispatch through TyDynTrait vtable!
	dynP := fb.derefPlaceIfRef(recvPlace)
	if dynP.Type != nil && dynP.Type.Kind == TyDynTrait {
		if def := fb.l.dynMap[dynP.Type.Name]; def != nil {
			if def.Trait == "Any" || def.Trait == "Error" {
				if op, ok := fb.lowerDynAnyMethod(dynP, e, want); ok {
					return op
				}
			}
			hasSlot := func(name string) bool {
				for _, m := range def.Methods {
					if m.Name == name {
						return true
					}
				}
				return false
			}
			dynCall := func(m DynMethodSig, args []Operand) Operand {
				fb.emitCallerLoc(e.Pos)
				retTy := m.Ret
				if retTy == nil {
					retTy = UnitTy
				}
				nextBB := fb.newBlock()
				var dest *Place
				if retTy.Kind != TyUnit && retTy.Kind != TyNever {
					tmp := fb.newTemp(retTy)
					dest = &tmp
				}
				dynVal := Operand{Kind: OpCopy, Place: dynP}
				if m.Consumes && recvPlace.Type != nil && recvPlace.Type.Kind == TyDynTrait {
					fb.markMoved(Operand{Kind: OpCopy, Place: recvPlace})
				}
				fb.terminate(Terminator{
					Kind:      TermCall,
					DynRecv:   &dynVal,
					DynMethod: m.Name,
					Args:      args,
					Dest:      dest,
					Next:      nextBB,
				})
				fb.cur = nextBB
				if dest != nil {
					return Operand{Kind: OpCopy, Place: *dest}
				}
				return fb.unitOp()
			}
			for _, m := range def.Methods {
				if m.Name == e.Method || (e.Method == "fmt" && m.Name == "fmt_debug" && !hasSlot("fmt")) {
					args := make([]Operand, len(e.Args))
					for i, ae := range e.Args {
						var pw *Type
						if i < len(m.Params) {
							pw = m.Params[i]
						}
						args[i] = fb.coerce(fb.lowerExpr(ae, pw), pw)
					}
					return dynCall(m, args)
				}
			}
			// `w.write_char(c)` / `write!(w, ..)` on `&mut dyn fmt::Write`:
			// the trait's provided methods, through the write_str slot.
			if (e.Method == "write_char" || e.Method == "write_fmt") && len(e.Args) == 1 && hasSlot("write_str") {
				var s Operand
				if e.Method == "write_char" {
					c := fb.coerce(fb.lowerExpr(e.Args[0], CharTy), CharTy)
					st := fb.newTemp(StringTy)
					fb.emitAssign(st, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
					fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_char", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(st, true)}, c}, Type: UnitTy})
					s = Operand{Kind: OpCopy, Place: st}
				} else {
					s = fb.coerce(fb.lowerExpr(e.Args[0], StringTy), StringTy)
				}
				for _, m := range def.Methods {
					if m.Name == "write_str" {
						return dynCall(m, []Operand{fb.coerce(s, StrTy)})
					}
				}
			}
			// `write!(w, ..)` on `&mut dyn io::Write`: through the write_all slot.
			if e.Method == "write_fmt" && len(e.Args) == 1 && hasSlot("write_all") {
				s := fb.coerce(fb.lowerExpr(e.Args[0], StringTy), StrTy)
				byteSl := &Type{Kind: TySlice, Elem: U8Ty}
				bs := fb.newTemp(byteSl)
				fb.emitAssign(bs, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_as_bytes", Elems: []Operand{s}, Type: byteSl})
				for _, m := range def.Methods {
					if m.Name == "write_all" {
						return dynCall(m, []Operand{{Kind: OpCopy, Place: bs}})
					}
				}
			}
			// `tokens.into_token_stream()` with tokens: `&dyn ToTokens` (syn's
			// `Error::new_spanned`): a provided method bounded by `Self: Sized`
			// has no vtable slot; it runs on the sized trait-object reference
			// itself (`impl ToTokens for &T`), its calls dispatching through
			// the vtable.
			if tr := fb.l.dynTraitOf[dynP.Type.Name]; tr != nil {
				sub := map[string]*Type{}
				for i, p := range tr.Params {
					if i < len(def.TraitArgs) && def.TraitArgs[i] != nil {
						sub[p] = def.TraitArgs[i]
					}
				}
				if f, fsub := fb.l.providedInTraitOrSupers(tr, e.Method, sub, 0); f != nil {
					var selfArg Operand
					if f.Item.Sig.SelfParam.Ref {
						selfArg = Operand{Kind: OpCopy, Place: fb.refOfPlace(dynP, f.Item.Sig.SelfParam.Mut)}
					} else {
						selfArg = Operand{Kind: OpCopy, Place: dynP}
					}
					return fb.emitUserCall(f, dynP.Type, fsub, &selfArg, e.Args, want, e.Pos)
				}
			}
		}
	}

	// Builtin std methods!
	return fb.lowerStdMethod(recvPlace, e, want)
}

// providedInTraitOrSupers finds the provided (bodied) method name of trait tr
// or, through its supertrait bounds, of a supertrait (`impl ModalParser<I, O,
// E>` calling `Parser::parse`, winnow), with sub binding that trait's params
// (tr's own params given in sub).
func (l *lowerer) providedInTraitOrSupers(tr *interp.TraitDef, name string, sub map[string]*Type, depth int) (*interp.FnDef, map[string]*Type) {
	if tr == nil || depth > 8 {
		return nil, nil
	}
	if f, ok := tr.Fns[name]; ok && f.Item != nil && f.Item.Body != nil && f.Item.Sig.SelfParam != nil {
		if len(sub) == 0 {
			return f, nil
		}
		return f, sub
	}
	if tr.Item == nil {
		return nil, nil
	}
	for _, b := range tr.Item.Supertraits {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		st, ok := l.cp.ResolveType(b.Trait, tr.Mod).(*interp.TraitDef)
		if !ok || st == nil {
			continue
		}
		ssub := map[string]*Type{}
		if ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args; ga != nil {
			i := 0
			for _, a := range ga.Args {
				if a.Type == nil || a.AssocName != "" {
					continue
				}
				if i < len(st.Params) {
					if t := l.resolveType(a.Type, tr.Mod, nil, sub); t != nil {
						ssub[st.Params[i]] = t
					}
				}
				i++
			}
		}
		if f, fs := l.providedInTraitOrSupers(st, name, ssub, depth+1); f != nil {
			return f, fs
		}
	}
	return nil, nil
}

// isTLSRecv reports whether e names a `thread_local!` static (a LocalKey).
func (fb *fnBuilder) isTLSRecv(e syntax.Expr) bool {
	pe, ok := unwrapParens(e).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return false
	}
	if len(pe.Path.Segments) == 1 {
		if _, local := fb.lookupVarPlace(pe.Path.Segments[0].Name); local {
			return false
		}
	}
	cd, ok := fb.l.cp.ResolveValue(pe.Path, fb.mod).(*interp.ConstDef)
	if !ok {
		return false
	}
	_, tls := tlsInit(cd)
	return tls
}

// lowerLocalKeyMethod lowers LocalKey methods on a thread_local! static,
// whose MIR place holds the T itself: `with(f)` calls f(&T),
// `with_borrow(f)` / `with_borrow_mut(f)` call f with the RefCell's
// contents, and `set(v)` on a RefCell replaces them. The Cell / RefCell
// methods (get, set, take, replace) apply to the place as they are.
func (fb *fnBuilder) lowerLocalKeyMethod(e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	pos := e.Pos
	switch e.Method {
	case "with", "with_borrow", "with_borrow_mut", "try_with":
		if len(e.Args) != 1 {
			return Operand{}, false
		}
		var item syntax.Expr = &syntax.RefExpr{ExprBase: syntax.ExprBase{Pos: pos}, X: e.Recv}
		if e.Method == "with_borrow" || e.Method == "with_borrow_mut" {
			m := "borrow"
			if e.Method == "with_borrow_mut" {
				m = "borrow_mut"
			}
			item = &syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: e.Recv, Method: m}
		}
		itemOp := fb.lowerExpr(item, nil)
		if e.Method != "try_with" {
			return fb.applyMapper(e.Args[0], itemOp, want, pos), true
		}
		// `try_with(f)`: Ok(f(&T)); keys outlive every call into them.
		var okW *Type
		if want != nil && want.Kind == TyResult {
			okW = want.Ok
		}
		r := fb.applyMapper(e.Args[0], itemOp, okW, pos)
		errTy := fb.l.resolvePathType(&syntax.Path{Global: true, Segments: []syntax.PathSegment{{Name: "std"}, {Name: "thread"}, {Name: "AccessError"}}}, fb.mod, nil, nil)
		if errTy == nil {
			return Operand{}, false
		}
		rt := &Type{Kind: TyResult, Ok: r.Type(), Err: errTy}
		res := fb.newTemp(rt)
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{r}, Type: rt})
		return Operand{Kind: OpCopy, Place: res}, true
	case "set":
		p := fb.lowerPlace(e.Recv)
		if len(e.Args) != 1 || p.Type == nil || p.Type.Kind != TyRefCell {
			return Operand{}, false
		}
		rep := &syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: e.Recv, Method: "replace", Args: e.Args}
		old := fb.lowerMethodCall(rep, nil)
		fb.dropDiscardedCall(rep, old)
		return fb.unitOp(), true
	}
	return Operand{}, false
}

// calledByValue reports whether calling local id (named name) uses FnOnce:
// a `Box<dyn FnOnce(..)>`, or a parameter typed `impl FnOnce(..)` or by a
// type parameter bounded by FnOnce.
func (fb *fnBuilder) calledByValue(id LocalID, name string) bool {
	if t := fb.fn.Locals[id].Type; t != nil && t.Kind == TyDynTrait && t.FnOnce && t.DynOwned {
		return true
	}
	if fb.def == nil || fb.def.Item == nil || !slices.Contains(fb.fn.Params, id) {
		return false
	}
	isOnce := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "FnOnce" {
				return true
			}
		}
		return false
	}
	for _, p := range fb.def.Item.Sig.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); !ok || ip.Name != name {
			continue
		}
		switch pt := p.Type.(type) {
		case *syntax.ImplTraitType:
			return isOnce(pt.Bounds)
		case *syntax.PathType:
			if pt.Path != nil && len(pt.Path.Segments) == 1 {
				for _, b := range fb.typeParamBounds(pt.Path.Segments[0].Name) {
					if b.traitName == "FnOnce" {
						return true
					}
				}
			}
		}
		return false
	}
	return false
}

type traitBoundSpec struct {
	traitName string
	args      []*Type
}

func (fb *fnBuilder) typeParamBounds(gpName string) []traitBoundSpec {
	if fb.def == nil || fb.def.Item == nil {
		return nil
	}
	var out []traitBoundSpec
	addBounds := func(bs []syntax.Bound) {
		for _, b := range bs {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			var args []*Type
			if last.Args != nil {
				for _, ga := range last.Args.Args {
					if ga.Type != nil {
						args = append(args, fb.l.resolveType(ga.Type, fb.mod, fb.selfTy, fb.tyArgs))
					}
				}
			}
			out = append(out, traitBoundSpec{traitName: last.Name, args: args})
		}
	}
	scanGenerics := func(g syntax.Generics) {
		for _, gp := range g.Params {
			if gp.Kind == syntax.TypeParam && gp.Name == gpName {
				addBounds(gp.Bounds)
			}
		}
		for _, wp := range g.Where {
			if pt, ok := wp.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == gpName {
				addBounds(wp.Bounds)
			}
		}
	}
	scanGenerics(fb.def.Item.Sig.Generics)
	if fb.def.Impl != nil && fb.def.Impl.Item != nil {
		scanGenerics(fb.def.Impl.Item.Generics)
	}
	return out
}

func (fb *fnBuilder) recvTraitBounds(recv syntax.Expr) []traitBoundSpec {
	if fx, ok := unwrapParens(recv).(*syntax.FieldExpr); ok {
		return fb.fieldRecvTraitBounds(fx)
	}
	pe, ok := unwrapParens(recv).(*syntax.PathExpr)
	if !ok || len(pe.Path.Segments) != 1 || fb.def == nil || fb.def.Item == nil {
		return nil
	}
	vname := pe.Path.Segments[0].Name
	var paramTy syntax.Type
	for _, p := range fb.def.Item.Sig.Params {
		if ip, ok2 := p.Pat.(*syntax.IdentPat); ok2 && ip.Name == vname {
			paramTy = p.Type
			break
		}
	}
	if paramTy == nil {
		return nil
	}
	for {
		if rt, ok2 := paramTy.(*syntax.RefType); ok2 {
			paramTy = rt.Elem
			continue
		}
		break
	}
	var out []traitBoundSpec
	addBounds := func(bs []syntax.Bound) {
		for _, b := range bs {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			var args []*Type
			if last.Args != nil {
				for _, ga := range last.Args.Args {
					if ga.Type != nil {
						args = append(args, fb.l.resolveType(ga.Type, fb.mod, fb.selfTy, fb.tyArgs))
					}
				}
			}
			out = append(out, traitBoundSpec{traitName: last.Name, args: args})
		}
	}
	if it, ok2 := paramTy.(*syntax.ImplTraitType); ok2 {
		addBounds(it.Bounds)
	} else if pt, ok2 := paramTy.(*syntax.PathType); ok2 && pt.Path != nil && len(pt.Path.Segments) == 1 {
		gpName := pt.Path.Segments[0].Name
		// The parameter may be the fn's or the enclosing impl's (clap's
		// `impl<T, B: RangeBounds<i64>> From<B> for RangedI64ValueParser<T>`).
		gens := []*syntax.Generics{&fb.def.Item.Sig.Generics}
		if fb.def.Impl != nil && fb.def.Impl.Item != nil {
			gens = append(gens, &fb.def.Impl.Item.Generics)
		}
		for _, g := range gens {
			for _, gp := range g.Params {
				if gp.Kind == syntax.TypeParam && gp.Name == gpName {
					addBounds(gp.Bounds)
				}
			}
			for _, wp := range g.Where {
				if wpt, ok3 := wp.Type.(*syntax.PathType); ok3 && wpt.Path != nil && len(wpt.Path.Segments) == 1 && wpt.Path.Segments[0].Name == gpName {
					addBounds(wp.Bounds)
				}
			}
		}
	}
	return out
}

// fieldRecvTraitBounds is recvTraitBounds for `self.base` whose field type
// is a type parameter of the impl's self type: the impl's bounds on that
// parameter (`impl<T, C, P> Consumer<T> for FilterConsumer<C, P> where
// C: Consumer<T>` in rayon), so `self.base.into_folder()` picks C's impl
// with T bound through the trait arguments.
func (fb *fnBuilder) fieldRecvTraitBounds(fx *syntax.FieldExpr) []traitBoundSpec {
	pe, ok := unwrapParens(fx.X).(*syntax.PathExpr)
	if !ok || len(pe.Path.Segments) != 1 || pe.Path.Segments[0].Name != "self" || fb.def == nil || fb.def.Impl == nil || fb.def.Impl.Item == nil {
		return nil
	}
	var gpName string
	if tt, isTup := fb.def.Impl.SelfAST.(*syntax.TupleType); isTup {
		// `self.0` in winnow's `impl<.., A: Parser<I, O, E>, ..> Alt<I, O,
		// E> for (A, B)`: the element's parameter and its bounds.
		i, err := strconv.Atoi(fx.Name)
		if err != nil || i < 0 || i >= len(tt.Elems) {
			return nil
		}
		ept, ok := tt.Elems[i].(*syntax.PathType)
		if !ok || ept.Path == nil || len(ept.Path.Segments) != 1 || ept.Path.Segments[0].Args != nil {
			return nil
		}
		return fb.implParamBounds(ept.Path.Segments[0].Name)
	}
	if fb.def.Impl.SelfDef == nil {
		return nil
	}
	td := fb.def.Impl.SelfDef
	si, ok := td.Item.(*syntax.StructItem)
	if !ok || si == nil {
		return nil
	}
	var fty syntax.Type
	for _, f := range si.Fields {
		if f.Name == fx.Name {
			fty = f.Type
		}
	}
	fpt, ok := fty.(*syntax.PathType)
	if !ok || fpt.Path == nil || len(fpt.Path.Segments) != 1 || fpt.Path.Segments[0].Args != nil {
		return nil
	}
	// The struct's parameter, positionally, as the impl's self type names it.
	idx := -1
	for i, g := range td.Generics {
		if g == fpt.Path.Segments[0].Name {
			idx = i
		}
	}
	sp, ok := fb.def.Impl.SelfAST.(*syntax.PathType)
	if idx < 0 || !ok || sp.Path == nil || len(sp.Path.Segments) == 0 {
		return nil
	}
	ga := sp.Path.Segments[len(sp.Path.Segments)-1].Args
	if ga == nil {
		return nil
	}
	var targs []syntax.Type
	for _, a := range ga.Args {
		if a.Type != nil && a.AssocName == "" {
			targs = append(targs, a.Type)
		}
	}
	if idx >= len(targs) {
		return nil
	}
	ipt, ok := targs[idx].(*syntax.PathType)
	if !ok || ipt.Path == nil || len(ipt.Path.Segments) != 1 {
		return nil
	}
	gpName = ipt.Path.Segments[0].Name
	return fb.implParamBounds(gpName)
}

// implParamBounds is the trait bounds the enclosing impl puts on its type
// parameter gpName, with their arguments resolved in this instance.
func (fb *fnBuilder) implParamBounds(gpName string) []traitBoundSpec {
	g := &fb.def.Impl.Item.Generics
	var out []traitBoundSpec
	add := func(bs []syntax.Bound) {
		for _, b := range bs {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			var args []*Type
			if last.Args != nil && !last.Args.Paren {
				for _, a := range last.Args.Args {
					if a.Type != nil && a.AssocName == "" {
						args = append(args, fb.l.resolveType(a.Type, fb.def.Impl.Mod, fb.selfTy, fb.tyArgs))
					}
				}
			}
			out = append(out, traitBoundSpec{traitName: last.Name, args: args})
		}
	}
	for _, gp := range g.Params {
		if gp.Kind == syntax.TypeParam && gp.Name == gpName {
			add(gp.Bounds)
		}
	}
	for _, wp := range g.Where {
		if wpt, ok := wp.Type.(*syntax.PathType); ok && wpt.Path != nil && len(wpt.Path.Segments) == 1 && wpt.Path.Segments[0].Name == gpName {
			add(wp.Bounds)
		}
	}
	return out
}

// foldOpFor is the accumulator operator and identity of Iterator::sum /
// Iterator::product.
func foldOpFor(method string) (string, int64) {
	if method == "product" {
		return "*", 1
	}
	return "+", 0
}

func (fb *fnBuilder) tryLowerIterTerminal(e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	accOp, accID := foldOpFor(e.Method)
	if (e.Method == "sum" || e.Method == "product") && len(e.Args) == 0 {
		if op, ok := fb.lowerUserSum(e, want); ok {
			return op, true
		}
	}
	// `env::args().collect()` -> already returns Vec<String>
	if ce, ok := unwrapParens(e.Recv).(*syntax.CallExpr); ok && e.Method == "collect" {
		if pe, ok2 := unwrapParens(ce.Fn).(*syntax.PathExpr); ok2 && pe.Path.Segments[len(pe.Path.Segments)-1].Name == "args" {
			return fb.lowerCall(ce, want), true
		}
	}

	// General chained `.collect()` into Vec<T> or HashMap<K, V>, and chained `.count()`
	if e.Method == "collect" {
		colWant := want
		if colWant == nil && e.Turbo != nil && len(e.Turbo.Args) > 0 && e.Turbo.Args[0].Type != nil {
			colWant = fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			// `collect::<Result<Vec<_>, _>>()`: the `_` error is the items'
			// (`|s| { let v = parse(s)?; Ok(v) }`), not Result's String
			// default; the collect fills an open Err from them.
			if colWant != nil && colWant.Kind == TyResult && turboErrInferred(e.Turbo.Args[0].Type) {
				cw := *colWant
				cw.Err = nil
				colWant = &cw
			}
		}
		if colWant != nil && (colWant.Kind == TyHashMap || colWant.Kind == TyHashSet) && isDefaultGenericTy(colWant) {
			// `collect::<HashSet<_>>()` / `BTreeMap<_, _>`: the element types
			// are the items'; collect them as a Vec, then build the collection.
			if vecOp, ok := fb.lowerChainedCollect(e.Recv, nil, e.Pos); ok {
				if st := collectionTypeOfItems(colWant.Kind, vecOp.Type()); st != nil {
					return fb.fillMapSet(vecOp, st, e.Pos), true
				}
			}
		}
		if op, ok := fb.lowerChainedCollect(e.Recv, colWant, e.Pos); ok {
			return op, true
		}
	}
	if e.Method == "count" {
		if _, stages := peelIterChain(e.Recv); len(stages) > 0 {
			if vecOp, ok := fb.lowerChainedCollect(e.Recv, nil, e.Pos); ok {
				vp := fb.toPlace(vecOp)
				tmp := fb.newTemp(UsizeTy)
				fb.emitAssign(tmp, Rvalue{Kind: RvLen, Place: vp, Type: UsizeTy})
				return Operand{Kind: OpCopy, Place: tmp}, true
			}
		}
	}

	if (e.Method == "sum" || e.Method == "product") && len(e.Args) == 0 {
		// `it.take_while(p).sum()` over a possibly infinite source: run the
		// stages lazily into a Vec first, then reduce it.
		if _, stages := peelIterChain(e.Recv); hasStageKind(stages, "take_while") {
			var vw *Type
			if want != nil && want.IsNumeric() {
				vw = &Type{Kind: TyVec, Elem: want}
			}
			if vecOp, ok := fb.lowerChainedCollect(e.Recv, vw, e.Pos); ok {
				vp := fb.toPlace(vecOp)
				name := fmt.Sprintf("__gr_sumsrc_%d", vp.Local)
				fb.pushScope()
				fb.bindName(name, vp.Local)
				pe := &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: name}}}}
				it := &syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Recv: pe, Method: "into_iter"}
				res := fb.lowerMethodCall(&syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Recv: it, Method: e.Method, Turbo: e.Turbo}, want)
				fb.popScope()
				return res, true
			}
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
		var accInitBB BlockID
		accInitIdx := -1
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
			accInitBB = fb.cur
			accInitIdx = len(fb.fn.Blocks[fb.cur].Stmts)
			fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
		} else {
			sumTy := want
			if sumTy == nil && e.Turbo != nil && len(e.Turbo.Args) > 0 && e.Turbo.Args[0].Type != nil && !containsInfer(e.Turbo.Args[0].Type) {
				sumTy = fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			}
			if sumTy == nil {
				sumTy = idxTy
				// Typed by the mapped items below (`.map(|x| x as u32).sum()`).
				accInitBB = fb.cur
				accInitIdx = len(fb.fn.Blocks[fb.cur].Stmts)
			}
			acc = fb.newTemp(sumTy)
			if sumTy.IsFloat() {
				fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.floatOp(float64(accID), sumTy), Type: sumTy})
			} else {
				fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.intOp(accID, sumTy), Type: sumTy})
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
			if (want == nil || isDefaultGenericTy(want)) && item.Type() != nil && !TypeEq(acc.Type.Elem, item.Type()) {
				acc.Type = &Type{Kind: TyVec, Elem: item.Type()}
				fb.fn.Locals[acc.Local].Type = acc.Type
				if accInitIdx >= 0 {
					fb.fn.Blocks[accInitBB].Stmts[accInitIdx].Place.Type = acc.Type
					fb.fn.Blocks[accInitBB].Stmts[accInitIdx].Rvalue.Type = acc.Type
				}
			}
			refAcc := fb.refOfPlace(acc, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, item}, Type: UnitTy})
		} else {
			if it := item.Type(); accInitIdx >= 0 && it != nil && (it.IsInt() || it.IsFloat()) && !TypeEq(acc.Type, it) {
				acc.Type = it
				fb.fn.Locals[acc.Local].Type = it
				init := fb.intOp(accID, it)
				if it.IsFloat() {
					init = fb.floatOp(float64(accID), it)
				}
				fb.fn.Blocks[accInitBB].Stmts[accInitIdx] = Stmt{Kind: StmtAssign, Place: Place{Local: acc.Local, Type: it}, Rvalue: Rvalue{Kind: RvUse, Left: init, Type: it}}
			}
			nv := fb.newTemp(acc.Type)
			fb.emitAssign(nv, Rvalue{Kind: RvBinary, Op: accOp, Left: Operand{Kind: OpCopy, Place: acc}, Right: fb.coerce(item, acc.Type), Type: acc.Type})
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nv}, Type: acc.Type})
		}
		if rng.Inclusive {
			// `lo..=MAX`: stop at the last item rather than step past it.
			atEnd := fb.newTemp(BoolTy)
			fb.emitAssign(atEnd, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: hiVar}, Type: BoolTy})
			stepBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: atEnd}, Targets: []SwitchTarget{{Value: 1, Target: exitBB}}, Otherwise: stepBB})
			fb.cur = stepBB
		}
		nxt := fb.newTemp(idxTy)
		fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, idxTy), Type: idxTy})
		fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: idxTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

		fb.cur = exitBB
		return Operand{Kind: OpCopy, Place: acc}, true
	}

	// Zipped source: `a.iter().zip(b.iter()).map(f).sum()` / `.collect()`
	if zc, ok := src.(*syntax.MethodCallExpr); ok && zc.Method == "zip" && len(zc.Args) == 1 && !(e.Method == "collect" && want != nil && (want.Kind == TyResult || want.Kind == TyOption)) {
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

		var acc Place
		var outElem *Type
		if e.Method == "collect" {
			outElem = e1
			if want != nil && want.Kind == TyVec {
				outElem = want.Elem
			}
			vt := &Type{Kind: TyVec, Elem: outElem}
			acc = fb.newTemp(vt)
			fb.emitAssign(acc, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
		} else {
			sumTy := want
			if sumTy == nil && e.Turbo != nil && len(e.Turbo.Args) > 0 && e.Turbo.Args[0].Type != nil {
				sumTy = fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			}
			if sumTy == nil {
				sumTy = e1
			}
			acc = fb.newTemp(sumTy)
			if sumTy.IsFloat() {
				fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.floatOp(float64(accID), sumTy), Type: sumTy})
			} else {
				fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.intOp(accID, sumTy), Type: sumTy})
			}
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
			hint := acc.Type
			if e.Method == "collect" {
				hint = outElem
			}
			item = fb.applyMapper(mapFn, item, hint, e.Pos)
		}
		if e.Method == "collect" {
			if want == nil && item.Type() != nil && !TypeEq(acc.Type.Elem, item.Type()) {
				acc.Type = &Type{Kind: TyVec, Elem: item.Type()}
				fb.fn.Locals[acc.Local].Type = acc.Type
			}
			refAcc := fb.refOfPlace(acc, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refAcc}, fb.coerce(item, acc.Type.Elem)}, Type: UnitTy})
		} else {
			nv := fb.newTemp(acc.Type)
			fb.emitAssign(nv, Rvalue{Kind: RvBinary, Op: accOp, Left: Operand{Kind: OpCopy, Place: acc}, Right: fb.coerce(item, acc.Type), Type: acc.Type})
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nv}, Type: acc.Type})
		}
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
		var stages []iterStage
		if mapFn != nil {
			stages = []iterStage{{kind: "map", arg: mapFn}}
		}
		termWant := want
		if termWant == nil && e.Turbo != nil && len(e.Turbo.Args) > 0 && e.Turbo.Args[0].Type != nil {
			termWant = fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
		}
		if base.Type != nil {
			if op, cok := fb.lowerCustomIterTerminal(base, stages, e.Method, nil, nil, termWant, e.Pos); cok {
				return op, true
			}
		}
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
		// `it.into_iter().count()` over an owned Vec consumes (drops) its items.
		if !yieldRef && base.Type.Kind != TySlice && fb.l.needsDrop(srcElemTy) {
			fb.emitDropPlace(base)
		}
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
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.floatOp(float64(accID), sumTy), Type: sumTy})
		} else {
			fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.intOp(accID, sumTy), Type: sumTy})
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
		fb.emitAssign(nv, Rvalue{Kind: RvBinary, Op: accOp, Left: Operand{Kind: OpCopy, Place: acc}, Right: fb.coerce(item, acc.Type), Type: acc.Type})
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
	mapFn = unwrapParens(mapFn)
	// `.filter_map(&func)` (clap's unroll_arg_requires): `&F` calls as F.
	for {
		re, ok := mapFn.(*syntax.RefExpr)
		if !ok || re.Raw {
			break
		}
		mapFn = unwrapParens(re.X)
	}
	if ce, ok := mapFn.(*syntax.CastExpr); ok {
		if _, isFn := ce.Type.(*syntax.FnPtrType); isFn {
			mapFn = unwrapParens(ce.X)
		}
	}
	if cl, ok := mapFn.(*syntax.ClosureExpr); ok {
		return fb.lowerInlineClosureWithOps(cl, []Operand{item}, want)
	}
	if pe, ok := mapFn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
		// Direct call of any callable path (e.g. `usize::checked_next_power_of_two`, `Some`, `Ok`, `Err`, `String::from`, user fn/variant).
		argTmp := fb.newTemp(item.Type())
		fb.emitAssign(argTmp, Rvalue{Kind: RvUse, Left: item, Type: item.Type()})
		const synthArg = "__gr_map_arg"
		fb.pushScope()
		fb.scopes[len(fb.scopes)-1][synthArg] = argTmp.Local
		argExpr := &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: pos}, Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: synthArg}}}}
		res := fb.lowerCall(&syntax.CallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Fn: mapFn, Args: []syntax.Expr{argExpr}}, want)
		fb.popScope()
		return res
	}
	var fnOp Operand
	if _, isField := mapFn.(*syntax.FieldExpr); isField {
		// `.map(self.map_op)` (rayon's MapFolder, `map_op: &F`): the field is
		// read in place per item, never moved out of self.
		fnOp = Operand{Kind: OpCopy, Place: fb.lowerPlace(mapFn)}
	} else {
		// `take_while(not_full(found))` with `fn not_full<T>(..) -> impl
		// Fn(&T) -> bool` (rayon's find): the callable's wanted signature
		// (item in, `want` out) fixes generics the call leaves open.
		var fnWant *Type
		if want != nil && item.Type() != nil {
			fnWant = &Type{Kind: TyFnPtr, Elems: []*Type{item.Type()}, Ret: want}
		}
		fnOp = fb.lowerExpr(mapFn, fnWant)
	}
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
	// A callable value (a closure, `&F`, fn pointer or `dyn Fn` held in a
	// field or produced by an expression) is called through its type.
	if fb.l.callableRet(fnOp.Type()) != nil {
		return fb.lowerIndirectCallOps(fnOp, []Operand{item}, want, pos)
	}
	return item
}

func (fb *fnBuilder) tryLowerIterTryForEach(e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	base, yieldRef, yieldMut := fb.resolveIterableCollection(e.Recv)
	if base.Type == nil || (base.Type.Kind != TyVec && base.Type.Kind != TySlice && base.Type.Kind != TyArray) {
		return Operand{}, false
	}
	elemTy := fb.iterElemType(base)
	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	idxVar := fb.newTemp(UsizeTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})

	condBB, bodyBB, doneBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: doneBB})

	fb.cur = bodyBB
	elemP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: elemTy}), Type: elemTy}
	if yieldRef {
		elemP = fb.refOfPlace(elemP, yieldMut)
	}
	step := fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: elemP}, completeOrNil(want), e.Pos)
	// The closure's own result type is try_for_each's (`R: Try<Output = ()>`).
	resTy := step.Type()
	if resTy == nil || (resTy.Kind != TyResult && resTy.Kind != TyOption) {
		resTy = completeOrNil(want)
	}
	if resTy == nil || (resTy.Kind != TyResult && resTy.Kind != TyOption) {
		resTy = &Type{Kind: TyResult, Ok: UnitTy, Err: StringTy}
	}
	res := fb.newTemp(resTy)
	stepP := fb.toPlace(fb.coerce(step, resTy))
	disc := fb.newTemp(I32Ty)
	fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: stepP, Type: I32Ty})
	contBB, errBB := fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: contBB}}, Otherwise: errBB})

	fb.cur = errBB
	fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: stepP}, Type: resTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})

	fb.cur = contBB
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = doneBB
	if resTy.Kind == TyOption {
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{fb.unitOp()}, Type: resTy})
	} else {
		fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: resTy})
	}
	fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})

	fb.cur = exitBB
	return Operand{Kind: OpCopy, Place: res}, true
}

// tryLowerIterTryFold lowers `it.try_fold(init, |acc, x| ..)` over a
// materialized iterator: the closure's `R` (Option/Result) short-circuits on
// None/Err, which is the result; otherwise its payload is the next acc, and
// the final acc comes back wrapped as Some/Ok.
func (fb *fnBuilder) tryLowerIterTryFold(e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	cl, ok := unwrapParens(e.Args[1]).(*syntax.ClosureExpr)
	if !ok {
		return Operand{}, false
	}
	base, yieldRef, yieldMut := fb.resolveIterableCollection(e.Recv)
	if base.Type == nil || (base.Type.Kind != TyVec && base.Type.Kind != TySlice && base.Type.Kind != TyArray) {
		return Operand{}, false
	}
	elemTy := fb.iterElemType(base)
	w := completeOrNil(want)
	var accWant *Type
	if w != nil && w.Kind == TyOption {
		accWant = w.Elem
	} else if w != nil && w.Kind == TyResult {
		accWant = w.Ok
	}
	initOp := fb.lowerExpr(e.Args[0], accWant)
	accTy := initOp.Type()
	if accWant != nil {
		accTy = accWant
		initOp = fb.coerce(initOp, accTy)
	}
	acc := fb.newTemp(accTy)
	fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: initOp, Type: accTy})
	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	idxVar := fb.newTemp(UsizeTy)
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})

	condBB, bodyBB, doneBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = condBB
	cmp := fb.newTemp(BoolTy)
	fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: doneBB})

	fb.cur = bodyBB
	elemP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: elemTy}), Type: elemTy}
	if yieldRef {
		elemP = fb.refOfPlace(elemP, yieldMut)
	}
	step := fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: acc}, {Kind: OpCopy, Place: elemP}}, w)
	resTy := step.Type()
	if resTy == nil || (resTy.Kind != TyResult && resTy.Kind != TyOption) {
		resTy = w
	}
	if resTy == nil || (resTy.Kind != TyResult && resTy.Kind != TyOption) {
		resTy = &Type{Kind: TyOption, Elem: accTy}
	}
	res := fb.newTemp(resTy)
	stepP := fb.toPlace(fb.coerce(step, resTy))
	disc := fb.newTemp(I32Ty)
	fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: stepP, Type: I32Ty})
	contBB, breakBB := fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: contBB}}, Otherwise: breakBB})

	// Items consumed from a persistent iterator (`iter.try_fold(..)` with
	// `iter: &mut slice::Iter` / an iterator local): all of them, or up to
	// and including the one that broke out.
	persist := fb.isIterPlaceRecv(e.Recv, base)
	var consumed Place
	if persist {
		consumed = fb.newTemp(UsizeTy)
	}
	fb.cur = breakBB
	fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: stepP}, Type: resTy})
	if persist {
		fb.emitAssign(consumed, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	}
	fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})

	fb.cur = contBB
	payload := Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: accTy}
	if resTy.Kind == TyResult {
		payload.FieldName = "ok"
	}
	payP := Place{Local: stepP.Local, Projs: append(append([]Projection{}, stepP.Projs...), payload), Type: accTy}
	fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: payP}, Type: accTy})
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = doneBB
	wrap := "option_some"
	if resTy.Kind == TyResult {
		wrap = "result_ok"
	}
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: wrap, Elems: []Operand{{Kind: OpCopy, Place: acc}}, Type: resTy})
	if persist {
		fb.emitAssign(consumed, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: lenP}, Type: UsizeTy})
	}
	fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})

	fb.cur = exitBB
	if persist {
		fb.skipIterFront(base, Operand{Kind: OpCopy, Place: consumed})
	}
	return Operand{Kind: OpCopy, Place: res}, true
}

// isIterPlaceRecv reports whether recv, iterated as base, is an iterator
// held in a place (a local, a field, a `&mut` borrow) rather than a fresh
// adapter chain: consuming methods must advance it. A Vec or slice place is
// only ever such a receiver as a materialized iterator (`vec::IntoIter`,
// `slice::Iter`); collections themselves are not iterators.
func (fb *fnBuilder) isIterPlaceRecv(recv syntax.Expr, base Place) bool {
	if base.Type == nil || (base.Type.Kind != TySlice && base.Type.Kind != TyVec) {
		return false
	}
	switch unwrapParens(recv).(type) {
	case *syntax.PathExpr, *syntax.FieldExpr:
		return true
	}
	return false
}

// skipIterFront drops the first n items from an iterator place held as a
// slice (re-slicing it) or a Vec (whose yielded items were moved out).
func (fb *fnBuilder) skipIterFront(base Place, n Operand) {
	if base.Type.Kind == TyVec {
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_skip_front", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, n}, Type: UnitTy})
		return
	}
	rest := fb.newTemp(base.Type)
	fb.emitAssign(rest, Rvalue{Kind: RvSlice, Place: base, Mut: base.Type.Mut, HasLo: true, Left: n, Type: base.Type})
	fb.emitAssign(base, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: rest}, Type: base.Type})
}

func (fb *fnBuilder) tryLowerIterForEach(e *syntax.MethodCallExpr) (Operand, bool) {
	if op, ok := fb.lowerChainedForEach(e.Recv, e.Args[0], e.Pos); ok {
		return op, true
	}
	if zc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && zc.Method == "zip" && len(zc.Args) == 1 {
		b1, r1, m1 := fb.resolveIterableCollection(zc.Recv)
		// `a.zip(&mut it)` with `it` an iterator local: it yields its
		// items by value and is advanced by the ones the zip read.
		var consumed *Place
		var b2 Place
		var r2, m2 bool
		if p, ok := fb.iterLocalByMutRef(zc.Args[0]); ok {
			b2, consumed = p, &p
		} else {
			b2, r2, m2 = fb.resolveIterableCollection(zc.Args[0])
		}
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
		if consumed != nil {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_skip_front", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(*consumed, true)}, {Kind: OpCopy, Place: minL}}, Type: UnitTy})
		}
		return fb.unitOp(), true
	}
	base, yieldRef, yieldMut := fb.resolveIterableCollection(e.Recv)
	if base.Type == nil || (base.Type.Kind != TyVec && base.Type.Kind != TySlice && base.Type.Kind != TyArray) {
		if base.Type != nil {
			if op, cok := fb.lowerCustomIterTerminal(base, nil, "for_each", e.Args[0], nil, UnitTy, e.Pos); cok {
				return op, true
			}
		}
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
	realIdx := idxVar
	if e.Method == "rfold" {
		t1 := fb.newTemp(UsizeTy)
		fb.emitAssign(t1, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		realIdx = fb.newTemp(UsizeTy)
		fb.emitAssign(realIdx, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: t1}, Right: Operand{Kind: OpCopy, Place: idxVar}, Type: UsizeTy})
	}
	elemP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: realIdx.Local, Type: elemTy}), Type: elemTy}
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
	isCloned := false
	src := unwrapParens(e.Recv)
	if mc, ok2 := src.(*syntax.MethodCallExpr); ok2 && (mc.Method == "cloned" || mc.Method == "copied") && len(mc.Args) == 0 {
		isCloned = true
		src = unwrapParens(mc.Recv)
	}
	if mc, ok2 := src.(*syntax.MethodCallExpr); ok2 && mc.Method == "enumerate" && len(mc.Args) == 0 {
		isEnum = true
		src = mc.Recv
	}
	base, yieldRef, yieldMut := fb.resolveIterableCollection(src)
	if isCloned {
		yieldRef = false
		yieldMut = false
	}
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

// lowerConsumingVecFind lowers Iterator::find over a materialized iterator,
// popping items from the front until the predicate accepts one.
func (fb *fnBuilder) lowerConsumingVecFind(vec Place, predFn syntax.Expr) Operand {
	optTy := &Type{Kind: TyOption, Elem: vec.Type.Elem}
	res := fb.newTemp(optTy)
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: optTy})
	refP := fb.refOfPlace(vec, true)
	loopBB, bodyBB, foundBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
	fb.cur = loopBB
	opt := fb.newTemp(optTy)
	fb.emitAssign(opt, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_iter_next", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: optTy})
	disc := fb.newTemp(I32Ty)
	fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: opt, Type: I32Ty})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
	fb.cur = bodyBB
	itemP := Place{Local: opt.Local, Projs: []Projection{{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: vec.Type.Elem}}, Type: vec.Type.Elem}
	pred := fb.applyMapper(predFn, Operand{Kind: OpCopy, Place: fb.refOfPlace(itemP, false)}, BoolTy, predFn.ExprPos())
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: foundBB}}, Otherwise: loopBB})
	fb.cur = foundBB
	fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: opt}, Type: optTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
	fb.cur = exitBB
	return Operand{Kind: OpCopy, Place: res}
}

func (fb *fnBuilder) tryLowerIterFind(e *syntax.MethodCallExpr) (Operand, bool) {
	cl := unwrapParens(e.Args[0])
	switch cl.(type) {
	case *syntax.ClosureExpr, *syntax.PathExpr, *syntax.FieldExpr:
	default:
		return Operand{}, false
	}
	isEnum := false
	isCloned := false
	src := unwrapParens(e.Recv)
	if mc, ok2 := src.(*syntax.MethodCallExpr); ok2 && (mc.Method == "cloned" || mc.Method == "copied") && len(mc.Args) == 0 {
		isCloned = true
		src = unwrapParens(mc.Recv)
	}
	if mc, ok2 := src.(*syntax.MethodCallExpr); ok2 && mc.Method == "enumerate" && len(mc.Args) == 0 {
		isEnum = true
		src = mc.Recv
	}
	// `it.find(p)` / `it.by_ref().find(p)` where `it` is a materialized iterator (Vec):
	// Iterator::find advances the iterator past the match, so consume items as they are tested.
	if !isEnum && !isCloned {
		inner := unwrapParens(src)
		if mc, ok2 := inner.(*syntax.MethodCallExpr); ok2 && mc.Method == "by_ref" && len(mc.Args) == 0 {
			inner = unwrapParens(mc.Recv)
		}
		switch inner.(type) {
		case *syntax.PathExpr, *syntax.FieldExpr:
			if p := fb.derefPlaceIfRef(fb.lowerPlace(inner)); p.Type != nil && p.Type.Kind == TyVec {
				return fb.lowerConsumingVecFind(p, cl), true
			}
		}
	}
	base, yieldRef, yieldMut := fb.resolveIterableCollection(src)
	if isCloned {
		yieldRef = false
		yieldMut = false
	}
	// `(lo..hi).find(p)`: a temporary range, so iterating a materialized
	// copy is exact (a named range would have to advance past the match).
	if _, isRange := unwrapParens(src).(*syntax.RangeExpr); isRange && base.Type != nil && base.Type.Kind == TyStruct {
		if vp, ok := fb.rangeToVec(base, base.Type); ok {
			base, yieldRef, yieldMut = vp, false, false
		}
	}
	if base.Type == nil || (base.Type.Kind != TyVec && base.Type.Kind != TySlice && base.Type.Kind != TyArray) {
		var stages []iterStage
		if isEnum {
			stages = append(stages, iterStage{kind: "enumerate"})
		}
		if isCloned {
			stages = append(stages, iterStage{kind: "cloned"})
		}
		if base.Type != nil {
			if op, cok := fb.lowerCustomIterTerminal(base, stages, "find", e.Args[0], nil, nil, e.Pos); cok {
				return op, true
			}
		}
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
	realIdx := idxVar
	if e.Method == "rfold" {
		t1 := fb.newTemp(UsizeTy)
		fb.emitAssign(t1, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		realIdx = fb.newTemp(UsizeTy)
		fb.emitAssign(realIdx, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: t1}, Right: Operand{Kind: OpCopy, Place: idxVar}, Type: UsizeTy})
	}
	elemP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: realIdx.Local, Type: elemTy}), Type: elemTy}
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
	pred := fb.applyMapper(cl, Operand{Kind: OpCopy, Place: refItem}, BoolTy, e.Pos)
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
	arg := unwrapParens(e.Args[0])
	switch arg.(type) {
	case *syntax.ClosureExpr, *syntax.PathExpr, *syntax.FieldExpr:
	default:
		return Operand{}, false
	}
	base, yieldRef, yieldMut := fb.resolveIterableCollection(e.Recv)
	if base.Type == nil || (base.Type.Kind != TyVec && base.Type.Kind != TySlice && base.Type.Kind != TyArray) {
		if base.Type != nil {
			if op, cok := fb.lowerCustomIterTerminal(base, nil, "position", e.Args[0], nil, nil, e.Pos); cok {
				return op, true
			}
		}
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
	realIdx := idxVar
	if e.Method == "rposition" {
		t1 := fb.newTemp(UsizeTy)
		fb.emitAssign(t1, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		realIdx = fb.newTemp(UsizeTy)
		fb.emitAssign(realIdx, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: t1}, Right: Operand{Kind: OpCopy, Place: idxVar}, Type: UsizeTy})
	}
	elemP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: realIdx.Local, Type: elemTy}), Type: elemTy}
	if yieldRef {
		elemP = fb.refOfPlace(elemP, yieldMut)
	}
	pred := fb.applyMapper(arg, Operand{Kind: OpCopy, Place: elemP}, BoolTy, e.Pos)
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: foundBB}}, Otherwise: stepBB})

	fb.cur = foundBB
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: realIdx}}, Type: optTy})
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
	var mapFn syntax.Expr
	var base Place
	var yieldRef, yieldMut bool
	if _, stages := peelIterChain(e.Recv); len(stages) > 0 {
		if vecOp, ok := fb.lowerChainedCollect(e.Recv, nil, e.Pos); ok {
			base = fb.toPlace(vecOp)
		}
	}
	if base.Type == nil {
		src := unwrapParens(e.Recv)
		if mc, ok := src.(*syntax.MethodCallExpr); ok && mc.Method == "map" && len(mc.Args) == 1 {
			mapFn = mc.Args[0]
			src = unwrapParens(mc.Recv)
		}
		base, yieldRef, yieldMut = fb.resolveIterableCollection(src)
	}
	if base.Type == nil || (base.Type.Kind != TyVec && base.Type.Kind != TySlice && base.Type.Kind != TyArray) {
		var stages []iterStage
		if mapFn != nil {
			stages = []iterStage{{kind: "map", arg: mapFn}}
		}
		if base.Type != nil {
			if op, cok := fb.lowerCustomIterTerminal(base, stages, "fold", e.Args[1], e.Args[0], want, e.Pos); cok {
				return op, true
			}
		}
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
	// A callable value as the fold op (`fold(None, &f)`, `fold(init, f)` with
	// f a closure, a fn item or a `dyn Fn`): evaluated once, called per item.
	var foldFn Operand
	switch x := unwrapParens(e.Args[1]).(type) {
	case *syntax.ClosureExpr:
	case *syntax.PathExpr:
		if n := len(x.Path.Segments); n >= 2 && (x.Path.Segments[n-1].Name == "max" || x.Path.Segments[n-1].Name == "min") {
			break
		}
		foldFn = fb.lowerExpr(e.Args[1], nil)
	default:
		foldFn = fb.lowerExpr(e.Args[1], nil)
	}
	// `fold(None, &f)`: the callable's result types the untyped init.
	if want == nil && isDefaultGenericTy(accTy) && foldFn.Type() != nil {
		if rt := fb.l.callableRet(foldFn.Type()); rt != nil && rt.Kind == accTy.Kind && !isDefaultGenericTy(rt) {
			fb.refineLocalType(acc.Local, rt)
			accTy = rt
			acc.Type = rt
		}
	}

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
	realIdx := idxVar
	if e.Method == "rfold" {
		t1 := fb.newTemp(UsizeTy)
		fb.emitAssign(t1, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		realIdx = fb.newTemp(UsizeTy)
		fb.emitAssign(realIdx, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: t1}, Right: Operand{Kind: OpCopy, Place: idxVar}, Type: UsizeTy})
	}
	elemP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: realIdx.Local, Type: elemTy}), Type: elemTy}
	if yieldRef {
		elemP = fb.refOfPlace(elemP, yieldMut)
	}
	itemOp := Operand{Kind: OpCopy, Place: elemP}
	if mapFn != nil {
		itemOp = fb.applyMapper(mapFn, itemOp, accTy, e.Pos)
	}
	var nextAcc Operand
	foldHint := accTy
	if want == nil && isDefaultGenericTy(accTy) {
		foldHint = nil
	}
	if cl, ok := unwrapParens(e.Args[1]).(*syntax.ClosureExpr); ok {
		nextAcc = fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: acc}, itemOp}, foldHint)
	} else if foldFn.Type() != nil {
		nextAcc = fb.lowerIndirectCallOps(foldFn, []Operand{{Kind: OpCopy, Place: acc}, itemOp}, foldHint, e.Pos)
	} else if pe, ok := unwrapParens(e.Args[1]).(*syntax.PathExpr); ok && len(pe.Path.Segments) >= 2 {
		// e.g. `f64::max`, `f32::min`
		fnName := pe.Path.Segments[len(pe.Path.Segments)-1].Name
		tmp := fb.newTemp(accTy)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "math_" + fnName, Elems: []Operand{{Kind: OpCopy, Place: acc}, fb.coerce(itemOp, accTy)}, Type: accTy})
		nextAcc = Operand{Kind: OpCopy, Place: tmp}
	}
	if nextAcc.Type() == nil {
		nextAcc = Operand{Kind: OpCopy, Place: acc}
	}
	if want == nil && isDefaultGenericTy(accTy) && nextAcc.Type() != nil && !isDefaultGenericTy(nextAcc.Type()) && nextAcc.Type().Kind == accTy.Kind {
		fb.refineLocalType(acc.Local, nextAcc.Type())
		accTy = nextAcc.Type()
		acc.Type = accTy
	}
	fb.emitAssign(acc, Rvalue{Kind: RvUse, Left: fb.coerce(nextAcc, accTy), Type: accTy})
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})

	fb.cur = exitBB
	return Operand{Kind: OpCopy, Place: acc}, true
}

func (fb *fnBuilder) lowerMapEntryMethod(me *mapEntryInfo, base Place, e *syntax.MethodCallExpr) (Operand, bool) {
	mapRefTy := &Type{Kind: TyRef, Elem: me.mapTy, Mut: true}
	mapF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "map", Type: mapRefTy}), Type: mapRefTy}
	keyF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 1, FieldName: "key", Type: me.mapTy.Key}), Type: me.mapTy.Key}
	switch e.Method {
	case "key":
		if len(e.Args) == 0 {
			return Operand{Kind: OpCopy, Place: fb.refOfPlace(keyF, false)}, true
		}
	case "into_key":
		if !me.occupied && len(e.Args) == 0 {
			return Operand{Kind: OpCopy, Place: keyF}, true
		}
	case "get":
		if me.occupied && len(e.Args) == 0 {
			rt := &Type{Kind: TyRef, Elem: me.mapTy.Val}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_index", Elems: []Operand{{Kind: OpCopy, Place: mapF}, {Kind: OpCopy, Place: keyF}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
	case "get_mut", "into_mut":
		if me.occupied && len(e.Args) == 0 {
			rt := &Type{Kind: TyRef, Elem: me.mapTy.Val, Mut: true}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_index", Elems: []Operand{{Kind: OpCopy, Place: mapF}, {Kind: OpCopy, Place: keyF}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
	case "insert":
		if len(e.Args) == 1 {
			v := fb.coerce(fb.lowerExpr(e.Args[0], me.mapTy.Val), me.mapTy.Val)
			fb.markMoved(v)
			ot := &Type{Kind: TyOption, Elem: me.mapTy.Val}
			oldOpt := fb.newTemp(ot)
			fb.emitAssign(oldOpt, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_insert", Elems: []Operand{{Kind: OpCopy, Place: mapF}, {Kind: OpCopy, Place: keyF}, v}, Type: ot})
			if me.occupied {
				old := fb.newTemp(me.mapTy.Val)
				fb.emitAssign(old, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_unwrap", Elems: []Operand{{Kind: OpCopy, Place: oldOpt}}, Type: me.mapTy.Val})
				return Operand{Kind: OpCopy, Place: old}, true
			}
			rt := &Type{Kind: TyRef, Elem: me.mapTy.Val, Mut: true}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_index", Elems: []Operand{{Kind: OpCopy, Place: mapF}, {Kind: OpCopy, Place: keyF}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
	case "insert_default":
		if !me.occupied && len(e.Args) == 0 {
			def := fb.lowerDefaultValue(me.mapTy.Val, e.Pos)
			ot := &Type{Kind: TyOption, Elem: me.mapTy.Val}
			oldOpt := fb.newTemp(ot)
			fb.emitAssign(oldOpt, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_insert", Elems: []Operand{{Kind: OpCopy, Place: mapF}, {Kind: OpCopy, Place: keyF}, def}, Type: ot})
			rt := &Type{Kind: TyRef, Elem: me.mapTy.Val, Mut: true}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_index", Elems: []Operand{{Kind: OpCopy, Place: mapF}, {Kind: OpCopy, Place: keyF}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
	case "remove":
		if me.occupied && len(e.Args) == 0 {
			ot := &Type{Kind: TyOption, Elem: me.mapTy.Val}
			rmOpt := fb.newTemp(ot)
			fb.emitAssign(rmOpt, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_remove", Elems: []Operand{{Kind: OpCopy, Place: mapF}, {Kind: OpCopy, Place: keyF}}, Type: ot})
			val := fb.newTemp(me.mapTy.Val)
			fb.emitAssign(val, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_unwrap", Elems: []Operand{{Kind: OpCopy, Place: rmOpt}}, Type: me.mapTy.Val})
			return Operand{Kind: OpCopy, Place: val}, true
		}
	case "remove_entry":
		if me.occupied && len(e.Args) == 0 {
			ot := &Type{Kind: TyOption, Elem: me.mapTy.Val}
			rmOpt := fb.newTemp(ot)
			fb.emitAssign(rmOpt, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_remove", Elems: []Operand{{Kind: OpCopy, Place: mapF}, {Kind: OpCopy, Place: keyF}}, Type: ot})
			val := fb.newTemp(me.mapTy.Val)
			fb.emitAssign(val, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_unwrap", Elems: []Operand{{Kind: OpCopy, Place: rmOpt}}, Type: me.mapTy.Val})
			tt := &Type{Kind: TyTuple, Elems: []*Type{me.mapTy.Key, me.mapTy.Val}}
			tup := fb.newTemp(tt)
			fb.emitAssign(tup, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: keyF}, {Kind: OpCopy, Place: val}}, Type: tt})
			return Operand{Kind: OpCopy, Place: tup}, true
		}
	}
	return Operand{}, false
}

// dropDiscardedResultPart drops a by-value Result receiver's payload that the
// method discards (`r.ok()` on Err drops the error; `r.err()` on Ok drops the
// value). A borrowed receiver keeps its payload.
func (fb *fnBuilder) dropDiscardedResultPart(recvPlace, base Place, bty *Type, okPart bool) {
	if recvPlace.Type == nil || recvPlace.Type.Kind != TyResult {
		return
	}
	ft, name := bty.Err, "err"
	if okPart {
		ft, name = bty.Ok, "ok"
	}
	if ft == nil || !fb.l.needsDrop(ft) {
		return
	}
	fb.emitDropPlace(Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: name, Type: ft}), Type: ft})
}

// resultBorrowingMethods take a Result by reference; resultConsumingMethods
// take it by value (moving its payload out).
var resultBorrowingMethods = map[string]bool{"is_ok": true, "is_err": true, "as_ref": true, "as_mut": true, "as_deref": true, "as_deref_mut": true, "iter": true, "iter_mut": true}
var resultConsumingMethods = map[string]bool{
	"unwrap": true, "expect": true, "unwrap_or": true, "unwrap_or_else": true, "unwrap_or_default": true,
	"unwrap_err": true, "expect_err": true, "unwrap_unchecked": true, "ok": true, "err": true,
	"map": true, "map_err": true, "map_or": true, "map_or_else": true, "and_then": true, "or_else": true,
	"and": true, "or": true, "into_iter": true, "inspect": true, "inspect_err": true, "is_ok_and": true, "is_err_and": true,
	"flatten": true, "transpose": true,
}

// optionConsumingMethods take an Option by value: the payload moves on (or
// is dropped by the method), so the receiver itself does not drop it.
var optionConsumingMethods = map[string]bool{
	"unwrap": true, "expect": true, "unwrap_or": true, "unwrap_or_else": true, "unwrap_or_default": true,
	"unwrap_unchecked": true, "map": true, "map_or": true, "map_or_else": true, "and_then": true,
	"and": true, "or": true, "or_else": true, "xor": true, "ok_or": true, "ok_or_else": true,
	"filter": true, "flatten": true, "zip": true, "unzip": true, "into_iter": true, "inspect": true,
	"is_some_and": true, "is_none_or": true, "transpose": true,
}

// lowerIsTerminal lowers std::io::IsTerminal::is_terminal on a File or a
// stdio handle / lock (isatty of its descriptor).
func (fb *fnBuilder) lowerIsTerminal(p Place) (Operand, bool) {
	t := p.Type
	switch {
	case t == nil:
		return Operand{}, false
	case t.Kind == TyStdout || t.Kind == TyStderr:
	case t.Kind == TyStruct && strings.Contains(t.Name, "Stdin"):
	default:
		return Operand{}, false
	}
	tmp := fb.newTemp(BoolTy)
	fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "is_terminal", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(p, false)}}, Type: BoolTy})
	return Operand{Kind: OpCopy, Place: tmp}, true
}

// boxOfType is MIR's Box<t>: the fat slice / str itself for Box<[T]> /
// Box<str>, an owned trait object for Box<dyn Trait>, else TyBox.
func boxOfType(t *Type) *Type {
	switch t.Kind {
	case TySlice, TyStr:
		return t
	case TyDynTrait:
		cp := *t
		cp.DynOwned = true
		return &cp
	}
	return &Type{Kind: TyBox, Elem: t}
}

// implFmtTrait is the format spec trait ("?", "x", ..) of the std fmt trait
// whose impl the function being lowered belongs to, "" (Display) otherwise.
func (fb *fnBuilder) implFmtTrait() string {
	d := fb.def
	if d == nil || d.Impl == nil || d.Impl.Trait == nil || d.Impl.Trait.Mod == nil || d.Impl.Trait.Mod.Crate != fb.l.cp.Std {
		return ""
	}
	switch d.Impl.Trait.Name {
	case "Debug":
		return "?"
	case "LowerHex":
		return "x"
	case "UpperHex":
		return "X"
	case "Octal":
		return "o"
	case "Binary":
		return "b"
	case "LowerExp":
		return "e"
	case "UpperExp":
		return "E"
	}
	return ""
}

// isBareNonePath reports a plain `None` (no turbofish) expression.
func isBareNonePath(e syntax.Expr) bool {
	pe, ok := unwrapParens(e).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
		return false
	}
	last := pe.Path.Segments[len(pe.Path.Segments)-1]
	return last.Name == "None" && last.Args == nil
}

// noneRecvHint types a bare `None` receiver from the call's argument:
// `None.unwrap_or(d)` is Option<typeof d>, `None.or(o)` is typeof o.
func (fb *fnBuilder) noneRecvHint(e *syntax.MethodCallExpr) *Type {
	at := completeOrNil(fb.syntacticExprType(e.Args[0]))
	if at == nil {
		return nil
	}
	if e.Method == "unwrap_or" {
		return &Type{Kind: TyOption, Elem: at}
	}
	if at.Kind == TyOption {
		return at
	}
	return nil
}

// dropUnusedArg drops an already-evaluated argument the method discards
// (`opt.unwrap_or(d)` on Some drops d) and keeps it from dropping again.
func (fb *fnBuilder) dropUnusedArg(op Operand) {
	if op.Kind == OpConst || op.Type() == nil || !fb.l.needsDrop(op.Type()) {
		return
	}
	fb.emitDropPlace(op.Place)
}

// lowerUnusedHasherArgs evaluates a HashMap / HashSet constructor's capacity
// and BuildHasher arguments for their side effects. Native maps hash with
// their own function: a custom hasher can only change the (unspecified)
// iteration order, so the hasher value is dropped here.
func (fb *fnBuilder) lowerUnusedHasherArgs(ctor string, args []syntax.Expr) {
	for i, a := range args {
		if (ctor == "with_capacity" || ctor == "with_capacity_and_hasher") && i == 0 {
			fb.coerce(fb.lowerExpr(a, UsizeTy), UsizeTy)
			continue
		}
		op := fb.lowerExpr(a, nil)
		if op.Kind != OpConst {
			fb.dropUnusedArg(op)
			fb.markMoved(op)
		}
	}
}

func (fb *fnBuilder) lowerStdMethod(recvPlace Place, e *syntax.MethodCallExpr, want *Type) Operand {
	if recvPlace.Type != nil && len(recvPlace.Projs) == 0 && isOwnedRvalue(e.Recv) && !fb.termSet(fb.cur) {
		// A temporary Rc / Weak (or an Option of one) that the call only borrows
		// (`w.upgrade().is_some()`, `Rc::clone(&a).borrow()`) drops at the end of
		// the statement.
		inner := recvPlace.Type
		if inner.Kind == TyOption {
			switch e.Method {
			case "is_some", "is_none", "as_ref", "as_deref", "as_mut", "iter":
				inner = inner.Elem
			default:
				inner = nil
			}
		}
		if inner != nil && (inner.Kind == TyRc || inner.Kind == TyWeak || stdMethodBorrowsRecv(recvPlace.Type, e.Method)) {
			fb.markStmtTemp(recvPlace.Local)
		} else if inner != nil && inner.Kind == TyResult && resultBorrowingMethods[e.Method] {
			// `f().is_ok()`: the temporary Result drops at the statement end.
			fb.markStmtTemp(recvPlace.Local)
		}
	}
	// `r.unwrap_or_else(|e| ..)`, `r.ok()`, `r.map(f)`: a by-value Result
	// receiver hands its payload on, so the Result itself does not drop it.
	if recvPlace.Type != nil && recvPlace.Type.Kind == TyResult && resultConsumingMethods[e.Method] {
		defer fb.markMoved(Operand{Kind: OpCopy, Place: recvPlace})
	}
	// `opt.unwrap_or(d)`, `opt.map(f)`: the same for a by-value Option whose
	// payload needs dropping (otherwise the receiver drops it again).
	if recvPlace.Type != nil && recvPlace.Type.Kind == TyOption && optionConsumingMethods[e.Method] && fb.l.needsDrop(recvPlace.Type) {
		defer fb.markMoved(Operand{Kind: OpCopy, Place: recvPlace})
	}
	// `arr.index(i)` / `v.index_mut(1..3)` (Index called by name, tokio's
	// block::Values): `&(*recv)[i]`, through a hidden binding of the
	// already evaluated receiver.
	if (e.Method == "index" || e.Method == "index_mut") && len(e.Args) == 1 && recvPlace.Type != nil {
		base := recvPlace
		for base.Type != nil && base.Type.Kind == TyRef && base.Type.Elem != nil {
			base = fb.derefPlace(base)
		}
		if bt := base.Type; bt != nil && (bt.Kind == TyArray || bt.Kind == TyVec || bt.Kind == TySlice || bt.Kind == TyStr || bt.Kind == TyString || bt.Kind == TyHashMap) {
			mut := e.Method == "index_mut"
			ref := fb.refOfPlace(base, mut)
			name := "__index_recv_" + strconv.Itoa(len(fb.fn.Locals))
			fb.pushScope()
			fb.bindName(name, ref.Local)
			pos := e.Pos
			recv := &syntax.UnaryExpr{ExprBase: syntax.ExprBase{Pos: pos}, Op: "*", X: &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: pos}, Path: &syntax.Path{Pos: pos, Segments: []syntax.PathSegment{{Name: name, Pos: pos}}}}}
			res := fb.lowerExpr(&syntax.RefExpr{ExprBase: syntax.ExprBase{Pos: pos}, Mut: mut, X: &syntax.IndexExpr{ExprBase: syntax.ExprBase{Pos: pos}, X: recv, Index: e.Args[0]}}, want)
			fb.popScope()
			return res
		}
	}
	if e.Method == "clone" && len(e.Args) == 0 && want != nil && recvPlace.Type != nil && recvPlace.Type.Kind == TyRef && !recvPlace.Type.Mut && TypeEq(want, recvPlace.Type) {
		// `x.clone()` with `x: &T` wanted as `&T`: in the generic source it
		// was `<I::Item as Clone>::clone` with I::Item = &T (the reference
		// is copied); `T::clone` would not type-check there.
		tmp := fb.newTemp(recvPlace.Type)
		fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: recvPlace}, Type: recvPlace.Type})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	if e.Method == "clone" && len(e.Args) == 0 && recvPlace.Type != nil && recvPlace.Type.Kind == TyRef && recvPlace.Type.Elem != nil && recvPlace.Type.Elem.Kind == TyRef && !recvPlace.Type.Elem.Mut {
		// `rr.clone()` with `rr: &&T`: the probe meets `Clone for &T` at the
		// first step (self: &&T), copying the inner reference.
		inner := fb.derefPlace(recvPlace)
		tmp := fb.newTemp(inner.Type)
		fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: inner}, Type: inner.Type})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	base := fb.derefPlaceIfRef(recvPlace)
	if (e.Method == "deref" || e.Method == "deref_mut") && len(e.Args) == 0 && base.Type != nil {
		// `Deref::deref` called by name (`cart.deref()` with `cart: Box<String>`):
		// one step, to the pointee (Box/Rc/guards) or the str/slice view.
		isMut := e.Method == "deref_mut"
		switch base.Type.Kind {
		case TyBox, TyRc, TyMutexGuard, TyRwGuard:
			return Operand{Kind: OpCopy, Place: fb.refOfPlace(fb.derefPlace(base), isMut)}
		case TyString:
			return fb.coerce(Operand{Kind: OpCopy, Place: base}, StrTy)
		case TyVec:
			return fb.placeAsSlice(base, isMut)
		case TySlice, TyStr:
			// `&[T]` / `&str` (fat values in MIR) deref to themselves.
			return Operand{Kind: OpCopy, Place: base}
		}
	}
	if e.Method != "clone" {
		for base.Type != nil && (base.Type.Kind == TyRc || base.Type.Kind == TyBox || base.Type.Kind == TyRef || base.Type.Kind == TyMutexGuard || base.Type.Kind == TyRwGuard) {
			base = fb.derefPlace(base)
		}
	}
	bty := base.Type
	if bty == nil {
		fb.fail(e.Pos, "method `%s` on unknown type", e.Method)
		return fb.unitOp()
	}
	if op, ok := fb.lowerCollMethod(base, bty, e, want); ok {
		return op
	}
	if op, ok := fb.lowerHashMethod(base, bty, e); ok {
		return op
	}
	if op, ok := fb.lowerStdioMethod(base, bty, e); ok {
		return op
	}
	if op, ok := fb.lowerIoMethod(recvPlace, base, bty, e, want); ok {
		return op
	}
	if op, ok := fb.lowerNumMethod(base, bty, e); ok {
		return op
	}
	if bty.Kind == TyDynTrait && bty.DynOwned && len(e.Args) == 0 && (e.Method == "as_ref" || e.Method == "as_mut") {
		// `Box<dyn T>::as_ref()`: the same fat pointer, borrowed.
		rt := *bty
		rt.DynOwned = false
		tmp := fb.newTemp(&rt)
		fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: base}, Type: &rt})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	if bty.Kind == TyStruct && strings.HasPrefix(bty.Name, "gr_ty_std__RangeInclusive__") && len(e.Args) == 0 {
		// `r.start()` / `r.end()` borrow the bounds; `r.into_inner()` moves
		// them out as a pair.
		if sd := fb.l.structMap[bty.Name]; sd != nil && len(sd.Fields) >= 2 {
			field := func(i int) Place {
				f := sd.Fields[i]
				return Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: f.Name, Type: f.Type}), Type: f.Type}
			}
			switch e.Method {
			case "start", "end":
				i := 0
				if e.Method == "end" {
					i = 1
				}
				return Operand{Kind: OpCopy, Place: fb.refOfPlace(field(i), false)}
			case "into_inner":
				et := sd.Fields[0].Type
				tt := &Type{Kind: TyTuple, Elems: []*Type{et, et}}
				tmp := fb.newTemp(tt)
				fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: field(0)}, {Kind: OpCopy, Place: field(1)}}, Type: tt})
				fb.markMoved(Operand{Kind: OpCopy, Place: base})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}
	}
	if bty.Uninit && (e.Method == "as_ptr" || e.Method == "as_mut_ptr") && len(e.Args) == 0 {
		// `MaybeUninit<T>` is erased to T (marked Uninit): its as_ptr is a raw
		// pointer to the place itself, not T's own as_ptr (`ManuallyDrop<Vec<u8>>`
		// still delegates to the Vec's).
		et := *bty
		et.NoDrop, et.Uninit = false, false
		pt := &Type{Kind: TyPtr, Elem: &et, Mut: e.Method == "as_mut_ptr"}
		tmp := fb.newTemp(pt)
		fb.emitAssign(tmp, Rvalue{Kind: RvRef, Place: base, Mut: pt.Mut, Type: pt})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	if bty.Kind == TyPtr && e.Method == "drop_in_place" && len(e.Args) == 0 {
		// `ptr.drop_in_place()`: the pointee's drop glue, in place.
		if bty.Elem != nil && fb.l.needsDrop(bty.Elem) {
			fb.emitDropPlace(fb.derefPlace(base))
		}
		return fb.unitOp()
	}

	if bty.Kind == TyStruct {
		if me := fb.l.mapEntryTypes[bty.Name]; me != nil {
			if op, ok := fb.lowerMapEntryMethod(me, base, e); ok {
				return op
			}
		}
	}

	if bty.Kind == TyDynTrait && e.Method == "nth" && len(e.Args) == 1 {
		if op, ok := fb.lowerDynNth(base, fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)); ok {
			return op
		}
	}
	// `impl Iterator` / `Box<dyn Iterator>` receivers of self-consuming adapters and
	// consumers: drain into the Vec form MIR uses for materialized iterators, then
	// dispatch on that (adapters that may stop early on infinite sources are excluded).
	if bty.Kind == TyDynTrait && dynDrainMethods[e.Method] {
		if vp, ok := fb.drainDynIter(base); ok {
			synName := fmt.Sprintf("__gr_drained_%d", vp.Local)
			fb.pushScope()
			fb.bindName(synName, vp.Local)
			res := fb.lowerMethodCall(&syntax.MethodCallExpr{
				ExprBase: syntax.ExprBase{Pos: e.Pos},
				Recv:     &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: synName}}}},
				Method:   e.Method,
				Turbo:    e.Turbo,
				Args:     e.Args,
			}, want)
			fb.popScope()
			return res
		}
	}

	if bty.Kind == TyCell || bty.Kind == TyRefCell {
		if op, ok := fb.lowerCellMethod(base, bty, e, want); ok {
			return op
		}
	}
	if bty.Kind == TyWeak {
		wop := Operand{Kind: OpCopy, Place: base}
		switch {
		case e.Method == "upgrade" && len(e.Args) == 0:
			rt := &Type{Kind: TyOption, Elem: &Type{Kind: TyRc, Elem: bty.Elem}}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "weak_upgrade", Elems: []Operand{wop}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		case e.Method == "clone" && len(e.Args) == 0:
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "weak_clone", Elems: []Operand{wop}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		case (e.Method == "strong_count" || e.Method == "weak_count") && len(e.Args) == 0:
			tmp := fb.newTemp(UsizeTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "weak_" + e.Method, Elems: []Operand{wop}, Type: UsizeTy})
			return Operand{Kind: OpCopy, Place: tmp}
		case e.Method == "ptr_eq" && len(e.Args) == 1:
			o := fb.lowerExpr(e.Args[0], nil)
			if o.Type() != nil && o.Type().Kind == TyRef {
				o = fb.coerce(o, o.Type().Elem)
			}
			tmp := fb.newTemp(BoolTy)
			if ot := o.Type(); ot != nil && ot.Kind == TyWeak {
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_eq", Elems: []Operand{wop, o}, Type: BoolTy})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			fb.emitAssign(tmp, Rvalue{Kind: RvBinary, Op: "==", Left: wop, Right: o, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
	}

	if bty.Kind == TyVec {
		// VecDeque accessors that are Vec/slice methods under another name.
		alias := map[string]string{"front": "first", "back": "last", "front_mut": "first_mut", "back_mut": "last_mut", "make_contiguous": "as_mut_slice"}[e.Method]
		if alias != "" && len(e.Args) == 0 {
			ne := *e
			ne.Method = alias
			return fb.lowerStdMethod(recvPlace, &ne, want)
		}
		if bty.Deque && (e.Method == "as_slices" || e.Method == "as_mut_slices") && len(e.Args) == 0 {
			// The deque is stored contiguously: everything, then an empty tail.
			isMut := e.Method == "as_mut_slices"
			st := &Type{Kind: TySlice, Elem: bty.Elem, Mut: isMut}
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			whole := fb.newTemp(st)
			fb.emitAssign(whole, Rvalue{Kind: RvSlice, Place: base, Mut: isMut, Type: st})
			empty := fb.newTemp(st)
			fb.emitAssign(empty, Rvalue{Kind: RvSlice, Place: base, Mut: isMut, Left: Operand{Kind: OpCopy, Place: lenP}, HasLo: true, Right: Operand{Kind: OpCopy, Place: lenP}, HasHi: true, Type: st})
			tt := &Type{Kind: TyTuple, Elems: []*Type{st, st}}
			tup := fb.newTemp(tt)
			fb.emitAssign(tup, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: whole}, {Kind: OpCopy, Place: empty}}, Type: tt})
			return Operand{Kind: OpCopy, Place: tup}
		}
		if bty.Deque && e.Method == "remove" && len(e.Args) == 1 {
			// `VecDeque::remove(i) -> Option<T>`: None past the end.
			idx := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			ot := &Type{Kind: TyOption, Elem: bty.Elem}
			res := fb.newTemp(ot)
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			in := fb.newTemp(BoolTy)
			fb.emitAssign(in, Rvalue{Kind: RvBinary, Op: "<", Left: idx, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: in}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			el := fb.newTemp(bty.Elem)
			fb.emitAssign(el, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_remove", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, idx}, Type: bty.Elem})
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: el}}, Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}
	}

	if bty.Kind == TySlice && bty.FatPtr && len(e.Args) == 0 {
		// Methods of `*const [T]` / `NonNull<[T]>` (not of `[T]`).
		switch e.Method {
		case "as_ptr", "as_mut_ptr", "clone":
			return Operand{Kind: OpCopy, Place: base}
		case "as_ref", "as_mut":
			return fb.retypeSlice(Operand{Kind: OpCopy, Place: base}, false)
		case "cast":
			et := U8Ty
			if e.Turbo != nil && len(e.Turbo.Args) > 0 && e.Turbo.Args[0].Type != nil {
				et = fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			} else if want != nil && want.Kind == TyPtr && want.Elem != nil {
				et = want.Elem
			}
			ep := &Type{Kind: TyPtr, Elem: bty.Elem, Mut: true}
			raw := fb.newTemp(ep)
			fb.emitAssign(raw, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_as_ptr", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}}, Type: ep})
			pt := &Type{Kind: TyPtr, Elem: et, Mut: true}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: raw}, CastTy: pt, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
	}
	if bty.Kind == TyFormatter || bty.Kind == TyDebugBuilder {
		if op, ok := fb.lowerFmtBuilderMethod(base, bty, e); ok {
			return op
		}
	}
	if e.Method == "step_by" && len(e.Args) == 1 {
		if op, ok := fb.lowerStepBy(base, bty, e); ok {
			return op
		}
	}
	if e.Method == "rev" && len(e.Args) == 0 && bty.Kind == TyStruct {
		// `(a..=b).rev()` as a value (e.g. then `.step_by(n)`): the items reversed.
		if v, ok := fb.rangeToVec(base, bty); ok {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_reverse", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(v, true)}}, Type: UnitTy})
			return Operand{Kind: OpCopy, Place: v}
		}
	}
	if (e.Method == "rotate_left" || e.Method == "rotate_right") && len(e.Args) == 1 && (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray) {
		sl := fb.placeAsSlice(base, true)
		k := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_" + e.Method, Elems: []Operand{sl, k}, Type: UnitTy})
		return fb.unitOp()
	}
	if op, isCmp := map[string]string{"eq": "==", "ne": "!=", "lt": "<", "le": "<=", "gt": ">", "ge": ">="}[e.Method]; isCmp && len(e.Args) == 1 && bty.Kind != TyStruct && bty.Kind != TyEnum && bty.Kind != TyDynTrait {
		// PartialEq/PartialOrd methods (`a.eq(&b)`) and Iterator's
		// comparisons of materialized iterators (`a.iter().eq(b.iter())`)
		// on builtin types are the operators.
		// Bound as references: the operands stay owned by their places.
		seq := strconv.Itoa(len(fb.fn.Locals))
		aName, bName := "__cmp_a_"+seq, "__cmp_b_"+seq
		aRef := fb.refOfPlace(base, false)
		bOp := fb.lowerExpr(e.Args[0], nil)
		var bRef Place
		if bt := bOp.Type(); bt != nil && bt.Kind == TyRef && bt.Elem != nil {
			bRef = fb.toPlace(bOp)
		} else {
			bRef = fb.refOfPlace(fb.toPlace(bOp), false)
		}
		if op, ok := fb.lowerSeqEqMixedRef(aRef, bRef, e); ok {
			return op
		}
		fb.pushScope()
		fb.bindName(aName, aRef.Local)
		fb.bindName(bName, bRef.Local)
		pathOf := func(n string) syntax.Expr {
			return &syntax.UnaryExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Op: "*", X: &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Path: &syntax.Path{Pos: e.Pos, Segments: []syntax.PathSegment{{Name: n, Pos: e.Pos}}}}}
		}
		res := fb.lowerExpr(&syntax.BinaryExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Op: op, L: pathOf(aName), R: pathOf(bName)}, BoolTy)
		fb.popScope()
		return res
	}

	switch e.Method {
	case "len":
		if bty.Kind == TyStr || bty.Kind == TyString || bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray || bty.Kind == TyHashMap || bty.Kind == TyHashSet {
			tmp := fb.newTemp(UsizeTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyStruct && len(e.Args) == 0 {
			if op, ok := fb.lowerRangeLen(base, bty); ok {
				return op
			}
		}

	case "size_hint":
		var l Operand
		if (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray) && len(e.Args) == 0 {
			lp := fb.newTemp(UsizeTy)
			fb.emitAssign(lp, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			l = Operand{Kind: OpCopy, Place: lp}
		} else if bty.Kind == TyStruct && len(e.Args) == 0 {
			// An integer Range / RangeInclusive: exactly its len.
			if op, ok := fb.lowerRangeLen(base, bty); ok {
				l = op
			}
		}
		if l.Type() != nil {
			optU := &Type{Kind: TyOption, Elem: UsizeTy}
			upper := fb.newTemp(optU)
			fb.emitAssign(upper, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{l}, Type: optU})
			tt := &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, optU}}
			tmp := fb.newTemp(tt)
			fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{l, {Kind: OpCopy, Place: upper}}, Type: tt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "is_empty":
		if bty.Kind == TyStr || bty.Kind == TyString || bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray || bty.Kind == TyHashMap || bty.Kind == TyHashSet {
			l := fb.newTemp(UsizeTy)
			fb.emitAssign(l, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: l}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "clone_from":
		if len(e.Args) == 1 {
			src := fb.toPlace(fb.lowerExpr(e.Args[0], nil))
			srcVal := fb.derefPlaceIfRef(src)
			if len(base.Projs) == 0 && srcVal.Type != nil && !TypeEq(bty, srcVal.Type) && (isDefaultGenericTy(bty) || (bty.Kind == srcVal.Type.Kind && (bty.Kind == TyHashSet || bty.Kind == TyVec || bty.Kind == TyHashMap))) {
				bty = srcVal.Type
				base.Type = bty
				fb.refineLocalType(base.Local, bty)
			}
			var cloned Operand
			if fb.l.needsDeepClone(srcVal.Type) {
				cfn := fb.l.ensureCloneFn(srcVal.Type)
				rp := fb.refOfPlace(srcVal, false)
				tmp := fb.newTemp(srcVal.Type)
				nextBB := fb.newBlock()
				fb.terminate(Terminator{Kind: TermCall, Callee: cfn, Args: []Operand{{Kind: OpCopy, Place: rp}}, Dest: &tmp, Next: nextBB})
				fb.cur = nextBB
				cloned = Operand{Kind: OpCopy, Place: tmp}
			} else {
				cloned = Operand{Kind: OpCopy, Place: srcVal}
			}
			fb.emitAssign(base, Rvalue{Kind: RvUse, Left: fb.coerce(cloned, bty), Type: bty})
			return fb.unitOp()
		}

	case "clone":
		if bty.Kind == TyString {
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_clone", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyRc || bty.Kind == TyDynTrait && bty.DynRc {
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_clone", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if fb.l.needsDeepClone(bty) {
			cfn := fb.l.ensureCloneFn(bty)
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(bty)
			nextBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermCall, Callee: cfn, Args: []Operand{{Kind: OpCopy, Place: refP}}, Dest: &tmp, Next: nextBB})
			fb.cur = nextBB
			return Operand{Kind: OpCopy, Place: tmp}
		}
		// Copy / shallow clone for primitives, POD structs/enums, refs — MUST copy into a fresh temp
		// so `x.clone().mut_method()` does not mutate the original `x`!
		tmp := fb.newTemp(bty)
		fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: base}, Type: bty})
		return Operand{Kind: OpCopy, Place: tmp}

	case "append":
		// `v.append(&mut other)`: other's elements move (bitwise) onto the end of
		// v and other is left empty, so they are dropped once, by v.
		if bty.Kind == TyVec && len(e.Args) == 1 {
			argT := &Type{Kind: TyRef, Elem: bty, Mut: true}
			other := fb.toPlace(fb.coerce(fb.lowerExpr(e.Args[0], argT), argT))
			otherV := fb.derefPlace(other)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_extend", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, {Kind: OpCopy, Place: otherV}}, Type: UnitTy})
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_clear", Elems: []Operand{{Kind: OpCopy, Place: other}}, Type: UnitTy})
			return fb.unitOp()
		}

	case "extend", "extend_from_slice":
		if bty.Kind == TyString && e.Method == "extend" && len(e.Args) == 1 {
			var iterVal Place
			if _, stgs := peelIterChain(e.Args[0]); hasByRefStage(stgs) {
				// `s.extend(it.by_ref().take(n))`: pull lazily so `it` keeps the rest.
				if col, ok := fb.lowerChainedCollect(e.Args[0], nil, e.Pos); ok {
					iterVal = fb.toPlace(col)
				}
			}
			if iterVal.Type == nil {
				iterVal = fb.toPlace(fb.lowerExpr(e.Args[0], nil))
			}
			for iterVal.Type != nil && iterVal.Type.Kind == TyRef && iterVal.Type.Elem != nil && (iterVal.Type.Elem.Kind == TyArray || iterVal.Type.Elem.Kind == TyVec || iterVal.Type.Elem.Kind == TySlice) {
				iterVal = fb.derefPlace(iterVal)
			}
			if iterVal.Type != nil && iterVal.Type.Kind == TyChar {
				// `s.extend(c.to_uppercase())`: the case-mapping iterator of a
				// char is the char itself in MIR.
				refP := fb.refOfPlace(base, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push", Elems: []Operand{{Kind: OpCopy, Place: refP}, {Kind: OpCopy, Place: iterVal}}, Type: UnitTy})
				return fb.unitOp()
			}
			if iterVal.Type != nil && (iterVal.Type.Kind == TyStr || iterVal.Type.Kind == TyString) {
				s := fb.coerce(Operand{Kind: OpCopy, Place: iterVal}, StrTy)
				refP := fb.refOfPlace(base, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: refP}, s}, Type: UnitTy})
				return fb.unitOp()
			}
			if iterVal.Type != nil && (iterVal.Type.Kind == TyStruct || iterVal.Type.Kind == TyEnum) {
				if nextFn, nextSelf, nextSub := fb.l.lookupTraitMethod(iterVal.Type, "Iterator", "next"); nextFn != nil {
					loopBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
					fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
					fb.cur = loopBB
					itRef := Operand{Kind: OpCopy, Place: fb.refOfPlace(iterVal, true)}
					opt := fb.emitUserCallOps(nextFn, nextSelf, nextSub, &itRef, nil, nil, e.Pos)
					optP := fb.toPlace(opt)
					disc := fb.newTemp(I32Ty)
					fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: optP, Type: I32Ty})
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
					fb.cur = bodyBB
					itemTy := StrTy
					if optP.Type != nil && optP.Type.Kind == TyOption && optP.Type.Elem != nil {
						itemTy = optP.Type.Elem
					}
					itemP := Place{Local: optP.Local, Projs: append(append([]Projection{}, optP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: itemTy}), Type: itemTy}
					refP := fb.refOfPlace(base, true)
					if itemTy.Kind == TyChar {
						fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push", Elems: []Operand{{Kind: OpCopy, Place: refP}, {Kind: OpCopy, Place: itemP}}, Type: UnitTy})
					} else {
						s := fb.coerce(Operand{Kind: OpCopy, Place: itemP}, StrTy)
						fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: refP}, s}, Type: UnitTy})
					}
					fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
					fb.cur = exitBB
					return fb.unitOp()
				}
			}
			if iterVal.Type != nil && (iterVal.Type.Kind == TyVec || iterVal.Type.Kind == TySlice || iterVal.Type.Kind == TyArray) {
				lenP := fb.newTemp(UsizeTy)
				fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: iterVal, Type: UsizeTy})
				idxP := fb.newTemp(UsizeTy)
				fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = condBB
				cmp := fb.newTemp(BoolTy)
				fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
				fb.cur = bodyBB
				elP := Place{Local: iterVal.Local, Projs: append(append([]Projection{}, iterVal.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: iterVal.Type.Elem}), Type: iterVal.Type.Elem}
				refP := fb.refOfPlace(base, true)
				if iterVal.Type.Elem != nil && iterVal.Type.Elem.Kind == TyChar {
					fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push", Elems: []Operand{{Kind: OpCopy, Place: refP}, {Kind: OpCopy, Place: elP}}, Type: UnitTy})
				} else {
					s := fb.coerce(Operand{Kind: OpCopy, Place: elP}, StrTy)
					fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: refP}, s}, Type: UnitTy})
				}
				nxt := fb.newTemp(UsizeTy)
				fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
				fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = exitBB
				return fb.unitOp()
			}
		}
		if bty.Kind == TyHashSet && e.Method == "extend" && len(e.Args) == 1 {
			collected, ok := fb.lowerChainedCollect(e.Args[0], &Type{Kind: TyVec, Elem: bty.Elem}, e.Pos)
			if !ok {
				iterVal := fb.toPlace(fb.lowerExpr(e.Args[0], nil))
				if iterVal.Type != nil && (iterVal.Type.Kind == TyStruct || iterVal.Type.Kind == TyEnum) {
					if col, ok2 := fb.lowerCustomIterCollect(iterVal, nil, &Type{Kind: TyVec, Elem: bty.Elem}, e.Pos); ok2 {
						collected = col
					} else {
						collected = Operand{Kind: OpCopy, Place: iterVal}
					}
				} else {
					collected = Operand{Kind: OpCopy, Place: iterVal}
				}
			}
			coll := fb.toPlace(collected)
			if coll.Type != nil && (coll.Type.Kind == TyVec || coll.Type.Kind == TySlice || coll.Type.Kind == TyArray) {
				lenP := fb.newTemp(UsizeTy)
				fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: coll, Type: UsizeTy})
				idxP := fb.newTemp(UsizeTy)
				fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = condBB
				cmp := fb.newTemp(BoolTy)
				fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
				fb.cur = bodyBB
				elP := Place{Local: coll.Local, Projs: append(append([]Projection{}, coll.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: coll.Type.Elem}), Type: coll.Type.Elem}
				vOp := fb.coerce(Operand{Kind: OpCopy, Place: elP}, bty.Elem)
				refP := fb.refOfPlace(base, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_insert", Elems: []Operand{{Kind: OpCopy, Place: refP}, vOp}, Type: BoolTy})
				nxt := fb.newTemp(UsizeTy)
				fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
				fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = exitBB
				return fb.unitOp()
			}
		}
		if bty.Kind == TyHashMap && e.Method == "extend" && len(e.Args) == 1 {
			pairTy := &Type{Kind: TyTuple, Elems: []*Type{bty.Key, bty.Val}}
			collected, ok := fb.lowerChainedCollect(e.Args[0], &Type{Kind: TyVec, Elem: pairTy}, e.Pos)
			if !ok {
				iterVal := fb.toPlace(fb.lowerExpr(e.Args[0], nil))
				if iterVal.Type != nil && (iterVal.Type.Kind == TyStruct || iterVal.Type.Kind == TyEnum) {
					if col, ok2 := fb.lowerCustomIterCollect(iterVal, nil, &Type{Kind: TyVec, Elem: pairTy}, e.Pos); ok2 {
						collected = col
					} else {
						collected = Operand{Kind: OpCopy, Place: iterVal}
					}
				} else {
					collected = Operand{Kind: OpCopy, Place: iterVal}
				}
			}
			coll := fb.toPlace(collected)
			if coll.Type != nil && (coll.Type.Kind == TyVec || coll.Type.Kind == TySlice || coll.Type.Kind == TyArray) && coll.Type.Elem != nil && coll.Type.Elem.Kind == TyTuple && len(coll.Type.Elem.Elems) == 2 {
				lenP := fb.newTemp(UsizeTy)
				fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: coll, Type: UsizeTy})
				idxP := fb.newTemp(UsizeTy)
				fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = condBB
				cmp := fb.newTemp(BoolTy)
				fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
				fb.cur = bodyBB
				elP := Place{Local: coll.Local, Projs: append(append([]Projection{}, coll.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: coll.Type.Elem}), Type: coll.Type.Elem}
				kF := Place{Local: elP.Local, Projs: append(append([]Projection{}, elP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, Type: coll.Type.Elem.Elems[0]}), Type: coll.Type.Elem.Elems[0]}
				vF := Place{Local: elP.Local, Projs: append(append([]Projection{}, elP.Projs...), Projection{Kind: ProjField, FieldIdx: 1, Type: coll.Type.Elem.Elems[1]}), Type: coll.Type.Elem.Elems[1]}
				refP := fb.refOfPlace(base, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_insert", Elems: []Operand{{Kind: OpCopy, Place: refP}, fb.coerce(Operand{Kind: OpCopy, Place: kF}, bty.Key), fb.coerce(Operand{Kind: OpCopy, Place: vF}, bty.Val)}, Type: &Type{Kind: TyOption, Elem: bty.Val}})
				nxt := fb.newTemp(UsizeTy)
				fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
				fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = exitBB
				return fb.unitOp()
			}
		}
		if bty.Kind == TyVec && len(e.Args) == 1 {
			var collected Operand
			if e.Method == "extend_from_slice" {
				var argWant *Type
				if !isDefaultGenericTy(bty) {
					argWant = &Type{Kind: TySlice, Elem: bty.Elem}
				}
				argOp := fb.lowerExpr(e.Args[0], argWant)
				if len(base.Projs) == 0 && isDefaultGenericTy(bty) && argOp.Type() != nil {
					at := argOp.Type()
					if at.Kind == TyRef && at.Elem != nil {
						at = at.Elem
					}
					if (at.Kind == TySlice || at.Kind == TyVec || at.Kind == TyArray) && at.Elem != nil && at.Elem != I32Ty {
						bty = &Type{Kind: TyVec, Elem: at.Elem}
						base.Type = bty
						fb.refineLocalType(base.Local, bty)
					}
				}
				collected = fb.coerce(argOp, &Type{Kind: TySlice, Elem: bty.Elem})
			} else {
				var ok bool
				// `scratch.extend(enclosing.take())`: an Option value is lowered
				// once; a failed pipeline attempt would evaluate it twice.
				mc, isMC := unwrapParens(e.Args[0]).(*syntax.MethodCallExpr)
				if isMC && mc.Method == "take" && len(mc.Args) == 0 {
					collected = fb.lowerExpr(e.Args[0], nil)
					if t := collected.Type(); t == nil || t.Kind != TyOption {
						collected = fb.coerce(collected, bty)
					}
				} else {
					collected, ok = fb.lowerChainedCollect(e.Args[0], bty, e.Pos)
					if !ok {
						collected = fb.lowerExpr(e.Args[0], bty)
						// `ret.extend(required_opts)` with a user
						// `impl IntoIterator for FlatSet<T>` (clap): its items.
						if t := collected.Type(); t != nil && (t.Kind == TyStruct || t.Kind == TyEnum) {
							if nf, _, _ := fb.l.lookupTraitMethod(t, "Iterator", "next"); nf == nil {
								if vp, ok2 := fb.userIntoIterColl(fb.toPlace(collected)); ok2 {
									collected = Operand{Kind: OpCopy, Place: vp}
								}
							}
						}
					}
				}
			}
			if collected.Type() != nil && collected.Type().Kind == TyOption {
				optP := fb.toPlace(collected)
				disc := fb.newTemp(I32Ty)
				fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: optP, Type: I32Ty})
				someBB, exitBB := fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: exitBB})
				fb.cur = someBB
				valF := Place{Local: optP.Local, Projs: append(append([]Projection{}, optP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: optP.Type.Elem}), Type: optP.Type.Elem}
				vOp := fb.coerce(Operand{Kind: OpCopy, Place: valF}, bty.Elem)
				refP := fb.refOfPlace(base, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refP}, vOp}, Type: UnitTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
				fb.cur = exitBB
				return fb.unitOp()
			}
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_extend", Elems: []Operand{{Kind: OpCopy, Place: refP}, collected}, Type: UnitTy})
			return fb.unitOp()
		}

	case "push", "push_back":
		if bty.Kind == TyVec && len(e.Args) == 1 {
			var elemHint *Type
			if !isDefaultGenericTy(bty) {
				elemHint = bty.Elem
			}
			v := fb.lowerExpr(e.Args[0], elemHint)
			if len(base.Projs) == 0 && isDefaultGenericTy(bty) && v.Type() != nil && v.Type() != I32Ty {
				nt := *bty
				nt.Elem = v.Type()
				bty = &nt
				base.Type = bty
				fb.refineLocalType(base.Local, bty)
			}
			v = fb.coerce(v, bty.Elem)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refP}, v}, Type: UnitTy})
			return fb.unitOp()
		}
		if bty.Kind == TyString && len(e.Args) == 1 {
			arg := fb.lowerExpr(e.Args[0], CharTy)
			refP := fb.refOfPlace(base, true)
			at := arg.Type()
			for at != nil && at.Kind == TyRef && at.Elem != nil {
				at = at.Elem
			}
			if at != nil && (at.Kind == TyStr || at.Kind == TyString) {
				// A path / OS-string argument (both String in MIR):
				// `OsString::push` appends, `PathBuf::push` joins.
				s := fb.coerce(arg, StrTy)
				if fb.l.inferredExprName(fb.def, e.Recv) == "OsString" {
					fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: refP}, s}, Type: UnitTy})
				} else {
					fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "path_push", Elems: []Operand{{Kind: OpCopy, Place: refP}, s}, Type: UnitTy})
				}
				return fb.unitOp()
			}
			c := fb.coerce(arg, CharTy)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_char", Elems: []Operand{{Kind: OpCopy, Place: refP}, c}, Type: UnitTy})
			return fb.unitOp()
		}

	case "push_front":
		if bty.Kind == TyVec && len(e.Args) == 1 {
			var elemHint *Type
			if !isDefaultGenericTy(bty) {
				elemHint = bty.Elem
			}
			v := fb.lowerExpr(e.Args[0], elemHint)
			if len(base.Projs) == 0 && isDefaultGenericTy(bty) && v.Type() != nil && v.Type() != I32Ty {
				nt := *bty
				nt.Elem = v.Type()
				bty = &nt
				base.Type = bty
				fb.refineLocalType(base.Local, bty)
			}
			v = fb.coerce(v, bty.Elem)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_insert", Elems: []Operand{{Kind: OpCopy, Place: refP}, fb.intOp(0, UsizeTy), v}, Type: UnitTy})
			return fb.unitOp()
		}

	case "pop_front":
		if bty.Kind == TyVec && len(e.Args) == 0 {
			ot := &Type{Kind: TyOption, Elem: bty.Elem}
			res := fb.newTemp(ot)
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			has := fb.newTemp(BoolTy)
			fb.emitAssign(has, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: has}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			refP := fb.refOfPlace(base, true)
			el := fb.newTemp(bty.Elem)
			fb.emitAssign(el, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_remove", Elems: []Operand{{Kind: OpCopy, Place: refP}, fb.intOp(0, UsizeTy)}, Type: bty.Elem})
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: el}}, Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "pop_back":
		if bty.Kind == TyVec && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, true)
			ot := &Type{Kind: TyOption, Elem: bty.Elem}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_pop", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "replace_range":
		if bty.Kind == TyString && len(e.Args) == 2 {
			rep := fb.coerce(fb.lowerExpr(e.Args[1], StrTy), StrTy)
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			loOp := fb.intOp(0, UsizeTy)
			hiOp := Operand{Kind: OpCopy, Place: lenP}
			if rng, okR := unwrapParens(e.Args[0]).(*syntax.RangeExpr); okR {
				if rng.Lo != nil {
					loOp = fb.coerce(fb.lowerExpr(rng.Lo, UsizeTy), UsizeTy)
				}
				if rng.Hi != nil {
					hiOp = fb.coerce(fb.lowerExpr(rng.Hi, UsizeTy), UsizeTy)
					if rng.Inclusive {
						inc := fb.newTemp(UsizeTy)
						fb.emitAssign(inc, Rvalue{Kind: RvBinary, Op: "+", Left: hiOp, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
						hiOp = Operand{Kind: OpCopy, Place: inc}
					}
				}
			} else {
				rp := fb.toPlace(fb.lowerExpr(e.Args[0], nil))
				if rp.Type != nil && rp.Type.Kind == TyStruct {
					if st := fb.l.structMap[rp.Type.Name]; st != nil {
						for fi, f := range st.Fields {
							fp := Place{Local: rp.Local, Projs: append(append([]Projection{}, rp.Projs...), Projection{Kind: ProjField, FieldIdx: fi, FieldName: f.Name, Type: f.Type}), Type: f.Type}
							if f.Name == "start" {
								loOp = fb.coerce(Operand{Kind: OpCopy, Place: fp}, UsizeTy)
							} else if f.Name == "end" {
								hiOp = fb.coerce(Operand{Kind: OpCopy, Place: fp}, UsizeTy)
							}
						}
					}
				}
			}
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_replace_range", Elems: []Operand{{Kind: OpCopy, Place: refP}, loOp, hiOp, rep}, Type: UnitTy})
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
		if bty.Kind == TyString && len(e.Args) == 0 {
			ot := &Type{Kind: TyOption, Elem: CharTy}
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_pop", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: ot})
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
		if bty.Kind == TyString && len(e.Args) == 1 {
			idx := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(CharTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_remove", Elems: []Operand{{Kind: OpCopy, Place: refP}, idx}, Type: CharTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyHashMap && len(e.Args) == 1 {
			k := fb.lowerExpr(e.Args[0], &Type{Kind: TyRef, Elem: bty.Key})
			if k.Type() != nil && k.Type().Kind == TyRef && bty.Key.Kind != TyRef {
				k = fb.coerce(k, k.Type().Elem)
			}
			if bty.Key.Kind == TyString && k.Type() != nil && k.Type().Kind == TyStr {
				st := fb.newTemp(StringTy)
				fb.emitAssign(st, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{k}, Type: StringTy})
				k = Operand{Kind: OpCopy, Place: st}
			}
			k = fb.coerce(fb.wrapBorrowedKey(k, bty.Key), bty.Key)
			refP := fb.refOfPlace(base, true)
			ot := &Type{Kind: TyOption, Elem: bty.Val}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_remove", Elems: []Operand{{Kind: OpCopy, Place: refP}, k}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyHashSet && len(e.Args) == 1 {
			v := fb.lowerExpr(e.Args[0], bty.Elem)
			if v.Type() != nil && v.Type().Kind == TyRef && (bty.Elem == nil || bty.Elem.Kind != TyRef) {
				v = fb.coerce(v, v.Type().Elem)
			}
			if bty.Elem.Kind == TyString && v.Type() != nil && v.Type().Kind == TyStr {
				st := fb.newTemp(StringTy)
				fb.emitAssign(st, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{v}, Type: StringTy})
				v = Operand{Kind: OpCopy, Place: st}
			}
			v = fb.coerce(v, bty.Elem)
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_remove", Elems: []Operand{{Kind: OpCopy, Place: refP}, v}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "clear":
		if bty.Kind == TyVec {
			fb.dropVecTail(base, fb.intOp(0, UsizeTy))
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_clear", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: UnitTy})
			return fb.unitOp()
		}
		if bty.Kind == TyString {
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_clear", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: UnitTy})
			return fb.unitOp()
		}
		if (bty.Kind == TyHashMap || bty.Kind == TyHashSet) && len(e.Args) == 0 {
			// Drop every entry (the map's drop glue), then start empty.
			fb.emitDropPlace(base)
			intr := "hashmap_new"
			if bty.Kind == TyHashSet {
				intr = "hashset_new"
			}
			fb.emitAssign(base, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Type: bty})
			return fb.unitOp()
		}

	case "truncate":
		if bty.Kind == TyVec && len(e.Args) == 1 {
			n := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			fb.dropVecTail(base, n)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_truncate", Elems: []Operand{{Kind: OpCopy, Place: refP}, n}, Type: UnitTy})
			return fb.unitOp()
		}
		if bty.Kind == TyString && len(e.Args) == 1 {
			n := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_truncate", Elems: []Operand{{Kind: OpCopy, Place: refP}, n}, Type: UnitTy})
			return fb.unitOp()
		}

	case "resize":
		if bty.Kind == TyVec && len(e.Args) == 2 {
			newLen := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			val := fb.coerce(fb.lowerExpr(e.Args[1], bty.Elem), bty.Elem)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_resize", Elems: []Operand{{Kind: OpCopy, Place: refP}, newLen, val}, Type: UnitTy})
			return fb.unitOp()
		}

	case "capacity":
		if (bty.Kind == TyVec || bty.Kind == TyString) && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(UsizeTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_capacity", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: UsizeTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "reserve", "reserve_exact":
		if bty.Kind == TyVec && len(e.Args) == 1 {
			add := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			refP := fb.refOfPlace(base, true)
			intr := "vec_reserve"
			if e.Method == "reserve_exact" {
				intr = "vec_reserve_exact"
			}
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: refP}, add}, Type: UnitTy})
			return fb.unitOp()
		}
		if bty.Kind == TyString && len(e.Args) == 1 {
			add := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			intr := "string_reserve"
			if e.Method == "reserve_exact" {
				intr = "string_reserve_exact"
			}
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, add}, Type: UnitTy})
			return fb.unitOp()
		}

	case "try_reserve", "try_reserve_exact":
		// Grow and return Ok(()), or Err(TryReserveError { kind:
		// CapacityOverflow }) past isize::MAX bytes, as std's RawVec checks.
		if (bty.Kind == TyVec || bty.Kind == TyString) && len(e.Args) == 1 {
			add := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			addP := fb.newTemp(UsizeTy)
			fb.emitAssign(addP, Rvalue{Kind: RvUse, Left: add, Type: UsizeTy})
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			size := fb.intOp(1, UsizeTy)
			if bty.Kind == TyVec {
				size = fb.userSizeAlign("mem_size_of", bty.Elem)
			}
			ok := fb.newTemp(BoolTy)
			fb.emitAssign(ok, Rvalue{Kind: RvIntrinsic, Intrinsic: "capacity_ok", Elems: []Operand{{Kind: OpCopy, Place: lenP}, {Kind: OpCopy, Place: addP}, size}, Type: BoolTy})
			errTy := fb.l.stdErrorType("TryReserveError")
			rt := &Type{Kind: TyResult, Ok: UnitTy, Err: errTy}
			res := fb.newTemp(rt)
			okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: ok}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
			fb.cur = okBB
			if bty.Kind == TyVec && !bty.Elem.IsZeroSized() {
				intr := "vec_reserve"
				if e.Method == "try_reserve_exact" {
					intr = "vec_reserve_exact"
				}
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, {Kind: OpCopy, Place: addP}}, Type: UnitTy})
			}
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = errBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{fb.stdErrorValue("TryReserveError", "CapacityOverflow")}, Type: rt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "shrink_to_fit":
		if bty.Kind == TyString && len(e.Args) == 0 {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_shrink_to_fit", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}}, Type: UnitTy})
			return fb.unitOp()
		}
		if bty.Kind == TyVec && len(e.Args) == 0 {
			return fb.unitOp()
		}

	case "set_len":
		if bty.Kind == TyVec && len(e.Args) == 1 {
			n := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_set_len", Elems: []Operand{{Kind: OpCopy, Place: refP}, n}, Type: UnitTy})
			return fb.unitOp()
		}

	case "get":
		if bty.Kind == TyCell && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(bty.Elem)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_get", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: bty.Elem})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyUnsafeCell && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, false)
			pt := &Type{Kind: TyPtr, Elem: bty.Elem, Mut: true}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_borrow_mut", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyHashMap && len(e.Args) == 1 {
			k := fb.lowerExpr(e.Args[0], keyHint(bty.Key))
			if k.Type() != nil && k.Type().Kind == TyRef && bty.Key.Kind != TyRef {
				k = fb.coerce(k, k.Type().Elem)
			}
			if bty.Key.Kind == TyString && k.Type() != nil && k.Type().Kind == TyStr {
				st := fb.newTemp(StringTy)
				fb.emitAssign(st, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{k}, Type: StringTy})
				k = Operand{Kind: OpCopy, Place: st}
			}
			k = fb.coerce(fb.wrapBorrowedKey(k, bty.Key), bty.Key)
			refP := fb.refOfPlace(base, false)
			ot := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: bty.Val}}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_get", Elems: []Operand{{Kind: OpCopy, Place: refP}, k}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			if rng, isRng := unwrapParens(e.Args[0]).(*syntax.RangeExpr); isRng {
				sOp := Operand{Kind: OpCopy, Place: base}
				if bty.Kind == TyString {
					sOp = fb.coerce(sOp, StrTy)
				}
				var loOp, hiOp Operand
				hasHi := false
				if rng.Lo != nil {
					loOp = fb.coerce(fb.lowerExpr(rng.Lo, UsizeTy), UsizeTy)
				} else {
					loOp = fb.intOp(0, UsizeTy)
				}
				if rng.Hi != nil {
					hiOp = fb.coerce(fb.lowerExpr(rng.Hi, UsizeTy), UsizeTy)
					hasHi = true
				}
				ot := &Type{Kind: TyOption, Elem: StrTy}
				tmp := fb.newTemp(ot)
				intr := "str_get_range"
				if rng.Inclusive {
					intr = "str_get_range_inclusive"
				}
				elems := []Operand{sOp, loOp}
				if hasHi {
					elems = append(elems, hiOp)
				}
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: elems, Type: ot})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			// `s.get(span.clone())`: a std Range value, not a literal.
			if lo, hi, incl, ok := fb.rangeValueBounds(e.Args[0]); ok {
				sOp := Operand{Kind: OpCopy, Place: base}
				if bty.Kind == TyString {
					sOp = fb.coerce(sOp, StrTy)
				}
				ot := &Type{Kind: TyOption, Elem: StrTy}
				tmp := fb.newTemp(ot)
				intr := "str_get_range"
				if incl {
					intr = "str_get_range_inclusive"
				}
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{sOp, lo, hi}, Type: ot})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}
		if (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray) && len(e.Args) == 1 {
			if rng, isRng := unwrapParens(e.Args[0]).(*syntax.RangeExpr); isRng {
				slTy := &Type{Kind: TySlice, Elem: bty.Elem}
				slOp := fb.placeAsSlice(base, false)
				var loOp, hiOp Operand
				hasHi := false
				if rng.Lo != nil {
					loOp = fb.coerce(fb.lowerExpr(rng.Lo, UsizeTy), UsizeTy)
				} else {
					loOp = fb.intOp(0, UsizeTy)
				}
				if rng.Hi != nil {
					hiOp = fb.coerce(fb.lowerExpr(rng.Hi, UsizeTy), UsizeTy)
					hasHi = true
				}
				ot := &Type{Kind: TyOption, Elem: slTy}
				tmp := fb.newTemp(ot)
				intr := "slice_get_range"
				if rng.Inclusive {
					intr = "slice_get_range_inclusive"
				}
				elems := []Operand{slOp, loOp}
				if hasHi {
					elems = append(elems, hiOp)
				}
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: elems, Type: ot})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			arg := fb.lowerExpr(e.Args[0], UsizeTy)
			if at := arg.Type(); at != nil && at.Kind == TyStruct && strings.HasPrefix(at.Name, "gr_ty_std__Range") {
				// `slice.get(r)` with a range value: the same range lookup.
				if sd := fb.l.structMap[at.Name]; sd != nil {
					rp := fb.toPlace(arg)
					var loOp, hiOp Operand
					hasLo, hasHi := false, false
					for i, f := range sd.Fields {
						fp := Operand{Kind: OpCopy, Place: Place{Local: rp.Local, Projs: append(append([]Projection{}, rp.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: f.Name, Type: f.Type}), Type: f.Type}}
						switch f.Name {
						case "start":
							loOp, hasLo = fb.coerce(fp, UsizeTy), true
						case "end":
							hiOp, hasHi = fb.coerce(fp, UsizeTy), true
						}
					}
					if !hasLo {
						loOp = fb.intOp(0, UsizeTy)
					}
					slTy := &Type{Kind: TySlice, Elem: bty.Elem}
					ot := &Type{Kind: TyOption, Elem: slTy}
					tmp := fb.newTemp(ot)
					intr := "slice_get_range"
					if strings.Contains(at.Name, "RangeInclusive") || strings.Contains(at.Name, "RangeToInclusive") {
						intr = "slice_get_range_inclusive"
					}
					elems := []Operand{fb.placeAsSlice(base, false), loOp}
					if hasHi {
						elems = append(elems, hiOp)
					}
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: elems, Type: ot})
					return Operand{Kind: OpCopy, Place: tmp}
				}
			}
			idx := fb.coerce(arg, UsizeTy)
			refP := fb.refOfPlace(base, false)
			ot := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: bty.Elem}}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_get", Elems: []Operand{{Kind: OpCopy, Place: refP}, idx}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "get_mut":
		if (bty.Kind == TyUnsafeCell || bty.Kind == TyRefCell || bty.Kind == TyCell || bty.Kind == TyAtomic) && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, true)
			rt := &Type{Kind: TyRef, Elem: bty.Elem, Mut: true}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_borrow_mut", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TyMutex || bty.Kind == TyRwLock) && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, true)
			vt := &Type{Kind: TyRef, Elem: bty.Elem, Mut: true}
			vp := fb.newTemp(vt)
			fb.emitAssign(vp, Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_val_ptr", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: vt})
			rt := &Type{Kind: TyResult, Ok: vt, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: vp}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyHashMap && len(e.Args) == 1 {
			k := fb.lowerExpr(e.Args[0], keyHint(bty.Key))
			if k.Type() != nil && k.Type().Kind == TyRef && bty.Key.Kind != TyRef {
				k = fb.coerce(k, k.Type().Elem)
			}
			if bty.Key.Kind == TyString && k.Type() != nil && k.Type().Kind == TyStr {
				st := fb.newTemp(StringTy)
				fb.emitAssign(st, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{k}, Type: StringTy})
				k = Operand{Kind: OpCopy, Place: st}
			}
			k = fb.coerce(fb.wrapBorrowedKey(k, bty.Key), bty.Key)
			refP := fb.refOfPlace(base, true)
			ot := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: bty.Val, Mut: true}}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_get", Elems: []Operand{{Kind: OpCopy, Place: refP}, k}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			if rng, isRng := unwrapParens(e.Args[0]).(*syntax.RangeExpr); isRng {
				sOp := Operand{Kind: OpCopy, Place: base}
				if bty.Kind == TyString {
					sOp = fb.coerce(sOp, StrTy)
				}
				var loOp, hiOp Operand
				hasHi := false
				if rng.Lo != nil {
					loOp = fb.coerce(fb.lowerExpr(rng.Lo, UsizeTy), UsizeTy)
				} else {
					loOp = fb.intOp(0, UsizeTy)
				}
				if rng.Hi != nil {
					hiOp = fb.coerce(fb.lowerExpr(rng.Hi, UsizeTy), UsizeTy)
					hasHi = true
				}
				ot := &Type{Kind: TyOption, Elem: StrTy}
				tmp := fb.newTemp(ot)
				intr := "str_get_range"
				if rng.Inclusive {
					intr = "str_get_range_inclusive"
				}
				elems := []Operand{sOp, loOp}
				if hasHi {
					elems = append(elems, hiOp)
				}
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: elems, Type: ot})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}
		if (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray) && len(e.Args) == 1 {
			if rng, isRng := unwrapParens(e.Args[0]).(*syntax.RangeExpr); isRng {
				slTy := &Type{Kind: TySlice, Elem: bty.Elem, Mut: true}
				slOp := fb.placeAsSlice(base, true)
				var loOp, hiOp Operand
				hasHi := false
				if rng.Lo != nil {
					loOp = fb.coerce(fb.lowerExpr(rng.Lo, UsizeTy), UsizeTy)
				} else {
					loOp = fb.intOp(0, UsizeTy)
				}
				if rng.Hi != nil {
					hiOp = fb.coerce(fb.lowerExpr(rng.Hi, UsizeTy), UsizeTy)
					hasHi = true
				}
				ot := &Type{Kind: TyOption, Elem: slTy}
				tmp := fb.newTemp(ot)
				intr := "slice_get_range"
				if rng.Inclusive {
					intr = "slice_get_range_inclusive"
				}
				elems := []Operand{slOp, loOp}
				if hasHi {
					elems = append(elems, hiOp)
				}
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: elems, Type: ot})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			idx := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			refP := fb.refOfPlace(base, true)
			ot := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: bty.Elem, Mut: true}}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_get", Elems: []Operand{{Kind: OpCopy, Place: refP}, idx}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "as_slice_of_cells":
		if bty.Kind == TyCell && bty.Elem != nil && bty.Elem.Kind == TySlice && len(e.Args) == 0 {
			st := &Type{Kind: TySlice, Elem: &Type{Kind: TyCell, Elem: bty.Elem.Elem}}
			tmp := fb.newTemp(st)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_as_slice_of_cells", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: st})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "as_slice", "as_mut_slice", "iter", "iter_mut":
		isMut := e.Method == "as_mut_slice" || e.Method == "iter_mut"
		if bty.Kind == TyVec {
			st := &Type{Kind: TySlice, Elem: bty.Elem, Mut: isMut}
			refP := fb.refOfPlace(base, isMut)
			tmp := fb.newTemp(st)
			intr := "vec_as_slice"
			if isMut {
				intr = "vec_as_mut_slice"
			}
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: st})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyArray {
			st := &Type{Kind: TySlice, Elem: bty.Elem, Mut: isMut}
			refP := fb.refOfPlace(base, isMut)
			return fb.coerce(Operand{Kind: OpCopy, Place: refP}, st)
		}
		if bty.Kind == TySlice {
			// Copy the slice fat pointer into a fresh temp so iterator methods
			// like `slice.iter().any(...)` or `.next()` never mutate `slice` in place!
			st := &Type{Kind: TySlice, Elem: bty.Elem, Mut: isMut || bty.Mut}
			tmp := fb.newTemp(st)
			fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: base}, Type: st})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyHashMap && (e.Method == "iter" || e.Method == "iter_mut") && len(e.Args) == 0 {
			valRef := &Type{Kind: TyRef, Elem: bty.Val, Mut: isMut}
			pairTy := &Type{Kind: TyTuple, Elems: []*Type{{Kind: TyRef, Elem: bty.Key}, valRef}}
			vt := &Type{Kind: TyVec, Elem: pairTy}
			refP := fb.refOfPlace(base, isMut)
			tmp := fb.newTemp(vt)
			intr := "hashmap_iter"
			if isMut {
				intr = "hashmap_iter_mut"
			}
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyOption && (e.Method == "iter" || e.Method == "iter_mut") && len(e.Args) == 0 {
			elemRef := &Type{Kind: TyRef, Elem: bty.Elem, Mut: isMut}
			vt := &Type{Kind: TyVec, Elem: elemRef}
			outVec := fb.newTemp(vt)
			fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			someBB, joinBB := fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: joinBB})
			fb.cur = someBB
			valF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: bty.Elem}), Type: bty.Elem}
			refV := fb.refOfPlace(valF, isMut)
			refOut := fb.refOfPlace(outVec, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, {Kind: OpCopy, Place: refV}}, Type: UnitTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: outVec}
		}
		if bty.Kind == TyHashSet && e.Method == "iter" && len(e.Args) == 0 {
			vt := &Type{Kind: TyVec, Elem: &Type{Kind: TyRef, Elem: bty.Elem}}
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_iter", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "into_iter":
		// `(&c).into_iter()` / `slice.into_iter()` iterate by reference like
		// `iter()` / `iter_mut()`; an array by value yields its elements.
		if len(e.Args) == 0 && recvPlace.Type != nil && recvPlace.Type.Kind == TyRef && recvPlace.Type.Mut && bty.Kind == TySlice && !bty.Mut && TypeEq(recvPlace.Type.Elem, bty) {
			// `(&mut it).into_iter()` with `it: slice::Iter`: `impl IntoIterator
			// for &mut I` hands back the borrow, so `next` advances `it`.
			return Operand{Kind: OpCopy, Place: recvPlace}
		}
		if len(e.Args) == 0 && bty.Kind == TyDynTrait {
			// `impl<I: Iterator> IntoIterator for I`: an `impl IntoIterator`
			// parameter given an iterator (clap's will_subcommands_wrap).
			if def := fb.l.dynMap[bty.Name]; def != nil && def.Trait == "Iterator" {
				op := Operand{Kind: OpCopy, Place: base}
				fb.markMoved(op)
				return op
			}
		}
		if len(e.Args) == 0 && (bty.Kind == TySlice || bty.Kind == TyArray || bty.Kind == TyVec) {
			refRecv := recvPlace.Type != nil && recvPlace.Type.Kind == TyRef
			if bty.Kind == TySlice || refRecv {
				m := "iter"
				if (refRecv && recvPlace.Type.Mut) || (bty.Kind == TySlice && bty.Mut) {
					m = "iter_mut"
				}
				return fb.lowerStdMethod(recvPlace, &syntax.MethodCallExpr{ExprBase: e.ExprBase, Recv: e.Recv, Method: m}, want)
			}
			if bty.Kind == TyArray {
				return fb.sliceToVec(Operand{Kind: OpCopy, Place: base}, base)
			}
		}
		if (bty.Kind == TyStruct || bty.Kind == TyEnum) && len(e.Args) == 0 {
			if fb.l.rangeMapFns[bty.Name] != nil || strings.HasPrefix(bty.Name, "gr_ty_std__Range") {
				return Operand{Kind: OpCopy, Place: base}
			}
			if fn, _, _ := fb.l.lookupTraitMethod(bty, "Iterator", "next"); fn != nil {
				return Operand{Kind: OpCopy, Place: base}
			}
		}
		if bty.Kind == TyHashSet && len(e.Args) == 0 {
			vt := &Type{Kind: TyVec, Elem: bty.Elem}
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_into_iter", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyHashMap && len(e.Args) == 0 {
			pairTy := &Type{Kind: TyTuple, Elems: []*Type{bty.Key, bty.Val}}
			vt := &Type{Kind: TyVec, Elem: pairTy}
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_into_iter", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyVec && len(e.Args) == 0 {
			return Operand{Kind: OpCopy, Place: base}
		}
		if bty.Kind == TyOption && len(e.Args) == 0 {
			vt := &Type{Kind: TyVec, Elem: bty.Elem}
			out := fb.newTemp(vt)
			fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			someBB, doneBB := fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: doneBB})
			fb.cur = someBB
			valF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: bty.Elem}), Type: bty.Elem}
			refOut := fb.refOfPlace(out, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, {Kind: OpCopy, Place: valF}}, Type: UnitTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
			fb.cur = doneBB
			return Operand{Kind: OpCopy, Place: out}
		}

	case "keys":
		if bty.Kind == TyHashMap && len(e.Args) == 0 {
			vt := &Type{Kind: TyVec, Elem: &Type{Kind: TyRef, Elem: bty.Key}}
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_keys", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "values", "values_mut", "into_values":
		if bty.Kind == TyHashMap && len(e.Args) == 0 {
			isMut := e.Method == "values_mut"
			elemTy := &Type{Kind: TyRef, Elem: bty.Val, Mut: isMut}
			if e.Method == "into_values" {
				elemTy = bty.Val
			}
			vt := &Type{Kind: TyVec, Elem: elemTy}
			refP := fb.refOfPlace(base, isMut)
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "any", "all":
		if (bty.Kind == TyDynTrait) && len(e.Args) == 1 {
			if def := fb.l.dynMap[bty.Name]; def != nil {
				for _, m := range def.Methods {
					if m.Name == "next" && m.Ret != nil && m.Ret.Kind == TyOption {
						isAny := e.Method == "any"
						res := fb.newTemp(BoolTy)
						fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(!isAny), Type: BoolTy})
						loopBB, afterCallBB, bodyBB, hitBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
						fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
						fb.cur = loopBB
						dynVal := Operand{Kind: OpCopy, Place: base}
						optP := fb.newTemp(m.Ret)
						fb.terminate(Terminator{Kind: TermCall, DynRecv: &dynVal, DynMethod: "next", Dest: &optP, Next: afterCallBB})
						fb.cur = afterCallBB
						disc := fb.newTemp(I32Ty)
						fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: optP, Type: I32Ty})
						fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
						fb.cur = bodyBB
						valP := Place{Local: optP.Local, Projs: []Projection{{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: m.Ret.Elem}}, Type: m.Ret.Elem}
						pred := fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: valP}, BoolTy, e.Pos)
						if isAny {
							fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: hitBB}}, Otherwise: loopBB})
						} else {
							fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: loopBB}}, Otherwise: hitBB})
						}
						fb.cur = hitBB
						fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(isAny), Type: BoolTy})
						fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
						fb.cur = exitBB
						return Operand{Kind: OpCopy, Place: res}
					}
				}
			}
		}
		if (bty.Kind == TyStruct || bty.Kind == TyEnum) && len(e.Args) == 1 {
			if nextFn, nextSelf, nextSub := fb.l.lookupTraitMethod(bty, "Iterator", "next"); nextFn != nil {
				isAny := e.Method == "any"
				res := fb.newTemp(BoolTy)
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(!isAny), Type: BoolTy})
				loopBB, bodyBB, hitBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
				fb.cur = loopBB
				itRef := Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}
				opt := fb.emitUserCallOps(nextFn, nextSelf, nextSub, &itRef, nil, nil, e.Pos)
				optP := fb.toPlace(opt)
				disc := fb.newTemp(I32Ty)
				fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: optP, Type: I32Ty})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
				fb.cur = bodyBB
				elemTy := UnitTy
				if optP.Type != nil && optP.Type.Kind == TyOption && optP.Type.Elem != nil {
					elemTy = optP.Type.Elem
				}
				valP := Place{Local: optP.Local, Projs: []Projection{{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: elemTy}}, Type: elemTy}
				pred := fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: valP}, BoolTy, e.Pos)
				if isAny {
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: hitBB}}, Otherwise: loopBB})
				} else {
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: loopBB}}, Otherwise: hitBB})
				}
				fb.cur = hitBB
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(isAny), Type: BoolTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
				fb.cur = exitBB
				return Operand{Kind: OpCopy, Place: res}
			}
		}
		if (bty.Kind == TySlice || bty.Kind == TyVec) && len(e.Args) == 1 {
			isAny := e.Method == "any"
			res := fb.newTemp(BoolTy)
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(!isAny), Type: BoolTy})
			elemTy := bty.Elem
			intr := "vec_iter_next"
			if bty.Kind == TySlice {
				elemTy = &Type{Kind: TyRef, Elem: bty.Elem, Mut: bty.Mut}
				intr = "slice_iter_next"
			}
			optTy := &Type{Kind: TyOption, Elem: elemTy}
			loopBB := fb.newBlock()
			bodyBB := fb.newBlock()
			hitBB := fb.newBlock()
			exitBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
			fb.cur = loopBB
			refP := fb.refOfPlace(base, true)
			opt := fb.newTemp(optTy)
			fb.emitAssign(opt, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: optTy})
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: opt, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			valP := Place{Local: opt.Local, Projs: []Projection{{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: elemTy}}, Type: elemTy}
			pred := fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: valP}, BoolTy, e.Pos)
			if isAny {
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: hitBB}}, Otherwise: loopBB})
			} else {
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: loopBB}}, Otherwise: hitBB})
			}
			fb.cur = hitBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(isAny), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "find_map":
		if len(e.Args) == 1 && bty.Kind == TyDynTrait {
			// `impl Iterator` (clap's `get_all_long_flag_aliases().find_map(..)`):
			// pulled lazily through the vtable, stopping at the first Some.
			if op, ok := fb.lowerCustomIterTerminal(base, nil, "find_map", e.Args[0], nil, want, e.Pos); ok {
				return op
			}
		}
		if len(e.Args) == 1 && (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray || bty.Kind == TyStruct || bty.Kind == TyEnum) {
			var coll Place
			yieldRef, yieldMut := false, false
			persist := fb.isIterPlaceRecv(e.Recv, base)
			if bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray {
				coll = base
				if bty.Kind == TySlice {
					yieldRef, yieldMut = true, bty.Mut
				} else if !persist {
					fb.markMoved(Operand{Kind: OpCopy, Place: base})
				}
			} else if col, ok2 := fb.lowerCustomIterCollect(base, nil, nil, e.Pos); ok2 {
				coll = fb.toPlace(col)
				fb.markMoved(Operand{Kind: OpCopy, Place: coll})
			} else {
				break
			}
			elemTy := fb.iterElemType(coll)
			outOpt := want
			if outOpt == nil || outOpt.Kind != TyOption {
				outOpt = &Type{Kind: TyOption, Elem: I32Ty}
			}
			res := fb.newTemp(outOpt)
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: coll, Type: UsizeTy})
			idxP := fb.newTemp(UsizeTy)
			persist = persist && (coll.Type.Kind == TyVec || coll.Type.Kind == TySlice) && coll.Local == base.Local
			var consumed Place
			if persist {
				consumed = fb.newTemp(UsizeTy)
			}
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, hitBB, stepBB, noneBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: noneBB})
			fb.cur = bodyBB
			elP := Place{Local: coll.Local, Projs: append(append([]Projection{}, coll.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: elemTy}), Type: elemTy}
			var itemOp Operand
			if yieldRef {
				itemOp = Operand{Kind: OpCopy, Place: fb.refOfPlace(elP, yieldMut)}
			} else {
				itemOp = Operand{Kind: OpCopy, Place: elP}
			}
			mapped := fb.applyMapper(e.Args[0], itemOp, want, e.Pos)
			if mapped.Type() != nil && mapped.Type().Kind == TyOption {
				outOpt = mapped.Type()
				res.Type = outOpt
				fb.fn.Locals[res.Local].Type = outOpt
			}
			mp := fb.toPlace(mapped)
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: mp, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: hitBB}}, Otherwise: stepBB})
			fb.cur = hitBB
			fb.markMoved(mapped)
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(mapped, outOpt), Type: outOpt})
			if persist {
				fb.emitAssign(consumed, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			}
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = stepBB
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: outOpt})
			if persist {
				fb.emitAssign(consumed, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: lenP}, Type: UsizeTy})
			}
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = exitBB
			if persist {
				fb.skipIterFront(coll, Operand{Kind: OpCopy, Place: consumed})
			}
			return Operand{Kind: OpCopy, Place: res}
		}

	case "nth":
		if (bty.Kind == TyVec || bty.Kind == TySlice) && len(e.Args) == 1 {
			nOp := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			elemT := bty.Elem
			intr := "vec_iter_next"
			if bty.Kind == TySlice {
				elemT = &Type{Kind: TyRef, Elem: bty.Elem, Mut: bty.Mut}
				intr = "slice_iter_next"
			}
			optT := &Type{Kind: TyOption, Elem: elemT}
			rem := fb.newTemp(UsizeTy)
			fb.emitAssign(rem, Rvalue{Kind: RvUse, Left: nOp, Type: UsizeTy})
			res := fb.newTemp(optT)
			loopBB := fb.newBlock()
			stepBB := fb.newBlock()
			decBB := fb.newBlock()
			exitBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
			fb.cur = loopBB
			refP := fb.refOfPlace(base, true)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: optT})
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: res, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: stepBB}}, Otherwise: exitBB})
			fb.cur = stepBB
			isZero := fb.newTemp(BoolTy)
			fb.emitAssign(isZero, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: isZero}, Targets: []SwitchTarget{{Value: 1, Target: exitBB}}, Otherwise: decBB})
			fb.cur = decBB
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(rem, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: res}
		}
		if (bty.Kind == TyStruct || bty.Kind == TyEnum) && len(e.Args) == 1 {
			if iterP, nextFn, nextSelf, nextSub, ok2 := fb.resolveCustomIter(base, e.Pos); ok2 {
				nOp := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
				rem := fb.newTemp(UsizeTy)
				fb.emitAssign(rem, Rvalue{Kind: RvUse, Left: nOp, Type: UsizeTy})
				loopBB := fb.newBlock()
				stepBB := fb.newBlock()
				decBB := fb.newBlock()
				exitBB := fb.newBlock()
				fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
				fb.cur = loopBB
				selfRef := Operand{Kind: OpCopy, Place: fb.refOfPlace(iterP, true)}
				optOp := fb.emitUserCallOps(nextFn, nextSelf, nextSub, &selfRef, nil, nil, e.Pos)
				optP := fb.toPlace(optOp)
				res := fb.newTemp(optP.Type)
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: optP}, Type: optP.Type})
				disc := fb.newTemp(I32Ty)
				fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: res, Type: I32Ty})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: stepBB}}, Otherwise: exitBB})
				fb.cur = stepBB
				isZero := fb.newTemp(BoolTy)
				fb.emitAssign(isZero, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: isZero}, Targets: []SwitchTarget{{Value: 1, Target: exitBB}}, Otherwise: decBB})
				fb.cur = decBB
				nxt := fb.newTemp(UsizeTy)
				fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
				fb.emitAssign(rem, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
				fb.cur = exitBB
				return Operand{Kind: OpCopy, Place: res}
			}
		}

	case "by_ref":
		if len(e.Args) == 0 {
			return Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}
		}

	case "fuse":
		// MIR materializes std iterators as slices / Vecs, which already
		// stay exhausted once `next` returns None.
		if len(e.Args) == 0 && (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyStruct && strings.HasPrefix(bty.Name, "gr_ty_std__Range")) {
			op := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyVec {
				fb.markMoved(op)
			}
			return op
		}

	case "next", "next_back":
		if e.Method == "next" && bty.Kind == TyStruct && len(e.Args) == 0 {
			if info := fb.l.rangeMapFns[bty.Name]; info != nil {
				refP := fb.refOfPlace(base, true)
				optTy := &Type{Kind: TyOption, Elem: info.retTy}
				tmp := fb.newTemp(optTy)
				nextBB := fb.newBlock()
				fb.terminate(Terminator{Kind: TermCall, Callee: info.nextFn, Args: []Operand{{Kind: OpCopy, Place: refP}}, Dest: &tmp, Next: nextBB})
				fb.cur = nextBB
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}
		if bty.Kind == TyStruct && len(e.Args) == 0 {
			if op, ok := fb.lowerRangeNext(base, bty, e.Method == "next_back"); ok {
				return op
			}
		}
		if bty.Kind == TySlice && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, true)
			ot := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: bty.Elem, Mut: bty.Mut}}
			tmp := fb.newTemp(ot)
			intr := "slice_iter_next"
			if e.Method == "next_back" {
				intr = "slice_iter_next_back"
			}
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyVec && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, true)
			ot := &Type{Kind: TyOption, Elem: bty.Elem}
			tmp := fb.newTemp(ot)
			intr := "vec_iter_next"
			if e.Method == "next_back" {
				intr = "vec_iter_next_back"
			}
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "copied", "cloned":
		if bty.Kind == TyOption && len(e.Args) == 0 && bty.Elem != nil && bty.Elem.Kind == TyRef {
			elemT := bty.Elem.Elem
			outOpt := &Type{Kind: TyOption, Elem: elemT}
			res := fb.newTemp(outOpt)
			someBB := fb.newBlock()
			noneBB := fb.newBlock()
			joinBB := fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			valF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: bty.Elem}), Type: bty.Elem}
			derefV := fb.coerce(Operand{Kind: OpCopy, Place: valF}, elemT)
			if e.Method == "cloned" {
				// `opt.cloned()` of a derived-Clone struct holding an `Arc<dyn ..>`
				// (aho-corasick's Prefilter) bumps the count like `T::clone`.
				derefV = fb.cloneOfPlace(fb.derefPlace(valF))
			}
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{derefV}, Type: outOpt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: outOpt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}
		if len(e.Args) == 0 && (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray || bty.Kind == TyStruct || bty.Kind == TyEnum) {
			var coll Place
			yieldRef := false
			if bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray {
				coll = base
				yieldRef = bty.Kind == TySlice
			} else if col, ok2 := fb.lowerCustomIterCollect(base, nil, nil, e.Pos); ok2 {
				coll = fb.toPlace(col)
			} else {
				break
			}
			elemTy := fb.iterElemType(coll)
			outElem := elemTy
			if !yieldRef && elemTy != nil && elemTy.Kind == TyRef && elemTy.Elem != nil {
				outElem = elemTy.Elem
			}
			vt := &Type{Kind: TyVec, Elem: outElem}
			outVec := fb.newTemp(vt)
			fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: coll, Type: UsizeTy})
			idxP := fb.newTemp(UsizeTy)
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			elP := Place{Local: coll.Local, Projs: append(append([]Projection{}, coll.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: elemTy}), Type: elemTy}
			var valOp Operand
			if !yieldRef && elemTy != nil && elemTy.Kind == TyRef {
				elP = fb.derefPlace(elP)
			}
			if e.Method == "cloned" {
				valOp = fb.cloneOfPlace(elP)
			} else {
				valOp = Operand{Kind: OpCopy, Place: elP}
			}
			refOut := fb.refOfPlace(outVec, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, valOp}, Type: UnitTy})
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: outVec}
		}

	case "into_bytes", "into_encoded_bytes":
		if op, ok := fb.utf8ErrorMethod(base, bty, e.Method); ok && len(e.Args) == 0 {
			return op
		}
		if bty.Kind == TyString && len(e.Args) == 0 {
			vt := &Type{Kind: TyVec, Elem: U8Ty}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_into_bytes", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "as_bytes", "to_bytes", "as_encoded_bytes":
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

	case "as_mut_str":
		// MIR's `&mut str` is the str view over the String's own buffer.
		if bty.Kind == TyString && len(e.Args) == 0 {
			tmp := fb.newTemp(StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_as_str", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: StrTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "as_str":
		if bty.Kind == TyString {
			tmp := fb.newTemp(StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_as_str", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: StrTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		// `chars.as_str()` / `char_indices.as_str()` (clap_lex): MIR holds the
		// iterator as the Vec of its remaining items; the backend slices the
		// source str it came from.
		if bty.Kind == TyVec && bty.Elem != nil && (bty.Elem.Kind == TyChar || bty.Elem.Kind == TyTuple && len(bty.Elem.Elems) == 2 && bty.Elem.Elems[0].Kind == TyUsize && bty.Elem.Elems[1].Kind == TyChar) && len(e.Args) == 0 {
			tmp := fb.newTemp(StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "chars_as_str", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: StrTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "trim", "trim_start", "trim_end", "trim_left", "trim_right":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 0 {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			intr := map[string]string{"trim": "str_trim", "trim_start": "str_trim_start", "trim_left": "str_trim_start", "trim_end": "str_trim_end", "trim_right": "str_trim_end"}[e.Method]
			tmp := fb.newTemp(StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{s}, Type: StrTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "into_owned":
		// `os.to_string_lossy().into_owned()`: MIR's to_string_lossy hands
		// back the (valid UTF-8) str itself rather than a Cow.
		if bty.Kind == TyStr && len(e.Args) == 0 {
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "to_string", "to_owned", "to_os_string", "to_path_buf":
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
		if e.Method == "to_owned" && len(e.Args) == 0 && (bty.Kind == TySlice || bty.Kind == TyArray || bty.Kind == TyVec) {
			return fb.lowerMethodCall(&syntax.MethodCallExpr{
				ExprBase: syntax.ExprBase{Pos: e.Pos},
				Recv:     e.Recv,
				Method:   "to_vec",
			}, want)
		}
		// `impl<T: Clone> ToOwned for T`: anything else's to_owned is its clone
		// (clap's `Cow<StyledStr>::into_owned`).
		if e.Method == "to_owned" && len(e.Args) == 0 && (bty.Kind == TyStruct || bty.Kind == TyEnum || bty.Kind == TyTuple || bty.IsNumeric() || bty.Kind == TyBool || bty.Kind == TyChar) {
			return fb.lowerMethodCall(&syntax.MethodCallExpr{
				ExprBase: syntax.ExprBase{Pos: e.Pos},
				Recv:     e.Recv,
				Method:   "clone",
			}, want)
		}
		if e.Method == "to_string" && len(e.Args) == 0 {
			if fn, st, sub := fb.l.lookupFmtImpl(bty, "Display"); fn != nil {
				_, _ = fb.l.enqueueFn(fn, st, sub)
			}
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{
				Kind:      RvIntrinsic,
				Intrinsic: "format_args",
				Elems:     []Operand{{Kind: OpCopy, Place: base}},
				FmtPieces: []syntax.FmtPiece{{IsArg: true, Arg: 0, Spec: syntax.FmtSpec{WidthArg: -1, Prec: -1, PrecArg: -1}}},
				Type:      StringTy,
			})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "parse":
		if bty.Kind == TyStr || bty.Kind == TyString {
			target := I32Ty
			if e.Turbo != nil && len(e.Turbo.Args) > 0 && e.Turbo.Args[0].Type != nil {
				target = fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			} else if want != nil && want.Kind == TyResult {
				target = want.Ok
			} else if want != nil && want.Kind != TyUnit {
				target = want
			}
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			if target != nil && (target.Kind == TyStruct || target.Kind == TyEnum) {
				if fn, st, sub := fb.l.lookupTraitMethod(target, "FromStr", "from_str"); fn != nil {
					return fb.emitUserCallOps(fn, st, sub, nil, []Operand{s}, want, e.Pos)
				}
			}
			rt := fb.l.parseResultType(target)
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_parse", Elems: []Operand{s}, TyArgs: []*Type{target}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "unwrap", "expect", "unwrap_unchecked":
		var msg Operand
		if e.Method == "expect" && len(e.Args) == 1 {
			msg = fb.coerce(fb.lowerExpr(e.Args[0], StrTy), StrTy)
		} else {
			msg = fb.strOp("called unwrap() on None/Err in " + fb.fn.Name)
		}
		if bty.Kind == TyOption {
			tmp := fb.newTemp(bty.Elem)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_unwrap", Elems: []Operand{{Kind: OpCopy, Place: base}, msg}, Type: bty.Elem})
			if isGuardTy(bty.Elem) || fb.l.needsDrop(bty.Elem) {
				// The guard moved out: the Option no longer holds the lock.
				fb.markMoved(Operand{Kind: OpCopy, Place: base})
			}
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyResult {
			tmp := fb.newTemp(bty.Ok)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_unwrap", Elems: []Operand{{Kind: OpCopy, Place: base}, msg}, Type: bty.Ok})
			if isGuardTy(bty.Ok) || fb.l.needsDrop(bty.Ok) {
				fb.markMoved(Operand{Kind: OpCopy, Place: base})
			}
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
			} else if t := fb.l.inferredExpr(fb.def, e, fb.tyArgs); t != nil && t.Kind == TyOption && t.Elem != nil && !fb.l.holdsPlaceholder(t.Elem, 0) {
				// `o.err().map(Result::Err).unwrap()` (tokio's try_join!): the
				// ctor's other type parameter is fixed only by a later use,
				// which the checker saw.
				elemW = t.Elem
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
		if bty.Kind == TyResult && len(e.Args) == 1 {
			okF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: bty.Ok}), Type: bty.Ok}
			errF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: bty.Err}), Type: bty.Err}
			okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
			fb.cur = okBB
			var okW *Type
			if want != nil && want.Kind == TyResult {
				okW = want.Ok
			} else if t := fb.l.inferredExpr(fb.def, e, fb.tyArgs); t != nil && t.Kind == TyResult && t.Ok != nil && !fb.l.holdsPlaceholder(t.Ok, 0) {
				okW = t.Ok
			}
			mapped := fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: okF}, okW, e.Pos)
			outRes := &Type{Kind: TyResult, Ok: mapped.Type(), Err: bty.Err}
			res := fb.newTemp(outRes)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{mapped}, Type: outRes})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = errBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{{Kind: OpCopy, Place: errF}}, Type: outRes})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}
		// Eager Iterator::map fallback returning Vec<U> for stored/passed mapped iterators
		if bty.Kind == TyArray && len(e.Args) == 1 && !isIterChainExpr(e.Recv) {
			// `[T; N]::map(f)` is an array `[U; N]`, not an iterator.
			var hint *Type
			if want != nil && want.Kind == TyArray {
				hint = want.Elem
			}
			out := fb.newTemp(bty)
			idxP := fb.newTemp(UsizeTy)
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(int64(bty.Len), UsizeTy), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			elP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: bty.Elem}), Type: bty.Elem}
			mapped := fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: elP}, hint, e.Pos)
			outTy := &Type{Kind: TyArray, Elem: mapped.Type(), Len: bty.Len}
			out.Type = outTy
			fb.fn.Locals[out.Local].Type = outTy
			dstP := Place{Local: out.Local, Projs: []Projection{{Kind: ProjIndex, IndexLocal: idxP.Local, Type: mapped.Type()}}, Type: mapped.Type()}
			fb.emitAssign(dstP, Rvalue{Kind: RvUse, Left: mapped, Type: mapped.Type()})
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: out}
		}
		// (e.g. `s.split('.').map(...)`, `fields.iter().map(...)`, `(0..n).map(...)`).
		if len(e.Args) == 1 {
			if bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray {
				outVec := fb.newTemp(&Type{Kind: TyVec, Elem: I32Ty})
				vecNewBB := fb.cur
				vecNewIdx := len(fb.fn.Blocks[vecNewBB].Stmts)
				fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: outVec.Type})
				lenP := fb.newTemp(UsizeTy)
				fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
				idxP := fb.newTemp(UsizeTy)
				fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = condBB
				cmp := fb.newTemp(BoolTy)
				fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
				fb.cur = bodyBB
				elP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: bty.Elem}), Type: bty.Elem}
				var itemOp Operand
				if bty.Kind == TySlice {
					itemOp = Operand{Kind: OpCopy, Place: fb.refOfPlace(elP, bty.Mut)}
				} else {
					itemOp = Operand{Kind: OpCopy, Place: elP}
				}
				// A wanted Vec<U> (a struct field `iter: Map<.., fn(&X) -> &T>`,
				// clap's ValuesRef) types the mapper's result: a generic fn
				// item mapper gets its parameters from it.
				var mw *Type
				if want != nil && want.Kind == TyVec && !want.Deque && want.Elem != nil && !isDefaultGenericTy(want.Elem) {
					mw = want.Elem
				}
				mapped := fb.applyMapper(e.Args[0], itemOp, mw, e.Pos)
				outTy := &Type{Kind: TyVec, Elem: mapped.Type()}
				outVec.Type = outTy
				fb.fn.Locals[outVec.Local].Type = outTy
				fb.fn.Blocks[vecNewBB].Stmts[vecNewIdx].Place.Type = outTy
				fb.fn.Blocks[vecNewBB].Stmts[vecNewIdx].Rvalue.Type = outTy
				vecRef := fb.refOfPlace(outVec, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: vecRef}, mapped}, Type: UnitTy})
				nxt := fb.newTemp(UsizeTy)
				fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
				fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = exitBB
				// `iter::once(stream).map(|s| s.inner)`: an owned source (a
				// materialized `IntoIter` / array) moved its items into the
				// mapper, so it must not drop them again.
				if bty.Kind != TySlice && fb.l.needsDrop(bty.Elem) {
					fb.markMoved(Operand{Kind: OpCopy, Place: base})
				}
				return Operand{Kind: OpCopy, Place: outVec}
			}
			if bty.Kind == TyStruct && strings.HasPrefix(bty.Name, "gr_ty_std__RangeFrom__") {
				if sd := fb.l.structMap[bty.Name]; sd != nil && len(sd.Fields) == 1 {
					elemTy := sd.Fields[0].Type
					fnHint := &Type{Kind: TyFnPtr, Elems: []*Type{elemTy}}
					fnVal := fb.lowerExpr(e.Args[0], fnHint)
					fnTy := fnVal.Type()
					var retTy *Type
					var callFn string
					isClosureStruct := false
					if fnTy != nil && fnTy.Kind == TyFnPtr {
						retTy = fnTy.Ret
					} else if fnTy != nil && fnTy.Kind == TyStruct {
						if ci := fb.l.closureTypes[fnTy.Name]; ci != nil {
							retTy = ci.Ret
							callFn = ci.CallFn
							isClosureStruct = true
						}
					}
					if retTy == nil {
						retTy = UnitTy
					}
					fb.l.closureSeq++
					seq := fb.l.closureSeq
					stName := fmt.Sprintf("gr_ty_std__MapRangeFrom__%d", seq)
					nextFnName := fmt.Sprintf("gr_fn_map_range_from_next__%d", seq)
					mapSt := &StructDef{
						Name: stName,
						Rust: "MapRangeFrom",
						Fields: []Field{
							{Name: "start", Type: elemTy},
							{Name: "func", Type: fnTy},
						},
					}
					fb.l.structMap[stName] = mapSt
					fb.l.prog.Structs = append(fb.l.prog.Structs, mapSt)
					mapTy := &Type{Kind: TyStruct, Name: stName}
					optTy := &Type{Kind: TyOption, Elem: retTy}

					// Synthesize `fn next(&mut self) -> Option<retTy>`
					selfRefTy := &Type{Kind: TyRef, Elem: mapTy, Mut: true}
					nfn := &Function{
						Name:    nextFnName,
						Rust:    "next",
						RetType: optTy,
						Locals: []Local{
							{ID: 0, Name: "_ret", Type: optTy, Mut: true},
							{ID: 1, Name: "self", Type: selfRefTy, Mut: true},
						},
						Params: []LocalID{1},
					}
					nfb := &fnBuilder{l: fb.l, fn: nfn, mod: fb.mod, terminated: map[BlockID]bool{}}
					nfb.cur = nfb.newBlock()
					selfDeref := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: mapTy}}, Type: mapTy}
					startF := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: mapTy}, {Kind: ProjField, FieldIdx: 0, FieldName: "start", Type: elemTy}}, Type: elemTy}
					curV := nfb.newTemp(elemTy)
					nfb.emitAssign(curV, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: startF}, Type: elemTy})
					nxtV := nfb.newTemp(elemTy)
					nfb.emitAssign(nxtV, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: curV}, Right: nfb.intOp(1, elemTy), Type: elemTy})
					nfb.emitAssign(startF, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxtV}, Type: elemTy})
					funcF := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: mapTy}, {Kind: ProjField, FieldIdx: 1, FieldName: "func", Type: fnTy}}, Type: fnTy}
					callRes := nfb.newTemp(retTy)
					afterBB := nfb.newBlock()
					if isClosureStruct {
						envRef := nfb.refOfPlace(funcF, true)
						nfb.terminate(Terminator{
							Kind:   TermCall,
							Callee: callFn,
							Args:   []Operand{{Kind: OpCopy, Place: envRef}, {Kind: OpCopy, Place: curV}},
							Dest:   &callRes,
							Next:   afterBB,
						})
					} else {
						fnOp := Operand{Kind: OpCopy, Place: funcF}
						nfb.terminate(Terminator{
							Kind:     TermCall,
							Indirect: &fnOp,
							Args:     []Operand{{Kind: OpCopy, Place: curV}},
							Dest:     &callRes,
							Next:     afterBB,
						})
					}
					_ = selfDeref
					nfb.cur = afterBB
					nfb.emitAssign(Place{Local: 0, Type: optTy}, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: callRes}}, Type: optTy})
					nfb.terminate(Terminator{Kind: TermReturn})
					fb.l.fnMap[nextFnName] = nfn
					fb.l.prog.Functions = append(fb.l.prog.Functions, nfn)
					fb.l.rangeMapFns[stName] = &rangeMapInfo{startTy: elemTy, retTy: retTy, nextFn: nextFnName}

					startSrc := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "start", Type: elemTy}), Type: elemTy}
					res := fb.newTemp(mapTy)
					fb.emitAssign(res, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: stName, Elems: []Operand{{Kind: OpCopy, Place: startSrc}, fnVal}, Type: mapTy})
					return Operand{Kind: OpCopy, Place: res}
				}
			}
			if bty.Kind == TyStruct && strings.HasPrefix(bty.Name, "gr_ty_std__Range__") {
				if sd := fb.l.structMap[bty.Name]; sd != nil && len(sd.Fields) == 2 {
					elemTy := sd.Fields[0].Type
					outVec := fb.newTemp(&Type{Kind: TyVec, Elem: I32Ty})
					vecNewBB := fb.cur
					vecNewIdx := len(fb.fn.Blocks[vecNewBB].Stmts)
					fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: outVec.Type})
					startF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "start", Type: elemTy}), Type: elemTy}
					endF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 1, FieldName: "end", Type: elemTy}), Type: elemTy}
					idxP := fb.newTemp(elemTy)
					fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: startF}, Type: elemTy})
					condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
					fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
					fb.cur = condBB
					cmp := fb.newTemp(BoolTy)
					fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: endF}, Type: BoolTy})
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
					fb.cur = bodyBB
					mapped := fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: idxP}, nil, e.Pos)
					outTy := &Type{Kind: TyVec, Elem: mapped.Type()}
					outVec.Type = outTy
					fb.fn.Locals[outVec.Local].Type = outTy
					fb.fn.Blocks[vecNewBB].Stmts[vecNewIdx].Place.Type = outTy
					fb.fn.Blocks[vecNewBB].Stmts[vecNewIdx].Rvalue.Type = outTy
					vecRef := fb.refOfPlace(outVec, true)
					fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: vecRef}, mapped}, Type: UnitTy})
					nxt := fb.newTemp(elemTy)
					fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, elemTy), Type: elemTy})
					fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: elemTy})
					fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
					fb.cur = exitBB
					return Operand{Kind: OpCopy, Place: outVec}
				}
			}
			if bty.Kind == TyStruct || bty.Kind == TyEnum {
				if nextFn, nextSelf, nextSub := fb.l.lookupTraitMethod(bty, "Iterator", "next"); nextFn != nil {
					outVec := fb.newTemp(&Type{Kind: TyVec, Elem: I32Ty})
					vecNewBB := fb.cur
					vecNewIdx := len(fb.fn.Blocks[vecNewBB].Stmts)
					fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: outVec.Type})
					loopBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
					fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
					fb.cur = loopBB
					itRef := Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}
					opt := fb.emitUserCallOps(nextFn, nextSelf, nextSub, &itRef, nil, nil, e.Pos)
					optP := fb.toPlace(opt)
					disc := fb.newTemp(I32Ty)
					fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: optP, Type: I32Ty})
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
					fb.cur = bodyBB
					itemTy := UnitTy
					if optP.Type != nil && optP.Type.Kind == TyOption && optP.Type.Elem != nil {
						itemTy = optP.Type.Elem
					}
					itemP := Place{Local: optP.Local, Projs: append(append([]Projection{}, optP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: itemTy}), Type: itemTy}
					mapped := fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: itemP}, nil, e.Pos)
					outTy := &Type{Kind: TyVec, Elem: mapped.Type()}
					outVec.Type = outTy
					fb.fn.Locals[outVec.Local].Type = outTy
					fb.fn.Blocks[vecNewBB].Stmts[vecNewIdx].Place.Type = outTy
					fb.fn.Blocks[vecNewBB].Stmts[vecNewIdx].Rvalue.Type = outTy
					vecRef := fb.refOfPlace(outVec, true)
					fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: vecRef}, mapped}, Type: UnitTy})
					fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
					fb.cur = exitBB
					return Operand{Kind: OpCopy, Place: outVec}
				}
			}
		}

	case "filter", "take_while", "skip_while":
		if e.Method == "filter" && bty.Kind == TyOption && len(e.Args) == 1 {
			res := fb.newTemp(bty)
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			someBB, keepBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			valF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: bty.Elem}), Type: bty.Elem}
			predArg := Operand{Kind: OpCopy, Place: fb.refOfPlace(valF, false)}
			pred := fb.coerce(fb.applyMapper(e.Args[0], predArg, BoolTy, e.Pos), BoolTy)
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: noneBB})
			fb.cur = keepBB
			fb.markMoved(Operand{Kind: OpCopy, Place: base})
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: base}, Type: bty})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			fb.emitDropPlace(base)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: bty})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}
		if len(e.Args) == 1 && (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray || bty.Kind == TyStruct || bty.Kind == TyEnum) {
			isTakeWhile := e.Method == "take_while"
			isSkipWhile := e.Method == "skip_while"
			var coll Place
			yieldRef, yieldMut := false, false
			if bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray {
				coll = base
				if bty.Kind == TySlice {
					yieldRef, yieldMut = true, bty.Mut
				} else {
					fb.markMoved(Operand{Kind: OpCopy, Place: base})
				}
			} else if col, ok2 := fb.lowerCustomIterCollect(base, nil, nil, e.Pos); ok2 {
				coll = fb.toPlace(col)
				fb.markMoved(Operand{Kind: OpCopy, Place: coll})
			} else {
				break
			}
			elemTy := fb.iterElemType(coll)
			outElem := elemTy
			if yieldRef {
				outElem = &Type{Kind: TyRef, Elem: elemTy, Mut: yieldMut}
			}
			vt := &Type{Kind: TyVec, Elem: outElem}
			outVec := fb.newTemp(vt)
			fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: coll, Type: UsizeTy})
			idxP := fb.newTemp(UsizeTy)
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, keepBB, stepBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			// Owned items the adapter rejects are dropped as they are rejected;
			// take_while drops the failing item and, past it, the rest.
			ownedDrop := !yieldRef && fb.l.needsDrop(elemTy)
			var skipping, taking Place
			if isSkipWhile {
				skipping = fb.newTemp(BoolTy)
				fb.emitAssign(skipping, Rvalue{Kind: RvUse, Left: fb.boolOp(true), Type: BoolTy})
			}
			if isTakeWhile && ownedDrop {
				taking = fb.newTemp(BoolTy)
				fb.emitAssign(taking, Rvalue{Kind: RvUse, Left: fb.boolOp(true), Type: BoolTy})
			}
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			elP := Place{Local: coll.Local, Projs: append(append([]Projection{}, coll.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: elemTy}), Type: elemTy}
			var itemP Place
			if yieldRef {
				itemP = fb.refOfPlace(elP, yieldMut)
			} else {
				itemP = elP
			}
			if isSkipWhile {
				// Once an item fails the predicate every later item is kept
				// without testing it.
				predBB := fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: skipping}, Targets: []SwitchTarget{{Value: 1, Target: predBB}}, Otherwise: keepBB})
				fb.cur = predBB
			} else if isTakeWhile && ownedDrop {
				predBB, restBB := fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: taking}, Targets: []SwitchTarget{{Value: 1, Target: predBB}}, Otherwise: restBB})
				fb.cur = restBB
				fb.emitDropPlace(elP)
				fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
				fb.cur = predBB
			}
			predArg := Operand{Kind: OpCopy, Place: fb.refOfPlace(itemP, false)}
			pred := fb.coerce(fb.applyMapper(e.Args[0], predArg, BoolTy, e.Pos), BoolTy)
			if isSkipWhile {
				skipBB, stopBB := fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: skipBB}}, Otherwise: stopBB})
				fb.cur = skipBB
				if ownedDrop {
					fb.emitDropPlace(elP)
				}
				fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
				fb.cur = stopBB
				fb.emitAssign(skipping, Rvalue{Kind: RvUse, Left: fb.boolOp(false), Type: BoolTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: keepBB})
			} else {
				rejBB := fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: rejBB})
				fb.cur = rejBB
				if ownedDrop {
					fb.emitDropPlace(elP)
				}
				switch {
				case isTakeWhile && ownedDrop:
					fb.emitAssign(taking, Rvalue{Kind: RvUse, Left: fb.boolOp(false), Type: BoolTy})
					fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
				case isTakeWhile:
					fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
				default:
					fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
				}
			}
			fb.cur = keepBB
			refOut := fb.refOfPlace(outVec, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, {Kind: OpCopy, Place: itemP}}, Type: UnitTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
			fb.cur = stepBB
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: outVec}
		}

	case "flat_map", "flatten":
		if ((e.Method == "flat_map" && len(e.Args) == 1) || (e.Method == "flatten" && len(e.Args) == 0)) && (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray || bty.Kind == TyStruct || bty.Kind == TyEnum) {
			var coll Place
			yieldRef, yieldMut := false, false
			if bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray {
				coll = base
				if bty.Kind == TySlice {
					yieldRef, yieldMut = true, bty.Mut
				} else {
					fb.markMoved(Operand{Kind: OpCopy, Place: base})
				}
			} else if col, ok2 := fb.lowerCustomIterCollect(base, nil, nil, e.Pos); ok2 {
				coll = fb.toPlace(col)
				fb.markMoved(Operand{Kind: OpCopy, Place: coll})
			} else {
				break
			}
			elemTy := fb.iterElemType(coll)
			outVec := fb.newTemp(&Type{Kind: TyVec, Elem: I32Ty})
			vecNewBB := fb.cur
			vecNewIdx := len(fb.fn.Blocks[vecNewBB].Stmts)
			fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: outVec.Type})
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: coll, Type: UsizeTy})
			idxP := fb.newTemp(UsizeTy)
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, stepBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			elP := Place{Local: coll.Local, Projs: append(append([]Projection{}, coll.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: elemTy}), Type: elemTy}
			var itemOp Operand
			if yieldRef {
				itemOp = Operand{Kind: OpCopy, Place: fb.refOfPlace(elP, yieldMut)}
			} else {
				itemOp = Operand{Kind: OpCopy, Place: elP}
			}
			innerOp := itemOp
			if e.Method == "flat_map" {
				innerOp = fb.applyMapper(e.Args[0], itemOp, nil, e.Pos)
			}
			innerP := fb.toPlace(innerOp)
			innerRef := false
			if innerP.Type != nil && innerP.Type.Kind == TyRef {
				innerRef = true
				innerP = fb.derefPlace(innerP)
			}
			var innerColl Place
			innerYieldRef, innerYieldMut := false, false
			if innerP.Type != nil {
				switch innerP.Type.Kind {
				case TyHashSet:
					var vt *Type
					intr := "hashset_into_iter"
					if innerRef {
						vt = &Type{Kind: TyVec, Elem: &Type{Kind: TyRef, Elem: innerP.Type.Elem}}
						intr = "hashset_iter"
					} else {
						vt = &Type{Kind: TyVec, Elem: innerP.Type.Elem}
					}
					refS := fb.refOfPlace(innerP, false)
					tmpV := fb.newTemp(vt)
					fb.emitAssign(tmpV, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: refS}}, Type: vt})
					innerColl = tmpV
				case TySlice:
					innerColl = innerP
					innerYieldRef, innerYieldMut = true, innerP.Type.Mut
				case TyVec, TyArray:
					innerColl = innerP
					if innerRef {
						innerYieldRef = true
					}
				case TyOption:
					outElem := innerP.Type.Elem
					if innerRef {
						outElem = &Type{Kind: TyRef, Elem: outElem}
					}
					outTy := &Type{Kind: TyVec, Elem: outElem}
					outVec.Type = outTy
					fb.fn.Locals[outVec.Local].Type = outTy
					fb.fn.Blocks[vecNewBB].Stmts[vecNewIdx].Place.Type = outTy
					fb.fn.Blocks[vecNewBB].Stmts[vecNewIdx].Rvalue.Type = outTy
					someBB := fb.newBlock()
					disc := fb.newTemp(I32Ty)
					fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: innerP, Type: I32Ty})
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: stepBB})
					fb.cur = someBB
					valF := Place{Local: innerP.Local, Projs: append(append([]Projection{}, innerP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: innerP.Type.Elem}), Type: innerP.Type.Elem}
					var pushOp Operand
					if innerRef {
						pushOp = Operand{Kind: OpCopy, Place: fb.refOfPlace(valF, false)}
					} else {
						pushOp = Operand{Kind: OpCopy, Place: valF}
					}
					refOut := fb.refOfPlace(outVec, true)
					fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, pushOp}, Type: UnitTy})
					fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
					goto flatMapStep
				case TyStruct, TyEnum:
					if col2, ok2 := fb.lowerCustomIterCollect(innerP, nil, nil, e.Pos); ok2 {
						innerColl = fb.toPlace(col2)
					} else if fn, st, sub := fb.l.lookupTraitMethod(innerP.Type, "IntoIterator", "into_iter"); fn != nil {
						selfArg := Operand{Kind: OpCopy, Place: innerP}
						if fn.Item != nil && fn.Item.Sig.SelfParam != nil && fn.Item.Sig.SelfParam.Ref {
							selfArg = Operand{Kind: OpCopy, Place: fb.refOfPlace(innerP, fn.Item.Sig.SelfParam.Mut)}
						}
						itOp := fb.emitUserCallOps(fn, st, sub, &selfArg, nil, nil, e.Pos)
						itP := fb.toPlace(itOp)
						if itP.Type != nil && (itP.Type.Kind == TyVec || itP.Type.Kind == TySlice || itP.Type.Kind == TyArray) {
							innerColl = itP
						} else if col2, ok2 := fb.lowerCustomIterCollect(itP, nil, nil, e.Pos); ok2 {
							innerColl = fb.toPlace(col2)
						}
					}
				}
			}
			if innerColl.Type != nil && (innerColl.Type.Kind == TyVec || innerColl.Type.Kind == TySlice || innerColl.Type.Kind == TyArray) {
				if !innerYieldRef && (innerColl.Type.Kind == TyVec || innerColl.Type.Kind == TyArray) {
					fb.markMoved(Operand{Kind: OpCopy, Place: innerColl})
				}
				inElemTy := fb.iterElemType(innerColl)
				outElem := inElemTy
				if innerYieldRef {
					outElem = &Type{Kind: TyRef, Elem: inElemTy, Mut: innerYieldMut}
				}
				outTy := &Type{Kind: TyVec, Elem: outElem}
				outVec.Type = outTy
				fb.fn.Locals[outVec.Local].Type = outTy
				fb.fn.Blocks[vecNewBB].Stmts[vecNewIdx].Place.Type = outTy
				fb.fn.Blocks[vecNewBB].Stmts[vecNewIdx].Rvalue.Type = outTy
				inLen := fb.newTemp(UsizeTy)
				fb.emitAssign(inLen, Rvalue{Kind: RvLen, Place: innerColl, Type: UsizeTy})
				inIdx := fb.newTemp(UsizeTy)
				fb.emitAssign(inIdx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				inCondBB, inBodyBB := fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermGoto, Target: inCondBB})
				fb.cur = inCondBB
				inCmp := fb.newTemp(BoolTy)
				fb.emitAssign(inCmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: inIdx}, Right: Operand{Kind: OpCopy, Place: inLen}, Type: BoolTy})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: inCmp}, Targets: []SwitchTarget{{Value: 1, Target: inBodyBB}}, Otherwise: stepBB})
				fb.cur = inBodyBB
				inElP := Place{Local: innerColl.Local, Projs: append(append([]Projection{}, innerColl.Projs...), Projection{Kind: ProjIndex, IndexLocal: inIdx.Local, Type: inElemTy}), Type: inElemTy}
				var pushOp Operand
				if innerYieldRef {
					pushOp = Operand{Kind: OpCopy, Place: fb.refOfPlace(inElP, innerYieldMut)}
				} else {
					pushOp = Operand{Kind: OpCopy, Place: inElP}
				}
				refOut := fb.refOfPlace(outVec, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, pushOp}, Type: UnitTy})
				inNxt := fb.newTemp(UsizeTy)
				fb.emitAssign(inNxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: inIdx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
				fb.emitAssign(inIdx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: inNxt}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: inCondBB})
			} else {
				fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
			}
		flatMapStep:
			fb.cur = stepBB
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: outVec}
		}

	case "filter_map":
		if len(e.Args) == 1 && (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray || bty.Kind == TyStruct || bty.Kind == TyEnum) {
			var coll Place
			yieldRef, yieldMut := false, false
			if bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray {
				coll = base
				if bty.Kind == TySlice {
					yieldRef, yieldMut = true, bty.Mut
				} else {
					fb.markMoved(Operand{Kind: OpCopy, Place: base})
				}
			} else if col, ok2 := fb.lowerCustomIterCollect(base, nil, nil, e.Pos); ok2 {
				coll = fb.toPlace(col)
				fb.markMoved(Operand{Kind: OpCopy, Place: coll})
			} else {
				break
			}
			elemTy := fb.iterElemType(coll)
			outVec := fb.newTemp(&Type{Kind: TyVec, Elem: I32Ty})
			vecNewBB := fb.cur
			vecNewIdx := len(fb.fn.Blocks[vecNewBB].Stmts)
			fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: outVec.Type})
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: coll, Type: UsizeTy})
			idxP := fb.newTemp(UsizeTy)
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, someBB, stepBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			elP := Place{Local: coll.Local, Projs: append(append([]Projection{}, coll.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: elemTy}), Type: elemTy}
			var itemOp Operand
			if yieldRef {
				itemOp = Operand{Kind: OpCopy, Place: fb.refOfPlace(elP, yieldMut)}
			} else {
				itemOp = Operand{Kind: OpCopy, Place: elP}
			}
			var fmHint *Type
			if want != nil && want.Kind == TyVec && want.Elem != nil {
				fmHint = &Type{Kind: TyOption, Elem: want.Elem}
			}
			optOp := fb.applyMapper(e.Args[0], itemOp, fmHint, e.Pos)
			optP := fb.toPlace(optOp)
			innerTy := I32Ty
			if optP.Type != nil && optP.Type.Kind == TyOption && optP.Type.Elem != nil {
				innerTy = optP.Type.Elem
			}
			outTy := &Type{Kind: TyVec, Elem: innerTy}
			outVec.Type = outTy
			fb.fn.Locals[outVec.Local].Type = outTy
			fb.fn.Blocks[vecNewBB].Stmts[vecNewIdx].Place.Type = outTy
			fb.fn.Blocks[vecNewBB].Stmts[vecNewIdx].Rvalue.Type = outTy
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: optP, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: stepBB})
			fb.cur = someBB
			valF := Place{Local: optP.Local, Projs: append(append([]Projection{}, optP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: innerTy}), Type: innerTy}
			refOut := fb.refOfPlace(outVec, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, {Kind: OpCopy, Place: valF}}, Type: UnitTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
			fb.cur = stepBB
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: outVec}
		}

	case "enumerate":
		if len(e.Args) == 0 && (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray || bty.Kind == TyStruct || bty.Kind == TyEnum) {
			var coll Place
			yieldRef, yieldMut := false, false
			if bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray {
				coll = base
				if bty.Kind == TySlice {
					yieldRef, yieldMut = true, bty.Mut
				} else {
					fb.markMoved(Operand{Kind: OpCopy, Place: base})
				}
			} else if col, ok2 := fb.lowerCustomIterCollect(base, nil, nil, e.Pos); ok2 {
				coll = fb.toPlace(col)
				fb.markMoved(Operand{Kind: OpCopy, Place: coll})
			} else {
				break
			}
			elemTy := fb.iterElemType(coll)
			outElem := elemTy
			if yieldRef {
				outElem = &Type{Kind: TyRef, Elem: elemTy, Mut: yieldMut}
			}
			pairTy := &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, outElem}}
			vt := &Type{Kind: TyVec, Elem: pairTy}
			outVec := fb.newTemp(vt)
			fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: coll, Type: UsizeTy})
			idxP := fb.newTemp(UsizeTy)
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			elP := Place{Local: coll.Local, Projs: append(append([]Projection{}, coll.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: elemTy}), Type: elemTy}
			var itemOp Operand
			if yieldRef {
				itemOp = Operand{Kind: OpCopy, Place: fb.refOfPlace(elP, yieldMut)}
			} else {
				itemOp = Operand{Kind: OpCopy, Place: elP}
			}
			pairP := fb.newTemp(pairTy)
			fb.emitAssign(pairP, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: idxP}, itemOp}, Type: pairTy})
			refOut := fb.refOfPlace(outVec, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, {Kind: OpCopy, Place: pairP}}, Type: UnitTy})
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: outVec}
		}

	case "peekable":
		if len(e.Args) == 0 {
			if bty.Kind == TyVec {
				return Operand{Kind: OpCopy, Place: base}
			}
			if bty.Kind == TySlice || bty.Kind == TyArray {
				elemTy := fb.iterElemType(base)
				outElem := elemTy
				yieldRef := bty.Kind == TySlice
				if yieldRef {
					outElem = &Type{Kind: TyRef, Elem: elemTy, Mut: bty.Mut}
				}
				vt := &Type{Kind: TyVec, Elem: outElem}
				outVec := fb.newTemp(vt)
				fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
				lenP := fb.newTemp(UsizeTy)
				fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
				idxP := fb.newTemp(UsizeTy)
				fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = condBB
				cmp := fb.newTemp(BoolTy)
				fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
				fb.cur = bodyBB
				elP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: elemTy}), Type: elemTy}
				var itemOp Operand
				if yieldRef {
					itemOp = Operand{Kind: OpCopy, Place: fb.refOfPlace(elP, bty.Mut)}
				} else {
					itemOp = Operand{Kind: OpCopy, Place: elP}
				}
				refOut := fb.refOfPlace(outVec, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, itemOp}, Type: UnitTy})
				nxt := fb.newTemp(UsizeTy)
				fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
				fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = exitBB
				return Operand{Kind: OpCopy, Place: outVec}
			}
			if bty.Kind == TyStruct || bty.Kind == TyEnum {
				if col, ok2 := fb.lowerCustomIterCollect(base, nil, nil, e.Pos); ok2 {
					return col
				}
			}
		}

	case "peek", "peek_mut":
		if len(e.Args) == 0 && (bty.Kind == TyVec || bty.Kind == TySlice) {
			isMut := e.Method == "peek_mut"
			elemTy := bty.Elem
			refElem := &Type{Kind: TyRef, Elem: elemTy, Mut: isMut}
			optTy := &Type{Kind: TyOption, Elem: refElem}
			res := fb.newTemp(optTy)
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			z := fb.newTemp(UsizeTy)
			fb.emitAssign(z, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			elP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: z.Local, Type: elemTy}), Type: elemTy}
			refP := fb.refOfPlace(elP, isMut)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: optTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: optTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "rev":
		if len(e.Args) == 0 && (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray || bty.Kind == TyStruct || bty.Kind == TyEnum) {
			var coll Place
			yieldRef, yieldMut := false, false
			if bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray {
				coll = base
				if bty.Kind == TySlice {
					yieldRef, yieldMut = true, bty.Mut
				} else {
					fb.markMoved(Operand{Kind: OpCopy, Place: base})
				}
			} else if t := fb.derefPlaceIfRef(base).Type; t != nil && fb.hasNextBack(t) {
				// A DoubleEndedIterator yields its reversed items from next_back.
				if col, ok2 := fb.lowerCustomIterCollect(base, []iterStage{{kind: "rev"}}, nil, e.Pos); ok2 {
					return col
				}
				break
			} else if col, ok2 := fb.lowerCustomIterCollect(base, nil, nil, e.Pos); ok2 {
				coll = fb.toPlace(col)
				fb.markMoved(Operand{Kind: OpCopy, Place: coll})
			} else {
				break
			}
			elemTy := fb.iterElemType(coll)
			outElem := elemTy
			if yieldRef {
				outElem = &Type{Kind: TyRef, Elem: elemTy, Mut: yieldMut}
			}
			vt := &Type{Kind: TyVec, Elem: outElem}
			outVec := fb.newTemp(vt)
			fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: coll, Type: UsizeTy})
			idxP := fb.newTemp(UsizeTy)
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: lenP}, Type: UsizeTy})
			condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			prev := fb.newTemp(UsizeTy)
			fb.emitAssign(prev, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: prev}, Type: UsizeTy})
			elP := Place{Local: coll.Local, Projs: append(append([]Projection{}, coll.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: elemTy}), Type: elemTy}
			var itemOp Operand
			if yieldRef {
				itemOp = Operand{Kind: OpCopy, Place: fb.refOfPlace(elP, yieldMut)}
			} else {
				itemOp = Operand{Kind: OpCopy, Place: elP}
			}
			refOut := fb.refOfPlace(outVec, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, itemOp}, Type: UnitTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: outVec}
		}

	case "skip", "take":
		if e.Method == "take" && bty.Kind == TyOption && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, true)
			noneTmp := fb.newTemp(bty)
			fb.emitAssign(noneTmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: bty})
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_replace", Elems: []Operand{{Kind: OpCopy, Place: refP}, {Kind: OpCopy, Place: noneTmp}}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if e.Method == "take" && bty.Kind == TyCell && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, false)
			old := fb.newTemp(bty.Elem)
			fb.emitAssign(old, Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_get", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: bty.Elem})
			def := fb.lowerDefaultValue(bty.Elem, e.Pos)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_set", Elems: []Operand{{Kind: OpCopy, Place: refP}, def}, Type: UnitTy})
			return Operand{Kind: OpCopy, Place: old}
		}
		if len(e.Args) == 1 && (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray || bty.Kind == TyStruct || bty.Kind == TyEnum) {
			var coll Place
			yieldRef, yieldMut := false, false
			if bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray {
				coll = base
				if bty.Kind == TySlice {
					yieldRef, yieldMut = true, bty.Mut
				} else {
					fb.markMoved(Operand{Kind: OpCopy, Place: base})
				}
			} else if col, ok2 := fb.lowerCustomIterCollect(base, []iterStage{{kind: e.Method, arg: e.Args[0]}}, nil, e.Pos); ok2 {
				return col
			} else {
				break
			}
			nOp := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			elemTy := fb.iterElemType(coll)
			outElem := elemTy
			if yieldRef {
				outElem = &Type{Kind: TyRef, Elem: elemTy, Mut: yieldMut}
			}
			vt := &Type{Kind: TyVec, Elem: outElem}
			outVec := fb.newTemp(vt)
			fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: coll, Type: UsizeTy})
			idxP := fb.newTemp(UsizeTy)
			endP := fb.newTemp(UsizeTy)
			if e.Method == "skip" {
				fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: nOp, Type: UsizeTy})
				fb.emitAssign(endP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: lenP}, Type: UsizeTy})
			} else {
				fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				fb.emitAssign(endP, Rvalue{Kind: RvUse, Left: nOp, Type: UsizeTy})
				ltCmp := fb.newTemp(BoolTy)
				fb.emitAssign(ltCmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: lenP}, Right: Operand{Kind: OpCopy, Place: endP}, Type: BoolTy})
				clampBB, contBB := fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: ltCmp}, Targets: []SwitchTarget{{Value: 1, Target: clampBB}}, Otherwise: contBB})
				fb.cur = clampBB
				fb.emitAssign(endP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: lenP}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: contBB})
				fb.cur = contBB
			}
			condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: endP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			elP := Place{Local: coll.Local, Projs: append(append([]Projection{}, coll.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: elemTy}), Type: elemTy}
			var itemOp Operand
			if yieldRef {
				itemOp = Operand{Kind: OpCopy, Place: fb.refOfPlace(elP, yieldMut)}
			} else {
				itemOp = Operand{Kind: OpCopy, Place: elP}
			}
			refOut := fb.refOfPlace(outVec, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, itemOp}, Type: UnitTy})
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: outVec}
		}

	case "inspect", "inspect_err":
		// `r.inspect(f)` / `r.inspect_err(f)` / `o.inspect(f)`: call f with a
		// reference to the payload of the matching variant, then yield self.
		if len(e.Args) == 1 && (bty.Kind == TyResult || (bty.Kind == TyOption && e.Method == "inspect")) {
			field, fty, hitIsOne := "val", bty.Elem, true
			if bty.Kind == TyResult {
				field, fty = "ok", bty.Ok
				if e.Method == "inspect_err" {
					field, fty, hitIsOne = "err", bty.Err, false
				}
			}
			fp := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: field, Type: fty}), Type: fty}
			hitBB, joinBB := fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			if hitIsOne {
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: hitBB}}, Otherwise: joinBB})
			} else {
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: joinBB}}, Otherwise: hitBB})
			}
			fb.cur = hitBB
			fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: fb.refOfPlace(fp, false)}, UnitTy, e.Pos)
			if !fb.termSet(fb.cur) {
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			}
			fb.cur = joinBB
			out := fb.newTemp(bty)
			fb.emitAssign(out, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: base}, Type: bty})
			fb.markMoved(Operand{Kind: OpCopy, Place: base})
			return Operand{Kind: OpCopy, Place: out}
		}

	case "map_err":
		if bty.Kind == TyResult && len(e.Args) == 1 {
			okF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: bty.Ok}), Type: bty.Ok}
			errF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: bty.Err}), Type: bty.Err}
			okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
			fb.cur = errBB
			var errW *Type
			if want != nil && want.Kind == TyResult {
				errW = want.Err
			}
			mapped := fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: errF}, errW, e.Pos)
			outRes := &Type{Kind: TyResult, Ok: bty.Ok, Err: mapped.Type()}
			res := fb.newTemp(outRes)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{mapped}, Type: outRes})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = okBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: okF}}, Type: outRes})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "map_or":
		if (bty.Kind == TyOption || bty.Kind == TyResult) && len(e.Args) == 2 {
			defVal := fb.lowerExpr(e.Args[0], want)
			resTy := completeOrNil(want)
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
			if bty.Kind == TyResult {
				fb.dropDiscardedResultPart(recvPlace, base, bty, false)
			}
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(defVal, resTy), Type: resTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})

			fb.cur = someBB
			fb.dropUnusedArg(defVal)
			// The payload: Some(v) / Ok(v) (both discriminant 1).
			valF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: bty.Elem}), Type: bty.Elem}
			if bty.Kind == TyResult {
				valF = Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: bty.Ok}), Type: bty.Ok}
			}
			mapped := fb.applyMapper(e.Args[1], Operand{Kind: OpCopy, Place: valF}, resTy, e.Pos)
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(mapped, resTy), Type: resTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})

			fb.cur = joinBB
			fb.markMoved(defVal)
			return Operand{Kind: OpCopy, Place: res}
		}

	case "map_or_else":
		if bty.Kind == TyOption && len(e.Args) == 2 {
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})

			fb.cur = noneBB
			var defVal Operand
			if cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); ok {
				defVal = fb.lowerInlineClosureWithOps(cl, nil, want)
			} else {
				defVal = fb.lowerCall(&syntax.CallExpr{Fn: e.Args[0], Pos: e.Pos}, want)
			}
			resTy := completeOrNil(want)
			if resTy == nil {
				resTy = defVal.Type()
			}
			res := fb.newTemp(resTy)
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(defVal, resTy), Type: resTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})

			fb.cur = someBB
			valF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: bty.Elem}), Type: bty.Elem}
			mapped := fb.applyMapper(e.Args[1], Operand{Kind: OpCopy, Place: valF}, resTy, e.Pos)
			if resTy == nil || resTy.Kind == TyUnit {
				if mt := mapped.Type(); mt != nil && mt.Kind != TyUnit {
					resTy = mt
					res.Type = resTy
					fb.fn.Locals[res.Local].Type = resTy
				}
			}
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(mapped, resTy), Type: resTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})

			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}
		if bty.Kind == TyResult && len(e.Args) == 2 {
			okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})

			fb.cur = errBB
			errF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: bty.Err}), Type: bty.Err}
			defVal := fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: errF}, want, e.Pos)
			resTy := completeOrNil(want)
			if resTy == nil {
				resTy = defVal.Type()
			}
			res := fb.newTemp(resTy)
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(defVal, resTy), Type: resTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})

			fb.cur = okBB
			okF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: bty.Ok}), Type: bty.Ok}
			mapped := fb.applyMapper(e.Args[1], Operand{Kind: OpCopy, Place: okF}, resTy, e.Pos)
			if resTy == nil || resTy.Kind == TyUnit {
				if mt := mapped.Type(); mt != nil && mt.Kind != TyUnit {
					resTy = mt
					res.Type = resTy
					fb.fn.Locals[res.Local].Type = resTy
				}
			}
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(mapped, resTy), Type: resTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})

			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "unwrap_or":
		if (bty.Kind == TyOption || bty.Kind == TyResult) && len(e.Args) == 1 {
			payTy, payName := bty.Elem, "val"
			if bty.Kind == TyResult {
				payTy, payName = bty.Ok, "ok"
			}
			defVal := fb.coerce(fb.lowerExpr(e.Args[0], payTy), payTy)
			tmp := fb.newTemp(payTy)
			errDrops := bty.Kind == TyResult && bty.Err != nil && fb.l.needsDrop(bty.Err)
			if !fb.l.needsDrop(payTy) && !errDrops {
				intr := "option_unwrap_or"
				if bty.Kind == TyResult {
					intr = "result_unwrap_or"
				}
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: base}, defVal}, Type: payTy})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			// A droppable payload: the unused side drops (the default on
			// Some / Ok, the error on Err) and the receiver is moved.
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			fb.dropUnusedArg(defVal)
			valF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: payName, Type: payTy}), Type: payTy}
			fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: valF}, Type: payTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			if bty.Kind == TyResult {
				fb.dropDiscardedResultPart(recvPlace, base, bty, false)
			}
			fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: defVal, Type: payTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			fb.markMoved(defVal)
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "get_or_insert", "get_or_insert_with", "get_or_insert_default":
		if bty.Kind == TyOption {
			noneBB, joinBB := fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: joinBB}}, Otherwise: noneBB})
			fb.cur = noneBB
			var initVal Operand
			switch e.Method {
			case "get_or_insert":
				if len(e.Args) == 1 {
					initVal = fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
				}
			case "get_or_insert_with":
				if len(e.Args) == 1 {
					if cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); ok {
						initVal = fb.coerce(fb.lowerInlineClosureWithOps(cl, nil, bty.Elem), bty.Elem)
					} else {
						initVal = fb.coerce(fb.lowerCall(&syntax.CallExpr{Fn: e.Args[0], Pos: e.Pos}, bty.Elem), bty.Elem)
					}
				}
			case "get_or_insert_default":
				initVal = fb.lowerDefaultValue(bty.Elem, e.Pos)
			}
			fb.markMoved(initVal)
			fb.emitAssign(base, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{initVal}, Type: bty})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			valF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: bty.Elem}), Type: bty.Elem}
			return Operand{Kind: OpCopy, Place: fb.refOfPlace(valF, true)}
		}

	case "is_some_and", "is_none_or":
		if bty.Kind == TyOption && len(e.Args) == 1 {
			isNoneOr := e.Method == "is_none_or"
			res := fb.newTemp(BoolTy)
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			valF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: bty.Elem}), Type: bty.Elem}
			pred := fb.coerce(fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: valF}, BoolTy, e.Pos), BoolTy)
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: pred, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(isNoneOr), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "is_ok_and", "is_err_and":
		if bty.Kind == TyResult && len(e.Args) == 1 {
			isOk := e.Method == "is_ok_and"
			res := fb.newTemp(BoolTy)
			hitBB, missBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			if isOk {
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: hitBB}}, Otherwise: missBB})
			} else {
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: missBB}}, Otherwise: hitBB})
			}
			fb.cur = hitBB
			var fP Place
			if isOk {
				fP = Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: bty.Ok}), Type: bty.Ok}
			} else {
				fP = Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: bty.Err}), Type: bty.Err}
			}
			pred := fb.coerce(fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: fP}, BoolTy, e.Pos), BoolTy)
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: pred, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = missBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(false), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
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

	case "is_ok", "is_err":
		if bty.Kind == TyResult {
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			wantV := int64(1)
			if e.Method == "is_err" {
				wantV = 0
			}
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: disc}, Right: fb.intOp(wantV, I32Ty), Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "as_deref", "as_deref_mut":
		if (bty.Kind == TyOption || bty.Kind == TyResult) && len(e.Args) == 0 {
			return fb.lowerAsDeref(base, bty, e.Method == "as_deref_mut")
		}

	case "as_ref":
		if bty.Kind == TyPtr && bty.RawPtr && len(e.Args) == 0 {
			return fb.lowerRawPtrAsRef(base, false)
		}
		if bty.Kind == TyPtr && len(e.Args) == 0 {
			dp := fb.derefPlace(base)
			return Operand{Kind: OpCopy, Place: fb.refOfPlace(dp, false)}
		}
		if bty.Kind == TyResult && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, false)
			rwant := &Type{Kind: TyResult, Ok: &Type{Kind: TyRef, Elem: bty.Ok}, Err: &Type{Kind: TyRef, Elem: bty.Err}}
			return fb.lowerTemplate("{ match __gr_r { Ok(v) => Ok(v), Err(e) => Err(e) } }", []tmplBind{{"__gr_r", Operand{Kind: OpCopy, Place: refP}}}, nil, rwant, e.Pos)
		}
		if bty.Kind == TyOption {
			ot := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: bty.Elem}}
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_as_ref", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyArray || bty.Kind == TyVec {
			st := &Type{Kind: TySlice, Elem: bty.Elem}
			refP := fb.refOfPlace(base, false)
			return fb.coerce(Operand{Kind: OpCopy, Place: refP}, st)
		}
		if bty.Kind == TySlice {
			st := &Type{Kind: TySlice, Elem: bty.Elem, Mut: bty.Mut}
			tmp := fb.newTemp(st)
			fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: base}, Type: st})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyStr || bty.Kind == TyString {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			wantBytes := want != nil && want.Kind == TySlice && want.Elem != nil && want.Elem.Kind == TyU8
			if !wantBytes {
				for _, b := range fb.recvTraitBounds(e.Recv) {
					if b.traitName == "AsRef" && len(b.args) > 0 && b.args[0] != nil && b.args[0].Kind == TySlice && b.args[0].Elem != nil && b.args[0].Elem.Kind == TyU8 {
						wantBytes = true
						break
					}
				}
			}
			if wantBytes {
				st := &Type{Kind: TySlice, Elem: U8Ty}
				tmp := fb.newTemp(st)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_as_bytes", Elems: []Operand{s}, Type: st})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			return s
		}

	case "insert_str":
		if bty.Kind == TyString && len(e.Args) == 2 {
			idx := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			s := fb.coerce(fb.lowerExpr(e.Args[1], StrTy), StrTy)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_insert_str", Elems: []Operand{{Kind: OpCopy, Place: refP}, idx, s}, Type: UnitTy})
			return fb.unitOp()
		}

	case "insert":
		if bty.Kind == TyString && len(e.Args) == 2 {
			idx := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			ch := fb.coerce(fb.lowerExpr(e.Args[1], CharTy), CharTy)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_insert", Elems: []Operand{{Kind: OpCopy, Place: refP}, idx, ch}, Type: UnitTy})
			return fb.unitOp()
		}
		if bty.Kind == TyVec && len(e.Args) == 2 {
			idx := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			v := fb.lowerExpr(e.Args[1], bty.Elem)
			if len(base.Projs) == 0 && isDefaultGenericTy(bty) && v.Type() != nil && v.Type() != I32Ty {
				bty = &Type{Kind: TyVec, Elem: v.Type()}
				base.Type = bty
				fb.refineLocalType(base.Local, bty)
			}
			v = fb.coerce(v, bty.Elem)
			fb.markMoved(v)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_insert", Elems: []Operand{{Kind: OpCopy, Place: refP}, idx, v}, Type: UnitTy})
			return fb.unitOp()
		}
		if bty.Kind == TyHashMap && len(e.Args) == 2 {
			isDefMap := len(base.Projs) == 0 && bty.Key != nil && bty.Key.Kind == TyStr && bty.Val != nil && bty.Val.Kind == TyI32
			var k, v Operand
			if isDefMap {
				k = fb.lowerExpr(e.Args[0], nil)
				v = fb.lowerExpr(e.Args[1], nil)
				if k.Type() != nil && v.Type() != nil && (!TypeEq(k.Type(), bty.Key) || !TypeEq(v.Type(), bty.Val)) {
					bty = &Type{Kind: TyHashMap, Key: k.Type(), Val: v.Type()}
					base.Type = bty
					fb.refineLocalType(base.Local, bty)
				}
			} else {
				k = fb.lowerExpr(e.Args[0], bty.Key)
				v = fb.lowerExpr(e.Args[1], bty.Val)
			}
			k = fb.coerce(k, bty.Key)
			v = fb.coerce(v, bty.Val)
			refP := fb.refOfPlace(base, true)
			ot := &Type{Kind: TyOption, Elem: bty.Val}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_insert", Elems: []Operand{{Kind: OpCopy, Place: refP}, k, v}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyHashSet && len(e.Args) == 1 {
			v := fb.lowerExpr(e.Args[0], nil)
			if len(base.Projs) == 0 && isDefaultGenericTy(bty) && v.Type() != nil && v.Type() != I32Ty {
				bty = &Type{Kind: TyHashSet, Elem: v.Type()}
				base.Type = bty
				fb.refineLocalType(base.Local, bty)
			}
			v = fb.coerce(v, bty.Elem)
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_insert", Elems: []Operand{{Kind: OpCopy, Place: refP}, v}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "contains":
		if bty.Kind == TyHashSet && len(e.Args) == 1 {
			v := fb.lowerExpr(e.Args[0], bty.Elem)
			if v.Type() != nil && v.Type().Kind == TyRef && (bty.Elem == nil || bty.Elem.Kind != TyRef) {
				v = fb.coerce(v, v.Type().Elem)
			}
			if bty.Elem.Kind == TyString && v.Type() != nil && v.Type().Kind == TyStr {
				st := fb.newTemp(StringTy)
				fb.emitAssign(st, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{v}, Type: StringTy})
				v = Operand{Kind: OpCopy, Place: st}
			}
			v = fb.coerce(v, bty.Elem)
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_contains", Elems: []Operand{{Kind: OpCopy, Place: refP}, v}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			if isStrPredArg(e.Args[0]) {
				return fb.lowerStrPatTemplate(s, e, Operand{}, true)
			}
			pat := fb.lowerExpr(e.Args[0], nil)
			if isCharSetType(pat.Type()) {
				return fb.lowerStrPatTemplate(s, e, pat, false)
			}
			if pat.Type() != nil && pat.Type().Kind == TyChar {
				stmp := fb.newTemp(StringTy)
				fb.emitAssign(stmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
				refS := fb.refOfPlace(stmp, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_char", Elems: []Operand{{Kind: OpCopy, Place: refS}, pat}, Type: UnitTy})
				pat = fb.coerce(Operand{Kind: OpCopy, Place: stmp}, StrTy)
			} else {
				pat = fb.coerce(pat, StrTy)
			}
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_contains", Elems: []Operand{s, pat}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 1 {
			needle := fb.lowerExpr(e.Args[0], &Type{Kind: TyRef, Elem: bty.Elem})
			if needle.Type() != nil && needle.Type().Kind == TyRef && bty.Elem.Kind != TyRef {
				needle = fb.coerce(needle, needle.Type().Elem)
			}
			needle = fb.coerce(needle, bty.Elem)
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			idxVar := fb.newTemp(UsizeTy)
			fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			res := fb.newTemp(BoolTy)
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(false), Type: BoolTy})
			condBB, bodyBB, foundBB, stepBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			elP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: bty.Elem}), Type: bty.Elem}
			eq := fb.newTemp(BoolTy)
			fb.emitAssign(eq, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: elP}, Right: needle, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: eq}, Targets: []SwitchTarget{{Value: 1, Target: foundBB}}, Otherwise: stepBB})
			fb.cur = foundBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(true), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = stepBB
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "contains_key":
		if bty.Kind == TyHashMap && len(e.Args) == 1 {
			k := fb.lowerExpr(e.Args[0], keyHint(bty.Key))
			if k.Type() != nil && k.Type().Kind == TyRef && bty.Key.Kind != TyRef {
				k = fb.coerce(k, k.Type().Elem)
			}
			if bty.Key.Kind == TyString && k.Type() != nil && k.Type().Kind == TyStr {
				st := fb.newTemp(StringTy)
				fb.emitAssign(st, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{k}, Type: StringTy})
				k = Operand{Kind: OpCopy, Place: st}
			}
			k = fb.coerce(fb.wrapBorrowedKey(k, bty.Key), bty.Key)
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_contains_key", Elems: []Operand{{Kind: OpCopy, Place: refP}, k}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "borrow":
		if bty.Kind == TyRefCell && len(e.Args) == 0 {
			rt := &Type{Kind: TyRef, Elem: bty.Elem, Mut: false}
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_borrow", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if len(e.Args) == 0 {
			if bty.Kind == TyString && want != nil && want.Kind == TyStr {
				return fb.coerce(Operand{Kind: OpCopy, Place: base}, StrTy)
			}
			if bty.Kind == TyVec && want != nil && want.Kind == TySlice {
				refP := fb.refOfPlace(base, false)
				return fb.coerce(Operand{Kind: OpCopy, Place: refP}, &Type{Kind: TySlice, Elem: bty.Elem})
			}
			refP := fb.refOfPlace(base, false)
			return Operand{Kind: OpCopy, Place: refP}
		}

	case "borrow_mut":
		if bty.Kind == TyRefCell && len(e.Args) == 0 {
			rt := &Type{Kind: TyRef, Elem: bty.Elem, Mut: true}
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_borrow_mut", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if len(e.Args) == 0 {
			if bty.Kind == TyVec && want != nil && want.Kind == TySlice {
				refP := fb.refOfPlace(base, true)
				return fb.coerce(Operand{Kind: OpCopy, Place: refP}, &Type{Kind: TySlice, Elem: bty.Elem, Mut: true})
			}
			refP := fb.refOfPlace(base, true)
			return Operand{Kind: OpCopy, Place: refP}
		}

	case "set":
		if bty.Kind == TyCell && len(e.Args) == 1 {
			v := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_set", Elems: []Operand{{Kind: OpCopy, Place: refP}, v}, Type: UnitTy})
			return fb.unitOp()
		}

	case "exists":
		if bty.Kind == TyStr || bty.Kind == TyString {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "path_exists", Elems: []Operand{s}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "dedup":
		if bty.Kind == TyVec && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_dedup", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: UnitTy})
			return fb.unitOp()
		}

	case "dedup_by", "dedup_by_key":
		if bty.Kind == TyVec && len(e.Args) == 1 {
			fb.lowerDedupBy(base, bty, e)
			return fb.unitOp()
		}

	case "sort", "sort_unstable":
		if (bty.Kind == TyVec || bty.Kind == TySlice) && len(e.Args) == 0 {
			if !fb.l.builtinOrd(bty.Elem) {
				// User types: compare through their own `>` (PartialOrd impl,
				// derived or not), not the structural runtime order.
				fb.lowerInsertionSort(base, bty, func(a, b Place) Operand {
					return fb.lowerPlaceGreater(a, b, e.Pos)
				})
				return fb.unitOp()
			}
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_sort", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: UnitTy})
			return fb.unitOp()
		}

	case "sort_by_key", "sort_unstable_by_key", "sort_by_cached_key", "sort_by", "sort_unstable_by":
		if (bty.Kind == TyVec || bty.Kind == TySlice) && len(e.Args) == 1 {
			if cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); ok {
				byKey := strings.HasSuffix(e.Method, "_key")
				ordTy := fb.l.resolvePathType(&syntax.Path{Global: true, Segments: []syntax.PathSegment{{Name: "core"}, {Name: "cmp"}, {Name: "Ordering"}}}, fb.mod, nil, nil)
				if byKey || (ordTy != nil && ordTy.Kind == TyEnum) {
					fb.lowerInsertionSort(base, bty, func(a, b Place) Operand {
						refA, refB := fb.refOfPlace(a, false), fb.refOfPlace(b, false)
						if byKey {
							ka := fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: refA}}, nil)
							kb := fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: refB}}, ka.Type())
							kt := ka.Type()
							if kt == nil {
								fb.fail(e.Pos, "unsupported `%s` key type in MIR", e.Method)
								return fb.boolOp(false)
							}
							// `ka > kb` through the normal operator lowering (primitives, str, user PartialOrd).
							bindTemp := func(op Operand) string {
								p := fb.newTemp(kt)
								fb.emitAssign(p, Rvalue{Kind: RvUse, Left: fb.coerce(op, kt), Type: kt})
								name := fmt.Sprintf("__gr_sort_key_%d", p.Local)
								fb.bindName(name, p.Local)
								return name
							}
							fb.pushScope()
							na, nb := bindTemp(ka), bindTemp(kb)
							keyPath := func(n string) syntax.Expr {
								return &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: n}}}}
							}
							gt := fb.lowerExpr(&syntax.BinaryExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Op: ">", L: keyPath(na), R: keyPath(nb)}, BoolTy)
							fb.popScope()
							return gt
						}
						ord := fb.toPlace(fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: refA}, {Kind: OpCopy, Place: refB}}, ordTy))
						greater := fb.newTemp(ordTy)
						fb.emitAssign(greater, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: ordTy.Name, VariantIdx: 2, Type: ordTy})
						d1, d2 := fb.newTemp(I32Ty), fb.newTemp(I32Ty)
						fb.emitAssign(d1, Rvalue{Kind: RvDiscriminant, Place: ord, Type: I32Ty})
						fb.emitAssign(d2, Rvalue{Kind: RvDiscriminant, Place: greater, Type: I32Ty})
						gt := fb.newTemp(BoolTy)
						fb.emitAssign(gt, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: d1}, Right: Operand{Kind: OpCopy, Place: d2}, Type: BoolTy})
						return Operand{Kind: OpCopy, Place: gt}
					})
					return fb.unitOp()
				}
			}
		}

	case "reverse":
		if bty.Kind == TyVec || bty.Kind == TySlice {
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_reverse", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: UnitTy})
			return fb.unitOp()
		}
		if bty.Kind == TyArray && len(e.Args) == 0 {
			sl := fb.toPlace(fb.placeAsSlice(base, true))
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_reverse", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(sl, true)}}, Type: UnitTy})
			return fb.unitOp()
		}

	case "swap":
		if bty.Kind == TyAtomic && len(e.Args) == 2 {
			val := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			_ = fb.lowerExpr(e.Args[1], I32Ty)
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(bty.Elem)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "atomic_swap", Elems: []Operand{{Kind: OpCopy, Place: refP}, val}, Type: bty.Elem})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyArray && len(e.Args) == 2 {
			a := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			b := fb.coerce(fb.lowerExpr(e.Args[1], UsizeTy), UsizeTy)
			ap := fb.toPlace(a)
			bp := fb.toPlace(b)
			pa := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: ap.Local, Type: bty.Elem}), Type: bty.Elem}
			pb := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: bp.Local, Type: bty.Elem}), Type: bty.Elem}
			tmp := fb.newTemp(bty.Elem)
			fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: pa}, Type: bty.Elem})
			fb.emitAssign(pa, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: pb}, Type: bty.Elem})
			fb.emitAssign(pb, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: tmp}, Type: bty.Elem})
			return fb.unitOp()
		}
		if (bty.Kind == TyVec || bty.Kind == TySlice) && len(e.Args) == 2 {
			a := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			b := fb.coerce(fb.lowerExpr(e.Args[1], UsizeTy), UsizeTy)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_swap", Elems: []Operand{{Kind: OpCopy, Place: refP}, a, b}, Type: UnitTy})
			return fb.unitOp()
		}

	case "matches", "rmatches", "match_indices", "rmatch_indices":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			indices := e.Method == "match_indices" || e.Method == "rmatch_indices"
			elem := StrTy
			if indices {
				elem = &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, StrTy}}
			}
			vt := &Type{Kind: TyVec, Elem: elem}
			if isCharPredPattern(e.Args[0]) {
				v := fb.lowerStrPredTemplate(base, bty, charPredMatchExpr(e.Args[0], e.Pos, indices), vt)
				if e.Method[0] == 'r' {
					vp := fb.toPlace(v)
					fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_reverse", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(vp, true)}}, Type: UnitTy})
					return Operand{Kind: OpCopy, Place: vp}
				}
				return v
			}
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			pat := fb.lowerExpr(e.Args[0], nil)
			if pat.Type() == nil || pat.Type().Kind != TyChar {
				pat = fb.coerce(pat, StrTy)
			}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_" + e.Method, Elems: []Operand{s, pat}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "split_terminator", "rsplit_terminator":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			// split, then drop the trailing empty piece (reversed for the r- form).
			e2 := *e
			e2.Method = "split"
			if e.Method == "rsplit_terminator" {
				e2.Method = "rsplit"
			}
			op := fb.lowerStdMethod(recvPlace, &e2, want)
			vp := fb.toPlace(op)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "str_split_drop_empty_" + map[bool]string{true: "first", false: "last"}[e.Method == "rsplit_terminator"], Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(vp, true)}}, Type: UnitTy})
			return Operand{Kind: OpCopy, Place: vp}
		}

	case "split_inclusive":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 && !isCharPredPattern(e.Args[0]) {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			sP := fb.toPlace(s)
			pat := fb.lowerExpr(e.Args[0], nil)
			vt := &Type{Kind: TyVec, Elem: StrTy}
			tmp := fb.newTemp(vt)
			if pat.Type() != nil && pat.Type().Kind == TyChar {
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_split_char", Elems: []Operand{{Kind: OpCopy, Place: sP}, pat}, Type: vt})
			} else {
				pat = fb.coerce(pat, StrTy)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_split_str", Elems: []Operand{{Kind: OpCopy, Place: sP}, pat}, Type: vt})
			}
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "str_split_inclusive_fix", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(tmp, true)}, pat}, Type: UnitTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "split", "rsplit", "split_mut", "rsplit_mut", "splitn", "rsplitn":
		if (bty.Kind == TyStr || bty.Kind == TyString) && (e.Method == "split" || e.Method == "rsplit") && len(e.Args) == 1 && isCharPredPattern(e.Args[0]) {
			// `s.split(|c: char| ..)` / `s.split(['.', '-'])`: split where
			// the predicate holds, as a loop over char_indices.
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			sP := fb.toPlace(s)
			fb.pushScope()
			sID := fb.newLocal("__gr_split_s", StrTy, false)
			fb.emitAssign(Place{Local: sID, Type: StrTy}, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: sP}, Type: StrTy})
			fb.bindName("__gr_split_s", sID)
			v := fb.lowerExpr(charPredSplitExpr(e.Args[0], e.Pos), &Type{Kind: TyVec, Elem: StrTy})
			fb.popScope()
			if e.Method == "rsplit" {
				vp := fb.toPlace(v)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_reverse", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(vp, true)}}, Type: UnitTy})
				return Operand{Kind: OpCopy, Place: vp}
			}
			return v
		}
		if (bty.Kind == TyStr || bty.Kind == TyString) && (e.Method == "split" || e.Method == "rsplit") && len(e.Args) == 1 {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			pat := fb.lowerExpr(e.Args[0], nil)
			vt := &Type{Kind: TyVec, Elem: StrTy}
			tmp := fb.newTemp(vt)
			isChar := pat.Type() != nil && pat.Type().Kind == TyChar
			if !isChar {
				pat = fb.coerce(pat, StrTy)
			}
			switch {
			case e.Method == "rsplit":
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_rsplit_pat", Elems: []Operand{s, pat}, Type: vt})
			case isChar:
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_split_char", Elems: []Operand{s, pat}, Type: vt})
			default:
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_split_str", Elems: []Operand{s, pat}, Type: vt})
			}
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TyStr || bty.Kind == TyString) && (e.Method == "splitn" || e.Method == "rsplitn") && len(e.Args) == 2 {
			// Split fully, then fold the parts past n into the last one (a
			// view of the original string), as str::splitn / rsplitn do.
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			sP := fb.toPlace(s)
			n := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			pat := fb.lowerExpr(e.Args[1], nil)
			vt := &Type{Kind: TyVec, Elem: StrTy}
			tmp := fb.newTemp(vt)
			if pat.Type() != nil && pat.Type().Kind == TyChar {
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_split_char", Elems: []Operand{{Kind: OpCopy, Place: sP}, pat}, Type: vt})
			} else {
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_split_str", Elems: []Operand{{Kind: OpCopy, Place: sP}, fb.coerce(pat, StrTy)}, Type: vt})
			}
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "str_" + e.Method + "_fold", Elems: []Operand{{Kind: OpCopy, Place: sP}, {Kind: OpCopy, Place: fb.refOfPlace(tmp, true)}, n}, Type: UnitTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && (((e.Method == "split" || e.Method == "rsplit" || e.Method == "split_mut" || e.Method == "rsplit_mut") && len(e.Args) == 1) || (e.Method == "splitn" && len(e.Args) == 2)) {
			isSplitN := e.Method == "splitn"
			isRev := e.Method == "rsplit" || e.Method == "rsplit_mut"
			isMutSl := e.Method == "split_mut" || e.Method == "rsplit_mut"
			var maxParts Operand
			predArg := e.Args[0]
			if isSplitN {
				maxParts = fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
				predArg = e.Args[1]
			}
			elemTy := bty.Elem
			slTy := &Type{Kind: TySlice, Elem: elemTy, Mut: isMutSl}
			// Coerce base to a slice &[T] / &mut [T]
			var slPlace Place
			if bty.Kind == TySlice {
				slPlace = base
			} else {
				refP := fb.refOfPlace(base, isMutSl)
				slPlace = fb.toPlace(fb.coerce(Operand{Kind: OpCopy, Place: refP}, slTy))
			}
			vt := &Type{Kind: TyVec, Elem: slTy}
			outVec := fb.newTemp(vt)
			fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			doneBB := fb.newBlock()
			runBB := fb.newBlock()
			if isSplitN {
				isZero := fb.newTemp(BoolTy)
				fb.emitAssign(isZero, Rvalue{Kind: RvBinary, Op: "==", Left: maxParts, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: isZero}, Targets: []SwitchTarget{{Value: 1, Target: doneBB}}, Otherwise: runBB})
			} else {
				fb.terminate(Terminator{Kind: TermGoto, Target: runBB})
			}
			fb.cur = runBB
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: slPlace, Type: UsizeTy})
			startP := fb.newTemp(UsizeTy)
			fb.emitAssign(startP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			idxP := fb.newTemp(UsizeTy)
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			countP := fb.newTemp(UsizeTy)
			fb.emitAssign(countP, Rvalue{Kind: RvUse, Left: fb.intOp(1, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, matchBB, stepBB, afterLoopBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			inBounds := fb.newTemp(BoolTy)
			fb.emitAssign(inBounds, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			if isSplitN {
				checkCapBB := fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: inBounds}, Targets: []SwitchTarget{{Value: 1, Target: checkCapBB}}, Otherwise: afterLoopBB})
				fb.cur = checkCapBB
				canSplit := fb.newTemp(BoolTy)
				fb.emitAssign(canSplit, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: countP}, Right: maxParts, Type: BoolTy})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: canSplit}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: afterLoopBB})
			} else {
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: inBounds}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: afterLoopBB})
			}
			fb.cur = bodyBB
			elP := Place{Local: slPlace.Local, Projs: append(append([]Projection{}, slPlace.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: elemTy}), Type: elemTy}
			elRef := Operand{Kind: OpCopy, Place: fb.refOfPlace(elP, false)}
			var predRes Operand
			if cl, isCl := unwrapParens(predArg).(*syntax.ClosureExpr); isCl {
				predRes = fb.coerce(fb.lowerInlineClosureWithOps(cl, []Operand{elRef}, BoolTy), BoolTy)
			} else {
				fnVal := fb.lowerExpr(predArg, nil)
				predRes = fb.coerce(fb.lowerIndirectCallOps(fnVal, []Operand{elRef}, BoolTy, e.Pos), BoolTy)
			}
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: predRes, Targets: []SwitchTarget{{Value: 1, Target: matchBB}}, Otherwise: stepBB})
			fb.cur = matchBB
			subSl := fb.newTemp(slTy)
			fb.emitAssign(subSl, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_sub", Elems: []Operand{{Kind: OpCopy, Place: slPlace}, {Kind: OpCopy, Place: startP}, {Kind: OpCopy, Place: idxP}}, Type: slTy})
			vecRef := fb.refOfPlace(outVec, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: vecRef}, {Kind: OpCopy, Place: subSl}}, Type: UnitTy})
			nextStart := fb.newTemp(UsizeTy)
			fb.emitAssign(nextStart, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(startP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nextStart}, Type: UsizeTy})
			nextCnt := fb.newTemp(UsizeTy)
			fb.emitAssign(nextCnt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: countP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(countP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nextCnt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
			fb.cur = stepBB
			nextIdx := fb.newTemp(UsizeTy)
			fb.emitAssign(nextIdx, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nextIdx}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = afterLoopBB
			tailSl := fb.newTemp(slTy)
			fb.emitAssign(tailSl, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_sub", Elems: []Operand{{Kind: OpCopy, Place: slPlace}, {Kind: OpCopy, Place: startP}, {Kind: OpCopy, Place: lenP}}, Type: slTy})
			vecRef2 := fb.refOfPlace(outVec, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: vecRef2}, {Kind: OpCopy, Place: tailSl}}, Type: UnitTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
			fb.cur = doneBB
			if isRev {
				refOut := fb.refOfPlace(outVec, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_reverse", Elems: []Operand{{Kind: OpCopy, Place: refOut}}, Type: UnitTy})
			}
			return Operand{Kind: OpCopy, Place: outVec}
		}

	case "split_whitespace", "split_ascii_whitespace":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 0 {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			vt := &Type{Kind: TyVec, Elem: StrTy}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_" + e.Method, Elems: []Operand{s}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
	case "lines":
		if bty.Kind == TyStr || bty.Kind == TyString {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			vt := &Type{Kind: TyVec, Elem: StrTy}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_lines", Elems: []Operand{s}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "chars":
		if bty.Kind == TyStr || bty.Kind == TyString {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			vt := &Type{Kind: TyVec, Elem: CharTy}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_chars", Elems: []Operand{s}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "bytes":
		if bty.Kind == TyStr || bty.Kind == TyString {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			vt := &Type{Kind: TyVec, Elem: U8Ty}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_bytes", Elems: []Operand{s}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "char_indices":
		if bty.Kind == TyStr || bty.Kind == TyString {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			pairTy := &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, CharTy}}
			vt := &Type{Kind: TyVec, Elem: pairTy}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_char_indices", Elems: []Operand{s}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "split_once", "rsplit_once":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			if op, ok := fb.lowerSplitOnce(base, bty, e); ok {
				return op
			}
		}

	case "find", "rfind":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			// Closures and function paths (`char::is_whitespace`) are applied inline.
			isClosureArg := false
			switch pa := unwrapParens(e.Args[0]).(type) {
			case *syntax.ClosureExpr:
				isClosureArg = true
			case *syntax.PathExpr:
				isClosureArg = pa.Path != nil && len(pa.Path.Segments) >= 2
			}
			var pat Operand
			isFnArg := isClosureArg
			if !isClosureArg {
				pat = fb.lowerExpr(e.Args[0], nil)
				pt := pat.Type()
				isFnArg = pt != nil && (pt.Kind == TyFnPtr || (pt.Kind == TyStruct && fb.l.closureTypes[pt.Name] != nil))
			}
			if isFnArg {
				return fb.lowerStrFindPred(s, e, pat, isClosureArg)
			}
			ot := &Type{Kind: TyOption, Elem: UsizeTy}
			tmp := fb.newTemp(ot)
			if pat.Type() != nil && pat.Type().Kind == TyChar {
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_" + e.Method + "_char", Elems: []Operand{s, pat}, Type: ot})
			} else {
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_" + e.Method + "_str", Elems: []Operand{s, fb.coerce(pat, StrTy)}, Type: ot})
			}
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "is_char_boundary":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			idx := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_is_char_boundary", Elems: []Operand{s, idx}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "strip_prefix", "strip_suffix":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			pat := fb.lowerExpr(e.Args[0], nil)
			ot := &Type{Kind: TyOption, Elem: StrTy}
			tmp := fb.newTemp(ot)
			if pat.Type() != nil && pat.Type().Kind == TyChar {
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_" + e.Method + "_char", Elems: []Operand{s, pat}, Type: ot})
			} else {
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_" + e.Method, Elems: []Operand{s, fb.coerce(pat, StrTy)}, Type: ot})
			}
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 1 {
			slTy := &Type{Kind: TySlice, Elem: bty.Elem, Mut: bty.Mut}
			slOp := fb.placeAsSlice(base, bty.Mut)
			slP := fb.toPlace(slOp)
			patOp := fb.lowerExpr(e.Args[0], nil)
			patP := fb.derefPlaceIfRef(fb.toPlace(patOp))
			ot := &Type{Kind: TyOption, Elem: slTy}
			res := fb.newTemp(ot)
			sLen := fb.newTemp(UsizeTy)
			fb.emitAssign(sLen, Rvalue{Kind: RvLen, Place: slP, Type: UsizeTy})
			isSuffix := e.Method == "strip_suffix"
			if patP.Type != nil && (patP.Type.Kind == TySlice || patP.Type.Kind == TyVec || patP.Type.Kind == TyArray) {
				pLen := fb.newTemp(UsizeTy)
				fb.emitAssign(pLen, Rvalue{Kind: RvLen, Place: patP, Type: UsizeTy})
				okLen := fb.newTemp(BoolTy)
				fb.emitAssign(okLen, Rvalue{Kind: RvBinary, Op: ">=", Left: Operand{Kind: OpCopy, Place: sLen}, Right: Operand{Kind: OpCopy, Place: pLen}, Type: BoolTy})
				chkBB, condBB, bodyBB, stepBB, hitBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: okLen}, Targets: []SwitchTarget{{Value: 1, Target: chkBB}}, Otherwise: noneBB})
				fb.cur = chkBB
				off := fb.newTemp(UsizeTy)
				if isSuffix {
					fb.emitAssign(off, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: sLen}, Right: Operand{Kind: OpCopy, Place: pLen}, Type: UsizeTy})
				} else {
					fb.emitAssign(off, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				}
				idx := fb.newTemp(UsizeTy)
				fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = condBB
				lt := fb.newTemp(BoolTy)
				fb.emitAssign(lt, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idx}, Right: Operand{Kind: OpCopy, Place: pLen}, Type: BoolTy})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: lt}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: hitBB})
				fb.cur = bodyBB
				sIdx := fb.newTemp(UsizeTy)
				fb.emitAssign(sIdx, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: off}, Right: Operand{Kind: OpCopy, Place: idx}, Type: UsizeTy})
				se := Place{Local: slP.Local, Projs: append(append([]Projection{}, slP.Projs...), Projection{Kind: ProjIndex, IndexLocal: sIdx.Local, Type: bty.Elem}), Type: bty.Elem}
				pe := Place{Local: patP.Local, Projs: append(append([]Projection{}, patP.Projs...), Projection{Kind: ProjIndex, IndexLocal: idx.Local, Type: patP.Type.Elem}), Type: patP.Type.Elem}
				eq := fb.newTemp(BoolTy)
				fb.emitAssign(eq, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: se}, Right: fb.coerce(Operand{Kind: OpCopy, Place: pe}, bty.Elem), Type: BoolTy})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: eq}, Targets: []SwitchTarget{{Value: 1, Target: stepBB}}, Otherwise: noneBB})
				fb.cur = stepBB
				nIdx := fb.newTemp(UsizeTy)
				fb.emitAssign(nIdx, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
				fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nIdx}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = hitBB
				sub := fb.newTemp(slTy)
				if isSuffix {
					fb.emitAssign(sub, Rvalue{Kind: RvSlice, Place: slP, HasHi: true, Right: Operand{Kind: OpCopy, Place: off}, Type: slTy})
				} else {
					fb.emitAssign(sub, Rvalue{Kind: RvSlice, Place: slP, HasLo: true, Left: Operand{Kind: OpCopy, Place: pLen}, Type: slTy})
				}
				fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: sub}}, Type: ot})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
				fb.cur = noneBB
				fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
				fb.cur = joinBB
				return Operand{Kind: OpCopy, Place: res}
			}
			// Single-element pattern (`slice.strip_prefix(&elem)` / `slice.strip_suffix(&elem)`)
			hasAny := fb.newTemp(BoolTy)
			fb.emitAssign(hasAny, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: sLen}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			chkBB, hitBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hasAny}, Targets: []SwitchTarget{{Value: 1, Target: chkBB}}, Otherwise: noneBB})
			fb.cur = chkBB
			posIdx := fb.newTemp(UsizeTy)
			if isSuffix {
				fb.emitAssign(posIdx, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: sLen}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			} else {
				fb.emitAssign(posIdx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			}
			se := Place{Local: slP.Local, Projs: append(append([]Projection{}, slP.Projs...), Projection{Kind: ProjIndex, IndexLocal: posIdx.Local, Type: bty.Elem}), Type: bty.Elem}
			eq := fb.newTemp(BoolTy)
			fb.emitAssign(eq, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: se}, Right: fb.coerce(Operand{Kind: OpCopy, Place: patP}, bty.Elem), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: eq}, Targets: []SwitchTarget{{Value: 1, Target: hitBB}}, Otherwise: noneBB})
			fb.cur = hitBB
			sub := fb.newTemp(slTy)
			if isSuffix {
				fb.emitAssign(sub, Rvalue{Kind: RvSlice, Place: slP, HasHi: true, Right: Operand{Kind: OpCopy, Place: posIdx}, Type: slTy})
			} else {
				fb.emitAssign(sub, Rvalue{Kind: RvSlice, Place: slP, HasLo: true, Left: fb.intOp(1, UsizeTy), Type: slTy})
			}
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: sub}}, Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "starts_with", "ends_with":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			if cl, isCl := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); isCl {
				// `s.starts_with(|c| ...)` / `s.ends_with(|c| ...)`
				charsTy := &Type{Kind: TyVec, Elem: CharTy}
				charsP := fb.newTemp(charsTy)
				fb.emitAssign(charsP, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_chars", Elems: []Operand{s}, Type: charsTy})
				lenP := fb.newTemp(UsizeTy)
				fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: charsP, Type: UsizeTy})
				res := fb.newTemp(BoolTy)
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(false), Type: BoolTy})
				nonEmpty := fb.newTemp(BoolTy)
				fb.emitAssign(nonEmpty, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
				checkBB, exitBB := fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: nonEmpty}, Targets: []SwitchTarget{{Value: 1, Target: checkBB}}, Otherwise: exitBB})
				fb.cur = checkBB
				idxP := fb.newTemp(UsizeTy)
				if e.Method == "ends_with" {
					fb.emitAssign(idxP, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
				} else {
					fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				}
				chP := Place{Local: charsP.Local, Projs: []Projection{{Kind: ProjIndex, IndexLocal: idxP.Local, Type: CharTy}}, Type: CharTy}
				pred := fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: chP}}, BoolTy)
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(pred, BoolTy), Type: BoolTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
				fb.cur = exitBB
				return Operand{Kind: OpCopy, Place: res}
			}
			pat := fb.lowerExpr(e.Args[0], nil)
			if pat.Type() != nil && (pat.Type().Kind == TyFnPtr || (pat.Type().Kind == TyStruct && fb.l.closureTypes[pat.Type().Name] != nil)) {
				charsTy := &Type{Kind: TyVec, Elem: CharTy}
				charsP := fb.newTemp(charsTy)
				fb.emitAssign(charsP, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_chars", Elems: []Operand{s}, Type: charsTy})
				lenP := fb.newTemp(UsizeTy)
				fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: charsP, Type: UsizeTy})
				res := fb.newTemp(BoolTy)
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(false), Type: BoolTy})
				nonEmpty := fb.newTemp(BoolTy)
				fb.emitAssign(nonEmpty, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
				checkBB, exitBB := fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: nonEmpty}, Targets: []SwitchTarget{{Value: 1, Target: checkBB}}, Otherwise: exitBB})
				fb.cur = checkBB
				idxP := fb.newTemp(UsizeTy)
				if e.Method == "ends_with" {
					fb.emitAssign(idxP, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
				} else {
					fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				}
				chP := Place{Local: charsP.Local, Projs: []Projection{{Kind: ProjIndex, IndexLocal: idxP.Local, Type: CharTy}}, Type: CharTy}
				var pred Operand
				afterCallBB := fb.newBlock()
				if pat.Type().Kind == TyFnPtr {
					retT := fb.newTemp(BoolTy)
					patCopy := pat
					fb.terminate(Terminator{Kind: TermCall, Indirect: &patCopy, Args: []Operand{{Kind: OpCopy, Place: chP}}, Dest: &retT, Next: afterCallBB})
					fb.cur = afterCallBB
					pred = Operand{Kind: OpCopy, Place: retT}
				} else {
					ci := fb.l.closureTypes[pat.Type().Name]
					envP := fb.toPlace(pat)
					envRef := fb.refOfPlace(envP, true)
					retT := fb.newTemp(BoolTy)
					fb.terminate(Terminator{Kind: TermCall, Callee: ci.CallFn, Args: []Operand{{Kind: OpCopy, Place: envRef}, {Kind: OpCopy, Place: chP}}, Dest: &retT, Next: afterCallBB})
					fb.cur = afterCallBB
					pred = Operand{Kind: OpCopy, Place: retT}
				}
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(pred, BoolTy), Type: BoolTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
				fb.cur = exitBB
				return Operand{Kind: OpCopy, Place: res}
			}
			tmp := fb.newTemp(BoolTy)
			if pat.Type() != nil && pat.Type().Kind == TyChar {
				stmp := fb.newTemp(StringTy)
				fb.emitAssign(stmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
				refS := fb.refOfPlace(stmp, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push", Elems: []Operand{{Kind: OpCopy, Place: refS}, pat}, Type: UnitTy})
				pat = fb.coerce(Operand{Kind: OpCopy, Place: stmp}, StrTy)
			} else {
				pat = fb.coerce(pat, StrTy)
			}
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_" + e.Method, Elems: []Operand{s, pat}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 1 {
			slTy := &Type{Kind: TySlice, Elem: bty.Elem}
			needle := fb.coerce(fb.lowerExpr(e.Args[0], slTy), slTy)
			nPlace := fb.toPlace(needle)
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			nLenP := fb.newTemp(UsizeTy)
			fb.emitAssign(nLenP, Rvalue{Kind: RvLen, Place: nPlace, Type: UsizeTy})
			res := fb.newTemp(BoolTy)
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(false), Type: BoolTy})
			fits := fb.newTemp(BoolTy)
			fb.emitAssign(fits, Rvalue{Kind: RvBinary, Op: ">=", Left: Operand{Kind: OpCopy, Place: lenP}, Right: Operand{Kind: OpCopy, Place: nLenP}, Type: BoolTy})
			initBB, condBB, bodyBB, stepBB, okBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: fits}, Targets: []SwitchTarget{{Value: 1, Target: initBB}}, Otherwise: exitBB})
			fb.cur = initBB
			baseOff := fb.newTemp(UsizeTy)
			if e.Method == "ends_with" {
				fb.emitAssign(baseOff, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: Operand{Kind: OpCopy, Place: nLenP}, Type: UsizeTy})
			} else {
				fb.emitAssign(baseOff, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			}
			idxVar := fb.newTemp(UsizeTy)
			fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: nLenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: okBB})
			fb.cur = bodyBB
			bIdx := fb.newTemp(UsizeTy)
			fb.emitAssign(bIdx, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: baseOff}, Right: Operand{Kind: OpCopy, Place: idxVar}, Type: UsizeTy})
			elA := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: bIdx.Local, Type: bty.Elem}), Type: bty.Elem}
			elB := Place{Local: nPlace.Local, Projs: append(append([]Projection{}, nPlace.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: bty.Elem}), Type: bty.Elem}
			var eqOp Operand
			var eqFn *interp.FnDef
			var eqSt *Type
			var eqSub map[string]*Type
			if bty.Elem != nil && (bty.Elem.Kind == TyStruct || bty.Elem.Kind == TyEnum) {
				eqFn, eqSt, eqSub = fb.l.lookupTraitMethodMatching(bty.Elem, "PartialEq", "eq", []*Type{{Kind: TyRef, Elem: bty.Elem}}, nil)
			}
			if fn, st, sub := eqFn, eqSt, eqSub; fn != nil {
				rA := fb.refOfPlace(elA, false)
				rB := fb.refOfPlace(elB, false)
				eqOp = fb.emitUserCallOps(fn, st, sub, &Operand{Kind: OpCopy, Place: rA}, []Operand{{Kind: OpCopy, Place: rB}}, BoolTy, e.Pos)
			} else {
				eqT := fb.newTemp(BoolTy)
				fb.emitAssign(eqT, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: elA}, Right: Operand{Kind: OpCopy, Place: elB}, Type: BoolTy})
				eqOp = Operand{Kind: OpCopy, Place: eqT}
			}
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: eqOp, Targets: []SwitchTarget{{Value: 1, Target: stepBB}}, Otherwise: exitBB})
			fb.cur = stepBB
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = okBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.boolOp(true), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "is_nan", "is_infinite", "is_finite":
		if bty.IsFloat() && len(e.Args) == 0 {
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "float_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "classify":
		if bty.IsFloat() && len(e.Args) == 0 {
			var fpTD *interp.TypeDef
			if fb.l.cp.Std != nil {
				if nm, ok := fb.l.cp.Std.Root.Types["num"].(*interp.Module); ok {
					fpTD, _ = nm.Types["FpCategory"].(*interp.TypeDef)
				}
			}
			if fpTD != nil {
				fpTy := fb.l.instantiateTypeDef(fpTD, nil)
				tmp := fb.newTemp(fpTy)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "float_classify", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: fpTy})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}

	case "tan", "tanh":
		if bty.IsFloat() && len(e.Args) == 0 {
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "math_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "count_ones", "leading_zeros", "trailing_zeros", "count_zeros", "leading_ones", "trailing_ones":
		// Counted on the same-width unsigned value (so a negative signed value
		// is not sign-extended); the `_ones` / `count_zeros` forms count the
		// complement.
		if bty.IsInt() && len(e.Args) == 0 {
			ut := unsignedOf(bty)
			u := fb.newTemp(ut)
			fb.emitAssign(u, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: base}, CastTy: ut, Type: ut})
			intr := "int_" + e.Method
			switch e.Method {
			case "count_zeros", "leading_ones", "trailing_ones":
				inv := fb.newTemp(ut)
				fb.emitAssign(inv, Rvalue{Kind: RvUnary, Op: "!", Left: Operand{Kind: OpCopy, Place: u}, Type: ut})
				u = inv
				intr = map[string]string{"count_zeros": "int_count_ones", "leading_ones": "int_leading_zeros", "trailing_ones": "int_trailing_zeros"}[e.Method]
			}
			tmp := fb.newTemp(U32Ty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: u}}, Type: U32Ty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "reverse_bits", "swap_bytes", "to_le", "to_be", "from_le", "from_be":
		if bty.IsInt() && len(e.Args) == 0 {
			if e.Method == "to_le" || e.Method == "from_le" {
				return Operand{Kind: OpCopy, Place: base}
			}
			intr := "int_" + e.Method
			if e.Method == "to_be" || e.Method == "from_be" {
				intr = "int_swap_bytes"
			}
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "div_ceil":
		// Unsigned `a.div_ceil(b)`: the quotient, plus one when a remainder is
		// left (the signed form is unstable).
		if bty.IsUnsignedInt() && len(e.Args) == 1 {
			a := Operand{Kind: OpCopy, Place: base}
			b := fb.coerce(fb.lowerExpr(e.Args[0], bty), bty)
			q := fb.newTemp(bty)
			fb.emitAssign(q, Rvalue{Kind: RvBinary, Op: "/", Left: a, Right: b, Type: bty})
			r := fb.newTemp(bty)
			fb.emitAssign(r, Rvalue{Kind: RvBinary, Op: "%", Left: a, Right: b, Type: bty})
			nz := fb.newTemp(BoolTy)
			fb.emitAssign(nz, Rvalue{Kind: RvBinary, Op: "!=", Left: Operand{Kind: OpCopy, Place: r}, Right: fb.intOp(0, bty), Type: BoolTy})
			inc := fb.newTemp(bty)
			fb.emitAssign(inc, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: nz}, CastTy: bty, Type: bty})
			res := fb.newTemp(bty)
			fb.emitAssign(res, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: q}, Right: Operand{Kind: OpCopy, Place: inc}, Type: bty})
			return Operand{Kind: OpCopy, Place: res}
		}

	case "rem_euclid", "div_euclid", "abs_diff":
		if bty.IsNumeric() && len(e.Args) == 1 && !(e.Method == "abs_diff" && bty.IsFloat()) {
			rhs := fb.coerce(fb.lowerExpr(e.Args[0], bty), bty)
			rt := bty
			if e.Method == "abs_diff" {
				rt = unsignedOf(bty)
			}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "num_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}, rhs}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "fill_buf":
		// `impl BufRead for &[u8]`: the whole remaining slice.
		if bty.Kind == TySlice && bty.Elem != nil && bty.Elem.Kind == TyU8 && len(e.Args) == 0 {
			st := &Type{Kind: TySlice, Elem: U8Ty}
			rt := &Type{Kind: TyResult, Ok: st, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.coerce(Operand{Kind: OpCopy, Place: base}, st)}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "consume":
		// `<&[u8] as BufRead>::consume(n)`: advance past n bytes.
		if bty.Kind == TySlice && bty.Elem != nil && bty.Elem.Kind == TyU8 && len(e.Args) == 1 {
			amt := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvSlice, Place: base, Mut: bty.Mut, Left: amt, HasLo: true, Type: bty})
			fb.emitAssign(base, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: tmp}, Type: bty})
			return fb.unitOp()
		}

	case "is_terminal":
		if len(e.Args) == 0 {
			if op, ok := fb.lowerIsTerminal(base); ok {
				return op
			}
		}

	case "flush":
		if bty.Kind == TyTcpStream && len(e.Args) == 0 {
			rt := &Type{Kind: TyResult, Ok: UnitTy, Err: fb.l.ioErrTy()}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "stdout_flush", Type: UnitTy})
		rt := &Type{Kind: TyResult, Ok: UnitTy, Err: fb.l.ioErrTy()}
		tmp := fb.newTemp(rt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
		return Operand{Kind: OpCopy, Place: tmp}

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
		if (e.Method == "min" || e.Method == "max") && (bty.Kind == TyVec || bty.Kind == TySlice) && len(e.Args) == 0 &&
			fb.l.builtinOrd(bty.Elem) {
			// Iterator::max yields the last maximum, Iterator::min the first minimum.
			itemTy := bty.Elem
			if bty.Kind == TySlice {
				itemTy = &Type{Kind: TyRef, Elem: bty.Elem, Mut: bty.Mut}
			}
			ot := &Type{Kind: TyOption, Elem: itemTy}
			res := fb.newTemp(ot)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			bestIdx := fb.newTemp(UsizeTy)
			fb.emitAssign(bestIdx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			idxP := fb.newTemp(UsizeTy)
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(1, UsizeTy), Type: UsizeTy})
			elemAt := func(i Place) Place {
				return Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: i.Local, Type: bty.Elem}), Type: bty.Elem}
			}
			nonEmpty := fb.newTemp(BoolTy)
			fb.emitAssign(nonEmpty, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: lenP}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			condBB, bodyBB, takeBB, stepBB, doneBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: nonEmpty}, Targets: []SwitchTarget{{Value: 1, Target: condBB}}, Otherwise: exitBB})
			fb.cur = condBB
			more := fb.newTemp(BoolTy)
			fb.emitAssign(more, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: more}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: doneBB})
			fb.cur = bodyBB
			op := "<"
			if e.Method == "max" {
				op = ">="
			}
			better := fb.newTemp(BoolTy)
			fb.emitAssign(better, Rvalue{Kind: RvBinary, Op: op, Left: Operand{Kind: OpCopy, Place: elemAt(idxP)}, Right: Operand{Kind: OpCopy, Place: elemAt(bestIdx)}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: better}, Targets: []SwitchTarget{{Value: 1, Target: takeBB}}, Otherwise: stepBB})
			fb.cur = takeBB
			fb.emitAssign(bestIdx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: idxP}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
			fb.cur = stepBB
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = doneBB
			bestOp := Operand{Kind: OpCopy, Place: elemAt(bestIdx)}
			if bty.Kind == TySlice {
				bestOp = Operand{Kind: OpCopy, Place: fb.refOfPlace(elemAt(bestIdx), bty.Mut)}
			}
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{bestOp}, Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: res}
		}
		// `x.max(y)` with x: &u64 (Ord for &u64, rayon's `reduce_with(Ord::max)`
		// over references): the result is one of the references.
		if (e.Method == "min" || e.Method == "max") && len(e.Args) == 1 && recvPlace.Type != nil && recvPlace.Type.Kind == TyRef && bty.IsNumeric() {
			return fb.lowerOrdSelect(recvPlace, recvPlace.Type, e)
		}
		if bty.IsNumeric() && len(e.Args) == 1 {
			rhs := fb.coerce(fb.lowerExpr(e.Args[0], bty), bty)
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "math_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}, rhs}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (e.Method == "min" || e.Method == "max") && len(e.Args) == 1 && !bty.IsNumeric() {
			return fb.lowerOrdSelect(base, bty, e)
		}

	case "copysign", "atan2", "hypot":
		if bty.IsFloat() && len(e.Args) == 1 {
			rhs := fb.coerce(fb.lowerExpr(e.Args[0], bty), bty)
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "math_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}, rhs}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "clamp":
		if len(e.Args) == 2 {
			return fb.lowerOrdSelect(base, bty, e)
		}

	case "powi":
		if bty.IsFloat() && len(e.Args) == 1 {
			rhs := fb.coerce(fb.lowerExpr(e.Args[0], I32Ty), I32Ty)
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "math_powi", Elems: []Operand{{Kind: OpCopy, Place: base}, rhs}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "wrapping_mul", "wrapping_add", "wrapping_sub", "wrapping_add_signed", "wrapping_add_unsigned", "wrapping_shl", "wrapping_shr", "rotate_right", "rotate_left", "saturating_add", "saturating_sub", "saturating_mul":
		if bty.Kind == TyPtr && (e.Method == "wrapping_add" || e.Method == "wrapping_sub") && len(e.Args) == 1 {
			idx := fb.coerce(fb.lowerExpr(e.Args[0], IsizeTy), IsizeTy)
			op := "+"
			if e.Method == "wrapping_sub" {
				op = "-"
			}
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_wrapping_offset", Op: op, Elems: []Operand{{Kind: OpCopy, Place: base}, idx}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.IsInt() && len(e.Args) == 1 {
			rT := bty
			intr := "int_" + e.Method
			if e.Method == "rotate_right" || e.Method == "rotate_left" || e.Method == "wrapping_shl" || e.Method == "wrapping_shr" {
				rT = U32Ty
			} else if e.Method == "wrapping_add_signed" || e.Method == "wrapping_add_unsigned" {
				intr = "int_wrapping_add"
			}
			rhs := fb.coerce(fb.lowerExpr(e.Args[0], nil), rT)
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: base}, rhs}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "len_utf8", "len_utf16":
		if bty.Kind == TyChar && len(e.Args) == 0 {
			tmp := fb.newTemp(UsizeTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "char_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: UsizeTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "encode_utf8":
		if bty.Kind == TyChar && len(e.Args) == 1 {
			slTy := &Type{Kind: TySlice, Elem: U8Ty, Mut: true}
			buf := fb.coerce(fb.lowerExpr(e.Args[0], slTy), slTy)
			tmp := fb.newTemp(StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "char_encode_utf8", Elems: []Operand{{Kind: OpCopy, Place: base}, buf}, Type: StrTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "encode_utf16":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 0 {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			vt := &Type{Kind: TyVec, Elem: U16Ty}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_encode_utf16", Elems: []Operand{s}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyChar && len(e.Args) == 1 {
			slTy := &Type{Kind: TySlice, Elem: U16Ty, Mut: true}
			buf := fb.coerce(fb.lowerExpr(e.Args[0], slTy), slTy)
			tmp := fb.newTemp(slTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "char_encode_utf16", Elems: []Operand{{Kind: OpCopy, Place: base}, buf}, Type: slTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "escape_debug", "escape_default", "escape_unicode":
		if bty.Kind == TyChar && len(e.Args) == 0 {
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "char_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 0 {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_" + e.Method, Elems: []Operand{s}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "to_digit":
		if bty.Kind == TyChar && len(e.Args) == 1 {
			rad := fb.coerce(fb.lowerExpr(e.Args[0], U32Ty), U32Ty)
			ot := &Type{Kind: TyOption, Elem: U32Ty}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "char_to_digit", Elems: []Operand{{Kind: OpCopy, Place: base}, rad}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "is_digit":
		if bty.Kind == TyChar && len(e.Args) == 1 {
			rad := fb.coerce(fb.lowerExpr(e.Args[0], U32Ty), U32Ty)
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "char_is_digit", Elems: []Operand{{Kind: OpCopy, Place: base}, rad}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "cmp", "partial_cmp":
		if len(e.Args) == 1 && (bty.Kind == TyPtr || fb.l.builtinOrd(bty)) {
			ordTy := fb.l.resolvePathType(&syntax.Path{Global: true, Segments: []syntax.PathSegment{{Name: "core"}, {Name: "cmp"}, {Name: "Ordering"}}}, fb.mod, nil, nil)
			if ordTy == nil || ordTy.Kind != TyEnum {
				ordTy = I32Ty
			}
			aOp := Operand{Kind: OpCopy, Place: base}
			bP := fb.derefPlaceIfRef(fb.toPlace(fb.lowerExpr(e.Args[0], nil)))
			bOp := Operand{Kind: OpCopy, Place: bP}
			if bty.Kind == TyPtr {
				aU := fb.newTemp(UsizeTy)
				fb.emitAssign(aU, Rvalue{Kind: RvCast, Left: aOp, CastTy: UsizeTy, Type: UsizeTy})
				bU := fb.newTemp(UsizeTy)
				fb.emitAssign(bU, Rvalue{Kind: RvCast, Left: bOp, CastTy: UsizeTy, Type: UsizeTy})
				aOp = Operand{Kind: OpCopy, Place: aU}
				bOp = Operand{Kind: OpCopy, Place: bU}
			} else if bty.Kind == TyStr || bty.Kind == TyString {
				aOp = fb.coerce(aOp, StrTy)
				bOp = fb.coerce(bOp, StrTy)
			} else {
				bOp = fb.coerce(bOp, bty)
			}
			res := fb.newTemp(ordTy)
			ltBB, geBB, gtBB, eqBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			ltCmp := fb.newTemp(BoolTy)
			fb.emitAssign(ltCmp, Rvalue{Kind: RvBinary, Op: "<", Left: aOp, Right: bOp, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: ltCmp}, Targets: []SwitchTarget{{Value: 1, Target: ltBB}}, Otherwise: geBB})
			emitOrd := func(vidx int, disc int64) {
				if ordTy.Kind == TyEnum {
					fb.emitAssign(res, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: ordTy.Name, VariantIdx: vidx, Type: ordTy})
				} else {
					fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.intOp(disc, I32Ty), Type: I32Ty})
				}
			}
			fb.cur = ltBB
			emitOrd(0, -1)
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = geBB
			gtCmp := fb.newTemp(BoolTy)
			fb.emitAssign(gtCmp, Rvalue{Kind: RvBinary, Op: ">", Left: aOp, Right: bOp, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: gtCmp}, Targets: []SwitchTarget{{Value: 1, Target: gtBB}}, Otherwise: eqBB})
			fb.cur = gtBB
			emitOrd(2, 1)
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = eqBB
			if e.Method == "partial_cmp" {
				// Neither <, > nor == (a NaN somewhere): incomparable.
				optTy := &Type{Kind: TyOption, Elem: ordTy}
				opt := fb.newTemp(optTy)
				eqCmp := fb.newTemp(BoolTy)
				fb.emitAssign(eqCmp, Rvalue{Kind: RvBinary, Op: "==", Left: aOp, Right: bOp, Type: BoolTy})
				eqT, noneBB, doneBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: eqCmp}, Targets: []SwitchTarget{{Value: 1, Target: eqT}}, Otherwise: noneBB})
				fb.cur = noneBB
				fb.emitAssign(opt, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: optTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
				fb.cur = eqT
				emitOrd(1, 0)
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
				fb.cur = joinBB
				fb.emitAssign(opt, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: res}}, Type: optTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
				fb.cur = doneBB
				return Operand{Kind: OpCopy, Place: opt}
			}
			emitOrd(1, 0)
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}
		if len(e.Args) == 1 && bty.Kind == TyStruct {
			if op, ok := fb.lowerDerivedCmp(base, bty, e); ok {
				return op
			}
		}

	case "eq", "ne":
		// `a.eq(&b)` with no user `PartialEq` method (derived or builtin):
		// the `==` / `!=` comparison.
		if len(e.Args) == 1 && bty.Kind != TyPtr && bty.Kind != TyFnPtr && bty.Kind != TyDynTrait {
			aOp := Operand{Kind: OpCopy, Place: base}
			bOp := Operand{Kind: OpCopy, Place: fb.derefPlaceIfRef(fb.toPlace(fb.lowerExpr(e.Args[0], &Type{Kind: TyRef, Elem: bty})))}
			if bty.Kind == TyStr || bty.Kind == TyString {
				aOp = fb.coerce(aOp, StrTy)
				bOp = fb.coerce(bOp, StrTy)
			} else {
				bOp = fb.coerce(bOp, bty)
			}
			op := "=="
			if e.Method == "ne" {
				op = "!="
			}
			res := fb.newTemp(BoolTy)
			fb.emitAssign(res, Rvalue{Kind: RvBinary, Op: op, Left: aOp, Right: bOp, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: res}
		}

	case "make_ascii_lowercase", "make_ascii_uppercase":
		if len(e.Args) == 0 && (bty.Kind == TyStr || (bty.Kind == TySlice && bty.Elem != nil && bty.Elem.Kind == TyU8)) {
			// A `&mut str` / `&mut [u8]` view (`o.as_deref_mut()`, `&mut s[1..]`):
			// its bytes change in place.
			intr := "str_make_ascii_lowercase"
			if e.Method == "make_ascii_uppercase" {
				intr = "str_make_ascii_uppercase"
			}
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: UnitTy})
			return fb.unitOp()
		}
		if len(e.Args) == 0 && (bty.Kind == TyString || bty.Kind == TyU8 || bty.Kind == TyChar) {
			up := e.Method == "make_ascii_uppercase"
			if bty.Kind == TyString {
				intr := "str_to_ascii_lowercase"
				if up {
					intr = "str_to_ascii_uppercase"
				}
				conv := fb.newTemp(StringTy)
				fb.emitAssign(conv, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{fb.coerce(Operand{Kind: OpCopy, Place: base}, StrTy)}, Type: StringTy})
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_truncate", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, fb.intOp(0, UsizeTy)}, Type: UnitTy})
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, fb.coerce(Operand{Kind: OpCopy, Place: conv}, StrTy)}, Type: UnitTy})
				return fb.unitOp()
			}
			intr := "char_to_ascii_lowercase"
			if up {
				intr = "char_to_ascii_uppercase"
			}
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty})
			fb.emitAssign(base, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: tmp}, Type: bty})
			return fb.unitOp()
		}

	case "to_ascii_lowercase", "to_ascii_uppercase", "to_lowercase", "to_uppercase":
		if len(e.Args) == 0 {
			if bty.Kind == TyStr || bty.Kind == TyString {
				s := Operand{Kind: OpCopy, Place: base}
				if bty.Kind == TyString {
					s = fb.coerce(s, StrTy)
				}
				tmp := fb.newTemp(StringTy)
				intr := "str_to_ascii_lowercase"
				switch e.Method {
				case "to_ascii_uppercase":
					intr = "str_to_ascii_uppercase"
				case "to_uppercase":
					intr = "str_to_uppercase"
				case "to_lowercase":
					intr = "str_to_lowercase"
				}
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{s}, Type: StringTy})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			if bty.Kind == TyChar && (e.Method == "to_uppercase" || e.Method == "to_lowercase") {
				// `char::to_uppercase()` is an iterator of 1 to 3 chars (held
				// as a Vec<char>, like `chars()`).
				vt := &Type{Kind: TyVec, Elem: CharTy}
				tmp := fb.newTemp(vt)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "char_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: vt})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			if bty.Kind == TyU8 || bty.Kind == TyChar {
				tmp := fb.newTemp(bty)
				intr := "char_to_ascii_lowercase"
				if e.Method == "to_ascii_uppercase" {
					intr = "char_to_ascii_uppercase"
				}
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}

	case "is_ascii", "is_alphabetic", "is_alphanumeric", "is_numeric", "is_whitespace", "is_control",
		"is_ascii_alphabetic", "is_ascii_alphanumeric", "is_ascii_digit", "is_ascii_hexdigit", "is_ascii_whitespace",
		"is_ascii_octdigit", "is_ascii_punctuation", "is_ascii_graphic", "is_ascii_control",
		"is_uppercase", "is_lowercase", "is_ascii_uppercase", "is_ascii_lowercase":
		if e.Method == "is_ascii" && len(e.Args) == 0 && (bty.Kind == TyStr || bty.Kind == TyString || (bty.Kind == TySlice && bty.Elem != nil && bty.Elem.Kind == TyU8) || (bty.Kind == TyVec && bty.Elem != nil && bty.Elem.Kind == TyU8) || (bty.Kind == TyArray && bty.Elem != nil && bty.Elem.Kind == TyU8)) {
			var slOp Operand
			if bty.Kind == TyStr || bty.Kind == TyString {
				s := Operand{Kind: OpCopy, Place: base}
				if bty.Kind == TyString {
					s = fb.coerce(Operand{Kind: OpCopy, Place: fb.refOfPlace(base, false)}, StrTy)
				}
				st := &Type{Kind: TySlice, Elem: U8Ty}
				bt := fb.newTemp(st)
				fb.emitAssign(bt, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_as_bytes", Elems: []Operand{s}, Type: st})
				slOp = Operand{Kind: OpCopy, Place: bt}
			} else {
				slOp = fb.placeAsSlice(base, false)
			}
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "bytes_is_ascii", Elems: []Operand{slOp}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TyChar || bty.Kind == TyU8) && len(e.Args) == 0 {
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "char_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "get_unchecked", "get_unchecked_mut":
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 1 {
			if rng, ok := unwrapParens(e.Args[0]).(*syntax.RangeExpr); ok {
				return fb.lowerSlice(e.Recv, rng, e.Method == "get_unchecked_mut")
			}
			// `things.get_unchecked(range)` with a `Range<usize>` value
			// (zerovec's get_things_range): slice by its bounds.
			if lo, hi, incl, ok := fb.rangeValueBounds(e.Args[0]); ok {
				fb.pushScope()
				mk := func(op Operand) syntax.Expr {
					name := "__gr_rng_" + strconv.Itoa(len(fb.fn.Locals))
					t := fb.newTemp(UsizeTy)
					fb.emitAssign(t, Rvalue{Kind: RvUse, Left: fb.coerce(op, UsizeTy), Type: UsizeTy})
					fb.bindName(name, t.Local)
					return &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Path: &syntax.Path{Pos: e.Pos, Segments: []syntax.PathSegment{{Name: name, Pos: e.Pos}}}}
				}
				rng := &syntax.RangeExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Lo: mk(lo), Hi: mk(hi), Inclusive: incl}
				res := fb.lowerSlice(e.Recv, rng, e.Method == "get_unchecked_mut")
				fb.popScope()
				return res
			}
			idx := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			// ProjIndex takes a bare local: a field index (`self.index`) is copied out.
			idxP := fb.newTemp(UsizeTy)
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: idx, Type: UsizeTy})
			ep := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: bty.Elem}), Type: bty.Elem}
			refP := fb.refOfPlace(ep, e.Method == "get_unchecked_mut")
			return Operand{Kind: OpCopy, Place: refP}
		}

	case "ilog10", "ilog2", "checked_ilog10", "checked_ilog2":
		if bty.IsInt() && len(e.Args) == 0 {
			// rustc: the argument must be positive; ilog* panics, checked_ilog* is None.
			checked := strings.HasPrefix(e.Method, "checked_")
			intr := "int_" + strings.TrimPrefix(e.Method, "checked_")
			pos := fb.newTemp(BoolTy)
			fb.emitAssign(pos, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: base}, Right: fb.intOp(0, bty), Type: BoolTy})
			okBB, badBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: pos}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: badBB})
			resTy := U32Ty
			if checked {
				resTy = &Type{Kind: TyOption, Elem: U32Ty}
			}
			res := fb.newTemp(resTy)
			fb.cur = okBB
			lg := fb.newTemp(U32Ty)
			fb.emitAssign(lg, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: U32Ty})
			if checked {
				fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: lg}}, Type: resTy})
			} else {
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: lg}, Type: U32Ty})
			}
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = badBB
			if checked {
				fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: resTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			} else {
				fb.terminate(Terminator{Kind: TermPanic, PanicMsg: fb.strOp("argument of integer logarithm must be positive")})
			}
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "is_negative", "is_positive":
		if bty.IsInt() && len(e.Args) == 0 {
			op := "<"
			if e.Method == "is_positive" {
				op = ">"
			}
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvBinary, Op: op, Left: Operand{Kind: OpCopy, Place: base}, Right: fb.intOp(0, bty), Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "is_power_of_two":
		if bty.IsUnsignedInt() && len(e.Args) == 0 {
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_is_power_of_two", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "is_multiple_of":
		// `a.is_multiple_of(b)`: a % b == 0, and for b == 0 only a == 0.
		if bty.IsUnsignedInt() && len(e.Args) == 1 {
			b := fb.newTemp(bty)
			fb.emitAssign(b, Rvalue{Kind: RvUse, Left: fb.coerce(fb.lowerExpr(e.Args[0], bty), bty), Type: bty})
			res := fb.newTemp(BoolTy)
			zeroBB, modBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			isZero := fb.newTemp(BoolTy)
			fb.emitAssign(isZero, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: b}, Right: fb.intOp(0, bty), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: isZero}, Targets: []SwitchTarget{{Value: 1, Target: zeroBB}}, Otherwise: modBB})
			fb.cur = zeroBB
			fb.emitAssign(res, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: base}, Right: fb.intOp(0, bty), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = modBB
			rem := fb.newTemp(bty)
			fb.emitAssign(rem, Rvalue{Kind: RvBinary, Op: "%", Left: Operand{Kind: OpCopy, Place: base}, Right: Operand{Kind: OpCopy, Place: b}, Type: bty})
			fb.emitAssign(res, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: rem}, Right: fb.intOp(0, bty), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "next_power_of_two":
		if bty.IsUnsignedInt() && len(e.Args) == 0 {
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_next_power_of_two", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "checked_next_power_of_two":
		if bty.IsUnsignedInt() && len(e.Args) == 0 {
			ot := &Type{Kind: TyOption, Elem: bty}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_checked_next_power_of_two", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "to_bits":
		if bty.IsFloat() && len(e.Args) == 0 {
			intT := U64Ty
			if bty.Kind == TyF32 {
				intT = U32Ty
			}
			tmp := fb.newTemp(intT)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "float_to_bits", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: intT})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "to_int_unchecked":
		// In range (the caller's safety contract), the truncating cast.
		if bty.IsFloat() && len(e.Args) == 0 {
			var it *Type
			if e.Turbo != nil && len(e.Turbo.Args) == 1 && e.Turbo.Args[0].Type != nil {
				it = fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			} else if want != nil {
				it = want
			}
			if it != nil && it.IsInt() {
				tmp := fb.newTemp(it)
				fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: base}, CastTy: it, Type: it})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}

	case "is_sign_negative", "is_sign_positive":
		if bty.IsFloat() && len(e.Args) == 0 {
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "float_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "unsigned_abs":
		if bty.IsSignedInt() && len(e.Args) == 0 {
			ut := U64Ty
			switch bty.Kind {
			case TyI8:
				ut = U8Ty
			case TyI16:
				ut = U16Ty
			case TyI32:
				ut = U32Ty
			case TyI64:
				ut = U64Ty
			case TyI128:
				ut = U128Ty
			case TyIsize:
				ut = UsizeTy
			}
			tmp := fb.newTemp(ut)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_unsigned_abs", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: ut})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "wrapping_neg", "wrapping_abs":
		if bty.IsInt() && len(e.Args) == 0 {
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "checked_add", "checked_sub", "checked_mul", "checked_div", "checked_rem":
		if bty.IsInt() && len(e.Args) == 1 {
			rhs := fb.coerce(fb.lowerExpr(e.Args[0], bty), bty)
			ot := &Type{Kind: TyOption, Elem: bty}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}, rhs}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "checked_shl", "checked_shr":
		if bty.IsInt() && len(e.Args) == 1 {
			rhs := fb.coerce(fb.lowerExpr(e.Args[0], U32Ty), U32Ty)
			bits := int64(32)
			switch bty.Kind {
			case TyI8, TyU8:
				bits = 8
			case TyI16, TyU16:
				bits = 16
			case TyI32, TyU32:
				bits = 32
			case TyI64, TyU64, TyIsize, TyUsize:
				bits = 64
			case TyI128, TyU128:
				bits = 128
			}
			ot := &Type{Kind: TyOption, Elem: bty}
			res := fb.newTemp(ot)
			oob := fb.newTemp(BoolTy)
			fb.emitAssign(oob, Rvalue{Kind: RvBinary, Op: ">=", Left: rhs, Right: fb.intOp(bits, U32Ty), Type: BoolTy})
			noneBB, someBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: oob}, Targets: []SwitchTarget{{Value: 1, Target: noneBB}}, Otherwise: someBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = someBB
			op := "<<"
			if e.Method == "checked_shr" {
				op = ">>"
			}
			sh := fb.newTemp(bty)
			fb.emitAssign(sh, Rvalue{Kind: RvBinary, Op: op, Left: Operand{Kind: OpCopy, Place: base}, Right: rhs, Type: bty})
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: sh}}, Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "overflowing_add", "overflowing_sub", "overflowing_mul":
		if bty.IsInt() && len(e.Args) == 1 {
			rhs := fb.coerce(fb.lowerExpr(e.Args[0], bty), bty)
			tt := &Type{Kind: TyTuple, Elems: []*Type{bty, BoolTy}}
			tmp := fb.newTemp(tt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}, rhs}, Type: tt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "checked_neg", "checked_abs", "overflowing_neg", "overflowing_abs":
		if bty.IsInt() && len(e.Args) == 0 && (bty.IsSignedInt() || strings.HasSuffix(e.Method, "_neg")) {
			// Negation overflows for every nonzero unsigned value, and both
			// overflow for the signed minimum (the only nonzero value that is
			// its own negation).
			neg := fb.newTemp(bty)
			fb.emitAssign(neg, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_neg", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty})
			val := neg
			if strings.HasSuffix(e.Method, "_abs") {
				val = fb.newTemp(bty)
				fb.emitAssign(val, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_wrapping_abs", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty})
			}
			oob := fb.newTemp(BoolTy)
			fb.emitAssign(oob, Rvalue{Kind: RvBinary, Op: "!=", Left: Operand{Kind: OpCopy, Place: base}, Right: fb.intOp(0, bty), Type: BoolTy})
			if bty.IsSignedInt() {
				same := fb.newTemp(BoolTy)
				fb.emitAssign(same, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: neg}, Right: Operand{Kind: OpCopy, Place: base}, Type: BoolTy})
				fb.emitAssign(oob, Rvalue{Kind: RvBinary, Op: "&", Left: Operand{Kind: OpCopy, Place: oob}, Right: Operand{Kind: OpCopy, Place: same}, Type: BoolTy})
			}
			if strings.HasPrefix(e.Method, "overflowing_") {
				tt := &Type{Kind: TyTuple, Elems: []*Type{bty, BoolTy}}
				tmp := fb.newTemp(tt)
				fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: val}, {Kind: OpCopy, Place: oob}}, Type: tt})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			ot := &Type{Kind: TyOption, Elem: bty}
			res := fb.newTemp(ot)
			noneBB, someBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: oob}, Targets: []SwitchTarget{{Value: 1, Target: noneBB}}, Otherwise: someBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = someBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: val}}, Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "overflowing_shl", "overflowing_shr":
		if bty.IsInt() && len(e.Args) == 1 {
			// (x << (n mod bits), n >= bits)
			rhs := fb.coerce(fb.lowerExpr(e.Args[0], U32Ty), U32Ty)
			bits := int64(intTypeBits(bty))
			if bits == 0 {
				bits = 128
			}
			amt := fb.newTemp(U32Ty)
			fb.emitAssign(amt, Rvalue{Kind: RvBinary, Op: "&", Left: rhs, Right: fb.intOp(bits-1, U32Ty), Type: U32Ty})
			op := "<<"
			if e.Method == "overflowing_shr" {
				op = ">>"
			}
			sh := fb.newTemp(bty)
			fb.emitAssign(sh, Rvalue{Kind: RvBinary, Op: op, Left: Operand{Kind: OpCopy, Place: base}, Right: Operand{Kind: OpCopy, Place: amt}, Type: bty})
			oob := fb.newTemp(BoolTy)
			fb.emitAssign(oob, Rvalue{Kind: RvBinary, Op: ">=", Left: rhs, Right: fb.intOp(bits, U32Ty), Type: BoolTy})
			tt := &Type{Kind: TyTuple, Elems: []*Type{bty, BoolTy}}
			tmp := fb.newTemp(tt)
			fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: sh}, {Kind: OpCopy, Place: oob}}, Type: tt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "mul", "div", "rem", "bitand", "bitor", "bitxor", "shl", "shr":
		if op, ok := fb.lowerNumOpsMethod(base, bty, e); ok {
			return op
		}

	case "neg", "not":
		if (bty.IsNumeric() || (e.Method == "not" && bty.Kind == TyBool)) && len(e.Args) == 0 {
			op := "-"
			if e.Method == "not" {
				op = "!"
			}
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvUnary, Op: op, Left: Operand{Kind: OpCopy, Place: base}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "to_le_bytes", "to_be_bytes", "to_ne_bytes":
		if bty.IsNumeric() {
			n := int64(4)
			switch bty.Kind {
			case TyI8, TyU8:
				n = 1
			case TyI16, TyU16:
				n = 2
			case TyF64, TyI64, TyU64, TyIsize, TyUsize:
				n = 8
			case TyI128, TyU128:
				n = 16
			}
			at := &Type{Kind: TyArray, Elem: U8Ty, Len: n}
			tmp := fb.newTemp(at)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "num_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: at})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "to_vec":
		if (bty.Kind == TySlice || bty.Kind == TyArray || bty.Kind == TyVec) && len(e.Args) == 0 {
			vt := &Type{Kind: TyVec, Elem: bty.Elem}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			slOp := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyArray {
				slOp = fb.coerce(Operand{Kind: OpCopy, Place: fb.refOfPlace(base, false)}, &Type{Kind: TySlice, Elem: bty.Elem})
			} else if bty.Kind == TyVec {
				slOp = fb.coerce(Operand{Kind: OpCopy, Place: fb.refOfPlace(base, false)}, &Type{Kind: TySlice, Elem: bty.Elem})
			}
			// Loop elements and push
			slP := fb.toPlace(slOp)
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: slP, Type: UsizeTy})
			idxVar := fb.newTemp(UsizeTy)
			fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			elP := Place{Local: slP.Local, Projs: append(append([]Projection{}, slP.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: bty.Elem}), Type: bty.Elem}
			elOp := Operand{Kind: OpCopy, Place: elP}
			if fb.l.needsDeepClone(bty.Elem) {
				// `[String]::to_vec` clones each element (the slice keeps its own).
				cfn := fb.l.ensureCloneFn(bty.Elem)
				ct := fb.newTemp(bty.Elem)
				nextBB := fb.newBlock()
				fb.terminate(Terminator{Kind: TermCall, Callee: cfn, Args: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(elP, false)}}, Dest: &ct, Next: nextBB})
				fb.cur = nextBB
				elOp = Operand{Kind: OpCopy, Place: ct}
			}
			refV := fb.refOfPlace(tmp, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refV}, elOp}, Type: UnitTy})
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "as_ptr", "as_mut_ptr":
		isMut := e.Method == "as_mut_ptr"
		if bty.Kind == TyPtr && len(e.Args) == 0 {
			return Operand{Kind: OpCopy, Place: base}
		}
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 0 {
			pt := &Type{Kind: TyPtr, Elem: bty.Elem, Mut: isMut}
			refP := fb.refOfPlace(base, isMut)
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_as_ptr", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 0 {
			pt := &Type{Kind: TyPtr, Elem: U8Ty, Mut: isMut}
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_as_ptr", Elems: []Operand{s}, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		// A user smart pointer (allocator_api2's `Box<MaybeUninit<T>, A>`)
		// has no `as_mut_ptr` method: the call goes through its Deref target.
		// Only an erased MaybeUninit / ManuallyDrop (or a type without Deref)
		// takes the place's own address.
		if (bty.Kind == TyStruct || bty.Kind == TyEnum) && !bty.Uninit && !bty.NoDrop {
			if fn, _, _ := fb.l.lookupTraitMethod(bty, "Deref", "deref"); fn != nil {
				break
			}
		}
		if len(e.Args) == 0 {
			pt := &Type{Kind: TyPtr, Elem: bty, Mut: isMut}
			refP := fb.refOfPlace(base, isMut)
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: refP}, CastTy: pt, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "as_ptr_range", "as_mut_ptr_range":
		// `start..start.add(len)` as an `ops::Range<*const T>`.
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 0 && fb.l.cp.Std != nil {
			isMut := e.Method == "as_mut_ptr_range"
			opsMod, _ := fb.l.cp.Std.Root.Types["ops"].(*interp.Module)
			if opsMod == nil {
				break
			}
			td, _ := opsMod.Types["Range"].(*interp.TypeDef)
			if td == nil {
				break
			}
			pt := &Type{Kind: TyPtr, Elem: bty.Elem, Mut: isMut}
			start := fb.newTemp(pt)
			fb.emitAssign(start, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_as_ptr", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, isMut)}}, Type: pt})
			n := fb.newTemp(UsizeTy)
			fb.emitAssign(n, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			ni := fb.newTemp(IsizeTy)
			fb.emitAssign(ni, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: n}, CastTy: IsizeTy, Type: IsizeTy})
			end := fb.newTemp(pt)
			fb.emitAssign(end, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_offset", Op: "+", Elems: []Operand{{Kind: OpCopy, Place: start}, {Kind: OpCopy, Place: ni}}, Type: pt})
			rt := fb.l.instantiateTypeDef(td, []*Type{pt})
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: rt.Name, Elems: []Operand{{Kind: OpCopy, Place: start}, {Kind: OpCopy, Place: end}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "assume_init", "assume_init_read":
		if len(e.Args) == 0 {
			// The result is an owned T again: drop glue applies.
			ot := bty
			if bty.NoDrop || bty.Uninit {
				cp := *bty
				cp.NoDrop, cp.Uninit = false, false
				ot = &cp
			}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: base}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}
	case "assume_init_drop":
		// `MaybeUninit<T>` is erased to T (flagged Uninit/NoDrop): run T's
		// drop glue in place (crossbeam Injector / SegQueue / channel drops).
		if len(e.Args) == 0 {
			cp := *bty
			cp.NoDrop, cp.Uninit = false, false
			p := base
			p.Type = &cp
			fb.emitDropPlace(p)
			return fb.unitOp()
		}
	case "assume_init_ref", "assume_init_mut":
		if len(e.Args) == 0 {
			refP := fb.refOfPlace(base, e.Method == "assume_init_mut")
			return Operand{Kind: OpCopy, Place: refP}
		}

	case "is_poisoned", "clear_poison":
		if (bty.Kind == TyMutex || bty.Kind == TyRwLock) && len(e.Args) == 0 {
			return fb.lowerLockPoison(base, bty, e.Method)
		}
	case "lock":
		if bty.Kind == TyMutex && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, true)
			gt := &Type{Kind: TyMutexGuard, Elem: bty.Elem}
			rt := &Type{Kind: TyResult, Ok: gt, Err: fb.poisonErrTy(gt)}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "mutex_lock", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
	case "try_lock", "try_read", "try_write":
		// Non-blocking acquisition: Err (TryLockError::WouldBlock) when held.
		if (bty.Kind == TyMutex && e.Method == "try_lock" || bty.Kind == TyRwLock && e.Method != "try_lock") && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, true)
			gt := &Type{Kind: TyMutexGuard, Elem: bty.Elem}
			intr := "mutex_try_lock"
			if bty.Kind == TyRwLock {
				gt = &Type{Kind: TyRwGuard, Elem: bty.Elem, Mut: e.Method == "try_write"}
				intr = "rwlock_" + e.Method
			}
			rt := &Type{Kind: TyResult, Ok: gt, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "into_inner":
		if (bty.Kind == TyUnsafeCell || bty.Kind == TyRefCell || bty.Kind == TyCell || bty.Kind == TyAtomic) && len(e.Args) == 0 {
			tmp := fb.newTemp(bty.Elem)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_into_inner", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty.Elem})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TyMutex || bty.Kind == TyRwLock) && len(e.Args) == 0 {
			rt := &Type{Kind: TyResult, Ok: bty.Elem, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "lock_into_inner", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "load":
		if bty.Kind == TyAtomic && len(e.Args) == 1 {
			_ = fb.lowerExpr(e.Args[0], I32Ty)
			refP := fb.refOfPlace(base, false)
			tmp := fb.newTemp(bty.Elem)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "atomic_load", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: bty.Elem})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "store":
		if bty.Kind == TyAtomic && len(e.Args) == 2 {
			val := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			_ = fb.lowerExpr(e.Args[1], I32Ty)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "atomic_store", Elems: []Operand{{Kind: OpCopy, Place: refP}, val}, Type: UnitTy})
			return fb.unitOp()
		}

	case "fetch_add", "fetch_sub", "fetch_or", "fetch_and", "fetch_xor", "fetch_max", "fetch_min":
		if bty.Kind == TyAtomic && len(e.Args) == 2 {
			val := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			_ = fb.lowerExpr(e.Args[1], I32Ty)
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(bty.Elem)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "atomic_" + e.Method, Elems: []Operand{{Kind: OpCopy, Place: refP}, val}, Type: bty.Elem})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "compare_exchange", "compare_exchange_weak":
		if bty.Kind == TyAtomic && len(e.Args) == 4 {
			cur := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			nxt := fb.coerce(fb.lowerExpr(e.Args[1], bty.Elem), bty.Elem)
			_ = fb.lowerExpr(e.Args[2], I32Ty)
			_ = fb.lowerExpr(e.Args[3], I32Ty)
			refP := fb.refOfPlace(base, true)
			rt := &Type{Kind: TyResult, Ok: bty.Elem, Err: bty.Elem}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "atomic_cas", Elems: []Operand{{Kind: OpCopy, Place: refP}, cur, nxt}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "local_addr":
		if bty.Kind == TyTcpListener && len(e.Args) == 0 {
			rt := &Type{Kind: TyResult, Ok: StringTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "tcp_local_addr", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "accept":
		if bty.Kind == TyTcpListener && len(e.Args) == 0 {
			tt := &Type{Kind: TyTuple, Elems: []*Type{TcpStreamTy, StringTy}}
			rt := &Type{Kind: TyResult, Ok: tt, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "tcp_accept", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "read":
		if bty.Kind == TyRwLock && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, true)
			gt := &Type{Kind: TyRwGuard, Elem: bty.Elem, Mut: false}
			rt := &Type{Kind: TyResult, Ok: gt, Err: fb.poisonErrTy(gt)}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rwlock_read", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyTcpStream && len(e.Args) == 1 {
			buf := fb.coerce(fb.lowerExpr(e.Args[0], &Type{Kind: TySlice, Elem: U8Ty, Mut: true}), &Type{Kind: TySlice, Elem: U8Ty, Mut: true})
			rt := &Type{Kind: TyResult, Ok: UsizeTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "tcp_read", Elems: []Operand{{Kind: OpCopy, Place: base}, buf}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyPtr && len(e.Args) == 0 {
			tmp := fb.newTemp(bty.Elem)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_read", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty.Elem})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "write":
		if bty.Kind == TyRwLock && len(e.Args) == 0 {
			refP := fb.refOfPlace(base, true)
			gt := &Type{Kind: TyRwGuard, Elem: bty.Elem, Mut: true}
			rt := &Type{Kind: TyResult, Ok: gt, Err: fb.poisonErrTy(gt)}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rwlock_write", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyTcpStream && len(e.Args) == 1 {
			buf := fb.coerce(fb.lowerExpr(e.Args[0], &Type{Kind: TySlice, Elem: U8Ty}), &Type{Kind: TySlice, Elem: U8Ty})
			rt := &Type{Kind: TyResult, Ok: UsizeTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "tcp_write", Elems: []Operand{{Kind: OpCopy, Place: base}, buf}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyVec && bty.Elem != nil && bty.Elem.Kind == TyU8 && len(e.Args) == 1 {
			buf := fb.coerce(fb.lowerExpr(e.Args[0], &Type{Kind: TySlice, Elem: U8Ty}), &Type{Kind: TySlice, Elem: U8Ty})
			bufP := fb.toPlace(buf)
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_extend", Elems: []Operand{{Kind: OpCopy, Place: refP}, {Kind: OpCopy, Place: bufP}}, Type: UnitTy})
			n := fb.newTemp(UsizeTy)
			fb.emitAssign(n, Rvalue{Kind: RvLen, Place: bufP, Type: UsizeTy})
			rt := &Type{Kind: TyResult, Ok: UsizeTy, Err: fb.l.ioErrTy()}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: n}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyPtr && len(e.Args) == 1 {
			val := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			fb.markMoved(val)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_write", Elems: []Operand{{Kind: OpCopy, Place: base}, val}, Type: UnitTy})
			return fb.unitOp()
		}
		if len(e.Args) == 1 {
			// MaybeUninit::write(&mut self, val: T) -> &mut T
			val := fb.coerce(fb.lowerExpr(e.Args[0], bty), bty)
			fb.markMoved(val)
			fb.emitAssign(base, Rvalue{Kind: RvUse, Left: val, Type: bty})
			refP := fb.refOfPlace(base, true)
			return Operand{Kind: OpCopy, Place: refP}
		}

	case "write_unaligned", "write_volatile":
		if bty.Kind == TyPtr && len(e.Args) == 1 {
			val := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			fb.markMoved(val)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_write_unaligned", Elems: []Operand{{Kind: OpCopy, Place: base}, val}, Type: UnitTy})
			return fb.unitOp()
		}

	case "read_unaligned", "read_volatile":
		if bty.Kind == TyPtr && len(e.Args) == 0 {
			tmp := fb.newTemp(bty.Elem)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_read_unaligned", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty.Elem})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "write_bytes":
		if bty.Kind == TyPtr && len(e.Args) == 2 {
			val := fb.coerce(fb.lowerExpr(e.Args[0], U8Ty), U8Ty)
			cnt := fb.coerce(fb.lowerExpr(e.Args[1], UsizeTy), UsizeTy)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_write_bytes", Elems: []Operand{{Kind: OpCopy, Place: base}, val, cnt}, Type: UnitTy})
			return fb.unitOp()
		}

	case "copy_to", "copy_to_nonoverlapping", "copy_from", "copy_from_nonoverlapping":
		// `p.copy_to(dst, n)` is `ptr::copy(p, dst, n)`; `p.copy_from(src, n)`
		// is `ptr::copy(src, p, n)` (the `_nonoverlapping` forms likewise).
		if bty.Kind == TyPtr && len(e.Args) == 2 {
			self := Operand{Kind: OpCopy, Place: base}
			other := fb.coerce(fb.lowerExpr(e.Args[0], bty), &Type{Kind: TyPtr, Elem: bty.Elem, Mut: strings.HasPrefix(e.Method, "copy_to")})
			cnt := fb.coerce(fb.lowerExpr(e.Args[1], UsizeTy), UsizeTy)
			src, dst := self, other
			if strings.HasPrefix(e.Method, "copy_from") {
				src, dst = other, self
			}
			intr := "ptr_copy"
			if strings.HasSuffix(e.Method, "_nonoverlapping") {
				intr = "ptr_copy_nonoverlapping"
			}
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{src, dst, cnt}, Type: UnitTy})
			return fb.unitOp()
		}

	case "write_all":
		if (bty.Kind == TyStruct || bty.Kind == TyEnum) && len(e.Args) == 1 {
			if wa, _, _ := fb.l.lookupMethod(bty, "write_all"); wa == nil {
				byteSl := &Type{Kind: TySlice, Elem: U8Ty}
				if op, ok := fb.userWriteAll(base, bty, fb.coerce(fb.lowerExpr(e.Args[0], byteSl), byteSl)); ok {
					return op
				}
			}
		}
		if bty.Kind == TyTcpStream && len(e.Args) == 1 {
			buf := fb.coerce(fb.lowerExpr(e.Args[0], &Type{Kind: TySlice, Elem: U8Ty}), &Type{Kind: TySlice, Elem: U8Ty})
			rt := &Type{Kind: TyResult, Ok: UnitTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "tcp_write_all", Elems: []Operand{{Kind: OpCopy, Place: base}, buf}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyVec && bty.Elem != nil && bty.Elem.Kind == TyU8 && len(e.Args) == 1 {
			buf := fb.coerce(fb.lowerExpr(e.Args[0], &Type{Kind: TySlice, Elem: U8Ty}), &Type{Kind: TySlice, Elem: U8Ty})
			refP := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_extend", Elems: []Operand{{Kind: OpCopy, Place: refP}, buf}, Type: UnitTy})
			rt := &Type{Kind: TyResult, Ok: UnitTy, Err: fb.l.ioErrTy()}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TyStruct || bty.Kind == TyEnum) && len(e.Args) == 1 {
			if wfn, wst, wsub := fb.l.lookupMethod(bty, "write"); wfn != nil {
				selfArg := Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}
				wRes := fb.emitUserCall(wfn, wst, wsub, &selfArg, e.Args, nil, e.Pos)
				errTy := fb.l.ioErrTy()
				if wRes.Type() != nil && wRes.Type().Kind == TyResult && wRes.Type().Err != nil {
					errTy = wRes.Type().Err
				}
				rt := &Type{Kind: TyResult, Ok: UnitTy, Err: errTy}
				out := fb.newTemp(rt)
				if wRes.Type() != nil && wRes.Type().Kind == TyResult {
					wP := fb.toPlace(wRes)
					disc := fb.newTemp(I32Ty)
					fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: wP, Type: I32Ty})
					okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
					fb.cur = okBB
					fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
					fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
					fb.cur = errBB
					errF := Place{Local: wP.Local, Projs: append(append([]Projection{}, wP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: errTy}), Type: errTy}
					fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{{Kind: OpCopy, Place: errF}}, Type: rt})
					fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
					fb.cur = joinBB
					return Operand{Kind: OpCopy, Place: out}
				}
				fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
				return Operand{Kind: OpCopy, Place: out}
			}
		}

	case "shutdown":
		if bty.Kind == TyTcpStream && len(e.Args) == 1 {
			how := fb.coerce(fb.lowerExpr(e.Args[0], I32Ty), I32Ty)
			rt := &Type{Kind: TyResult, Ok: UnitTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "tcp_shutdown", Elems: []Operand{{Kind: OpCopy, Place: base}, how}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "add", "sub", "offset", "wrapping_offset":
		if op, ok := fb.lowerNumOpsMethod(base, bty, e); ok {
			return op
		}
		if bty.Kind == TyPtr && len(e.Args) == 1 {
			idx := fb.coerce(fb.lowerExpr(e.Args[0], IsizeTy), IsizeTy)
			op := "+"
			if e.Method == "sub" || e.Method == "wrapping_sub" {
				op = "-"
			}
			tmp := fb.newTemp(bty)
			intr := "ptr_offset"
			if e.Method == "wrapping_offset" {
				intr = "ptr_wrapping_offset"
			}
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Op: op, Elems: []Operand{{Kind: OpCopy, Place: base}, idx}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "offset_from", "offset_from_unsigned", "sub_ptr":
		if bty.Kind == TyPtr && len(e.Args) == 1 {
			other := fb.coerce(fb.lowerExpr(e.Args[0], bty), bty)
			rt := IsizeTy
			if e.Method != "offset_from" {
				rt = UsizeTy
			}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_offset_from", Elems: []Operand{{Kind: OpCopy, Place: base}, other}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "byte_add", "byte_sub", "byte_offset", "wrapping_byte_add", "wrapping_byte_sub", "wrapping_byte_offset":
		if bty.Kind == TyPtr && len(e.Args) == 1 {
			idx := fb.coerce(fb.lowerExpr(e.Args[0], IsizeTy), IsizeTy)
			op := "+"
			if e.Method == "byte_sub" || e.Method == "wrapping_byte_sub" {
				op = "-"
			}
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_byte_offset", Op: op, Elems: []Operand{{Kind: OpCopy, Place: base}, idx}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "cast":
		isFat := bty.Kind == TyStr || bty.Kind == TySlice && bty.FatPtr
		if (bty.Kind == TyPtr || isFat) && len(e.Args) == 0 {
			et := U8Ty
			if e.Turbo != nil && len(e.Turbo.Args) > 0 && e.Turbo.Args[0].Type != nil {
				et = fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
			} else if want != nil && want.Kind == TyPtr && want.Elem != nil {
				et = want.Elem
			} else if it := fb.l.inferredExpr(fb.def, e, fb.tyArgs); it != nil && it.Kind == TyPtr && it.Elem != nil {
				// `NonNull::new_unchecked(ptr.cast().as_ptr())` stored in a
				// `NonNull<T>` field (allocator_api2's RawVec): the checker
				// fixed U from that later use.
				et = it.Elem
			}
			src := Operand{Kind: OpCopy, Place: base}
			if isFat {
				// `NonNull<str>::cast::<U>()` / `*const [T] as *const U`:
				// the data pointer, without the length.
				var dp *Type
				if bty.Kind == TyStr {
					dp = &Type{Kind: TyPtr, Elem: U8Ty}
					d := fb.newTemp(dp)
					fb.emitAssign(d, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_as_ptr", Elems: []Operand{src}, Type: dp})
					src = Operand{Kind: OpCopy, Place: d}
				} else {
					dp = &Type{Kind: TyPtr, Elem: bty.Elem, Mut: bty.Mut}
					d := fb.newTemp(dp)
					fb.emitAssign(d, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_as_ptr", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, bty.Mut)}}, Type: dp})
					src = Operand{Kind: OpCopy, Place: d}
				}
			}
			pt := &Type{Kind: TyPtr, Elem: et, Mut: bty.Mut}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: src, CastTy: pt, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "addr", "expose_provenance":
		// `p.addr()`: the pointer's address as usize.
		if (bty.Kind == TyPtr || bty.Kind == TyFnPtr) && len(e.Args) == 0 {
			tmp := fb.newTemp(UsizeTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: base}, CastTy: UsizeTy, Type: UsizeTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "cast_mut", "cast_const":
		// `*const T` <-> `*mut T`: the same address, other mutability.
		if bty.Kind == TyPtr && len(e.Args) == 0 {
			pt := &Type{Kind: TyPtr, Elem: bty.Elem, Mut: e.Method == "cast_mut"}
			tmp := fb.newTemp(pt)
			fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: base}, CastTy: pt, Type: pt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "is_null":
		if bty.Kind == TyPtr && len(e.Args) == 0 {
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_is_null", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "align_offset", "is_aligned":
		// Raw-pointer alignment queries, in units of the pointee (`T`).
		if bty.Kind == TyPtr && bty.Elem != nil && len(e.Args) == map[string]int{"align_offset": 1, "is_aligned": 0}[e.Method] {
			elems := []Operand{{Kind: OpCopy, Place: base}}
			if len(e.Args) == 1 {
				elems = append(elems, fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy))
			}
			rt := BoolTy
			if e.Method == "align_offset" {
				rt = UsizeTy
			}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "ptr_" + e.Method, Elems: elems, TyArgs: []*Type{bty.Elem}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "split_at", "split_at_mut", "split_at_unchecked", "split_at_mut_unchecked", "split_at_checked", "split_at_mut_checked":
		isMut := strings.Contains(e.Method, "_mut")
		checked := strings.HasSuffix(e.Method, "_checked")
		isStr := bty.Kind == TyStr || bty.Kind == TyString
		isSl := bty.Kind == TySlice || bty.Kind == TyArray || bty.Kind == TyVec
		if (isStr || isSl) && len(e.Args) == 1 {
			mid := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			var s Operand
			var tt *Type
			if isStr {
				s = Operand{Kind: OpCopy, Place: base}
				if bty.Kind == TyString {
					s = fb.coerce(s, StrTy)
				}
				tt = &Type{Kind: TyTuple, Elems: []*Type{StrTy, StrTy}}
			} else {
				st := &Type{Kind: TySlice, Elem: bty.Elem, Mut: isMut}
				tt = &Type{Kind: TyTuple, Elems: []*Type{st, st}}
			}
			split := func() Operand {
				tmp := fb.newTemp(tt)
				if isStr {
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_split_at", Elems: []Operand{s, mid}, Type: tt})
					return Operand{Kind: OpCopy, Place: tmp}
				}
				st := tt.Elems[0]
				sl1 := fb.newTemp(st)
				fb.emitAssign(sl1, Rvalue{Kind: RvSlice, Place: base, Mut: isMut, HasHi: true, Right: mid, Type: st})
				sl2 := fb.newTemp(st)
				fb.emitAssign(sl2, Rvalue{Kind: RvSlice, Place: base, Mut: isMut, HasLo: true, Left: mid, Type: st})
				fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: sl1}, {Kind: OpCopy, Place: sl2}}, Type: tt})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			if !checked {
				return split()
			}
			// `split_at_checked`: None unless mid is within bounds (and on a
			// char boundary for str).
			ok := fb.newTemp(BoolTy)
			if isStr {
				fb.emitAssign(ok, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_is_char_boundary", Elems: []Operand{s, mid}, Type: BoolTy})
			} else {
				lenP := fb.newTemp(UsizeTy)
				fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
				fb.emitAssign(ok, Rvalue{Kind: RvBinary, Op: "<=", Left: mid, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			}
			ot := &Type{Kind: TyOption, Elem: tt}
			res := fb.newTemp(ot)
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: ok}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{split()}, Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "as_pin_mut", "as_pin_ref":
		// `Pin<&mut Option<T>>::as_pin_mut` -> Option<Pin<&mut T>>: MIR's Pin is
		// its pointer, so a receiver already reborrowed by Option's own
		// `as_mut()` (Option<&mut T>, tokio's Sleep) is the result itself.
		if bty.Kind == TyOption && len(e.Args) == 0 {
			if bty.Elem != nil && bty.Elem.Kind == TyRef {
				return Operand{Kind: OpCopy, Place: base}
			}
			isMut := e.Method == "as_pin_mut"
			ot := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: bty.Elem, Mut: isMut}}
			refP := fb.refOfPlace(base, isMut)
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_as_ref", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "as_mut":
		if bty.Kind == TyPtr && bty.RawPtr && len(e.Args) == 0 {
			return fb.lowerRawPtrAsRef(base, true)
		}
		if bty.Kind == TyPtr && len(e.Args) == 0 {
			dp := fb.derefPlace(base)
			return Operand{Kind: OpCopy, Place: fb.refOfPlace(dp, true)}
		}
		if bty.Kind == TyOption && len(e.Args) == 0 {
			ot := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: bty.Elem, Mut: true}}
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_as_ref", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TyArray || bty.Kind == TyVec) && len(e.Args) == 0 {
			st := &Type{Kind: TySlice, Elem: bty.Elem, Mut: true}
			refP := fb.refOfPlace(base, true)
			return fb.coerce(Operand{Kind: OpCopy, Place: refP}, st)
		}
		if bty.Kind == TySlice && len(e.Args) == 0 {
			return Operand{Kind: OpCopy, Place: base}
		}

	case "unwrap_err", "expect_err":
		if bty.Kind == TyResult {
			if e.Method == "expect_err" && len(e.Args) == 1 {
				_ = fb.lowerExpr(e.Args[0], StrTy)
			}
			tmp := fb.newTemp(bty.Err)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_unwrap_err", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty.Err})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "unwrap_or_else":
		if (bty.Kind == TyOption || bty.Kind == TyResult) && len(e.Args) == 1 {
			outTy := bty.Elem
			if bty.Kind == TyResult {
				outTy = bty.Ok
			}
			res := fb.newTemp(outTy)
			cond := fb.newTemp(BoolTy)
			intr := "option_is_some"
			if bty.Kind == TyResult {
				intr = "result_is_ok"
			}
			refP := fb.refOfPlace(base, false)
			fb.emitAssign(cond, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: BoolTy})
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cond}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			uIntr := "option_unwrap"
			if bty.Kind == TyResult {
				uIntr = "result_unwrap"
			}
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: uIntr, Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: outTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			var fallback Operand
			if cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); ok {
				if bty.Kind == TyResult && len(cl.Params) == 1 {
					errVal := fb.newTemp(bty.Err)
					fb.emitAssign(errVal, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_unwrap_err", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty.Err})
					fallback = fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: errVal}}, outTy)
				} else {
					fallback = fb.lowerInlineClosureWithOps(cl, nil, outTy)
				}
			} else if pe, isPath := unwrapParens(e.Args[0]).(*syntax.PathExpr); isPath && bty.Kind == TyResult && pe.Path != nil && len(pe.Path.Segments) > 1 {
				// `.unwrap_or_else(PoisonError::into_inner)`: a direct call on the
				// error, so the generic impl is instantiated from its type.
				errVal := fb.newTemp(bty.Err)
				fb.emitAssign(errVal, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_unwrap_err", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty.Err})
				fallback = fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: errVal}, outTy, e.Pos)
			} else if pe, isPath := unwrapParens(e.Args[0]).(*syntax.PathExpr); isPath && bty.Kind == TyOption && pe.Path != nil && len(pe.Path.Segments) > 1 {
				// `.unwrap_or_else(Vec::new)` (clap's derived getters): a direct
				// call of the path, typed by the payload.
				fallback = fb.lowerCall(&syntax.CallExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Fn: e.Args[0]}, outTy)
			} else {
				callee := fb.lowerExpr(e.Args[0], nil)
				if bty.Kind == TyResult {
					errVal := fb.newTemp(bty.Err)
					fb.emitAssign(errVal, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_unwrap_err", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty.Err})
					fallback = fb.lowerIndirectCallOps(callee, []Operand{{Kind: OpCopy, Place: errVal}}, outTy, e.Pos)
				} else {
					fallback = fb.lowerIndirectCall(callee, nil, outTy, e.Pos)
				}
			}
			if !fb.isTerminated() {
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(fallback, outTy), Type: outTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			}
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "unwrap_or_default":
		if (bty.Kind == TyOption || bty.Kind == TyResult) && len(e.Args) == 0 {
			outTy := bty.Elem
			if bty.Kind == TyResult {
				outTy = bty.Ok
			}
			def := fb.lowerDefaultValue(outTy, e.Pos)
			intr := "option_unwrap_or"
			if bty.Kind == TyResult {
				intr = "result_unwrap_or"
			}
			tmp := fb.newTemp(outTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: base}, def}, Type: outTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "and_then":
		if bty.Kind == TyOption && len(e.Args) == 1 {
			outTy := want
			if outTy == nil || outTy.Kind != TyOption {
				outTy = bty
			}
			res := fb.newTemp(outTy)
			cond := fb.newTemp(BoolTy)
			refP := fb.refOfPlace(base, false)
			fb.emitAssign(cond, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_is_some", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: BoolTy})
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cond}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			val := fb.newTemp(bty.Elem)
			fb.emitAssign(val, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_unwrap", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty.Elem})
			var mapped Operand
			if cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); ok {
				mapped = fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: val}}, outTy)
			} else {
				mapped = fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: val}, outTy, e.Pos)
			}
			if mapped.Type() != nil && mapped.Type().Kind == TyOption && !TypeEq(res.Type, mapped.Type()) {
				res.Type = mapped.Type()
				fb.fn.Locals[res.Local].Type = mapped.Type()
			}
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(mapped, res.Type), Type: res.Type})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: res.Type})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}
		if bty.Kind == TyResult && len(e.Args) == 1 {
			outTy := want
			if outTy == nil || outTy.Kind != TyResult {
				outTy = nil
			}
			okF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: bty.Ok}), Type: bty.Ok}
			errF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: bty.Err}), Type: bty.Err}
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
			fb.cur = okBB
			val := fb.newTemp(bty.Ok)
			fb.emitAssign(val, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: okF}, Type: bty.Ok})
			fb.markMoved(Operand{Kind: OpCopy, Place: base})
			var mapped Operand
			if cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); ok {
				mapped = fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: val}}, outTy)
			} else {
				mapped = fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: val}, outTy, e.Pos)
			}
			if outTy == nil {
				outTy = mapped.Type()
				if outTy == nil || outTy.Kind != TyResult {
					outTy = &Type{Kind: TyResult, Ok: UnitTy, Err: bty.Err}
				}
			}
			res := fb.newTemp(outTy)
			if !fb.termSet(fb.cur) {
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(mapped, outTy), Type: outTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			}
			fb.cur = errBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{fb.coerce(Operand{Kind: OpCopy, Place: errF}, outTy.Err)}, Type: outTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "then_some":
		if bty.Kind == TyBool && len(e.Args) == 1 {
			var ew *Type
			if want != nil && want.Kind == TyOption {
				ew = want.Elem
			}
			v := fb.lowerExpr(e.Args[0], ew)
			if ew != nil {
				v = fb.coerce(v, ew)
			}
			ot := &Type{Kind: TyOption, Elem: v.Type()}
			res := fb.newTemp(ot)
			trueBB, falseBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: base}, Targets: []SwitchTarget{{Value: 1, Target: trueBB}}, Otherwise: falseBB})
			fb.cur = trueBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{v}, Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = falseBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "then":
		if bty.Kind == TyBool && len(e.Args) == 1 {
			var ew *Type
			if want != nil && want.Kind == TyOption {
				ew = want.Elem
			}
			trueBB, falseBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: base}, Targets: []SwitchTarget{{Value: 1, Target: trueBB}}, Otherwise: falseBB})
			fb.cur = trueBB
			var v Operand
			if cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); ok {
				v = fb.lowerInlineClosureWithOps(cl, nil, ew)
			} else {
				callee := fb.lowerExpr(e.Args[0], nil)
				v = fb.lowerIndirectCall(callee, nil, ew, e.Pos)
			}
			if ew != nil {
				v = fb.coerce(v, ew)
			}
			ot := &Type{Kind: TyOption, Elem: v.Type()}
			res := fb.newTemp(ot)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{v}, Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = falseBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "or_else":
		if bty.Kind == TyOption && len(e.Args) == 1 {
			res := fb.newTemp(bty)
			cond := fb.newTemp(BoolTy)
			refP := fb.refOfPlace(base, false)
			fb.emitAssign(cond, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_is_some", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: BoolTy})
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cond}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: base}, Type: bty})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			var alt Operand
			if cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); ok {
				alt = fb.lowerInlineClosureWithOps(cl, nil, bty)
			} else {
				callee := fb.lowerExpr(e.Args[0], nil)
				alt = fb.lowerIndirectCall(callee, nil, bty, e.Pos)
			}
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(alt, bty), Type: bty})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}
		if bty.Kind == TyResult && len(e.Args) == 1 {
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
			fb.cur = errBB
			errV := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: bty.Err}), Type: bty.Err}
			// The closure returns a Result over the same Ok type: a wanted
			// Option (from a later `.expect(..)`, which both have) is no hint.
			cw := want
			if cw != nil && cw.Kind != TyResult {
				cw = nil
			}
			var alt Operand
			if cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); ok {
				alt = fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: errV}}, cw)
			} else {
				alt = fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: errV}, cw, e.Pos)
			}
			outTy := alt.Type()
			if outTy == nil || outTy.Kind != TyResult {
				outTy = bty
			}
			res := fb.newTemp(outTy)
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.coerce(alt, outTy), Type: outTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = okBB
			okV := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: bty.Ok}), Type: bty.Ok}
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: okV}}, Type: outTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "and", "xor":
		// `a.and(b)`: b when a is Some (a's payload drops), else None (b
		// drops). `a.xor(b)`: the one Some of the two, else None (both drop).
		if bty.Kind == TyOption && len(e.Args) == 1 {
			var aw *Type
			if e.Method == "xor" {
				aw = bty
			} else if want != nil && want.Kind == TyOption {
				aw = want
			}
			other := fb.lowerExpr(e.Args[0], aw)
			ot := other.Type()
			if ot == nil || ot.Kind != TyOption || (e.Method == "xor" && !TypeEq(ot, bty)) {
				break
			}
			other = fb.coerce(other, ot)
			oP := fb.toPlace(other)
			res := fb.newTemp(ot)
			dA, dB := fb.newTemp(I32Ty), fb.newTemp(I32Ty)
			fb.emitAssign(dA, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.emitAssign(dB, Rvalue{Kind: RvDiscriminant, Place: oP, Type: I32Ty})
			aSome, aNone, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: dA}, Targets: []SwitchTarget{{Value: 1, Target: aSome}}, Otherwise: aNone})
			none := func() {
				fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			}
			if e.Method == "and" {
				fb.cur = aSome
				fb.emitDropPlace(base)
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: oP}, Type: ot})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
				fb.cur = aNone
				fb.emitDropPlace(oP)
				none()
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			} else {
				bothBB, onlyA, onlyB, neitherBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.cur = aSome
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: dB}, Targets: []SwitchTarget{{Value: 1, Target: bothBB}}, Otherwise: onlyA})
				fb.cur = aNone
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: dB}, Targets: []SwitchTarget{{Value: 1, Target: onlyB}}, Otherwise: neitherBB})
				fb.cur = bothBB
				fb.emitDropPlace(base)
				fb.emitDropPlace(oP)
				none()
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
				fb.cur = onlyA
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: base}, Type: ot})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
				fb.cur = onlyB
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: oP}, Type: ot})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
				fb.cur = neitherBB
				none()
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			}
			fb.cur = joinBB
			fb.markMoved(Operand{Kind: OpCopy, Place: oP})
			return Operand{Kind: OpCopy, Place: res}
		}

	case "or":
		if bty.Kind == TyOption && len(e.Args) == 1 {
			alt := fb.coerce(fb.lowerExpr(e.Args[0], bty), bty)
			res := fb.newTemp(bty)
			cond := fb.newTemp(BoolTy)
			refP := fb.refOfPlace(base, false)
			fb.emitAssign(cond, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_is_some", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: BoolTy})
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cond}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			fb.dropUnusedArg(alt)
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: base}, Type: bty})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: alt, Type: bty})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			fb.markMoved(alt)
			return Operand{Kind: OpCopy, Place: res}
		}
		if bty.Kind == TyResult && len(e.Args) == 1 {
			// `r.or(res)`: r when Ok, else res (its error type may differ).
			aw := want
			if aw == nil || aw.Kind != TyResult {
				aw = bty
			}
			alt := fb.lowerExpr(e.Args[0], aw)
			rt := alt.Type()
			if rt == nil || rt.Kind != TyResult {
				rt = bty
			}
			alt = fb.coerce(alt, rt)
			res := fb.newTemp(rt)
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
			fb.cur = okBB
			if TypeEq(rt, bty) {
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: base}, Type: rt})
			} else {
				okF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: bty.Ok}), Type: bty.Ok}
				fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: okF}}, Type: rt})
			}
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = errBB
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: alt, Type: rt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "ok_or_else":
		if bty.Kind == TyOption && len(e.Args) == 1 {
			var errW *Type
			if want != nil && want.Kind == TyResult {
				errW = want.Err
			}
			cond := fb.newTemp(BoolTy)
			refP := fb.refOfPlace(base, false)
			fb.emitAssign(cond, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_is_some", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: BoolTy})
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cond}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = noneBB
			var errOp Operand
			if cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); ok {
				errOp = fb.lowerInlineClosureWithOps(cl, nil, errW)
			} else {
				callee := fb.lowerExpr(e.Args[0], nil)
				errOp = fb.lowerIndirectCall(callee, nil, errW, e.Pos)
			}
			if errW != nil {
				errOp = fb.coerce(errOp, errW)
			}
			rt := &Type{Kind: TyResult, Ok: bty.Elem, Err: errOp.Type()}
			res := fb.newTemp(rt)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{errOp}, Type: rt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = someBB
			val := fb.newTemp(bty.Elem)
			fb.emitAssign(val, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_unwrap", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty.Elem})
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: val}}, Type: rt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "ok":
		if bty.Kind == TyResult && len(e.Args) == 0 {
			optTy := &Type{Kind: TyOption, Elem: bty.Ok}
			res := fb.newTemp(optTy)
			okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
			fb.cur = okBB
			okF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: bty.Ok}), Type: bty.Ok}
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: okF}}, Type: optTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = errBB
			fb.dropDiscardedResultPart(recvPlace, base, bty, false)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: optTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "err":
		if bty.Kind == TyResult && len(e.Args) == 0 {
			optTy := &Type{Kind: TyOption, Elem: bty.Err}
			res := fb.newTemp(optTy)
			okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
			fb.cur = errBB
			errF := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: bty.Err}), Type: bty.Err}
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: errF}}, Type: optTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = okBB
			fb.dropDiscardedResultPart(recvPlace, base, bty, true)
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: optTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "ok_or":
		if bty.Kind == TyOption && len(e.Args) == 1 {
			errOp := fb.lowerExpr(e.Args[0], nil)
			rt := &Type{Kind: TyResult, Ok: bty.Elem, Err: errOp.Type()}
			res := fb.newTemp(rt)
			cond := fb.newTemp(BoolTy)
			refP := fb.refOfPlace(base, false)
			fb.emitAssign(cond, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_is_some", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: BoolTy})
			someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cond}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = someBB
			val := fb.newTemp(bty.Elem)
			fb.emitAssign(val, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_unwrap", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty.Elem})
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: val}}, Type: rt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{errOp}, Type: rt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "replace", "replacen":
		if bty.Kind == TyPtr && bty.Elem != nil && len(e.Args) == 1 {
			// `p.replace(v)`: mem::replace(&mut *p, v).
			v := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			fb.markMoved(v)
			refP := fb.refOfPlace(fb.derefPlace(base), true)
			old := fb.newTemp(bty.Elem)
			fb.emitAssign(old, Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_replace", Elems: []Operand{{Kind: OpCopy, Place: refP}, v}, Type: bty.Elem})
			return Operand{Kind: OpCopy, Place: old}
		}
		if bty.Kind == TyOption && len(e.Args) == 1 {
			v := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			fb.markMoved(v)
			someTmp := fb.newTemp(bty)
			fb.emitAssign(someTmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{v}, Type: bty})
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_replace", Elems: []Operand{{Kind: OpCopy, Place: refP}, {Kind: OpCopy, Place: someTmp}}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyCell && len(e.Args) == 1 {
			v := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			refP := fb.refOfPlace(base, false)
			old := fb.newTemp(bty.Elem)
			fb.emitAssign(old, Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_get", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: bty.Elem})
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_set", Elems: []Operand{{Kind: OpCopy, Place: refP}, v}, Type: UnitTy})
			return Operand{Kind: OpCopy, Place: old}
		}
		if bty.Kind == TyRefCell && len(e.Args) == 1 {
			v := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
			fb.markMoved(v)
			rt := &Type{Kind: TyRef, Elem: bty.Elem, Mut: true}
			refP := fb.refOfPlace(base, true)
			inner := fb.newTemp(rt)
			fb.emitAssign(inner, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_borrow_mut", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: rt})
			old := fb.newTemp(bty.Elem)
			fb.emitAssign(old, Rvalue{Kind: RvIntrinsic, Intrinsic: "mem_replace", Elems: []Operand{{Kind: OpCopy, Place: inner}, v}, Type: bty.Elem})
			return Operand{Kind: OpCopy, Place: old}
		}
		if (bty.Kind == TyStr || bty.Kind == TyString) && ((e.Method == "replace" && len(e.Args) == 2) || (e.Method == "replacen" && len(e.Args) == 3)) {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			if isStrPredArg(e.Args[0]) {
				return fb.lowerStrPatTemplate(s, e, Operand{}, true)
			}
			fromV := fb.lowerExpr(e.Args[0], nil)
			if isCharSetType(fromV.Type()) {
				return fb.lowerStrPatTemplate(s, e, fromV, false)
			}
			toStrArg := func(v Operand) Operand {
				if v.Type() != nil && v.Type().Kind == TyChar {
					stmp := fb.newTemp(StringTy)
					fb.emitAssign(stmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
					refS := fb.refOfPlace(stmp, true)
					fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_char", Elems: []Operand{{Kind: OpCopy, Place: refS}, v}, Type: UnitTy})
					return fb.coerce(Operand{Kind: OpCopy, Place: stmp}, StrTy)
				}
				return fb.coerce(v, StrTy)
			}
			from := toStrArg(fromV)
			to := toStrArg(fb.lowerExpr(e.Args[1], nil))
			tmp := fb.newTemp(StringTy)
			if e.Method == "replacen" {
				n := fb.coerce(fb.lowerExpr(e.Args[2], UsizeTy), UsizeTy)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_replacen", Elems: []Operand{s, from, to, n}, Type: StringTy})
			} else {
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_replace", Elems: []Operand{s, from, to}, Type: StringTy})
			}
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "with_extension":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			a := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				a = fb.coerce(a, StrTy)
			}
			b := fb.coerce(fb.lowerExpr(e.Args[0], StrTy), StrTy)
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "path_with_extension", Elems: []Operand{a, b}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "file_name", "file_stem", "extension", "parent":
		// `Path` / `PathBuf` are str / String in MIR (`argv0.file_stem()`,
		// clap_builder): the component, as Option<&str>.
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 0 {
			a := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				a = fb.coerce(a, StrTy)
			}
			ot := &Type{Kind: TyOption, Elem: StrTy}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "path_" + e.Method, Elems: []Operand{a}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "is_absolute", "is_relative", "has_root":
		// Unix paths: absolute (and rooted) when they start with `/`.
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 0 {
			a := fb.coerce(Operand{Kind: OpCopy, Place: base}, StrTy)
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "path_is_absolute", Elems: []Operand{a}, Type: BoolTy})
			if e.Method == "is_relative" {
				neg := fb.newTemp(BoolTy)
				fb.emitAssign(neg, Rvalue{Kind: RvUnary, Op: "!", Left: Operand{Kind: OpCopy, Place: tmp}, Type: BoolTy})
				return Operand{Kind: OpCopy, Place: neg}
			}
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "set_extension":
		if bty.Kind == TyString && len(e.Args) == 1 {
			a := fb.coerce(Operand{Kind: OpCopy, Place: base}, StrTy)
			b := fb.coerce(fb.lowerExpr(e.Args[0], StrTy), StrTy)
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "path_with_extension", Elems: []Operand{a, b}, Type: StringTy})
			fb.emitAssign(base, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: tmp}, Type: StringTy})
			return fb.boolOp(true)
		}

	case "thread":
		// `handle.thread()`: the spawned thread's handle (its pthread id).
		if bty.Kind == TyJoinHandle && len(e.Args) == 0 {
			return fb.lowerJoinHandleThread(base)
		}

	case "join":
		if bty.Kind == TyJoinHandle && len(e.Args) == 0 {
			return fb.lowerJoinHandle(base, bty, e.Pos)
		}
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			a := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				a = fb.coerce(a, StrTy)
			}
			b := fb.coerce(fb.lowerExpr(e.Args[0], StrTy), StrTy)
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "path_join", Elems: []Operand{a, b}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TyVec || bty.Kind == TySlice || bty.Kind == TyArray) && len(e.Args) == 1 {
			sep := fb.coerce(fb.lowerExpr(e.Args[0], StrTy), StrTy)
			out := fb.newTemp(StringTy)
			fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			idxVar := fb.newTemp(UsizeTy)
			fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, sepBB, pushBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			gt0 := fb.newTemp(BoolTy)
			fb.emitAssign(gt0, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: gt0}, Targets: []SwitchTarget{{Value: 1, Target: sepBB}}, Otherwise: pushBB})
			fb.cur = sepBB
			refOut1 := fb.refOfPlace(out, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: refOut1}, sep}, Type: UnitTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: pushBB})
			fb.cur = pushBB
			elP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxVar.Local, Type: bty.Elem}), Type: bty.Elem}
			elStr := Operand{Kind: OpCopy, Place: elP}
			// `Vec<Cow<str>>::join`: an item that is not a str borrows one
			// through its Deref (clap's default values).
			if bty.Elem != nil && (bty.Elem.Kind == TyStruct || bty.Elem.Kind == TyEnum) {
				if fn, st, sub := fb.l.lookupTraitMethod(bty.Elem, "Deref", "deref"); fn != nil {
					selfArg := Operand{Kind: OpCopy, Place: fb.refOfPlace(elP, false)}
					elStr = fb.emitUserCallOps(fn, st, sub, &selfArg, nil, nil, e.Pos)
				}
			}
			elStr = fb.coerce(elStr, StrTy)
			refOut2 := fb.refOfPlace(out, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: refOut2}, elStr}, Type: UnitTy})
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: out}
		}

	case "chunks", "chunks_exact", "chunks_mut", "chunks_exact_mut", "rchunks", "rchunks_exact", "rchunks_mut", "rchunks_exact_mut":
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 1 {
			// rchunks* walk the same offsets mirrored from the end: chunk
			// [len-hi, len-pos), and the exact remainder is the prefix.
			rev := strings.HasPrefix(e.Method, "rchunks")
			exact := strings.Contains(e.Method, "_exact")
			isMut := strings.HasSuffix(e.Method, "_mut")
			sz := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			szVar := fb.newTemp(UsizeTy)
			fb.emitAssign(szVar, Rvalue{Kind: RvUse, Left: sz, Type: UsizeTy})
			slTy := &Type{Kind: TySlice, Elem: bty.Elem, Mut: isMut}
			vt := &Type{Kind: TyVec, Elem: slTy}
			out := fb.newTemp(vt)
			fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			posVar := fb.newTemp(UsizeTy)
			fb.emitAssign(posVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			endVar := fb.newTemp(UsizeTy)
			fb.emitAssign(endVar, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: posVar}, Right: Operand{Kind: OpCopy, Place: szVar}, Type: UsizeTy})
			cmp := fb.newTemp(BoolTy)
			if exact {
				fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<=", Left: Operand{Kind: OpCopy, Place: endVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			} else {
				fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: posVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			}
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			hiVar := endVar
			if !exact {
				hiVar = fb.newTemp(UsizeTy)
				fb.emitAssign(hiVar, Rvalue{Kind: RvIntrinsic, Intrinsic: "math_min", Elems: []Operand{{Kind: OpCopy, Place: endVar}, {Kind: OpCopy, Place: lenP}}, Type: UsizeTy})
			}
			chunkSl := fb.newTemp(slTy)
			lo, hi := Operand{Kind: OpCopy, Place: posVar}, Operand{Kind: OpCopy, Place: hiVar}
			if rev {
				rlo, rhi := fb.newTemp(UsizeTy), fb.newTemp(UsizeTy)
				fb.emitAssign(rlo, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: hi, Type: UsizeTy})
				fb.emitAssign(rhi, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: lo, Type: UsizeTy})
				lo, hi = Operand{Kind: OpCopy, Place: rlo}, Operand{Kind: OpCopy, Place: rhi}
			}
			fb.emitAssign(chunkSl, Rvalue{Kind: RvSlice, Place: base, Mut: isMut, Left: lo, Right: hi, HasLo: true, HasHi: true, Type: slTy})
			refOut := fb.refOfPlace(out, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, {Kind: OpCopy, Place: chunkSl}}, Type: UnitTy})
			fb.emitAssign(posVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: endVar}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			if exact {
				remSl := fb.newTemp(slTy)
				if rev {
					rhi := fb.newTemp(UsizeTy)
					fb.emitAssign(rhi, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: lenP}, Right: Operand{Kind: OpCopy, Place: posVar}, Type: UsizeTy})
					fb.emitAssign(remSl, Rvalue{Kind: RvSlice, Place: base, Mut: isMut, Right: Operand{Kind: OpCopy, Place: rhi}, HasHi: true, Type: slTy})
				} else {
					fb.emitAssign(remSl, Rvalue{Kind: RvSlice, Place: base, Mut: isMut, Left: Operand{Kind: OpCopy, Place: posVar}, HasLo: true, Type: slTy})
				}
				if fb.chunkRem == nil {
					fb.chunkRem = map[LocalID]Place{}
				}
				fb.chunkRem[out.Local] = remSl
			}
			return Operand{Kind: OpCopy, Place: out}
		}

	case "windows":
		// Overlapping windows of n elements, materialized like chunks.
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 1 {
			szVar := fb.newTemp(UsizeTy)
			fb.emitAssign(szVar, Rvalue{Kind: RvUse, Left: fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy), Type: UsizeTy})
			slTy := &Type{Kind: TySlice, Elem: bty.Elem}
			vt := &Type{Kind: TyVec, Elem: slTy}
			out := fb.newTemp(vt)
			fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			posVar := fb.newTemp(UsizeTy)
			fb.emitAssign(posVar, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			endVar := fb.newTemp(UsizeTy)
			fb.emitAssign(endVar, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: posVar}, Right: Operand{Kind: OpCopy, Place: szVar}, Type: UsizeTy})
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<=", Left: Operand{Kind: OpCopy, Place: endVar}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			win := fb.newTemp(slTy)
			fb.emitAssign(win, Rvalue{Kind: RvSlice, Place: base, Left: Operand{Kind: OpCopy, Place: posVar}, Right: Operand{Kind: OpCopy, Place: endVar}, HasLo: true, HasHi: true, Type: slTy})
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(out, true)}, {Kind: OpCopy, Place: win}}, Type: UnitTy})
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: posVar}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(posVar, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: out}
		}

	case "binary_search", "binary_search_by_key":
		// `s.binary_search(k)` is `s.binary_search_by(|p| p.cmp(k))`;
		// `s.binary_search_by_key(k, f)` is `..by(|p| f(p).cmp(k))`. The key
		// is evaluated once, into a local the closure reads.
		nArgs := 1
		if e.Method == "binary_search_by_key" {
			nArgs = 2
		}
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == nArgs {
			seq := strconv.Itoa(len(fb.fn.Locals))
			pathOf := func(name string) *syntax.PathExpr {
				return &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Path: &syntax.Path{Pos: e.Pos, Segments: []syntax.PathSegment{{Name: name, Pos: e.Pos}}}}
			}
			keyName, pName := "__bs_key_"+seq, "__bs_p_"+seq
			keyOp := fb.lowerExpr(e.Args[0], nil)
			keyTmp := fb.newTemp(keyOp.Type())
			fb.emitAssign(keyTmp, Rvalue{Kind: RvUse, Left: keyOp, Type: keyOp.Type()})
			fb.pushScope()
			fb.bindName(keyName, keyTmp.Local)
			var item syntax.Expr = pathOf(pName)
			if nArgs == 2 {
				item = &syntax.CallExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Fn: &syntax.ParenExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, X: e.Args[1]}, Args: []syntax.Expr{item}}
			}
			cl := &syntax.ClosureExpr{
				ExprBase: syntax.ExprBase{Pos: e.Pos},
				Params:   []syntax.ClosureParam{{Pat: &syntax.IdentPat{Name: pName, Pos: e.Pos}}},
				Body:     &syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Recv: item, Method: "cmp", Args: []syntax.Expr{pathOf(keyName)}},
			}
			res := fb.lowerStdMethod(recvPlace, &syntax.MethodCallExpr{ExprBase: e.ExprBase, Recv: e.Recv, Method: "binary_search_by", Args: []syntax.Expr{cl}}, want)
			fb.popScope()
			return res
		}
	case "remainder", "into_remainder":
		if len(e.Args) == 0 && fb.chunkRem != nil {
			if remP, ok := fb.chunkRem[base.Local]; ok {
				return Operand{Kind: OpCopy, Place: remP}
			}
		}

	case "eq_ignore_ascii_case":
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && bty.Elem != nil && bty.Elem.Kind == TyU8 && len(e.Args) == 1 {
			st := &Type{Kind: TySlice, Elem: U8Ty}
			a := fb.placeAsSlice(base, false)
			b := fb.coerce(fb.lowerExpr(e.Args[0], &Type{Kind: TyRef, Elem: st}), st)
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "bytes_eq_ignore_ascii_case", Elems: []Operand{a, b}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		// Compare ASCII-lowercased forms; receiver and argument are bound
		// to locals so each is evaluated once.
		if (bty.IsInt() || bty.Kind == TyChar || bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			seq := strconv.Itoa(len(fb.fn.Locals))
			pathOf := func(name string) *syntax.PathExpr {
				return &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Path: &syntax.Path{Pos: e.Pos, Segments: []syntax.PathSegment{{Name: name, Pos: e.Pos}}}}
			}
			aName, bName := "__eqi_a_"+seq, "__eqi_b_"+seq
			aOp := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				aOp = fb.coerce(aOp, StrTy)
			}
			aTmp := fb.newTemp(aOp.Type())
			fb.emitAssign(aTmp, Rvalue{Kind: RvUse, Left: aOp, Type: aOp.Type()})
			bOp := fb.lowerExpr(e.Args[0], nil)
			for bOp.Type() != nil && bOp.Type().Kind == TyRef && bOp.Type().Elem != nil {
				bOp = Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(bOp))}
			}
			if bOp.Type() != nil && bOp.Type().Kind == TyString {
				bOp = fb.coerce(bOp, StrTy)
			}
			bTmp := fb.newTemp(bOp.Type())
			fb.emitAssign(bTmp, Rvalue{Kind: RvUse, Left: bOp, Type: bOp.Type()})
			fb.pushScope()
			fb.bindName(aName, aTmp.Local)
			fb.bindName(bName, bTmp.Local)
			lower := func(n string) syntax.Expr {
				return &syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Recv: pathOf(n), Method: "to_ascii_lowercase"}
			}
			res := fb.lowerExpr(&syntax.BinaryExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Op: "==", L: lower(aName), R: lower(bName)}, BoolTy)
			fb.popScope()
			return res
		}

	case "binary_search_by":
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 1 {
			rt := &Type{Kind: TyResult, Ok: UsizeTy, Err: UsizeTy}
			res := fb.newTemp(rt)
			lo := fb.newTemp(UsizeTy)
			fb.emitAssign(lo, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			hi := fb.newTemp(UsizeTy)
			fb.emitAssign(hi, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			condBB, bodyBB, lessBB, eqBB, greaterBB, notFoundBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: lo}, Right: Operand{Kind: OpCopy, Place: hi}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: notFoundBB})
			fb.cur = bodyBB
			diff := fb.newTemp(UsizeTy)
			fb.emitAssign(diff, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: hi}, Right: Operand{Kind: OpCopy, Place: lo}, Type: UsizeTy})
			half := fb.newTemp(UsizeTy)
			fb.emitAssign(half, Rvalue{Kind: RvBinary, Op: "/", Left: Operand{Kind: OpCopy, Place: diff}, Right: fb.intOp(2, UsizeTy), Type: UsizeTy})
			mid := fb.newTemp(UsizeTy)
			fb.emitAssign(mid, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: lo}, Right: Operand{Kind: OpCopy, Place: half}, Type: UsizeTy})
			elP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: mid.Local, Type: bty.Elem}), Type: bty.Elem}
			refEl := fb.refOfPlace(elP, false)
			var ord Operand
			if cl, ok := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); ok {
				ord = fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: refEl}}, nil)
			} else {
				ord = fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: refEl}, nil, e.Pos)
			}
			disc := fb.newTemp(I64Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: fb.toPlace(ord), Type: I64Ty})
			fb.terminate(Terminator{
				Kind:      TermSwitchInt,
				Discr:     Operand{Kind: OpCopy, Place: disc},
				Targets:   []SwitchTarget{{Value: -1, Target: lessBB}, {Value: 0, Target: eqBB}},
				Otherwise: greaterBB,
			})
			fb.cur = lessBB
			mid1 := fb.newTemp(UsizeTy)
			fb.emitAssign(mid1, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: mid}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(lo, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: mid1}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = greaterBB
			fb.emitAssign(hi, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: mid}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = eqBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: mid}}, Type: rt})
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = notFoundBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{{Kind: OpCopy, Place: lo}}, Type: rt})
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "try_into":
		if len(e.Args) == 0 {
			var target *Type
			if want != nil && want.Kind == TyResult {
				target = want.Ok
			} else if want != nil {
				target = want
			}
			if target == nil && (bty.Kind == TySlice || bty.Kind == TyVec) {
				if ie, ok := unwrapParens(e.Recv).(*syntax.IndexExpr); ok {
					if rng, ok2 := unwrapParens(ie.Index).(*syntax.RangeExpr); ok2 && rng.Hi != nil {
						lo := int64(0)
						loOK := true
						if rng.Lo != nil {
							lo, loOK = fb.l.evalConstInt(rng.Lo, fb.mod, fb.selfTy, fb.tyArgs)
						}
						if hi, hiOK := fb.l.evalConstInt(rng.Hi, fb.mod, fb.selfTy, fb.tyArgs); loOK && hiOK {
							n := hi - lo
							if rng.Inclusive {
								n++
							}
							if n >= 0 {
								target = &Type{Kind: TyArray, Elem: bty.Elem, Len: n}
							}
						}
					}
				}
			}
			if target != nil && target.Kind == TyArray && (bty.Kind == TySlice || bty.Kind == TyVec) {
				rt := &Type{Kind: TyResult, Ok: target, Err: StringTy}
				tmp := fb.newTemp(rt)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_try_into_array", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: rt})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			if target != nil && (target.Kind == TyRef || target.Kind == TyBox) && target.Elem != nil && target.Elem.Kind == TyArray && (bty.Kind == TySlice || bty.Kind == TyVec) {
				rt := &Type{Kind: TyResult, Ok: target, Err: StringTy}
				tmp := fb.newTemp(rt)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_try_into_array_ref", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: rt})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			if target != nil && target.IsInt() && bty.IsInt() {
				return fb.lowerIntTryConvert(Operand{Kind: OpCopy, Place: base}, target)
			}
		}

	case "valid_up_to", "error_len":
		if op, ok := fb.utf8ErrorMethod(base, bty, e.Method); ok && len(e.Args) == 0 {
			return op
		}
	case "utf8_error":
		if op, ok := fb.utf8ErrorMethod(base, bty, e.Method); ok && len(e.Args) == 0 {
			return op
		}
		if bty.Kind == TyString && len(e.Args) == 0 {
			return Operand{Kind: OpCopy, Place: base}
		}

	case "retain", "retain_mut":
		if bty.Kind == TyVec && len(e.Args) == 1 {
			isMut := e.Method == "retain_mut"
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
			rIdx := fb.newTemp(UsizeTy)
			fb.emitAssign(rIdx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			wIdx := fb.newTemp(UsizeTy)
			fb.emitAssign(wIdx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, keepBB, copyBB, stepBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: rIdx}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			elP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: rIdx.Local, Type: bty.Elem}), Type: bty.Elem}
			elRef := Operand{Kind: OpCopy, Place: fb.refOfPlace(elP, isMut)}
			var pred Operand
			if cl, isCl := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); isCl {
				pred = fb.coerce(fb.lowerInlineClosureWithOps(cl, []Operand{elRef}, BoolTy), BoolTy)
			} else {
				fnVal := fb.lowerExpr(e.Args[0], nil)
				pred = fb.coerce(fb.lowerIndirectCallOps(fnVal, []Operand{elRef}, BoolTy, e.Pos), BoolTy)
			}
			rejectBB := stepBB
			if fb.l.needsDrop(bty.Elem) {
				// A rejected element is dropped in place; the compaction
				// moves the kept ones over it (vec_truncate drops nothing).
				rejectBB = fb.newBlock()
			}
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: rejectBB})
			if rejectBB != stepBB {
				fb.cur = rejectBB
				fb.emitDropPlace(elP)
				fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
			}
			fb.cur = keepBB
			needMove := fb.newTemp(BoolTy)
			fb.emitAssign(needMove, Rvalue{Kind: RvBinary, Op: "!=", Left: Operand{Kind: OpCopy, Place: wIdx}, Right: Operand{Kind: OpCopy, Place: rIdx}, Type: BoolTy})
			incWBB := fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: needMove}, Targets: []SwitchTarget{{Value: 1, Target: copyBB}}, Otherwise: incWBB})
			fb.cur = copyBB
			dstP := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: wIdx.Local, Type: bty.Elem}), Type: bty.Elem}
			fb.emitAssign(dstP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: elP}, Type: bty.Elem})
			fb.terminate(Terminator{Kind: TermGoto, Target: incWBB})
			fb.cur = incWBB
			nw := fb.newTemp(UsizeTy)
			fb.emitAssign(nw, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: wIdx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(wIdx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nw}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
			fb.cur = stepBB
			nr := fb.newTemp(UsizeTy)
			fb.emitAssign(nr, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: rIdx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(rIdx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nr}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			refBase := fb.refOfPlace(base, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_truncate", Elems: []Operand{{Kind: OpCopy, Place: refBase}, {Kind: OpCopy, Place: wIdx}}, Type: UnitTy})
			return fb.unitOp()
		}

		if bty.Kind == TyString && e.Method == "retain" && len(e.Args) == 1 {
			// Filter the chars into a fresh String, then replace the contents.
			chars := fb.newTemp(&Type{Kind: TyVec, Elem: CharTy})
			fb.emitAssign(chars, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_chars", Elems: []Operand{fb.coerce(Operand{Kind: OpCopy, Place: base}, StrTy)}, Type: chars.Type})
			out := fb.newTemp(StringTy)
			fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: chars, Type: UsizeTy})
			idx := fb.newTemp(UsizeTy)
			fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, keepBB, stepBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idx}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			cP := Place{Local: chars.Local, Projs: []Projection{{Kind: ProjIndex, IndexLocal: idx.Local, Type: CharTy}}, Type: CharTy}
			cv := fb.newTemp(CharTy)
			fb.emitAssign(cv, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: cP}, Type: CharTy})
			var pred Operand
			if cl, isCl := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); isCl {
				pred = fb.coerce(fb.lowerInlineClosureWithOps(cl, []Operand{{Kind: OpCopy, Place: cv}}, BoolTy), BoolTy)
			} else {
				fnVal := fb.lowerExpr(e.Args[0], nil)
				pred = fb.coerce(fb.lowerIndirectCallOps(fnVal, []Operand{{Kind: OpCopy, Place: cv}}, BoolTy, e.Pos), BoolTy)
			}
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: pred, Targets: []SwitchTarget{{Value: 1, Target: keepBB}}, Otherwise: stepBB})
			fb.cur = keepBB
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(out, true)}, {Kind: OpCopy, Place: cv}}, Type: UnitTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
			fb.cur = stepBB
			nx := fb.newTemp(UsizeTy)
			fb.emitAssign(nx, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nx}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_truncate", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, fb.intOp(0, UsizeTy)}, Type: UnitTy})
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, fb.coerce(Operand{Kind: OpCopy, Place: out}, StrTy)}, Type: UnitTy})
			return fb.unitOp()
		}

	case "id":
		if bty.Kind == TyU64 && len(e.Args) == 0 {
			return Operand{Kind: OpCopy, Place: base}
		}

	case "file", "line", "column":
		// std::panic::Location accessors (fields file, line, col).
		if bty.Kind == TyStruct && bty.Name == "gr_ty_std__Location" && len(e.Args) == 0 {
			idx, ft := 0, StrTy
			switch e.Method {
			case "line":
				idx, ft = 1, U32Ty
			case "column":
				idx, ft = 2, U32Ty
			}
			fp := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: idx, FieldName: []string{"file", "line", "col"}[idx], Type: ft}), Type: ft}
			return Operand{Kind: OpCopy, Place: fp}
		}

	case "unpark":
		// `Thread` is its pthread id (a u64): wake it from thread::park.
		if bty.Kind == TyU64 && len(e.Args) == 0 {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "thread_unpark", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: UnitTy})
			return fb.unitOp()
		}

	case "drain", "splice":
		// `v.drain(lo..hi)` / `v.splice(lo..hi, items)`: the removed elements
		// (the iterator, materialized as a Vec); splice inserts items in their
		// place.
		nargs := 1
		if e.Method == "splice" {
			nargs = 2
		}
		if bty.Kind == TyVec && !bty.Heap && (!bty.Deque || e.Method == "drain") && len(e.Args) == nargs {
			if rng, ok := unwrapParens(e.Args[0]).(*syntax.RangeExpr); ok {
				vt := &Type{Kind: TyVec, Elem: bty.Elem}
				lo, hi := fb.rangeBounds(rng, base)
				var src Operand
				if e.Method == "splice" {
					src = fb.collectionAsVec(fb.lowerExpr(e.Args[1], vt), bty.Elem)
				} else {
					st := fb.newTemp(vt)
					fb.emitAssign(st, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
					src = Operand{Kind: OpCopy, Place: st}
				}
				fb.markMoved(src)
				refP := fb.refOfPlace(base, true)
				out := fb.newTemp(vt)
				fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_splice", Elems: []Operand{{Kind: OpCopy, Place: refP}, lo, hi, src}, Type: vt})
				return Operand{Kind: OpCopy, Place: out}
			}
		}

		if bty.Kind == TyString && e.Method == "drain" && len(e.Args) == 1 {
			if rng, ok := unwrapParens(e.Args[0]).(*syntax.RangeExpr); ok {
				vt := &Type{Kind: TyVec, Elem: CharTy}
				lo, hi := fb.rangeBounds(rng, base)
				out := fb.newTemp(vt)
				fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_drain", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, lo, hi}, Type: vt})
				return Operand{Kind: OpCopy, Place: out}
			}
		}

	case "swap_remove":
		if bty.Kind == TyVec && len(e.Args) == 1 {
			idx := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(bty.Elem)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_swap_remove", Elems: []Operand{{Kind: OpCopy, Place: refP}, idx}, Type: bty.Elem})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "into":
		if len(e.Args) == 0 && want == nil && fb.def != nil && fb.tyArgs != nil {
			for gpName, gpTy := range fb.tyArgs {
				if gpTy != nil && TypeEq(gpTy, bty) {
					for _, b := range fb.typeParamBounds(gpName) {
						if b.traitName == "Into" && len(b.args) == 1 && b.args[0] != nil {
							want = b.args[0]
							break
						}
					}
					if want != nil {
						break
					}
				}
			}
		}
		if len(e.Args) == 0 && want == nil {
			// `let Range { .. } = occurrences.into()` with `occurrences:
			// impl Into<Range>` (winnow): the checker typed the result.
			if t := fb.l.inferredExpr(fb.def, e, fb.tyArgs); t != nil && !TypeEq(t, bty) {
				want = t
			}
		}
		if len(e.Args) == 0 && want == nil && bty.IsNumeric() {
			return Operand{Kind: OpCopy, Place: base}
		}
		if len(e.Args) == 0 && want == nil {
			if fn, st, sub := fb.l.lookupFromImplForArg(bty); fn != nil {
				return fb.emitUserCallOps(fn, st, sub, nil, []Operand{{Kind: OpCopy, Place: base}}, st, e.Pos)
			}
		}
		if len(e.Args) == 0 && want != nil {
			if want.IsNumeric() && bty.IsNumeric() {
				tmp := fb.newTemp(want)
				fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: base}, CastTy: want, Type: want})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			if (want.Kind == TyHashSet || want.Kind == TyHashMap) && (bty.Kind == TyArray || bty.Kind == TyVec) {
				return fb.fillMapSet(Operand{Kind: OpCopy, Place: base}, want, e.Pos)
			}
			if rt := recvPlace.Type; rt != nil && rt.Kind == TyRef && rt.Elem != nil && want.Kind == TyPtr && !want.RawPtr && TypeEq(want, nonNullTy(rt.Elem)) {
				// std's `From<&T> / From<&mut T> for NonNull<T>` (tokio's
				// `(&self.inner).into()` for a timer entry): the reference's
				// address.
				tmp := fb.newTemp(want)
				fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: recvPlace}, CastTy: want, Type: want})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			if !TypeEq(bty, want) {
				if fn, st, sub := fb.l.lookupTraitMethodMatching(want, "From", "from", []*Type{bty}, want); fn != nil {
					return fb.emitUserCallOps(fn, st, sub, nil, []Operand{{Kind: OpCopy, Place: base}}, want, e.Pos)
				}
				// `r.into()` with `r: &X` converts through `From<&X>`.
				if rt := recvPlace.Type; rt != nil && rt.Kind == TyRef && !TypeEq(rt, want) {
					if fn, st, sub := fb.l.lookupTraitMethodMatching(want, "From", "from", []*Type{rt}, want); fn != nil {
						return fb.emitUserCallOps(fn, st, sub, nil, []Operand{{Kind: OpCopy, Place: recvPlace}}, want, e.Pos)
					}
				}
			}
			if want.Kind == TyString && bty.Kind == TyStr {
				tmp := fb.newTemp(StringTy)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: StringTy})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			if want.Kind == TyVec && !want.Deque && want.Elem != nil && want.Elem.Kind == TyU8 && (bty.Kind == TyStr || bty.Kind == TyString) {
				// `From<&str> for Vec<u8>` / `From<String> for Vec<u8>`: the bytes.
				vt := &Type{Kind: TyVec, Elem: U8Ty}
				s := fb.coerce(Operand{Kind: OpCopy, Place: base}, StrTy)
				tmp := fb.newTemp(vt)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_to_vec_u8", Elems: []Operand{s}, Type: vt})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			if want.Kind == TyVec && !want.Deque && (bty.Kind == TySlice || (bty.Kind == TyArray && recvPlace.Type != nil && recvPlace.Type.Kind == TyRef)) && TypeEq(bty.Elem, want.Elem) {
				// `From<&[T]> for Vec<T>` (and `&[T; N]`): a copy of the elements.
				return fb.lowerStdMethod(recvPlace, &syntax.MethodCallExpr{ExprBase: e.ExprBase, Recv: e.Recv, Method: "to_vec"}, want)
			}
			if want.Kind == TyBox && want.Elem != nil && (TypeEq(bty, want.Elem) || (bty.IsNumeric() && want.Elem.IsNumeric())) {
				op := fb.coerce(Operand{Kind: OpCopy, Place: base}, want.Elem)
				fb.markMoved(op)
				tmp := fb.newTemp(want)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "box_new", Elems: []Operand{op}, Type: want})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			if want.Kind == TyRc && want.Elem != nil && TypeEq(bty, want.Elem) {
				op := Operand{Kind: OpCopy, Place: base}
				fb.markMoved(op)
				tmp := fb.newTemp(want)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_new", Elems: []Operand{op}, Type: want})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			if want.Kind == TyOption && want.Elem != nil && TypeEq(bty, want.Elem) {
				op := Operand{Kind: OpCopy, Place: base}
				fb.markMoved(op)
				tmp := fb.newTemp(want)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{op}, Type: want})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			return fb.coerce(Operand{Kind: OpCopy, Place: base}, want)
		}

	case "first", "first_mut", "last", "last_mut":
		if e.Method == "last" && len(e.Args) == 0 && (bty.Kind == TyStruct || bty.Kind == TyEnum) {
			if nextFn, nextSelf, nextSub := fb.l.lookupTraitMethod(bty, "Iterator", "next"); nextFn != nil {
				loopBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				itRef := Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}
				firstOpt := fb.emitUserCallOps(nextFn, nextSelf, nextSub, &itRef, nil, nil, e.Pos)
				optTy := firstOpt.Type()
				res := fb.newTemp(optTy)
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: firstOpt, Type: optTy})
				disc0 := fb.newTemp(I32Ty)
				fb.emitAssign(disc0, Rvalue{Kind: RvDiscriminant, Place: res, Type: I32Ty})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc0}, Targets: []SwitchTarget{{Value: 1, Target: loopBB}}, Otherwise: exitBB})
				fb.cur = loopBB
				itRef2 := Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}
				nxtOpt := fb.emitUserCallOps(nextFn, nextSelf, nextSub, &itRef2, nil, nil, e.Pos)
				nxtP := fb.toPlace(nxtOpt)
				disc := fb.newTemp(I32Ty)
				fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: nxtP, Type: I32Ty})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
				fb.cur = bodyBB
				fb.emitAssign(res, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxtP}, Type: optTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
				fb.cur = exitBB
				return Operand{Kind: OpCopy, Place: res}
			}
		}
		if e.Method == "last" && len(e.Args) == 0 && bty.Kind == TyVec && isIterChainExpr(e.Recv) && fb.isUnnamedTemp(base) {
			// `s.lines().last()`: Iterator::last on a materialized iterator is
			// the last item by value (Option<T>); popping moves it out of the
			// temporary so its drop does not drop the item again.
			ot := &Type{Kind: TyOption, Elem: bty.Elem}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_pop", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}}, Type: ot})
			// The iterator is consumed: the items before the last drop now.
			if fb.l.needsDrop(bty) && len(base.Projs) == 0 {
				fb.emitDropPlace(base)
				fb.markMoved(Operand{Kind: OpCopy, Place: base})
			}
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 0 {
			isMut := e.Method == "first_mut" || e.Method == "last_mut"
			slOp := fb.placeAsSlice(base, isMut)
			ot := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: bty.Elem, Mut: isMut}}
			tmp := fb.newTemp(ot)
			intr := "slice_first"
			if e.Method == "last" || e.Method == "last_mut" {
				intr = "slice_last"
			}
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{slOp}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "first_chunk", "first_chunk_mut", "last_chunk", "last_chunk_mut":
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 0 {
			var n int64 = -1
			if e.Turbo != nil {
				for _, a := range e.Turbo.Args {
					if a.Const != nil {
						if cv, ok := fb.l.evalConstInt(a.Const, fb.mod, fb.selfTy, fb.tyArgs); ok {
							n = cv
							break
						}
					}
				}
			}
			if n < 0 && want != nil {
				w := want
				if w.Kind == TyOption && w.Elem != nil {
					w = w.Elem
				}
				if w.Kind == TyRef && w.Elem != nil {
					w = w.Elem
				}
				if w.Kind == TyArray {
					n = w.Len
				}
			}
			if n >= 0 {
				isMut := e.Method == "first_chunk_mut" || e.Method == "last_chunk_mut"
				slOp := fb.placeAsSlice(base, isMut)
				arrTy := &Type{Kind: TyArray, Elem: bty.Elem, Len: n}
				ot := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: arrTy, Mut: isMut}}
				tmp := fb.newTemp(ot)
				intr := "slice_first_chunk"
				if e.Method == "last_chunk" || e.Method == "last_chunk_mut" {
					intr = "slice_last_chunk"
				}
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{slOp, fb.intOp(n, UsizeTy)}, Type: ot})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}

	case "split_first_chunk", "split_first_chunk_mut", "split_last_chunk", "split_last_chunk_mut", "as_chunks", "as_rchunks", "as_chunks_mut", "as_rchunks_mut":
		if op, ok := fb.lowerChunkMethod(base, bty, e, want); ok {
			return op
		}

	case "as_array", "as_mut_array":
		// `<[T]>::as_array::<N>()`: the slice as `&[T; N]` when its length is N.
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 0 {
			var n int64 = -1
			if e.Turbo != nil {
				for _, a := range e.Turbo.Args {
					if a.Const != nil {
						if cv, ok := fb.l.evalConstInt(a.Const, fb.mod, fb.selfTy, fb.tyArgs); ok {
							n = cv
							break
						}
					}
				}
			}
			if n < 0 && want != nil {
				w := want
				if w.Kind == TyOption && w.Elem != nil {
					w = w.Elem
				}
				if w.Kind == TyRef && w.Elem != nil {
					w = w.Elem
				}
				if w.Kind == TyArray {
					n = w.Len
				}
			}
			if n >= 0 {
				isMut := e.Method == "as_mut_array"
				slOp := fb.placeAsSlice(base, isMut)
				arrTy := &Type{Kind: TyArray, Elem: bty.Elem, Len: n}
				ot := &Type{Kind: TyOption, Elem: &Type{Kind: TyRef, Elem: arrTy, Mut: isMut}}
				tmp := fb.newTemp(ot)
				ln := fb.newTemp(UsizeTy)
				fb.emitAssign(ln, Rvalue{Kind: RvLen, Place: fb.toPlace(slOp), Type: UsizeTy})
				eq := fb.newTemp(BoolTy)
				fb.emitAssign(eq, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: ln}, Right: fb.intOp(n, UsizeTy), Type: BoolTy})
				yesBB, noBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: eq}, Targets: []SwitchTarget{{Value: 1, Target: yesBB}}, Otherwise: noBB})
				fb.cur = yesBB
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_first_chunk", Elems: []Operand{slOp, fb.intOp(n, UsizeTy)}, Type: ot})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
				fb.cur = noBB
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
				fb.cur = joinBB
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}

	case "split_off":
		if bty.Kind == TyString && len(e.Args) == 1 {
			at := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_split_off", Elems: []Operand{{Kind: OpCopy, Place: refP}, at}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyVec && len(e.Args) == 1 {
			at := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(bty)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_split_off", Elems: []Operand{{Kind: OpCopy, Place: refP}, at}, Type: bty})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "split_first", "split_last", "split_first_mut", "split_last_mut":
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 0 {
			isMut := strings.HasSuffix(e.Method, "_mut")
			slTy := &Type{Kind: TySlice, Elem: bty.Elem, Mut: isMut}
			slOp := fb.placeAsSlice(base, isMut)
			tupTy := &Type{Kind: TyTuple, Elems: []*Type{{Kind: TyRef, Elem: bty.Elem, Mut: isMut}, slTy}}
			ot := &Type{Kind: TyOption, Elem: tupTy}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_" + strings.TrimSuffix(e.Method, "_mut"), Elems: []Operand{slOp}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "repeat":
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 1 {
			slOp := fb.placeAsSlice(base, false)
			cnt := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			vt := &Type{Kind: TyVec, Elem: bty.Elem}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_repeat", Elems: []Operand{slOp, cnt}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			s := fb.coerce(Operand{Kind: OpCopy, Place: base}, StrTy)
			cnt := fb.coerce(fb.lowerExpr(e.Args[0], UsizeTy), UsizeTy)
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_repeat", Elems: []Operand{s, cnt}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "into_boxed_slice":
		if bty.Kind == TyVec && len(e.Args) == 0 {
			fb.markMoved(Operand{Kind: OpCopy, Place: base})
			st := &Type{Kind: TySlice, Elem: bty.Elem, Mut: true}
			refP := fb.refOfPlace(base, true)
			tmp := fb.newTemp(st)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_as_mut_slice", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: st})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "into_vec":
		// `Box<[T]>::into_vec`: the box owns its elements (a slice over a moved
		// Vec buffer); they move bitwise into a Vec with capacity == len.
		if bty.Kind == TySlice && len(e.Args) == 0 {
			fb.markMoved(Operand{Kind: OpCopy, Place: base})
			vt := &Type{Kind: TyVec, Elem: bty.Elem}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_to_vec", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyString && len(e.Args) == 0 {
			vt := &Type{Kind: TyVec, Elem: U8Ty}
			tmp := fb.newTemp(vt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_into_bytes", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: vt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "into_boxed_str":
		if bty.Kind == TyString && len(e.Args) == 0 {
			fb.markMoved(Operand{Kind: OpCopy, Place: base})
			tmp := fb.newTemp(StrTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_as_str", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: StrTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "chain":
		if len(e.Args) == 1 {
			if op, ok := fb.lowerChainByRef(base, e); ok {
				return op
			}
			b1 := base
			r1, m1 := false, false
			if b1.Type != nil && b1.Type.Kind == TySlice {
				r1, m1 = true, b1.Type.Mut
			} else if b1.Type != nil && (b1.Type.Kind == TyStruct || b1.Type.Kind == TyEnum) {
				// `(a..b).chain(c..d)` (strsim): a std range's items first.
				if v, ok2 := fb.rangeToVec(b1, b1.Type); ok2 {
					b1 = v
				} else if col, ok2 := fb.lowerCustomIterCollect(b1, nil, nil, e.Pos); ok2 {
					b1 = fb.toPlace(col)
				}
			}
			b2, r2, m2 := fb.resolveIterableCollection(e.Args[0])
			elemT := fb.iterElemType(b1)
			if r1 {
				elemT = &Type{Kind: TyRef, Elem: elemT, Mut: m1}
			}
			vt := &Type{Kind: TyVec, Elem: elemT}
			out := fb.newTemp(vt)
			fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			appendColl := func(coll Place, asRef, isMut bool) {
				ce := fb.iterElemType(coll)
				lP := fb.newTemp(UsizeTy)
				fb.emitAssign(lP, Rvalue{Kind: RvLen, Place: coll, Type: UsizeTy})
				iP := fb.newTemp(UsizeTy)
				fb.emitAssign(iP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = condBB
				cmp := fb.newTemp(BoolTy)
				fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: iP}, Right: Operand{Kind: OpCopy, Place: lP}, Type: BoolTy})
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
				fb.cur = bodyBB
				elP := Place{Local: coll.Local, Projs: append(append([]Projection{}, coll.Projs...), Projection{Kind: ProjIndex, IndexLocal: iP.Local, Type: ce}), Type: ce}
				if asRef {
					elP = fb.refOfPlace(elP, isMut)
				}
				refOut := fb.refOfPlace(out, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, fb.coerce(Operand{Kind: OpCopy, Place: elP}, elemT)}, Type: UnitTy})
				nxt := fb.newTemp(UsizeTy)
				fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: iP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
				fb.emitAssign(iP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
				fb.cur = exitBB
			}
			appendColl(b1, r1, m1)
			appendColl(b2, r2, m2)
			return Operand{Kind: OpCopy, Place: out}
		}

	case "zip":
		if bty.Kind == TyOption && len(e.Args) == 1 {
			other := fb.lowerExpr(e.Args[0], nil)
			if other.Type() != nil && other.Type().Kind == TyOption {
				tupTy := &Type{Kind: TyTuple, Elems: []*Type{bty.Elem, other.Type().Elem}}
				ot := &Type{Kind: TyOption, Elem: tupTy}
				tmp := fb.newTemp(ot)
				oP := fb.toPlace(other)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_zip", Elems: []Operand{{Kind: OpCopy, Place: base}, {Kind: OpCopy, Place: oP}}, Type: ot})
				if fb.l.needsDrop(bty) || fb.l.needsDrop(oP.Type) {
					// On None the Some side (if any) drops; on Some both moved in.
					disc := fb.newTemp(I32Ty)
					fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: tmp, Type: I32Ty})
					noneBB, joinBB := fb.newBlock(), fb.newBlock()
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: joinBB}}, Otherwise: noneBB})
					fb.cur = noneBB
					fb.emitDropPlace(base)
					fb.emitDropPlace(oP)
					fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
					fb.cur = joinBB
				}
				fb.markMoved(Operand{Kind: OpCopy, Place: oP})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}
		if len(e.Args) == 1 {
			b1 := base
			r1, m1 := false, false
			if b1.Type != nil && b1.Type.Kind == TySlice {
				r1, m1 = true, b1.Type.Mut
			} else if b1.Type != nil && (b1.Type.Kind == TyStruct || b1.Type.Kind == TyEnum) {
				if rv, okR := fb.rangeToVec(b1, b1.Type); okR {
					b1 = rv
				} else if col, ok2 := fb.lowerCustomIterCollect(b1, nil, nil, e.Pos); ok2 {
					b1 = fb.toPlace(col)
				}
			}
			b2, r2, m2 := fb.resolveIterableCollection(e.Args[0])
			e1, e2 := fb.iterElemType(b1), fb.iterElemType(b2)
			t1, t2 := e1, e2
			if r1 {
				t1 = &Type{Kind: TyRef, Elem: e1, Mut: m1}
			}
			if r2 {
				t2 = &Type{Kind: TyRef, Elem: e2, Mut: m2}
			}
			pairTy := &Type{Kind: TyTuple, Elems: []*Type{t1, t2}}
			vt := &Type{Kind: TyVec, Elem: pairTy}
			out := fb.newTemp(vt)
			fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
			l1, l2 := fb.newTemp(UsizeTy), fb.newTemp(UsizeTy)
			fb.emitAssign(l1, Rvalue{Kind: RvLen, Place: b1, Type: UsizeTy})
			fb.emitAssign(l2, Rvalue{Kind: RvLen, Place: b2, Type: UsizeTy})
			minL := fb.newTemp(UsizeTy)
			fb.emitAssign(minL, Rvalue{Kind: RvIntrinsic, Intrinsic: "usize_min", Elems: []Operand{{Kind: OpCopy, Place: l1}, {Kind: OpCopy, Place: l2}}, Type: UsizeTy})
			idxP := fb.newTemp(UsizeTy)
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idxP}, Right: Operand{Kind: OpCopy, Place: minL}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			p1 := Place{Local: b1.Local, Projs: append(append([]Projection{}, b1.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: e1}), Type: e1}
			p2 := Place{Local: b2.Local, Projs: append(append([]Projection{}, b2.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxP.Local, Type: e2}), Type: e2}
			if r1 {
				p1 = fb.refOfPlace(p1, m1)
			}
			if r2 {
				p2 = fb.refOfPlace(p2, m2)
			}
			pair := fb.newTemp(pairTy)
			fb.emitAssign(pair, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: p1}, {Kind: OpCopy, Place: p2}}, Type: pairTy})
			refOut := fb.refOfPlace(out, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, {Kind: OpCopy, Place: pair}}, Type: UnitTy})
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idxP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idxP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			return Operand{Kind: OpCopy, Place: out}
		}

	case "raw_os_error":
		if bty.Kind == TyString && len(e.Args) == 0 {
			ot := &Type{Kind: TyOption, Elem: I32Ty}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "kind":
		if bty.Kind == TyStruct && len(e.Args) == 0 {
			if st := fb.l.structMap[bty.Name]; st != nil && len(st.Fields) == 1 && st.Fields[0].Name == "kind" {
				if _, _, isStd := StdErrorMessages(bty.Name); isStd {
					// `ParseIntError::kind(&self) -> &IntErrorKind`
					kp := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "kind", Type: st.Fields[0].Type}), Type: st.Fields[0].Type}
					return Operand{Kind: OpCopy, Place: fb.refOfPlace(kp, false)}
				}
			}
		}
		if bty.Kind == TyString && len(e.Args) == 0 && fb.l.cp.Std != nil {
			if ioMod, ok := fb.l.cp.Std.Root.Types["io"].(*interp.Module); ok && ioMod != nil {
				if ekTD, ok2 := ioMod.Types["ErrorKind"].(*interp.TypeDef); ok2 {
					ekTy := fb.l.instantiateTypeDef(ekTD, nil)
					otherIdx := 0
					if en := fb.l.enumMap[ekTy.Name]; en != nil {
						for vi, v := range en.Variants {
							if v.Name == "Other" {
								otherIdx = vi
								break
							}
						}
					}
					tmp := fb.newTemp(ekTy)
					fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: ekTy.Name, VariantIdx: otherIdx, Type: ekTy})
					return Operand{Kind: OpCopy, Place: tmp}
				}
			}
		}

	case "copy_within":
		if (bty.Kind == TySlice || bty.Kind == TyVec || bty.Kind == TyArray) && len(e.Args) == 2 {
			slOp := fb.placeAsSlice(base, true)
			dstIdx := fb.coerce(fb.lowerExpr(e.Args[1], UsizeTy), UsizeTy)
			if rng, isRng := unwrapParens(e.Args[0]).(*syntax.RangeExpr); isRng {
				var loOp, hiOp Operand
				if rng.Lo != nil {
					loOp = fb.coerce(fb.lowerExpr(rng.Lo, UsizeTy), UsizeTy)
				} else {
					loOp = fb.intOp(0, UsizeTy)
				}
				elems := []Operand{slOp, loOp, dstIdx}
				intr := "slice_copy_within"
				if rng.Inclusive {
					intr = "slice_copy_within_inclusive"
				}
				if rng.Hi != nil {
					hiOp = fb.coerce(fb.lowerExpr(rng.Hi, UsizeTy), UsizeTy)
					elems = append(elems, hiOp)
				}
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: elems, Type: UnitTy})
				return fb.unitOp()
			}
		}

	case "transpose":
		if bty.Kind == TyOption && bty.Elem != nil && bty.Elem.Kind == TyResult && len(e.Args) == 0 {
			optOk := &Type{Kind: TyOption, Elem: bty.Elem.Ok}
			rt := &Type{Kind: TyResult, Ok: optOk, Err: bty.Elem.Err}
			res := fb.newTemp(rt)
			cond := fb.newTemp(BoolTy)
			refP := fb.refOfPlace(base, false)
			fb.emitAssign(cond, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_is_some", Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: BoolTy})
			someBB, noneBB, okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cond}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = noneBB
			noneV := fb.newTemp(optOk)
			fb.emitAssign(noneV, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: optOk})
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: noneV}}, Type: rt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = someBB
			inner := fb.newTemp(bty.Elem)
			fb.emitAssign(inner, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_unwrap", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: bty.Elem})
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: inner, Type: I32Ty})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
			fb.cur = okBB
			okV := Place{Local: inner.Local, Projs: []Projection{{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: bty.Elem.Ok}}, Type: bty.Elem.Ok}
			someV := fb.newTemp(optOk)
			fb.emitAssign(someV, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: okV}}, Type: optOk})
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: someV}}, Type: rt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = errBB
			errV := Place{Local: inner.Local, Projs: []Projection{{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: bty.Elem.Err}}, Type: bty.Elem.Err}
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{{Kind: OpCopy, Place: errV}}, Type: rt})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}
		if bty.Kind == TyResult && bty.Ok != nil && bty.Ok.Kind == TyOption && len(e.Args) == 0 {
			resT := &Type{Kind: TyResult, Ok: bty.Ok.Elem, Err: bty.Err}
			ot := &Type{Kind: TyOption, Elem: resT}
			res := fb.newTemp(ot)
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
			okBB, errBB, someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
			fb.cur = errBB
			errV := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: bty.Err}), Type: bty.Err}
			rErr := fb.newTemp(resT)
			fb.emitAssign(rErr, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{{Kind: OpCopy, Place: errV}}, Type: resT})
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: rErr}}, Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = okBB
			okV := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: bty.Ok}), Type: bty.Ok}
			isS := fb.newTemp(BoolTy)
			refOk := fb.refOfPlace(okV, false)
			fb.emitAssign(isS, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_is_some", Elems: []Operand{{Kind: OpCopy, Place: refOk}}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: isS}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
			fb.cur = noneBB
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = someBB
			val := fb.newTemp(bty.Ok.Elem)
			fb.emitAssign(val, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_unwrap", Elems: []Operand{{Kind: OpCopy, Place: okV}}, Type: bty.Ok.Elem})
			rOk := fb.newTemp(resT)
			fb.emitAssign(rOk, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: val}}, Type: resT})
			fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: rOk}}, Type: ot})
			fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
			fb.cur = joinBB
			return Operand{Kind: OpCopy, Place: res}
		}

	case "trim_matches", "trim_end_matches", "trim_start_matches", "trim_left_matches", "trim_right_matches":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 1 {
			s := Operand{Kind: OpCopy, Place: base}
			if bty.Kind == TyString {
				s = fb.coerce(s, StrTy)
			}
			sPlace := fb.toPlace(s)
			trimStart := e.Method == "trim_start_matches" || e.Method == "trim_left_matches" || e.Method == "trim_matches"
			trimEnd := e.Method == "trim_end_matches" || e.Method == "trim_right_matches" || e.Method == "trim_matches"
			isClosureArg := false
			if _, okCl := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); okCl {
				isClosureArg = true
			}
			var pat Operand
			isFnArg := isClosureArg
			if !isClosureArg {
				pat = fb.lowerExpr(e.Args[0], nil)
				if pat.Type() != nil && (pat.Type().Kind == TyFnPtr || (pat.Type().Kind == TyStruct && fb.l.closureTypes[pat.Type().Name] != nil)) {
					isFnArg = true
				}
			}
			isCharSlice := !isFnArg && pat.Type() != nil && (pat.Type().Kind == TySlice || pat.Type().Kind == TyArray || (pat.Type().Kind == TyRef && pat.Type().Elem != nil && (pat.Type().Elem.Kind == TySlice || pat.Type().Elem.Kind == TyArray)))
			if isFnArg || isCharSlice {
				// Use `str_char_indices` to find trimmed byte bounds `(start..end)` cleanly for UTF-8.
				pairTy := &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, CharTy}}
				ciTy := &Type{Kind: TyVec, Elem: pairTy}
				cis := fb.newTemp(ciTy)
				fb.emitAssign(cis, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_char_indices", Elems: []Operand{{Kind: OpCopy, Place: sPlace}}, Type: ciTy})
				nP := fb.newTemp(UsizeTy)
				fb.emitAssign(nP, Rvalue{Kind: RvLen, Place: cis, Type: UsizeTy})
				sLen := fb.newTemp(UsizeTy)
				fb.emitAssign(sLen, Rvalue{Kind: RvLen, Place: sPlace, Type: UsizeTy})
				startIdx := fb.newTemp(UsizeTy)
				fb.emitAssign(startIdx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
				endIdx := fb.newTemp(UsizeTy)
				fb.emitAssign(endIdx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nP}, Type: UsizeTy})
				checkMatch := func(chOp Operand) Operand {
					if isFnArg {
						if isClosureArg {
							return fb.applyMapper(e.Args[0], chOp, BoolTy, e.Pos)
						}
						return fb.lowerIndirectCallOps(pat, []Operand{chOp}, BoolTy, e.Pos)
					}
					// char in slice/array
					slP := fb.derefPlaceIfRef(fb.toPlace(pat))
					slLen := fb.newTemp(UsizeTy)
					fb.emitAssign(slLen, Rvalue{Kind: RvLen, Place: slP, Type: UsizeTy})
					k := fb.newTemp(UsizeTy)
					fb.emitAssign(k, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
					found := fb.newTemp(BoolTy)
					fb.emitAssign(found, Rvalue{Kind: RvUse, Left: fb.boolOp(false), Type: BoolTy})
					cBB, bBB, hitBB, stepBB, doneBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
					fb.terminate(Terminator{Kind: TermGoto, Target: cBB})
					fb.cur = cBB
					lt := fb.newTemp(BoolTy)
					fb.emitAssign(lt, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: k}, Right: Operand{Kind: OpCopy, Place: slLen}, Type: BoolTy})
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: lt}, Targets: []SwitchTarget{{Value: 1, Target: bBB}}, Otherwise: doneBB})
					fb.cur = bBB
					el := Place{Local: slP.Local, Projs: append(append([]Projection{}, slP.Projs...), Projection{Kind: ProjIndex, IndexLocal: k.Local, Type: CharTy}), Type: CharTy}
					eq := fb.newTemp(BoolTy)
					fb.emitAssign(eq, Rvalue{Kind: RvBinary, Op: "==", Left: chOp, Right: Operand{Kind: OpCopy, Place: el}, Type: BoolTy})
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: eq}, Targets: []SwitchTarget{{Value: 1, Target: hitBB}}, Otherwise: stepBB})
					fb.cur = hitBB
					fb.emitAssign(found, Rvalue{Kind: RvUse, Left: fb.boolOp(true), Type: BoolTy})
					fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
					fb.cur = stepBB
					nk := fb.newTemp(UsizeTy)
					fb.emitAssign(nk, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: k}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
					fb.emitAssign(k, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nk}, Type: UsizeTy})
					fb.terminate(Terminator{Kind: TermGoto, Target: cBB})
					fb.cur = doneBB
					return Operand{Kind: OpCopy, Place: found}
				}
				if trimStart {
					cBB, bBB, incBB, doneBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
					fb.terminate(Terminator{Kind: TermGoto, Target: cBB})
					fb.cur = cBB
					lt := fb.newTemp(BoolTy)
					fb.emitAssign(lt, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: startIdx}, Right: Operand{Kind: OpCopy, Place: endIdx}, Type: BoolTy})
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: lt}, Targets: []SwitchTarget{{Value: 1, Target: bBB}}, Otherwise: doneBB})
					fb.cur = bBB
					chP := Place{Local: cis.Local, Projs: []Projection{{Kind: ProjIndex, IndexLocal: startIdx.Local, Type: pairTy}, {Kind: ProjField, FieldIdx: 1, Type: CharTy}}, Type: CharTy}
					m := checkMatch(Operand{Kind: OpCopy, Place: chP})
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: m, Targets: []SwitchTarget{{Value: 1, Target: incBB}}, Otherwise: doneBB})
					fb.cur = incBB
					ns := fb.newTemp(UsizeTy)
					fb.emitAssign(ns, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: startIdx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
					fb.emitAssign(startIdx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: ns}, Type: UsizeTy})
					fb.terminate(Terminator{Kind: TermGoto, Target: cBB})
					fb.cur = doneBB
				}
				if trimEnd {
					cBB, bBB, decBB, doneBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
					fb.terminate(Terminator{Kind: TermGoto, Target: cBB})
					fb.cur = cBB
					gt := fb.newTemp(BoolTy)
					fb.emitAssign(gt, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: endIdx}, Right: Operand{Kind: OpCopy, Place: startIdx}, Type: BoolTy})
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: gt}, Targets: []SwitchTarget{{Value: 1, Target: bBB}}, Otherwise: doneBB})
					fb.cur = bBB
					prevIdx := fb.newTemp(UsizeTy)
					fb.emitAssign(prevIdx, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: endIdx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
					chP := Place{Local: cis.Local, Projs: []Projection{{Kind: ProjIndex, IndexLocal: prevIdx.Local, Type: pairTy}, {Kind: ProjField, FieldIdx: 1, Type: CharTy}}, Type: CharTy}
					m := checkMatch(Operand{Kind: OpCopy, Place: chP})
					fb.terminate(Terminator{Kind: TermSwitchInt, Discr: m, Targets: []SwitchTarget{{Value: 1, Target: decBB}}, Otherwise: doneBB})
					fb.cur = decBB
					fb.emitAssign(endIdx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: prevIdx}, Type: UsizeTy})
					fb.terminate(Terminator{Kind: TermGoto, Target: cBB})
					fb.cur = doneBB
				}
				loByte := fb.newTemp(UsizeTy)
				hiByte := fb.newTemp(UsizeTy)
				// Compute byte offsets from char_indices
				loLt := fb.newTemp(BoolTy)
				fb.emitAssign(loLt, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: startIdx}, Right: Operand{Kind: OpCopy, Place: nP}, Type: BoolTy})
				loInBB, loEndBB, loJoinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: loLt}, Targets: []SwitchTarget{{Value: 1, Target: loInBB}}, Otherwise: loEndBB})
				fb.cur = loInBB
				loP := Place{Local: cis.Local, Projs: []Projection{{Kind: ProjIndex, IndexLocal: startIdx.Local, Type: pairTy}, {Kind: ProjField, FieldIdx: 0, Type: UsizeTy}}, Type: UsizeTy}
				fb.emitAssign(loByte, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: loP}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: loJoinBB})
				fb.cur = loEndBB
				fb.emitAssign(loByte, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: sLen}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: loJoinBB})
				fb.cur = loJoinBB

				hiLt := fb.newTemp(BoolTy)
				fb.emitAssign(hiLt, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: endIdx}, Right: Operand{Kind: OpCopy, Place: nP}, Type: BoolTy})
				hiInBB, hiEndBB, hiJoinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hiLt}, Targets: []SwitchTarget{{Value: 1, Target: hiInBB}}, Otherwise: hiEndBB})
				fb.cur = hiInBB
				hiP := Place{Local: cis.Local, Projs: []Projection{{Kind: ProjIndex, IndexLocal: endIdx.Local, Type: pairTy}, {Kind: ProjField, FieldIdx: 0, Type: UsizeTy}}, Type: UsizeTy}
				fb.emitAssign(hiByte, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: hiP}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: hiJoinBB})
				fb.cur = hiEndBB
				fb.emitAssign(hiByte, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: sLen}, Type: UsizeTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: hiJoinBB})
				fb.cur = hiJoinBB

				res := fb.newTemp(StrTy)
				fb.emitAssign(res, Rvalue{Kind: RvSlice, Place: sPlace, HasLo: true, HasHi: true, Left: Operand{Kind: OpCopy, Place: loByte}, Right: Operand{Kind: OpCopy, Place: hiByte}, Type: StrTy})
				return Operand{Kind: OpCopy, Place: res}
			}
			cur := Operand{Kind: OpCopy, Place: sPlace}
			if trimStart {
				tmp := fb.newTemp(StrTy)
				if pat.Type() != nil && pat.Type().Kind == TyChar {
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_trim_start_char", Elems: []Operand{cur, pat}, Type: StrTy})
				} else {
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_trim_start_str", Elems: []Operand{cur, fb.coerce(pat, StrTy)}, Type: StrTy})
				}
				cur = Operand{Kind: OpCopy, Place: tmp}
			}
			if trimEnd {
				tmp := fb.newTemp(StrTy)
				if pat.Type() != nil && pat.Type().Kind == TyChar {
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_trim_end_char", Elems: []Operand{cur, pat}, Type: StrTy})
				} else {
					fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_trim_end_str", Elems: []Operand{cur, fb.coerce(pat, StrTy)}, Type: StrTy})
				}
				cur = Operand{Kind: OpCopy, Place: tmp}
			}
			return cur
		}

	case "display", "as_os_str", "to_string_lossy":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 0 {
			s := fb.coerce(Operand{Kind: OpCopy, Place: base}, StrTy)
			// `os.to_string_lossy()` is a Cow<'_, str> (MIR's OsStr / Path is
			// valid UTF-8 already, so it borrows), also when nothing is
			// wanted (clap's `.map(|dv| dv.to_string_lossy())` whose items a
			// later `match .. { Cow::Borrowed(_) => dv, .. }` returns).
			if e.Method == "to_string_lossy" && (want == nil || want.Kind == TyEnum && strings.HasSuffix(want.Name, "Cow__str")) {
				cowTy := want
				if cowTy == nil {
					cowPath := &syntax.Path{Segments: []syntax.PathSegment{{Name: "std"}, {Name: "borrow"}, {Name: "Cow"}}}
					if td, ok := fb.l.cp.ResolveType(cowPath, fb.mod).(*interp.TypeDef); ok && td.Kind == interp.TDEnum {
						cowTy = fb.l.instantiateTypeDef(td, []*Type{StrTy})
					}
				}
				if cowTy != nil {
					tmp := fb.newTemp(cowTy)
					fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: cowTy.Name, VariantIdx: 0, Elems: []Operand{s}, Type: cowTy})
					return Operand{Kind: OpCopy, Place: tmp}
				}
			}
			return s
		}

	case "to_str":
		if (bty.Kind == TyStr || bty.Kind == TyString) && len(e.Args) == 0 {
			s := fb.coerce(Operand{Kind: OpCopy, Place: base}, StrTy)
			ot := &Type{Kind: TyOption, Elem: StrTy}
			tmp := fb.newTemp(ot)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{s}, Type: ot})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "into_string":
		if bty.Kind == TyStr && len(e.Args) == 0 {
			// `Box<str>::into_string`
			tmp := fb.newTemp(StringTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: StringTy})
			return Operand{Kind: OpCopy, Place: tmp}
		}
		if bty.Kind == TyString && len(e.Args) == 0 {
			rt := &Type{Kind: TyResult, Ok: StringTy, Err: StringTy}
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "entry":
		if bty.Kind == TyHashMap && len(e.Args) == 1 {
			key := fb.coerce(fb.lowerExpr(e.Args[0], bty.Key), bty.Key)
			keyP := fb.toPlace(key)
			mapRef := fb.refOfPlace(base, true)
			var entryTD *interp.TypeDef
			if fb.l.cp.Std != nil {
				if cm, ok := fb.l.cp.Std.Root.Types["collections"].(*interp.Module); ok {
					if hm, ok := cm.Types["hash_map"].(*interp.Module); ok {
						entryTD, _ = hm.Types["Entry"].(*interp.TypeDef)
					}
				}
			}
			if entryTD != nil {
				entryTy := fb.l.instantiateTypeDef(entryTD, []*Type{bty.Key, bty.Val})
				occTy := fb.l.ensureMapEntryType(true, bty)
				vacTy := fb.l.ensureMapEntryType(false, bty)
				res := fb.newTemp(entryTy)
				cond := fb.newTemp(BoolTy)
				fb.emitAssign(cond, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_contains_key", Elems: []Operand{{Kind: OpCopy, Place: mapRef}, {Kind: OpCopy, Place: keyP}}, Type: BoolTy})
				occBB, vacBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cond}, Targets: []SwitchTarget{{Value: 1, Target: occBB}}, Otherwise: vacBB})

				fb.cur = occBB
				occVal := fb.newTemp(occTy)
				fb.emitAssign(occVal, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: occTy.Name, Elems: []Operand{{Kind: OpCopy, Place: mapRef}, {Kind: OpCopy, Place: keyP}}, Type: occTy})
				fb.emitAssign(res, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: entryTy.Name, VariantIdx: 0, Elems: []Operand{{Kind: OpCopy, Place: occVal}}, Type: entryTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})

				fb.cur = vacBB
				vacVal := fb.newTemp(vacTy)
				fb.emitAssign(vacVal, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: vacTy.Name, Elems: []Operand{{Kind: OpCopy, Place: mapRef}, {Kind: OpCopy, Place: keyP}}, Type: vacTy})
				fb.emitAssign(res, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: entryTy.Name, VariantIdx: 1, Elems: []Operand{{Kind: OpCopy, Place: vacVal}}, Type: entryTy})
				fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})

				fb.cur = joinBB
				return Operand{Kind: OpCopy, Place: res}
			}
		}

	case "fmt":
		if len(e.Args) == 1 {
			fOp := fb.lowerExpr(e.Args[0], FormatterTy)
			fp := fb.derefPlaceIfRef(fb.toPlace(fOp))
			if fp.Type != nil && fp.Type.Kind == TyFormatter {
				// `x.fmt(f)` renders x into f's buffer with f's flags (# flag
				// included), like a Display impl delegating to its field. Inside
				// an impl of a std fmt trait that trait is in scope, so it is
				// the one called: `"Full(..)".fmt(f)` in a Debug impl quotes.
				// The field types' own impls must be monomorphized (a derived
				// Debug of HirKind reaching hir::Literal's manual impl).
				if tr := fb.implFmtTrait(); tr == "?" {
					fb.l.enqueueDebugImpls(base.Type, map[string]bool{})
				} else if st := FmtSpecTrait(tr); st != "" {
					if fn, sty, sub := fb.l.lookupFmtImpl(base.Type, st); fn != nil {
						_, _ = fb.l.enqueueFn(fn, sty, sub)
					}
				}
				fb.emitEval(Rvalue{
					Kind:      RvIntrinsic,
					Intrinsic: "fmt_delegate",
					Elems:     []Operand{{Kind: OpCopy, Place: base}, {Kind: OpCopy, Place: fp}},
					FmtPieces: []syntax.FmtPiece{{IsArg: true, Arg: 0, Spec: syntax.FmtSpec{WidthArg: -1, Prec: -1, PrecArg: -1, Trait: fb.implFmtTrait(), Runtime: true}}},
					Type:      UnitTy,
				})
				rt := fb.l.fmtResultTy()
				if want != nil && want.Kind == TyResult {
					rt = want
				}
				tmp := fb.newTemp(rt)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
				return Operand{Kind: OpCopy, Place: tmp}
			}
		}

	case "write_str":
		if len(e.Args) == 1 {
			s := fb.coerce(fb.lowerExpr(e.Args[0], StrTy), StrTy)
			if bty.Kind == TyFormatter {
				st := fb.newTemp(StringTy)
				fb.emitAssign(st, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{s}, Type: StringTy})
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "fmt_write_str", Elems: []Operand{{Kind: OpCopy, Place: base}, {Kind: OpCopy, Place: st}}, Type: UnitTy})
			} else if bty.Kind == TyString {
				refP := fb.refOfPlace(base, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: refP}, s}, Type: UnitTy})
			}
			rt := fb.l.fmtResultTy()
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "write_char":
		if len(e.Args) == 1 {
			c := fb.coerce(fb.lowerExpr(e.Args[0], CharTy), CharTy)
			if bty.Kind == TyFormatter {
				st := fb.newTemp(StringTy)
				fb.emitAssign(st, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
				refS := fb.refOfPlace(st, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push", Elems: []Operand{{Kind: OpCopy, Place: refS}, c}, Type: UnitTy})
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "fmt_write_str", Elems: []Operand{{Kind: OpCopy, Place: base}, {Kind: OpCopy, Place: st}}, Type: UnitTy})
			} else if bty.Kind == TyString {
				refP := fb.refOfPlace(base, true)
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push", Elems: []Operand{{Kind: OpCopy, Place: refP}, c}, Type: UnitTy})
			} else if bty.Kind == TyStruct || bty.Kind == TyEnum {
				// fmt::Write's provided write_char: write_str of the char's UTF-8.
				if fn, st, sub := fb.l.lookupMethod(bty, "write_str"); fn != nil {
					s := fb.newTemp(StringTy)
					fb.emitAssign(s, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
					fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(s, true)}, c}, Type: UnitTy})
					self := Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}
					return fb.emitUserCallOps(fn, st, sub, &self, []Operand{fb.coerce(Operand{Kind: OpCopy, Place: s}, StrTy)}, nil, e.Pos)
				}
			}
			rt := fb.l.fmtResultTy()
			tmp := fb.newTemp(rt)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
			return Operand{Kind: OpCopy, Place: tmp}
		}

	case "write_fmt":
		// Result of `write!(w, ...)` macro expansion: append to the writer.
		if len(e.Args) == 1 {
			s := fb.lowerExpr(e.Args[0], StringTy)
			rt := fb.l.fmtResultTy()
			if bty.Kind != TyFormatter && bty.Kind != TyString {
				rt.Err = fb.l.ioErrTy()
			}
			ok := func() Operand {
				tmp := fb.newTemp(rt)
				fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
				return Operand{Kind: OpCopy, Place: tmp}
			}
			str := fb.coerce(s, StrTy)
			switch {
			case bty.Kind == TyFormatter:
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "fmt_write_str", Elems: []Operand{{Kind: OpCopy, Place: base}, s}, Type: UnitTy})
				return ok()
			case bty.Kind == TyString:
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "string_push_str", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, str}, Type: UnitTy})
				return ok()
			case bty.Kind == TyVec && bty.Elem != nil && bty.Elem.Kind == TyU8:
				bs := fb.newTemp(&Type{Kind: TySlice, Elem: U8Ty})
				fb.emitAssign(bs, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_as_bytes", Elems: []Operand{str}, Type: bs.Type})
				fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_extend", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, {Kind: OpCopy, Place: bs}}, Type: UnitTy})
				return ok()
			case bty.Kind == TyStruct || bty.Kind == TyEnum:
				// User writers: fmt::Write::write_str, else io::Write::write_all
				// (their own, or std's loop over their write).
				for _, m := range []string{"write_str", "write_all"} {
					if fn, st, sub := fb.l.lookupMethod(bty, m); fn != nil {
						arg := str
						if m != "write_str" {
							bs := fb.newTemp(&Type{Kind: TySlice, Elem: U8Ty})
							fb.emitAssign(bs, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_as_bytes", Elems: []Operand{str}, Type: bs.Type})
							arg = Operand{Kind: OpCopy, Place: bs}
						}
						self := Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}
						return fb.emitUserCallOps(fn, st, sub, &self, []Operand{arg}, nil, e.Pos)
					}
				}
				bs := fb.newTemp(&Type{Kind: TySlice, Elem: U8Ty})
				fb.emitAssign(bs, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_as_bytes", Elems: []Operand{str}, Type: bs.Type})
				if op, ok := fb.userWriteAll(base, bty, Operand{Kind: OpCopy, Place: bs}); ok {
					return op
				}
			}
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "print_str", Elems: []Operand{s}, Type: UnitTy})
			return ok()
		}
	}

	// Deref / DerefMut auto-deref method resolution (e.g. `GenericArray<u8, N>::copy_from_slice`, `Bytes::len`, `Cow<str>::starts_with`)!
	if (bty.Kind == TyStruct || bty.Kind == TyEnum) && e.Method != "deref" && e.Method != "deref_mut" {
		var derefFn *interp.FnDef
		var derefSt *Type
		var derefSub map[string]*Type
		useMut := false
		needsMut := stdMethodNeedsMut(e.Method)
		if needsMut {
			if fn, st, sub := fb.l.lookupTraitMethod(bty, "DerefMut", "deref_mut"); fn != nil {
				derefFn, derefSt, derefSub, useMut = fn, st, sub, true
			}
		}
		if derefFn == nil {
			if fn, st, sub := fb.l.lookupTraitMethod(bty, "Deref", "deref"); fn != nil {
				derefFn, derefSt, derefSub = fn, st, sub
			} else if fn, st, sub := fb.l.lookupTraitMethod(bty, "DerefMut", "deref_mut"); fn != nil {
				derefFn, derefSt, derefSub, useMut = fn, st, sub, true
			}
		}
		if derefFn != nil {
			refP := fb.refOfPlace(base, useMut)
			selfArg := Operand{Kind: OpCopy, Place: refP}
			dOp := fb.emitUserCallOps(derefFn, derefSt, derefSub, &selfArg, nil, nil, e.Pos)
			if fb.err == nil && dOp.Type() != nil && !TypeEq(dOp.Type(), bty) {
				// `boxed.as_mut_ptr()` on a `Box<MaybeUninit<T>, A>`: MIR erases
				// MaybeUninit and the box's type arguments lose it, so the
				// checker's type of the receiver tells MaybeUninit::as_mut_ptr
				// (the target's own address) from T's.
				if (e.Method == "as_ptr" || e.Method == "as_mut_ptr") && len(e.Args) == 0 && dOp.Type().Kind == TyRef && fb.derefTargetUninit(e.Recv, derefFn) {
					pt := &Type{Kind: TyPtr, Elem: dOp.Type().Elem, Mut: e.Method == "as_mut_ptr"}
					tmp := fb.newTemp(pt)
					fb.emitAssign(tmp, Rvalue{Kind: RvCast, Left: dOp, CastTy: pt, Type: pt})
					return Operand{Kind: OpCopy, Place: tmp}
				}
				tmp := fb.toPlace(dOp)
				synName := fmt.Sprintf("__gr_deref_%d", tmp.Local)
				fb.pushScope()
				fb.bindName(synName, tmp.Local)
				res := fb.lowerMethodCall(&syntax.MethodCallExpr{
					ExprBase: syntax.ExprBase{Pos: e.Pos},
					Recv:     &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: synName}}}},
					Method:   e.Method,
					Turbo:    e.Turbo,
					Args:     e.Args,
				}, want)
				fb.popScope()
				return res
			}
		}
	}

	// An integer `Range` / `RangeInclusive` value used as an iterator
	// (`(lo..=hi).all(..)` through a binding or field): materialize its items
	// as MIR does for other iterator sources, then dispatch on that.
	if bty.Kind == TyStruct && (dynDrainMethods[e.Method] || rangeIterMethods[e.Method]) {
		if vp, ok := fb.rangeToVec(base, bty); ok {
			synName := fmt.Sprintf("__gr_range_%d", vp.Local)
			fb.pushScope()
			fb.bindName(synName, vp.Local)
			res := fb.lowerMethodCall(&syntax.MethodCallExpr{
				ExprBase: syntax.ExprBase{Pos: e.Pos},
				Recv:     &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: synName}}}},
				Method:   e.Method,
				Turbo:    e.Turbo,
				Args:     e.Args,
			}, want)
			fb.popScope()
			return res
		}
	}

	fb.fail(e.Pos, "unsupported method `%s` on type %s in MIR (in %s)", e.Method, bty, fb.fn.Name)
	return fb.unitOp()
}

// dynDrainMethods are the `self`-consuming Iterator methods that may run a
// `dyn Iterator` to completion before applying them.
var dynDrainMethods = map[string]bool{
	"map": true, "filter": true, "filter_map": true, "flat_map": true, "flatten": true,
	"enumerate": true, "chain": true, "skip": true, "step_by": true, "cloned": true,
	"copied": true, "inspect": true, "rev": true, "collect": true, "sum": true,
	"product": true, "count": true, "fold": true, "last": true, "max": true, "min": true,
	"max_by_key": true, "min_by_key": true, "max_by": true, "min_by": true,
	"for_each": true, "unzip": true, "partition": true, "peekable": true,
}

// rangeIterMethods are Iterator methods a materialized integer range value
// can take (a range is finite, so short-circuiting ones are safe too).
var rangeIterMethods = map[string]bool{
	"any": true, "all": true, "find": true, "find_map": true, "position": true,
	"rposition": true, "take": true, "take_while": true, "skip_while": true,
	"map_while": true, "zip": true, "nth": true, "scan": true, "try_fold": true,
	"try_for_each": true, "reduce": true,
}

// drainDynIter runs a `dyn Iterator` to completion through its vtable `next`,
// collecting the items into a Vec.
func (fb *fnBuilder) drainDynIter(base Place) (Place, bool) {
	def := fb.l.dynMap[base.Type.Name]
	if def == nil {
		return Place{}, false
	}
	for _, m := range def.Methods {
		if m.Name != "next" || m.Ret == nil || m.Ret.Kind != TyOption || m.Ret.Elem == nil {
			continue
		}
		vt := &Type{Kind: TyVec, Elem: m.Ret.Elem}
		outVec := fb.newTemp(vt)
		fb.emitAssign(outVec, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: vt})
		loopBB, afterCallBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
		fb.cur = loopBB
		dynVal := Operand{Kind: OpCopy, Place: base}
		optP := fb.newTemp(m.Ret)
		fb.terminate(Terminator{Kind: TermCall, DynRecv: &dynVal, DynMethod: "next", Dest: &optP, Next: afterCallBB})
		fb.cur = afterCallBB
		disc := fb.newTemp(I32Ty)
		fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: optP, Type: I32Ty})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
		fb.cur = bodyBB
		itemP := Place{Local: optP.Local, Projs: []Projection{{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: m.Ret.Elem}}, Type: m.Ret.Elem}
		vecRef := fb.refOfPlace(outVec, true)
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: vecRef}, {Kind: OpCopy, Place: itemP}}, Type: UnitTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
		fb.cur = exitBB
		return outVec, true
	}
	return Place{}, false
}

// lowerDynNth lowers `it.nth(n)` on a `dyn Iterator` lazily through its vtable
// `next`: the first n items are dropped, the (n+1)th returned; the source may
// be infinite and stays usable afterwards.
func (fb *fnBuilder) lowerDynNth(base Place, n Operand) (Operand, bool) {
	def := fb.l.dynMap[base.Type.Name]
	if def == nil {
		return Operand{}, false
	}
	for _, m := range def.Methods {
		if m.Name != "next" || m.Ret == nil || m.Ret.Kind != TyOption || m.Ret.Elem == nil {
			continue
		}
		nP := fb.newTemp(UsizeTy)
		fb.emitAssign(nP, Rvalue{Kind: RvUse, Left: n, Type: UsizeTy})
		k := fb.newTemp(UsizeTy)
		fb.emitAssign(k, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
		res := fb.newTemp(m.Ret)
		loopBB, afterBB, someBB, skipBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
		fb.cur = loopBB
		dynVal := Operand{Kind: OpCopy, Place: base}
		fb.terminate(Terminator{Kind: TermCall, DynRecv: &dynVal, DynMethod: "next", Dest: &res, Next: afterBB})
		fb.cur = afterBB
		disc := fb.newTemp(I32Ty)
		fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: res, Type: I32Ty})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: exitBB})
		fb.cur = someBB
		hit := fb.newTemp(BoolTy)
		fb.emitAssign(hit, Rvalue{Kind: RvBinary, Op: "==", Left: Operand{Kind: OpCopy, Place: k}, Right: Operand{Kind: OpCopy, Place: nP}, Type: BoolTy})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: hit}, Targets: []SwitchTarget{{Value: 1, Target: exitBB}}, Otherwise: skipBB})
		fb.cur = skipBB
		if fb.l.needsDrop(m.Ret) {
			fb.emitDropPlace(res)
		}
		if !fb.termSet(fb.cur) {
			fb.emitAssign(k, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: k}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: loopBB})
		}
		fb.cur = exitBB
		return Operand{Kind: OpCopy, Place: res}, true
	}
	return Operand{}, false
}

func (fb *fnBuilder) placeAsSlice(base Place, isMut bool) Operand {
	bty := base.Type
	st := &Type{Kind: TySlice, Elem: bty.Elem, Mut: isMut}
	if bty.Kind == TySlice {
		return Operand{Kind: OpCopy, Place: base}
	}
	refP := fb.refOfPlace(base, isMut)
	tmp := fb.newTemp(st)
	intr := "vec_as_slice"
	if bty.Kind == TyArray {
		intr = "array_as_slice"
	} else if isMut {
		intr = "vec_as_mut_slice"
	}
	fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: refP}}, Type: st})
	return Operand{Kind: OpCopy, Place: tmp}
}

// lowerStrFindPred lowers `str::find` / `str::rfind` with a `FnMut(char) -> bool`
// pattern: the byte index of the first (last) char the predicate accepts.
func (fb *fnBuilder) lowerStrFindPred(s Operand, e *syntax.MethodCallExpr, pat Operand, isClosureArg bool) Operand {
	pairTy := &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, CharTy}}
	ciTy := &Type{Kind: TyVec, Elem: pairTy}
	cis := fb.newTemp(ciTy)
	fb.emitAssign(cis, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_char_indices", Elems: []Operand{s}, Type: ciTy})
	nP := fb.newTemp(UsizeTy)
	fb.emitAssign(nP, Rvalue{Kind: RvLen, Place: cis, Type: UsizeTy})
	ot := &Type{Kind: TyOption, Elem: UsizeTy}
	res := fb.newTemp(ot)
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ot})
	rev := e.Method == "rfind"
	// Forward: k counts 0..n and j = k. Reverse: k counts n..1 and j = k - 1.
	k := fb.newTemp(UsizeTy)
	if rev {
		fb.emitAssign(k, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nP}, Type: UsizeTy})
	} else {
		fb.emitAssign(k, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
	}
	condBB, bodyBB, hitBB, stepBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = condBB
	more := fb.newTemp(BoolTy)
	if rev {
		fb.emitAssign(more, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: k}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
	} else {
		fb.emitAssign(more, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: k}, Right: Operand{Kind: OpCopy, Place: nP}, Type: BoolTy})
	}
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: more}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
	fb.cur = bodyBB
	j := k
	if rev {
		j = fb.newTemp(UsizeTy)
		fb.emitAssign(j, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: k}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	}
	pairP := Place{Local: cis.Local, Projs: []Projection{{Kind: ProjIndex, IndexLocal: j.Local, Type: pairTy}}, Type: pairTy}
	chP := Place{Local: cis.Local, Projs: []Projection{{Kind: ProjIndex, IndexLocal: j.Local, Type: pairTy}, {Kind: ProjField, FieldIdx: 1, Type: CharTy}}, Type: CharTy}
	var m Operand
	if isClosureArg {
		m = fb.applyMapper(e.Args[0], Operand{Kind: OpCopy, Place: chP}, BoolTy, e.Pos)
	} else {
		m = fb.lowerIndirectCallOps(pat, []Operand{{Kind: OpCopy, Place: chP}}, BoolTy, e.Pos)
	}
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: m, Targets: []SwitchTarget{{Value: 1, Target: hitBB}}, Otherwise: stepBB})
	fb.cur = hitBB
	idxP := Place{Local: pairP.Local, Projs: append(append([]Projection{}, pairP.Projs...), Projection{Kind: ProjField, FieldIdx: 0, Type: UsizeTy}), Type: UsizeTy}
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: idxP}}, Type: ot})
	fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
	fb.cur = stepBB
	nk := fb.newTemp(UsizeTy)
	op := "+"
	if rev {
		op = "-"
	}
	fb.emitAssign(nk, Rvalue{Kind: RvBinary, Op: op, Left: Operand{Kind: OpCopy, Place: k}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(k, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nk}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = exitBB
	return Operand{Kind: OpCopy, Place: res}
}

// lowerInsertionSort sorts a Vec or slice place in place with a stable insertion
// sort; greater(a, b) yields true when element a must come after element b.
func (fb *fnBuilder) lowerInsertionSort(base Place, bty *Type, greater func(a, b Place) Operand) {
	elemAt := func(i Place) Place {
		return Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: i.Local, Type: bty.Elem}), Type: bty.Elem}
	}
	refP := fb.refOfPlace(base, true)
	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	iP, jP, jm1 := fb.newTemp(UsizeTy), fb.newTemp(UsizeTy), fb.newTemp(UsizeTy)
	fb.emitAssign(iP, Rvalue{Kind: RvUse, Left: fb.intOp(1, UsizeTy), Type: UsizeTy})
	outerBB, startBB, innerBB, cmpBB, swapBB, stepBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: outerBB})

	fb.cur = outerBB
	more := fb.newTemp(BoolTy)
	fb.emitAssign(more, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: iP}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: more}, Targets: []SwitchTarget{{Value: 1, Target: startBB}}, Otherwise: exitBB})

	fb.cur = startBB
	fb.emitAssign(jP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: iP}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: innerBB})

	fb.cur = innerBB
	pos := fb.newTemp(BoolTy)
	fb.emitAssign(pos, Rvalue{Kind: RvBinary, Op: ">", Left: Operand{Kind: OpCopy, Place: jP}, Right: fb.intOp(0, UsizeTy), Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: pos}, Targets: []SwitchTarget{{Value: 1, Target: cmpBB}}, Otherwise: stepBB})

	fb.cur = cmpBB
	fb.emitAssign(jm1, Rvalue{Kind: RvBinary, Op: "-", Left: Operand{Kind: OpCopy, Place: jP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	gt := greater(elemAt(jm1), elemAt(jP))
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: gt, Targets: []SwitchTarget{{Value: 1, Target: swapBB}}, Otherwise: stepBB})

	fb.cur = swapBB
	fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_swap", Elems: []Operand{{Kind: OpCopy, Place: refP}, {Kind: OpCopy, Place: jm1}, {Kind: OpCopy, Place: jP}}, Type: UnitTy})
	fb.emitAssign(jP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: jm1}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: innerBB})

	fb.cur = stepBB
	nxt := fb.newTemp(UsizeTy)
	fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: iP}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(iP, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: outerBB})

	fb.cur = exitBB
}

func (fb *fnBuilder) lowerDefaultValue(ty *Type, pos syntax.Pos) Operand {
	if ty == nil {
		return fb.unitOp()
	}
	if ty.Kind == TyBox {
		el := fb.lowerDefaultValue(ty.Elem, pos)
		tmp := fb.newTemp(ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "box_new", Elems: []Operand{el}, Type: ty})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	if fn, st, sub := fb.l.lookupTraitMethod(ty, "Default", "default"); fn != nil {
		return fb.emitUserCall(fn, st, sub, nil, nil, ty, pos)
	}
	switch ty.Kind {
	case TyUnit:
		return fb.unitOp()
	case TyBool:
		return fb.boolOp(false)
	case TyChar:
		return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstChar, Type: CharTy, Char: 0}}
	case TyStr:
		return fb.strOp("")
	case TyString:
		tmp := fb.newTemp(StringTy)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_new", Type: StringTy})
		return Operand{Kind: OpCopy, Place: tmp}
	case TyHasher:
		tmp := fb.newTemp(HasherTy)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_new", Type: HasherTy})
		return Operand{Kind: OpCopy, Place: tmp}
	case TyRandomState:
		return Operand{Kind: OpCopy, Place: fb.newTemp(RandomStateTy)}
	case TySlice:
		// `<&[T]>::default()`: the empty slice (a zeroed fat pointer, len 0).
		return Operand{Kind: OpCopy, Place: fb.newTemp(ty)}
	case TyVec:
		tmp := fb.newTemp(ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_new", Type: ty})
		return Operand{Kind: OpCopy, Place: tmp}
	case TyHashMap:
		tmp := fb.newTemp(ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_new", Type: ty})
		return Operand{Kind: OpCopy, Place: tmp}
	case TyHashSet:
		tmp := fb.newTemp(ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_new", Type: ty})
		return Operand{Kind: OpCopy, Place: tmp}
	case TyOption:
		tmp := fb.newTemp(ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ty})
		return Operand{Kind: OpCopy, Place: tmp}
	case TyTuple:
		elems := make([]Operand, len(ty.Elems))
		for i, et := range ty.Elems {
			elems[i] = fb.lowerDefaultValue(et, pos)
		}
		tmp := fb.newTemp(ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: elems, Type: ty})
		return Operand{Kind: OpCopy, Place: tmp}
	case TyArray:
		el := fb.lowerDefaultValue(ty.Elem, pos)
		tmp := fb.newTemp(ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvRepeat, Left: el, RepeatLen: ty.Len, Type: ty})
		return Operand{Kind: OpCopy, Place: tmp}
	case TyBox:
		el := fb.lowerDefaultValue(ty.Elem, pos)
		tmp := fb.newTemp(ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "box_new", Elems: []Operand{el}, Type: ty})
		return Operand{Kind: OpCopy, Place: tmp}
	case TyRc:
		el := fb.lowerDefaultValue(ty.Elem, pos)
		tmp := fb.newTemp(ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_new", Elems: []Operand{el}, Type: ty})
		return Operand{Kind: OpCopy, Place: tmp}
	case TyCell, TyRefCell, TyUnsafeCell:
		el := fb.lowerDefaultValue(ty.Elem, pos)
		tmp := fb.newTemp(ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_new", Elems: []Operand{el}, Type: ty})
		return Operand{Kind: OpCopy, Place: tmp}
	case TyAtomic:
		el := fb.lowerDefaultValue(ty.Elem, pos)
		tmp := fb.newTemp(ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "atomic_new", Elems: []Operand{el}, Type: ty})
		return Operand{Kind: OpCopy, Place: tmp}
	case TyMutex, TyRwLock:
		el := fb.lowerDefaultValue(ty.Elem, pos)
		intr := "mutex_new"
		if ty.Kind == TyRwLock {
			intr = "rwlock_new"
		}
		tmp := fb.newTemp(ty)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{el}, Type: ty})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	if ty.IsInt() {
		return fb.intOp(0, ty)
	}
	if ty.IsFloat() {
		return fb.floatOp(0, ty)
	}
	// Fallback zero-initialized temp for user structs with #[derive(Default)]
	if ty.Kind == TyStruct {
		if st := fb.l.structMap[ty.Name]; st != nil {
			elems := make([]Operand, len(st.Fields))
			for i, f := range st.Fields {
				elems[i] = fb.lowerDefaultValue(f.Type, pos)
			}
			tmp := fb.newTemp(ty)
			fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: ty.Name, Elems: elems, Type: ty})
			return Operand{Kind: OpCopy, Place: tmp}
		}
	}
	// `#[derive(Default)]` on an enum: its `#[default]` unit variant.
	if ty.Kind == TyEnum {
		if td := fb.l.enumDefs[ty.Name]; td != nil {
			if ei, ok := td.Item.(*syntax.EnumItem); ok {
				for vi, v := range ei.Variants {
					for _, a := range v.Attrs {
						if a.Path == "default" {
							tmp := fb.newTemp(ty)
							fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: ty.Name, VariantIdx: vi, Type: ty})
							return Operand{Kind: OpCopy, Place: tmp}
						}
					}
				}
			}
		}
	}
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
		if exp := fb.l.cp.ExpandExprMacro(mac, fb.mod); exp != nil {
			if be, ok := exp.(*syntax.BuiltinExpr); ok && be.Name == "panic" {
				return fb.lowerExpr(be, want)
			}
		}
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
		return fb.fillVec(el, cnt, true)
	case *syntax.ArrayExpr:
		ops := make([]Operand, len(a.Elems))
		fromElem := ew == nil
		for i, el := range a.Elems {
			elWant := ew
			if fromElem && (isDefaultGenericTy(elWant) || elWant != nil && elWant.Kind == TyResult) {
				// A `None` placeholder does not type the rest; nor does `Ok(2)`
				// (its Err is a placeholder): the elements are merged below.
				elWant = nil
			}
			ops[i] = fb.lowerExpr(el, elWant)
			t := ops[i].Type()
			if ew == nil && t != nil {
				ew = t
			} else if fromElem && t != nil && isDefaultGenericTy(ew) && !isDefaultGenericTy(t) && t.Kind == ew.Kind {
				ew = t
			} else if fromElem && t != nil && ew.Kind == TyResult && t.Kind == TyResult {
				if r := refineMergedType(ew, t); r != nil {
					ew = r
				}
			}
		}
		for i := range ops {
			if t := ops[i].Type(); fromElem && ew != nil && t != nil && !TypeEq(t, ew) && (isDefaultGenericTy(t) || t.Kind == TyResult) && t.Kind == ew.Kind && ops[i].Kind != OpConst && len(ops[i].Place.Projs) == 0 {
				// `vec![None, Some(s)]` / `vec![Ok(2), Err(3)]`: placeholders
				// take the merged type.
				fb.retypeLocalEverywhere(ops[i].Place.Local, ew)
				ops[i].Place.Type = ew
			}
			if ew != nil {
				ops[i] = fb.coerce(ops[i], ew)
			}
		}
		if ew == nil {
			ew = I32Ty
		}
		vt := &Type{Kind: TyVec, Elem: ew}
		tmp := fb.newTemp(vt)
		// rustc builds the literal from a boxed array: capacity is exactly len.
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_with_capacity", Elems: []Operand{fb.intOp(int64(len(ops)), UsizeTy)}, Type: vt})
		refTmp := fb.refOfPlace(tmp, true)
		for _, op := range ops {
			fb.markMoved(op)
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

// lowerOrdSelect lowers Ord::max / Ord::min / Ord::clamp on a non-numeric
// receiver through the type's own `<` / `>` (std: max keeps the second
// operand on ties, min the first).
func (fb *fnBuilder) lowerOrdSelect(base Place, bty *Type, e *syntax.MethodCallExpr) Operand {
	pos := e.Pos
	seq := strconv.Itoa(len(fb.fn.Locals))
	bindTemp := func(name string, op Operand) syntax.Expr {
		t := fb.newTemp(bty)
		fb.emitAssign(t, Rvalue{Kind: RvUse, Left: op, Type: bty})
		fb.markMoved(op)
		fb.bindName(name, t.Local)
		return &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: pos}, Path: &syntax.Path{Pos: pos, Segments: []syntax.PathSegment{{Name: name}}}}
	}
	block := func(x syntax.Expr) *syntax.BlockExpr {
		return &syntax.BlockExpr{ExprBase: syntax.ExprBase{Pos: pos}, Stmts: []syntax.Stmt{&syntax.ExprStmt{Expr: x}}}
	}
	ifElse := func(op string, l, r, then, els syntax.Expr) syntax.Expr {
		cond := &syntax.BinaryExpr{ExprBase: syntax.ExprBase{Pos: pos}, Op: op, L: l, R: r}
		return &syntax.IfExpr{ExprBase: syntax.ExprBase{Pos: pos}, Cond: cond, Then: block(then), Else: block(els)}
	}
	fb.pushScope()
	defer fb.popScope()
	a := bindTemp("__ord_a_"+seq, Operand{Kind: OpCopy, Place: base})
	b := bindTemp("__ord_b_"+seq, fb.coerce(fb.lowerExpr(e.Args[0], bty), bty))
	var x syntax.Expr
	switch e.Method {
	case "max":
		x = ifElse(">", a, b, a, b)
	case "min":
		x = ifElse("<=", a, b, a, b)
	default: // clamp(lo, hi)
		hi := bindTemp("__ord_c_"+seq, fb.coerce(fb.lowerExpr(e.Args[1], bty), bty))
		// Ord::clamp / f64::clamp panic unless `min <= max` (false with NaN).
		msg := "assertion failed: min <= max"
		if bty.IsFloat() {
			msg = "min > max, or either was NaN"
		}
		fb.lowerExpr(&syntax.IfExpr{ExprBase: syntax.ExprBase{Pos: pos},
			Cond: &syntax.BinaryExpr{ExprBase: syntax.ExprBase{Pos: pos}, Op: "<=", L: b, R: hi},
			Then: &syntax.BlockExpr{ExprBase: syntax.ExprBase{Pos: pos}},
			Else: block(&syntax.BuiltinExpr{ExprBase: syntax.ExprBase{Pos: pos}, Name: "panic", Text: msg})}, UnitTy)
		x = ifElse("<", a, b, b, ifElse(">", a, hi, hi, a))
	}
	return fb.lowerExpr(x, bty)
}

// builtinOrd reports whether t's ordering is the one MIR `<`/`>` implement
// structurally: numbers, char, bool, strings, tuples/arrays/slices/Vec/
// Option/Result of such types, and structs/enums whose PartialOrd is
// derived over such fields.
func (l *lowerer) builtinOrd(t *Type) bool {
	return l.builtinOrdSeen(t, map[string]bool{})
}

func (l *lowerer) builtinOrdSeen(t *Type, seen map[string]bool) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case TyBool, TyChar, TyStr, TyString:
		return true
	case TyRef, TyBox, TyArray, TySlice, TyVec, TyOption:
		return l.builtinOrdSeen(t.Elem, seen)
	case TyResult:
		return l.builtinOrdSeen(t.Ok, seen) && l.builtinOrdSeen(t.Err, seen)
	case TyTuple:
		for _, el := range t.Elems {
			if !l.builtinOrdSeen(el, seen) {
				return false
			}
		}
		return true
	case TyStruct, TyEnum:
		if seen[t.Name] {
			return true
		}
		seen[t.Name] = true
		td := l.structDefs[t.Name]
		if t.Kind == TyEnum {
			td = l.enumDefs[t.Name]
		}
		if td == nil || !td.Derives["PartialOrd"] {
			return false
		}
		if t.Kind == TyStruct {
			if sd := l.structMap[t.Name]; sd != nil {
				for _, f := range sd.Fields {
					if !l.builtinOrdSeen(f.Type, seen) {
						return false
					}
				}
				return true
			}
			return false
		}
		if en := l.enumMap[t.Name]; en != nil {
			for _, v := range en.Variants {
				for _, f := range v.Fields {
					if !l.builtinOrdSeen(f.Type, seen) {
						return false
					}
				}
			}
			return true
		}
		return false
	}
	return t.IsNumeric()
}

// lowerPlaceGreater lowers `*a > *b` for two places of the same type through
// the normal operator lowering (user PartialOrd impls included).
func (fb *fnBuilder) lowerPlaceGreater(a, b Place, pos syntax.Pos) Operand {
	return fb.lowerPlaceCmp(a, b, ">", pos)
}

// lowerPlaceCmp lowers `*a op *b` for two places of the same type through
// the normal operator lowering (user PartialEq / PartialOrd impls included).
func (fb *fnBuilder) lowerPlaceCmp(a, b Place, op string, pos syntax.Pos) Operand {
	rt := &Type{Kind: TyRef, Elem: a.Type}
	fb.pushScope()
	defer fb.popScope()
	bind := func(p Place) syntax.Expr {
		t := fb.newTemp(rt)
		fb.emitAssign(t, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: fb.refOfPlace(p, false)}, Type: rt})
		name := fmt.Sprintf("__gr_cmp_%d", t.Local)
		fb.bindName(name, t.Local)
		path := &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: pos}, Path: &syntax.Path{Pos: pos, Segments: []syntax.PathSegment{{Name: name}}}}
		return &syntax.UnaryExpr{ExprBase: syntax.ExprBase{Pos: pos}, Op: "*", X: path}
	}
	l, r := bind(a), bind(b)
	return fb.lowerExpr(&syntax.BinaryExpr{ExprBase: syntax.ExprBase{Pos: pos}, Op: op, L: l, R: r}, BoolTy)
}

// lowerDedupBy lowers `v.dedup_by(same_bucket)` / `v.dedup_by_key(key)` the
// way std compacts in place: each element after the first is compared with
// the last one kept (`same_bucket(&mut v[r], &mut v[w-1])`, or equal keys);
// a duplicate is dropped, a survivor moves down to v[w]; the length becomes w.
func (fb *fnBuilder) lowerDedupBy(base Place, bty *Type, e *syntax.MethodCallExpr) {
	call := func(args []Operand, want *Type) Operand {
		if cl, isCl := unwrapParens(e.Args[0]).(*syntax.ClosureExpr); isCl {
			return fb.lowerInlineClosureWithOps(cl, args, want)
		}
		return fb.lowerIndirectCallOps(fb.lowerExpr(e.Args[0], nil), args, want, e.Pos)
	}
	elemAt := func(idx Place) Place {
		return Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjIndex, IndexLocal: idx.Local, Type: bty.Elem}), Type: bty.Elem}
	}
	usize := func(p Place) Operand { return Operand{Kind: OpCopy, Place: p} }
	lenP := fb.newTemp(UsizeTy)
	fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: base, Type: UsizeTy})
	several := fb.newTemp(BoolTy)
	fb.emitAssign(several, Rvalue{Kind: RvBinary, Op: ">", Left: usize(lenP), Right: fb.intOp(1, UsizeTy), Type: BoolTy})
	loopBB, doneBB := fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: usize(several), Targets: []SwitchTarget{{Value: 1, Target: loopBB}}, Otherwise: doneBB})
	fb.cur = loopBB
	rIdx, wIdx, prev := fb.newTemp(UsizeTy), fb.newTemp(UsizeTy), fb.newTemp(UsizeTy)
	fb.emitAssign(rIdx, Rvalue{Kind: RvUse, Left: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.emitAssign(wIdx, Rvalue{Kind: RvUse, Left: fb.intOp(1, UsizeTy), Type: UsizeTy})
	condBB, bodyBB, dupBB, keepBB, copyBB, incWBB, stepBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = condBB
	lt := fb.newTemp(BoolTy)
	fb.emitAssign(lt, Rvalue{Kind: RvBinary, Op: "<", Left: usize(rIdx), Right: usize(lenP), Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: usize(lt), Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
	fb.cur = bodyBB
	fb.emitAssign(prev, Rvalue{Kind: RvBinary, Op: "-", Left: usize(wIdx), Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	cur, last := elemAt(rIdx), elemAt(prev)
	var same Operand
	if e.Method == "dedup_by" {
		same = fb.coerce(call([]Operand{{Kind: OpCopy, Place: fb.refOfPlace(cur, true)}, {Kind: OpCopy, Place: fb.refOfPlace(last, true)}}, BoolTy), BoolTy)
	} else {
		ka := fb.toPlace(call([]Operand{{Kind: OpCopy, Place: fb.refOfPlace(cur, true)}}, nil))
		kb := fb.toPlace(call([]Operand{{Kind: OpCopy, Place: fb.refOfPlace(last, true)}}, ka.Type))
		same = fb.coerce(fb.lowerPlaceCmp(ka, kb, "==", e.Pos), BoolTy)
		if fb.l.needsDrop(ka.Type) {
			fb.emitDropPlace(ka)
			fb.emitDropPlace(kb)
		}
	}
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: same, Targets: []SwitchTarget{{Value: 1, Target: dupBB}}, Otherwise: keepBB})
	fb.cur = dupBB
	if fb.l.needsDrop(bty.Elem) {
		fb.emitDropPlace(elemAt(rIdx))
	}
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
	}
	fb.cur = keepBB
	needMove := fb.newTemp(BoolTy)
	fb.emitAssign(needMove, Rvalue{Kind: RvBinary, Op: "!=", Left: usize(wIdx), Right: usize(rIdx), Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: usize(needMove), Targets: []SwitchTarget{{Value: 1, Target: copyBB}}, Otherwise: incWBB})
	fb.cur = copyBB
	fb.emitAssign(elemAt(wIdx), Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: elemAt(rIdx)}, Type: bty.Elem})
	fb.terminate(Terminator{Kind: TermGoto, Target: incWBB})
	fb.cur = incWBB
	fb.emitAssign(wIdx, Rvalue{Kind: RvBinary, Op: "+", Left: usize(wIdx), Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: stepBB})
	fb.cur = stepBB
	fb.emitAssign(rIdx, Rvalue{Kind: RvBinary, Op: "+", Left: usize(rIdx), Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
	fb.cur = exitBB
	fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_set_len", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, usize(wIdx)}, Type: UnitTy})
	fb.terminate(Terminator{Kind: TermGoto, Target: doneBB})
	fb.cur = doneBB
}

// inferFromAssocBindings infers generic params bound through associated
// type bindings of already-inferred params in gs: with `J` known,
// `J: IntoIterator<IntoIter = I>` gives `I`, and `I: Iterator<Item = T>`
// gives `T`.
func (fb *fnBuilder) inferFromAssocBindings(gs *syntax.Generics, gset map[string]bool, inferred map[string]*Type) {
	if gs == nil {
		return
	}
	apply := func(param string, bounds []syntax.Bound) {
		concrete := inferred[param]
		if concrete == nil {
			return
		}
		for _, b := range bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			seg := b.Trait.Segments[len(b.Trait.Segments)-1]
			if seg.Args == nil {
				continue
			}
			for _, ga := range seg.Args.Args {
				if ga.AssocName == "" || ga.Type == nil {
					continue
				}
				if at := fb.l.resolveAssocType(concrete, seg.Name, ga.AssocName); at != nil && at.Kind != TyUnit {
					fb.inferTypeParamFromAST(ga.Type, at, gset, inferred)
				}
			}
		}
	}
	for pass := 0; pass < 2; pass++ {
		for _, gp := range gs.Params {
			apply(gp.Name, gp.Bounds)
		}
		for _, wp := range gs.Where {
			if pt, ok := wp.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
				apply(pt.Path.Segments[0].Name, wp.Bounds)
			}
		}
	}
}

// lowerSplitOnce lowers `s.split_once(p)` / `s.rsplit_once(p)` for a char or
// string pattern: find (rfind) the match, then the parts before and after
// it as `Some((&str, &str))`, or None.
func (fb *fnBuilder) lowerSplitOnce(base Place, bty *Type, e *syntax.MethodCallExpr) (Operand, bool) {
	pat := fb.lowerExpr(e.Args[0], nil)
	pt := pat.Type()
	for pt != nil && pt.Kind == TyRef && pt.Elem != nil {
		pat = Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(pat))}
		pt = pt.Elem
	}
	if pt == nil || (pt.Kind != TyChar && pt.Kind != TyStr && pt.Kind != TyString) {
		return Operand{}, false
	}
	if pt.Kind == TyString {
		pat = fb.coerce(pat, StrTy)
		pt = StrTy
	}
	s := fb.newTemp(StrTy)
	fb.emitAssign(s, Rvalue{Kind: RvUse, Left: fb.coerce(Operand{Kind: OpCopy, Place: base}, StrTy), Type: StrTy})
	p := fb.newTemp(pt)
	fb.emitAssign(p, Rvalue{Kind: RvUse, Left: pat, Type: pt})
	seq := strconv.Itoa(len(fb.fn.Locals))
	sName, pName := "__so_s_"+seq, "__so_p_"+seq
	pathOf := func(n string) syntax.Expr {
		return &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Path: &syntax.Path{Pos: e.Pos, Segments: []syntax.PathSegment{{Name: n, Pos: e.Pos}}}}
	}
	fb.pushScope()
	fb.bindName(sName, s.Local)
	fb.bindName(pName, p.Local)
	find := "find"
	if e.Method == "rsplit_once" {
		find = "rfind"
	}
	ot := &Type{Kind: TyOption, Elem: UsizeTy}
	idx := fb.toPlace(fb.coerce(fb.lowerExpr(&syntax.MethodCallExpr{ExprBase: e.ExprBase, Recv: pathOf(sName), Method: find, Args: []syntax.Expr{pathOf(pName)}}, ot), ot))
	lenMethod := "len"
	if pt.Kind == TyChar {
		lenMethod = "len_utf8"
	}
	plen := fb.coerce(fb.lowerExpr(&syntax.MethodCallExpr{ExprBase: e.ExprBase, Recv: pathOf(pName), Method: lenMethod}, UsizeTy), UsizeTy)
	fb.popScope()

	tt := &Type{Kind: TyTuple, Elems: []*Type{StrTy, StrTy}}
	rt := &Type{Kind: TyOption, Elem: tt}
	res := fb.newTemp(rt)
	disc := fb.newTemp(I32Ty)
	fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: idx, Type: I32Ty})
	someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
	fb.cur = noneBB
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: rt})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = someBB
	at := Place{Local: idx.Local, Projs: append(append([]Projection{}, idx.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: UsizeTy}), Type: UsizeTy}
	i := fb.newTemp(UsizeTy)
	fb.emitAssign(i, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: at}, Type: UsizeTy})
	j := fb.newTemp(UsizeTy)
	fb.emitAssign(j, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: i}, Right: plen, Type: UsizeTy})
	before := fb.newTemp(StrTy)
	fb.emitAssign(before, Rvalue{Kind: RvSlice, Place: s, Right: Operand{Kind: OpCopy, Place: i}, HasHi: true, Type: StrTy})
	after := fb.newTemp(StrTy)
	fb.emitAssign(after, Rvalue{Kind: RvSlice, Place: s, Left: Operand{Kind: OpCopy, Place: j}, HasLo: true, Type: StrTy})
	tup := fb.newTemp(tt)
	fb.emitAssign(tup, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: []Operand{{Kind: OpCopy, Place: before}, {Kind: OpCopy, Place: after}}, Type: tt})
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{{Kind: OpCopy, Place: tup}}, Type: rt})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = joinBB
	return Operand{Kind: OpCopy, Place: res}, true
}

// uninitTy is MaybeUninit<t>'s MIR type: t itself, without drop glue, marked
// Uninit (its as_ptr points at the value).
func uninitTy(t *Type) *Type {
	if t == nil || t.Kind == TyUnit {
		return t
	}
	cp := *t
	cp.NoDrop, cp.Uninit = true, true
	return &cp
}

// hasNextBack reports whether t implements DoubleEndedIterator::next_back.
func (fb *fnBuilder) hasNextBack(t *Type) bool {
	fn, _, _ := fb.l.lookupTraitMethod(t, "DoubleEndedIterator", "next_back")
	return fn != nil
}

// implConstsFromArgs infers an impl's const params from the lowered arguments of
// an associated fn call (`[T; N]` against an argument of type `[M; 2]`).
func implConstsFromArgs(gens *syntax.Generics, params []syntax.Param, args []Operand, paramOffset int) map[string]int64 {
	cset := map[string]bool{}
	for _, gp := range gens.Params {
		if gp.Kind == syntax.ConstParam {
			cset[gp.Name] = true
		}
	}
	if len(cset) == 0 {
		return nil
	}
	out := map[string]int64{}
	for i, op := range args {
		if pi := i - paramOffset; pi >= 0 && pi < len(params) {
			inferConstParamsFromAST(params[pi].Type, op.Type(), cset, out)
		}
	}
	return out
}

// implConstsToTypeDef renames const values bound to an impl's params to the
// type definition's params, matching the impl's self type arguments by
// position (`impl<const K: usize, U> S<K, U>` binds S's N from K).
func implConstsToTypeDef(selfAST syntax.Type, td *interp.TypeDef, implConsts map[string]int64) map[string]int64 {
	pt, ok := selfAST.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	if ga == nil {
		return nil
	}
	var gparams []syntax.GenericParam
	switch it := td.Item.(type) {
	case *syntax.StructItem:
		gparams = it.Generics.Params
	case *syntax.EnumItem:
		gparams = it.Generics.Params
	}
	out := map[string]int64{}
	ai := 0
	for _, gp := range gparams {
		if gp.Kind == syntax.LifetimeParam {
			continue
		}
		for ai < len(ga.Args) && ga.Args[ai].Lifetime != "" {
			ai++
		}
		if ai >= len(ga.Args) {
			break
		}
		a := ga.Args[ai]
		ai++
		if gp.Kind != syntax.ConstParam {
			continue
		}
		name := ""
		if apt, isPT := a.Type.(*syntax.PathType); isPT && apt.Path != nil && len(apt.Path.Segments) == 1 {
			name = apt.Path.Segments[0].Name
		} else if pe, isPE := a.Const.(*syntax.PathExpr); isPE && pe.Path != nil && len(pe.Path.Segments) == 1 {
			name = pe.Path.Segments[0].Name
		}
		if v, has := implConsts[name]; has {
			out[gp.Name] = v
		}
	}
	return out
}

// refFnBoundHint is the hint for an argument to a parameter `f: &mut F` (or
// `&F`) whose F is an unbound type parameter with an Fn-trait bound
// (icu_locale_core's `for_each_subtag_str(&mut |subtag| ..)`): a reference to
// the closure type the bound describes, so the closure's params are typed.
func (fb *fnBuilder) refFnBoundHint(fn *interp.FnDef, pTy syntax.Type, gset map[string]bool, sub map[string]*Type, selfTy *Type) *Type {
	rt, ok := pTy.(*syntax.RefType)
	if !ok {
		return nil
	}
	pt, ok := rt.Elem.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 {
		return nil
	}
	name := pt.Path.Segments[0].Name
	if !gset[name] || sub[name] != nil {
		return nil
	}
	if h := fb.fnBoundHint(fn, name, gset, sub, selfTy); h != nil {
		return &Type{Kind: TyRef, Elem: h, Mut: rt.Mut}
	}
	return nil
}

// desugarIfCallee rewrites `(if c { A } else { B })(args)`, where A and B are
// paths (constructors or functions), as
// `{ let c' = c; let a0 = args0; ..; if c' { A(a0, ..) } else { B(a0, ..) } }`,
// keeping rustc's order: the callee's condition, then the arguments. nil when
// the callee has another shape.
func desugarIfCallee(ie *syntax.IfExpr, call *syntax.CallExpr) syntax.Expr {
	tailPath := func(e syntax.Expr) *syntax.PathExpr {
		b, ok := unwrapParens(e).(*syntax.BlockExpr)
		if !ok || b == nil || len(b.Stmts) != 1 {
			return nil
		}
		es, ok := b.Stmts[0].(*syntax.ExprStmt)
		if !ok || es.Semi {
			return nil
		}
		pe, _ := unwrapParens(es.Expr).(*syntax.PathExpr)
		return pe
	}
	if _, isLet := ie.Cond.(*syntax.LetExpr); isLet || ie.Else == nil {
		return nil
	}
	thenP, elseP := tailPath(ie.Then), tailPath(ie.Else)
	if thenP == nil || elseP == nil {
		return nil
	}
	pos := call.Pos
	name := func(s string) *syntax.PathExpr {
		return &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: pos}, Path: &syntax.Path{Pos: pos, Segments: []syntax.PathSegment{{Name: s, Pos: pos}}}}
	}
	stmts := []syntax.Stmt{&syntax.LetStmt{Pos: pos, Pat: &syntax.IdentPat{Name: "__gr_callee_cond", Pos: pos}, Init: ie.Cond}}
	var args []syntax.Expr
	for i, a := range call.Args {
		n := fmt.Sprintf("__gr_callee_arg%d", i)
		stmts = append(stmts, &syntax.LetStmt{Pos: pos, Pat: &syntax.IdentPat{Name: n, Pos: pos}, Init: a})
		args = append(args, name(n))
	}
	branch := func(p *syntax.PathExpr) *syntax.BlockExpr {
		c := &syntax.CallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Fn: p, Args: args}
		return &syntax.BlockExpr{ExprBase: syntax.ExprBase{Pos: pos}, Stmts: []syntax.Stmt{&syntax.ExprStmt{Expr: c}}}
	}
	stmts = append(stmts, &syntax.ExprStmt{Expr: &syntax.IfExpr{ExprBase: syntax.ExprBase{Pos: pos}, Cond: name("__gr_callee_cond"), Then: branch(thenP), Else: branch(elseP)}})
	return &syntax.BlockExpr{ExprBase: syntax.ExprBase{Pos: pos}, Stmts: stmts}
}

// mapCtorRecvWant types the receiver of `r.map(C)` wanted as Result<T, E> /
// Option<T> when C is a one-argument constructor of T (`Some`, `Box::new`, an
// enum variant, a tuple struct by name or `Self`): r is Result<A, E> /
// Option<A> with A that argument's type (`s.parse().ok().map(Self)` parses
// into the field type). nil otherwise.
func (fb *fnBuilder) mapCtorRecvWant(e *syntax.MethodCallExpr, want *Type) *Type {
	if e.Method != "map" || len(e.Args) != 1 || want == nil {
		return nil
	}
	var out *Type
	switch {
	case want.Kind == TyResult && want.Ok != nil:
		out = want.Ok
	case want.Kind == TyOption && want.Elem != nil:
		out = want.Elem
	default:
		return nil
	}
	pe, ok := unwrapParens(e.Args[0]).(*syntax.PathExpr)
	if !ok || len(pe.Path.Segments) == 0 {
		return nil
	}
	segs := pe.Path.Segments
	last := segs[len(segs)-1].Name
	var arg *Type
	switch {
	case last == "Some" && out.Kind == TyOption:
		arg = out.Elem
	case last == "new" && len(segs) >= 2 && segs[len(segs)-2].Name == "Box" && out.Kind == TyBox:
		arg = out.Elem
	case out.Kind == TyEnum:
		if en := fb.l.enumMap[out.Name]; en != nil {
			for _, v := range en.Variants {
				if v.Name == last && len(v.Fields) == 1 {
					arg = v.Fields[0].Type
					break
				}
			}
		}
	case out.Kind == TyStruct:
		sd := fb.l.structMap[out.Name]
		if sd == nil || !sd.Tuple || len(sd.Fields) != 1 {
			return nil
		}
		isSelf := len(segs) == 1 && last == "Self" && fb.selfTy != nil && TypeEq(fb.selfTy, out)
		if isSelf || strings.SplitN(sd.Rust, "<", 2)[0] == last {
			arg = sd.Fields[0].Type
		}
	}
	if arg == nil {
		return nil
	}
	if want.Kind == TyResult {
		return &Type{Kind: TyResult, Ok: arg, Err: want.Err}
	}
	return &Type{Kind: TyOption, Elem: arg}
}

// lowerNumOpsMethod lowers a std::ops trait method called by name on a
// primitive (`15_i8.add(6)`, `x.shl(2)`) to the operator.
func (fb *fnBuilder) lowerNumOpsMethod(base Place, bty *Type, e *syntax.MethodCallExpr) (Operand, bool) {
	op, known := map[string]string{"add": "+", "sub": "-", "mul": "*", "div": "/", "rem": "%", "bitand": "&", "bitor": "|", "bitxor": "^", "shl": "<<", "shr": ">>"}[e.Method]
	if !known || bty == nil || !bty.IsNumeric() || len(e.Args) != 1 {
		return Operand{}, false
	}
	at := bty
	if op == "<<" || op == ">>" {
		at = nil
	}
	rhs := fb.lowerExpr(e.Args[0], at)
	if at != nil {
		rhs = fb.coerce(rhs, at)
	}
	tmp := fb.newTemp(bty)
	fb.emitAssign(tmp, Rvalue{Kind: RvBinary, Op: op, Left: Operand{Kind: OpCopy, Place: base}, Right: rhs, Type: bty})
	return Operand{Kind: OpCopy, Place: tmp}, true
}

// stdMethodNeedsMut reports whether the std method name (on a Vec, slice,
// String or writer reached through Deref) takes `&mut self`.
func stdMethodNeedsMut(name string) bool {
	switch name {
	case "copy_from_slice", "copy_within", "fill", "fill_with", "as_mut_ptr",
		"sort", "sort_by", "sort_by_key", "sort_unstable", "sort_unstable_by", "sort_unstable_by_key",
		"sort_by_cached_key", "reverse", "swap", "rotate_left", "rotate_right", "push", "pop",
		"push_str", "clear", "truncate", "extend_from_slice", "write", "write_all", "make_ascii_lowercase",
		"make_ascii_uppercase", "select_nth_unstable", "swap_with_slice", "clone_from_slice":
		return true
	}
	return strings.HasSuffix(name, "_mut")
}

// derefRecvWantsMut reports whether e's receiver is an explicit deref of a
// user Deref type (`(*v).push(2)`, v a path) whose method takes `&mut self`
// on the target: rustc then derefs through DerefMut.
func (fb *fnBuilder) derefRecvWantsMut(e *syntax.MethodCallExpr) bool {
	u, ok := unwrapParens(e.Recv).(*syntax.UnaryExpr)
	if !ok || u.Op != "*" {
		return false
	}
	if _, isPath := unwrapParens(u.X).(*syntax.PathExpr); !isPath {
		return false
	}
	xt := fb.lowerPlace(u.X).Type
	for xt != nil && (xt.Kind == TyRef || xt.Kind == TyBox) {
		xt = xt.Elem
	}
	if xt == nil || (xt.Kind != TyStruct && xt.Kind != TyEnum) {
		return false
	}
	df, ds, dsub := fb.l.lookupTraitMethod(xt, "Deref", "deref")
	if df == nil || df.Item == nil || df.Item.Sig.Ret == nil {
		return false
	}
	target := fb.l.resolveType(df.Item.Sig.Ret, df.Mod, ds, dsub)
	for target != nil && target.Kind == TyRef {
		target = target.Elem
	}
	if target == nil {
		return false
	}
	if fn, _, _ := fb.l.lookupMethodIn(target, e.Method, fb.mod); fn != nil && fn.Item != nil {
		sp := fn.Item.Sig.SelfParam
		return sp != nil && sp.Ref && sp.Mut
	}
	return stdMethodNeedsMut(e.Method)
}

// isOwnedRvalue reports whether e produces a fresh owned value (a call,
// struct / tuple / array literal) rather than naming a place.
func isOwnedRvalue(e syntax.Expr) bool {
	switch unwrapParens(e).(type) {
	case *syntax.CallExpr, *syntax.MethodCallExpr, *syntax.StructExpr, *syntax.TupleExpr, *syntax.ArrayExpr:
		return true
	}
	return false
}

// rustTypeName renders t as std::any::type_name does: std types by their
// defining path (`alloc::string::String`, `core::option::Option<u8>`).
func rustTypeName(t *Type) string {
	if t == nil {
		return "()"
	}
	args := func(ts ...*Type) string {
		parts := make([]string, len(ts))
		for i, a := range ts {
			parts[i] = rustTypeName(a)
		}
		return "<" + strings.Join(parts, ", ") + ">"
	}
	switch t.Kind {
	case TyString:
		return "alloc::string::String"
	case TyVec:
		if t.Deque {
			return "alloc::collections::vec_deque::VecDeque" + args(t.Elem)
		}
		return "alloc::vec::Vec" + args(t.Elem)
	case TyBox:
		return "alloc::boxed::Box" + args(t.Elem)
	case TyRc:
		return "alloc::rc::Rc" + args(t.Elem)
	case TyOption:
		return "core::option::Option" + args(t.Elem)
	case TyResult:
		return "core::result::Result" + args(t.Ok, t.Err)
	case TyRefCell:
		return "core::cell::RefCell" + args(t.Elem)
	case TyCell:
		return "core::cell::Cell" + args(t.Elem)
	case TyRef:
		if t.Mut {
			return "&mut " + rustTypeName(t.Elem)
		}
		return "&" + rustTypeName(t.Elem)
	case TySlice:
		if t.Mut {
			return "&mut [" + rustTypeName(t.Elem) + "]"
		}
		return "&[" + rustTypeName(t.Elem) + "]"
	case TyStr:
		return "&str"
	case TyArray:
		return fmt.Sprintf("[%s; %d]", rustTypeName(t.Elem), t.Len)
	case TyTuple:
		parts := make([]string, len(t.Elems))
		for i, e := range t.Elems {
			parts[i] = rustTypeName(e)
		}
		if len(parts) == 1 {
			return "(" + parts[0] + ",)"
		}
		return "(" + strings.Join(parts, ", ") + ")"
	}
	return t.String()
}

// lowerAsDeref lowers `opt.as_deref()` / `res.as_deref_mut()`: the payload
// borrowed through Deref (String -> &str, Vec<T> -> &[T], Box<T> -> &T, a
// user Deref impl), the Err side (of a Result) borrowed as is.
func (fb *fnBuilder) lowerAsDeref(base Place, bty *Type, mut bool) Operand {
	isRes := bty.Kind == TyResult
	payTy, payName := bty.Elem, "val"
	if isRes {
		payTy, payName = bty.Ok, "ok"
	}
	field := func(idx int, name string, t *Type) Place {
		return Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: idx, FieldName: name, Type: t}), Type: t}
	}
	someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
	disc := fb.newTemp(I32Ty)
	fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: base, Type: I32Ty})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
	fb.cur = someBB
	p := field(0, payName, payTy)
	var target Operand
	switch payTy.Kind {
	case TyString:
		target = fb.coerce(Operand{Kind: OpCopy, Place: p}, StrTy)
	case TyVec:
		target = fb.coerce(Operand{Kind: OpCopy, Place: p}, &Type{Kind: TySlice, Elem: payTy.Elem, Mut: mut})
	case TyBox, TyRc:
		target = Operand{Kind: OpCopy, Place: fb.refOfPlace(fb.derefPlace(p), mut)}
	case TyStr, TySlice:
		// `Option<Box<str>>` / `Option<Box<[T]>>`: MIR models the boxed
		// unsized value as the fat str / slice itself.
		target = Operand{Kind: OpCopy, Place: p}
	case TyStruct, TyEnum:
		target = Operand{Kind: OpCopy, Place: fb.refOfPlace(fb.derefStructPlace(p, mut, syntax.Pos{}), mut)}
	default:
		target = Operand{Kind: OpCopy, Place: fb.refOfPlace(p, mut)}
	}
	var outTy *Type
	if isRes {
		outTy = &Type{Kind: TyResult, Ok: target.Type(), Err: &Type{Kind: TyRef, Elem: bty.Err, Mut: mut}}
	} else {
		outTy = &Type{Kind: TyOption, Elem: target.Type()}
	}
	out := fb.newTemp(outTy)
	if isRes {
		fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{target}, Type: outTy})
	} else {
		fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{target}, Type: outTy})
	}
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = noneBB
	if isRes {
		errRef := Operand{Kind: OpCopy, Place: fb.refOfPlace(field(1, "err", bty.Err), mut)}
		fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{errRef}, Type: outTy})
	} else {
		fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: outTy})
	}
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = joinBB
	return Operand{Kind: OpCopy, Place: out}
}

// immutSliceTy returns t as the unsized `[T]` type: a mutable slice view
// (TySlice with Mut) becomes the immutable one; other types are unchanged.
func immutSliceTy(t *Type) *Type {
	if t == nil || t.Kind != TySlice || !t.Mut {
		return t
	}
	cp := *t
	cp.Mut = false
	return &cp
}

// fnItemRecvWant types a generic fn item used as a method receiver
// (`multispace1::<_, ContextError>.parse_next(&mut input)`, winnow's Parser
// impl for `F: FnMut(&mut I) -> ..`): the method's arguments are what the fn
// is called with, so they bind the fn's open generics. nil when the receiver
// is no such fn item or an argument's type is not evident without lowering.
func (fb *fnBuilder) fnItemRecvWant(e *syntax.MethodCallExpr) *Type {
	pe, ok := unwrapParens(e.Recv).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(e.Args) == 0 {
		return nil
	}
	if len(pe.Path.Segments) == 1 {
		if _, isLocal := fb.lookupVarPlace(pe.Path.Segments[0].Name); isLocal {
			return nil
		}
	}
	fd, ok := fb.l.cp.ResolveValue(pe.Path, fb.mod).(*interp.FnDef)
	if !ok || fd.Item == nil || fd.Impl != nil || len(fd.Item.Sig.Params) != len(e.Args) || len(fd.Item.Sig.Generics.Params) == 0 {
		return nil
	}
	// Only a method of the blanket impl itself passes its arguments on to
	// the fn (`parse_next`); a provided one (`empty.value(true)`) does not.
	if !fb.l.blanketImplDefines(e.Method) {
		return nil
	}
	elems := make([]*Type, len(e.Args))
	for i, a := range e.Args {
		if elems[i] = fb.syntacticExprType(a); elems[i] == nil {
			return nil
		}
	}
	return &Type{Kind: TyFnPtr, Elems: elems}
}

// isPreludeCtor reports whether the one-segment path p (`Some`, `Ok`, `Err`)
// names std's Option / Result variant rather than a user item of the same
// name (`struct Ok(u32);`).
func (fb *fnBuilder) isPreludeCtor(p *syntax.Path) bool {
	switch d := fb.l.cp.ResolveValue(p, fb.mod).(type) {
	case *interp.VariantDef:
		return d.Def.Mod != nil && d.Def.Mod.Crate == fb.l.cp.Std
	case nil:
		return true
	}
	return false
}

// traitTypeArgs resolves the type arguments written on a trait path
// (`Bar<bool>`), or nil when there are none or any is a const / binding.
func (fb *fnBuilder) traitTypeArgs(ta *syntax.GenericArgs) []*Type {
	if ta == nil || ta.Paren {
		return nil
	}
	var out []*Type
	for _, a := range ta.Args {
		if a.Lifetime != "" {
			continue
		}
		if a.Type == nil || a.AssocName != "" || containsInfer(a.Type) {
			return nil
		}
		t := fb.l.resolveType(a.Type, fb.mod, fb.selfTy, fb.tyArgs)
		if t == nil {
			return nil
		}
		out = append(out, t)
	}
	return out
}

// dynOwnTraitImpl reports whether fn is an impl of trait Tr reached on a
// `dyn Tr` receiver: the object's own trait methods dispatch through its
// vtable, and an impl of the trait for the object type (only writable as a
// projection, `impl Q for <dyn Q as Mirror>::Assoc`) is never selected.
func (fb *fnBuilder) dynOwnTraitImpl(recvTy *Type, fn *interp.FnDef) bool {
	if fn == nil || fn.Impl == nil || fn.Impl.Trait == nil {
		return false
	}
	dt := recvTy
	for dt != nil && (dt.Kind == TyRef || dt.Kind == TyBox) && dt.Elem != nil {
		dt = dt.Elem
	}
	if dt == nil || dt.Kind != TyDynTrait {
		return false
	}
	def := fb.l.dynMap[dt.Name]
	return def != nil && def.Trait == fn.Impl.Trait.Name
}

// bytesArg lowers an `impl AsRef<[u8]>` argument (`&str`, `String`, `&[u8; N]`,
// `Vec<u8>`, ..) to the `&[u8]` it views.
func (fb *fnBuilder) bytesArg(op Operand) Operand {
	byteSl := &Type{Kind: TySlice, Elem: U8Ty}
	t := op.Type()
	for t != nil && t.Kind == TyRef && t.Elem != nil {
		t = t.Elem
	}
	if t != nil && (t.Kind == TyStr || t.Kind == TyString) {
		bs := fb.newTemp(byteSl)
		fb.emitAssign(bs, Rvalue{Kind: RvIntrinsic, Intrinsic: "str_as_bytes", Elems: []Operand{fb.coerce(op, StrTy)}, Type: byteSl})
		return Operand{Kind: OpCopy, Place: bs}
	}
	return fb.coerce(op, byteSl)
}

// fnPtrParamsHint is the wanted type of an argument for a `fn(A..) -> R`
// parameter whose types mention unbound generics: the parameters when all
// are known, and R with its unknown parts nil (`Result<u32, ?>`), which
// guides a closure's body without fixing its result. nil when a parameter
// is unknown.
func (fb *fnBuilder) fnPtrParamsHint(fp *syntax.FnPtrType, mod *interp.Module, selfTy *Type, unbound map[string]bool, sub map[string]*Type) *Type {
	ps := make([]*Type, len(fp.Params))
	for i, p := range fp.Params {
		if mentionsUnboundParam(p, unbound, sub) {
			return nil
		}
		ps[i] = fb.l.resolveType(p, mod, selfTy, sub)
	}
	return &Type{Kind: TyFnPtr, Elems: ps, Ret: fb.partialType(fp.Ret, mod, selfTy, unbound, sub)}
}

// partialType resolves t, leaving nil the unbound generics inside a Result,
// Option or tuple; nil when t itself is unknown or has another shape.
func (fb *fnBuilder) partialType(t syntax.Type, mod *interp.Module, selfTy *Type, unbound map[string]bool, sub map[string]*Type) *Type {
	if t == nil {
		return nil
	}
	if !mentionsUnboundParam(t, unbound, sub) {
		return fb.l.resolveType(t, mod, selfTy, sub)
	}
	switch x := t.(type) {
	case *syntax.TupleType:
		out := &Type{Kind: TyTuple, Elems: make([]*Type, len(x.Elems))}
		for i, el := range x.Elems {
			out.Elems[i] = fb.partialType(el, mod, selfTy, unbound, sub)
		}
		return out
	case *syntax.PathType:
		if x.Path == nil || len(x.Path.Segments) == 0 {
			return nil
		}
		last := x.Path.Segments[len(x.Path.Segments)-1]
		var args []syntax.Type
		if last.Args != nil {
			for _, a := range last.Args.Args {
				if a.Type != nil {
					args = append(args, a.Type)
				}
			}
		}
		switch {
		case last.Name == "Result" && len(args) == 2:
			return &Type{Kind: TyResult, Ok: fb.partialType(args[0], mod, selfTy, unbound, sub), Err: fb.partialType(args[1], mod, selfTy, unbound, sub)}
		case last.Name == "Option" && len(args) == 1:
			return &Type{Kind: TyOption, Elem: fb.partialType(args[0], mod, selfTy, unbound, sub)}
		}
	}
	return nil
}

// lowerDerivedCmp lowers `a.cmp(&b)` / `a.partial_cmp(&b)` for a struct
// deriving Ord / PartialOrd whose fields are not all builtin-ordered: the
// fields compared in declaration order by their own impls, the first
// non-Equal result winning (so later fields are never compared).
func (fb *fnBuilder) lowerDerivedCmp(base Place, bty *Type, e *syntax.MethodCallExpr) (Operand, bool) {
	td := fb.l.structDefs[bty.Name]
	sd := fb.l.structMap[bty.Name]
	need := "Ord"
	if e.Method == "partial_cmp" {
		need = "PartialOrd"
	}
	if td == nil || sd == nil || !td.Derives[need] {
		return Operand{}, false
	}
	ord := "::core::cmp::Ordering::Equal"
	result := ord
	if e.Method == "partial_cmp" {
		result = "Some(" + ord + ")"
	}
	body := result
	for i := len(sd.Fields) - 1; i >= 0; i-- {
		f := sd.Fields[i].Name
		if f == "" {
			f = strconv.Itoa(i)
		}
		cmp := fmt.Sprintf("__gr_cmp_a.%s.%s(&__gr_cmp_b.%s)", f, e.Method, f)
		body = fmt.Sprintf("match %s { %s => { %s } __gr_o => __gr_o }", cmp, result, body)
	}
	arg := fb.lowerExpr(e.Args[0], &Type{Kind: TyRef, Elem: bty})
	self := Operand{Kind: OpCopy, Place: fb.refOfPlace(base, false)}
	return fb.lowerTemplate("{ "+body+" }", []tmplBind{{"__gr_cmp_a", self}, {"__gr_cmp_b", fb.coerce(arg, &Type{Kind: TyRef, Elem: bty})}}, nil, nil, e.Pos), true
}

// inferQSelfLast orders call arguments for lowering: `<_>::default` (a fn
// item whose self type only the call's bounds fix, rayon's
// `self.fold(<_>::default, opt_fold(&op))`) and a factory closure `|| None`
// followed only by non-closure arguments (typed by `ID: Fn() -> T` once a
// later argument fixes T) come after the others. A factory closure before a
// closure stays first: `fold(|| 0u64, |acc, x| ..)` types acc through it.
// Naming a fn item or creating a closure has no effects, so the evaluation
// order is unchanged.
func inferQSelfLast(args []syntax.Expr) []int {
	order := make([]int, 0, len(args))
	var later []int
	for i, a := range args {
		switch x := unwrapParens(a).(type) {
		case *syntax.PathExpr:
			if x.Path != nil && x.Path.QSelf != nil {
				if _, inf := x.Path.QSelf.(*syntax.InferType); inf {
					later = append(later, i)
					continue
				}
			}
		case *syntax.ClosureExpr:
			if len(x.Params) == 0 && x.Ret == nil && i+1 < len(args) && !anyClosure(args[i+1:]) {
				later = append(later, i)
				continue
			}
		}
		order = append(order, i)
	}
	return append(order, later...)
}

func anyClosure(args []syntax.Expr) bool {
	for _, a := range args {
		if _, ok := unwrapParens(a).(*syntax.ClosureExpr); ok {
			return true
		}
	}
	return false
}

// callableRet is the result type of a callable value's type (a closure, fn
// pointer or `dyn Fn*`, through references), or nil.
func (l *lowerer) callableRet(t *Type) *Type {
	for t != nil && t.Kind == TyRef && t.Elem != nil {
		t = t.Elem
	}
	if t == nil {
		return nil
	}
	switch t.Kind {
	case TyFnPtr:
		return t.Ret
	case TyStruct:
		if ci := l.closureTypes[t.Name]; ci != nil {
			return ci.Ret
		}
	case TyDynTrait:
		if def := l.dynMap[t.Name]; def != nil && (def.Trait == "Fn" || def.Trait == "FnMut" || def.Trait == "FnOnce") && len(def.Methods) == 1 {
			return def.Methods[0].Ret
		}
	}
	return nil
}

// turboErrInferred reports whether t is `Result<_, _>`-shaped with the error
// argument written `_`.
func turboErrInferred(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	seg := pt.Path.Segments[len(pt.Path.Segments)-1]
	if seg.Name != "Result" || seg.Args == nil || len(seg.Args.Args) < 2 {
		return false
	}
	_, inf := seg.Args.Args[1].Type.(*syntax.InferType)
	return inf
}

// derefTargetUninit reports whether recv's Deref target, through the user
// deref fn derefFn (`fn deref(&self) -> &T` in `impl<T, A> Deref for
// Box<T, A>`), is a MaybeUninit in the checker's type of recv.
func (fb *fnBuilder) derefTargetUninit(recv syntax.Expr, derefFn *interp.FnDef) bool {
	if derefFn == nil || derefFn.Item == nil || derefFn.Impl == nil || derefFn.Item.Sig.Ret == nil {
		return false
	}
	rt, ok := derefFn.Item.Sig.Ret.(*syntax.RefType)
	if !ok {
		return false
	}
	pp, ok := rt.Elem.(*syntax.PathType)
	if !ok || pp.Path == nil || len(pp.Path.Segments) != 1 || pp.Path.Segments[0].Args != nil {
		return false
	}
	param := pp.Path.Segments[0].Name
	st, ok := derefFn.Impl.SelfAST.(*syntax.PathType)
	if !ok || st.Path == nil || len(st.Path.Segments) == 0 {
		return false
	}
	ga := st.Path.Segments[len(st.Path.Segments)-1].Args
	if ga == nil {
		return false
	}
	pos := -1
	i := 0
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if ap, ok := a.Type.(*syntax.PathType); ok && ap.Path != nil && len(ap.Path.Segments) == 1 && ap.Path.Segments[0].Name == param {
			pos = i
		}
		i++
	}
	if pos < 0 {
		return false
	}
	t := fb.l.bodyTypesOf(fb.def).exprs[unwrapParens(recv)]
	for t != nil && interp.TyShape(t) == "ref" && len(t.Args) == 1 {
		t = t.Args[0]
	}
	if t != nil && pos < len(t.Args) && t.Args[pos] != nil && t.Args[pos].Def != nil {
		return t.Args[pos].Def.Name == "MaybeUninit"
	}
	// The checker left it open (allocator_api2's `let mut boxed =
	// Self::new_uninit_in(alloc);`): read the written return type of the
	// same-impl fn the binding was initialized from.
	rp, ok := fb.letInitSelfCallRet(recv).(*syntax.PathType)
	if !ok || rp.Path == nil || len(rp.Path.Segments) == 0 {
		return false
	}
	rga := rp.Path.Segments[len(rp.Path.Segments)-1].Args
	if rga == nil {
		return false
	}
	i = 0
	for _, a := range rga.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if i == pos {
			ap, ok := a.Type.(*syntax.PathType)
			return ok && ap.Path != nil && len(ap.Path.Segments) > 0 && ap.Path.Segments[len(ap.Path.Segments)-1].Name == "MaybeUninit"
		}
		i++
	}
	return false
}

// letInitSelfCallRet returns the written return type of `Self::f` when recv
// names a binding of the current fn's body initialized by `let x =
// Self::f(..);` (f in the current impl), else nil.
func (fb *fnBuilder) letInitSelfCallRet(recv syntax.Expr) syntax.Type {
	pe, ok := unwrapParens(recv).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 || fb.def == nil || fb.def.Item == nil || fb.def.Item.Body == nil || fb.def.Impl == nil {
		return nil
	}
	name := pe.Path.Segments[0].Name
	for _, s := range fb.def.Item.Body.Stmts {
		ls, ok := s.(*syntax.LetStmt)
		if !ok || ls.Init == nil {
			continue
		}
		ip, ok := ls.Pat.(*syntax.IdentPat)
		if !ok || ip.Name != name {
			continue
		}
		ce, ok := unwrapParens(ls.Init).(*syntax.CallExpr)
		if !ok {
			return nil
		}
		cp, ok := unwrapParens(ce.Fn).(*syntax.PathExpr)
		if !ok || cp.Path == nil || len(cp.Path.Segments) != 2 || cp.Path.Segments[0].Name != "Self" {
			return nil
		}
		if f := fb.def.Impl.Fns[cp.Path.Segments[1].Name]; f != nil && f.Item != nil {
			return f.Item.Sig.Ret
		}
		return nil
	}
	return nil
}

// selfReturningRecvWant types the receiver of `Ty::new().m(..)` wanted as an
// instance of Ty when m is an inherent method returning `Self` and the
// constructor call names Ty without its generic arguments (clap's
// `RangedI64ValueParser::new().range(a..=b)` returned as
// RangedI64ValueParser<u32>): the constructed value is that instance.
func (fb *fnBuilder) selfReturningRecvWant(e *syntax.MethodCallExpr, want *Type) *Type {
	if want == nil || (want.Kind != TyStruct && want.Kind != TyEnum) {
		return nil
	}
	td := fb.l.structDefs[want.Name]
	if want.Kind == TyEnum {
		td = fb.l.enumDefs[want.Name]
	}
	if td == nil || len(td.Generics) == 0 {
		return nil
	}
	ce, ok := unwrapParens(e.Recv).(*syntax.CallExpr)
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
	tp := &syntax.Path{Pos: pe.Path.Pos, Global: pe.Path.Global, Segments: segs[:len(segs)-1]}
	if d, ok := fb.l.cp.ResolveType(tp, fb.mod).(*interp.TypeDef); !ok || d != td {
		return nil
	}
	for _, im := range td.Impls {
		if im.Trait != nil {
			continue
		}
		if fn, ok := im.Fns[e.Method]; ok && fn.Item != nil && fn.Item.Sig.SelfParam != nil && fn.Item.Sig.Ret != nil {
			if rp, ok := fn.Item.Sig.Ret.(*syntax.PathType); ok && rp.Path != nil && len(rp.Path.Segments) == 1 && rp.Path.Segments[0].Name == "Self" {
				return want
			}
			return nil
		}
	}
	return nil
}

// refImplMethod finds tr's impl for exactly the reference type rt (`impl<T:
// ?Sized + Tr> Tr for &T`), returning its method name (or the trait's
// provided one) with the impl's parameters bound.
func (l *lowerer) refImplMethod(tr *interp.TraitDef, rt *Type, name string) (*interp.FnDef, map[string]*Type) {
	for _, im := range tr.Impls {
		ref, ok := im.SelfAST.(*syntax.RefType)
		if !ok || ref.Mut != rt.Mut {
			continue
		}
		sub, ok := l.matchImplSelf(im, rt)
		if !ok {
			continue
		}
		if fn := im.Fns[name]; fn != nil {
			return fn, sub
		}
		if tf, ok := tr.Fns[name]; ok && tf.Item != nil && tf.Item.Body != nil {
			return tf, l.withTraitArgs(im, tr, rt, unshadowed(sub, tf))
		}
	}
	return nil, nil
}

// apitArgHint is the checker's type of an argument passed to an
// argument-position `impl Trait` (clap's `long_help(None)` for `impl
// IntoResettable<StyledStr>`: rustc selects the impl for `Option<&str>`, the
// only one an Option matches, which fixes the None). Closures keep their
// bound-derived hints; an unknown or placeholder type gives no hint.
func (fb *fnBuilder) apitArgHint(ae syntax.Expr) *Type {
	if _, isCl := unwrapParens(ae).(*syntax.ClosureExpr); isCl {
		return nil
	}
	t := fb.l.inferredExpr(fb.def, ae, fb.tyArgs)
	if t == nil || t.Kind == TyUnit || fb.l.holdsPlaceholder(t, 0) {
		return nil
	}
	return t
}
