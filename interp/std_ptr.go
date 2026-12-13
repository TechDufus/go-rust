package interp

import (
	"strings"
	"sync"

	"github.com/TechDufus/go-rust/syntax"
)

// Smart pointers and interior mutability: Box, Rc/Arc/Weak, Cell, RefCell
// (with runtime borrow tracking), OnceCell/OnceLock and LazyCell/LazyLock.
//
// Reference counts and RefCell borrows are released through the drop glue in
// drop.go. Programs mentioning these types switch on drop tracking at start
// (see needsDropTracking), so unrelated programs pay nothing.

type typeSpec = struct {
	mod, name string
	generics  []string
}

func init() {
	nativeTypeSpecs = append(nativeTypeSpecs, []typeSpec{
		{"sync", "Weak", []string{"T"}},
		{"sync", "OnceLock", []string{"T"}},
		{"sync", "LazyLock", []string{"T"}},
		{"cell", "LazyCell", []string{"T"}},
		{"cell", "BorrowError", nil},
		{"cell", "BorrowMutError", nil},
	}...)

	assocFns("Box", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			return boxV(coerceArg(in, args[0], want))
		},
		"pin": func(in *Interp, args []Value, want *Ty) Value { return boxV(args[0]) },
		"leak": func(in *Interp, args []Value, want *Ty) Value {
			if args[0].T == VBox {
				return refV(&args[0].R.(*Box).V, true)
			}
			return refTo(args[0])
		},
		"into_raw": func(in *Interp, args []Value, want *Ty) Value {
			return Value{T: VPtr, R: &args[0].R.(*Box).V}
		},
		"from_raw": func(in *Interp, args []Value, want *Ty) Value {
			p := args[0].R.(*Value)
			return boxV(*p)
		},
		"into_inner": func(in *Interp, args []Value, want *Ty) Value { return args[0].R.(*Box).V },
		"default": func(in *Interp, args []Value, want *Ty) Value {
			return boxV(in.defaultFor(want.arg(0), syntax.Pos{}))
		},
	})
	assocFns("Pin", map[string]NativeFn{
		"new":           func(in *Interp, args []Value, want *Ty) Value { return args[0] },
		"new_unchecked": func(in *Interp, args []Value, want *Ty) Value { return args[0] },
	})

	for _, name := range []string{"Rc", "Arc"} {
		assocFns(name, rcAssocFns)
		methods(name, map[string]NativeMethod{
			"clone": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				return recv.R.(*RcPtr).clone(in, c.pos)
			},
			"as_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				return refV(&recv.R.(*RcPtr).b.val, false)
			},
		})
	}
	assocFns("Weak", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&WeakPtr{})
		},
		"default": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&WeakPtr{})
		},
		"ptr_eq": func(in *Interp, args []Value, want *Ty) Value {
			a, b := asWeak(args[0]), asWeak(args[1])
			return boolV(a.b == b.b)
		},
		"strong_count": func(in *Interp, args []Value, want *Ty) Value {
			return usizeV(asWeak(args[0]).strongCount())
		},
		"weak_count": func(in *Interp, args []Value, want *Ty) Value {
			return usizeV(asWeak(args[0]).weakCount())
		},
	})
	methods("Weak", map[string]NativeMethod{
		"upgrade": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			w := recv.R.(*WeakPtr)
			if w.b == nil || w.b.strong == 0 {
				return noneV()
			}
			w.b.strong++
			return someV(nativeV(&RcPtr{b: w.b, arc: w.arc}))
		},
		"clone": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return recv.R.(*WeakPtr).clone(in, c.pos)
		},
		"strong_count": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(recv.R.(*WeakPtr).strongCount())
		},
		"weak_count": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(recv.R.(*WeakPtr).weakCount())
		},
		"ptr_eq": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*WeakPtr).b == asWeak(args[0]).b)
		},
	})

	// Cell
	assocFns("Cell", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&CellObj{val: coerceArg(in, args[0], want)})
		},
		"default": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&CellObj{val: in.defaultFor(want.arg(0), syntax.Pos{})})
		},
		"from": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&CellObj{val: args[0]})
		},
		"from_mut": func(in *Interp, args []Value, want *Ty) Value {
			v := args[0]
			if v.T == VRef {
				return refTo(nativeV(&CellObj{place: v.Ref()}))
			}
			// &mut [T] / &mut str: value already aliases backing storage.
			return refTo(nativeV(&CellObj{val: v}))
		},
	})
	methods("Cell", map[string]NativeMethod{
		"get": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return copyVal(*recv.R.(*CellObj).ptr())
		},
		"set": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := recv.R.(*CellObj).ptr()
			*p = coerceLike(args[0], *p)
			return unitV
		},
		"replace": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := recv.R.(*CellObj).ptr()
			old := *p
			*p = coerceLike(args[0], old)
			return old
		},
		"take": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := recv.R.(*CellObj).ptr()
			old := *p
			*p = in.defaultFor(in.valueTy(old), c.pos)
			return old
		},
		"into_inner": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return *recv.R.(*CellObj).ptr()
		},
		"swap": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a, b := recv.R.(*CellObj).ptr(), unwrapRefs(args[0]).R.(*CellObj).ptr()
			*a, *b = *b, *a
			return unitV
		},
		"update": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := recv.R.(*CellObj).ptr()
			*p = coerceLike(in.callValue(args[0], []Value{copyVal(*p)}, nil, c.pos), *p)
			return unitV
		},
		"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(recv.R.(*CellObj).ptr(), true)
		},
		"as_ptr": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return Value{T: VPtr, R: recv.R.(*CellObj).ptr()}
		},
		"as_slice_of_cells": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			v := deref(*recv.R.(*CellObj).ptr())
			l := v.List()
			cells := make([]Value, len(l.E))
			for i := range l.E {
				cells[i] = nativeV(&CellObj{place: &l.E[i]})
			}
			res := sliceV(cells, false)
			if l.Elem.known() {
				res.List().Elem = defTy(nativeDefs["Cell"], l.Elem)
			}
			return res
		},
		"as_array_of_cells": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			v := deref(*recv.R.(*CellObj).ptr())
			l := v.List()
			cells := make([]Value, len(l.E))
			for i := range l.E {
				cells[i] = nativeV(&CellObj{place: &l.E[i]})
			}
			res := arrayV(cells)
			if l.Elem.known() {
				res.List().Elem = defTy(nativeDefs["Cell"], l.Elem)
			}
			return refTo(res)
		},
	})

	// RefCell
	assocFns("RefCell", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&RefCellObj{val: coerceArg(in, args[0], want)})
		},
		"default": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&RefCellObj{val: in.defaultFor(want.arg(0), syntax.Pos{})})
		},
		"from": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&RefCellObj{val: args[0]})
		},
	})
	methods("RefCell", map[string]NativeMethod{
		"borrow": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			rc := recv.R.(*RefCellObj)
			if rc.writer {
				in.panicf(c.pos, "RefCell already mutably borrowed")
			}
			return nativeV(&RefGuard{c: rc, place: &rc.val})
		},
		"borrow_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			rc := recv.R.(*RefCellObj)
			if rc.writer || rc.readers > 0 {
				in.panicf(c.pos, "RefCell already borrowed")
			}
			return nativeV(&RefGuard{c: rc, place: &rc.val, mut: true})
		},
		"try_borrow": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			rc := recv.R.(*RefCellObj)
			if rc.writer {
				return errV2(nativeV(&BorrowErr{mut: false}))
			}
			return okV(nativeV(&RefGuard{c: rc, place: &rc.val}))
		},
		"try_borrow_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			rc := recv.R.(*RefCellObj)
			if rc.writer || rc.readers > 0 {
				return errV2(nativeV(&BorrowErr{mut: true}))
			}
			return okV(nativeV(&RefGuard{c: rc, place: &rc.val, mut: true}))
		},
		"replace": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			rc := recv.R.(*RefCellObj)
			rc.checkMut(in, c.pos)
			old := rc.val
			rc.val = coerceLike(args[0], old)
			return old
		},
		"replace_with": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			rc := recv.R.(*RefCellObj)
			rc.checkMut(in, c.pos)
			old := rc.val
			nv := in.callValue(args[0], []Value{refV(&rc.val, true)}, nil, c.pos)
			rc.val = coerceLike(nv, old)
			return old
		},
		"take": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			rc := recv.R.(*RefCellObj)
			rc.checkMut(in, c.pos)
			old := rc.val
			rc.val = in.defaultFor(in.valueTy(old), c.pos)
			return old
		},
		"into_inner": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return recv.R.(*RefCellObj).val
		},
		"swap": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a, b := recv.R.(*RefCellObj), unwrapRefs(args[0]).R.(*RefCellObj)
			a.checkMut(in, c.pos)
			b.checkMut(in, c.pos)
			a.val, b.val = b.val, a.val
			return unitV
		},
		"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(&recv.R.(*RefCellObj).val, true)
		},
		"as_ptr": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return Value{T: VPtr, R: &recv.R.(*RefCellObj).val}
		},
	})
	for _, name := range []string{"Ref", "RefMut"} {
		assocFns(name, map[string]NativeFn{
			"map": func(in *Interp, args []Value, want *Ty) Value {
				g := asGuard(args[0])
				r := in.callValue(args[1], []Value{refV(g.place, g.mut)}, nil, syntax.Pos{})
				ng := &RefGuard{c: g.c, place: r.Ref(), mut: g.mut, state: g.state}
				g.state = 2 // ownership moves to the mapped guard
				return nativeV(ng)
			},
			"clone": func(in *Interp, args []Value, want *Ty) Value {
				g := asGuard(args[0])
				ng := &RefGuard{c: g.c, place: g.place}
				ng.needsDrop(in, 0)
				return nativeV(ng)
			},
		})
	}
	assocFns("BorrowError", nil)

	// OnceCell / OnceLock
	for _, name := range []string{"OnceCell", "OnceLock"} {
		assocFns(name, map[string]NativeFn{
			"new": func(in *Interp, args []Value, want *Ty) Value {
				return nativeV(&OnceObj{name: name})
			},
			"default": func(in *Interp, args []Value, want *Ty) Value {
				return nativeV(&OnceObj{name: name})
			},
			// `impl<T> From<T> for OnceLock<T>`: an initialized cell.
			"from": func(in *Interp, args []Value, want *Ty) Value {
				return nativeV(&OnceObj{name: name, val: args[0], set: true})
			},
		})
		methods(name, map[string]NativeMethod{
			"get": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				o := recv.R.(*OnceObj)
				if !o.set {
					return noneV()
				}
				return someV(refV(&o.val, false))
			},
			"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				o := recv.R.(*OnceObj)
				if !o.set {
					return noneV()
				}
				return someV(refV(&o.val, true))
			},
			"set": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				o := recv.R.(*OnceObj)
				if o.set {
					return errV2(args[0])
				}
				o.val, o.set = args[0], true
				return okV(unitV)
			},
			"get_or_init": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				o := recv.R.(*OnceObj)
				if !o.set {
					v := in.callValue(args[0], nil, nil, c.pos)
					if o.set {
						in.panicf(c.pos, "reentrant init")
					}
					o.val, o.set = v, true
				}
				return refV(&o.val, false)
			},
			"take": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				o := recv.R.(*OnceObj)
				if !o.set {
					return noneV()
				}
				v := o.val
				o.val, o.set = Value{}, false
				return someV(v)
			},
			"into_inner": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
				o := recv.R.(*OnceObj)
				return optV(o.val, o.set)
			},
		})
	}

	// LazyCell / LazyLock
	for _, name := range []string{"LazyCell", "LazyLock"} {
		assocFns(name, map[string]NativeFn{
			"new": func(in *Interp, args []Value, want *Ty) Value {
				return nativeV(&LazyObj{name: name, f: args[0], in: in})
			},
			"force": func(in *Interp, args []Value, want *Ty) Value {
				l := unwrapRefs(args[0]).R.(*LazyObj)
				return refV(l.derefPlace(), false)
			},
		})
	}
}

