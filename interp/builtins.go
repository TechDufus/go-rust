package interp

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/TechDufus/go-rust/syntax"
)

func builtinExpr(pos syntax.Pos, name string, args ...syntax.Expr) *syntax.BuiltinExpr {
	return &syntax.BuiltinExpr{ExprBase: syntax.ExprBase{Pos: pos}, Name: name, Args: args}
}

// expandBuiltin expands a compiler-builtin macro in expression position.
func (in *Interp) expandBuiltin(name string, mac *syntax.MacroCall, m *Module) syntax.Expr {
	pos := mac.Pos
	toks := mac.Tokens
	if strings.HasPrefix(name, "debug_assert") && m != nil && m.Crate != nil && m.Crate.Cfg.Release {
		// Without debug_assertions (the release profile) rustc expands
		// `debug_assert!(..)` as `if cfg!(debug_assertions) { assert!(..) }`:
		// type-checked, never evaluated.
		inner := in.expandBuiltin(strings.TrimPrefix(name, "debug_"), mac, m)
		return &syntax.IfExpr{ExprBase: syntax.ExprBase{Pos: pos}, Cond: &syntax.LitExpr{ExprBase: syntax.ExprBase{Pos: pos}, Kind: syntax.LitBool, Bool: false},
			Then: &syntax.BlockExpr{ExprBase: syntax.ExprBase{Pos: pos}, Stmts: []syntax.Stmt{&syntax.ExprStmt{Expr: inner, Semi: true}}}}
	}
	switch name {
	case "asm", "naked_asm":
		panic(&CompileError{Pos: pos, Msg: "inline assembly is not supported by gorust", Opaque: true})
	case "println", "print", "eprintln", "eprint", "format", "format_args", "const_format_args":
		nl := name == "println" || name == "eprintln"
		var fa *syntax.FormatArgsExpr
		if len(toks) == 0 {
			fa = &syntax.FormatArgsExpr{ExprBase: syntax.ExprBase{Pos: pos}}
		} else {
			fa = in.parseFormatArgs(toks, pos, m)
		}
		if nl {
			fa.Pieces = append(fa.Pieces, syntax.FmtPiece{Lit: "\n"})
		}
		switch name {
		case "format_args", "const_format_args":
			return fa
		case "format":
			return &syntax.BuiltinExpr{ExprBase: syntax.ExprBase{Pos: pos}, Name: "format", Fmt: fa}
		case "println", "print":
			return &syntax.BuiltinExpr{ExprBase: syntax.ExprBase{Pos: pos}, Name: "print", Fmt: fa}
		default:
			return &syntax.BuiltinExpr{ExprBase: syntax.ExprBase{Pos: pos}, Name: "eprint", Fmt: fa}
		}
	case "write", "writeln", "write_str":
		args := in.splitExprArgs(toks)
		if len(args) == 0 {
			fail(pos, "write! requires a destination")
		}
		dst := in.parseExprToks(args[0], pos)
		var fa *syntax.FormatArgsExpr
		rest := toks[len(args[0]):]
		if len(rest) > 0 && rest[0].Is(",") {
			rest = rest[1:]
		}
		if len(rest) == 0 {
			if name == "write" {
				failNoCode(pos, "requires a destination and format arguments, like `write!(dest, \"format string\", args...)`")
			}
			fa = &syntax.FormatArgsExpr{ExprBase: syntax.ExprBase{Pos: pos}}
		} else {
			fa = in.parseFormatArgs(rest, pos, m)
		}
		if name == "writeln" {
			fa.Pieces = append(fa.Pieces, syntax.FmtPiece{Lit: "\n"})
		}
		return &syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: pos}, Recv: dst, Method: "write_fmt", Args: []syntax.Expr{fa}}
	case "panic":
		b := &syntax.BuiltinExpr{ExprBase: syntax.ExprBase{Pos: pos}, Name: "panic"}
		if len(toks) == 0 {
			b.Text = "explicit panic"
			return b
		}
		args := in.splitExprArgs(toks)
		if len(args) == 1 && (m.Crate.Edition < syntax.Edition2021 || len(args[0]) == 1 && args[0][0].Kind != syntax.Str) {
			// panic!(payload): any single argument before 2021 (a string
			// literal is not formatted), a non-literal in 2021.
			b.Args = []syntax.Expr{in.parseExprToks(args[0], pos)}
			return b
		}
		b.Fmt = in.parseFormatArgs(toks, pos, m)
		return b
	case "unreachable", "todo", "unimplemented":
		prefix := map[string]string{
			"unreachable":   "internal error: entered unreachable code",
			"todo":          "not yet implemented",
			"unimplemented": "not implemented",
		}[name]
		b := &syntax.BuiltinExpr{ExprBase: syntax.ExprBase{Pos: pos}, Name: "panic", Text: prefix}
		if len(toks) > 0 {
			b.Fmt = in.parseFormatArgs(toks, pos, m)
			b.Fmt.Pieces = append([]syntax.FmtPiece{{Lit: prefix + ": "}}, b.Fmt.Pieces...)
		}
		return b
	case "assert", "debug_assert":
		args := in.splitExprArgs(toks)
		if len(args) == 0 {
			fail(pos, "assert! requires a boolean argument")
		}
		cond := in.parseExprToks(args[0], pos)
		b := builtinExpr(pos, "assert", cond)
		b.Text = "assertion failed: " + syntax.TokensString(args[0])
		if len(args) > 1 {
			rest := toks[len(args[0])+1:]
			if len(rest) > 0 {
				b.Fmt = in.parseFormatArgs(rest, pos, m)
			}
		}
		return b
	case "assert_eq", "assert_ne", "debug_assert_eq", "debug_assert_ne":
		args := in.splitExprArgs(toks)
		if len(args) < 2 {
			fail(pos, "%s! requires two arguments", name)
		}
		l := in.parseExprToks(args[0], pos)
		r := in.parseExprToks(args[1], pos)
		op := "=="
		if strings.HasSuffix(name, "_ne") {
			op = "!="
		}
		b := builtinExpr(pos, "assert_cmp", l, r)
		b.Text = op
		if len(args) > 2 {
			rest := toks[len(args[0])+len(args[1])+2:]
			if len(rest) > 0 {
				b.Fmt = in.parseFormatArgs(rest, pos, m)
			}
		}
		return b
	case "assert_matches", "debug_assert_matches":
		args := in.splitExprArgs(toks)
		e := in.parseExprToks(args[0], pos)
		pat := in.parsePatToks(toks[len(args[0])+1:], pos)
		mexpr := &syntax.MatchExpr{ExprBase: syntax.ExprBase{Pos: pos}, X: e, Arms: []syntax.MatchArm{
			{Pat: pat, Body: &syntax.TupleExpr{ExprBase: syntax.ExprBase{Pos: pos}}},
			{Pat: &syntax.WildPat{}, Body: &syntax.BuiltinExpr{ExprBase: syntax.ExprBase{Pos: pos}, Name: "panic", Text: "assertion failed: `" + syntax.TokensString(toks) + "`"}},
		}}
		return mexpr
	case "vec":
		if len(toks) == 0 {
			return builtinExpr(pos, "vec", &syntax.ArrayExpr{ExprBase: syntax.ExprBase{Pos: pos}})
		}
		inner := make([]syntax.Token, 0, len(toks)+2)
		inner = append(inner, syntax.Token{Kind: syntax.Punct, Text: "[", Pos: pos})
		inner = append(inner, toks...)
		inner = append(inner, syntax.Token{Kind: syntax.Punct, Text: "]", Pos: pos})
		return builtinExpr(pos, "vec", in.parseExprToks(inner, pos))
	case "matches":
		args := in.splitExprArgs(toks)
		if len(args) < 2 {
			fail(pos, "matches! requires an expression and a pattern")
		}
		e := in.parseExprToks(args[0], pos)
		patToks := toks[len(args[0])+1:]
		if len(patToks) > 0 && patToks[len(patToks)-1].Is(",") {
			patToks = patToks[:len(patToks)-1]
		}
		var guard syntax.Expr
		for i, t := range patToks {
			if t.Is("if") && depthAt(patToks, i) == 0 {
				guard = in.parseExprToks(patToks[i+1:], pos)
				patToks = patToks[:i]
				break
			}
		}
		pat := in.parsePatToks(patToks, pos)
		t := &syntax.LitExpr{ExprBase: syntax.ExprBase{Pos: pos}, Kind: syntax.LitBool, Bool: true}
		f := &syntax.LitExpr{ExprBase: syntax.ExprBase{Pos: pos}, Kind: syntax.LitBool}
		return &syntax.MatchExpr{ExprBase: syntax.ExprBase{Pos: pos}, X: e, Arms: []syntax.MatchArm{
			{Pat: pat, Guard: guard, Body: t},
			{Pat: &syntax.WildPat{}, Body: f},
		}}
	case "cfg_select":
		p := syntax.NewParser(in.g.file, cfgSelect(mac))
		stmts, err := p.ParseStmtsAll()
		if err != nil {
			fail(pos, "cfg_select!: %v", err)
		}
		return &syntax.BlockExpr{ExprBase: syntax.ExprBase{Pos: pos}, Stmts: stmts}
	case "concat":
		limit := in.g.recursionLimit
		if limit <= 0 {
			limit = 128
		}
		in.g.eagerDepth++
		defer func() { in.g.eagerDepth-- }()
		if in.g.eagerDepth > limit {
			panic(&CompileError{Pos: pos, Msg: "recursion limit reached while expanding `concat!`", NoCode: true, Fatal: true})
		}
		var sb strings.Builder
		for _, a := range splitArgs(toks) {
			sb.WriteString(in.literalText(a, pos, m))
		}
		return lit(pos, sb.String())
	case "stringify":
		return lit(pos, syntax.TokensString(toks))
	case "line", "column":
		// The first macro invocation leading to this expansion.
		sp := pos
		if mac.Site.Line != 0 {
			sp = mac.Site
		}
		n := sp.Line
		if name == "column" {
			n = sp.Col
		}
		return &syntax.LitExpr{ExprBase: syntax.ExprBase{Pos: pos}, Kind: syntax.LitInt, Text: strconv.Itoa(int(n)), Suffix: "u32"}
	case "file":
		return lit(pos, in.g.file)
	case "module_path":
		// The root segment `crate` is the crate's name (`probe_log::net`).
		crate := crateName
		if m.Crate != nil && m.Crate != in.g.main && m.Crate.Name != "main" && m.Crate.Name != "" {
			crate = m.Crate.Name
		}
		p := m.Path
		if p == "crate" || strings.HasPrefix(p, "crate::") {
			p = crate + strings.TrimPrefix(p, "crate")
		}
		return lit(pos, p)
	case "offset_of":
		return &syntax.LitExpr{ExprBase: syntax.ExprBase{Pos: pos}, Kind: syntax.LitInt, Text: strconv.FormatUint(in.offsetOf(toks, pos, m), 10), Suffix: "usize"}
	case "cfg":
		v := syntax.EvalCfg(toks)
		return &syntax.LitExpr{ExprBase: syntax.ExprBase{Pos: pos}, Kind: syntax.LitBool, Bool: v}
	case "env":
		args := splitArgs(toks)
		if len(args) == 0 || len(args) > 2 {
			failNoCode(pos, "`env!()` takes 1 or 2 arguments")
		}
		key := in.stringLiteralText(args[0], pos, m, "argument must be a string literal")
		var v string
		var ok bool
		if m != nil && m.Crate != nil && m.Crate.Envs != nil {
			v, ok = m.Crate.Envs[key]
		}
		if !ok {
			v, ok = os.LookupEnv(key)
		}
		if !ok {
			fail(pos, "environment variable `%s` not defined at compile time", key)
		}
		return lit(pos, v)
	case "option_env":
		args := splitArgs(toks)
		if len(args) != 1 {
			failNoCode(pos, "option_env! takes 1 argument")
		}
		key := in.stringLiteralText(args[0], pos, m, "argument must be a string literal")
		if m != nil && m.Crate != nil && m.Crate.Envs != nil {
			if v, ok := m.Crate.Envs[key]; ok {
				return builtinExpr(pos, "some", lit(pos, v))
			}
		}
		if v, ok := os.LookupEnv(key); ok {
			return builtinExpr(pos, "some", lit(pos, v))
		}
		return builtinExpr(pos, "none")
	case "include_str", "include_bytes":
		path := in.literalText(toks, pos, m)
		data, err := os.ReadFile(in.srcPathFor(m, mac, path))
		if err != nil {
			fail(pos, "couldn't read `%s`: %v", path, err)
		}
		if name == "include_str" {
			return lit(pos, string(data))
		}
		return &syntax.LitExpr{ExprBase: syntax.ExprBase{Pos: pos}, Kind: syntax.LitByteStr, Val: string(data)}
	case "include":
		path := in.literalText(toks, pos, m)
		full := in.srcPathFor(m, mac, path)
		data, err := os.ReadFile(full)
		if err != nil {
			fail(pos, "couldn't read `%s`: %v", path, err)
		}
		ltoks, err := syntax.Lex(full, string(data), in.g.edition)
		if err != nil {
			fail(pos, "%v", err)
		}
		// rustc parses one expression and only lints what follows it
		// (incomplete_include).
		e, _, err := syntax.NewParser(full, ltoks).ParseExprPrefix()
		if err != nil {
			fail(pos, "%v", err)
		}
		incDir := filepath.Dir(full)
		visitSyntax(e, func(n any) bool {
			if mc, ok := n.(*syntax.MacroCall); ok {
				if in.g.includeBase == nil {
					in.g.includeBase = map[*syntax.MacroCall]string{}
				}
				in.g.includeBase[mc] = incDir
			}
			return true
		})
		return e
	case "dbg":
		var exprs []syntax.Expr
		b := builtinExpr(pos, "dbg")
		var texts []string
		for _, a := range in.splitExprArgs(toks) {
			exprs = append(exprs, in.parseExprToks(a, pos))
			texts = append(texts, syntax.TokensString(a))
		}
		b.Args = exprs
		b.Text = strings.Join(texts, "\x00")
		return b
	case "compile_error":
		fail(pos, "%s", in.literalText(toks, pos, m))
	case "try":
		return &syntax.TryExpr{ExprBase: syntax.ExprBase{Pos: pos}, X: in.parseExprToks(toks, pos)}
	case "addr_of", "addr_of_mut":
		return &syntax.RefExpr{ExprBase: syntax.ExprBase{Pos: pos}, Raw: true, Mut: name == "addr_of_mut", X: in.parseExprToks(toks, pos)}
	case "trace_macros", "log_syntax":
		return &syntax.TupleExpr{ExprBase: syntax.ExprBase{Pos: pos}}
	case "concat_idents":
		var sb strings.Builder
		for _, a := range splitArgs(toks) {
			sb.WriteString(syntax.TokensString(a))
		}
		return &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: pos}, Path: &syntax.Path{Pos: pos, Segments: []syntax.PathSegment{{Name: sb.String()}}}}
	case "thread_local":
		// In statement position its statics were hoisted into the block's
		// scope (blockModule); the statement itself does nothing.
		return &syntax.TupleExpr{ExprBase: syntax.ExprBase{Pos: pos}}
	}
	fail(pos, "unsupported builtin macro `%s!`", name)
	return nil
}

