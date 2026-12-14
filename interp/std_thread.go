package interp

import (
	"fmt"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/TechDufus/go-rust/syntax"
)

// Threads, synchronisation primitives and channels.
//
// Scheduling model. Every Rust thread runs on its own goroutine with its own
// *Interp sharing one *Global, but only one goroutine ever runs interpreter
// code at a time: the baton is handed over explicitly (a buffered wake
// channel per thread) when the running thread blocks (join, recv, lock
// contention, Condvar/Barrier wait, sleep, yield, scope end) or finishes.
// Runnable threads are served FIFO, so execution is deterministic. Time is
// virtual: when every thread is blocked and some are sleeping, the clock
// jumps to the earliest wake-up instead of waiting, so sleeps cost nothing
// yet Instant::elapsed() still reflects them. Global.gil stays held by the
// main thread for the whole run; it is not used for hand-over.
//
// When main returns the run ends: Run calls shutdownThreads, which wakes all
// parked goroutines so they exit instead of running further.

var procStart = time.Now()

type waitq struct{ waiters []*gthread }

type gthread struct {
	in        *Interp
	id        uint64
	name      string
	named     bool
	wake      chan struct{}
	waitq     *waitq
	wakeAt    time.Duration
	sleeping  bool
	timedOut  bool
	forceDisc bool
	discOK    bool // blocked in a wait that may be released as "disconnected" on deadlock
	done      bool
	held      []heldGuard
	token     bool
	parkq     waitq
	joinq     waitq
}

type heldGuard interface{ poisonRelease() }

type sched struct {
	g        *Global
	byIn     map[*Interp]*gthread
	threads  []*gthread
	main     *gthread
	ready    []*gthread
	sleepers []*gthread
	nextID   uint64
	skew     time.Duration
	abort    any
	finished bool
	spin     int
}

var scheds sync.Map // *Global -> *sched

func (in *Interp) sch() *sched {
	if v, ok := scheds.Load(in.g); ok {
		return v.(*sched)
	}
	s := &sched{g: in.g, byIn: map[*Interp]*gthread{}}
	t := &gthread{in: in, id: 1, name: "main", named: true, wake: make(chan struct{}, 1), wakeAt: -1}
	s.main = t
	s.byIn[in] = t
	s.threads = []*gthread{t}
	s.nextID = 1
	scheds.Store(in.g, s)
	return s
}

func (s *sched) cur(in *Interp) *gthread {
	if t := s.byIn[in]; t != nil {
		return t
	}
	return s.main
}

func (g *Global) shutdownThreads() {
	v, ok := scheds.LoadAndDelete(g)
	if !ok {
		return
	}
	s := v.(*sched)
	s.finished = true
	for _, t := range s.threads {
		if t != s.main && !t.done {
			select {
			case t.wake <- struct{}{}:
			default:
			}
		}
	}
}

// monoNow is the virtual monotonic clock.
func (in *Interp) monoNow() time.Duration {
	d := time.Since(procStart)
	if v, ok := scheds.Load(in.g); ok {
		d += v.(*sched).skew
	}
	return d
}

func (s *sched) now() time.Duration { return time.Since(procStart) + s.skew }

func (q *waitq) remove(t *gthread) {
	for i, w := range q.waiters {
		if w == t {
			q.waiters = append(q.waiters[:i], q.waiters[i+1:]...)
			return
		}
	}
}

func (s *sched) removeSleeper(t *gthread) {
	for i, w := range s.sleepers {
		if w == t {
			s.sleepers = append(s.sleepers[:i], s.sleepers[i+1:]...)
			break
		}
	}
	t.sleeping = false
}

// wakeAll makes every waiter of q runnable.
func (s *sched) wakeAll(q *waitq) {
	for _, w := range q.waiters {
		if w.sleeping {
			s.removeSleeper(w)
		}
		w.waitq = nil
		s.ready = append(s.ready, w)
	}
	q.waiters = nil
}

func (s *sched) wakeOne(q *waitq) {
	if len(q.waiters) == 0 {
		return
	}
	w := q.waiters[0]
	q.waiters = q.waiters[1:]
	if w.sleeping {
		s.removeSleeper(w)
	}
	w.waitq = nil
	s.ready = append(s.ready, w)
}

// pickNext chooses the thread to run next, advancing the virtual clock when
// only sleepers remain. It returns nil on deadlock.
func (s *sched) pickNext() *gthread {
	for {
		if len(s.ready) > 0 {
			t := s.ready[0]
			s.ready = s.ready[1:]
			return t
		}
		if len(s.sleepers) > 0 {
			idx := 0
			for i, w := range s.sleepers {
				if w.wakeAt < s.sleepers[idx].wakeAt {
					idx = i
				}
			}
			t := s.sleepers[idx]
			s.removeSleeper(t)
			if now := s.now(); now < t.wakeAt {
				s.skew += t.wakeAt - now
			}
			t.timedOut = true
			if t.waitq != nil {
				t.waitq.remove(t)
				t.waitq = nil
			}
			return t
		}
		// Deadlock: release threads blocked in recv as if disconnected.
		any := false
		for _, t := range s.threads {
			if !t.done && t.discOK && t.waitq != nil {
				t.waitq.remove(t)
				t.waitq = nil
				t.forceDisc = true
				s.ready = append(s.ready, t)
				any = true
			}
		}
		if !any {
			return nil
		}
	}
}

func (s *sched) resume(t *gthread) {
	if s.finished {
		runtime.Goexit()
	}
	if s.abort != nil && t == s.main {
		panic(s.abort)
	}
}

// block parks the calling thread until it is woken through q (or until the
// optional timeout d >= 0 elapses, returning true).
func (s *sched) block(t *gthread, q *waitq, d time.Duration, discOK bool) bool {
	t.timedOut, t.forceDisc, t.discOK = false, false, discOK
	if q != nil {
		q.waiters = append(q.waiters, t)
		t.waitq = q
	}
	if d >= 0 {
		t.wakeAt = s.now() + d
		s.sleepers = append(s.sleepers, t)
		t.sleeping = true
	}
	next := s.pickNext()
	if next == nil {
		s.deadlock(t)
		return false
	}
	next.wake <- struct{}{}
	<-t.wake
	s.resume(t)
	t.discOK = false
	return t.timedOut
}

func (s *sched) deadlock(t *gthread) {
	s.g.Stdout.Flush()
	fmt.Fprintf(s.g.Stderr, "fatal runtime error: deadlock: all threads are blocked\n")
	s.abort = &ExitError{Code: 101}
	if t == s.main {
		panic(s.abort)
	}
	s.main.wake <- struct{}{}
	runtime.Goexit()
}

func (s *sched) yield(t *gthread) {
	if len(s.ready) == 0 && len(s.sleepers) == 0 {
		return
	}
	next := s.pickNext()
	s.ready = append(s.ready, t)
	next.wake <- struct{}{}
	<-t.wake
	s.resume(t)
}

// finish ends the running (non-main) thread and passes the baton.
func (s *sched) finish(t *gthread) {
	t.done = true
	next := s.pickNext()
	if next == nil {
		s.deadlock(t)
		return
	}
	next.wake <- struct{}{}
}

// abortWith ends the program from a non-main thread (process::exit, internal error).
func (s *sched) abortWith(err any) {
	s.abort = err
	s.main.wake <- struct{}{}
}

