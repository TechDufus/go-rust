package interp

import (
	"strconv"

	"github.com/TechDufus/go-rust/syntax"
)

// Return-position `impl Trait` lifetime capture check (E0700):
// "hidden type for `impl Trait` captures lifetime that does not appear in bounds".
//
// In editions before 2024, an `impl Trait` return type of a free function or
// inherent method (not a trait method/impl, where RPITIT captures all in-scope
// lifetimes) captures only lifetimes syntactically mentioned in its bounds.
// In all editions, an explicit `use<...>` bound restricts captured lifetimes
// to those listed in `use<...>`.

type rpitVal struct {
	cov         []string // non-'static lifetimes in covariant positions
	inv         []string // non-'static lifetimes in invariant positions
	refRegion   string   // outer reference region if top-level is `&'r T` / `&'r mut T`
	refElem     *rpitVal // referent value if top-level is `&'r T` / `&'r mut T`
	isStaticRef bool     // true if top-level is `&'static T`
	isRef       bool     // true if top-level is any `&T` / `&mut T`
	fields      map[string]*rpitVal
}

func (v *rpitVal) hasNonStatic() bool {
	return v != nil && (len(v.cov) > 0 || len(v.inv) > 0)
}

type rpitCk struct {
	ck        *checker
	sig       *syntax.FnSig
	fresh     int
	outlives  map[string]map[string]bool
	allLts    map[string]bool
	shadowed  map[string]bool     // parameter names shadowed or reassigned anywhere in body
	vars      map[string]*rpitVal // unshadowed parameters (plus simple local aliases)
	selfTy    *rpitVal
	elided    string // single elided input lifetime, if unambiguous
	ambigEl   bool   // true if elided input lifetime is ambiguous (0 or 2+)
	variances map[varKey]variance
	rc        *regionCk // helper for adtVariance
}

func (ck *checker) rpitCaptureCheck(sig *syntax.FnSig, body *syntax.BlockExpr) {
	if body == nil || sig.Ret == nil {
		return
	}
	// Collect top-level `impl Trait` or tuple-element `impl Trait` slots.
	type slot struct {
		it     *syntax.ImplTraitType
		tupIdx int // -1 for top-level return type, >= 0 for tuple element
	}
	var slots []slot
	switch r := unparenType(sig.Ret).(type) {
	case *syntax.ImplTraitType:
		slots = append(slots, slot{it: r, tupIdx: -1})
	case *syntax.TupleType:
		for i, el := range r.Elems {
			if it, ok := unparenType(el).(*syntax.ImplTraitType); ok {
				slots = append(slots, slot{it: it, tupIdx: i})
			}
		}
	default:
		return
	}
	if len(slots) == 0 {
		return
	}

	// Quick filter: if none of the slots can possibly be judged (e.g. edition 2024
	// or trait impl with no `use<...>`), return early.
	anyJudge := false
	for _, s := range slots {
		if hasUseBound(s.it) || (ck.in.g.edition < syntax.Edition2024 && ck.scopeTrait == nil) {
			anyJudge = true
			break
		}
	}
	if !anyJudge {
		return
	}

	p := &rpitCk{
		ck:        ck,
		sig:       sig,
		outlives:  map[string]map[string]bool{},
		allLts:    map[string]bool{"'static": true},
		shadowed:  map[string]bool{},
		vars:      map[string]*rpitVal{},
		variances: map[varKey]variance{},
		rc:        &regionCk{ck: ck, anon: map[string]bool{}, outlives: map[[2]string]bool{}, vars: map[string]*rty{}},
	}
	for _, g := range ck.genericDecls {
		p.collectDeclaredOutlives(g)
	}

	// Model impl Self type and function parameters.
	if ck.implSelf != nil {
		p.selfTy = p.typeVal(ck.implSelf, nil, false, 0)
	}
	var inputLts []string
	var selfRefLt string
	if sp := sig.SelfParam; sp != nil {
		var sv *rpitVal
		switch {
		case sp.Type != nil:
			sv = p.typeVal(sp.Type, p.selfTy, false, 0)
			selfRefLt = p.extractSelfRefLt(sp.Type, sv)
		case sp.Ref:
			lt := p.lt(sp.Lifetime)
			selfRefLt = lt
			sv = p.makeRefVal(lt, sp.Mut, p.selfTy)
		default:
			sv = p.selfTy
		}
		if sv != nil {
			p.vars["self"] = sv
			inputLts = append(inputLts, sv.allRegions()...)
		}
	}
	for _, prm := range sig.Params {
		v := p.typeVal(prm.Type, p.selfTy, false, 0)
		if v != nil {
			inputLts = append(inputLts, v.allRegions()...)
			if ip, ok := prm.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil {
				p.vars[ip.Name] = v
			}
		}
	}

	// Determine unambiguous elided lifetime for `+'_` or `use<'_>`.
	switch {
	case selfRefLt != "" && selfRefLt != "'static":
		p.elided = selfRefLt
	case len(inputLts) == 1:
		p.elided = inputLts[0]
	default:
		p.ambigEl = true
	}

	p.closeOutlives()
	// Strip any lifetime known to outlive 'static from all tracked parameters.
	for name, v := range p.vars {
		p.vars[name] = p.stripStatic(v)
	}

	// Find any parameter names shadowed or reassigned in body.
	p.findShadowed(body)
	for name := range p.shadowed {
		delete(p.vars, name)
	}
	if len(p.vars) == 0 {
		// Still allow PhantomData::<&'a T> when there are named lifetime params.
		hasNamedLt := false
		for lt := range p.allLts {
			if lt != "'static" && !p.isStaticLt(lt) {
				hasNamedLt = true
				break
			}
		}
		if !hasNamedLt {
			return
		}
	}

	for _, s := range slots {
		captured, ok := p.capturedLifetimes(s.it)
		if !ok {
			continue
		}
		p.checkBodyAgainstSlot(body, s.it, s.tupIdx, captured)
	}
}

func hasUseBound(it *syntax.ImplTraitType) bool {
	for _, b := range it.Bounds {
		if b.Lifetime == "use" {
			return true
		}
	}
	return false
}

func (p *rpitCk) newLt() string {
	p.fresh++
	lt := "'#" + strconv.Itoa(p.fresh)
	p.allLts[lt] = true
	return lt
}

