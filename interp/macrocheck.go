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
// (those cfg keeps): fragment specifiers and FOLLOW sets. A definition with
// an error is invalid: as in rustc, its invocations are not expanded.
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
		for _, r := range m.Rules {
			ck.matcherFrags(r.Matcher)
			ck.matcherFollow(r.Matcher)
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
// fragment specifier is not one rustc knows (`$x:t_ty`, `$x:id`), at the
// `$`, when the macro is defined (also when it is never used).
func (ck *checker) matcherFrags(toks []syntax.Token) {
	for i := 0; i+3 < len(toks); i++ {
		if !toks[i].Is("$") || toks[i+1].Kind != syntax.Ident || !toks[i+2].Is(":") || toks[i+3].Kind != syntax.Ident {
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
