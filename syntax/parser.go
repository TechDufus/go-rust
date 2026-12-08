package syntax

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Parser parses a token stream into an AST. It panics internally with
// *Error and recovers at the public entry points.
type Parser struct {
	file     string
	toks     []Token
	pos      int
	eof      Token
	owned    bool // toks may be mutated (compound punctuation splitting)
	splits   int  // number of compound tokens split so far
	noStruct bool // struct literals forbidden (if/while/match/for heads)
	guard    bool // parsing a match guard: `let` scrutinees may be struct literals
	// exprAttrs records attributes in gated expression positions (File.ExprAttrs).
	exprAttrs    map[Expr]Pos
	exprAttrList []Attr
	// docEnd is the token index right after the last outer attribute list
	// that held a doc comment, docPos that comment's position: a parse
	// error there is a doc comment documenting nothing (E0584/E0585).
	docEnd int
	docPos Pos
	// gates records syntax that rustc gates before cfg-stripping (`do yeet`,
	// `super let`, ...): reported even inside #[cfg(false)] code.
	gates []Gate
	// recovering is set by ParseFileRecover: a syntax error in a block
	// statement or an item is recorded in errs and parsing resumes after
	// it, as rustc does.
	recovering bool
	errs       []*Error
	postErrs   []*Error // AST validation errors emitted only when no fatal parse error occurred
	// lets records the `let` expressions parsed, okLets those in a
	// condition position (see misplacedLets).
	lets   []*LetExpr
	okLets map[*LetExpr]letUse
	// underscores records `_` expressions parsed, okUnderscores those on
	// the LHS of an assignment (see misplacedUnderscores).
	underscores   []*UnderscoreExpr
	okUnderscores map[*UnderscoreExpr]bool
	// strictParams forbids anonymous fn parameters (`fn f(i32);`), which
	// only edition 2015 trait methods may have; inTrait/inImpl/inTraitImpl/
	// inExtern track the enclosing item container for validation; cfgDisabled
	// is true inside a #[cfg(false)] item/statement/arm.
	strictParams, inTrait, inImpl, inTraitImpl, inExtern, anonOK, cfgDisabled, inAttrMacro bool
	// edition is the source's edition (zero for macro fragments).
	edition Edition
}

// NewParser creates a parser over toks. The slice is not modified: it is
// copied on the first split of a compound punctuation token.
func NewParser(file string, toks []Token) *Parser {
	p := &Parser{file: file, toks: toks}
	if n := len(toks); n > 0 {
		p.eof = Token{Kind: EOF, Pos: toks[n-1].Pos}
	}
	return p
}

// Edition is a Rust edition (2015, 2018, 2021, 2024).
type Edition int

const (
	Edition2015 Edition = 2015
	Edition2018 Edition = 2018
	Edition2021 Edition = 2021
	Edition2024 Edition = 2024
)

// HeaderEdition reads a rustc test header `//@ edition: 2015` (a range
// `2015..2021` gives its first edition).
func HeaderEdition(src string) (Edition, bool) {
	for _, line := range strings.Split(src, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "//@")
		if !ok {
			continue
		}
		rest, ok = strings.CutPrefix(strings.TrimSpace(rest), "edition:")
		if !ok {
			continue
		}
		rest = strings.TrimSpace(rest)
		if len(rest) >= 4 {
			switch rest[:4] {
			case "2015":
				return Edition2015, true
			case "2018":
				return Edition2018, true
			case "2021":
				return Edition2021, true
			case "2024":
				return Edition2024, true
			}
		}
	}
	return 0, false
}

// ParseFile lexes and parses a source file of the given edition.
func ParseFile(name, src string, ed Edition) (f *File, err error) {
	toks, err := Lex(name, src, ed)
	if err != nil {
		return nil, err
	}
	p := NewParser(name, toks)
	p.strictParams, p.edition = ed != Edition2015, ed
	defer p.recover(&err)
	f = &File{Name: name}
	f.Attrs = p.parseInnerAttrs()
	for !p.atEOF() {
		f.Items = append(f.Items, p.parseItem())
	}
	f.ExprAttrs = p.exprAttrs
	f.ExprAttrList = p.exprAttrList
	f.Gates = p.gates
	if errs := p.misplacedLets(); len(errs) > 0 {
		return f, errs[0]
	}
	if errs := p.misplacedUnderscores(); len(errs) > 0 {
		return f, errs[0]
	}
	return f, nil
}

// ParseFileRecover parses like ParseFile, but recovers from syntax errors
// in items and block statements: it returns the file parsed so far
// (erroneous items and statements left out) with the syntax errors. err is
// set only for lexer errors and errors it cannot recover from.
func ParseFileRecover(name, src string, ed Edition) (f *File, errs []*Error, err error) {
	if strings.HasPrefix(src, "---") {
		fe := &Error{File: name, Pos: Pos{Line: 1, Col: 1}, Code: "E0658", Msg: "frontmatters are experimental"}
		return &File{Name: name}, []*Error{fe}, nil
	}
	toks, lexErrs, err := LexRecover(name, src, ed)
	if err != nil {
		return nil, lexErrs, err
	}
	p := NewParser(name, toks)
	p.strictParams, p.edition = ed != Edition2015, ed
	p.errs = lexErrs
	p.recovering = true
	defer p.recover(&err)
	f = &File{Name: name}
	f.Attrs = p.parseInnerAttrs()
	fatal := false
	for !p.atEOF() {
		start, nlets, nunder, npost := p.pos, len(p.lets), len(p.underscores), len(p.postErrs)
		var it Item
		if e := p.Try(func() { it = p.parseItem() }); e != nil {
			p.lets = p.lets[:nlets] // conditions of a failed parse are not judged
			p.underscores = p.underscores[:nunder]
			p.postErrs = p.postErrs[:npost]
			p.noteErr(e.(*Error))
			if e.(*Error).Fatal {
				fatal = true
				break
			}
			p.syncItem(start)
			continue
		}
		f.Items = append(f.Items, it)
	}
	f.ExprAttrs = p.exprAttrs
	f.ExprAttrList = p.exprAttrList
	f.Gates = p.gates
	p.errs = append(p.errs, p.misplacedLets()...)
	p.errs = append(p.errs, p.misplacedUnderscores()...)
	if !fatal {
		p.errs = append(p.errs, p.postErrs...)
	}
	return f, p.errs, nil
}

// noteErr records a recovered syntax error; past 64 of them parsing stops.
func (p *Parser) noteErr(e *Error) {
	p.errs = append(p.errs, e)
	if len(p.errs) > 64 {
		panic(e)
	}
}

// softErr reports a syntax error rustc recovers from without dropping
// anything: recorded when recovering, fatal otherwise.
func (p *Parser) softErr(pos Pos, msg string) {
	e := &Error{File: p.file, Pos: pos, Msg: msg}
	if !p.recovering {
		panic(e)
	}
	p.noteErr(e)
}

// syncItem moves past the item that began at token start: through its
// first `;` or brace-delimited body at bracket depth 0.
func (p *Parser) syncItem(start int) {
	depth := 0
	for i := start; i < len(p.toks); i++ {
		t := p.toks[i]
		switch {
		case t.Kind == EOF:
			p.pos = i
			return
		case t.Is("(") || t.Is("[") || t.Is("{"):
			depth++
		case t.Is(")") || t.Is("]") || t.Is("}"):
			depth--
			if depth <= 0 && (t.Is("}") || depth < 0) {
				p.pos = i + 1
				return
			}
		case t.Is(";") && depth == 0:
			p.pos = i + 1
			return
		}
	}
	p.pos = len(p.toks)
}

// syncAssocItem moves past an erroneous item inside `{ ... }` (impl, trait,
// or inline mod), stopping AT the enclosing `}` rather than consuming it.
func (p *Parser) syncAssocItem(start int) {
	depth := 0
	for i := start; i < len(p.toks); i++ {
		t := p.toks[i]
		switch {
		case t.Kind == EOF:
			p.pos = i
			return
		case t.Is("(") || t.Is("[") || t.Is("{"):
			depth++
		case t.Is(")") || t.Is("]") || t.Is("}"):
			if depth == 0 {
				if t.Is("}") {
					p.pos = i
				} else {
					p.pos = i + 1
				}
				return
			}
			depth--
			if depth == 0 && t.Is("}") {
				p.pos = i + 1
				return
			}
		case t.Is(";") && depth == 0:
			p.pos = i + 1
			return
		}
	}
	p.pos = len(p.toks)
}

// syncStmt moves past the block statement that began at token start: after
// its `;` at bracket depth 0, onto the closing brace of the block, or, for
// a block-like statement (`if`, `match`, loops, blocks), after the brace
// that closes it (unless an `else` follows).
func (p *Parser) syncStmt(start int) {
	depth := 0
	blockLike := false
	if start < len(p.toks) {
		s := p.toks[start]
		blockLike = s.Is("{") || s.Kind == Lifetime || s.Kind == Ident && !s.Raw && (s.Text == "if" || s.Text == "match" || s.Text == "while" || s.Text == "for" || s.Text == "loop" || s.Text == "unsafe")
	}
	for i := start; i < len(p.toks); i++ {
		t := p.toks[i]
		switch {
		case t.Kind == EOF:
			p.pos = i
			return
		case t.Is("(") || t.Is("[") || t.Is("{"):
			depth++
		case t.Is(")") || t.Is("]") || t.Is("}"):
			if depth == 0 {
				p.pos = i
				if i == start {
					p.pos = i + 1 // a stray closer: skip it
				}
				return
			}
			depth--
			if depth == 0 && blockLike && t.Is("}") && i+1 < len(p.toks) && !p.toks[i+1].Is("else") {
				p.pos = i + 1
				return
			}
		case t.Is(";") && depth == 0:
			p.pos = i + 1
			return
		}
	}
	p.pos = len(p.toks)
}

func (p *Parser) recover(err *error) {
	if r := recover(); r != nil {
		if e, ok := r.(*Error); ok {
			*err = e
			return
		}
		panic(r)
	}
}

// Try runs fn and converts a parse panic into an error.
func (p *Parser) Try(fn func()) (err error) {
	defer p.recover(&err)
	fn()
	return nil
}

// ---------------------------------------------------------------------------
// Public entry points used by macro expansion.

func (p *Parser) AtEOF() bool { return p.atEOF() }

func (p *Parser) ParseExprAll() (e Expr, err error) {
	defer p.recover(&err)
	e = p.parseExpr()
	p.expectEOF()
	return
}

// ParseExprAllRecover parses an expression with soft-error recovery enabled.
func (p *Parser) ParseExprAllRecover() (e Expr, errs []*Error, err error) {
	p.recovering = true
	defer p.recover(&err)
	e = p.parseExpr()
	if !p.atEOF() {
		p.expectEOF()
	}
	return e, p.errs, nil
}

func (p *Parser) ParseTypeAll() (t Type, err error) {
	defer p.recover(&err)
	t = p.parseType()
	p.expectEOF()
	return
}

func (p *Parser) ParsePatAll() (pt Pat, err error) {
	defer p.recover(&err)
	pt = p.parsePat()
	p.expectEOF()
	return
}

func (p *Parser) ParseItemsAll() (items []Item, err error) {
	defer p.recover(&err)
	for !p.atEOF() {
		items = append(items, p.parseItem())
	}
	return
}

// ParseStmtsAll parses a statement list (a block body without braces).
// The final expression, if any, is returned as an ExprStmt with Semi=false.
func (p *Parser) ParseStmtsAll() (stmts []Stmt, err error) {
	defer p.recover(&err)
	stmts = p.parseStmtsUntil(EOF, "")
	return
}

// ParseStmtsAllRecover parses a statement list with soft-error recovery enabled.
func (p *Parser) ParseStmtsAllRecover() (stmts []Stmt, errs []*Error, err error) {
	p.recovering = true
	defer p.recover(&err)
	stmts = p.parseStmtsUntil(EOF, "")
	return stmts, p.errs, nil
}

// ParseExprPrefix parses one expression at the start of the stream and
// reports how many input tokens it consumed.
func (p *Parser) ParseExprPrefix() (e Expr, n int, err error) {
	defer p.recover(&err)
	e = p.parseExpr()
	return e, p.Consumed(), nil
}

// ParseFragment parses a macro_rules fragment of the given kind from the
// front of the stream.
func (p *Parser) ParseFragment(kind string) (node any, err error) {
	defer p.recover(&err)
	switch kind {
	case "expr", "expr_2021":
		node = p.parseExpr()
	case "ty":
		node = p.parseType()
	case "pat":
		node = p.parsePat()
	case "pat_param":
		node = p.parsePatNoTopAlt()
	case "path":
		node = p.parsePath(pathType)
	case "block":
		node = p.parseBlock()
	case "stmt":
		node = p.parseStmtFragment()
	case "item":
		node = p.parseItem()
	case "literal":
		node = p.parseLiteralFragment()
	case "meta":
		p.parseMeta()
	case "vis":
		v := p.parseVis()
		node = &v
	default:
		p.fail("unsupported fragment %s", kind)
	}
	return
}

// Consumed returns how many tokens of the original input have been
// consumed, accounting for split compound punctuation.
func (p *Parser) Consumed() int { return p.pos - p.splits }

// ---------------------------------------------------------------------------
// Token helpers

func (p *Parser) tok() *Token {
	if p.pos < len(p.toks) {
		return &p.toks[p.pos]
	}
	return &p.eof
}

func (p *Parser) peek(n int) Token {
	if p.pos+n < len(p.toks) {
		return p.toks[p.pos+n]
	}
	return p.eof
}

func (p *Parser) atEOF() bool { return p.tok().Kind == EOF }

func (p *Parser) next() Token {
	t := *p.tok()
	if t.Kind != EOF {
		p.pos++
	}
	return t
}

func (p *Parser) is(s string) bool { return p.tok().Is(s) }

func (p *Parser) isAt(n int, s string) bool { return p.peek(n).Is(s) }

func (p *Parser) eat(s string) bool {
	if p.is(s) {
		p.pos++
		return true
	}
	return false
}

func (p *Parser) fail(format string, args ...any) {
	e := &Error{File: p.file, Pos: p.tok().Pos, Msg: fmt.Sprintf(format, args...)}
	const nothing = "found a documentation comment that doesn't document anything"
	switch t := p.tok(); {
	case t.Doc && p.isAt(1, "!"):
		e.Code, e.Msg = "E0753", "expected outer doc comment"
	case t.Doc:
		e.Code, e.Msg = "E0585", nothing
	case p.docEnd > 0 && p.docEnd == p.pos:
		e.Code, e.Pos = "E0585", p.docPos
		if strings.Contains(e.Msg, "item") {
			e.Code = "E0584" // where an item was expected
		}
		e.Msg = nothing
	}
	panic(e)
}

func (p *Parser) expect(s string) Token {
	if p.is(s) {
		return p.next()
	}
	if p.splitPunct(s) {
		return p.next()
	}
	p.fail("expected `%s`, found `%s`", s, p.tok().String())
	return Token{}
}

func (p *Parser) expectEOF() {
	if !p.atEOF() {
		p.fail("unexpected token `%s`", p.tok().String())
	}
}

// splitPunct splits a compound punctuation token whose prefix is s, so that
// the current token becomes s. Used for `>>` in generics, `&&` in
// references, `||` in closures, and similar.
func (p *Parser) splitPunct(s string) bool {
	t := *p.tok()
	if t.Kind != Punct || len(t.Text) <= len(s) || !strings.HasPrefix(t.Text, s) {
		return false
	}
	rest := t
	rest.Text = t.Text[len(s):]
	rest.Pos.Col += int32(len(s))
	first := t
	first.Text = s
	first.Joint = true
	if !p.owned {
		p.toks = append(make([]Token, 0, len(p.toks)+4), p.toks...)
		p.owned = true
	}
	p.toks = append(p.toks, Token{})
	copy(p.toks[p.pos+2:], p.toks[p.pos+1:])
	p.toks[p.pos] = first
	p.toks[p.pos+1] = rest
	p.splits++
	return true
}

// eatSplit is like eat but also splits a compound token.
func (p *Parser) eatSplit(s string) bool {
	if p.eat(s) {
		return true
	}
	if p.splitPunct(s) {
		p.pos++
		return true
	}
	return false
}

// isSplit reports whether the current token is s or starts with s.
func (p *Parser) isSplit(s string) bool {
	t := p.tok()
	return t.Kind == Punct && strings.HasPrefix(t.Text, s)
}

func (p *Parser) expectIdent() string {
	t := p.tok()
	if t.Kind == Ident && t.IsPlainIdent() {
		p.pos++
		return t.Text
	}
	if p.recovering && t.Kind == Int && t.Suffix != "" {
		name := t.Text + t.Suffix
		p.softErr(t.Pos, fmt.Sprintf("expected identifier, found `%s`", name))
		p.pos++
		return name
	}
	p.fail("expected identifier, found `%s`", t.String())
	return ""
}

// expectIdentOrKw accepts any identifier including keywords (for fields,
// method names after `.`, etc. raw idents are allowed too).
func (p *Parser) expectAnyIdent() string {
	t := p.tok()
	if t.Kind == Ident {
		p.pos++
		return t.Text
	}
	p.fail("expected identifier, found `%s`", t.String())
	return ""
}

// expectNameIdent expects an identifier that names a field or binding:
// reserved keywords are rejected (`struct S { let: i32 }`), raw
// identifiers (`r#let`) are accepted.
func (p *Parser) expectNameIdent() string {
	t := p.tok()
	if t.Kind == Ident && !t.IsPlainIdent() && !t.Raw {
		p.fail("expected identifier, found keyword `%s`", t.Text)
	}
	return p.expectAnyIdent()
}

func (p *Parser) isKw(s string) bool {
	t := p.tok()
	return t.Kind == Ident && !t.Raw && t.Text == s
}

func (p *Parser) isKwAt(n int, s string) bool {
	t := p.peek(n)
	return t.Kind == Ident && !t.Raw && t.Text == s
}

// tokenTree consumes a delimited group and returns its inner tokens.
func (p *Parser) tokenTree() (delim byte, inner []Token) {
	open := p.tok()
	var closeS string
	switch open.Text {
	case "(":
		closeS = ")"
	case "[":
		closeS = "]"
	case "{":
		closeS = "}"
	default:
		if open.Kind == Punct {
			p.fail("expected delimiter, found `%s`", open.Text)
		}
		p.fail("expected delimiter, found `%s`", open.String())
	}
	delim = open.Text[0]
	p.pos++
	start := p.pos
	depth := 0
	for {
		t := p.tok()
		if t.Kind == EOF {
			p.fail("unclosed delimiter `%c`", delim)
		}
		if t.Kind == Punct {
			switch t.Text {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth == 0 {
					if t.Text != closeS {
						p.fail("mismatched closing delimiter `%s`", t.Text)
					}
					inner = p.toks[start:p.pos]
					p.pos++
					return
				}
				depth--
			}
		}
		p.pos++
	}
}

// skipTokenTree skips a single token tree (a token or delimited group).
func (p *Parser) skipTokenTree() []Token {
	start := p.pos
	if p.is("(") || p.is("[") || p.is("{") {
		p.tokenTree()
	} else {
		p.next()
	}
	return p.toks[start:p.pos]
}

// ---------------------------------------------------------------------------
// Attributes and visibility

func (p *Parser) parseInnerAttrs() []Attr {
	var attrs []Attr
	for p.is("#") && p.isAt(1, "!") && p.isAt(2, "[") {
		pos := p.tok().Pos
		p.pos += 2
		attrs = appendAttr(attrs, p.parseAttrBody(pos, true))
	}
	return attrs
}

func (p *Parser) parseOuterAttrs() []Attr {
	var attrs []Attr
	doc := false
	for p.is("#") && p.isAt(1, "[") {
		pos := p.tok().Pos
		if p.tok().Doc {
			doc, p.docPos = true, pos
		}
		p.pos++
		attrs = appendAttr(attrs, p.parseAttrBody(pos, false))
	}
	if doc {
		p.docEnd = p.pos
	}
	return attrs
}

