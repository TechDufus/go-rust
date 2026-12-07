package interp

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/TechDufus/go-rust/syntax"
)

// Returning references or values borrowing local data, by-value parameters,
// or non-promoted temporaries (E0515, and E0713 when borrowing a field of a
// value whose type implements Drop).

type escapeHit struct {
	pos  syntax.Pos
	code string
	msg  string
}

// resolveSelfAssoc resolves `Self::Assoc` against the enclosing trait impl's
// associated type items when available, returning t unchanged otherwise.
func (ck *checker) resolveSelfAssoc(t syntax.Type) syntax.Type {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || pt.Path.Global || len(pt.Path.Segments) != 2 ||
		pt.Path.Segments[0].Name != "Self" || ck.curImpl == nil {
		return t
	}
	name := pt.Path.Segments[1].Name
	for _, it := range ck.curImpl.Items {
		if ta, ok := it.(*syntax.TypeAliasItem); ok && ta.Name == name && ta.Type != nil {
			return ta.Type
		}
	}
	return t
}

// tyHasRawPtr reports whether a resolved type contains a raw pointer.
func tyHasRawPtr(t *Ty, depth int) bool {
	if !t.known() || depth > 8 {
		return false
	}
	if t.Def == ptrDef {
		return true
	}
	for _, a := range t.Args {
		if tyHasRawPtr(a, depth+1) {
			return true
		}
	}
	return false
}

// syntaxTyHasRawPtr reports whether a written type mentions a raw pointer.
func syntaxTyHasRawPtr(t syntax.Type) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if _, ok := n.(*syntax.PtrType); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

// implTraitHasNamedLifetime reports whether `impl Trait...` mentions a named
// lifetime (either as `+ 'a` or as a lifetime argument of a trait bound).
// Without one, rustc requires `'static` and emits E0597 rather than E0515.
func implTraitHasNamedLifetime(it *syntax.ImplTraitType) bool {
	for _, b := range it.Bounds {
		if b.Trait == nil {
			if b.Lifetime != "" && b.Lifetime != "'_" && b.Lifetime != "'static" {
				return true
			}
			continue
		}
		for _, seg := range b.Trait.Segments {
			if seg.Args == nil {
				continue
			}
			for _, a := range seg.Args.Args {
				if a.Lifetime != "" && a.Lifetime != "'_" && a.Lifetime != "'static" {
					return true
				}
				if a.Type != nil && len(namedLifetimes(a.Type, nil)) > 0 {
					return true
				}
			}
		}
	}
	return false
}

// checkEscape reports E0515 (or E0713 for a field borrow of a Drop local) when
// a function or closure returns a reference or value borrowing one of its own
// locals, by-value parameters, or non-promoted temporaries.
func (ck *checker) checkEscape(e syntax.Expr) {
	if e == nil || ck.flow.moved == nil {
		return
	}
	minVar := 0
	inClosure := len(ck.closureMarks) > 0
	if inClosure {
		minVar = ck.closureMarks[len(ck.closureMarks)-1].mark
	}
	if ck.retTy.known() && (isUnitTy(ck.retTy) || isNever(ck.retTy) || scalarTy(ck.retTy)) {
		return
	}
	if tyHasRawPtr(ck.retTy, 0) || syntaxTyHasRawPtr(ck.retSyntax) {
		return
	}
	if inClosure && ck.closureRetRaw {
		return
	}
	if !inClosure {
		if it, ok := unparenType(ck.retSyntax).(*syntax.ImplTraitType); ok && !implTraitHasNamedLifetime(it) {
			ck.checkImplTraitReturnEscape(e)
			return // `-> impl Trait` without a named lifetime reports E0597, not E0515
		}
	}
	if hit := ck.findEscape(e, minVar, 0, true); hit != nil {
		ck.errorf(hit.pos, hit.code, "%s", hit.msg)
	}
}

// checkTryEscape reports E0515 when `Err(val)?` returns an error carrying a
// borrow of a local/temporary into a function returning `Result<_, E>` whose
// error type is a reference or carries a lifetime (not an owned type converted
// via `From::from`).
func (ck *checker) checkTryEscape(e *syntax.TryExpr) {
	if ck.flow.moved == nil || ck.retSyntax == nil {
		return
	}
	errTy := resultErrSyntax(ck.retSyntax)
	if errTy == nil {
		return
	}
	// Only judge when the return Result's error type is a reference (or carries
	// a lifetime), so `Err(&s[..])?` into `Result<(), String>` via `From` is
	// never rejected.
	if _, isRef := unparenType(errTy).(*syntax.RefType); !isRef && len(namedLifetimes(errTy, nil)) == 0 {
		return
	}
	if syntaxTyHasRawPtr(errTy) {
		return
	}
	minVar := 0
	if len(ck.closureMarks) > 0 {
		minVar = ck.closureMarks[len(ck.closureMarks)-1].mark
	}
	x := unparenExpr(e.X)
	if call, ok := x.(*syntax.CallExpr); ok && len(call.Args) == 1 {
		if pe, ok := call.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 &&
			pe.Path.Segments[len(pe.Path.Segments)-1].Name == "Err" {
			if hit := ck.findEscape(call.Args[0], minVar, 0, false); hit != nil {
				ck.errorf(startPos(e.X), hit.code, "%s", hit.msg)
			}
			return
		}
	}
}

// resultErrSyntax extracts the error type `E` from a written `Result<T, E>`.
func resultErrSyntax(t syntax.Type) syntax.Type {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Result" || last.Args == nil || last.Args.Paren {
		return nil
	}
	var tys []syntax.Type
	for _, a := range last.Args.Args {
		if a.Type != nil {
			tys = append(tys, a.Type)
		}
	}
	if len(tys) == 2 {
		return tys[1]
	}
	return nil
}

// findEscape checks whether the value produced by e escapes a borrow of a
// variable in ck.vars[minVar:] or a non-promoted temporary.
func (ck *checker) findEscape(e syntax.Expr, minVar int, depth int, topLevel bool) *escapeHit {
	if e == nil || depth > 12 {
		return nil
	}
	e = unparenExpr(e)
	switch x := e.(type) {
	case *syntax.RefExpr:
		return ck.refEscape(x, minVar, topLevel)

	case *syntax.PathExpr:
		return ck.varEscape(x, minVar, topLevel)

	case *syntax.TupleExpr:
		var tupleRet []syntax.Type
		if topLevel {
			if tt, ok := unparenType(ck.retSyntax).(*syntax.TupleType); ok {
				tupleRet = tt.Elems
			}
		}
		for idx, el := range x.Elems {
			if idx < len(tupleRet) && syntaxTyHasRawPtr(tupleRet[idx]) {
				continue
			}
			// Check `&ref_param` inside a tuple whose matching return slot is `&&T`.
			if idx < len(tupleRet) && isRefToRefSyntax(tupleRet[idx]) {
				if hit := ck.refToRefEscape(el, minVar); hit != nil {
					return hit
				}
			}
			if hit := ck.findEscape(el, minVar, depth+1, false); hit != nil {
				return &escapeHit{pos: e.ExprPos(), code: hit.code, msg: hit.msg}
			}
		}

	case *syntax.ArrayExpr:
		for _, el := range x.Elems {
			if hit := ck.findEscape(el, minVar, depth+1, false); hit != nil {
				return &escapeHit{pos: e.ExprPos(), code: hit.code, msg: hit.msg}
			}
		}

	case *syntax.StructExpr:
		return ck.structEscape(x, minVar, depth)

	case *syntax.CastExpr:
		if isPtrType(x.Type) {
			return nil
		}
		if hit := ck.findEscape(x.X, minVar, depth+1, topLevel); hit != nil {
			return &escapeHit{pos: startPos(x.X), code: hit.code, msg: hit.msg}
		}

	case *syntax.CallExpr:
		return ck.callEscape(x, minVar, depth)

	case *syntax.MethodCallExpr:
		return ck.methodEscape(x, minVar, depth)

	case *syntax.MatchExpr, *syntax.IfExpr, *syntax.BlockExpr:
		if loans := ck.exprLoans[x]; len(loans) > 0 {
			return ck.escapeFromLoans(loans, e.ExprPos(), minVar, x, topLevel)
		}

	case *syntax.FormatArgsExpr:
		return ck.formatArgsEscape(x, e.ExprPos(), minVar)

	case *syntax.MacroExpr:
		if p := x.Mac.Path; p != nil && len(p.Segments) > 0 {
			switch p.Segments[len(p.Segments)-1].Name {
			case "format_args", "const_format_args":
				var ex syntax.Expr
				ck.guard(func() { ex = ck.in.expandExprMacro(x.Mac, ck.frame()) })
				if fa, ok := ex.(*syntax.FormatArgsExpr); ok {
					return ck.formatArgsEscape(fa, e.ExprPos(), minVar)
				}
			}
		}
	}
	return nil
}

