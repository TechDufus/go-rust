package interp

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"

	"github.com/TechDufus/go-rust/syntax"
)

type ctlKind uint8

const (
	ctlNone ctlKind = iota
	ctlBreak
	ctlContinue
	ctlReturn
)

// RustPanic is a Rust-level panic propagating through the interpreter.
type RustPanic struct {
	Msg     string
	Pos     syntax.Pos
	Payload Value
	// Explicit is set for a panic raised by `panic!` itself (never by a
	// limitation of gorust's evaluator).
	Explicit bool
	// ConstUB is set for genuine Rust undefined behavior or panic detected
	// during const evaluation (reported as E0080 by `gorust check`).
	ConstUB bool
}

func (p *RustPanic) Error() string { return p.Msg }

// ExitError requests process exit with a status code (std::process::exit).
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// CompileError is a static error detected before or during execution that
// rustc would have reported at compile time.
type CompileError struct {
	Pos syntax.Pos
	Msg string
	// Fatal errors (the macro recursion limit) stop the whole check, as
	// rustc aborts expansion; guards must not swallow them.
	Fatal bool
	// Code is rustc's error code when the error certainly has one ("" else).
	Code string
	// NoCode marks an error rustc certainly reports without a code (the
	// checker then prints none, instead of its placeholder E0000).
	NoCode bool
	// Opaque marks an expansion gorust does not model (inline assembly):
	// the checker treats the call as one it cannot see into, reporting
	// nothing; running the program fails with Msg.
	Opaque bool
}

// methodWantsMut reports whether a call of method name certainly takes
// `&mut self`, decided before the receiver is evaluated: every method of
// that name, user or std, takes `&mut self` (a user `fn len(&mut self)`
// does not make `Vec::len` mutable), or no user method has the name and
// the std method does. The receiver then resolves user Deref/Index
// through deref_mut/index_mut, as rustc does.
func (in *Interp) methodWantsMut(name string) bool {
	mask := in.g.recvMut[name]
	user, std := mask&3, mask>>2&3
	switch user {
	case 1:
		return std&2 == 0 && !stdNonMutNatives()[name]
	case 0:
		return mutatingNatives[name]
	}
	return false
}

// stdNonMutNatives is the set of runtime-provided method names that do not
// take `&mut self`.
var stdNonMutNatives = sync.OnceValue(func() map[string]bool {
	set := map[string]bool{}
	for _, tbl := range methodTables {
		for name := range tbl {
			if !mutatingNatives[name] {
				set[name] = true
			}
		}
	}
	for name := range universalTable {
		if !mutatingNatives[name] {
			set[name] = true
		}
	}
	return set
})

func (e *CompileError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("error[%s]: %s (at %s)", e.Code, e.Msg, e.Pos)
	}
	return fmt.Sprintf("error: %s (at %s)", e.Msg, e.Pos)
}

// noteUserMethod records a method name some impl (or implemented trait)
// of the user crate provides; checks of std receivers leave such names
// alone, since a user trait may implement them for std types.
func (g *Global) noteUserMethod(name string) {
	if g.userMethods == nil {
		g.userMethods = map[string]bool{}
	}
	g.userMethods[name] = true
}

// Global holds state shared by all threads of a running program.
type Global struct {
	// uses lists the user crate's imports (checked statically).
	uses []useRecord
	// exprTypes holds the static checker's inferred types of user-crate
	// expressions, a hint where a runtime value carries none (`None.map(f)
	// .unwrap_or_default()` with T fixed by f's result).
	exprTypes map[syntax.Expr]*Ty
	// emptyUses are `use a::b::{};` trees (checked only for a::b naming a
	// module).
	emptyUses []useRecord
	// deferring delays item macros not yet defined during crate collection.
	deferring        bool
	deferred         []deferredMacro
	inMacroExpand    int
	std              *Crate
	main             *Crate
	externSpecs      []ExternCrateSpec
	externs          map[string]*Crate
	procMacroSpecs   []ProcMacroSpec
	procMacroDerives map[string]*ProcMacroSpec
	procMacroAttrs   map[string]*ProcMacroSpec
	procMacroHelpers map[string]bool
	procMacroCache   map[string]string
	fileSources      map[string]string
	itemSources      map[syntax.Item]string
	file             string
	// modBase holds the directory of the file an `include!` read, for the
	// out-of-line modules it declares (resolved next to that file).
	modBase     map[*syntax.ModItem]string
	includeBase map[*syntax.MacroCall]string
	// cfgOffMods are out-of-line modules whose file is configured away by
	// an inner `#![cfg(..)]`: they do not exist.
	cfgOffMods map[*syntax.ModItem]bool
	// expandSelf is the self type of the frame a builtin macro is being
	// expanded in (`offset_of!(Self, f)`).
	expandSelf *Ty
	src        string         // source of the user program (for lints)
	edition    syntax.Edition // of the user program
	Stdout     *bufio.Writer
	Stderr     io.Writer
	Stdin      *bufio.Reader
	Args       []string
	gil        sync.Mutex
	nextMark   uint32
	// markMacro maps an expansion mark to the macro_rules definition that
	// produced it (for definition-site name resolution).
	markMacro map[uint32]*MacroDef
	// invalidMacros are the macro_rules! definitions the checker rejected
	// (an invalid matcher): rustc does not expand their invocations.
	invalidMacros map[*syntax.MacroRulesItem]bool
	// usedMacroRules records, per macro_rules! item, which rule indices matched.
	usedMacroRules map[*syntax.MacroRulesItem]map[int]bool
	// markParent links a mark given to a token that already carried one
	// (a macro defined by another macro's expansion) to that earlier mark;
	// markPairs interns those composite marks.
	markParent map[uint32]uint32
	// markDepth is the macro-expansion nesting depth of each mark
	// (rustc's recursion limit is 128, or `#![recursion_limit = "N"]`).
	markDepth      map[uint32]int
	recursionLimit int
	eagerDepth     int
	// recvMut records, per user method name, whether its impls take
	// `&mut self` (1), another receiver (2), or both (3).
	recvMut map[string]uint8
	// userMethods are the method names the user crate's impls provide.
	userMethods map[string]bool
	markPairs   map[[2]uint32]uint32
	// exports maps #[no_mangle]/#[export_name] symbols to their functions.
	exports map[string]*FnDef
	// implBodies are function bodies declaring impls, registered at load.
	implBodies []fnBody
	// armAlts caches guarded match arms' or-pattern expansions.
	armAlts map[*syntax.MatchArm][]syntax.Pat

	pathCache  map[resolveKey]any
	identCache map[*syntax.IdentPat]any
	// byteLits interns byte string literals: equal literals are one
	// static allocation, as rustc promotes them.
	byteLits map[string]*Value
	// promoted interns `&<suffixed scalar literal>`: rustc promotes these
	// to constants, and equal constants share one address.
	promoted   map[[3]uint64]*Value
	blockMods  map[*syntax.BlockExpr]*Module
	macroCache map[*syntax.MacroCall]any
	macroGates []syntax.Gate
	tyCache    map[syntax.Type]*Ty
	statics    map[*ConstDef]*Value
	// recoverParse (set by Check) parses the user file with syntax error
	// recovery; syntaxErrs counts the errors recovered from.
	crateType         string // optional CLI --crate-type override ("bin", "lib", ...)
	crateNameOverride string // root crate name from cargo (else the file stem)
	cfgFlags          syntax.CfgFlags
	recoverParse      bool
	recoverItemMacros bool
	syntaxErrs        int
	loadErrs          []CheckError
	anyDrop           bool
	extended          map[syntax.Expr]*syntax.LetStmt // `&temp` operands (and `&temp().f` bases) whose temporaries outlive their statement, by the let they extend into
	extScanned        map[*syntax.LetStmt]bool
	mem               memState

	prelude       *Module
	iteratorTrait *TraitDef
	blanketImpls  []*Impl
	// userImpls lists the user crate's trait impls (for coherence checks).
	userImpls   []*Impl
	loadingRoot *Module
	threads     sync.WaitGroup
}

// Interp is the per-thread interpreter state.
type Interp struct {
	g      *Global
	ctl    ctlKind
	label  string
	ctlVal Value
	depth  int
	// stepBudget limits loop iterations while the checker evaluates
	// constants (0: unlimited); see step.
	stepBudget int
	// tyArgs holds the explicit generic arguments (turbofish) of the native
	// function being called, e.g. T in `size_of::<T>()` / `TypeId::of::<T>()`.
	tyArgs []*Ty
	// curLet is the let statement whose initializer is being evaluated
	// (its temporary-extension marks apply).
	curLet *syntax.LetStmt
	moves  []moveRec // by-move pattern bindings pending commit (see commitMoves)
	// Lock guards created by the current statement that no binding owns yet
	// (see tempGuard); claiming is set while a binding takes ownership.
	tempGuards []tempGuard
	claiming   bool
	// #[track_caller]: tracked is set while the current function is tracked;
	// trackLoc is then the location its (untracked) caller called from.
	tracked  bool
	trackLoc syntax.Pos
	// callPos is the call site of the native function being called.
	callPos syntax.Pos
	// constStack tracks constants currently under evaluation for E0391 cycle detection.
	constStack []any
	constCycle []any
	// turbo holds the resolved turbofish arguments of the native free
	// function being called (see takeTurbo).
	turbo []*Ty
	// trackPlaceLoc records parent-allocation byte offsets for field/index
	// places taken by `&` / `addr_of!`.
	trackPlaceLoc bool
	// expected type of the field expression at fieldWantPos (union reads)
	fieldWant    *Ty
	fieldWantPos syntax.Pos
	// mutPlace is set while evaluating a place that is borrowed or written
	// mutably; user Deref/Index then dispatch to DerefMut/IndexMut.
	mutPlace bool
	// callerMod is the module of the method call being resolved (privacy).
	callerMod *Module
	// callerFr is the frame of the method call being resolved (generic
	// bounds select among multidispatch impls).
	callerFr *Frame
	// dynArgs holds the trait arguments of the `dyn Tr<..>` receiver of the
	// method call being looked up (MethodCallExpr.DynArgs), which pick among
	// impls of Tr with different arguments.
	dynArgs []*Ty
	// methodWant is the wanted result type of the method call being looked
	// up (nil when unknown); it picks among several impls of one trait.
	methodWant *Ty
	// methodArgTys are the checker's types of the arguments of the method
	// call being looked up (nil entries unknown); they pick among several
	// impls of one generic trait for the same self type.
	methodArgTys []*Ty
	// cloneKeepsRef is set while looking up a `clone` wanted as a reference
	// type: the receiver reference is copied (see findMethodPlace).
	cloneKeepsRef bool
	// Const-check evaluation state (active only during `gorust check` CTFE).
	constCheck    bool
	constInStatic bool
	refPlace      bool // true while evaluating operand of `&`/`&mut` (address projection, not read/write)
	constCallPos  syntax.Pos
	initStatic    *ConstDef
	staticCells   map[*Value]*ConstDef
	externCells   map[*Value]string
	freedCells    map[*Value]bool
	// co is the async body this interpreter runs (nil outside one).
	co *coroutine
}

// matchHasRefMut reports whether any arm binds the scrutinee by `ref mut`.
func matchHasRefMut(e *syntax.MatchExpr) bool {
	for i := range e.Arms {
		if patHasRefMut(e.Arms[i].Pat) {
			return true
		}
	}
	return false
}

type binding struct {
	name string
	mark uint32
	cell *Value
}

