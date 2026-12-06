package interp

import (
	"math"
	"sort"

	"github.com/TechDufus/go-rust/syntax"
)

// Unreachable match arms by usefulness (the `unreachable_patterns` lint,
// an error under `#![deny]`): an alternative of an arm is unreachable when
// no value it matches escapes the unguarded arms (and the earlier
// alternatives of its own arm) before it. Lowering gives up (and nothing is
// reported) on any pattern the exhaustiveness check does not understand.

// unreachableAlts reports the unreachable alternatives of match e, whose
// scrutinee has type x.
func (ck *checker) unreachableAlts(e *syntax.MatchExpr, x *Ty) {
	if !ck.lintDenied("unreachable_patterns") {
		return
	}
	ex := &exh{ck: ck, litOpen: true}
	var rows [][]*dpat
	for _, arm := range e.Arms {
		if !ck.in.cfgAttrs(arm.Attrs) {
			continue
		}
		alts := orAlts(arm.Pat)
		lowered := make([]*dpat, len(alts))
		if !catchAbort(func() {
			for i, alt := range alts {
				lowered[i] = ex.lower(alt, x)
			}
		}) {
			return // later arms depend on this one
		}
		var own [][]*dpat
		var dead []syntax.Pat
		for i, alt := range alts {
			// Under a guard each alternative is tried in turn until the
			// guard holds, so earlier alternatives shadow nothing.
			prev := rows
			if arm.Guard == nil {
				prev = append(append([][]*dpat(nil), rows...), own...)
			}
			useful := true
			if !catchAbort(func() { useful = ex.usefulQ(prev, []*dpat{lowered[i]}) }) {
				return
			}
			if !useful {
				dead = append(dead, alt)
			}
			own = append(own, []*dpat{lowered[i]})
		}
		if len(dead) == len(alts) {
			dead = []syntax.Pat{arm.Pat} // rustc reports a wholly unreachable arm once
		}
		for _, p := range dead {
			if pos := patStart(p); pos.Line > 0 && ck.lintDenied("unreachable_patterns", arm.Attrs) {
				ck.errorf(pos, "", "unreachable pattern")
			}
		}
		if arm.Guard == nil {
			rows = append(rows, own...)
		}
	}
}

// usefulQ reports whether the pattern vector q matches some value no row
// of rows matches (Maranget's U).
func (ex *exh) usefulQ(rows [][]*dpat, q []*dpat) bool {
	ex.steps++
	if ex.steps > 100_000 {
		abortExh()
	}
	if len(q) == 0 {
		return len(rows) == 0
	}
	rows = expandOr(rows)
	q0 := q[0]
	if q0.k == cOr {
		for _, a := range q0.fields {
			if ex.usefulQ(rows, append([]*dpat{a}, q[1:]...)) {
				return true
			}
		}
		return false
	}
	var heads []*dpat
	for _, r := range rows {
		if r[0].k != cWild {
			heads = append(heads, r[0])
		}
	}
	var ctors []*dpat
	if q0.k == cWild {
		var missing string
		ctors, missing = ex.split(heads)
		if missing != "" {
			var def [][]*dpat
			for _, r := range rows {
				if r[0].k == cWild {
					def = append(def, r[1:])
				}
			}
			return ex.usefulQ(def, q[1:])
		}
	} else {
		ctors = ctorsWithin(q0, heads)
	}
	for _, c := range ctors {
		a := arity(c)
		qs, ok := specialize(c, q, a)
		if !ok {
			continue
		}
		var sub [][]*dpat
		for _, r := range rows {
			if s, ok := specialize(c, r, a); ok {
				sub = append(sub, s)
			}
		}
		if ex.usefulQ(sub, qs) {
			return true
		}
	}
	return false
}

// ctorsWithin returns the constructors, split at the boundaries heads use,
// that together make up the values the constructor pattern q0 matches.
func ctorsWithin(q0 *dpat, heads []*dpat) []*dpat {
	for _, h := range heads {
		if h.k != q0.k || q0.k == cVar && h.def != q0.def {
			abortExh() // ill-typed: left to the type checks
		}
	}
	switch q0.k {
	case cVar:
		return []*dpat{{k: cVar, idx: q0.idx, def: q0.def}}
	case cBool:
		return []*dpat{{k: cBool, idx: q0.idx}}
	case cSingle:
		return []*dpat{{k: cSingle, shape: q0.shape, tuple: q0.tuple, fields: wilds(len(q0.fields))}}
	case cOpaque:
		return []*dpat{q0}
	case cRange:
		if q0.inf {
			abortExh()
		}
		cuts := []uint64{q0.r.lo}
		for _, h := range heads {
			if h.inf {
				abortExh()
			}
			if h.r.lo > q0.r.lo && h.r.lo <= q0.r.hi {
				cuts = append(cuts, h.r.lo)
			}
			if h.r.hi < math.MaxUint64 && h.r.hi+1 > q0.r.lo && h.r.hi+1 <= q0.r.hi {
				cuts = append(cuts, h.r.hi+1)
			}
		}
		sort.Slice(cuts, func(i, j int) bool { return cuts[i] < cuts[j] })
		var out []*dpat
		for i, c := range cuts {
			if i > 0 && cuts[i-1] == c {
				continue
			}
			hi := q0.r.hi
			for _, n := range cuts[i+1:] {
				if n > c {
					hi = n - 1
					break
				}
			}
			out = append(out, &dpat{k: cRange, r: rng{c, hi}, dom: q0.dom})
		}
		return out
	case cSlice:
		// Lengths from q0's shortest up to one past every head's longest
		// fixed or minimal length: longer slices all behave alike.
		lo, m := len(q0.pre)+len(q0.suf), len(q0.pre)+len(q0.suf)
		for _, h := range heads {
			m = max(m, len(h.pre)+len(h.suf))
		}
		if !q0.rest {
			return []*dpat{{k: cSlice, pre: wilds(lo)}}
		}
		var out []*dpat
		for l := lo; l <= m+1; l++ {
			out = append(out, &dpat{k: cSlice, pre: wilds(l)})
		}
		return out
	}
	abortExh()
	return nil
}
