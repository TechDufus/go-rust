package interp

import (
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/TechDufus/go-rust/syntax"
)

// ---------------------------------------------------------------------------
// Patterns (char, &str, &[char], closures)

const (
	patChar = iota
	patStr
	patSet
	patFn
)

type strPat struct {
	kind int
	r    rune
	s    string
	set  []rune
	f    Value
	in   *Interp
	pos  syntax.Pos
}

func (in *Interp) strPattern(v Value, pos syntax.Pos) *strPat {
	d := deref(v)
	switch d.T {
	case VChar:
		return &strPat{kind: patChar, r: d.Char()}
	case VStr, VString:
		return &strPat{kind: patStr, s: d.Str()}
	case VArray, VSlice, VVec:
		e := d.List().E
		set := make([]rune, len(e))
		for i, x := range e {
			set[i] = deref(x).Char()
		}
		return &strPat{kind: patSet, set: set}
	case VFn:
		return &strPat{kind: patFn, f: d, in: in, pos: pos}
	}
	fail(pos, "the trait bound `%s: Pattern` is not satisfied", in.typeName(d))
	return nil
}

func (p *strPat) matchRune(r rune) bool {
	switch p.kind {
	case patChar:
		return r == p.r
	case patSet:
		for _, x := range p.set {
			if x == r {
				return true
			}
		}
		return false
	}
	return deref(p.in.callValue(p.f, []Value{charV(r)}, boolTy, p.pos)).N != 0
}

// next finds the first match starting at or after byte offset from.
func (p *strPat) next(s string, from int) (int, int, bool) {
	switch p.kind {
	case patStr:
		if p.s == "" {
			return from, from, true
		}
		i := strings.Index(s[from:], p.s)
		if i < 0 {
			return 0, 0, false
		}
		return from + i, from + i + len(p.s), true
	case patChar:
		enc := string(p.r)
		i := strings.Index(s[from:], enc)
		if i < 0 {
			return 0, 0, false
		}
		return from + i, from + i + len(enc), true
	}
	for i := from; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		if p.matchRune(r) {
			return i, i + w, true
		}
		i += w
	}
	return 0, 0, false
}

// prev finds the last match ending at or before byte offset to.
func (p *strPat) prev(s string, to int) (int, int, bool) {
	switch p.kind {
	case patStr:
		if p.s == "" {
			return to, to, true
		}
		i := strings.LastIndex(s[:to], p.s)
		if i < 0 {
			return 0, 0, false
		}
		return i, i + len(p.s), true
	case patChar:
		enc := string(p.r)
		i := strings.LastIndex(s[:to], enc)
		if i < 0 {
			return 0, 0, false
		}
		return i, i + len(enc), true
	}
	for i := to; i > 0; {
		r, w := utf8.DecodeLastRuneInString(s[:i])
		if p.matchRune(r) {
			return i - w, i, true
		}
		i -= w
	}
	return 0, 0, false
}

// forward calls f for every non-overlapping match, left to right.
func (p *strPat) forward(s string, f func(a, b int) bool) {
	i := 0
	for i <= len(s) {
		a, b, ok := p.next(s, i)
		if !ok || !f(a, b) {
			return
		}
		if a == b {
			if a >= len(s) {
				return
			}
			_, w := utf8.DecodeRuneInString(s[a:])
			i = a + w
		} else {
			i = b
		}
	}
}

// backward calls f for every non-overlapping match, right to left.
func (p *strPat) backward(s string, f func(a, b int) bool) {
	to := len(s)
	for to >= 0 {
		a, b, ok := p.prev(s, to)
		if !ok || !f(a, b) {
			return
		}
		if a == b {
			if a == 0 {
				return
			}
			_, w := utf8.DecodeLastRuneInString(s[:a])
			to = a - w
		} else {
			to = a
		}
	}
}

// prefixLen is the length of the match anchored at the start, or -1.
func (p *strPat) prefixLen(s string) int {
	if p.kind == patStr {
		if strings.HasPrefix(s, p.s) {
			return len(p.s)
		}
		return -1
	}
	if s == "" {
		return -1
	}
	r, w := utf8.DecodeRuneInString(s)
	if p.matchRune(r) {
		return w
	}
	return -1
}

// suffixLen is the length of the match anchored at the end, or -1.
func (p *strPat) suffixLen(s string) int {
	if p.kind == patStr {
		if strings.HasSuffix(s, p.s) {
			return len(p.s)
		}
		return -1
	}
	if s == "" {
		return -1
	}
	r, w := utf8.DecodeLastRuneInString(s)
	if p.matchRune(r) {
		return w
	}
	return -1
}

// ---------------------------------------------------------------------------
// String helpers

// strOwned builds a String with capacity equal to its length.
func strOwned(s string) Value {
	b := make([]byte, len(s))
	copy(b, s)
	return stringBV(b)
}

func strMaxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// strGrow reserves room for n more bytes with Vec's amortized growth.
func strGrow(sb *StrBuf, n int, exact bool) {
	need := len(sb.B) + n
	if need <= cap(sb.B) {
		return
	}
	nc := need
	if !exact {
		nc = strMaxInt(strMaxInt(2*cap(sb.B), need), 8)
	}
	nb := make([]byte, len(sb.B), nc)
	copy(nb, sb.B)
	sb.B = nb
}

func strAppend(sb *StrBuf, s string) {
	strGrow(sb, len(s), false)
	sb.B = append(sb.B, s...)
}

func strAppendRune(sb *StrBuf, r rune) {
	strGrow(sb, utf8.RuneLen(r), false)
	sb.B = utf8.AppendRune(sb.B, r)
}

func strList(parts []string) Value {
	e := make([]Value, len(parts))
	for i, p := range parts {
		e[i] = strV(p)
	}
	return iterV(newSliceIter(e, iterValue))
}

func strArg(args []Value, i int) string { return deref(args[i]).Str() }

func strLines(s string) []string {
	var out []string
	for len(s) > 0 {
		i := strings.IndexByte(s, '\n')
		var line string
		if i < 0 {
			line, s = s, ""
		} else {
			line, s = s[:i], s[i+1:]
			line = strings.TrimSuffix(line, "\r")
		}
		out = append(out, line)
	}
	return out
}

func strFields(s string, isSpace func(rune) bool) []string {
	var out []string
	start := -1
	for i, r := range s {
		if isSpace(r) {
			if start >= 0 {
				out = append(out, s[start:i])
				start = -1
			}
		} else if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		out = append(out, s[start:])
	}
	return out
}

func chAsciiSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\x0c'
}

// ---------------------------------------------------------------------------
// Character classification and case mapping (Rust semantics)

func chAlphabetic(r rune) bool {
	if r < 128 {
		return r|0x20 >= 'a' && r|0x20 <= 'z'
	}
	return unicode.IsLetter(r) || unicode.Is(unicode.Nl, r) || unicode.Is(unicode.Other_Alphabetic, r)
}

func chNumeric(r rune) bool {
	if r < 128 {
		return r >= '0' && r <= '9'
	}
	return unicode.IsNumber(r)
}

