package syntax

import (
	"fmt"
	"strings"
)

// builtinSyntaxAttrs lists Rust built-in attributes so AST-validation checks
// that proc-macro attributes (like `#[wasm_bindgen]` or `#[eii]`) legitimately
// rewrite do not fire false positives on unexpanded proc-macro items.
var builtinSyntaxAttrs = map[string]bool{
	"cfg": true, "cfg_attr": true, "allow": true, "warn": true, "deny": true,
	"forbid": true, "expect": true, "derive": true, "repr": true, "deprecated": true,
	"inline": true, "must_use": true, "doc": true, "test": true, "ignore": true,
	"should_panic": true, "cold": true, "track_caller": true, "no_mangle": true,
	"export_name": true, "link_name": true, "link_section": true, "link": true,
	"link_ordinal": true, "used": true, "target_feature": true, "naked": true,
	"non_exhaustive": true, "automatically_derived": true, "macro_export": true,
	"macro_use": true, "path": true, "proc_macro": true, "proc_macro_derive": true,
	"proc_macro_attribute": true, "global_allocator": true, "panic_handler": true,
	"feature": true, "recursion_limit": true, "type_length_limit": true,
	"no_std": true, "no_core": true, "no_main": true, "crate_name": true,
	"crate_type": true, "windows_subsystem": true, "bench": true, "lang": true,
	"unstable": true, "stable": true, "rustc_const_stable": true,
	"rustc_const_unstable": true, "instruction_set": true, "no_builtins": true,
	"optimize": true, "debugger_visualizer": true, "collapse_debuginfo": true,
	"diagnostic": true, "clippy": true, "rustfmt": true, "rustc": true, "rustdoc": true,
}

func hasProcMacroAttr(attrs []Attr) bool {
	for _, a := range attrs {
		name := a.Path
		if first, _, ok := strings.Cut(name, "::"); ok {
			if builtinSyntaxAttrs[first] {
				continue
			}
			return true
		}
		if name != "" && !builtinSyntaxAttrs[name] {
			return true
		}
	}
	return false
}

// softCodeErr reports a coded syntax error rustc recovers from without
// dropping anything: recorded when recovering, fatal otherwise.
func (p *Parser) softCodeErr(pos Pos, code, msg string) {
	e := &Error{File: p.file, Pos: pos, Code: code, Msg: msg}
	if !p.recovering {
		panic(e)
	}
	p.noteErr(e)
}

// astErr records a post-parse AST validation error (emitted by
// ParseFileRecover when no fatal parse error occurred, matching rustc's
// ast_validator stage after parsing and proc-macro/cfg expansion).
func (p *Parser) astErr(pos Pos, msg string) {
	if p.recovering && !p.cfgDisabled {
		p.postErrs = append(p.postErrs, &Error{File: p.file, Pos: pos, Msg: msg})
	}
}

func (p *Parser) astCodeErr(pos Pos, code, msg string) {
	if p.recovering && !p.cfgDisabled {
		p.postErrs = append(p.postErrs, &Error{File: p.file, Pos: pos, Code: code, Msg: msg})
	}
}

// checkLitSuffix validates the suffix of a literal parsed outside a raw
// macro token tree (in expressions, patterns, or ABI strings).
func (p *Parser) checkLitSuffix(t Token) {
	if t.Suffix == "" || t.Suffix == "_" || p.cfgDisabled {
		// `_` is already reported at lex time.
		return
	}
	switch t.Kind {
	case Int:
		switch t.Suffix {
		case "i8", "i16", "i32", "i64", "i128", "isize",
			"u8", "u16", "u32", "u64", "u128", "usize":
			return
		case "f32", "f64":
			// Non-decimal float suffixes (0o2f32, 0b1f64) are already
			// reported by the lexer.
			if len(t.Text) >= 2 && t.Text[0] == '0' && (t.Text[1] == 'o' || t.Text[1] == 'b') {
				return
			}
		}
		p.softErr(t.Pos, fmt.Sprintf("invalid suffix `%s` for number literal", t.Suffix))
	case Float:
		switch t.Suffix {
		case "f16", "f32", "f64", "f128":
			return
		}
		p.softErr(t.Pos, fmt.Sprintf("invalid suffix `%s` for float literal", t.Suffix))
	case Char:
		p.softErr(t.Pos, "suffixes on char literals are invalid")
	case Byte:
		p.softErr(t.Pos, "suffixes on byte literals are invalid")
	case Str, ByteStr, CStr:
		p.softErr(t.Pos, "suffixes on string literals are invalid")
	}
}