// Frame is a function activation.
type Frame struct {
	vars []binding
	// modMark is len(vars) when the current block module was entered:
	// items of that block shadow locals bound before it.
	modMark int
	mod     *Module
	fn      *FnDef
	impl    *Impl
	selfTy  *Ty
	tyEnv   map[string]*Ty
	retTy   *Ty
	// lazy generic binding sources
	args []Value
	want *Ty
	// lazyFr is a closure's defining frame: its arguments bind generic
	// parameters still unbound when the closure runs.
	lazyFr *Frame
	drops  []dropEntry
	temps  []*Value
	ext    []dropEntry // extended temporaries awaiting the `let` that owns them (see flushExt)
	// once holds the cells of bindings declared as FnOnce (`f: impl FnOnce()`,
	// `F: FnOnce`, `Box<dyn FnOnce()>`): calling one consumes it.
	once map[*Value]bool
}

func (in *Interp) panicf(pos syntax.Pos, format string, args ...any) {
	panic(&RustPanic{Msg: fmt.Sprintf(format, args...), Pos: in.callerPos(pos)})
}

func (in *Interp) constUB(pos syntax.Pos, format string, args ...any) {
	if in.constCheck && in.depth > 0 && in.constCallPos.Line != 0 {
		pos = in.constCallPos
	} else if pos.Line == 0 {
		pos = in.callPos
	}
	panic(&RustPanic{Msg: fmt.Sprintf(format, args...), Pos: in.callerPos(pos), ConstUB: true})
}

// constValUB reports a const-value validation error (invalid bool/char/null-ref/
// vtable/slice), which rustc attributes to the const/static item itself.
func (in *Interp) constValUB(format string, args ...any) {
	var pos syntax.Pos
	if in.constCheck && in.depth > 0 && in.constCallPos.Line != 0 {
		pos = in.constCallPos
	}
	panic(&RustPanic{Msg: fmt.Sprintf(format, args...), Pos: pos, ConstUB: true})
}

// isUninhabitedTy reports whether t is certainly an uninhabited type (`!`,
// zero-variant enum, struct/tuple/non-empty array containing one, etc.).
func (in *Interp) isUninhabitedTy(t *Ty, depth int) bool {
	if t == nil || depth > 12 {
		return false
	}
	if t.K == TyNever {
		return true
	}
	if !t.known() {
		return false
	}
	d := t.Def
	switch {
	case d == tupleDef:
		for _, a := range t.Args {
			if in.isUninhabitedTy(a, depth+1) {
				return true
			}
		}
		return false
	case d == arrayDef:
		return t.Len > 0 && in.isUninhabitedTy(t.arg(0), depth+1)
	case d.Kind == TDEnum:
		if len(d.Variants) == 0 {
			return true
		}
		for _, v := range d.Variants {
			vUninhab := false
			for _, ft := range in.adtFieldTys(d, v.Fields, t) {
				if in.isUninhabitedTy(ft, depth+1) {
					vUninhab = true
					break
				}
			}
			if !vUninhab {
				return false
			}
		}
		return true
	case d.Kind == TDStruct:
		for _, ft := range in.adtFieldTys(d, d.Fields, t) {
			if in.isUninhabitedTy(ft, depth+1) {
				return true
			}
		}
		return false
	case d.Kind == TDNative:
		switch d.Name {
		case "ManuallyDrop", "UnsafeCell", "Cell":
			return in.isUninhabitedTy(t.arg(0), depth+1)
		}
	}
	return false
}

// callerPos is the location a panic or Location::caller() reports at pos:
// inside a #[track_caller] function, the tracked call site.
func (in *Interp) callerPos(pos syntax.Pos) syntax.Pos {
	if in.tracked {
		return in.trackLoc
	}
	return pos
}

func fail(pos syntax.Pos, format string, args ...any) {
	panic(&CompileError{Pos: pos, Msg: fmt.Sprintf(format, args...)})
}

// failCode is fail for an error rustc reports with the given code.
func failCode(pos syntax.Pos, code, format string, args ...any) {
	panic(&CompileError{Pos: pos, Code: code, Msg: fmt.Sprintf(format, args...)})
}

// failNoCode is fail for an error rustc reports without a code.
func failNoCode(pos syntax.Pos, format string, args ...any) {
	panic(&CompileError{Pos: pos, NoCode: true, Msg: fmt.Sprintf(format, args...)})
}

// Run loads and executes a Rust program of the given edition, returning
// the process exit code.
func Run(file string, src string, ed syntax.Edition, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return RunWithCfg(file, src, ed, nil, args, stdin, stdout, stderr)
}

// RunWithCfg is like Run with optional user-supplied `--cfg` predicates
// (e.g. `foo`, `feature="std"`).
func RunWithCfg(file string, src string, ed syntax.Edition, cfgs []string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return RunWithOptions(file, src, ed, CheckOptions{Cfg: cfgs}, args, stdin, stdout, stderr)
}

// RunWithOptions runs a Rust program with configurable `--cfg` flags and `--extern` crates.
func RunWithOptions(file string, src string, ed syntax.Edition, opts CheckOptions, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cfgFlags, err := syntax.ParseCfgSpecs(opts.Cfg)
	if err != nil {
		fmt.Fprintf(stderr, "error: invalid --cfg: %v\n", err)
		return 1
	}
	runMu.Lock()
	if os.Getenv("GOGC") == "" {
		// Interpreted values are small and short-lived; trade memory for
		// fewer collections.
		defer debug.SetGCPercent(debug.SetGCPercent(400))
	}
	defer runMu.Unlock()
	defer syntax.SetCfgFlags(cfgFlags)()
	in := &Interp{g: newGlobal(file, ed, args, stdin, stdout, stderr)}
	g := in.g
	g.cfgFlags = cfgFlags
	g.externSpecs = opts.Externs
	g.procMacroSpecs = opts.ProcMacros
	defer g.Stdout.Flush()
	g.gil.Lock()
	g.anyDrop = needsDropTracking(src) || len(opts.Externs) > 0
	code := in.protect(func() int {
		crate, f, code := in.loadProgram(file, src)
		if crate == nil {
			return code
		}
		// Like rustc, a program with compile errors does not run.
		if errs := in.checkCrate(crate, f); len(errs) > 0 {
			for _, e := range errs {
				fmt.Fprintln(stderr, e)
			}
			return 1
		}
		mainFn, ok := crate.Root.Values["main"].(*FnDef)
		if !ok {
			fmt.Fprintf(stderr, "error[E0601]: `main` function not found in crate\n")
			return 1
		}
		ret := in.callFn(&Callable{Kind: CUser, Fn: mainFn}, nil, nil, syntax.Pos{})
		// main may return Result<(), E> or ExitCode.
		if ret.T == VEnum && ret.Enum().Def == resultDef {
			if ret.Enum().V == 1 {
				g.Stdout.Flush()
				fmt.Fprintf(stderr, "Error: %s\n", in.debugString(ret.Enum().F[0]))
				return 1
			}
			ret = ret.Enum().F[0]
		}
		if ec, ok := ret.R.(*ExitCode); ok && ret.T == VNative {
			return ec.Code
		}
		return 0
	})
	g.shutdownThreads()
	g.gil.Unlock()
	return code
}

// newGlobal makes the per-run state of a program.
func newGlobal(file string, ed syntax.Edition, args []string, stdin io.Reader, stdout, stderr io.Writer) *Global {
	if ed == 0 {
		ed = syntax.Edition2021
	}
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	return &Global{
		file:       file,
		edition:    ed,
		Stdout:     bufio.NewWriterSize(stdout, 64*1024),
		Stderr:     stderr,
		Stdin:      bufio.NewReader(stdin),
		Args:       append([]string{file}, args...),
		pathCache:  map[resolveKey]any{},
		identCache: map[*syntax.IdentPat]any{},
		blockMods:  map[*syntax.BlockExpr]*Module{},
		macroCache: map[*syntax.MacroCall]any{},
		tyCache:    map[syntax.Type]*Ty{},
		statics:    map[*ConstDef]*Value{},
	}
}

// loadProgram loads the runtime and the user crate. On failure it prints
// the error and returns a nil crate with the exit status.
func (in *Interp) loadProgram(file, src string) (*Crate, *syntax.File, int) {
	stderr := in.g.Stderr
	if err := in.loadStd(); err != nil {
		fmt.Fprintf(stderr, "internal error loading runtime: %v\n", err)
		return nil, nil, 3
	}
	if in.g.fileSources == nil {
		in.g.fileSources = map[string]string{}
	}
	in.g.fileSources[file] = src
	if len(in.g.procMacroSpecs) > 0 {
		in.registerProcMacros(in.g.procMacroSpecs)
	}
	if len(in.g.externSpecs) > 0 {
		if in.g.externs == nil {
			in.g.externs = map[string]*Crate{}
		}
		savedCfg := in.g.cfgFlags
		for _, spec := range in.g.externSpecs {
			if spec.Name == "" || spec.Path == "" {
				continue
			}
			extSrc, err := os.ReadFile(spec.Path)
			if err != nil {
				fmt.Fprintf(stderr, "error: cannot read extern crate `%s` (%s): %v\n", spec.Name, spec.Path, err)
				return nil, nil, 1
			}
			extEd := spec.Edition
			if extEd == 0 {
				extEd = in.g.edition
			}
			if len(spec.Cfg) > 0 {
				extCfg, err := syntax.ParseCfgSpecs(spec.Cfg)
				if err != nil {
					fmt.Fprintf(stderr, "error: invalid --cfg for extern crate `%s`: %v\n", spec.Name, err)
					return nil, nil, 1
				}
				in.g.cfgFlags = extCfg
			} else {
				in.g.cfgFlags = savedCfg
			}
			savedEd := in.g.edition
			in.g.edition = extEd
			restoreCfg := syntax.SetCfgFlags(in.g.cfgFlags)
			ef, err := syntax.ParseFile(spec.Path, string(extSrc), extEd)
			if err != nil {
				restoreCfg()
				in.g.edition = savedEd
				in.g.cfgFlags = savedCfg
				printSyntaxError(stderr, err)
				return nil, nil, 1
			}
			extCrate, err := in.loadCrateWithEnvs(spec.Name, ef, spec.Path, spec.Envs)
			restoreCfg()
			in.g.edition = savedEd
			in.g.cfgFlags = savedCfg
			if err != nil {
				if _, ok := err.(*CompileError); ok {
					fmt.Fprintln(stderr, err)
				} else {
					fmt.Fprintf(stderr, "error: %v\n", err)
				}
				return nil, nil, 1
			}
			in.g.externs[spec.Name] = extCrate
		}
		in.g.cfgFlags = savedCfg
	}
	crateName = strings.ReplaceAll(strings.TrimSuffix(filepath.Base(file), ".rs"), "-", "_")
	if in.g.crateNameOverride != "" {
		crateName = in.g.crateNameOverride
	}
	var f *syntax.File
	var err error
	if in.g.recoverParse {
		var errs []*syntax.Error
		f, errs, err = syntax.ParseFileRecover(file, src, in.g.edition)
		for _, se := range errs {
			printSyntaxError(stderr, se)
		}
		in.g.syntaxErrs = len(errs)
	} else {
		f, err = syntax.ParseFile(file, src, in.g.edition)
	}
	if err != nil {
		printSyntaxError(stderr, err)
		return nil, nil, 1
	}
	crate, err := in.loadCrate("main", f, file)
	if err != nil {
		if _, ok := err.(*CompileError); ok {
			fmt.Fprintln(stderr, err) // already prefixed with "error: "
		} else {
			fmt.Fprintf(stderr, "error: %v\n", err)
		}
		if in.g.recoverParse && f != nil {
			for _, e := range in.postLoadAbortErrors(f) {
				fmt.Fprintln(stderr, e)
			}
		}
		return nil, nil, 1
	}
	in.g.main = crate
	in.g.src = src
	return crate, f, 0
}

