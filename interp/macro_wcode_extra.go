package interp

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// recordLoadErr records a compile error discovered during load-time macro
// expansion recovery, deduplicating identical entries.
func (in *Interp) recordLoadErr(pos syntax.Pos, code, msg string) {
	e := CheckError{Pos: pos, Code: code, Msg: msg}
	for _, x := range in.g.loadErrs {
		if x == e {
			return
		}
	}
	in.g.loadErrs = append(in.g.loadErrs, e)
}

// isRootMainFile reports whether f is a standalone crate root with a top-level
// `fn main` and no out-of-line modules or external crate declarations.
// Scoped item-macro recovery during `gorust check` is limited to such files
// so partial crates.io library files with missing external items are untouched.
func (in *Interp) isRootMainFile(f *syntax.File) bool {
	if f == nil || !in.cfgAttrs(f.Attrs) {
		return false
	}
	hasMain := false
	for _, it := range f.Items {
		if !in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		if fn, ok := it.(*syntax.FnItem); ok && fn.Name == "main" && !hasAttr(fn.Attrs, "test") {
			hasMain = true
			break
		}
	}
	if !hasMain {
		return false
	}
	hasExternal := false
	visitSyntax(f, func(n any) bool {
		switch it := n.(type) {
		case *syntax.ModItem:
			if in.cfgAttrs(it.Attrs) && !it.Inline {
				hasExternal = true
				return false
			}
		case *syntax.ExternCrateItem:
			if in.cfgAttrs(it.Attrs) && it.Name != "std" && it.Name != "core" && it.Name != "alloc" && it.Name != "self" {
				hasExternal = true
				return false
			}
		}
		return !hasExternal
	})
	return !hasExternal
}

// isCargoBuildEnvErr reports whether an `include!`/`env!` failure mentions a
// standard Cargo build environment variable (e.g. `OUT_DIR`, `CARGO_*`).
// Recovering those would leave generated items missing on real crates.io files.
func isCargoBuildEnvErr(msg string) bool {
	if strings.Contains(msg, "`CARGO_") {
		return true
	}
	for _, v := range []string{"`OUT_DIR`", "`TARGET`", "`HOST`", "`OPT_LEVEL`", "`PROFILE`", "`DEBUG`", "`NUM_JOBS`", "`RUSTC`"} {
		if strings.Contains(msg, v) {
			return true
		}
	}
	return false
}

// expandItemMacroRecover expands an item-position macro during crate loading.
// Under `gorust check` on a standalone root-main file, it recovers errors from
// local `macro_rules!`, `compile_error!`, and non-Cargo `include!` invocations
// so subsequent checks (typecheck, resolve, feature gates) still run.
// Unresolved macros (`cannot find macro`) are NEVER recovered here.
func (in *Interp) expandItemMacroRecover(mac *syntax.MacroCall, m *Module) (items []syntax.Item) {
	if !in.g.recoverParse || !in.g.recoverItemMacros {
		return in.expandItemMacro(mac, m)
	}
	md := in.findMacro(mac.Path, m)
	if md == nil {
		return in.expandItemMacro(mac, m)
	}
	isLocalUser := md.builtin == "" && md.mod != nil && md.mod.Crate != in.g.std
	isCompileErr := md.builtin == "compile_error"
	isInclude := md.builtin == "include"
	if !isLocalUser && !isCompileErr && !isInclude {
		return in.expandItemMacro(mac, m)
	}
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		ce, ok := r.(*CompileError)
		if !ok || ce.Fatal || ce.Opaque {
			panic(r)
		}
		if isInclude && isCargoBuildEnvErr(ce.Msg) {
			panic(r)
		}
		in.recordLoadErr(ce.Pos, ce.Code, ce.Msg)
		in.g.macroCache[mac] = []syntax.Item(nil)
		items = nil
	}()
	return in.expandItemMacro(mac, m)
}

// recoverItemsFromToks salvages valid top-level items from a macro expansion
// whose full token stream failed to parse (e.g. a malformed third struct after
// two valid ones), splitting at top-level `;` and `}` boundaries.
func recoverItemsFromToks(file string, toks []syntax.Token) []syntax.Item {
	var out []syntax.Item
	depth := 0
	start := 0
	for i, t := range toks {
		if t.Kind == syntax.Punct {
			switch t.Text {
			case "(", "[", "{":
				depth++
			case ")", "]":
				if depth > 0 {
					depth--
				}
			case "}":
				if depth > 0 {
					depth--
				}
				if depth == 0 {
					chunk := toks[start : i+1]
					if items, err := syntax.NewParser(file, chunk).ParseItemsAll(); err == nil {
						out = append(out, items...)
					}
					start = i + 1
				}
			case ";":
				if depth == 0 {
					chunk := toks[start : i+1]
					if items, err := syntax.NewParser(file, chunk).ParseItemsAll(); err == nil {
						out = append(out, items...)
					}
					start = i + 1
				}
			}
		}
	}
	return out
}

