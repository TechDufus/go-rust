package cgen

import (
	"fmt"
	"strings"

	"github.com/TechDufus/go-rust/interp"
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
		return utf8ErrorDisplay(ty, v)
	}
	if field == "" {
		return msgChoice("1", msgs)
	}
	return msgChoice(fmt.Sprintf("((%s).%s.tag + 1)", v, field), msgs)
}

// utf8ErrorDisplay is the C gr_str of Display for value v of the synthesized
// Utf8Error / FromUtf8Error type ty, or "".
func utf8ErrorDisplay(ty *mir.Type, v string) string {
	if ty == nil || ty.Kind != mir.TyStruct {
		return ""
	}
	switch mir.StdUtf8Error(ty.Name) {
	case 1:
	case 2:
		v = fmt.Sprintf("(%s).f_error", v)
	default:
		return ""
	}
	return fmt.Sprintf("gr_utf8_error_msg((%s).f_valid_up_to, (%s).f_error_len.is_some, (%s).f_error_len.val)", v, v, v)
}

// utf8Err is the C statement storing a UTF-8 validation failure (_vu =
// valid_up_to, error-length variable el: 0 for None) into the Err of result
// dst of type rt. bytes is the C expression of the input Vec for
// FromUtf8Error ("" for Utf8Error); a String error gets rustc's message.
func utf8Err(dst string, rt *mir.Type, el, bytes string) string {
	set := func(e string) string {
		return fmt.Sprintf("%s.f_valid_up_to = _vu; %s.f_error_len.is_some = %s > 0; %s.f_error_len.val = (uint8_t)%s;", e, e, el, e, el)
	}
	if rt.Err != nil && rt.Err.Kind == mir.TyStruct {
		switch mir.StdUtf8Error(rt.Err.Name) {
		case 1:
			return fmt.Sprintf("(%s).is_ok = false; %s", dst, set(fmt.Sprintf("(%s).u.err", dst)))
		case 2:
			return fmt.Sprintf("(%s).is_ok = false; (%s).u.err.f_bytes = %s; %s", dst, dst, bytes, set(fmt.Sprintf("(%s).u.err.f_error", dst)))
		}
	}
	return fmt.Sprintf("(%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_utf8_error_msg(_vu, %s > 0, (uint8_t)%s));", dst, dst, el, el)
}

// ensureDebugEscape emits (once) gr_fmt_debug_str / gr_fmt_debug_char:
// Debug of str and char with char::escape_debug, from the interpreter's
// table of escaped code points.
func (e *emitter) ensureDebugEscape() {
	if e.emittedHelp["gr_fmt_debug_str"] {
		return
	}
	e.emittedHelp["gr_fmt_debug_str"] = true
	var b strings.Builder
	rs := interp.DebugEscapedRanges()
	b.WriteString("static const uint32_t gr_dbgesc_tab[][2] = {")
	for i, r := range rs {
		if i%8 == 0 {
			b.WriteString("\n   ")
		}
		fmt.Fprintf(&b, " {0x%X, 0x%X},", r[0], r[1])
	}
	fmt.Fprintf(&b, "\n};\n")
	fmt.Fprintf(&b, `static bool gr_dbgesc(uint32_t c) {
    size_t lo = 0, hi = %d;
    while (lo < hi) {
        size_t m = (lo + hi) / 2;
        if (c < gr_dbgesc_tab[m][0]) hi = m;
        else if (c > gr_dbgesc_tab[m][1]) lo = m + 1;
        else return true;
    }
    return false;
}
static void gr_dbgesc_push(gr_string *b, uint32_t c, bool in_str) {
    switch (c) {
    case '\n': gr_string_push_cstr(b, "\\n"); return;
    case '\r': gr_string_push_cstr(b, "\\r"); return;
    case '\t': gr_string_push_cstr(b, "\\t"); return;
    case '\\': gr_string_push_cstr(b, "\\\\"); return;
    case 0: gr_string_push_cstr(b, "\\0"); return;
    case '"': gr_string_push_cstr(b, in_str ? "\\\"" : "\""); return;
    case '\'': gr_string_push_cstr(b, in_str ? "'" : "\\'"); return;
    }
    if (gr_dbgesc(c)) {
        char h[16];
        snprintf(h, sizeof(h), "\\u{%%x}", (unsigned)c);
        gr_string_push_cstr(b, h);
        return;
    }
    gr_string_push_char(b, c);
}
static void gr_fmt_debug_str(gr_string *b, gr_str s) {
    gr_string_push_cstr(b, "\"");
    size_t i = 0;
    while (i < s.len) {
        uint8_t c = s.ptr[i];
        size_t n = c < 0x80 ? 1 : c < 0xE0 ? 2 : c < 0xF0 ? 3 : 4;
        uint32_t cp = n == 1 ? c : n == 2 ? (c & 0x1F) : n == 3 ? (c & 0x0F) : (c & 0x07);
        for (size_t k = 1; k < n && i + k < s.len; k++) cp = (cp << 6) | (s.ptr[i + k] & 0x3F);
        gr_dbgesc_push(b, cp, true);
        i += n;
    }
    gr_string_push_cstr(b, "\"");
}
static void gr_fmt_debug_char(gr_string *b, uint32_t c) {
    gr_string_push_cstr(b, "'");
    gr_dbgesc_push(b, c, false);
    gr_string_push_cstr(b, "'");
}
`, len(rs))
	e.helperDecls.WriteString(b.String())
}
