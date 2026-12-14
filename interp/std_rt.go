package interp

import (
	"fmt"
	"hash/fnv"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// evalBuiltin evaluates the expansion of a builtin macro.
func (in *Interp) evalBuiltin(e *syntax.BuiltinExpr, fr *Frame, want *Ty) Value {
	switch e.Name {
	case "print", "eprint":
		s, temps, ok := in.renderFormatKeep(e.Fmt, fr)
		if !ok {
			return unitV
		}
		if e.Name == "print" {
			in.writeOut(s)
		} else {
			in.writeErr(s)
		}
		// `println!("{:?}", make())`: the argument temporaries drop at the end
		// of the statement, after the line is written.
		in.dropFmtTemps(temps)
		return unitV
	case "format":
		s, ok := in.renderFormat(e.Fmt, fr)
		if !ok {
			return unitV
		}
		return stringV(s)
	case "panic":
		msg := e.Text
		var payload Value
		if e.Fmt != nil {
			s, ok := in.renderFormat(e.Fmt, fr)
			if !ok {
				return unitV
			}
			msg = s
			for _, pc := range e.Fmt.Pieces {
				if pc.IsArg {
					payload = stringV(s) // panic!("x {}", y) carries a String
					break
				}
			}
		} else if len(e.Args) > 0 {
			payload = in.eval(e.Args[0], fr, nil)
			if in.ctl != ctlNone {
				return unitV
			}
			if isStrLike(deref(payload)) {
				msg = deref(payload).Str()
			} else {
				msg = "Box<dyn Any>"
			}
		}
		panic(&RustPanic{Msg: msg, Pos: in.callerPos(e.Pos), Payload: payload, Explicit: true})
	case "assert":
		c := in.eval(e.Args[0], fr, boolTy)
		if in.ctl != ctlNone {
			return unitV
		}
		if c.N == 0 {
			msg := e.Text
			if e.Fmt != nil {
				s, ok := in.renderFormat(e.Fmt, fr)
				if !ok {
					return unitV
				}
				msg = s
			}
			panic(&RustPanic{Msg: msg, Pos: in.callerPos(e.Pos)})
		}
		return unitV
	case "assert_cmp":
		l := in.eval(e.Args[0], fr, nil)
		if in.ctl != ctlNone {
			return unitV
		}
		r := in.eval(e.Args[1], fr, in.typeHintOf(deref(l)))
		if in.ctl != ctlNone {
			return unitV
		}
		l, r = unifyNum(l, r)
		eq := in.valEq(l, r, e.Pos)
		if eq == (e.Text == "==") {
			return unitV
		}
		head := fmt.Sprintf("assertion `left %s right` failed", e.Text)
		if e.Fmt != nil {
			s, ok := in.renderFormat(e.Fmt, fr)
			if !ok {
				return unitV
			}
			head += ": " + s
		}
		panic(&RustPanic{Msg: fmt.Sprintf("%s\n  left: %s\n right: %s", head, in.debugString(l), in.debugString(r)), Pos: in.callerPos(e.Pos)})
	case "vec":
		var et *Ty
		if want.known() && want.Def == vecDef {
			et = want.arg(0)
		}
		var at *Ty
		if et != nil {
			at = defTy(arrayDef, et)
		}
		switch a := e.Args[0].(type) {
		case *syntax.ArrayRepeatExpr:
			elem := in.eval(a.Elem, fr, et)
			if in.ctl != ctlNone {
				return unitV
			}
			if et != nil {
				elem = in.coerce(elem, et)
			}
			n := in.eval(a.Len, fr, usizeTy)
			if in.ctl != ctlNone {
				return unitV
			}
			if n.Int() == 0 {
				// `vec![x; 0]` drops x (Vec::from_elem writes no slot).
				in.dropValue(elem)
			}
			return vecV(in.repeatValue(elem, n.Int(), a.Pos))
		default:
			v := in.eval(a, fr, at)
			if in.ctl != ctlNone {
				return unitV
			}
			return Value{T: VVec, R: v.R}
		}
	case "dbg":
		texts := strings.Split(e.Text, "\x00")
		var vals []Value
		for i, a := range e.Args {
			v := in.eval(a, fr, want)
			if in.ctl != ctlNone {
				return unitV
			}
			var sb strings.Builder
			st := plainFmt
			st.alt = true
			in.debug(&sb, v, &st, e.Pos)
			in.writeErr(fmt.Sprintf("[%s:%d:%d] %s = %s\n", in.g.file, e.Pos.Line, e.Pos.Col, texts[i], sb.String()))
			vals = append(vals, v)
		}
		if len(vals) == 0 {
			in.writeErr(fmt.Sprintf("[%s:%d:%d]\n", in.g.file, e.Pos.Line, e.Pos.Col))
			return unitV
		}
		if len(vals) == 1 {
			return vals[0]
		}
		return tupleV(vals...)
	case "some":
		return someV(in.eval(e.Args[0], fr, nil))
	case "none":
		return noneV()
	case "local_key":
		return nativeV(&LocalKey{init: e.Args[0], mod: fr.mod})
	}
	fail(e.Pos, "unknown builtin %s", e.Name)
	return unitV
}

// localKeyCall calls method name of a thread_local!'s Cell / RefCell.
func (in *Interp) localKeyCall(recv *Value, name string, args []Value, c *callCtx) Value {
	cell := recv.R.(*LocalKey).get(in)
	if name == "set" && in.tryLookupMethod(*cell, "set") == nil {
		name = "replace"
	}
	m, p := in.lookupMethodPlace(cell, name, c.pos)
	return in.invokeMethod(m, refV(p, false), args, c.want, c.pos)
}

// localKeyWithBorrow calls f with a reference into a thread_local!
// RefCell's contents, borrowed (and released) as RefCell::borrow{,_mut}.
func (in *Interp) localKeyWithBorrow(recv *Value, borrow string, f Value, c *callCtx) Value {
	g := in.localKeyCall(recv, borrow, nil, &callCtx{pos: c.pos})
	r := in.callValue(f, []Value{refV(in.derefPlace(g, c.pos), borrow == "borrow_mut")}, c.want, c.pos)
	in.dropValue(g)
	return r
}

// LocalKey is a thread_local! static.
type LocalKey struct {
	init  syntax.Expr
	mod   *Module
	cells map[*Interp]*Value // one lazily initialised value per Rust thread
}

func (*LocalKey) TypeName() string { return "LocalKey" }

func (k *LocalKey) get(in *Interp) *Value {
	if c := k.cells[in]; c != nil {
		return c
	}
	v := in.evalConstExpr(k.init, k.mod, nil)
	if k.cells == nil {
		k.cells = map[*Interp]*Value{}
	}
	k.cells[in] = &v
	return &v
}

func init() {
	methods("LocalKey", map[string]NativeMethod{
		"with": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			k := recv.R.(*LocalKey)
			return in.callValue(args[0], []Value{refV(k.get(in), false)}, c.want, c.pos)
		},
		// Keys are never destroyed while a Rust thread can still run code.
		"try_with": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			k := recv.R.(*LocalKey)
			var w *Ty
			if c.want.known() && c.want.Def == resultDef {
				w = c.want.arg(0)
			}
			return okV(in.callValue(args[0], []Value{refV(k.get(in), false)}, w, c.pos))
		},
		"with_borrow": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.localKeyWithBorrow(recv, "borrow", args[0], c)
		},
		"with_borrow_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.localKeyWithBorrow(recv, "borrow_mut", args[0], c)
		},
		// LocalKey<Cell<T>> / LocalKey<RefCell<T>>: the inner cell's own
		// methods (RefCell has no `set`: it replaces the contents).
		"set": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			in.localKeyCall(recv, "set", args, c)
			return unitV
		},
		"get": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.localKeyCall(recv, "get", args, c)
		},
		"take": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.localKeyCall(recv, "take", args, c)
		},
		"replace": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.localKeyCall(recv, "replace", args, c)
		},
	})

	freeFns["std::mem::swap"] = func(in *Interp, args []Value, want *Ty) Value {
		a, b := args[0].Ref(), args[1].Ref()
		// `mem::swap(self, &mut guard)`: the second `&mut` deref-coerces to the
		// first's type through the guard's DerefMut.
		if da, db := typeDefOf(*a), typeDefOf(*b); da != nil && db != nil && da != db {
			saved := in.mutPlace
			in.mutPlace = true
			for i := 0; i < 8 && b != nil && typeDefOf(*b) != da; i++ {
				b = in.userDeref(b, syntax.Pos{})
			}
			in.mutPlace = saved
			if b == nil {
				b = args[1].Ref()
			}
		}
		*a, *b = *b, *a
		return unitV
	}
	freeFns["std::mem::replace"] = func(in *Interp, args []Value, want *Ty) Value {
		p := args[0].Ref()
		old := *p
		*p = coerceLike(args[1], old)
		return old
	}
	freeFns["std::mem::take"] = func(in *Interp, args []Value, want *Ty) Value {
		p := args[0].Ref()
		old := *p
		*p = in.defaultFor(in.valueTy(old), syntax.Pos{})
		return old
	}
	freeFns["std::mem::drop"] = func(in *Interp, args []Value, want *Ty) Value {
		if len(args) > 0 {
			in.dropMoved(args[0])
		}
		return unitV
	}
	freeFns["std::mem::forget"] = func(in *Interp, args []Value, want *Ty) Value {
		if len(args) > 0 {
			in.forget(args[0])
		}
		return unitV
	}
	freeFns["std::mem::discriminant"] = func(in *Interp, args []Value, want *Ty) Value {
		v := deref(args[0])
		if v.T == VEnum {
			return nativeV(&Discriminant{def: v.Enum().Def, idx: v.Enum().V})
		}
		return nativeV(&Discriminant{})
	}
	freeFns["std::convert::identity"] = func(in *Interp, args []Value, want *Ty) Value { return args[0] }
	freeFns["std::process::exit"] = func(in *Interp, args []Value, want *Ty) Value {
		in.g.Stdout.Flush()
		panic(&ExitError{Code: int(int32(args[0].Int64()))})
	}
	freeFns["std::process::abort"] = func(in *Interp, args []Value, want *Ty) Value {
		in.g.Stdout.Flush()
		panic(&ExitError{Code: 134})
	}
	freeFns["std::process::id"] = func(in *Interp, args []Value, want *Ty) Value { return uintV(U32, 4242) }
	freeFns["std::cmp::max"] = func(in *Interp, args []Value, want *Ty) Value {
		a, b := unifyNum(args[0], args[1])
		if in.totalCmp(b, a, syntax.Pos{}) >= 0 {
			return b
		}
		return a
	}
	freeFns["std::cmp::min"] = func(in *Interp, args []Value, want *Ty) Value {
		a, b := unifyNum(args[0], args[1])
		if in.totalCmp(b, a, syntax.Pos{}) < 0 {
			return b
		}
		return a
	}
	freeFns["std::cmp::max_by_key"] = func(in *Interp, args []Value, want *Ty) Value {
		ka := in.callValue(args[2], []Value{refTo(args[0])}, nil, syntax.Pos{})
		kb := in.callValue(args[2], []Value{refTo(args[1])}, nil, syntax.Pos{})
		if in.totalCmp(kb, ka, syntax.Pos{}) >= 0 {
			return args[1]
		}
		return args[0]
	}
	freeFns["std::cmp::min_by_key"] = func(in *Interp, args []Value, want *Ty) Value {
		ka := in.callValue(args[2], []Value{refTo(args[0])}, nil, syntax.Pos{})
		kb := in.callValue(args[2], []Value{refTo(args[1])}, nil, syntax.Pos{})
		if in.totalCmp(kb, ka, syntax.Pos{}) < 0 {
			return args[1]
		}
		return args[0]
	}
	freeFns["std::hint::black_box"] = func(in *Interp, args []Value, want *Ty) Value { return args[0] }
	freeFns["std::hint::unreachable_unchecked"] = func(in *Interp, args []Value, want *Ty) Value {
		in.constUB(syntax.Pos{}, "entering unreachable code")
		return unitV
	}
	freeFns["std::hint::assert_unchecked"] = func(in *Interp, args []Value, want *Ty) Value {
		if !args[0].Bool() {
			in.constUB(syntax.Pos{}, "`assume` called with `false`")
		}
		return unitV
	}
	freeFns["std::ptr::eq"] = func(in *Interp, args []Value, want *Ty) Value {
		return boolV(samePtr(args[0], args[1]))
	}
	nullFn := func(in *Interp, args []Value, want *Ty) Value {
		t := in.turboArg(0, nil, "null")
		if !t.known() && want.known() && want.Def == ptrDef {
			t = want.arg(0)
		}
		return nullPtrTy(t)
	}
	freeFns["std::ptr::null"] = nullFn
	freeFns["std::ptr::null_mut"] = nullFn

	methods("Discriminant", map[string]NativeMethod{})
}

