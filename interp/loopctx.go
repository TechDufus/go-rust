package interp

import "github.com/TechDufus/go-rust/syntax"

// `break` and `continue` outside of a loop (E0268), or inside a closure or
// `async` block that is not itself in one (E0267). Labeled jumps are left
// to name resolution; an unlabeled `break` in a labeled block is another
// error (E0695) and is not judged.

// loopState is where a body is with respect to loops.
type loopState struct {
	loops       int    // enclosing loops in the current body
	labeled     int    // enclosing labeled blocks in the current body
	whileCond   bool   // inside the condition of a `while` / `while let` loop (E0590)
	ctx         string // "": function, "closure", "async block", "const": a body boundary
	frames      []*breakFrame
	outerLabels []string // labels from enclosing bodies (E0767)
}

// breakFrame is a target of `break` (a loop or labeled block) in the
// current body. sets records, at each break reaching it, the `let x;`
// locals initialized there, for initialization after a `loop` or a
// labeled block (E0381). For a loop, assigns records the assignments in
// its body to immutable `let x;` locals declared before it (mark), and
// conts the locals maybe assigned at each `continue` (E0384, see
// loopRepeat).
type breakFrame struct {
	label   string
	loop    bool
	sets    []map[int]bool
	mark    int
	assigns []loopAssign
	conts   []map[int]bool
	// startMoved holds the locals already moved when the body began;
	// contMoves the moves of locals declared before a loop that reach one
	// of its `continue`s: the next iteration uses the moved value (E0382).
	startMoved map[int]bool
	contMoves  []moveAt
}

type loopAssign struct {
	idx int
	pos syntax.Pos
}

// breakTarget runs f (the body of a loop or labeled block) as a target of
// `break` and returns its frame.
func (ck *checker) breakTarget(label string, loop bool, f func()) *breakFrame {
	fr := &breakFrame{label: label, loop: loop, mark: len(ck.vars)}
	if loop && ck.flow.moved != nil {
		fr.startMoved = make(map[int]bool, len(ck.flow.moved))
		for k := range ck.flow.moved {
			fr.startMoved[k] = true
		}
	}
	ck.loop.frames = append(ck.loop.frames, fr)
	defer func() { ck.loop.frames = ck.loop.frames[:len(ck.loop.frames)-1] }()
	f()
	return fr
}

// contCand is a pending E0382 for a move that reaches a `continue`: the
// next iteration uses the moved value. rustc reports each move once, at a
// later use after the loop when there is one (the move also leaves the
// loop), else at the first use in the loop before the move, else at the
// move itself.
type contCand struct {
	name string
	pos  syntax.Pos
}

// contMovesAfter handles the moves reaching a `continue` of loop frame fr,
// whose repeated parts (body, also a while condition) are nodes: after the
// loop the local is maybe moved, and the in-loop report waits until the
// end of the body (dropped if a later use reports the same move).
func (ck *checker) contMovesAfter(fr *breakFrame, limit int, nodes ...any) {
	for _, m := range fr.contMoves {
		if m.idx >= limit || m.idx >= len(ck.vars) {
			continue // a binding of the loop pattern: fresh each iteration
		}
		if ck.flow.loopReported[m.pos] {
			continue
		}
		if ck.flow.loopReported == nil {
			ck.flow.loopReported = map[syntax.Pos]bool{}
		}
		ck.flow.loopReported[m.pos] = true
		v := ck.vars[m.idx]
		pos := m.pos
		for _, n := range nodes {
			visitSyntax(n, func(n any) bool {
				pe, ok := n.(*syntax.PathExpr)
				if !ok || len(pe.Path.Segments) != 1 || pe.Path.Global || pe.Path.QSelf != nil {
					return true
				}
				s := pe.Path.Segments[0]
				if s.Name == v.name && s.Mark == v.mark && posBefore(pe.Path.Pos, pos) {
					pos = pe.Path.Pos
				}
				return true
			})
		}
		if ck.flow.contPending == nil {
			ck.flow.contPending = map[syntax.Pos]contCand{}
		}
		ck.flow.contPending[m.pos] = contCand{v.name, pos}
		ck.flow.branchMoves = append(ck.flow.branchMoves, m)
	}
}

// flushContMoves reports the pending continue-move errors no later use
// reported.
func (ck *checker) flushContMoves() {
	for _, c := range ck.flow.contPending {
		ck.errorf(c.pos, "E0382", "use of moved value: `%s`", c.name)
	}
	ck.flow.contPending = nil
}

// noteLoopAssign records an assignment to the immutable `let x;` local i
// in every enclosing loop declared after it.
func (ck *checker) noteLoopAssign(i int, pos syntax.Pos) {
	for _, fr := range ck.loop.frames {
		if fr.loop && i < fr.mark {
			fr.assigns = append(fr.assigns, loopAssign{i, pos})
		}
	}
}

// noteContinue records the maybe-assigned locals at a `continue` in the
// loop it targets: the next iteration starts with them.
func (ck *checker) noteContinue(label string) {
	for k := len(ck.loop.frames) - 1; k >= 0; k-- {
		fr := ck.loop.frames[k]
		if fr.loop && (label == "" || fr.label == label) {
			fr.conts = append(fr.conts, ck.maybeAssigned())
			if ck.flow.moved != nil && !ck.flow.unreachable {
				for k, pos := range ck.flow.moved {
					if k < fr.mark && !fr.startMoved[k] {
						fr.contMoves = append(fr.contMoves, moveAt{k, pos})
					}
				}
				for _, m := range append(ck.flow.pending, ck.flow.branchMoves...) {
					if m.idx < fr.mark {
						fr.contMoves = append(fr.contMoves, m)
					}
				}
			}
			return
		}
	}
}

