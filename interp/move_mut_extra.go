package interp

import "github.com/TechDufus/go-rust/syntax"

// Additional E0507 (cannot move out of borrowed/deref/index/raw-ptr/guard/packed)
// and E0596 (cannot borrow as mutable) rules.

type patBindMode uint8

const (
	patBMValue patBindMode = iota
	patBMRef
	patBMRefMut
)

// patRefChecks checks a pattern matched against a value of type t for:
//   - E0507: moving a non-Copy value out of a reference or overloaded Deref
//     via an explicit `&`/`&mut` pattern (including nested patterns like
//     `&Some(x)`, `&(X(a), X(b))`, `(None, &c)`), via `mut x` under an
//     implicit borrow (`let (a, mut b) = &p`), or via destructuring a place
//     behind a reference/Deref (`let (v,) = *V`, `if let Some(x) = wrap.f`).
//   - E0596: a `ref mut` binding behind a `&` shared reference (explicit
//     `&ref mut s`, `for &ref mut x in slice`, or implicit
//     `if let (Some(Foo::Bar(ref mut v)), _) = (&opt, 0)`).
//
// site is the scrutinee position for E0507 (zero for fn/closure params,
// where rustc points at the pattern). Returns whether an E0507 was reported.
func (ck *checker) patRefChecks(pat syntax.Pat, t *Ty, site syntax.Pos, initBehindRef, initBehindShared bool) bool {
	if pat == nil {
		return false
	}
	reportedMove := false
	reportMove := func(at syntax.Pos, shared bool) {
		if reportedMove {
			return
		}
		if site.Line > 0 {
			at = site
		}
		if shared {
			ck.errorf(at, "E0507", "cannot move out of a shared reference")
		} else {
			ck.errorf(at, "E0507", "cannot move out of a mutable reference")
		}
		reportedMove = true
	}

	var walk func(p syntax.Pat, ty *Ty, mode patBindMode, behindRef, behindShared, inSlice bool, refPos syntax.Pos)
	walk = func(p syntax.Pat, ty *Ty, mode patBindMode, behindRef, behindShared, inSlice bool, refPos syntax.Pos) {
		if p == nil {
			return
		}
		switch q := p.(type) {
		case *syntax.ParenPat:
			walk(q.Elem, ty, mode, behindRef, behindShared, inSlice, refPos)
		case *syntax.OrPat:
			for _, a := range q.Alts {
				walk(a, ty, mode, behindRef, behindShared, inSlice, refPos)
			}
		case *syntax.WildPat, *syntax.RestPat, *syntax.LitPat, *syntax.RangePat, *syntax.PathPat:
			return
		case *syntax.IdentPat:
			if !ck.in.identIsBinding(q, ck.frame()) {
				return
			}
			if q.ByRef {
				if q.Mut && behindShared {
					ck.errorf(q.Pos, "E0596", "cannot borrow data in a `&` reference as mutable")
				}
			} else if behindRef && (mode == patBMValue || q.Mut) && ck.movesTy(ty) {
				at := q.Pos
				if refPos.Line > 0 {
					at = refPos
				}
				if inSlice {
					if !reportedMove {
						if site.Line > 0 {
							at = site
						}
						ck.errorf(at, "E0508", "cannot move out of type `[%s]`, a non-copy slice", diagTypeName(ty))
						reportedMove = true
					}
				} else {
					reportMove(at, behindShared)
				}
			}
			if q.Sub != nil {
				walk(q.Sub, ty, mode, behindRef, behindShared, inSlice, refPos)
			}
		case *syntax.RefPat:
			if !ty.known() || ty.Def != refDef {
				return
			}
			if q.Mut && !ty.Mut {
				return // type mismatch (E0308), not E0507/E0596
			}
			inner := ty.arg(0)
			rp := refPos
			if rp.Line == 0 {
				rp = q.Pos
			}
			// An explicit `&` / `&mut` pattern peels one reference layer and
			// resets the binding mode to by-value.
			walk(q.Elem, inner, patBMValue, true, behindShared || !ty.Mut, false, rp)
		case *syntax.BoxPat:
			inner, m, br, bs := peelPatRefs(ty, mode, behindRef, behindShared)
			if inner.known() && inner.Def == boxDef {
				walk(q.Elem, inner.arg(0), m, br, bs, false, refPos)
			}
		case *syntax.TuplePat:
			inner, m, br, bs := peelPatRefs(ty, mode, behindRef, behindShared)
			if !inner.known() || inner.Def != tupleDef {
				// Even without a resolved tuple type, still check `ref mut` behind `&`.
				if bs {
					for _, el := range q.Elems {
						walk(el, nil, m, br, bs, false, refPos)
					}
				}
				return
			}
			rest := -1
			for i, el := range q.Elems {
				if isRestPat(el) {
					rest = i
					break
				}
			}
			n := len(inner.Args)
			for i, el := range q.Elems {
				var et *Ty
				switch {
				case rest < 0:
					if i < n {
						et = inner.Args[i]
					}
				case i < rest:
					if i < n {
						et = inner.Args[i]
					}
				case i > rest:
					idx := n - (len(q.Elems) - i)
					if idx >= 0 && idx < n {
						et = inner.Args[idx]
					}
				}
				walk(el, et, m, br, bs, inSlice, refPos)
			}
		case *syntax.SlicePat:
			inner, m, br, bs := peelPatRefs(ty, mode, behindRef, behindShared)
			var et *Ty
			isSl := inSlice
			if inner.known() && (inner.Def == arrayDef || inner.Def == sliceDef) {
				et = inner.arg(0)
				isSl = true
			}
			for _, el := range q.Elems {
				if ip, ok := el.(*syntax.IdentPat); ok && ip.Sub != nil {
					if _, r := ip.Sub.(*syntax.RestPat); r {
						if ip.ByRef && ip.Mut && bs {
							ck.errorf(ip.Pos, "E0596", "cannot borrow data in a `&` reference as mutable")
						} else if !ip.ByRef && br && (m == patBMValue || ip.Mut) && ck.movesTy(et) && !reportedMove {
							at := ip.Pos
							if site.Line > 0 {
								at = site
							}
							ck.errorf(at, "E0508", "cannot move out of type `%s`, a non-copy array", diagTypeName(inner))
							reportedMove = true
						}
						continue
					}
				}
				walk(el, et, m, br, bs, isSl, refPos)
			}
		case *syntax.TupleStructPat:
			inner, m, br, bs := peelPatRefs(ty, mode, behindRef, behindShared)
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(q.Path, nsValue, ck.mod, nil) })
			def, fields := patEntFields(ent)
			typed := def != nil && inner.known() && inner.Def == def
			rest := -1
			for i, el := range q.Elems {
				if isRestPat(el) {
					rest = i
					break
				}
			}
			for i, el := range q.Elems {
				var ft *Ty
				if typed {
					fi := -1
					switch {
					case rest < 0 && i < len(fields):
						fi = i
					case rest >= 0 && i < rest && i < len(fields):
						fi = i
					case rest >= 0 && i > rest:
						idx := len(fields) - (len(q.Elems) - i)
						if idx >= 0 && idx < len(fields) {
							fi = idx
						}
					}
					if fi >= 0 {
						ck.quiet(func() { ft = ck.fieldTy(def, &fields[fi], inner.Args) })
					}
				}
				walk(el, ft, m, br, bs, inSlice, refPos)
			}
		case *syntax.StructPat:
			inner, m, br, bs := peelPatRefs(ty, mode, behindRef, behindShared)
			var ent any
			ck.quiet(func() {
				d, v, _ := ck.in.resolveStructPath(q.Path, ck.frame())
				if v != nil {
					ent = v
				} else if d != nil {
					ent = d
				}
			})
			def, fields := patEntFields(ent)
			typed := def != nil && inner.known() && inner.Def == def
			for _, f := range q.Fields {
				var ft *Ty
				if typed {
					for i := range fields {
						if fields[i].Name == f.Name {
							ck.quiet(func() { ft = ck.fieldTy(def, &fields[i], inner.Args) })
							break
						}
					}
				}
				walk(f.Pat, ft, m, br, bs, inSlice, refPos)
			}
		}
	}

	walk(pat, t, patBMValue, initBehindRef, initBehindShared, false, syntax.Pos{})
	return reportedMove
}