func init() {
	assocFns("Box", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			if want.known() && want.Def == boxDef && needsCoerce(args[0]) {
				return boxV(in.coerce(args[0], want.arg(0)))
			}
			return boxV(args[0])
		},
	})
}

// Discriminant is std::mem::Discriminant.
type Discriminant struct {
	def *TypeDef
	idx int
}

func (*Discriminant) TypeName() string { return "Discriminant" }

func samePtr(a, b Value) bool {
	if a.T == VPtr || b.T == VPtr {
		return a.T != VUnit && b.T != VUnit && ptrKey(a) == ptrKey(b)
	}
	for a.T == VRef && b.T == VRef {
		if a.R.(*Value) == b.R.(*Value) {
			return true
		}
		pa, pb := *a.Ref(), *b.Ref()
		if pa.T != VRef || pb.T != VRef {
			// Compare heap identities of the pointees.
			return pa.R != nil && pa.R == pb.R && pa.T != VInt
		}
		a, b = pa, pb
	}
	if a.T == VNative || a.T == VBox {
		return a.R == b.R
	}
	return false
}

// ---------------------------------------------------------------------------
// Ranges

var rangeDefs = map[string]*TypeDef{}

func (in *Interp) initRanges() {
	for _, n := range []string{"Range", "RangeInclusive", "RangeFrom", "RangeTo", "RangeToInclusive", "RangeFull"} {
		rangeDefs[n] = in.stdType("ops", n)
	}
	// Range, RangeInclusive and RangeFrom are iterators that advance in place.
	for kind, n := range []string{"Range", "RangeInclusive", "RangeFrom"} {
		d := rangeDefs[n]
		t := map[string]NativeMethod{}
		for name, m := range iteratorMethods {
			t[name] = rangeIterMethod(m, kind)
		}
		for name, m := range rangeMethods {
			t[name] = m
		}
		// `impl<I: Iterator> IntoIterator for I`: a range is its own IntoIter.
		t["into_iter"] = func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return *recv }
		nativeMethods[d] = t
	}
	for _, n := range []string{"RangeTo", "RangeToInclusive", "RangeFull"} {
		nativeMethods[rangeDefs[n]] = rangeMethods
	}
}

