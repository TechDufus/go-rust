package interp

import "github.com/TechDufus/go-rust/syntax"

// Iterators in the inference pass. Every std iterator is the type
// `Iter<Item>` (iterDef, known to the inferer only): its producers and
// Iterator methods are listed in std_sigs.rs. Ranges keep their own
// (unmodelled) type; a range with a numeric start is an iterator over that
// type where it is iterated or receives a method call.
var iterDef = &TypeDef{Name: "Iterator", Path: "Iterator", Kind: TDNative}

// rangeIter returns the iterator a range expression e stands for, or nil.
func (in *inferer) rangeIter(e syntax.Expr) *term {
	rx, ok := unparenExpr(e).(*syntax.RangeExpr)
	if !ok {
		return nil
	}
	if el := in.rangeElems[rx]; el != nil {
		return con(iterDef, el)
	}
	return nil
}

// sumOrProduct types `it.sum()` / `it.product()` over an iterator of item,
// with the result type written as a turbofish or expected by the context,
// and reports E0277 when that primitive number cannot be made from items of
// that type (std implements Sum<N> and Sum<&N> for each number type N only;
// other crates may add impls only for their own types).
func (in *inferer) sumOrProduct(e *syntax.MethodCallExpr, item, exp *term) *term {
	target, pos := exp, e.Pos
	if e.Turbo != nil && len(e.Turbo.Args) == 1 && e.Turbo.Args[0].Type != nil {
		target, pos = in.resolve(e.Turbo.Args[0].Type), typePos(e.Turbo.Args[0].Type)
	}
	if target == nil {
		return &term{k: tVar, gen: true, bounded: true}
	}
	s := find(target)
	if s.k != tCon || !isIntDef(s.def) && !isFloatDef(s.def) || s.def == litIntDef || s.def == litFloatDef {
		return target
	}
	el := find(item)
	if el.k == tRef {
		el = find(el.args[0])
	}
	bad := false
	switch {
	case el.k == tTuple && len(el.args) == 0:
		bad = true
	case el.k == tVar && el.lit == litInt:
		bad = !isIntDef(s.def)
	case el.k == tVar && el.lit == litFloat:
		bad = !isFloatDef(s.def)
	case el.k == tCon && (isIntDef(el.def) || isFloatDef(el.def) || el.def == boolDef || el.def == charDef):
		bad = el.def != s.def
	}
	if bad {
		if e.Method == "sum" {
			in.report(pos, "E0277", "a value of type `%s` cannot be made by summing an iterator over elements of type `%s`", termString(s), termString(item))
		} else {
			in.report(pos, "E0277", "a value of type `%s` cannot be made by multiplying all elements of type `%s` from an iterator", termString(s), termString(item))
		}
	}
	return target
}

// iterIntoIter types `.into_iter()` on arrays, Vecs, and references to them.
func (in *inferer) iterIntoIter(recv *term) *term {
	r := find(recv)
	switch r.k {
	case tArray:
		if len(r.args) == 1 {
			if in.ck.in.g.edition >= syntax.Edition2021 {
				return con(iterDef, r.args[0])
			}
			return con(iterDef, refT(r.args[0], false))
		}
	case tCon:
		if r.def == vecDef && len(r.args) == 1 {
			return con(iterDef, r.args[0])
		}
		if r.def == iterDef && len(r.args) == 1 {
			return r
		}
	case tRef:
		if len(r.args) == 1 {
			el := find(r.args[0])
			switch el.k {
			case tArray, tSlice:
				if len(el.args) == 1 {
					return con(iterDef, refT(el.args[0], r.mut))
				}
			case tCon:
				if el.def == vecDef && len(el.args) == 1 {
					return con(iterDef, refT(el.args[0], r.mut))
				}
			}
		}
	}
	return nil
}

// vecTurbo is the term of a turbofish written `Vec<X>` naming std's Vec,
// with `_` a fresh variable, else nil.
func (in *inferer) vecTurbo(t syntax.Type) *term {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	seg := pt.Path.Segments[len(pt.Path.Segments)-1]
	if seg.Name != "Vec" || seg.Args == nil || len(seg.Args.Args) != 1 || seg.Args.Args[0].Type == nil {
		return nil
	}
	if r := find(in.resolve(t)); r.k != tCon || r.def != vecDef {
		return nil
	}
	if _, inf := seg.Args.Args[0].Type.(*syntax.InferType); inf {
		return con(vecDef, newVar(litNone))
	}
	return con(vecDef, in.resolve(seg.Args.Args[0].Type))
}

// intoIterItem is the item type of u as an IntoIterator (Vec, array,
// slice reference, Option, std iterators). Anything else (a user iterator,
// whose `Item` may be `&'a T`) is the error term: it binds nothing, so a
// later pattern (`matches!(p, Pred::Ty(_))`) cannot settle it wrongly.
func (in *inferer) intoIterItem(u *term) *term {
	r := find(u)
	if ii := in.iterIntoIter(r); ii != nil && len(ii.args) == 1 {
		return ii.args[0]
	}
	if r.k == tCon && len(r.args) == 1 && (r.def == optionDef || (r.def.Name == "IntoIter" && r.def.Kind == TDNative)) {
		return r.args[0]
	}
	if it := in.userIterItem(r); it != nil {
		return it
	}
	return errT
}

