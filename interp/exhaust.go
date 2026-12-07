package interp

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/TechDufus/go-rust/syntax"
)

// Match exhaustiveness (E0004) by pattern-matrix usefulness (Maranget):
// a match is exhaustive when a wildcard row is not useful after its
// unguarded arms. Constructors are enum variants, booleans, integer and
// char ranges (split at the boundaries the arms use), tuples, structs,
// references, arrays and slices (by length). Anything not understood (a
// constant in a pattern, a 128-bit integer, a foreign enum, a macro that
// does not expand) aborts the check: the match is assumed exhaustive.

type ctorK uint8

const (
	cWild ctorK = iota
	cOr
	cVar
	cBool
	cRange
	cSingle // tuple, struct, reference or array: one constructor
	cSlice
	cOpaque // string and float literals: never an exhaustive set
)

type rng struct{ lo, hi uint64 }

// intDom is the value domain of an integer or char type. Values are
// biased so the minimum is 0.
type intDom struct {
	ranges []rng
	open   bool // usize/isize: never exhaustive without a wildcard
	name   string
	signed bool
	bits   uint
	char   bool
}

type dpat struct {
	k         ctorK
	idx       int // variant index; bool value
	def       *TypeDef
	r         rng
	dom       *intDom
	fields    []*dpat // cVar, cSingle subpatterns; cOr alternatives
	shape     string  // cSingle: "tuple", "ref", "array", or a struct name
	pre       []*dpat // cSlice (a split slice constructor: pre holds its length)
	suf       []*dpat
	rest      bool
	inf       bool   // cRange of a usize/isize: an open upper end (`x..`), as a constructor the values past MAX
	tuple     bool   // cSingle of a tuple struct
	args      []*Ty  // cVar: the enum's type arguments, when known
	text      string // cOpaque
	behindRef bool   // cVar lowered behind a `&`/`&mut` reference
}

var wildP = &dpat{k: cWild}

type exhAbort struct{}

func abortExh() { panic(exhAbort{}) }

type exh struct {
	ck    *checker
	steps int
	// litOpen lowers integer patterns against an unsuffixed integer type
	// (`[{integer}; 3]`) in an open domain no ranges exhaust: enough to find
	// arms earlier ones shadow, never to claim a match exhaustive.
	litOpen   bool
	behindRef bool
}

// catchAbort runs f, reporting false when the analysis gave up.
func catchAbort(f func()) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, abort := r.(exhAbort); !abort {
				panic(r)
			}
			ok = false
		}
	}()
	f()
	return true
}

// exhaustive reports E0004 when the arms of e (scrutinee of type x) leave
// some value unmatched.
func (ck *checker) exhaustive(e *syntax.MatchExpr, x *Ty) {
	if x.known() && x.Def == litIntDef && ck.plainIntArms(e) {
		x = defTy(intDefs[I32]) // nothing fixes the literal's type: i32
	}
	ex := &exh{ck: ck}
	var rows [][]*dpat
	if !catchAbort(func() {
		for _, arm := range e.Arms {
			if !ck.in.cfgAttrs(arm.Attrs) || arm.Guard != nil {
				continue
			}
			rows = append(rows, []*dpat{ex.lower(arm.Pat, x)})
		}
	}) {
		return
	}
	if len(rows) == 0 {
		if ck.certainlyInhabited(x, 0) {
			ck.errorf(e.X.ExprPos(), "E0004", "non-exhaustive patterns: type `%s` is non-empty", diagTypeName(x))
		}
		return
	}
	var useful bool
	var w []string
	if !catchAbort(func() { useful, w = ex.useful(rows, 1) }) {
		return
	}
	if useful {
		ck.errorf(e.X.ExprPos(), "E0004", "non-exhaustive patterns: `%s` not covered", w[0])
	}
}

// refutable reports E0005 when the irrefutable pattern p (of a let without
// else, a parameter or a for loop) of type t leaves some value unmatched.
func (ck *checker) refutable(p syntax.Pat, t *Ty, what string) {
	ex := &exh{ck: ck}
	var useful bool
	var w []string
	if !catchAbort(func() { useful, w = ex.useful([][]*dpat{{ex.lower(p, t)}}, 1) }) || !useful {
		return
	}
	ck.errorf(patStart(p), "E0005", "refutable pattern in %s: pattern `%s` not covered", what, w[0])
}

