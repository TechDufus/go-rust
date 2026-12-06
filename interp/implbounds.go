package interp

import "github.com/TechDufus/go-rust/syntax"

// Stricter requirements on a trait impl's method or associated type than the
// trait declaration (E0276).
//
// Each impl item bound (inline on a generic parameter, in a where clause, or
// an implicit `Sized` where the trait wrote `?Sized`) is checked against the
// constraints already available from the impl header, the trait definition
// (with `Self` and the trait's generic parameters substituted from the impl),
// the trait item itself (with its generic parameters mapped positionally to
// the impl item's), and well-formedness of types in scope.
//
// Only bounds the checker can prove are NOT implied are reported:
// - trait bounds on a bare type parameter in scope, for a user trait without a
//   blanket impl or a closed-supertrait std trait with no blanket impl, when
//   every existing bound on that parameter has a known supertrait closure;
// - lifetime outlives (`'a: 'b`, `'a: 'static`), type outlives (`T: 'a`,
//   `T: 'static`), and projection outlives (`<P as Tr>::Assoc: 'a`) when not
//   implied transitively by explicit bounds, supertraits, or well-formedness.
// For methods, a bound mentioning a method lifetime parameter that was not
// already bounded in the trait method is skipped (rustc reports E0195).

// closedStdSupers lists std traits whose complete set of transitive trait
// supertraits is known and which carry no lifetime supertraits (`: 'static`)
// and no blanket impl `impl<T: ...> Tr for T` for a bare type parameter `T`.
var closedStdSupers = map[string][]string{
	"Sized":      nil,
	"Send":       nil,
	"Sync":       nil,
	"Unpin":      nil,
	"Copy":       {"Clone"},
	"Clone":      nil,
	"PartialEq":  nil,
	"Eq":         {"PartialEq"},
	"PartialOrd": {"PartialEq"},
	"Ord":        {"Eq", "PartialOrd", "PartialEq"},
	"Debug":      nil,
	"Display":    nil,
	"Hash":       nil,
	"Default":    nil,
	"Iterator":   nil,
	"FnOnce":     nil,
	"FnMut":      {"FnOnce"},
	"Fn":         {"FnMut", "FnOnce"},
	"Drop":       nil,
}

// judgeableStdTarget lists the std traits from closedStdSupers that we judge
// as extra target bounds on a bare type parameter (excluding Sized, which is
// handled separately via ?Sized, and Unpin).
var judgeableStdTarget = map[string]bool{
	"Send":       true,
	"Sync":       true,
	"Copy":       true,
	"Clone":      true,
	"PartialEq":  true,
	"Eq":         true,
	"PartialOrd": true,
	"Ord":        true,
	"Debug":      true,
	"Display":    true,
	"Hash":       true,
	"Default":    true,
	"Iterator":   true,
	"FnOnce":     true,
	"FnMut":      true,
	"Fn":         true,
	"Drop":       true,
}

type projKey struct {
	param string
	assoc string
}

// normBoundArg represents one explicit type argument of a trait bound,
// normalized into the impl item's namespace.
type normBoundArg struct {
	known bool
	param string // non-empty if a bare type parameter in scope
	ty    *Ty    // non-nil if a concrete resolved type (no type params)
}

type knownTraitEntry struct {
	tr      *TraitDef
	stdName string         // non-empty if std trait
	hasArgs bool           // true if explicit type args were written
	args    []normBoundArg // explicit type args, if any
	anyArgs bool           // true if reached via supertrait / unknown args
}

type implBoundEnv struct {
	ck *checker
	it *syntax.ImplItem
	tr *TraitDef

	isMethod bool

	// Names in the impl item's namespace.
	implTyParams map[string]bool
	itemTyParams map[string]bool
	allTyParams  map[string]bool
	implLtParams map[string]bool
	itemLtParams map[string]bool
	allLtParams  map[string]bool
	earlyItemLt  map[string]bool // item lifetimes that are early-bound in trait

	// Substitution from trait + trait-item generics into impl + impl-item.
	ltSubst map[string]string
	tySubst map[string]syntax.Type

	// Available trait bounds per impl-side bare type parameter.
	knownTraits     map[string][]knownTraitEntry
	knownSized      map[string]bool
	opaqueUserTrait map[string]bool // param has unresolved/external bound
	opaqueStdTrait  map[string]bool // param has unknown std/external bound
	opaqueLt        map[string]bool // param has bound that may imply 'static / lifetimes
	opaqueAllLt     bool            // macro or unanalysable type in scope

	// Available outlives relations (transitively closed before checking).
	ltOutlives   map[string]map[string]bool  // 'a -> 'b ('a: 'b)
	tyOutlives   map[string]map[string]bool  // P -> 'a (P: 'a)
	projOutlives map[projKey]map[string]bool // <P as _>::Assoc -> 'a
}

func (ck *checker) fnBoundsConformance(it *syntax.ImplItem, tr *TraitDef, im, tm *syntax.FnItem) {
	if im.Default || tm.Default || !hasNoImplTrait(&im.Sig) || !hasNoImplTrait(&tm.Sig) {
		return
	}
	if typeParamCount(&im.Sig.Generics) != typeParamCount(&tm.Sig.Generics) {
		return
	}
	env := ck.buildImplBoundEnv(it, tr, &im.Sig.Generics, &tm.Sig.Generics, true)
	if env == nil {
		return
	}
	// If the trait method takes `self` by value, `Self: Sized` is implied.
	if sp := tm.Sig.SelfParam; sp != nil && !sp.Ref && sp.Type == nil {
		if p := env.bareTyParam(it.SelfTy); p != "" {
			env.knownSized[p] = true
		}
	}
	// Collect WF-implied outlives from the trait method signature (substituted).
	if sp := tm.Sig.SelfParam; sp != nil {
		if sp.Type != nil {
			env.collectWF(env.substType(sp.Type), tr.Mod)
		} else if sp.Ref {
			lt := env.substLt(sp.Lifetime)
			if lt != "" {
				env.collectRefWF(lt, it.SelfTy, ck.mod)
			}
		}
	}
	for _, p := range tm.Sig.Params {
		env.collectWF(env.substType(p.Type), tr.Mod)
	}
	if tm.Sig.Ret != nil {
		env.collectWF(env.substType(tm.Sig.Ret), tr.Mod)
	}
	env.closeOutlives()
	env.checkItemGenerics(&im.Sig.Generics, &tm.Sig.Generics)
}

