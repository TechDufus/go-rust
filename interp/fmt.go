package interp

import (
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/TechDufus/go-rust/syntax"
)

// fmtState is a resolved format specification.
type fmtState struct {
	fill     rune
	align    byte // 0 (default), '<', '^', '>'
	sign     byte
	alt      bool
	zero     bool
	width    int  // -1 when absent
	prec     int  // -1 when absent
	debugHex byte // 'x' / 'X' for {:x?}
}

var plainFmt = fmtState{fill: ' ', width: -1, prec: -1}

// Arguments is a pre-rendered fmt::Arguments value.
type Arguments struct{ S string }

func (*Arguments) TypeName() string { return "Arguments" }

// ---------------------------------------------------------------------------
// format_args evaluation

func (in *Interp) evalFormatArgs(e *syntax.FormatArgsExpr, fr *Frame) Value {
	s, ok := in.renderFormat(e, fr)
	if !ok {
		return unitV
	}
	return nativeV(&Arguments{S: s})
}

// renderFormat evaluates a format_args expression into a string. ok is
// false when evaluation diverged (e.g. `?` or return inside an argument).
func (in *Interp) renderFormat(e *syntax.FormatArgsExpr, fr *Frame) (string, bool) {
	s, temps, ok := in.renderFormatKeep(e, fr)
	in.dropFmtTemps(temps)
	return s, ok
}

// dropFmtTemps drops format-argument temporaries returned by renderFormatKeep.
func (in *Interp) dropFmtTemps(temps []Value) {
	for _, v := range temps {
		in.dropTemp(v)
	}
}

// renderFormatKeep is renderFormat leaving the argument temporaries (values
// that are not places) for the caller to drop once the text is used.
func (in *Interp) renderFormatKeep(e *syntax.FormatArgsExpr, fr *Frame) (string, []Value, bool) {
	args := make([]Value, len(e.Args))
	for i, a := range e.Args {
		if isPlaceExpr(a) {
			args[i] = *in.evalPlace(a, fr)
		} else {
			args[i] = in.eval(a, fr, nil)
		}
		if in.ctl != ctlNone {
			return "", nil, false
		}
	}
	var sb strings.Builder
	for i := range e.Pieces {
		pc := &e.Pieces[i]
		if !pc.IsArg {
			sb.WriteString(pc.Lit)
			continue
		}
		st := fmtState{fill: pc.Spec.Fill, align: pc.Spec.Align, sign: pc.Spec.Sign, alt: pc.Spec.Alternate, zero: pc.Spec.Zero, width: -1, prec: -1}
		if st.fill == 0 {
			st.fill = ' '
		}
		switch {
		case pc.Spec.WidthArg >= 0:
			st.width = deref(args[pc.Spec.WidthArg]).Int()
		case pc.Spec.Width >= 0:
			st.width = pc.Spec.Width
		}
		switch {
		case pc.Spec.PrecArg >= 0:
			st.prec = deref(args[pc.Spec.PrecArg]).Int()
		case pc.Spec.Prec >= 0:
			st.prec = pc.Spec.Prec
		}
		in.fmtValue(&sb, args[pc.Arg], pc.Spec.Trait, &st, e.Pos)
	}
	var temps []Value
	if in.g.anyDrop {
		for i, a := range e.Args {
			if !isPlaceExpr(a) {
				temps = append(temps, args[i])
			}
		}
	}
	return sb.String(), temps, true
}

// fmtValue formats v with the given trait ("" Display, "?" Debug, "x", ...).
func (in *Interp) fmtValue(sb *strings.Builder, v Value, trait string, st *fmtState, pos syntax.Pos) {
	switch trait {
	case "":
		in.display(sb, v, st, pos)
	case "?":
		in.debug(sb, v, st, pos)
	case "x?", "X?":
		st2 := *st
		st2.debugHex = trait[0]
		in.debug(sb, v, &st2, pos)
	case "x", "X", "o", "b":
		in.fmtRadix(sb, v, trait, st, pos)
	case "e", "E":
		in.fmtExp(sb, v, trait == "E", st, pos)
	case "p":
		d := v
		addr := in.addrOf(d)
		pad(sb, "0x"+strconv.FormatUint(addr, 16), st, '>')
	default:
		fail(pos, "unknown format trait `%s`", trait)
	}
}

