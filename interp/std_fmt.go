package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// std::fmt natives: Formatter methods and the Debug* builders. The Formatter
// type itself (and the machinery that invokes user fmt impls) is in fmt.go.

func init() {
	// `fmt::write(&mut out, args)` is `out.write_fmt(args)`.
	freeFns["std::fmt::write"] = func(in *Interp, args []Value, want *Ty) Value {
		m := in.tryLookupMethod(args[0], "write_fmt")
		if m == nil {
			fail(syntax.Pos{}, "no method named `write_fmt` found for `%s`", in.typeName(args[0]))
		}
		return in.invokeMethod(m, args[0], args[1:], want, syntax.Pos{})
	}
	methods("Formatter", map[string]NativeMethod{
		"write_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*Formatter).buf.WriteString(deref(args[0]).Str())
			return fmtOk()
		},
		"write_char": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*Formatter).buf.WriteRune(deref(args[0]).Char())
			return fmtOk()
		},
		"write_fmt": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*Formatter).buf.WriteString(argumentsText(in, args[0], c.pos))
			return fmtOk()
		},
		"pad": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			f := recv.R.(*Formatter)
			s := deref(args[0]).Str()
			if f.st.prec >= 0 {
				s = truncRunes(s, f.st.prec)
			}
			pad(f.buf, s, &f.st, '<')
			return fmtOk()
		},
		"pad_integral": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			f := recv.R.(*Formatter)
			sign := ""
			if !deref(args[0]).Bool() {
				sign = "-"
			} else if f.st.sign == '+' {
				sign = "+"
			}
			prefix := ""
			if f.st.alt {
				prefix = deref(args[1]).Str()
			}
			padNum(f.buf, sign, prefix, deref(args[2]).Str(), &f.st)
			return fmtOk()
		},
		"width": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			f := recv.R.(*Formatter)
			if f.st.width < 0 {
				return noneV()
			}
			return someV(usizeV(f.st.width))
		},
		"precision": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			f := recv.R.(*Formatter)
			if f.st.prec < 0 {
				return noneV()
			}
			return someV(usizeV(f.st.prec))
		},
		"fill": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			f := recv.R.(*Formatter)
			if f.st.fill == 0 {
				return charV(' ')
			}
			return charV(f.st.fill)
		},
		"align": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			f := recv.R.(*Formatter)
			idx := -1
			switch f.st.align {
			case '<':
				idx = 0
			case '>':
				idx = 1
			case '^':
				idx = 2
			}
			if idx < 0 {
				return noneV()
			}
			def := in.stdType("fmt", "Alignment")
			return someV(Value{T: VEnum, R: def.Variants[idx].unit})
		},
		"alternate": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*Formatter).st.alt)
		},
		"sign_plus": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*Formatter).st.sign == '+')
		},
		"sign_minus": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*Formatter).st.sign == '-')
		},
		"sign_aware_zero_pad": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*Formatter).st.zero)
		},
		"debug_struct": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			f := recv.R.(*Formatter)
			f.buf.WriteString(deref(args[0]).Str())
			return nativeV(&DebugStruct{dbgBase{f: f}})
		},
		"debug_tuple": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			f := recv.R.(*Formatter)
			name := deref(args[0]).Str()
			f.buf.WriteString(name)
			return nativeV(&DebugTuple{dbgBase: dbgBase{f: f}, name: name})
		},
		"debug_list": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			f := recv.R.(*Formatter)
			f.buf.WriteString("[")
			return nativeV(&DebugList{debugInner{dbgBase{f: f}}})
		},
		"debug_set": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			f := recv.R.(*Formatter)
			f.buf.WriteString("{")
			return nativeV(&DebugSet{debugInner{dbgBase{f: f}}})
		},
		"debug_map": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			f := recv.R.(*Formatter)
			f.buf.WriteString("{")
			return nativeV(&DebugMap{dbgBase: dbgBase{f: f}})
		},
	})

	// fmt::Write for String (write!(s, ...)).
	methods("String", map[string]NativeMethod{
		"write_fmt": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := recv.StrBuf()
			sb.B = append(sb.B, argumentsText(in, args[0], c.pos)...)
			return fmtOk()
		},
		"write_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := recv.StrBuf()
			sb.B = append(sb.B, deref(args[0]).Str()...)
			return fmtOk()
		},
		"write_char": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sb := recv.StrBuf()
			sb.B = append(sb.B, string(deref(args[0]).Char())...)
			return fmtOk()
		},
	})

	// Fallback write_fmt for user types implementing fmt::Write or io::Write.
	universalExtra["write_fmt"] = func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		s := argumentsText(in, args[0], c.pos)
		self := refV(recv, true)
		if m := in.tryLookupMethod(self, "write_str"); m != nil && m.native == nil {
			return in.invokeMethod(m, self, []Value{strV(s)}, nil, c.pos)
		}
		return in.ioWriteAll(self, []byte(s), c.pos)
	}
	universalExtra["write_char"] = func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		self := refV(recv, true)
		m := in.lookupMethod(self, "write_str", c.pos)
		return in.invokeMethod(m, self, []Value{strV(string(deref(args[0]).Char()))}, nil, c.pos)
	}

	methods("DebugStruct", map[string]NativeMethod{
		"field": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := recv.R.(*DebugStruct)
			d.field(in, deref(args[0]).Str(), args[1], c.pos)
			return refV(recv, true)
		},
		"finish": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugStruct).finish(false)
			return fmtOk()
		},
		"finish_non_exhaustive": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugStruct).finish(true)
			return fmtOk()
		},
	})
	methods("DebugTuple", map[string]NativeMethod{
		"field": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugTuple).field(in, args[0], c.pos)
			return refV(recv, true)
		},
		"finish": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugTuple).finish(false)
			return fmtOk()
		},
		"finish_non_exhaustive": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugTuple).finish(true)
			return fmtOk()
		},
	})
	methods("DebugList", map[string]NativeMethod{
		"entry": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugList).entry(in, args[0], c.pos)
			return refV(recv, true)
		},
		"entries": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := recv.R.(*DebugList)
			forEach(in, args[0], c.pos, func(v Value) { d.entry(in, v, c.pos) })
			return refV(recv, true)
		},
		"finish": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugList).finish("]", false)
			return fmtOk()
		},
		"finish_non_exhaustive": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugList).finish("]", true)
			return fmtOk()
		},
	})
	methods("DebugSet", map[string]NativeMethod{
		"entry": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugSet).entry(in, args[0], c.pos)
			return refV(recv, true)
		},
		"entries": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := recv.R.(*DebugSet)
			forEach(in, args[0], c.pos, func(v Value) { d.entry(in, v, c.pos) })
			return refV(recv, true)
		},
		"finish": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugSet).finish("}", false)
			return fmtOk()
		},
		"finish_non_exhaustive": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugSet).finish("}", true)
			return fmtOk()
		},
	})
	methods("DebugMap", map[string]NativeMethod{
		"entry": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := recv.R.(*DebugMap)
			d.key(in, args[0], c.pos)
			d.value(in, args[1], c.pos)
			return refV(recv, true)
		},
		"key": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugMap).key(in, args[0], c.pos)
			return refV(recv, true)
		},
		"value": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugMap).value(in, args[0], c.pos)
			return refV(recv, true)
		},
		"entries": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := recv.R.(*DebugMap)
			forEach(in, args[0], c.pos, func(v Value) {
				kv := deref(v).List().E
				d.key(in, kv[0], c.pos)
				d.value(in, kv[1], c.pos)
			})
			return refV(recv, true)
		},
		"finish": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugMap).finish(false)
			return fmtOk()
		},
		"finish_non_exhaustive": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*DebugMap).finish(true)
			return fmtOk()
		},
	})
}

