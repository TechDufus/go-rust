package interp

import (
	"math"
	"math/big"
	"math/bits"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// ---------------------------------------------------------------------------
// Integer representation helpers

var (
	big1    = big.NewInt(1)
	two128  = new(big.Int).Lsh(big1, 128)
	two127  = new(big.Int).Lsh(big1, 127)
	maxU128 = new(big.Int).Sub(two128, big1)
	maxI128 = new(big.Int).Sub(two127, big1)
	minI128 = new(big.Int).Neg(two127)
	two64   = new(big.Int).Lsh(big1, 64)
	maskU64 = new(big.Int).Sub(two64, big1)
)

func newBigInt(s string, base int) (*big.Int, bool) {
	return new(big.Int).SetString(s, base)
}

// truncInt builds a value of kind k from the low bits of u.
func truncInt(k IntKind, u uint64) Value {
	switch k {
	case I8:
		u = uint64(int64(int8(u)))
	case I16:
		u = uint64(int64(int16(u)))
	case I32:
		u = uint64(int64(int32(u)))
	case U8:
		u = uint64(uint8(u))
	case U16:
		u = uint64(uint16(u))
	case U32:
		u = uint64(uint32(u))
	case I128, U128:
		if k == I128 {
			return bigV(k, big.NewInt(int64(u)))
		}
		return bigV(k, new(big.Int).SetUint64(u))
	}
	return Value{T: VInt, K: uint8(k), N: u}
}

// normBig wraps b into the range of kind k.
func normBig(k IntKind, b *big.Int) Value {
	switch k {
	case I128:
		r := new(big.Int).Mod(b, two128)
		if r.Cmp(two127) >= 0 {
			r.Sub(r, two128)
		}
		return bigV(k, r)
	case U128:
		return bigV(k, new(big.Int).Mod(b, two128))
	}
	low := new(big.Int).And(b, maskU64) // And on negative uses two's complement
	return truncInt(k, low.Uint64())
}

// lowBits returns the low 64 bits of an integer value.
func lowBits(v Value) uint64 {
	if b, ok := v.R.(*big.Int); ok {
		return new(big.Int).And(b, maskU64).Uint64()
	}
	return v.N
}

// castInt converts an integer to kind k with `as` semantics.
func castInt(v Value, k IntKind) Value {
	if IntKind(v.K) == k {
		return v
	}
	if k == I128 || k == U128 {
		return normBig(k, v.Big())
	}
	return truncInt(k, lowBits(v))
}

func intMin(k IntKind) *big.Int {
	switch k {
	case I8:
		return big.NewInt(math.MinInt8)
	case I16:
		return big.NewInt(math.MinInt16)
	case I32:
		return big.NewInt(math.MinInt32)
	case I64, Isize, IUnk:
		return big.NewInt(math.MinInt64)
	case I128:
		return minI128
	}
	return new(big.Int)
}

func intMax(k IntKind) *big.Int {
	switch k {
	case I8:
		return big.NewInt(math.MaxInt8)
	case I16:
		return big.NewInt(math.MaxInt16)
	case I32:
		return big.NewInt(math.MaxInt32)
	case I64, Isize, IUnk:
		return big.NewInt(math.MaxInt64)
	case I128:
		return maxI128
	case U8:
		return big.NewInt(math.MaxUint8)
	case U16:
		return big.NewInt(math.MaxUint16)
	case U32:
		return big.NewInt(math.MaxUint32)
	case U64, Usize:
		return new(big.Int).SetUint64(math.MaxUint64)
	}
	return maxU128
}

func bigFits(k IntKind, b *big.Int) bool {
	return b.Cmp(intMin(k)) >= 0 && b.Cmp(intMax(k)) <= 0
}

// fromBig builds a value of kind k from b, which must fit.
func fromBig(k IntKind, b *big.Int) Value {
	if k == I128 || k == U128 {
		return bigV(k, b)
	}
	if k.Signed() || k == IUnk {
		return Value{T: VInt, K: uint8(k), N: uint64(b.Int64())}
	}
	return Value{T: VInt, K: uint8(k), N: b.Uint64()}
}

func fitsI64(k IntKind, r int64) bool {
	switch k {
	case I8:
		return r >= math.MinInt8 && r <= math.MaxInt8
	case I16:
		return r >= math.MinInt16 && r <= math.MaxInt16
	case I32:
		return r >= math.MinInt32 && r <= math.MaxInt32
	}
	return true
}

func fitsU64(k IntKind, r uint64) bool {
	switch k {
	case U8:
		return r <= math.MaxUint8
	case U16:
		return r <= math.MaxUint16
	case U32:
		return r <= math.MaxUint32
	}
	return true
}

// unifyNum gives untyped numeric literals the type of their partner.
func unifyNum(a, b Value) (Value, Value) {
	if a.T == VInt && b.T == VInt && a.K != b.K {
		if a.K == uint8(IUnk) {
			a = castInt(a, IntKind(b.K))
		} else if b.K == uint8(IUnk) {
			b = castInt(b, IntKind(a.K))
		}
	}
	if a.T == VFloat && b.T == VFloat && a.K != b.K {
		if a.K == FUnk {
			a = floatV(b.K, a.Float())
		} else if b.K == FUnk {
			b = floatV(a.K, b.Float())
		}
	}
	return a, b
}

var opVerb = map[string]string{
	"+": "add", "-": "subtract", "*": "multiply", "/": "divide", "%": "calculate the remainder",
	"<<": "shift left", ">>": "shift right",
}

func isPrimitiveArith(v Value) bool { return v.T == VInt || v.T == VFloat || v.T == VBool }

// binaryArith applies an arithmetic or bitwise operator to primitives.
func (in *Interp) binaryArith(op string, a, b Value, pos syntax.Pos) Value {
	if a.T == VInt && b.T == VInt && (op == "<<" || op == ">>") {
		return in.shift(op, a, b, pos)
	}
	a, b = unifyNum(a, b)
	switch {
	case a.T == VInt && b.T == VInt:
		r, overflow, msg := intOp(op, a, b)
		if msg != "" {
			in.panicf(pos, "%s", msg)
		}
		if overflow {
			in.panicf(pos, "attempt to %s with overflow", opVerb[op])
		}
		return r
	case a.T == VFloat && b.T == VFloat:
		x, y := a.Float(), b.Float()
		var r float64
		switch op {
		case "+":
			r = x + y
		case "-":
			r = x - y
		case "*":
			r = x * y
		case "/":
			r = x / y
		case "%":
			r = math.Mod(x, y)
		default:
			fail(pos, "no implementation for `{float} %s {float}`", op)
		}
		k := a.K
		if k == FUnk {
			k = b.K
		}
		return floatV(k, r)
	case a.T == VBool && b.T == VBool:
		switch op {
		case "&":
			return boolV(a.N&b.N != 0)
		case "|":
			return boolV(a.N|b.N != 0)
		case "^":
			return boolV(a.N^b.N != 0)
		}
	}
	fail(pos, "cannot apply binary operator `%s` to %s and %s", op, in.typeName(a), in.typeName(b))
	return unitV
}

// intOp computes op on two integers of the same kind. It reports overflow
// and division errors; the returned value is the wrapped result.
func intOp(op string, a, b Value) (r Value, overflow bool, errMsg string) {
	k := IntKind(a.K)
	if k == IUnk {
		k = IntKind(b.K)
	}
	if k == I128 || k == U128 {
		return bigOp(op, k, a.Big(), b.Big())
	}
	if k.Signed() || k == IUnk {
		x, y := int64(a.N), int64(b.N)
		var res int64
		switch op {
		case "+":
			res = x + y
			overflow = (x >= 0) == (y >= 0) && (res >= 0) != (x >= 0)
		case "-":
			res = x - y
			overflow = (x >= 0) != (y >= 0) && (res >= 0) != (x >= 0)
		case "*":
			hi, lo := bits.Mul64(uint64(absI64(x)), uint64(absI64(y)))
			res = x * y
			neg := (x < 0) != (y < 0)
			if hi != 0 || (lo > math.MaxInt64 && !(neg && lo == 1<<63)) {
				overflow = true
			}
		case "/":
			if y == 0 {
				return a, false, "attempt to divide by zero"
			}
			if y == -1 && x == minOf(k) {
				return a, false, "attempt to divide with overflow"
			}
			res = x / y
		case "%":
			if y == 0 {
				return a, false, "attempt to calculate the remainder with a divisor of zero"
			}
			if y == -1 && x == minOf(k) {
				return a, false, "attempt to calculate the remainder with overflow"
			}
			res = x % y
		case "&":
			res = x & y
		case "|":
			res = x | y
		case "^":
			res = x ^ y
		default:
			return a, false, "unsupported operator " + op
		}
		if !overflow && !fitsI64(k, res) {
			overflow = true
		}
		return truncInt(k, uint64(res)), overflow, ""
	}
	x, y := a.N, b.N
	var res uint64
	switch op {
	case "+":
		var c uint64
		res, c = bits.Add64(x, y, 0)
		overflow = c != 0
	case "-":
		var c uint64
		res, c = bits.Sub64(x, y, 0)
		overflow = c != 0
	case "*":
		var hi uint64
		hi, res = bits.Mul64(x, y)
		overflow = hi != 0
	case "/":
		if y == 0 {
			return a, false, "attempt to divide by zero"
		}
		res = x / y
	case "%":
		if y == 0 {
			return a, false, "attempt to calculate the remainder with a divisor of zero"
		}
		res = x % y
	case "&":
		res = x & y
	case "|":
		res = x | y
	case "^":
		res = x ^ y
	default:
		return a, false, "unsupported operator " + op
	}
	if !overflow && !fitsU64(k, res) {
		overflow = true
	}
	return truncInt(k, res), overflow, ""
}

func absI64(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

func minOf(k IntKind) int64 {
	switch k {
	case I8:
		return math.MinInt8
	case I16:
		return math.MinInt16
	case I32:
		return math.MinInt32
	}
	return math.MinInt64
}

func bigOp(op string, k IntKind, x, y *big.Int) (Value, bool, string) {
	r := new(big.Int)
	switch op {
	case "+":
		r.Add(x, y)
	case "-":
		r.Sub(x, y)
	case "*":
		r.Mul(x, y)
	case "/":
		if y.Sign() == 0 {
			return Value{}, false, "attempt to divide by zero"
		}
		r.Quo(x, y)
	case "%":
		if y.Sign() == 0 {
			return Value{}, false, "attempt to calculate the remainder with a divisor of zero"
		}
		r.Rem(x, y)
	case "&":
		r.And(x, y)
	case "|":
		r.Or(x, y)
	case "^":
		r.Xor(x, y)
	default:
		return Value{}, false, "unsupported operator " + op
	}
	if !bigFits(k, r) {
		return normBig(k, r), true, ""
	}
	return bigV(k, r), false, ""
}

// exactInt computes the mathematically exact result of op (for checked,
// wrapping, saturating and overflowing arithmetic).
func exactInt(op string, a, b Value) (*big.Int, string) {
	x, y := a.Big(), b.Big()
	r := new(big.Int)
	switch op {
	case "+":
		r.Add(x, y)
	case "-":
		r.Sub(x, y)
	case "*":
		r.Mul(x, y)
	case "/":
		if y.Sign() == 0 {
			return nil, "attempt to divide by zero"
		}
		r.Quo(x, y)
	case "%":
		if y.Sign() == 0 {
			return nil, "attempt to calculate the remainder with a divisor of zero"
		}
		r.Rem(x, y)
	case "pow":
		r.Exp(x, y, nil)
	}
	return r, ""
}

func (in *Interp) shift(op string, a, b Value, pos syntax.Pos) Value {
	r, overflow := shiftOp(op, a, b)
	if overflow {
		in.panicf(pos, "attempt to %s with overflow", opVerb[op])
	}
	return r
}

func shiftOp(op string, a, b Value) (Value, bool) {
	k := IntKind(a.K)
	width := k.Bits()
	n := b.Int64()
	overflow := n < 0 || uint64(n) >= uint64(width)
	s := uint(uint64(n) % uint64(width))
	if k == I128 || k == U128 {
		x := a.Big()
		if op == "<<" {
			return normBig(k, new(big.Int).Lsh(x, s)), overflow
		}
		return bigV(k, new(big.Int).Rsh(x, s)), overflow
	}
	if op == "<<" {
		return truncInt(k, a.N<<s), overflow
	}
	if k.Signed() || k == IUnk {
		return truncInt(k, uint64(int64(a.N)>>s)), overflow
	}
	return truncInt(k, a.N>>s), overflow
}

// ---------------------------------------------------------------------------
// Binary expressions

var opTraits = map[string][2]string{
	"+": {"Add", "add"}, "-": {"Sub", "sub"}, "*": {"Mul", "mul"}, "/": {"Div", "div"},
	"%": {"Rem", "rem"}, "&": {"BitAnd", "bitand"}, "|": {"BitOr", "bitor"},
	"^": {"BitXor", "bitxor"}, "<<": {"Shl", "shl"}, ">>": {"Shr", "shr"},
}

func (in *Interp) evalBinary(e *syntax.BinaryExpr, fr *Frame, want *Ty) Value {
	switch e.Op {
	case "&&":
		l := in.evalLazyOperand(e.L, fr)
		if in.ctl != ctlNone || l.N == 0 {
			return boolV(false)
		}
		r := in.evalLazyOperand(e.R, fr)
		return boolV(r.N != 0)
	case "||":
		l := in.evalLazyOperand(e.L, fr)
		if in.ctl != ctlNone {
			return unitV
		}
		if l.N != 0 {
			return boolV(true)
		}
		r := in.evalLazyOperand(e.R, fr)
		return boolV(r.N != 0)
	}
	var lwant *Ty
	isCmp := false
	switch e.Op {
	case "==", "!=", "<", ">", "<=", ">=":
		isCmp = true
	case "<<", ">>":
		lwant = want
	default:
		lwant = numericWant(want)
	}
	l := in.evalOperand(e.L, fr, lwant, isCmp)
	if in.ctl != ctlNone {
		return unitV
	}
	var rwant *Ty
	if e.Op != "<<" && e.Op != ">>" {
		rwant = in.typeHintOf(deref(l))
		if rwant == nil {
			rwant = lwant
		}
	}
	r := in.evalOperand(e.R, fr, rwant, isCmp)
	if in.ctl != ctlNone {
		return unitV
	}
	if isCmp {
		return boolV(in.compareOp(e.Op, l, r, e.Pos))
	}
	return in.binaryOp(e.Op, l, r, e.Pos, fr)
}

// evalLazyOperand evaluates an operand of `&&`/`||`: each operand is its own
// temporary scope.
func (in *Interp) evalLazyOperand(e syntax.Expr, fr *Frame) Value {
	tm := len(fr.temps)
	v := in.eval(e, fr, boolTy)
	if len(fr.temps) > tm {
		in.dropTemps(fr, tm)
	}
	return v
}

// evalOperand evaluates a binary operand. Comparison operators take their
// operands by reference, so places are read without moving.
func (in *Interp) evalOperand(e syntax.Expr, fr *Frame, want *Ty, borrow bool) Value {
	if borrow {
		if isPlaceExpr(e) {
			return *in.evalPlace(e, fr)
		}
		v := in.eval(e, fr, want)
		if in.g.anyDrop {
			// compared by reference: the operand is a temporary of the statement
			in.tempCell(v, fr)
		}
		return v
	}
	return in.eval(e, fr, want)
}

func numericWant(want *Ty) *Ty {
	if want.known() && want.Def.Kind == TDPrim && (want.Def.IntK != IUnk || want.Def.FloatK != 0) {
		return want
	}
	return nil
}

func (in *Interp) binaryOp(op string, l, r Value, pos syntax.Pos, fr *Frame) Value {
	if l.T == VNative || r.T == VNative {
		l, r = in.settleLazy(l, r), in.settleLazy(r, l)
	}
	if isPrimitiveArith(l) && isPrimitiveArith(r) {
		return in.binaryArith(op, l, r, pos)
	}
	// String concatenation: String + &str
	if op == "+" && l.T == VString {
		sb := l.StrBuf()
		sb.B = append(sb.B, r.Str()...)
		return l
	}
	// User operator impls take precedence over primitive auto-deref.
	if v, ok := in.callOperator(op, l, r, pos); ok {
		return v
	}
	dl, dr := deref(l), deref(r)
	if isPrimitiveArith(dl) && isPrimitiveArith(dr) {
		return in.binaryArith(op, dl, dr, pos)
	}
	if op == "+" && dl.T == VString {
		// &String + &str is not valid Rust; but String in a Box/Ref may reach here.
		nb := append([]byte(nil), dl.Str()...)
		nb = append(nb, dr.Str()...)
		return stringBV(nb)
	}
	if v, ok := in.nativeOperator(op, dl, dr, pos); ok {
		return v
	}
	failCode(pos, "E0369", "cannot apply binary operator `%s` to `%s` and `%s`", op, in.typeName(l), in.typeName(r))
	return unitV
}

// callOperator dispatches to a user operator trait impl.
func (in *Interp) callOperator(op string, l, r Value, pos syntax.Pos) (Value, bool) {
	tr, ok := opTraits[op]
	if !ok {
		return Value{}, false
	}
	m := in.findTraitMethod(l, tr[0], tr[1], &r)
	if m == nil {
		return Value{}, false
	}
	return in.invokeMethod(m, l, []Value{r}, nil, pos), true
}

func (in *Interp) callOpAssign(op string, p *Value, r Value, pos syntax.Pos) bool {
	tr, ok := opTraits[op]
	if !ok {
		return false
	}
	m := in.findTraitMethod(*p, tr[0]+"Assign", tr[1]+"_assign", &r)
	if m == nil {
		return false
	}
	in.invokeMethod(m, refV(p, true), []Value{r}, nil, pos)
	return true
}

// ---------------------------------------------------------------------------
// Comparison

func (in *Interp) compareOp(op string, l, r Value, pos syntax.Pos) bool {
	switch op {
	case "==":
		return in.valEq(l, r, pos)
	case "!=":
		if def := typeDefOf(unwrapRefs(l)); def != nil {
			if m := in.findCmpTraitMethod(def, "PartialEq", "ne", r, true); m != nil && m.fn.Item.Body != nil {
				return in.invokeMethod(m, refTo(l), []Value{refTo(r)}, nil, pos).N != 0
			}
		}
		return !in.valEq(l, r, pos)
	}
	c, ok := in.valCmp(l, r, pos)
	if !ok {
		return false // NaN or incomparable
	}
	switch op {
	case "<":
		return c < 0
	case ">":
		return c > 0
	case "<=":
		return c <= 0
	case ">=":
		return c >= 0
	}
	return false
}

// refTo returns v as a reference (allocating a temporary if needed).
func refTo(v Value) Value {
	if v.T == VRef {
		return v
	}
	cell := new(Value)
	*cell = v
	return refV(cell, false)
}

// valEq implements ==.
func (in *Interp) valEq(a, b Value, pos syntax.Pos) bool {
	if a.T == VPtr && b.T == VRef || a.T == VRef && b.T == VPtr {
		return in.samePlace(a, b)
	}
	a, b = unwrapRefs(a), unwrapRefs(b)
	if a.T == VNative || b.T == VNative {
		a, b = in.settleLazy(a, b), in.settleLazy(b, a)
	}
	if a.T != b.T {
		if isStrLike(a) && isStrLike(b) {
			return a.Str() == b.Str()
		}
		if isSeqLike(a) && isSeqLike(b) {
			return in.seqEq(seqElems(a), seqElems(b), pos)
		}
		if a.T == VBox {
			return in.valEq(a.R.(*Box).V, b, pos)
		}
		if b.T == VBox {
			return in.valEq(a, b.R.(*Box).V, pos)
		}
		if a.T == VStruct || a.T == VEnum {
			if m := in.findCmpTraitMethod(typeDefOf(a), "PartialEq", "eq", b, false); m != nil {
				return in.invokeMethod(m, refTo(a), []Value{refTo(b)}, nil, pos).N != 0
			}
		}
		// A std value compared to a user one (`impl PartialEq<OsStr> for
		// str`): the impl on the left type for that right type.
		if (b.T == VStruct || b.T == VEnum) && a.T != VStruct && a.T != VEnum {
			if d := typeDefOf(a); d != nil {
				if m := in.findCmpTraitMethod(d, "PartialEq", "eq", b, false); m != nil {
					return in.invokeMethod(m, refTo(a), []Value{refTo(b)}, nil, pos).N != 0
				}
			}
		}
		if a.T == VNative {
			if eq, ok := in.nativeEq(a, b, pos); ok {
				return eq
			}
		}
		return false
	}
	switch a.T {
	case VUnit:
		return true
	case VBool, VChar:
		return a.N == b.N
	case VInt:
		a, b = unifyNum(a, b)
		if a.R != nil || b.R != nil {
			return a.Big().Cmp(b.Big()) == 0
		}
		return a.N == b.N
	case VFloat:
		return a.Float() == b.Float()
	case VStr, VString:
		return a.Str() == b.Str()
	case VTuple, VArray, VVec, VSlice:
		return in.seqEq(a.List().E, b.List().E, pos)
	case VStruct:
		sa, sb := a.Struct(), b.Struct()
		if m := in.findCmpTraitMethod(sa.Def, "PartialEq", "eq", b, false); m != nil {
			return in.invokeMethod(m, refTo(a), []Value{refTo(b)}, nil, pos).N != 0
		}
		if sa.Def != sb.Def {
			return false
		}
		return in.seqEq(sa.F, sb.F, pos)
	case VEnum:
		ea, eb := a.Enum(), b.Enum()
		if m := in.findCmpTraitMethod(ea.Def, "PartialEq", "eq", b, false); m != nil {
			return in.invokeMethod(m, refTo(a), []Value{refTo(b)}, nil, pos).N != 0
		}
		if ea.Def != eb.Def || ea.V != eb.V {
			return false
		}
		return in.seqEq(ea.F, eb.F, pos)
	case VBox:
		return in.valEq(a.R.(*Box).V, b.R.(*Box).V, pos)
	case VFn:
		return sameCallable(a.R.(*Callable), b.R.(*Callable))
	case VPtr:
		return in.samePlace(a, b)
	case VNative:
		if eq, ok := in.nativeEq(a, b, pos); ok {
			return eq
		}
		return a.R == b.R
	}
	return false
}

func unwrapRefs(v Value) Value {
	for v.T == VRef {
		v = *v.Ref()
	}
	return v
}

func isStrLike(v Value) bool { return v.T == VStr || v.T == VString }

func isSeqLike(v Value) bool {
	return v.T == VArray || v.T == VVec || v.T == VSlice
}

func seqElems(v Value) []Value { return v.List().E }

func (in *Interp) seqEq(a, b []Value, pos syntax.Pos) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !in.valEq(a[i], b[i], pos) {
			return false
		}
	}
	return true
}

