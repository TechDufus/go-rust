package syntax

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Lex tokenizes a complete Rust source file of the given edition. Doc
// comments are converted to #[doc = "..."] / #![doc = "..."] attribute
// tokens, as rustc does.
func Lex(file, src string, ed Edition) ([]Token, error) {
	if ed == 0 {
		ed = Edition2021
	}
	lx := &lexer{file: file, src: src, line: 1, col: 1, ed: ed}
	if strings.HasPrefix(src, "\ufeff") {
		lx.advance(3)
	}
	if strings.HasPrefix(lx.src[lx.off:], "#!") {
		if !strings.HasPrefix(skipTrivia(lx.src[lx.off+2:]), "[") {
			for lx.off < len(lx.src) && lx.src[lx.off] != '\n' {
				lx.advance(1)
			}
		}
	}
	for {
		if err := lx.next(); err != nil {
			return nil, err
		}
		if lx.done {
			break
		}
	}
	plainDyn(lx.toks, ed)
	if len(lx.soft) > 0 {
		return nil, lx.soft[0]
	}
	return lx.toks, nil
}

// confusables maps Unicode characters rustc reads as ASCII punctuation
// after reporting them (a subset of its table).
var confusables = map[rune]byte{
	'\u037e': ';', '\u2212': '-', '\u2013': '-', '\u2014': '-', '\u201c': '"', '\u201d': '"',
	'\u2018': '\'', '\u2019': '\'', '\uff08': '(', '\uff09': ')', '\uff1b': ';', '\uff0c': ',',
	'\uff1a': ':', '\uff06': '&', '\u00a0': ' ', '\u200b': ' ', '\u00b7': '.',
}

// LexRecover tokenizes like Lex, but recovers from errors rustc lexes past:
// an unknown character is reported and skipped (read as its ASCII
// lookalike when it has one); other errors skip the rest of their line.
// Unterminated literals and comments (errors with a code) stay fatal.
func LexRecover(file, src string, ed Edition) ([]Token, []*Error, error) {
	if ed == 0 {
		ed = Edition2021
	}
	lx := &lexer{file: file, src: src, line: 1, col: 1, ed: ed}
	if strings.HasPrefix(src, "\ufeff") {
		lx.advance(3)
	}
	if strings.HasPrefix(lx.src[lx.off:], "#!") {
		if !strings.HasPrefix(skipTrivia(lx.src[lx.off+2:]), "[") {
			for lx.off < len(lx.src) && lx.src[lx.off] != '\n' {
				lx.advance(1)
			}
		}
	}
	var errs []*Error
	for {
		err := lx.next()
		if err != nil {
			e, ok := err.(*Error)
			if !ok || e.Code != "" || len(errs) > 64 || lx.off >= len(lx.src) {
				return nil, errs, err
			}
			errs = append(errs, e)
			r, size := lx.peekRune()
			if strings.HasPrefix(e.Msg, "unknown start of token") && size > 0 {
				if c, ok := confusables[r]; ok {
					lx.src = lx.src[:lx.off] + string(c) + lx.src[lx.off+size:]
					// Replace consecutive confusable dots together so `···` / `··=`
					// lex as `...` / `..=` while still reporting each character.
					if c == '.' {
						off := lx.off + 1
						col := lx.col + 1
						for off < len(lx.src) {
							nr, nsz := utf8.DecodeRuneInString(lx.src[off:])
							if nr != r {
								break
							}
							errs = append(errs, &Error{File: lx.file, Pos: Pos{lx.line, col}, Msg: fmt.Sprintf("unknown start of token: %q", nr)})
							lx.src = lx.src[:off] + "." + lx.src[off+nsz:]
							off++
							col++
						}
					}
				} else {
					lx.advance(size)
				}
				continue
			}
			for lx.off < len(lx.src) && lx.src[lx.off] != '\n' {
				lx.advance(1)
			}
			continue
		}
		if lx.done {
			break
		}
	}
	plainDyn(lx.toks, ed)
	return lx.toks, append(errs, lx.soft...), nil
}

// plainDyn marks, in edition 2015, each `dyn` that does not start a trait
// object type as a plain identifier (`let dyn = 1;`, `fn dyn()`): `dyn` is
// a keyword there only before a type.
func plainDyn(toks []Token, ed Edition) {
	if ed != Edition2015 {
		return
	}
	for i := range toks {
		if t := &toks[i]; t.Kind == Ident && !t.Raw && t.Text == "dyn" && !DynStartsType(toks, i) {
			t.Raw, t.Plain = true, true
		}
	}
}

