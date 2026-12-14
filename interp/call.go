package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// NativeMethod implements a runtime-provided method. recv points at the
// receiver place (after auto-deref to the type that owns the method).
type NativeMethod func(in *Interp, recv *Value, args []Value, c *callCtx) Value

type callCtx struct {
	want    *Ty
	pos     syntax.Pos
	exprPos syntax.Pos
	turbo   *syntax.GenericArgs
	fr      *Frame
	name    string
	// recvRef is how the receiver expression was borrowed: 0 by value,
	// 1 `&`, 2 `&mut` (e.g. `(&mut arr).into_iter()` yields `&mut T`).
	recvRef int
}

// methodRef is a resolved method: a user function or a native.
type methodRef struct {
	fn     *FnDef
	impl   *Impl
	native NativeMethod
	// alts lists candidate impls when the type definition alone does not
	// determine the method (resolved per value in methodOf).
	alts []*methodRef
}

// Closure is a closure value.
type Closure struct {
	expr     *syntax.ClosureExpr
	captured []binding
	mod      *Module
	selfTy   *Ty
	impl     *Impl
	tyEnv    map[string]*Ty
	fn       *FnDef
	retTy    *Ty
	paramTys []*Ty
	defFr    *Frame // defining frame, for lazy generic binding
	// unowned holds captured cells the closure only reads Copy fields of
	// (edition 2021 field capture): copies it does not drop.
	unowned map[*Value]bool
	// native closures (e.g. produced by std functions)
	native NativeFn
}

const maxDepth = 100000

// ---------------------------------------------------------------------------
// Calling

func (in *Interp) callFn(c *Callable, args []Value, want *Ty, pos syntax.Pos) Value {
	switch c.Kind {
	case CUser:
		if c.Reified && c.Fn.trackCaller() {
			// Called through a fn pointer: the reify shim is not tracked, so
			// Location::caller() is the function's declaration.
			prevT := in.tracked
			in.tracked = false
			v := in.callUser(c.Fn, args, c.TyArgs, c.SelfTy, want, c.Fn.Item.ItemPos())
			in.tracked = prevT
			return v
		}
		return in.callUser(c.Fn, args, c.TyArgs, c.SelfTy, want, pos)
	case CNative:
		return c.Native(in, args, want)
	case CClosure:
		return in.callClosure(c.Closure, args, want, pos)
	case CCtor:
		return in.construct(c, args, want)
	}
	return unitV
}

func (in *Interp) construct(c *Callable, args []Value, want *Ty) Value {
	def := c.Ctor
	var fields []FieldDef
	if c.Variant >= 0 {
		fields = def.Variants[c.Variant].Fields
	} else {
		fields = def.Fields
	}
	vals := make([]Value, len(args))
	copy(vals, args)
	if len(def.Generics) == 0 || want.known() {
		env := in.adtTyEnv(def, nil, want)
		for i := range vals {
			if i < len(fields) && needsCoerce(vals[i]) {
				vals[i] = in.coerce(vals[i], in.resolveTyIn(fields[i].Type, def.Mod, env, nil))
			}
		}
	}
	if c.Variant >= 0 {
		return Value{T: VEnum, R: &Enum{Def: def, V: c.Variant, F: vals}}
	}
	return Value{T: VStruct, R: &Struct{Def: def, F: vals}}
}

func needsCoerce(v Value) bool {
	switch v.T {
	case VInt:
		return v.K == uint8(IUnk)
	case VFloat:
		return v.K == FUnk
	case VTuple, VArray, VVec, VEnum, VRef, VBox, VNative:
		return true
	case VStruct:
		s := v.Struct()
		return s.Ty == nil && len(s.F) == 0 && len(s.Def.Generics) > 0
	}
	return false
}

// callUser invokes a user-defined function. For methods args[0] is self.
func (in *Interp) callUser(fn *FnDef, args []Value, tyArgs map[string]*Ty, selfTy *Ty, want *Ty, pos syntax.Pos) Value {
	sig := &fn.Item.Sig
	if fn.Item.Body == nil {
		if fn.Trait != nil {
			fail(pos, "trait method `%s` has no body", fn.Name)
		}
		return in.callExtern(fn, args, pos)
	}
	if sig.Async {
		argsCopy := append([]Value(nil), args...)
		var tyCopy map[string]*Ty
		if tyArgs != nil {
			tyCopy = make(map[string]*Ty, len(tyArgs))
			for k, v := range tyArgs {
				tyCopy[k] = v
			}
		}
		return nativeV(&Future{
			args:     argsCopy,
			hasAwait: blockHasAwait(fn.Item.Body),
			run: func(in *Interp) Value {
				return in.callUserSync(fn, argsCopy, tyCopy, selfTy, want, pos)
			},
		})
	}
	return in.callUserSync(fn, args, tyArgs, selfTy, want, pos)
}

func (in *Interp) callUserSync(fn *FnDef, args []Value, tyArgs map[string]*Ty, selfTy *Ty, want *Ty, pos syntax.Pos) Value {
	sig := &fn.Item.Sig
	in.depth++
	if in.depth > maxDepth {
		in.g.Stdout.Flush()
		panic(&ExitError{Code: 134})
	}
	// Call-scoped interpreter state, restored on return (panics reset it
	// at the recover sites, see resetCallState).
	prevT, prevL, prevMut := in.tracked, in.trackLoc, in.mutPlace
	prevConstCall := in.constCallPos
	if in.constCheck && in.depth == 1 && pos.Line != 0 {
		in.constCallPos = pos
	}
	in.mutPlace = false
	if fn.trackCaller() {
		if !prevT {
			in.trackLoc = pos
		}
		in.tracked = true
	} else {
		in.tracked = false
	}
	fr := &Frame{mod: fn.Mod, fn: fn, impl: fn.Impl, selfTy: selfTy, args: args, want: want}
	fr.vars = make([]binding, 0, len(sig.Params)+4)
	if n := len(sig.Generics.Params); n > 0 || fn.Impl != nil && len(fn.Impl.Params) > 0 || fn.Trait != nil && len(fn.Trait.Params) > 0 {
		fr.tyEnv = make(map[string]*Ty, n+2)
		for _, g := range sig.Generics.Params {
			if g.Kind != syntax.LifetimeParam {
				fr.tyEnv[g.Name] = tyArgs[g.Name]
			}
		}
		if fn.Impl != nil {
			for _, p := range fn.Impl.Params {
				if t, ok := tyArgs[p]; ok {
					fr.tyEnv[p] = t
				} else if _, exists := fr.tyEnv[p]; !exists {
					fr.tyEnv[p] = nil
				}
			}
		}
		if fn.Trait != nil {
			for _, p := range fn.Trait.Params {
				if t, ok := tyArgs[p]; ok {
					fr.tyEnv[p] = t
				} else if _, exists := fr.tyEnv[p]; !exists {
					fr.tyEnv[p] = nil
				}
			}
		}
		for _, g := range sig.Generics.Params {
			if g.Kind == syntax.ConstParam {
				if t := tyArgs[g.Name]; t != nil && t.Const != nil {
					fr.bind(g.Name, 0, in.coerce(*t.Const, in.resolveTy(g.Type, fr)))
				} else {
					in.bindConstParam(fr, g, sig)
				}
			}
		}
		if fn.Impl != nil {
			in.bindTraitDefaultArgs(fn.Impl, fr.tyEnv)
		}
	}
	if sig.SelfParam == nil && fn.Impl != nil && fn.Impl.SelfDef != nil && fr.tyEnv != nil {
		// `LiteMap::new()` with `S = Vec<(K, V)>` and nothing pinning S: rustc
		// falls back to the type's default, so `S::EMPTY` resolves.
		in.bindImplParamDefaults(fn.Impl, fr)
	}
	if fr.selfTy == nil && fn.Impl != nil && fn.Impl.SelfDef != nil {
		fr.selfTy = defTy(fn.Impl.SelfDef)
		if len(fn.Impl.SelfDef.Generics) > 0 {
			fr.selfTy = in.implSelfTy(fn.Impl, fr)
		}
	} else if fn.Impl != nil && fn.Impl.SelfDef != nil && len(fn.Impl.SelfDef.Generics) > 0 && fr.selfTy.known() && fr.selfTy.Def == fn.Impl.SelfDef && !fullyTyped(fr.selfTy) {
		// Self named without its arguments (`Bucket::f(base)`): bind them.
		if st := in.implSelfTy(fn.Impl, fr); fullyTyped(st) {
			fr.selfTy = st
		}
	}
	if sig.SelfParam == nil && fn.Impl != nil && fn.Impl.Item != nil && fr.want.known() && !fullyTyped(fr.selfTy) {
		// `GenericArray::clone_from_slice(..)` / `Tiny::make(..)` without
		// arguments, wanted as `GenericArray<u32, U3>` (or `Result<Self, _>` /
		// `Option<Self>` of it): the want pins the impl's parameters, so the
		// return type and `Self::other(..)` calls in the body see them.
		in.bindImplParamsFromWant(fn, fr)
		for _, gp := range fn.Impl.Item.Generics.Params {
			if gp.Kind == syntax.ConstParam {
				in.implConstParam(gp.Name, fr)
				break
			}
		}
	}
	if sig.Ret != nil {
		fr.retTy = in.resolveTy(sig.Ret, fr)
	} else {
		fr.retTy = unitTy
	}
	i := 0
	if sig.SelfParam != nil {
		if len(args) == 0 {
			fail(pos, "missing self argument for `%s`", fn.Name)
		}
		self := args[0]
		if fr.selfTy == nil && fn.Trait != nil {
			fr.selfTy = defTy(typeDefOf(deref(self)))
		}
		cell := fr.bind("self", 0, self)
		in.trackSelfDrop(fr, cell, self)
		i = 1
	}
	params := sig.Params
	if len(args)-i < len(params) {
		fail(pos, "this function takes %d arguments but %d were supplied", len(params), len(args)-i)
	}
	for j := range params {
		v := args[i+j]
		if needsCoerce(v) {
			v = in.coerce(v, in.resolveTy(params[j].Type, fr))
		}
		in.bindPatValue(params[j].Pat, v, fr, pos)
		if ip, ok := params[j].Pat.(*syntax.IdentPat); ok && fnOnceType(params[j].Type, &sig.Generics) {
			fr.markOnce(in.lookupVar(fr, ip.Name, ip.Mark))
		}
	}
	if sig.VarArgs != nil {
		// `mut ap: ...`: the remaining arguments, C-promoted.
		var rest []Value
		for _, a := range args[i+len(params):] {
			rest = append(rest, cPromote(a))
		}
		in.bindPatValue(sig.VarArgs, nativeV(&VaList{args: rest}), fr, pos)
	}
	v := in.evalBlock(fn.Item.Body, fr, fr.retTy)
	if in.ctl == ctlReturn {
		v = in.ctlVal
		in.ctl = ctlNone
		in.ctlVal = Value{}
	} else if in.ctl != ctlNone {
		in.ctl = ctlNone
	}
	if len(fr.temps) > 0 {
		in.dropTemps(fr, 0)
	}
	if len(fr.drops) > 0 {
		in.runDrops(fr, 0)
	}
	if in.constCheck {
		for _, b := range fr.vars {
			in.freedCells[b.cell] = true
		}
	}
	in.depth--
	in.tracked, in.trackLoc, in.mutPlace = prevT, prevL, prevMut
	in.constCallPos = prevConstCall
	if needsCoerce(v) {
		v = in.coerce(v, fr.retTy)
	}
	return v
}

// bindConstParam infers a const generic parameter (e.g. N in [T; N]) from
// the arguments.
func (in *Interp) bindConstParam(fr *Frame, g syntax.GenericParam, sig *syntax.FnSig) {
	off := 0
	if sig.SelfParam != nil {
		off = 1
	}
	for j, p := range sig.Params {
		if n, ok := constLenFrom(p.Type, g.Name, deref(fr.args[off+j])); ok {
			fr.bind(g.Name, 0, usizeV(n))
			return
		}
	}
	// `other: TinyAsciiStr<M>` / `-> TinyAsciiStr<Q>`: the const argument at
	// that position of the argument's type, or of the wanted return type.
	for j, p := range sig.Params {
		if c, ok := structConstArg(p.Type, g.Name, in.valueTy(deref(fr.args[off+j]))); ok {
			fr.bind(g.Name, 0, in.coerce(c, in.resolveTy(g.Type, fr)))
			return
		}
	}
	if sig.Ret != nil {
		if c, ok := structConstArg(sig.Ret, g.Name, fr.want); ok {
			fr.bind(g.Name, 0, in.coerce(c, in.resolveTy(g.Type, fr)))
			return
		}
	}
	if fr.want.known() && fr.want.Def == arrayDef {
		fr.bind(g.Name, 0, usizeV(fr.want.Len))
		return
	}
	fr.bind(g.Name, 0, usizeV(0))
}

// structConstArg returns the value of the const argument that the path type t
// (`S<M>`, behind references) names name at, read from the same position of
// ty's arguments.
func structConstArg(t syntax.Type, name string, ty *Ty) (Value, bool) {
	for {
		rt, ok := t.(*syntax.RefType)
		if !ok {
			break
		}
		t = rt.Elem
	}
	for ty.known() && ty.Def == refDef && len(ty.Args) > 0 {
		ty = ty.arg(0)
	}
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 || !ty.known() {
		return Value{}, false
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	if ga == nil {
		return Value{}, false
	}
	k := 0
	for _, a := range ga.Args {
		if a.Lifetime != "" {
			continue
		}
		nm := ""
		if apt, isPT := a.Type.(*syntax.PathType); isPT && apt.Path != nil && len(apt.Path.Segments) == 1 {
			nm = apt.Path.Segments[0].Name
		} else if pe, isPE := a.Const.(*syntax.PathExpr); isPE && pe.Path != nil && len(pe.Path.Segments) == 1 {
			nm = pe.Path.Segments[0].Name
		}
		if nm == name && k < len(ty.Args) && ty.Args[k] != nil && ty.Args[k].Const != nil {
			return *ty.Args[k].Const, true
		}
		k++
	}
	return Value{}, false
}

func constLenFrom(t syntax.Type, name string, v Value) (int, bool) {
	switch t := t.(type) {
	case *syntax.RefType:
		return constLenFrom(t.Elem, name, v)
	case *syntax.ArrayType:
		if pe, ok := t.Len.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name {
			if v.T == VArray || v.T == VSlice || v.T == VVec {
				return len(v.List().E), true
			}
		}
	}
	return 0, false
}

// implConstParam computes an impl-level const generic parameter
// (`impl<const N: usize> S<N>`) from the call's self type, the receiver
// value, or the self type's declared default (`struct S<const N: usize = 3>`).
func (in *Interp) implConstParam(name string, fr *Frame) (Value, bool) {
	fn := fr.fn
	if fn == nil {
		return Value{}, false
	}
	if fn.Impl == nil || fn.Impl.Item == nil {
		if fn.Trait != nil {
			return in.traitConstParam(fn, name, fr)
		}
		return Value{}, false
	}
	var gp *syntax.GenericParam
	for i := range fn.Impl.Item.Generics.Params {
		if p := &fn.Impl.Item.Generics.Params[i]; p.Kind == syntax.ConstParam && p.Name == name {
			gp = p
		}
	}
	if gp == nil {
		return Value{}, false
	}
	ty := in.resolveTy(gp.Type, fr)
	env := map[string]*Ty{name: nil}
	if fr.selfTy.known() {
		in.unifyAST(fn.Impl.SelfAST, fr.selfTy, fn.Mod, env)
	}
	if t := env[name]; (t == nil || t.Const == nil) && fn.Item.Sig.SelfParam != nil && len(fr.args) > 0 {
		env[name] = nil
		in.unifyAST(fn.Impl.SelfAST, in.valueTy(deref(fr.args[0])), fn.Mod, env)
	}
	if t := env[name]; (t == nil || t.Const == nil) && fr.want.known() && fn.Item.Sig.Ret != nil {
		// `let [(), (), ()] = Foo::<_>::make_arr();` with `-> [(); N]`.
		env[name] = nil
		ret := fn.Item.Sig.Ret
		want := fr.want
		if pt, ok := ret.(*syntax.PathType); ok && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
			seg := pt.Path.Segments[0]
			switch {
			case seg.Name == "Self":
				ret = fn.Impl.SelfAST
			case (seg.Name == "Result" && want.Def == resultDef || seg.Name == "Option" && want.Def == optionDef) &&
				seg.Args != nil && len(seg.Args.Args) > 0 && len(want.Args) > 0 && isSelfPath(seg.Args.Args[0].Type):
				// `fn make(..) -> Result<Self, E>` wanted as `Result<Tiny<3>, _>`.
				ret, want = fn.Impl.SelfAST, want.Args[0]
			}
		}
		in.unifyAST(ret, want, fn.Mod, env)
		if t := env[name]; t != nil && t.Const != nil && ret == fn.Impl.SelfAST && fullyTyped(want) && !fullyTyped(fr.selfTy) {
			// Self was named without arguments (`Tiny::make(..)`): the wanted
			// type is Self, so `Self::other(..)` calls in this body see it too.
			fr.selfTy = want
		}
	}
	if t := env[name]; t != nil && t.Const != nil {
		return in.coerce(*t.Const, ty), true
	}
	if d := in.selfConstDefault(fn.Impl, name); d != nil {
		return in.coerce(in.evalConstExpr(d, fn.Impl.SelfDef.Mod, ty), ty), true
	}
	return Value{}, false
}

// bindImplParamsFromWant binds the impl's still-unbound type parameters of
// an associated fn called without type arguments by unifying its return
// type (`Self`, `GenericArray<T, N>`, `Result<Self, E>`, `Option<Self>`)
// with the wanted type, and refreshes the frame's self type.
func (in *Interp) bindImplParamsFromWant(fn *FnDef, fr *Frame) {
	ret := fn.Item.Sig.Ret
	want := fr.want
	if ret == nil || fn.Impl.SelfAST == nil {
		return
	}
	if pt, ok := ret.(*syntax.PathType); ok && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
		seg := pt.Path.Segments[0]
		switch {
		case seg.Name == "Self":
			ret = fn.Impl.SelfAST
		case (seg.Name == "Result" && want.Def == resultDef || seg.Name == "Option" && want.Def == optionDef) &&
			seg.Args != nil && len(seg.Args.Args) > 0 && len(want.Args) > 0 && isSelfPath(seg.Args.Args[0].Type):
			ret, want = fn.Impl.SelfAST, want.Args[0]
		}
	}
	env := map[string]*Ty{}
	for _, p := range fn.Impl.Params {
		if cur := fr.tyEnv[p]; cur == nil || !cur.known() && cur.Const == nil {
			env[p] = nil
		}
	}
	if len(env) == 0 {
		return
	}
	in.unifyAST(ret, want, fn.Mod, env)
	bound := false
	for p, t := range env {
		if t != nil && (t.known() || t.Const != nil) {
			fr.tyEnv[p] = t
			bound = true
		}
	}
	if bound && fn.Impl.SelfDef != nil {
		if st := in.resolveTy(fn.Impl.SelfAST, fr); st.known() {
			fr.selfTy = st
		}
	}
}

