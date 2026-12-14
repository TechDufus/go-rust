package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// preInfer runs type inference over the body of a function with signature
// sig (generic parameters and the impl's self type are in scope) before
// the checker walks it: the checker takes the inferred types of bindings
// it cannot type itself (inferredLocals). Its reports are held until
// finishInfer.
func (ck *checker) preInfer(sig *syntax.FnSig, body *syntax.BlockExpr) *inferer {
	if body == nil || ck.declaresTypes(body) {
		return nil
	}
	in := &inferer{ck: ck, sub: map[string]*term{}, buffer: &[]CheckError{}, patTerms: map[*syntax.IdentPat]*term{}, exprTerms: map[syntax.Expr]*term{}, sig: sig}
	for _, g := range ck.generics {
		in.sub[g] = &term{k: tParam, name: g}
	}
	if ck.scopeTrait != nil && ck.selfTy == nil {
		in.sub["Self"] = &term{k: tParam, name: "Self"}
	}
	if sp := sig.SelfParam; sp != nil {
		st := in.fromTy(ck.selfTy, nil)
		if ck.scopeTrait != nil && ck.selfTy == nil {
			st = in.sub["Self"]
		}
		switch {
		case sp.Type != nil:
			st = in.resolve(sp.Type)
		case sp.Ref:
			st = refT(st, sp.Mut)
		}
		in.declare("self", 0, st)
	}
	for _, p := range sig.Params {
		in.pat(p.Pat, in.resolveParamType(p.Type), 0)
	}
	in.ret = unitT
	var declaredOpaque *term
	if sig.Ret != nil {
		in.ret = in.resolve(sig.Ret)
		if ck.allCrates && find(in.ret).k == tErr {
			// For lowering: digit1's `-> Result<<Input as Stream>::Slice,
			// Error>` still types the tail's Error (see holeProjections).
			isParam := func(n string) bool {
				_, ok := in.sub[n]
				return ok || n == "Self"
			}
			if h := holeProjections(sig.Ret, isParam); h != sig.Ret {
				if _, isHole := h.(*syntax.InferType); !isHole {
					in.ret = in.resolve(h)
				}
			}
		}
		if _, opaque := sig.Ret.(*syntax.ImplTraitType); opaque {
			// The hidden type: fixed by the first returned value, which
			// every later one must match.
			in.ret = newVar(litNone)
			if ck.allCrates {
				// For lowering: the declared `impl Tr<A..>` ties a
				// returned opaque value's arguments to A (winnow's
				// take_while returns `trace(..)`, whose E is its Error).
				isParam := func(n string) bool {
					_, ok := in.sub[n]
					return ok || n == "Self"
				}
				if d := find(in.resolve(holeProjections(sig.Ret, isParam))); d.dynTr != nil {
					declaredOpaque = d
				}
			}
		}
	}
	bodyExp := in.ret
	if isUnitTerm(in.ret) {
		bodyExp = unitT // a unit function's block-like tail is checked against `()`
	}
	t := in.blockExp(body, bodyExp)
	if n := len(body.Stmts); n > 0 {
		if es, ok := body.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi && !(isUnitTerm(in.ret) && blockLikeExpr(unparenExpr(es.Expr))) {
			// A block-like tail of a unit function is checked against `()`
			// by the checker, value by value (see markUnit).
			in.coerce(t, in.ret, startPos(es.Expr))
		}
	}
	if declaredOpaque != nil {
		in.try(declaredOpaque, in.ret)
		// A nominal value returned as `impl Tr<A..>` (winnow's
		// `take_while(..).void()` as an `impl ModalParser<..>`): its impl
		// of Tr ties A.
		if r := find(in.ret); (r.k == tCon || r.k == tTuple || r.k == tFn) && declaredOpaque.dynTr != nil {
			in.selectImpls([]*obligation{{self: r, tr: declaredOpaque.dynTr, args: declaredOpaque.dynArgs}})
		}
	}
	in.settleTryConvs()
	if ck.inferredLocals == nil {
		ck.inferredLocals = map[*syntax.IdentPat]*Ty{}
	}
	for p, pt := range in.patTerms {
		if ty := toTy(pt, 0); ty != nil {
			ck.inferredLocals[p] = ty
		} else if ck.allCrates {
			if ty := toTyLowering(pt); ty != nil {
				ck.inferredLocals[p] = ty
			}
		}
	}
	if ck.inferredExprs == nil {
		ck.inferredExprs = map[syntax.Expr]*Ty{}
	}
	ownMain := ck.mod != nil && ck.mod.Crate == ck.in.g.main
	if ownMain && ck.in.g.exprTypes == nil {
		ck.in.g.exprTypes = map[syntax.Expr]*Ty{}
	}
	for e, et := range in.exprTerms {
		if ty := toTy(et, 0); ty != nil {
			ck.inferredExprs[e] = ty
			if ownMain {
				ck.in.g.exprTypes[e] = ty
			}
		} else if ck.allCrates {
			// For lowering only (InferBody): a fn item's signature as a fn
			// pointer type, so `(p, eof)` instantiates the generic `eof`;
			// a type with `[T; N]` over a const parameter N.
			if ty := fnItemTy(et); ty != nil {
				ck.inferredExprs[e] = ty
			} else if ty := toTyLowering(et); ty != nil {
				ck.inferredExprs[e] = ty
			} else if x := find(et); x.k == tErr && x.dynTr != nil {
				// An opaque `impl Tr<A..>` value with some arguments
				// still open (`opt("#")` whose Output projects from I).
				if ty := toTyPartial(x, 0); ty != nil {
					ck.inferredExprs[e] = ty
				}
			}
		}
	}
	return in
}

// fnItemTy is the fn pointer type of a fn item term, for lowering only: the
// parts inference left open are nil (eof's `Error` while its `Input` is
// known), and the whole is nil when nothing is resolved.
func fnItemTy(t *term) *Ty {
	t = find(t)
	if _, isItem := t.id.(*FnDef); t.k != tFn || !isItem || len(t.args) == 0 {
		return nil
	}
	known := false
	params := make([]*Ty, len(t.args)-1)
	for i, a := range t.args[:len(t.args)-1] {
		if params[i] = toTy(a, 1); params[i] != nil {
			known = true
		}
	}
	ret := toTyPartial(t.args[len(t.args)-1], 1)
	if ret == nil && !known {
		return nil
	}
	r := defTy(fnPtrDef, params...)
	r.Assoc = map[string]*Ty{"Output": ret}
	return r
}

// finishInfer reports what inference found in a body the checker has
// walked (errors at positions the checker already reported are dropped),
// then its lints and the body's first ambiguity.
func (ck *checker) finishInfer(in *inferer, body *syntax.BlockExpr, errsBefore int) {
	if in == nil {
		return
	}
	held := *in.buffer
	in.buffer = nil
	for _, e := range held {
		in.report(e.Pos, e.Code, "%s", e.Msg)
	}
	if !ck.codedErrsSince(errsBefore) {
		in.overflowingLits() // lints run once the body type-checks
	}
	// rustc reports the first ambiguity of a body, and none once the body
	// has other errors.
	if len(ck.errs) == errsBefore {
		for _, a := range in.ambigs {
			if (a.used && !a.eager) || !a.eager && !unresolved(a.t, 0) || (a.name != "" && mentionedInMacros(body, a.name)) {
				continue
			}
			code := "E0282"
			if a.forceCode != "" {
				code = a.forceCode
			} else if a.constParam || hasUnresolvedConst(a.t, 0) {
				code = "E0284"
			} else if hasUnresolvedBounded(a.t, 0) && !a.eager {
				code = "E0283"
			}
			switch {
			case a.name == "" && !a.wild:
				in.report(a.pos, code, "type annotations needed")
			case find(a.t).k == tVar:
				in.report(a.pos, code, "type annotations needed")
			default:
				in.report(a.pos, code, "type annotations needed for `%s`", termString(a.t))
			}
			break
		}
	}
}

// expand runs a macro expansion for the inferer. A failed expansion (a
// recursion limit, an unknown macro) stops all later ones in the body:
// retrying the same expansion in every branch can take exponential time.
func (in *inferer) expand(f func()) {
	if in.expandFailed {
		return
	}
	defer func() {
		if recover() != nil {
			in.expandFailed = true
		}
	}()
	f()
}

// ambig is a value whose type may stay ambiguous (E0282): an unannotated
// `let` binding (or `_`), or an expression statement, whose initializer
// takes no input that could fix its type (`Vec::new()`, `None`, a
// zero-argument generic call). It is reported when its type still has an
// unresolved variable at the end of the body and the binding was never
// used (a use could fix the type in ways the inferer does not model).
type ambig struct {
	pos  syntax.Pos
	t    *term
	name string // binding name; "" for `_` and expression statements
	wild bool   // `let _ = ...`
	used bool
	// eager is set when the first use needs the type already known (see
	// eagerUse): reported even though it was used.
	eager bool
	// defaultInit marks a binding initialized by `Default::default()`,
	// whose type the inferer leaves unknown (an error term).
	defaultInit bool
	// constParam marks an unconstrained const generic parameter (E0284).
	constParam bool
	// forceCode overrides the default E0282/E0283/E0284 code when set.
	forceCode string
}

// ambigInit reports whether e takes no input that could fix its type.
func (in *inferer) ambigInit(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.ParenExpr:
		return in.ambigInit(e.X)
	case *syntax.CallExpr:
		// `Vec::new()`, also `B(PhantomData)`: every argument is itself
		// ambiguous, so none can fix the result's type parameters.
		// Also user functions with a return-only generic parameter (like
		// `foo(1, "")` where `fn foo<T, K, W: Default>(T, K) -> Foo<T, K, W>`).
		allAmbig := true
		for _, a := range e.Args {
			if !in.ambigArg(a) {
				allAmbig = false
				break
			}
		}
		if allAmbig {
			return in.ambigInit(e.Fn)
		}
		return in.callHasReturnOnlyGeneric(e)
	case *syntax.MethodCallExpr:
		if (e.Method == "parse" || e.Method == "sum" || e.Method == "product") && len(e.Args) == 0 && e.Turbo == nil && !in.ck.in.g.userMethods[e.Method] {
			return true
		}
		if e.Turbo != nil && hasInferArg(e.Turbo) {
			return true
		}
		return in.methodCallHasReturnOnlyGeneric(e)
	case *syntax.MatchExpr:
		if len(e.Arms) == 0 {
			return false
		}
		for _, arm := range e.Arms {
			if !in.ambigInit(arm.Body) {
				return false
			}
		}
		return true
	case *syntax.BlockExpr:
		if len(e.Stmts) == 0 {
			return false
		}
		if es, ok := e.Stmts[len(e.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
			return in.ambigInit(es.Expr)
		}
		return false
	case *syntax.ClosureExpr:
		return true
	case *syntax.StructExpr:
		// `S { o: &None }`
		if e.Base != nil || e.Path == nil || len(e.Fields) == 0 {
			return false
		}
		for _, s := range e.Path.Segments {
			if s.Args != nil {
				return false
			}
		}
		for _, f := range e.Fields {
			if f.Value == nil || !in.ambigArg(f.Value) {
				return false
			}
		}
		return true
	case *syntax.PathExpr:
		p := e.Path
		if p == nil || len(p.Segments) == 0 || p.QSelf != nil {
			return false
		}
		for _, s := range p.Segments {
			if s.Args != nil {
				if !hasInferArg(s.Args) || in.pathDefHasWhere(p) {
					return false // explicit arguments (or a struct where-clause) may fix parameters
				}
			}
		}
		if len(p.Segments) == 1 && !p.Global {
			for _, l := range in.locals {
				if l.name == p.Segments[0].Name {
					return false
				}
			}
		}
		return true
	case *syntax.RefExpr:
		return !e.Raw && in.ambigInit(e.X)
	case *syntax.TupleExpr:
		for _, x := range e.Elems {
			if !in.ambigInit(x) {
				return false
			}
		}
		return len(e.Elems) > 0
	case *syntax.ArrayExpr:
		for _, x := range e.Elems {
			if !in.ambigInit(x) {
				return false
			}
		}
		return true // `[]` included: nothing fixes its element type
	case *syntax.MacroExpr:
		// `vec![]` (std's vec!, not a crate macro of that name)
		m := e.Mac
		return len(m.Tokens) == 0 && m.Path != nil && len(m.Path.Segments) == 1 && m.Path.Segments[0].Name == "vec" &&
			!in.ck.macroDefined(in.ck.mod.Crate.Root, "vec")
	}
	return false
}

