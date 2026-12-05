package interp

import (
	"math"
	"math/big"
	"sync"
)

// Correctly rounded elementary functions. Rust calls the platform libm
// (glibc), whose exp/log/pow/sin/cos are correctly rounded in all but a few
// hundredths of a percent of cases, while Go's math package is only accurate
// to about one ulp (e.g. math.Log10(1e15) != 15). The functions below
// evaluate with big.Float arithmetic (mpWork bits plus guard bits) and round
// once to float64.

const mpWork = 112

var (
	mpOnce sync.Once
	mpPi   *big.Float // 1400 bits
	mpLn2  *big.Float // 480 bits
)

func mpNew(p uint) *big.Float { return new(big.Float).SetPrec(p) }

func mpF(x float64, p uint) *big.Float { return mpNew(p).SetFloat64(x) }

func mpInit() {
	mpOnce.Do(func() {
		mpPi = mpComputePi(1400)
		mpLn2 = mpComputeLn2(480)
	})
}

// mpExpOf returns the binary exponent of f (f == m * 2^e, 0.5 <= |m| < 1).
func mpExpOf(f *big.Float) int {
	if f.Sign() == 0 {
		return math.MinInt32
	}
	return f.MantExp(nil)
}

// mpAtanInv computes atan(1/n).
func mpAtanInv(n int64, p uint) *big.Float {
	nn := mpNew(p).SetInt64(n)
	n2 := mpNew(p).Mul(nn, nn)
	pw := mpNew(p).Quo(mpF(1, p), nn)
	sum := mpNew(p).Set(pw)
	for k := 1; ; k++ {
		pw.Quo(pw, n2)
		t := mpNew(p).Quo(pw, mpNew(p).SetInt64(int64(2*k+1)))
		if k&1 == 1 {
			sum.Sub(sum, t)
		} else {
			sum.Add(sum, t)
		}
		if mpExpOf(t) < mpExpOf(sum)-int(p)-4 {
			return sum
		}
	}
}

func mpComputePi(p uint) *big.Float {
	w := p + 32
	a := mpAtanInv(5, w)
	a.Mul(a, mpF(16, w))
	b := mpAtanInv(239, w)
	b.Mul(b, mpF(4, w))
	return mpNew(p).Sub(a, b)
}

func mpComputeLn2(p uint) *big.Float {
	w := p + 32
	// ln 2 = 2 atanh(1/3)
	third := mpNew(w).Quo(mpF(1, w), mpF(3, w))
	z2 := mpNew(w).Mul(third, third)
	term := mpNew(w).Set(third)
	sum := mpNew(w).Set(third)
	for k := 1; ; k++ {
		term.Mul(term, z2)
		t := mpNew(w).Quo(term, mpNew(w).SetInt64(int64(2*k+1)))
		sum.Add(sum, t)
		if mpExpOf(t) < mpExpOf(sum)-int(w)-4 {
			break
		}
	}
	return mpNew(p).Mul(sum, mpF(2, w))
}

// mpLn computes ln(x) for x > 0.
func mpLn(x *big.Float, p uint) *big.Float {
	mpInit()
	w := p + 32
	e := x.MantExp(nil)
	m := mpNew(w).SetMantExp(x, -e)
	if m.Cmp(mpF(0.7071067811865476, w)) < 0 {
		m.Mul(m, mpF(2, w))
		e--
	}
	one := mpF(1, w)
	z := mpNew(w).Quo(mpNew(w).Sub(m, one), mpNew(w).Add(m, one))
	sum := mpNew(w)
	if z.Sign() != 0 {
		z2 := mpNew(w).Mul(z, z)
		term := mpNew(w).Set(z)
		sum.Set(z)
		for k := 1; ; k++ {
			term.Mul(term, z2)
			t := mpNew(w).Quo(term, mpNew(w).SetInt64(int64(2*k+1)))
			sum.Add(sum, t)
			if mpExpOf(t) < mpExpOf(sum)-int(w)-4 {
				break
			}
		}
		sum.Mul(sum, mpF(2, w))
	}
	if e != 0 {
		ln2 := mpNew(w).Set(mpLn2)
		sum.Add(sum, ln2.Mul(ln2, mpNew(w).SetInt64(int64(e))))
	}
	return sum
}

