package interp

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Static checking: errors rustc reports at compile time, found without
// running the program. The checker walks every item and function body of
// the user crate (expanding macros as the interpreter would) and reports
// what it can prove is an error; anything it cannot decide is accepted.

// CheckError is one compile error found by the static checker.
type CheckError struct {
	Pos  syntax.Pos
	Code string // rustc error code, e.g. "E0425"
	Msg  string
}

func (e CheckError) String() string {
	if e.Pos.Line == 0 { // rustc reports a few errors without a span
		if e.Code == "" {
			return "error: " + e.Msg
		}
		return fmt.Sprintf("error[%s]: %s", e.Code, e.Msg)
	}
	if e.Code == "" { // rustc reports some errors (lints, region errors) without a code
		return fmt.Sprintf("error: %s (at %d:%d)", e.Msg, e.Pos.Line, e.Pos.Col)
	}
	return fmt.Sprintf("error[%s]: %s (at %d:%d)", e.Code, e.Msg, e.Pos.Line, e.Pos.Col)
}

// CheckOptions configures static checking via CheckWithOptions.
// ExternCrateSpec describes an external library crate supplied via `--extern name=path/to/lib.rs`
// or resolved from a Cargo.toml dependency graph.
type ExternCrateSpec struct {
	Name    string
	Path    string
	Edition syntax.Edition // 0 = inherit parent edition
	Cfg     []string
	Envs    map[string]string
}

type CheckOptions struct {
	CrateType  string
	Cfg        []string
	Externs    []ExternCrateSpec
	ProcMacros []ProcMacroSpec
	// CrateName is rustc's name for the root crate (cargo's target name with
	// `-` as `_`); empty means the file stem, as for `rustc file.rs`.
	CrateName string
}

// Check loads a program and checks it statically without running it. It
// prints the errors found to stderr and returns rustc's compile-failure
// exit status (1) when there are any, else 0.
func Check(file, src string, ed syntax.Edition, stderr io.Writer) int {
	return CheckWithOptions(file, src, ed, CheckOptions{}, stderr)
}

// CheckCrateType is like Check with an optional CLI --crate-type override
// ("bin", "lib", "rlib", "dylib", "cdylib", "staticlib", "proc-macro").
// When crateType is empty, the crate defaults to a binary crate unless the
// source declares a non-bin `#![crate_type = ...]` or `#![no_main]`.
func CheckCrateType(file, src string, ed syntax.Edition, crateType string, stderr io.Writer) int {
	return CheckWithOptions(file, src, ed, CheckOptions{CrateType: crateType}, stderr)
}

// CheckWithOptions is like Check with configurable crate type and `--cfg`
// predicates.
func CheckWithOptions(file, src string, ed syntax.Edition, opts CheckOptions, stderr io.Writer) int {
	cfgFlags, err := syntax.ParseCfgSpecs(opts.Cfg)
	if err != nil {
		fmt.Fprintf(stderr, "error: invalid --cfg: %v\n", err)
		return 1
	}
	runMu.Lock()
	defer runMu.Unlock()
	defer syntax.SetCfgFlags(cfgFlags)()
	in := &Interp{g: newGlobal(file, ed, nil, nil, io.Discard, stderr)}
	in.g.crateType = opts.CrateType
	in.g.crateNameOverride = opts.CrateName
	in.g.cfgFlags = cfgFlags
	in.g.externSpecs = opts.Externs
	in.g.procMacroSpecs = opts.ProcMacros
	in.g.recoverParse = true
	in.g.gil.Lock()
	defer in.g.gil.Unlock()
	return in.protect(func() int {
		crate, f, code := in.loadProgram(file, src)
		if crate == nil {
			if code == 1 && in.g.syntaxErrs == 0 {
				in.checkLoadFailConstParamE0425(file, src, stderr)
			}
			return code
		}
		errs := in.checkCrate(crate, f)
		for _, e := range errs {
			fmt.Fprintln(stderr, e)
		}
		if len(errs) > 0 || in.g.syntaxErrs > 0 {
			return 1
		}
		return 0
	})
}

// isBinCrate reports whether the crate being checked requires a `main` entry
// point, honoring `#![no_main]`/`#![rustc_main]`, CLI `--crate-type`, and
// `#![crate_type = ...]`, matching rustc's precedence.
func (ck *checker) isBinCrate(f *syntax.File) bool {
	if f != nil && (hasAttr(f.Attrs, "no_main") || hasAttr(f.Attrs, "rustc_main")) {
		return false
	}
	if ck.in.g.crateType != "" {
		return ck.in.g.crateType == "bin"
	}
	if f == nil {
		return true
	}
	return ltIsBinCrate(f)
}

type checkVar struct {
	name string
	mark uint32
	mod  *Module
	ty   *Ty // nil when unknown
	// immut marks a binding declared without `mut`; lateInit one declared
	// without an initializer (`let x;`), which may be assigned once.
	immut, lateInit bool
	// uninit marks a `let x;` not yet assigned anywhere; param a function
	// parameter (its data outlives the body).
	uninit, param bool
	// uninitReported is set once E0381 was reported for this local: it is
	// treated as initialized from then on (one report per local, as rustc).
	uninitReported bool
	// maybeInit marks a `let x;` local that an assignment may have reached
	// (on some path): assigning it again is E0384 when it is immutable.
	maybeInit bool
	// shortLived is set once E0597 was reported for this local: rustc
	// reports a local that does not live long enough once.
	shortLived bool
	// tempAt is the position of a temporary rustc does not promote whose
	// borrow this local holds by lifetime extension (`let x = &id(3);`):
	// it lives to the end of the block, not for 'static (E0716).
	tempAt syntax.Pos
	// pending is the unannotated `let` that bound this local to a Vec whose
	// element type a later push may fix.
	pending *syntax.LetStmt
	// closure is the closure expression this local was bound to, if any.
	closure *syntax.ClosureExpr
	// closureLet is set when closure is the whole initializer of an
	// unannotated `let`: its signature is inferred, not higher-ranked.
	closureLet bool
	// hrtbParam marks a closure parameter with a higher-ranked lifetime (`|x: &T|`,
	// or inferred from `Fn(&T)` / `for<'r> Fn(&'r T)`): escaping it outside the
	// closure is E0521.
	hrtbParam bool
	// nonStaticParam marks a function/method parameter carrying a non-'static
	// lifetime (`&self`, `x: &'a T`, `Box<dyn Trait + 'a>`, `&dyn Error`).
	nonStaticParam bool
	// paramSyn stores the written syntax type of a parameter for E0521 checks.
	paramSyn syntax.Type
	// callPath is the path a local was bound to (`let f = S::<&'static
	// u32>;`), whose calls through the local are judged like direct ones.
	callPath *syntax.Path
	// assocOrigin records `(paramName, assocName)` when this local was
	// initialized from a trait method returning `Self::Assoc` on type param `T`.
	assocOrigin [2]string
	// mutPos is the position of the `mut` that declared this local (zero
	// for other bindings); mutUsed is set once a mutation needs that `mut`
	// (see unused_mut, noteMutUse).
	mutPos  syntax.Pos
	mutUsed bool
	// paramRef marks a `ref`/`ref mut` binding of a function or closure
	// parameter whose underlying parameter type is owned (not `&T`/`Box<&T>`).
	paramRef bool
	// monoClosure is an unannotated identity closure (`let f = &|y| y;`)
	// whose single lifetime is constrained if called with a local borrow.
	monoClosure  *syntax.ClosureExpr
	monoRetParam int
	monoEscaped  *checkVar
	// closureTuple holds the element closures of `let p = &(|y| y, |y| y);`.
	closureTuple []*syntax.ClosureExpr
	// isCow marks a local bound to `Cow::from(..)` / `Cow::Borrowed(..)`.
	isCow bool
	// guardedArm marks a binding from a `match` arm with a guard (its drop
	// order differs from unguarded arms).
	guardedArm bool
	// staticPointee marks a `&mut` variable/param whose pointee type mentions
	// `'static` (e.g. `x: &mut Option<&'static mut isize>`).
	staticPointee bool
	// hasStaticArg marks a variable/param whose written type mentions `'static`.
	hasStaticArg bool
	// hasStaticDynBox marks a local declared with a `'static` `Box<dyn ...>` type.
	hasStaticDynBox bool
	// matchTempAt is the position of a temporary match scrutinee borrowed by
	// this `ref` binding (`match Some(String::new()) { Some(ref m) => ... }`).
	matchTempAt syntax.Pos
	// pinTempAt is the position of a `pin!(...)` temporary bound to this local.
	pinTempAt syntax.Pos
	// isRefGuard marks a local bound to `RefCell::borrow()` / `borrow_mut()`
	// or a `Mutex`/`RwLock` guard, or a `Box` returned from a `FnMut() -> Box<T>`.
	isRefGuard bool
	// closureCapturesDrop marks a local holding a `move` closure that captured
	// a Drop value, so dropck sees its borrows when this local is dropped.
	closureCapturesDrop bool
}

// closureOf returns the closure expression e is, directly or through a
// local bound to one, and the number of locals visible to that closure's
// captures (those declared before it); nil when e is neither.
func (ck *checker) closureOf(e syntax.Expr) (*syntax.ClosureExpr, int) {
	if cl := closureArg(e); cl != nil {
		return cl, len(ck.vars)
	}
	pe, ok := e.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 || pe.Path.Global || pe.Path.QSelf != nil {
		return nil, 0
	}
	s := pe.Path.Segments[0]
	for i := len(ck.vars) - 1; i >= 0; i-- {
		if v := &ck.vars[i]; v.name == s.Name && v.mark == s.Mark {
			return v.closure, i
		}
	}
	return nil, 0
}

type outerVar struct {
	name    string
	mark    uint32
	mod     *Module
	inConst bool
}