func (p *rpitCk) lt(s string) string {
	if s == "" || s == "'_" {
		return p.newLt()
	}
	p.allLts[s] = true
	return s
}

func (p *rpitCk) addOutlives(a, b string) {
	if a == "" || b == "" {
		return
	}
	p.allLts[a] = true
	p.allLts[b] = true
	if p.outlives[a] == nil {
		p.outlives[a] = map[string]bool{}
	}
	p.outlives[a][b] = true
}

func (p *rpitCk) collectDeclaredOutlives(g *syntax.Generics) {
	for _, gp := range g.Params {
		if gp.Kind == syntax.LifetimeParam {
			p.allLts[gp.Name] = true
			for _, b := range gp.Bounds {
				if b.Lifetime != "" && b.Lifetime != "use" {
					p.addOutlives(gp.Name, b.Lifetime)
				}
			}
		}
	}
	for _, w := range g.Where {
		if w.Lifetime != "" {
			for _, b := range w.Bounds {
				if b.Lifetime != "" && b.Lifetime != "use" {
					p.addOutlives(w.Lifetime, b.Lifetime)
				}
			}
		}
	}
}

func (p *rpitCk) closeOutlives() {
	var lts []string
	for lt := range p.allLts {
		lts = append(lts, lt)
		p.addOutlives(lt, lt)
		p.addOutlives("'static", lt)
	}
	for _, k := range lts {
		for _, i := range lts {
			if !p.outlives[i][k] {
				continue
			}
			for _, j := range lts {
				if p.outlives[k][j] {
					p.addOutlives(i, j)
				}
			}
		}
	}
}

func (p *rpitCk) isStaticLt(lt string) bool {
	return lt == "'static" || p.outlives[lt]["'static"]
}

func (p *rpitCk) ltOutlives(a, b string) bool {
	return a == b || a == "'static" || p.outlives[a][b]
}

func (v *rpitVal) allRegions() []string {
	if v == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(lt string) {
		if lt != "" && lt != "'static" && !seen[lt] {
			seen[lt] = true
			out = append(out, lt)
		}
	}
	for _, lt := range v.cov {
		add(lt)
	}
	for _, lt := range v.inv {
		add(lt)
	}
	return out
}

func (p *rpitCk) stripStatic(v *rpitVal) *rpitVal {
	if v == nil {
		return nil
	}
	nv := &rpitVal{
		isRef:       v.isRef,
		isStaticRef: v.isStaticRef,
	}
	if v.refRegion != "" {
		if p.isStaticLt(v.refRegion) {
			nv.isStaticRef = true
		} else {
			nv.refRegion = v.refRegion
		}
	}
	for _, lt := range v.cov {
		if !p.isStaticLt(lt) {
			nv.cov = append(nv.cov, lt)
		}
	}
	for _, lt := range v.inv {
		if !p.isStaticLt(lt) {
			nv.inv = append(nv.inv, lt)
		}
	}
	if v.refElem != nil {
		nv.refElem = p.stripStatic(v.refElem)
	}
	if len(v.fields) > 0 {
		nv.fields = map[string]*rpitVal{}
		for k, fv := range v.fields {
			nv.fields[k] = p.stripStatic(fv)
		}
	}
	return nv
}

func (p *rpitCk) makeRefVal(lt string, mut bool, elem *rpitVal) *rpitVal {
	v := &rpitVal{
		isRef:   true,
		refElem: elem,
	}
	if lt == "'static" {
		v.isStaticRef = true
	} else {
		v.refRegion = lt
		v.cov = append(v.cov, lt)
	}
	if elem != nil {
		// WF: `&'lt Elem` implies every lifetime in Elem outlives `'lt`.
		for _, r := range elem.cov {
			p.addOutlives(r, lt)
			if mut {
				v.inv = append(v.inv, r)
			} else {
				v.cov = append(v.cov, r)
			}
		}
		for _, r := range elem.inv {
			p.addOutlives(r, lt)
			v.inv = append(v.inv, r)
		}
	}
	return v
}

func (p *rpitCk) extractSelfRefLt(t syntax.Type, sv *rpitVal) string {
	if sv != nil && sv.refRegion != "" {
		return sv.refRegion
	}
	// Pin<&Self>, Box<&Self>, etc.
	switch t := unparenType(t).(type) {
	case *syntax.PathType:
		if t.Path != nil && len(t.Path.Segments) > 0 {
			if args := t.Path.Segments[len(t.Path.Segments)-1].Args; args != nil && len(args.Args) == 1 && args.Args[0].Type != nil {
				if rt, ok := unparenType(args.Args[0].Type).(*syntax.RefType); ok && sv != nil && len(sv.cov) > 0 {
					_ = rt
					return sv.cov[0]
				}
			}
		}
	}
	return ""
}