func rangeIterMethod(m NativeMethod, kind int) NativeMethod {
	return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		it := iterV(&rangeIter{r: recv.Struct(), kind: kind})
		return m(in, &it, args, c)
	}
}

var rangeMethods = map[string]NativeMethod{
	"contains": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		s := recv.Struct()
		x := unwrapRefs(args[0])
		lo, hi := true, true
		switch s.Def {
		case rangeDefs["Range"]:
			lo = in.cmpLE(s.F[0], x, c.pos)
			hi = !in.cmpLE(s.F[1], x, c.pos)
		case rangeDefs["RangeInclusive"]:
			lo = in.cmpLE(s.F[0], x, c.pos)
			hi = in.cmpLE(x, s.F[1], c.pos)
		case rangeDefs["RangeFrom"]:
			lo = in.cmpLE(s.F[0], x, c.pos)
		case rangeDefs["RangeTo"]:
			hi = !in.cmpLE(s.F[0], x, c.pos)
		case rangeDefs["RangeToInclusive"]:
			hi = in.cmpLE(x, s.F[0], c.pos)
		}
		return boolV(lo && hi)
	},
	"is_empty": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		s := recv.Struct()
		switch s.Def {
		case rangeDefs["Range"]:
			return boolV(in.cmpLE(s.F[1], s.F[0], c.pos))
		case rangeDefs["RangeInclusive"]:
			return boolV(s.F[2].N != 0 || !in.cmpLE(s.F[0], s.F[1], c.pos))
		}
		return boolV(false)
	},
	"start": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		return refV(&recv.Struct().F[0], false)
	},
	"end": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		return refV(&recv.Struct().F[1], false)
	},
	"into_inner": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		f := recv.Struct().F
		return tupleV(f[0], f[1])
	},
}

func (in *Interp) cmpLE(a, b Value, pos syntax.Pos) bool {
	c, ok := in.valCmp(a, b, pos)
	return ok && c <= 0
}

func makeRange(lo, hi Value, hasLo, hasHi, incl bool) Value {
	switch {
	case hasLo && hasHi && incl:
		return Value{T: VStruct, R: &Struct{Def: rangeDefs["RangeInclusive"], F: []Value{lo, hi, boolV(false)}}}
	case hasLo && hasHi:
		return Value{T: VStruct, R: &Struct{Def: rangeDefs["Range"], F: []Value{lo, hi}}}
	case hasLo:
		return Value{T: VStruct, R: &Struct{Def: rangeDefs["RangeFrom"], F: []Value{lo}}}
	case hasHi && incl:
		return Value{T: VStruct, R: &Struct{Def: rangeDefs["RangeToInclusive"], F: []Value{hi}}}
	case hasHi:
		return Value{T: VStruct, R: &Struct{Def: rangeDefs["RangeTo"], F: []Value{hi}}}
	}
	return Value{T: VStruct, R: &Struct{Def: rangeDefs["RangeFull"]}}
}

// rangeBounds extracts [lo, hi) bounds of a range value for slicing a
// sequence of length n.
func (in *Interp) rangeBounds(r Value, n int, pos syntax.Pos) (int, int) {
	r = deref(r)
	if r.T != VStruct {
		fail(pos, "expected a range, found `%s`", in.typeName(r))
	}
	s := r.Struct()
	lo, hi := 0, n
	switch s.Def {
	case rangeDefs["Range"]:
		lo, hi = s.F[0].Int(), s.F[1].Int()
	case rangeDefs["RangeInclusive"]:
		lo, hi = s.F[0].Int(), s.F[1].Int()+1
	case rangeDefs["RangeFrom"]:
		lo = s.F[0].Int()
	case rangeDefs["RangeTo"]:
		hi = s.F[0].Int()
	case rangeDefs["RangeToInclusive"]:
		hi = s.F[0].Int() + 1
	case rangeDefs["RangeFull"]:
	default:
		fail(pos, "expected a range, found `%s`", s.Def.Name)
	}
	return lo, hi
}