func coerceArg(in *Interp, v Value, want *Ty) Value {
	if want.known() && len(want.Args) > 0 && needsCoerce(v) {
		return in.coerce(v, want.Args[0])
	}
	return v
}

// ---------------------------------------------------------------------------
// Rc / Arc / Weak

type rcInner struct {
	val    Value
	strong int
	weak   int
}

// rcRaw maps the address handed out by Rc/Arc::as_ptr and into_raw (the
// value's own cell) back to its shared box, for from_raw and the
// increment/decrement_strong_count functions.
var rcRaw sync.Map // *Value -> *RcPtr (box + Rc/Arc flavour)

func rawRcPtr(r *RcPtr) Value {
	rcRaw.Store(&r.b.val, &RcPtr{b: r.b, arc: r.arc})
	return Value{T: VPtr, R: &r.b.val}
}

// rcFromRaw is the box behind a raw pointer from rawRcPtr, or fails.
func rcFromRaw(v Value) *RcPtr {
	p, ok := v.R.(*Value)
	if bp, isB := v.R.(*BytePtr); isB && bp.Root != nil && bp.List == nil && bp.Off == 0 {
		// `Arc::as_ptr(&a).cast::<()>()` came back through `data.cast()`.
		p, ok = bp.Root, true
	}
	if ok {
		if r, ok := rcRaw.Load(p); ok {
			return r.(*RcPtr)
		}
	}
	fail(syntax.Pos{}, "pointer passed to Arc::from_raw was not created by Arc::into_raw / as_ptr")
	return nil
}