func depthAt(toks []syntax.Token, i int) int {
	d := 0
	for _, t := range toks[:i] {
		if t.Kind == syntax.Punct {
			switch t.Text {
			case "(", "[", "{":
				d++
			case ")", "]", "}":
				d--
			}
		}
	}
	return d
}

func (in *Interp) parsePatToks(toks []syntax.Token, pos syntax.Pos) syntax.Pat {
	p := syntax.NewParser(in.g.file, toks)
	pat, err := p.ParsePatAll()
	if err != nil {
		fail(pos, "%v", err)
	}
	return pat
}

// literalText evaluates a literal-ish macro argument (string literal or a
// nested concat!/stringify! call) to text.
func (in *Interp) literalText(toks []syntax.Token, pos syntax.Pos, m *Module) string {
	if len(toks) == 0 {
		return ""
	}
	t := toks[0]
	if len(toks) == 1 {
		switch t.Kind {
		case syntax.Str:
			return t.Val
		case syntax.Char:
			return t.Val
		case syntax.Int, syntax.Float:
			return t.Text
		case syntax.Ident:
			if t.Text == "true" || t.Text == "false" {
				return t.Text
			}
		case syntax.Interp:
			if l, ok := t.Node.(*syntax.LitExpr); ok {
				if l.Kind == syntax.LitStr || l.Kind == syntax.LitChar {
					return l.Val
				}
				return l.Text
			}
		}
	}
	if len(toks) == 2 && t.Is("-") {
		return "-" + toks[1].Text
	}
	// Nested macro call (concat!, stringify!, env!, ...)
	p := syntax.NewParser(in.g.file, toks)
	e, err := p.ParseExprAll()
	if err == nil {
		for depth := 0; depth < 64; depth++ {
			me, ok := e.(*syntax.MacroExpr)
			if !ok {
				break
			}
			md := in.findMacro(me.Mac.Path, m)
			if md == nil {
				break
			}
			// foo!() may expand to another macro call (foo2!()): keep going.
			if md.builtin != "" {
				e = in.expandBuiltin(md.builtin, me.Mac, m)
			} else {
				e = in.parseExprToks(in.expandUser(md, me.Mac), pos)
			}
			if l, ok := e.(*syntax.LitExpr); ok {
				if l.Kind == syntax.LitStr {
					return l.Val
				}
				return l.Text
			}
		}
		if l, ok := e.(*syntax.LitExpr); ok {
			return l.Val
		}
	}
	fail(pos, "expected a literal")
	return ""
}

