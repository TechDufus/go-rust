package mir

import (
	"fmt"
	"strconv"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// The static checker's inference (interp.CheckedProgram.InferBody) types a
// local from its later uses (`let s = Owned::new(Node { data:
// MaybeUninit::uninit(), .. }); q.head.store(s)`) and a generic call from
// what consumes its result, which single-pass lowering cannot. Lowering
// consults it only where it would otherwise guess.

// bodyTypes is the checker's inference result for one fn body.
type bodyTypes struct {
	locals map[*syntax.IdentPat]*interp.Ty
	exprs  map[syntax.Expr]*interp.Ty
}

func (l *lowerer) bodyTypesOf(fd *interp.FnDef) *bodyTypes {
	if l.inferCache == nil {
		l.inferCache = map[*interp.FnDef]*bodyTypes{}
	}
	bt, ok := l.inferCache[fd]
	if !ok {
		bt = &bodyTypes{}
		bt.locals, bt.exprs = l.cp.InferBody(fd)
		l.inferCache[fd] = bt
	}
	return bt
}

// fnTypeMod is the module fd's signature types resolve in.
func fnTypeMod(fd *interp.FnDef) *interp.Module {
	if fd.Impl != nil && fd.Impl.Mod != nil {
		return fd.Impl.Mod
	}
	return fd.Mod
}

// inferredLocal is the checker-inferred type of binding p in fd, made
// concrete with tyArgs (fd's monomorphized generic arguments), or nil when
// inference left it open or it has no MIR form here. weak reports a type
// that rests on an unconstrained literal's fallback (`{integer}` as i32): the
// checker may not see what fixes it (a trait impl for usize), so lowering's
// own hints come first.
func (l *lowerer) inferredLocal(fd *interp.FnDef, p *syntax.IdentPat, tyArgs map[string]*Type) (ty *Type, weak bool) {
	if fd == nil || p == nil {
		return nil, false
	}
	t := l.bodyTypesOf(fd).locals[p]
	if t == nil {
		return nil, false
	}
	return l.typeFromInterp(t, fnTypeMod(fd), tyArgs, 0), hasLiteralFallback(t, 0)
}

// inferredExpr is the checker-inferred type of expression e in fd, like
// inferredLocal; nil when it rests on a literal's fallback.
func (l *lowerer) inferredExpr(fd *interp.FnDef, e syntax.Expr, tyArgs map[string]*Type) *Type {
	if fd == nil || e == nil {
		return nil
	}
	t := l.bodyTypesOf(fd).exprs[e]
	if t == nil || hasLiteralFallback(t, 0) {
		return nil
	}
	return l.typeFromInterp(t, fnTypeMod(fd), tyArgs, 0)
}

// inferredFnItem is the checker-inferred signature of the fn item path e in
// fd: its parameter types and result, each nil where inference left it
// open. ok is false when the checker has nothing for e.
func (l *lowerer) inferredFnItem(fd *interp.FnDef, e syntax.Expr, tyArgs map[string]*Type) (params []*Type, ret *Type, ok bool) {
	if fd == nil || e == nil {
		return nil, nil, false
	}
	t := l.bodyTypesOf(fd).exprs[e]
	if t == nil || interp.TyShape(t) != "fnptr" || t.Closure != nil {
		return nil, nil, false
	}
	mod := fnTypeMod(fd)
	conv := func(a *interp.Ty) *Type {
		if a == nil || hasLiteralFallback(a, 0) {
			return nil
		}
		return l.typeFromInterp(a, mod, tyArgs, 0)
	}
	params = make([]*Type, len(t.Args))
	for i, a := range t.Args {
		params[i] = conv(a)
	}
	return params, conv(t.Assoc["Output"]), true
}

// bindParamsFromInterp binds the unbound type parameters (gset) that the
// written type ast names, from the checker type t matched against it part by
// part; parts the checker left open (TyInfer) bind nothing.
func (fb *fnBuilder) bindParamsFromInterp(ast syntax.Type, t *interp.Ty, gset map[string]bool, sub map[string]*Type, depth int) {
	if ast == nil || t == nil || t.K == interp.TyInfer || depth > 8 {
		return
	}
	switch a := ast.(type) {
	case *syntax.ParenType:
		fb.bindParamsFromInterp(a.Elem, t, gset, sub, depth+1)
	case *syntax.ImplTraitType:
		// `-> impl Parser<Input, O, Error>` against the checker's opaque
		// value of that trait: argument by argument.
		if t.K != interp.TyDyn || len(t.Traits) != 1 {
			return
		}
		for _, b := range a.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			seg := b.Trait.Segments[len(b.Trait.Segments)-1]
			if seg.Name != t.Traits[0].Name || seg.Args == nil || seg.Args.Paren {
				continue
			}
			var targs []syntax.Type
			for _, ga := range seg.Args.Args {
				if ga.Type != nil && ga.AssocName == "" && ga.Lifetime == "" {
					targs = append(targs, ga.Type)
				}
			}
			if len(targs) == len(t.TraitArgs) {
				for i := range targs {
					fb.bindParamsFromInterp(targs[i], t.TraitArgs[i], gset, sub, depth+1)
				}
			}
		}
	case *syntax.RefType:
		if interp.TyShape(t) == "ref" && len(t.Args) == 1 {
			fb.bindParamsFromInterp(a.Elem, t.Args[0], gset, sub, depth+1)
		}
	case *syntax.TupleType:
		if interp.TyShape(t) == "tuple" && len(t.Args) == len(a.Elems) {
			for i := range a.Elems {
				fb.bindParamsFromInterp(a.Elems[i], t.Args[i], gset, sub, depth+1)
			}
		}
	case *syntax.PathType:
		if a.Path == nil || a.Path.QSelf != nil || len(a.Path.Segments) == 0 {
			return
		}
		seg := a.Path.Segments[len(a.Path.Segments)-1]
		if len(a.Path.Segments) == 1 && seg.Args == nil && gset[seg.Name] {
			if sub[seg.Name] == nil {
				if mt := fb.l.typeFromInterp(t, fnTypeMod(fb.def), fb.tyArgs, 0); mt != nil {
					sub[seg.Name] = mt
				}
			}
			return
		}
		if seg.Args == nil || seg.Args.Paren || t.K != interp.TyDef {
			return
		}
		var targs []syntax.Type
		for _, ga := range seg.Args.Args {
			if ga.Type != nil && ga.AssocName == "" && ga.Lifetime == "" {
				targs = append(targs, ga.Type)
			}
		}
		if len(targs) != len(t.Args) {
			return
		}
		for i := range targs {
			fb.bindParamsFromInterp(targs[i], t.Args[i], gset, sub, depth+1)
		}
	}
}