// universalExtra holds methods available on any value that are consulted
// after universalTable (see universalMethod).
var universalExtra = map[string]NativeMethod{}

// argumentsText returns the rendered text of a fmt::Arguments argument.
func argumentsText(in *Interp, v Value, pos syntax.Pos) string {
	v = deref(v)
	if v.T == VNative {
		if a, ok := v.R.(*Arguments); ok {
			return a.S
		}
	}
	if v.T == VStr || v.T == VString {
		return v.Str()
	}
	return in.displayString(v)
}

func forEach(in *Interp, v Value, pos syntax.Pos, fn func(Value)) {
	it := in.intoIter(v, pos)
	for {
		x, ok := it.Next(in, nil)
		if !ok {
			return
		}
		fn(x)
	}
}

// debugText renders v with Debug using the formatter's options.
func (in *Interp) debugWith(st *fmtState, v Value, pos syntax.Pos) string {
	var sb strings.Builder
	in.debug(&sb, v, st, pos)
	return sb.String()
}

// ---------------------------------------------------------------------------
// Debug builders (mirror core::fmt::builders)

type dbgBase struct {
	f      *Formatter
	fields int
}

func (b *dbgBase) alt() bool { return b.f.st.alt }

// DebugStruct is fmt::DebugStruct.
type DebugStruct struct{ dbgBase }

func (*DebugStruct) TypeName() string { return "DebugStruct" }

func (d *DebugStruct) field(in *Interp, name string, v Value, pos syntax.Pos) {
	sb := d.f.buf
	val := in.debugWith(&d.f.st, v, pos)
	if d.alt() {
		if d.fields == 0 {
			sb.WriteString(" {\n")
		}
		sb.WriteString(indent(name + ": " + val))
		sb.WriteString(",\n")
	} else {
		if d.fields == 0 {
			sb.WriteString(" { ")
		} else {
			sb.WriteString(", ")
		}
		sb.WriteString(name)
		sb.WriteString(": ")
		sb.WriteString(val)
	}
	d.fields++
}

func (d *DebugStruct) finish(nonExhaustive bool) {
	sb := d.f.buf
	if nonExhaustive {
		// Pretty only applies once a field exists: `S { .. }` otherwise.
		switch {
		case d.fields == 0:
			sb.WriteString(" { .. }")
		case d.alt():
			sb.WriteString("    ..\n}")
		default:
			sb.WriteString(", .. }")
		}
		return
	}
	if d.fields > 0 {
		if d.alt() {
			sb.WriteString("}")
		} else {
			sb.WriteString(" }")
		}
	}
}

