// Package syntax implements lexing and parsing of Rust source code.
package syntax

import (
	"fmt"
	"strings"
)

// Pos is a source position. Line and Col are 1-based.
type Pos struct {
	Line int32
	Col  int32
}

func (p Pos) String() string { return fmt.Sprintf("%d:%d", p.Line, p.Col) }

// Kind classifies a token.
type Kind uint8

const (
	EOF Kind = iota
	Ident
	Lifetime
	Int
	Float
	Char
	Byte
	Str
	ByteStr
	CStr
	Punct
	// Interp is an interpolated macro fragment ($e:expr etc). Node holds the
	// parsed AST node and Orig its source tokens.
	Interp
)

var kindNames = [...]string{
	EOF: "EOF", Ident: "identifier", Lifetime: "lifetime", Int: "integer literal",
	Float: "float literal", Char: "char literal", Byte: "byte literal",
	Str: "string literal", ByteStr: "byte string literal", CStr: "C string literal",
	Punct: "punctuation", Interp: "interpolated fragment",
}

func (k Kind) String() string { return kindNames[k] }

// Token is a lexical token.
//
// For identifiers Text is the name (without any r# prefix). For literals Text
// is the source spelling without the suffix, Val the decoded content of
// string-like literals and Suffix the literal suffix. For punctuation Text is
// the operator spelling.
type Token struct {
	Kind Kind
	Raw  bool // raw identifier (r#name) or raw string literal
	// Plain marks a later edition's keyword used as an identifier in an
	// older edition (`try` in 2015); it is Raw but prints without r#.
	Plain  bool
	Joint  bool // no whitespace between this token and the next one
	Doc    bool // the `#` of an attribute desugared from a doc comment
	Pos    Pos
	Text   string
	Val    string
	Suffix string
	// Interpolated fragments only.
	Node     any
	Orig     []Token
	FragKind string
	// Hygiene mark of identifiers introduced by a macro expansion.
	Mark uint32
	// Respace marks tokens whose source spacing is meaningless (produced by
	// macro substitution); they print with rustc's space_between heuristic.
	Respace bool
	// Site is the outermost macro invocation that produced this token
	// (zero for tokens written directly in the source).
	Site Pos
}

func (t Token) String() string {
	switch t.Kind {
	case EOF:
		return "<eof>"
	case Ident:
		if t.Raw && !t.Plain {
			return "r#" + t.Text
		}
		return t.Text
	case Int, Float, Char, Byte, Str, ByteStr, CStr:
		return t.Text + t.Suffix
	case Interp:
		return TokensString(t.Orig)
	}
	return t.Text
}

// TokensString renders tokens with their original spacing (as stringify!).
func TokensString(toks []Token) string {
	var sb strings.Builder
	for i, t := range toks {
		if t.Kind == EOF {
			break
		}
		if i > 0 {
			prev := toks[i-1]
			if prev.Respace && spaceBetween(prev, t) || !prev.Respace && !prev.Joint {
				sb.WriteByte(' ')
			}
		}
		sb.WriteString(t.String())
	}
	return sb.String()
}

// spaceBetween is rustc's pretty-printer rule for separating two tokens
// whose source spacing is unknown.
func spaceBetween(a, b Token) bool {
	punct := func(t Token) bool {
		return t.Kind == Punct && !(t.Is("(") || t.Is(")") || t.Is("[") || t.Is("]") || t.Is("{") || t.Is("}"))
	}
	switch {
	case a.Is("(") || a.Is("["), b.Is(")") || b.Is("]"):
		return false
	case a.Is(".") && !punct(b):
		return false
	case (b.Is(",") || b.Is(";") || b.Is(".")) && !punct(a):
		return false
	case b.Is("(") && a.Kind == Ident && (a.Raw || !strictKeywords[a.Text] || a.Text == "fn" || a.Text == "Self" || a.Text == "pub"):
		return false
	case a.Is("#") && b.Is("["):
		return false
	}
	return true
}

// Is reports whether t is the punctuation or non-raw identifier s.
func (t Token) Is(s string) bool {
	return (t.Kind == Punct || (t.Kind == Ident && !t.Raw)) && t.Text == s
}

// IsLiteral reports whether t is a literal token.
func (t Token) IsLiteral() bool { return t.Kind >= Int && t.Kind <= CStr }

var strictKeywords = map[string]bool{
	"as": true, "break": true, "const": true, "continue": true, "crate": true,
	"else": true, "enum": true, "extern": true, "false": true, "fn": true,
	"for": true, "if": true, "impl": true, "in": true, "let": true, "loop": true,
	"match": true, "mod": true, "move": true, "mut": true, "pub": true, "ref": true,
	"return": true, "self": true, "Self": true, "static": true, "struct": true,
	"super": true, "trait": true, "true": true, "type": true, "unsafe": true,
	"use": true, "where": true, "while": true, "async": true, "await": true,
	"dyn": true, "abstract": true, "become": true, "box": true, "do": true,
	"final": true, "macro": true, "override": true, "priv": true, "typeof": true,
	"unsized": true, "virtual": true, "yield": true, "try": true, "gen": false,
}

// IsKeyword reports whether t is a strict or reserved keyword.
func (t Token) IsKeyword() bool { return t.Kind == Ident && !t.Raw && strictKeywords[t.Text] }

// IsPlainIdent reports whether t is an identifier that is not a keyword.
func (t Token) IsPlainIdent() bool { return t.Kind == Ident && (t.Raw || !strictKeywords[t.Text]) }

// Error is a positioned diagnostic.
type Error struct {
	File string
	Pos  Pos
	Msg  string
	Code string // rustc's error code, when it has one
	// Fatal marks an error rustc does not recover from: parsing stops.
	Fatal bool
}

func (e *Error) Error() string {
	if e.File != "" {
		return fmt.Sprintf("%s:%d:%d: %s", e.File, e.Pos.Line, e.Pos.Col, e.Msg)
	}
	return fmt.Sprintf("%d:%d: %s", e.Pos.Line, e.Pos.Col, e.Msg)
}
