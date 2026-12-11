package cgen

import (
	"fmt"
	"strings"

	"github.com/TechDufus/go-rust/mir"
)

// intTyInfo describes an integer MIR type for the C emitter.
type intTyInfo struct {
	ct, uct  string // C types of the integer and of its unsigned counterpart
	bits     int
	signed   bool
	min, max string // C expressions for MIN and MAX
}

func (e *emitter) intInfo(t *mir.Type) intTyInfo {
	in := intTyInfo{ct: e.cType(t), signed: t.IsSignedInt()}
	switch t.Kind {
	case mir.TyI8, mir.TyU8:
		in.bits, in.uct = 8, "uint8_t"
	case mir.TyI16, mir.TyU16:
		in.bits, in.uct = 16, "uint16_t"
	case mir.TyI32, mir.TyU32:
		in.bits, in.uct = 32, "uint32_t"
	case mir.TyI128, mir.TyU128:
		in.bits, in.uct = 128, "unsigned __int128"
	case mir.TyIsize, mir.TyUsize:
		in.bits, in.uct = 64, "size_t"
	default:
		in.bits, in.uct = 64, "uint64_t"
	}
	if in.signed {
		in.min, in.max = e.signedMinExpr(t), e.signedMaxExpr(t)
	} else {
		in.min, in.max = "0", e.unsignedMaxExpr(t)
	}
	return in
}