func (ck *checker) typeBoundsConformance(it *syntax.ImplItem, tr *TraitDef, ita, tta *syntax.TypeAliasItem) {
	if ita.Default || tta.Default {
		return
	}
	if typeParamCount(&ita.Generics) != typeParamCount(&tta.Generics) ||
		ltParamCount(&ita.Generics) != ltParamCount(&tta.Generics) {
		return
	}
	env := ck.buildImplBoundEnv(it, tr, &ita.Generics, &tta.Generics, false)
	if env == nil {
		return
	}
	env.closeOutlives()
	env.checkItemGenerics(&ita.Generics, &tta.Generics)
}

func ltParamCount(g *syntax.Generics) int {
	n := 0
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			n++
		}
	}
	return n
}

func (ck *checker) buildImplBoundEnv(it *syntax.ImplItem, tr *TraitDef, implItemGen, traitItemGen *syntax.Generics, isMethod bool) *implBoundEnv {
	e := &implBoundEnv{
		ck:              ck,
		it:              it,
		tr:              tr,
		isMethod:        isMethod,
		implTyParams:    map[string]bool{},
		itemTyParams:    map[string]bool{},
		allTyParams:     map[string]bool{},
		implLtParams:    map[string]bool{},
		itemLtParams:    map[string]bool{},
		allLtParams:     map[string]bool{"'static": true},
		earlyItemLt:     map[string]bool{},
		ltSubst:         map[string]string{"'static": "'static"},
		tySubst:         map[string]syntax.Type{"Self": it.SelfTy},
		knownTraits:     map[string][]knownTraitEntry{},
		knownSized:      map[string]bool{},
		opaqueUserTrait: map[string]bool{},
		opaqueStdTrait:  map[string]bool{},
		opaqueLt:        map[string]bool{},
		ltOutlives:      map[string]map[string]bool{},
		tyOutlives:      map[string]map[string]bool{},
		projOutlives:    map[projKey]map[string]bool{},
	}

	for _, p := range it.Generics.Params {
		switch p.Kind {
		case syntax.TypeParam:
			e.implTyParams[p.Name] = true
			e.allTyParams[p.Name] = true
		case syntax.LifetimeParam:
			e.implLtParams[p.Name] = true
			e.allLtParams[p.Name] = true
		}
	}
	var implItemLts, implItemTys []string
	for _, p := range implItemGen.Params {
		switch p.Kind {
		case syntax.TypeParam:
			e.itemTyParams[p.Name] = true
			e.allTyParams[p.Name] = true
			implItemTys = append(implItemTys, p.Name)
		case syntax.LifetimeParam:
			e.itemLtParams[p.Name] = true
			e.allLtParams[p.Name] = true
			implItemLts = append(implItemLts, p.Name)
		}
	}

	// Build trait-level substitution from `impl ... Trait<Args> for SelfTy`.
	var traitLts []string
	var traitTys []syntax.Type
	if it.Trait != nil && len(it.Trait.Segments) > 0 {
		if args := it.Trait.Segments[len(it.Trait.Segments)-1].Args; args != nil && !args.Paren {
			for _, a := range args.Args {
				if a.Lifetime != "" {
					traitLts = append(traitLts, a.Lifetime)
				} else if a.Type != nil {
					traitTys = append(traitTys, a.Type)
				}
			}
		}
	}
	li, ti := 0, 0
	for _, p := range tr.Item.Generics.Params {
		switch p.Kind {
		case syntax.LifetimeParam:
			if li < len(traitLts) && traitLts[li] != "'_" {
				e.ltSubst[p.Name] = traitLts[li]
			}
			li++
		case syntax.TypeParam:
			if ti < len(traitTys) {
				e.tySubst[p.Name] = traitTys[ti]
			} else if p.Default != nil {
				e.tySubst[p.Name] = e.substType(p.Default)
			}
			ti++
		}
	}

	// Build item-level substitution (positional).
	var traitItemLts, traitItemTys []string
	for _, p := range traitItemGen.Params {
		switch p.Kind {
		case syntax.TypeParam:
			traitItemTys = append(traitItemTys, p.Name)
		case syntax.LifetimeParam:
			traitItemLts = append(traitItemLts, p.Name)
		}
	}
	for i, name := range traitItemTys {
		if i < len(implItemTys) {
			e.tySubst[name] = &syntax.PathType{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: implItemTys[i]}}}}
		}
	}
	if len(traitItemLts) == len(implItemLts) {
		boundedInTrait := boundedLifetimes(traitItemGen)
		for i, name := range traitItemLts {
			e.ltSubst[name] = implItemLts[i]
			if !isMethod || boundedInTrait[name] {
				e.earlyItemLt[implItemLts[i]] = true
			}
		}
	} else if !isMethod {
		return nil
	}

	// Implicit Sized on impl block type params (unless ?Sized).
	for _, p := range it.Generics.Params {
		if p.Kind == syntax.TypeParam && !hasMaybeSized(&it.Generics, p.Name) {
			e.knownSized[p.Name] = true
		}
	}
	// Implicit Sized on trait item type params (unless ?Sized).
	for i, pName := range traitItemTys {
		if i < len(implItemTys) && !hasMaybeSized(traitItemGen, pName) {
			e.knownSized[implItemTys[i]] = true
		}
	}

	// If impl SelfTy is a bare type param P, P implements `tr` (and its supertraits).
	if selfParam := e.bareTyParam(it.SelfTy); selfParam != "" {
		e.addKnownTraitDef(selfParam, tr, nil, tr.Mod, true)
		e.addBoundsOnParam(selfParam, tr.Item.Supertraits, tr.Mod, true)
	}

	// Collect bounds from impl header (already in impl namespace).
	e.collectGenericsBounds(&it.Generics, ck.mod, false)
	// Collect bounds from trait header (substituted from trait namespace).
	e.collectGenericsBounds(&tr.Item.Generics, tr.Mod, true)
	// Collect bounds from trait item (substituted from trait namespace).
	e.collectGenericsBounds(traitItemGen, tr.Mod, true)

	// Collect WF-implied outlives from impl SelfTy and Trait path args.
	e.collectWF(it.SelfTy, ck.mod)
	for _, a := range traitTys {
		e.collectWF(a, ck.mod)
	}

	return e
}

