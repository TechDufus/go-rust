package interp

import "github.com/TechDufus/go-rust/syntax"

// Iterators in the inference pass. Every std iterator is the type
// `Iter<Item>` (iterDef, known to the inferer only): its producers and
// Iterator methods are listed in std_sigs.rs. Ranges keep their own
// (unmodelled) type; a range with a numeric start is an iterator over that
// type where it is iterated or receives a method call.
var iterDef = &TypeDef{Name: "Iterator", Path: "Iterator", Kind: TDNative}

// rangeIter returns the iterator a range expression e stands for, or nil.
func (in *inferer) rangeIter(e syntax.Expr) *term {
	rx, ok := unparenExpr(e).(*syntax.RangeExpr)
	if !ok {
		return nil
	}
	if el := in.rangeElems[rx]; el != nil {
		return con(iterDef, el)
	}
	return nil
}

// sumOrProduct types `it.sum()` / `it.product()` over an iterator of item,
// with the result type written as a turbofish or expected by the context,
// and reports E0277 when that primitive number cannot be made from items of
// that type (std implements Sum<N> and Sum<&N> for each number type N only;
// other crates may add impls only for their own types).
func (in *inferer) sumOrProduct(e *syntax.MethodCallExpr, item, exp *term) *term {
	target, pos := exp, e.Pos
	if e.Turbo != nil && len(e.Turbo.Args) == 1 && e.Turbo.Args[0].Type != nil {
		target, pos = in.resolve(e.Turbo.Args[0].Type), typePos(e.Turbo.Args[0].Type)
	}
	if target == nil {
		return newVar(litNone)
	}
	s := find(target)
	if s.k != tCon || !isIntDef(s.def) && !isFloatDef(s.def) || s.def == litIntDef || s.def == litFloatDef {
		return target
	}
	el := find(item)
	if el.k == tRef {
		el = find(el.args[0])
	}
	bad := false
	switch {
	case el.k == tTuple && len(el.args) == 0:
		bad = true
	case el.k == tVar && el.lit == litInt:
		bad = !isIntDef(s.def)
	case el.k == tVar && el.lit == litFloat:
		bad = !isFloatDef(s.def)
	case el.k == tCon && (isIntDef(el.def) || isFloatDef(el.def) || el.def == boolDef || el.def == charDef):
		bad = el.def != s.def
	}
	if bad {
		if e.Method == "sum" {
			in.report(pos, "E0277", "a value of type `%s` cannot be made by summing an iterator over elements of type `%s`", termString(s), termString(item))
		} else {
			in.report(pos, "E0277", "a value of type `%s` cannot be made by multiplying all elements of type `%s` from an iterator", termString(s), termString(item))
		}
	}
	return target
}
