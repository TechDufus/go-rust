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
	mut        bool
	region     string // for references
	elem       *rty   // referent of a reference
	shape      string // the type without regions, for shape comparison
	args       []*rty // type arguments of a path type
	lts        []string
	def        *TypeDef // user ADT of a path type, if any
	isDyn      bool     // `dyn Trait + 'lt`
	dynDefault bool     // dyn lifetime inherited from enclosing `&`
}

// regions lists every region of t, outermost first.
func (t *rty) regions() []string {
	var out []string
	if t.ref {
		out = append(out, t.region)
		return append(out, t.elem.regions()...)
	}
	out = append(out, t.lts...)
	for _, a := range t.args {
		out = append(out, a.regions()...)
	}
	return out
}

// inputRegions lists the distinct elision-relevant input regions of t
// (skipping a dyn object's lifetime when defaulted from its enclosing `&`).
func (t *rty) inputRegions() []string {
	var out []string
	if t.ref {
		out = append(out, t.region)
		return append(out, t.elem.inputRegions()...)
	}
	if !t.dynDefault {
		out = append(out, t.lts...)
	}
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
	selfTy    *rty            // the impl's self type with its regions, or Self
	tparams   map[string]*rty // ADT type parameter substitutions for fieldsFlow/fieldRty
}

// noLifetimeStd are std types known to have no lifetime parameters.
var noLifetimeStd = map[string]bool{
	"Vec": true, "Box": true, "Option": true, "Result": true, "String": true,
	"Rc": true, "Arc": true, "RefCell": true, "Cell": true, "HashMap": true,
	"HashSet": true, "BTreeMap": true, "BTreeSet": true, "VecDeque": true,
	"BinaryHeap": true, "Pin": true,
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
		return rc.dynType(t, defaultLt)
	}
	rc.bad = true // impl, fn pointers, macros, inferred types
	return &rty{}
}