// boundedLifetimes reports every lifetime parameter of g that appears in any
// param bound or where predicate of g (making it early-bound on a method).
func boundedLifetimes(g *syntax.Generics) map[string]bool {
	params := map[string]bool{}
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			params[p.Name] = true
		}
	}
	res := map[string]bool{}
	mark := func(lt string) {
		if params[lt] {
			res[lt] = true
		}
	}
	markBounds := func(bs []syntax.Bound) {
		for _, b := range bs {
			if b.Lifetime != "" {
				mark(b.Lifetime)
			}
			if b.Trait != nil {
				visitSyntax(b.Trait, func(x any) bool {
					switch x := x.(type) {
					case *syntax.RefType:
						mark(x.Lifetime)
					case *syntax.GenericArg:
						mark(x.Lifetime)
					}
					return true
				})
			}
		}
	}
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam && len(p.Bounds) > 0 {
			mark(p.Name)
		}
		markBounds(p.Bounds)
	}
	for _, w := range g.Where {
		if w.Lifetime != "" {
			mark(w.Lifetime)
		}
		if w.Type != nil {
			visitSyntax(w.Type, func(x any) bool {
				switch x := x.(type) {
				case *syntax.RefType:
					mark(x.Lifetime)
				case *syntax.GenericArg:
					mark(x.Lifetime)
				}
				return true
			})
		}
		markBounds(w.Bounds)
	}
	return res
}

// hasMaybeSized reports whether type parameter name has a `?Sized` bound in g
// (either inline on its GenericParam or in g.Where).
func hasMaybeSized(g *syntax.Generics, name string) bool {
	check := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
				return true
			}
		}
		return false
	}
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam && p.Name == name && check(p.Bounds) {
			return true
		}
	}
	for _, w := range g.Where {
		if pt, ok := unparenType(w.Type).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil &&
			len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil && pt.Path.Segments[0].Name == name {
			if check(w.Bounds) {
				return true
			}
		}
	}
	return false
}

func (e *implBoundEnv) substLt(lt string) string {
	if lt == "" || lt == "'_" {
		return ""
	}
	if s, ok := e.ltSubst[lt]; ok {
		return s
	}
	return ""
}

// substType performs simultaneous substitution of trait/trait-item lifetimes
// and type parameters into the impl item's namespace.
func (e *implBoundEnv) substType(t syntax.Type) syntax.Type {
	if t == nil {
		return nil
	}
	switch t := t.(type) {
	case *syntax.ParenType:
		return e.substType(t.Elem)
	case *syntax.RefType:
		lt := t.Lifetime
		if lt != "" && lt != "'_" {
			if s, ok := e.ltSubst[lt]; ok {
				lt = s
			}
		}
		return &syntax.RefType{Pos: t.Pos, Mut: t.Mut, Lifetime: lt, Elem: e.substType(t.Elem)}
	case *syntax.PtrType:
		return &syntax.PtrType{Pos: t.Pos, Mut: t.Mut, Elem: e.substType(t.Elem)}
	case *syntax.SliceType:
		return &syntax.SliceType{Pos: t.Pos, Elem: e.substType(t.Elem)}
	case *syntax.ArrayType:
		return &syntax.ArrayType{Pos: t.Pos, Elem: e.substType(t.Elem), Len: t.Len}
	case *syntax.TupleType:
		elems := make([]syntax.Type, len(t.Elems))
		for i, el := range t.Elems {
			elems[i] = e.substType(el)
		}
		return &syntax.TupleType{Pos: t.Pos, Elems: elems}
	case *syntax.PathType:
		if t.Path == nil {
			return t
		}
		if t.Path.QSelf == nil && len(t.Path.Segments) == 1 && t.Path.Segments[0].Args == nil {
			if rep, ok := e.tySubst[t.Path.Segments[0].Name]; ok {
				return rep
			}
		}
		return &syntax.PathType{Path: e.substPath(t.Path)}
	case *syntax.DynTraitType:
		return &syntax.DynTraitType{Pos: t.Pos, Bare: t.Bare, Bounds: e.substBounds(t.Bounds)}
	case *syntax.ImplTraitType:
		return &syntax.ImplTraitType{Pos: t.Pos, Bounds: e.substBounds(t.Bounds)}
	case *syntax.FnPtrType:
		params := make([]syntax.Type, len(t.Params))
		for i, p := range t.Params {
			params[i] = e.substType(p)
		}
		return &syntax.FnPtrType{
			Pos:          t.Pos,
			ForLifetimes: t.ForLifetimes,
			ForTyPos:     t.ForTyPos,
			Unsafe:       t.Unsafe,
			ABI:          t.ABI,
			ABIPos:       t.ABIPos,
			Params:       params,
			Variadic:     t.Variadic,
			Ret:          e.substType(t.Ret),
		}
	}
	return t
}

func (e *implBoundEnv) substPath(p *syntax.Path) *syntax.Path {
	if p == nil {
		return nil
	}
	np := &syntax.Path{Pos: p.Pos, Global: p.Global}
	if p.QSelf != nil {
		np.QSelf = e.substType(p.QSelf)
		np.QTrait = e.substPath(p.QTrait)
	} else if len(p.Segments) > 1 && p.Segments[0].Args == nil {
		// Projection like `T::Item` or `Self::Item` where head is substituted.
		if rep, ok := e.tySubst[p.Segments[0].Name]; ok {
			if pt, ok := unparenType(rep).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil &&
				len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil {
				segs := make([]syntax.PathSegment, len(p.Segments))
				copy(segs, p.Segments)
				segs[0].Name = pt.Path.Segments[0].Name
				for i := 1; i < len(segs); i++ {
					segs[i].Args = e.substGenericArgs(segs[i].Args)
				}
				np.Segments = segs
				return np
			}
			np.QSelf = rep
			segs := make([]syntax.PathSegment, len(p.Segments)-1)
			for i := 1; i < len(p.Segments); i++ {
				segs[i-1] = p.Segments[i]
				segs[i-1].Args = e.substGenericArgs(segs[i-1].Args)
			}
			np.Segments = segs
			return np
		}
	}
	segs := make([]syntax.PathSegment, len(p.Segments))
	for i, s := range p.Segments {
		segs[i] = s
		segs[i].Args = e.substGenericArgs(s.Args)
	}
	np.Segments = segs
	return np
}

func (e *implBoundEnv) substGenericArgs(a *syntax.GenericArgs) *syntax.GenericArgs {
	if a == nil {
		return nil
	}
	na := &syntax.GenericArgs{Paren: a.Paren, Output: e.substType(a.Output)}
	if len(a.Inputs) > 0 {
		na.Inputs = make([]syntax.Type, len(a.Inputs))
		for i, in := range a.Inputs {
			na.Inputs[i] = e.substType(in)
		}
	}
	na.Args = make([]syntax.GenericArg, len(a.Args))
	for i, g := range a.Args {
		ng := g
		if g.Lifetime != "" && g.Lifetime != "'_" {
			if s, ok := e.ltSubst[g.Lifetime]; ok {
				ng.Lifetime = s
			}
		}
		if g.Type != nil {
			ng.Type = e.substType(g.Type)
		}
		na.Args[i] = ng
	}
	return na
}

