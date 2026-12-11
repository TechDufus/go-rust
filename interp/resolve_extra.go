package interp

import (
	"slices"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Extra name-resolution, privacy, visibility, label, and item-kind checks:
//   - E0451: private field in struct/union literals, FRU, and patterns
//   - E0624: private inherent method, associated function, or associated const
//   - E0603: private items, restricted visibilities, Self tuple ctors, std::sys, re-exports
//   - E0426 / E0767: undeclared and unreachable loop/block labels (with macro hygiene)
//   - E0404 / E0573 / E0423 / E0425: item-kind and namespace resolution mismatches
//   - E0592: duplicate definitions in overlapping inherent impls
//   - E0601 / E0659: missing or ambiguous `main`, edition-2024 panic glob ambiguity
//   - E0432 / E0433: cyclic imports, macro path imports, missing extern crate `alloc`/`core`

// ---------------------------------------------------------------------------
// Crate-level entry point (called from checkCrate)

func (ck *checker) checkResolveExtra(c *Crate, f *syntax.File) {
	ck.checkEmptyUsePrivacy()
	ck.checkExtraImports()
	ck.checkReexportPrivacy()
	ck.checkOverlappingInherentImpls(f.Attrs)
	ck.checkMainEntry(c, f)
	ck.checkEdition2024PanicAmbiguity(f)
	ck.checkDeriveAbsolutePaths(f)
}

// selfContainedFile reports whether the file being checked appears to be a
// self-contained crate root rather than a standalone submodule or crate with
// external crate dependencies (such as a crates.io source file checked alone).
func (ck *checker) selfContainedFile() bool {
	if ck.file != nil && !ck.in.cfgAttrs(ck.file.Attrs) {
		return false
	}
	root := ck.in.g.main.Root
	for _, u := range ck.in.g.uses {
		if u.mod == nil || u.mod.Crate != ck.in.g.main {
			continue
		}
		p := u.path
		if len(p) > 0 && p[0] == "" {
			if len(p) >= 2 && p[1] != "std" && p[1] != "core" && p[1] != "alloc" && !ck.hasExternCrate(p[1]) {
				if ck.in.g.edition == 0 || ck.in.g.edition >= syntax.Edition2018 {
					return false // `use ::external_crate::...` in edition 2018+
				}
			}
			p = p[1:]
		}
		if len(p) == 0 {
			continue
		}
		switch p[0] {
		case "std", "core", "alloc":
			continue
		case "super":
			if u.mod == root {
				return false // `use super::...` at crate root -> standalone submodule file
			}
		case "crate":
			if len(p) >= 2 && root != nil {
				if root.Types[p[1]] == nil && root.Values[p[1]] == nil && root.Macros[p[1]] == nil {
					return false // `use crate::missing` -> submodule checked without lib.rs
				}
			}
		case "self":
			continue
		default:
			if root != nil && root.Types[p[0]] == nil && root.Macros[p[0]] == nil {
				if u.mod == nil || (u.mod.Types[p[0]] == nil && u.mod.Macros[p[0]] == nil) {
					return false
				}
			}
		}
	}
	return true
}

// hasRootMain reports whether the crate root defines a `main` function,
// distinguishing standalone binaries/test files from library submodules
// checked without their crate root `lib.rs`.
func (ck *checker) hasRootMain() bool {
	return ck.in.g.main != nil && ck.in.g.main.Root != nil && ck.in.g.main.Root.Values["main"] != nil
}

// ---------------------------------------------------------------------------
// Visibility helpers

// visAllows reports whether an item or field declared in defMod with visibility
// vis is visible from module from.
func (ck *checker) visAllows(from, defMod *Module, vis syntax.Vis) bool {
	if defMod == nil || from == nil {
		return true
	}
	defMod = realModule(defMod)
	from = realModule(from)
	if defMod == nil || from == nil || defMod.Crate != ck.in.g.main {
		return true
	}
	if !vis.Pub || vis.Scope == "self" {
		return from.within(defMod)
	}
	switch vis.Scope {
	case "":
		return true
	case "crate":
		return from.Crate == defMod.Crate
	case "super":
		if defMod.Parent == nil {
			return true
		}
		return from.within(realModule(defMod.Parent))
	default:
		if vis.Path == nil {
			return true
		}
		target := ck.resolveVisTarget(defMod, vis.Path)
		if target == nil {
			return true // conservative on unresolved visibility path
		}
		return from.within(target)
	}
}

// resolveVisTarget resolves the module named in `pub(in path)` from defMod.
func (ck *checker) resolveVisTarget(defMod *Module, path *syntax.Path) *Module {
	if path == nil || len(path.Segments) == 0 {
		return nil
	}
	segs := path.Segments
	var cur *Module
	i := 0
	switch {
	case path.Global:
		cur = defMod.Crate.Root
	case segs[0].Name == "crate":
		cur = defMod.Crate.Root
		i = 1
	case segs[0].Name == "self":
		cur = realModule(defMod)
		i = 1
	case segs[0].Name == "super":
		cur = realModule(defMod)
		for i < len(segs) && segs[i].Name == "super" {
			if cur == nil || cur.Parent == nil {
				return nil
			}
			cur = realModule(cur.Parent)
			i++
		}
	default:
		if defMod.Crate.Edition < syntax.Edition2018 {
			cur = defMod.Crate.Root
		} else {
			var ent any
			ck.quiet(func() { ent = ck.in.lookupName(defMod, segs[0].Name, nsType) })
			m, ok := ent.(*Module)
			if !ok {
				return nil
			}
			cur = m
			i = 1
		}
	}
	for ; i < len(segs) && cur != nil; i++ {
		var ent any
		ck.quiet(func() { ent = ck.in.lookupInModule(cur, segs[i].Name, nsType, map[*Module]bool{}) })
		m, ok := ent.(*Module)
		if !ok {
			return nil
		}
		cur = m
	}
	return cur
}

// fieldVis returns the declared syntax.Vis of field index idx on struct/union d.
func fieldVis(d *TypeDef, idx int) syntax.Vis {
	if d == nil || idx < 0 {
		return syntax.Vis{Pub: true}
	}
	if st, ok := d.Item.(*syntax.StructItem); ok && idx < len(st.Fields) {
		return st.Fields[idx].Vis
	}
	if idx < len(d.Fields) && d.Fields[idx].Private {
		return syntax.Vis{}
	}
	return syntax.Vis{Pub: true}
}

// fieldVisAllows reports whether field idx of struct/union d is visible from ck.mod.
func (ck *checker) fieldVisAllows(d *TypeDef, idx int) bool {
	if d == nil || d.Mod == nil || d.Mod.Crate != ck.in.g.main {
		return true
	}
	return ck.visAllows(ck.mod, d.Mod, fieldVis(d, idx))
}

// hasInaccessibleField reports whether tuple struct d has any field not visible from from.
func (ck *checker) hasInaccessibleField(d *TypeDef, from *Module) bool {
	if d == nil || d.Kind != TDStruct || d.SKind != syntax.TupleFields || d.Mod == nil || d.Mod.Crate != ck.in.g.main {
		return false
	}
	for i := range d.Fields {
		if !ck.visAllows(from, d.Mod, fieldVis(d, i)) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// E0451: Private fields in struct/union literals, FRU, and patterns

func (ck *checker) checkStructLitPrivacy(e *syntax.StructExpr, def *TypeDef, variant *VariantDef) {
	if variant != nil || def == nil {
		return
	}
	// Std native structs like Box {} and HashMap {} cannot be constructed with struct literal syntax.
	if def.Mod != nil && def.Mod.Crate == ck.in.g.std && (def == boxDef || def.Name == "HashMap" || def.Name == "BTreeMap" || def.Name == "Vec" || def.Name == "String") {
		ck.errorf(e.Pos, "", "cannot construct `%s` with struct literal syntax due to private fields", def.Name)
		return
	}
	if def.Mod == nil || def.Mod.Crate != ck.in.g.main || (def.Kind != TDStruct && def.Kind != TDUnion) {
		return
	}
	kind := "struct"
	if def.Kind == TDUnion {
		kind = "union"
	}
	seen := map[string]bool{}
	for _, f := range e.Fields {
		seen[f.Name] = true
		idx, ok := def.FieldIdx[f.Name]
		if !ok {
			continue
		}
		if !ck.fieldVisAllows(def, idx) {
			at := f.Pos
			if at.Line == 0 {
				at = e.Pos
			}
			ck.errorf(at, "E0451", "field `%s` of %s `%s` is private", f.Name, kind, def.Name)
		}
	}
	// Functional record update (`..base`) copies every omitted field, so omitted
	// private fields are E0451.
	if e.Base != nil {
		at := startPos(e.Base)
		if at.Line == 0 {
			at = e.Pos
		}
		for i, f := range def.Fields {
			if seen[f.Name] {
				continue
			}
			if !ck.fieldVisAllows(def, i) {
				ck.errorf(at, "E0451", "field `%s` of %s `%s` is private", f.Name, kind, def.Name)
			}
		}
	}
}

func (ck *checker) checkStructPatPrivacy(p *syntax.StructPat, ent any) {
	d, ok := ent.(*TypeDef)
	if !ok || d == nil {
		return
	}
	// Std `Box { 0: _, .. }` / `Box { 1: _, .. }` pattern matching private fields of Box.
	if d == boxDef && len(p.Fields) > 0 {
		for _, f := range p.Fields {
			at := fieldPatNamePos(ck.in.g.src, f)
			ck.errorf(at, "E0451", "field `%s` of struct `Box` is private", f.Name)
		}
		return
	}
	if d.Mod == nil || d.Mod.Crate != ck.in.g.main || (d.Kind != TDStruct && d.Kind != TDUnion) {
		return
	}
	kind := "struct"
	if d.Kind == TDUnion {
		kind = "union"
	}
	for _, f := range p.Fields {
		idx, ok := d.FieldIdx[f.Name]
		if !ok {
			continue
		}
		if !ck.fieldVisAllows(d, idx) {
			at := fieldPatNamePos(ck.in.g.src, f)
			ck.errorf(at, "E0451", "field `%s` of %s `%s` is private", f.Name, kind, d.Name)
		}
	}
}

// fieldPatNamePos returns the exact Line:Col of the field name in a struct pattern.
func fieldPatNamePos(src string, f syntax.FieldPat) syntax.Pos {
	p := patStart(f.Pat)
	if f.Shorthand || src == "" || p.Line <= 0 || p.Col <= 0 {
		return p
	}
	off := posToOffset(src, p)
	if off <= 0 {
		return p
	}
	// Scan backward past whitespace and `:` to the end of f.Name.
	i := off - 1
	for i >= 0 && (src[i] == ' ' || src[i] == '\t' || src[i] == '\r' || src[i] == '\n') {
		i--
	}
	if i >= 0 && src[i] == ':' {
		i--
		for i >= 0 && (src[i] == ' ' || src[i] == '\t' || src[i] == '\r' || src[i] == '\n') {
			i--
		}
		start := i - len(f.Name) + 1
		if start >= 0 && src[start:i+1] == f.Name {
			return offsetToPos(src, start)
		}
	}
	return p
}

func offsetToPos(src string, off int) syntax.Pos {
	var line, col int32 = 1, 1
	for i := 0; i < off && i < len(src); i++ {
		if src[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return syntax.Pos{Line: line, Col: col}
}

// checkTupleStructPatPrivacy handles `Self(...)` tuple struct patterns and
// re-exported tuple struct constructors whose fields are private.
func (ck *checker) checkTupleStructPatPrivacy(p *syntax.TupleStructPat, ent any) bool {
	if p == nil || p.Path == nil || p.Path.QSelf != nil || len(p.Path.Segments) == 0 {
		return false
	}
	if len(p.Path.Segments) == 1 && !p.Path.Global && p.Path.Segments[0].Name == "Self" {
		d := ck.resolveSelfTupleStruct()
		if d != nil && ck.hasInaccessibleField(d, ck.mod) {
			ck.errorf(p.Path.Pos, "E0603", "tuple struct constructor `%s` is private", d.Name)
			return true
		}
	}
	if d, ok := ent.(*TypeDef); ok && ck.ctorBlockedByReexport(p.Path, d) {
		ck.errorf(p.Path.Pos, "E0532", "cannot match against a tuple struct which contains private fields")
		return true
	}
	return false
}

// resolveSelfTupleStruct resolves `Self` in the current impl to a tuple struct TypeDef,
// including via `where T: Trait<Assoc = SomeTupleStruct>` bounds on projection impls.
func (ck *checker) resolveSelfTupleStruct() *TypeDef {
	if ck.selfTy.known() && ck.selfTy.Def.Kind == TDStruct && ck.selfTy.Def.SKind == syntax.TupleFields {
		return ck.selfTy.Def
	}
	if ck.curImpl == nil {
		return nil
	}
	pt, ok := ck.curImpl.SelfTy.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	assocName := pt.Path.Segments[0].Name
	// Check where clauses of the current function and enclosing impl for `Assoc = ConcreteType`.
	for _, g := range ck.genericDecls {
		if g == nil {
			continue
		}
		for _, wp := range g.Where {
			for _, b := range wp.Bounds {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				last := b.Trait.Segments[len(b.Trait.Segments)-1]
				if last.Args == nil {
					continue
				}
				for _, arg := range last.Args.Args {
					if arg.AssocName == assocName && arg.Type != nil {
						if ty := ck.resolve(arg.Type); ty.known() && ty.Def.Kind == TDStruct && ty.Def.SKind == syntax.TupleFields {
							return ty.Def
						}
					}
				}
			}
		}
	}
	return nil
}

// ctorBlockedByReexport reports whether path reaches tuple struct d through an
// import/re-export in a module that cannot see all of d's fields (so the value
// namespace constructor was never exported by that `use`).
func (ck *checker) ctorBlockedByReexport(path *syntax.Path, d *TypeDef) bool {
	if d == nil || d.Kind != TDStruct || d.SKind != syntax.TupleFields || d.Mod == nil || d.Mod.Crate != ck.in.g.main {
		return false
	}
	if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
		return false
	}
	segs := path.Segments
	if len(segs) == 1 && !path.Global {
		// Check whether `use ...::S;` in ck.mod imports from a module that couldn't see d's fields.
		return ck.importCtorBlocked(ck.mod, segs[0].Name, d, map[*Module]bool{})
	}
	// Multi-segment path: resolve prefix module `m` and check if `m` only re-exported the type.
	prefix := &syntax.Path{Pos: path.Pos, Global: path.Global, Segments: segs[:len(segs)-1]}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(prefix, nsType, ck.mod, nil) })
	m, ok := ent.(*Module)
	if !ok || m == nil || m.Crate != ck.in.g.main {
		return false
	}
	last := segs[len(segs)-1].Name
	return ck.importCtorBlocked(m, last, d, map[*Module]bool{})
}

func (ck *checker) importCtorBlocked(m *Module, name string, d *TypeDef, seen map[*Module]bool) bool {
	if m == nil || seen[m] {
		return false
	}
	seen[m] = true
	ir, ok := m.Types[name].(*importRef)
	if !ok {
		return false
	}
	// If this module `m` itself cannot see all of d's fields, then `use ...::d` in `m`
	// only imported the type, NOT the value constructor!
	if ck.hasInaccessibleField(d, m) {
		return true
	}
	// Otherwise follow the import's target module recursively.
	if len(ir.Path) >= 2 {
		var parent any
		ck.quiet(func() {
			parent = ck.in.resolveImport(&importRef{Path: ir.Path[:len(ir.Path)-1], From: ir.From}, nsType)
		})
		if pm, ok := parent.(*Module); ok {
			return ck.importCtorBlocked(pm, ir.Path[len(ir.Path)-1], d, seen)
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// E0624: Private inherent method, associated function, or associated constant

func (ck *checker) checkMethodPrivacy(e *syntax.MethodCallExpr, recv *Ty) {
	if e == nil || !recv.known() {
		return
	}
	// Walk through references / Box to find the receiver TypeDef.
	rt := recv
	for range 8 {
		if !rt.known() {
			return
		}
		if rt.Def == refDef || rt.Def == boxDef {
			if len(rt.Args) == 0 {
				return
			}
			rt = rt.Args[0]
			continue
		}
		break
	}
	if !rt.known() || rt.Def == nil {
		return
	}
	d := rt.Def
	var privFn *FnDef
	for _, im := range d.Impls {
		if im.Trait != nil {
			continue // trait impl methods inherit trait visibility, never E0624
		}
		fd, ok := im.Fns[e.Method]
		if !ok || !fd.HasSelf() || fd.Item == nil {
			continue
		}
		if fd.Mod == nil || fd.Mod.Crate != ck.in.g.main {
			return
		}
		if ck.visAllows(ck.mod, fd.Mod, fd.Item.Vis) {
			return // at least one visible inherent method matches
		}
		if privFn == nil {
			privFn = fd
		}
	}
	if privFn != nil {
		// In Rust, an inaccessible inherent method is skipped if a visible trait
		// in scope provides the same method on this receiver.
		for _, im := range d.Impls {
			if im.Trait == nil {
				continue
			}
			if _, has := im.Trait.Fns[e.Method]; has && ck.traitInScope(im.Trait) {
				return
			}
		}
		// A Deref receiver autoderefs past the inaccessible method (rustc
		// probes the target's methods next); don't judge that chain.
		if ck.hasDeref(d) {
			return
		}
		ck.errorf(e.Pos, "E0624", "method `%s` is private", e.Method)
	}
}

func (ck *checker) checkAssocPrivacy(path *syntax.Path, ai *assocItem) bool {
	if ai == nil || ai.Trait != nil || !ai.Ty.known() || ai.Ty.Def == nil {
		return false
	}
	d := ai.Ty.Def
	at := path.Pos
	if len(path.Segments) > 0 && path.Segments[len(path.Segments)-1].Pos.Line > 0 {
		at = path.Segments[len(path.Segments)-1].Pos
	}
	var privFn *FnDef
	var privConst *syntax.ConstItem
	for _, im := range d.Impls {
		if im.Trait != nil {
			continue
		}
		if fd, ok := im.Fns[ai.Name]; ok && fd.Item != nil {
			if fd.Mod == nil || fd.Mod.Crate != ck.in.g.main {
				return false
			}
			if ck.visAllows(ck.mod, fd.Mod, fd.Item.Vis) {
				return false
			}
			privFn = fd
		}
		if ci, ok := im.Consts[ai.Name]; ok && ci != nil {
			if im.Mod == nil || im.Mod.Crate != ck.in.g.main {
				return false
			}
			if ck.visAllows(ck.mod, im.Mod, ci.Vis) {
				return false
			}
			privConst = ci
		}
	}
	if privFn != nil {
		kind := "associated function"
		if privFn.HasSelf() {
			kind = "method"
		}
		ck.errorf(at, "E0624", "%s `%s` is private", kind, ai.Name)
		return true
	}
	if privConst != nil {
		ck.errorf(at, "E0624", "associated constant `%s` is private", ai.Name)
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// E0426 & E0767: Undeclared and unreachable labels (with macro hygiene)

func splitLabelMark(raw string) (base string, mark uint32) {
	if i := strings.LastIndexByte(raw, '#'); i >= 0 {
		if n, err := strconv.ParseUint(raw[i+1:], 10, 32); err == nil {
			return raw[:i], uint32(n)
		}
	}
	return raw, 0
}

// collectLabels returns all labels active in the current body plus any outer labels,
// to store in loopState.outerLabels when crossing a closure/async/fn/const boundary.
func (ck *checker) collectLabels() []string {
	out := make([]string, 0, len(ck.loop.outerLabels)+len(ck.loop.frames))
	out = append(out, ck.loop.outerLabels...)
	for _, fr := range ck.loop.frames {
		if fr.label != "" {
			out = append(out, fr.label)
		}
	}
	return out
}

// recordMacroLabels snapshots the active labels visible at a local macro_rules!
// definition site so expansions of that macro can reference enclosing labels
// (or trigger E0767 across closure/async boundaries).
func (ck *checker) recordMacroLabels(mr *syntax.MacroRulesItem) {
	if mr == nil || len(ck.loop.frames) == 0 && len(ck.loop.outerLabels) == 0 {
		return
	}
	if ck.macroLabels == nil {
		ck.macroLabels = map[*syntax.MacroRulesItem][]string{}
	}
	ck.macroLabels[mr] = ck.collectLabels()
}

// checkLabelJump reports E0767 when rawLabel names a label from an enclosing
// function/closure/async/const body, or E0426 when rawLabel is undeclared.
func (ck *checker) checkLabelJump(pos syntax.Pos, kw, rawLabel string) {
	if rawLabel == "" || pos.Line == 0 {
		return
	}
	base, mark := splitLabelMark(rawLabel)
	// Skip keyword labels already reported by syntax/label.go.
	trimmed := strings.TrimPrefix(base, "'")
	if trimmed == "_" || trimmed == "static" {
		return
	}
	// 1. Direct match in current body's active frames (same hygiene mark).
	for k := len(ck.loop.frames) - 1; k >= 0; k-- {
		if ck.loop.frames[k].label == rawLabel {
			return
		}
	}
	// 2. If label came from a local macro_rules! defined inside a labeled scope,
	// resolve base against the labels that were in scope at the macro's definition.
	var defLabels []string
	if mark != 0 {
		if md := ck.in.g.markMacro[mark]; md != nil && md.item != nil {
			defLabels = ck.macroLabels[md.item]
		}
	}
	if len(defLabels) > 0 {
		for _, dl := range defLabels {
			db, _ := splitLabelMark(dl)
			if db != base {
				continue
			}
			// Is that defining label still active in the current body?
			for k := len(ck.loop.frames) - 1; k >= 0; k-- {
				if ck.loop.frames[k].label == dl {
					return
				}
			}
			// Otherwise, is it in outerLabels (crossed closure/async/fn/const)?
			if slices.Contains(ck.loop.outerLabels, dl) {
				at := labelTokenPos(ck.in.g.src, pos, kw, base)
				ck.errorf(at, "E0767", "use of unreachable label `%s`", base)
				return
			}
		}
	}
	// 3. Exact match in outerLabels (across closure/async/nested fn/const boundary).
	if slices.Contains(ck.loop.outerLabels, rawLabel) {
		at := labelTokenPos(ck.in.g.src, pos, kw, base)
		ck.errorf(at, "E0767", "use of unreachable label `%s`", base)
		return
	}
	// 4. Not declared in any reachable or enclosing scope -> E0426.
	at := labelTokenPos(ck.in.g.src, pos, kw, base)
	ck.errorf(at, "E0426", "use of undeclared label `%s`", base)
}

// labelTokenPos locates the exact Line:Col of the label token following a
// `break` or `continue` keyword at start in src.
func labelTokenPos(src string, start syntax.Pos, kw, label string) syntax.Pos {
	if src == "" || start.Line <= 0 || start.Col <= 0 {
		return start
	}
	off := posToOffset(src, start)
	if off < 0 || off+len(kw) > len(src) || !strings.HasPrefix(src[off:], kw) {
		return start
	}
	i := off + len(kw)
	line, col := start.Line, start.Col+int32(len(kw))
	// Skip whitespace and comments between `break`/`continue` and `'label`.
	for i < len(src) {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\r' {
			i++
			col++
		} else if c == '\n' {
			i++
			line++
			col = 1
		} else if c == '/' && i+1 < len(src) && src[i+1] == '/' {
			for i < len(src) && src[i] != '\n' {
				i++
				col++
			}
		} else if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			i += 2
			col += 2
			depth := 1
			for i < len(src) && depth > 0 {
				if src[i] == '\n' {
					line++
					col = 1
					i++
				} else if src[i] == '*' && i+1 < len(src) && src[i+1] == '/' {
					depth--
					i += 2
					col += 2
				} else if src[i] == '/' && i+1 < len(src) && src[i+1] == '*' {
					depth++
					i += 2
					col += 2
				} else {
					i++
					col++
				}
			}
		} else {
			break
		}
	}
	if i < len(src) && strings.HasPrefix(src[i:], label) {
		return syntax.Pos{Line: line, Col: col}
	}
	return start
}

func posToOffset(src string, p syntax.Pos) int {
	var line int32 = 1
	i := 0
	for line < p.Line && i < len(src) {
		if src[i] == '\n' {
			line++
		}
		i++
	}
	if line != p.Line {
		return -1
	}
	off := i + int(p.Col) - 1
	if off < 0 || off > len(src) {
		return -1
	}
	return off
}

// ---------------------------------------------------------------------------
// E0404 (expected trait), E0573 (expected type), E0423 (expected value), E0425

var toolModules = map[string]bool{
	"rustfmt":    true,
	"clippy":     true,
	"diagnostic": true,
	"miri":       true,
}

var preludeDeriveOnlyMacros = map[string]bool{
	"Debug": true,
	"Hash":  true,
}

var builtinAttrNames = map[string]bool{
	"path": true, "inline": true, "cold": true, "naked": true, "track_caller": true,
	"allow": true, "warn": true, "deny": true, "forbid": true, "expect": true,
	"cfg": true, "cfg_attr": true, "derive": true, "test": true, "bench": true,
	"ignore": true, "should_panic": true, "doc": true, "deprecated": true,
	"must_use": true, "non_exhaustive": true, "repr": true, "no_mangle": true,
	"export_name": true, "link_name": true, "link_section": true, "link": true,
	"macro_export": true, "macro_use": true, "no_std": true, "no_main": true,
	"no_implicit_prelude": true, "crate_type": true, "crate_name": true,
	"recursion_limit": true, "type_length_limit": true, "feature": true,
	"automatically_derived": true, "global_allocator": true, "panic_handler": true,
	"used": true, "target_feature": true, "windows_subsystem": true,
}

var preludeMacroNames = map[string]bool{
	"assert": true, "assert_eq": true, "assert_ne": true,
	"debug_assert": true, "debug_assert_eq": true, "debug_assert_ne": true,
	"print": true, "println": true, "eprint": true, "eprintln": true,
	"format": true, "format_args": true, "write": true, "writeln": true,
	"panic": true, "todo": true, "unimplemented": true, "unreachable": true,
	"vec": true, "dbg": true, "file": true, "line": true, "column": true,
	"module_path": true, "concat": true, "stringify": true,
	"include": true, "include_str": true, "include_bytes": true,
	"env": true, "option_env": true, "cfg": true, "compile_error": true,
	"matches": true, "thread_local": true, "pin": true, "concat_bytes": true,
	"is_x86_feature_detected": true, "try": true,
}

// stdNonValueStructs are std types that are named-field structs (no value-namespace constructor).
var stdNonValueStructs = map[string]bool{
	"HashMap": true, "HashSet": true, "BTreeMap": true, "BTreeSet": true,
	"Vec": true, "String": true, "VecDeque": true, "LinkedList": true,
	"BinaryHeap": true, "PathBuf": true, "File": true, "Mutex": true,
	"RwLock": true, "RefCell": true, "Cell": true, "UnsafeCell": true,
	"Rc": true, "Arc": true, "Pin": true, "ManuallyDrop": true, "MaybeUninit": true,
}

// isConstParamInScope reports whether name is a const generic parameter currently in scope.
func (ck *checker) isConstParamInScope(name string) bool {
	for i := len(ck.genericDecls) - 1; i >= 0; i-- {
		g := ck.genericDecls[i]
		if g == nil {
			continue
		}
		for _, p := range g.Params {
			if p.Name == name {
				return p.Kind == syntax.ConstParam
			}
		}
	}
	return false
}

// hasMacroInScope reports whether name resolves to a macro in ck.mod or prelude.
func (ck *checker) hasMacroInScope(name string) bool {
	if preludeMacroNames[name] || preludeDeriveOnlyMacros[name] {
		return true
	}
	for m := ck.mod; m != nil; m = m.Parent {
		if _, ok := m.Macros[name]; ok {
			return true
		}
		if !m.isBlock {
			break
		}
	}
	if ck.mod != nil && ck.mod.Crate != nil {
		if _, ok := ck.mod.Crate.Root.Macros[name]; ok {
			return true
		}
	}
	return false
}

// isSigParamName reports whether name is a parameter binding of the current fn/closure signature.
func (ck *checker) isSigParamName(name string) bool {
	return slices.Contains(ck.sigParamNames, name)
}

func collectPatIdentNames(p syntax.Pat, out []string) []string {
	if p == nil {
		return out
	}
	visitSyntax(p, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok && ip.Name != "" && ip.Name != "_" {
			out = append(out, ip.Name)
		}
		return true
	})
	return out
}

// hasExternCrate reports whether the current crate explicitly declared `extern crate name;`.
func (ck *checker) hasExternCrate(name string) bool {
	if ck.file == nil {
		return false
	}
	found := false
	visitSyntax(ck.file, func(n any) bool {
		if found {
			return false
		}
		if ec, ok := n.(*syntax.ExternCrateItem); ok && ec.Name == name && ck.in.cfgAttrs(ec.Attrs) {
			found = true
			return false
		}
		return true
	})
	return found
}

// checkPrivateStdPath reports E0603 for accesses into std::sys / core::sys / core::future::async_drop.
func (ck *checker) checkPrivateStdPath(path *syntax.Path) bool {
	if path == nil || path.QSelf != nil || len(path.Segments) < 2 {
		return false
	}
	s0, s1 := path.Segments[0].Name, path.Segments[1].Name
	if (s0 == "std" || s0 == "core") && s1 == "sys" {
		if m, ok := ck.in.lookupName(ck.mod, s0, nsType).(*Module); ok && m.Crate == ck.in.g.main {
			return false
		}
		at := path.Segments[1].Pos
		if at.Line == 0 {
			at = path.Pos
		}
		ck.errorf(at, "E0603", "module `sys` is private")
		return true
	}
	if (s0 == "std" || s0 == "core") && s1 == "future" && len(path.Segments) >= 3 && path.Segments[2].Name == "async_drop" {
		at := path.Segments[2].Pos
		if at.Line == 0 {
			at = path.Pos
		}
		ck.errorf(at, "E0603", "module `async_drop` is private")
		return true
	}
	return false
}

// checkTypeOrTraitPathExtra checks item-kind errors in typePath (E0404, E0573,
// E0425, E0603, E0433). Returns true if it handled/reported the path.
func (ck *checker) checkTypeOrTraitPathExtra(path *syntax.Path, trait bool) bool {
	if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
		return false
	}
	if ck.checkPrivateStdPath(path) {
		return true
	}
	segs := path.Segments
	if len(segs) > 1 || path.Global {
		first := segs[0].Name
		if !path.Global && toolModules[first] && ck.in.lookupName(ck.mod, first, nsType) == nil {
			at := segs[len(segs)-1].Pos
			if at.Line == 0 {
				at = path.Pos
			}
			if trait {
				ck.errorf(at, "E0404", "cannot find trait `%s` in `%s`", segs[len(segs)-1].Name, first)
			} else {
				ck.errorf(at, "E0573", "cannot find type `%s` in `%s`", segs[len(segs)-1].Name, first)
			}
			return true
		}
		if !path.Global && first == "alloc" && ck.selfContainedFile() && ck.hasRootMain() && !ck.hasExternCrate("alloc") {
			if m, ok := ck.in.lookupName(ck.mod, "alloc", nsType).(*Module); !ok || m.Crate != ck.in.g.main {
				ck.errorf(segs[0].Pos, "E0433", "failed to resolve: use of undeclared crate or module `alloc`")
				return true
			}
		}
		// Resolve multi-segment path to check item kind.
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsType, ck.mod, nil) })
		if trait {
			switch d := ent.(type) {
			case *TypeDef:
				ck.errorf(path.Pos, "E0404", "expected trait, found %s `%s`", kindWord(d), pathText(path))
				return true
			case *Module:
				ck.errorf(path.Pos, "E0404", "expected trait, found module `%s`", pathText(path))
				return true
			case *TypeAlias:
				ck.errorf(path.Pos, "E0404", "expected trait, found type alias `%s`", pathText(path))
				return true
			case *VariantDef:
				ck.errorf(path.Pos, "E0404", "expected trait, found variant `%s`", pathText(path))
				return true
			case *traitItemRef:
				// e.g. `?Iterator::advance_by(usize)`
				at := segs[len(segs)-1].Pos
				if at.Line == 0 {
					at = path.Pos
				}
				ck.errorf(at, "E0404", "cannot find trait `%s` in trait `%s`", d.Name, d.Trait.Name)
				return true
			}
			return false
		}
		// Type position (multi-segment):
		switch ent.(type) {
		case *Module:
			ck.errorf(path.Pos, "E0573", "expected type, found module `%s`", pathText(path))
			return true
		case *VariantDef:
			ck.errorf(path.Pos, "E0573", "expected type, found variant `%s`", pathText(path))
			return true
		}
		if ent == nil && len(segs) >= 2 {
			// Check if prefix resolves to a closed user-crate module that does not define the final type.
			prefix := &syntax.Path{Pos: path.Pos, Global: path.Global, Segments: segs[:len(segs)-1]}
			var pent any
			ck.quiet(func() { pent = ck.in.resolvePathIn(prefix, nsType, ck.mod, nil) })
			if pm, ok := pent.(*Module); ok && pm != nil && pm.Crate == ck.in.g.main {
				if pm == ck.mod.Crate.Root && !ck.hasRootMain() {
					return false
				}
				last := segs[len(segs)-1]
				if pm.Values[last.Name] != nil && ck.selfContainedFile() {
					ck.errorf(path.Pos, "E0573", "cannot find type `%s` in `%s`", last.Name, segs[len(segs)-2].Name)
					return true
				}
				if ck.selfContainedFile() {
					if _, isImp := pm.Types[last.Name].(*importRef); !isImp && ck.closedModNoMacros(pm) {
						found, closed := ck.moduleHasClosedNS(pm, last.Name, nsType, map[*Module]bool{})
						if closed && !found {
							ck.errorf(path.Pos, "E0425", "cannot find type `%s` in module `%s`", last.Name, segs[len(segs)-2].Name)
							return true
						}
					}
				}
			}
		}
		return false
	}

	// Single-segment path.
	name := segs[0].Name
	if name == "" || name[0] == '$' {
		return false
	}
	if trait {
		if ck.isGeneric(name) {
			if ck.isConstParamInScope(name) {
				ck.errorf(path.Pos, "E0404", "expected trait, found const parameter `%s`", name)
			} else {
				ck.errorf(path.Pos, "E0404", "expected trait, found type parameter `%s`", name)
			}
			return true
		}
		if primitiveTypeNames[name] {
			ck.errorf(path.Pos, "E0404", "expected trait, found builtin type `%s`", name)
			return true
		}
		if ent := ck.in.lookupName(ck.mod, name, nsType); ent != nil {
			switch d := ent.(type) {
			case *TraitDef:
				return false
			case *TypeDef:
				ck.errorf(path.Pos, "E0404", "expected trait, found %s `%s`", kindWord(d), name)
				return true
			case *Module:
				ck.errorf(path.Pos, "E0404", "expected trait, found module `%s`", name)
				return true
			case *TypeAlias:
				ck.errorf(path.Pos, "E0404", "expected trait, found type alias `%s`", name)
				return true
			case *VariantDef:
				ck.errorf(path.Pos, "E0404", "expected trait, found variant `%s`", name)
				return true
			}
			return false
		}
		// Not found in nsType. Skip if unresolved import or std glob or preludeExtras.
		if preludeExtras[name] || ck.hasUnresolvedOrStdImport(name, nsType) {
			return false
		}
		if ck.outerGeneric(name, path.Pos) {
			return true
		}
		// Exists in macro namespace (e.g. prelude derive macro `Debug`, `Hash`) or value namespace -> E0404.
		if ck.selfContainedFile() && (ck.hasMacroInScope(name) || ck.in.lookupName(ck.mod, name, nsValue) != nil || toolModules[name]) {
			ck.errorf(path.Pos, "E0404", "cannot find trait `%s` in this scope", name)
			return true
		}
		return false
	}

	// Single-segment TYPE position (`!trait`):
	if primitiveTypeNames[name] || preludeExtras[name] {
		return false
	}
	if ck.isGeneric(name) && !ck.isConstParamInScope(name) {
		return false
	}
	if ent := ck.in.lookupName(ck.mod, name, nsType); ent != nil {
		switch d := ent.(type) {
		case *Module:
			ck.errorf(path.Pos, "E0573", "expected type, found module `%s`", name)
			return true
		case *VariantDef:
			if d.Def != nil && (d.Def.Mod == nil || d.Def.Mod.Crate != ck.in.g.main) && (!ck.selfContainedFile() || ck.hasUnresolvedOrStdImport(name, nsType)) {
				return false
			}
			ck.errorf(path.Pos, "E0573", "expected type, found variant `%s`", name)
			return true
		}
		return false
	}
	if ck.isGeneric(name) {
		if ck.inGenericArg == 0 && ck.isConstParamInScope(name) {
			ck.errorf(path.Pos, "E0573", "cannot find type `%s` in this scope", name)
			return true
		}
		return false
	}
	if ck.hasUnresolvedOrStdImport(name, nsType) {
		return false
	}
	if toolModules[name] {
		ck.errorf(path.Pos, "E0573", "expected type, found tool module `%s`", name)
		return true
	}
	if ck.selfContainedFile() {
		if val := ck.in.lookupName(ck.mod, name, nsValue); val != nil {
			if _, isVar := val.(*VariantDef); isVar {
				ck.errorf(path.Pos, "E0573", "expected type, found variant `%s`", name)
				return true
			}
			if ck.inGenericArg > 0 {
				if _, isConst := val.(*ConstDef); isConst {
					return false // `const TWO: usize` used as const generic argument `Foo<TWO>`
				}
			}
			ck.errorf(path.Pos, "E0573", "cannot find type `%s` in this scope", name)
			return true
		}
		if ck.hasVar(name) || ck.isSigParamName(name) || ck.hasMacroInScope(name) || builtinAttrNames[name] {
			ck.errorf(path.Pos, "E0573", "cannot find type `%s` in this scope", name)
			return true
		}
	}
	return false
}

