package interp

import (
	"slices"

	"github.com/TechDufus/go-rust/syntax"
)

// Ambiguous names (E0659): a name a module neither declares nor imports
// by name, but that two of its glob imports provide with different
// definitions, is an error where it is used. Glob imports bring in the
// names the importing module can see: private items and non-`pub`
// imports of the globbed module stay hidden from modules outside it.
// Only names whose candidates are all items of the user crate are judged
// (gorust's std is not laid out exactly as std).

// globAmbiguity reports E0659 for the first segment of path (looked up in
// the current scope chain) or a later one (looked up in the module its
// prefix names) that is ambiguous between glob imports. ns is the
// namespace of the path's last segment.
func (ck *checker) globAmbiguity(path *syntax.Path, ns int) {
	if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
		return
	}
	segs := path.Segments
	segNs := func(i int) int {
		if i < len(segs)-1 {
			return nsType
		}
		return ns
	}
	if !path.Global {
		switch name := segs[0].Name; name {
		case "self", "super", "crate", "Self", "std", "core", "alloc":
		default:
			for scope := ck.mod; scope != nil; scope = scope.Parent {
				if hasEntry(scope, name, segNs(0)) {
					if ck.entryAmbiguous(scope, name, segNs(0)) {
						ck.ambiguityErr(segs[0])
						return
					}
					break
				}
				if defs := ck.globDefs(scope, name, segNs(0), scope, map[*Module]bool{}); len(defs) > 0 {
					if ambiguousDefs(defs, ck.in.g.main) {
						ck.ambiguityErr(segs[0])
						return
					}
					break
				}
				if !scope.isBlock {
					break
				}
			}
		}
	}
	for i := 1; i < len(segs); i++ {
		var prefix any
		ck.quiet(func() {
			prefix = ck.in.resolvePathIn(&syntax.Path{Pos: path.Pos, Global: path.Global, Segments: segs[:i]}, nsType, ck.mod, nil)
		})
		m, ok := prefix.(*Module)
		if !ok {
			return // types and enums: their members are not glob-imported
		}
		name := segs[i].Name
		if hasEntry(m, name, segNs(i)) {
			continue
		}
		if defs := ck.globDefs(m, name, segNs(i), ck.mod, map[*Module]bool{}); ambiguousDefs(defs, ck.in.g.main) {
			ck.ambiguityErr(segs[i])
			return
		}
	}
}

// useAmbiguity reports E0659 for an import whose first, intermediate, or
// last segment is ambiguous (via glob imports or uniform-paths conflict
// with the extern prelude).
func (ck *checker) useAmbiguity(u useRecord) {
	if len(u.path) == 0 {
		return
	}
	first := u.path[0]
	// Uniform paths (edition 2018+): `use std::...` / `use core;` is
	// ambiguous when a macro-expanded local module or a glob-imported
	// user item also defines that extern-prelude crate name.
	if (ck.in.g.edition == 0 || ck.in.g.edition >= syntax.Edition2018) &&
		(first == "std" || first == "core" || first == "alloc") {
		if m, ok := u.mod.Types[first].(*Module); ok && m.fromMacro {
			if pos := u.segAt(0); pos.Line > 0 {
				ck.errorf(pos, "E0659", "`%s` is ambiguous", first)
				return
			}
		}
		if isOwnImportOrAbsent(u.mod, first, nsType, u.path) {
			for _, d := range ck.globDefs(u.mod, first, nsType, u.mod, map[*Module]bool{}) {
				if definedIn(d, ck.in.g.main) {
					if pos := u.segAt(0); pos.Line > 0 {
						ck.errorf(pos, "E0659", "`%s` is ambiguous", first)
						return
					}
				}
			}
		}
	}
	// First segment glob ambiguity (`use V;`, `use bar::bar;`).
	switch first {
	case "", "self", "super", "crate", "std", "core", "alloc":
	default:
		nss := []int{nsType}
		if len(u.path) == 1 {
			nss = []int{nsType, nsValue}
		}
		for _, ns := range nss {
			if !isOwnImportOrAbsent(u.mod, first, ns, u.path) {
				continue
			}
			if defs := ck.globDefs(u.mod, first, ns, u.mod, map[*Module]bool{}); ambiguousDefs(defs, ck.in.g.main) {
				if pos := u.segAt(0); pos.Line > 0 {
					ck.errorf(pos, "E0659", "`%s` is ambiguous", first)
					return
				}
			}
		}
	}
	// Intermediate segments of `use a::b::c;`.
	for k := 1; k < len(u.path)-1; k++ {
		if u.path[k-1] == "" {
			continue
		}
		if ck.importAmbiguous(&importRef{Path: u.path[:k+1], From: u.mod}, nsType) {
			if pos := u.segAt(k); pos.Line > 0 {
				ck.errorf(pos, "E0659", "`%s` is ambiguous", u.path[k])
				return
			}
		}
	}
	// Last segment.
	last := u.segAt(len(u.path) - 1)
	if last.Line == 0 {
		return
	}
	ir := &importRef{Path: u.path, From: u.mod}
	for _, ns := range []int{nsType, nsValue} {
		if ck.importAmbiguous(ir, ns) {
			ck.errorf(last, "E0659", "`%s` is ambiguous", u.path[len(u.path)-1])
			return
		}
	}
}

