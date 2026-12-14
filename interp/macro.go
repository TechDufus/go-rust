package interp

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// MacroDef is a macro_rules! definition, a builtin macro, or an import of one.
type MacroDef struct {
	Name      string
	rules     []*macroRule
	mod       *Module
	builtin   string
	procMacro *ProcMacroSpec

	importPath []string
	importFrom *Module
	resolving  bool

	// Block-local definitions: the macro's identifiers see the bindings of
	// defFr that existed when the definition was reached (defN of them).
	item  *syntax.MacroRulesItem
	defFr *Frame
	defN  int
}

type mnodeKind uint8

const (
	mTok mnodeKind = iota
	mFrag
	mRep
	mGroup
)

type mnode struct {
	kind  mnodeKind
	tok   syntax.Token
	name  string
	frag  string
	sub   []*mnode
	sep   *syntax.Token
	op    byte
	open  string
	close string
}

type macroRule struct {
	matcher []*mnode
	body    []syntax.Token
}

// mmatch is a macro variable binding: a leaf token sequence or a sequence
// of repetitions.
type mmatch struct {
	toks  []syntax.Token
	seq   []*mmatch
	isSeq bool
	frag  string
}

func (in *Interp) newMacroDef(name string, rules []syntax.MacroRule, m *Module) *MacroDef {
	md := &MacroDef{Name: name, mod: m}
	for _, r := range rules {
		matcher := parseMatcher(r.Matcher)
		if emptyRep(matcher) {
			pos := syntax.Pos{}
			if len(r.Matcher) > 0 {
				pos = r.Matcher[0].Pos
			}
			fail(pos, "repetition matches empty token tree")
		}
		md.rules = append(md.rules, &macroRule{matcher: matcher, body: r.Body})
	}
	return md
}

// emptyRep reports whether a matcher holds a separator-less repetition
// whose contents can match no tokens, which rustc rejects (matching it
// would never terminate).
func emptyRep(nodes []*mnode) bool {
	for _, n := range nodes {
		switch n.kind {
		case mRep:
			if n.sep == nil && canMatchEmpty(n.sub) || emptyRep(n.sub) {
				return true
			}
		case mGroup:
			if emptyRep(n.sub) {
				return true
			}
		}
	}
	return false
}

// canMatchEmpty reports whether every node of a matcher sequence may match
// zero tokens (`$(..)*`, `$(..)?`, `$v:vis`, or an empty sequence).
func canMatchEmpty(nodes []*mnode) bool {
	for _, n := range nodes {
		switch {
		case n.kind == mRep && (n.op == '*' || n.op == '?' || canMatchEmpty(n.sub)):
		case n.kind == mFrag && n.frag == "vis":
		default:
			return false
		}
	}
	return true
}

func closeOf(open string) string {
	switch open {
	case "(":
		return ")"
	case "[":
		return "]"
	case "{":
		return "}"
	}
	return ""
}

// groupEnd returns the index of the delimiter closing toks[i].
func groupEnd(toks []syntax.Token, i int) int {
	depth := 0
	for j := i; j < len(toks); j++ {
		t := toks[j]
		if t.Kind != syntax.Punct {
			continue
		}
		switch t.Text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return len(toks) - 1
}

func isOpenDelim(t syntax.Token) bool {
	return t.Kind == syntax.Punct && (t.Text == "(" || t.Text == "[" || t.Text == "{")
}

func parseMatcher(toks []syntax.Token) []*mnode {
	var nodes []*mnode
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if isDocComment(toks[i:]) {
			// rustc ignores doc comments in matchers (rust-lang/rust#95267).
			i += 5
			continue
		}
		if t.Is("$") && i+1 < len(toks) {
			n := toks[i+1]
			if n.Kind == syntax.Ident && i+3 < len(toks) && toks[i+2].Is(":") {
				nodes = append(nodes, &mnode{kind: mFrag, tok: t, name: n.Text, frag: toks[i+3].Text})
				i += 3
				continue
			}
			if n.Is("(") {
				end := groupEnd(toks, i+1)
				rep := &mnode{kind: mRep, sub: parseMatcher(toks[i+2 : end])}
				j := end + 1
				if j < len(toks) && (toks[j].Is("*") || toks[j].Is("+") || toks[j].Is("?")) {
					rep.op = toks[j].Text[0]
					i = j
				} else if j+1 < len(toks) {
					sep := toks[j]
					rep.sep = &sep
					rep.op = toks[j+1].Text[0]
					i = j + 1
				}
				nodes = append(nodes, rep)
				continue
			}
		}
		if isOpenDelim(t) {
			end := groupEnd(toks, i)
			nodes = append(nodes, &mnode{kind: mGroup, tok: t, open: t.Text, close: closeOf(t.Text), sub: parseMatcher(toks[i+1 : end])})
			i = end
			continue
		}
		nodes = append(nodes, &mnode{kind: mTok, tok: t})
	}
	return nodes
}

// isDocComment reports whether toks starts with the `#[doc = "..."]`
// tokens the lexer makes of a doc comment (all at the comment's position).
func isDocComment(toks []syntax.Token) bool {
	if len(toks) < 6 || !toks[0].Is("#") || !toks[1].Is("[") || !toks[2].Is("doc") || !toks[3].Is("=") || toks[4].Kind != syntax.Str || !toks[5].Is("]") {
		return false
	}
	for _, t := range toks[1:6] {
		if t.Pos != toks[0].Pos {
			return false
		}
	}
	return true
}

type macroMatcher struct {
	in   *Interp
	file string
	// patParam: `pat` fragments do not take top-level or-patterns, as in a
	// macro defined by a crate of edition 2015 or 2018.
	patParam bool
	gates    []syntax.Gate
}