// stringLiteralText evaluates a macro argument that must be a string literal
// (or a macro expanding to a string literal, like concat!), rejecting non-str
// literals (int, bool, char, byte string) with errMsg (no error code).
func (in *Interp) stringLiteralText(toks []syntax.Token, pos syntax.Pos, m *Module, errMsg string) string {
	if len(toks) == 0 {
		failNoCode(pos, "%s", errMsg)
	}
	if len(toks) == 1 {
		t := toks[0]
		switch t.Kind {
		case syntax.Str:
			if t.Suffix != "" {
				failNoCode(t.Pos, "suffixes on string literals are invalid")
			}
			return t.Val
		case syntax.Interp:
			if l, ok := t.Node.(*syntax.LitExpr); ok && l.Kind == syntax.LitStr {
				return l.Val
			}
			if _, ok := t.Node.(*syntax.LitExpr); ok {
				failNoCode(t.Pos, "%s", errMsg)
			}
		case syntax.Int, syntax.Float, syntax.Char, syntax.Byte, syntax.ByteStr:
			failNoCode(t.Pos, "%s", errMsg)
		case syntax.Ident:
			if t.Text == "true" || t.Text == "false" {
				failNoCode(t.Pos, "%s", errMsg)
			}
		}
	}
	// Allow nested macro calls (concat!, stringify!, ...).
	p := syntax.NewParser(in.g.file, toks)
	if e, err := p.ParseExprAll(); err == nil {
		for depth := 0; depth < 64; depth++ {
			me, ok := e.(*syntax.MacroExpr)
			if !ok {
				break
			}
			md := in.findMacro(me.Mac.Path, m)
			if md == nil {
				break
			}
			if md.builtin != "" {
				e = in.expandBuiltin(md.builtin, me.Mac, m)
			} else {
				e = in.parseExprToks(in.expandUser(md, me.Mac), pos)
			}
			if l, ok := e.(*syntax.LitExpr); ok {
				if l.Kind == syntax.LitStr {
					return l.Val
				}
				failNoCode(toks[0].Pos, "%s", errMsg)
			}
		}
		if l, ok := e.(*syntax.LitExpr); ok && l.Kind == syntax.LitStr {
			return l.Val
		}
	}
	failNoCode(toks[0].Pos, "%s", errMsg)
	return ""
}