// refEscape checks `&expr` / `&mut expr`.
func (ck *checker) refEscape(re *syntax.RefExpr, minVar int, topLevel bool) *escapeHit {
	if re.Raw {
		return nil
	}
	if v := ck.escapingLocal(re, true); v != nil {
		// Borrowing a field of a local/param whose type (or an intermediate
		// struct field type) directly implements Drop is E0713 in rustc.
		if ck.hasDropOnFieldPath(re.X, v) {
			return &escapeHit{
				pos:  re.ExprPos(),
				code: "E0713",
				msg:  "borrow may still be in use when destructor runs",
			}
		}
		if v.param {
			return &escapeHit{
				pos:  re.ExprPos(),
				code: "E0515",
				msg:  fmt.Sprintf("cannot return reference to function parameter `%s`", v.name),
			}
		}
		return &escapeHit{
			pos:  re.ExprPos(),
			code: "E0515",
			msg:  fmt.Sprintf("cannot return reference to local variable `%s`", v.name),
		}
	}
	// `&x` of a reference variable `x: &T` borrows the local slot `x` itself
	// when no deref coercion can turn `&&T` into `&T`.
	if (topLevel && ck.retIsRefToRef()) || (len(ck.closureMarks) > 0 && ck.closureNoCoerce) {
		if hit := ck.refToRefEscape(re, minVar); hit != nil {
			return hit
		}
	}
	// `&r[0]` / `&*r` / `&r.f` where `r` holds a loan of a local (e.g. a
	// slice binding from a match arm).
	if loans := ck.loansOf(re, 0); len(loans) > 0 {
		if hit := ck.escapeFromLoans(loans, re.ExprPos(), minVar, re, topLevel); hit != nil {
			return hit
		}
	}
	if ck.returnedTempAny(re) {
		return &escapeHit{
			pos:  re.ExprPos(),
			code: "E0515",
			msg:  "cannot return reference to temporary value",
		}
	}
	return nil
}

// hasDropOnFieldPath reports whether e accesses a field of local/param v
// through a user type that directly implements Drop (`&local.inner` where
// `impl Drop for Local`).
func (ck *checker) hasDropOnFieldPath(e syntax.Expr, v *checkVar) bool {
	if !v.ty.known() {
		return false
	}
	hasField := false
	for cur := unparenExpr(e); ; {
		switch x := cur.(type) {
		case *syntax.FieldExpr:
			hasField = true
			if bt := derefBase(ck.exprTys[x.X]); bt.known() && ck.implementsDrop(bt.Def) {
				return true
			}
			cur = unparenExpr(x.X)
		case *syntax.IndexExpr:
			cur = unparenExpr(x.X)
		case *syntax.UnaryExpr:
			if x.Op == "*" {
				cur = unparenExpr(x.X)
				continue
			}
			return false
		default:
			if !hasField {
				return false
			}
			bt := v.ty
			for bt.known() && bt.Def == boxDef {
				bt = bt.arg(0)
			}
			return bt.known() && ck.implementsDrop(bt.Def)
		}
	}
}

// refToRefEscape reports E0515 when e is `&x` of a bare variable x >= minVar
// (including a reference parameter/local `x: &T`) in a position where `&&T`
// cannot deref-coerce to `&T`.
func (ck *checker) refToRefEscape(e syntax.Expr, minVar int) *escapeHit {
	re, ok := unparenExpr(e).(*syntax.RefExpr)
	if !ok || re.Raw {
		return nil
	}
	pe, ok := unparenExpr(re.X).(*syntax.PathExpr)
	if !ok {
		return nil
	}
	i := ck.varIdx(pe)
	if i < minVar {
		return nil
	}
	v := &ck.vars[i]
	if v.param {
		return &escapeHit{
			pos:  re.ExprPos(),
			code: "E0515",
			msg:  fmt.Sprintf("cannot return value referencing function parameter `%s`", v.name),
		}
	}
	return &escapeHit{
		pos:  re.ExprPos(),
		code: "E0515",
		msg:  fmt.Sprintf("cannot return value referencing local variable `%s`", v.name),
	}
}

// isRefToRefSyntax reports whether t is written `&&T` (a reference to a reference).
func isRefToRefSyntax(t syntax.Type) bool {
	rt, ok := unparenType(t).(*syntax.RefType)
	if !ok {
		return false
	}
	_, inner := unparenType(rt.Elem).(*syntax.RefType)
	return inner
}

// retIsRefToRef reports whether the current function's return type is `&&T`.
func (ck *checker) retIsRefToRef() bool {
	if isRefToRefSyntax(ck.retSyntax) {
		return true
	}
	return ck.retTy.known() && ck.retTy.Def == refDef && ck.retTy.arg(0).known() && ck.retTy.arg(0).Def == refDef
}

// varEscape checks returning a local variable `x` directly.
func (ck *checker) varEscape(pe *syntax.PathExpr, minVar int, topLevel bool) *escapeHit {
	i := ck.varIdx(pe)
	if i < minVar {
		return nil
	}
	v := &ck.vars[i]
	if v.paramRef {
		return &escapeHit{
			pos:  pe.ExprPos(),
			code: "E0515",
			msg:  "cannot return value referencing function parameter",
		}
	}
	if v.tempAt.Line > 0 {
		return &escapeHit{
			pos:  pe.ExprPos(),
			code: "E0515",
			msg:  "cannot return value referencing temporary value",
		}
	}
	if loans := ck.heldLoans(i); len(loans) > 0 {
		return ck.escapeFromLoans(loans, pe.ExprPos(), minVar, pe, topLevel)
	}
	return nil
}