// matchNodes matches nodes against toks[pos:end] and returns the new
// position, or -1 when the match fails.
func (mm *macroMatcher) matchNodes(nodes []*mnode, toks []syntax.Token, pos, end int, binds map[string]*mmatch) int {
	for _, n := range nodes {
		switch n.kind {
		case mTok:
			if pos >= end || !tokEq(toks[pos], n.tok) {
				return -1
			}
			pos++
		case mGroup:
			if pos >= end || !toks[pos].Is(n.open) {
				return -1
			}
			ge := groupEnd(toks, pos)
			if mm.matchNodes(n.sub, toks, pos+1, ge, binds) != ge {
				return -1
			}
			pos = ge + 1
		case mFrag:
			np, m := mm.matchFrag(n.frag, toks, pos, end)
			if np < 0 {
				return -1
			}
			m.frag = n.frag
			binds[n.name] = m
			pos = np
		case mRep:
			var iters []map[string]*mmatch
			for {
				if n.op == '?' && len(iters) == 1 {
					break
				}
				start := pos
				if len(iters) > 0 && n.sep != nil {
					if pos >= end || !tokEq(toks[pos], *n.sep) {
						break
					}
					start = pos + 1
				}
				ib := map[string]*mmatch{}
				np := mm.matchNodes(n.sub, toks, start, end, ib)
				if np < 0 || (np == start && len(n.sub) > 0) {
					break
				}
				iters = append(iters, ib)
				pos = np
			}
			if n.op == '+' && len(iters) == 0 {
				return -1
			}
			for _, name := range fragNames(n.sub) {
				seq := &mmatch{isSeq: true}
				for _, ib := range iters {
					seq.seq = append(seq.seq, ib[name])
				}
				binds[name] = seq
			}
		}
	}
	return pos
}

func fragNames(nodes []*mnode) []string {
	var names []string
	for _, n := range nodes {
		switch n.kind {
		case mFrag:
			names = append(names, n.name)
		case mRep, mGroup:
			names = append(names, fragNames(n.sub)...)
		}
	}
	return names
}

func tokEq(a, b syntax.Token) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case syntax.Ident:
		return a.Text == b.Text && a.Raw == b.Raw
	case syntax.Punct, syntax.Lifetime:
		return a.Text == b.Text
	}
	return a.Text == b.Text && a.Suffix == b.Suffix
}

func (mm *macroMatcher) matchFrag(kind string, toks []syntax.Token, pos, end int) (int, *mmatch) {
	if pos >= end && kind != "vis" {
		return -1, nil
	}
	switch kind {
	case "ident":
		t := toks[pos]
		if t.Kind == syntax.Ident && !t.Is("_") {
			return pos + 1, &mmatch{toks: toks[pos : pos+1]}
		}
		if t.Kind == syntax.Interp {
			if pe, ok := t.Node.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 {
				return pos + 1, &mmatch{toks: t.Orig}
			}
		}
		return -1, nil
	case "lifetime":
		if toks[pos].Kind == syntax.Lifetime {
			return pos + 1, &mmatch{toks: toks[pos : pos+1]}
		}
		return -1, nil
	case "tt":
		if isOpenDelim(toks[pos]) {
			ge := groupEnd(toks, pos)
			return ge + 1, &mmatch{toks: toks[pos : ge+1]}
		}
		if t := toks[pos]; t.Kind == syntax.Punct && (t.Text == ")" || t.Text == "]" || t.Text == "}") {
			return -1, nil
		}
		return pos + 1, &mmatch{toks: toks[pos : pos+1]}
	case "literal":
		t := toks[pos]
		if t.IsLiteral() || t.Is("true") || t.Is("false") {
			return pos + 1, &mmatch{toks: toks[pos : pos+1]}
		}
		if t.Is("-") && pos+1 < end && toks[pos+1].IsLiteral() {
			return pos + 2, &mmatch{toks: toks[pos : pos+2]}
		}
		if t.Kind == syntax.Interp {
			if _, ok := t.Node.(*syntax.LitExpr); ok {
				return pos + 1, &mmatch{toks: toks[pos : pos+1]}
			}
		}
		return -1, nil
	case "vis":
		if pos < end && (toks[pos].Is("pub") || (toks[pos].Is("crate") && !(pos+1 < end && toks[pos+1].Is("::")))) {
			p := syntax.NewParser(mm.file, toks[pos:end])
			if _, err := p.ParseFragment("vis"); err != nil {
				return -1, nil
			}
			n := p.Consumed()
			return pos + n, &mmatch{toks: toks[pos : pos+n]}
		}
		return pos, &mmatch{}
	case "meta":
		p := syntax.NewParser(mm.file, toks[pos:end])
		if _, err := p.ParseFragment("meta"); err != nil {
			return -1, nil
		}
		n := p.Consumed()
		return pos + n, &mmatch{toks: toks[pos : pos+n]}
	case "block":
		if !toks[pos].Is("{") && toks[pos].Kind != syntax.Interp {
			return -1, nil
		}
	case "item", "expr", "expr_2021", "ty", "pat", "pat_param", "path", "stmt":
	default:
		return -1, nil
	}
	if kind == "expr" || kind == "expr_2021" {
		// An expression cannot start with these.
		if t := toks[pos]; t.Is("=>") || t.Is(",") || t.Is(";") {
			return -1, nil
		}
	}
	p := syntax.NewParser(mm.file, toks[pos:end])
	fk := kind
	if kind == "pat" && mm.patParam {
		fk = "pat_param"
	}
	node, err := p.ParseFragment(fk)
	if err != nil {
		return -1, nil
	}
	if len(p.Gates()) > 0 {
		mm.gates = append(mm.gates, p.Gates()...)
	}
	n := p.Consumed()
	if n == 0 {
		return -1, nil
	}
	orig := toks[pos : pos+n]
	it := syntax.Token{Kind: syntax.Interp, Node: node, Orig: orig, FragKind: kind, Pos: orig[0].Pos}
	return pos + n, &mmatch{toks: []syntax.Token{it}}
}