// hasUnresolvedOrStdImport reports whether name may come from an unresolved `use`
// or a glob import from `std`/`core`/`alloc` in ck.mod's scope chain.
func (ck *checker) hasUnresolvedOrStdImport(name string, ns int) bool {
	for scope := ck.mod; scope != nil; scope = scope.Parent {
		if ns == nsType {
			if _, ok := scope.Types[name].(*importRef); ok {
				return true
			}
		} else {
			if _, ok := scope.Values[name].(*importRef); ok {
				return true
			}
		}
		for _, g := range scope.Globs {
			if len(g.Path) > 0 {
				switch g.Path[0] {
				case "std", "core", "alloc", "":
					if !ck.isKnownFiniteStdGlob(g.Path, name) {
						return true
					}
				default:
					var target any
					ck.quiet(func() { target = ck.in.resolveImport(g, nsType) })
					if target == nil {
						return true
					}
				}
			}
		}
		if !scope.isBlock {
			break
		}
	}
	return false
}

// isKnownFiniteStdGlob reports whether a std glob path is a small, well-known
// prelude module (`std::io::prelude::*`) that definitely does not export name.
func (ck *checker) isKnownFiniteStdGlob(path []string, name string) bool {
	if !ck.selfContainedFile() || !ck.hasRootMain() {
		return false
	}
	p := path
	if len(p) > 0 && p[0] == "" {
		p = p[1:]
	}
	if len(p) == 3 && (p[0] == "std" || p[0] == "core") && p[1] == "io" && p[2] == "prelude" {
		switch name {
		case "Read", "Write", "Seek", "BufRead":
			return false
		}
		return true
	}
	return false
}