// isSelfPath reports whether t is the bare type `Self`.
func isSelfPath(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	return ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self"
}

// traitConstParam computes a trait-level const parameter inside a provided
// method (`trait Print<const N: usize> { fn f(&self) -> usize { N } }`) from
// the receiver type's impl (`impl Print<L> for Printer`).
func (in *Interp) traitConstParam(fn *FnDef, name string, fr *Frame) (Value, bool) {
	tr := fn.Trait
	idx := -1
	var gp *syntax.GenericParam
	n := 0
	for i := range tr.Item.Generics.Params {
		p := &tr.Item.Generics.Params[i]
		if p.Kind == syntax.LifetimeParam {
			continue
		}
		if p.Kind == syntax.ConstParam && p.Name == name {
			idx, gp = n, p
		}
		n++
	}
	if gp == nil {
		return Value{}, false
	}
	var def *TypeDef
	if fn.Item.Sig.SelfParam != nil && len(fr.args) > 0 {
		def = typeDefOf(deref(fr.args[0]))
	} else if fr.selfTy.known() {
		def = fr.selfTy.Def
	}
	if def == nil {
		return Value{}, false
	}
	ty := in.resolveTy(gp.Type, fr)
	for _, im := range def.Impls {
		if im.Trait != tr || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
			continue
		}
		var e syntax.Expr
		if args := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args; args != nil {
			i := 0
			for _, a := range args.Args {
				if a.Lifetime != "" || a.AssocName != "" {
					continue
				}
				if i == idx {
					e = a.Const
					if pt, ok := a.Type.(*syntax.PathType); ok && e == nil {
						e = &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: pt.Path.Pos}, Path: pt.Path}
					}
					break
				}
				i++
			}
		}
		if e != nil {
			return in.coerce(in.evalConstExpr(e, im.Mod, ty), ty), true
		}
		// Omitted argument: the trait's declared default, which may name an
		// earlier parameter (`trait T<const N: u8 = 1, const M: u8 = N>`).
		d := gp.ConstDefault
		if d == nil {
			return Value{}, false
		}
		if pe, ok := d.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name != name {
			if v, ok := in.traitConstParam(fn, pe.Path.Segments[0].Name, fr); ok {
				return in.coerce(v, ty), true
			}
		}
		return in.coerce(in.evalConstExpr(d, tr.Mod, ty), ty), true
	}
	return Value{}, false
}

// selfConstDefault finds the declared default of the self type's generic
// parameter that the impl names `name` (`impl<const N: usize> S<N>`).
func (in *Interp) selfConstDefault(im *Impl, name string) syntax.Expr {
	pt, ok := im.SelfAST.(*syntax.PathType)
	if !ok || im.SelfDef == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	args := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	var params []syntax.GenericParam
	switch it := im.SelfDef.Item.(type) {
	case *syntax.StructItem:
		params = it.Generics.Params
	case *syntax.EnumItem:
		params = it.Generics.Params
	}
	var typeParams []syntax.GenericParam
	for _, p := range params {
		if p.Kind != syntax.LifetimeParam {
			typeParams = append(typeParams, p)
		}
	}
	if args == nil {
		return nil
	}
	i := 0
	for _, a := range args.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if i < len(typeParams) && argNames(a, name) {
			return typeParams[i].ConstDefault
		}
		i++
	}
	return nil
}

// argNames reports whether a generic argument is the bare name `name`.
func argNames(a syntax.GenericArg, name string) bool {
	if pt, ok := a.Type.(*syntax.PathType); ok && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
		return pt.Path.Segments[0].Name == name
	}
	if pe, ok := a.Const.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 {
		return pe.Path.Segments[0].Name == name
	}
	return false
}

// implSelfTy computes the impl's self type with its parameters bound in fr.
func (in *Interp) implSelfTy(im *Impl, fr *Frame) *Ty {
	if fr != nil && fr.fn != nil && fr.fn.Item.Sig.SelfParam != nil && len(fr.args) > 0 {
		if vt := in.valueTy(deref(fr.args[0])); vt.known() && vt.Def == im.SelfDef {
			return vt
		}
	}
	// A static fn named without the type's arguments (`Bucket::from_base_index
	// (base, i)` with `base: NonNull<T>`): bind the impl's parameters from the
	// arguments and expected type, as uses of T in the body are.
	if fr != nil && fr.fn != nil && im.SelfAST != nil && len(im.Params) > 0 {
		env := make(map[string]*Ty, len(im.Params))
		for _, p := range im.Params {
			v := fr.tyEnv[p]
			if !v.known() {
				v = in.bindLazy(fr, p)
			}
			if !v.known() {
				env = nil
				break
			}
			env[p] = v
		}
		if env != nil {
			if st := in.resolveTyIn(im.SelfAST, im.Mod, env, nil); st.known() && st.Def == im.SelfDef && fullyTyped(st) {
				return st
			}
		}
	}
	t := defTy(im.SelfDef)
	for range im.SelfDef.Generics {
		t.Args = append(t.Args, inferTy)
	}
	return t
}

// bindLazy infers an unbound generic parameter from the call's arguments,
// self value, and expected return type.
func (in *Interp) bindLazy(fr *Frame, name string) *Ty {
	if t := in.bindLazyDirect(fr, name); t != nil {
		return t
	}
	return in.bindLazyBound(fr, name)
}

// bindLazyBound infers name from a bound `X: Trait<.., name, ..>` when X's
// type has exactly one impl of Trait (`fn test<T, U>(t: T, u: U) where
// T: Convert<U>` called with an i16 binds U to u32).
func (in *Interp) bindLazyBound(fr *Frame, name string) *Ty {
	fn := fr.fn
	if fn == nil {
		return nil
	}
	gens := &fn.Item.Sig.Generics
	try := func(x string, bounds []syntax.Bound) *Ty {
		if x == name {
			return nil
		}
		xt := fr.tyEnv[x]
		if !xt.known() {
			xt = in.bindLazyDirect(fr, x)
		}
		if !xt.known() {
			return nil
		}
		for _, b := range bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
			if ga == nil {
				continue
			}
			tr, ok := in.resolvePathIn(b.Trait, nsType, fn.Mod, nil).(*TraitDef)
			if !ok {
				continue
			}
			var only *Impl
			for _, im := range xt.Def.Impls {
				if im.Trait == tr && in.implMatchesTy(im, xt) {
					if only != nil {
						return nil // ambiguous
					}
					only = im
				}
			}
			if only == nil || only.TraitPath == nil {
				continue
			}
			iga := only.TraitPath.Segments[len(only.TraitPath.Segments)-1].Args
			if iga == nil || len(iga.Args) != len(ga.Args) {
				continue
			}
			env := map[string]*Ty{name: nil}
			for i, a := range ga.Args {
				if a.Type == nil || iga.Args[i].Type == nil || !typeMentions(a.Type, name) {
					continue
				}
				in.unifyAST(a.Type, in.resolveTyIn(iga.Args[i].Type, only.Mod, nil, nil), fn.Mod, env)
				if env[name].known() {
					return env[name]
				}
			}
		}
		return nil
	}
	for _, p := range gens.Params {
		if t := try(p.Name, p.Bounds); t != nil {
			return t
		}
	}
	for _, wp := range gens.Where {
		if pt, ok := wp.Type.(*syntax.PathType); ok && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
			if t := try(pt.Path.Segments[0].Name, wp.Bounds); t != nil {
				return t
			}
		}
	}
	return nil
}

// bindLazyDirect infers name from the arguments, self value and expected
// return type.
func (in *Interp) bindLazyDirect(fr *Frame, name string) *Ty {
	fn := fr.fn
	if fn == nil {
		return nil
	}
	env := map[string]*Ty{name: nil}
	sig := &fn.Item.Sig
	off := 0
	if sig.SelfParam != nil && len(fr.args) > 0 {
		off = 1
		if fn.Impl != nil {
			in.unifyAST(fn.Impl.SelfAST, in.valueTy(deref(fr.args[0])), fn.Mod, env)
			if env[name] != nil {
				return env[name]
			}
		}
	}
	for j, p := range sig.Params {
		if off+j < len(fr.args) && typeMentions(p.Type, name) {
			in.unifyAST(p.Type, in.valueTy(fr.args[off+j]), fn.Mod, env)
			if env[name] != nil && env[name].K != TyInfer {
				return env[name]
			}
		}
	}
	if fr.selfTy.known() && fn.Impl != nil && len(fr.selfTy.Args) > 0 {
		in.unifyAST(fn.Impl.SelfAST, fr.selfTy, fn.Mod, env)
		if env[name] != nil && env[name].K != TyInfer {
			return env[name]
		}
	}
	if fr.want != nil && sig.Ret != nil {
		ret := sig.Ret
		if pt, ok := ret.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" && fn.Impl != nil {
			ret = fn.Impl.SelfAST
		}
		in.unifyAST(ret, fr.want, fn.Mod, env)
		if env[name] != nil && env[name].K != TyInfer {
			return env[name]
		}
	}
	return nil
}

func typeMentions(t syntax.Type, name string) bool {
	switch t := t.(type) {
	case *syntax.PathType:
		for _, s := range t.Path.Segments {
			if s.Name == name {
				return true
			}
			if s.Args != nil {
				for _, a := range s.Args.Args {
					if a.Type != nil && typeMentions(a.Type, name) {
						return true
					}
				}
				for _, a := range s.Args.Inputs {
					if typeMentions(a, name) {
						return true
					}
				}
				if s.Args.Output != nil && typeMentions(s.Args.Output, name) {
					return true
				}
			}
		}
	case *syntax.RefType:
		return typeMentions(t.Elem, name)
	case *syntax.SliceType:
		return typeMentions(t.Elem, name)
	case *syntax.ArrayType:
		return typeMentions(t.Elem, name)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			if typeMentions(e, name) {
				return true
			}
		}
	case *syntax.ParenType:
		return typeMentions(t.Elem, name)
	case *syntax.ImplTraitType:
		for _, b := range t.Bounds {
			if b.Trait != nil && typeMentions(&syntax.PathType{Path: b.Trait}, name) {
				return true
			}
		}
	}
	return false
}

// callValue calls a callable value (closure, fn item, fn pointer).
func (in *Interp) callValue(f Value, args []Value, want *Ty, pos syntax.Pos) Value {
	for {
		switch f.T {
		case VFn:
			return in.callFn(f.R.(*Callable), args, want, pos)
		case VRef:
			f = *f.Ref()
		case VBox:
			f = f.R.(*Box).V
		case VNative:
			if d, ok := f.R.(derefer); ok {
				f = *d.derefPlace()
				continue
			}
			fail(pos, "expected function, found `%s`", in.typeName(f))
		case VStruct:
			// User types implementing Fn traits (unstable) are not supported;
			// but call_once etc. on wrappers resolve through methods.
			fail(pos, "expected function, found `%s`", in.typeName(f))
		default:
			fail(pos, "expected function, found `%s`", in.typeName(f))
		}
	}
}

func (in *Interp) makeClosure(e *syntax.ClosureExpr, fr *Frame, want *Ty) Value {
	c := &Closure{expr: e, mod: fr.mod, selfTy: fr.selfTy, impl: fr.impl, tyEnv: fr.tyEnv, fn: fr.fn}
	if len(fr.tyEnv) > 0 {
		c.defFr = fr
	}
	if e.Move {
		c.captured = make([]binding, len(fr.vars))
		for i, b := range fr.vars {
			cell := new(Value)
			*cell = copyVal(*b.cell)
			c.captured[i] = binding{name: b.name, mark: b.mark, cell: cell}
		}
		if in.g.anyDrop {
			in.moveCaptures(c, e, fr)
		}
	} else {
		c.captured = append([]binding(nil), fr.vars...)
		in.moveConsumedCaptures(c, e, fr)
	}
	if e.Ret != nil {
		c.retTy = in.resolveTy(e.Ret, fr)
	} else if want != nil && want.K == TyDyn && want.Assoc != nil {
		c.retTy = want.Assoc["Output"]
	} else if want.known() && want.Def == fnPtrDef && want.Assoc != nil {
		c.retTy = want.Assoc["Output"]
	}
	if len(e.Params) > 0 {
		c.paramTys = make([]*Ty, len(e.Params))
		for i, p := range e.Params {
			if p.Type != nil {
				c.paramTys[i] = in.resolveTy(p.Type, fr)
			} else if want != nil && i < len(want.Args) && (want.K == TyDyn || want.Def == fnPtrDef) {
				c.paramTys[i] = want.Args[i]
			}
		}
	}
	return fnV(&Callable{Kind: CClosure, Closure: c, Name: "{closure}"})
}

func (in *Interp) callClosure(c *Closure, args []Value, want *Ty, pos syntax.Pos) Value {
	if c.native != nil {
		return c.native(in, args, want)
	}
	prevT, prevMut := in.tracked, in.mutPlace
	in.tracked, in.mutPlace = false, false
	e := c.expr
	fr := &Frame{mod: c.mod, selfTy: c.selfTy, impl: c.impl, tyEnv: c.tyEnv, fn: c.fn, lazyFr: c.defFr}
	fr.vars = make([]binding, len(c.captured), len(c.captured)+len(e.Params)+4)
	copy(fr.vars, c.captured)
	fr.retTy = c.retTy
	if fr.retTy == nil {
		fr.retTy = want
	}
	in.depth++
	if in.depth > maxDepth {
		in.g.Stdout.Flush()
		panic(&ExitError{Code: 134})
	}
	if len(args) != len(e.Params) {
		// Closures taking a single tuple argument may be called with the
		// tuple elements spread (e.g. from native adapters).
		if len(e.Params) == 1 && len(args) > 1 {
			args = []Value{tupleV(args...)}
		} else {
			fail(pos, "closure takes %d arguments but %d were supplied", len(e.Params), len(args))
		}
	}
	for i, p := range e.Params {
		v := args[i]
		if c.paramTys != nil && c.paramTys[i] != nil && needsCoerce(v) {
			v = in.coerce(v, c.paramTys[i])
		}
		in.bindPatValue(p.Pat, v, fr, pos)
	}
	v := in.eval(e.Body, fr, fr.retTy)
	if in.ctl == ctlReturn {
		v = in.ctlVal
		in.ctl = ctlNone
		in.ctlVal = Value{}
	}
	if len(fr.temps) > 0 {
		in.dropTemps(fr, 0)
	}
	if len(fr.drops) > 0 {
		in.runDrops(fr, 0)
	}
	in.depth--
	in.tracked, in.mutPlace = prevT, prevMut
	if fr.retTy != nil && needsCoerce(v) {
		v = in.coerce(v, fr.retTy)
	}
	return v
}

// nativeClosure wraps a Go function as a callable value.
func nativeClosure(name string, f NativeFn) Value {
	return fnV(&Callable{Kind: CNative, Native: f, Name: name})
}

// ---------------------------------------------------------------------------
// Call expressions

func (in *Interp) evalArgs(exprs []syntax.Expr, fr *Frame, wants []*Ty) []Value {
	if len(exprs) == 0 {
		return nil
	}
	args := make([]Value, len(exprs))
	for i, a := range exprs {
		var w *Ty
		if i < len(wants) {
			w = wants[i]
		}
		args[i] = in.eval(a, fr, w)
		if in.ctl != ctlNone {
			in.dropPartial(args[:i])
			return nil
		}
	}
	return args
}

// evalArgsUnify evaluates the arguments of a call to user function fn.
// A parameter declared as a bare type parameter (`y: T`) whose expected
// type is still that parameter takes the type of an earlier argument
// bound to it (`eq(C(x), Rand::rand(x))` with `fn eq<T>(a: T, b: T)`), so
// calls typed only by their expected type (`Default::default()`,
// `Trait::new()`) resolve as rustc infers them.
func (in *Interp) evalArgsUnify(fn *FnDef, exprs []syntax.Expr, fr *Frame, wants []*Ty) []Value {
	params := fn.Item.Sig.Params
	if len(fn.Item.Sig.Generics.Params) == 0 || len(exprs) < 2 {
		return in.evalArgs(exprs, fr, wants)
	}
	bound := map[string]*Ty{}
	args := make([]Value, len(exprs))
	for i, a := range exprs {
		var w *Ty
		if i < len(wants) {
			w = wants[i]
		}
		g := ""
		if i < len(params) {
			if pt, ok := params[i].Type.(*syntax.PathType); ok && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil {
				g = pt.Path.Segments[0].Name
			}
		}
		if g != "" && (w == nil || w.K == TyParam && w.Name == g) && bound[g] != nil {
			w = bound[g]
		}
		args[i] = in.eval(a, fr, w)
		if in.ctl != ctlNone {
			in.dropPartial(args[:i])
			return nil
		}
		if g != "" && bound[g] == nil {
			if t := in.valueTy(args[i]); t.known() && !(t.Def.Kind == TDPrim && t.Def.IntK == IUnk && isIntDef(t.Def)) {
				bound[g] = t
			}
		}
	}
	return args
}

func (in *Interp) evalCall(e *syntax.CallExpr, fr *Frame, want *Ty) Value {
	if pe, ok := e.Fn.(*syntax.PathExpr); ok {
		path := pe.Path
		local := false
		if len(path.Segments) == 1 && path.QSelf == nil && !path.Global {
			seg := &path.Segments[0]
			if c := in.lookupVar(fr, seg.Name, seg.Mark); c != nil {
				local = true
				f := *c
				args := in.evalArgs(e.Args, fr, in.closureParamWants(f))
				if in.ctl != ctlNone {
					return unitV
				}
				if !want.known() && f.T == VFn {
					if cb, ok := f.R.(*Callable); ok && cb.Kind == CNative && strings.HasPrefix(cb.Name, "<_>::") {
						// `identity()` with identity = `<_>::default` passed for
						// `identity: ID` with `ID: Fn() -> T` (rayon's reduce_with):
						// the bound's output under this frame's bindings.
						if t := in.paramFnBoundOutput(fr, seg.Name); t.known() && isConcrete(t) {
							want = t
						}
					}
				}
				res := in.callValue(f, args, want, e.Pos)
				if fr.once[c] && !isMoved(*c) {
					// Calling an FnOnce consumes it: what it still owns drops now.
					v := *c
					*c = movedV
					in.dropValue(v)
				}
				return res
			}
		}
		if !local {
			ent := in.resolvePath(path, nsValue, fr)
			if ent == nil {
				fail(e.Pos, "cannot find function `%s` in this scope", pathText(path))
			}
			return in.callEntity(ent, path, e.Args, fr, want, e.Pos)
		}
	}
	f := in.eval(e.Fn, fr, nil)
	if in.ctl != ctlNone {
		return unitV
	}
	args := in.evalArgs(e.Args, fr, in.closureParamWants(f))
	if in.ctl != ctlNone {
		return unitV
	}
	return in.callValue(f, args, want, e.Pos)
}

