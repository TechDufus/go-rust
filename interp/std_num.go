package interp

import (
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// ---------------------------------------------------------------------------
// Parse errors

// ParseIntError is std::num::ParseIntError.
type ParseIntError struct{ kind int }

const (
	pieEmpty = iota
	pieInvalidDigit
	piePosOverflow
	pieNegOverflow
	pieZero
)

var intErrKindNames = [...]string{"Empty", "InvalidDigit", "PosOverflow", "NegOverflow", "Zero"}
var intErrMsgs = [...]string{
	"cannot parse integer from empty string",
	"invalid digit found in string",
	"number too large to fit in target type",
	"number too small to fit in target type",
	"number would be zero for non-zero type",
}

func (*ParseIntError) TypeName() string { return "ParseIntError" }

func (e *ParseIntError) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	pad(sb, intErrMsgs[e.kind], st, '<')
}

func (e *ParseIntError) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	numDebugKindStruct(sb, "ParseIntError", "kind", intErrKindNames[e.kind], st)
}

func (e *ParseIntError) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(other).R.(*ParseIntError)
	return ok && o.kind == e.kind, true
}

func (e *ParseIntError) clone(in *Interp, pos syntax.Pos) Value { return nativeV(e) }

// ParseFloatError is std::num::ParseFloatError.
type ParseFloatError struct{ empty bool }

func (*ParseFloatError) TypeName() string { return "ParseFloatError" }

func (e *ParseFloatError) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	if e.empty {
		pad(sb, "cannot parse float from empty string", st, '<')
	} else {
		pad(sb, "invalid float literal", st, '<')
	}
}

func (e *ParseFloatError) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	k := "Invalid"
	if e.empty {
		k = "Empty"
	}
	numDebugKindStruct(sb, "ParseFloatError", "kind", k, st)
}

func (e *ParseFloatError) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(other).R.(*ParseFloatError)
	return ok && o.empty == e.empty, true
}

func (e *ParseFloatError) clone(in *Interp, pos syntax.Pos) Value { return nativeV(e) }

// ParseBoolError is std::str::ParseBoolError.
type ParseBoolError struct{}

func (*ParseBoolError) TypeName() string { return "ParseBoolError" }

func (*ParseBoolError) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	pad(sb, "provided string was not `true` or `false`", st, '<')
}

func (*ParseBoolError) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	if st.alt {
		sb.WriteString("ParseBoolError")
		return
	}
	sb.WriteString("ParseBoolError")
}

func (*ParseBoolError) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	_, ok := unwrapRefs(other).R.(*ParseBoolError)
	return ok, true
}

// ParseCharError is std::char::ParseCharError.
type ParseCharError struct{ empty bool }

func (*ParseCharError) TypeName() string { return "ParseCharError" }

func (e *ParseCharError) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	if e.empty {
		pad(sb, "cannot parse char from empty string", st, '<')
	} else {
		pad(sb, "too many characters in string", st, '<')
	}
}

func (e *ParseCharError) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	k := "TooManyChars"
	if e.empty {
		k = "EmptyString"
	}
	numDebugKindStruct(sb, "ParseCharError", "kind", k, st)
}

func (e *ParseCharError) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(other).R.(*ParseCharError)
	return ok && o.empty == e.empty, true
}

// CharTryFromError is std::char::CharTryFromError.
type CharTryFromError struct{}

func (*CharTryFromError) TypeName() string { return "CharTryFromError" }

func (*CharTryFromError) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	pad(sb, "converted integer out of range for `char`", st, '<')
}

func (*CharTryFromError) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("CharTryFromError(())")
}

func (*CharTryFromError) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	_, ok := unwrapRefs(other).R.(*CharTryFromError)
	return ok, true
}

func numDebugKindStruct(sb *strings.Builder, name, field, val string, st *fmtState) {
	if st.alt {
		sb.WriteString(name + " {\n    " + field + ": " + val + ",\n}")
		return
	}
	sb.WriteString(name + " { " + field + ": " + val + " }")
}

func (in *Interp) intErrKindValue(kind int) Value {
	d := in.stdType("num", "IntErrorKind")
	return Value{T: VEnum, R: d.Variants[kind].unit}
}

// ---------------------------------------------------------------------------
// Integer helpers

func numUnsignedOf(k IntKind) IntKind {
	switch k {
	case I8:
		return U8
	case I16:
		return U16
	case I32:
		return U32
	case I64:
		return U64
	case I128:
		return U128
	case Isize:
		return Usize
	}
	return k
}

func numSignedOf(k IntKind) IntKind {
	switch k {
	case U8:
		return I8
	case U16:
		return I16
	case U32:
		return I32
	case U64:
		return I64
	case U128:
		return I128
	case Usize:
		return Isize
	}
	return k
}

// numKindFromWant extracts the integer kind of an associated function's
// Self type (looking through Result/Option wrappers).
func numKindFromWant(want *Ty) IntKind {
	if want.known() {
		if want.Def.IntK != IUnk {
			return want.Def.IntK
		}
		if want.Def == resultDef || want.Def == optionDef {
			return numKindFromWant(want.arg(0))
		}
	}
	return I32
}

func numFloatKindFromWant(want *Ty) uint8 {
	if want.known() {
		if want.Def.FloatK != 0 {
			return want.Def.FloatK
		}
		if want.Def == resultDef || want.Def == optionDef {
			return numFloatKindFromWant(want.arg(0))
		}
	}
	return F64
}

// numIntKind resolves the integer kind of a method receiver; untyped
// literals take the kind of a typed argument or the expected type, else i32.
func numIntKind(recv Value, args []Value, c *callCtx) IntKind {
	k := IntKind(recv.K)
	if k != IUnk {
		return k
	}
	for _, a := range args {
		a = deref(a)
		if a.T == VInt && IntKind(a.K) != IUnk {
			return IntKind(a.K)
		}
	}
	if c != nil && c.want.known() {
		if c.want.Def.IntK != IUnk {
			return c.want.Def.IntK
		}
		if c.want.Def == optionDef || c.want.Def == resultDef {
			if a := c.want.arg(0); a.known() && a.Def.IntK != IUnk {
				return a.Def.IntK
			}
		}
	}
	return I32
}

func numArg(args []Value, i int, k IntKind) Value {
	v := deref(args[i])
	if v.T != VInt {
		fail(syntax.Pos{}, "expected an integer argument")
	}
	if IntKind(v.K) != k {
		v = castInt(v, k)
	}
	return v
}

func numU32(args []Value, i int) uint64 {
	return uint64(uint32(deref(args[i]).Int64()))
}

type numMethodFn func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value

func numM(f numMethodFn) NativeMethod {
	return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		k := numIntKind(*recv, args, c)
		a := *recv
		if IntKind(a.K) != k {
			a = castInt(a, k)
		}
		return f(in, k, a, args, c)
	}
}

func numIsZero(v Value) bool {
	if b, ok := v.R.(*big.Int); ok {
		return b.Sign() == 0
	}
	return v.N == 0
}

func numSign(v Value) int {
	if b, ok := v.R.(*big.Int); ok {
		return b.Sign()
	}
	if IntKind(v.K).Signed() {
		n := int64(v.N)
		switch {
		case n < 0:
			return -1
		case n > 0:
			return 1
		}
		return 0
	}
	if v.N == 0 {
		return 0
	}
	return 1
}

func numNeg(v Value) bool { return numSign(v) < 0 }