// mpExp computes e^x for moderate |x| (< 1e5).
func mpExp(x *big.Float, p uint) *big.Float {
	mpInit()
	w := p + 40
	xf, _ := x.Float64()
	k := math.Round(xf / math.Ln2)
	r := mpNew(w).Mul(mpF(k, w), mpNew(w).Set(mpLn2))
	r.Sub(mpNew(w).Set(x), r)
	const s = 12
	r.SetMantExp(r, -s)
	sum := mpF(1, w)
	term := mpF(1, w)
	for n := 1; ; n++ {
		term.Mul(term, r)
		term.Quo(term, mpNew(w).SetInt64(int64(n)))
		sum.Add(sum, term)
		if term.Sign() == 0 || mpExpOf(term) < -int(w)-4 {
			break
		}
	}
	for i := 0; i < s; i++ {
		sum.Mul(sum, sum)
	}
	return sum.SetMantExp(sum, int(k))
}

// mpSinCos computes sin and cos of a finite float64.
func mpSinCos(x float64) (*big.Float, *big.Float) {
	mpInit()
	_, ex := math.Frexp(x)
	p := uint(mpWork)
	if ex > 0 {
		p += uint(ex)
	}
	w := p + 16
	X := mpF(x, w)
	halfPi := mpNew(w+64).Quo(mpPi, mpF(2, w+64))
	t := mpNew(w+64).Quo(mpNew(w+64).Set(X), halfPi)
	qi, _ := t.Int(nil)
	frac := mpNew(w+64).Sub(t, mpNew(w+64).SetInt(qi))
	half := mpF(0.5, w+64)
	if frac.Cmp(half) > 0 {
		qi.Add(qi, big.NewInt(1))
	} else if frac.Cmp(mpNew(w+64).Neg(half)) < 0 {
		qi.Sub(qi, big.NewInt(1))
	}
	r := mpNew(w+64).Sub(X, mpNew(w+64).Mul(mpNew(w+64).SetInt(qi), halfPi))
	rr := mpNew(w).Set(r)
	r2 := mpNew(w).Mul(rr, rr)
	// sin
	sinS := mpNew(w).Set(rr)
	term := mpNew(w).Set(rr)
	for n := 3; ; n += 2 {
		term.Mul(term, r2)
		term.Quo(term, mpNew(w).SetInt64(int64(n*(n-1))))
		term.Neg(term)
		sinS.Add(sinS, term)
		if term.Sign() == 0 || mpExpOf(term) < mpExpOf(sinS)-int(w)-4 {
			break
		}
	}
	// cos
	cosS := mpF(1, w)
	term = mpF(1, w)
	for n := 2; ; n += 2 {
		term.Mul(term, r2)
		term.Quo(term, mpNew(w).SetInt64(int64(n*(n-1))))
		term.Neg(term)
		cosS.Add(cosS, term)
		if term.Sign() == 0 || mpExpOf(term) < -int(w)-4 {
			break
		}
	}
	switch new(big.Int).And(qi, big.NewInt(3)).Int64() {
	case 1:
		return cosS, sinS.Neg(sinS)
	case 2:
		return sinS.Neg(sinS), cosS.Neg(cosS)
	case 3:
		return cosS.Neg(cosS), sinS
	}
	return sinS, cosS
}

// mpAtan computes atan(x) for any finite x.
func mpAtan(x *big.Float, p uint) *big.Float {
	mpInit()
	w := p + 32
	neg := x.Sign() < 0
	ax := mpNew(w).Abs(x)
	inv := false
	one := mpF(1, w)
	if ax.Cmp(one) > 0 {
		ax.Quo(one, ax)
		inv = true
	}
	for i := 0; i < 4; i++ {
		t := mpNew(w).Mul(ax, ax)
		t.Add(t, one)
		t.Sqrt(t)
		t.Add(t, one)
		ax.Quo(ax, t)
	}
	sum := mpNew(w).Set(ax)
	if ax.Sign() != 0 {
		x2 := mpNew(w).Mul(ax, ax)
		term := mpNew(w).Set(ax)
		for k := 1; ; k++ {
			term.Mul(term, x2)
			term.Neg(term)
			t := mpNew(w).Quo(term, mpNew(w).SetInt64(int64(2*k+1)))
			sum.Add(sum, t)
			if mpExpOf(t) < mpExpOf(sum)-int(w)-4 {
				break
			}
		}
	}
	sum.Mul(sum, mpF(16, w))
	if inv {
		hp := mpNew(w).Quo(mpPi, mpF(2, w))
		sum.Sub(hp, sum)
	}
	if neg {
		sum.Neg(sum)
	}
	return sum
}