// printSyntaxError prints a lexer or parser error, with rustc's code when
// it has one.
func printSyntaxError(w io.Writer, err error) {
	if se, ok := err.(*syntax.Error); ok && se.Code != "" {
		fmt.Fprintf(w, "error[%s]: %v\n", se.Code, err)
	} else {
		fmt.Fprintf(w, "error: %v\n", err)
	}
}

// protect runs fn, translating Rust panics and exits into exit codes.
func (in *Interp) protect(fn func() int) (code int) {
	defer func() {
		if r := recover(); r != nil {
			in.g.Stdout.Flush()
			switch e := r.(type) {
			case *RustPanic:
				fmt.Fprintf(in.g.Stderr, "\nthread 'main' panicked at %s:%d:%d:\n%s\nnote: run with `RUST_BACKTRACE=1` environment variable to display a backtrace\n", in.g.file, e.Pos.Line, e.Pos.Col, e.Msg)
				code = 101
			case *ExitError:
				code = e.Code
			case *CompileError:
				fmt.Fprintf(in.g.Stderr, "%v\n", e)
				code = 1
			default:
				panic(r)
			}
		}
	}()
	return fn()
}

// ---------------------------------------------------------------------------
// Variables

// lookupVar finds the local `name` as written with hygiene mark `mark`.
func (in *Interp) lookupVar(fr *Frame, name string, mark uint32) *Value {
	for i := len(fr.vars) - 1; i >= 0; i-- {
		b := &fr.vars[i]
		if b.name == name && b.mark == mark {
			if i < fr.modMark && fr.mod.isBlock {
				if _, ok := fr.mod.Values[name]; ok {
					return nil // `let f = 1; { fn f() {} f(); }`
				}
			}
			return b.cell
		}
	}
	if mark != 0 {
		// Identifiers from a macro body refer to the bindings visible at
		// the macro definition site, written with the mark the tokens had
		// there: a block-local macro_rules! does not see bindings
		// introduced after it, and a macro defined by another macro's
		// expansion sees that expansion's bindings.
		lim := len(fr.vars)
		for mark != 0 {
			if md := in.g.markMacro[mark]; md != nil && md.defFr == fr && md.defN < lim {
				lim = md.defN
			}
			mark = in.g.markParent[mark]
			for i := lim - 1; i >= 0; i-- {
				if b := &fr.vars[i]; b.name == name && b.mark == mark {
					return b.cell
				}
			}
		}
	}
	return nil
}

func (fr *Frame) bind(name string, mark uint32, v Value) *Value {
	cell := new(Value)
	*cell = v
	fr.vars = append(fr.vars, binding{name: name, mark: mark, cell: cell})
	return cell
}

func (fr *Frame) bindCell(name string, mark uint32, cell *Value) {
	fr.vars = append(fr.vars, binding{name: name, mark: mark, cell: cell})
}

// markOnce records cell as an FnOnce binding (see Frame.once).
func (fr *Frame) markOnce(cell *Value) {
	if cell == nil {
		return
	}
	if fr.once == nil {
		fr.once = map[*Value]bool{}
	}
	fr.once[cell] = true
}