type checker struct {
	in *Interp
	// privCtorCalls are calls of std tuple-struct constructors with private
	// fields (E0423), for the resolver-cycle rule (cycle_ice_extra.go).
	privCtorCalls []*syntax.CallExpr
	mod           *Module
	vars          []checkVar
	// outerVars are local variables of enclosing functions/blocks not usable
	// inside nested fn items (E0434) or const contexts (E0435).
	outerVars     []outerVar
	constBoundary int
	// generic parameter names in scope (type and const parameters).
	generics []string
	// lifetimes are the lifetime parameters in scope (items, impls, binders).
	ltScope []string
	file    *syntax.File
	// genericDecls are the generic parameter lists in scope (outermost
	// first), for their bounds.
	genericDecls []*syntax.Generics
	// boolInits holds, for a `&&`/`||` expression, the `let x;` locals
	// (by index) it definitely assigns when it evaluates to true ([0]) and
	// to false ([1]).
	boolInits map[syntax.Expr][2]map[int]bool
	// badUses holds the use trees (by position) of imports reported as
	// unresolved because a segment that must be a module is not one; they
	// define nothing (so no E0252 for them).
	badUses map[syntax.Pos]bool
	// selfScope counts the enclosing impls, traits and type definitions,
	// where `Self` names a type; outside them `Self::X` is E0433.
	selfScope int
	// selfGeneric is set while checking an impl, struct, enum or trait
	// whose `Self` depends on generic parameters (anonymous constants may
	// not name it).
	selfGeneric bool
	// methodProbe is set while judging a method call's name: associated
	// functions without `self` and constants do not count as methods.
	methodProbe bool
	// argDepth counts the call arguments being evaluated since the last
	// statement boundary (dangling pointer lint).
	argDepth int
	// closed caches closedCrate (0 unknown, 1 yes, -1 no).
	closed int8
	// sigStatic is set while checking a function body whose signature
	// (or impl header) mentions 'static: the bounds it implies are not
	// modelled, so E0310 is not judged there.
	sigStatic bool
	curSig    *syntax.FnSig
	curImpl   *syntax.ImplItem
	exprAssoc map[syntax.Expr][2]string
	wfSitePos syntax.Pos
	// topMacros holds the macro_rules! items written at module level of the
	// crate file (see moduleMacroMark).
	topMacros map[*syntax.MacroRulesItem]bool
	// closureMarks are the closure bodies being checked (innermost last):
	// locals below mark are declared outside, and reading one captures it.
	closureMarks []closureScope
	// capturing holds the types of closures that capture locals.
	capturing map[*Ty]bool
	// uniqueClosures holds the types of closures that are not Copy (see
	// closureScope.unique).
	uniqueClosures map[*Ty]bool
	// implTraitSeen holds the `impl Trait` positions already reported
	// (E0562).
	implTraitSeen map[syntax.Pos]bool
	// inBounds counts the generic bounds and where clauses being checked,
	// where `'_` and `&` without a lifetime are not allowed (E0637).
	inBounds int
	// inAsync is true inside an `async fn`, `async` block, or `async` closure.
	inAsync bool
	// loop is the loop context of the current body (break/continue).
	loop loopState
	// outerGenerics are the generic parameters of the items enclosing the
	// current one, which it cannot use (E0401).
	outerGenerics []string
	// deferred holds the errors of the current function that rustc reports
	// only when the body has no other errors (it borrow-checks and
	// unsafety-checks only bodies that type-check): E0373, and E0133 for
	// union fields.
	deferred     []CheckError
	pendingE0790 []CheckError
	// unionWrite is set while checking the target of a plain `=`, which may
	// write a union field without unsafe.
	unionWrite bool
	// patSource names the pattern position for E0530 ("let bindings",
	// "function parameters"; empty: "match bindings").
	patSource string
	// ifCtx records, for an `if` without `else` in a position whose
	// expectation is certain, whether it is `()` (true: rustc checks the
	// block against `()`, E0308) or none (false: E0317).
	ifCtx map[*syntax.IfExpr]bool
	// unitCtx marks the block-like expressions whose expected type is `()`
	// (see markUnit).
	unitCtx map[syntax.Expr]bool
	// mutClosures holds the types of closures that write or mutably borrow
	// a captured local: they implement FnMut, not Fn.
	mutClosures map[*Ty]bool
	// refAt is the position of a `&x`/`&mut x` whose operand, a local, is
	// being read: rustc reports a borrow of a moved value there.
	refAt syntax.Pos
	// inferredLocals holds the types the inference pass (run before the
	// checker walks a body) fixed for binding patterns.
	inferredLocals map[*syntax.IdentPat]*Ty
	// allCrates widens inference to every non-std crate's own items
	// (InferLocals over dependency bodies); `gorust check` judges only the
	// user crate.
	allCrates bool
	// inferredExprs holds the types it fixed for expressions.
	inferredExprs map[syntax.Expr]*Ty
	// immutScrut names the local not declared mut that the `match`/`let`
	// pattern being checked matches by value: `ref mut` bindings in it are
	// E0596.
	immutScrut string
	// scrutVar is 1 + the index of the local a `match`/`let` scrutinee is
	// rooted in (0: none), which its `ref mut` bindings borrow mutably.
	scrutVar int
	// initScope, when nonzero, is the number of locals in scope for a
	// `let` initializer inspected after its pattern bound (varIdx ignores
	// the pattern's own bindings).
	initScope int
	// derivedDefs are the main-crate ADTs with #[derive(...)] attributes,
	// checked for duplicate/conflicting derived impls in coherence.
	derivedDefs []*TypeDef
	// expandedItems holds items produced by macro_rules! expansions so
	// featureGates checks gated attributes/syntax produced by macros.
	expandedItems []syntax.Item
	// macroNames are the names mentioned in calls of macros other than the
	// read-only std ones in the current function (unused_mut skips them).
	macroNames map[string]bool
	// refPatOn is set while checking the pattern of a let, a for loop or a
	// fn parameter, where `&x` binding a non-Copy referent by value is
	// E0507, reported at refPatSite (the matched expression; zero for a
	// parameter, reported at the pattern).
	refPatOn   bool
	refPatSite syntax.Pos
	// guardVars is the range of vars a match arm's pattern binds while its
	// guard is checked, and guardScrut the scrutinee local plus one (0:
	// none): the guard may not move either (E0507).
	guardVars  [2]int
	guardScrut int
	// onceClosures holds the types of closures whose body moves a captured
	// local: they are only FnOnce, so a call moves them.
	onceClosures map[*Ty]bool
	// closureKinds holds the closures whose body makes them only FnMut or
	// FnOnce (E0525).
	closureKinds map[*syntax.ClosureExpr]string
	// closureMoves holds the first move of a captured local in the body of
	// each closure that moves one (see closureScope.moveAt).
	closureMoves map[*syntax.ClosureExpr]closureScope
	// closureMutBorrows holds the first mutable borrow/write of a captured
	// local in the body of each closure that mutates one.
	closureMutBorrows map[*syntax.ClosureExpr]closureScope
	// selfTy is the type `Self` names (nil outside impls and traits);
	// retTy is the declared return type of the innermost function or
	// closure body (nil when unknown).
	selfTy, retTy *Ty
	// retRef is set when the innermost function's written return type is
	// a reference (`&'a T`), also when its referent does not resolve.
	retRef bool
	// retSyntax is the written return type of the innermost function or
	// closure (with `Self::Assoc` resolved against curImpl).
	retSyntax syntax.Type
	// exprLoans holds loans returned from control-flow expressions (match,
	// if, block) recorded before their inner scopes pop.
	exprLoans map[syntax.Expr][]loan
	// closureBody is the BlockExpr body of the innermost closure (if any),
	// whose tail expression is checked by checkEscape before locals pop.
	closureBody *syntax.BlockExpr
	// closureNoCoerce is set when checking an unannotated closure in a
	// context that does not coerce its return value (e.g. `.map`, unannotated
	// `let`); closureRetRaw when the context expects a raw pointer return.
	closureNoCoerce   bool
	closureRetRaw     bool
	closureParamHints []*Ty
	// valueBlocks are blocks whose value is used, marked just before they
	// are checked; escTail holds the statements of the one being checked
	// while its tail is pending (see blockTailEscape).
	valueBlocks map[*syntax.BlockExpr]bool
	escTail     []syntax.Stmt
	// implSelf is the self type of the enclosing impl as written (nil
	// outside impls), for the region checker.
	implSelf syntax.Type
	// recursiveDone holds the types already reported as recursive (E0072).
	recursiveDone map[*TypeDef]bool
	// recursiveSeen and recursiveSteps bound one root's walk.
	recursiveSeen  map[*TypeDef]bool
	recursiveSteps int
	// crateAttrs and lintAttrs (one list per enclosing item) decide lint
	// levels; fnUnreachable is set when the current function has
	// unreachable code (rustc's liveness lints skip it).
	crateAttrs    []syntax.Attr
	lintAttrs     [][]syntax.Attr
	fnUnreachable bool
	errs          []CheckError
	// div is set when an unconditionally evaluated part of the current
	// statement diverges (has type `!`).
	div bool
	// unsafeCtx counts enclosing unsafe blocks and unsafe fn bodies;
	// rawBorrow is set while checking the operand of `&raw const/mut`, and
	// rawDeref is the `*p` that operand is (its deref is safe).
	unsafeCtx int
	// unsafeBlocks counts the enclosing unsafe blocks alone: an unsafe
	// operation directly in an unsafe fn body is linted by
	// unsafe_op_in_unsafe_fn.
	unsafeBlocks int
	// unsafeStack holds the open unsafe blocks of the body being checked,
	// unsafeDone those finished while an enclosing one is open
	// (unused_unsafe, see unusedunsafe.go).
	unsafeStack, unsafeDone []*unsafeRec
	// threadLocal is set while checking the items of a `thread_local!`.
	threadLocal int
	// scopeTrait is the trait of the enclosing impl or trait definition,
	// whose methods are in scope there.
	scopeTrait *TraitDef
	// autoSeen holds the auto-trait culprits already reported for captures
	// in the current function (rustc reports each predicate once).
	autoSeen map[string]bool
	// lenSeen holds the array lengths already checked to be usize.
	lenSeen   map[syntax.Expr]bool
	rawBorrow bool
	rawDeref  *syntax.UnaryExpr
	// noWF is set inside type alias definitions and where-clause/default types,
	// where rustc skips most well-formedness checks; inTypeAlias also skips
	// dyn-compatibility (E0038).
	noWF         bool
	inTypeAlias  bool
	whereTypePos syntax.Pos

	// Deduplication maps for E0391 cycle checks (rustc reports once per cycle).
	reportedConstCycle   map[any]bool
	reportedSuperCycle   map[*TraitDef]bool
	reportedImpliedCycle map[*TraitDef]bool
	reportedDefaultCycle map[traitParamKey]bool
	// inVec is set while checking the arguments of vec!: its repeat form
	// clones the element, so the element need not be Copy.
	inVec bool
	// constCtx names the constant context being checked ("constants",
	// "statics", "constant functions"; empty outside one): calls of user
	// functions not declared const are E0015 there.
	constCtx string
	// exprTys caches the type the checker gave each expression.
	exprTys map[syntax.Expr]*Ty
	// flow tracks moves within the current function body.
	flow flowState
	// macroLabels maps local macro_rules! definitions to labels in scope there.
	macroLabels map[*syntax.MacroRulesItem][]string
	// sigParamNames holds parameter names of the current fn/closure signature.
	sigParamNames []string
	// inGenericArg counts enclosing generic argument lists (where const params are valid).
	inGenericArg int
}

// closureScope is a closure body being checked.
type closureScope struct {
	mark     int  // len(vars) when the closure began
	captures bool // the body reads a local declared outside it
	move     bool // a `move` closure
	pos      syntax.Pos
	// unique is set when the body writes, mutably borrows or moves a local
	// declared outside it, or a move closure captures a non-Copy one: the
	// closure is then not Copy.
	unique bool
	// mutates is set when the body writes or mutably borrows a local
	// declared outside it (or calls such a closure): the closure is FnMut.
	mutates bool
	// moves is set when the body moves a captured local: the closure is
	// FnOnce, whose call needs no `mut` binding.
	moves bool
	// moveAt and moveVar are the first move of a captured local in the
	// body (E0507 when the closure must be Fn or FnMut).
	moveAt  syntax.Pos
	moveVar string
	// mutAt, mutVar and mutBorrow record the first mutable borrow or write
	// of a captured local in the body (E0596 when the closure must be Fn/AsyncFn).
	mutAt     syntax.Pos
	mutVar    string
	mutBorrow bool
}

// flowState is the move-tracking state of one function body.
type flowState struct {
	// moved maps the index (in vars) of a local moved by an earlier
	// statement to the position of the move.
	moved map[int]syntax.Pos
	// pending holds moves of the current statement, recorded at its end.
	pending []moveAt
	// branchMoves are moves made in conditionally evaluated parts of the
	// current statement (maybe moved), recorded at its end.
	branchMoves []moveAt
	// partMoved holds the fields moved out of locals by earlier statements
	// of straight-line code; pendingParts those of the current statement.
	partMoved    map[int][]partMove
	pendingParts []partMove
	// placeOnly is set while evaluating `x` in `let _ = x;`, not a use.
	placeOnly bool
	// scrutRead is set while evaluating a plain-path scrutinee of a
	// destructuring let, match or if-let: the pattern uses only the parts
	// it binds, so a partially moved local is not used whole there.
	scrutRead bool
	// partsRead is set while evaluating such a scrutinee when the pattern's
	// accesses are checked part by part afterwards (accessParts).
	partsRead bool
	// scrutAt is the last binding (in written order) of the pattern such a
	// scrutinee is matched against: rustc reports a use of a moved
	// scrutinee there.
	scrutAt syntax.Pos
	// loopReported holds move positions already reported as moves in a
	// previous loop iteration.
	loopReported map[syntax.Pos]bool
	// contPending holds, by move position, the E0382s for moves reaching
	// a `continue` not yet reported at a later use (see contMovesAfter).
	contPending map[syntax.Pos]contCand
	// partial is set while a destructuring let moves its initializer
	// (only the bound fields move).
	partial bool
	// borrows are the live `let r = &[mut] x;` borrows; frames the
	// statement lists being checked (innermost last).
	borrows []borrowRec
	// heldLoans records borrows stored inside non-reference locals (e.g.
	// `let a = Foo(&s);`, `let rows = Rows(&stmt);`) for E0597 checks without
	// affecting E0499/E0502/E0505/E0506 conflict checking.
	heldLoans []borrowRec
	// origins numbers the loans created so far (borrowRec.origin).
	origins int
	// calls numbers the calls whose argument loans are being tracked.
	calls int
	// readSet marks that the next read of local readRoot is the root of
	// a field/index chain reading only readPath (see projBase).
	readSet  bool
	readRoot int
	readPath []string
	// borrowRead marks that the next read of a local borrows it (a format
	// macro argument, an autoref method receiver) rather than using it.
	borrowRead readKind
	// fruPos is the struct literal whose `..base` is being read.
	fruPos syntax.Pos
	frames []stmtFrame
	// closure counts enclosing closure bodies.
	closure int
	// escapes are `r = &x;` assignments to outer references (E0597).
	escapes []escapeRec
	// matchTempEscapes are assignments of temporary match-scrutinee `ref`
	// bindings or let-extended temporaries to outer variables (E0716).
	matchTempEscapes []matchTempEscape
	// staticCopyUsed tracks locals/fields of types with `impl Copy for Foo<'static>`
	// used by value more than once (E0597).
	staticCopyUsed map[staticCopyKey]bool
	// loopBodyBlock/loopCond/loopBodyMark track the active loop body for
	// back-edge escape checking in endLoopBodyEscapes.
	loopBodyBlock *syntax.BlockExpr
	loopCond      syntax.Expr
	loopBodyMark  int
	// cond counts enclosing conditionally evaluated parts (cut).
	cond int
	// unreachable is set after a diverging statement of the current block.
	unreachable bool
	// currentArgs holds the arguments of a method call (or LHS of assignment)
	// while checking borrow conflicts (`v.push(tail[0])`, `y.a = x`).
	currentArgs    []syntax.Expr
	currentArgsAll bool
	// inReturnExpr is set to `e.X` while checking `return e.X`: non-Drop
	// borrows and iterators cannot be used after the return executes.
	inReturnExpr syntax.Expr
	// inMacro counts enclosing expanded statement/expression macros.
	inMacro int
}