// spinYield lets other threads run now and then inside busy-wait loops.
func (in *Interp) spinYield() {
	s := in.sch()
	s.spin++
	if s.spin%16 == 0 {
		s.yield(s.cur(in))
	}
}

func (in *Interp) yieldNow() {
	s := in.sch()
	s.yield(s.cur(in))
}

// ---------------------------------------------------------------------------
// Thread handles

// JoinHandle is JoinHandle<T> / ScopedJoinHandle<T>.
type JoinHandle struct {
	t        *gthread
	scoped   bool
	done     bool
	panicked bool
	joined   bool
	result   Value
}

func (h *JoinHandle) TypeName() string {
	if h.scoped {
		return "ScopedJoinHandle"
	}
	return "JoinHandle"
}

func (h *JoinHandle) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("JoinHandle { .. }")
}

// ThreadObj is thread::Thread.
type ThreadObj struct{ t *gthread }

func (*ThreadObj) TypeName() string { return "Thread" }

func (o *ThreadObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	name := noneV()
	if o.t.named {
		name = someV(strV(o.t.name))
	}
	sb.WriteString("Thread")
	d := &DebugStruct{dbgBase{f: &Formatter{buf: sb, st: *st}}}
	d.field(in, "id", nativeV(&ThreadID{n: o.t.id}), pos)
	d.field(in, "name", name, pos)
	d.finish(true)
}

// ThreadID is thread::ThreadId.
type ThreadID struct{ n uint64 }

func (*ThreadID) TypeName() string { return "ThreadId" }

func (t *ThreadID) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString(fmt.Sprintf("ThreadId(%d)", t.n))
}

func (t *ThreadID) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(other).R.(*ThreadID)
	return ok && o.n == t.n, ok
}

func (t *ThreadID) hashKey(in *Interp, sb *strings.Builder) {
	sb.WriteString(fmt.Sprintf("tid%d", t.n))
}

func (t *ThreadID) clone(in *Interp, pos syntax.Pos) Value { return nativeV(&ThreadID{n: t.n}) }

// ScopeObj is thread::Scope.
type ScopeObj struct{ handles []*JoinHandle }

func (*ScopeObj) TypeName() string { return "Scope" }

// BuilderObj is thread::Builder.
type BuilderObj struct {
	name  string
	named bool
}

func (*BuilderObj) TypeName() string { return "Builder" }

// PanicBox is the Box<dyn Any + Send> payload of a caught panic.
type PanicBox struct{ v Value }

func (*PanicBox) TypeName() string { return "PanicBox" }

func (*PanicBox) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("Any { .. }")
}

func panicPayload(p *RustPanic) Value {
	if p.Payload.T != VUnit {
		return p.Payload
	}
	return strV(p.Msg)
}

func (in *Interp) spawnThread(f Value, name string, named bool, scoped bool, pos syntax.Pos) *JoinHandle {
	s := in.sch()
	s.nextID++
	t := &gthread{in: &Interp{g: in.g}, id: s.nextID, name: name, named: named, wake: make(chan struct{}, 1), wakeAt: -1}
	h := &JoinHandle{t: t, scoped: scoped}
	s.byIn[t.in] = t
	s.threads = append(s.threads, t)
	s.ready = append(s.ready, t)
	go s.runThread(t, h, f, pos)
	return h
}

func (s *sched) runThread(t *gthread, h *JoinHandle, f Value, pos syntax.Pos) {
	<-t.wake
	if s.finished {
		return
	}
	in := t.in
	var result Value
	panicked := false
	var payload Value
	func() {
		defer func() {
			if r := recover(); r != nil {
				switch e := r.(type) {
				case *RustPanic:
					panicked = true
					payload = panicPayload(e)
					in.g.Stdout.Flush()
					tname := "<unnamed>"
					if t.named {
						tname = t.name
					}
					fmt.Fprintf(in.g.Stderr, "thread '%s' panicked at %s:%d:%d:\n%s\nnote: run with `RUST_BACKTRACE=1` environment variable to display a backtrace\n", tname, in.g.file, e.Pos.Line, e.Pos.Col, e.Msg)
				default:
					in.g.Stdout.Flush()
					s.abortWith(r)
					runtime.Goexit()
				}
			}
		}()
		result = in.callValue(f, nil, nil, pos)
	}()
	if panicked {
		for _, g := range append([]heldGuard(nil), t.held...) {
			g.poisonRelease()
		}
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				if _, ok := r.(*RustPanic); !ok {
					s.abortWith(r)
					runtime.Goexit()
				}
			}
		}()
		in.dropValue(f)
	}()
	h.done = true
	h.panicked = panicked
	if panicked {
		h.result = nativeV(&PanicBox{v: payload})
	} else {
		h.result = result
	}
	s.wakeAll(&t.joinq)
	s.finish(t)
}

func (h *JoinHandle) join(in *Interp) Value {
	s := in.sch()
	t := s.cur(in)
	for !h.done {
		s.block(t, &h.t.joinq, -1, false)
	}
	h.joined = true
	if h.panicked {
		return errV2(h.result)
	}
	return okV(h.result)
}

func asHandle(v Value) *JoinHandle { return unwrapRefs(v).R.(*JoinHandle) }

func (in *Interp) mkUnit(mod, name string) Value {
	def := in.stdType(mod, name)
	return Value{T: VStruct, R: &Struct{Def: def}}
}

func (in *Interp) mkStruct1(mod, name string, v Value) Value {
	def := in.stdType(mod, name)
	return Value{T: VStruct, R: &Struct{Def: def, F: []Value{v}}}
}

func (in *Interp) mkVariant(mod, name, variant string, fields ...Value) Value {
	def := in.stdType(mod, name)
	idx := def.VariantIdx[variant]
	if len(fields) == 0 {
		return Value{T: VEnum, R: def.Variants[idx].unit}
	}
	return Value{T: VEnum, R: &Enum{Def: def, V: idx, F: fields}}
}