// checkValuePathSingleExtra checks single-segment value expressions before the
// generic E0425/E0423 fallback in typeck.go. Returns true if it emitted an error.
func (ck *checker) checkValuePathSingleExtra(path *syntax.Path) bool {
	if path == nil || path.QSelf != nil || path.Global || len(path.Segments) != 1 {
		return false
	}
	seg := path.Segments[0]
	name := seg.Name
	// Macro pattern hygiene: `macro_rules! foo { () => ( x ) } let foo!() = 2; x + 1;`
	// A non-macro reference `x` (Mark==0) cannot see a local introduced by a module-level macro.
	if seg.Mark == 0 && name != "self" && ck.hasVar(name) && !ck.hasMarkedVar(name, 0) {
		allModuleMacro := true
		for i := len(ck.vars) - 1; i >= 0; i-- {
			if ck.vars[i].name == name {
				if !ck.moduleMacroMark(ck.vars[i].mark) {
					allModuleMacro = false
					break
				}
			}
		}
		if allModuleMacro {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsValue, ck.mod, nil) })
			if ent == nil {
				ck.errorf(path.Pos, "E0425", "cannot find value `%s` in this scope", name)
				return true
			}
		}
	}
	if ck.hasVar(name) || ck.isGeneric(name) || name == "self" || name == "Self" || name == "super" || name == "crate" {
		return false
	}
	// If it resolves in nsValue, check re-exported private tuple struct ctor!
	if ent := ck.in.lookupName(ck.mod, name, nsValue); ent != nil {
		if d, ok := ent.(*TypeDef); ok && ck.ctorBlockedByReexport(path, d) {
			ck.errorf(path.Pos, "E0423", "cannot initialize a tuple struct which contains private fields")
			return true
		}
		// `Box(...)`: Box is a tuple struct in std whose fields are private.
		if d, ok := ent.(*TypeDef); ok && d == boxDef {
			ck.errorf(path.Pos, "E0423", "cannot initialize a tuple struct which contains private fields")
			return true
		}
		return false
	}
	// If a direct `use ...::name;` exists in ck.mod, skip (unless it's a blocked tuple ctor or known non-value type).
	if entT := ck.in.lookupName(ck.mod, name, nsType); entT != nil {
		switch d := entT.(type) {
		case *TraitDef:
			ck.errorf(path.Pos, "E0423", "cannot find value `%s` in this scope (found trait)", name)
			return true
		case *TypeDef:
			if d == boxDef {
				ck.errorf(path.Pos, "E0423", "cannot initialize a tuple struct which contains private fields")
				return true
			}
			if d.Mod != nil && d.Mod.Crate == ck.in.g.std && stdNonValueStructs[d.Name] {
				if ck.selfContainedFile() && !ck.hasUnresolvedOrStdImport(name, nsValue) {
					ck.errorf(path.Pos, "E0423", "cannot find value `%s` in this scope (found struct)", name)
					return true
				}
			}
			if d.Kind == TDStruct && d.SKind == syntax.TupleFields && ck.ctorBlockedByReexport(path, d) {
				ck.errorf(path.Pos, "E0423", "cannot initialize a tuple struct which contains private fields")
				return true
			}
		}
	}
	if ck.hasUnresolvedOrStdImport(name, nsValue) {
		return false
	}
	if toolModules[name] {
		ck.errorf(path.Pos, "E0423", "cannot find value `%s` in this scope", name)
		return true
	}
	if ck.selfContainedFile() && (ck.hasMacroInScope(name) || builtinAttrNames[name]) {
		ck.errorf(path.Pos, "E0423", "cannot find value `%s` in this scope", name)
		return true
	}
	return false
}

