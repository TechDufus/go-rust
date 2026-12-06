package interp

import "github.com/TechDufus/go-rust/syntax"

// `break` and `continue` outside of a loop (E0268), or inside a closure or
// `async` block that is not itself in one (E0267). Labeled jumps are left
// to name resolution; an unlabeled `break` in a labeled block is another
// error (E0695) and is not judged.

// loopState is where a body is with respect to loops.
type loopState struct {
	loops   int    // enclosing loops in the current body
	labeled int    // enclosing labeled blocks in the current body
	ctx     string // "": function, "closure", "async block", "const": a body boundary
	frames  []*breakFrame
}

// breakFrame is a target of `break` (a loop or labeled block) in the
// current body. sets records, at each break reaching it, the `let x;`
// locals initialized there, for initialization after a `loop` or a
// labeled block (E0381).
type breakFrame struct {
	label string
	loop  bool
	sets  []map[int]bool
}

// breakTarget runs f (the body of a loop or labeled block) as a target of
// `break` and returns its frame.
func (ck *checker) breakTarget(label string, loop bool, f func()) *breakFrame {
	fr := &breakFrame{label: label, loop: loop}
	ck.loop.frames = append(ck.loop.frames, fr)
	defer func() { ck.loop.frames = ck.loop.frames[:len(ck.loop.frames)-1] }()
	f()
	return fr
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
	ck.loop = loopState{ctx: ctx}
	defer func() { ck.loop = saved }()
	f()
}

// inLoop runs f (a loop body) one loop deeper.
func (ck *checker) inLoop(f func()) {
	ck.loop.loops++
	defer func() { ck.loop.loops-- }()
	f()
}

// jumpOutside reports an unlabeled break (kw "break") or continue at pos
// that has no loop to jump to.
func (ck *checker) jumpOutside(pos syntax.Pos, kw, label string) {
	if label != "" || ck.loop.loops > 0 || ck.loop.labeled > 0 || pos.Line == 0 {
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