// DynStartsType reports whether `dyn` at toks[i] starts a trait object
// type (`dyn Trait`, `dyn for<'a> ..`, `dyn ?Sized`, `dyn 'a + ..`,
// `dyn ::p`, `dyn (Trait)`), not when it names a function (`fn dyn(`).
func DynStartsType(toks []Token, i int) bool {
	if i+1 >= len(toks) {
		return false
	}
	n := toks[i+1]
	switch {
	case n.Kind == Ident && (!n.IsKeyword() || n.Is("for") || n.Is("const") || n.Is("async") || n.Is("self") || n.Is("Self") || n.Is("super") || n.Is("crate")), n.Kind == Lifetime, n.Is("::"), n.Is("?"):
		return true
	case n.Is("("):
		return i == 0 || !toks[i-1].Is("fn")
	}
	return false
}

// skipTrivia drops leading whitespace and comments (rustc decides whether
// `#!` starts a shebang by the next real token).
func skipTrivia(s string) string {
	for {
		t := strings.TrimLeft(s, " \t\r\n")
		switch {
		case strings.HasPrefix(t, "//"):
			i := strings.IndexByte(t, '\n')
			if i < 0 {
				return ""
			}
			s = t[i+1:]
		case strings.HasPrefix(t, "/*"):
			depth, i := 0, 0
			for i < len(t) {
				if strings.HasPrefix(t[i:], "/*") {
					depth++
					i += 2
				} else if strings.HasPrefix(t[i:], "*/") {
					depth--
					i += 2
					if depth == 0 {
						break
					}
				} else {
					i++
				}
			}
			s = t[i:]
		default:
			return t
		}
	}
}

type lexer struct {
	file      string
	src       string
	off       int
	line, col int32
	toks      []Token
	done      bool
	ed        Edition
	// names interns identifier text so equal names share storage (string
	// comparisons in name lookup then short-circuit on the pointer).
	names map[string]string
	// soft holds the errors rustc reports while keeping the token (an
	// invalid digit of a literal).
	soft []*Error
}

func (lx *lexer) intern(s string) string {
	if v, ok := lx.names[s]; ok {
		return v
	}
	if lx.names == nil {
		lx.names = map[string]string{}
	}
	lx.names[s] = s
	return s
}

func (lx *lexer) errf(p Pos, format string, args ...any) error {
	return &Error{File: lx.file, Pos: p, Msg: fmt.Sprintf(format, args...)}
}

func (lx *lexer) pos() Pos { return Pos{lx.line, lx.col} }

func (lx *lexer) peekByte(n int) byte {
	if lx.off+n < len(lx.src) {
		return lx.src[lx.off+n]
	}
	return 0
}

func (lx *lexer) peekRune() (rune, int) {
	if lx.off >= len(lx.src) {
		return 0, 0
	}
	c := lx.src[lx.off]
	if c < utf8.RuneSelf {
		return rune(c), 1
	}
	return utf8.DecodeRuneInString(lx.src[lx.off:])
}

func (lx *lexer) advance(n int) {
	for i := 0; i < n && lx.off < len(lx.src); {
		c := lx.src[lx.off]
		size := 1
		if c >= utf8.RuneSelf {
			_, size = utf8.DecodeRuneInString(lx.src[lx.off:])
		}
		if c == '\n' {
			lx.line++
			lx.col = 1
		} else {
			lx.col++
		}
		lx.off += size
		i += size
	}
}

func isIdentStart(r rune) bool {
	return r == '_' || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') ||
		(r >= utf8.RuneSelf && (unicode.IsLetter(r) || unicode.Is(unicode.Nl, r) || unicode.Is(unicode.Other_ID_Start, r)))
}

func isIdentContinue(r rune) bool {
	return isIdentStart(r) || ('0' <= r && r <= '9') ||
		(r >= utf8.RuneSelf && (unicode.IsDigit(r) || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) ||
			unicode.Is(unicode.Pc, r) || unicode.Is(unicode.Other_ID_Continue, r)))
}

