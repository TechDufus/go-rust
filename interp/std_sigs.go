package interp

import (
	_ "embed"
	"sync"

	"github.com/TechDufus/go-rust/syntax"
)

// Std method signatures for type inference. gorust's std is written to run
// (natives and prelude.rs), not to match std's signatures, so the inferer
// types calls of std methods from std_sigs.rs instead: inherent methods of
// Vec, slices, String, str, Option, Result, Box/Rc/Arc and the collections.

//go:embed std_sigs.rs
var stdSigSrc string

type stdSig struct {
	impl *syntax.ImplItem
	fn   *syntax.FnItem
}

// stdSigs maps "Type::method" (Type is "[]" for slices) to the impls that
// declare it.
var stdSigs = sync.OnceValue(func() map[string][]stdSig {
	f, err := syntax.ParseFile("std_sigs.rs", stdSigSrc, syntax.Edition2021)
	if err != nil {
		panic(err)
	}
	out := map[string][]stdSig{}
	for _, it := range f.Items {
		im, ok := it.(*syntax.ImplItem)
		if !ok {
			continue
		}
		head := ""
		switch t := im.SelfTy.(type) {
		case *syntax.SliceType:
			head = "[]"
		case *syntax.PathType:
			head = t.Path.Segments[len(t.Path.Segments)-1].Name
		}
		for _, sub := range im.Items {
			if fn, ok := sub.(*syntax.FnItem); ok {
				k := head + "::" + fn.Name
				out[k] = append(out[k], stdSig{im, fn})
			}
		}
	}
	return out
})

// stdKey names the std type t for stdSigs, or "" when t is not one.
func stdKey(t *term) string {
	switch t.k {
	case tSlice:
		return "[]"
	case tCon:
		switch t.def {
		case iterDef:
			return "Iter"
		case strDef:
			return "str"
		case optionDef:
			return "Option"
		case resultDef:
			return "Result"
		}
		if isIntDef(t.def) && t.def != litIntDef {
			return "Int"
		}
		if isFloatDef(t.def) && t.def != litFloatDef {
			return "Float"
		}
		if t.def.Kind == TDNative && nativeDefs[t.def.Name] == t.def {
			return t.def.Name
		}
	}
	return ""
}

// sigTerm converts a type written in std_sigs.rs under sub.
func (in *inferer) sigTerm(t syntax.Type, sub map[string]*term) *term {
	switch t := t.(type) {
	case nil:
		return unitT
	case *syntax.RefType:
		return refT(in.sigTerm(t.Elem, sub), t.Mut)
	case *syntax.SliceType:
		return &term{k: tSlice, args: []*term{in.sigTerm(t.Elem, sub)}}
	case *syntax.PtrType:
		return &term{k: tPtr, args: []*term{in.sigTerm(t.Elem, sub)}, mut: t.Mut}
	case *syntax.TupleType:
		if len(t.Elems) == 0 {
			return unitT
		}
		args := make([]*term, len(t.Elems))
		for i, e := range t.Elems {
			args[i] = in.sigTerm(e, sub)
		}
		return &term{k: tTuple, args: args}
	case *syntax.PathType:
		seg := t.Path.Segments[len(t.Path.Segments)-1]
		if v, ok := sub[seg.Name]; ok && seg.Args == nil {
			return v
		}
		var d *TypeDef
		switch seg.Name {
		case "Option":
			d = optionDef
		case "Result":
			d = resultDef
		case "Ordering":
			d = orderingDef
		case "Iter":
			d = iterDef
		default:
			if f, ok := primNames[seg.Name]; ok {
				d = f()
			} else {
				d = nativeDefs[seg.Name]
			}
		}
		if d == nil {
			return errT
		}
		var args []*term
		if seg.Args != nil {
			for _, a := range seg.Args.Args {
				if a.Type != nil {
					args = append(args, in.sigTerm(a.Type, sub))
				}
			}
		}
		return con(d, args...)
	}
	return errT
}

// stdInstance instantiates s with fresh generic parameters: its self type,
// parameter types (without self) and return type. Parameters bounded by
// Fn(A) -> R take that fn type, so closures passed for them are typed.
func (in *inferer) stdInstance(s stdSig) (self *term, params []*term, ret *term) {
	var names []string
	for _, g := range []*syntax.Generics{&s.impl.Generics, &s.fn.Sig.Generics} {
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam {
				names = append(names, p.Name)
			}
		}
	}
	sub := fresh(names)
	for _, p := range s.fn.Sig.Generics.Params {
		for _, b := range p.Bounds {
			if b.Trait == nil {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args == nil || !last.Args.Paren {
				continue
			}
			args := make([]*term, 0, len(last.Args.Inputs)+1)
			for _, t := range last.Args.Inputs {
				args = append(args, in.sigTerm(t, sub))
			}
			in.try(sub[p.Name], &term{k: tFn, args: append(args, in.sigTerm(last.Args.Output, sub)), id: fnBoundTag{}})
		}
	}
	for _, p := range s.fn.Sig.Params {
		params = append(params, in.sigTerm(p.Type, sub))
	}
	return in.sigTerm(s.impl.SelfTy, sub), params, in.sigTerm(s.fn.Sig.Ret, sub)
}

