package interp

import (
	"strconv"

	"github.com/TechDufus/go-rust/syntax"
)

// Higher-ranked trait bound (HRTB) and higher-ranked lifetime checking.
//
// Reports two families of code-less rustc errors:
//   - "higher-ranked lifetime error": impossible `where for<'a> T: 'out`
//     bounds where T mentions `'a` and `'out` is `'static` or a free lifetime.
//   - "implementation of `Tr` is not general enough": trait goals involving
//     `for<'a>` binders or higher-ranked `fn(...)` pointers where every
//     structurally matching impl fails due to `'static`-only matching,
//     lifetime conflation, an impl `'bound: 'outer` constraint, or a
//     higher-ranked vs non-higher-ranked `fn` pointer mismatch.
//
// As with all static checks in gorust, indeterminate cases are accepted so
// valid programs are never rejected.

type hrtbStatus uint8

const (
	hrtbOK hrtbStatus = iota
	hrtbNoMatch
	hrtbNotGeneral
)

type hrtbResult struct {
	status hrtbStatus
	trait  string // failing trait name when status == hrtbNotGeneral
}

type hrLtKind uint8

const (
	hrLtFree   hrLtKind = iota // outer / elided / free lifetime
	hrLtStatic                 // 'static
	hrLtBound                  // universally quantified for<'a> lifetime
)

type hrLt struct {
	kind hrLtKind
	id   int    // > 0 when kind == hrLtBound
	name string // name when kind == hrLtFree (for debugging/distinction)
}

func (a hrLt) equal(b hrLt) bool {
	if a.kind != b.kind {
		return false
	}
	if a.kind == hrLtBound {
		return a.id == b.id
	}
	return a.name == b.name
}

// checkHRTB walks the crate AST and reports higher-ranked lifetime and trait
// bound errors.
func (ck *checker) checkHRTB(f *syntax.File) {
	ck.hrtbItems(f.Items, ck.in.g.main.Root, nil, nil)
}

func (ck *checker) hrtbItems(items []syntax.Item, mod *Module, envPreds []syntax.WherePredicate, implSelf syntax.Type) {
	for _, it := range items {
		switch it := it.(type) {
		case *syntax.ModItem:
			if !it.Inline {
				continue
			}
			sub := mod
			if m, ok := mod.Types[it.Name].(*Module); ok {
				sub = m
			}
			ck.hrtbItems(it.Items, sub, nil, nil)
		case *syntax.ImplItem:
			preds := collectEnvPreds(&it.Generics, envPreds)
			ck.hrtbCheckGATImpl(it, mod, preds)
			ck.hrtbItems(it.Items, mod, preds, it.SelfTy)
		case *syntax.FnItem:
			preds := collectEnvPreds(&it.Sig.Generics, envPreds)
			ck.hrtbCheckFn(it, mod, preds, implSelf)
		case *syntax.TraitItem:
			preds := collectEnvPreds(&it.Generics, envPreds)
			ck.hrtbItems(it.Items, mod, preds, nil)
		}
	}
}

// collectEnvPreds builds the list of where-predicates in scope from g (both
// inline param bounds and explicit where clauses) appended to outer.
func collectEnvPreds(g *syntax.Generics, outer []syntax.WherePredicate) []syntax.WherePredicate {
	out := make([]syntax.WherePredicate, 0, len(outer)+len(g.Where)+len(g.Params))
	out = append(out, outer...)
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam && len(p.Bounds) > 0 {
			out = append(out, syntax.WherePredicate{
				Type:   &syntax.PathType{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: p.Name}}}},
				Bounds: p.Bounds,
			})
		}
	}
	out = append(out, g.Where...)
	return out
}

// hasImpossibleHROutlives reports whether g contains a where-clause of the
// form `for<'a, ...> Subj: 'out` where Subj directly mentions a bound lifetime
// `'a` (not solely inside a `<T as Trait>::Assoc` projection, which may drop
// `'a`) and `'out` is `'static` or a free lifetime (not bound by the same `for`).
func hasImpossibleHROutlives(g *syntax.Generics) bool {
	for _, w := range g.Where {
		if len(w.ForLifetimes) == 0 || w.Type == nil {
			continue
		}
		bound := map[string]bool{}
		for _, lt := range w.ForLifetimes {
			bound[lt] = true
		}
		if !typeDirectlyMentionsAnyLifetime(w.Type, bound) {
			continue
		}
		for _, b := range w.Bounds {
			if b.Lifetime != "" && b.Lifetime != "use" && !bound[b.Lifetime] {
				return true
			}
		}
	}
	return false
}

// typeDirectlyMentionsAnyLifetime is like typeMentionsAnyLifetime, except it
// does not look inside `<T as Trait>::Assoc` projections (whose concrete type
// may be `'static` even when `T` mentions a bound lifetime).
func typeDirectlyMentionsAnyLifetime(t syntax.Type, set map[string]bool) bool {
	if t == nil || len(set) == 0 {
		return false
	}
	switch t := t.(type) {
	case *syntax.PathType:
		if t.Path == nil || t.Path.QSelf != nil {
			return false
		}
		for _, seg := range t.Path.Segments {
			if seg.Args == nil {
				continue
			}
			for _, a := range seg.Args.Args {
				if set[a.Lifetime] || typeDirectlyMentionsAnyLifetime(a.Type, set) {
					return true
				}
			}
		}
		return false
	case *syntax.RefType:
		if set[t.Lifetime] {
			return true
		}
		return typeDirectlyMentionsAnyLifetime(t.Elem, set)
	case *syntax.PtrType:
		return typeDirectlyMentionsAnyLifetime(t.Elem, set)
	case *syntax.SliceType:
		return typeDirectlyMentionsAnyLifetime(t.Elem, set)
	case *syntax.ArrayType:
		return typeDirectlyMentionsAnyLifetime(t.Elem, set)
	case *syntax.ParenType:
		return typeDirectlyMentionsAnyLifetime(t.Elem, set)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			if typeDirectlyMentionsAnyLifetime(e, set) {
				return true
			}
		}
	case *syntax.FnPtrType:
		inner := set
		if len(t.ForLifetimes) > 0 {
			inner = copyBoolMap(set)
			for _, fl := range t.ForLifetimes {
				delete(inner, fl)
			}
		}
		for _, p := range t.Params {
			if typeDirectlyMentionsAnyLifetime(p, inner) {
				return true
			}
		}
		return typeDirectlyMentionsAnyLifetime(t.Ret, inner)
	}
	return false
}

// typeMentionsAnyLifetime reports whether t mentions any lifetime in set
// outside any nested binder that shadows it.
func typeMentionsAnyLifetime(t syntax.Type, set map[string]bool) bool {
	if t == nil || len(set) == 0 {
		return false
	}
	switch t := t.(type) {
	case *syntax.RefType:
		if set[t.Lifetime] {
			return true
		}
		return typeMentionsAnyLifetime(t.Elem, set)
	case *syntax.PtrType:
		return typeMentionsAnyLifetime(t.Elem, set)
	case *syntax.SliceType:
		return typeMentionsAnyLifetime(t.Elem, set)
	case *syntax.ArrayType:
		return typeMentionsAnyLifetime(t.Elem, set)
	case *syntax.ParenType:
		return typeMentionsAnyLifetime(t.Elem, set)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			if typeMentionsAnyLifetime(e, set) {
				return true
			}
		}
	case *syntax.PathType:
		if t.Path == nil {
			return false
		}
		if typeMentionsAnyLifetime(t.Path.QSelf, set) {
			return true
		}
		for _, seg := range t.Path.Segments {
			if seg.Args == nil {
				continue
			}
			for _, a := range seg.Args.Args {
				if set[a.Lifetime] || typeMentionsAnyLifetime(a.Type, set) {
					return true
				}
			}
			for _, in := range seg.Args.Inputs {
				if typeMentionsAnyLifetime(in, set) {
					return true
				}
			}
			if typeMentionsAnyLifetime(seg.Args.Output, set) {
				return true
			}
		}
	case *syntax.FnPtrType:
		inner := set
		if len(t.ForLifetimes) > 0 {
			inner = copyBoolMap(set)
			for _, fl := range t.ForLifetimes {
				delete(inner, fl)
			}
		}
		for _, p := range t.Params {
			if typeMentionsAnyLifetime(p, inner) {
				return true
			}
		}
		return typeMentionsAnyLifetime(t.Ret, inner)
	case *syntax.DynTraitType:
		return boundsMentionAnyLifetime(t.Bounds, set)
	case *syntax.ImplTraitType:
		return boundsMentionAnyLifetime(t.Bounds, set)
	}
	return false
}

func boundsMentionAnyLifetime(bs []syntax.Bound, set map[string]bool) bool {
	for _, b := range bs {
		if set[b.Lifetime] {
			return true
		}
		if b.Trait != nil {
			inner := set
			if len(b.ForLifetimes) > 0 {
				inner = copyBoolMap(set)
				for _, fl := range b.ForLifetimes {
					delete(inner, fl)
				}
			}
			if typeMentionsAnyLifetime(&syntax.PathType{Path: b.Trait}, inner) {
				return true
			}
		}
	}
	return false
}

func copyBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// isHRFnPtr reports whether f is a higher-ranked function pointer type:
// either an explicit `for<'a> fn(...)` whose binder lifetime appears in its
// signature, or an elided reference lifetime in its parameter list (`fn(&T)`).
func isHRFnPtr(f *syntax.FnPtrType) bool {
	if f == nil {
		return false
	}
	if len(f.ForLifetimes) > 0 {
		set := map[string]bool{}
		for _, fl := range f.ForLifetimes {
			set[fl] = true
		}
		for _, p := range f.Params {
			if typeMentionsAnyLifetime(p, set) {
				return true
			}
		}
		if typeMentionsAnyLifetime(f.Ret, set) {
			return true
		}
	}
	for _, p := range f.Params {
		if hasElidedLifetime(p) {
			return true
		}
	}
	return false
}