// ---------------------------------------------------------------------------
// Lowering

func (ex *exh) lower(p syntax.Pat, t *Ty) *dpat {
	ck := ex.ck
	// Match ergonomics: a non-reference pattern against a reference
	// matches the referent.
	if t.known() && t.Def == refDef {
		wrap := true
		switch q := p.(type) {
		case *syntax.RefPat, *syntax.WildPat, *syntax.LitPat, *syntax.ParenPat, *syntax.OrPat:
			wrap = false
		case *syntax.IdentPat:
			wrap = !ck.in.identIsBinding(q, ck.frame())
		}
		if wrap {
			saved := ex.behindRef
			ex.behindRef = true
			sub := ex.lower(p, t.arg(0))
			ex.behindRef = saved
			return &dpat{k: cSingle, shape: "ref", fields: []*dpat{sub}}
		}
	}
	switch p := p.(type) {
	case nil, *syntax.WildPat:
		return wildP
	case *syntax.ParenPat:
		return ex.lower(p.Elem, t)
	case *syntax.IdentPat:
		if ck.in.identIsBinding(p, ck.frame()) {
			if p.Sub != nil {
				return ex.lower(p.Sub, t)
			}
			return wildP
		}
		var ent any
		ck.quiet(func() { ent = ck.in.identEntity(p, ck.frame()) })
		return ex.entity(ent, nil, nil, t)
	case *syntax.PathPat:
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(p.Path, nsValue, ck.mod, nil) })
		if _, ai := ent.(*assocItem); ent == nil || ai {
			if ac := ck.resolveAssocConst(p.Path); ac != nil {
				ent = ac
			}
		}
		return ex.entity(ent, nil, nil, t)
	case *syntax.TupleStructPat:
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(p.Path, nsValue, ck.mod, nil) })
		return ex.entity(ent, p.Elems, nil, t)
	case *syntax.StructPat:
		var ent any
		ck.quiet(func() {
			d, v, _ := ck.in.resolveStructPath(p.Path, ck.frame())
			if v != nil {
				ent = v
			} else if d != nil {
				ent = d
			}
		})
		named := map[string]syntax.Pat{}
		for _, f := range p.Fields {
			if _, dup := named[f.Name]; dup {
				abortExh() // E0025: the pattern is in error, rustc does not judge the match
			}
			named[f.Name] = f.Pat
		}
		return ex.entity(ent, nil, named, t)
	case *syntax.RefPat:
		var inner *Ty
		if t.known() && t.Def == refDef {
			inner = t.arg(0)
		}
		saved := ex.behindRef
		ex.behindRef = true
		sub := ex.lower(p.Elem, inner)
		ex.behindRef = saved
		return &dpat{k: cSingle, shape: "ref", fields: []*dpat{sub}}
	case *syntax.TuplePat:
		n := len(p.Elems)
		if hasRest(p.Elems) {
			if !t.known() || t.Def != tupleDef {
				abortExh()
			}
			n = len(t.Args)
		}
		var tys []*Ty
		if t.known() && t.Def == tupleDef && len(t.Args) == n {
			tys = t.Args
		}
		return &dpat{k: cSingle, shape: "tuple", fields: ex.seq(p.Elems, n, tys)}
	case *syntax.SlicePat:
		if !t.known() {
			abortExh()
		}
		elem := t.arg(0)
		switch t.Def {
		case arrayDef:
			if t.Len < 0 {
				abortExh()
			}
			if !hasRest(p.Elems) && len(p.Elems) != t.Len {
				abortExh()
			}
			tys := make([]*Ty, t.Len)
			for i := range tys {
				tys[i] = elem
			}
			return &dpat{k: cSingle, shape: "array", fields: ex.seq(p.Elems, t.Len, tys)}
		case sliceDef:
			sp := &dpat{k: cSlice}
			after := false
			for _, e := range p.Elems {
				if isRestPat(e) {
					sp.rest, after = true, true
					continue
				}
				if after {
					sp.suf = append(sp.suf, ex.lower(e, elem))
				} else {
					sp.pre = append(sp.pre, ex.lower(e, elem))
				}
			}
			return sp
		}
	case *syntax.LitPat:
		return ex.lit(p.Lit, t)
	case *syntax.RangePat:
		if t.known() && isFloatDef(t.Def) {
			return &dpat{k: cOpaque, text: ".."}
		}
		dom := ex.domOf(t)
		if dom == nil && !t.known() && rangePatDefinitelyRefutableInt(p) {
			dom = ex.domOf(defTy(intDefs[I32]))
		}
		if dom == nil {
			abortExh()
		}
		lo, hi := dom.min(), dom.max()
		if p.Lo != nil {
			lo = ex.value(p.Lo, dom)
		}
		if p.Hi != nil {
			hi = ex.value(p.Hi, dom)
			if !p.Inclusive {
				if hi == 0 {
					abortExh()
				}
				hi--
			}
		}
		if lo > hi {
			abortExh()
		}
		return &dpat{k: cRange, r: rng{lo, hi}, dom: dom, inf: p.Hi == nil && dom.open}
	case *syntax.OrPat:
		alts := make([]*dpat, len(p.Alts))
		for i, a := range p.Alts {
			alts[i] = ex.lower(a, t)
		}
		return &dpat{k: cOr, fields: alts}
	case *syntax.MacroPat:
		var q syntax.Pat
		ck.guard(func() { q = ck.in.expandPatMacro(p.Mac, ck.frame()) })
		if q == nil {
			abortExh()
		}
		return ex.lower(q, t)
	}
	abortExh()
	return nil
}