func (e *implBoundEnv) substBounds(bs []syntax.Bound) []syntax.Bound {
	out := make([]syntax.Bound, len(bs))
	for i, b := range bs {
		nb := b
		if b.Lifetime != "" && b.Lifetime != "'_" {
			if s, ok := e.ltSubst[b.Lifetime]; ok {
				nb.Lifetime = s
			}
		}
		if b.Trait != nil {
			nb.Trait = e.substPath(b.Trait)
		}
		out[i] = nb
	}
	return out
}

// bareTyParam returns the type parameter name if t (unwrapping parens and
// substituting `Self`) is a bare type parameter in e.allTyParams.
func (e *implBoundEnv) bareTyParam(t syntax.Type) string {
	t = unparenType(t)
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
		return ""
	}
	name := pt.Path.Segments[0].Name
	if name == "Self" {
		if e.it.SelfTy == t {
			return ""
		}
		return e.bareTyParam(e.it.SelfTy)
	}
	if e.allTyParams[name] {
		return name
	}
	return ""
}

// asProjection extracts `<P as Tr>::Assoc` or `P::Assoc` where P is a bare
// type parameter in scope. Returns the key and the resolved trait (if written).
func (e *implBoundEnv) asProjection(t syntax.Type) (projKey, *TraitDef, bool) {
	t = unparenType(t)
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil {
		return projKey{}, nil, false
	}
	p := pt.Path
	if p.QSelf != nil && len(p.Segments) > 0 {
		param := e.bareTyParam(p.QSelf)
		if param == "" {
			return projKey{}, nil, false
		}
		assoc := p.Segments[len(p.Segments)-1].Name
		var trDef *TraitDef
		if p.QTrait != nil {
			e.ck.quiet(func() { trDef, _ = e.ck.in.resolvePathIn(p.QTrait, nsType, e.ck.mod, nil).(*TraitDef) })
		}
		return projKey{param: param, assoc: assoc}, trDef, true
	}
	if p.QSelf == nil && len(p.Segments) == 2 && p.Segments[0].Args == nil && p.Segments[1].Args == nil {
		param := p.Segments[0].Name
		if param == "Self" {
			param = e.bareTyParam(e.it.SelfTy)
		}
		if e.allTyParams[param] {
			return projKey{param: param, assoc: p.Segments[1].Name}, nil, true
		}
	}
	return projKey{}, nil, false
}

func (e *implBoundEnv) addLtOutlives(a, b string) {
	if a == "" || b == "" || !e.allLtParams[a] || !e.allLtParams[b] {
		return
	}
	if e.ltOutlives[a] == nil {
		e.ltOutlives[a] = map[string]bool{}
	}
	e.ltOutlives[a][b] = true
}

func (e *implBoundEnv) addTyOutlives(param, lt string) {
	if param == "" || lt == "" || !e.allTyParams[param] || !e.allLtParams[lt] {
		return
	}
	if e.tyOutlives[param] == nil {
		e.tyOutlives[param] = map[string]bool{}
	}
	e.tyOutlives[param][lt] = true
}

func (e *implBoundEnv) addProjOutlives(pk projKey, lt string) {
	if pk.param == "" || lt == "" || !e.allLtParams[lt] {
		return
	}
	if e.projOutlives[pk] == nil {
		e.projOutlives[pk] = map[string]bool{}
	}
	e.projOutlives[pk][lt] = true
}

// collectGenericsBounds adds all bounds from g (resolved in mod, substituted
// from trait namespace when subst is true) into the available environment.
func (e *implBoundEnv) collectGenericsBounds(g *syntax.Generics, mod *Module, subst bool) {
	for _, p := range g.Params {
		switch p.Kind {
		case syntax.LifetimeParam:
			lt := p.Name
			if subst {
				lt = e.substLt(lt)
			}
			for _, b := range p.Bounds {
				if b.Lifetime != "" {
					blt := b.Lifetime
					if subst {
						blt = e.substLt(blt)
					}
					e.addLtOutlives(lt, blt)
				}
			}
		case syntax.TypeParam:
			var ty syntax.Type = &syntax.PathType{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: p.Name}}}}
			if subst {
				ty = e.substType(ty)
			}
			e.addBoundsOnType(ty, p.Bounds, mod, subst)
		}
	}
	for _, w := range g.Where {
		if w.Lifetime != "" {
			lt := w.Lifetime
			if subst {
				lt = e.substLt(lt)
			}
			for _, b := range w.Bounds {
				if b.Lifetime != "" {
					blt := b.Lifetime
					if subst {
						blt = e.substLt(blt)
					}
					e.addLtOutlives(lt, blt)
				}
			}
		}
		if w.Type != nil {
			ty := w.Type
			if subst {
				ty = e.substType(ty)
			}
			e.addBoundsOnType(ty, w.Bounds, mod, subst)
		}
	}
}

func (e *implBoundEnv) addBoundsOnType(ty syntax.Type, bs []syntax.Bound, mod *Module, subst bool) {
	if p := e.bareTyParam(ty); p != "" {
		e.addBoundsOnParam(p, bs, mod, subst)
		return
	}
	// For composite types or projections, still record lifetime outlives bounds
	// (e.g., `Self: 'a` where `Self = &'x I` implies `'x: 'a` and `I: 'a`).
	for _, b := range bs {
		if b.Lifetime != "" {
			lt := b.Lifetime
			if subst {
				lt = e.substLt(lt)
			}
			if lt != "" {
				e.addCompositeOutlives(ty, lt)
			}
		}
	}
}

// addCompositeOutlives records everything implied by `ty: lt` (where ty is
// already in the impl item's namespace).
func (e *implBoundEnv) addCompositeOutlives(ty syntax.Type, lt string) {
	e.addCompositeOutlivesBound(ty, lt, nil)
}