// mpToF64 rounds f to the nearest float64 (ties to even), including the
// subnormal range where big.Float rounds ties upward.
func mpToF64(f *big.Float) float64 {
	if f.Sign() != 0 && f.MantExp(nil) < -1021 {
		neg := f.Sign() < 0
		t := new(big.Float).SetPrec(f.Prec()+8).SetMantExp(new(big.Float).Abs(f), 1074)
		i, _ := t.Int(nil)
		rem := new(big.Float).Sub(t, new(big.Float).SetPrec(t.Prec()).SetInt(i))
		switch c := rem.Cmp(big.NewFloat(0.5)); {
		case c > 0, c == 0 && i.Bit(0) == 1:
			i.Add(i, big.NewInt(1))
		}
		r := math.Ldexp(float64(i.Int64()), -1074)
		if neg {
			return -r
		}
		return r
	}
	r, _ := f.Float64()
	return r
}

func mpSpecial(xs ...float64) bool {
	for _, x := range xs {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return true
		}
	}
	return false
}

func crExp(x float64) float64 {
	if mpSpecial(x) || x == 0 || x > 709.8 || x < -745.2 {
		return math.Exp(x)
	}
	return mpToF64(mpExp(mpF(x, mpWork), mpWork))
}

func crExp2(x float64) float64 {
	if mpSpecial(x) || x == 0 || x >= 1024 || x < -1076 {
		return math.Exp2(x)
	}
	if x == math.Trunc(x) {
		return math.Ldexp(1, int(x))
	}
	mpInit()
	t := mpNew(mpWork+16).Mul(mpF(x, mpWork+16), mpNew(mpWork+16).Set(mpLn2))
	return mpToF64(mpExp(t, mpWork))
}

func crLn(x float64) float64 {
	if mpSpecial(x) || x <= 0 || x == 1 {
		return math.Log(x)
	}
	return mpToF64(mpLn(mpF(x, mpWork), mpWork))
}

func crLog2(x float64) float64 {
	if mpSpecial(x) || x <= 0 || x == 1 {
		return math.Log2(x)
	}
	if fr, e := math.Frexp(x); fr == 0.5 {
		return float64(e - 1)
	}
	mpInit()
	l := mpLn(mpF(x, mpWork+16), mpWork+16)
	return mpToF64(l.Quo(l, mpNew(mpWork+16).Set(mpLn2)))
}

// crLog10 follows glibc's e_log10.c (fdlibm), which is not correctly
// rounded but is what Rust programs observe.
func crLog10(x float64) float64 {
	if mpSpecial(x) || x <= 0 {
		return math.Log10(x)
	}
	const (
		two54     = 1.80143985094819840000e+16
		ivln10    = 4.34294481903251816668e-01
		log10_2hi = 3.01029995663611771306e-01
		log10_2lo = 3.69423907715893078616e-13
	)
	hx := int32(math.Float64bits(x) >> 32)
	k := int32(0)
	if hx < 0x00100000 {
		k -= 54
		x *= two54
		hx = int32(math.Float64bits(x) >> 32)
	}
	k += (hx >> 20) - 1023
	i := int32((uint32(k) & 0x80000000) >> 31)
	hx = (hx & 0x000fffff) | ((0x3ff - i) << 20)
	y := float64(k + i)
	bits := math.Float64bits(x)
	bits = uint64(uint32(hx))<<32 | bits&0xffffffff
	x = math.Float64frombits(bits)
	z := y*log10_2lo + ivln10*crLn(x)
	return z + y*log10_2hi
}

