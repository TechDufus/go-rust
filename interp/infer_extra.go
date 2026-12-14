package interp

import (
	"fmt"

	"github.com/TechDufus/go-rust/syntax"
)

// normABI normalizes a Rust ABI string so empty and "Rust" compare equal.
func normABI(abi string) string {
	if abi == "" {
		return "Rust"
	}
	return abi
}

// resolveTerm converts a written syntax.Type into an inference term,
// preserving fn-pointer metadata (unsafe / ABI) even when nested inside
// generic type arguments, references, tuples, or arrays.
func (in *inferer) resolveTerm(t syntax.Type) *term {
	if t == nil {
		return errT
	}
	switch t := t.(type) {
	case *syntax.InferType:
		return newVar(litNone)
	case *syntax.ParenType:
		return in.resolveTerm(t.Elem)
	case *syntax.NeverType:
		return &term{k: tNever}
	case *syntax.RefType:
		return refT(in.resolveTerm(t.Elem), t.Mut)
	case *syntax.PtrType:
		return &term{k: tPtr, args: []*term{in.resolveTerm(t.Elem)}, mut: t.Mut}
	case *syntax.SliceType:
		return &term{k: tSlice, args: []*term{in.resolveTerm(t.Elem)}}
	case *syntax.ArrayType:
		elem := in.resolveTerm(t.Elem)
		n := -1
		lenParam := ""
		if l, ok := t.Len.(*syntax.LitExpr); ok && l.Kind == syntax.LitInt && l.UOK {
			n = int(l.U)
		} else if pe, ok := unparenExpr(t.Len).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 && in.ck.isConstParam(pe.Path.Segments[0].Name) {
			lenParam = pe.Path.Segments[0].Name
		} else if ty := in.ck.resolve(t); ty != nil && ty.K == TyDef && ty.Def == arrayDef {
			n = ty.Len
		}
		return &term{k: tArray, args: []*term{elem}, n: n, lenParam: lenParam}
	case *syntax.TupleType:
		args := make([]*term, len(t.Elems))
		for i, e := range t.Elems {
			args[i] = in.resolveTerm(e)
		}
		return &term{k: tTuple, args: args}
	case *syntax.FnPtrType:
		args := make([]*term, 0, len(t.Params)+1)
		for _, p := range t.Params {
			args = append(args, in.resolveTerm(p))
		}
		ret := unitT
		if t.Ret != nil {
			ret = in.resolveTerm(t.Ret)
		}
		return &term{
			k:         tFn,
			args:      append(args, ret),
			hasFnMeta: true,
			unsafeFn:  t.Unsafe,
			abi:       normABI(t.ABI),
		}
	case *syntax.PathType:
		ty := in.ck.resolve(t)
		if ty == nil || ty.K == TyInfer {
			return errT
		}
		res := in.fromTy(ty, nil)
		// Preserve fn-pointer metadata and distinguish explicit `_` from
		// unresolved type arguments in explicit generic arguments of a
		// nominal type (e.g. `Option<unsafe fn(i32)>`, `Box<Unresolved>`).
		if res.k == tCon && t.Path != nil && t.Path.QSelf == nil && len(t.Path.Segments) > 0 {
			if ga := t.Path.Segments[len(t.Path.Segments)-1].Args; ga != nil && !ga.Paren {
				k := 0
				for _, a := range ga.Args {
					if a.Lifetime != "" || a.AssocName != "" {
						continue
					}
					if k < len(res.args) && a.Type != nil {
						if inferTypeHasFnPtr(a.Type) || (find(res.args[k]).k == tVar && !hasInferType(a.Type)) || in.hasParamLenArray(a.Type, 0) {
							res.args[k] = in.resolveTerm(a.Type)
						}
					}
					k++
				}
			}
		}
		return res
	}
	ty := in.ck.resolve(t)
	if ty == nil || ty.K == TyInfer {
		return errT
	}
	return in.fromTy(ty, nil)
}

// hasParamLenArray reports whether t contains an array whose length is a
// const parameter in scope (`Option<&[i32; N]>`): resolveTerm keeps its
// lenParam, which resolving through *Ty (length -1) loses.
func (in *inferer) hasParamLenArray(t syntax.Type, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	switch t := t.(type) {
	case *syntax.ParenType:
		return in.hasParamLenArray(t.Elem, depth+1)
	case *syntax.RefType:
		return in.hasParamLenArray(t.Elem, depth+1)
	case *syntax.PtrType:
		return in.hasParamLenArray(t.Elem, depth+1)
	case *syntax.SliceType:
		return in.hasParamLenArray(t.Elem, depth+1)
	case *syntax.ArrayType:
		if pe, ok := unparenExpr(t.Len).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 && in.ck.isConstParam(pe.Path.Segments[0].Name) {
			return true
		}
		return in.hasParamLenArray(t.Elem, depth+1)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			if in.hasParamLenArray(e, depth+1) {
				return true
			}
		}
	case *syntax.PathType:
		if t.Path != nil && len(t.Path.Segments) > 0 {
			if ga := t.Path.Segments[len(t.Path.Segments)-1].Args; ga != nil && !ga.Paren {
				for _, a := range ga.Args {
					if a.Type != nil && in.hasParamLenArray(a.Type, depth+1) {
						return true
					}
				}
			}
		}
	}
	return false
}

// dstWrapper reports whether t is a std container that forwards unsizing
// coercions through its generic parameter (e.g. `Rc<RefCell<[T; N]>>` -> `Rc<RefCell<[T]>>`).
func dstWrapper(t *term) bool {
	if t.k != tCon || t.def == nil || t.def.Kind != TDNative {
		return false
	}
	switch t.def.Name {
	case "Cell", "RefCell", "UnsafeCell", "ManuallyDrop", "Mutex", "RwLock":
		return true
	}
	return false
}

func inferTypeHasFnPtr(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if _, ok := n.(*syntax.FnPtrType); ok {
			found = true
		}
		return !found
	})
	return found
}

// defaultGenericArg resolves the default type for the idx-th type parameter
// of def, substituting any earlier already-resolved arguments. Returns nil
// when the parameter has no default or cannot be resolved cleanly.
func (in *inferer) defaultGenericArg(def *TypeDef, idx int, prior []*term) *term {
	if def == nil || def.Mod == nil || !in.ck.ownCrate(def.Mod.Crate) {
		return nil
	}
	var gp []syntax.GenericParam
	switch it := def.Item.(type) {
	case *syntax.StructItem:
		gp = it.Generics.Params
	case *syntax.EnumItem:
		gp = it.Generics.Params
	default:
		return nil
	}
	var typeParams []syntax.GenericParam
	for _, p := range gp {
		// For lowering (allCrates), const params count too: def.Generics
		// lists them in order (`struct Foo<const N: usize, T = [u8; N]>`).
		if (p.Kind == syntax.TypeParam || p.Kind == syntax.ConstParam && in.ck.allCrates) && in.ck.in.cfgAttrs(p.Attrs) {
			typeParams = append(typeParams, p)
		}
	}
	if len(typeParams) != len(def.Generics) || idx >= len(typeParams) || typeParams[idx].Kind != syntax.TypeParam || typeParams[idx].Default == nil {
		return nil
	}
	env := map[string]*Ty{}
	sub := map[string]*term{}
	for i := 0; i < idx && i < len(prior); i++ {
		env[typeParams[i].Name] = nil
		sub[typeParams[i].Name] = prior[i]
	}
	var r *Ty
	in.ck.quiet(func() { r = in.ck.in.resolveTyIn(typeParams[idx].Default, def.Mod, env, nil) })
	if r == nil {
		return nil
	}
	return in.fromTy(r, sub)
}