func peelPatRefs(ty *Ty, mode patBindMode, behindRef, behindShared bool) (*Ty, patBindMode, bool, bool) {
	inner := ty
	for range 8 {
		if !inner.known() || inner.Def != refDef {
			break
		}
		behindRef = true
		if !inner.Mut || behindShared {
			behindShared = true
			mode = patBMRef
		} else if mode == patBMValue {
			mode = patBMRefMut
		}
		inner = inner.arg(0)
	}
	return inner, mode, behindRef, behindShared
}

func patEntFields(ent any) (*TypeDef, []FieldDef) {
	switch e := ent.(type) {
	case *VariantDef:
		return e.Def, e.Fields
	case *TypeDef:
		return e, e.Fields
	}
	return nil, nil
}

// isGuardVar reports whether local variable index i is bound by the current
// match arm's pattern while its guard is being checked.
func (ck *checker) isGuardVar(i int) bool {
	return i >= ck.guardVars[0] && i < ck.guardVars[1]
}

// isMutRefTy reports whether t is `&mut _`.
func isMutRefTy(t *Ty) bool {
	return t.known() && t.Def == refDef && t.Mut
}

// mutRefCoerceCheck reports E0596 when coercing `&mut &T` to `&mut T`
// (deref coercion cannot produce `&mut T` through a `&` reference).
func (ck *checker) mutRefCoerceCheck(pos syntax.Pos, got, want *Ty) bool {
	if !got.known() || !want.known() || got.Def != refDef || !got.Mut || want.Def != refDef || !want.Mut {
		return false
	}
	inner := got.arg(0)
	if !inner.known() {
		return false
	}
	if inner.Def == refDef && !inner.Mut {
		// `&mut &T` coerced to `&mut U` where T matches U.
		target := inner.arg(0)
		wantInner := want.arg(0)
		if target.known() && wantInner.known() && !ck.mismatch(target, wantInner) {
			ck.errorf(pos, "E0596", "cannot borrow data in a `&` reference as mutable")
			return true
		}
	}
	// `&mut Pin<P>` coerced to `&mut T` when Pin<P> does not implement DerefMut.
	if target, canMut, overloaded := ck.derefTargetTy(inner); overloaded && !canMut && target.known() {
		wantInner := want.arg(0)
		if wantInner.known() && !ck.mismatch(target, wantInner) {
			ck.errorf(pos, "E0596", "cannot borrow data in dereference of `%s` as mutable", diagTypeName(inner))
			return true
		}
	}
	return false
}

// mergePartialTy fills unknown/infer type arguments of want from got when
// both have the same outer definition (e.g. `let a: Box<_> = Box::new(A)`).
func mergePartialTy(want, got *Ty) *Ty {
	if !want.known() || !got.known() || want.Def != got.Def || len(want.Args) != len(got.Args) {
		return want
	}
	changed := false
	args := make([]*Ty, len(want.Args))
	for i := range want.Args {
		wa, ga := want.Args[i], got.Args[i]
		if (wa == nil || wa.K == TyInfer) && ga != nil {
			args[i] = ga
			changed = true
		} else if wa != nil && ga != nil {
			m := mergePartialTy(wa, ga)
			args[i] = m
			if m != wa {
				changed = true
			}
		} else {
			args[i] = wa
		}
	}
	if !changed {
		return want
	}
	cp := *want
	cp.Args = args
	return &cp
}

