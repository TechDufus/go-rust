package mir

import (
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// Lower lowers a loaded and statically checked Rust crate into monomorphized MIR.
func Lower(cp *interp.CheckedProgram) (*Program, error) {
	l := &lowerer{
		cp:              cp,
		prog:            &Program{},
		structMap:       map[string]*StructDef{},
		enumMap:         map[string]*EnumDef{},
		fnMap:           map[string]*Function{},
		externMap:       map[string]*ExternFn{},
		staticMap:       map[string]*StaticDef{},
		dynMap:          map[string]*DynTraitDef{},
		vtMap:           map[string]*VTableDef{},
		closureTypes:    map[string]*ClosureInfo{},
		mapEntryTypes:   map[string]*mapEntryInfo{},
		rangeMapFns:     map[string]*rangeMapInfo{},
		structDefs:      map[string]*interp.TypeDef{},
		enumDefs:        map[string]*interp.TypeDef{},
		structSubs:      map[string]map[string]*Type{},
		structConstSubs: map[string]map[string]int64{},
		enumSubs:        map[string]map[string]*Type{},
		tdNames:         map[*interp.TypeDef]string{},
		usedTdNames:     map[string]int{},
		fnNames:         map[*interp.FnDef]string{},
		usedFnNames:     map[string]int{},
		staticNames:     map[*interp.ConstDef]string{},
		usedStaticNames: map[string]int{},
		resolvingAssoc:  map[string]bool{},
		checkingTrait:   map[string]bool{},
	}
	// Collect extern "C" functions, traits, and statics across user + extern + std crates.
	l.collectTraits(cp.Crate.Root)
	var extNames []string
	for k := range cp.Externs {
		extNames = append(extNames, k)
	}
	sort.Strings(extNames)
	for _, k := range extNames {
		if c := cp.Externs[k]; c != nil {
			l.collectTraits(c.Root)
			l.collectModuleItems(c.Root)
		}
	}
	if cp.Std != nil {
		l.collectTraits(cp.Std.Root)
	}
	l.collectModuleItems(cp.Crate.Root)

	// Find `main` in root module.
	mainEnt, ok := cp.Crate.Root.Values["main"]
	if !ok {
		return nil, fmt.Errorf("mir: crate has no `main` function")
	}
	mainFn, ok := mainEnt.(*interp.FnDef)
	if !ok || mainFn.Item == nil {
		return nil, fmt.Errorf("mir: `main` is not a function")
	}
	entryName, err := l.enqueueFn(mainFn, nil, nil)
	if err != nil {
		return nil, err
	}
	l.prog.Entry = entryName
	// A main returning `ExitCode`, `Result<(), E>` or `Result<ExitCode, E>`
	// exits with the status its Termination impl reports (printing `Error:
	// {e:?}` for an Err): the prelude's `gr_run_main_*(main)` computes it.
	if mainFn.Item.Sig.Ret != nil {
		if rt := l.resolveType(mainFn.Item.Sig.Ret, mainFn.Mod, nil, nil); rt != nil {
			exitTy := l.shimType("ExitCode", nil)
			isExit := func(t *Type) bool { return exitTy != nil && TypeEq(t, exitTy) }
			var run string
			var sub map[string]*Type
			switch {
			case isExit(rt):
				run = "gr_run_main_exit"
			case rt.Kind == TyResult && rt.Ok != nil && rt.Ok.Kind == TyUnit:
				run, sub = "gr_run_main_result_unit", map[string]*Type{"E": rt.Err}
			case rt.Kind == TyResult && isExit(rt.Ok):
				run, sub = "gr_run_main_result_exit", map[string]*Type{"E": rt.Err}
			}
			if fn := l.stdShimFn(run); run != "" && fn != nil {
				name, err := l.enqueueFn(fn, nil, sub)
				if err != nil {
					return nil, err
				}
				l.prog.EntryReport = name
			}
		}
	}

	// Drain monomorphization queue.
	for len(l.queue) > 0 {
		item := l.queue[0]
		l.queue = l.queue[1:]
		if err := l.lowerFn(item); err != nil {
			return nil, err
		}
	}

	// Synthesize `gr_init_statics` for any non-const-scalar statics (arrays, slices, structs, etc.).
	if err := l.lowerStaticInits(); err != nil {
		return nil, err
	}
	// Drain any functions enqueued by static initializers, and fill the
	// upcast slots of vtables (which may enqueue more).
	for {
		for len(l.queue) > 0 {
			item := l.queue[0]
			l.queue = l.queue[1:]
			if err := l.lowerFn(item); err != nil {
				return nil, err
			}
		}
		progress := l.fillUpcasts()
		if l.fillKeyFns() {
			progress = true
		}
		if !progress {
			break
		}
	}
	return l.prog, nil
}

type staticEntry struct {
	sd *StaticDef
	cd *interp.ConstDef
}

type monoWork struct {
	mangled   string
	fn        *interp.FnDef
	selfTy    *Type
	tyArgs    map[string]*Type
	constArgs map[string]int64
}

type mapEntryInfo struct {
	occupied bool
	mapTy    *Type // TyHashMap
}

type rangeMapInfo struct {
	startTy *Type
	retTy   *Type
	nextFn  string
}

type lowerer struct {
	cp *interp.CheckedProgram
	// inferCache holds the checker-inferred binding and expression types
	// per fn body (see lower_infer.go).
	inferCache map[*interp.FnDef]*bodyTypes
	prog       *Program
	structMap  map[string]*StructDef
	enumMap    map[string]*EnumDef
	fnMap      map[string]*Function
	externMap  map[string]*ExternFn
	staticMap  map[string]*StaticDef
	staticDefs []staticEntry
	allTraits  []*interp.TraitDef
	// blockTraitsSeen marks block modules whose traits are in allTraits.
	blockTraitsSeen map[*interp.Module]bool
	// traitNames / usedTraitNames give each trait a unique mangled name.
	traitNames     map[*interp.TraitDef]string
	usedTraitNames map[string]int
	dynMap         map[string]*DynTraitDef
	// providedGeneric caches isProvidedGenericTraitMethod.
	providedGeneric map[string]bool
	// canonDone marks blocks whose renamed-variant patterns are rewritten.
	canonDone     map[*syntax.BlockExpr]bool
	vtMap         map[string]*VTableDef
	closureTypes  map[string]*ClosureInfo
	mapEntryTypes map[string]*mapEntryInfo
	rangeMapFns   map[string]*rangeMapInfo
	// patMacros caches the expansion of each macro written in pattern
	// position, so matching and binding see the same pattern.
	patMacros map[*syntax.MacroCall]syntax.Pat
	// dynTraitOf maps a DynTraitDef name to its trait (for provided
	// `where Self: Sized` methods, which have no vtable slot).
	dynTraitOf map[string]*interp.TraitDef
	// boundGens are the generics whose bounds are in scope for projections
	// `T::Assoc` resolved now (innermost last). Each context (fn, impl
	// associated type, type definition) replaces the enclosing one: its types
	// name only its own parameters.
	boundGens       []boundScope
	structDefs      map[string]*interp.TypeDef
	enumDefs        map[string]*interp.TypeDef
	structSubs      map[string]map[string]*Type
	structConstSubs map[string]map[string]int64
	enumSubs        map[string]map[string]*Type
	tdNames         map[*interp.TypeDef]string
	usedTdNames     map[string]int
	fnNames         map[*interp.FnDef]string
	usedFnNames     map[string]int
	staticNames     map[*interp.ConstDef]string
	usedStaticNames map[string]int
	// constFns maps a const item lowered once into a Memo function (see
	// ensureConstFn) to that function's name.
	constFns map[*interp.ConstDef]string
	// promoted maps a promoted constant rvalue (`&(42,).0`) to the lazily
	// initialised static holding it.
	promoted map[promoKey]*StaticDef
	// promoLits canonicalizes equal scalar literals so they promote to one static.
	promoLits map[string]syntax.Expr
	// adtSrc maps a mangled struct / enum name to its definition and the
	// generic arguments it was instantiated with (for rustc layouts).
	adtSrc         map[string]adtSource
	resolvingAssoc map[string]bool
	checkingTrait  map[string]bool
	curConstArgs   map[string]int64
	// gatArgs carries a projection segment's generic arguments into the
	// impl's generic associated type resolution (resolveImplAssoc).
	gatArgs    []gatArg
	queue      []monoWork
	closureSeq int
}

func (l *lowerer) ensureWrappingStruct(elem *Type) *Type {
	if elem == nil {
		elem = I32Ty
	}
	name := "gr_ty_std__Wrapping__" + elem.Mangle()
	if _, exists := l.structMap[name]; !exists {
		sd := &StructDef{
			Name:  name,
			Rust:  "Wrapping",
			Tuple: true,
			Fields: []Field{
				{Name: "0", Type: elem},
			},
		}
		l.structMap[name] = sd
		l.prog.Structs = append(l.prog.Structs, sd)
	}
	return &Type{Kind: TyStruct, Name: name}
}

// locationTy is std::panic::Location: the file, line and column of a call
// site (its derived Debug prints like std's).
func (l *lowerer) locationTy() *Type {
	const name = "gr_ty_std__Location"
	if _, exists := l.structMap[name]; !exists {
		sd := &StructDef{
			Name: name,
			Rust: "Location",
			Fields: []Field{
				{Name: "file", Type: StrTy},
				{Name: "line", Type: U32Ty},
				{Name: "col", Type: U32Ty},
			},
		}
		l.structMap[name] = sd
		l.prog.Structs = append(l.prog.Structs, sd)
	}
	return &Type{Kind: TyStruct, Name: name}
}

func isWrappingType(t *Type) bool {
	return t != nil && t.Kind == TyStruct && strings.HasPrefix(t.Name, "gr_ty_std__Wrapping__")
}

func (l *lowerer) collectTraits(mod *interp.Module) {
	if mod == nil {
		return
	}
	keys := make([]string, 0, len(mod.Types))
	for k := range mod.Types {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t := mod.Types[k]
		if tr, ok := t.(*interp.TraitDef); ok {
			l.allTraits = append(l.allTraits, tr)
		}
		if sub, ok := t.(*interp.Module); ok && sub.Parent == mod {
			l.collectTraits(sub)
		}
	}
	for _, cb := range mod.ConstBlocks {
		l.collectTraits(cb)
	}
}

// collectBlockTraits adds the traits declared in block module bm (`fn f() {
// trait StaticAssert { const ASSERT: bool; } .. }`, zerocopy) to allTraits
// the first time the block is lowered; block modules are built lazily.
func (l *lowerer) collectBlockTraits(bm *interp.Module) {
	if l.blockTraitsSeen[bm] {
		return
	}
	if l.blockTraitsSeen == nil {
		l.blockTraitsSeen = map[*interp.Module]bool{}
	}
	l.blockTraitsSeen[bm] = true
	known := make(map[*interp.TraitDef]bool, len(l.allTraits))
	for _, tr := range l.allTraits {
		known[tr] = true
	}
	before := len(l.allTraits)
	l.collectTraits(bm)
	kept := l.allTraits[:before]
	for _, tr := range l.allTraits[before:] {
		if !known[tr] {
			known[tr] = true
			kept = append(kept, tr)
		}
	}
	l.allTraits = kept
}

func (l *lowerer) collectModuleItems(mod *interp.Module) {
	if mod == nil {
		return
	}
	// Sorted, so statics and externs are numbered the same on every build.
	names := make([]string, 0, len(mod.Values))
	for n := range mod.Values {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		switch d := mod.Values[n].(type) {
		case *interp.FnDef:
			if d.Foreign && d.Item != nil {
				l.ensureExtern(d)
			}
		case *interp.ConstDef:
			if d.Static && (mod.Crate == nil || mod.Crate == l.cp.Crate) {
				l.ensureStatic(d)
			}
		}
	}
	for _, t := range mod.Types {
		if sub, ok := t.(*interp.Module); ok && sub.Parent == mod {
			l.collectModuleItems(sub)
		}
	}
	for _, cb := range mod.ConstBlocks {
		l.collectModuleItems(cb)
	}
}

func (l *lowerer) ensureExtern(fn *interp.FnDef) *ExternFn {
	if ex, ok := l.externMap[fn.Name]; ok {
		return ex
	}
	ex := &ExternFn{Name: fn.Name, Ret: UnitTy, Variadic: fn.Item.Sig.Variadic}
	for _, p := range fn.Item.Sig.Params {
		if p.Type != nil {
			ex.Params = append(ex.Params, l.resolveType(p.Type, fn.Mod, nil, nil))
		}
	}
	if fn.Item.Sig.Ret != nil {
		ex.Ret = l.resolveType(fn.Item.Sig.Ret, fn.Mod, nil, nil)
	}
	l.externMap[fn.Name] = ex
	l.prog.Externs = append(l.prog.Externs, ex)
	return ex
}

func (l *lowerer) ensureStatic(cd *interp.ConstDef) *StaticDef {
	name, hasName := l.staticNames[cd]
	if !hasName {
		cratePfx := ""
		if cd.Mod != nil && cd.Mod.Crate != nil && cd.Mod.Crate.Name != "" && cd.Mod.Crate.Name != "main" {
			cratePfx = cd.Mod.Crate.Name + "_"
		}
		cand := "gr_static_" + sanitizeIdent(cratePfx+cd.Mod.Path+"_"+cd.Name)
		if n := l.usedStaticNames[cand]; n > 0 {
			l.usedStaticNames[cand] = n + 1
			cand = fmt.Sprintf("%s__s%d", cand, n)
		} else {
			l.usedStaticNames[cand] = 1
		}
		l.staticNames[cd] = cand
		name = cand
	}
	if sd, ok := l.staticMap[name]; ok {
		return sd
	}
	ty := l.resolveType(cd.Type, cd.Mod, nil, nil)
	cv, ok := l.tryEvalConstScalar(cd.Expr, cd.Mod, ty)
	sd := &StaticDef{Name: name, Type: ty, Mut: cd.Mut, HasConstInit: ok, InitVal: cv}
	if _, isTLS := tlsInit(cd); isTLS {
		sd.ThreadLocal, sd.Mut = true, true
	}
	l.staticMap[name] = sd
	l.staticDefs = append(l.staticDefs, staticEntry{sd: sd, cd: cd})
	l.prog.Statics = append(l.prog.Statics, sd)
	return sd
}

// ensureConstFn lowers const item cd (of type ty) into a zero-argument Memo
// function computing its value once, and returns the function's name. Uses
// call it instead of re-lowering the initializer each time: a const built
// from other consts (sha2's K32X4 from K32) would otherwise repeat their
// whole initializers at every element. The value is computed once, as rustc
// does at compile time, so the borrowed rvalues it holds are promoted once.
func (l *lowerer) ensureConstFn(cd *interp.ConstDef, ty *Type) (string, error) {
	return l.ensureConstFnIn(cd, ty, nil, nil, nil)
}

// ensureConstFnIn is ensureConstFn for an expression lowered in a generic
// instance's context (selfTy, tyArgs, const args): a promoted rvalue that
// names the instance's fn items or associated consts.
func (l *lowerer) ensureConstFnIn(cd *interp.ConstDef, ty *Type, selfTy *Type, tyArgs map[string]*Type, constArgs map[string]int64) (string, error) {
	if name, ok := l.constFns[cd]; ok {
		return name, nil
	}
	if l.constFns == nil {
		l.constFns = map[*interp.ConstDef]string{}
	}
	cratePfx := ""
	if cd.Mod != nil && cd.Mod.Crate != nil && cd.Mod.Crate.Name != "" && cd.Mod.Crate.Name != "main" {
		cratePfx = cd.Mod.Crate.Name + "_"
	}
	name := "gr_const_" + sanitizeIdent(cratePfx+cd.Mod.Path+"_"+cd.Name)
	if n := l.usedStaticNames[name]; n > 0 {
		l.usedStaticNames[name] = n + 1
		name = fmt.Sprintf("%s__c%d", name, n)
	} else {
		l.usedStaticNames[name] = 1
	}
	l.constFns[cd] = name
	mfn := &Function{
		Name:    name,
		Rust:    cd.Name,
		RetType: ty,
		Locals:  []Local{{ID: 0, Name: "_ret", Type: ty, Mut: true}},
		Memo:    true,
	}
	l.fnMap[name] = mfn
	l.prog.Functions = append(l.prog.Functions, mfn)
	savedConsts, savedBounds := l.curConstArgs, l.boundGens
	l.curConstArgs, l.boundGens = constArgs, nil
	defer func() { l.curConstArgs, l.boundGens = savedConsts, savedBounds }()
	fb := &fnBuilder{
		l:            l,
		fn:           mfn,
		mod:          cd.Mod,
		selfTy:       selfTy,
		tyArgs:       tyArgs,
		terminated:   map[BlockID]bool{},
		localFns:     map[string]*interp.FnDef{},
		localConsts:  map[string]*syntax.ConstItem{},
		localTypes:   map[string]*interp.TypeDef{},
		movedLocals:  map[LocalID]bool{},
		inStaticInit: true,
	}
	fb.cur = fb.newBlock()
	val := fb.coerce(fb.lowerExpr(cd.Expr, ty), ty)
	if fb.err != nil {
		return "", fb.err
	}
	if !fb.termSet(fb.cur) {
		rv := Rvalue{Kind: RvUse, Left: val, Type: ty}
		if vt := val.Type(); vt != nil && vt.Kind == TyPtr && ty.Kind == TyPtr && !TypeEq(vt, ty) {
			rv = Rvalue{Kind: RvCast, Left: val, CastTy: ty, Type: ty}
		}
		fb.emitAssign(Place{Local: 0, Type: ty}, rv)
		fb.terminate(Terminator{Kind: TermReturn})
	}
	return name, nil
}

func (l *lowerer) tryEvalConstScalar(e syntax.Expr, mod *interp.Module, want *Type) (ConstVal, bool) {
	if want == nil || e == nil {
		return ConstVal{}, false
	}
	if want.Kind == TyU128 || want.Kind == TyI128 {
		if v, ok := l.cp.EvalConstBig(e, mod); ok {
			return const128(v, want), true
		}
		return ConstVal{}, false
	}
	switch {
	case want.IsFloat():
		if f, ok := l.cp.EvalConstFloat(e, mod); ok {
			return ConstVal{Kind: ConstFloat, Type: want, Float: f}, true
		}
	case want.Kind == TyBool:
		if b, ok := l.cp.EvalConstBool(e, mod); ok {
			return ConstVal{Kind: ConstBool, Type: BoolTy, Bool: b}, true
		}
	case want.Kind == TyStr:
		if s, ok := l.cp.EvalConstStr(e, mod); ok {
			return ConstVal{Kind: ConstStr, Type: StrTy, Str: s}, true
		}
	case want.IsInt():
		if n, ok := l.cp.EvalConstInt(e, mod); ok {
			if want.IsUnsignedInt() {
				return ConstVal{Kind: ConstUint, Type: want, Uint: uint64(n)}, true
			}
			return ConstVal{Kind: ConstInt, Type: want, Int: n}, true
		}
	}
	return ConstVal{}, false
}

func (l *lowerer) lowerStaticInits() error {
	hasNeed := false
	for _, se := range l.staticDefs {
		if !se.sd.HasConstInit && se.cd.Expr != nil {
			hasNeed = true
			break
		}
	}
	if !hasNeed {
		return nil
	}
	mfn := &Function{
		Name:    "gr_init_statics",
		Rust:    "__init_statics",
		RetType: UnitTy,
		Locals:  []Local{{ID: 0, Name: "_ret", Type: UnitTy, Mut: true}},
	}
	fb := &fnBuilder{
		l:            l,
		fn:           mfn,
		mod:          l.cp.Crate.Root,
		terminated:   map[BlockID]bool{},
		localFns:     map[string]*interp.FnDef{},
		localConsts:  map[string]*syntax.ConstItem{},
		localTypes:   map[string]*interp.TypeDef{},
		movedLocals:  map[LocalID]bool{},
		inStaticInit: true,
	}
	fb.cur = fb.newBlock()
	done := map[int]bool{}
	var initOne func(i int) error
	initOne = func(i int) error {
		if done[i] {
			return nil
		}
		done[i] = true
		se := l.staticDefs[i]
		if se.sd.HasConstInit || se.cd.Expr == nil {
			return nil
		}
		// rustc evaluates statics at compile time, so one may read another
		// declared later: initialize what this one reads first.
		for _, d := range l.staticDeps(se.cd) {
			if err := initOne(d); err != nil {
				return err
			}
		}
		return l.lowerStaticInit(fb, se)
	}
	for i := 0; i < len(l.staticDefs); i++ {
		if err := initOne(i); err != nil {
			return err
		}
	}
	fb.terminate(Terminator{Kind: TermReturn})
	l.fnMap[mfn.Name] = mfn
	l.prog.Functions = append(l.prog.Functions, mfn)
	l.prog.InitFn = mfn.Name
	return nil
}

// staticDeps lists the l.staticDefs indices of the statics cd's initializer
// reads, directly or through consts.
func (l *lowerer) staticDeps(cd *interp.ConstDef) []int {
	idx := map[*interp.ConstDef]int{}
	for i, se := range l.staticDefs {
		idx[se.cd] = i
	}
	var out []int
	seen := map[*interp.ConstDef]bool{cd: true}
	var scan func(c *interp.ConstDef)
	scan = func(c *interp.ConstDef) {
		if c.Expr == nil {
			return
		}
		interp.VisitSyntax(c.Expr, func(n any) bool {
			pe, ok := n.(*syntax.PathExpr)
			if !ok || pe.Path == nil {
				return true
			}
			dep, ok := l.cp.ResolveValue(pe.Path, c.Mod).(*interp.ConstDef)
			if !ok || seen[dep] {
				return true
			}
			seen[dep] = true
			if dep.Static {
				if i, ok := idx[dep]; ok {
					out = append(out, i)
				}
				return true
			}
			scan(dep)
			return true
		})
	}
	scan(cd)
	return out
}

// lowerStaticInit stores the value of one static's initializer.
func (l *lowerer) lowerStaticInit(fb *fnBuilder, se staticEntry) error {
	if init, isTLS := tlsInit(se.cd); isTLS {
		// Each thread computes its own value on first access.
		inner := *se.cd
		inner.Expr = init
		name, err := l.ensureConstFn(&inner, se.sd.Type)
		if err != nil {
			return err
		}
		l.fnMap[name].Memo = false
		se.sd.InitFn = name
		return nil
	}
	fb.mod = se.cd.Mod
	val := fb.lowerExpr(se.cd.Expr, se.sd.Type)
	if fb.err != nil {
		return fb.err
	}
	val = fb.coerce(val, se.sd.Type)
	fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "static_store", AggName: se.sd.Name, Elems: []Operand{val}, Type: UnitTy})
	return nil
}

// tlsInit returns the initializer of a `thread_local!` static (expanded as
// `static NAME: T = local_key(init)`).
func tlsInit(cd *interp.ConstDef) (syntax.Expr, bool) {
	if cd == nil || !cd.Static {
		return nil, false
	}
	if be, ok := cd.Expr.(*syntax.BuiltinExpr); ok && be.Name == "local_key" && len(be.Args) == 1 {
		return be.Args[0], true
	}
	return nil, false
}