// appendAttr appends a, expanding cfg_attr.
func appendAttr(attrs []Attr, a Attr) []Attr {
	if a.Path == "cfg_attr" && a.UnsafePos.Line == 0 { // `unsafe(cfg_attr(..))` is kept for the checker to report
		return append(attrs, expandCfgAttr(a)...)
	}
	return append(attrs, a)
}

// cfgOff parses outer attributes and reports whether a #[cfg] disables the
// element that follows.
func (p *Parser) cfgOff() bool {
	return !CfgTrue(p.parseOuterAttrs())
}

func (p *Parser) parseAttrBody(pos Pos, inner bool) Attr {
	_, toks := p.tokenTree()
	a := Attr{Pos: pos, Inner: inner}
	setAttrPath(&a, toks)
	p.checkAttrMeta(a)
	return a
}

// setAttrPath sets the path (the leading identifiers joined by ::) and the
// tokens after it of a from the attribute's tokens, unwrapping
// `unsafe(..)` (recorded in UnsafePos).
func setAttrPath(a *Attr, toks []Token) {
	if len(toks) > 2 && toks[0].Is("unsafe") && !toks[0].Raw && toks[1].Is("(") && toks[len(toks)-1].Is(")") {
		a.UnsafePos, a.NamePos = toks[0].Pos, toks[2].Pos
		toks = toks[2 : len(toks)-1]
	}
	i := 0
	var parts []string
	for i < len(toks) && toks[i].Kind == Ident {
		parts = append(parts, toks[i].Text)
		i++
		if i < len(toks) && toks[i].Is("::") {
			i++
			continue
		}
		break
	}
	a.Path = strings.Join(parts, "::")
	a.Tokens = toks[i:]
}

func (p *Parser) parseMeta() {
	p.parsePath(pathMod)
	if p.is("(") || p.is("[") || p.is("{") {
		p.tokenTree()
	} else if p.eat("=") {
		p.parseExpr()
	}
}

func (p *Parser) parseVis() Vis {
	if p.isKw("crate") && !p.isAt(1, "::") {
		p.next()
		return Vis{Pub: true, Scope: "crate"}
	}
	if !p.isKw("pub") {
		return Vis{}
	}
	p.next()
	v := Vis{Pub: true}
	if p.is("(") {
		t1 := p.peek(1)
		switch {
		case (t1.Is("crate") || t1.Is("self") || t1.Is("super")) && p.isAt(2, ")"):
			v.Scope = t1.Text
			v.Pos = t1.Pos
			p.pos += 3
		case t1.Is("in"):
			p.pos += 2
			path := p.parsePath(pathMod)
			v.Scope = "in " + pathString(path)
			v.Pos = path.Pos
			v.Path = path
			p.expect(")")
		default:
			if p.recovering && p.restrictedVisNoInAhead() {
				p.next() // eat `(`
				p.softCodeErr(t1.Pos, "E0704", "incorrect visibility restriction")
				p.parsePath(pathMod)
				p.expect(")")
			}
		}
	}
	return v
}

// restrictedVisNoInAhead reports whether `pub(path)` is a visibility
// restriction missing `in` (like `pub(a) fn f()` or `pub(crate::a) x: usize`),
// as opposed to a tuple-struct field type like `struct S(pub(T))`.
func (p *Parser) restrictedVisNoInAhead() bool {
	if !p.is("(") {
		return false
	}
	i := 1
	if p.peek(i).Is("::") {
		i++
	}
	if p.peek(i).Kind != Ident {
		return false
	}
	i++
	for p.peek(i).Is("::") && p.peek(i+1).Kind == Ident {
		i += 2
	}
	if !p.peek(i).Is(")") {
		return false
	}
	after := p.peek(i + 1)
	return after.Kind == Ident || after.Is("#")
}

func pathString(path *Path) string {
	var sb strings.Builder
	if path.Global {
		sb.WriteString("::")
	}
	for i, s := range path.Segments {
		if i > 0 {
			sb.WriteString("::")
		}
		sb.WriteString(s.Name)
	}
	return sb.String()
}

// ---------------------------------------------------------------------------
// Items

func (p *Parser) isItemStart() bool {
	i := 0
	t := p.peek(0)
	if t.Kind == Interp {
		_, ok := t.Node.(Item)
		return ok
	}
	if t.Is("pub") || (t.Is("crate") && !p.isAt(1, "::")) {
		return true
	}
	for {
		t = p.peek(i)
		if t.Kind != Ident || (t.Raw && !(t.Plain && t.Text == "async")) {
			return false
		}
		switch t.Text {
		case "fn", "struct", "enum", "impl", "trait", "type", "mod", "use", "static", "macro":
			return !(t.Text == "static" && (p.peek(i+1).Is("|") || p.peek(i+1).Is("||") || p.peek(i+1).Is("move")))
		case "const":
			n := p.peek(i + 1)
			if p.blockAt(i+1) || n.Is("move") || n.Is("|") || n.Is("||") {
				return false
			}
			if n.Is("async") || n.Is("unsafe") || n.Is("extern") || n.Is("fn") || n.Is("impl") || n.Is("trait") {
				i++
				continue
			}
			return true
		case "unsafe":
			if p.blockAt(i + 1) {
				return false
			}
			i++
			continue
		case "async":
			n := p.peek(i + 1)
			if p.blockAt(i+1) || n.Is("move") || n.Is("|") || n.Is("||") {
				return false
			}
			if t.Plain && !(n.Is("fn") || n.Is("unsafe") || n.Is("extern") || n.Is("const")) {
				return false
			}
			i++
			continue
		case "extern":
			return true
		case "default", "auto", "safe":
			n := p.peek(i + 1)
			if n.Is("fn") || n.Is("impl") || n.Is("trait") || n.Is("unsafe") || n.Is("async") || n.Is("const") || n.Is("type") || n.Is("static") || n.Is("extern") {
				i++
				continue
			}
			return false
		case "union":
			return p.peek(i+1).IsPlainIdent() && (p.peek(i+2).Is("{") || p.peek(i+2).Is("<") || p.peek(i+2).Is("where"))
		case "macro_rules":
			return p.peek(i+1).Is("!") && p.peek(i+2).Kind == Ident
		}
		return false
	}
}

func (p *Parser) parseItem() Item {
	if t := p.tok(); t.Kind == Interp {
		if it, ok := t.Node.(Item); ok {
			p.next()
			return it
		}
	}
	attrs := p.parseOuterAttrs()
	if t := p.tok(); t.Kind == Interp {
		if it, ok := t.Node.(Item); ok {
			p.next()
			if len(attrs) > 0 {
				if pa, ok2 := it.(interface{ PrependAttrs([]Attr) }); ok2 {
					pa.PrependAttrs(attrs)
				}
			}
			return it
		}
	}
	savedCfg, savedMac := p.cfgDisabled, p.inAttrMacro
	if !CfgTrue(attrs) {
		p.cfgDisabled = true
	}
	if hasProcMacroAttr(attrs) {
		p.inAttrMacro = true
	}
	defer func() { p.cfgDisabled, p.inAttrMacro = savedCfg, savedMac }()
	pos := p.tok().Pos
	vis := p.parseVis()
	base := ItemBase{Pos: pos, Attrs: attrs, Vis: vis}
	item := p.parseItemKind(base)
	if item == nil {
		p.fail("expected item, found `%s`", p.tok().String())
	}
	return item
}

func (p *Parser) parseItemKind(base ItemBase) Item {
	t := p.tok()
	switch {
	case p.isKw("const") && p.isAt(1, "{"):
		// `const { .. }` item: `const _: () = { .. };`
		p.gate("const block items are experimental")
		p.next()
		return &ConstItem{ItemBase: base, Name: "_", Type: &TupleType{}, Value: p.parseBlock()}
	case t.Is("reuse") && (p.peek(1).Kind == Ident || p.isAt(1, "::") || p.isAt(1, "<")):
		p.gate("functions delegation is not yet fully implemented")
		p.next()
		for !p.atEOF() && !p.is(";") && !p.is("{") {
			p.next()
		}
		if p.is("{") {
			p.tokenTree()
		} else {
			p.expect(";")
		}
		return &DelegationItem{ItemBase: base}
	case p.isKw("use"):
		p.next()
		tree := p.parseUseTree()
		p.expect(";")
		return &UseItem{ItemBase: base, Tree: tree}
	case p.isKw("struct"):
		p.next()
		return p.parseStruct(base, false)
	case t.Is("union") && p.peek(1).IsPlainIdent():
		p.next()
		return p.parseStruct(base, true)
	case p.isKw("enum"):
		p.next()
		return p.parseEnum(base)
	case p.isKw("type"):
		p.next()
		return p.parseTypeAlias(base)
	case p.isKw("mod"):
		p.next()
		return p.parseMod(base, false)
	case p.isKw("unsafe") && p.isKwAt(1, "mod"):
		p.pos += 2
		return p.parseMod(base, true)
	case p.isKw("trait"):
		p.next()
		return p.parseTrait(base, false, false)
	case (p.isKw("unsafe") || t.Is("auto")) && (p.isKwAt(1, "trait") || (p.peek(1).Is("auto") && p.isKwAt(2, "trait"))):
		unsafe, auto := false, false
		for !p.isKw("trait") {
			if p.isKw("unsafe") {
				unsafe = true
			} else {
				auto = true
			}
			p.next()
		}
		p.next()
		return p.parseTrait(base, unsafe, auto)
	case p.isKw("impl") || ((p.isKw("unsafe") || t.Is("default") || p.isKw("const")) && p.implAhead()):
		it := &ImplItem{ItemBase: base}
		for !p.isKw("impl") {
			switch {
			case p.isKw("unsafe"):
				it.Unsafe = true
			case p.isKw("const"):
				it.Const = true
			default:
				it.Default = true
			}
			p.next()
		}
		p.next()
		return p.parseImpl(it)
	case p.isKw("static") && !p.peek(1).Is("|") && !p.peek(1).Is("||"):
		p.next()
		s := &StaticItem{ItemBase: base}
		s.Mut = p.eat("mut")
		s.Name = p.expectIdent()
		p.expect(":")
		s.Type = p.parseType()
		if p.eat("=") {
			savedEx := p.inExtern
			p.inExtern = false
			s.Value = p.parseExpr()
			p.inExtern = savedEx
			if p.inExtern && CfgTrue(base.Attrs) {
				p.astErr(base.Pos, "incorrect `static` inside `extern` block")
			}
		}
		p.expect(";")
		return s
	case (t.Is("safe") || p.isKw("unsafe")) && p.isKwAt(1, "static"):
		p.next()
		return p.parseItemKind(base)
	case p.isKw("const") && (p.peek(1).IsPlainIdent() || p.peek(1).Is("_")) && !p.isKwAt(1, "fn") && !p.peek(1).Is("unsafe") && !p.peek(1).Is("async") && !p.peek(1).Is("extern"):
		p.next()
		if p.inExtern {
			p.softErr(base.Pos, "extern items cannot be `const`")
		}
		c := &ConstItem{ItemBase: base}
		if p.eat("_") {
			c.Name = "_"
		} else {
			c.Name = p.expectIdent()
		}
		c.Generics = p.parseGenericParams()
		if p.eat(":") {
			c.Type = p.parseType()
		}
		if p.eat("=") {
			savedEx := p.inExtern
			p.inExtern = false
			c.Value = p.parseExpr()
			p.inExtern = savedEx
		} else if !p.inExtern && !p.inTrait && !p.inImpl && CfgTrue(base.Attrs) {
			p.astErr(base.Pos, "free constant item without body")
		}
		p.parseWhere(&c.Generics)
		p.expect(";")
		return c
	case p.isKw("extern") && p.isKwAt(1, "crate"):
		p.pos += 2
		e := &ExternCrateItem{ItemBase: base}
		if p.isKw("self") {
			p.next()
			e.Name = "self"
		} else {
			e.Name = p.expectIdent()
		}
		if p.eat("as") {
			if p.eat("_") {
				e.Rename = "_"
			} else {
				e.Rename = p.expectIdent()
			}
		}
		p.expect(";")
		return e
	case (p.isKw("extern") && (p.peek(1).Is("{") || (isABI(p.peek(1)) && p.peek(2).Is("{")))) ||
		(p.isKw("unsafe") && p.isKwAt(1, "extern") && (p.peek(2).Is("{") || (isABI(p.peek(2)) && p.peek(3).Is("{")))):
		if base.Vis.Pub && CfgTrue(base.Attrs) {
			p.astCodeErr(base.Pos, "E0449", "visibility qualifiers are not permitted here")
		}
		eb := &ExternBlockItem{ItemBase: base}
		if p.eat("unsafe") {
			eb.Unsafe = true
		}
		p.next()
		if isABI(*p.tok()) {
			abiTok := p.next()
			p.checkLitSuffix(abiTok)
			eb.ABIPos = abiTok.Pos
			eb.ABI = abiVal(abiTok)
			p.checkABI(eb.ABIPos, eb.ABI)
		}
		p.expect("{")
		p.parseInnerAttrs()
		savedEx, savedTr, savedIm, savedTI := p.inExtern, p.inTrait, p.inImpl, p.inTraitImpl
		p.inExtern, p.inTrait, p.inImpl, p.inTraitImpl = true, false, false, false
		for !p.is("}") {
			eb.Items = append(eb.Items, p.parseItem())
		}
		p.inExtern, p.inTrait, p.inImpl, p.inTraitImpl = savedEx, savedTr, savedIm, savedTI
		p.expect("}")
		return eb
	case t.Is("macro_rules") && p.peek(1).Is("!") && p.peek(2).Kind == Ident:
		if base.Vis.Pub {
			p.softErr(base.Pos, "can't qualify macro_rules invocation with `pub`")
		}
		p.pos += 2
		m := &MacroRulesItem{ItemBase: base, Name: p.expectAnyIdent()}
		delim, body := p.tokenTree()
		if delim != '{' {
			p.expect(";")
		}
		m.Rules = p.parseMacroRules(body)
		if len(m.Rules) == 0 {
			p.softErr(base.Pos, "macros must contain at least one rule")
		}
		return m
	case p.isKw("macro") && p.peek(1).Kind == Ident:
		p.next()
		m := &Macro2Item{ItemBase: base, Name: p.expectAnyIdent()}
		if p.is("(") {
			_, matcher := p.tokenTree()
			_, body := p.tokenTree()
			m.Rules = []MacroRule{{Matcher: matcher, Body: body}}
		} else {
			_, body := p.tokenTree()
			m.Rules = p.parseMacroRules(body)
		}
		return m
	}
	if p.isFnAhead() {
		return p.parseFn(base)
	}
	// Macro invocation in item position.
	if (t.Kind == Ident || t.Is("::")) && p.macroCallAhead() {
		if base.Vis.Pub {
			p.astErr(base.Pos, "can't qualify macro invocation with `pub`")
		}
		mac := p.parseMacroCallFromPath(p.parsePath(pathMod))
		if mac.Delim != '{' {
			p.expect(";")
		} else {
			p.eat(";")
		}
		return &MacroItem{ItemBase: base, Mac: mac}
	}
	return nil
}

// implAhead reports whether a prefix of qualifiers leads to `impl`.
func (p *Parser) implAhead() bool {
	for i := range 4 {
		t := p.peek(i)
		if t.Is("impl") {
			return true
		}
		if !(t.Is("unsafe") || t.Is("default") || t.Is("const")) {
			return false
		}
	}
	return false
}

func (p *Parser) isFnAhead() bool {
	for i := 0; i < 6; i++ {
		t := p.peek(i)
		switch {
		case t.Is("fn"):
			return true
		case t.Is("const") || t.Is("async") || (t.Kind == Ident && t.Plain && t.Text == "async") || t.Is("unsafe") || t.Is("default") || t.Is("safe"):
			continue
		case t.Is("extern"):
			if isABI(p.peek(i + 1)) {
				i++
			}
			continue
		}
		return false
	}
	return false
}

// isABI reports whether t is an ABI string: a string literal, possibly
// an interpolated `$abi:literal`.
func isABI(t Token) bool {
	if t.Kind == Str {
		return true
	}
	if t.Kind == Interp {
		l, ok := t.Node.(*LitExpr)
		return ok && l.Kind == LitStr
	}
	return false
}

func abiVal(t Token) string {
	if l, ok := t.Node.(*LitExpr); ok && t.Kind == Interp {
		return l.Val
	}
	return t.Val
}

// macroCallAhead reports whether a path followed by `!` begins here.
func (p *Parser) macroCallAhead() bool {
	i := 0
	if p.peek(0).Is("::") {
		i++
	}
	for {
		t := p.peek(i)
		if t.Kind != Ident || (t.IsKeyword() && !t.Is("self") && !t.Is("Self") && !t.Is("super") && !t.Is("crate")) {
			return false
		}
		i++
		if p.peek(i).Is("::") {
			i++
			continue
		}
		return p.peek(i).Is("!") && (p.peek(i+1).Is("(") || p.peek(i+1).Is("[") || p.peek(i+1).Is("{"))
	}
}

func (p *Parser) parseMacroCallFromPath(path *Path) *MacroCall {
	site := p.tok().Site
	p.expect("!")
	delim, toks := p.tokenTree()
	return &MacroCall{Pos: path.Pos, Path: path, Delim: delim, Tokens: toks, Site: site}
}

// parseMacroRules splits the body of macro_rules! into rules.
func (p *Parser) parseMacroRules(body []Token) []MacroRule {
	sub := NewParser(p.file, body)
	var rules []MacroRule
	for !sub.atEOF() {
		if sub.is("attr") && sub.isAt(1, "(") {
			p.gateAt(sub.tok().Pos, "`macro_rules!` attributes are unstable")
			sub.next()
			sub.tokenTree()
		} else if sub.is("derive") && sub.isAt(1, "(") {
			p.gateAt(sub.tok().Pos, "`macro_rules!` derives are unstable")
			sub.next()
			sub.tokenTree()
		}
		_, matcher := sub.tokenTree()
		sub.expect("=>")
		_, trans := sub.tokenTree()
		rules = append(rules, MacroRule{Matcher: matcher, Body: trans})
		if !sub.eat(";") {
			break
		}
	}
	sub.expectEOF()
	return rules
}

func (p *Parser) parseUseTree() *UseTree {
	ut := &UseTree{Pos: p.tok().Pos}
	if t := p.tok(); p.eat("::") {
		ut.Path = append(ut.Path, "")
		ut.SegPos = append(ut.SegPos, t.Pos)
	}
	for {
		if p.eat("*") {
			ut.Glob = true
			return ut
		}
		if p.is("{") {
			p.next()
			ut.Nested = true
			for !p.is("}") {
				if p.is("#") && p.peek(1).Is("[") {
					p.astErr(p.tok().Pos, "attributes are not allowed inside imports")
					_ = p.parseOuterAttrs()
					continue
				}
				ut.Children = append(ut.Children, p.parseUseTree())
				if !p.eat(",") {
					break
				}
			}
			p.expect("}")
			return ut
		}
		if t := p.tok(); t.Kind == Interp {
			// `use $p::{Z};` with `$p:path`.
			if path := interpPath(t.Node); path != nil {
				p.next()
				if path.Global && len(ut.Path) == 0 {
					ut.Path = append(ut.Path, "")
					ut.SegPos = append(ut.SegPos, t.Pos)
				}
				for _, s := range path.Segments {
					ut.SegPos = append(ut.SegPos, s.Pos)
					ut.Path = append(ut.Path, s.Name)
				}
				if !p.eat("::") {
					break
				}
				continue
			}
		}
		ut.SegPos = append(ut.SegPos, p.tok().Pos)
		ut.Path = append(ut.Path, p.expectAnyIdent())
		if !p.eat("::") {
			break
		}
	}
	if p.eat("as") {
		if p.eat("_") {
			ut.Rename = "_"
		} else {
			ut.Rename = p.expectIdent()
		}
	}
	return ut
}

// interpPath extracts the path of an interpolated path/type/expr fragment.
func interpPath(n any) *Path {
	switch n := n.(type) {
	case *Path:
		return n
	case *PathExpr:
		return n.Path
	case *PathType:
		return n.Path
	}
	return nil
}