func chLowercase(r rune) bool {
	if r < 128 {
		return r >= 'a' && r <= 'z'
	}
	return unicode.IsLower(r) || unicode.Is(unicode.Other_Lowercase, r)
}

func chUppercase(r rune) bool {
	if r < 128 {
		return r >= 'A' && r <= 'Z'
	}
	return unicode.IsUpper(r) || unicode.Is(unicode.Other_Uppercase, r)
}

func chUpper(r rune) string {
	if r < 128 {
		if r >= 'a' && r <= 'z' {
			r -= 32
		}
		return string(r)
	}
	if s, ok := chUpperTable[r]; ok {
		return s
	}
	return string(r)
}

func chLower(r rune) string {
	if r < 128 {
		if r >= 'A' && r <= 'Z' {
			r += 32
		}
		return string(r)
	}
	if r == 0x130 {
		return "i\u0307"
	}
	return string(unicode.ToLower(r))
}

func chCased(r rune) bool { return chLowercase(r) || chUppercase(r) || unicode.IsTitle(r) }

func chCaseIgnorable(r rune) bool {
	if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf, unicode.Lm, unicode.Sk) {
		return true
	}
	return strings.ContainsRune("'.:^`\u00a8\u00ad\u00af\u00b4\u00b7\u00b8\u2018\u2019\u2024\u2027\ufe13\ufe52\ufe55\uff07\uff0e\uff1a", r)
}

func strToUpper(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		sb.WriteString(chUpper(r))
	}
	return sb.String()
}

func strToLower(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for i, r := range s {
		if r != 'Σ' {
			sb.WriteString(chLower(r))
			continue
		}
		before := false
		for _, x := range reverseRunes(s[:i]) {
			if chCaseIgnorable(x) {
				continue
			}
			before = chCased(x)
			break
		}
		after := false
		for _, x := range s[i+2:] {
			if chCaseIgnorable(x) {
				continue
			}
			after = chCased(x)
			break
		}
		if before && !after {
			sb.WriteString("ς")
		} else {
			sb.WriteString("σ")
		}
	}
	return sb.String()
}

func reverseRunes(s string) []rune {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return r
}

func chEscapeDefault(r rune) string {
	switch r {
	case '\t':
		return `\t`
	case '\r':
		return `\r`
	case '\n':
		return `\n`
	case '\'', '"', '\\':
		return `\` + string(r)
	}
	if r >= 0x20 && r <= 0x7e {
		return string(r)
	}
	return chEscapeUnicode(r)
}

func chEscapeUnicode(r rune) string {
	const hexd = "0123456789abcdef"
	n := 1
	for x := r >> 4; x > 0; x >>= 4 {
		n++
	}
	b := make([]byte, 0, n+4)
	b = append(b, '\\', 'u', '{')
	for i := n - 1; i >= 0; i-- {
		b = append(b, hexd[(r>>(4*uint(i)))&0xf])
	}
	return string(append(b, '}'))
}

// chGraphemeExtend is the Grapheme_Extend property.
func chGraphemeExtend(r rune) bool {
	return r >= 0x300 && (unicode.In(r, unicode.Mn, unicode.Me) || unicode.Is(unicode.Other_Grapheme_Extend, r))
}

// chEscapedDebug reports whether char::escape_debug renders r as \u{..}:
// the character is not printable or is a grapheme extender.
func chEscapedDebug(r rune) bool {
	lo, hi := 0, len(chEscapedRanges)
	for lo < hi {
		m := (lo + hi) / 2
		switch {
		case r < chEscapedRanges[m][0]:
			hi = m
		case r > chEscapedRanges[m][1]:
			lo = m + 1
		default:
			return true
		}
	}
	return false
}

// DebugEscapedRanges are the inclusive code point ranges char::escape_debug
// renders as \u{..} (shared with the native backend).
func DebugEscapedRanges() [][2]rune { return chEscapedRanges[:] }

// strEscapeDebug is str::escape_debug: only the first character escapes
// grapheme extenders.
func strEscapeDebug(s string) string {
	var sb strings.Builder
	for i, r := range s {
		if i > 0 && chGraphemeExtend(r) {
			sb.WriteRune(r)
			continue
		}
		sb.WriteString(chEscapeDebug(r))
	}
	return sb.String()
}

// chEscapeDebug is char::escape_debug (both quote kinds are escaped).
func chEscapeDebug(r rune) string {
	switch r {
	case '\'':
		return `\'`
	case '"':
		return `\"`
	}
	return escapeDebug(string(r), true)
}

// ---------------------------------------------------------------------------
// Iterators

// charsIter is str::Chars / str::CharIndices (also the char case-mapping and
// escape iterators, which display as their remaining text).
type charsIter struct {
	s    string
	i, j int
	idx  bool
}

func strNewChars(s string) Value { return iterV(&charsIter{s: s, j: len(s)}) }

func (c *charsIter) Next(in *Interp, want *Ty) (Value, bool) {
	if c.i >= c.j {
		return Value{}, false
	}
	r, w := utf8.DecodeRuneInString(c.s[c.i:c.j])
	at := c.i
	c.i += w
	if c.idx {
		return tupleV(usizeV(at), charV(r)), true
	}
	return charV(r), true
}

func (c *charsIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	if c.i >= c.j {
		return Value{}, false
	}
	r, w := utf8.DecodeLastRuneInString(c.s[c.i:c.j])
	c.j -= w
	if c.idx {
		return tupleV(usizeV(c.j), charV(r)), true
	}
	return charV(r), true
}

func (c *charsIter) Len() int { return utf8.RuneCountInString(c.s[c.i:c.j]) }

func (c *charsIter) cloneIt() Iter { d := *c; return &d }

func (c *charsIter) rest() string { return c.s[c.i:c.j] }

// display lets `{}` print the remaining characters of ToUppercase and
// friends.
func (o *IterObj) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	if c, ok := o.it.(*charsIter); ok {
		pad(sb, c.rest(), st, '<')
		return
	}
	fail(pos, "`Iter` doesn't implement `std::fmt::Display`")
}

type bytesIter struct {
	s    string
	i, j int
}

func (b *bytesIter) Next(in *Interp, want *Ty) (Value, bool) {
	if b.i >= b.j {
		return Value{}, false
	}
	b.i++
	return uintV(U8, uint64(b.s[b.i-1])), true
}

func (b *bytesIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	if b.i >= b.j {
		return Value{}, false
	}
	b.j--
	return uintV(U8, uint64(b.s[b.j])), true
}

func (b *bytesIter) Len() int { return b.j - b.i }

func (b *bytesIter) cloneIt() Iter { d := *b; return &d }

// asBytes cache: `s.as_bytes()[i]` in a loop must not rebuild the slice.
var (
	asBytesMu    sync.Mutex
	asBytesKey   string
	asBytesElems []Value
)