// sanitizeFnPtrPatInterps handles `:pat` interpolated fragments placed in
// function-pointer type parameters (`fn($pat: T)`):
//   - A plain identifier or `_` pattern is unwrapped so `syntax.Parser` parses
//     `fn(good_pat: T)` cleanly.
//   - Any non-trivial pattern (`(a, b)`, `mut x`, `ref x`, etc.) emits E0561
//     ("patterns aren't allowed in function pointer types"); under check
//     recovery it is replaced with `_` so sibling items still parse and check.
func (in *Interp) sanitizeFnPtrPatInterps(toks []syntax.Token) []syntax.Token {
	hasPatInterp := false
	for _, t := range toks {
		if t.Kind == syntax.Interp && (t.FragKind == "pat" || t.FragKind == "pat_param") {
			hasPatInterp = true
			break
		}
	}
	if !hasPatInterp {
		return toks
	}
	// Mark indices inside `fn(...)` parameter lists where a `:pat` interp
	// precedes `:` at param-list depth 0.
	var replacements map[int][]syntax.Token
	for i := 0; i+2 < len(toks); i++ {
		if !toks[i].Is("fn") || !toks[i+1].Is("(") {
			continue
		}
		end := groupEnd(toks, i+1)
		if end <= i+1 || end >= len(toks) {
			continue
		}
		// Walk comma-separated parameters inside toks[i+2 : end].
		j := i + 2
		for j < end {
			// Skip leading outer attributes `#[...]`.
			for j+1 < end && toks[j].Is("#") && toks[j+1].Is("[") {
				j = groupEnd(toks, j+1) + 1
			}
			if j+1 < end && toks[j].Kind == syntax.Interp && (toks[j].FragKind == "pat" || toks[j].FragKind == "pat_param") && toks[j+1].Is(":") {
				t := toks[j]
				if isSimpleFnPtrPat(t.Node) {
					if replacements == nil {
						replacements = map[int][]syntax.Token{}
					}
					if len(t.Orig) > 0 {
						replacements[j] = t.Orig
					} else {
						replacements[j] = []syntax.Token{{Kind: syntax.Ident, Text: "_", Pos: t.Pos}}
					}
				} else {
					if in.g.recoverParse {
						in.recordLoadErr(t.Pos, "E0561", "patterns aren't allowed in function pointer types")
						if replacements == nil {
							replacements = map[int][]syntax.Token{}
						}
						replacements[j] = []syntax.Token{{Kind: syntax.Ident, Text: "_", Pos: t.Pos}}
					} else {
						failCode(t.Pos, "E0561", "patterns aren't allowed in function pointer types")
					}
				}
			}
			// Advance to next top-level `,` inside the `fn(...)` parameter list.
			depth := 0
			for j < end {
				if isOpenDelim(toks[j]) {
					depth++
				} else if toks[j].Kind == syntax.Punct && (toks[j].Text == ")" || toks[j].Text == "]" || toks[j].Text == "}") {
					if depth > 0 {
						depth--
					}
				} else if toks[j].Is(",") && depth == 0 {
					j++
					break
				}
				j++
			}
		}
	}
	if len(replacements) == 0 {
		return toks
	}
	out := make([]syntax.Token, 0, len(toks))
	for i, t := range toks {
		if rep, ok := replacements[i]; ok {
			out = append(out, rep...)
		} else {
			out = append(out, t)
		}
	}
	return out
}

func isSimpleFnPtrPat(node any) bool {
	switch p := node.(type) {
	case *syntax.WildPat:
		return true
	case *syntax.IdentPat:
		return !p.Mut && !p.ByRef && p.Sub == nil
	}
	return false
}