// expandUser expands a macro_rules! invocation into tokens.
func (in *Interp) expandUser(md *MacroDef, mac *syntax.MacroCall) []syntax.Token {
	if md.procMacro != nil {
		out := in.invokeProcMacro(md.procMacro, "", tokensToSource(mac.Tokens))
		toks, err := syntax.Lex(in.g.file, out, in.g.edition)
		if err != nil {
			failNoCode(mac.Pos, "proc-macro `%s!` produced invalid tokens: %v", md.Name, err)
		}
		if len(toks) > 0 && toks[len(toks)-1].Kind == syntax.EOF {
			toks = toks[:len(toks)-1]
		}
		return toks
	}
	if md.item != nil && in.g.invalidMacros[md.item] {
		panic(&CompileError{Pos: mac.Path.Pos, Msg: "invocation of an invalid macro", Opaque: true})
	}
	mm := &macroMatcher{in: in, file: in.g.file}
	mm.patParam = md.mod != nil && md.mod.Crate == in.g.main && in.g.edition < syntax.Edition2021
	toks := mac.Tokens
	for attempt := 0; attempt < 2; attempt++ {
		for rIdx, r := range md.rules {
			mm.gates = nil
			binds := map[string]*mmatch{}
			if mm.matchNodes(r.matcher, toks, 0, len(toks), binds) == len(toks) {
				if md.item != nil {
					if in.g.usedMacroRules == nil {
						in.g.usedMacroRules = map[*syntax.MacroRulesItem]map[int]bool{}
					}
					if in.g.usedMacroRules[md.item] == nil {
						in.g.usedMacroRules[md.item] = map[int]bool{}
					}
					in.g.usedMacroRules[md.item][rIdx] = true
				}
				if len(mm.gates) > 0 {
					in.g.macroGates = append(in.g.macroGates, mm.gates...)
				}
				depth := 1
				if segs := mac.Path.Segments; len(segs) > 0 {
					depth = in.g.markDepth[segs[0].Mark] + 1
				}
				limit := in.g.recursionLimit
				if limit <= 0 {
					limit = 128
				}
				if depth+in.g.eagerDepth > limit {
					panic(&CompileError{Pos: mac.Pos, Msg: fmt.Sprintf("recursion limit reached while expanding `%s!`", md.Name), NoCode: true, Fatal: true})
				}
				in.g.nextMark++
				if in.g.markDepth == nil {
					in.g.markDepth = map[uint32]int{}
				}
				in.g.markDepth[in.g.nextMark] = depth
				if md.item != nil {
					if in.g.markMacro == nil {
						in.g.markMacro = map[uint32]*MacroDef{}
					}
					in.g.markMacro[in.g.nextMark] = md
				}
				crateName := "main"
				if md.mod != nil && md.mod.Crate == in.g.std {
					crateName = "std"
				} else if md.mod != nil && md.mod.Crate != nil && md.mod.Crate.Name != "" {
					crateName = md.mod.Crate.Name
				}
				site := mac.Site
				if site.Line == 0 {
					site = mac.Pos
				}
				localInner := hasLocalInnerMacros(md.item)
				return in.sanitizeFnPtrPatInterps(in.transcribe(r.body, binds, in.g.nextMark, crateName, site, localInner))
			}
		}
		// `m!(<Vec<i32>>)` against `(<$t:ty>)`: the type ends inside `>>`.
		// Retry with compound `>` tokens broken up, as rustc's parser does.
		split, ok := splitAngleTokens(toks)
		if !ok {
			break
		}
		toks = split
	}
	fail(mac.Pos, "no rules expected this token in macro call `%s!`", md.Name)
	return nil
}

// composeMark is the mark of a token marked old that a new expansion
// (mark m) transcribes: it resolves like m, then like old.
func (in *Interp) composeMark(m, old uint32) uint32 {
	k := [2]uint32{m, old}
	if id, ok := in.g.markPairs[k]; ok {
		return id
	}
	if in.g.markPairs == nil {
		in.g.markPairs = map[[2]uint32]uint32{}
		in.g.markParent = map[uint32]uint32{}
	}
	in.g.nextMark++
	id := in.g.nextMark
	in.g.markPairs[k] = id
	in.g.markParent[id] = old
	if d, ok := in.g.markDepth[m]; ok {
		in.g.markDepth[id] = d
	}
	if md := in.g.markMacro[m]; md != nil {
		in.g.markMacro[id] = md
	}
	return id
}

// splitAngleTokens breaks `>>`, `>=` and `>>=` into single-char puncts.
func splitAngleTokens(toks []syntax.Token) ([]syntax.Token, bool) {
	var out []syntax.Token
	changed := false
	for _, t := range toks {
		if t.Kind == syntax.Punct && len(t.Text) > 1 && t.Text[0] == '>' {
			changed = true
			for i := range len(t.Text) {
				p := syntax.Token{Kind: syntax.Punct, Text: t.Text[i : i+1], Pos: t.Pos, Joint: true}
				p.Pos.Col += int32(i)
				if i == len(t.Text)-1 {
					p.Joint = t.Joint
				}
				out = append(out, p)
			}
			continue
		}
		out = append(out, t)
	}
	return out, changed
}

func hasLocalInnerMacros(it *syntax.MacroRulesItem) bool {
	if it == nil {
		return false
	}
	for _, a := range it.Attrs {
		if a.Path == "macro_export" {
			for _, tok := range a.Tokens {
				if tok.Kind == syntax.Ident && tok.Text == "local_inner_macros" {
					return true
				}
			}
		}
	}
	return false
}

