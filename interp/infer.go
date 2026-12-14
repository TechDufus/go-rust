package interp

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Static type inference for the checker: a unification pass over each
// function body. Every expression gets a term; terms are inference
// variables (union-find with an undo log), nominal types, references,
// tuples, arrays, slices, function types, rigid generic parameters, `!`, or
// "unknown" for anything not modelled, which unifies with everything.
//
// Errors (E0308) are reported only where rustc checks a type against an
// expectation (annotated lets, arguments, returns, struct fields, array
// elements, branch joins) and only when the two types certainly clash:
// coercions (deref, unsizing, `!`, function items, smart pointers) are
// accepted whenever they could apply.

type tk uint8

const (
	tVar tk = iota
	tErr
	tCon
	tRef
	tPtr
	tTuple
	tArray
	tSlice
	tFn
	tNever
	tParam
)

const (
	litNone uint8 = iota
	litInt
	litFloat
)

type term struct {
	k    tk
	link *term // tVar: bound to
	lit  uint8 // tVar: integer or float literal variable
	def  *TypeDef
	args []*term // tCon type arguments; tRef/tPtr/tArray/tSlice element; tFn params then return
	mut  bool
	n    int    // tArray length (-1 unknown)
	name string // tParam
	id   any    // tFn: the fn item or closure (nil: fn pointer)
	gen  bool   // tVar: instantiates a generic parameter
	// bounded is set on a gen variable whose parameter has a trait bound:
	// rustc reports its ambiguity as E0283 rather than E0282.
	bounded bool
	// constGen is set on a gen variable instantiating a const generic param:
	// rustc reports its ambiguity as E0284 rather than E0282.
	constGen bool
	// For tFn when resolved from a FnPtrType or defined FnDef:
	hasFnMeta bool
	unsafeFn  bool
	abi       string
	// For opaque Future terms (`async {}` / `async fn`): the Output type.
	futureOut *term
	// For an opaque `impl Tr<A..>` of a user trait (lowering only): the
	// trait and its arguments, so a method call on the value (winnow's
	// `twice(p).parse_next(s)`) types through Tr's signature.
	dynTr   *TraitDef
	dynArgs []*term
	// For tArray whose length is a rigid const generic parameter `N` or
	// an instantiated const generic variable `lenVar`.
	lenParam string
	lenVar   *term
	// wildPtr marks a `*const _` / `*mut _` pointer created by an explicit cast.
	wildPtr bool
	// hasConst / constVal: a `usize` term that is also a const generic
	// argument's known value (a length fixed by a later `[a, b, c]` pattern
	// or a comparison with `[0; 4]`), exported to lowering as Ty.Const.
	hasConst bool
	constVal int
}

// constValT is the value term of a const generic argument n.
func constValT(n int) *term {
	t := con(intDefs[Usize])
	t.hasConst, t.constVal = true, n
	return t
}

var errT = &term{k: tErr}

// lenValT is the const term an array length variable binds to when matched
// against a: its known length as a value, else (a rigid `N`) plain usize.
func lenValT(a *term) *term {
	if a.n >= 0 {
		return constValT(a.n)
	}
	if a.lenParam != "" {
		// A rigid `[T; K]` in a body generic over const K: N is K.
		return &term{k: tParam, name: a.lenParam}
	}
	return con(intDefs[Usize])
}

func newVar(lit uint8) *term { return &term{k: tVar, lit: lit} }

func con(d *TypeDef, args ...*term) *term { return &term{k: tCon, def: d, args: args} }

func refT(t *term, mut bool) *term { return &term{k: tRef, args: []*term{t}, mut: mut} }

var unitT = &term{k: tTuple}

func find(t *term) *term {
	for t.k == tVar && t.link != nil {
		t = t.link
	}
	return t
}

type inferer struct {
	ck     *checker
	undo   []*term
	locals []inferLocal
	ret    *term
	loops  []*inferLoop
	sub    map[string]*term        // rigid generic parameters in scope
	ambigs []*ambig                // values whose type may stay ambiguous (E0282)
	fnObls map[*term][]*obligation // trait-bound obligations of fn instances
	// pendingObls are a selected impl's own bounds (lowering only) whose
	// self type was still open; every later selection round retries them.
	pendingObls []*obligation
	// tryConvs pairs each `?` operand's error type with the Result type the
	// enclosing fn or closure returns (lowering only; see settleTryConvs).
	tryConvs [][2]*term
	// pendingProjs are impl trait arguments projecting from impl
	// parameters not yet known (lowering only; see applyImplArgs).
	pendingProjs []*pendingProj
	selDepth     int // nesting of impl-bound selection (cycle guard)
	// rangeElems holds the element type of range expressions with a
	// numeric start (iterators where iterated or called on).
	rangeElems map[*syntax.RangeExpr]*term
	// lits are the integer literals of the body, judged against their
	// final types for overflowing_literals.
	lits []litUse
	// buffer collects reports while inference runs before the checker;
	// patTerms the term of each binding pattern, for the checker.
	buffer   *[]CheckError
	patTerms map[*syntax.IdentPat]*term
	// expandFailed is set once a macro expansion failed (see expand).
	expandFailed bool
	// exprTerms records the term of each expression (preInfer only).
	exprTerms map[syntax.Expr]*term
	// sig is the signature of the function whose body is inferred.
	sig *syntax.FnSig
	// occursT records a recursive type hit during bindVar (E0275).
	occursT *term
	// apitSeq assigns unique IDs to anonymous `impl Trait` parameters.
	apitSeq int
}

// litUse is an integer literal (possibly negated) and its type term.
type litUse struct {
	e   *syntax.LitExpr
	t   *term
	neg bool
	pos syntax.Pos // the literal, or the `-` of a negated one
}

type inferLocal struct {
	name string
	mark uint32
	t    *term
	amb  *ambig // the binding's E0282 candidate, if any
}

type inferLoop struct {
	label string
	t     *term // break value type (nil for while/for)
	brk   bool
	block bool // a labeled block: only a labeled break targets it
}

func (in *inferer) bind(v, t *term) {
	v.link = t
	in.undo = append(in.undo, v)
}

func (in *inferer) snapshot() int { return len(in.undo) }

