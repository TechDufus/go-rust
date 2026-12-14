package interp

import (
	"math"
	"sort"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// ---------------------------------------------------------------------------
// Indexing

func (in *Interp) evalIndex(e *syntax.IndexExpr, fr *Frame) Value {
	if _, ok := e.Index.(*syntax.RangeExpr); ok {
		v := in.sliceIndex(e, fr, false)
		if v.T == VRef {
			return *v.Ref()
		}
		return v
	}
	p := in.indexPlace(e, fr)
	if in.ctl != ctlNone {
		return unitV
	}
	return copyVal(*p)
}

// indexPlace evaluates base[idx] as a place.
func (in *Interp) indexPlace(e *syntax.IndexExpr, fr *Frame) *Value {
	base := in.evalPlace(e.X, fr)
	if in.ctl != ctlNone {
		return new(Value)
	}
	saved := in.mutPlace
	savedTrack := in.trackPlaceLoc
	in.mutPlace = false
	in.trackPlaceLoc = false
	idx := in.eval(e.Index, fr, usizeTy)
	in.mutPlace = saved
	in.trackPlaceLoc = savedTrack
	if in.ctl != ctlNone {
		return new(Value)
	}
	return in.indexAt(base, idx, e.Pos)
}

func (in *Interp) indexAt(base *Value, idx Value, pos syntax.Pos) *Value {
	p := base
	for {
		switch p.T {
		case VVec, VArray, VSlice:
			l := p.List()
			if isRangeValue(deref(idx)) {
				lo, hi := in.rangeBounds(idx, len(l.E), pos)
				in.checkSliceRange(lo, hi, len(l.E), pos)
				cell := new(Value)
				*cell = sliceV(l.E[lo:hi:hi], true)
				sub := cell.List()
				sub.Base, sub.Off = l.root()
				sub.Off += lo
				return cell
			}
			i := deref(idx)
			if i.T != VInt {
				if r, ok := in.userIndexAt(p, i, pos); ok {
					return r
				}
				fail(pos, "the type `[T]` cannot be indexed by `%s`", in.typeName(i))
			}
			n := i.Int64()
			if n < 0 || n >= int64(len(l.E)) || (i.R != nil) {
				in.panicf(pos, "index out of bounds: the len is %d but the index is %s", len(l.E), in.displayString(i))
			}
			if in.trackPlaceLoc {
				in.recordIndexLoc(l, &l.E[n], int(n))
			}
			return &l.E[n]
		case VStr, VString:
			if isRangeValue(deref(idx)) {
				s := p.Str()
				lo, hi := in.rangeBounds(idx, len(s), pos)
				in.checkStrRange(s, lo, hi, pos)
				cell := new(Value)
				*cell = strV(s[lo:hi])
				return cell
			}
			if r, ok := in.userIndexAt(p, deref(idx), pos); ok {
				return r
			}
			fail(pos, "the type `str` cannot be indexed by `%s`", in.typeName(idx))
		case VRef, VBox:
			p = in.derefPlace(*p, pos)
		case VNative:
			if ix, ok := p.R.(indexer); ok {
				return ix.index(in, idx, pos)
			}
			if d, ok := p.R.(derefer); ok {
				p = d.derefPlace()
				continue
			}
			fail(pos, "cannot index into a value of type `%s`", in.typeName(*p))
		case VStruct, VEnum:
			def := typeDefOf(*p)
			// Several impls (`Index<usize>` and `Index<&str>`): pick by the index.
			if m := in.findTraitMethod(*p, "IndexMut", "index_mut", &idx); m != nil && (in.mutPlace || in.userTraitMethod(def, "Index", "index") == nil) {
				r := in.invokeMethod(m, refV(p, true), []Value{idx}, nil, pos)
				return in.derefPlace(r, pos)
			}
			if m := in.findTraitMethod(*p, "Index", "index", &idx); m != nil {
				r := in.invokeMethod(m, refV(p, false), []Value{idx}, nil, pos)
				return in.derefPlace(r, pos)
			}
			if q := in.userDeref(p, pos); q != nil {
				p = q
				continue
			}
			fail(pos, "cannot index into a value of type `%s`", def.Name)
		default:
			fail(pos, "cannot index into a value of type `%s`", in.typeName(*p))
		}
	}
}

// userIndexAt indexes a slice or str by a user type through a user `impl
// Index<Idx> for [T]` / `for str` (IndexMut in a mutable place).
func (in *Interp) userIndexAt(p *Value, idx Value, pos syntax.Pos) (*Value, bool) {
	if idx.T != VStruct && idx.T != VEnum {
		return nil, false
	}
	// Several impls on [T] (aho-corasick's `Index<PatternID>` and
	// `Index<SmallIndex>`): pick by the index's type.
	if in.mutPlace {
		if m := in.findTraitMethod(*p, "IndexMut", "index_mut", &idx); m != nil && in.rhsMatches(m.impl, idx) {
			return in.derefPlace(in.invokeMethod(m, refV(p, true), []Value{idx}, nil, pos), pos), true
		}
		if m := in.tryLookupMethod(refV(p, true), "index_mut"); m != nil && m.native == nil {
			return in.derefPlace(in.invokeMethod(m, refV(p, true), []Value{idx}, nil, pos), pos), true
		}
	}
	if m := in.findTraitMethod(*p, "Index", "index", &idx); m != nil && in.rhsMatches(m.impl, idx) {
		return in.derefPlace(in.invokeMethod(m, refV(p, false), []Value{idx}, nil, pos), pos), true
	}
	if m := in.tryLookupMethod(refV(p, false), "index"); m != nil && m.native == nil {
		return in.derefPlace(in.invokeMethod(m, refV(p, false), []Value{idx}, nil, pos), pos), true
	}
	return nil, false
}

type indexer interface {
	index(in *Interp, idx Value, pos syntax.Pos) *Value
}

func (in *Interp) checkSliceRange(lo, hi, n int, pos syntax.Pos) {
	if lo > hi {
		in.panicf(pos, "slice index starts at %d but ends at %d", lo, hi)
	}
	if hi > n {
		in.panicf(pos, "range end index %d out of range for slice of length %d", hi, n)
	}
	if lo < 0 {
		in.panicf(pos, "range start index %d out of range for slice of length %d", lo, n)
	}
}

func (in *Interp) checkStrRange(s string, lo, hi int, pos syntax.Pos) {
	if lo > hi || hi > len(s) || lo < 0 {
		in.panicf(pos, "byte index %d is out of bounds of `%s`", hi, s)
	}
	if !isCharBoundary(s, lo) || !isCharBoundary(s, hi) {
		bad := lo
		if isCharBoundary(s, lo) {
			bad = hi
		}
		in.panicf(pos, "byte index %d is not a char boundary", bad)
	}
}

func isCharBoundary(s string, i int) bool {
	if i == 0 || i == len(s) {
		return true
	}
	if i < 0 || i > len(s) {
		return false
	}
	return s[i]&0xC0 != 0x80
}

// sliceIndex evaluates &base[range] / &mut base[range].
func (in *Interp) sliceIndex(e *syntax.IndexExpr, fr *Frame, mut bool) Value {
	base := in.evalPlace(e.X, fr)
	if in.ctl != ctlNone {
		return unitV
	}
	r := in.eval(e.Index, fr, defTy(rangeDefs["Range"], usizeTy))
	if in.ctl != ctlNone {
		return unitV
	}
	if mut {
		// `&mut s[a..b]` of a String: a `&mut str` view sharing its bytes.
		if sp := in.autoderefPlace(base, e.Pos); sp.T == VString {
			sb := sp.StrBuf()
			lo, hi := strRange(in, string(sb.B), r, e.Pos)
			return Value{T: VString, R: &StrBuf{B: sb.B[lo:hi:hi]}}
		}
	}
	p := in.indexAt(base, r, e.Pos)
	v := *p
	if v.T == VSlice {
		if !mut {
			v.K = 0
		}
		return v
	}
	return v
}

// ---------------------------------------------------------------------------
// Vec / slice / array methods

// sliceASCIICase converts the ASCII letters of a [u8] in place.
func sliceASCIICase(e []Value, upper bool) {
	for i := range e {
		b := e[i].N
		if upper && b >= 'a' && b <= 'z' {
			e[i].N = b - 32
		} else if !upper && b >= 'A' && b <= 'Z' {
			e[i].N = b + 32
		}
	}
}

func listOf(recv *Value) *List {
	if recv.T == VBox { // Box<[T]> receiver of a slice method
		recv = &recv.R.(*Box).V
	}
	return recv.R.(*List)
}

func (in *Interp) elemsOf(v Value, pos syntax.Pos) []Value {
	v = unwrapRefs(v)
	switch v.T {
	case VVec, VArray, VSlice:
		return v.List().E
	case VBox:
		return in.elemsOf(v.R.(*Box).V, pos)
	}
	it := in.intoIter(v, pos)
	var out []Value
	for {
		x, ok := it.Next(in, nil)
		if !ok {
			return out
		}
		out = append(out, x)
	}
}

func (in *Interp) boundsCheck(i, n int, pos syntax.Pos) {
	if i < 0 || i >= n {
		in.panicf(pos, "index out of bounds: the len is %d but the index is %d", n, i)
	}
}

func init() {
	assocFns("Vec", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			v := vecV(nil)
			if want.known() && want.Def == vecDef && want.arg(0).known() {
				v.List().Elem = want.arg(0)
			}
			return v
		},
		"with_capacity": func(in *Interp, args []Value, want *Ty) Value {
			n := args[0].Int()
			if n > 1<<20 {
				n = 1 << 20
			}
			return vecV(make([]Value, 0, n))
		},
		"from": func(in *Interp, args []Value, want *Ty) Value {
			return in.convertFrom(args[0], defTy(vecDef), syntax.Pos{})
		},
		"from_iter": func(in *Interp, args []Value, want *Ty) Value {
			return in.collectVec(in.intoIter(args[0], syntax.Pos{}), want.arg(0))
		},
		"default": func(in *Interp, args []Value, want *Ty) Value { return vecV(nil) },
	})
	collectors["Vec"] = func(in *Interp, it Iter, t *Ty, pos syntax.Pos) Value { return in.collectVec(it, t.arg(0)) }

	vecOnly := map[string]NativeMethod{
		"push": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			v := args[0]
			if l.Elem != nil && needsCoerce(v) {
				v = in.coerce(v, l.Elem)
			} else if len(l.E) > 0 {
				v = coerceLike(v, l.E[0])
			}
			in.vecGrow(l, len(l.E)+1, false, v)
			l.E = append(l.E, v)
			return unitV
		},
		"pop": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			if len(l.E) == 0 {
				return noneV()
			}
			v := l.E[len(l.E)-1]
			l.E[len(l.E)-1] = Value{}
			l.E = l.E[:len(l.E)-1]
			return someV(v)
		},
		"insert": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			i := args[0].Int()
			if i > len(l.E) {
				in.panicf(c.pos, "insertion index (is %d) should be <= len (is %d)", i, len(l.E))
			}
			in.vecGrow(l, len(l.E)+1, false, args[1])
			l.E = append(l.E, Value{})
			copy(l.E[i+1:], l.E[i:])
			l.E[i] = args[1]
			return unitV
		},
		"remove": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			i := args[0].Int()
			if i >= len(l.E) {
				in.panicf(c.pos, "removal index (is %d) should be < len (is %d)", i, len(l.E))
			}
			v := l.E[i]
			copy(l.E[i:], l.E[i+1:])
			l.E[len(l.E)-1] = Value{}
			l.E = l.E[:len(l.E)-1]
			return v
		},
		"swap_remove": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			i := args[0].Int()
			if i >= len(l.E) {
				in.panicf(c.pos, "swap_remove index (is %d) should be < len (is %d)", i, len(l.E))
			}
			v := l.E[i]
			l.E[i] = l.E[len(l.E)-1]
			l.E = l.E[:len(l.E)-1]
			return v
		},
		"truncate": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			if n := args[0].Int(); n < len(l.E) {
				for _, d := range l.E[n:] {
					in.dropTemp(d)
				}
				l.E = l.E[:n]
			}
			return unitV
		},
		"clear": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			for _, d := range l.E {
				in.dropTemp(d)
			}
			l.E = l.E[:0]
			return unitV
		},
		"extend": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			it := in.intoIter(args[0], c.pos)
			for {
				v, ok := it.Next(in, nil)
				if !ok {
					return unitV
				}
				if v.T == VRef {
					v = copyVal(*v.Ref())
				}
				in.vecGrow(l, len(l.E)+1, false, v)
				l.E = append(l.E, v)
			}
		},
		"extend_from_slice": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			src := in.elemsOf(args[0], c.pos)
			in.vecGrow(l, len(l.E)+len(src), false)
			for _, v := range src {
				l.E = append(l.E, in.cloneValue(v, c.pos))
			}
			return unitV
		},
		"append": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			other := deref(args[0]).List()
			in.vecGrow(l, len(l.E)+len(other.E), false)
			l.E = append(l.E, other.E...)
			// The moved-from Vec keeps its buffer (capacity), like rustc.
			other.E = other.E[:0]
			return unitV
		},
		"drain": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			lo, hi := 0, len(l.E)
			if len(args) > 0 {
				lo, hi = in.rangeBounds(args[0], len(l.E), c.pos)
				in.checkSliceRange(lo, hi, len(l.E), c.pos)
			}
			out := append([]Value(nil), l.E[lo:hi]...)
			l.E = append(l.E[:lo], l.E[hi:]...)
			return iterV(newSliceIter(out, iterValue))
		},
		"splice": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			lo, hi := in.rangeBounds(args[0], len(l.E), c.pos)
			in.checkSliceRange(lo, hi, len(l.E), c.pos)
			var repl []Value
			it := in.intoIter(args[1], c.pos)
			for {
				v, ok := it.Next(in, l.Elem)
				if !ok {
					break
				}
				repl = append(repl, in.coerce(v, l.Elem))
			}
			out := append([]Value(nil), l.E[lo:hi]...)
			next := make([]Value, 0, lo+len(repl)+(len(l.E)-hi))
			next = append(next, l.E[:lo]...)
			next = append(next, repl...)
			next = append(next, l.E[hi:]...)
			l.E = next
			return iterV(newSliceIter(out, iterValue))
		},
		"split_off": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			at := args[0].Int()
			if at > len(l.E) {
				in.panicf(c.pos, "`at` split index (is %d) should be <= len (is %d)", at, len(l.E))
			}
			out := append([]Value(nil), l.E[at:]...)
			l.E = l.E[:at:at]
			return vecV(out)
		},
		"retain": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			out := l.E[:0]
			for i := range l.E {
				if in.callValue(args[0], []Value{refV(&l.E[i], false)}, boolTy, c.pos).N != 0 {
					out = append(out, l.E[i])
				} else {
					in.dropTemp(l.E[i])
				}
			}
			l.E = out
			return unitV
		},
		"retain_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			out := l.E[:0]
			for i := range l.E {
				if in.callValue(args[0], []Value{refV(&l.E[i], true)}, boolTy, c.pos).N != 0 {
					out = append(out, l.E[i])
				} else {
					in.dropTemp(l.E[i])
				}
			}
			l.E = out
			return unitV
		},
		"dedup": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			if len(l.E) == 0 {
				return unitV
			}
			out := l.E[:1]
			for _, v := range l.E[1:] {
				if !in.valEq(v, out[len(out)-1], c.pos) {
					out = append(out, v)
				} else {
					in.dropTemp(v)
				}
			}
			l.E = out
			return unitV
		},
		"dedup_by_key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			if len(l.E) == 0 {
				return unitV
			}
			out := l.E[:1]
			prev := in.callValue(args[0], []Value{refV(&l.E[0], true)}, nil, c.pos)
			for i := 1; i < len(l.E); i++ {
				k := in.callValue(args[0], []Value{refV(&l.E[i], true)}, nil, c.pos)
				if !in.valEq(k, prev, c.pos) {
					out = append(out, l.E[i])
				} else {
					in.dropTemp(l.E[i])
				}
				prev = k
			}
			l.E = out
			return unitV
		},
		"dedup_by": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			if len(l.E) == 0 {
				return unitV
			}
			out := l.E[:1]
			for i := 1; i < len(l.E); i++ {
				if in.callValue(args[0], []Value{refV(&l.E[i], true), refV(&out[len(out)-1], true)}, boolTy, c.pos).N == 0 {
					out = append(out, l.E[i])
				} else {
					in.dropTemp(l.E[i])
				}
			}
			l.E = out
			return unitV
		},
		"resize": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			n := args[0].Int()
			if n <= len(l.E) {
				l.E = l.E[:n]
				return unitV
			}
			in.vecGrow(l, n, false)
			for len(l.E) < n {
				l.E = append(l.E, in.cloneValue(args[1], c.pos))
			}
			return unitV
		},
		"resize_with": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			n := args[0].Int()
			if n <= len(l.E) {
				l.E = l.E[:n]
				return unitV
			}
			in.vecGrow(l, n, false)
			for len(l.E) < n {
				l.E = append(l.E, in.callValue(args[1], nil, nil, c.pos))
			}
			return unitV
		},
		"capacity": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(cap(listOf(recv).E))
		},
		"reserve": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			in.vecGrow(l, len(l.E)+args[0].Int(), false)
			return unitV
		},
		"reserve_exact": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			in.vecGrow(l, len(l.E)+args[0].Int(), true)
			return unitV
		},
		"shrink_to_fit": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := listOf(recv)
			if cap(l.E) > len(l.E) {
				l.E = append(make([]Value, 0, len(l.E)), l.E...)
			}
			return unitV
		},
		"try_reserve": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.vecTryReserve(listOf(recv), uint64(args[0].Int()), false)
		},
		"try_reserve_exact": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.vecTryReserve(listOf(recv), uint64(args[0].Int()), true)
		},
		"shrink_to": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return unitV },
		"into_boxed_slice": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boxV(Value{T: VSlice, R: recv.R})
		},
		"leak": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return Value{T: VSlice, K: 1, R: recv.R}
		},
		"as_slice": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return Value{T: VSlice, R: recv.R}
		},
		"as_mut_slice": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return Value{T: VSlice, K: 1, R: recv.R}
		},
		"into_iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(newSliceIter(listOf(recv).E, intoIterMode(c, recv)))
		},
	}
	methods("Vec", vecOnly)

	methods("array", map[string]NativeMethod{
		"into_iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(newSliceIter(listOf(recv).E, intoIterMode(c, recv)))
		},
		"map": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			src := listOf(recv).E
			out := make([]Value, len(src))
			for i, v := range src {
				out[i] = in.callValue(args[0], []Value{v}, nil, c.pos)
			}
			return arrayV(out)
		},
		"as_slice": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return Value{T: VSlice, R: recv.R}
		},
	})

	methods("slice", map[string]NativeMethod{
		"len": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(len(listOf(recv).E))
		},
		"is_empty": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(len(listOf(recv).E) == 0)
		},
		"iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(newSliceIter(listOf(recv).E, iterRef))
		},
		"iter_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(newSliceIter(listOf(recv).E, iterMut))
		},
		"into_iter": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return iterV(newSliceIter(listOf(recv).E, intoIterMode(c, recv)))
		},
		"get": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if isRangeValue(deref(args[0])) {
				lo, hi := in.rangeBounds(args[0], len(e), c.pos)
				if lo > hi || hi > len(e) || lo < 0 {
					return noneV()
				}
				return someV(sliceV(e[lo:hi:hi], false))
			}
			i := args[0].Int64()
			if i < 0 || i >= int64(len(e)) {
				return noneV()
			}
			return someV(refV(&e[i], false))
		},
		"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if isRangeValue(deref(args[0])) {
				lo, hi := in.rangeBounds(args[0], len(e), c.pos)
				if lo > hi || hi > len(e) || lo < 0 {
					return noneV()
				}
				return someV(sliceV(e[lo:hi:hi], true))
			}
			i := args[0].Int64()
			if i < 0 || i >= int64(len(e)) {
				return noneV()
			}
			return someV(refV(&e[i], true))
		},
		"get_unchecked": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if isRangeValue(deref(args[0])) {
				lo, hi := in.rangeBounds(args[0], len(e), c.pos)
				in.checkSliceRange(lo, hi, len(e), c.pos)
				return sliceV(e[lo:hi:hi], false)
			}
			return refV(&e[args[0].Int()], false)
		},
		"get_unchecked_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if isRangeValue(deref(args[0])) {
				lo, hi := in.rangeBounds(args[0], len(e), c.pos)
				in.checkSliceRange(lo, hi, len(e), c.pos)
				return sliceV(e[lo:hi:hi], true)
			}
			return refV(&e[args[0].Int()], true)
		},
		"first": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if len(e) == 0 {
				return noneV()
			}
			return someV(refV(&e[0], false))
		},
		"first_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if len(e) == 0 {
				return noneV()
			}
			return someV(refV(&e[0], true))
		},
		"last": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if len(e) == 0 {
				return noneV()
			}
			return someV(refV(&e[len(e)-1], false))
		},
		"last_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if len(e) == 0 {
				return noneV()
			}
			return someV(refV(&e[len(e)-1], true))
		},
		"split_first": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if len(e) == 0 {
				return noneV()
			}
			return someV(tupleV(refV(&e[0], false), sliceV(e[1:], false)))
		},
		"split_last": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if len(e) == 0 {
				return noneV()
			}
			return someV(tupleV(refV(&e[len(e)-1], false), sliceV(e[:len(e)-1], false)))
		},
		"split_first_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if len(e) == 0 {
				return noneV()
			}
			return someV(tupleV(refV(&e[0], true), sliceV(e[1:], true)))
		},
		"split_last_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if len(e) == 0 {
				return noneV()
			}
			return someV(tupleV(refV(&e[len(e)-1], true), sliceV(e[:len(e)-1:len(e)-1], true)))
		},
		"split_at": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			m := args[0].Int()
			if m > len(e) {
				in.panicf(c.pos, "mid > len")
			}
			return tupleV(sliceV(e[:m:m], false), sliceV(e[m:], false))
		},
		"split_at_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			m := args[0].Int()
			if m > len(e) {
				in.panicf(c.pos, "mid > len")
			}
			return tupleV(sliceV(e[:m:m], true), sliceV(e[m:], true))
		},
		// `impl BufRead for &[u8]`: fill_buf is the remaining slice and
		// consume advances the reference itself.
		"fill_buf": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return okV(sliceV(listOf(recv).E, false))
		},
		"consume": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			n := args[0].Int()
			if n > len(e) {
				n = len(e)
			}
			p := recv
			for p.T == VRef {
				p = p.Ref()
			}
			*p = sliceV(e[n:], false)
			return unitV
		},
		"split_at_unchecked": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			m := args[0].Int()
			return tupleV(sliceV(e[:m:m], false), sliceV(e[m:], false))
		},
		"split_at_mut_unchecked": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			m := args[0].Int()
			return tupleV(sliceV(e[:m:m], true), sliceV(e[m:], true))
		},
		"split_at_checked": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			m := args[0].Int()
			if m < 0 || m > len(e) {
				return noneV()
			}
			return someV(tupleV(sliceV(e[:m:m], false), sliceV(e[m:], false)))
		},
		"split_at_mut_checked": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			m := args[0].Int()
			if m < 0 || m > len(e) {
				return noneV()
			}
			return someV(tupleV(sliceV(e[:m:m], true), sliceV(e[m:], true)))
		},
		"contains": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			for _, v := range listOf(recv).E {
				if in.valEq(v, args[0], c.pos) {
					return boolV(true)
				}
			}
			return boolV(false)
		},
		"make_ascii_uppercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sliceASCIICase(listOf(recv).E, true)
			return unitV
		},
		"make_ascii_lowercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sliceASCIICase(listOf(recv).E, false)
			return unitV
		},
		"eq_ignore_ascii_case": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			// [u8]: equal lengths and bytes equal after ASCII lowercasing.
			e, p := listOf(recv).E, in.elemsOf(args[0], c.pos)
			if len(e) != len(p) {
				return boolV(false)
			}
			lower := func(b uint64) uint64 {
				if b >= 'A' && b <= 'Z' {
					return b + 32
				}
				return b
			}
			for i := range e {
				if lower(uint64(deref(e[i]).Int())) != lower(uint64(deref(p[i]).Int())) {
					return boolV(false)
				}
			}
			return boolV(true)
		},
		"is_ascii": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			for _, v := range listOf(recv).E {
				if deref(v).Int() >= 0x80 {
					return boolV(false)
				}
			}
			return boolV(true)
		},
		"starts_with": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e, p := listOf(recv).E, in.elemsOf(args[0], c.pos)
			return boolV(len(p) <= len(e) && in.seqEq(e[:len(p)], p, c.pos))
		},
		"ends_with": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e, p := listOf(recv).E, in.elemsOf(args[0], c.pos)
			return boolV(len(p) <= len(e) && in.seqEq(e[len(e)-len(p):], p, c.pos))
		},
		"swap": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			i, j := args[0].Int(), args[1].Int()
			in.boundsCheck(i, len(e), c.pos)
			in.boundsCheck(j, len(e), c.pos)
			e[i], e[j] = e[j], e[i]
			return unitV
		},
		"reverse": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			for i, j := 0, len(e)-1; i < j; i, j = i+1, j-1 {
				e[i], e[j] = e[j], e[i]
			}
			return unitV
		},
		"sort": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			sort.SliceStable(e, func(i, j int) bool { return in.totalCmp(e[i], e[j], c.pos) < 0 })
			return unitV
		},
		"sort_unstable": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			sort.SliceStable(e, func(i, j int) bool { return in.totalCmp(e[i], e[j], c.pos) < 0 })
			return unitV
		},
		"sort_by": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			sort.SliceStable(e, func(i, j int) bool {
				return orderingToInt(in.callValue(args[0], []Value{refV(&e[i], false), refV(&e[j], false)}, nil, c.pos)) < 0
			})
			return unitV
		},
		"sort_unstable_by": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			sort.SliceStable(e, func(i, j int) bool {
				return orderingToInt(in.callValue(args[0], []Value{refV(&e[i], false), refV(&e[j], false)}, nil, c.pos)) < 0
			})
			return unitV
		},
		"sort_by_key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			keys := make([]Value, len(e))
			for i := range e {
				keys[i] = in.callValue(args[0], []Value{refV(&e[i], false)}, nil, c.pos)
			}
			idx := make([]int, len(e))
			for i := range idx {
				idx[i] = i
			}
			sort.SliceStable(idx, func(a, b int) bool { return in.totalCmp(keys[idx[a]], keys[idx[b]], c.pos) < 0 })
			sorted := make([]Value, len(e))
			for i, k := range idx {
				sorted[i] = e[k]
			}
			copy(e, sorted)
			return unitV
		},
		"sort_by_cached_key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return methodTables["slice"]["sort_by_key"](in, recv, args, c)
		},
		"sort_unstable_by_key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return methodTables["slice"]["sort_by_key"](in, recv, args, c)
		},
		"is_sorted": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			for i := 1; i < len(e); i++ {
				if r, ok := in.valCmp(e[i-1], e[i], c.pos); !ok || r > 0 {
					return boolV(false)
				}
			}
			return boolV(true)
		},
		// is_sorted_by takes `|a, b| -> bool` (a and b in order).
		"is_sorted_by": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			for i := 1; i < len(e); i++ {
				if in.callValue(args[0], []Value{refV(&e[i-1], false), refV(&e[i], false)}, boolTy, c.pos).N == 0 {
					return boolV(false)
				}
			}
			return boolV(true)
		},
		"is_sorted_by_key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			var prev Value
			for i := range e {
				k := in.callValue(args[0], []Value{refV(&e[i], false)}, nil, c.pos)
				if i > 0 {
					if r, ok := in.valCmp(prev, k, c.pos); !ok || r > 0 {
						return boolV(false)
					}
				}
				prev = k
			}
			return boolV(true)
		},
		"binary_search": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			return in.binarySearch(len(e), func(i int) int { return in.totalCmp(e[i], args[0], c.pos) })
		},
		"binary_search_by": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			return in.binarySearch(len(e), func(i int) int {
				return orderingToInt(in.callValue(args[0], []Value{refV(&e[i], false)}, nil, c.pos))
			})
		},
		"binary_search_by_key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			return in.binarySearch(len(e), func(i int) int {
				k := in.callValue(args[1], []Value{refV(&e[i], false)}, nil, c.pos)
				return in.totalCmp(k, args[0], c.pos)
			})
		},
		"partition_point": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			i := sort.Search(len(e), func(i int) bool {
				return in.callValue(args[0], []Value{refV(&e[i], false)}, boolTy, c.pos).N == 0
			})
			return usizeV(i)
		},
		"to_vec": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			out := make([]Value, len(e))
			for i, v := range e {
				out[i] = in.cloneValue(v, c.pos)
			}
			return vecV(out)
		},
		"into_vec": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return vecV(listOf(recv).E)
		},
		"to_owned": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			out := make([]Value, len(e))
			for i, v := range e {
				out[i] = in.cloneValue(v, c.pos)
			}
			if recv.T == VArray {
				return arrayV(out)
			}
			return vecV(out)
		},
		"fill": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			for i := range e {
				e[i] = in.cloneValue(args[0], c.pos)
			}
			return unitV
		},
		"fill_with": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			for i := range e {
				e[i] = in.callValue(args[0], nil, nil, c.pos)
			}
			return unitV
		},
		"copy_from_slice": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			src := in.elemsOf(args[0], c.pos)
			if len(src) != len(e) {
				in.panicf(c.pos, "source slice length (%d) does not match destination slice length (%d)", len(src), len(e))
			}
			copy(e, src)
			return unitV
		},
		"clone_from_slice": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			src := in.elemsOf(args[0], c.pos)
			for i := range e {
				e[i] = in.cloneValue(src[i], c.pos)
			}
			return unitV
		},
		"rotate_left": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if len(e) > 0 {
				k := args[0].Int() % len(e)
				tmp := append(append([]Value(nil), e[k:]...), e[:k]...)
				copy(e, tmp)
			}
			return unitV
		},
		"rotate_right": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if len(e) > 0 {
				k := len(e) - args[0].Int()%len(e)
				tmp := append(append([]Value(nil), e[k:]...), e[:k]...)
				copy(e, tmp)
			}
			return unitV
		},
		"windows": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			n := args[0].Int()
			var out []Value
			for i := 0; i+n <= len(e); i++ {
				out = append(out, sliceV(e[i:i+n:i+n], false))
			}
			return iterV(newSliceIter(out, iterValue))
		},
		"chunks": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			n := args[0].Int()
			if n == 0 {
				in.panicf(c.pos, "chunk size must be non-zero")
			}
			return iterV(newSliceIter(chunkSlices(listOf(recv).E, n, false, false), iterValue))
		},
		"chunks_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			n := args[0].Int()
			if n == 0 {
				in.panicf(c.pos, "chunk size must be non-zero")
			}
			return iterV(newSliceIter(chunkSlices(listOf(recv).E, n, true, false), iterValue))
		},
		"chunks_exact": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			n := args[0].Int()
			if n == 0 {
				in.panicf(c.pos, "chunk size must be non-zero")
			}
			e := listOf(recv).E
			rem := e[len(e)-len(e)%n:]
			return iterV(&chunksExactIter{sliceIter: newSliceIter(chunkSlices(e, n, false, true), iterValue), rem: rem})
		},
		"chunks_exact_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			n := args[0].Int()
			if n == 0 {
				in.panicf(c.pos, "chunk size must be non-zero")
			}
			e := listOf(recv).E
			rem := e[len(e)-len(e)%n:]
			return iterV(&chunksExactIter{sliceIter: newSliceIter(chunkSlices(e, n, true, true), iterValue), rem: rem, remMut: true})
		},
		"rchunks": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			n := args[0].Int()
			if n == 0 {
				in.panicf(c.pos, "chunk size must be non-zero")
			}
			return iterV(newSliceIter(rchunkSlices(listOf(recv).E, n, false, false), iterValue))
		},
		"rchunks_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			n := args[0].Int()
			if n == 0 {
				in.panicf(c.pos, "chunk size must be non-zero")
			}
			return iterV(newSliceIter(rchunkSlices(listOf(recv).E, n, true, false), iterValue))
		},
		"rchunks_exact": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			n := args[0].Int()
			if n == 0 {
				in.panicf(c.pos, "chunk size must be non-zero")
			}
			e := listOf(recv).E
			rem := e[:len(e)%n]
			return iterV(&chunksExactIter{sliceIter: newSliceIter(rchunkSlices(e, n, false, true), iterValue), rem: rem})
		},
		"rchunks_exact_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			n := args[0].Int()
			if n == 0 {
				in.panicf(c.pos, "chunk size must be non-zero")
			}
			e := listOf(recv).E
			rem := e[:len(e)%n]
			return iterV(&chunksExactIter{sliceIter: newSliceIter(rchunkSlices(e, n, true, true), iterValue), rem: rem, remMut: true})
		},
		"as_array": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceAsArray(in, recv, c, false)
		},
		"as_mut_array": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceAsArray(in, recv, c, true)
		},
		"first_chunk": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceChunkEnd(in, recv, c, true, false)
		},
		"first_chunk_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceChunkEnd(in, recv, c, true, true)
		},
		"last_chunk": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceChunkEnd(in, recv, c, false, false)
		},
		"last_chunk_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceChunkEnd(in, recv, c, false, true)
		},
		"split_first_chunk": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceSplitChunk(in, recv, c, true, false)
		},
		"split_first_chunk_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceSplitChunk(in, recv, c, true, true)
		},
		"split_last_chunk": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceSplitChunk(in, recv, c, false, false)
		},
		"split_last_chunk_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceSplitChunk(in, recv, c, false, true)
		},
		"as_chunks": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceAsChunks(in, recv, c, false, false)
		},
		"as_chunks_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceAsChunks(in, recv, c, false, true)
		},
		"as_rchunks": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceAsChunks(in, recv, c, true, false)
		},
		"as_rchunks_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return sliceAsChunks(in, recv, c, true, true)
		},
		"split": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			var out []Value
			start := 0
			for i := range e {
				if in.callValue(args[0], []Value{refV(&e[i], false)}, boolTy, c.pos).N != 0 {
					out = append(out, sliceV(e[start:i:i], false))
					start = i + 1
				}
			}
			out = append(out, sliceV(e[start:], false))
			return iterV(newSliceIter(out, iterValue))
		},
		"rsplit": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			var parts []Value
			end := len(e)
			for i := len(e) - 1; i >= 0; i-- {
				if in.callValue(args[0], []Value{refV(&e[i], false)}, boolTy, c.pos).N != 0 {
					parts = append(parts, sliceV(e[i+1:end:end], false))
					end = i
				}
			}
			parts = append(parts, sliceV(e[:end:end], false))
			return iterV(newSliceIter(parts, iterValue))
		},
		"concat": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			if len(e) > 0 && isStrLike(unwrapRefs(e[0])) {
				var sb strings.Builder
				for _, v := range e {
					sb.WriteString(unwrapRefs(v).Str())
				}
				return stringV(sb.String())
			}
			var out []Value
			for _, v := range e {
				for _, x := range in.elemsOf(v, c.pos) {
					out = append(out, in.cloneValue(x, c.pos))
				}
			}
			return vecV(out)
		},
		"join": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			sep := unwrapRefs(args[0])
			if isStrLike(sep) || sep.T == VChar {
				s := ""
				if sep.T == VChar {
					s = string(rune(sep.N))
				} else {
					s = sep.Str()
				}
				parts := make([]string, len(e))
				for i, v := range e {
					x := unwrapRefs(v)
					// `Vec<Cow<str>>::join`: an item that is not a str
					// borrows one through its Deref (clap's default values).
					for depth := 0; depth < 4 && !isStrLike(x) && (x.T == VStruct || x.T == VEnum); depth++ {
						p := in.userDeref(&x, c.pos)
						if p == nil {
							break
						}
						x = unwrapRefs(*p)
					}
					parts[i] = x.Str()
				}
				return stringV(strings.Join(parts, s))
			}
			var out []Value
			for i, v := range e {
				if i > 0 {
					out = append(out, in.elemsOf(sep, c.pos)...)
				}
				out = append(out, in.elemsOf(v, c.pos)...)
			}
			return vecV(out)
		},
		"repeat": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := listOf(recv).E
			var out []Value
			for i := 0; i < args[0].Int(); i++ {
				for _, v := range e {
					out = append(out, in.cloneValue(v, c.pos))
				}
			}
			return vecV(out)
		},
		"iter_sum": nil,
	})
	delete(methodTables["slice"], "iter_sum")
}