// valCmp implements PartialOrd. ok is false for incomparable values (NaN).
func (in *Interp) valCmp(a, b Value, pos syntax.Pos) (int, bool) {
	a, b = unwrapRefs(a), unwrapRefs(b)
	if a.T == VNative || b.T == VNative {
		a, b = in.settleLazy(a, b), in.settleLazy(b, a)
	}
	if a.T != b.T {
		if isStrLike(a) && isStrLike(b) {
			return strings.Compare(a.Str(), b.Str()), true
		}
		if isSeqLike(a) && isSeqLike(b) {
			return in.seqCmp(a.List().E, b.List().E, pos)
		}
		if a.T == VBox && b.T == VBox {
			return in.valCmp(a.R.(*Box).V, b.R.(*Box).V, pos)
		}
		if a.T == VNative || b.T == VNative {
			return in.nativeCmp(a, b, pos)
		}
		fail(pos, "cannot compare `%s` with `%s`", in.typeName(a), in.typeName(b))
	}
	switch a.T {
	case VUnit:
		return 0, true
	case VBool, VChar:
		return cmpU64(a.N, b.N), true
	case VInt:
		a, b = unifyNum(a, b)
		if a.R != nil || b.R != nil {
			return a.Big().Cmp(b.Big()), true
		}
		k := IntKind(a.K)
		if k.Signed() || k == IUnk {
			x, y := int64(a.N), int64(b.N)
			switch {
			case x < y:
				return -1, true
			case x > y:
				return 1, true
			}
			return 0, true
		}
		return cmpU64(a.N, b.N), true
	case VPtr:
		if c := cmpU64(in.addrOf(a), in.addrOf(b)); c != 0 {
			return c, true
		}
		if la, lb := slicePointee(a), slicePointee(b); la != nil && lb != nil {
			return cmpU64(uint64(len(la.E)), uint64(len(lb.E))), true
		}
		if pa, pb := a.Ref0(), b.Ref0(); pa != nil && pb != nil && typeDefOf(*pa) != typeDefOf(*pb) {
			return cmpU64(ptrAddr(Value{T: VUnit, R: typeDefOf(*pa)}), ptrAddr(Value{T: VUnit, R: typeDefOf(*pb)})), true
		}
		return 0, true
	case VFloat:
		x, y := a.Float(), b.Float()
		switch {
		case x < y:
			return -1, true
		case x > y:
			return 1, true
		case x == y:
			return 0, true
		}
		return 0, false
	case VStr, VString:
		return strings.Compare(a.Str(), b.Str()), true
	case VTuple, VArray, VVec, VSlice:
		return in.seqCmp(a.List().E, b.List().E, pos)
	case VStruct:
		sa, sb := a.Struct(), b.Struct()
		if c, ok, found := in.userCmp(sa.Def, a, b, pos); found {
			return c, ok
		}
		return in.seqCmp(sa.F, sb.F, pos)
	case VEnum:
		ea, eb := a.Enum(), b.Enum()
		if c, ok, found := in.userCmp(ea.Def, a, b, pos); found {
			return c, ok
		}
		if ea.V != eb.V {
			da, db := ea.Def.Variants[ea.V].Disc, eb.Def.Variants[eb.V].Disc
			if k := ea.Def.ReprInt; k != IUnk && !k.Signed() {
				return cmpU64(uint64(da), uint64(db)), true
			}
			if da < db {
				return -1, true
			}
			return 1, true
		}
		return in.seqCmp(ea.F, eb.F, pos)
	case VBox:
		return in.valCmp(a.R.(*Box).V, b.R.(*Box).V, pos)
	case VNative:
		return in.nativeCmp(a, b, pos)
	}
	fail(pos, "cannot compare values of type `%s`", in.typeName(a))
	return 0, false
}