func (in *Interp) closureParamWants(f Value) []*Ty {
	f = deref(f)
	if f.T == VFn {
		c := f.R.(*Callable)
		if c.Kind == CClosure {
			return c.Closure.paramTys
		}
	}
	return nil
}

// callEntity calls a resolved path with argument expressions.
func (in *Interp) callEntity(ent any, path *syntax.Path, argExprs []syntax.Expr, fr *Frame, want *Ty, pos syntax.Pos) Value {
	switch d := ent.(type) {
	case *FnDef:
		var tyArgs map[string]*Ty
		if args := path.Segments[len(path.Segments)-1].Args; args != nil {
			tyArgs = in.turbofish(d.Item.Sig.Generics, args, fr)
		}
		args := in.evalArgsUnify(d, argExprs, fr, in.paramWants(d, fr, tyArgs))
		if in.ctl != ctlNone {
			return unitV
		}
		return in.callUser(d, args, tyArgs, nil, want, pos)
	case *VariantDef:
		if d.Kind == syntax.UnitStruct {
			fail(pos, "`%s` is a unit variant, not a function", d.Name)
		}
		var wants []*Ty
		if d.Def == optionDef || d.Def == resultDef {
			if want.known() && want.Def == d.Def {
				if d.Def == optionDef {
					wants = []*Ty{want.arg(0)}
				} else {
					wants = []*Ty{want.arg(d.Idx)}
				}
			}
		} else {
			wants = in.fieldWants(d.Def, d.Fields, want)
		}
		args := in.evalArgs(argExprs, fr, wants)
		if in.ctl != ctlNone {
			return unitV
		}
		return in.construct(&Callable{Kind: CCtor, Ctor: d.Def, Variant: d.Idx}, args, want)
	case *TypeDef:
		if d.Kind == TDStruct && d.SKind == syntax.TupleFields {
			if ga := path.Segments[len(path.Segments)-1].Args; ga != nil && !ga.Paren {
				// `Foo::<isize>(3)`: the explicit arguments type the fields.
				want = in.resolveTy(&syntax.PathType{Path: path}, fr)
			}
			args := in.evalArgs(argExprs, fr, in.fieldWants(d, d.Fields, want))
			if in.ctl != ctlNone {
				return unitV
			}
			return in.construct(&Callable{Kind: CCtor, Ctor: d, Variant: -1}, args, want)
		}
	case *assocItem:
		return in.callAssoc(d, argExprs, fr, want, pos)
	case *traitItemRef:
		return in.callTraitItem(d, argExprs, fr, want, pos)
	case *nativeFnEntity:
		var turbo []*Ty
		if ga := path.Segments[len(path.Segments)-1].Args; ga != nil {
			for _, a := range ga.Args {
				if a.Type != nil {
					turbo = append(turbo, in.resolveTy(a.Type, fr))
				}
			}
		}
		var argWants []*Ty
		switch d.Path {
		case "std::ptr::read", "std::ptr::read_unaligned", "std::ptr::read_volatile":
			// `ptr::read(p.cast())` wanted as W reads a W through a `*const W`.
			if want.known() && len(argExprs) == 1 {
				argWants = []*Ty{defTy(ptrDef, want)}
			}
		}
		// `array::from_fn::<T, N, _>(f)` with no expected type: the turbofish
		// spells the array type, N included.
		if d.Path == "std::array::from_fn" && !want.known() {
			if ga := path.Segments[len(path.Segments)-1].Args; ga != nil && len(ga.Args) >= 2 && ga.Args[0].Type != nil && ga.Args[1].Const != nil {
				n := in.eval(ga.Args[1].Const, fr, usizeTy)
				if in.ctl != ctlNone {
					return unitV
				}
				want = defTy(arrayDef, in.resolveTy(ga.Args[0].Type, fr))
				want.Len = n.Int()
			}
		}
		args := in.evalArgs(argExprs, fr, argWants)
		if in.ctl != ctlNone {
			return unitV
		}
		in.tyArgs = in.nativeTyArgs(path.Segments[len(path.Segments)-1].Args, fr)
		in.turbo = turbo
		in.callPos = pos
		v := d.Fn(in, args, want)
		in.tyArgs = nil
		return v
	case *ConstDef:
		f := in.entityValue(d, path, fr, nil, pos)
		args := in.evalArgs(argExprs, fr, nil)
		if in.ctl != ctlNone {
			return unitV
		}
		return in.callValue(f, args, want, pos)
	}
	fail(pos, "expected function, found %s `%s`", describeEntity(ent), pathText(path))
	return unitV
}

func (in *Interp) fieldWants(def *TypeDef, fields []FieldDef, want *Ty) []*Ty {
	if len(fields) == 0 {
		return nil
	}
	env := in.adtTyEnv(def, nil, want)
	wants := make([]*Ty, len(fields))
	for i, f := range fields {
		if len(def.Generics) == 0 || !typeMentionsAny(f.Type, def.Generics) || env != nil {
			wants[i] = in.resolveTyIn(f.Type, def.Mod, env, nil)
		}
	}
	return wants
}

func typeMentionsAny(t syntax.Type, names []string) bool {
	for _, n := range names {
		if typeMentions(t, n) {
			return true
		}
	}
	return false
}

// paramWants resolves parameter types usable as expected types for args.
func (in *Interp) paramWants(fn *FnDef, fr *Frame, tyArgs map[string]*Ty) []*Ty {
	params := fn.Item.Sig.Params
	if len(params) == 0 {
		return nil
	}
	gen := genericNames(fn.Item.Sig.Generics)
	var env map[string]*Ty
	if len(gen) > 0 {
		env = map[string]*Ty{}
		for _, g := range gen {
			if t, ok := tyArgs[g]; ok {
				env[g] = t
			} else {
				env[g] = &Ty{K: TyParam, Name: g}
			}
		}
	}
	// Impl parameters the call already pinned (from `Self` / a written
	// `Map::<K, V, S>`) type the arguments that mention them.
	var implUnbound []string
	if fn.Impl != nil {
		for _, p := range fn.Impl.Params {
			if t := tyArgs[p]; t.known() {
				if env == nil {
					env = map[string]*Ty{}
				}
				env[p] = t
			} else {
				implUnbound = append(implUnbound, p)
			}
		}
	}
	wants := make([]*Ty, len(params))
	for i, p := range params {
		if len(implUnbound) > 0 && typeMentionsAny(p.Type, implUnbound) {
			continue
		}
		if fn.Trait != nil {
			continue
		}
		wants[i] = in.resolveTyIn(p.Type, fn.Mod, env, nil)
	}
	return wants
}

// ---------------------------------------------------------------------------
// Associated items

// findAssoc looks up an associated function or constant on a type.
func (in *Interp) findAssoc(t *Ty, name string, tr *TraitDef) (fn *FnDef, im *Impl, cv *syntax.ConstItem, native NativeFn) {
	if !t.known() {
		return
	}
	def := t.Def
	// inherent first
	if tr == nil {
		for _, i := range def.Impls {
			if i.Trait != nil {
				continue
			}
			if f, ok := i.Fns[name]; ok {
				return f, i, nil, nil
			}
			if c, ok := i.Consts[name]; ok {
				return nil, i, c, nil
			}
		}
	}
	// `str::len(s)` names str's own items: an `impl Len for &str` (registered
	// on str's def) is `<&str>::len`, not `str::len`.
	refImpl := func(i *Impl) bool {
		_, isRef := i.SelfAST.(*syntax.RefType)
		return isRef && t.K == TyDef && t.Def != refDef
	}
	var candidates []*Impl
	for _, i := range def.Impls {
		if i.Trait == nil || (tr != nil && i.Trait != tr && !traitInherits(i.Trait, tr)) || refImpl(i) {
			continue
		}
		if _, ok := i.Fns[name]; ok {
			candidates = append(candidates, i)
			continue
		}
		if c, ok := i.Consts[name]; ok {
			return nil, i, c, nil
		}
	}
	if len(candidates) == 1 {
		return candidates[0].Fns[name], candidates[0], nil, nil
	}
	if len(candidates) > 1 {
		// Several trait impls (e.g. From<A> and From<B>): choose by self type args.
		for _, i := range candidates {
			if in.implMatchesTy(i, t) {
				return i.Fns[name], i, nil, nil
			}
		}
		return candidates[0].Fns[name], candidates[0], nil, nil
	}
	// trait default items
	for _, i := range def.Impls {
		if i.Trait == nil || (tr != nil && i.Trait != tr) || refImpl(i) {
			continue
		}
		if f, ok := i.Trait.Fns[name]; ok && f.Item.Body != nil {
			return f, i, nil, nil
		}
		if c, ok := i.Trait.Consts[name]; ok && c.Value != nil {
			return nil, i, c, nil
		}
	}
	// blanket impls
	for _, i := range in.g.blanketImpls {
		if tr != nil && i.Trait != tr {
			continue
		}
		f, ok := i.Fns[name]
		if !ok && i.Trait != nil {
			if tf, ok2 := i.Trait.Fns[name]; ok2 && tf.Item.Body != nil {
				f, ok = tf, true
			}
		}
		if ok && in.blanketApplies(i, t) {
			return f, i, nil, nil
		}
	}
	if nf := nativeAssocFn(def, name); nf != nil {
		return nil, nil, nil, nf
	}
	return
}

func traitInherits(t, super *TraitDef) bool {
	for _, s := range t.Supers {
		if s == super || traitInherits(s, super) {
			return true
		}
	}
	return false
}

// implMatchesTy reports whether an impl's self type is compatible with t's
// generic arguments.
func (in *Interp) implMatchesTy(im *Impl, t *Ty) bool {
	env := map[string]*Ty{}
	for _, p := range im.Params {
		env[p] = &Ty{K: TyParam, Name: p}
	}
	st := in.resolveTyIn(im.SelfAST, im.Mod, env, nil)
	return tyCompatibleVal(st, t)
}

func tyCompatible(pattern, t *Ty) bool {
	if pattern == nil || t == nil || pattern.K != TyDef || t.K != TyDef {
		return true
	}
	if pattern.Def != t.Def {
		return false
	}
	if pattern.Def == tupleDef && len(pattern.Args) != len(t.Args) {
		return false
	}
	for i := range pattern.Args {
		if i < len(t.Args) && !tyCompatible(pattern.Args[i], t.Args[i]) {
			return false
		}
	}
	return true
}

// tyCompatibleVal is tyCompatible against a value's type, where a `&str` /
// `&[T]` value is typed as its unsized referent (`Some("n")` is an
// `Option<str>` value, an instance of `impl .. for Option<&'static str>`).
func tyCompatibleVal(pattern, t *Ty) bool {
	if pattern == nil || t == nil || pattern.K != TyDef || t.K != TyDef {
		return true
	}
	if pattern.Def == refDef && t.Def != refDef && (t.Def == strDef || t.Def == sliceDef) {
		return tyCompatibleVal(pattern.arg(0), t)
	}
	if pattern.Def != t.Def {
		return false
	}
	if pattern.Def == tupleDef && len(pattern.Args) != len(t.Args) {
		return false
	}
	for i := range pattern.Args {
		if i < len(t.Args) && !tyCompatibleVal(pattern.Args[i], t.Args[i]) {
			return false
		}
	}
	return true
}

// blanketApplies checks the where-bounds of `impl<T: Bound> Trait for T`.
func (in *Interp) blanketApplies(im *Impl, t *Ty) bool {
	if !t.known() {
		return false
	}
	if im.Trait != nil && in.typeImplementsDirect(t.Def, im.Trait) {
		return false
	}
	selfParam := ""
	if pt, ok := im.SelfAST.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 {
		selfParam = pt.Path.Segments[0].Name
	}
	if r, ok := im.SelfAST.(*syntax.RefType); ok {
		if pt, ok := r.Elem.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 {
			selfParam = pt.Path.Segments[0].Name
		}
	}
	if selfParam == "" {
		return false
	}
	if _, isRef := im.SelfAST.(*syntax.RefType); isRef {
		// `impl<T: Tr> X for &T` applies only to references, and its
		// bounds apply to the referent.
		if t.Def != refDef {
			return false
		}
		t = t.arg(0)
		if !t.known() {
			return false
		}
	}
	check := func(bounds []syntax.Bound) bool {
		for _, b := range bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			tr, ok := in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef)
			if !ok {
				continue
			}
			// `I: Into<X>` (clap's `impl<I: Into<ValueRange>>
			// IntoResettable<ValueRange> for I`): X's From<I> impls decide.
			if last := b.Trait.Segments[len(b.Trait.Segments)-1]; tr.Name == "Into" && tr.Mod != nil && tr.Mod.Crate == in.g.std && last.Args != nil && !last.Args.Paren && len(last.Args.Args) == 1 && last.Args.Args[0].Type != nil {
				if x := in.quietResolveTy(last.Args.Args[0].Type, im.Mod); x.known() && !in.intoHolds(t, x) {
					return false
				}
				continue
			}
			if !in.typeImplements(t, tr) {
				return false
			}
		}
		return true
	}
	for _, gp := range im.Item.Generics.Params {
		if gp.Name == selfParam && !check(gp.Bounds) {
			return false
		}
	}
	for _, wp := range im.Item.Generics.Where {
		if pt, ok := wp.Type.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == selfParam {
			if !check(wp.Bounds) {
				return false
			}
		}
	}
	return true
}

// intoHolds reports whether `t: Into<x>`: t is x, t's own Into impl, or one
// of x's From impls takes t (numeric conversions are built in).
func (in *Interp) intoHolds(t, x *Ty) bool {
	if !t.known() || t.Def == x.Def {
		return true
	}
	if (t.Def.IntK != IUnk || t.Def.FloatK != 0) && (x.Def.IntK != IUnk || x.Def.FloatK != 0) {
		return true
	}
	for _, im := range t.Def.Impls {
		if im.Trait != nil && im.Trait.Name == "Into" && in.implMatchesTraitArgs(im, []*Ty{x}) {
			return true
		}
	}
	for _, im := range x.Def.Impls {
		if im.Trait != nil && im.Trait.Name == "From" && in.implMatchesTraitArgs(im, []*Ty{t}) {
			return true
		}
	}
	// The interpreter probes a `&str` / `&[T]` value as its unsized referent;
	// `impl From<&'static str> for StyledStr` takes the reference (clap's
	// `help("..")` through `impl<I: Into<StyledStr>> IntoResettable for I`).
	if t.Def == strDef || t.Def == sliceDef {
		return in.intoHolds(defTy(refDef, t), x)
	}
	return false
}

// quietResolveTy resolves a type written in module m with no generic
// parameters in scope, or nil when it does not resolve.
func (in *Interp) quietResolveTy(t syntax.Type, m *Module) (r *Ty) {
	defer func() {
		if recover() != nil {
			r = nil
		}
	}()
	return in.resolveTyIn(t, m, nil, nil)
}

// quietResolveTyEnv resolves a type written in module m under env and self,
// or nil when it does not resolve.
func (in *Interp) quietResolveTyEnv(t syntax.Type, m *Module, env map[string]*Ty, self *Ty) (r *Ty) {
	defer func() {
		if recover() != nil {
			r = nil
		}
	}()
	return in.resolveTyIn(t, m, env, self)
}

func (in *Interp) typeImplementsDirect(d *TypeDef, tr *TraitDef) bool {
	for _, i := range d.Impls {
		if i.Trait == tr {
			return true
		}
	}
	return false
}

// typeImplements reports whether type t implements trait tr (user impls,
// derives, blanket impls, or built-in knowledge).
func (in *Interp) typeImplements(t *Ty, tr *TraitDef) bool {
	if !t.known() {
		return true
	}
	d := t.Def
	if in.typeImplementsDirect(d, tr) {
		return true
	}
	if d.Derives[tr.Name] {
		return true
	}
	if tr.Mod != nil && tr.Mod.Crate == in.g.std && builtinImplements(t, tr.Name) {
		return true
	}
	for _, i := range in.g.blanketImpls {
		if i.Trait == tr && i.SelfDef == nil && in.blanketApplies(i, t) {
			return true
		}
	}
	return false
}

