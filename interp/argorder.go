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
	ck.constArgTypes(ga, g)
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
// "constant", or "path" for a single-segment path or `_`, which may be a
// type or a constant; it returns the argument's position.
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
		inner := a.Type
		for {
			p, ok := inner.(*syntax.ParenType)
			if !ok {
				break
			}
			inner = p.Elem
		}
		if _, ok := inner.(*syntax.InferType); ok {
			return "path", typePos(a.Type) // `_`, also parenthesized
		}
		return "type", typePos(a.Type)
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

// constArgTypes reports E0308 for a literal const generic argument whose
// type differs from the const parameter's (`generic::<{ true }>()` for
// `const N: u32`, `0xFF` for a `char`). Arguments match the declaration's
// non-lifetime parameters in order; only primitive parameter types and
// literal (or `()`) arguments, possibly in a block, are judged.
func (ck *checker) constArgTypes(ga *syntax.GenericArgs, g *syntax.Generics) {
	if ga == nil || ga.Paren || g == nil {
		return
	}
	var params []*syntax.GenericParam
	for i := range g.Params {
		if g.Params[i].Kind != syntax.LifetimeParam {
			params = append(params, &g.Params[i])
		}
	}
	j := 0
	for _, a := range ga.Args {
		if a.AssocName != "" || a.Lifetime != "" {
			continue
		}
		if j >= len(params) {
			return
		}
		p := params[j]
		j++
		if p.Kind != syntax.ConstParam || a.Const == nil {
			continue
		}
		pt, ok := p.Type.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 || !primitiveTypeNames[pt.Path.Segments[0].Name] || ck.userNamed(pt.Path.Segments[0].Name) {
			continue
		}
		want := ck.resolve(p.Type)
		x := a.Const
		for {
			b, ok := unparenExpr(x).(*syntax.BlockExpr)
			if !ok || len(b.Stmts) != 1 {
				break
			}
			es, ok := b.Stmts[0].(*syntax.ExprStmt)
			if !ok || es.Semi {
				break
			}
			x = es.Expr
		}
		var got *Ty
		switch v := unparenExpr(x).(type) {
		case *syntax.LitExpr:
			got = ck.litTy(v)
		case *syntax.TupleExpr:
			if len(v.Elems) == 0 {
				got = unitTy
			}
		}
		if !got.known() || !want.known() {
			continue
		}
		if got.Def == tupleDef || ck.strictMismatch(got, want) {
			ck.errorf(startPos(x), "E0308", "mismatched types: expected `%s`, found `%s`", diagTypeName(want), diagTypeName(got))
		}
	}
}

// fnTurbofish checks the const generic arguments of a value path naming a
// function of the user crate (`generic::<{ true }>()`).
func (ck *checker) fnTurbofish(path *syntax.Path) {
	if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
		return
	}
	ga := path.Segments[len(path.Segments)-1].Args
	if ga == nil || ga.Paren {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsValue, ck.mod, nil) })
	if fd, ok := ent.(*FnDef); ok && fd.Mod != nil && fd.Mod.Crate == ck.in.g.main && fd.Item != nil {
		ck.constArgTypes(ga, &fd.Item.Sig.Generics)
	}
}

// plural1 returns word, pluralized unless n is 1.
func plural1(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}