// maybeAssigned returns the `let x;` locals an assignment may have reached.
func (ck *checker) maybeAssigned() map[int]bool {
	set := map[int]bool{}
	for i := range ck.vars {
		if ck.vars[i].lateInit && ck.vars[i].maybeInit {
			set[i] = true
		}
	}
	return set
}

// loopRepeat reports E0384 for the assignments in a loop body to an
// immutable `let x;` declared before the loop that may already be assigned
// when the body runs again: where it ends normally (end, nil when it
// cannot) or at a `continue`.
func (ck *checker) loopRepeat(fr *breakFrame, end map[int]bool) {
	sets := fr.conts
	if end != nil {
		sets = append(sets, end)
	}
	for _, a := range fr.assigns {
		for _, s := range sets {
			if s[a.idx] {
				ck.deferErr(CheckError{Pos: a.pos, Code: "E0384", Msg: "cannot assign twice to immutable variable `" + ck.vars[a.idx].name + "`"})
				break
			}
		}
	}
}

// deferErr defers e (a borrow-check error, emitted only when the body
// type-checks) unless it is already deferred.
func (ck *checker) deferErr(e CheckError) {
	for _, x := range ck.deferred {
		if x == e {
			return
		}
	}
	ck.deferred = append(ck.deferred, e)
}

// restoreInits runs f and then undoes its initialization of the `let x;`
// locals declared before it: after a loop or labeled block only its exits
// count (see applyBreakInits).
func (ck *checker) restoreInits(f func()) {
	var unset []int
	for i := range ck.vars {
		if ck.vars[i].lateInit && ck.vars[i].uninit {
			unset = append(unset, i)
		}
	}
	f()
	for _, i := range unset {
		if i < len(ck.vars) && !ck.vars[i].uninitReported {
			ck.vars[i].uninit = true
		}
	}
}

// noteBreak records the initialized `let x;` locals at a `break` in the
// frame it leaves.
func (ck *checker) noteBreak(label string) {
	for k := len(ck.loop.frames) - 1; k >= 0; k-- {
		fr := ck.loop.frames[k]
		if label != "" && fr.label != label || label == "" && !fr.loop {
			continue
		}
		fr.sets = append(fr.sets, ck.initializedLate())
		return
	}
}

// initializedLate returns the `let x;` locals assigned so far.
func (ck *checker) initializedLate() map[int]bool {
	set := map[int]bool{}
	for i := range ck.vars {
		if ck.vars[i].lateInit && !ck.vars[i].uninit {
			set[i] = true
		}
	}
	return set
}

// applyBreakInits marks initialized the locals declared before mark that
// every exit of a loop or labeled block initializes: each break recorded
// in fr, and, for a labeled block that ends normally, its end (end).
func (ck *checker) applyBreakInits(fr *breakFrame, mark int, end map[int]bool) {
	sets := fr.sets
	if end != nil {
		sets = append(sets, end)
	}
	if len(sets) == 0 {
		return
	}
	for i := 0; i < mark && i < len(ck.vars); i++ {
		if !ck.vars[i].lateInit || !ck.vars[i].uninit {
			continue
		}
		all := true
		for _, s := range sets {
			if !s[i] {
				all = false
				break
			}
		}
		if all {
			ck.vars[i].uninit = false
		}
	}
}

// inBody runs f as a new body (closure, async or const block): the loops
// around it do not count.
func (ck *checker) inBody(ctx string, f func()) {
	saved := ck.loop
	ck.loop = loopState{ctx: ctx, outerLabels: ck.collectLabels()}
	defer func() { ck.loop = saved }()
	f()
}

// inLoop runs f (a loop body) one loop deeper.
func (ck *checker) inLoop(f func()) {
	savedWC := ck.loop.whileCond
	ck.loop.whileCond = false
	ck.loop.loops++
	defer func() {
		ck.loop.loops--
		ck.loop.whileCond = savedWC
	}()
	f()
}

// jumpOutside reports an unlabeled break (kw "break") or continue at pos
// that has no loop to jump to.
func (ck *checker) jumpOutside(pos syntax.Pos, kw, label string) {
	if label != "" {
		ck.checkLabelJump(pos, kw, label)
		return
	}
	if ck.loop.whileCond && pos.Line > 0 {
		ck.errorf(pos, "E0590", "`break` or `continue` with no label in the condition of a `while` loop")
		return
	}
	if ck.loop.loops > 0 || ck.loop.labeled > 0 || pos.Line == 0 {
		return
	}
	switch ck.loop.ctx {
	case "":
		if kw == "break" {
			ck.errorf(pos, "E0268", "`break` outside of a loop or labeled block")
		} else {
			ck.errorf(pos, "E0268", "`continue` outside of a loop")
		}
	case "closure":
		ck.errorf(pos, "E0267", "`%s` inside of a closure", kw)
	case "async block":
		ck.errorf(pos, "E0267", "`%s` inside `async` block", kw)
	}
}