func init() {
	nativeTypeSpecs = append(nativeTypeSpecs, []typeSpec{
		{"thread", "Thread", nil},
		{"thread", "ThreadId", nil},
		{"thread", "Scope", nil},
		{"thread", "ScopedJoinHandle", []string{"T"}},
		{"thread", "Builder", nil},
		{"thread", "PanicBox", nil},
		{"thread", "AvailableParallelism", nil},
		{"sync", "RwLockReadGuard", []string{"T"}},
		{"sync", "RwLockWriteGuard", []string{"T"}},
		{"sync", "WaitTimeoutResult", nil},
		{"sync", "BarrierWaitResult", nil},
		{"sync::atomic", "AtomicU8", nil},
		{"sync::atomic", "AtomicI8", nil},
		{"sync::atomic", "AtomicU16", nil},
		{"sync::atomic", "AtomicI16", nil},
	}...)

	freeFns["std::thread::spawn"] = func(in *Interp, args []Value, want *Ty) Value {
		return nativeV(in.spawnThread(args[0], "", false, false, syntax.Pos{}))
	}
	freeFns["std::thread::sleep"] = func(in *Interp, args []Value, want *Ty) Value {
		s := in.sch()
		d := asDuration(args[0])
		s.block(s.cur(in), nil, d.goDur(), false)
		return unitV
	}
	freeFns["std::thread::yield_now"] = func(in *Interp, args []Value, want *Ty) Value {
		in.yieldNow()
		return unitV
	}
	freeFns["std::thread::current"] = func(in *Interp, args []Value, want *Ty) Value {
		s := in.sch()
		return nativeV(&ThreadObj{t: s.cur(in)})
	}
	freeFns["std::thread::park"] = func(in *Interp, args []Value, want *Ty) Value {
		s := in.sch()
		t := s.cur(in)
		for !t.token {
			s.block(t, &t.parkq, -1, false)
		}
		t.token = false
		return unitV
	}
	freeFns["std::thread::park_timeout"] = func(in *Interp, args []Value, want *Ty) Value {
		s := in.sch()
		t := s.cur(in)
		if !t.token {
			s.block(t, &t.parkq, asDuration(args[0]).goDur(), false)
		}
		t.token = false
		return unitV
	}
	freeFns["std::thread::panicking"] = func(in *Interp, args []Value, want *Ty) Value { return boolV(false) }
	freeFns["std::thread::available_parallelism"] = func(in *Interp, args []Value, want *Ty) Value {
		return okV(nativeV(&Parallelism{n: 4}))
	}
	freeFns["std::thread::scope"] = func(in *Interp, args []Value, want *Ty) Value {
		sc := &ScopeObj{}
		cell := new(Value)
		*cell = nativeV(sc)
		r := in.callValue(args[0], []Value{refV(cell, false)}, want, syntax.Pos{})
		anyPanic := false
		for _, h := range sc.handles {
			s := in.sch()
			t := s.cur(in)
			for !h.done {
				s.block(t, &h.t.joinq, -1, false)
			}
			if h.panicked && !h.joined {
				anyPanic = true
			}
		}
		if anyPanic {
			in.panicf(syntax.Pos{}, "a scoped thread panicked")
		}
		return r
	}
	methods("Scope", map[string]NativeMethod{
		"spawn": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sc := recv.R.(*ScopeObj)
			f := args[0]
			if cl, ok := f.R.(*Callable); ok && f.T == VFn && cl.Kind == CClosure && len(cl.Closure.expr.Params) == 1 {
				inner := f
				cell := new(Value)
				*cell = *recv
				f = nativeClosure("scoped", func(in *Interp, a []Value, w *Ty) Value {
					return in.callValue(inner, []Value{refV(cell, false)}, w, c.pos)
				})
			}
			h := in.spawnThread(f, "", false, true, c.pos)
			sc.handles = append(sc.handles, h)
			return nativeV(h)
		},
	})
	assocFns("Builder", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value { return nativeV(&BuilderObj{}) },
	})
	methods("Builder", map[string]NativeMethod{
		"name": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			b := recv.R.(*BuilderObj)
			b.name, b.named = deref(args[0]).Str(), true
			return *recv
		},
		"stack_size": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return *recv },
		"spawn": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			b := recv.R.(*BuilderObj)
			return okV(nativeV(in.spawnThread(args[0], b.name, b.named, false, c.pos)))
		},
		"spawn_scoped": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			b := recv.R.(*BuilderObj)
			sc := unwrapRefs(args[0]).R.(*ScopeObj)
			h := in.spawnThread(args[1], b.name, b.named, true, c.pos)
			sc.handles = append(sc.handles, h)
			return okV(nativeV(h))
		},
	})
	joinMethods := map[string]NativeMethod{
		"join": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return recv.R.(*JoinHandle).join(in)
		},
		"is_finished": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := recv.R.(*JoinHandle)
			if !h.done {
				in.yieldNow()
			}
			return boolV(h.done)
		},
		"thread": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(&ThreadObj{t: recv.R.(*JoinHandle).t})
		},
	}
	methods("JoinHandle", joinMethods)
	methods("ScopedJoinHandle", joinMethods)
	methods("Thread", map[string]NativeMethod{
		"id": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(&ThreadID{n: recv.R.(*ThreadObj).t.id})
		},
		"name": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			t := recv.R.(*ThreadObj).t
			if !t.named {
				return noneV()
			}
			return someV(strV(t.name))
		},
		"unpark": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			t := recv.R.(*ThreadObj).t
			t.token = true
			in.sch().wakeAll(&t.parkq)
			return unitV
		},
		"clone": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(&ThreadObj{t: recv.R.(*ThreadObj).t})
		},
	})
	methods("PanicBox", map[string]NativeMethod{
		"downcast_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := recv.R.(*PanicBox)
			if in.payloadIs(p.v, c) {
				cell := new(Value)
				*cell = p.v
				return someV(refV(cell, false))
			}
			return noneV()
		},
		"downcast": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := recv.R.(*PanicBox)
			if in.payloadIs(p.v, c) {
				return okV(boxV(p.v))
			}
			return errV2(*recv)
		},
		"is": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(in.payloadIs(recv.R.(*PanicBox).v, c))
		},
	})
	// Box<dyn Error> / Box<dyn Any>: unwrap references and the outer trait-object Box
	// (stopping after a dynAny Box so a boxed Box<T> payload stays intact).
	unbox := func(p *Value) *Value {
		for p.T == VRef {
			p = p.Ref()
		}
		if p.T == VBox {
			b := p.R.(*Box)
			if b.dynAny {
				return &b.V
			}
			for p.T == VBox {
				p = &p.R.(*Box).V
			}
		}
		return p
	}
	universalExtra["downcast_ref"] = func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		if p := unbox(recv); in.payloadIs(*p, c) {
			return someV(refV(p, false))
		}
		return noneV()
	}
	universalExtra["downcast_mut"] = func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		if p := unbox(recv); in.payloadIs(*p, c) {
			return someV(refV(p, true))
		}
		return noneV()
	}
	universalExtra["downcast"] = func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		// `Rc<dyn Any>::downcast` / `Arc::downcast::<T>(arc)` (clap's
		// AnyValue): Ok(the same Rc) when its pointee is a T.
		rv := recv
		for rv.T == VRef {
			rv = rv.Ref()
		}
		if rv.T == VNative {
			if r, ok := rv.R.(*RcPtr); ok {
				if in.payloadIs(*r.derefPlace(), c) {
					return okV(*rv)
				}
				return errV2(*rv)
			}
		}
		if p := unbox(recv); in.payloadIs(*p, c) {
			return okV(boxV(*p))
		}
		return errV2(*recv)
	}
	universalExtra["is"] = func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		return boolV(in.payloadIs(*unbox(recv), c))
	}
	methods("AvailableParallelism", map[string]NativeMethod{
		"get": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(recv.R.(*Parallelism).n)
		},
	})

	freeFns["std::panic::catch_unwind"] = func(in *Interp, args []Value, want *Ty) (res Value) {
		f := args[0]
		if f.T == VStruct && f.Struct().Def.Name == "AssertUnwindSafe" {
			f = f.Struct().F[0]
		}
		depth := in.depth
		tracked, trackLoc, mutPlace, callerMod, callerFr := in.tracked, in.trackLoc, in.mutPlace, in.callerMod, in.callerFr
		defer func() {
			if r := recover(); r != nil {
				e, ok := r.(*RustPanic)
				if !ok {
					panic(r)
				}
				in.depth, in.ctl = depth, ctlNone
				in.tracked, in.trackLoc, in.mutPlace, in.callerMod, in.callerFr = tracked, trackLoc, mutPlace, callerMod, callerFr
				in.g.Stdout.Flush()
				fmt.Fprintf(in.g.Stderr, "thread 'main' panicked at %s:%d:%d:\n%s\nnote: run with `RUST_BACKTRACE=1` environment variable to display a backtrace\n", in.g.file, e.Pos.Line, e.Pos.Col, e.Msg)
				res = errV2(nativeV(&PanicBox{v: panicPayload(e)}))
			}
		}()
		return okV(in.callValue(f, nil, nil, syntax.Pos{}))
	}
	freeFns["std::panic::resume_unwind"] = func(in *Interp, args []Value, want *Ty) Value {
		p := deref(args[0])
		var payload Value
		msg := "Box<dyn Any>"
		if pb, ok := p.R.(*PanicBox); ok && p.T == VNative {
			payload = pb.v
			if isStrLike(payload) {
				msg = payload.Str()
			}
		}
		panic(&RustPanic{Msg: msg, Payload: payload})
	}
	freeFns["std::panic::set_hook"] = func(in *Interp, args []Value, want *Ty) Value { return unitV }
	freeFns["std::panic::take_hook"] = func(in *Interp, args []Value, want *Ty) Value {
		return boxV(nativeClosure("hook", func(in *Interp, a []Value, w *Ty) Value { return unitV }))
	}

	initSync()
	initAtomics()
	initChannels()
}