// typeVal models the non-'static lifetimes carried by a signature type t.
func (p *rpitCk) typeVal(t syntax.Type, self *rpitVal, inv bool, depth int) *rpitVal {
	if t == nil || depth > 12 {
		return &rpitVal{}
	}
	addLt := func(v *rpitVal, lt string, isInv bool) {
		if lt == "" || lt == "'static" {
			return
		}
		if isInv || inv {
			v.inv = append(v.inv, lt)
		} else {
			v.cov = append(v.cov, lt)
		}
	}
	merge := func(dst, src *rpitVal, isInv bool) {
		if src == nil {
			return
		}
		for _, r := range src.cov {
			addLt(dst, r, isInv)
		}
		for _, r := range src.inv {
			addLt(dst, r, true)
		}
	}
	switch t := unparenType(t).(type) {
	case *syntax.RefType:
		lt := p.lt(t.Lifetime)
		elem := p.typeVal(t.Elem, self, inv || t.Mut, depth+1)
		v := p.makeRefVal(lt, t.Mut, elem)
		if inv {
			v.inv = append(v.inv, v.cov...)
			v.cov = nil
		}
		return v
	case *syntax.PtrType:
		elem := p.typeVal(t.Elem, self, inv || t.Mut, depth+1)
		v := &rpitVal{}
		merge(v, elem, t.Mut)
		return v
	case *syntax.SliceType:
		return p.typeVal(t.Elem, self, inv, depth+1)
	case *syntax.ArrayType:
		return p.typeVal(t.Elem, self, inv, depth+1)
	case *syntax.TupleType:
		v := &rpitVal{fields: map[string]*rpitVal{}}
		for i, el := range t.Elems {
			ev := p.typeVal(el, self, inv, depth+1)
			v.fields[strconv.Itoa(i)] = ev
			merge(v, ev, false)
		}
		return v
	case *syntax.DynTraitType:
		v := &rpitVal{}
		for _, b := range t.Bounds {
			if b.Lifetime != "" && b.Lifetime != "use" && b.Lifetime != "'static" && b.Lifetime != "'_" {
				addLt(v, b.Lifetime, false)
			}
			if b.Trait != nil {
				p.pathArgsVal(b.Trait, self, v, true, depth+1)
			}
		}
		return v
	case *syntax.PathType:
		if t.Path == nil || t.Path.QSelf != nil {
			return &rpitVal{}
		}
		if len(t.Path.Segments) == 1 && t.Path.Segments[0].Name == "Self" && t.Path.Segments[0].Args == nil {
			if self != nil {
				return self
			}
			return &rpitVal{}
		}
		if len(t.Path.Segments) == 1 && p.ck.isGeneric(t.Path.Segments[0].Name) {
			// A bare type parameter is always captured by RPIT.
			return &rpitVal{}
		}
		var ent any
		p.ck.quiet(func() { ent = p.ck.in.resolvePathIn(t.Path, nsType, p.ck.mod, nil) })
		td, _ := ent.(*TypeDef)

		v := &rpitVal{}
		var writtenLts []string
		var writtenTys []syntax.Type
		for _, s := range t.Path.Segments {
			if s.Args == nil || s.Args.Paren {
				continue
			}
			for _, a := range s.Args.Args {
				if a.Lifetime != "" {
					writtenLts = append(writtenLts, p.lt(a.Lifetime))
				}
				if a.Type != nil {
					writtenTys = append(writtenTys, a.Type)
				}
			}
		}
		// Handle hidden lifetime parameters on user structs/enums (e.g. `src: &Foo`
		// where `struct Foo<'a>(&'a str)`).
		if td != nil && len(writtenLts) == 0 {
			if n := defLifetimeParams(td); n > 0 {
				for i := 0; i < n; i++ {
					writtenLts = append(writtenLts, p.newLt())
				}
			}
		}
		isCell := td != nil && td.Mod != nil && td.Mod.Crate == p.ck.in.g.std &&
			(td.Name == "Cell" || td.Name == "RefCell" || td.Name == "UnsafeCell")

		for i, lt := range writtenLts {
			ltInv := isCell
			if td != nil && td.Mod != nil && td.Mod.Crate == p.ck.in.g.main {
				if p.rc.adtVariance(td, true, i) == vInv {
					ltInv = true
				}
			}
			addLt(v, lt, ltInv)
		}
		for i, tyArg := range writtenTys {
			tyInv := isCell
			if td != nil && td.Mod != nil && td.Mod.Crate == p.ck.in.g.main {
				if p.rc.adtVariance(td, false, i) == vInv {
					tyInv = true
				}
			}
			av := p.typeVal(tyArg, self, inv || tyInv, depth+1)
			merge(v, av, tyInv)
		}
		// Populate struct field values so `self.0` / `self.x` knows each field's lifetimes.
		if td != nil && td.Mod != nil && td.Mod.Crate == p.ck.in.g.main && td.Item != nil {
			if si, ok := td.Item.(*syntax.StructItem); ok {
				p.populateStructFields(v, si, writtenLts, writtenTys, self, inv, depth+1)
			}
		}
		return v
	}
	return &rpitVal{}
}

func (p *rpitCk) pathArgsVal(path *syntax.Path, self *rpitVal, dst *rpitVal, inv bool, depth int) {
	for _, s := range path.Segments {
		if s.Args == nil {
			continue
		}
		if s.Args.Paren {
			for _, in := range s.Args.Inputs {
				ev := p.typeVal(in, self, true, depth+1)
				dst.inv = append(dst.inv, ev.cov...)
				dst.inv = append(dst.inv, ev.inv...)
			}
			if s.Args.Output != nil {
				ev := p.typeVal(s.Args.Output, self, inv, depth+1)
				if inv {
					dst.inv = append(dst.inv, ev.cov...)
				} else {
					dst.cov = append(dst.cov, ev.cov...)
				}
				dst.inv = append(dst.inv, ev.inv...)
			}
			continue
		}
		for _, a := range s.Args.Args {
			if a.Lifetime != "" && a.Lifetime != "'static" && a.Lifetime != "'_" {
				if inv {
					dst.inv = append(dst.inv, a.Lifetime)
				} else {
					dst.cov = append(dst.cov, a.Lifetime)
				}
			}
			if a.Type != nil {
				ev := p.typeVal(a.Type, self, inv, depth+1)
				if inv {
					dst.inv = append(dst.inv, ev.cov...)
				} else {
					dst.cov = append(dst.cov, ev.cov...)
				}
				dst.inv = append(dst.inv, ev.inv...)
			}
		}
	}
}

func (p *rpitCk) populateStructFields(dst *rpitVal, si *syntax.StructItem, lts []string, tys []syntax.Type, self *rpitVal, inv bool, depth int) {
	if depth > 8 || len(si.Fields) == 0 {
		return
	}
	ltMap := map[string]string{}
	tyMap := map[string]syntax.Type{}
	li, ti := 0, 0
	for _, gp := range si.Generics.Params {
		switch gp.Kind {
		case syntax.LifetimeParam:
			if li < len(lts) {
				ltMap[gp.Name] = lts[li]
			}
			li++
		case syntax.TypeParam:
			if ti < len(tys) {
				tyMap[gp.Name] = tys[ti]
			}
			ti++
		}
	}
	dst.fields = map[string]*rpitVal{}
	for i, f := range si.Fields {
		fname := f.Name
		if fname == "" {
			fname = strconv.Itoa(i)
		}
		ft := substFieldType(f.Type, ltMap, tyMap)
		dst.fields[fname] = p.typeVal(ft, self, inv, depth+1)
	}
}