func isRangeValue(v Value) bool {
	if v.T != VStruct {
		return false
	}
	d := v.Struct().Def
	for _, r := range rangeDefs {
		if r == d {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Clone, Default, derived traits

// cloneValue implements Clone::clone (deep for owned data, user Clone impls
// honoured).
func (in *Interp) cloneValue(v Value, pos syntax.Pos) Value {
	switch v.T {
	case VUnit, VBool, VChar, VInt, VFloat, VStr, VPtr, VRef:
		return v
	case VFn:
		c := v.R.(*Callable)
		if c.Kind != CClosure || c.Closure.expr == nil || !c.Closure.expr.Move {
			return v
		}
		// A move closure owns its captures: the clone gets its own copies.
		cl := *c.Closure
		cl.captured = make([]binding, len(c.Closure.captured))
		for i, b := range c.Closure.captured {
			cell := new(Value)
			*cell = in.cloneValue(*b.cell, pos)
			cl.captured[i] = binding{name: b.name, mark: b.mark, cell: cell}
		}
		nc := *c
		nc.Closure = &cl
		return fnV(&nc)
	case VString:
		return stringBV(append([]byte(nil), v.StrBuf().B...))
	case VTuple, VArray, VVec, VSlice:
		src := v.List().E
		e := make([]Value, len(src))
		for i, x := range src {
			e[i] = in.cloneValue(x, pos)
		}
		t := v.T
		if t == VSlice {
			t = VVec
		}
		return Value{T: t, R: &List{E: e, Elem: v.List().Elem}}
	case VStruct:
		s := v.Struct()
		if m := in.userTraitMethod(s.Def, "Clone", "clone"); m != nil {
			return in.invokeMethod(m, refTo(v), nil, nil, pos)
		}
		if s.Def.Derives["Copy"] && len(s.Def.Generics) == 0 {
			// #[derive(Clone)] on a Copy type is a bitwise copy.
			return copyVal(v)
		}
		f := make([]Value, len(s.F))
		for i, x := range s.F {
			f[i] = in.cloneValue(x, pos)
		}
		return Value{T: VStruct, R: &Struct{Def: s.Def, F: f, Ty: s.Ty}}
	case VEnum:
		en := v.Enum()
		if m := in.userTraitMethod(en.Def, "Clone", "clone"); m != nil {
			return in.invokeMethod(m, refTo(v), nil, nil, pos)
		}
		if len(en.F) == 0 || en.Def.Derives["Copy"] && len(en.Def.Generics) == 0 {
			return copyVal(v)
		}
		f := make([]Value, len(en.F))
		for i, x := range en.F {
			f[i] = in.cloneValue(x, pos)
		}
		return Value{T: VEnum, R: &Enum{Def: en.Def, V: en.V, F: f, Ty: en.Ty}}
	case VBox:
		return boxV(in.cloneValue(v.R.(*Box).V, pos))
	case VNative:
		if c, ok := v.R.(interface {
			clone(*Interp, syntax.Pos) Value
		}); ok {
			return c.clone(in, pos)
		}
		return v
	}
	return v
}

// defaultFor implements Default::default for a type.
func (in *Interp) defaultFor(t *Ty, pos syntax.Pos) Value {
	if !t.known() {
		if t != nil && t.Name == "{integer}" {
			return Value{T: VInt, K: uint8(IUnk)}
		}
		if t != nil && t.Name == "{float}" {
			return floatV(FUnk, 0)
		}
		// The type is only known later (`let x = Default::default(); f(x)`).
		return nativeV(&LazyDefault{})
	}
	d := t.Def
	switch {
	case d.IntK != IUnk:
		return truncInt(d.IntK, 0)
	case d.FloatK != 0:
		return floatV(d.FloatK, 0)
	case d == boolDef:
		return boolV(false)
	case d == charDef:
		return charV(0)
	case d == strDef:
		return strV("")
	case d == refDef:
		// A user `impl Default for &'_ Styles` (clap) returns its own
		// reference (to a const), not one to a fresh default pointee.
		if p := t.arg(0); p.known() && p.Def != nil {
			for _, im := range p.Def.Impls {
				rt, isRef := im.SelfAST.(*syntax.RefType)
				if !isRef || rt.Mut != t.Mut || im.Trait == nil || im.Trait.Name != "Default" || im.Mod == nil || im.Mod.Crate == in.g.std {
					continue
				}
				if f := im.Fns["default"]; f != nil {
					return in.callUser(f, nil, in.implTyArgs(im, t, nil), t, t, pos)
				}
			}
		}
		inner := in.defaultFor(t.arg(0), pos)
		if inner.T == VStr {
			return inner
		}
		if inner.T == VSlice {
			if t.Mut {
				inner.K = 1
			} else {
				inner.K = 0
			}
			return inner
		}
		cell := new(Value)
		*cell = inner
		return refV(cell, t.Mut)
	case d == tupleDef:
		if len(t.Args) == 0 {
			return unitV
		}
		e := make([]Value, len(t.Args))
		for i, a := range t.Args {
			e[i] = in.defaultFor(a, pos)
		}
		return tupleV(e...)
	case d == arrayDef:
		if t.Len < 0 {
			return nativeV(&LazyDefault{}) // `[T; _]`: the length is not known yet
		}
		e := make([]Value, t.Len)
		for i := range e {
			e[i] = in.defaultFor(t.arg(0), pos)
		}
		return arrayV(e)
	case d == optionDef:
		return noneV()
	case d == stringDef:
		return stringV("")
	case d == vecDef:
		v := vecV(nil)
		if isConcrete(t.arg(0)) {
			v.List().Elem = t.arg(0)
		}
		return v
	case d == sliceDef:
		v := sliceV(nil, false)
		if isConcrete(t.arg(0)) {
			v.List().Elem = t.arg(0)
		}
		return v
	case d == strDef:
		return strV("")
	case d == boxDef:
		return boxV(in.defaultFor(t.arg(0), pos))
	}
	if f, im, _, _ := in.findAssoc(t, "default", nil); f != nil {
		return in.callUser(f, nil, in.implTyArgs(im, t, nil), t, t, pos)
	}
	if nf := nativeAssocFn(d, "default"); nf != nil {
		return nf(in, nil, t)
	}
	if nf := nativeAssocFn(d, "new"); nf != nil && d.Kind == TDNative {
		return nf(in, nil, t)
	}
	if d.Derives["Default"] || d.Kind == TDStruct {
		env := in.adtTyEnv(d, t, nil)
		switch d.Kind {
		case TDStruct:
			f := make([]Value, len(d.Fields))
			for i, fd := range d.Fields {
				ft := in.resolveTyIn(fd.Type, d.Mod, env, t)
				if fd.Default != nil {
					f[i] = in.evalConstExpr(fd.Default, d.Mod, ft)
					continue
				}
				f[i] = in.defaultFor(ft, pos)
			}
			s := &Struct{Def: d, F: f}
			// Const arguments (`Rotator::<3>::default()`) are not in the
			// fields: the value carries its full type.
			for _, a := range t.Args {
				if a != nil && a.Const != nil {
					s.Ty = t
					break
				}
			}
			return Value{T: VStruct, R: s}
		case TDEnum:
			for _, v := range d.Item.(*syntax.EnumItem).Variants {
				if hasAttr(v.Attrs, "default") {
					vd := d.Variants[d.VariantIdx[v.Name]]
					return Value{T: VEnum, R: vd.unit}
				}
			}
		}
	}
	fail(pos, "the trait `Default` is not implemented for `%s`", t)
	return unitV
}

// derivedMethod provides methods of derived traits on user types.
func (in *Interp) derivedMethod(def *TypeDef, name string) *methodRef {
	switch name {
	case "clone", "clone_from", "eq", "ne", "cmp", "partial_cmp", "lt", "le", "gt", "ge", "max", "min", "clamp", "hash", "fmt", "to_string":
		if m := universalTable[name]; m != nil {
			return &methodRef{native: m}
		}
	}
	return nil
}

// universalMethod finds methods available on any value (Clone, ToString,
// Into, comparison helpers, Borrow, ...).
func universalMethod(in *Interp, name string, v Value) *methodRef {
	if m := universalTable[name]; m != nil {
		return &methodRef{native: m}
	}
	if m := universalExtra[name]; m != nil {
		return &methodRef{native: m}
	}
	if m := interpOnlyUniversal[name]; m != nil {
		return &methodRef{native: m}
	}
	return nil
}

// interpOnlyUniversal holds methods the interpreter finds on any value
// because it erases the wrapper (Pin<P> is P) or dispatches Index by name;
// unlike universalTable, the checker does not take them as existing on
// every type, so E0599 for `x.set(..)` / `t.get_ref()` stays reported.
var interpOnlyUniversal = map[string]NativeMethod{}

func init() {
	interpOnlyUniversal = map[string]NativeMethod{
		// `Pin<P>` is P in the interpreter: its projections are the pointer
		// (a reference receiver) or a borrow of the place.
		"get_unchecked_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return pinProject(recv, true)
		},
		"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return pinProject(recv, true)
		},
		"get_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return pinProject(recv, false)
		},
		"into_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return pinProject(recv, false)
		},
		// `arr.index(i)` / `v.index_mut(1..3)`: Index called by name on a std
		// collection (user Index impls are found first).
		"index": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return indexByName(in, recv, args, c, false)
		},
		"index_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return indexByName(in, recv, args, c, true)
		},
		// `pin.set(v)`: the pointee is replaced and the old value dropped.
		"set": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			tgt := recv
			if tgt.T == VRef {
				tgt = tgt.Ref()
			}
			if tgt.T == VBox {
				tgt = &tgt.R.(*Box).V
			}
			old := *tgt
			*tgt = args[0]
			in.dropValue(old)
			return unitV
		},
	}
}

