package cgen

import (
	"fmt"
	"strings"

	"github.com/TechDufus/go-rust/interp"
)

// ensureUnicode emits (once) the Unicode tables and helpers behind the char
// classification methods (`is_alphabetic`, `is_numeric`, ..), full case
// mapping (`char::to_uppercase`, `str::to_lowercase`, with Final_Sigma) from
// the interpreter's tables, so both backends agree.
func (e *emitter) ensureUnicode() {
	if e.emittedHelp["gr_uc"] {
		return
	}
	e.emittedHelp["gr_uc"] = true
	var b strings.Builder
	for _, k := range []string{"alphabetic", "numeric", "lowercase", "uppercase", "whitespace", "cased", "case_ignorable"} {
		rs := interp.CharClassRanges(k)
		fmt.Fprintf(&b, "static const uint32_t gr_uc_t_%s[][2] = {", k)
		for i, r := range rs {
			if i%8 == 0 {
				b.WriteString("\n   ")
			}
			fmt.Fprintf(&b, " {0x%X, 0x%X},", r[0], r[1])
		}
		fmt.Fprintf(&b, "\n};\n#define gr_uc_n_%s %d\n", k, len(rs))
	}
	b.WriteString("typedef struct { uint32_t c; uint8_t n; uint32_t m[3]; } gr_uc_map;\n")
	for _, up := range []bool{true, false} {
		name := "lower"
		if up {
			name = "upper"
		}
		ms := interp.CharCaseMappings(up)
		fmt.Fprintf(&b, "static const gr_uc_map gr_uc_m_%s[] = {", name)
		for i, m := range ms {
			if i%3 == 0 {
				b.WriteString("\n   ")
			}
			fmt.Fprintf(&b, " {0x%X, %d, {", m.From, len(m.To))
			for j, r := range m.To {
				if j > 0 {
					b.WriteString(", ")
				}
				fmt.Fprintf(&b, "0x%X", r)
			}
			b.WriteString("}},")
		}
		fmt.Fprintf(&b, "\n};\n#define gr_uc_n_m_%s %d\n", name, len(ms))
	}
	b.WriteString(unicodeHelpersC)
	e.helperDecls.WriteString(b.String())
}