func chunkSlices(e []Value, n int, mut, exact bool) []Value {
	var out []Value
	for i := 0; i < len(e); i += n {
		hi := i + n
		if hi > len(e) {
			if exact {
				break
			}
			hi = len(e)
		}
		out = append(out, sliceV(e[i:hi:hi], mut))
	}
	return out
}

func rchunkSlices(e []Value, n int, mut, exact bool) []Value {
	var out []Value
	for hi := len(e); hi > 0; hi -= n {
		lo := hi - n
		if lo < 0 {
			if exact {
				break
			}
			lo = 0
		}
		out = append(out, sliceV(e[lo:hi:hi], mut))
	}
	return out
}

func arrayRefV(e []Value, mut bool) Value {
	cell := new(Value)
	*cell = arrayV(e)
	return refV(cell, mut)
}

func findArrayLenTy(t *Ty) (int, bool) {
	if !t.known() {
		return 0, false
	}
	if t.Def == arrayDef && t.Len >= 0 {
		return t.Len, true
	}
	for _, a := range t.Args {
		if n, ok := findArrayLenTy(a); ok {
			return n, true
		}
	}
	return 0, false
}

func chunkConstN(in *Interp, c *callCtx) (int, bool) {
	if c != nil && c.turbo != nil {
		for _, a := range c.turbo.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			if a.Const != nil {
				return in.eval(a.Const, c.fr, usizeTy).Int(), true
			}
			if pt, ok := a.Type.(*syntax.PathType); ok {
				return in.eval(&syntax.PathExpr{ExprBase: syntax.ExprBase{Pos: pt.Path.Pos}, Path: pt.Path}, c.fr, usizeTy).Int(), true
			}
		}
	}
	if c != nil && c.want != nil {
		return findArrayLenTy(c.want)
	}
	return 0, false
}