// escapeFromLoans checks whether any loan in loans targets an owned local or
// by-value parameter in ck.vars[minVar:] whose data cannot escape.
func (ck *checker) escapeFromLoans(loans []loan, pos syntax.Pos, minVar int, expr syntax.Expr, topLevel bool) *escapeHit {
	// If expr has type `&&T` and is returned directly where `&T` is expected
	// (not `&&T`), deref coercion can drop the outer borrow (`let r = &v.0; r`
	// where `v.0: &'a i32`).
	if topLevel && !ck.retIsRefToRef() && expr != nil {
		if et := ck.exprTys[expr]; et.known() && et.Def == refDef && et.arg(0).known() && et.arg(0).Def == refDef {
			return nil
		}
	}
	for _, l := range loans {
		if l.target < minVar || l.target >= len(ck.vars) {
			continue
		}
		v := &ck.vars[l.target]
		if !ck.loanPlaceOwned(v.ty, l.path) {
			continue
		}
		if v.param {
			return &escapeHit{
				pos:  pos,
				code: "E0515",
				msg:  fmt.Sprintf("cannot return value referencing function parameter `%s`", v.name),
			}
		}
		return &escapeHit{
			pos:  pos,
			code: "E0515",
			msg:  fmt.Sprintf("cannot return value referencing local variable `%s`", v.name),
		}
	}
	return nil
}

// loanPlaceOwned reports whether borrowing path within a variable of type ty
// certainly borrows data owned by that variable (not data behind a reference
// stored in it, such as `Box<&'a T>`, `Vec<&'a T>`, or a `&'a T` field).
func (ck *checker) loanPlaceOwned(ty *Ty, path []string) bool {
	if ty == nil {
		return false
	}
	if ty.K == TyParam {
		return len(path) == 0
	}
	if !ty.known() || ty.Def == refDef || ty.Def == ptrDef {
		return false
	}
	cur := ty
	for _, step := range path {
		if !cur.known() {
			return false
		}
		switch {
		case step == "*":
			if cur.Def != boxDef {
				return false
			}
			cur = cur.arg(0)
			if cur == nil {
				return false
			}
			if cur.K == TyDyn {
				return true
			}
			if !cur.known() || cur.Def == refDef || cur.Def == ptrDef {
				return false
			}
		case step == "[_]":
			if cur.Def == vecDef || cur.Def == arrayDef || cur.Def == sliceDef {
				cur = cur.arg(0)
			} else if cur.Def == stringDef || cur.Def == strDef {
				return true
			} else {
				return false
			}
			if !cur.known() || cur.Def == refDef || cur.Def == ptrDef {
				return false
			}
		default:
			if cur.Def.Kind != TDStruct {
				return false
			}
			idx, ok := cur.Def.FieldIdx[step]
			if !ok || idx >= len(cur.Def.Fields) {
				return false
			}
			ft := ck.fieldTyOf(cur, idx)
			if !ft.known() || ft.Def == refDef || ft.Def == ptrDef {
				return false
			}
			cur = ft
		}
	}
	// Whole-container borrows of `Box<&T>` or `Vec<&T>` can deref-coerce or
	// yield `&T` references to outer data; skip them conservatively.
	if cur.known() && (cur.Def == boxDef || cur.Def == vecDef) {
		if el := cur.arg(0); el.known() && (el.Def == refDef || el.Def == ptrDef) {
			return false
		}
	}
	return true
}

// fieldTyOf resolves the type of field idx of struct type t.
func (ck *checker) fieldTyOf(t *Ty, idx int) *Ty {
	if !t.known() || idx < 0 || idx >= len(t.Def.Fields) {
		return nil
	}
	var ft *Ty
	ck.quiet(func() { ft = ck.in.resolveTyIn(t.Def.Fields[idx].Type, t.Def.Mod, nil, nil) })
	return ft
}

// isStaticRefSyntax reports whether a field's declared type is `&'static T`.
func isStaticRefSyntax(t syntax.Type) bool {
	rt, ok := unparenType(t).(*syntax.RefType)
	return ok && rt.Lifetime == "'static"
}

// structEscape checks a struct literal `S { f: val, ... }`.
func (ck *checker) structEscape(x *syntax.StructExpr, minVar int, depth int) *escapeHit {
	var d *TypeDef
	var v *VariantDef
	ck.quiet(func() { d, v, _ = ck.in.resolveStructPath(x.Path, ck.frame()) })
	var fields []FieldDef
	if v != nil {
		fields = v.Fields
	} else if d != nil {
		fields = d.Fields
	} else {
		return nil
	}
	for _, f := range x.Fields {
		for _, fd := range fields {
			if fd.Name != f.Name {
				continue
			}
			if isPtrType(fd.Type) {
				break
			}
			// A temporary placed directly into a `&'static` struct field is
			// rejected as E0716 at the field site, not E0515 on return.
			if isStaticRefSyntax(fd.Type) {
				if re, ok := unparenExpr(f.Value).(*syntax.RefExpr); ok && ck.returnedTempAny(re) {
					break
				}
			}
			if hit := ck.findEscape(f.Value, minVar, depth+1, false); hit != nil {
				return &escapeHit{pos: x.ExprPos(), code: hit.code, msg: hit.msg}
			}
		}
	}
	return nil
}

// callEscape checks function, constructor, wrapper, and closure calls.
func (ck *checker) callEscape(x *syntax.CallExpr, minVar int, depth int) *escapeHit {
	fnExpr := unparenExpr(x.Fn)
	// Immediate call of an async closure: `(async [move] || x)()`.
	if cl, ok := fnExpr.(*syntax.ClosureExpr); ok && cl.Async {
		if name, ok := ck.asyncClosureCapturesLocal(cl, minVar); ok {
			if cl.Move {
				return &escapeHit{pos: x.ExprPos(), code: "E0515", msg: "cannot return value referencing temporary value"}
			}
			return &escapeHit{pos: x.ExprPos(), code: "E0515", msg: fmt.Sprintf("cannot return value referencing local variable `%s`", name)}
		}
		return nil
	}
	// Call through a closure (direct, local, or tuple field like `p.1(&z)`).
	if cl, v := ck.resolveCalledClosure(fnExpr); cl != nil {
		if v != nil && v.monoEscaped != nil {
			if v.monoEscaped.param {
				return &escapeHit{pos: x.ExprPos(), code: "E0515", msg: fmt.Sprintf("cannot return value referencing function parameter `%s`", v.monoEscaped.name)}
			}
			return &escapeHit{pos: x.ExprPos(), code: "E0515", msg: fmt.Sprintf("cannot return value referencing local variable `%s`", v.monoEscaped.name)}
		}
		if k := closureReturnsParam(cl); k >= 0 && k < len(x.Args) {
			if hit := ck.findEscape(x.Args[k], minVar, depth+1, false); hit != nil {
				return &escapeHit{pos: x.ExprPos(), code: hit.code, msg: hit.msg}
			}
		}
		return nil
	}
	pe, ok := fnExpr.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return nil
	}
	// Std wrappers that preserve the inner value's loans: Box::new, Rc::new,
	// Arc::new, Pin::new, Cow::from, Cow::Borrowed.
	if len(x.Args) == 1 && isLoanPreservingStdCtor(pe.Path) {
		if hit := ck.findEscape(x.Args[0], minVar, depth+1, false); hit != nil {
			return &escapeHit{pos: x.ExprPos(), code: hit.code, msg: hit.msg}
		}
		return nil
	}
	// User tuple-struct or enum variant constructor.
	if pe.Path.QSelf == nil && !(len(pe.Path.Segments) == 1 && !pe.Path.Global && ck.hasVar(pe.Path.Segments[0].Name)) {
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		switch c := ent.(type) {
		case *VariantDef:
			if c.Kind == syntax.TupleFields {
				return ck.ctorEscape(x, c.Fields, minVar, depth)
			}
		case *TypeDef:
			if c.Kind == TDStruct && c.SKind == syntax.TupleFields {
				return ck.ctorEscape(x, c.Fields, minVar, depth)
			}
		}
	}
	// User free function call.
	fd := ck.calledFn(x)
	if fd == nil {
		return nil
	}
	for _, pi := range ck.escapeValueSources(&fd.Item.Sig) {
		if pi < len(x.Args) {
			if hit := ck.findEscape(x.Args[pi], minVar, depth+1, false); hit != nil {
				return &escapeHit{pos: x.ExprPos(), code: hit.code, msg: hit.msg}
			}
		}
	}
	return nil
}