// validABIs lists all Rust ABI names accepted by rustc (stable, target, and
// nightly/internal ABIs that may appear in crates.io).
var validABIs = map[string]bool{
	"Rust": true, "C": true, "C-unwind": true,
	"system": true, "system-unwind": true,
	"cdecl": true, "cdecl-unwind": true,
	"stdcall": true, "stdcall-unwind": true,
	"fastcall": true, "fastcall-unwind": true,
	"vectorcall": true, "vectorcall-unwind": true,
	"thiscall": true, "thiscall-unwind": true,
	"aapcs": true, "aapcs-unwind": true,
	"win64": true, "win64-unwind": true,
	"sysv64": true, "sysv64-unwind": true,
	"efiapi": true, "ptx-kernel": true,
	"msp430-interrupt": true, "x86-interrupt": true,
	"avr-interrupt": true, "avr-non-blocking-interrupt": true,
	"riscv-interrupt-m": true, "riscv-interrupt-s": true,
	"gpu-kernel": true, "amdgpu-kernel": true, "wasm": true,
	"C-cmse-nonsecure-call": true, "C-cmse-nonsecure-entry": true,
	"rust-intrinsic": true, "platform-intrinsic": true, "llvm-intrinsic": true,
	"rust-call": true, "rust-cold": true, "rust-preserve-none": true,
	"rust-invalid": true, "unadjusted": true, "custom": true,
}

func (p *Parser) checkABI(pos Pos, abi string) {
	if !validABIs[abi] {
		p.astCodeErr(pos, "E0703", fmt.Sprintf("invalid ABI: found `%s`", abi))
	}
}

// metaDelimAttrs are built-in attributes whose token list must use `(...)`
// delimiters rather than `[...]` or `{...}`.
var metaDelimAttrs = map[string]bool{
	"cfg": true, "cfg_attr": true, "allow": true, "warn": true,
	"deny": true, "forbid": true, "expect": true, "derive": true,
	"repr": true, "deprecated": true, "inline": true, "must_use": true,
	"feature": true, "link": true, "doc": true,
}

// strictMetaAttrs are built-in attributes whose `(...)` arguments must be
// well-formed meta items (`path`, `path = lit`, or `path(meta, ...)`).
var strictMetaAttrs = map[string]bool{
	"cfg": true, "allow": true, "warn": true, "deny": true,
	"forbid": true, "expect": true, "deprecated": true, "feature": true,
}

func (p *Parser) checkAttrMeta(a Attr) {
	if len(a.Tokens) == 0 {
		return
	}
	if metaDelimAttrs[a.Path] && (a.Tokens[0].Is("[") || a.Tokens[0].Is("{")) {
		p.softErr(a.Tokens[0].Pos, "wrong meta list delimiters")
		return
	}
	if !strictMetaAttrs[a.Path] {
		return
	}
	if a.Tokens[0].Is("(") && a.Tokens[len(a.Tokens)-1].Is(")") {
		p.checkMetaList(a.Tokens[1 : len(a.Tokens)-1])
	}
}

func (p *Parser) checkMetaList(toks []Token) {
	i := 0
	for i < len(toks) {
		i = p.checkMetaItem(toks, i)
		if i < 0 {
			return
		}
		if i < len(toks) {
			if toks[i].Is(",") {
				i++
				continue
			}
			p.softErr(toks[i].Pos, fmt.Sprintf("expected one of `(`, `,`, `::`, or `=`, found `%s`", toks[i].String()))
			return
		}
	}
}