func numIsMin(k IntKind, a Value) bool {
	if a.R != nil {
		return a.Big().Cmp(minI128) == 0
	}
	return int64(a.N) == minOf(k)
}

func numIsNegOne(b Value) bool {
	if b.R != nil {
		return b.Big().Cmp(big.NewInt(-1)) == 0
	}
	return int64(b.N) == -1
}

func numCompare(a, b Value) int {
	if a.R != nil || b.R != nil {
		return a.Big().Cmp(b.Big())
	}
	if IntKind(a.K).Signed() {
		x, y := int64(a.N), int64(b.N)
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
		return 0
	}
	switch {
	case a.N < b.N:
		return -1
	case a.N > b.N:
		return 1
	}
	return 0
}

func numMinVal(k IntKind) Value { return fromBig(k, intMin(k)) }
func numMaxVal(k IntKind) Value { return fromBig(k, intMax(k)) }

// numWrapBig reduces an exact result into kind k, reporting overflow.
func numWrapBig(k IntKind, r *big.Int) (Value, bool) {
	if bigFits(k, r) {
		return fromBig(k, r), false
	}
	return normBig(k, r), true
}

// numSat is the saturated result after op overflowed.
func numSat(k IntKind, op string, a, b Value) Value {
	if !k.Signed() {
		if op == "-" {
			return intV(k, 0)
		}
		return numMaxVal(k)
	}
	switch op {
	case "+":
		if numNeg(b) {
			return numMinVal(k)
		}
		return numMaxVal(k)
	case "-":
		if numNeg(b) {
			return numMaxVal(k)
		}
		return numMinVal(k)
	}
	if numNeg(a) != numNeg(b) {
		return numMinVal(k)
	}
	return numMaxVal(k)
}

func numNegate(k IntKind, a Value) (Value, bool) {
	r, ovf, _ := intOp("-", intV(k, 0), a)
	return r, ovf
}

// numDivRem is truncating division/remainder with Rust's overflow rules.
func numDivRem(op string, k IntKind, a, b Value) (r Value, ovf, zero bool) {
	if numIsZero(b) {
		return a, false, true
	}
	if k.Signed() && numIsNegOne(b) && numIsMin(k, a) {
		if op == "/" {
			return a, true, false
		}
		return intV(k, 0), true, false
	}
	r, _, _ = intOp(op, a, b)
	return r, false, false
}

// numEuclid computes euclidean quotient and remainder.
func numEuclid(k IntKind, a, b Value) (q, r Value, zero, ovf bool) {
	if numIsZero(b) {
		return a, a, true, false
	}
	switch {
	case k == I128 || k == U128:
		x, y := a.Big(), b.Big()
		qq, rr := new(big.Int).QuoRem(x, y, new(big.Int))
		if rr.Sign() < 0 {
			if y.Sign() > 0 {
				qq.Sub(qq, big1)
				rr.Add(rr, y)
			} else {
				qq.Add(qq, big1)
				rr.Sub(rr, y)
			}
		}
		q, ovf = numWrapBig(k, qq)
		if ovf {
			return q, intV(k, 0), false, true
		}
		return q, fromBig(k, rr), false, false
	case k.Signed():
		x, y := int64(a.N), int64(b.N)
		if y == -1 && x == minOf(k) {
			return a, intV(k, 0), false, true
		}
		qq, rr := x/y, x%y
		if rr < 0 {
			if y > 0 {
				qq--
				rr += y
			} else {
				qq++
				rr -= y
			}
		}
		return truncInt(k, uint64(qq)), truncInt(k, uint64(rr)), false, false
	}
	return truncInt(k, a.N/b.N), truncInt(k, a.N%b.N), false, false
}

func numPow(k IntKind, a Value, exp uint64) (Value, bool) {
	if exp == 0 {
		return intV(k, 1), false
	}
	base := a
	acc := intV(k, 1)
	ovf := false
	for {
		if exp&1 == 1 {
			r, o, _ := intOp("*", acc, base)
			acc, ovf = r, ovf || o
			if exp == 1 {
				return acc, ovf
			}
		}
		exp /= 2
		r, o, _ := intOp("*", base, base)
		base, ovf = r, ovf || o
	}
}

// intBits returns the two's complement bit pattern of v at its width.
func intBits(v Value) (lo, hi uint64) {
	if b, ok := v.R.(*big.Int); ok {
		t := b
		if b.Sign() < 0 {
			t = new(big.Int).Add(b, two128)
		}
		lo = new(big.Int).And(t, maskU64).Uint64()
		hi = new(big.Int).Rsh(t, 64).Uint64()
		return
	}
	lo = v.N
	if w := IntKind(v.K).Bits(); w < 64 {
		lo &= (1 << w) - 1
	}
	return lo, 0
}

func intFromBits(k IntKind, lo, hi uint64) Value {
	if k == I128 || k == U128 {
		b := new(big.Int).SetUint64(hi)
		b.Lsh(b, 64)
		b.Or(b, new(big.Int).SetUint64(lo))
		return normBig(k, b)
	}
	return truncInt(k, lo)
}

func numMask(k IntKind, lo, hi uint64) (uint64, uint64) {
	w := k.Bits()
	if w < 64 {
		return lo & ((1 << w) - 1), 0
	}
	return lo, hi
}

func numLeadingZeros(k IntKind, lo, hi uint64) int {
	w := int(k.Bits())
	switch {
	case w == 128:
		if hi != 0 {
			return bits.LeadingZeros64(hi)
		}
		return 64 + bits.LeadingZeros64(lo)
	case w == 64:
		return bits.LeadingZeros64(lo)
	}
	return bits.LeadingZeros64(lo) - (64 - w)
}

func numTrailingZeros(k IntKind, lo, hi uint64) int {
	w := int(k.Bits())
	if lo != 0 {
		return bits.TrailingZeros64(lo)
	}
	if w == 128 {
		if hi != 0 {
			return 64 + bits.TrailingZeros64(hi)
		}
		return 128
	}
	return w
}

func shl128(lo, hi uint64, n uint) (uint64, uint64) {
	switch {
	case n == 0:
		return lo, hi
	case n >= 128:
		return 0, 0
	case n >= 64:
		return 0, lo << (n - 64)
	}
	return lo << n, hi<<n | lo>>(64-n)
}

func shr128(lo, hi uint64, n uint) (uint64, uint64) {
	switch {
	case n == 0:
		return lo, hi
	case n >= 128:
		return 0, 0
	case n >= 64:
		return hi >> (n - 64), 0
	}
	return lo>>n | hi<<(64-n), hi >> n
}

func numRotate(k IntKind, a Value, n uint64, left bool) Value {
	w := uint64(k.Bits())
	n %= w
	if !left {
		n = (w - n) % w
	}
	if n == 0 {
		return a
	}
	lo, hi := intBits(a)
	if w == 128 {
		l1, h1 := shl128(lo, hi, uint(n))
		l2, h2 := shr128(lo, hi, uint(128-n))
		return intFromBits(k, l1|l2, h1|h2)
	}
	r := (lo << n) | (lo >> (w - n))
	if w < 64 {
		r &= (1 << w) - 1
	}
	return intFromBits(k, r, 0)
}

func numSwapBytes(k IntKind, a Value) Value {
	lo, hi := intBits(a)
	if k.Bits() == 128 {
		return intFromBits(k, bits.ReverseBytes64(hi), bits.ReverseBytes64(lo))
	}
	return intFromBits(k, bits.ReverseBytes64(lo)>>(64-k.Bits()), 0)
}