// inferredExprName names the nominal type the checker inferred for e in fd
// (references stripped): "PathBuf" vs "OsString" where MIR has one String.
func (l *lowerer) inferredExprName(fd *interp.FnDef, e syntax.Expr) string {
	if fd == nil || e == nil {
		return ""
	}
	t := l.bodyTypesOf(fd).exprs[e]
	for d := 0; t != nil && d < 8 && interp.TyShape(t) == "ref" && len(t.Args) == 1; d++ {
		t = t.Args[0]
	}
	if t == nil || t.K != interp.TyDef || t.Def == nil {
		return ""
	}
	return t.Def.Name
}

// hasLiteralFallback reports whether t mentions an unsuffixed literal type.
func hasLiteralFallback(t *interp.Ty, depth int) bool {
	if t == nil || depth > 16 {
		return false
	}
	if s := interp.TyShape(t); s == "int" || s == "float" {
		return true
	}
	for _, a := range t.Args {
		if hasLiteralFallback(a, depth+1) {
			return true
		}
	}
	return false
}

// typeFromInterp converts a checker type to a MIR type. Structural types are
// built directly; a nominal type is resolved by name in its defining module
// (or mod), its arguments passed in as placeholder type parameters, so the
// usual std / user / primitive mapping applies. nil when any part is open
// (an inference variable, an unbound parameter) or has no MIR form here.
func (l *lowerer) typeFromInterp(t *interp.Ty, mod *interp.Module, tyArgs map[string]*Type, depth int) *Type {
	if t == nil || depth > 16 {
		return nil
	}
	switch t.K {
	case interp.TyParam:
		return tyArgs[t.Name]
	case interp.TyNever:
		return NeverTy
	case interp.TyDef:
	case interp.TyDyn:
		// A trait object as a type argument (`Box<dyn Any>`): the containing
		// type's resolution decides ownership (Box) or reference.
		return l.dynFromInterp(t, mod, tyArgs, depth)
	default:
		return nil // inference variable, impl Trait
	}
	// `&dyn SelectHandle`: MIR's trait object is the fat reference itself.
	if interp.TyShape(t) == "ref" && len(t.Args) == 1 && t.Args[0] != nil && t.Args[0].K == interp.TyDyn {
		return l.dynFromInterp(t.Args[0], mod, tyArgs, depth)
	}
	args := make([]*Type, len(t.Args))
	var consts map[int]int64 // const generic arguments (`A<3>`), by position
	for i, a := range t.Args {
		if a != nil && a.Const != nil {
			if consts == nil {
				consts = map[int]int64{}
			}
			consts[i] = int64(a.Const.Int())
			continue
		}
		// A const parameter in a const position (`Builder<K, u8>` in a body
		// generic over const K): this instantiation's value.
		if a != nil && a.K == interp.TyParam && tyArgs[a.Name] == nil {
			if c, ok := l.curConstArgs[a.Name]; ok {
				if consts == nil {
					consts = map[int]int64{}
				}
				consts[i] = c
				continue
			}
		}
		if args[i] = l.typeFromInterp(a, mod, tyArgs, depth+1); args[i] == nil {
			return nil
		}
	}
	if consts != nil && interp.TyShape(t) != "" {
		// Only nominal types carry const arguments.
		switch interp.TyShape(t) {
		case "array", "slice", "ref", "ptr", "tuple", "fnptr", "int", "float":
			return nil
		}
	}
	switch interp.TyShape(t) {
	case "int":
		// An unsuffixed integer literal nothing else constrains: rustc's
		// fallback type.
		return I32Ty
	case "float":
		return F64Ty
	case "tuple":
		if len(args) == 0 {
			return UnitTy
		}
		return &Type{Kind: TyTuple, Elems: args}
	case "array":
		if len(args) != 1 {
			return nil
		}
		if t.Len < 0 {
			// `[i32; N]` over the impl's const N: this instantiation's value.
			n, ok := l.curConstArgs[t.Name]
			if t.Name == "" || !ok {
				return nil
			}
			return &Type{Kind: TyArray, Elem: args[0], Len: n}
		}
		return &Type{Kind: TyArray, Elem: args[0], Len: int64(t.Len)}
	case "slice":
		if len(args) != 1 {
			return nil
		}
		return &Type{Kind: TySlice, Elem: args[0]}
	case "ref":
		if len(args) != 1 {
			return nil
		}
		// MIR's &str and &[T] are the fat str / slice types themselves; a
		// reference to one of those (`&&str`) stays a reference.
		if interp.TyShape(t.Args[0]) != "ref" {
			switch args[0].Kind {
			case TyStr:
				return StrTy
			case TySlice:
				return &Type{Kind: TySlice, Elem: args[0].Elem, Mut: t.Mut}
			case TyDynTrait:
				// `&Box<dyn Tr>` points at the box (an owned dyn value).
				if args[0].DynOwned {
					return &Type{Kind: TyRef, Elem: args[0], Mut: t.Mut}
				}
				return nil
			}
		}
		return &Type{Kind: TyRef, Elem: args[0], Mut: t.Mut}
	case "ptr":
		if len(args) != 1 || (args[0].Kind == TyDynTrait && !args[0].DynOwned) || args[0].Kind == TySlice || args[0].Kind == TyStr {
			return nil
		}
		return &Type{Kind: TyPtr, Elem: args[0], Mut: t.Mut}
	case "fnptr":
		// A fn item's signature (InferBody): params as args, result as
		// the Output.
		if t.Closure != nil {
			return nil
		}
		out := t.Assoc["Output"]
		if out == nil {
			return nil
		}
		ret := l.typeFromInterp(out, mod, tyArgs, depth+1)
		if ret == nil {
			return nil
		}
		return &Type{Kind: TyFnPtr, Elems: args, Ret: ret}
	}
	if t.Def == nil {
		return nil
	}
	if t.Def.Mod != nil {
		mod = t.Def.Mod
	}
	seg := syntax.PathSegment{Name: t.Def.Name}
	ph := map[string]*Type{}
	if len(args) > 0 {
		ga := &syntax.GenericArgs{}
		for i, a := range args {
			if c, isConst := consts[i]; isConst {
				ga.Args = append(ga.Args, syntax.GenericArg{Const: &syntax.LitExpr{Kind: syntax.LitInt, U: uint64(c), UOK: true}})
				continue
			}
			n := fmt.Sprintf("__inferarg%d_%d", depth, i)
			ph[n] = a
			ga.Args = append(ga.Args, syntax.GenericArg{Type: &syntax.PathType{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: n}}}}})
		}
		seg.Args = ga
	}
	r := l.resolveType(&syntax.PathType{Path: &syntax.Path{Segments: []syntax.PathSegment{seg}}}, mod, nil, ph)
	if r == nil || r.Kind == TyUnit && t.Def.Name != "()" {
		return nil
	}
	return r
}