func strBytesList(s string) []Value {
	if len(s) >= 64 {
		asBytesMu.Lock()
		if asBytesElems != nil && asBytesKey == s {
			e := asBytesElems
			asBytesMu.Unlock()
			return e
		}
		asBytesMu.Unlock()
	}
	e := make([]Value, len(s))
	for i := 0; i < len(s); i++ {
		e[i] = uintV(U8, uint64(s[i]))
	}
	if len(s) >= 64 {
		asBytesMu.Lock()
		asBytesKey, asBytesElems = strings.Clone(s), e
		asBytesMu.Unlock()
	}
	return e
}

// ---------------------------------------------------------------------------
// UTF-8 validation

// Utf8Error is std::str::Utf8Error.
type Utf8Error struct {
	validUpTo int
	errLen    int // 0: unexpected end of input
}

func (*Utf8Error) TypeName() string { return "Utf8Error" }

func (e *Utf8Error) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	pad(sb, e.message(), st, '<')
}

func (e *Utf8Error) message() string {
	if e.errLen > 0 {
		return "invalid utf-8 sequence of " + itoa(e.errLen) + " bytes from index " + itoa(e.validUpTo)
	}
	return "incomplete utf-8 byte sequence from index " + itoa(e.validUpTo)
}

func (e *Utf8Error) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	in.debugNamed(sb, "Utf8Error", []string{"valid_up_to", "error_len"}, []Value{usizeV(e.validUpTo), e.errLenValue()}, st, pos)
}

func (e *Utf8Error) errLenValue() Value {
	if e.errLen == 0 {
		return noneV()
	}
	return someV(usizeV(e.errLen))
}

func (e *Utf8Error) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(other).R.(*Utf8Error)
	return ok && *o == *e, true
}

func (e *Utf8Error) clone(in *Interp, pos syntax.Pos) Value { return nativeV(e) }

// FromUtf8Error is std::string::FromUtf8Error.
type FromUtf8Error struct {
	bytes []byte
	err   *Utf8Error
}

func (*FromUtf8Error) TypeName() string { return "FromUtf8Error" }

func (e *FromUtf8Error) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	pad(sb, e.err.message(), st, '<')
}

func (e *FromUtf8Error) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	in.debugNamed(sb, "FromUtf8Error", []string{"bytes", "error"}, []Value{strBytesToVec(e.bytes), nativeV(e.err)}, st, pos)
}

func (e *FromUtf8Error) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(other).R.(*FromUtf8Error)
	return ok && string(o.bytes) == string(e.bytes) && *o.err == *e.err, true
}

func (e *FromUtf8Error) clone(in *Interp, pos syntax.Pos) Value { return nativeV(e) }

// debugNamed renders a derived-style Debug of a struct with named fields.
func (in *Interp) debugNamed(sb *strings.Builder, name string, fields []string, vals []Value, st *fmtState, pos syntax.Pos) {
	sb.WriteString(name)
	if st.alt {
		sb.WriteString(" {\n")
		for i, f := range fields {
			var inner strings.Builder
			in.debug(&inner, vals[i], st, pos)
			sb.WriteString(indent(f + ": " + inner.String()))
			sb.WriteString(",\n")
		}
		sb.WriteString("}")
		return
	}
	sb.WriteString(" { ")
	for i, f := range fields {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(f + ": ")
		in.debug(sb, vals[i], st, pos)
	}
	sb.WriteString(" }")
}

func strBytesToVec(b []byte) Value {
	e := make([]Value, len(b))
	for i, x := range b {
		e[i] = uintV(U8, uint64(x))
	}
	return vecV(e)
}

func utf8Width(c byte) int {
	switch {
	case c >= 0xC2 && c <= 0xDF:
		return 2
	case c >= 0xE0 && c <= 0xEF:
		return 3
	case c >= 0xF0 && c <= 0xF4:
		return 4
	}
	return 0
}

// utf8Check validates b the way core::str::from_utf8 does.
func utf8Check(b []byte) (upTo, errLen int, ok bool) {
	i := 0
	for i < len(b) {
		c := b[i]
		if c < 0x80 {
			i++
			continue
		}
		w := utf8Width(c)
		get := func(k int) (byte, bool) {
			if i+k < len(b) {
				return b[i+k], true
			}
			return 0, false
		}
		cont := func(x byte) bool { return int8(x) < -64 }
		switch w {
		case 2:
			b1, has := get(1)
			if !has {
				return i, 0, false
			}
			if !cont(b1) {
				return i, 1, false
			}
		case 3:
			b1, has := get(1)
			if !has {
				return i, 0, false
			}
			okFirst := c == 0xE0 && b1 >= 0xA0 && b1 <= 0xBF ||
				c >= 0xE1 && c <= 0xEC && b1 >= 0x80 && b1 <= 0xBF ||
				c == 0xED && b1 >= 0x80 && b1 <= 0x9F ||
				c >= 0xEE && c <= 0xEF && b1 >= 0x80 && b1 <= 0xBF
			if !okFirst {
				return i, 1, false
			}
			b2, has := get(2)
			if !has {
				return i, 0, false
			}
			if !cont(b2) {
				return i, 2, false
			}
		case 4:
			b1, has := get(1)
			if !has {
				return i, 0, false
			}
			okFirst := c == 0xF0 && b1 >= 0x90 && b1 <= 0xBF ||
				c >= 0xF1 && c <= 0xF3 && b1 >= 0x80 && b1 <= 0xBF ||
				c == 0xF4 && b1 >= 0x80 && b1 <= 0x8F
			if !okFirst {
				return i, 1, false
			}
			b2, has := get(2)
			if !has {
				return i, 0, false
			}
			if !cont(b2) {
				return i, 2, false
			}
			b3, has := get(3)
			if !has {
				return i, 0, false
			}
			if !cont(b3) {
				return i, 3, false
			}
		default:
			return i, 1, false
		}
		i += w
	}
	return len(b), 0, true
}

func utf8Lossy(b []byte) string {
	var sb strings.Builder
	for len(b) > 0 {
		upTo, errLen, ok := utf8Check(b)
		sb.Write(b[:upTo])
		if ok {
			break
		}
		sb.WriteString("\uFFFD")
		if errLen == 0 {
			break
		}
		b = b[upTo+errLen:]
	}
	return sb.String()
}

func (in *Interp) bytesOf(v Value, pos syntax.Pos) []byte {
	v = deref(v)
	if v.T == VStr || v.T == VString {
		return []byte(v.Str())
	}
	e := in.elemsOf(v, pos)
	b := make([]byte, len(e))
	for i, x := range e {
		b[i] = byte(deref(x).N)
	}
	return b
}

func (in *Interp) strFromUtf8(b []byte) Value {
	upTo, errLen, ok := utf8Check(b)
	if !ok {
		return errV2(nativeV(&Utf8Error{validUpTo: upTo, errLen: errLen}))
	}
	return okV(strV(string(b)))
}

// ---------------------------------------------------------------------------
// parse

