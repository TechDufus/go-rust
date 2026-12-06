package interp

import "github.com/TechDufus/go-rust/syntax"

// Conformance of a trait impl's items to the user trait's declarations:
// items the trait does not have (E0407, E0437, E0438) or has as another
// kind (E0323, E0324, E0325), and methods whose `self`, parameter count,
// type parameter count or (concrete) parameter types differ from the
// trait's (E0185, E0186, E0050, E0049, E0053). Also impl type parameters
// nothing constrains (E0207).

func (ck *checker) implConformance(it *syntax.ImplItem) {
	ck.unconstrainedParams(it)
	if it.Trait == nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(it.Trait, nsType, ck.mod, nil) })
	tr, ok := ent.(*TraitDef)
	if !ok || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main || tr.Item == nil {
		return
	}
	ck.checkImplOverflow(it, tr)
	// Trait item name -> kinds declared under it ("fn", "const", "type"):
	// a type and a method or const may share a name (different namespaces).
	kinds := map[string]map[string]bool{}
	fns := map[string]*syntax.FnItem{}
	types := map[string]*syntax.TypeAliasItem{}
	add := func(name, kind string) {
		if kinds[name] == nil {
			kinds[name] = map[string]bool{}
		}
		kinds[name][kind] = true
	}
	for _, sub := range tr.Item.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		switch s := sub.(type) {
		case *syntax.FnItem:
			add(s.Name, "fn")
			fns[s.Name] = s
		case *syntax.ConstItem:
			add(s.Name, "const")
		case *syntax.TypeAliasItem:
			add(s.Name, "type")
			types[s.Name] = s
		case *syntax.MacroItem:
			return // the trait's items are not all visible
		}
	}
	for _, sub := range it.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		var name, kind string
		switch s := sub.(type) {
		case *syntax.FnItem:
			name, kind = s.Name, "fn"
		case *syntax.ConstItem:
			name, kind = s.Name, "const"
		case *syntax.TypeAliasItem:
			name, kind = s.Name, "type"
		default:
			continue
		}
		pos := itemPos(sub)
		word := itemKindWord[kind]
		switch ks := kinds[name]; {
		case ks == nil:
			ck.errorf(pos, notMemberCode[kind], "%s `%s` is not a member of trait `%s`", word.short, name, tr.Name)
		case !ks[kind]:
			ck.errorf(pos, wrongKindCode[kind], "item `%s` is an associated %s, which doesn't match its trait `%s`", name, word.assoc, tr.Name)
		case kind == "fn":
			ck.methodConformance(it, sub.(*syntax.FnItem), fns[name], tr)
		case kind == "type":
			ck.typeBoundsConformance(it, tr, sub.(*syntax.TypeAliasItem), types[name])
		}
	}
}

var (
	notMemberCode = map[string]string{"fn": "E0407", "const": "E0438", "type": "E0437"}
	wrongKindCode = map[string]string{"fn": "E0324", "const": "E0323", "type": "E0325"}
	itemKindWord  = map[string]struct{ short, assoc string }{
		"fn":    {"method", "method"},
		"const": {"const", "const"},
		"type":  {"type", "type"},
	}
)

// methodConformance compares an impl method with the trait's declaration.
func (ck *checker) methodConformance(it *syntax.ImplItem, im, tm *syntax.FnItem, tr *TraitDef) {
	is, ts := &im.Sig, &tm.Sig
	switch {
	case is.SelfParam != nil && ts.SelfParam == nil:
		ck.errorf(im.Pos, "E0185", "method `%s` has a `%s` declaration in the impl, but not in the trait", im.Name, selfDecl(is.SelfParam))
		return
	case is.SelfParam == nil && ts.SelfParam != nil:
		ck.errorf(im.Pos, "E0186", "method `%s` has a `%s` declaration in the trait, but not in the impl", im.Name, selfDecl(ts.SelfParam))
		return
	}
	if len(is.Params) != len(ts.Params) && !is.Variadic && !ts.Variadic {
		n, m := len(is.Params), len(ts.Params)
		if is.SelfParam != nil {
			n, m = n+1, m+1
		}
		pos := is.GenPos
		if is.SelfParam != nil {
			pos = is.SelfParam.Pos
		} else if len(is.Params) > 0 {
			pos = patStart(is.Params[0].Pat)
		}
		if pos.Line > 0 {
			ck.errorf(pos, "E0050", "method `%s` has %s but the declaration in trait `%s::%s` has %d", im.Name, plural(n, "parameter"), tr.Name, tm.Name, m)
		}
		return
	}
	if a, b := typeParamCount(&is.Generics), typeParamCount(&ts.Generics); a != b && hasNoImplTrait(is) && hasNoImplTrait(ts) {
		if is.GenPos.Line > 0 {
			ck.errorf(is.GenPos, "E0049", "method `%s` has %s but its trait declaration has %s", im.Name, plural(a, "type parameter"), plural(b, "type parameter"))
		}
		return
	}
	if is.Unsafe != ts.Unsafe {
		want, got := "safe", "unsafe"
		if ts.Unsafe {
			want, got = got, want
		}
		ck.errorf(im.Pos, "E0053", "method `%s` has an incompatible type for trait: expected %s fn, found %s fn", im.Name, want, got)
		return
	}
	if isp, tsp := is.SelfParam, ts.SelfParam; isp != nil && tsp != nil && isp.Type == nil && tsp.Type == nil &&
		isp.Ref && tsp.Ref && isp.Mut != tsp.Mut && isp.Pos.Line > 0 {
		ck.errorf(isp.Pos, "E0053", "method `%s` has an incompatible type for trait: types differ in mutability", im.Name)
	}
	ck.fnBoundsConformance(it, tr, im, tm)
	if len(is.Generics.Params) > 0 || len(ts.Generics.Params) > 0 {
		return // parameter types may name the generics
	}
	for i := range is.Params {
		ck.conformType(im.Name, ts.Params[i].Type, is.Params[i].Type, tr)
	}
	switch {
	case is.Async || ts.Async:
		// An async fn returns a future of its written type.
	case ts.Ret != nil:
		ck.conformType(im.Name, ts.Ret, is.Ret, tr)
	case is.Ret != nil:
		// The trait returns `()`.
		if got := ck.resolve(is.Ret); concreteTy(got, 0) && ck.mismatch(got, unitTy) {
			if pos := typePos(is.Ret); pos.Line > 0 {
				ck.errorf(pos, "E0053", "method `%s` has an incompatible type for trait: expected `()`, found `%s`", im.Name, diagTypeName(got))
			}
		}
	}
}