func (l *lowerer) evalConstInt(e syntax.Expr, mod *interp.Module, selfTy *Type, tyArgs map[string]*Type) (int64, bool) {
	if e == nil {
		return 0, false
	}
	e = unwrapParens(e)
	if lit, ok := e.(*syntax.LitExpr); ok && lit.Kind == syntax.LitBool {
		if lit.Bool {
			return 1, true
		}
		return 0, true
	}
	if me, ok := e.(*syntax.MacroExpr); ok && me.Mac != nil {
		if exp := l.cp.ExpandExprMacro(me.Mac, mod); exp != nil {
			return l.evalConstInt(exp, mod, selfTy, tyArgs)
		}
	}
	if ue, ok := e.(*syntax.UnaryExpr); ok {
		if v, ok2 := l.evalConstInt(ue.X, mod, selfTy, tyArgs); ok2 {
			switch ue.Op {
			case "-":
				return -v, true
			case "!":
				if v == 0 {
					return 1, true
				}
				return 0, true
			}
		}
	}
	if be, ok := e.(*syntax.BlockExpr); ok && len(be.Stmts) == 1 {
		if es, isES := be.Stmts[0].(*syntax.ExprStmt); isES && !es.Semi {
			return l.evalConstInt(es.Expr, mod, selfTy, tyArgs)
		}
	}
	if ce, ok := e.(*syntax.CastExpr); ok {
		return l.evalConstInt(ce.X, mod, selfTy, tyArgs)
	}
	if bin, ok := e.(*syntax.BinaryExpr); ok {
		lv, lok := l.evalConstInt(bin.L, mod, selfTy, tyArgs)
		rv, rok := l.evalConstInt(bin.R, mod, selfTy, tyArgs)
		if lok && rok {
			switch bin.Op {
			case "+":
				return lv + rv, true
			case "-":
				return lv - rv, true
			case "*":
				return lv * rv, true
			case "/":
				if rv != 0 {
					return lv / rv, true
				}
			case "<<":
				return lv << uint(rv), true
			case ">>":
				return lv >> uint(rv), true
			case "&":
				return lv & rv, true
			case "|":
				return lv | rv, true
			case "^":
				return lv ^ rv, true
			case "==":
				if lv == rv {
					return 1, true
				}
				return 0, true
			case "!=":
				if lv != rv {
					return 1, true
				}
				return 0, true
			case "<":
				if lv < rv {
					return 1, true
				}
				return 0, true
			case "<=":
				if lv <= rv {
					return 1, true
				}
				return 0, true
			case ">":
				if lv > rv {
					return 1, true
				}
				return 0, true
			case ">=":
				if lv >= rv {
					return 1, true
				}
				return 0, true
			}
		}
	}
	if ie, ok := e.(*syntax.IfExpr); ok && ie.Else != nil {
		if cv, cok := l.evalConstInt(ie.Cond, mod, selfTy, tyArgs); cok {
			if cv != 0 {
				return l.evalConstInt(ie.Then, mod, selfTy, tyArgs)
			}
			return l.evalConstInt(ie.Else, mod, selfTy, tyArgs)
		}
	}
	if pe, ok := e.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && l.curConstArgs != nil {
		if cv, ok2 := l.curConstArgs[pe.Path.Segments[0].Name]; ok2 {
			return cv, true
		}
	}
	if v, ok := l.cp.EvalConstInt(e, mod); ok {
		return v, true
	}
	if pe, ok := unwrapParens(e).(*syntax.PathExpr); ok && len(pe.Path.Segments) == 2 {
		tp := &syntax.Path{Segments: pe.Path.Segments[:1]}
		ct := l.resolvePathType(tp, mod, selfTy, tyArgs)
		cname := pe.Path.Segments[1].Name
		if ct != nil {
			if ct.Kind == TyStruct || ct.Kind == TyEnum {
				td := l.structDefs[ct.Name]
				if td == nil {
					td = l.enumDefs[ct.Name]
				}
				if td != nil {
					for _, im := range td.Impls {
						if ci, ok2 := im.Consts[cname]; ok2 && ci.Value != nil {
							if v2, ok3 := l.evalConstInt(ci.Value, im.Mod, ct, nil); ok3 {
								return v2, true
							}
						}
					}
				}
			}
			for _, tr := range l.allTraits {
				for _, im := range tr.Impls {
					if sub, mok := l.matchImplSelf(im, ct); mok {
						if ci, ok2 := im.Consts[cname]; ok2 && ci.Value != nil {
							if v2, ok3 := l.evalConstInt(ci.Value, im.Mod, ct, sub); ok3 {
								return v2, true
							}
						}
						if ci, ok2 := tr.Consts[cname]; ok2 && ci.Value != nil {
							if v2, ok3 := l.evalConstInt(ci.Value, tr.Mod, ct, sub); ok3 {
								return v2, true
							}
						}
					}
				}
			}
			if ct.Kind == TyF32 {
				switch cname {
				case "MANTISSA_DIGITS":
					return 24, true
				case "DIGITS":
					return 6, true
				case "RADIX":
					return 2, true
				case "MIN_EXP":
					return -125, true
				case "MAX_EXP":
					return 128, true
				case "MIN_10_EXP":
					return -37, true
				case "MAX_10_EXP":
					return 38, true
				}
			} else if ct.Kind == TyF64 {
				switch cname {
				case "MANTISSA_DIGITS":
					return 53, true
				case "DIGITS":
					return 15, true
				case "RADIX":
					return 2, true
				case "MIN_EXP":
					return -1021, true
				case "MAX_EXP":
					return 1024, true
				case "MIN_10_EXP":
					return -307, true
				case "MAX_10_EXP":
					return 308, true
				}
			}
		}
	}
	return 0, false
}

func (l *lowerer) evalConst(e syntax.Expr, mod *interp.Module, want *Type) ConstVal {
	if want != nil && want.IsFloat() {
		if f, ok := l.cp.EvalConstFloat(e, mod); ok {
			return ConstVal{Kind: ConstFloat, Type: want, Float: f}
		}
	}
	if want != nil && want.Kind == TyBool {
		if b, ok := l.cp.EvalConstBool(e, mod); ok {
			return ConstVal{Kind: ConstBool, Type: BoolTy, Bool: b}
		}
	}
	if want != nil && want.Kind == TyStr {
		if s, ok := l.cp.EvalConstStr(e, mod); ok {
			return ConstVal{Kind: ConstStr, Type: StrTy, Str: s}
		}
	}
	if want != nil && (want.Kind == TyU128 || want.Kind == TyI128) {
		if v, ok := l.cp.EvalConstBig(e, mod); ok {
			return const128(v, want)
		}
	}
	if n, ok := l.cp.EvalConstInt(e, mod); ok {
		if want == nil {
			want = I32Ty
		}
		if want.IsUnsignedInt() {
			return ConstVal{Kind: ConstUint, Type: want, Uint: uint64(n)}
		}
		return ConstVal{Kind: ConstInt, Type: want, Int: n}
	}
	if f, ok := l.cp.EvalConstFloat(e, mod); ok {
		if want == nil {
			want = F64Ty
		}
		return ConstVal{Kind: ConstFloat, Type: want, Float: f}
	}
	if s, ok := l.cp.EvalConstStr(e, mod); ok {
		return ConstVal{Kind: ConstStr, Type: StrTy, Str: s}
	}
	if b, ok := l.cp.EvalConstBool(e, mod); ok {
		return ConstVal{Kind: ConstBool, Type: BoolTy, Bool: b}
	}
	return ConstVal{Kind: ConstInt, Type: I32Ty, Int: 0}
}

// const128 is the constant v of the 128-bit integer type ty (wrapped to 128
// bits): Hi carries the high word when v does not fit 64 bits.
func const128(v *big.Int, ty *Type) ConstVal {
	m := new(big.Int).And(v, new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1)))
	lo := m.Uint64()
	hi := new(big.Int).Rsh(m, 64).Uint64()
	if ty.Kind == TyU128 {
		return ConstVal{Kind: ConstUint, Type: ty, Uint: lo, Hi: hi}
	}
	if v.IsInt64() {
		return ConstVal{Kind: ConstInt, Type: ty, Int: v.Int64()}
	}
	return ConstVal{Kind: ConstInt, Type: ty, Int: int64(lo), Hi: hi}
}

// containsInfer reports whether a syntax.Type contains any `_` wildcard (`*syntax.InferType`).
func containsInfer(t syntax.Type) bool {
	if t == nil {
		return false
	}
	switch x := t.(type) {
	case *syntax.InferType:
		return true
	case *syntax.ParenType:
		return containsInfer(x.Elem)
	case *syntax.RefType:
		return containsInfer(x.Elem)
	case *syntax.PtrType:
		return containsInfer(x.Elem)
	case *syntax.SliceType:
		return containsInfer(x.Elem)
	case *syntax.ArrayType:
		if _, infer := unwrapParens(x.Len).(*syntax.UnderscoreExpr); infer {
			return true
		}
		return containsInfer(x.Elem)
	case *syntax.TupleType:
		for _, el := range x.Elems {
			if containsInfer(el) {
				return true
			}
		}
	case *syntax.FnPtrType:
		for _, p := range x.Params {
			if containsInfer(p) {
				return true
			}
		}
		return containsInfer(x.Ret)
	case *syntax.PathType:
		if x.Path != nil {
			if containsInfer(x.Path.QSelf) {
				return true
			}
			for _, seg := range x.Path.Segments {
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if containsInfer(a.Type) {
							return true
						}
					}
					for _, in := range seg.Args.Inputs {
						if containsInfer(in) {
							return true
						}
					}
					if containsInfer(seg.Args.Output) {
						return true
					}
				}
			}
		}
	}
	return false
}

// resolveType converts a syntax.Type to a concrete monomorphized mir.Type.
func (l *lowerer) resolveTypeInner(t syntax.Type, mod *interp.Module, selfTy *Type, tyArgs map[string]*Type) *Type {
	if t == nil {
		return UnitTy
	}
	switch x := t.(type) {
	case *syntax.ParenType:
		return l.resolveType(x.Elem, mod, selfTy, tyArgs)
	case *syntax.NeverType:
		return NeverTy
	case *syntax.InferType:
		return nil
	case *syntax.MacroType:
		if exp := l.cp.ExpandTypeMacro(x.Mac, mod); exp != nil {
			return l.resolveType(exp, mod, selfTy, tyArgs)
		}
		return UnitTy
	case *syntax.TupleType:
		if len(x.Elems) == 0 {
			return UnitTy
		}
		elems := make([]*Type, len(x.Elems))
		for i, e := range x.Elems {
			elems[i] = l.resolveType(e, mod, selfTy, tyArgs)
		}
		return &Type{Kind: TyTuple, Elems: elems}
	case *syntax.RefType:
		if pt, ok := x.Elem.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "str" {
			return StrTy
		}
		if st, ok := x.Elem.(*syntax.SliceType); ok {
			return &Type{Kind: TySlice, Elem: l.resolveType(st.Elem, mod, selfTy, tyArgs), Mut: x.Mut}
		}
		if dt, ok := x.Elem.(*syntax.DynTraitType); ok {
			d := l.ensureDynTrait(dt, mod, selfTy, tyArgs)
			cp := *d
			cp.Mut = x.Mut
			cp.DynOwned = false
			cp.NoDrop = false
			return &cp
		}
		elem := l.resolveType(x.Elem, mod, selfTy, tyArgs)
		if elem != nil && elem.Kind == TyFormatter {
			return FormatterTy
		}
		// `&mut V` with V a type parameter bound to `&str` / `&[T]` (litemap's
		// `lm_get_mut(i).unwrap().1` for V = &str) is a pointer to that
		// reference: only `&mut str` itself is the fat pointer.
		mutParamRef := false
		if pt, isPT := x.Elem.(*syntax.PathType); isPT && x.Mut && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && tyArgs[pt.Path.Segments[0].Name] != nil {
			mutParamRef = true
		}
		// Likewise `&mut Input<'i>` with `type Input<'i> = &'i str`
		// (toml_edit): any path but `str` itself naming a str is `&str`.
		if pt, isPT := x.Elem.(*syntax.PathType); isPT && x.Mut && pt.Path != nil && len(pt.Path.Segments) > 0 && pt.Path.Segments[len(pt.Path.Segments)-1].Name != "str" {
			if _, isAlias := l.cp.ResolveType(pt.Path, mod).(*interp.TypeAlias); isAlias {
				mutParamRef = true
			}
		}
		if elem != nil && elem.Kind == TyStr {
			if x.Mut {
				if _, isRef := x.Elem.(*syntax.RefType); isRef || mutParamRef {
					return &Type{Kind: TyRef, Elem: StrTy, Mut: true}
				}
			}
			return StrTy
		}
		if elem != nil && elem.Kind == TySlice {
			// Preserve `&mut &[T]` and `&mut slice::Iter<T>` as mutable pointers to fat-pointer values
			// so `*iter = new_iter` mutates the caller's slice/iterator in place!
			if x.Mut {
				if _, isRef := x.Elem.(*syntax.RefType); isRef || mutParamRef {
					return &Type{Kind: TyRef, Elem: elem, Mut: true}
				}
				if pt, isPT := x.Elem.(*syntax.PathType); isPT && len(pt.Path.Segments) > 0 {
					lastSeg := pt.Path.Segments[len(pt.Path.Segments)-1].Name
					if lastSeg == "Iter" || lastSeg == "IterMut" {
						return &Type{Kind: TyRef, Elem: elem, Mut: true}
					}
				}
			}
			cp := *elem
			cp.Mut = x.Mut
			return &cp
		}
		// `&Arc<dyn Tr>` (a field `aut: &'a A` at A = Arc<dyn AcAutomaton>) points
		// at the refcounted handle, `&Box<dyn Tr>` at the box; only `&dyn Tr`
		// (or `&impl Tr`) is the trait object itself.
		if elem != nil && elem.Kind == TyDynTrait && !elem.DynRc && !(elem.DynOwned && namesBox(x.Elem)) {
			cp := *elem
			cp.Mut = x.Mut
			cp.DynOwned = false
			cp.NoDrop = false
			return &cp
		}
		return &Type{Kind: TyRef, Elem: elem, Mut: x.Mut}
	case *syntax.PtrType:
		if pt, ok := x.Elem.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "str" {
			return StrTy
		}
		if st, ok := x.Elem.(*syntax.SliceType); ok {
			return &Type{Kind: TySlice, Elem: l.resolveType(st.Elem, mod, selfTy, tyArgs), Mut: x.Mut, FatPtr: true}
		}
		elem := l.resolveType(x.Elem, mod, selfTy, tyArgs)
		if elem != nil && elem.Kind == TyStr {
			if x.Mut {
				if _, isRef := x.Elem.(*syntax.RefType); isRef {
					return &Type{Kind: TyPtr, Elem: StrTy, Mut: true}
				}
			}
			return StrTy
		}
		if elem != nil && elem.Kind == TySlice {
			// Preserve `&mut &[T]` and `&mut slice::Iter<T>` as mutable pointers to fat-pointer values
			// so `*iter = new_iter` mutates the caller's slice/iterator in place!
			if x.Mut {
				if _, isRef := x.Elem.(*syntax.RefType); isRef {
					return &Type{Kind: TyRef, Elem: elem, Mut: true}
				}
				if pt, isPT := x.Elem.(*syntax.PathType); isPT && len(pt.Path.Segments) > 0 {
					lastSeg := pt.Path.Segments[len(pt.Path.Segments)-1].Name
					if lastSeg == "Iter" || lastSeg == "IterMut" {
						return &Type{Kind: TyRef, Elem: elem, Mut: true}
					}
				}
			}
			cp := *elem
			cp.Mut = x.Mut
			return &cp
		}
		// `*mut Box<dyn Any>` (rayon-core's ScopeBase panic slot) points at the box.
		if elem != nil && elem.Kind == TyDynTrait && !(elem.DynOwned && namesBox(x.Elem)) {
			cp := *elem
			cp.Mut = x.Mut
			cp.DynOwned = false
			cp.NoDrop = false
			return &cp
		}
		return &Type{Kind: TyPtr, Elem: elem, Mut: x.Mut, RawPtr: true}
	case *syntax.SliceType:
		return &Type{Kind: TySlice, Elem: l.resolveType(x.Elem, mod, selfTy, tyArgs)}
	case *syntax.ArrayType:
		n, _ := l.evalConstInt(x.Len, mod, selfTy, tyArgs)
		return &Type{Kind: TyArray, Elem: l.resolveType(x.Elem, mod, selfTy, tyArgs), Len: n}
	case *syntax.FnPtrType:
		ps := make([]*Type, len(x.Params))
		for i, p := range x.Params {
			ps[i] = l.resolveType(p, mod, selfTy, tyArgs)
		}
		ret := UnitTy
		if x.Ret != nil {
			ret = l.resolveType(x.Ret, mod, selfTy, tyArgs)
		}
		return &Type{Kind: TyFnPtr, Elems: ps, Ret: ret}
	case *syntax.DynTraitType:
		return l.ensureDynTrait(x, mod, selfTy, tyArgs)
	case *syntax.ImplTraitType:
		d := l.ensureDynTrait(&syntax.DynTraitType{Pos: x.Pos, Bounds: x.Bounds}, mod, selfTy, tyArgs)
		if d != nil && d.Kind == TyDynTrait && !d.DynOwned {
			// An `impl Trait` value is owned by its holder (`-> impl Fn()`
			// captures drop with it), unlike a `&dyn Trait`.
			cp := *d
			cp.DynOwned = true
			return &cp
		}
		return d
	case *syntax.PathType:
		return l.resolvePathType(x.Path, mod, selfTy, tyArgs)
	}
	return UnitTy
}