// checkValuePathMultiExtra checks multi-segment and global value paths (E0603,
// E0433, E0423, E0425, E0624). Returns true if it reported an error.
func (ck *checker) checkValuePathMultiExtra(path *syntax.Path, ent any) bool {
	if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
		return false
	}
	if ck.checkPrivateStdPath(path) {
		return true
	}
	segs := path.Segments
	// Single-segment global path (`::foo()`).
	if path.Global && len(segs) == 1 {
		if !ck.hasRootMain() {
			return false
		}
		name := segs[0].Name
		if ent == nil && ck.in.lookupInModule(ck.mod.Crate.Root, name, nsValue, map[*Module]bool{}) == nil {
			ck.errorf(path.Pos, "E0425", "cannot find value `%s` in the crate root", name)
			return true
		}
		return false
	}
	// Edition 2018+ global paths (`::local_mod::S`) cannot name a local crate-root module.
	if path.Global && len(segs) >= 2 && ck.selfContainedFile() && (ck.in.g.edition == 0 || ck.in.g.edition >= syntax.Edition2018) {
		first := segs[0].Name
		if first != "std" && first != "core" && first != "alloc" && first != "crate" && first != "super" && !ck.hasExternCrate(first) {
			if m, ok := ck.mod.Crate.Root.Types[first].(*Module); ok && m.Crate == ck.in.g.main {
				ck.errorf(segs[0].Pos, "E0433", "failed to resolve: could not find `%s` in the list of imported crates", first)
				return true
			}
		}
	}
	// Tool module path (`rustfmt::skip`).
	if !path.Global && len(segs) >= 2 && toolModules[segs[0].Name] && ck.in.lookupName(ck.mod, segs[0].Name, nsType) == nil {
		ck.errorf(segs[len(segs)-1].Pos, "E0423", "cannot find value `%s` in `%s`", segs[len(segs)-1].Name, segs[0].Name)
		return true
	}
	// Edition < 2021: TryFrom, TryInto, FromIterator are NOT in the prelude.
	if !path.Global && len(segs) >= 2 && ck.in.g.edition != 0 && ck.in.g.edition < syntax.Edition2021 {
		first := segs[0].Name
		if first == "TryFrom" || first == "TryInto" || first == "FromIterator" {
			if ck.in.lookupInModule(ck.mod, first, nsType, map[*Module]bool{}) == nil && !ck.hasUnresolvedOrStdImport(first, nsType) {
				ck.errorf(segs[0].Pos, "E0433", "failed to resolve: use of undeclared type `%s`", first)
				return true
			}
		}
	}
	// `alloc::...` without `extern crate alloc`.
	if !path.Global && len(segs) >= 2 && segs[0].Name == "alloc" && ck.selfContainedFile() && ck.hasRootMain() && !ck.hasExternCrate("alloc") {
		if m, ok := ck.in.lookupName(ck.mod, "alloc", nsType).(*Module); !ok || m.Crate != ck.in.g.main {
			ck.errorf(segs[0].Pos, "E0433", "failed to resolve: use of undeclared crate or module `alloc`")
			return true
		}
	}
	// Inherent associated function / constant privacy (E0624).
	if ai, ok := ent.(*assocItem); ok && ai.Trait == nil {
		if ck.checkAssocPrivacy(path, ai) {
			return true
		}
	}
	// Re-exported tuple struct constructor blocked by private fields (`crate::Foo(42)`).
	if d, ok := ent.(*TypeDef); ok && ck.ctorBlockedByReexport(path, d) {
		ck.errorf(path.Pos, "E0423", "cannot initialize a tuple struct which contains private fields")
		return true
	}
	if ent != nil {
		return false
	}
	if len(segs) < 2 {
		return false
	}
	// `ent == nil` for a multi-segment value path: inspect prefix module and nsType.
	var entT any
	ck.quiet(func() { entT = ck.in.resolvePathIn(path, nsType, ck.mod, nil) })
	if entT != nil {
		lastSeg := segs[len(segs)-1]
		at := lastSeg.Pos
		if at.Line == 0 {
			at = path.Pos
		}
		switch d := entT.(type) {
		case *TraitDef:
			ck.errorf(at, "E0423", "cannot find value `%s` in module", lastSeg.Name)
			return true
		case *TypeDef:
			if d.Mod != nil && d.Mod.Crate == ck.in.g.std {
				if d == boxDef || stdNonValueStructs[d.Name] {
					ck.errorf(at, "E0423", "cannot find value `%s` in module", lastSeg.Name)
					return true
				}
			} else if d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind != TDStruct || d.SKind == syntax.NamedFields) {
				ck.errorf(at, "E0423", "cannot find value `%s` in module", lastSeg.Name)
				return true
			}
		case *Module:
			ck.errorf(at, "E0423", "expected value, found module `%s`", lastSeg.Name)
			return true
		case *TypeAlias:
			ck.errorf(at, "E0423", "expected value, found type alias `%s`", lastSeg.Name)
			return true
		}
	}
	// `std::f32::<X>` / `std::f64::<X>` (frozen finite set of module-level constants).
	if len(segs) == 3 && (segs[0].Name == "std" || segs[0].Name == "core") && (segs[1].Name == "f32" || segs[1].Name == "f64") && !stdFloatModConsts[segs[2].Name] {
		if m, ok := ck.in.lookupName(ck.mod, segs[0].Name, nsType).(*Module); !ok || m.Crate != ck.in.g.main {
			at := segs[2].Pos
			if at.Line == 0 {
				at = path.Pos
			}
			ck.errorf(at, "E0425", "cannot find value `%s` in module `%s::%s`", segs[2].Name, segs[0].Name, segs[1].Name)
			return true
		}
	}
	// If prefix resolves to a closed user-crate module that does not contain last seg -> E0425.
	if ck.selfContainedFile() {
		prefix := &syntax.Path{Pos: path.Pos, Global: path.Global, Segments: segs[:len(segs)-1]}
		var pent any
		ck.quiet(func() { pent = ck.in.resolvePathIn(prefix, nsType, ck.mod, nil) })
		if pm, ok := pent.(*Module); ok && pm != nil && pm.Crate == ck.in.g.main {
			if pm == ck.mod.Crate.Root && !ck.hasRootMain() {
				return false
			}
			last := segs[len(segs)-1]
			if _, isImp := pm.Values[last.Name].(*importRef); !isImp && ck.closedModNoMacros(pm) {
				found, closed := ck.moduleHasClosedNS(pm, last.Name, nsValue, map[*Module]bool{})
				if closed && !found {
					at := last.Pos
					if at.Line == 0 {
						at = path.Pos
					}
					ck.errorf(at, "E0425", "cannot find value `%s` in module `%s`", last.Name, segs[len(segs)-2].Name)
					return true
				}
			}
		}
	}
	return false
}