// hasElidedLifetime reports whether t contains an elided reference lifetime
// (`&T`, `&mut T`, `&'_ T`) or explicit `'_` path lifetime arg outside nested
// `fn(...)` / `dyn` binders.
func hasElidedLifetime(t syntax.Type) bool {
	if t == nil {
		return false
	}
	switch t := t.(type) {
	case *syntax.RefType:
		if t.Lifetime == "" || t.Lifetime == "'_" {
			return true
		}
		return hasElidedLifetime(t.Elem)
	case *syntax.PtrType:
		return hasElidedLifetime(t.Elem)
	case *syntax.SliceType:
		return hasElidedLifetime(t.Elem)
	case *syntax.ArrayType:
		return hasElidedLifetime(t.Elem)
	case *syntax.ParenType:
		return hasElidedLifetime(t.Elem)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			if hasElidedLifetime(e) {
				return true
			}
		}
	case *syntax.PathType:
		if t.Path == nil {
			return false
		}
		for _, seg := range t.Path.Segments {
			if seg.Args == nil {
				continue
			}
			for _, a := range seg.Args.Args {
				if a.Lifetime == "'_" || hasElidedLifetime(a.Type) {
					return true
				}
			}
		}
	}
	return false
}

// hrtbCheckFn inspects a function item's signature, main Termination bound,
// opaque HRTB return, and body expressions.
func (ck *checker) hrtbCheckFn(fn *syntax.FnItem, mod *Module, envPreds []syntax.WherePredicate, implSelf syntax.Type) {
	// `fn main() -> RetTy`: check user `impl Termination for RetTy` HRTB where-clauses.
	if fn.Name == "main" && implSelf == nil && fn.Sig.Ret != nil && (ck.in.g.crateType == "" || ck.in.g.crateType == "bin") {
		ck.hrtbCheckMainTermination(fn, mod, envPreds)
	}
	if fn.Body == nil {
		return
	}
	// Collect local type annotations and nested fn items in this body.
	localAST := map[string]syntax.Type{}
	localFns := map[string]*syntax.FnItem{}
	for _, p := range fn.Sig.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok && p.Type != nil {
			localAST[ip.Name] = p.Type
		}
	}
	impossibleSelf := hasImpossibleHROutlives(&fn.Sig.Generics)

	// Opaque return `-> impl for<'a> Trait<...>` returning direct call `bar()`.
	ck.hrtbCheckOpaqueReturn(fn, mod, localFns)

	ck.hrtbWalkBlock(fn.Body, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
}