func (in *Interp) transcribe(body []syntax.Token, binds map[string]*mmatch, mark uint32, crateName string, site syntax.Pos, localInner bool) []syntax.Token {
	var out []syntax.Token
	for i := 0; i < len(body); i++ {
		t := body[i]
		if t.Is("$") && i+1 < len(body) {
			n := body[i+1]
			if n.Kind == syntax.Ident {
				if n.Text == "crate" {
					out = append(out, syntax.Token{Kind: syntax.Ident, Text: "$crate:" + crateName, Pos: n.Pos, Joint: n.Joint})
					i++
					continue
				}
				if m, ok := binds[n.Text]; ok {
					if m.isSeq {
						failNoCode(n.Pos, "variable `%s` is still repeating at this depth", n.Text)
					}
					checkMetavarPlacement(out, body, i, n.Pos, m)
					toks := m.toks
					if len(toks) > 0 {
						cp := append([]syntax.Token(nil), toks...)
						cp[len(cp)-1].Joint = n.Joint
						for k := range cp {
							cp[k].Respace = true
						}
						out = append(out, cp...)
					}
					i++
					continue
				}
			}
			if n.Is("(") {
				end := groupEnd(body, i+1)
				inner := body[i+2 : end]
				j := end + 1
				var sep *syntax.Token
				if j < len(body) && !(body[j].Is("*") || body[j].Is("+") || body[j].Is("?")) {
					s := body[j]
					sep = &s
					j++
				}
				i = j
				count := -1
				for _, name := range transcribeVars(inner) {
					if m, ok := binds[name]; ok && m.isSeq {
						if count < 0 || len(m.seq) < count {
							count = len(m.seq)
						}
					}
				}
				if count < 0 {
					failNoCode(t.Pos, "attempted to repeat an expression containing no syntax variables matched as repeating at this depth")
				}
				for k := 0; k < count; k++ {
					if k > 0 && sep != nil {
						s := *sep
						s.Respace = true
						out = append(out, s)
					}
					sub := make(map[string]*mmatch, len(binds))
					for name, m := range binds {
						if m.isSeq && k < len(m.seq) {
							if m.seq[k] == nil {
								sub[name] = &mmatch{}
							} else {
								sub[name] = m.seq[k]
							}
						} else {
							sub[name] = m
						}
					}
					out = append(out, in.transcribe(inner, sub, mark, crateName, site, localInner)...)
				}
				continue
			}
		}
		if localInner && t.Kind == syntax.Ident && crateName != "" &&
			i+2 < len(body) && body[i+1].Is("!") &&
			(body[i+2].Is("(") || body[i+2].Is("[") || body[i+2].Is("{")) &&
			(len(out) == 0 || !out[len(out)-1].Is("::")) {
			out = append(out,
				syntax.Token{Kind: syntax.Ident, Text: "$crate:" + crateName, Pos: t.Pos},
				syntax.Token{Kind: syntax.Punct, Text: "::", Pos: t.Pos},
			)
		}
		if t.Kind == syntax.Ident || t.Kind == syntax.Lifetime {
			t.Mark = in.markFor(t.Mark, mark)
		} else if t.Kind == syntax.Interp && mark != 0 {
			// A fragment an outer expansion substituted into this macro's
			// body (a macro defined by a macro): its identifiers are part
			// of this expansion too.
			t = in.remarkInterp(t, mark)
		}
		// line!()/column!() in a macro body report the outermost invocation.
		t.Site = site
		if i == len(body)-1 || body[i+1].Is("$") {
			// Its source neighbour is a macro variable or a repetition
			// boundary, not what follows in the output.
			t.Respace = true
		}
		out = append(out, t)
	}
	return out
}

// markFor is the mark a token carrying old gets in expansion mark.
// checkMetavarPlacement rejects metavariables interpolated into syntactic
// positions where rustc forbids that fragment kind: `:expr` as an attribute
// path (`#[$e]`, `#[cfg_attr(pred, $e)]`), `:ty` as the trait of a qualified
// path (`<$t as $tr>::Item`), and `:path` with generic args as an attribute
// path (`#[$p]` where `$p` is `foo<T>`).
func checkMetavarPlacement(out, body []syntax.Token, i int, pos syntax.Pos, m *mmatch) {
	inAttrHead := len(out) >= 2 && out[len(out)-1].Is("[") &&
		(out[len(out)-2].Is("#") || len(out) >= 3 && out[len(out)-2].Is("!") && out[len(out)-3].Is("#"))
	switch m.frag {
	case "expr", "expr_2021":
		if inAttrHead || inCfgAttrItem(out) {
			failNoCode(pos, "expected identifier, found metavariable")
		}
	case "ty":
		if len(out) >= 1 && out[len(out)-1].Is("as") && i+3 < len(body) && body[i+2].Is(">") && body[i+3].Is("::") {
			failNoCode(pos, "expected identifier, found metavariable")
		}
	case "path":
		if inAttrHead && toksContainAngle(m.toks) {
			failNoCode(pos, "unexpected generic arguments in path")
		}
	}
}

func inCfgAttrItem(out []syntax.Token) bool {
	if len(out) < 5 || !out[len(out)-1].Is(",") {
		return false
	}
	// Walk backward to the enclosing `(` at depth 0.
	depth := 0
	for k := len(out) - 2; k >= 0; k-- {
		switch {
		case out[k].Is(")") || out[k].Is("]") || out[k].Is("}"):
			depth++
		case out[k].Is("("):
			if depth == 0 {
				return k >= 2 && out[k-1].Is("cfg_attr") && out[k-2].Is("[")
			}
			depth--
		case out[k].Is("[") || out[k].Is("{"):
			if depth == 0 {
				return false
			}
			depth--
		}
	}
	return false
}

func toksContainAngle(toks []syntax.Token) bool {
	for _, t := range toks {
		if t.Is("<") {
			return true
		}
		if t.Kind == syntax.Interp && toksContainAngle(t.Orig) {
			return true
		}
	}
	return false
}

func (in *Interp) markFor(old, mark uint32) uint32 {
	if old != 0 && mark != 0 {
		return in.composeMark(mark, old)
	}
	return mark
}

// remarkInterp re-marks an interpolated fragment's tokens for expansion
// mark and re-parses it.
func (in *Interp) remarkInterp(t syntax.Token, mark uint32) syntax.Token {
	orig := make([]syntax.Token, len(t.Orig))
	for i, o := range t.Orig {
		switch o.Kind {
		case syntax.Ident, syntax.Lifetime:
			o.Mark = in.markFor(o.Mark, mark)
		case syntax.Interp:
			o = in.remarkInterp(o, mark)
		}
		orig[i] = o
	}
	node, err := syntax.NewParser(in.g.file, orig).ParseFragment(t.FragKind)
	if err != nil {
		return t
	}
	t.Orig, t.Node = orig, node
	return t
}

func transcribeVars(toks []syntax.Token) []string {
	var names []string
	for i := 0; i+1 < len(toks); i++ {
		if toks[i].Is("$") && toks[i+1].Kind == syntax.Ident {
			names = append(names, toks[i+1].Text)
		}
	}
	return names
}

// ---------------------------------------------------------------------------
// Macro lookup and expansion entry points