// closedModNoMacros reports whether module m has no unexpanded macros that might define items.
func (ck *checker) closedModNoMacros(m *Module) bool {
	return m != nil && m.Crate == ck.in.g.main
}

func (ck *checker) moduleHasClosedNS(m *Module, name string, ns int, visited map[*Module]bool) (found, closed bool) {
	if m == nil || m.Crate != ck.in.g.main {
		return false, false
	}
	if visited[m] {
		return false, true
	}
	visited[m] = true
	if ns == nsType {
		if _, ok := m.Types[name]; ok {
			return true, true
		}
	} else {
		if _, ok := m.Values[name]; ok {
			return true, true
		}
		if d, ok := m.Types[name].(*TypeDef); ok && d.Kind == TDStruct && d.SKind != syntax.NamedFields {
			return true, true
		}
	}
	for _, g := range m.Globs {
		var target any
		ck.quiet(func() { target = ck.in.resolveImport(g, nsType) })
		tm, ok := target.(*Module)
		if !ok || tm == nil || tm.Crate != ck.in.g.main {
			return false, false
		}
		f, c := ck.moduleHasClosedNS(tm, name, ns, visited)
		if f {
			return true, true
		}
		if !c {
			return false, false
		}
	}
	return false, true
}

// checkRangePatEndpoint checks unresolved value paths used as range pattern bounds
// (e.g. `let start..end = r;`).
func (ck *checker) checkRangePatEndpoint(pe *syntax.PathExpr) {
	if pe == nil || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) == 0 {
		return
	}
	p := pe.Path
	if len(p.Segments) == 1 && !p.Global {
		name := p.Segments[0].Name
		if ck.isConstParamInScope(name) || ck.hasUnresolvedOrStdImport(name, nsValue) {
			return
		}
		if ck.in.lookupName(ck.mod, name, nsValue) == nil {
			ck.errorf(p.Pos, "E0425", "cannot find value `%s` in this scope", name)
		}
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsValue, ck.mod, nil) })
	if ent == nil {
		ck.checkValuePathMultiExtra(p, nil)
	}
}

// ---------------------------------------------------------------------------
// E0592: Duplicate definitions in overlapping inherent impls

func (ck *checker) checkOverlappingInherentImpls(crateAttrs []syntax.Attr) {
	for _, a := range crateAttrs {
		if a.Path == "feature" {
			for _, t := range a.Tokens {
				if t.Kind == syntax.Ident && (t.Text == "specialization" || t.Text == "min_specialization") {
					return
				}
			}
		}
	}
	// Collect all unique user-crate inherent impls, bucketed by target TypeDef or principal dyn Trait.
	seen := map[*Impl]bool{}
	byDef := map[*TypeDef][]*Impl{}
	byDyn := map[*TraitDef][]*Impl{}
	var defOrder []*TypeDef
	var dynOrder []*TraitDef

	var visitMod func(m *Module)
	visitMod = func(m *Module) {
		if m == nil || m.Crate != ck.in.g.main {
			return
		}
		for _, v := range m.Types {
			switch d := v.(type) {
			case *TypeDef:
				if d.Mod != nil && d.Mod.Crate == ck.in.g.main {
					for _, im := range d.Impls {
						if im.Trait != nil || im.Mod == nil || im.Mod.Crate != ck.in.g.main || seen[im] {
							continue
						}
						seen[im] = true
						if byDef[d] == nil {
							defOrder = append(defOrder, d)
						}
						byDef[d] = append(byDef[d], im)
					}
				}
			case *TraitDef:
				if d.Mod != nil && d.Mod.Crate == ck.in.g.main {
					for _, im := range d.dynImpls {
						if im.Trait != nil || im.Mod == nil || im.Mod.Crate != ck.in.g.main || seen[im] {
							continue
						}
						seen[im] = true
						if byDyn[d] == nil {
							dynOrder = append(dynOrder, d)
						}
						byDyn[d] = append(byDyn[d], im)
					}
				}
			case *Module:
				if d.Parent == m {
					visitMod(d)
				}
			}
		}
	}
	visitMod(ck.in.g.main.Root)

	for _, d := range defOrder {
		ck.checkInherentBucket(byDef[d])
	}
	for _, tr := range dynOrder {
		ck.checkInherentBucket(byDyn[tr])
	}
}