func (l *lowerer) resolvePathType(p *syntax.Path, mod *interp.Module, selfTy *Type, tyArgs map[string]*Type) *Type {
	if p == nil || len(p.Segments) == 0 {
		return UnitTy
	}

	// Qualified associated type projection: `<T as Trait>::Assoc` or `<T as Trait>::A::B`
	if p.QSelf != nil {
		if pt, isPt := p.QSelf.(*syntax.PathType); isPt && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" && selfTy == nil && tyArgs != nil && len(p.Segments) >= 1 {
			if bound, ok := tyArgs["Self::"+p.Segments[0].Name]; ok && bound != nil {
				cur := bound
				for _, seg := range p.Segments[1:] {
					cur = l.resolveAssocType(cur, "", seg.Name)
				}
				return cur
			}
		}
		cur := l.resolveType(p.QSelf, mod, selfTy, tyArgs)
		traitName := ""
		if p.QTrait != nil && len(p.QTrait.Segments) > 0 {
			traitName = p.QTrait.Segments[len(p.QTrait.Segments)-1].Name
		}
		var targs []*Type
		if p.QTrait != nil && len(p.QTrait.Segments) > 0 {
			if ga := p.QTrait.Segments[len(p.QTrait.Segments)-1].Args; ga != nil && !ga.Paren {
				for _, a := range ga.Args {
					if a.Type != nil && a.AssocName == "" {
						targs = append(targs, l.resolveType(a.Type, mod, selfTy, tyArgs))
					}
				}
			}
		}
		for i, seg := range p.Segments {
			if i == 0 && len(targs) > 0 {
				// `<N1 as Add<N2>>::Output`: the trait's arguments select the impl.
				cur = l.resolveAssocTypeArgs(cur, traitName, seg.Name, targs)
				continue
			}
			tn := ""
			if i == 0 {
				tn = traitName
			}
			if seg.Args != nil {
				l.gatArgs = l.resolveGATArgs(seg.Args, mod, selfTy, tyArgs)
			}
			cur = l.resolveAssocType(cur, tn, seg.Name)
			l.gatArgs = nil
		}
		return cur
	}

	// Unqualified associated type projection: `Self::Assoc`, `T::Assoc`, `T::A::B`
	if len(p.Segments) >= 2 {
		first := p.Segments[0]
		if first.Name == "Self" && tyArgs != nil {
			if bound, ok := tyArgs["Self::"+p.Segments[1].Name]; ok && bound != nil {
				cur := bound
				for _, seg := range p.Segments[2:] {
					cur = l.resolveAssocType(cur, "", seg.Name)
				}
				return cur
			}
		}
		var base *Type
		if first.Name == "Self" && selfTy != nil {
			base = selfTy
		} else if tyArgs != nil {
			if sub, ok := tyArgs[first.Name]; ok && sub != nil {
				base = sub
			}
		} else if pt := primTypeByName(first.Name); pt != nil {
			if l.cp.ResolveType(p, mod) == nil && p.Segments[1].Name != "Utf8Error" {
				base = pt
			}
		}
		if base != nil {
			cur := base
			rest := p.Segments[1:]
			// `U::ArrayType` with `U: ArrayLength<T>` in scope: the projection
			// goes through the impl of `ArrayLength<T>`, which may bind T only
			// through the trait arguments.
			if first.Name != "Self" {
				if tn, targs, ok := l.projTraitArgs(first.Name, rest[0].Name, selfTy, tyArgs); ok {
					cur = l.resolveAssocTypeArgs(cur, tn, rest[0].Name, targs)
					rest = rest[1:]
				}
			}
			for _, seg := range rest {
				cur = l.resolveAssocType(cur, "", seg.Name)
			}
			return cur
		}
		// Check if first segment is a concrete TypeDef/TypeAlias followed by associated type(s)
		// (only when the full path does NOT resolve directly as a module-qualified type).
		if l.cp.ResolveType(p, mod) == nil {
			firstPath := &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: p.Segments[:1]}
			if ent := l.cp.ResolveType(firstPath, mod); ent != nil {
				switch ent.(type) {
				case *interp.TypeDef, *interp.TypeAlias:
					cur := l.resolvePathType(firstPath, mod, selfTy, tyArgs)
					for _, seg := range p.Segments[1:] {
						cur = l.resolveAssocType(cur, "", seg.Name)
					}
					return cur
				}
			}
		}
	}

	last := p.Segments[len(p.Segments)-1]
	name := last.Name

	if len(p.Segments) == 1 {
		if name == "Self" && selfTy != nil {
			return selfTy
		}
		if tyArgs != nil {
			if sub, ok := tyArgs[name]; ok && sub != nil {
				return sub
			}
		}
		if pt := primTypeByName(name); pt != nil {
			return pt
		}
		// A renamed import (`use core::slice::Iter as SliceIter;`) that does
		// not resolve to a definition is matched by its original path, as
		// the std types modelled by name are.
		if mod != nil && l.cp.ResolveType(p, mod) == nil {
			if ip := mod.TypeImportPath(name); len(ip) > 0 && ip[len(ip)-1] != name {
				full := &syntax.Path{Pos: p.Pos, Segments: make([]syntax.PathSegment, len(ip))}
				for i, s := range ip {
					full.Segments[i] = syntax.PathSegment{Name: s, Pos: last.Pos}
				}
				full.Segments[len(ip)-1].Args = last.Args
				return l.resolvePathType(full, mod, selfTy, tyArgs)
			}
		}
	}

	// Collect generic type arguments on the final segment.
	var gargs []*Type
	var dynArg *syntax.DynTraitType
	if last.Args != nil {
		for i, a := range last.Args.Args {
			if a.Type != nil {
				if i == 0 {
					if dt, isDyn := a.Type.(*syntax.DynTraitType); isDyn {
						dynArg = dt
					}
				}
				gargs = append(gargs, l.resolveType(a.Type, mod, selfTy, tyArgs))
			}
		}
	}

	// `Box<dyn Trait>`, `Rc<dyn Trait>`, `Arc<dyn Trait>` -> TyDynTrait fat pointer!
	if (name == "Box" || name == "Rc" || name == "Arc") && dynArg != nil {
		d := l.ensureDynTrait(dynArg, mod, selfTy, tyArgs)
		cp := *d
		if name == "Box" {
			cp.DynOwned = true
		} else {
			cp.DynRc = true
		}
		return &cp
	}
	// `Box<[T]>`, `Rc<[T]>`, `Arc<[T]>` -> TySlice fat pointer `{ T *ptr; size_t len; }`!
	if (name == "Box" || name == "Rc" || name == "Arc") && len(gargs) == 1 && gargs[0] != nil && gargs[0].Kind == TySlice {
		return gargs[0]
	}
	// `Box<str>`, `Rc<str>`, `Arc<str>` -> StrTy!
	if (name == "Box" || name == "Rc" || name == "Arc") && len(gargs) == 1 && gargs[0] != nil && gargs[0].Kind == TyStr {
		return StrTy
	}

	// Resolve entity in type namespace.
	ent := l.cp.ResolveType(p, mod)
	switch d := ent.(type) {
	case *interp.TypeAlias:
		sub := map[string]*Type{}
		for i, gp := range d.Generics {
			if i < len(gargs) {
				sub[gp] = gargs[i]
			}
		}
		if d.Item != nil {
			for _, gp := range d.Item.Generics.Params {
				if gp.Kind == syntax.TypeParam && sub[gp.Name] == nil && gp.Default != nil {
					sub[gp.Name] = l.resolveType(gp.Default, d.Mod, selfTy, sub)
				}
			}
		}
		return l.resolveType(d.Item.Type, d.Mod, selfTy, sub)
	case *interp.TypeDef:
		if d.Mod != nil && d.Mod.Crate != nil && d.Mod.Crate.Name == "std" && d.Name == "IntoIter" && (d.Mod.Name == "option" || d.Mod.Name == "vec") {
			elem := U8Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyVec, Elem: elem, IterView: true}
		}
		var cargs map[string]int64
		if last.Args != nil && d.Item != nil {
			var gparams []syntax.GenericParam
			switch it := d.Item.(type) {
			case *syntax.StructItem:
				gparams = it.Generics.Params
			case *syntax.EnumItem:
				gparams = it.Generics.Params
			}
			gi := 0
			// gargs holds every argument written as a type, so a const argument
			// written as a path (`B<K, u8>` with K a const param) takes a slot
			// there; drop those so the type arguments line up with the type params.
			slot := func(argIdx int) int {
				n := -1
				for j := 0; j <= argIdx && j < len(last.Args.Args); j++ {
					if last.Args.Args[j].Type != nil {
						n++
					}
				}
				return n
			}
			var dropSlots map[int]bool
			for _, gp := range gparams {
				if gp.Kind == syntax.LifetimeParam {
					continue
				}
				for gi < len(last.Args.Args) && last.Args.Args[gi].Lifetime != "" {
					gi++
				}
				if gi >= len(last.Args.Args) {
					break
				}
				arg := last.Args.Args[gi]
				argIdx := gi
				gi++
				if gp.Kind == syntax.ConstParam {
					var val int64
					var ok bool
					if arg.Const != nil {
						val, ok = l.evalConstInt(arg.Const, mod, selfTy, tyArgs)
					} else if pt, isPT := arg.Type.(*syntax.PathType); isPT && pt.Path != nil {
						if len(pt.Path.Segments) == 1 && l.curConstArgs != nil {
							val, ok = l.curConstArgs[pt.Path.Segments[0].Name]
						}
						if !ok {
							// `B<MAX, u8>` with `const MAX: usize`: a const item
							// named by a path that parsed as a type.
							val, ok = l.evalConstInt(&syntax.PathExpr{Path: pt.Path}, mod, selfTy, tyArgs)
						}
					}
					if arg.Type != nil {
						if dropSlots == nil {
							dropSlots = map[int]bool{}
						}
						dropSlots[slot(argIdx)] = true
					}
					if ok {
						if cargs == nil {
							cargs = map[string]int64{}
						}
						cargs[gp.Name] = val
					}
				}
			}
			if len(dropSlots) > 0 {
				kept := make([]*Type, 0, len(gargs))
				for i, g := range gargs {
					if !dropSlots[i] {
						kept = append(kept, g)
					}
				}
				gargs = kept
			}
		}
		return l.instantiateTypeDefWithConsts(d, gargs, cargs)
	}

	// Fallback for std::iter adapter types (`iter::Filter`, `iter::Map`, `iter::Once`, etc.).
	if psegs := p.Segments; len(psegs) >= 2 && psegs[len(psegs)-2].Name == "iter" {
		if itTy := l.resolveStdIterType(name, gargs); itTy != nil {
			return itTy
		}
	}
	// Fallback for std::collections::{btree_map, hash_map} iterator types.
	if psegs := p.Segments; len(psegs) >= 2 && psegs[len(psegs)-2].Name == "vec" && name == "IntoIter" {
		elem := U8Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyVec, Elem: elem, IterView: true}
	}
	if psegs := p.Segments; len(psegs) >= 2 && (psegs[len(psegs)-2].Name == "btree_set" || psegs[len(psegs)-2].Name == "hash_set") {
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		switch name {
		case "Iter":
			return &Type{Kind: TyVec, Elem: &Type{Kind: TyRef, Elem: elem}, IterView: true}
		case "IntoIter":
			return &Type{Kind: TyVec, Elem: elem, IterView: true}
		}
	}
	if psegs := p.Segments; len(psegs) >= 2 && (psegs[len(psegs)-2].Name == "btree_map" || psegs[len(psegs)-2].Name == "hash_map") {
		kT, vT := StrTy, I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			kT = gargs[0]
		}
		if len(gargs) > 1 && gargs[1] != nil {
			vT = gargs[1]
		}
		switch name {
		case "Iter":
			return &Type{Kind: TyVec, Elem: &Type{Kind: TyTuple, Elems: []*Type{{Kind: TyRef, Elem: kT}, {Kind: TyRef, Elem: vT}}}, IterView: true}
		case "IterMut":
			return &Type{Kind: TyVec, Elem: &Type{Kind: TyTuple, Elems: []*Type{{Kind: TyRef, Elem: kT}, {Kind: TyRef, Elem: vT, Mut: true}}}, IterView: true}
		case "IntoIter":
			return &Type{Kind: TyVec, Elem: &Type{Kind: TyTuple, Elems: []*Type{kT, vT}}, IterView: true}
		case "Keys":
			return &Type{Kind: TyVec, Elem: &Type{Kind: TyRef, Elem: kT}, IterView: true}
		case "Values":
			return &Type{Kind: TyVec, Elem: &Type{Kind: TyRef, Elem: vT}, IterView: true}
		case "ValuesMut":
			return &Type{Kind: TyVec, Elem: &Type{Kind: TyRef, Elem: vT, Mut: true}, IterView: true}
		case "IntoValues":
			return &Type{Kind: TyVec, Elem: vT, IterView: true}
		}
	}

	// `core::iter::Chain<A, B>` (or imported by name): std iterator adapters
	// the prelude does not define are materialized like the ones it does.
	if l.cp.ResolveType(p, mod) == nil {
		fromIter := len(p.Segments) >= 2 && p.Segments[len(p.Segments)-2].Name == "iter"
		if !fromIter && len(p.Segments) == 1 && mod != nil {
			ip := mod.TypeImportPath(name)
			fromIter = len(ip) >= 2 && ip[len(ip)-2] == "iter" && (ip[0] == "std" || ip[0] == "core")
		}
		if fromIter {
			if itTy := l.resolveStdIterType(name, gargs); itTy != nil {
				return itTy
			}
		}
	}
	// Fallback for well-known std types by name.
	switch name {
	case "String", "CString":
		return StringTy
	case "CStr":
		return StrTy
	case "Vec", "VecDeque", "LinkedList", "BinaryHeap":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyVec, Elem: elem, Deque: name == "VecDeque" || name == "LinkedList", Heap: name == "BinaryHeap"}
	case "Pin":
		// `Pin<P>` is P: MIR never moves a pinned value (Box::pin boxes it).
		if len(gargs) > 0 && gargs[0] != nil {
			return gargs[0]
		}
	case "Box":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		if elem.Kind == TyDynTrait {
			cp := *elem
			cp.DynOwned = true
			return &cp
		}
		return &Type{Kind: TyBox, Elem: elem}
	case "Option":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyOption, Elem: elem}
	case "Result":
		okT, errT := UnitTy, StringTy
		if len(gargs) > 0 && gargs[0] != nil {
			okT = gargs[0]
		}
		if len(gargs) > 1 && gargs[1] != nil {
			errT = gargs[1]
		}
		return &Type{Kind: TyResult, Ok: okT, Err: errT}
	case "HashMap", "BTreeMap":
		kT, vT := StrTy, I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			kT = gargs[0]
		}
		if len(gargs) > 1 && gargs[1] != nil {
			vT = gargs[1]
		}
		return &Type{Kind: TyHashMap, Key: kT, Val: vT}
	case "OccupiedEntry", "VacantEntry":
		kT, vT := StrTy, I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			kT = gargs[0]
		}
		if len(gargs) > 1 && gargs[1] != nil {
			vT = gargs[1]
		}
		return l.ensureMapEntryType(name == "OccupiedEntry", &Type{Kind: TyHashMap, Key: kT, Val: vT})
	case "HashSet", "BTreeSet":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyHashSet, Elem: elem}
	case "Rc", "Arc":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyRc, Elem: elem}
	case "Ref", "RefMut":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyRef, Elem: elem, Mut: name == "RefMut", Guard: true}
	case "Weak":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyWeak, Elem: elem}
	case "RefCell":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyRefCell, Elem: elem}
	case "Cell":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyCell, Elem: elem}
	case "UnsafeCell":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyUnsafeCell, Elem: elem}
	case "Path", "OsStr":
		return StrTy
	case "Display":
		if len(p.Segments) >= 2 && p.Segments[len(p.Segments)-2].Name == "path" {
			return StrTy
		}
	case "PathBuf", "OsString":
		return StringTy
	case "DefaultHasher", "SipHasher":
		return HasherTy
	case "RandomState":
		return RandomStateTy
	case "Thread", "ThreadId", "TypeId":
		return U64Ty
	case "Discriminant":
		return I32Ty
	case "Formatter":
		return FormatterTy
	case "DebugStruct", "DebugTuple", "DebugList", "DebugSet", "DebugMap":
		return debugBuilderTy(name)
	case "ParseIntError", "ParseFloatError", "ParseBoolError", "ParseCharError", "TryFromIntError", "CharTryFromError", "Utf8Error", "FromUtf8Error", "TryReserveError":
		return l.stdErrorType(name)
	case "Error":
		if len(p.Segments) >= 2 && p.Segments[len(p.Segments)-2].Name == "fmt" {
			return l.stdErrorType("Error")
		}
		return StringTy
	case "Bytes":
		return &Type{Kind: TyVec, Elem: U8Ty}
	case "Chars":
		return &Type{Kind: TyVec, Elem: CharTy}
	case "CharIndices":
		return &Type{Kind: TyVec, Elem: &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, CharTy}}}
	case "Split", "RSplit", "SplitN", "RSplitN", "SplitTerminator", "RSplitTerminator", "SplitInclusive", "SplitWhitespace", "SplitAsciiWhitespace", "Lines", "Matches":
		if len(p.Segments) >= 2 && p.Segments[len(p.Segments)-2].Name == "slice" && len(gargs) > 0 && gargs[0] != nil {
			return &Type{Kind: TyVec, Elem: &Type{Kind: TySlice, Elem: gargs[0]}}
		}
		return &Type{Kind: TyVec, Elem: StrTy}
	case "Chunks", "ChunksExact", "RChunks", "RChunksExact", "Windows", "ChunksMut", "ChunksExactMut", "RChunksMut", "RChunksExactMut":
		// `slice::Chunks<'a, T>`: MIR materializes `.chunks(n)` as a Vec of
		// subslices (regex-automata's dense StateIter field).
		if len(gargs) > 0 && gargs[0] != nil {
			return &Type{Kind: TyVec, Elem: &Type{Kind: TySlice, Elem: gargs[0], Mut: strings.HasSuffix(name, "Mut")}}
		}
	case "Iter":
		elem := U8Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TySlice, Elem: elem}
	case "IterMut":
		elem := U8Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TySlice, Elem: elem, Mut: true}
	case "MaybeUninit", "ManuallyDrop":
		if len(gargs) > 0 && gargs[0] != nil {
			cp := *gargs[0]
			cp.NoDrop = true
			cp.Uninit = name == "MaybeUninit"
			return &cp
		}
		return UnitTy
	case "NonNull":
		elem := U8Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return nonNullTy(elem)
	case "Wrapping":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return l.ensureWrappingStruct(elem)
	case "Mutex":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyMutex, Elem: elem}
	case "MutexGuard":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyMutexGuard, Elem: elem}
	case "RwLock":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyRwLock, Elem: elem}
	case "RwLockReadGuard":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyRwGuard, Elem: elem, Mut: false}
	case "RwLockWriteGuard":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyRwGuard, Elem: elem, Mut: true}
	case "JoinHandle":
		elem := UnitTy
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyJoinHandle, Elem: elem}
	case "Sender", "SyncSender", "Receiver":
		return l.mpscShimType(name, gargs)
	case "TcpListener":
		return TcpListenerTy
	case "TcpStream":
		return TcpStreamTy
	case "Duration", "Instant", "SystemTime", "BufReader", "BufWriter", "LineWriter", "Stdin", "StdinLock", "File":
		if t := l.shimType(name, gargs); t != nil {
			return t
		}
	case "Ordering":
		return I32Ty
	case "AtomicPtr":
		elem := UnitTy
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyAtomic, Elem: &Type{Kind: TyPtr, Elem: elem, Mut: true}}
	default:
		if name == "str" {
			return StrTy
		}
		if pt := primTypeByName(name); pt != nil {
			return pt
		}
		if at := atomicElemByName(name); at != nil {
			return &Type{Kind: TyAtomic, Elem: at}
		}
	}
	return UnitTy
}

func primTypeByName(name string) *Type {
	switch name {
	case "bool":
		return BoolTy
	case "char":
		return CharTy
	case "i8":
		return I8Ty
	case "i16":
		return I16Ty
	case "i32":
		return I32Ty
	case "i64":
		return I64Ty
	case "i128":
		return I128Ty
	case "isize":
		return IsizeTy
	case "u8":
		return U8Ty
	case "u16":
		return U16Ty
	case "u32":
		return U32Ty
	case "u64":
		return U64Ty
	case "u128":
		return U128Ty
	case "usize":
		return UsizeTy
	case "f32":
		return F32Ty
	case "f64":
		return F64Ty
	case "str":
		return StrTy
	case "c_int":
		return I32Ty
	case "c_uint":
		return U32Ty
	case "c_long":
		return I64Ty
	case "c_ulong":
		return U64Ty
	case "c_char":
		return I8Ty
	case "c_uchar":
		return U8Ty
	case "c_void":
		return UnitTy
	case "c_double":
		return F64Ty
	case "c_float":
		return F32Ty
	}
	return nil
}

func atomicElemByName(name string) *Type {
	switch name {
	case "AtomicBool":
		return BoolTy
	case "AtomicI8":
		return I8Ty
	case "AtomicU8":
		return U8Ty
	case "AtomicI16":
		return I16Ty
	case "AtomicU16":
		return U16Ty
	case "AtomicI32":
		return I32Ty
	case "AtomicU32":
		return U32Ty
	case "AtomicI64":
		return I64Ty
	case "AtomicU64":
		return U64Ty
	case "AtomicIsize":
		return IsizeTy
	case "AtomicUsize":
		return UsizeTy
	}
	return nil
}

func (l *lowerer) ensureMapEntryType(occupied bool, mapTy *Type) *Type {
	prefix := "std_VacantEntry"
	if occupied {
		prefix = "std_OccupiedEntry"
	}
	name := prefix + "__" + mapTy.Key.Mangle() + "__" + mapTy.Val.Mangle()
	if _, ok := l.structMap[name]; !ok {
		sd := &StructDef{
			Name: name,
			Rust: prefix,
			Fields: []Field{
				{Name: "map", Type: &Type{Kind: TyRef, Elem: mapTy, Mut: true}},
				{Name: "key", Type: mapTy.Key},
			},
		}
		l.structMap[name] = sd
		l.prog.Structs = append(l.prog.Structs, sd)
		l.mapEntryTypes[name] = &mapEntryInfo{occupied: occupied, mapTy: mapTy}
	}
	return &Type{Kind: TyStruct, Name: name}
}

func (l *lowerer) instantiateTypeDef(d *interp.TypeDef, gargs []*Type) *Type {
	return l.instantiateTypeDefWithConsts(d, gargs, nil)
}

