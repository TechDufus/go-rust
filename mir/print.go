package mir

import (
	"fmt"
	"strings"
)

// String formats a concrete MIR type in Rust-like syntax.
func (t *Type) String() string {
	if t == nil {
		return "()"
	}
	switch t.Kind {
	case TyUnit:
		return "()"
	case TyNever:
		return "!"
	case TyBool:
		return "bool"
	case TyChar:
		return "char"
	case TyI8:
		return "i8"
	case TyI16:
		return "i16"
	case TyI32:
		return "i32"
	case TyI64:
		return "i64"
	case TyI128:
		return "i128"
	case TyIsize:
		return "isize"
	case TyU8:
		return "u8"
	case TyU16:
		return "u16"
	case TyU32:
		return "u32"
	case TyU64:
		return "u64"
	case TyU128:
		return "u128"
	case TyUsize:
		return "usize"
	case TyF32:
		return "f32"
	case TyF64:
		return "f64"
	case TyStr:
		return "&str"
	case TyString:
		return "String"
	case TyFile:
		return "File"
	case TyInstant:
		return "Instant"
	case TyFormatter:
		return "&mut Formatter"
	case TyRef:
		if t.Guard {
			if t.Mut {
				return "RefMut<" + t.Elem.String() + ">"
			}
			return "Ref<" + t.Elem.String() + ">"
		}
		if t.Mut {
			return "&mut " + t.Elem.String()
		}
		return "&" + t.Elem.String()
	case TyPtr:
		if t.Mut {
			return "*mut " + t.Elem.String()
		}
		return "*const " + t.Elem.String()
	case TySlice:
		if t.Mut {
			return "&mut [" + t.Elem.String() + "]"
		}
		return "&[" + t.Elem.String() + "]"
	case TyArray:
		return fmt.Sprintf("[%s; %d]", t.Elem.String(), t.Len)
	case TyTuple:
		parts := make([]string, len(t.Elems))
		for i, e := range t.Elems {
			parts[i] = e.String()
		}
		if len(parts) == 1 {
			return "(" + parts[0] + ",)"
		}
		return "(" + strings.Join(parts, ", ") + ")"
	case TyStruct, TyEnum, TyDynTrait:
		return t.Name
	case TyVec:
		if t.Heap {
			return "BinaryHeap<" + t.Elem.String() + ">"
		}
		if t.Deque {
			return "VecDeque<" + t.Elem.String() + ">"
		}
		return "Vec<" + t.Elem.String() + ">"
	case TyBox:
		return "Box<" + t.Elem.String() + ">"
	case TyOption:
		return "Option<" + t.Elem.String() + ">"
	case TyResult:
		return fmt.Sprintf("Result<%s, %s>", t.Ok.String(), t.Err.String())
	case TyHashMap:
		return fmt.Sprintf("HashMap<%s, %s>", t.Key.String(), t.Val.String())
	case TyHashSet:
		return "HashSet<" + t.Elem.String() + ">"
	case TyRc:
		return "Rc<" + t.Elem.String() + ">"
	case TyWeak:
		return "Weak<" + t.Elem.String() + ">"
	case TyRefCell:
		return "RefCell<" + t.Elem.String() + ">"
	case TyCell:
		return "Cell<" + t.Elem.String() + ">"
	case TyUnsafeCell:
		return "UnsafeCell<" + t.Elem.String() + ">"
	case TyBufReader:
		return "BufReader<" + t.Elem.String() + ">"
	case TyRange:
		if t.Inclusive {
			return "RangeInclusive<" + t.Elem.String() + ">"
		}
		return "Range<" + t.Elem.String() + ">"
	case TyFnPtr:
		parts := make([]string, len(t.Elems))
		for i, e := range t.Elems {
			parts[i] = e.String()
		}
		return fmt.Sprintf("fn(%s) -> %s", strings.Join(parts, ", "), t.Ret.String())
	case TyMutex:
		return "Mutex<" + t.Elem.String() + ">"
	case TyMutexGuard:
		return "MutexGuard<" + t.Elem.String() + ">"
	case TyRwLock:
		return "RwLock<" + t.Elem.String() + ">"
	case TyRwGuard:
		return "RwGuard<" + t.Elem.String() + ">"
	case TyAtomic:
		return "Atomic<" + t.Elem.String() + ">"
	case TyJoinHandle:
		return "JoinHandle<" + t.Elem.String() + ">"
	case TySender:
		return "Sender<" + t.Elem.String() + ">"
	case TyReceiver:
		return "Receiver<" + t.Elem.String() + ">"
	case TyTcpListener:
		return "TcpListener"
	case TyTcpStream:
		return "TcpStream"
	case TyCommand:
		return "Command"
	case TyOutput:
		return "Output"
	case TyExitStatus:
		return "ExitStatus"
	case TyDebugBuilder:
		return "DebugBuilder"
	case TyHasher:
		return "DefaultHasher"
	case TyRandomState:
		return "RandomState"
	case TyStdout:
		return "Stdout"
	case TyStderr:
		return "Stderr"
	default:
		return "<unknown>"
	}
}

