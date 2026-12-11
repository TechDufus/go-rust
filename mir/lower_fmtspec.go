package mir

import "github.com/TechDufus/go-rust/syntax"

// Formatter spec accessors (width, precision, fill, align, sign flags) and
// the padding helpers pad / pad_integral. The Formatter value carries the
// spec of the format piece that created it (gr_fmt.sp).

// lowerFormatterSpecMethod lowers the spec methods of a Formatter.
func (fb *fnBuilder) lowerFormatterSpecMethod(base Place, e *syntax.MethodCallExpr) (Operand, bool) {
	self := Operand{Kind: OpCopy, Place: base}
	boolIntr := func(intr string) (Operand, bool) {
		tmp := fb.newTemp(BoolTy)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{self}, Type: BoolTy})
		return Operand{Kind: OpCopy, Place: tmp}, true
	}
	okResult := func() Operand {
		rt := &Type{Kind: TyResult, Ok: UnitTy, Err: StringTy}
		tmp := fb.newTemp(rt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	switch e.Method {
	case "width", "precision":
		if len(e.Args) != 0 {
			return Operand{}, false
		}
		ot := &Type{Kind: TyOption, Elem: UsizeTy}
		tmp := fb.newTemp(ot)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "fmt_" + e.Method, Elems: []Operand{self}, Type: ot})
		return Operand{Kind: OpCopy, Place: tmp}, true
	case "fill":
		if len(e.Args) != 0 {
			return Operand{}, false
		}
		tmp := fb.newTemp(CharTy)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "fmt_fill", Elems: []Operand{self}, Type: CharTy})
		return Operand{Kind: OpCopy, Place: tmp}, true
	case "align":
		if len(e.Args) != 0 {
			return Operand{}, false
		}
		tag := fb.newTemp(I32Ty)
		fb.emitAssign(tag, Rvalue{Kind: RvIntrinsic, Intrinsic: "fmt_align", Elems: []Operand{self}, Type: I32Ty})
		src := `{ if __a == 1 { Some(::std::fmt::Alignment::Left) } else if __a == 2 { Some(::std::fmt::Alignment::Right) } else if __a == 3 { Some(::std::fmt::Alignment::Center) } else { None } }`
		return fb.lowerTemplate(src, []tmplBind{{"__a", Operand{Kind: OpCopy, Place: tag}}}, nil, nil, e.Pos), true
	case "sign_plus":
		if len(e.Args) == 0 {
			return boolIntr("fmt_sign_plus")
		}
	case "sign_minus":
		if len(e.Args) == 0 {
			return boolIntr("fmt_sign_minus")
		}
	case "sign_aware_zero_pad":
		if len(e.Args) == 0 {
			return boolIntr("fmt_sign_zero")
		}
	case "pad":
		if len(e.Args) == 1 {
			s := fb.coerce(fb.lowerExpr(e.Args[0], StrTy), StrTy)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "fmt_pad", Elems: []Operand{self, s}, Type: UnitTy})
			return okResult(), true
		}
	case "pad_integral":
		if len(e.Args) == 3 {
			nonneg := fb.coerce(fb.lowerExpr(e.Args[0], BoolTy), BoolTy)
			prefix := fb.coerce(fb.lowerExpr(e.Args[1], StrTy), StrTy)
			digits := fb.coerce(fb.lowerExpr(e.Args[2], StrTy), StrTy)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "fmt_pad_integral", Elems: []Operand{self, nonneg, prefix, digits}, Type: UnitTy})
			return okResult(), true
		}
	}
	return Operand{}, false
}