func (ck *checker) checkInherentBucket(impls []*Impl) {
	if len(impls) < 2 {
		return
	}
	// Sort by source order so we report at the first definition (matching rustc).
	slices.SortStableFunc(impls, func(a, b *Impl) int {
		if a.Item.Pos.Line != b.Item.Pos.Line {
			return int(a.Item.Pos.Line - b.Item.Pos.Line)
		}
		return int(a.Item.Pos.Col - b.Item.Pos.Col)
	})
	reported := map[syntax.Pos]bool{}
	for i := 0; i < len(impls); i++ {
		for j := i + 1; j < len(impls); j++ {
			a, b := impls[i], impls[j]
			// Quick check: do they share any item name?
			var shared []struct {
				name string
				pos  syntax.Pos
			}
			for name, fa := range a.Fns {
				if _, ok := b.Fns[name]; ok && fa.Item != nil {
					shared = append(shared, struct {
						name string
						pos  syntax.Pos
					}{name, fa.Item.Pos})
				}
			}
			for name, ca := range a.Consts {
				if _, ok := b.Consts[name]; ok && ca != nil {
					shared = append(shared, struct {
						name string
						pos  syntax.Pos
					}{name, ca.Pos})
				}
			}
			if len(shared) == 0 {
				continue
			}
			if !ck.inherentSelfsOverlap(a, b) {
				continue
			}
			for _, s := range shared {
				if s.pos.Line > 0 && !reported[s.pos] {
					reported[s.pos] = true
					ck.errorf(s.pos, "E0592", "duplicate definitions with name `%s`", s.name)
				}
			}
		}
	}
}

func (ck *checker) inherentSelfsOverlap(a, b *Impl) bool {
	if a.Item == nil || b.Item == nil {
		return false
	}
	// Skip impls with const generic parameters (could be disjoint values like `S<0>` vs `S<1>`).
	if hasConstParam(a.Item.Generics.Params) || hasConstParam(b.Item.Generics.Params) {
		return false
	}
	// Disjoint trait bounds on inherent impls (`impl<T: A> S<T>` vs `impl S<&mut B>`)
	// do not overlap in rustc.
	if implHasTraitBounds(&a.Item.Generics) || implHasTraitBounds(&b.Item.Generics) {
		return false
	}
	// Resolve both Self types with distinct parameter tags.
	ta := ck.resolveInherentSelf(a, "\x00ia:")
	tb := ck.resolveInherentSelf(b, "\x00ib:")
	if ta == nil || tb == nil || ta.K == TyInfer || tb.K == TyInfer {
		return false
	}
	// If either Self AST contains const arguments in angle brackets (e.g. `Foo<0>` vs `Foo<1>`),
	// be conservative unless they are syntactically identical.
	if hasConstGenericArg(a.SelfAST) || hasConstGenericArg(b.SelfAST) {
		return false
	}
	us := &unifyState{s: map[string]*Ty{}}
	return unifyInherentTy(ta, tb, us)
}

func hasConstParam(params []syntax.GenericParam) bool {
	for _, p := range params {
		if p.Kind == syntax.ConstParam {
			return true
		}
	}
	return false
}

func implHasTraitBounds(g *syntax.Generics) bool {
	for _, w := range g.Where {
		for _, b := range w.Bounds {
			if b.Trait != nil && !b.Maybe {
				return true
			}
		}
	}
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam {
			for _, b := range p.Bounds {
				if b.Trait != nil && !b.Maybe {
					return true
				}
			}
		}
	}
	return false
}