func (l *lowerer) instantiateTypeDefWithConsts(d *interp.TypeDef, gargs []*Type, cargs map[string]int64) *Type {
	// Well-known std types map directly to MIR builtin types.
	if d.Mod != nil && d.Mod.Crate != nil && d.Mod.Crate.Name == "std" && !strings.HasPrefix(d.Mod.Name, "__gorust") {
		if t := l.stdShimType(d, gargs); t != nil {
			return t
		}
		switch d.Name {
		case "String", "CString":
			return StringTy
		case "CStr":
			return StrTy
		case "Cursor":
			// The interpreter's io::Cursor is native; native code uses the
			// Rust definition in the prelude's __gorust_mir module.
			if d.Kind == interp.TDNative {
				if m, ok := l.cp.Std.Root.Types["__gorust_mir"].(*interp.Module); ok {
					if cd, ok := m.Types["Cursor"].(*interp.TypeDef); ok {
						return l.instantiateTypeDefWithConsts(cd, gargs, cargs)
					}
				}
			}
		case "Condvar", "Barrier", "BarrierWaitResult", "WaitTimeoutResult", "OnceLock", "Thread", "ThreadId", "Scope", "Builder":
			// Native in the interpreter; native code uses the Rust
			// definitions in the prelude's __gorust_mir module.
			if d.Kind == interp.TDNative && (d.Name != "Builder" || stdModIs(d.Mod, "thread")) {
				if td := l.stdTypeDef("__gorust_mir", d.Name); td != nil {
					return l.instantiateTypeDefWithConsts(td, gargs, cargs)
				}
			}
		case "OnceCell":
			// Native code uses the prelude's Rust OnceCell (interior
			// mutability through an UnsafeCell<Option<T>>).
			if d.Kind == interp.TDNative {
				if m, ok := l.cp.Std.Root.Types["__gorust_mir"].(*interp.Module); ok {
					if cd, ok := m.Types["OnceCell"].(*interp.TypeDef); ok {
						return l.instantiateTypeDefWithConsts(cd, gargs, cargs)
					}
				}
			}
		case "PeekMut":
			// The interpreter's PeekMut is native; native code uses the Rust
			// guard in the prelude's __gorust_mir module.
			if d.Kind == interp.TDNative {
				if m, ok := l.cp.Std.Root.Types["__gorust_mir"].(*interp.Module); ok {
					if pd, ok := m.Types["PeekMut"].(*interp.TypeDef); ok {
						return l.instantiateTypeDefWithConsts(pd, gargs, cargs)
					}
				}
			}
		case "Vec", "VecDeque", "LinkedList", "BinaryHeap":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyVec, Elem: elem, Deque: d.Name == "VecDeque" || d.Name == "LinkedList", Heap: d.Name == "BinaryHeap"}
		case "Pin":
			// `Pin<P>` is P: MIR never moves a pinned value (Box::pin boxes it).
			if len(gargs) > 0 && gargs[0] != nil {
				return gargs[0]
			}
		case "Box":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			if elem.Kind == TySlice || elem.Kind == TyStr {
				return elem
			}
			if elem.Kind == TyDynTrait {
				cp := *elem
				cp.DynOwned = true
				return &cp
			}
			return &Type{Kind: TyBox, Elem: elem}
		case "Option":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyOption, Elem: elem}
		case "Result":
			okT, errT := UnitTy, StringTy
			if len(gargs) > 0 && gargs[0] != nil {
				okT = gargs[0]
			}
			if len(gargs) > 1 && gargs[1] != nil {
				errT = gargs[1]
			}
			return &Type{Kind: TyResult, Ok: okT, Err: errT}
		case "HashMap", "BTreeMap":
			kT, vT := StrTy, I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				kT = gargs[0]
			}
			if len(gargs) > 1 && gargs[1] != nil {
				vT = gargs[1]
			}
			return &Type{Kind: TyHashMap, Key: kT, Val: vT}
		case "OccupiedEntry", "VacantEntry":
			kT, vT := StrTy, I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				kT = gargs[0]
			}
			if len(gargs) > 1 && gargs[1] != nil {
				vT = gargs[1]
			}
			return l.ensureMapEntryType(d.Name == "OccupiedEntry", &Type{Kind: TyHashMap, Key: kT, Val: vT})
		case "HashSet", "BTreeSet":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyHashSet, Elem: elem}
		case "Rc", "Arc":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyRc, Elem: elem}
		case "Ref", "RefMut":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyRef, Elem: elem, Mut: d.Name == "RefMut", Guard: true}
		case "Weak":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyWeak, Elem: elem}
		case "RefCell":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyRefCell, Elem: elem}
		case "Cell":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyCell, Elem: elem}
		case "UnsafeCell":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyUnsafeCell, Elem: elem}
		case "Path", "OsStr":
			return StrTy
		case "PathBuf", "OsString":
			return StringTy
		case "DefaultHasher", "SipHasher":
			return HasherTy
		case "RandomState":
			return RandomStateTy
		case "Stdout", "StdoutLock":
			return StdoutTy
		case "Stderr", "StderrLock":
			return StderrTy
		case "TypeId":
			return U64Ty
		case "Discriminant":
			return I32Ty
		case "Location":
			return l.locationTy()
		case "Arguments":
			// `format_args!` lowers to the formatted String.
			if d.Mod != nil && (d.Mod.Path == "fmt" || strings.HasSuffix(d.Mod.Path, "::fmt")) {
				return StringTy
			}
		case "Formatter":
			return FormatterTy
		case "DebugStruct", "DebugTuple", "DebugList", "DebugSet", "DebugMap":
			return debugBuilderTy(d.Name)
		case "ParseIntError", "ParseFloatError", "ParseBoolError", "ParseCharError", "TryFromIntError", "CharTryFromError", "Utf8Error", "FromUtf8Error", "TryReserveError":
			return l.stdErrorType(d.Name)
		case "Error", "TryFromSliceError":
			if d.Name == "Error" && d.Mod != nil && (d.Mod.Path == "fmt" || strings.HasSuffix(d.Mod.Path, "::fmt")) {
				return l.stdErrorType("Error")
			}
			return StringTy
		case "Bytes":
			return &Type{Kind: TyVec, Elem: U8Ty}
		case "Chars":
			return &Type{Kind: TyVec, Elem: CharTy}
		case "CharIndices":
			return &Type{Kind: TyVec, Elem: &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, CharTy}}}
		case "Split", "RSplit", "SplitN", "RSplitN", "SplitTerminator", "RSplitTerminator", "SplitInclusive", "SplitWhitespace", "SplitAsciiWhitespace", "Lines", "Matches":
			if d.Mod != nil && d.Mod.Name == "slice" && len(gargs) > 0 && gargs[0] != nil {
				return &Type{Kind: TyVec, Elem: &Type{Kind: TySlice, Elem: gargs[0]}}
			}
			return &Type{Kind: TyVec, Elem: StrTy}
		case "Iter":
			elem := U8Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TySlice, Elem: elem}
		case "IterMut":
			elem := U8Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TySlice, Elem: elem, Mut: true}
		case "IntoIter":
			if d.Mod != nil && (d.Mod.Path == "vec" || strings.HasSuffix(d.Mod.Path, "::vec")) {
				elem := U8Ty
				if len(gargs) > 0 && gargs[0] != nil {
					elem = gargs[0]
				}
				return &Type{Kind: TyVec, Elem: elem, IterView: true}
			}
		case "Filter", "Take", "Skip", "Rev", "Peekable", "Cloned", "Copied", "Enumerate", "Chain", "Zip", "Once", "Empty", "Map":
			if d.Mod != nil && (d.Mod.Path == "iter" || strings.HasSuffix(d.Mod.Path, "::iter")) {
				if itTy := l.resolveStdIterType(d.Name, gargs); itTy != nil {
					return itTy
				}
			}
			if d.Name == "Once" && d.Kind == interp.TDNative && stdModIs(d.Mod, "sync") {
				if td := l.stdTypeDef("__gorust_mir", "Once"); td != nil {
					return l.instantiateTypeDefWithConsts(td, gargs, cargs)
				}
			}
		case "MaybeUninit", "ManuallyDrop":
			if len(gargs) > 0 && gargs[0] != nil {
				cp := *gargs[0]
				cp.NoDrop = true
				cp.Uninit = d.Name == "MaybeUninit"
				return &cp
			}
			return UnitTy
		case "NonNull":
			elem := U8Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return nonNullTy(elem)
		case "Wrapping":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return l.ensureWrappingStruct(elem)
		case "Mutex":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyMutex, Elem: elem}
		case "MutexGuard":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyMutexGuard, Elem: elem}
		case "RwLock":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyRwLock, Elem: elem}
		case "RwLockReadGuard":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyRwGuard, Elem: elem, Mut: false}
		case "RwLockWriteGuard":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyRwGuard, Elem: elem, Mut: true}
		case "JoinHandle", "ScopedJoinHandle":
			elem := UnitTy
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyJoinHandle, Elem: elem}
		case "Sender", "SyncSender", "Receiver":
			return l.mpscShimType(d.Name, gargs)
		case "TcpListener":
			return TcpListenerTy
		case "TcpStream":
			return TcpStreamTy
		case "Ordering":
			if d.Mod != nil && strings.Contains(d.Mod.Path, "atomic") {
				return I32Ty
			}
		case "AtomicPtr":
			elem := UnitTy
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyAtomic, Elem: &Type{Kind: TyPtr, Elem: elem, Mut: true}}
		default:
			if at := atomicElemByName(d.Name); at != nil {
				return &Type{Kind: TyAtomic, Elem: at}
			}
		}
	}
	if d.Kind == interp.TDPrim {
		if pt := primTypeByName(d.Name); pt != nil {
			return pt
		}
	}

	sub := map[string]*Type{}
	var gpDefaults map[string]syntax.Type
	if d.Item != nil {
		var gparams []syntax.GenericParam
		switch it := d.Item.(type) {
		case *syntax.StructItem:
			gparams = it.Generics.Params
		case *syntax.EnumItem:
			gparams = it.Generics.Params
		}
		for _, gp := range gparams {
			if gp.Kind == syntax.TypeParam && gp.Default != nil {
				if gpDefaults == nil {
					gpDefaults = map[string]syntax.Type{}
				}
				gpDefaults[gp.Name] = gp.Default
			}
			// `struct S<const N: usize = 3>` named without that argument.
			if gp.Kind == syntax.ConstParam && gp.ConstDefault != nil {
				if _, has := cargs[gp.Name]; !has {
					saved := l.curConstArgs
					l.curConstArgs = cargs
					v, ok := l.evalConstInt(gp.ConstDefault, d.Mod, nil, nil)
					l.curConstArgs = saved
					if ok {
						nc := make(map[string]int64, len(cargs)+1)
						for k, cv := range cargs {
							nc[k] = cv
						}
						nc[gp.Name] = v
						cargs = nc
					}
				}
			}
		}
	}
	var suffix strings.Builder
	// An unknown argument before a known one still takes a slot in the name:
	// `Either<i32, ?>` (from `Left(x)`) and `Either<?, i32>` (from
	// `Right(x)`) are different placeholders until an arm merge fills them.
	lastKnown := -1
	for i, g := range gargs {
		if g != nil {
			lastKnown = i
		}
	}
	ti := 0
	for _, gp := range d.Generics {
		if cv, isConst := cargs[gp]; isConst {
			fmt.Fprintf(&suffix, "__c%x", uint64(cv))
			continue
		}
		if ti < len(gargs) && gargs[ti] != nil {
			sub[gp] = gargs[ti]
			suffix.WriteString("__")
			suffix.WriteString(gargs[ti].Mangle())
			ti++
		} else if defAst, hasDef := gpDefaults[gp]; hasDef {
			// `T = [u8; N]` evaluates N with this instance's const args.
			saved := l.curConstArgs
			l.curConstArgs = cargs
			dt := l.resolveType(defAst, d.Mod, nil, sub)
			l.curConstArgs = saved
			if dt != nil {
				sub[gp] = dt
				suffix.WriteString("__")
				suffix.WriteString(dt.Mangle())
			}
			ti++
		} else {
			if ti < lastKnown {
				suffix.WriteString("__x")
			}
			ti++
		}
	}
	baseName, hasBase := l.tdNames[d]
	if !hasBase {
		cratePfx := ""
		if d.Mod != nil && d.Mod.Crate != nil && d.Mod.Crate.Name != "" && d.Mod.Crate.Name != "main" {
			cratePfx = d.Mod.Crate.Name + "__"
		}
		cand := "gr_ty_" + sanitizeIdent(cratePfx+d.Path)
		if n := l.usedTdNames[cand]; n > 0 {
			l.usedTdNames[cand] = n + 1
			cand = fmt.Sprintf("%s__b%d", cand, n)
		} else {
			l.usedTdNames[cand] = 1
		}
		l.tdNames[d] = cand
		baseName = cand
	}
	mangled := baseName + suffix.String()
	if _, seen := l.adtSrc[mangled]; !seen {
		if l.adtSrc == nil {
			l.adtSrc = map[string]adtSource{}
		}
		src := adtSource{def: d, sub: map[string]*Type{}, consts: map[string]int64{}}
		for k, v := range sub {
			src.sub[k] = v
		}
		for k, v := range cargs {
			src.consts[k] = v
		}
		l.adtSrc[mangled] = src
	}
	// Field types like `data: U::ArrayType` see the definition's bounds.
	var defGens *syntax.Generics
	switch it := d.Item.(type) {
	case *syntax.StructItem:
		defGens = &it.Generics
	case *syntax.EnumItem:
		defGens = &it.Generics
	}
	savedGens := l.boundGens
	l.boundGens = nil
	if defGens != nil {
		l.boundGens = []boundScope{{gens: defGens, mod: d.Mod}}
	}
	defer func() { l.boundGens = savedGens }()

	switch d.Kind {
	case interp.TDStruct, interp.TDUnion:
		ty := &Type{Kind: TyStruct, Name: mangled}
		if _, exists := l.structMap[mangled]; !exists {
			st := &StructDef{
				Name:    mangled,
				Rust:    d.Name,
				ReprC:   hasReprC(d.Item),
				Pack:    reprPack(d.Item),
				Align:   reprAlign(d.Item),
				Tuple:   d.SKind == syntax.TupleFields,
				IsUnion: d.Kind == interp.TDUnion,
			}
			l.structMap[mangled] = st
			l.structDefs[mangled] = d
			l.structSubs[mangled] = sub
			if len(cargs) > 0 {
				l.structConstSubs[mangled] = cargs
			}
			savedC := l.curConstArgs
			if len(cargs) > 0 {
				l.curConstArgs = cargs
			}
			for i, f := range d.Fields {
				fname := f.Name
				if fname == "" {
					fname = fmt.Sprintf("f%d", i)
				}
				st.Fields = append(st.Fields, Field{
					Name: fname,
					Type: l.resolveType(f.Type, d.Mod, ty, sub),
				})
			}
			if l.hasDynTail(ty) {
				// The concrete value's size and alignment, recorded when a
				// sized instance is unsized to this trait-object tail.
				st.Fields = append(st.Fields, Field{Name: "__size", Type: UsizeTy}, Field{Name: "__align", Type: UsizeTy})
			}
			l.curConstArgs = savedC
			l.prog.Structs = append(l.prog.Structs, st)
		}
		return ty
	case interp.TDEnum:
		ty := &Type{Kind: TyEnum, Name: mangled}
		if _, exists := l.enumMap[mangled]; !exists {
			en := &EnumDef{
				Name:    mangled,
				Rust:    d.Name,
				ReprC:   hasReprC(d.Item),
				ReprInt: reprIntType(d.Item),
			}
			l.enumMap[mangled] = en
			l.enumDefs[mangled] = d
			l.enumSubs[mangled] = sub
			for _, v := range d.Variants {
				ev := EnumVariant{
					Name:  v.Name,
					Disc:  v.Disc,
					Tuple: v.Kind == syntax.TupleFields,
				}
				for i, f := range v.Fields {
					fname := f.Name
					if fname == "" {
						fname = fmt.Sprintf("f%d", i)
					}
					ev.Fields = append(ev.Fields, Field{
						Name: fname,
						Type: l.resolveType(f.Type, d.Mod, ty, sub),
					})
				}
				en.Variants = append(en.Variants, ev)
			}
			l.prog.Enums = append(l.prog.Enums, en)
		}
		return ty
	}
	return UnitTy
}

func hasReprC(it syntax.Item) bool {
	var attrs []syntax.Attr
	switch x := it.(type) {
	case *syntax.StructItem:
		attrs = x.Attrs
	case *syntax.EnumItem:
		attrs = x.Attrs
	}
	for _, a := range attrs {
		if a.Path == "repr" {
			for _, tok := range a.Tokens {
				if tok.Text == "C" {
					return true
				}
			}
		}
	}
	return false
}

// reprIntType returns the integer type named by an enum's `#[repr(..)]`
// (`repr(u8)`, `repr(C, i32)`), or nil.
func reprIntType(it syntax.Item) *Type {
	en, ok := it.(*syntax.EnumItem)
	if !ok {
		return nil
	}
	ints := map[string]*Type{"u8": U8Ty, "u16": U16Ty, "u32": U32Ty, "u64": U64Ty, "i8": I8Ty, "i16": I16Ty, "i32": I32Ty, "i64": I64Ty, "usize": UsizeTy, "isize": IsizeTy}
	for _, a := range en.Attrs {
		if a.Path != "repr" {
			continue
		}
		for _, tok := range a.Tokens {
			if t := ints[tok.Text]; t != nil {
				return t
			}
		}
	}
	return nil
}

func (l *lowerer) mangleFn(fn *interp.FnDef, selfTy *Type, tyArgs map[string]*Type) string {
	var b strings.Builder
	b.WriteString("gr_fn_")
	if selfTy != nil {
		b.WriteString(selfTy.Mangle())
		b.WriteString("__")
		if fn.Impl != nil && fn.Impl.Trait != nil {
			b.WriteString(l.traitMangle(fn.Impl.Trait))
			if fn.Impl.TraitPath != nil && len(fn.Impl.TraitPath.Segments) > 0 {
				tseg := fn.Impl.TraitPath.Segments[len(fn.Impl.TraitPath.Segments)-1]
				if tseg.Args != nil {
					for _, a := range tseg.Args.Args {
						switch {
						case a.Const != nil:
							// `impl T<1> for W` beside `impl T<2> for W`.
							if v, ok := l.evalConstInt(a.Const, fn.Impl.Mod, selfTy, tyArgs); ok {
								fmt.Fprintf(&b, "_c%x", uint64(v))
							}
						case a.Type != nil:
							if pt, ok := a.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && l.curConstArgs != nil {
								// `impl<const N: usize> T<N> for S`, per N.
								if cv, isConst := l.curConstArgs[pt.Path.Segments[0].Name]; isConst && implHasConstParam(fn.Impl, pt.Path.Segments[0].Name) {
									fmt.Fprintf(&b, "_c%x", uint64(cv))
									continue
								}
							}
							at := l.resolveType(a.Type, fn.Impl.Mod, selfTy, tyArgs)
							b.WriteString("_")
							b.WriteString(at.Mangle())
						}
					}
				}
			}
			b.WriteString("__")
		}
	} else if fn.Mod != nil {
		if base, hasBase := l.fnNames[fn]; hasBase {
			b.WriteString(base)
			goto afterFnName
		}
		var nb strings.Builder
		if fn.Mod.Crate != nil && fn.Mod.Crate.Name != "" && fn.Mod.Crate.Name != "main" {
			nb.WriteString(sanitizeIdent(fn.Mod.Crate.Name))
			nb.WriteString("__")
		}
		if fn.Mod.Path != "" && fn.Mod.Path != "crate" {
			nb.WriteString(sanitizeIdent(fn.Mod.Path))
			nb.WriteString("__")
		}
		nb.WriteString(sanitizeIdent(fn.Name))
		cand := nb.String()
		if n := l.usedFnNames[cand]; n > 0 {
			l.usedFnNames[cand] = n + 1
			cand = fmt.Sprintf("%s__f%d", cand, n)
		} else {
			l.usedFnNames[cand] = 1
		}
		l.fnNames[fn] = cand
		b.WriteString(cand)
		goto afterFnName
	}
	b.WriteString(sanitizeIdent(fn.Name))
afterFnName:
	if fn.Impl != nil && len(fn.Impl.Params) > 0 && tyArgs != nil {
		for _, gp := range fn.Impl.Params {
			if t, ok := tyArgs[gp]; ok && t != nil {
				b.WriteString("__")
				b.WriteString(t.Mangle())
			}
		}
	}
	// A trait's provided method is instantiated per trait argument too
	// (PartialEq<u32>::ne and PartialEq<Self>::ne on one type).
	if fn.Impl == nil && fn.Trait != nil && fn.Trait.Item != nil && tyArgs != nil {
		for _, gp := range fn.Trait.Item.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				if t, ok := tyArgs[gp.Name]; ok && t != nil {
					b.WriteString("__")
					b.WriteString(t.Mangle())
				}
			}
		}
	}
	if fn.Item != nil {
		for _, gp := range fn.Item.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				if t, ok := tyArgs[gp.Name]; ok && t != nil {
					b.WriteString("__")
					b.WriteString(t.Mangle())
					if paramBoundedByAny(&fn.Item.Sig.Generics, gp) {
						if k := closureIDKey(t); k != "" {
							b.WriteString("_tid_" + sanitizeIdent(k))
						}
					}
				}
			} else if gp.Kind == syntax.ConstParam && l.curConstArgs != nil {
				if cv, ok := l.curConstArgs[gp.Name]; ok {
					fmt.Fprintf(&b, "__c%x", uint64(cv))
				}
			}
		}
		for i := range fn.Item.Sig.Params {
			key := fmt.Sprintf("__apit_%d", i)
			if t, ok := tyArgs[key]; ok && t != nil {
				b.WriteString("__")
				b.WriteString(t.Mangle())
			}
		}
	}
	return b.String()
}

// traitMangle names a trait in mangled method names: its own name, with a
// numeric suffix for a later, distinct trait of the same name (two modules
// each declaring `trait double` with `impl double for Box<usize>`).
func (l *lowerer) traitMangle(tr *interp.TraitDef) string {
	if n, ok := l.traitNames[tr]; ok {
		return n
	}
	if l.traitNames == nil {
		l.traitNames = map[*interp.TraitDef]string{}
		l.usedTraitNames = map[string]int{}
	}
	n := sanitizeIdent(tr.Name)
	if k := l.usedTraitNames[n]; k > 0 {
		l.usedTraitNames[n] = k + 1
		n = fmt.Sprintf("%s_t%d", n, k)
	} else {
		l.usedTraitNames[n] = 1
	}
	l.traitNames[tr] = n
	return n
}

// isAPITParam reports whether a parameter's type is argument-position
// `impl Trait`, directly or behind a reference (`&impl Writeable`): its type
// is that of the argument at each call site (recorded as `__apit_<i>`).
// `&impl Fn(..)` stays a `&dyn Fn` (closures get their signature from it).
func isAPITParam(t syntax.Type) bool {
	if r, ok := t.(*syntax.RefType); ok {
		el := r.Elem
		for {
			pt, isParen := el.(*syntax.ParenType)
			if !isParen {
				break
			}
			el = pt.Elem
		}
		it, ok := el.(*syntax.ImplTraitType)
		if !ok {
			return nestedImplTrait(el, 0)
		}
		for _, b := range it.Bounds {
			if b.Trait != nil && len(b.Trait.Segments) > 0 {
				switch b.Trait.Segments[len(b.Trait.Segments)-1].Name {
				case "Fn", "FnMut", "FnOnce":
					return false
				}
			}
		}
		return true
	}
	if _, ok := t.(*syntax.ImplTraitType); ok {
		return true
	}
	// `&Vec<impl Display>`, `Option<impl AsRef<str>>`: the parameter's type is
	// the argument's, as for a top-level `impl Trait`.
	return nestedImplTrait(t, 0)
}

// nestedImplTrait reports whether t mentions a non-closure `impl Trait`
// inside a generic argument, slice, array or tuple.
func nestedImplTrait(t syntax.Type, depth int) bool {
	if depth > 8 {
		return false
	}
	switch x := t.(type) {
	case *syntax.ImplTraitType:
		if depth == 0 {
			return false
		}
		for _, b := range x.Bounds {
			if b.Trait != nil && len(b.Trait.Segments) > 0 {
				switch b.Trait.Segments[len(b.Trait.Segments)-1].Name {
				case "Fn", "FnMut", "FnOnce":
					return false
				}
			}
		}
		return true
	case *syntax.RefType:
		return nestedImplTrait(x.Elem, depth)
	case *syntax.ParenType:
		return nestedImplTrait(x.Elem, depth)
	case *syntax.SliceType:
		return nestedImplTrait(x.Elem, depth+1)
	case *syntax.ArrayType:
		return nestedImplTrait(x.Elem, depth+1)
	case *syntax.TupleType:
		for _, el := range x.Elems {
			if nestedImplTrait(el, depth+1) {
				return true
			}
		}
	case *syntax.PathType:
		if x.Path == nil {
			return false
		}
		for _, s := range x.Path.Segments {
			if s.Args == nil {
				continue
			}
			for _, a := range s.Args.Args {
				if a.Type != nil && nestedImplTrait(a.Type, depth+1) {
					return true
				}
			}
		}
	}
	return false
}

func (l *lowerer) enqueueFn(fn *interp.FnDef, selfTy *Type, tyArgs map[string]*Type) (string, error) {
	mangled := l.mangleFn(fn, selfTy, tyArgs)
	if _, exists := l.fnMap[mangled]; exists {
		return mangled, nil
	}
	// rustc stops polymorphic recursion (`f::<T>` instantiating `f::<&mut
	// T>`, ..) at its recursion limit; a runaway instantiation here is the
	// same error, reported instead of lowering forever.
	for _, t := range tyArgs {
		if t.Depth(instantiationLimit+1) > instantiationLimit {
			return "", fmt.Errorf("reached the recursion limit while instantiating `%s` (type argument nested over %d levels: %.200s)", fn.Name, instantiationLimit, t.String())
		}
	}
	defer l.pushFnBounds(fn)()
	// Create function skeleton so recursive calls see its signature immediately.
	mfn := &Function{
		Name: mangled,
		Rust: fn.Name,
	}
	if fn.Item != nil {
		for _, a := range fn.Item.Attrs {
			if a.Path == "no_mangle" {
				mfn.ExportC = true
			}
		}
	}
	var ccopy map[string]int64
	if selfTy != nil {
		base := selfTy
		for base != nil && (base.Kind == TyRef || base.Kind == TyBox || base.Kind == TyRc) {
			base = base.Elem
		}
		if base != nil && base.Kind == TyStruct {
			if sc := l.structConstSubs[base.Name]; len(sc) > 0 {
				ccopy = make(map[string]int64, len(sc)+len(l.curConstArgs))
				for k, v := range sc {
					ccopy[k] = v
				}
			}
		}
	}
	if len(l.curConstArgs) > 0 {
		if ccopy == nil {
			ccopy = make(map[string]int64, len(l.curConstArgs))
		}
		for k, v := range l.curConstArgs {
			ccopy[k] = v
		}
	}
	// `impl<T, const N: usize> Trait for [T; N]`: bind the impl's const params from the concrete Self.
	if fn.Impl != nil && selfTy != nil {
		for k, v := range l.implConstArgs(fn.Impl, selfTy) {
			if ccopy == nil {
				ccopy = map[string]int64{}
			}
			if _, ok := ccopy[k]; !ok {
				ccopy[k] = v
			}
		}
	}
	// A trait's default method sees the trait's const params as the impl
	// for Self names them (`impl Print<L> for Printer`), else their defaults
	// (`trait Trait<const N: u8 = 12>`).
	if fn.Trait != nil && fn.Impl == nil && fn.Trait.Item != nil && selfTy != nil {
		for k, v := range l.traitConstArgs(fn.Trait, selfTy, ccopy) {
			if ccopy == nil {
				ccopy = map[string]int64{}
			}
			if _, ok := ccopy[k]; !ok {
				ccopy[k] = v
			}
		}
	}
	// The signature sees the impl's const params bound from the concrete Self
	// (`fn f(&self) -> B<K, u8>` in `impl<const K: usize> B<K, M>`).
	savedConsts := l.curConstArgs
	l.curConstArgs = ccopy
	defer func() { l.curConstArgs = savedConsts }()
	// `fn par_iter(&self) -> Self::Iter` in `impl<I> ParRef for I`: Self::Iter
	// is this impl's `type Iter`, not another trait's impl for the same Self
	// (rayon: `Vec<T>: IntoParallelIterator` also has an `Iter`).
	if fn.Impl != nil && fn.Impl.Trait != nil && selfTy != nil && len(fn.Impl.Types) > 0 {
		cp := make(map[string]*Type, len(tyArgs)+len(fn.Impl.Types))
		for k, v := range tyArgs {
			cp[k] = v
		}
		for name, ast := range fn.Impl.Types {
			if cp["Self::"+name] == nil {
				if t := l.resolveImplAssoc(fn.Impl, ast, selfTy, tyArgs); t != nil {
					cp["Self::"+name] = t
				}
			}
		}
		tyArgs = cp
	}
	retTy := UnitTy
	if fn.Item != nil && fn.Item.Sig.Async {
		// An async fn returns its body's future (mir/lower_async.go).
		retTy = l.resolveType(asyncFutureType(fn.Item.Pos, fn.Item.Sig.Ret), fn.Mod, selfTy, tyArgs)
	} else if fn.Item != nil && fn.Item.Sig.Ret != nil {
		retTy = l.resolveType(fn.Item.Sig.Ret, fn.Mod, selfTy, tyArgs)
	}
	mfn.RetType = retTy
	// Local 0 is always the return place.
	mfn.Locals = append(mfn.Locals, Local{ID: 0, Name: "_ret", Type: retTy, Mut: true})

	// Self parameter (if method).
	if fn.Item != nil && fn.Item.Sig.SelfParam != nil {
		sp := fn.Item.Sig.SelfParam
		st := selfTy
		if sp.Ref {
			st = &Type{Kind: TyRef, Elem: selfTy, Mut: sp.Mut}
		} else if sp.Type != nil {
			st = l.resolveType(sp.Type, fn.Mod, selfTy, tyArgs)
		}
		id := LocalID(len(mfn.Locals))
		mfn.Locals = append(mfn.Locals, Local{ID: id, Name: "self", Type: st, Mut: sp.Mut})
		mfn.Params = append(mfn.Params, id)
	}
	// Regular parameters.
	if fn.Item != nil {
		for i, p := range fn.Item.Sig.Params {
			var pt *Type
			if isAPITParam(p.Type) && tyArgs != nil {
				if subT, ok := tyArgs[fmt.Sprintf("__apit_%d", i)]; ok && subT != nil {
					pt = subT
				}
			}
			if pt == nil {
				pt = l.resolveType(p.Type, fn.Mod, selfTy, tyArgs)
			}
			pname := fmt.Sprintf("arg%d", i)
			isMut := false
			if ip, ok := p.Pat.(*syntax.IdentPat); ok {
				pname = ip.Name
				isMut = ip.Mut
			}
			id := LocalID(len(mfn.Locals))
			mfn.Locals = append(mfn.Locals, Local{ID: id, Name: pname, Type: pt, Mut: isMut})
			mfn.Params = append(mfn.Params, id)
		}
	}

	mfn.Tracked = fn.TrackCallerUser()
	l.fnMap[mangled] = mfn
	l.prog.Functions = append(l.prog.Functions, mfn)
	l.queue = append(l.queue, monoWork{
		mangled:   mangled,
		fn:        fn,
		selfTy:    selfTy,
		tyArgs:    tyArgs,
		constArgs: ccopy,
	})
	return mangled, nil
}

