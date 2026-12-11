package mir

import (
	"github.com/TechDufus/go-rust/syntax"
)

// intGenSpec describes an integer method lowered to the `int_gen` intrinsic:
// the argument kind ("" none, "same" the receiver type, "u32", "signed" /
// "unsigned" the counterpart of the receiver) and the result kind ("val" the
// receiver type, "u32", "opt" Option<val>, "optu32", "tup" (val, bool)).
type intGenSpec struct {
	arg, res string
	sign     int // 1: signed receivers only, -1: unsigned only, 0: any
}

var intGenMethods = map[string]intGenSpec{
	"signum":   {"", "val", 1},
	"abs":      {"", "val", 1},
	"isqrt":    {"", "val", 0},
	"midpoint": {"same", "val", 0},

	"checked_isqrt":          {"", "opt", 1},
	"saturating_neg":         {"", "val", 1},
	"saturating_abs":         {"", "val", 1},
	"pow":                    {"u32", "val", 0},
	"checked_pow":            {"u32", "opt", 0},
	"wrapping_pow":           {"u32", "val", 0},
	"saturating_pow":         {"u32", "val", 0},
	"overflowing_pow":        {"u32", "tup", 0},
	"wrapping_div":           {"same", "val", 0},
	"wrapping_rem":           {"same", "val", 0},
	"saturating_div":         {"same", "val", 0},
	"overflowing_div":        {"same", "tup", 0},
	"overflowing_rem":        {"same", "tup", 0},
	"div_euclid":             {"same", "val", 0},
	"rem_euclid":             {"same", "val", 0},
	"wrapping_div_euclid":    {"same", "val", 0},
	"wrapping_rem_euclid":    {"same", "val", 0},
	"checked_div_euclid":     {"same", "opt", 0},
	"checked_rem_euclid":     {"same", "opt", 0},
	"overflowing_div_euclid": {"same", "tup", 0},
	"overflowing_rem_euclid": {"same", "tup", 0},

	"checked_add_signed":     {"signed", "opt", -1},
	"saturating_add_signed":  {"signed", "val", -1},
	"overflowing_add_signed": {"signed", "tup", -1},

	"checked_add_unsigned":     {"unsigned", "opt", 1},
	"checked_sub_unsigned":     {"unsigned", "opt", 1},
	"saturating_add_unsigned":  {"unsigned", "val", 1},
	"saturating_sub_unsigned":  {"unsigned", "val", 1},
	"overflowing_add_unsigned": {"unsigned", "tup", 1},
	"overflowing_sub_unsigned": {"unsigned", "tup", 1},
	"wrapping_sub_unsigned":    {"unsigned", "val", 1},

	"next_multiple_of":         {"same", "val", -1},
	"checked_next_multiple_of": {"same", "opt", -1},
	"ilog":                     {"same", "u32", 0},
	"checked_ilog":             {"same", "optu32", 0},
}

// signedOf is the signed integer type of t's width (t itself when signed).
func signedOf(t *Type) *Type {
	switch t.Kind {
	case TyU8:
		return I8Ty
	case TyU16:
		return I16Ty
	case TyU32:
		return I32Ty
	case TyU64:
		return I64Ty
	case TyU128:
		return I128Ty
	case TyUsize:
		return IsizeTy
	}
	return t
}

// floatFnSpec describes a float method lowered to the `float_fn` intrinsic.
type floatFnSpec struct {
	nargs int
	res   string // "val", "bool", "tup"
}

var floatFnMethods = map[string]floatFnSpec{
	"trunc": {0, "val"}, "asin": {0, "val"}, "acos": {0, "val"}, "atan": {0, "val"},
	"sinh": {0, "val"}, "cosh": {0, "val"}, "asinh": {0, "val"}, "acosh": {0, "val"}, "atanh": {0, "val"},
	"log10": {0, "val"}, "log2": {0, "val"}, "exp2": {0, "val"}, "cbrt": {0, "val"},
	"exp_m1": {0, "val"}, "ln_1p": {0, "val"}, "round_ties_even": {0, "val"},
	"recip": {0, "val"}, "fract": {0, "val"}, "signum": {0, "val"},
	"to_degrees": {0, "val"}, "to_radians": {0, "val"},
	"is_normal": {0, "bool"}, "is_subnormal": {0, "bool"},
	"sin_cos": {0, "tup"},
	"log":     {1, "val"}, "midpoint": {1, "val"},
	"mul_add": {2, "val"},
}

