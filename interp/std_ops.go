package interp

// Operator trait methods called explicitly on primitives
// (`use std::ops::Add; 2.add(3)`, `x.add_assign(1)`, `b.not()`).

func init() {
	binary := func(op string) NativeMethod {
		return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.binaryArith(op, *recv, unwrapRefs(args[0]), c.pos)
		}
	}
	assign := func(op string) NativeMethod {
		return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			*recv = in.binaryArith(op, *recv, unwrapRefs(args[0]), c.pos)
			return unitV
		}
	}
	t := map[string]NativeMethod{
		"neg": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return in.negate(*recv, c.pos) },
		"not": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return in.not(*recv, c.pos) },
	}
	for op, tr := range opTraits {
		t[tr[1]] = binary(op)
		t[tr[1]+"_assign"] = assign(op)
	}
	methods("int", t)
	methods("float", t)
	methods("bool", map[string]NativeMethod{
		"not":           t["not"],
		"bitand":        t["bitand"],
		"bitor":         t["bitor"],
		"bitxor":        t["bitxor"],
		"bitand_assign": t["bitand_assign"],
		"bitor_assign":  t["bitor_assign"],
		"bitxor_assign": t["bitxor_assign"],
	})
}
