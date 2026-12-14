package interp

import (
	"slices"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// assocItem is a type-relative path (Type::name) awaiting dispatch.
type assocItem struct {
	Ty    *Ty
	Name  string
	Trait *TraitDef
	Args  *syntax.GenericArgs
	// TraitArgs are the trait's generic arguments in `<T as Trait<..>>::f`;
	// they select and bind the impl's parameters (`impl<const N> Tr<N>`).
	TraitArgs *syntax.GenericArgs
	// Generic marks a path through a type parameter or an associated type
	// projection (`I::Bound::min_value`): it resolves through the bounds,
	// never to a primitive's inherent item of the same name.
	Generic bool
}

// traitItemRef is Trait::name used as a value (UFCS through the trait).
type traitItemRef struct {
	Trait *TraitDef
	Name  string
	Args  *syntax.GenericArgs
	// TraitArgs are the arguments written on the trait segment.
	TraitArgs *syntax.GenericArgs
}

// nativeFnEntity is a runtime-provided free function.
type nativeFnEntity struct {
	Name string
	// Path is the full std path (`std::ptr::read`).
	Path string
	Fn   NativeFn
}

// nativeConst is a runtime-provided constant.
type nativeConst struct {
	V Value
}

var primNames = map[string]func() *TypeDef{
	"i8": func() *TypeDef { return intDefs[I8] }, "i16": func() *TypeDef { return intDefs[I16] },
	"i32": func() *TypeDef { return intDefs[I32] }, "i64": func() *TypeDef { return intDefs[I64] },
	"i128": func() *TypeDef { return intDefs[I128] }, "isize": func() *TypeDef { return intDefs[Isize] },
	"u8": func() *TypeDef { return intDefs[U8] }, "u16": func() *TypeDef { return intDefs[U16] },
	"u32": func() *TypeDef { return intDefs[U32] }, "u64": func() *TypeDef { return intDefs[U64] },
	"u128": func() *TypeDef { return intDefs[U128] }, "usize": func() *TypeDef { return intDefs[Usize] },
	"f32": func() *TypeDef { return f32Def }, "f64": func() *TypeDef { return f64Def },
	"bool": func() *TypeDef { return boolDef }, "char": func() *TypeDef { return charDef },
	"str": func() *TypeDef { return strDef },
}

// lookupName finds name in module m's scope: its items, imports, globs,
// enclosing block scopes, the prelude and extern crates.
func (in *Interp) lookupName(m *Module, name string, ns int) any {
	for scope := m; scope != nil; scope = scope.Parent {
		if e := in.lookupInModule(scope, name, ns, map[*Module]bool{}); e != nil {
			return e
		}
		if !scope.isBlock {
			break
		}
	}
	if ns == nsType {
		switch name {
		case "std", "core", "alloc":
			return in.g.std.Root
		}
		if m != nil && m.Crate != nil && m.Crate.Externs != nil {
			if em, ok := m.Crate.Externs[name]; ok {
				return em
			}
		}
		if ext, ok := in.g.externs[name]; ok {
			return ext.Root
		}
	}
	if prelude := in.g.prelude; prelude != nil && m.Crate != nil {
		if e := in.lookupInModule(prelude, name, ns, map[*Module]bool{}); e != nil {
			return e
		}
	}
	return nil
}

// lookupInModule resolves a name defined in (or imported into) module m.
func (in *Interp) lookupInModule(m *Module, name string, ns int, seen map[*Module]bool) any {
	return in.lookupInModuleRec(m, m, name, ns, seen, false)
}

func (in *Interp) lookupInModuleRec(origin, m *Module, name string, ns int, seen map[*Module]bool, viaGlob bool) any {
	if seen[m] {
		return nil
	}
	seen[m] = true
	var table map[string]any
	if ns == nsType {
		table = m.Types
	} else {
		table = m.Values
	}
	if e, ok := table[name]; ok {
		if ir, ok := e.(*importRef); ok {
			if ir.busy && len(ir.Path) >= 2 && ir.Path[0] != name {
				return nil
			}
			r := in.resolveImport(ir, ns)
			if r != nil {
				return r
			}
		} else {
			return e
		}
	}
	for _, g := range m.Globs {
		if viaGlob && !g.pub && !realModule(origin).within(realModule(m)) {
			continue
		}
		target := in.resolveImport(g, nsType)
		switch t := target.(type) {
		case *Module:
			if t.isPrivate(name, ns) && !realModule(g.From).within(realModule(t)) {
				continue
			}
			if e := in.lookupInModuleRec(origin, t, name, ns, seen, true); e != nil {
				return e
			}
		case *TypeDef:
			if t.Kind == TDEnum {
				if i, ok := t.VariantIdx[name]; ok {
					return t.Variants[i]
				}
			}
		}
	}
	return nil
}

// resolveImport resolves a use path relative to the module containing it.
func (in *Interp) resolveImport(ir *importRef, ns int) any {
	if ir.busy {
		return nil
	}
	ir.busy = true
	defer func() { ir.busy = false }()
	path := ir.Path
	if len(path) == 0 {
		return nil
	}
	var cur any
	start := 0
	switch {
	case len(path) > 0 && path[0] == "":
		start = 1
		if len(path) > 1 {
			switch path[1] {
			case "std", "core", "alloc":
				cur = in.g.std.Root
				start = 2
			default:
				if ir.From != nil && ir.From.Crate != nil && ir.From.Crate.Externs != nil {
					if em, ok := ir.From.Crate.Externs[path[1]]; ok {
						cur = em
						start = 2
					}
				}
				if cur == nil {
					if ext, ok := in.g.externs[path[1]]; ok {
						cur = ext.Root
						start = 2
					}
				}
			}
		}
		if cur == nil {
			cur = ir.From.Crate.Root
		}
	case path[0] == "crate":
		cur, start = ir.From.Crate.Root, 1
	case strings.HasPrefix(path[0], "$crate"):
		cur, start = in.crateForMarker(path[0]), 1
	case path[0] == "self":
		cur, start = realModule(ir.From), 1
	case path[0] == "super":
		cur = realModule(ir.From)
		for start < len(path) && path[start] == "super" {
			m, _ := cur.(*Module)
			if m == nil || m.Parent == nil {
				return nil // `super` past the crate root
			}
			cur = m.Parent
			start++
		}
	default:
		segNs := nsType
		if len(path) == 1 {
			segNs = ns
		}
		from := ir.From
		if from.Crate.Edition < syntax.Edition2018 {
			// 2015: use paths are relative to the crate root.
			from = from.Crate.Root
		}
		// 2018+: the first segment is an extern crate or a name in scope.
		cur = in.lookupNameNoImport(from, path[0], segNs, ir)
		if cur == nil {
			return nil
		}
		start = 1
	}
	walk := func(base any) any {
		c := base
		for i := start; i < len(path); i++ {
			segNs := nsType
			if i == len(path)-1 {
				segNs = ns
			}
			c = in.memberOf(c, path[i], segNs)
			if c == nil {
				return nil
			}
		}
		return c
	}
	if res := walk(cur); res != nil {
		return res
	}
	// Edition 2018+: if `use foo::foo` shadowed extern crate `foo` in nsType with a
	// private submodule `foo::foo`, retry multi-segment `use foo::bar` from the extern crate root.
	if start == 1 && len(path) >= 2 && ir.From != nil && ir.From.Crate != nil && ir.From.Crate.Edition >= syntax.Edition2018 {
		var extRoot *Module
		if ir.From.Crate.Externs != nil {
			extRoot = ir.From.Crate.Externs[path[0]]
		}
		if extRoot == nil {
			if ext, ok := in.g.externs[path[0]]; ok {
				extRoot = ext.Root
			}
		}
		if extRoot != nil && extRoot != cur {
			return walk(extRoot)
		}
	}
	return nil
}

func realModule(m *Module) *Module {
	for m.isBlock {
		m = m.Parent
	}
	return m
}

// crateRelPath spells a module's path from its crate root (`crate::a::b`),
// as rustc's diagnostics do.
func crateRelPath(m *Module) string {
	return "crate" + strings.TrimPrefix(m.Path, m.Crate.Root.Path)
}

// lookupNameNoImport resolves the first segment of a use path; it avoids
// resolving the import being defined to itself.
func (in *Interp) lookupNameNoImport(m *Module, name string, ns int, self *importRef) any {
	switch name {
	case "std", "core", "alloc":
		if _, local := m.Types[name]; !local {
			return in.g.std.Root
		}
	default:
		if ext, ok := in.g.externs[name]; ok {
			if _, local := m.Types[name]; !local {
				return ext.Root
			}
		}
	}
	return in.lookupName(m, name, ns)
}

// memberOf resolves name inside a module, enum, trait or type.
func (in *Interp) memberOf(parent any, name string, ns int) any {
	switch p := parent.(type) {
	case *Module:
		if ns == nsMacro {
			return nil
		}
		e := in.lookupInModule(p, name, ns, map[*Module]bool{})
		if e == nil && ns == nsValue {
			// Tuple structs and unit structs live in both namespaces.
			if d, ok := in.lookupInModule(p, name, nsType, map[*Module]bool{}).(*TypeDef); ok && d.Kind == TDStruct && d.SKind != syntax.NamedFields {
				return d
			}
		}
		return e
	case *TypeDef:
		if p.Kind == TDEnum {
			if i, ok := p.VariantIdx[name]; ok {
				return p.Variants[i]
			}
		}
		return &assocItem{Ty: defTy(p), Name: name}
	case *TypeAlias:
		t := in.resolveTyIn(p.Item.Type, p.Mod, nil, nil)
		if t.known() {
			if t.Def.Kind == TDEnum {
				if i, ok := t.Def.VariantIdx[name]; ok {
					return t.Def.Variants[i]
				}
			}
			return &assocItem{Ty: t, Name: name}
		}
	case *TraitDef:
		return &traitItemRef{Trait: p, Name: name}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Paths

// resolveKey keys resolvePath's cache: the same path node resolves differently
// from different scopes (a checker pass resolving a nested module's pattern
// from the outer module) and namespaces.
type resolveKey struct {
	path *syntax.Path
	mod  *Module
	ns   int
}

// resolvePath resolves a path in the frame's scope.
func (in *Interp) resolvePath(path *syntax.Path, ns int, fr *Frame) any {
	key := resolveKey{path, fr.mod, ns}
	if e, ok := in.g.pathCache[key]; ok {
		return e
	}
	e, cacheable := in.resolvePathFull(path, ns, fr.mod, fr)
	if cacheable && e != nil {
		in.g.pathCache[key] = e
	}
	return e
}

func (in *Interp) resolvePathIn(path *syntax.Path, ns int, m *Module, fr *Frame) any {
	e, _ := in.resolvePathFull(path, ns, m, fr)
	return e
}

// resolvePathFull resolves path. cacheable reports whether the result is
// independent of the frame's generic bindings.
func (in *Interp) resolvePathFull(path *syntax.Path, ns int, m *Module, fr *Frame) (any, bool) {
	segs := path.Segments
	if path.QSelf != nil {
		qty := in.resolveTyFr(path.QSelf, m, fr)
		var tr *TraitDef
		if path.QTrait != nil {
			tr, _ = in.resolvePathIn(path.QTrait, nsType, m, fr).(*TraitDef)
		}
		if len(segs) == 0 {
			return nil, false
		}
		item := &assocItem{Ty: qty, Name: segs[0].Name, Trait: tr, Args: segs[0].Args}
		if path.QTrait != nil && len(path.QTrait.Segments) > 0 {
			item.TraitArgs = path.QTrait.Segments[len(path.QTrait.Segments)-1].Args
		}
		if len(segs) == 1 {
			return item, false
		}
		// <T as Trait>::Assoc::method
		at := in.assocType(qty, segs[0].Name, tr)
		if segs[0].Args != nil && !segs[0].Args.Paren && fr != nil {
			// `<S as Tr>::Rotator::<{3}>::default()`: a generic
			// associated type's own arguments.
			if gt := in.assocTypeGAT(qty, segs[0].Name, tr, in.genericArgTys(segs[0].Args, fr)); gt != nil {
				at = gt
			}
		}
		return in.typeRelative(at, segs[1:]), false
	}
	var cur any
	i := 0
	cacheable := true
	first := segs[0].Name
	switch {
	case path.Global:
		switch first {
		case "std", "core", "alloc":
			cur, i = in.g.std.Root, 1
		default:
			if ext, ok := in.g.externs[first]; ok {
				cur, i = ext.Root, 1
			} else {
				cur = m.Crate.Root
			}
		}
	case first == "crate":
		cur, i = m.Crate.Root, 1
	case strings.HasPrefix(first, "$crate"):
		cur, i = in.crateForMarker(first), 1
	case first == "self" && len(segs) > 1:
		cur, i = realModule(m), 1
	case first == "super":
		cur = realModule(m)
		for i < len(segs) && segs[i].Name == "super" {
			p := realModule(cur.(*Module))
			if p.Parent == nil {
				failCode(segs[i].Pos, "E0433", "too many leading `super` keywords within `%s`: this `super` would go above the crate", crateRelPath(realModule(m)))
			}
			cur = p.Parent
			i++
		}
	case first == "Self":
		cacheable = false
		var st *Ty
		if fr != nil {
			st = fr.selfTy
		}
		if st == nil {
			return nil, false
		}
		if len(segs) == 1 {
			if ns == nsValue && st.known() {
				return st.Def, false
			}
			return st, false
		}
		return in.typeRelative(st, segs[1:]), false
	default:
		if fr != nil {
			if t := fr.tyParam(in, first); t != nil {
				cacheable = false
				if len(segs) == 1 {
					return t, false
				}
				return markGeneric(in.typeRelative(t, segs[1:])), false
			}
		}
		segNs := nsType
		if len(segs) == 1 {
			segNs = ns
		}
		cur = in.lookupName(m, first, segNs)
		if cur == nil && len(segs) == 1 && ns == nsValue {
			if d, ok := in.lookupName(m, first, nsType).(*TypeDef); ok && d.SKind != syntax.NamedFields {
				cur = d
			}
		}
		if cur == nil {
			if mk, ok := primNames[first]; ok {
				d := mk()
				if len(segs) == 1 {
					return d, true
				}
				return in.typeRelative(defTy(d), segs[1:]), true
			}
			return nil, false
		}
		i = 1
	}
	for ; i < len(segs); i++ {
		segNs := nsType
		if i == len(segs)-1 {
			segNs = ns
		}
		switch c := cur.(type) {
		case *TypeDef:
			if c.Kind == TDEnum {
				if vi, ok := c.VariantIdx[segs[i].Name]; ok {
					cur = c.Variants[vi]
					continue
				}
			}
			t := defTy(c)
			if segs[i-1].Args != nil {
				t = in.applyArgs(c, segs[i-1].Args, m, fr)
				cacheable = false
			}
			return in.typeRelative(t, segs[i:]), cacheable
		case *TypeAlias:
			t := in.resolveTyIn(c.Item.Type, c.Mod, nil, nil)
			if t.known() && t.Def.Kind == TDEnum {
				if vi, ok := t.Def.VariantIdx[segs[i].Name]; ok {
					cur = t.Def.Variants[vi]
					continue
				}
			}
			return in.typeRelative(t, segs[i:]), cacheable
		case *TraitDef:
			if i != len(segs)-1 {
				return nil, false
			}
			var targs *syntax.GenericArgs
			if i > 0 {
				targs = segs[i-1].Args // `Bar::<bool>::bar`
			}
			return &traitItemRef{Trait: c, Name: segs[i].Name, Args: segs[i].Args, TraitArgs: targs}, cacheable
		case *Ty:
			return in.typeRelative(c, segs[i:]), false
		}
		prev := cur
		cur = in.memberOf(cur, segs[i].Name, segNs)
		if cur == nil {
			if i == 1 && !path.Global {
				if mod, ok := prev.(*Module); ok && mod.Crate == in.g.std {
					if mk, ok := primNames[first]; ok {
						return in.typeRelative(defTy(mk()), segs[1:]), cacheable
					}
				}
			}
			return nil, false
		}
	}
	if segs[len(segs)-1].Args != nil {
		cacheable = false
	}
	return cur, cacheable
}

// typeRelative resolves Type::rest.
func (in *Interp) typeRelative(t *Ty, rest []syntax.PathSegment) any {
	if len(rest) == 0 {
		return t
	}
	if len(rest) > 1 {
		at := in.assocType(t, rest[0].Name, nil)
		return markGeneric(in.typeRelative(at, rest[1:]))
	}
	if t.known() && t.Def.Kind == TDEnum {
		if vi, ok := t.Def.VariantIdx[rest[0].Name]; ok {
			return t.Def.Variants[vi]
		}
	}
	return &assocItem{Ty: t, Name: rest[0].Name, Args: rest[0].Args}
}

// markGeneric flags an assocItem reached through a type parameter or a
// projection (see assocItem.Generic).
func markGeneric(r any) any {
	if a, ok := r.(*assocItem); ok {
		a.Generic = true
	}
	return r
}

func (in *Interp) crateForMarker(seg string) *Module {
	if seg == "$crate:std" {
		return in.g.std.Root
	}
	if cname, ok := strings.CutPrefix(seg, "$crate:"); ok && cname != "" && cname != "main" {
		if ext, ok2 := in.g.externs[cname]; ok2 {
			return ext.Root
		}
	}
	if in.g.main != nil {
		return in.g.main.Root
	}
	return in.g.loadingRoot
}

// ---------------------------------------------------------------------------
// Types

// tyParam returns the binding of a generic parameter visible in the frame,
// or nil when name is not a generic parameter.
func (fr *Frame) tyParam(in *Interp, name string) *Ty {
	if fr.tyEnv != nil {
		if t, ok := fr.tyEnv[name]; ok {
			if t == nil || t.K == TyParam {
				b := in.bindLazy(fr, name)
				for lf := fr.lazyFr; b == nil && lf != nil; lf = lf.lazyFr {
					b = in.bindLazy(lf, name)
				}
				if b != nil {
					fr.tyEnv[name] = b
					return b
				}
				return &Ty{K: TyParam, Name: name}
			}
			return t
		}
	}
	return nil
}

func (in *Interp) resolveTy(t syntax.Type, fr *Frame) *Ty {
	return in.resolveTyFr(t, fr.mod, fr)
}

// arrayLen evaluates an array length. A const generic parameter that is not
// bound in the current context (e.g. while computing expected types at a
// call site) yields 0.
func (in *Interp) arrayLen(e syntax.Expr, m *Module, fr *Frame) int {
	in.g.mem.lenDepth++
	defer func() {
		in.g.mem.lenDepth--
		if r := recover(); r != nil {
			if _, cyc := r.(layoutCycle); cyc {
				failCode(startPos(e), "E0391", "cycle detected when evaluating type-level constant")
			}
			panic(r)
		}
	}()
	if _, infer := e.(*syntax.UnderscoreExpr); infer {
		return -1 // `[T; _]`: inferred from the value
	}
	if in.unboundConstParam(e, fr) {
		return -1 // fixed by a later use of the value (see LazyRepeat)
	}
	if pe, ok := e.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && pe.Path.QSelf == nil {
		seg := pe.Path.Segments[0]
		if fr != nil {
			if c := in.lookupVar(fr, seg.Name, seg.Mark); c != nil {
				return c.Int()
			}
			if t := fr.tyEnv[seg.Name]; t != nil && t.Const != nil {
				return t.Const.Int()
			}
			if v, ok := in.implConstParam(seg.Name, fr); ok {
				return v.Int()
			}
		}
		if in.lookupName(m, seg.Name, nsValue) == nil {
			return 0
		}
	}
	if fr != nil {
		return in.eval(e, fr, usizeTy).Int()
	}
	return in.evalConstExpr(e, m, usizeTy).Int()
}

// unboundConstParam reports whether e names a const generic parameter of
// the frame's function or impl that no argument, turbofish or self type
// has bound (`Foo::new()` with N fixed only by a later use).
func (in *Interp) unboundConstParam(e syntax.Expr, fr *Frame) bool {
	pe, ok := e.(*syntax.PathExpr)
	if !ok || fr == nil || len(pe.Path.Segments) != 1 || pe.Path.QSelf != nil || pe.Path.Global {
		return false
	}
	seg := pe.Path.Segments[0]
	if in.lookupVar(fr, seg.Name, seg.Mark) != nil {
		return false
	}
	if t := fr.tyEnv[seg.Name]; t != nil && t.Const != nil {
		return false
	}
	if _, ok := in.implConstParam(seg.Name, fr); ok {
		return false
	}
	isConst := func(g *syntax.Generics) bool {
		for _, p := range g.Params {
			if p.Kind == syntax.ConstParam && p.Name == seg.Name {
				return true
			}
		}
		return false
	}
	return fr.fn != nil && fr.fn.Item != nil && isConst(&fr.fn.Item.Sig.Generics) ||
		fr.impl != nil && fr.impl.Item != nil && isConst(&fr.impl.Item.Generics)
}

func (in *Interp) resolveTyFr(t syntax.Type, m *Module, fr *Frame) *Ty {
	if fr == nil {
		return in.resolveTyIn(t, m, nil, nil)
	}
	return in.resolveTyCtx(t, m, fr, nil, nil)
}

// resolveTyIn resolves a type with an explicit generic environment.
func (in *Interp) resolveTyIn(t syntax.Type, m *Module, env map[string]*Ty, self *Ty) *Ty {
	return in.resolveTyCtx(t, m, nil, env, self)
}

func (in *Interp) resolveTyCtx(t syntax.Type, m *Module, fr *Frame, env map[string]*Ty, self *Ty) *Ty {
	switch t := t.(type) {
	case nil:
		return defTy(tupleDef)
	case *syntax.PathType:
		return in.resolvePathType(t.Path, m, fr, env, self)
	case *syntax.RefType:
		r := defTy(refDef, in.resolveTyCtx(t.Elem, m, fr, env, self))
		r.Mut = t.Mut
		if t.Lifetime != "" {
			r.Lifetimes = []string{t.Lifetime}
		}
		return r
	case *syntax.PtrType:
		r := defTy(ptrDef, in.resolveTyCtx(t.Elem, m, fr, env, self))
		r.Mut = t.Mut
		return r
	case *syntax.SliceType:
		return defTy(sliceDef, in.resolveTyCtx(t.Elem, m, fr, env, self))
	case *syntax.ArrayType:
		r := defTy(arrayDef, in.resolveTyCtx(t.Elem, m, fr, env, self))
		r.Len = in.arrayLen(t.Len, m, fr)
		if pe, ok := t.Len.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && pe.Path.QSelf == nil {
			// `[T; N]` with N a const parameter of the environment: bound,
			// its value; unbound, the length is fixed by a later use.
			if c, ok := env[pe.Path.Segments[0].Name]; ok {
				switch {
				case c != nil && c.Const != nil:
					r.Len = c.Const.Int()
				case c == nil || c.K == TyParam || c.K == TyInfer:
					// Named, so an instantiation can attach its const variable.
					r.Len, r.Name = -1, pe.Path.Segments[0].Name
				}
			}
		}
		return r
	case *syntax.TupleType:
		args := make([]*Ty, len(t.Elems))
		for i, e := range t.Elems {
			args[i] = in.resolveTyCtx(e, m, fr, env, self)
		}
		return defTy(tupleDef, args...)
	case *syntax.ParenType:
		return in.resolveTyCtx(t.Elem, m, fr, env, self)
	case *syntax.NeverType:
		return &Ty{K: TyNever}
	case *syntax.InferType:
		return inferTy
	case *syntax.ImplTraitType:
		r := in.boundsTy(t.Bounds, m, fr, env, self)
		r.IsImpl = true
		for _, b := range t.Bounds {
			if b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
				r.MaybeUnsized = true
			}
		}
		return r
	case *syntax.DynTraitType:
		return in.boundsTy(t.Bounds, m, fr, env, self)
	case *syntax.FnPtrType:
		args := make([]*Ty, 0, len(t.Params)+1)
		for _, p := range t.Params {
			args = append(args, in.resolveTyCtx(p, m, fr, env, self))
		}
		r := defTy(fnPtrDef, args...)
		r.Assoc = map[string]*Ty{"Output": in.resolveTyCtx(t.Ret, m, fr, env, self)}
		if len(t.ForLifetimes) > 0 {
			r.ForLifetimes = t.ForLifetimes
		}
		return r
	case *syntax.MacroType:
		return in.resolveTyCtx(in.expandTypeMacro(t.Mac, m), m, fr, env, self)
	}
	return inferTy
}

func (in *Interp) boundsTy(bounds []syntax.Bound, m *Module, fr *Frame, env map[string]*Ty, self *Ty) *Ty {
	r := &Ty{K: TyDyn}
	for _, b := range bounds {
		if b.Trait == nil {
			continue
		}
		tr, ok := in.resolvePathIn(b.Trait, nsType, m, fr).(*TraitDef)
		if !ok {
			continue
		}
		r.Traits = append(r.Traits, tr)
		if len(r.Traits) == 1 && len(b.ForLifetimes) > 0 {
			r.ForLifetimes = b.ForLifetimes
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Args == nil {
			continue
		}
		if r.Assoc == nil {
			r.Assoc = map[string]*Ty{}
		}
		if last.Args.Paren {
			for _, a := range last.Args.Inputs {
				r.Args = append(r.Args, in.resolveTyCtx(a, m, fr, env, self))
			}
			r.Assoc["Output"] = in.resolveTyCtx(last.Args.Output, m, fr, env, self)
			continue
		}
		for _, a := range last.Args.Args {
			if a.AssocName != "" && a.Type != nil {
				r.Assoc[a.AssocName] = in.resolveTyCtx(a.Type, m, fr, env, self)
			} else if len(r.Traits) == 1 && a.Lifetime != "" {
				r.Lifetimes = append(r.Lifetimes, a.Lifetime)
			} else if len(r.Traits) == 1 && a.AssocName == "" && a.Lifetime == "" && a.Type != nil {
				r.TraitArgs = append(r.TraitArgs, in.resolveTyCtx(a.Type, m, fr, env, self))
			}
		}
	}
	return r
}

// shadowsPrim reports whether name, a primitive type's name, is declared or
// imported in m as a type. A module of that name (`use std::i8;`) does not
// shadow the primitive, as in rustc.
func (in *Interp) shadowsPrim(m *Module, name string) bool {
	if _, ok := m.Types[name]; !ok {
		return false
	}
	_, isMod := in.lookupName(m, name, nsType).(*Module)
	return !isMod
}

func (in *Interp) resolvePathType(path *syntax.Path, m *Module, fr *Frame, env map[string]*Ty, self *Ty) *Ty {
	segs := path.Segments
	if path.QSelf == nil && !path.Global {
		first := segs[0].Name
		var base *Ty
		switch {
		case env != nil && env[first] != nil:
			base = env[first]
		case first == "Self" && (self != nil || fr != nil):
			base = self
			if base == nil {
				base = fr.selfTy
			}
		case fr != nil:
			base = fr.tyParam(in, first)
		}
		if base == nil && env != nil {
			if _, ok := env[first]; ok {
				base = &Ty{K: TyParam, Name: first}
			}
		}
		if base != nil {
			for _, s := range segs[1:] {
				base = in.assocType(base, s.Name, nil)
			}
			return base
		}
		if len(segs) == 1 {
			if mk, ok := primNames[first]; ok && !in.shadowsPrim(m, first) {
				return defTy(mk())
			}
		}
	}
	if path.QSelf != nil {
		qty := in.resolveTyCtx(path.QSelf, m, fr, env, self)
		var tr *TraitDef
		var targs []*Ty
		if path.QTrait != nil {
			tr, _ = in.resolvePathIn(path.QTrait, nsType, m, fr).(*TraitDef)
			if qs := path.QTrait.Segments; len(qs) > 0 && qs[len(qs)-1].Args != nil && !qs[len(qs)-1].Args.Paren {
				for _, a := range qs[len(qs)-1].Args.Args {
					if a.Type != nil && a.AssocName == "" {
						targs = append(targs, in.resolveTyCtx(a.Type, m, fr, env, self))
					}
				}
			}
		}
		t := qty
		for i, s := range segs {
			if i == 0 && tr != nil && len(targs) > 0 {
				// `<N1 as Add<N2>>::Output`: the trait's arguments select the impl.
				t = in.assocTypeArgs(t, s.Name, tr, targs)
			} else {
				t = in.assocType(t, s.Name, tr)
			}
			tr = nil
		}
		return t
	}
	e, _ := in.resolvePathFull(path, nsType, m, fr)
	last := segs[len(segs)-1]
	switch d := e.(type) {
	case *TypeDef:
		return in.applyArgsCtx(d, last.Args, m, fr, env, self)
	case *TypeAlias:
		aliasEnv := map[string]*Ty{}
		i := 0
		if last.Args != nil {
			for _, a := range last.Args.Args {
				if a.Type != nil && i < len(d.Generics) {
					aliasEnv[d.Generics[i]] = in.resolveTyCtx(a.Type, m, fr, env, self)
					i++
				}
			}
		}
		// An omitted argument takes the parameter's default (winnow's
		// `type Result<O, E = ContextError>` written `Result<u32>`).
		if i < len(d.Generics) && d.Item != nil {
			for _, gp := range d.Item.Generics.Params {
				if gp.Kind != syntax.TypeParam || gp.Default == nil {
					continue
				}
				if _, set := aliasEnv[gp.Name]; set {
					continue
				}
				aliasEnv[gp.Name] = in.resolveTyIn(gp.Default, d.Mod, aliasEnv, nil)
			}
		}
		return in.resolveTyIn(d.Item.Type, d.Mod, aliasEnv, nil)
	case *TraitDef:
		return &Ty{K: TyDyn, Traits: []*TraitDef{d}}
	case *Ty:
		return d
	case *assocItem:
		return in.assocType(d.Ty, d.Name, d.Trait)
	case *VariantDef:
		return defTy(d.Def)
	}
	return inferTy
}

func (in *Interp) applyArgs(d *TypeDef, args *syntax.GenericArgs, m *Module, fr *Frame) *Ty {
	return in.applyArgsCtx(d, args, m, fr, nil, nil)
}

func (in *Interp) applyArgsCtx(d *TypeDef, args *syntax.GenericArgs, m *Module, fr *Frame, env map[string]*Ty, self *Ty) *Ty {
	t := defTy(d)
	if args == nil {
		return t
	}
	for _, a := range args.Args {
		switch {
		case a.Lifetime != "":
			t.Lifetimes = append(t.Lifetimes, a.Lifetime)
		case a.Type != nil && a.AssocName == "":
			t.Args = append(t.Args, in.resolveTyCtx(a.Type, m, fr, env, self))
		case a.Const != nil:
			// `S<{N}>` / `S<N>` naming a const generic parameter in scope.
			if name := constArgParam(a.Const); name != "" {
				if pt, ok := env[name]; ok {
					if pt == nil {
						pt = &Ty{K: TyParam, Name: name}
					}
					t.Args = append(t.Args, pt)
					continue
				}
				if fr != nil {
					if pt, ok := fr.tyEnv[name]; ok && pt != nil {
						t.Args = append(t.Args, pt)
						continue
					}
				}
			}
			// const generic argument: record its value as an array length.
			var v Value
			if fr != nil {
				v = in.eval(a.Const, fr, nil)
			} else {
				v = in.evalConstExpr(a.Const, m, nil)
			}
			t.Args = append(t.Args, constTy(v))
		}
	}
	return t
}

// fillDefaultArgs appends the defaults of trailing defaulted type
// parameters a written type left out (`Map<K, V>` for `struct Map<K, V, S =
// RandomState>`), each resolved with the arguments before it, as rustc
// does.
func (in *Interp) fillDefaultArgs(d *TypeDef, t *Ty) {
	var gps []syntax.GenericParam
	switch it := d.Item.(type) {
	case *syntax.StructItem:
		gps = it.Generics.Params
	case *syntax.EnumItem:
		gps = it.Generics.Params
	default:
		return
	}
	env := map[string]*Ty{}
	i := 0
	for _, gp := range gps {
		if gp.Kind == syntax.LifetimeParam {
			continue
		}
		if i < len(t.Args) {
			env[gp.Name] = t.Args[i]
			i++
			continue
		}
		if gp.Kind != syntax.TypeParam || gp.Default == nil {
			return
		}
		dt := in.resolveTyIn(gp.Default, d.Mod, env, nil)
		if !dt.known() {
			return
		}
		t.Args = append(t.Args, dt)
		env[gp.Name] = dt
		i++
	}
}

// constArgParam returns the name a const argument `N` or `{N}` refers to.
func constArgParam(e syntax.Expr) string {
	if b, ok := e.(*syntax.BlockExpr); ok && len(b.Stmts) == 1 {
		if es, ok := b.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
			e = es.Expr
		}
	}
	if pe, ok := e.(*syntax.PathExpr); ok && pe.Path.QSelf == nil && len(pe.Path.Segments) == 1 {
		return pe.Path.Segments[0].Name
	}
	return ""
}

// assocType resolves an associated type projection T::Name.
func (in *Interp) assocType(t *Ty, name string, tr *TraitDef) *Ty {
	if t == nil {
		return inferTy
	}
	if t.Assoc != nil {
		if a, ok := t.Assoc[name]; ok {
			return a
		}
	}
	if !t.known() {
		return inferTy
	}
	impls := t.Def.Impls
	// `impl Stream for &'i str` is registered on str (see addImpl): a
	// reference's projection also looks there, among impls written for a
	// reference self type that t matches.
	for inner := t; inner.known() && inner.Def == refDef && len(inner.Args) > 0 && inner.Args[0].known(); {
		inner = inner.Args[0]
		for _, im := range inner.Def.Impls {
			if refDepth(im.SelfAST) > 0 && in.implMatchesTy(im, t) {
				impls = append(slices.Clip(impls), im)
			}
		}
	}
	var fallback *Impl
	for _, im := range impls {
		if tr != nil && im.Trait != tr {
			continue
		}
		if _, ok := im.Types[name]; !ok {
			continue
		}
		// Several impls for one constructor (winnow's `Stream for &'i
		// str` and `for &'i [u8]`): the one whose self type is t's.
		if len(t.Args) > 0 && !in.implMatchesTy(im, t) {
			if fallback == nil {
				fallback = im
			}
			continue
		}
		env := in.implEnvFor(im, t)
		return in.resolveTyIn(im.Types[name], im.Mod, env, t)
	}
	if fallback != nil {
		env := in.implEnvFor(fallback, t)
		return in.resolveTyIn(fallback.Types[name], fallback.Mod, env, t)
	}
	if r := nativeAssocType(t, name); r != nil {
		return r
	}
	if r := in.blanketAssocType(t, name, tr); r != nil {
		return r
	}
	return inferTy
}

// assocTypeGAT resolves T::Name<args> for a generic associated type of an
// impl of tr (`type Rotator<const N: u32> = Rotator<N>;`): the impl's
// parameters bind from t, the alias's own from args. nil when no impl
// declares Name with parameters.
func (in *Interp) assocTypeGAT(t *Ty, name string, tr *TraitDef, args []*Ty) *Ty {
	if !t.known() || len(args) == 0 {
		return nil
	}
	for _, im := range t.Def.Impls {
		if (tr != nil && im.Trait != tr) || im.Item == nil {
			continue
		}
		at, ok := im.Types[name]
		if !ok {
			continue
		}
		for _, it := range im.Item.Items {
			ta, isTA := it.(*syntax.TypeAliasItem)
			if !isTA || ta.Type != at || len(ta.Generics.Params) == 0 {
				continue
			}
			env := in.implEnvFor(im, t)
			if env == nil {
				env = map[string]*Ty{}
			}
			i := 0
			for _, gp := range ta.Generics.Params {
				if gp.Kind == syntax.LifetimeParam {
					continue
				}
				if i < len(args) && args[i] != nil {
					env[gp.Name] = args[i]
				}
				i++
			}
			return in.resolveTyIn(at, im.Mod, env, t)
		}
	}
	return nil
}

// blanketAssocType resolves T::Name through a blanket impl of tr
// (`impl<F: FnOnce(Marker) -> T, T: Token> Peek for F { type Token = T; }`):
// the self parameter binds to t, and parameters named in an Fn-family bound's
// output bind from t's Output (a fn item's return type). nil when none applies.
func (in *Interp) blanketAssocType(t *Ty, name string, tr *TraitDef) *Ty {
	out := t.Assoc["Output"]
	for _, im := range in.g.blanketImpls {
		at, ok := im.Types[name]
		if !ok || tr != nil && im.Trait != tr || !in.blanketApplies(im, t) {
			continue
		}
		env := map[string]*Ty{}
		for _, p := range im.Params {
			env[p] = nil
		}
		in.unifyAST(im.SelfAST, t, im.Mod, env)
		if im.Item != nil && out.known() {
			for _, gp := range im.Item.Generics.Params {
				if env[gp.Name] == nil {
					continue // only bounds on the bound self parameter
				}
				for _, b := range gp.Bounds {
					if b.Trait == nil || len(b.Trait.Segments) == 0 {
						continue
					}
					seg := b.Trait.Segments[len(b.Trait.Segments)-1]
					if (seg.Name == "Fn" || seg.Name == "FnMut" || seg.Name == "FnOnce") && seg.Args != nil && seg.Args.Output != nil {
						in.unifyAST(seg.Args.Output, out, im.Mod, env)
					}
				}
			}
		}
		for k, v := range env {
			if v == nil {
				env[k] = &Ty{K: TyParam, Name: k}
			}
		}
		if r := in.resolveTyIn(at, im.Mod, env, t); r.known() {
			return r
		}
	}
	return nil
}

// assocTypeArgs resolves `<T as Tr<targs>>::Name`: only impls of Tr whose
// self type matches t and whose trait arguments match targs count, with
// their parameters bound from both. Unknown unless exactly one impl matches
// (typenum's `Add` has one impl per operand shape).
func (in *Interp) assocTypeArgs(t *Ty, name string, tr *TraitDef, targs []*Ty) *Ty {
	if t == nil || !t.known() {
		return inferTy
	}
	var found *Ty
	n := 0
	for _, im := range t.Def.Impls {
		if im.Trait != tr {
			continue
		}
		at, ok := im.Types[name]
		if !ok || !in.implMatchesTy(im, t) || !in.implMatchesTraitArgs(im, targs) {
			continue
		}
		env := in.traitArgBindings(im, targs, nil, in.implEnvFor(im, t))
		found = in.resolveTyIn(at, im.Mod, env, t)
		n++
	}
	if n != 1 {
		return inferTy
	}
	return found
}

// implEnvFor binds an impl's generic parameters by matching its self type
// against t.
func (in *Interp) implEnvFor(im *Impl, t *Ty) map[string]*Ty {
	if len(im.Params) == 0 {
		return nil
	}
	env := map[string]*Ty{}
	for _, p := range im.Params {
		env[p] = nil
	}
	in.unifyAST(im.SelfAST, t, im.Mod, env)
	in.bindTraitDefaultArgs(im, env)
	for k, v := range env {
		if v == nil {
			env[k] = &Ty{K: TyParam, Name: k}
		}
	}
	return env
}

// bindTraitDefaultArgs binds impl params that appear only as trait arguments
// (`impl<E: Error> IntoDeserializer<'de, E> for u32`) to the trait's concrete
// declared default (serde's `E = value::Error`) when nothing bound them.
// A default naming Self or another trait parameter (`Rhs = Self`) is left
// to the call's argument types.
func (in *Interp) bindTraitDefaultArgs(im *Impl, env map[string]*Ty) {
	if im.Trait == nil || im.Trait.Item == nil || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
		return
	}
	ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
	if ga == nil {
		return
	}
	tnames := map[string]bool{"Self": true}
	var tparams []syntax.GenericParam
	for _, gp := range im.Trait.Item.Generics.Params {
		tnames[gp.Name] = true
		if gp.Kind == syntax.TypeParam {
			tparams = append(tparams, gp)
		}
	}
	i := 0
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" || a.Const != nil {
			continue
		}
		if i >= len(tparams) {
			break
		}
		gp := tparams[i]
		i++
		ap, ok := a.Type.(*syntax.PathType)
		if !ok || ap.Path == nil || len(ap.Path.Segments) != 1 || ap.Path.Segments[0].Args != nil || gp.Default == nil || syntaxMentions(gp.Default, tnames) {
			continue
		}
		name := ap.Path.Segments[0].Name
		if cur, isParam := env[name]; !isParam || cur != nil {
			continue
		}
		t := in.resolveTyIn(gp.Default, im.Trait.Mod, nil, nil)
		if t.known() {
			env[name] = t
		}
	}
}