// ambigArg reports whether an argument (or field value) gives no input
// that could fix a generic result: an ambiguous expression whose paths are
// generic unit values (`None`, `PhantomData`), not unit structs or
// constants of a known type (`Box::new(F)` may fix T through `F`'s impls).
func (in *inferer) ambigArg(e syntax.Expr) bool {
	switch x := unparenExpr(e).(type) {
	case *syntax.PathExpr:
		if x.Path == nil || len(x.Path.Segments) == 0 {
			return false
		}
		switch x.Path.Segments[len(x.Path.Segments)-1].Name {
		case "None", "PhantomData":
			return in.ambigInit(x)
		}
		return false
	case *syntax.RefExpr:
		return !x.Raw && in.ambigArg(x.X)
	case *syntax.TupleExpr:
		for _, y := range x.Elems {
			if !in.ambigArg(y) {
				return false
			}
		}
		return len(x.Elems) > 0
	case *syntax.ClosureExpr:
		return false // a closure's signature or return type can fix generic parameters
	case *syntax.ArrayExpr:
		for _, y := range x.Elems {
			if !in.ambigArg(y) {
				return false
			}
		}
		return true
	}
	return in.ambigInit(e)
}

// unresolved reports whether t contains an unbound variable instantiating
// a generic parameter.
func unresolved(t *term, depth int) bool {
	t = find(t)
	if depth > 16 {
		return false
	}
	if t.k == tVar {
		return t.gen && t.lit == litNone
	}
	if t.k == tArray && t.lenVar != nil && unresolved(t.lenVar, depth+1) {
		return true
	}
	if t.k == tFn {
		if isFnItem(t.id) {
			for _, a := range t.args {
				if unresolved(a, depth+1) {
					return true
				}
			}
		}
		if _, isCl := t.id.(*syntax.ClosureExpr); isCl {
			for _, a := range t.args {
				if unresolved(a, depth+1) {
					return true
				}
			}
		}
		return false
	}
	for _, a := range t.args {
		if unresolved(a, depth+1) {
			return true
		}
	}
	return false
}

// mentionedInMacros reports whether name appears in the tokens of a macro
// call in body, as an identifier or inside a string (inline format
// arguments).
func mentionedInMacros(body *syntax.BlockExpr, name string) bool {
	found := false
	visitSyntax(body, func(n any) bool {
		if found {
			return false
		}
		if m, ok := n.(*syntax.MacroCall); ok {
			for _, t := range m.Tokens {
				if t.Kind == syntax.Ident && t.Text == name || t.IsLiteral() && strings.Contains(t.Val, name) {
					found = true
				}
			}
		}
		return true
	})
	return found
}

// hasInferType reports whether written type t has a `_` placeholder.
func hasInferType(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if _, ok := n.(*syntax.InferType); ok {
			found = true
		}
		return !found
	})
	return found
}

// markGen marks the unbound non-literal variables of t (the `_` of an
// annotation) as needing to be fixed by the end of the body.
func markGen(t *term, depth int) {
	t = find(t)
	if depth > 16 {
		return
	}
	if t.k == tVar && t.lit == litNone {
		t.gen = true
		return
	}
	for _, a := range t.args {
		markGen(a, depth+1)
	}
}

func (in *inferer) declare(name string, mark uint32, t *term) {
	in.locals = append(in.locals, inferLocal{name: name, mark: mark, t: t})
}

func (in *inferer) lookup(name string, mark uint32) *term {
	for i := len(in.locals) - 1; i >= 0; i-- {
		if l := in.locals[i]; l.name == name && l.mark == mark {
			if l.amb != nil {
				l.amb.used = true
			}
			return l.t
		}
	}
	return nil
}

// inertBase returns the ambiguity of the local an expression reads when it
// is the local itself or a chain of argument-less std method calls on it
// (`v`, `v.iter()`), which cannot fix the local's type; nil otherwise.
func (in *inferer) inertBase(e syntax.Expr) *ambig {
	for {
		m, ok := unparenExpr(e).(*syntax.MethodCallExpr)
		if !ok {
			break
		}
		if len(m.Args) > 0 || m.Turbo != nil || in.ck.in.g.userMethods[m.Method] {
			return nil
		}
		e = m.Recv
	}
	pe, ok := unparenExpr(e).(*syntax.PathExpr)
	if !ok || pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 1 || pe.Path.Segments[0].Args != nil {
		return nil
	}
	seg := pe.Path.Segments[0]
	for i := len(in.locals) - 1; i >= 0; i-- {
		if l := in.locals[i]; l.name == seg.Name && l.mark == seg.Mark {
			return l.amb
		}
	}
	return nil
}

// inertPat reports whether a let pattern binds nothing the statements
// after it name: `_`, or a single binding never mentioned again.
func inertPat(p syntax.Pat, rest []syntax.Stmt) bool {
	switch p := p.(type) {
	case *syntax.WildPat:
		return true
	case *syntax.IdentPat:
		if p.Sub != nil || p.ByRef {
			return false
		}
		scoped, unscoped := mentionedNames(rest)
		for _, n := range append(scoped, unscoped...) {
			if n == p.Name {
				return false
			}
		}
		return true
	}
	return false
}

// eagerUse marks an ambiguous `Default::default()` binding (see ambig)
// whose first use is as the base of a method call, field access or index
// while its type is still unknown (`let x = Default::default(); x.0;`):
// rustc must know the type there and reports E0282 at the binding,
// whatever later uses fix. Bindings of other calls are left alone: the
// inferer may not know a function's result type (another file, a macro).
func (in *inferer) eagerUse(base syntax.Expr) {
	pe, ok := unparenExpr(base).(*syntax.PathExpr)
	if !ok || pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 1 {
		return
	}
	seg := pe.Path.Segments[0]
	for i := len(in.locals) - 1; i >= 0; i-- {
		l := in.locals[i]
		if l.name != seg.Name || l.mark != seg.Mark {
			continue
		}
		if l.amb != nil && !l.amb.used {
			v := find(l.t)
			if l.amb.defaultInit && (v.k == tVar && v.lit == litNone || v.k == tErr) {
				l.amb.eager = true
			}
		}
		return
	}
}

// isDefaultCall reports whether e is a call `Default::default()` (also
// `std::default::Default::default()`, optionally behind `&`) with no type given.
func isDefaultCall(e syntax.Expr) bool {
	if r, ok := unparenExpr(e).(*syntax.RefExpr); ok && !r.Raw {
		return isDefaultCall(r.X)
	}
	c, ok := unparenExpr(e).(*syntax.CallExpr)
	if !ok || len(c.Args) != 0 {
		return false
	}
	pe, ok := c.Fn.(*syntax.PathExpr)
	if !ok || pe.Path.QSelf != nil {
		return false
	}
	s := pe.Path.Segments
	if n := len(s); n < 2 || s[n-1].Name != "default" || s[n-2].Name != "Default" || s[n-1].Args != nil || s[n-2].Args != nil {
		return false
	}
	return true
}

// declaresTypes reports a body that declares types or imports locally:
// block-scoped names the checker's resolution may not see. A block-scoped
// `use` of names the module does not otherwise know (tokio::main's
// `use tokio::runtime::Builder;`) cannot change what the inferer resolves:
// those paths just stay unknown, so it does not count.
func (ck *checker) declaresTypes(body *syntax.BlockExpr) bool {
	found := false
	visitSyntax(body, func(n any) bool {
		if found {
			return false
		}
		if is, ok := n.(*syntax.ItemStmt); ok {
			switch it := is.Item.(type) {
			case *syntax.TypeAliasItem, *syntax.StructItem, *syntax.EnumItem, *syntax.TraitItem, *syntax.MacroRulesItem:
				found = true
			case *syntax.UseItem:
				found = ck.useShadows(it.Tree)
			}
		}
		return true
	})
	return found
}

// preludeNames are std prelude names a block-scoped `use` could shadow.
var preludeNames = words("Option Some None Result Ok Err Vec String Box ToString ToOwned Clone Copy Default Drop Fn FnMut FnOnce Iterator IntoIterator DoubleEndedIterator ExactSizeIterator Extend FromIterator From Into TryFrom TryInto Eq PartialEq Ord PartialOrd Send Sync Sized Unpin AsRef AsMut")

// useShadows reports a use tree that is a glob or imports a name already
// visible in ck.mod (or the prelude), which the block would shadow.
func (ck *checker) useShadows(t *syntax.UseTree) bool {
	if t == nil || t.Glob {
		return true
	}
	if len(t.Children) > 0 || t.Nested {
		for _, c := range t.Children {
			if ck.useShadows(c) {
				return true
			}
		}
		return false
	}
	name := t.Rename
	if name == "" && len(t.Path) > 0 {
		name = t.Path[len(t.Path)-1]
	}
	if name == "" || name == "_" {
		return false
	}
	if name == "self" || preludeNames[name] || ck.mod == nil {
		return true
	}
	return ck.in.lookupName(ck.mod, name, nsType) != nil || ck.in.lookupName(ck.mod, name, nsValue) != nil
}

// destructuring reports an assignment target that is a pattern.
func destructuring(e syntax.Expr) bool {
	switch e.(type) {
	case *syntax.TupleExpr, *syntax.ArrayExpr, *syntax.StructExpr, *syntax.CallExpr, *syntax.UnderscoreExpr:
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Patterns

// Binding modes for match ergonomics.
const (
	ibVal = iota
	ibRef
	ibRefMut
)

// pat declares the bindings of p matched against a value of type t.
func (in *inferer) pat(p syntax.Pat, t *term, mode int) {
	ck := in.ck
	// Match ergonomics: a structural pattern against a reference matches
	// the referent, binding by reference.
	if r := find(t); r.k == tRef {
		switch p.(type) {
		case *syntax.TuplePat, *syntax.TupleStructPat, *syntax.StructPat, *syntax.SlicePat:
			m := ibRef
			if r.mut && mode != ibRef {
				m = ibRefMut
			}
			inner := r.args[0]
			// For lowering (allCrates), `&T` with T still open does not let
			// the pattern settle T: rustc knew T here, and it may itself be a
			// reference (yoke-derive's `matches!(p, WherePredicate::Type(_))`
			// over syn's `Iter<'a, T>` items, `&&WherePredicate`).
			if in.ck.allCrates {
				if v := find(inner); v.k == tVar && v.lit == litNone {
					inner = errT
				}
			}
			in.pat(p, inner, m)
			return
		}
	}
	switch p := p.(type) {
	case *syntax.IdentPat:
		if !ck.in.identIsBinding(p, ck.frame()) {
			in.checkConstOrUnitPat(p.Name, nil, p.Pos, t)
			return
		}
		bt := t
		switch {
		case p.ByRef:
			bt = refT(t, p.Mut)
		case p.Mut:
			// `mut x` binds by value, also under default binding modes.
		case mode == ibRef:
			bt = refT(t, false)
		case mode == ibRefMut:
			bt = refT(t, true)
		}
		if p.Sub != nil {
			in.pat(p.Sub, t, mode)
		}
		in.declare(p.Name, p.Mark, bt)
		if in.patTerms != nil {
			in.patTerms[p] = bt
		}
	case *syntax.PathPat:
		if p.Path != nil && p.Path.QSelf == nil && len(p.Path.Segments) > 0 {
			in.checkConstOrUnitPat("", p.Path, p.Path.Pos, t)
		}
	case *syntax.LitPat:
		if le, ok := p.Lit.(*syntax.LitExpr); ok && le.Kind == syntax.LitByteStr {
			if r := find(t); r.k == tRef && r.mut {
				in.mismatch(le.Pos, r, refT(&term{k: tArray, args: []*term{con(intDefs[U8])}, n: len(le.Val)}, false))
			}
		}
	case *syntax.RangePat:
		r := in.autoderef(t)
		if r.k == tTuple || r.k == tArray || r.k == tSlice || r.k == tPtr ||
			(r.k == tCon && !isIntDef(r.def) && !isFloatDef(r.def) && r.def != charDef) {
			if rangePatIsE0029(p, r) {
				in.report(patStart(p), "E0029", "only `char` and numeric types are allowed in range patterns")
			} else {
				in.report(patStart(p), "E0308", "mismatched types: expected `%s`, found range pattern", termString(r))
			}
		}
	case *syntax.ParenPat:
		in.pat(p.Elem, t, mode)
	case *syntax.RefPat:
		r := find(t)
		if r.k == tRef {
			if r.mut != p.Mut {
				in.report(p.Pos, "E0308", "mismatched types: types differ in mutability")
			}
			in.pat(p.Elem, r.args[0], ibVal)
		} else {
			if rigid(r) {
				in.mismatch(p.Pos, r, refT(newVar(litNone), p.Mut))
			}
			in.pat(p.Elem, errT, ibVal)
		}
	case *syntax.TuplePat:
		r := find(t)
		if r.k == tVar && !hasRest(p.Elems) {
			elems := make([]*term, len(p.Elems))
			for i := range elems {
				elems[i] = newVar(litNone)
			}
			in.try(r, &term{k: tTuple, args: elems})
			r = find(t)
		}
		if r.k == tTuple && !hasRest(p.Elems) && len(r.args) != len(p.Elems) {
			in.report(patStart(p), "E0308", "mismatched types: expected a tuple with %d elements, found one with %d elements", len(r.args), len(p.Elems))
		} else if rigid(r) && r.k != tTuple {
			in.report(patStart(p), "E0308", "mismatched types: expected `%s`, found tuple", termString(r))
		}
		for i, e := range p.Elems {
			et := errT
			if r.k == tTuple && !hasRest(p.Elems) && len(r.args) == len(p.Elems) {
				et = r.args[i]
			}
			in.pat(e, et, mode)
		}
	case *syntax.TupleStructPat:
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(p.Path, nsValue, ck.mod, nil) })
		def, fields := patFields(ent)
		if def == nil || hasRest(p.Elems) || len(fields) != len(p.Elems) || find(t).k == tErr {
			for _, e := range p.Elems {
				in.pat(e, errT, mode)
			}
			return
		}
		it, sub := instance(def)
		if p.Path != nil && len(p.Path.Segments) > 0 {
			if _, isVar := ent.(*VariantDef); isVar && len(p.Path.Segments) >= 2 {
				in.typeArgs(it, p.Path.Segments[len(p.Path.Segments)-2].Args)
			}
			in.typeArgs(it, p.Path.Segments[len(p.Path.Segments)-1].Args)
		}
		if !in.try(t, it) && rigid(find(t)) {
			in.mismatch(patStart(p), find(t), it)
		}
		for i, e := range p.Elems {
			in.pat(e, in.fieldTerm(def, &fields[i], sub), mode)
		}
	case *syntax.StructPat:
		var ent any
		ck.quiet(func() {
			d, v, _ := ck.in.resolveStructPath(p.Path, ck.frame())
			if v != nil {
				ent = v
			} else if d != nil {
				ent = d
			}
		})
		def, fields := patFields(ent)
		var sub map[string]*term
		if def != nil && find(t).k != tErr {
			var it *term
			it, sub = instance(def)
			if p.Path != nil && len(p.Path.Segments) > 0 {
				if _, isVar := ent.(*VariantDef); isVar && len(p.Path.Segments) >= 2 {
					in.typeArgs(it, p.Path.Segments[len(p.Path.Segments)-2].Args)
				}
				in.typeArgs(it, p.Path.Segments[len(p.Path.Segments)-1].Args)
			}
			if !in.try(t, it) && rigid(find(t)) {
				in.mismatch(patStart(p), find(t), it)
			}
		}
		for _, f := range p.Fields {
			ft := errT
			if def != nil && sub != nil {
				for i := range fields {
					if fields[i].Name == f.Name {
						ft = in.fieldTerm(def, &fields[i], sub)
					}
				}
			}
			in.pat(f.Pat, ft, mode)
		}
	case *syntax.SlicePat:
		r := find(t)
		elem := errT
		if r.k == tArray && r.lenParam != "" && !hasRest(p.Elems) {
			in.report(patStart(p), "E0308", "mismatched types: expected an array with a size of `%s`, found one with a size of %d", r.lenParam, len(p.Elems))
		}
		if r.k == tArray || r.k == tSlice {
			elem = r.args[0]
		}
		// `let [x, y, z] = a.arr;` with `arr: [u8; N]` of a still-open N: the
		// pattern fixes N (an irrefutable array pattern has exactly N items).
		if r.k == tArray && r.n < 0 && r.lenVar != nil && !hasRest(p.Elems) {
			in.try(r.lenVar, constValT(len(p.Elems)))
		}
		for _, e := range p.Elems {
			if isRestPat(e) {
				if ip, ok := e.(*syntax.IdentPat); ok && ck.in.identIsBinding(ip, ck.frame()) {
					in.declare(ip.Name, ip.Mark, errT)
				}
				continue
			}
			in.pat(e, elem, mode)
		}
	case *syntax.OrPat:
		mark := len(in.locals)
		for i, a := range p.Alts {
			if i == 0 {
				in.pat(a, t, mode)
				mark = len(in.locals)
				continue
			}
			in.pat(a, t, mode)
			in.locals = in.locals[:mark]
		}
	case *syntax.MacroPat:
		var q syntax.Pat
		in.expand(func() { q = ck.in.expandPatMacro(p.Mac, ck.frame()) })
		if q != nil {
			in.pat(q, t, mode)
		}
	case *syntax.BoxPat:
		in.pat(p.Elem, errT, mode)
	}
}