// callAssoc calls Type::name(args).
func (in *Interp) callAssoc(a *assocItem, argExprs []syntax.Expr, fr *Frame, want *Ty, pos syntax.Pos) Value {
	t := a.Ty
	if v := enumVariant(t, a.Name); v != nil {
		return in.callEntity(v, &syntax.Path{Pos: pos, Segments: []syntax.PathSegment{{Name: a.Name}}}, argExprs, fr, want, pos)
	}
	if t != nil && t.K == TyDyn {
		// `impl dyn Trait { fn baz(..) }` called as `<dyn Trait>::baz(..)`.
		for _, tr := range t.Traits {
			for _, im := range tr.dynImpls {
				if f, ok := im.Fns[a.Name]; ok {
					args := in.evalArgs(argExprs, fr, in.paramWants(f, fr, nil))
					if in.ctl != ctlNone {
						return unitV
					}
					return in.callUser(f, args, nil, t, want, pos)
				}
			}
		}
	}
	if !t.known() {
		// Generic parameter or unknown type: dispatch on the first argument
		// for methods, else on the expected type.
		if len(argExprs) > 0 {
			args := in.evalArgs(argExprs, fr, nil)
			if in.ctl != ctlNone {
				return unitV
			}
			if m := in.tryLookupMethod(args[0], a.Name); m != nil && in.methodHasSelf(m) {
				return in.invokeMethodTurbo(m, args[0], args[1:], want, pos, a.Args, fr)
			}
			if want.known() {
				return in.callAssocValues(&assocItem{Ty: want, Name: a.Name, Trait: a.Trait, Args: a.Args}, args, fr, want, pos)
			}
			if t != nil && t.K == TyDyn && len(t.Traits) > 0 {
				fail(pos, "cannot call `%s` on trait object type", a.Name)
			}
			fail(pos, "cannot resolve `%s::%s` (type annotations needed)", t, a.Name)
		}
		if want.known() {
			return in.callAssocValues(&assocItem{Ty: want, Name: a.Name, Trait: a.Trait, Args: a.Args}, nil, fr, want, pos)
		}
		fail(pos, "type annotations needed for `%s::%s`", t, a.Name)
	}
	// `<u8>::checked_add(*self, *v)` inside num-traits' `impl CheckedAdd for
	// u8`, `u8::min_value()` beside a user `Bound for u8`: the primitive's
	// inherent item, not the trait's.
	if a.Trait == nil && !a.Generic && t.Def.Kind == TDPrim && !primTraitMethodNames[a.Name] {
		if nf := nativeAssocFn(t.Def, a.Name); nf != nil {
			args := in.evalArgs(argExprs, fr, nil)
			if in.ctl != ctlNone {
				return unitV
			}
			in.callPos = pos
			return nf(in, args, in.assocWant(t, a, want, fr))
		}
		if nm := nativeMethodFor(t.Def, a.Name); nm != nil && len(argExprs) > 0 {
			var wants []*Ty
			if t.Def.IntK != IUnk || t.Def.FloatK != 0 {
				wants = []*Ty{t}
			}
			args := in.evalArgs(argExprs, fr, wants)
			if in.ctl != ctlNone {
				return unitV
			}
			return in.invokeMethod(&methodRef{native: nm}, args[0], args[1:], want, pos)
		}
	}
	fn, im, cv, native := in.findAssoc(t, a.Name, a.Trait)
	var traitArgs []*Ty
	if a.TraitArgs != nil && !a.TraitArgs.Paren {
		traitArgs = in.genericArgTys(a.TraitArgs, fr)
		if fn != nil && im != nil && im.Trait != nil {
			// `<W as T<2>>::f`: the impl of T<2>, not the first impl of T
			// (also for a provided method the impls do not define).
			for _, i := range t.Def.Impls {
				if i.Trait != im.Trait || !in.implMatchesTraitArgs(i, traitArgs) {
					continue
				}
				if f, ok := i.Fns[a.Name]; ok {
					fn, im = f, i
					break
				}
				if fn.Trait != nil {
					im = i
					break
				}
			}
		}
	}
	switch {
	case fn != nil:
		var tyArgs map[string]*Ty
		if a.Args != nil {
			tyArgs = in.turbofish(fn.Item.Sig.Generics, a.Args, fr)
		}
		var wants []*Ty
		if fn.Item.Sig.SelfParam == nil {
			wantArgs := tyArgs
			if t.known() && t.Def != nil && len(t.Args) > 0 && len(t.Args) < len(t.Def.Generics) {
				full := *t
				full.Args = append([]*Ty(nil), t.Args...)
				in.fillDefaultArgs(t.Def, &full)
				t = &full
			}
			if im != nil && im.Trait == nil && len(im.Params) > 0 {
				// `Self::with_hasher(n, <_>::default())` where Self is
				// `Map<K, V, RandomState>`: the impl parameters the type
				// pins type the arguments.
				wantArgs = map[string]*Ty{}
				for k, v := range in.implEnvFor(im, t) {
					if v.known() {
						wantArgs[k] = v
					}
				}
				for k, v := range tyArgs {
					wantArgs[k] = v
				}
			}
			wants = in.paramWants(fn, fr, wantArgs)
		}
		args := in.evalArgs(argExprs, fr, wants)
		if in.ctl != ctlNone {
			return unitV
		}
		if traitArgs == nil && fn.Item.Sig.SelfParam == nil && len(args) == 1 && im != nil && im.Trait != nil {
			// Several impls of one trait declare the fn (`From<&[A]>` and
			// `From<Owned<T>>`): the argument's type picks the impl.
			// A borrowed slice evaluates to the slice itself: `&[A]` also matches.
			vt := in.valueTy(args[0])
			matches := func(i *Impl) bool {
				return in.implMatchesTraitArgs(i, []*Ty{vt}) || (vt.known() && vt.Def != refDef && in.implMatchesTraitArgs(i, []*Ty{defTy(refDef, vt)}))
			}
			if !matches(im) {
				for _, i := range t.Def.Impls {
					if i == im || i.Trait != im.Trait || !matches(i) {
						continue
					}
					if f, ok := i.Fns[a.Name]; ok {
						fn, im = f, i
						break
					}
				}
			}
			if !matches(im) && t.Def.Kind == TDPrim && (a.Name == "from" || a.Name == "try_from") {
				// `u32::from(7u8)` beside a user `impl From<Cp> for u32`:
				// no impl takes the argument, so it is std's conversion.
				if v := deref(args[0]); v.T != VStruct && v.T != VEnum {
					if a.Name == "from" {
						return in.convertFrom(v, t, pos)
					}
					return in.tryConvert(v, t, pos)
				}
			}
		}
		tyArgs = in.implTyArgs(im, t, tyArgs)
		tyArgs = in.traitArgBindings(im, traitArgs, fr, tyArgs)
		if fn.Trait != nil && im != nil && len(fn.Trait.Params) > 0 {
			// A provided method: bind the trait's parameters from the impl.
			for p, pt := range in.implTraitArgs(im, t) {
				if tyArgs == nil {
					tyArgs = map[string]*Ty{}
				}
				if _, set := tyArgs[p]; !set {
					tyArgs[p] = pt
				}
			}
		}
		if fn.HasSelf() && len(args) > 0 {
			args[0] = adaptSelf(fn, args[0])
		}
		return in.callUser(fn, args, tyArgs, in.selfTyFor(im, t), want, pos)
	case cv != nil:
		f := in.assocConst(im, cv, t)
		args := in.evalArgs(argExprs, fr, nil)
		return in.callValue(f, args, want, pos)
	case native != nil:
		var nwants []*Ty
		if a.Name == "into_inner" && t.Def.Kind == TDNative && t.Def.Name == "ManuallyDrop" && want.known() {
			// `ManuallyDrop::into_inner(u.dst)` wanted as T: the union field read
			// is a ManuallyDrop<T> (zerocopy transmute_unchecked).
			nwants = []*Ty{defTy(t.Def, want)}
		}
		args := in.evalArgs(argExprs, fr, nwants)
		if in.ctl != ctlNone {
			return unitV
		}
		in.tyArgs = in.nativeTyArgs(a.Args, fr)
		in.callPos = pos
		v := native(in, args, in.assocWant(t, a, want, fr))
		in.tyArgs = nil
		return v
	}
	// Methods used as functions: Type::method(recv, args...)
	if len(argExprs) > 0 {
		var wants []*Ty
		if t.Def.IntK != IUnk || t.Def.FloatK != 0 {
			wants = []*Ty{t} // u64::pow(2, 40): the receiver literal is a u64
		}
		args := in.evalArgs(argExprs, fr, wants)
		if in.ctl != ctlNone {
			return unitV
		}
		// `Vec::clone(&rc)` / `String::len(&boxed)`: rustc derefs the argument
		// through references and smart pointers to the named type, so the
		// receiver is a reference to that level (not the Rc's own `clone`).
		recv := args[0]
		if t.Def != nil {
			cur := args[0]
			for i := 0; i < 8 && typeDefOf(cur) != t.Def; i++ {
				if _, isDeref := cur.R.(derefer); cur.T != VRef && cur.T != VBox && !(cur.T == VNative && isDeref) {
					break
				}
				inner := in.derefPlace(cur, pos)
				if typeDefOf(*inner) == t.Def {
					if inner.T == VStr {
						// The interpreter's `&str` is the str value itself.
						recv = *inner
					} else if !(args[0].T == VRef && args[0].Ref() == inner) {
						recv = refV(inner, args[0].T == VRef && args[0].K == 1)
					}
					break
				}
				cur = *inner
			}
		}
		if m := in.tryLookupMethod(recv, a.Name); m != nil {
			// `Arc::downcast::<T>(arc)`: the path's turbofish types the native.
			return in.invokeMethodTurbo(m, recv, args[1:], want, pos, a.Args, fr)
		}
		// Blanket `impl<T> From<T> for T` and `impl<T, U: Into<T>> TryFrom<U> for T`.
		if len(args) == 1 && (a.Trait == nil || a.Trait.Name == "From" || a.Trait.Name == "TryFrom") {
			switch a.Name {
			case "from":
				return args[0]
			case "try_from":
				return okV(args[0])
			}
		}
	}
	if a.Name == "default" && len(argExprs) == 0 {
		// `Elem::default()` wanted as Elem<RowId>: the wanted instance has the
		// generic arguments the bare path leaves open.
		if t.known() && want.known() && want.Def == t.Def && len(want.Args) > len(t.Args) {
			t = want
		}
		return in.defaultFor(t, pos)
	}
	fail(pos, "no function or associated item named `%s` found for `%s`", a.Name, t)
	return unitV
}

// genericArgTys resolves the type and const arguments of a generic argument
// list (`<u8, 3>`) in the caller's frame.
func (in *Interp) genericArgTys(args *syntax.GenericArgs, fr *Frame) []*Ty {
	var out []*Ty
	for _, ga := range args.Args {
		switch {
		case ga.AssocName != "":
		case ga.Type != nil:
			out = append(out, in.resolveTyFr(ga.Type, fr.mod, fr))
		case ga.Const != nil:
			out = append(out, constTy(in.eval(ga.Const, fr, nil)))
		}
	}
	return out
}

// implTraitArgs returns the generic arguments written on im's trait path
// (`impl T<1> for W` → [1]), excluding associated item bindings.
func implTraitArgs(im *Impl) []syntax.GenericArg {
	if im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
		return nil
	}
	ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
	if ga == nil || ga.Paren {
		return nil
	}
	var out []syntax.GenericArg
	for _, a := range ga.Args {
		if a.AssocName == "" && (a.Type != nil || a.Const != nil) {
			out = append(out, a)
		}
	}
	return out
}

// implMatchesTraitArgs reports whether impl im can be the impl of its trait
// with arguments targs: every argument it writes concretely (not one of its
// own parameters) agrees with the corresponding one in targs.
func (in *Interp) implMatchesTraitArgs(im *Impl, targs []*Ty) bool {
	isParam := func(name string) bool {
		for _, p := range im.Params {
			if p == name {
				return true
			}
		}
		return false
	}
	env := make(map[string]*Ty, len(im.Params))
	for _, p := range im.Params {
		env[p] = &Ty{K: TyParam, Name: p}
	}
	for i, ga := range implTraitArgs(im) {
		if i >= len(targs) {
			break
		}
		want := targs[i]
		var got *Ty
		if ga.Type != nil {
			if pt, ok := ga.Type.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && pt.Path.QSelf == nil && isParam(pt.Path.Segments[0].Name) {
				continue
			}
			got = in.resolveTyIn(ga.Type, im.Mod, env, nil)
		} else {
			if name := constArgParam(ga.Const); name != "" && isParam(name) {
				continue
			}
			got = constTy(in.evalConstExpr(ga.Const, im.Mod, nil))
		}
		if got.Const != nil || want.Const != nil {
			if got.Const == nil || want.Const == nil || !in.valEq(*got.Const, *want.Const, syntax.Pos{}) {
				return false
			}
			continue
		}
		if got.known() && want.known() && !tyCompatible(got, want) {
			return false
		}
	}
	return true
}

// traitArgBindings binds the parameters of impl im from the trait arguments
// written in a qualified path (`<S as T<123>>::f` against
// `impl<const N: usize> T<N> for S` binds N = 123), adding them to tyArgs.
func (in *Interp) traitArgBindings(im *Impl, targs []*Ty, fr *Frame, tyArgs map[string]*Ty) map[string]*Ty {
	if im == nil || im.TraitPath == nil || targs == nil || len(im.Params) == 0 {
		return tyArgs
	}
	env := make(map[string]*Ty, len(im.Params))
	for _, p := range im.Params {
		env[p] = nil
	}
	in.unifyAST(&syntax.PathType{Path: im.TraitPath}, defTy(tupleDef, targs...), im.Mod, env)
	for p, t := range env {
		if t == nil {
			continue
		}
		if tyArgs == nil {
			tyArgs = map[string]*Ty{}
		}
		if cur := tyArgs[p]; cur == nil || !cur.known() && cur.Const == nil {
			tyArgs[p] = t
		}
	}
	return tyArgs
}

// callAssocValues is callAssoc with pre-evaluated arguments.
func (in *Interp) callAssocValues(a *assocItem, args []Value, fr *Frame, want *Ty, pos syntax.Pos) Value {
	t := a.Ty
	fn, im, cv, native := in.findAssoc(t, a.Name, a.Trait)
	switch {
	case fn != nil:
		if fn.HasSelf() && len(args) > 0 {
			args[0] = adaptSelf(fn, args[0])
		}
		return in.callUser(fn, args, in.implTyArgs(im, t, nil), in.selfTyFor(im, t), want, pos)
	case cv != nil:
		return in.callValue(in.assocConst(im, cv, t), args, want, pos)
	case native != nil:
		return native(in, args, in.assocWant(t, a, want, fr))
	}
	if len(args) > 0 {
		if m := in.tryLookupMethod(args[0], a.Name); m != nil {
			return in.invokeMethod(m, args[0], args[1:], want, pos)
		}
	}
	if t.known() && a.Name == "default" && len(args) == 0 {
		return in.defaultFor(t, pos)
	}
	fail(pos, "no function or associated item named `%s` found for `%s`", a.Name, t)
	return unitV
}

// assocWant passes the type itself to native constructors such as
// Vec::<T>::new or T::default.
func (in *Interp) assocWant(t *Ty, a *assocItem, want *Ty, fr *Frame) *Ty {
	if t.known() && want.known() && want.Def == t.Def && len(t.Args) == 0 {
		return want
	}
	if want != nil && !t.known() {
		return want
	}
	if t.known() && (t.Def.Kind == TDPrim || t.Def.Kind == TDNative) {
		if want.known() && (want.Def == resultDef || want.Def == optionDef) {
			r := *t
			r.Assoc = map[string]*Ty{"__want": want}
			return &r
		}
		return t
	}
	return want
}

func (in *Interp) implTyArgs(im *Impl, t *Ty, tyArgs map[string]*Ty) map[string]*Ty {
	if im == nil || len(im.Params) == 0 || !t.known() || len(t.Args) == 0 {
		return tyArgs
	}
	env := in.implEnvFor(im, t)
	if tyArgs == nil {
		tyArgs = map[string]*Ty{}
	}
	for k, v := range env {
		if v != nil && v.K != TyParam {
			tyArgs[k] = v
		}
	}
	return tyArgs
}

func (in *Interp) selfTyFor(im *Impl, t *Ty) *Ty {
	if t.known() {
		return t
	}
	return nil
}

type assocConstKey struct {
	im   *Impl
	name string
}

func (in *Interp) assocConst(im *Impl, c *syntax.ConstItem, t *Ty) Value {
	if len(im.Params) == 0 {
		if im.constVals != nil {
			if v, ok := im.constVals[c.Name]; ok {
				return *v
			}
		}
		if im.constEvaling[c.Name] {
			in.constCycle = append([]any(nil), in.constStack...)
			failCode(c.Pos, "E0391", "cycle detected when evaluating constant `%s`", c.Name)
		}
		if im.constEvaling == nil {
			im.constEvaling = map[string]bool{}
		}
		im.constEvaling[c.Name] = true
		in.constStack = append(in.constStack, assocConstKey{im, c.Name})
		defer func() {
			delete(im.constEvaling, c.Name)
			in.constStack = in.constStack[:len(in.constStack)-1]
		}()
	}
	fr := &Frame{mod: im.Mod, impl: im, selfTy: t}
	if len(im.Params) > 0 {
		fr.tyEnv = in.implEnvFor(im, t)
	}
	if im.Trait != nil {
		if fr.tyEnv == nil {
			fr.tyEnv = map[string]*Ty{}
		}
	}
	var ct *Ty
	if c.Type != nil {
		ct = in.resolveTy(c.Type, fr)
	}
	v := in.eval(c.Value, fr, ct)
	v = in.coerce(v, ct)
	if len(im.Params) == 0 {
		if im.constVals == nil {
			im.constVals = map[string]*Value{}
		}
		im.constVals[c.Name] = &v
	}
	return v
}

// adaptSelf adjusts a receiver argument for a method's self kind when the
// method is called through a path (Type::method(x)).
func adaptSelf(fn *FnDef, v Value) Value {
	sp := fn.Item.Sig.SelfParam
	if sp.Ref {
		if v.T != VRef {
			return refTo(v)
		}
		return v
	}
	if sp.Type == nil && v.T == VRef {
		return copyVal(*v.Ref())
	}
	return v
}

