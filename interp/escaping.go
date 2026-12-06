package interp

import (
	"fmt"

	"github.com/TechDufus/go-rust/syntax"
)

// sharedStdMethods are methods of String and Vec that take `&self`.
var sharedStdMethods = map[string]bool{
	"clone": true, "len": true, "is_empty": true, "iter": true, "as_str": true, "as_slice": true,
	"contains": true, "starts_with": true, "ends_with": true, "to_string": true, "first": true,
	"last": true, "get": true, "capacity": true,
}

// borrowingMethod reports whether calling method on an owned value of
// type t certainly borrows it (`&self` or `&mut self`).
func (ck *checker) borrowingMethod(t *Ty, method string) bool {
	if !t.known() || t.Def == refDef || t.Def == ptrDef {
		return false
	}
	if ck.needsMutSelf(t, method) || ck.refSelfMethod(t, method) {
		return true
	}
	return (t.Def == stringDef || t.Def == vecDef) && sharedStdMethods[method] && !ck.in.g.userMethods[method]
}

// Closures that outlive the current function (E0373): a non-`move`
// closure that borrows a local of the function, where the closure must
// outlive it (returned from the function, directly or boxed, or passed
// to `thread::spawn` or to a parameter bounded by `'static`). A capture
// is judged a borrow only when certain: every use of the local in the
// closure copies a value of a certainly-Copy type, takes `&x`/`&mut x`,
// or is the receiver of a method that certainly takes `&mut self` on an
// owned (non-reference) value. Locals used through fields, derefs or
// macros are captured precisely or opaquely and are not judged.

// closureEscape reports E0373 when e (a closure, a local bound to one, or
// `Box::new` of either) borrows a local of the current function.
func (ck *checker) closureEscape(e syntax.Expr) {
	if len(ck.closureMarks) > 0 {
		return // inside another closure: "the current function" differs
	}
	if call, ok := unparenExpr(e).(*syntax.CallExpr); ok && len(call.Args) == 1 {
		if pe, ok := call.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 2 &&
			pe.Path.Segments[0].Name == "Box" && pe.Path.Segments[1].Name == "new" {
			e = call.Args[0]
		}
	}
	cl, limit := ck.closureOf(e)
	if cl == nil || cl.Move || cl.Async || cl.Pos.Line == 0 {
		return
	}
	for _, name := range ck.borrowedCaptures(cl, limit) {
		ck.deferred = append(ck.deferred, CheckError{Pos: cl.Pos, Code: "E0373",
			Msg: fmt.Sprintf("closure may outlive the current function, but it borrows `%s`, which is owned by the current function", name)})
	}
}

// borrowedCaptures returns, in order of first use, the locals (among the
// first limit) that closure cl certainly captures by reference.
func (ck *checker) borrowedCaptures(cl *syntax.ClosureExpr, limit int) []string {
	names, _ := ck.captureBorrows(cl, limit)
	return names
}