func isWhite(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', '\v', '\f', 0x85, 0x200E, 0x200F, 0x2028, 0x2029:
		return true
	}
	return false
}

func (lx *lexer) emit(t Token) {
	lx.toks = append(lx.toks, t)
}

// markSpace records that whitespace (or a comment) precedes the next token.
func (lx *lexer) markSpace() {
	if n := len(lx.toks); n > 0 {
		lx.toks[n-1].Joint = false
	}
}

func (lx *lexer) next() error {
	for {
		r, size := lx.peekRune()
		if size == 0 {
			lx.done = true
			lx.markSpace()
			lx.emit(Token{Kind: EOF, Pos: lx.pos()})
			return nil
		}
		if isWhite(r) {
			lx.markSpace()
			lx.advance(size)
			continue
		}
		if r == '/' && lx.peekByte(1) == '/' {
			lx.markSpace()
			if err := lx.lineComment(); err != nil {
				return err
			}
			continue
		}
		if r == '/' && lx.peekByte(1) == '*' {
			lx.markSpace()
			if err := lx.blockComment(); err != nil {
				return err
			}
			continue
		}
		break
	}
	start := lx.pos()
	r, size := lx.peekRune()
	switch {
	case r == 'r' && lx.peekByte(1) == '#' && isIdentStartAt(lx.src, lx.off+2):
		lx.advance(2)
		name := lx.intern(lx.ident())
		if isInvalidRawIdent(name) {
			lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: fmt.Sprintf("`%s` cannot be a raw identifier", name)})
		}
		lx.emit(Token{Kind: Ident, Raw: true, Text: name, Pos: start, Joint: true})
		return nil
	case r == 'r' && (lx.peekByte(1) == '"' || (lx.peekByte(1) == '#' && rawStrAhead(lx.src, lx.off+1))):
		lx.advance(1)
		return lx.rawString(start, Str, "r")
	case r == 'b' && lx.peekByte(1) == 'r' && (lx.peekByte(2) == '"' || lx.peekByte(2) == '#'):
		lx.advance(2)
		return lx.rawString(start, ByteStr, "br")
	case r == 'c' && lx.peekByte(1) == 'r' && (lx.peekByte(2) == '"' || lx.peekByte(2) == '#'):
		lx.advance(2)
		return lx.rawString(start, CStr, "cr")
	case r == 'b' && lx.peekByte(1) == '"':
		lx.advance(1)
		return lx.quoted(start, ByteStr, "b")
	case r == 'c' && lx.peekByte(1) == '"':
		lx.advance(1)
		return lx.quoted(start, CStr, "c")
	case r == 'b' && lx.peekByte(1) == '\'':
		lx.advance(1)
		return lx.charLit(start, Byte, "b")
	case isIdentStart(r):
		name := lx.intern(lx.ident())
		if lx.ed >= Edition2021 && lx.off < len(lx.src) {
			if c := lx.src[lx.off]; c == '"' || c == '\'' || c == '#' {
				lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: fmt.Sprintf("prefix `%s` is unknown", name)})
			}
		}
		t := Token{Kind: Ident, Text: name, Pos: start, Joint: true}
		if lx.ed < Edition2018 && (name == "async" || name == "await" || name == "try") {
			// Keywords only since 2018 are plain identifiers in 2015.
			t.Raw, t.Plain = true, true
		}
		lx.emit(t)
		return nil
	case '0' <= r && r <= '9':
		return lx.number(start)
	case r == '"':
		return lx.quoted(start, Str, "")
	case r == '\'':
		return lx.quote(start)
	}
	_ = size
	return lx.punct(start)
}

func isInvalidRawIdent(name string) bool {
	switch name {
	case "_", "self", "Self", "super", "crate":
		return true
	}
	return false
}

func isIdentStartAt(s string, i int) bool {
	if i >= len(s) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	return isIdentStart(r)
}

// rawStrAhead reports whether s[i:] begins with #+".
func rawStrAhead(s string, i int) bool {
	for i < len(s) && s[i] == '#' {
		i++
	}
	return i < len(s) && s[i] == '"'
}

func (lx *lexer) ident() string {
	start := lx.off
	for {
		r, size := lx.peekRune()
		if size == 0 || !isIdentContinue(r) {
			break
		}
		lx.advance(size)
	}
	s := lx.src[start:lx.off]
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			// Identifiers are NFC-normalized (RFC 2457): `K` (KELVIN SIGN)
			// and `K` name the same thing.
			return norm.NFC.String(s)
		}
	}
	return s
}