// Mangle returns a unique C-identifier-safe key for t.
func (t *Type) Mangle() string {
	if t == nil {
		return "unit"
	}
	switch t.Kind {
	case TyUnit:
		return "unit"
	case TyNever:
		return "never"
	case TyBool:
		return "bool"
	case TyChar:
		return "char"
	case TyI8:
		return "i8"
	case TyI16:
		return "i16"
	case TyI32:
		return "i32"
	case TyI64:
		return "i64"
	case TyI128:
		return "i128"
	case TyIsize:
		return "isize"
	case TyU8:
		return "u8"
	case TyU16:
		return "u16"
	case TyU32:
		return "u32"
	case TyU64:
		return "u64"
	case TyU128:
		return "u128"
	case TyUsize:
		return "usize"
	case TyF32:
		return "f32"
	case TyF64:
		return "f64"
	case TyStr:
		return "str"
	case TyString:
		return "String"
	case TyFile:
		return "File"
	case TyInstant:
		return "Instant"
	case TyFormatter:
		return "Fmt"
	case TyRef:
		if t.Guard {
			if t.Mut {
				return "rgm_" + t.Elem.Mangle()
			}
			return "rg_" + t.Elem.Mangle()
		}
		if t.Mut {
			return "rm_" + t.Elem.Mangle()
		}
		return "r_" + t.Elem.Mangle()
	case TyPtr:
		if t.Mut {
			return "pm_" + t.Elem.Mangle()
		}
		return "p_" + t.Elem.Mangle()
	case TySlice:
		if t.Mut {
			return "sm_" + t.Elem.Mangle()
		}
		return "s_" + t.Elem.Mangle()
	case TyArray:
		return fmt.Sprintf("a%d_%s", t.Len, t.Elem.Mangle())
	case TyTuple:
		if len(t.Elems) == 0 {
			return "unit"
		}
		parts := make([]string, len(t.Elems))
		for i, e := range t.Elems {
			parts[i] = e.Mangle()
		}
		return fmt.Sprintf("t%d_%s", len(parts), strings.Join(parts, "_"))
	case TyStruct, TyEnum, TyDynTrait:
		return sanitizeIdent(t.Name)
	case TyVec:
		if t.Heap {
			return "binheap_" + t.Elem.Mangle()
		}
		if t.Deque {
			return "vecdeque_" + t.Elem.Mangle()
		}
		return "vec_" + t.Elem.Mangle()
	case TyBox:
		return "box_" + t.Elem.Mangle()
	case TyOption:
		return "opt_" + t.Elem.Mangle()
	case TyResult:
		return "res_" + t.Ok.Mangle() + "__" + t.Err.Mangle()
	case TyHashMap:
		return "map_" + t.Key.Mangle() + "__" + t.Val.Mangle()
	case TyHashSet:
		return "set_" + t.Elem.Mangle()
	case TyRc:
		return "rc_" + t.Elem.Mangle()
	case TyWeak:
		return "weak_" + t.Elem.Mangle()
	case TyRefCell:
		return "refcell_" + t.Elem.Mangle()
	case TyCell:
		return "cell_" + t.Elem.Mangle()
	case TyUnsafeCell:
		return "ucell_" + t.Elem.Mangle()
	case TyBufReader:
		return "bufr_" + t.Elem.Mangle()
	case TyRange:
		if t.Inclusive {
			return "rngi_" + t.Elem.Mangle()
		}
		return "rng_" + t.Elem.Mangle()
	case TyFnPtr:
		parts := make([]string, len(t.Elems))
		for i, e := range t.Elems {
			parts[i] = e.Mangle()
		}
		return "fn_" + strings.Join(parts, "_") + "_r_" + t.Ret.Mangle()
	case TyMutex:
		return "mutex_" + t.Elem.Mangle()
	case TyMutexGuard:
		return "mguard_" + t.Elem.Mangle()
	case TyRwLock:
		return "rwlock_" + t.Elem.Mangle()
	case TyRwGuard:
		if t.Mut {
			return "rwguard_m_" + t.Elem.Mangle()
		}
		return "rwguard_" + t.Elem.Mangle()
	case TyAtomic:
		return "atomic_" + t.Elem.Mangle()
	case TyJoinHandle:
		return "join_" + t.Elem.Mangle()
	case TySender:
		return "tx_" + t.Elem.Mangle()
	case TyReceiver:
		return "rx_" + t.Elem.Mangle()
	case TyTcpListener:
		return "tcplistener"
	case TyTcpStream:
		return "tcpstream"
	case TyCommand:
		return "command"
	case TyOutput:
		return "cmdoutput"
	case TyExitStatus:
		return "exitstatus"
	case TyDebugBuilder:
		return "dbgb"
	case TyHasher:
		return "hasher"
	case TyRandomState:
		return "randomstate"
	case TyStdout:
		return "stdout"
	case TyStderr:
		return "stderr"
	default:
		return "unk"
	}
}