// stdMethod types a call of a std inherent method on recv, following
// rustc's probe through references and the std Deref chain (Vec<T> to
// [T], String to str, smart pointers to their pointee; arrays unsize to
// slices). It returns nil when the method is not known: a method name the
// user crate defines anywhere may come from a user trait, so it is left
// alone.
func (in *inferer) stdMethod(e *syntax.MethodCallExpr, recv *term) *term {
	// An inherent method of some user type with the same name (`fn insert` on
	// a syn type) never applies to a std receiver; a user trait might. For
	// lowering (allCrates) only a user impl that could cover the receiver
	// counts: rayon's ParallelIterator::map leaves `(0..n).map(..)` std's.
	if e.Turbo != nil {
		return nil
	}
	if in.ck.allCrates {
		if in.userTraitMethodMayApply(e.Method, recv) {
			return nil
		}
	} else if in.ck.userTraitDefinesMethodR3(e.Method) {
		return nil
	}
	sigs := stdSigs()
	t := find(recv)
	for range 8 {
		for i := 0; t.k == tRef && i < 8; i++ {
			t = find(t.args[0])
		}
		if t.k == tArray {
			t = &term{k: tSlice, args: t.args[:1]}
		}
		if t.k == tCon && t.def != nil && t.def.Name == "IntoIter" && len(t.args) == 1 && (t.def.Mod == nil || t.def.Mod.Crate == in.ck.in.g.std) {
			t = con(iterDef, t.args[0])
		}
		key := stdKey(t)
		if key == "" {
			return nil
		}
		if cands := sigs[key+"::"+e.Method]; len(cands) > 0 {
			return in.stdCall(e.Args, t, cands, e.Pos)
		}
		switch {
		case key == "Vec" && len(t.args) == 1:
			t = &term{k: tSlice, args: t.args}
		case key == "String":
			t = con(strDef)
		case (key == "Box" || key == "Rc" || key == "Arc" || key == "MutexGuard") && len(t.args) == 1:
			t = find(t.args[0])
		default:
			return nil
		}
	}
	return nil
}

// stdRuleApplies reports whether std's method of this name is the one a call
// on recv reaches: no user trait declares it, or (for lowering, allCrates)
// none whose impls could cover recv.
func (in *inferer) stdRuleApplies(method string, recv *term) bool {
	if in.ck.allCrates {
		return !in.userTraitMethodMayApply(method, recv)
	}
	return !in.ck.in.g.userMethods[method]
}

// userTraitMethodMayApply reports whether a user trait impl declaring method
// could cover recv (or what it derefs to): a blanket impl, an impl whose self
// type is not a plain path, or one for recv's own type definition.
func (in *inferer) userTraitMethodMayApply(method string, recv *term) bool {
	if !in.ck.in.g.userMethods[method] {
		return false
	}
	t := find(recv)
	for i := 0; t.k == tRef && i < 8; i++ {
		t = find(t.args[0])
	}
	nonCallable := t.k == tCon || t.k == tTuple || t.k == tArray || t.k == tSlice
	for _, im := range in.ck.in.g.blanketImpls {
		if im.Trait == nil {
			continue
		}
		if _, ok := im.Trait.Fns[method]; ok {
			// `impl<F: Fn(&str) -> R> TypedValueParser for F` (clap) offers
			// `map` only to callables, not to an iterator.
			if nonCallable && blanketSelfFnBounded(im) {
				continue
			}
			return true
		}
	}
	for _, im := range in.ck.in.g.userImpls {
		if im.Trait == nil {
			continue
		}
		if _, ok := im.Trait.Fns[method]; !ok {
			continue
		}
		if im.SelfDef == nil && nonCallable && blanketSelfFnBounded(im) {
			continue
		}
		if im.SelfDef == nil || (t.k == tCon && t.def == im.SelfDef) || t.k == tVar || t.k == tErr {
			return true
		}
	}
	return false
}