func numToBytes(k IntKind, a Value, big_ bool) Value {
	lo, hi := intBits(a)
	n := int(k.Bits() / 8)
	out := make([]Value, n)
	for i := 0; i < n; i++ {
		var b byte
		if i < 8 {
			b = byte(lo >> (8 * uint(i)))
		} else {
			b = byte(hi >> (8 * uint(i-8)))
		}
		idx := i
		if big_ {
			idx = n - 1 - i
		}
		out[idx] = uintV(U8, uint64(b))
	}
	return arrayV(out)
}

func (in *Interp) numFromBytes(k IntKind, arg Value, big_ bool) Value {
	elems := in.elemsOf(arg, syntax.Pos{})
	n := int(k.Bits() / 8)
	var lo, hi uint64
	for i := 0; i < n && i < len(elems); i++ {
		b := uint64(deref(elems[i]).N & 0xff)
		idx := i
		if big_ {
			idx = n - 1 - i
		}
		if idx < 8 {
			lo |= b << (8 * uint(idx))
		} else {
			hi |= b << (8 * uint(idx-8))
		}
	}
	return intFromBits(k, lo, hi)
}

func numISqrt(a Value) Value {
	k := IntKind(a.K)
	if a.R != nil {
		return bigV(k, new(big.Int).Sqrt(a.Big()))
	}
	x := a.N
	r := uint64(math.Sqrt(float64(x)))
	for {
		hi, lo := bits.Mul64(r, r)
		if hi != 0 || lo > x {
			r--
			continue
		}
		break
	}
	for {
		hi, lo := bits.Mul64(r+1, r+1)
		if hi == 0 && lo <= x {
			r++
			continue
		}
		break
	}
	return truncInt(k, r)
}

func numILog(a Value, base *big.Int) int {
	x := new(big.Int).Set(a.Big())
	n := 0
	for x.Cmp(base) >= 0 {
		x.Quo(x, base)
		n++
	}
	return n
}

func numILog2(a Value) int {
	lo, hi := intBits(a)
	if hi != 0 {
		return 64 + bits.Len64(hi) - 1
	}
	return bits.Len64(lo) - 1
}

func numILog10(a Value) int {
	if a.R != nil {
		return len(a.Big().String()) - 1
	}
	return len(strconv.FormatUint(a.N, 10)) - 1
}

// ---------------------------------------------------------------------------
// Integer parsing

func numDigit(b byte, radix uint64) (uint64, bool) {
	var d uint64
	switch {
	case b >= '0' && b <= '9':
		d = uint64(b - '0')
	case b >= 'a' && b <= 'z':
		d = uint64(b-'a') + 10
	case b >= 'A' && b <= 'Z':
		d = uint64(b-'A') + 10
	default:
		return 0, false
	}
	return d, d < radix
}

// parseIntStr implements from_str_radix. The returned error kind is -1 on
// success.
func parseIntStr(s string, k IntKind, radix uint64) (Value, int) {
	if len(s) == 0 {
		return Value{}, pieEmpty
	}
	neg := false
	digits := s
	switch {
	case len(s) == 1 && (s[0] == '+' || s[0] == '-'):
		return Value{}, pieInvalidDigit
	case s[0] == '+':
		digits = s[1:]
	case s[0] == '-' && k.Signed():
		neg = true
		digits = s[1:]
	}
	overflow := piePosOverflow
	if neg {
		overflow = pieNegOverflow
	}
	if k == I128 || k == U128 {
		limit := new(big.Int).Set(intMax(k))
		if neg {
			limit = new(big.Int).Neg(intMin(k))
		}
		acc := new(big.Int)
		rb := new(big.Int).SetUint64(radix)
		db := new(big.Int)
		for i := 0; i < len(digits); i++ {
			d, ok := numDigit(digits[i], radix)
			if !ok {
				return Value{}, pieInvalidDigit
			}
			acc.Mul(acc, rb)
			acc.Add(acc, db.SetUint64(d))
			if acc.Cmp(limit) > 0 {
				return Value{}, overflow
			}
		}
		if neg {
			acc.Neg(acc)
		}
		return bigV(k, acc), -1
	}
	var limit uint64
	w := k.Bits()
	switch {
	case k.Signed() && neg:
		limit = 1 << (w - 1)
	case k.Signed():
		limit = 1<<(w-1) - 1
	case w == 64:
		limit = math.MaxUint64
	default:
		limit = 1<<w - 1
	}
	var acc uint64
	for i := 0; i < len(digits); i++ {
		d, ok := numDigit(digits[i], radix)
		if !ok {
			return Value{}, pieInvalidDigit
		}
		hi, lo := bits.Mul64(acc, radix)
		if hi != 0 {
			return Value{}, overflow
		}
		sum, carry := bits.Add64(lo, d, 0)
		if carry != 0 || sum > limit {
			return Value{}, overflow
		}
		acc = sum
	}
	if neg {
		acc = -acc
	}
	return truncInt(k, acc), -1
}

func (in *Interp) parseIntResult(s string, k IntKind, radix uint64) Value {
	v, e := parseIntStr(s, k, radix)
	if e >= 0 {
		return errV2(nativeV(&ParseIntError{kind: e}))
	}
	return okV(v)
}

// parseFloatStr parses Rust float syntax. ok is false for invalid input.
func parseFloatStr(s string, k uint8) (float64, bool) {
	if s == "" {
		return 0, false
	}
	i := 0
	neg := false
	if s[0] == '+' || s[0] == '-' {
		neg = s[0] == '-'
		i++
	}
	rest := s[i:]
	switch strings.ToLower(rest) {
	case "inf", "infinity":
		if neg {
			return math.Inf(-1), true
		}
		return math.Inf(1), true
	case "nan":
		return math.NaN(), true
	}
	j := i
	nd := 0
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
		nd++
	}
	if j < len(s) && s[j] == '.' {
		j++
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
			nd++
		}
	}
	if nd == 0 {
		return 0, false
	}
	if j < len(s) && (s[j] == 'e' || s[j] == 'E') {
		j++
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		ne := 0
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
			ne++
		}
		if ne == 0 {
			return 0, false
		}
	}
	if j != len(s) {
		return 0, false
	}
	bitsz := 64
	if k == F32 {
		bitsz = 32
	}
	f, _ := strconv.ParseFloat(s, bitsz)
	return f, true
}

func (in *Interp) parseFloatResult(s string, k uint8) Value {
	f, ok := parseFloatStr(s, k)
	if !ok {
		return errV2(nativeV(&ParseFloatError{empty: s == ""}))
	}
	return okV(floatV(k, f))
}

// ---------------------------------------------------------------------------
// Floats

func numFloatArg(v Value) float64 {
	v = deref(v)
	if v.T == VInt {
		return float64(v.Int64())
	}
	return v.Float()
}

func numFloatKind(recv Value, args []Value) uint8 {
	if recv.K != FUnk {
		return recv.K
	}
	for _, a := range args {
		a = deref(a)
		if a.T == VFloat && a.K != FUnk {
			return a.K
		}
	}
	return FUnk
}

func numF1(f func(float64) float64) NativeMethod {
	return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		return floatV(recv.K, f(recv.Float()))
	}
}

