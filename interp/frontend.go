package interp

import (
	"fmt"
	"io"
	"math/big"

	"github.com/TechDufus/go-rust/syntax"
)

// CheckedProgram holds a parsed, macro-expanded, resolved, and statically
// checked Rust crate ready for lowering to MIR and native codegen.
type CheckedProgram struct {
	Crate   *Crate
	Std     *Crate
	Externs map[string]*Crate
	File    *syntax.File
	Edition syntax.Edition
	in      *Interp
}

// LoadAndCheck loads and statically checks a Rust crate (matching `gorust check`)
// and returns the resolved CheckedProgram on success (exit code 0).
func LoadAndCheck(file, src string, ed syntax.Edition, opts CheckOptions, stderr io.Writer) (*CheckedProgram, int) {
	cfgFlags, err := syntax.ParseCfgSpecs(opts.Cfg)
	if err != nil {
		fmt.Fprintf(stderr, "error: invalid --cfg: %v\n", err)
		return nil, 1
	}
	runMu.Lock()
	defer runMu.Unlock()
	defer syntax.SetCfgFlags(cfgFlags)()
	in := &Interp{g: newGlobal(file, ed, nil, nil, io.Discard, stderr)}
	in.g.crateType = opts.CrateType
	in.g.crateNameOverride = opts.CrateName
	in.g.cfgFlags = cfgFlags
	in.g.externSpecs = opts.Externs
	in.g.procMacroSpecs = opts.ProcMacros
	in.g.recoverParse = true
	in.g.gil.Lock()
	defer in.g.gil.Unlock()

	var prog *CheckedProgram
	code := in.protect(func() int {
		crate, f, c := in.loadProgram(file, src)
		if crate == nil {
			if c == 1 && in.g.syntaxErrs == 0 {
				in.checkLoadFailConstParamE0425(file, src, stderr)
			}
			return c
		}
		errs := in.checkCrate(crate, f)
		for _, e := range errs {
			fmt.Fprintln(stderr, e)
		}
		if len(errs) > 0 || in.g.syntaxErrs > 0 {
			return 1
		}
		prog = &CheckedProgram{
			Crate:   crate,
			Std:     in.g.std,
			Externs: in.g.externs,
			File:    f,
			Edition: ed,
			in:      in,
		}
		return 0
	})
	return prog, code
}

func (p *CheckedProgram) quiet(fn func()) {
	saved := p.in.g.Stderr
	p.in.g.Stderr = io.Discard
	defer func() { p.in.g.Stderr = saved }()
	p.in.protect(func() int {
		fn()
		return 0
	})
}

func (p *CheckedProgram) withCrateCfg(mod *Module, fn func()) {
	if mod != nil && mod.Crate != nil {
		saved := p.in.g.cfgFlags
		p.in.g.cfgFlags = mod.Crate.Cfg
		restore := syntax.SetCfgFlags(mod.Crate.Cfg)
		defer func() {
			restore()
			p.in.g.cfgFlags = saved
		}()
	}
	fn()
}

// CfgAttrs reports whether attrs pass #[cfg(...)] in module mod's crate.
func (p *CheckedProgram) CfgAttrs(attrs []syntax.Attr, mod *Module) bool {
	ok := true
	p.quiet(func() {
		p.withCrateCfg(mod, func() {
			ok = p.in.cfgAttrs(attrs)
		})
	})
	return ok
}

// BlockModule returns the lexical block module for block b (handling local
// `use`, `const`, `fn`, `struct`, `enum`, `type` items), or nil if b has none.
func (p *CheckedProgram) BlockModule(b *syntax.BlockExpr, parent *Module) *Module {
	var m *Module
	p.quiet(func() {
		p.withCrateCfg(parent, func() {
			m = p.in.blockModule(b, &Frame{mod: parent})
		})
	})
	return m
}

// ResolveValue resolves a path in the value namespace from module mod.
func (p *CheckedProgram) ResolveValue(path *syntax.Path, mod *Module) (ent any) {
	p.quiet(func() {
		ent = p.in.resolvePathIn(path, nsValue, mod, nil)
	})
	return ent
}

// NativeFnPath returns the std path (`std::mem::swap`) of the native free
// function path resolves to from mod (through any import, globs included),
// or "".
func (p *CheckedProgram) NativeFnPath(path *syntax.Path, mod *Module) string {
	if nf, ok := p.ResolveValue(path, mod).(*nativeFnEntity); ok {
		return nf.Path
	}
	return ""
}

// MarkMacroItem returns the block-local macro_rules! item whose expansion
// created hygiene mark, or nil.
func (p *CheckedProgram) MarkMacroItem(mark uint32) *syntax.MacroRulesItem {
	if md := p.in.g.markMacro[mark]; md != nil {
		return md.item
	}
	return nil
}

// MarkParent returns the mark a composed hygiene mark resolves through next
// (0 when it has none).
func (p *CheckedProgram) MarkParent(mark uint32) uint32 {
	return p.in.g.markParent[mark]
}