// assocValue evaluates Type::NAME or Type::function used as a value.
func (in *Interp) assocValue(a *assocItem, fr *Frame, want *Ty, pos syntax.Pos) Value {
	t := a.Ty
	if v := enumVariant(t, a.Name); v != nil {
		return in.entityValue(v, &syntax.Path{Pos: pos, Segments: []syntax.PathSegment{{Name: a.Name}}}, fr, want, pos)
	}
	if !t.known() && t != nil && t.K == TyParam && fr != nil {
		// `<T as Job>::execute` in `fn new<T: Job>(data: *const T)`: T is
		// the pointee type of the argument.
		if pt := in.paramTyFromArgs(fr, t.Name, pos); pt != nil {
			t = pt
		}
	}
	if !t.known() && want.known() && !(want.Def == fnPtrDef) {
		t = want
	}
	// `<_>::default` as a value: Self is what the call returns, known from
	// a wanted `fn() -> T`, else from the call's own expected type.
	if !t.known() && t != nil && t.K == TyInfer {
		if want.known() && want.Def == fnPtrDef && len(want.Args) == 0 && want.Assoc["Output"].known() {
			t = want.Assoc["Output"]
		} else {
			name, trait := a.Name, a.Trait
			return nativeClosure("<_>::"+name, func(in *Interp, args []Value, cw *Ty) Value {
				if !cw.known() {
					fail(pos, "type annotations needed for `<_>::%s`", name)
					return unitV
				}
				return in.callAssocValues(&assocItem{Ty: cw, Name: name, Trait: trait}, args, fr, cw, pos)
			})
		}
	}
	// Inherent items come before trait items: in `impl Float for f32`,
	// `Self::MANTISSA_DIGITS` is f32's own constant, not the impl's.
	if a.Trait == nil && t.known() && t.Def.Kind == TDPrim {
		if v, ok := nativeAssocConst(t.Def, a.Name); ok {
			return v
		}
	}
	fn, im, cv, native := in.findAssoc(t, a.Name, a.Trait)
	switch {
	case fn != nil:
		c := &Callable{Kind: CUser, Fn: fn, SelfTy: in.selfTyFor(im, t), Name: fn.Name}
		c.TyArgs = in.implTyArgs(im, t, nil)
		if fn.HasSelf() {
			// Wrap so that callers can pass the receiver by value or reference.
			return nativeClosure(fn.Name, func(in *Interp, args []Value, want *Ty) Value {
				if len(args) > 0 {
					args[0] = adaptSelf(fn, args[0])
				}
				return in.callFn(c, args, want, pos)
			})
		}
		return fnV(c)
	case cv != nil:
		return in.assocConst(im, cv, t)
	case native != nil:
		if t.known() {
			if v, ok := nativeAssocConst(t.Def, a.Name); ok {
				return v
			}
		}
		tt := t
		return nativeClosure(a.Name, func(in *Interp, args []Value, want *Ty) Value {
			return native(in, args, in.assocWant(tt, a, want, fr))
		})
	}
	if t.known() {
		if v, ok := nativeAssocConst(t.Def, a.Name); ok {
			return v
		}
		if nativeMethodFor(t.Def, a.Name) != nil || universalTable[a.Name] != nil {
			name := a.Name
			var turboWant *Ty // str::parse::<u8> as a function value
			if a.Args != nil && len(a.Args.Args) > 0 && a.Args.Args[0].Type != nil && (name == "parse" || name == "try_into") {
				turboWant = defTy(resultDef, in.resolveTy(a.Args.Args[0].Type, fr), inferTy)
			}
			return nativeClosure(name, func(in *Interp, args []Value, want *Ty) Value {
				if len(args) == 0 {
					fail(pos, "no function or associated item named `%s` found for `%s`", name, t)
				}
				if turboWant != nil {
					want = turboWant
				}
				m := in.lookupMethod(args[0], name, pos)
				return in.invokeMethod(m, args[0], args[1:], want, pos)
			})
		}
		if a.Name == "default" {
			// `i32::default` as a function value.
			return nativeClosure("default", func(in *Interp, args []Value, _ *Ty) Value {
				return in.defaultFor(t, pos)
			})
		}
	}
	failCode(pos, "E0599", "no associated item named `%s` found for `%s`", a.Name, t)
	return unitV
}

// paramTyFromArgs is the type the current fn's argument gives its type
// parameter name when a parameter is declared `name`, `&name` or `*const
// name` (the value's, or its pointee's, type), or nil.
func (in *Interp) paramTyFromArgs(fr *Frame, name string, pos syntax.Pos) *Ty {
	if fr == nil || fr.fn == nil || fr.fn.Item == nil {
		return nil
	}
	for _, p := range fr.fn.Item.Sig.Params {
		ip, ok := p.Pat.(*syntax.IdentPat)
		if !ok {
			continue
		}
		pt, indirect := p.Type, false
		switch x := pt.(type) {
		case *syntax.RefType:
			pt, indirect = x.Elem, true
		case *syntax.PtrType:
			pt, indirect = x.Elem, true
		}
		path, ok := pt.(*syntax.PathType)
		if !ok || path.Path == nil || path.Path.QSelf != nil || len(path.Path.Segments) != 1 || path.Path.Segments[0].Name != name {
			continue
		}
		cell := in.lookupVar(fr, ip.Name, ip.Mark)
		if cell == nil {
			continue
		}
		v := *cell
		if indirect {
			if v.T != VRef && v.T != VPtr {
				continue
			}
			inner := in.derefPlace(v, pos)
			if inner == nil {
				continue
			}
			v = *inner
		}
		if t := in.valueTy(v); fullyTyped(t) {
			return t
		}
	}
	return nil
}

// enumVariant returns the named variant when t is an enum type.
func enumVariant(t *Ty, name string) *VariantDef {
	if t.known() && t.Def.Kind == TDEnum {
		if i, ok := t.Def.VariantIdx[name]; ok {
			return t.Def.Variants[i]
		}
	}
	return nil
}

// CmpTraitCallAsBinary rewrites `PartialEq::eq(a, b)` (and ne, and
// PartialOrd's lt/le/gt/ge) as the operator form `*a == *b`, which is its
// definition: the impl is picked by both operand types, not by `a`'s alone
// (clap's `PartialEq::eq(self.as_str(), other)` with other: &str must not
// take clap's `impl PartialEq<OsStr> for str`).
func CmpTraitCallAsBinary(trait, method string, args []syntax.Expr, pos syntax.Pos) (*syntax.BinaryExpr, bool) {
	if len(args) != 2 {
		return nil, false
	}
	var op string
	switch trait + "::" + method {
	case "PartialEq::eq":
		op = "=="
	case "PartialEq::ne":
		op = "!="
	case "PartialOrd::lt":
		op = "<"
	case "PartialOrd::le":
		op = "<="
	case "PartialOrd::gt":
		op = ">"
	case "PartialOrd::ge":
		op = ">="
	default:
		return nil, false
	}
	base := syntax.ExprBase{Pos: pos}
	return &syntax.BinaryExpr{ExprBase: base, Op: op,
		L: &syntax.UnaryExpr{ExprBase: base, Op: "*", X: args[0]},
		R: &syntax.UnaryExpr{ExprBase: base, Op: "*", X: args[1]}}, true
}

// callTraitItem calls Trait::name(args) (e.g. Default::default(), From::from(x),
// Iterator::next(&mut it)).
func (in *Interp) callTraitItem(r *traitItemRef, argExprs []syntax.Expr, fr *Frame, want *Ty, pos syntax.Pos) Value {
	if r.TraitArgs == nil && r.Trait.Mod != nil && r.Trait.Mod.Crate == in.g.std {
		if be, ok := CmpTraitCallAsBinary(r.Trait.Name, r.Name, argExprs, pos); ok {
			return in.eval(be, fr, want)
		}
	}
	tf := r.Trait.Fns[r.Name]
	if tf != nil && tf.HasSelf() && len(argExprs) > 0 {
		args := in.evalArgs(argExprs, fr, nil)
		if in.ctl != ctlNone {
			return unitV
		}
		if v, ok := in.callFmtTrait(r, args, pos); ok {
			return v
		}
		// `Trait::m(x)` names the trait: use x's impl of it, not whatever
		// method lookup would find first (an inherent `len`, say).
		var traitArgs []*Ty // `Bar::<bool>::bar(&s)`: the impl of Bar<bool>
		if r.TraitArgs != nil && !r.TraitArgs.Paren {
			traitArgs = in.genericArgTys(r.TraitArgs, fr)
		}
		// A `&self` method given `&&X`: Self is the reference `&X`, whose
		// impl (`impl<T: Tr> Tr for &T`) is the one called, not X's.
		if sp := tf.Item.Sig.SelfParam; sp != nil && sp.Ref && sp.Type == nil && args[0].T == VRef && args[0].Ref() != nil && args[0].Ref().T == VRef {
			st := in.valueTy(*args[0].Ref())
			for _, im := range r.Trait.Impls {
				if _, isRef := im.SelfAST.(*syntax.RefType); !isRef {
					continue
				}
				f, ok := im.Fns[r.Name]
				if !ok {
					f = in.traitDefaultFn(r.Trait, r.Name)
				}
				if f != nil && in.implMatchesTy(im, st) && in.implMatchesTraitArgs(im, traitArgs) {
					return in.invokeMethod(&methodRef{fn: f, impl: im}, args[0], args[1:], want, pos)
				}
			}
		}
		if def := typeDefOf(unwrapRefs(args[0])); def != nil {
			for _, im := range def.Impls {
				if im.Trait != r.Trait {
					continue
				}
				f, ok := im.Fns[r.Name]
				if !ok {
					f = in.traitDefaultFn(r.Trait, r.Name)
				}
				if f != nil && in.implMatchesTy(im, in.valueTy(unwrapRefs(args[0]))) && in.implMatchesTraitArgs(im, traitArgs) {
					return in.invokeMethod(&methodRef{fn: f, impl: im}, args[0], args[1:], want, pos)
				}
			}
		}
		m := in.lookupMethod(args[0], r.Name, pos)
		return in.invokeMethod(m, args[0], args[1:], want, pos)
	}
	args := in.evalArgs(argExprs, fr, nil)
	if in.ctl != ctlNone {
		return unitV
	}
	if t := in.selfArgTy(tf, args); t != nil {
		// `Equal::isEq(&a, &b)` with `fn isEq(a: &Self, b: &Self)`.
		return in.callAssocValues(&assocItem{Ty: t, Name: r.Name, Trait: r.Trait}, args, fr, want, pos)
	}
	if want.known() {
		return in.callAssocValues(&assocItem{Ty: want, Name: r.Name, Trait: r.Trait}, args, fr, want, pos)
	}
	if len(args) > 0 {
		if m := in.tryLookupMethod(args[0], r.Name); m != nil {
			return in.invokeMethod(m, args[0], args[1:], want, pos)
		}
	}
	if (r.Name == "from" || r.Name == "into") && r.Trait.Mod.Crate == in.g.std {
		return args[0]
	}
	if r.Name == "default" && len(args) == 0 {
		return nativeV(&LazyDefault{})
	}
	if t := in.boundParamTy(fr, r.Trait); t != nil {
		// Last resort, `fn compare<F: Float>() { Float::two_pi() }`: the
		// only type parameter bounded by the trait is Self.
		return in.callAssocValues(&assocItem{Ty: t, Name: r.Name, Trait: r.Trait}, args, fr, want, pos)
	}
	fail(pos, "type annotations needed for `%s::%s`", r.Trait.Name, r.Name)
	return unitV
}

// boundParamTy returns the binding of the enclosing function's only type
// parameter bounded by trait tr, if known.
func (in *Interp) boundParamTy(fr *Frame, tr *TraitDef) *Ty {
	if fr == nil || fr.fn == nil {
		return nil
	}
	gens := &fr.fn.Item.Sig.Generics
	var found string
	note := func(name string, bounds []syntax.Bound) bool {
		for _, b := range bounds {
			if b.Trait == nil {
				continue
			}
			if t, ok := in.resolvePathIn(b.Trait, nsType, fr.fn.Mod, nil).(*TraitDef); ok && in.traitImplies(t, tr) {
				if found != "" && found != name {
					return false // ambiguous
				}
				found = name
			}
		}
		return true
	}
	for _, gp := range gens.Params {
		if gp.Kind == syntax.TypeParam && !note(gp.Name, gp.Bounds) {
			return nil
		}
	}
	for _, wp := range gens.Where {
		if p, ok := wp.Type.(*syntax.PathType); ok && len(p.Path.Segments) == 1 && !note(p.Path.Segments[0].Name, wp.Bounds) {
			return nil
		}
	}
	if found == "" {
		return nil
	}
	t := fr.tyEnv[found]
	if !t.known() {
		t = in.bindLazy(fr, found)
	}
	if t.known() {
		return t
	}
	return nil
}

func (in *Interp) traitItemValue(r *traitItemRef, fr *Frame, want *Ty, pos syntax.Pos) Value {
	if c, ok := r.Trait.Consts[r.Name]; ok && want.known() {
		_ = c
		return in.assocValue(&assocItem{Ty: want, Name: r.Name, Trait: r.Trait}, fr, want, pos)
	}
	name := r.Name
	tr := r.Trait
	// `let f: fn() -> i32 = Default::default;`: Self from the fn pointer type.
	var fnSelf *Ty
	if tf := tr.Fns[name]; tf != nil && !tf.HasSelf() && want.known() && want.Def == fnPtrDef {
		env := map[string]*Ty{"Self": nil}
		sig := &tf.Item.Sig
		if out := want.Assoc["Output"]; out != nil && sig.Ret != nil {
			in.unifyAST(sig.Ret, out, tr.Mod, env)
		}
		for i, p := range sig.Params {
			if i < len(want.Args) && !env["Self"].known() {
				in.unifyAST(p.Type, want.Args[i], tr.Mod, env)
			}
		}
		fnSelf = env["Self"]
	}
	return nativeClosure(name, func(in *Interp, args []Value, w *Ty) Value {
		if fnSelf.known() {
			return in.callAssocValues(&assocItem{Ty: fnSelf, Name: name, Trait: tr}, args, fr, w, pos)
		}
		if len(args) > 0 {
			if m := in.tryLookupMethod(args[0], name); m != nil {
				return in.invokeMethod(m, args[0], args[1:], w, pos)
			}
		}
		if t := in.selfArgTy(tr.Fns[name], args); t != nil {
			return in.callAssocValues(&assocItem{Ty: t, Name: name, Trait: tr}, args, fr, w, pos)
		}
		if w.known() {
			return in.callAssocValues(&assocItem{Ty: w, Name: name, Trait: tr}, args, fr, w, pos)
		}
		if len(args) == 1 && (name == "from" || name == "into") && tr.Mod.Crate == in.g.std {
			return args[0]
		}
		if name == "default" && len(args) == 0 {
			return nativeV(&LazyDefault{})
		}
		if t := in.boundParamTy(fr, tr); t != nil {
			return in.callAssocValues(&assocItem{Ty: t, Name: name, Trait: tr}, args, fr, w, pos)
		}
		if (name == "deref" || name == "deref_mut") && len(args) == 1 && args[0].T == VRef && tr.Mod.Crate == in.g.std {
			// `.map(Deref::deref)` on std smart pointers and containers.
			mut := name == "deref_mut"
			switch p := args[0].Ref(); p.T {
			case VString:
				return strV(p.Str())
			case VVec:
				return Value{T: VSlice, K: args[0].K, R: p.R}
			case VBox:
				return refV(&p.R.(*Box).V, mut)
			}
		}
		fail(pos, "type annotations needed for `%s::%s`", tr.Name, name)
		return unitV
	})
}

