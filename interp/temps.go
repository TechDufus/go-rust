package interp

import (
	"slices"

	"github.com/TechDufus/go-rust/syntax"
)

// Temporaries dropped while borrowed (E0716). A temporary created inside
// a statement (the value of a call, method call or vec!/format!) lives to
// the end of that statement unless `let` extends it: a temporary borrowed
// directly by the initializer (`let r = &f();`) lives as long as r, but one
// borrowed by a call argument (`let r = id(&f());`) does not. When the
// value bound or assigned certainly still borrows such a temporary and the
// holder is used afterwards, rustc rejects the program.

// tempChecks reports E0716 for the temporaries the value of e (bound to or
// assigned into the local holder, or pushed into it) borrows, when holder
// is used by a later statement. extended marks a let initializer, whose
// top-level `&temp` is extended; there `&*call(..)` (and, for a `ref`
// binding, `*call(..)`) borrows what the call's result borrows.
func (ck *checker) tempChecks(e syntax.Expr, holder int, extended bool, refBind ...bool) {
	if ck.flow.moved == nil || len(ck.flow.frames) == 0 || holder < 0 {
		return
	}
	var temps []syntax.Expr
	if extended {
		x := unparenExpr(e)
		if r, ok := x.(*syntax.RefExpr); ok && !r.Raw {
			if u, ok := unparenExpr(r.X).(*syntax.UnaryExpr); ok && u.Op == "*" {
				x = unparenExpr(u.X)
			}
		} else if u, ok := x.(*syntax.UnaryExpr); ok && u.Op == "*" && len(refBind) > 0 && refBind[0] {
			x = unparenExpr(u.X)
		}
		temps = ck.heldTemps(x, 0)
	} else {
		temps = ck.tempsOf(e, 0)
	}
	if len(temps) == 0 {
		return
	}
	if !ck.borrowLive(borrowRec{ref: holder, frame: len(ck.flow.frames) - 1, decl: extended}) {
		return
	}
	for _, t := range temps {
		ck.errorf(startPos(t), "E0716", "temporary value dropped while borrowed")
	}
}

// tempsOf returns the temporaries a value expression certainly borrows:
// `&temp` itself (not extended here), and those held by a call's result.
func (ck *checker) tempsOf(e syntax.Expr, depth int) []syntax.Expr {
	e = unparenExpr(e)
	if r, ok := e.(*syntax.RefExpr); ok && !r.Raw {
		if t := ck.tempOperand(r.X); t != nil {
			return []syntax.Expr{t}
		}
		return nil
	}
	if b, ok := e.(*syntax.BlockExpr); ok && len(b.Stmts) > 0 {
		if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
			if r, ok := unparenExpr(es.Expr).(*syntax.RefExpr); ok && !r.Raw {
				if t := ck.tempOperand(r.X); t != nil {
					return []syntax.Expr{t}
				}
				if ck.escapingLocal(r) == nil && (ck.returnedTemp(r) || blockTailBuildsLocalTemp(b, r.X)) {
					return []syntax.Expr{r.X}
				}
			}
		}
	}
	return ck.heldTemps(e, depth)
}

// heldTemps returns the temporaries borrowed by the arguments (or the
// receiver) whose borrows the result of the call e carries on.
func (ck *checker) heldTemps(e syntax.Expr, depth int) []syntax.Expr {
	if depth > 8 {
		return nil
	}
	var out []syntax.Expr
	switch x := e.(type) {
	case *syntax.CallExpr:
		if fd := ck.calledFn(x); fd != nil {
			for _, i := range valueSources(&fd.Item.Sig) {
				if i < len(x.Args) {
					out = append(out, ck.tempsOf(x.Args[i], depth+1)...)
				}
			}
		}
	case *syntax.MethodCallExpr:
		if ck.borrowsRecv(x) {
			if t := ck.tempOperand(x.Recv); t != nil {
				out = append(out, t)
			}
		}
		if sig := ck.userMethodSig(x); sig != nil {
			for _, i := range valueSources(sig) {
				if i < len(x.Args) {
					out = append(out, ck.tempsOf(x.Args[i], depth+1)...)
				}
			}
		}
		if x.Method == "unwrap_or" && len(x.Args) == 1 {
			// Option<&T>::unwrap_or(default) may return the default.
			if rt := ck.exprTys[x.Recv]; rt.known() && rt.Def == optionDef && rt.arg(0).known() && rt.arg(0).Def == refDef {
				out = append(out, ck.tempsOf(x.Args[0], depth+1)...)
			}
		}
	}
	return append(out, ck.heldTempsExtra(e, depth)...)
}