// ctorEscape checks arguments of a tuple-struct or enum variant constructor.
func (ck *checker) ctorEscape(x *syntax.CallExpr, fields []FieldDef, minVar int, depth int) *escapeHit {
	for i, a := range x.Args {
		if i < len(fields) {
			if isPtrType(fields[i].Type) {
				continue
			}
			if isStaticRefSyntax(fields[i].Type) {
				if re, ok := unparenExpr(a).(*syntax.RefExpr); ok && ck.returnedTempAny(re) {
					continue
				}
			}
		}
		if hit := ck.findEscape(a, minVar, depth+1, false); hit != nil {
			return &escapeHit{pos: x.ExprPos(), code: hit.code, msg: hit.msg}
		}
	}
	return nil
}

// isLoanPreservingStdCtor reports whether p names Box::new, Rc::new, Arc::new,
// Pin::new, Cow::from, or Cow::Borrowed.
func isLoanPreservingStdCtor(p *syntax.Path) bool {
	if p == nil || p.QSelf != nil || len(p.Segments) < 2 {
		return false
	}
	n := len(p.Segments)
	ty, fn := p.Segments[n-2].Name, p.Segments[n-1].Name
	switch ty {
	case "Box", "Rc", "Arc", "Pin":
		return fn == "new"
	case "Cow":
		return fn == "from" || fn == "Borrowed"
	}
	return false
}

// escapeValueSources extends valueSources with lifetime elision into a user
// struct/enum return type that takes a single lifetime parameter:
// `fn make_a(p: &dyn X) -> A` where `struct A<'r> { ... }`.
func (ck *checker) escapeValueSources(sig *syntax.FnSig) []int {
	if out := valueSources(sig); len(out) > 0 {
		return out
	}
	if sig.SelfParam != nil && (sig.SelfParam.Ref || sig.SelfParam.Type != nil) {
		return nil // elided output lifetime comes from self, not a param
	}
	if !ck.retHasElidedStructLifetime(sig.Ret) {
		return nil
	}
	n, which := 0, -1
	for i, p := range sig.Params {
		if c := lifetimeUses(p.Type, ""); c > 0 {
			n += c
			which = i
		}
	}
	if n == 1 {
		return []int{which}
	}
	return nil
}

// retHasElidedStructLifetime reports whether t is a path to a user struct/enum
// with at least one lifetime parameter whose lifetime is elided (`A` or `A<'_>`).
func (ck *checker) retHasElidedStructLifetime(t syntax.Type) bool {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
		return false
	}
	var gps []syntax.GenericParam
	switch it := td.Item.(type) {
	case *syntax.StructItem:
		gps = it.Generics.Params
	case *syntax.EnumItem:
		gps = it.Generics.Params
	}
	hasLt := false
	for _, g := range gps {
		if g.Kind == syntax.LifetimeParam {
			hasLt = true
			break
		}
	}
	if !hasLt {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil {
		return true
	}
	for _, a := range last.Args.Args {
		if a.Lifetime == "'_" {
			return true
		}
	}
	return false
}

// methodEscape checks method calls that borrow an owned local/param or forward
// a borrow from their receiver or arguments.
func (ck *checker) methodEscape(x *syntax.MethodCallExpr, minVar int, depth int) *escapeHit {
	// `(&x).clone()` when `Clone for &T` copies the reference.
	if ck.cloneOfRef(x) != nil {
		if hit := ck.findEscape(x.Recv, minVar, depth+1, false); hit != nil {
			return &escapeHit{pos: startPos(x), code: hit.code, msg: hit.msg}
		}
		return nil
	}
	// `cow.to_owned()` on `Cow<'a, B>` clones the `Cow`, keeping its borrow.
	if x.Method == "to_owned" && len(x.Args) == 0 {
		isCow := false
		if rt := stripRefs(ck.exprTys[x.Recv]); rt.known() && rt.Def.Name == "Cow" {
			isCow = true
		} else if i := ck.varIdx(unparenExpr(x.Recv)); i >= 0 && ck.vars[i].isCow {
			isCow = true
		}
		if isCow {
			if hit := ck.findEscape(x.Recv, minVar, depth+1, false); hit != nil {
				return &escapeHit{pos: startPos(x), code: hit.code, msg: hit.msg}
			}
			return nil
		}
	}
	// Lazy iterator adapters (`y.iter().map(...)`, `.filter(...)`, etc.) wrap
	// the inner iterator and keep its borrow alive. Guard against user methods
	// sharing an adapter name (e.g. `D(&t).take()`).
	if iterAdapters[x.Method] && ck.isIterChainExpr(x.Recv) {
		if hit := ck.findEscape(x.Recv, minVar, depth+1, false); hit != nil {
			return &escapeHit{pos: startPos(x), code: hit.code, msg: hit.msg}
		}
		return nil
	}
	// `.collect()` on a borrowing iterator chain into a reference-holding type
	// (`raw_lines.iter().map(|l| l.trim()).collect()` -> `Vec<&'a str>`).
	if x.Method == "collect" && len(x.Args) == 0 {
		if hit := ck.collectEscape(x, minVar); hit != nil {
			return hit
		}
		return nil
	}
	// Borrowing method on an owned local/parameter (`y.iter()`, `x.borrowed()`,
	// `val.use_self()`, `s.as_str()`, etc.).
	if hit := ck.recvBorrowEscape(x, minVar); hit != nil {
		return hit
	}
	// User method forwarding an argument's borrow into the return value, or
	// tying an impl lifetime `'a` on `&self` to the returned reference.
	if sig := ck.resolvedMethodSig(x); sig != nil {
		for _, pi := range ck.escapeValueSources(sig) {
			if pi < len(x.Args) {
				if hit := ck.findEscape(x.Args[pi], minVar, depth+1, false); hit != nil {
					return &escapeHit{pos: startPos(x), code: hit.code, msg: hit.msg}
				}
			}
		}
		if hit := ck.implLifetimeArgEscape(x, sig, minVar, depth); hit != nil {
			return hit
		}
	}
	return nil
}

// isIterChainExpr reports whether e is a std iterator expression (a borrowing
// std iterator producer like `y.iter()` or a chain of std iterator adapters).
func (ck *checker) isIterChainExpr(e syntax.Expr) bool {
	for range 12 {
		mc, ok := unparenExpr(e).(*syntax.MethodCallExpr)
		if !ok {
			return false
		}
		if iterAdapters[mc.Method] {
			e = mc.Recv
			continue
		}
		if len(mc.Args) == 0 && (mc.Method == "iter" || mc.Method == "iter_mut" || mc.Method == "lines" ||
			mc.Method == "split_whitespace" || mc.Method == "chars" || mc.Method == "bytes" ||
			mc.Method == "keys" || mc.Method == "values" || mc.Method == "values_mut" || mc.Method == "drain") {
			return true
		}
		if mc.Method == "split" || mc.Method == "windows" || mc.Method == "chunks" || mc.Method == "chunks_mut" {
			return true
		}
		return false
	}
	return false
}

