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
	if body == nil || sig.Async || declaresTypes(body) {
		return nil
	}
	in := &inferer{ck: ck, sub: map[string]*term{}, buffer: &[]CheckError{}, patTerms: map[*syntax.IdentPat]*term{}, exprTerms: map[syntax.Expr]*term{}, sig: sig}
	for _, g := range ck.generics {
		in.sub[g] = &term{k: tParam, name: g}
	}
	if sp := sig.SelfParam; sp != nil {
		st := in.fromTy(ck.selfTy, nil)
		switch {
		case sp.Type != nil:
			st = in.resolve(sp.Type)
		case sp.Ref:
			st = refT(st, sp.Mut)
		}
		in.declare("self", 0, st)
	}
	for _, p := range sig.Params {
		in.pat(p.Pat, in.resolve(p.Type), 0)
	}
	in.ret = unitT
	if sig.Ret != nil {
		in.ret = in.resolve(sig.Ret)
		if _, opaque := sig.Ret.(*syntax.ImplTraitType); opaque {
			// The hidden type: fixed by the first returned value, which
			// every later one must match.
			in.ret = newVar(litNone)
		}
	}
	var bodyExp *term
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
	if ck.inferredLocals == nil {
		ck.inferredLocals = map[*syntax.IdentPat]*Ty{}
	}
	for p, pt := range in.patTerms {
		if ty := toTy(pt, 0); ty != nil {
			ck.inferredLocals[p] = ty
		}
	}
	if ck.inferredExprs == nil {
		ck.inferredExprs = map[syntax.Expr]*Ty{}
	}
	for e, et := range in.exprTerms {
		if ty := toTy(et, 0); ty != nil {
			ck.inferredExprs[e] = ty
		}
	}
	return in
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
			if v := find(a.t); v.k == tVar && v.bounded && !a.eager {
				code = "E0283"
			}
			switch {
			case a.name == "" && !a.wild:
				in.report(a.pos, code, "type annotations needed")
			case find(a.t).k == tVar:
				in.report(a.pos, code, "type annotations needed")
			default:
				in.report(a.pos, "E0282", "type annotations needed for `%s`", termString(a.t))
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
}