// RcPtr is one Rc<T> or Arc<T> handle. Clones are distinct handles sharing
// an rcInner; dropping a handle twice is a no-op.
type RcPtr struct {
	b    *rcInner
	arc  bool
	dead bool
}

func (r *RcPtr) TypeName() string {
	if r.arc {
		return "Arc"
	}
	return "Rc"
}

func (r *RcPtr) derefPlace() *Value { return &r.b.val }

func (r *RcPtr) clone(in *Interp, pos syntax.Pos) Value {
	r.b.strong++
	return nativeV(&RcPtr{b: r.b, arc: r.arc})
}

func (r *RcPtr) needsDrop(in *Interp, depth int) bool { return !r.dead }

func (r *RcPtr) drop(in *Interp) {
	if r.dead {
		return
	}
	r.dead = true
	r.b.strong--
	if r.b.strong == 0 {
		in.dropValue(r.b.val)
	}
}

func (r *RcPtr) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	in.debug(sb, r.b.val, st, pos)
}

func (r *RcPtr) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	return in.valEq(r.b.val, peelPointers(other), pos), true
}

func (r *RcPtr) cmp(in *Interp, other Value, pos syntax.Pos) (int, bool) {
	return in.valCmp(r.b.val, peelPointers(other), pos)
}

func (r *RcPtr) valueTy(in *Interp) *Ty {
	return defTy(nativeDefs[r.TypeName()], in.valueTy(r.b.val))
}