// patFields returns the ADT and fields a variant or struct pattern names.
func patFields(ent any) (*TypeDef, []FieldDef) {
	switch e := ent.(type) {
	case *VariantDef:
		return e.Def, e.Fields
	case *TypeDef:
		if e.Kind == TDStruct {
			return e, e.Fields
		}
	}
	return nil, nil
}

// ---------------------------------------------------------------------------
// Blocks and statements

func (in *inferer) block(b *syntax.BlockExpr) *term { return in.blockExp(b, nil) }

func (in *inferer) blockExp(b *syntax.BlockExpr, exp *term) *term {
	if b == nil {
		return unitT
	}
	ck := in.ck
	saved := ck.mod
	if m := ck.in.blockModule(b, ck.frame()); m != nil {
		ck.mod = m
	}
	defer func() { ck.mod = saved }()
	mark := len(in.locals)
	defer func() { in.locals = in.locals[:mark] }()
	return in.stmts(b.Stmts, exp)
}

// stmts types a statement list; exp is the type expected of its value.
func (in *inferer) stmts(stmts []syntax.Stmt, exp *term) *term {
	diverges := false
	for i, s := range stmts {
		last := i == len(stmts)-1
		switch s := s.(type) {
		case *syntax.LetStmt:
			if !in.ck.in.cfgAttrs(s.Attrs) {
				continue
			}
			var t *term
			if s.Type != nil {
				t = in.resolve(s.Type)
			}
			ambInit := s.Init != nil && in.ambigInit(s.Init)
			// `let _ = v;` / `let it = v.iter();` (it never used again) on
			// an ambiguous binding v leaves its type as unknown as before.
			var inert *ambig
			if s.Type == nil && s.Else == nil && s.Init != nil && inertPat(s.Pat, stmts[i+1:]) {
				if a := in.inertBase(s.Init); a != nil && !a.used {
					inert = a
				}
			}
			if s.Init != nil {
				it := in.exprExp(s.Init, t)
				if inert != nil {
					inert.used = false
				}
				if find(it).k == tNever {
					diverges = true
				}
				if t != nil {
					in.coerce(it, t, startPos(s.Init))
				} else {
					t = it
				}
			}
			if t == nil {
				t = newVar(litNone)
				if s.Init == nil {
					t.gen = true // `let x;`: only a later use can fix the type
				}
			}
			if s.Else != nil {
				in.block(s.Else)
			}
			mark := len(in.locals)
			in.pat(s.Pat, t, ibVal)
			// An annotation with `_` placeholders leaves them to be fixed
			// later; rustc then points at the initializer.
			placeholder := s.Type != nil && hasInferType(s.Type)
			if (s.Type == nil || placeholder) && s.Else == nil && (ambInit || s.Init == nil) {
				if cl, isCl := unparenExpr(s.Init).(*syntax.ClosureExpr); isCl && s.Type == nil {
					markClosureAmbig(t, cl)
				}
				var a *ambig
				switch p := s.Pat.(type) {
				case *syntax.IdentPat:
					if p.Sub == nil && !p.ByRef && len(in.locals) > mark {
						a = &ambig{pos: p.Pos, t: t, name: p.Name, defaultInit: isDefaultCall(s.Init)}
						if placeholder && s.Init != nil {
							a.pos = startPos(s.Init)
							markGen(t, 0)
						}
					}
				case *syntax.WildPat:
					if !placeholder {
						ap := p.Pos
						if cl, isCl := unparenExpr(s.Init).(*syntax.ClosureExpr); isCl {
							if cp := firstUnresolvedClosureParamPos(t, cl); cp.Line > 0 {
								ap = cp
							}
						}
						a = &ambig{pos: ap, t: t, wild: true}
					}
				case *syntax.TuplePat:
					if !placeholder {
						a = &ambig{pos: patStart(p), t: t}
					}
				case *syntax.RefPat:
					if !placeholder && s.Init != nil {
						a = &ambig{pos: p.Pos, t: t}
					}
				}
				if a != nil {
					in.ambigs = append(in.ambigs, a)
					for i := mark; i < len(in.locals); i++ {
						in.locals[i].amb = a // a use of any binding may fix the type
					}
				}
			}
		case *syntax.ExprStmt:
			amb := s.Semi && in.ambigInit(s.Expr)
			var se *term // only the tail expression takes the block's expectation
			if last && !s.Semi {
				se = exp
			} else if !last && !(s.Semi && !s.Implicit) {
				se = unitT // a block-like statement is `()`
			}
			t := in.exprExp(s.Expr, se)
			if amb {
				if cl, isCl := unparenExpr(s.Expr).(*syntax.ClosureExpr); isCl {
					markClosureAmbig(t, cl)
				}
				ap := startPos(s.Expr)
				if mc, ok := unparenExpr(s.Expr).(*syntax.MethodCallExpr); ok && mc.Method == "parse" {
					ap = mc.Pos
				}
				in.ambigs = append(in.ambigs, &ambig{pos: ap, t: t})
			}
			if last && !s.Semi {
				return t
			}
			if find(t).k == tNever {
				diverges = true
			}
		case *syntax.MacroStmt:
			if !in.ck.in.cfgAttrs(s.Attrs) {
				continue
			}
			var ex stmtExpansion
			ok := false
			in.expand(func() { ex = in.ck.in.expandStmtMacro(s.Mac, in.ck.frame()); ok = true })
			if !ok {
				if last && !s.Semi {
					return errT
				}
				continue
			}
			tail := last && !s.Semi
			var se *term
			if tail {
				se = exp
			}
			if ex.expr != nil {
				t := in.exprExp(ex.expr, se)
				if last && !s.Semi {
					return t
				}
				if find(t).k == tNever {
					diverges = true
				}
			} else {
				t := in.stmts(ex.stmts, se)
				if last && !s.Semi {
					return t
				}
			}
		}
	}
	if diverges {
		return &term{k: tNever}
	}
	return unitT
}

// ---------------------------------------------------------------------------
// Expressions

func (in *inferer) exprs(es []syntax.Expr) []*term {
	out := make([]*term, len(es))
	for i, e := range es {
		out[i] = in.expr(e)
	}
	return out
}

func (in *inferer) expr(e syntax.Expr) *term { return in.exprExp(e, nil) }

// exprExp types e; exp (nil when none) is the type the context expects,
// which flows into constructors, literals and closures as in rustc.
func (in *inferer) exprExp(e syntax.Expr, exp *term) *term {
	t := in.exprExp0(e, exp)
	if in.exprTerms != nil && e != nil {
		in.exprTerms[e] = t
	}
	return t
}