func (ck *checker) hrtbWalkBlock(b *syntax.BlockExpr, mod *Module, envPreds []syntax.WherePredicate, implSelf syntax.Type, localAST map[string]syntax.Type, localFns map[string]*syntax.FnItem, impossibleSelf bool) {
	if b == nil {
		return
	}
	// First collect nested fn items declared anywhere in this block so calls
	// before declaration resolve too.
	for _, s := range b.Stmts {
		if is, ok := s.(*syntax.ItemStmt); ok {
			if nf, ok := is.Item.(*syntax.FnItem); ok {
				localFns[nf.Name] = nf
			}
		}
	}
	for _, s := range b.Stmts {
		switch s := s.(type) {
		case *syntax.ItemStmt:
			ck.hrtbItems([]syntax.Item{s.Item}, mod, envPreds, implSelf)
		case *syntax.LetStmt:
			if s.Type != nil {
				ck.hrtbCheckType(s.Type, mod, envPreds, nil)
				if ip, ok := s.Pat.(*syntax.IdentPat); ok {
					localAST[ip.Name] = s.Type
				}
			}
			if s.Init != nil {
				ck.hrtbWalkExpr(s.Init, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
			}
			if s.Else != nil {
				ck.hrtbWalkBlock(s.Else, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
			}
		case *syntax.ExprStmt:
			ck.hrtbWalkExpr(s.Expr, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		}
	}
}

func (ck *checker) hrtbWalkExpr(e syntax.Expr, mod *Module, envPreds []syntax.WherePredicate, implSelf syntax.Type, localAST map[string]syntax.Type, localFns map[string]*syntax.FnItem, impossibleSelf bool) {
	if e == nil {
		return
	}
	switch e := e.(type) {
	case *syntax.BlockExpr:
		ck.hrtbWalkBlock(e, mod, envPreds, implSelf, copyTypeMap(localAST), copyFnMap(localFns), impossibleSelf)
	case *syntax.ClosureExpr:
		if impossibleSelf {
			ck.errorf(e.Pos, "", "higher-ranked lifetime error")
		}
		ck.hrtbWalkExpr(e.Body, mod, envPreds, implSelf, copyTypeMap(localAST), copyFnMap(localFns), false)
	case *syntax.CallExpr:
		ck.hrtbCheckCall(e, mod, envPreds, implSelf, localAST, localFns)
		ck.hrtbWalkExpr(e.Fn, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		for _, a := range e.Args {
			ck.hrtbWalkExpr(a, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		}
	case *syntax.MethodCallExpr:
		ck.hrtbWalkExpr(e.Recv, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		for _, a := range e.Args {
			ck.hrtbWalkExpr(a, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		}
	case *syntax.PathExpr:
		// Check qualified paths like `<fn(&u8) as Foo>::ASSOC` or `<u32 as RefFoo<u32>>::ref_foo`.
		if e.Path != nil && e.Path.QSelf != nil && e.Path.QTrait != nil {
			ck.hrtbCheckQSelf(e.Path, startPos(e), mod, envPreds, nil)
		}
	case *syntax.ParenExpr:
		ck.hrtbWalkExpr(e.X, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.UnaryExpr:
		ck.hrtbWalkExpr(e.X, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.RefExpr:
		ck.hrtbWalkExpr(e.X, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.BinaryExpr:
		ck.hrtbWalkExpr(e.L, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		ck.hrtbWalkExpr(e.R, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.AssignExpr:
		ck.hrtbWalkExpr(e.L, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		ck.hrtbWalkExpr(e.R, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.CastExpr:
		ck.hrtbCheckType(e.Type, mod, envPreds, nil)
		ck.hrtbWalkExpr(e.X, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.IfExpr:
		ck.hrtbWalkExpr(e.Cond, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		ck.hrtbWalkBlock(e.Then, mod, envPreds, implSelf, copyTypeMap(localAST), copyFnMap(localFns), impossibleSelf)
		ck.hrtbWalkExpr(e.Else, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.MatchExpr:
		ck.hrtbWalkExpr(e.X, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		for _, arm := range e.Arms {
			ck.hrtbWalkExpr(arm.Guard, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
			ck.hrtbWalkExpr(arm.Body, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		}
	case *syntax.LoopExpr:
		ck.hrtbWalkBlock(e.Body, mod, envPreds, implSelf, copyTypeMap(localAST), copyFnMap(localFns), impossibleSelf)
	case *syntax.WhileExpr:
		ck.hrtbWalkExpr(e.Cond, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		ck.hrtbWalkBlock(e.Body, mod, envPreds, implSelf, copyTypeMap(localAST), copyFnMap(localFns), impossibleSelf)
	case *syntax.ForExpr:
		ck.hrtbWalkExpr(e.Iter, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		ck.hrtbWalkBlock(e.Body, mod, envPreds, implSelf, copyTypeMap(localAST), copyFnMap(localFns), impossibleSelf)
	case *syntax.ReturnExpr:
		ck.hrtbWalkExpr(e.X, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.BreakExpr:
		ck.hrtbWalkExpr(e.X, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.TupleExpr:
		for _, x := range e.Elems {
			ck.hrtbWalkExpr(x, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		}
	case *syntax.ArrayExpr:
		for _, x := range e.Elems {
			ck.hrtbWalkExpr(x, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		}
	case *syntax.ArrayRepeatExpr:
		ck.hrtbWalkExpr(e.Elem, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		ck.hrtbWalkExpr(e.Len, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.StructExpr:
		for _, f := range e.Fields {
			ck.hrtbWalkExpr(f.Value, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		}
		ck.hrtbWalkExpr(e.Base, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.FieldExpr:
		ck.hrtbWalkExpr(e.X, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.IndexExpr:
		ck.hrtbWalkExpr(e.X, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
		ck.hrtbWalkExpr(e.Index, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.TryExpr:
		ck.hrtbWalkExpr(e.X, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	case *syntax.AwaitExpr:
		ck.hrtbWalkExpr(e.X, mod, envPreds, implSelf, localAST, localFns, impossibleSelf)
	}
}

func copyTypeMap(m map[string]syntax.Type) map[string]syntax.Type {
	out := make(map[string]syntax.Type, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func copyFnMap(m map[string]*syntax.FnItem) map[string]*syntax.FnItem {
	out := make(map[string]*syntax.FnItem, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// hrtbCheckType walks a type AST tracking enclosing `for<...>` binders to
// check qualified projections like `for<'a> fn(<&'a () as Trait>::Ty)`.
func (ck *checker) hrtbCheckType(t syntax.Type, mod *Module, envPreds []syntax.WherePredicate, boundLts map[string]int) {
	if t == nil {
		return
	}
	switch t := t.(type) {
	case *syntax.FnPtrType:
		inner := copyIntMap(boundLts)
		nextID := maxIntVal(inner) + 1
		for _, fl := range t.ForLifetimes {
			inner[fl] = nextID
			nextID++
		}
		for _, p := range t.Params {
			ck.hrtbCheckType(p, mod, envPreds, inner)
		}
		ck.hrtbCheckType(t.Ret, mod, envPreds, inner)
	case *syntax.PathType:
		if t.Path == nil {
			return
		}
		if t.Path.QSelf != nil && t.Path.QTrait != nil {
			ck.hrtbCheckQSelf(t.Path, typePos(t), mod, envPreds, boundLts)
		}
		for _, seg := range t.Path.Segments {
			if seg.Args == nil {
				continue
			}
			for _, a := range seg.Args.Args {
				ck.hrtbCheckType(a.Type, mod, envPreds, boundLts)
			}
			for _, in := range seg.Args.Inputs {
				ck.hrtbCheckType(in, mod, envPreds, boundLts)
			}
			ck.hrtbCheckType(seg.Args.Output, mod, envPreds, boundLts)
		}
	case *syntax.RefType:
		ck.hrtbCheckType(t.Elem, mod, envPreds, boundLts)
	case *syntax.PtrType:
		ck.hrtbCheckType(t.Elem, mod, envPreds, boundLts)
	case *syntax.SliceType:
		ck.hrtbCheckType(t.Elem, mod, envPreds, boundLts)
	case *syntax.ArrayType:
		ck.hrtbCheckType(t.Elem, mod, envPreds, boundLts)
	case *syntax.ParenType:
		ck.hrtbCheckType(t.Elem, mod, envPreds, boundLts)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			ck.hrtbCheckType(e, mod, envPreds, boundLts)
		}
	}
}

func copyIntMap(m map[string]int) map[string]int {
	out := make(map[string]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func maxIntVal(m map[string]int) int {
	best := 0
	for _, v := range m {
		if v > best {
			best = v
		}
	}
	return best
}

// hrtbCheckQSelf checks `<QSelf as QTrait>::Assoc` under boundLts.
func (ck *checker) hrtbCheckQSelf(p *syntax.Path, pos syntax.Pos, mod *Module, envPreds []syntax.WherePredicate, boundLts map[string]int) {
	if p.QSelf == nil || p.QTrait == nil {
		return
	}
	var tr *TraitDef
	ck.quiet(func() { tr, _ = ck.in.resolvePathIn(p.QTrait, nsType, mod, nil).(*TraitDef) })
	if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
		return
	}
	var targs []syntax.GenericArg
	if len(p.QTrait.Segments) > 0 && p.QTrait.Segments[len(p.QTrait.Segments)-1].Args != nil {
		targs = p.QTrait.Segments[len(p.QTrait.Segments)-1].Args.Args
	}
	if !hrtbGoalRelevant(boundLts, p.QSelf, tr, targs) {
		return
	}
	res := ck.checkHRTBGoal(boundLts, p.QSelf, tr, targs, mod, envPreds, 0)
	if res.status == hrtbNotGeneral {
		ck.errorf(pos, "", "implementation of `%s` is not general enough", res.trait)
	}
}

// hrtbCheckMainTermination checks user `impl Termination for RetTy` HRTB
// where-clauses for `fn main() -> RetTy`.
func (ck *checker) hrtbCheckMainTermination(fn *syntax.FnItem, mod *Module, envPreds []syntax.WherePredicate) {
	retDef := ck.resolveNominalAST(fn.Sig.Ret, mod)
	if retDef == nil {
		return
	}
	var termTr *TraitDef
	ck.quiet(func() {
		if std := ck.in.g.std; std != nil {
			if proc, ok := std.Root.Types["process"].(*Module); ok {
				termTr, _ = proc.Types["Termination"].(*TraitDef)
			}
		}
	})
	if termTr == nil {
		return
	}
	for _, im := range termTr.Impls {
		if im.Mod == nil || im.Mod.Crate != ck.in.g.main {
			continue
		}
		if im.SelfDef != retDef {
			continue
		}
		for _, w := range im.Item.Generics.Where {
			if len(w.ForLifetimes) == 0 || w.Type == nil {
				continue
			}
			bound := map[string]int{}
			for i, fl := range w.ForLifetimes {
				bound[fl] = i + 1
			}
			for _, b := range w.Bounds {
				if b.Maybe || b.Trait == nil {
					continue
				}
				var tr *TraitDef
				ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) })
				if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
					continue
				}
				var targs []syntax.GenericArg
				if len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Args != nil {
					targs = b.Trait.Segments[len(b.Trait.Segments)-1].Args.Args
				}
				res := ck.checkHRTBGoal(bound, w.Type, tr, targs, im.Mod, envPreds, 0)
				if res.status == hrtbNotGeneral {
					ck.errorf(fn.Pos, "", "implementation of `%s` is not general enough", res.trait)
					return
				}
			}
		}
	}
}

// hrtbCheckGATImpl checks GAT bounds like
// `trait Gat { type Gat<'a>: for<'b> Lengthen<Self::Gat<'b>>; }`
// against concrete GAT definitions `impl Gat for () { type Gat<'a> = &'a str; }`.
func (ck *checker) hrtbCheckGATImpl(im *syntax.ImplItem, mod *Module, envPreds []syntax.WherePredicate) {
	if im.Trait == nil {
		return
	}
	var tr *TraitDef
	ck.quiet(func() { tr, _ = ck.in.resolvePathIn(im.Trait, nsType, mod, nil).(*TraitDef) })
	if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
		return
	}
	for _, it := range im.Items {
		ta, ok := it.(*syntax.TypeAliasItem)
		if !ok || ta.Type == nil {
			continue
		}
		decl, ok := tr.Types[ta.Name]
		if !ok || decl == nil {
			continue
		}
		// Collect GAT lifetime parameter names from impl's type alias.
		var gatLts []string
		for _, p := range ta.Generics.Params {
			if p.Kind == syntax.LifetimeParam {
				gatLts = append(gatLts, p.Name)
			}
		}
		for _, b := range decl.Bounds {
			if b.Maybe || b.Trait == nil || len(b.ForLifetimes) == 0 {
				continue
			}
			var btr *TraitDef
			ck.quiet(func() { btr, _ = ck.in.resolvePathIn(b.Trait, nsType, tr.Mod, nil).(*TraitDef) })
			if btr == nil || btr.Mod == nil || btr.Mod.Crate != ck.in.g.main {
				continue
			}
			bound := map[string]int{}
			for i, fl := range b.ForLifetimes {
				bound[fl] = i + 1
			}
			var targs []syntax.GenericArg
			if len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Args != nil {
				for _, a := range b.Trait.Segments[len(b.Trait.Segments)-1].Args.Args {
					na := a
					if a.Type != nil {
						na.Type = substSelfGAT(a.Type, ta.Name, gatLts, ta.Type)
					}
					targs = append(targs, na)
				}
			}
			res := ck.checkHRTBGoal(bound, ta.Type, btr, targs, mod, envPreds, 0)
			if res.status == hrtbNotGeneral {
				ck.errorf(typePos(ta.Type), "", "implementation of `%s` is not general enough", res.trait)
			}
		}
	}
}

// substSelfGAT rewrites `Self::Gat<'b>` to `concrete['a := 'b]` in t.
func substSelfGAT(t syntax.Type, assocName string, gatLts []string, concrete syntax.Type) syntax.Type {
	if t == nil {
		return nil
	}
	pt, ok := t.(*syntax.PathType)
	if ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 2 &&
		pt.Path.Segments[0].Name == "Self" && pt.Path.Segments[1].Name == assocName {
		ltMap := map[string]string{}
		if ga := pt.Path.Segments[1].Args; ga != nil {
			k := 0
			for _, a := range ga.Args {
				if a.Lifetime != "" && k < len(gatLts) {
					ltMap[gatLts[k]] = a.Lifetime
					k++
				}
			}
		}
		return substTypeAST(concrete, nil, ltMap)
	}
	return t
}

// hrtbCheckOpaqueReturn checks `fn foo() -> impl for<'a> Tr<&'a str> { bar() }`
// where `fn bar<Input>() -> impl Tr<Input>`: a single type parameter `Input`
// cannot be instantiated with a higher-ranked lifetime `'a`.
func (ck *checker) hrtbCheckOpaqueReturn(fn *syntax.FnItem, mod *Module, localFns map[string]*syntax.FnItem) {
	it, ok := fn.Sig.Ret.(*syntax.ImplTraitType)
	if !ok || fn.Body == nil || len(fn.Body.Stmts) == 0 {
		return
	}
	var retBound *syntax.Bound
	for i := range it.Bounds {
		if len(it.Bounds[i].ForLifetimes) > 0 && it.Bounds[i].Trait != nil {
			retBound = &it.Bounds[i]
			break
		}
	}
	if retBound == nil {
		return
	}
	var retTr *TraitDef
	ck.quiet(func() { retTr, _ = ck.in.resolvePathIn(retBound.Trait, nsType, mod, nil).(*TraitDef) })
	if retTr == nil || retTr.Mod == nil || retTr.Mod.Crate != ck.in.g.main {
		return
	}
	last, ok := fn.Body.Stmts[len(fn.Body.Stmts)-1].(*syntax.ExprStmt)
	if !ok || last.Semi {
		return
	}
	call, ok := unparenExpr(last.Expr).(*syntax.CallExpr)
	if !ok {
		return
	}
	calleeSig, calleeMod := ck.resolveCallSig(call, mod, localFns)
	if calleeSig == nil {
		return
	}
	calleeIT, ok := calleeSig.Ret.(*syntax.ImplTraitType)
	if !ok {
		return
	}
	boundSet := map[string]bool{}
	for _, fl := range retBound.ForLifetimes {
		boundSet[fl] = true
	}
	var retArgs []syntax.GenericArg
	if len(retBound.Trait.Segments) > 0 && retBound.Trait.Segments[len(retBound.Trait.Segments)-1].Args != nil {
		retArgs = retBound.Trait.Segments[len(retBound.Trait.Segments)-1].Args.Args
	}
	calleeParams := map[string]bool{}
	for _, p := range calleeSig.Generics.Params {
		if p.Kind == syntax.TypeParam {
			calleeParams[p.Name] = true
		}
	}
	for _, cb := range calleeIT.Bounds {
		if cb.Trait == nil || len(cb.ForLifetimes) > 0 {
			continue
		}
		var ctr *TraitDef
		ck.quiet(func() { ctr, _ = ck.in.resolvePathIn(cb.Trait, nsType, calleeMod, nil).(*TraitDef) })
		if ctr != retTr {
			continue
		}
		var cargs []syntax.GenericArg
		if len(cb.Trait.Segments) > 0 && cb.Trait.Segments[len(cb.Trait.Segments)-1].Args != nil {
			cargs = cb.Trait.Segments[len(cb.Trait.Segments)-1].Args.Args
		}
		if len(cargs) != len(retArgs) {
			continue
		}
		for i := range cargs {
			if cargs[i].Type == nil || retArgs[i].Type == nil {
				continue
			}
			if pt, ok := cargs[i].Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil &&
				len(pt.Path.Segments) == 1 && calleeParams[pt.Path.Segments[0].Name] {
				if typeMentionsAnyLifetime(retArgs[i].Type, boundSet) {
					ck.errorf(startPos(call), "", "implementation of `%s` is not general enough", retTr.Name)
					return
				}
			}
		}
	}
}

func (ck *checker) resolveCallSig(call *syntax.CallExpr, mod *Module, localFns map[string]*syntax.FnItem) (*syntax.FnSig, *Module) {
	pe, ok := unparenExpr(call.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil {
		return nil, nil
	}
	if pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 {
		if lf, ok := localFns[pe.Path.Segments[0].Name]; ok {
			return &lf.Sig, mod
		}
	}
	var fd *FnDef
	ck.quiet(func() { fd, _ = ck.in.resolvePathIn(pe.Path, nsValue, mod, nil).(*FnDef) })
	if fd != nil && fd.Item != nil {
		return &fd.Item.Sig, fd.Mod
	}
	return nil, nil
}

// hrtbCheckCall checks HRTB bounds and impossible higher-ranked where-clauses
// at a function call expression.
func (ck *checker) hrtbCheckCall(call *syntax.CallExpr, mod *Module, envPreds []syntax.WherePredicate, implSelf syntax.Type, localAST map[string]syntax.Type, localFns map[string]*syntax.FnItem) {
	sig, fmod := ck.resolveCallSig(call, mod, localFns)
	if sig == nil {
		return
	}
	if hasImpossibleHROutlives(&sig.Generics) {
		ck.errorf(startPos(call), "", "higher-ranked lifetime error")
	}

	// Build syntactic type-param substitution from turbofish and call args.
	subst := map[string]syntax.Type{}
	pe, _ := unparenExpr(call.Fn).(*syntax.PathExpr)
	var turbo *syntax.GenericArgs
	if pe != nil && pe.Path != nil && len(pe.Path.Segments) > 0 {
		turbo = pe.Path.Segments[len(pe.Path.Segments)-1].Args
	}
	var typeParams []string
	typeParamSet := map[string]bool{}
	for _, p := range sig.Generics.Params {
		if p.Kind == syntax.TypeParam {
			typeParams = append(typeParams, p.Name)
			typeParamSet[p.Name] = true
		}
	}
	if turbo != nil && !turbo.Paren {
		k := 0
		for _, a := range turbo.Args {
			if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
				continue
			}
			if k < len(typeParams) {
				if _, infer := a.Type.(*syntax.InferType); !infer {
					subst[typeParams[k]] = a.Type
				}
			}
			k++
		}
	}
	// Infer unbound type params from argument expressions.
	for i := 0; i < len(sig.Params) && i < len(call.Args); i++ {
		argAST := ck.exprASTType(call.Args[i], mod, localAST)
		if argAST == nil {
			continue
		}
		matchParamAST(sig.Params[i].Type, argAST, typeParamSet, subst)
	}

	// Check Fn/FnMut/FnOnce HRTB return mismatch (`assert_all::<_, &String>(id)`).
	ck.hrtbCheckFnBoundReturn(call, sig, fmod, mod, subst, localFns)

	// Check all trait bounds on sig.Generics (param bounds + where clauses).
	preds := collectEnvPreds(&sig.Generics, nil)
	for _, w := range preds {
		if w.Type == nil {
			continue
		}
		// Alpha-rename `w.ForLifetimes` to fresh names before substituting
		// caller type arguments, preventing capture of outer caller lifetimes
		// that happen to share the same name (e.g. caller `'a` vs `for<'a>`).
		wRename := map[string]string{}
		wBound := map[string]int{}
		nextID := 1
		for _, fl := range w.ForLifetimes {
			fresh := "'#hr" + strconv.Itoa(nextID)
			wRename[fl] = fresh
			wBound[fresh] = nextID
			nextID++
		}
		wTypeRenamed := substTypeAST(w.Type, nil, wRename)
		subj := substTypeAST(wTypeRenamed, subst, nil)
		// If subj still contains an unresolved type param of sig, skip.
		if typeMentionsAnyParam(subj, typeParamSet, subst) {
			continue
		}
		for _, b := range w.Bounds {
			if b.Maybe || b.Trait == nil {
				continue
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, fmod, nil).(*TraitDef) })
			if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
				continue
			}
			bRename := make(map[string]string, len(wRename)+len(b.ForLifetimes))
			for k, v := range wRename {
				bRename[k] = v
			}
			bound := copyIntMap(wBound)
			bNext := nextID
			for _, fl := range b.ForLifetimes {
				fresh := "'#hr" + strconv.Itoa(bNext)
				bRename[fl] = fresh
				bound[fresh] = bNext
				bNext++
			}
			var targs []syntax.GenericArg
			if len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Args != nil {
				for _, a := range b.Trait.Segments[len(b.Trait.Segments)-1].Args.Args {
					na := a
					if a.Lifetime != "" {
						if rep, ok := bRename[a.Lifetime]; ok {
							na.Lifetime = rep
						}
					}
					if a.Type != nil {
						renamed := substTypeAST(a.Type, nil, bRename)
						na.Type = substTypeAST(renamed, subst, nil)
					}
					targs = append(targs, na)
				}
			}
			if !hrtbGoalRelevant(bound, subj, tr, targs) {
				continue
			}
			res := ck.checkHRTBGoal(bound, subj, tr, targs, mod, envPreds, 0)
			if res.status == hrtbNotGeneral {
				// When the subject is an unconstrained type parameter with a
				// non-HRTB where-bound (e.g. `F: Foo<'x>` failing `for<'a> Foo<'a>`),
				// rustc reports E0277 ("the trait bound `for<...> F: Foo<...>` is not satisfied")
				// rather than noncode "implementation is not general enough".
				isEnvTypeParam := false
				if spt, ok := unparenType(subj).(*syntax.PathType); ok && spt.Path != nil && spt.Path.QSelf == nil && !spt.Path.Global && len(spt.Path.Segments) == 1 && spt.Path.Segments[0].Args == nil {
					sn := spt.Path.Segments[0].Name
					for _, ep := range envPreds {
						if ept, ok := unparenType(ep.Type).(*syntax.PathType); ok && ept.Path != nil && len(ept.Path.Segments) == 1 && ept.Path.Segments[0].Name == sn {
							isEnvTypeParam = true
							break
						}
					}
				}
				if isEnvTypeParam {
					ck.errorf(startPos(call), "E0277", "the trait bound `for<...> %s: %s` is not satisfied", ltSimpleTypeName(subj), res.trait)
				} else {
					ck.errorf(startPos(call), "", "implementation of `%s` is not general enough", res.trait)
				}
				return
			}
		}
	}
}

// hrtbCheckFnBoundReturn checks calls like `assert_all::<_, &String>(id)` where
// the callee requires `F: FnMut(&String) -> T` (elided higher-ranked input
// lifetime, fixed output type parameter T) and the argument is a function item
// whose return reference is tied to its input reference lifetime.
func (ck *checker) hrtbCheckFnBoundReturn(call *syntax.CallExpr, sig *syntax.FnSig, fmod, mod *Module, subst map[string]syntax.Type, localFns map[string]*syntax.FnItem) {
	typeParamSet := map[string]bool{}
	for _, p := range sig.Generics.Params {
		if p.Kind == syntax.TypeParam {
			typeParamSet[p.Name] = true
		}
	}
	preds := collectEnvPreds(&sig.Generics, nil)
	for i := 0; i < len(sig.Params) && i < len(call.Args); i++ {
		pt, ok := sig.Params[i].Type.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 {
			continue
		}
		fnParam := pt.Path.Segments[0].Name
		if !typeParamSet[fnParam] {
			continue
		}
		// Is call.Args[i] a function item?
		argPE, ok := unparenExpr(call.Args[i]).(*syntax.PathExpr)
		if !ok || argPE.Path == nil {
			continue
		}
		var argSig *syntax.FnSig
		if argPE.Path.QSelf == nil && !argPE.Path.Global && len(argPE.Path.Segments) == 1 {
			if lf, ok := localFns[argPE.Path.Segments[0].Name]; ok {
				argSig = &lf.Sig
			}
		}
		if argSig == nil {
			var fd *FnDef
			ck.quiet(func() { fd, _ = ck.in.resolvePathIn(argPE.Path, nsValue, mod, nil).(*FnDef) })
			if fd != nil && fd.Item != nil {
				argSig = &fd.Item.Sig
			}
		}
		if argSig == nil || argSig.Ret == nil || !fnRetTiedToInputRef(argSig) {
			continue
		}
		for _, w := range preds {
			wpt, ok := w.Type.(*syntax.PathType)
			if !ok || wpt.Path == nil || len(wpt.Path.Segments) != 1 || wpt.Path.Segments[0].Name != fnParam {
				continue
			}
			for _, b := range w.Bounds {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				lastSeg := b.Trait.Segments[len(b.Trait.Segments)-1]
				if !fnTraitNames[lastSeg.Name] || lastSeg.Args == nil || !lastSeg.Args.Paren || lastSeg.Args.Output == nil {
					continue
				}
				// Input must have an elided/HRTB reference lifetime.
				hasHRIn := false
				for _, in := range lastSeg.Args.Inputs {
					if hasElidedLifetime(in) {
						hasHRIn = true
						break
					}
				}
				if !hasHRIn && len(b.ForLifetimes) > 0 {
					set := map[string]bool{}
					for _, fl := range b.ForLifetimes {
						set[fl] = true
					}
					for _, in := range lastSeg.Args.Inputs {
						if typeMentionsAnyLifetime(in, set) {
							hasHRIn = true
							break
						}
					}
				}
				if !hasHRIn {
					continue
				}
				// Output must be a fixed type parameter of sig (not referencing the HRTB lifetime).
				outPT, ok := lastSeg.Args.Output.(*syntax.PathType)
				if !ok || outPT.Path == nil || len(outPT.Path.Segments) != 1 || !typeParamSet[outPT.Path.Segments[0].Name] {
					continue
				}
				ck.errorf(startPos(call), "", "implementation of `%s` is not general enough", lastSeg.Name)
				return
			}
		}
	}
}

// fnRetTiedToInputRef reports whether fnSig takes a reference parameter whose
// lifetime is tied to a reference in its return type (e.g. `fn(&String) -> &String`
// or `fn<'a>(&'a T) -> &'a U`).
func fnRetTiedToInputRef(sig *syntax.FnSig) bool {
	retRef, ok := sig.Ret.(*syntax.RefType)
	if !ok {
		return false
	}
	if retRef.Lifetime == "'static" {
		return false
	}
	if retRef.Lifetime == "" || retRef.Lifetime == "'_" {
		// Elided return lifetime comes from the sole input reference.
		for _, p := range sig.Params {
			if r, ok := p.Type.(*syntax.RefType); ok && r.Lifetime != "'static" {
				return true
			}
		}
		return false
	}
	// Named lifetime: check if any param mentions it.
	set := map[string]bool{retRef.Lifetime: true}
	for _, p := range sig.Params {
		if typeMentionsAnyLifetime(p.Type, set) {
			return true
		}
	}
	return false
}

// exprASTType recovers a syntactic syntax.Type for simple argument expressions
// (locals with explicit type annotations, statics, `&x`, `&mut x`) so
// lifetimes and `fn(...)` binders are preserved.
func (ck *checker) exprASTType(e syntax.Expr, mod *Module, localAST map[string]syntax.Type) syntax.Type {
	e = unparenExpr(e)
	switch e := e.(type) {
	case *syntax.PathExpr:
		if e.Path == nil {
			return nil
		}
		if e.Path.QSelf == nil && !e.Path.Global && len(e.Path.Segments) == 1 {
			if t, ok := localAST[e.Path.Segments[0].Name]; ok {
				return t
			}
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(e.Path, nsValue, mod, nil) })
		if cd, ok := ent.(*ConstDef); ok && cd.Type != nil {
			return cd.Type
		}
	case *syntax.RefExpr:
		if e.Raw {
			return nil
		}
		if inner := ck.exprASTType(e.X, mod, localAST); inner != nil {
			return &syntax.RefType{Mut: e.Mut, Elem: inner}
		}
	}
	return nil
}

// matchParamAST matches a callee parameter type against an argument's syntactic
// type, binding type parameters in paramSet into subst.
func matchParamAST(paramTy, argTy syntax.Type, paramSet map[string]bool, subst map[string]syntax.Type) {
	if paramTy == nil || argTy == nil {
		return
	}
	if pt, ok := paramTy.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil &&
		len(pt.Path.Segments) == 1 && paramSet[pt.Path.Segments[0].Name] {
		name := pt.Path.Segments[0].Name
		if _, exists := subst[name]; !exists {
			subst[name] = argTy
		}
		return
	}
	if pr, ok := paramTy.(*syntax.RefType); ok {
		if ar, ok := argTy.(*syntax.RefType); ok {
			// Handle `&X` where `X: &'static u32` -> `ar` is `&&'static u32`.
			// If `pr` is `&T` and `ar` is `&&'static u32`, deref coercion may
			// bind `T = u32` OR `T = &'static u32`; match `pr.Elem` to `ar.Elem`
			// directly (and if `ar.Elem` is itself `&'static u32` while `pr` is
			// `&T`, wait — `&X` where `X: &'static u32` passed to `fn foo<T>(x: &T)`
			// actually binds `T = &'static u32` UNLESS coerced to `&u32`!).
			matchParamAST(pr.Elem, ar.Elem, paramSet, subst)
		}
	}
}

func typeMentionsAnyParam(t syntax.Type, paramSet map[string]bool, subst map[string]syntax.Type) bool {
	if t == nil {
		return false
	}
	switch t := t.(type) {
	case *syntax.PathType:
		if t.Path != nil && t.Path.QSelf == nil && len(t.Path.Segments) == 1 {
			name := t.Path.Segments[0].Name
			if paramSet[name] {
				if _, bound := subst[name]; !bound {
					return true
				}
			}
		}
		if t.Path != nil {
			for _, seg := range t.Path.Segments {
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if typeMentionsAnyParam(a.Type, paramSet, subst) {
							return true
						}
					}
				}
			}
		}
	case *syntax.RefType:
		return typeMentionsAnyParam(t.Elem, paramSet, subst)
	case *syntax.PtrType:
		return typeMentionsAnyParam(t.Elem, paramSet, subst)
	case *syntax.SliceType:
		return typeMentionsAnyParam(t.Elem, paramSet, subst)
	case *syntax.ArrayType:
		return typeMentionsAnyParam(t.Elem, paramSet, subst)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			if typeMentionsAnyParam(e, paramSet, subst) {
				return true
			}
		}
	case *syntax.ParenType:
		return typeMentionsAnyParam(t.Elem, paramSet, subst)
	case *syntax.FnPtrType:
		for _, p := range t.Params {
			if typeMentionsAnyParam(p, paramSet, subst) {
				return true
			}
		}
		return typeMentionsAnyParam(t.Ret, paramSet, subst)
	}
	return false
}

// hrtbGoalRelevant reports whether a goal involves higher-ranked lifetimes,
// fn pointer types, or a trait with HRTB supertraits/blanket where-clauses.
func hrtbGoalRelevant(boundLts map[string]int, subj syntax.Type, tr *TraitDef, targs []syntax.GenericArg) bool {
	if len(boundLts) > 0 {
		return true
	}
	if typeHasFnPtr(subj) {
		return true
	}
	for _, a := range targs {
		if typeHasFnPtr(a.Type) {
			return true
		}
	}
	if tr.Item != nil {
		for _, sup := range tr.Item.Supertraits {
			if len(sup.ForLifetimes) > 0 {
				return true
			}
		}
	}
	for _, im := range tr.Impls {
		for _, w := range im.Item.Generics.Where {
			if len(w.ForLifetimes) > 0 {
				return true
			}
			for _, b := range w.Bounds {
				if len(b.ForLifetimes) > 0 {
					return true
				}
			}
		}
		if typeHasFnPtr(im.SelfAST) {
			return true
		}
	}
	return false
}

func typeHasFnPtr(t syntax.Type) bool {
	if t == nil {
		return false
	}
	switch t := t.(type) {
	case *syntax.FnPtrType:
		return true
	case *syntax.RefType:
		return typeHasFnPtr(t.Elem)
	case *syntax.PtrType:
		return typeHasFnPtr(t.Elem)
	case *syntax.SliceType:
		return typeHasFnPtr(t.Elem)
	case *syntax.ArrayType:
		return typeHasFnPtr(t.Elem)
	case *syntax.ParenType:
		return typeHasFnPtr(t.Elem)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			if typeHasFnPtr(e) {
				return true
			}
		}
	case *syntax.PathType:
		if t.Path == nil {
			return false
		}
		for _, seg := range t.Path.Segments {
			if seg.Args != nil {
				for _, a := range seg.Args.Args {
					if typeHasFnPtr(a.Type) {
						return true
					}
				}
			}
		}
	}
	return false
}

// checkHRTBGoal tests whether `for<boundLts> subj: tr<traitArgs>` is satisfied
// by either an assumption in envPreds or an impl in tr.Impls.
func (ck *checker) checkHRTBGoal(boundLts map[string]int, subj syntax.Type, tr *TraitDef, traitArgs []syntax.GenericArg, goalMod *Module, envPreds []syntax.WherePredicate, depth int) hrtbResult {
	if depth > 4 || subj == nil || tr == nil {
		return hrtbResult{status: hrtbOK}
	}
	if _, infer := subj.(*syntax.InferType); infer {
		return hrtbResult{status: hrtbOK}
	}

	// 1. Check local where-clause assumptions in envPreds.
	envTooSpecific := false
	for _, ep := range envPreds {
		if ep.Type == nil {
			continue
		}
		for _, b := range ep.Bounds {
			if b.Maybe || b.Trait == nil {
				continue
			}
			var etr *TraitDef
			ck.quiet(func() { etr, _ = ck.in.resolvePathIn(b.Trait, nsType, goalMod, nil).(*TraitDef) })
			if etr != tr {
				continue
			}
			var eargs []syntax.GenericArg
			if len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Args != nil {
				eargs = b.Trait.Segments[len(b.Trait.Segments)-1].Args.Args
			}
			epBound := map[string]bool{}
			for _, fl := range ep.ForLifetimes {
				epBound[fl] = true
			}
			for _, fl := range b.ForLifetimes {
				epBound[fl] = true
			}
			st := ck.matchAssumption(boundLts, subj, traitArgs, epBound, ep.Type, eargs, goalMod)
			if st == hrtbOK {
				return hrtbResult{status: hrtbOK}
			}
			if st == hrtbNotGeneral {
				envTooSpecific = true
			}
		}
	}

	// 2. Try every impl of tr.
	var firstNotGen hrtbResult
	for _, im := range tr.Impls {
		if im.Item == nil || im.Item.Negative {
			continue
		}
		res := ck.matchImplHR(im, boundLts, subj, traitArgs, goalMod, envPreds, depth)
		if res.status == hrtbOK {
			return hrtbResult{status: hrtbOK}
		}
		if res.status == hrtbNotGeneral && firstNotGen.status == 0 {
			firstNotGen = res
		}
	}

	if firstNotGen.status == hrtbNotGeneral {
		return firstNotGen
	}
	if envTooSpecific {
		return hrtbResult{status: hrtbNotGeneral, trait: tr.Name}
	}
	// No impl matched structurally at all: leave to E0277 checker.
	return hrtbResult{status: hrtbOK}
}

// matchAssumption checks whether an in-scope where assumption `for<epBound> epSubj: Tr<epArgs>`
// satisfies `for<boundLts> subj: Tr<traitArgs>`.
func (ck *checker) matchAssumption(boundLts map[string]int, subj syntax.Type, traitArgs []syntax.GenericArg, epBound map[string]bool, epSubj syntax.Type, epArgs []syntax.GenericArg, mod *Module) hrtbStatus {
	u := &hrUnifier{
		ck:          ck,
		goalBound:   boundLts,
		goalMod:     mod,
		implMod:     mod,
		implTyParam: map[string]bool{},
		implLtParam: epBound,
		tyBind:      map[string]syntax.Type{},
		ltBind:      map[string][]hrLt{},
	}
	st := u.unifyType(epSubj, subj, nil)
	if st == hrtbNoMatch {
		return hrtbNoMatch
	}
	if len(epArgs) != len(traitArgs) {
		return hrtbNoMatch
	}
	bad := st == hrtbNotGeneral
	for i := range epArgs {
		s := u.unifyGenericArg(epArgs[i], traitArgs[i])
		if s == hrtbNoMatch {
			return hrtbNoMatch
		}
		if s == hrtbNotGeneral {
			bad = true
		}
	}
	if bad || u.hasConflation() {
		return hrtbNotGeneral
	}
	return hrtbOK
}

// matchImplHR tests a single impl against `for<boundLts> subj: tr<traitArgs>`.
func (ck *checker) matchImplHR(im *Impl, boundLts map[string]int, subj syntax.Type, traitArgs []syntax.GenericArg, goalMod *Module, envPreds []syntax.WherePredicate, depth int) hrtbResult {
	implTyParams := map[string]bool{}
	implLtParams := map[string]bool{}
	for _, p := range im.Item.Generics.Params {
		switch p.Kind {
		case syntax.TypeParam:
			implTyParams[p.Name] = true
		case syntax.LifetimeParam:
			implLtParams[p.Name] = true
		}
	}
	u := &hrUnifier{
		ck:          ck,
		goalBound:   boundLts,
		goalMod:     goalMod,
		implMod:     im.Mod,
		implTyParam: implTyParams,
		implLtParam: implLtParams,
		tyBind:      map[string]syntax.Type{},
		ltBind:      map[string][]hrLt{},
	}
	st := u.unifyType(im.SelfAST, subj, nil)
	if st == hrtbNoMatch {
		// Also handle deref coercion `&X` where `X: &'static u32` -> `subj` is
		// `&'a &'static u32` vs impl for `&'static u32`? No, check `subj` as-is;
		// for `foo(&X)` where `for<'a> &'a T: Bar` and `T = &'static u32` or `u32`,
		// wait: if `im.SelfAST` is `&'static u32` and `subj` is `&'a &'static u32`,
		// handle single deref when `subj` is `&'a &'static T`? No: in Rust
		// `foo(&X)` has `T = u32` via deref coercion `&(&'static u32) -> &u32`!
		// So check if `subj` is `&'a &'static T` and `im.SelfAST` is `&'static T`!
		if r1, ok := subj.(*syntax.RefType); ok {
			if r2, ok := r1.Elem.(*syntax.RefType); ok {
				if _, isBound := boundLts[r1.Lifetime]; isBound {
					derefed := &syntax.RefType{Lifetime: r1.Lifetime, Mut: r1.Mut, Elem: r2.Elem}
					u2 := &hrUnifier{
						ck:          ck,
						goalBound:   boundLts,
						goalMod:     goalMod,
						implMod:     im.Mod,
						implTyParam: implTyParams,
						implLtParam: implLtParams,
						tyBind:      map[string]syntax.Type{},
						ltBind:      map[string][]hrLt{},
					}
					st = u2.unifyType(im.SelfAST, derefed, nil)
					if st == hrtbNoMatch {
						return hrtbResult{status: hrtbNoMatch}
					}
					u = u2
				} else {
					return hrtbResult{status: hrtbNoMatch}
				}
			} else {
				return hrtbResult{status: hrtbNoMatch}
			}
		} else {
			return hrtbResult{status: hrtbNoMatch}
		}
	}

	// Unify trait generic arguments.
	var imArgs []syntax.GenericArg
	if im.TraitPath != nil && len(im.TraitPath.Segments) > 0 && im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args != nil {
		imArgs = im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args.Args
	}
	bad := st == hrtbNotGeneral
	if len(imArgs) > 0 || len(traitArgs) > 0 {
		// Compare type/lifetime args (ignoring assoc bindings).
		ia := filterNonAssoc(imArgs)
		ga := filterNonAssoc(traitArgs)
		if len(ia) != len(ga) {
			return hrtbResult{status: hrtbNoMatch}
		}
		for i := range ia {
			s := u.unifyGenericArg(ia[i], ga[i])
			if s == hrtbNoMatch {
				return hrtbResult{status: hrtbNoMatch}
			}
			if s == hrtbNotGeneral {
				bad = true
			}
		}
	}
	if bad || u.hasConflation() {
		return hrtbResult{status: hrtbNotGeneral, trait: im.Trait.Name}
	}

	// Handle simple identity associated-type equality where-clauses like
	// `where T: Mirror<Image = &'x u64>` where `Mirror` has `impl<U> Mirror for U { type Image = U; }`:
	// this constrains `T == &'x u64`, feeding lifetimes into u.ltBind.
	for _, w := range im.Item.Generics.Where {
		for _, b := range w.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
			if ga == nil {
				continue
			}
			var btr *TraitDef
			ck.quiet(func() { btr, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) })
			if btr == nil || !isIdentityAssocTrait(btr) {
				continue
			}
			wSubj := substTypeAST(w.Type, u.tyBind, nil)
			for _, a := range ga.Args {
				if a.AssocName != "" && a.Type != nil {
					if u.unifyType(a.Type, wSubj, nil) == hrtbNotGeneral || u.hasConflation() {
						return hrtbResult{status: hrtbNotGeneral, trait: im.Trait.Name}
					}
				}
			}
		}
	}

	// Check impl lifetime outlives bounds: `'p: 'q` where `'p` is matched to a
	// bound lifetime `for<'a>` and `'q` is `'static`, free, or a different bound lifetime.
	if u.violatesImplOutlives(&im.Item.Generics) {
		return hrtbResult{status: hrtbNotGeneral, trait: im.Trait.Name}
	}

	// Recursively check impl where-clauses (and inline param bounds).
	if depth < 4 {
		ltSubst := u.ltNameSubst()
		imPreds := collectEnvPreds(&im.Item.Generics, nil)
		for _, w := range imPreds {
			if w.Type == nil {
				continue
			}
			wSubj := substTypeAST(w.Type, u.tyBind, ltSubst)
			// Build bound lifetimes for this subgoal: inherit goal's boundLts
			// (for any boundLts that flowed into wSubj/wArgs) plus w.ForLifetimes.
			subBound := copyIntMap(boundLts)
			nextID := maxIntVal(subBound) + 1
			for _, fl := range w.ForLifetimes {
				subBound[fl] = nextID
				nextID++
			}
			for _, b := range w.Bounds {
				if b.Maybe || b.Trait == nil {
					continue
				}
				var wtr *TraitDef
				ck.quiet(func() { wtr, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) })
				if wtr == nil || wtr.Mod == nil || wtr.Mod.Crate != ck.in.g.main {
					continue
				}
				bBound := copyIntMap(subBound)
				bNext := maxIntVal(bBound) + 1
				for _, fl := range b.ForLifetimes {
					bBound[fl] = bNext
					bNext++
				}
				var wargs []syntax.GenericArg
				if len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Args != nil {
					for _, a := range b.Trait.Segments[len(b.Trait.Segments)-1].Args.Args {
						na := a
						if a.Type != nil {
							na.Type = substTypeAST(a.Type, u.tyBind, ltSubst)
						}
						if a.Lifetime != "" {
							if rep, ok := ltSubst[a.Lifetime]; ok {
								na.Lifetime = rep
							}
						}
						wargs = append(wargs, na)
					}
				}
				if !hrtbGoalRelevant(bBound, wSubj, wtr, wargs) {
					continue
				}
				res := ck.checkHRTBGoal(bBound, wSubj, wtr, wargs, goalMod, envPreds, depth+1)
				if res.status == hrtbNotGeneral {
					return res
				}
			}
		}
	}

	return hrtbResult{status: hrtbOK}
}

// isIdentityAssocTrait reports whether tr has a single blanket impl
// `impl<T> Tr for T { type Assoc = T; }`.
func isIdentityAssocTrait(tr *TraitDef) bool {
	if tr.Mod == nil || tr.Mod.Crate != tr.Mod.Crate || len(tr.Impls) != 1 {
		return false
	}
	im := tr.Impls[0]
	if im.SelfDef != nil || len(im.Types) != 1 {
		return false
	}
	pt, ok := im.SelfAST.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 {
		return false
	}
	selfParam := pt.Path.Segments[0].Name
	for _, ty := range im.Types {
		if tpt, ok := ty.(*syntax.PathType); ok && tpt.Path != nil && len(tpt.Path.Segments) == 1 && tpt.Path.Segments[0].Name == selfParam {
			return true
		}
	}
	return false
}

func filterNonAssoc(args []syntax.GenericArg) []syntax.GenericArg {
	var out []syntax.GenericArg
	for _, a := range args {
		if a.AssocName == "" {
			out = append(out, a)
		}
	}
	return out
}

// hrUnifier structurally unifies an impl's pattern type against a goal's type
// while tracking higher-ranked bound lifetimes and fn-pointer binders.
type hrUnifier struct {
	ck          *checker
	goalBound   map[string]int
	goalMod     *Module
	implMod     *Module
	implTyParam map[string]bool
	implLtParam map[string]bool
	tyBind      map[string]syntax.Type
	ltBind      map[string][]hrLt
}

func (u *hrUnifier) classifyGoalLt(lt string, fnBound map[string]bool) hrLt {
	if fnBound[lt] {
		return hrLt{kind: hrLtBound, id: -1, name: lt}
	}
	if lt == "'static" {
		return hrLt{kind: hrLtStatic, name: lt}
	}
	if id, ok := u.goalBound[lt]; ok {
		return hrLt{kind: hrLtBound, id: id, name: lt}
	}
	return hrLt{kind: hrLtFree, name: lt}
}

func (u *hrUnifier) unifyLifetime(patLt, goalLt string, fnBound map[string]bool) hrtbStatus {
	gl := u.classifyGoalLt(goalLt, fnBound)
	if patLt == "'static" {
		if gl.kind == hrLtBound {
			return hrtbNotGeneral
		}
		return hrtbOK
	}
	if u.implLtParam[patLt] {
		u.ltBind[patLt] = append(u.ltBind[patLt], gl)
		return hrtbOK
	}
	// Pattern has an elided/anonymous lifetime (`""` or `"'_"`): in impl
	// headers, each `'_` introduces a fresh unconstrained lifetime parameter.
	if patLt == "" || patLt == "'_" {
		return hrtbOK
	}
	// Pattern has a free lifetime (e.g. from a non-HRTB assumption `T: Bar<&'b isize>`):
	// cannot satisfy a bound `for<'a>` lifetime!
	if gl.kind == hrLtBound {
		return hrtbNotGeneral
	}
	return hrtbOK
}

func (u *hrUnifier) unifyGenericArg(pat, goal syntax.GenericArg) hrtbStatus {
	if pat.Lifetime != "" || goal.Lifetime != "" {
		if pat.Lifetime == "" || goal.Lifetime == "" {
			return hrtbNoMatch
		}
		return u.unifyLifetime(pat.Lifetime, goal.Lifetime, nil)
	}
	if pat.Type != nil && goal.Type != nil {
		return u.unifyType(pat.Type, goal.Type, nil)
	}
	return hrtbOK
}

// unifyType matches pat (from impl/assumption) against goal. fnBound holds
// lifetimes bound by an enclosing `FnPtrType` in goal: an impl type parameter
// cannot bind to a type containing any fnBound lifetime or elided ref lifetime
// from a higher-ranked `fn` pointer.
func (u *hrUnifier) unifyType(pat, goal syntax.Type, fnBound map[string]bool) hrtbStatus {
	if pat == nil || goal == nil {
		return hrtbOK
	}
	if p, ok := pat.(*syntax.ParenType); ok {
		return u.unifyType(p.Elem, goal, fnBound)
	}
	if g, ok := goal.(*syntax.ParenType); ok {
		return u.unifyType(pat, g.Elem, fnBound)
	}
	if _, ok := goal.(*syntax.InferType); ok {
		return hrtbOK
	}

	// Impl type parameter: `impl<A> ...`
	if pt, ok := pat.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil &&
		len(pt.Path.Segments) == 1 && u.implTyParam[pt.Path.Segments[0].Name] {
		name := pt.Path.Segments[0].Name
		// If we are inside a higher-ranked fn pointer's parameter/return list
		// (fnBound != nil), A cannot bind to a type mentioning an escaping
		// fn-bound lifetime or elided ref!
		if fnBound != nil && (typeMentionsAnyLifetime(goal, fnBound) || hasElidedLifetime(goal)) {
			return hrtbNotGeneral
		}
		if prev, exists := u.tyBind[name]; exists {
			return u.sameGoalType(prev, goal)
		}
		u.tyBind[name] = goal
		return hrtbOK
	}

	switch pat := pat.(type) {
	case *syntax.RefType:
		g, ok := goal.(*syntax.RefType)
		if !ok || pat.Mut != g.Mut {
			return hrtbNoMatch
		}
		s1 := u.unifyLifetime(pat.Lifetime, g.Lifetime, fnBound)
		s2 := u.unifyType(pat.Elem, g.Elem, fnBound)
		if s2 == hrtbNoMatch {
			return hrtbNoMatch
		}
		if s1 == hrtbNotGeneral || s2 == hrtbNotGeneral {
			return hrtbNotGeneral
		}
		return hrtbOK

	case *syntax.PtrType:
		g, ok := goal.(*syntax.PtrType)
		if !ok || pat.Mut != g.Mut {
			return hrtbNoMatch
		}
		return u.unifyType(pat.Elem, g.Elem, fnBound)

	case *syntax.SliceType:
		g, ok := goal.(*syntax.SliceType)
		if !ok {
			return hrtbNoMatch
		}
		return u.unifyType(pat.Elem, g.Elem, fnBound)

	case *syntax.ArrayType:
		g, ok := goal.(*syntax.ArrayType)
		if !ok {
			return hrtbNoMatch
		}
		return u.unifyType(pat.Elem, g.Elem, fnBound)

	case *syntax.TupleType:
		g, ok := goal.(*syntax.TupleType)
		if !ok || len(pat.Elems) != len(g.Elems) {
			return hrtbNoMatch
		}
		bad := false
		for i := range pat.Elems {
			s := u.unifyType(pat.Elems[i], g.Elems[i], fnBound)
			if s == hrtbNoMatch {
				return hrtbNoMatch
			}
			if s == hrtbNotGeneral {
				bad = true
			}
		}
		if bad {
			return hrtbNotGeneral
		}
		return hrtbOK

	case *syntax.FnPtrType:
		g, ok := goal.(*syntax.FnPtrType)
		if !ok || len(pat.Params) != len(g.Params) || pat.Unsafe != g.Unsafe || pat.ABI != g.ABI {
			return hrtbNoMatch
		}
		patHR := isHRFnPtr(pat)
		goalHR := isHRFnPtr(g)
		if patHR != goalHR {
			// Check whether the remaining structure (param/ret shapes) matches
			// ignoring lifetimes, so we only report "not general enough" when
			// this impl actually matches the fn pointer shape.
			if u.fnShapeMatches(pat, g) {
				return hrtbNotGeneral
			}
			return hrtbNoMatch
		}
		var innerFnBound map[string]bool
		if goalHR {
			innerFnBound = copyBoolMap(fnBound)
			for _, fl := range g.ForLifetimes {
				innerFnBound[fl] = true
			}
		} else {
			innerFnBound = fnBound
		}
		bad := false
		for i := range pat.Params {
			s := u.unifyType(pat.Params[i], g.Params[i], innerFnBound)
			if s == hrtbNoMatch {
				return hrtbNoMatch
			}
			if s == hrtbNotGeneral {
				bad = true
			}
		}
		if pat.Ret != nil || g.Ret != nil {
			pr, gr := pat.Ret, g.Ret
			if pr == nil {
				pr = &syntax.TupleType{}
			}
			if gr == nil {
				gr = &syntax.TupleType{}
			}
			s := u.unifyType(pr, gr, innerFnBound)
			if s == hrtbNoMatch {
				return hrtbNoMatch
			}
			if s == hrtbNotGeneral {
				bad = true
			}
		}
		if bad {
			return hrtbNotGeneral
		}
		return hrtbOK

	case *syntax.PathType:
		g, ok := goal.(*syntax.PathType)
		if !ok || pat.Path == nil || g.Path == nil {
			return hrtbNoMatch
		}
		pDef := u.ck.resolveNominalAST(pat, u.implMod)
		gDef := u.ck.resolveNominalAST(g, u.goalMod)
		if pDef != nil || gDef != nil {
			if pDef != gDef {
				return hrtbNoMatch
			}
		} else {
			// Compare last segment names (e.g. type parameter `T` in assumption).
			if pat.Path.Segments[len(pat.Path.Segments)-1].Name != g.Path.Segments[len(g.Path.Segments)-1].Name {
				return hrtbNoMatch
			}
		}
		var pa, ga []syntax.GenericArg
		if len(pat.Path.Segments) > 0 && pat.Path.Segments[len(pat.Path.Segments)-1].Args != nil {
			pa = filterNonAssoc(pat.Path.Segments[len(pat.Path.Segments)-1].Args.Args)
		}
		if len(g.Path.Segments) > 0 && g.Path.Segments[len(g.Path.Segments)-1].Args != nil {
			ga = filterNonAssoc(g.Path.Segments[len(g.Path.Segments)-1].Args.Args)
		}
		// Goal may elide lifetime args (`FooS` instead of `FooS<'_>`).
		if len(pa) != len(ga) {
			// Match only type args if lifetimes were elided on goal.
			var pTypes, gTypes []syntax.Type
			for _, a := range pa {
				if a.Type != nil {
					pTypes = append(pTypes, a.Type)
				}
			}
			for _, a := range ga {
				if a.Type != nil {
					gTypes = append(gTypes, a.Type)
				}
			}
			if len(pTypes) != len(gTypes) {
				return hrtbNoMatch
			}
			// Elided lifetime params in goal correspond to free lifetimes.
			for _, a := range pa {
				if a.Lifetime != "" && u.implLtParam[a.Lifetime] {
					u.ltBind[a.Lifetime] = append(u.ltBind[a.Lifetime], hrLt{kind: hrLtFree, name: "'_elided"})
				}
			}
			bad := false
			for i := range pTypes {
				s := u.unifyType(pTypes[i], gTypes[i], fnBound)
				if s == hrtbNoMatch {
					return hrtbNoMatch
				}
				if s == hrtbNotGeneral {
					bad = true
				}
			}
			if bad {
				return hrtbNotGeneral
			}
			return hrtbOK
		}
		bad := false
		for i := range pa {
			s := u.unifyGenericArg(pa[i], ga[i])
			if s == hrtbNoMatch {
				return hrtbNoMatch
			}
			if s == hrtbNotGeneral {
				bad = true
			}
		}
		if bad {
			return hrtbNotGeneral
		}
		return hrtbOK
	}
	return hrtbNoMatch
}

// fnShapeMatches reports whether pat and g have compatible parameter/return
// structure ignoring lifetimes (allowing impl type parameters in pat to match
// any type).
func (u *hrUnifier) fnShapeMatches(pat, g *syntax.FnPtrType) bool {
	if len(pat.Params) != len(g.Params) {
		return false
	}
	for i := range pat.Params {
		if !u.shapeMatches(pat.Params[i], g.Params[i]) {
			return false
		}
	}
	if pat.Ret != nil || g.Ret != nil {
		pr, gr := pat.Ret, g.Ret
		if pr == nil {
			pr = &syntax.TupleType{}
		}
		if gr == nil {
			gr = &syntax.TupleType{}
		}
		if !u.shapeMatches(pr, gr) {
			return false
		}
	}
	return true
}

func (u *hrUnifier) shapeMatches(pat, g syntax.Type) bool {
	if pat == nil || g == nil {
		return true
	}
	if pt, ok := pat.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil &&
		len(pt.Path.Segments) == 1 && u.implTyParam[pt.Path.Segments[0].Name] {
		return true
	}
	switch pat := pat.(type) {
	case *syntax.RefType:
		gr, ok := g.(*syntax.RefType)
		return ok && pat.Mut == gr.Mut && u.shapeMatches(pat.Elem, gr.Elem)
	case *syntax.TupleType:
		gt, ok := g.(*syntax.TupleType)
		if !ok || len(pat.Elems) != len(gt.Elems) {
			return false
		}
		for i := range pat.Elems {
			if !u.shapeMatches(pat.Elems[i], gt.Elems[i]) {
				return false
			}
		}
		return true
	case *syntax.FnPtrType:
		gf, ok := g.(*syntax.FnPtrType)
		return ok && u.fnShapeMatches(pat, gf)
	case *syntax.PathType:
		gp, ok := g.(*syntax.PathType)
		if !ok || pat.Path == nil || gp.Path == nil {
			return false
		}
		pDef := u.ck.resolveNominalAST(pat, u.implMod)
		gDef := u.ck.resolveNominalAST(gp, u.goalMod)
		if pDef != nil || gDef != nil {
			return pDef == gDef
		}
		return pat.Path.Segments[len(pat.Path.Segments)-1].Name == gp.Path.Segments[len(gp.Path.Segments)-1].Name
	}
	return true
}

func (u *hrUnifier) sameGoalType(a, b syntax.Type) hrtbStatus {
	// If the same impl type param binds twice, ensure they don't conflate
	// distinct bound lifetimes or mismatch structurally.
	switch a := a.(type) {
	case *syntax.RefType:
		b, ok := b.(*syntax.RefType)
		if !ok || a.Mut != b.Mut {
			return hrtbNoMatch
		}
		la := u.classifyGoalLt(a.Lifetime, nil)
		lb := u.classifyGoalLt(b.Lifetime, nil)
		if (la.kind == hrLtBound || lb.kind == hrLtBound) && !la.equal(lb) {
			return hrtbNotGeneral
		}
		return u.sameGoalType(a.Elem, b.Elem)
	case *syntax.PathType:
		b, ok := b.(*syntax.PathType)
		if !ok {
			return hrtbNoMatch
		}
		if u.ck.resolveNominalAST(a, u.goalMod) != u.ck.resolveNominalAST(b, u.goalMod) {
			return hrtbNoMatch
		}
		return hrtbOK
	}
	return hrtbOK
}

// hasConflation reports whether any impl lifetime parameter was bound to a
// `for<'a>` bound lifetime AND ALSO to a different bound lifetime or a
// non-bound (`'static` / free) lifetime.
func (u *hrUnifier) hasConflation() bool {
	for _, list := range u.ltBind {
		hasBound := false
		boundID := 0
		for _, lt := range list {
			if lt.kind == hrLtBound {
				if hasBound && lt.id != boundID {
					return true
				}
				hasBound = true
				boundID = lt.id
			}
		}
		if hasBound {
			for _, lt := range list {
				if lt.kind != hrLtBound {
					return true
				}
			}
		}
	}
	return false
}

// violatesImplOutlives reports whether any impl lifetime outlives bound
// `'p: 'q` constrains a bound `for<'a>` lifetime `'p` to outlive `'static`, a
// free lifetime, or a different bound lifetime.
func (u *hrUnifier) violatesImplOutlives(g *syntax.Generics) bool {
	checkPair := func(lhs, rhs string) bool {
		if lhs == rhs {
			return false
		}
		lhsList := u.ltBind[lhs]
		lhsBoundID := 0
		for _, lt := range lhsList {
			if lt.kind == hrLtBound {
				lhsBoundID = lt.id
				break
			}
		}
		if lhsBoundID == 0 {
			return false
		}
		if rhs == "'static" {
			return true
		}
		rhsList := u.ltBind[rhs]
		if len(rhsList) == 0 {
			// rhs is an unconstrained/free lifetime parameter of the impl.
			return true
		}
		for _, rlt := range rhsList {
			if rlt.kind != hrLtBound || rlt.id != lhsBoundID {
				return true
			}
		}
		return false
	}
	for _, p := range g.Params {
		if p.Kind != syntax.LifetimeParam {
			continue
		}
		for _, b := range p.Bounds {
			if b.Lifetime != "" && checkPair(p.Name, b.Lifetime) {
				return true
			}
		}
	}
	for _, w := range g.Where {
		if w.Lifetime == "" {
			continue
		}
		for _, b := range w.Bounds {
			if b.Lifetime != "" && checkPair(w.Lifetime, b.Lifetime) {
				return true
			}
		}
	}
	return false
}

// ltNameSubst returns a lifetime-name substitution mapping impl lifetime params
// to the goal lifetime name they matched (preserving bound lifetime names).
func (u *hrUnifier) ltNameSubst() map[string]string {
	out := map[string]string{}
	for p, list := range u.ltBind {
		for _, lt := range list {
			if lt.name != "" {
				out[p] = lt.name
				break
			}
		}
	}
	return out
}

func (ck *checker) resolveNominalAST(t syntax.Type, mod *Module) *TypeDef {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil {
		return nil
	}
	if len(pt.Path.Segments) == 1 {
		if d := primDef(pt.Path.Segments[0].Name); d != nil {
			return d
		}
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, mod, nil) })
	if td, ok := ent.(*TypeDef); ok {
		return td
	}
	return nil
}

func primDef(name string) *TypeDef {
	switch name {
	case "bool":
		return boolDef
	case "char":
		return charDef
	case "str":
		return strDef
	case "f32":
		return f32Def
	case "f64":
		return f64Def
	}
	for _, d := range intDefs {
		if d != nil && d.Name == name {
			return d
		}
	}
	return nil
}

// substTypeAST substitutes type parameters (tySubst) and lifetime names
// (ltSubst) into a syntactic Type, returning a fresh AST node where needed.
func substTypeAST(t syntax.Type, tySubst map[string]syntax.Type, ltSubst map[string]string) syntax.Type {
	if t == nil {
		return nil
	}
	switch t := t.(type) {
	case *syntax.PathType:
		if t.Path == nil {
			return t
		}
		if t.Path.QSelf == nil && !t.Path.Global && len(t.Path.Segments) == 1 && t.Path.Segments[0].Args == nil {
			if rep, ok := tySubst[t.Path.Segments[0].Name]; ok {
				return rep
			}
		}
		segs := make([]syntax.PathSegment, len(t.Path.Segments))
		changed := false
		for i, seg := range t.Path.Segments {
			segs[i] = seg
			if seg.Args != nil {
				nga := *seg.Args
				if len(seg.Args.Args) > 0 {
					nga.Args = make([]syntax.GenericArg, len(seg.Args.Args))
					for j, a := range seg.Args.Args {
						na := a
						if a.Type != nil {
							nt := substTypeAST(a.Type, tySubst, ltSubst)
							if nt != a.Type {
								na.Type = nt
								changed = true
							}
						}
						if a.Lifetime != "" {
							if rep, ok := ltSubst[a.Lifetime]; ok && rep != a.Lifetime {
								na.Lifetime = rep
								changed = true
							}
						}
						nga.Args[j] = na
					}
				}
				segs[i].Args = &nga
			}
		}
		if !changed {
			return t
		}
		np := *t.Path
		np.Segments = segs
		return &syntax.PathType{Path: &np}
	case *syntax.RefType:
		lt := t.Lifetime
		if rep, ok := ltSubst[lt]; ok {
			lt = rep
		}
		el := substTypeAST(t.Elem, tySubst, ltSubst)
		if lt == t.Lifetime && el == t.Elem {
			return t
		}
		return &syntax.RefType{Pos: t.Pos, Lifetime: lt, LtPos: t.LtPos, Mut: t.Mut, Elem: el}
	case *syntax.PtrType:
		el := substTypeAST(t.Elem, tySubst, ltSubst)
		if el == t.Elem {
			return t
		}
		return &syntax.PtrType{Pos: t.Pos, Mut: t.Mut, Elem: el}
	case *syntax.SliceType:
		el := substTypeAST(t.Elem, tySubst, ltSubst)
		if el == t.Elem {
			return t
		}
		return &syntax.SliceType{Pos: t.Pos, Elem: el}
	case *syntax.ArrayType:
		el := substTypeAST(t.Elem, tySubst, ltSubst)
		if el == t.Elem {
			return t
		}
		return &syntax.ArrayType{Pos: t.Pos, Elem: el, Len: t.Len}
	case *syntax.ParenType:
		el := substTypeAST(t.Elem, tySubst, ltSubst)
		if el == t.Elem {
			return t
		}
		return &syntax.ParenType{Pos: t.Pos, Elem: el}
	case *syntax.TupleType:
		elems := make([]syntax.Type, len(t.Elems))
		changed := false
		for i, e := range t.Elems {
			ne := substTypeAST(e, tySubst, ltSubst)
			elems[i] = ne
			if ne != e {
				changed = true
			}
		}
		if !changed {
			return t
		}
		return &syntax.TupleType{Pos: t.Pos, Elems: elems}
	case *syntax.FnPtrType:
		innerLt := ltSubst
		if len(t.ForLifetimes) > 0 && len(ltSubst) > 0 {
			innerLt = make(map[string]string, len(ltSubst))
			for k, v := range ltSubst {
				innerLt[k] = v
			}
			for _, fl := range t.ForLifetimes {
				delete(innerLt, fl)
			}
		}
		params := make([]syntax.Type, len(t.Params))
		changed := false
		for i, p := range t.Params {
			np := substTypeAST(p, tySubst, innerLt)
			params[i] = np
			if np != p {
				changed = true
			}
		}
		ret := substTypeAST(t.Ret, tySubst, innerLt)
		if ret != t.Ret {
			changed = true
		}
		if !changed {
			return t
		}
		nf := *t
		nf.Params = params
		nf.Ret = ret
		return &nf
	}
	return t
}
