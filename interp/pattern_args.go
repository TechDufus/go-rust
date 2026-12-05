package interp

import "github.com/TechDufus/go-rust/syntax"

// The Pattern argument of str methods (E0277). std implements Pattern for
// char, &str, &String, &&str, char arrays and slices and FnMut(char) ->
// bool, so an owned String, a number, a bool or a `&char` passed where a
// pattern is expected (`s.contains(owned)`, `s.strip_suffix(b'\n')`) is
// rejected at the argument.

// patternArg maps str methods to the index of their Pattern argument.
var patternArg = map[string]int{
	"contains": 0, "starts_with": 0, "ends_with": 0, "find": 0, "rfind": 0,
	"split": 0, "rsplit": 0, "split_terminator": 0, "rsplit_terminator": 0,
	"split_inclusive": 0, "matches": 0, "rmatches": 0, "match_indices": 0,
	"rmatch_indices": 0, "trim_matches": 0, "trim_start_matches": 0,
	"trim_end_matches": 0, "strip_prefix": 0, "strip_suffix": 0, "replace": 0,
	"replacen": 0, "split_once": 0, "rsplit_once": 0, "splitn": 1, "rsplitn": 1,
}

// patternArgs checks the Pattern argument of method call e on recv.
func (ck *checker) patternArgs(e *syntax.MethodCallExpr, recv *Ty) {
	k, ok := patternArg[e.Method]
	if !ok || k >= len(e.Args) || ck.in.g.userMethods[e.Method] {
		return
	}
	if rb := derefBase(recv); !rb.known() || rb.Def != strDef && rb.Def != stringDef {
		return
	}
	a := e.Args[k]
	t := ck.exprTys[a]
	if !t.known() {
		return
	}
	d := t.Def
	bad := d == stringDef || isIntDef(d) || isFloatDef(d) || d == litIntDef || d == litFloatDef || d == boolDef
	if d == refDef {
		inner := t.arg(0)
		bad = inner.known() && inner.Def == charDef
	}
	if bad {
		ck.errorf(leftmost(a).ExprPos(), "E0277", "the trait bound `%s: Pattern` is not satisfied", diagTypeName(t))
	}
}