const unicodeHelpersC = `
static bool gr_uc_search(const uint32_t (*t)[2], size_t n, uint32_t c) {
    size_t lo = 0, hi = n;
    while (lo < hi) {
        size_t m = (lo + hi) / 2;
        if (c < t[m][0]) hi = m;
        else if (c > t[m][1]) lo = m + 1;
        else return true;
    }
    return false;
}
static bool gr_uc_alphabetic(uint32_t c) {
    if (c < 0x80) return ((c | 0x20) >= 'a' && (c | 0x20) <= 'z');
    return gr_uc_search(gr_uc_t_alphabetic, gr_uc_n_alphabetic, c);
}
static bool gr_uc_numeric(uint32_t c) {
    if (c < 0x80) return c >= '0' && c <= '9';
    return gr_uc_search(gr_uc_t_numeric, gr_uc_n_numeric, c);
}
static bool gr_uc_alphanumeric(uint32_t c) { return gr_uc_alphabetic(c) || gr_uc_numeric(c); }
static bool gr_uc_lowercase(uint32_t c) {
    if (c < 0x80) return c >= 'a' && c <= 'z';
    return gr_uc_search(gr_uc_t_lowercase, gr_uc_n_lowercase, c);
}
static bool gr_uc_uppercase(uint32_t c) {
    if (c < 0x80) return c >= 'A' && c <= 'Z';
    return gr_uc_search(gr_uc_t_uppercase, gr_uc_n_uppercase, c);
}
static bool gr_uc_whitespace(uint32_t c) {
    if (c < 0x80) return c == ' ' || (c >= 9 && c <= 13);
    return gr_uc_search(gr_uc_t_whitespace, gr_uc_n_whitespace, c);
}
static bool gr_uc_cased(uint32_t c) {
    if (c < 0x80) return (c | 0x20) >= 'a' && (c | 0x20) <= 'z';
    return gr_uc_search(gr_uc_t_cased, gr_uc_n_cased, c);
}
static bool gr_uc_case_ignorable(uint32_t c) {
    if (c < 0x80) return c == '\'' || c == '.' || c == ':' || c == '^' || c == '` + "`" + `';
    return gr_uc_search(gr_uc_t_case_ignorable, gr_uc_n_case_ignorable, c);
}
// gr_uc_case writes the full upper / lower case mapping of c (1 to 3 chars).
static size_t gr_uc_case(uint32_t c, int upper, uint32_t out[3]) {
    if (c < 0x80) {
        out[0] = upper ? ((c >= 'a' && c <= 'z') ? c - 32 : c) : ((c >= 'A' && c <= 'Z') ? c + 32 : c);
        return 1;
    }
    const gr_uc_map *t = upper ? gr_uc_m_upper : gr_uc_m_lower;
    size_t lo = 0, hi = upper ? gr_uc_n_m_upper : gr_uc_n_m_lower;
    while (lo < hi) {
        size_t m = (lo + hi) / 2;
        if (c < t[m].c) hi = m;
        else if (c > t[m].c) lo = m + 1;
        else {
            for (size_t i = 0; i < t[m].n; i++) out[i] = t[m].m[i];
            return t[m].n;
        }
    }
    out[0] = c;
    return 1;
}
static uint32_t gr_uc_decode(gr_str s, size_t i, size_t *n) {
    uint8_t c = (uint8_t)s.ptr[i];
    size_t k = c < 0x80 ? 1 : c < 0xE0 ? 2 : c < 0xF0 ? 3 : 4;
    uint32_t cp = k == 1 ? c : k == 2 ? (c & 0x1F) : k == 3 ? (c & 0x0F) : (c & 0x07);
    for (size_t j = 1; j < k && i + j < s.len; j++) cp = (cp << 6) | ((uint8_t)s.ptr[i + j] & 0x3F);
    *n = k;
    return cp;
}
static gr_string gr_str_uppercase(gr_str s) {
    gr_string r = gr_string_new();
    for (size_t i = 0; i < s.len; ) {
        size_t n;
        uint32_t m[3], cp = gr_uc_decode(s, i, &n);
        size_t k = gr_uc_case(cp, 1, m);
        for (size_t j = 0; j < k; j++) gr_string_push_char(&r, m[j]);
        i += n;
    }
    return r;
}
// Final_Sigma: a capital sigma lowercases to ς after a cased letter (skipping
// case-ignorable ones) and not before one.
static bool gr_uc_final_sigma(gr_str s, size_t i) {
    bool before = false;
    size_t j = i;
    while (j > 0) {
        size_t st = j - 1;
        while (st > 0 && ((uint8_t)s.ptr[st] & 0xC0) == 0x80) st--;
        size_t n;
        uint32_t cp = gr_uc_decode(s, st, &n);
        j = st;
        if (gr_uc_case_ignorable(cp)) continue;
        before = gr_uc_cased(cp);
        break;
    }
    if (!before) return false;
    bool after = false;
    for (size_t k = i + 2; k < s.len; ) {
        size_t n;
        uint32_t cp = gr_uc_decode(s, k, &n);
        k += n;
        if (gr_uc_case_ignorable(cp)) continue;
        after = gr_uc_cased(cp);
        break;
    }
    return !after;
}
static gr_string gr_str_lowercase(gr_str s) {
    gr_string r = gr_string_new();
    for (size_t i = 0; i < s.len; ) {
        size_t n;
        uint32_t cp = gr_uc_decode(s, i, &n);
        if (cp == 0x3A3) {
            gr_string_push_char(&r, gr_uc_final_sigma(s, i) ? 0x3C2 : 0x3C3);
        } else {
            uint32_t m[3];
            size_t k = gr_uc_case(cp, 0, m);
            for (size_t j = 0; j < k; j++) gr_string_push_char(&r, m[j]);
        }
        i += n;
    }
    return r;
}
`