func hasRest(ps []syntax.Pat) bool {
	for _, p := range ps {
		if isRestPat(p) {
			return true
		}
	}
	return false
}

// seq lowers a tuple-like element list to n subpatterns, expanding `..`.
func (ex *exh) seq(elems []syntax.Pat, n int, tys []*Ty) []*dpat {
	out := make([]*dpat, 0, n)
	for i, e := range elems {
		if isRestPat(e) {
			tail := len(elems) - i - 1
			for len(out) < n-tail {
				out = append(out, wildP)
			}
			continue
		}
		var t *Ty
		if len(out) < len(tys) {
			t = tys[len(out)]
		}
		out = append(out, ex.lower(e, t))
	}
	if len(out) != n {
		abortExh()
	}
	return out
}

// exhaustiveStd are the std enums whose variants gorust knows completely.
var exhaustiveStd = map[string]bool{"Option": true, "Result": true, "Ordering": true}

// entity lowers a pattern naming a variant or struct, with positional
// (elems) or named subpatterns.
func (ex *exh) entity(ent any, elems []syntax.Pat, named map[string]syntax.Pat, t *Ty) *dpat {
	ck := ex.ck
	var def *TypeDef
	var fields []FieldDef
	p := &dpat{}
	switch e := ent.(type) {
	case *VariantDef:
		def, fields = e.Def, e.Fields
		if def.Mod == nil || (def.Mod.Crate != ck.in.g.main && !(def.Mod.Crate == ck.in.g.std && exhaustiveStd[def.Name])) {
			abortExh()
		}
		p.k, p.idx, p.def, p.behindRef = cVar, e.Idx, def, ex.behindRef
	case *TypeDef:
		if e.Kind != TDStruct && (e.Kind != TDUnion || len(e.Fields) == 0) {
			abortExh()
		}
		def, fields = e, e.Fields
		p.k, p.shape, p.tuple = cSingle, e.Name, e.SKind == syntax.TupleFields
	case *ConstDef:
		// A constant whose initializer is built from literals/constructors matches
		// that value.
		if !e.Static && e.Expr != nil {
			ct := t
			if (!ct.known() || ct.Def == litIntDef) && e.Type != nil {
				ck.quiet(func() { ct = ck.in.resolveTyIn(e.Type, e.Mod, nil, nil) })
			}
			return ex.constValueExtra(e.Expr, ct, e.Mod, 0)
		}
		abortExh()
	default:
		abortExh()
	}
	var args []*Ty
	if t.known() && t.K == TyDef {
		if t.Def != def {
			abortExh() // a pattern of another type (E0308): not judged
		}
		args = t.Args
	}
	if p.k == cVar {
		p.args = args
	}
	tys := make([]*Ty, len(fields))
	for i := range fields {
		tys[i] = ck.fieldTy(def, &fields[i], args)
	}
	if named != nil {
		p.fields = make([]*dpat, len(fields))
		used := 0
		for i := range fields {
			p.fields[i] = wildP
			if sp, ok := named[fields[i].Name]; ok {
				p.fields[i] = ex.lower(sp, tys[i])
				used++
			}
		}
		if used != len(named) {
			abortExh() // a field the type lacks (E0026)
		}
		return p
	}
	p.fields = ex.seq(elems, len(fields), tys)
	return p
}