// ResolveType resolves a path in the type namespace from module mod.
func (p *CheckedProgram) ResolveType(path *syntax.Path, mod *Module) (ent any) {
	p.quiet(func() {
		ent = p.in.resolvePathIn(path, nsType, mod, nil)
	})
	return ent
}

// BuiltinMacroName returns the builtin macro name if mac resolves to a std
// builtin macro (e.g. "println", "vec", "matches"), else "".
func (p *CheckedProgram) BuiltinMacroName(mac *syntax.MacroCall, mod *Module) string {
	var name string
	p.quiet(func() {
		if md := p.in.macroFor(mac, mod); md != nil {
			name = md.builtin
		}
	})
	return name
}

// ExpandExprMacro expands mac in expression position within mod.
func (p *CheckedProgram) ExpandExprMacro(mac *syntax.MacroCall, mod *Module) syntax.Expr {
	var e syntax.Expr
	p.quiet(func() {
		p.withCrateCfg(mod, func() {
			if cached, ok := p.in.g.macroCache[mac]; ok {
				if ex, ok2 := cached.(syntax.Expr); ok2 {
					e = ex
					return
				}
				if se, ok2 := cached.(stmtExpansion); ok2 {
					e = se.expr
					if se.block != nil {
						e = se.block
					}
					return
				}
			}
			e = p.in.expandExprMacro(mac, &Frame{mod: mod})
		})
	})
	return e
}

// ExpandStmtMacro expands mac in statement position within mod.
func (p *CheckedProgram) ExpandStmtMacro(mac *syntax.MacroCall, mod *Module) (syntax.Expr, []syntax.Stmt) {
	var e syntax.Expr
	var stmts []syntax.Stmt
	p.quiet(func() {
		p.withCrateCfg(mod, func() {
			ex := p.in.expandStmtMacro(mac, &Frame{mod: mod})
			e = ex.expr
			stmts = ex.stmts
		})
	})
	return e, stmts
}

// ExpandPatMacro expands mac in pattern position within mod.
func (p *CheckedProgram) ExpandPatMacro(mac *syntax.MacroCall, mod *Module) syntax.Pat {
	var pat syntax.Pat
	p.quiet(func() {
		pat = p.in.expandPatMacro(mac, &Frame{mod: mod})
	})
	return pat
}

// ExpandTypeMacro expands mac in type position within mod.
func (p *CheckedProgram) ExpandTypeMacro(mac *syntax.MacroCall, mod *Module) syntax.Type {
	var t syntax.Type
	p.quiet(func() {
		t = p.in.expandTypeMacro(mac, mod)
	})
	return t
}

// EvalConstInt evaluates an integer constant expression using the frontend.
func (p *CheckedProgram) EvalConstInt(e syntax.Expr, mod *Module) (int64, bool) {
	var out int64
	var ok bool
	p.quiet(func() {
		v := p.in.evalConstExpr(e, mod, nil)
		if v.T == VInt {
			out = v.Int64()
			ok = true
		}
	})
	return out, ok
}

// EvalConstBig evaluates an integer constant expression of any width
// (128-bit ones included) using the frontend.
func (p *CheckedProgram) EvalConstBig(e syntax.Expr, mod *Module) (*big.Int, bool) {
	var out *big.Int
	p.quiet(func() {
		if v := p.in.evalConstExpr(e, mod, nil); v.T == VInt {
			out = new(big.Int).Set(v.Big())
		}
	})
	return out, out != nil
}

// Supertraits returns tr's direct supertraits, resolving them on first use.
func (p *CheckedProgram) Supertraits(tr *TraitDef) []*TraitDef {
	var out []*TraitDef
	p.quiet(func() { out = p.in.supertraits(tr) })
	return out
}

// EvalConstFloat evaluates a floating-point constant expression using the frontend.
func (p *CheckedProgram) EvalConstFloat(e syntax.Expr, mod *Module) (float64, bool) {
	var out float64
	var ok bool
	p.quiet(func() {
		v := p.in.evalConstExpr(e, mod, nil)
		if v.T == VFloat {
			out = v.Float()
			ok = true
		} else if v.T == VInt {
			out = float64(v.Int64())
			ok = true
		}
	})
	return out, ok
}

// EvalConstBool evaluates a boolean constant expression using the frontend.
func (p *CheckedProgram) EvalConstBool(e syntax.Expr, mod *Module) (bool, bool) {
	var out bool
	var ok bool
	p.quiet(func() {
		v := p.in.evalConstExpr(e, mod, nil)
		if v.T == VBool {
			out = v.N != 0
			ok = true
		}
	})
	return out, ok
}

// EvalConstStr evaluates a string constant expression using the frontend.
func (p *CheckedProgram) EvalConstStr(e syntax.Expr, mod *Module) (string, bool) {
	var out string
	var ok bool
	p.quiet(func() {
		v := p.in.evalConstExpr(e, mod, nil)
		if v.T == VStr || v.T == VString {
			out = v.Str()
			ok = true
		}
	})
	return out, ok
}
