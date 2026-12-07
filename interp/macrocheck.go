package interp

import (
	"reflect"

	"github.com/TechDufus/go-rust/syntax"
)

// fragSpecs are the fragment specifiers of macro_rules! matchers.
var fragSpecs = map[string]bool{
	"block": true, "expr": true, "expr_2021": true, "guard": true, "ident": true, "item": true,
	"lifetime": true, "literal": true, "meta": true, "pat": true, "pat_param": true,
	"path": true, "stmt": true, "tt": true, "ty": true, "vis": true,
}

// macroMatchers checks the matchers of the macro_rules! definitions of f
// (those cfg keeps): empty macro_rules, fragment specifiers, duplicate
// bindings, repetition operators, transcriber syntax, FOLLOW sets, and
// meta_variable_misuse (when denied). A definition with an error is invalid:
// as in rustc, its invocations are not expanded.
func (ck *checker) macroMatchers(f *syntax.File) {
	attrType := reflect.TypeOf([]syntax.Attr(nil))
	visitSyntax(f, func(n any) bool {
		v := reflect.ValueOf(n)
		for v.Kind() == reflect.Pointer {
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return true
		}
		if fv := v.FieldByName("Attrs"); fv.IsValid() && fv.Type() == attrType && !ck.in.cfgAttrs(fv.Interface().([]syntax.Attr)) {
			return false
		}
		m, ok := n.(*syntax.MacroRulesItem)
		if !ok {
			return true
		}
		before := len(ck.errs)
		if len(m.Rules) == 0 {
			ck.errorf(m.Pos, "", "macros must contain at least one rule")
		}
		misuse := ck.lintDenied("meta_variable_misuse", m.Attrs)
		for _, r := range m.Rules {
			ck.matcherFrags(r.Matcher)
			ck.matcherRepOps(r.Matcher)
			ck.matcherDuplicates(r.Matcher)
			ck.matcherFollow(r.Matcher)
			ck.transcriberSyntax(r.Body)
			if misuse {
				ck.checkMetaVarMisuse(r.Matcher, r.Body, nil)
			}
		}
		if len(ck.errs) > before {
			if ck.in.g.invalidMacros == nil {
				ck.in.g.invalidMacros = map[*syntax.MacroRulesItem]bool{}
			}
			ck.in.g.invalidMacros[m] = true
		}
		return false
	})
}

// matcherFrags reports each metavariable of a macro_rules! matcher whose
// fragment specifier is missing (`$x`) or not one rustc knows (`$x:t_ty`,
// `$x:id`), at the `$`, when the macro is defined (also when it is never used).
func (ck *checker) matcherFrags(toks []syntax.Token) {
	for i := 0; i < len(toks); i++ {
		if !toks[i].Is("$") {
			continue
		}
		if i+1 >= len(toks) {
			break
		}
		if toks[i+1].Is("$") {
			i++
			continue
		}
		if toks[i+1].Kind != syntax.Ident {
			continue
		}
		// `$ident` in a matcher must be followed by `:ident`.
		if i+2 >= len(toks) || !toks[i+2].Is(":") || i+3 >= len(toks) || toks[i+3].Kind != syntax.Ident {
			ck.errorf(toks[i].Pos, "", "missing fragment specifier")
			i++
			continue
		}
		spec := toks[i+3]
		if spec.Raw || !fragSpecs[spec.Text] {
			name := spec.Text
			if spec.Raw {
				name = "r#" + name
			}
			ck.errorf(toks[i].Pos, "", "invalid fragment specifier `%s`", name)
		}
		i += 3
	}
}

// matcherDuplicates reports duplicate metavariable bindings (`$a:ident, $a:ty`)
// within the same rule's matcher.
func (ck *checker) matcherDuplicates(toks []syntax.Token) {
	seen := map[string]bool{}
	for i := 0; i+3 < len(toks); i++ {
		if !toks[i].Is("$") || toks[i+1].Kind != syntax.Ident || !toks[i+2].Is(":") || toks[i+3].Kind != syntax.Ident {
			continue
		}
		name := toks[i+1].Text
		if seen[name] {
			ck.errorf(toks[i].Pos, "", "duplicate matcher binding")
		} else {
			seen[name] = true
		}
		i += 3
	}
}