func (ex *exh) lit(e syntax.Expr, t *Ty) *dpat {
	if l, ok := e.(*syntax.LitExpr); ok {
		switch l.Kind {
		case syntax.LitByteStr:
			return ex.byteStr(l.Val, t)
		case syntax.LitBool:
			if l.Bool {
				return &dpat{k: cBool, idx: 1}
			}
			return &dpat{k: cBool}
		case syntax.LitStr, syntax.LitFloat:
			return &dpat{k: cOpaque, text: l.Text}
		}
	}
	dom := ex.domOf(t)
	if dom == nil {
		if !t.known() || t.Def == litIntDef {
			return &dpat{k: cOpaque, text: "_"}
		}
		abortExh()
	}
	v := ex.value(e, dom)
	return &dpat{k: cRange, r: rng{v, v}, dom: dom}
}

// byteStr lowers a byte string pattern (`b"AAAA"`), which matches a
// reference to the array (or slice) of its bytes, against t.
func (ex *exh) byteStr(bs string, t *Ty) *dpat {
	if !t.known() {
		abortExh()
	}
	if t.Def == refDef {
		return &dpat{k: cSingle, shape: "ref", fields: []*dpat{ex.byteStr(bs, t.arg(0))}}
	}
	elems := make([]*dpat, len(bs))
	if len(bs) > 0 {
		dom := ex.domOf(t.arg(0))
		if dom == nil || dom.char {
			abortExh()
		}
		for i := 0; i < len(bs); i++ {
			v := dom.bias(uint64(bs[i]), false)
			elems[i] = &dpat{k: cRange, r: rng{v, v}, dom: dom}
		}
	}
	switch t.Def {
	case arrayDef:
		if t.Len != len(bs) {
			abortExh()
		}
		return &dpat{k: cSingle, shape: "array", fields: elems}
	case sliceDef:
		return &dpat{k: cSlice, pre: elems}
	}
	abortExh()
	return nil
}

// value evaluates an integer or char pattern bound to its biased value.
func (ex *exh) value(e syntax.Expr, dom *intDom) uint64 {
	neg := false
	if u, ok := e.(*syntax.UnaryExpr); ok && u.Op == "-" {
		neg, e = true, u.X
	}
	switch x := e.(type) {
	case *syntax.LitExpr:
		switch {
		case x.Kind == syntax.LitChar && dom.char && !neg:
			r, _ := utf8.DecodeRuneInString(x.Val)
			return uint64(r)
		case x.Kind == syntax.LitInt && x.UOK && !dom.char:
			return dom.bias(x.U, neg)
		case x.Kind == syntax.LitByte && len(x.Val) == 1 && !dom.char:
			return dom.bias(uint64(x.Val[0]), neg)
		}
	case *syntax.PathExpr:
		segs := x.Path.Segments
		if len(segs) == 2 && segs[0].Name == dom.name && !neg {
			switch segs[1].Name {
			case "MIN":
				return dom.min()
			case "MAX":
				return dom.max()
			}
		}
	}
	abortExh()
	return 0
}

// constValue lowers the initializer of a constant used as a pattern:
// literals, references, arrays and tuples of them.
func (ex *exh) constValue(e syntax.Expr, t *Ty) *dpat {
	switch x := unparenExpr(e).(type) {
	case *syntax.LitExpr:
		return ex.lit(x, t)
	case *syntax.UnaryExpr:
		if x.Op == "-" {
			return ex.lit(x, t)
		}
	case *syntax.RefExpr:
		if x.Mut || x.Raw {
			break
		}
		if t.known() && t.Def == refDef {
			return &dpat{k: cSingle, shape: "ref", fields: []*dpat{ex.constValue(x.X, t.arg(0))}}
		}
		return ex.constValue(x.X, t) // the reference level the pattern's position consumed
	case *syntax.ArrayExpr:
		if !t.known() {
			break
		}
		elems := make([]*dpat, len(x.Elems))
		for i, el := range x.Elems {
			elems[i] = ex.constValue(el, t.arg(0))
		}
		switch t.Def {
		case arrayDef:
			if t.Len == len(elems) {
				return &dpat{k: cSingle, shape: "array", fields: elems}
			}
		case sliceDef:
			return &dpat{k: cSlice, pre: elems}
		}
	}
	abortExh()
	return nil
}