// popVars ends the scope of the locals from index mark on.
func (ck *checker) popVars(mark int) {
	ck.unusedMut(mark)
	ck.endScope(mark)
	ck.endMatchTempEscapes(mark)
	for i := range ck.flow.partMoved {
		if i >= mark {
			delete(ck.flow.partMoved, i)
		}
	}
	for i := range ck.flow.moved {
		if i >= mark {
			delete(ck.flow.moved, i)
		}
	}
	if len(ck.flow.pending) > 0 {
		var kept []moveAt
		for _, m := range ck.flow.pending {
			if m.idx < mark {
				kept = append(kept, m)
			}
		}
		ck.flow.pending = kept
	}
	if len(ck.flow.branchMoves) > 0 {
		var kept []moveAt
		for _, m := range ck.flow.branchMoves {
			if m.idx < mark {
				kept = append(kept, m)
			}
		}
		ck.flow.branchMoves = kept
	}
	if len(ck.flow.pendingParts) > 0 {
		var kept []partMove
		for _, m := range ck.flow.pendingParts {
			if m.idx < mark {
				kept = append(kept, m)
			}
		}
		ck.flow.pendingParts = kept
	}
	kept := ck.flow.borrows[:0]
	for _, b := range ck.flow.borrows {
		if b.ref < mark && b.target < mark {
			kept = append(kept, b)
		}
	}
	ck.flow.borrows = kept
	keptHeld := ck.flow.heldLoans[:0]
	for _, b := range ck.flow.heldLoans {
		if b.ref < mark && b.target < mark {
			keptHeld = append(keptHeld, b)
		}
	}
	ck.flow.heldLoans = keptHeld
	ck.vars = ck.vars[:mark]
}

// checkCrate statically checks the items of the user crate parsed as f.
func (in *Interp) checkCrate(c *Crate, f *syntax.File) []CheckError {
	ck := &checker{in: in, file: f, mod: c.Root, crateAttrs: f.Attrs, topMacros: topMacroItems(f.Items, nil)}
	for _, a := range f.Attrs {
		if a.Inner && a.Path == "recursion_limit" {
			if badLimit(a) {
				// rustc reads the limit before anything else and stops there.
				ck.errorf(a.Pos, "", "`limit` must be a non-negative integer")
				return ck.errs
			}
			if n := limitValue(a); n > 0 {
				in.g.recursionLimit = n
			}
		}
	}
	ck.macroMatchers(f)
	ck.items(f.Items)
	ck.imports()
	ck.duplicateImports()
	ck.duplicateDefs(f)
	ck.attrShapes(f)
	ck.unsafeAttrLint(f.Items)
	ck.unknownLints(f)
	ck.macrosBeforeDefinition(f)
	ck.coherence(f.Attrs)
	ck.featureGates(f)
	ck.sourceLints(f)
	ck.checkHRTB(f)
	ck.checkFnMutEscapes(f)
	ck.checkResolveExtra(c, f)
	ck.checkConstPatExtra(f)
	ck.checkTraitItemExtra(f)
	ck.checkLifetimeTypeExtra(f)
	ck.checkNoncodeExtra(f)
	ck.checkLongtailExtra(f)
	ck.checkTypesRound3Extra(f)
	ck.checkTraitsRound3Extra(f)
	ck.checkNoncodeBorrowRound3Extra(f)
	ck.checkWrongCodeExtra(c, f)
	ck.checkMacroWcodeExtra(c, f)
	ck.checkFinalAcceptExtra(c, f)
	ck.checkSemanticWCodeExtra(c, f)
	ck.checkRecoverSemanticExtra(f)
	ck.checkHasherUnstableImpls(f)
	if ck.resolverCycle(f) {
		// rustc aborts with only the cycle (rust#151358).
		return []CheckError{{Code: "E0391", Msg: "cycle detected when getting the resolver for lowering"}}
	}
	sort.SliceStable(ck.errs, func(i, j int) bool {
		a, b := ck.errs[i].Pos, ck.errs[j].Pos
		return a.Line < b.Line || a.Line == b.Line && a.Col < b.Col
	})
	return ck.errs
}

// errorf records an error. Like rustc, an identical diagnostic (same
// position, code and message) is reported once.
func (ck *checker) errorf(pos syntax.Pos, code, format string, args ...any) {
	e := CheckError{Pos: pos, Code: code, Msg: fmt.Sprintf(format, args...)}
	for _, x := range ck.errs {
		if x == e {
			return
		}
	}
	ck.errs = append(ck.errs, e)
}

// imports reports `use` paths into the user crate that resolve to nothing
// (E0432). Paths into std are not checked: gorust's std is incomplete.
func (ck *checker) imports() {
	in := ck.in
	for _, u := range in.g.emptyUses {
		ck.importPrefixes(u, true)
	}
	for _, u := range in.g.uses {
		if ck.importPrefixes(u, false) {
			continue
		}
		if strings.HasPrefix(u.path[0], "$") {
			continue
		}
		if len(u.path) == 1 {
			// `use m;` naming a textually scoped macro_rules! macro.
			if md, ok := u.mod.Crate.Root.Macros[u.path[0]]; ok && md.importPath == nil {
				continue
			}
		}
		head := &importRef{Path: u.path[:1], From: u.mod}
		if u.path[0] == "" && len(u.path) > 1 {
			head.Path = u.path[:2]
		}
		intoStd := false
		ck.guard(func() {
			switch h := in.resolveImport(head, nsType).(type) {
			case *Module:
				intoStd = h.Crate == in.g.std
			case *TypeDef:
				intoStd = h.Mod == nil || h.Mod.Crate == in.g.std
			case *TraitDef:
				intoStd = h.Mod == nil || h.Mod.Crate == in.g.std
			}
		})
		if intoStd {
			continue
		}
		ir := &importRef{Path: u.path, From: u.mod}
		found := false
		ck.guard(func() {
			if u.glob {
				found = in.resolveImport(ir, nsType) != nil
				return
			}
			found = in.resolveImport(ir, nsType) != nil || in.resolveImport(ir, nsValue) != nil ||
				in.resolveMacroDef(&MacroDef{Name: u.path[len(u.path)-1], importPath: u.path, importFrom: u.mod}) != nil
		})
		last := u.path[len(u.path)-1]
		if !found && (len(u.path) > 1 && u.path[0] == last && (!ck.closedCrate() || ck.in.lookupName(u.mod, last, nsType) != nil) || len(u.path) == 1 && ck.macroDefined(u.mod.Crate.Root, last)) {
			// `use Same::Same` (an import naming its own prefix) and macros
			// defined by expansions are resolved by rustc in ways the
			// loader does not model.
			found = true
		}
		if !found {
			if len(u.path) >= 3 && u.path[0] != "" && u.path[0] != "crate" && u.path[0] != "self" && u.path[0] != "super" {
				var ent any
				ck.quiet(func() { ent = in.resolveImport(&importRef{Path: u.path[:1], From: u.mod}, nsType) })
				if ent == nil {
					ck.errorf(u.segAt(0), "E0433", "cannot find module or crate `%s` in this scope", u.path[0])
					continue
				}
			}
			ck.errorf(ck.unresolvedImportPos(u), "E0432", "unresolved import `%s`", strings.Join(u.path, "::"))
		} else if !u.glob {
			ck.checkPathPrivacy(u.mod, u.path, u.segPos, false, -1, u.leaf)
			ck.useAmbiguity(u)
		} else {
			ck.checkPathPrivacy(u.mod, u.path, u.segPos, false, nsType, u.leaf)
		}
	}
}

// unresolvedImportPos is where rustc reports an unresolved import: the
// first segment of its path that names nothing, or the use tree when only
// the last one does.
func (ck *checker) unresolvedImportPos(u useRecord) syntax.Pos {
	for k := 1; k < len(u.path); k++ {
		if u.path[k-1] == "" {
			continue
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolveImport(&importRef{Path: u.path[:k], From: u.mod}, nsType) })
		if ent == nil {
			return u.segAt(k - 1)
		}
	}
	return u.leaf
}

// importPrefixes reports E0432 for an import whose segments that must name
// a module (every one before the last; also the last of a glob, a
// `{self}` or an empty `{}` import) do not: a struct, type alias, variant
// or function (`use S::new;`, `use E::V::{self};`), a module glob-imported
// into itself (`use self::*;`), a missing root module of std, core or
// alloc (`use std::bar::x;`), and, for empty imports, any segment naming
// nothing. Other unresolved imports are left to imports(). Std's items are
// not judged. It returns whether it reported (the import then defines
// nothing).
func (ck *checker) importPrefixes(u useRecord, empty bool) bool {
	in := ck.in
	n := len(u.path)
	if n > 1 && u.path[0] == u.path[n-1] {
		// `use Same::Same`: skip only when the prefix does not directly resolve to a non-module trait/struct.
		if _, isTr := in.lookupName(u.mod, u.path[0], nsType).(*TraitDef); !isTr {
			return false
		}
	}
	must := n - 1
	if u.glob || u.self {
		must = n
	}
	markBad := func() bool {
		if ck.badUses == nil {
			ck.badUses = map[syntax.Pos]bool{}
		}
		ck.badUses[u.leaf] = true
		return true
	}
	report := func(k int, detail string) bool {
		msg := "unresolved import `" + strings.Join(u.path[:k], "::") + "`"
		if detail != "" {
			msg += ": " + detail
		}
		ck.errorf(u.segAt(k-1), "E0432", "%s", msg)
		return markBad()
	}
	// Check invalid keyword positions and overflowing `super` in `use` paths (E0433).
	if n >= 2 && u.path[0] == "" && (u.path[1] == "super" || u.path[1] == "crate") {
		ck.errorf(u.segAt(1), "E0433", "global paths cannot start with `%s`", u.path[1])
		return markBad()
	}
	for k := 1; k < n; k++ {
		seg := u.path[k]
		switch {
		case seg == "":
			// Nested `::` inside a use group (`use foo::{::bar}`).
			if u.path[0] != "" && u.path[0] != "crate" && u.path[0] != "self" && u.path[0] != "super" {
				var ent any
				ck.quiet(func() { ent = in.resolveImport(&importRef{Path: u.path[:1], From: u.mod}, nsType) })
				if ent == nil {
					ck.errorf(u.segAt(0), "E0433", "cannot find module or crate `%s` in this scope", u.path[0])
					return markBad()
				}
			}
			ck.errorf(u.segAt(k), "E0433", "the crate root in paths can only be used in start position")
			return markBad()
		case seg == "crate":
			ck.errorf(u.segAt(k), "E0433", "`crate` in paths can only be used in start position")
			return markBad()
		case seg == "super" && u.path[k-1] != "super":
			ck.errorf(u.segAt(k), "E0433", "`super` in paths can only be used in start position")
			return markBad()
		case strings.HasPrefix(seg, "$"):
			if k < n-1 {
				ck.errorf(u.segAt(k), "E0433", "`$crate` in paths can only be used in start position")
			} else {
				ck.errorf(u.segAt(k), "", "`$crate` in paths can only be used in start position")
			}
			return markBad()
		case seg == "self" && k < n-1:
			ck.errorf(u.segAt(k), "", "`self` in paths can only be used in start position or last position")
			return markBad()
		}
	}
	if n > 0 && u.path[0] == "super" {
		m := realModule(u.mod)
		start := m
		for k := 0; k < n && u.path[k] == "super"; k++ {
			if m == nil || m.Parent == nil {
				if start != nil {
					ck.errorf(u.segAt(k), "E0433", "too many leading `super` keywords within `%s`: this `super` would go above the crate root", crateRelPath(start))
				}
				return markBad()
			}
			m = realModule(m.Parent)
		}
	}
	off := 0
	if n > 0 && u.path[0] == "" {
		off = 1
	}
	if off < n {
		if root := u.path[off]; root == "std" || root == "core" || root == "alloc" {
			var head any
			ck.quiet(func() { head = in.resolveImport(&importRef{Path: u.path[:off+1], From: u.mod}, nsType) })
			if m, ok := head.(*Module); ok && m.Crate == in.g.std {
				if must >= off+2 {
					if name := u.path[off+1]; !realStdModules[root][name] && !stdHiddenModules[name] {
						return report(off+2, "could not find `"+name+"` in `"+root+"`")
					}
				}
				return false
			}
		}
	}
	for k := 1; k <= must; k++ {
		name := u.path[k-1]
		if name == "" || strings.HasPrefix(name, "$") {
			continue
		}
		var ent any
		ck.quiet(func() { ent = in.resolveImport(&importRef{Path: u.path[:k], From: u.mod}, nsType) })
		switch e := ent.(type) {
		case nil:
			if empty || k == n {
				return report(k, "")
			}
			return false // left to imports()
		case *Module:
			if u.glob && k == n && !u.mod.isBlock && e == u.mod {
				// rustc points at the start of the path.
				ck.errorf(u.segAt(0), "E0432", "unresolved import `%s::*`: cannot glob-import a module into itself", strings.Join(u.path, "::"))
				if ck.badUses == nil {
					ck.badUses = map[syntax.Pos]bool{}
				}
				ck.badUses[u.leaf] = true
				return true
			}
		case *TraitDef:
			if k < n-1 && e.Mod != nil && e.Mod.Crate == in.g.main {
				return report(k, "`"+name+"` is a trait, not a module")
			}
		case *TypeDef:
			if k >= 2 && ck.importAmbiguous(&importRef{Path: u.path[:k], From: u.mod}, nsType) {
				ck.errorf(u.segAt(k-1), "E0659", "`%s` is ambiguous", name)
				return markBad()
			}
			if e.Kind == TDEnum {
				continue
			}
			if e.Mod == nil || e.Mod.Crate != in.g.main {
				return false
			}
			return report(k, "`"+name+"` is not a module")
		case *TypeAlias:
			if e.Mod == nil || e.Mod.Crate != in.g.main {
				return false
			}
			return report(k, "`"+name+"` is a type alias, not a module")
		case *VariantDef:
			if e.Def == nil || e.Def.Mod == nil || e.Def.Mod.Crate != in.g.main {
				return false
			}
			return report(k, "`"+name+"` is a variant, not a module")
		default:
			return false // not judged
		}
	}
	return false
}

