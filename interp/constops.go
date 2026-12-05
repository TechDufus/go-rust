package interp

import (
	"github.com/TechDufus/go-rust/syntax"
)

// Generic parameters in const operations. Without generic_const_exprs an
// array length or const generic argument may be a literal, a free
// constant expression, or a bare const parameter (`N`, `{ N }`); computing
// with a generic parameter (`N + 1`, `size_of::<T>()`) is an error.

// constOperand checks the array length or const argument e. inType is set
// for type positions (`[u8; L]`, `Foo<{ L }>`); a repeat expression
// (`[x; L]`) depending on a type parameter gets rustc's other message.
func (ck *checker) constOperand(e syntax.Expr, inType bool) {
	if e == nil || ck.anyFeature() {
		return
	}
	for {
		switch x := e.(type) {
		case *syntax.ParenExpr:
			e = x.X
			continue
		case *syntax.BlockExpr:
			if len(x.Stmts) == 1 && !x.Unsafe && !x.Async && !x.Const {
				if es, ok := x.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
					e = es.Expr
					continue
				}
			}
		}
		break
	}
	if pe, ok := e.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && pe.Path.QSelf == nil {
		return // a bare parameter or constant
	}
	if _, ok := e.(*syntax.BlockExpr); ok {
		return // statements (e.g. macros expanding to nothing) are not judged
	}
	macro := false
	visitSyntax(e, func(n any) bool {
		if _, ok := n.(*syntax.MacroCall); ok {
			macro = true
		}
		return !macro
	})
	if macro {
		return
	}
	var name string
	var pos syntax.Pos
	var isConst bool
	visitSyntax(e, func(n any) bool {
		if name != "" {
			return false
		}
		var p *syntax.Path
		switch n := n.(type) {
		case *syntax.ClosureExpr, *syntax.ItemStmt:
			return false
		case *syntax.PathExpr:
			p = n.Path
		case *syntax.PathType:
			p = n.Path
		}
		if p == nil || p.Global || p.QSelf != nil || len(p.Segments) == 0 {
			return true
		}
		first := p.Segments[0].Name
		if ck.isGeneric(first) {
			name, pos, isConst = first, p.Pos, ck.isConstParam(first)
		}
		return true
	})
	switch {
	case name == "":
	case isConst || inType:
		ck.errorf(pos, "", "generic parameters may not be used in const operations: cannot perform const operation using `%s`", name)
	default:
		ck.errorf(startPos(e), "", "constant expression depends on a generic parameter")
	}
}

// isConstParam reports whether name is a const generic parameter in scope.
func (ck *checker) isConstParam(name string) bool {
	for _, g := range ck.genericDecls {
		for _, p := range g.Params {
			if p.Kind == syntax.ConstParam && p.Name == name {
				return true
			}
		}
	}
	return false
}

// anyFeature reports whether the crate enables any unstable feature.
func (ck *checker) anyFeature() bool {
	for _, a := range ck.crateAttrs {
		if a.Inner && a.Path == "feature" {
			return true
		}
	}
	return false
}

// nonStructuralConst reports a constant used as a pattern whose type is a
// user ADT without a derived PartialEq (rustc's structural match).
func (ck *checker) nonStructuralConst(pos syntax.Pos, c *ConstDef) {
	if c.Static || c.Type == nil || c.Mod == nil || c.Mod.Crate != ck.in.g.main {
		return
	}
	var t *Ty
	ck.quiet(func() { t = ck.in.resolveTyIn(c.Type, c.Mod, nil, nil) })
	if !t.known() || t.Def.Mod == nil || t.Def.Mod.Crate != ck.in.g.main {
		return
	}
	if d := t.Def; (d.Kind == TDStruct || d.Kind == TDEnum) && !d.Derives["PartialEq"] {
		ck.errorf(pos, "", "constant of non-structural type `%s` in a pattern", diagTypeName(t))
	}
}
