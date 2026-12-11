package mir

import "github.com/TechDufus/go-rust/syntax"

// std::io::Read / BufRead provided methods, natively. The traits are empty
// markers in the prelude; a reader is a type with `read` (Read) or
// `fill_buf` + `consume` (BufRead): a user impl, a shim struct (BufReader,
// Stdin, Take, ..) or a byte slice. The provided methods run the generic
// `rd_*` functions of the prelude's __gorust_io module over that primitive.

var readFamilyMethods = map[string]bool{
	"read": true, "read_exact": true, "read_to_end": true, "read_to_string": true,
	"bytes": true, "take": true, "chain": true, "by_ref": true,
	"fill_buf": true, "consume": true, "read_until": true, "read_line": true,
	"lines": true, "split": true,
}

// readSelfConsuming are the provided methods taking `self` by value.
var readSelfConsuming = map[string]bool{"bytes": true, "take": true, "chain": true, "lines": true, "split": true}

// sliceIterProducers are methods whose result MIR models as a slice although
// it is a slice iterator (Iterator adapters, not Read methods, apply).
var sliceIterProducers = map[string]bool{"iter": true, "iter_mut": true, "into_iter": true, "rev": true, "skip": true, "take": true, "step_by": true, "by_ref": true, "chain": true}

func isByteSlice(t *Type) bool {
	return t != nil && t.Kind == TySlice && !t.Mut && t.Elem != nil && t.Elem.Kind == TyU8
}

// lowerIoMethod lowers a Read / BufRead method on a byte slice or on a type
// whose own `read` / `fill_buf` the provided method builds on.
func (fb *fnBuilder) lowerIoMethod(recvPlace, base Place, bty *Type, e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	m := e.Method
	if !readFamilyMethods[m] {
		return Operand{}, false
	}
	slice := isByteSlice(bty)
	if slice && m == "split" {
		return Operand{}, false
	}
	// `a.iter().chain(b.iter())`: MIR models a slice iterator as the slice
	// itself, but it is an Iterator, not a `&[u8]` reader.
	if slice {
		if mc, ok := unwrapParens(e.Recv).(*syntax.MethodCallExpr); ok && sliceIterProducers[mc.Method] {
			return Operand{}, false
		}
	}
	if !slice {
		if bty.Kind != TyStruct && bty.Kind != TyEnum {
			return Operand{}, false
		}
		prim := "read"
		switch m {
		case "fill_buf", "consume", "read_until", "read_line", "lines", "split":
			prim = "fill_buf"
		}
		if fn, _, _ := fb.l.lookupMethod(bty, m); fn != nil {
			return Operand{}, false
		}
		if fn, _, _ := fb.l.lookupMethod(bty, prim); fn == nil {
			return Operand{}, false
		}
	}
	byteSlMut := &Type{Kind: TySlice, Elem: U8Ty, Mut: true}
	vecU8 := &Type{Kind: TyVec, Elem: U8Ty}
	var argHints []*Type
	switch m {
	case "read", "read_exact":
		argHints = []*Type{byteSlMut}
	case "read_to_end":
		argHints = []*Type{{Kind: TyRef, Elem: vecU8, Mut: true}}
	case "read_to_string", "read_line":
		argHints = []*Type{{Kind: TyRef, Elem: StringTy, Mut: true}}
	case "read_until":
		argHints = []*Type{U8Ty, {Kind: TyRef, Elem: vecU8, Mut: true}}
	case "take":
		argHints = []*Type{U64Ty}
	case "split":
		argHints = []*Type{U8Ty}
	case "consume":
		argHints = []*Type{UsizeTy}
	case "chain":
		argHints = []*Type{nil}
	}
	if len(e.Args) != len(argHints) {
		return Operand{}, false
	}
	if m == "by_ref" {
		return Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, true
	}
	var self Operand
	var rTy *Type
	if readSelfConsuming[m] {
		if recvPlace.Type != nil && recvPlace.Type.Kind == TyRef && !isByteSlice(recvPlace.Type.Elem) && base.Type != nil && !isByteSlice(base.Type) {
			self, rTy = Operand{Kind: OpCopy, Place: recvPlace}, recvPlace.Type
		} else {
			self, rTy = Operand{Kind: OpCopy, Place: base}, bty
			if !slice {
				fb.markMoved(self)
			}
		}
	} else {
		self, rTy = Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, bty
	}
	name := "rd_" + m
	sub := map[string]*Type{"R2": rTy}
	if slice {
		switch m {
		case "read", "read_exact", "fill_buf", "consume":
			name = "slice_" + m
			sub = nil
		}
	}
	switch m {
	case "lines", "split", "read_until", "read_line":
		sub = map[string]*Type{"B": rTy}
	case "chain":
		sub = map[string]*Type{"A": rTy}
	}
	fn := fb.l.stdShimFn(name)
	if fn == nil {
		return Operand{}, false
	}
	// The receiver is bound to a hidden local so the call's arguments are
	// ordinary expressions (typed by the callee's parameters).
	fb.pushScope()
	st := self.Type()
	id := fb.newLocal("__gr_io_self", st, true)
	fb.emitAssign(Place{Local: id, Type: st}, Rvalue{Kind: RvUse, Left: self, Type: st})
	fb.bindName("__gr_io_self", id)
	args := append([]syntax.Expr{&syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: "__gr_io_self"}}}}}, e.Args...)
	op := fb.emitUserCall(fn, nil, sub, nil, args, want, e.Pos)
	fb.popScope()
	return op, true
}