// macroDefined reports whether a macro_rules! macro named name is defined
// in any module of the crate rooted at root.
func (ck *checker) macroDefined(root *Module, name string) bool {
	seen := map[*Module]bool{}
	var walk func(m *Module) bool
	walk = func(m *Module) bool {
		if seen[m] {
			return false
		}
		seen[m] = true
		if md, ok := m.Macros[name]; ok && md.importPath == nil {
			return true
		}
		for _, t := range m.Types {
			if c, ok := t.(*Module); ok && c.Parent == m && walk(c) {
				return true
			}
		}
		return false
	}
	return walk(root)
}

// guard runs f, turning a compile error raised by the interpreter's
// resolver or macro expander into a reported error.
func (ck *checker) guard(f func()) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*CompileError); ok && e.Opaque {
				return
			}
			if e, ok := r.(*CompileError); ok && !e.Fatal {
				code := e.Code
				if code == "" && !e.NoCode {
					code = "E0000"
				}
				ck.errorf(e.Pos, code, "%s", e.Msg)
				return
			}
			panic(r)
		}
	}()
	f()
}

func (ck *checker) frame() *Frame {
	fr := &Frame{mod: ck.mod}
	if ck.selfTy.known() {
		fr.selfTy = ck.selfTy // `offset_of!(Self, f)` in an impl
	}
	return fr
}

// ---------------------------------------------------------------------------
// Items

func (ck *checker) items(items []syntax.Item) {
	for _, it := range items {
		ck.item(it)
	}
}

func (ck *checker) item(it syntax.Item) {
	if attrs := itemAttrs(it); !ck.in.cfgAttrs(attrs) || hasAttr(attrs, "test") || hasAttr(attrs, "bench") {
		return // test functions are not compiled outside `--test`
	}
	ck.lintAttrs = append(ck.lintAttrs, itemAttrs(it))
	defer func() { ck.lintAttrs = ck.lintAttrs[:len(ck.lintAttrs)-1] }()
	// Items do not see the locals of an enclosing function.
	savedVars, savedGen, savedSelf, savedRet, savedUnsafe, savedImpl, savedBlocks := ck.vars, ck.generics, ck.selfTy, ck.retTy, ck.unsafeCtx, ck.implSelf, ck.unsafeBlocks
	savedOuterVars, savedCB := ck.outerVars, ck.constBoundary
	if _, isMod := it.(*syntax.ModItem); isMod {
		ck.outerVars, ck.constBoundary = nil, 0
	} else {
		isConstItem := false
		switch it.(type) {
		case *syntax.ConstItem, *syntax.StaticItem, *syntax.EnumItem:
			isConstItem = true
		}
		if len(savedVars) > 0 {
			ov := make([]outerVar, len(savedOuterVars), len(savedOuterVars)+len(savedVars))
			copy(ov, savedOuterVars)
			for _, v := range savedVars {
				if slices.Contains(savedGen, v.name) {
					continue // generic const params belong to outerGenerics (E0401)
				}
				ov = append(ov, outerVar{name: v.name, mark: v.mark, mod: v.mod, inConst: isConstItem})
			}
			ck.outerVars = ov
		}
		if isConstItem {
			ck.constBoundary++
		} else if _, isFn := it.(*syntax.FnItem); isFn {
			ck.constBoundary = 0
		}
	}
	ck.vars, ck.selfTy, ck.retTy, ck.unsafeCtx, ck.implSelf, ck.unsafeBlocks = nil, nil, nil, 0, nil, 0
	savedUStack, savedUDone := ck.unsafeStack, ck.unsafeDone
	ck.unsafeStack, ck.unsafeDone = nil, nil
	defer func() { ck.unsafeStack, ck.unsafeDone = savedUStack, savedUDone }()
	// Nor its generic parameters: using one is E0401.
	savedOuter := ck.outerGenerics
	ck.outerGenerics = append(append([]string(nil), savedOuter...), ck.generics...)
	ck.generics = nil
	savedLoop := ck.loop
	ck.loop = loopState{outerLabels: ck.collectLabels()}
	defer func() { ck.loop = savedLoop }()
	defer func() {
		ck.unsafeCtx, ck.implSelf, ck.unsafeBlocks, ck.outerGenerics = savedUnsafe, savedImpl, savedBlocks, savedOuter
		ck.outerVars, ck.constBoundary = savedOuterVars, savedCB
	}()
	defer func() { ck.vars, ck.generics, ck.selfTy, ck.retTy = savedVars, savedGen, savedSelf, savedRet }()
	ck.checkVis(itemVis(it))
	ck.signaturePlaceholders(it, false)
	ck.ffiItem(it)
	switch it := it.(type) {
	case *syntax.FnItem:
		ck.freeSelfParam(&it.Sig)
		ck.checkMainTermination(it)
		ck.fn(&it.Sig, it.Body)
	case *syntax.StructItem:
		ck.selfScope++
		savedSG := ck.selfGeneric
		ck.selfGeneric = len(it.Generics.Params) > 0
		defer func() { ck.selfScope--; ck.selfGeneric = savedSG }()
		ck.withGenerics(&it.Generics, func() {
			ck.genericsDecl(&it.Generics)
			ck.checkStructSelfWF(&it.Generics)
			ck.fields(it.Fields, !it.Union, it.Pos)
			if !it.Union && hasPackedAttr(it.Attrs) && len(it.Fields) > 0 {
				// A packed struct's unsized tail must not potentially need drop:
				// a bare `?Sized` type parameter (not wrapped in ManuallyDrop)
				// requires Sized so dropping can move the unaligned field.
				last := it.Fields[len(it.Fields)-1]
				if name := bareParam(last.Type); name != "" && ck.maybeUnsizedParam(name) {
					ck.unsizedErr(&Ty{K: TyParam, Name: name}, last.Type, it.Pos)
				}
			}
			for _, f := range it.Fields {
				ck.checkFieldLifetimes(f.Type, it.Pos)
				ck.staticRefs(f.Type, false)
			}
			ck.checkDerives(it.Name, &it.Generics, [][]syntax.Field{it.Fields}, false, it.NamePos)
			ck.recursiveItem(it.Name, it, it.Pos)
			ck.unusedParams(&it.Generics, [][]syntax.Field{it.Fields})
		})
	case *syntax.EnumItem:
		ck.selfScope++
		savedSG := ck.selfGeneric
		ck.selfGeneric = len(it.Generics.Params) > 0
		defer func() { ck.selfScope--; ck.selfGeneric = savedSG }()
		ck.withGenerics(&it.Generics, func() {
			ck.genericsDecl(&it.Generics)
			ck.checkStructSelfWF(&it.Generics)
			for _, v := range it.Variants {
				if ck.in.cfgAttrs(v.Attrs) {
					ck.fields(v.Fields, false, it.Pos)
					for _, f := range v.Fields {
						ck.checkFieldLifetimes(f.Type, it.Pos)
						ck.staticRefs(f.Type, false)
					}
				}
			}
			var lists [][]syntax.Field
			for _, v := range it.Variants {
				if ck.in.cfgAttrs(v.Attrs) {
					lists = append(lists, v.Fields)
				}
			}
			ck.checkDerives(it.Name, &it.Generics, lists, true, it.NamePos)
			ck.recursiveItem(it.Name, it, it.Pos)
			ck.unusedParams(&it.Generics, lists)
			ck.discriminants(it)
			ck.enumDiscStructCycle(it)
		})
	case *syntax.TypeAliasItem:
		ck.noWF = true
		ck.inTypeAlias = true
		ck.withGenerics(&it.Generics, func() {
			ck.genericsDecl(&it.Generics)
			ck.bounds(it.Bounds)
			ck.ty(it.Type)
			ck.checkFieldLifetimes(it.Type, it.Pos)
		})
		ck.inTypeAlias = false
		ck.noWF = false
	case *syntax.ImplItem:
		ck.selfScope++
		savedSG := ck.selfGeneric
		ck.selfGeneric = len(it.Generics.Params) > 0 || mentionsAnonLifetime(it.SelfTy)
		defer func() { ck.selfScope--; ck.selfGeneric = savedSG }()
		ck.dupImplItems(it)
		saved := ck.scopeTrait
		savedCurImpl := ck.curImpl
		defer func() { ck.scopeTrait = saved; ck.curImpl = savedCurImpl }()
		ck.scopeTrait = nil
		ck.curImpl = it
		if it.Trait != nil {
			ck.quiet(func() { ck.scopeTrait, _ = ck.in.resolvePathIn(it.Trait, nsType, ck.mod, nil).(*TraitDef) })
		}
		ck.withGenerics(&it.Generics, func() {
			ck.genericsDecl(&it.Generics)
			ck.ty(it.SelfTy)
			ck.selfTy = ck.resolve(it.SelfTy)
			ck.implSelf = it.SelfTy
			if it.Trait != nil {
				ck.typePath(it.Trait, true)
				ck.checkTypeArgCount(it.Trait)
				ck.missingTraitItems(it)
				ck.implAutoSupertraits(it)
				if ck.scopeTrait != nil {
					ck.implTraitBounds(it, ck.scopeTrait)
				}
			}
			ck.implConformance(it)
			ck.implSized(it)
			ck.checkImplExtra(it)
			for _, sub := range it.Items {
				ck.assocItem(sub)
			}
		})
	case *syntax.TraitItem:
		ck.selfScope++
		savedSG := ck.selfGeneric
		ck.selfGeneric = true
		defer func() { ck.selfScope--; ck.selfGeneric = savedSG }()
		saved := ck.scopeTrait
		defer func() { ck.scopeTrait = saved }()
		ck.scopeTrait, _ = ck.in.lookupName(ck.mod, it.Name, nsType).(*TraitDef)
		ck.withGenerics(&it.Generics, func() {
			ck.selfTy = &Ty{K: TyParam, Name: "Self"}
			ck.genericsDecl(&it.Generics)
			ck.bounds(it.Supertraits)
			ck.traitCycles(ck.scopeTrait)
			ck.checkTraitItemDeclExtra(it)
			for _, sub := range it.Items {
				ck.assocItem(sub)
			}
		})
	case *syntax.ConstItem:
		ck.withGenerics(&it.Generics, func() {
			ck.ty(it.Type)
			ck.noImplTrait(it.Type, "const types")
			ck.requireSized(it.Type, it.Pos)
			ck.inConst("constants", func() { ck.initExpr(it.Value, it.Type) })
			ck.checkConstDerefCoerce(it.Value, it.Type, "constants")
			ck.checkConstExprDrops(it.Value, nil)
			ck.checkConstInteriorMut(it.Value)
			var cd *ConstDef
			if it.Name != "_" {
				if c, ok := ck.mod.Values[it.Name].(*ConstDef); ok && c.Expr == it.Value {
					cd = c
				}
			}
			ck.constEvalDef(cd, it.Value, it.Type, false, it.Pos)
		})
	case *syntax.StaticItem:
		ck.ty(it.Type)
		ck.noImplTrait(it.Type, "static types")
		ck.requireSized(it.Type, it.Pos)
		ck.checkGlobalAllocator(it)
		if !it.Mut && ck.threadLocal == 0 {
			// A shared static is reachable from every thread.
			if c := ck.autoCulprit(ck.resolve(it.Type), "Sync"); c != nil {
				ck.autoErr(typePos(it.Type), c)
			}
		}
		if ck.threadLocal > 0 {
			ck.initExpr(it.Value, it.Type) // thread_local! initializers run lazily
		} else {
			ck.inConst("statics", func() { ck.initExpr(it.Value, it.Type) })
			ck.checkConstDerefCoerce(it.Value, it.Type, "statics")
			ck.checkConstExprDrops(it.Value, nil)
			ck.checkConstInteriorMut(it.Value)
			var cd *ConstDef
			if c, ok := ck.mod.Values[it.Name].(*ConstDef); ok && c.Expr == it.Value {
				cd = c
			}
			ck.constEvalDef(cd, it.Value, it.Type, true, it.Pos)
			ck.staticInit(it)
		}
	case *syntax.ExternBlockItem:
		for _, sub := range it.Items {
			if f, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(f.Attrs) {
				ck.freeSelfParam(&f.Sig)
				ck.externFnQualifiers(it, f)
				ck.fn(&f.Sig, nil)
				if f.Body != nil {
					ck.errorf(f.Sig.NamePos, "", "incorrect function inside `extern` block")
				}
			}
			if s, ok := sub.(*syntax.StaticItem); ok && ck.in.cfgAttrs(s.Attrs) {
				ck.ty(s.Type)
				if u := ck.unsizedTy(s.Type); u != nil {
					ck.errorf(s.Pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(u))
				}
			}
			if mi, ok := sub.(*syntax.MacroItem); ok && ck.in.cfgAttrs(mi.Attrs) && ck.in.findMacro(mi.Mac.Path, ck.mod) != nil {
				ck.guard(func() { ck.in.expandItemMacro(mi.Mac, ck.mod) })
			}
		}
	case *syntax.ModItem:
		if !it.Inline {
			return
		}
		child, ok := ck.mod.Types[it.Name].(*Module)
		if !ok {
			return
		}
		saved := ck.mod
		ck.mod = child
		ck.items(it.Items)
		ck.mod = saved
	case *syntax.MacroRulesItem:
		ck.recordMacroLabels(it)
	case *syntax.MacroItem:
		var items []syntax.Item
		ck.guard(func() { items = ck.in.expandItemMacro(it.Mac, ck.mod) })
		ck.expandedItems = append(ck.expandedItems, items...)
		if isThreadLocal(it.Mac) {
			ck.threadLocal++
			defer func() { ck.threadLocal-- }()
		}
		ck.items(items)
	}
}

