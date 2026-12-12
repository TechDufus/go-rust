package mir

import (
	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// Std types the native backend models in Rust: the interpreter's native std
// types map onto the definitions in the prelude's `__gorust_std` module
// (interp/prelude_native.rs), lowered like user code.

// stdShimNames maps "module::Type" of a native std type to its shim's name.
var stdShimNames = map[string]string{
	"time::Duration":    "Duration",
	"time::Instant":     "Instant",
	"time::SystemTime":  "SystemTime",
	"io::Error":         "IoError",
	"io::Stdin":         "Stdin",
	"io::StdinLock":     "StdinLock",
	"io::BufReader":     "BufReader",
	"io::BufWriter":     "BufWriter",
	"io::Lines":         "Lines",
	"fs::File":          "File",
	"process::ExitCode": "ExitCode",
}

// shimModNames are the prelude modules holding shim definitions.
var shimModNames = []string{"__gorust_std", "__gorust_io"}

func (l *lowerer) shimMods() []*interp.Module {
	if l.cp.Std == nil {
		return nil
	}
	var out []*interp.Module
	for _, n := range shimModNames {
		if m, ok := l.cp.Std.Root.Types[n].(*interp.Module); ok {
			out = append(out, m)
		}
	}
	return out
}

func (l *lowerer) shimDef(name string) *interp.TypeDef {
	for _, m := range l.shimMods() {
		if d, ok := m.Types[name].(*interp.TypeDef); ok {
			return d
		}
	}
	return nil
}

// shimType instantiates the shim type `name` (nil when the prelude has none).
func (l *lowerer) shimType(name string, gargs []*Type) *Type {
	if d := l.shimDef(name); d != nil {
		return l.instantiateTypeDef(d, gargs)
	}
	return nil
}

// stdShimType maps a native std TypeDef to its shim type, or nil.
func (l *lowerer) stdShimType(d *interp.TypeDef, gargs []*Type) *Type {
	if d.Kind != interp.TDNative || d.Mod == nil {
		return nil
	}
	if name, ok := stdShimNames[d.Mod.Name+"::"+d.Name]; ok {
		return l.shimType(name, gargs)
	}
	return nil
}

func (l *lowerer) stdShimFn(name string) *interp.FnDef {
	for _, m := range l.shimMods() {
		if f, ok := m.Values[name].(*interp.FnDef); ok {
			return f
		}
	}
	return nil
}

// callShimFn calls the shim function `name` with the argument expressions.
func (fb *fnBuilder) callShimFn(name string, args []syntax.Expr, want *Type, pos syntax.Pos) (Operand, bool) {
	fn := fb.l.stdShimFn(name)
	if fn == nil {
		return Operand{}, false
	}
	return fb.emitUserCall(fn, nil, nil, nil, args, want, pos), true
}

// callShimFnOps calls the shim function `name` with lowered operands.
func (fb *fnBuilder) callShimFnOps(name string, sub map[string]*Type, ops []Operand, want *Type, pos syntax.Pos) (Operand, bool) {
	fn := fb.l.stdShimFn(name)
	if fn == nil {
		return Operand{}, false
	}
	return fb.emitUserCallOps(fn, nil, sub, nil, ops, want, pos), true
}

// lowerUserSum lowers `iter.sum()` / `iter.product()` whose result type is a
// struct or enum with a user (or shim) `Sum` / `Product` impl: the impl's
// `sum(iter)` is called with the iterator, picking the impl by item type.
func (fb *fnBuilder) lowerUserSum(e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	st := want
	if e.Turbo != nil && len(e.Turbo.Args) > 0 && e.Turbo.Args[0].Type != nil {
		st = fb.l.resolveType(e.Turbo.Args[0].Type, fb.mod, fb.selfTy, fb.tyArgs)
	}
	if st == nil || (st.Kind != TyStruct && st.Kind != TyEnum) {
		return Operand{}, false
	}
	if fn, _, _ := fb.l.lookupMethodIn(st, e.Method, fb.mod); fn == nil {
		return Operand{}, false
	}
	trait := "Sum"
	if e.Method == "product" {
		trait = "Product"
	}
	op := fb.lowerExpr(e.Recv, nil)
	var fn *interp.FnDef
	var sty *Type
	var sub map[string]*Type
	if t := op.Type(); t != nil && t.Elem != nil && (t.Kind == TyVec || t.Kind == TySlice || t.Kind == TyArray) {
		fn, sty, sub = fb.l.lookupTraitMethodWithTraitArgs(st, trait, e.Method, []*Type{t.Elem})
	}
	if fn == nil {
		fn, sty, sub = fb.l.lookupMethodIn(st, e.Method, fb.mod)
	}
	if fn == nil {
		return Operand{}, false
	}
	return fb.emitUserCallOps(fn, sty, sub, nil, []Operand{op}, want, e.Pos), true
}

// ioErrTy is std::io::Error (the shim's IoError); a String when the prelude
// has no shim.
func (l *lowerer) ioErrTy() *Type {
	if t := l.shimType("IoError", nil); t != nil {
		return t
	}
	return StringTy
}

// mpscShimType is std::sync::mpsc's Sender / SyncSender / Receiver: the
// shim's MpscSender / MpscSyncSender / MpscReceiver over the element type.
func (l *lowerer) mpscShimType(name string, gargs []*Type) *Type {
	elem := I32Ty
	if len(gargs) > 0 && gargs[0] != nil {
		elem = gargs[0]
	}
	return l.shimType("Mpsc"+name, []*Type{elem})
}

// ioBoundVecHint types an untyped empty `Vec` initializing a struct field of
// a type parameter bounded by io::Write / Read / BufRead: the only std Vec
// implementing them is Vec<u8>.
func ioBoundVecHint(td *interp.TypeDef, fty syntax.Type, init syntax.Expr) *Type {
	if !isUntypedEmptyVec(init) {
		return nil
	}
	pt, ok := fty.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 {
		return nil
	}
	si, ok := td.Item.(*syntax.StructItem)
	if !ok {
		return nil
	}
	for _, b := range boundTraitNames(si.Generics, pt.Path.Segments[0].Name) {
		if b == "Write" || b == "Read" || b == "BufRead" {
			return &Type{Kind: TyVec, Elem: U8Ty}
		}
	}
	return nil
}