func (e *implBoundEnv) addCompositeOutlivesBound(ty syntax.Type, lt string, bound map[string]bool) {
	if ty == nil || lt == "" {
		return
	}
	if pk, _, ok := e.asProjection(ty); ok {
		e.addProjOutlives(pk, lt)
		return
	}
	if p := e.bareTyParam(ty); p != "" {
		e.addTyOutlives(p, lt)
		return
	}
	switch t := unparenType(ty).(type) {
	case *syntax.RefType:
		if t.Lifetime != "" && t.Lifetime != "'_" && !bound[t.Lifetime] {
			e.addLtOutlives(t.Lifetime, lt)
		}
		e.addCompositeOutlivesBound(t.Elem, lt, bound)
	case *syntax.PtrType:
		e.addCompositeOutlivesBound(t.Elem, lt, bound)
	case *syntax.SliceType:
		e.addCompositeOutlivesBound(t.Elem, lt, bound)
	case *syntax.ArrayType:
		e.addCompositeOutlivesBound(t.Elem, lt, bound)
	case *syntax.TupleType:
		for _, el := range t.Elems {
			e.addCompositeOutlivesBound(el, lt, bound)
		}
	case *syntax.PathType:
		if t.Path == nil || t.Path.QSelf != nil {
			return
		}
		// Only walk direct generic args of a nominal type (not a projection).
		if len(t.Path.Segments) == 2 && e.allTyParams[t.Path.Segments[0].Name] {
			return
		}
		for _, s := range t.Path.Segments {
			if s.Args == nil {
				continue
			}
			for _, a := range s.Args.Args {
				if a.Lifetime != "" && a.Lifetime != "'_" && !bound[a.Lifetime] {
					e.addLtOutlives(a.Lifetime, lt)
				}
				if a.Type != nil {
					e.addCompositeOutlivesBound(a.Type, lt, bound)
				}
			}
		}
	case *syntax.FnPtrType:
		nb := map[string]bool{}
		for k := range bound {
			nb[k] = true
		}
		for _, fl := range t.ForLifetimes {
			nb[fl] = true
		}
		for _, p := range t.Params {
			e.addCompositeOutlivesBound(p, lt, nb)
		}
		e.addCompositeOutlivesBound(t.Ret, lt, nb)
	case *syntax.DynTraitType:
		e.addBoundsCompositeOutlives(t.Bounds, lt, bound)
	case *syntax.ImplTraitType:
		e.addBoundsCompositeOutlives(t.Bounds, lt, bound)
	case *syntax.MacroType:
		e.opaqueAllLt = true
	}
}

func (e *implBoundEnv) addBoundsCompositeOutlives(bs []syntax.Bound, lt string, bound map[string]bool) {
	for _, b := range bs {
		if b.Lifetime != "" && b.Lifetime != "'_" && !bound[b.Lifetime] {
			e.addLtOutlives(b.Lifetime, lt)
		}
		if b.Trait != nil {
			for _, s := range b.Trait.Segments {
				if s.Args == nil {
					continue
				}
				for _, a := range s.Args.Args {
					if a.Lifetime != "" && a.Lifetime != "'_" && !bound[a.Lifetime] {
						e.addLtOutlives(a.Lifetime, lt)
					}
					if a.Type != nil {
						e.addCompositeOutlivesBound(a.Type, lt, bound)
					}
				}
			}
		}
	}
}

func (e *implBoundEnv) addBoundsOnParam(param string, bs []syntax.Bound, mod *Module, subst bool) {
	for _, b := range bs {
		if b.Maybe {
			continue
		}
		if b.Lifetime != "" {
			lt := b.Lifetime
			if subst {
				lt = e.substLt(lt)
			}
			e.addTyOutlives(param, lt)
			continue
		}
		if b.Trait == nil {
			continue
		}
		var trDef *TraitDef
		e.ck.quiet(func() { trDef, _ = e.ck.in.resolvePathIn(b.Trait, nsType, mod, nil).(*TraitDef) })
		if trDef == nil {
			e.opaqueUserTrait[param] = true
			e.opaqueStdTrait[param] = true
			e.opaqueLt[param] = true
			continue
		}
		tp := b.Trait
		if subst {
			tp = e.substPath(tp)
		}
		e.addKnownTraitDef(param, trDef, tp, mod, false)
	}
}

func (e *implBoundEnv) addKnownTraitDef(param string, trDef *TraitDef, tp *syntax.Path, mod *Module, anyArgs bool) {
	entry := knownTraitEntry{tr: trDef, anyArgs: anyArgs}
	if trDef.Mod != nil && trDef.Mod.Crate == e.ck.in.g.std {
		entry.stdName = trDef.Name
		if trDef.Name == "Sized" {
			e.knownSized[param] = true
		}
	}
	if !anyArgs && tp != nil && len(tp.Segments) > 0 {
		if args := tp.Segments[len(tp.Segments)-1].Args; args != nil && !args.Paren {
			for _, a := range args.Args {
				if a.Type != nil && a.AssocName == "" {
					entry.hasArgs = true
					entry.args = append(entry.args, e.normArg(a.Type, mod))
				}
			}
		}
	}
	e.knownTraits[param] = append(e.knownTraits[param], entry)
	e.expandSupertraits(param, trDef, tp, map[*TraitDef]bool{trDef: true})
}

