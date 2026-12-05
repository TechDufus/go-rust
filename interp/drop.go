package interp

import (
	"github.com/TechDufus/go-rust/syntax"
)

// Drop support. Everything here is inert unless the program contains an
// `impl Drop`, so programs without destructors pay nothing.

type dropEntry struct {
	cell *Value
}

// movedV marks a place whose value has been moved out.
var movedV = Value{T: VUnit, K: 1}

func isMoved(v Value) bool { return v.T == VUnit && v.K == 1 }

// trackDrop registers a binding for drop at scope exit. Bindings that hold
// no destructor yet but may receive one later (empty Vec, None, ...) are
// registered too: the cell's content at scope exit is what gets dropped.
func (in *Interp) trackDrop(fr *Frame, cell *Value, v Value) {
	if !in.g.anyDrop {
		return
	}
	in.claiming = true
	nd := in.needsDrop(v, 0)
	in.claiming = false
	if !(nd || mayHoldDrop(v, 0)) {
		return
	}
	fr.drops = append(fr.drops, dropEntry{cell: cell})
}

// trackSelfDrop registers a by-value receiver for drop at function exit. The
// receiver does not take ownership of lock guards inside it (they stay
// statement temporaries unless the callee binds them).
func (in *Interp) trackSelfDrop(fr *Frame, cell *Value, v Value) {
	if !in.g.anyDrop || !(in.needsDrop(v, 0) || mayHoldDrop(v, 0)) {
		return
	}
	fr.drops = append(fr.drops, dropEntry{cell: cell})
}

// claimGuards makes the lock guards inside v owned by the place v is being
// stored into, so they are not released at the end of the statement.
func (in *Interp) claimGuards(v Value) {
	if len(in.tempGuards) == 0 {
		return
	}
	in.claiming = true
	in.needsDrop(v, 0)
	in.claiming = false
}

// tempGuard is a lock guard that exists only as a statement temporary until
// a binding claims it; unclaimed guards are released when the statement ends.
type tempGuard interface{ sweep() }

func (in *Interp) sweepGuards(mark int) {
	for _, g := range in.tempGuards[mark:] {
		g.sweep()
	}
	clear(in.tempGuards[mark:])
	in.tempGuards = in.tempGuards[:mark]
}

// mayHoldDrop reports whether v is (or contains) an empty container or None
// that could later be filled with values needing drop glue.
func mayHoldDrop(v Value, depth int) bool {
	if depth > 4 {
		return false
	}
	switch v.T {
	case VVec:
		return len(v.List().E) == 0
	case VEnum:
		en := v.Enum()
		if en.Def == optionDef && en.V == 0 {
			return true
		}
		for _, f := range en.F {
			if mayHoldDrop(f, depth+1) {
				return true
			}
		}
	case VStruct:
		for _, f := range v.Struct().F {
			if mayHoldDrop(f, depth+1) {
				return true
			}
		}
	case VTuple:
		for _, f := range v.List().E {
			if mayHoldDrop(f, depth+1) {
				return true
			}
		}
	}
	return false
}

// runDrops drops tracked bindings registered after mark, in reverse order.
func (in *Interp) runDrops(fr *Frame, mark int) {
	// Preserve control flow state across destructors.
	ctl, label, cv := in.ctl, in.label, in.ctlVal
	in.ctl = ctlNone
	for i := len(fr.drops) - 1; i >= mark; i-- {
		cell := fr.drops[i].cell
		v := *cell
		*cell = movedV
		in.dropValue(v)
	}
	fr.drops = fr.drops[:mark]
	in.ctl, in.label, in.ctlVal = ctl, label, cv
}

// markMoved records a move out of a local when the value owns a destructor.
func (in *Interp) markMoved(cell *Value) {
	if in.g.anyDrop && (in.needsDrop(*cell, 0) || cell.T == VVec && len(cell.List().E) == 0) {
		*cell = movedV
	}
}

// commitMoves finalizes the by-move pattern bindings recorded since mark:
// the matched-out places no longer own their values, so their destructors
// must not run again. discardMoves forgets them (the pattern did not match).
func (in *Interp) commitMoves(mark int) {
	for _, p := range in.moves[mark:] {
		if p.T != VUnit && in.needsDrop(*p, 0) {
			*p = movedV
		}
	}
	in.moves = in.moves[:mark]
}