func (in *Interp) findMacro(path *syntax.Path, m *Module) *MacroDef {
	segs := path.Segments
	name := segs[len(segs)-1].Name
	if len(segs) == 1 && !path.Global {
		for scope := m; scope != nil; scope = scope.Parent {
			if md, ok := scope.Macros[name]; ok {
				if r := in.resolveMacroDef(md); r != nil {
					return r
				}
			}
			for _, g := range scope.Globs {
				if gm, ok := in.resolveImport(g, nsType).(*Module); ok && gm != nil && gm != scope {
					if md, ok2 := gm.Macros[name]; ok2 {
						if r := in.resolveMacroDef(md); r != nil {
							return r
						}
					}
				}
			}
		}
		if md, ok := m.Crate.Root.Macros[name]; ok {
			if r := in.resolveMacroDef(md); r != nil {
				return r
			}
		}
		if md, ok := in.g.std.Root.Macros[name]; ok && !pathOnlyStdMacros[name] {
			return md
		}
		return nil
	}
	// Qualified: std::println!, $crate::foo!, crate::foo!, module::foo!
	first := segs[0].Name
	switch {
	case first == "std" || first == "core" || first == "alloc" || first == "$crate:std":
		return in.g.std.Root.Macros[name]
	case strings.HasPrefix(first, "$crate:"):
		if cm := in.crateForMarker(first); cm != nil {
			if len(segs) > 2 {
				subPath := &syntax.Path{Pos: path.Pos, Segments: segs[1 : len(segs)-1]}
				if mod, ok := in.resolvePathIn(subPath, nsType, cm, nil).(*Module); ok {
					if md, ok2 := mod.Macros[name]; ok2 {
						return in.resolveMacroDef(md)
					}
					if md, ok2 := mod.Crate.Root.Macros[name]; ok2 {
						return in.resolveMacroDef(md)
					}
				}
			}
			if md, ok := cm.Macros[name]; ok {
				return in.resolveMacroDef(md)
			}
		}
		return in.g.std.Root.Macros[name]
	case first == "$crate" || first == "crate":
		if len(segs) > 2 {
			subPath := &syntax.Path{Pos: path.Pos, Segments: segs[1 : len(segs)-1]}
			if mod, ok := in.resolvePathIn(subPath, nsType, m.Crate.Root, nil).(*Module); ok {
				if md, ok2 := mod.Macros[name]; ok2 {
					return in.resolveMacroDef(md)
				}
				if md, ok2 := mod.Crate.Root.Macros[name]; ok2 {
					return in.resolveMacroDef(md)
				}
			}
		}
		if md, ok := m.Crate.Root.Macros[name]; ok {
			return in.resolveMacroDef(md)
		}
		return in.g.std.Root.Macros[name]
	}
	// module path
	mpath := &syntax.Path{Pos: path.Pos, Global: path.Global, Segments: segs[:len(segs)-1]}
	if mod, ok := in.resolvePathIn(mpath, nsType, m, nil).(*Module); ok {
		if md, ok := mod.Macros[name]; ok {
			return in.resolveMacroDef(md)
		}
		if md, ok := mod.Crate.Root.Macros[name]; ok {
			return in.resolveMacroDef(md)
		}
		// `clap::value_parser!`: clap's root re-exports clap_builder's
		// #[macro_export] macros with `pub use clap_builder::*`.
		for _, g := range mod.Globs {
			if gm, ok := in.resolveImport(g, nsType).(*Module); ok && gm != nil && gm != mod {
				if r := in.resolveMacroDef(gm.Macros[name]); r != nil {
					return r
				}
			}
		}
	}
	return in.g.std.Root.Macros[name]
}

// resolveMacroDef follows `use` re-exports of macros.
func (in *Interp) resolveMacroDef(md *MacroDef) *MacroDef {
	if md == nil {
		return nil
	}
	if md.importPath == nil {
		return md
	}
	if md.resolving {
		return nil
	}
	md.resolving = true
	defer func() { md.resolving = false }()
	path := md.importPath
	name := path[len(path)-1]
	var target *Module
	if len(path) == 1 {
		if md.importFrom != nil {
			if r := in.resolveMacroDef(md.importFrom.Macros[name]); r != nil {
				return r
			}
			if md.importFrom.Crate != nil {
				if r := in.resolveMacroDef(md.importFrom.Crate.Root.Macros[name]); r != nil {
					return r
				}
			}
		}
		return nil
	}
	lookupModMacro := func(m *Module, nm string) *MacroDef {
		if m == nil {
			return nil
		}
		if r := in.resolveMacroDef(m.Macros[nm]); r != nil {
			return r
		}
		for _, g := range m.Globs {
			if gm, ok := in.resolveImport(g, nsType).(*Module); ok && gm != nil && gm != m {
				if r := in.resolveMacroDef(gm.Macros[nm]); r != nil {
					return r
				}
			}
		}
		return nil
	}
	switch path[0] {
	case "std", "core", "alloc":
		return in.g.std.Root.Macros[name]
	case "crate":
		if len(path) == 2 {
			target = md.importFrom.Crate.Root
		}
	default:
		if md.importFrom != nil && md.importFrom.Crate != nil && md.importFrom.Crate.Externs != nil {
			if em, ok := md.importFrom.Crate.Externs[path[0]]; ok {
				if len(path) == 2 {
					return lookupModMacro(em, name)
				}
				target = em
			}
		}
		if target == nil {
			if ext, ok := in.g.externs[path[0]]; ok {
				if len(path) == 2 {
					return lookupModMacro(ext.Root, name)
				}
				target = ext.Root
			}
		}
	}
	if target == nil {
		mp := &importRef{Path: path[:len(path)-1], From: md.importFrom}
		if m, ok := in.resolveImport(mp, nsType).(*Module); ok {
			target = m
		}
	}
	if target == nil {
		return nil
	}
	if r := lookupModMacro(target, name); r != nil {
		return r
	}
	if target.Crate != nil {
		return lookupModMacro(target.Crate.Root, name)
	}
	return nil
}