func (p *Parser) checkMetaItem(toks []Token, i int) int {
	if i >= len(toks) {
		return i
	}
	if toks[i].Kind == Interp {
		// Macro metavariables in attribute position (e.g., `#[cfg($m)]`):
		// let macro expansion validate them.
		return i + 1
	}
	// Bare literals are valid MetaItemInner syntax (e.g., `#[deprecated("since")]`);
	// semantic attribute checking validates whether the attribute accepts them.
	if toks[i].IsLiteral() {
		return i + 1
	}
	// Leading `::` allowed on paths in attributes.
	if toks[i].Is("::") {
		i++
	}
	if i >= len(toks) || toks[i].Kind != Ident {
		pos := toks[min(i, len(toks)-1)].Pos
		p.softErr(pos, fmt.Sprintf("expected identifier, found `%s`", toks[min(i, len(toks)-1)].String()))
		return -1
	}
	// Allow bare boolean literals (`cfg(true)`, `cfg(false)`).
	if (toks[i].Is("true") || toks[i].Is("false")) && (i+1 >= len(toks) || toks[i+1].Is(",")) {
		return i + 1
	}
	i++
	for i < len(toks) && toks[i].Is("::") {
		i++
		if i >= len(toks) || toks[i].Kind != Ident {
			pos := toks[min(i, len(toks)-1)].Pos
			p.softErr(pos, fmt.Sprintf("expected identifier, found `%s`", toks[min(i, len(toks)-1)].String()))
			return -1
		}
		i++
	}
	if i >= len(toks) || toks[i].Is(",") {
		return i
	}
	if toks[i].Is("=") {
		i++
		if i >= len(toks) {
			p.softErr(toks[i-1].Pos, "expected a literal here")
			return -1
		}
		v := toks[i]
		// Value in strict meta items must be a literal (or boolean literal),
		// not `-1`, `%`, or a macro call `concat!(...)`.
		if v.Kind == Interp {
			return i + 1
		}
		if v.IsLiteral() || v.Is("true") || v.Is("false") {
			return i + 1
		}
		p.softErr(v.Pos, fmt.Sprintf("expected a literal here, found `%s`", v.String()))
		return -1
	}
	if toks[i].Is("(") {
		end := matchDelim(toks, i, "(", ")")
		if end < 0 {
			return -1
		}
		p.checkMetaList(toks[i+1 : end])
		return end + 1
	}
	if toks[i].Is("[") || toks[i].Is("{") {
		p.softErr(toks[i].Pos, "wrong meta list delimiters")
		return -1
	}
	p.softErr(toks[i].Pos, fmt.Sprintf("expected one of `(`, `,`, `::`, or `=`, found `%s`", toks[i].String()))
	return -1
}