// blanketSelfFnBounded reports whether the blanket impl im (`impl<F> Tr for
// F`) bounds its self parameter by Fn, FnMut or FnOnce: only closures, fn
// items and fn pointers implement those on stable Rust.
func blanketSelfFnBounded(im *Impl) bool {
	if im.Item == nil {
		return false
	}
	pt, ok := im.SelfAST.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 {
		return false
	}
	self := pt.Path.Segments[0].Name
	isFn := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait != nil && len(b.Trait.Segments) > 0 {
				switch b.Trait.Segments[len(b.Trait.Segments)-1].Name {
				case "Fn", "FnMut", "FnOnce":
					return true
				}
			}
		}
		return false
	}
	for _, gp := range im.Item.Generics.Params {
		if gp.Kind == syntax.TypeParam && gp.Name == self && isFn(gp.Bounds) {
			return true
		}
	}
	for _, w := range im.Item.Generics.Where {
		if wp, ok := w.Type.(*syntax.PathType); ok && wp.Path != nil && len(wp.Path.Segments) == 1 && wp.Path.Segments[0].Name == self && isFn(w.Bounds) {
			return true
		}
	}
	return false
}

// stdCall types a call of the one method among cands whose self type
// matches base and whose arity matches args; nil when there is not
// exactly one.
func (in *inferer) stdCall(args []syntax.Expr, base *term, cands []stdSig, callPos syntax.Pos) *term {
	var pick *stdSig
	for i := range cands {
		c := &cands[i]
		if c.fn.Sig.SelfParam == nil || len(c.fn.Sig.Params) != len(args) {
			continue
		}
		s := in.snapshot()
		self, _, _ := in.stdInstance(*c)
		ok := in.unify(self, base)
		in.rollback(s)
		if ok {
			if pick != nil {
				return nil
			}
			pick = c
		}
	}
	if pick == nil {
		return nil
	}
	self, params, ret := in.stdInstance(*pick)
	in.unify(self, base)
	for i, a := range args {
		in.coerceArg(in.exprExp(a, params[i]), params[i], a, callPos)
	}
	return ret
}

// stdPath types `Type::function` naming an associated function of a std
// type (`Vec::new`, `HashMap::with_capacity`), or returns nil.
func (in *inferer) stdPath(p *syntax.Path) *term {
	n := len(p.Segments)
	if n < 2 || p.QSelf != nil || p.Segments[n-1].Args != nil {
		return nil
	}
	for _, s := range p.Segments[:n-2] {
		if s.Args != nil {
			return nil
		}
	}
	// The type may be named through its module path (`std::vec::Vec`).
	var ent any
	in.ck.quiet(func() {
		ent = in.ck.in.resolvePathIn(&syntax.Path{Pos: p.Pos, Global: p.Global, Segments: p.Segments[:n-1]}, nsType, in.ck.mod, nil)
	})
	// An alias of a std type (`type SharedOption<T> = Arc<Mutex<Option<T>>>`)
	// stands for its expansion, the alias's parameters fresh variables.
	var aliased *term
	if ta, isAlias := ent.(*TypeAlias); isAlias && ta.Item != nil && ta.Item.Type != nil && p.Segments[n-2].Args == nil {
		env := map[string]*Ty{}
		for _, g := range ta.Generics {
			env[g] = nil
		}
		var r *Ty
		in.ck.quiet(func() { r = in.ck.in.resolveTyIn(ta.Item.Type, ta.Mod, env, nil) })
		if r.known() {
			aliased = in.fromTy(r, fresh(ta.Generics))
			ent = r.Def
		}
	}
	d, ok := ent.(*TypeDef)
	if !ok {
		return nil
	}
	key := stdKey(con(d))
	cands := stdSigs()[key+"::"+p.Segments[n-1].Name]
	var pick *stdSig
	for i := range cands {
		if cands[i].fn.Sig.SelfParam == nil {
			if pick != nil {
				return nil
			}
			pick = &cands[i]
		}
	}
	if pick == nil {
		// `SharedOption::default()` (an alias of Arc<Mutex<Option<T>>>):
		// Default is a trait impl, not in stdSigs; the instance's arguments
		// come from the later uses.
		if len(cands) == 0 && p.Segments[n-1].Name == "default" && stdDefaultTypes[d.Name] && d.Mod != nil && d.Mod.Crate == in.ck.in.g.std {
			it, _ := instance(d)
			in.typeArgs(it, p.Segments[n-2].Args)
			if aliased != nil && !in.try(it, aliased) {
				return nil
			}
			return &term{k: tFn, args: []*term{it}}
		}
		return nil
	}
	self, params, ret := in.stdInstance(*pick)
	in.typeArgs(self, p.Segments[n-2].Args)
	if aliased != nil && !in.try(self, aliased) {
		return nil
	}
	return &term{k: tFn, args: append(params, ret), id: pick.fn}
}

// stdDefaultTypes are the generic std types with a `Default` impl for any
// type arguments.
var stdDefaultTypes = map[string]bool{
	"Arc": true, "Rc": true, "Box": true, "Vec": true, "VecDeque": true, "HashMap": true, "HashSet": true,
	"BTreeMap": true, "BTreeSet": true, "Mutex": true, "RwLock": true, "Cell": true, "RefCell": true, "Option": true,
}