// pad writes s with width/fill/alignment applied. defAlign is the default
// alignment for the value's type.
func pad(sb *strings.Builder, s string, st *fmtState, defAlign byte) {
	if st.width < 0 {
		sb.WriteString(s)
		return
	}
	n := utf8.RuneCountInString(s)
	if n >= st.width {
		sb.WriteString(s)
		return
	}
	padding := st.width - n
	align := st.align
	if align == 0 {
		align = defAlign
	}
	var left, right int
	switch align {
	case '<':
		right = padding
	case '>':
		left = padding
	case '^':
		left = padding / 2
		right = padding - left
	}
	fill := string(st.fill)
	sb.WriteString(strings.Repeat(fill, left))
	sb.WriteString(s)
	sb.WriteString(strings.Repeat(fill, right))
}

// padNum pads a formatted number, honouring sign-aware zero padding.
func padNum(sb *strings.Builder, sign, prefix, digits string, st *fmtState) {
	if st.zero && st.width >= 0 {
		n := len(sign) + len(prefix) + len(digits)
		sb.WriteString(sign)
		sb.WriteString(prefix)
		if n < st.width {
			sb.WriteString(strings.Repeat("0", st.width-n))
		}
		sb.WriteString(digits)
		return
	}
	pad(sb, sign+prefix+digits, st, '>')
}

// ---------------------------------------------------------------------------
// Display

func (in *Interp) displayString(v Value) string {
	var sb strings.Builder
	st := plainFmt
	in.display(&sb, v, &st, syntax.Pos{})
	return sb.String()
}

func (in *Interp) display(sb *strings.Builder, v Value, st *fmtState, pos syntax.Pos) {
	switch v.T {
	case VRef:
		in.display(sb, *v.Ref(), st, pos)
	case VBox:
		in.display(sb, v.R.(*Box).V, st, pos)
	case VStr, VString:
		s := v.Str()
		if st.prec >= 0 {
			s = truncRunes(s, st.prec)
		}
		pad(sb, s, st, '<')
	case VChar:
		pad(sb, string(rune(v.N)), st, '<')
	case VBool:
		if v.N != 0 {
			pad(sb, "true", st, '<')
		} else {
			pad(sb, "false", st, '<')
		}
	case VInt:
		in.fmtInt(sb, v, st)
	case VFloat:
		fmtFloat(sb, v, st, false)
	case VStruct, VEnum:
		in.userFmt(sb, v, "Display", st, pos)
	case VNative:
		switch n := v.R.(type) {
		case *Arguments:
			pad(sb, n.S, st, '<')
			return
		case nativeDisplayer:
			n.display(in, sb, st, pos)
			return
		case derefer:
			in.display(sb, *n.derefPlace(), st, pos)
			return
		}
		fail(pos, "`%s` doesn't implement `std::fmt::Display`", in.typeName(v))
	default:
		fail(pos, "`%s` doesn't implement `std::fmt::Display`", in.typeName(v))
	}
}

type nativeDisplayer interface {
	display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos)
}

type nativeDebugger interface {
	debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos)
}

func truncRunes(s string, n int) string {
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}

func (in *Interp) fmtInt(sb *strings.Builder, v Value, st *fmtState) {
	var digits, sign string
	if v.R != nil {
		b := v.Big()
		if b.Sign() < 0 {
			sign = "-"
			digits = new(big.Int).Neg(b).String()
		} else {
			digits = b.String()
		}
	} else if IntKind(v.K).Signed() || v.K == uint8(IUnk) {
		n := int64(v.N)
		if n < 0 {
			sign = "-"
			digits = strconv.FormatUint(uint64(-n), 10)
			if n == math.MinInt64 {
				digits = "9223372036854775808"
			}
		} else {
			digits = strconv.FormatInt(n, 10)
		}
	} else {
		digits = strconv.FormatUint(v.N, 10)
	}
	if sign == "" && st.sign == '+' {
		sign = "+"
	}
	padNum(sb, sign, "", digits, st)
}