// intGenCore returns the C statements computing `_v` (and setting `_o` on
// overflow) for the integer operation base on `_a` (self) and `_b` (the
// argument), with the panic messages for division by zero and overflow, and
// the saturated value (empty when the family has no saturating form).
// checked selects the None-on-zero behaviour of the checked_* forms.
func (e *emitter) intGenCore(base string, in intTyInfo, checked bool) (core, zeroMsg, ovMsg, sat string, ok bool) {
	zero := func(msg string) string {
		if checked {
			return "_o = true;"
		}
		return fmt.Sprintf("gr_panic(%q);", msg)
	}
	minChk := "0"
	if in.signed {
		minChk = fmt.Sprintf("(_a == %s && _b == -1)", in.min)
	}
	switch base {
	case "div", "rem", "div_euclid", "rem_euclid":
		isRem := strings.HasPrefix(base, "rem")
		zmsg := "attempt to divide by zero"
		omsg := "attempt to divide with overflow"
		ovVal := "_a"
		if isRem {
			zmsg = "attempt to calculate the remainder with a divisor of zero"
			omsg = "attempt to calculate the remainder with overflow"
			ovVal = "0"
		}
		var body string
		switch {
		case base == "div":
			body = "_v = (" + in.ct + ")(_a / _b);"
		case base == "rem":
			body = "_v = (" + in.ct + ")(_a % _b);"
		case base == "div_euclid" && in.signed:
			body = "_v = (" + in.ct + ")(_a / _b); if (_a % _b < 0) _v = (" + in.ct + ")(_b > 0 ? _v - 1 : _v + 1);"
		case base == "div_euclid":
			body = "_v = (" + in.ct + ")(_a / _b);"
		case in.signed:
			body = "_v = (" + in.ct + ")(_a % _b); if (_v < 0) _v = (" + in.ct + ")(_b < 0 ? _v - _b : _v + _b);"
		default:
			body = "_v = (" + in.ct + ")(_a % _b);"
		}
		if in.signed {
			body = fmt.Sprintf("if (%s) { _o = true; _v = (%s)(%s); } else { %s }", minChk, in.ct, ovVal, body)
		}
		core = fmt.Sprintf("if (_b == 0) { %s } else { %s }", zero(zmsg), body)
		return core, zmsg, omsg, in.max, true
	case "pow":
		core = fmt.Sprintf("if (_b == 0) { _v = 1; } else { %s _x = _a; %s _acc = 1; uint32_t _e = _b; for (;;) { if (_e & 1) { _o |= __builtin_mul_overflow(_acc, _x, &_acc); if (_e == 1) break; } _e /= 2; _o |= __builtin_mul_overflow(_x, _x, &_x); } _v = _acc; }", in.ct, in.ct)
		sat = in.max
		if in.signed {
			sat = fmt.Sprintf("((_a < 0 && (_b & 1)) ? %s : %s)", in.min, in.max)
		}
		return core, "", "attempt to multiply with overflow", sat, true
	case "add_signed", "add_unsigned":
		core = "_o = __builtin_add_overflow(_a, _b, &_v);"
		sat = in.max
		if base == "add_signed" {
			sat = fmt.Sprintf("(_b < 0 ? 0 : %s)", in.max)
		}
		return core, "", "attempt to add with overflow", sat, true
	case "sub_unsigned":
		return "_o = __builtin_sub_overflow(_a, _b, &_v);", "", "attempt to subtract with overflow", in.min, true
	case "neg":
		return "_o = __builtin_sub_overflow((" + in.ct + ")0, _a, &_v);", "", "attempt to negate with overflow", in.max, true
	case "abs":
		core = fmt.Sprintf("if (_a == %s) { _o = true; _v = _a; } else { _v = (%s)(_a < 0 ? -_a : _a); }", in.min, in.ct)
		return core, "", "attempt to negate with overflow", in.max, true
	case "isqrt":
		msg := "argument of integer square root cannot be negative"
		body := fmt.Sprintf("%s _n = (%s)_a; %s _r = 0; %s _bit = (%s)1 << %d; while (_bit > _n) _bit >>= 2; while (_bit != 0) { if (_n >= (%s)(_r + _bit)) { _n = (%s)(_n - (%s)(_r + _bit)); _r = (%s)((_r >> 1) + _bit); } else { _r >>= 1; } _bit >>= 2; } _v = (%s)_r;",
			in.uct, in.uct, in.uct, in.uct, in.uct, in.bits-2, in.uct, in.uct, in.uct, in.uct, in.ct)
		if in.signed {
			core = fmt.Sprintf("if (_a < 0) { %s } else { %s }", zero(msg), body)
		} else {
			core = body
		}
		return core, msg, "", "", true
	case "signum":
		return "_v = (" + in.ct + ")((_a > 0) - (_a < 0));", "", "", "", true
	case "midpoint":
		switch {
		case !in.signed:
			core = fmt.Sprintf("_v = (%s)((_a & _b) + ((_a ^ _b) >> 1));", in.ct)
		case in.bits < 128:
			core = fmt.Sprintf("_v = (%s)(((__int128)_a + (__int128)_b) / 2);", in.ct)
		default:
			core = "__int128 _s; if (!__builtin_add_overflow(_a, _b, &_s)) { _v = _s / 2; } else { unsigned __int128 _w = (unsigned __int128)_s; if (_a > 0) { _v = (__int128)(_w >> 1); } else { _w = (unsigned __int128)0 - _w; _v = (__int128)((unsigned __int128)0 - (_w >> 1)); } }"
		}
		return core, "", "", "", true
	case "next_multiple_of":
		zmsg := "attempt to calculate the remainder with a divisor of zero"
		core = fmt.Sprintf("if (_b == 0) { %s } else { %s _r = (%s)(_a %% _b); if (_r == 0) { _v = _a; } else { _o = __builtin_add_overflow(_a, (%s)(_b - _r), &_v); } }", zero(zmsg), in.ct, in.ct, in.ct)
		return core, zmsg, "attempt to add with overflow", "", true
	case "ilog":
		zmsg := "argument of integer logarithm must be positive"
		cond := "_a == 0"
		if in.signed {
			cond = "_a <= 0"
		}
		core = fmt.Sprintf("if (%s) { %s } else if (_b < 2) { %s } else { %s _n = _a; uint32_t _c = 0; while (_n >= _b) { _n = (%s)(_n / _b); _c++; } _v = _c; }",
			cond, zero(zmsg), zero("base of integer logarithm must be at least 2"), in.ct, in.ct)
		return core, zmsg, "", "", true
	}
	return "", "", "", "", false
}