// extraStdPath provides inference signatures for common std free functions
// not listed in std_sigs.rs (ptr::null, ptr::null_mut, ptr::read,
// mem::size_of_val, mem::align_of_val).
func (in *inferer) extraStdPath(p *syntax.Path) *term {
	if p == nil || p.QSelf != nil || len(p.Segments) == 0 {
		return nil
	}
	last := p.Segments[len(p.Segments)-1]
	if last.Args != nil && last.Args.Paren {
		return nil
	}
	// Resolve the path to ensure it actually points into std/core (not a user fn).
	var ent any
	in.ck.quiet(func() { ent = in.ck.in.resolvePathIn(p, nsValue, in.ck.mod, nil) })
	if fd, ok := ent.(*FnDef); ok && fd.Mod != nil && in.ck.ownCrate(fd.Mod.Crate) {
		return nil
	}
	qual := ""
	if len(p.Segments) >= 2 {
		qual = p.Segments[len(p.Segments)-2].Name
	}
	switch last.Name {
	case "null":
		if qual != "" && qual != "ptr" {
			return nil
		}
		if qual == "" && !in.importedFromStd(last.Name, "ptr") {
			return nil
		}
		tv := &term{k: tVar, gen: true}
		in.bindTurboFirst(tv, last.Args)
		return &term{k: tFn, args: []*term{{k: tPtr, args: []*term{tv}, mut: false}}, id: "std::ptr::null"}
	case "null_mut":
		if qual != "" && qual != "ptr" {
			return nil
		}
		if qual == "" && !in.importedFromStd(last.Name, "ptr") {
			return nil
		}
		tv := &term{k: tVar, gen: true}
		in.bindTurboFirst(tv, last.Args)
		return &term{k: tFn, args: []*term{{k: tPtr, args: []*term{tv}, mut: true}}, id: "std::ptr::null_mut"}
	case "read":
		if qual != "ptr" {
			return nil
		}
		tv := &term{k: tVar, gen: true}
		in.bindTurboFirst(tv, last.Args)
		return &term{k: tFn, args: []*term{{k: tPtr, args: []*term{tv}, mut: false}, tv}, id: "std::ptr::read"}
	case "size_of_val", "align_of_val":
		if qual != "mem" {
			return nil
		}
		tv := &term{k: tVar, gen: true}
		in.bindTurboFirst(tv, last.Args)
		return &term{k: tFn, args: []*term{refT(tv, false), con(intDefs[Usize])}, id: "std::mem::" + last.Name}
	case "min", "max":
		// `Ord::min(a, b)` (rayon-core's thread count) / `cmp::max(a, b)`:
		// both arguments and the result share one type.
		switch qual {
		case "Ord":
			if tr, ok := ent.(*traitItemRef); !ok || tr.Trait.Mod == nil || tr.Trait.Mod.Crate != in.ck.in.g.std {
				return nil
			}
		case "cmp":
			if _, ok := ent.(*nativeFnEntity); !ok {
				return nil
			}
		default:
			return nil
		}
		tv := &term{k: tVar, gen: true}
		in.bindTurboFirst(tv, last.Args)
		return &term{k: tFn, args: []*term{tv, tv, tv}, id: "std::cmp::" + last.Name}
	case "channel", "sync_channel":
		if qual != "" && qual != "mpsc" {
			return nil
		}
		if qual == "" && !in.importedFromStd(last.Name, "mpsc") {
			return nil
		}
		sName := "Sender"
		if last.Name == "sync_channel" {
			sName = "SyncSender"
		}
		var sDef, rDef *TypeDef
		in.ck.quiet(func() {
			if m := in.ck.in.stdModule("sync::mpsc"); m != nil {
				sDef, _ = m.Types[sName].(*TypeDef)
				rDef, _ = m.Types["Receiver"].(*TypeDef)
			}
		})
		if sDef == nil || rDef == nil {
			return nil
		}
		tv := &term{k: tVar, gen: true}
		in.bindTurboFirst(tv, last.Args)
		args := []*term{{k: tTuple, args: []*term{con(sDef, tv), con(rDef, tv)}}}
		if last.Name == "sync_channel" {
			args = []*term{con(intDefs[Usize]), args[0]}
		}
		return &term{k: tFn, args: args, id: "std::sync::mpsc::" + last.Name}
	case "spawn":
		// `thread::spawn(f)`: JoinHandle<T> for `f: FnOnce() -> T`.
		if qual != "thread" {
			return nil
		}
		var jDef *TypeDef
		in.ck.quiet(func() {
			if m := in.ck.in.stdModule("thread"); m != nil {
				jDef, _ = m.Types["JoinHandle"].(*TypeDef)
			}
		})
		if jDef == nil {
			return nil
		}
		tv := &term{k: tVar, gen: true}
		f := &term{k: tFn, args: []*term{tv}, id: fnBoundTag{}}
		return &term{k: tFn, args: []*term{f, con(jDef, tv)}, id: "std::thread::spawn"}
	case "repeat_with", "from_fn":
		// `iter::repeat_with(f)` (`f: FnMut() -> T`) / `iter::from_fn(f)`
		// (`f: FnMut() -> Option<T>`) iterate T: a closure whose result is
		// fixed only by the later `collect()` target (tokio's
		// `repeat_with(|| UnsafeCell::new(MaybeUninit::uninit()))`).
		if qual != "iter" && (qual != "" || !in.importedFromStd(last.Name, "iter")) {
			return nil
		}
		tv := &term{k: tVar, gen: true}
		out := tv
		if last.Name == "from_fn" {
			out = con(optionDef, tv)
		}
		f := &term{k: tFn, args: []*term{out}, id: fnBoundTag{}}
		return &term{k: tFn, args: []*term{f, con(iterDef, tv)}, id: "std::iter::" + last.Name}
	}
	return nil
}

func (in *inferer) bindTurboFirst(tv *term, a *syntax.GenericArgs) {
	if a == nil || a.Paren {
		return
	}
	for _, g := range a.Args {
		if g.Lifetime != "" || g.AssocName != "" {
			continue
		}
		if g.Type != nil {
			in.try(tv, in.resolve(g.Type))
		}
		return
	}
}

func (in *inferer) importedFromStd(name, modName string) bool {
	for _, u := range in.ck.in.g.uses {
		if u.mod != in.ck.mod || len(u.path) < 2 {
			continue
		}
		if (u.path[0] == "std" || u.path[0] == "core") && u.path[len(u.path)-2] == modName && u.path[len(u.path)-1] == name {
			return true
		}
	}
	return false
}