func (in *inferer) exprExp0(e syntax.Expr, exp *term) *term {
	ck := in.ck
	switch e := e.(type) {
	case nil:
		return unitT
	case *syntax.LitExpr:
		return in.lit(e)
	case *syntax.ParenExpr:
		return in.exprExp(e.X, exp)
	case *syntax.PathExpr:
		return in.path(e)
	case *syntax.TupleExpr:
		if exp != nil {
			if x := find(exp); x.k == tTuple && len(x.args) == len(e.Elems) {
				for i, el := range e.Elems {
					in.coerce(in.exprExp(el, x.args[i]), x.args[i], startPos(el))
				}
				return x
			}
		}
		return &term{k: tTuple, args: in.exprs(e.Elems)}
	case *syntax.ArrayExpr:
		var expElem *term
		if exp != nil {
			if x := find(exp); x.k == tArray || x.k == tSlice {
				elem := x.args[0]
				if find(elem).k != tVar {
					for _, el := range e.Elems {
						in.coerce(in.exprExp(el, elem), elem, startPos(el))
					}
					return &term{k: tArray, args: []*term{elem}, n: len(e.Elems)}
				}
				// An element type still to infer: elements meet as below
				// (fn items as a fn pointer), then fix it.
				expElem = elem
			}
		}
		// Without an expectation, elements meet as in a match (`&mut T`
		// and `&T` elements make a `[&T]`); like rustc, each element is
		// checked with the type so far as its expectation, so a tuple of
		// `&String`s coerces field-wise to `(&str, &str)`.
		var elem *term = &term{k: tNever}
		for _, el := range e.Elems {
			var hint *term
			if elem.k != tNever {
				hint = elem
			}
			elem = in.join(elem, in.exprExp(el, hint), startPos(el), "array elements")
		}
		if len(e.Elems) == 0 {
			elem = newVar(litNone)
			elem.gen = true // only the context can fix it, as for a generic
		}
		if expElem != nil {
			in.try(expElem, elem)
		}
		return &term{k: tArray, args: []*term{elem}, n: len(e.Elems)}
	case *syntax.ArrayRepeatExpr:
		elem := in.expr(e.Elem)
		in.expr(e.Len)
		n := -1
		lenParam := ""
		if l, ok := e.Len.(*syntax.LitExpr); ok && l.Kind == syntax.LitInt && l.UOK {
			n = int(l.U)
		} else if pe, ok := unparenExpr(e.Len).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 && ck.isConstParam(pe.Path.Segments[0].Name) {
			lenParam = pe.Path.Segments[0].Name
		}
		return &term{k: tArray, args: []*term{elem}, n: n, lenParam: lenParam}
	case *syntax.RefExpr:
		var inner *term
		if exp != nil {
			if x := find(exp); x.k == tRef {
				inner = x.args[0]
			}
		}
		x := in.exprExp(e.X, inner)
		if e.Raw {
			return &term{k: tPtr, args: []*term{x}, mut: e.Mut}
		}
		return refT(x, e.Mut)
	case *syntax.UnaryExpr:
		if e.Op == "*" {
			in.eagerUseDeref(e.X)
		}
		x := in.expr(e.X)
		switch e.Op {
		case "*":
			r := find(x)
			switch {
			case r.k == tRef || r.k == tPtr:
				return r.args[0]
			case r.k == tCon && r.def == boxDef && len(r.args) > 0:
				return r.args[0]
			}
			return errT
		case "!":
			r := find(x)
			if r.k == tCon && r.def == boolDef || isIntCon(r) || r.k == tVar && r.lit == litInt {
				return x
			}
			// `!x` on an unconstrained type variable cannot infer `x`'s type
			// (since `Not::Output` need not equal `Self`).
			if r.k == tVar && r.lit == litNone {
				if p, ok := unparenExpr(e.X).(*syntax.PathExpr); ok && p.Path != nil && !p.Path.Global && p.Path.QSelf == nil && len(p.Path.Segments) == 1 {
					seg := p.Path.Segments[0]
					for i := len(in.locals) - 1; i >= 0; i-- {
						l := in.locals[i]
						if l.name == seg.Name && l.mark == seg.Mark {
							if l.amb != nil {
								l.amb.used = false
								l.amb.forceCode = "E0282"
							}
							break
						}
					}
				}
			}
			return errT
		case "-":
			if l, ok := unparenExpr(e.X).(*syntax.LitExpr); ok && len(in.lits) > 0 && in.lits[len(in.lits)-1].e == l {
				in.lits[len(in.lits)-1].neg, in.lits[len(in.lits)-1].pos = true, e.Pos
			}
			if r := find(x); isIntCon(r) || isFloatCon(r) || r.k == tVar && r.lit != litNone {
				return x
			}
			return errT
		}
		return errT
	case *syntax.BinaryExpr:
		return in.binary(e)
	case *syntax.AssignExpr:
		l := in.expr(e.L)
		r := in.expr(e.R)
		if e.Op == "=" {
			if _, under := e.L.(*syntax.UnderscoreExpr); !under {
				if destructuring(e.L) {
					in.checkDestructAssign(e.L, r, startPos(e.R))
				} else {
					in.coerce(r, l, startPos(e.R))
				}
			}
		} else if numeric(l) && numeric(r) && e.Op != "<<=" && e.Op != ">>=" {
			in.try(l, r)
		}
		return unitT
	case *syntax.CastExpr:
		xt := find(in.expr(e.X))
		if xt.k == tVar && xt.gen && xt.lit == litNone && in.ambigInit(e.X) {
			in.ambigs = append(in.ambigs, &ambig{pos: startPos(e.X), t: xt, forceCode: "E0282"})
		}
		res := in.resolve(e.Type)
		if pt, ok := e.Type.(*syntax.PtrType); ok && hasInferType(pt.Elem) && res.k == tPtr {
			// For lowering (allCrates), a bare `_` pointee is settled by
			// later uses, as in rustc (`let p = v.as_ptr() as *const _;`
			// then `&*p` returned as `&[i32; N]`).
			if _, bare := pt.Elem.(*syntax.InferType); bare && in.ck.allCrates {
				res = &term{k: tPtr, args: []*term{newVar(litNone)}, mut: res.mut}
			}
			res.wildPtr = true
		}
		return res
	case *syntax.TypeAscribeExpr:
		in.expr(e.X)
		return in.resolve(e.Type)
	case *syntax.BlockExpr:
		if e.Async {
			savedRet, savedLoops := in.ret, in.loops
			in.ret, in.loops = newVar(litNone), nil
			bodyT := in.block(e)
			in.ret, in.loops = savedRet, savedLoops
			return &term{k: tParam, name: asyncBlockName(e.Pos), futureOut: bodyT}
		}
		if e.Const {
			in.block(e)
			return errT
		}
		if e.Label != "" {
			l := &inferLoop{label: e.Label, t: newVar(litNone), block: true}
			in.loops = append(in.loops, l)
			t := in.blockExp(e, exp)
			in.loops = in.loops[:len(in.loops)-1]
			if l.brk {
				in.try(l.t, t) // breaks and the tail meet; rustc's rules here are subtle
				return errT
			}
			return t
		}
		if e.Try {
			in.block(e)
			return errT
		}
		return in.blockExp(e, exp)
	case *syntax.IfExpr:
		mark := len(in.locals)
		in.cond(e.Cond)
		th := in.blockExp(e.Then, exp)
		in.locals = in.locals[:mark]
		if e.Else == nil {
			return unitT
		}
		el := in.exprExp(e.Else, exp)
		if exp != nil && isUnitTerm(exp) {
			return unitT // each branch is checked against `()` (see markUnit)
		}
		return in.join(th, el, tailPos(e.Else), "`if` and `else`")
	case *syntax.LetExpr:
		x := in.expr(e.X)
		in.pat(e.Pat, x, ibVal)
		return con(boolDef)
	case *syntax.MatchExpr:
		x := in.expr(e.X)
		var res *term = &term{k: tNever}
		for _, arm := range e.Arms {
			if !ck.in.cfgAttrs(arm.Attrs) {
				continue
			}
			mark := len(in.locals)
			in.pat(arm.Pat, x, ibVal)
			if arm.Guard != nil {
				in.cond(arm.Guard)
			}
			t := in.exprExp(arm.Body, exp)
			in.locals = in.locals[:mark]
			res = in.join(res, t, startPos(arm.Body), "`match` arms")
		}
		return res
	case *syntax.WhileExpr:
		mark := len(in.locals)
		in.cond(e.Cond)
		in.loops = append(in.loops, &inferLoop{label: e.Label})
		in.block(e.Body)
		in.loops = in.loops[:len(in.loops)-1]
		in.locals = in.locals[:mark]
		return unitT
	case *syntax.ForExpr:
		it := in.expr(e.Iter)
		if r := in.rangeIter(e.Iter); r != nil {
			it = r
		}
		mark := len(in.locals)
		in.pat(e.Pat, in.iterItem(it), ibVal)
		if in.ambigInit(e.Iter) {
			a := &ambig{pos: startPos(e.Iter), t: it}
			in.ambigs = append(in.ambigs, a)
			for i := mark; i < len(in.locals); i++ {
				in.locals[i].amb = a
			}
		}
		in.loops = append(in.loops, &inferLoop{label: e.Label})
		in.block(e.Body)
		in.loops = in.loops[:len(in.loops)-1]
		in.locals = in.locals[:mark]
		return unitT
	case *syntax.LoopExpr:
		l := &inferLoop{label: e.Label, t: newVar(litNone)}
		in.loops = append(in.loops, l)
		in.block(e.Body)
		in.loops = in.loops[:len(in.loops)-1]
		if !l.brk {
			return &term{k: tNever}
		}
		return l.t
	case *syntax.BreakExpr:
		var v *term = unitT
		if e.X != nil {
			v = in.expr(e.X)
		}
		if l := in.loopFor(e.Label); l != nil {
			l.brk = true
			if l.t != nil {
				at := syntax.Pos{}
				if e.X != nil {
					at = startPos(e.X)
				}
				in.coerce(v, l.t, at)
			}
		}
		return &term{k: tNever}
	case *syntax.ContinueExpr:
		return &term{k: tNever}
	case *syntax.YeetExpr:
		in.expr(e.X)
		return &term{k: tNever}
	case *syntax.ReturnExpr:
		if e.X != nil {
			in.coerce(in.exprExp(e.X, in.ret), in.ret, startPos(e.X))
		}
		return &term{k: tNever}
	case *syntax.ClosureExpr:
		return in.closure(e, exp)
	case *syntax.CallExpr:
		return in.call(e, exp)
	case *syntax.MethodCallExpr:
		in.eagerUse(e.Recv)
		return in.method(e, exp)
	case *syntax.FieldExpr:
		in.eagerUse(e.X)
		return in.field(e)
	case *syntax.IndexExpr:
		in.eagerUse(e.X)
		x := find(in.autoderef(in.expr(e.X)))
		_, isRange := e.Index.(*syntax.RangeExpr)
		idxT := find(in.expr(e.Index))
		var elem *term
		switch {
		case x.k == tArray || x.k == tSlice:
			elem = x.args[0]
		case x.k == tCon && x.def == vecDef && len(x.args) > 0:
			elem = x.args[0]
		case x.k == tCon && x.def == stringDef || x.k == tCon && x.def == strDef:
			if isRange {
				return con(strDef)
			}
			return errT
		default:
			return errT
		}
		if isRange {
			return &term{k: tSlice, args: []*term{elem}}
		}
		if idxT.k == tErr || (idxT.k == tCon && !isIntDef(idxT.def)) {
			return errT
		}
		return elem
	case *syntax.StructExpr:
		return in.structLit(e, exp)
	case *syntax.TryExpr:
		x := find(in.expr(e.X))
		if x.k == tCon && (x.def == resultDef || x.def == optionDef) && len(x.args) > 0 {
			// `any.map(..).parse_next(input)?` in a fn returning
			// `Result<_, E>` with E a type parameter (winnow's dec_int): the
			// residual's open error type converts through `E: From<?>`, whose
			// only candidate is `impl<T> From<T> for T`, so it is E.
			if in.ck.allCrates && x.def == resultDef && len(x.args) == 2 {
				in.tryConvs = append(in.tryConvs, [2]*term{x.args[1], in.ret})
			}
			return x.args[0]
		}
		return errT
	case *syntax.RangeExpr:
		var lo, hi *term
		if e.Lo != nil {
			lo = in.expr(e.Lo)
		}
		if e.Hi != nil {
			hi = in.expr(e.Hi)
		}
		if lo != nil && hi != nil && numeric(lo) && numeric(hi) {
			in.try(lo, hi)
		}
		if lo != nil && numeric(lo) && (hi == nil || numeric(hi)) {
			if in.rangeElems == nil {
				in.rangeElems = map[*syntax.RangeExpr]*term{}
			}
			in.rangeElems[e] = lo
		}
		// A numeric range is its Range* struct over the end type (`num_args(1..)`
		// selects `impl From<RangeFrom<usize>>` through it); others stay open.
		var elem *term
		switch {
		case lo != nil && numeric(lo) && (hi == nil || numeric(hi)):
			elem = lo
		case lo == nil && hi != nil && numeric(hi):
			elem = hi
		}
		if elem != nil {
			name := "Range"
			switch {
			case e.Lo == nil && e.Inclusive:
				name = "RangeToInclusive"
			case e.Lo == nil:
				name = "RangeTo"
			case e.Hi == nil:
				name = "RangeFrom"
			case e.Inclusive:
				name = "RangeInclusive"
			}
			if d := rangeDefs[name]; d != nil {
				return con(d, elem)
			}
		}
		return errT
	case *syntax.MacroExpr:
		var x syntax.Expr
		in.expand(func() { x = ck.in.expandExprMacro(e.Mac, ck.frame()) })
		if x == nil {
			return errT
		}
		t := in.exprExp(x, exp)
		// `println!("{:?}", [])` / `print!("{:?}", [])` expand to FormatArgsExpr or blocks;
		// also check macro args if `vec![]` isn't what's expanded.
		return t
	case *syntax.BuiltinExpr:
		return in.builtin(e, exp)
	case *syntax.FormatArgsExpr:
		for _, a := range e.Args {
			at := in.expr(a)
			if arr, ok := unparenExpr(a).(*syntax.ArrayExpr); ok && len(arr.Elems) == 0 {
				in.ambigs = append(in.ambigs, &ambig{pos: startPos(a), t: at})
			} else if isCallLike(a) && hasUnresolvedConst(at, 0) {
				in.ambigs = append(in.ambigs, &ambig{pos: startPos(a), t: at, constParam: true})
			}
		}
		return errT
	case *syntax.AwaitExpr:
		x := find(in.expr(e.X))
		if x.futureOut != nil {
			return x.futureOut
		}
		return errT
	case *syntax.BoxExpr:
		return con(boxDef, in.expr(e.X))
	}
	return errT
}

func numeric(t *term) bool {
	t = find(t)
	return isIntCon(t) || isFloatCon(t) || t.k == tVar && t.lit != litNone
}

func (in *inferer) cond(e syntax.Expr) {
	switch c := e.(type) {
	case *syntax.LetExpr:
		x := in.expr(c.X)
		in.pat(c.Pat, x, ibVal)
	case *syntax.BinaryExpr:
		if c.Op == "&&" {
			in.cond(c.L)
			in.cond(c.R)
			return
		}
		in.expr(e)
	case *syntax.ParenExpr:
		in.cond(c.X)
	default:
		in.expr(e)
	}
}

