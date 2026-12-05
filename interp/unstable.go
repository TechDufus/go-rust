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
	"mem::DropGuard":        "drop_guard",
	"mem::TransmuteFrom":    "transmutability",
	"mem::conjure_zst":      "mem_conjure_zst",
	"mem::type_info":        "type_info",
	"clone::UseCloned":      "ergonomic_clones",
	"clone::Share":          "share_trait",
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

// unstableStdPath reports E0658 at pos when segs (a path) names, or passes
// through, an unstable std item.
func (ck *checker) unstableStdPath(segs []string, pos syntax.Pos) {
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
			if f := unstableStd[strings.Join(segs[1:i], "::")]; f != "" {
				ck.errorf(pos, "E0658", "use of unstable library feature `%s`", f)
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
			ck.unstableStdPath(u.path, u.leaf)
		}
	}
}

// featuresOn reports whether the crate enables any unstable feature.
func (ck *checker) featuresOn() bool {
	for _, a := range ck.crateAttrs {
		if a.Inner && a.Path == "feature" {
			return true
		}
	}
	return false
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