// isSharedMutReason reports whether an immutable place reason blocks mutable
// access even through an inner `&mut` reference (shared ref, immutable static,
// match guard, Rc/Arc, Deref-only, Index-only).
func isSharedMutReason(why mutReason) bool {
	return why == mutBehindRef || why == mutStatic || why == mutGuard || why == mutRc || why == mutDerefOnly || why == mutIndexOnly
}

// placeBehindShared reports whether place expression e is reached through a
// shared reference or immutable-only deref/static/guard (so a `ref mut`
// pattern binding directly on it cannot borrow mutably).
func (ck *checker) placeBehindShared(e syntax.Expr) bool {
	if e == nil {
		return false
	}
	_, m, why := ck.placeMutWhy(e)
	return m == 0 && isSharedMutReason(why)
}

// derefTargetTy resolves the Deref::Target type for overloaded Deref types
// (std smart pointers like Rc/Arc/Ref/RefMut/MutexGuard/RwLock*Guard/LazyLock/Pin,
// and user structs/enums with `impl Deref`).
// canMut reports whether DerefMut is also available on this type.
// overloaded is true whenever t is an overloaded Deref type (not `&T`/`&mut T`/`Box<T>`).
func (ck *checker) derefTargetTy(t *Ty) (target *Ty, canMut bool, overloaded bool) {
	if !t.known() {
		return nil, false, false
	}
	d := t.Def
	if d.Mod != nil && d.Mod.Crate == ck.in.g.std && d.Kind == TDNative {
		switch d.Name {
		case "Rc", "Arc", "Ref", "RwLockReadGuard", "LazyLock":
			if len(t.Args) >= 1 {
				return t.Args[0], false, true
			}
			return nil, false, true
		case "RefMut", "MutexGuard", "RwLockWriteGuard":
			if len(t.Args) >= 1 {
				return t.Args[0], true, true
			}
			return nil, true, true
		case "Pin":
			if len(t.Args) != 1 || !t.Args[0].known() {
				return nil, false, false
			}
			p := t.Args[0]
			switch {
			case p.Def == refDef:
				inner := p.arg(0)
				return inner, p.Mut && !ck.isNotUnpin(inner, 0), true
			case p.Def == boxDef:
				inner := p.arg(0)
				return inner, !ck.isNotUnpin(inner, 0), true
			default:
				if pt, pcm, ov := ck.derefTargetTy(p); ov {
					return pt, pcm && !ck.isNotUnpin(pt, 0), true
				}
			}
			return nil, false, false
		}
	}
	if d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum) {
		target = ck.userDerefTarget(t)
		if target == nil && !ck.hasDeref(d) {
			return nil, false, false
		}
		if !ck.hasDeref(d) {
			return nil, false, false
		}
		return target, ck.hasDerefMut(d), true
	}
	return nil, false, false
}

// userDerefTarget resolves `<X as Deref>::Target` for user type x when x has
// a single `impl Deref`, substituting generic parameters in order.
func (ck *checker) userDerefTarget(x *Ty) *Ty {
	var found *Impl
	for _, im := range x.Def.Impls {
		if im.Trait == nil || im.Trait.Name != "Deref" || im.Trait.Mod == nil || im.Trait.Mod.Crate != ck.in.g.std {
			continue
		}
		if found != nil {
			return nil
		}
		found = im
	}
	if found == nil {
		return nil
	}
	targetAST, ok := found.Types["Target"]
	if !ok {
		return nil
	}
	env := map[string]*Ty{}
	if len(found.Params) > 0 {
		pt, ok := found.SelfAST.(*syntax.PathType)
		if !ok || len(pt.Path.Segments) == 0 {
			return nil
		}
		ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
		if ga == nil || len(ga.Args) != len(x.Args) {
			return nil
		}
		for k, a := range ga.Args {
			apt, ok := a.Type.(*syntax.PathType)
			if !ok || len(apt.Path.Segments) != 1 {
				return nil
			}
			env[apt.Path.Segments[0].Name] = x.Args[k]
		}
		for _, p := range found.Params {
			if env[p] == nil {
				return nil
			}
		}
	}
	var t *Ty
	ck.quiet(func() { t = ck.in.resolveTyIn(targetAST, found.Mod, env, nil) })
	if !t.known() {
		return nil
	}
	return t
}

// hasDerefMut reports whether user type d implements `std::ops::DerefMut`.
func (ck *checker) hasDerefMut(d *TypeDef) bool {
	for _, im := range d.Impls {
		if im.Trait != nil && im.Trait.Name == "DerefMut" && im.Trait.Mod != nil && im.Trait.Mod.Crate == ck.in.g.std {
			return true
		}
	}
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait != nil && bi.Trait.Name == "DerefMut" && bi.Trait.Mod != nil && bi.Trait.Mod.Crate == ck.in.g.std {
			return true
		}
	}
	return false
}

// hasIndex reports whether user type d implements `std::ops::Index`.
func (ck *checker) hasIndex(d *TypeDef) bool {
	if d == nil || d.Mod == nil || d.Mod.Crate != ck.in.g.main {
		return false
	}
	for _, im := range d.Impls {
		if im.Trait != nil && im.Trait.Name == "Index" && im.Trait.Mod != nil && im.Trait.Mod.Crate == ck.in.g.std {
			return true
		}
	}
	return false
}

// hasIndexMut reports whether user type d implements `std::ops::IndexMut`.
func (ck *checker) hasIndexMut(d *TypeDef) bool {
	for _, im := range d.Impls {
		if im.Trait != nil && im.Trait.Name == "IndexMut" && im.Trait.Mod != nil && im.Trait.Mod.Crate == ck.in.g.std {
			return true
		}
	}
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait != nil && bi.Trait.Name == "IndexMut" && bi.Trait.Mod != nil && bi.Trait.Mod.Crate == ck.in.g.std {
			return true
		}
	}
	return false
}

