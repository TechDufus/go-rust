package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// ---------------------------------------------------------------------------
// Hashing

// Hasher is std::collections::hash_map::DefaultHasher, or (sip24) the
// deprecated std::hash::SipHasher.
type Hasher struct {
	h interface {
		Write([]byte) (int, error)
		Sum64() uint64
	}
	// rec makes the hasher also record the canonical byte stream written
	// to it (used to key HashMaps by user Hash impls without collisions).
	rec   bool
	buf   []byte
	sip24 bool
}

// newHasher is DefaultHasher::new(): SipHash-1-3 keyed (0, 0). RandomState
// hashers use the same keys, so their (unspecified) values stay
// deterministic.
func newHasher() *Hasher { return &Hasher{h: newSip13(0, 0)} }

func (h *Hasher) TypeName() string {
	if h.sip24 {
		return "SipHasher"
	}
	return "DefaultHasher"
}

func (h *Hasher) put(b []byte) {
	h.h.Write(b)
	if h.rec {
		h.buf = append(h.buf, b...)
	}
}

// writeValue hashes v the way std's Hash impls do. A recording hasher (one
// keying a HashMap through a user Hash impl) records v's canonical encoding,
// not the std byte stream, so `Cow<str>` keys and their `str` lookups agree.
func (h *Hasher) writeValue(in *Interp, v Value) {
	if !h.rec {
		in.stdHash(h, v, syntax.Pos{})
		return
	}
	h.buf = append(h.buf, in.hashKey(v)...)
	h.rec = false
	in.stdHash(h, v, syntax.Pos{})
	h.rec = true
}

// hashKey returns a canonical encoding of a value; equal values (per derived
// PartialEq) encode identically.
func (in *Interp) hashKey(v Value) string {
	var sb strings.Builder
	in.writeKey(&sb, v)
	return sb.String()
}

func (in *Interp) writeKey(sb *strings.Builder, v Value) {
	v = unwrapRefs(v)
	switch v.T {
	case VUnit:
		sb.WriteString("()")
	case VBool:
		if v.N != 0 {
			sb.WriteString("T")
		} else {
			sb.WriteString("F")
		}
	case VChar:
		sb.WriteString("c")
		sb.WriteRune(rune(v.N))
	case VInt:
		sb.WriteString("i")
		sb.WriteString(v.Big().String())
	case VFloat:
		sb.WriteString("f")
		sb.WriteString(itoa(int(v.N)))
	case VStr, VString:
		s := v.Str()
		sb.WriteString("s")
		sb.WriteString(itoa(len(s)))
		sb.WriteByte(':')
		sb.WriteString(s)
	case VTuple, VArray, VVec, VSlice:
		e := v.List().E
		sb.WriteString("[")
		sb.WriteString(itoa(len(e)))
		for _, x := range e {
			sb.WriteByte(',')
			in.writeKey(sb, x)
		}
		sb.WriteString("]")
	case VStruct:
		s := v.Struct()
		if in.writeUserHash(sb, s.Def, v) {
			return
		}
		// `impl Borrow<[u8]> for State`: Borrow requires equal hashing and
		// equality with the borrowed form, so `map.get(bytes)` finds the key.
		if m := in.userTraitMethod(s.Def, "Borrow", "borrow"); m != nil {
			in.writeKey(sb, in.invokeMethod(m, refTo(v), nil, nil, syntax.Pos{}))
			return
		}
		sb.WriteString(s.Def.Name)
		sb.WriteString("{")
		for _, x := range s.F {
			in.writeKey(sb, x)
			sb.WriteByte(',')
		}
		sb.WriteString("}")
	case VEnum:
		en := v.Enum()
		if in.writeUserHash(sb, en.Def, v) {
			return
		}
		sb.WriteString(en.Def.Name)
		sb.WriteByte(':')
		sb.WriteString(itoa(en.V))
		sb.WriteString("(")
		for _, x := range en.F {
			in.writeKey(sb, x)
			sb.WriteByte(',')
		}
		sb.WriteString(")")
	case VBox:
		in.writeKey(sb, v.R.(*Box).V)
	case VPtr:
		sb.WriteString("p")
		sb.WriteString(strconvHex(in.addrOf(v)))
		if l := slicePointee(v); l != nil {
			sb.WriteByte(':')
			sb.WriteString(itoa(len(l.E)))
		}
	case VNative:
		if k, ok := v.R.(interface {
			hashKey(*Interp, *strings.Builder)
		}); ok {
			k.hashKey(in, sb)
			return
		}
		if d, ok := v.R.(derefer); ok {
			in.writeKey(sb, *d.derefPlace())
			return
		}
		sb.WriteString("n")
		sb.WriteString(itoa(int(ptrAddr(v))))
	default:
		sb.WriteString("?")
	}
}

