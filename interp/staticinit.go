package interp

import "github.com/TechDufus/go-rust/syntax"

// staticInit reports the static initializer errors rustc's const evaluator
// finds (E0080) in the initializer of static item it:
//   - writing to a static (`A = 1`, `FOO.0 = 99`): another static's initial
//     value cannot be modified, and the static itself cannot be accessed;
//   - reading the static being initialized by value (`static D: u32 = D;`);
//   - reading an extern static, which has no value at compile time.
//
// Only paths outside `&`/`&raw` borrows, closures and nested items are
// judged: a borrow of a static is a valid constant.
func (ck *checker) staticInit(it *syntax.StaticItem) {
	if it.Value == nil {
		return
	}
	self := ck.staticItem(&syntax.Path{Segments: []syntax.PathSegment{{Name: it.Name}}})
	if self == nil || self.Expr != it.Value {
		return
	}
	shadowed := map[string]bool{}
	visitSyntax(it.Value, func(n any) bool {
		if p, ok := n.(*syntax.IdentPat); ok {
			shadowed[p.Name] = true
		}
		return true
	})
	static := func(e syntax.Expr) *ConstDef {
		pe, ok := e.(*syntax.PathExpr)
		if !ok || pe.Path.QSelf != nil || len(pe.Path.Segments) == 1 && shadowed[pe.Path.Segments[0].Name] {
			return nil
		}
		return ck.staticItem(pe.Path)
	}
	targets := map[syntax.Expr]bool{}
	visitSyntax(it.Value, func(n any) bool {
		switch x := n.(type) {
		case *syntax.RefExpr, *syntax.ClosureExpr, syntax.Item:
			return false
		case *syntax.AssignExpr:
			root := placeRoot(x.L)
			if cd := static(root); cd != nil {
				targets[root] = true
				if cd == self {
					ck.errorf(leftmost(x.L).ExprPos(), "E0080", "encountered static that tried to access itself during initialization")
				} else {
					ck.errorf(leftmost(x.L).ExprPos(), "E0080", "modifying a static's initial value from another static's initializer")
				}
			}
		case *syntax.PathExpr:
			if targets[x] {
				return false
			}
			switch cd := static(x); {
			case cd == nil:
			case cd == self:
				ck.errorf(x.ExprPos(), "E0080", "encountered static that tried to access itself during initialization")
			case cd.Expr == nil:
				ck.errorf(x.ExprPos(), "E0080", "cannot access extern static `%s`", cd.Name)
			}
		}
		return true
	})
}

// placeRoot returns the expression at the root of a place expression
// (`s.a[i]` -> `s`), looking through parentheses.
func placeRoot(e syntax.Expr) syntax.Expr {
	for {
		switch x := e.(type) {
		case *syntax.ParenExpr:
			e = x.X
		case *syntax.FieldExpr:
			e = x.X
		case *syntax.IndexExpr:
			e = x.X
		default:
			return e
		}
	}
}