// captureBorrows is borrowedCaptures with, per local, whether the capture
// is a mutable borrow (the closure assigns it, takes `&mut` of it or calls
// a `&mut self` method on it).
func (ck *checker) captureBorrows(cl *syntax.ClosureExpr, limit int) ([]string, map[string]bool) {
	type use struct{ borrow, other bool }
	mutUse := map[*syntax.PathExpr]bool{}
	muts := map[string]bool{}
	inner := map[string]bool{}
	for _, p := range cl.Params {
		visitSyntax(p.Pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok {
				inner[ip.Name] = true
			}
			return true
		})
	}
	recv := map[*syntax.PathExpr]string{} // receiver -> method
	nested := map[string]bool{}           // captured by nested closures -> mutably
	var nestedOrder []string
	refd := map[*syntax.PathExpr]bool{} // operand of & / &mut
	opaque := map[string]bool{}         // used through a field, deref or macro
	single := func(e syntax.Expr) *syntax.PathExpr {
		pe, ok := unparenExpr(e).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 || pe.Path.Global || pe.Path.QSelf != nil || pe.Path.Segments[0].Args != nil {
			return nil
		}
		return pe
	}
	visitSyntax(cl.Body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.LetStmt:
			// `let _ = x;` does not read x: the closure does not capture it.
			if _, wild := n.Pat.(*syntax.WildPat); wild && n.Init != nil {
				if pe := single(n.Init); pe != nil {
					opaque[pe.Path.Segments[0].Name] = true
				}
			}
		case *syntax.IdentPat:
			inner[n.Name] = true
		case *syntax.AssignExpr:
			if pe := single(n.L); pe != nil {
				mutUse[pe] = true
			}
		case *syntax.MethodCallExpr:
			if pe := single(n.Recv); pe != nil {
				recv[pe] = n.Method
			}
		case *syntax.RefExpr:
			if pe := single(n.X); pe != nil && !n.Raw {
				refd[pe] = true
				if n.Mut {
					mutUse[pe] = true
				}
			}
		case *syntax.UnaryExpr:
			if pe := single(n.X); pe != nil && n.Op == "*" {
				opaque[pe.Path.Segments[0].Name] = true
			}
		case *syntax.FieldExpr:
			if pe := single(n.X); pe != nil {
				opaque[pe.Path.Segments[0].Name] = true
			}
		case *syntax.IndexExpr:
			if pe := single(n.X); pe != nil {
				opaque[pe.Path.Segments[0].Name] = true
			}
		case *syntax.MacroCall:
			for _, t := range n.Tokens {
				if t.Kind == syntax.Ident {
					opaque[t.Text] = true
				}
			}
		case *syntax.ClosureExpr:
			if n != cl {
				// A nested non-move closure's by-reference captures are
				// the outer closure's too; anything else it mentions is
				// not judged.
				var names []string
				var nm map[string]bool
				if !n.Move && !n.Async {
					names, nm = ck.captureBorrows(n, limit)
				}
				got := map[string]bool{}
				for _, name := range names {
					got[name] = true
					if _, seen := nested[name]; !seen {
						nestedOrder = append(nestedOrder, name)
					}
					nested[name] = nested[name] || nm[name]
				}
				for _, name := range closureMentions(n) {
					if !got[name] {
						opaque[name] = true
					}
				}
				return false
			}
		}
		return true
	})
	uses := map[string]*use{}
	var order []string
	visitSyntax(cl.Body, func(n any) bool {
		if c, ok := n.(*syntax.ClosureExpr); ok && c != cl {
			return false
		}
		pe, ok := n.(*syntax.PathExpr)
		if !ok || single(pe) == nil {
			return true
		}
		seg := pe.Path.Segments[0]
		if inner[seg.Name] || opaque[seg.Name] {
			return true
		}
		v := ck.lookupVarBelow(seg.Name, seg.Mark, limit)
		if v == nil {
			return true
		}
		u := uses[seg.Name]
		if u == nil {
			u = &use{}
			uses[seg.Name] = u
			order = append(order, seg.Name)
		}
		switch method, isRecv := recv[pe]; {
		case refd[pe]:
			u.borrow = true
		case isRecv:
			if ck.borrowingMethod(v.ty, method) {
				u.borrow = true
				if ck.needsMutSelf(v.ty, method) {
					mutUse[pe] = true
				}
			} else {
				u.other = true
			}
		case certainlyCopy(v.ty):
			u.borrow = true
		default:
			u.other = true
		}
		if mutUse[pe] {
			muts[seg.Name] = true
		}
		return true
	})
	for _, name := range nestedOrder {
		if inner[name] || opaque[name] || ck.lookupVarBelow(name, 0, limit) == nil {
			continue
		}
		if u := uses[name]; u == nil {
			uses[name] = &use{borrow: true}
			order = append(order, name)
		} else {
			u.borrow = true
		}
		if nested[name] {
			muts[name] = true
		}
	}
	var out []string
	for _, name := range order {
		if u := uses[name]; u.borrow && !u.other && !opaque[name] {
			out = append(out, name)
		}
	}
	return out, muts
}

// closureMentions returns the single-segment names a closure mentions.
func closureMentions(cl *syntax.ClosureExpr) []string {
	var out []string
	visitSyntax(cl.Body, func(n any) bool {
		if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
			out = append(out, pe.Path.Segments[0].Name)
		}
		return true
	})
	return out
}

// lookupVarBelow finds the innermost local named name (with hygiene mark)
// among the first limit locals.
func (ck *checker) lookupVarBelow(name string, mark uint32, limit int) *checkVar {
	for i := min(limit, len(ck.vars)) - 1; i >= 0; i-- {
		if v := &ck.vars[i]; v.name == name && v.mark == mark {
			return v
		}
	}
	return nil
}