func (in *inferer) loopFor(label string) *inferLoop {
	for i := len(in.loops) - 1; i >= 0; i-- {
		l := in.loops[i]
		if label == "" && !l.block || label != "" && l.label == label {
			return l
		}
	}
	return nil
}

func (in *inferer) lit(e *syntax.LitExpr) *term {
	switch e.Kind {
	case syntax.LitInt:
		var t *term
		if k, ok := intKindByName(e.Suffix); ok {
			t = con(intDefs[k])
		} else {
			switch e.Suffix {
			case "f32":
				return con(f32Def)
			case "f64":
				return con(f64Def)
			}
			t = newVar(litInt)
		}
		in.lits = append(in.lits, litUse{e: e, t: t, pos: e.Pos})
		return t
	case syntax.LitFloat:
		var t *term
		switch e.Suffix {
		case "f32":
			t = con(f32Def)
		case "f64":
			t = con(f64Def)
		default:
			t = newVar(litFloat)
		}
		in.lits = append(in.lits, litUse{e: e, t: t, pos: e.Pos})
		return t
	case syntax.LitBool:
		return con(boolDef)
	case syntax.LitChar:
		return con(charDef)
	case syntax.LitStr:
		return refT(con(strDef), false)
	case syntax.LitByte:
		return con(intDefs[U8])
	case syntax.LitByteStr:
		return refT(&term{k: tArray, args: []*term{con(intDefs[U8])}, n: len(e.Val)}, false)
	}
	return errT
}

func (in *inferer) binary(e *syntax.BinaryExpr) *term {
	l := in.expr(e.L)
	r := in.expr(e.R)
	switch e.Op {
	case "&&", "||":
		return con(boolDef)
	case "==", "!=", "<", ">", "<=", ">=":
		if numeric(l) && numeric(r) {
			in.try(l, r)
		} else {
			in.checkCmpMismatch(e.Op, l, r, startPos(e.R))
			// For lowering: `[A; N] == [B; N]` shares N (only the length;
			// PartialEq lets the elements differ): `Foo::new().0 == [0; 4]`.
			if fl, fr := find(l), find(r); in.ck.allCrates && fl.k == tArray && fr.k == tArray {
				if fl.lenVar != nil && fr.n >= 0 {
					in.try(fl.lenVar, constValT(fr.n))
				} else if fr.lenVar != nil && fl.n >= 0 {
					in.try(fr.lenVar, constValT(fl.n))
				}
			}
		}
		return con(boolDef)
	case "<<", ">>":
		if numeric(l) {
			return l
		}
		return errT
	}
	if numeric(l) && numeric(r) && in.try(l, r) {
		return l
	}
	if x := find(l); x.k == tCon && x.def == boolDef && find(r).k == tCon && find(r).def == boolDef {
		return l
	}
	if x := find(l); x.k == tCon && x.def == stringDef && e.Op == "+" {
		return l
	}
	return errT
}

// autoderef strips references (field access and indexing see through them).
func (in *inferer) autoderef(t *term) *term {
	for i := 0; i < 8; i++ {
		r := find(t)
		if r.k != tRef {
			return r
		}
		t = r.args[0]
	}
	return find(t)
}

// iterItem returns the item type of iterating a value of type t (`for`).
func (in *inferer) iterItem(t *term) *term {
	r := find(t)
	switch {
	case r.k == tArray:
		return r.args[0]
	case r.k == tRef:
		x := find(r.args[0])
		switch {
		case x.k == tArray || x.k == tSlice:
			return refT(x.args[0], r.mut)
		case x.k == tCon && x.def == vecDef && len(x.args) > 0:
			return refT(x.args[0], r.mut)
		case x.k == tCon && x.def != nil && x.def.Kind == TDNative && (x.def.Name == "HashMap" || x.def.Name == "BTreeMap") && len(x.args) >= 2:
			return &term{k: tTuple, args: []*term{refT(x.args[0], false), refT(x.args[1], r.mut)}}
		}
	case r.k == tCon && r.def == vecDef && len(r.args) > 0:
		return r.args[0]
	case r.k == tCon && r.def != nil && r.def.Kind == TDNative && (r.def.Name == "HashMap" || r.def.Name == "BTreeMap") && len(r.args) >= 2:
		return &term{k: tTuple, args: []*term{r.args[0], r.args[1]}}
	case r.k == tCon && r.def == iterDef && len(r.args) > 0:
		return r.args[0]
	}
	return errT
}

func (in *inferer) path(e *syntax.PathExpr) *term {
	ck := in.ck
	p := e.Path
	if p == nil || len(p.Segments) == 0 {
		return errT
	}
	if p.QSelf != nil {
		in.checkTraitPathPlaceholder(p, startPos(e))
		return errT
	}
	if len(p.Segments) >= 2 && hasInferArg(p.Segments[len(p.Segments)-2].Args) {
		in.checkTraitPathPlaceholder(p, startPos(e))
	}
	if len(p.Segments) == 1 && !p.Global && p.Segments[0].Args == nil {
		if t := in.lookup(p.Segments[0].Name, p.Segments[0].Mark); t != nil {
			return t
		}
		if ck.isConstParam(p.Segments[0].Name) {
			return errT
		}
	}
	if t := in.paramAssocFn(p); t != nil {
		return t
	}
	if t := in.stdPath(p); t != nil {
		return t
	}
	if t := in.extraStdPath(p); t != nil {
		return t
	}
	var ent any
	rp := p
	if len(p.Segments) >= 2 && !p.Global && p.Segments[0].Name == "Self" && p.Segments[0].Args == nil && ck.scopeTrait == nil {
		// `Self::f` in an inherent impl: the impl's self type as written.
		if pt, ok := ck.implSelf.(*syntax.PathType); ok && pt.Path.QSelf == nil {
			segs := append(append([]syntax.PathSegment{}, pt.Path.Segments...), p.Segments[1:]...)
			rp = &syntax.Path{Pos: p.Pos, Global: pt.Path.Global, Segments: segs}
		}
	}
	ck.quiet(func() { ent = ck.in.resolvePathIn(rp, nsValue, ck.mod, nil) })
	last := p.Segments[len(p.Segments)-1]
	switch d := ent.(type) {
	case *FnDef:
		if d.Item == nil || d.Trait != nil {
			return errT
		}
		params, ret, sub, ok := in.fnInstance(d, last.Args)
		if !ok {
			return errT
		}
		if d.Item.Sig.Async {
			ret = in.asyncFnRet(d, ret)
		}
		t := &term{k: tFn, args: append(params, ret), id: d}
		if d.Item.Body != nil {
			t.hasFnMeta = true
			t.unsafeFn = d.Item.Sig.Unsafe
			t.abi = normABI(d.Item.Sig.ABI)
		}
		in.unconstrainedParams(d, last, startPos(e), sub)
		if obls := in.boundObligations(d, sub, params...); len(obls) > 0 {
			if in.fnObls == nil {
				in.fnObls = map[*term][]*obligation{}
			}
			in.fnObls[t] = obls
		}
		return t
	case *VariantDef:
		it, sub := instance(d.Def)
		if len(p.Segments) >= 2 {
			in.typeArgs(it, p.Segments[len(p.Segments)-2].Args)
		}
		in.typeArgs(it, last.Args)
		switch d.Kind {
		case syntax.UnitStruct:
			return it
		case syntax.TupleFields:
			args := make([]*term, 0, len(d.Fields)+1)
			for i := range d.Fields {
				args = append(args, in.fieldTerm(d.Def, &d.Fields[i], sub))
			}
			return &term{k: tFn, args: append(args, it), id: d}
		}
	case *TypeDef:
		if d.Kind != TDStruct {
			return errT
		}
		it, sub := instance(d)
		in.typeArgs(it, last.Args)
		if len(p.Segments) == 1 && p.Segments[0].Name == "Self" && p.Segments[0].Args == nil {
			if st := ck.selfTy; st.known() && st.Def == d {
				in.try(it, in.fromTy(st, in.sub))
			}
		}
		switch d.SKind {
		case syntax.UnitStruct:
			return it
		case syntax.TupleFields:
			args := make([]*term, 0, len(d.Fields)+1)
			for i := range d.Fields {
				args = append(args, in.fieldTerm(d, &d.Fields[i], sub))
			}
			return &term{k: tFn, args: append(args, it), id: d}
		}
	case *assocItem:
		// `Type::f` naming a function of an inherent impl of a user type,
		// or a sibling `-> impl Trait` method in the enclosing trait impl.
		fd := ck.inherentFn(d)
		if fd == nil {
			if t := in.siblingTraitImplFn(p, d); t != nil {
				return t
			}
			// `Arg::default()` of a type deriving Default: a fn returning it.
			if d.Trait == nil && d.Name == "default" && d.Ty.known() && (d.Ty.Def.Kind == TDStruct || d.Ty.Def.Kind == TDEnum) && d.Ty.Def.Derives["Default"] && d.Ty.Def.Mod != nil && ck.ownCrate(d.Ty.Def.Mod.Crate) {
				return &term{k: tFn, args: []*term{in.fromTyNoDefaults(d.Ty, nil)}}
			}
			return errT
		}
		if fd.Item == nil || fd.Item.Sig.Async {
			return errT
		}
		params, ret, sub, ok := in.fnInstance(fd, last.Args)
		if !ok {
			return errT
		}
		in.try(in.implSelf(fd, sub), in.fromTyNoDefaults(d.Ty, nil))
		if len(rp.Segments) >= 2 && rp.Segments[len(rp.Segments)-2].Args == nil {
			in.unconstrainedImplParams(fd, startPos(e), sub)
		}
		in.unconstrainedParams(fd, last, startPos(e), sub)
		t := &term{k: tFn, args: append(params, ret), id: fd}
		if fd.Item.Body != nil {
			t.hasFnMeta = true
			t.unsafeFn = fd.Item.Sig.Unsafe
			t.abi = normABI(fd.Item.Sig.ABI)
		}
		if obls := in.boundObligations(fd, sub, params...); len(obls) > 0 {
			if in.fnObls == nil {
				in.fnObls = map[*term][]*obligation{}
			}
			in.fnObls[t] = obls
		}
		return t
	case *ConstDef:
		if d.Type == nil {
			return errT
		}
		var t *Ty
		ck.quiet(func() { t = ck.in.resolveTyIn(d.Type, d.Mod, nil, nil) })
		return in.fromTy(t, nil)
	}
	return errT
}

// inherentFn returns the function named by the type-relative path ai when
// it is the only item of that name among the impls of a user type and
// declared in an inherent impl, or nil.
func (ck *checker) inherentFn(ai *assocItem) *FnDef {
	if ai.Trait != nil || !ai.Ty.known() {
		return nil
	}
	d := ai.Ty.Def
	if d.Mod == nil || !ck.ownCrate(d.Mod.Crate) {
		return nil
	}
	var fd *FnDef
	for _, im := range d.Impls {
		f, ok := im.Fns[ai.Name]
		if !ok {
			continue
		}
		if fd != nil || im.Trait != nil {
			return nil
		}
		fd = f
	}
	return fd
}

// paramAssocFn types `T::f` where T is a generic parameter in scope and f
// a function of exactly one user trait bounding T (one without generic
// parameters of its own): its signature with Self as the rigid T.
func (in *inferer) paramAssocFn(p *syntax.Path) *term {
	ck := in.ck
	if len(p.Segments) != 2 || p.Global || p.Segments[0].Args != nil {
		return nil
	}
	name := p.Segments[0].Name
	if _, ok := in.sub[name]; !ok || !ck.isGeneric(name) {
		return nil
	}
	fname := p.Segments[1].Name
	var found *FnDef
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, name) {
			if b.Trait == nil || b.Maybe || len(b.ForLifetimes) > 0 {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil || td.Item == nil || td.Mod == nil || !ck.ownCrate(td.Mod.Crate) {
				return nil // a std or unknown trait: not judged
			}
			if fd, ok := td.Fns[fname]; ok {
				if len(td.Item.Generics.Params) > 0 || found != nil && found != fd {
					return nil
				}
				found = fd
			}
		}
	}
	if found == nil || found.Item == nil || found.Item.Sig.Async {
		return nil
	}
	ps, r, ok := ck.sigTypesAs(found, p.Segments[1].Args, &Ty{K: TyParam, Name: name})
	if !ok {
		return nil
	}
	var own []string
	for _, gp := range found.Item.Sig.Generics.Params {
		if gp.Kind != syntax.LifetimeParam {
			own = append(own, gp.Name)
		}
	}
	sub := fresh(own)
	args := make([]*term, 0, len(ps)+1)
	for _, t := range ps {
		args = append(args, in.fromTy(t, sub))
	}
	retT := in.fromTy(r, sub)
	if _, opaque := found.Item.Sig.Ret.(*syntax.ImplTraitType); opaque && len(own) == 0 {
		retT = &term{k: tParam, name: "impl Trait (" + name + "::" + found.Name + ")"}
	}
	return &term{k: tFn, args: append(args, retT), id: found}
}