func (e *implBoundEnv) expandSupertraits(param string, trDef *TraitDef, tp *syntax.Path, seen map[*TraitDef]bool) {
	if trDef.Mod == nil {
		e.opaqueUserTrait[param] = true
		e.opaqueStdTrait[param] = true
		e.opaqueLt[param] = true
		return
	}
	if trDef.Mod.Crate == e.ck.in.g.std {
		supers, ok := closedStdSupers[trDef.Name]
		if !ok {
			// Unknown std trait: could imply other std traits or 'static (e.g. Any),
			// but never a user trait of the main crate.
			e.opaqueStdTrait[param] = true
			e.opaqueLt[param] = true
			return
		}
		for _, sn := range supers {
			e.knownTraits[param] = append(e.knownTraits[param], knownTraitEntry{stdName: sn, anyArgs: true})
			if sn == "Sized" {
				e.knownSized[param] = true
			}
		}
		return
	}
	if trDef.Mod.Crate != e.ck.in.g.main || trDef.Item == nil {
		e.opaqueUserTrait[param] = true
		e.opaqueStdTrait[param] = true
		e.opaqueLt[param] = true
		return
	}
	// Map trDef's lifetime params to lifetimes written on tp (for `trait T<'a>: 'a`).
	trLtMap := map[string]string{"'static": "'static"}
	if tp != nil && len(tp.Segments) > 0 {
		if args := tp.Segments[len(tp.Segments)-1].Args; args != nil && !args.Paren {
			var lts []string
			for _, a := range args.Args {
				if a.Lifetime != "" {
					lts = append(lts, a.Lifetime)
				}
			}
			li := 0
			for _, gp := range trDef.Item.Generics.Params {
				if gp.Kind == syntax.LifetimeParam {
					if li < len(lts) && lts[li] != "'_" {
						trLtMap[gp.Name] = lts[li]
					}
					li++
				}
			}
		}
	}
	processBounds := func(bs []syntax.Bound) {
		for _, sb := range bs {
			if sb.Maybe {
				continue
			}
			if sb.Lifetime != "" {
				if mapped, ok := trLtMap[sb.Lifetime]; ok && e.allLtParams[mapped] {
					e.addTyOutlives(param, mapped)
				} else {
					e.opaqueLt[param] = true
				}
				continue
			}
			if sb.Trait == nil {
				continue
			}
			var sup *TraitDef
			e.ck.quiet(func() { sup, _ = e.ck.in.resolvePathIn(sb.Trait, nsType, trDef.Mod, nil).(*TraitDef) })
			if sup == nil {
				e.opaqueUserTrait[param] = true
				e.opaqueStdTrait[param] = true
				e.opaqueLt[param] = true
				continue
			}
			if seen[sup] {
				continue
			}
			seen[sup] = true
			entry := knownTraitEntry{tr: sup, anyArgs: true}
			if sup.Mod != nil && sup.Mod.Crate == e.ck.in.g.std {
				entry.stdName = sup.Name
				if sup.Name == "Sized" {
					e.knownSized[param] = true
				}
			}
			e.knownTraits[param] = append(e.knownTraits[param], entry)
			e.expandSupertraits(param, sup, nil, seen)
		}
	}
	processBounds(trDef.Item.Supertraits)
	for _, w := range trDef.Item.Generics.Where {
		if pt, ok := unparenType(w.Type).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil &&
			len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" {
			processBounds(w.Bounds)
		}
	}
}

func (e *implBoundEnv) normArg(t syntax.Type, mod *Module) normBoundArg {
	if p := e.bareTyParam(t); p != "" {
		return normBoundArg{known: true, param: p}
	}
	var resolved *Ty
	e.ck.quiet(func() { resolved = e.ck.resolve(t) })
	if !concreteTy(resolved, 0) && mod != nil && mod != e.ck.mod {
		e.ck.quiet(func() { resolved = e.ck.in.resolveTyIn(t, mod, nil, nil) })
	}
	if concreteTy(resolved, 0) {
		return normBoundArg{known: true, ty: resolved}
	}
	return normBoundArg{}
}

// collectWF extracts well-formedness implied outlives from a type in the impl
// item's namespace (`&'a T` => `T: 'a`, `&'a &'b U` => `'b: 'a`, nominal types).
func (e *implBoundEnv) collectWF(t syntax.Type, mod *Module) {
	if t == nil {
		return
	}
	switch t := unparenType(t).(type) {
	case *syntax.RefType:
		if t.Lifetime != "" && t.Lifetime != "'_" && e.allLtParams[t.Lifetime] {
			e.collectRefWF(t.Lifetime, t.Elem, mod)
		}
		e.collectWF(t.Elem, mod)
	case *syntax.PtrType:
		e.collectWF(t.Elem, mod)
	case *syntax.SliceType:
		e.collectWF(t.Elem, mod)
	case *syntax.ArrayType:
		e.collectWF(t.Elem, mod)
	case *syntax.TupleType:
		for _, el := range t.Elems {
			e.collectWF(el, mod)
		}
	case *syntax.PathType:
		if t.Path == nil {
			return
		}
		if t.Path.QSelf != nil {
			e.collectWF(t.Path.QSelf, mod)
		}
		var lts []string
		var tys []syntax.Type
		for _, s := range t.Path.Segments {
			if s.Args == nil {
				continue
			}
			for _, a := range s.Args.Args {
				if a.Lifetime != "" && a.Lifetime != "'_" && e.allLtParams[a.Lifetime] {
					lts = append(lts, a.Lifetime)
				}
				if a.Type != nil {
					tys = append(tys, a.Type)
					e.collectWF(a.Type, mod)
				}
			}
		}
		if len(lts) > 0 && (len(lts) >= 2 || len(tys) > 0) && t.Path.QSelf == nil {
			// Check if this nominal type's definition may impose outlives
			// relationships among its arguments.
			if e.nominalMayRelate(t.Path, mod) {
				for _, outer := range lts {
					for _, inner := range lts {
						if inner != outer {
							e.addLtOutlives(inner, outer)
						}
					}
					for _, tyArg := range tys {
						e.addCompositeOutlives(tyArg, outer)
					}
				}
			}
		}
	case *syntax.DynTraitType:
		e.collectBoundsWF(t.Bounds, mod)
	case *syntax.ImplTraitType:
		e.collectBoundsWF(t.Bounds, mod)
	case *syntax.FnPtrType:
		for _, p := range t.Params {
			e.collectWF(p, mod)
		}
		e.collectWF(t.Ret, mod)
	case *syntax.MacroType:
		e.opaqueAllLt = true
	}
}

func (e *implBoundEnv) collectBoundsWF(bs []syntax.Bound, mod *Module) {
	var lts []string
	var tys []syntax.Type
	for _, b := range bs {
		if b.Lifetime != "" && b.Lifetime != "'_" && e.allLtParams[b.Lifetime] {
			lts = append(lts, b.Lifetime)
		}
		if b.Trait != nil {
			for _, s := range b.Trait.Segments {
				if s.Args == nil {
					continue
				}
				for _, a := range s.Args.Args {
					if a.Lifetime != "" && a.Lifetime != "'_" && e.allLtParams[a.Lifetime] {
						lts = append(lts, a.Lifetime)
					}
					if a.Type != nil {
						tys = append(tys, a.Type)
						e.collectWF(a.Type, mod)
					}
				}
			}
		}
	}
	if len(lts) > 0 && (len(lts) >= 2 || len(tys) > 0) {
		for _, lt := range lts {
			for _, tyArg := range tys {
				e.addCompositeOutlives(tyArg, lt)
			}
		}
	}
}

func (e *implBoundEnv) collectRefWF(lt string, elem syntax.Type, _ *Module) {
	e.addCompositeOutlives(elem, lt)
}