// pickMethodAlt resolves a methodRef with multiple alternatives in the
// inferer: a unique visible inherent method shadows trait methods; when no
// visible inherent method exists, a unique in-scope trait impl method wins.
func (in *inferer) pickMethodAlt(alts []*methodRef) *FnDef {
	ck := in.ck
	var inh, tr []*FnDef
	for _, a := range alts {
		f := a.fn
		if f == nil || f.Item == nil || f.Item.Sig.Async || f.Mod == nil || !ck.ownCrate(f.Mod.Crate) {
			continue
		}
		if a.impl == nil {
			continue
		}
		if a.impl.Trait == nil {
			// Private inherent methods in another module are skipped during
			// method resolution (so an in-scope trait method can win).
			if !f.Item.Vis.Pub && !ck.mod.within(f.Mod) {
				continue
			}
			if len(inh) == 0 || inh[len(inh)-1] != f {
				inh = append(inh, f)
			}
		} else {
			if !ck.traitInScope(a.impl.Trait) {
				continue
			}
			tr = append(tr, f)
		}
	}
	// The only candidate is picked even from a bounded impl (`impl<T:
	// Pointable> Owned<T> { fn into_shared .. }`, clap's `impl<T: Eq>
	// Extend<T> for FlatSet<T>`): rustc then requires the bound, it has
	// nothing else to choose.
	if len(inh) == 1 && (len(tr) == 0 || !implHasBounds(inh[0].Impl)) {
		return inh[0]
	}
	if len(inh) == 0 && len(tr) == 1 {
		return tr[0]
	}
	return nil
}

// pickInScopeTraitMethod finds a unique in-scope trait method (including
// default methods) on def when a private inherent method in another module
// is inaccessible at the call site.
func (in *inferer) pickInScopeTraitMethod(def *TypeDef, name string) *FnDef {
	ck := in.ck
	var found *FnDef
	for _, im := range def.Impls {
		if im.Trait == nil || im.Trait.Mod == nil || !ck.ownCrate(im.Trait.Mod.Crate) {
			continue
		}
		if !ck.traitInScope(im.Trait) || implHasBounds(im) {
			continue
		}
		f, ok := im.Fns[name]
		if !ok {
			f = ck.in.traitDefaultFn(im.Trait, name)
		}
		if f == nil || f.Item == nil || f.Item.Sig.Async || !f.HasSelf() {
			continue
		}
		if found != nil && found != f {
			return nil
		}
		found = f
	}
	return found
}

// hasUnsizedArg reports whether t is a nominal type with a slice or str
// type argument (so a struct literal like `Fat { ptr: [1] }` behind `&`
// should infer its own sized type argument and then unsize to t).
func hasUnsizedArg(t *term) bool {
	t = find(t)
	if t.k != tCon {
		return false
	}
	for _, a := range t.args {
		x := find(a)
		if x.k == tSlice || (x.k == tCon && x.def == strDef) || hasUnsizedArg(x) {
			return true
		}
	}
	return false
}

// resolveParamType resolves a function parameter's type, giving each
// argument-position `impl Trait` (APIT) a unique rigid type parameter.
func (in *inferer) resolveParamType(t syntax.Type) *term {
	if t == nil {
		return errT
	}
	if mt, ok := t.(*syntax.MacroType); ok {
		var expanded syntax.Type
		in.expand(func() { expanded = in.ck.in.expandTypeMacro(mt.Mac, in.ck.mod) })
		if expanded != nil {
			t = expanded
		}
	}
	switch t := t.(type) {
	case *syntax.ParenType:
		return in.resolveParamType(t.Elem)
	case *syntax.ImplTraitType:
		in.apitSeq++
		return &term{k: tParam, name: fmt.Sprintf("impl Trait#%d", in.apitSeq)}
	case *syntax.RefType:
		if it, ok := t.Elem.(*syntax.ImplTraitType); ok {
			_ = it
			in.apitSeq++
			return refT(&term{k: tParam, name: fmt.Sprintf("impl Trait#%d", in.apitSeq)}, t.Mut)
		}
	}
	return in.resolveTerm(t)
}

func asyncBlockName(pos syntax.Pos) string {
	return fmt.Sprintf("async block@%d:%d", pos.Line, pos.Col)
}

// asyncFnRet wraps the output type of an `async fn` in an opaque Future term.
func (in *inferer) asyncFnRet(d *FnDef, out *term) *term {
	hasGen := false
	if d.Impl != nil && len(d.Impl.Params) > 0 {
		hasGen = true
	}
	for _, p := range d.Item.Sig.Generics.Params {
		if p.Kind != syntax.LifetimeParam {
			hasGen = true
			break
		}
	}
	if !hasGen {
		return &term{k: tParam, name: "impl Future (async fn `" + d.Name + "`)", futureOut: out}
	}
	return &term{k: tCon, def: futureDef, args: []*term{out}, futureOut: out}
}

// siblingTraitImplFn handles `Self::bar()` inside a trait impl when `bar`
// is a sibling method in the same trait impl returning `impl Trait`.
func (in *inferer) siblingTraitImplFn(p *syntax.Path, ai *assocItem) *term {
	ck := in.ck
	if ck.scopeTrait == nil || len(p.Segments) != 2 || p.Global || p.Segments[0].Name != "Self" {
		return nil
	}
	if !ai.Ty.known() {
		return nil
	}
	for _, im := range ai.Ty.Def.Impls {
		if im.Trait != ck.scopeTrait {
			continue
		}
		fd, ok := im.Fns[ai.Name]
		if !ok || fd.Item == nil || &fd.Item.Sig == in.sig {
			continue
		}
		if _, opaque := fd.Item.Sig.Ret.(*syntax.ImplTraitType); !opaque {
			continue
		}
		params, _, _, ok := in.fnInstance(fd, p.Segments[1].Args)
		if !ok {
			return nil
		}
		ret := &term{k: tParam, name: "impl Trait (sibling `" + fd.Name + "`)"}
		return &term{k: tFn, args: append(params, ret), id: fd}
	}
	return nil
}

// rpititMethod types a method call `x.bar(...)` whose resolved trait method
// returns `impl Trait` (RPITIT), returning an opaque `tParam`.
func (in *inferer) rpititMethod(e *syntax.MethodCallExpr, base *term) *term {
	ck := in.ck
	if base.k == tParam {
		var found *FnDef
		for _, g := range ck.genericDecls {
			for _, b := range paramBounds(g, base.name) {
				if b.Trait == nil || b.Maybe || len(b.ForLifetimes) > 0 {
					continue
				}
				var td *TraitDef
				ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
				if td == nil || td.Mod == nil || !ck.ownCrate(td.Mod.Crate) {
					return nil
				}
				if fd, ok := td.Fns[e.Method]; ok && fd.HasSelf() {
					if found != nil && found != fd {
						return nil
					}
					found = fd
				}
			}
		}
		if found != nil && found.Item != nil && !found.Item.Sig.Async {
			if _, opaque := found.Item.Sig.Ret.(*syntax.ImplTraitType); opaque {
				in.exprs(e.Args)
				return &term{k: tParam, name: "impl Trait (" + base.name + "::" + found.Name + ")"}
			}
		}
		return nil
	}
	// Concrete receiver (including `()`) implementing a user trait whose method returns `impl Trait`.
	var targetDef *TypeDef
	if base.k == tTuple && len(base.args) == 0 {
		targetDef = tupleDef
	} else if base.k == tCon && base.def != nil {
		targetDef = base.def
	}
	if targetDef == nil {
		return nil
	}
	var found *FnDef
	for _, im := range targetDef.Impls {
		if im.Trait == nil || im.Trait.Mod == nil || !ck.ownCrate(im.Trait.Mod.Crate) {
			continue
		}
		if !ck.traitInScope(im.Trait) {
			continue
		}
		fd, ok := im.Fns[e.Method]
		if !ok {
			fd = ck.in.traitDefaultFn(im.Trait, e.Method)
		}
		if fd == nil || fd.Item == nil || !fd.HasSelf() {
			continue
		}
		if found != nil && found != fd {
			return nil
		}
		found = fd
	}
	if found != nil && found.Item != nil && !found.Item.Sig.Async && &found.Item.Sig != in.sig {
		if _, opaque := found.Item.Sig.Ret.(*syntax.ImplTraitType); opaque {
			in.exprs(e.Args)
			return &term{k: tParam, name: "impl Trait (" + found.Name + ")"}
		}
	}
	return nil
}