// intoIterElemTy returns the owned element type yielded by `recv` when `recv`
// is `src.into_iter()` on an owned `Vec<T>` (or `[T; N]` in edition 2021+).
func (ck *checker) intoIterElemTy(recv syntax.Expr) *Ty {
	mc, ok := unparenExpr(recv).(*syntax.MethodCallExpr)
	if !ok || mc.Method != "into_iter" || len(mc.Args) != 0 {
		return nil
	}
	st := ck.exprTys[mc.Recv]
	if !st.known() {
		return nil
	}
	if st.Def == vecDef && st.arg(0).known() {
		return st.arg(0)
	}
	if st.Def == arrayDef && ck.in.g.edition >= syntax.Edition2021 && st.arg(0).known() {
		return st.arg(0)
	}
	return nil
}

// recvBorrowEscape reports E0515 when `recv.method(..)` borrows an owned local
// or by-value parameter `recv` (including `Box<dyn Trait>` and `impl Trait for
// Box<dyn ...>`).
func (ck *checker) recvBorrowEscape(x *syntax.MethodCallExpr, minVar int) *escapeHit {
	i := ck.varIdx(unparenExpr(x.Recv))
	if i < minVar {
		return nil
	}
	v := &ck.vars[i]
	if !v.ty.known() || v.ty.Def == refDef || v.ty.Def == ptrDef {
		return nil
	}
	borrows := false
	switch {
	case ck.borrowsRecv(x):
		borrows = true
	case v.ty.Def == boxDef:
		borrows = ck.boxMethodBorrowsSelf(v.ty, x.Method)
	}
	if !borrows {
		return nil
	}
	if v.param {
		return &escapeHit{
			pos:  startPos(x),
			code: "E0515",
			msg:  fmt.Sprintf("cannot return value referencing function parameter `%s`", v.name),
		}
	}
	return &escapeHit{
		pos:  startPos(x),
		code: "E0515",
		msg:  fmt.Sprintf("cannot return value referencing local variable `%s`", v.name),
	}
}

// boxMethodBorrowsSelf reports whether calling method on an owned `Box<T>`
// (notably `Box<dyn Trait>`) resolves to a method taking `&self`/`&mut self`
// whose return type borrows `self`'s lifetime.
func (ck *checker) boxMethodBorrowsSelf(boxTy *Ty, method string) bool {
	if !boxTy.known() || boxTy.Def != boxDef {
		return false
	}
	inner := boxTy.arg(0)
	// Check trait impls written directly for `Box<dyn Trait>` (e.g.
	// `impl MyTrait for Box<dyn ObjectTrait<..>>`).
	for _, im := range ck.in.g.userImpls {
		f, ok := im.Fns[method]
		if !ok || f.Item == nil {
			continue
		}
		if !boxImplMatches(im, inner) {
			continue
		}
		if sigBorrowsSelfToRet(&f.Item.Sig) {
			return true
		}
	}
	// Check methods of `dyn Trait` (and its supertraits) called via Box autoderef.
	if inner != nil && inner.K == TyDyn {
		if sig := ck.dynTraitMethodSig(inner, method); sig != nil && sigBorrowsSelfToRet(sig) {
			return true
		}
	}
	return false
}

// boxImplMatches reports whether impl im is for `Box<...>` matching inner
// (specifically `Box<dyn Trait>` matching inner's primary trait).
func boxImplMatches(im *Impl, inner *Ty) bool {
	if im.Item == nil {
		return false
	}
	pt, ok := unparenType(im.Item.SelfTy).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Box" || last.Args == nil || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
		return false
	}
	argTy := unparenType(last.Args.Args[0].Type)
	if inner == nil || inner.K != TyDyn || len(inner.Traits) == 0 {
		return false
	}
	var traitName string
	switch a := argTy.(type) {
	case *syntax.DynTraitType:
		if len(a.Bounds) > 0 && a.Bounds[0].Trait != nil && len(a.Bounds[0].Trait.Segments) > 0 {
			traitName = a.Bounds[0].Trait.Segments[len(a.Bounds[0].Trait.Segments)-1].Name
		}
	case *syntax.PathType:
		if a.Path != nil && len(a.Path.Segments) > 0 {
			traitName = a.Path.Segments[len(a.Path.Segments)-1].Name
		}
	}
	return traitName != "" && traitName == inner.Traits[0].Name
}

// dynTraitMethodSig looks up method on a `dyn Trait` type's traits and supertraits.
func (ck *checker) dynTraitMethodSig(dynTy *Ty, method string) *syntax.FnSig {
	if dynTy == nil || dynTy.K != TyDyn {
		return nil
	}
	seen := map[*TraitDef]bool{}
	var walk func(tr *TraitDef) *syntax.FnSig
	walk = func(tr *TraitDef) *syntax.FnSig {
		if tr == nil || seen[tr] {
			return nil
		}
		seen[tr] = true
		if f, ok := tr.Fns[method]; ok && f.Item != nil {
			return &f.Item.Sig
		}
		for _, sup := range tr.Supers {
			if sig := walk(sup); sig != nil {
				return sig
			}
		}
		return nil
	}
	for _, tr := range dynTy.Traits {
		if sig := walk(tr); sig != nil {
			return sig
		}
	}
	return nil
}

// sigBorrowsSelfToRet reports whether sig takes `&self` / `&mut self` and
// returns a reference whose lifetime comes from `self` (elided or matching).
func sigBorrowsSelfToRet(sig *syntax.FnSig) bool {
	sp := sig.SelfParam
	if sp == nil || !sp.Ref || sp.Type != nil {
		return false
	}
	rt, ok := unparenType(sig.Ret).(*syntax.RefType)
	if !ok {
		return false
	}
	switch rt.Lifetime {
	case "", "'_":
		return true
	case "'static":
		return false
	}
	return sp.Lifetime != "" && rt.Lifetime == sp.Lifetime
}

// resolvedMethodSig returns the FnSig for a user method call, including
// `self.method(..)` inside an impl block.
func (ck *checker) resolvedMethodSig(x *syntax.MethodCallExpr) *syntax.FnSig {
	if sig := ck.userMethodSig(x); sig != nil {
		return sig
	}
	if pe, ok := unparenExpr(x.Recv).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "self" && ck.curImpl != nil {
		for _, it := range ck.curImpl.Items {
			if fn, ok := it.(*syntax.FnItem); ok && fn.Name == x.Method {
				return &fn.Sig
			}
		}
	}
	return nil
}

// implLifetimeArgEscape handles `self.make_entry(arg)` returned from a closure
// or method inside `impl<'a> Foo<'a>`: when `make_entry(&self, s: &'a T) -> R`
// ties its return lifetime to `&self` (via an elided lifetime in `R`),
// returning the result forces `'a` (from `&'ret Foo<'a>`) to outlive the return,
// so `arg` cannot borrow a local/param of the current closure/function.
func (ck *checker) implLifetimeArgEscape(x *syntax.MethodCallExpr, sig *syntax.FnSig, minVar int, depth int) *escapeHit {
	if ck.curImpl == nil || sig.SelfParam == nil || !sig.SelfParam.Ref {
		return nil
	}
	pe, ok := unparenExpr(x.Recv).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 || pe.Path.Segments[0].Name != "self" {
		return nil
	}
	if !typeHasElidedLifetime(sig.Ret) {
		return nil
	}
	for _, gp := range ck.curImpl.Generics.Params {
		if gp.Kind != syntax.LifetimeParam {
			continue
		}
		for i, prm := range sig.Params {
			if i < len(x.Args) && lifetimeUses(prm.Type, gp.Name) > 0 {
				if hit := ck.findEscape(x.Args[i], minVar, depth+1, false); hit != nil {
					return &escapeHit{pos: startPos(x), code: hit.code, msg: hit.msg}
				}
			}
		}
	}
	return nil
}