// freeSelfParam reports a `self` parameter of a function that is not an
// associated function (a free function or a foreign one).
func (ck *checker) freeSelfParam(sig *syntax.FnSig) {
	if sig.SelfParam != nil {
		ck.errorf(sig.SelfParam.Pos, "", "`self` parameter is only allowed in associated functions")
	}
}

// externFnQualifiers reports the qualifiers a foreign function cannot
// have: `const`, `async`, and `unsafe`/`safe` in a block not written
// `unsafe extern`. rustc points at the qualifier, which starts the item when
// it has no visibility.
func (ck *checker) externFnQualifiers(eb *syntax.ExternBlockItem, f *syntax.FnItem) {
	if f.Vis.Pub {
		return
	}
	switch {
	case f.Sig.Const:
		ck.errorf(f.Pos, "", "functions in `extern` blocks cannot have `const` qualifier")
	case f.Sig.Async:
		ck.errorf(f.Pos, "", "functions in `extern` blocks cannot have `async` qualifier")
	case (f.Sig.Unsafe || f.Sig.Safe) && !eb.Unsafe:
		ck.errorf(f.Pos, "", "items in `extern` blocks without an `unsafe` qualifier cannot have safety qualifiers")
	}
}

func (ck *checker) assocItem(it syntax.Item) {
	if !ck.in.cfgAttrs(itemAttrs(it)) {
		return
	}
	ck.lintAttrs = append(ck.lintAttrs, itemAttrs(it))
	defer func() { ck.lintAttrs = ck.lintAttrs[:len(ck.lintAttrs)-1] }()
	ck.checkVis(itemVis(it))
	ck.signaturePlaceholders(it, true)
	ck.ffiItem(it)
	switch it := it.(type) {
	case *syntax.FnItem:
		saved, savedCB := ck.vars, ck.constBoundary
		ck.vars, ck.constBoundary = nil, 0
		ck.fn(&it.Sig, it.Body)
		ck.vars, ck.constBoundary = saved, savedCB
	case *syntax.ConstItem:
		ck.ty(it.Type)
		ck.requireSized(it.Type, it.Pos)
		ck.constBoundary++
		ck.inConst("constants", func() { ck.initExpr(it.Value, it.Type) })
		ck.checkConstExprDrops(it.Value, nil)
		ck.checkConstInteriorMut(it.Value)
		ck.constBoundary--
		ck.assocConstCycle(it)
	case *syntax.TypeAliasItem:
		ck.withGenerics(&it.Generics, func() {
			ck.genericsDecl(&it.Generics)
			ck.bounds(it.Bounds)
			ck.ty(it.Type)
			ck.checkAssocTypeUnderscoreLt(it.Type)
			ck.checkFieldLifetimes(it.Type, it.Pos)
			ck.checkImplAssocOutlives(it)
		})
	case *syntax.MacroRulesItem:
		ck.recordMacroLabels(it)
	case *syntax.MacroItem:
		var items []syntax.Item
		ck.guard(func() { items = ck.in.expandItemMacro(it.Mac, ck.mod) })
		ck.expandedItems = append(ck.expandedItems, items...)
		for _, sub := range items {
			ck.assocItem(sub)
		}
	}
}

func (ck *checker) withGenerics(g *syntax.Generics, f func()) {
	saved, savedLts := ck.generics, ck.ltScope
	for _, p := range g.Params {
		if p.Kind != syntax.LifetimeParam {
			ck.generics = append(ck.generics, p.Name)
		} else {
			ck.ltScope = append(ck.ltScope, p.Name)
		}
	}
	ck.genericDecls = append(ck.genericDecls, g)
	f()
	ck.genericDecls = ck.genericDecls[:len(ck.genericDecls)-1]
	ck.generics, ck.ltScope = saved, savedLts
}

// lifetime reports E0261 when the lifetime name used at pos is not
// declared by an enclosing item, impl or `for<..>` binder.
func (ck *checker) lifetime(name string, pos syntax.Pos) {
	if name == "'_" && ck.inBounds > 0 && pos.Line > 0 {
		ck.errorf(pos, "E0637", "`'_` cannot be used here")
		return
	}
	if name == "" || name == "'static" || name == "'_" || name == "use" || pos.Line == 0 {
		return
	}
	for _, l := range ck.ltScope {
		if l == name {
			return
		}
	}
	ck.errorf(pos, "E0261", "use of undeclared lifetime name `%s`", name)
}

// paramMayBeCopy reports whether the type parameter name in scope may be
// Copy (see paramMayHave).
func (ck *checker) paramMayBeCopy(name string) bool {
	return ck.paramMayHave(name, ck.stdTrait("marker", "Copy"))
}

func (ck *checker) fn(sig *syntax.FnSig, body *syntax.BlockExpr) {
	errsBefore := len(ck.errs)
	savedSeen := ck.autoSeen
	ck.autoSeen = nil
	defer func() { ck.autoSeen = savedSeen }()
	savedDeferred := ck.deferred
	ck.deferred = nil
	defer func() { ck.deferred = savedDeferred }()
	savedUnreach := ck.fnUnreachable
	ck.fnUnreachable = false
	defer func() { ck.fnUnreachable = savedUnreach }()
	savedMacroNames := ck.macroNames
	if body != nil {
		ck.macroNames = macroMentions(body)
	}
	defer func() { ck.macroNames = savedMacroNames }()
	ck.withGenerics(&sig.Generics, func() {
		ck.genericsDecl(&sig.Generics)
		savedSigParams := ck.sigParamNames
		ck.sigParamNames = nil
		if body != nil {
			for _, p := range sig.Params {
				ck.sigParamNames = collectPatIdentNames(p.Pat, ck.sigParamNames)
			}
		}
		if sig.SelfParam != nil {
			ck.lifetime(sig.SelfParam.Lifetime, sig.SelfParam.LtPos)
			ck.ty(sig.SelfParam.Type)
		}
		for _, p := range sig.Params {
			ck.ty(p.Type)
		}
		ck.ty(sig.Ret)
		ck.sigParamNames = savedSigParams
		ck.checkAsyncTraitRetRefImpl(sig)
		ck.checkFnLifetimes(sig, syntax.Pos{})
		ck.lifetimeSyntaxes(sig)
	})
	if body == nil {
		return
	}
	ck.withGenerics(&sig.Generics, func() {
		for _, p := range sig.Params {
			ck.requireSizedValue(p.Type, body.Pos)
		}
		ck.requireSizedRet(sig.Ret, body.Pos)
		if sp := sig.SelfParam; sp != nil && !sp.Ref && sp.Type == nil && ck.selfTy != nil {
			if st := ck.selfTy; st.K == TyDyn || st.known() && (st.Def == strDef || st.Def == sliceDef) {
				ck.unsizedErr(st, nil, body.Pos)
			} else if ck.selfMayBeUnsized(sig.Generics.Where) {
				// a default method body taking `self` by value in a trait
				// that does not imply `Self: Sized`
				ck.unsizedErr(&Ty{K: TyParam, Name: "Self"}, nil, sp.Pos)
			}
		}
	})
	savedFlow := ck.flow
	ck.flow = flowState{moved: map[int]syntax.Pos{}}
	defer func() { ck.flow = savedFlow }()
	savedStatic := ck.sigStatic
	savedCurSig := ck.curSig
	savedExprAssoc := ck.exprAssoc
	savedAsync := ck.inAsync
	ck.curSig = sig
	ck.exprAssoc = nil
	ck.inAsync = sig.Async
	ck.sigStatic = ck.sigImpliesStatic(sig) || ck.implSelf != nil && ck.impliesStatic(ck.implSelf)
	defer func() {
		ck.sigStatic = savedStatic
		ck.curSig = savedCurSig
		ck.exprAssoc = savedExprAssoc
		ck.inAsync = savedAsync
	}()
	ck.withGenerics(&sig.Generics, func() {
		mark := len(ck.vars)
		for _, p := range sig.Generics.Params {
			if p.Kind == syntax.ConstParam {
				ck.bindT(p.Name, 0, ck.resolve(p.Type))
			}
		}
		if sp := sig.SelfParam; sp != nil {
			var st *Ty
			switch {
			case sp.Type != nil:
				st = ck.resolve(sp.Type)
			case sp.Ref && ck.selfTy != nil:
				st = defTy(refDef, ck.selfTy)
				st.Mut = sp.Mut
			default:
				st = ck.selfTy
			}
			ck.bindVar("self", 0, st, sp.Ref || !sp.Mut)
			if sp.Ref && sp.Lifetime != "'static" {
				ck.vars[len(ck.vars)-1].nonStaticParam = true
			}
			if sp.Mut && !sp.Ref && sp.Pos.Line > 0 {
				ck.vars[len(ck.vars)-1].mutPos = sp.Pos
			}
		}
		pats := make([]syntax.Pat, 0, len(sig.Params))
		for _, p := range sig.Params {
			pMark := len(ck.vars)
			pTy := ck.resolve(p.Type)
			markAPIT(p.Type, pTy)
			ck.patSource = "function parameters"
			ck.patT(p.Pat, pTy)
			ck.patRefChecks(p.Pat, pTy, syntax.Pos{}, false, false)
			ck.patSource = ""
			ck.noteParamRefs(p.Pat, pTy, pMark)
			if syntaxTypeHasStaticInPointee(p.Type) {
				for i := pMark; i < len(ck.vars); i++ {
					ck.vars[i].staticPointee = true
				}
			}
			if syntaxTypeMentionsStatic(p.Type) {
				for i := pMark; i < len(ck.vars); i++ {
					ck.vars[i].hasStaticArg = true
				}
			}
			ck.markParamNonStatic(p.Type, pMark)
			ck.refutable(p.Pat, pTy, "function argument")
			pats = append(pats, p.Pat)
		}
		ck.paramNames(pats)
		if sig.VarArgs != nil {
			ck.patT(sig.VarArgs, nil)
		}
		for i := mark; i < len(ck.vars); i++ {
			ck.vars[i].param = true
		}
		savedRet, savedRetRef, savedRetSyntax := ck.retTy, ck.retRef, ck.retSyntax
		savedExprLoans := ck.exprLoans
		ck.exprLoans = nil
		ck.retTy = unitTy
		resolvedRet := ck.resolveSelfAssoc(sig.Ret)
		ck.retSyntax = resolvedRet
		_, ck.retRef = unparenType(resolvedRet).(*syntax.RefType)
		if sig.Ret != nil {
			ck.retTy = ck.resolve(sig.Ret)
			if !ck.retTy.known() && resolvedRet != sig.Ret {
				ck.retTy = ck.resolve(resolvedRet)
			}
		}
		if sig.Unsafe {
			ck.unsafeCtx++
		}
		savedConst := ck.constCtx
		ck.constCtx = ""
		if sig.Const {
			ck.constCtx = "constant functions"
		}
		inf := ck.preInfer(sig, body)
		got := ck.block(body)
		if sig.Const {
			ck.checkConstFnDrops(sig, body)
		}
		ck.constCtx = savedConst
		if sig.Unsafe {
			ck.unsafeCtx--
		}
		if n := len(body.Stmts); n > 0 && ck.retTy.known() && ck.retTy.Def != tupleDef {
			if es, ok := body.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi {
				if ie, ok := es.Expr.(*syntax.IfExpr); ok && ie.Else == nil {
					ck.errorf(ie.Pos, "E0317", "`if` may be missing an `else` clause: expected `%s`, found `()`", diagTypeName(ck.retTy))
					got = nil
				}
			}
		}
		at := body.Pos
		if t := typePos(sig.Ret); t.Line > 0 {
			at = t // a body without a tail value: rustc points at the return type
		}
		if n := len(body.Stmts); n > 0 {
			if es, ok := body.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi {
				at = es.Expr.ExprPos() // rustc points at the tail expression
				if _, ok := es.Expr.(*syntax.MethodCallExpr); ok {
					at = startPos(es.Expr) // the whole call, from its receiver
				}
				ck.closureSiteKind(sig.Ret, es.Expr)
				ck.checkSiteClosureKindExtra(sig.Ret, es.Expr, body)
			}
			if ms, ok := body.Stmts[n-1].(*syntax.MacroStmt); ok && !ms.Semi && ms.Mac != nil && ms.Mac.Path != nil {
				at = ms.Mac.Path.Pos // a tail macro call (`writeln!(w, ..)`)
			}
		}
		errsAtRet := len(ck.errs)
		if ck.mutRefCoerceCheck(at, got, ck.retTy) {
		} else if ck.refIntoOwnParam(got, ck.retTy) {
			ck.errorf(at, "E0308", "mismatched types: expected `%s`, found `%s`", ck.retTy, got)
		} else {
			ck.expect(at, got, ck.retTy, "E0308")
		}
		if len(ck.errs) == errsAtRet && !ck.retTy.known() && got.known() && got.K == TyDef && !isNever(got) && !mentionsParam(got, 0) && !endsInMacro(body) {
			if rigid, self := ck.rigidProjection(sig, sig.Ret); rigid {
				pos := at
				if self && pos == typePos(sig.Ret) {
					pos = body.Pos // rustc points at the body for `Self::X`
				}
				ck.errorf(pos, "E0308", "mismatched types: expected associated type, found `%s`", diagTypeName(got))
			}
		}
		ck.boxedTail(sig.Ret, body)
		if it, opaque := unparenType(sig.Ret).(*syntax.ImplTraitType); opaque {
			var rpitGot *Ty
			if inf != nil {
				rpitGot = toTy(inf.ret, 0)
			}
			if rpitGot == nil || rpitGot.K == TyInfer || (got != nil && got.K == TyDyn && rpitGot.K == TyParam) {
				rpitGot = got
			}
			ck.checkRpitAssocBounds(it, rpitGot)
			ck.checkRpitTraitBounds(it, rpitGot, body)
		}
		ck.finishInfer(inf, body, errsBefore)
		ck.flushContMoves()
		ck.unusedMut(mark) // parameters and self, before the deferred errors are taken
		if !ck.nonBorrowErrsSince(errsBefore) {
			// Borrow and unsafety checking run only on bodies that
			// type-check; borrow errors themselves are reported together.
			ck.errs = append(ck.errs, ck.deferred...)
		}
		ck.retTy, ck.retRef, ck.retSyntax = savedRet, savedRetRef, savedRetSyntax
		ck.exprLoans = savedExprLoans
		ck.popVars(mark)
		ck.regionCheck(sig, body)
		ck.rpitCaptureCheck(sig, body)
		ck.fnLints(sig, body)
	})
}