func (in *Interp) userCmp(def *TypeDef, a, b Value, pos syntax.Pos) (int, bool, bool) {
	if m := in.findCmpTraitMethod(def, "PartialOrd", "partial_cmp", b, false); m != nil {
		r := in.invokeMethod(m, refTo(a), []Value{refTo(b)}, nil, pos)
		en := r.Enum()
		if en.V == 0 { // None
			return 0, false, true
		}
		return orderingToInt(en.F[0]), true, true
	}
	if m := in.userTraitMethod(def, "Ord", "cmp"); m != nil {
		r := in.invokeMethod(m, refTo(a), []Value{refTo(b)}, nil, pos)
		return orderingToInt(r), true, true
	}
	return 0, false, false
}

// findCmpTraitMethod finds a user impl of PartialEq / PartialOrd on def whose
// Rhs type argument matches rhs. Unlike userTraitMethod, it never dispatches
// `Self == Self` to a cross-type impl such as `impl PartialEq<Other> for Self`
// when `Self` derives PartialEq.
func (in *Interp) findCmpTraitMethod(def *TypeDef, trait, name string, rhs Value, explicitOnly bool) *methodRef {
	if def == nil {
		return nil
	}
	var genericMatch *methodRef
	for _, im := range def.Impls {
		if im.Trait == nil || im.Trait.Name != trait {
			continue
		}
		ok, exact := in.cmpRhsMatches(im, rhs)
		if !ok {
			continue
		}
		f, hasFn := im.Fns[name]
		if !hasFn {
			if explicitOnly {
				continue
			}
			f = in.traitDefaultFn(im.Trait, name)
			if f == nil {
				continue
			}
		}
		m := &methodRef{fn: f, impl: im}
		if exact {
			return m
		}
		if genericMatch == nil {
			genericMatch = m
		}
	}
	if genericMatch != nil {
		return genericMatch
	}
	for _, im := range in.g.blanketImpls {
		if im.Trait == nil || im.Trait.Name != trait {
			continue
		}
		f, ok := im.Fns[name]
		if !ok {
			if explicitOnly {
				continue
			}
			f = in.traitDefaultFn(im.Trait, name)
		}
		if f != nil && in.blanketApplies(im, defTy(def)) {
			return &methodRef{fn: f, impl: im}
		}
	}
	return nil
}

