package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// DequeObj is a VecDeque or LinkedList: a slice with spare room at the front
// so that both ends are amortised O(1) and indexing stays O(1).
type DequeObj struct {
	name string
	buf  []Value
	head int
	et   *Ty
}

func (d *DequeObj) TypeName() string { return d.name }

func (d *DequeObj) elems() []Value { return d.buf[d.head:] }
func (d *DequeObj) length() int    { return len(d.buf) - d.head }

func (d *DequeObj) pushBack(v Value) { d.buf = append(d.buf, v) }

func (d *DequeObj) pushFront(v Value) {
	if d.head == 0 {
		n := len(d.buf)
		slack := max(n, 4)
		nb := make([]Value, slack+n, slack+n+n/2+4)
		copy(nb[slack:], d.buf)
		d.buf, d.head = nb, slack
	}
	d.head--
	d.buf[d.head] = v
}

func (d *DequeObj) popFront() (Value, bool) {
	if d.head == len(d.buf) {
		return Value{}, false
	}
	v := d.buf[d.head]
	d.buf[d.head] = Value{}
	d.head++
	if d.head == len(d.buf) {
		d.buf, d.head = d.buf[:0], 0
	} else if d.head >= 32 && d.head*2 >= len(d.buf) {
		n := copy(d.buf, d.buf[d.head:])
		clear(d.buf[n:])
		d.buf, d.head = d.buf[:n], 0
	}
	return v, true
}

func (d *DequeObj) popBack() (Value, bool) {
	if d.head == len(d.buf) {
		return Value{}, false
	}
	last := len(d.buf) - 1
	v := d.buf[last]
	d.buf[last] = Value{}
	d.buf = d.buf[:last]
	if d.head == len(d.buf) {
		d.buf, d.head = d.buf[:0], 0
	}
	return v, true
}

// setElems replaces the contents with e (which becomes owned by d).
func (d *DequeObj) setElems(e []Value) { d.buf, d.head = e, 0 }

func (d *DequeObj) fit(in *Interp, v Value) Value {
	if !hasUntyped(v) {
		return v
	}
	if d.et.known() {
		return in.coerce(v, d.et)
	}
	if e := d.elems(); len(e) > 0 {
		return coerceToSample(v, e[0])
	}
	return v
}

func (d *DequeObj) own(v Value) Value {
	if v.T != VRef {
		return v
	}
	if d.et.known() {
		if d.et.Def == refDef {
			return v
		}
		return copyVal(unwrapRefs(v))
	}
	if e := d.elems(); len(e) > 0 && e[0].T != VRef {
		return copyVal(unwrapRefs(v))
	}
	return v
}

func (d *DequeObj) setTy(want *Ty) {
	if want.known() && want.Def.Name == d.name {
		if t := want.arg(0); t.known() {
			d.et = t
		}
	}
}

func deq(recv *Value) *DequeObj { return recv.R.(*DequeObj) }

func newDeque(name string, want *Ty) *DequeObj {
	d := &DequeObj{name: name}
	d.setTy(want)
	return d
}

// ---------------------------------------------------------------------------
// Hooks

func (d *DequeObj) intoIter(in *Interp, mode iterMode, pos syntax.Pos) Iter {
	return newSliceIter(d.elems(), mode)
}

func (d *DequeObj) index(in *Interp, idx Value, pos syntax.Pos) *Value {
	i := unwrapRefs(idx).Int64()
	if i < 0 || i >= int64(d.length()) {
		in.panicf(pos, "Out of bounds access")
	}
	return &d.buf[d.head+int(i)]
}

func (d *DequeObj) clone(in *Interp, pos syntax.Pos) Value {
	src := d.elems()
	e := make([]Value, len(src))
	for i, x := range src {
		e[i] = in.cloneValue(x, pos)
	}
	return nativeV(&DequeObj{name: d.name, buf: e, et: d.et})
}