// writeUserHash encodes a value through its user `Hash` impl, if any. The
// key is the canonical stream the impl writes, so an impl delegating to a
// field (Cow<str> → str) keys like that field (Borrow-compatible lookups).
// With a derived PartialEq, equality is structural: the fields are
// appended so values hashing alike but unequal stay distinct keys.
func (in *Interp) writeUserHash(sb *strings.Builder, def *TypeDef, v Value) bool {
	m := in.userTraitMethod(def, "Hash", "hash")
	if m == nil {
		return false
	}
	h := newHasher()
	h.rec = true
	cell := new(Value)
	*cell = nativeV(h)
	in.invokeMethod(m, refTo(v), []Value{refV(cell, true)}, nil, syntax.Pos{})
	sb.Write(h.buf)
	if def.Derives["PartialEq"] {
		sb.WriteString("#")
		var fields []Value
		if v.T == VStruct {
			fields = v.Struct().F
		} else {
			en := v.Enum()
			sb.WriteString(itoa(en.V))
			fields = en.F
		}
		for _, x := range fields {
			sb.WriteByte(',')
			in.writeKey(sb, x)
		}
	}
	return true
}

func init() {
	newSipHasher := func(in *Interp, args []Value, want *Ty) Value {
		return nativeV(&Hasher{h: newSip24(0, 0), sip24: true})
	}
	assocFns("SipHasher", map[string]NativeFn{"new": newSipHasher, "default": newSipHasher})
	assocFns("DefaultHasher", map[string]NativeFn{
		"new":     func(in *Interp, args []Value, want *Ty) Value { return nativeV(newHasher()) },
		"default": func(in *Interp, args []Value, want *Ty) Value { return nativeV(newHasher()) },
	})
	hasherMethods := map[string]NativeMethod{
		"finish": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return uintV(U64, recv.R.(*Hasher).h.Sum64())
		},
		"write": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := recv.R.(*Hasher)
			for _, b := range in.elemsOf(args[0], c.pos) {
				h.put([]byte{byte(b.N)})
			}
			return unitV
		},
		"write_u8": hashWriteInt(1), "write_i8": hashWriteInt(1),
		"write_u16": hashWriteInt(2), "write_i16": hashWriteInt(2),
		"write_u32": hashWriteInt(4), "write_i32": hashWriteInt(4),
		"write_u64": hashWriteInt(8), "write_i64": hashWriteInt(8),
		"write_usize": hashWriteInt(8), "write_isize": hashWriteInt(8),
		"write_length_prefix": hashWriteInt(8),
		"write_u128":          hashWriteInt(16), "write_i128": hashWriteInt(16),
		"write_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := recv.R.(*Hasher)
			h.put([]byte(args[0].Str()))
			h.put([]byte{0xff})
			return unitV
		},
	}
	methods("DefaultHasher", hasherMethods)
	methods("SipHasher", hasherMethods)
	assocFns("RandomState", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value { return nativeV(&RandomState{}) },
	})
	methods("RandomState", map[string]NativeMethod{
		"build_hasher": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return nativeV(newHasher()) },
		"hash_one": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := newHasher()
			h.writeValue(in, args[0])
			return uintV(U64, h.h.Sum64())
		},
	})
}

// hashWriteInt is Hasher::write_<int>: the integer's n native bytes.
func hashWriteInt(n int) NativeMethod {
	return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		recv.R.(*Hasher).putInt(deref(args[0]), n)
		return unitV
	}
}

// RandomState is std::hash::RandomState.
type RandomState struct{}

func (*RandomState) TypeName() string { return "RandomState" }

// ---------------------------------------------------------------------------
// Native comparison hooks

type nativeEqualer interface {
	eq(in *Interp, other Value, pos syntax.Pos) (bool, bool)
}

type nativeComparer interface {
	cmp(in *Interp, other Value, pos syntax.Pos) (int, bool)
}