// Parallelism is the NonZeroUsize returned by available_parallelism.
type Parallelism struct{ n int }

func (*Parallelism) TypeName() string { return "AvailableParallelism" }

func (p *Parallelism) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	in.fmtInt(sb, usizeV(p.n), st)
}

func (p *Parallelism) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	in.fmtInt(sb, usizeV(p.n), st)
}

// payloadIs checks a panic payload or Box<dyn Any> value against the turbofish
// type of downcast_*.
func (in *Interp) payloadIs(pv Value, c *callCtx) bool {
	var t *Ty
	if c.turbo != nil && len(c.turbo.Args) > 0 && c.turbo.Args[0].Type != nil {
		t = in.resolveTy(c.turbo.Args[0].Type, c.fr)
	} else if c.want.known() && c.want.Def == resultDef && len(c.want.Args) > 0 {
		// `let got: Rc<Vec<u8>> = r.downcast().unwrap()`: the wanted
		// `Result<Rc<T>, _>` names T.
		if ok := c.want.arg(0); ok.known() && len(ok.Args) == 1 {
			t = ok.arg(0)
		}
	}
	if !t.known() {
		return false
	}
	if t.Def == refDef {
		inner := t.arg(0)
		return inner.known() && inner.Def == strDef && pv.T == VStr
	}
	if t.Def == stringDef {
		return pv.T == VString
	}
	if typeDefOf(pv) != t.Def {
		return false
	}
	vt := in.valueTy(pv)
	if isTypeIdConcrete(vt) && isTypeIdConcrete(t) {
		return typeIdName(vt) == typeIdName(t)
	}
	return true
}

func isTypeIdConcrete(t *Ty) bool {
	if t == nil {
		return false
	}
	switch t.K {
	case TyInfer, TyParam:
		return false
	case TyDyn:
		for _, a := range t.Args {
			if !isTypeIdConcrete(a) {
				return false
			}
		}
		for _, a := range t.TraitArgs {
			if !isTypeIdConcrete(a) {
				return false
			}
		}
		for _, a := range t.Assoc {
			if !isTypeIdConcrete(a) {
				return false
			}
		}
		return true
	case TyDef:
		for _, a := range t.Args {
			if !isTypeIdConcrete(a) {
				return false
			}
		}
		for _, a := range t.Assoc {
			if !isTypeIdConcrete(a) {
				return false
			}
		}
		return true
	}
	return true
}

// ---------------------------------------------------------------------------
// Closure ownership for `move` closures

var closureNames sync.Map // *syntax.ClosureExpr -> map[string]bool

// closureWords returns every identifier-like word mentioned in a closure
// (a conservative over-approximation of the variables it uses).
func closureWords(e *syntax.ClosureExpr) map[string]bool {
	if v, ok := closureNames.Load(e); ok {
		return v.(map[string]bool)
	}
	words := map[string]bool{}
	seen := map[uintptr]bool{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.String:
			addWords(words, v.String())
		case reflect.Pointer:
			if v.IsNil() {
				return
			}
			p := v.Pointer()
			if seen[p] {
				return
			}
			seen[p] = true
			walk(v.Elem())
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				walk(v.Field(i))
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		case reflect.Map:
			it := v.MapRange()
			for it.Next() {
				walk(it.Value())
			}
		}
	}
	walk(reflect.ValueOf(e.Body))
	closureNames.Store(e, words)
	return words
}

func addWords(words map[string]bool, s string) {
	start := -1
	for i, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			words[s[start:i]] = true
			start = -1
		}
	}
	if start >= 0 {
		words[s[start:]] = true
	}
}

// moveCaptures settles ownership after a `move` closure copied the frame:
// variables the closure mentions move into it (the originals are marked
// moved); variables it does not mention are not owned by the closure. In
// edition 2021 a variable read only through Copy fields stays with the frame:
// the closure keeps a copy it does not drop.
func (in *Interp) moveCaptures(c *Closure, e *syntax.ClosureExpr, fr *Frame) {
	used := closureWords(e)
	var fieldUses map[string][]string
	if fr.mod != nil && fr.mod.Crate != nil && fr.mod.Crate.Edition >= syntax.Edition2021 {
		fieldUses = syntax.FieldOnlyUses(e.Body)
	}
	seen := map[string]bool{}
	for i := len(fr.vars) - 1; i >= 0; i-- {
		b := fr.vars[i]
		visible := !seen[b.name]
		seen[b.name] = true
		cp := c.captured[i].cell
		if !visible || !used[b.name] {
			// Not mentioned: not the closure's. Marked even when it needs no
			// drop yet, since the copy may share a collection that later
			// holds the closure itself (`fns.push(Box::new(move |x| x * k))`).
			*cp = movedV
			continue
		}
		if !in.needsDrop(*cp, 0) {
			continue
		}
		if copyFieldsOnly(*cp, fieldUses[b.name]) {
			if c.unowned == nil {
				c.unowned = map[*Value]bool{}
			}
			c.unowned[cp] = true
			continue
		}
		*b.cell = movedV
	}
}

var closureRecvCalls sync.Map // *syntax.ClosureExpr -> map[string][]string