// isNotUnpin conservatively reports whether t is certainly `!Unpin`
// (contains `PhantomPinned` and has no `impl Unpin`).
func (ck *checker) isNotUnpin(t *Ty, depth int) bool {
	if !t.known() || depth > 4 {
		return false
	}
	d := t.Def
	if d.Name == "PhantomPinned" && d.Mod != nil && d.Mod.Crate == ck.in.g.std {
		return true
	}
	if d.Mod == nil || d.Mod.Crate != ck.in.g.main || (d.Kind != TDStruct && d.Kind != TDEnum) {
		return false
	}
	for _, im := range d.Impls {
		if im.Trait != nil && im.Trait.Name == "Unpin" && im.Trait.Mod != nil && im.Trait.Mod.Crate == ck.in.g.std {
			return false
		}
	}
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait != nil && bi.Trait.Name == "Unpin" && bi.Trait.Mod != nil && bi.Trait.Mod.Crate == ck.in.g.std {
			return false
		}
	}
	for i := range d.Fields {
		var ft *Ty
		ck.quiet(func() { ft = ck.fieldTy(d, &d.Fields[i], t.Args) })
		if ck.isNotUnpin(ft, depth+1) {
			return true
		}
	}
	for _, v := range d.Variants {
		for i := range v.Fields {
			var ft *Ty
			ck.quiet(func() { ft = ck.fieldTy(d, &v.Fields[i], t.Args) })
			if ck.isNotUnpin(ft, depth+1) {
				return true
			}
		}
	}
	return false
}

// hasOwnMethod reports whether type t has its own method of that name
// (inherent or std), so method lookup does not autoderef past it.
func (ck *checker) hasOwnMethod(t *Ty, name string) bool {
	if !t.known() {
		return false
	}
	d := t.Def
	if d.Mod != nil && d.Mod.Crate == ck.in.g.main {
		for _, im := range d.Impls {
			if _, ok := im.Fns[name]; ok {
				return true
			}
		}
		return false
	}
	if d.Kind == TDNative && d.Name == "Pin" {
		switch name {
		case "new", "new_unchecked", "into_inner", "into_inner_unchecked",
			"as_ref", "as_mut", "set", "get_ref", "get_mut", "get_unchecked_mut",
			"map_unchecked", "map_unchecked_mut", "into_ref", "as_deref", "as_deref_mut":
			return true
		}
	}
	if d.Kind == TDNative && len(stdSigs()[d.Name+"::"+name]) > 0 {
		return true
	}
	if d.Kind == TDNative && traitBackedNatives[name] && name != "into_iter" {
		return true
	}
	return false
}

// hasIntoIterImpl reports whether user type d implements IntoIterator.
func (ck *checker) hasIntoIterImpl(d *TypeDef) bool {
	if d == nil {
		return false
	}
	for _, im := range d.Impls {
		if im.Trait != nil && im.Trait.Name == "IntoIterator" {
			return true
		}
	}
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait != nil && bi.Trait.Name == "IntoIterator" {
			return true
		}
	}
	return false
}

// checkDerefConsumesSelf reports E0507 when calling a `self`-consuming method
// on recv requires autodereferencing through a reference or overloaded Deref
// (e.g. `Ref<T>`, `Rc<T>`, `Arc<T>`, `MyBox<Vec<i32>>`, `&S` where `S: Deref<Target = Vec<usize>>`).
func (ck *checker) checkDerefConsumesSelf(e *syntax.MethodCallExpr, recv *Ty) bool {
	if !recv.known() || ck.flow.moved == nil {
		return false
	}
	cur := recv
	viaRef := false
	refMut := false
	var derefWrap *Ty
	for step := range 6 {
		if !cur.known() {
			return false
		}
		if cur.Def == refDef {
			if !viaRef {
				refMut = cur.Mut
			} else if !cur.Mut {
				refMut = false
			}
			viaRef = true
			cur = cur.arg(0)
			continue
		}
		if step > 0 {
			// Check if cur itself defines this consuming `self` method.
			// For `into_iter`, only trigger when we stepped through an overloaded
			// Deref wrapper (not a bare `&Vec<T>`, which implements IntoIterator).
			if cur.K != TyParam && !cur.Def.hasRefImpls && ck.consumesSelf(cur, e.Method) && ck.movesTy(cur) {
				if e.Method == "into_iter" && derefWrap == nil {
					return false
				}
				if derefWrap != nil {
					ck.errorf(startPos(e.Recv), "E0507", "cannot move out of dereference of `%s`", diagTypeName(derefWrap))
					return true
				}
				kind := "shared"
				if refMut {
					kind = "mutable"
				}
				if _, ok := e.Recv.(*syntax.PathExpr); ok {
					ck.errorf(startPos(e.Recv), "E0507", "cannot move out of `*%s` which is behind a %s reference", exprText(e.Recv), kind)
				} else {
					ck.errorf(startPos(e.Recv), "E0507", "cannot move out of a %s reference", kind)
				}
				return true
			}
		}
		if cur.Def == boxDef {
			if viaRef || derefWrap != nil {
				cur = cur.arg(0)
				continue
			}
			return false
		}
		if ck.hasOwnMethod(cur, e.Method) {
			return false
		}
		if e.Method == "into_iter" && ck.hasIntoIterImpl(cur.Def) {
			return false
		}
		if target, _, overloaded := ck.derefTargetTy(cur); overloaded && target.known() {
			if derefWrap == nil {
				derefWrap = cur
			}
			cur = target
			continue
		}
		return false
	}
	return false
}