func substFieldType(t syntax.Type, ltMap map[string]string, tyMap map[string]syntax.Type) syntax.Type {
	if t == nil {
		return nil
	}
	switch t := unparenType(t).(type) {
	case *syntax.RefType:
		lt := t.Lifetime
		if m, ok := ltMap[lt]; ok {
			lt = m
		}
		return &syntax.RefType{Pos: t.Pos, Mut: t.Mut, Lifetime: lt, Elem: substFieldType(t.Elem, ltMap, tyMap)}
	case *syntax.SliceType:
		return &syntax.SliceType{Pos: t.Pos, Elem: substFieldType(t.Elem, ltMap, tyMap)}
	case *syntax.ArrayType:
		return &syntax.ArrayType{Pos: t.Pos, Elem: substFieldType(t.Elem, ltMap, tyMap), Len: t.Len}
	case *syntax.TupleType:
		els := make([]syntax.Type, len(t.Elems))
		for i, el := range t.Elems {
			els[i] = substFieldType(el, ltMap, tyMap)
		}
		return &syntax.TupleType{Pos: t.Pos, Elems: els}
	case *syntax.PathType:
		if t.Path == nil || t.Path.QSelf != nil {
			return t
		}
		if len(t.Path.Segments) == 1 && t.Path.Segments[0].Args == nil {
			if rep, ok := tyMap[t.Path.Segments[0].Name]; ok {
				return rep
			}
		}
		segs := make([]syntax.PathSegment, len(t.Path.Segments))
		for i, s := range t.Path.Segments {
			segs[i] = s
			if s.Args != nil && !s.Args.Paren {
				na := &syntax.GenericArgs{Args: make([]syntax.GenericArg, len(s.Args.Args))}
				for j, a := range s.Args.Args {
					na.Args[j] = a
					if m, ok := ltMap[a.Lifetime]; ok {
						na.Args[j].Lifetime = m
					}
					if a.Type != nil {
						na.Args[j].Type = substFieldType(a.Type, ltMap, tyMap)
					}
				}
				segs[i].Args = na
			}
		}
		return &syntax.PathType{Path: &syntax.Path{Pos: t.Path.Pos, Global: t.Path.Global, Segments: segs}}
	}
	return t
}

// capturedLifetimes returns the set of non-'static lifetimes captured by `it`.
// ok is false when this RPIT should not be judged.
func (p *rpitCk) capturedLifetimes(it *syntax.ImplTraitType) (map[string]bool, bool) {
	captured := map[string]bool{}
	var useBound *syntax.Bound
	for i := range it.Bounds {
		if it.Bounds[i].Lifetime == "use" {
			useBound = &it.Bounds[i]
			break
		}
	}
	if useBound != nil {
		for _, arg := range useBound.UseArgs {
			if len(arg) == 0 || arg[0] != '\'' {
				continue
			}
			if arg == "'_" {
				if p.ambigEl || p.elided == "" {
					return nil, false
				}
				captured[p.elided] = true
			} else if arg != "'static" {
				captured[arg] = true
			}
		}
		// If another bound in `it.Bounds` mentions a non-'static lifetime that
		// isn't in `use<...>`, rustc reports a noncode `use<...>` error, not E0700.
		for _, b := range it.Bounds {
			if b.Lifetime == "use" {
				continue
			}
			var boundLts []string
			if !p.collectBoundLts(b, &boundLts) {
				return nil, false
			}
			for _, bl := range boundLts {
				if bl != "'static" && !captured[bl] {
					return nil, false
				}
			}
		}
		return captured, true
	}

	// No explicit `use<...>`: edition 2024 and trait impls capture all lifetimes.
	if p.ck.in.g.edition >= syntax.Edition2024 || p.ck.scopeTrait != nil {
		return nil, false
	}

	for _, b := range it.Bounds {
		var boundLts []string
		if !p.collectBoundLts(b, &boundLts) {
			return nil, false
		}
		for _, bl := range boundLts {
			if bl == "'_" {
				if p.ambigEl || p.elided == "" {
					return nil, false
				}
				captured[p.elided] = true
			} else if bl != "'static" {
				captured[bl] = true
			}
		}
	}
	return captured, true
}

// collectBoundLts appends all free lifetimes mentioned in bound b.
// Returns false if the bound contains something that might hide a lifetime
// (macro type, unresolved type alias with hidden lifetimes, etc.).
func (p *rpitCk) collectBoundLts(b syntax.Bound, out *[]string) bool {
	if b.Lifetime != "" && b.Lifetime != "use" {
		*out = append(*out, b.Lifetime)
		return true
	}
	if b.Trait == nil {
		return true
	}
	forBound := map[string]bool{}
	for _, fl := range b.ForLifetimes {
		forBound[fl] = true
	}
	// A nested `impl Trait` inside a `for<'a>` bound may be E0657; skip E0700.
	if len(b.ForLifetimes) > 0 && hasNestedImplTrait(b.Trait) {
		return false
	}
	return p.collectPathLts(b.Trait, forBound, out, 0)
}

func hasNestedImplTrait(n any) bool {
	found := false
	visitSyntax(n, func(x any) bool {
		if _, ok := x.(*syntax.ImplTraitType); ok {
			found = true
			return false
		}
		return !found
	})
	return found
}

func (p *rpitCk) collectPathLts(path *syntax.Path, bound map[string]bool, out *[]string, depth int) bool {
	if path == nil || depth > 12 {
		return false
	}
	if path.QSelf != nil && !p.collectTypeLts(path.QSelf, bound, out, depth+1) {
		return false
	}
	if path.QTrait != nil && !p.collectPathLts(path.QTrait, bound, out, depth+1) {
		return false
	}
	for _, s := range path.Segments {
		if s.Args == nil {
			continue
		}
		if s.Args.Paren {
			for _, in := range s.Args.Inputs {
				if !p.collectTypeLts(in, bound, out, depth+1) {
					return false
				}
			}
			if s.Args.Output != nil && !p.collectTypeLts(s.Args.Output, bound, out, depth+1) {
				return false
			}
			continue
		}
		for _, a := range s.Args.Args {
			if a.Lifetime != "" && !bound[a.Lifetime] {
				*out = append(*out, a.Lifetime)
			}
			if a.Type != nil && !p.collectTypeLts(a.Type, bound, out, depth+1) {
				return false
			}
		}
	}
	return true
}

