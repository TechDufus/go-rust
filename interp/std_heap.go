package interp

import (
	"math/bits"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// HeapObj is a BinaryHeap. The sift algorithms mirror the standard library's
// so that the internal order (visible through iter, into_vec and Debug) is
// identical to rustc's.
type HeapObj struct {
	d     []Value
	dirty bool // root may have been modified through PeekMut
	et    *Ty
	// capHint is a with_capacity request beyond what is preallocated.
	capHint int
}

func (*HeapObj) TypeName() string { return "BinaryHeap" }

func heapOf(recv *Value) *HeapObj { return recv.R.(*HeapObj) }

// le reports a <= b under Ord.
func (h *HeapObj) le(in *Interp, a, b Value, pos syntax.Pos) bool { return in.keyCmp(a, b, pos) <= 0 }

func (h *HeapObj) siftUp(in *Interp, start, pos int, sp syntax.Pos) int {
	d := h.d
	elt := d[pos]
	for pos > start {
		parent := (pos - 1) / 2
		if h.le(in, elt, d[parent], sp) {
			break
		}
		d[pos] = d[parent]
		pos = parent
	}
	d[pos] = elt
	return pos
}

func (h *HeapObj) siftDownRange(in *Interp, pos, end int, sp syntax.Pos) {
	d := h.d
	elt := d[pos]
	child := 2*pos + 1
	for child <= max(end-2, 0) && end >= 2 {
		if h.le(in, d[child], d[child+1], sp) {
			child++
		}
		if in.keyCmp(elt, d[child], sp) >= 0 {
			d[pos] = elt
			return
		}
		d[pos] = d[child]
		pos = child
		child = 2*pos + 1
	}
	if child == end-1 && in.keyCmp(elt, d[child], sp) < 0 {
		d[pos] = d[child]
		pos = child
	}
	d[pos] = elt
}

func (h *HeapObj) siftDownToBottom(in *Interp, pos int, sp syntax.Pos) {
	d := h.d
	end := len(d)
	start := pos
	elt := d[pos]
	child := 2*pos + 1
	for child <= max(end-2, 0) && end >= 2 {
		if h.le(in, d[child], d[child+1], sp) {
			child++
		}
		d[pos] = d[child]
		pos = child
		child = 2*pos + 1
	}
	if child == end-1 {
		d[pos] = d[child]
		pos = child
	}
	d[pos] = elt
	h.siftUp(in, start, pos, sp)
}

func (h *HeapObj) rebuild(in *Interp, sp syntax.Pos) {
	for n := len(h.d) / 2; n > 0; {
		n--
		h.siftDownRange(in, n, len(h.d), sp)
	}
}

func (h *HeapObj) rebuildTail(in *Interp, start int, sp syntax.Pos) {
	n := len(h.d)
	if start == n {
		return
	}
	tail := n - start
	var better bool
	switch {
	case start < tail:
		better = true
	case n <= 2048:
		better = 2*n < tail*(bits.Len(uint(start))-1)
	default:
		better = 2*n < tail*11
	}
	if better {
		h.rebuild(in, sp)
		return
	}
	for i := start; i < n; i++ {
		h.siftUp(in, 0, i, sp)
	}
}

// fix restores the heap property after a PeekMut guard modified the root.
func (h *HeapObj) fix(in *Interp, sp syntax.Pos) {
	if h.dirty {
		h.dirty = false
		if len(h.d) > 1 {
			h.siftDownRange(in, 0, len(h.d), sp)
		}
	}
}

func (h *HeapObj) push(in *Interp, v Value, sp syntax.Pos) {
	h.fix(in, sp)
	h.d = append(h.d, h.fit(in, v))
	h.siftUp(in, 0, len(h.d)-1, sp)
}

func (h *HeapObj) pop(in *Interp, sp syntax.Pos) (Value, bool) {
	h.fix(in, sp)
	n := len(h.d)
	if n == 0 {
		return Value{}, false
	}
	item := h.d[n-1]
	h.d[n-1] = Value{}
	h.d = h.d[:n-1]
	if len(h.d) > 0 {
		item, h.d[0] = h.d[0], item
		h.siftDownToBottom(in, 0, sp)
	}
	return item, true
}

func (h *HeapObj) fit(in *Interp, v Value) Value {
	if !hasUntyped(v) {
		return v
	}
	if h.et.known() {
		return in.coerce(v, h.et)
	}
	if len(h.d) > 0 {
		return coerceToSample(v, h.d[0])
	}
	return v
}

func (h *HeapObj) own(v Value) Value {
	if v.T != VRef {
		return v
	}
	if h.et.known() {
		if h.et.Def == refDef {
			return v
		}
		return copyVal(unwrapRefs(v))
	}
	if len(h.d) > 0 && h.d[0].T != VRef {
		return copyVal(unwrapRefs(v))
	}
	return v
}

func newHeap(want *Ty) *HeapObj {
	h := &HeapObj{}
	if want.known() && want.Def.Name == "BinaryHeap" {
		if t := want.arg(0); t.known() {
			h.et = t
		}
	}
	return h
}

// heapFrom builds a heap from the items of it (BinaryHeap::from(Vec)).
func (in *Interp) heapFrom(it Iter, want *Ty, pos syntax.Pos, own bool) *HeapObj {
	h := newHeap(want)
	for {
		v, ok := it.Next(in, nil)
		if !ok {
			break
		}
		if own {
			v = h.own(v)
		}
		h.d = append(h.d, h.fit(in, v))
	}
	h.rebuild(in, pos)
	return h
}

// ---------------------------------------------------------------------------
// Hooks

func (h *HeapObj) intoIter(in *Interp, mode iterMode, pos syntax.Pos) Iter {
	h.fix(in, pos)
	return newSliceIter(h.d, mode)
}

func (h *HeapObj) clone(in *Interp, pos syntax.Pos) Value {
	e := make([]Value, len(h.d))
	for i, x := range h.d {
		e[i] = in.cloneValue(x, pos)
	}
	return nativeV(&HeapObj{d: e, et: h.et})
}

func (h *HeapObj) valueTy(in *Interp) *Ty {
	et := h.et
	if !et.known() {
		et = inferTy
		if len(h.d) > 0 {
			et = in.valueTy(h.d[0])
		}
	}
	return defTy(nativeDefs["BinaryHeap"], et)
}

func (h *HeapObj) coerceElems(in *Interp, t *Ty) {
	if h.et.known() || !t.known() || t.Def.Name != "BinaryHeap" {
		return
	}
	if a := t.arg(0); a.known() {
		h.et = a
		for i := range h.d {
			h.d[i] = in.coerce(h.d[i], a)
		}
	}
}

func (h *HeapObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	h.fix(in, pos)
	in.debugSeq(sb, "[", "]", h.d, st, pos, false)
}

func (h *HeapObj) needsDrop(in *Interp, depth int) bool { return true }

func (h *HeapObj) drop(in *Interp) {
	d := h.d
	h.d = nil
	for _, x := range d {
		in.dropValue(x)
	}
}

// PeekMutObj is the guard returned by BinaryHeap::peek_mut.
type PeekMutObj struct{ h *HeapObj }

func (*PeekMutObj) TypeName() string { return "PeekMut" }

func (p *PeekMutObj) derefPlace() *Value {
	p.h.dirty = true
	return &p.h.d[0]
}

func init() {
	methods("BinaryHeap", map[string]NativeMethod{
		"len": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(len(heapOf(recv).d))
		},
		"is_empty": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(len(heapOf(recv).d) == 0)
		},
		"capacity": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := heapOf(recv)
			return usizeV(max(cap(h.d), h.capHint))
		},
		"reserve":       func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return unitV },
		"reserve_exact": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return unitV },
		"shrink_to_fit": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return unitV },
		"push": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			heapOf(recv).push(in, args[0], c.pos)
			return unitV
		},
		"pop": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return optV(heapOf(recv).pop(in, c.pos))
		},
		"peek": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := heapOf(recv)
			h.fix(in, c.pos)
			if len(h.d) == 0 {
				return noneV()
			}
			return someV(refV(&h.d[0], false))
		},
		"peek_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := heapOf(recv)
			h.fix(in, c.pos)
			if len(h.d) == 0 {
				return noneV()
			}
			return someV(nativeV(&PeekMutObj{h: h}))
		},
		"into_vec": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := heapOf(recv)
			h.fix(in, c.pos)
			return vecV(h.d)
		},
		"into_sorted_vec": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := heapOf(recv)
			h.fix(in, c.pos)
			for end := len(h.d); end > 1; {
				end--
				h.d[0], h.d[end] = h.d[end], h.d[0]
				h.siftDownRange(in, 0, end, c.pos)
			}
			return vecV(h.d)
		},
		"as_slice": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := heapOf(recv)
			h.fix(in, c.pos)
			return sliceV(h.d, false)
		},
		"iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := heapOf(recv)
			h.fix(in, c.pos)
			return iterV(newSliceIter(h.d, iterRef))
		},
		"into_iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := heapOf(recv)
			h.fix(in, c.pos)
			return iterV(newSliceIter(h.d, iterValue))
		},
		"drain": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := heapOf(recv)
			h.fix(in, c.pos)
			d := h.d
			h.d = nil
			return iterV(newSliceIter(d, iterValue))
		},
		"clear": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := heapOf(recv)
			d := h.d
			h.d, h.dirty = nil, false
			for _, x := range d {
				in.dropTemp(x)
			}
			return unitV
		},
		"extend": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := heapOf(recv)
			h.fix(in, c.pos)
			start := len(h.d)
			it := in.intoIter(args[0], c.pos)
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					break
				}
				h.d = append(h.d, h.fit(in, h.own(v)))
			}
			h.rebuildTail(in, start, c.pos)
			return unitV
		},
		"append": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := heapOf(recv)
			o := unwrapRefs(args[0]).R.(*HeapObj)
			h.fix(in, c.pos)
			o.fix(in, c.pos)
			if len(h.d) < len(o.d) {
				h.d, o.d = o.d, h.d
			}
			start := len(h.d)
			h.d = append(h.d, o.d...)
			o.d = nil
			h.rebuildTail(in, start, c.pos)
			return unitV
		},
		"retain": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			h := heapOf(recv)
			h.fix(in, c.pos)
			first := len(h.d)
			out := h.d[:0]
			for i := range h.d {
				if in.callValue(args[0], []Value{refV(&h.d[i], false)}, boolTy, c.pos).N != 0 {
					out = append(out, h.d[i])
				} else if i < first {
					first = i
				}
			}
			clear(h.d[len(out):])
			h.d = out
			h.rebuildTail(in, first, c.pos)
			return unitV
		},
	})
	methods("PeekMut", map[string]NativeMethod{})
	assocFns("PeekMut", map[string]NativeFn{
		"pop": func(in *Interp, args []Value, want *Ty) Value {
			p := unwrapRefs(args[0]).R.(*PeekMutObj)
			p.h.dirty = false
			v, _ := p.h.pop(in, syntax.Pos{})
			return v
		},
	})
	newFn := func(in *Interp, args []Value, want *Ty) Value { return nativeV(newHeap(want)) }
	from := func(in *Interp, args []Value, want *Ty) Value {
		return nativeV(in.heapFrom(in.intoIter(args[0], syntax.Pos{}), want, syntax.Pos{}, false))
	}
	assocFns("BinaryHeap", map[string]NativeFn{
		"new":     newFn,
		"default": newFn,
		"with_capacity": func(in *Interp, args []Value, want *Ty) Value {
			h := newHeap(want)
			n := args[0].Int()
			h.capHint = n
			h.d = make([]Value, 0, min(n, 1<<16))
			return nativeV(h)
		},
		"from":      from,
		"from_iter": from,
	})
	collectors["BinaryHeap"] = func(in *Interp, it Iter, t *Ty, pos syntax.Pos) Value {
		return nativeV(in.heapFrom(it, t, pos, false))
	}
}