// nominalMayRelate reports whether path's nominal type definition might imply
// outlives relations between its lifetime and type arguments. A resolved user
// struct/enum with no lifetime bounds and no `&'lt T` field relating its own
// parameters does not; everything else conservatively may.
func (e *implBoundEnv) nominalMayRelate(p *syntax.Path, mod *Module) bool {
	var ent any
	e.ck.quiet(func() { ent = e.ck.in.resolvePathIn(p, nsType, mod, nil) })
	if ent == nil && mod != e.ck.mod {
		e.ck.quiet(func() { ent = e.ck.in.resolvePathIn(p, nsType, e.ck.mod, nil) })
	}
	td, ok := ent.(*TypeDef)
	if !ok || td.Mod == nil || td.Mod.Crate != e.ck.in.g.main || td.Item == nil {
		return true
	}
	var gen *syntax.Generics
	var fields []syntax.Type
	switch it := td.Item.(type) {
	case *syntax.StructItem:
		gen = &it.Generics
		for _, f := range it.Fields {
			fields = append(fields, f.Type)
		}
	case *syntax.EnumItem:
		gen = &it.Generics
		for _, v := range it.Variants {
			for _, f := range v.Fields {
				fields = append(fields, f.Type)
			}
		}
	default:
		return true
	}
	// Any explicit lifetime/outlives bound on the type definition may relate params.
	for _, gp := range gen.Params {
		for _, b := range gp.Bounds {
			if b.Lifetime != "" {
				return true
			}
		}
	}
	for _, w := range gen.Where {
		if w.Lifetime != "" {
			return true
		}
		for _, b := range w.Bounds {
			if b.Lifetime != "" {
				return true
			}
		}
	}
	// If the struct/enum has only 1 lifetime param and 0 type params (e.g.
	// `struct Inv<'a>`), it cannot relate two distinct parameters.
	if ltParamCount(gen) <= 1 && typeParamCount(gen) == 0 {
		return false
	}
	// Any field with a reference or nested generic could impose outlives.
	return len(fields) > 0
}

// closeOutlives computes reflexive and transitive closure of outlives relations.
func (e *implBoundEnv) closeOutlives() {
	for lt := range e.allLtParams {
		e.addLtOutlives(lt, lt)
		e.addLtOutlives("'static", lt)
	}
	// Floyd-Warshall over the small set of lifetimes in scope.
	var lts []string
	for lt := range e.allLtParams {
		lts = append(lts, lt)
	}
	for _, k := range lts {
		for _, i := range lts {
			if !e.ltOutlives[i][k] {
				continue
			}
			for _, j := range lts {
				if e.ltOutlives[k][j] {
					e.addLtOutlives(i, j)
				}
			}
		}
	}
	// Close tyOutlives against ltOutlives.
	for p, ls := range e.tyOutlives {
		var cur []string
		for a := range ls {
			cur = append(cur, a)
		}
		for _, a := range cur {
			for b := range e.ltOutlives[a] {
				e.addTyOutlives(p, b)
			}
		}
	}
	// Close projOutlives against ltOutlives.
	for pk, ls := range e.projOutlives {
		var cur []string
		for a := range ls {
			cur = append(cur, a)
		}
		for _, a := range cur {
			for b := range e.ltOutlives[a] {
				e.addProjOutlives(pk, b)
			}
		}
	}
}

func (e *implBoundEnv) checkItemGenerics(implGen, traitGen *syntax.Generics) {
	// 1. Implicit Sized on impl item type parameters where trait wrote `?Sized`.
	var implTys []syntax.GenericParam
	for _, p := range implGen.Params {
		if p.Kind == syntax.TypeParam {
			implTys = append(implTys, p)
		}
	}
	var traitTys []syntax.GenericParam
	for _, p := range traitGen.Params {
		if p.Kind == syntax.TypeParam {
			traitTys = append(traitTys, p)
		}
	}
	for i, ip := range implTys {
		if i >= len(traitTys) {
			break
		}
		if !e.knownSized[ip.Name] && !e.opaqueUserTrait[ip.Name] && !e.opaqueStdTrait[ip.Name] &&
			!hasMaybeSized(implGen, ip.Name) && ip.Pos.Line > 0 {
			e.ck.errorf(ip.Pos, "E0276", "impl has stricter requirements than trait: impl has extra requirement `%s: Sized`", ip.Name)
		}
	}

	// 2. Inline bounds on impl item's generic parameters.
	for _, p := range implGen.Params {
		switch p.Kind {
		case syntax.LifetimeParam:
			for _, b := range p.Bounds {
				if b.Lifetime != "" {
					e.checkLtOutlives(p.Name, b.Lifetime, b.LtPos)
				}
			}
		case syntax.TypeParam:
			for _, b := range p.Bounds {
				e.checkParamBound(p.Name, b)
			}
		}
	}

	// 3. Where predicates on the impl item.
	for _, w := range implGen.Where {
		if len(w.ForLifetimes) > 0 {
			continue
		}
		if w.Lifetime != "" {
			for _, b := range w.Bounds {
				if b.Lifetime != "" {
					e.checkLtOutlives(w.Lifetime, b.Lifetime, b.LtPos)
				}
			}
		}
		if w.Type != nil {
			if p := e.bareTyParam(w.Type); p != "" {
				for _, b := range w.Bounds {
					e.checkParamBound(p, b)
				}
			} else if pk, trDef, ok := e.asProjection(w.Type); ok {
				for _, b := range w.Bounds {
					if b.Lifetime != "" && !b.Maybe && !b.Const && !b.Async {
						e.checkProjOutlives(pk, trDef, b.Lifetime, b.LtPos)
					}
				}
			}
		}
	}
}

func (e *implBoundEnv) checkParamBound(param string, b syntax.Bound) {
	if b.Maybe || b.Const || b.Async || len(b.ForLifetimes) > 0 {
		return
	}
	if b.Lifetime != "" {
		e.checkTyOutlives(param, b.Lifetime, b.LtPos)
		return
	}
	if b.Trait != nil {
		e.checkTraitBound(param, b.Trait)
	}
}

func (e *implBoundEnv) checkLtOutlives(a, b string, pos syntax.Pos) {
	if e.opaqueAllLt || pos.Line == 0 || !e.allLtParams[a] || !e.allLtParams[b] {
		return
	}
	// On a method, adding a bound mentioning a late-bound method lifetime is E0195.
	if e.isMethod {
		if e.itemLtParams[a] && !e.earlyItemLt[a] {
			return
		}
		if e.itemLtParams[b] && !e.earlyItemLt[b] {
			return
		}
	}
	if e.ltOutlives[a][b] {
		return
	}
	e.ck.errorf(pos, "E0276", "impl has stricter requirements than trait: impl has extra requirement `%s: %s`", a, b)
}

