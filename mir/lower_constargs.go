package mir

import (
	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// implHasConstParam reports whether im declares const generic parameter name.
func implHasConstParam(im *interp.Impl, name string) bool {
	if im == nil || im.Item == nil {
		return false
	}
	for _, gp := range im.Item.Generics.Params {
		if gp.Kind == syntax.ConstParam && gp.Name == name {
			return true
		}
	}
	return false
}

// lookupTraitMethodConstArgs finds method of trait traitName implemented for
// target where the trait is written with the arguments args (`<S as T<5>>`):
// an impl whose own const argument differs (`impl T<1> for W` vs `T<2>`) is
// skipped, and an impl const parameter written as the argument (`impl<const
// N: usize> T<N> for S`) is bound to the caller's value.
func (fb *fnBuilder) lookupTraitMethodConstArgs(target *Type, traitName, method string, args *syntax.GenericArgs) (*interp.FnDef, *Type, map[string]*Type, map[string]int64) {
	if target == nil {
		return nil, nil, nil, nil
	}
	l := fb.l
	for _, tr := range l.allTraits {
		if tr.Name != traitName {
			continue
		}
		for _, im := range tr.Impls {
			fn := im.Fns[method]
			if fn == nil || im.Item == nil || im.Item.Trait == nil || len(im.Item.Trait.Segments) == 0 {
				continue
			}
			sub, ok := l.matchImplSelf(im, target)
			if !ok {
				continue
			}
			implArgs := im.Item.Trait.Segments[len(im.Item.Trait.Segments)-1].Args
			if implArgs == nil || len(implArgs.Args) != len(args.Args) {
				continue
			}
			constParams := map[string]bool{}
			typeParams := map[string]bool{}
			for _, gp := range im.Item.Generics.Params {
				switch gp.Kind {
				case syntax.ConstParam:
					constParams[gp.Name] = true
				case syntax.TypeParam:
					typeParams[gp.Name] = true
				}
			}
			consts := map[string]int64{}
			match := true
			for i, want := range args.Args {
				have := implArgs.Args[i]
				if want.Const == nil {
					if want.Type != nil && have.Type != nil {
						wt := l.resolveType(want.Type, fb.mod, fb.selfTy, fb.tyArgs)
						if wt == nil || !l.matchTypePattern(have.Type, im.Mod, wt, typeParams, sub) {
							match = false
						}
					}
					continue
				}
				v, ok := l.evalConstInt(want.Const, fb.mod, fb.selfTy, fb.tyArgs)
				if !ok {
					match = false
					break
				}
				// The impl's argument: one of its const parameters (parsed as a
				// type path `N`), or a value to compare.
				if pt, isPT := have.Type.(*syntax.PathType); isPT && pt.Path != nil && len(pt.Path.Segments) == 1 && constParams[pt.Path.Segments[0].Name] {
					consts[pt.Path.Segments[0].Name] = v
					continue
				}
				hc := have.Const
				if hc == nil {
					if pt, isPT := have.Type.(*syntax.PathType); isPT {
						hc = &syntax.PathExpr{Path: pt.Path}
					}
				}
				if hc == nil {
					match = false
					break
				}
				hv, ok := l.evalConstInt(hc, im.Mod, nil, nil)
				if !ok || hv != v {
					match = false
					break
				}
			}
			if match {
				return fn, target, sub, consts
			}
		}
	}
	return nil, nil, nil, nil
}