// typeHasElidedLifetime reports whether t contains a `&T` or `&'_ T` reference
// whose lifetime elides to `self`.
func typeHasElidedLifetime(t syntax.Type) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		switch y := n.(type) {
		case *syntax.FnPtrType:
			return false
		case *syntax.RefType:
			if y.Lifetime == "" || y.Lifetime == "'_" {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// collectEscape reports E0515 for `local.iter().map(|l| l.trim()).collect()`
// returning a collection of references (`Vec<&'a str>`, etc.) borrowing an
// owned local/param whose elements are owned (not references).
func (ck *checker) collectEscape(x *syntax.MethodCallExpr, minVar int) *escapeHit {
	// Return type must carry a reference/lifetime (not `Vec<usize>`).
	if ck.retSyntax != nil && len(namedLifetimes(ck.retSyntax, nil)) == 0 && !typeHasElidedLifetime(ck.retSyntax) && !typeHasStaticLifetime(ck.retSyntax) {
		return nil
	}
	cur := unparenExpr(x.Recv)
	for {
		mc, ok := cur.(*syntax.MethodCallExpr)
		if !ok {
			return nil
		}
		switch mc.Method {
		case "cloned", "copied":
			return nil
		case "map":
			if len(mc.Args) != 1 {
				return nil
			}
			cl, ok := unparenExpr(mc.Args[0]).(*syntax.ClosureExpr)
			if !ok || !closureBorrowsParam(cl) {
				return nil
			}
			cur = unparenExpr(mc.Recv)
		case "filter", "enumerate", "rev", "skip", "take", "step_by", "peekable", "skip_while", "take_while", "inspect":
			cur = unparenExpr(mc.Recv)
		default:
			if !refItemMethods[mc.Method] {
				return nil
			}
			i := ck.varIdx(unparenExpr(mc.Recv))
			if i < minVar {
				return nil
			}
			v := &ck.vars[i]
			if !v.ty.known() || v.ty.Def == refDef || v.ty.Def == ptrDef {
				return nil
			}
			// `Vec<&'static str>.iter().map(|s| s.trim()).collect()` is valid
			// because the elements themselves are already references.
			if v.ty.Def == vecDef || v.ty.Def == arrayDef {
				el := v.ty.arg(0)
				if !el.known() || el.Def == refDef || el.Def == ptrDef {
					return nil
				}
			}
			if v.param {
				return &escapeHit{pos: startPos(x), code: "E0515", msg: fmt.Sprintf("cannot return value referencing function parameter `%s`", v.name)}
			}
			return &escapeHit{pos: startPos(x), code: "E0515", msg: fmt.Sprintf("cannot return value referencing local variable `%s`", v.name)}
		}
	}
}

// typeHasStaticLifetime reports whether t mentions `'static`.
func typeHasStaticLifetime(t syntax.Type) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		switch y := n.(type) {
		case *syntax.RefType:
			if y.Lifetime == "'static" {
				found = true
				return false
			}
		case *syntax.GenericArg:
			if y.Lifetime == "'static" {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// closureBorrowsParam reports whether a 1-parameter closure `|l| body`
// certainly returns a borrow of `l` (e.g. `l`, `&l.f`, `l.trim()`, `l.as_str()`).
func closureBorrowsParam(cl *syntax.ClosureExpr) bool {
	if len(cl.Params) != 1 {
		return false
	}
	ip, ok := cl.Params[0].Pat.(*syntax.IdentPat)
	if !ok || ip.ByRef || ip.Sub != nil {
		return false
	}
	name := ip.Name
	tail := unparenExpr(cl.Body)
	if b, ok := tail.(*syntax.BlockExpr); ok && !b.Async && !b.Try && !b.Const && b.Label == "" && len(b.Stmts) == 1 {
		if es, ok := b.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
			tail = unparenExpr(es.Expr)
		}
	}
	isParam := func(e syntax.Expr) bool {
		pe, ok := unparenExpr(e).(*syntax.PathExpr)
		return ok && pe.Path != nil && !pe.Path.Global && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name
	}
	switch y := tail.(type) {
	case *syntax.PathExpr:
		return isParam(y)
	case *syntax.RefExpr:
		return !y.Raw && isParam(y.X)
	case *syntax.MethodCallExpr:
		if _, ok := stdBorrowMethods[y.Method]; ok && isParam(y.Recv) {
			return true
		}
	}
	return false
}

// formatArgsEscape checks `format_args!(fmt, args...)` returned from a
// function or closure: any unpromotable temporary or local variable argument
// is borrowed by the returned `fmt::Arguments`.
func (ck *checker) formatArgsEscape(fa *syntax.FormatArgsExpr, pos syntax.Pos, minVar int) *escapeHit {
	for _, a := range fa.Args {
		a = unparenExpr(a)
		if ck.unpromotable(a, 0) {
			return &escapeHit{pos: pos, code: "E0515", msg: "cannot return value referencing temporary value"}
		}
		if i := ck.varIdx(a); i >= minVar {
			v := &ck.vars[i]
			if v.ty.known() && v.ty.Def != refDef && v.ty.Def != ptrDef {
				if v.param {
					return &escapeHit{pos: pos, code: "E0515", msg: fmt.Sprintf("cannot return value referencing function parameter `%s`", v.name)}
				}
				return &escapeHit{pos: pos, code: "E0515", msg: fmt.Sprintf("cannot return value referencing local variable `%s`", v.name)}
			}
		}
	}
	return nil
}

// returnedTempAny is returnedTemp extended to also work inside closures and to
// recognize `&DropType` (a value whose type directly implements Drop is never
// promoted to a static).
func (ck *checker) returnedTempAny(e syntax.Expr) bool {
	re, ok := unparenExpr(e).(*syntax.RefExpr)
	if !ok || re.Raw {
		return false
	}
	x := unparenExpr(re.X)
	if ue, ok := x.(*syntax.UnaryExpr); ok && ue.Op == "*" {
		// `&*raw_ptr` (e.g. `&*x.get()` on UnsafeCell) yields an arbitrary
		// lifetime, not a borrow of a temporary.
		inner := unparenExpr(ue.X)
		if it := ck.exprTys[inner]; !it.known() || it.Def == ptrDef {
			return false
		}
	}
	if ck.unpromotable(x, 0) {
		return true
	}
	// A unit struct or constructor whose type directly implements Drop is never
	// promoted to `'static`.
	if ck.directDropExpr(x) {
		return true
	}
	switch y := x.(type) {
	case *syntax.LitExpr, *syntax.BinaryExpr:
		return re.Mut
	case *syntax.TupleExpr:
		return len(y.Elems) > 0 && (re.Mut || ck.mentionsLocal(y))
	case *syntax.ArrayExpr:
		return len(y.Elems) > 0 && (re.Mut || ck.mentionsLocal(y))
	case *syntax.StructExpr, *syntax.CallExpr:
		return re.Mut || ck.mentionsLocal(y)
	}
	return false
}

// directDropExpr reports whether x constructs a value of a user type that
// directly implements Drop (e.g. unit struct `Test` with `impl Drop for Test`).
func (ck *checker) directDropExpr(x syntax.Expr) bool {
	switch y := unparenExpr(x).(type) {
	case *syntax.PathExpr:
		if y.Path != nil && y.Path.QSelf == nil && len(y.Path.Segments) == 1 && !y.Path.Global && ck.hasVar(y.Path.Segments[0].Name) {
			return false // local variable, not a unit struct rvalue
		}
		if t := ck.exprTys[y]; t.known() && ck.implementsDrop(t.Def) {
			return true
		}
	case *syntax.StructExpr:
		if t := ck.exprTys[y]; t.known() && ck.implementsDrop(t.Def) {
			return true
		}
	}
	return false
}

// asyncClosureCapturesLocal reports whether an async closure captures any
// variable from ck.vars[minVar:] (returning its name).
func (ck *checker) asyncClosureCapturesLocal(cl *syntax.ClosureExpr, minVar int) (string, bool) {
	inner := map[string]bool{}
	for _, p := range cl.Params {
		visitSyntax(p.Pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok {
				inner[ip.Name] = true
			}
			return true
		})
	}
	visitSyntax(cl.Body, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok {
			inner[ip.Name] = true
		}
		return true
	})
	var found string
	visitSyntax(cl.Body, func(n any) bool {
		if found != "" {
			return false
		}
		pe, ok := n.(*syntax.PathExpr)
		if !ok || pe.Path == nil || pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 1 || pe.Path.Segments[0].Args != nil {
			return true
		}
		seg := pe.Path.Segments[0]
		if inner[seg.Name] {
			return true
		}
		for i := len(ck.vars) - 1; i >= minVar; i-- {
			if ck.vars[i].name == seg.Name && ck.vars[i].mark == seg.Mark {
				found = seg.Name
				return false
			}
		}
		return true
	})
	return found, found != ""
}

// resolveCalledClosure resolves the callee of a call expression to a known
// closure literal (directly, via a local bound to one, or via a tuple field
// `p.1` where `p` was bound to a tuple of closures).
func (ck *checker) resolveCalledClosure(e syntax.Expr) (*syntax.ClosureExpr, *checkVar) {
	switch x := unparenExpr(e).(type) {
	case *syntax.ClosureExpr:
		return x, nil
	case *syntax.PathExpr:
		if i := ck.varIdx(x); i >= 0 {
			v := &ck.vars[i]
			if v.closure != nil {
				return v.closure, v
			}
			if v.monoClosure != nil {
				return v.monoClosure, v
			}
		}
	case *syntax.FieldExpr:
		idx, err := strconv.Atoi(x.Name)
		if err != nil || idx < 0 {
			return nil, nil
		}
		if i := ck.varIdx(unparenExpr(x.X)); i >= 0 {
			v := &ck.vars[i]
			if idx < len(v.closureTuple) && v.closureTuple[idx] != nil {
				return v.closureTuple[idx], nil
			}
		}
	}
	return nil, nil
}

// closureReturnsParam returns the parameter index k if cl's body simply
// returns its k-th parameter (`|y| y`), or -1.
func closureReturnsParam(cl *syntax.ClosureExpr) int {
	tail := unparenExpr(cl.Body)
	if b, ok := tail.(*syntax.BlockExpr); ok && !b.Async && !b.Try && !b.Const && b.Label == "" && len(b.Stmts) == 1 {
		if es, ok := b.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
			tail = unparenExpr(es.Expr)
		}
	}
	pe, ok := tail.(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 1 || pe.Path.Segments[0].Args != nil {
		return -1
	}
	name := pe.Path.Segments[0].Name
	for i, p := range cl.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil && ip.Name == name {
			return i
		}
	}
	return -1
}