// matcherRepOps reports malformed repetition operators in a matcher
// (`$(...)` not followed by `*`, `+`, `?`, or `<sep>*` / `<sep>+`).
func (ck *checker) matcherRepOps(toks []syntax.Token) {
	for i := 0; i+1 < len(toks); i++ {
		if !toks[i].Is("$") {
			continue
		}
		if toks[i+1].Is("$") {
			i++
			continue
		}
		if !toks[i+1].Is("(") {
			continue
		}
		end := groupEnd(toks, i+1)
		if end <= i+1 {
			continue
		}
		ck.matcherRepOps(toks[i+2 : end])
		// Check what follows `)`.
		next := end + 1
		if next >= len(toks) {
			ck.errorf(toks[end].Pos, "", "expected one of: `*`, `+`, or `?`")
			i = end
			continue
		}
		t := toks[next]
		if t.Is("*") || t.Is("+") || t.Is("?") {
			i = next
			continue
		}
		// Optional separator (cannot be a closing delimiter) followed by `*` or `+`.
		if !t.Is(")") && !t.Is("]") && !t.Is("}") && next+1 < len(toks) && (toks[next+1].Is("*") || toks[next+1].Is("+")) {
			i = next + 1
			continue
		}
		ck.errorf(t.Pos, "", "expected one of: `*`, `+`, or `?`")
		i = end
	}
}

// transcriberSyntax reports `$[...]` in a macro transcriber (only `$(...)`
// and `${...}` are valid after `$`).
func (ck *checker) transcriberSyntax(body []syntax.Token) {
	for i := 0; i+1 < len(body); i++ {
		if body[i].Is("$") {
			if body[i+1].Is("$") {
				i++
				continue
			}
			if body[i+1].Is("[") {
				ck.errorf(body[i+1].Pos, "", "expected `(` or `{`, found `[`")
			}
		}
	}
}

// checkMetaVarMisuse implements rustc's allow-by-default `meta_variable_misuse`
// lint for a macro_rules! rule (only called when denied). outerBinds holds
// metavariables bound by an enclosing macro_rules! definition when checking a
// nested macro_rules!.
func (ck *checker) checkMetaVarMisuse(matcher, body []syntax.Token, outerBinds map[string][]byte) {
	// Collect each matcher binding's repetition operator stack.
	binds := map[string][]byte{}
	for k, v := range outerBinds {
		binds[k] = v
	}
	var collectMatcher func(nodes []*mnode, stack []byte)
	collectMatcher = func(nodes []*mnode, stack []byte) {
		for _, n := range nodes {
			switch n.kind {
			case mFrag:
				cp := append([]byte(nil), stack...)
				binds[n.name] = cp
			case mGroup:
				collectMatcher(n.sub, stack)
			case mRep:
				collectMatcher(n.sub, append(stack[:len(stack):len(stack)], n.op))
			}
		}
	}
	collectMatcher(parseMatcher(matcher), nil)

	// Walk transcriber tokens tracking current repetition operator stack.
	var walkBody func(toks []syntax.Token, stack []byte)
	walkBody = func(toks []syntax.Token, stack []byte) {
		for i := 0; i < len(toks); i++ {
			// Skip / separately check nested `macro_rules! name { ... }`.
			if toks[i].Is("macro_rules") && i+1 < len(toks) && toks[i+1].Is("!") {
				j := i + 2
				// Name can be an ident or `$ident`.
				if j < len(toks) && toks[j].Is("$") && j+1 < len(toks) {
					j += 2
				} else if j < len(toks) && toks[j].Kind == syntax.Ident {
					j++
				}
				if j < len(toks) && (toks[j].Is("{") || toks[j].Is("(") || toks[j].Is("[")) {
					end := groupEnd(toks, j)
					if end > j {
						ck.checkNestedMacroRules(toks[j+1:end], binds)
						i = end
						continue
					}
				}
			}
			if !toks[i].Is("$") || i+1 >= len(toks) {
				continue
			}
			if toks[i+1].Is("$") {
				i++
				continue
			}
			// Repetition `$( ... ) sep? op`
			if toks[i+1].Is("(") {
				end := groupEnd(toks, i+1)
				if end > i+1 {
					op := byte(0)
					next := end + 1
					if next < len(toks) && (toks[next].Is("*") || toks[next].Is("+") || toks[next].Is("?")) {
						op = toks[next].Text[0]
						next++
					} else if next+1 < len(toks) && (toks[next+1].Is("*") || toks[next+1].Is("+") || toks[next+1].Is("?")) {
						op = toks[next+1].Text[0]
						next += 2
					}
					if op != 0 {
						walkBody(toks[i+2:end], append(stack[:len(stack):len(stack)], op))
						i = next - 1
						continue
					}
				}
				continue
			}
			// Metavariable expression `${...}`
			if toks[i+1].Is("{") {
				end := groupEnd(toks, i+1)
				if end > i+1 {
					i = end
				}
				continue
			}
			// Metavariable `$ident`
			if toks[i+1].Kind == syntax.Ident {
				name := toks[i+1].Text
				if name == "crate" {
					i++
					continue
				}
				// Skip `$x:frag` if it's a nested matcher fragment.
				if i+2 < len(toks) && toks[i+2].Is(":") {
					i += 2
					continue
				}
				mStack, ok := binds[name]
				if !ok {
					ck.errorf(toks[i].Pos, "", "unknown macro variable `%s`", name)
				} else if outerBinds == nil {
					if len(stack) < len(mStack) {
						ck.errorf(toks[i].Pos, "", "variable `%s` is still repeating at this depth", name)
					} else {
						for k := range mStack {
							if stack[k] != mStack[k] {
								ck.errorf(toks[i].Pos, "", "meta-variable repeats with different Kleene operator")
								break
							}
						}
					}
				}
				i++
			}
		}
	}
	walkBody(body, nil)
}

