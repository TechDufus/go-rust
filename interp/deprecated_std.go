package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// deprecatedStdMethods are std methods marked #[deprecated], by receiver
// class: the path rustc names in the `deprecated` lint and its note.
var deprecatedStdMethods = map[string]map[string][2]string{
	"str": {
		"trim_left":          {"core::str::<impl str>::trim_left", "superseded by `trim_start`"},
		"trim_right":         {"core::str::<impl str>::trim_right", "superseded by `trim_end`"},
		"trim_left_matches":  {"core::str::<impl str>::trim_left_matches", "superseded by `trim_start_matches`"},
		"trim_right_matches": {"core::str::<impl str>::trim_right_matches", "superseded by `trim_end_matches`"},
	},
	"slice": {
		"connect": {"std::slice::<impl [T]>::connect", "renamed to join"},
	},
	"atomic": {
		"compare_and_swap": {"std::sync::atomic::Atomic::<%s>::compare_and_swap", "Use `compare_exchange` or `compare_exchange_weak` instead"},
	},
	"error": {
		"description": {"std::error::Error::description", "use the Display impl or to_string()"},
		"cause":       {"std::error::Error::cause", "replaced by Error::source, which can support downcasting"},
	},
}

func (ck *checker) reportDeprecatedStd(pos syntax.Pos, class, method, arg string) {
	d, ok := deprecatedStdMethods[class][method]
	if !ok || !ck.lintDenied("deprecated") {
		return
	}
	path := d[0]
	if arg != "" {
		path = strings.Replace(path, "%s", arg, 1)
	}
	ck.errorf(pos, "", "use of deprecated method `%s`: %s", path, d[1])
}

// stdDeprecatedMethod reports the deprecated lint (where denied) for a call
// of a deprecated std method: on str / String, slices / arrays / Vec,
// integer atomics, and `dyn Error`. Methods of user types are not judged.
func (ck *checker) stdDeprecatedMethod(e *syntax.MethodCallExpr, recv *Ty) {
	b := derefBase(recv)
	if b == nil {
		return
	}
	if b.K == TyDyn {
		for _, tr := range b.Traits {
			if tr != nil && tr.Name == "Error" && tr.Mod != nil && tr.Mod.Crate == ck.in.g.std {
				ck.reportDeprecatedStd(e.Pos, "error", e.Method, "")
			}
		}
		return
	}
	if !b.known() {
		return
	}
	switch d := b.Def; {
	case d == strDef || d == stringDef:
		ck.reportDeprecatedStd(e.Pos, "str", e.Method, "")
	case d == sliceDef || d == vecDef || d == arrayDef:
		ck.reportDeprecatedStd(e.Pos, "slice", e.Method, "")
	case d.Kind == TDNative && strings.HasPrefix(d.Name, "Atomic"):
		n := strings.ToLower(strings.TrimPrefix(d.Name, "Atomic"))
		if _, ok := intKindByName(n); ok {
			ck.reportDeprecatedStd(e.Pos, "atomic", e.Method, n)
		}
	}
}

// stdDeprecatedPath reports `str::trim_left(s)`: a deprecated str method
// called through the primitive's path.
func (ck *checker) stdDeprecatedPath(pe *syntax.PathExpr) {
	p := pe.Path
	if p == nil || p.QSelf != nil || len(p.Segments) != 2 || p.Segments[0].Name != "str" || p.Segments[0].Args != nil {
		return
	}
	if _, ok := deprecatedStdMethods["str"][p.Segments[1].Name]; !ok || !ck.lintDenied("deprecated") {
		return
	}
	var ent any
	ck.quiet(func() {
		ent = ck.in.resolvePathIn(&syntax.Path{Global: p.Global, Segments: p.Segments[:1]}, nsType, ck.mod, nil)
	})
	if ent != strDef {
		return
	}
	ck.reportDeprecatedStd(p.Segments[1].Pos, "str", p.Segments[1].Name, "")
}