func (e *implBoundEnv) checkTyOutlives(param, lt string, pos syntax.Pos) {
	if e.opaqueAllLt || e.opaqueLt[param] || pos.Line == 0 || !e.allLtParams[lt] {
		return
	}
	if e.isMethod && e.itemLtParams[lt] && !e.earlyItemLt[lt] {
		return
	}
	if e.tyOutlives[param][lt] {
		return
	}
	e.ck.errorf(pos, "E0276", "impl has stricter requirements than trait: impl has extra requirement `%s: %s`", param, lt)
}

func (e *implBoundEnv) checkProjOutlives(pk projKey, trDef *TraitDef, lt string, pos syntax.Pos) {
	if e.opaqueAllLt || e.opaqueLt[pk.param] || pos.Line == 0 || !e.allLtParams[lt] {
		return
	}
	if e.isMethod && e.itemLtParams[lt] && !e.earlyItemLt[lt] {
		return
	}
	// If `P: lt` holds, then `<P as Tr>::Assoc: lt` holds automatically.
	if e.tyOutlives[pk.param][lt] || e.projOutlives[pk][lt] {
		return
	}
	// Check if the trait's associated type declaration itself has a lifetime or
	// opaque bound that could imply `lt` (e.g. `type Assoc: 'static`).
	if trDef == nil || trDef.Mod == nil || trDef.Mod.Crate != e.ck.in.g.main || trDef.Item == nil {
		return
	}
	for _, sub := range trDef.Item.Items {
		ta, ok := sub.(*syntax.TypeAliasItem)
		if !ok || ta.Name != pk.assoc {
			continue
		}
		if e.assocBoundsMayImplyLt(ta.Bounds, trDef.Mod) {
			return
		}
		// Also check `where Self::Assoc: ...` in trDef.
		for _, w := range trDef.Item.Generics.Where {
			if w.Type != nil && e.assocBoundsMayImplyLt(w.Bounds, trDef.Mod) {
				if pt, ok := unparenType(w.Type).(*syntax.PathType); ok && pt.Path != nil &&
					len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Name == "Self" && pt.Path.Segments[1].Name == pk.assoc {
					return
				}
			}
		}
		break
	}
	e.ck.errorf(pos, "E0276", "impl has stricter requirements than trait: impl has extra requirement `<%s as %s>::%s: %s`", pk.param, trDef.Name, pk.assoc, lt)
}

func (e *implBoundEnv) assocBoundsMayImplyLt(bs []syntax.Bound, mod *Module) bool {
	for _, b := range bs {
		if b.Maybe {
			continue
		}
		if b.Lifetime != "" {
			return true
		}
		if b.Trait != nil {
			var td *TraitDef
			e.ck.quiet(func() { td, _ = e.ck.in.resolvePathIn(b.Trait, nsType, mod, nil).(*TraitDef) })
			if td == nil || td.Mod == nil {
				return true
			}
			if td.Mod.Crate == e.ck.in.g.std {
				if _, ok := closedStdSupers[td.Name]; !ok {
					return true
				}
			} else if td.Mod.Crate != e.ck.in.g.main {
				return true
			} else if td.Item != nil {
				for _, sb := range td.Item.Supertraits {
					if sb.Lifetime != "" {
						return true
					}
				}
			}
		}
	}
	return false
}

func (e *implBoundEnv) checkTraitBound(param string, tp *syntax.Path) {
	if tp.Pos.Line == 0 {
		return
	}
	var target *TraitDef
	e.ck.quiet(func() { target, _ = e.ck.in.resolvePathIn(tp, nsType, e.ck.mod, nil).(*TraitDef) })
	if target == nil || target.Mod == nil {
		return
	}

	isUser := target.Mod.Crate == e.ck.in.g.main
	isStd := target.Mod.Crate == e.ck.in.g.std

	if isStd && target.Name == "Sized" {
		if e.knownSized[param] || e.opaqueUserTrait[param] || e.opaqueStdTrait[param] {
			return
		}
		e.ck.errorf(tp.Pos, "E0276", "impl has stricter requirements than trait: impl has extra requirement `%s: Sized`", param)
		return
	}

	if isUser {
		if e.opaqueUserTrait[param] {
			return
		}
		// Never judge a user trait that has a blanket impl or is an auto trait.
		if target.Item != nil && target.Item.Auto {
			return
		}
		for _, bi := range e.ck.in.g.blanketImpls {
			if bi.Trait == target {
				return
			}
		}
	} else if isStd {
		if !judgeableStdTarget[target.Name] || e.opaqueUserTrait[param] || e.opaqueStdTrait[param] {
			return
		}
	} else {
		return
	}

	// Extract explicit type arguments written on the target bound (ignoring
	// associated type constraints, which are E0271 if the base trait matches).
	var targetArgs []normBoundArg
	hasTargetArgs := false
	if len(tp.Segments) > 0 {
		if args := tp.Segments[len(tp.Segments)-1].Args; args != nil && !args.Paren {
			for _, a := range args.Args {
				if a.Type != nil && a.AssocName == "" {
					hasTargetArgs = true
					targetArgs = append(targetArgs, e.normArg(a.Type, e.ck.mod))
				}
			}
		}
	}

	// Check whether any known trait bound on `param` matches `target`.
	for _, k := range e.knownTraits[param] {
		same := (isUser && k.tr == target) || (isStd && k.stdName == target.Name)
		if !same {
			continue
		}
		// If either side has no explicit type args, or reached via supertrait,
		// conservatively consider it satisfied.
		if k.anyArgs || !hasTargetArgs || !k.hasArgs || len(k.args) != len(targetArgs) {
			return
		}
		if !e.boundArgsDiffer(k.args, targetArgs) {
			return
		}
	}

	e.ck.errorf(tp.Pos, "E0276", "impl has stricter requirements than trait: impl has extra requirement `%s: %s`", param, target.Name)
}

func (e *implBoundEnv) boundArgsDiffer(a, b []normBoundArg) bool {
	for i := range a {
		if !a[i].known || !b[i].known {
			continue
		}
		switch {
		case a[i].param != "" && b[i].param != "":
			if a[i].param != b[i].param {
				return true
			}
		case a[i].ty != nil && b[i].ty != nil:
			if e.ck.mismatch(a[i].ty, b[i].ty) {
				return true
			}
		default:
			// One is a bare type parameter and the other is a concrete type.
			return true
		}
	}
	return false
}