// fnOnceType reports whether a binding declared with type t is called by
// value: `impl FnOnce(..)`, `Box<dyn FnOnce(..)>`, or a type parameter of g
// bounded by FnOnce.
func fnOnceType(t syntax.Type, g *syntax.Generics) bool {
	isOnce := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "FnOnce" {
				return true
			}
		}
		return false
	}
	switch x := t.(type) {
	case *syntax.ImplTraitType:
		return isOnce(x.Bounds)
	case *syntax.PathType:
		if x.Path == nil || len(x.Path.Segments) == 0 {
			return false
		}
		last := x.Path.Segments[len(x.Path.Segments)-1]
		if last.Name == "Box" && last.Args != nil && len(last.Args.Args) == 1 {
			if dt, ok := last.Args.Args[0].Type.(*syntax.DynTraitType); ok {
				return isOnce(dt.Bounds)
			}
		}
		if g != nil && len(x.Path.Segments) == 1 && last.Args == nil {
			for _, gp := range g.Params {
				if gp.Kind == syntax.TypeParam && gp.Name == last.Name && isOnce(gp.Bounds) {
					return true
				}
			}
			for _, wp := range g.Where {
				if pt, ok := wp.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == last.Name && isOnce(wp.Bounds) {
					return true
				}
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Blocks and statements

func (in *Interp) evalBlock(b *syntax.BlockExpr, fr *Frame, want *Ty) Value {
	mark := len(fr.vars)
	dmark := len(fr.drops)
	savedMod := fr.mod
	savedMark := fr.modMark
	if m := in.blockModule(b, fr); m != nil {
		fr.mod = m
		fr.modMark = mark
	}
	v := in.evalStmts(b.Stmts, fr, want)
	fr.mod, fr.modMark = savedMod, savedMark
	// Temporaries of the tail expression outlive the block's locals: they
	// belong to the enclosing statement (or function/loop/arm body).
	if len(fr.drops) > dmark {
		in.runDrops(fr, dmark)
	}
	clear(fr.vars[mark:])
	fr.vars = fr.vars[:mark]
	if b.Label != "" && in.ctl == ctlBreak && in.label == b.Label {
		in.ctl = ctlNone
		v = in.ctlVal
		in.ctlVal = Value{}
	}
	return v
}

func (in *Interp) evalStmts(stmts []syntax.Stmt, fr *Frame, want *Ty) Value {
	var tailLet *syntax.LetStmt
	if want.known() && len(stmts) >= 2 {
		if es, ok := stmts[len(stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
			if pe, ok := es.Expr.(*syntax.PathExpr); ok && !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Args == nil {
				name := pe.Path.Segments[0].Name
				for j := len(stmts) - 2; j >= 0; j-- {
					if ls, ok := stmts[j].(*syntax.LetStmt); ok {
						if ip, ok := ls.Pat.(*syntax.IdentPat); ok && ip.Name == name && ip.Sub == nil {
							if ls.Type == nil && ls.Inferred == nil {
								tailLet = ls
							}
							break
						}
					}
				}
			}
		}
	}
	for i, s := range stmts {
		last := i == len(stmts)-1
		tm := len(fr.temps)
		gm := len(in.tempGuards)
		switch s := s.(type) {
		case *syntax.LetStmt:
			if !in.cfgAttrs(s.Attrs) {
				continue
			}
			var hint *Ty
			if s == tailLet {
				hint = want
			}
			in.execLet(s, fr, hint)
		case *syntax.ExprStmt:
			if last && !s.Semi {
				return in.eval(s.Expr, fr, want)
			}
			v := in.eval(s.Expr, fr, nil)
			if in.ctl != ctlNone {
				if len(fr.temps) > tm {
					in.dropTemps(fr, tm)
				}
				return unitV
			}
			if last && isDiverging(s.Expr) {
				return v
			}
			in.dropTemp(v)
		case *syntax.MacroStmt:
			if !in.cfgAttrs(s.Attrs) {
				continue
			}
			ex := in.expandStmtMacro(s.Mac, fr)
			if ex.expr != nil {
				if last && !s.Semi {
					return in.eval(ex.expr, fr, want)
				}
				in.eval(ex.expr, fr, nil)
			} else {
				v := in.evalStmts(ex.stmts, fr, wantIf(last && !s.Semi, want))
				if last && !s.Semi {
					return v
				}
			}
		case *syntax.ItemStmt:
			if mr, ok := s.Item.(*syntax.MacroRulesItem); ok {
				if md := fr.mod.Macros[mr.Name]; md != nil && md.item == mr {
					md.defFr, md.defN = fr, len(fr.vars)
				}
			}
		case *syntax.EmptyStmt:
		}
		if len(fr.temps) > tm {
			in.dropTemps(fr, tm)
		}
		if len(in.tempGuards) > gm && in.ctl == ctlNone {
			in.sweepGuards(gm)
		}
		if in.ctl != ctlNone {
			return unitV
		}
	}
	return unitV
}

func wantIf(b bool, t *Ty) *Ty {
	if b {
		return t
	}
	return nil
}

func isDiverging(e syntax.Expr) bool {
	switch e.(type) {
	case *syntax.ReturnExpr, *syntax.BreakExpr, *syntax.ContinueExpr:
		return true
	}
	return false
}

// patTyHint derives an expected type from a struct pattern
// (`let Foo::<i32>(a, b) = Default::default();`) or a rest-free slice
// pattern (`let [a, b, c] = make();` expects an array of 3), else nil.
func (in *Interp) patTyHint(p syntax.Pat, fr *Frame) *Ty {
	var path *syntax.Path
	switch p := p.(type) {
	case *syntax.TupleStructPat:
		path = p.Path
	case *syntax.StructPat:
		path = p.Path
	case *syntax.SlicePat:
		elem := inferTy
		for _, e := range p.Elems {
			if isRestPat(e) {
				return nil
			}
			if h := in.patTyHint(e, fr); h != nil && elem == inferTy {
				elem = h
			}
		}
		t := defTy(arrayDef, elem)
		t.Len = len(p.Elems)
		return t
	default:
		return nil
	}
	def, variant, selfTy := in.resolveStructPath(path, fr)
	if variant != nil || def.Kind != TDStruct {
		return nil
	}
	if selfTy != nil {
		return selfTy
	}
	if len(def.Generics) == 0 {
		return def.plain()
	}
	// `let Y { y: X { x } } = Default::default();`: a field declared as a
	// bare type parameter takes its argument from the sub-pattern's hint.
	sub := map[string]syntax.Pat{}
	switch p := p.(type) {
	case *syntax.TupleStructPat:
		for i, e := range p.Elems {
			if i < len(def.Fields) {
				sub[def.Fields[i].Name] = e
			}
		}
	case *syntax.StructPat:
		for _, f := range p.Fields {
			sub[f.Name] = f.Pat
		}
	}
	bound := map[string]*Ty{}
	for _, f := range def.Fields {
		pt, ok := f.Type.(*syntax.PathType)
		sp := sub[f.Name]
		if !ok || sp == nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
			continue
		}
		if h := in.patTyHint(sp, fr); h != nil {
			bound[pt.Path.Segments[0].Name] = h
		}
	}
	if len(bound) == 0 {
		return def.plain()
	}
	args := make([]*Ty, len(def.Generics))
	for i, g := range def.Generics {
		if args[i] = bound[g]; args[i] == nil {
			args[i] = inferTy
		}
	}
	return defTy(def, args...)
}

func (in *Interp) execLet(s *syntax.LetStmt, fr *Frame, hint *Ty) {
	var ty *Ty
	if t, ok := s.Inferred.(*Ty); ok {
		ty = t // inferred by the checker from later uses (covers `Vec<_>`)
	} else if s.Type != nil {
		ty = in.resolveTy(s.Type, fr)
	} else if hint.known() {
		ty = hint
	} else if !isPlaceExpr(s.Init) {
		ty = in.patTyHint(s.Pat, fr)
	}
	if s.Init == nil {
		// Declared but uninitialized: bind names to placeholder cells.
		in.declarePat(s.Pat, fr, ty)
		return
	}
	tm := len(fr.temps)
	ext0 := len(fr.ext)
	dm := len(fr.drops)
	if in.g.anyDrop {
		in.scanExtended(s)
	}
	// Extension marks apply to this let only: a macro fragment's node can
	// appear in several statements.
	savedLet := in.curLet
	in.curLet = s
	// Destructuring a place binds into it: `let (ref mut a, _) = pair;`
	// borrows from `pair`, and by-value bindings copy out of it.
	var place *Value
	if ip, simple := s.Pat.(*syntax.IdentPat); (!simple || ip.ByRef) && ty == nil && isPlaceExpr(s.Init) {
		if patHasRefMut(s.Pat) {
			place = in.evalPlaceMut(s.Init, fr)
		} else {
			place = in.evalPlace(s.Init, fr)
		}
		in.curLet = savedLet
		if in.ctl != ctlNone {
			in.flushExt(fr, ext0)
			return
		}
	} else {
		v := in.eval(s.Init, fr, ty)
		in.curLet = savedLet
		if in.ctl != ctlNone {
			in.flushExt(fr, ext0)
			return
		}
		if ty != nil {
			v = in.coerce(v, ty)
		}
		in.flushExt(fr, ext0)
		if ip, isIdent := s.Pat.(*syntax.IdentPat); isIdent && s.Else == nil {
			in.bindPatValue(s.Pat, v, fr, s.Pos)
			if s.Type != nil && fnOnceType(s.Type, nil) {
				fr.markOnce(in.lookupVar(fr, ip.Name, ip.Mark))
			}
			return
		}
		if in.g.anyDrop && patHasRef(s.Pat) {
			// `let (ref a, _) = make();` borrows from the initializer, which
			// then lives as long as the bindings.
			place = new(Value)
			*place = v
			in.trackDrop(fr, place, v)
		} else {
			// The initializer is a temporary the pattern matches against;
			// what the pattern leaves behind is dropped when the statement
			// ends.
			place = in.tempCell(v, fr)
		}
	}
	in.flushExt(fr, ext0)
	mark := len(fr.vars)
	mm := len(in.moves)
	if in.matchPat(s.Pat, place, bindMove, fr) {
		in.commitMoves(fr, mm)
		return
	}
	in.discardMoves(mm)
	fr.vars = fr.vars[:mark]
	if s.Else == nil {
		in.panicf(s.Pos, "refutable pattern did not match")
	}
	// Temporaries of a failed let-else, extended ones included, are
	// dropped before the else block runs.
	if len(fr.temps) > tm {
		in.dropTemps(fr, tm)
	}
	if len(fr.drops) > dm {
		in.runDrops(fr, dm)
	}
	in.evalBlock(s.Else, fr, nil)
	if in.ctl == ctlNone {
		fail(s.Pos, "let-else block did not diverge")
	}
}

// bindPatValue binds an irrefutable pattern to a value owned by the new
// bindings (function parameters, simple `let`s).
func (in *Interp) bindPatValue(p syntax.Pat, v Value, fr *Frame, pos syntax.Pos) {
	if ip, ok := p.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil {
		if in.identIsBinding(ip, fr) {
			cell := fr.bind(ip.Name, ip.Mark, v)
			in.trackDrop(fr, cell, v)
			return
		}
	}
	tmp := new(Value)
	*tmp = v
	mm := len(in.moves)
	// What the pattern does not bind is dropped after the bindings.
	in.trackDrop(fr, tmp, v)
	if !in.matchPat(p, tmp, bindMove, fr) {
		in.panicf(pos, "refutable pattern did not match")
	}
	in.commitMoves(fr, mm)
}

func (in *Interp) declarePat(p syntax.Pat, fr *Frame, ty *Ty) {
	for _, ip := range in.patBindings(p, fr, nil) {
		cell := fr.bind(ip.Name, ip.Mark, Value{T: VUnit})
		if in.g.anyDrop {
			// A later assignment initializes the binding; it is dropped at
			// scope end if still owned then.
			fr.drops = append(fr.drops, dropEntry{cell: cell})
		}
	}
}

// ---------------------------------------------------------------------------
// Expressions

func (in *Interp) eval(e syntax.Expr, fr *Frame, want *Ty) Value {
	switch e := e.(type) {
	case *syntax.LitExpr:
		return in.evalLit(e, want)
	case *syntax.PathExpr:
		return in.evalPathExpr(e, fr, want)
	case *syntax.BinaryExpr:
		return in.evalBinary(e, fr, want)
	case *syntax.UnaryExpr:
		return in.evalUnary(e, fr, want)
	case *syntax.MethodCallExpr:
		return in.evalMethodCall(e, fr, want)
	case *syntax.CallExpr:
		return in.evalCall(e, fr, want)
	case *syntax.FieldExpr:
		in.fieldWant, in.fieldWantPos = want, e.Pos
		p := in.evalPlace(e, fr)
		if in.ctl != ctlNone {
			return unitV
		}
		v := copyVal(*p)
		if in.g.anyDrop {
			in.markMoved(p) // partial move out of a field
		}
		return v
	case *syntax.IndexExpr:
		return in.evalIndex(e, fr)
	case *syntax.BlockExpr:
		if e.Async {
			return in.makeFuture(e, fr)
		}
		return in.evalBlock(e, fr, want)
	case *syntax.IfExpr:
		return in.evalIf(e, fr, want)
	case *syntax.MatchExpr:
		return in.evalMatch(e, fr, want)
	case *syntax.LoopExpr:
		return in.evalLoop(e, fr, want)
	case *syntax.WhileExpr:
		return in.evalWhile(e, fr)
	case *syntax.ForExpr:
		return in.evalFor(e, fr)
	case *syntax.AssignExpr:
		in.evalAssign(e, fr)
		return unitV
	case *syntax.RefExpr:
		return in.evalRef(e, fr, want)
	case *syntax.ParenExpr:
		return in.eval(e.X, fr, want)
	case *syntax.TupleExpr:
		if len(e.Elems) == 0 {
			return unitV
		}
		vals := make([]Value, len(e.Elems))
		for i, x := range e.Elems {
			vals[i] = in.eval(x, fr, want.arg(i))
			if in.ctl != ctlNone {
				in.dropPartial(vals[:i])
				return unitV
			}
		}
		return Value{T: VTuple, R: &List{E: vals}}
	case *syntax.ArrayExpr:
		var et *Ty
		if want.known() && (want.Def == arrayDef || want.Def == sliceDef || want.Def == vecDef) {
			et = want.arg(0)
		}
		vals := make([]Value, len(e.Elems))
		for i, x := range e.Elems {
			vals[i] = in.eval(x, fr, et)
			if in.ctl != ctlNone {
				in.dropPartial(vals[:i])
				return unitV
			}
			if et != nil {
				vals[i] = in.coerce(vals[i], et)
			}
		}
		unifyLiteralKinds(vals)
		return arrayV(vals)
	case *syntax.ArrayRepeatExpr:
		var et *Ty
		if want.known() && (want.Def == arrayDef || want.Def == vecDef) {
			et = want.arg(0)
		}
		elem := in.eval(e.Elem, fr, et)
		if in.ctl != ctlNone {
			return unitV
		}
		if et != nil {
			elem = in.coerce(elem, et)
		}
		if _, infer := e.Len.(*syntax.UnderscoreExpr); infer || in.unboundConstParam(e.Len, fr) {
			// `[e; _]`: the length comes from the expected type, or from the
			// first typed use (see LazyRepeat).
			if want.known() && want.Def == arrayDef && want.Len >= 0 {
				return arrayV(in.repeatValue(elem, want.Len, e.Pos))
			}
			return nativeV(&LazyRepeat{elem: elem, pos: e.Pos})
		}
		n := in.eval(e.Len, fr, usizeTy)
		if in.ctl != ctlNone {
			return unitV
		}
		if in.constCheck {
			elSize := in.layoutOfValue(elem).size
			const maxObjSize = uint64(1 << 47)
			if elSize > 0 && (n.N > maxObjSize || n.N > maxObjSize/elSize) {
				in.constUB(e.Pos, "values of the type are too big for the target architecture")
			}
			if n.N > 1_000_000 {
				fail(e.Pos, "array repeat length %d exceeds const evaluator limit", n.N)
			}
		}
		return arrayV(in.repeatValue(elem, n.Int(), e.Pos))
	case *syntax.StructExpr:
		return in.evalStructLit(e, fr, want)
	case *syntax.RangeExpr:
		return in.evalRange(e, fr, want)
	case *syntax.CastExpr:
		return in.evalCast(e, fr, want)
	case *syntax.ReturnExpr:
		v := unitV
		if e.X != nil {
			v = in.eval(e.X, fr, fr.retTy)
			if in.ctl != ctlNone {
				return unitV
			}
			if fr.retTy != nil {
				v = in.coerce(v, fr.retTy)
			}
		}
		in.ctl = ctlReturn
		in.ctlVal = v
		return unitV
	case *syntax.BreakExpr:
		v := unitV
		if e.X != nil {
			v = in.eval(e.X, fr, nil)
			if in.ctl != ctlNone {
				return unitV
			}
		}
		in.ctl = ctlBreak
		in.label = e.Label
		in.ctlVal = v
		return unitV
	case *syntax.ContinueExpr:
		in.ctl = ctlContinue
		in.label = e.Label
		return unitV
	case *syntax.ClosureExpr:
		return in.makeClosure(e, fr, want)
	case *syntax.TryExpr:
		return in.evalTry(e, fr, want)
	case *syntax.MacroExpr:
		ex := in.expandExprMacro(e.Mac, fr)
		return in.eval(ex, fr, want)
	case *syntax.BuiltinExpr:
		return in.evalBuiltin(e, fr, want)
	case *syntax.FormatArgsExpr:
		return in.evalFormatArgs(e, fr)
	case *syntax.LetExpr:
		// `let` in a condition: handled by evalCond; a bare one is a bool.
		return boolV(in.evalCond(e, fr))
	case *syntax.UnderscoreExpr:
		fail(e.Pos, "`_` can only be used on the left-hand side of an assignment")
	case *syntax.AwaitExpr:
		return in.evalAwait(e, fr, want)
	case *syntax.BoxExpr:
		return boxV(in.eval(e.X, fr, nil))
	case *syntax.TypeAscribeExpr:
		return in.eval(e.X, fr, in.resolveTy(e.Type, fr))
	}
	fail(e.ExprPos(), "unsupported expression %T", e)
	return unitV
}

// unifyLiteralKinds gives untyped integer literals in an array the kind of
// their typed siblings ([1u8, 2, 3]).
func unifyLiteralKinds(vals []Value) {
	var k uint8
	var fk uint8
	for _, v := range vals {
		if v.T == VInt && v.K != uint8(IUnk) {
			k = v.K
		}
		if v.T == VFloat && v.K != FUnk {
			fk = v.K
		}
	}
	if k == 0 && fk == 0 {
		return
	}
	for i, v := range vals {
		if v.T == VInt && v.K == uint8(IUnk) && k != 0 {
			vals[i] = castInt(v, IntKind(k))
		} else if v.T == VFloat && v.K == FUnk && fk != 0 {
			vals[i] = floatV(fk, v.Float())
		}
	}
}

func (in *Interp) repeatValue(elem Value, n int, pos syntax.Pos) []Value {
	if n < 0 {
		in.panicf(pos, "capacity overflow")
	}
	vals := make([]Value, n)
	for i := range vals {
		if i == 0 {
			vals[i] = elem
		} else {
			vals[i] = in.cloneValue(elem, pos)
		}
	}
	return vals
}

func (in *Interp) evalLit(e *syntax.LitExpr, want *Ty) Value {
	switch e.Kind {
	case syntax.LitInt:
		return in.intLiteral(e, want)
	case syntax.LitFloat:
		return in.floatLiteral(e, want)
	case syntax.LitBool:
		return boolV(e.Bool)
	case syntax.LitChar:
		r := []rune(e.Val)
		return charV(r[0])
	case syntax.LitByte:
		return uintV(U8, uint64(e.Val[0]))
	case syntax.LitStr:
		return strV(e.Val)
	case syntax.LitByteStr:
		if cell, ok := in.g.byteLits[e.Val]; ok {
			return refV(cell, false)
		}
		b := make([]Value, len(e.Val))
		for i := 0; i < len(e.Val); i++ {
			b[i] = uintV(U8, uint64(e.Val[i]))
		}
		cell := new(Value)
		*cell = arrayV(b)
		if in.g.byteLits == nil {
			in.g.byteLits = map[string]*Value{}
		}
		in.g.byteLits[e.Val] = cell
		return refV(cell, false)
	case syntax.LitCStr:
		return nativeV(&CStrObj{S: e.Val})
	}
	return unitV
}

func (in *Interp) intLiteral(e *syntax.LitExpr, want *Ty) Value {
	if e.UOK && e.Suffix == "" {
		if want.known() {
			if k := want.Def.IntK; k != IUnk {
				return truncInt(k, e.U)
			}
			if want.Def.FloatK != 0 {
				return floatV(want.Def.FloatK, e.F)
			}
		}
		return Value{T: VInt, K: uint8(IUnk), N: e.U}
	}
	text := e.Text
	base := 10
	digits := text
	if len(text) > 2 && text[0] == '0' {
		switch text[1] {
		case 'x':
			base, digits = 16, text[2:]
		case 'o':
			base, digits = 8, text[2:]
		case 'b':
			base, digits = 2, text[2:]
		}
	}
	clean := make([]byte, 0, len(digits))
	for i := 0; i < len(digits); i++ {
		if digits[i] != '_' {
			clean = append(clean, digits[i])
		}
	}
	k := IUnk
	if e.Suffix != "" {
		if e.Suffix == "f32" || e.Suffix == "f64" {
			f, _ := strconv.ParseFloat(string(clean), 64)
			if e.Suffix == "f32" {
				return floatV(F32, f)
			}
			return floatV(F64, f)
		}
		kk, ok := intKindByName(e.Suffix)
		if !ok {
			fail(e.Pos, "invalid suffix `%s` for number literal", e.Suffix)
		}
		k = kk
	} else if want.known() {
		if want.Def.Kind == TDPrim && want.Def.IntK != IUnk {
			k = want.Def.IntK
		} else if want.Def.FloatK != 0 {
			f, _ := strconv.ParseFloat(string(clean), 64)
			return floatV(want.Def.FloatK, f)
		}
	}
	u, err := strconv.ParseUint(string(clean), base, 64)
	if err != nil || k == I128 || k == U128 {
		b, ok := newBigInt(string(clean), base)
		if !ok {
			fail(e.Pos, "invalid integer literal")
		}
		if k == IUnk {
			k = I128
			if b.BitLen() > 127 {
				k = U128
			}
		}
		return normBig(k, b)
	}
	if k == IUnk {
		if u > 1<<63-1 {
			return uintV(U64, u)
		}
		return Value{T: VInt, K: uint8(IUnk), N: u}
	}
	// Literal out of range for its type wraps as rustc's deny lint would
	// have rejected it; keep the truncated value.
	return truncInt(k, u)
}

func (in *Interp) floatLiteral(e *syntax.LitExpr, want *Ty) Value {
	if e.FOK && e.Suffix == "" && !(want.known() && want.Def.FloatK == F32) {
		k := FUnk
		if want.known() && want.Def.FloatK == F64 {
			k = F64
		}
		return floatV(k, e.F)
	}
	clean := make([]byte, 0, len(e.Text))
	for i := 0; i < len(e.Text); i++ {
		if e.Text[i] != '_' {
			clean = append(clean, e.Text[i])
		}
	}
	f, err := strconv.ParseFloat(string(clean), 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); !ok || ne.Err != strconv.ErrRange {
			fail(e.Pos, "invalid float literal")
		}
	}
	k := FUnk
	switch e.Suffix {
	case "f32":
		k = F32
		f32, _ := strconv.ParseFloat(string(clean), 32)
		f = f32
	case "f64":
		k = F64
	default:
		if want.known() && want.Def.FloatK != 0 {
			k = want.Def.FloatK
			if k == F32 {
				f32, _ := strconv.ParseFloat(string(clean), 32)
				f = f32
			}
		}
	}
	return floatV(k, f)
}

// ---------------------------------------------------------------------------
// Control flow

func (in *Interp) evalCond(e syntax.Expr, fr *Frame) bool {
	switch c := e.(type) {
	case *syntax.LetExpr:
		p := in.evalPlace(c.X, fr)
		if in.ctl != ctlNone {
			return false
		}
		mm := len(in.moves)
		ok := in.matchPat(c.Pat, p, bindMove, fr)
		if ok {
			in.commitMoves(fr, mm)
		} else {
			in.discardMoves(mm)
		}
		return ok
	case *syntax.BinaryExpr:
		if c.Op == "&&" && hasLet(c) {
			if !in.evalCond(c.L, fr) || in.ctl != ctlNone {
				return false
			}
			return in.evalCond(c.R, fr)
		}
	case *syntax.ParenExpr:
		return in.evalCond(c.X, fr)
	}
	v := in.eval(e, fr, boolTy)
	return v.N != 0
}

func hasLet(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.LetExpr:
		return true
	case *syntax.BinaryExpr:
		return e.Op == "&&" && (hasLet(e.L) || hasLet(e.R))
	}
	return false
}

func (in *Interp) evalIf(e *syntax.IfExpr, fr *Frame, want *Ty) Value {
	mark := len(fr.vars)
	dmark := len(fr.drops)
	tmark := len(fr.temps)
	gm := len(in.tempGuards)
	cond := in.evalCond(e.Cond, fr)
	if len(fr.temps) > tmark && !hasLet(e.Cond) {
		// A plain condition's temporaries die before the branch runs.
		in.dropTemps(fr, tmark)
	}
	if len(in.tempGuards) > gm && in.ctl == ctlNone && !hasLet(e.Cond) {
		in.sweepGuards(gm)
	}
	if in.ctl != ctlNone {
		fr.vars = fr.vars[:mark]
		if len(fr.drops) > dmark {
			in.runDrops(fr, dmark)
		}
		return unitV
	}
	bmark := len(fr.temps)
	var v Value
	if cond {
		v = in.evalBlock(e.Then, fr, want)
	} else {
		fr.vars = fr.vars[:mark]
		if e.Else != nil {
			v = in.eval(e.Else, fr, want)
		} else {
			v = unitV
		}
	}
	if len(fr.temps) > bmark {
		in.dropTemps(fr, bmark)
	}
	if len(fr.drops) > dmark {
		in.runDrops(fr, dmark)
	}
	clear(fr.vars[mark:])
	fr.vars = fr.vars[:mark]
	return v
}

func (in *Interp) evalMatch(e *syntax.MatchExpr, fr *Frame, want *Ty) Value {
	var place *Value
	if sw := in.matchScrutWant(e, want, fr); sw != nil && !isPlaceExpr(e.X) {
		// `match x.next() { Some(t) => t, None => return .. }`: the arms
		// pin the scrutinee's type (generic methods infer from it).
		v := in.eval(e.X, fr, sw)
		place = &v
	} else if matchHasRefMut(e) {
		place = in.evalPlaceMut(e.X, fr)
	} else {
		place = in.evalPlace(e.X, fr)
	}
	if in.ctl != ctlNone {
		return unitV
	}
	for i := range e.Arms {
		arm := &e.Arms[i]
		if len(arm.Attrs) > 0 && !in.cfgAttrs(arm.Attrs) {
			continue
		}
		var alts []syntax.Pat
		if arm.Guard != nil {
			alts = in.guardAlts(arm)
		}
		for ai := 0; ai == 0 || ai < len(alts); ai++ {
			pat := arm.Pat
			if alts != nil {
				pat = alts[ai]
			}
			mark := len(fr.vars)
			mm := len(in.moves)
			if !in.matchPat(pat, place, bindMove, fr) {
				in.discardMoves(mm)
				clear(fr.vars[mark:])
				fr.vars = fr.vars[:mark]
				continue
			}
			if arm.Guard != nil {
				gtm, ggm := len(fr.temps), len(in.tempGuards)
				ok := in.evalCond(arm.Guard, fr)
				// The guard's temporaries (a MutexGuard, say) die before
				// the arm body runs.
				if len(fr.temps) > gtm && !hasLet(arm.Guard) {
					in.dropTemps(fr, gtm)
				}
				if len(in.tempGuards) > ggm && in.ctl == ctlNone && !hasLet(arm.Guard) {
					in.sweepGuards(ggm)
				}
				if in.ctl != ctlNone {
					in.discardMoves(mm)
					fr.vars = fr.vars[:mark]
					return unitV
				}
				if !ok {
					// A failed guard retries the arm's remaining
					// or-pattern alternatives.
					in.discardMoves(mm)
					clear(fr.vars[mark:])
					fr.vars = fr.vars[:mark]
					continue
				}
			}
			dmark := len(fr.drops)
			in.commitMoves(fr, mm)
			tmark := len(fr.temps)
			v := in.eval(arm.Body, fr, want)
			if len(fr.temps) > tmark {
				in.dropTemps(fr, tmark)
			}
			if len(fr.drops) > dmark {
				in.runDrops(fr, dmark)
			}
			clear(fr.vars[mark:])
			fr.vars = fr.vars[:mark]
			return v
		}
	}
	in.panicf(e.Pos, "internal error: entered unreachable code: no match arm matched %s", in.debugString(*place))
	return unitV
}

// matchScrutWant is the type a match's scrutinee must have for the match to
// produce want: `Some(x) => x` beside a diverging arm makes it Option<want>,
// `Ok(x) => x` beside `Err(..) => return ..` Result<want, E> with E from the
// enclosing function's return type. nil when the arms say nothing.
func (in *Interp) matchScrutWant(e *syntax.MatchExpr, want *Ty, fr *Frame) *Ty {
	// `match T::make(b) { Ok(s) => Some(W(s)), .. }`: s's use pins T's
	// arguments (a const N), as rustc infers them from later uses.
	for _, arm := range e.Arms {
		tp, ok := arm.Pat.(*syntax.TupleStructPat)
		if !ok || tp.Path == nil || len(tp.Path.Segments) == 0 || len(tp.Elems) != 1 {
			continue
		}
		ip, ok := tp.Elems[0].(*syntax.IdentPat)
		if !ok || ip.Sub != nil {
			continue
		}
		if h := in.armUseHint(arm.Body, ip.Name, fr); h != nil {
			switch tp.Path.Segments[len(tp.Path.Segments)-1].Name {
			case "Ok":
				return defTy(resultDef, h, inferTy)
			case "Some":
				return defTy(optionDef, h)
			}
		}
	}
	if !want.known() || len(e.Arms) != 2 {
		return nil
	}
	identity, diverge := "", false
	for _, arm := range e.Arms {
		if tp, ok := arm.Pat.(*syntax.TupleStructPat); ok && tp.Path != nil && len(tp.Path.Segments) > 0 && len(tp.Elems) == 1 {
			nm := tp.Path.Segments[len(tp.Path.Segments)-1].Name
			if ip, ok := tp.Elems[0].(*syntax.IdentPat); ok && (nm == "Some" || nm == "Ok") {
				if pe, ok := unwrapParen(arm.Body).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == ip.Name {
					identity = nm
					continue
				}
			}
		}
		if exprDiverges(arm.Body) {
			diverge = true
		}
	}
	if !diverge {
		return nil
	}
	switch identity {
	case "Some":
		return defTy(optionDef, want)
	case "Ok":
		if fr != nil && fr.retTy.known() && fr.retTy.Def == resultDef && len(fr.retTy.Args) == 2 {
			return defTy(resultDef, want, fr.retTy.Args[1])
		}
		// `Err(_) => panic!(..)`: the error type stays open.
		return defTy(resultDef, want, inferTy)
	}
	return nil
}

// armUseHint finds, in a match arm body, a tuple-struct constructor taking
// name directly or as `name.m()` with m returning Self (`W(s)`,
// `Self(s.to_ascii_lowercase())`), and returns that field's type when it is
// fully known. nil otherwise.
func (in *Interp) armUseHint(body syntax.Expr, name string, fr *Frame) *Ty {
	var found *Ty
	var visit func(e syntax.Expr)
	visit = func(e syntax.Expr) {
		if found != nil || e == nil {
			return
		}
		switch x := unwrapParen(e).(type) {
		case *syntax.BlockExpr:
			if n := len(x.Stmts); n > 0 {
				if es, ok := x.Stmts[n-1].(*syntax.ExprStmt); ok {
					visit(es.Expr)
				}
			}
		case *syntax.CallExpr:
			pe, ok := unwrapParen(x.Fn).(*syntax.PathExpr)
			if !ok || pe.Path == nil {
				return
			}
			var def *TypeDef
			var self *Ty
			if len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "Self" && fr != nil && fr.selfTy.known() {
				def, self = fr.selfTy.Def, fr.selfTy
			} else if d, ok := in.resolvePath(pe.Path, nsType, fr).(*TypeDef); ok {
				def = d
			}
			if def != nil && def.Kind == TDStruct && len(def.Fields) == len(x.Args) {
				for i, a := range x.Args {
					if !argIsBinding(a, name, in, def, i, fr) {
						continue
					}
					env := map[string]*Ty{}
					if self != nil {
						for j, g := range def.Generics {
							if j < len(self.Args) {
								env[g] = self.Args[j]
							}
						}
					}
					if ft := in.resolveTyIn(def.Fields[i].Type, def.Mod, env, self); fullyTyped(ft) {
						found = ft
						return
					}
				}
			}
			for _, a := range x.Args {
				visit(a)
			}
		}
	}
	visit(body)
	return found
}

// argIsBinding reports whether constructor argument a is the binding name,
// or `name.m()` with m a method returning Self on field i's type.
func argIsBinding(a syntax.Expr, name string, in *Interp, def *TypeDef, i int, fr *Frame) bool {
	a = unwrapParen(a)
	switch x := a.(type) {
	case *syntax.BlockExpr:
		if n := len(x.Stmts); n > 0 {
			if es, ok := x.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi {
				return argIsBinding(es.Expr, name, in, def, i, fr)
			}
		}
		return false
	case *syntax.IfExpr:
		// `if c { s.to_ascii_uppercase() } else { s }`: either branch pins it.
		return argIsBinding(x.Then, name, in, def, i, fr) || x.Else != nil && argIsBinding(x.Else, name, in, def, i, fr)
	}
	isName := func(e syntax.Expr) bool {
		pe, ok := unwrapParen(e).(*syntax.PathExpr)
		return ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.QSelf == nil && pe.Path.Segments[0].Name == name
	}
	if isName(a) {
		return true
	}
	mc, ok := a.(*syntax.MethodCallExpr)
	if !ok || len(mc.Args) != 0 || !isName(mc.Recv) {
		return false
	}
	ft := in.resolveTyIn(def.Fields[i].Type, def.Mod, map[string]*Ty{}, nil)
	if !ft.known() {
		return false
	}
	fn, _, _, _ := in.findAssoc(ft, mc.Method, nil)
	return fn != nil && fn.Item != nil && fn.Item.Sig.SelfParam != nil && isSelfPath(fn.Item.Sig.Ret)
}

// exprDiverges reports whether e never yields a value: return, break,
// continue, a panicking macro, or a block ending in one of those.
func exprDiverges(e syntax.Expr) bool {
	switch x := unwrapParen(e).(type) {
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
				return exprDiverges(es.Expr)
			}
		}
	}
	return false
}