// isOverloadedAssignPlace reports whether assigning to e (`v[i] = x` on Vec/VecDeque/
// user IndexMut, or `*x = y` on user DerefMut) desugars to a mutable borrow of the
// base (E0596) rather than a built-in place assignment (E0594).
func (ck *checker) isOverloadedAssignPlace(e syntax.Expr) bool {
	switch x := unparenExpr(e).(type) {
	case *syntax.IndexExpr:
		bt, _, _ := ck.placeMutWhy(x.X)
		if !bt.known() {
			bt = ck.exprTys[x.X]
		}
		bt = stripRefs(bt)
		if !bt.known() {
			return false
		}
		d := bt.Def
		if d == vecDef || (d.Kind == TDNative && d.Name == "VecDeque") {
			return true
		}
		return ck.hasIndex(d) && ck.hasIndexMut(d)
	case *syntax.UnaryExpr:
		if x.Op != "*" {
			return false
		}
		bt, _, _ := ck.placeMutWhy(x.X)
		if !bt.known() {
			bt = ck.exprTys[x.X]
		}
		bt = stripRefs(bt)
		if !bt.known() || bt.Def == refDef || bt.Def == boxDef || bt.Def == ptrDef {
			return false
		}
		_, canMut, overloaded := ck.derefTargetTy(bt)
		return overloaded && canMut
	}
	return false
}

// copyImplMatches reports whether `impl Copy` im may match concrete type t.
// Returns false when im's self type specifies concrete type arguments that
// clearly conflict with t's arguments (e.g. `Example<E, Immutable<'a>>` vs
// `Example<E, NoLifetime>`).
func (ck *checker) copyImplMatches(im *Impl, t *Ty) bool {
	pt, ok := im.SelfAST.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return true
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	if ga == nil || len(ga.Args) != len(t.Args) {
		return true
	}
	paramSet := map[string]bool{}
	for _, p := range im.Params {
		paramSet[p] = true
	}
	for i, a := range ga.Args {
		if a.Type == nil || t.Args[i] == nil || !t.Args[i].known() {
			continue
		}
		// Skip bare impl type params (e.g. `E`).
		if apt, ok := a.Type.(*syntax.PathType); ok && apt.Path != nil && len(apt.Path.Segments) == 1 && !apt.Path.Global && apt.Path.QSelf == nil && paramSet[apt.Path.Segments[0].Name] {
			continue
		}
		// Compare outer concrete type constructor if resolvable.
		var implArg *Ty
		ck.quiet(func() { implArg = ck.in.resolveTyIn(a.Type, im.Mod, nil, nil) })
		if implArg.known() && implArg.Def != t.Args[i].Def {
			return false
		}
	}
	return true
}

// checkPackedDerives reports E0507 when a `#[repr(packed)]` struct derives a
// builtin trait that accesses fields by shared reference (`Debug`, `PartialEq`,
// `PartialOrd`, `Ord`, `Hash`, `Clone`) and has a concrete non-Copy field.
func (ck *checker) checkPackedDerives(def *TypeDef, g *syntax.Generics, fieldLists [][]syntax.Field, enum bool) {
	if enum || def == nil || reprOf(def).packed == 0 {
		return
	}
	needsCopy := false
	for _, tr := range []string{"Debug", "PartialEq", "PartialOrd", "Ord", "Hash", "Clone"} {
		if def.Derives[tr] {
			needsCopy = true
			break
		}
	}
	if !needsCopy {
		return
	}
	env := map[string]*Ty{}
	for _, p := range g.Params {
		if p.Kind != syntax.LifetimeParam {
			env[p.Name] = &Ty{K: TyParam, Name: p.Name}
		}
	}
	for _, fs := range fieldLists {
		for _, f := range fs {
			var ft *Ty
			ck.quiet(func() { ft = ck.in.resolveTyIn(f.Type, ck.mod, env, nil) })
			if ft == nil || tyHasParam(ft) {
				continue
			}
			if ck.movesTy(ft) || ck.dynSized(ft, 0) {
				pos := f.Pos
				if pos.Line == 0 && f.Type != nil {
					pos = typePos(f.Type)
				}
				ck.errorf(pos, "E0507", "cannot move out of a shared reference")
			}
		}
	}
}

func tyHasParam(t *Ty) bool {
	if t == nil {
		return false
	}
	if t.K == TyParam {
		return true
	}
	for _, a := range t.Args {
		if tyHasParam(a) {
			return true
		}
	}
	return false
}

// stdMutMethod reports whether calling method name on std type t certainly
// requires `&mut self`.
func stdMutMethod(t *Ty, name string) bool {
	if !t.known() {
		return false
	}
	d := t.Def
	switch {
	case d == charDef || d == strDef || d == stringDef || d == sliceDef || d == intDefs[U8]:
		return name == "make_ascii_uppercase" || name == "make_ascii_lowercase"
	case d == optionDef:
		switch name {
		case "take", "replace", "insert", "get_or_insert", "get_or_insert_with", "get_or_insert_default":
			return true
		}
	case d.Kind == TDNative:
		switch d.Name {
		case "BufWriter", "File":
			switch name {
			case "flush", "write", "write_all", "write_fmt":
				return true
			}
		case "BufReader":
			switch name {
			case "read", "read_exact", "read_to_end", "read_to_string", "read_line":
				return true
			}
		}
	}
	return false
}

// structTurboArgs resolves explicit generic type arguments written on a
// struct literal path (`MyVec::<Box<_>> { ... }`).
func (ck *checker) structTurboArgs(def *TypeDef, p *syntax.Path) []*Ty {
	if p == nil || len(p.Segments) == 0 {
		return nil
	}
	ga := p.Segments[len(p.Segments)-1].Args
	if ga == nil {
		return nil
	}
	var args []*Ty
	for _, a := range ga.Args {
		if a.Type == nil || a.AssocName != "" {
			continue
		}
		var t *Ty
		ck.quiet(func() { t = ck.resolve(a.Type) })
		args = append(args, t)
	}
	if len(args) != len(def.Generics) {
		return nil
	}
	return args
}