func (p *Parser) parseFn(base ItemBase) *FnItem {
	f := &FnItem{ItemBase: base}
	// rustc requires `default? const? async? (unsafe|safe)? extern? fn`.
	rank := 0
	for !p.isKw("fn") {
		r := 0
		switch {
		case p.isKw("const"):
			f.Sig.Const, r = true, 2
		case p.isKw("async") || (p.tok().Kind == Ident && p.tok().Plain && p.tok().Text == "async"):
			if p.tok().Plain {
				p.softCodeErr(p.tok().Pos, "E0670", "`async fn` is not permitted in Rust 2015")
			}
			f.Sig.Async, r = true, 3
		case p.isKw("unsafe"):
			f.Sig.Unsafe, r = true, 4
		case p.is("default"):
			f.Default, r = true, 1
		case p.is("safe"):
			f.Sig.Safe, r = true, 4
		case p.isKw("extern"):
			r = 5
		}
		if r != 0 && r <= rank {
			if p.recovering && rank == 3 && r == 2 {
				p.softErr(p.tok().Pos, "expected one of `extern`, `fn`, `safe`, or `unsafe`, found keyword `const`")
			} else {
				p.qualifierOrderErr(rank)
			}
		}
		if r > rank {
			rank = r
		}
		if p.isKw("extern") {
			f.Sig.Extern = true
			if isABI(p.peek(1)) {
				p.next()
				abiTok := *p.tok()
				p.checkLitSuffix(abiTok)
				f.Sig.ABI = abiVal(abiTok)
				f.Sig.ABIPos = abiTok.Pos
				p.checkABI(f.Sig.ABIPos, f.Sig.ABI)
			} else {
				f.Sig.ABI = "C"
			}
		}
		p.next()
	}
	if f.Sig.Const && f.Sig.Async && CfgTrue(base.Attrs) {
		p.astErr(f.Pos, "functions cannot be both `const` and `async`")
	}
	p.next()
	inTrait, inImpl, inTraitImpl, inExtern := p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern
	p.anonOK = inTrait && !p.strictParams
	p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern = false, false, false, false
	defer func() { p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern = inTrait, inImpl, inTraitImpl, inExtern }()
	f.Sig.NamePos = p.tok().Pos
	f.Name = p.expectIdent()
	f.Sig.GenPos = p.tok().Pos
	f.Sig.Generics = p.parseGenericParams()
	if CfgTrue(base.Attrs) && !p.inAttrMacro {
		p.checkGenericDefaultsAllowed(f.Sig.Generics)
	}
	p.parseFnParams(&f.Sig)
	if p.eat("->") {
		if p.recovering && (p.isKw("return") || p.isKw("break") || p.isKw("yield")) {
			t := p.next()
			p.softErr(t.Pos, fmt.Sprintf("expected type, found keyword `%s`", t.Text))
			if inImpl {
				p.skipToDelim("}", "}")
				f.Sig.Ret = &InferType{}
				return f
			}
			f.Sig.Ret = &InferType{}
		} else {
			f.Sig.Ret = p.parseTypeNoBoundsPlus()
		}
	}
	p.parseWhere(&f.Sig.Generics)
	if p.eat(";") {
		if !inTrait && !inExtern && CfgTrue(base.Attrs) && !p.inAttrMacro {
			if inImpl {
				p.astErr(f.Pos, "associated function in `impl` without body")
			} else {
				p.astErr(f.Pos, "free function without a body")
			}
		}
		return f
	}
	f.Body = p.parseBlock()
	return f
}

// qualifierOrderErr fails at a fn qualifier that comes too late after one
// of the given rank (see parseFn), with rustc's message.
func (p *Parser) qualifierOrderErr(rank int) {
	t := p.tok()
	switch {
	case rank == 5 && (t.Is("unsafe") || t.Is("safe")):
		p.fail("expected `fn`, found keyword `%s`", t.Text)
	case rank == 5:
		// `extern "C"` then not `fn`: rustc takes an extern block and gives
		// up parsing the file.
		panic(&Error{File: p.file, Pos: t.Pos, Msg: fmt.Sprintf("expected `{`, found keyword `%s`", t.Text), Fatal: true})
	case rank == 4:
		p.fail("expected one of `extern` or `fn`, found keyword `%s`", t.Text)
	case rank == 3:
		p.fail("expected one of `extern`, `fn`, `safe`, or `unsafe`, found keyword `%s`", t.Text)
	default:
		p.fail("expected one of `async`, `extern`, `fn`, `safe`, or `unsafe`, found keyword `%s`", t.Text)
	}
}

func (p *Parser) parseFnParams(sig *FnSig) {
	anonOK := p.anonOK
	p.anonOK = false
	if p.recovering && !p.is("(") && (p.is("{") || p.is("->") || p.isKw("where") || p.is(";")) {
		p.softErr(p.tok().Pos, "missing parameters for function definition")
		return
	}
	p.expect("(")
	first := true
	for !p.is(")") && !p.atEOF() {
		attrs := p.parseOuterAttrs()
		if first {
			if sp := p.trySelfParam(); sp != nil {
				sig.SelfParam = sp
				first = false
				if !p.eat(",") {
					if p.recovering && !p.is(")") {
						p.softErr(p.tok().Pos, fmt.Sprintf("expected one of `)` or `,`, found `%s`", p.tok().String()))
						p.skipToDelim(",", ")")
						if p.eat(",") {
							continue
						}
					}
					break
				}
				continue
			}
		} else if sp := p.trySelfParam(); sp != nil {
			p.softErr(sp.Pos, "unexpected `self` parameter in function")
			sig.Params = append(sig.Params, Param{Attrs: attrs, Pat: &IdentPat{Pos: sp.Pos, Name: "self"}, Type: &InferType{}})
			if !p.eat(",") {
				if p.recovering && !p.is(")") {
					p.softErr(p.tok().Pos, fmt.Sprintf("expected one of `)` or `,`, found `%s`", p.tok().String()))
					if anonOK && p.eat(".") && p.is("_") {
						uPos := p.next().Pos
						sig.Params = append(sig.Params, Param{Pat: &WildPat{Pos: uPos}, Type: &InferType{Pos: uPos}})
						if p.eat(",") {
							continue
						}
						break
					}
					p.skipToDelim(",", ")")
					if p.eat(",") {
						continue
					}
				}
				break
			}
			continue
		}
		first = false
		if p.is("...") {
			p.next()
			sig.Variadic = true
			if !p.eat(",") {
				break
			}
			continue
		}
		prm := Param{Attrs: attrs}
		if p.recovering {
			start := p.pos
			var pat Pat
			if e := p.Try(func() { pat = p.parsePatNoTopAlt() }); e != nil {
				p.noteErr(e.(*Error))
				if e.(*Error).Fatal {
					panic(e)
				}
				p.skipToDelim(",", ")")
				if p.pos == start && !p.is(")") && !p.atEOF() {
					p.pos++
				}
				sig.Params = append(sig.Params, Param{Attrs: attrs, Pat: &WildPat{Pos: e.(*Error).Pos}, Type: &InferType{}})
				if !p.eat(",") {
					break
				}
				continue
			}
			prm.Pat = pat
		} else {
			prm.Pat = p.parsePatNoTopAlt()
		}
		if p.eat(":") {
			if p.is("...") {
				p.next()
				sig.Variadic = true
				sig.VarArgs = prm.Pat
				if !p.eat(",") {
					break
				}
				continue
			}
			if p.recovering && (p.is(",") || p.is(")")) {
				p.softErr(p.tok().Pos, fmt.Sprintf("expected type, found `%s`", p.tok().String()))
				prm.Type = &InferType{}
			} else {
				prm.Type = p.parseType()
				p.checkArgImplTraitUse(prm.Type)
			}
		} else {
			// Anonymous parameter (2015 trait methods): the "pattern" was a type.
			if !anonOK {
				if p.recovering {
					t := *p.tok()
					p.softErr(t.Pos, fmt.Sprintf("expected one of `:`, `@`, or `|`, found `%s`", t.Text))
					if t.Is("Self") && (p.isAt(1, ")") || p.isAt(1, ",")) {
						p.next()
						prm.Pat = &PathPat{Path: &Path{Pos: t.Pos, Segments: []PathSegment{{Pos: t.Pos, Name: "Self"}}}}
					} else if !p.is(",") && !p.is(")") {
						p.skipToDelim(",", ")")
					}
				} else {
					p.fail("expected one of `:`, `@`, or `|`, found `%s`", p.tok().Text)
				}
			}
			prm.Type = &InferType{}
		}
		sig.Params = append(sig.Params, prm)
		if !p.eat(",") {
			if p.recovering && !p.is(")") && !p.is("#") {
				p.softErr(p.tok().Pos, fmt.Sprintf("expected one of `)` or `,`, found `%s`", p.tok().String()))
				p.skipToDelim(",", ")")
				if p.eat(",") {
					continue
				}
			}
			break
		}
	}
	p.expect(")")
}

// skipToDelim advances past balanced tokens until one of stopA or stopB is
// reached at depth 0 (or an unmatched closing delimiter / EOF).
func (p *Parser) skipToDelim(stopA, stopB string) {
	depth := 0
	for !p.atEOF() {
		t := p.tok()
		if depth == 0 && (t.Is(stopA) || t.Is(stopB)) {
			return
		}
		switch {
		case t.Is("(") || t.Is("[") || t.Is("{"):
			depth++
		case t.Is(")") || t.Is("]") || t.Is("}"):
			if depth == 0 {
				return
			}
			depth--
		}
		p.pos++
	}
}

func (p *Parser) trySelfParam() *SelfParam {
	start := p.tok().Pos
	switch {
	case p.isKw("self"):
		p.next()
		sp := &SelfParam{Pos: start}
		if p.eat(":") {
			sp.Type = p.parseType()
		}
		return sp
	case p.isKw("mut") && p.isKwAt(1, "self") && !p.isAt(2, "::"):
		p.pos += 2
		sp := &SelfParam{Pos: start, Mut: true}
		if p.eat(":") {
			sp.Type = p.parseType()
		}
		return sp
	case p.isSplit("&"):
		i := 1
		if p.is("&&") {
			return nil
		}
		lt := ""
		var ltPos Pos
		if p.peek(i).Kind == Lifetime {
			ltTok := p.peek(i)
			p.checkLifetime(ltTok)
			lt, ltPos = ltTok.Text, ltTok.Pos
			i++
		}
		mut := false
		pinned := p.peek(i).Is("pin") && (p.peek(i+1).Is("mut") || p.peek(i+1).Is("const")) && p.peek(i+2).Is("self")
		if pinned {
			p.gateAt(p.peek(i).Pos, pinGate)
			i++
		}
		if p.peek(i).Is("mut") {
			mut = true
			i++
		} else if pinned {
			i++ // const
		}
		if p.peek(i).Is("self") && !p.peek(i+1).Is("::") {
			p.pos += i + 1
			return &SelfParam{Pos: start, Ref: true, Lifetime: lt, LtPos: ltPos, Mut: mut}
		}
	}
	return nil
}

func (p *Parser) parseStruct(base ItemBase, union bool) *StructItem {
	s := &StructItem{ItemBase: base, Union: union}
	s.NamePos = p.tok().Pos
	s.Name = p.expectIdent()
	s.Generics = p.parseGenericParams()
	p.parseWhere(&s.Generics)
	switch {
	case p.eat(";"):
		s.Kind = UnitStruct
	case p.is("("):
		s.Kind = TupleFields
		s.Fields = p.parseTupleFields()
		p.parseWhere(&s.Generics)
		p.expect(";")
	default:
		if p.recovering && p.is("}") {
			p.softErr(p.tok().Pos, "expected `{`, found `}`")
			s.Kind = UnitStruct
			return s
		}
		s.Kind = NamedFields
		s.Fields = p.parseNamedFields()
	}
	return s
}

func (p *Parser) parseTupleFields() []Field {
	p.expect("(")
	var fs []Field
	for !p.is(")") && !p.atEOF() {
		f := Field{Attrs: p.parseOuterAttrs()}
		f.Start = p.tok().Pos
		f.Vis = p.parseVis()
		f.Type = p.parseType()
		if p.is("=") {
			p.fieldDefault(&f)
		}
		if CfgTrue(f.Attrs) {
			fs = append(fs, f)
		}
		if !p.eat(",") {
			if p.recovering && !p.is(")") && !p.is("#") {
				p.softErr(p.tok().Pos, fmt.Sprintf("expected one of `)` or `,`, found `%s`", p.tok().String()))
				p.skipToDelim(",", ")")
				if p.eat(",") {
					continue
				}
			}
			break
		}
	}
	p.expect(")")
	return fs
}

func (p *Parser) parseNamedFields() []Field {
	p.expect("{")
	var fs []Field
	for !p.is("}") && !p.atEOF() {
		f := Field{Attrs: p.parseOuterAttrs()}
		f.Start = p.tok().Pos
		f.Vis = p.parseVis()
		p.eat("unsafe")
		if p.recovering && p.isKw("let") && p.peek(1).IsPlainIdent() {
			p.softErr(p.next().Pos, "expected identifier, found keyword `let`")
		}
		f.Pos = p.tok().Pos
		if t := p.tok(); t.Kind == Ident && t.Text == "_" && !t.Raw {
			p.softErr(t.Pos, "expected identifier, found reserved identifier `_`")
		}
		f.Name = p.expectNameIdent()
		p.expect(":")
		if p.recovering {
			var ty Type
			if e := p.Try(func() { ty = p.parseType() }); e != nil {
				p.noteErr(e.(*Error))
				if e.(*Error).Fatal {
					panic(e)
				}
				p.skipToDelim(",", "}")
				ty = &InferType{}
			}
			f.Type = ty
		} else {
			f.Type = p.parseType()
		}
		if p.is("=") {
			p.fieldDefault(&f)
		}
		if CfgTrue(f.Attrs) {
			fs = append(fs, f)
		}
		if p.recovering && p.is(";") {
			// `foo: i32;`: rustc reports the separator and keeps the item.
			p.noteErr(&Error{File: p.file, Pos: p.tok().Pos, Msg: "struct fields are separated by `,`"})
			p.next()
			continue
		}
		if !p.eat(",") {
			if p.recovering && !p.is("}") && !p.is("#") {
				p.softErr(p.tok().Pos, fmt.Sprintf("expected `,`, or `}`, found `%s`", p.tok().String()))
				p.skipToDelim(",", "}")
				if p.eat(",") {
					continue
				}
			}
			break
		}
	}
	p.expect("}")
	return fs
}

func (p *Parser) parseEnum(base ItemBase) *EnumItem {
	e := &EnumItem{ItemBase: base}
	e.NamePos = p.tok().Pos
	e.Name = p.expectIdent()
	e.Generics = p.parseGenericParams()
	p.parseWhere(&e.Generics)
	if p.recovering && p.is(";") {
		p.softErr(p.next().Pos, "expected `{}`, found `;`")
		return e
	}
	if p.recovering && p.is("}") {
		p.softErr(p.tok().Pos, "expected `{`, found `}`")
		return e
	}
	p.expect("{")
	for !p.is("}") && !p.atEOF() {
		v := Variant{Attrs: p.parseOuterAttrs()}
		savedCfg := p.cfgDisabled
		if !CfgTrue(v.Attrs) {
			p.cfgDisabled = true
		}
		visPos := p.tok().Pos
		if vis := p.parseVis(); vis.Pub {
			p.astCodeErr(visPos, "E0449", "visibility qualifiers are not permitted here")
		}
		v.Pos = p.tok().Pos
		if t := p.tok(); t.Kind == Ident && t.Text == "_" && !t.Raw {
			p.gate("unnamed enum variants are experimental")
		}
		v.Name = p.expectIdent()
		switch {
		case p.is("("):
			v.Kind = TupleFields
			v.Fields = p.parseTupleFields()
		case p.is("{"):
			v.Kind = NamedFields
			v.Fields = p.parseNamedFields()
		default:
			v.Kind = UnitStruct
		}
		for _, f := range v.Fields {
			if f.Vis.Pub {
				p.astCodeErr(f.Start, "E0449", "visibility qualifiers are not permitted here")
			}
		}
		if p.eat("=") {
			v.Discriminant = p.parseExpr()
		}
		p.cfgDisabled = savedCfg
		if CfgTrue(v.Attrs) {
			e.Variants = append(e.Variants, v)
		}
		if !p.eat(",") {
			if p.recovering && !p.is("}") && p.isItemStart() {
				p.softErr(p.tok().Pos, fmt.Sprintf("expected one of `(`, `,`, `=`, `{`, or `}`, found `%s`", p.tok().String()))
				return e
			}
			break
		}
	}
	p.expect("}")
	return e
}

func (p *Parser) parseTypeAlias(base ItemBase) *TypeAliasItem {
	t := &TypeAliasItem{ItemBase: base}
	t.Name = p.expectIdent()
	t.Generics = p.parseGenericParams()
	if p.eat(":") {
		t.Bounds = p.parseBounds()
	}
	p.parseWhere(&t.Generics)
	if p.eat("=") {
		t.Type = p.parseType()
	}
	if !p.inTrait && !p.inImpl && t.Type != nil && p.isKw("where") && CfgTrue(base.Attrs) {
		p.astErr(p.tok().Pos, "where clauses are not allowed after the type for type aliases")
	}
	p.parseWhere(&t.Generics)
	p.expect(";")
	return t
}

func (p *Parser) parseMod(base ItemBase, unsafe bool) *ModItem {
	m := &ModItem{ItemBase: base, Unsafe: unsafe}
	m.Name = p.expectIdent()
	if p.eat(";") {
		return m
	}
	m.Inline = true
	p.expect("{")
	m.InnerAttrs = p.parseInnerAttrs()
	for !p.is("}") {
		if p.atEOF() {
			p.fail("unclosed module")
		}
		if p.recovering {
			start, nlets, nunder, npost := p.pos, len(p.lets), len(p.underscores), len(p.postErrs)
			var it Item
			if e := p.Try(func() { it = p.parseItem() }); e != nil {
				p.lets, p.underscores, p.postErrs = p.lets[:nlets], p.underscores[:nunder], p.postErrs[:npost]
				p.noteErr(e.(*Error))
				if e.(*Error).Fatal {
					panic(e)
				}
				p.syncAssocItem(start)
				if p.pos == start {
					p.pos++
				}
				continue
			}
			m.Items = append(m.Items, it)
		} else {
			m.Items = append(m.Items, p.parseItem())
		}
	}
	p.expect("}")
	return m
}

func (p *Parser) parseTrait(base ItemBase, unsafe, auto bool) *TraitItem {
	t := &TraitItem{ItemBase: base, Unsafe: unsafe, Auto: auto}
	t.Name = p.expectIdent()
	t.Generics = p.parseGenericParams()
	if p.eat(":") {
		t.Supertraits = p.parseBounds()
	}
	if p.eat("=") {
		t.Alias = true
		t.Supertraits = p.parseBounds()
		p.parseWhere(&t.Generics)
		p.expect(";")
		return t
	}
	p.parseWhere(&t.Generics)
	if p.recovering && p.is(";") {
		p.softErr(p.next().Pos, "expected `{}`, found `;`")
		return t
	}
	p.expect("{")
	t.Attrs = append(t.Attrs, p.parseInnerAttrs()...)
	for !p.is("}") && !p.atEOF() {
		savedTr, savedIm, savedTI, savedEx := p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern
		p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern = true, false, false, false
		if p.recovering {
			start, nlets, nunder, npost := p.pos, len(p.lets), len(p.underscores), len(p.postErrs)
			var item Item
			if e := p.Try(func() { item = p.parseAssocItem() }); e != nil {
				p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern = savedTr, savedIm, savedTI, savedEx
				p.lets, p.underscores, p.postErrs = p.lets[:nlets], p.underscores[:nunder], p.postErrs[:npost]
				p.noteErr(e.(*Error))
				if e.(*Error).Fatal {
					panic(e)
				}
				p.syncAssocItem(start)
				if p.pos == start {
					p.pos++
				}
				continue
			}
			p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern = savedTr, savedIm, savedTI, savedEx
			t.Items = append(t.Items, item)
		} else {
			t.Items = append(t.Items, p.parseAssocItem())
			p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern = savedTr, savedIm, savedTI, savedEx
		}
	}
	p.expect("}")
	return t
}