func matchDelim(toks []Token, start int, open, close string) int {
	depth := 0
	for i := start; i < len(toks); i++ {
		if toks[i].Is(open) {
			depth++
		} else if toks[i].Is(close) {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// checkGenericDefaultsAllowed reports defaults on generic parameters of
// functions and impl blocks, where rustc forbids them.
func (p *Parser) checkGenericDefaultsAllowed(g Generics) {
	for _, gp := range g.Params {
		if gp.Default != nil || gp.ConstDefault != nil {
			p.astErr(gp.Pos, "defaults for generic parameters are not allowed here")
		}
	}
}

// checkGenericDefaultsTrailing reports non-defaulted type or const parameters
// appearing after a parameter with a default.
func (p *Parser) checkGenericDefaultsTrailing(g Generics) {
	var defPos []Pos
	for _, gp := range g.Params {
		if gp.Kind == LifetimeParam {
			continue
		}
		if gp.Default != nil || gp.ConstDefault != nil {
			defPos = append(defPos, gp.Pos)
		} else if len(defPos) > 0 {
			for _, dp := range defPos {
				p.astErr(dp, "generic parameters with a default must be trailing")
			}
			defPos = nil
		}
	}
}

// checkImplTraitHasTrait reports `impl 'a` with no trait bound.
func (p *Parser) checkImplTraitHasTrait(pos Pos, bounds []Bound) {
	if len(bounds) == 0 {
		return
	}
	for _, b := range bounds {
		if b.Trait != nil {
			return
		}
	}
	p.softErr(pos, "at least one trait must be specified")
}

// checkArgImplTraitUse reports `use<...>` precise capturing bounds inside an
// argument-position `impl Trait`.
func (p *Parser) checkArgImplTraitUse(ty Type) {
	switch t := ty.(type) {
	case *ImplTraitType:
		for _, b := range t.Bounds {
			if b.Lifetime == "use" {
				pos := b.LtPos
				if pos.Line == 0 {
					pos = t.Pos
				}
				p.softErr(pos, "`use<...>` precise capturing syntax not allowed in argument-position `impl Trait`")
				return
			}
		}
	case *RefType:
		p.checkArgImplTraitUse(t.Elem)
	case *PtrType:
		p.checkArgImplTraitUse(t.Elem)
	case *SliceType:
		p.checkArgImplTraitUse(t.Elem)
	case *ArrayType:
		p.checkArgImplTraitUse(t.Elem)
	case *ParenType:
		p.checkArgImplTraitUse(t.Elem)
	case *TupleType:
		for _, e := range t.Elems {
			p.checkArgImplTraitUse(e)
		}
	case *PathType:
		if t.Path != nil {
			for _, seg := range t.Path.Segments {
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if a.Type != nil {
							p.checkArgImplTraitUse(a.Type)
						}
					}
				}
			}
		}
	}
}

// checkPatternRest validates `..` usage in tuple, tuple-struct, and slice patterns.
func (p *Parser) checkPatternRest(pos Pos, elems []Pat, isSlice bool) {
	rests := 0
	for _, el := range elems {
		switch e := el.(type) {
		case *RestPat:
			rests++
			if rests > 1 {
				ep := e.Pos
				if ep.Line == 0 {
					ep = pos
				}
				if isSlice {
					p.astErr(ep, "`..` can only be used once per slice pattern")
				} else {
					p.astErr(ep, "`..` can only be used once per tuple pattern")
				}
			}
		case *IdentPat:
			if rp, ok := e.Sub.(*RestPat); ok {
				if !isSlice {
					ep := rp.Pos
					if ep.Line == 0 {
						ep = e.Pos
					}
					p.astErr(ep, "`..` patterns are not allowed here")
				} else {
					rests++
					if rests > 1 {
						p.astErr(e.Pos, "`..` can only be used once per slice pattern")
					}
				}
			}
		}
	}
}

// allowUnderscores marks `_` expressions appearing in a destructuring
// assignment target (`lhs = rhs`) as permitted.
func (p *Parser) allowUnderscores(e Expr) {
	switch x := e.(type) {
	case *UnderscoreExpr:
		if p.okUnderscores == nil {
			p.okUnderscores = map[*UnderscoreExpr]bool{}
		}
		p.okUnderscores[x] = true
	case *ParenExpr:
		p.allowUnderscores(x.X)
	case *TupleExpr:
		for _, el := range x.Elems {
			p.allowUnderscores(el)
		}
	case *ArrayExpr:
		for _, el := range x.Elems {
			p.allowUnderscores(el)
		}
	case *StructExpr:
		for _, f := range x.Fields {
			p.allowUnderscores(f.Value)
		}
		if x.Base != nil {
			p.allowUnderscores(x.Base)
		}
	case *CallExpr:
		// Tuple struct destructuring: `S(_, a) = s;`
		for _, a := range x.Args {
			p.allowUnderscores(a)
		}
	case *RangeExpr:
		if x.Lo != nil {
			p.allowUnderscores(x.Lo)
		}
		if x.Hi != nil {
			p.allowUnderscores(x.Hi)
		}
	}
}

// misplacedUnderscores returns an error for each `_` expression not on the
// LHS of an assignment.
func (p *Parser) misplacedUnderscores() []*Error {
	var out []*Error
	for _, u := range p.underscores {
		if !p.okUnderscores[u] {
			out = append(out, &Error{
				File: p.file,
				Pos:  u.Pos,
				Msg:  "in expressions, `_` can only be used on the left-hand side of an assignment",
			})
		}
	}
	return out
}