func crPow(x, y float64) float64 {
	if mpSpecial(x, y) || x == 0 || y == 0 || x == 1 {
		return math.Pow(x, y)
	}
	neg := false
	if x < 0 {
		if y != math.Trunc(y) {
			return math.NaN()
		}
		neg = math.Mod(y, 2) != 0
		x = -x
	}
	var r float64
	if fr, e := math.Frexp(x); fr == 0.5 && math.Abs(y) < 1e4 && math.FMA(float64(e-1), y, -float64(e-1)*y) == 0 &&
		float64(e-1)*y == math.Trunc(float64(e-1)*y) {
		// 2^k to an exponent making the result an exact power of two.
		r = math.Ldexp(1, int(float64(e-1)*y))
	} else if y == math.Trunc(y) && math.Abs(y) <= 64 {
		// exact integer powers (ties must round to even like libm).
		n := int(math.Abs(y))
		p := uint(53*n + 64)
		acc := mpF(1, p)
		base := mpF(x, p)
		for n > 0 {
			if n&1 == 1 {
				acc.Mul(acc, base)
			}
			n >>= 1
			if n > 0 {
				base.Mul(base, base)
			}
		}
		if y < 0 {
			acc = mpNew(mpWork).Quo(mpF(1, mpWork), acc)
		}
		r = mpToF64(acc)
	} else {
		l := mpLn(mpF(x, mpWork), mpWork)
		l.Mul(l, mpF(y, mpWork))
		lf, _ := l.Float64()
		switch {
		case lf > 710:
			r = math.Inf(1)
		case lf < -746:
			r = 0
		default:
			r = mpToF64(mpExp(l, mpWork))
		}
	}
	if neg {
		return -r
	}
	return r
}

func crSin(x float64) float64 {
	if mpSpecial(x) || x == 0 {
		return math.Sin(x)
	}
	s, _ := mpSinCos(x)
	return mpToF64(s)
}

func crCos(x float64) float64 {
	if mpSpecial(x) {
		return math.Cos(x)
	}
	if x == 0 {
		return 1
	}
	_, c := mpSinCos(x)
	return mpToF64(c)
}

func crSinCos(x float64) (float64, float64) {
	if mpSpecial(x) || x == 0 {
		return math.Sin(x), math.Cos(x)
	}
	s, c := mpSinCos(x)
	return mpToF64(s), mpToF64(c)
}

func crTan(x float64) float64 {
	if mpSpecial(x) || x == 0 {
		return math.Tan(x)
	}
	s, c := mpSinCos(x)
	return mpToF64(s.Quo(s, c))
}

func crAtan(x float64) float64 {
	if mpSpecial(x) || x == 0 {
		return math.Atan(x)
	}
	return mpToF64(mpAtan(mpF(x, mpWork), mpWork))
}

func crAtan2(y, x float64) float64 {
	if mpSpecial(x, y) || x == 0 || y == 0 {
		return math.Atan2(y, x)
	}
	mpInit()
	q := mpNew(mpWork+32).Quo(mpF(y, mpWork+32), mpF(x, mpWork+32))
	a := mpAtan(q, mpWork)
	if x < 0 {
		if y > 0 {
			a.Add(a, mpNew(mpWork+32).Set(mpPi))
		} else {
			a.Sub(a, mpNew(mpWork+32).Set(mpPi))
		}
	}
	return mpToF64(a)
}

func crAsin(x float64) float64 {
	if mpSpecial(x) || x == 0 || math.Abs(x) >= 1 {
		return math.Asin(x)
	}
	w := uint(mpWork + 32)
	t := mpF(1, w)
	t.Sub(t, mpNew(w).Mul(mpF(x, w), mpF(x, w)))
	t.Sqrt(t)
	return mpToF64(mpAtan(mpNew(w).Quo(mpF(x, w), t), mpWork))
}

func crAcos(x float64) float64 {
	if mpSpecial(x) || x == 0 || math.Abs(x) >= 1 {
		return math.Acos(x)
	}
	w := uint(mpWork + 32)
	t := mpF(1, w)
	t.Sub(t, mpNew(w).Mul(mpF(x, w), mpF(x, w)))
	t.Sqrt(t)
	a := mpAtan(mpNew(w).Quo(t, mpF(x, w)), mpWork)
	if x < 0 {
		a.Add(a, mpNew(w).Set(mpPi))
	}
	return mpToF64(a)
}

