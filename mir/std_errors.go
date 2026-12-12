package mir

import "github.com/TechDufus/go-rust/interp"

// Native models of std's parse and conversion error types. The interpreter
// has its own runtime values for them; MIR synthesizes plain structs and
// enums with std's field and variant names so that derived-style Debug prints
// what rustc's does (`ParseIntError { kind: InvalidDigit }`), and the C
// emitter renders Display from StdErrorMessages.

// stdErrorKinds are the error-kind enums, variants in declaration order.
var stdErrorKinds = map[string][]string{
	"IntErrorKind":   {"Empty", "InvalidDigit", "PosOverflow", "NegOverflow", "Zero"},
	"FloatErrorKind": {"Empty", "Invalid"},
	"CharErrorKind":  {"EmptyString", "TooManyChars"},
	// TryReserveErrorKind: allocation never fails natively, so only the
	// capacity overflow kind is produced.
	"TryReserveErrorKind": {"CapacityOverflow"},
}

// stdErrorStruct describes an error struct: its single field (named, tuple
// "0", or none for a unit struct) and the Display message per kind variant.
type stdErrorStruct struct {
	field string // "kind", "0", or "" (unit struct)
	kind  string // the field's kind enum ("" for `()` or no field)
	msgs  []string
}

var stdErrorStructs = map[string]stdErrorStruct{
	"ParseIntError": {field: "kind", kind: "IntErrorKind", msgs: []string{
		"cannot parse integer from empty string",
		"invalid digit found in string",
		"number too large to fit in target type",
		"number too small to fit in target type",
		"number would be zero for non-zero type",
	}},
	"TryFromIntError": {field: "0", kind: "IntErrorKind", msgs: []string{
		"cannot parse integer from empty string",
		"invalid digit found in string",
		"number too large to fit in target type",
		"number too small to fit in target type",
		"number would be zero for non-zero type",
	}},
	"ParseFloatError": {field: "kind", kind: "FloatErrorKind", msgs: []string{
		"cannot parse float from empty string",
		"invalid float literal",
	}},
	"ParseCharError": {field: "kind", kind: "CharErrorKind", msgs: []string{
		"cannot parse char from empty string",
		"too many characters in string",
	}},
	"ParseBoolError":   {msgs: []string{"provided string was not `true` or `false`"}},
	"BorrowError":      {msgs: []string{"RefCell already mutably borrowed"}},
	"BorrowMutError":   {msgs: []string{"RefCell already borrowed"}},
	"CharTryFromError": {field: "0", msgs: []string{"converted integer out of range for `char`"}},
	"TryReserveError": {field: "kind", kind: "TryReserveErrorKind", msgs: []string{
		"memory allocation failed because the computed capacity exceeded the collection's maximum",
	}},
	// fmt::Error, a unit struct.
	"Error": {msgs: []string{"an error occurred when formatting an argument"}},
}

// fmtResultTy is fmt::Result, `Result<(), fmt::Error>`.
func (l *lowerer) fmtResultTy() *Type {
	return &Type{Kind: TyResult, Ok: UnitTy, Err: l.stdErrorType("Error")}
}

func stdErrorCName(name string) string { return "gr_ty_std__" + name }

// StdErrorMessages reports, for a synthesized std error struct (by C name),
// the C field holding its kind enum ("" when it has one message) and the
// Display message per kind tag.
func StdErrorMessages(cname string) (kindField string, msgs []string, ok bool) {
	for name, s := range stdErrorStructs {
		if stdErrorCName(name) == cname {
			if s.kind != "" {
				kindField = "f_" + s.field
			}
			return kindField, s.msgs, true
		}
	}
	return "", nil, false
}

// StdUtf8Error reports whether cname is the synthesized Utf8Error (1) or
// FromUtf8Error (2); 0 otherwise.
func StdUtf8Error(cname string) int {
	switch cname {
	case stdErrorCName("Utf8Error"):
		return 1
	case stdErrorCName("FromUtf8Error"):
		return 2
	}
	return 0
}