func (in *Interp) fmtRadix(sb *strings.Builder, v Value, trait string, st *fmtState, pos syntax.Pos) {
	v = unwrapRefs(v)
	if v.T != VInt {
		if v.T == VStruct || v.T == VEnum {
			name := map[string]string{"x": "LowerHex", "X": "UpperHex", "o": "Octal", "b": "Binary"}[trait]
			in.userFmt(sb, v, name, st, pos)
			return
		}
		fail(pos, "`%s` cannot be formatted with `{:%s}`", in.typeName(v), trait)
	}
	base := 16
	prefix := "0x"
	switch trait {
	case "o":
		base, prefix = 8, "0o"
	case "b":
		base, prefix = 2, "0b"
	}
	var digits string
	k := IntKind(v.K)
	if v.R != nil {
		b := v.Big()
		if b.Sign() < 0 {
			b = new(big.Int).Add(b, two128)
		}
		digits = b.Text(base)
	} else {
		u := v.N
		if k != IUnk && k.Bits() < 64 {
			u &= (1 << k.Bits()) - 1
		}
		digits = strconv.FormatUint(u, base)
	}
	if trait == "X" {
		digits = strings.ToUpper(digits)
	}
	if !st.alt {
		prefix = ""
	}
	sign := ""
	if st.sign == '+' {
		sign = "+"
	}
	padNum(sb, sign, prefix, digits, st)
}

// fmtFloat formats a float for Display (debug=false) or Debug.
func fmtFloat(sb *strings.Builder, v Value, st *fmtState, debug bool) {
	f := v.Float()
	bits := 64
	if v.K == F32 {
		bits = 32
	}
	var sign, digits string
	switch {
	case math.IsNaN(f):
		pad(sb, "NaN", st, '>')
		return
	case math.IsInf(f, 0):
		if f < 0 {
			sign = "-"
		} else if st.sign == '+' {
			sign = "+"
		}
		padNum(sb, sign, "", "inf", &fmtState{fill: st.fill, align: st.align, width: st.width, prec: -1})
		return
	}
	if math.Signbit(f) {
		sign = "-"
		f = -f
	} else if st.sign == '+' {
		sign = "+"
	}
	switch {
	case st.prec >= 0:
		digits = strconv.FormatFloat(f, 'f', st.prec, bits)
	case debug && f != 0 && (f < 1e-4 || f >= 1e16):
		digits = expString(f, bits, false)
	default:
		digits = strconv.FormatFloat(f, 'f', -1, bits)
		if debug && !strings.ContainsAny(digits, ".") {
			digits += ".0"
		}
	}
	padNum(sb, sign, "", digits, st)
}

// expString renders f in Rust's LowerExp style: 1e7, 1.5e-7.
func expString(f float64, bits int, upper bool) string {
	s := strconv.FormatFloat(f, 'e', -1, bits)
	mant, exp, _ := strings.Cut(s, "e")
	e, _ := strconv.Atoi(exp)
	r := mant + "e" + strconv.Itoa(e)
	if upper {
		r = strings.ToUpper(r)
	}
	return r
}

func (in *Interp) fmtExp(sb *strings.Builder, v Value, upper bool, st *fmtState, pos syntax.Pos) {
	v = unwrapRefs(v)
	var f float64
	bits := 64
	switch v.T {
	case VFloat:
		f = v.Float()
		if v.K == F32 {
			bits = 32
		}
	case VInt:
		f = float64(v.Int64())
	default:
		fail(pos, "`%s` cannot be formatted with `{:e}`", in.typeName(v))
	}
	sign := ""
	if math.Signbit(f) {
		sign = "-"
		f = -f
	} else if st.sign == '+' {
		sign = "+"
	}
	var s string
	if st.prec >= 0 {
		s = strconv.FormatFloat(f, 'e', st.prec, bits)
		mant, exp, _ := strings.Cut(s, "e")
		e, _ := strconv.Atoi(exp)
		s = mant + "e" + strconv.Itoa(e)
		if upper {
			s = strings.ToUpper(s)
		}
	} else {
		s = expString(f, bits, upper)
	}
	padNum(sb, sign, "", s, st)
}

// ---------------------------------------------------------------------------
// Debug

func (in *Interp) debugString(v Value) string {
	var sb strings.Builder
	st := plainFmt
	in.debug(&sb, v, &st, syntax.Pos{})
	return sb.String()
}