func (lx *lexer) lineComment() error {
	start := lx.pos()
	begin := lx.off
	for lx.off < len(lx.src) && lx.src[lx.off] != '\n' {
		lx.advance(1)
	}
	text := lx.src[begin:lx.off]
	switch {
	case strings.HasPrefix(text, "///") && !strings.HasPrefix(text, "////"):
		body := strings.TrimSuffix(text[3:], "\r")
		lx.checkBareCR(start, 3, body, "bare CR not allowed in doc-comment")
		lx.docAttr(start, false, body)
	case strings.HasPrefix(text, "//!"):
		body := strings.TrimSuffix(text[3:], "\r")
		lx.checkBareCR(start, 3, body, "bare CR not allowed in doc-comment")
		lx.docAttr(start, true, body)
	}
	return nil
}

func (lx *lexer) checkBareCR(start Pos, colOff int32, body, msg string) {
	line, col := start.Line, start.Col+colOff
	for i := 0; i < len(body); {
		if body[i] == '\r' && (i+1 >= len(body) || body[i+1] != '\n') {
			lx.soft = append(lx.soft, &Error{File: lx.file, Pos: Pos{line, col}, Msg: msg})
			col++
			i++
			continue
		}
		if body[i] == '\n' {
			line++
			col = 1
			i++
			continue
		}
		_, sz := utf8.DecodeRuneInString(body[i:])
		col++
		i += sz
	}
}

func (lx *lexer) blockComment() error {
	start := lx.pos()
	begin := lx.off
	lx.advance(2)
	depth := 1
	for depth > 0 {
		if lx.off >= len(lx.src) {
			msg := "unterminated block comment"
			if t := lx.src[begin:]; (strings.HasPrefix(t, "/**") && !strings.HasPrefix(t, "/***")) || strings.HasPrefix(t, "/*!") {
				msg = "unterminated block doc-comment"
			}
			err := lx.errf(start, "%s", msg)
			err.(*Error).Code = "E0758"
			return err
		}
		if lx.src[lx.off] == '/' && lx.peekByte(1) == '*' {
			depth++
			lx.advance(2)
		} else if lx.src[lx.off] == '*' && lx.peekByte(1) == '/' {
			depth--
			lx.advance(2)
		} else {
			lx.advance(1)
		}
	}
	text := lx.src[begin:lx.off]
	switch {
	case strings.HasPrefix(text, "/**") && !strings.HasPrefix(text, "/***") && text != "/**/":
		body := text[3 : len(text)-2]
		lx.checkBareCR(start, 3, body, "bare CR not allowed in block doc-comment")
		lx.docAttr(start, false, body)
	case strings.HasPrefix(text, "/*!"):
		body := text[3 : len(text)-2]
		lx.checkBareCR(start, 3, body, "bare CR not allowed in block doc-comment")
		lx.docAttr(start, true, body)
	}
	return nil
}

func (lx *lexer) docAttr(p Pos, inner bool, text string) {
	lx.emit(Token{Kind: Punct, Text: "#", Pos: p, Joint: inner, Doc: true})
	if inner {
		lx.emit(Token{Kind: Punct, Text: "!", Pos: p})
	}
	lx.emit(Token{Kind: Punct, Text: "[", Pos: p})
	lx.emit(Token{Kind: Ident, Text: "doc", Pos: p})
	lx.emit(Token{Kind: Punct, Text: "=", Pos: p})
	// rustc spells the desugared doc string as a raw string literal with
	// just enough `#`s to enclose the text.
	hashes := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '"' {
			n := 1
			for i+n < len(text) && text[i+n] == '#' {
				n++
			}
			hashes = max(hashes, n)
		}
	}
	h := strings.Repeat("#", hashes)
	lx.emit(Token{Kind: Str, Raw: true, Text: "r" + h + "\"" + text + "\"" + h, Val: text, Pos: p})
	lx.emit(Token{Kind: Punct, Text: "]", Pos: p})
}

func (lx *lexer) suffix() string {
	if r, size := lx.peekRune(); size > 0 && isIdentStart(r) {
		pos := lx.pos()
		s := lx.ident()
		if s == "_" {
			lx.soft = append(lx.soft, &Error{File: lx.file, Pos: pos, Msg: "underscore literal suffix is not allowed"})
		}
		return s
	}
	return ""
}