// calledFn returns the free function a call names (nil for closures,
// locals, constructors and methods called by path).
func (ck *checker) calledFn(e *syntax.CallExpr) *FnDef {
	pe, ok := e.Fn.(*syntax.PathExpr)
	if !ok || pe.Path.QSelf != nil || len(pe.Path.Segments) == 1 && !pe.Path.Global && ck.hasVar(pe.Path.Segments[0].Name) {
		return nil
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd.Item == nil || fd.Item.Sig.SelfParam != nil {
		return nil
	}
	return fd
}

// valueSources returns the parameters whose borrows a function's result
// certainly carries: those retSources selects for a returned reference,
// those mentioning a named lifetime the result's type carries
// (`Holder<'a>`, `Option<&'a T>`), and a parameter of bare generic type T
// when the function returns T.
func valueSources(sig *syntax.FnSig) []int {
	if sp := sig.SelfParam; sp != nil && (sp.Ref || sp.Type != nil) {
		// An elided result lifetime is self's: only named ones are judged.
		if rt, ok := sig.Ret.(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
			return nil
		}
	}
	if out := retSources(sig); len(out) > 0 {
		return out
	}
	var out []int
	for _, l := range namedLifetimes(sig.Ret, nil) {
		for i, p := range sig.Params {
			if lifetimeUses(p.Type, l) > 0 && !slices.Contains(out, i) {
				out = append(out, i)
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	rp, ok := sig.Ret.(*syntax.PathType)
	if !ok || rp.Path == nil || len(rp.Path.Segments) != 1 || rp.Path.QSelf != nil || rp.Path.Segments[0].Args != nil {
		return nil
	}
	name := rp.Path.Segments[0].Name
	if !isTypeParam(&sig.Generics, name) {
		return nil
	}
	for i, p := range sig.Params {
		pt, ok := p.Type.(*syntax.PathType)
		if ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == name && pt.Path.Segments[0].Args == nil {
			out = append(out, i)
		}
	}
	if len(out) != 1 {
		return nil // which argument is returned is not certain
	}
	return out
}

// namedLifetimes appends to out the named lifetimes (not 'static or '_)
// of the references and lifetime arguments of t.
func namedLifetimes(t syntax.Type, out []string) []string {
	add := func(l string) {
		if l != "" && l != "'_" && l != "'static" && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	switch t := t.(type) {
	case *syntax.ParenType:
		return namedLifetimes(t.Elem, out)
	case *syntax.RefType:
		add(t.Lifetime)
		return namedLifetimes(t.Elem, out)
	case *syntax.SliceType:
		return namedLifetimes(t.Elem, out)
	case *syntax.ArrayType:
		return namedLifetimes(t.Elem, out)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			out = namedLifetimes(e, out)
		}
	case *syntax.FnPtrType:
		for _, p := range t.Params {
			out = namedLifetimes(p, out)
		}
		if t.Ret != nil {
			out = namedLifetimes(t.Ret, out)
		}
	case *syntax.DynTraitType:
		for _, b := range t.Bounds {
			add(b.Lifetime)
			if b.Trait != nil {
				for _, s := range b.Trait.Segments {
					if s.Args != nil && !s.Args.Paren {
						for _, a := range s.Args.Args {
							add(a.Lifetime)
							if a.Type != nil {
								out = namedLifetimes(a.Type, out)
							}
						}
					}
				}
			}
		}
	case *syntax.PathType:
		if t.Path == nil {
			return out
		}
		for _, s := range t.Path.Segments {
			if s.Args == nil || s.Args.Paren {
				continue
			}
			for _, a := range s.Args.Args {
				add(a.Lifetime)
				if a.Type != nil {
					out = namedLifetimes(a.Type, out)
				}
			}
		}
	}
	return out
}

// userMethodSig returns the signature of the user method the method call
// e calls on a value of a user type (also through references), or nil.
func (ck *checker) userMethodSig(e *syntax.MethodCallExpr) *syntax.FnSig {
	t := ck.exprTys[e.Recv]
	for range 8 {
		if !t.known() || t.Def != refDef {
			break
		}
		t = t.arg(0)
	}
	if !t.known() || t.Def.Mod == nil || t.Def.Mod.Crate != ck.in.g.main {
		return nil
	}
	var m *methodRef
	ck.quiet(func() { m = ck.in.staticMethodOf(t.Def, e.Method) })
	if m == nil || m.fn == nil || len(m.alts) > 0 || m.fn.Item == nil || m.fn.Item.Sig.SelfParam == nil {
		return nil
	}
	return &m.fn.Item.Sig
}

// borrowsRecv reports whether the method call e autorefs its receiver and
// returns a value borrowing it: a borrowing std method of an owned std
// collection or String, or a user method taking &self / &mut self whose
// returned reference has self's lifetime.
func (ck *checker) borrowsRecv(e *syntax.MethodCallExpr) bool {
	t := ck.exprTys[e.Recv]
	if !t.known() || t.Def == refDef {
		return false
	}
	d := t.Def
	switch {
	case d == vecDef || d == stringDef:
		_, ok := stdBorrowMethods[e.Method]
		return ok
	case d.Kind == TDNative:
		switch d.Name {
		case "HashMap", "HashSet", "BTreeMap", "BTreeSet", "VecDeque", "BinaryHeap":
			_, ok := stdBorrowMethods[e.Method]
			return ok
		}
		return false
	case d.Mod == nil || d.Mod.Crate != ck.in.g.main:
		return false
	}
	var m *methodRef
	ck.quiet(func() { m = ck.in.staticMethodOf(d, e.Method) })
	if m == nil || m.fn == nil || len(m.alts) > 0 || m.fn.Item == nil {
		return false
	}
	sig := &m.fn.Item.Sig
	sp := sig.SelfParam
	if sp == nil || !sp.Ref || sp.Type != nil {
		return false
	}
	rt, ok := sig.Ret.(*syntax.RefType)
	if !ok {
		return false
	}
	switch rt.Lifetime {
	case "", "'_":
		return true
	}
	return sp.Lifetime != "" && rt.Lifetime == sp.Lifetime
}

// tempOperand returns the temporary a borrow of e borrows: e itself when
// it is a value expression rustc does not promote (a call other than a
// constructor, a method call, vec!/format!), or such a value behind a
// dereference (`&*Box::new(1)`); nil otherwise.
func (ck *checker) tempOperand(e syntax.Expr) syntax.Expr {
	e = unparenExpr(e)
	if u, ok := e.(*syntax.UnaryExpr); ok && u.Op == "*" {
		if t := ck.tempOperand(u.X); t != nil {
			return t
		}
		return nil
	}
	switch x := e.(type) {
	case *syntax.MethodCallExpr:
		return e
	case *syntax.CallExpr:
		pe, ok := x.Fn.(*syntax.PathExpr)
		if !ok || len(pe.Path.Segments) == 0 {
			return nil
		}
		// Constructors (`Some(..)`, `W(..)`) may be promoted or extended;
		// a capitalized name is taken for one unless it names a function.
		if c := pe.Path.Segments[len(pe.Path.Segments)-1].Name; c != "" && c[0] >= 'A' && c[0] <= 'Z' && ck.calledFn(x) == nil {
			return nil
		}
		return e
	case *syntax.MacroExpr:
		if p := x.Mac.Path; p != nil && len(p.Segments) == 1 {
			switch p.Segments[0].Name {
			case "vec", "format":
				return e
			}
		}
	case *syntax.BuiltinExpr:
		switch x.Name {
		case "vec", "format":
			return e
		}
	}
	return nil
}

// stmtTemps runs tempChecks for an expression statement that stores a
// value into a local: `x = v;` and `x.push(v)` / push_back / push_front /
// insert on a local std collection.
func (ck *checker) stmtTemps(e syntax.Expr) {
	switch x := unparenExpr(e).(type) {
	case *syntax.AssignExpr:
		if x.Op != "=" {
			return
		}
		if pe, ok := unparenExpr(x.L).(*syntax.PathExpr); ok {
			ck.tempChecks(x.R, ck.varIdx(pe), false)
		}
	case *syntax.MethodCallExpr:
		switch x.Method {
		case "push", "push_back", "push_front", "insert":
		default:
			return
		}
		pe, ok := unparenExpr(x.Recv).(*syntax.PathExpr)
		if !ok {
			return
		}
		i := ck.varIdx(pe)
		if i < 0 || !ck.vars[i].ty.known() {
			return
		}
		switch d := ck.vars[i].ty.Def; {
		case d == vecDef:
		case d.Kind == TDNative && (d.Name == "VecDeque" || d.Name == "HashMap" || d.Name == "BTreeMap" || d.Name == "HashSet" || d.Name == "BTreeSet"):
		default:
			return
		}
		for _, a := range x.Args {
			ck.tempChecks(a, i, false)
		}
	}
}

// forItemTy returns the item type of a `for` loop over iter (of type it)
// when it is certain: a reference to a Vec, slice or array yields
// references to its elements, as do `.iter()` / `.iter_mut()` on them.
func (ck *checker) forItemTy(it *Ty, iter syntax.Expr) *Ty {
	if it.known() && it.Def == iterDef && len(it.Args) == 1 && it.Args[0] != nil {
		return it.Args[0]
	}
	elem := func(t *Ty) *Ty {
		for range 8 {
			if !t.known() || t.Def != refDef {
				break
			}
			t = t.arg(0)
		}
		if t.known() && (t.Def == vecDef || t.Def == sliceDef || t.Def == arrayDef) && t.arg(0).known() {
			return t.arg(0)
		}
		return nil
	}
	if it.known() && it.Def == refDef {
		if el := elem(it.arg(0)); el != nil && it.arg(0).known() && it.arg(0).Def != refDef {
			r := defTy(refDef, el)
			r.Mut = it.Mut
			return r
		}
		return nil
	}
	mc, ok := unparenExpr(iter).(*syntax.MethodCallExpr)
	if !ok || len(mc.Args) != 0 || mc.Method != "iter" && mc.Method != "iter_mut" {
		return nil
	}
	if el := elem(ck.exprTys[mc.Recv]); el != nil {
		r := defTy(refDef, el)
		r.Mut = mc.Method == "iter_mut"
		return r
	}
	return nil
}