// loopCtl handles break/continue at the end of a loop iteration. It reports
// whether the loop should exit.
func (in *Interp) loopCtl(label string) (exit bool) {
	switch in.ctl {
	case ctlNone:
		return false
	case ctlBreak:
		if in.label == "" || in.label == label {
			in.ctl = ctlNone
			in.label = ""
			return true
		}
		return true
	case ctlContinue:
		if in.label == "" || in.label == label {
			in.ctl = ctlNone
			in.label = ""
			return false
		}
		return true
	}
	return true
}

func (in *Interp) evalLoop(e *syntax.LoopExpr, fr *Frame, want *Ty) Value {
	for {
		in.step()
		tm := len(fr.temps)
		in.evalBlock(e.Body, fr, nil)
		if len(fr.temps) > tm {
			in.dropTemps(fr, tm)
		}
		if in.ctl != ctlNone {
			brk := in.ctl == ctlBreak && (in.label == "" || in.label == e.Label)
			if in.loopCtl(e.Label) {
				if brk {
					v := in.ctlVal
					in.ctlVal = Value{}
					return v
				}
				return unitV
			}
		}
	}
}

func (in *Interp) evalWhile(e *syntax.WhileExpr, fr *Frame) Value {
	for {
		in.step()
		mark := len(fr.vars)
		dmark := len(fr.drops)
		tmark := len(fr.temps)
		gm := len(in.tempGuards)
		cond := in.evalCond(e.Cond, fr)
		if in.ctl != ctlNone || !cond {
			// Leaving the loop: drop what the condition left behind.
			fr.vars = fr.vars[:mark]
			if len(fr.drops) > dmark {
				in.runDrops(fr, dmark)
			}
			if len(fr.temps) > tmark {
				in.dropTemps(fr, tmark)
			}
			if in.ctl == ctlNone && len(in.tempGuards) > gm {
				in.sweepGuards(gm)
			}
			return unitV
		}
		if len(fr.temps) > tmark && !hasLet(e.Cond) {
			in.dropTemps(fr, tmark)
		}
		if len(in.tempGuards) > gm && !hasLet(e.Cond) {
			in.sweepGuards(gm)
		}
		bmark := len(fr.temps)
		in.evalBlock(e.Body, fr, nil)
		if len(fr.temps) > bmark {
			in.dropTemps(fr, bmark)
		}
		if len(fr.drops) > dmark {
			in.runDrops(fr, dmark)
		}
		if len(fr.temps) > tmark {
			in.dropTemps(fr, tmark)
		}
		if len(in.tempGuards) > gm && in.ctl == ctlNone {
			in.sweepGuards(gm)
		}
		clear(fr.vars[mark:])
		fr.vars = fr.vars[:mark]
		if in.ctl != ctlNone && in.loopCtl(e.Label) {
			return unitV
		}
	}
}

