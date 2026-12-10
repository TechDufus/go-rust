package mir

// Trait-object upcasting (`&dyn Baz` as `&dyn Bar` where `trait Baz: Bar`):
// the concrete type is known only at run time, so each vtable of the source
// trait object carries a pointer to the target's vtable for the same type,
// and the coercion swaps vtables through it.

// dynUpcast converts the trait object op to the trait object dynTy.
func (fb *fnBuilder) dynUpcast(op Operand, dynTy *Type) Operand {
	src := fb.l.dynMap[op.Type().Name]
	if src == nil || fb.l.dynMap[dynTy.Name] == nil {
		return op
	}
	idx := -1
	for i, u := range src.Upcasts {
		if u == dynTy.Name {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = len(src.Upcasts)
		src.Upcasts = append(src.Upcasts, dynTy.Name)
	}
	tmp := fb.newTemp(dynTy)
	fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "dyn_upcast", AggName: dynTy.Name, VariantIdx: idx, Elems: []Operand{op}, Type: dynTy})
	return Operand{Kind: OpCopy, Place: tmp}
}

// fillUpcasts gives every vtable a target vtable per upcast of its trait
// object; it reports whether it created any (which may enqueue functions
// and vtables, so the caller drains the queue and calls it again).
func (l *lowerer) fillUpcasts() bool {
	changed := false
	for i := 0; i < len(l.prog.VTables); i++ {
		vt := l.prog.VTables[i]
		def := l.dynMap[vt.DynName]
		if def == nil || vt.ImplType == nil {
			continue
		}
		for len(vt.Upcasts) < len(def.Upcasts) {
			target := &Type{Kind: TyDynTrait, Name: def.Upcasts[len(vt.Upcasts)]}
			vt.Upcasts = append(vt.Upcasts, l.ensureVTable(target, vt.ImplType).Name)
			changed = true
		}
	}
	return changed
}