func (d *DequeObj) valueTy(in *Interp) *Ty {
	et := d.et
	if !et.known() {
		et = inferTy
		if e := d.elems(); len(e) > 0 {
			et = in.valueTy(e[0])
		}
	}
	return defTy(nativeDefs[d.name], et)
}

func (d *DequeObj) coerceElems(in *Interp, t *Ty) {
	if d.et.known() || !t.known() || t.Def.Name != d.name {
		return
	}
	d.setTy(t)
	if d.et.known() {
		e := d.elems()
		for i := range e {
			e[i] = in.coerce(e[i], d.et)
		}
	}
}

func (d *DequeObj) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	other = unwrapRefs(other)
	switch other.T {
	case VNative:
		if o, ok := other.R.(*DequeObj); ok && o.name == d.name {
			return in.seqEq(d.elems(), o.elems(), pos), true
		}
	case VVec, VArray, VSlice:
		return in.seqEq(d.elems(), other.List().E, pos), true
	}
	return false, true
}

func (d *DequeObj) cmp(in *Interp, other Value, pos syntax.Pos) (int, bool) {
	other = unwrapRefs(other)
	if o, ok := other.R.(*DequeObj); ok && other.T == VNative {
		return in.seqCmp(d.elems(), o.elems(), pos)
	}
	fail(pos, "cannot compare `%s` with `%s`", d.name, in.typeName(other))
	return 0, false
}

func (d *DequeObj) hashKey(in *Interp, sb *strings.Builder) {
	sb.WriteString(d.name)
	sb.WriteByte('[')
	for _, e := range d.elems() {
		in.writeKey(sb, e)
		sb.WriteByte(',')
	}
	sb.WriteByte(']')
}

func (d *DequeObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	in.debugSeq(sb, "[", "]", d.elems(), st, pos, false)
}

func (d *DequeObj) needsDrop(in *Interp, depth int) bool { return true }

func (d *DequeObj) drop(in *Interp) {
	e := d.elems()
	d.buf, d.head = nil, 0
	for _, x := range e {
		in.dropValue(x)
	}
}

// ---------------------------------------------------------------------------
// Methods