func numF2(f func(a, b float64) float64) NativeMethod {
	return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		return floatV(numFloatKind(*recv, args), f(recv.Float(), numFloatArg(args[0])))
	}
}

func numFmin(a, b float64) float64 {
	switch {
	case math.IsNaN(a):
		return b
	case math.IsNaN(b):
		return a
	case a < b:
		return a
	case b < a:
		return b
	}
	if math.Signbit(a) {
		return a
	}
	return b
}

func numFmax(a, b float64) float64 {
	switch {
	case math.IsNaN(a):
		return b
	case math.IsNaN(b):
		return a
	case a > b:
		return a
	case b > a:
		return b
	}
	if math.Signbit(a) {
		return b
	}
	return a
}

func numPowi64(a float64, n int32) float64 {
	recip := n < 0
	r := 1.0
	for {
		if n&1 != 0 {
			r *= a
		}
		n /= 2
		if n == 0 {
			break
		}
		a *= a
	}
	if recip {
		return 1 / r
	}
	return r
}

func numPowi32(a float32, n int32) float32 {
	recip := n < 0
	r := float32(1)
	for {
		if n&1 != 0 {
			r *= a
		}
		n /= 2
		if n == 0 {
			break
		}
		a *= a
	}
	if recip {
		return 1 / r
	}
	return r
}

func numTotalKey64(f float64) int64 {
	b := int64(math.Float64bits(f))
	return b ^ int64(uint64(b>>63)>>1)
}

func numTotalKey32(f float64) int64 {
	b := int32(math.Float32bits(float32(f)))
	return int64(b ^ int32(uint32(b>>31)>>1))
}

func numFloatMin(k uint8) float64 {
	if k == F32 {
		return 1.17549435e-38
	}
	return 2.2250738585072014e-308
}

func (in *Interp) fpCategory(f float64, k uint8) Value {
	idx := 4
	switch {
	case math.IsNaN(f):
		idx = 0
	case math.IsInf(f, 0):
		idx = 1
	case f == 0:
		idx = 2
	case math.Abs(f) < numFloatMin(k):
		idx = 3
	}
	d := in.stdType("num", "FpCategory")
	return Value{T: VEnum, R: d.Variants[idx].unit}
}

var numFloatConsts = []struct {
	name string
	v    float64
}{
	{"PI", math.Pi}, {"TAU", 2 * math.Pi}, {"E", math.E},
	{"SQRT_2", math.Sqrt2}, {"LN_2", math.Ln2}, {"LN_10", math.Ln10},
	{"LOG2_E", math.Log2E}, {"LOG10_E", math.Log10E},
	{"LOG2_10", 3.32192809488736234787031942948939018}, {"LOG10_2", 0.301029995663981195213738894724493027},
	{"FRAC_PI_2", math.Pi / 2}, {"FRAC_PI_3", math.Pi / 3}, {"FRAC_PI_4", math.Pi / 4},
	{"FRAC_PI_6", math.Pi / 6}, {"FRAC_PI_8", math.Pi / 8},
	{"FRAC_1_PI", 1 / math.Pi}, {"FRAC_2_PI", 2 / math.Pi},
	{"FRAC_1_SQRT_2", 1 / math.Sqrt2}, {"FRAC_2_SQRT_PI", 2 / math.SqrtPi},
}

func numFloatAssocConsts(k uint8) map[string]Value {
	m := map[string]Value{}
	if k == F32 {
		m["MAX"] = floatV(k, math.MaxFloat32)
		m["MIN"] = floatV(k, -math.MaxFloat32)
		m["EPSILON"] = floatV(k, 1.1920929e-7)
		m["MIN_POSITIVE"] = floatV(k, 1.17549435e-38)
		m["MANTISSA_DIGITS"] = uintV(U32, 24)
		m["DIGITS"] = uintV(U32, 6)
		m["MAX_EXP"] = intV(I32, 128)
		m["MIN_EXP"] = intV(I32, -125)
		m["MAX_10_EXP"] = intV(I32, 38)
		m["MIN_10_EXP"] = intV(I32, -37)
	} else {
		m["MAX"] = floatV(k, math.MaxFloat64)
		m["MIN"] = floatV(k, -math.MaxFloat64)
		m["EPSILON"] = floatV(k, 2.220446049250313e-16)
		m["MIN_POSITIVE"] = floatV(k, 2.2250738585072014e-308)
		m["MANTISSA_DIGITS"] = uintV(U32, 53)
		m["DIGITS"] = uintV(U32, 15)
		m["MAX_EXP"] = intV(I32, 1024)
		m["MIN_EXP"] = intV(I32, -1021)
		m["MAX_10_EXP"] = intV(I32, 308)
		m["MIN_10_EXP"] = intV(I32, -307)
	}
	m["RADIX"] = uintV(U32, 2)
	m["INFINITY"] = floatV(k, math.Inf(1))
	m["NEG_INFINITY"] = floatV(k, math.Inf(-1))
	m["NAN"] = floatV(k, math.NaN())
	return m
}

// ---------------------------------------------------------------------------
// Registration

