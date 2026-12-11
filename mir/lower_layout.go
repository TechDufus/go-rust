package mir

import (
	"hash/fnv"

	"github.com/TechDufus/go-rust/syntax"
)

// typeIDOf is the value of `TypeId::of::<t>()`: an FNV-64 hash of the
// monomorphized type (equal exactly for equal types).
func typeIDOf(t *Type) uint64 {
	h := fnv.New64a()
	h.Write([]byte(typeIDKey(t)))
	return h.Sum64()
}

// layoutTy is std::alloc::Layout: the prelude's Rust struct (size, align).
func (fb *fnBuilder) layoutTy() *Type {
	t := fb.l.resolvePathType(&syntax.Path{Global: true, Segments: []syntax.PathSegment{{Name: "std"}, {Name: "alloc"}, {Name: "Layout"}}}, fb.mod, nil, nil)
	if t == nil {
		return &Type{Kind: TyTuple, Elems: []*Type{UsizeTy, UsizeTy}}
	}
	return t
}

// layoutArgSize lowers a `Layout` argument and returns its `size` field.
func (fb *fnBuilder) layoutArgSize(arg syntax.Expr) Place {
	lay := fb.toPlace(fb.lowerExpr(arg, fb.layoutTy()))
	return Place{Local: lay.Local, Projs: append(append([]Projection{}, lay.Projs...), Projection{Kind: ProjField, FieldIdx: 0, FieldName: "size", Type: UsizeTy}), Type: UsizeTy}
}