func (in *inferer) rollback(s int) {
	for _, v := range in.undo[s:] {
		v.link = nil
	}
	in.undo = in.undo[:s]
}

// try unifies a and b, undoing any binding when they do not unify.
func (in *inferer) try(a, b *term) bool {
	s := in.snapshot()
	if in.unify(a, b) {
		return true
	}
	in.rollback(s)
	return false
}

func isIntCon(t *term) bool   { return t.k == tCon && isIntDef(t.def) }
func isFloatCon(t *term) bool { return t.k == tCon && isFloatDef(t.def) }

func (in *inferer) unify(a, b *term) bool {
	a, b = find(a), find(b)
	if a == b {
		return true
	}
	if a.k == tErr || b.k == tErr {
		// `let body: Pin<&mut dyn Future<Output = u64>> = body;` (tokio::main):
		// the async block's output is the trait object's Output.
		if a.futureOut != nil && b.futureOut != nil {
			in.unify(a.futureOut, b.futureOut)
		}
		// An opaque trait object (lowering only) binds a plain variable, so
		// `rc.downcast()` (Result<Rc<U>, Rc<T>>, T the `dyn Any`) exports.
		if v, o := a, b; v.k == tVar || o.k == tVar {
			if o.k == tVar {
				v, o = o, v
			}
			if v.lit == litNone && o.k == tErr {
				if _, opaque := o.id.(*Ty); opaque || o.dynTr != nil {
					return in.bindVar(v, o)
				}
			}
		}
		// Two opaque `impl Tr<A..>` values of one trait: the arguments agree.
		if a.dynTr != nil && a.dynTr == b.dynTr && len(a.dynArgs) == len(b.dynArgs) {
			for i := range a.dynArgs {
				in.try(a.dynArgs[i], b.dynArgs[i])
			}
		}
		return true
	}
	if a.k == tVar {
		return in.bindVar(a, b)
	}
	if b.k == tVar {
		return in.bindVar(b, a)
	}
	if a.k == tNever || b.k == tNever {
		return true
	}
	if a.k != b.k {
		if (a.k == tFn && isFnBound(a.id) && b.k == tParam) || (b.k == tFn && isFnBound(b.id) && a.k == tParam) {
			return true
		}
		return false
	}
	switch a.k {
	case tCon:
		if a.def != b.def {
			return false
		}
		for i := 0; i < len(a.args) && i < len(b.args); i++ {
			if !in.unify(a.args[i], b.args[i]) {
				return false
			}
		}
		return true
	case tRef, tPtr:
		return a.mut == b.mut && in.unify(a.args[0], b.args[0])
	case tArray:
		if a.lenParam != "" && b.lenParam != "" && a.lenParam != b.lenParam {
			return false
		}
		if (a.lenParam != "" && b.n >= 0) || (b.lenParam != "" && a.n >= 0) {
			return false
		}
		if a.n >= 0 && b.n >= 0 && a.n != b.n {
			return false
		}
		// Resolve a const-generic array length variable when matched against
		// a known length or another length variable.
		if a.lenVar != nil && (b.n >= 0 || b.lenParam != "") {
			in.try(a.lenVar, lenValT(b))
		}
		if b.lenVar != nil && (a.n >= 0 || a.lenParam != "") {
			in.try(b.lenVar, lenValT(a))
		}
		if a.lenVar != nil && b.lenVar != nil {
			in.try(a.lenVar, b.lenVar)
		}
		return in.unify(a.args[0], b.args[0])
	case tSlice:
		return in.unify(a.args[0], b.args[0])
	case tTuple:
		if len(a.args) != len(b.args) {
			return false
		}
		for i := range a.args {
			if !in.unify(a.args[i], b.args[i]) {
				return false
			}
		}
		return true
	case tFn:
		// Two different fn items (or constructors) are different types;
		// they meet as fn pointers only at a join (see join). Closures and
		// fn pointers meet when their shapes agree.
		if isFnItem(a.id) && isFnItem(b.id) && a.id != b.id {
			return false
		}
		if a.hasFnMeta && b.hasFnMeta && (a.abi != b.abi || a.unsafeFn != b.unsafeFn) {
			return false
		}
		if len(a.args) == len(b.args) {
			for i := range a.args {
				in.try(a.args[i], b.args[i])
			}
		}
		return true
	case tParam:
		return a.name == b.name
	}
	return true
}

// isFnItem reports whether id (of a tFn term) is a fn item: a function or
// a tuple-struct or tuple-variant constructor.
func isFnItem(id any) bool {
	switch id.(type) {
	case *FnDef, *VariantDef, *TypeDef:
		return true
	}
	return false
}

func (in *inferer) bindVar(v, t *term) bool {
	if t.k == tVar {
		if v.lit != litNone && t.lit != litNone && v.lit != t.lit {
			return false
		}
		if t.lit == litNone {
			in.bind(t, v) // keep the literal kind of v
		} else {
			in.bind(v, t)
		}
		return true
	}
	switch v.lit {
	case litInt:
		if !isIntCon(t) && t.k != tNever {
			return false
		}
	case litFloat:
		if !isFloatCon(t) && t.k != tNever {
			return false
		}
	}
	if in.occurs(v, t) {
		if t.k != tRef {
			in.occursT = t
			in.bind(v, errT)
		}
		return true // recursive: poison variable rather than cascade
	}
	in.bind(v, t)
	return true
}