func init() {
	// ---- assoc consts
	for k := I8; k <= Usize; k++ {
		k := k
		assocConstTables[k.String()] = func() map[string]Value {
			return map[string]Value{
				"MIN":  numMinVal(k),
				"MAX":  numMaxVal(k),
				"BITS": uintV(U32, uint64(k.Bits())),
			}
		}
	}
	assocConstTables["f32"] = func() map[string]Value { return numFloatAssocConsts(F32) }
	assocConstTables["f64"] = func() map[string]Value { return numFloatAssocConsts(F64) }
	for _, kc := range []struct {
		name string
		k    uint8
	}{{"f64", F64}, {"f32", F32}} {
		for _, c := range numFloatConsts {
			v := floatV(kc.k, c.v)
			freeConsts["std::"+kc.name+"::consts::"+c.name] = func() Value { return v }
		}
	}

	// ---- integer methods
	m := map[string]NativeMethod{}
	for _, o := range []struct{ n, op string }{{"add", "+"}, {"sub", "-"}, {"mul", "*"}} {
		op := o.op
		m["checked_"+o.n] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			r, ovf, _ := intOp(op, a, numArg(args, 0, k))
			if ovf {
				return noneV()
			}
			return someV(r)
		})
		m["wrapping_"+o.n] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			r, _, _ := intOp(op, a, numArg(args, 0, k))
			return r
		})
		m["saturating_"+o.n] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			b := numArg(args, 0, k)
			r, ovf, _ := intOp(op, a, b)
			if ovf {
				return numSat(k, op, a, b)
			}
			return r
		})
		m["overflowing_"+o.n] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			r, ovf, _ := intOp(op, a, numArg(args, 0, k))
			return tupleV(r, boolV(ovf))
		})
	}
	for _, o := range []struct{ n, op, zeroMsg, ovfMsg string }{
		{"div", "/", "attempt to divide by zero", "attempt to divide with overflow"},
		{"rem", "%", "attempt to calculate the remainder with a divisor of zero", "attempt to calculate the remainder with overflow"},
	} {
		o := o
		m["checked_"+o.n] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			r, ovf, zero := numDivRem(o.op, k, a, numArg(args, 0, k))
			if ovf || zero {
				return noneV()
			}
			return someV(r)
		})
		m["wrapping_"+o.n] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			r, _, zero := numDivRem(o.op, k, a, numArg(args, 0, k))
			if zero {
				in.panicf(c.pos, "%s", o.zeroMsg)
			}
			return r
		})
		m["saturating_"+o.n] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			r, ovf, zero := numDivRem(o.op, k, a, numArg(args, 0, k))
			if zero {
				in.panicf(c.pos, "%s", o.zeroMsg)
			}
			if ovf {
				return numMaxVal(k)
			}
			return r
		})
		m["overflowing_"+o.n] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			r, ovf, zero := numDivRem(o.op, k, a, numArg(args, 0, k))
			if zero {
				in.panicf(c.pos, "%s", o.zeroMsg)
			}
			return tupleV(r, boolV(ovf))
		})
	}
	// euclidean division
	m["div_euclid"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		q, _, zero, ovf := numEuclid(k, a, numArg(args, 0, k))
		if zero {
			in.panicf(c.pos, "attempt to divide by zero")
		}
		if ovf {
			in.panicf(c.pos, "attempt to divide with overflow")
		}
		return q
	})
	m["rem_euclid"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		_, r, zero, ovf := numEuclid(k, a, numArg(args, 0, k))
		if zero {
			in.panicf(c.pos, "attempt to calculate the remainder with a divisor of zero")
		}
		if ovf {
			in.panicf(c.pos, "attempt to calculate the remainder with overflow")
		}
		return r
	})
	m["checked_div_euclid"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		q, _, zero, ovf := numEuclid(k, a, numArg(args, 0, k))
		if zero || ovf {
			return noneV()
		}
		return someV(q)
	})
	m["checked_rem_euclid"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		_, r, zero, ovf := numEuclid(k, a, numArg(args, 0, k))
		if zero || ovf {
			return noneV()
		}
		return someV(r)
	})
	m["wrapping_div_euclid"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		q, _, zero, _ := numEuclid(k, a, numArg(args, 0, k))
		if zero {
			in.panicf(c.pos, "attempt to divide by zero")
		}
		return q
	})
	m["wrapping_rem_euclid"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		_, r, zero, _ := numEuclid(k, a, numArg(args, 0, k))
		if zero {
			in.panicf(c.pos, "attempt to calculate the remainder with a divisor of zero")
		}
		return r
	})
	m["overflowing_div_euclid"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		q, _, zero, ovf := numEuclid(k, a, numArg(args, 0, k))
		if zero {
			in.panicf(c.pos, "attempt to divide by zero")
		}
		return tupleV(q, boolV(ovf))
	})
	m["overflowing_rem_euclid"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		_, r, zero, ovf := numEuclid(k, a, numArg(args, 0, k))
		if zero {
			in.panicf(c.pos, "attempt to calculate the remainder with a divisor of zero")
		}
		return tupleV(r, boolV(ovf))
	})
	m["div_ceil"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		b := numArg(args, 0, k)
		q, ovf, zero := numDivRem("/", k, a, b)
		if zero {
			in.panicf(c.pos, "attempt to divide by zero")
		}
		if ovf {
			in.panicf(c.pos, "attempt to divide with overflow")
		}
		r, _, _ := numDivRem("%", k, a, b)
		if !numIsZero(r) && (numSign(r) > 0) == (numSign(b) > 0) {
			q, _, _ = intOp("+", q, intV(k, 1))
		}
		return q
	})
	m["next_multiple_of"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		b := numArg(args, 0, k)
		r, _, zero := numDivRem("%", k, a, b)
		if zero {
			in.panicf(c.pos, "attempt to calculate the remainder with a divisor of zero")
		}
		if numIsZero(r) {
			return a
		}
		d, _, _ := intOp("-", b, r)
		s, ovf, _ := intOp("+", a, d)
		if ovf {
			in.panicf(c.pos, "attempt to add with overflow")
		}
		return s
	})
	m["is_multiple_of"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		b := numArg(args, 0, k)
		if numIsZero(b) {
			return boolV(numIsZero(a))
		}
		r, _, _ := numDivRem("%", k, a, b)
		return boolV(numIsZero(r))
	})

	// pow
	m["pow"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		r, ovf := numPow(k, a, numU32(args, 0))
		if ovf {
			in.panicf(c.pos, "attempt to multiply with overflow")
		}
		return r
	})
	m["checked_pow"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		r, ovf := numPow(k, a, numU32(args, 0))
		if ovf {
			return noneV()
		}
		return someV(r)
	})
	m["wrapping_pow"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		r, _ := numPow(k, a, numU32(args, 0))
		return r
	})
	m["overflowing_pow"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		r, ovf := numPow(k, a, numU32(args, 0))
		return tupleV(r, boolV(ovf))
	})
	m["saturating_pow"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		exp := numU32(args, 0)
		r, ovf := numPow(k, a, exp)
		if !ovf {
			return r
		}
		if k.Signed() && numNeg(a) && exp&1 == 1 {
			return numMinVal(k)
		}
		return numMaxVal(k)
	})

	// neg / abs
	m["checked_neg"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		r, ovf := numNegate(k, a)
		if ovf {
			return noneV()
		}
		return someV(r)
	})
	m["wrapping_neg"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		r, _ := numNegate(k, a)
		return r
	})
	m["overflowing_neg"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		r, ovf := numNegate(k, a)
		return tupleV(r, boolV(ovf))
	})
	m["saturating_neg"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		r, ovf := numNegate(k, a)
		if ovf {
			return numMaxVal(k)
		}
		return r
	})
	m["abs"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		if !numNeg(a) {
			return a
		}
		r, ovf := numNegate(k, a)
		if ovf {
			in.panicf(c.pos, "attempt to negate with overflow")
		}
		return r
	})
	m["checked_abs"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		if !numNeg(a) {
			return someV(a)
		}
		r, ovf := numNegate(k, a)
		if ovf {
			return noneV()
		}
		return someV(r)
	})
	m["wrapping_abs"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		if !numNeg(a) {
			return a
		}
		r, _ := numNegate(k, a)
		return r
	})
	m["overflowing_abs"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		if !numNeg(a) {
			return tupleV(a, boolV(false))
		}
		r, ovf := numNegate(k, a)
		return tupleV(r, boolV(ovf))
	})
	m["saturating_abs"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		if !numNeg(a) {
			return a
		}
		r, ovf := numNegate(k, a)
		if ovf {
			return numMaxVal(k)
		}
		return r
	})
	m["unsigned_abs"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		r := a
		if numNeg(a) {
			r, _ = numNegate(k, a)
		}
		return castInt(r, numUnsignedOf(k))
	})
	m["abs_diff"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		b := numArg(args, 0, k)
		uk := numUnsignedOf(k)
		hi, lo := a, b
		if numCompare(a, b) < 0 {
			hi, lo = b, a
		}
		if k == I128 || k == U128 {
			return normBig(uk, new(big.Int).Sub(hi.Big(), lo.Big()))
		}
		return truncInt(uk, lowBits(hi)-lowBits(lo))
	})
	m["signum"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		return intV(k, int64(numSign(a)))
	})
	m["is_positive"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		return boolV(numSign(a) > 0)
	})
	m["is_negative"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		return boolV(numSign(a) < 0)
	})

	// shifts
	for _, o := range []struct{ n, op string }{{"shl", "<<"}, {"shr", ">>"}} {
		op := o.op
		m["checked_"+o.n] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			r, ovf := shiftOp(op, a, uintV(U32, numU32(args, 0)))
			if ovf {
				return noneV()
			}
			return someV(r)
		})
		m["wrapping_"+o.n] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			r, _ := shiftOp(op, a, uintV(U32, numU32(args, 0)))
			return r
		})
		m["overflowing_"+o.n] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			r, ovf := shiftOp(op, a, uintV(U32, numU32(args, 0)))
			return tupleV(r, boolV(ovf))
		})
	}

	// mixed signedness arithmetic
	mixed := func(name string, op string, selfSigned bool) {
		exact := func(k IntKind, a Value, args []Value) *big.Int {
			b := deref(args[0])
			if b.T == VInt && IntKind(b.K) == IUnk {
				if selfSigned {
					b = castInt(b, numUnsignedOf(k))
				} else {
					b = castInt(b, numSignedOf(k))
				}
			}
			r := new(big.Int)
			if op == "+" {
				return r.Add(a.Big(), b.Big())
			}
			return r.Sub(a.Big(), b.Big())
		}
		m["checked_"+name] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			v, ovf := numWrapBig(k, exact(k, a, args))
			if ovf {
				return noneV()
			}
			return someV(v)
		})
		m["wrapping_"+name] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			v, _ := numWrapBig(k, exact(k, a, args))
			return v
		})
		m["overflowing_"+name] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			v, ovf := numWrapBig(k, exact(k, a, args))
			return tupleV(v, boolV(ovf))
		})
		m["saturating_"+name] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
			r := exact(k, a, args)
			if r.Cmp(intMin(k)) < 0 {
				return numMinVal(k)
			}
			if r.Cmp(intMax(k)) > 0 {
				return numMaxVal(k)
			}
			return fromBig(k, r)
		})
	}
	mixed("add_signed", "+", false)
	mixed("add_unsigned", "+", true)
	mixed("sub_unsigned", "-", true)

	// bit manipulation
	m["count_ones"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		lo, hi := intBits(a)
		return uintV(U32, uint64(bits.OnesCount64(lo)+bits.OnesCount64(hi)))
	})
	m["count_zeros"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		lo, hi := intBits(a)
		return uintV(U32, uint64(int(k.Bits())-bits.OnesCount64(lo)-bits.OnesCount64(hi)))
	})
	m["leading_zeros"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		lo, hi := intBits(a)
		return uintV(U32, uint64(numLeadingZeros(k, lo, hi)))
	})
	m["trailing_zeros"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		lo, hi := intBits(a)
		return uintV(U32, uint64(numTrailingZeros(k, lo, hi)))
	})
	m["leading_ones"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		lo, hi := intBits(a)
		lo, hi = numMask(k, ^lo, ^hi)
		return uintV(U32, uint64(numLeadingZeros(k, lo, hi)))
	})
	m["trailing_ones"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		lo, hi := intBits(a)
		lo, hi = numMask(k, ^lo, ^hi)
		return uintV(U32, uint64(numTrailingZeros(k, lo, hi)))
	})
	m["rotate_left"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		return numRotate(k, a, numU32(args, 0), true)
	})
	m["rotate_right"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		return numRotate(k, a, numU32(args, 0), false)
	})
	m["swap_bytes"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		return numSwapBytes(k, a)
	})
	m["to_be"] = m["swap_bytes"]
	m["to_le"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value { return a })
	m["reverse_bits"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		lo, hi := intBits(a)
		if k.Bits() == 128 {
			return intFromBits(k, bits.Reverse64(hi), bits.Reverse64(lo))
		}
		return intFromBits(k, bits.Reverse64(lo)>>(64-k.Bits()), 0)
	})
	m["to_be_bytes"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		return numToBytes(k, a, true)
	})
	m["to_le_bytes"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		return numToBytes(k, a, false)
	})
	m["to_ne_bytes"] = m["to_le_bytes"]
	m["cast_signed"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		return castInt(a, numSignedOf(k))
	})
	m["cast_unsigned"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		return castInt(a, numUnsignedOf(k))
	})
	m["is_power_of_two"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		lo, hi := intBits(a)
		return boolV(bits.OnesCount64(lo)+bits.OnesCount64(hi) == 1)
	})
	nextPow2 := func(k IntKind, a Value) (Value, bool) {
		if numCompare(a, intV(k, 1)) <= 0 {
			return intV(k, 1), false
		}
		one := big.NewInt(1)
		x := new(big.Int).Sub(a.Big(), one)
		n := x.BitLen()
		r := new(big.Int).Lsh(one, uint(n))
		return numWrapBig(k, r)
	}
	m["next_power_of_two"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		r, ovf := nextPow2(k, a)
		if ovf {
			in.panicf(c.pos, "attempt to add with overflow")
		}
		return r
	})
	m["checked_next_power_of_two"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		r, ovf := nextPow2(k, a)
		if ovf {
			return noneV()
		}
		return someV(r)
	})

	// logs and roots
	logPanic := func(in *Interp, c *callCtx) {
		in.panicf(c.pos, "argument of integer logarithm must be positive")
	}
	m["ilog2"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		if numSign(a) <= 0 {
			logPanic(in, c)
		}
		return uintV(U32, uint64(numILog2(a)))
	})
	m["ilog10"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		if numSign(a) <= 0 {
			logPanic(in, c)
		}
		return uintV(U32, uint64(numILog10(a)))
	})
	m["ilog"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		base := numArg(args, 0, k)
		if numCompare(base, intV(k, 2)) < 0 {
			in.panicf(c.pos, "base of integer logarithm must be at least 2")
		}
		if numSign(a) <= 0 {
			logPanic(in, c)
		}
		return uintV(U32, uint64(numILog(a, base.Big())))
	})
	m["checked_ilog2"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		if numSign(a) <= 0 {
			return noneV()
		}
		return someV(uintV(U32, uint64(numILog2(a))))
	})
	m["checked_ilog10"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		if numSign(a) <= 0 {
			return noneV()
		}
		return someV(uintV(U32, uint64(numILog10(a))))
	})
	m["checked_ilog"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		base := numArg(args, 0, k)
		if numSign(a) <= 0 || numCompare(base, intV(k, 2)) < 0 {
			return noneV()
		}
		return someV(uintV(U32, uint64(numILog(a, base.Big()))))
	})
	m["isqrt"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		if numNeg(a) {
			in.panicf(c.pos, "argument of integer square root cannot be negative")
		}
		return numISqrt(a)
	})
	m["checked_isqrt"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		if numNeg(a) {
			return noneV()
		}
		return someV(numISqrt(a))
	})
	m["clamp"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		lo, hi := numArg(args, 0, k), numArg(args, 1, k)
		if numCompare(lo, hi) > 0 {
			in.panicf(c.pos, "assertion failed: min <= max")
		}
		if numCompare(a, lo) < 0 {
			return lo
		}
		if numCompare(a, hi) > 0 {
			return hi
		}
		return a
	})
	m["midpoint"] = numM(func(in *Interp, k IntKind, a Value, args []Value, c *callCtx) Value {
		s := new(big.Int).Add(a.Big(), numArg(args, 0, k).Big())
		if k.Signed() {
			s.Quo(s, big.NewInt(2))
		} else {
			s.Rsh(s, 1)
		}
		return fromBig(k, s)
	})
	methods("int", m)

	// u8 ASCII helpers
	methods("u8", map[string]NativeMethod{
		"is_ascii":              numAsciiPred(func(b byte) bool { return b < 128 }),
		"is_ascii_alphabetic":   numAsciiPred(func(b byte) bool { return b|0x20 >= 'a' && b|0x20 <= 'z' }),
		"is_ascii_digit":        numAsciiPred(func(b byte) bool { return b >= '0' && b <= '9' }),
		"is_ascii_hexdigit":     numAsciiPred(numAsciiHex),
		"is_ascii_alphanumeric": numAsciiPred(func(b byte) bool { return b >= '0' && b <= '9' || b|0x20 >= 'a' && b|0x20 <= 'z' }),
		"is_ascii_uppercase":    numAsciiPred(func(b byte) bool { return b >= 'A' && b <= 'Z' }),
		"is_ascii_lowercase":    numAsciiPred(func(b byte) bool { return b >= 'a' && b <= 'z' }),
		"is_ascii_punctuation":  numAsciiPred(numAsciiPunct),
		"is_ascii_graphic":      numAsciiPred(func(b byte) bool { return b >= 0x21 && b <= 0x7e }),
		"is_ascii_whitespace":   numAsciiPred(numAsciiSpace),
		"is_ascii_control":      numAsciiPred(func(b byte) bool { return b < 32 || b == 127 }),
		"to_ascii_uppercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			b := byte(recv.N)
			if b >= 'a' && b <= 'z' {
				b -= 32
			}
			return Value{T: VInt, K: recv.K, N: uint64(b)}
		},
		"to_ascii_lowercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			b := byte(recv.N)
			if b >= 'A' && b <= 'Z' {
				b += 32
			}
			return Value{T: VInt, K: recv.K, N: uint64(b)}
		},
		"make_ascii_uppercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if b := byte(recv.N); b >= 'a' && b <= 'z' {
				recv.N = uint64(b - 32)
			}
			return unitV
		},
		"make_ascii_lowercase": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if b := byte(recv.N); b >= 'A' && b <= 'Z' {
				recv.N = uint64(b + 32)
			}
			return unitV
		},
		"eq_ignore_ascii_case": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(numAsciiLower(byte(recv.N)) == numAsciiLower(byte(deref(args[0]).N)))
		},
	})

	// ---- integer associated functions
	assocFns("int", map[string]NativeFn{
		"from_str_radix": func(in *Interp, args []Value, want *Ty) Value {
			radix := uint64(deref(args[1]).Int64())
			if radix < 2 || radix > 36 {
				in.panicf(in.callPos, "from_ascii_radix: radix must lie in the range `[2, 36]`")
			}
			return in.parseIntResult(deref(args[0]).Str(), numKindFromWant(want), radix)
		},
		"from_str": func(in *Interp, args []Value, want *Ty) Value {
			return in.parseIntResult(deref(args[0]).Str(), numKindFromWant(want), 10)
		},
		"from": func(in *Interp, args []Value, want *Ty) Value {
			k := numKindFromWant(want)
			v := deref(args[0])
			switch v.T {
			case VInt:
				return castInt(v, k)
			case VBool, VChar:
				return truncInt(k, v.N)
			}
			return args[0]
		},
		"try_from": func(in *Interp, args []Value, want *Ty) Value {
			return in.tryConvert(deref(args[0]), defTy(intDefs[numKindFromWant(want)]), syntax.Pos{})
		},
		"min_value": func(in *Interp, args []Value, want *Ty) Value { return numMinVal(numKindFromWant(want)) },
		"max_value": func(in *Interp, args []Value, want *Ty) Value { return numMaxVal(numKindFromWant(want)) },
		"from_be_bytes": func(in *Interp, args []Value, want *Ty) Value {
			return in.numFromBytes(numKindFromWant(want), args[0], true)
		},
		"from_le_bytes": func(in *Interp, args []Value, want *Ty) Value {
			return in.numFromBytes(numKindFromWant(want), args[0], false)
		},
		"from_ne_bytes": func(in *Interp, args []Value, want *Ty) Value {
			return in.numFromBytes(numKindFromWant(want), args[0], false)
		},
		"from_be": func(in *Interp, args []Value, want *Ty) Value {
			k := numKindFromWant(want)
			return numSwapBytes(k, castInt(deref(args[0]), k))
		},
		"from_le": func(in *Interp, args []Value, want *Ty) Value {
			return castInt(deref(args[0]), numKindFromWant(want))
		},
	})

	// ---- floats
	f := map[string]NativeMethod{
		"sqrt":            numF1(math.Sqrt),
		"cbrt":            numF1(numCbrt),
		"exp":             numF1(crExp),
		"exp2":            numF1(crExp2),
		"exp_m1":          numF1(math.Expm1),
		"ln":              numF1(crLn),
		"ln_1p":           numF1(math.Log1p),
		"log2":            numF1(crLog2),
		"log10":           numF1(crLog10),
		"sin":             numF1(crSin),
		"cos":             numF1(crCos),
		"tan":             numF1(crTan),
		"asin":            numF1(crAsin),
		"acos":            numF1(crAcos),
		"atan":            numF1(crAtan),
		"sinh":            numF1(numSinh),
		"cosh":            numF1(numCosh),
		"tanh":            numF1(numTanh),
		"asinh":           numF1(numAsinh),
		"acosh":           numF1(numAcosh),
		"atanh":           numF1(numAtanh),
		"floor":           numF1(math.Floor),
		"ceil":            numF1(math.Ceil),
		"round":           numF1(math.Round),
		"round_ties_even": numF1(math.RoundToEven),
		"trunc":           numF1(math.Trunc),
		"fract":           numF1(func(x float64) float64 { return x - math.Trunc(x) }),
		"abs":             numF1(math.Abs),
		"recip":           numF1(func(x float64) float64 { return 1 / x }),
		"signum": numF1(func(x float64) float64 {
			if math.IsNaN(x) {
				return x
			}
			return math.Copysign(1, x)
		}),
		"atan2":    numF2(crAtan2),
		"hypot":    numF2(crHypot),
		"powf":     numF2(crPow),
		"copysign": numF2(math.Copysign),
		"min":      numF2(numFmin),
		"max":      numF2(numFmax),
		"log":      numF2(func(x, b float64) float64 { return crLn(x) / crLn(b) }),
		"rem_euclid": numF2(func(x, y float64) float64 {
			r := math.Mod(x, y)
			if r < 0 {
				return r + math.Abs(y)
			}
			return r
		}),
		"div_euclid": numF2(func(x, y float64) float64 {
			q := math.Trunc(x / y)
			if math.Mod(x, y) < 0 {
				if y > 0 {
					return q - 1
				}
				return q + 1
			}
			return q
		}),
		"midpoint": numF2(func(x, y float64) float64 { return (x + y) / 2 }),
		"powi": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			n := int32(deref(args[0]).Int64())
			if recv.K == F32 {
				return floatV(F32, float64(numPowi32(float32(recv.Float()), n)))
			}
			return floatV(recv.K, numPowi64(recv.Float(), n))
		},
		"mul_add": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return floatV(numFloatKind(*recv, args), math.FMA(recv.Float(), numFloatArg(args[0]), numFloatArg(args[1])))
		},
		"clamp": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			x, lo, hi := recv.Float(), numFloatArg(args[0]), numFloatArg(args[1])
			if !(lo <= hi) {
				in.panicf(c.pos, "min > max, or either was NaN. min = %s, max = %s",
					in.debugString(floatV(recv.K, lo)), in.debugString(floatV(recv.K, hi)))
			}
			if x < lo {
				x = lo
			}
			if x > hi {
				x = hi
			}
			return floatV(recv.K, x)
		},
		"sin_cos": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s, co := crSinCos(recv.Float())
			return tupleV(floatV(recv.K, s), floatV(recv.K, co))
		},
		"to_degrees": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if recv.K == F32 {
				return floatV(F32, float64(float32(recv.Float())*float32(57.2957795130823208767981548141051703)))
			}
			return floatV(recv.K, recv.Float()*(180.0/math.Pi))
		},
		"to_radians": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if recv.K == F32 {
				return floatV(F32, float64(float32(recv.Float())*(float32(math.Pi)/180)))
			}
			return floatV(recv.K, recv.Float()*(math.Pi/180.0))
		},
		"is_nan":           numFPred(func(x float64, k uint8) bool { return math.IsNaN(x) }),
		"is_infinite":      numFPred(func(x float64, k uint8) bool { return math.IsInf(x, 0) }),
		"is_finite":        numFPred(func(x float64, k uint8) bool { return !math.IsInf(x, 0) && !math.IsNaN(x) }),
		"is_sign_positive": numFPred(func(x float64, k uint8) bool { return !math.Signbit(x) }),
		"is_sign_negative": numFPred(func(x float64, k uint8) bool { return math.Signbit(x) }),
		"is_normal": numFPred(func(x float64, k uint8) bool {
			return !math.IsNaN(x) && !math.IsInf(x, 0) && math.Abs(x) >= numFloatMin(k)
		}),
		"is_subnormal": numFPred(func(x float64, k uint8) bool {
			return x != 0 && !math.IsNaN(x) && !math.IsInf(x, 0) && math.Abs(x) < numFloatMin(k)
		}),
		"classify": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.fpCategory(recv.Float(), recv.K)
		},
		"total_cmp": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			o := deref(args[0])
			if recv.K == F32 {
				return orderingV(numCmpInt64(numTotalKey32(recv.Float()), numTotalKey32(o.Float())))
			}
			return orderingV(numCmpInt64(numTotalKey64(recv.Float()), numTotalKey64(o.Float())))
		},
		"next_up": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if recv.K == F32 {
				return floatV(F32, float64(math.Nextafter32(float32(recv.Float()), float32(math.Inf(1)))))
			}
			return floatV(recv.K, math.Nextafter(recv.Float(), math.Inf(1)))
		},
		"next_down": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if recv.K == F32 {
				return floatV(F32, float64(math.Nextafter32(float32(recv.Float()), float32(math.Inf(-1)))))
			}
			return floatV(recv.K, math.Nextafter(recv.Float(), math.Inf(-1)))
		},
		"to_int_unchecked": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			// In range (the caller's safety contract): the truncating cast.
			t := c.want
			if c.turbo != nil && !c.turbo.Paren && len(c.turbo.Args) == 1 && c.turbo.Args[0].Type != nil {
				t = in.resolveTy(c.turbo.Args[0].Type, c.fr)
			}
			if !t.known() {
				fail(c.pos, "type annotations needed for `to_int_unchecked`")
			}
			return in.castTo(*recv, t, c.pos)
		},
		"to_bits": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if recv.K == F32 {
				return uintV(U32, uint64(math.Float32bits(float32(recv.Float()))))
			}
			return uintV(U64, recv.N)
		},
		"to_be_bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if recv.K == F32 {
				return numToBytes(U32, uintV(U32, uint64(math.Float32bits(float32(recv.Float())))), true)
			}
			return numToBytes(U64, uintV(U64, recv.N), true)
		},
		"to_le_bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if recv.K == F32 {
				return numToBytes(U32, uintV(U32, uint64(math.Float32bits(float32(recv.Float())))), false)
			}
			return numToBytes(U64, uintV(U64, recv.N), false)
		},
		"to_ne_bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if recv.K == F32 {
				return numToBytes(U32, uintV(U32, uint64(math.Float32bits(float32(recv.Float())))), false)
			}
			return numToBytes(U64, uintV(U64, recv.N), false)
		},
	}
	methods("float", f)
	floatFromBytes := func(big_ bool) NativeFn {
		return func(in *Interp, args []Value, want *Ty) Value {
			k := numFloatKindFromWant(want)
			if k == F32 {
				b := in.numFromBytes(U32, args[0], big_)
				return floatV(F32, float64(math.Float32frombits(uint32(b.N))))
			}
			b := in.numFromBytes(U64, args[0], big_)
			return Value{T: VFloat, K: F64, N: b.N}
		}
	}
	assocFns("float", map[string]NativeFn{
		"from_bits": func(in *Interp, args []Value, want *Ty) Value {
			k := numFloatKindFromWant(want)
			b := deref(args[0])
			if k == F32 {
				return floatV(F32, float64(math.Float32frombits(uint32(b.N))))
			}
			return Value{T: VFloat, K: F64, N: b.N}
		},
		"from_be_bytes": floatFromBytes(true),
		"from_le_bytes": floatFromBytes(false),
		"from_ne_bytes": floatFromBytes(false),
		"from_str": func(in *Interp, args []Value, want *Ty) Value {
			return in.parseFloatResult(deref(args[0]).Str(), numFloatKindFromWant(want))
		},
		"from": func(in *Interp, args []Value, want *Ty) Value {
			k := numFloatKindFromWant(want)
			v := deref(args[0])
			switch v.T {
			case VInt:
				if v.R != nil {
					f, _ := new(big.Float).SetInt(v.Big()).Float64()
					return floatV(k, f)
				}
				if IntKind(v.K).Signed() || IntKind(v.K) == IUnk {
					return floatV(k, float64(int64(v.N)))
				}
				return floatV(k, float64(v.N))
			case VFloat:
				return floatV(k, v.Float())
			case VBool:
				return floatV(k, float64(v.N))
			}
			return args[0]
		},
	})

	// ---- bool
	methods("bool", map[string]NativeMethod{
		"then": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if recv.N == 0 {
				return noneV()
			}
			return someV(in.callValue(args[0], nil, c.want.arg(0), c.pos))
		},
		"then_some": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if recv.N == 0 {
				return noneV()
			}
			return someV(args[0])
		},
	})
	assocFns("bool", map[string]NativeFn{
		"from_str": func(in *Interp, args []Value, want *Ty) Value {
			return numParseBoolResult(deref(args[0]).Str())
		},
	})
}

func numCmpInt64(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func numFPred(f func(x float64, k uint8) bool) NativeMethod {
	return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		return boolV(f(recv.Float(), recv.K))
	}
}

func numParseBoolResult(s string) Value {
	switch s {
	case "true":
		return okV(boolV(true))
	case "false":
		return okV(boolV(false))
	}
	return errV2(nativeV(&ParseBoolError{}))
}

func numAsciiPred(f func(b byte) bool) NativeMethod {
	return func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		return boolV(recv.N < 128 && f(byte(recv.N)))
	}
}

func numAsciiHex(b byte) bool {
	return b >= '0' && b <= '9' || b|0x20 >= 'a' && b|0x20 <= 'f'
}

func numAsciiPunct(b byte) bool {
	return b >= '!' && b <= '/' || b >= ':' && b <= '@' || b >= '[' && b <= '`' || b >= '{' && b <= '~'
}

func numAsciiSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\x0c'
}

func numAsciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + 32
	}
	return b
}