// checkNestedMacroRules checks rules inside a `macro_rules! inner { ... }`
// written inside an outer macro's transcriber when meta_variable_misuse is denied.
func (ck *checker) checkNestedMacroRules(toks []syntax.Token, outerBinds map[string][]byte) {
	i := 0
	for i < len(toks) {
		if !isOpenDelim(toks[i]) {
			i++
			continue
		}
		mEnd := groupEnd(toks, i)
		if mEnd <= i {
			break
		}
		matcher := toks[i+1 : mEnd]
		ck.matcherDuplicates(matcher)
		j := mEnd + 1
		if j < len(toks) && toks[j].Is("=>") {
			j++
		}
		if j < len(toks) && isOpenDelim(toks[j]) {
			bEnd := groupEnd(toks, j)
			if bEnd > j {
				ck.checkMetaVarMisuse(matcher, toks[j+1:bEnd], outerBinds)
				i = bEnd + 1
				if i < len(toks) && toks[i].Is(";") {
					i++
				}
				continue
			}
		}
		i = mEnd + 1
	}
}

// follower is what may come right after a matcher fragment: a token, a
// fragment, or the end of the enclosing delimited group or matcher.
type follower struct {
	tok  *syntax.Token
	frag *mnode
}

// matcherFollow reports the fragments of a macro_rules! matcher followed by
// a token or fragment their FOLLOW set does not allow (`$e:expr +`,
// `$t:ty <`, `$a:expr $($b:tt)*`), at the follower.
func (ck *checker) matcherFollow(toks []syntax.Token) {
	seen := map[syntax.Pos]bool{}
	ck.checkFollow(parseMatcher(toks), nil, seen)
}

// firstOf returns the followers that can start nodes[i:], continuing with
// after when nodes[i:] can be empty.
func firstOf(nodes []*mnode, i int, after []follower) []follower {
	if i >= len(nodes) {
		return after
	}
	n := nodes[i]
	switch n.kind {
	case mFrag:
		return []follower{{frag: n}}
	case mRep:
		fs := firstOf(n.sub, 0, nil)
		if n.op != '+' || len(n.sub) == 0 {
			fs = append(fs, firstOf(nodes, i+1, after)...)
		}
		return fs
	}
	return []follower{{tok: &n.tok}}
}

func (ck *checker) checkFollow(nodes []*mnode, after []follower, seen map[syntax.Pos]bool) {
	for i, n := range nodes {
		switch n.kind {
		case mFrag:
			for _, f := range firstOf(nodes, i+1, after) {
				if ck.followAllowed(n.frag, f) {
					continue
				}
				pos, what := syntax.Pos{}, ""
				if f.tok != nil {
					pos, what = f.tok.Pos, f.tok.Text
				} else {
					pos, what = f.frag.tok.Pos, "$"+f.frag.name+":"+f.frag.frag
				}
				if !seen[pos] {
					seen[pos] = true
					ck.errorf(pos, "", "`$%s:%s` is followed by `%s`, which is not allowed for `%s` fragments", n.name, n.frag, what, n.frag)
				}
			}
		case mGroup:
			ck.checkFollow(n.sub, nil, seen) // the closing delimiter follows anything
		case mRep:
			// As in rustc, the body's own first tokens are not checked as
			// following its last fragment; the separator and what comes
			// after the repetition are.
			inner := firstOf(nodes, i+1, after)
			if n.sep != nil {
				inner = append([]follower{{tok: n.sep}}, inner...)
			}
			ck.checkFollow(n.sub, inner, seen)
		}
	}
}

// followAllowed reports whether f may follow a fragment of kind frag (the
// end of a group or matcher, a nil follower, always may).
func (ck *checker) followAllowed(frag string, f follower) bool {
	if f.tok == nil && f.frag == nil {
		return true
	}
	tok := func(set ...string) bool {
		if f.tok == nil {
			return false
		}
		for _, s := range set {
			if f.tok.Text == s && !(f.tok.Kind == syntax.Ident && f.tok.Raw) {
				return true
			}
		}
		return false
	}
	switch frag {
	case "expr", "expr_2021", "stmt":
		return tok("=>", ",", ";")
	case "pat", "pat_param":
		if tok("=>", ",", "=", "if", "in") {
			return true
		}
		return tok("|") && (frag == "pat_param" || ck.in.g.edition < syntax.Edition2021)
	case "path", "ty":
		if f.frag != nil {
			return f.frag.frag == "block"
		}
		return tok("{", "[", ",", "=>", ":", "=", ">", ">>", ";", "|", "as", "where")
	}
	return true
}