// inferImplConstsFromStruct binds an impl's const params named in its self
// type's arguments (`impl<const K: usize> ConstArrayBuilder<K, BranchMeta>`)
// from the concrete struct's const arguments at the same positions, which are
// recorded under the struct's own parameter names (`struct
// ConstArrayBuilder<const N: usize, T>`).
func (l *lowerer) inferImplConstsFromStruct(selfAST syntax.Type, selfTy *Type, cset map[string]bool, out map[string]int64) {
	pt, ok := selfAST.(*syntax.PathType)
	for selfTy != nil && (selfTy.Kind == TyRef || selfTy.Kind == TyBox || selfTy.Kind == TyRc) {
		selfTy = selfTy.Elem
	}
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 || selfTy == nil || selfTy.Kind != TyStruct {
		return
	}
	sc, td := l.structConstSubs[selfTy.Name], l.structDefs[selfTy.Name]
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if len(sc) == 0 || td == nil || last.Args == nil {
		return
	}
	i := 0
	for _, a := range last.Args.Args {
		if a.Lifetime != "" {
			continue
		}
		if i >= len(td.Generics) {
			return
		}
		name := ""
		if apt, isPT := a.Type.(*syntax.PathType); isPT && apt.Path != nil && len(apt.Path.Segments) == 1 {
			name = apt.Path.Segments[0].Name
		} else if pe, isPE := unwrapParens(a.Const).(*syntax.PathExpr); isPE && pe.Path != nil && len(pe.Path.Segments) == 1 {
			name = pe.Path.Segments[0].Name
		}
		if v, has := sc[td.Generics[i]]; has && cset[name] {
			if _, set := out[name]; !set {
				out[name] = v
			}
		}
		i++
	}
}

// traitConstArgs evaluates the const generic parameters of trait tr as the
// impl of tr for selfTy instantiates them: the impl's trait arguments, then
// the parameters' defaults (which may name earlier parameters).
func (l *lowerer) traitConstArgs(tr *interp.TraitDef, selfTy *Type, have map[string]int64) map[string]int64 {
	hasConst := false
	for _, gp := range tr.Item.Generics.Params {
		if gp.Kind == syntax.ConstParam {
			hasConst = true
		}
	}
	if !hasConst {
		return nil
	}
	base := selfTy
	for base != nil && base.Kind == TyRef {
		base = base.Elem
	}
	var im *interp.Impl
	for _, cand := range tr.Impls {
		if _, ok := l.matchImplSelf(cand, base); ok {
			im = cand
			break
		}
	}
	if im == nil {
		return nil
	}
	var args []syntax.GenericArg
	if im.TraitPath != nil && len(im.TraitPath.Segments) > 0 {
		if ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args; ga != nil {
			for _, a := range ga.Args {
				if a.Lifetime == "" && a.AssocName == "" {
					args = append(args, a)
				}
			}
		}
	}
	out := map[string]int64{}
	saved := l.curConstArgs
	defer func() { l.curConstArgs = saved }()
	ai := 0
	for _, gp := range tr.Item.Generics.Params {
		if gp.Kind == syntax.LifetimeParam {
			continue
		}
		var arg *syntax.GenericArg
		if ai < len(args) {
			arg = &args[ai]
		}
		ai++
		if gp.Kind != syntax.ConstParam {
			continue
		}
		var v int64
		ok := false
		switch {
		case arg != nil && arg.Const != nil:
			l.curConstArgs = have
			v, ok = l.evalConstInt(arg.Const, im.Mod, selfTy, nil)
		case arg != nil && arg.Type != nil:
			if pt, isPT := arg.Type.(*syntax.PathType); isPT && pt.Path != nil {
				l.curConstArgs = have
				v, ok = l.evalConstInt(&syntax.PathExpr{Path: pt.Path}, im.Mod, selfTy, nil)
			}
		case gp.ConstDefault != nil:
			l.curConstArgs = out
			v, ok = l.evalConstInt(gp.ConstDefault, tr.Mod, selfTy, nil)
		}
		if ok {
			out[gp.Name] = v
		}
	}
	return out
}

func (l *lowerer) enqueueFnWithConsts(fn *interp.FnDef, selfTy *Type, tyArgs map[string]*Type, constArgs map[string]int64) (string, error) {
	saved := l.curConstArgs
	l.curConstArgs = constArgs
	defer func() { l.curConstArgs = saved }()
	return l.enqueueFn(fn, selfTy, tyArgs)
}

// matchTypePattern unifies a syntax.Type pattern (e.g. `Vec<T>`, `&T`, `[T; N]`, `Foo<T>`, `T`)
// against a concrete MIR type `concrete`, populating `sub[paramName] = concreteSub`.
func (l *lowerer) matchTypePattern(pat syntax.Type, mod *interp.Module, concrete *Type, paramSet map[string]bool, sub map[string]*Type) bool {
	if pat == nil || concrete == nil {
		return false
	}
	switch x := pat.(type) {
	case *syntax.ParenType:
		return l.matchTypePattern(x.Elem, mod, concrete, paramSet, sub)
	case *syntax.MacroType:
		// `impl<A> TupleCollect for ($(ignore_ident!($Y, A),)*)` (itertools).
		if exp := l.cp.ExpandTypeMacro(x.Mac, mod); exp != nil {
			return l.matchTypePattern(exp, mod, concrete, paramSet, sub)
		}
		return false
	case *syntax.TupleType:
		if len(x.Elems) == 0 {
			return concrete.Kind == TyUnit
		}
		if concrete.Kind != TyTuple || len(concrete.Elems) != len(x.Elems) {
			return false
		}
		for i, el := range x.Elems {
			if !l.matchTypePattern(el, mod, concrete.Elems[i], paramSet, sub) {
				return false
			}
		}
		return true
	case *syntax.RefType:
		if pt, ok := x.Elem.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "str" {
			return concrete.Kind == TyStr
		}
		if st, ok := x.Elem.(*syntax.SliceType); ok {
			if concrete.Kind != TySlice {
				return false
			}
			return l.matchTypePattern(st.Elem, mod, concrete.Elem, paramSet, sub)
		}
		if concrete.Kind == TyStr || concrete.Kind == TySlice {
			// `&T` against `&str` / `&[U]` (fat references, one MIR type each):
			// T is the unsized pointee, represented by the same type, as
			// generic-call inference binds it (`impl<T: ?Sized> Tr for &'static T`).
			if pt, ok := x.Elem.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && paramSet[pt.Path.Segments[0].Name] && (!x.Mut || concrete.Mut) {
				name := pt.Path.Segments[0].Name
				if prev, bound := sub[name]; bound && prev != nil {
					return TypeEq(prev, concrete)
				}
				sub[name] = concrete
				return true
			}
			return false
		}
		if concrete.Kind != TyRef {
			return false
		}
		if x.Mut && !concrete.Mut {
			return false
		}
		if x.Mut && !concrete.Mut {
			return false
		}
		return l.matchTypePattern(x.Elem, mod, concrete.Elem, paramSet, sub)
	case *syntax.PtrType:
		if st, ok := x.Elem.(*syntax.SliceType); ok && concrete.Kind == TySlice && concrete.FatPtr {
			return l.matchTypePattern(st.Elem, mod, concrete.Elem, paramSet, sub)
		}
		if concrete.Kind != TyPtr {
			return false
		}
		return l.matchTypePattern(x.Elem, mod, concrete.Elem, paramSet, sub)
	case *syntax.SliceType:
		if concrete.Kind != TySlice {
			return false
		}
		return l.matchTypePattern(x.Elem, mod, concrete.Elem, paramSet, sub)
	case *syntax.ArrayType:
		if concrete.Kind != TyArray {
			return false
		}
		if n, ok := l.cp.EvalConstInt(x.Len, mod); ok && n != concrete.Len {
			return false
		}
		return l.matchTypePattern(x.Elem, mod, concrete.Elem, paramSet, sub)
	case *syntax.DynTraitType:
		if concrete.Kind != TyDynTrait {
			return false
		}
		dt := l.ensureDynTrait(x, mod, nil, nil)
		return dt.Name == concrete.Name
	case *syntax.PathType:
		if x.Path == nil || len(x.Path.Segments) == 0 {
			return false
		}
		last := x.Path.Segments[len(x.Path.Segments)-1]
		if len(x.Path.Segments) == 1 && paramSet[last.Name] {
			if existing, ok := sub[last.Name]; ok {
				return TypeEq(existing, concrete)
			}
			sub[last.Name] = concrete
			return true
		}
		// Generic std containers
		var argASTs []syntax.Type
		if last.Args != nil {
			for _, a := range last.Args.Args {
				if a.Type != nil {
					argASTs = append(argASTs, a.Type)
				}
			}
		}
		// A user struct or enum can share a std container's name (syn's
		// `token::Box`); it matches through the user-type path below.
		stdName := last.Name
		if concrete.Kind == TyStruct || concrete.Kind == TyEnum {
			stdName = ""
		}
		switch stdName {
		case "Vec", "VecDeque", "LinkedList", "BinaryHeap":
			return concrete.Kind == TyVec && concrete.Deque == (last.Name == "VecDeque" || last.Name == "LinkedList") && concrete.Heap == (last.Name == "BinaryHeap") && len(argASTs) == 1 && l.matchTypePattern(argASTs[0], mod, concrete.Elem, paramSet, sub)
		case "Box":
			return concrete.Kind == TyBox && len(argASTs) == 1 && l.matchTypePattern(argASTs[0], mod, concrete.Elem, paramSet, sub)
		case "Option":
			return concrete.Kind == TyOption && len(argASTs) == 1 && l.matchTypePattern(argASTs[0], mod, concrete.Elem, paramSet, sub)
		case "Result":
			if concrete.Kind != TyResult || len(argASTs) == 0 {
				return false
			}
			if !l.matchTypePattern(argASTs[0], mod, concrete.Ok, paramSet, sub) {
				return false
			}
			if len(argASTs) >= 2 && !l.matchTypePattern(argASTs[1], mod, concrete.Err, paramSet, sub) {
				return false
			}
			return true
		case "Rc", "Arc":
			return concrete.Kind == TyRc && len(argASTs) == 1 && l.matchTypePattern(argASTs[0], mod, concrete.Elem, paramSet, sub)
		case "Weak":
			return concrete.Kind == TyWeak && len(argASTs) == 1 && l.matchTypePattern(argASTs[0], mod, concrete.Elem, paramSet, sub)
		case "RefCell":
			return concrete.Kind == TyRefCell && len(argASTs) == 1 && l.matchTypePattern(argASTs[0], mod, concrete.Elem, paramSet, sub)
		case "Cell":
			return concrete.Kind == TyCell && len(argASTs) == 1 && l.matchTypePattern(argASTs[0], mod, concrete.Elem, paramSet, sub)
		case "UnsafeCell":
			return concrete.Kind == TyUnsafeCell && len(argASTs) == 1 && l.matchTypePattern(argASTs[0], mod, concrete.Elem, paramSet, sub)
		case "HashSet", "BTreeSet":
			return concrete.Kind == TyHashSet && len(argASTs) == 1 && l.matchTypePattern(argASTs[0], mod, concrete.Elem, paramSet, sub)
		case "HashMap", "BTreeMap":
			return concrete.Kind == TyHashMap && len(argASTs) == 2 &&
				l.matchTypePattern(argASTs[0], mod, concrete.Key, paramSet, sub) &&
				l.matchTypePattern(argASTs[1], mod, concrete.Val, paramSet, sub)
		case "AtomicPtr":
			return concrete.Kind == TyAtomic && concrete.Elem != nil && concrete.Elem.Kind == TyPtr && len(argASTs) == 1 && l.matchTypePattern(argASTs[0], mod, concrete.Elem.Elem, paramSet, sub)
		case "NonNull":
			if len(argASTs) != 1 {
				return false
			}
			if concrete.Kind == TyPtr {
				return l.matchTypePattern(argASTs[0], mod, concrete.Elem, paramSet, sub)
			}
			if concrete.Kind == TySlice && concrete.FatPtr {
				return l.matchTypePattern(argASTs[0], mod, concrete, paramSet, sub)
			}
			return false
		}
		// User struct/enum with generics
		if ent := l.cp.ResolveType(x.Path, mod); ent != nil {
			if td, ok := ent.(*interp.TypeDef); ok {
				var ctd *interp.TypeDef
				var csub map[string]*Type
				if concrete.Kind == TyStruct {
					ctd = l.structDefs[concrete.Name]
					csub = l.structSubs[concrete.Name]
				} else if concrete.Kind == TyEnum {
					ctd = l.enumDefs[concrete.Name]
					csub = l.enumSubs[concrete.Name]
				}
				if ctd != nil && ctd == td {
					for i, gp := range td.Generics {
						if i < len(argASTs) && csub != nil {
							if ct, ok2 := csub[gp]; ok2 {
								if !l.matchTypePattern(argASTs[i], mod, ct, paramSet, sub) {
									return false
								}
							}
						}
					}
					return true
				}
				isADT := td.Kind == interp.TDStruct || td.Kind == interp.TDEnum || td.Kind == interp.TDUnion
				if ctd != nil && isADT {
					// A different user type never matches; resolving the
					// pattern would only instantiate types as a side effect
					// (possibly mid associated-type resolution).
					return false
				}
				if isADT && len(td.Generics) > 0 && mentionsUnboundParam(pat, paramSet, sub) {
					return false
				}
			}
		}
		// Concrete non-generic type comparison
		resolved := l.resolveType(pat, mod, nil, sub)
		return TypeEq(resolved, concrete)
	}
	return false
}

func (l *lowerer) iterItemType(it *Type) *Type {
	if it == nil {
		return UnitTy
	}
	switch it.Kind {
	case TySlice:
		return &Type{Kind: TyRef, Elem: it.Elem, Mut: it.Mut}
	case TyVec, TyArray, TyHashSet, TyRange:
		return it.Elem
	case TyStruct, TyEnum:
		if assoc := l.resolveAssocType(it, "Iterator", "Item"); assoc != nil && assoc.Kind != TyUnit {
			return assoc
		}
	}
	return UnitTy
}

func (l *lowerer) resolveStdIterType(name string, gargs []*Type) *Type {
	switch name {
	case "Once", "Empty":
		elem := UnitTy
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyVec, Elem: elem}
	case "Fuse":
		// `fuse()` keeps a materialized slice / Vec iterator or a std range as is.
		if len(gargs) > 0 && gargs[0] != nil {
			if g := gargs[0]; g.Kind == TySlice || g.Kind == TyVec || g.Kind == TyStruct && strings.HasPrefix(g.Name, "gr_ty_std__Range") {
				return g
			}
			return &Type{Kind: TyVec, Elem: l.iterItemType(gargs[0])}
		}
	case "Filter", "Take", "Skip", "Rev", "Peekable", "Chain":
		if len(gargs) > 0 && gargs[0] != nil {
			return &Type{Kind: TyVec, Elem: l.iterItemType(gargs[0])}
		}
	case "Cloned", "Copied":
		if len(gargs) > 0 && gargs[0] != nil {
			elem := l.iterItemType(gargs[0])
			if elem != nil && elem.Kind == TyRef && elem.Elem != nil {
				elem = elem.Elem
			}
			return &Type{Kind: TyVec, Elem: elem}
		}
	case "Enumerate":
		if len(gargs) > 0 && gargs[0] != nil {
			return &Type{Kind: TyVec, Elem: &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, l.iterItemType(gargs[0])}}}
		}
	case "Zip":
		if len(gargs) >= 2 && gargs[0] != nil && gargs[1] != nil {
			return &Type{Kind: TyVec, Elem: &Type{Kind: TyTuple, Elems: []*Type{l.iterItemType(gargs[0]), l.iterItemType(gargs[1])}}}
		}
	case "Flatten":
		// `Flatten<slice::Iter<'_, Vec<AnyValue>>>` (clap's vals_flatten): the
		// items of each item, as a reference when the item is one.
		if len(gargs) > 0 && gargs[0] != nil {
			inner := l.iterItemType(gargs[0])
			if inner == nil || inner.Kind == TyUnit {
				return nil
			}
			if inner.Kind == TyRef && inner.Elem != nil {
				switch c := inner.Elem; c.Kind {
				case TyVec, TyArray, TySlice, TyOption:
					return &Type{Kind: TyVec, Elem: &Type{Kind: TyRef, Elem: c.Elem, Mut: inner.Mut}}
				}
				return nil
			}
			switch inner.Kind {
			case TyVec, TyArray, TyOption, TyHashSet:
				return &Type{Kind: TyVec, Elem: inner.Elem}
			}
			if el := l.iterItemType(inner); el != nil && el.Kind != TyUnit {
				return &Type{Kind: TyVec, Elem: el}
			}
		}
	case "Map":
		if len(gargs) >= 2 && gargs[1] != nil && gargs[1].Kind == TyFnPtr && gargs[1].Ret != nil {
			return &Type{Kind: TyVec, Elem: gargs[1].Ret}
		}
	}
	return nil
}

func (l *lowerer) matchImplSelf(im *interp.Impl, target *Type) (map[string]*Type, bool) {
	if im == nil || im.SelfAST == nil || target == nil {
		return nil, false
	}
	paramSet := map[string]bool{}
	for _, p := range im.Params {
		paramSet[p] = true
	}
	sub := map[string]*Type{}
	if !l.matchTypePattern(im.SelfAST, im.Mod, target, paramSet, sub) {
		return nil, false
	}
	// Infer additional impl type params from bounds on already-bound params:
	// Fn/FnMut/FnOnce outputs (`impl<F: Copy + FnOnce(TokenMarker) -> T, T: Token>
	// Peek for F`) and associated type bindings (`impl<K, V, I: Iterator<Item =
	// (K, V)>> Iterator for KeysIterWrap<I>`: K and V from I's Item).
	if im.Item != nil {
		bindFnBoundRet := func(ct *Type, bounds []syntax.Bound) {
			if ct == nil {
				return
			}
			var retTy *Type
			var paramTys []*Type
			if ct.Kind == TyFnPtr && ct.Ret != nil {
				retTy = ct.Ret
				paramTys = ct.Elems
			} else if ct.Kind == TyStruct {
				if ci := l.closureTypes[ct.Name]; ci != nil && ci.Ret != nil {
					retTy = ci.Ret
					paramTys = ci.Params
				}
			}
			for _, b := range bounds {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				last := b.Trait.Segments[len(b.Trait.Segments)-1]
				if last.Args == nil {
					continue
				}
				if (last.Name == "Fn" || last.Name == "FnMut" || last.Name == "FnOnce") && last.Args.Paren {
					if retTy != nil && last.Args.Output != nil {
						l.matchTypePattern(last.Args.Output, im.Mod, retTy, paramSet, sub)
					}
					// `impl<I, O, E, F: FnMut(&mut I) -> Result<O, E>> Parser<I, O, E>
					// for F` (winnow): I from the closure's parameter types.
					if len(last.Args.Inputs) == len(paramTys) {
						for i, in := range last.Args.Inputs {
							if paramTys[i] != nil && mentionsUnboundParam(in, paramSet, sub) {
								l.matchTypePattern(in, im.Mod, paramTys[i], paramSet, sub)
							}
						}
					}
					continue
				}
				for _, a := range last.Args.Args {
					if a.AssocName == "" || a.Type == nil || !mentionsUnboundParam(a.Type, paramSet, sub) {
						continue
					}
					if at := l.resolveAssocType(ct, last.Name, a.AssocName); at != nil && at.Kind != TyUnit {
						l.matchTypePattern(a.Type, im.Mod, at, paramSet, sub)
					}
				}
			}
		}
		for _, gp := range im.Item.Generics.Params {
			if gp.Kind == syntax.TypeParam && len(gp.Bounds) > 0 && sub[gp.Name] != nil {
				bindFnBoundRet(sub[gp.Name], gp.Bounds)
			}
		}
		for _, wp := range im.Item.Generics.Where {
			if pt, ok := wp.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && len(wp.Bounds) > 0 {
				if ct := sub[pt.Path.Segments[0].Name]; ct != nil {
					bindFnBoundRet(ct, wp.Bounds)
				}
			}
		}
	}
	l.bindTraitDefaultArgs(im, target, sub)
	if len(im.Params) > 0 && !l.implBoundsMatch(im, sub) {
		return nil, false
	}
	return sub, true
}

