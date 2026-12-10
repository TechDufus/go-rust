package mir

import (
	"fmt"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// Tuple-struct and tuple-variant constructors used as values (`let f = Foo;`,
// `let g: fn(isize) -> Bar = Bar;`, `E::V` passed where a callable is
// wanted) are functions: `fn(fields..) -> Self`.

// ctorGenericArgs picks the type arguments of td for a constructor named by
// path p: the turbofish on the type (or variant) segment, else the return
// type of a wanted fn pointer; nil entries are left to instantiation.
func (fb *fnBuilder) ctorGenericArgs(td *interp.TypeDef, p *syntax.Path, want *Type) []*Type {
	if len(td.Generics) == 0 {
		return nil
	}
	for i := len(p.Segments) - 1; i >= 0; i-- {
		if ga := p.Segments[i].Args; ga != nil {
			var out []*Type
			for _, a := range ga.Args {
				if a.Type != nil {
					out = append(out, fb.l.resolveType(a.Type, fb.mod, fb.selfTy, fb.tyArgs))
				}
			}
			if len(out) == len(td.Generics) {
				return out
			}
		}
	}
	if want == nil || want.Kind != TyFnPtr || want.Ret == nil {
		return nil
	}
	var sub map[string]*Type
	switch r := want.Ret; {
	case r.Kind == TyStruct && fb.l.structDefs[r.Name] == td:
		sub = fb.l.structSubs[r.Name]
	case r.Kind == TyEnum && fb.l.enumDefs[r.Name] == td:
		sub = fb.l.enumSubs[r.Name]
	}
	if sub == nil {
		return nil
	}
	out := make([]*Type, len(td.Generics))
	for i, gp := range td.Generics {
		out[i] = sub[gp]
	}
	return out
}

// tupleCtorFnPtr returns a function pointer to the constructor of a tuple
// struct (vi < 0) or of variant vi of an enum instantiated as ty.
func (fb *fnBuilder) tupleCtorFnPtr(ty *Type, vi int) (Operand, bool) {
	var fields []Field
	agg := Rvalue{Kind: RvAggregate, AggName: ty.Name, Type: ty}
	name := "gr_ctor_" + ty.Mangle()
	switch {
	case ty.Kind == TyStruct && vi < 0:
		sd := fb.l.structMap[ty.Name]
		if sd == nil || !sd.Tuple || len(sd.Fields) == 0 {
			return Operand{}, false
		}
		fields, agg.AggKind = sd.Fields, AggStruct
	case ty.Kind == TyEnum && vi >= 0:
		ed := fb.l.enumMap[ty.Name]
		if ed == nil || vi >= len(ed.Variants) || !ed.Variants[vi].Tuple || len(ed.Variants[vi].Fields) == 0 {
			return Operand{}, false
		}
		fields, agg.AggKind, agg.VariantIdx = ed.Variants[vi].Fields, AggEnum, vi
		name += fmt.Sprintf("__v%d", vi)
	default:
		return Operand{}, false
	}
	ft := &Type{Kind: TyFnPtr, Ret: ty}
	for _, f := range fields {
		ft.Elems = append(ft.Elems, f.Type)
	}
	if _, ok := fb.l.fnMap[name]; !ok {
		mfn := &Function{Name: name, Rust: ty.String(), RetType: ty, Locals: []Local{{ID: 0, Name: "_ret", Type: ty, Mut: true}}}
		for i, f := range fields {
			id := LocalID(len(mfn.Locals))
			mfn.Locals = append(mfn.Locals, Local{ID: id, Name: fmt.Sprintf("_%d", i), Type: f.Type})
			mfn.Params = append(mfn.Params, id)
			agg.Elems = append(agg.Elems, Operand{Kind: OpMove, Place: Place{Local: id, Type: f.Type}})
		}
		mfn.Blocks = []*BasicBlock{{
			ID:    0,
			Stmts: []Stmt{{Kind: StmtAssign, Place: Place{Local: 0, Type: ty}, Rvalue: agg}},
			Term:  Terminator{Kind: TermReturn},
		}}
		fb.l.fnMap[name] = mfn
		fb.l.prog.Functions = append(fb.l.prog.Functions, mfn)
	}
	return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstFnPtr, Type: ft, Fn: name}}, true
}

// stdVariantFnPtr returns `Some` / `Ok` / `Err` as a function pointer of the
// wanted type (`test(Some)` with `fn(u32) -> Option<u32>`).
func (fb *fnBuilder) stdVariantFnPtr(variant string, want *Type) (Operand, bool) {
	if want == nil || want.Kind != TyFnPtr || len(want.Elems) != 1 || want.Ret == nil {
		return Operand{}, false
	}
	ret, arg := want.Ret, want.Elems[0]
	var intr string
	switch {
	case variant == "Some" && ret.Kind == TyOption && TypeEq(ret.Elem, arg):
		intr = "option_some"
	case variant == "Ok" && ret.Kind == TyResult && TypeEq(ret.Ok, arg):
		intr = "result_ok"
	case variant == "Err" && ret.Kind == TyResult && TypeEq(ret.Err, arg):
		intr = "result_err"
	default:
		return Operand{}, false
	}
	name := "gr_ctor_" + ret.Mangle() + "__" + variant
	if _, ok := fb.l.fnMap[name]; !ok {
		mfn := &Function{Name: name, Rust: variant, RetType: ret, Locals: []Local{{ID: 0, Name: "_ret", Type: ret, Mut: true}, {ID: 1, Name: "_0", Type: arg}}, Params: []LocalID{1}}
		mfn.Blocks = []*BasicBlock{{
			Stmts: []Stmt{{Kind: StmtAssign, Place: Place{Local: 0, Type: ret}, Rvalue: Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpMove, Place: Place{Local: 1, Type: arg}}}, Type: ret}}},
			Term:  Terminator{Kind: TermReturn},
		}}
		fb.l.fnMap[name] = mfn
		fb.l.prog.Functions = append(fb.l.prog.Functions, mfn)
	}
	ft := &Type{Kind: TyFnPtr, Elems: []*Type{arg}, Ret: ret}
	return Operand{Kind: OpConst, Const: ConstVal{Kind: ConstFnPtr, Type: ft, Fn: name}}, true
}