// lowerNumMethod lowers the integer / float inherent methods that map onto
// the `int_gen` / `float_fn` intrinsics.
func (fb *fnBuilder) lowerNumMethod(base Place, bty *Type, e *syntax.MethodCallExpr) (Operand, bool) {
	self := Operand{Kind: OpCopy, Place: base}
	switch {
	case bty.IsInt():
		spec, ok := intGenMethods[e.Method]
		if !ok || (spec.sign > 0 && !bty.IsSignedInt()) || (spec.sign < 0 && bty.IsSignedInt()) {
			return Operand{}, false
		}
		elems := []Operand{self}
		switch spec.arg {
		case "":
			if len(e.Args) != 0 {
				return Operand{}, false
			}
		default:
			if len(e.Args) != 1 {
				return Operand{}, false
			}
			at := bty
			switch spec.arg {
			case "u32":
				at = U32Ty
			case "signed":
				at = signedOf(bty)
			case "unsigned":
				at = unsignedOf(bty)
			}
			elems = append(elems, fb.coerce(fb.lowerExpr(e.Args[0], at), at))
		}
		var rt *Type
		switch spec.res {
		case "val":
			rt = bty
		case "u32":
			rt = U32Ty
		case "opt":
			rt = &Type{Kind: TyOption, Elem: bty}
		case "optu32":
			rt = &Type{Kind: TyOption, Elem: U32Ty}
		case "tup":
			rt = &Type{Kind: TyTuple, Elems: []*Type{bty, BoolTy}}
		}
		tmp := fb.newTemp(rt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "int_gen", Op: e.Method, Elems: elems, Type: rt})
		return Operand{Kind: OpCopy, Place: tmp}, true

	case bty.IsFloat():
		if e.Method == "total_cmp" && len(e.Args) == 1 {
			return fb.lowerFloatTotalCmp(base, bty, e), true
		}
		spec, ok := floatFnMethods[e.Method]
		if !ok || len(e.Args) != spec.nargs {
			return Operand{}, false
		}
		elems := []Operand{self}
		for _, a := range e.Args {
			elems = append(elems, fb.coerce(fb.lowerExpr(a, bty), bty))
		}
		rt := bty
		switch spec.res {
		case "bool":
			rt = BoolTy
		case "tup":
			rt = &Type{Kind: TyTuple, Elems: []*Type{bty, bty}}
		}
		tmp := fb.newTemp(rt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "float_fn", Op: e.Method, Elems: elems, Type: rt})
		return Operand{Kind: OpCopy, Place: tmp}, true
	}
	return Operand{}, false
}

// lowerFloatTotalCmp lowers `a.total_cmp(&b)`: the signed-integer order of
// the IEEE total-order keys of both operands.
func (fb *fnBuilder) lowerFloatTotalCmp(base Place, bty *Type, e *syntax.MethodCallExpr) Operand {
	keyTy := I64Ty
	if bty.Kind == TyF32 {
		keyTy = I32Ty
	}
	ordTy := fb.l.resolvePathType(&syntax.Path{Global: true, Segments: []syntax.PathSegment{{Name: "core"}, {Name: "cmp"}, {Name: "Ordering"}}}, fb.mod, nil, nil)
	if ordTy == nil || ordTy.Kind != TyEnum {
		ordTy = I32Ty
	}
	key := func(op Operand) Operand {
		k := fb.newTemp(keyTy)
		fb.emitAssign(k, Rvalue{Kind: RvIntrinsic, Intrinsic: "float_fn", Op: "total_key", Elems: []Operand{op}, Type: keyTy})
		return Operand{Kind: OpCopy, Place: k}
	}
	aOp := key(Operand{Kind: OpCopy, Place: base})
	bP := fb.derefPlaceIfRef(fb.toPlace(fb.lowerExpr(e.Args[0], &Type{Kind: TyRef, Elem: bty})))
	bOp := key(fb.coerce(Operand{Kind: OpCopy, Place: bP}, bty))
	res := fb.newTemp(ordTy)
	emitOrd := func(vidx int, disc int64) {
		if ordTy.Kind == TyEnum {
			fb.emitAssign(res, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: ordTy.Name, VariantIdx: vidx, Type: ordTy})
		} else {
			fb.emitAssign(res, Rvalue{Kind: RvUse, Left: fb.intOp(disc, I32Ty), Type: I32Ty})
		}
	}
	ltBB, geBB, gtBB, eqBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock(), fb.newBlock()
	lt := fb.newTemp(BoolTy)
	fb.emitAssign(lt, Rvalue{Kind: RvBinary, Op: "<", Left: aOp, Right: bOp, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: lt}, Targets: []SwitchTarget{{Value: 1, Target: ltBB}}, Otherwise: geBB})
	fb.cur = ltBB
	emitOrd(0, -1)
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = geBB
	gt := fb.newTemp(BoolTy)
	fb.emitAssign(gt, Rvalue{Kind: RvBinary, Op: ">", Left: aOp, Right: bOp, Type: BoolTy})
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: gt}, Targets: []SwitchTarget{{Value: 1, Target: gtBB}}, Otherwise: eqBB})
	fb.cur = gtBB
	emitOrd(2, 1)
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = eqBB
	emitOrd(1, 0)
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = joinBB
	return Operand{Kind: OpCopy, Place: res}
}
