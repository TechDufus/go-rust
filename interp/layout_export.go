package interp

// LayoutSpec describes a monomorphized type for SizeAlignOf, so a backend
// can ask for rustc's x86_64 layout (repr(Rust) field reordering, niches,
// enum tag sizing, repr(C) / packed / align) of its own type values.
type LayoutSpec struct {
	// Kind is one of: an integer or float name ("u8".."usize", "f32",
	// "f64"), "bool", "char", "str", "unit", "never", "ref", "ptr",
	// "slice", "array", "tuple", "box", "vec", "string", "option",
	// "result", "dyn", "adt" (Def with Args), or "native" (Name, e.g. "Rc").
	Kind  string
	Name  string
	Def   *TypeDef
	Mut   bool
	Len   int
	Args  []*LayoutSpec
	Const *int64 // a const generic argument (Args position of an adt)
}

// SizeAlignOf returns the size and alignment rustc gives s, or ok false
// when s is not modelled.
func (p *CheckedProgram) SizeAlignOf(s *LayoutSpec) (size, align uint64, ok bool) {
	t := specTy(s)
	if t == nil {
		return 0, 0, false
	}
	defer func() {
		if r := recover(); r != nil {
			size, align, ok = 0, 0, false
		}
	}()
	var l *layout
	p.quiet(func() { l = p.in.layoutOf(t) })
	if l == nil {
		return 0, 0, false
	}
	return l.size, l.align, true
}

func specTy(s *LayoutSpec) *Ty {
	if s == nil {
		return nil
	}
	if s.Const != nil {
		return constTy(Value{T: VInt, K: uint8(Usize), N: uint64(*s.Const)})
	}
	args := make([]*Ty, 0, len(s.Args))
	for _, a := range s.Args {
		t := specTy(a)
		if t == nil {
			return nil
		}
		args = append(args, t)
	}
	if k, ok := intKindByName(s.Kind); ok {
		return defTy(intDefs[k])
	}
	switch s.Kind {
	case "f32":
		return defTy(f32Def)
	case "f64":
		return defTy(f64Def)
	case "bool":
		return defTy(boolDef)
	case "char":
		return defTy(charDef)
	case "str":
		return defTy(strDef)
	case "unit":
		return defTy(tupleDef)
	case "never":
		return &Ty{K: TyNever}
	case "dyn":
		return &Ty{K: TyDyn}
	case "fnptr":
		return defTy(fnPtrDef)
	case "ref", "ptr":
		if len(args) != 1 {
			return nil
		}
		d := refDef
		if s.Kind == "ptr" {
			d = ptrDef
		}
		r := defTy(d, args...)
		r.Mut = s.Mut
		return r
	case "slice":
		if len(args) != 1 {
			return nil
		}
		return defTy(sliceDef, args...)
	case "array":
		if len(args) != 1 {
			return nil
		}
		r := defTy(arrayDef, args...)
		r.Len = s.Len
		return r
	case "tuple":
		return defTy(tupleDef, args...)
	case "box":
		return defTy(boxDef, args...)
	case "vec":
		return defTy(vecDef, args...)
	case "string":
		return defTy(stringDef)
	case "option":
		return defTy(optionDef, args...)
	case "result":
		return defTy(resultDef, args...)
	case "native":
		if d := nativeDefs[s.Name]; d != nil {
			return defTy(d, args...)
		}
	case "adt":
		if s.Def != nil {
			return defTy(s.Def, args...)
		}
	}
	return nil
}
