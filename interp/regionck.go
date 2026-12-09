package interp

import (
	"reflect"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Region checking of a function body against its signature: a reference
// flowing into a place typed with region R (the return value, an element
// pushed into `&mut Vec<&'R T>`, `*p = v` for `p: &mut &'R T`, a field
// `&'R U` of a struct) must come from a region that outlives R. Regions are
// the lifetimes of the signature (named, elided or 'static); outlives facts
// are the declared bounds of the fn and its impl, the bounds implied by the
// signature's reference types (`&'a &'b T` implies 'b: 'a) and 'static.
//
// Only values whose region is certain are judged: unshadowed parameters,
// `*p` through a shared reference, `&*p`, and the branches of if/match and
// block tails built from them, with a referent type of the same shape as
// the target (so no deref coercion can change the region). A signature that
// mentions anything whose regions the checker cannot enumerate (dyn/impl
// types, fn pointers, projections, std types that may carry lifetimes, user
// ADTs with several or bounded lifetime parameters) is not judged.

// rty is a type of the signature with its regions made explicit.
type rty struct {
	ref        bool
	ptr        bool // raw pointer `*const T` / `*mut T`
	fnPtr      bool // `fn(...) -> ...`
	hasFor     bool // higher-ranked `for<...>` or elided lifetime inside fnPtr
	mut        bool
	region     string // for references
	elem       *rty   // referent of ref/ptr, or return type of fnPtr
	shape      string // the type without regions, for shape comparison
	args       []*rty // type arguments of path/tuple/slice/array/dyn, or param types of fnPtr
	lts        []string
	dynLts     []string  // trait lifetime arguments of `dyn Trait<'a, ...>` (invariant)
	def        *TypeDef  // user ADT of a path type, if any
	isDyn      bool      // `dyn Trait<...> + 'lt`
	dynTrait   *TraitDef // principal trait of `dyn Trait`
	dynDefault bool      // dyn lifetime inherited from enclosing `&`
	stdInv     bool      // std type whose type arguments are invariant
	stdLtCo    bool      // std type whose lifetime argument is covariant
	fromAlias  bool      // produced by expanding a `type Alias = ...`
	localRef   bool      // outer `&` is a stack-local `ref` binding (only deref is judged)
}

// regions lists every region of t, outermost first.
func (t *rty) regions() []string {
	if t == nil {
		return nil
	}
	var out []string
	if t.ref {
		out = append(out, t.region)
		return append(out, t.elem.regions()...)
	}
	if t.ptr {
		return t.elem.regions()
	}
	if t.fnPtr {
		if t.hasFor {
			return nil
		}
		for _, a := range t.args {
			out = append(out, a.regions()...)
		}
		return append(out, t.elem.regions()...)
	}
	if t.isDyn && t.hasFor {
		return append([]string(nil), t.lts...)
	}
	out = append(out, t.lts...)
	out = append(out, t.dynLts...)
	for _, a := range t.args {
		out = append(out, a.regions()...)
	}
	return out
}

// inputRegions lists the distinct elision-relevant input regions of t
// (skipping a dyn object's lifetime when defaulted from its enclosing `&`).
func (t *rty) inputRegions() []string {
	if t == nil {
		return nil
	}
	var out []string
	if t.ref {
		out = append(out, t.region)
		return append(out, t.elem.inputRegions()...)
	}
	if t.ptr {
		return t.elem.inputRegions()
	}
	if t.fnPtr {
		if t.hasFor {
			return nil
		}
		for _, a := range t.args {
			out = append(out, a.inputRegions()...)
		}
		return append(out, t.elem.inputRegions()...)
	}
	if !t.dynDefault {
		out = append(out, t.lts...)
	}
	if t.isDyn && t.hasFor {
		return out
	}
	out = append(out, t.dynLts...)
	for _, a := range t.args {
		out = append(out, a.inputRegions()...)
	}
	return out
}

func cloneRty(t *rty) *rty {
	if t == nil {
		return nil
	}
	c := *t
	if len(t.lts) > 0 {
		c.lts = append([]string(nil), t.lts...)
	}
	if len(t.dynLts) > 0 {
		c.dynLts = append([]string(nil), t.dynLts...)
	}
	if len(t.args) > 0 {
		c.args = make([]*rty, len(t.args))
		for i, a := range t.args {
			c.args[i] = cloneRty(a)
		}
	}
	c.elem = cloneRty(t.elem)
	return &c
}

type regionCk struct {
	ck       *checker
	mod      *Module
	fresh    int
	anon     map[string]bool   // regions introduced by elision
	paramOf  map[string]string // anonymous top-level region -> parameter name
	outlives map[[2]string]bool
	// errPairs are the (sub, sup) region pairs reported.
	errPairs map[[2]string]bool
	vars     map[string]*rty // unshadowed parameters
	bad      bool            // the signature mentions something not modelled
	// noE0621 is set while checking struct literal fields, which rustc
	// reports as region errors rather than E0621.
	noE0621 bool
	// variances caches the variance of user ADTs' generic parameters.
	variances map[varKey]variance
	selfTy    *rty              // the impl's self type with its regions, or Self
	tparams   map[string]*rty   // ADT/alias type parameter substitutions
	ltparams  map[string]string // alias lifetime parameter substitutions
	sigLts    map[string]bool   // named lifetimes declared in signature/impl (+ 'static)
	fnLocals  map[string]*FnDef // immutable `let f = some_fn;` local aliases
}

// noLifetimeStd are std types known to have no lifetime parameters.
var noLifetimeStd = map[string]bool{
	"Vec": true, "Box": true, "Option": true, "Result": true, "String": true,
	"Rc": true, "Arc": true, "RefCell": true, "Cell": true, "HashMap": true,
	"HashSet": true, "BTreeMap": true, "BTreeSet": true, "VecDeque": true,
	"BinaryHeap": true, "Pin": true, "PhantomData": true,
}

func (rc *regionCk) curMod() *Module {
	if rc.mod != nil {
		return rc.mod
	}
	return rc.ck.mod
}

func (rc *regionCk) newRegion() string {
	rc.fresh++
	r := "'" + strconv.Itoa(rc.fresh)
	rc.anon[r] = true
	return r
}

// lifetime names a written lifetime, or a fresh region when it is elided.
func (rc *regionCk) lifetime(l string) string {
	if l == "" || l == "'_" {
		return rc.newRegion()
	}
	if rc.ltparams != nil {
		if sub, ok := rc.ltparams[l]; ok {
			return sub
		}
	}
	return l
}

func (rc *regionCk) typ(t syntax.Type, self *rty, depth int) *rty {
	return rc.typDef(t, self, "", depth)
}

func (rc *regionCk) typDef(t syntax.Type, self *rty, defaultLt string, depth int) *rty {
	if depth > 16 {
		rc.bad = true
		return &rty{}
	}
	switch t := t.(type) {
	case nil:
		return &rty{shape: "()"}
	case *syntax.ParenType:
		return rc.typDef(t.Elem, self, defaultLt, depth+1)
	case *syntax.RefType:
		reg := rc.lifetime(t.Lifetime)
		e := rc.typDef(t.Elem, self, reg, depth+1)
		return &rty{ref: true, mut: t.Mut, region: reg, elem: e, shape: "&" + e.shape}
	case *syntax.PtrType:
		// RFC 599: default trait object lifetime behind raw pointers is 'static.
		e := rc.typDef(t.Elem, self, "", depth+1)
		kw := "*const "
		if t.Mut {
			kw = "*mut "
		}
		return &rty{ptr: true, mut: t.Mut, elem: e, shape: kw + e.shape}
	case *syntax.FnPtrType:
		freshBefore := rc.fresh
		r := &rty{fnPtr: true, hasFor: len(t.ForLifetimes) > 0}
		var pshapes []string
		for _, pt := range t.Params {
			a := rc.typ(pt, self, depth+1)
			r.args = append(r.args, a)
			pshapes = append(pshapes, a.shape)
		}
		ret := rc.typ(t.Ret, self, depth+1)
		r.elem = ret
		if rc.fresh > freshBefore {
			// An elided lifetime in `fn(&T)` is higher-ranked (`for<'a> fn(&'a T)`).
			r.hasFor = true
		}
		prefix := "fn("
		if t.Unsafe {
			prefix = "unsafe fn("
		}
		r.shape = prefix + strings.Join(pshapes, ",") + ")->" + ret.shape
		return r
	case *syntax.TupleType:
		r := &rty{shape: "("}
		for _, e := range t.Elems {
			a := rc.typ(e, self, depth+1)
			r.args = append(r.args, a)
			r.shape += a.shape + ","
		}
		r.shape += ")"
		return r
	case *syntax.SliceType:
		e := rc.typ(t.Elem, self, depth+1)
		return &rty{shape: "[" + e.shape + "]", args: []*rty{e}}
	case *syntax.ArrayType:
		e := rc.typ(t.Elem, self, depth+1)
		return &rty{shape: "[" + e.shape + ";_]", args: []*rty{e}}
	case *syntax.NeverType:
		return &rty{shape: "!"}
	case *syntax.PathType:
		return rc.pathType(t, self, depth)
	case *syntax.DynTraitType:
		return rc.dynType(t, self, defaultLt, depth)
	}
	rc.bad = true // impl, macros, inferred types
	return &rty{}
}

func (rc *regionCk) dynType(t *syntax.DynTraitType, self *rty, defaultLt string, depth int) *rty {
	var principal string
	var principalDef *TraitDef
	var explicitLt string
	var dynLts []string
	var dynArgs []*rty
	var argShapes []string
	traitStaticOnly := false
	dynHasFor := false
	for _, b := range t.Bounds {
		if len(b.ForLifetimes) > 0 || len(b.UseArgs) > 0 {
			rc.bad = true
			return &rty{}
		}
		if b.Lifetime != "" {
			if explicitLt != "" {
				rc.bad = true
				return &rty{}
			}
			explicitLt = b.Lifetime
			continue
		}
		if b.Trait == nil || b.Maybe {
			rc.bad = true
			return &rty{}
		}
		for _, seg := range b.Trait.Segments[:len(b.Trait.Segments)-1] {
			if seg.Args != nil {
				rc.bad = true
				return &rty{}
			}
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		var td *TraitDef
		rc.ck.quiet(func() { td, _ = rc.ck.in.resolvePathIn(b.Trait, nsType, rc.curMod(), nil).(*TraitDef) })
		if principal == "" {
			principal = pathText(b.Trait)
			principalDef = td
			if last.Args != nil {
				if last.Args.Paren {
					freshBefore := rc.fresh
					var inShapes []string
					for _, inp := range last.Args.Inputs {
						at := rc.typ(inp, self, depth+1)
						dynArgs = append(dynArgs, at)
						inShapes = append(inShapes, at.shape)
					}
					outShape := "()"
					if last.Args.Output != nil {
						ot := rc.typ(last.Args.Output, self, depth+1)
						dynArgs = append(dynArgs, ot)
						outShape = ot.shape
					}
					if rc.fresh > freshBefore {
						// Elided lifetimes in `dyn Fn(&T)` are higher-ranked (`dyn for<'a> Fn(&'a T)`).
						dynHasFor = true
					}
					argShapes = append(argShapes, "("+strings.Join(inShapes, ",")+")->"+outShape)
				} else {
					for _, a := range last.Args.Args {
						switch {
						case a.Const != nil || len(a.AssocBound) > 0 || a.AssocArgs != nil:
							rc.bad = true
							return &rty{}
						case a.Lifetime != "":
							dynLts = append(dynLts, rc.lifetime(a.Lifetime))
						case a.AssocName != "":
							at := rc.typ(a.Type, self, depth+1)
							dynArgs = append(dynArgs, at)
							argShapes = append(argShapes, a.AssocName+"="+at.shape)
						default:
							at := rc.typ(a.Type, self, depth+1)
							dynArgs = append(dynArgs, at)
							argShapes = append(argShapes, at.shape)
						}
					}
				}
			}
		} else if last.Args != nil {
			rc.bad = true
			return &rty{}
		}
		// Check trait lifetime superbounds for object lifetime default (RFC 599/1156).
		if explicitLt == "" && td != nil && td.Item != nil {
			sb := traitLifetimeSuperbound(td.Item)
			switch sb {
			case "":
			case "'static":
				traitStaticOnly = true
			default:
				rc.bad = true
				return &rty{}
			}
		}
	}
	if principal == "" {
		rc.bad = true
		return &rty{}
	}
	var lt string
	def := false
	switch {
	case explicitLt != "":
		lt = rc.lifetime(explicitLt)
	case traitStaticOnly:
		lt = "'static"
	case defaultLt == "ambig":
		rc.bad = true
		return &rty{}
	case defaultLt != "":
		lt = defaultLt
		def = true
	default:
		lt = "'static"
	}
	shape := "dyn " + principal
	if len(argShapes) > 0 {
		shape += "<" + strings.Join(argShapes, ",") + ">"
	}
	return &rty{
		shape:      shape,
		isDyn:      true,
		hasFor:     dynHasFor,
		dynTrait:   principalDef,
		dynDefault: def,
		lts:        []string{lt},
		dynLts:     dynLts,
		args:       dynArgs,
	}
}

// traitLifetimeSuperbound returns "" if the trait has no lifetime superbound,
// "'static" if its only lifetime superbound is `'static`, or "other" otherwise.
func traitLifetimeSuperbound(it *syntax.TraitItem) string {
	kind := ""
	note := func(lt string) {
		if lt == "" {
			return
		}
		if lt == "'static" && (kind == "" || kind == "'static") {
			kind = "'static"
		} else {
			kind = "other"
		}
	}
	for _, b := range it.Supertraits {
		note(b.Lifetime)
	}
	for _, w := range it.Generics.Where {
		if isBareSelfType(w.Type) {
			for _, b := range w.Bounds {
				note(b.Lifetime)
			}
		}
	}
	return kind
}

func (rc *regionCk) pathType(t *syntax.PathType, self *rty, depth int) *rty {
	p := t.Path
	if len(p.Segments) == 0 {
		rc.bad = true
		return &rty{}
	}
	if p.QSelf != nil {
		if at := rc.resolveAssocType(p, self, depth); at != nil {
			return at
		}
		rc.bad = true
		return &rty{}
	}
	last := p.Segments[len(p.Segments)-1]
	if len(p.Segments) == 1 && !p.Global && last.Name == "Self" && last.Args == nil {
		if self == nil {
			return &rty{shape: "Self"} // trait: Self is a type parameter
		}
		return self
	}
	r := &rty{}
	var lts, targs []string
	var rawTypeArgs []syntax.Type
	if last.Args != nil {
		if last.Args.Paren {
			rc.bad = true
			return r
		}
		for _, a := range last.Args.Args {
			switch {
			case a.AssocName != "" || a.Const != nil:
				rc.bad = true
				return r
			case a.Lifetime != "":
				lts = append(lts, rc.lifetime(a.Lifetime))
			default:
				rawTypeArgs = append(rawTypeArgs, a.Type)
			}
		}
	}
	for _, s := range p.Segments[:len(p.Segments)-1] {
		if s.Args != nil {
			rc.bad = true
			return r
		}
	}
	if len(p.Segments) == 1 && !p.Global && last.Args == nil && rc.tparams != nil {
		if sub, ok := rc.tparams[last.Name]; ok {
			return cloneRty(sub)
		}
	}
	name := pathText(p)
	if len(p.Segments) == 1 && (primitiveTypeNames[name] || rc.ck.isGeneric(name)) {
		for _, ta := range rawTypeArgs {
			at := rc.typ(ta, self, depth+1)
			r.args = append(r.args, at)
			targs = append(targs, at.shape)
		}
		r.shape = name + "<" + strings.Join(targs, ",") + ">"
		return r // a primitive or a type parameter: no regions of its own
	}
	var ent any
	rc.ck.quiet(func() { ent = rc.ck.in.resolvePathIn(p, nsType, rc.curMod(), nil) })
	if ta, ok := ent.(*TypeAlias); ok && ta.Item != nil && ta.Item.Type != nil {
		return rc.expandTypeAlias(ta, lts, rawTypeArgs, self, depth)
	}
	d, ok := ent.(*TypeDef)
	if !ok {
		rc.bad = true
		return r
	}
	if d.Mod != nil && d.Mod.Crate == rc.ck.in.g.std {
		for _, ta := range rawTypeArgs {
			at := rc.typ(ta, self, depth+1)
			r.args = append(r.args, at)
			targs = append(targs, at.shape)
		}
		r.shape = name + "<" + strings.Join(targs, ",") + ">"
		if (d.Name == "OccupiedEntry" || d.Name == "VacantEntry") && len(rawTypeArgs) == 2 {
			if len(lts) == 0 {
				lts = []string{rc.newRegion()}
			} else if len(lts) != 1 {
				rc.bad = true
				return r
			}
			r.lts = lts
			r.stdLtCo = true
			r.stdInv = true
			return r
		}
		if !noLifetimeStd[d.Name] || len(lts) > 0 {
			rc.bad = true
		}
		return r
	}
	g := adtGenerics(d)
	if g == nil {
		rc.bad = true
		return r
	}
	var params []syntax.GenericParam
	var typeParamNames []string
	for _, gp := range g.Params {
		switch gp.Kind {
		case syntax.LifetimeParam:
			params = append(params, gp)
		case syntax.TypeParam:
			typeParamNames = append(typeParamNames, gp.Name)
		}
	}
	if len(params) > 1 && len(lts) > 0 && len(lts) != len(params) {
		rc.bad = true
	}
	switch {
	case len(lts) == 0:
		for range params {
			lts = append(lts, rc.newRegion())
		}
	case len(lts) != len(params):
		rc.bad = true
	}
	// Resolve type arguments with RFC 599 object-lifetime defaults from the
	// ADT's `T: 'a` bounds (e.g. `struct Ref<'a, T: 'a + ?Sized>`).
	for i, ta := range rawTypeArgs {
		defLt := ""
		if i < len(typeParamNames) && len(lts) == len(params) {
			defLt = adtParamObjDefaultLt(g, typeParamNames[i], params, lts)
		}
		at := rc.typDef(ta, self, defLt, depth+1)
		r.args = append(r.args, at)
		targs = append(targs, at.shape)
	}
	r.shape = name + "<" + strings.Join(targs, ",") + ">"
	r.lts, r.def = lts, d
	return r
}

// adtParamObjDefaultLt computes the RFC 599 default trait-object lifetime for
// type parameter tpName of an ADT with generics g and instantiated lifetimes lts.
func adtParamObjDefaultLt(g *syntax.Generics, tpName string, ltParams []syntax.GenericParam, lts []string) string {
	var found []string
	addLt := func(lt string) {
		if lt == "" || lt == "'_" {
			return
		}
		for _, x := range found {
			if x == lt {
				return
			}
		}
		found = append(found, lt)
	}
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam && p.Name == tpName {
			for _, b := range p.Bounds {
				if b.Lifetime != "" && len(b.ForLifetimes) == 0 {
					addLt(b.Lifetime)
				}
			}
		}
	}
	for _, w := range g.Where {
		if len(w.ForLifetimes) > 0 {
			continue
		}
		if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && !pt.Path.Global && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == tpName {
			for _, b := range w.Bounds {
				if b.Lifetime != "" && len(b.ForLifetimes) == 0 {
					addLt(b.Lifetime)
				}
			}
		}
	}
	if len(found) == 0 {
		return ""
	}
	if len(found) > 1 {
		return "ambig"
	}
	if found[0] == "'static" {
		return "'static"
	}
	for i, lp := range ltParams {
		if lp.Name == found[0] {
			return lts[i]
		}
	}
	return "ambig"
}

// expandTypeAlias expands `type A<'a, T> = Rhs` with the given lifetime and
// type arguments.
func (rc *regionCk) expandTypeAlias(ta *TypeAlias, lts []string, rawTypeArgs []syntax.Type, self *rty, depth int) *rty {
	var ltParams []string
	var tyParams []syntax.GenericParam
	for _, gp := range ta.Item.Generics.Params {
		switch gp.Kind {
		case syntax.LifetimeParam:
			ltParams = append(ltParams, gp.Name)
		case syntax.TypeParam:
			tyParams = append(tyParams, gp)
		default:
			rc.bad = true
			return &rty{}
		}
	}
	if len(lts) == 0 {
		for range ltParams {
			lts = append(lts, rc.newRegion())
		}
	} else if len(lts) != len(ltParams) {
		rc.bad = true
		return &rty{}
	}
	if len(rawTypeArgs) > len(tyParams) {
		rc.bad = true
		return &rty{}
	}
	tpMap := make(map[string]*rty, len(tyParams))
	for i, gp := range tyParams {
		var argTy syntax.Type
		if i < len(rawTypeArgs) {
			argTy = rawTypeArgs[i]
		} else if gp.Default != nil {
			argTy = gp.Default
		} else {
			rc.bad = true
			return &rty{}
		}
		tpMap[gp.Name] = rc.typ(argTy, self, depth+1)
	}
	ltMap := make(map[string]string, len(ltParams))
	for i, name := range ltParams {
		ltMap[name] = lts[i]
	}
	savedMod, savedTP, savedLP := rc.mod, rc.tparams, rc.ltparams
	rc.mod, rc.tparams, rc.ltparams = ta.Mod, tpMap, ltMap
	res := rc.typ(ta.Item.Type, self, depth+1)
	rc.mod, rc.tparams, rc.ltparams = savedMod, savedTP, savedLP
	res = cloneRty(res)
	res.fromAlias = true
	return res
}

func hasSelfRefViaAlias(t *rty, selfShape string) bool {
	if t == nil {
		return false
	}
	if t.ref && t.elem != nil && t.elem.fromAlias && (t.elem.shape == selfShape || t.elem.shape == "Self") {
		return true
	}
	if t.ref {
		return hasSelfRefViaAlias(t.elem, selfShape)
	}
	for _, a := range t.args {
		if hasSelfRefViaAlias(a, selfShape) {
			return true
		}
	}
	return false
}

// resolveAssocType resolves a concrete associated type `<T as Trait>::Assoc`
// when a unique non-generic impl defines it.
func (rc *regionCk) resolveAssocType(p *syntax.Path, self *rty, depth int) *rty {
	if p.QTrait == nil || len(p.Segments) != 1 || p.Segments[0].Args != nil {
		return nil
	}
	qSelf := rc.typ(p.QSelf, self, depth+1)
	if rc.bad || qSelf.def == nil {
		return nil
	}
	var td *TraitDef
	rc.ck.quiet(func() { td, _ = rc.ck.in.resolvePathIn(p.QTrait, nsType, rc.curMod(), nil).(*TraitDef) })
	if td == nil {
		return nil
	}
	assocName := p.Segments[0].Name
	var found *Impl
	var rhs syntax.Type
	for _, im := range qSelf.def.Impls {
		if im.Trait != td {
			continue
		}
		if len(im.Params) > 0 {
			continue
		}
		if t, ok := im.Types[assocName]; ok {
			if found != nil {
				return nil // ambiguous
			}
			found = im
			rhs = t
		}
	}
	if found == nil || rhs == nil {
		return nil
	}
	savedMod, savedTP, savedLP := rc.mod, rc.tparams, rc.ltparams
	rc.mod, rc.tparams, rc.ltparams = found.Mod, nil, nil
	res := rc.typ(rhs, qSelf, depth+1)
	rc.mod, rc.tparams, rc.ltparams = savedMod, savedTP, savedLP
	return res
}

// adtGenerics returns the generics of a user struct, enum or union.
func adtGenerics(d *TypeDef) *syntax.Generics {
	switch it := d.Item.(type) {
	case *syntax.StructItem:
		return &it.Generics
	case *syntax.EnumItem:
		return &it.Generics
	}
	return nil
}

// implied adds the bounds implied by t being well formed: everything a
// reference points to outlives the reference, and any user ADT's declared and
// field-implied outlives bounds.
func (rc *regionCk) implied(t *rty) {
	rc.impliedSeen(t, nil)
}

func (rc *regionCk) impliedSeen(t *rty, seen map[*TypeDef]bool) {
	if t == nil {
		return
	}
	if t.ref {
		for _, r := range t.elem.regions() {
			rc.outlives[[2]string{r, t.region}] = true
		}
		rc.impliedSeen(t.elem, seen)
		return
	}
	if t.ptr {
		rc.impliedSeen(t.elem, seen)
		return
	}
	if t.fnPtr {
		if !t.hasFor {
			for _, a := range t.args {
				rc.impliedSeen(a, seen)
			}
			rc.impliedSeen(t.elem, seen)
		}
		return
	}
	if t.def != nil && !seen[t.def] {
		if seen == nil {
			seen = map[*TypeDef]bool{}
		}
		seen[t.def] = true
		rc.impliedADT(t, seen)
		delete(seen, t.def)
	}
	for _, a := range t.args {
		rc.impliedSeen(a, seen)
	}
}

// impliedADT adds lifetime outlives bounds implied by a user ADT instantiation
// t (explicit `'b: 'a` / `T: 'a` bounds on the ADT definition and `&'a ...`
// references in its fields).
func (rc *regionCk) impliedADT(t *rty, seen map[*TypeDef]bool) {
	g := adtGenerics(t.def)
	if g == nil {
		return
	}
	ltMap := map[string]string{}
	tpMap := map[string]*rty{}
	li, ti := 0, 0
	for _, gp := range g.Params {
		switch gp.Kind {
		case syntax.LifetimeParam:
			if li < len(t.lts) {
				ltMap[gp.Name] = t.lts[li]
			}
			li++
		case syntax.TypeParam:
			if ti < len(t.args) {
				tpMap[gp.Name] = t.args[ti]
			}
			ti++
		}
	}
	mapLt := func(lt string) string {
		if lt == "'static" {
			return "'static"
		}
		return ltMap[lt]
	}
	// Declared bounds on ADT params and where clauses.
	for _, gp := range g.Params {
		switch gp.Kind {
		case syntax.LifetimeParam:
			if lhs := mapLt(gp.Name); lhs != "" {
				for _, b := range gp.Bounds {
					if rhs := mapLt(b.Lifetime); rhs != "" {
						rc.outlives[[2]string{lhs, rhs}] = true
					}
				}
			}
		case syntax.TypeParam:
			if arg := tpMap[gp.Name]; arg != nil {
				for _, b := range gp.Bounds {
					if rhs := mapLt(b.Lifetime); rhs != "" {
						for _, r := range arg.regions() {
							rc.outlives[[2]string{r, rhs}] = true
						}
					}
				}
			}
		}
	}
	for _, w := range g.Where {
		if len(w.ForLifetimes) > 0 {
			continue
		}
		if w.Lifetime != "" {
			if lhs := mapLt(w.Lifetime); lhs != "" {
				for _, b := range w.Bounds {
					if rhs := mapLt(b.Lifetime); rhs != "" {
						rc.outlives[[2]string{lhs, rhs}] = true
					}
				}
			}
		} else if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && !pt.Path.Global && len(pt.Path.Segments) == 1 {
			if arg := tpMap[pt.Path.Segments[0].Name]; arg != nil {
				for _, b := range w.Bounds {
					if rhs := mapLt(b.Lifetime); rhs != "" {
						for _, r := range arg.regions() {
							rc.outlives[[2]string{r, rhs}] = true
						}
					}
				}
			}
		}
	}
	// Field-implied bounds (`&'a T` in an ADT field implies `T: 'a`).
	for _, fs := range adtFieldLists(t.def) {
		for _, f := range fs {
			sub := &regionCk{ck: rc.ck, mod: t.def.Mod, anon: map[string]bool{}, fresh: 1 << 20, tparams: tpMap, ltparams: ltMap}
			ft := sub.typ(f.Type, nil, 0)
			if !sub.bad {
				rc.impliedSeen(ft, seen)
			}
		}
	}
}

func (rc *regionCk) declared(g *syntax.Generics) {
	if rc.sigLts == nil {
		rc.sigLts = map[string]bool{"'static": true}
	}
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			rc.sigLts[p.Name] = true
			for _, b := range p.Bounds {
				if b.Lifetime != "" {
					rc.outlives[[2]string{p.Name, b.Lifetime}] = true
				}
			}
		}
	}
	for _, w := range g.Where {
		if w.Lifetime != "" && len(w.ForLifetimes) == 0 {
			for _, b := range w.Bounds {
				if b.Lifetime != "" {
					rc.outlives[[2]string{w.Lifetime, b.Lifetime}] = true
				}
			}
		}
	}
}