// selfArgTy returns the Self type of a trait function call from the first
// argument whose declared type is Self, &Self, &mut Self, a slice of Self
// (`fn slice_as_bytes(s: &[Self])`, typed by its first element), or a
// smart pointer to Self (`fn wake(arc_self: Arc<Self>)`, tokio's Wake).
func (in *Interp) selfArgTy(tf *FnDef, args []Value) *Ty {
	if tf == nil || tf.HasSelf() {
		return nil
	}
	for i, p := range tf.Item.Sig.Params {
		if i >= len(args) {
			break
		}
		pt := p.Type
		if rt, ok := pt.(*syntax.RefType); ok {
			pt = rt.Elem
		} else if pp, ok := pt.(*syntax.PtrType); ok {
			// `fn set(this: *const Self)` given `&latch`.
			pt = pp.Elem
		}
		v := unwrapRefs(args[i])
		if st, ok := pt.(*syntax.SliceType); ok {
			pt = st.Elem
			switch v.T {
			case VArray, VVec, VSlice:
				if l := v.List(); len(l.E) > 0 {
					v = unwrapRefs(l.E[0])
				} else {
					continue
				}
			default:
				continue
			}
		}
		if path, ok := pt.(*syntax.PathType); ok && path.Path.QSelf == nil && len(path.Path.Segments) >= 1 {
			last := path.Path.Segments[len(path.Path.Segments)-1]
			if last.Args != nil && len(last.Args.Args) == 1 && last.Args.Args[0].Type != nil {
				switch last.Name {
				case "Rc", "Arc":
					if r, ok := v.R.(*RcPtr); ok && v.T == VNative {
						pt, v = last.Args.Args[0].Type, unwrapRefs(r.b.val)
					}
				case "Box":
					if v.T == VBox {
						pt, v = last.Args.Args[0].Type, unwrapRefs(v.R.(*Box).V)
					}
				}
			}
		}
		if path, ok := pt.(*syntax.PathType); ok && path.Path.QSelf == nil && len(path.Path.Segments) == 1 && path.Path.Segments[0].Name == "Self" {
			if t := in.valueTy(v); t.known() {
				return t
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Method calls

func (in *Interp) evalMethodCall(e *syntax.MethodCallExpr, fr *Frame, want *Ty) Value {
	if !want.known() && (e.Method == "unwrap_or_default" || e.Method == "downcast" && e.Turbo == nil) {
		// `None.map(|s| s.to_string()).unwrap_or_default()`: the None carries
		// no T at runtime; the checker fixed it from the closure's result.
		if t := in.g.exprTypes[e]; hintTy(t) {
			want = t
		}
	}
	var recvPlace *Value
	if w := in.convResultWant(e, fr, want); w != nil {
		// `let x: u8 = s.parse().unwrap()` / `let c: NonZero<u8> =
		// NonZero::new(6).unwrap()`: type the receiver call.
		v := in.eval(e.Recv, fr, w)
		recvPlace = new(Value)
		*recvPlace = v
	} else {
		saved := in.mutPlace
		in.mutPlace = in.methodWantsMut(e.Method)
		recvPlace = in.evalPlace(e.Recv, fr)
		in.mutPlace = saved
	}
	if in.ctl != ctlNone {
		return unitV
	}
	if in.constCheck && recvPlace != nil {
		if name, ok := in.externCells[recvPlace]; ok {
			in.constUB(e.Pos, "cannot access extern static `%s`", name)
		}
		if sc := in.staticCells[recvPlace]; sc != nil {
			if sc == in.initStatic {
				in.constUB(e.Pos, "encountered static that tried to access itself during initialization")
			}
			if !in.constInStatic && sc.Mut {
				in.constUB(e.Pos, "constant accesses mutable global memory")
			}
		}
	}
	savedMut := in.mutPlace
	in.mutPlace = in.methodWantsMut(e.Method)
	savedMod := in.callerMod
	in.callerMod = fr.mod
	savedFr := in.callerFr
	in.callerFr = fr
	savedDyn := in.dynArgs
	in.dynArgs, _ = e.DynArgs.([]*Ty)
	savedWant := in.methodWant
	in.methodWant = nil
	if want.known() {
		in.methodWant = want
	}
	savedArgTys := in.methodArgTys
	in.methodArgTys = nil
	if len(e.Args) > 0 && in.g.exprTypes != nil {
		in.methodArgTys = make([]*Ty, len(e.Args))
		for i, a := range e.Args {
			in.methodArgTys[i] = in.g.exprTypes[a]
		}
	}
	// `self.t.clone()` wanted as T = &isize (a bound `T: Clone` resolves to
	// <&isize as Clone>): the reference is copied, not its pointee cloned.
	savedKeep := in.cloneKeepsRef
	in.cloneKeepsRef = want.known() && want.Def == refDef
	m, selfPlace := in.lookupMethodPlace(recvPlace, e.Method, e.Pos)
	// `p.as_mut()` with `p: Pin<&mut Option<T>>` (the checker typed it): Pin's
	// inherent method, not the pointee's (Option::as_mut).
	if pinMethodNames[e.Method] && in.isPinExpr(e.Recv) {
		switch e.Method {
		case "as_mut", "as_ref":
			mut := e.Method == "as_mut"
			m, selfPlace = &methodRef{native: func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				return pinProject(recv, mut)
			}}, recvPlace
		default:
			if pm := interpOnlyUniversal[e.Method]; pm != nil {
				m, selfPlace = &methodRef{native: pm}, recvPlace
			}
		}
	}
	in.cloneKeepsRef = savedKeep
	in.dynArgs = savedDyn
	in.methodWant = savedWant
	in.methodArgTys = savedArgTys
	in.mutPlace = savedMut
	in.callerMod, in.callerFr = savedMod, savedFr
	if m.native != nil {
		args := in.evalArgs(e.Args, fr, nativeArgWants(selfPlace, e.Method, len(e.Args)))
		if in.ctl != ctlNone {
			return unitV
		}
		if e.Method == "fmt" && len(args) == 1 && fr != nil && fr.fn != nil && fr.fn.Impl != nil && fr.fn.Impl.Trait != nil && fr.fn.Impl.Trait.Mod != nil && fr.fn.Impl.Trait.Mod.Crate == in.g.std {
			if fv := deref(args[0]); fv.T == VNative {
				if f, ok := fv.R.(*Formatter); ok {
					if kind, ok := fmtTraitSpec(fr.fn.Impl.Trait.Name); ok {
						in.fmtValue(f.buf, *selfPlace, kind, &f.st, e.Pos)
						return fmtOk()
					}
				}
			}
		}
		recvRef := 0
		if recvPlace.T == VRef {
			recvRef = 1 + int(recvPlace.K)
		}
		res := m.native(in, selfPlace, args, &callCtx{want: want, pos: e.Pos, exprPos: leftmost(e).ExprPos(), turbo: e.Turbo, fr: fr, name: e.Method, recvRef: recvRef})
		if in.g.anyDrop && recvPlace.T != VRef && (consumesSelf[e.Method] || iterAdapterTakesSelf(*selfPlace, e.Method)) {
			in.markMoved(selfPlace) // the by-value receiver now belongs to the result
		}
		return res
	}
	fn := m.fn
	if m.impl != nil && len(m.impl.Params) == 0 && m.impl.SelfDef != nil && len(m.impl.SelfDef.Generics) > 0 {
		if implSelf := in.resolveTyIn(m.impl.SelfAST, m.impl.Mod, nil, nil); isConcrete(implSelf) && implSelf.Def == typeDefOf(*selfPlace) {
			*selfPlace = in.coerce(*selfPlace, implSelf)
		}
	}
	var tyArgs map[string]*Ty
	if e.Turbo != nil {
		tyArgs = in.turbofish(fn.Item.Sig.Generics, e.Turbo, fr)
	}
	var wants []*Ty
	if m.impl != nil && fn.Trait == nil {
		wants = in.paramWants(fn, fr, tyArgs)
	}
	args := in.evalArgs(e.Args, fr, wants)
	if in.ctl != ctlNone {
		return unitV
	}
	self := in.selfArg(fn, selfPlace, recvPlace)
	all := make([]Value, 0, len(args)+1)
	all = append(all, self)
	all = append(all, args...)
	var selfTy *Ty
	if m.impl != nil && m.impl.SelfDef != nil && len(m.impl.SelfDef.Generics) == 0 {
		selfTy = defTy(m.impl.SelfDef)
	} else if fn.Trait != nil || (m.impl != nil && m.impl.SelfDef == nil) {
		selfTy = in.valueTy(*selfPlace)
	}
	if fn.Trait != nil && m.impl != nil && len(fn.Trait.Params) > 0 {
		// A provided method called through `impl Bar<u8> for S`: T = u8.
		for p, t := range in.implTraitArgs(m.impl, selfTy) {
			if tyArgs == nil {
				tyArgs = map[string]*Ty{}
			}
			if _, set := tyArgs[p]; !set {
				tyArgs[p] = t
			}
		}
	}
	if e.DynRecv && fn.Impl != nil && fn.Impl.Trait != nil && hasTrackCaller(fn.Item.Attrs) && !fn.traitDeclTracked() {
		// Through a vtable only the trait declaration's #[track_caller]
		// counts: the impl's own attribute makes Location::caller() its
		// declaration, as for a call through a fn pointer.
		prevT := in.tracked
		in.tracked = false
		v := in.callUser(fn, all, tyArgs, selfTy, want, fn.Item.ItemPos())
		in.tracked = prevT
		return v
	}
	return in.callUser(fn, all, tyArgs, selfTy, want, e.Pos)
}

// selfArg builds the self argument for a user method found at selfPlace.
func (in *Interp) selfArg(fn *FnDef, selfPlace, recvPlace *Value) Value {
	sp := fn.Item.Sig.SelfParam
	switch {
	case sp.Ref:
		return refV(selfPlace, sp.Mut)
	case sp.Type != nil:
		// self: Box<Self>, self: Rc<Self>, self: &Self, self: Pin<&mut Self>...
		switch st := sp.Type.(type) {
		case *syntax.RefType:
			if pt, ok := st.Elem.(*syntax.PathType); ok {
				name := pt.Path.Segments[len(pt.Path.Segments)-1].Name
				if name == "Box" || name == "Rc" || name == "Arc" {
					// e.g. `self: &Rc<Self>`, `self: &Arc<Self>`, `self: &Box<Self>`:
					// borrow the wrapper in the receiver's deref chain.
					p := recvPlace
					for range 8 {
						if name == "Box" && p.T == VBox {
							return refV(p, st.Mut)
						}
						if p.T == VNative {
							if r, ok := p.R.(*RcPtr); ok && ((name == "Rc" && !r.arc) || (name == "Arc" && r.arc)) {
								return refV(p, st.Mut)
							}
						}
						if p.T != VRef {
							break
						}
						p = p.Ref()
					}
				}
			}
			return refV(selfPlace, st.Mut)
		case *syntax.PathType:
			name := st.Path.Segments[len(st.Path.Segments)-1].Name
			if name == "Self" {
				return in.moveSelf(selfPlace)
			}
			// Pin is transparent: `self: Pin<&mut Self>` borrows the receiver.
			if args := st.Path.Segments[len(st.Path.Segments)-1].Args; name == "Pin" && args != nil && len(args.Args) == 1 {
				if rt, ok := args.Args[0].Type.(*syntax.RefType); ok {
					return refV(selfPlace, rt.Mut)
				}
			}
			// Find the wrapper (Box/Rc) in the receiver's deref chain.
			p := recvPlace
			for range 8 {
				if p.T == VBox || p.T == VNative {
					return in.moveSelf(p)
				}
				if p.T != VRef {
					break
				}
				p = p.Ref()
			}
			return in.moveSelf(selfPlace)
		}
		return in.moveSelf(selfPlace)
	}
	if fn.Impl != nil {
		if rt, ok := fn.Impl.SelfAST.(*syntax.RefType); ok {
			// `impl Tr for &T { fn f(self) }`: self is the reference.
			if selfPlace.T == VRef {
				return copyVal(*selfPlace)
			}
			return refV(selfPlace, rt.Mut)
		}
	}
	return in.moveSelf(selfPlace)
}

// moveSelf passes the by-value receiver at p: the place no longer owns it.
func (in *Interp) moveSelf(p *Value) Value {
	v := copyVal(*p)
	if in.g.anyDrop {
		in.markMoved(p)
	}
	return v
}

// invokeMethod calls a resolved method with an explicit receiver value.
func (in *Interp) invokeMethod(m *methodRef, self Value, args []Value, want *Ty, pos syntax.Pos) Value {
	return in.invokeMethodTurbo(m, self, args, want, pos, nil, nil)
}

// invokeMethodTurbo is invokeMethod for a UFCS call `Type::m::<..>(self, ..)`:
// a native method sees the turbofish as a method call's would.
func (in *Interp) invokeMethodTurbo(m *methodRef, self Value, args []Value, want *Ty, pos syntax.Pos, turbo *syntax.GenericArgs, fr *Frame) Value {
	if m.native != nil {
		p := new(Value)
		*p = self
		// Natives expect the receiver at the owning type: strip references.
		for p.T == VRef {
			p = p.Ref()
		}
		return m.native(in, p, args, &callCtx{want: want, pos: pos, turbo: turbo, fr: fr})
	}
	fn := m.fn
	sp := fn.Item.Sig.SelfParam
	if sp != nil {
		if sp.Ref {
			if self.T != VRef {
				self = refTo(self)
			}
		} else if sp.Type == nil {
			if m.impl != nil && isRefTypeAST(m.impl.SelfAST) {
				// `impl Tr for &T { fn f(self) }`: self is the reference.
				for self.T == VRef && self.Ref().T == VRef {
					self = *self.Ref()
				}
				if self.T != VRef {
					self = refTo(self)
				}
			} else {
				for self.T == VRef {
					self = copyVal(*self.Ref())
				}
			}
		}
	}
	all := make([]Value, 0, len(args)+1)
	if sp != nil {
		all = append(all, self)
	}
	all = append(all, args...)
	var selfTy *Ty
	if fn.Trait != nil || (m.impl != nil && m.impl.SelfDef == nil) {
		selfTy = in.valueTy(deref(self))
	}
	var tyArgs map[string]*Ty
	if fn.Trait != nil && m.impl != nil && len(fn.Trait.Params) > 0 {
		tyArgs = in.implTraitArgs(m.impl, selfTy)
	}
	return in.callUser(fn, all, tyArgs, selfTy, want, pos)
}

// implTraitArgs maps the type parameters of im's trait to the arguments
// im gives it (`impl Bar<u8> for S`: T = u8), for a provided method of
// the trait called through im.
func (in *Interp) implTraitArgs(im *Impl, selfTy *Ty) map[string]*Ty {
	if im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
		return nil
	}
	ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
	if ga == nil || ga.Paren {
		return nil
	}
	env := in.implEnvFor(im, selfTy)
	out := map[string]*Ty{}
	k := 0
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
			continue
		}
		if k < len(im.Trait.Params) {
			var t *Ty
			func() {
				// An argument gorust cannot resolve stays unbound.
				defer func() {
					if r := recover(); r != nil {
						if _, ok := r.(*CompileError); !ok {
							panic(r)
						}
					}
				}()
				t = in.resolveTyIn(a.Type, im.Mod, env, nil)
			}()
			if t.known() {
				out[im.Trait.Params[k]] = t
			}
		}
		k++
	}
	return out
}

func (in *Interp) methodHasSelf(m *methodRef) bool {
	return m.native != nil || m.fn.HasSelf()
}

// lookupMethod resolves a method on a value, failing if none exists.
func (in *Interp) lookupMethod(v Value, name string, pos syntax.Pos) *methodRef {
	p := new(Value)
	*p = v
	m, _ := in.lookupMethodPlace(p, name, pos)
	return m
}

func (in *Interp) tryLookupMethod(v Value, name string) *methodRef {
	p := new(Value)
	*p = v
	m, _ := in.findMethodPlace(p, name)
	return m
}

func (in *Interp) lookupMethodPlace(p *Value, name string, pos syntax.Pos) (*methodRef, *Value) {
	m, at := in.findMethodPlace(p, name)
	if m == nil && in.callerMod != nil {
		// Privacy only steers autoderef; never turn a miss into an error.
		saved := in.callerMod
		in.callerMod = nil
		m, at = in.findMethodPlace(p, name)
		in.callerMod = saved
	}
	if m == nil {
		fail(pos, "no method named `%s` found for `%s` in the current scope", name, in.typeName(*p))
	}
	return m, at
}

// findMethodPlace performs method lookup with auto-deref, returning the
// method and the place of the receiver at the level where it was found.
func (in *Interp) findMethodPlace(p *Value, name string) (*methodRef, *Value) {
	start := p
	for depth := 0; depth < 16; depth++ {
		v := *p
		if v.T == VRef && v.Ref() != nil {
			// Receiver type &dyn Local: a `&self` method of `impl Tr for
			// dyn Local` matches by value, before impls on &T.
			if o, ok := v.Ref().R.(*DynObj); ok && v.Ref().T == VNative {
				if m := in.dynImplMethod(o.tr, name); m != nil {
					return m, v.Ref()
				}
			}
		}
		if def := typeDefOf(v); def != nil {
			if m := in.methodOf(def, name, v); m != nil && in.methodVisible(m) {
				// rustc's by-value probe at a receiver &X: X's `&self`
				// method (receiver type &X) comes before the `&self` method
				// of an impl for &X itself, which needs an autoref.
				if v.T == VRef && v.Ref() != nil && autorefRefImpl(m) {
					if pd := typeDefOf(*v.Ref()); pd != nil {
						if m2 := in.methodOf(pd, name, *v.Ref()); m2 != nil && in.methodVisible(m2) && m2.fn != nil && m2.fn.Item != nil && m2.fn.Item.Sig.SelfParam != nil && m2.fn.Item.Sig.SelfParam.Ref && m2.fn.Item.Sig.SelfParam.Type == nil {
							return m2, v.Ref()
						}
					}
				}
				return m, p
			}
			// OsString and OsStr share VString/VStr runtime values on Linux;
			// check user extension-trait impls on OsString/OsStr too.
			if def == stringDef || def == strDef {
				for _, alias := range []*TypeDef{nativeDefs["OsString"], nativeDefs["OsStr"]} {
					if alias != nil {
						if m := in.userMethodOn(alias, name, v); m != nil && in.methodVisible(m) {
							return m, p
						}
					}
				}
			}
		}
		switch v.T {
		case VInt:
			if v.K == uint8(IUnk) {
				// An untyped literal takes the integer type whose impl
				// provides the method (`impl Foo for isize` + `3.foo()`).
				for _, k := range intLiteralKinds {
					if m := in.userMethodOn(intDefs[k], name, truncInt(k, 0)); m != nil {
						*p = castInt(v, k)
						return m, p
					}
				}
			}
		case VFloat:
			if v.K == FUnk {
				if m := in.userMethodOn(f32Def, name, floatV(F32, 0)); m != nil {
					*p = floatV(F32, v.Float())
					return m, p
				}
			}
		case VVec, VArray:
			// Vec<T> and [T; N] auto-deref to [T] for user impls on slices.
			if m := in.methodOf(sliceDef, name, v); m != nil {
				return m, p
			}
		case VString:
			if m := in.methodOf(strDef, name, v); m != nil {
				return m, p
			}
		}
		switch v.T {
		case VRef, VPtr:
			if v.T == VPtr {
				// Raw pointers do not auto-deref for method calls: impls on
				// `*const T` / `*const [T]` (and the pointer natives) apply.
				if m := in.methodOf(ptrDef, name, v); m != nil {
					return m, p
				}
			}
			if v.Ref() == nil {
				return nil, nil
			}
			// Types with impls on references (`impl Tr for &&T`) follow
			// rustc's probe at this step: receiver type U, then &U.
			if v.T == VRef {
				base, k := v, 0
				for base.T == VRef && base.Ref() != nil {
					base = *base.Ref()
					k++
				}
				if def := typeDefOf(base); def != nil {
					if m, at := in.refStepMethod(def, name, k, p); m != nil {
						return m, at
					}
				}
			}
			p = v.Ref()
			continue
		case VBox:
			// Box<T>: Clone clones the box, not the pointee; Box<str>::into_string returns String.
			if name == "clone" {
				if m := universalMethod(in, name, v); m != nil {
					return m, p
				}
			}
			if name == "deref" || name == "deref_mut" {
				// `Deref::deref` by name on a Box: a reference to the pointee.
				mut := name == "deref_mut"
				return &methodRef{native: func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
					b := recv.R.(*Box)
					return refV(&b.V, mut)
				}}, p
			}
			if name == "into_string" {
				if bv := v.R.(*Box).V; bv.T == VStr || bv.T == VString {
					return &methodRef{native: func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
						return strOwned(recv.R.(*Box).V.Str())
					}}, p
				}
			}
			p = &v.R.(*Box).V
			continue
		case VNative:
			if o, ok := v.R.(*DynObj); ok {
				// `impl Tr for dyn Local`: a trait object uses the dyn impl.
				if m := in.dynImplMethod(o.tr, name); m != nil {
					return m, p
				}
			}
			if d, ok := v.R.(derefer); ok {
				p = d.derefPlace()
				continue
			}
		case VStruct, VEnum:
			if q := in.userDeref(p, syntax.Pos{}); q != nil {
				p = q
				continue
			}
		}
		break
	}
	// Methods available on every type (clone, to_string, into, ...).
	if m := universalMethod(in, name, deref(*start)); m != nil {
		// `r.clone()` with `r: &T`, T: Clone: rustc's probe meets T's
		// `clone(&self)` at the by-value step, before `<&T as Clone>::clone`,
		// so the pointee is cloned rather than the reference copied (and
		// `rr.clone()` with `rr: &&T` copies the inner reference).
		if (name == "clone" || name == "to_owned") && start.T == VRef && start.Ref() != nil && (start.Ref().T == VRef || !in.cloneKeepsRef && in.pointeeIsClone(*start.Ref())) {
			return m, start.Ref()
		}
		return m, start
	}
	return nil, nil
}

// pointeeIsClone reports whether the value's type implements Clone (as far as
// method lookup on a reference to it is concerned).
func (in *Interp) pointeeIsClone(v Value) bool {
	switch v.T {
	case VStruct, VEnum:
		def := typeDefOf(v)
		if def == nil {
			return false
		}
		if def.Derives["Clone"] || def.Derives["Copy"] {
			return true
		}
		return in.userTraitMethod(def, "Clone", "clone") != nil
	case VNative:
		def := typeDefOf(v)
		if def == nil {
			return false
		}
		switch def.Name {
		case "Mutex", "RwLock", "Condvar", "Barrier", "File", "MutexGuard", "RwLockReadGuard", "RwLockWriteGuard", "RefMut", "Ref":
			return false
		}
		return !strings.HasPrefix(def.Name, "Atomic")
	}
	return true
}

func isRefTypeAST(t syntax.Type) bool {
	_, ok := t.(*syntax.RefType)
	return ok
}

// intLiteralKinds are tried, after the default i32, for untyped integer
// receivers.
var intLiteralKinds = []IntKind{I64, Isize, U8, U16, U32, U64, Usize, I8, I16, I128, U128}

