// Package interp executes Rust programs parsed by package syntax.
package interp

import (
	"math"
	"math/big"
	"unsafe"
)

// VK is the dynamic kind of a Value.
type VK uint8

const (
	VUnit   VK = iota // ()
	VBool             // N: 0/1
	VChar             // N: code point
	VInt              // K: IntKind, N: bits (sign-extended for signed), R: *big.Int for 128-bit
	VFloat            // K: FloatKind, N: float64 bits
	VStr              // &str: R string
	VString           // String: R *StrBuf
	VTuple            // R *List
	VArray            // [T; N]: R *List
	VVec              // Vec<T>: R *List
	VSlice            // &[T] / &mut [T]: R *List aliasing the backing storage; K=1 when mutable
	VStruct           // R *Struct
	VEnum             // R *Enum
	VRef              // R *Value (place); K=1 when mutable
	VBox              // R *Box
	VFn               // R *Callable
	VNative           // R Native
	VPtr              // raw pointer: R *Value (may be nil)
)

// Value is a Rust value. Scalars live inline; aggregates and heap data are
// referenced through R.
type Value struct {
	T VK
	K uint8
	N uint64
	R any
}

// IntKind identifies an integer type.
type IntKind uint8

const (
	IUnk IntKind = iota // unsuffixed literal not yet constrained
	I8
	I16
	I32
	I64
	I128
	Isize
	U8
	U16
	U32
	U64
	U128
	Usize
)

var intKindNames = [...]string{"{integer}", "i8", "i16", "i32", "i64", "i128", "isize", "u8", "u16", "u32", "u64", "u128", "usize"}

func (k IntKind) String() string { return intKindNames[k] }

func (k IntKind) Signed() bool { return k <= Isize }

func (k IntKind) Bits() uint {
	switch k {
	case I8, U8:
		return 8
	case I16, U16:
		return 16
	case I32, U32:
		return 32
	case I128, U128:
		return 128
	}
	return 64
}

func intKindByName(s string) (IntKind, bool) {
	for i, n := range intKindNames {
		if n == s && i > 0 {
			return IntKind(i), true
		}
	}
	return 0, false
}

// FloatKind identifies a float type.
const (
	FUnk uint8 = iota
	F32
	F64
)

// List is the backing store of tuples, arrays, vectors and slices.
type List struct {
	E []Value
	// Elem is the declared element type of a Vec/array when known, so that
	// empty or literal-only containers keep their type.
	Elem *Ty
	// Base and Off locate a slice view (`&v[lo..hi]`) in the list it was
	// taken from (nil Base: the list is its own allocation), so its address
	// is Base's plus Off elements.
	Base *List
	Off  int
	// RawLen is the length of a raw slice pointer made from a null or
	// dangling pointer (`ptr::slice_from_raw_parts(0 as *const u8, len)`),
	// where E is nil because no backing storage is allocated.
	RawLen uint64
}

// root returns the allocation l views and l's element offset in it.
func (l *List) root() (*List, int) {
	if l.Base != nil {
		return l.Base, l.Off
	}
	return l, 0
}

// StrBuf is the heap buffer of a String.
type StrBuf struct {
	B []byte
}

// Struct is a struct value.
type Struct struct {
	Def *TypeDef
	F   []Value
	// Ty is the full type when it carries generic arguments the fields cannot
	// reveal (const generics: `FooType::<3> {}`).
	Ty *Ty
}

// Enum is an enum value.
type Enum struct {
	Def *TypeDef
	V   int // variant index
	F   []Value
	// Ty is the declared type when known (e.g. `let x: Option<u8> = None`).
	Ty *Ty
}

// Box is a Box<T>.
type Box struct {
	V Value
	// dynAny marks a Box<dyn Any>, whose Debug is `Any { .. }`.
	dynAny bool
	// Ty records the trait-object type when coerced/cast to `Box<dyn Trait>` (non-Any).
	Ty *Ty
}

// Native is implemented by runtime-provided heap objects (collections,
// smart pointers, iterators, formatters, ...).
type Native interface {
	TypeName() string
}

// ---------------------------------------------------------------------------
// Constructors

var unitV = Value{T: VUnit}

func boolV(b bool) Value {
	if b {
		return Value{T: VBool, N: 1}
	}
	return Value{T: VBool}
}

func charV(r rune) Value { return Value{T: VChar, N: uint64(r)} }

func intV(k IntKind, v int64) Value {
	if k == I128 || k == U128 {
		return bigV(k, big.NewInt(v))
	}
	return Value{T: VInt, K: uint8(k), N: uint64(v)}
}

func uintV(k IntKind, v uint64) Value {
	if k == I128 || k == U128 {
		return bigV(k, new(big.Int).SetUint64(v))
	}
	return Value{T: VInt, K: uint8(k), N: v}
}

func usizeV(n int) Value { return Value{T: VInt, K: uint8(Usize), N: uint64(n)} }
func i32V(n int64) Value { return Value{T: VInt, K: uint8(I32), N: uint64(n)} }

func bigV(k IntKind, b *big.Int) Value { return Value{T: VInt, K: uint8(k), R: b} }