func (r *RcPtr) coerceElems(in *Interp, t *Ty) {
	if t.known() && len(t.Args) > 0 {
		r.b.val = in.coerce(r.b.val, t.Args[0])
	}
}

// peelPointers strips references and smart-pointer wrappers.
func peelPointers(v Value) Value {
	for {
		v = unwrapRefs(v)
		if v.T == VNative {
			if d, ok := v.R.(derefer); ok {
				v = *d.derefPlace()
				continue
			}
		}
		return v
	}
}

func asRc(v Value) *RcPtr {
	v = unwrapRefs(v)
	for v.T == VNative {
		switch r := v.R.(type) {
		case *RcPtr:
			return r
		case *ManuallyDropObj:
			// `&ManuallyDrop<Arc<W>>` deref-coerced to `&Arc<W>` (tokio's
			// wake_by_ref_arc_raw).
			v = unwrapRefs(r.val)
			continue
		}
		panic(&CompileError{Msg: "expected an Rc/Arc argument"})
	}
	panic(&CompileError{Msg: "expected an Rc/Arc argument"})
}

// rcPlace returns the place holding an Rc handle behind `&mut Rc<T>`.
func rcPlace(v Value) *Value {
	p := &v
	for p.T == VRef {
		p = p.Ref()
	}
	return p
}