func (in *Interp) nativeEq(a, b Value, pos syntax.Pos) (bool, bool) {
	if e, ok := a.R.(nativeEqualer); ok {
		return e.eq(in, b, pos)
	}
	if d, ok := a.R.(derefer); ok {
		return in.valEq(*d.derefPlace(), b, pos), true
	}
	if b.T == VNative {
		if d, ok := b.R.(derefer); ok {
			return in.valEq(a, *d.derefPlace(), pos), true
		}
	}
	return false, false
}

func (in *Interp) nativeCmp(a, b Value, pos syntax.Pos) (int, bool) {
	if a.T == VNative {
		if c, ok := a.R.(nativeComparer); ok {
			return c.cmp(in, b, pos)
		}
		if d, ok := a.R.(derefer); ok {
			return in.valCmp(*d.derefPlace(), b, pos)
		}
	}
	if b.T == VNative {
		if d, ok := b.R.(derefer); ok {
			return in.valCmp(a, *d.derefPlace(), pos)
		}
	}
	fail(pos, "cannot compare `%s` with `%s`", in.typeName(a), in.typeName(b))
	return 0, false
}

type nativeOperatorer interface {
	operator(in *Interp, op string, rhs Value, pos syntax.Pos) (Value, bool)
}

func (in *Interp) nativeOperator(op string, a, b Value, pos syntax.Pos) (Value, bool) {
	if a.T == VNative {
		if o, ok := a.R.(nativeOperatorer); ok {
			return o.operator(in, op, b, pos)
		}
		if d, ok := a.R.(derefer); ok {
			return in.binaryOp(op, *d.derefPlace(), b, pos, nil), true
		}
	}
	return Value{}, false
}

// ---------------------------------------------------------------------------
// async: futures run to completion when awaited.

// Future is a lazily evaluated async block or async fn call.
type Future struct {
	// run evaluates the body with the coroutine's interpreter.
	run      func(*Interp) Value
	co       *coroutine // the suspended body, between polls
	done     bool
	val      Value
	args     []Value // captured arguments of an async fn (for size_of_val)
	hasAwait bool
}

func (*Future) TypeName() string { return "Future" }

// blockHasAwait reports whether an async fn body contains an `.await` expression.
func blockHasAwait(b *syntax.BlockExpr) bool {
	if b == nil {
		return false
	}
	found := false
	var walk func(e syntax.Expr)
	walk = func(e syntax.Expr) {
		if e == nil || found {
			return
		}
		switch x := e.(type) {
		case *syntax.AwaitExpr:
			found = true
		case *syntax.BlockExpr:
			if x == nil {
				return
			}
			for _, st := range x.Stmts {
				switch s := st.(type) {
				case *syntax.ExprStmt:
					walk(s.Expr)
				case *syntax.LetStmt:
					walk(s.Init)
					walk(s.Else)
				}
			}
		case *syntax.CallExpr:
			walk(x.Fn)
			for _, a := range x.Args {
				walk(a)
			}
		case *syntax.MethodCallExpr:
			walk(x.Recv)
			for _, a := range x.Args {
				walk(a)
			}
		case *syntax.IfExpr:
			walk(x.Cond)
			walk(x.Then)
			walk(x.Else)
		case *syntax.MatchExpr:
			walk(x.X)
			for _, arm := range x.Arms {
				walk(arm.Guard)
				walk(arm.Body)
			}
		case *syntax.LoopExpr:
			walk(x.Body)
		case *syntax.WhileExpr:
			walk(x.Cond)
			walk(x.Body)
		case *syntax.ForExpr:
			walk(x.Iter)
			walk(x.Body)
		case *syntax.ReturnExpr:
			walk(x.X)
		case *syntax.TryExpr:
			walk(x.X)
		case *syntax.ParenExpr:
			walk(x.X)
		case *syntax.BinaryExpr:
			walk(x.L)
			walk(x.R)
		case *syntax.UnaryExpr:
			walk(x.X)
		case *syntax.AssignExpr:
			walk(x.L)
			walk(x.R)
		case *syntax.RefExpr:
			walk(x.X)
		case *syntax.TupleExpr:
			for _, el := range x.Elems {
				walk(el)
			}
		}
	}
	walk(b)
	return found
}