type stmtExpansion struct {
	expr  syntax.Expr
	stmts []syntax.Stmt
	// block is the expansion's expression form when it was first expanded
	// in expression position (expression callers keep that node); the
	// statement form is parsed separately, because an expression parse
	// drops statement attributes (`#[cfg(..)] { .. }` stays a block).
	block syntax.Expr
}

func isUnstableStdMacroPath(p *syntax.Path) bool {
	if p == nil || len(p.Segments) != 2 {
		return false
	}
	head, tail := p.Segments[0].Name, p.Segments[1].Name
	if head != "std" && head != "core" {
		return false
	}
	return tail == "gca" || tail == "test_binder_constraints"
}

func (in *Interp) macroFor(mac *syntax.MacroCall, m *Module) *MacroDef {
	md := in.findMacro(mac.Path, m)
	if md == nil {
		name := pathText(mac.Path)
		switch {
		case isUnstableStdMacroPath(mac.Path):
			failCode(mac.Pos, "E0658", "use of unstable library feature: macro `%s`", name)
		case len(mac.Path.Segments) > 1:
			failCode(in.unresolvedMacroSeg(mac.Path, m), "E0433", "cannot find macro `%s` in this scope", name)
		case unstableStdMacros[name]:
			failCode(mac.Pos, "E0658", "use of unstable library feature: macro `%s`", name)
		}
		failNoCode(mac.Pos, "cannot find macro `%s` in this scope", name)
	}
	return md
}

// unresolvedMacroSeg is where rustc reports a qualified macro path that
// resolves to nothing: at the macro's name when its module path resolves
// to a module, else at the path's start.
func (in *Interp) unresolvedMacroSeg(path *syntax.Path, m *Module) (pos syntax.Pos) {
	segs := path.Segments
	pos = path.Pos
	defer func() {
		if recover() != nil {
			pos = path.Pos
		}
	}()
	mpath := &syntax.Path{Pos: path.Pos, Global: path.Global, Segments: segs[:len(segs)-1]}
	if _, ok := in.resolvePathIn(mpath, nsType, m, nil).(*Module); ok && segs[len(segs)-1].Pos.Line > 0 {
		pos = segs[len(segs)-1].Pos
	}
	return pos
}

// unstableStdMacros are std macros that exist only behind a #![feature]
// (gorust does not provide them).
var unstableStdMacros = map[string]bool{
	"concat_bytes": true, "concat_idents": true, "format_args_nl": true,
	"type_ascribe": true, "trace_macros": true, "log_syntax": true,
	"const_format_args": true, "cfg_match": true, "deref": true,
	"pattern_type": true,
}

// offsetOf evaluates offset_of!(Type, field.path): the byte offset of a
// (possibly nested) field in rustc's layout of Type.
func (in *Interp) offsetOf(toks []syntax.Token, pos syntax.Pos, m *Module) uint64 {
	// The field path has no commas; generic arguments in the type may.
	cut, depth := -1, 0
	for i, t := range toks {
		switch {
		case t.Is("(") || t.Is("[") || t.Is("{"):
			depth++
		case t.Is(")") || t.Is("]") || t.Is("}"):
			depth--
		case t.Is(",") && depth == 0:
			cut = i
		}
	}
	if cut < 0 {
		fail(pos, "offset_of! expects a type and a field")
	}
	node, err := syntax.NewParser(in.g.file, toks[:cut]).ParseFragment("ty")
	if err != nil {
		fail(pos, "offset_of!: %v", err)
	}
	// `0.1.1` lexes as float literals; split everything on dots.
	var names []string
	for _, t := range toks[cut+1:] {
		for _, s := range strings.Split(t.Text, ".") {
			if s != "" {
				names = append(names, s)
			}
		}
	}
	var t *Ty
	if pt, ok := node.(*syntax.PathType); ok && in.g.expandSelf != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" {
		t = in.g.expandSelf // `offset_of!(Self, f)` in an impl
	} else {
		t = in.resolveTyIn(node.(syntax.Type), m, nil, nil)
	}
	var off uint64
	for _, name := range names {
		if !t.known() {
			fail(pos, "offset_of!: unknown type")
		}
		l := in.layoutOf(t)
		var idx int
		var ft *Ty
		switch {
		case t.Def == tupleDef:
			i, err := strconv.Atoi(name)
			if err != nil || i < 0 || (len(name) > 1 && name[0] == '0') || i >= len(t.Args) {
				failCode(pos, "E0609", "no field `%s` on type `%s`", name, t)
			}
			idx, ft = i, t.Args[i]
		case t.Def.Kind == TDStruct || t.Def.Kind == TDUnion:
			i, ok := t.Def.FieldIdx[name]
			if !ok {
				failCode(pos, "E0609", "no field `%s` on type `%s`", name, t)
			}
			env := map[string]*Ty{}
			for j, g := range t.Def.Generics {
				if a := t.arg(j); a != nil {
					env[g] = a
				}
			}
			idx, ft = i, in.resolveTyIn(t.Def.Fields[i].Type, t.Def.Mod, env, nil)
		default:
			if t.Def != nil && t.Def.Kind == TDEnum {
				epos := pos
				if cut+1 < len(toks) && toks[cut+1].Pos.Line > 0 {
					epos = toks[cut+1].Pos
				}
				failCode(epos, "E0658", "using enums in offset_of is experimental")
			}
			fail(pos, "offset_of! on `%s` is not supported", t)
		}
		if idx < len(l.offs) {
			off += l.offs[idx]
		}
		t = ft
	}
	return off
}