var universalTable = map[string]NativeMethod{}

func init() {
	universalTable = map[string]NativeMethod{
		"clone": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.cloneValue(*recv, c.pos)
		},
		"clone_from": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			*recv = in.cloneValue(deref(args[0]), c.pos)
			return unitV
		},
		"to_owned": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.cloneValue(*recv, c.pos)
		},
		"to_string": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			var sb strings.Builder
			st := plainFmt
			in.display(&sb, *recv, &st, c.pos)
			return stringV(sb.String())
		},
		"into": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.convertFrom(copyVal(*recv), c.want, c.pos)
		},
		"try_into": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.tryConvert(copyVal(*recv), c.want, c.pos)
		},
		"eq": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(in.valEq(*recv, args[0], c.pos))
		},
		"ne": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(!in.valEq(*recv, args[0], c.pos))
		},
		"cmp": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return orderingV(in.totalCmp(*recv, args[0], c.pos))
		},
		"partial_cmp": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r, ok := in.valCmp(*recv, args[0], c.pos)
			if !ok {
				return noneV()
			}
			return someV(orderingV(r))
		},
		"lt": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(in.compareOp("<", *recv, args[0], c.pos))
		},
		"le": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(in.compareOp("<=", *recv, args[0], c.pos))
		},
		"gt": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(in.compareOp(">", *recv, args[0], c.pos))
		},
		"ge": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(in.compareOp(">=", *recv, args[0], c.pos))
		},
		"max": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a, b := unifyNum(copyVal(*recv), args[0])
			if in.totalCmp(b, a, c.pos) >= 0 {
				return b
			}
			return a
		},
		"min": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a, b := unifyNum(copyVal(*recv), args[0])
			if in.totalCmp(b, a, c.pos) < 0 {
				return b
			}
			return a
		},
		"clamp": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			v := copyVal(*recv)
			if in.totalCmp(v, args[0], c.pos) < 0 {
				return args[0]
			}
			if in.totalCmp(v, args[1], c.pos) > 0 {
				return args[1]
			}
			return v
		},
		"borrow": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(recv, false)
		},
		"borrow_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(recv, true)
		},
		"as_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			// `s.as_ref()` wanted as `&[u8]` (`Q: AsRef<[u8]>` with Q = String
			// or str): the bytes impl, not the receiver itself.
			if v := unwrapRefs(*recv); (v.T == VStr || v.T == VString) && c != nil && c.want.known() && c.want.Def == refDef {
				if t := c.want.arg(0); t.known() && t.Def == sliceDef && t.arg(0).known() && t.arg(0).Def == intDefs[U8] {
					return sliceV(strBytesList(v.Str()), false)
				}
			}
			return refV(recv, false)
		},
		"as_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(recv, true)
		},
		// Polling an async body runs it until it finishes or an awaited
		// future is pending.
		"poll": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			v := unwrapRefs(*recv)
			for v.T == VBox {
				v = unwrapRefs(v.R.(*Box).V)
			}
			if f, ok := v.R.(*Future); ok && v.T == VNative {
				r, ready := in.pollFuture(f)
				if !ready {
					return Value{T: VEnum, R: &Enum{Def: in.stdType("task", "Poll"), V: 1}}
				}
				return Value{T: VEnum, R: &Enum{Def: in.stdType("task", "Poll"), V: 0, F: []Value{r}}}
			}
			r := in.await(v, c.pos)
			return Value{T: VEnum, R: &Enum{Def: in.stdType("task", "Poll"), V: 0, F: []Value{r}}}
		},
		"hash": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := deref(args[0])
			if hs, ok := h.R.(*Hasher); ok {
				hs.writeValue(in, *recv)
			} else if h.T == VStruct || h.T == VEnum {
				in.hashUser(args[0], *recv, c.pos)
			}
			return unitV
		},
		"fmt": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			f := deref(args[0]).R.(*Formatter)
			in.debug(f.buf, *recv, &f.st, c.pos)
			return fmtOk()
		},
		"type_id": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(&TypeID{name: typeIdName(in.valueTy(*recv))})
		},
	}
}

