package mir

import "github.com/TechDufus/go-rust/interp"

// adtSource is the definition and instantiation of a monomorphized struct
// or enum.
type adtSource struct {
	def    *interp.TypeDef
	sub    map[string]*Type
	consts map[string]int64
}

// layoutSpec describes t for interp's rustc layout model, or nil when t (or
// a part of it) is not modelled.
func (l *lowerer) layoutSpec(t *Type, depth int) *interp.LayoutSpec {
	if t == nil || depth > 32 {
		return nil
	}
	sub := func(e *Type) *interp.LayoutSpec { return l.layoutSpec(e, depth+1) }
	one := func(kind string, e *Type, mut bool) *interp.LayoutSpec {
		s := sub(e)
		if s == nil {
			return nil
		}
		return &interp.LayoutSpec{Kind: kind, Mut: mut, Args: []*interp.LayoutSpec{s}}
	}
	if t.IsNumeric() {
		return &interp.LayoutSpec{Kind: t.String()}
	}
	switch t.Kind {
	case TyBool:
		return &interp.LayoutSpec{Kind: "bool"}
	case TyChar:
		return &interp.LayoutSpec{Kind: "char"}
	case TyFnPtr:
		return &interp.LayoutSpec{Kind: "fnptr"}
	case TyUnit:
		return &interp.LayoutSpec{Kind: "unit"}
	case TyNever:
		return &interp.LayoutSpec{Kind: "never"}
	case TyStr: // MIR's str is the `&str` fat pointer
		return &interp.LayoutSpec{Kind: "ref", Args: []*interp.LayoutSpec{{Kind: "str"}}}
	case TySlice: // `&[T]`
		if s := one("slice", t.Elem, false); s != nil {
			return &interp.LayoutSpec{Kind: "ref", Mut: t.Mut, Args: []*interp.LayoutSpec{s}}
		}
	case TyDynTrait: // `&dyn Tr` / `Box<dyn Tr>`
		return &interp.LayoutSpec{Kind: "ref", Args: []*interp.LayoutSpec{{Kind: "dyn"}}}
	case TyRef, TyPtr, TyBox:
		kind := map[TypeKind]string{TyRef: "ref", TyPtr: "ptr", TyBox: "box"}[t.Kind]
		if t.Elem != nil && (t.Elem.Kind == TySlice || t.Elem.Kind == TyStr) && (t.FatPtr || t.Kind == TyBox) {
			inner := &interp.LayoutSpec{Kind: "str"}
			if t.Elem.Kind == TySlice {
				if inner = one("slice", t.Elem.Elem, false); inner == nil {
					return nil
				}
			}
			return &interp.LayoutSpec{Kind: kind, Mut: t.Mut, Args: []*interp.LayoutSpec{inner}}
		}
		return one(kind, t.Elem, t.Mut)
	case TyArray:
		if s := one("array", t.Elem, false); s != nil {
			s.Len = int(t.Len)
			return s
		}
	case TyTuple:
		out := &interp.LayoutSpec{Kind: "tuple"}
		for _, e := range t.Elems {
			s := sub(e)
			if s == nil {
				return nil
			}
			out.Args = append(out.Args, s)
		}
		return out
	case TyVec:
		if t.Deque || t.Heap {
			return nil
		}
		return one("vec", t.Elem, false)
	case TyString:
		return &interp.LayoutSpec{Kind: "string"}
	case TyOption:
		return one("option", t.Elem, false)
	case TyResult:
		o, e := sub(t.Ok), sub(t.Err)
		if o == nil || e == nil {
			return nil
		}
		return &interp.LayoutSpec{Kind: "result", Args: []*interp.LayoutSpec{o, e}}
	case TyStruct, TyEnum:
		src, ok := l.adtSrc[t.Name]
		if !ok || src.def == nil {
			return nil
		}
		out := &interp.LayoutSpec{Kind: "adt", Def: src.def}
		for _, gp := range src.def.Generics {
			if cv, isConst := src.consts[gp]; isConst {
				c := cv
				out.Args = append(out.Args, &interp.LayoutSpec{Const: &c})
				continue
			}
			s := sub(src.sub[gp])
			if s == nil {
				return nil
			}
			out.Args = append(out.Args, s)
		}
		return out
	}
	return nil
}

// rustSizeAlign is rustc's size and alignment of t, when modelled.
func (l *lowerer) rustSizeAlign(t *Type) (uint64, uint64, bool) {
	s := l.layoutSpec(t, 0)
	if s == nil {
		return 0, 0, false
	}
	return l.cp.SizeAlignOf(s)
}

// userSizeAlign lowers `mem::size_of::<T>()` / `align_of` (intr
// "mem_size_of" / "mem_align_of") to rustc's value for T when its layout
// is modelled, else to the C backend's sizeof / _Alignof. Only these
// user-visible queries use rustc's numbers: allocations keep the C sizes
// of the values they hold. The prelude's own queries (`Layout::new::<T>()`,
// `Layout::array`) size allocations whose elements are then addressed with
// C pointer arithmetic (hashbrown's RawTable over `(i32, ())`, where the C
// tuple is padded past rustc's 4 bytes), so they use the C storage size.
func (fb *fnBuilder) userSizeAlign(intr string, t *Type) Operand {
	inStd := fb.mod != nil && fb.mod.Crate == fb.l.cp.Std
	if size, align, ok := fb.l.rustSizeAlign(t); ok && !inStd {
		v := size
		if intr == "mem_align_of" {
			v = align
		}
		return fb.intOp(int64(v), UsizeTy)
	}
	tmp := fb.newTemp(UsizeTy)
	fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, TyArgs: []*Type{t}, Type: UsizeTy})
	return Operand{Kind: OpCopy, Place: tmp}
}