// TypeEq reports structural equality of two concrete MIR types.
func TypeEq(a, b *Type) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil || a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case TyStruct, TyEnum, TyDynTrait:
		return a.Name == b.Name
	case TyRef, TyPtr, TySlice:
		return a.Mut == b.Mut && TypeEq(a.Elem, b.Elem)
	case TyArray:
		return a.Len == b.Len && TypeEq(a.Elem, b.Elem)
	case TyVec:
		return a.Deque == b.Deque && a.Heap == b.Heap && TypeEq(a.Elem, b.Elem)
	case TyBox, TyOption, TyBufReader, TyHashSet, TyRc, TyWeak, TyRefCell, TyCell, TyUnsafeCell, TyMutex, TyMutexGuard, TyRwLock, TyAtomic, TyJoinHandle, TySender, TyReceiver:
		return TypeEq(a.Elem, b.Elem)
	case TyRwGuard:
		return a.Mut == b.Mut && TypeEq(a.Elem, b.Elem)
	case TyRange:
		return a.Inclusive == b.Inclusive && TypeEq(a.Elem, b.Elem)
	case TyResult:
		return TypeEq(a.Ok, b.Ok) && TypeEq(a.Err, b.Err)
	case TyHashMap:
		return TypeEq(a.Key, b.Key) && TypeEq(a.Val, b.Val)
	case TyTuple:
		if len(a.Elems) != len(b.Elems) {
			return false
		}
		for i := range a.Elems {
			if !TypeEq(a.Elems[i], b.Elems[i]) {
				return false
			}
		}
		return true
	case TyFnPtr:
		if len(a.Elems) != len(b.Elems) || !TypeEq(a.Ret, b.Ret) {
			return false
		}
		for i := range a.Elems {
			if !TypeEq(a.Elems[i], b.Elems[i]) {
				return false
			}
		}
		return true
	}
	return true
}