// findFmtCloseBrace finds the closing `}` for a format placeholder starting at
// s[0] == '{', skipping a `}` used as a fill character right after `:` when
// followed by an alignment character (`<`, `>`, `^`).
func findFmtCloseBrace(s string) int {
	for i := 1; i < len(s); i++ {
		if s[i] == ':' {
			// Check for `<fill><align>` immediately after `:`.
			if i+2 < len(s) {
				_, w := utf8.DecodeRuneInString(s[i+1:])
				if i+1+w < len(s) {
					al := s[i+1+w]
					if al == '<' || al == '>' || al == '^' {
						i += w + 1
						continue
					}
				}
			}
			continue
		}
		if s[i] == '}' {
			return i
		}
	}
	return -1
}

// expandBuiltinItems expands builtin macros in item position.
func (in *Interp) expandBuiltinItems(name string, mac *syntax.MacroCall, m *Module) []syntax.Item {
	pos := mac.Pos
	switch name {
	case "global_asm":
		return nil // module-level assembly defines no Rust items
	case "cfg_select":
		p := syntax.NewParser(in.g.file, cfgSelect(mac))
		items, err := p.ParseItemsAll()
		if err != nil {
			fail(pos, "cfg_select!: %v", err)
		}
		return items
	case "thread_local":
		// static NAME: T = init; ...
		var items []syntax.Item
		toks := mac.Tokens
		if n := len(toks); n > 0 && !toks[n-1].Is(";") {
			toks = append(toks[:n:n], syntax.Token{Kind: syntax.Punct, Text: ";", Pos: toks[n-1].Pos})
		}
		p := syntax.NewParser(in.g.file, toks)
		all, err := p.ParseItemsAll()
		if err != nil {
			// `static NAME: T = const { init };` parses as items; anything else is an error.
			fail(pos, "thread_local!: %v", err)
		}
		for _, it := range all {
			s, ok := it.(*syntax.StaticItem)
			if !ok {
				continue
			}
			init := s.Value
			if b, ok := init.(*syntax.BlockExpr); ok && b.Const {
				b.Const = false
			}
			s.Value = builtinExpr(pos, "local_key", init)
			items = append(items, s)
		}
		return items
	case "compile_error":
		fail(pos, "%s", in.literalText(mac.Tokens, pos, m))
	case "include":
		path := in.literalText(mac.Tokens, pos, m)
		full := in.srcPathFor(m, mac, path)
		data, err := os.ReadFile(full)
		if err != nil {
			fail(pos, "couldn't read `%s`: %v", path, err)
		}
		f, err := syntax.ParseFile(full, string(data), in.g.edition)
		if err != nil {
			fail(pos, "%v", err)
		}
		// Out-of-line modules and nested `include!` macros declared by the
		// included items are resolved next to the included file.
		incDir := filepath.Dir(full)
		for _, it := range f.Items {
			if mi, ok := it.(*syntax.ModItem); ok && !mi.Inline {
				if in.g.modBase == nil {
					in.g.modBase = map[*syntax.ModItem]string{}
				}
				in.g.modBase[mi] = incDir
			}
			visitSyntax(it, func(n any) bool {
				if mc, ok := n.(*syntax.MacroCall); ok {
					if in.g.includeBase == nil {
						in.g.includeBase = map[*syntax.MacroCall]string{}
					}
					in.g.includeBase[mc] = incDir
				}
				return true
			})
		}
		return f.Items
	case "macro_rules":
		return nil
	}
	fail(pos, "macro `%s!` cannot be used in item position", name)
	return nil
}