func (lx *lexer) number(start Pos) error {
	begin := lx.off
	kind := Int
	if lx.src[lx.off] == '0' && (lx.peekByte(1) == 'x' || lx.peekByte(1) == 'o' || lx.peekByte(1) == 'b') {
		base := lx.peekByte(1)
		lx.advance(2)
		hasDigit := false
		for lx.off < len(lx.src) {
			c := lx.src[lx.off]
			ok := c == '_' || ('0' <= c && c <= '9')
			if base == 'x' {
				ok = ok || ('a' <= c && c <= 'f') || ('A' <= c && c <= 'F')
			}
			if !ok {
				break
			}
			if c != '_' {
				hasDigit = true
				if base == 'o' && c >= '8' || base == 'b' && c >= '2' {
					n := map[byte]int{'o': 8, 'b': 2}[base]
					lx.soft = append(lx.soft, &Error{File: lx.file, Pos: lx.pos(), Msg: fmt.Sprintf("invalid digit for a base %d literal", n)})
				}
			}
			lx.advance(1)
		}
		isFloat := false
		if lx.peekByte(0) == '.' && lx.peekByte(1) != '.' && !isIdentStartAt(lx.src, lx.off+1) {
			isFloat = true
			lx.advance(1)
			if c := lx.peekByte(0); '0' <= c && c <= '9' {
				lx.digits()
			}
			if c := lx.peekByte(0); c == 'e' || c == 'E' {
				lx.advance(1)
				if s := lx.peekByte(0); s == '+' || s == '-' {
					lx.advance(1)
				}
				lx.digits()
			}
		} else if base != 'x' && (lx.peekByte(0) == 'e' || lx.peekByte(0) == 'E') {
			j := 1
			if s := lx.peekByte(1); s == '+' || s == '-' {
				j = 2
			}
			k := j
			for lx.peekByte(k) == '_' {
				k++
			}
			if d := lx.peekByte(k); '0' <= d && d <= '9' {
				isFloat = true
				lx.advance(j)
				lx.digits()
			}
		}
		text := lx.src[begin:lx.off]
		suf := lx.suffix()
		if !isFloat && base != 'x' && (suf == "f32" || suf == "f64") {
			isFloat = true
		}
		if isFloat {
			baseName := map[byte]string{'x': "hexadecimal", 'o': "octal", 'b': "binary"}[base]
			lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: baseName + " float literal is not supported"})
		} else if !hasDigit {
			lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Code: "E0768", Msg: "no valid digits found for number"})
		}
		lx.emit(Token{Kind: Int, Text: text, Suffix: suf, Pos: start, Joint: true})
		return nil
	}
	lx.digits()
	if lx.peekByte(0) == '.' && lx.peekByte(1) != '.' && !isIdentStartAt(lx.src, lx.off+1) {
		kind = Float
		lx.advance(1)
		if c := lx.peekByte(0); '0' <= c && c <= '9' {
			lx.digits()
		}
	}
	if c := lx.peekByte(0); c == 'e' || c == 'E' {
		j := 1
		if s := lx.peekByte(1); s == '+' || s == '-' {
			j = 2
		}
		k := j
		for lx.peekByte(k) == '_' {
			k++
		}
		if d := lx.peekByte(k); '0' <= d && d <= '9' {
			kind = Float
			lx.advance(j)
			lx.digits()
		} else if s := lx.peekByte(1); kind == Float || s == '+' || s == '-' {
			kind = Float
			lx.advance(j)
			lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: "expected at least one digit in exponent"})
		}
	}
	text := lx.src[begin:lx.off]
	suf := lx.suffix()
	if kind == Int && (suf == "f32" || suf == "f64") {
		kind = Float
	}
	lx.emit(Token{Kind: kind, Text: text, Suffix: suf, Pos: start, Joint: true})
	return nil
}

func (lx *lexer) digits() {
	for lx.off < len(lx.src) {
		c := lx.src[lx.off]
		if c != '_' && (c < '0' || c > '9') {
			break
		}
		lx.advance(1)
	}
}