func (p *Parser) parseAssocItem() Item {
	if t := p.tok(); t.Kind == Interp {
		if it, ok := t.Node.(Item); ok {
			p.next()
			return it
		}
	}
	attrs := p.parseOuterAttrs()
	savedCfg, savedMac := p.cfgDisabled, p.inAttrMacro
	if !CfgTrue(attrs) {
		p.cfgDisabled = true
	}
	if hasProcMacroAttr(attrs) {
		p.inAttrMacro = true
	}
	defer func() { p.cfgDisabled, p.inAttrMacro = savedCfg, savedMac }()
	pos := p.tok().Pos
	vis := p.parseVis()
	base := ItemBase{Pos: pos, Attrs: attrs, Vis: vis}
	if vis.Pub && (p.inTrait || p.inTraitImpl) && !p.macroCallAhead() {
		p.astCodeErr(pos, "E0449", "visibility qualifiers are not permitted here")
	}
	def := false
	if p.is("default") && (p.isKwAt(1, "type") || p.isKwAt(1, "const")) {
		def = true
		p.next()
	}
	if p.isKw("final") && p.isKwAt(1, "fn") {
		p.gate("`final` on trait functions is experimental")
		p.next()
	}
	if p.isKw("type") {
		p.next()
		t := p.parseTypeAlias(base)
		t.Default = def
		return t
	}
	if p.isKw("const") && !p.isFnAhead() {
		if p.recovering && p.isKwAt(1, "impl") {
			p.gateAt(p.tok().Pos, "const trait impls are experimental")
		}
		p.next()
		c := &ConstItem{ItemBase: base, Default: def}
		if p.eat("_") {
			c.Name = "_"
		} else {
			c.Name = p.expectIdent()
		}
		c.Generics = p.parseGenericParams()
		p.expect(":")
		c.Type = p.parseType()
		if p.eat("=") {
			savedTr, savedIm, savedTI, savedEx := p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern
			p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern = false, false, false, false
			c.Value = p.parseExpr()
			p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern = savedTr, savedIm, savedTI, savedEx
		} else if p.inImpl && CfgTrue(attrs) {
			p.astErr(pos, "associated constant in `impl` without body")
		}
		p.parseWhere(&c.Generics)
		p.expect(";")
		return c
	}
	if p.isFnAhead() {
		return p.parseFn(base)
	}
	if p.macroCallAhead() {
		if vis.Pub {
			p.astErr(pos, "can't qualify macro invocation with `pub`")
		}
		mac := p.parseMacroCallFromPath(p.parsePath(pathMod))
		if mac.Delim != '{' {
			p.expect(";")
		} else {
			p.eat(";")
		}
		return &MacroItem{ItemBase: base, Mac: mac}
	}
	p.fail("expected associated item, found `%s`", p.tok().String())
	return nil
}

func (p *Parser) parseImpl(it *ImplItem) *ImplItem {
	if it.Vis.Pub && CfgTrue(it.Attrs) {
		p.astCodeErr(it.Pos, "E0449", "visibility qualifiers are not permitted here")
	}
	if p.is("<") && p.implGenericsAhead() {
		it.Generics = p.parseGenericParams()
		if CfgTrue(it.Attrs) {
			p.checkGenericDefaultsAllowed(it.Generics)
		}
	}
	p.eat("const")
	if p.recovering && p.isKw("async") {
		p.softErr(p.next().Pos, "`async` trait implementations are unsupported")
	}
	if p.is("!") && !p.isAt(1, "{") && !p.isKwAt(1, "where") {
		it.NegPos = p.next().Pos
		it.Negative = true
	}
	ty := p.parseTypeNoBoundsPlus()
	if p.eat("for") {
		pt, ok := ty.(*PathType)
		if !ok {
			p.fail("expected a trait path before `for`")
		}
		it.Trait = pt.Path
		it.SelfTy = p.parseType()
	} else {
		it.SelfTy = ty
	}
	p.parseWhere(&it.Generics)
	if p.recovering && p.is(";") {
		p.softErr(p.next().Pos, "expected `{}`, found `;`")
		return it
	}
	p.expect("{")
	it.Attrs = append(it.Attrs, p.parseInnerAttrs()...)
	savedTr, savedIm, savedTI, savedEx := p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern
	p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern = false, true, it.Trait != nil, false
	for !p.is("}") && !p.atEOF() {
		if p.recovering {
			start, nlets, nunder, npost := p.pos, len(p.lets), len(p.underscores), len(p.postErrs)
			var item Item
			if e := p.Try(func() { item = p.parseAssocItem() }); e != nil {
				p.lets, p.underscores, p.postErrs = p.lets[:nlets], p.underscores[:nunder], p.postErrs[:npost]
				p.noteErr(e.(*Error))
				if e.(*Error).Fatal {
					p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern = savedTr, savedIm, savedTI, savedEx
					panic(e)
				}
				p.syncAssocItem(start)
				if p.pos == start {
					p.pos++
				}
				continue
			}
			it.Items = append(it.Items, item)
		} else {
			it.Items = append(it.Items, p.parseAssocItem())
		}
	}
	p.inTrait, p.inImpl, p.inTraitImpl, p.inExtern = savedTr, savedIm, savedTI, savedEx
	p.expect("}")
	return it
}

// implGenericsAhead disambiguates `impl<T> ...` from `impl <T as X>::Y`.
func (p *Parser) implGenericsAhead() bool {
	t1 := p.peek(1)
	if t1.Is(">") || t1.Kind == Lifetime || t1.Is("const") || t1.Is("#") {
		return true
	}
	if t1.IsPlainIdent() {
		t2 := p.peek(2)
		return t2.Is(">") || t2.Is(",") || t2.Is(":") || t2.Is("=")
	}
	return false
}

// ---------------------------------------------------------------------------
// Generics

func (p *Parser) parseGenericParams() Generics {
	var g Generics
	if !p.is("<") {
		return g
	}
	p.next()
	for !p.isSplit(">") {
		attrs := p.parseOuterAttrs()
		gp := GenericParam{Pos: p.tok().Pos, Attrs: attrs}
		switch {
		case p.tok().Kind == Lifetime:
			ltTok := p.next()
			p.checkLifetime(ltTok)
			gp.Kind = LifetimeParam
			gp.Name = ltTok.Text
			if p.eat(":") {
				for p.tok().Kind == Lifetime {
					t := p.next()
					p.checkLifetime(t)
					gp.Bounds = append(gp.Bounds, Bound{Lifetime: t.Text, LtPos: t.Pos})
					if !p.eat("+") {
						break
					}
				}
			}
		case p.isKw("const"):
			p.next()
			gp.Kind = ConstParam
			gp.Name = p.expectIdent()
			p.expect(":")
			gp.Type = p.parseType()
			if p.eat("=") {
				gp.ConstDefault = p.parseConstArg()
			}
		case p.recovering && p.is("Self"):
			p.softErr(p.next().Pos, "unexpected keyword `Self` in generic parameters")
			if p.eat(":") {
				p.parseBounds()
			}
			if p.eat("=") {
				p.parseType()
			}
			if !p.eat(",") {
				break
			}
			continue
		default:
			gp.Kind = TypeParam
			gp.Name = p.expectIdent()
			if p.eat(":") {
				gp.Bounds = p.parseBounds()
			}
			if p.eat("=") {
				gp.Default = p.parseType()
			}
		}
		g.Params = append(g.Params, gp)
		if !p.eat(",") {
			break
		}
	}
	p.expect(">")
	p.checkGenericDefaultsTrailing(g)
	return g
}

func (p *Parser) parseWhere(g *Generics) {
	if !p.isKw("where") {
		return
	}
	p.next()
	if p.recovering && p.is(":") {
		p.softErr(p.next().Pos, "unexpected colon after `where`")
	}
	for {
		if p.is("{") || p.is(";") || p.is("=") || p.atEOF() {
			return
		}
		var wp WherePredicate
		if p.isKw("for") {
			wp.ForLifetimes, wp.ForTyPos = p.parseForLifetimes()
		}
		if p.tok().Kind == Lifetime {
			t := p.next()
			p.checkLifetime(t)
			wp.Lifetime, wp.LtPos = t.Text, t.Pos
			p.expect(":")
			for p.tok().Kind == Lifetime {
				t := p.next()
				p.checkLifetime(t)
				wp.Bounds = append(wp.Bounds, Bound{Lifetime: t.Text, LtPos: t.Pos})
				if !p.eat("+") {
					break
				}
			}
		} else {
			wp.Type = p.parseType()
			p.expect(":")
			if !p.is(",") && !p.is("{") && !p.is(";") {
				wp.Bounds = p.parseBounds()
			}
		}
		g.Where = append(g.Where, wp)
		if !p.eat(",") {
			return
		}
	}
}

// parseForLifetimes parses a for<..> binder, returning its parameter names
// and the position of its first non-lifetime parameter (zero when none).
func (p *Parser) parseForLifetimes() ([]string, Pos) {
	p.expect("for")
	p.expect("<")
	var lts []string
	var tyPos Pos
	for !p.isSplit(">") {
		p.parseOuterAttrs()
		isConst := p.eat("const")
		t := p.next()
		if t.Kind == Lifetime {
			p.checkLifetime(t)
		} else if tyPos.Line == 0 {
			tyPos = t.Pos
		}
		lts = append(lts, t.Text)
		if p.is(":") {
			colonPos := p.next().Pos
			if isConst {
				p.parseType()
			} else {
				p.softErr(colonPos, "bounds cannot be used in this context")
				p.parseBounds()
			}
		}
		if p.eat("=") {
			// Defaults are syntactically allowed in binders.
			if isConst {
				p.parseConstArg()
			} else {
				p.parseType()
			}
		}
		if !p.eat(",") {
			break
		}
	}
	p.expect(">")
	return lts, tyPos
}

func (p *Parser) parseBounds() []Bound {
	var bs []Bound
	for {
		if !p.canStartBound() {
			break
		}
		bs = append(bs, p.parseBound())
		if !p.eatSplit("+") {
			break
		}
	}
	return bs
}

func (p *Parser) canStartBound() bool {
	t := p.tok()
	if t.Kind == Lifetime || t.Is("?") || t.Is("~") || t.Is("(") || t.Is("for") ||
		t.Kind == Interp && isPathNode(t.Node) ||
		t.Is("::") || t.Is("<") || t.Is("const") || t.Is("async") || t.Is("use") ||
		(t.Kind == Ident && (t.IsPlainIdent() || t.Is("self") || t.Is("Self") || t.Is("super") || t.Is("crate") || t.Is("dyn"))) {
		return true
	}
	if p.recovering {
		if t.Is("&") || t.Is("&&") || t.Is("*") {
			return true
		}
		if t.Kind == Ident && t.IsKeyword() && !t.Is("where") && !t.Is("as") && !t.Is("else") && !t.Is("in") {
			return true
		}
	}
	return false
}

func isPathNode(n any) bool {
	switch n.(type) {
	case *Path, *PathType, *PathExpr:
		return true
	}
	return false
}

func (p *Parser) parseBound() Bound {
	var b Bound
	if p.tok().Kind == Lifetime {
		t := p.next()
		p.checkLifetime(t)
		b.Lifetime, b.LtPos = t.Text, t.Pos
		return b
	}
	if p.isKw("use") {
		// Precise capturing: use<'a, T>
		b.LtPos = p.next().Pos
		p.expect("<")
		for !p.isSplit(">") {
			ut := p.next()
			if ut.Kind == Lifetime {
				p.checkLifetime(ut)
			}
			b.UseArgs = append(b.UseArgs, ut.Text)
			if !p.eat(",") {
				break
			}
		}
		p.expect(">")
		b.Lifetime = "use"
		return b
	}
	paren := p.eat("(")
	if p.recovering && p.isKw("dyn") {
		p.softErr(p.next().Pos, "invalid `dyn` keyword")
	}
	if p.recovering && (p.is("&") || p.is("&&") || p.is("*")) {
		p.softErr(p.tok().Pos, "expected a trait, found type")
		for {
			if p.eat("&") || p.eat("&&") || p.eat("*") || p.eat("mut") || p.eat("const") {
				continue
			}
			if p.tok().Kind == Lifetime {
				p.next()
				continue
			}
			break
		}
	}
	if p.eat("~") {
		p.expect("const")
		b.Const = true
	} else if p.isKw("const") {
		p.next()
		b.Const = true
	}
	if t := p.tok(); p.eat("async") || (p.recovering && t.Kind == Ident && t.Plain && t.Text == "async" && p.peek(1).Kind == Ident) {
		if t.Plain {
			p.next()
			p.softErr(t.Pos, "`async` trait bounds are only allowed in Rust 2018 or later")
		}
		b.Async, b.AsyncPos = true, t.Pos
		p.gateAt(t.Pos, "`async` trait bounds are unstable")
	}
	if p.eat("?") {
		b.Maybe = true
	}
	if p.isKw("for") {
		b.ForLifetimes, b.ForTyPos = p.parseForLifetimes()
	}
	if p.recovering && p.tok().Kind == Lifetime {
		lt := p.next()
		p.checkLifetime(lt)
		if b.Maybe {
			p.softErr(lt.Pos, "`?` may only modify trait bounds, not lifetime bounds")
		} else if len(b.ForLifetimes) > 0 {
			p.softErr(lt.Pos, "`for<...>` may only modify trait bounds, not lifetime bounds")
		}
		b.Lifetime, b.LtPos = lt.Text, lt.Pos
		b.ForLifetimes = nil
		if paren {
			p.expect(")")
		}
		return b
	}
	if p.recovering && p.isKw("fn") && p.isAt(1, "(") {
		fnPos := p.next().Pos
		p.softErr(fnPos, "expected identifier, found keyword `fn`")
		args := p.parseParenArgs()
		b.Trait = &Path{Pos: fnPos, Segments: []PathSegment{{Pos: fnPos, Name: "Fn", Args: args}}}
		if paren {
			p.expect(")")
		}
		return b
	}
	if p.tok().Kind == Interp {
		if _, isTy := p.tok().Node.(*PathType); isTy {
			p.fail("expected a trait, found type")
		}
	}
	b.Trait = p.parsePath(pathType)
	if paren {
		p.expect(")")
	}
	return b
}

// ---------------------------------------------------------------------------
// Paths

type pathMode uint8

const (
	pathExpr pathMode = iota // generic args need turbofish
	pathType                 // generic args with plain <, Fn sugar allowed
	pathMod                  // no generic args
)

func (p *Parser) parsePath(mode pathMode) *Path {
	if t := p.tok(); t.Kind == Interp {
		switch n := t.Node.(type) {
		case *Path:
			p.next()
			return n
		case *PathType:
			p.next()
			return n.Path
		case *PathExpr:
			p.next()
			return n.Path
		}
	}
	path := &Path{Pos: p.tok().Pos}
	if p.is("<") || p.is("<<") {
		p.expectSplit("<")
		path.QSelf = p.parseType()
		if p.eat("as") {
			path.QTrait = p.parsePath(pathType)
		}
		p.expect(">")
		p.expect("::")
	} else if p.eat("::") {
		path.Global = true
	}
	for {
		t := p.tok()
		if t.Kind != Ident {
			p.fail("expected path segment, found `%s`", t.String())
		}
		if t.IsKeyword() && !t.Is("self") && !t.Is("Self") && !t.Is("super") && !t.Is("crate") {
			if len(path.Segments) > 0 || path.Global || path.QSelf != nil {
				p.fail("expected identifier, found keyword `%s`", t.Text)
			}
			if p.recovering {
				p.noteErr(&Error{File: p.file, Pos: t.Pos, Msg: fmt.Sprintf("expected identifier, found keyword `%s`", t.Text)})
			}
		}
		p.next()
		seg := PathSegment{Pos: t.Pos, Name: t.Text, Mark: t.Mark}
		switch mode {
		case pathExpr:
			if p.is("::") && (p.isAt(1, "<") || p.isAt(1, "<<")) {
				p.next()
				seg.Args = p.parseGenericArgs()
			} else if p.is("::") && p.isAt(1, "(") {
				p.next()
				parenPos := p.tok().Pos
				seg.Args = p.parseParenArgs()
				switch seg.Name {
				case "Fn", "FnMut", "FnOnce", "AsyncFn", "AsyncFnMut", "AsyncFnOnce":
				default:
					p.astCodeErr(parenPos, "E0214", "parenthesized type parameters may only be used with a `Fn` trait")
				}
			}
		case pathType:
			if p.is("::") && (p.isAt(1, "<") || p.isAt(1, "<<") || p.isAt(1, "(")) {
				p.next()
			}
			if p.is("<") || p.is("<<") {
				seg.Args = p.parseGenericArgs()
			} else if p.is("(") && p.isAt(1, "..") && p.isAt(2, ")") {
				// Return type notation: method(..)
				p.pos += 3
			} else if p.is("(") {
				seg.Args = p.parseParenArgs()
			}
		}
		path.Segments = append(path.Segments, seg)
		if p.is("::") && p.peek(1).Kind == Ident {
			p.next()
			continue
		}
		break
	}
	return path
}

func (p *Parser) expectSplit(s string) {
	if !p.eatSplit(s) {
		p.fail("expected `%s`, found `%s`", s, p.tok().String())
	}
}

func (p *Parser) parseParenArgs() *GenericArgs {
	ga := &GenericArgs{Paren: true}
	p.expect("(")
	for !p.is(")") {
		if t := p.tok(); t.Kind == Ident && t.IsPlainIdent() && p.isAt(1, ":") {
			p.gate("named parameters in parenthesized generic argument lists are experimental")
			p.pos += 2
		}
		ga.Inputs = append(ga.Inputs, p.parseType())
		if p.recovering && p.is("?") {
			p.softErr(p.next().Pos, "invalid `?` in type")
		}
		if !p.eat(",") {
			break
		}
	}
	p.expect(")")
	if p.eat("->") {
		ga.Output = p.parseTypeImpl(false)
	}
	return ga
}