func (in *Interp) makeFuture(b *syntax.BlockExpr, fr *Frame) Value {
	captured := append([]binding(nil), fr.vars...)
	if b.Move {
		for i, bd := range captured {
			cell := new(Value)
			*cell = copyVal(*bd.cell)
			captured[i].cell = cell
		}
	}
	mod, selfTy, impl, tyEnv, fn := fr.mod, fr.selfTy, fr.impl, fr.tyEnv, fr.fn
	return nativeV(&Future{run: func(in *Interp) Value {
		f := &Frame{vars: captured, mod: mod, selfTy: selfTy, impl: impl, tyEnv: tyEnv, fn: fn}
		v := in.evalBlock(b, f, nil)
		if in.ctl == ctlReturn {
			v = in.ctlVal
			in.ctl = ctlNone
		}
		return v
	}})
}

func (in *Interp) evalAwait(e *syntax.AwaitExpr, fr *Frame, want *Ty) Value {
	v := in.eval(e.X, fr, nil)
	if in.ctl != ctlNone {
		return unitV
	}
	return in.await(v, e.Pos)
}

func (in *Interp) await(v Value, pos syntax.Pos) Value {
	v = deref(v)
	for v.T == VBox {
		v = deref(v.R.(*Box).V)
	}
	if v.T == VNative {
		if f, ok := v.R.(*Future); ok {
			for {
				if r, ready := in.pollFuture(f); ready {
					return r
				}
				in.coYield(pos)
			}
		}
	}
	// A user type implementing Future: poll it until it is ready.
	if def := typeDefOf(v); def != nil && def.Kind != TDPrim && in.userTraitMethod(def, "Future", "poll") != nil {
		pollFn, _ := in.stdModule("future").Values["__gorust_poll"].(*FnDef)
		cell := new(Value)
		*cell = v
		// Outside an async body there is no executor: a future still
		// pending after this many polls is waiting on a waker that will
		// never fire.
		for range 1 << 20 {
			r := in.callFn(&Callable{Kind: CUser, Fn: pollFn}, []Value{refV(cell, true)}, nil, syntax.Pos{})
			if in.ctl != ctlNone {
				return unitV
			}
			if en := r.Enum(); en.V == 0 {
				return en.F[0]
			}
			if in.co != nil {
				in.coYield(pos)
			}
		}
		fail(pos, "future never completed: gorust has no executor to wake a pending future")
	}
	return v
}

// coroutine runs an async body (a Future's run) on a goroutine of its own,
// interpreted by its own Interp. Control passes back and forth over the
// channels, so only one side runs at a time: a poll resumes the body, and
// the body hands control back when it finishes or an awaited future is
// pending (coYield), as rustc's generated state machine returns Pending.
type coroutine struct {
	in     *Interp
	resume chan struct{}
	yield  chan coEvent
}

// coEvent is what a coroutine hands back to its poller: nothing while
// suspended; the body's value, or the panic it raised, once finished.
type coEvent struct {
	finished bool
	val      Value
	panic    any
}

// pollFuture polls an async body once: its value and true when it has
// finished, else false (it is suspended at a pending `.await`).
func (in *Interp) pollFuture(f *Future) (Value, bool) {
	if f.done {
		return f.val, true
	}
	if f.co == nil {
		co := &coroutine{in: &Interp{g: in.g}, resume: make(chan struct{}), yield: make(chan coEvent)}
		co.in.co = co
		f.co = co
		go func() {
			<-co.resume
			var ev coEvent
			func() {
				defer func() {
					if r := recover(); r != nil {
						ev = coEvent{finished: true, panic: r}
					}
				}()
				ev = coEvent{finished: true, val: f.run(co.in)}
			}()
			co.yield <- ev
		}()
	}
	// The body runs on behalf of the poller's thread (its blocking calls
	// park that thread).
	if sv, ok := scheds.Load(in.g); ok {
		s := sv.(*sched)
		s.byIn[f.co.in] = s.cur(in)
	}
	f.co.resume <- struct{}{}
	ev := <-f.co.yield
	if !ev.finished {
		return Value{}, false
	}
	f.co = nil
	if ev.panic != nil {
		panic(ev.panic)
	}
	f.done, f.val = true, ev.val
	return ev.val, true
}

// coYield suspends the running async body until its next poll; outside one
// (no executor), it returns at once and the caller polls again.
func (in *Interp) coYield(pos syntax.Pos) {
	co := in.co
	if co == nil {
		return
	}
	co.yield <- coEvent{}
	<-co.resume
}

// CStrObj is a C string literal value.
type CStrObj struct{ S string }

func (*CStrObj) TypeName() string { return "CStr" }