func (in *Interp) debug(sb *strings.Builder, v Value, st *fmtState, pos syntax.Pos) {
	switch v.T {
	case VRef:
		if v.N == refDynAny {
			pad(sb, "Any { .. }", st, '<')
			return
		}
		in.debug(sb, *v.Ref(), st, pos)
	case VBox:
		if v.R.(*Box).dynAny {
			pad(sb, "Any { .. }", st, '<')
			return
		}
		in.debug(sb, v.R.(*Box).V, st, pos)
	case VUnit:
		pad(sb, "()", st, '<')
	case VBool:
		in.display(sb, v, st, pos)
	case VInt:
		if st.debugHex != 0 {
			in.fmtRadix(sb, v, string(st.debugHex), st, pos)
			return
		}
		in.fmtInt(sb, v, st)
	case VFloat:
		fmtFloat(sb, v, st, true)
	case VChar:
		// Debug of char and str writes the quoted form unpadded (rustc ignores
		// width/fill for them).
		sb.WriteString(quoteChar(rune(v.N)))
	case VStr, VString:
		sb.WriteString(quoteStr(v.Str()))
	case VTuple:
		in.debugSeq(sb, "(", ")", v.List().E, st, pos, len(v.List().E) == 1)
	case VArray, VVec, VSlice:
		in.debugSeq(sb, "[", "]", v.List().E, st, pos, false)
	case VStruct:
		s := v.Struct()
		if isRangeValue(v) {
			in.debugRange(sb, s, st, pos)
			return
		}
		if in.hasUserFmt(s.Def, "Debug") {
			in.userFmt(sb, v, "Debug", st, pos)
			return
		}
		in.debugFields(sb, s.Def.Name, s.Def.SKind, s.Def.Fields, s.F, st, pos)
	case VEnum:
		en := v.Enum()
		if in.hasUserFmt(en.Def, "Debug") {
			in.userFmt(sb, v, "Debug", st, pos)
			return
		}
		vd := en.Def.Variants[en.V]
		in.debugFields(sb, vd.Name, vd.Kind, vd.Fields, en.F, st, pos)
	case VFn:
		// Fn pointers format as their address (`0x..`), as in rustc.
		sb.WriteString("0x" + strconv.FormatUint(ptrAddr(v), 16))
	case VPtr:
		sb.WriteString("0x" + strconv.FormatUint(in.addrOf(v), 16))
	case VNative:
		switch n := v.R.(type) {
		case *Arguments:
			sb.WriteString(n.S)
			return
		case nativeDebugger:
			n.debug(in, sb, st, pos)
			return
		}
		fail(pos, "`%s` doesn't implement `Debug`", in.typeName(v))
	}
}

// debugRange prints ranges the way core::ops::Range's Debug does: `1..5`.
func (in *Interp) debugRange(sb *strings.Builder, s *Struct, st *fmtState, pos syntax.Pos) {
	f := s.F
	switch s.Def {
	case rangeDefs["Range"]:
		in.debug(sb, f[0], st, pos)
		sb.WriteString("..")
		in.debug(sb, f[1], st, pos)
	case rangeDefs["RangeInclusive"]:
		in.debug(sb, f[0], st, pos)
		sb.WriteString("..=")
		in.debug(sb, f[1], st, pos)
		if f[2].N != 0 {
			sb.WriteString(" (exhausted)")
		}
	case rangeDefs["RangeFrom"]:
		in.debug(sb, f[0], st, pos)
		sb.WriteString("..")
	case rangeDefs["RangeTo"]:
		sb.WriteString("..")
		in.debug(sb, f[0], st, pos)
	case rangeDefs["RangeToInclusive"]:
		sb.WriteString("..=")
		in.debug(sb, f[0], st, pos)
	default:
		sb.WriteString("..")
	}
}

func quoteChar(r rune) string {
	if r == '"' {
		return `'"'`
	}
	if r == '\'' {
		return `'\''`
	}
	return "'" + escapeDebug(string(r), false) + "'"
}

func quoteStr(s string) string {
	return `"` + escapeDebug(s, true) + `"`
}