func (in *inferer) occurs(v, t *term) bool {
	t = find(t)
	if t == v {
		return true
	}
	for _, a := range t.args {
		if in.occurs(v, a) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Coercion and joins

// smartPtr reports std pointer types that unsize (`Box<[T; N]>` to
// `Box<[T]>`, `Rc<T>` to `Rc<dyn Tr>`).
// (Matched by name: a user type of the same name is only judged less.)
func smartPtr(t *term) bool {
	if t.k != tCon {
		return false
	}
	switch t.def.Name {
	case "Box", "Rc", "Arc", "Pin", "Weak":
		return true
	}
	return false
}

// rigid reports a resolved type whose top constructor no coercion changes.
func rigid(t *term) bool {
	switch t.k {
	case tCon:
		return !smartPtr(t)
	case tTuple, tArray, tSlice, tParam:
		return true
	case tVar:
		return t.lit != litNone && t.link == nil
	}
	return false
}

// derefTo reports whether a reference to from may deref-coerce to some
// other type (a Deref impl, a smart pointer, an array unsizing, `&&T`).
func (in *inferer) derefTo(from *term) bool {
	from = find(from)
	switch from.k {
	case tRef, tArray, tVar, tErr, tParam:
		return true
	case tCon:
		if isIntDef(from.def) || isFloatDef(from.def) || from.def == boolDef || from.def == charDef || from.def == strDef {
			return false
		}
		if from.def.Kind == TDNative {
			switch from.def.Name {
			case "HashMap", "HashSet", "BTreeMap", "BTreeSet", "VecDeque", "BinaryHeap", "LinkedList":
				return false // these std collections do not implement Deref
			}
		}
		if from.def.Mod == nil || from.def.Kind == TDNative || from.def == stringDef || from.def == vecDef || from.def == boxDef {
			return true
		}
		if !in.ck.ownCrate(from.def.Mod.Crate) {
			return true // std types gorust may not model fully
		}
		return in.ck.hasDeref(from.def)
	}
	return false
}

// fnBoundTag marks a `tFn` term produced from an `Fn`/`FnMut`/`FnOnce`/
// `AsyncFn` trait bound (as opposed to a `fn(...)` pointer type, where a
// mismatch is E0308 rather than E0631).
type fnBoundTag struct {
	conflict bool // multiple Fn bounds on the same param have incompatible arg types
}

func isFnBound(id any) bool {
	_, ok := id.(fnBoundTag)
	return ok
}

// coerceArg checks an argument expression `arg` (with inferred type `found`)
// against a callee parameter `exp`. When `exp` is an `Fn`-family trait bound
// (`fnBoundTag`), parameter-type clashes are reported as E0631 (at `callPos`
// for inline closure literals, or `startPos(arg)` for named functions/locals).
func (in *inferer) coerceArg(found, exp *term, arg syntax.Expr, callPos syntax.Pos) {
	if found == nil || exp == nil {
		return
	}
	f, e := find(found), find(exp)
	if bt, isBound := e.id.(fnBoundTag); isBound && e.k == tFn {
		errPos := startPos(arg)
		_, isInlineCl := unparenExpr(arg).(*syntax.ClosureExpr)
		if isInlineCl && callPos.Line > 0 {
			errPos = callPos
		}
		if bt.conflict {
			if errPos.Line > 0 {
				in.report(errPos, "E0631", "type mismatch in closure arguments")
			}
			return
		}
		if f.k == tFn && len(f.args) == len(e.args) {
			reported := false
			for i := 0; i < len(e.args)-1; i++ {
				if !in.try(f.args[i], e.args[i]) && !reported && fnArgClash(e.args[i], f.args[i], 0) {
					msg := "type mismatch in function arguments"
					if _, isCl := f.id.(*syntax.ClosureExpr); isCl {
						msg = "type mismatch in closure arguments"
					}
					if errPos.Line > 0 {
						in.report(errPos, "E0631", "%s", msg)
					}
					reported = true
				}
			}
			// Also unify return type softly as before.
			in.try(f.args[len(f.args)-1], e.args[len(e.args)-1])
			return
		}
	}
	in.coerce(found, exp, startPos(arg))
}

// fnArgClash reports whether expected `Fn`-bound parameter type `want` and
// actual closure/function parameter type `got` certainly cannot match.
func fnArgClash(want, got *term, depth int) bool {
	if want == nil || got == nil || depth > 8 {
		return false
	}
	a, b := find(want), find(got)
	if a == b || a.k == tErr || b.k == tErr || a.k == tNever || b.k == tNever {
		return false
	}
	if a.k == tVar {
		if a.lit == litInt && b.k != tVar {
			return b.k != tCon || !isIntDef(b.def)
		}
		if a.lit == litFloat && b.k != tVar {
			return b.k != tCon || !isFloatDef(b.def)
		}
		return false
	}
	if b.k == tVar {
		return fnArgClash(b, a, depth+1)
	}
	if a.k == tParam || b.k == tParam {
		if a.k == tParam && b.k == tParam {
			return a.name != b.name
		}
		// An abstract type parameter `T` does not match a concrete ref/tuple/nominal type.
		other := a
		if a.k == tParam {
			other = b
		}
		return other.k == tRef || other.k == tPtr || other.k == tTuple || other.k == tArray || other.k == tSlice || other.k == tCon
	}
	if a.k != b.k {
		return true
	}
	switch a.k {
	case tRef, tPtr:
		return a.mut != b.mut || (len(a.args) == 1 && len(b.args) == 1 && fnArgClash(a.args[0], b.args[0], depth+1))
	case tSlice:
		return len(a.args) == 1 && len(b.args) == 1 && fnArgClash(a.args[0], b.args[0], depth+1)
	case tArray:
		if a.n >= 0 && b.n >= 0 && a.n != b.n {
			return true
		}
		return len(a.args) == 1 && len(b.args) == 1 && fnArgClash(a.args[0], b.args[0], depth+1)
	case tCon:
		if a.def != b.def {
			return true
		}
		for i := 0; i < len(a.args) && i < len(b.args); i++ {
			if fnArgClash(a.args[i], b.args[i], depth+1) {
				return true
			}
		}
	case tTuple:
		if len(a.args) != len(b.args) {
			return true
		}
		for i := range a.args {
			if fnArgClash(a.args[i], b.args[i], depth+1) {
				return true
			}
		}
	}
	return false
}

// coerce checks found against expected at a coercion site, reporting
// E0308 at pos when no coercion could reconcile them.
func (in *inferer) coerce(found, expected *term, pos syntax.Pos) {
	f, e := find(found), find(expected)
	switch {
	case f.k == tNever || f.k == tErr || e.k == tErr:
		return
	case e.k == tNever:
		// `!` coerces to any type, never the reverse.
		if rigid(f) || f.k == tRef || f.k == tPtr || f.k == tFn || smartPtr(f) {
			in.mismatch(pos, e, f)
		}
		return
	case e.k == tRef && f.k == tRef:
		if e.mut && !f.mut {
			in.mismatch(pos, e, f)
			return
		}
		fa, ea := find(f.args[0]), find(e.args[0])
		// A fn item coerces to a fn pointer, NOT `&fn_item` to `&fn(...)`.
		if fa.k == tFn && isFnItem(fa.id) && ea.k == tFn && ea.id == nil {
			in.mismatch(pos, e, f)
			return
		}
		// `&Vec<X>` / `&[X; N]` to `&[Y]`: the deref / unsizing target is
		// certain, so X is Y (`vec![(1, "a")]` passed as `&[(u32, V)]`).
		if ea.k == tSlice && len(ea.args) == 1 && len(fa.args) == 1 && (fa.k == tArray || fa.k == tCon && fa.def == vecDef) {
			if in.try(fa.args[0], ea.args[0]) {
				return
			}
		}
		if !in.try(f.args[0], e.args[0]) && !in.derefTo(f.args[0]) && !in.unsizes(f.args[0], e.args[0], 0) {
			if rigid(find(e.args[0])) && rigid(find(f.args[0])) {
				in.mismatch(pos, e, f)
			}
		}
		return
	case e.k == tPtr && (f.k == tRef || f.k == tPtr):
		// `&T` / `&mut T` / `*mut T` coerce to `*const T`; only the
		// pointee and mutability may not change (arrays may unsize).
		if e.mut && !f.mut {
			in.mismatch(pos, e, f)
			return
		}
		if !in.try(f.args[0], e.args[0]) && !in.unsizes(f.args[0], e.args[0], 0) && rigid(find(e.args[0])) && rigid(find(f.args[0])) {
			in.mismatch(pos, e, f)
		}
		return
	case e.k == tPtr:
		if rigid(f) || f.k == tFn || smartPtr(f) {
			in.mismatch(pos, e, f)
		}
		return
	case e.k == tFn && f.k == tFn:
		if isFnItem(e.id) && isFnItem(f.id) && e.id != f.id {
			// A fn item does not coerce to a different fn item.
			in.report(pos, "E0308", "mismatched types: expected fn item, found a different fn item")
			return
		}
		if isFnBound(e.id) || isFnBound(f.id) {
			in.try(f, e)
			return
		}
		if e.id == nil {
			// Coercing a closure, fn item, or fn ptr to a `fn(...)` pointer.
			if f.hasFnMeta && e.hasFnMeta {
				if f.abi != e.abi || (f.unsafeFn && !e.unsafeFn) {
					in.mismatch(pos, e, f)
					return
				}
			}
			if len(f.args) != len(e.args) {
				in.mismatch(pos, e, f)
				return
			}
			for i := range e.args {
				if !in.try(f.args[i], e.args[i]) && fnArgClash(e.args[i], f.args[i], 0) {
					in.mismatch(pos, e, f)
					return
				}
			}
			return
		}
		in.try(f, e)
		return
	case f.k == tFn && f.id != nil && !isFnBound(f.id) && e.k == tParam:
		// A closure or fn item is not the caller's type (a term without
		// an id, or tagged fnBoundTag, may be a variable shaped by an Fn bound).
		in.mismatch(pos, e, f)
		return
	case f.k == tFn:
		// A closure, fn item, or fn ptr does not coerce to a concrete non-fn type.
		if !isFnBound(f.id) && (e.k != tParam && (rigid(e) || e.k == tRef || e.k == tPtr || smartPtr(e))) {
			in.mismatch(pos, e, f)
			return
		}
		in.occursT = nil
		in.try(f, e)
		if in.occursT != nil && pos.Line > 0 {
			in.report(pos, "E0275", "overflow assigning `%s` to `_`", termString(in.occursT))
			in.occursT = nil
		}
		return
	case e.k == tFn:
		if e.id == nil && (rigid(f) || f.k == tRef || f.k == tPtr || smartPtr(f)) {
			in.mismatch(pos, e, f)
			return
		}
		in.occursT = nil
		in.try(f, e)
		if in.occursT != nil && pos.Line > 0 {
			in.report(pos, "E0275", "overflow assigning `%s` to `_`", termString(in.occursT))
			in.occursT = nil
		}
		return
	case smartPtr(e) || smartPtr(f):
		in.occursT = nil
		if in.try(f, e) {
			if in.occursT != nil && pos.Line > 0 {
				in.report(pos, "E0275", "overflow assigning `%s` to `_`", termString(in.occursT))
				in.occursT = nil
			}
			return
		}
		if in.occursT != nil && pos.Line > 0 {
			in.report(pos, "E0275", "overflow assigning `%s` to `_`", termString(in.occursT))
			in.occursT = nil
			return
		}
		if smartPtr(e) && smartPtr(f) && e.def == f.def && in.unsizes(f, e, 0) {
			return
		}
		if (rigid(f) || f.k == tRef || f.k == tPtr || smartPtr(f)) && (rigid(e) || e.k == tRef || e.k == tPtr || smartPtr(e)) {
			in.mismatch(pos, e, f)
		}
		return
	}
	in.occursT = nil
	ok := in.try(f, e)
	if in.occursT != nil && pos.Line > 0 {
		in.report(pos, "E0275", "overflow assigning `%s` to `_`", termString(in.occursT))
		in.occursT = nil
		return
	}
	if !ok && (rigid(f) || f.k == tRef) && (rigid(e) || e.k == tRef) {
		in.mismatch(pos, e, f)
	}
}

// unsizes reports whether from may unsize to to (CoerceUnsized): an
// array to a slice, a concrete type to an unmodelled trait object, or a
// struct whose differing type parameter appears only in its last field
// and itself unsizes (`Foo<[T; N]>` to `Foo<[T]>`).
func (in *inferer) unsizes(from, to *term, depth int) bool {
	if depth > 8 {
		return true
	}
	f, t := find(from), find(to)
	if f == t || f.k == tErr || t.k == tErr || (f.k == tVar && f.lit == litNone) || (t.k == tVar && t.lit == litNone) {
		return true
	}
	switch {
	case f.k == tArray && t.k == tSlice:
		return len(f.args) == 1 && len(t.args) == 1 && !termsCertainlyClash(f.args[0], t.args[0], 0)
	case f.k == tRef && t.k == tRef:
		return (!t.mut || f.mut) && len(f.args) == 1 && len(t.args) == 1 && in.unsizes(f.args[0], t.args[0], depth+1)
	case f.k == tPtr && t.k == tPtr:
		return (!t.mut || f.mut) && len(f.args) == 1 && len(t.args) == 1 && in.unsizes(f.args[0], t.args[0], depth+1)
	case f.k == tCon && t.k == tCon && f.def == t.def:
		if smartPtr(f) || dstWrapper(f) {
			for i := 0; i < len(f.args) && i < len(t.args); i++ {
				if !in.unsizes(f.args[i], t.args[i], depth+1) {
					return false
				}
			}
			return true
		}
		d := f.def
		if d.Kind != TDStruct || len(d.Fields) == 0 || len(d.Generics) == 0 {
			return false
		}
		// Every generic parameter whose argument differs must appear in
		// the last field, NOT in any earlier field, and must itself unsize
		// (unless the last field uses an associated type projection).
		lastTy := d.Fields[len(d.Fields)-1].Type
		isParam := func(n string) bool {
			for _, g := range d.Generics {
				if g == n {
					return true
				}
			}
			return false
		}
		lastHasProj := hasProjection(lastTy, isParam)
		diff := false
		for i := 0; i < len(f.args) && i < len(t.args) && i < len(d.Generics); i++ {
			if !termsCertainlyClash(f.args[i], t.args[i], 0) {
				continue
			}
			diff = true
			g := d.Generics[i]
			if !typeMentionsIdent(lastTy, g) {
				return false
			}
			for j := 0; j < len(d.Fields)-1; j++ {
				if typeMentionsIdent(d.Fields[j].Type, g) {
					return false
				}
			}
			if !lastHasProj && !in.unsizes(f.args[i], t.args[i], depth+1) {
				return false
			}
		}
		return diff
	}
	return false
}

func typeMentionsIdent(ty syntax.Type, name string) bool {
	found := false
	visitSyntax(ty, func(n any) bool {
		if p, ok := n.(*syntax.PathType); ok && p.Path != nil && len(p.Path.Segments) > 0 && p.Path.Segments[0].Name == name {
			found = true
		}
		return !found
	})
	return found
}

// join is the type of a branch with type b where an earlier branch has a
// (if/else, match arms). rustc reports a clash at the later branch.
func (in *inferer) join(a, b *term, pos syntax.Pos, what string) *term {
	x, y := find(a), find(b)
	switch {
	case x.k == tNever:
		return b
	case y.k == tNever:
		return a
	case x.k == tErr || y.k == tErr:
		return errT
	case x.k == tFn && y.k == tFn && isFnItem(x.id) && isFnItem(y.id) && x.id != y.id && len(x.args) == len(y.args):
		// Distinct fn items in branches coerce to a common fn pointer.
		for i := range x.args {
			in.try(x.args[i], y.args[i])
		}
		return &term{k: tFn, args: x.args}
	}
	if in.try(x, y) {
		return a
	}
	if rigid(x) && rigid(y) {
		in.report(pos, "E0308", "%s have incompatible types: expected `%s`, found `%s`", what, termString(x), termString(y))
	}
	return errT
}

func (in *inferer) mismatch(pos syntax.Pos, expected, found *term) {
	in.report(pos, "E0308", "mismatched types: expected `%s`, found `%s`", termString(expected), termString(found))
}

// report records an error unless the checker already reported one at pos.
func (in *inferer) report(pos syntax.Pos, code, format string, args ...any) {
	if pos.Line == 0 {
		return
	}
	if in.buffer != nil {
		// Inference running before the checker: reported once the
		// checker has walked the body (see finishInfer).
		*in.buffer = append(*in.buffer, CheckError{Pos: pos, Code: code, Msg: fmt.Sprintf(format, args...)})
		return
	}
	for _, e := range in.ck.errs {
		if e.Pos == pos {
			return
		}
	}
	in.ck.errorf(pos, code, format, args...)
}

// toTy converts a fully resolved term to a checker type, or nil when any
// part is unresolved, erroneous, a fn item or closure, or `!`.
func toTy(t *term, depth int) *Ty { return toTyOpt(t, depth, false) }

// toTyLowering is toTy for lowering only (InferBody): an array whose length
// is a const parameter (`[i32; N]`) exports as Len -1 with Name N, which
// lowering binds per instantiation.
func toTyLowering(t *term) *Ty { return toTyOpt(t, 0, true) }

// toTyPartial is toTy for lowering's fn item results: a nominal, reference
// or tuple type whose parts are partly open keeps its known parts, the open
// ones TyInfer (digit1's `Result<<Input as Stream>::Slice, Error>` exports
// Error while the projection stays open). nil when nothing is known.
func toTyPartial(t *term, depth int) *Ty {
	t = find(t)
	if r := toTy(t, depth); r != nil {
		return r
	}
	if depth > 16 {
		return nil
	}
	var d *TypeDef
	switch t.k {
	case tErr:
		// An opaque `impl Tr<A..>` result (take_while's `impl Parser<Input,
		// ..>`): its trait arguments, partly open.
		if t.dynTr == nil {
			return nil
		}
		r := &Ty{K: TyDyn, Traits: []*TraitDef{t.dynTr}}
		known := false
		for _, a := range t.dynArgs {
			x := toTyPartial(a, depth+1)
			if x != nil {
				known = true
			} else {
				x = &Ty{K: TyInfer}
			}
			r.TraitArgs = append(r.TraitArgs, x)
		}
		if !known {
			return nil
		}
		return r
	case tCon:
		if t.def == nil || t.hasConst {
			return nil
		}
		d = t.def
	case tRef:
		d = refDef
	case tPtr:
		d = ptrDef
	case tTuple:
		d = tupleDef
	case tSlice:
		d = sliceDef
	default:
		return nil
	}
	known := false
	args := make([]*Ty, len(t.args))
	for i, a := range t.args {
		if args[i] = toTyPartial(a, depth+1); args[i] != nil {
			known = true
		} else {
			args[i] = &Ty{K: TyInfer}
		}
	}
	if !known {
		return nil
	}
	r := defTy(d, args...)
	r.Mut = t.mut
	return r
}

func toTyOpt(t *term, depth int, paramLen bool) *Ty {
	t = find(t)
	if depth > 16 {
		return nil
	}
	args := func() ([]*Ty, bool) {
		out := make([]*Ty, len(t.args))
		for i, x := range t.args {
			if out[i] = toTyOpt(x, depth+1, paramLen); out[i] == nil {
				return nil, false
			}
		}
		return out, true
	}
	switch t.k {
	case tVar:
		// An unresolved literal variable: the checker's untyped literal
		// types accept any integer (float) type.
		switch t.lit {
		case litInt:
			return defTy(litIntDef)
		case litFloat:
			return defTy(litFloatDef)
		}
		return nil
	case tErr:
		// An opaque trait object (see fromTyOpt): its type, for lowering.
		if d, ok := t.id.(*Ty); ok {
			return d
		}
		return nil
	case tParam:
		return &Ty{K: TyParam, Name: t.name}
	case tRef, tPtr, tSlice, tArray, tTuple, tCon:
		a, ok := args()
		if !ok {
			return nil
		}
		switch t.k {
		case tRef, tPtr:
			d := refDef
			if t.k == tPtr {
				d = ptrDef
			}
			r := defTy(d, a...)
			r.Mut = t.mut
			return r
		case tSlice:
			return defTy(sliceDef, a...)
		case tArray:
			if t.n < 0 {
				if paramLen && t.lenVar != nil {
					if v := find(t.lenVar); v.hasConst {
						r := defTy(arrayDef, a...)
						r.Len = v.constVal
						return r
					}
				}
				if !paramLen || t.lenParam == "" {
					return nil
				}
				r := defTy(arrayDef, a...)
				r.Len, r.Name = -1, t.lenParam
				return r
			}
			r := defTy(arrayDef, a...)
			r.Len = t.n
			return r
		case tTuple:
			return defTy(tupleDef, a...)
		}
		if t.def == nil {
			return nil
		}
		if t.hasConst {
			// A const generic argument's value is no type: lowering only.
			if !paramLen {
				return nil
			}
			v := usizeV(t.constVal)
			return &Ty{K: TyDef, Def: t.def, Const: &v}
		}
		return defTy(t.def, a...)
	}
	return nil
}

func termString(t *term) string {
	t = find(t)
	join := func(ts []*term) string {
		parts := make([]string, len(ts))
		for i, a := range ts {
			parts[i] = termString(a)
		}
		return strings.Join(parts, ", ")
	}
	switch t.k {
	case tVar:
		switch t.lit {
		case litInt:
			return "{integer}"
		case litFloat:
			return "{float}"
		}
		return "_"
	case tCon:
		if len(t.args) == 0 {
			return t.def.Name
		}
		return t.def.Name + "<" + join(t.args) + ">"
	case tRef:
		if t.mut {
			return "&mut " + termString(t.args[0])
		}
		return "&" + termString(t.args[0])
	case tPtr:
		if t.mut {
			return "*mut " + termString(t.args[0])
		}
		return "*const " + termString(t.args[0])
	case tTuple:
		if len(t.args) == 1 {
			return "(" + termString(t.args[0]) + ",)"
		}
		return "(" + join(t.args) + ")"
	case tArray:
		if t.n >= 0 {
			return "[" + termString(t.args[0]) + "; " + strconv.Itoa(t.n) + "]"
		}
		return "[" + termString(t.args[0]) + "; _]"
	case tSlice:
		return "[" + termString(t.args[0]) + "]"
	case tFn:
		return "fn"
	case tNever:
		return "!"
	case tParam:
		return t.name
	}
	return "_"
}

// ---------------------------------------------------------------------------
// From checker types

// fromTy converts a checker type; generic parameters named in sub become
// those terms, other parameters rigid ones.
func (in *inferer) fromTy(t *Ty, sub map[string]*term) *term {
	return in.fromTyOpt(t, sub, true)
}

func (in *inferer) fromTyNoDefaults(t *Ty, sub map[string]*term) *term {
	return in.fromTyOpt(t, sub, false)
}

func (in *inferer) fromTyOpt(t *Ty, sub map[string]*term, useDefaults bool) *term {
	if t == nil {
		return errT
	}
	switch t.K {
	case TyInfer:
		return newVar(litNone)
	case TyNever:
		return &term{k: tNever}
	case TyParam:
		if s, ok := sub[t.Name]; ok {
			return s
		}
		if s, ok := in.sub[t.Name]; ok {
			return s
		}
		return errT
	case TyDef:
	case TyDyn:
		// For lowering (InferBody, allCrates), `dyn Any` stays an error term
		// to inference (it unifies with anything, as before) but remembers
		// its type, so a binding fixed through it (`*mut Box<dyn Any>`)
		// exports a type. `gorust check` keeps the plain error term: its
		// checks treat such locals as unknown. Only plain trait lists: trait
		// arguments may name generic parameters.
		if in.ck.allCrates && len(t.TraitArgs) == 0 && len(t.Assoc) == 0 {
			return &term{k: tErr, id: t}
		}
		if in.ck.allCrates && len(t.Traits) == 1 && t.Traits[0] != nil && t.Traits[0].Mod != nil && in.ck.ownCrate(t.Traits[0].Mod.Crate) && len(t.TraitArgs) > 0 {
			o := &term{k: tErr, dynTr: t.Traits[0]}
			for _, a := range t.TraitArgs {
				o.dynArgs = append(o.dynArgs, in.fromTyOpt(a, sub, useDefaults))
			}
			return o
		}
		if len(t.Traits) == 1 && t.Traits[0] != nil && t.Traits[0].Name == "Future" && t.Traits[0].Mod != nil && t.Traits[0].Mod.Crate == in.ck.in.g.std {
			if out := t.Assoc["Output"]; out != nil {
				return &term{k: tErr, futureOut: in.fromTy(out, sub)}
			}
		}
		return errT
	default:
		return errT
	}
	conv := func(i int) *term { return in.fromTyOpt(t.arg(i), sub, true) }
	switch t.Def {
	case nil, closureDef, fnItemDef, futureDef:
		return errT
	case litIntDef:
		return newVar(litInt)
	case litFloatDef:
		return newVar(litFloat)
	case refDef:
		return refT(conv(0), t.Mut)
	case ptrDef:
		return &term{k: tPtr, args: []*term{conv(0)}, mut: t.Mut}
	case tupleDef:
		args := make([]*term, len(t.Args))
		for i := range t.Args {
			args[i] = conv(i)
		}
		return &term{k: tTuple, args: args}
	case arrayDef:
		r := &term{k: tArray, args: []*term{conv(0)}, n: t.Len}
		// `[u8; N]` instantiated with N a const generic variable (a struct's
		// default `T = [u8; N]`, an impl's `-> [u8; N]`): a later known length
		// fixes N.
		if t.Len < 0 && t.Name != "" && in.ck.allCrates {
			if v, ok := sub[t.Name]; ok {
				if fv := find(v); fv.k == tVar && fv.constGen {
					r.lenVar = v
				}
			}
		}
		return r
	case sliceDef:
		return &term{k: tSlice, args: []*term{conv(0)}}
	case fnPtrDef:
		args := make([]*term, 0, len(t.Args)+1)
		for i := range t.Args {
			args = append(args, conv(i))
		}
		return &term{k: tFn, args: append(args, in.fromTy(t.Assoc["Output"], sub))}
	}
	if t.Const != nil {
		return errT
	}
	args := make([]*term, 0, len(t.Def.Generics))
	for i := range t.Args {
		args = append(args, conv(i))
	}
	for len(args) < len(t.Def.Generics) {
		if useDefaults {
			if dt := in.defaultGenericArg(t.Def, len(args), args); dt != nil {
				args = append(args, dt)
				continue
			}
		}
		args = append(args, newVar(litNone))
	}
	return con(t.Def, args...)
}

// fresh returns a substitution binding each name to a new variable (an
// instantiated generic parameter: the only kind of variable whose staying
// unresolved is reported as E0282).
func fresh(names []string) map[string]*term {
	sub := make(map[string]*term, len(names))
	for _, n := range names {
		sub[n] = &term{k: tVar, gen: true}
	}
	return sub
}

// instance returns a new instance of def's type with fresh arguments.
func instance(def *TypeDef) (*term, map[string]*term) {
	sub := fresh(def.Generics)
	if def != nil {
		var gp []syntax.GenericParam
		switch it := def.Item.(type) {
		case *syntax.StructItem:
			gp = it.Generics.Params
		case *syntax.EnumItem:
			gp = it.Generics.Params
		}
		for _, p := range gp {
			if p.Kind == syntax.ConstParam {
				if v, ok := sub[p.Name]; ok {
					v.constGen = true
				}
			}
		}
	}
	args := make([]*term, len(def.Generics))
	for i, g := range def.Generics {
		args[i] = sub[g]
	}
	return con(def, args...), sub
}

// fieldTerm returns the type of field f of def under sub (def's generics).
func (in *inferer) fieldTerm(def *TypeDef, f *FieldDef, sub map[string]*term) *term {
	var t *Ty
	in.ck.quiet(func() {
		env := map[string]*Ty{}
		for _, g := range def.Generics {
			env[g] = nil
		}
		isParam := func(n string) bool {
			_, ok := env[n]
			return ok || n == "Self"
		}
		if !hasProjection(f.Type, isParam) {
			t = in.ck.in.resolveTyIn(f.Type, def.Mod, env, nil)
		}
	})
	tTerm := in.fromTy(t, sub)
	if f.Type != nil {
		in.attachFieldLenVar(f.Type, tTerm, sub)
	}
	return tTerm
}

// fnInstance returns a new instance of the signature of fd: its own
// generics and its impl's bound to fresh variables (or turbofish
// arguments), and the substitution used.
func (in *inferer) fnInstance(fd *FnDef, turbo *syntax.GenericArgs) (params []*term, ret *term, sub map[string]*term, ok bool) {
	ps, r, ok := in.ck.sigTypes(fd, nil)
	if !ok {
		return nil, nil, nil, false
	}
	var names []string
	if fd.Impl != nil {
		names = append(names, fd.Impl.Params...)
	}
	var own []string
	for _, p := range fd.Item.Sig.Generics.Params {
		if p.Kind != syntax.LifetimeParam {
			own = append(own, p.Name)
		}
	}
	sub = fresh(append(names, own...))
	// For lowering, the impl's const params (`impl<const N: usize> Foo<N>`)
	// are const generic variables too, so `[u8; N]` in the self type or
	// signature tracks them (a later `== [0; 4]` fixes N).
	if in.ck.allCrates && fd.Impl != nil && fd.Impl.Item != nil {
		for _, gp := range fd.Impl.Item.Generics.Params {
			if gp.Kind == syntax.ConstParam {
				if v, ok := sub[gp.Name]; ok {
					v.constGen = true
				}
			}
		}
	}
	if turbo != nil && !turbo.Paren && suppliedArgs(turbo) == len(own) { // a wrong count is E0107; rustc binds nothing then
		k := 0
		for _, a := range turbo.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			if k < len(own) {
				if a.Type != nil {
					in.unify(sub[own[k]], in.fromTy(in.ck.resolve(a.Type), nil))
				} else if a.Const != nil {
					if _, isUnder := unparenExpr(a.Const).(*syntax.UnderscoreExpr); !isUnder {
						ct := con(intDefs[Usize])
						if l, isLit := unparenExpr(a.Const).(*syntax.LitExpr); isLit && l.Kind == syntax.LitInt && l.UOK {
							ct = constValT(int(l.U))
						}
						in.unify(sub[own[k]], ct)
					}
				}
			}
			k++
		}
	}
	for _, p := range ps {
		params = append(params, in.fromTy(p, sub))
	}
	// A generic parameter bounded by Fn(A) -> R, and an `impl Fn(A) -> R`
	// parameter, have the shape of that fn: closures passed for them are
	// typed from it, as rustc deduces closure signatures from bounds.
	sig := &fd.Item.Sig
	for _, gp := range sig.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			if ft := in.fnBound(gp.Bounds, fd, sub); ft != nil {
				in.try(sub[gp.Name], ft)
			}
		}
	}
	for _, gp := range sig.Generics.Params {
		if gp.Kind == syntax.TypeParam && traitBounded(gp.Bounds) {
			sub[gp.Name].bounded = true
		} else if gp.Kind == syntax.ConstParam {
			if v, ok := sub[gp.Name]; ok {
				v.constGen = true
			}
		}
	}
	if fd.Impl != nil && fd.Impl.Item != nil {
		for _, gp := range fd.Impl.Item.Generics.Params {
			if gp.Kind == syntax.ConstParam {
				if v, ok := sub[gp.Name]; ok {
					v.constGen = true
				}
			}
		}
	}
	for _, w := range sig.Generics.Where {
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && traitBounded(w.Bounds) {
			if v, ok := sub[pt.Path.Segments[0].Name]; ok && v.k == tVar {
				v.bounded = true
			}
		}
	}
	for _, w := range sig.Generics.Where {
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
			if v, ok := sub[pt.Path.Segments[0].Name]; ok {
				if ft := in.fnBound(w.Bounds, fd, sub); ft != nil {
					in.try(v, ft)
				}
			}
		}
	}
	off := len(params) - len(sig.Params)
	for i, p := range sig.Params {
		if off+i >= 0 && off+i < len(params) {
			if it, ok := p.Type.(*syntax.ImplTraitType); ok {
				if ft := in.fnBound(it.Bounds, fd, sub); ft != nil {
					params[off+i] = ft
				} else if find(params[off+i]).k == tErr && boundsHaveTypeArgs(it.Bounds) {
					// The argument's own type, so a bound with type arguments
					// (an obligation, see boundObligations) can be selected on it.
					params[off+i] = newVar(litNone)
				}
			} else if len(names) == 0 && len(own) == 0 && inferTypeHasFnPtr(p.Type) {
				params[off+i] = in.resolveTerm(p.Type)
			}
		}
	}
	ret = in.fromTy(r, sub)
	// Attach const-generic length variable on array return types like
	// `[u8; N]` or `&mut [T; N]` for own return-only const params of fd
	// so unconstrained return lengths report E0284 unless constrained by exp.
	if sig.Ret != nil {
		in.attachRetLenVar(sig, sig.Ret, ret, sub)
	}
	// For lowering the value keeps its `impl Tr<A..>` term: its arguments
	// tie it to its uses (winnow's `(opt("#"), ws())` shares ws's E).
	if _, opaque := sig.Ret.(*syntax.ImplTraitType); opaque && len(names) == 0 && len(own) == 0 && sig != in.sig && !in.ck.allCrates {
		// The opaque type of a non-generic function: one type, equal only
		// to itself (generic ones differ per instantiation: not judged;
		// within its defining function it is transparent).
		ret = &term{k: tParam, name: "impl Trait (opaque type of `" + fd.Name + "`)"}
	}
	return params, ret, sub, true
}