// moveConsumedCaptures moves into a non-`move` closure the variables its
// body calls a by-value `self` method on (`b.spawn(|| t.run())` with
// `fn run(self)`, rayon-core's DefaultSpawn): Rust captures those by move,
// so the closure keeps the value after the defining frame ends.
func (in *Interp) moveConsumedCaptures(c *Closure, e *syntax.ClosureExpr, fr *Frame) {
	var calls map[string][]string
	if v, ok := closureRecvCalls.Load(e); ok {
		calls = v.(map[string][]string)
	} else {
		VisitSyntax(e.Body, func(n any) bool {
			if mc, ok := n.(*syntax.MethodCallExpr); ok {
				if pe, ok := mc.Recv.(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
					if calls == nil {
						calls = map[string][]string{}
					}
					nm := pe.Path.Segments[0].Name
					calls[nm] = append(calls[nm], mc.Method)
				}
			}
			return true
		})
		closureRecvCalls.Store(e, calls)
	}
	if len(calls) == 0 {
		return
	}
	seen := map[string]bool{}
	for i := len(c.captured) - 1; i >= 0; i-- {
		b := c.captured[i]
		if seen[b.name] {
			continue
		}
		seen[b.name] = true
		methods := calls[b.name]
		if len(methods) == 0 || b.cell == nil {
			continue
		}
		v := *b.cell
		if (v.T != VStruct && v.T != VEnum) || isCopyValue(v) {
			continue
		}
		for _, name := range methods {
			m := in.tryLookupMethod(v, name)
			if m == nil || m.fn == nil || m.fn.Item == nil {
				continue
			}
			sp := m.fn.Item.Sig.SelfParam
			if sp == nil || sp.Ref || sp.Type != nil {
				continue
			}
			cell := new(Value)
			*cell = v
			c.captured[i] = binding{name: b.name, mark: b.mark, cell: cell}
			*b.cell = movedV
			break
		}
	}
}

// copyFieldsOnly reports whether the fields of v named by fields (none when
// the closure uses v bare) all hold Copy values.
func copyFieldsOnly(v Value, fields []string) bool {
	if len(fields) == 0 {
		return false
	}
	for _, f := range fields {
		var fv Value
		switch v.T {
		case VStruct:
			s := v.Struct()
			i, ok := s.Def.FieldIdx[f]
			if !ok || i >= len(s.F) {
				return false
			}
			fv = s.F[i]
		case VTuple:
			i, err := strconv.Atoi(f)
			if err != nil || i >= len(v.List().E) {
				return false
			}
			fv = v.List().E[i]
		default:
			return false
		}
		if !isCopyValue(fv) {
			return false
		}
	}
	return true
}

// isCopyValue reports whether v is certainly of a Copy type.
func isCopyValue(v Value) bool {
	switch v.T {
	case VUnit, VBool, VChar, VInt, VFloat, VStr, VPtr:
		return true
	case VRef:
		return v.K != 1
	case VStruct:
		return v.Struct().Def.Derives["Copy"]
	case VEnum:
		return v.Enum().Def.Derives["Copy"]
	case VTuple, VArray:
		for _, x := range v.List().E {
			if !isCopyValue(x) {
				return false
			}
		}
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Mutex / RwLock / Condvar / Barrier / Once
//
// Guards count as holding the lock only once bound to a variable (their
// needsDrop hook is what the binding's drop registration calls), and stop
// holding it when dropped; temporaries never block anyone. A thread that
// panics releases (and poisons) the locks its named guards were holding.

// MutexObj is Mutex<T>.
type MutexObj struct {
	val      Value
	owner    *gthread
	poisoned bool
	q        waitq
}

func (*MutexObj) TypeName() string { return "Mutex" }

func (m *MutexObj) needsDrop(in *Interp, depth int) bool { return in.needsDrop(m.val, depth+1) }
func (m *MutexObj) drop(in *Interp)                      { in.dropValue(m.val) }

func (m *MutexObj) coerceElems(in *Interp, t *Ty) {
	if t.known() && len(t.Args) > 0 {
		m.val = in.coerce(m.val, t.Args[0])
	}
}

func (m *MutexObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("Mutex")
	f := &Formatter{buf: sb, st: *st}
	d := &DebugStruct{dbgBase{f: f}}
	if m.owner != nil {
		d.field(in, "data", nativeV(&Arguments{S: "<locked>"}), pos)
	} else {
		d.field(in, "data", m.val, pos)
	}
	d.field(in, "poisoned", boolV(m.poisoned), pos)
	d.finish(true)
}

// MutexGuard is MutexGuard<T>.
type MutexGuard struct {
	m     *MutexObj
	s     *sched
	owner *gthread
	state uint8 // 0 fresh, 1 holding, 2 released
}

func (*MutexGuard) TypeName() string { return "MutexGuard" }

func (g *MutexGuard) derefPlace() *Value { return &g.m.val }

// A guard is born as a statement temporary (state 0, lock held) and becomes
// bound (state 1) when a binding claims it during needsDrop; temporaries are
// released by sweep when their statement ends.
func (g *MutexGuard) needsDrop(in *Interp, depth int) bool {
	if g.state == 0 && in.claiming {
		g.state = 1
	}
	return g.state != 2
}

func (g *MutexGuard) sweep() {
	if g.state == 0 {
		g.release()
	}
}

func (g *MutexGuard) release() {
	if g.state != 2 {
		g.m.owner = nil
		unholdGuard(g.owner, g)
		g.s.wakeAll(&g.m.q)
	}
	g.state = 2
}

func (g *MutexGuard) drop(in *Interp) { g.release() }

func (g *MutexGuard) poisonRelease() {
	g.m.poisoned = true
	g.release()
}

func (g *MutexGuard) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	in.debug(sb, g.m.val, st, pos)
}

func (g *MutexGuard) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	return in.valEq(g.m.val, peelPointers(other), pos), true
}

func (g *MutexGuard) cmp(in *Interp, other Value, pos syntax.Pos) (int, bool) {
	return in.valCmp(g.m.val, peelPointers(other), pos)
}

func unholdGuard(t *gthread, g heldGuard) {
	for i, h := range t.held {
		if h == g {
			t.held = append(t.held[:i], t.held[i+1:]...)
			return
		}
	}
}

func asMutexGuard(v Value) *MutexGuard { return unwrapRefs(v).R.(*MutexGuard) }

func (in *Interp) lockMutex(m *MutexObj) *MutexGuard {
	s := in.sch()
	t := s.cur(in)
	for m.owner != nil {
		s.block(t, &m.q, -1, false)
	}
	g := &MutexGuard{m: m, s: s, owner: t}
	m.owner = t
	t.held = append(t.held, g)
	in.tempGuards = append(in.tempGuards, g)
	return g
}

func (in *Interp) poisonErr(guard Value) Value {
	return errV2(in.mkStruct1("sync", "PoisonError", guard))
}

// RwObj is RwLock<T>.
type RwObj struct {
	val      Value
	readers  int
	writer   *gthread
	poisoned bool
	q        waitq
}

func (*RwObj) TypeName() string { return "RwLock" }

func (r *RwObj) needsDrop(in *Interp, depth int) bool { return in.needsDrop(r.val, depth+1) }
func (r *RwObj) drop(in *Interp)                      { in.dropValue(r.val) }

func (r *RwObj) coerceElems(in *Interp, t *Ty) {
	if t.known() && len(t.Args) > 0 {
		r.val = in.coerce(r.val, t.Args[0])
	}
}

func (r *RwObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("RwLock")
	f := &Formatter{buf: sb, st: *st}
	d := &DebugStruct{dbgBase{f: f}}
	if r.writer != nil {
		d.field(in, "data", nativeV(&Arguments{S: "<locked>"}), pos)
	} else {
		d.field(in, "data", r.val, pos)
	}
	d.field(in, "poisoned", boolV(r.poisoned), pos)
	d.finish(true)
}

