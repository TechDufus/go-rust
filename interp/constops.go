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
	if inType {
		ck.anonConstNames(e) // a repeat expression's length may (`[0; Self::N]`)
	}
	braces := 0
	for {
		switch x := e.(type) {
		case *syntax.ParenExpr:
			e = x.X
			continue
		case *syntax.BlockExpr:
			// One level of braces keeps a bare parameter trivial (`{ N }`),
			// a second does not (`{ { N } }`).
			if braces == 0 && len(x.Stmts) == 1 && !x.Unsafe && !x.Async && !x.Const && x.Label == "" {
				if es, ok := x.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
					e = es.Expr
					braces++
					continue
				}
			}
		}
		break
	}
	if pe, ok := e.(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && pe.Path.QSelf == nil {
		return // a bare parameter or constant
	}
	if b, ok := e.(*syntax.BlockExpr); ok && (braces == 0 || len(b.Stmts) != 1) {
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

// anonConstNames reports, in the anonymous constant e, a generic `Self`
// (in an impl, struct, enum or trait with generic parameters) and named
// lifetime parameters, which no anonymous constant may use.
func (ck *checker) anonConstNames(e syntax.Expr) {
	visitSyntax(e, func(n any) bool {
		switch n := n.(type) {
		case *syntax.ClosureExpr, *syntax.ItemStmt, *syntax.MacroCall:
			return false
		case *syntax.PathExpr:
			if ck.selfGeneric && n.Path.QSelf == nil && !n.Path.Global && len(n.Path.Segments) > 0 && n.Path.Segments[0].Name == "Self" {
				ck.errorf(n.Path.Pos, "", "generic `Self` types are currently not permitted in anonymous constants")
				return false
			}
		case *syntax.PathType:
			if ck.selfGeneric && n.Path.QSelf == nil && !n.Path.Global && len(n.Path.Segments) > 0 && n.Path.Segments[0].Name == "Self" {
				ck.errorf(n.Path.Pos, "", "generic `Self` types are currently not permitted in anonymous constants")
				return false
			}
		case *syntax.RefType:
			if lt := n.Lifetime; lt != "" && lt != "'static" && lt != "'_" && n.LtPos.Line > 0 && ck.lifetimeInScope(lt) {
				ck.errorf(n.LtPos, "", "generic parameters may not be used in const operations: cannot perform const operation using `%s`", lt)
			}
		}
		return true
	})
}

// lifetimeInScope reports whether lt is a lifetime parameter in scope.
func (ck *checker) lifetimeInScope(lt string) bool {
	for _, l := range ck.ltScope {
		if l == lt {
			return true
		}
	}
	return false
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

// exprMentionsGeneric reports whether e mentions any generic parameter (or a
// generic `Self`) currently in scope.
func (ck *checker) exprMentionsGeneric(e syntax.Expr) bool {
	if len(ck.generics) == 0 && !ck.selfGeneric {
		return false
	}
	found := false
	visitSyntax(e, func(n any) bool {
		if found {
			return false
		}
		var p *syntax.Path
		switch n := n.(type) {
		case *syntax.PathExpr:
			p = n.Path
		case *syntax.PathType:
			p = n.Path
		}
		if p != nil && !p.Global && p.QSelf == nil && len(p.Segments) > 0 {
			name := p.Segments[0].Name
			if ck.isGeneric(name) || (ck.selfGeneric && name == "Self") {
				found = true
			}
		}
		return !found
	})
	return found
}

// mentionsAnonLifetime reports whether type t names the anonymous lifetime
// `'_` (an impl over `Foo<'_>` is generic over it).
func mentionsAnonLifetime(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		switch n := n.(type) {
		case *syntax.GenericArgs:
			for _, a := range n.Args {
				if a.Lifetime == "'_" {
					found = true
				}
			}
		case *syntax.RefType:
			if n.Lifetime == "" || n.Lifetime == "'_" {
				found = true
			}
		}
		return !found
	})
	return found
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

// nonStructuralConst reports a constant used as a pattern that is not
// structural-match. rustc judges the value first: a user ADT without a
// derived PartialEq (or a std type such as Vec) built anywhere inside it is
// named. Otherwise the constant's type must still implement PartialEq:
// `None`, `Ok(1)` or `(None, 1)` of a type mentioning an ADT with no
// PartialEq impl at all names the whole type (a hand-written impl suffices
// for parts the value does not build, as in `None::<CustomEq>` or `&[]`).
func (ck *checker) nonStructuralConst(pos syntax.Pos, c *ConstDef) {
	if c.Static || c.Type == nil || c.Mod == nil || c.Mod.Crate != ck.in.g.main {
		return
	}
	if name := ck.nonStructuralValue(c.Expr, c.Mod, 0); name != "" {
		ck.errorf(pos, "", "constant of non-structural type `%s` in a pattern", name)
		return
	}
	var t *Ty
	ck.quiet(func() { t = ck.in.resolveTyIn(c.Type, c.Mod, nil, nil) })
	if ck.nonStructuralTy(t, 0) {
		ck.errorf(pos, "", "constant of non-structural type `%s` in a pattern", diagTypeName(t))
	}
}

// nonStructuralTy reports whether t certainly does not implement PartialEq:
// a user struct or enum of the crate with no PartialEq impl, reached through
// Option, Result, tuples, arrays, slices, references or the type arguments
// of a deriving ADT (derive bounds its parameters by PartialEq). A
// hand-written impl may have any bounds, so its arguments are not judged.
func (ck *checker) nonStructuralTy(t *Ty, depth int) bool {
	if !t.known() || depth > 8 {
		return false
	}
	d := t.Def
	switch {
	case (d.Kind == TDStruct || d.Kind == TDEnum) && d.Mod != nil && d.Mod.Crate == ck.in.g.main:
		if !d.Derives["PartialEq"] {
			return !ck.userImplements(d, "PartialEq")
		}
	case d == optionDef, d == resultDef, d == tupleDef, d == arrayDef, d == sliceDef, d == refDef:
	default:
		return false
	}
	for _, a := range t.Args {
		if ck.nonStructuralTy(a, depth+1) {
			return true
		}
	}
	return false
}

// nonStructuralStd are std types whose values are never structural-match.
var nonStructuralStd = map[string]bool{
	"Vec": true, "String": true, "Box": true, "Rc": true, "Arc": true, "HashMap": true,
	"HashSet": true, "BTreeMap": true, "BTreeSet": true, "VecDeque": true, "Cell": true, "RefCell": true,
}

// nonStructuralValue returns the name of a non-structural type the value
// of constant expression e (in module m) certainly contains, or "". Only
// constructors it can see are judged: ADT literals and constructor calls,
// unit variants, other constants, tuples, arrays, references and block
// tails; `Vec::new()`-like calls of non-structural std types.
func (ck *checker) nonStructuralValue(e syntax.Expr, m *Module, depth int) string {
	if e == nil || depth > 16 {
		return ""
	}
	userADT := func(d *TypeDef) string {
		if d != nil && d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum) && !d.Derives["PartialEq"] {
			return d.Name
		}
		return ""
	}
	resolve := func(p *syntax.Path) any {
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsValue, m, nil) })
		return ent
	}
	all := func(es []syntax.Expr) string {
		for _, x := range es {
			if n := ck.nonStructuralValue(x, m, depth+1); n != "" {
				return n
			}
		}
		return ""
	}
	switch x := e.(type) {
	case *syntax.ParenExpr:
		return ck.nonStructuralValue(x.X, m, depth+1)
	case *syntax.RefExpr:
		return ck.nonStructuralValue(x.X, m, depth+1)
	case *syntax.TupleExpr:
		return all(x.Elems)
	case *syntax.ArrayExpr:
		return all(x.Elems)
	case *syntax.BlockExpr:
		if n := len(x.Stmts); n > 0 && !x.Unsafe {
			if es, ok := x.Stmts[n-1].(*syntax.ExprStmt); ok && !es.Semi && n == 1 {
				return ck.nonStructuralValue(es.Expr, m, depth+1)
			}
		}
	case *syntax.PathExpr:
		switch d := resolve(x.Path).(type) {
		case *VariantDef:
			return userADT(d.Def)
		case *TypeDef:
			return userADT(d) // unit struct
		case *ConstDef:
			if !d.Static && d.Mod != nil && d.Mod.Crate == ck.in.g.main {
				return ck.nonStructuralValue(d.Expr, d.Mod, depth+1)
			}
		}
	case *syntax.CallExpr:
		pe, ok := x.Fn.(*syntax.PathExpr)
		if !ok {
			return ""
		}
		switch d := resolve(pe.Path).(type) {
		case *VariantDef:
			if n := userADT(d.Def); n != "" {
				return n
			}
			return all(x.Args)
		case *TypeDef:
			if n := userADT(d); n != "" {
				return n
			}
			return all(x.Args)
		}
		segs := pe.Path.Segments
		if len(segs) == 2 && pe.Path.QSelf == nil && segs[1].Name == "new" && nonStructuralStd[segs[0].Name] && !ck.userNamed(segs[0].Name) {
			return segs[0].Name
		}
	case *syntax.StructExpr:
		var d *TypeDef
		ck.quiet(func() {
			sd, v, _ := ck.in.resolveStructPath(x.Path, &Frame{mod: m})
			if v != nil {
				d = v.Def
			} else {
				d = sd
			}
		})
		if n := userADT(d); n != "" {
			return n
		}
		for _, f := range x.Fields {
			if n := ck.nonStructuralValue(f.Value, m, depth+1); n != "" {
				return n
			}
		}
	}
	return ""
}