// userMethodOn finds a non-native (user impl) method of def.
func (in *Interp) userMethodOn(def *TypeDef, name string, v Value) *methodRef {
	if m := in.methodOf(def, name, v); m != nil && m.native == nil {
		return m
	}
	return nil
}

// methodOf finds a method defined for values of def.
func (in *Interp) methodOf(def *TypeDef, name string, v Value) *methodRef {
	m, ok := def.methodCache[name]
	if !ok {
		m = in.staticMethodOf(def, name)
		if def.methodCache == nil {
			def.methodCache = map[string]*methodRef{}
		}
		def.methodCache[name] = m
	}
	if m == nil {
		return in.dynamicMethod(def, name, v)
	}
	if m.alts == nil && m.impl != nil && m.impl.Trait != nil && in.callerBoundRejects(m, in.valueTy(v)) {
		// `bytes.as_ref()` in `fn new<B: AsRef<[u8]>>(bytes: &B)` with B =
		// [u8] (winnow's BStr): the user's `AsRef<BStr> for [u8]` is not the
		// bound's trait instance; std's `AsRef<[T]> for [T]` is.
		return nil
	}
	if m.native != nil {
		// `|x: &T| x.is_ascii()` in `fn f<T: Unit>` with T = char: the bound's
		// trait method, not char's inherent one, as rustc resolves on T.
		if alt := in.boundTraitOverNative(def, name, v); alt != nil {
			return alt
		}
	}
	if m.alts != nil {
		// Several impls of this type define the method (e.g. `impl Foo for
		// Vec<i32>` and `impl Foo for Vec<u64>`), or one whose generic
		// bounds must hold: pick by the value's type.
		t := in.valueTy(v)
		boundsFailed := false
		var match []*methodRef
		for _, alt := range m.alts {
			if in.implMatchesTy(alt.impl, t) {
				if in.implBoundsHold(alt.impl, t) {
					match = append(match, alt)
					continue
				}
				boundsFailed = true
			}
		}
		if len(match) > 1 && in.dynArgs != nil {
			// `d.bar()` with `d: &dyn Bar<bool>`: the impl of Bar<bool>.
			var picked []*methodRef
			for _, alt := range match {
				if in.implMatchesTraitArgs(alt.impl, in.dynArgs) {
					picked = append(picked, alt)
				}
			}
			if len(picked) > 0 {
				match = picked
			}
		}
		if len(match) > 1 && in.methodArgTys != nil {
			// `cur.offset_from(&cp)` with `Offset for &str` and
			// `Offset<Checkpoint<&str>> for &str` (winnow): the impl whose
			// parameters take the checker-typed arguments.
			var picked []*methodRef
			for _, alt := range match {
				if alt.fn == nil || alt.fn.Item == nil || len(alt.fn.Item.Sig.Params) != len(in.methodArgTys) {
					continue
				}
				env := in.implEnvFor(alt.impl, t)
				fits := true
				for i, p := range alt.fn.Item.Sig.Params {
					at := in.methodArgTys[i]
					if !at.known() {
						continue
					}
					if pt := in.quietResolveTyEnv(p.Type, alt.impl.Mod, env, t); pt.known() && !tyCompatible(pt, at) {
						fits = false
						break
					}
				}
				if fits {
					picked = append(picked, alt)
				}
			}
			if len(picked) > 0 {
				match = picked
			}
		}
		if len(match) > 1 && in.methodWant != nil {
			// `let n: Resettable<Name> = Some("n").into_resettable()` with
			// `IntoResettable<StyledStr>` and `IntoResettable<Name>` both for
			// `Option<&str>` (clap): the impl whose result is the wanted type.
			var picked []*methodRef
			for _, alt := range match {
				if alt.fn == nil || alt.fn.Item == nil || alt.fn.Item.Sig.Ret == nil {
					continue
				}
				if rt := in.quietResolveTyEnv(alt.fn.Item.Sig.Ret, alt.impl.Mod, in.implEnvFor(alt.impl, t), t); rt.known() && tyCompatible(rt, in.methodWant) {
					picked = append(picked, alt)
				}
			}
			if len(picked) > 0 {
				match = picked
			}
		}
		if len(match) > 1 {
			// `impl Tr<u8> for X` and `impl Tr<usize> for X`: the caller's
			// bound `M: Tr<T>` names the instantiation.
			if alt := in.pickByCallerBound(match, t); alt != nil {
				return alt
			}
		}
		if len(match) > 0 {
			return match[0]
		}
		if dm := in.dynamicMethod(def, name, v); dm != nil {
			return dm
		}
		if boundsFailed {
			// The impl provably does not apply: let autoderef continue.
			return nil
		}
		return m.alts[0]
	}
	return m
}

// boundTraitOverNative returns the user trait impl method of def named name
// when the calling generic fn binds a type parameter to def under a bound of
// that trait (see pickByCallerBound), else nil.
func (in *Interp) boundTraitOverNative(def *TypeDef, name string, v Value) *methodRef {
	fr := in.callerFr
	if fr == nil || fr.fn == nil || fr.fn.Item == nil || len(fr.fn.Item.Sig.Generics.Params) == 0 {
		return nil
	}
	var alts []*methodRef
	for _, im := range def.Impls {
		if im.Trait != nil {
			if f, ok := im.Fns[name]; ok && f.HasSelf() {
				alts = append(alts, &methodRef{fn: f, impl: im})
			}
		}
	}
	if len(alts) == 0 {
		return nil
	}
	return in.pickByCallerBound(alts, in.valueTy(v))
}

// pickByCallerBound selects, among impls of one trait with different trait
// arguments, the one a bound of the calling generic function names for the
// receiver's type parameter.
func (in *Interp) pickByCallerBound(alts []*methodRef, t *Ty) *methodRef {
	m, _ := in.callerBoundPick(alts, t)
	return m
}

// callerBoundRejects reports whether a bound of the calling generic function
// on the receiver's type parameter names m's trait, only with trait
// arguments m's impl does not have.
func (in *Interp) callerBoundRejects(m *methodRef, t *Ty) bool {
	// An impl generic over its trait arguments (`impl<A> Thing<A> for
	// isize`) is every instance: it cannot be the wrong one.
	if ImplTraitArgsMentionParams(m.impl) || implTraitArgsMentionSelf(m.impl) {
		return false
	}
	got, named := in.callerBoundPick([]*methodRef{m}, t)
	return got == nil && named
}

// implTraitArgsMentionSelf reports whether a trait argument of im names Self
// (`impl IntoResettable<Self> for char`), which the bound matching below
// does not resolve.
func implTraitArgsMentionSelf(im *Impl) bool {
	if im == nil || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
		return false
	}
	ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
	if ga == nil {
		return false
	}
	for _, a := range ga.Args {
		if a.Type != nil && a.AssocName == "" && typeMentions(a.Type, "Self") {
			return true
		}
	}
	return false
}

// ImplTraitArgsMentionParams reports whether a trait argument of im names
// one of im's own type parameters.
func ImplTraitArgsMentionParams(im *Impl) bool {
	if im == nil || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 || len(im.Params) == 0 {
		return false
	}
	ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
	if ga == nil {
		return false
	}
	for _, a := range ga.Args {
		if a.Type != nil && a.AssocName == "" && typeMentionsAny(a.Type, im.Params) {
			return true
		}
	}
	return false
}

// callerBoundPick is pickByCallerBound, also reporting whether a bound with
// known trait arguments naming an alternative's trait applied to the
// receiver's type parameter.
func (in *Interp) callerBoundPick(alts []*methodRef, t *Ty) (*methodRef, bool) {
	fr := in.callerFr
	if fr == nil || fr.fn == nil || fr.fn.Item == nil || !t.known() {
		return nil, false
	}
	named := false
	gens := &fr.fn.Item.Sig.Generics
	try := func(name string, bounds []syntax.Bound) *methodRef {
		// A parameter still unbound (`f::<u8, _>(x)`) is the receiver's type.
		// name "" is a where-predicate on a concrete type already checked
		// to be the receiver's (`where Standard: Distribution<T>`).
		if name != "" {
			pt, ok := fr.tyEnv[name]
			if !ok || pt.known() && pt.Def != t.Def {
				return nil
			}
		}
		for _, b := range bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			// `T: Unit` (no trait arguments) matches an impl of Unit with none.
			ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
			tr, ok := in.resolvePathIn(b.Trait, nsType, fr.fn.Mod, nil).(*TraitDef)
			if !ok {
				continue
			}
			var want []*Ty
			if ga != nil {
				for _, a := range ga.Args {
					if a.Type != nil && a.AssocName == "" {
						want = append(want, in.resolveTy(a.Type, fr))
					}
				}
			}
			for _, alt := range alts {
				if alt.impl.Trait != tr || alt.impl.TraitPath == nil {
					continue
				}
				if name != "" && len(want) > 0 && allKnown(want) {
					named = true
				}
				i, ok := 0, true
				var iargs []syntax.GenericArg
				if iga := alt.impl.TraitPath.Segments[len(alt.impl.TraitPath.Segments)-1].Args; iga != nil {
					iargs = iga.Args
				}
				for _, a := range iargs {
					if a.Type == nil || a.AssocName != "" {
						continue
					}
					if i >= len(want) || !want[i].known() || !tyCompatible(in.resolveTyIn(a.Type, alt.impl.Mod, nil, nil), want[i]) {
						ok = false
						break
					}
					i++
				}
				if ok && i == len(want) {
					return alt
				}
			}
		}
		return nil
	}
	for _, p := range gens.Params {
		if m := try(p.Name, p.Bounds); m != nil {
			return m, true
		}
	}
	for _, wp := range gens.Where {
		pt, ok := wp.Type.(*syntax.PathType)
		if !ok || pt.Path.QSelf != nil {
			continue
		}
		if len(pt.Path.Segments) == 1 {
			if _, isParam := fr.tyEnv[pt.Path.Segments[0].Name]; isParam {
				if m := try(pt.Path.Segments[0].Name, wp.Bounds); m != nil {
					return m, true
				}
				continue
			}
		}
		if wt := in.resolveTy(wp.Type, fr); wt.known() && wt.Def == t.Def {
			if m := try("", wp.Bounds); m != nil {
				return m, true
			}
		}
	}
	return nil, named
}

func allKnown(ts []*Ty) bool {
	for _, t := range ts {
		if !t.known() {
			return false
		}
	}
	return true
}

// staticMethodOf finds methods that depend only on the type definition.
// When several impls of def provide the method, the result lists them in
// priority order (inherent before trait) in alts.
func (in *Interp) staticMethodOf(def *TypeDef, name string) *methodRef {
	var cands []*methodRef
	for _, im := range def.Impls {
		if im.Trait == nil {
			if f, ok := im.Fns[name]; ok && f.HasSelf() {
				cands = append(cands, &methodRef{fn: f, impl: im})
			}
		}
	}
	nm := nativeMethodFor(def, name)
	if len(cands) == 0 && nm != nil && nativeIsInherent(def, name) {
		// Runtime-provided inherent methods of std types ([T]::iter,
		// i32::abs) outrank user trait impls.
		return &methodRef{native: nm}
	}
	for _, im := range def.Impls {
		if im.Trait != nil {
			if f, ok := im.Fns[name]; ok && f.HasSelf() {
				cands = append(cands, &methodRef{fn: f, impl: im})
			}
		}
	}
	if len(cands) == 0 {
		if nm != nil {
			return &methodRef{native: nm}
		}
		for _, im := range def.Impls {
			if im.Trait != nil {
				if f := in.traitDefaultFn(im.Trait, name); f != nil {
					cands = append(cands, &methodRef{fn: f, impl: im})
				}
			}
		}
	}
	switch {
	case len(cands) == 0:
		return nil
	case len(cands) == 1 && !implHasBounds(cands[0].impl):
		return cands[0]
	}
	return &methodRef{alts: cands}
}

// traitBackedNatives are native methods that model std *trait* methods;
// a user trait impl's method of the same name is not shadowed by them.
var traitBackedNatives = map[string]bool{
	"clone": true, "clone_from": true, "to_owned": true, "to_string": true,
	"into_iter": true, "into": true, "try_into": true, "from": true,
	"eq": true, "ne": true, "cmp": true, "partial_cmp": true, "lt": true,
	"le": true, "gt": true, "ge": true, "max": true, "min": true, "clamp": true,
	"hash": true, "fmt": true, "next": true, "next_back": true, "map": true,
	"filter": true, "sum": true, "product": true, "count": true, "fold": true,
	"extend": true, "as_ref": true, "as_mut": true, "borrow": true,
	"borrow_mut": true, "deref": true, "deref_mut": true, "index": true,
	"index_mut": true, "default": true, "add": true, "sub": true, "mul": true,
	"div": true, "rem": true, "neg": true, "not": true,
}

// nativeIsInherent reports whether def's native method name is one of the
// type's own inherent methods. Vec/String/Box natives also cover methods
// of their deref targets ([T], str, T), which rank after the wrapper's
// trait methods, so those wrappers never take this shortcut.
func nativeIsInherent(def *TypeDef, name string) bool {
	if def == vecDef || def == stringDef || def == boxDef {
		return false
	}
	return !traitBackedNatives[name]
}

// implHasBounds reports whether an impl's generic parameters carry trait
// bounds (so whether it applies depends on the instantiation). Relaxed
// `?Sized` and lifetime bounds constrain nothing here.
func implHasBounds(im *Impl) bool {
	if im == nil || im.Item == nil {
		return false
	}
	for _, gp := range im.Item.Generics.Params {
		if gp.Kind != syntax.TypeParam {
			continue
		}
		for _, b := range gp.Bounds {
			if !b.Maybe && b.Lifetime == "" {
				return true
			}
		}
	}
	return len(im.Item.Generics.Where) > 0
}

// implBoundsHold checks an impl's bounds on its type parameters for the
// instantiation given by matching its self type against t
// (`impl<T> Downstream for W<T> where T: Foo` does not apply to W<i32>).
func (in *Interp) implBoundsHold(im *Impl, t *Ty) bool {
	if !implHasBounds(im) {
		return true
	}
	env := map[string]*Ty{}
	for _, p := range im.Params {
		env[p] = nil
	}
	in.unifyAST(im.SelfAST, t, im.Mod, env)
	check := func(name string, bounds []syntax.Bound) bool {
		pt := env[name]
		if !pt.known() {
			return true
		}
		for _, b := range bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			// std trait impls of runtime types are partly native, so only a
			// user trait's absence is conclusive.
			if tr, ok := in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef); ok && tr.Mod.Crate != in.g.std && !in.typeImplements(pt, tr) {
				return false
			} else if ok && tr.Name == "FromStr" && pt.Def != nil && (pt.Def.Kind == TDStruct || pt.Def.Kind == TDEnum) && pt.Def.Mod != nil && pt.Def.Mod.Crate != in.g.std && !in.typeImplements(pt, tr) {
				// A user type is FromStr only through its own impl.
				return false
			}
		}
		return true
	}
	for _, gp := range im.Item.Generics.Params {
		if gp.Kind == syntax.TypeParam && !check(gp.Name, gp.Bounds) {
			return false
		}
	}
	for _, wp := range im.Item.Generics.Where {
		if p, ok := wp.Type.(*syntax.PathType); ok && p.Path.QSelf == nil && len(p.Path.Segments) == 1 {
			if _, isParam := env[p.Path.Segments[0].Name]; isParam && !check(p.Path.Segments[0].Name, wp.Bounds) {
				return false
			}
		}
	}
	return true
}

// traitDefaultFn finds a provided method in a trait or its supertraits.
func (in *Interp) traitDefaultFn(tr *TraitDef, name string) *FnDef {
	if f, ok := tr.Fns[name]; ok && f.Item.Body != nil && f.HasSelf() {
		return f
	}
	return nil
}

// dynamicMethod handles methods whose availability depends on trait bounds
// (blanket impls), derives, and user Iterator impls.
func (in *Interp) dynamicMethod(def *TypeDef, name string, v Value) *methodRef {
	t := defTy(def)
	for _, im := range in.g.blanketImpls {
		f, ok := im.Fns[name]
		if !ok && im.Trait != nil {
			f = in.traitDefaultFn(im.Trait, name)
			ok = f != nil
		}
		if ok && f.HasSelf() && in.blanketApplies(im, t) {
			return &methodRef{fn: f, impl: im}
		}
	}
	// Inherent impls on `dyn Trait` apply to implementors used as trait objects.
	for _, im := range def.Impls {
		if im.Trait == nil {
			continue
		}
		for _, di := range im.Trait.dynImpls {
			if f, ok := di.Fns[name]; ok {
				return &methodRef{fn: f, impl: di}
			}
		}
		// Supertrait default methods.
		for _, s := range in.supertraits(im.Trait) {
			if f := in.traitDefaultFn(s, name); f != nil && !in.typeImplementsDirect(def, s) {
				return &methodRef{fn: f, impl: im}
			}
		}
	}
	if def.Kind == TDStruct || def.Kind == TDEnum {
		if m := in.derivedMethod(def, name); m != nil {
			return m
		}
		if in.implementsUserIterator(def) {
			if nm := iteratorMethods[name]; nm != nil {
				return &methodRef{native: func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
					it := iterV(&userIter{place: recv})
					return nm(in, &it, args, c)
				}}
			}
		}
	}
	return nil
}

func (in *Interp) supertraits(tr *TraitDef) []*TraitDef {
	if !tr.supersResolved {
		tr.supersResolved = true
		for _, b := range tr.Item.Supertraits {
			if b.Trait == nil {
				continue
			}
			if s, ok := in.resolvePathIn(b.Trait, nsType, tr.Mod, nil).(*TraitDef); ok {
				tr.Supers = append(tr.Supers, s)
			}
		}
	}
	return tr.Supers
}

// traitImplies reports whether a bound on t also bounds by tr (t is tr or
// has it as a transitive supertrait).
func (in *Interp) traitImplies(t, tr *TraitDef) bool {
	if t == tr {
		return true
	}
	for _, s := range in.supertraits(t) {
		if s != t && in.traitImplies(s, tr) {
			return true
		}
	}
	return false
}

func (in *Interp) implementsUserIterator(def *TypeDef) bool {
	for _, im := range def.Impls {
		if im.Trait != nil && im.Trait == in.g.iteratorTrait {
			return true
		}
	}
	return false
}

// userTraitMethod finds an explicit user impl method of the named trait.
func (in *Interp) userTraitMethod(def *TypeDef, trait, name string) *methodRef {
	for _, im := range def.Impls {
		if im.Trait != nil && im.Trait.Name == trait {
			if f, ok := im.Fns[name]; ok {
				return &methodRef{fn: f, impl: im}
			}
			if f := in.traitDefaultFn(im.Trait, name); f != nil {
				return &methodRef{fn: f, impl: im}
			}
		}
	}
	return nil
}