// typeArgs binds the arguments of instance it to explicit type arguments.
func (in *inferer) typeArgs(it *term, a *syntax.GenericArgs) {
	if a == nil || a.Paren {
		return
	}
	k := 0
	for _, g := range a.Args {
		if g.Lifetime != "" || g.AssocName != "" {
			continue
		}
		if k < len(it.args) && g.Type != nil {
			in.try(it.args[k], in.resolve(g.Type))
		}
		k++
	}
}

func (in *inferer) call(e *syntax.CallExpr, exp *term) *term {
	f := find(in.expr(e.Fn))
	if f.k != tFn || len(f.args)-1 != len(e.Args) {
		in.exprs(e.Args)
		return errT
	}
	ret := f.args[len(f.args)-1]
	if exp != nil && !(smartPtr(find(exp)) && hasUnsizedArg(exp)) {
		in.try(ret, exp) // the expected type flows into the arguments
	}
	obls := in.fnObls[f]
	callPos := startPos(e.Fn)
	for i, a := range e.Args {
		at := in.exprExp(a, f.args[i])
		in.coerceArg(at, f.args[i], a, callPos)
		in.selectImpls(obls)
	}
	in.checkCallArgAmbig(e, f)
	return ret
}

// method types a method call on a user or prelude type whose method the
// type definition alone determines.
func (in *inferer) method(e *syntax.MethodCallExpr, exp *term) *term {
	ck := in.ck
	recv := in.expr(e.Recv)
	if r := in.rangeIter(e.Recv); r != nil {
		recv = r
	}
	// Calling any method on a raw pointer with an unknown pointee
	// (`(ptr as *const _).read()`), on `x.unwrap()` of an ambiguous Option,
	// or on a call with an explicit `::<_>()` turbofish (`sum::<_>().to_string()`)
	// requires type annotations immediately (E0282).
	if rf := find(recv); rf.k == tPtr && rf.wildPtr && len(rf.args) == 1 {
		if pt := find(rf.args[0]); pt.k == tVar && pt.lit == litNone {
			pt.gen = true
			in.ambigs = append(in.ambigs, &ambig{pos: startPos(e.Recv), t: pt, eager: true, forceCode: "E0282"})
		}
	} else if rf.k == tVar && rf.gen && rf.lit == litNone && in.isAmbigRecvExpr(e.Recv) {
		in.ambigs = append(in.ambigs, &ambig{pos: startPos(e.Recv), t: rf, eager: true, forceCode: "E0282"})
	}
	// A method on an untyped std `None` whose result never mentions the
	// Option's T leaves T uninferable: `None.is_some()` / `None.is_none()`
	// (reported at `None`) and `None.and(o)` (at the method, from its
	// `T: Destruct` bound). `or` / `xor` / `unwrap_or` / `map` take T from
	// their argument.
	if (e.Method == "and" && len(e.Args) == 1 || (e.Method == "is_some" || e.Method == "is_none") && len(e.Args) == 0) && isBareNoneExprR3(e.Recv) {
		if rf := find(recv); rf.k == tCon && rf.def == optionDef && len(rf.args) == 1 {
			if t := find(rf.args[0]); t.k == tVar && t.lit == litNone {
				pos := startPos(e.Recv)
				if e.Method == "and" {
					pos = e.Pos
				}
				t.gen = true
				in.ambigs = append(in.ambigs, &ambig{pos: pos, t: t, forceCode: "E0282"})
			}
		}
	}
	if e.Method == "parse" && len(e.Args) == 0 && e.Turbo == nil && !ck.in.g.userMethods["parse"] {
		if b := in.autoderef(recv); b.k == tCon && (b.def == strDef || b.def == stringDef) {
			tv := &term{k: tVar, gen: true, constGen: true}
			res := con(resultDef, tv, errT)
			if exp != nil {
				in.try(res, exp)
			}
			return res
		}
	}
	if (e.Method == "sum" || e.Method == "product") && !ck.in.g.userMethods[e.Method] {
		if it := in.autoderef(recv); it.k == tCon && it.def == iterDef && len(e.Args) == 0 {
			return in.sumOrProduct(e, it.args[0], exp)
		}
	}
	if e.Method == "chain" && len(e.Args) == 1 && !ck.in.g.userMethods["chain"] {
		if it := in.iterOrIntoIter(e.Recv, recv); it != nil {
			return in.iterChain(e, it.args[0])
		}
	}
	if (e.Method == "cloned" || e.Method == "copied") && len(e.Args) == 0 && !ck.in.g.userMethods[e.Method] {
		if it := in.iterOrIntoIter(e.Recv, recv); it != nil {
			return in.iterClonedCopied(e, it.args[0])
		}
	}
	// `let v: Vec<_> = it.collect();` / `it.collect::<Vec<_>>()`: Vec<T>:
	// FromIterator<T>, so the element is the item type, settled before later
	// uses (rustc selects the impl first): `is_blank(s)` on `v.last()` must
	// not bind it through a `&String -> &str` coercion (clap_derive's
	// extract_doc_comment).
	if e.Method == "collect" && len(e.Args) == 0 && in.stdRuleApplies("collect", recv) {
		if it := in.iterOrIntoIter(e.Recv, recv); it != nil && len(it.args) == 1 {
			if e.Turbo == nil && exp != nil {
				if t := find(exp); t.k == tCon && t.def == vecDef && len(t.args) == 1 {
					in.try(t.args[0], it.args[0])
				} else if t.k == tCon && t.def == boxDef && len(t.args) == 1 {
					// `Box<[T]>` (tokio's local run queue buffer).
					if s := find(t.args[0]); s.k == tSlice && len(s.args) == 1 {
						in.try(s.args[0], it.args[0])
					}
				}
			} else if e.Turbo != nil && !e.Turbo.Paren && len(e.Turbo.Args) == 1 && e.Turbo.Args[0].Type != nil {
				if t := in.vecTurbo(e.Turbo.Args[0].Type); t != nil {
					in.try(t.args[0], it.args[0])
					if exp != nil {
						in.try(exp, t)
					}
					return t
				}
			}
		}
	}
	// `v.extend(it)` on a Vec: owned items fix its element type (clap's
	// spec_vals `als.extend(short_als)`). Reference items are left alone:
	// `Vec<T>: Extend<&T>` for Copy T makes them ambiguous.
	if e.Method == "extend" && len(e.Args) == 1 && e.Turbo == nil && in.stdRuleApplies("extend", recv) {
		if v := in.autoderef(recv); v.k == tCon && v.def == vecDef && len(v.args) == 1 {
			at := in.expr(e.Args[0])
			if it := in.iterOrIntoIter(e.Args[0], at); it != nil && len(it.args) == 1 {
				if item := find(it.args[0]); item.k != tRef && item.k != tVar {
					in.try(v.args[0], item)
				}
			}
			return unitT
		}
	}
	// `it.flat_map(f)`: f is typed as `fn(T) -> U` (closures get their
	// parameter), and the result iterates U's items.
	if e.Method == "flat_map" && len(e.Args) == 1 && e.Turbo == nil && in.stdRuleApplies("flat_map", recv) {
		if it := in.iterOrIntoIter(e.Recv, recv); it != nil && len(it.args) == 1 {
			u := newVar(litNone)
			ft := &term{k: tFn, args: []*term{it.args[0], u}}
			in.try(in.exprExp(e.Args[0], ft), ft)
			return con(iterDef, in.intoIterItem(u))
		}
	}
	// `s.to_owned()` on str / String is a String, on a slice a Vec.
	if e.Method == "to_owned" && len(e.Args) == 0 && e.Turbo == nil && in.stdRuleApplies("to_owned", recv) {
		switch b := in.autoderef(recv); {
		case b.k == tCon && (b.def == strDef || b.def == stringDef):
			return con(stringDef)
		case b.k == tSlice && len(b.args) == 1:
			return con(vecDef, b.args[0])
		}
	}
	// `iter.unzip()` into an annotated `(Vec<_>, Vec<_>)`: each Vec's element is
	// that half of the item pair (rayon-core's workers / stealers, whose T is
	// fixed by a later `stealers.into_iter().map(ThreadInfo::new)`).
	// For lowering (allCrates), `stealers.into_iter()` on a Vec / array (or a
	// reference to one) is std's IntoIterator even where some user type
	// implements IntoIterator (rayon), which keeps the std signature table out
	// of `into_iter`.
	if e.Method == "into_iter" && len(e.Args) == 0 && e.Turbo == nil && ck.in.g.userMethods["into_iter"] && ck.allCrates {
		if ii := in.iterIntoIter(recv); ii != nil {
			return ii
		}
	}
	// An owned `Vec<T>.into_iter()` is std's nominal `vec::IntoIter<T>`: a
	// field or return type naming it unifies (syn's Punctuated, clap's
	// FlatSet), and its iterator methods are Iter's (see stdKey).
	if e.Method == "into_iter" && len(e.Args) == 0 && e.Turbo == nil && !ck.in.g.userMethods["into_iter"] {
		if r := find(recv); r.k == tCon && r.def == vecDef && len(r.args) == 1 {
			if d := nativeDefs["IntoIter"]; d != nil {
				return con(d, r.args[0])
			}
		}
	}
	// (For lowering, allCrates, a user `unzip` elsewhere, rayon's
	// ParallelIterator::unzip, does not apply to a std iterator receiver.)
	if e.Method == "unzip" && len(e.Args) == 0 && exp != nil && (!ck.in.g.userMethods["unzip"] || ck.allCrates) {
		if it := in.iterOrIntoIter(e.Recv, recv); it != nil {
			if item, x := find(it.args[0]), find(exp); item.k == tTuple && len(item.args) == 2 && x.k == tTuple && len(x.args) == 2 {
				for i := range 2 {
					if c := find(x.args[i]); c.k == tCon && c.def == vecDef && len(c.args) == 1 {
						in.try(c.args[0], item.args[i])
					}
				}
				return exp
			}
		}
	}
	// `x.to_string()` (ToString, blanket over Display) is a String whatever x
	// is, unless some user type declares its own `to_string`.
	if e.Method == "to_string" && len(e.Args) == 0 && !ck.in.g.userMethods["to_string"] {
		return con(stringDef)
	}
	base := in.autoderef(recv)
	// A method the type lacks is looked up on its user Deref target.
	for i := 0; i < 4 && base.k == tCon; i++ {
		var m *methodRef
		ck.quiet(func() { m = ck.in.staticMethodOf(base.def, e.Method) })
		if m != nil {
			break
		}
		t := in.derefTarget(base)
		if t == nil {
			break
		}
		base = in.autoderef(t)
	}
	// A user `clone` method elsewhere (dependency crates define some) does
	// not change std's Clone impls: `Arc<SegQueue<T>>::clone` is the Arc.
	if e.Method == "clone" && len(e.Args) == 0 && (!ck.in.g.userMethods["clone"] || base.k == tCon && base.def != nil && base.def.Mod != nil && base.def.Mod.Crate == ck.in.g.std) && !in.cloneBounded() {
		if t := cloneResult(recv); t != nil {
			return t
		}
	}
	var fd *FnDef
	if base.k == tCon {
		var m *methodRef
		ck.quiet(func() { m = ck.in.staticMethodOf(base.def, e.Method) })
		// Only the user's own signatures: gorust's std is written to run,
		// not to match std's signatures.
		if m != nil && m.fn != nil && m.fn.Impl != nil && m.fn.Item != nil && !m.fn.Item.Sig.Async && m.fn.Mod != nil && ck.ownCrate(m.fn.Mod.Crate) {
			if m.fn.Impl.Trait == nil && (!m.fn.Item.Vis.Pub && !ck.mod.within(m.fn.Mod) || !ck.visAllows(ck.mod, m.fn.Mod, m.fn.Item.Vis)) {
				fd = in.pickInScopeTraitMethod(base.def, e.Method)
			} else {
				fd = m.fn
			}
		} else if m != nil && m.fn == nil && len(m.alts) > 0 {
			fd = in.pickMethodAlt(m.alts)
		}
	}
	if fd == nil && ck.allCrates && base.k == tTuple {
		fd = in.tupleImplMethod(base, e.Method)
		if fd == nil {
			if t := in.tupleProvidedMethod(e, base, exp); t != nil {
				return t
			}
		}
	}
	if (fd == nil || (fd.Impl == nil && fd.Trait != nil && len(fd.Trait.Params) > 0)) && ck.allCrates && find(recv).k == tRef && in.ck.in.g.userMethods[e.Method] {
		// A user trait's provided method on a reference (winnow's
		// `".".void()` through `impl<'s, I, E> Parser<I, .., E> for &'s
		// str`).
		if t := in.providedMethodVia(e, find(recv), exp, in.ck.in.g.userImpls); t != nil {
			return t
		}
	}
	// For lowering: `self.by_ref()` inside a provided method of the trait
	// (`Self` is the trait's own parameter there).
	if fd == nil && ck.allCrates && base.k == tParam && base.name == "Self" && ck.scopeTrait != nil && ck.scopeTrait.Item != nil {
		if f := ck.scopeTrait.Fns[e.Method]; f != nil && f.Item != nil && f.Item.Sig.SelfParam != nil {
			fd = f
		}
	}
	if fd == nil && ck.allCrates && base.k == tFn {
		if t := in.fnBlanketMethod(e, base, exp); t != nil {
			return t
		}
	}
	if fd == nil && ck.allCrates && base.k == tErr && base.dynTr != nil {
		if t := in.opaqueMethod(e, base, exp); t != nil {
			return t
		}
	}
	if fd == nil {
		in.checkTraitMethodAmbig(e, base, exp)
		if t := in.rpititMethod(e, base); t != nil {
			return t
		}
		if t := in.stdMethod(e, recv); t != nil {
			return t
		}
		// Through a RefCell / lock guard (derefTarget above), which has no
		// methods of its own: `cell.borrow_mut().take()` is Option::take on
		// the cell's value. (Pin, Box and Rc keep their own: `p.as_mut()` on
		// a `Pin<&mut Option<T>>` is Pin's.)
		if b := in.autoderef(recv); b != base && b.k == tCon && b.def != nil && b.def.Kind == TDNative {
			switch b.def.Name {
			case "Ref", "RefMut", "MutexGuard", "RwLockReadGuard", "RwLockWriteGuard":
				if t := in.stdMethod(e, base); t != nil {
					return t
				}
			}
		}
		in.exprs(e.Args)
		return errT
	}
	var params []*term
	var ret *term
	var sub map[string]*term
	var ok bool
	if ck.allCrates && fd.Impl == nil && fd.Trait != nil && base.k == tCon && base.def != nil && base.def.Mod != nil && ck.ownCrate(base.def.Mod.Crate) && len(fd.Trait.Params) > 0 {
		// A provided method of a generic trait on a user type: the impl
		// for the type fixes the trait's arguments.
		if t := in.providedMethodVia(e, base, exp, base.def.Impls); t != nil {
			return t
		}
	}
	if fd.Impl == nil && fd.Trait != nil && ((base.k == tCon && base.def != nil) || (base.k == tParam && base.name == "Self")) {
		// A provided trait method on a nominal receiver, or on `Self` in
		// the trait's own body (`self.by_ref()` in winnow's `parse`: the
		// signature's Self and trait parameters are the scope's).
		selfTy := &Ty{K: TyParam, Name: "Self"}
		if base.k == tCon {
			selfTy = defTy(base.def)
		}
		ps, r, sok := ck.sigTypesAs(fd, e.Turbo, selfTy)
		if sok {
			sub = map[string]*term{}
			for _, p := range ps {
				params = append(params, in.fromTy(p, sub))
			}
			ret = in.fromTy(r, sub)
			ok = true
		}
	} else {
		params, ret, sub, ok = in.fnInstance(fd, e.Turbo)
	}
	if !ok || len(params) != len(e.Args)+1 {
		in.exprs(e.Args)
		return errT
	}
	if fd.Impl != nil && !in.try(in.implSelf(fd, sub), base) {
		in.exprs(e.Args)
		return errT
	}
	in.unconstrainedMethodParams(fd, e.Turbo, e.Pos, sub)
	if exp != nil && !(smartPtr(find(exp)) && hasUnsizedArg(exp)) {
		in.try(ret, exp)
	}
	for i, a := range e.Args {
		in.coerceArg(in.exprExp(a, params[i+1]), params[i+1], a, e.Pos)
	}
	// `head.store(shared)` with `fn store<P: Pointer<T>>(&self, p: P)`: the
	// impl selected for the argument's type fixes the bound's arguments.
	if obls := in.boundObligations(fd, sub, params...); len(obls) > 0 {
		in.selectImpls(obls)
	}
	in.bindIterItemBounds(fd, sub)
	in.checkMethodArgAmbig(e, fd, params, sub)
	return ret
}