// pinProject is a Pin projection (`get_unchecked_mut`, `get_ref`, ..) of a
// receiver holding P: a reference receiver is the pointee's reference
// itself, any other place is borrowed.
func pinProject(recv *Value, mut bool) Value {
	if recv.T == VRef {
		if mut {
			return *recv
		}
		return refV(recv.Ref(), false)
	}
	return refV(recv, mut)
}

// indexByName is `x.index(i)` / `x.index_mut(i)`: a reference to x[i]
// (a range gives the subslice itself).
func indexByName(in *Interp, recv *Value, args []Value, c *callCtx, mut bool) Value {
	if len(args) != 1 {
		fail(c.pos, "this method takes 1 argument but %d arguments were supplied", len(args))
	}
	p := in.indexAt(recv, args[0], c.pos)
	if p.T == VSlice || p.T == VStr {
		return *p
	}
	return refV(p, mut)
}

// TypeID is std::any::TypeId.
type TypeID struct{ name string }

func (*TypeID) TypeName() string { return "TypeId" }

func (t *TypeID) eq(in *Interp, b Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(b).R.(*TypeID)
	return ok && o.name == t.name, true
}

func (t *TypeID) cmp(in *Interp, b Value, pos syntax.Pos) (int, bool) {
	if o, ok := unwrapRefs(b).R.(*TypeID); ok {
		return strings.Compare(t.name, o.name), true
	}
	return 0, false
}

func (t *TypeID) hashKey(in *Interp, sb *strings.Builder) {
	sb.WriteString("tid:")
	sb.WriteString(t.name)
}

func (t *TypeID) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	h := fnv.New64a()
	h.Write([]byte(t.name))
	fmt.Fprintf(sb, "TypeId(%#034x)", h.Sum64())
}

// convertFrom implements From/Into conversion of v to type t.
func (in *Interp) convertFrom(v Value, t *Ty, pos syntax.Pos) Value {
	if !t.known() {
		// `x.into()` passed where the target is an unbound generic
		// (ppv-lite86 `m.unpack(x.into())`): the one user `From` impl
		// taking v's type decides.
		if ut := in.uniqueFromTarget(v); ut != nil {
			t = ut
		} else {
			return v
		}
	}
	d := t.Def
	vd := typeDefOf(v)
	if vd == d && d != boxDef {
		if v.T == VInt && v.K == uint8(IUnk) && d.IntK != IUnk {
			return castInt(v, d.IntK)
		}
		return v
	}
	// User From impls on the target type.
	if f, im := in.findFromImpl(t, v); f != nil {
		return in.callUser(f, []Value{v}, in.implTyArgs(im, t, nil), t, t, pos)
	}
	// User Into impls on the source type.
	if m := in.findTraitMethod(v, "Into", "into", nil); m != nil && m.fn.Item.Body != nil {
		return in.invokeMethod(m, v, nil, t, pos)
	}
	switch {
	case d.IntK != IUnk && v.T == VInt:
		return castInt(v, d.IntK)
	case d.IntK != IUnk && (v.T == VBool || v.T == VChar):
		return truncInt(d.IntK, v.N)
	case d.FloatK != 0 && v.T == VInt:
		return floatV(d.FloatK, float64(v.Int64()))
	case d.FloatK != 0 && v.T == VFloat:
		return floatV(d.FloatK, v.Float())
	case d == charDef && v.T == VInt:
		return charV(rune(v.N))
	case d == stringDef || d == nativeDefs["OsString"]:
		switch dv := deref(v); dv.T {
		case VStr, VString:
			return stringV(dv.Str())
		case VChar:
			return stringV(string(rune(dv.N)))
		case VBox:
			return stringV(dv.R.(*Box).V.Str())
		default:
			if p, ok := dv.R.(*PathObj); ok {
				return stringV(p.S)
			}
		}
	case d == boxDef:
		if v.T == VBox {
			return v
		}
		inner := t.arg(0)
		if inner != nil && inner.K == TyDyn && isStrLike(v) {
			// Box<dyn Error> from &str / String
			return boxV(nativeV(&StringError{S: v.Str()}))
		}
		if inner.known() && inner.Def == strDef && isStrLike(v) {
			return boxV(strV(v.Str()))
		}
		if v.T == VVec && inner.known() && inner.Def == sliceDef {
			return boxV(Value{T: VSlice, R: v.R})
		}
		// `Box::<[T]>::from(&slice)`: the box owns a copy of the elements.
		if dv := deref(v); dv.T == VSlice || (v.T == VRef && dv.T == VArray) {
			return boxV(sliceV(append([]Value(nil), dv.List().E...), false))
		}
		return boxV(v)
	case d == vecDef:
		switch dv := deref(v); dv.T {
		case VArray, VSlice, VVec:
			e := append([]Value(nil), dv.List().E...)
			return vecV(e)
		case VStr, VString:
			s := dv.Str()
			e := make([]Value, len(s))
			for i := 0; i < len(s); i++ {
				e[i] = uintV(U8, uint64(s[i]))
			}
			return vecV(e)
		case VNative:
			if _, ok := dv.R.(intoIterer); ok {
				return in.collectVec(in.intoIter(dv, pos), t.arg(0))
			}
		}
	case d == optionDef:
		return someV(v)
	}
	if nf := nativeAssocFn(d, "from"); nf != nil {
		return nf(in, []Value{v}, t)
	}
	return v
}

