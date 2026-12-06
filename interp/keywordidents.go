package interp

import (
	"github.com/TechDufus/go-rust/syntax"
)

// The keyword_idents lints: identifiers that are keywords of a later
// edition (`async`, `await`, `try`, `dyn` in 2015; `gen` before 2024).
// rustc checks them on tokens before expansion, so they apply inside macro
// definitions and invocations too (but not to `$name` metavariables or
// identifiers written raw, `r#async`). In 2015 the lexer turns these words
// into identifiers (Raw and Plain); `dyn` stays a keyword before a type
// (syntax.DynStartsType) and is linted only outside macros. Being
// token-level, lint levels are resolved here from the attribute tokens:
// crate attributes, and each outer or inner attribute over the token span
// of its item, statement, field or arm (see lintSpans).

// keywordLints maps an identifier to its lint and the lint names
// (lint, group, edition group) that set its level.
func keywordLint(text string, ed syntax.Edition) (msg string, names []string) {
	switch text {
	case "async", "await", "try", "dyn":
		if ed == syntax.Edition2015 {
			return "`" + text + "` is a keyword in the 2018 edition", []string{"keyword_idents_2018", "keyword_idents", "rust_2018_compatibility"}
		}
	case "gen":
		if ed < syntax.Edition2024 {
			return "`gen` is a keyword in the 2024 edition", []string{"keyword_idents_2024", "keyword_idents", "rust_2024_compatibility"}
		}
	}
	return "", nil
}

// lintSpan is a lint attribute applying to tokens [from, to].
type lintSpan struct {
	from, to int
	level    string // allow, warn, deny, forbid, expect
	names    []string
}

func (ck *checker) keywordIdents(toks []syntax.Token) {
	var spans []lintSpan // built on first use
	built := false
	match := matchDelims(toks)
	macroEnd := -1 // end of the macro token tree being scanned (dyn only)
	for i, t := range toks {
		if i > macroEnd && isMacroBang(toks, i) {
			if j := i + 2; j < len(toks) && match[j] > 0 {
				macroEnd = match[j]
			} else if j := i + 3; j < len(toks) && match[j] > 0 { // macro_rules! name { .. }
				macroEnd = match[j]
			}
		}
		if t.Kind != syntax.Ident || t.Raw && !t.Plain || i > 0 && toks[i-1].Is("$") {
			continue
		}
		msg, names := keywordLint(t.Text, ck.in.g.edition)
		if names == nil {
			continue
		}
		if t.Text == "dyn" && (!t.Plain || i <= macroEnd) {
			continue
		}
		if !built {
			spans, built = lintSpans(toks, match), true
		}
		if tokenLintDenied(spans, i, names) {
			ck.errorf(t.Pos, "", "%s", msg)
		}
	}
}

// isMacroBang reports whether toks[i] is the name of a macro invocation or
// `macro_rules!` (an identifier followed by `!` and a delimiter, or by `!`,
// a name and a delimiter).
func isMacroBang(toks []syntax.Token, i int) bool {
	return toks[i].Kind == syntax.Ident && i+2 < len(toks) && toks[i+1].Is("!") &&
		(isOpen(toks[i+2]) || toks[i+2].Kind == syntax.Ident && i+3 < len(toks) && isOpen(toks[i+3]))
}

func isOpen(t syntax.Token) bool { return t.Is("(") || t.Is("[") || t.Is("{") }

// matchDelims maps each opening delimiter token to its closing one (and
// leaves 0 elsewhere).
func matchDelims(toks []syntax.Token) []int {
	m := make([]int, len(toks))
	var stack []int
	for i, t := range toks {
		switch {
		case isOpen(t):
			stack = append(stack, i)
		case t.Is(")") || t.Is("]") || t.Is("}"):
			if n := len(stack); n > 0 {
				m[stack[n-1]] = i
				stack = stack[:n-1]
			}
		}
	}
	return m
}