// emitIntGen emits the integer-method family named by rv.Op, selected by its
// checked_ / wrapping_ / overflowing_ / saturating_ prefix (none: the
// panicking form). Operands: self, then the argument when the method has one.
func (e *emitter) emitIntGen(out *strings.Builder, fn *mir.Function, dst string, rv mir.Rvalue) error {
	name := rv.Op
	mode := ""
	for _, p := range []string{"checked_", "wrapping_", "overflowing_", "saturating_"} {
		if strings.HasPrefix(name, p) {
			mode, name = strings.TrimSuffix(p, "_"), strings.TrimPrefix(name, p)
			break
		}
	}
	selfTy := rv.Elems[0].Type()
	in := e.intInfo(selfTy)
	core, _, ovMsg, sat, ok := e.intGenCore(name, in, mode == "checked")
	if !ok {
		return fmt.Errorf("cgen: unsupported int method `%s`", rv.Op)
	}
	var valTy *mir.Type
	switch {
	case mode == "checked":
		valTy = rv.Type.Elem
	case mode == "overflowing":
		valTy = rv.Type.Elems[0]
	default:
		valTy = rv.Type
	}
	decl := fmt.Sprintf("%s _a = %s; ", in.ct, e.emitOp(fn, rv.Elems[0]))
	if len(rv.Elems) > 1 {
		decl += fmt.Sprintf("%s _b = %s; ", e.cType(rv.Elems[1].Type()), e.emitOp(fn, rv.Elems[1]))
	}
	decl += fmt.Sprintf("%s _v = 0; bool _o = false; ", e.cType(valTy))
	var fin string
	switch mode {
	case "checked":
		fin = fmt.Sprintf("if (_o) { (%s).is_some = false; } else { (%s).is_some = true; (%s).val = _v; }", dst, dst, dst)
	case "wrapping":
		fin = fmt.Sprintf("%s = _v;", dst)
	case "overflowing":
		fin = fmt.Sprintf("(%s).f0 = _v; (%s).f1 = _o;", dst, dst)
	case "saturating":
		if sat == "" {
			return fmt.Errorf("cgen: unsupported int method `%s`", rv.Op)
		}
		fin = fmt.Sprintf("if (_o) _v = (%s)(%s); %s = _v;", e.cType(valTy), sat, dst)
	default:
		if ovMsg != "" && e.debugOverflow {
			fin = fmt.Sprintf("if (_o) gr_panic(%q); %s = _v;", ovMsg, dst)
		} else {
			fin = fmt.Sprintf("%s = _v;", dst)
		}
	}
	fmt.Fprintf(out, "    { %s%s %s }\n", decl, core, fin)
	return nil
}

// derefFmtArg is the C expression of a format argument (a width or precision
// count) with its references stripped.
func (e *emitter) derefFmtArg(fn *mir.Function, op mir.Operand) string {
	s := e.emitOp(fn, op)
	for t := op.Type(); t != nil && t.Kind == mir.TyRef; t = t.Elem {
		s = "(*(" + s + "))"
	}
	return s
}

// floatFnLibm maps a float method name to the libm function of the same
// semantics (f32 forms add an `f` suffix).
var floatFnLibm = map[string]string{
	"trunc": "trunc", "asin": "asin", "acos": "acos", "atan": "atan",
	"sinh": "sinh", "cosh": "cosh", "acosh": "acosh",
	"log10": "log10", "log2": "log2", "exp2": "exp2", "cbrt": "cbrt",
	"exp_m1": "expm1", "ln_1p": "log1p", "round_ties_even": "rint",
	"sqrt": "sqrt", "floor": "floor", "ceil": "ceil", "round": "round",
	"exp": "exp", "ln": "log", "sin": "sin", "cos": "cos", "tan": "tan", "tanh": "tanh",
}