// DebugTuple is fmt::DebugTuple.
type DebugTuple struct {
	dbgBase
	name string
}

func (*DebugTuple) TypeName() string { return "DebugTuple" }

func (d *DebugTuple) field(in *Interp, v Value, pos syntax.Pos) {
	sb := d.f.buf
	val := in.debugWith(&d.f.st, v, pos)
	if d.alt() {
		if d.fields == 0 {
			sb.WriteString("(\n")
		}
		sb.WriteString(indent(val))
		sb.WriteString(",\n")
	} else {
		if d.fields == 0 {
			sb.WriteString("(")
		} else {
			sb.WriteString(", ")
		}
		sb.WriteString(val)
	}
	d.fields++
}

func (d *DebugTuple) finish(nonExhaustive bool) {
	sb := d.f.buf
	if nonExhaustive {
		if d.alt() {
			if d.fields == 0 {
				sb.WriteString("(\n")
			}
			sb.WriteString("    ..\n)")
		} else if d.fields == 0 {
			sb.WriteString("(..)")
		} else {
			sb.WriteString(", ..)")
		}
		return
	}
	if d.fields > 0 {
		if d.fields == 1 && d.name == "" && !d.alt() {
			sb.WriteString(",")
		}
		sb.WriteString(")")
	}
}

// debugInner implements DebugList and DebugSet.
type debugInner struct{ dbgBase }

func (d *debugInner) entry(in *Interp, v Value, pos syntax.Pos) {
	sb := d.f.buf
	val := in.debugWith(&d.f.st, v, pos)
	if d.alt() {
		if d.fields == 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(indent(val))
		sb.WriteString(",\n")
	} else {
		if d.fields > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(val)
	}
	d.fields++
}

func (d *debugInner) finish(closer string, nonExhaustive bool) {
	sb := d.f.buf
	if nonExhaustive {
		if d.alt() {
			if d.fields == 0 {
				sb.WriteString("\n")
			}
			sb.WriteString("    ..\n")
		} else if d.fields > 0 {
			sb.WriteString(", ..")
		} else {
			sb.WriteString("..")
		}
	}
	sb.WriteString(closer)
}

// DebugList is fmt::DebugList.
type DebugList struct{ debugInner }

func (*DebugList) TypeName() string { return "DebugList" }

// DebugSet is fmt::DebugSet.
type DebugSet struct{ debugInner }

func (*DebugSet) TypeName() string { return "DebugSet" }

// DebugMap is fmt::DebugMap.
type DebugMap struct {
	dbgBase
	pendingKey string
	hasKey     bool
}

func (*DebugMap) TypeName() string { return "DebugMap" }

func (d *DebugMap) key(in *Interp, v Value, pos syntax.Pos) {
	if d.hasKey {
		panicNoPos(in, "attempted to begin a new map entry without completing the previous one")
	}
	d.pendingKey = in.debugWith(&d.f.st, v, pos)
	d.hasKey = true
}

func (d *DebugMap) value(in *Interp, v Value, pos syntax.Pos) {
	if !d.hasKey {
		panicNoPos(in, "attempted to format a map value before its key")
	}
	d.hasKey = false
	sb := d.f.buf
	val := in.debugWith(&d.f.st, v, pos)
	if d.alt() {
		if d.fields == 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(indent(d.pendingKey + ": " + val))
		sb.WriteString(",\n")
	} else {
		if d.fields > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(d.pendingKey)
		sb.WriteString(": ")
		sb.WriteString(val)
	}
	d.fields++
}

func (d *DebugMap) debugInner() *debugInner { return &debugInner{d.dbgBase} }

func (d *DebugMap) finish(nonExhaustive bool) {
	d.debugInner().finish("}", nonExhaustive)
}

func panicNoPos(in *Interp, msg string) {
	in.panicf(syntax.Pos{}, "%s", msg)
}

// callFmtTrait handles `fmt::Display::fmt(&x, f)` style calls: the trait is
// known from the path, so the value is formatted with that trait directly.
func (in *Interp) callFmtTrait(r *traitItemRef, args []Value, pos syntax.Pos) (Value, bool) {
	if r.Name != "fmt" || len(args) != 2 || r.Trait.Mod == nil || r.Trait.Mod.Crate != in.g.std {
		return Value{}, false
	}
	var trait string
	switch r.Trait.Name {
	case "Display":
		trait = ""
	case "Debug":
		trait = "?"
	case "LowerHex":
		trait = "x"
	case "UpperHex":
		trait = "X"
	case "Octal":
		trait = "o"
	case "Binary":
		trait = "b"
	case "LowerExp":
		trait = "e"
	case "UpperExp":
		trait = "E"
	case "Pointer":
		trait = "p"
	default:
		return Value{}, false
	}
	fv := deref(args[1])
	if fv.T != VNative {
		return Value{}, false
	}
	f, ok := fv.R.(*Formatter)
	if !ok {
		return Value{}, false
	}
	in.fmtValue(f.buf, args[0], trait, &f.st, pos)
	return fmtOk(), true
}
