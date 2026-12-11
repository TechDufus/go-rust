package mir

import (
	"strconv"

	"github.com/TechDufus/go-rust/syntax"
)

// Formatter flags and the core::fmt Debug builders (DebugStruct, DebugTuple,
// DebugList, DebugSet, DebugMap). A builder is one runtime value (gr_dbgb)
// whatever its kind; entries are rendered with Debug into the Formatter's
// buffer, inheriting its # flag like Rust's PadAdapter-wrapped Formatter.

// dbgBuilderCtors maps Formatter builder constructors to their runtime kind
// and whether they take a name.
var dbgBuilderCtors = map[string]struct {
	kind  string
	named bool
}{
	"debug_struct": {"GR_DBG_STRUCT", true},
	"debug_tuple":  {"GR_DBG_TUPLE", true},
	"debug_list":   {"GR_DBG_LIST", false},
	"debug_set":    {"GR_DBG_SET", false},
	"debug_map":    {"GR_DBG_MAP", false},
}

// debugBuilderTy is the MIR type of the std builder type named name
// (DebugStruct, DebugTuple, DebugList, DebugSet, DebugMap).
func debugBuilderTy(name string) *Type {
	kinds := map[string]string{"DebugStruct": "GR_DBG_STRUCT", "DebugTuple": "GR_DBG_TUPLE", "DebugList": "GR_DBG_LIST", "DebugSet": "GR_DBG_SET", "DebugMap": "GR_DBG_MAP"}
	return &Type{Kind: TyDebugBuilder, Name: kinds[name]}
}

// lowerFmtBuilderMethod lowers Formatter::alternate and the builder
// constructors on a Formatter, and the methods of a builder.
func (fb *fnBuilder) lowerFmtBuilderMethod(base Place, bty *Type, e *syntax.MethodCallExpr) (Operand, bool) {
	okResult := func() Operand {
		rt := &Type{Kind: TyResult, Ok: UnitTy, Err: StringTy}
		tmp := fb.newTemp(rt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	if bty.Kind == TyFormatter {
		if op, ok := fb.lowerFormatterSpecMethod(base, e); ok {
			return op, true
		}
		if e.Method == "alternate" && len(e.Args) == 0 {
			tmp := fb.newTemp(BoolTy)
			fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "fmt_alternate", Elems: []Operand{{Kind: OpCopy, Place: base}}, Type: BoolTy})
			return Operand{Kind: OpCopy, Place: tmp}, true
		}
		ctor, ok := dbgBuilderCtors[e.Method]
		if !ok {
			return Operand{}, false
		}
		name := fb.strOp("")
		if ctor.named {
			if len(e.Args) != 1 {
				return Operand{}, false
			}
			name = fb.coerce(fb.lowerExpr(e.Args[0], StrTy), StrTy)
		} else if len(e.Args) != 0 {
			return Operand{}, false
		}
		bt := &Type{Kind: TyDebugBuilder, Name: ctor.kind}
		tmp := fb.newTemp(bt)
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "dbgb_new", Elems: []Operand{{Kind: OpCopy, Place: base}, name}, Type: bt})
		return Operand{Kind: OpCopy, Place: tmp}, true
	}
	if bty.Kind != TyDebugBuilder {
		return Operand{}, false
	}
	refP := fb.refOfPlace(base, true)
	self := Operand{Kind: OpCopy, Place: refP}
	entry := func(intr string, label Operand, val syntax.Expr) {
		v := fb.lowerExpr(val, nil)
		// The value's (and its fields') user Debug impls must exist
		// (regex-syntax's `Byte(r.start)..=Byte(r.end)` set entries).
		fb.l.enqueueDebugImpls(v.Type(), map[string]bool{})
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{self, label, v}, Type: UnitTy})
	}
	switch e.Method {
	case "field":
		switch len(e.Args) {
		case 1: // DebugTuple::field(value)
			entry("dbgb_entry", fb.strOp(""), e.Args[0])
		case 2: // DebugStruct::field(name, value)
			entry("dbgb_entry", fb.coerce(fb.lowerExpr(e.Args[0], StrTy), StrTy), e.Args[1])
		default:
			return Operand{}, false
		}
		return self, true
	case "entry":
		switch len(e.Args) {
		case 1: // DebugList / DebugSet
			entry("dbgb_entry", fb.strOp(""), e.Args[0])
		case 2: // DebugMap::entry(key, value)
			entry("dbgb_key", fb.strOp(""), e.Args[0])
			entry("dbgb_value", fb.strOp(""), e.Args[1])
		default:
			return Operand{}, false
		}
		return self, true
	case "key", "value":
		if len(e.Args) != 1 {
			return Operand{}, false
		}
		entry("dbgb_"+e.Method, fb.strOp(""), e.Args[0])
		return self, true
	case "entries":
		if len(e.Args) != 1 {
			return Operand{}, false
		}
		fb.lowerDbgEntries(refP, e)
		return self, true
	case "finish", "finish_non_exhaustive":
		if len(e.Args) != 0 {
			return Operand{}, false
		}
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "dbgb_" + e.Method, Elems: []Operand{self}, Type: UnitTy})
		return okResult(), true
	}
	return Operand{}, false
}

// lowerDbgEntries lowers `b.entries(iter)` as
// `for item in iter { b.entry(&item) }`, with map builders destructuring
// `(key, value)` items into `b.entry(&key, &value)`.
func (fb *fnBuilder) lowerDbgEntries(builderRef Place, e *syntax.MethodCallExpr) {
	seq := strconv.Itoa(len(fb.fn.Locals))
	name := func(s string) string { return "__dbg_" + s + "_" + seq }
	path := func(n string) syntax.Expr {
		return &syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Path: &syntax.Path{Pos: e.Pos, Segments: []syntax.PathSegment{{Name: n}}}}
	}
	ref := func(n string) syntax.Expr {
		return &syntax.RefExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, X: path(n)}
	}
	bName := name("b")
	var pat syntax.Pat
	var args []syntax.Expr
	if bt := builderRef.Type; bt != nil && bt.Elem != nil && bt.Elem.Name == "GR_DBG_MAP" {
		k, v := name("k"), name("v")
		pat = &syntax.TuplePat{Elems: []syntax.Pat{&syntax.IdentPat{Name: k, Pos: e.Pos}, &syntax.IdentPat{Name: v, Pos: e.Pos}}, Pos: e.Pos}
		args = []syntax.Expr{ref(k), ref(v)}
	} else {
		it := name("item")
		pat = &syntax.IdentPat{Name: it, Pos: e.Pos}
		args = []syntax.Expr{ref(it)}
	}
	call := &syntax.MethodCallExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Recv: path(bName), Method: "entry", Args: args}
	loop := &syntax.ForExpr{
		ExprBase: syntax.ExprBase{Pos: e.Pos},
		Pat:      pat,
		Iter:     e.Args[0],
		Body:     &syntax.BlockExpr{ExprBase: syntax.ExprBase{Pos: e.Pos}, Stmts: []syntax.Stmt{&syntax.ExprStmt{Expr: call, Semi: true}}},
	}
	fb.pushScope()
	fb.bindName(bName, builderRef.Local)
	fb.lowerFor(loop)
	fb.popScope()
}