func (p *Parser) parseGenericArgs() *GenericArgs {
	p.expectSplit("<")
	if p.recovering {
		for (p.is("<") || p.is("<<")) && !p.qselfAhead() {
			p.softErr(p.tok().Pos, "unmatched angle brackets")
			p.expectSplit("<")
		}
	}
	ga := &GenericArgs{}
	sawConstraint := false
	for !p.isSplit(">") && !p.atEOF() {
		if p.recovering && p.is("#") && p.isAt(1, "[") {
			p.softErr(p.tok().Pos, "attributes cannot be applied to generic arguments")
			p.parseOuterAttrs()
		}
		var a GenericArg
		t := p.tok()
		switch {
		case t.Kind == Lifetime:
			p.checkLifetime(*t)
			if sawConstraint {
				p.astErr(t.Pos, "generic arguments must come before the first constraint")
			}
			a.Lifetime, a.LtPos = t.Text, t.Pos
			p.next()
		case t.Kind == Ident && t.IsPlainIdent() && (p.isAt(1, "=") || (p.isAt(1, ":") && !p.isAt(1, "::"))):
			sawConstraint = true
			a.AssocName, a.AssocPos = t.Text, t.Pos
			p.next()
			if p.eat("=") {
				if p.recovering && p.isKw("const") && !p.blockAt(1) {
					p.softErr(p.next().Pos, "expected lifetime, type, or constant, found keyword `const`")
				}
				if p.tok().Kind == Lifetime && !p.isAt(1, "+") {
					lt := p.next()
					p.checkLifetime(lt)
					p.softErr(lt.Pos, "lifetimes are not permitted in this context")
				} else if p.is("{") || p.tok().IsLiteral() {
					p.gateAt(a.AssocPos, "associated const equality is incomplete")
					a.Const = p.parseConstArg()
				} else {
					a.Type = p.parseType()
				}
			} else {
				p.next()
				a.AssocBound = p.parseBounds()
			}
		case p.recovering && t.Kind == Ident && t.IsPlainIdent() && p.isAt(1, "(") && p.assocWithParenArgsAhead():
			sawConstraint = true
			a.AssocName, a.AssocPos = t.Text, t.Pos
			p.next()
			p.softErr(p.tok().Pos, "parenthesized generic arguments cannot be used")
			a.AssocArgs = p.parseParenArgs()
			for _, inTy := range a.AssocArgs.Inputs {
				a.AssocArgs.Args = append(a.AssocArgs.Args, GenericArg{Type: inTy})
			}
			a.AssocArgs.Paren = false
			if p.eat("=") {
				if p.tok().Kind == Lifetime && !p.isAt(1, "+") {
					lt := p.next()
					p.checkLifetime(lt)
					p.softErr(lt.Pos, "lifetimes are not permitted in this context")
				} else {
					a.Type = p.parseType()
				}
			} else if p.eat(":") {
				a.AssocBound = p.parseBounds()
			}
		case t.Kind == Ident && t.IsPlainIdent() && p.isAt(1, "<") && p.assocWithArgsAhead(1),
			t.Kind == Ident && t.IsPlainIdent() && p.isAt(1, "::") && p.isAt(2, "<") && p.assocWithArgsAhead(2):
			// `Name<..> = T`, `Name<..>: Bound`, also `Name::<..>: Bound`
			sawConstraint = true
			a.AssocName, a.AssocPos = t.Text, t.Pos
			p.next()
			p.eat("::")
			a.AssocArgs = p.parseGenericArgs()
			if p.eat("=") {
				if p.tok().Kind == Lifetime && !p.isAt(1, "+") {
					lt := p.next()
					p.checkLifetime(lt)
					p.softErr(lt.Pos, "lifetimes are not permitted in this context")
				} else {
					a.Type = p.parseType()
				}
			} else {
				p.expect(":")
				a.AssocBound = p.parseBounds()
			}
		case t.Kind == Interp && t.FragKind == "expr":
			// An `$e:expr` fragment in argument position is a const argument
			// (`RawBytesULE<$n>`).
			if sawConstraint {
				p.astErr(t.Pos, "generic arguments must come before the first constraint")
			}
			a.Const = p.parsePrimary()
		case t.Is("{") || t.IsLiteral() || t.Is("-") || t.Is("true") || t.Is("false"):
			if sawConstraint {
				p.astErr(t.Pos, "generic arguments must come before the first constraint")
			}
			a.Const = p.parseConstArg()
		default:
			if sawConstraint {
				p.astErr(t.Pos, "generic arguments must come before the first constraint")
			}
			a.Type = p.parseType()
		}
		ga.Args = append(ga.Args, a)
		if !p.eat(",") {
			if p.recovering && !p.isSplit(">") {
				if p.is("=") {
					p.softErr(p.tok().Pos, "expected one of `,` or `>`, found `=`")
					return ga
				}
				p.softErr(p.tok().Pos, fmt.Sprintf("expected one of `,` or `>`, found `%s`", p.tok().String()))
				p.skipToGenericEnd()
				if p.eat(",") {
					continue
				}
			}
			break
		}
	}
	if p.recovering && !p.isSplit(">") {
		p.softErr(p.tok().Pos, fmt.Sprintf("expected `>`, found `%s`", p.tok().String()))
		return ga
	}
	p.expectSplit(">")
	return ga
}

// qselfAhead reports whether the `<` at the current position opens a qualified
// path (`<Type as Trait>::Item` or `<Type>::Item`) rather than an extra `<`.
func (p *Parser) qselfAhead() bool {
	depth, brackets := 0, 0
	for i := 0; i < 64; i++ {
		t := p.peek(i)
		switch {
		case t.Kind == EOF || (t.Is(";") && brackets == 0):
			return false
		case t.Is("(") || t.Is("[") || t.Is("{"):
			brackets++
		case t.Is(")") || t.Is("]") || t.Is("}"):
			brackets--
		case brackets == 0 && t.Is("<"):
			depth++
		case brackets == 0 && t.Is("<<"):
			depth += 2
		case brackets == 0 && t.Is(">"):
			depth--
			if depth == 0 {
				return p.peek(i + 1).Is("::")
			}
		case brackets == 0 && t.Is(">>"):
			depth -= 2
			if depth == 0 {
				return p.peek(i + 1).Is("::")
			}
			if depth < 0 {
				return false
			}
		}
	}
	return false
}

// assocWithParenArgsAhead detects `Name(...) =` or `Name(...):` inside `<...>`.
func (p *Parser) assocWithParenArgsAhead() bool {
	depth := 0
	for i := 1; i < 64; i++ {
		t := p.peek(i)
		if t.Kind == EOF || t.Is(";") || t.Is("{") {
			return false
		}
		if t.Is("(") {
			depth++
		} else if t.Is(")") {
			depth--
			if depth == 0 {
				n := p.peek(i + 1)
				return n.Is("=") || (n.Is(":") && !n.Is("::"))
			}
		}
	}
	return false
}

// skipToGenericEnd advances past malformed tokens inside `<...>` until `,` or
// `>`/`>>` at bracket/angle depth 0 (or `;` / EOF).
func (p *Parser) skipToGenericEnd() {
	depth, angles := 0, 0
	for !p.atEOF() {
		t := p.tok()
		if depth == 0 && angles == 0 && (t.Is(",") || p.isSplit(">") || t.Is(";")) {
			return
		}
		switch {
		case t.Is("(") || t.Is("[") || t.Is("{"):
			depth++
		case t.Is(")") || t.Is("]") || t.Is("}"):
			if depth == 0 {
				return
			}
			depth--
		case depth == 0 && t.Is("<"):
			angles++
		case depth == 0 && t.Is("<<"):
			angles += 2
		case depth == 0 && t.Is(">"):
			angles--
		case depth == 0 && t.Is(">>"):
			angles -= 2
		}
		p.pos++
	}
}

// assocWithArgsAhead detects `Name<...> =` / `Name<...>:` (GAT bindings),
// the `<` being k tokens ahead.
func (p *Parser) assocWithArgsAhead(k int) bool {
	depth := 0
	for i := k; i < 64; i++ {
		t := p.peek(i)
		switch {
		case t.Is("<"):
			depth++
		case t.Is("<<"):
			depth += 2
		case t.Is(">"):
			depth--
		case t.Is(">>"):
			if depth < 2 {
				return false // the second `>` closes an enclosing list
			}
			depth -= 2
		case t.Is(">="):
			// `Item<'a>=T`: the list closes and a binding follows.
			return depth == 1
		case t.Is("{") && depth > 0:
			// A const block argument: skip it balanced.
			for d := 0; ; i++ {
				switch u := p.peek(i); {
				case u.Kind == EOF:
					return false
				case u.Is("{"):
					d++
				case u.Is("}"):
					d--
				}
				if d == 0 {
					break
				}
			}
		case t.Kind == EOF || t.Is(";") || t.Is("{"):
			return false
		}
		if depth <= 0 {
			n := p.peek(i + 1)
			return n.Is("=") || (n.Is(":") && !n.Is("::"))
		}
	}
	return false
}

func (p *Parser) parseConstArg() Expr {
	if p.is("{") {
		return p.parseBlock()
	}
	if p.is("-") {
		pos := p.next().Pos
		return &UnaryExpr{ExprBase: ExprBase{pos}, Op: "-", X: p.parseLiteral()}
	}
	if p.tok().IsLiteral() || p.is("true") || p.is("false") {
		return p.parseLiteral()
	}
	return &PathExpr{ExprBase: ExprBase{p.tok().Pos}, Path: p.parsePath(pathExpr)}
}

// ---------------------------------------------------------------------------
// Types

func (p *Parser) parseType() Type { return p.parseTypeImpl(true) }

// parseTypeNoBoundsPlus parses a type where a trailing `+` is not part of an
// impl/dyn bound list (used in return position of fn pointers etc).
func (p *Parser) parseTypeNoBoundsPlus() Type { return p.parseTypeImpl(true) }

func (p *Parser) parseTypeImpl(allowPlus bool) Type {
	t := p.tok()
	if t.Kind == Interp {
		switch n := t.Node.(type) {
		case Type:
			p.next()
			return n
		case *Path:
			p.next()
			return &PathType{Path: n}
		}
	}
	switch {
	case t.Is("("):
		p.next()
		if p.eat(")") {
			return &TupleType{Pos: t.Pos}
		}
		first := p.parseType()
		if p.eat(")") {
			if allowPlus && p.is("+") {
				// (Trait) + Send — bare trait object
				var bounds []Bound
				if pt, ok := first.(*PathType); ok {
					bounds = append(bounds, Bound{Trait: pt.Path})
				}
				for p.eat("+") {
					if !p.canStartBound() {
						break
					}
					bounds = append(bounds, p.parseBound())
				}
				return &DynTraitType{Pos: t.Pos, Bounds: bounds, Bare: true}
			}
			return &ParenType{Pos: t.Pos, Elem: first}
		}
		elems := []Type{first}
		for p.eat(",") {
			if p.is(")") {
				break
			}
			elems = append(elems, p.parseType())
		}
		p.expect(")")
		return &TupleType{Pos: t.Pos, Elems: elems}
	case t.Is("!"):
		p.next()
		return &NeverType{Pos: t.Pos}
	case t.Is("_"):
		p.next()
		return &InferType{Pos: t.Pos}
	case p.isKw("typeof"):
		p.softCodeErr(t.Pos, "E0516", "`typeof` is a reserved keyword but unimplemented")
		p.next()
		if p.is("(") {
			p.tokenTree()
		}
		return &InferType{Pos: t.Pos}
	case t.Is("&") || t.Is("&&"):
		if t.Is("&&") {
			p.splitPunct("&")
		}
		pos := p.tok().Pos
		p.next()
		rt := &RefType{Pos: pos}
		if p.tok().Kind == Lifetime {
			t := p.next()
			p.checkLifetime(t)
			rt.Lifetime, rt.LtPos = t.Text, t.Pos
		}
		pinned := p.pinSugar()
		rt.Mut = p.eat("mut")
		if p.recovering && rt.Mut && rt.Lifetime == "" && p.tok().Kind == Lifetime && !p.isAt(1, "+") {
			lt := p.next()
			p.checkLifetime(lt)
			p.softErr(lt.Pos, "lifetime must precede `mut`")
			rt.Lifetime, rt.LtPos = lt.Text, lt.Pos
		}
		if pinned && !rt.Mut {
			p.expect("const")
		}
		rt.Elem = p.parseTypeImpl(false)
		if allowPlus && p.is("+") {
			p.softCodeErr(pos, "E0178", "expected a path on the left-hand side of `+`")
			for p.eat("+") {
				p.parseBound()
			}
		}
		return rt
	case t.Is("*"):
		p.next()
		pt := &PtrType{Pos: t.Pos}
		if p.eat("mut") {
			pt.Mut = true
		} else {
			p.expect("const")
		}
		pt.Elem = p.parseTypeImpl(false)
		return pt
	case t.Is("["):
		p.next()
		elem := p.parseType()
		if p.eat(";") {
			n := p.parseExpr()
			p.allowUnderscores(n)
			p.expect("]")
			return &ArrayType{Pos: t.Pos, Elem: elem, Len: n}
		}
		if p.recovering && p.is(",") {
			p.noteErr(&Error{File: p.file, Pos: p.tok().Pos, Msg: "expected `;` or `]`, found `,`"})
			p.next()
			if !p.is("]") {
				n := p.parseExpr()
				p.allowUnderscores(n)
				p.expect("]")
				return &ArrayType{Pos: t.Pos, Elem: elem, Len: n}
			}
		}
		p.expect("]")
		return &SliceType{Pos: t.Pos, Elem: elem}
	case p.isKw("impl"):
		p.next()
		var bounds []Bound
		if allowPlus {
			bounds = p.parseBounds()
		} else {
			bounds = []Bound{p.parseBound()}
		}
		p.checkImplTraitHasTrait(t.Pos, bounds)
		return &ImplTraitType{Pos: t.Pos, Bounds: bounds}
	case p.isKw("dyn"):
		p.next()
		if allowPlus {
			return &DynTraitType{Pos: t.Pos, Bounds: p.parseBounds()}
		}
		return &DynTraitType{Pos: t.Pos, Bounds: []Bound{p.parseBound()}}
	case t.Is("?") || t.Kind == Lifetime:
		if allowPlus {
			return &DynTraitType{Pos: t.Pos, Bounds: p.parseBounds()}
		}
		return &DynTraitType{Pos: t.Pos, Bounds: []Bound{p.parseBound()}}
	case p.isKw("unsafe") && p.isAt(1, "<"):
		// unsafe<'a> T: an unsafe binder type (unstable)
		p.gate("unsafe binder types are experimental")
		p.next()
		p.parseGenericParams()
		return p.parseTypeImpl(false)
	case p.isKw("fn") || p.isKw("unsafe") || p.isKw("extern") || (p.isKw("for") && p.fnPtrAfterFor()):
		ft := p.parseFnPtrType()
		if allowPlus && p.is("+") {
			p.softCodeErr(t.Pos, "E0178", "expected a path on the left-hand side of `+`")
			for p.eat("+") {
				p.parseBound()
			}
		}
		return ft
	case p.isKw("for"):
		// for<'a> Trait<'a> bare trait object
		lts, tyPos := p.parseForLifetimes()
		b := Bound{ForLifetimes: lts, ForTyPos: tyPos, Trait: p.parsePath(pathType)}
		bounds := []Bound{b}
		for allowPlus && p.eat("+") {
			bounds = append(bounds, p.parseBound())
		}
		return &DynTraitType{Pos: t.Pos, Bounds: bounds, Bare: true}
	case t.Kind == Ident || t.Is("::") || t.Is("<") || t.Is("<<"):
		if p.macroCallAhead() {
			path := p.parsePath(pathMod)
			return &MacroType{Mac: p.parseMacroCallFromPath(path)}
		}
		path := p.parsePath(pathType)
		if allowPlus && p.is("+") && p.plusIsBound() {
			bounds := []Bound{{Trait: path}}
			for p.eat("+") {
				bounds = append(bounds, p.parseBound())
			}
			return &DynTraitType{Pos: t.Pos, Bounds: bounds, Bare: true}
		}
		return &PathType{Path: path}
	}
	p.fail("expected type, found `%s`", t.String())
	return nil
}

// plusIsBound reports whether a `+` after a path type continues a bare trait
// object bound list (e.g. in `Box<Error + Send>`), rather than an expression.
func (p *Parser) plusIsBound() bool {
	n := p.peek(1)
	if n.Kind == Lifetime || n.Is("?") || (n.Kind == Ident && (n.Text == "Send" || n.Text == "Sync" || n.Text == "Unpin")) {
		return true
	}
	return p.recovering && n.Kind == Ident && n.IsPlainIdent()
}

func (p *Parser) fnPtrAfterFor() bool {
	depth := 0
	for i := 1; i < 64; i++ {
		t := p.peek(i)
		if t.Is("<") {
			depth++
		} else if t.Is(">") {
			depth--
			if depth == 0 {
				n := p.peek(i + 1)
				return n.Is("fn") || n.Is("unsafe") || n.Is("extern")
			}
		}
	}
	return false
}

func (p *Parser) parseFnPtrType() Type {
	ft := &FnPtrType{Pos: p.tok().Pos}
	if p.isKw("for") {
		ft.ForLifetimes, ft.ForTyPos = p.parseForLifetimes()
	}
	if p.eat("unsafe") {
		ft.Unsafe = true
	}
	if p.eat("extern") {
		ft.ABI = "C"
		if isABI(*p.tok()) {
			abiTok := p.next()
			p.checkLitSuffix(abiTok)
			ft.ABIPos = abiTok.Pos
			ft.ABI = abiVal(abiTok)
			p.checkABI(ft.ABIPos, ft.ABI)
		}
	}
	p.expect("fn")
	if p.recovering && p.is("<") {
		p.softErr(p.tok().Pos, "function pointer types may not have generic parameters")
		if e := p.Try(func() { p.parseGenericParams() }); e != nil {
			p.noteErr(e.(*Error))
			// Skip remaining tokens until `(` or `>` to resume fn(...)
			for !p.atEOF() && !p.is("(") && !p.is(";") && !p.is("}") {
				if p.eat(">") {
					break
				}
				p.pos++
			}
		}
	}
	p.expect("(")
	for !p.is(")") && !p.atEOF() {
		p.parseOuterAttrs()
		if p.is("...") {
			p.next()
			ft.Variadic = true
			if !p.eat(",") {
				break
			}
			continue
		}
		if sp := p.trySelfParam(); sp != nil {
			// `fn(self)` / `fn(&mut self)`: syntactically allowed.
			var t Type = &PathType{Path: &Path{Segments: []PathSegment{{Name: "Self"}}}}
			if sp.Type != nil {
				t = sp.Type
			} else if sp.Ref {
				t = &RefType{Mut: sp.Mut, Elem: t}
			}
			ft.Params = append(ft.Params, t)
			if !p.eat(",") {
				break
			}
			continue
		}
		if p.isKw("mut") && p.isAt(2, ":") {
			p.next()
		}
		if (p.tok().IsPlainIdent() || p.is("_")) && p.isAt(1, ":") && !p.isAt(1, "::") {
			p.pos += 2
		} else if p.recovering && p.fnPtrParamHasColon() {
			patPos := p.tok().Pos
			p.softCodeErr(patPos, "E0642", "patterns aren't allowed in function pointer types")
			p.skipToDelim(":", ")")
			p.eat(":")
		}
		ft.Params = append(ft.Params, p.parseType())
		if !p.eat(",") {
			break
		}
	}
	p.expect(")")
	if p.eat("->") {
		ft.Ret = p.parseTypeImpl(false)
	}
	return ft
}