func (p *rpitCk) collectTypeLts(t syntax.Type, bound map[string]bool, out *[]string, depth int) bool {
	if t == nil || depth > 12 {
		return depth <= 12
	}
	switch t := unparenType(t).(type) {
	case *syntax.RefType:
		lt := t.Lifetime
		if lt == "" {
			lt = "'_"
		}
		if !bound[lt] {
			*out = append(*out, lt)
		}
		return p.collectTypeLts(t.Elem, bound, out, depth+1)
	case *syntax.PtrType:
		return p.collectTypeLts(t.Elem, bound, out, depth+1)
	case *syntax.SliceType:
		return p.collectTypeLts(t.Elem, bound, out, depth+1)
	case *syntax.ArrayType:
		return p.collectTypeLts(t.Elem, bound, out, depth+1)
	case *syntax.TupleType:
		for _, el := range t.Elems {
			if !p.collectTypeLts(el, bound, out, depth+1) {
				return false
			}
		}
		return true
	case *syntax.NeverType:
		return true
	case *syntax.PathType:
		if !p.collectPathLts(t.Path, bound, out, depth+1) {
			return false
		}
		// If a path names a type alias or ADT with hidden lifetime parameters,
		// it could capture an elided lifetime.
		if t.Path != nil && t.Path.QSelf == nil {
			hasLtArg := false
			for _, s := range t.Path.Segments {
				if s.Args != nil {
					for _, a := range s.Args.Args {
						if a.Lifetime != "" {
							hasLtArg = true
						}
					}
				}
			}
			if !hasLtArg {
				var ent any
				p.ck.quiet(func() { ent = p.ck.in.resolvePathIn(t.Path, nsType, p.ck.mod, nil) })
				switch d := ent.(type) {
				case *TypeDef:
					if defLifetimeParams(d) > 0 {
						*out = append(*out, "'_")
					}
				case *TypeAlias:
					if d.Item == nil || hasLifetimeParam(&d.Item.Generics) {
						return false
					}
				}
			}
		}
		return true
	case *syntax.DynTraitType:
		for _, b := range t.Bounds {
			if !p.collectBoundLts(b, out) {
				return false
			}
		}
		return true
	case *syntax.ImplTraitType:
		for _, b := range t.Bounds {
			if !p.collectBoundLts(b, out) {
				return false
			}
		}
		return true
	case *syntax.FnPtrType:
		nb := map[string]bool{}
		for k := range bound {
			nb[k] = true
		}
		for _, fl := range t.ForLifetimes {
			nb[fl] = true
		}
		for _, prm := range t.Params {
			if !p.collectTypeLts(prm, nb, out, depth+1) {
				return false
			}
		}
		return p.collectTypeLts(t.Ret, nb, out, depth+1)
	case *syntax.MacroType:
		return false
	}
	return false
}

func (p *rpitCk) findShadowed(body *syntax.BlockExpr) {
	visitSyntax(body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.FnItem, *syntax.ClosureExpr:
			return false
		case *syntax.LetStmt:
			collectPatNames(x.Pat, p.shadowed)
		case *syntax.AssignExpr:
			if pe, ok := unparenExpr(x.L).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Args == nil {
				p.shadowed[pe.Path.Segments[0].Name] = true
			}
		}
		return true
	})
}

func collectPatNames(pat syntax.Pat, out map[string]bool) {
	visitSyntax(pat, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok {
			out[ip.Name] = true
		}
		return true
	})
}

func (p *rpitCk) checkBodyAgainstSlot(body *syntax.BlockExpr, _ *syntax.ImplTraitType, tupIdx int, captured map[string]bool) {
	// Propagate simple top-level `let x = expr;` bindings in body.
	locals := map[string]*rpitVal{}
	for k, v := range p.vars {
		locals[k] = v
	}
	var tail syntax.Expr
	for i, st := range body.Stmts {
		switch s := st.(type) {
		case *syntax.LetStmt:
			if ip, ok := s.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil && s.Init != nil && !p.shadowed[ip.Name] {
				if v := p.evalExpr(s.Init, locals, 0); v.hasNonStatic() {
					locals[ip.Name] = v
				}
			}
		case *syntax.ExprStmt:
			if i == len(body.Stmts)-1 && !s.Semi {
				tail = s.Expr
			}
		}
	}

	reportPos := func(e syntax.Expr) syntax.Pos {
		if p.sig.Async && body.Pos.Line > 0 {
			return body.Pos
		}
		return startPos(e)
	}

	if tail != nil {
		target := tail
		outer := tail
		if tupIdx >= 0 {
			te, ok := unparenExpr(tail).(*syntax.TupleExpr)
			if !ok || tupIdx >= len(te.Elems) {
				return
			}
			target = te.Elems[tupIdx]
		}
		if failExpr, bad := p.checkExprAgainstCaptured(target, locals, captured); bad {
			pos := reportPos(failExpr)
			if tupIdx >= 0 && !p.sig.Async {
				pos = startPos(outer)
			}
			if pos.Line > 0 {
				p.ck.errorf(pos, "E0700", "hidden type for `impl Trait` captures lifetime that does not appear in bounds")
			}
			return
		}
	}

	// Also check explicit `return expr;` statements if tail didn't already report.
	reported := false
	visitSyntax(body, func(n any) bool {
		if reported {
			return false
		}
		switch x := n.(type) {
		case *syntax.FnItem, *syntax.ClosureExpr:
			return false
		case *syntax.BlockExpr:
			if x.Async {
				return false
			}
		case *syntax.ReturnExpr:
			if x.X == nil {
				return false
			}
			target := x.X
			outer := x.X
			if tupIdx >= 0 {
				te, ok := unparenExpr(x.X).(*syntax.TupleExpr)
				if !ok || tupIdx >= len(te.Elems) {
					return false
				}
				target = te.Elems[tupIdx]
			}
			if failExpr, bad := p.checkExprAgainstCaptured(target, locals, captured); bad {
				pos := reportPos(failExpr)
				if tupIdx >= 0 && !p.sig.Async {
					pos = startPos(outer)
				}
				if pos.Line > 0 {
					p.ck.errorf(pos, "E0700", "hidden type for `impl Trait` captures lifetime that does not appear in bounds")
					reported = true
				}
			}
			return false
		}
		return true
	})
}