// settleTryConvs unifies the open error type of each `?` operand with its
// function's (or closure's) error type once that is a type parameter: the
// conversion `E: From<?>` then has `impl<T> From<T> for T` as its only
// candidate (winnow's dispatch! closure: `any.map(..).parse_next(i)?`).
func (in *inferer) settleTryConvs() {
	for changed := true; changed; {
		changed = in.retryProjs()
		if len(in.pendingObls) > 0 {
			in.selectImpls(nil)
		}
		for _, c := range in.tryConvs {
			xe := find(c[0])
			if xe.k != tVar || xe.lit != litNone {
				continue
			}
			r := find(c[1])
			if r.k != tCon || r.def != resultDef || len(r.args) != 2 {
				continue
			}
			re := find(r.args[1])
			// A user ADT without `From` impls of its own (winnow's
			// ContextError) has the same single candidate.
			if (re.k == tParam && !in.paramHasFromBound(re.name)) || (re.k == tCon && re.def != nil && re.def.Mod != nil && re.def.Mod.Crate != in.ck.in.g.std && !defHasFromImpl(re.def)) {
				in.unify(xe, re)
				changed = true
			}
		}
	}
}

// defHasFromImpl reports whether def has a `From` impl of its own.
func defHasFromImpl(def *TypeDef) bool {
	for _, im := range def.Impls {
		if im.Trait != nil && im.Trait.Name == "From" {
			return true
		}
	}
	return false
}

// paramHasFromBound reports whether the scope bounds type parameter name
// by a `From` trait (then `?`'s conversion has another candidate).
func (in *inferer) paramHasFromBound(name string) bool {
	if in.sig == nil {
		return true
	}
	has := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "From" {
				return true
			}
		}
		return false
	}
	g := &in.sig.Generics
	for _, p := range g.Params {
		if p.Name == name && has(p.Bounds) {
			return true
		}
	}
	for _, w := range g.Where {
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == name && has(w.Bounds) {
			return true
		}
	}
	return false
}

// fnBlanketMethod types, for lowering, a method call on a fn item through
// the one blanket impl of a trait for Fn-bounded parameters (winnow's
// `digit1.parse_to::<u32>()` / `digit1.parse_next(s)` via `impl<I, O, E, F:
// FnMut(&mut I) -> Result<O, E>> Parser<I, O, E> for F`): Self is the fn,
// and the trait's arguments are tied to its signature through the blanket's
// bound. nil when no such method exists (or several do).
func (in *inferer) fnBlanketMethod(e *syntax.MethodCallExpr, base *term, exp *term) *term {
	ck := in.ck
	var fd *FnDef
	var blanket *Impl
	var selfName string
	var selfBounds []syntax.Bound
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait == nil || bi.Item == nil {
			continue
		}
		pt, ok := bi.SelfAST.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 {
			continue
		}
		self := pt.Path.Segments[0].Name
		var bs []syntax.Bound
		for _, gp := range bi.Item.Generics.Params {
			if gp.Kind == syntax.TypeParam && gp.Name == self {
				bs = append(bs, gp.Bounds...)
			}
		}
		for _, w := range bi.Item.Generics.Where {
			if wp, ok := w.Type.(*syntax.PathType); ok && wp.Path != nil && len(wp.Path.Segments) == 1 && wp.Path.Segments[0].Name == self {
				bs = append(bs, w.Bounds...)
			}
		}
		snap := in.snapshot()
		ft := in.fnBound(bs, &FnDef{Mod: bi.Mod}, fresh(bi.Params))
		in.rollback(snap)
		if ft == nil {
			continue
		}
		f := bi.Fns[e.Method]
		if f == nil {
			f = bi.Trait.Fns[e.Method]
		}
		if f == nil || f.Item == nil || f.Item.Sig.SelfParam == nil {
			continue
		}
		if fd != nil {
			return nil
		}
		fd, blanket, selfName, selfBounds = f, bi, self, bs
	}
	if fd == nil {
		return nil
	}
	tr := blanket.Trait
	if fd.Impl == nil {
		// A provided method of the trait: Self is the fn item and the
		// trait's arguments are what the blanket impl selects for it.
		return in.traitMethodOn(e, base, fd, tr.Params, "Self", nil, exp, func(sub map[string]*term) {
			o := &obligation{self: base, tr: tr}
			for _, p := range tr.Params {
				o.args = append(o.args, sub[p])
			}
			in.selectFnBlanket(o, base)
		})
	}
	// The blanket impl's own method: its parameters, F the fn item, the
	// others tied to the fn's signature through F's Fn bound.
	return in.traitMethodOn(e, base, fd, blanket.Params, selfName, nil, exp, func(sub map[string]*term) {
		// Argument by argument, as selectFnBlanket does: the fn item's
		// own identity is not the bound's.
		if ft := in.fnBound(selfBounds, &FnDef{Mod: blanket.Mod}, sub); ft != nil {
			if b := find(base); b.k == tFn && len(b.args) == len(ft.args) {
				for i := range ft.args {
					in.try(ft.args[i], b.args[i])
				}
			}
		}
	})
}

// tupleProvidedMethod types, for lowering, a provided trait method called
// on a tuple through the one user impl of the trait for tuples of its arity
// (`(sign, one_of(..)).void()` with winnow's `impl<..> Parser<I, (O1, O2),
// E> for (P1, P2)`): Self is the tuple, the trait's parameters the impl's
// trait arguments, and the impl's bounds tie its element parsers.
func (in *inferer) tupleProvidedMethod(e *syntax.MethodCallExpr, base *term, exp *term) *term {
	return in.providedMethodVia(e, base, exp, in.ck.in.g.userImpls)
}

// providedMethodVia is tupleProvidedMethod over impls: the one impl whose
// self type base is an instance of, of a trait providing the method (also a
// nominal self: `alt(..).take().void()` on winnow's `Take<F, I, O, E>`,
// whose `Parser<I, <I as Stream>::Slice, E>` impl gives void's I, O, E).
func (in *inferer) providedMethodVia(e *syntax.MethodCallExpr, base *term, exp *term, impls []*Impl) *term {
	var im *Impl
	var fd *FnDef
	for _, cand := range impls {
		if cand.Trait == nil || cand.Fns[e.Method] != nil {
			continue
		}
		f := cand.Trait.Fns[e.Method]
		if f == nil || f.Item == nil || f.Item.Body == nil || f.Item.Sig.SelfParam == nil {
			continue
		}
		if base.k == tTuple {
			tt, ok := cand.SelfAST.(*syntax.TupleType)
			if !ok || len(tt.Elems) != len(base.args) {
				continue
			}
		} else if base.k == tRef {
			if _, ok := cand.SelfAST.(*syntax.RefType); !ok {
				continue
			}
		} else if cand.SelfDef != base.def {
			continue
		}
		ok := false
		snap := in.snapshot()
		_, _, ok = in.implInstance(cand, base)
		in.rollback(snap)
		if !ok {
			continue
		}
		if im != nil {
			return nil
		}
		im, fd = cand, f
	}
	if im == nil || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
		return nil
	}
	ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
	if ga == nil || ga.Paren {
		return nil
	}
	sub, env, ok := in.implInstance(im, base)
	if !ok {
		return nil
	}
	var targs []*term
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if a.Type == nil {
			return nil
		}
		var r *Ty
		in.ck.quiet(func() { r = in.ck.in.resolveTyIn(a.Type, im.Mod, env, nil) })
		if !r.known() {
			// A projection of an impl parameter (`<I as Stream>::Slice`
			// for winnow's `&str` parser): resolved once I is known.
			v := newVar(litNone)
			in.pendingProjs = append(in.pendingProjs, &pendingProj{arg: v, im: im, ast: a.Type, sub: sub})
			targs = append(targs, v)
			continue
		}
		targs = append(targs, in.fromTy(r, sub))
	}
	tr := im.Trait
	if len(targs) != len(tr.Params) {
		return nil
	}
	binds := map[string]*term{}
	for i, p := range tr.Params {
		binds[p] = targs[i]
	}
	obls := in.implBoundObls(im, sub, env)
	if len(obls) > 0 {
		in.selectImpls(obls)
	}
	return in.traitMethodOn(e, base, fd, tr.Params, "Self", binds, exp, nil)
}

// opaqueMethod types, for lowering, a method call on an opaque `impl Tr<A..>`
// value (dynTr): Tr's method with Tr's parameters bound to the value's trait
// arguments (winnow's `twice(p).parse_next(s)` fixes twice's I).
func (in *inferer) opaqueMethod(e *syntax.MethodCallExpr, base *term, exp *term) *term {
	tr := base.dynTr
	args := base.dynArgs
	fd := tr.Fns[e.Method]
	if fd == nil && tr.Item != nil {
		// A supertrait's method (`word(..).parse_next(i)` on an `impl
		// ModalParser<I, O, E>`: Parser's, at `Parser<I, O, ErrMode<E>>`).
		for _, b := range tr.Item.Supertraits {
			if b.Trait == nil {
				continue
			}
			var st *TraitDef
			in.ck.quiet(func() { st, _ = in.ck.in.resolvePathIn(b.Trait, nsType, tr.Mod, nil).(*TraitDef) })
			if st == nil || st.Fns[e.Method] == nil {
				continue
			}
			if sa := in.superTraitArgs(tr, base.dynArgs, st); len(sa) == len(st.Params) {
				tr, args, fd = st, sa, st.Fns[e.Method]
			}
			break
		}
	}
	if fd == nil || fd.Item == nil || len(args) != len(tr.Params) {
		return nil
	}
	binds := map[string]*term{}
	for i, p := range tr.Params {
		binds[p] = args[i]
	}
	return in.traitMethodOn(e, base, fd, tr.Params, "Self", binds, exp, nil)
}