var rcAssocFns = map[string]NativeFn{
	"new": func(in *Interp, args []Value, want *Ty) Value {
		arc := want.known() && want.Def.Name == "Arc"
		return nativeV(&RcPtr{b: &rcInner{val: coerceArg(in, args[0], want), strong: 1}, arc: arc})
	},
	"from": func(in *Interp, args []Value, want *Ty) Value {
		arc := want.known() && want.Def.Name == "Arc"
		v := args[0]
		if v.T == VString {
			v = strV(v.Str())
		}
		// `Arc::<[u8]>::from(&*repr)`: the Rc owns a copy of the elements.
		if dv := deref(v); dv.T == VSlice || (v.T == VRef && dv.T == VArray) {
			v = sliceV(append([]Value(nil), dv.List().E...), false)
		}
		return nativeV(&RcPtr{b: &rcInner{val: v, strong: 1}, arc: arc})
	},
	"default": func(in *Interp, args []Value, want *Ty) Value {
		arc := want.known() && want.Def.Name == "Arc"
		return nativeV(&RcPtr{b: &rcInner{val: in.defaultFor(want.arg(0), syntax.Pos{}), strong: 1}, arc: arc})
	},
	"new_cyclic": func(in *Interp, args []Value, want *Ty) Value {
		arc := want.known() && want.Def.Name == "Arc"
		b := &rcInner{weak: 1}
		w := &WeakPtr{b: b, arc: arc}
		v := in.callValue(args[0], []Value{refTo(nativeV(w))}, nil, syntax.Pos{})
		b.val = v
		b.strong = 1
		return nativeV(&RcPtr{b: b, arc: arc})
	},
	"clone": func(in *Interp, args []Value, want *Ty) Value {
		return asRc(args[0]).clone(in, syntax.Pos{})
	},
	"strong_count": func(in *Interp, args []Value, want *Ty) Value {
		return usizeV(asRc(args[0]).b.strong)
	},
	"weak_count": func(in *Interp, args []Value, want *Ty) Value {
		return usizeV(asRc(args[0]).b.weak)
	},
	"downgrade": func(in *Interp, args []Value, want *Ty) Value {
		r := asRc(args[0])
		r.b.weak++
		return nativeV(&WeakPtr{b: r.b, arc: r.arc})
	},
	"ptr_eq": func(in *Interp, args []Value, want *Ty) Value {
		return boolV(asRc(args[0]).b == asRc(args[1]).b)
	},
	"as_ptr": func(in *Interp, args []Value, want *Ty) Value {
		return rawRcPtr(asRc(args[0]))
	},
	// `Arc::into_raw(a)`: the handle is given up without touching the count.
	"into_raw": func(in *Interp, args []Value, want *Ty) Value {
		r := asRc(args[0])
		r.dead = true
		return rawRcPtr(r)
	},
	"from_raw": func(in *Interp, args []Value, want *Ty) Value {
		r := rcFromRaw(args[0])
		return nativeV(&RcPtr{b: r.b, arc: r.arc})
	},
	"increment_strong_count": func(in *Interp, args []Value, want *Ty) Value {
		rcFromRaw(args[0]).b.strong++
		return unitV
	},
	"decrement_strong_count": func(in *Interp, args []Value, want *Ty) Value {
		r := rcFromRaw(args[0])
		in.dropValue(nativeV(&RcPtr{b: r.b, arc: r.arc}))
		return unitV
	},
	"try_unwrap": func(in *Interp, args []Value, want *Ty) Value {
		r := asRc(args[0])
		if r.b.strong != 1 || r.dead {
			return errV2(args[0])
		}
		r.dead = true
		r.b.strong = 0
		return okV(r.b.val)
	},
	"into_inner": func(in *Interp, args []Value, want *Ty) Value {
		r := asRc(args[0])
		if r.b.strong != 1 || r.dead {
			in.dropValue(args[0])
			return noneV()
		}
		r.dead = true
		r.b.strong = 0
		return someV(r.b.val)
	},
	"unwrap_or_clone": func(in *Interp, args []Value, want *Ty) Value {
		r := asRc(args[0])
		if r.b.strong == 1 && !r.dead {
			r.dead = true
			r.b.strong = 0
			return r.b.val
		}
		v := in.cloneValue(r.b.val, syntax.Pos{})
		in.dropValue(args[0])
		return v
	},
	"get_mut": func(in *Interp, args []Value, want *Ty) Value {
		r := asRc(args[0])
		if r.b.strong != 1 || r.b.weak != 0 {
			return noneV()
		}
		return someV(refV(&r.b.val, true))
	},
	"make_mut": func(in *Interp, args []Value, want *Ty) Value {
		p := rcPlace(args[0])
		r := p.R.(*RcPtr)
		if r.b.strong != 1 {
			nb := &rcInner{val: in.cloneValue(r.b.val, syntax.Pos{}), strong: 1}
			r.drop(in)
			*p = nativeV(&RcPtr{b: nb, arc: r.arc})
			return refV(&nb.val, true)
		}
		if r.b.weak > 0 {
			// Disassociate the Weak pointers: move the value to a fresh allocation.
			nb := &rcInner{val: r.b.val, strong: 1}
			r.b.strong = 0
			r.dead = true
			*p = nativeV(&RcPtr{b: nb, arc: r.arc})
			return refV(&nb.val, true)
		}
		return refV(&r.b.val, true)
	},
}