// quote lexes a token starting with ': a char literal or a lifetime/label.
func (lx *lexer) quote(start Pos) error {
	if lx.peekByte(1) == '\\' {
		return lx.charLit(start, Char, "")
	}
	r, size := utf8.DecodeRuneInString(lx.src[lx.off+1:])
	if size == 0 || r == '\n' {
		return lx.unterminatedChar(start, Char)
	}
	if r == '\'' {
		if lx.peekByte(2) == '\'' {
			lx.advance(3)
			lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: "character constant must be escaped: `'`"})
			lx.emit(Token{Kind: Char, Text: "'''", Val: "'", Suffix: lx.suffix(), Pos: start, Joint: true})
			return nil
		}
		lx.advance(2)
		lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: "empty character literal"})
		lx.emit(Token{Kind: Char, Text: "''", Val: "\x00", Suffix: lx.suffix(), Pos: start, Joint: true})
		return nil
	}
	if lx.off+1+size < len(lx.src) && lx.src[lx.off+1+size] == '\'' {
		return lx.charLit(start, Char, "")
	}
	if r == 'r' && lx.peekByte(2) == '#' && isIdentStartAt(lx.src, lx.off+3) {
		lx.advance(3)
		name := lx.ident()
		if isInvalidRawIdent(name) {
			lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: fmt.Sprintf("`%s` cannot be a raw lifetime", name)})
		}
		lx.emit(Token{Kind: Lifetime, Text: "'" + name, Raw: true, Pos: start, Joint: true})
		return nil
	}
	if isIdentStart(r) || ('0' <= r && r <= '9') {
		// Check if ident-continue chars are immediately closed by `'`, which
		// rustc lexes as a multi-codepoint char literal (`'ab'`, `'123'`).
		end := lx.off + 1
		for end < len(lx.src) {
			cr, cs := utf8.DecodeRuneInString(lx.src[end:])
			if !isIdentContinue(cr) {
				break
			}
			end += cs
		}
		if end < len(lx.src) && lx.src[end] == '\'' {
			begin := lx.off
			lx.advance(end - lx.off + 1)
			lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: "character literal may only contain one codepoint"})
			lx.emit(Token{Kind: Char, Text: lx.src[begin:lx.off], Val: "\x00", Suffix: lx.suffix(), Pos: start, Joint: true})
			return nil
		}
		lx.advance(1)
		name := lx.ident()
		if '0' <= r && r <= '9' {
			lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: "lifetimes cannot start with a number"})
		} else if lx.ed >= Edition2021 && lx.off < len(lx.src) && lx.src[lx.off] == '#' {
			lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: fmt.Sprintf("prefix `'%s` is unknown", name)})
		}
		lx.emit(Token{Kind: Lifetime, Text: "'" + name, Pos: start, Joint: true})
		return nil
	}
	return lx.charLit(start, Char, "")
}

func (lx *lexer) charLit(start Pos, kind Kind, prefix string) error {
	begin := lx.off
	lx.advance(1) // opening '
	var val []byte
	r, size := lx.peekRune()
	switch {
	case size == 0 || r == '\n':
		return lx.unterminatedChar(start, kind)
	case r == '\\':
		v, err := lx.escape(start, kind == Byte, false)
		if err != nil {
			return err
		}
		val = v
	default:
		if r == '\'' {
			if lx.peekByte(1) == '\'' {
				lx.advance(2)
				lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: "character constant must be escaped: `'`"})
				lx.emit(Token{Kind: kind, Text: prefix + "'''", Val: "'", Suffix: lx.suffix(), Pos: start, Joint: true})
				return nil
			}
			lx.advance(1)
			lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: "empty character literal"})
			lx.emit(Token{Kind: kind, Text: prefix + "''", Val: "\x00", Suffix: lx.suffix(), Pos: start, Joint: true})
			return nil
		}
		if kind == Byte && r >= 0x80 {
			return lx.errf(start, "non-ASCII character in byte literal")
		}
		val = utf8.AppendRune(nil, r)
		lx.advance(size)
	}
	if lx.peekByte(0) != '\'' {
		// Scan up to newline or comment start for a closing quote; without
		// one, rustc reports the literal as unterminated (E0762/E0763).
		rest := lx.src[lx.off:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[:nl]
		}
		if c := strings.Index(rest, "//"); c >= 0 {
			rest = rest[:c]
		}
		if c := strings.Index(rest, "/*"); c >= 0 {
			rest = rest[:c]
		}
		closeIdx := strings.IndexByte(rest, '\'')
		if closeIdx < 0 {
			return lx.unterminatedChar(start, kind)
		}
		lx.advance(closeIdx + 1)
		lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: "character literal may only contain one codepoint"})
		lx.emit(Token{Kind: kind, Text: prefix + lx.src[begin:lx.off], Val: "\x00", Suffix: lx.suffix(), Pos: start, Joint: true})
		return nil
	}
	lx.advance(1)
	text := prefix + lx.src[begin:lx.off]
	lx.emit(Token{Kind: kind, Text: text, Val: string(val), Suffix: lx.suffix(), Pos: start, Joint: true})
	return nil
}