// outlive reports whether a: b follows from the known facts.
func (rc *regionCk) outlive(a, b string) bool {
	if a == b || a == "'static" {
		return true
	}
	seen := map[string]bool{a: true}
	stack := []string{a}
	for len(stack) > 0 {
		x := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for k := range rc.outlives {
			if k[0] != x || seen[k[1]] {
				continue
			}
			if k[1] == b || k[1] == "'static" {
				return true
			}
			seen[k[1]] = true
			stack = append(stack, k[1])
		}
	}
	return false
}

// regionCheck checks the body of a function with signature sig.
func (ck *checker) regionCheck(sig *syntax.FnSig, body *syntax.BlockExpr) {
	// An async fn's returned values are its future's output, checked
	// against the written return type as for a plain fn.
	if body == nil {
		return
	}
	rc := &regionCk{ck: ck, anon: map[string]bool{}, paramOf: map[string]string{},
		outlives: map[[2]string]bool{}, vars: map[string]*rty{}, sigLts: map[string]bool{"'static": true}}
	for _, g := range ck.genericDecls {
		rc.declared(g)
	}
	// The impl's self type, converted once: its elided lifetimes are
	// single regions of the impl, shared by every mention of Self.
	selfTy := &rty{shape: "Self"}
	if ck.implSelf != nil {
		selfTy = rc.typ(ck.implSelf, nil, 0)
		rc.implied(selfTy)
	}
	rc.selfTy = selfTy
	var self *rty
	if sp := sig.SelfParam; sp != nil {
		switch {
		case sp.Type != nil:
			self = rc.typ(sp.Type, selfTy, 0)
		case sp.Ref:
			self = &rty{ref: true, mut: sp.Mut, region: rc.lifetime(sp.Lifetime), elem: selfTy, shape: "&" + selfTy.shape}
		default:
			self = selfTy
		}
	}
	var inputs []string
	selfViaAlias := self != nil && sig.SelfParam != nil && sig.SelfParam.Type != nil && hasSelfRefViaAlias(self, selfTy.shape)
	if self != nil {
		rc.implied(self)
		if !selfViaAlias {
			inputs = append(inputs, self.inputRegions()...)
		}
		rc.vars["self"] = self
	}
	for _, p := range sig.Params {
		t := rc.typ(p.Type, selfTy, 0)
		rc.implied(t)
		inputs = append(inputs, t.inputRegions()...)
		rc.bindParamPat(p.Pat, t)
	}
	if rc.bad {
		return
	}
	// Elided lifetimes of the return type.
	elided := ""
	switch {
	case self != nil && !selfViaAlias && selfRefRegion(self, selfTy.shape) != "":
		// `&self`, `self: &Self`, `Box<&Self>`, `Pin<&mut Self>`, ...:
		// elided lifetimes of the result are the receiver's.
		elided = selfRefRegion(self, selfTy.shape)
	case len(inputs) == 1:
		elided = inputs[0]
	}
	fresh := rc.fresh
	ret := rc.typ(sig.Ret, selfTy, 0)
	if rc.bad {
		return
	}
	for _, r := range ret.regions() {
		if n, err := strconv.Atoi(strings.TrimPrefix(r, "'")); err == nil && n > fresh {
			if elided == "" {
				return // elision fails: E0106 is reported elsewhere
			}
			rc.rename(ret, r, elided)
		}
	}
	rc.implied(ret)
	rc.dropMacroNames(body)
	rc.walkBlock(body, ret, ret)
	// Two named regions required to outlive each other must be the same:
	// rustc adds a summary at the function's name.
	for p := range rc.errPairs {
		if !rc.anon[p[0]] && !rc.anon[p[1]] && rc.errPairs[[2]string{p[1], p[0]}] && sig.NamePos.Line > 0 {
			ck.errorf(sig.NamePos, "", "one or more lifetime errors were found in this item")
			break
		}
	}
}

// bindParamPat binds a parameter pattern (simple ident, tuple, `&`/`&mut`,
// `ref`/`ref mut`) into rc.vars and records its anonymous regions in
// rc.paramOf for E0621.
func (rc *regionCk) bindParamPat(pat syntax.Pat, t *rty) {
	rc.bindPat(pat, t, nil, true)
}

func (rc *regionCk) bindPat(pat syntax.Pat, t *rty, outerRef *rty, isParam bool) {
	if pat == nil || t == nil {
		return
	}
	switch p := pat.(type) {
	case *syntax.IdentPat:
		if p.Sub != nil {
			delete(rc.vars, p.Name)
			return
		}
		if p.ByRef {
			if outerRef != nil {
				if p.Mut && !outerRef.mut {
					delete(rc.vars, p.Name)
					return
				}
				rt := &rty{ref: true, mut: p.Mut, region: outerRef.region, elem: t, shape: "&" + t.shape}
				rc.vars[p.Name] = rt
				if isParam {
					for _, r := range rt.regions() {
						if rc.anon[r] {
							rc.paramOf[r] = p.Name
						}
					}
				}
			} else if !p.Mut && !isParam {
				// `let (ref y, _): (&'a u32, u32) = ...`: local stack ref;
				// mark localRef so only dereferencing `*y` is judged.
				rt := &rty{ref: true, mut: false, region: rc.newRegion(), elem: t, shape: "&" + t.shape, localRef: true}
				rc.vars[p.Name] = rt
			} else {
				delete(rc.vars, p.Name)
			}
			return
		}
		if !isParam && p.Mut && t.localRef {
			delete(rc.vars, p.Name)
			return
		}
		rc.vars[p.Name] = t
		if isParam {
			for _, r := range t.regions() {
				if rc.anon[r] {
					rc.paramOf[r] = p.Name
				}
			}
		}
	case *syntax.RefPat:
		if t.ref && t.elem != nil && (!p.Mut || t.mut) {
			rc.bindPat(p.Elem, t.elem, t, isParam)
		}
	case *syntax.TuplePat:
		// Match ergonomics: dereference shared/mut refs when matching a tuple pattern.
		cur, oref := t, outerRef
		for cur.ref && cur.elem != nil {
			if oref == nil || !cur.mut {
				oref = cur
			}
			cur = cur.elem
		}
		if !cur.ref && cur.def == nil && strings.HasPrefix(cur.shape, "(") && len(p.Elems) == len(cur.args) {
			for i, el := range p.Elems {
				if oref != nil {
					// Match ergonomics binds inner idents by reference with oref's lifetime.
					rc.bindPatDefaultRef(el, cur.args[i], oref, isParam)
				} else {
					rc.bindPat(el, cur.args[i], outerRef, isParam)
				}
			}
		}
	}
}

// bindPatDefaultRef binds pat under match ergonomics where the default binding
// mode is `ref` / `ref mut` with region oref.region.
func (rc *regionCk) bindPatDefaultRef(pat syntax.Pat, t *rty, oref *rty, isParam bool) {
	if pat == nil || t == nil || oref == nil {
		return
	}
	switch p := pat.(type) {
	case *syntax.IdentPat:
		if p.Sub != nil {
			delete(rc.vars, p.Name)
			return
		}
		mut := oref.mut
		if p.ByRef {
			mut = p.Mut
		}
		rt := &rty{ref: true, mut: mut, region: oref.region, elem: t, shape: "&" + t.shape, localRef: oref.localRef}
		rc.vars[p.Name] = rt
	case *syntax.TuplePat:
		cur, curRef := t, oref
		for cur.ref && cur.elem != nil {
			if !cur.mut {
				// Copying out a shared reference `&'a T` behind `&'local` yields lifetime `'a`.
				curRef = cur
			}
			cur = cur.elem
		}
		if !cur.ref && cur.def == nil && strings.HasPrefix(cur.shape, "(") && len(p.Elems) == len(cur.args) {
			for i, el := range p.Elems {
				rc.bindPatDefaultRef(el, cur.args[i], curRef, isParam)
			}
		}
	}
}

// rename replaces region from by to in t.
func (rc *regionCk) rename(t *rty, from, to string) {
	if t == nil {
		return
	}
	if t.ref && t.region == from {
		t.region = to
	}
	for i, l := range t.lts {
		if l == from {
			t.lts[i] = to
		}
	}
	for i, l := range t.dynLts {
		if l == from {
			t.dynLts[i] = to
		}
	}
	if t.elem != nil {
		rc.rename(t.elem, from, to)
	}
	for _, a := range t.args {
		rc.rename(a, from, to)
	}
}

// selfRefRegion returns the region of the first reference to the impl's
// self type (of shape selfShape, or Self) in a receiver type t, or "".
func selfRefRegion(t *rty, selfShape string) string {
	if t == nil {
		return ""
	}
	if t.ref && t.elem != nil && !t.elem.fromAlias && (t.elem.shape == selfShape || t.elem.shape == "Self") {
		return t.region
	}
	if t.ref {
		return selfRefRegion(t.elem, selfShape)
	}
	for _, a := range t.args {
		if r := selfRefRegion(a, selfShape); r != "" {
			return r
		}
	}
	return ""
}

// dropMacroNames drops parameters whose names appear inside macro calls in
// body, since macro expansions may shadow them.
func (rc *regionCk) dropMacroNames(body *syntax.BlockExpr) {
	visitSyntax(body, func(n any) bool {
		if mc, ok := n.(*syntax.MacroCall); ok {
			for _, t := range mc.Tokens {
				if t.Kind == syntax.Ident {
					delete(rc.vars, t.Text)
				}
			}
			return false
		}
		return true
	})
}