// indexCallRet returns `&Output` when a call expression invokes
// `std::ops::Index::index(recv, idx)` on a known std/user indexable type.
func (ck *checker) indexCallRet(e *syntax.CallExpr, args []*Ty) *Ty {
	if len(args) != 2 || !args[0].known() {
		return nil
	}
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
		return nil
	}
	segs := pe.Path.Segments
	if segs[len(segs)-1].Name != "index" || segs[len(segs)-2].Name != "Index" {
		return nil
	}
	base := stripRefs(args[0])
	if !base.known() {
		return nil
	}
	var out *Ty
	_, isRange := unparenExpr(e.Args[1]).(*syntax.RangeExpr)
	switch d := base.Def; {
	case isRange && (d == stringDef || d == strDef):
		out = defTy(strDef)
	case isRange && (d == vecDef || d == sliceDef || d == arrayDef):
		out = defTy(sliceDef, base.arg(0))
	case !isRange && (d == vecDef || d == sliceDef || d == arrayDef):
		out = base.arg(0)
	case d.Kind == TDNative && (d.Name == "HashMap" || d.Name == "BTreeMap") && len(base.Args) == 2:
		out = base.Args[1]
	case ck.hasIndex(d):
		out = ck.userIndexOutput(base)
	}
	if out == nil {
		return nil
	}
	return defTy(refDef, out) // shared `&Output`
}

// checkRvalueMutMethod reports E0596 when a `&mut self` method is called on a
// non-place expression (like `Index::index(&v, 1..2).make_ascii_uppercase()` or
// a call returning `&T` / `Pin<&T>`) whose autoderef chain hits a shared `&`
// reference or Deref-without-DerefMut.
// sharedRefImplsMutMethod reports whether `&T` itself implements the mutating
// trait method `name` (e.g. `impl io::Write for &File`), so calling it on a
// temporary `&T` or a `mut` binding of type `&T` borrows the reference itself
// as `&mut (&T)` instead of dereferencing through `&`.
func sharedRefImplsMutMethod(rt *Ty, name string) bool {
	if !rt.known() || rt.Def != refDef || rt.Mut {
		return false
	}
	inner := rt.arg(0)
	if !inner.known() || inner.Def.Kind != TDNative {
		return false
	}
	if inner.Def.Name == "File" {
		switch name {
		case "flush", "write", "write_all", "write_fmt":
			return true
		}
	}
	return false
}

func (ck *checker) checkRvalueMutMethod(e *syntax.MethodCallExpr, recv *Ty) {
	if !recv.known() {
		return
	}
	rt := recv
	blocked := false
	var derefWrap *Ty
	for range 8 {
		if !rt.known() {
			return
		}
		if sharedRefImplsMutMethod(rt, e.Method) {
			if blocked {
				if derefWrap != nil {
					ck.errorf(startPos(e.Recv), "E0596", "cannot borrow data in dereference of `%s` as mutable", diagTypeName(derefWrap))
				} else {
					ck.errorf(startPos(e.Recv), "E0596", "cannot borrow data in a `&` reference as mutable")
				}
			}
			return
		}
		if ck.needsMutSelf(rt, e.Method) {
			if blocked {
				if derefWrap != nil {
					ck.errorf(startPos(e.Recv), "E0596", "cannot borrow data in dereference of `%s` as mutable", diagTypeName(derefWrap))
				} else {
					ck.errorf(startPos(e.Recv), "E0596", "cannot borrow data in a `&` reference as mutable")
				}
			}
			return
		}
		if rt.Def == refDef {
			if !rt.Mut {
				blocked = true
			}
			rt = rt.arg(0)
			continue
		}
		if rt.Def == boxDef {
			rt = rt.arg(0)
			continue
		}
		if ck.hasOwnMethod(rt, e.Method) {
			return
		}
		if target, canMut, overloaded := ck.derefTargetTy(rt); overloaded && target.known() {
			if !canMut {
				blocked = true
				if derefWrap == nil {
					derefWrap = rt
				}
			}
			rt = target
			continue
		}
		return
	}
}

// iterElemTy returns the Item type yielded by iterator expression recv (of
// type recvTy), using either the inferred `Iter<T>` type or structural
// patterns like `.iter()`, `.values()`, `.enumerate()`, `.into_iter()`.
func (ck *checker) iterElemTy(recv syntax.Expr, recvTy *Ty) *Ty {
	if recvTy.known() && recvTy.Def == iterDef && len(recvTy.Args) == 1 && recvTy.Args[0] != nil {
		return recvTy.Args[0]
	}
	if el := ck.intoIterElemTy(recv); el != nil {
		return el
	}
	if el := ck.forItemTy(recvTy, recv); el != nil {
		return el
	}
	mc, ok := unparenExpr(recv).(*syntax.MethodCallExpr)
	if !ok || len(mc.Args) != 0 {
		return nil
	}
	switch mc.Method {
	case "enumerate":
		if inner := ck.iterElemTy(mc.Recv, ck.exprTys[mc.Recv]); inner != nil {
			return defTy(tupleDef, usizeTy, inner)
		}
	case "iter", "iter_mut", "values", "values_mut", "keys":
		st := stripRefs(ck.exprTys[mc.Recv])
		if !st.known() {
			return nil
		}
		switch {
		case (mc.Method == "iter" || mc.Method == "iter_mut") && (st.Def == vecDef || st.Def == sliceDef || st.Def == arrayDef) && st.arg(0) != nil:
			r := defTy(refDef, st.arg(0))
			r.Mut = mc.Method == "iter_mut"
			return r
		case st.Def.Kind == TDNative && (st.Def.Name == "HashMap" || st.Def.Name == "BTreeMap") && len(st.Args) >= 2:
			k, v := st.Args[0], st.Args[1]
			switch mc.Method {
			case "iter":
				if k != nil && v != nil {
					return defTy(tupleDef, defTy(refDef, k), defTy(refDef, v))
				}
			case "keys":
				if k != nil {
					return defTy(refDef, k)
				}
			case "values", "values_mut":
				if v != nil {
					r := defTy(refDef, v)
					r.Mut = mc.Method == "values_mut"
					return r
				}
			}
		}
	}
	return nil
}