// stdErrorType returns the native type of std error (or error kind) name,
// registering its definition on first use; nil if name is not modelled.
// IntErrorKind is public std API, declared in the prelude: that enum is used
// so user code can name and compare it.
func (l *lowerer) stdErrorType(name string) *Type {
	cname := stdErrorCName(name)
	if name == "IntErrorKind" && l.cp.Std != nil {
		if numMod, ok := l.cp.Std.Root.Types["num"].(*interp.Module); ok && numMod != nil {
			if td, ok := numMod.Types["IntErrorKind"].(*interp.TypeDef); ok {
				return l.instantiateTypeDef(td, nil)
			}
		}
	}
	if vs, ok := stdErrorKinds[name]; ok {
		if l.enumMap[cname] == nil {
			ed := &EnumDef{Name: cname, Rust: name}
			for i, v := range vs {
				ed.Variants = append(ed.Variants, EnumVariant{Name: v, Disc: int64(i)})
			}
			l.enumMap[cname] = ed
			l.prog.Enums = append(l.prog.Enums, ed)
		}
		return &Type{Kind: TyEnum, Name: cname}
	}
	if name == "Utf8Error" || name == "FromUtf8Error" {
		if l.structMap[cname] == nil {
			sd := &StructDef{Name: cname, Rust: name}
			if name == "Utf8Error" {
				sd.Fields = []Field{{Name: "valid_up_to", Type: UsizeTy}, {Name: "error_len", Type: &Type{Kind: TyOption, Elem: U8Ty}}}
			} else {
				sd.Fields = []Field{{Name: "bytes", Type: &Type{Kind: TyVec, Elem: U8Ty}}, {Name: "error", Type: l.stdErrorType("Utf8Error")}}
			}
			l.structMap[cname] = sd
			l.prog.Structs = append(l.prog.Structs, sd)
		}
		return &Type{Kind: TyStruct, Name: cname}
	}
	s, ok := stdErrorStructs[name]
	if !ok {
		return nil
	}
	if l.structMap[cname] == nil {
		sd := &StructDef{Name: cname, Rust: name, Tuple: s.field == "0"}
		switch {
		case s.kind != "":
			sd.Fields = []Field{{Name: s.field, Type: l.stdErrorType(s.kind)}}
		case s.field != "":
			sd.Fields = []Field{{Name: s.field, Type: UnitTy}}
		}
		l.structMap[cname] = sd
		l.prog.Structs = append(l.prog.Structs, sd)
	}
	return &Type{Kind: TyStruct, Name: cname}
}

// stdErrorKindVariant returns the index of variant v of error-kind enum t.
func (l *lowerer) stdErrorKindVariant(t *Type, v string) (int, bool) {
	if ed := l.enumMap[t.Name]; ed != nil {
		for i, vr := range ed.Variants {
			if vr.Name == v {
				return i, true
			}
		}
	}
	return 0, false
}

// parseErrType is the error type of `str::parse::<target>()`, or nil when the
// native backend still models it as a String.
func (l *lowerer) parseErrType(target *Type) *Type {
	switch {
	case target == nil:
		return nil
	case target.IsInt():
		return l.stdErrorType("ParseIntError")
	case target.IsFloat():
		return l.stdErrorType("ParseFloatError")
	case target.Kind == TyBool:
		return l.stdErrorType("ParseBoolError")
	case target.Kind == TyChar:
		return l.stdErrorType("ParseCharError")
	}
	return nil
}

// parseResultType is the type of `str::parse::<target>()`.
func (l *lowerer) parseResultType(target *Type) *Type {
	err := l.parseErrType(target)
	if err == nil {
		err = StringTy
	}
	return &Type{Kind: TyResult, Ok: target, Err: err}
}

// stdErrorValue builds std error name with kind variant (ignored for errors
// without a kind) into a fresh temporary.
func (fb *fnBuilder) stdErrorValue(name, variant string) Operand {
	ty := fb.l.stdErrorType(name)
	s := stdErrorStructs[name]
	var elems []Operand
	switch {
	case s.kind != "":
		kt := fb.l.stdErrorType(s.kind)
		vi, _ := fb.l.stdErrorKindVariant(kt, variant)
		k := fb.newTemp(kt)
		fb.emitAssign(k, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: kt.Name, VariantIdx: vi, Type: kt})
		elems = []Operand{{Kind: OpCopy, Place: k}}
	case s.field != "":
		elems = []Operand{fb.unitOp()}
	}
	tmp := fb.newTemp(ty)
	fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: ty.Name, Elems: elems, Type: ty})
	return Operand{Kind: OpCopy, Place: tmp}
}

