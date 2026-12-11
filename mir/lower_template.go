package mir

import (
	"fmt"

	"github.com/TechDufus/go-rust/syntax"
)

// A template is a small Rust block, written against `__gr_*` names, that
// implements a std method in terms of operations MIR already lowers. It is
// parsed on each use and lowered inside the current function, so user types
// get their own `<=`, closures and drops exactly as in hand-written code.
//
// binds names operands the template reads (each becomes a local of the
// operand's type, a moved-in owner when the operand owns heap data);
// exprs replace the `let name = ();` placeholders at the top of the block
// with caller-supplied expressions (closure arguments, patterns).
type tmplBind struct {
	name string
	op   Operand
}

func (fb *fnBuilder) lowerTemplate(body string, binds []tmplBind, exprs map[string]syntax.Expr, want *Type, pos syntax.Pos) Operand {
	f, err := syntax.ParseFile("<template>", "fn __gr_t() "+body, syntax.Edition2021)
	if err != nil || len(f.Items) != 1 {
		panic(fmt.Sprintf("mir: template: %v\n%s", err, body))
	}
	blk := f.Items[0].(*syntax.FnItem).Body
	for _, st := range blk.Stmts {
		if ls, ok := st.(*syntax.LetStmt); ok {
			if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
				if ex, ok := exprs[ip.Name]; ok {
					ls.Init = ex
				}
			}
		}
	}
	fb.pushScope()
	for _, b := range binds {
		ty := b.op.Type()
		id := fb.newLocal(b.name, ty, true)
		fb.emitAssign(Place{Local: id, Type: ty}, Rvalue{Kind: RvUse, Left: b.op, Type: ty})
		fb.markMoved(b.op)
		fb.bindName(b.name, id)
	}
	res := fb.lowerExpr(blk, want)
	fb.popScope()
	return res
}