func sanitizeIdent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// Format returns a human-readable dump of the MIR program (`--emit=mir`).
func (p *Program) Format() string {
	var sb strings.Builder
	for _, st := range p.Structs {
		fmt.Fprintf(&sb, "struct %s {\n", st.Name)
		for _, f := range st.Fields {
			fmt.Fprintf(&sb, "    %s: %s,\n", f.Name, f.Type)
		}
		sb.WriteString("}\n\n")
	}
	for _, en := range p.Enums {
		fmt.Fprintf(&sb, "enum %s {\n", en.Name)
		for _, v := range en.Variants {
			if len(v.Fields) == 0 {
				fmt.Fprintf(&sb, "    %s = %d,\n", v.Name, v.Disc)
			} else {
				var fs []string
				for _, f := range v.Fields {
					fs = append(fs, f.Name+": "+f.Type.String())
				}
				fmt.Fprintf(&sb, "    %s(%s) = %d,\n", v.Name, strings.Join(fs, ", "), v.Disc)
			}
		}
		sb.WriteString("}\n\n")
	}
	for _, ex := range p.Externs {
		var ps []string
		for _, pt := range ex.Params {
			ps = append(ps, pt.String())
		}
		fmt.Fprintf(&sb, "extern \"C\" fn %s(%s) -> %s;\n", ex.Name, strings.Join(ps, ", "), ex.Ret)
	}
	if len(p.Externs) > 0 {
		sb.WriteByte('\n')
	}
	for _, fn := range p.Functions {
		var ps []string
		for _, pid := range fn.Params {
			l := fn.Locals[pid]
			ps = append(ps, fmt.Sprintf("_%d: %s", l.ID, l.Type))
		}
		fmt.Fprintf(&sb, "fn %s(%s) -> %s {\n", fn.Name, strings.Join(ps, ", "), fn.RetType)
		for _, l := range fn.Locals {
			name := ""
			if l.Name != "" {
				name = " // " + l.Name
			}
			mut := ""
			if l.Mut {
				mut = "mut "
			}
			fmt.Fprintf(&sb, "    let %s_%d: %s;%s\n", mut, l.ID, l.Type, name)
		}
		for _, bb := range fn.Blocks {
			fmt.Fprintf(&sb, "\n    bb%d:\n", bb.ID)
			for _, st := range bb.Stmts {
				fmt.Fprintf(&sb, "        %s\n", formatStmt(st))
			}
			fmt.Fprintf(&sb, "        %s\n", formatTerm(bb.Term))
		}
		sb.WriteString("}\n\n")
	}
	return sb.String()
}

func formatPlace(p Place) string {
	s := fmt.Sprintf("_%d", p.Local)
	for _, pr := range p.Projs {
		switch pr.Kind {
		case ProjDeref:
			s = "(*" + s + ")"
		case ProjField:
			if pr.FieldName != "" {
				s = fmt.Sprintf("%s.%s", s, pr.FieldName)
			} else {
				s = fmt.Sprintf("%s.%d", s, pr.FieldIdx)
			}
		case ProjIndex:
			s = fmt.Sprintf("%s[_%d]", s, pr.IndexLocal)
		case ProjDowncast:
			s = fmt.Sprintf("(%s as #%d)", s, pr.VariantIdx)
		}
	}
	return s
}

func formatOp(o Operand) string {
	switch o.Kind {
	case OpConst:
		c := o.Const
		switch c.Kind {
		case ConstUnit:
			return "const ()"
		case ConstBool:
			return fmt.Sprintf("const %v", c.Bool)
		case ConstChar:
			return fmt.Sprintf("const %q", c.Char)
		case ConstInt, ConstUint:
			lo := c.Uint
			if c.Kind == ConstInt {
				lo = uint64(c.Int)
			}
			if c.Hi != 0 {
				return fmt.Sprintf("const 0x%016x%016x_%s", c.Hi, lo, c.Type)
			}
			if c.Kind == ConstInt {
				return fmt.Sprintf("const %d_%s", c.Int, c.Type)
			}
			return fmt.Sprintf("const %d_%s", c.Uint, c.Type)
		case ConstFloat:
			return fmt.Sprintf("const %g_%s", c.Float, c.Type)
		case ConstStr:
			return fmt.Sprintf("const %q", c.Str)
		case ConstFnPtr:
			return fmt.Sprintf("const fn(%s)", c.Fn)
		}
	case OpCopy:
		return "copy " + formatPlace(o.Place)
	case OpMove:
		return "move " + formatPlace(o.Place)
	}
	return "?"
}