// srcPath resolves a path written in an `include!`-family macro of module
// m: relative to the file m's items are written in.
func (in *Interp) srcPathFor(m *Module, mac *syntax.MacroCall, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if mac != nil && in.g.includeBase != nil {
		if base := in.g.includeBase[mac]; base != "" {
			return filepath.Join(base, path)
		}
	}
	return in.srcPath(m, path)
}

func (in *Interp) srcPath(m *Module, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	file := in.g.file
	if m != nil && m.File != "" {
		file = m.File
	}
	return filepath.Join(filepath.Dir(file), path)
}

// ---------------------------------------------------------------------------
// Format strings

// parseFormatArgs parses `"fmt", args...` into a FormatArgsExpr.
func (in *Interp) parseFormatArgs(toks []syntax.Token, pos syntax.Pos, m *Module) *syntax.FormatArgsExpr {
	args := in.splitExprArgs(toks)
	fa := &syntax.FormatArgsExpr{ExprBase: syntax.ExprBase{Pos: pos}}
	if len(args) == 0 {
		return fa
	}
	fmtToks := args[0]
	var fmtStr string
	var mark uint32
	if len(fmtToks) == 1 && fmtToks[0].Kind == syntax.Str {
		if fmtToks[0].Suffix != "" {
			failNoCode(fmtToks[0].Pos, "suffixes on string literals are invalid")
		}
		fmtStr = fmtToks[0].Val
		mark = fmtToks[0].Mark
	} else {
		fmtStr = in.stringLiteralText(fmtToks, pos, m, "format argument must be a string literal")
		if len(fmtToks) > 0 {
			mark = fmtToks[0].Mark
		}
	}
	named := map[string]int{}
	var argPos []syntax.Pos // where each written argument's value starts
	isNamed := map[int]bool{}
	for _, a := range args[1:] {
		if len(a) == 0 {
			continue // trailing comma
		}
		if len(a) >= 2 && a[0].Kind == syntax.Ident && a[1].Is("=") {
			named[a[0].Text] = len(fa.Args)
			isNamed[len(fa.Args)] = true
			if len(a) > 2 {
				argPos = append(argPos, a[2].Pos)
			} else {
				argPos = append(argPos, a[0].Pos)
			}
			fa.Args = append(fa.Args, in.parseExprToks(a[2:], pos))
			continue
		}
		argPos = append(argPos, a[0].Pos)
		fa.Args = append(fa.Args, in.parseExprToks(a, pos))
	}
	// litPos is the source position of byte off of the format string, when
	// the literal spells it as written (a plain, one-line ASCII string with
	// no escape before it); rustc points at inline captures (`{x}`) there.
	litPos := func(off int) syntax.Pos {
		if len(fmtToks) != 1 || fmtToks[0].Kind != syntax.Str || fmtToks[0].Raw {
			return pos
		}
		t := fmtToks[0]
		if !strings.HasPrefix(t.Text, `"`) || off+1 > len(t.Text) || t.Text[1:1+off] != fmtStr[:off] {
			return pos
		}
		for k := 0; k < off; k++ {
			if c := fmtStr[k]; c == '\n' || c >= 0x80 {
				return pos
			}
		}
		return syntax.Pos{Line: t.Pos.Line, Col: t.Pos.Col + 1 + int32(off)}
	}
	capAt := pos // where the capture being added is written
	captured := map[string]int{}
	argIndex := func(name string) int {
		if i, ok := named[name]; ok {
			return i
		}
		if i, ok := captured[name]; ok {
			return i
		}
		i := len(fa.Args)
		fa.Args = append(fa.Args, &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: capAt}, Path: &syntax.Path{Pos: capAt, Segments: []syntax.PathSegment{{Pos: capAt, Name: name, Mark: mark}}}})
		captured[name] = i
		return i
	}
	numExplicit := len(fa.Args)
	next := 0
	var litBuf strings.Builder
	flush := func() {
		if litBuf.Len() > 0 {
			fa.Pieces = append(fa.Pieces, syntax.FmtPiece{Lit: litBuf.String()})
			litBuf.Reset()
		}
	}
	s := fmtStr
	for i := 0; i < len(s); {
		c := s[i]
		if c == '{' {
			if i+1 < len(s) && s[i+1] == '{' {
				litBuf.WriteByte('{')
				i += 2
				continue
			}
			end := findFmtCloseBrace(s[i:])
			if end < 0 {
				failNoCode(pos, "invalid format string: expected `}` but string was terminated")
			}
			spec := s[i+1 : i+end]
			open := i
			i += end + 1
			flush()
			argPart, fmtPart, _ := strings.Cut(spec, ":")
			argPart = strings.TrimSpace(argPart)
			fs := syntax.FmtSpec{Width: -1, WidthArg: -1, Prec: -1, PrecArg: -1}
			// Precision `.*` consumes a positional argument before the value.
			if strings.Contains(fmtPart, ".*") {
				fs.PrecArg = next
				if fs.PrecArg >= numExplicit {
					failNoCode(pos, "invalid reference to positional argument %d", fs.PrecArg)
				}
				next++
			}
			idx := -1
			isPos := false
			switch {
			case argPart == "":
				idx = next
				next++
				isPos = true
			case isDigits(argPart):
				idx, _ = strconv.Atoi(argPart)
				isPos = true
			default:
				capAt = pos
				if k := strings.Index(spec, argPart); k >= 0 {
					capAt = litPos(open + 1 + k)
				}
				idx = argIndex(argPart)
				capAt = pos
			}
			in.parseSpec(fmtPart, &fs, argIndex, pos)
			if isPos && idx >= numExplicit || idx >= len(fa.Args) {
				failNoCode(pos, "invalid reference to positional argument %d", idx)
			}
			fa.Pieces = append(fa.Pieces, syntax.FmtPiece{IsArg: true, Arg: idx, Spec: fs})
			continue
		}
		if c == '}' {
			if i+1 < len(s) && s[i+1] == '}' {
				litBuf.WriteByte('}')
				i += 2
				continue
			}
			failNoCode(pos, "invalid format string: unmatched `}` found")
		}
		litBuf.WriteByte(c)
		i++
	}
	flush()
	in.unusedFormatArgs(fa, argPos, isNamed)
	return fa
}