func cloneVars(m map[string]*rty) map[string]*rty {
	out := make(map[string]*rty, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func dropPatNames(vars map[string]*rty, pat syntax.Pat) {
	visitSyntax(pat, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok {
			delete(vars, ip.Name)
		}
		return true
	})
}

// walkBlock walks a block in lexical statement order, maintaining scoped
// bindings in rc.vars. tailTo, when non-nil, is the expected type of the
// block's tail expression (the function's return type).
func (rc *regionCk) walkBlock(b *syntax.BlockExpr, ret, tailTo *rty) {
	if b == nil || b.Async || b.Const {
		return
	}
	saved := cloneVars(rc.vars)
	defer func() { rc.vars = saved }()
	for i, st := range b.Stmts {
		switch s := st.(type) {
		case *syntax.ItemStmt:
			continue
		case *syntax.LetStmt:
			if !rc.ck.in.cfgAttrs(s.Attrs) {
				continue
			}
			if s.Init != nil {
				rc.walkExpr(s.Init, ret, nil)
			}
			if s.Else != nil {
				rc.walkBlock(s.Else, ret, nil)
			}
			rc.annotation(s)
			rc.bindLocalLet(s)
		case *syntax.ExprStmt:
			isTail := i == len(b.Stmts)-1 && !s.Semi && tailTo != nil && b.Label == ""
			rc.walkExpr(s.Expr, ret, func() *rty {
				if isTail {
					return tailTo
				}
				return nil
			}())
		}
	}
}

// bindLocalLet updates rc.vars for a local `let` statement. Shadowed names are
// always removed before attempting to bind a certain type.
func (rc *regionCk) bindLocalLet(s *syntax.LetStmt) {
	// Always drop existing bindings for names introduced by s.Pat first.
	dropPatNames(rc.vars, s.Pat)
	if s.Else != nil {
		return
	}
	// Case 1: explicit type annotation with all regions known (non-elided).
	if s.Type != nil {
		saved, fresh := rc.bad, rc.fresh
		t := rc.typ(s.Type, rc.selfTy, 0)
		bad := rc.bad
		rc.bad = saved
		if !bad && len(t.regions()) > 0 {
			allKnown := true
			for _, r := range t.regions() {
				if n, err := strconv.Atoi(strings.TrimPrefix(r, "'")); err == nil && n > fresh || rc.anon[r] {
					allKnown = false
					break
				}
			}
			if allKnown {
				rc.bindPat(s.Pat, t, nil, false)
				return
			}
		}
	}
	if s.Init == nil {
		return
	}
	// Case 2: `let ref [mut] x = place` rooted in a known parameter/local reference.
	if ip, ok := s.Pat.(*syntax.IdentPat); ok && ip.ByRef && ip.Sub == nil {
		if regs, pt, shared, ok := rc.place(s.Init); ok && len(regs) > 0 && (!ip.Mut || !shared) {
			rt := &rty{ref: true, mut: ip.Mut, region: regs[len(regs)-1], elem: pt, shape: "&" + pt.shape}
			rc.vars[ip.Name] = rt
		}
		return
	}
	// Case 3: immutable `let x = init` or `let x: PartialTy = init` where init
	// has a single certain inferred type (and `x` is not declared `mut`).
	if ip, ok := s.Pat.(*syntax.IdentPat); ok && !ip.ByRef && !ip.Mut && ip.Sub == nil {
		if rc.fnLocals != nil {
			delete(rc.fnLocals, ip.Name)
		}
		if s.Type == nil {
			if pe, ok := unparenExpr(s.Init).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil {
				var ent any
				rc.ck.quiet(func() { ent = rc.ck.in.resolvePathIn(pe.Path, nsValue, rc.curMod(), nil) })
				if fd, ok := ent.(*FnDef); ok {
					if rc.fnLocals == nil {
						rc.fnLocals = map[string]*FnDef{}
					}
					rc.fnLocals[ip.Name] = fd
				}
			}
		}
		if inferred := rc.inferExpr(s.Init); inferred != nil {
			if s.Type != nil {
				// Only propagate if the annotation has the same shape.
				saved := rc.bad
				at := rc.typ(s.Type, rc.selfTy, 0)
				bad := rc.bad
				rc.bad = saved
				if bad || at.shape != inferred.shape {
					return
				}
			}
			rc.vars[ip.Name] = inferred
		}
	}
}

// inferExpr returns a single certain *rty for e (used for immutable local `let`
// bindings and match scrutinees), or nil when uncertain.
func (rc *regionCk) inferExpr(e syntax.Expr) *rty {
	e = unparenExpr(e)
	if vs := rc.value(e, nil); len(vs) == 1 && len(vs[0].bounds) == 0 {
		return vs[0].t
	}
	switch e := e.(type) {
	case *syntax.StructExpr:
		return rc.inferStructExpr(e)
	case *syntax.TupleExpr:
		r := &rty{shape: "("}
		for _, el := range e.Elems {
			et := rc.inferExpr(el)
			if et == nil {
				return nil
			}
			r.args = append(r.args, et)
			r.shape += et.shape + ","
		}
		r.shape += ")"
		return r
	case *syntax.RefExpr:
		if e.Raw {
			return nil
		}
		// `&local` where local is a known var (e.g. `match (&t,) { ... }`).
		if et := rc.inferExpr(e.X); et != nil {
			return &rty{ref: true, mut: e.Mut, region: rc.newRegion(), elem: et, shape: "&" + et.shape, localRef: true}
		}
	}
	return nil
}

// inferStructExpr infers the instantiated *rty of a struct literal `S { .. }`
// when every lifetime and type parameter of S is uniquely determined by fields.
func (rc *regionCk) inferStructExpr(s *syntax.StructExpr) *rty {
	if s.Path == nil || s.Base != nil {
		return nil
	}
	var d *TypeDef
	if p := s.Path; len(p.Segments) == 1 && !p.Global && p.Segments[0].Name == "Self" && rc.ck.selfTy.known() {
		d = rc.ck.selfTy.Def
	} else {
		rc.ck.quiet(func() { d, _ = rc.ck.in.resolvePathIn(s.Path, nsType, rc.curMod(), nil).(*TypeDef) })
	}
	if d == nil || d.Kind != TDStruct {
		return nil
	}
	g := adtGenerics(d)
	if g == nil {
		return nil
	}
	var ltParams, tyParams []string
	for _, gp := range g.Params {
		switch gp.Kind {
		case syntax.LifetimeParam:
			ltParams = append(ltParams, gp.Name)
		case syntax.TypeParam:
			tyParams = append(tyParams, gp.Name)
		default:
			return nil
		}
	}
	if len(ltParams) == 0 {
		return nil
	}
	inferredLt := map[string]string{}
	inferredTy := map[string]*rty{}
	var unify func(pat syntax.Type, actual *rty)
	unify = func(pat syntax.Type, actual *rty) {
		if pat == nil || actual == nil {
			return
		}
		switch pt := unparenType(pat).(type) {
		case *syntax.RefType:
			if actual.ref && actual.elem != nil {
				if pt.Lifetime != "" && pt.Lifetime != "'_" && pt.Lifetime != "'static" {
					if prev, ok := inferredLt[pt.Lifetime]; !ok {
						inferredLt[pt.Lifetime] = actual.region
					} else if prev != actual.region {
						inferredLt[pt.Lifetime] = "" // conflict
					}
				}
				unify(pt.Elem, actual.elem)
			}
		case *syntax.PathType:
			if pt.Path != nil && pt.Path.QSelf == nil && !pt.Path.Global && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil {
				name := pt.Path.Segments[0].Name
				for _, tp := range tyParams {
					if tp == name {
						if _, ok := inferredTy[name]; !ok {
							inferredTy[name] = actual
						}
						return
					}
				}
			}
		}
	}
	for _, fi := range s.Fields {
		j, ok := d.FieldIdx[fi.Name]
		if !ok {
			continue
		}
		ft := rc.inferExpr(fi.Value)
		if ft == nil {
			continue
		}
		unify(d.Fields[j].Type, ft)
	}
	lts := make([]string, len(ltParams))
	for i, name := range ltParams {
		if r := inferredLt[name]; r != "" {
			lts[i] = r
		} else {
			return nil
		}
	}
	args := make([]*rty, len(tyParams))
	targs := make([]string, len(tyParams))
	for i, name := range tyParams {
		if at := inferredTy[name]; at != nil {
			args[i] = at
			targs[i] = at.shape
		} else {
			return nil
		}
	}
	return &rty{
		shape: d.Name + "<" + strings.Join(targs, ",") + ">",
		lts:   lts,
		args:  args,
		def:   d,
	}
}

// walkExpr walks an expression outside closures/nested items/macros/async/const
// blocks, applying checks and flowing tail expressions into tailTo when set.
func (rc *regionCk) walkExpr(e syntax.Expr, ret, tailTo *rty) {
	if e == nil {
		return
	}
	switch n := e.(type) {
	case *syntax.ClosureExpr, *syntax.MacroExpr:
		return
	case *syntax.ParenExpr:
		rc.walkExpr(n.X, ret, tailTo)
		return
	case *syntax.BlockExpr:
		rc.walkBlock(n, ret, tailTo)
		return
	case *syntax.IfExpr:
		rc.walkExpr(n.Cond, ret, nil)
		rc.walkBlock(n.Then, ret, tailTo)
		if n.Else != nil {
			rc.walkExpr(n.Else, ret, tailTo)
		}
		return
	case *syntax.MatchExpr:
		rc.walkExpr(n.X, ret, nil)
		scrutRegs, scrutPlaceTy, scrutShared, scrutIsPlace := rc.place(n.X)
		scrutInferred := rc.inferExpr(n.X)
		for _, a := range n.Arms {
			if !rc.ck.in.cfgAttrs(a.Attrs) {
				continue
			}
			saved := cloneVars(rc.vars)
			dropPatNames(rc.vars, a.Pat)
			// Bind `ref [mut] x` match arm pattern on a place scrutinee.
			armAt := syntax.Pos{}
			if ip, ok := a.Pat.(*syntax.IdentPat); ok && ip.ByRef && ip.Sub == nil && scrutIsPlace && len(scrutRegs) > 0 && (!ip.Mut || !scrutShared) {
				rc.vars[ip.Name] = &rty{ref: true, mut: ip.Mut, region: scrutRegs[len(scrutRegs)-1], elem: scrutPlaceTy, shape: "&" + scrutPlaceTy.shape}
				if _, isBlk := unparenExpr(a.Body).(*syntax.BlockExpr); !isBlk {
					armAt = startPos(n)
				}
			} else if scrutInferred != nil {
				rc.bindPat(a.Pat, scrutInferred, nil, false)
			}
			if a.Guard != nil {
				rc.walkExpr(a.Guard, ret, nil)
			}
			if armAt.Line > 0 && tailTo != nil {
				rc.flow(a.Body, tailTo, "return", armAt)
				rc.walkExpr(a.Body, ret, nil)
			} else {
				rc.walkExpr(a.Body, ret, tailTo)
			}
			rc.vars = saved
		}
		return
	}
	// If this expression is a tail expression of the function, flow it into tailTo.
	if tailTo != nil {
		rc.flow(e, tailTo, "return", syntax.Pos{})
	}
	switch n := e.(type) {
	case *syntax.ReturnExpr:
		if n.X != nil {
			rc.flow(n.X, ret, "return", syntax.Pos{})
			rc.walkExpr(n.X, ret, nil)
		}
	case *syntax.MethodCallExpr:
		rc.push(n)
		rc.checkMethodCall(n, nil, "argument", startPos(n))
		rc.walkExpr(n.Recv, ret, nil)
		for _, a := range n.Args {
			rc.walkExpr(a, ret, nil)
		}
	case *syntax.CallExpr:
		rc.pushUFCS(n)
		rc.checkStandaloneCtor(n)
		rc.checkFnCall(n, nil, "argument", startPos(n))
		rc.walkExpr(n.Fn, ret, nil)
		for _, a := range n.Args {
			rc.walkExpr(a, ret, nil)
		}
	case *syntax.PathExpr:
		rc.checkAssocConstPath(n)
	case *syntax.AssignExpr:
		if n.Op == "=" {
			rc.assign(n)
		}
		rc.walkExpr(n.L, ret, nil)
		rc.walkExpr(n.R, ret, nil)
	case *syntax.CastExpr:
		rc.checkCast(n)
		rc.walkExpr(n.X, ret, nil)
	case *syntax.StructExpr:
		rc.checkStandaloneStruct(n)
		for _, f := range n.Fields {
			rc.walkExpr(f.Value, ret, nil)
		}
		if n.Base != nil {
			rc.walkExpr(n.Base, ret, nil)
		}
	case *syntax.BinaryExpr:
		switch n.Op {
		case "==", "!=", "<", "<=", ">", ">=":
			rc.comparePtrs(n)
		}
		rc.walkExpr(n.L, ret, nil)
		rc.walkExpr(n.R, ret, nil)
	case *syntax.UnaryExpr:
		rc.walkExpr(n.X, ret, nil)
	case *syntax.RefExpr:
		rc.walkExpr(n.X, ret, nil)
	case *syntax.FieldExpr:
		rc.walkExpr(n.X, ret, nil)
	case *syntax.IndexExpr:
		rc.walkExpr(n.X, ret, nil)
		rc.walkExpr(n.Index, ret, nil)
	case *syntax.TupleExpr:
		for _, el := range n.Elems {
			rc.walkExpr(el, ret, nil)
		}
	case *syntax.ArrayExpr:
		for _, el := range n.Elems {
			rc.walkExpr(el, ret, nil)
		}
	case *syntax.ArrayRepeatExpr:
		rc.walkExpr(n.Elem, ret, nil)
		rc.walkExpr(n.Len, ret, nil)
	case *syntax.LoopExpr:
		rc.walkBlock(n.Body, ret, nil)
	case *syntax.WhileExpr:
		rc.walkExpr(n.Cond, ret, nil)
		rc.walkBlock(n.Body, ret, nil)
	case *syntax.ForExpr:
		rc.walkExpr(n.Iter, ret, nil)
		saved := cloneVars(rc.vars)
		dropPatNames(rc.vars, n.Pat)
		rc.walkBlock(n.Body, ret, nil)
		rc.vars = saved
	case *syntax.BreakExpr:
		rc.walkExpr(n.X, ret, nil)
	case *syntax.TryExpr:
		rc.walkExpr(n.X, ret, nil)
	case *syntax.AwaitExpr:
		rc.walkExpr(n.X, ret, nil)
	case *syntax.RangeExpr:
		rc.walkExpr(n.Lo, ret, nil)
		rc.walkExpr(n.Hi, ret, nil)
	case *syntax.LetExpr:
		rc.walkExpr(n.X, ret, nil)
	}
}

// pushUFCS checks `Vec::push(v, x)` / `Vec::insert(v, i, x)` on a `&mut Vec<T>`
// parameter or tracked local.
func (rc *regionCk) pushUFCS(c *syntax.CallExpr) {
	pe, ok := unparenExpr(c.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) < 2 {
		return
	}
	n := len(pe.Path.Segments)
	if pe.Path.Segments[n-2].Name != "Vec" {
		return
	}
	method := pe.Path.Segments[n-1].Name
	var recv, arg syntax.Expr
	switch {
	case method == "push" && len(c.Args) == 2:
		recv, arg = c.Args[0], c.Args[1]
	case method == "insert" && len(c.Args) == 3:
		recv, arg = c.Args[0], c.Args[2]
	default:
		return
	}
	t := rc.param(recv)
	if t == nil || t.ref && !t.mut {
		return
	}
	v := t
	if t.ref {
		v = t.elem
	}
	if !strings.HasPrefix(v.shape, "Vec<") || len(v.args) != 1 || v.def != nil {
		return
	}
	rc.flow(arg, v.args[0], "argument", startPos(c))
}

// annotation checks well-formedness of T and checks the initializer of
// `let p: T = init` against T when every region of T is a lifetime of the
// signature (named or 'static): an elided one is the local's own, inferred.
func (rc *regionCk) annotation(s *syntax.LetStmt) {
	if s.Type == nil || !rc.ck.in.cfgAttrs(s.Attrs) {
		return
	}
	rc.checkTypeWF(s.Type, typePos(s.Type))
	if s.Init == nil || s.Else != nil {
		return
	}
	saved, fresh := rc.bad, rc.fresh
	t := rc.typ(s.Type, rc.selfTy, 0)
	bad := rc.bad
	rc.bad = saved
	if bad || len(t.regions()) == 0 {
		return
	}
	for _, r := range t.regions() {
		if n, err := strconv.Atoi(strings.TrimPrefix(r, "'")); err == nil && n > fresh || rc.anon[r] {
			return
		}
	}
	mode := vCo
	if regionPatHasRefMut(s.Pat) {
		// Taking a `ref mut` binding borrows the initializer mutably in place,
		// so the annotated type is invariant with respect to the initializer.
		mode = vInv
	}
	rc.flowMode(s.Init, t, mode, "type annotation", typePos(s.Type))
}

// regionPatHasRefMut reports whether pat takes any `ref mut` binding directly
// on the matched place (outside `&`/`&mut` dereference patterns).
func regionPatHasRefMut(pat syntax.Pat) bool {
	switch p := pat.(type) {
	case *syntax.IdentPat:
		return (p.ByRef && p.Mut) || (p.Sub != nil && regionPatHasRefMut(p.Sub))
	case *syntax.TuplePat:
		for _, el := range p.Elems {
			if regionPatHasRefMut(el) {
				return true
			}
		}
	case *syntax.TupleStructPat:
		for _, el := range p.Elems {
			if regionPatHasRefMut(el) {
				return true
			}
		}
	case *syntax.StructPat:
		for _, f := range p.Fields {
			if regionPatHasRefMut(f.Pat) {
				return true
			}
		}
	case *syntax.SlicePat:
		for _, el := range p.Elems {
			if regionPatHasRefMut(el) {
				return true
			}
		}
	case *syntax.OrPat:
		for _, el := range p.Alts {
			if regionPatHasRefMut(el) {
				return true
			}
		}
	}
	return false
}

// checkTypeWF checks `&'r T` well-formedness inside a written type in a fn
// body: every free signature lifetime `'q` in T must outlive `'r`.
func (rc *regionCk) checkTypeWF(t syntax.Type, pos syntax.Pos) {
	var walk func(t syntax.Type, bound map[string]bool)
	walk = func(t syntax.Type, bound map[string]bool) {
		switch t := t.(type) {
		case nil:
		case *syntax.ParenType:
			walk(t.Elem, bound)
		case *syntax.RefType:
			if t.Lifetime != "" && t.Lifetime != "'_" && rc.sigLts[t.Lifetime] && !bound[t.Lifetime] {
				for _, q := range freeNamedLifetimes(t.Elem, bound, rc.sigLts) {
					if !rc.outlive(q, t.Lifetime) {
						rc.regionErr(pos, "type annotation", q, t.Lifetime)
					}
				}
			}
			walk(t.Elem, bound)
		case *syntax.PtrType:
			walk(t.Elem, bound)
		case *syntax.SliceType:
			walk(t.Elem, bound)
		case *syntax.ArrayType:
			walk(t.Elem, bound)
		case *syntax.TupleType:
			for _, e := range t.Elems {
				walk(e, bound)
			}
		case *syntax.FnPtrType:
			b2 := addBoundLts(bound, t.ForLifetimes)
			for _, p := range t.Params {
				walk(p, b2)
			}
			walk(t.Ret, b2)
		case *syntax.DynTraitType:
			for _, b := range t.Bounds {
				b2 := addBoundLts(bound, b.ForLifetimes)
				if b.Trait != nil {
					walkPathWF(b.Trait, b2, walk)
				}
			}
		case *syntax.PathType:
			if t.Path != nil {
				walkPathWF(t.Path, bound, walk)
			}
		}
	}
	walk(t, nil)
}

func walkPathWF(p *syntax.Path, bound map[string]bool, walk func(syntax.Type, map[string]bool)) {
	if p.QSelf != nil {
		walk(p.QSelf, bound)
	}
	if p.QTrait != nil {
		walkPathWF(p.QTrait, bound, walk)
	}
	for _, seg := range p.Segments {
		if seg.Args == nil {
			continue
		}
		for _, inp := range seg.Args.Inputs {
			walk(inp, bound)
		}
		if seg.Args.Output != nil {
			walk(seg.Args.Output, bound)
		}
		for _, a := range seg.Args.Args {
			if a.Type != nil {
				walk(a.Type, bound)
			}
		}
	}
}

func addBoundLts(bound map[string]bool, extra []string) map[string]bool {
	if len(extra) == 0 {
		return bound
	}
	m := make(map[string]bool, len(bound)+len(extra))
	for k, v := range bound {
		m[k] = v
	}
	for _, l := range extra {
		m[l] = true
	}
	return m
}

// freeNamedLifetimes collects all signature lifetimes occurring free in t
// (skipping lifetimes bound by `for<...>`).
func freeNamedLifetimes(t syntax.Type, bound, sigLts map[string]bool) []string {
	var out []string
	seen := map[string]bool{}
	add := func(l string) {
		if l != "" && l != "'_" && sigLts[l] && !bound[l] && !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	var walk func(t syntax.Type, b map[string]bool)
	walk = func(t syntax.Type, b map[string]bool) {
		switch t := t.(type) {
		case nil:
		case *syntax.ParenType:
			walk(t.Elem, b)
		case *syntax.RefType:
			add(t.Lifetime)
			walk(t.Elem, b)
		case *syntax.PtrType:
			walk(t.Elem, b)
		case *syntax.SliceType:
			walk(t.Elem, b)
		case *syntax.ArrayType:
			walk(t.Elem, b)
		case *syntax.TupleType:
			for _, e := range t.Elems {
				walk(e, b)
			}
		case *syntax.FnPtrType:
			b2 := addBoundLts(b, t.ForLifetimes)
			for _, p := range t.Params {
				walk(p, b2)
			}
			walk(t.Ret, b2)
		case *syntax.DynTraitType:
			for _, bd := range t.Bounds {
				b2 := addBoundLts(b, bd.ForLifetimes)
				if bd.Lifetime != "" && !b2[bd.Lifetime] {
					add(bd.Lifetime)
				}
				if bd.Trait != nil {
					for _, seg := range bd.Trait.Segments {
						if seg.Args == nil {
							continue
						}
						for _, inp := range seg.Args.Inputs {
							walk(inp, b2)
						}
						if seg.Args.Output != nil {
							walk(seg.Args.Output, b2)
						}
						for _, a := range seg.Args.Args {
							if a.Lifetime != "" && !b2[a.Lifetime] {
								add(a.Lifetime)
							}
							if a.Type != nil {
								walk(a.Type, b2)
							}
						}
					}
				}
			}
		case *syntax.PathType:
			if t.Path == nil {
				return
			}
			if t.Path.QSelf != nil {
				walk(t.Path.QSelf, b)
			}
			if t.Path.QTrait != nil {
				for _, seg := range t.Path.QTrait.Segments {
					if seg.Args != nil {
						for _, a := range seg.Args.Args {
							if a.Lifetime != "" && !b[a.Lifetime] {
								add(a.Lifetime)
							}
							if a.Type != nil {
								walk(a.Type, b)
							}
						}
					}
				}
			}
			for _, seg := range t.Path.Segments {
				if seg.Args == nil {
					continue
				}
				for _, inp := range seg.Args.Inputs {
					walk(inp, b)
				}
				if seg.Args.Output != nil {
					walk(seg.Args.Output, b)
				}
				for _, a := range seg.Args.Args {
					if a.Lifetime != "" && !b[a.Lifetime] {
						add(a.Lifetime)
					}
					if a.Type != nil {
						walk(a.Type, b)
					}
				}
			}
		}
	}
	walk(t, bound)
	return out
}

var syntaxPkg = reflect.TypeOf(syntax.Pos{}).PkgPath()

// VisitSyntax is visitSyntax for other packages (MIR lowering).
func VisitSyntax(root any, visit func(n any) bool) { visitSyntax(root, visit) }

// visitSyntax calls visit on every pointer node of the syntax tree under
// root, once each, descending into a node's children when visit returns
// true. Values of other packages (interpreter caches hung on nodes) and
// tokens are not entered.
func visitSyntax(root any, visit func(n any) bool) {
	seen := map[uintptr]bool{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Pointer:
			if v.IsNil() || v.Type().Elem().PkgPath() != syntaxPkg || seen[v.Pointer()] {
				return
			}
			seen[v.Pointer()] = true
			if visit(v.Interface()) {
				walk(v.Elem())
			}
		case reflect.Struct:
			if v.Type().PkgPath() != syntaxPkg || v.Type() == reflect.TypeOf(syntax.Token{}) {
				return
			}
			for i := 0; i < v.NumField(); i++ {
				if v.Type().Field(i).IsExported() {
					walk(v.Field(i))
				}
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(root))
}

// value returns the types (with regions) of the values e may evaluate to
// that are certain; uncertain branches are left out.
func (rc *regionCk) value(e syntax.Expr, out []valueAt) []valueAt {
	switch e := e.(type) {
	case *syntax.ParenExpr:
		return rc.value(e.X, out)
	case *syntax.PathExpr:
		p := e.Path
		if p.QSelf == nil && !p.Global && len(p.Segments) == 1 && p.Segments[0].Args == nil {
			if t, ok := rc.vars[p.Segments[0].Name]; ok && !t.localRef {
				return append(out, valueAt{t: t, pos: e.Pos, name: p.Segments[0].Name})
			}
		}
		if ct := rc.assocConstRty(e); ct != nil {
			return append(out, valueAt{t: ct, pos: startPos(e)})
		}
		if p.QSelf == nil && len(p.Segments) > 0 && p.Segments[len(p.Segments)-1].Args == nil {
			var ent any
			rc.ck.quiet(func() { ent = rc.ck.in.resolvePathIn(p, nsValue, rc.curMod(), nil) })
			if td, ok := ent.(*TypeDef); ok && td.Kind == TDStruct && td.SKind == syntax.UnitStruct {
				return append(out, valueAt{t: &rty{shape: td.Name + "<>", def: td}, pos: startPos(e)})
			}
		}
	case *syntax.CallExpr:
		if rt := rc.inferCallRty(e); rt != nil {
			return append(out, valueAt{t: rt, pos: startPos(e)})
		}
	case *syntax.MethodCallExpr:
		if rt := rc.inferMethodCallRty(e); rt != nil {
			return append(out, valueAt{t: rt, pos: startPos(e)})
		}
	case *syntax.UnaryExpr:
		if e.Op != "*" {
			return out
		}
		// Allow dereferencing a local `ref` binding (`let (ref y, _): (&'a u32, u32)`).
		if pe, ok := unparenExpr(e.X).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Args == nil {
			if t, ok := rc.vars[pe.Path.Segments[0].Name]; ok && t.localRef && t.ref && t.elem != nil && t.elem.ref && !t.elem.mut {
				return append(out, valueAt{t: t.elem, pos: e.Pos, name: ""})
			}
		}
		for _, v := range rc.value(e.X, nil) {
			if v.t.ref && v.t.elem.ref && !v.t.elem.mut {
				out = append(out, valueAt{t: v.t.elem, pos: e.Pos, name: ""})
			}
		}
	case *syntax.FieldExpr:
		for _, v := range rc.value(e.X, nil) {
			if ft := rc.fieldRty(v.t, e.Name); ft != nil {
				out = append(out, valueAt{t: ft, pos: e.Pos, name: ""})
			}
		}
	case *syntax.RefExpr:
		if e.Raw {
			return out
		}
		// A reborrow `&*x` / `&mut *x.f` of a place reached through
		// references: it lives no longer than any `&mut` dereferenced on
		// the way since the last shared one (a shared reference can be
		// copied out, a mutable one only reborrowed).
		regs, t, shared, ok := rc.place(e.X)
		if !ok || len(regs) == 0 || e.Mut && shared {
			return out
		}
		r := &rty{ref: true, mut: e.Mut, region: regs[len(regs)-1], elem: t, shape: "&" + t.shape}
		return append(out, valueAt{t: r, pos: e.Pos, bounds: regs[:len(regs)-1]})
	case *syntax.CastExpr:
		// `expr as Box<dyn Trait + 'a>` produces that `Box<dyn ...>` type when
		// all its regions are known signature lifetimes (no elided regions).
		saved, fresh := rc.bad, rc.fresh
		t := rc.typ(e.Type, rc.selfTy, 0)
		bad := rc.bad
		rc.bad = saved
		if !bad && isBoxDyn(t) {
			elided := false
			for _, r := range t.regions() {
				if n, err := strconv.Atoi(strings.TrimPrefix(r, "'")); err == nil && n > fresh || rc.anon[r] {
					elided = true
					break
				}
			}
			if !elided {
				return append(out, valueAt{t: t, pos: startPos(e)})
			}
		}
	case *syntax.BlockExpr:
		if e.Async || e.Const || e.Label != "" {
			return out
		}
		if n := len(e.Stmts); n > 0 {
			if es, ok := e.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi {
				return rc.value(es.Expr, out)
			}
		}
	case *syntax.IfExpr:
		out = rc.value(e.Then, out)
		if e.Else != nil {
			out = rc.value(e.Else, out)
		}
	case *syntax.MatchExpr:
		for _, a := range e.Arms {
			if rc.ck.in.cfgAttrs(a.Attrs) {
				out = rc.value(a.Body, out)
			}
		}
	}
	return out
}

type valueAt struct {
	t    *rty
	pos  syntax.Pos
	name string // the parameter, when the value is one
	// bounds are further regions a reborrowed value must not outlive
	// (the `&mut` references dereferenced to reach it).
	bounds []string
}

// boundsOutlive checks the further regions bounding a reborrowed value
// (valueAt.bounds) against region to, reporting the first that does not
// outlive it.
func (rc *regionCk) boundsOutlive(v valueAt, to string, pos syntax.Pos, what string) bool {
	for _, b := range v.bounds {
		if !rc.outlive(b, to) {
			rc.regionErr(pos, what, b, to)
			return false
		}
	}
	return true
}

// place returns, for a place expression rooted at a parameter, the
// regions of the references dereferenced to reach it that bound a reborrow
// of it (see value), the place's type, and whether a shared reference was
// dereferenced on the way.
func (rc *regionCk) place(e syntax.Expr) (regs []string, t *rty, shared, ok bool) {
	deref := func() bool {
		if t == nil || !t.ref || t.elem == nil {
			return false
		}
		if t.mut {
			regs = append(regs, t.region)
		} else {
			regs, shared = []string{t.region}, true
		}
		t = t.elem
		return true
	}
	switch e := e.(type) {
	case *syntax.ParenExpr:
		return rc.place(e.X)
	case *syntax.PathExpr:
		p := e.Path
		if p.QSelf == nil && !p.Global && len(p.Segments) == 1 && p.Segments[0].Args == nil {
			if v, found := rc.vars[p.Segments[0].Name]; found {
				return nil, v, false, true
			}
		}
	case *syntax.UnaryExpr:
		if e.Op != "*" {
			return nil, nil, false, false
		}
		if regs, t, shared, ok = rc.place(e.X); ok && deref() {
			return regs, t, shared, true
		}
	case *syntax.FieldExpr:
		if regs, t, shared, ok = rc.place(e.X); !ok {
			return nil, nil, false, false
		}
		for t.ref { // auto-deref
			if !deref() {
				return nil, nil, false, false
			}
		}
		ft := rc.fieldRty(t, e.Name)
		if ft == nil {
			ft = rc.plainField(t, e.Name)
		}
		if ft != nil {
			return regs, ft, shared, true
		}
	case *syntax.IndexExpr:
		if _, isRange := e.Index.(*syntax.RangeExpr); !isRange {
			return nil, nil, false, false
		}
		if regs, t, shared, ok = rc.place(e.X); !ok {
			return nil, nil, false, false
		}
		for t.ref { // auto-deref
			if !deref() {
				return nil, nil, false, false
			}
		}
		if t.def == nil && len(t.args) == 1 && strings.HasPrefix(t.shape, "[") {
			// Slicing `[T]` or `[T; N]` with a range yields `[T]`.
			return regs, &rty{shape: "[" + t.args[0].shape + "]", args: []*rty{t.args[0]}}, shared, true
		}
	}
	return nil, nil, false, false
}

// flow checks that e's certain values may be stored in a place of type to.
// at, when set, is where rustc reports the error (the call or assignment).
// A tuple expression flows element by element and is reported at its start.
func (rc *regionCk) flow(e syntax.Expr, to *rty, what string, at syntax.Pos) {
	rc.flowMode(e, to, vCo, what, at)
}

func (rc *regionCk) flowMode(e syntax.Expr, to *rty, mode variance, what string, at syntax.Pos) {
	if to == nil {
		return
	}
	if t, ok := unparenExpr(e).(*syntax.TupleExpr); ok {
		if to.def == nil && !to.ref && strings.HasPrefix(to.shape, "(") && len(to.args) == len(t.Elems) {
			if at.Line == 0 {
				at = startPos(e)
			}
			for i, x := range t.Elems {
				rc.flowMode(x, to.args[i], mode, what, at)
			}
		}
		return
	}
	if s, ok := unparenExpr(e).(*syntax.StructExpr); ok {
		if at.Line == 0 {
			at = startPos(e)
		}
		rc.structFlow(s, to, what, at)
		return
	}
	if c, ok := unparenExpr(e).(*syntax.CallExpr); ok {
		if isBoxDyn(to) && isBoxNewCall(c) {
			pos := at
			if pos.Line == 0 {
				pos = startPos(c)
			}
			rc.checkBoxNewUnsize(c.Args[0], to.args[0], what, pos)
			return
		}
		if fields, isSelf := rc.ctorFields(c, to); fields != nil {
			if at.Line == 0 {
				at = startPos(e)
			}
			target := to
			if isSelf && rc.selfTy != nil && rc.selfTy.def == to.def {
				target = rc.selfTy
				if sub, sup, ok := rc.within(rc.selfTy, to, vCo); !ok {
					rc.regionErr(at, what, sub, sup)
				}
			}
			rc.fieldsFlow(fields, c.Args, target, what, at)
			return
		}
		pos := at
		if pos.Line == 0 {
			pos = startPos(c)
		}
		rc.checkFnCall(c, to, what, pos)
	}
	if m, ok := unparenExpr(e).(*syntax.MethodCallExpr); ok {
		pos := at
		if pos.Line == 0 {
			pos = startPos(m)
		}
		rc.checkMethodCall(m, to, what, pos)
	}
	if cast, ok := unparenExpr(e).(*syntax.CastExpr); ok {
		if rc.castFlow(cast, to, what, at) {
			return
		}
	}
	for _, v := range rc.value(e, nil) {
		pos := v.pos
		if at.Line > 0 {
			pos = at
		}
		// Unsizing coercion: `&'a T` -> `&'b (dyn Trait + 'c)` (and `&mut`).
		if to.ref && to.elem != nil && to.elem.isDyn && v.t.ref && v.t.elem != nil && !v.t.elem.isDyn {
			if to.mut && !v.t.mut {
				continue
			}
			if !rc.boundsOutlive(v, to.region, pos, what) {
				continue
			}
			if !rc.outlive(v.t.region, to.region) {
				rc.regionErr(pos, what, v.t.region, to.region)
				continue
			}
			if len(to.elem.lts) == 1 {
				objLt := to.elem.lts[0]
				for _, r := range v.t.elem.regions() {
					if !rc.outlive(r, objLt) {
						rc.regionErr(pos, what, r, objLt)
						break
					}
				}
			}
			continue
		}
		// Raw pointer coercions: `&T -> *const T`, `&mut T -> *const T`,
		// `&mut T -> *mut T`, `*mut T -> *const T`.
		if to.ptr && (v.t.ref || v.t.ptr) && v.t.elem != nil && to.elem != nil && v.t.elem.shape == to.elem.shape {
			if to.mut && !v.t.mut {
				continue
			}
			innerMode := vCo
			if to.mut {
				innerMode = vInv
			}
			if sub, sup, ok := rc.within(v.t.elem, to.elem, innerMode); !ok {
				rc.regionErr(pos, what, sub, sup)
			}
			continue
		}
		if v.t.shape != to.shape || to.ref && to.mut && !v.t.mut {
			continue
		}
		if to.ref && !rc.boundsOutlive(v, to.region, pos, what) {
			continue
		}
		if sub, sup, ok := rc.within(v.t, to, mode); !ok {
			rc.regionErr(pos, what, sub, sup)
			// If the outer reference mismatched on two named lifetimes (non-E0621),
			// still check inner lifetimes for an anonymous parameter lifetime (E0621),
			// e.g. `fn mk<'a, 'b>(x: &'a Ast, y: &'b Ast) -> Ast<'a>` where `y`'s
			// elided inner lifetime requires `'a`.
			if v.t.ref && to.ref && !rc.noE0621 && !rc.anon[sub] && !rc.anon[sup] {
				innerMode := mode
				if to.mut {
					innerMode = mode.xform(vInv)
				}
				if isub, isup, iok := rc.within(v.t.elem, to.elem, innerMode); !iok {
					_, subP := rc.paramOf[isub]
					_, supP := rc.paramOf[isup]
					if (subP && !rc.anon[isup] && isup != "'static") || (supP && !rc.anon[isub] && isub != "'static") {
						rc.regionErr(pos, what, isub, isup)
					}
				}
			}
		}
	}
}

func isBoxDyn(t *rty) bool {
	return t != nil && !t.ref && !t.ptr && t.def == nil && strings.HasPrefix(t.shape, "Box<") && len(t.args) == 1 && t.args[0].isDyn && len(t.args[0].lts) == 1
}

func isBoxNewCall(c *syntax.CallExpr) bool {
	if len(c.Args) != 1 {
		return false
	}
	pe, ok := unparenExpr(c.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) < 2 {
		return false
	}
	n := len(pe.Path.Segments)
	return pe.Path.Segments[n-2].Name == "Box" && pe.Path.Segments[n-1].Name == "new"
}

// checkBoxNewUnsize checks `Box::new(arg)` unsized into `Box<dyn Trait + 'c>`:
// every region in arg (or captured reference parameter of a closure arg) must
// outlive `'c`.
func (rc *regionCk) checkBoxNewUnsize(arg syntax.Expr, dynTy *rty, what string, pos syntax.Pos) {
	if dynTy == nil || !dynTy.isDyn || len(dynTy.lts) != 1 {
		return
	}
	objLt := dynTy.lts[0]
	if cl, ok := unparenExpr(arg).(*syntax.ClosureExpr); ok {
		// Find reference parameters captured by this closure (excluding names
		// shadowed by closure parameters or local bindings inside the closure).
		shadow := map[string]bool{}
		for _, p := range cl.Params {
			visitSyntax(p.Pat, func(n any) bool {
				if ip, ok := n.(*syntax.IdentPat); ok {
					shadow[ip.Name] = true
				}
				return true
			})
		}
		visitSyntax(cl.Body, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok {
				shadow[ip.Name] = true
			}
			return true
		})
		reported := false
		visitSyntax(cl.Body, func(n any) bool {
			if reported {
				return false
			}
			if _, isItem := n.(*syntax.ItemStmt); isItem {
				return false
			}
			pe, ok := n.(*syntax.PathExpr)
			if !ok || pe.Path == nil || pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 1 {
				return true
			}
			name := pe.Path.Segments[0].Name
			if shadow[name] {
				return true
			}
			if vt, ok := rc.vars[name]; ok && vt.ref {
				if !rc.outlive(vt.region, objLt) {
					rc.regionErr(pos, what, vt.region, objLt)
					reported = true
					return false
				}
			}
			return true
		})
		return
	}
	for _, v := range rc.value(arg, nil) {
		for _, r := range v.t.regions() {
			if !rc.outlive(r, objLt) {
				rc.regionErr(pos, what, r, objLt)
				return
			}
		}
		for _, b := range v.bounds {
			if !rc.outlive(b, objLt) {
				rc.regionErr(pos, what, b, objLt)
				return
			}
		}
	}
}

// checkCast checks standalone `x as T` expressions for:
//   - `Box::new(v) as Box<dyn Trait + 'r>`
//   - trait object upcasting `x as &dyn Bar<'a, ...>`
func (rc *regionCk) checkCast(cast *syntax.CastExpr) {
	saved, fresh := rc.bad, rc.fresh
	target := rc.typ(cast.Type, rc.selfTy, 0)
	bad := rc.bad
	rc.bad = saved
	if bad {
		return
	}
	if isBoxDyn(target) {
		for _, r := range target.regions() {
			if n, err := strconv.Atoi(strings.TrimPrefix(r, "'")); err == nil && n > fresh || rc.anon[r] {
				return
			}
		}
		if c, ok := unparenExpr(cast.X).(*syntax.CallExpr); ok && isBoxNewCall(c) {
			rc.checkBoxNewUnsize(c.Args[0], target.args[0], "cast", startPos(cast))
		}
		return
	}
	// Trait upcasting: `&dyn Foo<...>` -> `&dyn Bar<...>` where `Foo: Bar<...>`.
	if target.ref && target.elem != nil && target.elem.isDyn && target.elem.dynTrait != nil && len(target.elem.dynLts) > 0 {
		for _, r := range target.elem.dynLts {
			if n, err := strconv.Atoi(strings.TrimPrefix(r, "'")); err == nil && n > fresh || rc.anon[r] {
				return // elided `'_` lifetime on target trait: inferred from source
			}
		}
		rc.checkTraitUpcast(cast, target)
	}
}

func (rc *regionCk) checkTraitUpcast(cast *syntax.CastExpr, target *rty) {
	dstTrait := target.elem.dynTrait
	for _, v := range rc.value(cast.X, nil) {
		if !v.t.ref || v.t.elem == nil || !v.t.elem.isDyn || v.t.elem.dynTrait == nil {
			continue
		}
		srcTrait := v.t.elem.dynTrait
		if srcTrait == dstTrait || srcTrait.Item == nil {
			continue
		}
		// Build lifetime substitution map for srcTrait's lifetime params.
		var srcLtParams []string
		for _, gp := range srcTrait.Item.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				srcLtParams = append(srcLtParams, gp.Name)
			}
		}
		if len(srcLtParams) != len(v.t.elem.dynLts) {
			continue
		}
		ltMap := make(map[string]string, len(srcLtParams))
		for i, name := range srcLtParams {
			ltMap[name] = v.t.elem.dynLts[i]
		}
		// Look for direct supertrait matching dstTrait.
		for _, sb := range srcTrait.Item.Supertraits {
			if sb.Trait == nil || len(sb.ForLifetimes) > 0 {
				continue
			}
			var std *TraitDef
			rc.ck.quiet(func() { std, _ = rc.ck.in.resolvePathIn(sb.Trait, nsType, srcTrait.Mod, nil).(*TraitDef) })
			if std != dstTrait {
				continue
			}
			last := sb.Trait.Segments[len(sb.Trait.Segments)-1]
			if last.Args == nil || last.Args.Paren {
				continue
			}
			var supLts []string
			ok := true
			for _, a := range last.Args.Args {
				if a.Lifetime == "" {
					continue
				}
				if a.Lifetime == "'static" {
					supLts = append(supLts, "'static")
				} else if mapped, exists := ltMap[a.Lifetime]; exists {
					supLts = append(supLts, mapped)
				} else {
					ok = false
					break
				}
			}
			if !ok || len(supLts) != len(target.elem.dynLts) {
				continue
			}
			// Trait lifetime arguments on `dyn Bar<'a, ...>` are INVARIANT.
			for i := range supLts {
				a, b := supLts[i], target.elem.dynLts[i]
				if !rc.outlive(a, b) {
					rc.regionErr(startPos(cast), "cast", a, b)
					return
				}
				if !rc.outlive(b, a) {
					rc.regionErr(startPos(cast), "cast", b, a)
					return
				}
			}
		}
	}
}

