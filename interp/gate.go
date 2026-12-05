package interp

import (
	"reflect"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Feature gates (E0658): syntax and attributes that stable rustc rejects
// unless the crate enables the corresponding #![feature(..)]. A crate that
// enables any feature is not judged: mapping each gate to its exact
// feature name is not worth a false rejection of a valid nightly program.

// gatedAttrs are attributes only available behind a feature gate (besides
// every `rustc_*` attribute).
var gatedAttrs = map[string]bool{
	"allow_internal_unstable": true, "allow_internal_unsafe": true, "linkage": true,
	"thread_local": true, "register_tool": true, "patchable_function_entry": true,
	"panic_runtime": true, "needs_panic_runtime": true, "no_core": true,
	"needs_allocator": true, "default_lib_allocator": true, "must_not_suspend": true,
	"move_size_limit": true, "may_dangle": true, "marker": true, "fundamental": true,
	"ffi_pure": true, "ffi_const": true, "export_stable": true, "cfi_encoding": true,
	"profiler_runtime": true, "compiler_builtins": true, "prelude_import": true,
	"stable": true, "unstable": true, "const_trait": true, "coroutine": true,
	"optimize": true, "coverage": true, "omit_gdb_pretty_printer_section": true,
	"custom_mir": true, "type_length_limit_override": true, "naked_functions_rustic_abi": true,
}

// gatedCfgs are cfg predicates that need a feature gate.
var gatedCfgs = map[string]bool{
	"version": true, "ub_checks": true, "target_has_atomic_load_store": true,
	"target_has_atomic_equal_alignment": true, "target_object_format": true,
	"target_has_threads": true, "sanitize": true, "relocation_model": true,
	"overflow_checks": true, "fmt_debug": true, "emscripten_wasm_eh": true,
	"contract_checks": true, "target_thread_local": true, "sanitizer_cfi_generalize_pointers": true,
	"sanitizer_cfi_normalize_integers": true,
}

// gatedABIs are calling conventions that need a feature gate.
var gatedABIs = map[string]bool{
	"rust-intrinsic": true, "rust-call": true, "platform-intrinsic": true,
	"ptx-kernel": true, "gpu-kernel": true, "msp430-interrupt": true, "x86-interrupt": true,
	"riscv-interrupt-m": true, "riscv-interrupt-s": true, "avr-interrupt": true,
	"avr-non-blocking-interrupt": true, "C-cmse-nonsecure-call": true,
	"C-cmse-nonsecure-entry": true, "cmse-nonsecure-call": true, "cmse-nonsecure-entry": true,
	"rust-cold": true, "rust-preserve-none": true, "tail": true, "unadjusted": true,
	"custom": true, "wasm": true, "rust-invalid": true,
}

// featureGates reports E0658 for uses of unstable features in the crate.
func (ck *checker) featureGates(f *syntax.File) {
	for _, a := range f.Attrs {
		if a.Inner && a.Path == "feature" {
			return
		}
	}
	g := &gateWalker{ck: ck, seen: map[uintptr]bool{}, exprAttrs: f.ExprAttrs}
	g.walk(reflect.ValueOf(f), false, gateNone)
}

// gateCtx is the item context a type alias appears in.
type gateCtx uint8

const (
	gateNone gateCtx = iota
	gateTraitImpl
	gateInherentImpl
	gateExtern
)

type gateWalker struct {
	ck   *checker
	seen map[uintptr]bool
	pos  syntax.Pos // nearest enclosing node position
	// exprAttrs are the attributes written in gated expression positions.
	exprAttrs map[syntax.Expr]syntax.Pos
}

func (g *gateWalker) report(pos syntax.Pos, format string, args ...any) {
	if pos.Line == 0 {
		pos = g.pos
	}
	g.ck.errorf(pos, "E0658", format, args...)
}

// walk visits v. neverOK is set for the immediate return-type slot of a
// function, fn pointer, closure or Fn(..) sugar, where `!` is stable.
func (g *gateWalker) walk(v reflect.Value, neverOK bool, ctx gateCtx) {
	switch v.Kind() {
	case reflect.Interface:
		if !v.IsNil() {
			g.walk(v.Elem(), neverOK, ctx)
		}
		return
	case reflect.Pointer:
		if v.IsNil() {
			return
		}
		if v.Elem().Kind() == reflect.Struct && v.Elem().NumField() > 0 {
			p := v.Pointer()
			if g.seen[p] {
				return
			}
			g.seen[p] = true
			if f := v.Elem().FieldByName("Attrs"); f.IsValid() && f.Type() == reflect.TypeOf([]syntax.Attr(nil)) && !g.ck.in.cfgAttrs(f.Interface().([]syntax.Attr)) {
				return // stripped by cfg: feature gates apply after expansion
			}
		}
		if v.CanInterface() && g.node(v.Interface(), neverOK, &ctx) {
			return
		}
		g.walk(v.Elem(), neverOK, ctx)
		return
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			g.walk(v.Index(i), false, ctx)
		}
		return
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(syntax.Token{}) {
			return
		}
		if v.CanInterface() {
			if a, ok := v.Interface().(syntax.Attr); ok {
				g.attr(a)
				return
			}
			switch x := v.Interface().(type) {
			case syntax.GenericArg:
				if x.AssocName != "" && x.Const != nil {
					g.report(syntax.Pos{}, "associated const equality is incomplete")
				}
			case syntax.Bound:
				if x.Async {
					g.report(syntax.Pos{}, "`async` trait bounds are unstable")
				}
				if x.Trait != nil && fnFamilyAngle(x.Trait) {
					g.report(x.Trait.Pos, "the precise format of `Fn`-family traits' type parameters is subject to change")
				}
			}
			if f := v.FieldByName("ForLifetimes"); f.IsValid() && f.Type() == reflect.TypeOf([]string(nil)) {
				for _, name := range f.Interface().([]string) {
					if !strings.HasPrefix(name, "'") {
						g.report(syntax.Pos{}, "only lifetime parameters can be used in this context")
						break
					}
				}
			}
		}
		if f := v.FieldByName("Attrs"); f.IsValid() && f.Type() == reflect.TypeOf([]syntax.Attr(nil)) && !g.ck.in.cfgAttrs(f.Interface().([]syntax.Attr)) {
			return // stripped by cfg: feature gates apply after expansion
		}
		if f := v.FieldByName("Pos"); f.IsValid() && f.Type() == reflect.TypeOf(syntax.Pos{}) {
			if p := f.Interface().(syntax.Pos); p.Line > 0 {
				g.pos = p
			}
		}
		retSlot := ""
		switch v.Type() {
		case reflect.TypeOf(syntax.FnSig{}), reflect.TypeOf(syntax.FnPtrType{}), reflect.TypeOf(syntax.ClosureExpr{}):
			retSlot = "Ret"
		case reflect.TypeOf(syntax.GenericArgs{}):
			retSlot = "Output"
		}
		for i := 0; i < v.NumField(); i++ {
			if !v.Type().Field(i).IsExported() {
				continue
			}
			g.walk(v.Field(i), v.Type().Field(i).Name == retSlot, ctx)
		}
	}
}

