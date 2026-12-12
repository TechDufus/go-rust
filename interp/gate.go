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
	"custom": true, "wasm": true, "rust-invalid": true, "llvm-intrinsic": true,
}

// featureGates reports E0658 for uses of unstable features in the crate.
func (ck *checker) featureGates(f *syntax.File) {
	for _, a := range f.Attrs {
		if a.Inner && a.Path == "feature" {
			return
		}
	}
	// Syntax gated before cfg-stripping is reported even in #[cfg(false)] code.
	for _, gt := range f.Gates {
		ck.errorf(gt.Pos, "E0658", "%s", gt.Msg)
	}
	for _, gt := range ck.in.g.macroGates {
		ck.errorf(gt.Pos, "E0658", "%s", gt.Msg)
	}
	g := &gateWalker{ck: ck, seen: map[uintptr]bool{}, exprAttrs: f.ExprAttrs, macroInput: map[syntax.Pos]bool{}}
	g.walk(reflect.ValueOf(f), gateNone)
	for _, it := range ck.expandedItems {
		for _, a := range itemAttrs(it) {
			switch {
			case strings.HasPrefix(a.Path, "rustc_") || a.Path == "pattern_complexity_limit":
				g.report(attrNamePos(a), "use of an internal attribute")
			case a.Path == "lang":
				g.report(attrNamePos(a), "lang items are subject to change")
			case a.Path == "allow_internal_unsafe" || a.Path == "allow_internal_unstable":
				g.report(attrNamePos(a), "the `%s` attribute is an experimental feature", a.Path)
			case gatedAttrs[a.Path]:
				g.report(a.Pos, "the `%s` attribute is an experimental feature", a.Path)
			}
		}
	}
	ck.unstableImports()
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
	// implSelf is the self type of the impl whose items are being walked.
	implSelf syntax.Type
	// inConst is true while walking inside a const fn, const item, static
	// item, or const block (for gating `?` in const contexts).
	inConst bool
	// macroInput marks the attributes following an attribute macro on the
	// same item: they are the macro's input (`#[zerovec::derive(Debug)]` after
	// `#[zerovec::make_ule(..)]`), consumed before any resolution.
	macroInput map[syntax.Pos]bool
}

func (g *gateWalker) report(pos syntax.Pos, format string, args ...any) {
	if pos.Line == 0 {
		pos = g.pos
	}
	g.ck.errorf(pos, "E0658", format, args...)
}

// walk visits v.
func (g *gateWalker) walk(v reflect.Value, ctx gateCtx) {
	switch v.Kind() {
	case reflect.Interface:
		if !v.IsNil() {
			g.walk(v.Elem(), ctx)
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
				// Stripped by cfg: feature gates apply after expansion, but
				// the cfg predicates themselves are gated while evaluated.
				for _, a := range f.Interface().([]syntax.Attr) {
					if a.Path == "cfg" || a.Path == "cfg_attr" {
						g.attr(a)
					}
				}
				return
			}
			if f := v.Elem().FieldByName("Attrs"); f.IsValid() && f.Type() == reflect.TypeOf([]syntax.Attr(nil)) {
				attrs := f.Interface().([]syntax.Attr)
				for i, a := range attrs {
					// Through a re-export too: `zerovec::make_ule` is
					// zerovec_derive's `make_ule`.
					if g.ck.in.g.procMacroAttrs[a.Path] != nil || g.ck.in.g.procMacroAttrs[a.Path[strings.LastIndex(a.Path, ":")+1:]] != nil {
						for _, b := range attrs[i+1:] {
							// A synthesized attribute (no position) would
							// collide with every other one: keep judging it.
							if b.Pos.Line > 0 {
								g.macroInput[b.Pos] = true
							}
						}
						break
					}
				}
			}
		}
		if v.CanInterface() && g.node(v.Interface(), &ctx) {
			return
		}
		g.walk(v.Elem(), ctx)
		return
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			g.walk(v.Index(i), ctx)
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
			case syntax.Bound:
				if x.Trait != nil && fnFamilyAngle(x.Trait) {
					g.report(x.Trait.Pos, "the precise format of `Fn`-family traits' type parameters is subject to change")
				}
			case syntax.FnSig:
				g.fnSig(&x)
			}
			if f := v.FieldByName("ForTyPos"); f.IsValid() && f.Type() == reflect.TypeOf(syntax.Pos{}) {
				if pos := f.Interface().(syntax.Pos); pos.Line > 0 {
					g.report(pos, "only lifetime parameters can be used in this context")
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
		for i := 0; i < v.NumField(); i++ {
			fd := v.Type().Field(i)
			// Inferred / DynArgs hold the checker's types, not source.
			if !fd.IsExported() || fd.Name == "Inferred" || fd.Name == "DynArgs" {
				continue
			}
			g.walk(v.Field(i), ctx)
		}
	}
}

