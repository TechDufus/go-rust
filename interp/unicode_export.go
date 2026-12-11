package interp

import "unicode"

// CharClassRanges returns the inclusive code point ranges of a char property
// as the interpreter's char methods define it (the native backend embeds
// them): alphabetic, numeric, lowercase, uppercase, whitespace, cased and
// case_ignorable.
func CharClassRanges(kind string) [][2]rune {
	var f func(rune) bool
	switch kind {
	case "alphabetic":
		f = chAlphabetic
	case "numeric":
		f = chNumeric
	case "lowercase":
		f = chLowercase
	case "uppercase":
		f = chUppercase
	case "whitespace":
		f = unicode.IsSpace
	case "cased":
		f = chCased
	case "case_ignorable":
		f = chCaseIgnorable
	default:
		return nil
	}
	var out [][2]rune
	for r := rune(0x80); r <= unicode.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		if !f(r) {
			continue
		}
		if n := len(out); n > 0 && out[n-1][1] == r-1 {
			out[n-1][1] = r
		} else {
			out = append(out, [2]rune{r, r})
		}
	}
	return out
}

// CaseMapping is a non-ASCII character and its full upper- or lower-case
// mapping.
type CaseMapping struct {
	From rune
	To   []rune
}

// CharCaseMappings lists the non-ASCII characters whose full upper (or
// lower) case mapping differs from themselves, in code point order.
func CharCaseMappings(upper bool) []CaseMapping {
	var out []CaseMapping
	for r := rune(0x80); r <= unicode.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		var s string
		if upper {
			s = chUpper(r)
		} else {
			s = chLower(r)
		}
		if s == string(r) {
			continue
		}
		out = append(out, CaseMapping{From: r, To: []rune(s)})
	}
	return out
}