// bindTraitDefaultArgs binds impl params that appear only as trait arguments
// (`impl<'de, E: Error> IntoDeserializer<'de, E> for u32`) to the trait's
// declared default when nothing else fixed them (serde's `E = value::Error`;
// rustc infers E from later uses MIR cannot see through projections).
func (l *lowerer) bindTraitDefaultArgs(im *interp.Impl, target *Type, sub map[string]*Type) {
	if im.Trait == nil || im.Trait.Item == nil || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
		return
	}
	ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
	if ga == nil {
		return
	}
	// Only a default naming a concrete type (not `Self` or another trait
	// parameter, like `Rhs = Self`) is safe to apply before the call's
	// argument types are seen.
	tnames := map[string]bool{"Self": true}
	var tparams []syntax.GenericParam
	for _, gp := range im.Trait.Item.Generics.Params {
		tnames[gp.Name] = true
		if gp.Kind == syntax.TypeParam {
			tparams = append(tparams, gp)
		}
	}
	i := 0
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" || a.Const != nil {
			continue
		}
		if i >= len(tparams) {
			break
		}
		gp := tparams[i]
		i++
		ap, ok := a.Type.(*syntax.PathType)
		if !ok || ap.Path == nil || len(ap.Path.Segments) != 1 || ap.Path.Segments[0].Args != nil || gp.Default == nil || mentionsUnboundParam(gp.Default, tnames, nil) {
			continue
		}
		name := ap.Path.Segments[0].Name
		bound := false
		for _, p := range im.Params {
			if p == name {
				bound = true
			}
		}
		if !bound || sub[name] != nil {
			continue
		}
		// A bound on a fixed parameter decides it first (winnow's
		// `impl<I, C, E: AddContext<I, C>> AddContext<I, C> for ErrMode<E>`
		// with E = ContextError<StrContext>: C is StrContext, not the
		// trait's default `&'static str`).
		if im.Item != nil {
			(&fnBuilder{l: l, mod: im.Mod}).inferFromBounds(im.Mod, im.Item.Generics, map[string]bool{name: true}, sub, 1)
			if sub[name] != nil {
				continue
			}
		}
		if t := l.resolveType(gp.Default, im.Trait.Mod, target, nil); t != nil && t.Kind != TyUnit {
			sub[name] = t
		}
	}
}

func (l *lowerer) implBoundsMatch(im *interp.Impl, sub map[string]*Type) bool {
	if im == nil || im.Item == nil {
		return true
	}
	checkBounds := func(ct *Type, bounds []syntax.Bound) bool {
		if ct == nil {
			return true
		}
		for _, b := range bounds {
			if b.Maybe || b.Lifetime != "" || b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Name == "Fn" || last.Name == "FnMut" || last.Name == "FnOnce" {
				isFn := ct.Kind == TyFnPtr || l.isDynFnType(ct)
				if !isFn && ct.Kind == TyStruct {
					isFn = l.closureTypes[ct.Name] != nil
				}
				if !isFn && ct.Kind == TyBox && ct.Elem != nil {
					// `Box<F>` with F a closure, fn pointer or `dyn Fn*` is
					// itself Fn* (tokio's BlockingTask<Box<closure>>).
					isFn = l.isDynFnType(ct.Elem) || ct.Elem.Kind == TyFnPtr || ct.Elem.Kind == TyStruct && l.closureTypes[ct.Elem.Name] != nil
				}
				if !isFn {
					return false
				}
				continue
			}
			ent := l.cp.ResolveType(b.Trait, im.Mod)
			btr, ok := ent.(*interp.TraitDef)
			if !ok || btr == nil {
				continue
			}
			isStd := btr.Mod != nil && btr.Mod.Crate != nil && btr.Mod.Crate.Name == "std"
			// Iterator and Future are judged: `impl<F: Future> IntoFuture for F`
			// must not answer `i64::Output`.
			if isStd && btr.Name != "Iterator" && btr.Name != "Future" {
				// A user type implements FromStr only through its own impl:
				// clap's value_parser! falls past `_impls_FromStr` for one
				// without.
				if btr.Name == "FromStr" && (ct.Kind == TyStruct || ct.Kind == TyEnum) && !l.typeImplementsTrait(ct, btr) {
					return false
				}
				continue
			}
			if !l.typeImplementsTrait(ct, btr) {
				return false
			}
		}
		return true
	}
	for _, gp := range im.Item.Generics.Params {
		if gp.Kind != syntax.TypeParam || len(gp.Bounds) == 0 {
			continue
		}
		if ct := sub[gp.Name]; ct != nil {
			if !checkBounds(ct, gp.Bounds) {
				return false
			}
		}
	}
	for _, wp := range im.Item.Generics.Where {
		if wp.Type == nil || len(wp.Bounds) == 0 {
			continue
		}
		if pt, ok := wp.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
			if ct := sub[pt.Path.Segments[0].Name]; ct != nil {
				if !checkBounds(ct, wp.Bounds) {
					return false
				}
			}
		}
	}
	return true
}

// isDynFnType reports whether t is a `dyn Fn* (..)` trait object (also how
// MIR models a returned `impl FnMut(..)`).
func (l *lowerer) isDynFnType(t *Type) bool {
	if t == nil || t.Kind != TyDynTrait {
		return false
	}
	def := l.dynMap[t.Name]
	return def != nil && (def.Trait == "Fn" || def.Trait == "FnMut" || def.Trait == "FnOnce")
}

func (l *lowerer) typeImplementsTrait(ty *Type, tr *interp.TraitDef) bool {
	if ty == nil || tr == nil {
		return false
	}
	key := ty.Mangle() + "|" + tr.Name
	if tr.Mod != nil {
		key += "|" + tr.Mod.Path
	}
	if l.checkingTrait[key] {
		return false
	}
	l.checkingTrait[key] = true
	defer delete(l.checkingTrait, key)

	// `dyn Parser<..>` (also an `-> impl Parser<..>` value) implements the
	// trait it names and that trait's supertraits (`dyn AcAutomaton` is an
	// `Automaton`).
	if ty.Kind == TyDynTrait {
		if def := l.dynMap[ty.Name]; def != nil {
			if def.Trait == tr.Name {
				return true
			}
			for _, dt := range l.allTraits {
				if dt.Name == def.Trait && traitInheritsMIR(dt, tr) {
					return true
				}
			}
		}
	}
	if tr.Name == "Iterator" {
		// `impl<I: Iterator> Iterator for &mut I`.
		if ty.Kind == TyRef && ty.Mut && ty.Elem != nil && l.typeImplementsTrait(ty.Elem, tr) {
			return true
		}
		// Std iterator adapters (Chars, Map, Filter, ...) are materialized as Vec in MIR.
		if ty.Kind == TySlice || ty.Kind == TyRange || ty.Kind == TyVec {
			return true
		}
		if ty.Kind == TyStruct && (strings.HasPrefix(ty.Name, "gr_ty_std__Range") || l.rangeMapFns[ty.Name] != nil) {
			return true
		}
		if ty.Kind == TyDynTrait {
			if def := l.dynMap[ty.Name]; def != nil {
				for _, m := range def.Methods {
					if m.Name == "next" {
						return true
					}
				}
			}
		}
	}
	// Check concrete impls attached to the TypeDef (if struct/enum).
	var td *interp.TypeDef
	if ty.Kind == TyStruct {
		td = l.structDefs[ty.Name]
	} else if ty.Kind == TyEnum {
		td = l.enumDefs[ty.Name]
	}
	if td != nil {
		for _, im := range td.Impls {
			if im.Trait != tr {
				continue
			}
			if sub, ok := l.matchImplSelf(im, ty); ok && l.implBoundsMatch(im, sub) {
				return true
			}
		}
	}
	// Check impls registered on the trait (non-blanket first, then blanket).
	for pass := 0; pass < 2; pass++ {
		for _, im := range tr.Impls {
			if (pass == 0) == isBlanketImpl(im) {
				continue
			}
			if sub, ok := l.matchImplSelf(im, ty); ok && l.implBoundsMatch(im, sub) {
				return true
			}
		}
	}
	return false
}

// blanketImplDefines reports whether some blanket impl (`impl<F: ..> Tr for
// F`) defines method name itself.
func (l *lowerer) blanketImplDefines(name string) bool {
	for _, tr := range l.allTraits {
		for _, im := range tr.Impls {
			if _, ok := im.Fns[name]; ok && isBlanketImpl(im) {
				return true
			}
		}
	}
	return false
}

func isBlanketImpl(im *interp.Impl) bool {
	if im == nil || im.SelfAST == nil {
		return false
	}
	cur := im.SelfAST
	for {
		if p, ok := cur.(*syntax.ParenType); ok {
			cur = p.Elem
			continue
		}
		if r, ok := cur.(*syntax.RefType); ok {
			cur = r.Elem
			continue
		}
		break
	}
	pt, ok := cur.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 {
		return false
	}
	name := pt.Path.Segments[0].Name
	for _, p := range im.Params {
		if p == name {
			return true
		}
	}
	return false
}

// resolveAssocTypeArgs resolves `<base as traitName<targs>>::assocName`:
// among the trait's impls for base, the one whose trait arguments match
// targs (a type may implement a generic trait several times, typenum's
// `Add<B0>` / `Add<U>`). Falls back to resolveAssocType when none matches.
func (l *lowerer) resolveAssocTypeArgs(base *Type, traitName, assocName string, targs []*Type) *Type {
	if base == nil {
		return UnitTy
	}
	// `<I as SliceIndex<[T]>>::Output`: an integer index yields T, a range
	// (or any other index) the slice itself.
	if traitName == "SliceIndex" && assocName == "Output" && len(targs) == 1 && targs[0] != nil && (targs[0].Kind == TySlice || targs[0].Kind == TyStr) {
		if base.IsInt() && targs[0].Kind == TySlice {
			return targs[0].Elem
		}
		return targs[0]
	}
	try := func(im *interp.Impl) (*Type, bool) {
		if im.Trait == nil || im.Trait.Name != traitName || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
			return nil, false
		}
		sub, ok := l.matchImplSelf(im, base)
		if !ok {
			return nil, false
		}
		ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
		if ga == nil {
			return nil, false
		}
		paramSet := map[string]bool{}
		for _, p := range im.Params {
			paramSet[p] = true
		}
		i := 0
		for _, a := range ga.Args {
			if a.Type == nil || a.AssocName != "" {
				continue
			}
			if i >= len(targs) || !l.matchTypePattern(a.Type, im.Mod, targs[i], paramSet, sub) {
				return nil, false
			}
			i++
		}
		if astTy, ok := im.Types[assocName]; ok {
			return l.resolveImplAssoc(im, astTy, base, sub), true
		}
		return nil, false
	}
	var td *interp.TypeDef
	if base.Kind == TyStruct {
		td = l.structDefs[base.Name]
	} else if base.Kind == TyEnum {
		td = l.enumDefs[base.Name]
	}
	if td != nil {
		for _, im := range td.Impls {
			if t, ok := try(im); ok {
				return t
			}
		}
	}
	for _, tr := range l.allTraits {
		if tr.Name != traitName {
			continue
		}
		for _, im := range tr.Impls {
			if t, ok := try(im); ok {
				return t
			}
		}
	}
	return l.resolveAssocType(base, traitName, assocName)
}

// resolveImplAssoc resolves an impl's associated type definition with the
// impl's bounds in scope (see projTraitArgs).
func (l *lowerer) resolveImplAssoc(im *interp.Impl, astTy syntax.Type, self *Type, sub map[string]*Type) *Type {
	saved := l.boundGens
	l.boundGens = nil
	if im.Item != nil {
		l.boundGens = []boundScope{{gens: &im.Item.Generics, mod: im.Mod}}
	}
	defer func() { l.boundGens = saved }()
	// A generic associated type (`type Rotator<const N: u32> = Rotator<N>;`)
	// named with arguments (`<S as Tr>::Rotator::<{3}>`): bind its own
	// parameters to them.
	if ga := l.gatArgs; ga != nil && im.Item != nil {
		l.gatArgs = nil
		for _, it := range im.Item.Items {
			ta, ok := it.(*syntax.TypeAliasItem)
			if !ok || ta.Type != astTy || len(ta.Generics.Params) == 0 {
				continue
			}
			nsub := copyTyMap(sub)
			if nsub == nil {
				nsub = map[string]*Type{}
			}
			consts := map[string]int64{}
			for k, v := range l.curConstArgs {
				consts[k] = v
			}
			i := 0
			for _, gp := range ta.Generics.Params {
				if gp.Kind == syntax.LifetimeParam {
					continue
				}
				if i >= len(ga) {
					break
				}
				a := ga[i]
				i++
				if gp.Kind == syntax.ConstParam {
					if a.isConst {
						consts[gp.Name] = a.c
					}
				} else if a.ty != nil {
					nsub[gp.Name] = a.ty
				}
			}
			savedConsts := l.curConstArgs
			l.curConstArgs = consts
			defer func() { l.curConstArgs = savedConsts }()
			return l.resolveType(astTy, im.Mod, self, nsub)
		}
	}
	return l.resolveType(astTy, im.Mod, self, sub)
}

// gatArg is a resolved argument of a generic associated type projection.
type gatArg struct {
	ty      *Type
	c       int64
	isConst bool
}

// resolveGATArgs resolves the written arguments of a projection segment
// (`Rotator::<{0 + 1 + 1}>`), types and const values by position.
func (l *lowerer) resolveGATArgs(ga *syntax.GenericArgs, mod *interp.Module, selfTy *Type, tyArgs map[string]*Type) []gatArg {
	if ga == nil || ga.Paren {
		return nil
	}
	var out []gatArg
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		switch {
		case a.Const != nil:
			if n, ok := l.evalConstInt(a.Const, mod, selfTy, tyArgs); ok {
				out = append(out, gatArg{c: n, isConst: true})
			} else {
				out = append(out, gatArg{})
			}
		case a.Type != nil:
			// A bare path may name a const (`Rotator::<N>`).
			if pt, ok := a.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
				if c, ok := l.curConstArgs[pt.Path.Segments[0].Name]; ok {
					out = append(out, gatArg{c: c, isConst: true})
					continue
				}
			}
			out = append(out, gatArg{ty: l.resolveType(a.Type, mod, selfTy, tyArgs)})
		}
	}
	return out
}

// boundScope is a generics list whose bounds are in scope while a type is
// resolved (a struct's fields, an impl's associated types, a fn body).
type boundScope struct {
	gens *syntax.Generics
	mod  *interp.Module
}

// pushFnBounds puts fn's impl and own generics in scope for projections
// (see projTraitArgs), replacing the caller's; the returned func restores
// them.
func (l *lowerer) pushFnBounds(fn *interp.FnDef) func() {
	saved := l.boundGens
	l.boundGens = nil
	if fn != nil && fn.Impl != nil && fn.Impl.Item != nil {
		l.boundGens = append(l.boundGens, boundScope{gens: &fn.Impl.Item.Generics, mod: fn.Mod})
	}
	if fn != nil && fn.Item != nil {
		l.boundGens = append(l.boundGens, boundScope{gens: &fn.Item.Sig.Generics, mod: fn.Mod})
	}
	return func() { l.boundGens = saved }
}

// projTraitArgs finds, for the projection `param::assoc`, the bound
// `param: Trait<A..>` in the innermost scope declaring param whose trait
// declares assoc and takes type arguments, and returns the trait's name with
// the arguments resolved.
func (l *lowerer) projTraitArgs(param, assoc string, selfTy *Type, tyArgs map[string]*Type) (string, []*Type, bool) {
	for i := len(l.boundGens) - 1; i >= 0; i-- {
		sc := l.boundGens[i]
		var bounds []syntax.Bound
		declared := false
		for _, gp := range sc.gens.Params {
			if gp.Kind == syntax.TypeParam && gp.Name == param {
				declared = true
				bounds = append(bounds, gp.Bounds...)
			}
		}
		if !declared {
			continue
		}
		for _, wp := range sc.gens.Where {
			if pt, ok := wp.Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == param {
				bounds = append(bounds, wp.Bounds...)
			}
		}
		for _, b := range bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			seg := b.Trait.Segments[len(b.Trait.Segments)-1]
			if seg.Args == nil || seg.Args.Paren {
				continue
			}
			tr, ok := l.cp.ResolveType(b.Trait, sc.mod).(*interp.TraitDef)
			var targs []*Type
			for _, a := range seg.Args.Args {
				if a.Type != nil && a.AssocName == "" {
					targs = append(targs, l.resolveType(a.Type, sc.mod, selfTy, tyArgs))
				}
			}
			if len(targs) == 0 {
				continue
			}
			if ok {
				// `C: UnindexedConsumer<Item>` naming Consumer<Item>'s Result
				// (rayon): the supertrait declaring assoc, its arguments mapped.
				if st, sargs := l.superWithAssoc(tr, targs, assoc, selfTy, 0); st != nil {
					return st.Name, sargs, true
				}
				continue
			}
			if seg.Name == "SliceIndex" && assoc == "Output" {
				// std's `I: SliceIndex<[T]>` (not modelled as a trait):
				// resolveAssocTypeArgs knows its Output.
				return "SliceIndex", targs, true
			}
		}
		return "", nil, false
	}
	return "", nil, false
}

// superWithAssoc returns tr (or a supertrait of it) declaring assoc, with
// the trait arguments targs given to tr mapped to that trait's arguments.
func (l *lowerer) superWithAssoc(tr *interp.TraitDef, targs []*Type, assoc string, selfTy *Type, depth int) (*interp.TraitDef, []*Type) {
	if tr == nil || depth > 8 {
		return nil, nil
	}
	if _, has := tr.Types[assoc]; has {
		return tr, targs
	}
	ti := tr.Item
	if ti == nil {
		return nil, nil
	}
	sub := map[string]*Type{}
	i := 0
	for _, gp := range ti.Generics.Params {
		if gp.Kind != syntax.TypeParam {
			continue
		}
		if i < len(targs) {
			sub[gp.Name] = targs[i]
		}
		i++
	}
	for _, sb := range ti.Supertraits {
		if sb.Trait == nil || len(sb.Trait.Segments) == 0 {
			continue
		}
		sseg := sb.Trait.Segments[len(sb.Trait.Segments)-1]
		super, ok := l.cp.ResolveType(sb.Trait, tr.Mod).(*interp.TraitDef)
		if !ok || super == nil {
			continue
		}
		var sargs []*Type
		if sseg.Args != nil && !sseg.Args.Paren {
			for _, a := range sseg.Args.Args {
				if a.Type != nil && a.AssocName == "" {
					sargs = append(sargs, l.resolveType(a.Type, tr.Mod, selfTy, sub))
				}
			}
		}
		if st, out := l.superWithAssoc(super, sargs, assoc, selfTy, depth+1); st != nil {
			return st, out
		}
	}
	return nil, nil
}

// resolveAssocType resolves `<base as traitName>::assocName` (or `base::assocName` when traitName == "").
func (l *lowerer) resolveAssocType(base *Type, traitName, assocName string) *Type {
	if base == nil {
		return UnitTy
	}
	if (traitName == "ToOwned" || traitName == "") && assocName == "Owned" {
		if base.Kind == TyStr {
			return StringTy
		}
		if base.Kind == TySlice && base.Elem != nil {
			return &Type{Kind: TyVec, Elem: base.Elem}
		}
	}
	// `dyn Future<Output = T>` (behind any pointers: `Box<dyn Future<..>>` is
	// a Future too): the written binding.
	for d := base; d != nil; d = d.Elem {
		if d.Kind == TyDynTrait {
			if def := l.dynMap[d.Name]; def != nil && def.Assoc[assocName] != nil {
				return def.Assoc[assocName]
			}
			break
		}
		if d.Kind != TyRef && d.Kind != TyBox && d.Kind != TyRc {
			break
		}
	}
	rkey := base.Mangle() + "|" + traitName + "|" + assocName
	if l.resolvingAssoc[rkey] {
		return UnitTy
	}
	l.resolvingAssoc[rkey] = true
	defer delete(l.resolvingAssoc, rkey)
	// Try exact base first, then dereferenced base if not found.
	candidates := []*Type{base}
	cur := base
	for cur != nil && (cur.Kind == TyRef || cur.Kind == TyBox || cur.Kind == TyRc) {
		cur = cur.Elem
		if cur != nil {
			candidates = append(candidates, cur)
		}
	}
	for _, cand := range candidates {
		// 1. Check TypeDef.Impls for struct/enum.
		var td *interp.TypeDef
		if cand.Kind == TyStruct {
			td = l.structDefs[cand.Name]
		} else if cand.Kind == TyEnum {
			td = l.enumDefs[cand.Name]
		}
		if td != nil {
			for _, im := range td.Impls {
				if im.Trait == nil {
					continue
				}
				if traitName != "" && im.Trait.Name != traitName {
					continue
				}
				sub, ok := l.matchImplSelf(im, cand)
				if !ok {
					continue
				}
				if astTy, ok2 := im.Types[assocName]; ok2 {
					return l.resolveImplAssoc(im, astTy, cand, sub)
				}
				if def, ok2 := im.Trait.Types[assocName]; ok2 && def != nil && def.Type != nil {
					return l.resolveType(def.Type, im.Trait.Mod, cand, sub)
				}
			}
		}
		// 2. Check all trait impls (non-blanket first, then blanket).
		for pass := 0; pass < 2; pass++ {
			for _, tr := range l.allTraits {
				if traitName != "" && tr.Name != traitName {
					continue
				}
				for _, im := range tr.Impls {
					if (pass == 0) == isBlanketImpl(im) {
						continue
					}
					sub, ok := l.matchImplSelf(im, cand)
					if !ok {
						continue
					}
					if astTy, ok2 := im.Types[assocName]; ok2 {
						return l.resolveImplAssoc(im, astTy, cand, sub)
					}
					if def, ok2 := tr.Types[assocName]; ok2 && def != nil && def.Type != nil {
						return l.resolveType(def.Type, tr.Mod, cand, sub)
					}
				}
			}
		}
	}
	// 3. Builtin std associated types.
	switch assocName {
	case "Item":
		if base.Kind == TyStruct {
			if info := l.rangeMapFns[base.Name]; info != nil {
				return info.retTy
			}
			// `Range<Idx>` / `RangeInclusive<Idx>` / `RangeFrom<Idx>` yield Idx.
			if strings.HasPrefix(base.Name, "gr_ty_std__Range") {
				if st := l.structMap[base.Name]; st != nil && len(st.Fields) > 0 && st.Fields[0].Type != nil && (st.Fields[0].Type.IsInt() || st.Fields[0].Type.Kind == TyChar) {
					return st.Fields[0].Type
				}
			}
		}
		switch base.Kind {
		case TySlice:
			// `&[T]` / `slice::Iter` yield `&T` (`&mut T` for `&mut [T]`).
			return &Type{Kind: TyRef, Elem: base.Elem, Mut: base.Mut}
		case TyRef:
			if el := base.Elem; el != nil && (el.Kind == TyVec || el.Kind == TyArray || el.Kind == TySlice) {
				return &Type{Kind: TyRef, Elem: el.Elem, Mut: base.Mut}
			}
		case TyVec, TyArray, TyHashSet, TyRange:
			return base.Elem
		case TyStr, TyString:
			return CharTy
		}
	case "Err":
		// `<T as FromStr>::Err` on a primitive.
		if traitName == "" || traitName == "FromStr" {
			if t := l.parseErrType(base); t != nil {
				return t
			}
		}
	case "Target":
		switch base.Kind {
		case TyRef, TyBox, TyRc:
			return base.Elem
		case TyString:
			return StrTy
		case TyVec:
			return &Type{Kind: TySlice, Elem: base.Elem}
		}
	case "IntoIter":
		// MIR iterates collections as materialized Vecs / slices.
		switch base.Kind {
		case TyVec, TySlice, TyRange:
			return base
		case TyStruct, TyEnum:
			// `impl<I: Iterator> IntoIterator for I`: an iterator (a std
			// range, a user Iterator impl) is its own IntoIter.
			if strings.HasPrefix(base.Name, "gr_ty_std__Range") || l.rangeMapFns[base.Name] != nil {
				return base
			}
			if fn, _, _ := l.lookupTraitMethod(base, "Iterator", "next"); fn != nil {
				return base
			}
		case TyArray, TyHashSet:
			return &Type{Kind: TyVec, Elem: base.Elem}
		case TyRef:
			if el := base.Elem; el != nil && base.Mut && el.Kind == TySlice && !el.Mut {
				// `&mut slice::Iter`: `impl IntoIterator for &mut I`.
				return base
			}
			if el := base.Elem; el != nil && (el.Kind == TyVec || el.Kind == TyArray || el.Kind == TySlice) {
				return &Type{Kind: TySlice, Elem: el.Elem, Mut: base.Mut}
			}
		}
	case "Output":
		if base.Kind == TyFnPtr && base.Ret != nil {
			return base.Ret
		}
		// `type Item = F::Output` with F a closure or `dyn Fn` (rayon's Map).
		fnBase := base
		for fnBase.Kind == TyRef && fnBase.Elem != nil {
			fnBase = fnBase.Elem
		}
		if fnBase.Kind == TyStruct {
			if ci := l.closureTypes[fnBase.Name]; ci != nil && ci.Ret != nil {
				return ci.Ret
			}
		}
		if fnBase.Kind == TyDynTrait {
			if def := l.dynMap[fnBase.Name]; def != nil && (def.Trait == "Fn" || def.Trait == "FnMut" || def.Trait == "FnOnce") && len(def.Methods) == 1 && def.Methods[0].Ret != nil {
				return def.Methods[0].Ret
			}
		}
		// `<T as Add>::Output` / `<i32 as Add<T>>::Output` on a primitive:
		// the built-in operator impls return the operand type.
		switch traitName {
		case "", "Add", "Sub", "Mul", "Div", "Rem", "BitAnd", "BitOr", "BitXor", "Shl", "Shr", "Neg", "Not":
			if base.IsNumeric() || base.Kind == TyBool && (traitName == "BitAnd" || traitName == "BitOr" || traitName == "BitXor" || traitName == "Not") {
				return base
			}
		}
	}
	// std's `impl<T: Clone> ToOwned for T { type Owned = T; }`: with no
	// impl found above (str and slices handled first), a sized type's Owned
	// is itself (clap's `Cow<'_, StyledStr>::into_owned()`).
	if traitName == "ToOwned" && assocName == "Owned" && base.Kind != TyUnit && base.Kind != TyDynTrait {
		return base
	}
	return UnitTy
}