// syntaxMentions reports whether type t names any of names as a path's
// first segment.
func syntaxMentions(t syntax.Type, names map[string]bool) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 && names[pt.Path.Segments[0].Name] {
			found = true
		}
		return !found
	})
	return found
}

// unifyAST binds generic parameters (keys of env with nil values) by
// structurally matching the AST type against a runtime type.
func (in *Interp) unifyAST(ast syntax.Type, t *Ty, m *Module, env map[string]*Ty) {
	if t == nil || t.K == TyInfer && t.Const == nil {
		return
	}
	switch a := ast.(type) {
	case *syntax.PathType:
		segs := a.Path.Segments
		if len(segs) == 1 && a.Path.QSelf == nil {
			if cur, ok := env[segs[0].Name]; ok {
				if cur == nil || cur.K == TyParam || cur.K == TyInfer {
					env[segs[0].Name] = t
				}
				return
			}
		}
		last := segs[len(segs)-1]
		if last.Args == nil || !t.known() {
			return
		}
		if last.Args.Paren {
			// Fn(A) -> B against a closure/fn type
			if t.Assoc != nil {
				in.unifyAST(last.Args.Output, t.Assoc["Output"], m, env)
			}
			return
		}
		i := 0
		for _, ga := range last.Args.Args {
			switch {
			case ga.Type != nil && ga.AssocName == "":
				if i < len(t.Args) {
					in.unifyAST(ga.Type, t.Args[i], m, env)
				}
				i++
			case ga.Const != nil:
				// `S<{N}>` binds the const parameter N.
				if name := constArgParam(ga.Const); name != "" && i < len(t.Args) {
					if cur, ok := env[name]; ok && (cur == nil || cur.Const == nil) && t.Args[i] != nil && t.Args[i].Const != nil {
						env[name] = t.Args[i]
					}
				}
				i++
			}
		}
	case *syntax.RefType:
		if t.known() && t.Def == refDef {
			in.unifyAST(a.Elem, t.arg(0), m, env)
		} else {
			in.unifyAST(a.Elem, t, m, env)
		}
	case *syntax.SliceType:
		if t.known() {
			in.unifyAST(a.Elem, t.arg(0), m, env)
		}
	case *syntax.ArrayType:
		if t.known() {
			in.unifyAST(a.Elem, t.arg(0), m, env)
			// [T; N] binds a const parameter N to the array length.
			if pe, ok := a.Len.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && t.Def == arrayDef {
				if cur, ok := env[pe.Path.Segments[0].Name]; ok && (cur == nil || cur.Const == nil) {
					env[pe.Path.Segments[0].Name] = constTy(usizeV(t.Len))
				}
			}
		}
	case *syntax.TupleType:
		if t.known() && t.Def == tupleDef {
			for i, e := range a.Elems {
				in.unifyAST(e, t.arg(i), m, env)
			}
		}
	case *syntax.ParenType:
		in.unifyAST(a.Elem, t, m, env)
	case *syntax.ImplTraitType:
		in.unifyBounds(a.Bounds, t, m, env)
	case *syntax.DynTraitType:
		in.unifyBounds(a.Bounds, t, m, env)
	}
}

