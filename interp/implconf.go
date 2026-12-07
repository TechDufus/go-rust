package interp

import (
	"fmt"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Conformance of a trait impl's items to the trait's declarations:
// items the trait does not have (E0407, E0437, E0438) or has as another
// kind (E0323, E0324, E0325), and methods whose `self`, parameter count,
// type parameter count, const generic parameter types, or parameter/return
// types differ from the trait's (E0185, E0186, E0050, E0049, E0053).
// Also impl type parameters nothing constrains (E0207).

func (ck *checker) implConformance(it *syntax.ImplItem) {
	ck.unconstrainedParams(it)
	if it.Trait == nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(it.Trait, nsType, ck.mod, nil) })
	tr, ok := ent.(*TraitDef)
	if !ok || tr.Mod == nil || tr.Item == nil {
		return
	}
	isStd := tr.Mod.Crate == ck.in.g.std
	if !isStd && tr.Mod.Crate != ck.in.g.main {
		return
	}
	if !isStd {
		ck.checkImplOverflow(it, tr)
	}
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
	assocMap := ck.implAssocTypes(it)
	traitEnv := ck.traitSubstEnv(it, tr)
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
		ks := kinds[name]
		if isStd {
			// prelude.rs omits some std trait methods and bounds, so only check
			// methods whose signature is declared in prelude.rs.
			if kind == "fn" && fns[name] != nil {
				ck.methodConformance(it, sub.(*syntax.FnItem), fns[name], tr, traitEnv, assocMap, true)
			}
			continue
		}
		switch {
		case ks == nil:
			ck.errorf(pos, notMemberCode[kind], "%s `%s` is not a member of trait `%s`", word.short, name, tr.Name)
		case !ks[kind]:
			ck.errorf(pos, wrongKindCode[kind], "item `%s` is an associated %s, which doesn't match its trait `%s`", name, word.assoc, tr.Name)
		case kind == "fn":
			ck.methodConformance(it, sub.(*syntax.FnItem), fns[name], tr, traitEnv, assocMap, false)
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

// implAssocTypes resolves non-generic associated type definitions in an impl
// so `Self::Item` / `Self::Output` in the trait signature can be substituted.
func (ck *checker) implAssocTypes(it *syntax.ImplItem) map[string]*Ty {
	m := map[string]*Ty{}
	for _, sub := range it.Items {
		ta, ok := sub.(*syntax.TypeAliasItem)
		if !ok || ta.Type == nil || len(ta.Generics.Params) > 0 || !ck.in.cfgAttrs(ta.Attrs) {
			continue
		}
		if t := ck.resolve(ta.Type); t != nil {
			m[ta.Name] = t
		}
	}
	return m
}

// traitSubstEnv maps `Self` and each trait type parameter of tr to the type
// supplied by it.Trait (or the parameter's default in tr, resolved with `Self`).
func (ck *checker) traitSubstEnv(it *syntax.ImplItem, tr *TraitDef) map[string]*Ty {
	env := map[string]*Ty{}
	if ck.selfTy != nil {
		env["Self"] = ck.selfTy
	}
	var supplied []syntax.Type
	if it.Trait != nil && len(it.Trait.Segments) > 0 {
		if ga := it.Trait.Segments[len(it.Trait.Segments)-1].Args; ga != nil && !ga.Paren {
			for _, a := range ga.Args {
				if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
					supplied = append(supplied, a.Type)
				}
			}
		}
	}
	idx := 0
	for _, p := range tr.Item.Generics.Params {
		if p.Kind == syntax.LifetimeParam {
			continue
		}
		if p.Kind == syntax.TypeParam {
			var resolved *Ty
			if idx < len(supplied) {
				resolved = ck.resolve(supplied[idx])
			} else if p.Default != nil {
				ck.quiet(func() { resolved = ck.in.resolveTyIn(p.Default, tr.Mod, env, nil) })
			}
			if resolved == nil {
				resolved = &Ty{K: TyParam, Name: p.Name}
			}
			env[p.Name] = resolved
		}
		idx++
	}
	return env
}

