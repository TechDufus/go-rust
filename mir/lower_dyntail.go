package mir

import "github.com/TechDufus/go-rust/syntax"

// hasDynTail reports a struct whose last field is a trait object
// (`Packed<dyn Send>`): see hasUnsizedTail.
func (l *lowerer) hasDynTail(t *Type) bool {
	if !l.hasUnsizedTail(t) {
		return false
	}
	td, sd := l.structDefs[t.Name], l.structMap[t.Name]
	si, ok := td.Item.(*syntax.StructItem)
	if !ok {
		return false
	}
	// `S<Box<dyn Fn(i32)>>`: MIR models an owned `Box<dyn>` / `Rc<dyn>` as a
	// TyDynTrait too, but that tail is a sized pointer.
	ft := sd.Fields[len(si.Fields)-1].Type
	return ft.Kind == TyDynTrait && !ft.DynOwned && !ft.DynRc
}

// dynTailSizeAlign is the size and alignment of the concrete value behind a
// reference to a struct with a trait-object tail (its hidden `__size` /
// `__align` fields), as operands.
func (fb *fnBuilder) dynTailSizeAlign(refOp Operand, align bool) (Operand, bool) {
	rt := refOp.Type()
	if rt == nil || (rt.Kind != TyRef && rt.Kind != TyPtr) || rt.Elem == nil || rt.Elem.Kind != TyStruct || !fb.l.hasDynTail(rt.Elem) {
		return Operand{}, false
	}
	sd := fb.l.structMap[rt.Elem.Name]
	idx := len(sd.Fields) - 2
	name := "__size"
	if align {
		idx, name = len(sd.Fields)-1, "__align"
	}
	base := fb.derefPlace(fb.toPlace(refOp))
	fp := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: idx, FieldName: name, Type: UsizeTy}), Type: UsizeTy}
	return Operand{Kind: OpCopy, Place: fp}, true
}