// borrowCodes are rustc's borrow-checker errors: reported together, they
// do not stop the other borrow and unsafety checks of a body.
var borrowCodes = map[string]bool{
	"E0381": true, "E0382": true, "E0384": true, "E0499": true, "E0502": true,
	"E0503": true, "E0505": true, "E0506": true, "E0507": true, "E0508": true,
	"E0509": true, "E0515": true, "E0521": true, "E0594": true, "E0596": true,
	"E0597": true, "E0713": true, "E0716": true, "E0373": true, "E0501": true, "E0500": true,
}

// nonBorrowErrsSince reports whether an error other than a borrow-check
// error was reported after the first n.
func (ck *checker) nonBorrowErrsSince(n int) bool {
	for _, e := range ck.errs[n:] {
		if !borrowCodes[e.Code] {
			return true
		}
	}
	return false
}

// fields checks the field types of a struct, union or enum variant. Every
// field must be Sized, except the last field of a struct (lastMayUnsize).
func (ck *checker) fields(fs []syntax.Field, lastMayUnsize bool, pos syntax.Pos) {
	ck.dupFields(fs)
	last := -1
	for i, f := range fs {
		if ck.in.cfgAttrs(f.Attrs) {
			last = i
		}
	}
	for i, f := range fs {
		if ck.in.cfgAttrs(f.Attrs) {
			ck.checkVis(f.Vis)
			ck.ty(f.Type)
			ck.noImplTrait(f.Type, "field types")
			if i != last || !lastMayUnsize {
				ck.requireSizedValue(f.Type, pos)
			}
		}
	}
}

// genericsDecl checks the bounds, defaults and where clauses of declared
// generic parameters (the parameters themselves are already in scope).
func (ck *checker) genericsDecl(g *syntax.Generics) {
	ck.dupGenericParams(g)
	nonLifetime := false
	for i, p := range g.Params {
		if p.Kind != syntax.LifetimeParam {
			nonLifetime = true
		} else {
			if p.Name == "'_" && p.Pos.Line > 0 {
				ck.errorf(p.Pos, "E0637", "`'_` cannot be used here")
			}
			if nonLifetime && p.Pos.Line > 0 {
				ck.errorf(p.Pos, "", "lifetime parameters must be declared prior to type and const parameters")
			}
		}
		ck.inBounds++
		ck.bounds(p.Bounds)
		ck.inBounds--
		// rustc does not check defaults and where-clause types for
		// well-formedness here.
		savedWF := ck.noWF
		ck.noWF = true
		ck.noImplTrait(p.Default, "generic parameter defaults")
		ck.ty(p.Default)
		ck.checkGenericDefaultForwardRef(g, i)
		ck.noWF = savedWF
		ck.ty(p.Type)
		if p.ConstDefault != nil {
			ck.withOuterVars(true, func() { ck.inConst("constants", func() { ck.expr(p.ConstDefault) }) })
		}
		if p.Kind == syntax.ConstParam && p.Type != nil {
			ck.checkConstParamTypeGenericDep(g, p)
			if !ck.anyFeature() {
				// Without adt_const_params only integers, bool and char.
				if t := ck.resolve(p.Type); isNever(t) || t.known() && t.K != TyParam && !isIntDef(t.Def) && t.Def != boolDef && t.Def != charDef {
					ck.errorf(typePos(p.Type), "", "`%s` is forbidden as the type of a const generic parameter", diagTypeName(t))
				}
			}
		}
	}
	for _, w := range g.Where {
		ck.withBinder(w.ForLifetimes, func() {
			ck.lifetime(w.Lifetime, w.LtPos)
			savedWF, savedWP := ck.noWF, ck.whereTypePos
			ck.noWF = true
			ck.whereTypePos = typePos(w.Type)
			ck.inBounds++
			ck.ty(w.Type)
			ck.noWF, ck.whereTypePos = savedWF, savedWP
			ck.bounds(w.Bounds)
			ck.inBounds--
		})
	}
	ck.defaultBounds(g)
	ck.genericBoundAssocCycles(g)
}

func (ck *checker) bounds(bs []syntax.Bound) {
	var seenMaybe map[string]syntax.Pos
	for _, b := range bs {
		ck.lifetime(b.Lifetime, b.LtPos)
		if t := b.Trait; b.Maybe && t != nil && len(t.Segments) > 0 {
			tname := t.Segments[len(t.Segments)-1].Name
			if seenMaybe == nil {
				seenMaybe = map[string]syntax.Pos{}
			}
			if first, dup := seenMaybe[tname]; dup && first.Line > 0 {
				p := first
				if p.Col > 1 {
					p.Col--
				}
				ck.errorf(p, "E0203", "duplicate relaxed `%s` bounds", tname)
			} else {
				seenMaybe[tname] = t.Pos
			}
			if len(b.ForLifetimes) == 0 && tname != "Sized" && t.Pos.Col > 1 {
				// rustc points at the `?`, just before the trait path.
				ck.errorf(syntax.Pos{Line: t.Pos.Line, Col: t.Pos.Col - 1}, "", "bound modifier `?` can only be applied to `Sized`")
			}
		}
		if b.Trait != nil {
			ck.withBinder(b.ForLifetimes, func() {
				ck.typePath(b.Trait, true)
				ck.checkTypeArgCount(b.Trait)
				if !b.Maybe && !ck.noWF && ck.inBounds > 0 {
					var tr *TraitDef
					ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
					if tr != nil {
						ck.checkTraitArgsBounds(tr, b.Trait, b.Trait.Pos)
					}
				}
			})
		}
	}
}

// withBinder runs f with the parameters of a `for<..>` binder in scope.
func (ck *checker) withBinder(names []string, f func()) {
	saved, savedLts := ck.generics, ck.ltScope
	for _, n := range names {
		if strings.HasPrefix(n, "'") {
			ck.ltScope = append(ck.ltScope, n)
		} else {
			ck.generics = append(ck.generics, n)
		}
	}
	f()
	ck.generics, ck.ltScope = saved, savedLts
}

// ---------------------------------------------------------------------------
// Types

var primitiveTypeNames = map[string]bool{
	"u8": true, "u16": true, "u32": true, "u64": true, "u128": true, "usize": true,
	"i8": true, "i16": true, "i32": true, "i64": true, "i128": true, "isize": true,
	"f32": true, "f64": true, "bool": true, "char": true, "str": true, "Self": true,
}

// ty checks the paths named by a type.
func (ck *checker) ty(t syntax.Type) {
	ck.sizedElems(t, syntax.Pos{})
	switch t := t.(type) {
	case nil:
	case *syntax.PathType:
		if t.Path != nil && t.Path.QSelf != nil {
			ck.noImplTrait(t.Path.QSelf, "paths")
		}
		if !ck.checkTypeOrTraitPathExtra(t.Path, false) {
			ck.typePath(t.Path, false)
		}
		ck.bareTrait(t.Path, t.Path.Pos, true)
		ck.checkTypeArgCount(t.Path)
		ck.argOrder(t.Path)
		ck.ambiguousAssoc(t.Path, false)
		ck.wfPath(t)
	case *syntax.MacroType:
		if ck.in.findMacro(t.Mac.Path, ck.mod) != nil {
			var exp syntax.Type
			ck.guard(func() { exp = ck.in.expandTypeMacro(t.Mac, ck.mod) })
			if exp != nil {
				ck.ty(exp)
			}
		}
	case *syntax.RefType:
		if t.Lifetime == "" && ck.inBounds > 0 && t.Pos.Line > 0 {
			ck.errorf(t.Pos, "E0637", "`&` without an explicit lifetime name cannot be used here")
		}
		ck.lifetime(t.Lifetime, t.LtPos)
		ck.ty(t.Elem)
	case *syntax.PtrType:
		ck.ty(t.Elem)
	case *syntax.SliceType:
		ck.ty(t.Elem)
	case *syntax.ArrayType:
		if p, ok := t.Len.(*syntax.ParenExpr); ok && p.Pos.Line > 0 && ck.lintDenied("unused_parens") {
			ck.errorf(p.Pos, "", "unnecessary parentheses around const expression")
		}
		ck.ty(t.Elem)
		ck.constOperand(t.Len, true)
		ck.withOuterVars(true, func() {
			ck.inBody("", func() { ck.inConst("constants", func() { ck.arrayLen(t.Len) }) })
		})
	case *syntax.ParenType:
		switch t.Elem.(type) {
		case *syntax.DynTraitType, *syntax.ImplTraitType:
			// `&(dyn A + B)`: the parentheses may be needed
		default:
			if t.Pos.Line > 0 && ck.lintDenied("unused_parens") {
				ck.errorf(t.Pos, "", "unnecessary parentheses around type")
			}
		}
		ck.ty(t.Elem)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			ck.ty(e)
		}
	case *syntax.FnPtrType:
		// A fn pointer elides lifetimes in its own binder, also in bounds.
		savedBounds := ck.inBounds
		ck.inBounds = 0
		ck.withBinder(t.ForLifetimes, func() {
			for _, p := range t.Params {
				ck.noImplTrait(p, "`fn` pointer parameters")
				ck.ty(p)
			}
			ck.noImplTrait(t.Ret, "`fn` pointer return types")
			ck.ty(t.Ret)
		})
		ck.inBounds = savedBounds
	case *syntax.ImplTraitType:
		ck.bounds(t.Bounds)
	case *syntax.DynTraitType:
		if ck.lintDenied("dyn_drop") {
			for _, b := range t.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Drop" {
					ck.errorf(b.Trait.Pos, "", "types that do not implement `Drop` can still have drop glue")
					break
				}
			}
		}
		ck.bounds(t.Bounds)
		if t.Bare && len(t.Bounds) > 0 && t.Bounds[0].Trait != nil {
			ck.bareTrait(t.Bounds[0].Trait, t.Pos, false)
		}
		ck.dynCheck(t)
		ck.checkDynExtra(t)
	}
}