// node checks one AST node; it returns true when its children were walked
// already (with a changed context).
func (g *gateWalker) node(n any, ctx *gateCtx) bool {
	if e, ok := n.(syntax.Expr); ok {
		if pos, ok := g.exprAttrs[e]; ok {
			g.report(pos, "attributes on expressions are experimental")
		}
	}
	switch n := n.(type) {
	case *syntax.Path:
		segs := make([]string, len(n.Segments))
		for i, s := range n.Segments {
			segs[i] = s.Name
		}
		if !n.Global && n.QSelf == nil {
			g.ck.unstableStdPath(segs, n.Pos, nil)
		}
	case *syntax.PathType:
		if fnFamilyAngle(n.Path) {
			g.report(n.Path.Pos, "the precise format of `Fn`-family traits' type parameters is subject to change")
		}
	case *syntax.ClosureExpr:
		if n.Binder {
			g.report(n.BinderPos, "`for<...>` binders for closures are experimental")
		}
		if g.inConst {
			savedConst := g.inConst
			g.inConst = false
			g.walk(reflect.ValueOf(n.Params), gateNone)
			g.walk(reflect.ValueOf(&n.Ret).Elem(), gateNone)
			g.walk(reflect.ValueOf(&n.Body).Elem(), gateNone)
			g.inConst = savedConst
			return true
		}
	case *syntax.FnItem:
		if n.Default {
			g.report(n.Pos, "specialization is experimental")
		}
		savedConst := g.inConst
		g.inConst = n.Sig.Const
		g.pos = n.Pos
		g.walk(reflect.ValueOf(n.Attrs), gateNone)
		g.walk(reflect.ValueOf(&n.Sig).Elem(), gateNone)
		if n.Body != nil {
			g.walk(reflect.ValueOf(n.Body), gateNone)
		}
		g.inConst = savedConst
		return true
	case *syntax.Macro2Item:
		g.report(n.Pos, "`macro` is experimental")
	case *syntax.FnPtrType:
		g.abi(n.ABI, n.ABIPos)
	case *syntax.ExternBlockItem:
		g.abi(n.ABI, n.ABIPos)
		g.walk(reflect.ValueOf(n.Attrs), *ctx)
		for _, it := range n.Items {
			if f, ok := it.(*syntax.FnItem); ok && strings.HasPrefix(attrString(f.Attrs, "link_name"), "llvm.") {
				g.report(f.Pos, "linking to LLVM intrinsics is experimental")
			}
			g.walk(reflect.ValueOf(&it).Elem(), gateExtern)
		}
		return true
	case *syntax.TraitItem:
		if n.Auto {
			g.report(n.Pos, "auto traits are experimental and possibly buggy")
		}
		if n.Alias {
			g.report(n.Pos, "trait aliases are experimental")
		}
		for _, it := range n.Items {
			if ta, ok := it.(*syntax.TypeAliasItem); ok && ta.Type != nil {
				g.report(ta.Pos, "associated type defaults are unstable")
			}
		}
	case *syntax.StructItem:
		if n.Union && reprHas(n.Attrs, "transparent") {
			g.report(n.Pos, "transparent unions are unstable")
		}
	case *syntax.SlicePat:
		for _, el := range n.Elems {
			if pos, ok := halfOpenRangePat(el); ok {
				g.report(pos, "`X..` patterns in slices are experimental")
			}
		}
	case *syntax.MacroRulesItem:
		for _, r := range n.Rules {
			g.metavarExprs(r.Matcher)
			g.metavarExprs(r.Body)
			for i := 0; i+3 < len(r.Matcher); i++ {
				if r.Matcher[i].Is("$") && r.Matcher[i+1].Kind == syntax.Ident && r.Matcher[i+2].Is(":") && r.Matcher[i+3].Kind == syntax.Ident && !r.Matcher[i+3].Raw && r.Matcher[i+3].Text == "guard" {
					g.report(r.Matcher[i].Pos, "`guard` fragments in macro are unstable")
					i += 3
				}
			}
		}
	case *syntax.ImplItem:
		if n.Const {
			g.report(n.Pos, "const trait impls are experimental")
		}
		if n.Default {
			g.report(n.Pos, "specialization is experimental")
		}
		if n.Negative {
			g.report(n.NegPos, "negative impls are experimental")
		}
		inner := gateInherentImpl
		if n.Trait != nil {
			inner = gateTraitImpl
		}
		g.walk(reflect.ValueOf(n.Attrs), *ctx)
		g.walk(reflect.ValueOf(&n.Generics).Elem(), *ctx)
		g.walk(reflect.ValueOf(&n.SelfTy).Elem(), *ctx)
		if n.Trait != nil {
			g.walk(reflect.ValueOf(n.Trait), *ctx)
		}
		saved := g.implSelf
		g.implSelf = n.SelfTy
		for _, it := range n.Items {
			g.walk(reflect.ValueOf(&it).Elem(), inner)
		}
		g.implSelf = saved
		return true
	case *syntax.TypeAliasItem:
		switch {
		case n.Default:
			g.report(n.Pos, "specialization is experimental")
		case *ctx == gateExtern:
			g.report(n.Pos, "extern types are experimental")
		case *ctx == gateInherentImpl:
			g.report(n.Pos, "inherent associated types are unstable")
		case n.Type != nil && hasImplTrait(n.Type):
			pos := firstImplTrait(n.Type)
			if pos.Line == 0 {
				pos = n.Pos
			}
			if *ctx == gateTraitImpl {
				g.report(pos, "`impl Trait` in associated types is unstable")
			} else {
				g.report(pos, "`impl Trait` in type aliases is unstable")
			}
		}
		*ctx = gateNone
	case *syntax.ConstItem:
		if n.Default {
			g.report(n.Pos, "specialization is experimental")
		}
		if len(n.Generics.Params) > 0 || len(n.Generics.Where) > 0 {
			g.report(n.Pos, "generic const items are experimental")
		}
		savedConst := g.inConst
		g.inConst = true
		g.walk(reflect.ValueOf(n.Attrs), gateNone)
		g.walk(reflect.ValueOf(&n.Generics).Elem(), gateNone)
		g.walk(reflect.ValueOf(&n.Type).Elem(), gateNone)
		g.walk(reflect.ValueOf(&n.Value).Elem(), gateNone)
		g.inConst = savedConst
		return true
	case *syntax.StaticItem:
		savedConst := g.inConst
		g.inConst = true
		g.walk(reflect.ValueOf(n.Attrs), gateNone)
		g.walk(reflect.ValueOf(&n.Type).Elem(), gateNone)
		g.walk(reflect.ValueOf(&n.Value).Elem(), gateNone)
		g.inConst = savedConst
		return true
	case *syntax.BlockExpr:
		if n.Try {
			g.report(n.Pos, "`try` expression is experimental")
		}
		if n.Const {
			savedConst := g.inConst
			g.inConst = true
			g.walk(reflect.ValueOf(n.Stmts), gateNone)
			g.inConst = savedConst
			return true
		}
	case *syntax.TryExpr:
		if g.inConst {
			g.report(leftmost(n.X).ExprPos(), "`?` is not allowed in constant functions")
		}
	case *syntax.StructExpr:
		if n.Path != nil && n.Path.QSelf != nil {
			g.report(n.Path.Pos, "usage of qualified paths in this context is experimental")
		}
	case *syntax.StructPat:
		if n.Path != nil && n.Path.QSelf != nil {
			g.report(n.Path.Pos, "usage of qualified paths in this context is experimental")
		}
	case *syntax.TupleStructPat:
		if n.Path != nil && n.Path.QSelf != nil {
			g.report(n.Path.Pos, "usage of qualified paths in this context is experimental")
		}
	case *syntax.YieldExpr:
		g.report(n.Pos, "yield syntax is experimental")
	case *syntax.BoxPat:
		g.report(syntax.Pos{}, "box pattern syntax is experimental")
	case *syntax.MacroCall:
		if isUnstableStdMacroPath(n.Path) {
			g.report(n.Path.Pos, "use of unstable library feature: macro `%s`", pathText(n.Path))
		}
		if n.Path != nil && len(n.Path.Segments) == 1 && n.Path.Segments[0].Name == "cfg" {
			g.cfgTokens(n.Pos, n.Tokens)
		}
		if p := n.Path; p != nil && len(p.Segments) == 1 && unstableMacros[p.Segments[0].Name] && g.ck.in.g.main.Root.Macros[p.Segments[0].Name] == nil {
			g.report(p.Pos, "`%s` is not stable enough for use and is subject to change", p.Segments[0].Name)
		}
		// An unstable builtin macro in the arguments of a std macro.
		if p := n.Path; p != nil && len(p.Segments) == 1 && stdArgMacros[p.Segments[0].Name] && g.ck.in.g.main.Root.Macros[p.Segments[0].Name] == nil {
			for i, t := range n.Tokens {
				if t.Kind == syntax.Ident && unstableMacros[t.Text] && i+1 < len(n.Tokens) && n.Tokens[i+1].Is("!") && (i == 0 || !n.Tokens[i-1].Is("$")) && g.ck.in.g.main.Root.Macros[t.Text] == nil {
					g.report(t.Pos, "`%s` is not stable enough for use and is subject to change", t.Text)
				}
			}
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

func (g *gateWalker) abi(abi string, pos syntax.Pos) {
	switch {
	case abi == "llvm-intrinsic":
		g.report(pos, "the extern %q ABI is an implementation detail and perma-unstable", abi)
	case gatedABIs[abi]:
		g.report(pos, "the extern %q ABI is experimental and subject to change", abi)
	}
}

func (g *gateWalker) attr(a syntax.Attr) {
	if g.macroInput[a.Pos] {
		return
	}
	switch {
	case strings.HasPrefix(a.Path, "rustc_") || a.Path == "pattern_complexity_limit":
		g.report(attrNamePos(a), "use of an internal attribute")
	case a.Path == "may_dangle":
		g.report(attrNamePos(a), "the `may_dangle` attribute has unstable semantics and may be removed in the future")
	case a.Path == "lang":
		g.report(attrNamePos(a), "lang items are subject to change")
	case a.Path == "allow_internal_unsafe" || a.Path == "allow_internal_unstable":
		g.report(attrNamePos(a), "the `%s` attribute is an experimental feature", a.Path)
	case a.Path == "crate_type":
		if attrString([]syntax.Attr{a}, "crate_type") == "sdylib" {
			g.report(a.Pos, "the `sdylib` crate type is unstable")
		}
	case gatedAttrs[a.Path]:
		g.report(a.Pos, "the `%s` attribute is an experimental feature", a.Path)
	case a.Path == "derive":
		for i, t := range a.Tokens {
			// A bare name only: `derive_more::From` is another crate's.
			qualified := i > 0 && a.Tokens[i-1].Is("::") || i+1 < len(a.Tokens) && a.Tokens[i+1].Is("::")
			if f := unstableDerives[t.Text]; t.Kind == syntax.Ident && f != "" && !qualified && !g.ck.importsName(t.Text) {
				g.report(t.Pos, "use of unstable library feature `%s`", f)
			}
		}
	case unstableAttrs[a.Path] != "":
		pos := attrNamePos(a)
		g.report(pos, "use of unstable library feature `%s`", unstableAttrs[a.Path])
	case a.Path == "repr":
		for _, t := range a.Tokens {
			if t.Kind == syntax.Ident && t.Text == "simd" {
				g.report(t.Pos, "SIMD types are experimental and possibly buggy")
			}
		}
	case a.Path == "cfg" || a.Path == "cfg_attr":
		g.cfgTokens(a.Pos, a.Tokens)
	case a.Path == "used" || a.Path == "link" || a.Path == "doc":
		g.attrListGates(a)
	case !strings.Contains(a.Path, "::") && a.Path != "" && !builtinAttrs[a.Path] && g.ck.in.g.procMacroAttrs[a.Path] == nil && !g.ck.in.g.procMacroHelpers[a.Path]:
		g.ck.errorf(attrNamePos(a), "", "cannot find attribute `%s` in this scope", a.Path)
	case strings.Contains(a.Path, "::"):
		g.attrPath(a)
	}
}

// attrNamePos is the position of an attribute's name, after `#[` (`#![`),
// where rustc points for most attribute errors.
func attrNamePos(a syntax.Attr) syntax.Pos {
	if a.NamePos.Line > 0 {
		return a.NamePos
	}
	pos := a.Pos
	pos.Col += 2
	if a.Inner {
		pos.Col++
	}
	return pos
}

// toolAttrs are the tools whose attributes (`#[rustfmt::skip]`) need no
// declaration.
var toolAttrs = map[string]bool{
	"rustfmt": true, "clippy": true, "diagnostic": true, "rust_analyzer": true, "miri": true, "rustdoc": true,
}

// attrPath reports E0433 for a multi-segment attribute path whose head is
// neither a tool nor a crate: an unknown module, or a module of the crate
// (which cannot define attribute macros) lacking the next segment.
func (g *gateWalker) attrPath(a syntax.Attr) {
	if g.ck.in.g.procMacroAttrs[a.Path] != nil {
		return
	}
	segs := strings.Split(a.Path, "::")
	first := segs[0]
	switch first {
	case "std", "core":
		if len(segs) == 2 {
			switch segs[1] {
			case "bench", "test", "global_allocator", "test_case":
				pos := attrNamePos(a)
				pos.Col += int32(len(first) + 2)
				g.ck.errorf(pos, "E0433", "cannot find `%s` in `%s`", segs[1], first)
			}
		}
		return
	case "", "alloc", "crate", "self", "super":
		return
	}
	if toolAttrs[first] {
		return
	}
	pos := attrNamePos(a)
	ck := g.ck
	switch m := ck.in.lookupName(ck.mod, first, nsType).(type) {
	case nil:
		ck.errorf(pos, "E0433", "cannot find module or crate `%s` in this scope", first)
	case *Module:
		if len(m.Globs) > 0 || moduleHas(m, segs[1]) {
			return
		}
		pos.Col += int32(len(first) + 2)
		ck.errorf(pos, "E0433", "cannot find `%s` in `%s`", segs[1], first)
	}
}

// builtinAttrs are the attributes stable rustc knows without a feature or
// a proc-macro crate: built-in attributes and attribute macros, and the
// helper attributes of built-in derives. Paths with `::` are tool
// attributes (rustfmt::, clippy::, diagnostic::) and are not judged.
var builtinAttrs = map[string]bool{
	"cfg": true, "cfg_attr": true, "test": true, "ignore": true, "should_panic": true,
	"bench": true, "derive": true, "automatically_derived": true, "macro_export": true,
	"macro_use": true, "macro_escape": true, "path": true, "no_std": true,
	"no_implicit_prelude": true, "allow": true, "warn": true, "deny": true, "forbid": true,
	"expect": true, "must_use": true, "deprecated": true, "doc": true, "inline": true,
	"cold": true, "no_builtins": true, "no_mangle": true, "export_name": true,
	"link_section": true, "used": true, "link": true, "link_name": true,
	"link_ordinal": true, "no_link": true, "repr": true, "crate_name": true,
	"crate_type": true, "recursion_limit": true, "type_length_limit": true,
	"windows_subsystem": true, "no_main": true, "non_exhaustive": true,
	"track_caller": true, "target_feature": true, "instruction_set": true,
	"feature": true, "global_allocator": true, "panic_handler": true,
	"proc_macro": true, "proc_macro_derive": true, "proc_macro_attribute": true,
	"debugger_visualizer": true, "collapse_debuginfo": true, "naked": true,
	"default": true, "pointee": true, "unsafe": true, "start": true, "plugin": true,
	"plugin_registrar": true, "test_case": true, "test_runner": true,
	"reexport_test_harness_main": true, "no_sanitize": true, "sanitize": true,
	"cfg_eval": true, "derive_const": true, "alloc_error_handler": true,
	"define_opaque": true, "align": true, "loop_match": true, "const_continue": true,
	"pattern_complexity_limit": true, "type_const": true, "crate_id": true,
	"no_start": true, "unwind": true, "pin_v2": true, "ffi_returns_twice": true,
}

// cfgTokens reports unstable predicates in a cfg expression, at the
// predicate's name as rustc does (pos when tokens carry no position).
func (g *gateWalker) cfgTokens(pos syntax.Pos, toks []syntax.Token) {
	for i, t := range toks {
		if t.Kind != syntax.Ident {
			continue
		}
		at := t.Pos
		if at.Line == 0 {
			at = pos
		}
		if gatedCfgs[t.Text] {
			g.report(at, "`cfg(%s)` is experimental and subject to change", t.Text)
			return
		}
		if t.Text == "target" && i+1 < len(toks) && toks[i+1].Is("(") {
			g.report(at, "compact `cfg(target(..))` is experimental and subject to change")
			return
		}
	}
}