func (in *Interp) unifyBounds(bounds []syntax.Bound, t *Ty, m *Module, env map[string]*Ty) {
	for _, b := range bounds {
		if b.Trait == nil {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Args == nil {
			continue
		}
		if last.Args.Paren && t.Assoc != nil {
			in.unifyAST(last.Args.Output, t.Assoc["Output"], m, env)
		}
		for _, a := range last.Args.Args {
			if a.AssocName != "" && a.Type != nil && t.Assoc != nil {
				in.unifyAST(a.Type, t.Assoc[a.AssocName], m, env)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Value types

// typeDefOf returns the nominal type of a runtime value.
func typeDefOf(v Value) *TypeDef {
	switch v.T {
	case VUnit, VTuple:
		return tupleDef
	case VBool:
		return boolDef
	case VChar:
		return charDef
	case VInt:
		if v.K == uint8(IUnk) {
			return intDefs[I32]
		}
		return intDefs[v.K]
	case VFloat:
		if v.K == F32 {
			return f32Def
		}
		return f64Def
	case VStr:
		return strDef
	case VString:
		return stringDef
	case VArray:
		return arrayDef
	case VVec:
		return vecDef
	case VSlice:
		return sliceDef
	case VStruct:
		return v.Struct().Def
	case VEnum:
		return v.Enum().Def
	case VRef:
		return refDef
	case VPtr:
		return ptrDef
	case VBox:
		return boxDef
	case VFn:
		return fnPtrDef
	case VNative:
		if d := nativeDefs[v.R.(Native).TypeName()]; d != nil {
			return d
		}
	}
	return nil
}

// valueTy computes a best-effort full type of a runtime value.
func (in *Interp) valueTy(v Value) *Ty {
	return in.valueTyDepth(v, 0)
}

func (in *Interp) valueTyDepth(v Value, depth int) *Ty {
	if depth > 6 {
		return inferTy
	}
	switch v.T {
	case VInt:
		if v.K == uint8(IUnk) {
			return &Ty{K: TyInfer, Def: nil, Name: "{integer}"}
		}
	case VFloat:
		if v.K == FUnk {
			return &Ty{K: TyInfer, Name: "{float}"}
		}
	case VTuple:
		l := v.List().E
		args := make([]*Ty, len(l))
		for i, e := range l {
			args[i] = in.valueTyDepth(e, depth+1)
		}
		return defTy(tupleDef, args...)
	case VArray, VVec, VSlice:
		if el := v.List().Elem; el != nil {
			t := defTy(typeDefOf(v), el)
			t.Len = len(v.List().E)
			return t
		}
		l := v.List().E
		var et *Ty = inferTy
		if len(l) > 0 {
			et = in.valueTyDepth(l[0], depth+1)
		}
		t := defTy(typeDefOf(v), et)
		t.Len = len(l)
		return t
	case VRef:
		t := defTy(refDef, in.valueTyDepth(*v.Ref(), depth+1))
		t.Mut = v.K == 1
		return t
	case VPtr:
		// The pointee type decides between impls on `*const T` / `*const [T]`.
		pt := inferTy
		switch r := v.R.(type) {
		case *Value:
			if r != nil {
				pt = in.valueTyDepth(*r, depth+1)
			}
		case *NullPtr:
			if r.Elem != nil {
				pt = r.Elem
			}
		case *BytePtr:
			if r.Elem != nil {
				pt = r.Elem
			}
		case *ElemPtr:
			if full := r.L.E[:cap(r.L.E)]; r.L.Elem != nil {
				pt = r.L.Elem
			} else if r.I >= 0 && r.I < len(full) {
				pt = in.valueTyDepth(full[r.I], depth+1)
			} else if len(full) > 0 {
				// One past the end (`as_mut_ptr().add(len)`): the list's items
				// share the pointee type.
				pt = in.valueTyDepth(full[0], depth+1)
			}
		}
		return defTy(ptrDef, pt)
	case VBox:
		b := v.R.(*Box)
		if b.Ty != nil {
			return b.Ty
		}
		return defTy(boxDef, in.valueTyDepth(b.V, depth+1))
	case VStruct:
		s := v.Struct()
		if s.Def.Kind == TDUnion {
			return in.unionTy(s, unionSt(s), nil)
		}
		if s.Ty != nil {
			return s.Ty
		}
		return in.adtValueTy(s.Def, s.Def.Fields, s.F, depth)
	case VEnum:
		en := v.Enum()
		if en.Ty != nil {
			return en.Ty
		}
		return in.adtValueTy(en.Def, en.Def.Variants[en.V].Fields, en.F, depth)
	case VNative:
		if tn, ok := v.R.(interface{ valueTy(*Interp) *Ty }); ok {
			return tn.valueTy(in)
		}
	case VFn:
		c := v.R.(*Callable)
		if c.FnTy != nil {
			return c.FnTy
		}
		if c.Kind == CClosure {
			t := &Ty{K: TyDef, Def: fnPtrDef, Closure: c.Closure.expr}
			if c.Closure.retTy != nil {
				t.Assoc = map[string]*Ty{"Output": c.Closure.retTy}
			}
			return t
		}
		if c.Kind == CUser && c.Fn != nil && c.Fn.Item != nil && c.Fn.Impl == nil && c.Fn.Item.Sig.SelfParam == nil && len(c.Fn.Item.Sig.Generics.Params) == 0 && c.Fn.Item.Sig.Ret != nil {
			// A non-generic free fn item: its return type is the Fn
			// output (blanket `impl<F: FnOnce(..) -> T>` binds T from it).
			return &Ty{K: TyDef, Def: fnPtrDef, Assoc: map[string]*Ty{"Output": in.resolveTyIn(c.Fn.Item.Sig.Ret, c.Fn.Mod, nil, nil)}}
		}
	}
	d := typeDefOf(v)
	if d == nil {
		return inferTy
	}
	return defTy(d)
}

func (in *Interp) adtValueTy(def *TypeDef, fields []FieldDef, vals []Value, depth int) *Ty {
	t := defTy(def)
	if len(def.Generics) == 0 {
		return t
	}
	env := map[string]*Ty{}
	for _, g := range def.Generics {
		env[g] = nil
	}
	for i, f := range fields {
		if i < len(vals) {
			in.unifyAST(f.Type, in.valueTyDepth(vals[i], depth+1), def.Mod, env)
		}
	}
	for _, g := range def.Generics {
		if env[g] == nil {
			t.Args = append(t.Args, inferTy)
		} else {
			t.Args = append(t.Args, env[g])
		}
	}
	return t
}

// typeHintOf returns a type usable as an expected type for literals that
// combine with v.
func (in *Interp) typeHintOf(v Value) *Ty {
	switch v.T {
	case VInt, VFloat:
		return numHint(v)
	case VEnum, VStruct, VVec, VTuple, VArray, VPtr:
		return in.valueTy(v)
	}
	return nil
}

// numHint returns the (shared, read-only) type of a typed number, or nil.
func numHint(v Value) *Ty {
	switch v.T {
	case VInt:
		if v.K != uint8(IUnk) {
			return intDefs[v.K].plain()
		}
	case VFloat:
		if v.K == F32 {
			return f32Def.plain()
		}
		if v.K == F64 {
			return f64Def.plain()
		}
	}
	return nil
}

func (in *Interp) typeName(v Value) string {
	switch v.T {
	case VInt:
		return IntKind(v.K).String()
	case VUnit:
		return "()"
	}
	return in.valueTy(v).String()
}

// coerce adjusts a value to an expected type: untyped literals take the
// expected numeric type, recursively through common containers.
func (in *Interp) coerce(v Value, t *Ty) Value {
	if !t.known() {
		return v
	}
	if v.T == VNative {
		switch r := v.R.(type) {
		case *LazyDefault:
			return in.defaultFor(t, syntax.Pos{})
		case *LazyZeroed:
			return in.zeroValue(t)
		case *LazyRepeat:
			if t.Def == arrayDef && t.Len >= 0 {
				return arrayV(in.repeatValue(in.coerce(r.elem, t.arg(0)), t.Len, r.pos))
			}
			return v
		}
	}
	d := t.Def
	switch v.T {
	case VInt:
		if v.K == uint8(IUnk) {
			if d.IntK != IUnk {
				return castInt(v, d.IntK)
			}
			if d.FloatK != 0 {
				return floatV(d.FloatK, float64(int64(v.N)))
			}
		}
	case VFloat:
		if v.K == FUnk && d.FloatK != 0 {
			return floatV(d.FloatK, v.Float())
		}
	case VStruct:
		// `let p: PhantomData<&()> = PhantomData;`: a fieldless generic
		// struct remembers its type (only the type reveals the arguments).
		s := v.Struct()
		if s.Ty == nil && len(s.F) == 0 && s.Def == d && len(t.Args) > 0 {
			return Value{T: VStruct, R: &Struct{Def: d, Ty: t}}
		}
		if s.Def == d && len(t.Args) > 0 {
			in.coerceUntypedFields(s.F, d.Fields, d, t)
			// A struct built inside a generic fn called without its type
			// arguments (a slice-newtype view from a pointer cast, or
			// `ZV::parse(b).unwrap()` into `let a: ZV<u16>`) learns them here.
			if (s.Ty == nil || !fullyTyped(s.Ty)) && fullyTyped(t) {
				s.Ty = t
			}
		}
	case VTuple:
		if d == tupleDef {
			l := v.List()
			for i := range l.E {
				if a := t.arg(i); a != nil {
					l.E[i] = in.coerce(l.E[i], a)
				}
			}
		}
	case VArray, VVec:
		a := t.arg(0)
		if a.known() && (a.Def.IntK != IUnk || a.Def.FloatK != 0 || len(a.Args) > 0) {
			l := v.List()
			for i := range l.E {
				l.E[i] = in.coerce(l.E[i], a)
			}
		}
		if isConcrete(a) && (d == vecDef || d == arrayDef) {
			v.List().Elem = a
		}
	case VEnum:
		en := v.Enum()
		if en.Def != d || len(t.Args) == 0 {
			break
		}
		if len(en.F) > 0 {
			switch d {
			case optionDef:
				en.F[0] = in.coerce(en.F[0], t.arg(0))
			case resultDef:
				en.F[0] = in.coerce(en.F[0], t.arg(en.V))
			}
		}
		if d != optionDef && d != resultDef && len(en.F) > 0 {
			in.coerceUntypedFields(en.F, d.Variants[en.V].Fields, d, t)
		}
		if en.Ty == nil && isConcrete(t) {
			// Remember the declared type: a payload-less value such as
			// `None` cannot otherwise recover its type arguments.
			if len(en.F) == 0 {
				tagged := *en
				tagged.Ty = t
				v.R = &tagged
			} else {
				en.Ty = t
			}
		}
	case VSlice:
		if d == ptrDef {
			// `let p: *const [T] = &v[..];`: a raw pointer to the slice.
			cell := new(Value)
			*cell = v
			return Value{T: VPtr, R: cell}
		}
	case VRef:
		if d == ptrDef {
			// `let p: *const T = &x;`
			return Value{T: VPtr, R: v.R}
		}
		if d == refDef {
			// `&x as &dyn Local` where `impl Tr for dyn Local` exists: the
			// trait object must dispatch to that impl.
			if inner := t.arg(0); inner != nil && inner.K == TyDyn && len(inner.Traits) > 0 && hasDynTraitImpls(inner.Traits[0]) {
				if p := v.Ref(); !isDynObj(*p) {
					cell := new(Value)
					*cell = nativeV(&DynObj{tr: inner.Traits[0], p: p})
					return Value{T: VRef, K: v.K, R: cell}
				}
			}
			// `&x as &dyn Any`: Debug prints `Any { .. }` (std's impl for
			// dyn Any), not the referent.
			if inner := t.arg(0); inner != nil && inner.K == TyDyn && len(inner.Traits) > 0 && inner.Traits[0].Name == "Any" && inner.Traits[0].Mod != nil && inner.Traits[0].Mod.Crate == in.g.std {
				v.N = refDynAny
			}
			// Type the referent in place: `&mut count` passed as `&mut u32`
			// fixes the type of `count` itself.
			if inner := t.arg(0); inner.known() {
				p := v.Ref()
				// Deref coercion: &MyRef -> &u32 through a user Deref,
				// &Box<T> -> &T.
				if inner.K == TyDef && p.T == VBox && inner.Def != boxDef {
					return in.coerce(Value{T: VRef, K: v.K, R: &p.R.(*Box).V}, t)
				}
				if inner.K == TyDef && (p.T == VStruct || p.T == VEnum) && typeDefOf(*p) != inner.Def {
					saved := in.mutPlace
					in.mutPlace = v.K == 1
					q := in.userDeref(p, syntax.Pos{})
					in.mutPlace = saved
					if q != nil {
						return in.coerce(Value{T: VRef, K: v.K, R: q}, t)
					}
				}
				if inner.Def == sliceDef && (p.T == VArray || p.T == VVec) {
					// &[T; N] / &Vec<T> -> &[T]: a slice value shares the storage.
					*p = in.coerce(*p, defTy(vecDef, inner.arg(0)))
					return Value{T: VSlice, K: v.K, R: p.R}
				}
				*p = in.coerce(*p, inner)
			}
		}
	case VFn:
		if d == fnPtrDef {
			return reifyTy(v, t)
		}
	case VBox:
		if d == boxDef {
			b := v.R.(*Box)
			b.V = in.coerce(b.V, t.arg(0))
			if a := t.arg(0); a != nil && a.K == TyDyn {
				if len(a.Traits) > 0 && a.Traits[0].Name == "Any" && a.Traits[0].Mod.Crate == in.g.std {
					b.dynAny = true
				} else if b.Ty == nil {
					b.Ty = t
				}
			}
		}
	case VPtr:
		if d == ptrDef {
			if nv, ok := in.retypePtr(v, t.arg(0)); ok {
				return nv
			}
		}
	case VNative:
		if nn, ok := v.R.(*NonNullObj); ok && isNativeDef(t, "NonNull") {
			if nv, ok := in.retypePtr(nn.p, t.arg(0)); ok {
				return nativeV(&NonNullObj{p: nv})
			}
		}
		if c, ok := v.R.(interface{ coerceElems(*Interp, *Ty) }); ok {
			c.coerceElems(in, t)
		}
	}
	return v
}

// retypePtr is a pointer to a struct stored where a pointer to another
// concrete type is declared: the earlier `.cast()` had no target yet
// (`NonNull::new_unchecked(ptr.cast())` kept as `NonNull<Header>`, tokio's
// RawTask::new), so the cast happens now, reading the struct's leading
// bytes as the declared pointee (a repr(C) prefix).
func (in *Interp) retypePtr(p Value, elem *Ty) (Value, bool) {
	if p.T != VPtr || !isConcrete(elem) || elem.K != TyDef || elem.Def == nil || elem.Def.Kind != TDStruct {
		return p, false
	}
	q, ok := p.R.(*Value)
	if !ok || q == nil || q.T != VStruct {
		return p, false
	}
	pt := in.valueTy(*q)
	if !pt.known() || !isConcrete(pt) || pt.Def == elem.Def {
		return p, false
	}
	// The declared pointee is the struct's leading field (a repr(C)
	// header): point at that field's place, so `as_ref` / `as_mut` and
	// writes reach the struct itself.
	for depth, cur := 0, q; depth < 4 && cur.T == VStruct; depth++ {
		s := cur.Struct()
		if len(s.F) == 0 {
			break
		}
		f := &s.F[0]
		if ft := in.valueTy(*f); ft.known() && ft.Def == elem.Def {
			return Value{T: VPtr, R: f}, true
		}
		cur = f
	}
	return in.castPtr(p, defTy(ptrDef, elem)), true
}

// coerceUntypedFields types the untyped numeric literals stored in the
// fields of a generic ADT value from its now-known type arguments
// (`S3 { x: 4, .. }` matched as `S3::<u8, char>`).
func (in *Interp) coerceUntypedFields(vals []Value, fields []FieldDef, d *TypeDef, t *Ty) {
	var env map[string]*Ty
	for i := range vals {
		v := vals[i]
		untypedEnum := v.T == VEnum && v.Enum().Ty == nil && len(v.Enum().F) == 0 && len(v.Enum().Def.Generics) > 0
		if !(v.T == VInt && v.K == uint8(IUnk) || v.T == VFloat && v.K == FUnk || untypedEnum) || i >= len(fields) {
			continue
		}
		if env == nil {
			env = map[string]*Ty{}
			for j, g := range d.Generics {
				if a := t.arg(j); a != nil {
					env[g] = a
				}
			}
		}
		vals[i] = in.coerce(v, in.resolveTyIn(fields[i].Type, d.Mod, env, nil))
	}
}

// isConcrete reports whether t is fully known (no parameters or holes).
func isConcrete(t *Ty) bool {
	if !t.known() {
		return false
	}
	for _, a := range t.Args {
		// A const argument (`Tiny<4>`) is concrete once its value is known.
		if a != nil && a.Const != nil {
			continue
		}
		if !isConcrete(a) {
			return false
		}
	}
	return true
}

// fullyTyped reports whether t is concrete and carries an argument for each
// of its definition's generic parameters (`ZeroSlice<u16>`, not a bare
// `ZeroSlice` naming a generic type whose arguments are not known yet).
func fullyTyped(t *Ty) bool {
	return isConcrete(t) && (t.Def == nil || len(t.Args) >= len(t.Def.Generics))
}

// ---------------------------------------------------------------------------
// Path expressions

func (in *Interp) evalPathExpr(e *syntax.PathExpr, fr *Frame, want *Ty) Value {
	path := e.Path
	if len(path.Segments) == 1 && path.QSelf == nil && !path.Global {
		seg := &path.Segments[0]
		if seg.Args == nil {
			if c := in.lookupVar(fr, seg.Name, seg.Mark); c != nil {
				v := copyVal(*c)
				if in.g.anyDrop {
					in.markMoved(c)
				}
				return v
			}
		}
	}
	ent := in.resolvePath(path, nsValue, fr)
	if ent == nil {
		fail(e.Pos, "cannot find value `%s` in this scope", pathText(path))
	}
	return in.entityValue(ent, path, fr, want, e.Pos)
}

func pathText(p *syntax.Path) string {
	var parts []string
	for _, s := range p.Segments {
		parts = append(parts, s.Name)
	}
	return strings.Join(parts, "::")
}

// entityValue converts a resolved value-namespace entity into a value.
func (in *Interp) entityValue(ent any, path *syntax.Path, fr *Frame, want *Ty, pos syntax.Pos) Value {
	switch d := ent.(type) {
	case *FnDef:
		c := &Callable{Kind: CUser, Fn: d, Name: d.Name}
		if args := path.Segments[len(path.Segments)-1].Args; args != nil {
			c.TyArgs = in.turbofish(d.Item.Sig.Generics, args, fr)
		}
		return fnV(c)
	case *ConstDef:
		if d.Static {
			cell := in.staticCell(d)
			if in.constCheck {
				if name, ok := in.externCells[cell]; ok {
					in.constUB(pos, "cannot access extern static `%s`", name)
				}
				if d == in.initStatic {
					in.constUB(pos, "encountered static that tried to access itself during initialization")
				}
				if !in.constInStatic && d.Mut {
					in.constUB(pos, "constant accesses mutable global memory")
				}
			}
			return copyVal(*cell)
		}
		return copyVal(in.constValue(d))
	case *VariantDef:
		if d.Kind == syntax.UnitStruct {
			return Value{T: VEnum, R: d.unit}
		}
		return fnV(&Callable{Kind: CCtor, Ctor: d.Def, Variant: d.Idx, Name: d.Name})
	case *TypeDef:
		if d.Kind == TDStruct && d.SKind == syntax.UnitStruct {
			s := &Struct{Def: d}
			if args := path.Segments[len(path.Segments)-1].Args; args != nil && len(d.Generics) > 0 {
				// `PhantomData::<Vec<i32>>`
				s.Ty = in.resolveTy(&syntax.PathType{Path: path}, fr)
			}
			return Value{T: VStruct, R: s}
		}
		if d.Kind == TDStruct && d.SKind == syntax.TupleFields {
			return fnV(&Callable{Kind: CCtor, Ctor: d, Variant: -1, Name: d.Name})
		}
	case *assocItem:
		return in.assocValue(d, fr, want, pos)
	case *traitItemRef:
		return in.traitItemValue(d, fr, want, pos)
	case *nativeFnEntity:
		if ga := path.Segments[len(path.Segments)-1].Args; ga != nil {
			// `size_of::<u16>` as a value keeps its type arguments.
			tys, f := in.nativeTyArgs(ga, fr), d.Fn
			return fnV(&Callable{Kind: CNative, Name: d.Name, Native: func(in *Interp, args []Value, want *Ty) Value {
				saved, savedT := in.tyArgs, in.turbo
				in.tyArgs, in.turbo = tys, tys
				v := f(in, args, want)
				in.tyArgs, in.turbo = saved, savedT
				return v
			}})
		}
		return fnV(&Callable{Kind: CNative, Native: d.Fn, Name: d.Name})
	case *nativeConst:
		return d.V
	case *Ty:
		if d.Const != nil {
			return *d.Const
		}
		if len(path.Segments) == 1 {
			if v, ok := in.implConstParam(path.Segments[0].Name, fr); ok {
				return v
			}
		}
	}
	fail(pos, "expected value, found %s `%s`", describeEntity(ent), pathText(path))
	return unitV
}

// turbofish binds explicit generic arguments to a function's parameters.
func (in *Interp) turbofish(g syntax.Generics, args *syntax.GenericArgs, fr *Frame) map[string]*Ty {
	env := map[string]*Ty{}
	names := genericNames(g)
	i := 0
	for _, a := range args.Args {
		if a.Type == nil || a.AssocName != "" {
			if a.Const != nil && i < len(names) {
				v := in.eval(a.Const, fr, nil)
				env[names[i]] = constTy(v)
				i++
			}
			continue
		}
		if i < len(names) {
			if isConstParam(g, names[i]) {
				// `f::<N>()` naming a const: the argument parses as a type path.
				if pt, ok := a.Type.(*syntax.PathType); ok {
					v := in.eval(&syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: pt.Path.Pos}, Path: pt.Path}, fr, nil)
					env[names[i]] = constTy(v)
					i++
					continue
				}
			}
			t := in.resolveTy(a.Type, fr)
			if t.K != TyInfer {
				env[names[i]] = t
			}
		}
		i++
	}
	return env
}

func isConstParam(g syntax.Generics, name string) bool {
	for _, p := range g.Params {
		if p.Name == name {
			return p.Kind == syntax.ConstParam
		}
	}
	return false
}

// constTy wraps a const generic argument value.
func constTy(v Value) *Ty {
	return &Ty{K: TyInfer, Len: v.Int(), Const: &v}
}

func (in *Interp) staticPlace(e *syntax.PathExpr, fr *Frame) *Value {
	ent := in.resolvePath(e.Path, nsValue, fr)
	if c, ok := ent.(*ConstDef); ok && c.Static {
		return in.staticCell(c)
	}
	return nil
}

func (in *Interp) staticCell(c *ConstDef) *Value {
	if cell, ok := in.g.statics[c]; ok {
		if in.constCheck {
			in.markStaticCells(cell, c, 0)
		}
		return cell
	}
	if c.Expr == nil {
		if in.constCheck {
			cell := new(Value)
			if t := in.resolveTyIn(c.Type, c.Mod, nil, nil); t.known() && !in.unsized(t) {
				*cell = in.zeroValue(t)
			}
			in.markExternCells(cell, c.Name, 0)
			return cell
		}
		fail(syntax.Pos{}, "cannot read foreign static `%s`: gorust does not link foreign code", c.Name)
	}
	if in.constCheck && c == in.initStatic {
		cell := new(Value)
		if t := in.resolveTyIn(c.Type, c.Mod, nil, nil); t.known() && !in.unsized(t) {
			*cell = in.zeroValue(t)
		}
		in.markStaticCells(cell, c, 0)
		return cell
	}
	cell := new(Value)
	in.g.statics[c] = cell
	if in.g.mem.staticCells == nil {
		in.g.mem.staticCells = map[*Value]bool{}
	}
	in.g.mem.staticCells[cell] = true
	done := false
	defer func() {
		if !done {
			delete(in.g.statics, c) // abandoned (e.g. a check-time evaluation): retry on next use
			delete(in.g.mem.staticCells, cell)
		}
	}()
	savedInit := in.initStatic
	if in.constCheck {
		in.initStatic = c
	}
	*cell = in.evalConstExpr(c.Expr, c.Mod, in.resolveTyIn(c.Type, c.Mod, nil, nil))
	in.initStatic = savedInit
	done = true
	if in.constCheck {
		in.markStaticCells(cell, c, 0)
	}
	return cell
}

func (in *Interp) markStaticCells(p *Value, c *ConstDef, depth int) {
	if p == nil || depth > 8 {
		return
	}
	if in.staticCells[p] == c {
		return
	}
	in.staticCells[p] = c
	switch p.T {
	case VStruct:
		for i := range p.Struct().F {
			in.markStaticCells(&p.Struct().F[i], c, depth+1)
		}
	case VEnum:
		for i := range p.Enum().F {
			in.markStaticCells(&p.Enum().F[i], c, depth+1)
		}
	case VTuple, VArray:
		l := p.List()
		for i := range l.E {
			in.markStaticCells(&l.E[i], c, depth+1)
		}
	case VNative:
		switch o := p.R.(type) {
		case *UnsafeCellObj:
			in.markStaticCells(&o.val, c, depth+1)
		case *CellObj:
			in.markStaticCells(&o.val, c, depth+1)
		case *RefCellObj:
			in.markStaticCells(&o.val, c, depth+1)
		case *ManuallyDropObj:
			in.markStaticCells(&o.val, c, depth+1)
		case *MaybeUninitObj:
			in.markStaticCells(&o.val, c, depth+1)
		}
	}
}

func (in *Interp) markExternCells(p *Value, name string, depth int) {
	if p == nil || depth > 8 {
		return
	}
	if in.externCells[p] == name {
		return
	}
	in.externCells[p] = name
	switch p.T {
	case VStruct:
		for i := range p.Struct().F {
			in.markExternCells(&p.Struct().F[i], name, depth+1)
		}
	case VTuple, VArray:
		l := p.List()
		for i := range l.E {
			in.markExternCells(&l.E[i], name, depth+1)
		}
	}
}

func (in *Interp) constValue(c *ConstDef) Value {
	if c.val != nil {
		return *c.val
	}
	if c.evaluating {
		in.constCycle = append([]any(nil), in.constStack...)
		failCode(c.Pos, "E0391", "cycle detected when evaluating constant `%s`", c.Name)
	}
	c.evaluating = true
	in.constStack = append(in.constStack, c)
	defer func() {
		c.evaluating = false
		in.constStack = in.constStack[:len(in.constStack)-1]
	}() // also when the evaluation is abandoned
	var t *Ty
	if c.Type != nil {
		t = in.resolveTyIn(c.Type, c.Mod, nil, nil)
	}
	v := in.evalConstExpr(c.Expr, c.Mod, t)
	// Each use of a const is a fresh value: one owning heap or interior-
	// mutable state (`Cell::new(5)`, `Vec::new()`) is evaluated again per use,
	// since copyVal would share that state between the uses.
	if constCacheable(v) {
		c.val = &v
	}
	return v
}

// constCacheable reports whether v is only inline data (and shared
// references), so copyVal of one cached value gives independent copies.
func constCacheable(v Value) bool {
	switch v.T {
	case VTuple, VArray:
		for _, x := range v.R.(*List).E {
			if !constCacheable(x) {
				return false
			}
		}
	case VStruct:
		for _, x := range v.R.(*Struct).F {
			if !constCacheable(x) {
				return false
			}
		}
	case VEnum:
		for _, x := range v.R.(*Enum).F {
			if !constCacheable(x) {
				return false
			}
		}
	case VVec, VBox, VNative, VString:
		return false
	}
	return true
}

// evalConstExpr evaluates an expression in a fresh frame of module m.
func (in *Interp) evalConstExpr(e syntax.Expr, m *Module, want *Ty) Value {
	fr := &Frame{mod: m}
	v := in.eval(e, fr, want)
	if in.ctl != ctlNone {
		in.ctl = ctlNone
		v = in.ctlVal
	}
	return in.coerce(v, want)
}

// resolveStructPath resolves the path of a struct literal or pattern.
func (in *Interp) resolveStructPath(path *syntax.Path, fr *Frame) (*TypeDef, *VariantDef, *Ty) {
	ent := in.resolvePath(path, nsType, fr)
	switch d := ent.(type) {
	case *TypeDef:
		if args := path.Segments[len(path.Segments)-1].Args; args != nil && !args.Paren {
			// `FooType::<3> { .. }`: keep the explicit arguments.
			return d, nil, in.resolveTy(&syntax.PathType{Path: path}, fr)
		}
		return d, nil, nil
	case *VariantDef:
		return d.Def, d, nil
	case *Ty:
		if d.known() {
			return d.Def, nil, d
		}
	case *TypeAlias:
		// `S4::<u8> { .. }` with `type S4<U> = S3<U, char>`: resolve the
		// whole path so the alias's arguments apply.
		t := in.resolveTy(&syntax.PathType{Path: path}, fr)
		if t.known() {
			return t.Def, nil, t
		}
	case *assocItem:
		if d.Ty.known() && d.Ty.Def.Kind == TDEnum {
			if i, ok := d.Ty.Def.VariantIdx[d.Name]; ok {
				return d.Ty.Def, d.Ty.Def.Variants[i], d.Ty
			}
		}
		// `T::A { .. }` where the associated type A is a struct.
		if t := in.assocType(d.Ty, d.Name, d.Trait); t.known() && t.Def.Kind == TDStruct {
			return t.Def, nil, t
		}
	}
	if v, ok := in.resolvePath(path, nsValue, fr).(*VariantDef); ok {
		return v.Def, v, nil
	}
	fail(path.Pos, "cannot find struct, variant or union type `%s` in this scope", pathText(path))
	return nil, nil, nil
}

// adtTyEnv binds an ADT's generic parameters from an explicit or expected type.
func (in *Interp) adtTyEnv(def *TypeDef, selfTy, want *Ty) map[string]*Ty {
	if len(def.Generics) == 0 {
		return nil
	}
	env := map[string]*Ty{}
	src := selfTy
	if src == nil || len(src.Args) == 0 {
		src = want
	}
	for i, g := range def.Generics {
		if src.known() && src.Def == def && i < len(src.Args) && src.Args[i] != nil && (src.Args[i].K != TyInfer || src.Args[i].Const != nil) {
			env[g] = src.Args[i]
		} else {
			env[g] = &Ty{K: TyParam, Name: g}
		}
	}
	return env
}