// WeakPtr is Weak<T>. A nil b is the dangling Weak::new().
type WeakPtr struct {
	b    *rcInner
	arc  bool
	dead bool
}

func (*WeakPtr) TypeName() string { return "Weak" }

func (w *WeakPtr) strongCount() int {
	if w.b == nil {
		return 0
	}
	return w.b.strong
}

func (w *WeakPtr) weakCount() int {
	if w.b == nil || w.b.strong == 0 {
		return 0
	}
	return w.b.weak
}

func (w *WeakPtr) clone(in *Interp, pos syntax.Pos) Value {
	if w.b != nil {
		w.b.weak++
	}
	return nativeV(&WeakPtr{b: w.b, arc: w.arc})
}

func (w *WeakPtr) needsDrop(in *Interp, depth int) bool { return !w.dead && w.b != nil }

func (w *WeakPtr) drop(in *Interp) {
	if w.dead || w.b == nil {
		return
	}
	w.dead = true
	w.b.weak--
}

func (*WeakPtr) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("(Weak)")
}

func asWeak(v Value) *WeakPtr {
	v = unwrapRefs(v)
	return v.R.(*WeakPtr)
}

// ---------------------------------------------------------------------------
// Cell

// CellObj is Cell<T>. When place is non-nil (Cell::from_mut,
// as_slice_of_cells, as_array_of_cells), it aliases that place in-place.
type CellObj struct {
	val   Value
	place *Value
}

func (c *CellObj) ptr() *Value {
	if c.place != nil {
		return c.place
	}
	return &c.val
}

func (*CellObj) TypeName() string { return "Cell" }

func (c *CellObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	debugStructLike(in, sb, st, pos, "Cell", []string{"value"}, []Value{*c.ptr()})
}

func (c *CellObj) clone(in *Interp, pos syntax.Pos) Value {
	return nativeV(&CellObj{val: in.cloneValue(*c.ptr(), pos)})
}

func (c *CellObj) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(other).R.(*CellObj)
	if !ok {
		return false, false
	}
	return in.valEq(*c.ptr(), *o.ptr(), pos), true
}