func dequeMethods() map[string]NativeMethod {
	swapCheck := func(in *Interp, i, n int, name string, pos syntax.Pos) {
		if i >= n {
			in.panicf(pos, "assertion failed: %s < self.len()", name)
		}
	}
	rotateLeft := func(e []Value, k int) {
		tmp := append([]Value(nil), e[:k]...)
		copy(e, e[k:])
		copy(e[len(e)-k:], tmp)
	}
	return map[string]NativeMethod{
		"len": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(deq(recv).length())
		},
		"is_empty": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(deq(recv).length() == 0)
		},
		"capacity": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(max(cap(deq(recv).buf)-deq(recv).head, deq(recv).length()))
		},
		"reserve":       func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return unitV },
		"reserve_exact": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return unitV },
		"shrink_to_fit": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return unitV },
		"shrink_to":     func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return unitV },
		"push_back": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			d.pushBack(d.fit(in, args[0]))
			return unitV
		},
		"push_front": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			d.pushFront(d.fit(in, args[0]))
			return unitV
		},
		"pop_back": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return optV(deq(recv).popBack())
		},
		"pop_front": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return optV(deq(recv).popFront())
		},
		"front": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			if len(e) == 0 {
				return noneV()
			}
			return someV(refV(&e[0], false))
		},
		"back": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			if len(e) == 0 {
				return noneV()
			}
			return someV(refV(&e[len(e)-1], false))
		},
		"front_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			if len(e) == 0 {
				return noneV()
			}
			return someV(refV(&e[0], true))
		},
		"back_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			if len(e) == 0 {
				return noneV()
			}
			return someV(refV(&e[len(e)-1], true))
		},
		"get": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			i := unwrapRefs(args[0]).Int64()
			if i < 0 || i >= int64(len(e)) {
				return noneV()
			}
			return someV(refV(&e[i], false))
		},
		"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			i := unwrapRefs(args[0]).Int64()
			if i < 0 || i >= int64(len(e)) {
				return noneV()
			}
			return someV(refV(&e[i], true))
		},
		"iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(newSliceIter(deq(recv).elems(), iterRef))
		},
		"iter_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(newSliceIter(deq(recv).elems(), iterMut))
		},
		"into_iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(newSliceIter(deq(recv).elems(), iterValue))
		},
		"contains": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			for _, e := range deq(recv).elems() {
				if in.valEq(e, args[0], c.pos) {
					return boolV(true)
				}
			}
			return boolV(false)
		},
		"clear": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			e := d.elems()
			d.buf, d.head = nil, 0
			for _, x := range e {
				in.dropTemp(x)
			}
			return unitV
		},
		"extend": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			it := in.intoIter(args[0], c.pos)
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return unitV
				}
				d.pushBack(d.fit(in, d.own(v)))
			}
		},
		"append": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			o := unwrapRefs(args[0]).R.(*DequeObj)
			d.buf = append(d.buf, o.elems()...)
			o.buf, o.head = nil, 0
			return unitV
		},
		"drain": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			e := d.elems()
			lo, hi := 0, len(e)
			if len(args) > 0 {
				lo, hi = in.rangeBounds(args[0], len(e), c.pos)
				in.checkSliceRange(lo, hi, len(e), c.pos)
			}
			out := append([]Value(nil), e[lo:hi]...)
			rest := append(e[:lo:lo], e[hi:]...)
			d.setElems(rest)
			return iterV(newSliceIter(out, iterValue))
		},
		"range": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			lo, hi := in.rangeBounds(args[0], len(e), c.pos)
			in.checkSliceRange(lo, hi, len(e), c.pos)
			return iterV(newSliceIter(e[lo:hi:hi], iterRef))
		},
		"range_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			lo, hi := in.rangeBounds(args[0], len(e), c.pos)
			in.checkSliceRange(lo, hi, len(e), c.pos)
			return iterV(newSliceIter(e[lo:hi:hi], iterMut))
		},
		"make_contiguous": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			return sliceV(e[:len(e):len(e)], true)
		},
		"as_slices": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			return tupleV(sliceV(e[:len(e):len(e)], false), sliceV(nil, false))
		},
		"as_mut_slices": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			return tupleV(sliceV(e[:len(e):len(e)], true), sliceV(nil, true))
		},
		"rotate_left": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			k := unwrapRefs(args[0]).Int()
			if k > len(e) {
				in.panicf(c.pos, "assertion failed: n <= self.len()")
			}
			rotateLeft(e, k)
			return unitV
		},
		"rotate_right": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			k := unwrapRefs(args[0]).Int()
			if k > len(e) {
				in.panicf(c.pos, "assertion failed: n <= self.len()")
			}
			rotateLeft(e, len(e)-k)
			return unitV
		},
		"swap": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			i, j := unwrapRefs(args[0]).Int(), unwrapRefs(args[1]).Int()
			swapCheck(in, i, len(e), "i", c.pos)
			swapCheck(in, j, len(e), "j", c.pos)
			e[i], e[j] = e[j], e[i]
			return unitV
		},
		"insert": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			i := unwrapRefs(args[0]).Int()
			if i > d.length() {
				in.panicf(c.pos, "index out of bounds")
			}
			d.buf = append(d.buf, Value{})
			e := d.elems()
			copy(e[i+1:], e[i:])
			e[i] = d.fit(in, args[1])
			return unitV
		},
		"remove": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			e := d.elems()
			i := unwrapRefs(args[0]).Int64()
			if i < 0 || i >= int64(len(e)) {
				return noneV()
			}
			v := e[i]
			copy(e[i:], e[i+1:])
			e[len(e)-1] = Value{}
			d.buf = d.buf[:len(d.buf)-1]
			return someV(v)
		},
		"swap_remove_back": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			e := d.elems()
			i := unwrapRefs(args[0]).Int64()
			if i < 0 || i >= int64(len(e)) {
				return noneV()
			}
			v := e[i]
			e[i] = e[len(e)-1]
			d.popBack()
			return someV(v)
		},
		"swap_remove_front": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			e := d.elems()
			i := unwrapRefs(args[0]).Int64()
			if i < 0 || i >= int64(len(e)) {
				return noneV()
			}
			v := e[i]
			e[i] = e[0]
			d.popFront()
			return someV(v)
		},
		"truncate": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			n := unwrapRefs(args[0]).Int()
			if n < d.length() {
				for _, x := range d.buf[d.head+n:] {
					in.dropTemp(x)
				}
				clear(d.buf[d.head+n:])
				d.buf = d.buf[:d.head+n]
			}
			return unitV
		},
		"retain": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return dequeRetain(in, recv, args, c, false)
		},
		"retain_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return dequeRetain(in, recv, args, c, true)
		},
		"split_off": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			at := unwrapRefs(args[0]).Int()
			if at > d.length() {
				in.panicf(c.pos, "`at` out of bounds")
			}
			e := d.elems()
			out := append([]Value(nil), e[at:]...)
			clear(e[at:])
			d.buf = d.buf[:d.head+at]
			return nativeV(&DequeObj{name: d.name, buf: out, et: d.et})
		},
		"resize": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			n := unwrapRefs(args[0]).Int()
			if n <= d.length() {
				d.buf = d.buf[:d.head+n]
				return unitV
			}
			for d.length() < n {
				d.pushBack(in.cloneValue(d.fit(in, args[1]), c.pos))
			}
			return unitV
		},
		"resize_with": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := deq(recv)
			n := unwrapRefs(args[0]).Int()
			if n <= d.length() {
				d.buf = d.buf[:d.head+n]
				return unitV
			}
			for d.length() < n {
				d.pushBack(d.fit(in, in.callValue(args[1], nil, nil, c.pos)))
			}
			return unitV
		},
		"binary_search": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := deq(recv).elems()
			lo, hi := 0, len(e)
			for lo < hi {
				mid := lo + (hi-lo)/2
				switch r := in.keyCmp(e[mid], args[0], c.pos); {
				case r == 0:
					return okV(usizeV(mid))
				case r < 0:
					lo = mid + 1
				default:
					hi = mid
				}
			}
			return errV2(usizeV(lo))
		},
	}
}