// checkExprAgainstCaptured checks whether e (which may be an if/match with
// multiple branches producing the same hidden type) requires a lifetime that
// cannot be satisfied by `captured`.
func (p *rpitCk) checkExprAgainstCaptured(e syntax.Expr, locals map[string]*rpitVal, captured map[string]bool) (syntax.Expr, bool) {
	branches := p.collectBranches(e)
	if len(branches) <= 1 {
		v := p.evalExpr(e, locals, 0)
		if p.valViolates(v, captured) {
			return e, true
		}
		return nil, false
	}

	// Multiple branches must unify to the same hidden type.
	// First check each branch individually; also track the common feasible
	// subset of captured lifetimes when each branch carries a single covariant
	// lifetime (e.g. `if cond { a } else { b }` returning `Ordinary<'0>`).
	var commonCands map[string]bool
	for _, br := range branches {
		v := p.evalExpr(br, locals, 0)
		if p.valViolates(v, captured) {
			return br, true
		}
		if v != nil && len(v.cov) == 1 && len(v.inv) == 0 && len(captured) > 0 {
			r := v.cov[0]
			cands := map[string]bool{}
			for c := range captured {
				if p.ltOutlives(r, c) {
					cands[c] = true
				}
			}
			if commonCands == nil {
				commonCands = cands
			} else {
				for c := range commonCands {
					if !cands[c] {
						delete(commonCands, c)
					}
				}
				if len(commonCands) == 0 {
					return br, true
				}
			}
		}
	}
	return nil, false
}

func (p *rpitCk) collectBranches(e syntax.Expr) []syntax.Expr {
	switch e := unparenExpr(e).(type) {
	case *syntax.IfExpr:
		if e.Else == nil {
			return nil
		}
		var out []syntax.Expr
		if t := blockTail(e.Then); t != nil {
			out = append(out, p.collectBranches(t)...)
		}
		switch el := e.Else.(type) {
		case *syntax.BlockExpr:
			if t := blockTail(el); t != nil {
				out = append(out, p.collectBranches(t)...)
			}
		case *syntax.IfExpr:
			out = append(out, p.collectBranches(el)...)
		}
		return out
	case *syntax.MatchExpr:
		var out []syntax.Expr
		for _, arm := range e.Arms {
			out = append(out, p.collectBranches(arm.Body)...)
		}
		return out
	case *syntax.BlockExpr:
		if len(e.Stmts) == 1 {
			if es, ok := e.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
				return p.collectBranches(es.Expr)
			}
		}
	}
	return []syntax.Expr{e}
}

func blockTail(b *syntax.BlockExpr) syntax.Expr {
	if b == nil || len(b.Stmts) == 0 {
		return nil
	}
	if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
		return es.Expr
	}
	return nil
}

func (p *rpitCk) valViolates(v *rpitVal, captured map[string]bool) bool {
	if !v.hasNonStatic() {
		return false
	}
	for _, r := range v.inv {
		if p.isStaticLt(r) {
			continue
		}
		ok := false
		for c := range captured {
			if p.ltOutlives(r, c) && p.ltOutlives(c, r) {
				ok = true
				break
			}
		}
		if !ok {
			return true
		}
	}
	for _, r := range v.cov {
		if p.isStaticLt(r) {
			continue
		}
		ok := false
		for c := range captured {
			if p.ltOutlives(r, c) {
				ok = true
				break
			}
		}
		if !ok {
			return true
		}
	}
	return false
}

var borrowingRecvMethods = map[string]bool{
	"iter": true, "iter_mut": true, "chars": true, "bytes": true, "lines": true,
	"split": true, "split_whitespace": true, "as_slice": true, "as_str": true,
	"as_bytes": true, "keys": true, "values": true, "windows": true, "chunks": true,
}

var preservingIterAdapters = map[string]bool{
	"map": true, "filter": true, "filter_map": true, "flat_map": true,
	"copied": true, "cloned": true, "enumerate": true, "rev": true,
	"take": true, "skip": true, "step_by": true, "peekable": true,
	"fuse": true, "inspect": true, "zip": true, "chain": true,
	"take_while": true, "skip_while": true, "map_while": true,
}

var closureArgAdapters = map[string]bool{
	"map": true, "filter": true, "filter_map": true, "flat_map": true,
	"inspect": true, "take_while": true, "skip_while": true, "map_while": true,
}

func mergeRpitVals(vs ...*rpitVal) *rpitVal {
	out := &rpitVal{}
	for _, v := range vs {
		if v == nil {
			continue
		}
		out.cov = append(out.cov, v.cov...)
		out.inv = append(out.inv, v.inv...)
	}
	return out
}