func (in *Interp) parseTarget(c *callCtx) *Ty {
	if c.turbo != nil && len(c.turbo.Args) > 0 && c.turbo.Args[0].Type != nil && c.fr != nil {
		return in.resolveTy(c.turbo.Args[0].Type, c.fr)
	}
	if c.want.known() && c.want.Def == resultDef {
		return c.want.arg(0)
	}
	return nil
}

func (in *Interp) strParse(s string, t *Ty, c *callCtx) Value {
	if !t.known() {
		// Unknown target: produce untyped numbers that later coerce.
		if v, e := parseIntStr(s, I64, 10); e < 0 {
			v.K = uint8(IUnk)
			return okV(v)
		}
		if f, ok := parseFloatStr(s, F64); ok {
			return okV(floatV(FUnk, f))
		}
		return in.parseIntResult(s, I64, 10)
	}
	d := t.Def
	switch {
	case d.IntK != IUnk:
		return in.parseIntResult(s, d.IntK, 10)
	case d.FloatK != 0:
		return in.parseFloatResult(s, d.FloatK)
	case d == boolDef:
		return numParseBoolResult(s)
	case d == charDef:
		return strParseCharResult(s)
	case d == stringDef:
		return okV(strOwned(s))
	}
	return in.callAssocValues(&assocItem{Ty: t, Name: "from_str"}, []Value{strV(s)}, c.fr, c.want, c.pos)
}

func strParseCharResult(s string) Value {
	if s == "" {
		return errV2(nativeV(&ParseCharError{empty: true}))
	}
	r, w := utf8.DecodeRuneInString(s)
	if w != len(s) {
		return errV2(nativeV(&ParseCharError{}))
	}
	return okV(charV(r))
}

// ---------------------------------------------------------------------------
// Registration

func strRange(in *Interp, s string, r Value, pos syntax.Pos) (int, int) {
	lo, hi := in.rangeBounds(r, len(s), pos)
	in.checkStrRange(s, lo, hi, pos)
	return lo, hi
}

func strMut(recv *Value) *StrBuf {
	if recv.T != VString {
		fail(syntax.Pos{}, "cannot mutate a `&str`")
	}
	return recv.StrBuf()
}