// uniqueFromTarget returns the target of the single user `impl From<S> for T`
// (T non-generic) whose S is v's user type, or nil.
func (in *Interp) uniqueFromTarget(v Value) *Ty {
	vd := typeDefOf(v)
	if vd == nil || vd.Mod == nil || vd.Mod.Crate == in.g.std {
		return nil
	}
	td, _ := in.stdModule("convert").Types["From"].(*TraitDef)
	if td == nil {
		return nil
	}
	var found *TypeDef
	for _, im := range td.Impls {
		if im.SelfDef == nil || len(im.SelfDef.Generics) > 0 || im.Fns["from"] == nil {
			continue
		}
		segs := im.TraitPath.Segments
		args := segs[len(segs)-1].Args
		if args == nil || len(args.Args) == 0 || args.Args[0].Type == nil {
			continue
		}
		env := map[string]*Ty{}
		for _, p := range im.Params {
			env[p] = &Ty{K: TyParam, Name: p}
		}
		src := in.resolveTyIn(args.Args[0].Type, im.Mod, env, nil)
		if !src.known() || src.Def != vd {
			continue
		}
		if found != nil && found != im.SelfDef {
			return nil
		}
		found = im.SelfDef
	}
	if found == nil {
		return nil
	}
	return defTy(found)
}

// findFromImpl selects the user `impl From<S> for T` matching v.
func (in *Interp) findFromImpl(t *Ty, v Value) (*FnDef, *Impl) {
	var fallback *Impl
	impls := t.Def.Impls
	if t.Def == refDef && t.arg(0).known() {
		// `impl<'h> From<Match<'h>> for &'h str` (regex): kept with str's impls.
		impls = append(append([]*Impl(nil), impls...), t.arg(0).Def.Impls...)
	}
	for _, im := range impls {
		if im.Trait == nil || im.Trait.Name != "From" {
			continue
		}
		f := im.Fns["from"]
		if f == nil {
			continue
		}
		if !in.implMatchesTy(im, t) {
			continue
		}
		segs := im.TraitPath.Segments
		args := segs[len(segs)-1].Args
		if args == nil || len(args.Args) == 0 || args.Args[0].Type == nil {
			fallback = im
			continue
		}
		env := map[string]*Ty{}
		for _, p := range im.Params {
			env[p] = &Ty{K: TyParam, Name: p}
		}
		src := in.resolveTyIn(args.Args[0].Type, im.Mod, env, t)
		if in.valueMatchesTy(v, src) {
			return f, im
		}
	}
	if fallback != nil {
		return fallback.Fns["from"], fallback
	}
	return nil, nil
}

// valueMatchesTy is a shallow runtime type check used for impl selection.
func (in *Interp) valueMatchesTy(v Value, t *Ty) bool {
	if !t.known() {
		return true
	}
	if t.Def == refDef {
		inner := t.arg(0)
		if v.T == VStr && inner.known() && inner.Def == strDef {
			return true
		}
		if v.T != VRef {
			return false
		}
		return in.valueMatchesTy(*v.Ref(), inner)
	}
	if v.T == VRef {
		return false
	}
	if v.T == VInt && v.K == uint8(IUnk) {
		return t.Def.IntK != IUnk
	}
	if v.T == VFloat && v.K == FUnk {
		return t.Def.FloatK != 0
	}
	vd := typeDefOf(v)
	if vd != t.Def {
		return false
	}
	if len(t.Args) > 0 && (v.T == VVec || v.T == VArray) && len(v.List().E) > 0 {
		return in.valueMatchesTy(v.List().E[0], t.arg(0))
	}
	return true
}

// findTryFromImpl selects the user `impl TryFrom<S> for T` matching (t, v).
func (in *Interp) findTryFromImpl(t *Ty, v Value) (*FnDef, *Impl) {
	var fallback *Impl
	check := func(im *Impl) (*FnDef, *Impl, bool) {
		if im.Trait == nil || im.Trait.Name != "TryFrom" {
			return nil, nil, false
		}
		f := im.Fns["try_from"]
		if f == nil {
			return nil, nil, false
		}
		if !in.implMatchesTy(im, t) {
			return nil, nil, false
		}
		segs := im.TraitPath.Segments
		args := segs[len(segs)-1].Args
		if args == nil || len(args.Args) == 0 || args.Args[0].Type == nil {
			if fallback == nil {
				fallback = im
			}
			return nil, nil, false
		}
		env := map[string]*Ty{}
		for _, p := range im.Params {
			env[p] = &Ty{K: TyParam, Name: p}
		}
		src := in.resolveTyIn(args.Args[0].Type, im.Mod, env, t)
		if in.valueMatchesTy(v, src) {
			return f, im, true
		}
		return nil, nil, false
	}
	for _, im := range t.Def.Impls {
		if f, matched, ok := check(im); ok {
			return f, matched
		}
	}
	for _, im := range in.g.blanketImpls {
		if im.Trait != nil && im.Trait.Name == "TryFrom" && in.blanketApplies(im, t) {
			if f, matched, ok := check(im); ok {
				return f, matched
			}
		}
	}
	if fallback != nil {
		return fallback.Fns["try_from"], fallback
	}
	return nil, nil
}