func (c *CellObj) cmp(in *Interp, other Value, pos syntax.Pos) (int, bool) {
	o, ok := unwrapRefs(other).R.(*CellObj)
	if !ok {
		return 0, false
	}
	return in.valCmp(*c.ptr(), *o.ptr(), pos)
}

func (c *CellObj) coerceElems(in *Interp, t *Ty) {
	if t.known() && len(t.Args) > 0 {
		p := c.ptr()
		*p = in.coerce(*p, t.Args[0])
	}
}

func (c *CellObj) valueTy(in *Interp) *Ty {
	return defTy(nativeDefs["Cell"], in.valueTy(*c.ptr()))
}

func (c *CellObj) needsDrop(in *Interp, depth int) bool {
	if c.place != nil {
		return false
	}
	return in.needsDrop(c.val, depth+1)
}
func (c *CellObj) drop(in *Interp) {
	if c.place != nil {
		return
	}
	in.dropValue(c.val)
}

// debugStructLike renders `Name { field: value, .. }` the way derive(Debug)
// does (honouring {:#?}).
func debugStructLike(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos, name string, fields []string, vals []Value) {
	fs := make([]FieldDef, len(fields))
	for i, f := range fields {
		fs[i].Name = f
	}
	in.debugFields(sb, name, syntax.NamedFields, fs, vals, st, pos)
}

// ---------------------------------------------------------------------------
// RefCell

// RefCellObj is RefCell<T>. readers/writer count the *live named* borrows
// (see RefGuard).
type RefCellObj struct {
	val     Value
	readers int
	writer  bool
}

func (*RefCellObj) TypeName() string { return "RefCell" }

func (c *RefCellObj) checkMut(in *Interp, pos syntax.Pos) {
	if c.writer || c.readers > 0 {
		in.panicf(pos, "RefCell already borrowed")
	}
}

func (c *RefCellObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	if c.writer {
		sb.WriteString("RefCell { value: <borrowed> }")
		return
	}
	debugStructLike(in, sb, st, pos, "RefCell", []string{"value"}, []Value{c.val})
}

func (c *RefCellObj) clone(in *Interp, pos syntax.Pos) Value {
	return nativeV(&RefCellObj{val: in.cloneValue(c.val, pos)})
}

func (c *RefCellObj) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(other).R.(*RefCellObj)
	if !ok {
		return false, false
	}
	return in.valEq(c.val, o.val, pos), true
}

func (c *RefCellObj) cmp(in *Interp, other Value, pos syntax.Pos) (int, bool) {
	o, ok := unwrapRefs(other).R.(*RefCellObj)
	if !ok {
		return 0, false
	}
	return in.valCmp(c.val, o.val, pos)
}

func (c *RefCellObj) coerceElems(in *Interp, t *Ty) {
	if t.known() && len(t.Args) > 0 {
		c.val = in.coerce(c.val, t.Args[0])
	}
}

func (c *RefCellObj) valueTy(in *Interp) *Ty {
	return defTy(nativeDefs["RefCell"], in.valueTy(c.val))
}

func (c *RefCellObj) needsDrop(in *Interp, depth int) bool { return in.needsDrop(c.val, depth+1) }
func (c *RefCellObj) drop(in *Interp)                      { in.dropValue(c.val) }

// RefGuard is Ref<T> / RefMut<T>.
//
// The interpreter has no temporary-lifetime machinery, so a guard counts as
// a live borrow only once it is bound to a variable (the binding's drop
// registration calls needsDrop, which takes the borrow) and stops counting
// when that binding is dropped. Guards used as temporaries never conflict,
// but creating a borrow that conflicts with a live named guard panics with
// rustc's messages.
type RefGuard struct {
	c     *RefCellObj
	place *Value
	mut   bool
	state uint8 // 0 fresh, 1 holding a borrow, 2 released
}

func (g *RefGuard) TypeName() string {
	if g.mut {
		return "RefMut"
	}
	return "Ref"
}