// lookupTraitMethodWithTraitArgs resolves a trait method where the caller's trait bound supplies
// concrete trait generic arguments (e.g. `impl RangeBounds<u64>` on `RangeFull`, or `M: MyTrait<T>`).
func (l *lowerer) lookupTraitMethodWithTraitArgs(target *Type, traitName, methodName string, traitArgs []*Type) (*interp.FnDef, *Type, map[string]*Type) {
	if target == nil {
		return nil, nil, nil
	}
	base := target
	for base.Kind == TyRef || base.Kind == TyBox || base.Kind == TyRc {
		if base.Elem == nil {
			break
		}
		base = base.Elem
	}
	tryImpl := func(im *interp.Impl, tr *interp.TraitDef, selfCand *Type) (*interp.FnDef, *Type, map[string]*Type) {
		if im.Trait == nil || im.Trait.Name != traitName {
			return nil, nil, nil
		}
		sub, ok := l.matchImplSelf(im, selfCand)
		if !ok {
			return nil, nil, nil
		}
		// Match / bind trait generic args from `im.Item.Trait` against `traitArgs`!
		if len(traitArgs) > 0 && im.Item != nil && im.Item.Trait != nil && len(im.Item.Trait.Segments) > 0 {
			paramSet := map[string]bool{}
			for _, gp := range im.Item.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					paramSet[gp.Name] = true
				}
			}
			lastSeg := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1]
			if lastSeg.Args != nil {
				ti := 0
				for _, ga := range lastSeg.Args.Args {
					if ga.Type == nil {
						continue
					}
					if ti < len(traitArgs) && traitArgs[ti] != nil {
						if !l.matchTypePattern(ga.Type, im.Mod, traitArgs[ti], paramSet, sub) {
							return nil, nil, nil
						}
					}
					ti++
				}
			}
		}
		if fn, ok2 := im.Fns[methodName]; ok2 {
			return fn, selfCand, sub
		}
		if tr != nil {
			if tf, ok2 := tr.Fns[methodName]; ok2 && tf.Item != nil && tf.Item.Body != nil {
				// A provided method of a generic trait sees the trait's own
				// parameters as the impl wrote them (`ne` of PartialEq<u32>
				// has Rhs = u32, not the default Self).
				if tr.Item != nil && len(traitArgs) > 0 {
					ti := 0
					for _, gp := range tr.Item.Generics.Params {
						if gp.Kind != syntax.TypeParam {
							continue
						}
						if ti < len(traitArgs) && traitArgs[ti] != nil {
							if sub == nil {
								sub = map[string]*Type{}
							}
							sub[gp.Name] = traitArgs[ti]
						}
						ti++
					}
				}
				return tf, selfCand, unshadowed(sub, tf)
			}
		}
		return nil, nil, nil
	}
	if base.Kind == TyStruct || base.Kind == TyEnum {
		td := l.structDefs[base.Name]
		if td == nil {
			td = l.enumDefs[base.Name]
		}
		if td != nil {
			for _, im := range td.Impls {
				if fn, st, sub := tryImpl(im, im.Trait, base); fn != nil {
					return fn, st, sub
				}
			}
		}
	}
	for _, tr := range l.allTraits {
		if tr.Name != traitName {
			continue
		}
		for _, im := range tr.Impls {
			// `&self` / `&mut self` on a `&T` / `&mut T` receiver: Self = T
			// first (see lookupMethodIn).
			if target.Kind == TyRef && target.Elem != nil && refSelfFits(im.Fns[methodName], tr.Fns[methodName], target.Mut) {
				if fn, st, sub := tryImpl(im, tr, target.Elem); fn != nil {
					return fn, st, sub
				}
			}
			if fn, st, sub := tryImpl(im, tr, target); fn != nil {
				return fn, st, sub
			}
			if fn, st, sub := tryImpl(im, tr, base); fn != nil {
				return fn, st, sub
			}
		}
	}
	return nil, nil, nil
}

// lookupTraitMethod finds a trait method `methodName` from trait `traitName` (if non-empty) on `target`.
func (l *lowerer) lookupTraitMethod(target *Type, traitName, methodName string) (*interp.FnDef, *Type, map[string]*Type) {
	return l.lookupTraitMethodMatching(target, traitName, methodName, nil, nil)
}

// lookupTraitMethodMatching disambiguates multi-dispatch trait impls (e.g. `impl Add<Point> for Point`
// vs `impl Add<isize> for Point`, or `impl MyTrait<u8> for MyType` vs `impl MyTrait<usize> for MyType`)
// using argument types `argTys` and optional expected return type `wantRet`.
func (l *lowerer) lookupTraitMethodMatching(target *Type, traitName, methodName string, argTys []*Type, wantRet *Type) (*interp.FnDef, *Type, map[string]*Type) {
	return l.lookupTraitMethodCands(target, false, traitName, methodName, argTys, wantRet)
}

// lookupTraitMethodExact finds trait method `methodName` of an impl for
// exactly target, without autoderef: Self of a UFCS call `Tr::m(&x)` is
// the argument's type (`ToTokens::to_tokens(&ret_type, ..)` with ret_type:
// &Box<Type> is the `&T` impl, not Type's).
func (l *lowerer) lookupTraitMethodExact(target *Type, traitName, methodName string) (*interp.FnDef, *Type, map[string]*Type) {
	return l.lookupTraitMethodCands(target, true, traitName, methodName, nil, nil)
}

func (l *lowerer) lookupTraitMethodCands(target *Type, exact bool, traitName, methodName string, argTys []*Type, wantRet *Type) (*interp.FnDef, *Type, map[string]*Type) {
	if target == nil {
		return nil, nil, nil
	}
	type candMatch struct {
		fn    *interp.FnDef
		self  *Type
		sub   map[string]*Type
		score int
	}
	scoreMatch := func(fn *interp.FnDef, st *Type, sub map[string]*Type) int {
		if fn == nil || fn.Item == nil {
			return 0
		}
		unbound := map[string]bool{}
		if fn.Impl != nil && fn.Impl.Item != nil {
			for _, gp := range fn.Impl.Item.Generics.Params {
				if gp.Kind == syntax.TypeParam && (sub == nil || sub[gp.Name] == nil) {
					unbound[gp.Name] = true
				}
			}
		}
		for _, gp := range fn.Item.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam && (sub == nil || sub[gp.Name] == nil) {
				unbound[gp.Name] = true
			}
		}
		sc := 0
		for i, at := range argTys {
			if at != nil && i < len(fn.Item.Sig.Params) {
				pAST := fn.Item.Sig.Params[i].Type
				if len(unbound) > 0 {
					if pt0, okP := pAST.(*syntax.PathType); okP && len(pt0.Path.Segments) == 1 && unbound[pt0.Path.Segments[0].Name] {
						sc += 1
						continue
					}
					if mentionsUnboundParam(pAST, unbound, sub) {
						// `&T` where `T` is unbound matches `&str` (TyStr), `&[U]` (TySlice), and `&U` (TyRef).
						if rt0, isRT := pAST.(*syntax.RefType); isRT {
							if pt1, isP1 := rt0.Elem.(*syntax.PathType); isP1 && len(pt1.Path.Segments) == 1 && unbound[pt1.Path.Segments[0].Name] {
								if at.Kind == TyRef || at.Kind == TyStr || at.Kind == TySlice {
									sc += 2
									continue
								}
							}
						}
						// Structural kind check for generic wrapper params like `Vec<T>`, `Option<T>`, `&[T]`
						pt := l.resolveType(pAST, fn.Mod, st, sub)
						if pt != nil && pt.Kind == at.Kind {
							sc += 5
						} else {
							sc -= 50
						}
						continue
					}
				}
				pt := l.resolveType(pAST, fn.Mod, st, sub)
				if TypeEq(pt, at) {
					sc += 10
				} else if pt != nil && at != nil && pt.IsInt() && at.IsInt() {
					sc += 3
				} else if pt != nil && pt.Kind == TyDynTrait {
					sc += 3
				} else if pt != nil && at != nil && pt.Kind == TyStr && (at.Kind == TyString || (at.Kind == TyRef && at.Elem != nil && (at.Elem.Kind == TyString || at.Elem.Kind == TyStr))) {
					sc += 3
				} else if pt != nil && at != nil && pt.Kind == TySlice && (at.Kind == TyVec || at.Kind == TyArray || (at.Kind == TyRef && at.Elem != nil && (at.Elem.Kind == TyVec || at.Elem.Kind == TyArray))) {
					sc += 3
				} else if pt != nil && at != nil {
					sc -= 100
				}
			}
		}
		if wantRet != nil && fn.Item.Sig.Ret != nil {
			if len(unbound) > 0 && mentionsUnboundParam(fn.Item.Sig.Ret, unbound, sub) {
				// `impl<T, const N: usize> Distribution<[T; N]> for Standard`:
				// the return type `[T; N]` unifies with the wanted `[u8; 4]`.
				if sub != nil && l.matchTypePattern(fn.Item.Sig.Ret, fn.Mod, wantRet, unbound, sub) {
					sc += 8
				} else {
					sc -= 5
				}
			} else if rt := l.resolveType(fn.Item.Sig.Ret, fn.Mod, st, sub); TypeEq(rt, wantRet) {
				sc += 10
			} else if rt != nil && rt.Kind != TyUnit {
				sc -= 5
			}
		}
		return sc
	}
	var best *candMatch
	consider := func(fn *interp.FnDef, st *Type, sub map[string]*Type, baseBonus int) {
		sc := baseBonus + scoreMatch(fn, st, sub)
		// A `&self` / `&mut self` method on a `&T` / `&mut T` receiver of the
		// same mutability is matched by value at Self = T (rustc's first
		// probe step), ahead of Self = the reference type, which blanket
		// impls over `R: Trait + ?Sized` also cover.
		if !exact && target.Kind == TyRef && target.Elem != nil && refSelfFits(fn, nil, target.Mut) {
			if st == target {
				sc -= 3
			} else if TypeEq(st, target.Elem) {
				sc += 3
			}
		}
		if best == nil || sc > best.score {
			best = &candMatch{fn: fn, self: st, sub: sub, score: sc}
		}
	}
	candidates := []*Type{target}
	if !exact && (target.Kind == TyRef || target.Kind == TyBox || target.Kind == TyRc) {
		base := target
		for base != nil && (base.Kind == TyRef || base.Kind == TyBox || base.Kind == TyRc) {
			base = base.Elem
			if base != nil {
				candidates = append(candidates, base)
			}
		}
	}
	for ci, cand := range candidates {
		cBonus := 0
		if ci == 0 {
			cBonus = 2
		}
		var td *interp.TypeDef
		if cand.Kind == TyStruct {
			td = l.structDefs[cand.Name]
		} else if cand.Kind == TyEnum {
			td = l.enumDefs[cand.Name]
		}
		if td != nil {
			for _, im := range td.Impls {
				if im.Trait == nil {
					continue
				}
				if traitName != "" && im.Trait.Name != traitName {
					continue
				}
				sub, ok := l.matchImplSelf(im, cand)
				if !ok {
					continue
				}
				if fn, ok2 := im.Fns[methodName]; ok2 {
					consider(fn, cand, sub, cBonus+5)
				} else if tf, ok2 := im.Trait.Fns[methodName]; ok2 && tf.Item != nil && tf.Item.Body != nil {
					consider(tf, cand, unshadowed(sub, tf), cBonus+4)
				}
			}
		}
		for pass := 0; pass < 2; pass++ {
			for _, tr := range l.allTraits {
				if traitName != "" && tr.Name != traitName {
					continue
				}
				for _, im := range tr.Impls {
					if (pass == 0) == isBlanketImpl(im) {
						continue
					}
					sub, ok := l.matchImplSelf(im, cand)
					if !ok {
						continue
					}
					pBonus := cBonus + 3
					if len(im.Params) == 0 {
						pBonus += 2
					}
					if pass == 1 {
						pBonus = cBonus
					}
					if fn, ok2 := im.Fns[methodName]; ok2 {
						consider(fn, cand, sub, pBonus)
					} else if tf, ok2 := tr.Fns[methodName]; ok2 && tf.Item != nil && tf.Item.Body != nil {
						consider(tf, cand, unshadowed(sub, tf), pBonus-1)
					}
				}
			}
		}
	}
	if best != nil && (len(argTys) == 0 || best.score >= 0) {
		return best.fn, best.self, best.sub
	}
	return nil, nil, nil
}

// withTraitArgs binds a provided trait method's type parameters to the
// impl's trait arguments (`trait A<T> { fn g(&self, x: T) -> T { x } }`
// reached through `impl A<isize> for isize`: T = isize), beside the impl's
// own bindings sub.
func (l *lowerer) withTraitArgs(im *interp.Impl, tr *interp.TraitDef, self *Type, sub map[string]*Type) map[string]*Type {
	if tr == nil || tr.Item == nil || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
		return sub
	}
	ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
	if ga == nil || ga.Paren {
		return sub
	}
	var params []syntax.GenericParam
	for _, gp := range tr.Item.Generics.Params {
		if gp.Kind != syntax.LifetimeParam {
			params = append(params, gp)
		}
	}
	// Impl params the self type leaves open (`impl<I, O1, O2, P1: Parser<I,
	// O1>, P2: Parser<I, O2>> Parser<I, (O1, O2)> for (P1, P2)`): inferred
	// from the impl's bounds, so a provided method sees the trait's real
	// arguments. They only resolve those arguments: the method's own
	// generics may reuse the names (`fn map<G, O2>`).
	rsub := sub
	open := map[string]bool{}
	if im.Item != nil {
		for _, gp := range im.Item.Generics.Params {
			if gp.Kind == syntax.TypeParam && sub[gp.Name] == nil {
				open[gp.Name] = true
			}
		}
		if len(open) > 0 {
			rsub = make(map[string]*Type, len(sub)+len(open))
			for k, v := range sub {
				rsub[k] = v
			}
			(&fnBuilder{l: l, mod: im.Mod}).inferFromBounds(im.Mod, im.Item.Generics, open, rsub, 1)
		}
	}
	var out map[string]*Type
	i := 0
	for _, a := range ga.Args {
		if a.AssocName != "" || (a.Type == nil && a.Const == nil) {
			continue
		}
		if i >= len(params) {
			break
		}
		gp := params[i]
		i++
		// A binding of the same name is kept unless it is the impl's own
		// parameter: winnow's `impl<P, I, O, C, E> Parser<I, C, E> for
		// Repeat<P, I, O, C, E>` gives the provided `map` the trait's O = C,
		// not the impl's O.
		if gp.Kind != syntax.TypeParam || a.Type == nil || (sub[gp.Name] != nil && !implHasParam(im, gp.Name)) {
			continue
		}
		// An argument naming an impl param nothing fixed stays open for
		// the call's arguments (winnow's `impl<I: Stream, C>
		// ParserError<I> for ContextError<C>`: the default `append`'s I).
		if len(open) > 0 && mentionsUnboundParam(a.Type, open, rsub) {
			continue
		}
		t := l.resolveType(a.Type, im.Mod, self, rsub)
		if t == nil {
			continue
		}
		if out == nil {
			out = make(map[string]*Type, len(sub)+1)
			for k, v := range sub {
				out[k] = v
			}
		}
		out[gp.Name] = t
	}
	if out == nil {
		return sub
	}
	return out
}

// dynSuperTraitArgs is the arguments with which the trait of def, at its
// arguments, has supertrait tr directly, or nil.
func (l *lowerer) dynSuperTraitArgs(def *DynTraitDef, tr *interp.TraitDef) []*Type {
	var sub *interp.TraitDef
	for _, t := range l.allTraits {
		if t.Name == def.Trait && t.Item != nil && len(t.Params) == len(def.TraitArgs) {
			if sub != nil {
				return nil
			}
			sub = t
		}
	}
	if sub == nil {
		return nil
	}
	env := map[string]*Type{}
	for i, p := range sub.Params {
		env[p] = def.TraitArgs[i]
	}
	for _, b := range sub.Item.Supertraits {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		if btr, ok := l.cp.ResolveType(b.Trait, sub.Mod).(*interp.TraitDef); !ok || btr != tr {
			continue
		}
		ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
		if ga == nil || ga.Paren {
			return nil
		}
		var out []*Type
		for _, a := range ga.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			if a.Type == nil {
				return nil
			}
			t := l.resolveType(a.Type, sub.Mod, nil, env)
			if t == nil {
				return nil
			}
			out = append(out, t)
		}
		return out
	}
	return nil
}

// isProvidedGenericTraitMethod reports whether some user trait with type
// parameters provides a method named name.
func (l *lowerer) isProvidedGenericTraitMethod(name string) bool {
	if l.providedGeneric == nil {
		l.providedGeneric = map[string]bool{}
		for _, tr := range l.allTraits {
			if len(tr.Params) == 0 || tr.Mod == nil || tr.Mod.Crate == l.cp.Std {
				continue
			}
			for n, f := range tr.Fns {
				if f != nil && f.Item != nil && f.Item.Body != nil && f.Item.Sig.SelfParam != nil {
					l.providedGeneric[n] = true
				}
			}
		}
	}
	return l.providedGeneric[name]
}

// implHasParam reports whether im declares a type parameter named name.
func implHasParam(im *interp.Impl, name string) bool {
	for _, p := range im.Params {
		if p == name {
			return true
		}
	}
	return false
}

// unshadowed drops from an impl's parameter bindings the names fn's own
// generic parameters reuse: a trait's provided method reached through
// `impl<R: RngCore> Rng for R` has its own `R` (`gen_range<T, R>`), not
// the impl's.
func unshadowed(sub map[string]*Type, fn *interp.FnDef) map[string]*Type {
	if len(sub) == 0 || fn.Item == nil {
		return sub
	}
	var out map[string]*Type
	for _, gp := range fn.Item.Sig.Generics.Params {
		if _, ok := sub[gp.Name]; !ok {
			continue
		}
		if out == nil {
			out = make(map[string]*Type, len(sub))
			for k, v := range sub {
				out[k] = v
			}
		}
		delete(out, gp.Name)
	}
	if out == nil {
		return sub
	}
	return out
}

// lookupFromImplForArg finds a concrete `impl From<srcTy> for Target` when `.into()` is called
// without a known target type (e.g. `match x.into() { Cow::Borrowed(_) => ... }`).
func (l *lowerer) lookupFromImplForArg(srcTy *Type) (*interp.FnDef, *Type, map[string]*Type) {
	if srcTy == nil {
		return nil, nil, nil
	}
	var generic []fromCand
	for _, tr := range l.allTraits {
		if tr.Name != "From" {
			continue
		}
		for _, im := range tr.Impls {
			if isBlanketImpl(im) || im.SelfAST == nil {
				continue
			}
			fn, ok := im.Fns["from"]
			if !ok || fn == nil || fn.Item == nil || len(fn.Item.Sig.Params) != 1 {
				continue
			}
			if im.Item != nil && len(im.Item.Generics.Params) > 0 {
				params := map[string]bool{}
				for _, gp := range im.Item.Generics.Params {
					if gp.Kind == syntax.TypeParam {
						params[gp.Name] = true
					}
				}
				if len(params) > 0 {
					// `impl<W> From<x4<W>> for vec512_storage` (ppv-lite86): Self is
					// concrete, W binds from the argument type.
					if mentionsUnboundParam(im.SelfAST, params, nil) {
						continue
					}
					sub := map[string]*Type{}
					if !l.matchTypePattern(fn.Item.Sig.Params[0].Type, fn.Mod, srcTy, params, sub) || len(sub) < len(params) {
						continue
					}
					st := l.resolveType(im.SelfAST, im.Mod, nil, sub)
					if st == nil || st.Kind == TyUnit {
						continue
					}
					generic = append(generic, fromCand{fn, st, sub})
					continue
				}
			}
			st := l.resolveType(im.SelfAST, im.Mod, nil, nil)
			if st == nil || st.Kind == TyUnit {
				continue
			}
			pt := l.resolveType(fn.Item.Sig.Params[0].Type, fn.Mod, st, nil)
			if TypeEq(pt, srcTy) {
				return fn, st, nil
			}
		}
	}
	// A generic impl is chosen only when it is the one candidate.
	if len(generic) == 1 {
		return generic[0].fn, generic[0].st, generic[0].sub
	}
	return nil, nil, nil
}