// methodClosureHints returns parameter type hints for a closure argument at
// argIdx of method call e (with receiver type recv).
func (ck *checker) methodClosureHints(e *syntax.MethodCallExpr, recv *Ty, argIdx int) []*Ty {
	if !recv.known() {
		if mc, ok := unparenExpr(e.Recv).(*syntax.MethodCallExpr); ok && len(mc.Args) == 0 && (mc.Method == "as_ref" || mc.Method == "as_mut") {
			if st := stripRefs(ck.exprTys[mc.Recv]); st.known() && st.Def == optionDef && len(st.Args) == 1 && st.Args[0] != nil {
				r := defTy(refDef, st.Args[0])
				r.Mut = mc.Method == "as_mut"
				recv = defTy(optionDef, r)
			}
		}
	}
	// Option<T> combinators (including `opt.as_ref().map(...)`).
	if recv.known() && recv.Def == optionDef && len(recv.Args) == 1 && recv.Args[0] != nil {
		inner := recv.Args[0]
		switch e.Method {
		case "map", "and_then":
			if argIdx == 0 {
				return []*Ty{inner}
			}
		case "filter", "inspect":
			if argIdx == 0 {
				return []*Ty{defTy(refDef, inner)}
			}
		case "map_or", "map_or_else":
			if argIdx == 1 {
				return []*Ty{inner}
			}
		}
	}
	// Iterator adapters and consumers.
	elem := ck.iterElemTy(e.Recv, recv)
	if elem == nil {
		return nil
	}
	switch e.Method {
	case "map", "filter_map", "flat_map", "for_each", "any", "all", "position":
		if argIdx == 0 {
			return []*Ty{elem}
		}
	case "filter", "find", "rposition", "inspect", "skip_while", "take_while", "max_by_key", "min_by_key":
		if argIdx == 0 {
			return []*Ty{defTy(refDef, elem)}
		}
	case "fold", "try_fold":
		if argIdx == 1 {
			return []*Ty{nil, elem}
		}
	}
	return nil
}

// fnMutCallRefCheck reports E0596 when calling a `dyn FnMut` value reached
// through a `&` shared reference (e.g. `&&mut dyn FnMut()` or `&dyn FnMut()`),
// or an owned `Box<dyn FnMut>` / `dyn FnMut` bound without `mut`.
func (ck *checker) fnMutCallRefCheck(callee *syntax.PathExpr, v *checkVar) bool {
	if !v.ty.known() {
		return false
	}
	t := v.ty
	behindShared := false
	viaRef := false
	for range 8 {
		if t == nil {
			return false
		}
		if t.K == TyDyn {
			if ck.dynIsFnMutOnly(t) {
				if behindShared {
					ck.errorf(startPos(callee), "E0596", "cannot borrow `*%s` as mutable, as it is behind a `&` reference", v.name)
					return true
				}
				if !viaRef && v.immut {
					ck.errorf(startPos(callee), "E0596", "cannot borrow `%s` as mutable, as it is not declared as mutable", v.name)
					return true
				}
			}
			return false
		}
		if !t.known() {
			return false
		}
		switch t.Def {
		case refDef:
			viaRef = true
			if !t.Mut {
				behindShared = true
			}
			t = t.arg(0)
		case boxDef:
			t = t.arg(0)
		default:
			return false
		}
	}
	return false
}

func (ck *checker) dynIsFnMutOnly(t *Ty) bool {
	if t == nil || t.K != TyDyn {
		return false
	}
	hasFnMut := false
	for _, tr := range t.Traits {
		if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.std {
			continue
		}
		switch tr.Name {
		case "FnMut":
			hasFnMut = true
		case "Fn":
			return false
		}
	}
	return hasFnMut
}

// noteClosureMut records a mutable borrow (isBorrow == true) or write
// (isBorrow == false) of captured local idx inside enclosing closures.
func (ck *checker) noteClosureMut(idx int, pos syntax.Pos, isBorrow bool) {
	if idx < 0 || idx >= len(ck.vars) || pos.Line == 0 {
		return
	}
	for k := len(ck.closureMarks) - 1; k >= 0; k-- {
		s := &ck.closureMarks[k]
		if idx >= s.mark {
			continue
		}
		if s.mutAt.Line == 0 || (isBorrow && !s.mutBorrow) {
			s.mutAt, s.mutVar, s.mutBorrow = pos, ck.vars[idx].name, isBorrow
		}
		if s.move {
			break
		}
	}
}

// noteClosurePartMove records a move of a field chain (`x.0`, `self.b`) of a
// captured local in enclosing closures (for E0507 in Fn/FnMut closures).
func (ck *checker) noteClosurePartMove(e syntax.Expr) {
	if ck.flow.closure == 0 || !ck.movesTy(ck.exprTys[e]) {
		return
	}
	if _, ok := unparenExpr(e).(*syntax.FieldExpr); !ok {
		return
	}
	i, path := ck.placePath(e)
	if i < 0 || len(path) == 0 {
		return
	}
	for _, s := range path {
		if s == "*" || s == "[_]" || s == fruRead {
			return
		}
	}
	ck.closureUnique(i, false)
	ck.noteClosureMove(i, startPos(e))
}