// node checks one AST node; it returns true when its children were walked
// already (with a changed context).
func (g *gateWalker) node(n any, neverOK bool, ctx *gateCtx) bool {
	if e, ok := n.(syntax.Expr); ok {
		if pos, ok := g.exprAttrs[e]; ok {
			g.report(pos, "attributes on expressions are experimental")
		}
	}
	switch n := n.(type) {
	case *syntax.NeverType:
		if !neverOK {
			g.report(syntax.Pos{}, "the `!` type is experimental")
		}
	case *syntax.PathType:
		if fnFamilyAngle(n.Path) {
			g.report(n.Path.Pos, "the precise format of `Fn`-family traits' type parameters is subject to change")
		}
	case *syntax.ClosureExpr:
		if n.Binder {
			g.report(n.Pos, "`for<...>` binders for closures are experimental")
		}
	case *syntax.FnItem:
		*ctx = gateNone // items in a body are not impl or extern items
	case *syntax.FnSig:
		g.abi(n.ABI)
	case *syntax.FnPtrType:
		g.abi(n.ABI)
	case *syntax.ExternBlockItem:
		g.abi(n.ABI)
		g.walk(reflect.ValueOf(n.Attrs), false, *ctx)
		for _, it := range n.Items {
			g.walk(reflect.ValueOf(&it).Elem(), false, gateExtern)
		}
		return true
	case *syntax.TraitItem:
		if n.Auto {
			g.report(n.Pos, "auto traits are experimental and possibly buggy")
		}
		if n.Alias {
			g.report(n.Pos, "trait aliases are experimental")
		}
	case *syntax.ImplItem:
		if n.Const {
			g.report(n.Pos, "const trait impls are experimental")
		}
		inner := gateInherentImpl
		if n.Trait != nil {
			inner = gateTraitImpl
		}
		g.walk(reflect.ValueOf(n.Attrs), false, *ctx)
		g.walk(reflect.ValueOf(&n.Generics).Elem(), false, *ctx)
		g.walk(reflect.ValueOf(&n.SelfTy).Elem(), false, *ctx)
		if n.Trait != nil {
			g.walk(reflect.ValueOf(n.Trait), false, *ctx)
		}
		for _, it := range n.Items {
			g.walk(reflect.ValueOf(&it).Elem(), false, inner)
		}
		return true
	case *syntax.TypeAliasItem:
		switch {
		case *ctx == gateExtern:
			g.report(n.Pos, "extern types are experimental")
		case *ctx == gateInherentImpl:
			g.report(n.Pos, "inherent associated types are unstable")
		case n.Type != nil && hasImplTrait(n.Type):
			if *ctx == gateTraitImpl {
				g.report(n.Pos, "`impl Trait` in associated types is unstable")
			} else {
				g.report(n.Pos, "`impl Trait` in type aliases is unstable")
			}
		}
		*ctx = gateNone
	case *syntax.ConstItem:
		if len(n.Generics.Params) > 0 || len(n.Generics.Where) > 0 {
			g.report(n.Pos, "generic const items are experimental")
		}
	case *syntax.BlockExpr:
		if n.Try {
			g.report(n.Pos, "`try` expression is experimental")
		}
	case *syntax.YieldExpr:
		g.report(n.Pos, "yield syntax is experimental")
	case *syntax.BoxPat:
		g.report(syntax.Pos{}, "box pattern syntax is experimental")
	case *syntax.MacroCall:
		if n.Path != nil && len(n.Path.Segments) == 1 && n.Path.Segments[0].Name == "cfg" {
			g.cfgTokens(n.Pos, n.Tokens)
		}
	}
	return false
}

