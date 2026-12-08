package interp

import (
	"fmt"
	"io"

	"github.com/TechDufus/go-rust/syntax"
)

// CheckedProgram holds a parsed, macro-expanded, resolved, and statically
// checked Rust crate ready for lowering to MIR and native codegen.
type CheckedProgram struct {
	Crate   *Crate
	Std     *Crate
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
	in.g.cfgFlags = cfgFlags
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
			File:    f,
			Edition: ed,
			in:      in,
		}
		return 0
	})
	return prog, code
}

// ResolveValue resolves a path in the value namespace from module mod.
func (p *CheckedProgram) ResolveValue(path *syntax.Path, mod *Module) (ent any) {
	p.in.protect(func() int {
		ent = p.in.resolvePathIn(path, nsValue, mod, nil)
		return 0
	})
	return ent
}

// ResolveType resolves a path in the type namespace from module mod.
func (p *CheckedProgram) ResolveType(path *syntax.Path, mod *Module) (ent any) {
	p.in.protect(func() int {
		ent = p.in.resolvePathIn(path, nsType, mod, nil)
		return 0
	})
	return ent
}

// BuiltinMacroName returns the builtin macro name if mac resolves to a std
// builtin macro (e.g. "println", "vec", "matches"), else "".
func (p *CheckedProgram) BuiltinMacroName(mac *syntax.MacroCall, mod *Module) string {
	var name string
	p.in.protect(func() int {
		if md := p.in.macroFor(mac, mod); md != nil {
			name = md.builtin
		}
		return 0
	})
	return name
}

// ExpandExprMacro expands mac in expression position within mod.
func (p *CheckedProgram) ExpandExprMacro(mac *syntax.MacroCall, mod *Module) syntax.Expr {
	var e syntax.Expr
	p.in.protect(func() int {
		if cached, ok := p.in.g.macroCache[mac]; ok {
			if ex, ok2 := cached.(syntax.Expr); ok2 {
				e = ex
				return 0
			}
			if se, ok2 := cached.(stmtExpansion); ok2 {
				e = se.expr
				return 0
			}
		}
		e = p.in.expandExprMacro(mac, &Frame{mod: mod})
		return 0
	})
	return e
}

// ExpandStmtMacro expands mac in statement position within mod.
func (p *CheckedProgram) ExpandStmtMacro(mac *syntax.MacroCall, mod *Module) (syntax.Expr, []syntax.Stmt) {
	var e syntax.Expr
	var stmts []syntax.Stmt
	p.in.protect(func() int {
		ex := p.in.expandStmtMacro(mac, &Frame{mod: mod})
		e = ex.expr
		stmts = ex.stmts
		return 0
	})
	return e, stmts
}

// ExpandPatMacro expands mac in pattern position within mod.
func (p *CheckedProgram) ExpandPatMacro(mac *syntax.MacroCall, mod *Module) syntax.Pat {
	var pat syntax.Pat
	p.in.protect(func() int {
		pat = p.in.expandPatMacro(mac, &Frame{mod: mod})
		return 0
	})
	return pat
}

// ExpandTypeMacro expands mac in type position within mod.
func (p *CheckedProgram) ExpandTypeMacro(mac *syntax.MacroCall, mod *Module) syntax.Type {
	var t syntax.Type
	p.in.protect(func() int {
		t = p.in.expandTypeMacro(mac, mod)
		return 0
	})
	return t
}

// EvalConstInt evaluates an integer constant expression using the frontend.
func (p *CheckedProgram) EvalConstInt(e syntax.Expr, mod *Module) (int64, bool) {
	var out int64
	var ok bool
	p.in.protect(func() int {
		v := p.in.evalConstExpr(e, mod, nil)
		if v.T == VInt {
			out = v.Int64()
			ok = true
		}
		return 0
	})
	return out, ok
}

// EvalConstFloat evaluates a floating-point constant expression using the frontend.
func (p *CheckedProgram) EvalConstFloat(e syntax.Expr, mod *Module) (float64, bool) {
	var out float64
	var ok bool
	p.in.protect(func() int {
		v := p.in.evalConstExpr(e, mod, nil)
		if v.T == VFloat {
			out = v.Float()
			ok = true
		} else if v.T == VInt {
			out = float64(v.Int64())
			ok = true
		}
		return 0
	})
	return out, ok
}

// EvalConstBool evaluates a boolean constant expression using the frontend.
func (p *CheckedProgram) EvalConstBool(e syntax.Expr, mod *Module) (bool, bool) {
	var out bool
	var ok bool
	p.in.protect(func() int {
		v := p.in.evalConstExpr(e, mod, nil)
		if v.T == VBool {
			out = v.N != 0
			ok = true
		}
		return 0
	})
	return out, ok
}

// EvalConstStr evaluates a string constant expression using the frontend.
func (p *CheckedProgram) EvalConstStr(e syntax.Expr, mod *Module) (string, bool) {
	var out string
	var ok bool
	p.in.protect(func() int {
		v := p.in.evalConstExpr(e, mod, nil)
		if v.T == VStr || v.T == VString {
			out = v.Str()
			ok = true
		}
		return 0
	})
	return out, ok
}