func init() {
	str := map[string]NativeMethod{
		"len":      func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return usizeV(len(recv.Str())) },
		"is_empty": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return boolV(len(recv.Str()) == 0) },
		"as_str":   func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return strV(recv.Str()) },
		"to_string": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strOwned(recv.Str())
		},
		"to_owned": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strOwned(recv.Str())
		},
		"into_owned": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strOwned(recv.Str())
		},
		"into_string": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return okV(strOwned(recv.Str()))
		},
		"into_vec": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strBytesToVec([]byte(recv.Str()))
		},
		"into_encoded_bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strBytesToVec([]byte(recv.Str()))
		},
		"chars": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return strNewChars(recv.Str()) },
		"char_indices": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			return iterV(&charsIter{s: s, j: len(s), idx: true})
		},
		"bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			return iterV(&bytesIter{s: s, j: len(s)})
		},
		"as_bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceV(strBytesList(recv.Str()), false)
		},
		"as_encoded_bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceV(strBytesList(recv.Str()), false)
		},
		"to_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return someV(strV(recv.Str()))
		},
		"as_os_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strV(recv.Str())
		},
		"to_os_string": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strOwned(recv.Str())
		},
		"to_string_lossy": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			cowDef := in.stdType("borrow", "Cow")
			return Value{T: VEnum, R: &Enum{Def: cowDef, V: 0, F: []Value{strV(recv.Str())}}}
		},
		"encode_utf16": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			var out []Value
			for _, r := range recv.Str() {
				if r >= 0x10000 {
					r -= 0x10000
					out = append(out, uintV(U16, uint64(0xD800+(r>>10))), uintV(U16, uint64(0xDC00+(r&0x3ff))))
				} else {
					out = append(out, uintV(U16, uint64(r)))
				}
			}
			return iterV(newSliceIter(out, iterValue))
		},
		"lines": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strList(strLines(recv.Str()))
		},
		"split_whitespace": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strList(strFields(recv.Str(), unicode.IsSpace))
		},
		"split_ascii_whitespace": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strList(strFields(recv.Str(), chAsciiSpace))
		},
		"is_char_boundary": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			i := args[0].Int()
			return boolV(i >= 0 && i <= len(s) && isCharBoundary(s, i))
		},
		"get": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			lo, hi := in.rangeBounds(args[0], len(s), c.pos)
			if lo < 0 || lo > hi || hi > len(s) || !isCharBoundary(s, lo) || !isCharBoundary(s, hi) {
				return noneV()
			}
			return someV(strV(s[lo:hi]))
		},
		"split_at": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			mid := args[0].Int()
			if mid < 0 || mid > len(s) || !isCharBoundary(s, mid) {
				in.panicf(c.pos, "failed to slice string")
			}
			return tupleV(strV(s[:mid]), strV(s[mid:]))
		},
		"split_at_checked": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			mid := args[0].Int()
			if mid < 0 || mid > len(s) || !isCharBoundary(s, mid) {
				return noneV()
			}
			return someV(tupleV(strV(s[:mid]), strV(s[mid:])))
		},
		"trim":             strTrim(func(s string) string { return strings.TrimFunc(s, unicode.IsSpace) }),
		"trim_start":       strTrim(func(s string) string { return strings.TrimLeftFunc(s, unicode.IsSpace) }),
		"trim_end":         strTrim(func(s string) string { return strings.TrimRightFunc(s, unicode.IsSpace) }),
		"trim_left":        strTrim(func(s string) string { return strings.TrimLeftFunc(s, unicode.IsSpace) }),
		"trim_right":       strTrim(func(s string) string { return strings.TrimRightFunc(s, unicode.IsSpace) }),
		"trim_ascii":       strTrim(func(s string) string { return strings.TrimFunc(s, chAsciiSpace) }),
		"trim_ascii_start": strTrim(func(s string) string { return strings.TrimLeftFunc(s, chAsciiSpace) }),
		"trim_ascii_end":   strTrim(func(s string) string { return strings.TrimRightFunc(s, chAsciiSpace) }),
		"trim_matches": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := in.strPattern(args[0], c.pos)
			return strV(trimEndMatches(trimStartMatches(recv.Str(), p), p))
		},
		"trim_start_matches": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strV(trimStartMatches(recv.Str(), in.strPattern(args[0], c.pos)))
		},
		"trim_end_matches": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strV(trimEndMatches(recv.Str(), in.strPattern(args[0], c.pos)))
		},
		"trim_left_matches": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strV(trimStartMatches(recv.Str(), in.strPattern(args[0], c.pos)))
		},
		"trim_right_matches": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strV(trimEndMatches(recv.Str(), in.strPattern(args[0], c.pos)))
		},
		"strip_prefix": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			if n := in.strPattern(args[0], c.pos).prefixLen(s); n >= 0 {
				return someV(strV(s[n:]))
			}
			return noneV()
		},
		"strip_suffix": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			if n := in.strPattern(args[0], c.pos).suffixLen(s); n >= 0 {
				return someV(strV(s[:len(s)-n]))
			}
			return noneV()
		},
		"starts_with": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(in.strPattern(args[0], c.pos).prefixLen(recv.Str()) >= 0)
		},
		"ends_with": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(in.strPattern(args[0], c.pos).suffixLen(recv.Str()) >= 0)
		},
		"contains": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			_, _, ok := in.strPattern(args[0], c.pos).next(recv.Str(), 0)
			return boolV(ok)
		},
		"find": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a, _, ok := in.strPattern(args[0], c.pos).next(recv.Str(), 0)
			if !ok {
				return noneV()
			}
			return someV(usizeV(a))
		},
		"rfind": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			a, _, ok := in.strPattern(args[0], c.pos).prev(s, len(s))
			if !ok {
				return noneV()
			}
			return someV(usizeV(a))
		},
		"split": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strList(strSplit(recv.Str(), in.strPattern(args[0], c.pos), false, false))
		},
		"split_terminator": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			parts := strSplit(recv.Str(), in.strPattern(args[0], c.pos), false, false)
			if n := len(parts); n > 0 && parts[n-1] == "" {
				parts = parts[:n-1]
			}
			return strList(parts)
		},
		"split_inclusive": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strList(strSplit(recv.Str(), in.strPattern(args[0], c.pos), false, true))
		},
		"rsplit": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strList(strSplit(recv.Str(), in.strPattern(args[0], c.pos), true, false))
		},
		"rsplit_terminator": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			parts := strSplit(recv.Str(), in.strPattern(args[0], c.pos), true, false)
			if len(parts) > 0 && parts[0] == "" {
				parts = parts[1:]
			}
			return strList(parts)
		},
		"splitn": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strList(strSplitN(recv.Str(), args[0].Int(), in.strPattern(args[1], c.pos), false))
		},
		"rsplitn": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strList(strSplitN(recv.Str(), args[0].Int(), in.strPattern(args[1], c.pos), true))
		},
		"split_once": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			a, b, ok := in.strPattern(args[0], c.pos).next(s, 0)
			if !ok {
				return noneV()
			}
			return someV(tupleV(strV(s[:a]), strV(s[b:])))
		},
		"rsplit_once": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			a, b, ok := in.strPattern(args[0], c.pos).prev(s, len(s))
			if !ok {
				return noneV()
			}
			return someV(tupleV(strV(s[:a]), strV(s[b:])))
		},
		"matches": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			var out []string
			in.strPattern(args[0], c.pos).forward(s, func(a, b int) bool { out = append(out, s[a:b]); return true })
			return strList(out)
		},
		"rmatches": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			var out []string
			in.strPattern(args[0], c.pos).backward(s, func(a, b int) bool { out = append(out, s[a:b]); return true })
			return strList(out)
		},
		"match_indices": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			var out []Value
			in.strPattern(args[0], c.pos).forward(s, func(a, b int) bool {
				out = append(out, tupleV(usizeV(a), strV(s[a:b])))
				return true
			})
			return iterV(newSliceIter(out, iterValue))
		},
		"rmatch_indices": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			var out []Value
			in.strPattern(args[0], c.pos).backward(s, func(a, b int) bool {
				out = append(out, tupleV(usizeV(a), strV(s[a:b])))
				return true
			})
			return iterV(newSliceIter(out, iterValue))
		},
		"replace": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strOwned(strReplace(recv.Str(), in.strPattern(args[0], c.pos), strArg(args, 1), -1))
		},
		"replacen": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strOwned(strReplace(recv.Str(), in.strPattern(args[0], c.pos), strArg(args, 1), args[2].Int()))
		},
		"to_uppercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strOwned(strToUpper(recv.Str()))
		},
		"to_lowercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strOwned(strToLower(recv.Str()))
		},
		"to_ascii_uppercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strOwned(strings.Map(strAsciiUpperRune, recv.Str()))
		},
		"to_ascii_lowercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strOwned(strings.Map(strAsciiLowerRune, recv.Str()))
		},
		"make_ascii_uppercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			b := strMut(recv).B
			for i, x := range b {
				if x >= 'a' && x <= 'z' {
					b[i] = x - 32
				}
			}
			return unitV
		},
		"make_ascii_lowercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			b := strMut(recv).B
			for i, x := range b {
				if x >= 'A' && x <= 'Z' {
					b[i] = x + 32
				}
			}
			return unitV
		},
		"eq_ignore_ascii_case": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a, b := recv.Str(), strArg(args, 0)
			if len(a) != len(b) {
				return boolV(false)
			}
			for i := 0; i < len(a); i++ {
				if numAsciiLower(a[i]) != numAsciiLower(b[i]) {
					return boolV(false)
				}
			}
			return boolV(true)
		},
		"is_ascii": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.Str()
			for i := 0; i < len(s); i++ {
				if s[i] >= 0x80 {
					return boolV(false)
				}
			}
			return boolV(true)
		},
		"repeat": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			n := args[0].Int()
			s := recv.Str()
			if len(s) > 0 && n > (1<<40)/len(s) {
				in.panicf(c.pos, "capacity overflow")
			}
			return strOwned(strings.Repeat(s, n))
		},
		"parse": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.strParse(recv.Str(), in.parseTarget(c), c)
		},
		"escape_debug": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strNewChars(strEscapeDebug(recv.Str()))
		},
		"escape_default": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			var sb strings.Builder
			for _, r := range recv.Str() {
				sb.WriteString(chEscapeDefault(r))
			}
			return strNewChars(sb.String())
		},
		"escape_unicode": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			var sb strings.Builder
			for _, r := range recv.Str() {
				sb.WriteString(chEscapeUnicode(r))
			}
			return strNewChars(sb.String())
		},
		"into_boxed_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boxV(strV(recv.Str()))
		},
	}
	methods("str", str)
	methods("Iter", map[string]NativeMethod{
		"as_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if ci, ok := recv.R.(*IterObj).it.(*charsIter); ok {
				return strV(ci.rest())
			}
			fail(c.pos, "no method named `as_str` found for this iterator")
			return unitV
		},
	})

	// ---- String
	methods("String", map[string]NativeMethod{
		"push": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if d := deref(args[0]); d.T == VStr || d.T == VString {
				strAppend(strMut(recv), d.Str())
				return unitV
			} else if p, ok := d.R.(*PathObj); ok {
				strAppend(strMut(recv), p.S)
				return unitV
			}
			strAppendRune(strMut(recv), deref(args[0]).Char())
			return unitV
		},
		"push_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			strAppend(strMut(recv), strArg(args, 0))
			return unitV
		},
		"pop": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			if len(sb.B) == 0 {
				return noneV()
			}
			r, w := utf8.DecodeLastRune(sb.B)
			sb.B = sb.B[:len(sb.B)-w]
			return someV(charV(r))
		},
		"insert": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			i := args[0].Int()
			if i < 0 || i > len(sb.B) || !isCharBoundary(recv.Str(), i) {
				in.panicf(c.pos, "assertion failed: self.is_char_boundary(idx)")
			}
			strInsert(sb, i, string(deref(args[1]).Char()))
			return unitV
		},
		"insert_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			i := args[0].Int()
			if i < 0 || i > len(sb.B) || !isCharBoundary(recv.Str(), i) {
				in.panicf(c.pos, "assertion failed: self.is_char_boundary(idx)")
			}
			strInsert(sb, i, strArg(args, 1))
			return unitV
		},
		"remove": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			i := args[0].Int()
			s := recv.Str()
			if i < 0 || i > len(s) || !isCharBoundary(s, i) {
				in.checkStrRange(s, i, len(s), c.pos)
			}
			if i == len(s) {
				in.panicf(c.pos, "cannot remove a char from the end of a string")
			}
			r, w := utf8.DecodeRuneInString(s[i:])
			sb.B = append(sb.B[:i], sb.B[i+w:]...)
			return charV(r)
		},
		"truncate": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			n := args[0].Int()
			if n <= len(sb.B) {
				if !isCharBoundary(recv.Str(), n) {
					in.panicf(c.pos, "assertion failed: self.is_char_boundary(new_len)")
				}
				sb.B = sb.B[:n]
			}
			return unitV
		},
		"clear": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			sb.B = sb.B[:0]
			return unitV
		},
		"retain": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			src := recv.Str()
			out := make([]byte, 0, cap(sb.B))
			for _, r := range src {
				if deref(in.callValue(args[0], []Value{charV(r)}, boolTy, c.pos)).N != 0 {
					out = utf8.AppendRune(out, r)
				}
			}
			sb.B = out
			return unitV
		},
		"drain": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			s := recv.Str()
			lo, hi := strRange(in, s, args[0], c.pos)
			drained := strings.Clone(s[lo:hi])
			sb.B = append(sb.B[:lo], sb.B[hi:]...)
			return strNewChars(drained)
		},
		"split_off": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			at := args[0].Int()
			if at < 0 || at > len(sb.B) || !isCharBoundary(recv.Str(), at) {
				in.panicf(c.pos, "assertion failed: self.is_char_boundary(at)")
			}
			tail := strOwned(string(sb.B[at:]))
			sb.B = sb.B[:at]
			return tail
		},
		"replace_range": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			s := recv.Str()
			lo, hi := strRange(in, s, args[0], c.pos)
			with := strArg(args, 1)
			out := make([]byte, 0, strMaxInt(cap(sb.B), len(s)-(hi-lo)+len(with)))
			out = append(out, s[:lo]...)
			out = append(out, with...)
			out = append(out, s[hi:]...)
			sb.B = out
			return unitV
		},
		"capacity": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(cap(strMut(recv).B))
		},
		"reserve": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			strGrow(strMut(recv), args[0].Int(), false)
			return unitV
		},
		"reserve_exact": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			strGrow(strMut(recv), args[0].Int(), true)
			return unitV
		},
		"try_reserve": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			if !capacityFits(uint64(len(sb.B)), uint64(args[0].Int()), 1) {
				return in.tryReserveErr()
			}
			strGrow(sb, args[0].Int(), false)
			return okV(unitV)
		},
		"try_reserve_exact": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			if !capacityFits(uint64(len(sb.B)), uint64(args[0].Int()), 1) {
				return in.tryReserveErr()
			}
			strGrow(sb, args[0].Int(), true)
			return okV(unitV)
		},
		"shrink_to_fit": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			sb.B = append(make([]byte, 0, len(sb.B)), sb.B...)
			return unitV
		},
		"shrink_to": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			n := strMaxInt(args[0].Int(), len(sb.B))
			if n < cap(sb.B) {
				sb.B = append(make([]byte, 0, n), sb.B...)
			}
			return unitV
		},
		"into_bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strBytesToVec(strMut(recv).B)
		},
		"into_encoded_bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strBytesToVec(strMut(recv).B)
		},
		"into_vec": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strBytesToVec(strMut(recv).B)
		},
		"into_string": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return okV(strOwned(recv.Str()))
		},
		"as_mut_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(recv, true)
		},
		"extend": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := strMut(recv)
			it := in.intoIter(args[0], c.pos)
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return unitV
				}
				switch d := deref(v); d.T {
				case VChar:
					strAppendRune(sb, d.Char())
				case VStr, VString:
					strAppend(sb, d.Str())
				default:
					fail(c.pos, "a String cannot be extended with `%s`", in.typeName(d))
				}
			}
		},
		"write_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			strAppend(strMut(recv), strArg(args, 0))
			return fmtOk()
		},
		"write_char": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			strAppendRune(strMut(recv), deref(args[0]).Char())
			return fmtOk()
		},
		"write_fmt": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a, ok := deref(args[0]).R.(*Arguments)
			if !ok {
				fail(c.pos, "write_fmt expects format arguments")
			}
			strAppend(strMut(recv), a.S)
			return fmtOk()
		},
	})
	assocFns("String", map[string]NativeFn{
		"new":     func(in *Interp, args []Value, want *Ty) Value { return stringBV(make([]byte, 0)) },
		"default": func(in *Interp, args []Value, want *Ty) Value { return stringBV(make([]byte, 0)) },
		"with_capacity": func(in *Interp, args []Value, want *Ty) Value {
			n := args[0].Int()
			if n > 1<<24 {
				n = 1 << 24
			}
			return stringBV(make([]byte, 0, n))
		},
		"from": func(in *Interp, args []Value, want *Ty) Value {
			switch d := deref(args[0]); d.T {
			case VStr, VString:
				return strOwned(d.Str())
			case VChar:
				return strOwned(string(d.Char()))
			default:
				if p, ok := d.R.(*PathObj); ok {
					return strOwned(p.S)
				}
			}
			return in.convertFrom(args[0], stringTy, syntax.Pos{})
		},
		"from_vec": func(in *Interp, args []Value, want *Ty) Value {
			return stringBV(in.bytesOf(args[0], syntax.Pos{}))
		},
		"from_encoded_bytes_unchecked": func(in *Interp, args []Value, want *Ty) Value {
			return stringBV(in.bytesOf(args[0], syntax.Pos{}))
		},
		"from_str": func(in *Interp, args []Value, want *Ty) Value {
			return okV(strOwned(strArg(args, 0)))
		},
		"from_utf8": func(in *Interp, args []Value, want *Ty) Value {
			b := in.bytesOf(args[0], syntax.Pos{})
			upTo, errLen, ok := utf8Check(b)
			if !ok {
				return errV2(nativeV(&FromUtf8Error{bytes: b, err: &Utf8Error{validUpTo: upTo, errLen: errLen}}))
			}
			return okV(stringBV(b))
		},
		"from_utf8_lossy": func(in *Interp, args []Value, want *Ty) Value {
			return strOwned(utf8Lossy(in.bytesOf(args[0], syntax.Pos{})))
		},
		"from_utf8_unchecked": func(in *Interp, args []Value, want *Ty) Value {
			return stringBV(in.bytesOf(args[0], syntax.Pos{}))
		},
		"from_utf16": func(in *Interp, args []Value, want *Ty) Value {
			var u []uint16
			for _, x := range in.elemsOf(args[0], syntax.Pos{}) {
				u = append(u, uint16(deref(x).N))
			}
			return okV(strOwned(string(strUTF16Decode(u))))
		},
		"from_iter": func(in *Interp, args []Value, want *Ty) Value {
			return in.collect(in.intoIter(args[0], syntax.Pos{}), stringTy, syntax.Pos{})
		},
	})

	// ---- FromUtf8Error / Utf8Error
	methods("FromUtf8Error", map[string]NativeMethod{
		"into_bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strBytesToVec(recv.R.(*FromUtf8Error).bytes)
		},
		"as_bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceV(strBytesToVec(recv.R.(*FromUtf8Error).bytes).List().E, false)
		},
		"utf8_error": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(recv.R.(*FromUtf8Error).err)
		},
	})
	methods("Utf8Error", map[string]NativeMethod{
		"valid_up_to": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(recv.R.(*Utf8Error).validUpTo)
		},
		"error_len": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return recv.R.(*Utf8Error).errLenValue()
		},
	})
	methods("ParseIntError", map[string]NativeMethod{
		"kind": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refTo(in.intErrKindValue(recv.R.(*ParseIntError).kind))
		},
	})

	freeFns["std::str::from_utf8"] = func(in *Interp, args []Value, want *Ty) Value {
		return in.strFromUtf8(in.bytesOf(args[0], syntax.Pos{}))
	}
	freeFns["std::str::from_utf8_unchecked"] = func(in *Interp, args []Value, want *Ty) Value {
		return strV(string(in.bytesOf(args[0], syntax.Pos{})))
	}
	assocFns("str", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			d := deref(args[0])
			if p, ok := d.R.(*PathObj); ok {
				return strV(p.S)
			}
			return strV(d.Str())
		},
		"from_bytes": func(in *Interp, args []Value, want *Ty) Value {
			return strV(string(in.bytesOf(args[0], syntax.Pos{})))
		},
		"from_encoded_bytes_unchecked": func(in *Interp, args []Value, want *Ty) Value {
			return strV(string(in.bytesOf(args[0], syntax.Pos{})))
		},
		"from_utf8": func(in *Interp, args []Value, want *Ty) Value {
			return in.strFromUtf8(in.bytesOf(args[0], syntax.Pos{}))
		},
		"from_utf8_unchecked": func(in *Interp, args []Value, want *Ty) Value {
			return strV(string(in.bytesOf(args[0], syntax.Pos{})))
		},
	})

	initCharMethods()
}