// ambigInit reports whether e takes no input that could fix its type.
func (in *inferer) ambigInit(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.ParenExpr:
		return in.ambigInit(e.X)
	case *syntax.CallExpr:
		// `Vec::new()`, also `B(PhantomData)`: every argument is itself
		// ambiguous, so none can fix the result's type parameters.
		for _, a := range e.Args {
			if !in.ambigArg(a) {
				return false
			}
		}
		return in.ambigInit(e.Fn)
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
				return false // explicit arguments may fix const or type parameters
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
	if t.k == tFn {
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
// `std::default::Default::default()`) with no type given.
func isDefaultCall(e syntax.Expr) bool {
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
// block-scoped names the checker's resolution may not see.
func declaresTypes(body *syntax.BlockExpr) bool {
	found := false
	visitSyntax(body, func(n any) bool {
		if found {
			return false
		}
		if is, ok := n.(*syntax.ItemStmt); ok {
			switch is.Item.(type) {
			case *syntax.TypeAliasItem, *syntax.StructItem, *syntax.EnumItem, *syntax.UseItem, *syntax.TraitItem, *syntax.MacroRulesItem:
				found = true
			}
		}
		return true
	})
	return found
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
			in.pat(p, r.args[0], m)
			return
		}
	}
	switch p := p.(type) {
	case *syntax.IdentPat:
		if !ck.in.identIsBinding(p, ck.frame()) {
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
	case *syntax.ParenPat:
		in.pat(p.Elem, t, mode)
	case *syntax.RefPat:
		r := find(t)
		if r.k == tRef {
			in.pat(p.Elem, r.args[0], ibVal)
		} else {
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
		if def == nil || hasRest(p.Elems) || len(fields) != len(p.Elems) {
			for _, e := range p.Elems {
				in.pat(e, errT, mode)
			}
			return
		}
		it, sub := instance(def)
		in.try(t, it)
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
		if def != nil {
			var it *term
			it, sub = instance(def)
			in.try(t, it)
		}
		for _, f := range p.Fields {
			ft := errT
			if def != nil {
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
		if r.k == tArray || r.k == tSlice {
			elem = r.args[0]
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
						a = &ambig{pos: p.Pos, t: t, wild: true}
					}
				case *syntax.TuplePat:
					if !placeholder {
						a = &ambig{pos: patStart(p), t: t}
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
				in.ambigs = append(in.ambigs, &ambig{pos: startPos(s.Expr), t: t})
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
		if l, ok := e.Len.(*syntax.LitExpr); ok && l.Kind == syntax.LitInt && l.UOK {
			n = int(l.U)
		}
		return &term{k: tArray, args: []*term{elem}, n: n}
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
			if r := find(x); r.k == tCon && r.def == boolDef || isIntCon(r) || r.k == tVar && r.lit == litInt {
				return x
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
				if !destructuring(e.L) {
					in.coerce(r, l, startPos(e.R))
				}
			}
		} else if numeric(l) && numeric(r) && e.Op != "<<=" && e.Op != ">>=" {
			in.try(l, r)
		}
		return unitT
	case *syntax.CastExpr:
		in.expr(e.X)
		return in.resolve(e.Type)
	case *syntax.TypeAscribeExpr:
		in.expr(e.X)
		return in.resolve(e.Type)
	case *syntax.BlockExpr:
		if e.Async || e.Const {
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
			in.coerce(in.expr(e.X), in.ret, startPos(e.X))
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
		in.expr(e.Index)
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
		return elem
	case *syntax.StructExpr:
		return in.structLit(e, exp)
	case *syntax.TryExpr:
		x := find(in.expr(e.X))
		if x.k == tCon && (x.def == resultDef || x.def == optionDef) && len(x.args) > 0 {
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
		return errT
	case *syntax.MacroExpr:
		var x syntax.Expr
		in.expand(func() { x = ck.in.expandExprMacro(e.Mac, ck.frame()) })
		if x == nil {
			return errT
		}
		return in.exprExp(x, exp)
	case *syntax.BuiltinExpr:
		return in.builtin(e, exp)
	case *syntax.FormatArgsExpr:
		in.exprs(e.Args)
		return errT
	case *syntax.AwaitExpr:
		in.expr(e.X)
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
		}
	case r.k == tCon && r.def == vecDef && len(r.args) > 0:
		return r.args[0]
	case r.k == tCon && r.def == iterDef && len(r.args) > 0:
		return r.args[0]
	}
	return errT
}

func (in *inferer) path(e *syntax.PathExpr) *term {
	ck := in.ck
	p := e.Path
	if p == nil || len(p.Segments) == 0 || p.QSelf != nil {
		return errT
	}
	if len(p.Segments) == 1 && !p.Global && p.Segments[0].Args == nil {
		if t := in.lookup(p.Segments[0].Name, p.Segments[0].Mark); t != nil {
			return t
		}
	}
	if t := in.paramAssocFn(p); t != nil {
		return t
	}
	if t := in.stdPath(p); t != nil {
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
		if d.Item == nil || d.Item.Sig.Async || d.Trait != nil {
			return errT
		}
		params, ret, sub, ok := in.fnInstance(d, last.Args)
		if !ok {
			return errT
		}
		t := &term{k: tFn, args: append(params, ret), id: d}
		in.unconstrainedParams(d, last, startPos(e), sub)
		if obls := in.boundObligations(d, sub); len(obls) > 0 {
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
		// `Type::f` naming a function of an inherent impl of a user type.
		fd := ck.inherentFn(d)
		if fd == nil || fd.Item == nil || fd.Item.Sig.Async {
			return errT
		}
		params, ret, sub, ok := in.fnInstance(fd, last.Args)
		if !ok {
			return errT
		}
		in.try(in.implSelf(fd, sub), in.fromTy(d.Ty, nil))
		if len(rp.Segments) >= 2 && rp.Segments[len(rp.Segments)-2].Args == nil {
			in.unconstrainedImplParams(fd, startPos(e), sub)
		}
		in.unconstrainedParams(fd, last, startPos(e), sub)
		t := &term{k: tFn, args: append(params, ret), id: fd}
		if obls := in.boundObligations(fd, sub); len(obls) > 0 {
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
	if d.Mod == nil || d.Mod.Crate != ck.in.g.main {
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
			if td == nil || td.Item == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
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
	return &term{k: tFn, args: append(args, in.fromTy(r, sub)), id: found}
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
	if exp != nil {
		in.try(ret, exp) // the expected type flows into the arguments
	}
	obls := in.fnObls[f]
	callPos := startPos(e.Fn)
	for i, a := range e.Args {
		in.coerceArg(in.exprExp(a, f.args[i]), f.args[i], a, callPos)
		in.selectImpls(obls)
	}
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
	base := in.autoderef(recv)
	if e.Method == "clone" && len(e.Args) == 0 && !ck.in.g.userMethods["clone"] && !in.cloneBounded() {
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
		if m != nil && m.fn != nil && m.fn.Impl != nil && m.fn.Item != nil && !m.fn.Item.Sig.Async && m.fn.Mod != nil && m.fn.Mod.Crate == ck.in.g.main {
			fd = m.fn
		}
	}
	if fd == nil {
		if t := in.stdMethod(e, recv); t != nil {
			return t
		}
		in.exprs(e.Args)
		return errT
	}
	params, ret, sub, ok := in.fnInstance(fd, e.Turbo)
	if !ok || len(params) != len(e.Args)+1 {
		in.exprs(e.Args)
		return errT
	}
	if !in.try(in.implSelf(fd, sub), base) {
		in.exprs(e.Args)
		return errT
	}
	for i, a := range e.Args {
		in.coerceArg(in.exprExp(a, params[i+1]), params[i+1], a, e.Pos)
	}
	return ret
}

func (in *inferer) field(e *syntax.FieldExpr) *term {
	x := in.autoderef(in.expr(e.X))
	switch x.k {
	case tTuple:
		if i, err := strconvAtoi(e.Name); err == nil && i < len(x.args) {
			return x.args[i]
		}
	case tCon:
		d := x.def
		if d.Kind != TDStruct || d.Mod == nil || d.Mod.Crate != in.ck.in.g.main {
			return errT
		}
		i, ok := d.FieldIdx[e.Name]
		if !ok {
			return errT
		}
		if f := &d.Fields[i]; f.Private && !in.ck.mod.within(d.Mod) {
			// Inaccessible here: autoderef may go on to a Deref target's
			// field of that name (and without one the checker reports E0616).
			return errT
		}
		sub := map[string]*term{}
		for j, g := range d.Generics {
			if j < len(x.args) {
				sub[g] = x.args[j]
			}
		}
		return in.fieldTerm(d, &d.Fields[i], sub)
	}
	return errT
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
	if def == nil || def.Mod == nil || def.Mod.Crate != ck.in.g.main {
		for _, f := range e.Fields {
			in.expr(f.Value)
		}
		if e.Base != nil {
			in.expr(e.Base)
		}
		return errT
	}
	it, sub := instance(def)
	if e.Path != nil && len(e.Path.Segments) > 0 {
		in.typeArgs(it, e.Path.Segments[len(e.Path.Segments)-1].Args)
	}
	if p := e.Path; p != nil && len(p.Segments) == 1 && p.Segments[0].Name == "Self" && p.Segments[0].Args == nil {
		// `Self { .. }` has the impl's self type, arguments included.
		if st := ck.selfTy; st.known() && st.Def == def {
			in.try(it, in.fromTy(st, in.sub))
		}
	}
	if exp != nil {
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
		in.try(in.expr(e.Base), it)
	}
	return it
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
		params[i] = newVar(litNone)
		if p.Type != nil {
			params[i] = in.resolve(p.Type)
		} else if want != nil {
			params[i] = want.args[i]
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
	body := in.expr(e.Body)
	if !e.Async {
		in.coerce(body, ret, startPos(e.Body))
	}
	in.ret, in.loops = savedRet, savedLoops
	in.locals = in.locals[:mark]
	if e.Async {
		return errT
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
		in.exprs(e.Fmt.Args)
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
		return &term{k: tNever}
	case "print", "println", "eprint", "eprintln", "assert", "assert_cmp", "debug_assert":
		return unitT
	}
	return errT
}

// isUnitTerm reports whether t is `()`.
func isUnitTerm(t *term) bool {
	x := find(t)
	return x.k == tTuple && len(x.args) == 0
}
