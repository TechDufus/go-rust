package interp

import (
	"github.com/TechDufus/go-rust/syntax"
)

// The single_use_lifetimes and unused_lifetimes lints, for the lifetime
// parameters of functions and impls (only where denied). A lifetime is
// counted by its tokens over the whole item (signature, where clauses,
// body, impl items): an upper bound of its uses, since nested items and
// macro arguments only add tokens. So "never used" (no other token) and
// "only used once" are reported only when certain. An item that invokes a
// macro std does not define (whose expansion could use the lifetime), or
// carries a `cfg` attribute, is not judged.
//
// A single use is linted, as rustc does, only in a parameter's type
// (`&'a T`, `&'a mut self`, `Foo<'a>`) or in an impl's header; not in the
// return type, bounds, or inside `dyn`/`impl` types and fn sugar, where
// eliding it would mean something else.

func (ck *checker) lifetimeLints(toks []syntax.Token) {
	match := matchDelims(toks)
	var spans []lintSpan
	built := false
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if isMacroBang(toks, i) {
			// Skip the macro's token tree (definitions and invocations).
			if j := i + 2; j < len(toks) && match[j] > 0 {
				i = match[j]
			} else if j := i + 3; j < len(toks) && match[j] > 0 {
				i = match[j]
			}
			continue
		}
		if t.Kind != syntax.Ident || t.Raw {
			continue
		}
		var gen int // index of the generics' `<`
		isFn := false
		switch {
		case t.Text == "fn" && i+2 < len(toks) && toks[i+1].Kind == syntax.Ident && toks[i+2].Is("<"):
			gen, isFn = i+2, true
		case t.Text == "impl" && i+1 < len(toks) && toks[i+1].Is("<") && (i == 0 || !toks[i-1].Is("&") && !toks[i-1].Is("(")):
			gen = i + 1
		default:
			continue
		}
		gEnd := angleEnd(toks, gen)
		if gEnd < 0 {
			continue
		}
		decls := declaredLifetimes(toks, gen, gEnd)
		if len(decls) == 0 {
			continue
		}
		end := itemEnd(toks, match, gEnd+1)
		if end < 0 || itemHasCfg(toks, match, i) || ck.callsUserMacro(toks, gEnd+1, end) {
			continue
		}
		if !built {
			spans, built = lintSpans(toks, match), true
		}
		for _, d := range decls {
			name := toks[d].Text
			var uses []int
			for k := gen + 1; k <= end; k++ {
				if k != d && toks[k].Kind == syntax.Lifetime && toks[k].Text == name {
					uses = append(uses, k)
				}
			}
			switch {
			case len(uses) == 0:
				if tokenLintDenied(spans, d, []string{"unused_lifetimes"}) {
					ck.errorf(toks[d].Pos, "", "lifetime parameter `%s` never used", name)
				}
			case len(uses) == 1 && !toks[d+1].Is(":") && elidableUse(toks, match, uses[0], gEnd, isFn):
				// (a lifetime declared with bounds, `'b: 'a`, is not linted)
				if tokenLintDenied(spans, d, []string{"single_use_lifetimes"}) {
					ck.errorf(toks[d].Pos, "", "lifetime parameter `%s` only used once", name)
				}
			}
		}
	}
}

// angleEnd returns the index of the `>` closing the generics opened at
// toks[lt] (-1 when unbalanced or `>>` closes it together with another).
func angleEnd(toks []syntax.Token, lt int) int {
	depth := 0
	for k := lt; k < len(toks); k++ {
		switch {
		case toks[k].Is("<"):
			depth++
		case toks[k].Is(">"):
			depth--
			if depth == 0 {
				return k
			}
		case toks[k].Is(">>"):
			depth -= 2
			if depth <= 0 {
				return -1
			}
		case toks[k].Is("{") || toks[k].Is(";") || toks[k].Is("("):
			if depth == 1 && toks[k].Is("(") {
				continue // `Fn(..)` sugar in a bound
			}
			if !toks[k].Is("(") {
				return -1
			}
		}
	}
	return -1
}

// declaredLifetimes returns the indices of the lifetimes the generics
// toks[lt..gt] declare (at depth 1, after `<` or `,`).
func declaredLifetimes(toks []syntax.Token, lt, gt int) []int {
	var out []int
	depth := 0
	for k := lt; k < gt; k++ {
		switch {
		case toks[k].Is("<"):
			depth++
		case toks[k].Is(">"):
			depth--
		case toks[k].Kind == syntax.Lifetime && depth == 1 && (toks[k-1].Is("<") || toks[k-1].Is(",")) &&
			toks[k].Text != "'_" && toks[k].Text != "'static":
			out = append(out, k)
		}
	}
	return out
}