// noteParamRefs marks `ref` / `ref mut` bindings in a function or closure
// parameter pattern whose underlying parameter type is certainly owned (not
// `&T`, `*const T`, or `Box<&T>`).
func (ck *checker) noteParamRefs(p syntax.Pat, paramTy *Ty, mark int) {
	ip, ok := p.(*syntax.IdentPat)
	if !ok || !ip.ByRef || ip.Sub != nil {
		return
	}
	for i := len(ck.vars) - 1; i >= mark; i-- {
		if ck.vars[i].name != ip.Name {
			continue
		}
		// Determine the underlying (pre-`ref`) parameter type.
		under := paramTy
		if !under.known() && ck.vars[i].ty.known() && ck.vars[i].ty.Def == refDef {
			under = ck.vars[i].ty.arg(0)
		}
		if !under.known() || under.Def == refDef || under.Def == ptrDef {
			return
		}
		if under.Def == boxDef {
			el := under.arg(0)
			if !el.known() || el.Def == refDef || el.Def == ptrDef {
				return
			}
		}
		ck.vars[i].paramRef = true
		return
	}
}

// noteLetEscapeInfo records temporary-borrowing `let` bindings (`let x = &Test;`,
// `let ref mut x = 123;`, `let &Foo(ref x) = &id(Foo(3));`), monomorphic
// identity closures (`let f = &|y| y;`), and closure tuples (`let p = &(|y| y, |y| y);`).
func (ck *checker) noteLetEscapeInfo(s *syntax.LetStmt, mark int) {
	if s.Init == nil || len(ck.vars) <= mark {
		return
	}
	init := unparenExpr(s.Init)
	// Single-binding `let x = ...` cases.
	if ip, ok := s.Pat.(*syntax.IdentPat); ok && ip.Sub == nil && len(ck.vars) == mark+1 {
		if !ip.ByRef {
			if call, ok := init.(*syntax.CallExpr); ok && len(call.Args) == 1 {
				if pe, ok := unparenExpr(call.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 &&
					pe.Path.Segments[len(pe.Path.Segments)-2].Name == "Cow" {
					ck.vars[mark].isCow = true
				}
			}
			if re, ok := init.(*syntax.RefExpr); ok && ck.returnedTempAny(re) {
				ck.vars[mark].tempAt = startPos(re.X)
			}
			// Unannotated monomorphic identity closure: `let f = |y| y;` or `let f = &|y| y;`.
			if s.Type == nil && !ip.Mut {
				var cl *syntax.ClosureExpr
				switch y := init.(type) {
				case *syntax.ClosureExpr:
					cl = y
				case *syntax.RefExpr:
					if !y.Raw {
						cl, _ = unparenExpr(y.X).(*syntax.ClosureExpr)
					}
				}
				if cl != nil && !cl.Binder && !cl.Async {
					if k := closureReturnsParam(cl); k >= 0 && cl.Params[k].Type == nil {
						ck.vars[mark].monoClosure = cl
						ck.vars[mark].monoRetParam = k
					}
				}
				// Tuple of closures: `let p = &(|y| y, |y| y);` or `let p = (|y| y, |y| y);`.
				var tup *syntax.TupleExpr
				switch y := init.(type) {
				case *syntax.TupleExpr:
					tup = y
				case *syntax.RefExpr:
					if !y.Raw {
						tup, _ = unparenExpr(y.X).(*syntax.TupleExpr)
					}
				}
				if tup != nil {
					var cls []*syntax.ClosureExpr
					anyCl := false
					for _, el := range tup.Elems {
						c, _ := unparenExpr(el).(*syntax.ClosureExpr)
						if c != nil {
							anyCl = true
						}
						cls = append(cls, c)
					}
					if anyCl {
						ck.vars[mark].closureTuple = cls
					}
				}
			}
			return
		}
		// `let ref mut x = 1234543;`: a `ref mut` binding to an rvalue is never
		// promoted to `'static`.
		if ip.Mut && ck.isRvalueTemp(init) {
			ck.vars[mark].tempAt = startPos(init)
			return
		}
	}
	// Pattern with `ref` bindings matching `&temp` or an unpromotable temp
	// (`let &Foo(ref x) = &id(Foo(3));`).
	isTempInit := false
	if re, ok := init.(*syntax.RefExpr); ok && ck.returnedTempAny(re) {
		isTempInit = true
	} else if _, isRefPat := s.Pat.(*syntax.RefPat); !isRefPat && (ck.unpromotable(init, 0) || ck.directDropExpr(init)) {
		// Calls whose return type is unknown or a reference may be matched
		// through match ergonomics (`let Foo { ref x } = get_ref()`).
		switch init.(type) {
		case *syntax.CallExpr, *syntax.MethodCallExpr:
			if it := ck.exprTys[init]; it.known() && it.Def != refDef && it.Def != ptrDef {
				isTempInit = true
			}
		default:
			isTempInit = true
		}
	}
	if isTempInit {
		visitSyntax(s.Pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok && ip.ByRef {
				for i := len(ck.vars) - 1; i >= mark; i-- {
					if ck.vars[i].name == ip.Name {
						ck.vars[i].tempAt = startPos(init)
						break
					}
				}
			}
			return true
		})
	}
}