// captureMoves records the moves a closure makes where it is written: a
// `move` closure moves every non-Copy local it mentions; a plain closure
// one it uses by value (its whole body, a call or method argument, a let
// initializer, a returned value). Later uses are E0382, as in rustc.
func (ck *checker) captureMoves(cl *syntax.ClosureExpr) {
	if cl.Async || cl.Pos.Line == 0 || ck.flow.moved == nil || ck.flow.closure > 0 {
		return
	}
	limit := len(ck.vars)
	inner := map[string]bool{}
	for _, p := range cl.Params {
		visitSyntax(p.Pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok {
				inner[ip.Name] = true
			}
			return true
		})
	}
	visitSyntax(cl.Body, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok {
			inner[ip.Name] = true
		}
		return true
	})
	byValue := map[*syntax.PathExpr]bool{}
	// Edition 2021 closures capture field paths precisely (`c.x` may be a
	// Copy field): locals used through a field are not judged.
	projected := map[string]bool{}
	visitSyntax(cl.Body, func(n any) bool {
		if f, ok := n.(*syntax.FieldExpr); ok {
			if pe, ok := unparenExpr(f.X).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
				projected[pe.Path.Segments[0].Name] = true
			}
		}
		return true
	})
	mark := func(e syntax.Expr) {
		if pe, ok := unparenExpr(e).(*syntax.PathExpr); ok {
			byValue[pe] = true
		}
	}
	if !cl.Move {
		mark(cl.Body)
		visitSyntax(cl.Body, func(n any) bool {
			switch x := n.(type) {
			case *syntax.ClosureExpr:
				return x == cl
			case *syntax.CallExpr:
				for _, a := range x.Args {
					mark(a)
				}
			case *syntax.MethodCallExpr:
				for _, a := range x.Args {
					mark(a)
				}
			case *syntax.LetStmt:
				if ip, ok := x.Pat.(*syntax.IdentPat); ok && !ip.ByRef && x.Init != nil {
					mark(x.Init)
				}
			case *syntax.ReturnExpr:
				if x.X != nil {
					mark(x.X)
				}
			}
			return true
		})
	}
	seen := map[string]bool{}
	visitSyntax(cl.Body, func(n any) bool {
		if c, ok := n.(*syntax.ClosureExpr); ok && c != cl && !cl.Move {
			return false
		}
		pe, ok := n.(*syntax.PathExpr)
		if !ok || pe.Path == nil || pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 1 {
			return true
		}
		seg := pe.Path.Segments[0]
		if inner[seg.Name] || seen[seg.Name] || projected[seg.Name] || !cl.Move && !byValue[pe] {
			return true
		}
		for i := limit - 1; i >= 0; i-- {
			if v := ck.vars[i]; v.name == seg.Name && v.mark == seg.Mark {
				if ck.movesTy(v.ty) {
					seen[seg.Name] = true
					ck.noteMove(&syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: cl.Pos}, Path: &syntax.Path{Pos: cl.Pos, Segments: []syntax.PathSegment{{Pos: cl.Pos, Name: seg.Name, Mark: seg.Mark}}}})
				}
				break
			}
		}
		return true
	})
}

// certainlyCopy reports whether values of t are certainly Copy: scalars,
// shared references, and user types deriving Copy without arguments.
func certainlyCopy(t *Ty) bool {
	if !t.known() || t.K != TyDef {
		return false
	}
	d := t.Def
	switch {
	case isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef || d == litIntDef || d == litFloatDef:
		return true
	case d == refDef:
		return !t.Mut
	}
	return d.Kind != TDNative && len(t.Args) == 0 && d.Derives["Copy"]
}

// staticParams returns the indices of fd's parameters whose type must be
// 'static: a generic parameter bounded by 'static (inline or in a where
// clause), or `impl Trait + 'static`.
func staticParams(fd *FnDef) []int {
	sig := &fd.Item.Sig
	var out []int
	hasStatic := func(bs []syntax.Bound) bool {
		for _, b := range bs {
			if b.Trait == nil && b.Lifetime == "'static" {
				return true
			}
		}
		return false
	}
	for i, p := range sig.Params {
		switch t := p.Type.(type) {
		case *syntax.ImplTraitType:
			if hasStatic(t.Bounds) {
				out = append(out, i)
			}
		case *syntax.PathType:
			if t.Path == nil || len(t.Path.Segments) != 1 || t.Path.QSelf != nil {
				continue
			}
			name := t.Path.Segments[0].Name
			if isTypeParam(&sig.Generics, name) && hasStatic(paramBounds(&sig.Generics, name)) {
				out = append(out, i)
			}
		}
	}
	return out
}