// unterminatedChar is rustc's error for a character (E0762) or byte (E0763)
// literal without its closing quote.
func (lx *lexer) unterminatedChar(start Pos, kind Kind) error {
	if kind == Byte {
		err := lx.errf(Pos{start.Line, start.Col + 1}, "unterminated byte constant") // rustc points past the `b`
		err.(*Error).Code = "E0763"
		return err
	}
	err := lx.errf(start, "unterminated character literal")
	err.(*Error).Code = "E0762"
	return err
}

func (lx *lexer) quoted(start Pos, kind Kind, prefix string) error {
	begin := lx.off
	lx.advance(1)
	var sb strings.Builder
	var nulPos Pos
	for {
		if lx.off >= len(lx.src) {
			if kind == ByteStr {
				err := lx.errf(Pos{start.Line, start.Col + 1}, "unterminated double quote byte string")
				err.(*Error).Code = "E0766"
				return err
			}
			err := lx.errf(start, "unterminated double quote string")
			err.(*Error).Code = "E0765"
			return err
		}
		c := lx.src[lx.off]
		if c == '"' {
			lx.advance(1)
			break
		}
		if c == '\\' {
			if lx.peekByte(1) == '\n' || (lx.peekByte(1) == '\r' && lx.peekByte(2) == '\n') {
				lx.advance(2)
				for {
					r, size := lx.peekRune()
					if size == 0 || !isWhite(r) {
						break
					}
					lx.advance(size)
				}
				continue
			}
			escPos := lx.pos()
			v, err := lx.escape(start, kind == ByteStr, kind == CStr)
			if err != nil {
				return err
			}
			if kind == CStr && nulPos.Line == 0 && len(v) == 1 && v[0] == 0 {
				nulPos = escPos
			}
			sb.Write(v)
			continue
		}
		if c == '\r' && lx.peekByte(1) == '\n' {
			lx.advance(1)
			continue
		}
		r, size := lx.peekRune()
		if kind == CStr && nulPos.Line == 0 && r == 0 {
			nulPos = lx.pos()
		}
		if kind == ByteStr && r >= 0x80 {
			return lx.errf(start, "non-ASCII character in byte string literal")
		}
		sb.WriteString(lx.src[lx.off : lx.off+size])
		lx.advance(size)
	}
	text := prefix + lx.src[begin:lx.off]
	val := sb.String()
	if kind == CStr && nulPos.Line != 0 {
		lx.soft = append(lx.soft, &Error{File: lx.file, Pos: nulPos, Msg: "null characters in C string literals are not supported"})
	}
	lx.emit(Token{Kind: kind, Text: text, Val: val, Suffix: lx.suffix(), Pos: start, Joint: true})
	return nil
}

func (lx *lexer) rawString(start Pos, kind Kind, prefix string) error {
	begin := lx.off
	hashes := 0
	for lx.peekByte(0) == '#' {
		hashes++
		lx.advance(1)
	}
	if lx.peekByte(0) != '"' {
		return lx.errf(start, "expected '\"' in raw string literal")
	}
	if hashes > 255 {
		lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: fmt.Sprintf("too many `#` symbols: raw strings may be delimited by up to 255 `#` symbols, but found %d", hashes)})
	}
	lx.advance(1)
	closing := "\"" + strings.Repeat("#", hashes)
	idx := strings.Index(lx.src[lx.off:], closing)
	if idx < 0 {
		err := lx.errf(start, "unterminated raw string")
		err.(*Error).Code = "E0748"
		return err
	}
	val := strings.ReplaceAll(lx.src[lx.off:lx.off+idx], "\r\n", "\n")
	if kind == CStr && strings.IndexByte(val, 0) >= 0 {
		lx.soft = append(lx.soft, &Error{File: lx.file, Pos: start, Msg: "null characters in C string literals are not supported"})
	}
	lx.advance(idx + len(closing))
	text := prefix + lx.src[begin:lx.off]
	lx.emit(Token{Kind: kind, Raw: true, Text: text, Val: val, Suffix: lx.suffix(), Pos: start, Joint: true})
	return nil
}