// postLoadAbortErrors reports diagnostics that are 100% independent of any
// unexpanded macros when `loadCrate` aborts under `gorust check`:
//   - any errors already recorded in `in.g.loadErrs`
//   - feature gates already recorded in `in.g.macroGates` (when `#![feature]` is absent)
//   - invalid global visibility paths `pub(in ::...)` in edition 2018+ (which
//     name external crates and can never be satisfied by local macro items).
func (in *Interp) postLoadAbortErrors(f *syntax.File) []CheckError {
	var errs []CheckError
	add := func(pos syntax.Pos, code, msg string) {
		e := CheckError{Pos: pos, Code: code, Msg: msg}
		for _, x := range errs {
			if x == e {
				return
			}
		}
		errs = append(errs, e)
	}
	for _, e := range in.g.loadErrs {
		add(e.Pos, e.Code, e.Msg)
	}
	hasFeature := false
	for _, a := range f.Attrs {
		if a.Inner && a.Path == "feature" {
			hasFeature = true
			break
		}
	}
	if !hasFeature {
		for _, gt := range in.g.macroGates {
			add(gt.Pos, "E0658", gt.Msg)
		}
	}
	if in.cfgAttrs(f.Attrs) {
		checkGlobalVis := func(v syntax.Vis) {
			if !v.Pub || v.Path == nil || !v.Path.Global || len(v.Path.Segments) == 0 {
				return
			}
			first := v.Path.Segments[0].Name
			switch {
			case first == "crate" || first == "super":
				add(v.Path.Segments[0].Pos, "E0433", fmt.Sprintf("global paths cannot start with `%s`", first))
			case first == "std" || first == "core" || first == "alloc":
				add(v.Path.Pos, "E0742", "visibilities can only be restricted to ancestor modules")
			case in.g.edition == 0 || in.g.edition >= syntax.Edition2018:
				add(v.Path.Segments[0].Pos, "E0433", fmt.Sprintf("cannot find `%s` in the list of imported crates", first))
			}
		}
		visitSyntax(f, func(n any) bool {
			if it, ok := n.(syntax.Item); ok {
				if !in.cfgAttrs(itemAttrs(it)) {
					return false
				}
				checkGlobalVis(itemVis(it))
				if st, ok := it.(*syntax.StructItem); ok {
					for _, fld := range st.Fields {
						if in.cfgAttrs(fld.Attrs) {
							checkGlobalVis(fld.Vis)
						}
					}
				}
			}
			return true
		})
	}
	return errs
}

// checkMacroWcodeExtra runs macro-related static checks that complement
// checkCrate without false positives on partial crates.io files.
func (ck *checker) checkMacroWcodeExtra(c *Crate, f *syntax.File) {
	// 1. Flush any compile errors recovered during crate loading.
	for _, e := range ck.in.g.loadErrs {
		ck.errorf(e.Pos, e.Code, "%s", e.Msg)
	}
	// 2. Check foreign fn (E0130) and trait method (E0642) patterns in macro-expanded items.
	ck.checkExpandedItemPatterns()
	// 3. Check E0392 on structs/enums whose field types include MacroType nodes
	//    (skipped by unusedParams) when every such macro is known not to use the param.
	ck.checkMacroTypeUnusedParams(c, f)
	// 4. Check E0747 for unbraced macro invocations (`MacroType`) in const generic argument slots.
	ck.checkMacroConstGenericArgs(c, f)
}

func (ck *checker) checkExpandedItemPatterns() {
	for _, root := range ck.expandedItems {
		visitSyntax(root, func(n any) bool {
			if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
				return false
			}
			switch it := n.(type) {
			case *syntax.ExternBlockItem:
				for _, sub := range it.Items {
					fn, ok := sub.(*syntax.FnItem)
					if !ok || !ck.in.cfgAttrs(fn.Attrs) {
						continue
					}
					for _, p := range fn.Sig.Params {
						if !ck.in.cfgAttrs(p.Attrs) || p.Pat == nil {
							continue
						}
						switch pat := p.Pat.(type) {
						case *syntax.WildPat:
						case *syntax.IdentPat:
							if pat.Mut || pat.ByRef || pat.Sub != nil {
								ck.errorf(pat.Pos, "E0130", "patterns aren't allowed in foreign function declarations")
							}
						default:
							pos := patPosR3(p.Pat)
							if pos.Line == 0 {
								pos = fn.Pos
							}
							ck.errorf(pos, "E0130", "patterns aren't allowed in foreign function declarations")
						}
					}
				}
			case *syntax.TraitItem:
				ck.withLintAttrs(it.Attrs, func() {
					for _, sub := range it.Items {
						fn, ok := sub.(*syntax.FnItem)
						if !ok || !ck.in.cfgAttrs(fn.Attrs) {
							continue
						}
						ck.withLintAttrs(fn.Attrs, func() {
							for _, p := range fn.Sig.Params {
								if !ck.in.cfgAttrs(p.Attrs) || p.Pat == nil {
									continue
								}
								if fn.Body == nil {
									switch pat := p.Pat.(type) {
									case *syntax.WildPat:
									case *syntax.IdentPat:
										if pat.Mut || pat.ByRef || pat.Sub != nil {
											if ck.in.g.edition >= syntax.Edition2018 || ck.lintDenied("patterns_in_fns_without_body", p.Attrs) {
												ck.errorf(pat.Pos, "E0642", "patterns aren't allowed in functions without bodies")
											}
										}
									case *syntax.RefPat:
										if ck.in.g.edition >= syntax.Edition2018 || ck.lintDenied("patterns_in_fns_without_body", p.Attrs) {
											ck.errorf(pat.Pos, "E0642", "patterns aren't allowed in functions without bodies")
										}
									default:
										pos := patPosR3(p.Pat)
										if pos.Line == 0 {
											pos = fn.Pos
										}
										ck.errorf(pos, "E0642", "patterns aren't allowed in functions without bodies")
									}
								} else if ck.in.g.edition == syntax.Edition2015 {
									if ltIsDisallowed2015TraitPat(p.Pat) {
										ck.errorf(fn.Pos, "E0642", "patterns aren't allowed in methods without bodies")
									}
								}
							}
						})
					}
				})
			}
			return true
		})
	}
}