// tryConvert implements TryInto/TryFrom for numeric types and user impls.
func (in *Interp) tryConvert(v Value, t *Ty, pos syntax.Pos) Value {
	if t.known() && (t.Def == resultDef) {
		t = t.arg(0)
	}
	if !t.known() {
		return okV(v)
	}
	if f, im := in.findTryFromImpl(t, v); f != nil {
		return in.callUser(f, []Value{v}, in.implTyArgs(im, t, nil), t, nil, pos)
	}
	d := t.Def
	if d.IntK != IUnk && v.T == VInt {
		if bigFits(d.IntK, v.Big()) {
			return okV(castInt(v, d.IntK))
		}
		kind := int8(1)
		if v.Big().Cmp(intMin(d.IntK)) < 0 {
			kind = 2
		}
		return errV2(nativeV(&TryFromIntError{kind: kind}))
	}
	if d == charDef && v.T == VInt {
		r := v.Int64()
		if r < 0 || r > 0x10FFFF || (r >= 0xD800 && r <= 0xDFFF) {
			return errV2(nativeV(&CharTryFromError{}))
		}
		return okV(charV(rune(r)))
	}
	if d == arrayDef && (v.T == VSlice || v.T == VVec || v.T == VRef) {
		src := deref(v)
		if src.T == VSlice || src.T == VVec || src.T == VArray {
			if t.Len > 0 && len(src.List().E) != t.Len {
				return errV2(nativeV(&TryFromIntError{}))
			}
			return okV(arrayV(append([]Value(nil), src.List().E...)))
		}
	}
	return okV(in.convertFrom(v, t, pos))
}

// TryFromIntError is std::num::TryFromIntError.
type TryFromIntError struct{ kind int8 } // 0: unspecified, 1: PosOverflow, 2: NegOverflow

func (*TryFromIntError) TypeName() string { return "TryFromIntError" }

func (e *TryFromIntError) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	switch e.kind {
	case 1:
		pad(sb, "number too large to fit in target type", st, '<')
	case 2:
		pad(sb, "number too small to fit in target type", st, '<')
	default:
		pad(sb, "out of range integral type conversion attempted", st, '<')
	}
}

func (e *TryFromIntError) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	switch e.kind {
	case 1:
		sb.WriteString("TryFromIntError(PosOverflow)")
	case 2:
		sb.WriteString("TryFromIntError(NegOverflow)")
	default:
		sb.WriteString("TryFromIntError(())")
	}
}

// StringError is the Box<dyn Error> made from a string.
type StringError struct{ S string }

func (*StringError) TypeName() string { return "StringError" }

func (e *StringError) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	pad(sb, e.S, st, '<')
}

func (e *StringError) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString(quoteStr(e.S))
}

// callExtern handles `extern` function declarations without bodies.
func (in *Interp) callExtern(fn *FnDef, args []Value, pos syntax.Pos) Value {
	if f := in.g.exports[fn.Name]; f != nil {
		return in.callUser(f, args, nil, nil, nil, pos)
	}
	switch fn.Name {
	case "free":
		return unitV
	case "abs":
		return intV(I32, absI64(args[0].Int64()))
	case "putchar":
		in.writeOut(string(rune(args[0].Int64())))
		return args[0]
	}
	fail(pos, "cannot call foreign function `%s`", fn.Name)
	return unitV
}

// hashUser feeds v into a user-defined Hasher (state is `&mut H`) the way
// std's Hash impls and #[derive(Hash)] do.
func (in *Interp) hashUser(state, v Value, pos syntax.Pos) {
	v = unwrapRefs(v)
	write := func(method string, arg Value) {
		m := in.lookupMethod(state, method, pos)
		in.invokeMethod(m, state, []Value{arg}, nil, pos)
	}
	switch v.T {
	case VUnit:
	case VInt:
		k := IntKind(v.K)
		if k == IUnk {
			k = I32
		}
		write("write_"+k.String(), castInt(v, k))
	case VBool:
		write("write_u8", uintV(U8, uint64(v.N)))
	case VChar:
		write("write_u32", uintV(U32, uint64(v.N)))
	case VStr, VString:
		write("write_str", strV(v.Str()))
	case VTuple:
		for _, x := range v.List().E {
			in.hashUser(state, x, pos)
		}
	case VArray, VVec, VSlice:
		// `[T; N]`, `Vec<T>` and `[T]` hash as the slice: a length prefix,
		// then `hash_slice`, which for integers is one `write` of the
		// elements' native bytes (bool and char go element by element).
		xs := in.elemsOf(v, pos)
		write("write_length_prefix", usizeV(len(xs)))
		if k, ok := seqIntKind(v.List(), xs); ok {
			n := intWidth(k)
			bs := make([]Value, 0, n*len(xs))
			for _, x := range xs {
				for _, b := range intBytes(x, n) {
					bs = append(bs, uintV(U8, uint64(b)))
				}
			}
			write("write", sliceV(bs, false))
			return
		}
		for _, x := range xs {
			in.hashUser(state, x, pos)
		}
	case VBox:
		in.hashUser(state, v.R.(*Box).V, pos)
	case VStruct, VEnum:
		def := typeDefOf(v)
		if m := in.userTraitMethod(def, "Hash", "hash"); m != nil {
			in.invokeMethod(m, refTo(v), []Value{state}, nil, pos)
			return
		}
		if v.T == VStruct {
			for _, x := range v.Struct().F {
				in.hashUser(state, x, pos)
			}
			return
		}
		en := v.Enum()
		// #[derive(Hash)] hashes the discriminant (as isize) unless the enum
		// has a single variant.
		if len(en.Def.Variants) > 1 {
			k := en.Def.ReprInt
			if k == IUnk {
				k = Isize
			}
			write("write_"+k.String(), truncInt(k, uint64(en.Def.Variants[en.V].Disc)))
		}
		for _, x := range en.F {
			in.hashUser(state, x, pos)
		}
	case VNative:
		if d, ok := v.R.(derefer); ok {
			in.hashUser(state, *d.derefPlace(), pos)
		}
	}
}

// seqIntKind reports the integer kind of a sequence's elements (from the
// values, else the list's declared element type), if they are integers.
func seqIntKind(l *List, xs []Value) (IntKind, bool) {
	if len(xs) > 0 {
		for _, x := range xs {
			if x.T != VInt {
				return 0, false
			}
		}
		if k := IntKind(xs[0].K); k != IUnk {
			return k, true
		}
	}
	if l != nil && l.Elem.known() {
		for k := I8; k <= Usize; k++ {
			if intDefs[k] != nil && l.Elem.Def == intDefs[k] {
				return k, true
			}
		}
	}
	if len(xs) > 0 {
		return I32, true
	}
	return 0, false
}