func formatRvalue(rv Rvalue) string {
	switch rv.Kind {
	case RvUse:
		return formatOp(rv.Left)
	case RvUnary:
		return fmt.Sprintf("%s(%s)", rv.Op, formatOp(rv.Left))
	case RvBinary:
		return fmt.Sprintf("%s(%s, %s)", rv.Op, formatOp(rv.Left), formatOp(rv.Right))
	case RvCast:
		return fmt.Sprintf("%s as %s", formatOp(rv.Left), rv.CastTy)
	case RvRef:
		if rv.Mut {
			return "&mut " + formatPlace(rv.Place)
		}
		return "&" + formatPlace(rv.Place)
	case RvAddrOf:
		if rv.Mut {
			return "&raw mut " + formatPlace(rv.Place)
		}
		return "&raw const " + formatPlace(rv.Place)
	case RvLen:
		return "len(" + formatPlace(rv.Place) + ")"
	case RvDiscriminant:
		return "discriminant(" + formatPlace(rv.Place) + ")"
	case RvRepeat:
		return fmt.Sprintf("[%s; %d]", formatOp(rv.Left), rv.RepeatLen)
	case RvSlice:
		return fmt.Sprintf("&%s[..]", formatPlace(rv.Place))
	case RvAggregate:
		var es []string
		for _, e := range rv.Elems {
			es = append(es, formatOp(e))
		}
		return fmt.Sprintf("agg(%s#%d: %s)", rv.AggName, rv.VariantIdx, strings.Join(es, ", "))
	case RvIntrinsic:
		var es []string
		for _, e := range rv.Elems {
			es = append(es, formatOp(e))
		}
		return fmt.Sprintf("@%s(%s)", rv.Intrinsic, strings.Join(es, ", "))
	}
	return "?"
}

func formatStmt(st Stmt) string {
	switch st.Kind {
	case StmtAssign:
		return fmt.Sprintf("%s = %s;", formatPlace(st.Place), formatRvalue(st.Rvalue))
	case StmtEval:
		return fmt.Sprintf("%s;", formatRvalue(st.Rvalue))
	case StmtDrop:
		return fmt.Sprintf("drop(%s);", formatPlace(st.Place))
	default:
		return "nop;"
	}
}

func formatTerm(t Terminator) string {
	switch t.Kind {
	case TermGoto:
		return fmt.Sprintf("goto -> bb%d;", t.Target)
	case TermSwitchInt:
		var ts []string
		for _, st := range t.Targets {
			ts = append(ts, fmt.Sprintf("%d: bb%d", st.Value, st.Target))
		}
		ts = append(ts, fmt.Sprintf("otherwise: bb%d", t.Otherwise))
		return fmt.Sprintf("switchInt(%s) -> [%s];", formatOp(t.Discr), strings.Join(ts, ", "))
	case TermCall:
		var as []string
		for _, a := range t.Args {
			as = append(as, formatOp(a))
		}
		callee := t.Callee
		if t.Indirect != nil {
			callee = "(" + formatOp(*t.Indirect) + ")"
		}
		if t.Dest != nil {
			return fmt.Sprintf("%s = %s(%s) -> bb%d;", formatPlace(*t.Dest), callee, strings.Join(as, ", "), t.Next)
		}
		return fmt.Sprintf("%s(%s) -> bb%d;", callee, strings.Join(as, ", "), t.Next)
	case TermReturn:
		return "return;"
	case TermUnreachable:
		return "unreachable;"
	case TermPanic:
		return fmt.Sprintf("panic(%s);", formatOp(t.PanicMsg))
	}
	return "?"
}