// noteClosureFieldStmtMove records a move from a semicolon expression statement
// inside a closure (`self.b;` or `x;`) when it moves a captured place.
func (ck *checker) noteClosureFieldStmtMove(e syntax.Expr) {
	if ck.flow.closure == 0 || ck.flow.moved == nil {
		return
	}
	u := unparenExpr(e)
	if !ck.movesTy(ck.exprTys[u]) {
		return
	}
	switch u.(type) {
	case *syntax.PathExpr:
		if i := ck.varIdx(u); i >= 0 {
			ck.closureUnique(i, false)
			ck.noteClosureMove(i, startPos(u))
		}
	case *syntax.FieldExpr:
		ck.noteClosurePartMove(u)
	}
}

// noteClosureIfMutRefMove records moves of captured `&mut T` locals returned
// from `if`/`else` branches inside a closure (`*if c { a } else { b } = 42;`),
// where the branches move the `&mut` rather than reborrowing it.
func (ck *checker) noteClosureIfMutRefMove(branch syntax.Expr) {
	if ck.flow.closure == 0 || branch == nil {
		return
	}
	tail := unparenExpr(branch)
	if b, ok := tail.(*syntax.BlockExpr); ok && !b.Async && !b.Const && b.Label == "" {
		if n := len(b.Stmts); n > 0 {
			if es, ok := b.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi {
				tail = unparenExpr(es.Expr)
			} else {
				return
			}
		} else {
			return
		}
	}
	pe, ok := tail.(*syntax.PathExpr)
	if !ok {
		return
	}
	i := ck.varIdx(pe)
	if i < 0 || !isMutRefTy(ck.vars[i].ty) {
		return
	}
	ck.closureUnique(i, false)
	ck.noteClosureMove(i, startPos(pe))
}

// checkImplicitMutReborrow checks arguments passed to `&mut T` parameters of
// function fd: passing a `&mut` place expression (not an explicit `&mut ...`)
// implicitly reborrows it. If the place is behind `&` / static / guard, that
// is E0596; if it is a captured local, it makes enclosing closures FnMut.
func (ck *checker) checkImplicitMutReborrow(fd *FnDef, argExprs []syntax.Expr, args []*Ty) {
	if fd == nil || fd.Item == nil {
		return
	}
	params := fd.Item.Sig.Params
	for i, prm := range params {
		if i >= len(argExprs) || i >= len(args) {
			break
		}
		rt, ok := prm.Type.(*syntax.RefType)
		if !ok || !rt.Mut {
			continue
		}
		a := unparenExpr(argExprs[i])
		if _, isRef := a.(*syntax.RefExpr); isRef {
			continue
		}
		if !isMutRefTy(args[i]) {
			continue
		}
		if _, m, why := ck.placeMutWhy(a); m == 0 && isSharedMutReason(why) {
			ck.errorf(startPos(a), "E0596", "cannot borrow `*%s` as mutable, as it is behind a `&` reference", exprText(a))
			continue
		}
		if ri := ck.rootVar(a); ri >= 0 {
			ck.closureUnique(ri, true)
			ck.noteClosureMut(ri, startPos(a), true)
		}
	}
}

// checkStaticClosureKind checks a static/const initializer like
// `static FN: &'static (dyn Fn() -> Box<dyn Fn() -> Box<i32>> + Sync) = &|| { ... };`
// where the outer closure's return expression is checked against the Fn trait's
// declared return type.
func (ck *checker) checkStaticClosureKind(t syntax.Type, e syntax.Expr) {
	if t == nil || e == nil {
		return
	}
	ck.closureSiteKind(t, e)
	// Unwrap `&|| { ... }` against `&(dyn Fn(...) -> Ret + ...)`.
	re, ok := unparenExpr(e).(*syntax.RefExpr)
	if !ok {
		return
	}
	cl, ok := unparenExpr(re.X).(*syntax.ClosureExpr)
	if !ok {
		return
	}
	rt, ok := t.(*syntax.RefType)
	if !ok {
		return
	}
	elem := rt.Elem
	for {
		pt, ok := elem.(*syntax.ParenType)
		if !ok {
			break
		}
		elem = pt.Elem
	}
	dt, ok := elem.(*syntax.DynTraitType)
	if !ok {
		return
	}
	for _, b := range dt.Bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		seg := b.Trait.Segments[len(b.Trait.Segments)-1]
		if seg.Name == "Fn" || seg.Name == "FnMut" {
			if mv, ok := ck.closureMoves[cl]; ok {
				ck.errorf(mv.moveAt, "E0507", "cannot move out of `%s`, a captured variable in an `%s` closure", mv.moveVar, seg.Name)
			}
		}
		if seg.Args != nil && seg.Args.Output != nil {
			tail := unparenExpr(cl.Body)
			if blk, ok := tail.(*syntax.BlockExpr); ok && len(blk.Stmts) > 0 {
				if es, ok := blk.Stmts[len(blk.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
					tail = es.Expr
				}
			}
			ck.closureSiteKind(seg.Args.Output, tail)
		}
	}
}

// ed2021ClosureRefAssign checks whether an assignment to a place behind `&`
// inside a non-move closure in edition >= 2021 fails at closure capture time
// with E0596 (RFC 2229 disjoint capture) instead of E0594.
func (ck *checker) ed2021ClosureRefAssign(e syntax.Expr) bool {
	if ck.in.g.edition < syntax.Edition2021 || ck.flow.closure == 0 {
		return false
	}
	i, _ := ck.placePath(e)
	if i < 0 {
		return false
	}
	for k := len(ck.closureMarks) - 1; k >= 0; k-- {
		s := &ck.closureMarks[k]
		if i < s.mark && !s.move && s.pos.Line > 0 {
			ck.errorf(s.pos, "E0596", "cannot borrow `%s` as mutable, as it is behind a `&` reference", exprText(e))
			return true
		}
	}
	return false
}