func (ck *checker) checkMacroTypeUnusedParams(c *Crate, f *syntax.File) {
	if f == nil || !ck.in.cfgAttrs(f.Attrs) {
		return
	}
	var walkItems func(items []syntax.Item, mod *Module)
	walkItems = func(items []syntax.Item, mod *Module) {
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			switch it := it.(type) {
			case *syntax.ModItem:
				if !it.Inline {
					continue
				}
				child, ok := mod.Types[it.Name].(*Module)
				if !ok {
					continue
				}
				walkItems(it.Items, child)
			case *syntax.StructItem:
				ck.checkMacroUnusedParamsDecl(&it.Generics, [][]syntax.Field{it.Fields}, mod)
			case *syntax.EnumItem:
				var fls [][]syntax.Field
				for _, v := range it.Variants {
					if ck.in.cfgAttrs(v.Attrs) {
						fls = append(fls, v.Fields)
					}
				}
				ck.checkMacroUnusedParamsDecl(&it.Generics, fls, mod)
			}
		}
	}
	walkItems(f.Items, c.Root)
}

func (ck *checker) checkMacroUnusedParamsDecl(g *syntax.Generics, fieldLists [][]syntax.Field, mod *Module) {
	if len(g.Params) == 0 {
		return
	}
	used := map[string]bool{}
	hasMacro := false
	opaqueMacro := false
	var walk func(v reflect.Value, depth int)
	walk = func(v reflect.Value, depth int) {
		if opaqueMacro || depth > 32 {
			return
		}
		switch v.Kind() {
		case reflect.Interface, reflect.Pointer:
			if v.IsNil() {
				return
			}
			if v.CanInterface() {
				if mt, ok := v.Interface().(*syntax.MacroType); ok {
					hasMacro = true
					md := ck.in.findMacro(mt.Mac.Path, mod)
					if md == nil {
						opaqueMacro = true
						return
					}
					if md.builtin != "" {
						if md.builtin == "cfg_select" || md.builtin == "include" {
							opaqueMacro = true
						}
						// Expression-only builtins (vec!, format!, etc.) cannot expand to a type.
						return
					}
					if cached, ok := ck.in.g.macroCache[mt.Mac]; ok {
						if exp, ok := cached.(syntax.Type); ok && exp != nil {
							walk(reflect.ValueOf(exp), depth+1)
						}
						return
					}
					var exp syntax.Type
					ck.quiet(func() { exp = ck.in.expandTypeMacro(mt.Mac, mod) })
					if exp != nil {
						walk(reflect.ValueOf(exp), depth+1)
					}
					return
				}
				if at, ok := v.Interface().(*syntax.ArrayType); ok {
					walk(reflect.ValueOf(at.Elem), depth+1)
					return
				}
			}
			walk(v.Elem(), depth+1)
		case reflect.Struct:
			if v.Type() == reflect.TypeOf(syntax.Pos{}) {
				return
			}
			for i := 0; i < v.NumField(); i++ {
				if v.Type().Field(i).IsExported() {
					walk(v.Field(i), depth+1)
				}
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i), depth+1)
			}
		case reflect.String:
			used[v.String()] = true
		}
	}
	for _, fs := range fieldLists {
		for _, fld := range fs {
			if ck.in.cfgAttrs(fld.Attrs) {
				walk(reflect.ValueOf(fld.Type), 0)
			}
		}
	}
	if !hasMacro || opaqueMacro || used["Self"] {
		return
	}
	for _, p := range g.Params {
		walk(reflect.ValueOf(p.Bounds), 0)
	}
	for _, w := range g.Where {
		walk(reflect.ValueOf(w.Bounds), 0)
		if pt, ok := w.Type.(*syntax.PathType); !ok || pt.Path == nil || len(pt.Path.Segments) != 1 || pt.Path.QSelf != nil || pt.Path.Segments[0].Args != nil {
			walk(reflect.ValueOf(w.Type), 0)
		}
	}
	if opaqueMacro {
		return
	}
	for _, p := range g.Params {
		if used[p.Name] || p.Pos.Line == 0 || p.Name == "'_" {
			continue
		}
		switch p.Kind {
		case syntax.TypeParam:
			ck.errorf(p.Pos, "E0392", "type parameter `%s` is never used", p.Name)
		case syntax.LifetimeParam:
			ck.errorf(p.Pos, "E0392", "lifetime parameter `%s` is never used", p.Name)
		}
	}
}