func (in *Interp) expandExprMacro(mac *syntax.MacroCall, fr *Frame) syntax.Expr {
	if e, ok := in.g.macroCache[mac]; ok {
		if expr, ok := e.(syntax.Expr); ok {
			return expr
		}
		if ex, ok := e.(stmtExpansion); ok {
			if ex.block != nil {
				return ex.block
			}
			if ex.expr != nil {
				return ex.expr
			}
			return &syntax.BlockExpr{ExprBase: syntax.ExprBase{Pos: mac.Pos}, Stmts: ex.stmts}
		}
	}
	md := in.macroFor(mac, fr.mod)
	var e syntax.Expr
	if md.builtin != "" {
		e = in.expandBuiltinIn(md.builtin, mac, fr)
	} else {
		toks := in.expandUser(md, mac)
		if len(toks) == 0 {
			failNoCode(mac.Pos, "macro expansion ends with an incomplete expression")
		}
		p := syntax.NewParser(in.g.file, toks)
		var err error
		e, err = p.ParseExprAll()
		if err != nil {
			// A statement-like expansion used in expression position: reject
			// empty/item/multi-stmt expansions that rustc rejects in expr context
			// (skip `{}`-delimited or macro-expanded calls which may appear in
			// stmt position via `$s:stmt` or `$e:expr;`).
			fromMacro := len(mac.Path.Segments) > 0 && mac.Path.Segments[0].Mark != 0
			if mac.Delim != '{' && !fromMacro {
				if toks[0].Is(";") || toks[0].Is("struct") || toks[0].Is("enum") || toks[0].Is("fn") || toks[0].Is("trait") || toks[0].Is("impl") || toks[0].Is("type") || toks[0].Is("mod") {
					failNoCode(mac.Pos, "expected expression, found `%s`", toks[0].Text)
				}
				// Check if a single expression is followed by extra non-empty tokens.
				pPre := syntax.NewParser(in.g.file, toks)
				if _, consumed, perr := pPre.ParseExprPrefix(); perr == nil && consumed < len(toks) {
					rest := toks[consumed:]
					if !(len(rest) == 1 && rest[0].Is(";")) {
						failNoCode(mac.Pos, "macro expansion ignores `%s` and any tokens following", rest[0].Text)
					}
				}
			}
			p2 := syntax.NewParser(in.g.file, toks)
			stmts, err2 := p2.ParseStmtsAll()
			if err2 != nil {
				failNoCode(mac.Pos, "macro expansion error in `%s!`: %v", md.Name, err)
			}
			block := &syntax.BlockExpr{ExprBase: syntax.ExprBase{Pos: mac.Pos}, Stmts: stmts}
			in.g.macroCache[mac] = stmtExpansion{stmts: stmts, block: block}
			return block
		}
	}
	if md.builtin != "offset_of" || fr.selfTy == nil { // a generic Self varies per call
		in.g.macroCache[mac] = e
	}
	return e
}

func (in *Interp) expandStmtMacro(mac *syntax.MacroCall, fr *Frame) stmtExpansion {
	var prevExpr syntax.Expr
	if e, ok := in.g.macroCache[mac]; ok {
		if ex, ok := e.(stmtExpansion); ok {
			return ex
		}
		prevExpr, _ = e.(syntax.Expr)
	}
	md := in.macroFor(mac, fr.mod)
	var ex stmtExpansion
	if md.builtin != "" && md.builtin != "cfg_select" {
		if md.builtin == "macro_rules" {
			ex = stmtExpansion{}
		} else {
			if prevExpr != nil {
				ex.expr = prevExpr
			} else {
				ex.expr = in.expandBuiltinIn(md.builtin, mac, fr)
			}
		}
	} else {
		var toks []syntax.Token
		if md.builtin == "cfg_select" {
			toks = cfgSelect(mac)
		} else {
			toks = in.expandUser(md, mac)
		}
		p := syntax.NewParser(in.g.file, toks)
		stmts, err := p.ParseStmtsAll()
		if err != nil {
			if in.g.recoverParse && in.g.recoverItemMacros {
				p2 := syntax.NewParser(in.g.file, toks)
				if stmts2, softErrs, err2 := p2.ParseStmtsAllRecover(); err2 == nil && len(softErrs) > 0 {
					for _, se := range softErrs {
						in.recordLoadErr(se.Pos, se.Code, se.Msg)
					}
					in.g.syntaxErrs += len(softErrs)
					stmts = stmts2
					err = nil
				}
			}
			if err != nil {
				failNoCode(mac.Pos, "macro expansion error in `%s!`: %v", md.Name, err)
			}
		}
		// Items produced by the expansion are registered in a scope module.
		var items []syntax.Item
		for _, s := range stmts {
			if is, ok := s.(*syntax.ItemStmt); ok {
				items = append(items, is.Item)
			}
		}
		if len(items) > 0 {
			for _, it := range items {
				in.collectItem(fr.mod, it)
			}
			in.settleModule(fr.mod)
		}
		ex.stmts = stmts
		ex.block = prevExpr
	}
	in.g.macroCache[mac] = ex
	return ex
}

// expandBuiltinIn expands a builtin macro called in frame fr, whose self
// type `offset_of!(Self, f)` names.
func (in *Interp) expandBuiltinIn(name string, mac *syntax.MacroCall, fr *Frame) syntax.Expr {
	saved := in.g.expandSelf
	in.g.expandSelf = fr.selfTy
	defer func() { in.g.expandSelf = saved }()
	return in.expandBuiltin(name, mac, fr.mod)
}

func (in *Interp) expandItemMacro(mac *syntax.MacroCall, m *Module) []syntax.Item {
	// Cached so the static checker sees the items the loader collected.
	if e, ok := in.g.macroCache[mac]; ok {
		return e.([]syntax.Item)
	}
	md := in.macroFor(mac, m)
	var items []syntax.Item
	if md.builtin != "" {
		items = in.expandBuiltinItems(md.builtin, mac, m)
	} else {
		toks := in.expandUser(md, mac)
		p := syntax.NewParser(in.g.file, toks)
		var err error
		items, err = p.ParseItemsAll()
		if err != nil {
			if in.g.recoverParse && in.g.recoverItemMacros && md.mod != nil && md.mod.Crate != in.g.std {
				in.recordLoadErr(mac.Pos, "", fmt.Sprintf("macro expansion error in `%s!`: %v", md.Name, err))
				items = recoverItemsFromToks(in.g.file, toks)
				in.g.macroCache[mac] = items
				return items
			}
			failNoCode(mac.Pos, "macro expansion error in `%s!`: %v", md.Name, err)
		}
	}
	in.g.macroCache[mac] = items
	return items
}