func sliceAsArray(in *Interp, recv *Value, c *callCtx, mut bool) Value {
	e := listOf(recv).E
	n, ok := chunkConstN(in, c)
	if !ok {
		return someV(arrayRefV(e, mut))
	}
	if len(e) != n {
		return noneV()
	}
	return someV(arrayRefV(e[:n:n], mut))
}

func sliceChunkEnd(in *Interp, recv *Value, c *callCtx, first, mut bool) Value {
	e := listOf(recv).E
	n, ok := chunkConstN(in, c)
	if !ok || len(e) < n {
		return noneV()
	}
	if first {
		return someV(arrayRefV(e[:n:n], mut))
	}
	return someV(arrayRefV(e[len(e)-n:len(e):len(e)], mut))
}

func sliceSplitChunk(in *Interp, recv *Value, c *callCtx, first, mut bool) Value {
	e := listOf(recv).E
	n, ok := chunkConstN(in, c)
	if !ok || len(e) < n {
		return noneV()
	}
	if first {
		return someV(tupleV(arrayRefV(e[:n:n], mut), sliceV(e[n:], mut)))
	}
	mid := len(e) - n
	return someV(tupleV(sliceV(e[:mid:mid], mut), arrayRefV(e[mid:len(e):len(e)], mut)))
}

