package cgen

import (
	"fmt"
	"strings"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/mir"
)

// ensureEscapeHelpers emits (once) the char/str escape_debug, escape_default
// and escape_unicode helpers. Each appends the escaped text of one code point
// to a gr_string. escape_debug builds on the Debug table (non-printable and
// grapheme-extending code points print as \u{..}); str::escape_debug keeps
// grapheme extenders after the first character as they are.
func (e *emitter) ensureEscapeHelpers() {
	e.ensureDebugEscape()
	if e.emittedHelp["gr_esc_debug_push"] {
		return
	}
	e.emittedHelp["gr_esc_debug_push"] = true
	var b strings.Builder
	rs := interp.GraphemeExtendRanges()
	b.WriteString("static const uint32_t gr_gext_tab[][2] = {")
	for i, r := range rs {
		if i%8 == 0 {
			b.WriteString("\n   ")
		}
		fmt.Fprintf(&b, " {0x%X, 0x%X},", r[0], r[1])
	}
	b.WriteString("\n};\n")
	fmt.Fprintf(&b, `static bool gr_gext(uint32_t c) {
    size_t lo = 0, hi = %d;
    while (lo < hi) {
        size_t m = (lo + hi) / 2;
        if (c < gr_gext_tab[m][0]) hi = m;
        else if (c > gr_gext_tab[m][1]) lo = m + 1;
        else return true;
    }
    return false;
}
static void gr_esc_unicode_push(gr_string *b, uint32_t c) {
    char h[16];
    snprintf(h, sizeof(h), "\\u{%%x}", (unsigned)c);
    gr_string_push_cstr(b, h);
}
static void gr_esc_debug_push(gr_string *b, uint32_t c, bool first) {
    if (c == '\'') { gr_string_push_cstr(b, "\\'"); return; }
    if (!first && gr_gext(c)) { gr_string_push_char(b, c); return; }
    gr_dbgesc_push(b, c, true);
}
static void gr_esc_default_push(gr_string *b, uint32_t c) {
    switch (c) {
    case '\t': gr_string_push_cstr(b, "\\t"); return;
    case '\r': gr_string_push_cstr(b, "\\r"); return;
    case '\n': gr_string_push_cstr(b, "\\n"); return;
    case '\\': case '\'': case '"': gr_string_push_char(b, '\\'); gr_string_push_char(b, c); return;
    }
    if (c >= 0x20 && c <= 0x7E) gr_string_push_char(b, c);
    else gr_esc_unicode_push(b, c);
}
static void gr_esc_push(gr_string *b, uint32_t c, int mode, bool first) {
    if (mode == 0) gr_esc_debug_push(b, c, first);
    else if (mode == 1) gr_esc_default_push(b, c);
    else gr_esc_unicode_push(b, c);
}
`, len(rs))
	e.helperDecls.WriteString(b.String())
}

// emitEscape emits char_escape_* (one code point) and str_escape_* (every
// character of a str) into dst, a String; ok is false for other intrinsics.
func (e *emitter) emitEscape(out *strings.Builder, fn *mir.Function, dst string, rv mir.Rvalue) bool {
	var mode int
	switch strings.TrimPrefix(strings.TrimPrefix(rv.Intrinsic, "char_escape_"), "str_escape_") {
	case "debug":
		mode = 0
	case "default":
		mode = 1
	case "unicode":
		mode = 2
	default:
		return false
	}
	e.ensureEscapeHelpers()
	if strings.HasPrefix(rv.Intrinsic, "char_") {
		fmt.Fprintf(out, "    { %s = gr_string_new(); gr_esc_push(&%s, (uint32_t)(%s), %d, true); }\n", dst, dst, e.emitOp(fn, rv.Elems[0]), mode)
		return true
	}
	fmt.Fprintf(out, "    { gr_str _s = %s; %s = gr_string_new(); size_t _i = 0; bool _first = true; while (_i < _s.len) { uint8_t _c = (uint8_t)_s.ptr[_i]; size_t _n = _c < 0x80 ? 1 : _c < 0xE0 ? 2 : _c < 0xF0 ? 3 : 4; uint32_t _cp = _n == 1 ? _c : _n == 2 ? (_c & 0x1F) : _n == 3 ? (_c & 0x0F) : (_c & 0x07); for (size_t _k = 1; _k < _n && _i + _k < _s.len; _k++) _cp = (_cp << 6) | ((uint8_t)_s.ptr[_i + _k] & 0x3F); gr_esc_push(&%s, _cp, %d, _first); _first = false; _i += _n; } }\n", e.emitOp(fn, rv.Elems[0]), dst, dst, mode)
	return true
}