// unusedFormatArgs fails, as rustc does, when a written argument of a
// format string is referred to by no placeholder, width or precision:
// at the first unused one ("argument never used", "named argument never
// used", or "multiple unused formatting arguments" for several).
func (in *Interp) unusedFormatArgs(fa *syntax.FormatArgsExpr, argPos []syntax.Pos, isNamed map[int]bool) {
	used := make([]bool, len(fa.Args))
	mark := func(i int) {
		if i >= 0 && i < len(used) {
			used[i] = true
		}
	}
	for _, p := range fa.Pieces {
		if p.IsArg {
			mark(p.Arg)
			mark(p.Spec.WidthArg)
			mark(p.Spec.PrecArg)
		}
	}
	var unused []int
	for i := range argPos {
		if !used[i] {
			unused = append(unused, i)
		}
	}
	switch {
	case len(unused) == 0 || argPos[unused[0]].Line == 0:
	case len(unused) > 1:
		failNoCode(argPos[unused[0]], "multiple unused formatting arguments")
	case isNamed[unused[0]]:
		failNoCode(argPos[unused[0]], "named argument never used")
	default:
		failNoCode(argPos[unused[0]], "argument never used")
	}
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isIdentLike(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !(r == '_' || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || (i > 0 && '0' <= r && r <= '9') || r >= utf8.RuneSelf) {
			return false
		}
	}
	return true
}

