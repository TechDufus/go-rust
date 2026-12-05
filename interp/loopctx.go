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