// bareTrait reports E0782 at pos when path, written as a type, names a
// trait: since edition 2021 a trait object needs `dyn`. In earlier editions
// a bare trait is a trait object and must still be dyn compatible (E0038;
// checkDyn is false when the caller will invoke dynCheck itself).
func (ck *checker) bareTrait(path *syntax.Path, pos syntax.Pos, checkDyn bool) {
	if pos.Line == 0 || path == nil || path.QSelf != nil {
		return
	}
	if len(path.Segments) == 1 && !path.Global {
		// A generic parameter (of this item or an enclosing one) shadows
		// a trait of the same name.
		name := path.Segments[0].Name
		if ck.isGeneric(name) || slices.Contains(ck.outerGenerics, name) {
			return
		}
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsType, ck.mod, nil) })
	td, ok := ent.(*TraitDef)
	if !ok {
		return
	}
	if ed := ck.in.g.edition; ed != 0 && ed < syntax.Edition2021 {
		if checkDyn {
			ck.dynCheckTrait(td, path, pos)
		}
		if ck.lintDenied("bare_trait_objects") {
			ck.errorf(pos, "", "trait objects without an explicit `dyn` are deprecated")
		}
		return
	}
	ck.errorf(pos, "E0782", "expected a type, found a trait")
}

// typePath checks a path in type (or trait, when trait is set) position:
// a single segment must name a type, trait, generic parameter or import.
func (ck *checker) typePath(path *syntax.Path, trait bool) {
	if path == nil {
		return
	}
	if path.QSelf != nil {
		ck.ty(path.QSelf)
		if path.QTrait != nil {
			ck.typePath(path.QTrait, true)
			ck.checkTypeArgCount(path.QTrait)
			ck.projectionBound(path, false)
		}
	}
	if path.QSelf == nil && !(len(path.Segments) == 1 && !path.Global && ck.isGeneric(path.Segments[0].Name)) {
		ck.globAmbiguity(path, nsType)
	}
	ck.argsNotAllowed(path, false)
	if !trait {
		ck.assocNotAllowed(path)
	}
	ck.checkTypePathExtra(path, trait)
	for i := range path.Segments {
		ck.genericArgs(path.Segments[i].Args)
	}
	if path.QSelf != nil || len(path.Segments) == 0 {
		return
	}
	if ck.checkPrivateStdPath(path) {
		return
	}
	if trait && ck.checkTypeOrTraitPathExtra(path, true) {
		return
	}
	if len(path.Segments) > 1 || path.Global {
		ck.pathPrefix(path)
		ck.checkPathPrivacy(ck.mod, pathSegNames(path), pathSegPos(path), path.Global, nsType, path.Pos)
		return
	}
	name := path.Segments[0].Name
	if ck.typeNameKnown(name) {
		return
	}
	if ck.outerGeneric(name, path.Pos) {
		return
	}
	if trait {
		ck.errorf(path.Pos, "E0405", "cannot find trait `%s` in this scope", name)
	} else {
		ck.errorf(path.Pos, "E0425", "cannot find type `%s` in this scope", name)
	}
}

func (ck *checker) genericArgs(a *syntax.GenericArgs) {
	if a == nil {
		return
	}
	for _, g := range a.Args {
		ck.lifetime(g.Lifetime, g.LtPos)
		ck.inGenericArg++
		ck.ty(g.Type)
		ck.inGenericArg--
		ck.genericArgs(g.AssocArgs)
		ck.bounds(g.AssocBound)
		if g.AssocName == "" {
			ck.constOperand(g.Const, true)
			if g.Const != nil {
				ck.withOuterVars(true, func() { ck.checkConstOuterVars(g.Const) })
				if !ck.inTypeAlias && !ck.exprMentionsGeneric(g.Const) {
					if p := ck.evalPanic(g.Const, nil); p != nil {
						pos := startPos(g.Const)
						if p.Pos.Line != 0 {
							pos = panicSite(g.Const, p.Pos)
						}
						ck.errorf(pos, "E0080", "evaluation of constant value failed: %s", p.Msg)
					}
				}
			}
		}
	}
	// `Fn(&T) -> &U` sugar elides its lifetimes (late bound): allowed even
	// inside bounds.
	savedBounds := ck.inBounds
	ck.inBounds = 0
	for _, t := range a.Inputs {
		ck.noImplTrait(t, "the parameters of `Fn` trait bounds")
		ck.ty(t)
	}
	ck.noImplTrait(a.Output, "the return type of `Fn` trait bounds")
	ck.ty(a.Output)
	ck.inBounds = savedBounds
}

// typeNameKnown reports whether a single-segment type name resolves. Names
// brought in by a `use` (or a glob import from std) are accepted even when
// gorust's std lacks them; unresolved user imports are reported as E0432.
func (ck *checker) typeNameKnown(name string) bool {
	if primitiveTypeNames[name] || ck.isGeneric(name) || len(name) > 0 && name[0] == '$' || preludeExtras[name] {
		return true
	}
	in := ck.in
	if in.lookupName(ck.mod, name, nsType) != nil || in.lookupName(ck.mod, name, nsValue) != nil {
		return true
	}
	for scope := ck.mod; scope != nil; scope = scope.Parent {
		if _, ok := scope.Types[name].(*importRef); ok {
			return true
		}
		if _, ok := scope.Values[name].(*importRef); ok {
			return true
		}
		for _, g := range scope.Globs {
			if len(g.Path) > 0 {
				switch g.Path[0] {
				case "std", "core", "alloc", "":
					if !ck.isKnownFiniteStdGlob(g.Path, name) {
						return true
					}
				}
			}
		}
		if !scope.isBlock {
			break
		}
	}
	return false
}

// preludeExtras are std prelude names gorust's runtime does not define.
var preludeExtras = map[string]bool{"AsyncFn": true, "AsyncFnMut": true, "AsyncFnOnce": true}