func (in *Interp) discardMoves(mark int) { in.moves = in.moves[:mark] }

// dropTemps drops the temporaries (`&expr` operands) created since mark.
func (in *Interp) dropTemps(fr *Frame, mark int) {
	ctl, label, cv := in.ctl, in.label, in.ctlVal
	in.ctl = ctlNone
	for i := len(fr.temps) - 1; i >= mark; i-- {
		cell := fr.temps[i]
		v := *cell
		if !isMoved(v) {
			in.dropValue(v)
		}
	}
	fr.temps = fr.temps[:mark]
	in.ctl, in.label, in.ctlVal = ctl, label, cv
}

// dropTemp drops a discarded temporary.
func (in *Interp) dropTemp(v Value) {
	if in.g.anyDrop && v.T != VRef && in.needsDrop(v, 0) {
		in.dropValue(v)
	}
}

// dropMoved drops a value passed to std::mem::drop.
func (in *Interp) dropMoved(v Value) {
	if in.g.anyDrop && v.T != VRef {
		in.dropValue(v)
	}
}

// forget prevents a value's destructor from running (mem::forget).
func (in *Interp) forget(v Value) {}

func (in *Interp) needsDrop(v Value, depth int) bool {
	if depth > 8 {
		return false
	}
	switch v.T {
	case VStruct:
		s := v.Struct()
		if in.defHasDrop(s.Def) {
			return true
		}
		for _, f := range s.F {
			if in.needsDrop(f, depth+1) {
				return true
			}
		}
	case VEnum:
		en := v.Enum()
		if in.defHasDrop(en.Def) {
			return true
		}
		for _, f := range en.F {
			if in.needsDrop(f, depth+1) {
				return true
			}
		}
	case VTuple, VArray, VVec:
		for _, e := range v.List().E {
			if in.needsDrop(e, depth+1) {
				return true
			}
		}
	case VBox:
		return in.needsDrop(v.R.(*Box).V, depth+1)
	case VNative:
		if d, ok := v.R.(dropper); ok {
			return d.needsDrop(in, depth+1)
		}
	case VFn:
		c := v.R.(*Callable)
		if c.Kind == CClosure && c.Closure.expr.Move {
			for _, b := range c.Closure.captured {
				if in.needsDrop(*b.cell, depth+1) {
					return true
				}
			}
		}
	}
	return false
}

func (in *Interp) defHasDrop(d *TypeDef) bool {
	if d.hasDrop == 0 {
		d.hasDrop = -1
		for _, im := range d.Impls {
			if im.Trait != nil && im.Trait.Name == "Drop" {
				d.hasDrop = 1
			}
		}
	}
	return d.hasDrop == 1
}

// dropper is implemented by natives that own values (collections, Rc).
type dropper interface {
	needsDrop(in *Interp, depth int) bool
	drop(in *Interp)
}

// dropValue runs destructors for v and everything it owns.
func (in *Interp) dropValue(v Value) {
	switch v.T {
	case VStruct:
		s := v.Struct()
		if in.defHasDrop(s.Def) {
			in.callDrop(v)
		}
		for _, f := range s.F {
			if !isMoved(f) {
				in.dropValue(f)
			}
		}
	case VEnum:
		en := v.Enum()
		if in.defHasDrop(en.Def) {
			in.callDrop(v)
		}
		for _, f := range en.F {
			in.dropValue(f)
		}
	case VTuple, VArray, VVec:
		for _, e := range v.List().E {
			if !isMoved(e) {
				in.dropValue(e)
			}
		}
	case VBox:
		in.dropValue(v.R.(*Box).V)
	case VNative:
		if d, ok := v.R.(dropper); ok {
			d.drop(in)
		}
	case VFn:
		c := v.R.(*Callable)
		if c.Kind == CClosure && c.Closure.expr.Move {
			for _, b := range c.Closure.captured {
				if !isMoved(*b.cell) {
					in.dropValue(*b.cell)
				}
			}
		}
	}
}

func (in *Interp) callDrop(v Value) {
	var def *TypeDef
	if v.T == VStruct {
		def = v.Struct().Def
	} else {
		def = v.Enum().Def
	}
	m := in.userTraitMethod(def, "Drop", "drop")
	if m == nil {
		return
	}
	cell := new(Value)
	*cell = v
	in.invokeMethod(m, refV(cell, true), nil, nil, syntax.Pos{})
}