func (d *intDom) min() uint64 { return d.ranges[0].lo }
func (d *intDom) max() uint64 { return d.ranges[len(d.ranges)-1].hi }

// bias maps the literal magnitude u (negated when neg) into the domain.
func (d *intDom) bias(u uint64, neg bool) uint64 {
	if !d.signed {
		if neg || u > d.max() {
			abortExh()
		}
		return u
	}
	half := uint64(1) << (d.bits - 1)
	if neg {
		if u > half {
			abortExh()
		}
		return half - u
	}
	if u >= half {
		abortExh()
	}
	return half + u
}

// domOf is intDomOf, with an unsuffixed integer type lowered to an open
// signed 64-bit domain when ex.litOpen is set.
func (ex *exh) domOf(t *Ty) *intDom {
	if ex.litOpen && t.known() && t.Def == litIntDef {
		return &intDom{ranges: []rng{{0, math.MaxUint64}}, open: true, signed: true, bits: 64}
	}
	return intDomOf(t)
}

func intDomOf(t *Ty) *intDom {
	if !t.known() {
		return nil
	}
	if t.Def == charDef {
		return &intDom{ranges: []rng{{0, 0xD7FF}, {0xE000, 0x10FFFF}}, name: "char", char: true}
	}
	if !isIntDef(t.Def) || t.Def == litIntDef {
		return nil
	}
	k := t.Def.IntK
	bits := k.Bits()
	if bits > 64 {
		return nil
	}
	top := uint64(math.MaxUint64)
	if bits < 64 {
		top = uint64(1)<<bits - 1
	}
	return &intDom{ranges: []rng{{0, top}}, open: k == Usize || k == Isize, name: t.Def.Name, signed: k.Signed(), bits: bits}
}

// ---------------------------------------------------------------------------
// Usefulness

// useful reports whether a row of n wildcards is useful after rows, with a
// witness (one pattern per column) when it is.
func (ex *exh) useful(rows [][]*dpat, n int) (bool, []string) {
	ex.steps++
	if ex.steps > 100_000 {
		abortExh()
	}
	if n == 0 {
		return len(rows) == 0, nil
	}
	rows = expandOr(rows)
	var heads []*dpat
	for _, r := range rows {
		if r[0].k != cWild {
			heads = append(heads, r[0])
		}
	}
	ctors, missing := ex.split(heads)
	if missing != "" {
		var def [][]*dpat
		for _, r := range rows {
			if r[0].k == cWild {
				def = append(def, r[1:])
			}
		}
		if ok, w := ex.useful(def, n-1); ok {
			return true, append([]string{missing}, w...)
		}
		return false, nil
	}
	for _, c := range ctors {
		a := arity(c)
		var sub [][]*dpat
		for _, r := range rows {
			if s, ok := specialize(c, r, a); ok {
				sub = append(sub, s)
			}
		}
		if ok, w := ex.useful(sub, a+n-1); ok {
			return true, append([]string{witness(c, w[:a])}, w[a:]...)
		}
	}
	return false, nil
}

func expandOr(rows [][]*dpat) [][]*dpat {
	for _, r := range rows {
		if r[0].k == cOr {
			var out [][]*dpat
			for _, r := range rows {
				out = append(out, expandRow(r)...)
			}
			return out
		}
	}
	return rows
}

func expandRow(r []*dpat) [][]*dpat {
	if r[0].k != cOr {
		return [][]*dpat{r}
	}
	var out [][]*dpat
	for _, a := range r[0].fields {
		out = append(out, expandRow(append([]*dpat{a}, r[1:]...))...)
	}
	return out
}

func arity(c *dpat) int {
	switch c.k {
	case cVar:
		return len(c.def.Variants[c.idx].Fields)
	case cSingle:
		return len(c.fields)
	case cSlice:
		return len(c.pre)
	}
	return 0
}

func wilds(n int) []*dpat {
	out := make([]*dpat, n)
	for i := range out {
		out[i] = wildP
	}
	return out
}