func (g *RefGuard) derefPlace() *Value { return g.place }

func (g *RefGuard) needsDrop(in *Interp, depth int) bool {
	if g.state == 0 {
		g.state = 1
		if g.mut {
			g.c.writer = true
		} else {
			g.c.readers++
		}
	}
	return g.state == 1
}

func (g *RefGuard) drop(in *Interp) {
	if g.state == 1 {
		if g.mut {
			g.c.writer = false
		} else {
			g.c.readers--
		}
	}
	g.state = 2
}

func (g *RefGuard) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	in.debug(sb, *g.place, st, pos)
}

func (g *RefGuard) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	return in.valEq(*g.place, peelPointers(other), pos), true
}

func (g *RefGuard) cmp(in *Interp, other Value, pos syntax.Pos) (int, bool) {
	return in.valCmp(*g.place, peelPointers(other), pos)
}

func asGuard(v Value) *RefGuard {
	v = unwrapRefs(v)
	return v.R.(*RefGuard)
}

// BorrowErr is BorrowError / BorrowMutError.
type BorrowErr struct{ mut bool }

func (e *BorrowErr) TypeName() string {
	if e.mut {
		return "BorrowMutError"
	}
	return "BorrowError"
}

func (e *BorrowErr) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	if e.mut {
		pad(sb, "RefCell already borrowed", st, '<')
	} else {
		pad(sb, "RefCell already mutably borrowed", st, '<')
	}
}

func (e *BorrowErr) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString(e.TypeName())
}

// ---------------------------------------------------------------------------
// OnceCell / OnceLock / LazyCell / LazyLock

// OnceObj is OnceCell<T> or OnceLock<T>.
type OnceObj struct {
	name string
	val  Value
	set  bool
}

func (o *OnceObj) TypeName() string { return o.name }

func (o *OnceObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString(o.name)
	sb.WriteString("(")
	if o.set {
		in.debug(sb, o.val, st, pos)
	} else {
		sb.WriteString("<uninit>")
	}
	sb.WriteString(")")
}

func (o *OnceObj) needsDrop(in *Interp, depth int) bool { return o.set && in.needsDrop(o.val, depth+1) }
func (o *OnceObj) drop(in *Interp) {
	if o.set {
		in.dropValue(o.val)
	}
}

func (o *OnceObj) clone(in *Interp, pos syntax.Pos) Value {
	if !o.set {
		return nativeV(&OnceObj{name: o.name})
	}
	return nativeV(&OnceObj{name: o.name, val: in.cloneValue(o.val, pos), set: true})
}

func (o *OnceObj) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	p, ok := unwrapRefs(other).R.(*OnceObj)
	if !ok {
		return false, false
	}
	if !o.set || !p.set {
		return o.set == p.set, true
	}
	return in.valEq(o.val, p.val, pos), true
}

// LazyObj is LazyCell<T> / LazyLock<T>: initialised on first access.
type LazyObj struct {
	name string
	f    Value
	val  Value
	done bool
	in   *Interp
}

func (l *LazyObj) TypeName() string { return l.name }

func (l *LazyObj) derefPlace() *Value {
	if !l.done {
		l.val = l.in.callValue(l.f, nil, nil, syntax.Pos{})
		l.done = true
	}
	return &l.val
}

func (l *LazyObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString(l.name)
	sb.WriteString("(")
	if l.done {
		in.debug(sb, l.val, st, pos)
	} else {
		sb.WriteString("<uninit>")
	}
	sb.WriteString(")")
}

// needsDropTracking reports whether a program uses types whose behaviour
// depends on drop glue (reference counts, borrow guards, channel
// disconnection, lock guards, buffered writers).
func needsDropTracking(src string) bool {
	for _, kw := range []string{"Rc", "Arc", "RefCell", "Mutex", "RwLock", "mpsc", "Condvar", "BufWriter", "LazyLock", "Barrier"} {
		if strings.Contains(src, kw) {
			return true
		}
	}
	return false
}