// isRvalueTemp reports whether e is an rvalue expression (not a place), so
// `let ref mut x = e;` borrows a temporary rather than a local variable.
func (ck *checker) isRvalueTemp(e syntax.Expr) bool {
	switch unparenExpr(e).(type) {
	case *syntax.LitExpr, *syntax.BinaryExpr, *syntax.TupleExpr, *syntax.ArrayExpr,
		*syntax.StructExpr, *syntax.CallExpr, *syntax.MethodCallExpr, *syntax.BuiltinExpr, *syntax.MacroExpr:
		return true
	}
	return false
}

// noteForRefTemp marks `ref` bindings in `for ref x in xs` as borrowing the
// temporary item yielded by `Iterator::next()`, when the item is not known to
// be a reference (which could deref-coerce). Bindings behind a `&` pattern
// (`for &ref x in v`) borrow through the yielded reference rather than the
// temporary, so `RefPat` subtrees are skipped.
func (ck *checker) noteForRefTemp(p syntax.Pat, item *Ty, iter syntax.Expr, mark int) {
	if item.known() && item.Def == refDef {
		return
	}
	visitSyntax(p, func(n any) bool {
		if _, ok := n.(*syntax.RefPat); ok {
			return false
		}
		if ip, ok := n.(*syntax.IdentPat); ok && ip.ByRef {
			for i := len(ck.vars) - 1; i >= mark; i-- {
				if ck.vars[i].name == ip.Name {
					ck.vars[i].tempAt = startPos(iter)
					break
				}
			}
		}
		return true
	})
}

// noteMapStoreTemp propagates `tempAt` from arguments stored into a local
// collection via `col.push(x)` / `col.insert(x)` / `map.entry(k).or_insert(..).push(x)`.
func (ck *checker) noteMapStoreTemp(e *syntax.MethodCallExpr) {
	if !storeMethods[e.Method] || ck.flow.moved == nil {
		return
	}
	root := ck.storeCollectionRoot(e.Recv)
	if root < 0 {
		return
	}
	for _, a := range e.Args {
		if j := ck.varIdx(unparenExpr(a)); j >= 0 && ck.vars[j].tempAt.Line > 0 {
			if ck.vars[root].tempAt.Line == 0 {
				ck.vars[root].tempAt = ck.vars[j].tempAt
			}
		}
	}
}

// storeCollectionRoot returns the var index of a std collection receiver,
// unwrapping `map.entry(k).or_insert(..)` / `or_insert_with(..)` / `or_default()`.
func (ck *checker) storeCollectionRoot(recv syntax.Expr) int {
	cur := unparenExpr(recv)
	for range 4 {
		if i := ck.varIdx(cur); i >= 0 {
			t := ck.vars[i].ty
			for t.known() && t.Def == refDef {
				t = t.arg(0)
			}
			if t.known() && (t.Def == vecDef || (t.Def.Kind == TDNative && stdCollections[t.Def.Name])) {
				return i
			}
			return -1
		}
		mc, ok := cur.(*syntax.MethodCallExpr)
		if !ok {
			return -1
		}
		switch mc.Method {
		case "entry", "or_insert", "or_insert_with", "or_insert_with_key", "or_default", "and_modify":
			cur = unparenExpr(mc.Recv)
		default:
			return -1
		}
	}
	return -1
}

// noteMonoClosureCall records when an unannotated monomorphic identity closure
// `let f = &|y| y;` is called with a borrow of an owned local/param (`f(&z)`),
// constraining its single lifetime to that local.
func (ck *checker) noteMonoClosureCall(e *syntax.CallExpr) {
	if ck.flow.moved == nil {
		return
	}
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok {
		return
	}
	i := ck.varIdx(pe)
	if i < 0 {
		return
	}
	v := &ck.vars[i]
	if v.monoClosure == nil || v.monoRetParam >= len(e.Args) {
		return
	}
	if esc := ck.escapingLocal(e.Args[v.monoRetParam], true); esc != nil {
		v.monoEscaped = esc
	}
}

// noteMatchRefLoans propagates loans held by scrut into `ref` bindings of
// pattern p inside slice/ref/tuple/struct patterns (e.g. `&[_, ref tail @ ..]`).
func (ck *checker) noteMatchRefLoans(p syntax.Pat, scrut syntax.Expr, mark int) {
	if ck.flow.moved == nil || len(ck.flow.frames) == 0 || scrut == nil {
		return
	}
	loans := ck.loansOf(scrut, 0)
	if len(loans) == 0 {
		return
	}
	frame := len(ck.flow.frames) - 1
	visitSyntax(p, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok && ip.ByRef {
			for i := len(ck.vars) - 1; i >= mark; i-- {
				if ck.vars[i].name == ip.Name {
					for _, l := range loans {
						ck.flow.borrows = append(ck.flow.borrows, borrowRec{
							ref: i, target: l.target, path: l.path, mut: l.mut || ip.Mut, frame: frame, origin: l.origin,
						})
					}
					break
				}
			}
		}
		return true
	})
}

// recordExprLoans saves any loans of val targeting variables declared before
// mark onto ck.exprLoans[holder], before the inner scope's variables are popped.
func (ck *checker) recordExprLoans(holder syntax.Expr, val syntax.Expr, mark int) {
	if ck.flow.moved == nil || holder == nil || val == nil {
		return
	}
	loans := ck.loansOf(val, 0)
	if len(loans) == 0 {
		return
	}
	if ck.exprLoans == nil {
		ck.exprLoans = map[syntax.Expr][]loan{}
	}
	for _, l := range loans {
		if l.target < mark {
			if !slices.ContainsFunc(ck.exprLoans[holder], func(e loan) bool {
				return e.target == l.target && slices.Equal(e.path, l.path)
			}) {
				ck.exprLoans[holder] = append(ck.exprLoans[holder], l)
			}
		}
	}
}