func sliceAsChunks(in *Interp, recv *Value, c *callCtx, rev, mut bool) Value {
	e := listOf(recv).E
	n, ok := chunkConstN(in, c)
	if !ok || n == 0 {
		in.panicf(c.pos, "chunk size must be non-zero")
	}
	remLen := len(e) % n
	count := len(e) / n
	chunks := make([]Value, count)
	if rev {
		for i := 0; i < count; i++ {
			lo := remLen + i*n
			chunks[i] = arrayV(e[lo : lo+n : lo+n])
		}
		return tupleV(sliceV(e[:remLen:remLen], mut), sliceV(chunks, mut))
	}
	for i := 0; i < count; i++ {
		lo := i * n
		chunks[i] = arrayV(e[lo : lo+n : lo+n])
	}
	return tupleV(sliceV(chunks, mut), sliceV(e[count*n:], mut))
}

func (in *Interp) binarySearch(n int, cmp func(i int) int) Value {
	lo, hi := 0, n
	for lo < hi {
		mid := lo + (hi-lo)/2
		switch c := cmp(mid); {
		case c == 0:
			return okV(usizeV(mid))
		case c < 0:
			lo = mid + 1
		default:
			hi = mid
		}
	}
	return errV2(usizeV(lo))
}

// intoIterMode is how IntoIterator::into_iter on a Vec, array or slice
// yields: by value for an owned receiver, by reference through `&` (and for
// a shared slice), by mutable reference through `&mut` or a `&mut [T]`.
func intoIterMode(c *callCtx, recv *Value) iterMode {
	switch {
	case c.recvRef == 2 || (recv.T == VSlice && recv.K == 1):
		return iterMut
	case c.recvRef == 1 || recv.T == VSlice:
		return iterRef
	}
	return iterValue
}

