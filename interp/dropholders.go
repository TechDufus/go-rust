package interp

import "github.com/TechDufus/go-rust/syntax"

// Drop order and borrows held by destructors (E0597). Locals are dropped
// in reverse declaration order, so a holder declared before x (`let (h,
// x); x = ..; h = Foo(&x);`) or in an enclosing block is dropped after x.
// When the holder's destructor can see what it holds (a user Drop impl,
// also inside Box, Rc, Option, Vec, ...), the borrow of x is still used
// then, and rustc reports it at the borrow.

// dropSees reports whether the local i, still unmoved, holds a value whose
// destructor certainly runs user Drop code that can see its contents.
func (ck *checker) dropSees(i int) bool {
	if i < 0 || i >= len(ck.vars) {
		return false
	}
	if _, moved := ck.flow.moved[i]; moved {
		return false
	}
	return ck.typeDropSees(ck.vars[i].ty, 0)
}

// typeDropSees reports whether dropping a value of type t runs a user Drop
// impl (of the user crate) on a value it contains.
func (ck *checker) typeDropSees(t *Ty, depth int) bool {
	if !t.known() || depth > 8 {
		return false
	}
	d := t.Def
	switch {
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main:
		return ck.implementsDrop(d)
	case d == boxDef || d == vecDef || d == optionDef || d == tupleDef || d == arrayDef:
	case d.Kind == TDNative:
		switch d.Name {
		case "Rc", "Arc", "RefCell", "Cell", "Mutex", "RwLock", "VecDeque":
		default:
			return false
		}
	default:
		return false
	}
	for _, a := range t.Args {
		if ck.typeDropSees(a, depth+1) {
			return true
		}
	}
	return false
}

// noteUserStore records `bag.push(&x)`: a method of the user type of the
// local i (implementing Drop) taking an argument whose declared type is a
// type parameter of its impl, so the value of i holds that argument.
func (ck *checker) noteUserStore(i int, e *syntax.MethodCallExpr) {
	t := ck.vars[i].ty
	if !t.known() || t.Def.Mod == nil || t.Def.Mod.Crate != ck.in.g.main || !ck.implementsDrop(t.Def) {
		return
	}
	var fd *FnDef
	for _, im := range t.Def.Impls {
		if f, ok := im.Fns[e.Method]; ok {
			if fd != nil {
				return // ambiguous
			}
			fd = f
		}
	}
	if fd == nil || fd.Impl == nil || fd.Item == nil {
		return
	}
	sig := &fd.Item.Sig
	if sig.SelfParam == nil || !sig.SelfParam.Ref || !sig.SelfParam.Mut || len(sig.Params) != len(e.Args) {
		return
	}
	for k, p := range sig.Params {
		pt, ok := p.Type.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
			continue
		}
		for _, g := range fd.Impl.Params {
			if g == pt.Path.Segments[0].Name {
				ck.noteStored(i, e.Args[k])
				break
			}
		}
	}
}
