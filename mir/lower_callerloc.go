package mir

import (
	"fmt"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// #[track_caller] is modelled with a per-thread "caller location" slot (three
// scalars): a call site stores the location to report before calling a
// tracked function, and the tracked function copies the slot into locals on
// entry. A tracked function passes its own saved location on to the tracked
// functions it calls. Calls through fn pointers and vtables store the call
// site too; a function reached through a pointer or vtable that must report
// its own declaration instead goes through a shim that stores that.

// callerLocOps are the file / line / column operands a tracked callee
// called at pos reports.
func (fb *fnBuilder) callerLocOps(pos syntax.Pos) []Operand {
	if fb.callerLoc != nil {
		ops := make([]Operand, 3)
		for i, id := range fb.callerLoc {
			ops[i] = Operand{Kind: OpCopy, Place: Place{Local: id, Type: fb.fn.Locals[id].Type}}
		}
		return ops
	}
	return []Operand{fb.strOp(fb.mod.File), fb.intOp(int64(pos.Line), U32Ty), fb.intOp(int64(pos.Col), U32Ty)}
}

// emitCallerLoc stores the location a tracked callee called at pos reports.
func (fb *fnBuilder) emitCallerLoc(pos syntax.Pos) {
	fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "caller_loc_set", Elems: fb.callerLocOps(pos), Type: UnitTy})
}

// emitCallerLocFor stores the call-site location when callee is tracked.
func (fb *fnBuilder) emitCallerLocFor(callee *Function, pos syntax.Pos) {
	if callee != nil && callee.Tracked {
		fb.emitCallerLoc(pos)
	}
}

// initCallerLoc copies the location a call site stored into locals when the
// function being lowered is tracked.
func (fb *fnBuilder) initCallerLoc() {
	if !fb.fn.Tracked {
		return
	}
	fb.callerLoc = new([3]LocalID)
	kinds := []struct {
		name, intrinsic string
		ty              *Type
	}{
		{"_caller_file", "caller_loc_file", StrTy},
		{"_caller_line", "caller_loc_line", U32Ty},
		{"_caller_col", "caller_loc_col", U32Ty},
	}
	for i, k := range kinds {
		id := fb.newLocal(k.name, k.ty, false)
		fb.callerLoc[i] = id
		fb.emitAssign(Place{Local: id, Type: k.ty}, Rvalue{Kind: RvIntrinsic, Intrinsic: k.intrinsic, Type: k.ty})
	}
}

// locationShim returns a function with orig's signature that reports def's
// own declaration as the caller before running orig: what a #[track_caller]
// function becomes when called through a fn pointer or a vtable slot that
// does not carry the attribute.
func (l *lowerer) locationShim(orig string, def *interp.FnDef) string {
	name := orig + "$loc"
	if _, ok := l.fnMap[name]; ok {
		return name
	}
	of := l.fnMap[orig]
	if of == nil || def.Item == nil {
		return orig
	}
	sh := &Function{Name: name, Rust: of.Rust, RetType: of.RetType}
	sh.Locals = append(sh.Locals, Local{ID: 0, Name: "_ret", Type: of.RetType, Mut: true})
	var args []Operand
	for i, pid := range of.Params {
		t := of.Locals[pid].Type
		id := LocalID(len(sh.Locals))
		sh.Locals = append(sh.Locals, Local{ID: id, Name: fmt.Sprintf("a%d", i), Type: t, Mut: true})
		sh.Params = append(sh.Params, id)
		args = append(args, Operand{Kind: OpCopy, Place: Place{Local: id, Type: t}})
	}
	l.fnMap[name] = sh
	l.prog.Functions = append(l.prog.Functions, sh)
	fb := &fnBuilder{l: l, fn: sh, mod: def.Mod, terminated: map[BlockID]bool{}}
	fb.cur = fb.newBlock()
	fb.emitCallerLoc(def.Item.ItemPos())
	next := fb.newBlock()
	var dest *Place
	if of.RetType != nil && of.RetType.Kind != TyUnit && of.RetType.Kind != TyNever {
		dest = &Place{Local: 0, Type: of.RetType}
	}
	fb.terminate(Terminator{Kind: TermCall, Callee: orig, Args: args, Dest: dest, Next: next})
	fb.cur = next
	fb.terminate(Terminator{Kind: TermReturn})
	return name
}