func (in *Interp) evalFor(e *syntax.ForExpr, fr *Frame) Value {
	iterV := in.eval(e.Iter, fr, nil)
	if in.ctl != ctlNone {
		return unitV
	}
	it := in.intoIter(iterV, e.Pos)
	simple, isSimple := e.Pat.(*syntax.IdentPat)
	if isSimple && (simple.ByRef || simple.Sub != nil || !in.identIsBinding(simple, fr)) {
		isSimple = false
	}
	drops := in.g.anyDrop
	for {
		in.step()
		item, ok := it.Next(in, nil)
		if !ok {
			break
		}
		mark := len(fr.vars)
		dmark := len(fr.drops)
		tm := len(fr.temps)
		if isSimple {
			cell := fr.bind(simple.Name, simple.Mark, item)
			if drops {
				in.trackDrop(fr, cell, item)
			}
		} else {
			tmp := new(Value)
			*tmp = item
			mm := len(in.moves)
			if drops {
				in.trackDrop(fr, tmp, item)
			}
			if !in.matchPat(e.Pat, tmp, bindMove, fr) {
				in.panicf(e.Pos, "refutable pattern in for loop")
			}
			in.commitMoves(fr, mm)
		}
		in.evalBlock(e.Body, fr, nil)
		if len(fr.temps) > tm {
			in.dropTemps(fr, tm)
		}
		if len(fr.drops) > dmark {
			in.runDrops(fr, dmark)
		}
		clear(fr.vars[mark:])
		fr.vars = fr.vars[:mark]
		if in.ctl != ctlNone && in.loopCtl(e.Label) {
			break
		}
	}
	if drops && iterV.T != VRef {
		in.dropIter(it)
	}
	return unitV
}

// step counts one loop iteration against stepBudget (0: unlimited). The
// static checker sets a budget while it evaluates constants, so a
// constant that never finishes stops the check instead of hanging it.
func (in *Interp) step() {
	if in.stepBudget > 0 {
		in.stepSlow()
	}
}

func (in *Interp) stepSlow() {
	in.stepBudget--
	if in.stepBudget == 0 {
		panic(&CompileError{Msg: "constant evaluation is taking a long time"})
	}
}

// ---------------------------------------------------------------------------
// Assignment

func (in *Interp) evalAssign(e *syntax.AssignExpr, fr *Frame) {
	if e.Op == "=" {
		switch l := e.L.(type) {
		case *syntax.TupleExpr, *syntax.ArrayExpr, *syntax.StructExpr, *syntax.UnderscoreExpr, *syntax.CallExpr:
			v := in.eval(e.R, fr, nil)
			if in.ctl != ctlNone {
				return
			}
			in.destructureAssign(l, in.tempCell(v, fr), fr)
			return
		case *syntax.ParenExpr:
			if _, ok := l.X.(*syntax.TupleExpr); ok {
				v := in.eval(e.R, fr, nil)
				if in.ctl != ctlNone {
					return
				}
				in.destructureAssign(l.X, in.tempCell(v, fr), fr)
				return
			}
		}
		// `*byte_ptr = val`: write through a byte-offset / type-punned raw pointer.
		if !in.constCheck {
			if u, ok := e.L.(*syntax.UnaryExpr); ok && u.Op == "*" {
				if pureLHS(u.X) {
					pv := in.evalPlaceMut(u.X, fr)
					if in.ctl != ctlNone {
						return
					}
					if pv.T == VPtr {
						if bp, ok := pv.R.(*BytePtr); ok {
							v := in.eval(e.R, fr, bp.Elem)
							if in.ctl != ctlNone {
								return
							}
							in.writeBytePtr(bp, v, e.Pos)
							return
						}
					}
				} else {
					v := in.eval(e.R, fr, nil)
					if in.ctl != ctlNone {
						return
					}
					pv := in.evalPlaceMut(u.X, fr)
					if in.ctl != ctlNone {
						in.dropTemp(v)
						return
					}
					if pv.T == VPtr {
						if bp, ok := pv.R.(*BytePtr); ok {
							in.writeBytePtr(bp, v, e.Pos)
							return
						}
					}
					var p *Value
					if pv.T == VStruct || pv.T == VEnum {
						p = in.userDeref(pv, u.Pos)
					}
					if p == nil {
						p = in.derefPlace(*pv, u.Pos)
					}
					old := *p
					in.claimGuards(v)
					v = coerceLike(v, old)
					if in.g.anyDrop {
						if cur := *p; cur.T != VUnit {
							in.dropValue(cur)
						}
					}
					*p = v
					if len(in.g.mem.views) > 0 {
						in.onAssignPlace(p)
					}
					return
				}
			}
		}
		// A side-effect free place is evaluated first to find the expected
		// type; otherwise the value is evaluated before the place, as rustc
		// does (`*{ x = z; &mut *y } = x;` reads `x` before the block runs).
		var p *Value
		var old, v Value
		if pureLHS(e.L) {
			p = in.evalPlaceMut(e.L, fr)
			if in.ctl != ctlNone {
				return
			}
			old = *p
			v = in.eval(e.R, fr, in.typeHintOf(old))
			if in.ctl != ctlNone {
				return
			}
		} else {
			v = in.eval(e.R, fr, nil)
			if in.ctl != ctlNone {
				return
			}
			p = in.evalPlaceMut(e.L, fr)
			if in.ctl != ctlNone {
				in.dropTemp(v)
				return
			}
			old = *p
		}
		in.claimGuards(v)
		v = coerceLike(v, old)
		if in.g.anyDrop {
			// The old value is dropped after the new one is evaluated; the
			// evaluation itself may have moved it out of the place.
			if cur := *p; cur.T != VUnit {
				in.dropValue(cur)
			}
		}
		if in.constCheck {
			in.checkStaticWrite(p, leftmost(e.L).ExprPos())
			if old.T == VEnum && v.T == VEnum && old.Enum().V != v.Enum().V && len(v.Enum().F) == 0 {
				oe := old.Enum()
				for i := range oe.F {
					in.freedCells[&oe.F[i]] = true
				}
			}
		}
		*p = v
		if len(in.g.mem.views) > 0 {
			in.onAssignPlace(p)
		}
		return
	}
	op := e.Op[:len(e.Op)-1]
	var p *Value
	var r, old Value
	if e.RPure == 0 {
		e.RPure = 1
		if isSimpleOperand(e.R) {
			e.RPure = 2
		}
	}
	if e.RPure == 2 || e.LhsFirst {
		// Side-effect-free RHS, or an operator-trait call: evaluate the
		// place first (so a literal RHS can take the place's numeric type).
		p = in.evalPlaceMut(e.L, fr)
		if in.ctl != ctlNone {
			return
		}
		old = *p
		r = in.eval(e.R, fr, in.typeHintOf(deref(old)))
	} else {
		// For primitive operands Rust evaluates the right operand first.
		r = in.eval(e.R, fr, nil)
		if in.ctl != ctlNone {
			return
		}
		p = in.evalPlaceMut(e.L, fr)
		old = *p
		r = coerceLike(r, deref(old))
	}
	if in.ctl != ctlNone {
		return
	}
	// String += &str appends in place.
	if old.T == VString && op == "+" {
		sb := old.StrBuf()
		sb.B = append(sb.B, r.Str()...)
		return
	}
	if isPrimitiveArith(old) && isPrimitiveArith(r) {
		*p = in.binaryArith(op, old, r, e.Pos)
		return
	}
	// Operator traits: AddAssign etc., else fall back to Add.
	if in.callOpAssign(op, p, r, e.Pos) {
		return
	}
	*p = in.binaryOp(op, old, r, e.Pos, fr)
}