// typeOnlyName returns the kind of entity name denotes when it is used as
// a value but exists only in the type namespace (a primitive type, or a
// user struct with named fields, enum, union, trait, module or type
// alias), else "".
func (ck *checker) typeOnlyName(name string) string {
	in := ck.in
	if ck.isGeneric(name) || name == "Self" || preludeExtras[name] || in.lookupName(ck.mod, name, nsValue) != nil {
		return ""
	}
	if primitiveTypeNames[name] {
		return "builtin type"
	}
	switch d := in.lookupName(ck.mod, name, nsType).(type) {
	case *TypeDef:
		if d.Mod != nil && d.Mod.Crate == in.g.main && (d.Kind != TDStruct || d.SKind == syntax.NamedFields) {
			return kindWord(d)
		}
	case *TraitDef:
		if d.Mod != nil && d.Mod.Crate == in.g.main {
			return "trait"
		}
	case *Module:
		if d.Crate == in.g.main || (d.Crate == in.g.std && (name == "std" || name == "core")) {
			return "module"
		}
	case *TypeAlias:
		if d.Mod != nil && d.Mod.Crate == in.g.main {
			return "type alias"
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// Scopes

func (ck *checker) bindT(name string, mark uint32, t *Ty) {
	ck.vars = append(ck.vars, checkVar{name: name, mark: mark, mod: ck.mod, ty: t})
}

// bindVar binds a local whose mutability is known: immut marks a binding
// declared without `mut`.
func (ck *checker) bindVar(name string, mark uint32, t *Ty, immut bool) {
	ck.vars = append(ck.vars, checkVar{name: name, mark: mark, mod: ck.mod, ty: t, immut: immut})
}

// withOuterVars isolates ck.vars into ck.outerVars while running f (e.g. for
// const blocks, array lengths, and repeat counts).
func (ck *checker) withOuterVars(inConst bool, f func()) {
	savedVars, savedOuter, savedCB := ck.vars, ck.outerVars, ck.constBoundary
	if len(savedVars) > 0 {
		ov := make([]outerVar, len(savedOuter), len(savedOuter)+len(savedVars))
		copy(ov, savedOuter)
		for _, v := range savedVars {
			if slices.Contains(ck.generics, v.name) {
				continue // generic const params are allowed in const ops / handled by E0401
			}
			ov = append(ov, outerVar{name: v.name, mark: v.mark, mod: v.mod, inConst: inConst})
		}
		ck.outerVars = ov
	}
	ck.vars = nil
	if inConst {
		ck.constBoundary++
	} else {
		ck.constBoundary = 0
	}
	defer func() { ck.vars, ck.outerVars, ck.constBoundary = savedVars, savedOuter, savedCB }()
	f()
}

// checkOuterVar reports E0435 (const context) or E0434 (nested fn item) when
// name refers to a local variable of an enclosing function/block that is not
// shadowed by an inner block-local item.
func (ck *checker) checkOuterVar(name string, mark uint32, pos syntax.Pos) bool {
	if pos.Line == 0 || len(ck.outerVars) == 0 {
		return false
	}
	for i := len(ck.outerVars) - 1; i >= 0; i-- {
		ov := ck.outerVars[i]
		if ov.name != name || ov.mark != mark {
			continue
		}
		// Check whether an inner block module defines a local value item
		// (const/static/fn/use) shadowing the enclosing local.
		for cur := ck.mod; cur != nil && cur != ov.mod; cur = cur.Parent {
			var found any
			ck.quiet(func() { found = ck.in.lookupInModule(cur, name, nsValue, map[*Module]bool{}) })
			if found != nil {
				return false
			}
		}
		if ov.inConst || ck.constBoundary > 0 {
			ck.errorf(pos, "E0435", "attempt to use a non-constant value in a constant")
		} else {
			ck.errorf(pos, "E0434", "can't capture dynamic environment in a fn item")
		}
		return true
	}
	return false
}

// checkConstOuterVars reports E0435 when a const expression in type position
// (array length or const generic argument) references an outer runtime local.
func (ck *checker) checkConstOuterVars(e syntax.Expr) {
	if e == nil || len(ck.outerVars) == 0 {
		return
	}
	localShadow := map[string]bool{}
	var walk func(n syntax.Expr)
	walk = func(n syntax.Expr) {
		visitSyntax(n, func(node any) bool {
			switch x := node.(type) {
			case *syntax.ClosureExpr, *syntax.ItemStmt, *syntax.MacroCall:
				return false
			case *syntax.BlockExpr:
				// Track locals bound inside the block itself so `{ let x = 1; x }` is allowed.
				saved := map[string]bool{}
				for k, v := range localShadow {
					saved[k] = v
				}
				for _, s := range x.Stmts {
					switch st := s.(type) {
					case *syntax.LetStmt:
						if st.Init != nil {
							walk(st.Init)
						}
						visitSyntax(st.Pat, func(pn any) bool {
							if ip, ok := pn.(*syntax.IdentPat); ok {
								localShadow[ip.Name] = true
							}
							return true
						})
					case *syntax.ExprStmt:
						walk(st.Expr)
					}
				}
				localShadow = saved
				return false
			case *syntax.PathExpr:
				if x.Path == nil || x.Path.QSelf != nil || x.Path.Global || len(x.Path.Segments) != 1 {
					return true
				}
				seg := x.Path.Segments[0]
				if localShadow[seg.Name] || ck.isGeneric(seg.Name) {
					return false
				}
				ck.checkOuterVar(seg.Name, seg.Mark, x.Path.Pos)
				return false
			}
			return true
		})
	}
	walk(e)
}

// lookupVar returns the innermost local named name with the given hygiene
// mark (nil when only another mark's binding, or none, exists).
func (ck *checker) lookupVar(name string, mark uint32) *checkVar {
	for i := len(ck.vars) - 1; i >= 0; i-- {
		if v := &ck.vars[i]; v.name == name {
			if v.mark == mark {
				return v
			}
			if mark == 0 {
				return nil
			}
		}
	}
	if mark != 0 && !ck.moduleMacroMark(mark) {
		for m := ck.in.g.markParent[mark]; ; m = ck.in.g.markParent[m] {
			for i := len(ck.vars) - 1; i >= 0; i-- {
				if v := &ck.vars[i]; v.name == name && v.mark == m {
					return v
				}
			}
			if m == 0 {
				break
			}
		}
	}
	return nil
}

// varTy returns the type of the innermost local named name with the given
// hygiene mark (nil when unknown or when only another mark's binding exists).
func (ck *checker) varTy(name string, mark uint32) *Ty {
	if v := ck.lookupVar(name, mark); v != nil {
		return v.ty
	}
	return nil
}

func (ck *checker) hasVar(name string) bool {
	for i := len(ck.vars) - 1; i >= 0; i-- {
		if ck.vars[i].name == name {
			return true
		}
	}
	return false
}

// hasMarkedVar reports whether a local named name with hygiene mark is in
// scope.
func (ck *checker) hasMarkedVar(name string, mark uint32) bool {
	for i := len(ck.vars) - 1; i >= 0; i-- {
		if ck.vars[i].name == name && ck.vars[i].mark == mark {
			return true
		}
	}
	return false
}

// moduleMacroMark reports whether mark was made by expanding a
// macro_rules! macro written at module level of the crate file (outside
// any function body, where no locals are visible at its definition).
func (ck *checker) moduleMacroMark(mark uint32) bool {
	md := ck.in.g.markMacro[mark]
	return md != nil && md.item != nil && ck.topMacros[md.item]
}

// topMacroItems collects the macro_rules! items at module level of items
// (the file and its inline modules).
func topMacroItems(items []syntax.Item, out map[*syntax.MacroRulesItem]bool) map[*syntax.MacroRulesItem]bool {
	if out == nil {
		out = map[*syntax.MacroRulesItem]bool{}
	}
	for _, it := range items {
		switch it := it.(type) {
		case *syntax.MacroRulesItem:
			out[it] = true
		case *syntax.ModItem:
			if it.Inline {
				topMacroItems(it.Items, out)
			}
		}
	}
	return out
}

func (ck *checker) isGeneric(name string) bool {
	for _, g := range ck.generics {
		if g == name {
			return true
		}
	}
	return false
}

// outerGeneric reports E0401 at pos when name is a generic parameter of
// an item enclosing the current one, and whether it was.
func (ck *checker) outerGeneric(name string, pos syntax.Pos) bool {
	for _, g := range ck.outerGenerics {
		if g == name {
			ck.errorf(pos, "E0401", "can't use generic parameters from outer item")
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Paths

// pathPrefix checks that the first segment of a multi-segment path names
// something (a module, type, trait, enum, crate or generic parameter), and
// rejects misplaced `crate`/`super`/`$crate` keywords anywhere in the path.
func (ck *checker) pathPrefix(path *syntax.Path) {
	if path.QSelf != nil || len(path.Segments) == 0 {
		return
	}
	segs := path.Segments
	if path.Global && (segs[0].Name == "crate" || segs[0].Name == "super") {
		ck.errorf(segs[0].Pos, "E0433", "global paths cannot start with `%s`", segs[0].Name)
		return
	}
	for i := 1; i < len(segs); i++ {
		switch {
		case segs[i].Name == "crate":
			ck.errorf(segs[i].Pos, "E0433", "`crate` in paths can only be used in start position")
			return
		case segs[i].Name == "super" && segs[i-1].Name != "super":
			ck.errorf(segs[i].Pos, "E0433", "`super` in paths can only be used in start position")
			return
		case strings.HasPrefix(segs[i].Name, "$"):
			ck.errorf(segs[i].Pos, "E0433", "`$crate` in paths can only be used in start position")
			return
		}
	}
	if path.Global {
		return
	}
	first := segs[0].Name
	switch first {
	case "std", "core", "alloc":
		if m, ok := ck.in.lookupName(ck.mod, first, nsType).(*Module); !ok || m.Crate != ck.in.g.main {
			ck.stdRootModule(path)
			return // below the root, gorust's std is incomplete
		}
	default:
		if ck.in.g.externs != nil && ck.in.g.externs[first] != nil {
			return
		}
	case "self", "super", "crate":
		ck.pathSegments(path)
		return
	case "Self":
		if ck.selfScope == 0 && path.Segments[0].Pos.Line > 0 {
			ck.errorf(path.Segments[0].Pos, "E0433", "cannot find `Self` in this scope: `Self` is only available in impls, traits, and type definitions")
		}
		return
	}
	if ck.typeNameKnown(first) {
		ck.pathSegments(path)
		return
	}
	ck.errorf(path.Pos, "E0433", "failed to resolve: use of undeclared type or module `%s`", first)
}

// stdHiddenModules are public root modules of std and core that rustdoc
// does not document (#[doc(hidden)] or private).
var stdHiddenModules = map[string]bool{"rt": true, "panicking": true, "sys": true, "ub_checks": true, "unicode": true}

// stdRootModule reports E0433 when the second segment of a path into std,
// core or alloc names no module at that crate's root although more
// segments follow it (`std::hahmap::HashMap`).
func (ck *checker) stdRootModule(path *syntax.Path) {
	segs := path.Segments
	if len(segs) < 3 || segs[1].Pos.Line == 0 {
		return
	}
	name := segs[1].Name
	if realStdModules[segs[0].Name][name] || stdHiddenModules[name] {
		return
	}
	ck.errorf(segs[1].Pos, "E0433", "cannot find `%s` in `%s`: could not find `%s` in `%s`", name, segs[0].Name, name, segs[0].Name)
}

// pathSegments checks the segments of a multi-segment path below its head
// (E0433): each segment before the last must exist in the module named so
// far (a module of the user crate without glob imports), and an enum
// variant cannot be followed by more segments (`E::V::x`).
func (ck *checker) pathSegments(path *syntax.Path) {
	segs := path.Segments
	var m *Module
	i := 1
	switch segs[0].Name {
	case "crate":
		m = ck.mod.Crate.Root
	case "self", "super":
		m = ck.mod
		for m != nil && m.isBlock {
			m = m.Parent
		}
		start := m
		i = 0
		for i < len(segs)-1 && (segs[i].Name == "super" || i == 0 && segs[i].Name == "self") {
			if segs[i].Name == "super" {
				if m == nil || m.Parent == nil {
					if m != nil && start != nil {
						ck.errorf(segs[i].Pos, "E0433", "too many leading `super` keywords within `%s`: this `super` would go above the crate", crateRelPath(start))
					}
					return
				}
				m = m.Parent
				for m != nil && m.isBlock {
					m = m.Parent
				}
			}
			i++
		}
	default:
		switch e := ck.in.lookupName(ck.mod, segs[0].Name, nsType).(type) {
		case *Module:
			m = e
		case *TypeDef:
			ck.variantThenMore(e, segs, 1)
			return
		default:
			return
		}
	}
	for ; m != nil && i < len(segs)-1; i++ {
		name := segs[i].Name
		if m.Crate != ck.in.g.main {
			// For std modules, gorust's std is incomplete, but if name is a
			// known value (e.g. a function like `mpsc::channel`) and not a type
			// or module, using it as a path prefix is certainly E0433.
			if _, isType := m.Types[name]; !isType {
				if _, isVal := m.Values[name]; isVal {
					ck.errorf(segs[i].Pos, "E0433", "cannot find `%s` in `%s`: expected type, found value `%s`", name, segs[i-1].Name, name)
				}
			}
			return
		}
		if len(m.Globs) > 0 {
			found, closed := ck.moduleHasClosed(m, name, map[*Module]bool{})
			if !closed {
				return
			}
			if !found {
				where := "`" + segs[i-1].Name + "`"
				if m == m.Crate.Root && segs[i-1].Name == "crate" {
					where = "the crate root"
				}
				ck.errorf(segs[i].Pos, "E0433", "cannot find `%s` in %s", name, where)
			}
			return
		}
		if !moduleHas(m, name) {
			where := "`" + segs[i-1].Name + "`"
			if m == m.Crate.Root && segs[i-1].Name == "crate" {
				where = "the crate root"
			}
			ck.errorf(segs[i].Pos, "E0433", "cannot find `%s` in %s", name, where)
			return
		}
		switch e := m.Types[name].(type) {
		case *Module:
			m = e
		case *TypeDef:
			ck.variantThenMore(e, segs, i+1)
			return
		case nil:
			if _, isVal := m.Values[name]; isVal {
				ck.errorf(segs[i].Pos, "E0433", "cannot find `%s` in `%s`: expected type, found value `%s`", name, segs[i-1].Name, name)
			}
			return
		default:
			return
		}
	}
}

// moduleHasClosed reports whether m (or any module it glob-imports) defines
// name, and whether all transitive globs stay inside the main crate (so a
// false result is certain).
func (ck *checker) moduleHasClosed(m *Module, name string, visited map[*Module]bool) (found, closed bool) {
	if m == nil || m.Crate != ck.in.g.main {
		return false, false
	}
	if visited[m] {
		return false, true
	}
	visited[m] = true
	if moduleHas(m, name) {
		return true, true
	}
	for _, g := range m.Globs {
		var target any
		ck.quiet(func() { target = ck.in.resolveImport(g, nsType) })
		tm, ok := target.(*Module)
		if !ok || tm == nil || tm.Crate != ck.in.g.main {
			return false, false
		}
		f, c := ck.moduleHasClosed(tm, name, visited)
		if f {
			return true, true
		}
		if !c {
			return false, false
		}
	}
	return false, true
}

func itemVis(it syntax.Item) syntax.Vis {
	switch it := it.(type) {
	case *syntax.FnItem:
		return it.Vis
	case *syntax.StructItem:
		return it.Vis
	case *syntax.EnumItem:
		return it.Vis
	case *syntax.TraitItem:
		return it.Vis
	case *syntax.TypeAliasItem:
		return it.Vis
	case *syntax.ConstItem:
		return it.Vis
	case *syntax.StaticItem:
		return it.Vis
	case *syntax.ModItem:
		return it.Vis
	case *syntax.UseItem:
		return it.Vis
	case *syntax.ExternCrateItem:
		return it.Vis
	}
	return syntax.Vis{}
}

// checkVis validates `pub(super)` and `pub(in path)` visibility paths
// (E0433, E0577, E0742, relative-path edition rule, and unexpected generics).
func (ck *checker) checkVis(v syntax.Vis) {
	if !v.Pub || v.Scope == "" || v.Scope == "crate" || v.Scope == "self" {
		return
	}
	cur := realModule(ck.mod)
	if cur == nil {
		return
	}
	if v.Scope == "super" {
		if cur.Parent == nil && v.Pos.Line > 0 {
			ck.errorf(v.Pos, "E0433", "too many leading `super` keywords within `%s`: this `super` would go above the crate root", crateRelPath(cur))
		}
		return
	}
	p := v.Path
	if p == nil || len(p.Segments) == 0 {
		return
	}
	hasGenArgs := false
	for _, seg := range p.Segments {
		if seg.Args != nil {
			hasGenArgs = true
			pos := seg.Pos
			if pos.Line > 0 {
				pos.Col += int32(len(seg.Name))
			}
			ck.errorf(pos, "", "unexpected generic arguments in path")
		}
	}
	segs := p.Segments
	first := segs[0].Name
	if !p.Global && (ck.in.g.edition == 0 || ck.in.g.edition >= syntax.Edition2018) && first != "crate" && first != "self" && first != "super" {
		ck.errorf(p.Pos, "", "relative paths are not supported in visibilities in 2018 edition or later")
		return
	}
	if p.Global && (first == "crate" || first == "super") {
		ck.errorf(segs[0].Pos, "E0433", "global paths cannot start with `%s`", first)
		return
	}
	// Resolve the visibility path to its target module.
	var m *Module
	i := 0
	switch {
	case p.Global:
		if first == "std" || first == "core" || first == "alloc" {
			ck.errorf(p.Pos, "E0742", "visibilities can only be restricted to ancestor modules")
			return
		}
		m = ck.mod.Crate.Root
	case first == "crate":
		m = ck.mod.Crate.Root
		i = 1
	case first == "self":
		m = cur
		i = 1
	case first == "super":
		m = cur
		for i < len(segs) && segs[i].Name == "super" {
			if m == nil || m.Parent == nil {
				ck.errorf(segs[i].Pos, "E0433", "too many leading `super` keywords within `%s`: this `super` would go above the crate root", crateRelPath(cur))
				return
			}
			m = realModule(m.Parent)
			i++
		}
	default:
		// Edition 2015 absolute path from crate root (or std/core/alloc).
		if first == "std" || first == "core" || first == "alloc" {
			ck.errorf(p.Pos, "E0742", "visibilities can only be restricted to ancestor modules")
			return
		}
		m = ck.mod.Crate.Root
	}
	for ; i < len(segs); i++ {
		if m == nil || m.Crate != ck.in.g.main {
			return
		}
		name := segs[i].Name
		if name == "crate" || name == "super" || name == "self" {
			ck.errorf(segs[i].Pos, "E0433", "`%s` in paths can only be used in start position", name)
			return
		}
		var ent any
		ck.quiet(func() { ent = ck.in.lookupInModule(m, name, nsType, map[*Module]bool{}) })
		if ent == nil {
			if len(m.Globs) > 0 {
				if _, closed := ck.moduleHasClosed(m, name, map[*Module]bool{}); !closed {
					return
				}
			}
			where := "`" + m.Name + "`"
			if m == m.Crate.Root {
				where = "the crate root"
			}
			ck.errorf(segs[i].Pos, "E0433", "cannot find `%s` in %s", name, where)
			return
		}
		switch e := ent.(type) {
		case *Module:
			if e.Crate != ck.in.g.main {
				ck.errorf(p.Pos, "E0742", "visibilities can only be restricted to ancestor modules")
				return
			}
			m = e
		default:
			if i < len(segs)-1 || hasGenArgs {
				ck.errorf(segs[i].Pos, "E0433", "cannot find module `%s`", name)
			} else {
				ck.errorf(p.Pos, "E0577", "expected module, found %s", describeEntity(e))
			}
			return
		}
	}
	if m != nil && !cur.within(m) {
		ck.errorf(p.Pos, "E0742", "visibilities can only be restricted to ancestor modules")
	}
}

// variantThenMore reports E0433 when segs[i] names a variant of enum d and
// further segments follow it.
func (ck *checker) variantThenMore(d *TypeDef, segs []syntax.PathSegment, i int) {
	if d.Kind != TDEnum || i >= len(segs)-1 || d.Mod == nil || d.Mod.Crate != ck.in.g.main {
		return
	}
	if _, ok := d.VariantIdx[segs[i].Name]; ok && segs[i].Pos.Line > 0 {
		ck.errorf(segs[i].Pos, "E0433", "cannot find module `%s` in `%s`", segs[i].Name, d.Name)
	}
}

// moduleHas reports whether module m declares or imports name in any
// namespace.
func moduleHas(m *Module, name string) bool {
	if _, ok := m.Types[name]; ok {
		return true
	}
	if _, ok := m.Values[name]; ok {
		return true
	}
	_, ok := m.Macros[name]
	return ok
}