func (ck *checker) checkMacroConstGenericArgs(c *Crate, f *syntax.File) {
	if f == nil || !ck.in.cfgAttrs(f.Attrs) {
		return
	}
	savedMod := ck.mod
	defer func() { ck.mod = savedMod }()
	checkPath := func(path *syntax.Path, mod *Module) {
		if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
			return
		}
		ga := path.Segments[len(path.Segments)-1].Args
		if ga == nil || ga.Paren || len(ga.Args) == 0 {
			return
		}
		hasMacroArg := false
		for _, a := range ga.Args {
			if a.AssocName == "" {
				if _, ok := a.Type.(*syntax.MacroType); ok {
					hasMacroArg = true
					break
				}
			}
		}
		if !hasMacroArg {
			return
		}
		ck.mod = mod
		_, _, g := ck.userDecl(path)
		if g == nil {
			// Also check user functions (`foo::<mac!>()`) in value namespace.
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsValue, mod, nil) })
			if fd, ok := ent.(*FnDef); ok && fd.Mod != nil && fd.Mod.Crate == ck.in.g.main && fd.Item != nil {
				g = &fd.Item.Sig.Generics
			}
		}
		if g == nil {
			return
		}
		var params []syntax.GenericParamKind
		for _, p := range g.Params {
			if p.Kind == syntax.LifetimeParam {
				params = append(params, p.Kind)
			}
		}
		for _, p := range g.Params {
			if p.Kind != syntax.LifetimeParam {
				params = append(params, p.Kind)
			}
		}
		i := 0
		for _, a := range ga.Args {
			if a.AssocName != "" {
				continue
			}
			isLifetime := a.Lifetime != ""
			for i < len(params) && params[i] == syntax.LifetimeParam && !isLifetime {
				i++
			}
			if i >= len(params) {
				return
			}
			if mt, ok := a.Type.(*syntax.MacroType); ok && params[i] == syntax.ConstParam {
				pos := mt.Mac.Pos
				if cached, ok := ck.in.g.macroCache[mt.Mac]; ok {
					if exp, ok := cached.(syntax.Type); ok && exp != nil {
						if ep := typePos(exp); ep.Line > 0 {
							pos = ep
						}
					}
				}
				ck.errorf(pos, "E0747", "type provided when a constant was expected")
			}
			i++
		}
	}
	var walkMod func(items []syntax.Item, mod *Module)
	walkMod = func(items []syntax.Item, mod *Module) {
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			if mi, ok := it.(*syntax.ModItem); ok {
				if mi.Inline {
					if child, ok := mod.Types[mi.Name].(*Module); ok {
						walkMod(mi.Items, child)
					}
				}
				continue
			}
			visitSyntax(it, func(n any) bool {
				if sub, ok := n.(syntax.Item); ok && sub != it {
					if !ck.in.cfgAttrs(itemAttrs(sub)) {
						return false
					}
					if mi, ok := sub.(*syntax.ModItem); ok {
						if mi.Inline {
							if child, ok := mod.Types[mi.Name].(*Module); ok {
								walkMod(mi.Items, child)
							}
						}
						return false
					}
				}
				if p, ok := n.(*syntax.Path); ok {
					checkPath(p, mod)
				}
				return true
			})
		}
	}
	walkMod(f.Items, c.Root)
}
