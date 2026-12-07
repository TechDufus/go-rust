package interp

import "github.com/TechDufus/go-rust/syntax"

// Conversions into user types (E0277). A value of type S converts into a
// user type T through `impl From<S> for T`, a user `impl Into<T> for S`, or
// because S is T. When every From impl written for T names another source
// type and nothing generic could apply, rustc rejects `let b: T =
// s.into();`, `T::from(s)` and an `impl Into<T>` argument s.

// fromMissing reports whether user type target certainly has no From
// conversion from src.
func (ck *checker) fromMissing(target, src *Ty) bool {
	if !target.known() || !src.known() || src.K == TyParam || src.K == TyDyn {
		return false
	}
	d := target.Def
	// Selected std From conversions that certainly do not exist (orphan rules
	// forbid user crates from adding them).
	if d == refDef && !target.Mut && target.arg(0).known() && target.arg(0).Def == strDef && src.Def == stringDef {
		return true // `&str: From<String>` does not exist
	}
	if d == stringDef && src.Def == refDef && src.arg(0).known() && src.arg(0).Def == refDef && src.arg(0).arg(0).known() && src.arg(0).arg(0).Def == strDef {
		return true // `String: From<&&str>` does not exist
	}
	if d.Mod == nil || d.Mod.Crate != ck.in.g.main || (d.Kind != TDStruct && d.Kind != TDEnum) {
		return false
	}
	if !tyHeadsDiffer(target, src) {
		return false // `impl<T> From<T> for T`
	}
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait != nil && (bi.Trait.Name == "From" || bi.Trait.Name == "Into") {
			return false
		}
	}
	for _, im := range d.Impls {
		if !isStdConvTrait(ck, im.Trait, "From") {
			continue
		}
		x := ck.convTraitArg(im)
		if x == nil || !tyHeadsDiffer(x, src) {
			return false
		}
	}
	for _, im := range ck.in.g.userImpls {
		if !isStdConvTrait(ck, im.Trait, "Into") {
			continue
		}
		x := ck.convTraitArg(im)
		if x != nil && tyHeadsDiffer(x, target) {
			continue // converts into another type
		}
		if im.SelfDef == nil || wrapperSelf(im) || !tyHeadsDiffer(defTy(im.SelfDef), src) {
			return false // may be an impl for src
		}
	}
	return true
}

// isStdConvTrait reports whether tr is std's conversion trait name.
func isStdConvTrait(ck *checker, tr *TraitDef, name string) bool {
	return tr != nil && tr.Name == name && tr.Mod != nil && tr.Mod.Crate == ck.in.g.std
}

// convTraitArg resolves the type argument of the From/Into trait im
// implements (nil when it is generic or unresolved).
func (ck *checker) convTraitArg(im *Impl) *Ty {
	if im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
		return nil
	}
	ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
	if ga == nil || len(ga.Args) != 1 || ga.Args[0].Type == nil {
		return nil
	}
	env := map[string]*Ty{}
	for _, p := range im.Params {
		env[p] = nil
	}
	var t *Ty
	ck.quiet(func() { t = ck.in.resolveTyIn(ga.Args[0].Type, im.Mod, env, nil) })
	if t == nil || t.K == TyParam {
		return nil
	}
	return t
}

// intoLet checks `let b: T = s.into();`.
func (ck *checker) intoLet(init syntax.Expr, want *Ty) {
	m, ok := unparenExpr(init).(*syntax.MethodCallExpr)
	if !ok || m.Method != "into" || len(m.Args) != 0 || m.Turbo != nil {
		return
	}
	src := ck.exprTys[m.Recv]
	if ck.ownInto(src) {
		return
	}
	if ck.fromMissing(want, src) {
		ck.errorf(m.Pos, "E0277", "the trait bound `%s: Into<%s>` is not satisfied", diagTypeName(src), diagTypeName(want))
	}
}

// ownInto reports whether a user impl may give values of type t (or what
// they reference) a method named into of their own: an impl of t's user
// type defining it, or a blanket impl.
func (ck *checker) ownInto(t *Ty) bool {
	for _, bi := range ck.in.g.blanketImpls {
		if _, ok := bi.Fns["into"]; ok {
			return true
		}
	}
	for range 8 {
		if !t.known() {
			return true
		}
		if t.Def != refDef {
			break
		}
		t = t.arg(0)
	}
	for _, im := range t.Def.Impls {
		if _, ok := im.Fns["into"]; ok {
			return true
		}
	}
	return false
}

// fromCall checks `T::from(s)` for a user type T without an inherent
// `from`.
func (ck *checker) fromCall(e *syntax.CallExpr, args []*Ty) {
	pe, ok := e.Fn.(*syntax.PathExpr)
	if !ok || len(e.Args) != 1 || len(args) != 1 || pe.Path.QSelf != nil {
		return
	}
	segs := pe.Path.Segments
	if len(segs) < 2 || segs[len(segs)-1].Name != "from" || segs[len(segs)-1].Args != nil {
		return
	}
	var d *TypeDef
	ck.quiet(func() {
		d, _ = ck.in.resolvePathIn(&syntax.Path{Pos: pe.Path.Pos, Global: pe.Path.Global, Segments: segs[:len(segs)-1]}, nsType, ck.mod, nil).(*TypeDef)
	})
	if d == nil {
		return
	}
	for _, im := range d.Impls {
		if _, ok := im.Fns["from"]; ok && im.Trait == nil {
			return // an inherent `from`
		}
	}
	target := defTy(d)
	if ck.fromMissing(target, args[0]) {
		// When `d` has no user `impl From<...> for d`, rustc selects the unique
		// blanket `impl<T> From<T> for T` and reports E0308 on the argument.
		hasUserFrom := false
		for _, im := range d.Impls {
			if im.Trait != nil && isStdConvTrait(ck, im.Trait, "From") {
				hasUserFrom = true
				break
			}
		}
		if !hasUserFrom {
			ck.errorf(startPos(e.Args[0]), "E0308", "mismatched types: expected `%s`, found `%s`", d.Name, diagTypeName(args[0]))
		} else {
			ck.errorf(startPos(e.Fn), "E0277", "the trait bound `%s: From<%s>` is not satisfied", d.Name, diagTypeName(args[0]))
		}
	}
}