// methodConformance compares an impl method with the trait's declaration.
func (ck *checker) methodConformance(it *syntax.ImplItem, im, tm *syntax.FnItem, tr *TraitDef, traitEnv, assocMap map[string]*Ty, isStd bool) {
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
	iType, tType := typeParamCount(&is.Generics), typeParamCount(&ts.Generics)
	iConst, tConst := constParamCount(&is.Generics), constParamCount(&ts.Generics)
	iApit, tApit := implTraitParamCount(is), implTraitParamCount(ts)
	if iType+iConst+iApit != tType+tConst+tApit {
		pos := is.GenPos
		if pos.Line == 0 {
			pos = im.Pos
		}
		if pos.Line > 0 {
			ck.errorf(pos, "E0049", "method `%s` has %s but its trait declaration has %s", im.Name, plural(iType+iApit, "type parameter"), plural(tType+tApit, "type parameter"))
		}
		return
	}
	if iConst != tConst {
		ck.errorf(im.Pos, "E0053", "associated function `%s` has an incompatible generic parameter for trait `%s`", im.Name, tr.Name)
		return
	}
	if iApit != tApit {
		ck.errorf(im.Pos, "E0643", "method `%s` has incompatible signature for trait", im.Name)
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
	// Check const generic parameter types (`const I: u8` vs `const I: usize`).
	ck.constParamConformance(im, tm, tr, traitEnv, assocMap)
	// Check `self` receiver type (`self` vs `&self` vs `&mut self` vs `self: Box<Self>`).
	sigErr := false
	if isp, tsp := is.SelfParam, ts.SelfParam; isp != nil && tsp != nil {
		sigErr = ck.selfConformance(im.Name, tsp, isp, tr, traitEnv, assocMap)
	}
	if !isStd {
		ck.fnBoundsConformance(it, tr, im, tm)
	}
	if sigErr {
		return
	}
	// Build canonical method-generic environments (#0, #1, ...) so methods with
	// reordered type parameters or APITs (`impl Trait`) can be compared too.
	tEnv := copyTyMap(traitEnv)
	iEnv := ck.env()
	if ck.selfTy != nil {
		iEnv["Self"] = ck.selfTy
	}
	nT := 0
	for _, p := range ts.Generics.Params {
		if p.Kind == syntax.TypeParam {
			tEnv[p.Name] = &Ty{K: TyParam, Name: fmt.Sprintf("#%d", nT)}
			nT++
		}
	}
	nI := 0
	for _, p := range is.Generics.Params {
		if p.Kind == syntax.TypeParam {
			iEnv[p.Name] = &Ty{K: TyParam, Name: fmt.Sprintf("#%d", nI)}
			nI++
		}
	}
	nextT, nextI := nT, nI
	for i := range is.Params {
		if ck.conformType(im.Name, ts.Params[i].Type, is.Params[i].Type, tr, tEnv, iEnv, assocMap, &nextT, &nextI, false) {
			return
		}
	}
	// Return type conformance.
	switch {
	case is.Async && !ts.Async:
		// An `async fn` returns an opaque future; it cannot satisfy a trait
		// method whose return type is a concrete non-`impl Trait` type
		// (unless a proc-macro attribute like #[tokio::main] or #[async_trait]
		// rewrites the signature).
		if !hasProcMacroAttr(it.Attrs) && !hasProcMacroAttr(im.Attrs) &&
			(ts.Ret == nil || (!hasImplTrait(ts.Ret) && ck.concreteNonOpaqueRet(ts.Ret, tr, tEnv, assocMap))) {
			pos := typePos(is.Ret)
			if pos.Line == 0 {
				pos = emptyRetPos(im)
			}
			if pos.Line > 0 {
				ck.errorf(pos, "E0053", "method `%s` has an incompatible type for trait: expected non-future return type, found future", im.Name)
			}
		}
	case ts.Async:
		// Trait `async fn` may be implemented by `async fn` or any `-> impl Future` / Future type.
	case ts.Ret != nil && is.Ret != nil:
		ck.conformType(im.Name, ts.Ret, is.Ret, tr, tEnv, iEnv, assocMap, nil, nil, true)
	case ts.Ret != nil && is.Ret == nil:
		// Trait returns non-`()`, impl omits return type (`()`).
		want := ck.resolveSigTy(ts.Ret, tr.Mod, tEnv, assocMap, tr, nil, true)
		if want != nil && certainMismatch(unitTy, want) {
			if pos := emptyRetPos(im); pos.Line > 0 {
				ck.errorf(pos, "E0053", "method `%s` has an incompatible type for trait: expected `%s`, found `()`", im.Name, diagTypeName(want))
			}
		}
	case ts.Ret == nil && is.Ret != nil:
		// Trait returns `()`.
		got := ck.resolveSigTy(is.Ret, ck.mod, iEnv, assocMap, nil, nil, true)
		if got != nil && certainMismatch(got, unitTy) {
			if pos := typePos(is.Ret); pos.Line > 0 {
				ck.errorf(pos, "E0053", "method `%s` has an incompatible type for trait: expected `()`, found `%s`", im.Name, diagTypeName(got))
			}
		}
	}
}

func hasProcMacroAttr(attrs []syntax.Attr) bool {
	for _, a := range attrs {
		if !a.Inner && a.Path != "" && (strings.Contains(a.Path, "::") || !builtinAttrs[a.Path]) {
			return true
		}
	}
	return false
}

func emptyRetPos(im *syntax.FnItem) syntax.Pos {
	if im.Body != nil && im.Body.Pos.Line > 0 && im.Body.Pos.Col > 1 {
		return syntax.Pos{Line: im.Body.Pos.Line, Col: im.Body.Pos.Col - 1}
	}
	return im.Pos
}

func (ck *checker) concreteNonOpaqueRet(tt syntax.Type, tr *TraitDef, tEnv, assocMap map[string]*Ty) bool {
	if tt == nil {
		return true
	}
	want := ck.resolveSigTy(tt, tr.Mod, tEnv, assocMap, tr, nil, true)
	return want != nil && want.known() && want.K != TyParam && want.K != TyInfer
}

func (ck *checker) constParamConformance(im, tm *syntax.FnItem, tr *TraitDef, traitEnv, assocMap map[string]*Ty) {
	var tConsts, iConsts []syntax.GenericParam
	for _, p := range tm.Sig.Generics.Params {
		if p.Kind == syntax.ConstParam {
			tConsts = append(tConsts, p)
		}
	}
	for _, p := range im.Sig.Generics.Params {
		if p.Kind == syntax.ConstParam {
			iConsts = append(iConsts, p)
		}
	}
	for k := 0; k < len(tConsts) && k < len(iConsts); k++ {
		if tConsts[k].Type == nil || iConsts[k].Type == nil {
			continue
		}
		want := ck.resolveSigTy(tConsts[k].Type, tr.Mod, traitEnv, assocMap, tr, nil, false)
		got := ck.resolve(iConsts[k].Type)
		if want != nil && got != nil && certainMismatch(got, want) {
			pos := iConsts[k].Pos
			if pos.Line == 0 {
				pos = typePos(iConsts[k].Type)
			}
			if pos.Line > 0 {
				ck.errorf(pos, "E0053", "method `%s` has an incompatible type for const generic parameter: expected `%s`, found `%s`", im.Name, diagTypeName(want), diagTypeName(got))
			}
		}
	}
}

func (ck *checker) selfConformance(method string, tsp, isp *syntax.SelfParam, tr *TraitDef, traitEnv, assocMap map[string]*Ty) bool {
	if isp.Type == nil && tsp.Type == nil && isp.Ref && tsp.Ref {
		if isp.Mut != tsp.Mut && isp.Pos.Line > 0 {
			ck.errorf(isp.Pos, "E0053", "method `%s` has an incompatible type for trait: types differ in mutability", method)
			return true
		}
		return false
	}
	selfTy := ck.selfTy
	if selfTy == nil {
		selfTy = &Ty{K: TyParam, Name: "Self"}
	}
	iEnv := ck.env()
	iEnv["Self"] = selfTy
	var want, got *Ty
	if tsp.Type != nil {
		want = ck.resolveSigTy(tsp.Type, tr.Mod, traitEnv, assocMap, tr, nil, false)
	} else if tsp.Ref {
		want = defTy(refDef, selfTy)
		want.Mut = tsp.Mut
	} else {
		want = selfTy
	}
	if isp.Type != nil {
		got = ck.resolveSigTy(isp.Type, ck.mod, iEnv, assocMap, nil, nil, false)
	} else if isp.Ref {
		got = defTy(refDef, selfTy)
		got.Mut = isp.Mut
	} else {
		got = selfTy
	}
	if want == nil || got == nil || !certainMismatch(got, want) {
		return false
	}
	pos := isp.Pos
	if isp.Type != nil {
		if p := typePos(isp.Type); p.Line > 0 {
			pos = p
		}
	}
	if pos.Line > 0 {
		ck.errorf(pos, "E0053", "method `%s` has an incompatible type for trait: expected `%s`, found `%s`", method, diagTypeName(want), diagTypeName(got))
		return true
	}
	return false
}

// conformType reports E0053 when the impl's written type it and the
// trait's tt resolve to certainly incompatible types.
func (ck *checker) conformType(method string, tt, it syntax.Type, tr *TraitDef, tEnv, iEnv, assocMap map[string]*Ty, nextT, nextI *int, inRet bool) bool {
	if tt == nil || it == nil {
		return false
	}
	// A bare name the trait declares as an associated type (e.g. `type Result;
	// fn f() -> Result`) may refer to the associated type rather than a module item.
	for name := range tr.Types {
		if hasBarePathName(tt, name) {
			return false
		}
	}
	// `&T` against `&mut T` differ whatever T is.
	if tref, ok := tt.(*syntax.RefType); ok {
		if ir, ok := it.(*syntax.RefType); ok && tref.Mut != ir.Mut && ir.Pos.Line > 0 {
			ck.errorf(ir.Pos, "E0053", "method `%s` has an incompatible type for trait: types differ in mutability", method)
			return true
		}
	}
	want := ck.resolveSigTy(tt, tr.Mod, tEnv, assocMap, tr, nextT, inRet)
	got := ck.resolveSigTy(it, ck.mod, iEnv, assocMap, nil, nextI, inRet)
	if want == nil || got == nil || !certainMismatch(got, want) {
		return false
	}
	if pos := typePos(it); pos.Line > 0 {
		ck.errorf(pos, "E0053", "method `%s` has an incompatible type for trait: expected `%s`, found `%s`", method, diagTypeName(want), diagTypeName(got))
		return true
	}
	return false
}

// resolveSigTy resolves a signature type AST in mod with env, substituting
// `Self::Assoc` from assocMap and handling `impl Trait` (APIT as `#k`, RPIT as nil).
func (ck *checker) resolveSigTy(t syntax.Type, mod *Module, env, assocMap map[string]*Ty, tr *TraitDef, nextAPIT *int, inRet bool) *Ty {
	if t == nil {
		return nil
	}
	switch t := t.(type) {
	case *syntax.ParenType:
		return ck.resolveSigTy(t.Elem, mod, env, assocMap, tr, nextAPIT, inRet)
	case *syntax.ImplTraitType:
		if !inRet && nextAPIT != nil {
			k := *nextAPIT
			*nextAPIT++
			return &Ty{K: TyParam, Name: fmt.Sprintf("#%d", k)}
		}
		return nil // RPIT wildcard
	case *syntax.RefType:
		elem := ck.resolveSigTy(t.Elem, mod, env, assocMap, tr, nextAPIT, inRet)
		r := defTy(refDef, elem)
		r.Mut = t.Mut
		return r
	case *syntax.PtrType:
		elem := ck.resolveSigTy(t.Elem, mod, env, assocMap, tr, nextAPIT, inRet)
		r := defTy(ptrDef, elem)
		r.Mut = t.Mut
		return r
	case *syntax.SliceType:
		elem := ck.resolveSigTy(t.Elem, mod, env, assocMap, tr, nextAPIT, inRet)
		return defTy(sliceDef, elem)
	case *syntax.ArrayType:
		elem := ck.resolveSigTy(t.Elem, mod, env, assocMap, tr, nextAPIT, inRet)
		return defTy(arrayDef, elem)
	case *syntax.TupleType:
		if len(t.Elems) == 0 {
			return unitTy
		}
		args := make([]*Ty, len(t.Elems))
		for i, e := range t.Elems {
			args[i] = ck.resolveSigTy(e, mod, env, assocMap, tr, nextAPIT, inRet)
		}
		return defTy(tupleDef, args...)
	case *syntax.NeverType:
		return neverTy
	case *syntax.PathType:
		p := t.Path
		if p == nil || len(p.Segments) == 0 {
			return nil
		}
		// `Self::Assoc` or `<Self as Tr>::Assoc`
		if p.QSelf == nil && !p.Global && len(p.Segments) == 2 && p.Segments[0].Name == "Self" {
			if sub, ok := assocMap[p.Segments[1].Name]; ok {
				return sub
			}
			return nil
		}
		if p.QSelf != nil {
			if isBareSelfType(p.QSelf) && len(p.Segments) == 1 {
				if sub, ok := assocMap[p.Segments[0].Name]; ok {
					return sub
				}
			}
			return nil
		}
		if len(p.Segments) == 1 && !p.Global && p.Segments[0].Args == nil {
			if bound, ok := env[p.Segments[0].Name]; ok {
				return bound
			}
		}
		// Resolve type constructor and recursively resolve generic arguments so
		// `Option<Self::Item>` / `Wrapper<impl Sized>` keep their outer Def.
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsType, mod, nil) })
		switch d := ent.(type) {
		case *TypeDef:
			last := p.Segments[len(p.Segments)-1]
			var args []*Ty
			if last.Args != nil && !last.Args.Paren {
				for _, a := range last.Args.Args {
					if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
						args = append(args, ck.resolveSigTy(a.Type, mod, env, assocMap, tr, nextAPIT, inRet))
					}
				}
			}
			return defTy(d, args...)
		case *TypeAlias:
			// Expand simple non-generic type aliases (like `fmt::Result`).
			if d.Item != nil && d.Item.Type != nil && len(d.Generics) == 0 {
				return ck.resolveSigTy(d.Item.Type, d.Mod, env, assocMap, tr, nextAPIT, inRet)
			}
		}
		var res *Ty
		ck.quiet(func() { res = ck.in.resolveTyIn(t, mod, env, nil) })
		return res
	}
	var res *Ty
	ck.quiet(func() { res = ck.in.resolveTyIn(t, mod, env, nil) })
	return res
}

