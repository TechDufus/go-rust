package interp

import "github.com/TechDufus/go-rust/syntax"

// Temporaries of a block's tail expression (E0597). Before edition 2024 a
// temporary created in the tail expression of a block lives until the end
// of the enclosing statement, after the block's own locals are dropped. A
// temporary with a destructor that borrows one of those locals is then
// still borrowing it when it is dropped:
//
//	let c = RefCell::new(..); c.borrow().len()   // the `Ref` guard
//	let t = ..; D(&t).end()                      // D implements Drop
//
// rustc reports the borrowed local at the borrow.

// tailTemps checks the tail expression e of a block whose locals are the
// variables from index mark on.
func (ck *checker) tailTemps(e syntax.Expr, mark int) {
	if ck.in.g.edition >= syntax.Edition2024 || ck.flow.moved == nil {
		return
	}
	top := unparenExpr(e)
	// temp checks x when it is a temporary of the tail (not the tail's
	// value itself). refRecv is set when x is the receiver of a method
	// known to take it by reference: a value of a user type moved into a
	// by-value call is not a temporary.
	temp := func(x syntax.Expr, refRecv bool) {
		x = unparenExpr(x)
		if x == top {
			return
		}
		switch x := x.(type) {
		case *syntax.MethodCallExpr:
			ck.guardTemp(x, mark)
		case *syntax.CallExpr:
			if refRecv {
				ck.dropTemp(x, mark)
			}
		}
	}
	visitSyntax(e, func(n any) bool {
		switch x := n.(type) {
		case *syntax.BlockExpr, *syntax.ClosureExpr, *syntax.IfExpr, *syntax.MatchExpr,
			*syntax.LoopExpr, *syntax.WhileExpr, *syntax.ForExpr, *syntax.MacroExpr:
			return false // their own scopes and statements
		case *syntax.MethodCallExpr:
			temp(x.Recv, ck.refReceiver(x))
		case *syntax.UnaryExpr:
			if x.Op == "*" {
				temp(x.X, false)
			}
		case *syntax.FieldExpr:
			temp(x.X, false)
		case *syntax.IndexExpr:
			temp(x.X, false)
		}
		return true
	})
	ck.tailTempsExtra(e, mark)
}

// refReceiver reports whether the method call m certainly calls a method,
// declared in an inherent or trait impl of the receiver's user type, that
// takes self by reference (so the receiver stays a temporary).
func (ck *checker) refReceiver(m *syntax.MethodCallExpr) bool {
	t := ck.exprTys[m.Recv]
	if !t.known() || t.Def.Mod == nil || t.Def.Mod.Crate != ck.in.g.main {
		return false
	}
	found := false
	for _, im := range t.Def.Impls {
		f, ok := im.Fns[m.Method]
		if !ok {
			continue
		}
		if found || f.Item == nil || f.Item.Sig.SelfParam == nil || !f.Item.Sig.SelfParam.Ref {
			return false // ambiguous, or not by reference
		}
		found = true
	}
	return found
}

// guardTemp reports `c.borrow()` / `c.borrow_mut()` on a RefCell local of
// the block (also through a Box): the `Ref` guard borrows c until dropped.
func (ck *checker) guardTemp(m *syntax.MethodCallExpr, mark int) {
	if m.Method != "borrow" && m.Method != "borrow_mut" || len(m.Args) != 0 {
		return
	}
	i := ck.varIdx(unparenExpr(m.Recv))
	if i < mark {
		return
	}
	t := ck.vars[i].ty
	for range 8 {
		if !t.known() || t.Def != boxDef {
			break
		}
		t = t.arg(0)
	}
	if !t.known() || t.Def.Kind != TDNative || t.Def.Name != "RefCell" {
		return
	}
	ck.errorf(startPos(m.Recv), "E0597", "`%s` does not live long enough", ck.vars[i].name)
}

// dropTemp reports a call building a value of a user type implementing
// Drop whose arguments borrow a local of the block (`D(&t)`).
func (ck *checker) dropTemp(c *syntax.CallExpr, mark int) {
	t := ck.exprTys[c]
	if !t.known() || !ck.implementsDrop(t.Def) {
		return
	}
	for _, a := range c.Args {
		r, ok := unparenExpr(a).(*syntax.RefExpr)
		if !ok || r.Raw {
			continue
		}
		if i := ck.varIdx(unparenExpr(r.X)); i >= mark {
			ck.errorf(r.ExprPos(), "E0597", "`%s` does not live long enough", ck.vars[i].name)
		}
	}
}