func hasConstGenericArg(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		if ga, ok := n.(*syntax.GenericArgs); ok && ga != nil {
			for _, a := range ga.Args {
				if a.Const != nil {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func (ck *checker) resolveInherentSelf(im *Impl, tag string) *Ty {
	env := map[string]*Ty{}
	for _, p := range im.Params {
		env[p] = &Ty{K: TyParam, Name: tag + p}
	}
	var ty *Ty
	ck.quiet(func() { ty = ck.in.resolveTyIn(im.SelfAST, im.Mod, env, nil) })
	return ty
}

// unifyInherentTy unifies two inherent-impl Self types (erasing lifetimes and
// deduplicating auto traits on `dyn Trait + Send + Send`).
func unifyInherentTy(a, b *Ty, us *unifyState) bool {
	if a == nil || b == nil {
		return false
	}
	a = derefInherentParam(a, us)
	b = derefInherentParam(b, us)
	if a.K == TyInfer || b.K == TyInfer {
		return false // conservative on unknown types
	}
	if a.K == TyParam {
		if b.K == TyParam && a.Name == b.Name {
			return true
		}
		if occursInherent(a.Name, b, us) {
			return false
		}
		us.s[a.Name] = b
		return true
	}
	if b.K == TyParam {
		if occursInherent(b.Name, a, us) {
			return false
		}
		us.s[b.Name] = a
		return true
	}
	if a.K != b.K {
		return false
	}
	switch a.K {
	case TyNever:
		return true
	case TyDyn:
		// Deduplicate traits (e.g. `dyn Trait + Send` == `dyn Trait + Send + Send`).
		ta := dedupTraits(a.Traits)
		tb := dedupTraits(b.Traits)
		if len(ta) != len(tb) {
			return false
		}
		for _, tr := range ta {
			if !slices.Contains(tb, tr) {
				return false
			}
		}
		if len(a.TraitArgs) != len(b.TraitArgs) {
			return false
		}
		for i := range a.TraitArgs {
			if !unifyInherentTy(a.TraitArgs[i], b.TraitArgs[i], us) {
				return false
			}
		}
		return true
	case TyDef:
		if a.Def != b.Def {
			return false
		}
		if a.Def == refDef || a.Def == ptrDef {
			if a.Mut != b.Mut {
				return false
			}
		}
		if a.Def == arrayDef && a.Len != b.Len {
			return false
		}
		if len(a.Args) != len(b.Args) {
			return false
		}
		for i := range a.Args {
			if !unifyInherentTy(a.Args[i], b.Args[i], us) {
				return false
			}
		}
		return true
	}
	return false
}

func derefInherentParam(t *Ty, us *unifyState) *Ty {
	for range 16 {
		if t == nil || t.K != TyParam {
			return t
		}
		next, ok := us.s[t.Name]
		if !ok {
			return t
		}
		t = next
	}
	return t
}

func occursInherent(name string, t *Ty, us *unifyState) bool {
	t = derefInherentParam(t, us)
	if t == nil {
		return false
	}
	if t.K == TyParam {
		return t.Name == name
	}
	for _, a := range t.Args {
		if occursInherent(name, a, us) {
			return true
		}
	}
	for _, a := range t.TraitArgs {
		if occursInherent(name, a, us) {
			return true
		}
	}
	return false
}

func dedupTraits(ts []*TraitDef) []*TraitDef {
	var out []*TraitDef
	for _, tr := range ts {
		if tr != nil && !slices.Contains(out, tr) {
			out = append(out, tr)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// E0601: `main` function not found in crate (and E0659 for ambiguous `main`)

func (ck *checker) checkMainEntry(c *Crate, f *syntax.File) {
	if c == nil || c.Root == nil || f == nil || ck.in.g.syntaxErrs > 0 || !ck.isBinCrate(f) {
		return
	}
	explicitBin := false
	hasCfgFalse := false
	for _, a := range f.Attrs {
		if a.Path == "no_main" || a.Path == "rustc_main" {
			return
		}
		if a.Path == "cfg" && len(a.Tokens) == 1 && a.Tokens[0].Text == "false" {
			hasCfgFalse = true
		}
		if a.Path == "crate_type" {
			val := attrString([]syntax.Attr{a}, "crate_type")
			if val == "bin" {
				explicitBin = true
			} else if val != "" {
				return
			}
			// Also handle `#![crate_type = "lib"]` or `#![crate_type("lib")]`.
			for _, tok := range a.Tokens {
				if tok.Kind == syntax.Str {
					if tok.Val == "bin" {
						explicitBin = true
					} else {
						return
					}
				}
			}
		}
	}
	// Skip if any item has #[start] or #[rustc_main] or if an unexpanded top-level macro exists.
	hasStart := false
	hasPubItem := false
	for _, it := range f.Items {
		if hasAttr(itemAttrs(it), "start") || hasAttr(itemAttrs(it), "rustc_main") {
			hasStart = true
			break
		}
		if itemVis(it).Pub {
			hasPubItem = true
		}
		if mi, ok := it.(*syntax.MacroItem); ok && ck.in.cfgAttrs(mi.Attrs) {
			if ck.in.findMacro(mi.Mac.Path, c.Root) == nil {
				// Could be an unknown macro that generates `main` (except standard ones).
				if len(mi.Mac.Path.Segments) > 0 && mi.Mac.Path.Segments[0].Name != "include" {
					return
				}
			}
		}
	}
	if hasStart {
		return
	}
	root := c.Root
	eofPos := eofPosOf(ck.in.g.src)
	// Direct entry in root.Values["main"]?
	if raw, ok := root.Values["main"]; ok {
		if ir, isIR := raw.(*importRef); isIR {
			var resolved any
			ck.quiet(func() { resolved = ck.in.resolveImport(ir, nsValue) })
			if resolved == nil {
				// Could be into std or unresolved import (E0432 handles it).
				return
			}
			raw = resolved
		}
		if fd, ok := raw.(*FnDef); ok {
			if fd.Item != nil && hasAttr(fd.Item.Attrs, "test") {
				ck.errorf(eofPos, "E0601", "`main` function not found in crate")
			}
			return
		}
		// Imported or defined a non-fn as `main` (e.g. `use foo::BAR as main;`).
		ck.errorf(eofPos, "E0601", "`main` function not found in crate")
		return
	}
	// Check glob imports at crate root.
	defs := ck.globDefs(root, "main", nsValue, root, map[*Module]bool{})
	if len(defs) > 0 {
		if ambiguousDefs(defs, c) {
			ck.errorf(eofPos, "E0659", "`main` is ambiguous")
			return
		}
		for _, d := range defs {
			if fd, ok := d.(*FnDef); ok && (fd.Item == nil || !hasAttr(fd.Item.Attrs, "test")) {
				return
			}
		}
	}
	// If root has a glob import into std/unresolved module, stay conservative.
	for _, g := range root.Globs {
		if len(g.Path) > 0 && (g.Path[0] == "std" || g.Path[0] == "core" || g.Path[0] == "alloc") {
			return
		}
	}
	// Standalone `gorust check` runs on library `.rs` files too, so only report
	// missing `main` when the crate is explicitly `#![crate_type = "bin"]`,
	// `#![cfg(false)]` with no items, or a closed non-pub crate whose submodule
	// defines `fn main()`.
	if explicitBin || (hasCfgFalse && len(f.Items) == 0) || (ck.closedCrate() && !hasPubItem && hasSubmodMain(root)) {
		ck.errorf(eofPos, "E0601", "`main` function not found in crate")
	}
}

func hasSubmodMain(root *Module) bool {
	for _, ent := range root.Types {
		if m, ok := ent.(*Module); ok && m != root && m.Crate == root.Crate {
			if _, ok := m.Values["main"].(*FnDef); ok {
				return true
			}
		}
	}
	return false
}

func eofPosOf(src string) syntax.Pos {
	if src == "" {
		return syntax.Pos{Line: 1, Col: 1}
	}
	var line, col int32 = 1, 1
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return syntax.Pos{Line: line, Col: col}
}

// ---------------------------------------------------------------------------
// Extra Import Checks (E0603, E0432, E0433, E0659)

func (ck *checker) checkEmptyUsePrivacy() {
	for _, u := range ck.in.g.emptyUses {
		if len(u.path) >= 2 && !ck.badUses[u.leaf] {
			ck.checkPathPrivacy(u.mod, u.path, u.segPos, false, nsType, u.leaf)
		}
	}
}

// checkExtraImports checks edition-2015 `core`, missing `extern crate alloc`,
// cyclic imports, and invalid macro path imports.
func (ck *checker) checkExtraImports() {
	in := ck.in
	ed := in.g.edition
	for _, u := range in.g.uses {
		if len(u.path) == 0 || ck.badUses[u.leaf] || strings.HasPrefix(u.path[0], "$") {
			continue
		}
		first := u.path[0]
		if first == "" && len(u.path) > 1 {
			first = u.path[1]
		}
		// 1. `use alloc::...` without `extern crate alloc;` or local `mod alloc`.
		if first == "alloc" && (u.mod == nil || u.mod.Crate == in.g.main) && ck.selfContainedFile() && ck.hasRootMain() && !ck.hasExternCrate("alloc") {
			if m, ok := in.lookupName(u.mod, "alloc", nsType).(*Module); !ok || m.Crate != in.g.main {
				if len(u.path) >= 3 && u.path[0] != "" {
					ck.errorf(u.segAt(0), "E0433", "cannot find module or crate `alloc` in this scope")
				} else {
					ck.errorf(u.segAt(0), "E0432", "unresolved import `%s`", strings.Join(u.path, "::"))
				}
				continue
			}
		}
		// 2. Edition 2015: `use core::...` / `use core as _;` without `extern crate core;` (outside `#![no_std]`).
		if ed == syntax.Edition2015 && first == "core" && u.path[0] != "" && ck.selfContainedFile() && ck.hasRootMain() && !hasAttr(ck.file.Attrs, "no_std") && !ck.hasExternCrate("core") {
			if m, ok := in.lookupName(u.mod, "core", nsType).(*Module); !ok || m.Crate != in.g.main {
				ck.errorf(u.segAt(0), "E0432", "unresolved import `%s`", strings.Join(u.path, "::"))
				continue
			}
		}
		// 3. Cyclic imports (e.g. `use ops::{self as std}; use std::collections::{self as ops};`).
		if ck.isCyclicImport(u) {
			ck.errorf(u.segAt(0), "E0432", "unresolved import `%s`", strings.Join(u.path, "::"))
			continue
		}
		// 4. Macro path imports: `#[macro_export]` lives at the crate root, not the defining submodule,
		// and non-exported `macro_rules!` cannot be imported by path from another module.
		if !u.glob && len(u.path) >= 2 {
			ck.checkInvalidMacroImport(u)
		}
	}
}

func (ck *checker) isCyclicImport(u useRecord) bool {
	if u.glob || len(u.path) == 0 || u.path[0] == "" || u.path[0] == "crate" || u.path[0] == "self" || u.path[0] == "super" {
		return false
	}
	// A single-segment import without rename (`use V;`, `use reexported;`) is not a multi-step cycle.
	if len(u.path) == 1 && u.rename == "" {
		return false
	}
	// Detect if resolving the first segment follows an importRef chain back to the name `u` defines.
	defName := u.path[len(u.path)-1]
	if u.rename != "" {
		defName = u.rename
	}
	if defName == "_" || defName == "" || u.path[0] == defName {
		return false
	}
	seen := map[string]bool{defName: true}
	cur := u.path[0]
	for range 8 {
		if cur == defName {
			return true
		}
		if seen[cur] {
			return false
		}
		seen[cur] = true
		ir, ok := u.mod.Types[cur].(*importRef)
		if !ok || len(ir.Path) == 0 {
			return false
		}
		next := ir.Path[0]
		if next == "" || next == "crate" || next == "self" || next == "super" || next == cur {
			return false
		}
		cur = next
	}
	return false
}

func (ck *checker) checkInvalidMacroImport(u useRecord) {
	in := ck.in
	// Only check paths into the user crate.
	var prefix any
	ck.quiet(func() { prefix = in.resolveImport(&importRef{Path: u.path[:len(u.path)-1], From: u.mod}, nsType) })
	pm, ok := prefix.(*Module)
	if !ok || pm == nil || pm.Crate != in.g.main {
		return
	}
	last := u.path[len(u.path)-1]
	// If it resolves in Types or Values of pm, it's a valid non-macro import.
	if in.lookupInModule(pm, last, nsType, map[*Module]bool{}) != nil ||
		in.lookupInModule(pm, last, nsValue, map[*Module]bool{}) != nil {
		return
	}
	// Check if pm.Macros[last] is a macro_rules! defined in pm (not explicitly re-exported via `use`).
	md := pm.Macros[last]
	if md == nil {
		return
	}
	// If pm is the crate root and the macro has #[macro_export], importing `crate::m` IS valid.
	if pm == pm.Crate.Root && md.item != nil && hasAttr(md.item.Attrs, "macro_export") {
		return
	}
	// If pm explicitly imported/re-exported the macro via `use`, allow it.
	if md.importPath != nil {
		return
	}
	for _, u2 := range in.g.uses {
		if u2.mod != pm || u2.glob || len(u2.path) == 0 {
			continue
		}
		defName := u2.path[len(u2.path)-1]
		if u2.rename != "" {
			defName = u2.rename
		}
		if defName == last {
			return
		}
	}
	// A plain `macro_rules!` in a submodule (or `#[macro_export]` accessed through its submodule
	// instead of crate root) cannot be path-imported from pm!
	if md.item != nil && pm != u.mod {
		ck.errorf(u.leaf, "E0432", "unresolved import `%s`", strings.Join(u.path, "::"))
	}
}

// checkReexportPrivacy reports E0364/E0365/E0603 for `pub use` re-exports of
// private or more-restricted items and restricted glob imports.
func (ck *checker) checkReexportPrivacy() {
	if !ck.selfContainedFile() {
		return
	}
	in := ck.in
	for _, u := range in.g.uses {
		if u.item == nil || len(u.path) == 0 || ck.badUses[u.leaf] || u.glob || u.rename == "_" {
			continue
		}
		// Check restricted visibility on the imported item when `u` is `pub use` (unrestricted).
		if u.item.Vis.Pub && u.item.Vis.Scope == "" {
			ck.checkPubReexportOfRestricted(u)
		}
		// Check restricted visibility on glob-imported items in intermediate/final modules
		// (e.g. `pub(super) use crate::m::*;` accessed from outside `super`).
		ck.checkRestrictedPathAccess(u)
	}
}

func (ck *checker) checkPubReexportOfRestricted(u useRecord) {
	in := ck.in
	ir := &importRef{Path: u.path, From: u.mod}
	var entT, entV any
	ck.quiet(func() {
		entT = in.resolveImport(ir, nsType)
		entV = in.resolveImport(ir, nsValue)
	})
	if entT == nil && entV == nil {
		return
	}
	// If at least one namespace is genuinely unrestricted `pub`, `pub use` is valid!
	hasPublic := false
	hasRestricted := false
	for _, ent := range []any{entT, entV} {
		if ent == nil {
			continue
		}
		vis, mod, ok := entityVisAndMod(ent)
		if !ok || mod == nil || mod.Crate != in.g.main {
			hasPublic = true
			continue
		}
		if vis.Pub && vis.Scope == "" {
			hasPublic = true
		} else {
			hasRestricted = true
		}
	}
	if !hasPublic && hasRestricted {
		name := u.path[len(u.path)-1]
		code := "E0364"
		if _, isMod := entT.(*Module); isMod {
			code = "E0365"
		}
		ck.errorf(u.leaf, code, "`%s` is only public within the crate, and cannot be re-exported outside", name)
	}
}

func (ck *checker) checkRestrictedPathAccess(u useRecord) {
	in := ck.in
	if len(u.path) < 2 {
		return
	}
	for k := 1; k < len(u.path); k++ {
		var prefix any
		ck.quiet(func() { prefix = in.resolveImport(&importRef{Path: u.path[:k], From: u.mod}, nsType) })
		pm, ok := prefix.(*Module)
		if !ok || pm == nil || pm.Crate != in.g.main {
			return
		}
		name := u.path[k]
		ns := nsType
		if k == len(u.path)-1 {
			ns = -1
		}
		// Check direct entry in pm with restricted visibility (`pub(super)`, `pub(in ...)`, `pub(self)`).
		if ck.memberRestrictedFrom(pm, name, ns, u.mod) {
			ck.errorf(u.segAt(k), "E0603", "%s `%s` is private", privateKind(pm, name, ns), name)
			return
		}
		// Check if `pm` only provides `name` through glob imports whose visibility doesn't allow `u.mod`.
		if !hasEntry(pm, name, nsType) && (ns != -1 || !hasEntry(pm, name, nsValue)) {
			if ck.globOnlyRestricted(pm, name, ns, u.mod) {
				ck.errorf(u.segAt(k), "E0603", "item import `%s` is private", name)
				return
			}
		}
	}
}

func (ck *checker) memberRestrictedFrom(pm *Module, name string, ns int, from *Module) bool {
	if realModule(from).within(realModule(pm)) {
		return false
	}
	checkOne := func(ent any, oneNS int) bool {
		if ent == nil {
			return false
		}
		if ir, isIR := ent.(*importRef); isIR {
			// Check the UseItem's visibility AND whether the re-exported target in oneNS is public enough.
			if uvis, ok := ck.findUseVis(pm, name); ok {
				if !ck.visAllows(from, pm, uvis) {
					return true
				}
				// Even if `pub use super::foo;`, if the item in `oneNS` (e.g. `mod foo`) is NOT visible
				// outside `pm`, then `pub use` only re-exported the OTHER namespace (e.g. `pub fn foo`)!
				var target any
				ck.quiet(func() { target = ck.in.resolveImport(ir, oneNS) })
				if tv, tm, ok := entityVisAndMod(target); ok && tm != nil && tm.Crate == ck.in.g.main {
					if !ck.visAllows(from, tm, tv) {
						return true
					}
				}
			}
			return false
		}
		vis, mod, ok := entityVisAndMod(ent)
		if !ok || mod == nil || mod.Crate != ck.in.g.main {
			return false
		}
		return !ck.visAllows(from, mod, vis)
	}
	if ns == nsType {
		return checkOne(pm.Types[name], nsType)
	}
	if ns == nsValue {
		return checkOne(pm.Values[name], nsValue)
	}
	// ns == -1: restricted only if EVERY namespace where pm defines name is restricted.
	hasT := pm.Types[name] != nil
	hasV := pm.Values[name] != nil
	if !hasT && !hasV {
		return false
	}
	if hasT && !checkOne(pm.Types[name], nsType) {
		return false
	}
	if hasV && !checkOne(pm.Values[name], nsValue) {
		return false
	}
	return true
}

func (ck *checker) findUseVis(m *Module, name string) (syntax.Vis, bool) {
	for _, u := range ck.in.g.uses {
		if u.mod != m || u.glob || u.item == nil || len(u.path) == 0 {
			continue
		}
		bound := u.path[len(u.path)-1]
		if u.rename != "" {
			bound = u.rename
		}
		if bound == name {
			return u.item.Vis, true
		}
	}
	return syntax.Vis{}, false
}

func (ck *checker) globOnlyRestricted(pm *Module, name string, ns int, from *Module) bool {
	if realModule(from).within(realModule(pm)) {
		return false
	}
	foundAny := false
	foundVisible := false
	for _, u := range ck.in.g.uses {
		if u.mod != pm || !u.glob || u.item == nil {
			continue
		}
		var target any
		ck.quiet(func() { target = ck.in.resolveImport(&importRef{Path: u.path, From: u.mod}, nsType) })
		tm, ok := target.(*Module)
		if !ok || tm == nil {
			continue
		}
		nss := []int{ns}
		if ns < 0 {
			nss = []int{nsType, nsValue}
		}
		for _, n := range nss {
			ent := ck.in.lookupInModule(tm, name, n, map[*Module]bool{})
			if ent == nil {
				continue
			}
			foundAny = true
			if ck.visAllows(from, pm, u.item.Vis) {
				tv, tmod, ok := entityVisAndMod(ent)
				if !ok || tmod == nil || tmod.Crate != ck.in.g.main || ck.visAllows(from, tmod, tv) {
					foundVisible = true
				}
			}
		}
	}
	return foundAny && !foundVisible
}

func entityVisAndMod(ent any) (syntax.Vis, *Module, bool) {
	switch d := ent.(type) {
	case *FnDef:
		if d.Item != nil {
			return d.Item.Vis, d.Mod, true
		}
	case *TypeDef:
		switch it := d.Item.(type) {
		case *syntax.StructItem:
			return it.Vis, d.Mod, true
		case *syntax.EnumItem:
			return it.Vis, d.Mod, true
		}
	case *TraitDef:
		if d.Item != nil {
			return d.Item.Vis, d.Mod, true
		}
	case *TypeAlias:
		if d.Item != nil {
			return d.Item.Vis, d.Mod, true
		}
	case *VariantDef:
		if d.Def != nil {
			return entityVisAndMod(d.Def)
		}
	case *ConstDef:
		return syntax.Vis{Pub: !d.Mod.isPrivate(d.Name, nsValue)}, d.Mod, true
	case *Module:
		if d.Parent != nil {
			return syntax.Vis{Pub: !d.Parent.isPrivate(d.Name, nsType)}, d.Parent, true
		}
	}
	return syntax.Vis{Pub: true}, nil, false
}

// ---------------------------------------------------------------------------
// E0659: Edition 2024 `panic!` glob/prelude ambiguity

func (ck *checker) checkEdition2024PanicAmbiguity(f *syntax.File) {
	if ck.in.g.edition < syntax.Edition2024 {
		return
	}
	noImplicitPrelude := false
	for _, a := range f.Attrs {
		if a.Path == "no_implicit_prelude" {
			noImplicitPrelude = true
		}
	}
	// Map each module to the distinct panic macro sources it glob-imports (e.g. "core", "std", or user mod path).
	type panicSrc struct {
		coreGlob bool
		stdGlob  bool
		userGlob bool
		renames  map[string]map[string]bool // renamed name -> set of sources ("core", "std")
	}
	modPanic := map[*Module]*panicSrc{}
	getSrc := func(m *Module) *panicSrc {
		ps := modPanic[m]
		if ps == nil {
			ps = &panicSrc{renames: map[string]map[string]bool{}}
			modPanic[m] = ps
		}
		return ps
	}
	// Track which modules re-export core/std prelude globs or renamed `panic`.
	modReexports := map[*Module]string{}                  // mod -> "core" or "std"
	modRenameReexports := map[*Module]map[string]string{} // mod -> alias -> "core"/"std"
	for _, u := range ck.in.g.uses {
		if len(u.path) >= 3 && u.path[1] == "prelude" && u.path[2] == "v1" {
			src := u.path[0]
			if src != "core" && src != "std" {
				continue
			}
			if u.glob {
				if u.item != nil && u.item.Vis.Pub {
					modReexports[u.mod] = src
				}
				ps := getSrc(u.mod)
				if src == "core" {
					ps.coreGlob = true
				} else {
					ps.stdGlob = true
				}
			} else if len(u.path) == 4 && u.path[3] == "panic" && u.rename != "" {
				if u.item != nil && u.item.Vis.Pub {
					if modRenameReexports[u.mod] == nil {
						modRenameReexports[u.mod] = map[string]string{}
					}
					modRenameReexports[u.mod][u.rename] = src
				}
			}
		}
	}
	// Propagate `use m1::*;` where `m1` re-exports core/std prelude or user `macro_rules! panic`.
	for _, u := range ck.in.g.uses {
		if !u.glob {
			continue
		}
		var target any
		ck.quiet(func() { target = ck.in.resolveImport(&importRef{Path: u.path, From: u.mod}, nsType) })
		tm, ok := target.(*Module)
		if !ok || tm == nil {
			continue
		}
		ps := getSrc(u.mod)
		switch modReexports[tm] {
		case "core":
			ps.coreGlob = true
		case "std":
			ps.stdGlob = true
		}
		for alias, src := range modRenameReexports[tm] {
			if ps.renames[alias] == nil {
				ps.renames[alias] = map[string]bool{}
			}
			ps.renames[alias][src] = true
		}
		if _, hasUserPanic := tm.Macros["panic"]; hasUserPanic && tm.Crate == ck.in.g.main {
			ps.userGlob = true
		}
	}
	if len(modPanic) == 0 {
		return
	}
	// Walk function bodies to find `panic!(...)` or `<alias>!(...)` calls in scopes with conflicting sources.
	ck.walkPanicCalls(f.Items, ck.in.g.main.Root, noImplicitPrelude, func(m *Module, macName string) bool {
		var hasCore, hasStd, hasUser bool
		renameSrcs := map[string]bool{}
		for scope := m; scope != nil; scope = scope.Parent {
			if ps := modPanic[scope]; ps != nil {
				hasCore = hasCore || ps.coreGlob
				hasStd = hasStd || ps.stdGlob
				hasUser = hasUser || ps.userGlob
				for s := range ps.renames[macName] {
					renameSrcs[s] = true
				}
			}
		}
		if macName == "panic" {
			if hasCore && hasStd {
				return true
			}
			if noImplicitPrelude && hasUser {
				return true
			}
		}
		return len(renameSrcs) >= 2
	})
}

func (ck *checker) walkPanicCalls(items []syntax.Item, mod *Module, noImplicitPrelude bool, isAmbig func(*Module, string) bool) {
	for _, it := range items {
		switch it := it.(type) {
		case *syntax.ModItem:
			if it.Inline {
				if child, ok := mod.Types[it.Name].(*Module); ok {
					ck.walkPanicCalls(it.Items, child, noImplicitPrelude, isAmbig)
				}
			}
		case *syntax.FnItem:
			if it.Body != nil {
				ck.walkPanicBlock(it.Body, mod, isAmbig)
			}
		}
	}
}

func (ck *checker) walkPanicBlock(b *syntax.BlockExpr, mod *Module, isAmbig func(*Module, string) bool) {
	if b == nil {
		return
	}
	bm := mod
	if m, ok := ck.in.g.blockMods[b]; ok {
		bm = m
	}
	for _, s := range b.Stmts {
		visitSyntax(s, func(n any) bool {
			if sub, ok := n.(*syntax.BlockExpr); ok && sub != b {
				ck.walkPanicBlock(sub, bm, isAmbig)
				return false
			}
			if mc, ok := n.(*syntax.MacroCall); ok && mc.Path != nil && len(mc.Path.Segments) == 1 && !mc.Path.Global {
				name := mc.Path.Segments[0].Name
				if isAmbig(bm, name) {
					ck.errorf(mc.Path.Pos, "E0659", "`%s` is ambiguous", name)
				}
			}
			return true
		})
	}
}

var stdFloatModConsts = map[string]bool{
	"RADIX": true, "MANTISSA_DIGITS": true, "DIGITS": true, "EPSILON": true,
	"MIN": true, "MIN_POSITIVE": true, "MAX": true,
	"MIN_EXP": true, "MAX_EXP": true, "MIN_10_EXP": true, "MAX_10_EXP": true,
	"NAN": true, "INFINITY": true, "NEG_INFINITY": true,
}

// checkDeriveAbsolutePaths reports E0433 for single-segment `#[derive(::Unknown)]`
// paths whose leading global segment names no known crate or root macro.
func (ck *checker) checkDeriveAbsolutePaths(f *syntax.File) {
	if f == nil || !ck.selfContainedFile() {
		return
	}
	visitSyntax(f, func(n any) bool {
		it, ok := n.(syntax.Item)
		if !ok {
			return true
		}
		if !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		for _, a := range itemAttrs(it) {
			if a.Path != "derive" {
				continue
			}
			toks := a.Tokens
			if len(toks) >= 2 && toks[0].Is("(") && toks[len(toks)-1].Is(")") {
				toks = toks[1 : len(toks)-1]
			}
			// Split top-level comma-separated derive entries.
			start := 0
			for i := 0; i <= len(toks); i++ {
				if i < len(toks) && !toks[i].Is(",") {
					continue
				}
				entry := toks[start:i]
				start = i + 1
				if len(entry) == 2 && entry[0].Is("::") && entry[1].Kind == syntax.Ident {
					head := entry[1].Text
					if head != "std" && head != "core" && head != "alloc" && !ck.hasExternCrate(head) {
						if _, ok := ck.in.g.main.Root.Types[head]; !ok {
							if _, okm := ck.in.g.main.Root.Macros[head]; !okm {
								ck.errorf(entry[0].Pos, "E0433", "cannot find derive macro `%s` in this scope", head)
							}
						}
					}
				}
			}
		}
		return true
	})
}