// certainMismatch reports whether got and want are certainly incompatible types.
// Any unknown, infer, dyn, never, or unmapped generic parameter is conservative.
func certainMismatch(got, want *Ty) bool {
	if got == nil || want == nil {
		return false
	}
	if got.K == TyInfer || want.K == TyInfer || got.K == TyDyn || want.K == TyDyn || isNever(got) || isNever(want) {
		return false
	}
	if got.K == TyParam || want.K == TyParam {
		gCanon := got.K == TyParam && strings.HasPrefix(got.Name, "#")
		wCanon := want.K == TyParam && strings.HasPrefix(want.Name, "#")
		if gCanon && wCanon {
			return got.Name != want.Name
		}
		if gCanon || wCanon {
			// A method's own generic type parameter (#k) cannot equal a concrete
			// type or a different impl/trait type parameter.
			return true
		}
		return false
	}
	if !got.known() || !want.known() {
		return false
	}
	if got.Def == fnItemDef || want.Def == fnItemDef {
		return false
	}
	if got.Def != want.Def {
		return true
	}
	if (got.Def == refDef || got.Def == ptrDef) && got.Mut != want.Mut {
		return true
	}
	if got.Def == tupleDef && len(got.Args) != len(want.Args) {
		return true
	}
	if got.Def == arrayDef && got.Len > 0 && want.Len > 0 && got.Len != want.Len {
		return true
	}
	for i := 0; i < len(got.Args) && i < len(want.Args); i++ {
		if certainMismatch(got.Args[i], want.Args[i]) {
			return true
		}
	}
	return false
}

// hasBarePathName reports whether t contains a single-segment path equal to name
// (not a qualified projection like `Self::name`).
func hasBarePathName(t syntax.Type, name string) bool {
	found := false
	visitSyntax(t, func(x any) bool {
		if p, ok := x.(*syntax.Path); ok && p.QSelf == nil && !p.Global && len(p.Segments) == 1 && p.Segments[0].Name == name {
			found = true
			return false
		}
		return !found
	})
	return found
}

func copyTyMap(m map[string]*Ty) map[string]*Ty {
	out := make(map[string]*Ty, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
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