// emitFloatFn emits the float-method family named by rv.Op.
func (e *emitter) emitFloatFn(out *strings.Builder, fn *mir.Function, dst string, rv mir.Rvalue) error {
	f32 := rv.Elems[0].Type().Kind == mir.TyF32
	sfx := ""
	if f32 {
		sfx = "f"
	}
	ct := e.cType(rv.Elems[0].Type())
	a := e.emitOp(fn, rv.Elems[0])
	if cfn, ok := floatFnLibm[rv.Op]; ok {
		if rv.Op == "cbrt" {
			// glibc's cbrt is off by an ulp for some inputs; std's libm is
			// correctly rounded. Evaluate in long double, round once.
			fmt.Fprintf(out, "    %s = (%s)cbrtl((long double)(%s));\n", dst, ct, a)
		} else {
			fmt.Fprintf(out, "    %s = %s%s(%s);\n", dst, cfn, sfx, a)
		}
		return nil
	}
	switch rv.Op {
	// std defines these in terms of ln / ln_1p, not libm's asinh & co.
	case "asinh":
		fmt.Fprintf(out, "    { %s _x = %s; %s _ax = fabs%s(_x); %s _ix = 1 / _ax; %s = copysign%s(log1p%s(_ax + (_ax / (hypot%s(1, _ix) + _ix))), _x); }\n", ct, a, ct, sfx, ct, dst, sfx, sfx, sfx)
	case "atanh":
		fmt.Fprintf(out, "    { %s _x = %s; %s = (%s)0.5 * log1p%s((2 * _x) / (1 - _x)); }\n", ct, a, dst, ct, sfx)
	case "recip":
		fmt.Fprintf(out, "    %s = (%s)1 / (%s);\n", dst, ct, a)
	case "fract":
		fmt.Fprintf(out, "    { %s _x = %s; %s = _x - trunc%s(_x); }\n", ct, a, dst, sfx)
	case "signum":
		fmt.Fprintf(out, "    { %s _x = %s; %s = isnan(_x) ? _x : copysign%s((%s)1, _x); }\n", ct, a, dst, sfx, ct)
	case "to_degrees":
		if f32 {
			fmt.Fprintf(out, "    %s = (%s) * 57.2957795130823208767981548141051703f;\n", dst, a)
		} else {
			fmt.Fprintf(out, "    %s = (%s) * (180.0 / 3.14159265358979323846264338327950288);\n", dst, a)
		}
	case "to_radians":
		if f32 {
			fmt.Fprintf(out, "    %s = (%s) * (3.14159274101257324219f / 180.0f);\n", dst, a)
		} else {
			fmt.Fprintf(out, "    %s = (%s) * (3.14159265358979323846264338327950288 / 180.0);\n", dst, a)
		}
	case "is_normal":
		fmt.Fprintf(out, "    %s = isnormal(%s) != 0;\n", dst, a)
	case "is_subnormal":
		fmt.Fprintf(out, "    %s = fpclassify(%s) == FP_SUBNORMAL;\n", dst, a)
	case "mul_add":
		fmt.Fprintf(out, "    %s = fma%s(%s, %s, %s);\n", dst, sfx, a, e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2]))
	case "log":
		fmt.Fprintf(out, "    %s = log%s(%s) / log%s(%s);\n", dst, sfx, a, sfx, e.emitOp(fn, rv.Elems[1]))
	case "sin_cos":
		fmt.Fprintf(out, "    { %s _x = %s; (%s).f0 = sin%s(_x); (%s).f1 = cos%s(_x); }\n", ct, a, dst, sfx, dst, sfx)
	case "total_key":
		// Rust's total_cmp ordering key: the bits, with the magnitude bits
		// flipped for negative values, compared as signed integers.
		if f32 {
			fmt.Fprintf(out, "    { float _x = %s; int32_t _b; memcpy(&_b, &_x, 4); _b ^= (int32_t)(((uint32_t)(_b >> 31)) >> 1); %s = _b; }\n", a, dst)
		} else {
			fmt.Fprintf(out, "    { double _x = %s; int64_t _b; memcpy(&_b, &_x, 8); _b ^= (int64_t)(((uint64_t)(_b >> 63)) >> 1); %s = _b; }\n", a, dst)
		}
	case "midpoint":
		b := e.emitOp(fn, rv.Elems[1])
		lo, hi := "2.2250738585072014e-308 * 2.0", "1.7976931348623157e308 / 2.0"
		if f32 {
			lo, hi = "1.17549435e-38f * 2.0f", "3.40282347e38f / 2.0f"
		}
		half := "2.0"
		if f32 {
			half = "2.0f"
		}
		fmt.Fprintf(out, "    { %s _a = %s, _b = %s; %s _lo = %s, _hi = %s; %s _aa = fabs%s(_a), _ab = fabs%s(_b); if (_aa <= _hi && _ab <= _hi) { %s = (_a + _b) / %s; } else if (_aa < _lo) { %s = _a + (_b / %s); } else if (_ab < _lo) { %s = (_a / %s) + _b; } else { %s = (_a / %s) + (_b / %s); } }\n",
			ct, a, b, ct, lo, hi, ct, sfx, sfx, dst, half, dst, half, dst, half, dst, half, half)
	default:
		return fmt.Errorf("cgen: unsupported float method `%s`", rv.Op)
	}
	return nil
}