// specialize returns row r specialized to constructor c of arity a, or
// false when its head cannot match c.
func specialize(c *dpat, r []*dpat, a int) ([]*dpat, bool) {
	h, rest := r[0], r[1:]
	join := func(f []*dpat) []*dpat { return append(append([]*dpat(nil), f...), rest...) }
	if h.k == cWild {
		return join(wilds(a)), true
	}
	switch c.k {
	case cVar, cBool:
		if h.idx == c.idx {
			return join(h.fields), true
		}
	case cRange:
		if c.inf {
			if h.inf {
				return join(nil), true
			}
		} else if h.r.lo <= c.r.lo && c.r.hi <= h.r.hi {
			return join(nil), true
		}
	case cSingle:
		return join(h.fields), true
	case cSlice:
		p, s := len(h.pre), len(h.suf)
		if !h.rest {
			if p == a {
				return join(h.pre), true
			}
			return nil, false
		}
		if p+s > a {
			return nil, false
		}
		f := append(append([]*dpat(nil), h.pre...), wilds(a-p-s)...)
		return join(append(f, h.suf...)), true
	case cOpaque:
		if h.text == c.text {
			return join(nil), true
		}
	}
	return nil, false
}

// split returns the constructors to try for a column whose non-wildcard
// heads are heads, or a witness for a value no head covers.
func (ex *exh) split(heads []*dpat) ([]*dpat, string) {
	if len(heads) == 0 {
		return nil, "_"
	}
	k := heads[0].k
	for _, h := range heads {
		if h.k != k {
			abortExh() // ill-typed: left to the type checks
		}
	}
	switch k {
	case cVar:
		def := heads[0].def
		seen := map[int]bool{}
		for _, h := range heads {
			if h.def != def {
				abortExh()
			}
			seen[h.idx] = true
		}
		var ctors []*dpat
		for i := range def.Variants {
			c := &dpat{k: cVar, idx: i, def: def}
			if !seen[i] {
				if !heads[0].behindRef && ex.uninhabitedVariant(def, i, heads[0].args) {
					continue // no value to match (`Some(v)` of an empty enum)
				}
				return nil, witness(c, nil)
			}
			ctors = append(ctors, c)
		}
		return ctors, ""
	case cBool:
		var seen [2]bool
		for _, h := range heads {
			seen[h.idx] = true
		}
		for i, s := range seen {
			if !s {
				return nil, strconvBool(i == 1)
			}
		}
		return []*dpat{{k: cBool}, {k: cBool, idx: 1}}, ""
	case cSingle:
		return []*dpat{{k: cSingle, shape: heads[0].shape, tuple: heads[0].tuple, fields: wilds(len(heads[0].fields))}}, ""
	case cRange:
		return splitRanges(heads)
	case cSlice:
		return splitSlices(heads)
	}
	return nil, "_" // cOpaque: string and float literals never cover their type
}

func splitRanges(heads []*dpat) ([]*dpat, string) {
	dom := heads[0].dom
	var cuts []uint64
	for _, d := range dom.ranges {
		cuts = append(cuts, d.lo)
	}
	for _, h := range heads {
		cuts = append(cuts, h.r.lo)
		if h.r.hi < math.MaxUint64 {
			cuts = append(cuts, h.r.hi+1)
		}
	}
	sort.Slice(cuts, func(i, j int) bool { return cuts[i] < cuts[j] })
	var ctors []*dpat
	var missing []rng
	for _, d := range dom.ranges {
		for i, c := range cuts {
			if c < d.lo || c > d.hi || (i > 0 && cuts[i-1] == c) {
				continue
			}
			hi := d.hi
			for _, n := range cuts[i+1:] {
				if n > c {
					if n-1 < hi {
						hi = n - 1
					}
					break
				}
			}
			seg := rng{c, hi}
			covered := false
			for _, h := range heads {
				if h.r.lo <= seg.lo && seg.hi <= h.r.hi {
					covered = true
					break
				}
			}
			if !covered {
				missing = append(missing, seg)
			}
			ctors = append(ctors, &dpat{k: cRange, r: seg, dom: dom})
		}
	}
	if len(missing) > 0 {
		return nil, dom.fmtRange(missing[0])
	}
	if dom.open {
		// rustc treats usize/isize as unbounded: only an open `x..` covers
		// the values past MAX.
		for _, h := range heads {
			if h.inf {
				return append(ctors, &dpat{k: cRange, r: rng{dom.max(), dom.max()}, dom: dom, inf: true}), ""
			}
		}
		return nil, dom.fmtVal(dom.max()) + ".."
	}
	return ctors, ""
}