// isOwnImportOrAbsent reports whether m has no entry for name in ns, or its
// entry is the single-import record created for uPath itself (so resolving
// uPath's first segment must look past itself to glob imports).
func isOwnImportOrAbsent(m *Module, name string, ns int, uPath []string) bool {
	table := m.Values
	if ns == nsType {
		table = m.Types
	}
	e, ok := table[name]
	if !ok {
		return true
	}
	ir, isIR := e.(*importRef)
	return isIR && slices.Equal(ir.Path, uPath)
}

// entryAmbiguous reports whether the entry of name in m (namespace ns) is
// an import of a glob-ambiguous item.
func (ck *checker) entryAmbiguous(m *Module, name string, ns int) bool {
	table := m.Values
	if ns == nsType {
		table = m.Types
	}
	ir, ok := table[name].(*importRef)
	return ok && ck.importAmbiguous(ir, ns)
}

// importAmbiguous reports whether import ir names (in namespace ns) an
// item that the module its prefix names provides only through glob
// imports with different definitions.
func (ck *checker) importAmbiguous(ir *importRef, ns int) bool {
	if len(ir.Path) < 2 || ir.Path[0] == "" && len(ir.Path) < 3 {
		return false
	}
	var prefix any
	ck.quiet(func() {
		prefix = ck.in.resolveImport(&importRef{Path: ir.Path[:len(ir.Path)-1], From: ir.From}, nsType)
	})
	m, ok := prefix.(*Module)
	if !ok {
		return false
	}
	name := ir.Path[len(ir.Path)-1]
	return !hasEntry(m, name, ns) && ambiguousDefs(ck.globDefs(m, name, ns, ir.From, map[*Module]bool{}), ck.in.g.main)
}

func (ck *checker) ambiguityErr(seg syntax.PathSegment) {
	if seg.Pos.Line > 0 {
		ck.errorf(seg.Pos, "E0659", "`%s` is ambiguous", seg.Name)
	}
}

// hasEntry reports whether m declares or imports name by name in ns.
func hasEntry(m *Module, name string, ns int) bool {
	table := m.Values
	if ns == nsType {
		table = m.Types
	}
	_, ok := table[name]
	return ok
}

// globDefs returns the definitions name has through m's glob imports, as
// seen from module from.
func (ck *checker) globDefs(m *Module, name string, ns int, from *Module, seen map[*Module]bool) []any {
	var out []any
	for _, g := range m.Globs {
		if !g.pub && !from.within(m) {
			continue // a private glob import re-exports nothing
		}
		var target any
		if len(g.Path) == 0 {
			target = g.From.Crate.Root // edition 2015 `use *;`
		} else {
			ck.quiet(func() { target = ck.in.resolveImport(g, nsType) })
		}
		switch t := target.(type) {
		case *Module:
			out = append(out, ck.visibleDefs(t, name, ns, from, seen)...)
		case *TypeDef:
			if t.Kind == TDEnum {
				if i, ok := t.VariantIdx[name]; ok {
					out = append(out, t.Variants[i])
				}
			}
		}
	}
	return out
}

// visibleDefs returns what name means in module t as seen from module
// from: its own entry when it has one (nothing when that is not visible),
// else what its globs provide.
func (ck *checker) visibleDefs(t *Module, name string, ns int, from *Module, seen map[*Module]bool) []any {
	if seen[t] {
		return nil
	}
	seen[t] = true
	table := t.Values
	if ns == nsType {
		table = t.Types
	}
	if e, ok := table[name]; ok {
		if t.isPrivate(name, ns) && !from.within(t) {
			return nil
		}
		if ir, ok := e.(*importRef); ok {
			var r any
			ck.quiet(func() { r = ck.in.resolveImport(ir, ns) })
			if r == nil {
				return nil
			}
			return []any{r}
		}
		return []any{e}
	}
	return ck.globDefs(t, name, ns, from, seen)
}

// ambiguousDefs reports whether defs holds at least two distinct
// definitions, all items of crate main.
func ambiguousDefs(defs []any, main *Crate) bool {
	if len(defs) < 2 {
		return false
	}
	for _, d := range defs {
		if !definedIn(d, main) {
			return false
		}
	}
	for _, d := range defs[1:] {
		if d != defs[0] {
			return true
		}
	}
	return false
}

// definedIn reports whether d is an item declared in crate c.
func definedIn(d any, c *Crate) bool {
	var m *Module
	switch d := d.(type) {
	case *Module:
		return d.Crate == c
	case *TypeDef:
		m = d.Mod
	case *TypeAlias:
		m = d.Mod
	case *FnDef:
		m = d.Mod
	case *TraitDef:
		m = d.Mod
	case *ConstDef:
		m = d.Mod
	case *VariantDef:
		if d.Def != nil {
			m = d.Def.Mod
		}
	}
	return m != nil && m.Crate == c
}
