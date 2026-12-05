package interp

import "github.com/TechDufus/go-rust/syntax"

// Generic arguments in the wrong order (E0747). Arguments are matched
// against the declaration's parameters in order, lifetimes first: when
// the first argument is not a lifetime, the lifetime parameters are
// elided. The first argument of the wrong kind is reported ("lifetime
// provided when a constant was expected"). A path argument (`N`) may be
// a type or a constant and matches either.

func (ck *checker) argOrder(path *syntax.Path) {
	if path == nil || len(path.Segments) == 0 {
		return
	}
	ga := path.Segments[len(path.Segments)-1].Args
	if ga == nil || ga.Paren || len(ga.Args) == 0 {
		return
	}
	_, _, g := ck.userDecl(path)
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
	var args []syntax.GenericArg
	for _, a := range ga.Args {
		if a.AssocName == "" {
			args = append(args, a)
		}
	}
	i := 0
	for _, a := range args {
		kind, pos := genericArgKind(a)
		if kind == "" || pos.Line == 0 {
			return
		}
		// Lifetime parameters are elided when no lifetime argument starts
		// the list.
		for i < len(params) && params[i] == syntax.LifetimeParam && kind != "lifetime" {
			i++
		}
		if i >= len(params) {
			return // too many arguments: E0107
		}
		want := paramKindWord(params[i])
		if kind != want && !(kind == "path" && want != "lifetime") {
			if kind == "path" {
				kind = "type"
			}
			ck.errorf(pos, "E0747", "%s provided when a %s was expected", kind, want)
			return
		}
		i++
	}
}

// genericArgKind classifies a generic argument: "lifetime", "type",
// "constant", or "path" for a single-segment path that may be a type or
// a constant; it returns the argument's position.
func genericArgKind(a syntax.GenericArg) (string, syntax.Pos) {
	switch {
	case a.Lifetime != "":
		return "lifetime", a.LtPos
	case a.Const != nil:
		return "constant", startPos(a.Const)
	case a.Type != nil:
		if pt, ok := a.Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil &&
			len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Args == nil {
			return "path", pt.Path.Pos
		}
		pos := typePos(a.Type)
		if tt, ok := a.Type.(*syntax.TupleType); ok {
			pos = tt.Pos
		}
		return "type", pos
	}
	return "", syntax.Pos{}
}

func paramKindWord(k syntax.GenericParamKind) string {
	switch k {
	case syntax.LifetimeParam:
		return "lifetime"
	case syntax.ConstParam:
		return "constant"
	}
	return "type"
}