// escapeDebug implements char::escape_debug semantics.
func escapeDebug(s string, inStr bool) string {
	var sb strings.Builder
	for _, r := range s {
		switch r {
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case '\t':
			sb.WriteString(`\t`)
		case '\\':
			sb.WriteString(`\\`)
		case '\x00':
			sb.WriteString(`\0`)
		case '"':
			if inStr {
				sb.WriteString(`\"`)
			} else {
				sb.WriteRune(r)
			}
		case '\'':
			if inStr {
				sb.WriteRune(r)
			} else {
				sb.WriteString(`\'`)
			}
		default:
			if chEscapedDebug(r) {
				sb.WriteString(`\u{` + strconv.FormatInt(int64(r), 16) + `}`)
			} else {
				sb.WriteRune(r)
			}
		}
	}
	return sb.String()
}

func (in *Interp) debugSeq(sb *strings.Builder, open, close string, elems []Value, st *fmtState, pos syntax.Pos, trailingComma bool) {
	if st.alt {
		if len(elems) == 0 {
			sb.WriteString(open + close)
			return
		}
		sb.WriteString(open + "\n")
		for _, e := range elems {
			var inner strings.Builder
			in.debug(&inner, e, st, pos)
			sb.WriteString(indent(inner.String()))
			sb.WriteString(",\n")
		}
		sb.WriteString(close)
		return
	}
	sb.WriteString(open)
	for i, e := range elems {
		if i > 0 {
			sb.WriteString(", ")
		}
		in.debug(sb, e, st, pos)
	}
	if trailingComma {
		sb.WriteString(",")
	}
	sb.WriteString(close)
}

func indent(s string) string {
	return "    " + strings.ReplaceAll(s, "\n", "\n    ")
}

func (in *Interp) debugFields(sb *strings.Builder, name string, kind syntax.StructKind, fields []FieldDef, vals []Value, st *fmtState, pos syntax.Pos) {
	switch kind {
	case syntax.UnitStruct:
		sb.WriteString(name)
	case syntax.TupleFields:
		sb.WriteString(name)
		if len(vals) == 0 {
			return
		}
		in.debugSeq(sb, "(", ")", vals, st, pos, false)
	default:
		sb.WriteString(name)
		if len(vals) == 0 {
			return
		}
		if st.alt {
			sb.WriteString(" {\n")
			for i, f := range fields {
				var inner strings.Builder
				in.debug(&inner, vals[i], st, pos)
				sb.WriteString(indent(f.Name + ": " + inner.String()))
				sb.WriteString(",\n")
			}
			sb.WriteString("}")
			return
		}
		sb.WriteString(" { ")
		for i, f := range fields {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(f.Name)
			sb.WriteString(": ")
			in.debug(sb, vals[i], st, pos)
		}
		sb.WriteString(" }")
	}
}

// ---------------------------------------------------------------------------
// User fmt impls and Formatter

func (in *Interp) hasUserFmt(def *TypeDef, trait string) bool {
	return in.userTraitMethod(def, trait, "fmt") != nil
}

func (in *Interp) userFmt(sb *strings.Builder, v Value, trait string, st *fmtState, pos syntax.Pos) {
	var def *TypeDef
	if v.T == VStruct {
		def = v.Struct().Def
	} else {
		def = v.Enum().Def
	}
	m := in.userTraitMethod(def, trait, "fmt")
	if m == nil {
		// Blanket/dyn impls.
		m = in.findTraitMethod(v, trait, "fmt", nil)
	}
	if m == nil {
		if trait == "Display" {
			fail(pos, "`%s` doesn't implement `std::fmt::Display`", def.Name)
		}
		fail(pos, "`%s` doesn't implement `%s`", def.Name, trait)
	}
	f := &Formatter{buf: sb, st: *st}
	cell := new(Value)
	*cell = nativeV(f)
	r := in.invokeMethod(m, refTo(v), []Value{refV(cell, true)}, nil, pos)
	if r.T == VEnum && r.Enum().V == 1 {
		in.panicf(pos, "a Display implementation returned an error unexpectedly: Error")
	}
}

// Formatter is std::fmt::Formatter.
type Formatter struct {
	buf *strings.Builder
	st  fmtState
}

func (*Formatter) TypeName() string { return "Formatter" }

// fmtOk is Ok(()).
func fmtOk() Value { return okV(unitV) }

func init() {
	methods("Formatter", map[string]NativeMethod{
		"write_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*Formatter).buf.WriteString(args[0].Str())
			return fmtOk()
		},
		"write_fmt": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*Formatter).buf.WriteString(deref(args[0]).R.(*Arguments).S)
			return fmtOk()
		},
	})
}