// lowerCharTryFrom lowers `char::try_from(v)` for a u32 v: Ok when v is a
// Unicode scalar value (not a surrogate, at most 0x10FFFF), else
// Err(CharTryFromError(())).
func (fb *fnBuilder) lowerCharTryFrom(v Operand) Operand {
	rt := &Type{Kind: TyResult, Ok: CharTy, Err: fb.l.stdErrorType("CharTryFromError")}
	res := fb.newTemp(rt)
	u := fb.newTemp(U32Ty)
	fb.emitAssign(u, Rvalue{Kind: RvUse, Left: fb.coerce(v, U32Ty), Type: U32Ty})
	cmp := func(op string, n int64) Operand {
		t := fb.newTemp(BoolTy)
		fb.emitAssign(t, Rvalue{Kind: RvBinary, Op: op, Left: Operand{Kind: OpCopy, Place: u}, Right: fb.intOp(n, U32Ty), Type: BoolTy})
		return Operand{Kind: OpCopy, Place: t}
	}
	and := func(a, b Operand) Operand {
		t := fb.newTemp(BoolTy)
		fb.emitAssign(t, Rvalue{Kind: RvBinary, Op: "&", Left: a, Right: b, Type: BoolTy})
		return Operand{Kind: OpCopy, Place: t}
	}
	ok := fb.newTemp(BoolTy)
	fb.emitAssign(ok, Rvalue{Kind: RvBinary, Op: "|", Left: cmp("<", 0xD800), Right: and(cmp(">", 0xDFFF), cmp("<=", 0x10FFFF)), Type: BoolTy})
	okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: ok}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
	fb.cur = okBB
	c := fb.newTemp(CharTy)
	fb.emitAssign(c, Rvalue{Kind: RvCast, Left: Operand{Kind: OpCopy, Place: u}, CastTy: CharTy, Type: CharTy})
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{{Kind: OpCopy, Place: c}}, Type: rt})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = errBB
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{fb.stdErrorValue("CharTryFromError", "")}, Type: rt})
	fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	fb.cur = joinBB
	return Operand{Kind: OpCopy, Place: res}
}

// stdErrorFmtFn returns the `fmt(&self, &mut Formatter) -> fmt::Result`
// implementing Display for synthesized std error type ty (for `dyn Error`
// vtables), or "" when ty is not one.
func (l *lowerer) stdErrorFmtFn(ty *Type) string {
	if ty == nil || ty.Kind != TyStruct {
		return ""
	}
	if _, _, ok := StdErrorMessages(ty.Name); !ok && StdUtf8Error(ty.Name) == 0 {
		return ""
	}
	name := ty.Name + "__Display__fmt"
	if _, exists := l.fnMap[name]; exists {
		return name
	}
	rt := l.fmtResultTy()
	self := &Type{Kind: TyRef, Elem: ty}
	mfn := &Function{
		Name:    name,
		Rust:    "<" + ty.String() + " as Display>::fmt",
		RetType: rt,
		Locals: []Local{
			{ID: 0, Name: "_ret", Type: rt, Mut: true},
			{ID: 1, Name: "self", Type: self},
			{ID: 2, Name: "f", Type: FormatterTy, Mut: true},
		},
		Params: []LocalID{1, 2},
	}
	l.fnMap[name] = mfn
	l.prog.Functions = append(l.prog.Functions, mfn)
	fb := &fnBuilder{l: l, fn: mfn, mod: l.cp.Crate.Root, terminated: map[BlockID]bool{}}
	fb.cur = fb.newBlock()
	fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "std_error_display", Elems: []Operand{
		{Kind: OpCopy, Place: Place{Local: 1, Type: self}},
		{Kind: OpCopy, Place: Place{Local: 2, Type: FormatterTy}},
	}, Type: UnitTy})
	fb.emitAssign(Place{Local: 0, Type: rt}, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{fb.unitOp()}, Type: rt})
	fb.terminate(Terminator{Kind: TermReturn})
	return name
}

// utf8ErrorMethod lowers the accessors of Utf8Error (`valid_up_to`,
// `error_len`) and FromUtf8Error (`utf8_error`, `into_bytes`).
func (fb *fnBuilder) utf8ErrorMethod(base Place, bty *Type, method string) (Operand, bool) {
	if bty == nil || bty.Kind != TyStruct {
		return Operand{}, false
	}
	kind := StdUtf8Error(bty.Name)
	field := ""
	switch {
	case kind == 1 && (method == "valid_up_to" || method == "error_len"):
		field = method
	case kind == 2 && method == "utf8_error":
		field = "error"
	case kind == 2 && method == "into_bytes":
		field = "bytes"
	default:
		return Operand{}, false
	}
	st := fb.l.structMap[bty.Name]
	for i, f := range st.Fields {
		if f.Name == field {
			p := Place{Local: base.Local, Projs: append(append([]Projection{}, base.Projs...), Projection{Kind: ProjField, FieldIdx: i, FieldName: f.Name, Type: f.Type}), Type: f.Type}
			op := Operand{Kind: OpCopy, Place: p}
			if method == "into_bytes" {
				fb.markMoved(Operand{Kind: OpCopy, Place: base})
			}
			return op, true
		}
	}
	return Operand{}, false
}