// containsDyn reports whether t is a `dyn Trait` or wraps one via an ADT/tuple.
func containsDyn(t *rty) bool {
	if t == nil {
		return false
	}
	if t.isDyn {
		return true
	}
	if t.ref || t.ptr || t.fnPtr {
		return false
	}
	for _, a := range t.args {
		if containsDyn(a) {
			return true
		}
	}
	return false
}

// castFlow checks `x as T` flowing into `to` for casts that preserve lifetime
// obligations (fat raw pointers containing `dyn Trait`). Returns true if handled.
func (rc *regionCk) castFlow(cast *syntax.CastExpr, to *rty, what string, at syntax.Pos) bool {
	if to == nil || !to.ptr || !containsDyn(to.elem) {
		return false
	}
	// Resolve target type: either `_` (use `to`) or an explicit pointer type.
	target := to
	if _, isInfer := unparenType(cast.Type).(*syntax.InferType); !isInfer {
		saved := rc.bad
		t := rc.typ(cast.Type, rc.selfTy, 0)
		bad := rc.bad
		rc.bad = saved
		if bad || !t.ptr || !containsDyn(t.elem) {
			return false
		}
		target = t
	}
	handled := false
	for _, v := range rc.value(cast.X, nil) {
		if !v.t.ptr || v.t.elem == nil || target.elem == nil || v.t.elem.shape != target.elem.shape {
			continue
		}
		handled = true
		pos := v.pos
		if at.Line > 0 {
			pos = at
		}
		// Fat `dyn` pointer `as` casts check the pointee's dyn lifetime covariantly.
		if sub, sup, ok := rc.within(v.t.elem, target.elem, vCo); !ok {
			rc.regionErr(pos, what, sub, sup)
		}
	}
	return handled
}