// dynFromInterp is the MIR trait object for a checker `dyn Trait` (auto
// traits ignored), also with known trait arguments (an opaque `impl
// Parser<&str, (), E>` exported as one: winnow's `cut_err(p)` whose E a
// later `.parse_next` fixes), or nil when it has associated type bindings
// (`dyn Iterator<Item = u8>`), which are left to lowering.
func (l *lowerer) dynFromInterp(t *interp.Ty, mod *interp.Module, tyArgs map[string]*Type, depth int) *Type {
	if len(t.Assoc) > 0 {
		return nil
	}
	var gargs *syntax.GenericArgs
	var argEnv map[string]*Type
	if len(t.TraitArgs) > 0 {
		// Nested in another type (`Context<impl Parser<..>, C>`, the
		// checker's opaque term) it stands for the callee's concrete
		// type, which has no trait-object form: unknown.
		if depth > 0 {
			return nil
		}
		gargs = &syntax.GenericArgs{}
		argEnv = map[string]*Type{}
		for i, a := range t.TraitArgs {
			mt := l.typeFromInterp(a, mod, tyArgs, depth+1)
			if mt == nil {
				return nil
			}
			// The converted argument is passed through a placeholder type
			// parameter, as typeFromInterp does for nominal arguments.
			name := "__gr_dynarg" + strconv.Itoa(i)
			argEnv[name] = mt
			gargs.Args = append(gargs.Args, syntax.GenericArg{Type: &syntax.PathType{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: name}}}}})
		}
	}
	var main *interp.TraitDef
	for _, tr := range t.Traits {
		switch tr.Name {
		case "Send", "Sync", "Unpin", "UnwindSafe", "RefUnwindSafe":
			continue
		}
		if main != nil {
			return nil
		}
		main = tr
	}
	if main == nil || main.Mod == nil {
		return nil
	}
	dt := &syntax.DynTraitType{Bounds: []syntax.Bound{{Trait: &syntax.Path{Segments: []syntax.PathSegment{{Name: main.Name, Args: gargs}}}}}}
	r := l.ensureDynTrait(dt, main.Mod, nil, argEnv)
	if r == nil || r.Kind != TyDynTrait {
		return nil
	}
	return r
}