// escape decodes one escape sequence starting at a backslash.
func (lx *lexer) escape(start Pos, byteMode, cMode bool) ([]byte, error) {
	lx.advance(1)
	c := lx.peekByte(0)
	lx.advance(1)
	switch c {
	case 'n':
		return []byte{'\n'}, nil
	case 'r':
		return []byte{'\r'}, nil
	case 't':
		return []byte{'\t'}, nil
	case '\\':
		return []byte{'\\'}, nil
	case '0':
		return []byte{0}, nil
	case '\'':
		return []byte{'\''}, nil
	case '"':
		return []byte{'"'}, nil
	case 'x':
		if lx.off+2 > len(lx.src) {
			return nil, lx.errf(start, "invalid \\x escape")
		}
		v, err := strconv.ParseUint(lx.src[lx.off:lx.off+2], 16, 8)
		if err != nil {
			return nil, lx.errf(start, "invalid \\x escape")
		}
		lx.advance(2)
		if !byteMode && !cMode && v > 0x7f {
			return nil, lx.errf(start, "out of range hex escape")
		}
		if byteMode || cMode {
			return []byte{byte(v)}, nil
		}
		return []byte{byte(v)}, nil
	case 'u':
		if lx.peekByte(0) != '{' {
			return nil, lx.errf(start, "incorrect unicode escape sequence")
		}
		end := strings.IndexByte(lx.src[lx.off:], '}')
		if end < 0 {
			return nil, lx.errf(start, "unterminated unicode escape")
		}
		raw := lx.src[lx.off+1 : lx.off+end]
		if len(raw) == 0 {
			return nil, lx.errf(start, "empty unicode escape")
		}
		if raw[0] == '_' {
			return nil, lx.errf(start, "invalid start of unicode escape: '_'")
		}
		hex := strings.ReplaceAll(raw, "_", "")
		if len(hex) == 0 {
			return nil, lx.errf(start, "empty unicode escape")
		}
		if len(hex) > 6 {
			return nil, lx.errf(start, "overlong unicode escape")
		}
		v, err := strconv.ParseUint(hex, 16, 32)
		if err != nil || v > unicode.MaxRune || (v >= 0xD800 && v <= 0xDFFF) {
			return nil, lx.errf(start, "invalid unicode character escape")
		}
		lx.advance(end + 1)
		if byteMode {
			return nil, lx.errf(start, "unicode escape in byte string")
		}
		return utf8.AppendRune(nil, rune(v)), nil
	}
	return nil, lx.errf(start, "unknown character escape: `%c`", c)
}

var puncts3 = []string{"<<=", ">>=", "...", "..="}
var puncts2 = []string{
	"::", "->", "=>", "==", "!=", "<=", ">=", "&&", "||", "+=", "-=", "*=", "/=",
	"%=", "^=", "&=", "|=", "<<", ">>", "..",
}

const puncts1 = "+-*/%^!&|=<>@.,;:#$?~{}[]()"

func (lx *lexer) punct(start Pos) error {
	rest := lx.src[lx.off:]
	for _, p := range puncts3 {
		if strings.HasPrefix(rest, p) {
			lx.advance(3)
			lx.emit(Token{Kind: Punct, Text: p, Pos: start, Joint: true})
			return nil
		}
	}
	for _, p := range puncts2 {
		if strings.HasPrefix(rest, p) {
			lx.advance(2)
			lx.emit(Token{Kind: Punct, Text: p, Pos: start, Joint: true})
			return nil
		}
	}
	if strings.IndexByte(puncts1, rest[0]) >= 0 {
		lx.advance(1)
		lx.emit(Token{Kind: Punct, Text: rest[:1], Pos: start, Joint: true})
		return nil
	}
	r, _ := lx.peekRune()
	return lx.errf(start, "unknown start of token: %q", r)
}