// checkConstOrUnitPat checks a constant pattern or unit variant/struct
// pattern (with optional turbofish arguments) against the scrutinee type t.
func (in *inferer) checkConstOrUnitPat(ident string, p *syntax.Path, pos syntax.Pos, t *term) {
	ck := in.ck
	var ent any
	if p != nil {
		ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsValue, ck.mod, nil) })
	} else {
		ent = ck.in.lookupName(ck.mod, ident, nsValue)
	}
	switch d := ent.(type) {
	case *ConstDef:
		if d.Type == nil {
			return
		}
		var ty *Ty
		ck.quiet(func() { ty = ck.in.resolveTyIn(d.Type, d.Mod, nil, nil) })
		ct := in.fromTy(ty, nil)
		ft, fct := find(t), find(ct)
		if !in.try(ft, fct) && (rigid(ft) || ft.k == tRef) && (rigid(fct) || fct.k == tRef) {
			in.mismatch(pos, ft, fct)
		}
	case *VariantDef:
		if d.Kind != syntax.UnitStruct {
			return
		}
		inner := in.autoderef(t)
		it, _ := instance(d.Def)
		if p != nil && len(p.Segments) > 0 {
			if len(p.Segments) >= 2 {
				in.typeArgs(it, p.Segments[len(p.Segments)-2].Args)
			}
			in.typeArgs(it, p.Segments[len(p.Segments)-1].Args)
		}
		if !in.try(inner, it) && rigid(inner) {
			in.mismatch(pos, inner, it)
		}
	case *TypeDef:
		if d.Kind != TDStruct || d.SKind != syntax.UnitStruct {
			return
		}
		inner := in.autoderef(t)
		it, _ := instance(d)
		if p != nil && len(p.Segments) > 0 {
			in.typeArgs(it, p.Segments[len(p.Segments)-1].Args)
		}
		if !in.try(inner, it) && rigid(inner) {
			in.mismatch(pos, inner, it)
		}
	}
}