func (in *Interp) cmpRhsMatches(im *Impl, rhs Value) (matched, exact bool) {
	segs := im.TraitPath.Segments
	args := segs[len(segs)-1].Args
	rhsDeref := unwrapRefs(rhs)
	if args == nil || len(args.Args) == 0 || args.Args[0].Type == nil {
		// Rhs defaults to Self.
		return typeDefOf(rhsDeref) == im.SelfDef, true
	}
	env := map[string]*Ty{}
	for _, p := range im.Params {
		env[p] = &Ty{K: TyParam, Name: p}
	}
	var selfTy *Ty
	if im.SelfDef != nil {
		selfTy = defTy(im.SelfDef)
	}
	want := in.resolveTyIn(args.Args[0].Type, im.Mod, env, selfTy)
	if !want.known() {
		return true, false
	}
	if want.Def == refDef {
		inner := want.arg(0)
		if !inner.known() {
			return true, false
		}
		return typeDefOf(rhsDeref) == inner.Def || (inner.Def == sliceDef && (rhsDeref.T == VArray || rhsDeref.T == VVec)), true
	}
	return typeDefOf(rhsDeref) == want.Def ||
		(rhsDeref.T == VInt && rhsDeref.K == uint8(IUnk) && want.Def.IntK != IUnk) ||
		(rhsDeref.T == VFloat && rhsDeref.K == FUnk && want.Def.FloatK != 0), true
}