// comparePtrs checks `x == y` (and other comparisons) on raw pointers and fn
// pointers: invariant positions must have equal regions.
func (rc *regionCk) comparePtrs(b *syntax.BinaryExpr) {
	ls := rc.value(b.L, nil)
	rs := rc.value(b.R, nil)
	if len(ls) != 1 || len(rs) != 1 {
		return
	}
	l, r := ls[0].t, rs[0].t
	if l.shape != r.shape || (!l.ptr && !l.fnPtr) {
		return
	}
	if l.fnPtr && (l.hasFor || r.hasFor) {
		return
	}
	if sub, sup, ok := rc.withinInvOnly(l, r, vCo); !ok {
		rc.regionErr(startPos(b), "argument", sub, sup)
	}
}

// withinInvOnly checks only invariant region positions between two equal-shaped
// types (for pointer/fn-ptr comparisons where covariant/contravariant positions
// unify via LUB/GLB).
func (rc *regionCk) withinInvOnly(v, to *rty, mode variance) (string, string, bool) {
	if v == nil || to == nil || v.ref != to.ref || v.ptr != to.ptr || v.fnPtr != to.fnPtr || v.def != to.def || len(v.lts) != len(to.lts) || len(v.dynLts) != len(to.dynLts) || len(v.args) != len(to.args) {
		return "", "", true
	}
	checkInv := func(a, b string, m variance) (string, string, bool) {
		if m != vInv {
			return "", "", true
		}
		if !rc.outlive(a, b) {
			return a, b, false
		}
		if !rc.outlive(b, a) {
			return b, a, false
		}
		return "", "", true
	}
	if v.ref {
		if sub, sup, ok := checkInv(v.region, to.region, mode); !ok {
			return sub, sup, false
		}
		inner := mode
		if to.mut {
			inner = mode.xform(vInv)
		}
		return rc.withinInvOnly(v.elem, to.elem, inner)
	}
	if v.ptr {
		inner := mode
		if to.mut {
			inner = mode.xform(vInv)
		}
		return rc.withinInvOnly(v.elem, to.elem, inner)
	}
	if v.fnPtr {
		if v.hasFor || to.hasFor {
			return "", "", true
		}
		for i := range v.args {
			if sub, sup, ok := rc.withinInvOnly(v.args[i], to.args[i], mode.xform(vContra)); !ok {
				return sub, sup, false
			}
		}
		return rc.withinInvOnly(v.elem, to.elem, mode.xform(vCo))
	}
	for i := range v.lts {
		m := vUnknown
		if v.def != nil {
			m = mode.xform(rc.adtVariance(v.def, true, i))
		} else if v.isDyn || v.stdLtCo {
			m = mode.xform(vCo)
		}
		if sub, sup, ok := checkInv(v.lts[i], to.lts[i], m); !ok {
			return sub, sup, false
		}
	}
	if v.isDyn && (v.hasFor || to.hasFor) {
		return "", "", true
	}
	for i := range v.dynLts {
		if sub, sup, ok := checkInv(v.dynLts[i], to.dynLts[i], mode.xform(vInv)); !ok {
			return sub, sup, false
		}
	}
	name, _, _ := strings.Cut(to.shape, "<")
	for i := range v.args {
		m := vUnknown
		switch {
		case v.isDyn || v.stdInv:
			m = vInv
		case v.def != nil:
			m = rc.adtVariance(v.def, false, i)
		case covariantStd(to.shape):
			m = vCo
		case invariantStd[name]:
			m = vInv
		}
		if sub, sup, ok := rc.withinInvOnly(v.args[i], to.args[i], mode.xform(m)); !ok {
			return sub, sup, false
		}
	}
	return "", "", true
}

// structFlow checks a struct literal flowing into to, a type of that struct:
// each field value must fit its field type with the lifetime and type
// parameters replaced by to's (or rc.selfTy's when written as `Self { .. }`).
func (rc *regionCk) structFlow(s *syntax.StructExpr, to *rty, what string, at syntax.Pos) {
	if to.ref || to.def == nil || s.Path == nil {
		return
	}
	var d *TypeDef
	isSelf := false
	if p := s.Path; len(p.Segments) == 1 && !p.Global && p.Segments[0].Name == "Self" && rc.ck.selfTy.known() {
		d = rc.ck.selfTy.Def
		isSelf = true
	} else {
		rc.ck.quiet(func() { d, _ = rc.ck.in.resolvePathIn(s.Path, nsType, rc.curMod(), nil).(*TypeDef) })
	}
	if d != to.def || d.Kind != TDStruct {
		return
	}
	target := to
	fieldAt := at
	if isSelf && rc.selfTy != nil && rc.selfTy.def == to.def {
		target = rc.selfTy
		fieldAt = syntax.Pos{}
		if sub, sup, ok := rc.within(rc.selfTy, to, vCo); !ok {
			rc.regionErr(at, what, sub, sup)
		}
	}
	var fields []FieldDef
	var values []syntax.Expr
	for _, fi := range s.Fields {
		if j, ok := d.FieldIdx[fi.Name]; ok {
			fields = append(fields, d.Fields[j])
			values = append(values, fi.Value)
		}
	}
	rc.fieldsFlow(fields, values, target, what, fieldAt)
}

// ctorFields returns the fields of the tuple struct or tuple variant a call
// constructs when it is a value of to's user type, and whether it used `Self`.
func (rc *regionCk) ctorFields(c *syntax.CallExpr, to *rty) ([]FieldDef, bool) {
	if to.ref || to.def == nil {
		return nil, false
	}
	pe, ok := c.Fn.(*syntax.PathExpr)
	if !ok {
		return nil, false
	}
	isSelf := len(pe.Path.Segments) == 1 && !pe.Path.Global && pe.Path.Segments[0].Name == "Self"
	var ent any
	if isSelf && rc.ck.selfTy.known() {
		ent = rc.ck.selfTy.Def
	} else {
		rc.ck.quiet(func() { ent = rc.ck.in.resolvePathIn(pe.Path, nsValue, rc.curMod(), nil) })
	}
	var fields []FieldDef
	switch d := ent.(type) {
	case *VariantDef:
		if d.Def != to.def || d.Kind != syntax.TupleFields {
			return nil, false
		}
		fields = d.Fields
	case *TypeDef:
		if d != to.def || d.Kind != TDStruct || d.SKind != syntax.TupleFields {
			return nil, false
		}
		fields = d.Fields
	default:
		return nil, false
	}
	if len(fields) != len(c.Args) {
		return nil, false
	}
	return fields, isSelf
}

// adtLifetimeNames returns all lifetime parameter names of user ADT d.
func adtLifetimeNames(d *TypeDef) []string {
	g := adtGenerics(d)
	if g == nil {
		return nil
	}
	var out []string
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			out = append(out, p.Name)
		}
	}
	return out
}

// adtTypeParamMap maps each type parameter of d to its argument in to.
func adtTypeParamMap(d *TypeDef, to *rty) map[string]*rty {
	g := adtGenerics(d)
	if g == nil || len(to.args) == 0 {
		return nil
	}
	var names []string
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam {
			names = append(names, p.Name)
		}
	}
	if len(names) != len(to.args) {
		return nil
	}
	m := make(map[string]*rty, len(names))
	for i, n := range names {
		m[n] = to.args[i]
	}
	return m
}

// fieldsFlow checks values flowing into the fields of a value of type to:
// each field with regions (including `'static` or ADT lifetime params) must fit
// its field type with all lifetime and type parameters substituted.
func (rc *regionCk) fieldsFlow(fields []FieldDef, values []syntax.Expr, to *rty, what string, at syntax.Pos) {
	ltNames := adtLifetimeNames(to.def)
	if len(ltNames) != len(to.lts) {
		return
	}
	tp := adtTypeParamMap(to.def, to)
	ltMap := make(map[string]string, len(ltNames))
	for i, name := range ltNames {
		ltMap[name] = to.lts[i]
	}
	for i, f := range fields {
		if i >= len(values) {
			continue
		}
		sub := &regionCk{ck: rc.ck, mod: to.def.Mod, anon: map[string]bool{}, fresh: 1 << 20, tparams: tp, ltparams: ltMap}
		ft := sub.typ(f.Type, nil, 0)
		if sub.bad || len(ft.regions()) == 0 {
			continue
		}
		// Skip if any unmapped fresh anon region appeared in the field type.
		hasAnon := false
		for _, r := range ft.regions() {
			if sub.anon[r] {
				hasAnon = true
				break
			}
		}
		if hasAnon {
			continue
		}
		rc.flow(values[i], ft, what, at)
	}
}

// checkStandaloneStruct checks a struct literal `S { .. }` for internal region
// consistency (e.g., ADT where-clause `'a: 'b` or repeated invariant lifetime).
func (rc *regionCk) checkStandaloneStruct(s *syntax.StructExpr) {
	if s.Path == nil {
		return
	}
	var d *TypeDef
	if p := s.Path; len(p.Segments) == 1 && !p.Global && p.Segments[0].Name == "Self" && rc.ck.selfTy.known() {
		d = rc.ck.selfTy.Def
	} else {
		rc.ck.quiet(func() { d, _ = rc.ck.in.resolvePathIn(s.Path, nsType, rc.curMod(), nil).(*TypeDef) })
	}
	if d == nil || d.Kind != TDStruct {
		return
	}
	var fields []FieldDef
	var values []syntax.Expr
	for _, fi := range s.Fields {
		if j, ok := d.FieldIdx[fi.Name]; ok {
			fields = append(fields, d.Fields[j])
			values = append(values, fi.Value)
		}
	}
	rc.checkCtorConstraints(d, fields, values, startPos(s))
}