func strUTF16Decode(u []uint16) []rune {
	var out []rune
	for i := 0; i < len(u); i++ {
		c := rune(u[i])
		if c >= 0xD800 && c < 0xDC00 && i+1 < len(u) && u[i+1] >= 0xDC00 && u[i+1] < 0xE000 {
			c = 0x10000 + (c-0xD800)<<10 + rune(u[i+1]) - 0xDC00
			i++
		}
		out = append(out, c)
	}
	return out
}

func strAsciiUpperRune(r rune) rune {
	if r >= 'a' && r <= 'z' {
		return r - 32
	}
	return r
}

func strAsciiLowerRune(r rune) rune {
	if r >= 'A' && r <= 'Z' {
		return r + 32
	}
	return r
}

func strInsert(sb *StrBuf, i int, s string) {
	strGrow(sb, len(s), false)
	n := len(sb.B)
	sb.B = sb.B[:n+len(s)]
	copy(sb.B[i+len(s):], sb.B[i:n])
	copy(sb.B[i:], s)
}

func strTrim(f func(string) string) NativeMethod {
	return func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return strV(f(recv.Str())) }
}

func trimStartMatches(s string, p *strPat) string {
	for {
		n := p.prefixLen(s)
		if n <= 0 {
			return s
		}
		s = s[n:]
	}
}