func (in *Interp) destructureAssign(l syntax.Expr, src *Value, fr *Frame) {
	switch l := l.(type) {
	case *syntax.UnderscoreExpr:
		return
	case *syntax.ParenExpr:
		in.destructureAssign(l.X, src, fr)
	case *syntax.TupleExpr:
		if len(l.Elems) == 0 { // `() = expr`
			return
		}
		elems := deref(*src).List().E
		in.destructureSeq(l.Elems, elems, fr)
	case *syntax.ArrayExpr:
		elems := deref(*src).List().E
		in.destructureSeq(l.Elems, elems, fr)
	case *syntax.CallExpr:
		dv := deref(*src)
		var fields []Value
		switch dv.T {
		case VStruct:
			fields = dv.Struct().F
		case VEnum:
			fields = dv.Enum().F
		}
		in.destructureSeq(l.Args, fields, fr)
	case *syntax.StructExpr:
		dv := deref(*src)
		s := dv.Struct()
		for _, f := range l.Fields {
			in.destructureAssign(f.Value, &s.F[s.Def.FieldIdx[f.Name]], fr)
		}
	default:
		p := in.evalPlace(l, fr)
		v := coerceLike(copyVal(*src), *p)
		if in.g.anyDrop {
			if cur := *p; cur.T != VUnit {
				in.dropValue(cur)
			}
			in.markMoved(src)
		}
		*p = v
	}
}

func (in *Interp) destructureSeq(pats []syntax.Expr, elems []Value, fr *Frame) {
	rest := -1
	for i, p := range pats {
		if r, ok := p.(*syntax.RangeExpr); ok && r.Lo == nil && r.Hi == nil {
			rest = i
		}
	}
	if rest < 0 {
		for i, p := range pats {
			in.destructureAssign(p, &elems[i], fr)
		}
		return
	}
	for i := 0; i < rest; i++ {
		in.destructureAssign(pats[i], &elems[i], fr)
	}
	after := len(pats) - rest - 1
	for i := 0; i < after; i++ {
		in.destructureAssign(pats[rest+1+i], &elems[len(elems)-after+i], fr)
	}
}

// coerceLike gives an untyped literal the numeric kind of the value it
// replaces.
func coerceLike(v, old Value) Value {
	if v.T == VInt && v.K == uint8(IUnk) && old.T == VInt && old.K != uint8(IUnk) {
		return castInt(v, IntKind(old.K))
	}
	if v.T == VFloat && v.K == FUnk && old.T == VFloat && old.K != FUnk {
		return floatV(old.K, v.Float())
	}
	return v
}

// ---------------------------------------------------------------------------
// References and places

func (in *Interp) evalRef(e *syntax.RefExpr, fr *Frame, want *Ty) Value {
	if e.Raw {
		if u, ok := unparenExpr(e.X).(*syntax.UnaryExpr); ok && u.Op == "*" {
			p := in.eval(u.X, fr, nil)
			if in.ctl != ctlNone {
				return unitV
			}
			if p.T == VPtr {
				return p
			}
			if p.T == VRef {
				return Value{T: VPtr, R: p.R}
			}
		}
		savedTrack := in.trackPlaceLoc
		in.trackPlaceLoc = true
		p := in.evalPlace(e.X, fr)
		in.trackPlaceLoc = savedTrack
		return Value{T: VPtr, R: p}
	}
	// &arr[a..b] and &s[a..b] produce slices.
	if ix, ok := e.X.(*syntax.IndexExpr); ok {
		if _, isRange := ix.Index.(*syntax.RangeExpr); isRange {
			return in.sliceIndex(ix, fr, e.Mut)
		}
	}
	var inner *Ty
	if want.known() && want.Def == refDef {
		inner = want.arg(0)
	}
	if u, ok := e.X.(*syntax.UnaryExpr); ok && u.Op == "*" && inner.known() && inner.Def == arrayDef && inner.Len > 0 {
		// `&*(ptr as *const _)` expected as &[T; N]: view N elements.
		p := in.evalPlace(u.X, fr)
		if in.ctl != ctlNone {
			return unitV
		}
		// `&*(ms as *const [__m128i; 8] as *const _)` read as `&[u64; 16]`:
		// a shared view of the same bytes in another element shape.
		if !e.Mut {
			if src := in.derefPlace(*p, u.Pos); src != nil && src.T == VArray {
				if r, ok := in.reshapeArray(src.List(), inner); ok {
					cell := new(Value)
					*cell = Value{T: VArray, R: r}
					return refV(cell, false)
				}
			}
		}
		if v := in.castPtr(*p, defTy(ptrDef, inner)); v.T == VPtr {
			if cell, ok := v.R.(*Value); ok && cell != nil && cell.T == VArray {
				return refV(cell, e.Mut)
			}
		}
		return refV(in.derefPlace(*p, u.Pos), e.Mut)
	}
	if isPlaceExpr(e.X) {
		savedTrack := in.trackPlaceLoc
		in.trackPlaceLoc = true
		var p *Value
		savedRef := in.refPlace
		in.refPlace = true
		if e.Mut {
			p = in.evalPlaceMut(e.X, fr)
		} else {
			p = in.evalPlace(e.X, fr)
		}
		in.trackPlaceLoc = savedTrack
		in.refPlace = savedRef
		if in.ctl != ctlNone {
			return unitV
		}
		return refV(p, e.Mut)
	}
	v := in.eval(e.X, fr, inner)
	if in.ctl != ctlNone {
		return unitV
	}
	if v.T == VStr && !e.Mut {
		// &"literal" is a &&str
		cell := new(Value)
		*cell = v
		return refV(cell, false)
	}
	if lit, ok := e.X.(*syntax.LitExpr); ok && !e.Mut && v.R == nil && definiteScalar(v) && (lit.Suffix != "" || inner.known()) {
		key := [3]uint64{uint64(v.T), uint64(v.K), v.N}
		if cell, ok := in.g.promoted[key]; ok {
			return refV(cell, false)
		}
		if in.g.promoted == nil {
			in.g.promoted = map[[3]uint64]*Value{}
		}
		cell := new(Value)
		*cell = v
		in.g.promoted[key] = cell
		return refV(cell, false)
	}
	cell := new(Value)
	*cell = v
	if in.g.anyDrop && v.T != VRef && in.needsDrop(v, 0) {
		if in.curLet != nil && in.g.extended[e] == in.curLet {
			// `let x = &temp();` extends the temporary to the enclosing block.
			fr.ext = append(fr.ext, dropEntry{cell: cell})
		} else {
			fr.temps = append(fr.temps, cell)
		}
	}
	return refV(cell, e.Mut)
}

// definiteScalar reports whether v is a bool, char, or a number whose type
// is already fixed (not an untyped literal still awaiting inference).
func definiteScalar(v Value) bool {
	switch v.T {
	case VBool, VChar:
		return true
	case VInt:
		return v.K != uint8(IUnk)
	case VFloat:
		return v.K != uint8(FUnk)
	}
	return false
}

func isPlaceExpr(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.PathExpr:
		return true
	case *syntax.FieldExpr, *syntax.IndexExpr:
		return true
	case *syntax.UnaryExpr:
		return e.Op == "*"
	case *syntax.ParenExpr:
		return isPlaceExpr(e.X)
	}
	return false
}

// evalPlace evaluates e as a place, returning a pointer to its storage.
// Non-place expressions are evaluated into a fresh temporary.
func (in *Interp) evalPlace(e syntax.Expr, fr *Frame) *Value {
	switch e := e.(type) {
	case *syntax.PathExpr:
		if len(e.Path.Segments) == 1 && e.Path.QSelf == nil && !e.Path.Global {
			seg := &e.Path.Segments[0]
			if seg.Args == nil {
				if c := in.lookupVar(fr, seg.Name, seg.Mark); c != nil {
					return c
				}
			}
		}
		if p := in.staticPlace(e, fr); p != nil {
			return p
		}
	case *syntax.ParenExpr:
		return in.evalPlace(e.X, fr)
	case *syntax.FieldExpr:
		base := in.evalPlace(e.X, fr)
		if in.ctl != ctlNone {
			return new(Value)
		}
		return in.fieldPlace(base, e.Name, e.Pos, fr)
	case *syntax.IndexExpr:
		return in.indexPlace(e, fr)
	case *syntax.UnaryExpr:
		if e.Op == "*" {
			p := in.evalPlace(e.X, fr)
			if in.ctl != ctlNone {
				return new(Value)
			}
			if p.T == VStruct || p.T == VEnum {
				if q := in.userDeref(p, e.Pos); q != nil {
					return q
				}
			}
			return in.derefPlace(*p, e.Pos)
		}
	}
	saved := in.mutPlace
	in.mutPlace = false
	v := in.eval(e, fr, nil)
	in.mutPlace = saved
	if in.g.anyDrop && in.curLet != nil && in.g.extended[e] == in.curLet {
		cell := new(Value)
		*cell = v
		if v.T != VRef && in.needsDrop(v, 0) {
			fr.ext = append(fr.ext, dropEntry{cell: cell})
		}
		return cell
	}
	return in.tempCell(v, fr)
}