// checkDestructAssign checks destructuring assignments like `(x, y) = &(1, 2)`
// and `V(x) = &mut v`, where Rust does NOT apply match ergonomics.
func (in *inferer) checkDestructAssign(lhs syntax.Expr, rhs *term, pos syntax.Pos) {
	r := find(rhs)
	switch l := unparenExpr(lhs).(type) {
	case *syntax.TupleExpr:
		if r.k == tTuple {
			if hasRestExpr(l.Elems) {
				return
			}
			if len(r.args) != len(l.Elems) {
				in.report(startPos(lhs), "E0308", "mismatched types: expected a tuple with %d elements, found one with %d elements", len(r.args), len(l.Elems))
				return
			}
			for i, el := range l.Elems {
				if _, under := el.(*syntax.UnderscoreExpr); under {
					continue
				}
				if destructuring(el) {
					in.checkDestructAssign(el, r.args[i], pos)
				}
			}
		} else if rigid(r) || r.k == tRef || r.k == tPtr {
			in.report(startPos(lhs), "E0308", "mismatched types: expected tuple, found `%s`", termString(r))
		}
	case *syntax.CallExpr:
		// Tuple struct or variant destructuring: `V(x) = rhs`.
		pe, ok := unparenExpr(l.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || pe.Path.QSelf != nil {
			return
		}
		var ent any
		in.ck.quiet(func() { ent = in.ck.in.resolvePathIn(pe.Path, nsValue, in.ck.mod, nil) })
		def, _ := patFields(ent)
		if def == nil {
			return
		}
		it, _ := instance(def)
		if !in.try(r, it) && (rigid(r) || r.k == tRef || r.k == tPtr) {
			in.mismatch(pos, it, r)
		}
	case *syntax.StructExpr:
		var def *TypeDef
		in.ck.quiet(func() {
			d, v, _ := in.ck.in.resolveStructPath(l.Path, in.ck.frame())
			if v != nil {
				def = v.Def
			} else if d != nil && d.Kind == TDStruct {
				def = d
			}
		})
		if def == nil {
			return
		}
		it, _ := instance(def)
		if !in.try(r, it) && (rigid(r) || r.k == tRef || r.k == tPtr) {
			in.mismatch(pos, it, r)
		}
	}
}

func hasRestExpr(es []syntax.Expr) bool {
	for _, e := range es {
		if rx, ok := e.(*syntax.RangeExpr); ok && rx.Lo == nil && rx.Hi == nil {
			return true
		}
	}
	return false
}

// checkCmpMismatch reports E0308 on comparisons where the LHS type has only
// a single PartialEq/PartialOrd<Self> implementation (primitives, or &[T; N]
// for ordering ops) and the RHS certainly mismatches it.
func (in *inferer) checkCmpMismatch(op string, l, r *term, pos syntax.Pos) {
	a, b := find(l), find(r)
	if a.k == tErr || b.k == tErr || a.k == tNever || b.k == tNever {
		return
	}
	// Unit `()` compared against a numeric literal or primitive scalar: coherence
	// forbids implementing PartialEq/PartialOrd between `()` and primitives.
	isUnit := func(t *term) bool { return t.k == tTuple && len(t.args) == 0 }
	isLitOrPrim := func(t *term) bool {
		if t.k == tVar {
			return t.lit == litInt || t.lit == litFloat
		}
		return t.k == tCon && (isIntDef(t.def) || isFloatDef(t.def) || t.def == boolDef || t.def == charDef)
	}
	if (isUnit(a) && isLitOrPrim(b)) || (isLitOrPrim(a) && isUnit(b)) {
		in.mismatch(pos, a, b)
		return
	}
	if a.k == tVar || b.k == tVar {
		return
	}
	// Primitive scalar compared with a rigid user ADT/tuple/array/slice.
	if a.k == tCon && (isIntDef(a.def) || isFloatDef(a.def) || a.def == boolDef || a.def == charDef) {
		if b.k == tCon && b.def != a.def && b.def != nil && b.def.Mod != nil && in.ck.ownCrate(b.def.Mod.Crate) {
			if !in.hasCmpImplFor(a.def, op) {
				in.mismatch(pos, a, b)
				return
			}
		}
	}
	// Ordering comparison (`<`, `>`, `<=`, `>=`) of `&[T; N]` vs `&Vec<U>`.
	if op != "==" && op != "!=" {
		if a.k == tRef && b.k == tRef && find(a.args[0]).k == tArray && find(b.args[0]).k == tCon && find(b.args[0]).def == vecDef {
			in.mismatch(pos, a, b)
		}
	}
}

func (in *inferer) hasCmpImplFor(def *TypeDef, op string) bool {
	trName := "PartialEq"
	if op != "==" && op != "!=" {
		trName = "PartialOrd"
	}
	for _, im := range def.Impls {
		if im.Trait != nil && im.Trait.Name == trName {
			return true
		}
	}
	for _, bi := range in.ck.in.g.blanketImpls {
		if bi.Trait != nil && bi.Trait.Name == trName {
			return true
		}
	}
	return false
}

// checkAssertCmp reports E0308 for `assert_eq!(a, b)` when both sides are
// instances of the same ADT whose only PartialEq impl is `PartialEq<Self>`
// (`Option`, `Result`, or a user type deriving `PartialEq` with no custom
// `PartialEq` impl) and their type arguments certainly clash.
func (in *inferer) checkAssertCmp(l, r *term, pos syntax.Pos) {
	a, b := find(l), find(r)
	if a.k != tCon || b.k != tCon || a.def == nil || a.def != b.def {
		return
	}
	d := a.def
	strict := d == optionDef || d == resultDef
	if !strict && d.Mod != nil && in.ck.ownCrate(d.Mod.Crate) && d.Derives["PartialEq"] && !in.hasCmpImplFor(d, "==") {
		strict = true
	}
	if strict && termsCertainlyClash(a, b, 0) {
		in.mismatch(pos, a, b)
	}
}

// ---------------------------------------------------------------------------
// Batch 3: E0282 / E0283 / E0284 ambiguity helpers

func hasUnresolvedConst(t *term, depth int) bool {
	if t == nil || depth > 16 {
		return false
	}
	t = find(t)
	if t.k == tVar {
		return t.gen && t.constGen && t.lit == litNone
	}
	if t.k == tArray && t.lenVar != nil && hasUnresolvedConst(t.lenVar, depth+1) {
		return true
	}
	if t.k == tFn {
		return false
	}
	for _, a := range t.args {
		if hasUnresolvedConst(a, depth+1) {
			return true
		}
	}
	return false
}

func hasUnresolvedBounded(t *term, depth int) bool {
	if t == nil || depth > 16 {
		return false
	}
	t = find(t)
	if t.k == tVar {
		return t.gen && t.bounded && t.lit == litNone
	}
	if t.k == tFn {
		return false
	}
	for _, a := range t.args {
		if hasUnresolvedBounded(a, depth+1) {
			return true
		}
	}
	return false
}

func hasUnboundNonLitVar(t *term, depth int) bool {
	if t == nil || depth > 16 {
		return false
	}
	t = find(t)
	if t.k == tVar {
		return t.lit == litNone
	}
	if t.k == tFn {
		return false
	}
	for _, a := range t.args {
		if hasUnboundNonLitVar(a, depth+1) {
			return true
		}
	}
	return false
}

func hasInferArg(ga *syntax.GenericArgs) bool {
	if ga == nil || ga.Paren {
		return false
	}
	for _, a := range ga.Args {
		if a.Type != nil && hasInferType(a.Type) {
			return true
		}
	}
	return false
}

func isCallLike(e syntax.Expr) bool {
	switch unparenExpr(e).(type) {
	case *syntax.CallExpr, *syntax.MethodCallExpr:
		return true
	}
	return false
}

// pathDefHasWhere reports whether path p names a user struct/enum (or its
// variant) whose declaration has a `where` clause (which may constrain `_`
// type arguments through trait selection, e.g. `where Self: It`).
func (in *inferer) pathDefHasWhere(p *syntax.Path) bool {
	var ent any
	in.ck.quiet(func() { ent = in.ck.in.resolvePathIn(p, nsValue, in.ck.mod, nil) })
	var def *TypeDef
	switch d := ent.(type) {
	case *TypeDef:
		def = d
	case *VariantDef:
		def = d.Def
	}
	if def == nil {
		return false
	}
	switch it := def.Item.(type) {
	case *syntax.StructItem:
		return len(it.Generics.Where) > 0
	case *syntax.EnumItem:
		return len(it.Generics.Where) > 0
	}
	return false
}

// attachFieldLenVar attaches sub[N] onto tArray.lenVar for a struct field
// whose type is `[T; N]` so constructing `Array([1, 2, 3])` resolves `N`.
func (in *inferer) attachFieldLenVar(ast syntax.Type, t *term, sub map[string]*term) {
	if ast == nil || t == nil {
		return
	}
	t = find(t)
	switch a := ast.(type) {
	case *syntax.ParenType:
		in.attachFieldLenVar(a.Elem, t, sub)
	case *syntax.ArrayType:
		if t.k == tArray && t.n < 0 {
			if pe, ok := unparenExpr(a.Len).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 {
				if v, ok := sub[pe.Path.Segments[0].Name]; ok && v.constGen {
					t.lenVar = v
				}
			}
		}
	}
}

// attachRetLenVar walks a written return type and its resolved term together,
// attaching sub[N] onto tArray.lenVar whenever an array length is an own
// return-only const generic parameter N of sig (not mentioned in any param).
func (in *inferer) attachRetLenVar(sig *syntax.FnSig, ast syntax.Type, t *term, sub map[string]*term) {
	if sig == nil || ast == nil || t == nil {
		return
	}
	t = find(t)
	switch a := ast.(type) {
	case *syntax.ParenType:
		in.attachRetLenVar(sig, a.Elem, t, sub)
	case *syntax.RefType:
		if t.k == tRef && len(t.args) == 1 {
			in.attachRetLenVar(sig, a.Elem, t.args[0], sub)
		}
	case *syntax.PtrType:
		if t.k == tPtr && len(t.args) == 1 {
			in.attachRetLenVar(sig, a.Elem, t.args[0], sub)
		}
	case *syntax.ArrayType:
		if t.k == tArray && t.n < 0 {
			if pe, ok := unparenExpr(a.Len).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 {
				name := pe.Path.Segments[0].Name
				if isOwnReturnOnlyConstParam(sig, name) {
					if v, ok := sub[name]; ok && v.constGen {
						t.lenVar = v
					}
				}
			}
		}
	case *syntax.TupleType:
		if t.k == tTuple && len(a.Elems) == len(t.args) {
			for i := range a.Elems {
				in.attachRetLenVar(sig, a.Elems[i], t.args[i], sub)
			}
		}
	}
}

func isOwnReturnOnlyConstParam(sig *syntax.FnSig, name string) bool {
	found := false
	for _, gp := range sig.Generics.Params {
		if gp.Kind == syntax.ConstParam && gp.Name == name && gp.Default == nil {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	for _, p := range sig.Params {
		if exprMentionsIdent(p.Type, name) {
			return false
		}
	}
	if sig.SelfParam != nil && sig.SelfParam.Type != nil && exprMentionsIdent(sig.SelfParam.Type, name) {
		return false
	}
	return true
}

// markClosureAmbig marks unbound parameter variables and `_` placeholder
// annotations of an unconsumed closure as `gen` so an unused/wildcard/stmt
// closure like `|_| {}` or `let x = |b: Vec<_>| {};` reports E0282.
func markClosureAmbig(t *term, cl *syntax.ClosureExpr) {
	f := find(t)
	if f.k != tFn || len(f.args) != len(cl.Params)+1 {
		return
	}
	for i, p := range cl.Params {
		if p.Type == nil || hasInferType(p.Type) {
			markGen(f.args[i], 0)
		}
	}
	if cl.Ret != nil && hasInferType(cl.Ret) {
		markGen(f.args[len(f.args)-1], 0)
	}
}

func firstUnresolvedClosureParamPos(t *term, cl *syntax.ClosureExpr) syntax.Pos {
	f := find(t)
	if f.k != tFn || len(f.args) != len(cl.Params)+1 {
		return syntax.Pos{}
	}
	for i, p := range cl.Params {
		if (p.Type == nil || hasInferType(p.Type)) && unresolved(f.args[i], 0) {
			return patStart(p.Pat)
		}
	}
	return syntax.Pos{}
}

// eagerUseDeref marks an ambiguous binding whose first use is unary `*x`
// while its type is still an unbound generic variable (`let p = make(); *p;`):
// rustc requires knowing the type at dereference and reports E0282.
func (in *inferer) eagerUseDeref(x syntax.Expr) {
	pe, ok := unparenExpr(x).(*syntax.PathExpr)
	if !ok || pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 1 {
		return
	}
	seg := pe.Path.Segments[0]
	for i := len(in.locals) - 1; i >= 0; i-- {
		l := in.locals[i]
		if l.name != seg.Name || l.mark != seg.Mark {
			continue
		}
		if l.amb != nil && !l.amb.used {
			v := find(l.t)
			if (v.k == tVar && v.gen && v.lit == litNone) || (l.amb.defaultInit && (v.k == tVar && v.lit == litNone || v.k == tErr)) {
				l.amb.eager = true
				l.amb.forceCode = "E0282"
			}
		}
		return
	}
}

// fnHasReturnOnlyGeneric reports whether user function fd has a generic type
// or const parameter (without default) that appears in its return type but
// NOT in any parameter type (or Self), so call arguments cannot fix it.
func fnHasReturnOnlyGeneric(fd *FnDef) bool {
	if fd == nil || fd.Item == nil || fd.Item.Sig.Ret == nil {
		return false
	}
	sig := &fd.Item.Sig
	for _, gp := range sig.Generics.Params {
		if (gp.Kind != syntax.TypeParam && gp.Kind != syntax.ConstParam) || gp.Default != nil {
			continue
		}
		if !typeMentionsIdent(sig.Ret, gp.Name) && !exprMentionsIdent(sig.Ret, gp.Name) {
			continue
		}
		inParam := false
		for _, p := range sig.Params {
			if typeMentionsIdent(p.Type, gp.Name) || exprMentionsIdent(p.Type, gp.Name) {
				inParam = true
				break
			}
		}
		if !inParam && sig.SelfParam != nil && sig.SelfParam.Type != nil {
			inParam = typeMentionsIdent(sig.SelfParam.Type, gp.Name) || exprMentionsIdent(sig.SelfParam.Type, gp.Name)
		}
		// A where clause (`where L: Trait<T>`) or bound on another generic param
		// (`F: FnMut(&mut Context<'_>) -> Poll<T>`) may determine gp.Name from
		// Self or other arguments.
		for _, other := range sig.Generics.Params {
			if other.Name == gp.Name {
				continue
			}
			for _, b := range other.Bounds {
				if exprMentionsIdent(&b, gp.Name) {
					inParam = true
					break
				}
			}
			if inParam {
				break
			}
		}
		for _, w := range sig.Generics.Where {
			if exprMentionsIdent(&w, gp.Name) {
				// Ignore simple `T: Trait` where T itself is the LHS subject.
				if wp, ok := w.Type.(*syntax.PathType); ok && wp.Path != nil && len(wp.Path.Segments) == 1 && wp.Path.Segments[0].Name == gp.Name {
					continue
				}
				inParam = true
				break
			}
		}
		if !inParam {
			return true
		}
	}
	return false
}

func exprMentionsIdent(node any, name string) bool {
	found := false
	visitSyntax(node, func(n any) bool {
		if found {
			return false
		}
		if p, ok := n.(*syntax.Path); ok && p.QSelf == nil && len(p.Segments) > 0 && p.Segments[0].Name == name {
			found = true
		}
		return !found
	})
	return found
}

func (in *inferer) callHasReturnOnlyGeneric(e *syntax.CallExpr) bool {
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
		return false
	}
	last := pe.Path.Segments[len(pe.Path.Segments)-1]
	if last.Args != nil && !hasInferArg(last.Args) {
		return false
	}
	var ent any
	in.ck.quiet(func() { ent = in.ck.in.resolvePathIn(pe.Path, nsValue, in.ck.mod, nil) })
	var fd *FnDef
	switch d := ent.(type) {
	case *FnDef:
		fd = d
	case *assocItem:
		fd = in.ck.inherentFn(d)
	}
	if fd == nil || fd.Mod == nil || !in.ck.ownCrate(fd.Mod.Crate) {
		return false
	}
	return fnHasReturnOnlyGeneric(fd)
}

func (in *inferer) methodCallHasReturnOnlyGeneric(e *syntax.MethodCallExpr) bool {
	if e.Turbo != nil && !hasInferArg(e.Turbo) {
		return false
	}
	if !in.ck.in.g.userMethods[e.Method] {
		return false
	}
	// Only when some user method of this name actually has a return-only
	// generic parameter (not constrained by params or where clauses).
	for _, im := range in.ck.in.g.userImpls {
		if f, ok := im.Fns[e.Method]; ok && f != nil && fnHasReturnOnlyGeneric(f) {
			return true
		}
	}
	return false
}

// checkCallArgAmbig records ambiguities on arguments to a user function call:
//  1. `with_closure(|x: u32, y| {})`: a closure arg whose inferred parameter
//     remained an unbound variable (E0282).
//  2. `unbound_drop(|| [])`: a closure arg passed to a non-Fn parameter whose
//     body is an ambiguous initializer leaving its return type unresolved (E0282).
//  3. `as_input(Default::default())` / `foo(gen())`: an ambiguous arg passed
//     to a bounded generic or `impl Trait` parameter not mentioned elsewhere (E0283).
func (in *inferer) checkCallArgAmbig(e *syntax.CallExpr, f *term) {
	fd, isFn := f.id.(*FnDef)
	if !isFn || fd == nil || fd.Item == nil || fd.Mod == nil || !in.ck.ownCrate(fd.Mod.Crate) {
		return
	}
	sig := &fd.Item.Sig
	if len(sig.Params) != len(e.Args) {
		return
	}
	for i, a := range e.Args {
		unp := unparenExpr(a)
		// Case 1 & 2: closure argument.
		if cl, ok := unp.(*syntax.ClosureExpr); ok {
			if at := in.exprTerms[a]; at != nil {
				at = find(at)
				if at.k == tFn && len(at.args) == len(cl.Params)+1 {
					// Case 1: closure passed to a plain Fn* bound whose j-th
					// input type parameter is isolated to that Fn bound
					// (no HRTB, no projections, not constrained by other bounds).
					if isFnBound(find(f.args[i]).id) {
						for j, cp := range cl.Params {
							if (cp.Type == nil || hasInferType(cp.Type)) && fnBoundInputIsolated(sig, i, j) {
								pt := find(at.args[j])
								if pt.k == tVar && pt.lit == litNone {
									pt.gen = true
									in.ambigs = append(in.ambigs, &ambig{pos: patStart(cp.Pat), t: pt, forceCode: "E0282"})
								}
							}
						}
					}
					// Case 2: closure passed to non-Fn param (`impl Sized`) returning `[]` / `None`.
					if !isFnBound(find(f.args[i]).id) && find(f.args[i]).k != tFn {
						if in.ambigInit(cl.Body) && unresolved(at.args[len(at.args)-1], 0) {
							in.ambigs = append(in.ambigs, &ambig{pos: startPos(cl), t: at.args[len(at.args)-1], forceCode: "E0282"})
						}
					}
				}
			}
			continue
		}
		// Case 3: `Default::default()` or `gen()` / `None` passed to an
		// isolated bounded type param or `impl Trait` param.
		if isDefaultCall(a) || (in.ck.closedCrate() && in.ambigInit(a)) {
			if paramHasIsolatedTraitBound(sig, i) {
				if isDefaultCall(a) {
					in.ambigs = append(in.ambigs, &ambig{pos: startPos(e.Fn), t: errT, eager: true, forceCode: "E0283"})
				} else if at := in.exprTerms[a]; at != nil && unresolved(at, 0) {
					in.ambigs = append(in.ambigs, &ambig{pos: startPos(a), t: at, forceCode: "E0283"})
				}
			}
		}
	}
}

// fnBoundInputIsolated reports whether the j-th input of an Fn* bound on
// sig.Params[paramIdx] is a bare type parameter of sig that does not appear
// in any other parameter, return type, or non-Fn where-clause bound.
func fnBoundInputIsolated(sig *syntax.FnSig, paramIdx, inputIdx int) bool {
	pt, ok := sig.Params[paramIdx].Type.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
		return false
	}
	fnParam := pt.Path.Segments[0].Name
	// Find the Fn* bound on fnParam.
	var inputTy syntax.Type
	findInBounds := func(bs []syntax.Bound) {
		for _, b := range bs {
			if b.Trait == nil || len(b.ForLifetimes) > 0 || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args == nil || !last.Args.Paren {
				continue
			}
			switch last.Name {
			case "Fn", "FnMut", "FnOnce":
				if inputIdx < len(last.Args.Inputs) {
					inputTy = last.Args.Inputs[inputIdx]
				}
			}
		}
	}
	for _, gp := range sig.Generics.Params {
		if gp.Kind == syntax.TypeParam && gp.Name == fnParam {
			findInBounds(gp.Bounds)
		}
	}
	for _, w := range sig.Generics.Where {
		if wp, ok := w.Type.(*syntax.PathType); ok && wp.Path != nil && len(wp.Path.Segments) == 1 && wp.Path.Segments[0].Name == fnParam {
			findInBounds(w.Bounds)
		}
	}
	// Must be a bare type parameter `B` of sig.
	ip, ok := inputTy.(*syntax.PathType)
	if !ok || ip.Path == nil || ip.Path.QSelf != nil || len(ip.Path.Segments) != 1 || ip.Path.Segments[0].Args != nil {
		return false
	}
	argName := ip.Path.Segments[0].Name
	isSigParam := false
	for _, gp := range sig.Generics.Params {
		if gp.Kind == syntax.TypeParam && gp.Name == argName {
			isSigParam = true
			if len(gp.Bounds) > 0 {
				return false
			}
		}
	}
	if !isSigParam {
		return false
	}
	// Must not appear in any other param, return type, or other where clause.
	for i, p := range sig.Params {
		if i != paramIdx && exprMentionsIdent(p.Type, argName) {
			return false
		}
	}
	if sig.Ret != nil && exprMentionsIdent(sig.Ret, argName) {
		return false
	}
	for _, w := range sig.Generics.Where {
		if wp, ok := w.Type.(*syntax.PathType); ok && wp.Path != nil && len(wp.Path.Segments) == 1 && wp.Path.Segments[0].Name == fnParam {
			continue
		}
		if exprMentionsIdent(&w, argName) {
			return false
		}
	}
	return true
}

func (in *inferer) checkMethodArgAmbig(e *syntax.MethodCallExpr, fd *FnDef, params []*term, sub map[string]*term) {
	if fd == nil || fd.Item == nil || fd.Mod == nil || !in.ck.ownCrate(fd.Mod.Crate) {
		return
	}
	sig := &fd.Item.Sig
	if len(sig.Params) != len(e.Args) {
		return
	}
	for i, a := range e.Args {
		if _, isCl := unparenExpr(a).(*syntax.ClosureExpr); isCl {
			continue
		}
		if isDefaultCall(a) || (in.ck.closedCrate() && in.ambigInit(a)) {
			if paramHasIsolatedTraitBound(sig, i) {
				if isDefaultCall(a) {
					in.ambigs = append(in.ambigs, &ambig{pos: startPos(a), t: errT, eager: true, forceCode: "E0283"})
				} else if at := in.exprTerms[a]; at != nil && unresolved(at, 0) {
					in.ambigs = append(in.ambigs, &ambig{pos: startPos(a), t: at, forceCode: "E0283"})
				}
			}
		}
	}
}

// isSimpleNonFnTraitBound reports whether bs contains a non-Fn, non-Sized
// trait bound with NO generic arguments (e.g. `Clone`, `Trait`, not `Foo<3>`).
func isSimpleNonFnTraitBound(bs []syntax.Bound) bool {
	hasSimple := false
	for _, b := range bs {
		if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Args != nil {
			return false // generic/const/assoc args on trait bound may guide inference
		}
		switch last.Name {
		case "Fn", "FnMut", "FnOnce", "AsyncFn", "AsyncFnMut", "AsyncFnOnce", "Sized":
			return false
		default:
			hasSimple = true
		}
	}
	return hasSimple
}

// paramHasIsolatedTraitBound reports whether sig.Params[idx] is (or wraps)
// an `impl Trait` (other than Fn* or generic-arg trait) or a simple
// trait-bounded type parameter `T` not mentioned elsewhere in sig.
func paramHasIsolatedTraitBound(sig *syntax.FnSig, idx int) bool {
	pt := sig.Params[idx].Type
	if pt == nil {
		return false
	}
	// Check `impl Trait` (e.g. `impl Clone`, `Option<&impl T>`).
	hasNonFnImplTrait := false
	visitSyntax(pt, func(n any) bool {
		if it, ok := n.(*syntax.ImplTraitType); ok {
			if isSimpleNonFnTraitBound(it.Bounds) {
				hasNonFnImplTrait = true
			}
		}
		return !hasNonFnImplTrait
	})
	if hasNonFnImplTrait {
		return true
	}
	// Check bare type parameter `T: Trait` not mentioned in other params or ret.
	p, ok := pt.(*syntax.PathType)
	if !ok || p.Path == nil || p.Path.QSelf != nil || len(p.Path.Segments) != 1 || p.Path.Segments[0].Args != nil {
		return false
	}
	name := p.Path.Segments[0].Name
	bounded := false
	for _, gp := range sig.Generics.Params {
		if gp.Kind == syntax.TypeParam && gp.Name == name {
			if !isSimpleNonFnTraitBound(gp.Bounds) && len(gp.Bounds) > 0 {
				return false
			}
			if isSimpleNonFnTraitBound(gp.Bounds) {
				bounded = true
			}
		}
	}
	for _, w := range sig.Generics.Where {
		if wp, ok := w.Type.(*syntax.PathType); ok && wp.Path != nil && len(wp.Path.Segments) == 1 && wp.Path.Segments[0].Name == name {
			if !isSimpleNonFnTraitBound(w.Bounds) && len(w.Bounds) > 0 {
				return false
			}
			if isSimpleNonFnTraitBound(w.Bounds) {
				bounded = true
			}
		}
	}
	if !bounded {
		return false
	}
	// `where T: Convert<U>`: another param's bound mentions U, so U can be
	// selected through T's impl.
	for _, gp := range sig.Generics.Params {
		if gp.Kind == syntax.TypeParam && gp.Name != name {
			for _, b := range gp.Bounds {
				if b.Trait != nil && exprMentionsIdent(b.Trait, name) {
					return false
				}
			}
		}
	}
	for _, w := range sig.Generics.Where {
		if wp, ok := w.Type.(*syntax.PathType); ok && wp.Path != nil && len(wp.Path.Segments) == 1 && wp.Path.Segments[0].Name == name {
			continue
		}
		for _, b := range w.Bounds {
			if b.Trait != nil && exprMentionsIdent(b.Trait, name) {
				return false
			}
		}
	}
	if sig.Ret != nil && exprMentionsIdent(sig.Ret, name) {
		return false
	}
	for j, other := range sig.Params {
		if j != idx && exprMentionsIdent(other.Type, name) {
			return false
		}
	}
	return true
}

// checkTraitMethodAmbig checks method calls on concrete types where multiple
// impls of the SAME user trait exist with different trait type arguments
// (e.g. `impl<X> Method<i32> for Thing<X>` and `impl<X> Method<u32> for Thing<X>`),
// or where a trait impl method has an unconstrained generic type parameter
// (e.g. `().publish_typed()` with `fn publish_typed<F: Clone>(&self)`).
func (in *inferer) checkTraitMethodAmbig(e *syntax.MethodCallExpr, base *term, exp *term) {
	ck := in.ck
	var def *TypeDef
	if base.k == tCon && base.def != nil {
		def = base.def
	} else if base.k == tTuple && len(base.args) == 0 {
		def = tupleDef
	}
	if def == nil {
		return
	}
	// Skip if an inherent method exists.
	for _, im := range def.Impls {
		if im.Trait == nil {
			if _, ok := im.Fns[e.Method]; ok {
				return
			}
		}
	}
	// Collect in-scope user trait impls providing e.Method.
	byTrait := map[*TraitDef][]*Impl{}
	for _, im := range def.Impls {
		if im.Trait == nil || im.Trait.Mod == nil || !ck.ownCrate(im.Trait.Mod.Crate) {
			continue
		}
		if !ck.traitInScope(im.Trait) {
			continue
		}
		f, ok := im.Fns[e.Method]
		if !ok {
			f = ck.in.traitDefaultFn(im.Trait, e.Method)
		}
		if f == nil || f.Item == nil || !f.HasSelf() {
			continue
		}
		byTrait[im.Trait] = append(byTrait[im.Trait], im)
	}
	if len(byTrait) != 1 {
		return
	}
	for tr, impls := range byTrait {
		// Case A: single impl whose method has an unconstrained generic param.
		if len(impls) == 1 {
			f, ok := impls[0].Fns[e.Method]
			if !ok {
				f = ck.in.traitDefaultFn(tr, e.Method)
			}
			if f != nil && f.Item != nil {
				_, _, sub, ok := in.fnInstance(f, e.Turbo)
				if ok {
					in.unconstrainedMethodParams(f, e.Turbo, e.Pos, sub)
				}
			}
			return
		}
		// Case B: multiple impls of the SAME generic trait `Trait<T>` on the
		// same concrete type where `T` does not appear in the method's parameter
		// types and `exp == nil` (no expected type from context).
		if exp == nil && tr.Item != nil && len(tr.Item.Generics.Params) > 0 {
			tf := tr.Fns[e.Method]
			if tf == nil || tf.Item == nil {
				return
			}
			sig := &tf.Item.Sig
			for _, gp := range tr.Item.Generics.Params {
				if gp.Kind != syntax.TypeParam {
					continue
				}
				inParam := false
				for _, p := range sig.Params {
					if exprMentionsIdent(p.Type, gp.Name) {
						inParam = true
						break
					}
				}
				if !inParam {
					v := &term{k: tVar, gen: true, bounded: true}
					in.ambigs = append(in.ambigs, &ambig{pos: e.Pos, t: v, eager: true, forceCode: "E0283"})
					return
				}
			}
		}
	}
}

// isAmbigRecvExpr reports whether receiver e is directly an ambiguous call
// with an explicit `_` turbofish (`iter.sum::<_>()`) or `.unwrap()` on an
// already-ambiguous binding (`let x: Option<_> = None; x.unwrap().foo()`).
func (in *inferer) isAmbigRecvExpr(e syntax.Expr) bool {
	mc, ok := unparenExpr(e).(*syntax.MethodCallExpr)
	if !ok {
		return false
	}
	if mc.Turbo != nil && hasInferArg(mc.Turbo) {
		return true
	}
	if mc.Method == "unwrap" && len(mc.Args) == 0 {
		return in.inertBase(mc.Recv) != nil
	}
	return false
}

// checkTraitPathPlaceholder detects unconstrained `_` placeholders in trait
// associated-function paths like `<() as Trait<'static, _>>::m(())`,
// `Trait::<'static, _>::m(())`, and `<Struct as Ambiguous<_>>::method()`.
func (in *inferer) checkTraitPathPlaceholder(p *syntax.Path, pos syntax.Pos) {
	ck := in.ck
	var trPath *syntax.Path
	var selfDef *TypeDef
	methodName := p.Segments[len(p.Segments)-1].Name
	if p.QSelf != nil {
		if p.QTrait == nil {
			return
		}
		trPath = p.QTrait
		if st := ck.resolve(p.QSelf); st.known() {
			selfDef = st.Def
		}
	} else if len(p.Segments) >= 2 {
		trPath = &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: p.Segments[:len(p.Segments)-1]}
	}
	if trPath == nil || len(trPath.Segments) == 0 {
		return
	}
	ga := trPath.Segments[len(trPath.Segments)-1].Args
	if !hasInferArg(ga) {
		return
	}
	var td *TraitDef
	ck.quiet(func() { td, _ = ck.in.resolvePathIn(trPath, nsType, ck.mod, nil).(*TraitDef) })
	if td == nil || td.Item == nil || td.Mod == nil || !ck.ownCrate(td.Mod.Crate) {
		return
	}
	fd, ok := td.Fns[methodName]
	if !ok || fd.Item == nil {
		return
	}
	// Find which type parameter(s) of td received `_`.
	var typeParams []syntax.GenericParam
	for _, gp := range td.Item.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			typeParams = append(typeParams, gp)
		}
	}
	k := 0
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if k < len(typeParams) && a.Type != nil && hasInferType(a.Type) {
			name := typeParams[k].Name
			if !sigMentions(&fd.Item.Sig, name) {
				// Count matching impls for selfDef (if known) to decide E0283 vs E0282.
				code := "E0282"
				if selfDef != nil {
					cnt := 0
					for _, im := range td.Impls {
						if im.SelfDef == selfDef {
							cnt++
						}
					}
					if cnt >= 2 {
						code = "E0283"
					}
				}
				in.ambigs = append(in.ambigs, &ambig{pos: pos, t: &term{k: tVar, gen: true}, eager: true, forceCode: code})
				return
			}
		}
		k++
	}
}