func dequeRetain(in *Interp, recv *Value, args []Value, c *callCtx, mut bool) Value {
	d := deq(recv)
	e := d.elems()
	out := e[:0]
	for i := range e {
		if in.callValue(args[0], []Value{refV(&e[i], mut)}, boolTy, c.pos).N != 0 {
			out = append(out, e[i])
		}
	}
	clear(e[len(out):])
	d.buf = d.buf[:d.head+len(out)]
	return unitV
}

func init() {
	dm := dequeMethods()
	methods("VecDeque", dm)
	linked := map[string]NativeMethod{}
	for _, n := range []string{"len", "is_empty", "push_back", "push_front", "pop_back", "pop_front", "front", "back",
		"front_mut", "back_mut", "iter", "iter_mut", "into_iter", "contains", "clear", "extend", "append", "split_off"} {
		linked[n] = dm[n]
	}
	methods("LinkedList", linked)
	for _, name := range []string{"VecDeque", "LinkedList"} {
		name := name
		from := func(in *Interp, args []Value, want *Ty) Value {
			d := newDeque(name, want)
			it := in.intoIter(args[0], syntax.Pos{})
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return nativeV(d)
				}
				d.pushBack(d.fit(in, v))
			}
		}
		newFn := func(in *Interp, args []Value, want *Ty) Value { return nativeV(newDeque(name, want)) }
		assocFns(name, map[string]NativeFn{
			"new":           newFn,
			"default":       newFn,
			"with_capacity": newFn,
			"from":          from,
			"from_iter":     from,
		})
		collectors[name] = func(in *Interp, it Iter, t *Ty, pos syntax.Pos) Value {
			return from(in, []Value{iterV(it)}, t)
		}
	}
}