// userIterItem is `<r as Iterator>::Item` for a user type with exactly one
// `impl Iterator` (syn's `punctuated::Iter<'a, T>`: `type Item = &'a T`),
// instantiated at r's arguments; nil otherwise.
func (in *inferer) userIterItem(r *term) *term {
	if r.k != tCon || r.def == nil || in.ck.in.g.iteratorTrait == nil {
		return nil
	}
	var found *Impl
	for _, im := range in.ck.in.g.userImpls {
		if im.SelfDef != r.def || im.Trait != in.ck.in.g.iteratorTrait {
			continue
		}
		if found != nil {
			return nil
		}
		found = im
	}
	if found == nil || found.Types["Item"] == nil {
		return nil
	}
	snap := in.snapshot()
	sub, env, ok := in.implInstance(found, r)
	if !ok {
		in.rollback(snap)
		return nil
	}
	var t *Ty
	in.ck.quiet(func() { t = in.ck.in.resolveTyIn(found.Types["Item"], found.Mod, env, nil) })
	if t == nil {
		in.rollback(snap)
		return nil
	}
	return in.fromTy(t, sub)
}

// iterOrIntoIter returns `Iter<T>` if recv is already `Iter<T>` or `IntoIter<T>`
// or if expr is a `.into_iter()` call on an array, Vec, or reference to one.
func (in *inferer) iterOrIntoIter(expr syntax.Expr, ty *term) *term {
	if it := in.autoderef(ty); it.k == tCon && len(it.args) == 1 {
		if it.def == iterDef {
			return it
		}
		if it.def != nil && it.def.Name == "IntoIter" && (it.def.Mod == nil || it.def.Mod.Crate == in.ck.in.g.std) {
			return con(iterDef, it.args[0])
		}
	}
	if mc, ok := unparenExpr(expr).(*syntax.MethodCallExpr); ok && mc.Method == "into_iter" && len(mc.Args) == 0 {
		if ii := in.iterIntoIter(in.expr(mc.Recv)); ii != nil {
			return ii
		}
	}
	return nil
}

// iterClonedCopied types `it.cloned()` / `it.copied()` and reports E0271 when
// `it`'s item type is certainly not a shared reference `&_`.
func (in *inferer) iterClonedCopied(e *syntax.MethodCallExpr, item *term) *term {
	el := find(item)
	if el.k == tRef && !el.mut && len(el.args) == 1 {
		return con(iterDef, el.args[0])
	}
	if (el.k == tRef && el.mut) || el.k == tCon || el.k == tTuple || el.k == tArray || el.k == tSlice || el.k == tFn || el.k == tPtr {
		in.report(e.Pos, "E0271", "expected iterator to yield `&_`, but it yields `%s`", termString(el))
		return errT
	}
	return con(iterDef, newVar(litNone))
}

// iterChain types `it.chain(other)` and reports E0271 when `other` is an
// iterator whose item type certainly mismatches `it`'s item type.
func (in *inferer) iterChain(e *syntax.MethodCallExpr, item *term) *term {
	arg := in.expr(e.Args[0])
	if r := in.rangeIter(e.Args[0]); r != nil {
		arg = r
	}
	other := in.iterOrIntoIter(e.Args[0], arg)
	if other == nil {
		if ii := in.iterIntoIter(arg); ii != nil {
			other = ii
		}
	}
	if other != nil && other.k == tCon && other.def == iterDef && len(other.args) == 1 {
		if termsCertainlyClash(item, other.args[0], 0) {
			in.report(startPos(e.Args[0]), "E0271", "expected `%s` to be an iterator that yields `%s`, but it yields `%s`", termString(other), termString(item), termString(other.args[0]))
		}
	}
	return con(iterDef, item)
}

// termsCertainlyClash reports whether two resolved terms certainly cannot unify
// (without mutating inference variables).
func termsCertainlyClash(a, b *term, depth int) bool {
	if a == nil || b == nil || depth > 8 {
		return false
	}
	a, b = find(a), find(b)
	if a == b || a.k == tErr || b.k == tErr || a.k == tNever || b.k == tNever || a.k == tParam || b.k == tParam {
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
		return termsCertainlyClash(b, a, depth+1)
	}
	if a.k != b.k {
		return true
	}
	switch a.k {
	case tRef:
		return a.mut != b.mut || (len(a.args) == 1 && len(b.args) == 1 && termsCertainlyClash(a.args[0], b.args[0], depth+1))
	case tCon:
		if a.def != b.def {
			return true
		}
		for i := 0; i < len(a.args) && i < len(b.args); i++ {
			if termsCertainlyClash(a.args[i], b.args[i], depth+1) {
				return true
			}
		}
	case tTuple:
		if len(a.args) != len(b.args) {
			return true
		}
		for i := range a.args {
			if termsCertainlyClash(a.args[i], b.args[i], depth+1) {
				return true
			}
		}
	}
	return false
}