// checkStandaloneCtor checks a tuple struct / tuple variant constructor call
// `S(args...)` for internal region consistency.
func (rc *regionCk) checkStandaloneCtor(c *syntax.CallExpr) {
	pe, ok := unparenExpr(c.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil {
		return
	}
	var ent any
	rc.ck.quiet(func() { ent = rc.ck.in.resolvePathIn(pe.Path, nsValue, rc.curMod(), nil) })
	var d *TypeDef
	var fields []FieldDef
	switch x := ent.(type) {
	case *TypeDef:
		if x.Kind != TDStruct || x.SKind != syntax.TupleFields {
			return
		}
		d, fields = x, x.Fields
	case *VariantDef:
		if x.Kind != syntax.TupleFields {
			return
		}
		d, fields = x.Def, x.Fields
	default:
		return
	}
	if len(fields) != len(c.Args) {
		return
	}
	rc.checkCtorConstraints(d, fields, c.Args, startPos(c))
}

// checkCtorConstraints unifies constructor argument values against an ADT's
// field types to check:
//  1. Consistency of a single ADT lifetime parameter pinned by an invariant
//     position and also constrained by a covariant/invariant position (e.g.
//     `ListFut<'a>(&'a mut [&'a mut [u8]])`).
//  2. Declared lifetime bounds `'p: 'q` on the ADT (e.g. `struct Foo<'a: 'b, 'b>`).
func (rc *regionCk) checkCtorConstraints(d *TypeDef, fields []FieldDef, values []syntax.Expr, pos syntax.Pos) {
	g := adtGenerics(d)
	if g == nil {
		return
	}
	var ltNames []string
	var bounds [][2]string
	for _, gp := range g.Params {
		if gp.Kind == syntax.LifetimeParam {
			ltNames = append(ltNames, gp.Name)
			for _, b := range gp.Bounds {
				if b.Lifetime != "" {
					bounds = append(bounds, [2]string{gp.Name, b.Lifetime})
				}
			}
		} else if gp.Kind == syntax.TypeParam {
			return // keep standalone inference to lifetime-only ADTs for certainty
		}
	}
	for _, w := range g.Where {
		if w.Lifetime != "" && len(w.ForLifetimes) == 0 {
			for _, b := range w.Bounds {
				if b.Lifetime != "" {
					bounds = append(bounds, [2]string{w.Lifetime, b.Lifetime})
				}
			}
		}
	}
	if len(ltNames) == 0 {
		return
	}
	isParam := map[string]bool{}
	for _, n := range ltNames {
		isParam[n] = true
	}
	// Collect for each lifetime param:
	//   fixed[p]: concrete regions pinned by an invariant occurrence of p
	//   lower[p]: concrete regions `r` that must outlive p (`r: p`, from covariant occurrences)
	//   upper[p]: concrete regions `r` that p must outlive (`p: r`, from contravariant occurrences)
	type regPos struct {
		reg string
		pos syntax.Pos
	}
	fixed := map[string][]regPos{}
	lower := map[string][]regPos{}
	upper := map[string][]regPos{}
	var curValPos syntax.Pos
	var match func(arg, pat *rty, mode variance)
	match = func(arg, pat *rty, mode variance) {
		if arg == nil || pat == nil || arg.ref != pat.ref || arg.ptr != pat.ptr || arg.fnPtr != pat.fnPtr || arg.def != pat.def || len(arg.lts) != len(pat.lts) || len(arg.args) != len(pat.args) {
			return
		}
		record := func(actual, param string, m variance) {
			if !isParam[param] {
				if param == "'static" && (m == vCo || m == vInv) && !rc.outlive(actual, "'static") {
					rc.regionErr(curValPos, "this usage", actual, "'static")
				}
				return
			}
			rp := regPos{reg: actual, pos: curValPos}
			switch m {
			case vInv:
				fixed[param] = append(fixed[param], rp)
			case vCo:
				lower[param] = append(lower[param], rp)
			case vContra:
				upper[param] = append(upper[param], rp)
			}
		}
		if arg.ref {
			record(arg.region, pat.region, mode)
			inner := mode
			if pat.mut {
				inner = mode.xform(vInv)
			}
			match(arg.elem, pat.elem, inner)
			return
		}
		if arg.ptr {
			inner := mode
			if pat.mut {
				inner = mode.xform(vInv)
			}
			match(arg.elem, pat.elem, inner)
			return
		}
		for i := range arg.lts {
			m := vUnknown
			if arg.def != nil {
				m = mode.xform(rc.adtVariance(arg.def, true, i))
			} else if arg.isDyn || arg.stdLtCo {
				m = mode.xform(vCo)
			}
			record(arg.lts[i], pat.lts[i], m)
		}
		name, _, _ := strings.Cut(pat.shape, "<")
		for i := range arg.args {
			m := vUnknown
			switch {
			case arg.isDyn || arg.stdInv:
				m = vInv
			case arg.def != nil:
				m = rc.adtVariance(arg.def, false, i)
			case covariantStd(pat.shape):
				m = vCo
			case invariantStd[name]:
				m = vInv
			}
			match(arg.args[i], pat.args[i], mode.xform(m))
		}
	}
	for i, f := range fields {
		if i >= len(values) {
			continue
		}
		sub := &regionCk{ck: rc.ck, mod: d.Mod, anon: map[string]bool{}, fresh: 1 << 20}
		ft := sub.typ(f.Type, nil, 0)
		if sub.bad {
			continue
		}
		curValPos = startPos(values[i])
		if curValPos.Line == 0 {
			curValPos = pos
		}
		for _, v := range rc.value(values[i], nil) {
			if v.t.shape != ft.shape {
				continue
			}
			match(v.t, ft, vCo)
		}
	}
	// Check consistency for each lifetime param p pinned by invariant positions.
	for p, fxs := range fixed {
		for _, f := range fxs {
			for _, f2 := range fxs {
				if !rc.outlive(f.reg, f2.reg) {
					rc.regionErr(pos, "this usage", f.reg, f2.reg)
					return
				}
			}
			for _, lo := range lower[p] {
				if !rc.outlive(lo.reg, f.reg) {
					rc.regionErr(pos, "this usage", lo.reg, f.reg)
					return
				}
			}
			for _, hi := range upper[p] {
				if !rc.outlive(f.reg, hi.reg) {
					rc.regionErr(pos, "this usage", f.reg, hi.reg)
					return
				}
			}
		}
	}
	// Check declared ADT bounds `p: q` when p is pinned (or has lower bound) and
	// q is pinned (or has upper bound).
	for _, b := range bounds {
		p, q := b[0], b[1]
		if q == "'static" {
			for _, f := range fixed[p] {
				if !rc.outlive(f.reg, "'static") {
					rc.regionErr(f.pos, "this usage", f.reg, "'static")
					return
				}
			}
			for _, lo := range lower[p] {
				if !rc.outlive(lo.reg, "'static") {
					rc.regionErr(lo.pos, "this usage", lo.reg, "'static")
					return
				}
			}
			continue
		}
		// If p is fixed to fp and q is fixed to fq, then fp must outlive fq.
		for _, fp := range fixed[p] {
			for _, fq := range fixed[q] {
				if !rc.outlive(fp.reg, fq.reg) {
					rc.regionErr(fq.pos, "this usage", fp.reg, fq.reg)
					return
				}
			}
		}
		// If p has lower bound lo (`lo: p`) and q is fixed to fq, then `lo: fq`.
		for _, lo := range lower[p] {
			for _, fq := range fixed[q] {
				if !rc.outlive(lo.reg, fq.reg) {
					rc.regionErr(fq.pos, "this usage", lo.reg, fq.reg)
					return
				}
			}
		}
	}
}

// regionErr reports that region sub must outlive sup, worded as rustc does,
// emitting E0621 when an anonymous parameter region conflicts with a named
// (non-'static) signature lifetime.
func (rc *regionCk) regionErr(pos syntax.Pos, what, sub, sup string) {
	if !rc.noE0621 {
		if p, ok := rc.paramOf[sub]; ok && !rc.anon[sup] && sup != "'static" {
			rc.ck.errorf(pos, "E0621", "explicit lifetime required in the type of `%s`: lifetime `%s` required", p, sup)
			return
		}
		if p, ok := rc.paramOf[sup]; ok && !rc.anon[sub] && sub != "'static" {
			rc.ck.errorf(pos, "E0621", "explicit lifetime required in the type of `%s`: lifetime `%s` required", p, sub)
			return
		}
	}
	if rc.errPairs == nil {
		rc.errPairs = map[[2]string]bool{}
	}
	rc.errPairs[[2]string{sub, sup}] = true
	if what == "return" && !rc.anon[sub] && !rc.anon[sup] && sup != "'static" {
		rc.ck.errorf(pos, "", "lifetime may not live long enough: function was supposed to return data with lifetime `%s` but it is returning data with lifetime `%s`", sup, sub)
		return
	}
	rc.ck.errorf(pos, "", "lifetime may not live long enough: %s requires that `%s` must outlive `%s`", what, sub, sup)
}

// within reports whether a value of type v (same shape as to) may be used
// as a to in a position of variance mode, returning the first pair of
// regions that breaks it: covariant, v's region must outlive to's;
// contravariant the reverse; invariant both; where the variance is not
// known a pair is reported only when neither region outlives the other,
// which no variance allows.
func (rc *regionCk) within(v, to *rty, mode variance) (string, string, bool) {
	related := func(a, b string, mode variance) (string, string, bool) {
		switch mode {
		case vCo:
			return a, b, rc.outlive(a, b)
		case vContra:
			return b, a, rc.outlive(b, a)
		case vInv:
			if !rc.outlive(a, b) {
				return a, b, false
			}
			return b, a, rc.outlive(b, a)
		case vUnknown:
			return a, b, rc.outlive(a, b) || rc.outlive(b, a)
		}
		return a, b, true
	}
	if v == nil || to == nil || v.ref != to.ref || v.ptr != to.ptr || v.fnPtr != to.fnPtr || v.def != to.def || len(v.lts) != len(to.lts) || len(v.dynLts) != len(to.dynLts) || len(v.args) != len(to.args) {
		return "", "", true
	}
	if v.ref {
		if v.localRef || to.localRef {
			return "", "", true
		}
		if sub, sup, ok := related(v.region, to.region, mode); !ok {
			return sub, sup, false
		}
		inner := mode
		if to.mut {
			inner = mode.xform(vInv)
		}
		return rc.within(v.elem, to.elem, inner)
	}
	if v.ptr {
		inner := mode
		if to.mut {
			inner = mode.xform(vInv)
		}
		return rc.within(v.elem, to.elem, inner)
	}
	if v.fnPtr {
		if v.hasFor || to.hasFor {
			return "", "", true
		}
		for i := range v.args {
			if sub, sup, ok := rc.within(v.args[i], to.args[i], mode.xform(vContra)); !ok {
				return sub, sup, false
			}
		}
		return rc.within(v.elem, to.elem, mode.xform(vCo))
	}
	for i := range v.lts {
		m := vUnknown
		if v.def != nil {
			m = mode.xform(rc.adtVariance(v.def, true, i))
		} else if v.isDyn || v.stdLtCo {
			m = mode.xform(vCo)
		}
		if sub, sup, ok := related(v.lts[i], to.lts[i], m); !ok {
			return sub, sup, false
		}
	}
	if v.isDyn && (v.hasFor || to.hasFor) {
		return "", "", true
	}
	for i := range v.dynLts {
		if sub, sup, ok := related(v.dynLts[i], to.dynLts[i], mode.xform(vInv)); !ok {
			return sub, sup, false
		}
	}
	name, _, _ := strings.Cut(to.shape, "<")
	for i := range v.args {
		m := vUnknown
		switch {
		case v.isDyn || v.stdInv:
			m = vInv
		case v.def != nil:
			m = rc.adtVariance(v.def, false, i)
		case covariantStd(to.shape):
			m = vCo
		case invariantStd[name]:
			m = vInv
		}
		if sub, sup, ok := rc.within(v.args[i], to.args[i], mode.xform(m)); !ok {
			return sub, sup, false
		}
	}
	return "", "", true
}

// covariantStd reports whether the type arguments of a tuple, slice, array
// or std type of the given shape are covariant.
func covariantStd(shape string) bool {
	if strings.HasPrefix(shape, "(") || strings.HasPrefix(shape, "[") {
		return true
	}
	name, _, _ := strings.Cut(shape, "<")
	switch name {
	case "Option", "Result", "Box", "Vec", "VecDeque", "Rc", "Arc", "BinaryHeap", "BTreeSet", "BTreeMap", "HashSet", "HashMap", "String", "PhantomData":
		return true
	}
	return false
}

// mentionsLifetime reports whether lifetime lt is written anywhere in node.
func mentionsLifetime(node any, lt string) bool {
	found := false
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		if found {
			return
		}
		switch v.Kind() {
		case reflect.Interface, reflect.Pointer:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Struct:
			if v.Type().PkgPath() != syntaxPkg {
				return
			}
			for i := 0; i < v.NumField(); i++ {
				f := v.Type().Field(i)
				switch {
				case !f.IsExported():
				case f.Type.Kind() == reflect.String && strings.Contains(f.Name, "Lifetime"):
					found = found || v.Field(i).String() == lt
				default:
					walk(v.Field(i))
				}
			}
		case reflect.Slice, reflect.Array:
			if v.Type().Elem().Kind() == reflect.String {
				for i := 0; i < v.Len(); i++ {
					found = found || v.Index(i).String() == lt // ForLifetimes, lifetime bounds
				}
				return
			}
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(node))
	return found
}

// param returns the signature type of an unshadowed parameter path.
func (rc *regionCk) param(e syntax.Expr) *rty {
	for {
		p, ok := e.(*syntax.ParenExpr)
		if !ok {
			break
		}
		e = p.X
	}
	pe, ok := e.(*syntax.PathExpr)
	if !ok || pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 1 || pe.Path.Segments[0].Args != nil {
		return nil
	}
	return rc.vars[pe.Path.Segments[0].Name]
}

// push checks `v.push(x)` / `v.insert(i, x)` on a `&mut Vec<&'r T>` parameter.
func (rc *regionCk) push(m *syntax.MethodCallExpr) {
	var arg syntax.Expr
	switch {
	case m.Method == "push" && len(m.Args) == 1:
		arg = m.Args[0]
	case m.Method == "insert" && len(m.Args) == 2:
		arg = m.Args[1]
	default:
		return
	}
	t := rc.param(m.Recv)
	if t == nil || t.ref && !t.mut {
		return
	}
	v := t
	if t.ref {
		v = t.elem // `&mut Vec<..>`; else a `mut v: Vec<..>` parameter
	}
	if !strings.HasPrefix(v.shape, "Vec<") || len(v.args) != 1 || v.def != nil {
		return
	}
	rc.flow(arg, v.args[0], "argument", startPos(m))
}

// assign checks `*p = x` for `p: &mut &'r T` and `p.f = x` for a struct
// parameter (or `&mut` to one) whose field f has type `&'l U`, 'l being
// the struct's lifetime parameter.
func (rc *regionCk) assign(a *syntax.AssignExpr) {
	switch l := a.L.(type) {
	case *syntax.UnaryExpr:
		if l.Op != "*" {
			return
		}
		if t := rc.param(l.X); t != nil && t.ref && t.mut {
			rc.flow(a.R, t.elem, "assignment", startPos(a.L))
		}
	case *syntax.FieldExpr:
		if _, ft, shared, ok := rc.place(l); ok && !shared && ft != nil {
			rc.flow(a.R, ft, "assignment", startPos(a.L))
		}
	}
}

// fieldRty returns the type, with regions, of field name of a value of
// type t (a user struct, or a reference to one): the struct's lifetime and
// type parameters become t's arguments. nil when not modelled.
func (rc *regionCk) fieldRty(t *rty, name string) *rty {
	if t.ref {
		t = t.elem
	}
	if t.def == nil {
		return nil
	}
	st, ok := t.def.Item.(*syntax.StructItem)
	if !ok {
		return nil
	}
	var lts []string
	for _, gp := range st.Generics.Params {
		if gp.Kind == syntax.LifetimeParam {
			lts = append(lts, gp.Name)
		}
	}
	if len(lts) != len(t.lts) {
		return nil
	}
	tp := adtTypeParamMap(t.def, t)
	ltMap := make(map[string]string, len(lts))
	for i, lt := range lts {
		ltMap[lt] = t.lts[i]
	}
	var fType syntax.Type
	if st.Kind == syntax.TupleFields {
		if idx, err := strconv.Atoi(name); err == nil && idx >= 0 && idx < len(st.Fields) {
			fType = st.Fields[idx].Type
		}
	} else {
		for _, f := range st.Fields {
			if f.Name == name {
				fType = f.Type
				break
			}
		}
	}
	if fType == nil {
		return nil
	}
	sub := &regionCk{ck: rc.ck, mod: t.def.Mod, anon: map[string]bool{}, fresh: 1 << 20, tparams: tp, ltparams: ltMap}
	ft := sub.typ(fType, nil, 0)
	if sub.bad {
		return nil
	}
	for _, r := range ft.regions() {
		if sub.anon[r] {
			return nil
		}
	}
	return ft
}

// ---------------------------------------------------------------------------
// Function / method call region checking, return inference & assoc constants

// resolveCalleeFn resolves a CallExpr callee to a *FnDef, optional enclosing
// *Impl, optional explicit lifetime/type args on the impl type and/or fn path.
func (rc *regionCk) resolveCalleeFn(c *syntax.CallExpr) (fn *FnDef, im *Impl, implLts, fnLts []string, fnTys []*rty, ok bool) {
	pe, isPath := unparenExpr(c.Fn).(*syntax.PathExpr)
	if !isPath || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
		return nil, nil, nil, nil, nil, false
	}
	p := pe.Path
	// Local function alias (`let f = check;`).
	if !p.Global && len(p.Segments) == 1 && p.Segments[0].Args == nil && rc.fnLocals != nil {
		if fd, found := rc.fnLocals[p.Segments[0].Name]; found {
			return fd, fd.Impl, nil, nil, nil, true
		}
	}
	parseArgs := func(ga *syntax.GenericArgs) (lts []string, tys []*rty, good bool) {
		if ga == nil {
			return nil, nil, true
		}
		if ga.Paren {
			return nil, nil, false
		}
		saved, fresh := rc.bad, rc.fresh
		for _, a := range ga.Args {
			switch {
			case a.AssocName != "" || a.Const != nil:
				rc.bad = saved
				return nil, nil, false
			case a.Lifetime != "":
				lts = append(lts, rc.lifetime(a.Lifetime))
			default:
				tys = append(tys, rc.typ(a.Type, rc.selfTy, 0))
			}
		}
		bad := rc.bad
		rc.bad = saved
		if bad {
			return nil, nil, false
		}
		// Reject if any explicit arg introduced an elided region.
		for _, l := range lts {
			if n, err := strconv.Atoi(strings.TrimPrefix(l, "'")); err == nil && n > fresh {
				return nil, nil, false
			}
		}
		for _, ty := range tys {
			for _, r := range ty.regions() {
				if n, err := strconv.Atoi(strings.TrimPrefix(r, "'")); err == nil && n > fresh {
					return nil, nil, false
				}
			}
		}
		return lts, tys, true
	}
	last := p.Segments[len(p.Segments)-1]
	var good bool
	fnLts, fnTys, good = parseArgs(last.Args)
	if !good {
		return nil, nil, nil, nil, nil, false
	}
	// First try direct value resolution (plain functions).
	var ent any
	rc.ck.quiet(func() { ent = rc.ck.in.resolvePathIn(p, nsValue, rc.curMod(), nil) })
	if fd, isFn := ent.(*FnDef); isFn {
		return fd, fd.Impl, nil, fnLts, fnTys, true
	}
	// Try associated function `Type::<...>::method::<...>`.
	if len(p.Segments) >= 2 {
		tyPath := &syntax.Path{Global: p.Global, Segments: p.Segments[:len(p.Segments)-1]}
		var tyEnt any
		rc.ck.quiet(func() { tyEnt = rc.ck.in.resolvePathIn(tyPath, nsType, rc.curMod(), nil) })
		if td, isTD := tyEnt.(*TypeDef); isTD {
			typeSeg := p.Segments[len(p.Segments)-2]
			var okArgs bool
			implLts, _, okArgs = parseArgs(typeSeg.Args)
			if !okArgs {
				return nil, nil, nil, nil, nil, false
			}
			var found *FnDef
			var foundImpl *Impl
			for _, implItem := range td.Impls {
				if implItem.Trait != nil {
					continue
				}
				if m, exists := implItem.Fns[last.Name]; exists {
					if found != nil {
						return nil, nil, nil, nil, nil, false // ambiguous
					}
					found = m
					foundImpl = implItem
				}
			}
			if found != nil {
				return found, foundImpl, implLts, fnLts, fnTys, true
			}
		}
	}
	return nil, nil, nil, nil, nil, false
}

