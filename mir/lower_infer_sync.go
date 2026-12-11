package mir

import "github.com/TechDufus/go-rust/syntax"

// syncVecWrapper recognises `Arc::new(Mutex::new(Vec::new()))` (any nesting
// of Arc / Rc / Mutex / RwLock / RefCell around an untyped empty Vec) and
// returns a builder of the binding's type from a pushed element type.
func syncVecWrapper(init syntax.Expr) func(*Type) *Type {
	var kinds []TypeKind
	e := unwrapParens(init)
	for {
		ce, ok := e.(*syntax.CallExpr)
		if !ok {
			return nil
		}
		if isUntypedEmptyVec(ce) {
			break
		}
		pe, ok := unwrapParens(ce.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 || len(ce.Args) != 1 {
			return nil
		}
		segs := pe.Path.Segments
		if segs[len(segs)-1].Name != "new" || segs[len(segs)-2].Args != nil {
			return nil
		}
		switch segs[len(segs)-2].Name {
		case "Arc", "Rc":
			kinds = append(kinds, TyRc)
		case "Mutex":
			kinds = append(kinds, TyMutex)
		case "RwLock":
			kinds = append(kinds, TyRwLock)
		case "RefCell":
			kinds = append(kinds, TyRefCell)
		default:
			return nil
		}
		e = unwrapParens(ce.Args[0])
	}
	if len(kinds) == 0 {
		return nil
	}
	return func(elem *Type) *Type {
		t := &Type{Kind: TyVec, Elem: elem}
		for i := len(kinds) - 1; i >= 0; i-- {
			t = &Type{Kind: kinds[i], Elem: t}
		}
		return t
	}
}

// lockChainBase strips `.unwrap()` / `.expect(..)` and `.lock()` / `.write()`
// / `.borrow_mut()` from e: the value being locked.
func lockChainBase(e syntax.Expr) syntax.Expr {
	e = unwrapParens(e)
	if mc, ok := e.(*syntax.MethodCallExpr); ok && (mc.Method == "unwrap" || mc.Method == "expect") {
		e = unwrapParens(mc.Recv)
	}
	if mc, ok := e.(*syntax.MethodCallExpr); ok && len(mc.Args) == 0 && (mc.Method == "lock" || mc.Method == "write" || mc.Method == "borrow_mut") {
		return unwrapParens(mc.Recv)
	}
	return e
}

// guessPushType is the type of a value pushed onto an element-less Vec:
// literals, tuples of them, and otherwise-unknown locals (an integer, as
// rustc's fallback gives an unconstrained one).
func (fb *fnBuilder) guessPushType(e syntax.Expr) *Type {
	switch x := unwrapParens(e).(type) {
	case *syntax.TupleExpr:
		if len(x.Elems) == 0 {
			return nil
		}
		elems := make([]*Type, len(x.Elems))
		for i, el := range x.Elems {
			if elems[i] = fb.guessPushType(el); elems[i] == nil {
				return nil
			}
		}
		return &Type{Kind: TyTuple, Elems: elems}
	case *syntax.LitExpr:
		if x.Suffix == "" {
			switch x.Kind {
			case syntax.LitInt:
				return I32Ty
			case syntax.LitFloat:
				return F64Ty
			case syntax.LitBool:
				return BoolTy
			case syntax.LitChar:
				return CharTy
			case syntax.LitStr:
				return StrTy
			}
		}
	case *syntax.BinaryExpr:
		switch x.Op {
		case "+", "-", "*", "/", "%":
			if t := fb.guessPushType(x.L); t != nil && t.IsNumeric() {
				return t
			}
		}
	case *syntax.PathExpr:
		if x.Path != nil && len(x.Path.Segments) == 1 && fb.syntacticExprType(x) == nil {
			return I32Ty
		}
	}
	if t := fb.syntacticExprType(e); t != nil && t.Kind != TyUnit && !isDefaultGenericTy(t) && completeOrNil(t) != nil {
		return t
	}
	return nil
}

// isCloneOfVar reports whether e is `Arc::clone(&name)` / `Rc::clone(&name)`
// / `name.clone()`: a rebinding of a shared handle under the same name.
func isCloneOfVar(e syntax.Expr, name string) bool {
	isName := func(x syntax.Expr) bool {
		pe, ok := unwrapParens(x).(*syntax.PathExpr)
		return ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name
	}
	switch x := unwrapParens(e).(type) {
	case *syntax.MethodCallExpr:
		return x.Method == "clone" && len(x.Args) == 0 && isName(x.Recv)
	case *syntax.CallExpr:
		pe, ok := unwrapParens(x.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) != 2 || pe.Path.Segments[1].Name != "clone" || len(x.Args) != 1 {
			return false
		}
		if re, ok := unwrapParens(x.Args[0]).(*syntax.RefExpr); ok {
			return isName(re.X)
		}
	}
	return false
}