// findTraitMethod finds the impl of trait.method for v's type (through
// references), selecting among several impls by the right-hand operand.
func (in *Interp) findTraitMethod(v Value, trait, name string, rhs *Value) *methodRef {
	d := deref(v)
	def := typeDefOf(d)
	if def == nil {
		return nil
	}
	var found *methodRef
	for _, im := range def.Impls {
		if im.Trait == nil || im.Trait.Name != trait {
			continue
		}
		f, ok := im.Fns[name]
		if !ok {
			f = in.traitDefaultFn(im.Trait, name)
			if f == nil {
				continue
			}
		}
		m := &methodRef{fn: f, impl: im}
		if rhs == nil {
			return m
		}
		if in.rhsMatches(im, *rhs) {
			return m
		}
		if found == nil {
			found = m
		}
	}
	if found != nil {
		return found
	}
	for _, im := range in.g.blanketImpls {
		if im.Trait == nil || im.Trait.Name != trait {
			continue
		}
		if f, ok := im.Fns[name]; ok && in.blanketApplies(im, defTy(def)) {
			return &methodRef{fn: f, impl: im}
		}
	}
	return nil
}

// rhsMatches checks the trait's generic argument (Add<Rhs>) against rhs.
func (in *Interp) rhsMatches(im *Impl, rhs Value) bool {
	segs := im.TraitPath.Segments
	args := segs[len(segs)-1].Args
	if args == nil || len(args.Args) == 0 || args.Args[0].Type == nil {
		// Rhs defaults to Self.
		st := deref(rhs)
		return typeDefOf(st) == im.SelfDef
	}
	env := map[string]*Ty{}
	for _, p := range im.Params {
		env[p] = &Ty{K: TyParam, Name: p}
	}
	want := in.resolveTyIn(args.Args[0].Type, im.Mod, env, nil)
	if !want.known() {
		return true
	}
	// `Extend<A>`: the operand is an IntoIterator of A (proc-macro2's
	// TokenStream has both Extend<TokenTree> and Extend<TokenStream>); judge
	// by an element when the collection shows one.
	if im.Trait != nil && im.Trait.Name == "Extend" {
		c := deref(rhs)
		switch c.T {
		case VVec, VArray, VSlice:
			if l := c.List(); len(l.E) > 0 {
				rhs = l.E[0]
				break
			}
			return true
		default:
			return true
		}
	}
	if want.Def == refDef {
		if rhs.T != VRef {
			// `&str` / `&[T]` values are the str / slice value itself.
			inner := want.arg(0)
			return inner.known() && ((inner.Def == strDef && rhs.T == VStr) || (inner.Def == sliceDef && rhs.T == VSlice))
		}
		inner := want.arg(0)
		return !inner.known() || typeDefOf(deref(rhs)) == inner.Def
	}
	if rhs.T == VRef {
		return false
	}
	return typeDefOf(rhs) == want.Def || (rhs.T == VInt && rhs.K == uint8(IUnk) && want.Def.IntK != IUnk) || (rhs.T == VFloat && rhs.K == FUnk && want.Def.FloatK != 0)
}

// userDeref applies a user Deref impl to the place p, returning the target
// place. In a mutable place context (`&mut *x`, assignment targets, `ref
// mut` patterns) DerefMut::deref_mut is used, as rustc does.
func (in *Interp) userDeref(p *Value, pos syntax.Pos) *Value {
	var def *TypeDef
	switch p.T {
	case VStruct:
		def = p.Struct().Def
	case VEnum:
		def = p.Enum().Def
	default:
		return nil
	}
	var r Value
	if m := in.userTraitMethod(def, "DerefMut", "deref_mut"); m != nil && in.mutPlace {
		r = in.invokeMethod(m, refV(p, true), nil, nil, pos)
	} else if m := in.userTraitMethod(def, "Deref", "deref"); m != nil {
		r = in.invokeMethod(m, refV(p, false), nil, nil, pos)
	} else {
		return nil
	}
	if r.T == VRef {
		return r.Ref()
	}
	out := new(Value)
	*out = r
	return out
}

// evalPlaceMut evaluates a place that will be borrowed or written mutably.
func (in *Interp) evalPlaceMut(e syntax.Expr, fr *Frame) *Value {
	saved := in.mutPlace
	in.mutPlace = true
	p := in.evalPlace(e, fr)
	in.mutPlace = saved
	return p
}

// patHasRefMut reports whether a pattern binds by `ref mut`.
func patHasRefMut(p syntax.Pat) bool {
	switch p := p.(type) {
	case *syntax.IdentPat:
		return p.ByRef && p.Mut || p.Sub != nil && patHasRefMut(p.Sub)
	case *syntax.TuplePat:
		return anyRefMut(p.Elems)
	case *syntax.SlicePat:
		return anyRefMut(p.Elems)
	case *syntax.TupleStructPat:
		return anyRefMut(p.Elems)
	case *syntax.StructPat:
		for _, f := range p.Fields {
			if patHasRefMut(f.Pat) {
				return true
			}
		}
	case *syntax.OrPat:
		return anyRefMut(p.Alts)
	case *syntax.ParenPat:
		return patHasRefMut(p.Elem)
	case *syntax.BoxPat:
		return patHasRefMut(p.Elem)
	}
	return false
}

func anyRefMut(ps []syntax.Pat) bool {
	for _, p := range ps {
		if p != nil && patHasRefMut(p) {
			return true
		}
	}
	return false
}

// LazyDefault is a `Default::default()` whose type was not known where it
// was called; it becomes the type's default at its first typed use.
type LazyDefault struct{}

func (*LazyDefault) TypeName() string { return "_" }

// A deferred default that never met a typed use cannot be printed: rustc
// would have rejected the program for lack of type information.
func (*LazyDefault) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	fail(pos, "type annotations needed: cannot infer type for Default::default()")
}

func (*LazyDefault) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	fail(pos, "type annotations needed: cannot infer type for Default::default()")
}

// settleLazy materializes a deferred default v to the type of other.
func (in *Interp) settleLazy(v, other Value) Value {
	if v.T != VNative {
		return v
	}
	if lr, ok := v.R.(*LazyRepeat); ok {
		if o := unwrapRefs(other); o.T == VArray {
			return arrayV(in.repeatValue(lr.elem, len(o.List().E), lr.pos))
		}
		return v
	}
	if _, ok := v.R.(*LazyDefault); !ok {
		return v
	}
	switch {
	case other.T == VInt && other.K == uint8(IUnk):
		return Value{T: VInt, K: uint8(IUnk)}
	case other.T == VFloat && other.K == FUnk:
		return floatV(FUnk, 0)
	}
	if t := in.valueTy(other); t.known() {
		return in.defaultFor(t, syntax.Pos{})
	}
	return v
}

// LazyRepeat is an array repeat `[elem; _]` whose length was not known
// where it was evaluated; it becomes an array at its first use with a
// known length (a typed binding, a return, a comparison).
type LazyRepeat struct {
	elem Value
	pos  syntax.Pos
}

func (*LazyRepeat) TypeName() string { return "[_; _]" }

func (*LazyRepeat) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	fail(pos, "type annotations needed: cannot infer the length of an array repeat")
}

func (*LazyRepeat) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	fail(pos, "type annotations needed: cannot infer the length of an array repeat")
}

// refStepMethod resolves a method at an autoderef step whose receiver is a
// k-deep reference to def (U = &^k T), for types with impls on references,
// returning the method and the place to pass as its receiver.
func (in *Interp) refStepMethod(def *TypeDef, name string, k int, p *Value) (*methodRef, *Value) {
	if !def.hasRefImpls {
		return nil, nil
	}
	// The referent's type, for impl bounds: clap's value_parser! autoref
	// specialization (`impl<P: ValueParserFactory> _impls_ValueParserFactory
	// for &&&&&&_infer_ValueParser_for<P>`) must skip impls whose bounds fail.
	base := p
	for i := 0; i < k && base.T == VRef && base.Ref() != nil; i++ {
		base = base.Ref()
	}
	baseTy := in.valueTy(*base)
	find := func(match func(d int, sp *syntax.SelfParam) bool) *methodRef {
		for _, im := range def.Impls {
			f, ok := im.Fns[name]
			if !ok && im.Trait != nil {
				f = in.traitDefaultFn(im.Trait, name)
			}
			if f == nil || !f.HasSelf() {
				continue
			}
			d := refDepth(im.SelfAST)
			if !match(d, f.Item.Sig.SelfParam) {
				continue
			}
			if baseTy.known() {
				t := baseTy
				for i := 0; i < d; i++ {
					t = defTy(refDef, t)
				}
				if !in.implBoundsHold(im, t) {
					continue
				}
			}
			return &methodRef{fn: f, impl: im}
		}
		return nil
	}
	byValue := func(sp *syntax.SelfParam) bool { return !sp.Ref && sp.Type == nil }
	byRef := func(sp *syntax.SelfParam) bool { return sp.Ref && !sp.Mut }
	// Receiver type U = &^k T by value: `self` of an impl for U, or `&self`
	// of an impl for &^(k-1) T (whose self is then the referent).
	if m := find(func(d int, sp *syntax.SelfParam) bool { return d == k && byValue(sp) }); m != nil {
		return m, p
	}
	if m := find(func(d int, sp *syntax.SelfParam) bool { return d == k-1 && byRef(sp) }); m != nil {
		return m, p.Ref()
	}
	// Autoref, receiver type &U: `&self` of an impl for U, or `self` of an
	// impl for &U.
	if m := find(func(d int, sp *syntax.SelfParam) bool { return d == k && byRef(sp) }); m != nil {
		return m, p
	}
	if m := find(func(d int, sp *syntax.SelfParam) bool { return d == k+1 && byValue(sp) }); m != nil {
		cell := new(Value)
		*cell = refV(p, false)
		return m, cell
	}
	return nil, nil
}

func refDepth(t syntax.Type) int {
	n := 0
	for {
		rt, ok := t.(*syntax.RefType)
		if !ok {
			return n
		}
		t = rt.Elem
		n++
	}
}

// methodVisible reports whether a method found during autoderef is
// visible from the calling module: a private inherent method is skipped
// outside its module so autoderef continues (rustc's privacy-aware probe).
func (in *Interp) methodVisible(m *methodRef) bool {
	if in.callerMod == nil || m.fn == nil || m.impl == nil || m.impl.Trait != nil || m.fn.Item.Vis.Pub {
		return true
	}
	return in.callerMod.within(m.fn.Mod)
}

// VaList is core::ffi::VaList over a C-variadic call's extra arguments.
type VaList struct {
	args []Value
	next int
}

func (*VaList) TypeName() string { return "VaList" }

// cPromote applies C default argument promotion to an untyped literal.
func cPromote(v Value) Value {
	switch {
	case v.T == VInt && v.K == uint8(IUnk):
		return castInt(v, I32)
	case v.T == VFloat && v.K == FUnk:
		return floatV(F64, v.Float())
	}
	return v
}

func init() {
	nextArg := func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		va := recv.R.(*VaList)
		if va.next >= len(va.args) {
			in.panicf(c.pos, "VaList::next_arg: no more arguments")
		}
		v := va.args[va.next]
		va.next++
		want := c.want
		if c.turbo != nil && len(c.turbo.Args) > 0 && c.turbo.Args[0].Type != nil {
			want = in.resolveTy(c.turbo.Args[0].Type, c.fr)
		}
		return in.coerce(v, want)
	}
	methods("VaList", map[string]NativeMethod{
		"next_arg": nextArg,
		"arg":      nextArg,
		"clone": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			va := *recv.R.(*VaList)
			return nativeV(&va)
		},
	})
}

// DynObj is a trait object `dyn tr` whose trait has trait impls of its own
// (`impl SafeTrait for dyn LocalTrait`); other trait objects are their
// concrete value.
type DynObj struct {
	tr *TraitDef
	p  *Value
}

func (*DynObj) TypeName() string     { return "dyn" }
func (o *DynObj) derefPlace() *Value { return o.p }
func (o *DynObj) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	in.display(sb, *o.p, st, pos)
}
func (o *DynObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	in.debug(sb, *o.p, st, pos)
}

func isDynObj(v Value) bool {
	_, ok := v.R.(*DynObj)
	return ok
}

// hasDynTraitImpls reports whether tr has a trait impl for `dyn tr`.
func hasDynTraitImpls(tr *TraitDef) bool {
	for _, im := range tr.dynImpls {
		if im.Trait != nil {
			return true
		}
	}
	return false
}

func (in *Interp) dynImplMethod(tr *TraitDef, name string) *methodRef {
	for _, im := range tr.dynImpls {
		if f, ok := im.Fns[name]; ok && f.HasSelf() {
			return &methodRef{fn: f, impl: im}
		}
		if im.Trait != nil {
			if f := in.traitDefaultFn(im.Trait, name); f != nil && f.HasSelf() {
				return &methodRef{fn: f, impl: im}
			}
		}
	}
	return nil
}

func fmtTraitSpec(name string) (string, bool) {
	switch name {
	case "Display":
		return "", true
	case "Debug":
		return "?", true
	case "LowerHex":
		return "x", true
	case "UpperHex":
		return "X", true
	case "Octal":
		return "o", true
	case "Binary":
		return "b", true
	case "LowerExp":
		return "e", true
	case "UpperExp":
		return "E", true
	case "Pointer":
		return "p", true
	}
	return "", false
}

// bindImplParamDefaults binds each impl type parameter that is still unbound
// in fr and names a defaulted parameter of the impl's self type (`impl<K, V, S>
// Map<K, V, S>` with `struct Map<K, V, S = Vec<(K, V)>>`) to that default,
// resolved with the self type's other parameters as the impl bound them.
func (in *Interp) bindImplParamDefaults(im *Impl, fr *Frame) {
	pt, ok := im.SelfAST.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	si, ok := im.SelfDef.Item.(*syntax.StructItem)
	if !ok || ga == nil {
		return
	}
	// Self-type parameter name -> impl parameter name at its position.
	byPos := map[string]string{}
	var order []syntax.GenericParam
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
		if apt, isPT := ga.Args[ai].Type.(*syntax.PathType); isPT && apt.Path != nil && apt.Path.QSelf == nil && len(apt.Path.Segments) == 1 {
			byPos[gp.Name] = apt.Path.Segments[0].Name
		}
		order = append(order, gp)
		ai++
	}
	for _, gp := range order {
		p, named := byPos[gp.Name]
		if !named || gp.Kind != syntax.TypeParam || gp.Default == nil {
			continue
		}
		if t, has := fr.tyEnv[p]; !has || t.known() {
			continue
		}
		env := map[string]*Ty{}
		for sp, ip := range byPos {
			if t := fr.tyEnv[ip]; t != nil {
				env[sp] = t
			}
		}
		if d := in.resolveTyIn(gp.Default, im.SelfDef.Mod, env, nil); d.known() {
			fr.tyEnv[p] = d
		}
	}
}

// primTraitMethodNames are std trait methods the interpreter implements
// natively on primitives: `u8::clone(&x)` is not an inherent call.
var primTraitMethodNames = map[string]bool{
	"clone": true, "to_string": true, "into": true, "try_into": true, "from": true, "try_from": true,
	"eq": true, "ne": true, "cmp": true, "partial_cmp": true, "lt": true, "le": true, "gt": true, "ge": true,
	"hash": true, "fmt": true, "default": true, "to_owned": true, "borrow": true, "as_ref": true,
	"add": true, "sub": true, "mul": true, "div": true, "rem": true, "neg": true, "not": true,
}

// paramFnBoundOutput is the Output of the Fn-family bound on the declared
// type of fr's parameter name (`f: F` with `F: Fn() -> T`), resolved in fr.
func (in *Interp) paramFnBoundOutput(fr *Frame, name string) *Ty {
	if fr == nil || fr.fn == nil || fr.fn.Item == nil {
		return nil
	}
	sig := &fr.fn.Item.Sig
	gname := ""
	for _, p := range sig.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok && ip.Name == name {
			if pt, ok := p.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
				gname = pt.Path.Segments[0].Name
			}
		}
	}
	if gname == "" {
		return nil
	}
	var bounds []syntax.Bound
	for _, gp := range sig.Generics.Params {
		if gp.Name == gname {
			bounds = append(bounds, gp.Bounds...)
		}
	}
	for _, wp := range sig.Generics.Where {
		if pt, ok := wp.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == gname {
			bounds = append(bounds, wp.Bounds...)
		}
	}
	for _, b := range bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if (last.Name == "Fn" || last.Name == "FnMut" || last.Name == "FnOnce") && last.Args != nil && last.Args.Paren && last.Args.Output != nil {
			return in.resolveTyFr(last.Args.Output, fr.mod, fr)
		}
	}
	return nil
}

// autorefRefImpl reports whether m is the `&self` method of an impl for a
// reference type (`impl<T: Tr> Tr for &T`): called on a receiver &X it
// matches only after an autoref.
func autorefRefImpl(m *methodRef) bool {
	if m == nil || m.fn == nil || m.impl == nil || m.fn.Item == nil {
		return false
	}
	if _, isRef := m.impl.SelfAST.(*syntax.RefType); !isRef {
		return false
	}
	sp := m.fn.Item.Sig.SelfParam
	return sp != nil && sp.Ref && sp.Type == nil
}

var pinMethodNames = map[string]bool{"as_mut": true, "as_ref": true, "get_mut": true, "get_ref": true, "get_unchecked_mut": true, "into_ref": true, "set": true}

// isPinTy reports whether t is std's Pin<P> (or a reference to one).
func (in *Interp) isPinTy(t *Ty) bool {
	for i := 0; i < 4 && t.known() && t.Def == refDef && len(t.Args) == 1; i++ {
		t = t.Args[0]
	}
	return t.known() && t.Def.Name == "Pin" && t.Def.Mod != nil && t.Def.Mod.Crate == in.g.std
}

// isPinExpr reports whether e is a Pin: typed so by the checker, or a Pin
// projection (`p.as_mut()`, `p.as_ref()`) of one.
func (in *Interp) isPinExpr(e syntax.Expr) bool {
	for i := 0; i < 8; i++ {
		if in.isPinTy(in.g.exprTypes[e]) {
			return true
		}
		mc, ok := e.(*syntax.MethodCallExpr)
		if !ok || len(mc.Args) != 0 || (mc.Method != "as_mut" && mc.Method != "as_ref" && mc.Method != "into_ref") {
			return false
		}
		e = mc.Recv
	}
	return false
}