// fnFamilyAngle reports whether a trait path names Fn, FnMut or FnOnce
// without the parenthesized sugar (`Fn<(u8,)>`, a bare `dyn Fn`).
func fnFamilyAngle(p *syntax.Path) bool {
	if p == nil || len(p.Segments) == 0 {
		return false
	}
	s := p.Segments[len(p.Segments)-1]
	switch s.Name {
	case "Fn", "FnMut", "FnOnce":
		return s.Args == nil || !s.Args.Paren
	}
	return false
}

func (g *gateWalker) abi(abi string) {
	if gatedABIs[abi] {
		g.report(syntax.Pos{}, "the extern %q ABI is experimental and subject to change", abi)
	}
}

func (g *gateWalker) attr(a syntax.Attr) {
	switch {
	case strings.HasPrefix(a.Path, "rustc_"):
		g.report(a.Pos, "use of an internal attribute")
	case gatedAttrs[a.Path]:
		g.report(a.Pos, "the `%s` attribute is an experimental feature", a.Path)
	case a.Path == "repr":
		for _, t := range a.Tokens {
			if t.Kind == syntax.Ident && t.Text == "simd" {
				g.report(a.Pos, "SIMD types are experimental and possibly buggy")
			}
		}
	case a.Path == "cfg" || a.Path == "cfg_attr":
		g.cfgTokens(a.Pos, a.Tokens)
	}
}

// cfgTokens reports unstable predicates in a cfg expression.
func (g *gateWalker) cfgTokens(pos syntax.Pos, toks []syntax.Token) {
	for _, t := range toks {
		if t.Kind == syntax.Ident && gatedCfgs[t.Text] {
			g.report(pos, "`cfg(%s)` is experimental and subject to change", t.Text)
			return
		}
	}
}