// splitSlices splits a slice column by length: every length below m
// separately, and lengths m and above together (no fixed-length pattern
// reaches m, and every `..` pattern fits it).
func splitSlices(heads []*dpat) ([]*dpat, string) {
	maxFixed, maxPre, maxSuf, anyVar := -1, 0, 0, false
	for _, h := range heads {
		if h.rest {
			anyVar = true
			maxPre = max(maxPre, len(h.pre))
			maxSuf = max(maxSuf, len(h.suf))
		} else {
			maxFixed = max(maxFixed, len(h.pre))
		}
	}
	m := max(maxFixed+1, maxPre+maxSuf)
	var ctors []*dpat
	for l := 0; l <= m; l++ {
		covered := false
		for _, h := range heads {
			if h.rest && len(h.pre)+len(h.suf) <= l || !h.rest && len(h.pre) == l {
				covered = true
				break
			}
		}
		if !covered {
			if l == m && !anyVar {
				return nil, "[" + strings.Repeat("_, ", l) + "..]"
			}
			return nil, "[" + strings.TrimSuffix(strings.Repeat("_, ", l), ", ") + "]"
		}
		ctors = append(ctors, &dpat{k: cSlice, pre: wilds(l), rest: l == m && anyVar})
	}
	return ctors, ""
}

func (d *intDom) fmtVal(v uint64) string {
	switch {
	case d.char && v == 0:
		return `'\0'`
	case d.char:
		return fmt.Sprintf("%q", rune(v))
	case v == d.min():
		return d.name + "::MIN"
	case v == d.max():
		return d.name + "::MAX"
	case d.signed:
		half := uint64(1) << (d.bits - 1)
		if v < half {
			return fmt.Sprintf("-%d_%s", half-v, d.name)
		}
		return fmt.Sprintf("%d_%s", v-half, d.name)
	}
	return fmt.Sprintf("%d_%s", v, d.name)
}

func (d *intDom) fmtRange(r rng) string {
	if r.lo == r.hi {
		return d.fmtVal(r.lo)
	}
	return d.fmtVal(r.lo) + "..=" + d.fmtVal(r.hi)
}

// witness renders constructor c applied to the witnesses of its fields.
func witness(c *dpat, fields []string) string {
	for len(fields) < arity(c) {
		fields = append(fields, "_")
	}
	switch c.k {
	case cVar:
		v := c.def.Variants[c.idx]
		name := v.Name
		if !exhaustiveStd[c.def.Name] || c.def.Name == "Ordering" {
			name = c.def.Name + "::" + v.Name
		}
		switch v.Kind {
		case syntax.TupleFields:
			return name + "(" + strings.Join(fields, ", ") + ")"
		case syntax.NamedFields:
			return name + " { .. }"
		}
		return name
	case cBool:
		return strconvBool(c.idx == 1)
	case cRange:
		return c.dom.fmtRange(c.r)
	case cSingle:
		switch c.shape {
		case "tuple":
			return "(" + strings.Join(fields, ", ") + ")"
		case "ref":
			return "&" + fields[0]
		case "array":
			return "[" + strings.Join(fields, ", ") + "]"
		}
		if c.tuple {
			return c.shape + "(" + strings.Join(fields, ", ") + ")"
		}
		return c.shape + " { .. }"
	case cSlice:
		if c.rest {
			fields = append(fields, "..")
		}
		return "[" + strings.Join(fields, ", ") + "]"
	}
	return "_"
}

// uninhabitedVariant reports whether variant i of def has a field of a type
// with no values: `!` or an enum without variants.
func (ex *exh) uninhabitedVariant(def *TypeDef, i int, args []*Ty) bool {
	v := def.Variants[i]
	for j := range v.Fields {
		t := ex.ck.fieldTy(def, &v.Fields[j], args)
		if t != nil && t.K == TyNever || t.known() && t.Def.Kind == TDEnum && len(t.Def.Variants) == 0 {
			return true
		}
	}
	return false
}