func (in *Interp) parseSpec(s string, fs *syntax.FmtSpec, argIndex func(string) int, pos syntax.Pos) {
	i := 0
	// fill and align
	if r, size := utf8.DecodeRuneInString(s); size > 0 && size < len(s) && strings.IndexByte("<^>", s[size]) >= 0 {
		fs.Fill = r
		fs.Align = s[size]
		i = size + 1
	} else if len(s) > 0 && strings.IndexByte("<^>", s[0]) >= 0 {
		fs.Align = s[0]
		i = 1
	}
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		fs.Sign = s[i]
		i++
	}
	if i < len(s) && s[i] == '#' {
		fs.Alternate = true
		i++
	}
	if i < len(s) && s[i] == '0' && !(i+1 < len(s) && s[i+1] == '$') {
		fs.Zero = true
		i++
	}
	// width
	j := i
	for j < len(s) && (isAlnum(s[j]) || s[j] == '_') {
		j++
	}
	if j > i {
		word := s[i:j]
		switch {
		case j < len(s) && s[j] == '$':
			if isDigits(word) {
				fs.WidthArg, _ = strconv.Atoi(word)
			} else {
				fs.WidthArg = argIndex(word)
			}
			i = j + 1
		case isDigits(word):
			fs.Width, _ = strconv.Atoi(word)
			i = j
		default:
			// a type like "x" or "e"; leave for trait parsing
			k := i
			for k < len(s) && s[k] >= '0' && s[k] <= '9' {
				k++
			}
			if k > i {
				fs.Width, _ = strconv.Atoi(s[i:k])
				i = k
			}
		}
	}
	if i < len(s) && s[i] == '.' {
		i++
		if i < len(s) && s[i] == '*' {
			i++
		} else {
			j := i
			for j < len(s) && (isAlnum(s[j]) || s[j] == '_') {
				j++
			}
			word := s[i:j]
			if j < len(s) && s[j] == '$' {
				if isDigits(word) {
					fs.PrecArg, _ = strconv.Atoi(word)
				} else {
					fs.PrecArg = argIndex(word)
				}
				i = j + 1
			} else {
				k := i
				for k < len(s) && s[k] >= '0' && s[k] <= '9' {
					k++
				}
				fs.Prec, _ = strconv.Atoi(s[i:k])
				i = k
			}
		}
	}
	fs.Trait = strings.TrimSpace(s[i:])
	switch fs.Trait {
	case "", "?", "x", "X", "o", "b", "e", "E", "p", "x?", "X?", "#?":
	default:
		fail(pos, "unknown format trait `%s`", fs.Trait)
	}
}

func isAlnum(c byte) bool {
	return ('0' <= c && c <= '9') || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
}
