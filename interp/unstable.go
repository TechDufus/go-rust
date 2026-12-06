package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Unstable std library items (E0658, "use of unstable library feature"):
// paths into std, core or alloc naming an item std marks #[unstable], the
// attributes and macros of unstable library features, and calling an Fn
// trait method by name. Judged only when the crate enables no feature (see
// featureGates); the table lists items rustc's own tests use, keyed by the
// path below the crate root, with the feature std gates them behind.
var unstableStd = map[string]string{
	"intrinsics":            "core_intrinsics",
	"future::AsyncDrop":     "async_drop",
	"future::async_drop":    "async_drop",
	"marker::ConstParamTy_": "const_param_ty_trait",
	"marker::Reborrow":      "reborrow",
	"marker::CoerceShared":  "reborrow",
	"mem::TransmuteFrom":    "transmutability",
	"mem::conjure_zst":      "mem_conjure_zst",
	"mem::type_info":        "type_info",
	"clone::UseCloned":      "ergonomic_clones",
	"clone::Share":          "share_trait",
	"ops::FnPtr":            "fn_static",
	"field":                 "field_representing_type_raw",
	"from":                  "derive_from",
	"marker::CoercePointee": "derive_coerce_pointee",
	// Crate-qualified: std's module of the same name is stable.
	"core::io": "core_io",
}

// unstableDerives are std derive macros of unstable library features.
var unstableDerives = map[string]string{"From": "derive_from", "CoercePointee": "derive_coerce_pointee"}

// stdArgMacros are std macros whose arguments are expressions.
var stdArgMacros = map[string]bool{
	"print": true, "println": true, "eprint": true, "eprintln": true, "format": true,
	"write": true, "writeln": true, "panic": true, "assert": true, "assert_eq": true,
	"assert_ne": true, "vec": true, "dbg": true,
}

// unstableAttrs are attributes of unstable library features.
var unstableAttrs = map[string]string{
	"bench":          "test",
	"test_case":      "custom_test_frameworks",
	"derive_const":   "derive_const",
	"cfg_accessible": "cfg_accessible",
	"eii":            "extern_item_impls",
}

// unstableMacros are builtin macros of unstable library features.
var unstableMacros = map[string]bool{"trace_macros": true, "log_syntax": true, "concat_idents": true}

// fnTraitCalls are the methods of the Fn traits, callable by name only with
// the `fn_traits` feature.
var fnTraitCalls = map[string]bool{"call": true, "call_mut": true, "call_once": true}

// stableIntrinsics are stable items std re-exports through the unstable
// `intrinsics` module, which may be named through it.
var stableIntrinsics = map[string]bool{"copy": true, "copy_nonoverlapping": true, "write_bytes": true, "transmute": true}

// unstableStdPath reports E0658 when segs (a path) names, or passes
// through, an unstable std item: at pos, or at the segment of an unstable
// module the path passes through when segPos gives segment positions.
func (ck *checker) unstableStdPath(segs []string, pos syntax.Pos, segPos []syntax.Pos) {
	if len(segs) < 2 {
		return
	}
	switch segs[0] {
	case "std", "core", "alloc":
		if _, user := ck.in.g.main.Root.Types[segs[0]].(*Module); user {
			return
		}
		if segs[1] == "intrinsics" && len(segs) > 2 && stableIntrinsics[segs[2]] {
			return
		}
		for i := 2; i <= len(segs); i++ {
			f := unstableStd[strings.Join(segs[1:i], "::")]
			if f == "" {
				f = unstableStd[strings.Join(segs[:i], "::")]
			}
			if f != "" {
				at := pos
				if i < len(segs) && i-1 < len(segPos) && segPos[i-1].Line > 0 && strings.Join(segs[:i], "::") == "core::io" {
					at = segPos[i-1]
				}
				ck.errorf(at, "E0658", "use of unstable library feature `%s`", f)
				return
			}
		}
	case "Fn", "FnMut", "FnOnce":
		if len(segs) == 2 && fnTraitCalls[segs[1]] && !ck.userNamed(segs[0]) {
			ck.errorf(pos, "E0658", "use of unstable library feature `fn_traits`")
		}
	}
}

// userNamed reports whether name resolves, in the current module, to an
// item of the user crate (which shadows std's).
func (ck *checker) userNamed(name string) bool {
	var ent any
	ck.quiet(func() { ent = ck.in.lookupName(ck.mod, name, nsType) })
	switch d := ent.(type) {
	case *TraitDef:
		return d.Mod != nil && d.Mod.Crate == ck.in.g.main
	case *TypeDef:
		return d.Mod != nil && d.Mod.Crate == ck.in.g.main
	case *Module:
		return d.Crate == ck.in.g.main
	}
	return false
}

// unstableImports runs unstableStdPath over the user crate's imports.
func (ck *checker) unstableImports() {
	for _, u := range ck.in.g.uses {
		if u.mod != nil && u.mod.Crate == ck.in.g.main && u.leaf.Line > 0 {
			ck.unstableStdPath(u.path, u.leaf, u.segPos)
			if !u.self || u.glob {
				prefix := u.path
				if !u.glob {
					if len(u.path) < 2 {
						continue
					}
					prefix = u.path[:len(u.path)-1]
				}
				var ent any
				ck.quiet(func() { ent = ck.in.resolveImport(&importRef{Path: prefix, From: u.mod}, nsType) })
				if td, isTrait := ent.(*TraitDef); isTrait {
					last := u.path[len(u.path)-1]
					if u.glob || td.Fns[last] != nil || td.Consts[last] != nil || td.Types[last] != nil {
						ck.errorf(u.leaf, "E0658", "`use` associated items of traits is unstable")
					}
				}
			}
		}
	}
}

// blanketProvides reports whether a blanket impl of the user crate (the only
// kind of user impl a closure or fn type can have) provides method name.
func (ck *checker) blanketProvides(name string) bool {
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Mod == nil || bi.Mod.Crate != ck.in.g.main {
			continue
		}
		if _, ok := bi.Fns[name]; ok {
			return true
		}
		if bi.Trait != nil && ck.in.traitDefaultFn(bi.Trait, name) != nil {
			return true
		}
	}
	return false
}

// importsName reports whether a use of the user crate binds, or may bind
// through a glob, name to an item outside std (`use derive_more::From;`
// and `use derive_more::*;` shadow std's derive).
func (ck *checker) importsName(name string) bool {
	for _, u := range ck.in.g.uses {
		if u.mod == nil || u.mod.Crate != ck.in.g.main || len(u.path) == 0 {
			continue
		}
		if u.path[0] == "std" || u.path[0] == "core" || u.path[0] == "alloc" {
			continue
		}
		if u.glob {
			return true
		}
		bound := u.rename
		if bound == "" {
			bound = u.path[len(u.path)-1]
		}
		if bound == name {
			return true
		}
	}
	return false
}

// fnBoundParam reports whether t is a type parameter in scope bounded by
// a std Fn trait.
func (ck *checker) fnBoundParam(t *Ty) bool {
	if t == nil || t.K != TyParam {
		return false
	}
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, t.Name) {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			switch n := b.Trait.Segments[len(b.Trait.Segments)-1].Name; n {
			case "Fn", "FnMut", "FnOnce":
				if len(b.Trait.Segments) > 1 || !ck.userNamed(n) {
					return true
				}
			}
		}
	}
	return false
}