func crHypot(x, y float64) float64 {
	if mpSpecial(x, y) || x == 0 || y == 0 {
		return math.Hypot(x, y)
	}
	w := uint(256)
	s := mpNew(w).Mul(mpF(x, w), mpF(x, w))
	s.Add(s, mpNew(w).Mul(mpF(y, w), mpF(y, w)))
	return mpToF64(s.Sqrt(s))
}

// The hyperbolic functions, cbrt, asinh and acosh are correctly rounded by
// the libm Rust links against, so they are evaluated exactly here.

func numExpPair(ax float64) (*big.Float, *big.Float) {
	const w = 320
	e := mpExp(mpF(ax, w), 280)
	inv := mpNew(w).Quo(mpF(1, w), e)
	return e, inv
}

func numSinh(x float64) float64 {
	if mpSpecial(x) || x == 0 || math.Abs(x) < 0x1p-28 {
		return x
	}
	ax := math.Abs(x)
	if ax > 711 {
		return math.Copysign(math.Inf(1), x)
	}
	e, inv := numExpPair(ax)
	e.Sub(e, inv)
	return math.Copysign(mpToF64(e.Quo(e, mpF(2, 320))), x)
}

func numCosh(x float64) float64 {
	if mpSpecial(x) {
		return x * x
	}
	ax := math.Abs(x)
	if ax < 0x1p-28 {
		return 1
	}
	if ax > 711 {
		return math.Inf(1)
	}
	e, inv := numExpPair(ax)
	e.Add(e, inv)
	return mpToF64(e.Quo(e, mpF(2, 320)))
}

func numTanh(x float64) float64 {
	if mpSpecial(x) || x == 0 || math.Abs(x) < 0x1p-28 {
		if math.IsInf(x, 0) {
			return math.Copysign(1, x)
		}
		return x
	}
	ax := math.Abs(x)
	if ax >= 20 {
		return math.Copysign(1, x)
	}
	e, _ := numExpPair(2 * ax)
	n := mpNew(320).Sub(e, mpF(1, 320))
	d := mpNew(320).Add(e, mpF(1, 320))
	return math.Copysign(mpToF64(n.Quo(n, d)), x)
}

func numCbrt(x float64) float64 {
	if mpSpecial(x) || x == 0 {
		return x
	}
	const w = 256
	ax := math.Abs(x)
	X := mpF(ax, w)
	y := mpF(math.Cbrt(ax), w)
	three := mpF(3, w)
	for i := 0; i < 3; i++ {
		t := mpNew(w).Mul(y, y)
		t.Quo(X, t)
		t.Add(t, mpNew(w).Add(y, y))
		y = t.Quo(t, three)
	}
	return math.Copysign(mpToF64(y), x)
}

func numAsinh(x float64) float64 {
	if mpSpecial(x) || x == 0 || math.Abs(x) < 0x1p-28 {
		return x
	}
	const w = 320
	ax := math.Abs(x)
	s := mpNew(w).Mul(mpF(ax, w), mpF(ax, w))
	s.Add(s, mpF(1, w))
	s.Sqrt(s)
	s.Add(s, mpF(ax, w))
	return math.Copysign(mpToF64(mpLn(s, 280)), x)
}

func numAcosh(x float64) float64 {
	switch {
	case x < 1 || math.IsNaN(x):
		return math.NaN()
	case x == 1:
		return 0
	case math.IsInf(x, 1):
		return x
	}
	const w = 320
	s := mpNew(w).Mul(mpF(x, w), mpF(x, w))
	s.Sub(s, mpF(1, w))
	s.Sqrt(s)
	s.Add(s, mpF(x, w))
	return mpToF64(mpLn(s, 280))
}

// numAtanh is Rust's formula 0.5 * ln_1p(2x / (1 - x)).
func numAtanh(x float64) float64 { return 0.5 * math.Log1p(2*x/(1-x)) }