// capacityFits reports whether len+add elements of elemSize bytes stay within
// what std's RawVec allows: no usize overflow and at most isize::MAX bytes
// (zero-sized elements never overflow).
func capacityFits(length, add, elemSize uint64) bool {
	need := length + add
	if need < add {
		return false
	}
	return elemSize == 0 || need <= math.MaxInt64/elemSize
}

// tryReserveErr is `Err(TryReserveError { kind: CapacityOverflow })`.
func (in *Interp) tryReserveErr() Value {
	kind := Value{T: VEnum, R: &Enum{Def: in.stdType("collections", "TryReserveErrorKind")}}
	return errV2(Value{T: VStruct, R: &Struct{Def: in.stdType("collections", "TryReserveError"), F: []Value{kind}}})
}

// vecTryReserve is Vec::try_reserve(_exact): grow, or CapacityOverflow.
func (in *Interp) vecTryReserve(l *List, add uint64, exact bool) Value {
	var size uint64 = 1
	if l.Elem != nil {
		size = in.layoutOf(l.Elem).size
	} else if len(l.E) > 0 {
		size = in.layoutOfValue(l.E[0]).size
	}
	if !capacityFits(uint64(len(l.E)), add, size) {
		return in.tryReserveErr()
	}
	in.vecGrow(l, len(l.E)+int(add), exact)
	return okV(unitV)
}

// vecGrow gives l room for need elements the way std's RawVec grows: exactly
// (reserve_exact), else to max(2 * cap, need, MIN_NON_ZERO_CAP) where the
// minimum is 8 for 1-byte elements, 4 up to 1 KiB and 1 above, so capacity()
// reports what rustc's Vec would.
func (in *Interp) vecGrow(l *List, need int, exact bool, sample ...Value) {
	if need <= cap(l.E) {
		return
	}
	nc := need
	if !exact {
		nc = max(2*cap(l.E), need)
		et := l.Elem
		if !et.known() && len(l.E) > 0 {
			et = in.valueTy(l.E[0])
		} else if !et.known() && len(sample) > 0 {
			et = in.valueTy(sample[0])
		}
		mn := 4
		if et.known() {
			switch sz := in.layoutOf(et).size; {
			case sz == 1:
				mn = 8
			case sz > 1024:
				mn = 1
			}
		}
		nc = max(nc, mn)
	}
	ne := make([]Value, len(l.E), nc)
	copy(ne, l.E)
	l.E = ne
}