// RwGuard is RwLockReadGuard<T> / RwLockWriteGuard<T>.
type RwGuard struct {
	rw    *RwObj
	s     *sched
	owner *gthread
	write bool
	state uint8
}

func (g *RwGuard) TypeName() string {
	if g.write {
		return "RwLockWriteGuard"
	}
	return "RwLockReadGuard"
}

func (g *RwGuard) derefPlace() *Value { return &g.rw.val }

func (g *RwGuard) needsDrop(in *Interp, depth int) bool {
	if g.state == 0 && in.claiming {
		g.state = 1
	}
	return g.state != 2
}

func (g *RwGuard) sweep() {
	if g.state == 0 {
		g.release()
	}
}

func (g *RwGuard) release() {
	if g.state != 2 {
		if g.write {
			g.rw.writer = nil
			unholdGuard(g.owner, g)
		} else {
			g.rw.readers--
		}
		g.s.wakeAll(&g.rw.q)
	}
	g.state = 2
}

func (g *RwGuard) drop(in *Interp) { g.release() }

func (g *RwGuard) poisonRelease() {
	g.rw.poisoned = true
	g.release()
}

func (g *RwGuard) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	in.debug(sb, g.rw.val, st, pos)
}

func (g *RwGuard) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	return in.valEq(g.rw.val, peelPointers(other), pos), true
}

func (g *RwGuard) cmp(in *Interp, other Value, pos syntax.Pos) (int, bool) {
	return in.valCmp(g.rw.val, peelPointers(other), pos)
}

// CondvarObj is Condvar.
type CondvarObj struct{ q waitq }

func (*CondvarObj) TypeName() string { return "Condvar" }

func (*CondvarObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("Condvar { .. }")
}

// WaitResult is WaitTimeoutResult / BarrierWaitResult.
type WaitResult struct {
	barrier bool
	flag    bool
}

func (w *WaitResult) TypeName() string {
	if w.barrier {
		return "BarrierWaitResult"
	}
	return "WaitTimeoutResult"
}

func (w *WaitResult) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	if w.barrier {
		fmt.Fprintf(sb, "BarrierWaitResult { is_leader: %v }", w.flag)
	} else {
		fmt.Fprintf(sb, "WaitTimeoutResult(%v)", w.flag)
	}
}

// BarrierObj is Barrier.
type BarrierObj struct {
	n, count, gen int
	q             waitq
}

func (*BarrierObj) TypeName() string { return "Barrier" }

func (*BarrierObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("Barrier { .. }")
}

// OnceFlag is std::sync::Once.
type OnceFlag struct{ done bool }

func (*OnceFlag) TypeName() string { return "Once" }

func (o *OnceFlag) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("Once { .. }")
}

// condWait releases the guard's mutex, waits to be notified (or the timeout
// d >= 0 elapses) and re-acquires the mutex. It reports a timeout.
func (in *Interp) condWait(cv *CondvarObj, g *MutexGuard, d time.Duration) bool {
	s := in.sch()
	t := s.cur(in)
	prev := g.state
	g.release()
	timedOut := s.block(t, &cv.q, d, false)
	for g.m.owner != nil {
		s.block(t, &g.m.q, -1, false)
	}
	g.m.owner = t
	g.owner = t
	t.held = append(t.held, g)
	g.state = prev
	return timedOut
}

func initSync() {
	assocFns("Mutex", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&MutexObj{val: coerceArg(in, args[0], want)})
		},
		"default": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&MutexObj{val: in.defaultFor(want.arg(0), syntax.Pos{})})
		},
		"from": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&MutexObj{val: args[0]})
		},
	})
	methods("Mutex", map[string]NativeMethod{
		"lock": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			m := recv.R.(*MutexObj)
			g := nativeV(in.lockMutex(m))
			if m.poisoned {
				return in.poisonErr(g)
			}
			return okV(g)
		},
		"try_lock": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			m := recv.R.(*MutexObj)
			if m.owner != nil {
				in.yieldNow()
				return errV2(in.mkVariant("sync", "TryLockError", "WouldBlock"))
			}
			g := nativeV(in.lockMutex(m))
			if m.poisoned {
				return errV2(in.mkVariant("sync", "TryLockError", "Poisoned", in.mkStruct1("sync", "PoisonError", g)))
			}
			return okV(g)
		},
		"is_poisoned": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*MutexObj).poisoned)
		},
		"clear_poison": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*MutexObj).poisoned = false
			return unitV
		},
		"into_inner": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			m := recv.R.(*MutexObj)
			if m.poisoned {
				return in.poisonErr(m.val)
			}
			return okV(m.val)
		},
		"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			m := recv.R.(*MutexObj)
			if m.poisoned {
				return in.poisonErr(refV(&m.val, true))
			}
			return okV(refV(&m.val, true))
		},
	})

	assocFns("RwLock", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&RwObj{val: coerceArg(in, args[0], want)})
		},
		"default": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&RwObj{val: in.defaultFor(want.arg(0), syntax.Pos{})})
		},
	})
	rwAcquire := func(in *Interp, r *RwObj, write bool, try bool) (*RwGuard, bool) {
		s := in.sch()
		t := s.cur(in)
		blocked := func() bool { return r.writer != nil || (write && r.readers > 0) }
		if try && blocked() {
			in.yieldNow()
			return nil, false
		}
		for blocked() {
			s.block(t, &r.q, -1, false)
		}
		g := &RwGuard{rw: r, s: s, owner: t, write: write}
		if write {
			r.writer = t
			t.held = append(t.held, g)
		} else {
			r.readers++
		}
		in.tempGuards = append(in.tempGuards, g)
		return g, true
	}
	rwMethod := func(write, try bool) NativeMethod {
		return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r := recv.R.(*RwObj)
			g, ok := rwAcquire(in, r, write, try)
			if !ok {
				return errV2(in.mkVariant("sync", "TryLockError", "WouldBlock"))
			}
			gv := nativeV(g)
			if r.poisoned {
				if try {
					return errV2(in.mkVariant("sync", "TryLockError", "Poisoned", in.mkStruct1("sync", "PoisonError", gv)))
				}
				return in.poisonErr(gv)
			}
			return okV(gv)
		}
	}
	methods("RwLock", map[string]NativeMethod{
		"read":      rwMethod(false, false),
		"write":     rwMethod(true, false),
		"try_read":  rwMethod(false, true),
		"try_write": rwMethod(true, true),
		"is_poisoned": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*RwObj).poisoned)
		},
		"into_inner": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r := recv.R.(*RwObj)
			if r.poisoned {
				return in.poisonErr(r.val)
			}
			return okV(r.val)
		},
		"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r := recv.R.(*RwObj)
			return okV(refV(&r.val, true))
		},
	})

	assocFns("Condvar", map[string]NativeFn{
		"new":     func(in *Interp, args []Value, want *Ty) Value { return nativeV(&CondvarObj{}) },
		"default": func(in *Interp, args []Value, want *Ty) Value { return nativeV(&CondvarObj{}) },
	})
	guardResult := func(in *Interp, gv Value) Value {
		if asMutexGuard(gv).m.poisoned {
			return in.poisonErr(gv)
		}
		return okV(gv)
	}
	methods("Condvar", map[string]NativeMethod{
		"wait": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			in.condWait(recv.R.(*CondvarObj), asMutexGuard(args[0]), -1)
			return guardResult(in, args[0])
		},
		"wait_while": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			cv, g := recv.R.(*CondvarObj), asMutexGuard(args[0])
			for {
				r := in.callValue(args[1], []Value{refV(&g.m.val, true)}, nil, c.pos)
				if !r.Bool() {
					break
				}
				in.condWait(cv, g, -1)
			}
			return guardResult(in, args[0])
		},
		"wait_timeout": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			timedOut := in.condWait(recv.R.(*CondvarObj), asMutexGuard(args[0]), asDuration(args[1]).goDur())
			return okV(tupleV(args[0], nativeV(&WaitResult{flag: timedOut})))
		},
		"wait_timeout_while": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			cv, g := recv.R.(*CondvarObj), asMutexGuard(args[0])
			s := in.sch()
			deadline := s.now() + asDuration(args[1]).goDur()
			timedOut := false
			for {
				r := in.callValue(args[2], []Value{refV(&g.m.val, true)}, nil, c.pos)
				if !r.Bool() {
					break
				}
				rem := deadline - s.now()
				if rem <= 0 {
					timedOut = true
					break
				}
				in.condWait(cv, g, rem)
			}
			return okV(tupleV(args[0], nativeV(&WaitResult{flag: timedOut})))
		},
		"notify_one": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			in.sch().wakeOne(&recv.R.(*CondvarObj).q)
			return unitV
		},
		"notify_all": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			in.sch().wakeAll(&recv.R.(*CondvarObj).q)
			return unitV
		},
	})
	methods("WaitTimeoutResult", map[string]NativeMethod{
		"timed_out": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*WaitResult).flag)
		},
	})
	methods("BarrierWaitResult", map[string]NativeMethod{
		"is_leader": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*WaitResult).flag)
		},
	})

	assocFns("Barrier", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&BarrierObj{n: deref(args[0]).Int()})
		},
	})
	methods("Barrier", map[string]NativeMethod{
		"wait": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			b := recv.R.(*BarrierObj)
			s := in.sch()
			b.count++
			if b.count >= b.n {
				b.count = 0
				b.gen++
				s.wakeAll(&b.q)
				return nativeV(&WaitResult{barrier: true, flag: true})
			}
			gen := b.gen
			t := s.cur(in)
			for b.gen == gen {
				s.block(t, &b.q, -1, false)
			}
			return nativeV(&WaitResult{barrier: true})
		},
	})

	assocFns("Once", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value { return nativeV(&OnceFlag{}) },
	})
	callOnce := func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		o := recv.R.(*OnceFlag)
		if !o.done {
			o.done = true
			in.callValue(args[0], nil, nil, c.pos)
		}
		return unitV
	}
	methods("Once", map[string]NativeMethod{
		"call_once":       callOnce,
		"call_once_force": callOnce,
		"is_completed": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*OnceFlag).done)
		},
	})
}