// traitBounded reports whether bs has a trait bound other than `?Sized`.
func traitBounded(bs []syntax.Bound) bool {
	for _, b := range bs {
		if b.Trait != nil && !b.Maybe {
			return true
		}
	}
	return false
}

// fnBound returns the fn type of the Fn, FnMut, FnOnce or AsyncFn* bound in
// bs (types resolved in fd's scope under sub), or nil. If bs contains multiple
// Fn bounds with conflicting parameter types, marks the tag with conflict=true.
func (in *inferer) fnBound(bs []syntax.Bound, fd *FnDef, sub map[string]*term) *term {
	var first *term
	for _, b := range bs {
		if b.Trait == nil || b.Async || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Args == nil || !last.Args.Paren {
			continue
		}
		isAsyncFn := false
		switch last.Name {
		case "Fn", "FnMut", "FnOnce":
		case "AsyncFn", "AsyncFnMut", "AsyncFnOnce":
			isAsyncFn = true
		default:
			continue
		}
		env := map[string]*Ty{}
		for n := range sub {
			env[n] = nil
		}
		res := func(t syntax.Type) *term {
			if t == nil {
				return unitT
			}
			var r *Ty
			in.ck.quiet(func() { r = in.ck.in.resolveTyIn(t, fd.Mod, env, nil) })
			return in.fromTy(r, sub)
		}
		args := make([]*term, 0, len(last.Args.Inputs)+1)
		for _, t := range last.Args.Inputs {
			args = append(args, res(t))
		}
		outT := res(last.Args.Output)
		if isAsyncFn {
			outT = errT
		}
		cur := &term{k: tFn, args: append(args, outT), id: fnBoundTag{}}
		if first == nil {
			first = cur
		} else if len(first.args) == len(cur.args) {
			for i := 0; i < len(first.args)-1; i++ {
				if fnArgClash(first.args[i], cur.args[i], 0) {
					first.id = fnBoundTag{conflict: true}
					break
				}
			}
		}
	}
	return first
}

// implSelf returns the self type of fd's impl under sub.
func (in *inferer) implSelf(fd *FnDef, sub map[string]*term) *term {
	if fd.Impl == nil || fd.Impl.SelfAST == nil {
		return errT
	}
	var t *Ty
	in.ck.quiet(func() {
		env := map[string]*Ty{}
		for _, p := range fd.Impl.Params {
			env[p] = nil
		}
		t = in.ck.in.resolveTyIn(fd.Impl.SelfAST, fd.Impl.Mod, env, nil)
	})
	return in.fromTy(t, sub)
}

func (in *inferer) resolve(t syntax.Type) *term {
	if t == nil {
		return errT
	}
	return in.resolveTerm(t)
}

// boundsHaveTypeArgs reports whether some bound names a trait with
// angle-bracketed type arguments (`impl IntoResettable<ValueRange>`).
func boundsHaveTypeArgs(bs []syntax.Bound) bool {
	for _, b := range bs {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		if ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args; ga != nil && !ga.Paren {
			for _, a := range ga.Args {
				if a.Type != nil && a.AssocName == "" {
					return true
				}
			}
		}
	}
	return false
}