func trimEndMatches(s string, p *strPat) string {
	for {
		n := p.suffixLen(s)
		if n <= 0 {
			return s
		}
		s = s[:len(s)-n]
	}
}

// strSplit implements split/rsplit/split_inclusive.
func strSplit(s string, p *strPat, reverse, inclusive bool) []string {
	var parts []string
	if reverse {
		end := len(s)
		p.backward(s, func(a, b int) bool {
			parts = append(parts, s[b:end])
			end = a
			return true
		})
		return append(parts, s[:end])
	}
	start := 0
	p.forward(s, func(a, b int) bool {
		if inclusive {
			parts = append(parts, s[start:b])
		} else {
			parts = append(parts, s[start:a])
		}
		start = b
		return true
	})
	if inclusive {
		if start < len(s) {
			parts = append(parts, s[start:])
		}
		return parts
	}
	return append(parts, s[start:])
}

func strSplitN(s string, n int, p *strPat, reverse bool) []string {
	if n <= 0 {
		return nil
	}
	var parts []string
	if reverse {
		end := len(s)
		if n > 1 {
			p.backward(s, func(a, b int) bool {
				parts = append(parts, s[b:end])
				end = a
				return len(parts) < n-1
			})
		}
		return append(parts, s[:end])
	}
	start := 0
	if n > 1 {
		p.forward(s, func(a, b int) bool {
			parts = append(parts, s[start:a])
			start = b
			return len(parts) < n-1
		})
	}
	return append(parts, s[start:])
}

func strReplace(s string, p *strPat, to string, limit int) string {
	var sb strings.Builder
	last := 0
	count := 0
	if limit != 0 {
		p.forward(s, func(a, b int) bool {
			sb.WriteString(s[last:a])
			sb.WriteString(to)
			last = b
			count++
			return limit < 0 || count < limit
		})
	}
	sb.WriteString(s[last:])
	return sb.String()
}

// ---------------------------------------------------------------------------
// char

func chArg(recv *Value) rune { return rune(recv.N) }

func chPred(f func(r rune) bool) NativeMethod {
	return func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return boolV(f(rune(recv.N))) }
}

func chAscii(f func(b byte) bool) NativeMethod {
	return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		return boolV(recv.N < 128 && f(byte(recv.N)))
	}
}

func chDigitVal(r rune, radix uint64) (uint64, bool) {
	if r >= 128 {
		return 0, false
	}
	return numDigit(byte(r), radix)
}