// ---------------------------------------------------------------------------
// Atomics

// AtomicObj is AtomicUsize, AtomicBool, ...
type AtomicObj struct {
	name string
	k    IntKind
	bool bool
	v    Value
}

func (a *AtomicObj) TypeName() string { return a.name }

func (a *AtomicObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	in.debug(sb, a.v, st, pos)
}

func (a *AtomicObj) conv(v Value) Value {
	v = deref(v)
	if !a.bool && v.T == VInt {
		return castInt(v, a.k)
	}
	return v
}

var atomicKinds = map[string]IntKind{
	"AtomicUsize": Usize, "AtomicIsize": Isize, "AtomicU64": U64, "AtomicI64": I64,
	"AtomicU32": U32, "AtomicI32": I32, "AtomicU16": U16, "AtomicI16": I16,
	"AtomicU8": U8, "AtomicI8": I8,
}

func initAtomics() {
	build := func(name string) {
		k, isInt := atomicKinds[name]
		mk := func(v Value) Value {
			a := &AtomicObj{name: name, k: k, bool: !isInt}
			a.v = a.conv(v)
			return nativeV(a)
		}
		assocFns(name, map[string]NativeFn{
			"new": func(in *Interp, args []Value, want *Ty) Value { return mk(args[0]) },
			"default": func(in *Interp, args []Value, want *Ty) Value {
				if name == "AtomicPtr" {
					return mk(nullPtr())
				}
				if !isInt {
					return mk(boolV(false))
				}
				return mk(truncInt(k, 0))
			},
			"from": func(in *Interp, args []Value, want *Ty) Value { return mk(args[0]) },
		})
		arith := func(op func(a, b uint64) uint64) NativeMethod {
			return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				a := recv.R.(*AtomicObj)
				old := a.v
				arg := a.conv(args[0])
				if a.bool {
					a.v = boolV(op(old.N, arg.N)&1 != 0)
				} else {
					a.v = truncInt(a.k, op(old.N, arg.N))
				}
				return old
			}
		}
		m := map[string]NativeMethod{
			"load": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				in.spinYield()
				return recv.R.(*AtomicObj).v
			},
			"store": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				a := recv.R.(*AtomicObj)
				a.v = a.conv(args[0])
				return unitV
			},
			"swap": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				a := recv.R.(*AtomicObj)
				old := a.v
				a.v = a.conv(args[0])
				return old
			},
			"fetch_add":  arith(func(a, b uint64) uint64 { return a + b }),
			"fetch_sub":  arith(func(a, b uint64) uint64 { return a - b }),
			"fetch_and":  arith(func(a, b uint64) uint64 { return a & b }),
			"fetch_or":   arith(func(a, b uint64) uint64 { return a | b }),
			"fetch_xor":  arith(func(a, b uint64) uint64 { return a ^ b }),
			"fetch_nand": arith(func(a, b uint64) uint64 { return ^(a & b) }),
			"fetch_max": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				a := recv.R.(*AtomicObj)
				old, arg := a.v, a.conv(args[0])
				if in.totalCmp(arg, old, c.pos) > 0 {
					a.v = arg
				}
				return old
			},
			"fetch_min": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				a := recv.R.(*AtomicObj)
				old, arg := a.v, a.conv(args[0])
				if in.totalCmp(arg, old, c.pos) < 0 {
					a.v = arg
				}
				return old
			},
			"fetch_not": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				a := recv.R.(*AtomicObj)
				old := a.v
				a.v = boolV(old.N == 0)
				return old
			},
			"compare_exchange": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				a := recv.R.(*AtomicObj)
				old := a.v
				if in.valEq(old, a.conv(args[0]), c.pos) {
					a.v = a.conv(args[1])
					return okV(old)
				}
				return errV2(old)
			},
			"fetch_update": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				a := recv.R.(*AtomicObj)
				old := a.v
				r := in.callValue(args[2], []Value{old}, nil, c.pos)
				if nv, ok := isSome(r); ok {
					a.v = a.conv(nv)
					return okV(old)
				}
				return errV2(old)
			},
			"into_inner": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				return recv.R.(*AtomicObj).v
			},
			"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				return refV(&recv.R.(*AtomicObj).v, true)
			},
		}
		m["compare_exchange_weak"] = m["compare_exchange"]
		methods(name, m)
	}
	for _, n := range []string{"AtomicUsize", "AtomicIsize", "AtomicU64", "AtomicI64", "AtomicU32", "AtomicI32", "AtomicU16", "AtomicI16", "AtomicU8", "AtomicI8", "AtomicBool", "AtomicPtr"} {
		build(n)
	}
}