func floatV(k uint8, f float64) Value {
	if k == F32 {
		f = float64(float32(f))
	}
	return Value{T: VFloat, K: k, N: math.Float64bits(f)}
}

func strV(s string) Value     { return Value{T: VStr, R: s} }
func stringV(s string) Value  { return Value{T: VString, R: &StrBuf{B: []byte(s)}} }
func stringBV(b []byte) Value { return Value{T: VString, R: &StrBuf{B: b}} }
func tupleV(e ...Value) Value {
	if len(e) == 0 {
		return unitV
	}
	return Value{T: VTuple, R: &List{E: e}}
}
func vecV(e []Value) Value   { return Value{T: VVec, R: &List{E: e}} }
func arrayV(e []Value) Value { return Value{T: VArray, R: &List{E: e}} }
func sliceV(e []Value, mut bool) Value {
	v := Value{T: VSlice, R: &List{E: e}}
	if mut {
		v.K = 1
	}
	return v
}

// refDynAny in a VRef's N marks a `&dyn Any` (`&(dyn Any + Send)`), whose
// Debug is `Any { .. }`.
const refDynAny = 1

func refV(p *Value, mut bool) Value {
	v := Value{T: VRef, R: p}
	if mut {
		v.K = 1
	}
	return v
}
func boxV(v Value) Value     { return Value{T: VBox, R: &Box{V: v}} }
func nativeV(n Native) Value { return Value{T: VNative, R: n} }
func fnV(c *Callable) Value  { return Value{T: VFn, R: c} }

// ---------------------------------------------------------------------------
// Accessors

func (v Value) Bool() bool      { return v.N != 0 }
func (v Value) Char() rune      { return rune(v.N) }
func (v Value) IK() IntKind     { return IntKind(v.K) }
func (v Value) Float() float64  { return math.Float64frombits(v.N) }
func (v Value) List() *List     { return v.R.(*List) }
func (v Value) Struct() *Struct { return v.R.(*Struct) }
func (v Value) Enum() *Enum     { return v.R.(*Enum) }

// Ref returns the place a reference or raw pointer points to.
func (v Value) Ref() *Value {
	if p, ok := v.R.(*Value); ok {
		return p
	}
	if ep, ok := v.R.(*ElemPtr); ok {
		return ep.place()
	}
	return nil
}
func (v Value) StrBuf() *StrBuf { return v.R.(*StrBuf) }

// Str returns the text of a &str or String without copying.
func (v Value) Str() string {
	switch v.T {
	case VStr:
		return v.R.(string)
	case VString:
		b := v.R.(*StrBuf).B
		if len(b) == 0 {
			return ""
		}
		return unsafe.String(&b[0], len(b))
	case VRef:
		return v.Ref().Str()
	case VBox:
		return v.R.(*Box).V.Str()
	}
	panic("Str on non-string value")
}

// Int64 returns an integer value as int64 (wrapping for 128-bit).
func (v Value) Int64() int64 {
	if b, ok := v.R.(*big.Int); ok {
		if b.IsInt64() {
			return b.Int64()
		}
		return int64(b.Uint64())
	}
	return int64(v.N)
}

// Big returns an integer value as a big.Int.
func (v Value) Big() *big.Int {
	if b, ok := v.R.(*big.Int); ok {
		return b
	}
	if v.IK().Signed() || v.IK() == IUnk {
		return big.NewInt(int64(v.N))
	}
	return new(big.Int).SetUint64(v.N)
}

// Int returns an integer value as a Go int (used for indices and lengths).
func (v Value) Int() int { return int(v.Int64()) }

// deref follows references, boxes and smart pointers (Rc, guards) to the
// underlying value.
func deref(v Value) Value {
	for {
		switch v.T {
		case VRef:
			v = *v.Ref()
		case VBox:
			v = v.R.(*Box).V
		case VNative:
			d, ok := v.R.(derefer)
			if !ok {
				return v
			}
			v = *d.derefPlace()
		default:
			return v
		}
	}
}

// copyVal duplicates the inline storage of value-semantic aggregates so that
// a copy or move out of a place does not alias it. Heap-owning values
// (Vec, String, Box, natives) are shared: a moved-from place is never read
// again in a valid program.
func copyVal(v Value) Value {
	switch v.T {
	case VTuple, VArray:
		src := v.R.(*List).E
		e := make([]Value, len(src))
		for i, x := range src {
			e[i] = copyVal(x)
		}
		v.R = &List{E: e, Elem: v.R.(*List).Elem}
	case VStruct:
		s := v.R.(*Struct)
		if len(s.F) == 0 {
			return v
		}
		f := make([]Value, len(s.F))
		for i, x := range s.F {
			f[i] = copyVal(x)
		}
		v.R = &Struct{Def: s.Def, F: f, Ty: s.Ty}
	case VEnum:
		en := v.R.(*Enum)
		if len(en.F) == 0 {
			return v
		}
		f := make([]Value, len(en.F))
		for i, x := range en.F {
			f[i] = copyVal(x)
		}
		v.R = &Enum{Def: en.Def, V: en.V, F: f, Ty: en.Ty}
	}
	return v
}
