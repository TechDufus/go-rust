package interp

import (
	"sort"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Storage engines shared by HashMap/HashSet (insertion ordered hash table) and
// BTreeMap/BTreeSet (chunked sorted list: O(log n) lookups, cheap inserts).

// kvEnt is one map entry (sets store unitV as the value). Entries are heap
// allocated so references to keys and values stay valid while the collection
// grows.
type kvEnt struct {
	k, v Value
	hk   string // hash table: canonical key
	pos  int    // hash table: index in ents
}

// entSrc is a double-ended cursor over entries.
type entSrc interface {
	next() *kvEnt
	nextBack() *kvEnt
	rem() int
	dup() entSrc
}

type kvStore interface {
	find(in *Interp, k Value, pos syntax.Pos) *kvEnt
	// put inserts or replaces the value of an existing key (the old key is
	// kept, like Rust).
	put(in *Interp, k, v Value, pos syntax.Pos) (old Value, had bool)
	insertNew(in *Interp, k, v Value, pos syntax.Pos) *kvEnt
	remove(in *Interp, k Value, pos syntax.Pos) *kvEnt
	removeEnt(in *Interp, e *kvEnt, pos syntax.Pos)
	// adopt appends an entry known to be absent; for ordered stores it must
	// be greater than every present key.
	adopt(e *kvEnt)
	size() int
	reset()
	src() entSrc
	take() []*kvEnt
	ordered() bool
	fresh() kvStore
	first() *kvEnt
}

// ---------------------------------------------------------------------------
// Comparison

// keyCmp is Ord::cmp with fast paths for common key shapes.
func (in *Interp) keyCmp(a, b Value, pos syntax.Pos) int {
	for a.T == VRef {
		a = *a.Ref()
	}
	for b.T == VRef {
		b = *b.Ref()
	}
	switch a.T {
	case VInt:
		if b.T == VInt && a.R == nil && b.R == nil {
			if IntKind(a.K).Signed() && IntKind(b.K).Signed() {
				x, y := int64(a.N), int64(b.N)
				switch {
				case x < y:
					return -1
				case x > y:
					return 1
				}
				return 0
			}
			return cmpU64(a.N, b.N)
		}
	case VStr, VString:
		if b.T == VStr || b.T == VString {
			return strings.Compare(a.Str(), b.Str())
		}
	case VChar, VBool:
		if b.T == a.T {
			return cmpU64(a.N, b.N)
		}
	case VTuple:
		if b.T == VTuple {
			x, y := a.List().E, b.List().E
			for i := 0; i < len(x) && i < len(y); i++ {
				if c := in.keyCmp(x[i], y[i], pos); c != 0 {
					return c
				}
			}
			return cmpInt(len(x), len(y))
		}
	case VStruct:
		if b.T == VStruct {
			sa, sb := a.Struct(), b.Struct()
			if sa.Def == sb.Def && sa.Def.Name == "Reverse" && sa.Def.Mod != nil && sa.Def.Mod.Crate == in.g.std {
				return in.keyCmp(sb.F[0], sa.F[0], pos)
			}
		}
	}
	return in.totalCmp(a, b, pos)
}

// ---------------------------------------------------------------------------
// Entry sources

// sliceSrc iterates a slice of entries, skipping removed (nil) ones.
type sliceSrc struct {
	ents []*kvEnt
	i, j int
	n    int
}

func newSliceSrc(ents []*kvEnt, n int) *sliceSrc {
	return &sliceSrc{ents: ents, j: len(ents), n: n}
}

func (s *sliceSrc) next() *kvEnt {
	for s.n > 0 && s.i < s.j {
		e := s.ents[s.i]
		s.i++
		if e != nil {
			s.n--
			return e
		}
	}
	return nil
}

func (s *sliceSrc) nextBack() *kvEnt {
	for s.n > 0 && s.i < s.j {
		s.j--
		if e := s.ents[s.j]; e != nil {
			s.n--
			return e
		}
	}
	return nil
}

func (s *sliceSrc) rem() int    { return s.n }
func (s *sliceSrc) dup() entSrc { c := *s; return &c }

// entsOf lists the entries of a source without consuming it.
func entsOf(s entSrc) []*kvEnt {
	s = s.dup()
	out := make([]*kvEnt, 0, s.rem())
	for e := s.next(); e != nil; e = s.next() {
		out = append(out, e)
	}
	return out
}

const (
	kindPair = iota
	kindKey
	kindVal
)

func kvItem(kind int, mode iterMode) func(e *kvEnt) Value {
	switch kind {
	case kindKey:
		if mode == iterValue {
			return func(e *kvEnt) Value { return e.k }
		}
		return func(e *kvEnt) Value { return refV(&e.k, false) }
	case kindVal:
		switch mode {
		case iterValue:
			return func(e *kvEnt) Value { return e.v }
		case iterRef:
			return func(e *kvEnt) Value { return refV(&e.v, false) }
		}
		return func(e *kvEnt) Value { return refV(&e.v, true) }
	}
	switch mode {
	case iterValue:
		return func(e *kvEnt) Value { return tupleV(e.k, e.v) }
	case iterRef:
		return func(e *kvEnt) Value { return tupleV(refV(&e.k, false), refV(&e.v, false)) }
	}
	return func(e *kvEnt) Value { return tupleV(refV(&e.k, false), refV(&e.v, true)) }
}

// kvIter adapts an entry source to a runtime iterator.
type kvIter struct {
	s entSrc
	f func(e *kvEnt) Value
}

func (k *kvIter) Next(in *Interp, want *Ty) (Value, bool) {
	e := k.s.next()
	if e == nil {
		return Value{}, false
	}
	return k.f(e), true
}

func (k *kvIter) NextBack(in *Interp, want *Ty) (Value, bool) {
	e := k.s.nextBack()
	if e == nil {
		return Value{}, false
	}
	return k.f(e), true
}

func (k *kvIter) Len() int      { return k.s.rem() }
func (k *kvIter) cloneIt() Iter { return &kvIter{s: k.s.dup(), f: k.f} }

// ---------------------------------------------------------------------------
// Hash table

type hashStore struct {
	idx  map[string]*kvEnt
	ents []*kvEnt
	dead int
}

func newHashStore() *hashStore { return &hashStore{idx: map[string]*kvEnt{}} }

func (h *hashStore) find(in *Interp, k Value, pos syntax.Pos) *kvEnt {
	return h.idx[in.hashKey(k)]
}

func (h *hashStore) insertNew(in *Interp, k, v Value, pos syntax.Pos) *kvEnt {
	e := &kvEnt{k: k, v: v, hk: in.hashKey(k)}
	h.adopt(e)
	return e
}

func (h *hashStore) put(in *Interp, k, v Value, pos syntax.Pos) (Value, bool) {
	hk := in.hashKey(k)
	if e := h.idx[hk]; e != nil {
		old := e.v
		e.v = v
		return old, true
	}
	h.adopt(&kvEnt{k: k, v: v, hk: hk})
	return Value{}, false
}

func (h *hashStore) adopt(e *kvEnt) {
	e.pos = len(h.ents)
	h.idx[e.hk] = e
	h.ents = append(h.ents, e)
}

func (h *hashStore) remove(in *Interp, k Value, pos syntax.Pos) *kvEnt {
	e := h.idx[in.hashKey(k)]
	if e != nil {
		h.removeEnt(in, e, pos)
	}
	return e
}

func (h *hashStore) removeEnt(in *Interp, e *kvEnt, pos syntax.Pos) {
	delete(h.idx, e.hk)
	h.ents[e.pos] = nil
	h.dead++
	if h.dead > 32 && h.dead > len(h.ents)/2 {
		live := make([]*kvEnt, 0, len(h.idx))
		for _, x := range h.ents {
			if x != nil {
				x.pos = len(live)
				live = append(live, x)
			}
		}
		h.ents, h.dead = live, 0
	}
}

func (h *hashStore) size() int { return len(h.idx) }

func (h *hashStore) reset() {
	h.idx = map[string]*kvEnt{}
	h.ents, h.dead = nil, 0
}

func (h *hashStore) src() entSrc { return newSliceSrc(h.ents, len(h.idx)) }

func (h *hashStore) take() []*kvEnt {
	out := make([]*kvEnt, 0, len(h.idx))
	for _, e := range h.ents {
		if e != nil {
			out = append(out, e)
		}
	}
	h.reset()
	return out
}

func (h *hashStore) ordered() bool  { return false }
func (h *hashStore) fresh() kvStore { return newHashStore() }

func (h *hashStore) first() *kvEnt {
	for _, e := range h.ents {
		if e != nil {
			return e
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Sorted store

const blockMax = 256

type treeStore struct {
	blocks [][]*kvEnt
	n      int
}

// bound returns the position of the first entry whose key is >= k (or > k
// when strict), as (block, index); (len(blocks), 0) when none. found reports
// an exact match (only meaningful when !strict).
func (t *treeStore) bound(in *Interp, k Value, pos syntax.Pos, strict bool) (bi, ei int, found bool) {
	nb := len(t.blocks)
	lim := 0
	if strict {
		lim = 1
	}
	bi = sort.Search(nb, func(i int) bool {
		b := t.blocks[i]
		return in.keyCmp(b[len(b)-1].k, k, pos) >= lim
	})
	if bi == nb {
		return nb, 0, false
	}
	b := t.blocks[bi]
	c := 0
	ei = sort.Search(len(b), func(i int) bool {
		c = in.keyCmp(b[i].k, k, pos)
		return c >= lim
	})
	if !strict {
		found = in.keyCmp(b[ei].k, k, pos) == 0
	}
	return bi, ei, found
}

func (t *treeStore) find(in *Interp, k Value, pos syntax.Pos) *kvEnt {
	bi, ei, found := t.bound(in, k, pos, false)
	if !found {
		return nil
	}
	return t.blocks[bi][ei]
}

func (t *treeStore) insertAt(bi, ei int, e *kvEnt) {
	if len(t.blocks) == 0 {
		t.blocks = append(t.blocks, nil)
		bi, ei = 0, 0
	} else if bi == len(t.blocks) {
		bi = bi - 1
		ei = len(t.blocks[bi])
	}
	b := t.blocks[bi]
	b = append(b, nil)
	copy(b[ei+1:], b[ei:])
	b[ei] = e
	t.n++
	if len(b) > blockMax {
		half := len(b) / 2
		hi := append(make([]*kvEnt, 0, blockMax), b[half:]...)
		for i := half; i < len(b); i++ {
			b[i] = nil
		}
		t.blocks[bi] = b[:half]
		t.blocks = append(t.blocks, nil)
		copy(t.blocks[bi+2:], t.blocks[bi+1:])
		t.blocks[bi+1] = hi
		return
	}
	t.blocks[bi] = b
}

func (t *treeStore) insertNew(in *Interp, k, v Value, pos syntax.Pos) *kvEnt {
	bi, ei, _ := t.bound(in, k, pos, false)
	e := &kvEnt{k: k, v: v}
	t.insertAt(bi, ei, e)
	return e
}

func (t *treeStore) put(in *Interp, k, v Value, pos syntax.Pos) (Value, bool) {
	bi, ei, found := t.bound(in, k, pos, false)
	if found {
		e := t.blocks[bi][ei]
		old := e.v
		e.v = v
		return old, true
	}
	t.insertAt(bi, ei, &kvEnt{k: k, v: v})
	return Value{}, false
}

func (t *treeStore) removeAt(bi, ei int) *kvEnt {
	b := t.blocks[bi]
	e := b[ei]
	copy(b[ei:], b[ei+1:])
	b[len(b)-1] = nil
	b = b[:len(b)-1]
	t.n--
	if len(b) == 0 {
		copy(t.blocks[bi:], t.blocks[bi+1:])
		t.blocks[len(t.blocks)-1] = nil
		t.blocks = t.blocks[:len(t.blocks)-1]
	} else {
		t.blocks[bi] = b
	}
	return e
}

func (t *treeStore) remove(in *Interp, k Value, pos syntax.Pos) *kvEnt {
	bi, ei, found := t.bound(in, k, pos, false)
	if !found {
		return nil
	}
	return t.removeAt(bi, ei)
}

func (t *treeStore) removeEnt(in *Interp, e *kvEnt, pos syntax.Pos) {
	t.remove(in, e.k, pos)
}

func (t *treeStore) adopt(e *kvEnt) {
	t.insertAt(len(t.blocks), 0, e)
}

func (t *treeStore) size() int { return t.n }

func (t *treeStore) reset() { t.blocks, t.n = nil, 0 }

func (t *treeStore) ordered() bool  { return true }
func (t *treeStore) fresh() kvStore { return &treeStore{} }

func (t *treeStore) first() *kvEnt {
	if t.n == 0 {
		return nil
	}
	return t.blocks[0][0]
}

func (t *treeStore) last() *kvEnt {
	if t.n == 0 {
		return nil
	}
	b := t.blocks[len(t.blocks)-1]
	return b[len(b)-1]
}

func (t *treeStore) popFirst() *kvEnt {
	if t.n == 0 {
		return nil
	}
	return t.removeAt(0, 0)
}

func (t *treeStore) popLast() *kvEnt {
	if t.n == 0 {
		return nil
	}
	bi := len(t.blocks) - 1
	return t.removeAt(bi, len(t.blocks[bi])-1)
}

func (t *treeStore) take() []*kvEnt {
	out := make([]*kvEnt, 0, t.n)
	for _, b := range t.blocks {
		out = append(out, b...)
	}
	t.reset()
	return out
}

// treeSrc walks a span of the sorted list.
type treeSrc struct {
	blocks         [][]*kvEnt
	fb, fe, bb, be int
	n              int
}

func (t *treeStore) src() entSrc {
	if t.n == 0 {
		return &treeSrc{}
	}
	nb := len(t.blocks)
	return &treeSrc{blocks: t.blocks, bb: nb - 1, be: len(t.blocks[nb-1]) - 1, n: t.n}
}

func (s *treeSrc) next() *kvEnt {
	if s.n == 0 {
		return nil
	}
	e := s.blocks[s.fb][s.fe]
	s.fe++
	if s.fe == len(s.blocks[s.fb]) {
		s.fb++
		s.fe = 0
	}
	s.n--
	return e
}

func (s *treeSrc) nextBack() *kvEnt {
	if s.n == 0 {
		return nil
	}
	e := s.blocks[s.bb][s.be]
	if s.be > 0 {
		s.be--
	} else {
		s.bb--
		if s.bb >= 0 {
			s.be = len(s.blocks[s.bb]) - 1
		}
	}
	s.n--
	return e
}

func (s *treeSrc) rem() int    { return s.n }
func (s *treeSrc) dup() entSrc { c := *s; return &c }

func (t *treeStore) ordinal(bi, ei int) int {
	if bi >= len(t.blocks) {
		return t.n
	}
	n := ei
	for i := range bi {
		n += len(t.blocks[i])
	}
	return n
}

type boundKind uint8

const (
	unbounded boundKind = iota
	included
	excluded
)

type rangeBound struct {
	k    Value
	kind boundKind
}

// span returns a cursor over the entries between lo and hi.
func (t *treeStore) span(in *Interp, lo, hi rangeBound, pos syntax.Pos) entSrc {
	if lo.kind != unbounded && hi.kind != unbounded {
		c := in.keyCmp(lo.k, hi.k, pos)
		if c > 0 {
			in.panicf(pos, "range start is greater than range end in BTreeMap")
		}
		if c == 0 && lo.kind == excluded && hi.kind == excluded {
			in.panicf(pos, "range start and end are equal and excluded in BTreeMap")
		}
	}
	if t.n == 0 {
		return &treeSrc{}
	}
	nb := len(t.blocks)
	sb, se := 0, 0
	switch lo.kind {
	case included:
		sb, se, _ = t.bound(in, lo.k, pos, false)
	case excluded:
		sb, se, _ = t.bound(in, lo.k, pos, true)
	}
	eb, ee := nb, 0
	switch hi.kind {
	case included:
		eb, ee, _ = t.bound(in, hi.k, pos, true)
	case excluded:
		eb, ee, _ = t.bound(in, hi.k, pos, false)
	}
	n := t.ordinal(eb, ee) - t.ordinal(sb, se)
	if n <= 0 {
		return &treeSrc{}
	}
	bb, be := eb, ee-1
	if ee == 0 {
		bb = eb - 1
		be = len(t.blocks[bb]) - 1
	}
	return &treeSrc{blocks: t.blocks, fb: sb, fe: se, bb: bb, be: be, n: n}
}

// fromSorted builds a store from entries already in key order.
func (t *treeStore) fromSorted(ents []*kvEnt) {
	t.reset()
	const fill = blockMax / 2
	for i := 0; i < len(ents); i += fill {
		j := i + fill
		if j > len(ents) {
			j = len(ents)
		}
		t.blocks = append(t.blocks, append(make([]*kvEnt, 0, blockMax), ents[i:j]...))
	}
	t.n = len(ents)
}