// totalCmp is Ord::cmp; it uses a user Ord impl when present.
func (in *Interp) totalCmp(a, b Value, pos syntax.Pos) int {
	ua, ub := unwrapRefs(a), unwrapRefs(b)
	if ua.T == VStruct || ua.T == VEnum {
		var def *TypeDef
		if ua.T == VStruct {
			def = ua.Struct().Def
		} else {
			def = ua.Enum().Def
		}
		if m := in.userTraitMethod(def, "Ord", "cmp"); m != nil {
			return orderingToInt(in.invokeMethod(m, refTo(ua), []Value{refTo(ub)}, nil, pos))
		}
	}
	c, ok := in.valCmp(a, b, pos)
	if !ok {
		in.panicf(pos, "called `Option::unwrap()` on a `None` value")
	}
	return c
}

func cmpU64(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func (in *Interp) seqCmp(a, b []Value, pos syntax.Pos) (int, bool) {
	for i := 0; i < len(a) && i < len(b); i++ {
		c, ok := in.valCmp(a[i], b[i], pos)
		if !ok {
			return 0, false
		}
		if c != 0 {
			return c, true
		}
	}
	return cmpInt(len(a), len(b)), true
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// ---------------------------------------------------------------------------
// Unary expressions

func (in *Interp) evalUnary(e *syntax.UnaryExpr, fr *Frame, want *Ty) Value {
	switch e.Op {
	case "*":
		p := in.evalPlace(e.X, fr)
		if in.ctl != ctlNone {
			return unitV
		}
		if p.T == VPtr {
			if bp, ok := p.R.(*BytePtr); ok {
				return in.readBytePtr(bp, e.Pos)
			}
		}
		dp := in.derefPlace(*p, e.Pos)
		v := copyVal(*dp)
		if in.g.anyDrop && p.T == VBox {
			in.markMoved(dp) // `*boxed` moves the contents out of the box
		}
		return v
	case "-":
		// Fold negative literals so that i8::MIN etc. are representable.
		if lit, ok := e.X.(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt {
			v := in.intLiteral(lit, want)
			if v.T == VFloat {
				return floatV(v.K, -v.Float())
			}
			k := IntKind(v.K)
			if k == IUnk {
				if v.N == 1<<63 {
					return Value{T: VInt, K: uint8(IUnk), N: v.N}
				}
				return Value{T: VInt, K: uint8(IUnk), N: uint64(-int64(v.N))}
			}
			if !k.Signed() {
				fail(e.Pos, "cannot apply unary operator `-` to type `%s`", k)
			}
			if v.Big().Cmp(intMin(k)) == 0 {
				return v // the literal's magnitude wrapped to MIN: -128i8
			}
			neg := new(big.Int).Neg(v.Big())
			if !bigFits(k, neg) {
				in.panicf(e.Pos, "attempt to negate with overflow")
			}
			return fromBig(k, neg)
		}
		v := in.eval(e.X, fr, want)
		if in.ctl != ctlNone {
			return unitV
		}
		return in.negate(v, e.Pos)
	case "!":
		v := in.eval(e.X, fr, want)
		if in.ctl != ctlNone {
			return unitV
		}
		return in.not(v, e.Pos)
	}
	fail(e.Pos, "unknown unary operator %s", e.Op)
	return unitV
}

func (in *Interp) negate(v Value, pos syntax.Pos) Value {
	dv := v
	if dv.T == VRef {
		dv = unwrapRefs(dv)
	}
	switch dv.T {
	case VInt:
		k := IntKind(dv.K)
		if !k.Signed() && k != IUnk {
			fail(pos, "cannot apply unary operator `-` to type `%s`", k)
		}
		neg := new(big.Int).Neg(dv.Big())
		if !bigFits(k, neg) {
			in.panicf(pos, "attempt to negate with overflow")
		}
		return fromBig(k, neg)
	case VFloat:
		return floatV(dv.K, -dv.Float())
	}
	if m := in.findTraitMethod(v, "Neg", "neg", nil); m != nil {
		return in.invokeMethod(m, v, nil, nil, pos)
	}
	fail(pos, "cannot apply unary operator `-` to type `%s`", in.typeName(v))
	return unitV
}

func (in *Interp) not(v Value, pos syntax.Pos) Value {
	dv := unwrapRefs(v)
	switch dv.T {
	case VBool:
		return boolV(dv.N == 0)
	case VInt:
		k := IntKind(dv.K)
		if k == I128 || k == U128 {
			return normBig(k, new(big.Int).Not(dv.Big()))
		}
		return truncInt(k, ^dv.N)
	}
	if m := in.findTraitMethod(v, "Not", "not", nil); m != nil {
		return in.invokeMethod(m, v, nil, nil, pos)
	}
	fail(pos, "cannot apply unary operator `!` to type `%s`", in.typeName(v))
	return unitV
}

// ---------------------------------------------------------------------------
// Casts

func (in *Interp) evalCast(e *syntax.CastExpr, fr *Frame, want *Ty) Value {
	t := in.resolveTy(e.Type, fr)
	// `0 as _` / `p as *const _`: the target comes from the expected type.
	if want.known() && (!t.known() || t.Def == want.Def && len(t.Args) > 0 && !t.arg(0).known()) {
		t = want
	}
	var hint *Ty
	if t.known() && t.Def.Kind == TDPrim && (t.Def.IntK != IUnk || t.Def.FloatK != 0) {
		// `5 as u64` - literal typed by the cast target is fine either way.
		hint = nil
	}
	v := in.eval(e.X, fr, hint)
	if in.ctl != ctlNone {
		return unitV
	}
	return in.castTo(v, t, e.Pos)
}

func (in *Interp) castTo(v Value, t *Ty, pos syntax.Pos) Value {
	if !t.known() {
		return v
	}
	d := t.Def
	if d == fnPtrDef {
		return reifyTy(v, t)
	}
	if d == boxDef && v.T == VBox {
		if inner := t.arg(0); inner != nil && inner.K == TyDyn {
			b := *v.R.(*Box)
			if len(inner.Traits) > 0 && inner.Traits[0].Name == "Any" && inner.Traits[0].Mod.Crate == in.g.std {
				b.dynAny = true
			} else {
				b.Ty = t
			}
			return Value{T: VBox, R: &b}
		}
	}
	switch {
	case d.IntK != IUnk:
		switch v.T {
		case VInt:
			return castInt(v, d.IntK)
		case VFloat:
			return floatToInt(v.Float(), d.IntK)
		case VBool, VChar:
			return truncInt(d.IntK, v.N)
		case VEnum:
			en := v.Enum()
			return castInt(intV(I64, in.discOf(en.Def.Variants[en.V])), d.IntK)
		case VRef, VPtr, VFn, VBox:
			return truncInt(d.IntK, in.regAddr(v))
		}
	case d.FloatK != 0:
		switch v.T {
		case VInt:
			if v.R != nil {
				f, _ := new(big.Float).SetInt(v.Big()).Float64()
				return floatV(d.FloatK, f)
			}
			if IntKind(v.K).Signed() || v.K == uint8(IUnk) {
				return floatV(d.FloatK, float64(int64(v.N)))
			}
			return floatV(d.FloatK, float64(v.N))
		case VFloat:
			return floatV(d.FloatK, v.Float())
		}
	case d == charDef:
		if v.T == VInt {
			return charV(rune(uint8(v.N)))
		}
		return v
	case d == boolDef:
		return v
	case d == ptrDef:
		return in.castPtr(v, t)
	}
	return v
}

// reify converts a fn item value to a fn pointer.
func reify(v Value) Value { return reifyTy(v, nil) }

func reifyTy(v Value, t *Ty) Value {
	if v.T != VFn {
		return v
	}
	c := v.R.(*Callable)
	if c.Kind != CUser && c.Kind != CClosure {
		return v
	}
	if c.Reified && (t == nil || c.FnTy == t) {
		return v
	}
	r := *c
	r.Reified = true
	if t != nil && t.known() && t.Def == fnPtrDef {
		r.FnTy = t
	}
	return fnV(&r)
}

func floatToInt(f float64, k IntKind) Value {
	if math.IsNaN(f) {
		return truncInt(k, 0)
	}
	f = math.Trunc(f)
	minB, maxB := intMin(k), intMax(k)
	minF, _ := new(big.Float).SetInt(minB).Float64()
	maxF, _ := new(big.Float).SetInt(maxB).Float64()
	if f <= minF {
		return fromBig(k, minB)
	}
	if f >= maxF {
		return fromBig(k, maxB)
	}
	b, _ := new(big.Float).SetFloat64(f).Int(nil)
	return fromBig(k, b)
}

// sameCallable compares function values: fn items and constructors by
// identity of what they name, closures by object identity.
func sameCallable(a, b *Callable) bool {
	if a == b {
		return true
	}
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case CUser:
		return a.Fn == b.Fn
	case CCtor:
		return a.Ctor == b.Ctor && a.Variant == b.Variant
	case CNative:
		return a.Name == b.Name && a.Name != ""
	}
	return false
}