// fnPtrParamHasColon reports whether the current fn(...) pointer parameter has
// a top-level `:` (a pattern before a type, rejected with E0642).
func (p *Parser) fnPtrParamHasColon() bool {
	depth := 0
	for i := 0; i < 64; i++ {
		t := p.peek(i)
		if t.Kind == EOF {
			return false
		}
		if depth == 0 {
			if t.Is(":") {
				return true
			}
			if t.Is(",") || t.Is(")") || t.Is(";") || t.Is("->") {
				return false
			}
		}
		switch {
		case t.Is("(") || t.Is("[") || t.Is("{"):
			depth++
		case t.Is(")") || t.Is("]") || t.Is("}"):
			depth--
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Patterns

func (p *Parser) parsePat() Pat {
	p.eat("|")
	first := p.parsePatNoTopAlt()
	if !p.is("|") {
		return first
	}
	alts := []Pat{first}
	for p.is("|") {
		pipePos := p.next().Pos
		if p.recovering && p.isKw("if") {
			p.noteErr(&Error{File: p.file, Pos: pipePos, Msg: "a trailing `|` is not allowed in an or-pattern"})
			break
		}
		alts = append(alts, p.parsePatNoTopAlt())
	}
	return &OrPat{Alts: alts}
}

func (p *Parser) parsePatNoTopAlt() Pat {
	t := p.tok()
	if t.Kind == Interp {
		switch n := t.Node.(type) {
		case Pat:
			p.next()
			return n
		case *LitExpr, *UnaryExpr, *PathExpr, *Path:
			p.next()
			var lo Expr
			switch n := n.(type) {
			case *Path:
				lo = &PathExpr{ExprBase: ExprBase{t.Pos}, Path: n}
			default:
				lo = n.(Expr)
			}
			switch {
			case p.is("..=") || p.is("..."):
				return p.inclusiveRangePat(lo)
			case p.is(".."):
				p.next()
				r := &RangePat{Lo: lo}
				if p.canStartRangeEnd() {
					r.Hi = p.parseRangeEnd()
				}
				return r
			}
			if pe, ok := lo.(*PathExpr); ok {
				return &PathPat{Path: pe.Path}
			}
			return &LitPat{Lit: lo}
		}
	}
	switch {
	case t.Is("_"):
		p.next()
		if p.recovering && p.is("::") {
			return p.recoverAssocPat(t.Pos, &InferType{Pos: t.Pos})
		}
		return &WildPat{Pos: t.Pos}
	case t.Is("!"):
		p.gate("`!` patterns are experimental")
		p.next()
		return &WildPat{Pos: t.Pos}
	case t.Is(".."):
		p.next()
		if p.canStartRangeEnd() {
			return &RangePat{Hi: p.parseRangeEnd()}
		}
		return &RestPat{Pos: t.Pos}
	case t.Is("..="):
		p.next()
		return &RangePat{Hi: p.parseRangeEnd(), Inclusive: true}
	case t.Is("..."):
		if p.recovering {
			p.softErr(t.Pos, "range-to patterns with `...` are not allowed")
			p.next()
			if p.canStartRangeEnd() {
				return &RangePat{Hi: p.parseRangeEnd(), Inclusive: true}
			}
			return &RestPat{Pos: t.Pos}
		}
	case t.Is("&") || t.Is("&&"):
		if t.Is("&&") {
			p.splitPunct("&")
		}
		p.next()
		return p.parseRefPatTail(t.Pos)
	case t.Is("("):
		p.next()
		var elems []Pat
		trailingComma := false
		for !p.is(")") {
			elems = append(elems, p.parsePat())
			if p.isKw("if") {
				// (pat if cond): a guard pattern (unstable)
				p.next()
				p.gate("guard patterns are experimental")
				p.parseExpr()
			}
			trailingComma = false
			if !p.eat(",") {
				break
			}
			trailingComma = true
		}
		p.expect(")")
		if p.recovering && p.is("::") {
			var tys []Type
			for _, el := range elems {
				tys = append(tys, patToApproxType(el, t.Pos))
			}
			var q Type = &TupleType{Pos: t.Pos, Elems: tys}
			if len(tys) == 1 && !trailingComma {
				q = &ParenType{Elem: tys[0]}
			}
			return p.recoverAssocPat(t.Pos, q)
		}
		if len(elems) == 1 && !trailingComma {
			if _, ok := elems[0].(*RestPat); !ok {
				return &ParenPat{Elem: elems[0]}
			}
		}
		p.checkPatternRest(t.Pos, elems, false)
		return &TuplePat{Elems: elems, Pos: t.Pos}
	case t.Is("["):
		p.next()
		var elems []Pat
		for !p.is("]") {
			elems = append(elems, p.parsePat())
			if !p.eat(",") {
				break
			}
		}
		p.expect("]")
		if p.recovering && p.is("::") {
			var elemTy Type = &InferType{Pos: t.Pos}
			if len(elems) > 0 {
				elemTy = patToApproxType(elems[0], t.Pos)
			}
			return p.recoverAssocPat(t.Pos, &SliceType{Elem: elemTy})
		}
		p.checkPatternRest(t.Pos, elems, true)
		return &SlicePat{Elems: elems, Pos: t.Pos}
	case p.isKw("box"):
		p.next()
		return &BoxPat{Elem: p.parsePatNoTopAlt(), Pos: t.Pos}
	case p.isKw("ref") || p.isKw("mut"):
		ip := &IdentPat{Pos: t.Pos}
		if p.eat("ref") {
			ip.ByRef = true
			if p.pinSugar() && !p.isKw("mut") {
				p.expect("const")
			}
		}
		if p.eat("mut") {
			ip.Mut = true
		}
		nameTok := *p.tok()
		ip.Mark = nameTok.Mark
		if nameTok.Kind == Ident && !nameTok.Raw && nameTok.Text == "_" {
			if ip.ByRef {
				p.softErr(nameTok.Pos, "expected identifier, found reserved identifier `_`")
			} else {
				p.softErr(ip.Pos, "`mut` must be followed by a named binding")
			}
		}
		ip.Name = p.expectNameIdent()
		if p.eat("@") {
			ip.Sub = p.parsePatNoTopAlt()
		}
		return ip
	case t.IsLiteral() || t.Is("-") || t.Is("true") || t.Is("false"):
		lit := p.parseLitPatExpr()
		if p.is("..=") || p.is("...") {
			return p.inclusiveRangePat(lit)
		}
		if p.is("..") {
			p.next()
			rp := &RangePat{Lo: lit}
			if p.canStartRangeEnd() {
				rp.Hi = p.parseRangeEnd()
			}
			return rp
		}
		return &LitPat{Lit: lit}
	case p.isKw("const") && p.blockAt(1):
		p.next()
		p.softErr(p.tok().Pos, "const blocks cannot be used as patterns")
		return &LitPat{Lit: p.parseBlock()}
	case t.Kind == Ident || t.Is("::") || t.Is("<") || t.Is("<<"):
		// Simple binding?
		if t.Kind == Ident && (t.IsPlainIdent() || t.Is("self")) && !p.isAt(1, "::") && !p.isAt(1, "(") &&
			!p.isAt(1, "{") && !p.isAt(1, "!") && !p.isAt(1, "..") && !p.isAt(1, "..=") && !p.isAt(1, "...") && !p.isAt(1, "<") {
			p.next()
			ip := &IdentPat{Name: t.Text, Pos: t.Pos, Mark: t.Mark}
			if p.eat("@") {
				ip.Sub = p.parsePatNoTopAlt()
			}
			return ip
		}
		if t.IsKeyword() && !t.Is("self") && !t.Is("Self") && !t.Is("super") && !t.Is("crate") {
			p.fail("expected identifier, found keyword `%s`", t.Text)
		}
		if p.macroCallAhead() {
			path := p.parsePath(pathMod)
			return &MacroPat{Mac: p.parseMacroCallFromPath(path)}
		}
		path := p.parsePath(pathExpr)
		switch {
		case p.is("("):
			p.next()
			var elems []Pat
			for !p.is(")") {
				elems = append(elems, p.parsePat())
				if !p.eat(",") {
					if p.recovering && !p.is(")") && p.tok().Kind == Ident && p.tok().IsPlainIdent() {
						p.softErr(p.tok().Pos, fmt.Sprintf("expected one of `)`, `,`, `@`, or `|`, found `%s`", p.tok().String()))
						continue
					}
					break
				}
			}
			p.expect(")")
			p.checkPatternRest(path.Pos, elems, false)
			return &TupleStructPat{Path: path, Elems: elems}
		case p.is("{"):
			return p.parseStructPat(path)
		case p.is("..=") || p.is("..."):
			return p.inclusiveRangePat(&PathExpr{ExprBase: ExprBase{path.Pos}, Path: path})
		case p.is(".."):
			p.next()
			lo := &PathExpr{ExprBase: ExprBase{path.Pos}, Path: path}
			rp := &RangePat{Lo: lo}
			if p.canStartRangeEnd() {
				rp.Hi = p.parseRangeEnd()
			}
			return rp
		}
		return &PathPat{Path: path}
	}
	p.fail("expected pattern, found `%s`", t.String())
	return nil
}

// recoverAssocPat recovers `[u8]::Assoc`, `(u8,)::Assoc`, `_::Assoc` as
// `<T>::Assoc` in pattern position.
func (p *Parser) recoverAssocPat(pos Pos, q Type) Pat {
	p.softErr(p.tok().Pos, "missing angle brackets in associated item path")
	var segs []PathSegment
	for p.eat("::") {
		segPos := p.tok().Pos
		name := p.expectAnyIdent()
		var args *GenericArgs
		if p.is("::") && p.isAt(1, "<") {
			p.next()
			args = p.parseGenericArgs()
		}
		segs = append(segs, PathSegment{Pos: segPos, Name: name, Args: args})
	}
	return &PathPat{Path: &Path{Pos: pos, QSelf: q, Segments: segs}}
}

func patToApproxType(pat Pat, pos Pos) Type {
	switch pt := pat.(type) {
	case *PathPat:
		return &PathType{Path: pt.Path}
	case *IdentPat:
		return &PathType{Path: &Path{Pos: pt.Pos, Segments: []PathSegment{{Pos: pt.Pos, Name: pt.Name}}}}
	case *TuplePat:
		var els []Type
		for _, e := range pt.Elems {
			els = append(els, patToApproxType(e, pos))
		}
		return &TupleType{Pos: pos, Elems: els}
	case *ParenPat:
		return &ParenType{Elem: patToApproxType(pt.Elem, pos)}
	case *SlicePat:
		var el Type = &InferType{Pos: pos}
		if len(pt.Elems) > 0 {
			el = patToApproxType(pt.Elems[0], pos)
		}
		return &SliceType{Elem: el}
	default:
		return &InferType{Pos: pos}
	}
}

// inclusiveRangePat parses `lo..=hi` (or `lo...hi`) after lo. Without an
// end, rustc reports E0586 and reads it as the half-open `lo..`.
func (p *Parser) inclusiveRangePat(lo Expr) Pat {
	op := p.next()
	// `X..=>` is read by rustc as `X..` followed by `=>`, with its own error.
	if p.recovering && op.Is("..=") && op.Joint && p.is(">") {
		p.softErr(p.tok().Pos, "unexpected `>` after inclusive range")
		if !p.owned {
			p.toks = append([]Token(nil), p.toks...)
			p.owned = true
		}
		p.toks[p.pos].Text = "=>"
		return &RangePat{Lo: lo}
	}
	if p.recovering && !p.canStartRangeEnd() {
		p.noteErr(&Error{File: p.file, Pos: op.Pos, Code: "E0586", Msg: "inclusive range with no end"})
		return &RangePat{Lo: lo}
	}
	return &RangePat{Lo: lo, Hi: p.parseRangeEnd(), Inclusive: true}
}

func (p *Parser) parseRefPatTail(pos Pos) Pat {
	pinned := p.pinSugar()
	mut := p.eat("mut")
	if pinned && !mut {
		p.expect("const")
	}
	return &RefPat{Pos: pos, Mut: mut, Elem: p.parsePatNoRange()}
}

// parsePatNoRange parses the operand of & in patterns.
func (p *Parser) parsePatNoRange() Pat { return p.parsePatNoTopAlt() }

func (p *Parser) canStartRangeEnd() bool {
	t := p.tok()
	if t.Kind == Interp {
		switch t.Node.(type) {
		case *LitExpr, *UnaryExpr, *PathExpr, *Path, *PathType, *BlockExpr:
			return true
		}
		return false
	}
	return t.IsLiteral() || t.Is("-") || (t.Kind == Ident && !t.Is("if")) || t.Is("::") || t.Is("<")
}

func (p *Parser) parseRangeEnd() Expr {
	t := p.tok()
	if t.Kind == Interp {
		switch n := t.Node.(type) {
		case *LitExpr, *UnaryExpr, *PathExpr, *BlockExpr:
			p.next()
			return n.(Expr)
		}
	}
	if t.IsLiteral() || t.Is("-") {
		return p.parseLitPatExpr()
	}
	if p.isKw("const") && p.blockAt(1) {
		p.next()
		p.softErr(p.tok().Pos, "const blocks cannot be used as patterns")
		return p.parseBlock()
	}
	return &PathExpr{ExprBase: ExprBase{t.Pos}, Path: p.parsePath(pathExpr)}
}

func (p *Parser) parseLitPatExpr() Expr {
	if p.is("-") {
		pos := p.next().Pos
		return &UnaryExpr{ExprBase: ExprBase{pos}, Op: "-", X: p.parseLiteral()}
	}
	return p.parseLiteral()
}

func (p *Parser) parseStructPat(path *Path) Pat {
	p.expect("{")
	sp := &StructPat{Path: path}
	for !p.is("}") {
		attrs := p.parseOuterAttrs()
		if p.is("..") {
			if len(attrs) > 0 {
				p.softErr(p.tok().Pos, "expected identifier, found `..`")
			}
			p.next()
			sp.Rest = true
			break
		}
		var fp FieldPat
		if p.isKw("box") {
			p.next()
		}
		if p.isKw("ref") || p.isKw("mut") {
			ip := &IdentPat{Pos: p.tok().Pos}
			ip.ByRef = p.eat("ref")
			ip.Mut = p.eat("mut")
			ip.Mark = p.tok().Mark
			if p.recovering && p.is("Self") {
				p.softErr(p.tok().Pos, "expected identifier, found keyword `Self`")
				ip.Name = p.next().Text
			} else {
				ip.Name = p.expectIdent()
			}
			fp = FieldPat{Name: ip.Name, Pat: ip, Shorthand: true}
		} else {
			t := *p.tok()
			name := ""
			if t.Kind == Int {
				name = p.next().Text
			} else {
				if t.Kind == Ident && !t.Raw && t.Text == "_" {
					p.softErr(t.Pos, "expected field pattern, found `_`")
				}
				name = p.expectNameIdent()
			}
			if p.eat(":") {
				fp = FieldPat{Name: name, Pat: p.parsePat()}
			} else {
				if t.Kind == Int {
					p.softErr(t.Pos, fmt.Sprintf("expected identifier, found `%s`", name))
				}
				fp = FieldPat{Name: name, Pat: &IdentPat{Name: name, Pos: t.Pos, Mark: t.Mark}, Shorthand: true}
			}
		}
		fp.Attrs = attrs
		sp.Fields = append(sp.Fields, fp)
		if !p.eat(",") {
			break
		}
	}
	p.expect("}")
	return sp
}

// ---------------------------------------------------------------------------
// Statements and blocks

func (p *Parser) parseBlock() *BlockExpr {
	if t := p.tok(); t.Kind == Interp {
		if b, ok := t.Node.(*BlockExpr); ok {
			p.next()
			return b
		}
	}
	b := &BlockExpr{ExprBase: ExprBase{p.tok().Pos}}
	p.expect("{")
	b.Attrs = p.parseInnerAttrs()
	saved, savedGuard := p.noStruct, p.guard
	p.noStruct, p.guard = false, false
	b.Stmts = p.parseStmtsUntil(Punct, "}")
	p.noStruct, p.guard = saved, savedGuard
	p.expect("}")
	return b
}

func (p *Parser) parseStmtsUntil(kind Kind, closer string) []Stmt {
	var stmts []Stmt
	cfgTail := false // the statements after the last kept one were cfg-removed
	for {
		t := p.tok()
		if (kind == EOF && t.Kind == EOF) || (kind == Punct && t.Is(closer)) {
			break
		}
		if t.Kind == EOF {
			p.fail("unexpected end of input, expected `%s`", closer)
		}
		var s Stmt
		if p.recovering && kind == Punct {
			start, nlets, nunder := p.pos, len(p.lets), len(p.underscores)
			saved, savedGuard := p.noStruct, p.guard
			if e := p.Try(func() { s = p.parseStmt(kind, closer) }); e != nil {
				if e.(*Error).Fatal {
					panic(e)
				}
				p.lets = p.lets[:nlets]
				p.underscores = p.underscores[:nunder]
				p.noteErr(e.(*Error))
				cfgTail = false
				p.noStruct, p.guard = saved, savedGuard
				p.syncStmt(start)
				if p.atBlockEnd(kind, closer) {
					// The failed statement may have been the block's tail:
					// its value is unknown (`_`), not `()`, so the checker
					// does not report a mismatch rustc's recovery avoids.
					stmts = append(stmts, &ExprStmt{Expr: &UnderscoreExpr{ExprBase: ExprBase{e.(*Error).Pos}}})
				}
				continue
			}
		} else {
			s = p.parseStmt(kind, closer)
		}
		if s != nil {
			stmts = append(stmts, s)
		}
		cfgTail = s == nil
	}
	// A block-like statement followed only by statements #[cfg] removed is
	// the block's tail (`{ #[cfg(a)] { x } #[cfg(b)] { y } }`), as in rustc.
	if n := len(stmts); n > 0 && cfgTail {
		if es, ok := stmts[n-1].(*ExprStmt); ok && es.Implicit {
			es.Semi, es.Implicit = false, false
		}
	}
	return stmts
}

func (p *Parser) atBlockEnd(kind Kind, closer string) bool {
	t := p.tok()
	return (kind == EOF && t.Kind == EOF) || (kind == Punct && t.Is(closer))
}

func (p *Parser) parseStmt(kind Kind, closer string) Stmt {
	if p.eat(";") {
		return &EmptyStmt{}
	}
	attrs := p.parseOuterAttrs()
	if len(attrs) > 0 && !p.cfgDisabled {
		for _, a := range attrs {
			if a.Path == "cfg" || a.Path == "cfg_attr" {
				p.exprAttrList = append(p.exprAttrList, a)
			}
		}
	}
	savedCfg := p.cfgDisabled
	if !CfgTrue(attrs) {
		p.cfgDisabled = true
	}
	s := p.parseStmtBody(kind, closer, attrs)
	p.cfgDisabled = savedCfg
	if !CfgTrue(attrs) {
		return nil // removed by #[cfg]
	}
	return s
}

func (p *Parser) parseStmtBody(kind Kind, closer string, attrs []Attr) Stmt {
	t := p.tok()
	if t.Kind == Interp {
		switch n := t.Node.(type) {
		case Stmt:
			p.next()
			if es, ok := n.(*ExprStmt); ok && !es.Semi {
				if p.eat(";") {
					return &ExprStmt{Expr: es.Expr, Semi: true}
				}
				if !p.atBlockEnd(kind, closer) && !isBlockLike(es.Expr) {
					p.fail("expected `;`, found `%s`", p.tok().String())
				}
				return &ExprStmt{Expr: es.Expr, Semi: !p.atBlockEnd(kind, closer)}
			}
			p.eat(";")
			return n
		case Item:
			p.next()
			return &ItemStmt{Item: n}
		}
	}
	if p.isKw("super") && p.isKwAt(1, "let") {
		p.gate("`super let` is experimental")
		p.next()
	}
	if p.isKw("let") {
		pos := p.next().Pos
		ls := &LetStmt{Pos: pos, Attrs: attrs}
		ls.Pat = p.parsePatNoTopAlt()
		if p.is("|") {
			alts := []Pat{ls.Pat}
			for p.eat("|") {
				alts = append(alts, p.parsePatNoTopAlt())
			}
			ls.Pat = &OrPat{Alts: alts}
		}
		if p.eat(":") {
			if p.recovering {
				save := p.pos
				var ty Type
				if e := p.Try(func() { ty = p.parseType() }); e != nil {
					p.pos = save
					var init Expr
					if e2 := p.Try(func() { init = p.parseExpr() }); e2 == nil && p.is(";") {
						p.noteErr(e.(*Error))
						ls.Init = init
					} else {
						panic(e)
					}
				} else {
					ls.Type = ty
				}
			} else {
				ls.Type = p.parseType()
			}
		}
		if p.eat("=") {
			ls.Init = p.parseExpr()
			if p.isKw("else") {
				isLoop := false
				switch ls.Init.(type) {
				case *LoopExpr, *WhileExpr, *ForExpr:
					isLoop = true
				}
				if isLoop && p.recovering {
					p.softErr(p.next().Pos, "`loop...else` loops are not supported")
					p.parseBlock()
				} else {
					if p.pos > 0 && p.toks[p.pos-1].Is("}") {
						p.softErr(p.toks[p.pos-1].Pos, "right curly brace `}` before `else` in a `let...else` statement not allowed")
					}
					if b, ok := ls.Init.(*BinaryExpr); ok && (b.Op == "&&" || b.Op == "||") {
						p.softErr(b.L.ExprPos(), fmt.Sprintf("a `%s` expression cannot be directly assigned in `let...else`", b.Op))
					}
					p.next()
					ls.Else = p.parseBlock()
				}
			}
		}
		if p.recovering && !p.is(";") {
			p.noteErr(&Error{File: p.file, Pos: p.tok().Pos, Msg: fmt.Sprintf("expected `;`, found `%s`", p.tok().String())})
			return ls
		}
		p.expect(";")
		return ls
	}
	if p.isItemStart() {
		pos := p.tok().Pos
		vis := p.parseVis()
		item := p.parseItemKind(ItemBase{Pos: pos, Attrs: attrs, Vis: vis})
		if item == nil {
			p.fail("expected item")
		}
		return &ItemStmt{Item: item}
	}
	// Macro invocation statement.
	if (t.Kind == Ident || t.Is("::")) && p.macroCallAhead() && !t.Is("union") {
		save := p.pos
		path := p.parsePath(pathMod)
		mac := p.parseMacroCallFromPath(path)
		if mac.Delim == '{' && !p.is(".") && !p.is("?") {
			hasSemi := p.eat(";")
			return &MacroStmt{Attrs: attrs, Mac: mac, Semi: hasSemi || !p.atBlockEnd(kind, closer)}
		}
		if p.is(";") {
			p.next()
			return &MacroStmt{Attrs: attrs, Mac: mac, Semi: true}
		}
		if p.atBlockEnd(kind, closer) {
			return &MacroStmt{Attrs: attrs, Mac: mac, Semi: false}
		}
		p.pos = save
	}
	e, blockLike := p.parseStmtExpr()
	if p.recovering && p.isKw("else") {
		if _, ok := e.(*AssignExpr); ok {
			p.softErr(p.next().Pos, "`<assignment> ... else { ... }` is not allowed")
			p.parseBlock()
			p.eat(";")
			return &ExprStmt{Expr: e, Semi: true, Attrs: attrs}
		}
	}
	if p.eat(";") {
		return &ExprStmt{Expr: e, Semi: true, Attrs: attrs}
	}
	if p.atBlockEnd(kind, closer) {
		for _, a := range attrs {
			switch a.Path {
			case "cfg", "cfg_attr", "allow", "warn", "deny", "forbid", "expect":
			default:
				if p.exprAttrs == nil {
					p.exprAttrs = map[Expr]Pos{}
				}
				p.exprAttrs[e] = a.Pos
			}
		}
		return &ExprStmt{Expr: e, Semi: false, Attrs: attrs}
	}
	if blockLike {
		return &ExprStmt{Expr: e, Semi: true, Implicit: true, Attrs: attrs}
	}
	if p.recovering && p.is("#") && p.isAt(1, "[") {
		p.softErr(p.tok().Pos, "expected `;`, found `#`")
		return &ExprStmt{Expr: e, Semi: true, Attrs: attrs}
	}
	p.fail("expected `;`, found `%s`", p.tok().String())
	return nil
}

func (p *Parser) parseStmtFragment() Stmt {
	if t := p.tok(); t.Kind == Interp {
		if s, ok := t.Node.(Stmt); ok {
			p.next()
			return s
		}
	}
	attrs := p.parseOuterAttrs()
	if p.isKw("let") {
		pos := p.next().Pos
		ls := &LetStmt{Pos: pos, Attrs: attrs}
		ls.Pat = p.parsePat()
		if p.eat(":") {
			if p.recovering {
				save := p.pos
				var ty Type
				if e := p.Try(func() { ty = p.parseType() }); e != nil {
					p.pos = save
					var init Expr
					if e2 := p.Try(func() { init = p.parseExpr() }); e2 == nil && p.is(";") {
						p.noteErr(e.(*Error))
						ls.Init = init
					} else {
						panic(e)
					}
				} else {
					ls.Type = ty
				}
			} else {
				ls.Type = p.parseType()
			}
		}
		if p.eat("=") {
			ls.Init = p.parseExpr()
			if p.eat("else") {
				ls.Else = p.parseBlock()
			}
		}
		return ls
	}
	if p.isItemStart() {
		pos := p.tok().Pos
		vis := p.parseVis()
		return &ItemStmt{Item: p.parseItemKind(ItemBase{Pos: pos, Attrs: attrs, Vis: vis})}
	}
	e, _ := p.parseStmtExpr()
	return &ExprStmt{Expr: e}
}

func isBlockLike(e Expr) bool {
	switch x := e.(type) {
	case *BlockExpr, *IfExpr, *MatchExpr, *LoopExpr, *WhileExpr, *ForExpr:
		return true
	case *MacroExpr:
		return x.Mac.Delim == '{'
	}
	return false
}

// parseStmtExpr parses an expression in statement position: a block-like
// expression ends the statement unless followed by `.` or `?`.
func (p *Parser) parseStmtExpr() (Expr, bool) {
	if p.startsBlockLike() {
		e := p.parsePrimary()
		if !isBlockLike(e) {
			return p.parseBinaryRest(p.parsePostfix(e), 0), false
		}
		if p.is(".") || p.is("?") {
			e = p.parsePostfix(e)
			return p.parseBinaryRest(e, 0), false
		}
		return e, true
	}
	return p.parseExpr(), false
}

func (p *Parser) startsBlockLike() bool {
	t := p.tok()
	switch {
	case t.Is("{"), t.Is("if"), t.Is("match"), t.Is("loop"), t.Is("while"), t.Is("for"):
		return true
	case t.Is("unsafe") && p.blockAt(1):
		return true
	case t.Is("const") && p.blockAt(1):
		return true
	case t.Is("async") && (p.blockAt(1) || (p.isAt(1, "move") && p.blockAt(2))):
		return true
	case t.Is("try") && p.blockAt(1):
		return true
	case t.Kind == Lifetime && p.isAt(1, ":"):
		return true
	case t.Kind == Interp:
		// An interpolated `$e:expr` holding `if true {}` keeps its
		// statement boundary.
		if e, ok := t.Node.(Expr); ok && isBlockLike(e) {
			return true
		}
	}
	return false
}

// blockAt reports whether the token n ahead starts a block: `{` or an
// interpolated `$b:block`.
func (p *Parser) blockAt(n int) bool {
	t := p.peek(n)
	if t.Is("{") {
		return true
	}
	if t.Kind == Interp {
		_, ok := t.Node.(*BlockExpr)
		return ok
	}
	return false
}

// flaggedBlock parses a block that the caller marks (async, const, ...);
// an interpolated block is copied so the fragment itself stays unmarked.
func (p *Parser) flaggedBlock() *BlockExpr {
	b := *p.parseBlock()
	return &b
}

// ---------------------------------------------------------------------------
// Expressions

const (
	precAssign  = 1
	precRange   = 2
	precOr      = 3
	precAnd     = 4
	precCompare = 5
	precBitOr   = 6
	precBitXor  = 7
	precBitAnd  = 8
	precShift   = 9
	precAdd     = 10
	precMul     = 11
	precCast    = 12
)

func binPrec(t Token) int {
	if t.Kind == Ident && t.Text == "as" && !t.Raw {
		return precCast
	}
	if t.Kind != Punct {
		return -1
	}
	switch t.Text {
	case "=", "+=", "-=", "*=", "/=", "%=", "^=", "&=", "|=", "<<=", ">>=":
		return precAssign
	case "..", "..=", "...":
		return precRange
	case "||":
		return precOr
	case "&&":
		return precAnd
	case "==", "!=", "<", ">", "<=", ">=":
		return precCompare
	case "|":
		return precBitOr
	case "^":
		return precBitXor
	case "&":
		return precBitAnd
	case "<<", ">>":
		return precShift
	case "+", "-":
		return precAdd
	case "*", "/", "%":
		return precMul
	}
	return -1
}

func (p *Parser) parseExpr() Expr { return p.parseExprPrec(0) }

func (p *Parser) parseExprNoStruct() Expr {
	saved := p.noStruct
	p.noStruct = true
	e := p.parseExpr()
	p.noStruct = saved
	return e
}

func (p *Parser) parseExprPrec(min int) Expr {
	if p.is("..") || p.is("..=") || p.is("...") {
		t := p.next()
		if t.Text == "..." {
			p.softErr(t.Pos, "unexpected token: `...`")
		}
		r := &RangeExpr{ExprBase: ExprBase{t.Pos}, Inclusive: t.Text == "..=" || t.Text == "..."}
		if p.canStartExpr() {
			r.Hi = p.parseExprPrec(precRange + 1)
		} else if r.Inclusive {
			p.softCodeErr(t.Pos, "E0586", "inclusive range with no end")
		}
		p.noRangeChain()
		return p.parseBinaryRest(r, min)
	}
	return p.parseBinaryRest(p.parseUnary(), min)
}

// noRangeChain fails at a range operator right after a range: ranges are
// non-associative (`1..2..3`).
func (p *Parser) noRangeChain() {
	if p.is("..") || p.is("..=") || p.is("...") {
		p.fail("expected one of `.`, `;`, `?`, `else`, or an operator, found `%s`", p.tok().Text)
	}
}

// canStartExpr reports whether the current token can begin an expression
// (used to decide whether a range has an upper bound).
func (p *Parser) canStartExpr() bool {
	t := p.tok()
	switch t.Kind {
	case EOF:
		return false
	case Ident:
		switch t.Text {
		case "as", "else", "in":
			return t.Raw
		}
		return true
	case Lifetime:
		return p.isAt(1, ":")
	case Punct:
		switch t.Text {
		case "(", "[", "-", "!", "*", "&", "&&", "|", "||", "::", "<", "..", "..=", "#":
			return true
		case "{":
			return !p.noStruct
		}
		return false
	}
	return true
}

func (p *Parser) parseBinaryRest(lhs Expr, min int) Expr {
	for {
		t := p.tok()
		prec := binPrec(*t)
		if prec < 0 || prec < min {
			return lhs
		}
		if t.Is("<") && t.Joint && p.isAt(1, "-") {
			p.fail("unexpected token: `<-`") // rustc's placement-syntax token
		}
		pos := t.Pos
		switch {
		case prec == precAssign:
			p.next()
			if t.Text == "=" {
				p.allowUnderscores(lhs)
			}
			rhs := p.parseExprPrec(precAssign)
			lhs = &AssignExpr{ExprBase: ExprBase{pos}, Op: t.Text, L: lhs, R: rhs}
		case prec == precRange:
			p.next()
			if t.Text == "..." {
				p.softErr(pos, "unexpected token: `...`")
			}
			r := &RangeExpr{ExprBase: ExprBase{pos}, Lo: lhs, Inclusive: t.Text == "..=" || t.Text == "..."}
			if p.canStartExpr() {
				r.Hi = p.parseExprPrec(precRange + 1)
			} else if r.Inclusive {
				p.softCodeErr(pos, "E0586", "inclusive range with no end")
			}
			p.noRangeChain()
			lhs = r
			if min > precRange {
				return lhs
			}
			// Ranges are non-associative; allow only lower-precedence ops after.
			min = precAssign
		case prec == precCast:
			p.next()
			ty := p.parseTypeImpl(false)
			lhs = &CastExpr{ExprBase: ExprBase{pos}, X: lhs, Type: ty}
		default:
			op := t.Text
			p.next()
			rhs := p.parseExprPrec(prec + 1)
			lhs = &BinaryExpr{ExprBase: ExprBase{pos}, Op: op, L: lhs, R: rhs}
		}
	}
}

func (p *Parser) parseUnary() Expr {
	t := p.tok()
	pos := t.Pos
	switch {
	case t.Is("-") || t.Is("!") || t.Is("*"):
		p.next()
		return &UnaryExpr{ExprBase: ExprBase{pos}, Op: t.Text, X: p.parseUnary()}
	case t.Is("&") || t.Is("&&"):
		if t.Is("&&") {
			p.splitPunct("&")
		}
		p.next()
		return p.parseRefTail(pos)
	case p.isKw("box") && p.canStartExprAt(1):
		p.next()
		return &BoxExpr{ExprBase: ExprBase{pos}, X: p.parseUnary()}
	}
	return p.parsePostfix(p.parsePrimary())
}

func (p *Parser) canStartExprAt(n int) bool {
	save := p.pos
	p.pos += n
	ok := p.canStartExpr()
	p.pos = save
	return ok
}

func (p *Parser) parseRefTail(pos Pos) Expr {
	r := &RefExpr{ExprBase: ExprBase{pos}}
	if p.pinSugar() {
		r.Mut = p.eat("mut")
		if !r.Mut {
			p.expect("const")
		}
	} else if p.is("raw") && (p.isKwAt(1, "const") || p.isKwAt(1, "mut")) {
		p.next()
		r.Raw = true
		r.Mut = p.next().Text == "mut"
	} else if p.recovering && p.is("raw") && p.peek(1).Kind == Ident && !p.peek(1).Is("as") && !p.peek(1).Is("in") && !p.peek(1).Is("else") {
		p.next()
		p.softErr(p.tok().Pos, fmt.Sprintf("expected `const` or `mut`, found `%s`", p.tok().String()))
		r.Raw = true
	} else {
		r.Mut = p.eat("mut")
	}
	r.X = p.parseUnary()
	return r
}

func (p *Parser) parsePostfix(e Expr) Expr {
	for {
		t := p.tok()
		switch {
		case t.Is("?"):
			p.next()
			e = &TryExpr{ExprBase: ExprBase{t.Pos}, X: e}
		case t.Is("("):
			args := p.parseCallArgs()
			e = &CallExpr{ExprBase: ExprBase{e.ExprPos()}, Fn: e, Args: args}
		case t.Is("["):
			p.next()
			saved := p.noStruct
			p.noStruct = false
			idx := p.parseExpr()
			p.noStruct = saved
			p.expect("]")
			e = &IndexExpr{ExprBase: ExprBase{t.Pos}, X: e, Index: idx}
		case t.Is(".") || (p.recovering && t.Is("->")):
			if t.Is("->") {
				p.noteErr(&Error{File: p.file, Pos: t.Pos, Msg: "`->` is not valid syntax for field accesses and method calls"})
			}
			p.next()
			n := p.tok()
			switch {
			case n.Is("await"):
				p.next()
				e = &AwaitExpr{ExprBase: ExprBase{t.Pos}, X: e}
			case n.Kind == Int && n.Suffix == "":
				p.next()
				e = &FieldExpr{ExprBase: ExprBase{n.Pos}, X: e, Name: n.Text}
			case n.Kind == Float && n.Suffix == "":
				// x.0.1 lexes as x . 0.1
				p.next()
				parts := strings.Split(n.Text, ".")
				e = &FieldExpr{ExprBase: ExprBase{n.Pos}, X: e, Name: parts[0]}
				if len(parts) > 1 && parts[1] != "" {
					e = &FieldExpr{ExprBase: ExprBase{n.Pos}, X: e, Name: parts[1]}
				} else if len(parts) > 1 && p.tok().Kind == Int && p.tok().Suffix == "" {
					// `x.0. 1`: the float's trailing dot is the next access.
					f := p.next()
					e = &FieldExpr{ExprBase: ExprBase{f.Pos}, X: e, Name: f.Text}
				}
			case n.Is("match"):
				p.gate("postfix match is experimental")
				p.next()
				m := &MatchExpr{ExprBase: ExprBase{n.Pos}, X: e}
				p.parseMatchArms(m)
				e = m
			case n.Kind == Ident:
				p.next()
				var turbo *GenericArgs
				if p.is("::") {
					p.next()
					turbo = p.parseGenericArgs()
				}
				if p.is("(") {
					args := p.parseCallArgs()
					e = &MethodCallExpr{ExprBase: ExprBase{n.Pos}, Recv: e, Method: n.Text, Turbo: turbo, Args: args}
				} else {
					e = &FieldExpr{ExprBase: ExprBase{n.Pos}, X: e, Name: n.Text}
				}
			default:
				if p.recovering && n.Kind == EOF {
					p.softErr(n.Pos, fmt.Sprintf("unexpected token `%s` after `.`", n.String()))
					return e
				}
				p.fail("unexpected token `%s` after `.`", n.String())
			}
		default:
			return e
		}
	}
}

func (p *Parser) parseCallArgs() []Expr {
	p.expect("(")
	saved := p.noStruct
	p.noStruct = false
	var args []Expr
	for !p.is(")") {
		attrs := p.parseOuterAttrs()
		off := !CfgTrue(attrs)
		e := p.parseExpr()
		if !off {
			if _, isCl := e.(*ClosureExpr); isCl {
				for _, a := range attrs {
					if a.Path == "track_caller" {
						p.gateAt(a.Pos, "`#[track_caller]` on closures is currently unstable")
					}
				}
			}
			args = append(args, e)
		}
		if !p.eat(",") {
			break
		}
	}
	p.noStruct = saved
	p.expect(")")
	return args
}

func (p *Parser) parseLiteral() *LitExpr {
	t := p.next()
	p.checkLitSuffix(t)
	l := &LitExpr{ExprBase: ExprBase{t.Pos}, Text: t.Text, Val: t.Val, Suffix: t.Suffix}
	switch t.Kind {
	case Int:
		l.Kind = LitInt
		l.U, l.UOK = ParseIntLit(t.Text)
		if l.UOK {
			l.F = float64(l.U)
			l.FOK = true
		}
	case Float:
		l.Kind = LitFloat
		l.F, l.FOK = parseFloatLit(t.Text)
	case Char:
		l.Kind = LitChar
	case Byte:
		l.Kind = LitByte
	case Str:
		l.Kind = LitStr
	case ByteStr:
		l.Kind = LitByteStr
	case CStr:
		l.Kind = LitCStr
	case Ident:
		if t.Text == "true" || t.Text == "false" {
			l.Kind = LitBool
			l.Bool = t.Text == "true"
			return l
		}
		fallthrough
	default:
		p.pos--
		p.fail("expected literal, found `%s`", t.String())
	}
	return l
}

func (p *Parser) parseLiteralFragment() Expr {
	if p.is("-") {
		pos := p.next().Pos
		return &UnaryExpr{ExprBase: ExprBase{pos}, Op: "-", X: p.parseLiteral()}
	}
	return p.parseLiteral()
}

func (p *Parser) parsePrimary() Expr {
	t := p.tok()
	pos := t.Pos
	if t.IsLiteral() {
		return p.parseLiteral()
	}
	if t.Kind == Interp {
		switch n := t.Node.(type) {
		case Expr:
			p.next()
			return n
		case *Path, *PathType:
			return p.parsePathStart()
		}
		p.fail("unexpected %s fragment in expression position", t.FragKind)
	}
	switch t.Kind {
	case Lifetime:
		if p.isAt(1, ":") {
			label := labelText(*t)
			p.checkLabel(*t)
			p.pos += 2
			switch {
			case p.isKw("loop"):
				return p.parseLoop(label)
			case p.isKw("while"):
				return p.parseWhile(label)
			case p.isKw("for"):
				return p.parseFor(label)
			case p.is("{"):
				b := p.parseBlock()
				b.Label = label
				return b
			}
			p.fail("expected loop or block after label")
		}
		if p.recovering {
			p.softErr(pos, "expected `while`, `for`, `loop` or `{` after a label")
			p.next()
			if body := strings.TrimPrefix(t.Text, "'"); utf8.RuneCountInString(body) == 1 {
				return &LitExpr{ExprBase: ExprBase{pos}, Kind: LitChar, Text: t.Text + "'", Val: body}
			}
			return &TupleExpr{ExprBase: ExprBase{pos}}
		}
		p.fail("unexpected lifetime `%s`", t.Text)
	case Punct:
		switch t.Text {
		case ".":
			if p.recovering && p.peek(1).Kind == Int {
				p.softErr(pos, "float literals must have an integer part")
				p.next()
				n := p.next()
				text := "0." + n.Text
				f, fok := parseFloatLit(text)
				return &LitExpr{ExprBase: ExprBase{pos}, Kind: LitFloat, Text: text, Suffix: n.Suffix, F: f, FOK: fok}
			}
		case "(":
			p.next()
			saved := p.noStruct
			p.noStruct = false
			defer func() { p.noStruct = saved }()
			if p.eat(")") {
				return &TupleExpr{ExprBase: ExprBase{pos}}
			}
			var elems []Expr
			sawComma := false
			for !p.is(")") {
				off := p.cfgOff()
				e := p.parseExpr()
				if !off {
					elems = append(elems, e)
				}
				if !p.eat(",") {
					if p.recovering && !p.is(")") && p.canStartExpr() {
						p.softErr(p.tok().Pos, fmt.Sprintf("expected one of `)`, `,`, `.`, `?`, or an operator, found `%s`", p.tok().String()))
						sawComma = true
						continue
					}
					break
				}
				sawComma = true
			}
			p.expect(")")
			if len(elems) == 1 && !sawComma {
				return &ParenExpr{ExprBase: ExprBase{pos}, X: elems[0]}
			}
			return &TupleExpr{ExprBase: ExprBase{pos}, Elems: elems}
		case "[":
			p.next()
			saved := p.noStruct
			p.noStruct = false
			defer func() { p.noStruct = saved }()
			if p.eat("]") {
				return &ArrayExpr{ExprBase: ExprBase{pos}}
			}
			off := p.cfgOff()
			first := p.parseExpr()
			if p.eat(";") {
				n := p.parseExpr()
				p.allowUnderscores(n)
				p.expect("]")
				return &ArrayRepeatExpr{ExprBase: ExprBase{pos}, Elem: first, Len: n}
			}
			var elems []Expr
			if !off {
				elems = append(elems, first)
			}
			for p.eat(",") {
				if p.is("]") {
					break
				}
				off := p.cfgOff()
				e := p.parseExpr()
				if !off {
					elems = append(elems, e)
				}
			}
			p.expect("]")
			return &ArrayExpr{ExprBase: ExprBase{pos}, Elems: elems}
		case "{":
			return p.parseBlock()
		case "|", "||":
			return p.parseClosure(Pos{}, false, false)
		case "::", "<", "<<":
			return p.parsePathStart()
		case "..", "..=", "...":
			// Prefix range as an operand (`&..0`).
			p.next()
			if t.Text == "..." {
				p.softErr(pos, "unexpected token: `...`")
			}
			r := &RangeExpr{ExprBase: ExprBase{pos}, Inclusive: t.Text == "..=" || t.Text == "..."}
			if p.canStartExpr() {
				r.Hi = p.parseExprPrec(precRange + 1)
			} else if r.Inclusive {
				p.softCodeErr(pos, "E0586", "inclusive range with no end")
			}
			return r
		case "#":
			if p.isAt(1, "!") {
				p.fail("an inner attribute is not permitted in this context")
			}
			if !p.isAt(1, "[") {
				p.fail("expected `[`, found `%s`", p.peek(1).String())
			}
			attrs := p.parseOuterAttrs()
			e := p.parsePrimary()
			if len(attrs) > 0 {
				if !p.cfgDisabled {
					for _, a := range attrs {
						if a.Path == "cfg" || a.Path == "cfg_attr" {
							p.exprAttrList = append(p.exprAttrList, a)
						}
					}
				}
				if p.exprAttrs == nil {
					p.exprAttrs = map[Expr]Pos{}
				}
				p.exprAttrs[e] = attrs[0].Pos
			}
			return e
		}
	case Ident:
		if t.Raw {
			return p.parsePathStart()
		}
		switch t.Text {
		case "true", "false":
			return p.parseLiteral()
		case "if":
			return p.parseIf()
		case "match":
			return p.parseMatch()
		case "loop":
			return p.parseLoop("")
		case "while":
			return p.parseWhile("")
		case "for":
			if p.isAt(1, "<") {
				// for<'a> |x| closure
				at := p.tok().Pos
				names, tyPos := p.parseForLifetimes()
				e := p.parsePrimary()
				if c, ok := e.(*ClosureExpr); ok {
					c.Binder, c.BinderPos, c.BinderNames, c.ForTyPos = true, at, names, tyPos
				}
				return e
			}
			return p.parseFor("")
		case "unsafe":
			upos := p.next().Pos
			b := p.flaggedBlock()
			b.Unsafe = true
			b.UnsafePos = upos
			return b
		case "const":
			if p.blockAt(1) {
				p.next()
				b := p.flaggedBlock()
				b.Const = true
				return b
			}
			if p.isAt(1, "|") || p.isAt(1, "||") || p.isAt(1, "move") {
				p.gate("const closures are experimental")
			}
			p.next()
			return p.parsePrimary()
		case "static":
			p.gate("coroutine syntax is experimental")
			p.next()
			return p.parsePrimary()
		case "async":
			start := p.tok().Pos
			if p.blockAt(1) || (p.isAt(1, "move") && p.blockAt(2)) {
				p.next()
				mv := p.eat("move")
				b := p.flaggedBlock()
				b.Pos = start
				b.Async = true
				b.Move = mv
				return b
			}
			p.next()
			mv := p.eat("move")
			return p.parseClosure(start, mv, true)
		case "try":
			if p.isAt(1, "bikeshed") {
				// try bikeshed T { .. }: a heterogeneous try block (unstable)
				p.gate("`try bikeshed` expression is experimental")
				p.pos += 2
				saved := p.noStruct
				p.noStruct = true
				p.parseType()
				p.noStruct = saved
				// already gated: not also reported as a plain `try` block
				return p.flaggedBlock()
			}
			if p.blockAt(1) {
				p.next()
				b := p.flaggedBlock()
				b.Try = true
				return b
			}
		case "move":
			start := p.tok().Pos
			if p.isAt(1, "(") {
				// move(expr) (unstable)
				p.gate("`move(expr)` syntax is experimental")
				p.next()
				return p.parsePrimary()
			}
			p.next()
			return p.parseClosure(start, true, false)
		case "do":
			if p.isAt(1, "yeet") {
				p.gate("`do yeet` expression is experimental")
				p.pos += 2
				y := &YeetExpr{ExprBase: ExprBase{pos}}
				if p.canStartExpr() {
					y.X = p.parseExpr()
				}
				return y
			}
		case "return":
			p.next()
			r := &ReturnExpr{ExprBase: ExprBase{pos}}
			if p.canStartExpr() {
				r.X = p.parseExpr()
			}
			return r
		case "yield":
			p.next()
			r := &YieldExpr{ExprBase: ExprBase{pos}}
			if p.canStartExpr() {
				r.X = p.parseExpr()
			}
			return r
		case "become":
			p.next()
			return &ReturnExpr{ExprBase: ExprBase{pos}, X: p.parseExpr()}
		case "break":
			p.next()
			b := &BreakExpr{ExprBase: ExprBase{pos}}
			if p.tok().Kind == Lifetime {
				if p.recovering && p.isAt(1, ":") && p.isAt(2, "{") {
					p.softErr(p.tok().Pos, "parentheses are required around this expression to avoid confusion with a labeled break expression")
					b.X = p.parseExpr()
					return b
				}
				p.checkLabel(*p.tok())
				b.Label = labelText(p.next())
			}
			if p.canStartExpr() && !(p.noStruct && p.is("{")) {
				b.X = p.parseExpr()
			}
			return b
		case "continue":
			p.next()
			c := &ContinueExpr{ExprBase: ExprBase{pos}}
			if p.tok().Kind == Lifetime {
				p.checkLabel(*p.tok())
				c.Label = labelText(p.next())
			}
			return c
		case "let":
			p.next()
			l := &LetExpr{ExprBase: ExprBase{pos}}
			p.lets = append(p.lets, l)
			l.Pat = p.parsePat()
			p.expect("=")
			saved := p.noStruct
			p.noStruct = !p.guard // a match guard ends at `=>`, not `{`
			l.X = p.parseExprPrec(precCompare)
			p.noStruct = saved
			return l
		case "_":
			p.next()
			u := &UnderscoreExpr{ExprBase{pos}}
			p.underscores = append(p.underscores, u)
			return u
		}
		return p.parsePathStart()
	}
	p.fail("expected expression, found `%s`", t.String())
	return nil
}

// parsePathStart parses a path expression, struct literal, or macro call.
func (p *Parser) parsePathStart() Expr {
	pos := p.tok().Pos
	path := p.parsePath(pathExpr)
	if p.is("!") && (p.isAt(1, "(") || p.isAt(1, "[") || p.isAt(1, "{")) && path.QSelf == nil {
		for _, seg := range path.Segments {
			if seg.Args != nil {
				p.softErr(seg.Pos, "generic arguments in macro path")
				break
			}
		}
		mac := p.parseMacroCallFromPath(path)
		return &MacroExpr{ExprBase: ExprBase{pos}, Mac: mac}
	}
	if p.is("{") && !p.noStruct && (p.structLitAhead() || p.recovering) {
		return p.parseStructLit(path)
	}
	return &PathExpr{ExprBase: ExprBase{pos}, Path: path}
}

// structLitAhead decides whether `Path {` starts a struct literal.
func (p *Parser) structLitAhead() bool {
	t1 := p.peek(1)
	if t1.Is("}") {
		return true
	}
	if t1.Is("..") {
		return true
	}
	if t1.Is("#") {
		return true
	}
	if t1.Kind == Ident || t1.Kind == Int {
		t2 := p.peek(2)
		return (t2.Is(":") && !t2.Is("::")) || t2.Is(",") || t2.Is("}")
	}
	return false
}

func (p *Parser) parseStructLit(path *Path) Expr {
	se := &StructExpr{ExprBase: ExprBase{path.Pos}, Path: path}
	p.expect("{")
	saved := p.noStruct
	p.noStruct = false
	for !p.is("}") {
		off := p.cfgOff()
		if off && !p.is("..") {
			// Skip a disabled `name: value` / shorthand field.
			if p.tok().Kind == Int {
				p.next()
			} else {
				p.expectAnyIdent()
			}
			if p.eat(":") {
				p.parseExpr()
			}
			if !p.eat(",") {
				break
			}
			continue
		}
		if p.eat("..") {
			if p.is("}") {
				se.Rest = true
			} else {
				se.Base = p.parseExpr()
			}
			break
		}
		t := *p.tok()
		var name string
		if t.Kind == Int {
			name = p.next().Text
		} else if p.recovering && t.Kind == Ident && t.IsKeyword() && !t.Raw && !p.isAt(1, ":") {
			p.softErr(t.Pos, fmt.Sprintf("expected identifier, found keyword `%s`", t.Text))
			p.skipToDelim("}", "}")
			break
		} else {
			name = p.expectNameIdent()
		}
		if p.eat(":") {
			se.Fields = append(se.Fields, FieldInit{Pos: t.Pos, Name: name, Value: p.parseExpr()})
		} else {
			if t.Kind == Int {
				p.softErr(t.Pos, fmt.Sprintf("expected identifier, found `%s`", name))
			}
			pe := &PathExpr{ExprBase: ExprBase{t.Pos}, Path: &Path{Pos: t.Pos, Segments: []PathSegment{{Pos: t.Pos, Name: name, Mark: t.Mark}}}}
			se.Fields = append(se.Fields, FieldInit{Pos: t.Pos, Name: name, Value: pe, Shorthand: true})
		}
		if !p.eat(",") {
			break
		}
	}
	p.noStruct = saved
	p.expect("}")
	return se
}

// parseClosure parses a closure whose `|` is the current token; start is
// the position of a leading `move`/`async` (zero: the `|`), where rustc's
// span of the closure begins.
func (p *Parser) parseClosure(start Pos, move, async bool) Expr {
	pos := start
	if pos.Line == 0 {
		pos = p.tok().Pos
	}
	c := &ClosureExpr{ExprBase: ExprBase{pos}, Move: move, Async: async}
	if p.eat("||") {
		// no params
	} else {
		p.expect("|")
		for !p.isSplit("|") && !p.atEOF() {
			p.parseOuterAttrs()
			cp := ClosureParam{Pat: p.parsePatNoTopAlt()}
			if p.eat(":") {
				cp.Type = p.parseTypeImpl(false)
			}
			c.Params = append(c.Params, cp)
			if !p.eat(",") {
				if p.recovering && !p.isSplit("|") {
					p.softErr(p.tok().Pos, fmt.Sprintf("expected one of `,` or `|`, found `%s`", p.tok().String()))
					p.skipToDelim(",", "|")
					if p.eat(",") {
						continue
					}
				}
				break
			}
		}
		p.expect("|")
	}
	if p.eat("->") {
		c.Ret = p.parseTypeImpl(false)
		c.Body = p.parseBlock()
		return c
	}
	saved := p.noStruct
	p.noStruct = false
	if p.recovering && !p.canStartExpr() {
		p.softErr(p.tok().Pos, fmt.Sprintf("expected expression, found `%s`", p.tok().String()))
		c.Body = &TupleExpr{ExprBase: ExprBase{p.tok().Pos}}
	} else {
		c.Body = p.parseExpr()
	}
	p.noStruct = saved
	return c
}

func (p *Parser) parseCond() Expr {
	saved := p.noStruct
	p.noStruct = true
	e := p.parseExpr()
	p.noStruct = saved
	b, chain := e.(*BinaryExpr)
	chain = chain && b.Op == "&&" && p.edition != 0 && p.edition < Edition2024
	p.allowLets(e, chain)
	return e
}

// allowLets marks the `let` expressions of condition e that rustc accepts:
// e itself, or the operands of a chain of `&&` from it. chain marks them as
// a let chain of an edition before 2024.
func (p *Parser) allowLets(e Expr, chain bool) {
	switch x := e.(type) {
	case *LetExpr:
		if p.okLets == nil {
			p.okLets = map[*LetExpr]letUse{}
		}
		p.okLets[x] = letInCond
		if chain {
			p.okLets[x] = letInChain
		}
	case *BinaryExpr:
		if x.Op == "&&" {
			p.allowLets(x.L, chain)
			p.allowLets(x.R, chain)
		}
	}
}

// letUse classifies a `let` expression: outside a condition (an error),
// in one, or in a let chain before edition 2024 (an error).
type letUse uint8

const (
	letMisplaced letUse = iota
	letInCond
	letInChain
)

// misplacedLets returns an error for each `let` expression outside the
// conditions of `if`, `while` and match guards. rustc reports these while
// parsing and goes on.
func (p *Parser) misplacedLets() []*Error {
	var out []*Error
	for _, l := range p.lets {
		switch p.okLets[l] {
		case letMisplaced:
			out = append(out, &Error{File: p.file, Pos: l.Pos, Msg: "expected expression, found `let` statement"})
		case letInChain:
			out = append(out, &Error{File: p.file, Pos: l.Pos, Msg: "let chains are only allowed in Rust 2024 or later"})
		}
	}
	return out
}

func (p *Parser) parseIf() Expr {
	pos := p.next().Pos
	ie := &IfExpr{ExprBase: ExprBase{pos}}
	ie.Cond = p.parseCond()
	ie.Then = p.parseBlock()
	if p.isKw("else") {
		p.next()
		if p.isKw("if") {
			ie.Else = p.parseIf()
		} else {
			ie.Else = p.parseBlock()
		}
	}
	return ie
}

func (p *Parser) parseMatch() Expr {
	pos := p.next().Pos
	m := &MatchExpr{ExprBase: ExprBase{pos}}
	m.X = p.parseExprNoStruct()
	p.parseMatchArms(m)
	return m
}

// parseMatchArms parses the braced arm list of a match on m.X.
func (p *Parser) parseMatchArms(m *MatchExpr) {
	p.expect("{")
	p.parseInnerAttrs()
	for !p.is("}") {
		arm := MatchArm{Attrs: p.parseOuterAttrs()}
		arm.Pat = p.parsePat()
		if p.isKw("if") {
			p.next()
			saved, savedGuard := p.noStruct, p.guard
			p.noStruct, p.guard = false, true // `=>` ends a guard, so struct literals are fine
			arm.Guard = p.parseExpr()
			p.allowLets(arm.Guard, false)
			p.noStruct, p.guard = saved, savedGuard
		}
		if (p.is("}") || p.is(",")) && p.pos > 0 && p.toks[p.pos-1].Is("!") {
			// Bodyless arm for a never pattern (`!`).
			arm.Body = &BlockExpr{ExprBase: ExprBase{p.toks[p.pos-1].Pos}}
			m.Arms = append(m.Arms, arm)
			p.eat(",")
			continue
		}
		if p.recovering && p.is(":") && !p.is("::") {
			p.noteErr(&Error{File: p.file, Pos: p.tok().Pos, Msg: "expected `=>`, found `:`"})
			p.next()
			p.parseType()
		}
		if p.recovering && p.is(">=") {
			p.noteErr(&Error{File: p.file, Pos: p.tok().Pos, Msg: "expected `=>`, found `>=`"})
			p.next()
		} else {
			p.expect("=>")
		}
		body, blockLike := p.parseStmtExpr()
		arm.Body = body
		m.Arms = append(m.Arms, arm)
		if p.eat(",") {
			continue
		}
		if !blockLike && !p.is("}") {
			p.fail("expected `,` following `match` arm")
		}
	}
	p.expect("}")
}

// gate records a pre-expansion feature gate at the current token.
func (p *Parser) gate(msg string) { p.gateAt(p.tok().Pos, msg) }

func (p *Parser) gateAt(pos Pos, msg string) {
	p.gates = append(p.gates, Gate{Pos: pos, Msg: msg})
}

// Gates returns the pre-expansion feature gates recorded during parsing.
func (p *Parser) Gates() []Gate { return p.gates }

// ExprAttrs returns the expression-attribute positions recorded during parsing.
func (p *Parser) ExprAttrs() map[Expr]Pos { return p.exprAttrs }

// fieldDefault parses a field's default value (`x: u8 = 3`, `(u8 = 3)`),
// gated pre-expansion; rustc points from the end of the field's type.
func (p *Parser) fieldDefault(f *Field) {
	prev := p.toks[p.pos-1]
	end := prev.Pos
	end.Col += int32(utf8.RuneCountInString(prev.String()))
	p.next()
	p.gateAt(end, "default values on fields are experimental")
	f.Default = p.parseExpr()
}

const pinGate = "pinned reference syntax is experimental"

// pinSugar consumes `pin` in `&pin mut`/`&pin const` (and `ref pin ..`),
// recording the gate; `mut`/`const` is left for the caller.
func (p *Parser) pinSugar() bool {
	if p.is("pin") && (p.isKwAt(1, "mut") || p.isKwAt(1, "const")) {
		p.gate(pinGate)
		p.next()
		return true
	}
	return false
}

func (p *Parser) eatBadLoopBodyLabel() {
	if p.recovering && p.tok().Kind == Lifetime && p.isAt(1, ":") && p.isAt(2, "{") {
		p.softErr(p.tok().Pos, "block label not supported here")
		p.pos += 2
	}
}

func (p *Parser) parseLoop(label string) Expr {
	pos := p.next().Pos
	p.eatBadLoopBodyLabel()
	return &LoopExpr{ExprBase: ExprBase{pos}, Label: label, Body: p.parseBlock()}
}

func (p *Parser) parseWhile(label string) Expr {
	pos := p.next().Pos
	w := &WhileExpr{ExprBase: ExprBase{pos}, Label: label}
	w.Cond = p.parseCond()
	p.eatBadLoopBodyLabel()
	w.Body = p.parseBlock()
	return w
}

func (p *Parser) parseFor(label string) Expr {
	pos := p.next().Pos
	f := &ForExpr{ExprBase: ExprBase{pos}, Label: label}
	if p.recovering && p.is("(") && p.forParenHeadAhead() {
		p.noteErr(&Error{File: p.file, Pos: p.tok().Pos, Msg: "unexpected parentheses surrounding `for` loop head"})
		p.next()
		f.Pat = p.parsePat()
		p.expect("in")
		f.Iter = p.parseExpr()
		p.expect(")")
		p.eatBadLoopBodyLabel()
		f.Body = p.parseBlock()
		return f
	}
	if p.recovering && p.isKw("else") {
		p.softErr(p.next().Pos, "expected identifier, found keyword `else`")
		f.Pat = &WildPat{Pos: pos}
		if p.isKw("if") {
			p.next()
			p.gate("guard patterns are experimental")
			p.parseExprNoStruct()
		}
	} else {
		f.Pat = p.parsePat()
	}
	if p.recovering && !p.isKw("in") {
		p.softErr(p.tok().Pos, "missing `in` in `for` loop")
	} else {
		p.expect("in")
	}
	f.Iter = p.parseExprNoStruct()
	p.eatBadLoopBodyLabel()
	f.Body = p.parseBlock()
	return f
}

func (p *Parser) forParenHeadAhead() bool {
	depth := 0
	for i := 0; i < 64; i++ {
		t := p.peek(i)
		switch {
		case t.Kind == EOF:
			return false
		case t.Is("("):
			depth++
		case t.Is(")"):
			depth--
			if depth == 0 {
				return false
			}
		case t.Is("in") && depth == 1:
			return true
		}
	}
	return false
}