// conformType reports E0053 when the impl's written type it and the
// trait's tt both resolve to concrete types that differ.
func (ck *checker) conformType(method string, tt, it syntax.Type, tr *TraitDef) {
	if tt == nil || it == nil {
		return
	}
	// A name the trait declares as an associated type is that type, not an
	// item of the trait's module (`type Result; fn f() -> Result`).
	for name := range tr.Types {
		if namesIn(tt, name) {
			return
		}
	}
	// `&T` against `&mut T` differ whatever T is.
	if tref, ok := tt.(*syntax.RefType); ok {
		if ir, ok := it.(*syntax.RefType); ok && tref.Mut != ir.Mut && ir.Pos.Line > 0 {
			ck.errorf(ir.Pos, "E0053", "method `%s` has an incompatible type for trait: types differ in mutability", method)
			return
		}
	}
	var want, got *Ty
	env := map[string]*Ty{}
	for _, p := range tr.Params {
		env[p] = &Ty{K: TyParam, Name: p} // the trait's own generics
	}
	ck.quiet(func() { want = ck.in.resolveTyIn(tt, tr.Mod, env, nil) })
	got = ck.resolve(it)
	if !concreteTy(want, 0) || !concreteTy(got, 0) || !ck.mismatch(got, want) {
		return
	}
	if pos := typePos(it); pos.Line > 0 {
		ck.errorf(pos, "E0053", "method `%s` has an incompatible type for trait: expected `%s`, found `%s`", method, diagTypeName(want), diagTypeName(got))
	}
}

// concreteTy reports whether t is fully known, with no type parameters,
// projections or untyped parts.
func concreteTy(t *Ty, depth int) bool {
	if !t.known() || depth > 8 {
		return false
	}
	for _, a := range t.Args {
		if !concreteTy(a, depth+1) {
			return false
		}
	}
	return true
}

func selfDecl(sp *syntax.SelfParam) string {
	switch {
	case sp.Type != nil:
		return "self"
	case sp.Ref && sp.Mut:
		return "&mut self"
	case sp.Ref:
		return "&self"
	}
	return "self"
}

func typeParamCount(g *syntax.Generics) int {
	n := 0
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam {
			n++
		}
	}
	return n
}

// hasNoImplTrait reports whether no parameter is `impl Trait` (an implicit
// type parameter rustc counts separately).
func hasNoImplTrait(sig *syntax.FnSig) bool {
	for _, p := range sig.Params {
		if hasImplTrait(p.Type) {
			return false
		}
	}
	return true
}

// unconstrainedParams reports E0207 for an impl type parameter mentioned
// neither in the self type nor in the trait path, nor anywhere in the
// impl's bounds and where clauses (which may constrain it through an
// associated type binding).
func (ck *checker) unconstrainedParams(it *syntax.ImplItem) {
	for _, p := range it.Generics.Params {
		if p.Kind != syntax.TypeParam || p.Pos.Line == 0 {
			continue
		}
		if namesIn(it.SelfTy, p.Name) || it.Trait != nil && namesIn(it.Trait, p.Name) {
			continue
		}
		other := false
		for _, q := range it.Generics.Params {
			for _, b := range q.Bounds {
				if b.Trait != nil && namesIn(b.Trait, p.Name) {
					other = true
				}
			}
		}
		for _, w := range it.Generics.Where {
			if namesIn(w.Type, p.Name) {
				other = true
			}
			for _, b := range w.Bounds {
				if b.Trait != nil && namesIn(b.Trait, p.Name) {
					other = true
				}
			}
		}
		if other {
			continue
		}
		ck.errorf(p.Pos, "E0207", "the type parameter `%s` is not constrained by the impl trait, self type, or predicates", p.Name)
	}
}

// namesIn reports whether syntax node n contains a path whose first
// segment is name (or a macro, which may).
func namesIn(n any, name string) bool {
	found := false
	visitSyntax(n, func(x any) bool {
		switch x := x.(type) {
		case *syntax.Path:
			if len(x.Segments) > 0 && x.Segments[0].Name == name {
				found = true
			}
		case *syntax.MacroCall, *syntax.MacroType:
			found = true
		}
		return !found
	})
	return found
}