// itemEnd returns the last token of the fn or impl whose generics end
// before s: its body's `}` or its `;` (-1 when not found).
func itemEnd(toks []syntax.Token, match []int, s int) int {
	for k := s; k < len(toks); k++ {
		switch {
		case toks[k].Is("{"):
			return match[k]
		case toks[k].Is("(") || toks[k].Is("["):
			if match[k] == 0 {
				return -1
			}
			k = match[k]
		case toks[k].Is(";"):
			return k
		case toks[k].Is("}"):
			return -1
		}
	}
	return -1
}

// itemHasCfg reports whether the attributes right before the item whose
// keyword is toks[i] (after visibility and qualifiers) include a `cfg`.
func itemHasCfg(toks []syntax.Token, match []int, i int) bool {
	k := i - 1
	for k >= 0 && (toks[k].Kind == syntax.Ident && (toks[k].Text == "pub" || toks[k].Text == "const" || toks[k].Text == "async" ||
		toks[k].Text == "unsafe" || toks[k].Text == "extern" || toks[k].Text == "default" || toks[k].Text == "safe") || toks[k].Kind == syntax.Str) {
		k--
	}
	if k >= 0 && toks[k].Is(")") { // pub(crate)
		for k >= 0 && !toks[k].Is("pub") {
			k--
		}
		k--
	}
	for k >= 0 && toks[k].Is("]") {
		open := -1
		for j := k; j >= 0; j-- {
			if toks[j].Is("[") && match[j] == k {
				open = j
				break
			}
		}
		if open < 1 || !toks[open-1].Is("#") {
			return false
		}
		if open+1 < k && (toks[open+1].Text == "cfg" || toks[open+1].Text == "cfg_attr") {
			return true
		}
		k = open - 2
	}
	return false
}

// callsUserMacro reports whether toks[s..e] invoke a macro std does not
// define.
func (ck *checker) callsUserMacro(toks []syntax.Token, s, e int) bool {
	for k := s; k < e; k++ {
		if isMacroBang(toks, k) && ck.in.g.std.Root.Macros[toks[k].Text] == nil {
			return true
		}
	}
	return false
}

// elidableUse reports whether the single use toks[u] of a lifetime is one
// rustc lints: right after `&`, `<` or `,`, inside a fn's parameter list
// (not after `dyn`, `impl`, `Fn`-sugar or `fn`/`for` in that parameter) or
// an impl header before `where` and the body. A use in the bounds of the
// generic parameters (`I: Into<In<'h>>`) cannot be elided.
func elidableUse(toks []syntax.Token, match []int, u, gEnd int, isFn bool) bool {
	if u <= gEnd {
		return false
	}
	if p := toks[u-1]; !p.Is("&") && !p.Is("<") && !p.Is(",") {
		return false
	}
	start := gEnd + 1
	if isFn {
		if !toks[start].Is("(") || match[start] < u {
			return false
		}
		// The parameter holding the use: back to the previous top-level `,`.
		for k := u - 1; k > start; k-- {
			if t := toks[k]; t.Is(",") && depthIn(toks, match, start, k) == 0 {
				start = k
				break
			}
		}
	} else {
		for k := start; k < u; k++ {
			if toks[k].Is("where") || toks[k].Is("{") {
				return false
			}
		}
	}
	for k := start; k < u; k++ {
		t := toks[k]
		if t.Kind != syntax.Ident {
			continue
		}
		switch t.Text {
		case "dyn", "impl", "Fn", "FnMut", "FnOnce", "fn":
			return false
		case "for": // a `for<..>` binder, not the `for` of `impl Tr for T`
			if toks[k+1].Is("<") {
				return false
			}
		}
	}
	return true
}

// depthIn returns the nesting depth of toks[k] inside the group opened at
// toks[open] (0 directly inside it), counting (), [], {} and <>.
func depthIn(toks []syntax.Token, match []int, open, k int) int {
	depth := 0
	for j := open + 1; j < k; j++ {
		switch {
		case isOpen(toks[j]) || toks[j].Is("<"):
			depth++
		case toks[j].Is(")") || toks[j].Is("]") || toks[j].Is("}") || toks[j].Is(">"):
			depth--
		case toks[j].Is(">>"):
			depth -= 2
		}
	}
	return depth
}