// traitMethodOn types method fd called on base: the method's own generic
// parameters and names are fresh (binds fixes some of names), selfName is
// base, the call's turbofish binds the method's own. link, when set, ties the
// parameters before the arguments are checked.
func (in *inferer) traitMethodOn(e *syntax.MethodCallExpr, base *term, fd *FnDef, names []string, selfName string, binds map[string]*term, exp *term, link func(map[string]*term)) *term {
	ck := in.ck
	sig := &fd.Item.Sig
	if sig.SelfParam == nil || sig.SelfParam.Type != nil || len(sig.Params) != len(e.Args) {
		return nil
	}
	var own []string
	for _, p := range sig.Generics.Params {
		if p.Kind != syntax.LifetimeParam {
			own = append(own, p.Name)
		}
	}
	all := append(append([]string(nil), own...), names...)
	sub := fresh(all)
	for n, t := range binds {
		sub[n] = t
	}
	sub[selfName] = base
	// The parameters are open (env nil); Self is selfName, bound to base
	// through sub.
	env := map[string]*Ty{}
	for _, n := range all {
		env[n] = nil
	}
	env[selfName] = nil
	selfTy := &Ty{K: TyParam, Name: selfName}
	isParam := func(n string) bool {
		_, ok := env[n]
		return ok || n == "Self"
	}
	res := func(t syntax.Type) *Ty {
		t = holeProjections(t, isParam)
		if _, isHole := t.(*syntax.InferType); isHole {
			return nil
		}
		return ck.in.resolveTyIn(t, fd.Mod, env, selfTy)
	}
	var ps []*Ty
	var r *Ty
	ok := false
	ck.quiet(func() {
		for _, p := range sig.Params {
			ps = append(ps, res(p.Type))
		}
		r = unitTy
		if sig.Ret != nil {
			r = res(sig.Ret)
		}
		ok = true
	})
	if !ok {
		return nil
	}
	if turbo := e.Turbo; turbo != nil && !turbo.Paren && suppliedArgs(turbo) == len(own) {
		k := 0
		for _, a := range turbo.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			if k < len(own) && a.Type != nil {
				in.unify(sub[own[k]], in.fromTy(ck.resolve(a.Type), nil))
			}
			k++
		}
	}
	params := []*term{base}
	for _, p := range ps {
		params = append(params, in.fromTy(p, sub))
	}
	ret := in.fromTy(r, sub)
	if link != nil {
		link(sub)
	}
	// The method's own Fn-bounded parameters (`map<G: FnMut(O) -> O2,
	// O2>`) are fn terms over the bound's types, as fnInstance makes them:
	// `dec_int.map(Expr::Num)` fixes O, dec_int's Output, from the mapper.
	for _, gp := range sig.Generics.Params {
		if gp.Kind != syntax.TypeParam {
			continue
		}
		bs := append([]syntax.Bound(nil), gp.Bounds...)
		for _, w := range sig.Generics.Where {
			if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == gp.Name {
				bs = append(bs, w.Bounds...)
			}
		}
		if ft := in.fnBound(bs, fd, sub); ft != nil {
			in.try(sub[gp.Name], ft)
		}
	}
	if exp != nil {
		in.try(ret, exp)
	}
	for i, a := range e.Args {
		in.coerceArg(in.exprExp(a, params[i+1]), params[i+1], a, e.Pos)
	}
	return ret
}

func (in *inferer) field(e *syntax.FieldExpr) *term {
	t := in.expr(e.X)
	// Field access autoderefs: references, then Deref targets (std's Box /
	// Rc / Arc / Pin, user Deref impls) when the type has no such field
	// (`node.waker` on tokio's `Pin<&mut Waiter>`).
	for depth := 0; depth < 8; depth++ {
		x := in.autoderef(t)
		switch x.k {
		case tTuple:
			if i, err := strconvAtoi(e.Name); err == nil && i < len(x.args) {
				return x.args[i]
			}
			return errT
		case tCon:
			if ft := in.structField(x, e.Name); ft != nil {
				return ft
			}
			if dt := in.derefTarget(x); dt != nil {
				t = dt
				continue
			}
		}
		return errT
	}
	return errT
}

// structField is the type of the field name of x, an own-crate struct
// instance, or nil when x has no such field visible here (autoderef may
// go on to a Deref target's field of that name, and without one the
// checker reports E0616).
func (in *inferer) structField(x *term, name string) *term {
	d := x.def
	if d.Kind != TDStruct || d.Mod == nil || !in.ck.ownCrate(d.Mod.Crate) {
		return nil
	}
	i, ok := d.FieldIdx[name]
	if !ok {
		return nil
	}
	if f := &d.Fields[i]; f.Private && !in.ck.mod.within(d.Mod) || !in.ck.visAllows(in.ck.mod, d.Mod, fieldVis(d, i)) {
		return nil
	}
	sub := map[string]*term{}
	for j, g := range d.Generics {
		if j < len(x.args) {
			sub[g] = x.args[j]
		}
	}
	return in.fieldTerm(d, &d.Fields[i], sub)
}

func strconvAtoi(s string) (int, error) {
	n := 0
	if s == "" {
		return 0, errNotInt
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, errNotInt
		}
		n = n*10 + int(c-'0')
	}
	return n, nil
}

type notInt struct{}

func (notInt) Error() string { return "not an integer" }

var errNotInt = notInt{}

func (in *inferer) structLit(e *syntax.StructExpr, exp *term) *term {
	ck := in.ck
	var def *TypeDef
	var fields []FieldDef
	ck.quiet(func() {
		d, v, _ := ck.in.resolveStructPath(e.Path, ck.frame())
		switch {
		case v != nil:
			def, fields = v.Def, v.Fields
		case d != nil && d.Kind == TDStruct:
			def, fields = d, d.Fields
		}
	})
	if p := e.Path; def == nil && p != nil && len(p.Segments) == 1 && p.Segments[0].Name == "Self" {
		if st := ck.selfTy; st.known() && st.Def.Kind == TDStruct {
			def, fields = st.Def, st.Def.Fields
		}
	}
	if def == nil || def.Mod == nil || !ck.ownCrate(def.Mod.Crate) {
		for _, f := range e.Fields {
			in.expr(f.Value)
		}
		if e.Base != nil {
			in.expr(e.Base)
		}
		return errT
	}
	it, sub := instance(def)
	if aliased, ok := in.aliasStructTerm(e.Path); ok {
		// `Wide { x: 1, .. }` with `type Wide<U> = S3<u64, U>`: the alias's
		// fixed arguments hold, its own come from the path or the fields.
		in.try(it, aliased)
	} else if e.Path != nil && len(e.Path.Segments) > 0 {
		in.typeArgs(it, e.Path.Segments[len(e.Path.Segments)-1].Args)
	}
	if p := e.Path; p != nil && len(p.Segments) == 1 && p.Segments[0].Name == "Self" && p.Segments[0].Args == nil {
		// `Self { .. }` has the impl's self type, arguments included.
		if st := ck.selfTy; st.known() && st.Def == def {
			in.try(it, in.fromTy(st, in.sub))
		}
	}
	if exp != nil && !hasUnsizedArg(exp) {
		in.try(it, exp)
	}
	for _, f := range e.Fields {
		var ft *term
		for i := range fields {
			if fields[i].Name == f.Name {
				ft = in.fieldTerm(def, &fields[i], sub)
			}
		}
		v := in.exprExp(f.Value, ft)
		if ft != nil {
			in.coerce(v, ft, startPos(f.Value))
		}
	}
	if e.Base != nil {
		in.coerce(in.exprExp(e.Base, it), it, startPos(e.Base))
	}
	return it
}

// aliasStructTerm is the expansion of a struct literal / pattern path that
// names a type alias (`type S4<U> = S3<U, char>`), the alias's parameters
// fresh variables bound by the path's generic arguments (`S4::<u8>`).
func (in *inferer) aliasStructTerm(p *syntax.Path) (*term, bool) {
	if p == nil || p.QSelf != nil || len(p.Segments) == 0 {
		return nil, false
	}
	var ent any
	in.ck.quiet(func() { ent = in.ck.in.resolvePathIn(p, nsType, in.ck.mod, nil) })
	ta, isAlias := ent.(*TypeAlias)
	if !isAlias || ta.Item == nil || ta.Item.Type == nil {
		return nil, false
	}
	env := map[string]*Ty{}
	for _, g := range ta.Generics {
		env[g] = nil
	}
	var r *Ty
	in.ck.quiet(func() { r = in.ck.in.resolveTyIn(ta.Item.Type, ta.Mod, env, nil) })
	if !r.known() {
		return nil, false
	}
	vars := fresh(ta.Generics)
	if ga := p.Segments[len(p.Segments)-1].Args; ga != nil {
		i := 0
		for _, a := range ga.Args {
			if a.Type == nil || a.AssocName != "" {
				continue
			}
			if i < len(ta.Generics) {
				in.try(vars[ta.Generics[i]], in.resolve(a.Type))
			}
			i++
		}
	}
	return in.fromTy(r, vars), true
}

func (in *inferer) closure(e *syntax.ClosureExpr, exp *term) *term {
	mark := len(in.locals)
	var want *term
	if exp != nil {
		if x := find(exp); x.k == tFn && len(x.args) == len(e.Params)+1 {
			want = x
		}
	}
	params := make([]*term, len(e.Params))
	for i, p := range e.Params {
		if p.Type != nil {
			params[i] = in.resolve(p.Type)
		} else if want != nil {
			params[i] = want.args[i]
		} else {
			params[i] = newVar(litNone)
		}
		in.pat(p.Pat, params[i], ibVal)
	}
	ret := newVar(litNone)
	if e.Ret != nil {
		ret = in.resolve(e.Ret)
	} else if want != nil {
		ret = want.args[len(want.args)-1]
	}
	savedRet, savedLoops := in.ret, in.loops
	in.ret, in.loops = ret, nil
	if e.Async {
		in.ret = errT
	}
	var body *term
	if e.Async {
		body = in.expr(e.Body)
	} else {
		body = in.exprExp(e.Body, ret)
		in.coerce(body, ret, tailPos(e.Body))
	}
	in.ret, in.loops = savedRet, savedLoops
	in.locals = in.locals[:mark]
	if e.Async {
		// Still return a closure term carrying the parameter variables so
		// unconstrained async closure parameters (`async |_| {}`) are caught.
		return &term{k: tFn, args: append(params, errT), id: e}
	}
	return &term{k: tFn, args: append(params, ret), id: e}
}

func (in *inferer) builtin(e *syntax.BuiltinExpr, exp *term) *term {
	var args []*term
	if e.Name == "vec" && len(e.Args) == 1 && exp != nil {
		if x := find(exp); x.k == tCon && x.def == vecDef && len(x.args) > 0 {
			args = []*term{in.exprExp(e.Args[0], &term{k: tSlice, args: []*term{x.args[0]}})}
		}
	}
	if args == nil {
		args = in.exprs(e.Args)
	}
	if e.Fmt != nil {
		for _, a := range e.Fmt.Args {
			at := in.expr(a)
			if arr, ok := unparenExpr(a).(*syntax.ArrayExpr); ok && len(arr.Elems) == 0 {
				ap := e.Pos
				if ap.Line == 0 {
					ap = startPos(a)
				}
				in.ambigs = append(in.ambigs, &ambig{pos: ap, t: at})
			} else if isCallLike(a) && hasUnresolvedConst(at, 0) {
				in.ambigs = append(in.ambigs, &ambig{pos: startPos(a), t: at, constParam: true})
			} else if isDefaultCall(a) {
				in.ambigs = append(in.ambigs, &ambig{pos: startPos(a), t: at, eager: true, forceCode: "E0283"})
			}
		}
	}
	switch e.Name {
	case "vec":
		if len(args) == 1 {
			if a := find(args[0]); a.k == tArray {
				return con(vecDef, a.args[0])
			}
		}
		return errT
	case "format":
		return con(stringDef)
	case "panic", "unreachable", "todo", "unimplemented":
		if e.Name == "panic" && len(e.Args) == 1 && e.Fmt == nil && isDefaultCall(e.Args[0]) {
			in.ambigs = append(in.ambigs, &ambig{pos: startPos(e.Args[0]), t: errT, eager: true, forceCode: "E0283"})
		}
		return &term{k: tNever}
	case "print", "println", "eprint", "eprintln", "assert", "debug_assert":
		return unitT
	case "assert_cmp":
		if len(args) == 2 && len(e.Args) == 2 {
			in.checkAssertCmp(args[0], args[1], startPos(e.Args[1]))
		}
		return unitT
	}
	return errT
}

// isUnitTerm reports whether t is `()`.
func isUnitTerm(t *term) bool {
	x := find(t)
	return x.k == tTuple && len(x.args) == 0
}
