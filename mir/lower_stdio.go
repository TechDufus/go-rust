package mir

import "github.com/TechDufus/go-rust/syntax"

// std::io::Stdout / Stderr (and their locks) natively: zero-sized handles
// whose io::Write methods write straight to the C stdout / stderr streams,
// the ones println! / eprintln! use, so output stays in program order.

// stdioNew constructs `io::stdout()` / `io::stderr()` (ty StdoutTy or StderrTy).
func (fb *fnBuilder) stdioNew(ty *Type) Operand {
	tmp := fb.newTemp(ty)
	fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "stdio_new", Type: ty})
	return Operand{Kind: OpCopy, Place: tmp}
}

// lowerStdioMethod lowers the io::Write methods (and lock) of Stdout / Stderr.
func (fb *fnBuilder) lowerStdioMethod(base Place, bty *Type, e *syntax.MethodCallExpr) (Operand, bool) {
	if bty.Kind != TyStdout && bty.Kind != TyStderr {
		return Operand{}, false
	}
	self := Operand{Kind: OpCopy, Place: base}
	byteSl := &Type{Kind: TySlice, Elem: U8Ty}
	result := func(ok *Type, v Operand) Operand {
		rt := &Type{Kind: TyResult, Ok: ok, Err: fb.l.ioErrTy()}
		tmp := fb.newTemp(rt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{v}, Type: rt})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	switch e.Method {
	case "lock":
		if len(e.Args) == 0 {
			return fb.stdioNew(bty), true
		}
	case "by_ref":
		if len(e.Args) == 0 {
			return Operand{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, true
		}
	case "write", "write_all":
		if len(e.Args) == 1 {
			b := fb.coerce(fb.lowerExpr(e.Args[0], byteSl), byteSl)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "stdio_write", Elems: []Operand{self, b}, Type: UnitTy})
			if e.Method == "write_all" {
				return result(UnitTy, fb.unitOp()), true
			}
			n := fb.newTemp(UsizeTy)
			fb.emitAssign(n, Rvalue{Kind: RvLen, Place: fb.toPlace(b), Type: UsizeTy})
			return result(UsizeTy, Operand{Kind: OpCopy, Place: n}), true
		}
	case "write_fmt":
		if len(e.Args) == 1 {
			s := fb.coerce(fb.lowerExpr(e.Args[0], StringTy), StrTy)
			intr := "print_str"
			if bty.Kind == TyStderr {
				intr = "eprint_str"
			}
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{s}, Type: UnitTy})
			return result(UnitTy, fb.unitOp()), true
		}
	case "flush":
		if len(e.Args) == 0 {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "stdio_flush", Elems: []Operand{self}, Type: UnitTy})
			return result(UnitTy, fb.unitOp()), true
		}
	}
	return Operand{}, false
}

// userWriteAll calls std's provided io::Write::write_all on a user type that
// defines only `write` (base is the writer place); false when it has no write.
func (fb *fnBuilder) userWriteAll(base Place, bty *Type, buf Operand) (Operand, bool) {
	if bty.Kind != TyStruct && bty.Kind != TyEnum {
		return Operand{}, false
	}
	if wf, _, _ := fb.l.lookupMethod(bty, "write"); wf == nil {
		return Operand{}, false
	}
	name := fb.l.writeAllShim(bty)
	if name == "" {
		return Operand{}, false
	}
	rt := &Type{Kind: TyResult, Ok: UnitTy, Err: fb.l.ioErrTy()}
	dest := fb.newTemp(rt)
	next := fb.newBlock()
	fb.terminate(Terminator{
		Kind:   TermCall,
		Callee: name,
		Args:   []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}, buf},
		Dest:   &dest,
		Next:   next,
	})
	fb.cur = next
	return Operand{Kind: OpCopy, Place: dest}, true
}