// lintSpans collects the lint attributes of the token stream with the
// token range each applies to.
func lintSpans(toks []syntax.Token, match []int) []lintSpan {
	var spans []lintSpan
	var open []int // enclosing `{` indices
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch {
		case t.Is("{"):
			open = append(open, i)
			continue
		case t.Is("}"):
			if n := len(open); n > 0 {
				open = open[:n-1]
			}
			continue
		case !t.Is("#"):
			continue
		}
		inner := i+1 < len(toks) && toks[i+1].Is("!")
		b := i + 1
		if inner {
			b++
		}
		if b >= len(toks) || !toks[b].Is("[") || match[b] == 0 {
			continue
		}
		end := match[b]
		level, names := attrLint(toks[b+1 : end])
		if level != "" {
			s := lintSpan{level: level, names: names}
			switch {
			case inner && len(open) == 0:
				s.from, s.to = 0, len(toks)-1
			case inner:
				s.from, s.to = end+1, match[open[len(open)-1]]
			default:
				s.from, s.to = end+1, nodeEnd(toks, match, end+1)
			}
			spans = append(spans, s)
		}
		i = end
	}
	return spans
}

// attrLint returns the level and lint names of attribute tokens
// `deny(a, b)` (level "" for other attributes).
func attrLint(toks []syntax.Token) (string, []string) {
	if len(toks) < 3 || toks[0].Kind != syntax.Ident || !toks[1].Is("(") {
		return "", nil
	}
	switch toks[0].Text {
	case "allow", "warn", "deny", "forbid", "expect":
	default:
		return "", nil
	}
	var names []string
	for k := 2; k < len(toks); k++ {
		if toks[k].Kind == syntax.Ident && (k+1 >= len(toks) || !toks[k+1].Is("::")) && !toks[k-1].Is("::") {
			names = append(names, toks[k].Text)
		}
	}
	return toks[0].Text, names
}

// nodeEnd returns the last token of the item, statement, field or arm
// starting at s (after its outer attributes): it ends at a `;` or `,`
// outside groups, before a closer of the enclosing group, or with a braced
// group that no `else`, `.`, `?` or `as` continues.
func nodeEnd(toks []syntax.Token, match []int, s int) int {
	for k := s; k < len(toks); k++ {
		t := toks[k]
		switch {
		case t.Is("#") && k+1 < len(toks) && toks[k+1].Is("[") && match[k+1] > 0:
			k = match[k+1] // a further attribute of the same node
		case t.Is("{"):
			if match[k] == 0 {
				return len(toks) - 1
			}
			k = match[k]
			if n := k + 1; n >= len(toks) || !(toks[n].Is("else") || toks[n].Is(".") || toks[n].Is("?") || toks[n].Is("as")) {
				return k
			}
		case t.Is("(") || t.Is("["):
			if match[k] == 0 {
				return len(toks) - 1
			}
			k = match[k]
		case t.Is(";") || t.Is(","):
			return k
		case t.Is(")") || t.Is("]") || t.Is("}"):
			return k - 1
		}
	}
	return len(toks) - 1
}

// tokenLintDenied reports whether a lint named by names is an error at
// token i: the default (allow) changed by the attributes over it, outer
// spans before inner ones (spans are in source order, and an enclosing
// span starts before the ones it holds); a forbid cannot be relaxed.
func tokenLintDenied(spans []lintSpan, i int, names []string) bool {
	denied, forbidden := false, false
	for _, s := range spans {
		if i < s.from || i > s.to || !namesAny(s.names, names) {
			continue
		}
		switch {
		case s.level == "forbid":
			denied, forbidden = true, true
		case forbidden:
		case s.level == "deny":
			denied = true
		default:
			denied = false
		}
	}
	return denied
}

func namesAny(have, want []string) bool {
	for _, h := range have {
		for _, w := range want {
			if h == w {
				return true
			}
		}
	}
	return false
}