// evalExpr computes the non-'static lifetimes that expression e CERTAINLY
// carries in its type.
func (p *rpitCk) evalExpr(e syntax.Expr, locals map[string]*rpitVal, depth int) *rpitVal {
	if e == nil || depth > 24 {
		return nil
	}
	switch e := unparenExpr(e).(type) {
	case *syntax.PathExpr:
		if e.Path != nil && len(e.Path.Segments) == 1 && e.Path.QSelf == nil && e.Path.Segments[0].Args == nil {
			return locals[e.Path.Segments[0].Name]
		}
		// `PhantomData::<&'a T>`
		if e.Path != nil && len(e.Path.Segments) > 0 {
			last := e.Path.Segments[len(e.Path.Segments)-1]
			if last.Name == "PhantomData" && last.Args != nil && len(last.Args.Args) == 1 && last.Args.Args[0].Type != nil {
				return p.stripStatic(p.typeVal(last.Args.Args[0].Type, p.selfTy, false, 0))
			}
		}
		return nil
	case *syntax.TupleExpr:
		out := &rpitVal{fields: map[string]*rpitVal{}}
		for i, el := range e.Elems {
			ev := p.evalExpr(el, locals, depth+1)
			out.fields[strconv.Itoa(i)] = ev
			if ev != nil {
				out.cov = append(out.cov, ev.cov...)
				out.inv = append(out.inv, ev.inv...)
			}
		}
		return out
	case *syntax.UnaryExpr:
		if e.Op == "*" {
			v := p.evalExpr(e.X, locals, depth+1)
			if v != nil && v.refElem != nil {
				return v.refElem
			}
			return nil
		}
		return nil
	case *syntax.RefExpr:
		// `&*x` or `&self.field` where root is a reference parameter reborrows its region.
		if lt := p.reborrowRegion(e.X, locals); lt != "" && !p.isStaticLt(lt) {
			inner := p.evalExpr(e.X, locals, depth+1)
			return p.makeRefVal(lt, e.Mut, inner)
		}
		return nil
	case *syntax.FieldExpr:
		base := p.evalExpr(e.X, locals, depth+1)
		if base == nil {
			return nil
		}
		if fv, ok := base.fields[e.Name]; ok {
			return fv
		}
		if base.refElem != nil {
			if fv, ok := base.refElem.fields[e.Name]; ok {
				return fv
			}
		}
		return nil
	case *syntax.MethodCallExpr:
		if borrowingRecvMethods[e.Method] {
			return p.evalBorrowingMethod(e.Recv, locals, depth+1)
		}
		if preservingIterAdapters[e.Method] {
			rv := p.evalExpr(e.Recv, locals, depth+1)
			var extra *rpitVal
			if (e.Method == "chain" || e.Method == "zip") && len(e.Args) >= 1 {
				extra = p.evalExpr(e.Args[0], locals, depth+1)
			} else if closureArgAdapters[e.Method] && len(e.Args) >= 1 {
				if cl, ok := unparenExpr(e.Args[0]).(*syntax.ClosureExpr); ok {
					extra = p.evalClosure(cl, locals, depth+1)
				}
			}
			return mergeRpitVals(rv, extra)
		}
		return nil
	case *syntax.ClosureExpr:
		return p.evalClosure(e, locals, depth+1)
	case *syntax.CallExpr:
		return p.evalCall(e, locals, depth+1)
	case *syntax.StructExpr:
		var vals []*rpitVal
		for _, f := range e.Fields {
			if f.Value != nil {
				vals = append(vals, p.evalExpr(f.Value, locals, depth+1))
			} else {
				vals = append(vals, locals[f.Name])
			}
		}
		if e.Base != nil {
			vals = append(vals, p.evalExpr(e.Base, locals, depth+1))
		}
		return mergeRpitVals(vals...)
	case *syntax.BlockExpr:
		if t := blockTail(e); t != nil {
			// Copy locals and process simple let statements in the block.
			sub := map[string]*rpitVal{}
			for k, v := range locals {
				sub[k] = v
			}
			for _, st := range e.Stmts {
				if ls, ok := st.(*syntax.LetStmt); ok {
					names := map[string]bool{}
					collectPatNames(ls.Pat, names)
					for n := range names {
						delete(sub, n)
					}
					if ip, ok := ls.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil && ls.Init != nil {
						if v := p.evalExpr(ls.Init, sub, depth+1); v.hasNonStatic() {
							sub[ip.Name] = v
						}
					}
				}
			}
			return p.evalExpr(t, sub, depth+1)
		}
		return nil
	}
	return nil
}

// reborrowRegion returns the lifetime of the reference parameter that place e
// dereferences through (e.g. `*x` for `x: &'a T`, or `self.field` for `&self`
// when `field` is an owned non-ref field).
func (p *rpitCk) reborrowRegion(e syntax.Expr, locals map[string]*rpitVal) string {
	switch e := unparenExpr(e).(type) {
	case *syntax.UnaryExpr:
		if e.Op == "*" {
			if v := p.evalExpr(e.X, locals, 0); v != nil && v.refRegion != "" {
				return v.refRegion
			}
		}
	case *syntax.FieldExpr:
		// If the field itself is a `&'static T`, auto-deref borrows `'static`.
		if fv := p.evalExpr(e, locals, 0); fv != nil && fv.isStaticRef {
			return "'static"
		}
		if fv := p.evalExpr(e, locals, 0); fv != nil && fv.refRegion != "" {
			return fv.refRegion
		}
		if bv := p.evalExpr(e.X, locals, 0); bv != nil && bv.refRegion != "" {
			return bv.refRegion
		}
		return p.reborrowRegion(e.X, locals)
	}
	return ""
}

func (p *rpitCk) evalBorrowingMethod(recv syntax.Expr, locals map[string]*rpitVal, depth int) *rpitVal {
	rv := p.evalExpr(recv, locals, depth+1)
	if rv != nil {
		if rv.isStaticRef {
			return nil
		}
		if rv.refRegion != "" {
			return &rpitVal{cov: append([]string{rv.refRegion}, rv.cov...), inv: rv.inv}
		}
	}
	// Field of a reference parameter (e.g. `self.x.iter()` where `self: &A` and `x: [u32; 10]`).
	if fe, ok := unparenExpr(recv).(*syntax.FieldExpr); ok {
		// If we know the field itself is a `&'static` reference, calling `.chars()` is `'static`.
		if rv != nil && rv.isStaticRef {
			return nil
		}
		if bv := p.evalExpr(fe.X, locals, depth+1); bv != nil && bv.refRegion != "" && !bv.isStaticRef {
			// Only if we know the field exists on the struct and is NOT a static ref.
			if bv.refElem != nil {
				if fv, known := bv.refElem.fields[fe.Name]; known && !fv.isStaticRef {
					return &rpitVal{cov: []string{bv.refRegion}}
				}
			}
		}
	}
	return nil
}

func (p *rpitCk) evalCall(c *syntax.CallExpr, locals map[string]*rpitVal, depth int) *rpitVal {
	pe, ok := unparenExpr(c.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
		return nil
	}
	last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
	if len(pe.Path.Segments) == 1 {
		switch last {
		case "Some", "Ok", "Err":
			if len(c.Args) == 1 {
				return p.evalExpr(c.Args[0], locals, depth+1)
			}
		}
		// User tuple struct constructor: `Foo(x)`
		var ent any
		p.ck.quiet(func() { ent = p.ck.in.resolvePathIn(pe.Path, nsValue, p.ck.mod, nil) })
		if _, ok := ent.(*TypeDef); ok {
			var vals []*rpitVal
			for _, a := range c.Args {
				vals = append(vals, p.evalExpr(a, locals, depth+1))
			}
			return mergeRpitVals(vals...)
		}
		return nil
	}
	if len(pe.Path.Segments) >= 2 && last == "new" && len(c.Args) == 1 {
		head := pe.Path.Segments[len(pe.Path.Segments)-2].Name
		switch head {
		case "Box", "Pin", "Arc", "Rc":
			return p.evalExpr(c.Args[0], locals, depth+1)
		case "Cell", "RefCell":
			av := p.evalExpr(c.Args[0], locals, depth+1)
			if av == nil {
				return nil
			}
			out := &rpitVal{}
			out.inv = append(out.inv, av.cov...)
			out.inv = append(out.inv, av.inv...)
			return out
		}
	}
	return nil
}