// ---------------------------------------------------------------------------
// Channels

type chanState struct {
	queue          []Value
	senders        int
	recvAlive      bool
	cap            int // -1 unbounded, 0 rendezvous
	recvQ, sendQ   waitq
	pushed, popped int
}

// SenderObj is Sender<T> / SyncSender<T>; each clone is its own handle.
type SenderObj struct {
	ch   *chanState
	sync bool
	dead bool
}

func (s *SenderObj) TypeName() string {
	if s.sync {
		return "SyncSender"
	}
	return "Sender"
}

func (s *SenderObj) needsDrop(in *Interp, depth int) bool { return !s.dead }

func (s *SenderObj) drop(in *Interp) {
	if s.dead {
		return
	}
	s.dead = true
	s.ch.senders--
	if s.ch.senders == 0 {
		in.sch().wakeAll(&s.ch.recvQ)
	}
}

func (s *SenderObj) clone(in *Interp, pos syntax.Pos) Value {
	s.ch.senders++
	return nativeV(&SenderObj{ch: s.ch, sync: s.sync})
}

func (s *SenderObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString(s.TypeName() + " { .. }")
}

func (s *SenderObj) send(in *Interp, v Value, try bool) Value {
	ch := s.ch
	sc := in.sch()
	t := sc.cur(in)
	if !ch.recvAlive {
		if try {
			return errV2(in.mkVariant("sync::mpsc", "TrySendError", "Disconnected", v))
		}
		return errV2(in.mkStruct1("sync::mpsc", "SendError", v))
	}
	if ch.cap > 0 {
		for len(ch.queue) >= ch.cap && ch.recvAlive {
			if try {
				return errV2(in.mkVariant("sync::mpsc", "TrySendError", "Full", v))
			}
			sc.block(t, &ch.sendQ, -1, false)
		}
		if !ch.recvAlive {
			return errV2(in.mkStruct1("sync::mpsc", "SendError", v))
		}
	}
	ch.queue = append(ch.queue, v)
	ch.pushed++
	seq := ch.pushed
	sc.wakeAll(&ch.recvQ)
	if ch.cap == 0 && !try {
		for ch.popped < seq && ch.recvAlive {
			sc.block(t, &ch.sendQ, -1, false)
		}
	}
	return okV(unitV)
}

// ReceiverObj is Receiver<T>.
type ReceiverObj struct {
	ch   *chanState
	dead bool
}

func (*ReceiverObj) TypeName() string { return "Receiver" }

func (r *ReceiverObj) needsDrop(in *Interp, depth int) bool { return !r.dead }

func (r *ReceiverObj) drop(in *Interp) {
	if r.dead {
		return
	}
	r.dead = true
	r.ch.recvAlive = false
	in.sch().wakeAll(&r.ch.sendQ)
}

func (*ReceiverObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("Receiver { .. }")
}

func (r *ReceiverObj) intoIter(in *Interp, mode iterMode, pos syntax.Pos) Iter {
	return &funcIter{next: func(in *Interp, want *Ty) (Value, bool) {
		v, st := r.recv(in, -1)
		return v, st == 0
	}}
}

const (
	recvOK = iota
	recvDisconnected
	recvTimeout
)

// recv takes the next message, blocking up to d (d < 0: forever).
func (r *ReceiverObj) recv(in *Interp, d time.Duration) (Value, int) {
	ch := r.ch
	sc := in.sch()
	t := sc.cur(in)
	var deadline time.Duration
	if d >= 0 {
		deadline = sc.now() + d
	}
	for {
		if len(ch.queue) > 0 {
			v := ch.queue[0]
			ch.queue[0] = Value{}
			ch.queue = ch.queue[1:]
			ch.popped++
			sc.wakeAll(&ch.sendQ)
			return v, recvOK
		}
		if ch.senders == 0 {
			return Value{}, recvDisconnected
		}
		timedOut := false
		if d >= 0 {
			rem := deadline - sc.now()
			if rem < 0 {
				return Value{}, recvTimeout
			}
			timedOut = sc.block(t, &ch.recvQ, rem, true)
		} else {
			sc.block(t, &ch.recvQ, -1, true)
		}
		if len(ch.queue) == 0 {
			if t.forceDisc {
				return Value{}, recvDisconnected
			}
			if timedOut {
				return Value{}, recvTimeout
			}
		}
	}
}

func asReceiver(v Value) *ReceiverObj { return unwrapRefs(v).R.(*ReceiverObj) }

func initChannels() {
	mk := func(cap int) Value {
		ch := &chanState{senders: 1, recvAlive: true, cap: cap}
		return tupleV(nativeV(&SenderObj{ch: ch, sync: cap >= 0}), nativeV(&ReceiverObj{ch: ch}))
	}
	freeFns["std::sync::mpsc::channel"] = func(in *Interp, args []Value, want *Ty) Value { return mk(-1) }
	freeFns["std::sync::mpsc::sync_channel"] = func(in *Interp, args []Value, want *Ty) Value {
		return mk(deref(args[0]).Int())
	}
	senderMethods := map[string]NativeMethod{
		"send": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return recv.R.(*SenderObj).send(in, args[0], false)
		},
		"try_send": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return recv.R.(*SenderObj).send(in, args[0], true)
		},
		"clone": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return recv.R.(*SenderObj).clone(in, c.pos)
		},
	}
	methods("Sender", senderMethods)
	methods("SyncSender", senderMethods)
	methods("Receiver", map[string]NativeMethod{
		"recv": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			v, st := recv.R.(*ReceiverObj).recv(in, -1)
			if st != recvOK {
				return errV2(in.mkUnit("sync::mpsc", "RecvError"))
			}
			return okV(v)
		},
		"try_recv": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r := recv.R.(*ReceiverObj)
			if len(r.ch.queue) == 0 {
				if r.ch.senders == 0 {
					return errV2(in.mkVariant("sync::mpsc", "TryRecvError", "Disconnected"))
				}
				in.yieldNow()
				if len(r.ch.queue) == 0 {
					return errV2(in.mkVariant("sync::mpsc", "TryRecvError", "Empty"))
				}
			}
			v, _ := r.recv(in, 0)
			return okV(v)
		},
		"recv_timeout": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			v, st := recv.R.(*ReceiverObj).recv(in, asDuration(args[0]).goDur())
			switch st {
			case recvDisconnected:
				return errV2(in.mkVariant("sync::mpsc", "RecvTimeoutError", "Disconnected"))
			case recvTimeout:
				return errV2(in.mkVariant("sync::mpsc", "RecvTimeoutError", "Timeout"))
			}
			return okV(v)
		},
		"iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(recv.R.(*ReceiverObj).intoIter(in, iterValue, c.pos))
		},
		"try_iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r := recv.R.(*ReceiverObj)
			return iterV(&funcIter{next: func(in *Interp, want *Ty) (Value, bool) {
				if len(r.ch.queue) == 0 {
					return Value{}, false
				}
				v, _ := r.recv(in, 0)
				return v, true
			}})
		},
	})
}