func initCharMethods() {
	charMethods := map[string]NativeMethod{
		"is_alphabetic":         chPred(chAlphabetic),
		"is_numeric":            chPred(chNumeric),
		"is_alphanumeric":       chPred(func(r rune) bool { return chAlphabetic(r) || chNumeric(r) }),
		"is_whitespace":         chPred(unicode.IsSpace),
		"is_uppercase":          chPred(chUppercase),
		"is_lowercase":          chPred(chLowercase),
		"is_control":            chPred(func(r rune) bool { return unicode.Is(unicode.Cc, r) }),
		"is_ascii":              chPred(func(r rune) bool { return r < 128 }),
		"is_ascii_alphabetic":   chAscii(func(b byte) bool { return b|0x20 >= 'a' && b|0x20 <= 'z' }),
		"is_ascii_digit":        chAscii(func(b byte) bool { return b >= '0' && b <= '9' }),
		"is_ascii_octdigit":     chAscii(func(b byte) bool { return b >= '0' && b <= '7' }),
		"is_ascii_hexdigit":     chAscii(numAsciiHex),
		"is_ascii_alphanumeric": chAscii(func(b byte) bool { return b >= '0' && b <= '9' || b|0x20 >= 'a' && b|0x20 <= 'z' }),
		"is_ascii_uppercase":    chAscii(func(b byte) bool { return b >= 'A' && b <= 'Z' }),
		"is_ascii_lowercase":    chAscii(func(b byte) bool { return b >= 'a' && b <= 'z' }),
		"is_ascii_punctuation":  chAscii(numAsciiPunct),
		"is_ascii_graphic":      chAscii(func(b byte) bool { return b >= 0x21 && b <= 0x7e }),
		"is_ascii_whitespace":   chAscii(numAsciiSpace),
		"is_ascii_control":      chAscii(func(b byte) bool { return b < 32 || b == 127 }),
		"is_digit": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			radix := uint64(deref(args[0]).Int64())
			if radix < 2 || radix > 36 {
				in.panicf(c.pos, "to_digit: invalid radix -- radix must be in the range 2 to 36 inclusive")
			}
			_, ok := chDigitVal(chArg(recv), radix)
			return boolV(ok)
		},
		"to_digit": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			radix := uint64(deref(args[0]).Int64())
			if radix < 2 || radix > 36 {
				in.panicf(c.pos, "to_digit: invalid radix -- radix must be in the range 2 to 36 inclusive")
			}
			d, ok := chDigitVal(chArg(recv), radix)
			if !ok {
				return noneV()
			}
			return someV(uintV(U32, d))
		},
		"to_uppercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strNewChars(chUpper(chArg(recv)))
		},
		"to_lowercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strNewChars(chLower(chArg(recv)))
		},
		"to_ascii_uppercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return charV(strAsciiUpperRune(chArg(recv)))
		},
		"to_ascii_lowercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return charV(strAsciiLowerRune(chArg(recv)))
		},
		"make_ascii_uppercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.N = uint64(strAsciiUpperRune(chArg(recv)))
			return unitV
		},
		"make_ascii_lowercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.N = uint64(strAsciiLowerRune(chArg(recv)))
			return unitV
		},
		"eq_ignore_ascii_case": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(strAsciiLowerRune(chArg(recv)) == strAsciiLowerRune(deref(args[0]).Char()))
		},
		"len_utf8": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(utf8.RuneLen(chArg(recv)))
		},
		"len_utf16": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if chArg(recv) >= 0x10000 {
				return usizeV(2)
			}
			return usizeV(1)
		},
		"escape_default": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strNewChars(chEscapeDefault(chArg(recv)))
		},
		"escape_debug": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strNewChars(chEscapeDebug(chArg(recv)))
		},
		"escape_unicode": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strNewChars(chEscapeUnicode(chArg(recv)))
		},
		"encode_utf8": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			enc := string(chArg(recv))
			if buf := deref(args[0]); buf.T == VArray || buf.T == VSlice || buf.T == VVec {
				e := buf.List().E
				for i := 0; i < len(enc) && i < len(e); i++ {
					e[i] = uintV(U8, uint64(enc[i]))
				}
			}
			return strV(enc)
		},
		// `c.encode_utf16(&mut buf)`: writes the code units and returns the
		// written prefix of buf.
		"encode_utf16": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			units := utf16.Encode([]rune{chArg(recv)})
			buf := deref(args[0])
			if buf.T != VArray && buf.T != VSlice && buf.T != VVec {
				fail(c.pos, "encode_utf16 into a value of type `%s`", in.typeName(buf))
			}
			l := buf.List()
			if len(l.E) < len(units) {
				in.panicf(c.pos, "encode_utf16: need %d units to encode U+%X, but the buffer has %d", len(units), chArg(recv), len(l.E))
			}
			for i, u := range units {
				l.E[i] = uintV(U16, uint64(u))
			}
			return Value{T: VSlice, K: 1, R: &List{E: l.E[:len(units):len(units)], Elem: l.Elem}}
		},
	}
	methods("char", charMethods)
	assocConstTables["char"] = func() map[string]Value {
		return map[string]Value{
			"MAX":                   charV(unicode.MaxRune),
			"MIN":                   charV(0),
			"REPLACEMENT_CHARACTER": charV(unicode.ReplacementChar),
		}
	}
	validChar := func(n uint64) bool { return n <= unicode.MaxRune && (n < 0xD800 || n > 0xDFFF) }
	fromU32 := func(in *Interp, args []Value, want *Ty) Value {
		n := deref(args[0]).N
		if !validChar(n) {
			return noneV()
		}
		return someV(charV(rune(n)))
	}
	fromDigit := func(in *Interp, args []Value, want *Ty) Value {
		num, radix := deref(args[0]).N, deref(args[1]).N
		if radix > 36 {
			in.panicf(syntax.Pos{}, "from_digit: radix is too high (maximum 36)")
		}
		if num >= radix {
			return noneV()
		}
		if num < 10 {
			return someV(charV(rune('0' + num)))
		}
		return someV(charV(rune('a' + num - 10)))
	}
	charAssoc := map[string]NativeFn{
		"from_u32":           fromU32,
		"from_digit":         fromDigit,
		"from_u32_unchecked": func(in *Interp, args []Value, want *Ty) Value { return charV(rune(deref(args[0]).N)) },
		"from": func(in *Interp, args []Value, want *Ty) Value {
			v := deref(args[0])
			if v.T == VChar {
				return v
			}
			return charV(rune(v.N))
		},
		"try_from": func(in *Interp, args []Value, want *Ty) Value {
			n := deref(args[0]).N
			if !validChar(n) {
				return errV2(nativeV(&CharTryFromError{}))
			}
			return okV(charV(rune(n)))
		},
		"from_str": func(in *Interp, args []Value, want *Ty) Value { return strParseCharResult(strArg(args, 0)) },
	}
	for name, m := range charMethods {
		if _, exists := charAssoc[name]; !exists {
			nm := m
			charAssoc[name] = func(in *Interp, args []Value, want *Ty) Value {
				if len(args) == 0 {
					return unitV
				}
				if args[0].T == VRef && args[0].K == 1 {
					return nm(in, args[0].Ref(), args[1:], &callCtx{want: want})
				}
				recv := deref(args[0])
				return nm(in, &recv, args[1:], &callCtx{want: want})
			}
		}
	}
	assocFns("char", charAssoc)
	freeFns["std::char::from_u32"] = fromU32
	freeFns["std::char::from_digit"] = fromDigit
	freeFns["std::char::from_u32_unchecked"] = func(in *Interp, args []Value, want *Ty) Value {
		return charV(rune(deref(args[0]).N))
	}
}