func (rc *regionCk) dynType(t *syntax.DynTraitType, defaultLt string) *rty {
	var principal string
	var explicitLt string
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
		for _, seg := range b.Trait.Segments {
			if seg.Args != nil {
				rc.bad = true
				return &rty{}
			}
		}
		if principal == "" {
			principal = pathText(b.Trait)
		}
		// If the trait itself has a lifetime supertrait bound (e.g. `trait T: 'static`),
		// its object lifetime default differs from the enclosing `&` / `'static`.
		if explicitLt == "" {
			var td *TraitDef
			rc.ck.quiet(func() { td, _ = rc.ck.in.resolvePathIn(b.Trait, nsType, rc.ck.mod, nil).(*TraitDef) })
			if td != nil && td.Item != nil && traitHasLifetimeSuperbound(td.Item) {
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
	case defaultLt == "ambig":
		rc.bad = true
		return &rty{}
	case defaultLt != "":
		lt = defaultLt
		def = true
	default:
		lt = "'static"
	}
	return &rty{shape: "dyn " + principal, isDyn: true, dynDefault: def, lts: []string{lt}}
}

func traitHasLifetimeSuperbound(it *syntax.TraitItem) bool {
	for _, b := range it.Supertraits {
		if b.Lifetime != "" {
			return true
		}
	}
	for _, w := range it.Generics.Where {
		if isBareSelfType(w.Type) {
			for _, b := range w.Bounds {
				if b.Lifetime != "" {
					return true
				}
			}
		}
	}
	return false
}

func (rc *regionCk) pathType(t *syntax.PathType, self *rty, depth int) *rty {
	p := t.Path
	if p.QSelf != nil || len(p.Segments) == 0 {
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
	rc.ck.quiet(func() { ent = rc.ck.in.resolvePathIn(p, nsType, rc.ck.mod, nil) })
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
			if len(gp.Bounds) > 0 {
				rc.bad = true // bounds between the ADT's lifetimes are implied
			}
		case syntax.TypeParam:
			typeParamNames = append(typeParamNames, gp.Name)
		}
	}
	for _, w := range g.Where {
		if w.Lifetime != "" {
			rc.bad = true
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
// reference points to outlives the reference.
func (rc *regionCk) implied(t *rty) {
	if t.ref {
		for _, r := range t.elem.regions() {
			rc.outlives[[2]string{r, t.region}] = true
		}
		rc.implied(t.elem)
		return
	}
	for _, a := range t.args {
		rc.implied(a)
	}
}

func (rc *regionCk) declared(g *syntax.Generics) {
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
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
		outlives: map[[2]string]bool{}, vars: map[string]*rty{}}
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
	if self != nil {
		rc.implied(self)
		inputs = append(inputs, self.inputRegions()...)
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
	case self != nil && selfRefRegion(self, selfTy.shape) != "":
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
	rc.shadowed(body)
	if len(rc.vars) == 0 {
		return
	}
	// Returned values.
	if n := len(body.Stmts); n > 0 {
		if es, ok := body.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi {
			rc.flow(es.Expr, ret, "return", syntax.Pos{})
		}
	}
	rc.walk(body, ret)
	// Two named regions required to outlive each other must be the same:
	// rustc adds a summary at the function's name.
	for p := range rc.errPairs {
		if !rc.anon[p[0]] && !rc.anon[p[1]] && rc.errPairs[[2]string{p[1], p[0]}] && sig.NamePos.Line > 0 {
			ck.errorf(sig.NamePos, "", "one or more lifetime errors were found in this item")
			break
		}
	}
}

// bindParamPat binds a parameter pattern (simple ident or tuple pattern)
// into rc.vars and records its anonymous regions in rc.paramOf for E0621.
func (rc *regionCk) bindParamPat(pat syntax.Pat, t *rty) {
	if pat == nil || t == nil {
		return
	}
	switch p := pat.(type) {
	case *syntax.IdentPat:
		if !p.ByRef && p.Sub == nil {
			rc.vars[p.Name] = t
			for _, r := range t.regions() {
				if rc.anon[r] {
					rc.paramOf[r] = p.Name
				}
			}
		}
	case *syntax.TuplePat:
		if !t.ref && t.def == nil && strings.HasPrefix(t.shape, "(") && len(p.Elems) == len(t.args) {
			for i, el := range p.Elems {
				rc.bindParamPat(el, t.args[i])
			}
		}
	}
}

// rename replaces region from by to in t.
func (rc *regionCk) rename(t *rty, from, to string) {
	if t.ref && t.region == from {
		t.region = to
	}
	for i, l := range t.lts {
		if l == from {
			t.lts[i] = to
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
	if t.ref && t.elem != nil && (t.elem.shape == selfShape || t.elem.shape == "Self") {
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

// shadowed drops parameters bound again anywhere in body (patterns, or
// identifiers inside macro invocations, which may bind them).
func (rc *regionCk) shadowed(body *syntax.BlockExpr) {
	visitSyntax(body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.IdentPat:
			delete(rc.vars, n.Name)
		case *syntax.MacroCall:
			for _, t := range n.Tokens {
				if t.Kind == syntax.Ident {
					delete(rc.vars, t.Text)
				}
			}
			return false
		}
		return true
	})
}

// walk visits the body outside closures, nested items, macro calls and
// async/const blocks, checking `return`s, pushes and assignments.
func (rc *regionCk) walk(body *syntax.BlockExpr, ret *rty) {
	visitSyntax(body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.ClosureExpr, *syntax.ItemStmt, *syntax.MacroCall:
			return false
		case *syntax.BlockExpr:
			return !n.Async && !n.Const
		case *syntax.ReturnExpr:
			if n.X != nil {
				rc.flow(n.X, ret, "return", syntax.Pos{})
			}
		case *syntax.MethodCallExpr:
			rc.push(n)
		case *syntax.AssignExpr:
			if n.Op == "=" {
				rc.assign(n)
			}
		case *syntax.LetStmt:
			rc.annotation(n)
		}
		return true
	})
}

// annotation checks the initializer of `let p: T = init` against T when
// every region of T is a lifetime of the signature (named or 'static): an
// elided one is the local's own, inferred.
func (rc *regionCk) annotation(s *syntax.LetStmt) {
	if s.Type == nil || s.Init == nil || s.Else != nil || !rc.ck.in.cfgAttrs(s.Attrs) {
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
	rc.flow(s.Init, t, "type annotation", typePos(s.Type))
}

var syntaxPkg = reflect.TypeOf(syntax.Pos{}).PkgPath()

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
			if t, ok := rc.vars[p.Segments[0].Name]; ok {
				return append(out, valueAt{t: t, pos: e.Pos, name: p.Segments[0].Name})
			}
		}
	case *syntax.UnaryExpr:
		if e.Op != "*" {
			return out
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
	if to == nil {
		return
	}
	if t, ok := unparenExpr(e).(*syntax.TupleExpr); ok {
		if to.def == nil && !to.ref && strings.HasPrefix(to.shape, "(") && len(to.args) == len(t.Elems) {
			if at.Line == 0 {
				at = startPos(e)
			}
			for i, x := range t.Elems {
				rc.flow(x, to.args[i], what, at)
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
		if fields, lt := rc.ctorFields(c, to); fields != nil {
			if at.Line == 0 {
				at = startPos(e)
			}
			rc.fieldsFlow(fields, lt, c.Args, to, what, at)
			return
		}
	}
	for _, v := range rc.value(e, nil) {
		if v.t.shape != to.shape || to.ref && to.mut && !v.t.mut {
			continue
		}
		pos := v.pos
		if at.Line > 0 {
			pos = at
		}
		if to.ref && !rc.boundsOutlive(v, to.region, pos, what) {
			continue
		}
		if sub, sup, ok := rc.within(v.t, to, vCo); !ok {
			rc.regionErr(pos, what, sub, sup)
		}
	}
}

// structFlow checks a struct literal of a user struct with one lifetime
// parameter flowing into to, a type of that struct: each field value must
// fit its field type with the lifetime and type parameters replaced by to's.
func (rc *regionCk) structFlow(s *syntax.StructExpr, to *rty, what string, at syntax.Pos) {
	if to.ref || to.def == nil || len(to.lts) != 1 || s.Path == nil {
		return
	}
	var d *TypeDef
	if p := s.Path; len(p.Segments) == 1 && p.Segments[0].Name == "Self" && rc.ck.selfTy.known() {
		d = rc.ck.selfTy.Def
	} else {
		rc.ck.quiet(func() { d, _ = rc.ck.in.resolvePathIn(s.Path, nsType, rc.ck.mod, nil).(*TypeDef) })
	}
	if d != to.def || d.Kind != TDStruct {
		return
	}
	lt := soleLifetime(d)
	if lt == "" {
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
	rc.fieldsFlow(fields, lt, values, to, what, at)
}

// ctorFields returns the fields of the tuple struct or tuple variant a
// call constructs when it is a value of to's user type with one lifetime
// parameter, and that lifetime's name.
func (rc *regionCk) ctorFields(c *syntax.CallExpr, to *rty) ([]FieldDef, string) {
	if to.ref || to.def == nil || len(to.lts) != 1 {
		return nil, ""
	}
	pe, ok := c.Fn.(*syntax.PathExpr)
	if !ok {
		return nil, ""
	}
	var ent any
	rc.ck.quiet(func() { ent = rc.ck.in.resolvePathIn(pe.Path, nsValue, rc.ck.mod, nil) })
	var fields []FieldDef
	switch d := ent.(type) {
	case *VariantDef:
		if d.Def != to.def || d.Kind != syntax.TupleFields {
			return nil, ""
		}
		fields = d.Fields
	case *TypeDef:
		if d != to.def || d.Kind != TDStruct || d.SKind != syntax.TupleFields {
			return nil, ""
		}
		fields = d.Fields
	default:
		return nil, ""
	}
	if len(fields) != len(c.Args) {
		return nil, ""
	}
	lt := soleLifetime(to.def)
	if lt == "" {
		return nil, ""
	}
	return fields, lt
}

// soleLifetime returns the name of the sole lifetime parameter of user
// type d (which may also have type parameters), or "".
func soleLifetime(d *TypeDef) string {
	g := adtGenerics(d)
	if g == nil {
		return ""
	}
	lt := ""
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			if lt != "" {
				return ""
			}
			lt = p.Name
		}
	}
	return lt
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

// fieldsFlow checks values flowing into the fields of a value of type to,
// a user type whose lifetime parameter lt is to's region: each must fit its
// field type with lt and type parameters replaced.
func (rc *regionCk) fieldsFlow(fields []FieldDef, lt string, values []syntax.Expr, to *rty, what string, at syntax.Pos) {
	tp := adtTypeParamMap(to.def, to)
	for i, f := range fields {
		if i >= len(values) || !mentionsLifetime(f.Type, lt) {
			continue
		}
		sub := &regionCk{ck: rc.ck, anon: map[string]bool{}, fresh: 1 << 20, tparams: tp}
		ft := sub.typ(f.Type, nil, 0)
		if sub.bad {
			continue
		}
		rc.rename(ft, lt, to.lts[0])
		rc.flow(values[i], ft, what, at)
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
	if v.ref != to.ref || v.def != to.def || len(v.lts) != len(to.lts) || len(v.args) != len(to.args) {
		return "", "", true
	}
	if v.ref {
		if sub, sup, ok := related(v.region, to.region, mode); !ok {
			return sub, sup, false
		}
		inner := mode
		if to.mut {
			inner = mode.xform(vInv)
		}
		return rc.within(v.elem, to.elem, inner)
	}
	for i := range v.lts {
		m := vUnknown
		if v.def != nil {
			m = mode.xform(rc.adtVariance(v.def, true, i))
		} else if v.isDyn {
			m = mode.xform(vCo)
		}
		if sub, sup, ok := related(v.lts[i], to.lts[i], m); !ok {
			return sub, sup, false
		}
	}
	name, _, _ := strings.Cut(to.shape, "<")
	for i := range v.args {
		m := vUnknown
		switch {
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
	case "Option", "Result", "Box", "Vec", "VecDeque", "Rc", "Arc", "BinaryHeap", "BTreeSet", "BTreeMap", "HashSet", "HashMap", "String":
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
// type t (a user struct with only lifetime parameters, or a reference to
// one): the struct's lifetime parameters become t's regions. nil when not
// modelled.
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
		if gp.Kind != syntax.LifetimeParam {
			return nil // field types may mention type parameters
		}
		lts = append(lts, gp.Name)
	}
	if len(lts) == 0 || len(lts) != len(t.lts) {
		return nil
	}
	for _, f := range st.Fields {
		if f.Name != name {
			continue
		}
		sub := &regionCk{ck: rc.ck, anon: map[string]bool{}, fresh: 1 << 20}
		ft := sub.typ(f.Type, nil, 0)
		if sub.bad || len(ft.regions()) == 0 {
			return nil
		}
		// Rename through placeholders so overlapping names cannot collide.
		for k, lt := range lts {
			rc.rename(ft, lt, "'#"+strconv.Itoa(k))
		}
		for k := range lts {
			rc.rename(ft, "'#"+strconv.Itoa(k), t.lts[k])
		}
		for _, r := range ft.regions() {
			if strings.HasPrefix(r, "'#") || sub.anon[r] {
				return nil
			}
		}
		return ft
	}
	return nil
}