// resolveMethodFn resolves a method call `recv.method::<...>(args...)` to its
// *FnDef along with already-known lifetime/type substitutions from the
// enclosing trait, impl, dyn trait object, or generic trait bound.
func (rc *regionCk) resolveMethodFn(m *syntax.MethodCallExpr) (fn *FnDef, baseLts map[string]string, fixedLts map[string]bool, baseTys map[string]*rty, recv *rty, recvBounds []string, ok bool) {
	vs := rc.value(m.Recv, nil)
	if len(vs) != 1 {
		return nil, nil, nil, nil, nil, nil, false
	}
	recv = vs[0].t
	recvBounds = vs[0].bounds
	base := recv
	for base.ref && base.elem != nil {
		base = base.elem
	}
	// Case 1: `self` inside a trait default method.
	if rc.ck.scopeTrait != nil && (base.shape == "Self" || (rc.selfTy != nil && base.shape == rc.selfTy.shape && rc.ck.implSelf == nil)) {
		if fd, exists := rc.ck.scopeTrait.Fns[m.Method]; exists {
			lts := map[string]string{}
			fixed := map[string]bool{}
			if rc.ck.scopeTrait.Item != nil {
				for _, gp := range rc.ck.scopeTrait.Item.Generics.Params {
					if gp.Kind == syntax.LifetimeParam {
						lts[gp.Name] = gp.Name
						fixed[gp.Name] = true
					}
				}
			}
			return fd, lts, fixed, nil, recv, recvBounds, true
		}
	}
	// Case 2: `&dyn Trait` / `dyn Trait`.
	if base.isDyn && base.dynTrait != nil {
		if fd, exists := base.dynTrait.Fns[m.Method]; exists {
			lts := map[string]string{}
			fixed := map[string]bool{}
			tys := map[string]*rty{}
			if base.dynTrait.Item != nil {
				li, ti := 0, 0
				for _, gp := range base.dynTrait.Item.Generics.Params {
					switch gp.Kind {
					case syntax.LifetimeParam:
						if li < len(base.dynLts) {
							lts[gp.Name] = base.dynLts[li]
							fixed[gp.Name] = true
						} else {
							lts[gp.Name] = "'$unmapped"
						}
						li++
					case syntax.TypeParam:
						if ti < len(base.args) {
							tys[gp.Name] = base.args[ti]
						}
						ti++
					}
				}
			}
			return fd, lts, fixed, tys, recv, recvBounds, true
		}
	}
	// Case 3: inherent method on a user ADT.
	if base.def != nil {
		var found *FnDef
		var foundImpl *Impl
		for _, im := range base.def.Impls {
			if im.Trait != nil {
				continue
			}
			if fd, exists := im.Fns[m.Method]; exists {
				if found != nil {
					return nil, nil, nil, nil, nil, nil, false
				}
				found = fd
				foundImpl = im
			}
		}
		if found != nil && foundImpl != nil && foundImpl.Item != nil {
			mutSelf := found.Item != nil && found.Item.Sig.SelfParam != nil && found.Item.Sig.SelfParam.Mut
			lts, fixed, tys := rc.matchImplSelf(foundImpl, base, mutSelf)
			return found, lts, fixed, tys, recv, recvBounds, true
		}
	}
	// Case 4: generic type parameter `G` bounded by `G: Trait<...>` in scope.
	tpName, _, _ := strings.Cut(base.shape, "<")
	if base.def == nil && !base.isDyn && !base.ptr && !base.fnPtr && rc.ck.isGeneric(tpName) {
		if fd, lts, tys, found := rc.lookupGenericTraitMethod(tpName, m.Method); found {
			fixed := map[string]bool{}
			for k, v := range lts {
				if v != "'$unmapped" {
					fixed[k] = true
				}
			}
			return fd, lts, fixed, tys, recv, recvBounds, true
		}
	}
	return nil, nil, nil, nil, nil, nil, false
}

// matchImplSelf extracts impl lifetime and type parameter bindings by matching
// `impl<...> SelfTy` against concrete receiver base type `base`. An impl
// lifetime is marked fixed only when the method takes `&mut self` (making Self
// invariant) or the ADT is certainly invariant/contravariant in that lifetime;
// otherwise a shared/by-value receiver may shrink the lifetime by covariance.
func (rc *regionCk) matchImplSelf(im *Impl, base *rty, mutSelf bool) (map[string]string, map[string]bool, map[string]*rty) {
	lts := map[string]string{}
	fixed := map[string]bool{}
	tys := map[string]*rty{}
	if im.Item != nil {
		for _, gp := range im.Item.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				lts[gp.Name] = "'$unmapped"
			}
		}
	}
	pt, ok := unparenType(im.SelfAST).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return lts, fixed, tys
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil || last.Args.Paren {
		return lts, fixed, tys
	}
	li, ti := 0, 0
	for _, a := range last.Args.Args {
		switch {
		case a.Lifetime != "":
			if li < len(base.lts) && a.Lifetime != "'_" && a.Lifetime != "'static" {
				lts[a.Lifetime] = base.lts[li]
				if mutSelf {
					fixed[a.Lifetime] = true
				} else if base.def != nil {
					if v := rc.adtVariance(base.def, true, li); v == vInv || v == vContra {
						fixed[a.Lifetime] = true
					}
				}
			}
			li++
		case a.Type != nil:
			if ti < len(base.args) {
				if ap, ok := unparenType(a.Type).(*syntax.PathType); ok && ap.Path != nil && ap.Path.QSelf == nil && !ap.Path.Global && len(ap.Path.Segments) == 1 && ap.Path.Segments[0].Args == nil {
					tys[ap.Path.Segments[0].Name] = base.args[ti]
				}
			}
			ti++
		}
	}
	return lts, fixed, tys
}

// lookupGenericTraitMethod finds a unique method named `method` on a trait
// bound of generic parameter `tpName` in `rc.ck.genericDecls`.
func (rc *regionCk) lookupGenericTraitMethod(tpName, method string) (*FnDef, map[string]string, map[string]*rty, bool) {
	var foundFn *FnDef
	var foundLts map[string]string
	var foundTys map[string]*rty
	checkBounds := func(bounds []syntax.Bound) {
		for _, b := range bounds {
			if b.Trait == nil || len(b.ForLifetimes) > 0 || b.Maybe {
				continue
			}
			var td *TraitDef
			rc.ck.quiet(func() { td, _ = rc.ck.in.resolvePathIn(b.Trait, nsType, rc.curMod(), nil).(*TraitDef) })
			if td == nil || td.Item == nil {
				continue
			}
			fd, exists := td.Fns[method]
			if !exists {
				continue
			}
			lts, tys, ok := rc.extractTraitBoundArgs(td, b.Trait)
			if !ok {
				continue
			}
			if foundFn != nil && foundFn != fd {
				foundFn = nil
				return
			}
			foundFn, foundLts, foundTys = fd, lts, tys
		}
	}
	for _, g := range rc.ck.genericDecls {
		for _, gp := range g.Params {
			if gp.Kind == syntax.TypeParam && gp.Name == tpName {
				checkBounds(gp.Bounds)
			}
		}
		for _, w := range g.Where {
			if len(w.ForLifetimes) > 0 {
				continue
			}
			if pt, ok := unparenType(w.Type).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && !pt.Path.Global && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == tpName {
				checkBounds(w.Bounds)
			}
		}
	}
	if foundFn == nil {
		return nil, nil, nil, false
	}
	return foundFn, foundLts, foundTys, true
}

func (rc *regionCk) extractTraitBoundArgs(td *TraitDef, p *syntax.Path) (map[string]string, map[string]*rty, bool) {
	lts := map[string]string{}
	tys := map[string]*rty{}
	last := p.Segments[len(p.Segments)-1]
	var argLts []string
	var argTys []*rty
	if last.Args != nil {
		if last.Args.Paren {
			return nil, nil, false
		}
		saved, fresh := rc.bad, rc.fresh
		for _, a := range last.Args.Args {
			switch {
			case a.AssocName != "" || a.Const != nil:
				continue
			case a.Lifetime != "":
				argLts = append(argLts, rc.lifetime(a.Lifetime))
			default:
				argTys = append(argTys, rc.typ(a.Type, rc.selfTy, 0))
			}
		}
		bad := rc.bad
		rc.bad = saved
		if bad {
			return nil, nil, false
		}
		for _, l := range argLts {
			if n, err := strconv.Atoi(strings.TrimPrefix(l, "'")); err == nil && n > fresh {
				return nil, nil, false
			}
		}
	}
	li, ti := 0, 0
	for _, gp := range td.Item.Generics.Params {
		switch gp.Kind {
		case syntax.LifetimeParam:
			if li < len(argLts) {
				lts[gp.Name] = argLts[li]
			}
			li++
		case syntax.TypeParam:
			if ti < len(argTys) {
				tys[gp.Name] = argTys[ti]
			}
			ti++
		}
	}
	return lts, tys, true
}

// fnStaticTypeParams returns the set of type parameter indices (0-based among
// TypeParams) of generics g that are required to outlive `'static` (either
// directly via `T: 'static` or via `for<'a> T: 'a`).
func fnStaticTypeParams(g *syntax.Generics) map[int]bool {
	out := map[int]bool{}
	idxByName := map[string]int{}
	ti := 0
	for _, gp := range g.Params {
		if gp.Kind == syntax.TypeParam {
			idxByName[gp.Name] = ti
			for _, b := range gp.Bounds {
				if b.Lifetime == "'static" {
					out[ti] = true
				}
			}
			ti++
		}
	}
	for _, w := range g.Where {
		pt, ok := unparenType(w.Type).(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil || pt.Path.Global || len(pt.Path.Segments) != 1 {
			continue
		}
		idx, exists := idxByName[pt.Path.Segments[0].Name]
		if !exists {
			continue
		}
		forSet := map[string]bool{}
		for _, l := range w.ForLifetimes {
			forSet[l] = true
		}
		for _, b := range w.Bounds {
			if b.Lifetime == "'static" || (b.Lifetime != "" && forSet[b.Lifetime]) {
				out[idx] = true
			}
		}
	}
	return out
}

// checkFnCall checks a function or associated-function call's turbofish bounds,
// impl Self ADT lifetime bounds, and declared `'a: 'b` where-clauses.
func (rc *regionCk) checkFnCall(c *syntax.CallExpr, expectedRet *rty, what string, pos syntax.Pos) {
	fn, im, implLts, fnLts, fnTys, ok := rc.resolveCalleeFn(c)
	if !ok || fn == nil || fn.Item == nil {
		return
	}
	g := &fn.Item.Sig.Generics
	// 1. Check explicit turbofish type args against `T: 'static` / `for<'a> T: 'a`.
	if len(fnTys) > 0 && expectedRet == nil {
		staticIdx := fnStaticTypeParams(g)
		for i, ty := range fnTys {
			if staticIdx[i] {
				for _, r := range ty.regions() {
					if !rc.outlive(r, "'static") {
						rc.regionErr(pos, "argument", r, "'static")
						return
					}
				}
			}
		}
	}
	// Build lifetime parameter set and bounds from fn + impl + impl's Self ADT.
	baseLts := map[string]string{}
	baseTys := map[string]*rty{}
	var bounds [][2]string
	isParam := map[string]bool{}
	collectGen := func(gen *syntax.Generics) {
		for _, gp := range gen.Params {
			if gp.Kind == syntax.LifetimeParam {
				isParam[gp.Name] = true
				for _, b := range gp.Bounds {
					if b.Lifetime != "" {
						bounds = append(bounds, [2]string{gp.Name, b.Lifetime})
					}
				}
			}
		}
		for _, w := range gen.Where {
			if w.Lifetime != "" && len(w.ForLifetimes) == 0 {
				for _, b := range w.Bounds {
					if b.Lifetime != "" {
						bounds = append(bounds, [2]string{w.Lifetime, b.Lifetime})
					}
				}
			}
		}
	}
	if im != nil && im.Item != nil {
		collectGen(&im.Item.Generics)
		// Bind explicit impl lifetime args (`Foo::<'a, 'b>::xmute`).
		if len(implLts) > 0 {
			li := 0
			for _, gp := range im.Item.Generics.Params {
				if gp.Kind == syntax.LifetimeParam && li < len(implLts) {
					baseLts[gp.Name] = implLts[li]
					li++
				}
			}
		}
		// Collect implied lifetime bounds from the impl's Self ADT definition
		// (e.g. `struct Foo<'a, 'b: 'a>(&'a &'b ())`).
		if im.SelfDef != nil {
			bounds = append(bounds, rc.adtSelfLifetimeBounds(im)...)
		}
	}
	collectGen(g)
	if len(fnLts) > 0 {
		li := 0
		for _, gp := range g.Params {
			if gp.Kind == syntax.LifetimeParam && li < len(fnLts) {
				baseLts[gp.Name] = fnLts[li]
				li++
			}
		}
	}
	if len(bounds) == 0 {
		return
	}
	rc.checkCalleeBounds(fn, baseLts, baseTys, isParam, bounds, c.Args, expectedRet, what, pos)
}

// adtSelfLifetimeBounds returns lifetime outlives pairs `[p, q]` (in the impl's
// generic parameter names) implied by the impl's Self ADT's own bounds/fields.
func (rc *regionCk) adtSelfLifetimeBounds(im *Impl) [][2]string {
	if im.SelfDef == nil || im.SelfAST == nil {
		return nil
	}
	adtGen := adtGenerics(im.SelfDef)
	if adtGen == nil {
		return nil
	}
	pt, ok := unparenType(im.SelfAST).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil || last.Args.Paren {
		return nil
	}
	var selfArgLts []string
	for _, a := range last.Args.Args {
		if a.Lifetime != "" {
			selfArgLts = append(selfArgLts, a.Lifetime)
		}
	}
	var adtLtNames []string
	for _, gp := range adtGen.Params {
		if gp.Kind == syntax.LifetimeParam {
			adtLtNames = append(adtLtNames, gp.Name)
		}
	}
	if len(selfArgLts) != len(adtLtNames) {
		return nil
	}
	adtToImpl := map[string]string{}
	for i, name := range adtLtNames {
		adtToImpl[name] = selfArgLts[i]
	}
	var out [][2]string
	mapLt := func(l string) string {
		if l == "'static" {
			return "'static"
		}
		return adtToImpl[l]
	}
	for _, gp := range adtGen.Params {
		if gp.Kind == syntax.LifetimeParam {
			if lhs := mapLt(gp.Name); lhs != "" {
				for _, b := range gp.Bounds {
					if rhs := mapLt(b.Lifetime); rhs != "" {
						out = append(out, [2]string{lhs, rhs})
					}
				}
			}
		}
	}
	for _, w := range adtGen.Where {
		if w.Lifetime != "" && len(w.ForLifetimes) == 0 {
			if lhs := mapLt(w.Lifetime); lhs != "" {
				for _, b := range w.Bounds {
					if rhs := mapLt(b.Lifetime); rhs != "" {
						out = append(out, [2]string{lhs, rhs})
					}
				}
			}
		}
	}
	return out
}

// checkMethodCall checks a method call's turbofish bounds, receiver lifetime
// requirements (`&'a self` / `&'a mut self`), fixed argument regions, and
// declared `'a: 'b` where-clauses.
func (rc *regionCk) checkMethodCall(m *syntax.MethodCallExpr, expectedRet *rty, what string, pos syntax.Pos) {
	fn, baseLts, fixedLts, baseTys, recv, recvBounds, ok := rc.resolveMethodFn(m)
	if !ok || fn == nil || fn.Item == nil {
		return
	}
	g := &fn.Item.Sig.Generics
	// 1. Check explicit method turbofish type args against `T: 'static` / `for<'a> T: 'a`.
	if m.Turbo != nil && !m.Turbo.Paren && expectedRet == nil {
		staticIdx := fnStaticTypeParams(g)
		if len(staticIdx) > 0 {
			ti := 0
			for _, a := range m.Turbo.Args {
				if a.Lifetime != "" || a.AssocName != "" || a.Const != nil {
					continue
				}
				if staticIdx[ti] {
					saved, fresh := rc.bad, rc.fresh
					ty := rc.typ(a.Type, rc.selfTy, 0)
					bad := rc.bad
					rc.bad = saved
					if !bad {
						elided := false
						for _, r := range ty.regions() {
							if n, err := strconv.Atoi(strings.TrimPrefix(r, "'")); err == nil && n > fresh {
								elided = true
								break
							}
						}
						if !elided {
							for _, r := range ty.regions() {
								if !rc.outlive(r, "'static") {
									rc.regionErr(pos, "argument", r, "'static")
									return
								}
							}
						}
					}
				}
				ti++
			}
		}
	}
	// 2. Check receiver lifetime constraint (`&'a self` / `&'a mut self` where
	// `'a` is fixed by the enclosing trait or invariant/mut-self impl).
	if expectedRet == nil && fn.Item.Sig.SelfParam != nil && fn.Item.Sig.SelfParam.Ref && recv != nil && recv.ref {
		sp := fn.Item.Sig.SelfParam
		if sp.Lifetime != "" && sp.Lifetime != "'_" {
			reqLt := ""
			if sp.Lifetime == "'static" {
				reqLt = "'static"
			} else if fixedLts[sp.Lifetime] {
				if mapped, exists := baseLts[sp.Lifetime]; exists && mapped != "'$unmapped" {
					reqLt = mapped
				}
			}
			if reqLt != "" && (!sp.Mut || recv.mut) {
				for _, b := range recvBounds {
					if !rc.outlive(b, reqLt) {
						rc.regionErr(pos, "argument", b, reqLt)
						return
					}
				}
				if !rc.outlive(recv.region, reqLt) {
					rc.regionErr(pos, "argument", recv.region, reqLt)
					return
				}
			}
		}
	}
	// 3. Check arguments against already-bound regions and callee `'p: 'q` bounds.
	var bounds [][2]string
	isParam := map[string]bool{}
	for _, gp := range g.Params {
		if gp.Kind == syntax.LifetimeParam {
			isParam[gp.Name] = true
			for _, b := range gp.Bounds {
				if b.Lifetime != "" {
					bounds = append(bounds, [2]string{gp.Name, b.Lifetime})
				}
			}
		}
	}
	for _, w := range g.Where {
		if w.Lifetime != "" && len(w.ForLifetimes) == 0 {
			for _, b := range w.Bounds {
				if b.Lifetime != "" {
					bounds = append(bounds, [2]string{w.Lifetime, b.Lifetime})
				}
			}
		}
	}
	if expectedRet == nil {
		argLts := map[string]string{}
		for k, v := range baseLts {
			if fixedLts[k] && v != "'$unmapped" {
				argLts[k] = v
			} else {
				argLts[k] = "'$unmapped"
			}
		}
		for p := range isParam {
			argLts[p] = "'$unmapped"
		}
		// Check arguments whose parameter type uses only fixed bound lifetimes.
		for i, param := range fn.Item.Sig.Params {
			if i >= len(m.Args) {
				break
			}
			sub := &regionCk{ck: rc.ck, mod: fn.Mod, anon: map[string]bool{}, fresh: 1 << 20, tparams: baseTys, ltparams: argLts}
			pt := sub.typ(param.Type, nil, 0)
			if sub.bad || len(pt.regions()) == 0 {
				continue
			}
			allBound := true
			for _, r := range pt.regions() {
				if sub.anon[r] || r == "'$unmapped" || (r != "'static" && !rc.sigLts[r] && !rc.anon[r]) {
					allBound = false
					break
				}
			}
			if allBound {
				rc.flow(m.Args[i], pt, "argument", pos)
			}
		}
	}
	if len(bounds) > 0 {
		cleanBase := map[string]string{}
		for k, v := range baseLts {
			if fixedLts[k] && v != "'$unmapped" {
				cleanBase[k] = v
			}
		}
		rc.checkCalleeBounds(fn, cleanBase, baseTys, isParam, bounds, m.Args, expectedRet, what, pos)
	}
}

// checkCalleeBounds checks declared `'p: 'q` bounds on a callee using lower
// bounds from covariant/invariant arguments (`lo: p`) and upper bounds from
// contravariant/invariant arguments or expected return type (`q: hi`).
func (rc *regionCk) checkCalleeBounds(fn *FnDef, baseLts map[string]string, baseTys map[string]*rty, isParam map[string]bool, bounds [][2]string, args []syntax.Expr, expectedRet *rty, what string, pos syntax.Pos) {
	lower := map[string][]string{} // lo: p
	upper := map[string][]string{} // p: hi
	// Seed already-bound lifetimes as both lower and upper.
	for p, r := range baseLts {
		lower[p] = append(lower[p], r)
		upper[p] = append(upper[p], r)
	}
	// Tag callee lifetime params with a unique prefix so they can never collide
	// with caller lifetimes substituted from baseLts or baseTys.
	paramLts := map[string]string{}
	for p := range isParam {
		paramLts[p] = "'$" + p
	}
	var match func(actual, pat *rty, mode variance)
	match = func(actual, pat *rty, mode variance) {
		if actual == nil || pat == nil || actual.ref != pat.ref || actual.ptr != pat.ptr || actual.fnPtr != pat.fnPtr || actual.def != pat.def || len(actual.lts) != len(pat.lts) || len(actual.args) != len(pat.args) {
			return
		}
		record := func(act, param string, m variance) {
			if !strings.HasPrefix(param, "'$") {
				return
			}
			param = strings.TrimPrefix(param, "'$")
			if !isParam[param] {
				return
			}
			switch m {
			case vCo:
				lower[param] = append(lower[param], act)
			case vContra:
				upper[param] = append(upper[param], act)
			case vInv:
				lower[param] = append(lower[param], act)
				upper[param] = append(upper[param], act)
			}
		}
		if actual.ref {
			record(actual.region, pat.region, mode)
			inner := mode
			if pat.mut {
				inner = mode.xform(vInv)
			}
			match(actual.elem, pat.elem, inner)
			return
		}
		if actual.ptr {
			inner := mode
			if pat.mut {
				inner = mode.xform(vInv)
			}
			match(actual.elem, pat.elem, inner)
			return
		}
		for i := range actual.lts {
			m := vUnknown
			if actual.def != nil {
				m = mode.xform(rc.adtVariance(actual.def, true, i))
			} else if actual.isDyn || actual.stdLtCo {
				m = mode.xform(vCo)
			}
			record(actual.lts[i], pat.lts[i], m)
		}
		name, _, _ := strings.Cut(pat.shape, "<")
		for i := range actual.args {
			m := vUnknown
			switch {
			case actual.isDyn || actual.stdInv:
				m = vInv
			case actual.def != nil:
				m = rc.adtVariance(actual.def, false, i)
			case covariantStd(pat.shape):
				m = vCo
			case invariantStd[name]:
				m = vInv
			}
			match(actual.args[i], pat.args[i], mode.xform(m))
		}
	}
	for i, param := range fn.Item.Sig.Params {
		if i >= len(args) {
			break
		}
		sub := &regionCk{ck: rc.ck, mod: fn.Mod, anon: map[string]bool{}, fresh: 1 << 20, tparams: baseTys, ltparams: paramLts}
		pt := sub.typ(param.Type, nil, 0)
		if sub.bad {
			continue
		}
		for _, v := range rc.value(args[i], nil) {
			if v.t.shape == pt.shape {
				match(v.t, pt, vCo)
			}
		}
	}
	if expectedRet != nil && fn.Item.Sig.Ret != nil {
		sub := &regionCk{ck: rc.ck, mod: fn.Mod, anon: map[string]bool{}, fresh: 1 << 20, tparams: baseTys, ltparams: paramLts}
		rt := sub.typ(fn.Item.Sig.Ret, nil, 0)
		if !sub.bad && rt.shape == expectedRet.shape {
			// Return flows from callee (`rt`) into caller (`expectedRet`):
			// covariant positions give `param: expected` (upper bound!).
			match(expectedRet, rt, vContra)
		}
	}
	for _, b := range bounds {
		p, q := b[0], b[1]
		if q == "'static" {
			for _, lo := range lower[p] {
				if !rc.outlive(lo, "'static") {
					rc.regionErr(pos, what, lo, "'static")
					return
				}
			}
			continue
		}
		for _, lo := range lower[p] {
			for _, hi := range upper[q] {
				if !rc.outlive(lo, hi) {
					rc.regionErr(pos, what, lo, hi)
					return
				}
			}
		}
	}
}

// inferCallRty returns the instantiated return *rty of a function call when
// all regions in the return type are determined by explicit lifetime args.
func (rc *regionCk) inferCallRty(c *syntax.CallExpr) *rty {
	fn, im, implLts, fnLts, fnTys, ok := rc.resolveCalleeFn(c)
	if !ok || fn == nil || fn.Item == nil || fn.Item.Sig.Ret == nil {
		return nil
	}
	g := &fn.Item.Sig.Generics
	ltMap := map[string]string{}
	tpMap := map[string]*rty{}
	if im != nil && im.Item != nil {
		li := 0
		for _, gp := range im.Item.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				if li < len(implLts) {
					ltMap[gp.Name] = implLts[li]
				} else {
					ltMap[gp.Name] = "'$unmapped"
				}
				li++
			}
		}
	}
	li, ti := 0, 0
	for _, gp := range g.Params {
		switch gp.Kind {
		case syntax.LifetimeParam:
			if li < len(fnLts) {
				ltMap[gp.Name] = fnLts[li]
			} else {
				ltMap[gp.Name] = "'$unmapped"
			}
			li++
		case syntax.TypeParam:
			if ti < len(fnTys) {
				tpMap[gp.Name] = fnTys[ti]
			}
			ti++
		}
	}
	sub := &regionCk{ck: rc.ck, mod: fn.Mod, anon: map[string]bool{}, fresh: 1 << 20, tparams: tpMap, ltparams: ltMap}
	rt := sub.typ(fn.Item.Sig.Ret, nil, 0)
	if sub.bad || len(rt.regions()) == 0 {
		return nil
	}
	for _, r := range rt.regions() {
		if sub.anon[r] || r == "'$unmapped" {
			return nil
		}
		// Ensure every region in rt is a known caller region (not an unmapped callee param).
		if r != "'static" && !rc.sigLts[r] && !rc.anon[r] {
			return nil
		}
	}
	return rt
}

