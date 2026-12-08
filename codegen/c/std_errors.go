package cgen

import (
	"fmt"
	"strings"

	"github.com/TechDufus/go-rust/mir"
)

// intLimits returns the C expressions of t's minimum (as __int128_t) and
// maximum (as __uint128_t).
func intLimits(t *mir.Type) (minExpr, maxExpr string) {
	switch t.Kind {
	case mir.TyU8:
		return "0", "UINT8_MAX"
	case mir.TyU16:
		return "0", "UINT16_MAX"
	case mir.TyU32:
		return "0", "UINT32_MAX"
	case mir.TyU64:
		return "0", "UINT64_MAX"
	case mir.TyUsize:
		return "0", "SIZE_MAX"
	case mir.TyU128:
		return "0", "(~(__uint128_t)0)"
	case mir.TyI8:
		return "INT8_MIN", "INT8_MAX"
	case mir.TyI16:
		return "INT16_MIN", "INT16_MAX"
	case mir.TyI32:
		return "INT32_MIN", "INT32_MAX"
	case mir.TyI64:
		return "INT64_MIN", "INT64_MAX"
	case mir.TyIsize:
		return "PTRDIFF_MIN", "PTRDIFF_MAX"
	}
	return "(-(__int128_t)((((__uint128_t)1) << 127) - 1) - 1)", "((((__uint128_t)1) << 127) - 1)"
}

// msgChoice is a C gr_str expression choosing msgs[k-1] by the 1-based kind
// variable k.
func msgChoice(k string, msgs []string) string {
	var b strings.Builder
	for i, m := range msgs[:len(msgs)-1] {
		fmt.Fprintf(&b, "%s == %d ? gr_str_lit(%s, %d) : ", k, i+1, cQuote(m), len(m))
	}
	last := msgs[len(msgs)-1]
	fmt.Fprintf(&b, "gr_str_lit(%s, %d)", cQuote(last), len(last))
	return "(" + b.String() + ")"
}

// parseErr is the C statement storing parse error kind k (1-based, variable
// name) into the Err of result dst of type rt: a std error struct's kind tag,
// or, while the error is still modelled as a String, rustc's message.
func (e *emitter) parseErr(dst string, rt *mir.Type, k string, errName string) string {
	if rt.Err != nil && rt.Err.Kind == mir.TyStruct {
		if field, _, ok := mir.StdErrorMessages(rt.Err.Name); ok {
			if field == "" {
				return fmt.Sprintf("(%s).is_ok = false;", dst)
			}
			return fmt.Sprintf("(%s).is_ok = false; (%s).u.err.%s.tag = %s - 1;", dst, dst, field, k)
		}
	}
	_, msgs, _ := mir.StdErrorMessages("gr_ty_std__" + errName)
	return fmt.Sprintf("(%s).is_ok = false; (%s).u.err = gr_string_from_str(%s);", dst, dst, msgChoice(k, msgs))
}

// emitParse emits `str::parse::<target>()` / `from_str_radix` of the gr_str
// expression s into result dst of type rt, with Rust's grammar and errors.
func (e *emitter) emitParse(out *strings.Builder, dst, s, radix string, target, rt *mir.Type) {
	k := e.nextTmp()
	ok := func(v string) string {
		return fmt.Sprintf("(%s).is_ok = true; (%s).u.ok = %s;", dst, dst, v)
	}
	switch {
	case target.IsInt():
		minE, maxE := intLimits(target)
		signed := "false"
		if !target.IsUnsignedInt() {
			signed = "true"
		}
		fmt.Fprintf(out, "    { __uint128_t _v = 0; int %s = gr_parse_int(%s, %s, %s, %s, %s, &_v); if (%s) { %s } else { %s } }\n",
			k, s, radix, signed, minE, maxE, k, e.parseErr(dst, rt, k, "ParseIntError"), ok(fmt.Sprintf("(%s)_v", e.cType(target))))
	case target.IsFloat():
		f32 := "false"
		if target.Kind == mir.TyF32 {
			f32 = "true"
		}
		fmt.Fprintf(out, "    { double _v = 0; int %s = gr_parse_float(%s, %s, &_v); if (%s) { %s } else { %s } }\n",
			k, s, f32, k, e.parseErr(dst, rt, k, "ParseFloatError"), ok(fmt.Sprintf("(%s)_v", e.cType(target))))
	case target.Kind == mir.TyBool:
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; int %s = 1; bool _v = false; if (%s.len == 4 && memcmp(%s.ptr, \"true\", 4) == 0) { _v = true; %s = 0; } else if (%s.len == 5 && memcmp(%s.ptr, \"false\", 5) == 0) { %s = 0; } if (%s) { %s } else { %s } }\n",
			ts, s, k, ts, ts, k, ts, ts, k, k, e.parseErr(dst, rt, k, "ParseBoolError"), ok("_v"))
	case target.Kind == mir.TyChar:
		fmt.Fprintf(out, "    { uint32_t _v = 0; int %s = gr_parse_char(%s, &_v); if (%s) { %s } else { %s } }\n",
			k, s, k, e.parseErr(dst, rt, k, "ParseCharError"), ok("_v"))
	case target.Kind == mir.TyString:
		fmt.Fprintf(out, "    %s\n", ok(fmt.Sprintf("gr_string_from_str(%s)", s)))
	default:
		fmt.Fprintf(out, "    gr_panic(\"unsupported parse target %s\");\n", target)
	}
}

// stdErrorDisplay is the C gr_str expression of Display for value v of a
// synthesized std error type ty, or "" when ty is not one.
func stdErrorDisplay(ty *mir.Type, v string) string {
	if ty == nil || ty.Kind != mir.TyStruct {
		return ""
	}
	field, msgs, ok := mir.StdErrorMessages(ty.Name)
	if !ok {
		return ""
	}
	if field == "" {
		return msgChoice("1", msgs)
	}
	return msgChoice(fmt.Sprintf("((%s).%s.tag + 1)", v, field), msgs)
}