// evalClosure computes lifetimes captured by a closure from outer tracked vars.
func (p *rpitCk) evalClosure(cl *syntax.ClosureExpr, locals map[string]*rpitVal, _ int) *rpitVal {
	// Collect parameter names shadowed by the closure's own parameters.
	bound := map[string]bool{}
	for _, prm := range cl.Params {
		collectPatNames(prm.Pat, bound)
	}
	out := &rpitVal{}
	p.scanClosureExpr(cl.Body, locals, bound, out)
	return out
}

func (p *rpitCk) scanClosureExpr(e syntax.Expr, locals map[string]*rpitVal, bound map[string]bool, out *rpitVal) {
	if e == nil {
		return
	}
	switch e := e.(type) {
	case *syntax.PathExpr:
		if e.Path != nil && e.Path.QSelf == nil && len(e.Path.Segments) == 1 && e.Path.Segments[0].Args == nil {
			name := e.Path.Segments[0].Name
			if !bound[name] {
				if v := locals[name]; v != nil {
					out.cov = append(out.cov, v.cov...)
					out.inv = append(out.inv, v.inv...)
				}
			}
		}
	case *syntax.FieldExpr:
		// Handle edition 2021 disjoint field capture: `move || s.x` on owned `s: S<'a>`
		// only captures `s.x`, whereas on `s: &S` it captures `&s.x` (still borrowing `s`'s refRegion).
		if pe, ok := unparenExpr(e.X).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Args == nil {
			name := pe.Path.Segments[0].Name
			if !bound[name] {
				if v := locals[name]; v != nil {
					if v.refRegion != "" {
						out.cov = append(out.cov, v.refRegion)
					}
					if fv, ok := v.fields[e.Name]; ok && fv != nil {
						out.cov = append(out.cov, fv.cov...)
						out.inv = append(out.inv, fv.inv...)
					} else if v.refElem != nil {
						if fv, ok := v.refElem.fields[e.Name]; ok && fv != nil {
							out.cov = append(out.cov, fv.cov...)
							out.inv = append(out.inv, fv.inv...)
						}
					}
					return
				}
			}
		}
		p.scanClosureExpr(e.X, locals, bound, out)
	case *syntax.BlockExpr:
		if e == nil {
			return
		}
		sub := map[string]bool{}
		for k := range bound {
			sub[k] = true
		}
		for _, st := range e.Stmts {
			switch s := st.(type) {
			case *syntax.LetStmt:
				p.scanClosureExpr(s.Init, locals, sub, out)
				if s.Else != nil {
					p.scanClosureExpr(s.Else, locals, sub, out)
				}
				collectPatNames(s.Pat, sub)
			case *syntax.ExprStmt:
				p.scanClosureExpr(s.Expr, locals, sub, out)
			}
		}
	case *syntax.ClosureExpr:
		sub := map[string]bool{}
		for k := range bound {
			sub[k] = true
		}
		for _, prm := range e.Params {
			collectPatNames(prm.Pat, sub)
		}
		p.scanClosureExpr(e.Body, locals, sub, out)
	case *syntax.MacroExpr:
		// Do not inspect unexpanded macro arguments.
	default:
		// Recurse into direct child expressions, stopping at
		// constructs handled explicitly above (blocks, closures, fields, paths).
		visitDirectExprs(e, func(child syntax.Expr) {
			p.scanClosureExpr(child, locals, bound, out)
		})
	}
}

func visitDirectExprs(e syntax.Expr, fn func(syntax.Expr)) {
	switch e := e.(type) {
	case *syntax.ParenExpr:
		fn(e.X)
	case *syntax.UnaryExpr:
		fn(e.X)
	case *syntax.RefExpr:
		fn(e.X)
	case *syntax.BinaryExpr:
		fn(e.L)
		fn(e.R)
	case *syntax.AssignExpr:
		fn(e.L)
		fn(e.R)
	case *syntax.CastExpr:
		fn(e.X)
	case *syntax.CallExpr:
		fn(e.Fn)
		for _, a := range e.Args {
			fn(a)
		}
	case *syntax.MethodCallExpr:
		fn(e.Recv)
		for _, a := range e.Args {
			fn(a)
		}
	case *syntax.IndexExpr:
		fn(e.X)
		fn(e.Index)
	case *syntax.TupleExpr:
		for _, el := range e.Elems {
			fn(el)
		}
	case *syntax.ArrayExpr:
		for _, el := range e.Elems {
			fn(el)
		}
	case *syntax.ArrayRepeatExpr:
		fn(e.Elem)
		fn(e.Len)
	case *syntax.StructExpr:
		for _, f := range e.Fields {
			if f.Value != nil {
				fn(f.Value)
			} else {
				fn(&syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: f.Name}}}})
			}
		}
		fn(e.Base)
	case *syntax.IfExpr:
		fn(e.Cond)
		if e.Then != nil {
			fn(e.Then)
		}
		fn(e.Else)
	case *syntax.MatchExpr:
		fn(e.X)
		for _, arm := range e.Arms {
			fn(arm.Guard)
			fn(arm.Body)
		}
	case *syntax.LoopExpr:
		if e.Body != nil {
			fn(e.Body)
		}
	case *syntax.WhileExpr:
		fn(e.Cond)
		if e.Body != nil {
			fn(e.Body)
		}
	case *syntax.ForExpr:
		fn(e.Iter)
		if e.Body != nil {
			fn(e.Body)
		}
	case *syntax.ReturnExpr:
		fn(e.X)
	case *syntax.BreakExpr:
		fn(e.X)
	case *syntax.TryExpr:
		fn(e.X)
	case *syntax.AwaitExpr:
		fn(e.X)
	case *syntax.RangeExpr:
		fn(e.Lo)
		fn(e.Hi)
	case *syntax.LetExpr:
		fn(e.X)
	}
}