// inferMethodCallRty returns the instantiated return *rty of a method call
// when all regions in the return type are determined by the receiver, trait/impl
// parameters, or method arguments.
func (rc *regionCk) inferMethodCallRty(m *syntax.MethodCallExpr) *rty {
	fn, baseLts, fixedLts, baseTys, recv, _, ok := rc.resolveMethodFn(m)
	if !ok || fn == nil || fn.Item == nil || fn.Item.Sig.Ret == nil {
		return nil
	}
	ltMap := map[string]string{}
	for k, v := range baseLts {
		ltMap[k] = v
	}
	// Map receiver lifetime (`&'a self` -> recv.region) and elided self return lifetime.
	elidedSelf := ""
	if sp := fn.Item.Sig.SelfParam; sp != nil && sp.Ref && recv != nil && recv.ref {
		elidedSelf = recv.region
		if sp.Lifetime != "" && sp.Lifetime != "'_" && sp.Lifetime != "'static" {
			if cur, exists := ltMap[sp.Lifetime]; !exists || cur == "'$unmapped" {
				ltMap[sp.Lifetime] = recv.region
			} else if !fixedLts[sp.Lifetime] {
				// Covariant `&'a self` shrinks `'a` to at most `recv.region`.
				ltMap[sp.Lifetime] = "'$unmapped"
			}
		}
	}
	// Map method lifetime parameters uniquely determined by arguments.
	fnLtParams := map[string]bool{}
	for _, gp := range fn.Item.Sig.Generics.Params {
		if gp.Kind == syntax.LifetimeParam {
			fnLtParams[gp.Name] = true
		}
	}
	if len(fnLtParams) > 0 {
		for i, param := range fn.Item.Sig.Params {
			if i >= len(m.Args) {
				break
			}
			sub := &regionCk{ck: rc.ck, mod: fn.Mod, anon: map[string]bool{}, fresh: 1 << 20, tparams: baseTys, ltparams: ltMap}
			pt := sub.typ(param.Type, nil, 0)
			if sub.bad {
				continue
			}
			vs := rc.value(m.Args[i], nil)
			if len(vs) != 1 || vs[0].t.shape != pt.shape {
				continue
			}
			var bind func(act, pat *rty)
			bind = func(act, pat *rty) {
				if act == nil || pat == nil || act.ref != pat.ref || act.def != pat.def || len(act.lts) != len(pat.lts) || len(act.args) != len(pat.args) {
					return
				}
				if act.ref {
					if fnLtParams[pat.region] {
						if _, exists := ltMap[pat.region]; !exists {
							ltMap[pat.region] = act.region
						}
					}
					bind(act.elem, pat.elem)
					return
				}
				for j := range act.lts {
					if fnLtParams[pat.lts[j]] {
						if _, exists := ltMap[pat.lts[j]]; !exists {
							ltMap[pat.lts[j]] = act.lts[j]
						}
					}
				}
				for j := range act.args {
					bind(act.args[j], pat.args[j])
				}
			}
			bind(vs[0].t, pt)
		}
	}
	for p := range fnLtParams {
		if _, exists := ltMap[p]; !exists {
			ltMap[p] = "'$unmapped"
		}
	}
	sub := &regionCk{ck: rc.ck, mod: fn.Mod, anon: map[string]bool{}, fresh: 1 << 20, tparams: baseTys, ltparams: ltMap}
	rt := sub.typ(fn.Item.Sig.Ret, nil, 0)
	if sub.bad {
		return nil
	}
	// Resolve elided return lifetimes to receiver's region when `&self`.
	if elidedSelf != "" {
		for _, r := range rt.regions() {
			if sub.anon[r] {
				rc.rename(rt, r, elidedSelf)
			}
		}
	}
	if len(rt.regions()) == 0 {
		return nil
	}
	for _, r := range rt.regions() {
		if sub.anon[r] || r == "'$unmapped" {
			return nil
		}
		if r != "'static" && !rc.sigLts[r] && !rc.anon[r] {
			return nil
		}
	}
	return rt
}

// assocConstRty returns the instantiated *rty of an associated constant path
// expression (`<Foo<'a>>::C`, `<T as Foo<'a>>::C`, `T::C`), or nil.
func (rc *regionCk) assocConstRty(e *syntax.PathExpr) *rty {
	p := e.Path
	if p == nil || len(p.Segments) == 0 {
		return nil
	}
	// Case 1: `<SelfTy as Trait<'a>>::C`
	if p.QSelf != nil && p.QTrait != nil && len(p.Segments) == 1 && p.Segments[0].Args == nil {
		var td *TraitDef
		rc.ck.quiet(func() { td, _ = rc.ck.in.resolvePathIn(p.QTrait, nsType, rc.curMod(), nil).(*TraitDef) })
		if td == nil || td.Item == nil {
			return nil
		}
		ci, exists := td.Consts[p.Segments[0].Name]
		if !exists || ci == nil || ci.Type == nil {
			return nil
		}
		lts, tys, ok := rc.extractTraitBoundArgs(td, p.QTrait)
		if !ok {
			return nil
		}
		sub := &regionCk{ck: rc.ck, mod: td.Mod, anon: map[string]bool{}, fresh: 1 << 20, tparams: tys, ltparams: lts}
		rt := sub.typ(ci.Type, nil, 0)
		if sub.bad || len(rt.regions()) == 0 {
			return nil
		}
		for _, r := range rt.regions() {
			if sub.anon[r] || (r != "'static" && !rc.sigLts[r] && !rc.anon[r]) {
				return nil
			}
		}
		return rt
	}
	// Case 2: `<Foo<'a>>::C` (inherent associated const)
	if p.QSelf != nil && p.QTrait == nil && len(p.Segments) == 1 && p.Segments[0].Args == nil {
		saved := rc.bad
		qSelf := rc.typ(p.QSelf, rc.selfTy, 0)
		bad := rc.bad
		rc.bad = saved
		if bad || qSelf.def == nil {
			return nil
		}
		cname := p.Segments[0].Name
		var foundCI *syntax.ConstItem
		var foundImpl *Impl
		for _, im := range qSelf.def.Impls {
			if im.Trait != nil {
				continue
			}
			if ci, exists := im.Consts[cname]; exists {
				if foundCI != nil {
					return nil
				}
				foundCI, foundImpl = ci, im
			}
		}
		if foundCI == nil || foundImpl == nil {
			return nil
		}
		lts, _, tys := rc.matchImplSelf(foundImpl, qSelf, true)
		sub := &regionCk{ck: rc.ck, mod: foundImpl.Mod, anon: map[string]bool{}, fresh: 1 << 20, tparams: tys, ltparams: lts}
		rt := sub.typ(foundCI.Type, qSelf, 0)
		if sub.bad || len(rt.regions()) == 0 {
			return nil
		}
		for _, r := range rt.regions() {
			if sub.anon[r] || r == "'$unmapped" || (r != "'static" && !rc.sigLts[r] && !rc.anon[r]) {
				return nil
			}
		}
		return rt
	}
	// Case 3: `T::C` where `T` is a generic type param bounded by `T: Trait<'a>`.
	if p.QSelf == nil && !p.Global && len(p.Segments) == 2 && p.Segments[0].Args == nil && p.Segments[1].Args == nil {
		tpName := p.Segments[0].Name
		cname := p.Segments[1].Name
		if !rc.ck.isGeneric(tpName) {
			return nil
		}
		var foundCI *syntax.ConstItem
		var foundMod *Module
		var foundLts map[string]string
		var foundTys map[string]*rty
		checkBounds := func(bounds []syntax.Bound) {
			for _, b := range bounds {
				if b.Trait == nil || len(b.ForLifetimes) > 0 || b.Maybe {
					continue
				}
				var td *TraitDef
				rc.ck.quiet(func() { td, _ = rc.ck.in.resolvePathIn(b.Trait, nsType, rc.curMod(), nil).(*TraitDef) })
				if td == nil || td.Item == nil {
					continue
				}
				ci, exists := td.Consts[cname]
				if !exists || ci == nil {
					continue
				}
				lts, tys, ok := rc.extractTraitBoundArgs(td, b.Trait)
				if !ok {
					continue
				}
				if foundCI != nil && foundCI != ci {
					foundCI = nil
					return
				}
				foundCI, foundMod, foundLts, foundTys = ci, td.Mod, lts, tys
			}
		}
		for _, g := range rc.ck.genericDecls {
			for _, gp := range g.Params {
				if gp.Kind == syntax.TypeParam && gp.Name == tpName {
					checkBounds(gp.Bounds)
				}
			}
			for _, w := range g.Where {
				if len(w.ForLifetimes) > 0 {
					continue
				}
				if pt, ok := unparenType(w.Type).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && !pt.Path.Global && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == tpName {
					checkBounds(w.Bounds)
				}
			}
		}
		if foundCI == nil {
			return nil
		}
		sub := &regionCk{ck: rc.ck, mod: foundMod, anon: map[string]bool{}, fresh: 1 << 20, tparams: foundTys, ltparams: foundLts}
		rt := sub.typ(foundCI.Type, nil, 0)
		if sub.bad || len(rt.regions()) == 0 {
			return nil
		}
		for _, r := range rt.regions() {
			if sub.anon[r] || (r != "'static" && !rc.sigLts[r] && !rc.anon[r]) {
				return nil
			}
		}
		return rt
	}
	return nil
}

// checkAssocConstPath checks inherent associated constants whose unique impl
// constrains a lifetime parameter to `'static` (e.g. `impl A<'static> { const IC: i32 = 10; }`
// referenced as `A::<'a>::IC`).
func (rc *regionCk) checkAssocConstPath(e *syntax.PathExpr) {
	p := e.Path
	if p == nil || p.QSelf != nil || len(p.Segments) < 2 {
		return
	}
	typeSeg := p.Segments[len(p.Segments)-2]
	if typeSeg.Args == nil || typeSeg.Args.Paren {
		return
	}
	var argLts []string
	for _, a := range typeSeg.Args.Args {
		if a.Lifetime != "" {
			argLts = append(argLts, a.Lifetime)
		}
	}
	if len(argLts) == 0 {
		return
	}
	tyPath := &syntax.Path{Global: p.Global, Segments: p.Segments[:len(p.Segments)-1]}
	var tyEnt any
	rc.ck.quiet(func() { tyEnt = rc.ck.in.resolvePathIn(tyPath, nsType, rc.curMod(), nil) })
	td, ok := tyEnt.(*TypeDef)
	if !ok {
		return
	}
	cname := p.Segments[len(p.Segments)-1].Name
	var foundImpl *Impl
	for _, im := range td.Impls {
		if im.Trait != nil {
			continue
		}
		if _, exists := im.Consts[cname]; exists {
			if foundImpl != nil {
				return // multiple impls
			}
			foundImpl = im
		}
	}
	if foundImpl == nil || foundImpl.SelfAST == nil {
		return
	}
	pt, ok := unparenType(foundImpl.SelfAST).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil || last.Args.Paren {
		return
	}
	li := 0
	for _, a := range last.Args.Args {
		if a.Lifetime == "" {
			continue
		}
		if li < len(argLts) && a.Lifetime == "'static" {
			got := argLts[li]
			if got != "" && got != "'_" && rc.sigLts[got] && !rc.outlive(got, "'static") {
				rc.regionErr(startPos(e), "this usage", got, "'static")
				return
			}
		}
		li++
	}
}
