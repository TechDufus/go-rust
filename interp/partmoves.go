package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Partial moves (E0382). Moving a field out of a local (`let y = x.0;`,
// `take(s.name)`) leaves the rest usable: a later use of an overlapping
// place (`x.0`, `x.0.f`) or of the whole local (`x`, `&x`, `drop(x)`) is
// "use of moved value", as in rustc. Only straight-line code of a body is
// tracked (moves in branches, loops and closures are left alone), and only
// field chains of a local whose type is not a reference or Box (those are
// E0507 or move out of the box).

// partMove is a move of the field path of the local at vars[idx].
type partMove struct {
	idx  int
	path []string
	pos  syntax.Pos
}

// notePartMove records e, evaluated by value, as a partial move when it is
// a field chain of a local and its value's type is certainly not Copy.
func (ck *checker) notePartMove(e syntax.Expr) {
	if ck.flow.cond != 0 || ck.flow.closure != 0 {
		return
	}
	if _, ok := unparenExpr(e).(*syntax.FieldExpr); !ok {
		return
	}
	i, path := ck.placePath(e)
	if i < 0 || len(path) == 0 {
		return
	}
	for _, s := range path {
		if s == "*" || s == "[_]" || s == fruRead {
			return
		}
	}
	t := ck.vars[i].ty
	if t.known() && t.Def == boxDef && len(t.Args) == 1 {
		t = t.Args[0]
	}
	if !t.known() || t.Def == refDef || t.Def == boxDef || t.Def == ptrDef || !ck.movesTy(ck.exprTys[e]) {
		return
	}
	if t.Def.Kind == TDUnion {
		path = nil // the fields of a union share its storage: the whole value moves
	}
	ck.flow.pendingParts = append(ck.flow.pendingParts, partMove{i, path, e.ExprPos()})
}

// commitParts makes the partial moves of the current statement take effect.
func (ck *checker) commitParts() {
	for _, m := range ck.flow.pendingParts {
		if m.idx >= len(ck.vars) {
			continue
		}
		if ck.flow.partMoved == nil {
			ck.flow.partMoved = map[int][]partMove{}
		}
		ck.flow.partMoved[m.idx] = append(ck.flow.partMoved[m.idx], m)
	}
	ck.flow.pendingParts = ck.flow.pendingParts[:0]
}

// partRead reports E0382 when local i is used through path proj (nil for
// the whole value) after an overlapping part of it was moved.
func (ck *checker) partRead(i int, name string, proj []string, at syntax.Pos) {
	parts := ck.flow.partMoved[i]
	for _, s := range proj {
		if s == fruRead {
			return
		}
	}
	for _, m := range parts {
		if !overlaps(proj, m.path) {
			continue
		}
		switch {
		case len(m.path) == 0:
			ck.errorf(at, "E0382", "use of moved value: `%s`", name)
		case len(proj) < len(m.path):
			ck.errorf(at, "E0382", "use of partially moved value: `%s`", name)
		default:
			ck.errorf(at, "E0382", "use of moved value: `%s.%s`", name, strings.Join(m.path, "."))
		}
		delete(ck.flow.partMoved, i)
		return
	}
}

// reinitParts drops the partial moves of local i that an assignment to
// its place path re-initializes (the whole local for an empty path).
func (ck *checker) reinitParts(i int, path []string) {
	parts := ck.flow.partMoved[i]
	if len(parts) == 0 {
		return
	}
	if t := ck.vars[i].ty; t.known() && t.Def.Kind == TDUnion {
		path = nil // a union field's storage is the whole union
	}
	kept := parts[:0]
	for _, m := range parts {
		if len(path) <= len(m.path) && overlaps(path, m.path) {
			continue
		}
		kept = append(kept, m)
	}
	ck.flow.partMoved[i] = kept
}