type fromCand struct {
	fn  *interp.FnDef
	st  *Type
	sub map[string]*Type
}

// traitImplsForSelf counts the impls of tr written for self's type (not
// blanket impls, whose bounds the caller does not check: equivalent's
// `impl<Q: Ord, K: Borrow<Q>> Comparable<K> for Q`) that define method
// name.
func (l *lowerer) traitImplsForSelf(tr *interp.TraitDef, self *Type, name string) int {
	n := 0
	for _, im := range tr.Impls {
		if _, ok := im.Fns[name]; !ok || isBlanketImpl(im) {
			continue
		}
		if _, ok := l.matchImplSelf(im, self); ok {
			n++
		}
	}
	return n
}

// hasMultipleTraitImpls reports whether `target` has no inherent method `name` and has 2+ trait impls providing `name`
// (for example, `impl From<i32> for Value`, `impl From<f64> for Value`, etc.).
func (l *lowerer) hasMultipleTraitImpls(target *Type, name string) bool {
	if target == nil {
		return false
	}
	for target.Kind == TyRef || target.Kind == TyBox || target.Kind == TyRc {
		if target.Elem == nil {
			break
		}
		target = target.Elem
	}
	var td *interp.TypeDef
	if target.Kind == TyStruct {
		td = l.structDefs[target.Name]
	} else if target.Kind == TyEnum {
		td = l.enumDefs[target.Name]
	}
	seen := map[*interp.Impl]bool{}
	count := 0
	if td != nil {
		for _, im := range td.Impls {
			if im.Trait == nil {
				if _, ok := im.Fns[name]; ok {
					return false
				}
			} else if _, ok := im.Fns[name]; ok {
				if !seen[im] {
					seen[im] = true
					count++
					if count >= 2 {
						return true
					}
				}
			}
		}
	}
	for _, tr := range l.allTraits {
		for _, im := range tr.Impls {
			if seen[im] {
				continue
			}
			if _, ok := im.Fns[name]; !ok {
				continue
			}
			if _, ok := l.matchImplSelf(im, target); ok {
				seen[im] = true
				count++
				if count >= 2 {
					return true
				}
			}
		}
	}
	return false
}

// lookupMethod finds an inherent or trait method `name` on concrete receiver type recvTy.
func (l *lowerer) lookupMethod(recvTy *Type, name string) (*interp.FnDef, *Type, map[string]*Type) {
	return l.lookupMethodIn(recvTy, name, nil)
}

func (l *lowerer) traitInScope(tr *interp.TraitDef, mod *interp.Module) bool {
	if tr == nil || mod == nil {
		return false
	}
	p := &syntax.Path{Segments: []syntax.PathSegment{{Name: tr.Name}}}
	if ent := l.cp.ResolveType(p, mod); ent != nil {
		if td, ok := ent.(*interp.TraitDef); ok && td == tr {
			return true
		}
	}
	return false
}

// isAutoderefPtr reports a smart pointer method lookup derefs through to
// reach the receiver's own methods (references, Box, Rc/Arc, lock guards).
func isAutoderefPtr(k TypeKind) bool {
	return k == TyRef || k == TyBox || k == TyRc || k == TyMutexGuard || k == TyRwGuard
}

// lookupMethodIn is like lookupMethod, preferring traits visible in callerMod
// when a type implements multiple traits defining the same method name (e.g. SerializeSeq::end vs SerializeMap::end).
func (l *lowerer) lookupMethodIn(recvTy *Type, name string, callerMod *interp.Module) (*interp.FnDef, *Type, map[string]*Type) {
	if fn, st, sub := l.autorefProbe(recvTy, name, callerMod); fn != nil {
		return fn, st, sub
	}
	base := recvTy
	for base != nil && isAutoderefPtr(base.Kind) {
		base = base.Elem
	}
	if base == nil {
		return nil, nil, nil
	}
	var td *interp.TypeDef
	switch base.Kind {
	case TyStruct:
		td = l.structDefs[base.Name]
	case TyEnum:
		td = l.enumDefs[base.Name]
	}
	if td != nil {
		// A private inherent method outside its module is not a candidate:
		// rustc autoderefs past it (`bar.f()` reaching Deref's target).
		visible := func(im *interp.Impl, fn *interp.FnDef) bool {
			return callerMod == nil || fn.Item == nil || fn.Item.Vis.Pub || interp.VisibleFrom(im.Mod, callerMod)
		}
		// Prefer inherent impls first (matching SelfAST so specialized impls pick the right one!).
		for _, im := range td.Impls {
			if im.Trait == nil {
				if fn, ok := im.Fns[name]; ok && visible(im, fn) {
					if sub, mok := l.matchImplSelf(im, base); mok {
						return fn, base, sub
					}
				}
			}
		}
		// Fallback inherent impls with structSubs
		var fallbackSub map[string]*Type
		if base.Kind == TyStruct {
			fallbackSub = l.structSubs[base.Name]
		} else {
			fallbackSub = l.enumSubs[base.Name]
		}
		for _, im := range td.Impls {
			if im.Trait == nil {
				if fn, ok := im.Fns[name]; ok && visible(im, fn) {
					return fn, base, copyTyMap(fallbackSub)
				}
			}
		}
		// Inherent impls checked above; trait impls checked below (in-scope traits first across both td.Impls and allTraits).
	}
	// Check trait impls (preferring traits in scope in callerMod across both td.Impls and allTraits!).
	scopePasses := 1
	if callerMod != nil {
		scopePasses = 2
	}
	for sp := 0; sp < scopePasses; sp++ {
		requireScope := callerMod != nil && sp == 0
		// Before dereferencing `&T` -> `T`, check non-blanket trait impls directly on `&T` / `&mut T`
		// (e.g. `impl<'a, T, P> IntoIterator for &'a Punctuated<T, P>` takes priority over owned `Punctuated<T, P>`).
		if recvTy.Kind == TyRef {
			for mutPass := 0; mutPass < 2; mutPass++ {
				for _, tr := range l.allTraits {
					if requireScope && !l.traitInScope(tr, callerMod) {
						continue
					}
					isStdTr := tr.Mod != nil && tr.Mod.Crate != nil && tr.Mod.Crate.Name == "std"
					for _, im := range tr.Impls {
						if isStdTr && im.Mod != nil && im.Mod.Crate != nil && im.Mod.Crate.Name == "std" && tr.Name != "RangeBounds" {
							continue
						}
						rt, isRefSelf := im.SelfAST.(*syntax.RefType)
						if !isRefSelf || isBlanketImpl(im) {
							continue
						}
						if mutPass == 0 && rt.Mut != recvTy.Mut {
							continue
						}
						if sub, ok := l.matchImplSelf(im, recvTy); ok {
							if fn, ok2 := im.Fns[name]; ok2 {
								return fn, recvTy, sub
							}
							if tf, ok2 := tr.Fns[name]; ok2 && tf.Item != nil && tf.Item.Body != nil {
								return tf, recvTy, l.withTraitArgs(im, tr, recvTy, unshadowed(sub, tf))
							}
						}
					}
				}
			}
		}
		// An impl for an intermediate autoderef step comes before the base
		// type's: `ret_type.to_tokens(..)` with ret_type: &Box<Type> is
		// `impl ToTokens for Box<T>` (rustc probes Box<Type> before Type).
		for u := recvTy; u != nil && u != base && isAutoderefPtr(u.Kind); u = u.Elem {
			if u.Kind == TyRef || u.Kind == TyPtr {
				continue
			}
			fn, st, sub := l.lookupTraitMethodExact(u, "", name)
			if fn == nil || fn.Item == nil || fn.Item.Sig.SelfParam == nil || fn.Mod == nil || fn.Mod.Crate == l.cp.Std {
				continue
			}
			tr := fn.Trait
			if fn.Impl != nil && fn.Impl.Trait != nil {
				tr = fn.Impl.Trait
			}
			if tr == nil || (requireScope && !l.traitInScope(tr, callerMod)) {
				continue
			}
			return fn, st, sub
		}
		if td != nil {
			for _, im := range td.Impls {
				if im.Trait == nil {
					continue
				}
				if requireScope && !l.traitInScope(im.Trait, callerMod) {
					continue
				}
				sub, mok := l.matchImplSelf(im, base)
				if !mok {
					continue
				}
				if fn, ok := im.Fns[name]; ok {
					return fn, base, sub
				}
				if tf, ok := im.Trait.Fns[name]; ok && tf.Item != nil && tf.Item.Body != nil {
					return tf, base, l.withTraitArgs(im, im.Trait, base, unshadowed(sub, tf))
				}
			}
		}
		// tryImpl resolves name through trait impl im of tr. A `&self` /
		// `&mut self` method on a receiver `&T` / `&mut T` of the same
		// mutability takes Self = T first: rustc's by-value probe matches
		// the receiver exactly there, before the reference type itself
		// (which a blanket `impl<R: Tr + ?Sized> Tr2 for R` also covers) is
		// tried with an autoref. Otherwise the receiver type, then its base.
		tryImpl := func(im *interp.Impl, tr *interp.TraitDef) (*interp.FnDef, *Type, map[string]*Type) {
			pick := func(self *Type) (*interp.FnDef, *Type, map[string]*Type) {
				sub, ok := l.matchImplSelf(im, self)
				if !ok {
					return nil, nil, nil
				}
				if fn, ok2 := im.Fns[name]; ok2 {
					return fn, self, sub
				}
				if tf, ok2 := tr.Fns[name]; ok2 && tf.Item != nil && tf.Item.Body != nil {
					return tf, self, l.withTraitArgs(im, tr, self, unshadowed(sub, tf))
				}
				return nil, nil, nil
			}
			if recvTy.Kind == TyRef && recvTy.Elem != nil && refSelfFits(im.Fns[name], tr.Fns[name], recvTy.Mut) {
				if fn, st, sub := pick(recvTy.Elem); fn != nil {
					return fn, st, sub
				}
			}
			if fn, st, sub := pick(recvTy); fn != nil {
				return fn, st, sub
			}
			return pick(base)
		}
		for pass := 0; pass < 2; pass++ {
			for _, tr := range l.allTraits {
				if requireScope && !l.traitInScope(tr, callerMod) {
					continue
				}
				isStdTr := tr.Mod != nil && tr.Mod.Crate != nil && tr.Mod.Crate.Name == "std"
				for _, im := range tr.Impls {
					// Of std traits only user-crate impls (plus std's RangeBounds
					// on tuples/ranges), not std's own impls on primitives and
					// collections.
					if isStdTr && im.Mod != nil && im.Mod.Crate != nil && im.Mod.Crate.Name == "std" && tr.Name != "RangeBounds" {
						continue
					}
					if (pass == 0) == isBlanketImpl(im) {
						continue
					}
					if fn, st, sub := tryImpl(im, tr); fn != nil {
						return fn, st, sub
					}
				}
			}
		}
		// Autoref: a by-value `self` method of an impl for `&T` / `&mut T`
		// called on a T receiver (`impl Foo for &S`, `s.foo()`), probed only
		// after every by-value match failed, as rustc's autoref step is.
		if recvTy.Kind != TyRef {
			for _, mut := range []bool{false, true} {
				self := &Type{Kind: TyRef, Elem: recvTy, Mut: mut}
				for _, tr := range l.allTraits {
					if requireScope && !l.traitInScope(tr, callerMod) {
						continue
					}
					for _, im := range tr.Impls {
						f := im.Fns[name]
						if f == nil {
							f = tr.Fns[name]
						}
						if f == nil || f.Item == nil || f.Item.Sig.SelfParam == nil || f.Item.Sig.SelfParam.Ref || f.Item.Sig.SelfParam.Type != nil {
							continue
						}
						sub, ok := l.matchImplSelf(im, self)
						if !ok {
							continue
						}
						if fn, ok2 := im.Fns[name]; ok2 {
							return fn, self, sub
						}
						if tf, ok2 := tr.Fns[name]; ok2 && tf.Item != nil && tf.Item.Body != nil {
							return tf, self, l.withTraitArgs(im, tr, self, unshadowed(sub, tf))
						}
					}
				}
			}
		}
	}
	// Deref/unsized method lookup: [T; N] / Vec<T> -> [T], String -> str
	if (base.Kind == TyArray || base.Kind == TyVec) && base.Elem != nil {
		slTy := &Type{Kind: TySlice, Elem: base.Elem}
		if fn, st, sub := l.lookupMethodIn(slTy, name, callerMod); fn != nil {
			return fn, st, sub
		}
	}
	if base.Kind == TyString {
		if fn, st, sub := l.lookupMethodIn(StrTy, name, callerMod); fn != nil {
			return fn, st, sub
		}
	}
	return nil, nil, nil
}

// autorefProbe follows rustc's method probe for a receiver of nested
// references (`(&&&&&&auto).value_parser()`, clap's value_parser!
// autoref specialization): at each deref step R, first the methods whose
// receiver type is R (`&self` of an impl for *R, `self` of one for R), then
// `&self` of an impl for R; the first step with a matching impl (bounds
// included) wins. Only user trait impls on reference types are probed;
// anything else is left to lookupMethodIn's general search.
func (l *lowerer) autorefProbe(recvTy *Type, name string, callerMod *interp.Module) (*interp.FnDef, *Type, map[string]*Type) {
	depth := 0
	for t := recvTy; t != nil && t.Kind == TyRef; t = t.Elem {
		depth++
	}
	if depth < 2 {
		return nil, nil, nil
	}
	find := func(self *Type, refSelf bool) (*interp.FnDef, *Type, map[string]*Type) {
		if self == nil || self.Kind != TyRef {
			return nil, nil, nil
		}
		for _, tr := range l.allTraits {
			if tr.Mod != nil && tr.Mod.Crate != nil && tr.Mod.Crate.Name == "std" {
				continue
			}
			if callerMod != nil && !l.traitInScope(tr, callerMod) {
				continue
			}
			for _, im := range tr.Impls {
				if _, isRef := im.SelfAST.(*syntax.RefType); !isRef {
					continue
				}
				fn := im.Fns[name]
				if fn == nil {
					if tf, ok := tr.Fns[name]; ok && tf.Item != nil && tf.Item.Body != nil {
						fn = tf
					}
				}
				if fn == nil || fn.Item == nil || fn.Item.Sig.SelfParam == nil {
					continue
				}
				sp := fn.Item.Sig.SelfParam
				if sp.Type != nil || sp.Ref != refSelf || sp.Mut {
					continue
				}
				sub, ok := l.matchImplSelf(im, self)
				if !ok {
					continue
				}
				if fn == im.Fns[name] {
					return fn, self, sub
				}
				return fn, self, l.withTraitArgs(im, tr, self, unshadowed(sub, fn))
			}
		}
		return nil, nil, nil
	}
	for r := recvTy; r != nil && r.Kind == TyRef; r = r.Elem {
		if fn, st, sub := find(r.Elem, true); fn != nil {
			return fn, st, sub
		}
		if fn, st, sub := find(r, false); fn != nil {
			return fn, st, sub
		}
		if fn, st, sub := find(r, true); fn != nil {
			return fn, st, sub
		}
	}
	return nil, nil, nil
}

// refSelfFits reports whether the method (the impl's fn, else the trait's)
// takes `&self` (on a `&T` receiver) or `&mut self` (on `&mut T`).
func refSelfFits(implFn, traitFn *interp.FnDef, recvMut bool) bool {
	fn := implFn
	if fn == nil {
		fn = traitFn
	}
	if fn == nil || fn.Item == nil {
		return false
	}
	sp := fn.Item.Sig.SelfParam
	return sp != nil && sp.Ref && sp.Type == nil && sp.Mut == recvMut
}

// lookupFmtImpl finds the user `impl fmt::<trait> for ty` (trait "Display" or "Debug").
func (l *lowerer) lookupFmtImpl(ty *Type, trait string) (*interp.FnDef, *Type, map[string]*Type) {
	base := ty
	for base != nil && base.Kind == TyRef {
		base = base.Elem
	}
	if base == nil {
		return nil, nil, nil
	}
	var td *interp.TypeDef
	var sub map[string]*Type
	switch base.Kind {
	case TyStruct:
		td = l.structDefs[base.Name]
		sub = l.structSubs[base.Name]
	case TyEnum:
		td = l.enumDefs[base.Name]
		sub = l.enumSubs[base.Name]
	}
	if td != nil {
		for _, im := range td.Impls {
			if im.Trait != nil && im.Trait.Name == trait {
				if fn, ok := im.Fns["fmt"]; ok {
					return fn, base, copyTyMap(sub)
				}
			}
		}
	}
	return nil, nil, nil
}

// FmtSpecTrait names the std fmt trait a format spec's trait letter calls
// for a user type ("x" -> "LowerHex", ..), or "" for Display / Debug.
func FmtSpecTrait(spec string) string {
	switch spec {
	case "x":
		return "LowerHex"
	case "X":
		return "UpperHex"
	case "o":
		return "Octal"
	case "b":
		return "Binary"
	case "e":
		return "LowerExp"
	case "E":
		return "UpperExp"
	}
	return ""
}

// enqueueDebugImpls monomorphizes the user `impl fmt::Debug` of every type `{:?}`
// of t reaches: t itself, or the elements and fields derived Debug walks into.
func (l *lowerer) enqueueDebugImpls(t *Type, seen map[string]bool) {
	if t == nil {
		return
	}
	key := t.Mangle()
	if seen[key] {
		return
	}
	seen[key] = true
	if fn, st, sub := l.lookupFmtImpl(t, "Debug"); fn != nil {
		_, _ = l.enqueueFn(fn, st, sub)
		return
	}
	for _, el := range t.Elems {
		l.enqueueDebugImpls(el, seen)
	}
	switch t.Kind {
	case TyRef, TyBox, TyRc, TyOption, TyVec, TySlice, TyArray, TyHashSet, TyRefCell, TyCell:
		l.enqueueDebugImpls(t.Elem, seen)
	case TyResult:
		l.enqueueDebugImpls(t.Ok, seen)
		l.enqueueDebugImpls(t.Err, seen)
	case TyHashMap:
		l.enqueueDebugImpls(t.Key, seen)
		l.enqueueDebugImpls(t.Val, seen)
	case TyStruct:
		if sd := l.structMap[t.Name]; sd != nil {
			for _, f := range sd.Fields {
				l.enqueueDebugImpls(f.Type, seen)
			}
		}
	case TyEnum:
		if en := l.enumMap[t.Name]; en != nil {
			for _, v := range en.Variants {
				for _, f := range v.Fields {
					l.enqueueDebugImpls(f.Type, seen)
				}
			}
		}
	}
}

func copyTyMap(m map[string]*Type) map[string]*Type {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]*Type, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Std math constants (std::f64::consts::PI, etc.)
func stdConstFloat(p *syntax.Path) (float64, *Type, bool) {
	if p == nil || len(p.Segments) < 2 {
		return 0, nil, false
	}
	last := p.Segments[len(p.Segments)-1].Name
	var ty *Type
	for _, s := range p.Segments {
		if s.Name == "f32" {
			ty = F32Ty
		} else if s.Name == "f64" {
			ty = F64Ty
		}
	}
	if ty == nil {
		return 0, nil, false
	}
	switch last {
	case "PI":
		return math.Pi, ty, true
	case "E":
		return math.E, ty, true
	case "TAU":
		return 2 * math.Pi, ty, true
	case "FRAC_PI_2":
		return math.Pi / 2, ty, true
	case "FRAC_PI_4":
		return math.Pi / 4, ty, true
	case "SQRT_2":
		return math.Sqrt2, ty, true
	case "LN_2":
		return math.Ln2, ty, true
	case "LN_10":
		return math.Ln10, ty, true
	case "INFINITY":
		return math.Inf(1), ty, true
	case "NEG_INFINITY":
		return math.Inf(-1), ty, true
	case "NAN":
		return math.NaN(), ty, true
	case "MAX":
		if ty.Kind == TyF32 {
			return math.MaxFloat32, ty, true
		}
		return math.MaxFloat64, ty, true
	case "MIN":
		if ty.Kind == TyF32 {
			return -math.MaxFloat32, ty, true
		}
		return -math.MaxFloat64, ty, true
	case "EPSILON":
		if ty.Kind == TyF32 {
			return 1.1920929e-7, ty, true
		}
		return 2.220446049250313e-16, ty, true
	}
	return 0, nil, false
}

// nonNullTy is the MIR type of NonNull<elem>: a raw mutable pointer, which
// for the unsized [T], str and dyn Trait is the fat pointer itself, like
// *mut [T] / *mut dyn Trait.
func nonNullTy(elem *Type) *Type {
	switch elem.Kind {
	case TySlice:
		c := *elem
		c.Mut = true
		c.FatPtr = true
		return &c
	case TyStr:
		return StrTy
	case TyDynTrait:
		c := *elem
		c.Mut = true
		c.DynOwned = false
		c.NoDrop = false
		return &c
	}
	return &Type{Kind: TyPtr, Elem: elem, Mut: true}
}

// implConstArgs binds im's const generic parameters from the concrete self
// type (`impl<T, const N: usize> Trait for [T; N]` on `[u8; 4]`: N = 4); nil
// when im has none or self does not fix them.
func (l *lowerer) implConstArgs(im *interp.Impl, selfTy *Type) map[string]int64 {
	if im == nil || im.Item == nil || im.SelfAST == nil || selfTy == nil {
		return nil
	}
	cset := map[string]bool{}
	for _, gp := range im.Item.Generics.Params {
		if gp.Kind == syntax.ConstParam {
			cset[gp.Name] = true
		}
	}
	if len(cset) == 0 {
		return nil
	}
	inferred := map[string]int64{}
	inferConstParamsFromAST(im.SelfAST, selfTy, cset, inferred)
	l.inferImplConstsFromStruct(im.SelfAST, selfTy, cset, inferred)
	return inferred
}

// namesBox reports whether a pointee written in a type is literally a Box
// (`*mut Box<dyn Any>`): a pointer to an owned trait object then points at
// the box, where `&impl Tr` / `&dyn Tr` is the trait object itself.
func namesBox(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	return ok && pt.Path != nil && len(pt.Path.Segments) > 0 && pt.Path.Segments[len(pt.Path.Segments)-1].Name == "Box"
}