func (in *Interp) expandPatMacro(mac *syntax.MacroCall, fr *Frame) syntax.Pat {
	if e, ok := in.g.macroCache[mac]; ok {
		return e.(syntax.Pat)
	}
	md := in.macroFor(mac, fr.mod)
	if md.builtin != "" {
		// concat!/stringify!/... expand to a literal pattern.
		l, ok := in.expandBuiltin(md.builtin, mac, fr.mod).(*syntax.LitExpr)
		if !ok {
			fail(mac.Pos, "macro `%s!` cannot be used in pattern position", md.Name)
		}
		pat := &syntax.LitPat{Lit: l}
		in.g.macroCache[mac] = pat
		return pat
	}
	toks := in.expandUser(md, mac)
	p := syntax.NewParser(in.g.file, toks)
	pat, err := p.ParsePatAll()
	if err != nil {
		failNoCode(mac.Pos, "macro expansion error in `%s!`: %v", md.Name, err)
	}
	in.g.macroCache[mac] = pat
	return pat
}

func (in *Interp) expandTypeMacro(mac *syntax.MacroCall, m *Module) syntax.Type {
	if e, ok := in.g.macroCache[mac]; ok {
		return e.(syntax.Type)
	}
	md := in.macroFor(mac, m)
	if md.builtin != "" && md.builtin != "cfg_select" && md.builtin != "include" {
		failNoCode(mac.Pos, "macro `%s!` does not expand to a type", md.Name)
	}
	toks := in.expandUser(md, mac)
	p := syntax.NewParser(in.g.file, toks)
	t, err := p.ParseTypeAll()
	if err != nil {
		failNoCode(mac.Pos, "macro expansion error in `%s!`: %v", md.Name, err)
	}
	in.g.macroCache[mac] = t
	return t
}

// ---------------------------------------------------------------------------
// Builtin macros

var builtinMacroNames = []string{
	"println", "print", "eprintln", "eprint", "format", "format_args", "write", "writeln",
	"panic", "assert", "assert_eq", "assert_ne", "debug_assert", "debug_assert_eq",
	"debug_assert_ne", "unreachable", "todo", "unimplemented", "vec", "matches",
	"concat", "stringify", "line", "column", "file", "module_path", "cfg", "env",
	"option_env", "include_str", "include_bytes", "include", "dbg", "compile_error",
	"thread_local", "try", "addr_of", "addr_of_mut", "const_format_args", "assert_matches",
	"debug_assert_matches", "trace_macros", "log_syntax", "concat_idents", "macro_rules",
	"write_str", "cfg_select", "offset_of", "asm", "global_asm", "naked_asm",
}

// pathOnlyStdMacros are std macros not in the prelude: they are found only
// through a path or import (`use core::arch::asm;`, `std::arch::asm!`).
var pathOnlyStdMacros = map[string]bool{"asm": true, "global_asm": true, "naked_asm": true, "ready": true}

func splitArgs(toks []syntax.Token) [][]syntax.Token {
	var args [][]syntax.Token
	depth := 0
	start := 0
	for i, t := range toks {
		if t.Kind == syntax.Punct {
			switch t.Text {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				depth--
			case ",":
				if depth == 0 {
					args = append(args, toks[start:i])
					start = i + 1
				}
			}
		}
	}
	if start < len(toks) {
		args = append(args, toks[start:])
	}
	return args
}

// splitExprArgs splits builtin macro arguments, using the expression parser
// to find each argument's extent so that commas inside generic arguments
// (`f::<A, B>(x)`) do not split. `name = expr` arguments keep their name
// tokens. Arguments that do not parse as expressions (e.g. the pattern of
// matches!) fall back to splitting on top-level commas.
func (in *Interp) splitExprArgs(toks []syntax.Token) [][]syntax.Token {
	var out [][]syntax.Token
	for i := 0; i < len(toks); {
		start := i
		if i+1 < len(toks) && toks[i].Kind == syntax.Ident && toks[i+1].Is("=") {
			i += 2
		}
		_, n, err := syntax.NewParser(in.g.file, toks[i:]).ParseExprPrefix()
		if err != nil || n == 0 || (i+n < len(toks) && !toks[i+n].Is(",")) {
			return append(out, splitArgs(toks[start:])...)
		}
		i += n
		out = append(out, toks[start:i])
		if i < len(toks) {
			i++ // the comma
		}
	}
	return out
}

func (in *Interp) parseExprToks(toks []syntax.Token, pos syntax.Pos) syntax.Expr {
	p := syntax.NewParser(in.g.file, toks)
	e, err := p.ParseExprAll()
	if err != nil {
		if in.g.recoverParse && in.g.recoverItemMacros {
			p2 := syntax.NewParser(in.g.file, toks)
			if e2, softErrs, err2 := p2.ParseExprAllRecover(); err2 == nil && e2 != nil && len(softErrs) > 0 {
				for _, se := range softErrs {
					in.recordLoadErr(se.Pos, se.Code, se.Msg)
				}
				in.g.syntaxErrs += len(softErrs)
				return e2
			}
		}
		fail(pos, "%v", err)
	}
	return e
}

func lit(pos syntax.Pos, s string) *syntax.LitExpr {
	return &syntax.LitExpr{ExprBase: syntax.ExprBase{Pos: pos}, Kind: syntax.LitStr, Val: s}
}

// cfgSelect picks the body of the first `cfg_select! { pred => { .. } }`
// arm whose predicate holds (`_` always does).
func cfgSelect(mac *syntax.MacroCall) []syntax.Token {
	toks := mac.Tokens
	for i := 0; i < len(toks); {
		start := i
		for i < len(toks) && !toks[i].Is("=>") {
			if isOpenDelim(toks[i]) {
				i = groupEnd(toks, i)
			}
			i++
		}
		if i+1 >= len(toks) || !toks[i+1].Is("{") {
			fail(mac.Pos, "cfg_select!: expected `=> { ... }`")
		}
		pred := toks[start:i]
		end := groupEnd(toks, i+1)
		body := toks[i+2 : end]
		if len(pred) == 1 && pred[0].Is("_") || syntax.EvalCfg(pred) {
			return body
		}
		i = end + 1
		if i < len(toks) && toks[i].Is(",") {
			i++
		}
	}
	return nil
}