// derefPlace returns the place a pointer-like value points to.
func (in *Interp) derefPlace(v Value, pos syntax.Pos) *Value {
	switch v.T {
	case VRef, VPtr:
		if in.constCheck {
			in.checkPtrAccess(v, pos, in.mutPlace && !in.refPlace, true, !in.refPlace)
		}
		if v.Ref() == nil {
			in.panicf(pos, "null pointer dereference")
		}
		return v.Ref()
	case VBox:
		return &v.R.(*Box).V
	case VNative:
		if d, ok := v.R.(derefer); ok {
			return d.derefPlace()
		}
	case VSlice, VStr:
		// `*s` for s: &[T] / &str names the unsized place; the slice value
		// already denotes it.
		cell := new(Value)
		*cell = v
		return cell
	case VString:
		if in.mutPlace {
			// `&mut **s` / `as_deref_mut()` on a String: a `&mut str` is a
			// view of the String's own bytes (`make_ascii_uppercase` through
			// it changes the String).
			cell := new(Value)
			*cell = v
			return cell
		}
		cell := new(Value)
		*cell = strV(v.Str())
		return cell
	case VVec:
		cell := new(Value)
		*cell = Value{T: VSlice, R: v.R}
		return cell
	}
	// User Deref impl
	cell := new(Value)
	*cell = v
	if p := in.userDeref(cell, pos); p != nil {
		return p
	}
	in.panicf(pos, "type %s cannot be dereferenced", in.typeName(v))
	return nil
}

type derefer interface {
	derefPlace() *Value
}

// autoderefPlace follows references and smart pointers until reaching a
// non-pointer value.
func (in *Interp) autoderefPlace(p *Value, pos syntax.Pos) *Value {
	for {
		switch p.T {
		case VRef, VPtr:
			p = p.Ref()
		case VBox:
			p = &p.R.(*Box).V
		case VNative:
			if d, ok := p.R.(derefer); ok {
				p = d.derefPlace()
				continue
			}
			return p
		case VStruct:
			if q := in.userDeref(p, pos); q != nil {
				p = q
				continue
			}
			return p
		default:
			return p
		}
	}
}

func (in *Interp) fieldPlace(base *Value, name string, pos syntax.Pos, fr *Frame) *Value {
	p := base
	for {
		switch p.T {
		case VStruct:
			s := p.Struct()
			// A private field is invisible outside its module: autoderef
			// continues through a user Deref (rustc's field probing).
			if i, ok := s.Def.FieldIdx[name]; ok && !(s.Def.Fields[i].Private && fr != nil && !fr.mod.within(s.Def.Mod) && in.userTraitMethod(s.Def, "Deref", "deref") != nil) {
				if s.Def.Kind == TDUnion {
					savedCallPos := in.callPos
					if pos.Line != 0 {
						in.callPos = pos
					}
					fp := in.unionFieldHint(s, i, in.takeFieldHint(pos))
					in.callPos = savedCallPos
					return fp
				}
				if in.trackPlaceLoc {
					in.recordFieldLoc(p, &s.F[i], i)
				}
				return &s.F[i]
			}
			if q := in.userDeref(p, pos); q != nil {
				p = q
				continue
			}
			fail(pos, "no field `%s` on type `%s`", name, s.Def.Name)
		case VTuple:
			i, err := strconv.Atoi(name)
			l := p.List()
			if err != nil || i >= len(l.E) {
				fail(pos, "no field `%s` on tuple", name)
			}
			if in.trackPlaceLoc {
				in.recordFieldLoc(p, &l.E[i], i)
			}
			return &l.E[i]
		case VEnum:
			// Enum variant with named fields accessed through a pattern-bound
			// reference is not valid Rust; but unions/structs only.
			fail(pos, "no field `%s` on enum", name)
		case VRef, VPtr, VBox, VNative:
			p = in.derefPlace(*p, pos)
		default:
			fail(pos, "no field `%s` on type `%s`", name, in.typeName(*p))
		}
	}
}

// ---------------------------------------------------------------------------
// Struct literals and ranges

func (in *Interp) evalStructLit(e *syntax.StructExpr, fr *Frame, want *Ty) Value {
	def, variant, selfTy := in.resolveStructPath(e.Path, fr)
	var fields []FieldDef
	var idx map[string]int
	if variant != nil {
		fields, idx = variant.Fields, variant.FieldIdx
	} else {
		fields, idx = def.Fields, def.FieldIdx
	}
	if def.Kind == TDUnion {
		return in.evalUnionLit(e, def, selfTy, want, fr)
	}
	vals := make([]Value, len(fields))
	set := make([]bool, len(fields))
	tyEnv := in.adtTyEnv(def, selfTy, want)
	var done []Value
	for _, f := range e.Fields {
		i, ok := idx[f.Name]
		if !ok {
			fail(e.Pos, "struct `%s` has no field named `%s`", def.Name, f.Name)
		}
		ft := in.resolveTyIn(fields[i].Type, def.Mod, tyEnv, selfTy)
		v := in.eval(f.Value, fr, ft)
		if in.ctl != ctlNone {
			in.dropPartial(done)
			return unitV
		}
		vals[i] = in.coerce(v, ft)
		set[i] = true
		done = append(done, vals[i])
	}
	if e.Base != nil {
		bt := want
		if !bt.known() || bt.Def != def {
			bt = selfTy
			if bt == nil {
				bt = defTy(def)
			}
		}
		// The base is a place (or a temporary) the unset fields are moved out
		// of; whatever is left behind is dropped with its owner.
		var bp *Value
		if isPlaceExpr(e.Base) {
			bp = in.evalPlace(e.Base, fr)
		} else {
			bp = in.tempCell(in.eval(e.Base, fr, bt), fr)
		}
		if in.ctl != ctlNone {
			in.dropPartial(done)
			return unitV
		}
		bs := deref(*bp)
		var bf []Value
		if bs.T == VStruct {
			bf = bs.Struct().F
		} else {
			bf = bs.Enum().F
		}
		for i := range vals {
			if !set[i] {
				vals[i] = copyVal(bf[i])
				if in.g.anyDrop {
					in.markMoved(&bf[i])
				}
			}
		}
	} else {
		for i := range vals {
			if !set[i] {
				if fields[i].Default != nil {
					vals[i] = in.evalConstExpr(fields[i].Default, def.Mod, in.resolveTyIn(fields[i].Type, def.Mod, tyEnv, selfTy))
					continue
				}
				fail(e.Pos, "missing field `%s` in initializer of `%s`", fields[i].Name, def.Name)
			}
		}
	}
	if variant != nil {
		return Value{T: VEnum, R: &Enum{Def: def, V: variant.Idx, F: vals}}
	}
	s := &Struct{Def: def, F: vals}
	if t := constArgTy(selfTy, want, def); t != nil {
		s.Ty = t
	}
	return Value{T: VStruct, R: s}
}

// constArgTy returns the explicit or expected type of a struct literal of
// def when it carries const generic arguments, else nil.
func constArgTy(selfTy, want *Ty, def *TypeDef) *Ty {
	for _, t := range [2]*Ty{selfTy, want} {
		if t.known() && t.Def == def {
			for _, a := range t.Args {
				if a != nil && a.Const != nil {
					return t
				}
			}
		}
	}
	return nil
}

func (in *Interp) evalRange(e *syntax.RangeExpr, fr *Frame, want *Ty) Value {
	var et *Ty
	if want.known() && len(want.Args) == 1 {
		et = want.arg(0)
	} else if t := in.g.exprTypes[e]; t.known() && len(t.Args) == 1 && t.arg(0).known() {
		// `num_args(1..)`: the checker fixed the end type through the
		// callee's bound (`impl From<RangeFrom<usize>>`).
		et = t.arg(0)
	}
	var lo, hi Value
	hasLo, hasHi := e.Lo != nil, e.Hi != nil
	if hasLo {
		lo = in.eval(e.Lo, fr, et)
		if in.ctl != ctlNone {
			return unitV
		}
	}
	if hasHi {
		hi = in.eval(e.Hi, fr, et)
		if in.ctl != ctlNone {
			return unitV
		}
	}
	if hasLo && hasHi {
		lo, hi = unifyNum(lo, hi)
	}
	return makeRange(lo, hi, hasLo, hasHi, e.Inclusive)
}

// ---------------------------------------------------------------------------
// Try operator

func (in *Interp) evalTry(e *syntax.TryExpr, fr *Frame, want *Ty) Value {
	var inner *Ty
	retTy := fr.retTy
	// `r?` in a fn returning `Poll<Result<T, E>>` / `Poll<Option<Result<..>>>`:
	// the residual returns as `Ready(Err(e))` / `Ready(Some(Err(e)))`.
	var pollDef *TypeDef
	pollRet, someWrap := false, false
	if retTy.known() && retTy.Def.Name == "Poll" && retTy.Def == in.stdType("task", "Poll") {
		pollDef = retTy.Def
		if r := retTy.arg(0); r.known() && r.Def == resultDef {
			retTy, pollRet = r, true
		} else if r.known() && r.Def == optionDef {
			if rr := r.arg(0); rr.known() && rr.Def == resultDef {
				retTy, pollRet, someWrap = rr, true, true
			}
		}
	}
	if retTy.known() {
		switch retTy.Def {
		case optionDef:
			inner = defTy(optionDef, want)
		case resultDef:
			inner = defTy(resultDef, want, retTy.arg(1))
		}
	}
	v := in.eval(e.X, fr, inner)
	if in.ctl != ctlNone {
		return unitV
	}
	v = deref(v)
	if v.T != VEnum {
		fail(e.Pos, "the `?` operator can only be applied to values of type Option or Result, found %s", in.typeName(v))
	}
	en := v.Enum()
	switch en.Def {
	case optionDef:
		if en.V == 1 {
			return en.F[0]
		}
		in.ctl = ctlReturn
		in.ctlVal = noneV()
		return unitV
	case resultDef:
		if en.V == 0 {
			return en.F[0]
		}
		errV := en.F[0]
		if retTy.known() && retTy.Def == resultDef {
			errV = in.convertFrom(errV, retTy.arg(1), e.Pos)
		}
		in.ctl = ctlReturn
		in.ctlVal = errV2(errV)
		if pollRet {
			if someWrap {
				in.ctlVal = someV(in.ctlVal)
			}
			in.ctlVal = Value{T: VEnum, R: &Enum{Def: pollDef, V: 0, F: []Value{in.ctlVal}}}
		}
		return unitV
	}
	if en.Def == controlFlowDef {
		if en.Def.Variants[en.V].Name == "Continue" {
			return en.F[0]
		}
		in.ctl = ctlReturn
		in.ctlVal = v
		return unitV
	}
	fail(e.Pos, "the `?` operator cannot be applied to type `%s`", en.Def.Name)
	return unitV
}

// ---------------------------------------------------------------------------
// Output helpers

func (in *Interp) writeOut(s string) {
	in.g.Stdout.WriteString(s)
}

func (in *Interp) writeErr(s string) {
	in.g.Stdout.Flush()
	io.WriteString(in.g.Stderr, s)
}

// isSimpleOperand reports whether evaluating e has no side effects.
func isSimpleOperand(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.LitExpr, *syntax.PathExpr:
		return true
	case *syntax.UnaryExpr:
		return e.Op != "*" && isSimpleOperand(e.X)
	case *syntax.ParenExpr:
		return isSimpleOperand(e.X)
	case *syntax.FieldExpr:
		return isSimpleOperand(e.X)
	case *syntax.CastExpr:
		return isSimpleOperand(e.X)
	case *syntax.BinaryExpr:
		return isSimpleOperand(e.L) && isSimpleOperand(e.R)
	}
	return false
}
