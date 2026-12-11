package mir

import (
	"fmt"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// The static checker's inference (interp.CheckedProgram.InferLocals) types a
// local from its later uses (`let s = Owned::new(Node { data:
// MaybeUninit::uninit(), .. }); q.head.store(s)`), which single-pass
// lowering cannot. Lowering consults it only where it would otherwise guess.

// inferredLocal is the checker-inferred type of binding p in fd, made
// concrete with tyArgs (fd's monomorphized generic arguments), or nil when
// inference left it open or it has no MIR form here.
func (l *lowerer) inferredLocal(fd *interp.FnDef, p *syntax.IdentPat, tyArgs map[string]*Type) *Type {
	if fd == nil || p == nil {
		return nil
	}
	if l.inferCache == nil {
		l.inferCache = map[*interp.FnDef]map[*syntax.IdentPat]*interp.Ty{}
	}
	locals, ok := l.inferCache[fd]
	if !ok {
		locals = l.cp.InferLocals(fd)
		l.inferCache[fd] = locals
	}
	t := locals[p]
	if t == nil {
		return nil
	}
	mod := fd.Mod
	if fd.Impl != nil && fd.Impl.Mod != nil {
		mod = fd.Impl.Mod
	}
	return l.typeFromInterp(t, mod, tyArgs, 0)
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
	default:
		return nil // inference variable, dyn / impl Trait
	}
	args := make([]*Type, len(t.Args))
	for i, a := range t.Args {
		if args[i] = l.typeFromInterp(a, mod, tyArgs, depth+1); args[i] == nil {
			return nil
		}
	}
	switch interp.TyShape(t) {
	case "tuple":
		if len(args) == 0 {
			return UnitTy
		}
		return &Type{Kind: TyTuple, Elems: args}
	case "array":
		if len(args) != 1 {
			return nil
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
				return nil
			}
		}
		return &Type{Kind: TyRef, Elem: args[0], Mut: t.Mut}
	case "ptr":
		if len(args) != 1 || args[0].Kind == TyDynTrait || args[0].Kind == TySlice || args[0].Kind == TyStr {
			return nil
		}
		return &Type{Kind: TyPtr, Elem: args[0], Mut: t.Mut}
	case "fnptr":
		return nil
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
