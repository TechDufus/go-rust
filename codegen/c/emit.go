package cgen

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/mir"
	"github.com/TechDufus/go-rust/syntax"
)

// EmitOptions controls C11 codegen behavior.
type EmitOptions struct {
	DebugOverflow bool // check integer arithmetic overflow and panic (exit 101)
}

// Emit lowers a monomorphized MIR program to standalone C11 source code.
func Emit(prog *mir.Program) (string, error) {
	return EmitWithOptions(prog, EmitOptions{})
}

// EmitWithOptions lowers a monomorphized MIR program to standalone C11 source code.
func EmitWithOptions(prog *mir.Program, opts EmitOptions) (string, error) {
	e := &emitter{
		prog:          prog,
		debugOverflow: opts.DebugOverflow,
		structByKey:   map[string]*mir.StructDef{},
		enumByKey:     map[string]*mir.EnumDef{},
		dynByKey:      map[string]*mir.DynTraitDef{},
		fnByName:      map[string]*mir.Function{},
		emittedTys:    map[string]bool{},
		fwdDeclTys:    map[string]bool{},
		emittedHelp:   map[string]bool{},
		visiting:      map[string]bool{},
	}
	for _, st := range prog.Structs {
		e.structByKey[st.Name] = st
	}
	for _, en := range prog.Enums {
		e.enumByKey[en.Name] = en
	}
	for _, dt := range prog.DynTraits {
		e.dynByKey[dt.Name] = dt
	}
	for _, fn := range prog.Functions {
		e.fnByName[fn.Name] = fn
		if fn.Tracked {
			e.anyTracked = true
		}
	}
	return e.emitProgram()
}

type emitter struct {
	prog          *mir.Program
	debugOverflow bool
	structByKey   map[string]*mir.StructDef
	enumByKey     map[string]*mir.EnumDef
	dynByKey      map[string]*mir.DynTraitDef
	fnByName      map[string]*mir.Function
	emittedTys    map[string]bool
	fwdDeclTys    map[string]bool
	deferredTys   []*mir.Type
	emittedHelp   map[string]bool
	visiting      map[string]bool
	typeDecls     strings.Builder
	rcDecls       strings.Builder
	helperDecls   strings.Builder
	eqDecls       strings.Builder
	eqFwdDecls    strings.Builder
	tmpSeq        int
	tlsInit       map[string]string // thread_local! static -> its init fn
	anyTracked    bool              // some function is #[track_caller]
}

func (e *emitter) nextTmp() string {
	e.tmpSeq++
	return fmt.Sprintf("_ct%d", e.tmpSeq)
}

func (e *emitter) emitProgram() (string, error) {
	e.tlsInit = map[string]string{}
	for _, sd := range e.prog.Statics {
		if sd.InitFn != "" {
			e.tlsInit[sd.Name] = sd.InitFn
		}
	}
	// 1. Collect and emit all composite type definitions in dependency order.
	for _, st := range e.prog.Structs {
		e.ensureType(&mir.Type{Kind: mir.TyStruct, Name: st.Name})
	}
	for _, en := range e.prog.Enums {
		e.ensureType(&mir.Type{Kind: mir.TyEnum, Name: en.Name})
	}
	for len(e.deferredTys) > 0 {
		dt := e.deferredTys[0]
		e.deferredTys = e.deferredTys[1:]
		e.ensureType(dt)
	}
	for _, dt := range e.prog.DynTraits {
		for _, m := range dt.Methods {
			e.ensureType(m.Ret)
			for _, pt := range m.Params {
				e.ensureType(pt)
			}
		}
	}
	for _, vt := range e.prog.VTables {
		e.ensureType(vt.ImplType)
	}
	for _, sp := range e.prog.Spawns {
		e.ensureType(sp.EnvType)
		e.ensureType(sp.RetType)
	}
	for _, sd := range e.prog.Statics {
		e.ensureType(sd.Type)
	}
	// Extern declarations name their parameter and return types before any
	// function body (`Option<unsafe extern "C" fn(..)>` callbacks).
	for _, ex := range e.prog.Externs {
		e.ensureType(ex.Ret)
		for _, pt := range ex.Params {
			e.ensureType(pt)
		}
	}
	for _, fn := range e.prog.Functions {
		e.ensureType(fn.RetType)
		for _, loc := range fn.Locals {
			e.ensureType(loc.Type)
		}
		for _, bb := range fn.Blocks {
			for _, st := range bb.Stmts {
				e.ensureType(st.Place.Type)
				e.ensureType(st.Rvalue.Type)
				if st.Rvalue.CastTy != nil {
					e.ensureType(st.Rvalue.CastTy)
				}
				for _, el := range st.Rvalue.Elems {
					e.ensureType(el.Type())
				}
				for _, ta := range st.Rvalue.TyArgs {
					e.ensureType(ta)
				}
			}
		}
	}

	// Emit function bodies first so lazy helpers (e.g. structural gr_eq_*) are registered before header output.
	var fnDefs strings.Builder
	for _, fn := range e.prog.Functions {
		if err := e.emitFunction(&fnDefs, fn); err != nil {
			return "", err
		}
		fnDefs.WriteByte('\n')
	}
	// VTable trampolines too: their Debug shims register helpers.
	var vtDefs strings.Builder
	for _, vt := range e.prog.VTables {
		e.emitVTable(&vtDefs, vt)
	}

	var out strings.Builder
	out.WriteString(runtimeC)

	// Forward declarations for user structs, unions, enums, and dyn trait fat pointers.
	for _, st := range e.prog.Structs {
		kw := "struct"
		if st.IsUnion {
			kw = "union"
		}
		fmt.Fprintf(&out, "typedef %s %s %s;\n", kw, st.Name, st.Name)
	}
	for _, en := range e.prog.Enums {
		fmt.Fprintf(&out, "typedef struct %s %s;\n", en.Name, en.Name)
	}
	for _, dt := range e.prog.DynTraits {
		fmt.Fprintf(&out, "typedef struct %s_vt %s_vt;\n", dt.Name, dt.Name)
		fmt.Fprintf(&out, "typedef struct { void *data; const %s_vt *vt; } %s;\n", dt.Name, dt.Name)
	}
	out.WriteByte('\n')

	// Concrete composite type definitions, followed by Rc box structs (which may hold recursive struct values).
	out.WriteString(e.typeDecls.String())
	out.WriteString(e.rcDecls.String())
	// VTable struct layouts (after all parameter/return types are defined).
	for _, dt := range e.prog.DynTraits {
		fmt.Fprintf(&out, "struct %s_vt {\n", dt.Name)
		out.WriteString("    void (*drop_fn)(void *);\n")
		out.WriteString("    size_t align;\n")
		out.WriteString("    size_t size;\n")
		out.WriteString("    size_t ralign;\n")
		out.WriteString("    uint64_t type_id;\n")
		for _, m := range dt.Methods {
			retC := e.cType(m.Ret)
			if m.Ret == nil || m.Ret.Kind == mir.TyUnit || m.Ret.Kind == mir.TyNever {
				retC = "void"
			}
			ps := []string{"void *"}
			for _, pt := range m.Params {
				ps = append(ps, e.cType(pt))
			}
			fmt.Fprintf(&out, "    %s (*m_%s)(%s);\n", retC, m.Name, strings.Join(ps, ", "))
		}
		for i := range dt.Upcasts {
			fmt.Fprintf(&out, "    const void *up%d;\n", i)
		}
		out.WriteString("};\n")
	}
	out.WriteByte('\n')

	// Typed runtime helpers (Vec, HashMap, etc.) and structural equality helpers.
	out.WriteString(e.eqFwdDecls.String())
	out.WriteString(e.helperDecls.String())
	out.WriteString(e.eqDecls.String())
	out.WriteByte('\n')

	// Extern "C" declarations (use __asm__ symbol alias so declarations never clash
	// with standard C headers like <string.h> or <math.h> regardless of signedness).
	for _, ex := range e.prog.Externs {
		// Thin raw pointers cross the C boundary as `void *`: C converts any
		// object pointer to and from it, so a pointee type resolved differently
		// at the declaration and the call (`*mut libc::c_void`) still links.
		externC := func(t *mir.Type) string {
			if t != nil && t.Kind == mir.TyPtr && t.Elem != nil && t.Elem.Kind != mir.TySlice && t.Elem.Kind != mir.TyStr && t.Elem.Kind != mir.TyDynTrait {
				return "void *"
			}
			return e.cType(t)
		}
		retC := externC(ex.Ret)
		if ex.Ret == nil || ex.Ret.Kind == mir.TyUnit {
			retC = "void"
		}
		var ps []string
		for _, pt := range ex.Params {
			ps = append(ps, externC(pt))
		}
		if ex.Variadic {
			ps = append(ps, "...")
		}
		if len(ps) == 0 {
			ps = []string{"void"}
		}
		fmt.Fprintf(&out, "extern %s gr_ext_%s(%s) __asm__(%s);\n", retC, ex.Name, strings.Join(ps, ", "), cQuote(ex.Name))
	}
	if len(e.prog.Externs) > 0 {
		out.WriteByte('\n')
	}

	// Statics.
	for _, sd := range e.prog.Statics {
		if sd.InitFn != "" {
			// Initialised on first access (static_addr): per thread for a
			// thread_local!, once for a promoted constant.
			tl := ""
			if sd.ThreadLocal {
				tl = "_Thread_local "
			}
			fmt.Fprintf(&out, "static %s%s %s;\nstatic %sbool %s__ready;\n", tl, e.cType(sd.Type), sd.Name, tl, sd.Name)
			continue
		}
		if sd.HasConstInit {
			if sd.InitVal.Kind == mir.ConstStr {
				fmt.Fprintf(&out, "static %s %s = { (const uint8_t *)%s, %d };\n", e.cType(sd.Type), sd.Name, cQuote(sd.InitVal.Str), len(sd.InitVal.Str))
			} else {
				fmt.Fprintf(&out, "static %s %s = %s;\n", e.cType(sd.Type), sd.Name, e.emitConst(sd.InitVal))
			}
		} else {
			fmt.Fprintf(&out, "static %s %s;\n", e.cType(sd.Type), sd.Name)
		}
	}
	if len(e.prog.Statics) > 0 {
		out.WriteByte('\n')
	}

	// Function forward declarations.
	for _, fn := range e.prog.Functions {
		out.WriteString(e.fnSignature(fn))
		out.WriteString(";\n")
	}
	out.WriteByte('\n')

	// Concrete VTable trampolines & static instances (declared first when
	// vtables point at each other through upcast slots).
	for _, vt := range e.prog.VTables {
		if len(vt.Upcasts) > 0 {
			for _, v := range e.prog.VTables {
				fmt.Fprintf(&out, "static const %s_vt %s;\n", v.DynName, v.Name)
			}
			break
		}
	}
	out.WriteString(vtDefs.String())
	if len(e.prog.VTables) > 0 {
		out.WriteByte('\n')
	}

	// Thread spawn trampolines.
	for _, sp := range e.prog.Spawns {
		e.emitSpawnTrampoline(&out, sp)
	}
	if len(e.prog.Spawns) > 0 {
		out.WriteByte('\n')
	}

	// Function definitions.
	out.WriteString(fnDefs.String())

	// C main entry wrapper.
	if e.prog.Entry != "" {
		entryFn := e.fnByName[e.prog.Entry]
		out.WriteString("int main(int argc, char **argv) {\n")
		out.WriteString("    gr_argc = argc;\n")
		out.WriteString("    gr_argv = argv;\n")
		// Rust's stdout is a LineWriter even into a pipe or file: lines go
		// out as they complete, ordered with raw fd writes (`libc::write`).
		out.WriteString("    setvbuf(stdout, NULL, _IOLBF, BUFSIZ);\n")
		if e.prog.InitFn != "" {
			fmt.Fprintf(&out, "    %s();\n", e.prog.InitFn)
		}
		if entryFn != nil && entryFn.RetType != nil && entryFn.RetType.Kind == mir.TyResult {
			fmt.Fprintf(&out, "    %s _r = %s();\n", e.cType(entryFn.RetType), e.prog.Entry)
			if entryFn.RetType.Err != nil && entryFn.RetType.Err.Kind == mir.TyString {
				out.WriteString("    if (!_r.is_ok) { fprintf(stderr, \"Error: %.*s\\n\", (int)_r.u.err.len, _r.u.err.ptr ? _r.u.err.ptr : \"\"); return 1; }\n")
			} else {
				out.WriteString("    if (!_r.is_ok) { fprintf(stderr, \"Error\\n\"); return 1; }\n")
			}
		} else {
			fmt.Fprintf(&out, "    %s();\n", e.prog.Entry)
		}
		out.WriteString("    return 0;\n")
		out.WriteString("}\n")
	}
	return out.String(), nil
}

func (e *emitter) cType(t *mir.Type) string {
	if t == nil {
		return "gr_unit"
	}
	switch t.Kind {
	case mir.TyUnit, mir.TyNever:
		return "gr_unit"
	case mir.TyBool:
		return "bool"
	case mir.TyChar:
		return "uint32_t"
	case mir.TyI8:
		return "int8_t"
	case mir.TyI16:
		return "int16_t"
	case mir.TyI32:
		return "int32_t"
	case mir.TyI64:
		return "int64_t"
	case mir.TyI128:
		return "__int128"
	case mir.TyIsize:
		return "ptrdiff_t"
	case mir.TyU8:
		return "uint8_t"
	case mir.TyU16:
		return "uint16_t"
	case mir.TyU32:
		return "uint32_t"
	case mir.TyU64:
		return "uint64_t"
	case mir.TyU128:
		return "unsigned __int128"
	case mir.TyUsize:
		return "size_t"
	case mir.TyF32:
		return "float"
	case mir.TyF64:
		return "double"
	case mir.TyStr:
		return "gr_str"
	case mir.TyString:
		return "gr_string"
	case mir.TyFile:
		return "gr_file"
	case mir.TyInstant:
		return "gr_instant"
	case mir.TyHasher:
		return "gr_sip"
	case mir.TyRandomState, mir.TyStdout, mir.TyStderr:
		return "gr_unit"
	case mir.TyFormatter:
		return "gr_fmt"
	case mir.TyTcpListener:
		return "gr_tcplistener"
	case mir.TyTcpStream:
		return "gr_tcpstream"
	case mir.TyCommand:
		return "gr_cmd"
	case mir.TyOutput:
		return "gr_cmd_output"
	case mir.TyExitStatus:
		return "gr_exitstatus"
	case mir.TyDebugBuilder:
		return "gr_dbgb"
	case mir.TyRef, mir.TyPtr, mir.TyBox:
		return e.cType(t.Elem) + " *"
	case mir.TyStruct, mir.TyEnum, mir.TyDynTrait:
		return t.Name
	case mir.TySlice, mir.TyArray, mir.TyTuple, mir.TyVec, mir.TyOption, mir.TyResult, mir.TyHashMap, mir.TyHashSet, mir.TyRefCell, mir.TyCell, mir.TyUnsafeCell, mir.TyBufReader, mir.TyRange, mir.TyFnPtr,
		mir.TyMutex, mir.TyMutexGuard, mir.TyRwLock, mir.TyRwGuard, mir.TyAtomic, mir.TyJoinHandle:
		if t.Kind == mir.TyVec && (t.Deque || t.Heap) {
			// VecDeque<T> has Vec<T>'s layout and runtime helpers.
			return "gr_t_vec_" + t.Elem.Mangle()
		}
		return "gr_t_" + t.Mangle()
	case mir.TyRc:
		return "gr_t_" + t.Mangle() + " *"
	case mir.TyWeak:
		return "gr_t_rc_" + t.Elem.Mangle() + " *"
	case mir.TySender, mir.TyReceiver:
		return "gr_t_chan_" + t.Elem.Mangle() + " *"
	default:
		return "gr_unit"
	}
}

func (e *emitter) needsStructTag(t *mir.Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case mir.TyStruct, mir.TyEnum, mir.TySlice, mir.TyArray, mir.TyTuple, mir.TyVec, mir.TyOption, mir.TyResult, mir.TyRefCell, mir.TyCell, mir.TyUnsafeCell:
		return true
	}
	return false
}

func (e *emitter) emitStructOpen(cname string) {
	if !e.fwdDeclTys[cname] {
		fmt.Fprintf(&e.typeDecls, "typedef struct %s %s;\n", cname, cname)
		e.fwdDeclTys[cname] = true
	}
	fmt.Fprintf(&e.typeDecls, "struct %s {\n", cname)
}

func (e *emitter) deferPointee(t *mir.Type) {
	if t == nil {
		return
	}
	if t.Kind != mir.TyStruct && t.Kind != mir.TyEnum {
		cname := e.cType(t)
		if !e.emittedTys[cname] && !e.fwdDeclTys[cname] {
			fmt.Fprintf(&e.typeDecls, "typedef struct %s %s;\n", cname, cname)
			e.fwdDeclTys[cname] = true
		}
	}
	e.deferredTys = append(e.deferredTys, t)
}

func (e *emitter) ensureType(t *mir.Type) {
	if t == nil {
		return
	}
	switch t.Kind {
	case mir.TyRef, mir.TyPtr, mir.TyBox:
		if t.Elem != nil {
			if len(e.visiting) > 0 && e.needsStructTag(t.Elem) {
				e.deferPointee(t.Elem)
			} else if t.Elem.Kind != mir.TyStruct && t.Elem.Kind != mir.TyEnum {
				e.ensureType(t.Elem)
			}
		}
		return
	case mir.TyStruct:
		key := t.Name
		if e.emittedTys[key] || e.visiting[key] {
			return
		}
		e.visiting[key] = true
		st := e.structByKey[key]
		if st != nil {
			for _, f := range st.Fields {
				e.ensureType(f.Type)
			}
			kw := "struct"
			if st.IsUnion {
				kw = "union"
			}
			if st.Pack > 0 {
				fmt.Fprintf(&e.typeDecls, "#pragma pack(push, %d)\n", st.Pack)
			}
			if st.Align > 0 {
				// #[repr(align(N))]: the struct's alignment, and its size a multiple of it.
				fmt.Fprintf(&e.typeDecls, "%s __attribute__((aligned(%d))) %s {\n", kw, st.Align, st.Name)
			} else {
				fmt.Fprintf(&e.typeDecls, "%s %s {\n", kw, st.Name)
			}
			// A fieldless struct (PhantomData, unit structs) is zero-sized,
			// as in Rust: GNU C gives an empty struct size 0, so layouts that
			// embed one (generic_array's nested arrays) stay byte-exact.
			for _, f := range st.Fields {
				fmt.Fprintf(&e.typeDecls, "    %s f_%s;\n", e.cType(f.Type), f.Name)
			}
			e.typeDecls.WriteString("};\n")
			if st.Pack > 0 {
				e.typeDecls.WriteString("#pragma pack(pop)\n")
			}
		}
		e.emittedTys[key] = true
		delete(e.visiting, key)
		return
	case mir.TyEnum:
		key := t.Name
		if e.emittedTys[key] || e.visiting[key] {
			return
		}
		e.visiting[key] = true
		en := e.enumByKey[key]
		if en != nil {
			for _, v := range en.Variants {
				for _, f := range v.Fields {
					e.ensureType(f.Type)
				}
			}
			fmt.Fprintf(&e.typeDecls, "struct %s {\n", en.Name)
			tagC := "int64_t"
			if en.ReprInt != nil {
				tagC = e.cType(en.ReprInt)
			}
			fmt.Fprintf(&e.typeDecls, "    %s tag;\n", tagC)
			hasPayload := false
			for _, v := range en.Variants {
				if len(v.Fields) > 0 {
					hasPayload = true
					break
				}
			}
			if hasPayload {
				e.typeDecls.WriteString("    union {\n")
				for vi, v := range en.Variants {
					if len(v.Fields) == 0 {
						continue
					}
					fmt.Fprintf(&e.typeDecls, "        struct { ")
					for _, f := range v.Fields {
						fmt.Fprintf(&e.typeDecls, "%s f_%s; ", e.cType(f.Type), f.Name)
					}
					fmt.Fprintf(&e.typeDecls, "} v%d;\n", vi)
				}
				e.typeDecls.WriteString("    } u;\n")
			}
			e.typeDecls.WriteString("};\n")
		}
		e.emittedTys[key] = true
		delete(e.visiting, key)
		return
	case mir.TySlice:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		if t.Elem != nil {
			if len(e.visiting) > 0 && e.needsStructTag(t.Elem) {
				e.deferPointee(t.Elem)
			} else if len(e.visiting) == 0 || (t.Elem.Kind != mir.TyStruct && t.Elem.Kind != mir.TyEnum) {
				e.ensureType(t.Elem)
			}
		}
		e.emitStructOpen(cname)
		fmt.Fprintf(&e.typeDecls, "    %s *ptr; size_t len;\n};\n", e.cType(t.Elem))
		e.emittedTys[cname] = true
		return
	case mir.TyArray:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		// `[T; 0]` is zero-sized (GNU C zero-length array).
		e.emitStructOpen(cname)
		fmt.Fprintf(&e.typeDecls, "    %s data[%d];\n};\n", e.cType(t.Elem), max(t.Len, 0))
		e.emittedTys[cname] = true
		return
	case mir.TyTuple:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		for _, el := range t.Elems {
			e.ensureType(el)
		}
		e.emitStructOpen(cname)
		if len(t.Elems) == 0 {
			e.typeDecls.WriteString("    uint8_t _zst;\n")
		} else {
			for i, el := range t.Elems {
				fmt.Fprintf(&e.typeDecls, "    %s f%d;\n", e.cType(el), i)
			}
		}
		e.typeDecls.WriteString("};\n")
		e.emittedTys[cname] = true
		return
	case mir.TyVec:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		if t.Elem != nil {
			if len(e.visiting) > 0 && e.needsStructTag(t.Elem) {
				e.deferPointee(t.Elem)
			} else if len(e.visiting) == 0 || (t.Elem.Kind != mir.TyStruct && t.Elem.Kind != mir.TyEnum) {
				e.ensureType(t.Elem)
			}
		}
		elemC := e.cType(t.Elem)
		e.emitStructOpen(cname)
		fmt.Fprintf(&e.typeDecls, "    %s *ptr; size_t len; size_t cap;\n};\n", elemC)
		e.emittedTys[cname] = true
		e.emitVecHelpers(t, cname, elemC)
		return
	case mir.TyOption:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		e.emitStructOpen(cname)
		fmt.Fprintf(&e.typeDecls, "    bool is_some; %s val;\n};\n", e.cType(t.Elem))
		e.emittedTys[cname] = true
		return
	case mir.TyResult:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Ok)
		e.ensureType(t.Err)
		e.emitStructOpen(cname)
		fmt.Fprintf(&e.typeDecls, "    bool is_ok; union { %s ok; %s err; } u;\n};\n", e.cType(t.Ok), e.cType(t.Err))
		e.emittedTys[cname] = true
		return
	case mir.TyBufReader:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		fmt.Fprintf(&e.typeDecls, "typedef struct { %s inner; } %s;\n", e.cType(t.Elem), cname)
		e.emittedTys[cname] = true
		return
	case mir.TyRange:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		fmt.Fprintf(&e.typeDecls, "typedef struct { %s start; %s end; } %s;\n", e.cType(t.Elem), e.cType(t.Elem), cname)
		e.emittedTys[cname] = true
		return
	case mir.TyHashMap:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		if t.Key != nil && (len(e.visiting) == 0 || (t.Key.Kind != mir.TyStruct && t.Key.Kind != mir.TyEnum)) {
			e.ensureType(t.Key)
		}
		if t.Val != nil && (len(e.visiting) == 0 || (t.Val.Kind != mir.TyStruct && t.Val.Kind != mir.TyEnum)) {
			e.ensureType(t.Val)
		}
		kC, vC := e.cType(t.Key), e.cType(t.Val)
		fmt.Fprintf(&e.typeDecls, "typedef struct %s_kv %s_kv;\n", cname, cname)
		fmt.Fprintf(&e.typeDecls, "typedef struct { %s_kv *ptr; size_t len; size_t cap; size_t *buckets; size_t bcap; } %s;\n", cname, cname)
		fmt.Fprintf(&e.rcDecls, "struct %s_kv { %s key; %s val; };\n", cname, kC, vC)
		e.emittedTys[cname] = true
		e.emitHashMapHelpers(t, cname, kC, vC)
		return
	case mir.TyHashSet:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		if t.Elem != nil && (len(e.visiting) == 0 || (t.Elem.Kind != mir.TyStruct && t.Elem.Kind != mir.TyEnum)) {
			e.ensureType(t.Elem)
		}
		elemC := e.cType(t.Elem)
		fmt.Fprintf(&e.typeDecls, "typedef struct { %s *ptr; size_t len; size_t cap; size_t *buckets; size_t bcap; } %s;\n", elemC, cname)
		e.emittedTys[cname] = true
		e.emitHashSetHelpers(t, cname, elemC)
		return
	case mir.TyRc:
		boxName := "gr_t_" + t.Mangle()
		if e.emittedTys[boxName] {
			return
		}
		// Forward-declare Rc box in typeDecls and emit body in rcDecls AFTER all structs so
		// self-referential `struct Value { children: Vec<Rc<Value>> }` always compiles cleanly!
		fmt.Fprintf(&e.typeDecls, "typedef struct %s %s;\n", boxName, boxName)
		e.emittedTys[boxName] = true
		if t.Elem != nil {
			if len(e.visiting) > 0 && e.needsStructTag(t.Elem) {
				e.deferPointee(t.Elem)
			} else if len(e.visiting) == 0 || (t.Elem.Kind != mir.TyStruct && t.Elem.Kind != mir.TyEnum) {
				e.ensureType(t.Elem)
			}
		}
		elemC := e.cType(t.Elem)
		fmt.Fprintf(&e.rcDecls, "struct %s { size_t strong; size_t weak; %s val; };\n", boxName, elemC)
		return
	case mir.TyWeak:
		e.ensureType(&mir.Type{Kind: mir.TyRc, Elem: t.Elem})
		return
	case mir.TyRefCell, mir.TyCell, mir.TyUnsafeCell:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		e.emitStructOpen(cname)
		if t.Kind == mir.TyRefCell {
			fmt.Fprintf(&e.typeDecls, "    ssize_t flag; %s val;\n};\n", e.cType(t.Elem))
		} else {
			fmt.Fprintf(&e.typeDecls, "    %s val;\n};\n", e.cType(t.Elem))
		}
		e.emittedTys[cname] = true
		return
	case mir.TyMutex:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		fmt.Fprintf(&e.typeDecls, "typedef struct { gr_mu mu; %s val; } %s;\n", e.cType(t.Elem), cname)
		e.emittedTys[cname] = true
		return
	case mir.TyMutexGuard:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		fmt.Fprintf(&e.typeDecls, "typedef struct { gr_mu *mu; %s *val; } %s;\n", e.cType(t.Elem), cname)
		e.emittedTys[cname] = true
		return
	case mir.TyRwLock:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		fmt.Fprintf(&e.typeDecls, "typedef struct { pthread_rwlock_t rw; %s val; } %s;\n", e.cType(t.Elem), cname)
		e.emittedTys[cname] = true
		return
	case mir.TyRwGuard:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		fmt.Fprintf(&e.typeDecls, "typedef struct { pthread_rwlock_t *rw; %s *val; } %s;\n", e.cType(t.Elem), cname)
		e.emittedTys[cname] = true
		return
	case mir.TyAtomic:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		fmt.Fprintf(&e.typeDecls, "typedef struct { %s val; } %s;\n", e.cType(t.Elem), cname)
		e.emittedTys[cname] = true
		return
	case mir.TyJoinHandle:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		elemC := e.cType(t.Elem)
		if t.Elem == nil || t.Elem.Kind == mir.TyUnit {
			elemC = "gr_unit"
		}
		fmt.Fprintf(&e.typeDecls, "typedef struct { pthread_t tid; %s *result; gr_thr_st *st; } %s;\n", elemC, cname)
		e.emittedTys[cname] = true
		return
	case mir.TySender, mir.TyReceiver:
		chanName := "gr_t_chan_" + t.Elem.Mangle()
		if e.emittedTys[chanName] {
			return
		}
		e.ensureType(t.Elem)
		elemC := e.cType(t.Elem)
		fmt.Fprintf(&e.typeDecls, "typedef struct { pthread_mutex_t mu; pthread_cond_t cv; %s *buf; size_t head; size_t len; size_t cap; size_t senders; } %s;\n", elemC, chanName)
		e.emittedTys[chanName] = true
		return
	case mir.TyOutput:
		cname := "gr_cmd_output"
		if e.emittedTys[cname] {
			return
		}
		vu8 := &mir.Type{Kind: mir.TyVec, Elem: mir.U8Ty}
		e.ensureType(vu8)
		e.emitStructOpen(cname)
		fmt.Fprintf(&e.typeDecls, "    gr_exitstatus f_status; %s f_stdout; %s f_stderr;\n};\n", e.cType(vu8), e.cType(vu8))
		e.emittedTys[cname] = true
		return
	case mir.TyFnPtr:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		for _, el := range t.Elems {
			if el != nil && (len(e.visiting) == 0 || (el.Kind != mir.TyStruct && el.Kind != mir.TyEnum)) {
				e.ensureType(el)
			}
		}
		if t.Ret != nil && (len(e.visiting) == 0 || (t.Ret.Kind != mir.TyStruct && t.Ret.Kind != mir.TyEnum)) {
			e.ensureType(t.Ret)
		}
		retC := e.cType(t.Ret)
		if t.Ret == nil || t.Ret.Kind == mir.TyUnit {
			retC = "void"
		}
		var ps []string
		for _, el := range t.Elems {
			ps = append(ps, e.cType(el))
		}
		if len(ps) == 0 {
			ps = []string{"void"}
		}
		fmt.Fprintf(&e.typeDecls, "typedef %s (*%s)(%s);\n", retC, cname, strings.Join(ps, ", "))
		e.emittedTys[cname] = true
		return
	}
}

func (e *emitter) emitVecHelpers(vt *mir.Type, cname, elemC string) {
	if e.emittedHelp[cname] {
		return
	}
	e.emittedHelp[cname] = true
	// RawVec's amortized growth: max(2 * cap, needed, MIN_NON_ZERO_CAP),
	// the minimum being 8 for 1-byte elements, 4 up to 1 KiB, else 1.
	fmt.Fprintf(&e.helperDecls, `static inline void %s_grow(%s *v, size_t need) {
    if (need <= v->cap) return;
    size_t nc = v->cap * 2;
    if (nc < need) nc = need;
    size_t mn = sizeof(%s) == 1 ? 8 : (sizeof(%s) <= 1024 ? 4 : 1);
    if (nc < mn) nc = mn;
    v->ptr = (%s *)gr_realloc_al(v->ptr, v->cap * sizeof(%s), nc * sizeof(%s), _Alignof(%s));
    if (!v->ptr) gr_panic("oom");
    v->cap = nc;
}
`, cname, cname, elemC, elemC, elemC, elemC, elemC, elemC)
	fmt.Fprintf(&e.helperDecls, `static inline %s %s_new(void) { %s v = { NULL, 0, 0 }; return v; }
static inline %s %s_with_cap(size_t c) {
    %s v = { NULL, 0, c };
    if (c > 0) { v.ptr = (%s *)gr_alloc_al(c * sizeof(%s), _Alignof(%s)); if (!v.ptr) gr_panic("oom"); }
    return v;
}
static inline void %s_push(%s *v, %s val) {
    %s_grow(v, v->len + 1);
    v->ptr[v->len++] = val;
}
static inline %s %s_from_elem(%s val, size_t n) {
    %s v = %s_with_cap(n);
    for (size_t i = 0; i < n; i++) v.ptr[i] = val;
    v.len = n;
    return v;
}
static inline %s %s_clone(const %s *v) {
    %s r = %s_with_cap(v->len);
    if (v->len > 0) memcpy(r.ptr, v->ptr, v->len * sizeof(%s));
    r.len = v->len;
    return r;
}
static inline %s %s_remove(%s *v, size_t idx) {
    if (idx >= v->len) gr_panic("index out of bounds");
    %s val = v->ptr[idx];
    if (idx + 1 < v->len) memmove(&v->ptr[idx], &v->ptr[idx + 1], (v->len - idx - 1) * sizeof(%s));
    v->len--;
    return val;
}
`, cname, cname, cname,
		cname, cname, cname, elemC, elemC, elemC,
		cname, cname, elemC, cname,
		cname, cname, elemC, cname, cname,
		cname, cname, cname, cname, cname, elemC,
		elemC, cname, cname, elemC, elemC)
}

func (e *emitter) fnSignature(fn *mir.Function) string {
	retC := e.cType(fn.RetType)
	if fn.RetType == nil || fn.RetType.Kind == mir.TyUnit || fn.RetType.Kind == mir.TyNever {
		retC = "void"
	}
	qual := "static "
	if fn.ExportC {
		qual = ""
	}
	var ps []string
	for _, pid := range fn.Params {
		loc := fn.Locals[pid]
		ps = append(ps, fmt.Sprintf("%s _%d", e.cType(loc.Type), loc.ID))
	}
	if len(ps) == 0 {
		ps = []string{"void"}
	}
	return fmt.Sprintf("%s%s %s(%s)", qual, retC, fn.Name, strings.Join(ps, ", "))
}

func (e *emitter) emitFunction(out *strings.Builder, fn *mir.Function) error {
	if fn.Memo {
		// The body computes the value; fn itself returns it from a cache.
		body := *fn
		body.Memo = false
		body.Name = fn.Name + "__compute"
		if err := e.emitFunction(out, &body); err != nil {
			return err
		}
		retC := e.cType(fn.RetType)
		out.WriteString(e.fnSignature(fn))
		fmt.Fprintf(out, " {\n    static bool done = false;\n    static %s val;\n    if (!done) { val = %s(); done = true; }\n    return val;\n}\n", retC, body.Name)
		return nil
	}
	out.WriteString(e.fnSignature(fn))
	out.WriteString(" {\n")
	paramSet := map[mir.LocalID]bool{}
	for _, pid := range fn.Params {
		paramSet[pid] = true
	}
	// Declare locals (zero-initialized cleanly).
	for _, loc := range fn.Locals {
		if paramSet[loc.ID] {
			continue
		}
		if loc.ID == 0 && (loc.Type == nil || loc.Type.Kind == mir.TyUnit || loc.Type.Kind == mir.TyNever) {
			continue
		}
		if loc.Type != nil && (loc.Type.IsNumeric() || loc.Type.Kind == mir.TyBool || loc.Type.Kind == mir.TyChar || loc.Type.Kind == mir.TyPtr || loc.Type.Kind == mir.TyRef || loc.Type.Kind == mir.TyBox || loc.Type.Kind == mir.TyRc || loc.Type.Kind == mir.TyFnPtr || loc.Type.Kind == mir.TyUnit) {
			fmt.Fprintf(out, "    %s _%d = 0;\n", e.cType(loc.Type), loc.ID)
		} else {
			fmt.Fprintf(out, "    %s _%d; memset(&_%d, 0, sizeof(_%d));\n", e.cType(loc.Type), loc.ID, loc.ID, loc.ID)
		}
	}
	for _, bb := range fn.Blocks {
		fmt.Fprintf(out, "bb%d:\n", bb.ID)
		for _, st := range bb.Stmts {
			if err := e.emitStmt(out, fn, st); err != nil {
				return err
			}
		}
		if err := e.emitTerm(out, fn, bb.Term); err != nil {
			return err
		}
	}
	out.WriteString("}\n")
	return nil
}

func (e *emitter) emitPlace(fn *mir.Function, p mir.Place) string {
	s := fmt.Sprintf("_%d", p.Local)
	curTy := fn.Locals[p.Local].Type
	for _, pr := range p.Projs {
		switch pr.Kind {
		case mir.ProjDeref:
			if curTy != nil && curTy.Kind == mir.TyRc {
				s = fmt.Sprintf("((%s)->val)", s)
				curTy = curTy.Elem
			} else if curTy != nil && (curTy.Kind == mir.TyMutexGuard || curTy.Kind == mir.TyRwGuard) {
				s = fmt.Sprintf("(*((%s).val))", s)
				curTy = curTy.Elem
			} else {
				s = fmt.Sprintf("(*(%s))", s)
				if curTy != nil && (curTy.Kind == mir.TyRef || curTy.Kind == mir.TyPtr || curTy.Kind == mir.TyBox) {
					curTy = curTy.Elem
				}
			}
		case mir.ProjDowncast:
			s = fmt.Sprintf("(%s).u.v%d", s, pr.VariantIdx)
		case mir.ProjField:
			switch {
			case curTy != nil && curTy.Kind == mir.TyTuple:
				s = fmt.Sprintf("(%s).f%d", s, pr.FieldIdx)
			case curTy != nil && curTy.Kind == mir.TyOption:
				s = fmt.Sprintf("(%s).val", s)
			case curTy != nil && curTy.Kind == mir.TyResult:
				s = fmt.Sprintf("(%s).u.%s", s, pr.FieldName)
			default:
				s = fmt.Sprintf("(%s).f_%s", s, pr.FieldName)
			}
			curTy = pr.Type
		case mir.ProjIndex:
			switch {
			case curTy != nil && curTy.Kind == mir.TyArray:
				s = fmt.Sprintf("(%s).data[gr_idx_chk((size_t)_%d, %d)]", s, pr.IndexLocal, curTy.Len)
			case curTy != nil && (curTy.Kind == mir.TyVec || curTy.Kind == mir.TySlice):
				s = fmt.Sprintf("(%s).ptr[gr_idx_chk((size_t)_%d, (%s).len)]", s, pr.IndexLocal, s)
			case curTy != nil && curTy.Kind == mir.TyHashSet:
				s = fmt.Sprintf("(%s).ptr[_%d]", s, pr.IndexLocal)
			case curTy != nil && (curTy.Kind == mir.TyStr || curTy.Kind == mir.TyString):
				s = fmt.Sprintf("((const uint8_t *)(%s).ptr)[_%d]", s, pr.IndexLocal)
			default:
				s = fmt.Sprintf("(%s)[_%d]", s, pr.IndexLocal)
			}
			curTy = pr.Type
		}
	}
	return s
}

func (e *emitter) emitConst(c mir.ConstVal) string {
	switch c.Kind {
	case mir.ConstUnit:
		return "0"
	case mir.ConstBool:
		if c.Bool {
			return "true"
		}
		return "false"
	case mir.ConstChar:
		return fmt.Sprintf("((uint32_t)%d)", c.Char)
	case mir.ConstInt:
		if c.Hi != 0 {
			return fmt.Sprintf("((%s)(((unsigned __int128)0x%xULL << 64) | 0x%xULL))", e.cType(c.Type), c.Hi, uint64(c.Int))
		}
		if c.Type != nil && c.Type.Kind == mir.TyI64 {
			if c.Int == math.MinInt64 {
				return "(-9223372036854775807LL - 1)"
			}
			return fmt.Sprintf("%dLL", c.Int)
		}
		return fmt.Sprintf("((%s)%dLL)", e.cType(c.Type), c.Int)
	case mir.ConstUint:
		if c.Hi != 0 {
			return fmt.Sprintf("((%s)(((unsigned __int128)0x%xULL << 64) | 0x%xULL))", e.cType(c.Type), c.Hi, c.Uint)
		}
		return fmt.Sprintf("((%s)%dULL)", e.cType(c.Type), c.Uint)
	case mir.ConstFloat:
		if math.IsNaN(c.Float) {
			return "NAN"
		}
		if math.IsInf(c.Float, 1) {
			return "INFINITY"
		}
		if math.IsInf(c.Float, -1) {
			return "(-INFINITY)"
		}
		lit := strconv.FormatFloat(c.Float, 'g', 17, 64)
		if !strings.ContainsAny(lit, ".eE") {
			lit += ".0"
		}
		if c.Type != nil && c.Type.Kind == mir.TyF32 {
			return lit + "f"
		}
		return lit
	case mir.ConstStr:
		return fmt.Sprintf("gr_str_lit(%s, %d)", cQuote(c.Str), len(c.Str))
	case mir.ConstFnPtr:
		return c.Fn
	}
	return "0"
}

func cQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case 0:
			b.WriteString(`\000`)
		default:
			if c >= 0x20 && c < 0x7f {
				b.WriteByte(c)
			} else {
				fmt.Fprintf(&b, `\x%02x""`, c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func (e *emitter) emitOp(fn *mir.Function, o mir.Operand) string {
	if o.Kind == mir.OpConst {
		return e.emitConst(o.Const)
	}
	return e.emitPlace(fn, o.Place)
}

func (e *emitter) emitStmt(out *strings.Builder, fn *mir.Function, st mir.Stmt) error {
	switch st.Kind {
	case mir.StmtNop, mir.StmtDrop:
		return nil
	case mir.StmtEval:
		return e.emitIntrinsic(out, fn, nil, st.Rvalue)
	case mir.StmtAssign:
		if st.Place.Type != nil && (st.Place.Type.Kind == mir.TyUnit || st.Place.Type.Kind == mir.TyNever) && st.Rvalue.Kind != mir.RvIntrinsic {
			return nil
		}
		dst := e.emitPlace(fn, st.Place)
		rv := st.Rvalue
		switch rv.Kind {
		case mir.RvUse:
			fmt.Fprintf(out, "    %s = %s;\n", dst, e.emitOp(fn, rv.Left))
		case mir.RvUnary:
			op := rv.Op
			if op == "!" && rv.Left.Type() != nil && rv.Left.Type().IsInt() {
				op = "~"
			}
			fmt.Fprintf(out, "    %s = (%s)(%s(%s));\n", dst, e.cType(rv.Type), op, e.emitOp(fn, rv.Left))
		case mir.RvBinary:
			lt, rt := rv.Left.Type(), rv.Right.Type()
			ls, rs := e.emitOp(fn, rv.Left), e.emitOp(fn, rv.Right)
			if (lt != nil && (lt.Kind == mir.TyStr || lt.Kind == mir.TyString)) && (rv.Op == "==" || rv.Op == "!=") {
				if lt.Kind == mir.TyString {
					ls = fmt.Sprintf("gr_string_as_str(%s)", ls)
				}
				if rt != nil && rt.Kind == mir.TyString {
					rs = fmt.Sprintf("gr_string_as_str(%s)", rs)
				}
				if rv.Op == "==" {
					fmt.Fprintf(out, "    %s = gr_str_eq(%s, %s);\n", dst, ls, rs)
				} else {
					fmt.Fprintf(out, "    %s = !gr_str_eq(%s, %s);\n", dst, ls, rs)
				}
			} else if (rv.Op == "==" || rv.Op == "!=") && e.needsStructuralEq(lt, rt) {
				eqExpr := e.emitStructuralEqExpr(lt, rt, ls, rs)
				if rv.Op == "==" {
					fmt.Fprintf(out, "    %s = %s;\n", dst, eqExpr)
				} else {
					fmt.Fprintf(out, "    %s = !(%s);\n", dst, eqExpr)
				}
			} else if lt != nil && (lt.Kind == mir.TyStr || lt.Kind == mir.TyString) && (rv.Op == "<" || rv.Op == "<=" || rv.Op == ">" || rv.Op == ">=") {
				if lt.Kind == mir.TyString {
					ls = fmt.Sprintf("gr_string_as_str(%s)", ls)
				}
				if rt != nil && rt.Kind == mir.TyString {
					rs = fmt.Sprintf("gr_string_as_str(%s)", rs)
				}
				fmt.Fprintf(out, "    %s = (gr_str_cmp(%s, %s) %s 0);\n", dst, ls, rs, rv.Op)
			} else if (rv.Op == "<" || rv.Op == "<=" || rv.Op == ">" || rv.Op == ">=") && needsStructuralCmp(lt) {
				c := e.nextTmp()
				fmt.Fprintf(out, "    { int %s = %s; %s = %s; }\n", c, e.emitStructuralCmpExpr(lt, ls, rs), dst, cmpRel(c, rv.Op))
			} else if rv.Op == "%" && lt != nil && lt.IsFloat() {
				fnm := "fmod"
				if lt.Kind == mir.TyF32 {
					fnm = "fmodf"
				}
				fmt.Fprintf(out, "    %s = %s(%s, %s);\n", dst, fnm, ls, rs)
			} else if e.debugOverflow && lt != nil && lt.IsInt() && (rv.Op == "+" || rv.Op == "-" || rv.Op == "*" || rv.Op == "/" || rv.Op == "%" || rv.Op == "<<" || rv.Op == ">>") {
				e.emitCheckedIntBinop(out, dst, rv.Op, lt, ls, rs)
			} else {
				fmt.Fprintf(out, "    %s = (%s)((%s) %s (%s));\n", dst, e.cType(rv.Type), ls, rv.Op, rs)
			}
		case mir.RvCast:
			lt := rv.Left.Type()
			ls := e.emitOp(fn, rv.Left)
			if lt != nil && lt.Kind == mir.TyEnum && rv.CastTy != nil && rv.CastTy.IsInt() {
				fmt.Fprintf(out, "    %s = (%s)((%s).tag);\n", dst, e.cType(rv.CastTy), ls)
			} else if lt != nil && (lt.Kind == mir.TySlice || lt.Kind == mir.TyStr) && rv.CastTy != nil && (rv.CastTy.Kind == mir.TySlice || rv.CastTy.Kind == mir.TyStr) {
				tv := e.nextTmp()
				ptrC := "const char *"
				if rv.CastTy.Kind == mir.TySlice {
					ptrC = e.cType(rv.CastTy.Elem) + " *"
				}
				fmt.Fprintf(out, "    { %s %s = %s; (%s).ptr = (%s)((%s).ptr); (%s).len = (%s).len; }\n",
					e.cType(lt), tv, ls, dst, ptrC, tv, dst, tv)
			} else if lt != nil && (lt.Kind == mir.TySlice || lt.Kind == mir.TyStr) && rv.CastTy != nil && (rv.CastTy.Kind == mir.TyPtr || rv.CastTy.IsInt()) {
				fmt.Fprintf(out, "    %s = (%s)((%s).ptr);\n", dst, e.cType(rv.CastTy), ls)
			} else if lt != nil && lt.Kind == mir.TyDynTrait && rv.CastTy != nil && (rv.CastTy.Kind == mir.TyPtr || rv.CastTy.IsInt()) {
				// `r as *mut dyn T as *mut u8` / `as usize`: the data address.
				fmt.Fprintf(out, "    %s = (%s)((%s).data);\n", dst, e.cType(rv.CastTy), ls)
			} else if lt != nil && lt.IsFloat() && rv.CastTy != nil && rv.CastTy.IsInt() {
				// `f as int` saturates, with NaN as 0.
				in := e.intInfo(rv.CastTy)
				if in.signed {
					fmt.Fprintf(out, "    { double _f = (double)(%s); %s = _f != _f ? 0 : _f >= 0x1p%d ? %s : _f <= -0x1p%d ? %s : (%s)_f; }\n", ls, dst, in.bits-1, in.max, in.bits-1, in.min, in.ct)
				} else {
					fmt.Fprintf(out, "    { double _f = (double)(%s); %s = _f != _f ? 0 : _f >= 0x1p%d ? %s : _f <= 0 ? 0 : (%s)_f; }\n", ls, dst, in.bits, in.max, in.ct)
				}
			} else {
				fmt.Fprintf(out, "    %s = (%s)(%s);\n", dst, e.cType(rv.CastTy), ls)
			}
		case mir.RvRef, mir.RvAddrOf:
			fmt.Fprintf(out, "    %s = &(%s);\n", dst, e.emitPlace(fn, rv.Place))
		case mir.RvLen:
			ps := e.emitPlace(fn, rv.Place)
			pt := rv.Place.Type
			switch {
			case pt != nil && pt.Kind == mir.TyArray:
				fmt.Fprintf(out, "    %s = %d;\n", dst, pt.Len)
			case pt != nil && (pt.Kind == mir.TyVec || pt.Kind == mir.TySlice || pt.Kind == mir.TyStr || pt.Kind == mir.TyString || pt.Kind == mir.TyHashMap || pt.Kind == mir.TyHashSet):
				fmt.Fprintf(out, "    %s = (%s).len;\n", dst, ps)
			default:
				fmt.Fprintf(out, "    %s = 0;\n", dst)
			}
		case mir.RvDiscriminant:
			ps := e.emitPlace(fn, rv.Place)
			pt := rv.Place.Type
			switch {
			case pt != nil && pt.Kind == mir.TyOption:
				fmt.Fprintf(out, "    %s = (%s).is_some ? 1 : 0;\n", dst, ps)
			case pt != nil && pt.Kind == mir.TyResult:
				fmt.Fprintf(out, "    %s = (%s).is_ok ? 1 : 0;\n", dst, ps)
			default:
				fmt.Fprintf(out, "    %s = (int32_t)(%s).tag;\n", dst, ps)
			}
		case mir.RvRepeat:
			v := e.emitOp(fn, rv.Left)
			it := e.nextTmp()
			fmt.Fprintf(out, "    for (size_t %s = 0; %s < %d; %s++) (%s).data[%s] = %s;\n", it, it, rv.RepeatLen, it, dst, it, v)
		case mir.RvSlice:
			ps := e.emitPlace(fn, rv.Place)
			pt := rv.Place.Type
			loS := "0"
			if rv.HasLo {
				loS = e.emitOp(fn, rv.Left)
			}
			hiS := fmt.Sprintf("(%s).len", ps)
			if pt != nil && pt.Kind == mir.TyArray {
				hiS = fmt.Sprintf("%d", pt.Len)
			}
			if rv.HasHi {
				hiS = e.emitOp(fn, rv.Right)
				if rv.Inclusive {
					hiS = fmt.Sprintf("((%s) + 1)", hiS)
				}
			}
			ptrExpr := fmt.Sprintf("(%s).ptr", ps)
			if pt != nil && pt.Kind == mir.TyArray {
				ptrExpr = fmt.Sprintf("(%s).data", ps)
			}
			tlo, thi := e.nextTmp(), e.nextTmp()
			chk := fmt.Sprintf("gr_slice_check(%s, %s, (size_t)(%s).len)", tlo, thi, ps)
			if pt != nil && pt.Kind == mir.TyArray {
				chk = fmt.Sprintf("gr_slice_check(%s, %s, %d)", tlo, thi, pt.Len)
			} else if pt != nil && (pt.Kind == mir.TyStr || pt.Kind == mir.TyString) {
				chk = fmt.Sprintf("gr_str_slice_check((%s).ptr, %s, %s, (size_t)(%s).len)", ps, tlo, thi, ps)
			}
			fmt.Fprintf(out, "    { size_t %s = (size_t)(%s), %s = (size_t)(%s); %s; (%s).ptr = %s + %s; (%s).len = %s - %s; }\n",
				tlo, loS, thi, hiS, chk, dst, ptrExpr, tlo, dst, thi, tlo)
		case mir.RvAggregate:
			switch rv.AggKind {
			case mir.AggTuple:
				for i, el := range rv.Elems {
					fmt.Fprintf(out, "    (%s).f%d = %s;\n", dst, i, e.emitOp(fn, el))
				}
			case mir.AggArray:
				for i, el := range rv.Elems {
					fmt.Fprintf(out, "    (%s).data[%d] = %s;\n", dst, i, e.emitOp(fn, el))
				}
			case mir.AggStruct:
				stDef := e.structByKey[rv.AggName]
				if stDef != nil {
					if stDef.IsUnion {
						if rv.VariantIdx >= 0 && rv.VariantIdx < len(stDef.Fields) && len(rv.Elems) > 0 {
							fmt.Fprintf(out, "    memset(&(%s), 0, sizeof(%s));\n", dst, dst)
							fmt.Fprintf(out, "    (%s).f_%s = %s;\n", dst, stDef.Fields[rv.VariantIdx].Name, e.emitOp(fn, rv.Elems[0]))
						}
					} else {
						for i, el := range rv.Elems {
							if i < len(stDef.Fields) {
								fmt.Fprintf(out, "    (%s).f_%s = %s;\n", dst, stDef.Fields[i].Name, e.emitOp(fn, el))
							}
						}
					}
				}
			case mir.AggEnum:
				enDef := e.enumByKey[rv.AggName]
				if enDef != nil && rv.VariantIdx < len(enDef.Variants) {
					v := enDef.Variants[rv.VariantIdx]
					fmt.Fprintf(out, "    (%s).tag = %d;\n", dst, v.Disc)
					for i, el := range rv.Elems {
						if i < len(v.Fields) {
							fmt.Fprintf(out, "    (%s).u.v%d.f_%s = %s;\n", dst, rv.VariantIdx, v.Fields[i].Name, e.emitOp(fn, el))
						}
					}
				}
			}
		case mir.RvIntrinsic:
			return e.emitIntrinsic(out, fn, &st.Place, rv)
		}
	}
	return nil
}

func (e *emitter) emitIntrinsic(out *strings.Builder, fn *mir.Function, dest *mir.Place, rv mir.Rvalue) error {
	dst := ""
	if dest != nil {
		dst = e.emitPlace(fn, *dest)
	}
	if e.emitCallerLocIntrinsic(out, fn, rv, dst) {
		return nil
	}
	if ok, err := e.emitHashedIntrinsic(out, fn, rv, dst); ok {
		return err
	}
	switch rv.Intrinsic {
	case "print_str":
		a := rv.Elems[0]
		if a.Type() != nil && a.Type().Kind == mir.TyString {
			fmt.Fprintf(out, "    gr_print_string(%s);\n", e.emitOp(fn, a))
		} else {
			fmt.Fprintf(out, "    gr_print_str(%s);\n", e.emitOp(fn, a))
		}
	case "stdio_new":
		fmt.Fprintf(out, "    %s = 0;\n", dst)
	case "stdio_write", "stdio_flush":
		stream := "stdout"
		if t := rv.Elems[0].Type(); t != nil && t.Kind == mir.TyStderr {
			stream = "stderr"
		}
		if rv.Intrinsic == "stdio_flush" {
			fmt.Fprintf(out, "    fflush(%s);\n", stream)
		} else {
			b := e.emitOp(fn, rv.Elems[1])
			fmt.Fprintf(out, "    if ((%s).len > 0) fwrite((%s).ptr, 1, (%s).len, %s);\n", b, b, b, stream)
		}
	case "eprint_str":
		a := rv.Elems[0]
		if a.Type() != nil && a.Type().Kind == mir.TyString {
			fmt.Fprintf(out, "    gr_eprint_string(%s);\n", e.emitOp(fn, a))
		} else {
			fmt.Fprintf(out, "    gr_eprint_str(%s);\n", e.emitOp(fn, a))
		}
	case "std_error_display":
		self := fmt.Sprintf("(*(%s))", e.emitOp(fn, rv.Elems[0]))
		fmt.Fprintf(out, "    gr_string_push_str((%s).buf, %s);\n", e.emitOp(fn, rv.Elems[1]), stdErrorDisplay(rv.Elems[0].Type().Elem, self))
	case "fmt_alternate":
		fmt.Fprintf(out, "    %s = (%s).alt != 0;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "fmt_width", "fmt_precision":
		f := e.emitOp(fn, rv.Elems[0])
		if rv.Intrinsic == "fmt_width" {
			fmt.Fprintf(out, "    { (%s).is_some = (%s).sp.has_width != 0; (%s).val = (size_t)(%s).sp.width; }\n", dst, f, dst, f)
		} else {
			fmt.Fprintf(out, "    { (%s).is_some = (%s).sp.has_prec != 0; (%s).val = (size_t)(%s).sp.prec; }\n", dst, f, dst, f)
		}
	case "fmt_fill":
		fmt.Fprintf(out, "    %s = gr_fmt_fill(&(%s));\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "fmt_align":
		f := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (%s).sp.align == '<' ? 1 : (%s).sp.align == '>' ? 2 : (%s).sp.align == '^' ? 3 : 0;\n", dst, f, f, f)
	case "fmt_sign_plus":
		fmt.Fprintf(out, "    %s = (%s).sp.plus != 0;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "fmt_sign_minus":
		fmt.Fprintf(out, "    %s = (%s).sp.minus != 0;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "fmt_sign_zero":
		fmt.Fprintf(out, "    %s = (%s).sp.zero != 0;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "fmt_pad":
		fmt.Fprintf(out, "    gr_fmt_pad(&(%s), %s);\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "fmt_pad_integral":
		fmt.Fprintf(out, "    gr_fmt_pad_integral(&(%s), %s, %s, %s);\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2]), e.emitOp(fn, rv.Elems[3]))
	case "dbgb_new":
		f := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = gr_dbgb_new((%s).buf, (%s).alt, %s, %s);\n", dst, f, f, rv.Type.Name, e.emitOp(fn, rv.Elems[1]))
	case "dbgb_entry", "dbgb_key", "dbgb_value":
		// One entry rendered with Debug through the builder's Formatter,
		// which carries the # flag to nested Debug impls.
		b, sv := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_dbgb *%s = %s;\n", b, e.emitOp(fn, rv.Elems[0]))
		if rv.Intrinsic != "dbgb_value" {
			fmt.Fprintf(out, "    gr_dbgb_begin(%s, %s);\n", b, e.emitOp(fn, rv.Elems[1]))
		}
		fmt.Fprintf(out, "    int %s = gr_dbg_alt; gr_dbg_alt = %s->alt;\n", sv, b)
		e.emitFormatValueRaw(out, b+"->buf", e.emitOp(fn, rv.Elems[2]), rv.Elems[2].Type(), true)
		fmt.Fprintf(out, "    gr_dbg_alt = %s;\n", sv)
		if rv.Intrinsic == "dbgb_key" {
			fmt.Fprintf(out, "    gr_string_push_cstr(%s->buf, \": \");\n", b)
		} else {
			fmt.Fprintf(out, "    gr_dbgb_end(%s);\n", b)
		}
		out.WriteString("    }\n")
	case "dbgb_finish", "dbgb_finish_non_exhaustive":
		fmt.Fprintf(out, "    gr_%s(%s);\n", rv.Intrinsic, e.emitOp(fn, rv.Elems[0]))
	case "slice_to_vec":
		// Bitwise copy of the slice's elements into a fresh buffer (MIR
		// clones or moves as ownership requires).
		s := e.nextTmp()
		elemC := e.cType(rv.Type.Elem)
		fmt.Fprintf(out, "    { %s %s = %s; %s.len = %s.len; %s.cap = %s.len; %s.ptr = %s.len ? (%s *)gr_alloc_al(%s.len * sizeof(%s), _Alignof(%s)) : NULL; if (%s.len) memcpy(%s.ptr, %s.ptr, %s.len * sizeof(%s)); }\n",
			e.cType(rv.Elems[0].Type()), s, e.emitOp(fn, rv.Elems[0]), dst, s, dst, s, dst, s, elemC, s, elemC, elemC, s, dst, s, s, elemC)
	case "vec_splice":
		// Vec::drain / Vec::splice: remove [lo, hi) into dst, then move src's
		// elements into the gap (src's buffer is consumed).
		v, lo, hi, src, n, m, old := e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp()
		elemC := e.cType(rv.Type.Elem)
		fmt.Fprintf(out, "    { %s *%s = %s; size_t %s = %s, %s = %s; %s %s = %s; size_t %s = %s->len;\n",
			e.cType(rv.Type), v, e.emitOp(fn, rv.Elems[0]), lo, e.emitOp(fn, rv.Elems[1]), hi, e.emitOp(fn, rv.Elems[2]), e.cType(rv.Elems[3].Type()), src, e.emitOp(fn, rv.Elems[3]), old, v)
		fmt.Fprintf(out, "      if (%s > %s) { char _b[96]; snprintf(_b, sizeof(_b), \"slice index starts at %%zu but ends at %%zu\", %s, %s); gr_panic(_b); }\n", lo, hi, lo, hi)
		fmt.Fprintf(out, "      if (%s > %s) { char _b[96]; snprintf(_b, sizeof(_b), \"range end index %%zu out of range for slice of length %%zu\", %s, %s); gr_panic(_b); }\n", hi, old, hi, old)
		fmt.Fprintf(out, "      size_t %s = %s - %s, %s = %s.len; %s.len = %s; %s.cap = %s; %s.ptr = %s ? (%s *)gr_alloc_al(%s * sizeof(%s), _Alignof(%s)) : NULL; if (%s) memcpy(%s.ptr, %s->ptr + %s, %s * sizeof(%s));\n",
			n, hi, lo, m, src, dst, n, dst, n, dst, n, elemC, n, elemC, elemC, n, dst, v, lo, n, elemC)
		fmt.Fprintf(out, "      if (%s - %s + %s > %s->cap) { size_t _oc = %s->cap; %s->cap = %s - %s + %s; %s->ptr = (%s *)gr_realloc_al(%s->ptr, _oc * sizeof(%s), %s->cap * sizeof(%s), _Alignof(%s)); }\n",
			old, n, m, v, v, v, old, n, m, v, elemC, v, elemC, v, elemC, elemC)
		fmt.Fprintf(out, "      if (%s > %s) memmove(%s->ptr + %s + %s, %s->ptr + %s, (%s - %s) * sizeof(%s));\n", old, hi, v, lo, m, v, hi, old, hi, elemC)
		fmt.Fprintf(out, "      if (%s) memcpy(%s->ptr + %s, %s.ptr, %s * sizeof(%s)); %s->len = %s - %s + %s; free(%s.ptr); }\n", m, v, lo, src, m, elemC, v, old, n, m, src)
	case "vec_free_buffer":
		fmt.Fprintf(out, "    free((%s).ptr);\n", e.emitOp(fn, rv.Elems[0]))
	case "fmt_delegate":
		f, sv := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_fmt %s = %s; int %s = gr_dbg_alt; gr_dbg_alt = %s.alt;\n", f, e.emitOp(fn, rv.Elems[1]), sv, f)
		e.emitFormatValue(out, fn, f+".buf", rv.Elems[0], rv.FmtPieces[0].Spec, rv.Elems)
		fmt.Fprintf(out, "    gr_dbg_alt = %s; }\n", sv)
	case "fmt_write_str":
		fop := e.emitOp(fn, rv.Elems[0])
		sop := rv.Elems[1]
		if sop.Type() != nil && sop.Type().Kind == mir.TyString {
			fmt.Fprintf(out, "    gr_string_push_str((%s).buf, gr_string_as_str(%s));\n", fop, e.emitOp(fn, sop))
		} else {
			fmt.Fprintf(out, "    gr_string_push_str((%s).buf, %s);\n", fop, e.emitOp(fn, sop))
		}
	case "format_args":
		e.emitFormatArgs(out, fn, dst, rv)
	case "vec_new":
		cname := e.cType(rv.Type)
		fmt.Fprintf(out, "    %s = %s_new();\n", dst, cname)
	case "vec_with_capacity":
		cname := e.cType(rv.Type)
		if rv.Type.Elem != nil && rv.Type.Elem.IsZeroSized() {
			fmt.Fprintf(out, "    %s = %s_new();\n", dst, cname)
			break
		}
		fmt.Fprintf(out, "    %s = %s_with_cap((size_t)(%s));\n", dst, cname, e.emitOp(fn, rv.Elems[0]))
	case "vec_from_elem":
		cname := e.cType(rv.Type)
		fmt.Fprintf(out, "    %s = %s_from_elem(%s, (size_t)(%s));\n", dst, cname, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "vec_push":
		vt := rv.Elems[0].Type().Elem
		cname := e.cType(vt)
		fmt.Fprintf(out, "    %s_push(%s, %s);\n", cname, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "vec_extend":
		vt := rv.Elems[0].Type().Elem
		cname := e.cType(vt)
		ts, ti := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; for (size_t %s = 0; %s < %s.len; %s++) %s_push(%s, %s.ptr[%s]); }\n",
			e.cType(rv.Elems[1].Type()), ts, e.emitOp(fn, rv.Elems[1]), ti, ti, ts, ti, cname, e.emitOp(fn, rv.Elems[0]), ts, ti)
	case "vec_dedup":
		vt := rv.Elems[0].Type().Elem
		vp, tw, tr := e.nextTmp(), e.nextTmp(), e.nextTmp()
		eqExpr := fmt.Sprintf("(%s->ptr[%s] == %s->ptr[%s - 1])", vp, tr, vp, tw)
		if vt.Elem.Kind == mir.TyStr {
			eqExpr = fmt.Sprintf("gr_str_eq(%s->ptr[%s], %s->ptr[%s - 1])", vp, tr, vp, tw)
		} else if vt.Elem.Kind == mir.TyString {
			eqExpr = fmt.Sprintf("gr_string_eq(%s->ptr[%s], %s->ptr[%s - 1])", vp, tr, vp, tw)
		} else if e.needsStructuralEq(vt.Elem, vt.Elem) {
			eqExpr = e.emitStructuralEqExpr(vt.Elem, vt.Elem, fmt.Sprintf("%s->ptr[%s]", vp, tr), fmt.Sprintf("%s->ptr[%s - 1]", vp, tw))
		}
		fmt.Fprintf(out, "    { %s *%s = %s; if (%s->len > 1) { size_t %s = 1; for (size_t %s = 1; %s < %s->len; %s++) { if (!(%s)) %s->ptr[%s++] = %s->ptr[%s]; } %s->len = %s; } }\n",
			e.cType(vt), vp, e.emitOp(fn, rv.Elems[0]), vp, tw, tr, tr, vp, tr, eqExpr, vp, tw, vp, tr, vp, tw)
	case "vec_sort":
		vt := rv.Elems[0].Type().Elem
		elemC := e.cType(vt.Elem)
		vp, ti, tj, tk := e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp()
		cmpExpr := fmt.Sprintf("(%s->ptr[_p] > %s)", vp, tk)
		if vt.Elem.Kind == mir.TyStr {
			cmpExpr = fmt.Sprintf("(gr_str_cmp(%s->ptr[_p], %s) > 0)", vp, tk)
		} else if vt.Elem.Kind == mir.TyString {
			cmpExpr = fmt.Sprintf("(gr_str_cmp(gr_string_as_str(%s->ptr[_p]), gr_string_as_str(%s)) > 0)", vp, tk)
		} else if needsStructuralCmp(vt.Elem) {
			cmpExpr = fmt.Sprintf("(%s > 0)", e.emitStructuralCmpExpr(vt.Elem, vp+"->ptr[_p]", tk))
		}
		fmt.Fprintf(out, "    { %s *%s = %s; for (size_t %s = 1; %s < %s->len; %s++) { %s %s = %s->ptr[%s]; size_t %s = %s; while (%s > 0) { size_t _p = %s - 1; if (!(%s)) break; %s->ptr[%s] = %s->ptr[_p]; %s = _p; } %s->ptr[%s] = %s; } }\n",
			e.cType(vt), vp, e.emitOp(fn, rv.Elems[0]), ti, ti, vp, ti, elemC, tk, vp, ti, tj, ti, tj, tj,
			cmpExpr, vp, tj, vp, tj, vp, tj, tk)
	case "vec_reverse":
		vt := rv.Elems[0].Type().Elem
		elemC := e.cType(vt.Elem)
		vp, ti, tk := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s *%s = %s; for (size_t %s = 0; %s < %s->len / 2; %s++) { %s %s = %s->ptr[%s]; %s->ptr[%s] = %s->ptr[%s->len - 1 - %s]; %s->ptr[%s->len - 1 - %s] = %s; } }\n",
			e.cType(vt), vp, e.emitOp(fn, rv.Elems[0]), ti, ti, vp, ti, elemC, tk, vp, ti, vp, ti, vp, vp, ti, vp, vp, ti, tk)
	case "vec_swap":
		vt := rv.Elems[0].Type().Elem
		elemC := e.cType(vt.Elem)
		vp, ta, tb, tk := e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s *%s = %s; size_t %s = (size_t)(%s), %s = (size_t)(%s); %s %s = %s->ptr[%s]; %s->ptr[%s] = %s->ptr[%s]; %s->ptr[%s] = %s; }\n",
			e.cType(vt), vp, e.emitOp(fn, rv.Elems[0]), ta, e.emitOp(fn, rv.Elems[1]), tb, e.emitOp(fn, rv.Elems[2]), elemC, tk, vp, ta, vp, ta, vp, tb, vp, tb, tk)
	case "vec_clone":
		cname := e.cType(rv.Type)
		fmt.Fprintf(out, "    %s = %s_clone(%s);\n", dst, cname, e.emitOp(fn, rv.Elems[0]))
	case "vec_remove":
		vt := rv.Elems[0].Type().Elem
		cname := e.cType(vt)
		fmt.Fprintf(out, "    %s = %s_remove(%s, (size_t)(%s));\n", dst, cname, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "vec_insert":
		vt := rv.Elems[0].Type().Elem
		cname := e.cType(vt)
		elemC := e.cType(vt.Elem)
		vp, ti, tv := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s *%s = %s; size_t %s = (size_t)(%s); %s %s = %s; if (%s > %s->len) gr_panic(\"vec insert index out of bounds\"); %s_push(%s, %s); if (%s + 1 < %s->len) { memmove(&%s->ptr[%s + 1], &%s->ptr[%s], (%s->len - 1 - %s) * sizeof(%s)); %s->ptr[%s] = %s; } }\n",
			cname, vp, e.emitOp(fn, rv.Elems[0]), ti, e.emitOp(fn, rv.Elems[1]), elemC, tv, e.emitOp(fn, rv.Elems[2]),
			ti, vp, cname, vp, tv, ti, vp, vp, ti, vp, ti, vp, ti, elemC, vp, ti, tv)
	case "vec_swap_remove":
		vt := rv.Elems[0].Type().Elem
		cname := e.cType(vt)
		vp, ti := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s *%s = %s; size_t %s = (size_t)(%s); if (%s >= %s->len) gr_panic(\"vec swap_remove index out of bounds\"); %s = %s->ptr[%s]; %s->len--; if (%s < %s->len) %s->ptr[%s] = %s->ptr[%s->len]; }\n",
			cname, vp, e.emitOp(fn, rv.Elems[0]), ti, e.emitOp(fn, rv.Elems[1]),
			ti, vp, dst, vp, ti, vp, ti, vp, vp, ti, vp, vp)
	case "vec_clear":
		fmt.Fprintf(out, "    (%s)->len = 0;\n", e.emitOp(fn, rv.Elems[0]))
	case "vec_truncate":
		vp, np := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    if ((%s) < (%s)->len) (%s)->len = (%s);\n", np, vp, vp, np)
	case "vec_resize":
		vp, np, valp := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2])
		vt := rv.Elems[0].Type().Elem
		vname := e.cType(vt)
		tn, tv := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { size_t %s = (size_t)(%s); %s %s = %s; if (%s < (%s)->len) { (%s)->len = %s; } else { while ((%s)->len < %s) %s_push(%s, %s); } }\n",
			tn, np, e.cType(vt.Elem), tv, valp, tn, vp, vp, tn, vp, tn, vname, vp, tv)
	case "vec_capacity":
		if vt := rv.Elems[0].Type(); vt != nil && vt.Elem != nil && vt.Elem.Elem != nil && vt.Elem.Elem.IsZeroSized() {
			// Zero-sized elements never allocate: the capacity is unbounded.
			fmt.Fprintf(out, "    %s = SIZE_MAX;\n", dst)
			break
		}
		fmt.Fprintf(out, "    %s = (%s)->cap;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "vec_reserve":
		vt := rv.Elems[0].Type().Elem
		fmt.Fprintf(out, "    %s_grow(%s, (%s)->len + (size_t)(%s));\n", e.cType(vt), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "vec_reserve_exact":
		vp, addp := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		vt := rv.Elems[0].Type().Elem
		elemC := e.cType(vt.Elem)
		tn := e.nextTmp()
		fmt.Fprintf(out, "    { size_t %s = (%s)->len + (size_t)(%s); if (%s > (%s)->cap) { (%s)->ptr = (%s *)gr_realloc_al((%s)->ptr, (%s)->cap * sizeof(%s), %s * sizeof(%s), _Alignof(%s)); (%s)->cap = %s; } }\n",
			tn, vp, addp, tn, vp, vp, elemC, vp, vp, elemC, tn, elemC, elemC, vp, tn)
	case "vec_set_len":
		fmt.Fprintf(out, "    (%s)->len = (size_t)(%s);\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "string_truncate":
		sp, np := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    if ((%s) < (%s)->len) gr_assert_char_boundary((%s)->ptr, (size_t)(%s), (%s)->len, \"assertion failed: self.is_char_boundary(new_len)\");\n", np, sp, sp, np, sp)
		fmt.Fprintf(out, "    if ((%s) < (%s)->len) { (%s)->len = (%s); if ((%s)->ptr) (%s)->ptr[(%s)->len] = '\\0'; }\n", np, sp, sp, np, sp, sp, sp)
	case "vec_pop":
		vop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s)->len == 0) { (%s).is_some = false; } else { (%s).is_some = true; (%s).val = (%s)->ptr[--(%s)->len]; }\n",
			vop, dst, dst, dst, vop, vop)
	case "vec_get":
		vop := e.emitOp(fn, rv.Elems[0])
		iop := e.emitOp(fn, rv.Elems[1])
		ti := e.nextTmp()
		dt := rv.Elems[0].Type().Elem
		if dt != nil && dt.Kind == mir.TyArray {
			fmt.Fprintf(out, "    { size_t %s = (size_t)(%s); if (%s < %d) { (%s).is_some = true; (%s).val = &(%s)->data[%s]; } else { (%s).is_some = false; } }\n",
				ti, iop, ti, dt.Len, dst, dst, vop, ti, dst)
		} else {
			fmt.Fprintf(out, "    { size_t %s = (size_t)(%s); if (%s < (%s)->len) { (%s).is_some = true; (%s).val = &(%s)->ptr[%s]; } else { (%s).is_some = false; } }\n",
				ti, iop, ti, vop, dst, dst, vop, ti, dst)
		}
	case "slice_first":
		sop := e.emitOp(fn, rv.Elems[0])
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; if (%s.len > 0) { (%s).is_some = true; (%s).val = &%s.ptr[0]; } else { (%s).is_some = false; } }\n",
			e.cType(rv.Elems[0].Type()), ts, sop, ts, dst, dst, ts, dst)
	case "slice_sub":
		sl := e.emitOp(fn, rv.Elems[0])
		lo := e.emitOp(fn, rv.Elems[1])
		hi := e.emitOp(fn, rv.Elems[2])
		ts, tl, th := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; size_t %s = (size_t)(%s); size_t %s = (size_t)(%s); (%s).ptr = %s.ptr + %s; (%s).len = (%s >= %s) ? (%s - %s) : 0; }\n",
			e.cType(rv.Type), ts, sl, tl, lo, th, hi, dst, ts, tl, dst, th, tl, th, tl)
	case "slice_get_range", "slice_get_range_inclusive":
		sop := e.emitOp(fn, rv.Elems[0])
		loOp := e.emitOp(fn, rv.Elems[1])
		ts, tlo, thi := e.nextTmp(), e.nextTmp(), e.nextTmp()
		if len(rv.Elems) >= 3 {
			hiOp := e.emitOp(fn, rv.Elems[2])
			hiAdj := hiOp
			if rv.Intrinsic == "slice_get_range_inclusive" {
				hiAdj = fmt.Sprintf("((size_t)(%s) + 1)", hiOp)
			}
			fmt.Fprintf(out, "    { %s %s = %s; size_t %s = (size_t)(%s), %s = (size_t)(%s); if (%s <= %s && %s <= %s.len) { (%s).is_some = true; (%s).val.ptr = %s.ptr + %s; (%s).val.len = %s - %s; } else { (%s).is_some = false; } }\n",
				e.cType(rv.Elems[0].Type()), ts, sop, tlo, loOp, thi, hiAdj, tlo, thi, thi, ts, dst, dst, ts, tlo, dst, thi, tlo, dst)
		} else {
			fmt.Fprintf(out, "    { %s %s = %s; size_t %s = (size_t)(%s); if (%s <= %s.len) { (%s).is_some = true; (%s).val.ptr = %s.ptr + %s; (%s).val.len = %s.len - %s; } else { (%s).is_some = false; } }\n",
				e.cType(rv.Elems[0].Type()), ts, sop, tlo, loOp, tlo, ts, dst, dst, ts, tlo, dst, ts, tlo, dst)
		}
	case "cell_as_slice_of_cells":
		cop := e.emitOp(fn, rv.Elems[0])
		tc := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; (%s).ptr = (%s *)(%s.val.ptr); (%s).len = %s.val.len; }\n",
			e.cType(rv.Elems[0].Type()), tc, cop, dst, e.cType(rv.Type.Elem), tc, dst, tc)
	case "slice_last":
		sop := e.emitOp(fn, rv.Elems[0])
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; if (%s.len > 0) { (%s).is_some = true; (%s).val = &%s.ptr[%s.len - 1]; } else { (%s).is_some = false; } }\n",
			e.cType(rv.Elems[0].Type()), ts, sop, ts, dst, dst, ts, ts, dst)
	case "slice_first_chunk", "slice_last_chunk":
		sop := e.emitOp(fn, rv.Elems[0])
		n := e.emitOp(fn, rv.Elems[1])
		ts := e.nextTmp()
		ptrT := e.cType(rv.Type.Elem)
		if rv.Intrinsic == "slice_first_chunk" {
			fmt.Fprintf(out, "    { %s %s = %s; if (%s.len >= (size_t)(%s)) { (%s).is_some = true; (%s).val = (%s)(%s.ptr); } else { (%s).is_some = false; } }\n",
				e.cType(rv.Elems[0].Type()), ts, sop, ts, n, dst, dst, ptrT, ts, dst)
		} else {
			fmt.Fprintf(out, "    { %s %s = %s; if (%s.len >= (size_t)(%s)) { (%s).is_some = true; (%s).val = (%s)(%s.ptr + (%s.len - (size_t)(%s))); } else { (%s).is_some = false; } }\n",
				e.cType(rv.Elems[0].Type()), ts, sop, ts, n, dst, dst, ptrT, ts, ts, n, dst)
		}
	case "slice_as_chunks":
		sop := e.emitOp(fn, rv.Elems[0])
		n := e.emitOp(fn, rv.Elems[1])
		ts, tn := e.nextTmp(), e.nextTmp()
		chunkF, remF := "f0", "f1"
		if rv.Op == "back" {
			chunkF, remF = "f1", "f0"
		}
		fmt.Fprintf(out, "    { %s %s = %s; size_t %s = (size_t)(%s); size_t _cn = %s.len / %s, _rn = %s.len %% %s; ", e.cType(rv.Elems[0].Type()), ts, sop, tn, n, ts, tn, ts, tn)
		if rv.Op == "back" {
			fmt.Fprintf(out, "(%s).%s.ptr = %s.ptr; (%s).%s.len = _rn; (%s).%s.ptr = (__typeof__((%s).%s.ptr))(%s.ptr + _rn); (%s).%s.len = _cn; }\n",
				dst, remF, ts, dst, remF, dst, chunkF, dst, chunkF, ts, dst, chunkF)
		} else {
			fmt.Fprintf(out, "(%s).%s.ptr = (__typeof__((%s).%s.ptr))(%s.ptr); (%s).%s.len = _cn; (%s).%s.ptr = %s.ptr + _cn * %s; (%s).%s.len = _rn; }\n",
				dst, chunkF, dst, chunkF, ts, dst, chunkF, dst, remF, ts, tn, dst, remF)
		}
	case "slice_split_first":
		sop := e.emitOp(fn, rv.Elems[0])
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; if (%s.len > 0) { (%s).is_some = true; (%s).val.f0 = &%s.ptr[0]; (%s).val.f1.ptr = %s.ptr + 1; (%s).val.f1.len = %s.len - 1; } else { (%s).is_some = false; } }\n",
			e.cType(rv.Elems[0].Type()), ts, sop, ts, dst, dst, ts, dst, ts, dst, ts, dst)
	case "slice_split_last":
		sop := e.emitOp(fn, rv.Elems[0])
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; if (%s.len > 0) { (%s).is_some = true; (%s).val.f0 = &%s.ptr[%s.len - 1]; (%s).val.f1.ptr = %s.ptr; (%s).val.f1.len = %s.len - 1; } else { (%s).is_some = false; } }\n",
			e.cType(rv.Elems[0].Type()), ts, sop, ts, dst, dst, ts, ts, dst, ts, dst, ts, dst)
	case "slice_split_at":
		sop := e.emitOp(fn, rv.Elems[0])
		mop := e.emitOp(fn, rv.Elems[1])
		ts, tm := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; size_t %s = (size_t)(%s); (%s).f0.ptr = %s.ptr; (%s).f0.len = %s; (%s).f1.ptr = %s.ptr + %s; (%s).f1.len = %s.len - %s; }\n",
			e.cType(rv.Elems[0].Type()), ts, sop, tm, mop, dst, ts, dst, tm, dst, ts, tm, dst, ts, tm)
	case "str_split_at":
		sop := e.emitOp(fn, rv.Elems[0])
		mop := e.emitOp(fn, rv.Elems[1])
		ts, tm := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; size_t %s = (size_t)(%s); (%s).f0 = gr_str_lit(%s.ptr, %s); (%s).f1 = gr_str_lit(%s.ptr + %s, %s.len - %s); }\n",
			ts, sop, tm, mop, dst, ts, tm, dst, ts, tm, ts, tm)
	case "slice_repeat":
		sop := e.emitOp(fn, rv.Elems[0])
		nop := e.emitOp(fn, rv.Elems[1])
		ts, tn, ti := e.nextTmp(), e.nextTmp(), e.nextTmp()
		vname := e.cType(rv.Type)
		elemC := e.cType(rv.Type.Elem)
		fmt.Fprintf(out, "    { %s %s = %s; size_t %s = (size_t)(%s); size_t _tot = %s.len * %s; %s = %s_with_cap(_tot); for (size_t %s = 0; %s < %s; %s++) { if (%s.len > 0) memcpy(%s.ptr + %s * %s.len, %s.ptr, %s.len * sizeof(%s)); } %s.len = _tot; }\n",
			e.cType(rv.Elems[0].Type()), ts, sop, tn, nop, ts, tn, dst, vname, ti, ti, tn, ti, ts, dst, ti, ts, ts, ts, elemC, dst)
	case "str_repeat":
		sop := e.emitOp(fn, rv.Elems[0])
		nop := e.emitOp(fn, rv.Elems[1])
		ts, tn, ti := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; size_t %s = (size_t)(%s); %s = gr_string_new(); for (size_t %s = 0; %s < %s; %s++) gr_string_push_str(&%s, %s); }\n",
			ts, sop, tn, nop, dst, ti, ti, tn, ti, dst, ts)
	case "vec_as_slice", "vec_as_mut_slice":
		vop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    (%s).ptr = (%s)->ptr; (%s).len = (%s)->len;\n", dst, vop, dst, vop)
	case "slice_reborrow":
		sop := e.emitOp(fn, rv.Elems[0])
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; (%s).ptr = %s.ptr; (%s).len = %s.len; }\n", e.cType(rv.Elems[0].Type()), ts, sop, dst, ts, dst, ts)
	case "array_cast":
		aop := e.emitOp(fn, rv.Elems[0])
		ta, ti := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; for (size_t %s = 0; %s < %d; %s++) (%s).data[%s] = (%s)(%s.data[%s]); }\n",
			e.cType(rv.Elems[0].Type()), ta, aop, ti, ti, rv.Type.Len, ti, dst, ti, e.cType(rv.Type.Elem), ta, ti)
	case "array_as_slice":
		aop := e.emitOp(fn, rv.Elems[0])
		at := rv.Elems[0].Type().Elem
		if at.Len == 0 {
			fmt.Fprintf(out, "    (%s).ptr = (%s *)(uintptr_t)_Alignof(%s); (%s).len = 0;\n", dst, e.cType(at.Elem), e.cType(at.Elem), dst)
		} else {
			fmt.Fprintf(out, "    (%s).ptr = (%s)->data; (%s).len = %d;\n", dst, aop, dst, at.Len)
		}
	case "copy_from_slice":
		dop := e.emitOp(fn, rv.Elems[0])
		sop := e.emitOp(fn, rv.Elems[1])
		elemC := e.cType(rv.Elems[1].Type().Elem)
		fmt.Fprintf(out, "    if ((%s).len > 0) memcpy((%s)->ptr, (%s).ptr, (%s).len * sizeof(%s));\n", sop, dop, sop, sop, elemC)
	case "slice_copy_within", "slice_copy_within_inclusive":
		sop := e.emitOp(fn, rv.Elems[0])
		loOp := e.emitOp(fn, rv.Elems[1])
		dstOp := e.emitOp(fn, rv.Elems[2])
		elemC := e.cType(rv.Elems[0].Type().Elem)
		ts, tlo, thi, td := e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp()
		if len(rv.Elems) >= 4 {
			hiOp := e.emitOp(fn, rv.Elems[3])
			hiAdj := hiOp
			if rv.Intrinsic == "slice_copy_within_inclusive" {
				hiAdj = fmt.Sprintf("((size_t)(%s) + 1)", hiOp)
			}
			fmt.Fprintf(out, "    { %s %s = %s; size_t %s = (size_t)(%s), %s = (size_t)(%s), %s = (size_t)(%s); if (%s > %s) memmove(%s.ptr + %s, %s.ptr + %s, (%s - %s) * sizeof(%s)); }\n",
				e.cType(rv.Elems[0].Type()), ts, sop, tlo, loOp, thi, hiAdj, td, dstOp, thi, tlo, ts, td, ts, tlo, thi, tlo, elemC)
		} else {
			fmt.Fprintf(out, "    { %s %s = %s; size_t %s = (size_t)(%s), %s = (size_t)(%s); if (%s.len > %s) memmove(%s.ptr + %s, %s.ptr + %s, (%s.len - %s) * sizeof(%s)); }\n",
				e.cType(rv.Elems[0].Type()), ts, sop, tlo, loOp, td, dstOp, ts, tlo, ts, td, ts, tlo, ts, tlo, elemC)
		}
	case "slice_fill":
		dop := e.emitOp(fn, rv.Elems[0])
		vop := e.emitOp(fn, rv.Elems[1])
		dt := rv.Elems[0].Type().Elem
		ti := e.nextTmp()
		if dt.Kind == mir.TyArray {
			fmt.Fprintf(out, "    for (size_t %s = 0; %s < %d; %s++) (%s)->data[%s] = %s;\n", ti, ti, dt.Len, ti, dop, ti, vop)
		} else {
			fmt.Fprintf(out, "    for (size_t %s = 0; %s < (%s)->len; %s++) (%s)->ptr[%s] = %s;\n", ti, ti, dop, ti, dop, ti, vop)
		}
	case "slice_as_ptr":
		sop := e.emitOp(fn, rv.Elems[0])
		dt := rv.Elems[0].Type().Elem
		switch {
		case dt != nil && dt.Kind == mir.TyArray && dt.Len == 0:
			// `&[]`: no storage; rustc's pointer is the element alignment.
			fmt.Fprintf(out, "    %s = (%s)(uintptr_t)_Alignof(%s);\n", dst, e.cType(rv.Type), e.cType(dt.Elem))
		case dt != nil && dt.Kind == mir.TyArray:
			fmt.Fprintf(out, "    %s = (%s)((%s)->data);\n", dst, e.cType(rv.Type), sop)
		default:
			// An unallocated Vec's buffer is NULL here; Rust's is dangling (the alignment).
			fmt.Fprintf(out, "    %s = (%s)((%s)->ptr ? (%s)->ptr : (void *)(uintptr_t)_Alignof(%s));\n", dst, e.cType(rv.Type), sop, sop, e.cType(rv.Type.Elem))
		}
	case "slice_try_into_array_ref":
		slOp := e.emitOp(fn, rv.Elems[0])
		n := rv.Type.Ok.Elem.Len
		arrC := e.cType(rv.Type.Ok.Elem)
		fmt.Fprintf(out, "    if ((%s).len == %d) { (%s).is_ok = true; (%s).u.ok = (%s *)((%s).ptr); } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"slice len mismatch\", 18)); }\n",
			slOp, n, dst, dst, arrC, slOp, dst, dst)
	case "slice_try_into_array":
		sop := e.emitOp(fn, rv.Elems[0])
		arrT := rv.Type.Ok
		elemC := e.cType(arrT.Elem)
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; if (%s.len == %d) { (%s).is_ok = true; memcpy((%s).u.ok.data, %s.ptr, %d * sizeof(%s)); } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"slice len mismatch\", 18)); } }\n",
			e.cType(rv.Elems[0].Type()), ts, sop, ts, arrT.Len, dst, dst, ts, arrT.Len, elemC, dst, dst)
	case "str_as_ptr":
		fmt.Fprintf(out, "    %s = (%s)((%s).ptr);\n", dst, e.cType(rv.Type), e.emitOp(fn, rv.Elems[0]))
	case "string_new":
		fmt.Fprintf(out, "    %s = gr_string_new();\n", dst)
	case "string_with_capacity":
		fmt.Fprintf(out, "    %s = gr_string_new(); gr_string_reserve_exact(&%s, (size_t)(%s));\n", dst, dst, e.emitOp(fn, rv.Elems[0]))
	case "string_reserve":
		fmt.Fprintf(out, "    gr_string_reserve(%s, (size_t)(%s));\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "string_reserve_exact":
		fmt.Fprintf(out, "    gr_string_reserve_exact(%s, (size_t)(%s));\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "string_shrink_to_fit":
		fmt.Fprintf(out, "    gr_string_shrink_to_fit(%s);\n", e.emitOp(fn, rv.Elems[0]))
	case "string_clear":
		fmt.Fprintf(out, "    (%s)->len = 0;\n", e.emitOp(fn, rv.Elems[0]))
	case "string_split_off":
		ts, ti := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_string *%s = %s; size_t %s = %s; if (%s > %s->len) %s = %s->len; %s = gr_string_from_str(gr_str_lit(%s->ptr + %s, %s->len - %s)); %s->len = %s; }\n",
			ts, e.emitOp(fn, rv.Elems[0]), ti, e.emitOp(fn, rv.Elems[1]), ti, ts, ti, ts, dst, ts, ti, ts, ti, ts, ti)
	case "vec_split_off":
		tv, ti, tj := e.nextTmp(), e.nextTmp(), e.nextTmp()
		vname := e.cType(rv.Type)
		fmt.Fprintf(out, "    { %s *%s = %s; size_t %s = %s; if (%s > %s->len) %s = %s->len; %s = %s_new(); for (size_t %s = %s; %s < %s->len; %s++) { %s_push(&%s, %s->ptr[%s]); } %s->len = %s; }\n",
			vname, tv, e.emitOp(fn, rv.Elems[0]), ti, e.emitOp(fn, rv.Elems[1]), ti, tv, ti, tv, dst, vname, tj, ti, tj, tv, tj, vname, dst, tv, tj, tv, ti)
	case "string_insert":
		fmt.Fprintf(out, "    gr_assert_char_boundary((%s)->ptr, (size_t)(%s), (%s)->len, \"assertion failed: self.is_char_boundary(idx)\");\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[0]))
		ts, ti, tc := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_string *%s = %s; size_t %s = %s; uint32_t %s = (uint32_t)(%s); char _cb[4]; size_t _cl = 0; "+
			"if (%s < 0x80) { _cb[0] = (char)%s; _cl = 1; } "+
			"else if (%s < 0x800) { _cb[0] = (char)(0xC0 | (%s >> 6)); _cb[1] = (char)(0x80 | (%s & 0x3F)); _cl = 2; } "+
			"else if (%s < 0x10000) { _cb[0] = (char)(0xE0 | (%s >> 12)); _cb[1] = (char)(0x80 | ((%s >> 6) & 0x3F)); _cb[2] = (char)(0x80 | (%s & 0x3F)); _cl = 3; } "+
			"else { _cb[0] = (char)(0xF0 | (%s >> 18)); _cb[1] = (char)(0x80 | ((%s >> 12) & 0x3F)); _cb[2] = (char)(0x80 | ((%s >> 6) & 0x3F)); _cb[3] = (char)(0x80 | (%s & 0x3F)); _cl = 4; } "+
			"gr_string_reserve(%s, _cl); memmove(%s->ptr + %s + _cl, %s->ptr + %s, %s->len - %s); memcpy(%s->ptr + %s, _cb, _cl); %s->len += _cl; }\n",
			ts, e.emitOp(fn, rv.Elems[0]), ti, e.emitOp(fn, rv.Elems[1]), tc, e.emitOp(fn, rv.Elems[2]),
			tc, tc,
			tc, tc, tc,
			tc, tc, tc, tc,
			tc, tc, tc, tc,
			ts, ts, ti, ts, ti, ts, ti, ts, ti, ts)
	case "string_insert_str":
		fmt.Fprintf(out, "    gr_assert_char_boundary((%s)->ptr, (size_t)(%s), (%s)->len, \"assertion failed: self.is_char_boundary(idx)\");\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[0]))
		ts, ti, tp := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_string *%s = %s; size_t %s = %s; gr_str %s = %s; gr_string_reserve(%s, %s.len); memmove(%s->ptr + %s + %s.len, %s->ptr + %s, %s->len - %s); memcpy(%s->ptr + %s, %s.ptr, %s.len); %s->len += %s.len; }\n",
			ts, e.emitOp(fn, rv.Elems[0]), ti, e.emitOp(fn, rv.Elems[1]), tp, e.emitOp(fn, rv.Elems[2]), ts, tp, ts, ti, tp, ts, ti, ts, ti, ts, ti, tp, tp, ts, tp)
	case "string_remove":
		fmt.Fprintf(out, "    if ((size_t)(%s) >= (%s)->len) gr_panic(\"cannot remove a char from the end of a string\"); gr_assert_char_boundary((%s)->ptr, (size_t)(%s), (%s)->len, \"byte index is not a char boundary\");\n", e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[0]))
		ts, ti := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_string *%s = %s; size_t %s = %s; uint8_t _b = (uint8_t)%s->ptr[%s]; uint32_t _cp = _b; size_t _step = 1; "+
			"if ((_b & 0xE0) == 0xC0 && %s+1 < %s->len) { _cp = ((_b & 0x1F) << 6) | ((uint8_t)%s->ptr[%s+1] & 0x3F); _step = 2; } "+
			"else if ((_b & 0xF0) == 0xE0 && %s+2 < %s->len) { _cp = ((_b & 0x0F) << 12) | (((uint8_t)%s->ptr[%s+1] & 0x3F) << 6) | ((uint8_t)%s->ptr[%s+2] & 0x3F); _step = 3; } "+
			"else if ((_b & 0xF8) == 0xF0 && %s+3 < %s->len) { _cp = ((_b & 0x07) << 18) | (((uint8_t)%s->ptr[%s+1] & 0x3F) << 12) | (((uint8_t)%s->ptr[%s+2] & 0x3F) << 6) | ((uint8_t)%s->ptr[%s+3] & 0x3F); _step = 4; } "+
			"memmove(%s->ptr + %s, %s->ptr + %s + _step, %s->len - %s - _step); %s->len -= _step; %s = _cp; }\n",
			ts, e.emitOp(fn, rv.Elems[0]), ti, e.emitOp(fn, rv.Elems[1]), ts, ti,
			ti, ts, ts, ti,
			ti, ts, ts, ti, ts, ti,
			ti, ts, ts, ti, ts, ti, ts, ti,
			ts, ti, ts, ti, ts, ti, ts, dst)
	case "str_from_utf8":
		sop := e.emitOp(fn, rv.Elems[0])
		ts, tl := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; int %s; size_t _vu = gr_utf8_check((const uint8_t *)%s.ptr, %s.len, &%s); if (%s < 0) { (%s).is_ok = true; (%s).u.ok = gr_str_lit((const char *)%s.ptr, %s.len); } else { %s } }\n",
			e.cType(rv.Elems[0].Type()), ts, sop, tl, ts, ts, tl, tl, dst, dst, ts, ts, utf8Err(dst, rv.Type, tl, ""))
	case "string_from_str":
		fmt.Fprintf(out, "    %s = gr_string_from_str(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "cstring_new":
		vop := e.emitOp(fn, rv.Elems[0])
		tv, ti := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; bool _nul = false; for (size_t %s = 0; %s < %s.len; %s++) { if (((const unsigned char *)%s.ptr)[%s] == 0) { _nul = true; break; } } if (_nul) { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"nul byte found\", 14)); } else { (%s).is_ok = true; (%s).u.ok = gr_string_from_str(gr_str_lit((const char *)%s.ptr, %s.len)); } }\n",
			e.cType(rv.Elems[0].Type()), tv, vop, ti, ti, tv, ti, tv, ti, dst, dst, dst, dst, tv, tv)
	case "string_from_utf8":
		vop := e.emitOp(fn, rv.Elems[0])
		tv, tl := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; int %s; size_t _vu = gr_utf8_check((const uint8_t *)%s.ptr, %s.len, &%s); if (%s < 0) { (%s).is_ok = true; (%s).u.ok = gr_string_from_str(gr_str_lit((const char *)%s.ptr, %s.len)); } else { %s } }\n",
			e.cType(rv.Elems[0].Type()), tv, vop, tl, tv, tv, tl, tl, dst, dst, tv, tv, utf8Err(dst, rv.Type, tl, tv))
	case "string_from_utf8_lossy":
		vop := e.emitOp(fn, rv.Elems[0])
		tv := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; %s = gr_utf8_lossy((const uint8_t *)%s.ptr, %s.len); }\n",
			e.cType(rv.Elems[0].Type()), tv, vop, dst, tv, tv)
	case "string_from_utf8_unchecked":
		vop := e.emitOp(fn, rv.Elems[0])
		tv := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; %s = gr_string_from_str(gr_str_lit((const char *)%s.ptr, %s.len)); }\n",
			e.cType(rv.Elems[0].Type()), tv, vop, dst, tv, tv)
	case "string_clone":
		fmt.Fprintf(out, "    %s = gr_string_clone(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "string_as_str":
		a := rv.Elems[0]
		if a.Type() != nil && a.Type().Kind == mir.TyRef {
			fmt.Fprintf(out, "    %s = gr_string_as_str(*(%s));\n", dst, e.emitOp(fn, a))
		} else {
			fmt.Fprintf(out, "    %s = gr_string_as_str(%s);\n", dst, e.emitOp(fn, a))
		}
	case "string_push_str":
		fmt.Fprintf(out, "    gr_string_push_str(%s, %s);\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "string_replace_range":
		fmt.Fprintf(out, "    gr_string_replace_range(%s, %s, %s, %s);\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2]), e.emitOp(fn, rv.Elems[3]))
	case "string_push_char", "string_push":
		fmt.Fprintf(out, "    gr_string_push_char(%s, %s);\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "string_pop":
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { gr_string *%s = %s; if (%s->len == 0) { (%s).is_some = false; } else { size_t _i = %s->len - 1; while (_i > 0 && (%s->ptr[_i] & 0xC0) == 0x80) _i--; size_t _n = %s->len - _i; uint32_t _ch = 0; if (_n == 1) _ch = %s->ptr[_i]; else if (_n == 2) _ch = ((uint32_t)(%s->ptr[_i] & 0x1F) << 6) | (%s->ptr[_i+1] & 0x3F); else if (_n == 3) _ch = ((uint32_t)(%s->ptr[_i] & 0x0F) << 12) | ((uint32_t)(%s->ptr[_i+1] & 0x3F) << 6) | (%s->ptr[_i+2] & 0x3F); else _ch = ((uint32_t)(%s->ptr[_i] & 0x07) << 18) | ((uint32_t)(%s->ptr[_i+1] & 0x3F) << 12) | ((uint32_t)(%s->ptr[_i+2] & 0x3F) << 6) | (%s->ptr[_i+3] & 0x3F); %s->len = _i; (%s).is_some = true; (%s).val = _ch; } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), ts, dst, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts, dst, dst)
	case "str_as_bytes":
		sop := e.emitOp(fn, rv.Elems[0])
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; (%s).ptr = (uint8_t *)%s.ptr; (%s).len = %s.len; }\n", ts, sop, dst, ts, dst, ts)
	case "str_to_vec_u8":
		// `Vec::<u8>::from(&str)`: an owned copy of the bytes.
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; (%s).len = %s.len; (%s).cap = %s.len; (%s).ptr = (uint8_t *)malloc(%s.len ? %s.len : 1); if (%s.len) memcpy((%s).ptr, %s.ptr, %s.len); }\n",
			ts, e.emitOp(fn, rv.Elems[0]), dst, ts, dst, ts, dst, ts, ts, ts, dst, ts, ts)
	case "string_into_bytes":
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { gr_string %s = %s; %s = (%s){ (uint8_t *)%s.ptr, %s.len, %s.cap }; }\n", ts, e.emitOp(fn, rv.Elems[0]), dst, e.cType(rv.Type), ts, ts, ts)
	case "str_trim":
		fmt.Fprintf(out, "    %s = gr_str_trim(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "str_trim_start", "str_trim_end":
		fmt.Fprintf(out, "    %s = gr_%s(%s);\n", dst, rv.Intrinsic, e.emitOp(fn, rv.Elems[0]))
	case "str_parse_radix", "str_parse":
		radix := "10"
		if rv.Intrinsic == "str_parse_radix" {
			radix = fmt.Sprintf("(uint32_t)(%s)", e.emitOp(fn, rv.Elems[1]))
		}
		e.emitParse(out, dst, e.emitOp(fn, rv.Elems[0]), radix, rv.TyArgs[0], rv.Type)
	case "alloc_alloc":
		sz := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (uint8_t*)malloc((size_t)(%s) ? (size_t)(%s) : 1);\n", dst, sz, sz)
	case "alloc_zeroed":
		sz := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (uint8_t*)calloc(1, (size_t)(%s) ? (size_t)(%s) : 1);\n", dst, sz, sz)
	case "alloc_realloc":
		ptr := e.emitOp(fn, rv.Elems[0])
		sz := e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    %s = (uint8_t*)realloc(%s, (size_t)(%s) ? (size_t)(%s) : 1);\n", dst, ptr, sz, sz)
	case "alloc_dealloc":
		fmt.Fprintf(out, "    free(%s);\n", e.emitOp(fn, rv.Elems[0]))
	case "box_new":
		elemC := e.cType(rv.Type.Elem)
		fmt.Fprintf(out, "    %s = (%s *)gr_alloc_al(sizeof(%s), _Alignof(%s)); *(%s) = %s;\n", dst, elemC, elemC, elemC, dst, e.emitOp(fn, rv.Elems[0]))
	case "option_some":
		fmt.Fprintf(out, "    (%s).is_some = true; (%s).val = %s;\n", dst, dst, e.emitOp(fn, rv.Elems[0]))
	case "option_none":
		fmt.Fprintf(out, "    (%s).is_some = false;\n", dst)
	case "option_cast":
		top := e.emitOp(fn, rv.Elems[0])
		to := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; (%s).is_some = %s.is_some; if (%s.is_some) (%s).val = (%s)(%s.val); }\n",
			e.cType(rv.Elems[0].Type()), to, top, dst, to, to, dst, e.cType(rv.Type.Elem), to)
	case "option_zip":
		ta, tb := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; %s %s = %s; if (%s.is_some && %s.is_some) { (%s).is_some = true; (%s).val.f0 = %s.val; (%s).val.f1 = %s.val; } else { (%s).is_some = false; } }\n",
			e.cType(rv.Elems[0].Type()), ta, e.emitOp(fn, rv.Elems[0]),
			e.cType(rv.Elems[1].Type()), tb, e.emitOp(fn, rv.Elems[1]),
			ta, tb, dst, dst, ta, dst, tb, dst)
	case "option_is_some":
		op := e.emitOp(fn, rv.Elems[0])
		if rv.Elems[0].Type() != nil && rv.Elems[0].Type().Kind == mir.TyRef {
			fmt.Fprintf(out, "    %s = (%s)->is_some;\n", dst, op)
		} else {
			fmt.Fprintf(out, "    %s = (%s).is_some;\n", dst, op)
		}
	case "option_is_none":
		op := e.emitOp(fn, rv.Elems[0])
		if rv.Elems[0].Type() != nil && rv.Elems[0].Type().Kind == mir.TyRef {
			fmt.Fprintf(out, "    %s = !(%s)->is_some;\n", dst, op)
		} else {
			fmt.Fprintf(out, "    %s = !(%s).is_some;\n", dst, op)
		}
	case "option_unwrap":
		op := e.emitOp(fn, rv.Elems[0])
		if len(rv.Elems) >= 2 {
			msg := e.emitOp(fn, rv.Elems[1])
			fmt.Fprintf(out, "    if (!(%s).is_some) gr_panic_str(%s); %s = (%s).val;\n", op, msg, dst, op)
		} else {
			fmt.Fprintf(out, "    if (!(%s).is_some) gr_panic(\"called Option::unwrap() on a None value\"); %s = (%s).val;\n", op, dst, op)
		}
	case "option_unwrap_or":
		op := e.emitOp(fn, rv.Elems[0])
		def := e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    %s = (%s).is_some ? (%s).val : (%s);\n", dst, op, op, def)
	case "option_as_ref":
		op := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    (%s).is_some = (%s)->is_some; if ((%s)->is_some) (%s).val = &(%s)->val;\n", dst, op, op, dst, op)
	case "result_ok":
		fmt.Fprintf(out, "    (%s).is_ok = true; (%s).u.ok = %s;\n", dst, dst, e.emitOp(fn, rv.Elems[0]))
	case "result_err":
		fmt.Fprintf(out, "    (%s).is_ok = false; (%s).u.err = %s;\n", dst, dst, e.emitOp(fn, rv.Elems[0]))
	case "result_is_ok":
		op := e.emitOp(fn, rv.Elems[0])
		if rv.Elems[0].Type() != nil && rv.Elems[0].Type().Kind == mir.TyRef {
			fmt.Fprintf(out, "    %s = (%s)->is_ok;\n", dst, op)
		} else {
			fmt.Fprintf(out, "    %s = (%s).is_ok;\n", dst, op)
		}
	case "result_is_err":
		op := e.emitOp(fn, rv.Elems[0])
		if rv.Elems[0].Type() != nil && rv.Elems[0].Type().Kind == mir.TyRef {
			fmt.Fprintf(out, "    %s = !(%s)->is_ok;\n", dst, op)
		} else {
			fmt.Fprintf(out, "    %s = !(%s).is_ok;\n", dst, op)
		}
	case "hasher_new":
		fmt.Fprintf(out, "    %s = gr_sip_new();\n", dst)
	case "hasher_new24":
		fmt.Fprintf(out, "    %s = gr_sip_new24();\n", dst)
	case "hasher_finish":
		fmt.Fprintf(out, "    %s = gr_sip_finish(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "hasher_write_val":
		// An integer, bool or char: its native (little-endian) bytes.
		tv := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; gr_sip_write(%s, &%s, sizeof(%s)); }\n",
			e.cType(rv.Elems[1].Type()), tv, e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[0]), tv, tv)
	case "hasher_write_str":
		ts := e.nextTmp()
		h := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { gr_str %s = %s; gr_sip_write(%s, %s.ptr, %s.len); gr_sip_write(%s, \"\\xff\", 1); }\n",
			ts, e.emitOp(fn, rv.Elems[1]), h, ts, ts, h)
	case "hasher_write_raw":
		// A slice of integers / bools / chars: all element bytes at once.
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; gr_sip_write(%s, %s.ptr, %s.len * sizeof(%s.ptr[0])); }\n",
			e.cType(rv.Elems[1].Type()), ts, e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[0]), ts, ts, ts)
	case "result_unwrap":
		op := e.emitOp(fn, rv.Elems[0])
		if len(rv.Elems) >= 2 {
			msg := e.emitOp(fn, rv.Elems[1])
			fmt.Fprintf(out, "    if (!(%s).is_ok) gr_panic_str(%s); %s = (%s).u.ok;\n", op, msg, dst, op)
		} else {
			fmt.Fprintf(out, "    if (!(%s).is_ok) gr_panic(\"called Result::unwrap() on an Err value\"); %s = (%s).u.ok;\n", op, dst, op)
		}
	case "result_unwrap_err":
		op := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s).is_ok) gr_panic(\"called Result::unwrap_err() on an Ok value\"); %s = (%s).u.err;\n", op, dst, op)
	case "result_unwrap_or":
		op := e.emitOp(fn, rv.Elems[0])
		def := e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    %s = (%s).is_ok ? (%s).u.ok : (%s);\n", dst, op, op, def)
	case "result_coerce":
		op := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    (%s).is_ok = (%s).is_ok; if ((%s).is_ok) (%s).u.ok = (%s).u.ok; else (%s).u.err = (%s).u.err;\n",
			dst, op, op, dst, op, dst, op)
	case "hashmap_new":
		cname := e.cType(rv.Type)
		fmt.Fprintf(out, "    %s = %s_new();\n", dst, cname)
	case "hashmap_insert":
		ht := rv.Elems[0].Type().Elem
		cname := e.cType(ht)
		post := ""
		if dst == "" {
			// The displaced value is unused: still a place for the helper to fill.
			dst = e.nextTmp()
			fmt.Fprintf(out, "    { %s %s;\n", e.cType(rv.Type), dst)
			post = "    }\n"
		}
		tp, tk, tv := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; %s %s = %s; %s *%s = %s_find(%s, %s); if (%s) { (%s).is_some = true; (%s).val = *%s; *%s = %s; } else { *%s_get_or_insert_zero(%s, %s) = %s; (%s).is_some = false; } }\n",
			e.cType(ht.Key), tk, e.emitOp(fn, rv.Elems[1]),
			e.cType(ht.Val), tv, e.emitOp(fn, rv.Elems[2]),
			e.cType(ht.Val), tp, cname, e.emitOp(fn, rv.Elems[0]), tk,
			tp, dst, dst, tp, tp, tv,
			cname, e.emitOp(fn, rv.Elems[0]), tk, tv, dst)
		out.WriteString(post)
	case "hashmap_index":
		ht := rv.Elems[0].Type().Elem
		cname := e.cType(ht)
		fmt.Fprintf(out, "    %s = %s_index(%s, %s);\n", dst, cname, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "hashmap_get":
		ht := rv.Elems[0].Type().Elem
		cname := e.cType(ht)
		tp := e.nextTmp()
		fmt.Fprintf(out, "    { %s *%s = %s_find(%s, %s); if (%s) { (%s).is_some = true; (%s).val = %s; } else { (%s).is_some = false; } }\n",
			e.cType(ht.Val), tp, cname, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), tp, dst, dst, tp, dst)
	case "hashmap_remove":
		ht := rv.Elems[0].Type().Elem
		fmt.Fprintf(out, "    (%s).is_some = %s_remove(%s, %s, &(%s).val);\n", dst, e.cType(ht), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), dst)
	case "hashmap_iter", "hashmap_iter_mut", "hashmap_into_iter", "hashmap_keys", "hashmap_values", "hashmap_values_mut", "hashmap_into_values":
		ht := rv.Elems[0].Type().Elem
		vname := e.cType(rv.Type)
		elemC := e.cType(rv.Type.Elem)
		tm, ti := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; %s = %s_new(); size_t _n = %s->len; size_t *_ord = %s_order(%s);",
			e.cType(rv.Elems[0].Type()), tm, e.emitOp(fn, rv.Elems[0]), dst, vname, tm, e.cType(ht), tm)
		fmt.Fprintf(out, " for (size_t %s = 0; %s < _n; %s++) { size_t _idx = _ord[%s];", ti, ti, ti, ti)
		switch rv.Intrinsic {
		case "hashmap_iter", "hashmap_iter_mut":
			fmt.Fprintf(out, " %s _it = { &%s->ptr[_idx].key, &%s->ptr[_idx].val }; %s_push(&%s, _it);", elemC, tm, tm, vname, dst)
		case "hashmap_into_iter":
			fmt.Fprintf(out, " %s _it = { %s->ptr[_idx].key, %s->ptr[_idx].val }; %s_push(&%s, _it);", elemC, tm, tm, vname, dst)
		case "hashmap_keys":
			fmt.Fprintf(out, " %s_push(&%s, &%s->ptr[_idx].key);", vname, dst, tm)
		case "hashmap_values", "hashmap_values_mut":
			fmt.Fprintf(out, " %s_push(&%s, &%s->ptr[_idx].val);", vname, dst, tm)
		case "hashmap_into_values":
			fmt.Fprintf(out, " %s_push(&%s, %s->ptr[_idx].val);", vname, dst, tm)
		}
		fmt.Fprintf(out, " } free(_ord); }\n")
	case "hashmap_contains_key":
		ht := rv.Elems[0].Type().Elem
		cname := e.cType(ht)
		fmt.Fprintf(out, "    %s = (%s_find(%s, %s) != NULL);\n", dst, cname, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "hashset_new":
		fmt.Fprintf(out, "    %s = %s_new();\n", dst, e.cType(rv.Type))
	case "hashset_insert":
		st := rv.Elems[0].Type().Elem
		if dst != "" {
			fmt.Fprintf(out, "    %s = %s_insert(%s, %s);\n", dst, e.cType(st), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
		} else {
			fmt.Fprintf(out, "    (void)%s_insert(%s, %s);\n", e.cType(st), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
		}
	case "hashset_remove":
		st := rv.Elems[0].Type().Elem
		if dst != "" {
			fmt.Fprintf(out, "    %s = %s_remove(%s, %s);\n", dst, e.cType(st), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
		} else {
			fmt.Fprintf(out, "    (void)%s_remove(%s, %s);\n", e.cType(st), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
		}
	case "hashset_contains":
		st := rv.Elems[0].Type().Elem
		fmt.Fprintf(out, "    %s = %s_contains(%s, %s);\n", dst, e.cType(st), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "hashset_iter", "hashset_into_iter":
		st := rv.Elems[0].Type().Elem
		vname := e.cType(rv.Type)
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { %s *%s = %s; %s = %s_new(); size_t _n = %s->len; size_t *_ord = %s_order(%s);", e.cType(st), ts, e.emitOp(fn, rv.Elems[0]), dst, vname, ts, e.cType(st), ts)
		fmt.Fprintf(out, " for (size_t _i = 0; _i < _n; _i++) {")
		if rv.Intrinsic == "hashset_iter" {
			fmt.Fprintf(out, " %s_push(&%s, &%s->ptr[_ord[_i]]);", vname, dst, ts)
		} else {
			fmt.Fprintf(out, " %s_push(&%s, %s->ptr[_ord[_i]]);", vname, dst, ts)
		}
		fmt.Fprintf(out, " } free(_ord); }\n")
	case "rc_new":
		boxName := "gr_t_" + rv.Type.Mangle()
		fmt.Fprintf(out, "    %s = (%s *)gr_alloc_al(sizeof(%s), _Alignof(%s)); %s->strong = 1; %s->weak = 0; %s->val = %s;\n", dst, boxName, boxName, boxName, dst, dst, dst, e.emitOp(fn, rv.Elems[0]))
	case "rc_clone":
		rop := e.emitOp(fn, rv.Elems[0])
		if t := rv.Elems[0].Type(); t != nil && t.Kind == mir.TyDynTrait {
			// Rc<dyn Trait>: the strong count sits before the value.
			fmt.Fprintf(out, "    %s = %s; if ((%s).vt) __atomic_add_fetch(gr_rc_dyn_strong((%s).data, (%s).vt->align), 1, __ATOMIC_RELAXED);\n", dst, rop, dst, dst, dst)
			break
		}
		fmt.Fprintf(out, "    %s = %s; if (%s) __atomic_add_fetch(&(%s)->strong, 1, __ATOMIC_RELAXED);\n", dst, rop, dst, dst)
	case "rc_as_ptr":
		fmt.Fprintf(out, "    %s = &((%s)->val);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "rc_strong_count":
		rop := e.emitOp(fn, rv.Elems[0])
		if t := rv.Elems[0].Type(); t != nil && (t.Kind == mir.TyDynTrait || t.Kind == mir.TyRef && t.Elem != nil && t.Elem.Kind == mir.TyDynTrait) {
			if t.Kind == mir.TyRef {
				rop = "(*(" + rop + "))"
			}
			fmt.Fprintf(out, "    %s = *gr_rc_dyn_strong((%s).data, (%s).vt->align);\n", dst, rop, rop)
			break
		}
		fmt.Fprintf(out, "    %s = (%s)->strong;\n", dst, rop)
	case "rc_weak_count":
		rop := e.emitOp(fn, rv.Elems[0])
		if t := rv.Elems[0].Type(); t != nil && t.Kind == mir.TyDynTrait {
			fmt.Fprintf(out, "    %s = gr_rc_dyn_strong((%s).data, (%s).vt->align)[1];\n", dst, rop, rop)
			break
		}
		fmt.Fprintf(out, "    %s = (%s)->weak;\n", dst, rop)
	case "rc_is_unique":
		rop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = ((%s)->strong == 1 && (%s)->weak == 0);\n", dst, rop, rop)
	case "rc_downgrade", "weak_clone":
		fmt.Fprintf(out, "    %s = %s; if (%s) __atomic_add_fetch(&(%s)->weak, 1, __ATOMIC_RELAXED);\n", dst, e.emitOp(fn, rv.Elems[0]), dst, dst)
	case "weak_new":
		fmt.Fprintf(out, "    %s = NULL;\n", dst)
	case "weak_upgrade":
		tp := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; if (%s && %s->strong > 0) { __atomic_add_fetch(&%s->strong, 1, __ATOMIC_RELAXED); (%s).is_some = true; (%s).val = %s; } else { (%s).is_some = false; } }\n",
			e.cType(rv.Elems[0].Type()), tp, e.emitOp(fn, rv.Elems[0]), tp, tp, tp, dst, dst, tp, dst)
	case "weak_strong_count":
		rop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (%s) ? (%s)->strong : 0;\n", dst, rop, rop)
	case "weak_weak_count":
		rop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = ((%s) && (%s)->strong > 0) ? (%s)->weak : 0;\n", dst, rop, rop, rop)
	case "weak_release":
		rop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if (%s) __atomic_sub_fetch(&(%s)->weak, 1, __ATOMIC_ACQ_REL);\n", rop, rop)
	case "rc_release":
		rop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (%s) && __atomic_sub_fetch(&(%s)->strong, 1, __ATOMIC_ACQ_REL) == 0;\n", dst, rop, rop)
	case "rc_try_unwrap":
		tp := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; if (%s->strong == 1) { %s->strong = 0; (%s).is_ok = true; (%s).u.ok = %s->val; } else { (%s).is_ok = false; (%s).u.err = %s; } }\n",
			e.cType(rv.Elems[0].Type()), tp, e.emitOp(fn, rv.Elems[0]), tp, tp, dst, dst, tp, dst, dst, tp)
	case "rc_into_inner":
		tp := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; if (%s->strong == 1) { %s->strong = 0; (%s).is_some = true; (%s).val = %s->val; } else { %s->strong--; (%s).is_some = false; } }\n",
			e.cType(rv.Elems[0].Type()), tp, e.emitOp(fn, rv.Elems[0]), tp, tp, dst, dst, tp, tp, dst)
	case "cell_val_ptr":
		fmt.Fprintf(out, "    %s = &((%s)->val);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "hashmap_drop_elems":
		ht := rv.Elems[0].Type().Elem
		parts := strings.SplitN(rv.AggName, "|", 2)
		tm := e.nextTmp()
		fmt.Fprintf(out, "    { %s *%s = %s; size_t _n = %s->len; size_t *_ord = %s_order(%s);", e.cType(ht), tm, e.emitOp(fn, rv.Elems[0]), tm, e.cType(ht), tm)
		fmt.Fprintf(out, " for (size_t _i = 0; _i < _n; _i++) {")
		if parts[0] != "" {
			fmt.Fprintf(out, " %s(&%s->ptr[_ord[_i]].key);", parts[0], tm)
		}
		if len(parts) > 1 && parts[1] != "" {
			fmt.Fprintf(out, " %s(&%s->ptr[_ord[_i]].val);", parts[1], tm)
		}
		fmt.Fprintf(out, " } free(_ord); }\n")
	case "hashset_drop_elems":
		st := rv.Elems[0].Type().Elem
		tm := e.nextTmp()
		fmt.Fprintf(out, "    { %s *%s = %s; size_t _n = %s->len; size_t *_ord = %s_order(%s);", e.cType(st), tm, e.emitOp(fn, rv.Elems[0]), tm, e.cType(st), tm)
		fmt.Fprintf(out, " for (size_t _i = 0; _i < _n; _i++) { %s(&%s->ptr[_ord[_i]]); } free(_ord); }\n", rv.AggName, tm)
	case "refcell_new", "cell_new":
		if rv.Type.Kind == mir.TyRefCell {
			fmt.Fprintf(out, "    (%s).flag = 0;\n", dst)
		}
		fmt.Fprintf(out, "    (%s).val = %s;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "refcell_borrow_guard", "refcell_borrow_mut_guard":
		cp := e.nextTmp()
		cellC := e.cType(rv.Elems[0].Type().Elem)
		if rv.Intrinsic == "refcell_borrow_guard" {
			fmt.Fprintf(out, "    { %s *%s = %s; if (%s->flag < 0) gr_panic_str(gr_str_lit(\"already mutably borrowed: BorrowError\", 36)); %s->flag++; %s = &%s->val; }\n", cellC, cp, e.emitOp(fn, rv.Elems[0]), cp, cp, dst, cp)
		} else {
			fmt.Fprintf(out, "    { %s *%s = %s; if (%s->flag != 0) gr_panic_str(gr_str_lit(\"already borrowed: BorrowMutError\", 32)); %s->flag = -1; %s = &%s->val; }\n", cellC, cp, e.emitOp(fn, rv.Elems[0]), cp, cp, dst, cp)
		}
	case "refcell_try_borrow":
		cp := e.nextTmp()
		fmt.Fprintf(out, "    { %s *%s = %s; if (%s->flag < 0) { (%s).is_ok = false; } else { %s->flag++; (%s).is_ok = true; (%s).u.ok = &%s->val; } }\n", e.cType(rv.Elems[0].Type().Elem), cp, e.emitOp(fn, rv.Elems[0]), cp, dst, cp, dst, dst, cp)
	case "refcell_try_borrow_mut":
		cp := e.nextTmp()
		fmt.Fprintf(out, "    { %s *%s = %s; if (%s->flag != 0) { (%s).is_ok = false; } else { %s->flag = -1; (%s).is_ok = true; (%s).u.ok = &%s->val; } }\n", e.cType(rv.Elems[0].Type().Elem), cp, e.emitOp(fn, rv.Elems[0]), cp, dst, cp, dst, dst, cp)
	case "refcell_assert_free":
		fmt.Fprintf(out, "    if ((%s)->flag != 0) gr_panic_str(gr_str_lit(\"already borrowed: BorrowMutError\", 32));\n", e.emitOp(fn, rv.Elems[0]))
	case "refcell_guard_release":
		// The guard is a pointer to the value inside its RefCell: the borrow
		// flag sits just before it.
		gt := rv.Elems[0].Type().Elem
		cellC := e.cType(&mir.Type{Kind: mir.TyRefCell, Elem: gt.Elem})
		gp, cp := e.nextTmp(), e.nextTmp()
		release := fmt.Sprintf("if (%s->flag > 0) %s->flag--;", cp, cp)
		if gt.Mut {
			release = fmt.Sprintf("if (%s->flag < 0) %s->flag = 0;", cp, cp)
		}
		fmt.Fprintf(out, "    { %s *%s = %s; if (*%s) { %s *%s = (%s *)((char *)*%s - offsetof(%s, val)); %s *%s = NULL; } }\n", e.cType(gt), gp, e.emitOp(fn, rv.Elems[0]), gp, cellC, cp, cellC, gp, cellC, release, gp)
	case "refcell_borrow", "refcell_borrow_mut":
		fmt.Fprintf(out, "    %s = &((%s)->val);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "cell_get":
		fmt.Fprintf(out, "    %s = (%s)->val;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "cell_set":
		fmt.Fprintf(out, "    (%s)->val = %s;\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "cell_into_inner":
		fmt.Fprintf(out, "    %s = (%s).val;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "path_exists":
		fmt.Fprintf(out, "    %s = gr_path_exists(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "cmd_new":
		fmt.Fprintf(out, "    %s = gr_cmd_new(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "cmd_arg":
		fmt.Fprintf(out, "    gr_cmd_arg(*(%s), %s);\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "cmd_env":
		fmt.Fprintf(out, "    gr_cmd_env(*(%s), %s, %s);\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2]))
	case "cmd_cwd":
		fmt.Fprintf(out, "    gr_cmd_cwd(*(%s), %s);\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "cmd_output":
		tc, ts, top, tol, tep, tel := e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_cmd %s = *(%s); int32_t %s = -1; uint8_t *%s = NULL, *%s = NULL; size_t %s = 0, %s = 0; if (gr_cmd_exec_capture(%s, true, &%s, &%s, &%s, &%s, &%s)) { (%s).is_ok = true; (%s).u.ok.f_status = %s; (%s).u.ok.f_stdout.ptr = %s; (%s).u.ok.f_stdout.len = %s; (%s).u.ok.f_stdout.cap = %s; (%s).u.ok.f_stderr.ptr = %s; (%s).u.ok.f_stderr.len = %s; (%s).u.ok.f_stderr.cap = %s; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"command failed\", 14)); } }\n",
			tc, e.emitOp(fn, rv.Elems[0]), ts, top, tep, tol, tel, tc, ts, top, tol, tep, tel,
			dst, dst, ts, dst, top, dst, tol, dst, tol, dst, tep, dst, tel, dst, tel, dst, dst)
	case "cmd_status":
		tc, ts := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_cmd %s = *(%s); int32_t %s = -1; if (gr_cmd_exec_capture(%s, false, &%s, NULL, NULL, NULL, NULL)) { (%s).is_ok = true; (%s).u.ok = %s; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"command failed\", 14)); } }\n",
			tc, e.emitOp(fn, rv.Elems[0]), ts, tc, ts, dst, dst, ts, dst, dst)
	case "exitstatus_success":
		fmt.Fprintf(out, "    %s = ((%s) == 0);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "exitstatus_code":
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { int32_t %s = %s; if (%s >= 0) { (%s).is_some = true; (%s).val = %s; } else { (%s).is_some = false; } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), ts, dst, dst, ts, dst)
	case "fs_exists":
		fmt.Fprintf(out, "    (%s).is_ok = true; (%s).u.ok = gr_path_exists(%s);\n", dst, dst, e.emitOp(fn, rv.Elems[0]))
	case "fs_read_to_string":
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { gr_string %s; if (gr_fs_read_all(%s, &%s)) { (%s).is_ok = true; (%s).u.ok = %s; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"read failed\", 11)); } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), ts, dst, dst, ts, dst, dst)
	case "fs_read":
		ts := e.nextTmp()
		vname := e.cType(rv.Type.Ok)
		fmt.Fprintf(out, "    { gr_string %s; if (gr_fs_read_all(%s, &%s)) { (%s).is_ok = true; (%s).u.ok = %s_with_cap(%s.len); if (%s.len > 0) memcpy((%s).u.ok.ptr, %s.ptr, %s.len); (%s).u.ok.len = %s.len; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"read failed\", 11)); } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), ts, dst, dst, vname, ts, ts, dst, ts, ts, dst, ts, dst, dst)
	case "fs_write":
		fmt.Fprintf(out, "    if (gr_fs_write_all(%s, %s)) { (%s).is_ok = true; (%s).u.ok = 0; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"write failed\", 12)); }\n",
			e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), dst, dst, dst, dst)
	case "fs_create_dir":
		fmt.Fprintf(out, "    if (gr_fs_create_dir(%s)) { (%s).is_ok = true; (%s).u.ok = 0; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"create_dir failed\", 17)); }\n",
			e.emitOp(fn, rv.Elems[0]), dst, dst, dst, dst)
	case "fs_create_dir_all":
		fmt.Fprintf(out, "    if (gr_fs_create_dir_all(%s)) { (%s).is_ok = true; (%s).u.ok = 0; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"create_dir_all failed\", 21)); }\n",
			e.emitOp(fn, rv.Elems[0]), dst, dst, dst, dst)
	case "fs_remove_file":
		fmt.Fprintf(out, "    if (gr_fs_remove_file(%s)) { (%s).is_ok = true; (%s).u.ok = 0; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"remove_file failed\", 18)); }\n",
			e.emitOp(fn, rv.Elems[0]), dst, dst, dst, dst)
	case "fs_remove_dir":
		fmt.Fprintf(out, "    if (gr_fs_remove_dir(%s)) { (%s).is_ok = true; (%s).u.ok = 0; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"remove_dir failed\", 17)); }\n",
			e.emitOp(fn, rv.Elems[0]), dst, dst, dst, dst)
	case "fs_remove_dir_all":
		fmt.Fprintf(out, "    if (gr_fs_remove_dir_all(%s)) { (%s).is_ok = true; (%s).u.ok = 0; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"remove_dir_all failed\", 21)); }\n",
			e.emitOp(fn, rv.Elems[0]), dst, dst, dst, dst)
	case "str_matches", "str_rmatches", "str_match_indices", "str_rmatch_indices", "str_rsplit_pat":
		// pattern (char or str) -> start offsets of its non-overlapping matches
		ts, tp, tpos, tn := e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp()
		vname := e.cType(rv.Type)
		rev := "false"
		if rv.Intrinsic == "str_rmatches" || rv.Intrinsic == "str_rmatch_indices" || rv.Intrinsic == "str_rsplit_pat" {
			rev = "true"
		}
		pat := e.emitOp(fn, rv.Elems[1])
		patInit := fmt.Sprintf("gr_str %s = %s;", tp, pat)
		if t := rv.Elems[1].Type(); t != nil && t.Kind == mir.TyChar {
			patInit = fmt.Sprintf("char _pb[4]; gr_str %s = gr_char_pat((uint32_t)(%s), _pb);", tp, pat)
		}
		fmt.Fprintf(out, "    { gr_str %s = %s; %s size_t *%s = (size_t *)malloc((%s.len + 2) * sizeof(size_t)); size_t %s = gr_str_match_pos(%s, %s, %s, %s); %s = %s_new();\n", ts, e.emitOp(fn, rv.Elems[0]), patInit, tpos, ts, tn, ts, tp, rev, tpos, dst, vname)
		switch rv.Intrinsic {
		case "str_matches", "str_rmatches":
			fmt.Fprintf(out, "      for (size_t _k = 0; _k < %s; _k++) %s_push(&%s, gr_str_lit(%s.ptr + %s[_k], %s.len));\n", tn, vname, dst, ts, tpos, tp)
		case "str_match_indices", "str_rmatch_indices":
			fmt.Fprintf(out, "      for (size_t _k = 0; _k < %s; _k++) { %s _t; _t.f0 = %s[_k]; _t.f1 = gr_str_lit(%s.ptr + %s[_k], %s.len); %s_push(&%s, _t); }\n", tn, e.cType(rv.Type.Elem), tpos, ts, tpos, tp, vname, dst)
		default:
			// rsplit: the pieces between matches found right to left
			fmt.Fprintf(out, "      size_t _end = %s.len; for (size_t _k = 0; _k < %s; _k++) { size_t _st = %s[_k] + %s.len; %s_push(&%s, gr_str_lit(%s.ptr + _st, _end - _st)); _end = %s[_k]; } %s_push(&%s, gr_str_lit(%s.ptr, _end));\n", ts, tn, tpos, tp, vname, dst, ts, tpos, vname, dst, ts)
		}
		fmt.Fprintf(out, "      free(%s); }\n", tpos)
	case "string_drain":
		ts, tl, th := e.nextTmp(), e.nextTmp(), e.nextTmp()
		vname := e.cType(rv.Type)
		fmt.Fprintf(out, "    { gr_string *%s = %s; size_t %s = (size_t)(%s), %s = (size_t)(%s); gr_str_slice_check(%s->ptr, %s, %s, %s->len); %s = %s_new(); for (size_t _i = %s; _i < %s; ) { size_t _st; uint32_t _cp = gr_utf8_decode(%s->ptr, %s->len, _i, &_st); _i += _st; %s_push(&%s, _cp); } memmove(%s->ptr + %s, %s->ptr + %s, %s->len - %s); %s->len -= %s - %s; if (%s->ptr) %s->ptr[%s->len] = '\\0'; }\n",
			ts, e.emitOp(fn, rv.Elems[0]), tl, e.emitOp(fn, rv.Elems[1]), th, e.emitOp(fn, rv.Elems[2]),
			ts, tl, th, ts, dst, vname, tl, th, ts, ts, vname, dst,
			ts, tl, ts, th, ts, th, ts, th, tl, ts, ts, ts)
	case "str_split_char":
		ts, tc, ti, tstart := e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp()
		vname := e.cType(rv.Type)
		fmt.Fprintf(out, "    { gr_str %s = %s; uint32_t %s = (uint32_t)(%s); char _cb[4]; size_t _cl = 0; if (%s < 0x80) { _cb[0]=(char)%s; _cl=1; } else if (%s < 0x800) { _cb[0]=(char)(0xC0|(%s>>6)); _cb[1]=(char)(0x80|(%s&0x3F)); _cl=2; } else if (%s < 0x10000) { _cb[0]=(char)(0xE0|(%s>>12)); _cb[1]=(char)(0x80|((%s>>6)&0x3F)); _cb[2]=(char)(0x80|(%s&0x3F)); _cl=3; } else { _cb[0]=(char)(0xF0|(%s>>18)); _cb[1]=(char)(0x80|((%s>>12)&0x3F)); _cb[2]=(char)(0x80|((%s>>6)&0x3F)); _cb[3]=(char)(0x80|(%s&0x3F)); _cl=4; } %s = %s_new(); size_t %s = 0; for (size_t %s = 0; %s + _cl <= %s.len; ) { if (memcmp(%s.ptr + %s, _cb, _cl) == 0) { %s_push(&%s, gr_str_lit(%s.ptr + %s, %s - %s)); %s += _cl; %s = %s; } else { %s++; } } %s_push(&%s, gr_str_lit(%s.ptr + %s, %s.len - %s)); }\n",
			ts, e.emitOp(fn, rv.Elems[0]), tc, e.emitOp(fn, rv.Elems[1]),
			tc, tc, tc, tc, tc, tc, tc, tc, tc, tc, tc, tc, tc,
			dst, vname, tstart, ti, ti, ts, ts, ti, vname, dst, ts, tstart, ti, tstart, ti, tstart, ti, ti,
			vname, dst, ts, tstart, ts, tstart)
	case "str_split_str":
		ts, tp, ti, tstart := e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp()
		vname := e.cType(rv.Type)
		fmt.Fprintf(out, "    { gr_str %s = %s; gr_str %s = %s; %s = %s_new(); if (%s.len == 0) { %s_push(&%s, gr_str_lit(\"\", 0)); for (size_t %s = 0; %s < %s.len; %s++) %s_push(&%s, gr_str_lit(%s.ptr + %s, 1)); %s_push(&%s, gr_str_lit(\"\", 0)); } else { size_t %s = 0; for (size_t %s = 0; %s + %s.len <= %s.len; ) { if (memcmp(%s.ptr + %s, %s.ptr, %s.len) == 0) { %s_push(&%s, gr_str_lit(%s.ptr + %s, %s - %s)); %s += %s.len; %s = %s; } else { %s++; } } %s_push(&%s, gr_str_lit(%s.ptr + %s, %s.len - %s)); } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), tp, e.emitOp(fn, rv.Elems[1]), dst, vname, tp,
			vname, dst, ti, ti, ts, ti, vname, dst, ts, ti, vname, dst,
			tstart, ti, ti, tp, ts, ts, ti, tp, tp, vname, dst, ts, tstart, ti, tstart, ti, tp, tstart, ti, ti,
			vname, dst, ts, tstart, ts, tstart)
	case "str_split_drop_empty_last":
		v := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s)->len > 0 && (%s)->ptr[(%s)->len - 1].len == 0) (%s)->len--;\n", v, v, v, v)
	case "str_split_drop_empty_first":
		v := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s)->len > 0 && (%s)->ptr[0].len == 0) { memmove((%s)->ptr, (%s)->ptr + 1, ((%s)->len - 1) * sizeof((%s)->ptr[0])); (%s)->len--; }\n", v, v, v, v, v, v, v)
	case "str_split_inclusive_fix":
		// each piece but the last extends over the terminator that ended it; an empty last piece drops.
		v, p := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		patLen := fmt.Sprintf("(%s).len", p)
		if t := rv.Elems[1].Type(); t != nil && t.Kind == mir.TyChar {
			patLen = fmt.Sprintf("(((uint32_t)(%s)) < 0x80 ? 1 : ((uint32_t)(%s)) < 0x800 ? 2 : ((uint32_t)(%s)) < 0x10000 ? 3 : 4)", p, p, p)
		}
		fmt.Fprintf(out, "    { size_t _pl = %s; for (size_t _i = 0; _i + 1 < (%s)->len; _i++) (%s)->ptr[_i].len += _pl; if ((%s)->len > 0 && (%s)->ptr[(%s)->len - 1].len == 0) (%s)->len--; }\n", patLen, v, v, v, v, v, v)
	case "str_splitn_fold":
		// parts past n merge into part n-1: a view up to the end of s.
		s, v, n := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2])
		fmt.Fprintf(out, "    { size_t _n = (size_t)(%s); if (_n == 0) (%s)->len = 0; else if ((%s)->len > _n) { size_t _off = (size_t)((%s)->ptr[_n - 1].ptr - (%s).ptr); (%s)->ptr[_n - 1] = gr_str_lit((%s).ptr + _off, (%s).len - _off); (%s)->len = _n; } }\n",
			n, v, v, v, s, v, s, s, v)
	case "str_rsplitn_fold":
		// From the right: the first len-n+1 parts merge into one view from
		// the start of s; the result lists parts right to left.
		s, v, n := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2])
		fmt.Fprintf(out, "    { size_t _n = (size_t)(%s); if (_n == 0) (%s)->len = 0; else { if ((%s)->len > _n) { size_t _k = (%s)->len - _n; size_t _end = (size_t)((%s)->ptr[_k].ptr + (%s)->ptr[_k].len - (%s).ptr); (%s)->ptr[_k] = gr_str_lit((%s).ptr, _end); memmove((%s)->ptr, (%s)->ptr + _k, _n * sizeof((%s)->ptr[0])); (%s)->len = _n; } for (size_t _i = 0, _j = (%s)->len; _j > 0 && _i < _j - 1; _i++, _j--) { gr_str _t = (%s)->ptr[_i]; (%s)->ptr[_i] = (%s)->ptr[_j - 1]; (%s)->ptr[_j - 1] = _t; } } }\n",
			n, v, v, v, v, v, s, v, s, v, v, v, v, v, v, v, v, v)
	case "str_split_whitespace", "str_split_ascii_whitespace":
		ts := e.nextTmp()
		vname := e.cType(rv.Type)
		uni := "true"
		if rv.Intrinsic == "str_split_ascii_whitespace" {
			uni = "false"
		}
		fmt.Fprintf(out, "    { gr_str %s = %s; %s = %s_new(); size_t _i = 0, _st = 0; bool _in = false; while (_i < %s.len) { size_t _w; bool _ws = gr_ws_at(%s.ptr, %s.len, _i, &_w, %s); if (_ws) { if (_in) { %s_push(&%s, gr_str_lit(%s.ptr + _st, _i - _st)); _in = false; } } else if (!_in) { _st = _i; _in = true; } _i += _w; } if (_in) %s_push(&%s, gr_str_lit(%s.ptr + _st, %s.len - _st)); }\n",
			ts, e.emitOp(fn, rv.Elems[0]), dst, vname, ts, ts, ts, uni, vname, dst, ts, vname, dst, ts, ts)
	case "str_lines":
		ts, ti, tstart := e.nextTmp(), e.nextTmp(), e.nextTmp()
		vname := e.cType(rv.Type)
		fmt.Fprintf(out, "    { gr_str %s = %s; %s = %s_new(); size_t %s = 0; for (size_t %s = 0; %s < %s.len; %s++) { if (%s.ptr[%s] == '\\n') { size_t _end = %s; if (_end > %s && %s.ptr[_end-1] == '\\r') _end--; %s_push(&%s, gr_str_lit(%s.ptr + %s, _end - %s)); %s = %s + 1; } } if (%s < %s.len) %s_push(&%s, gr_str_lit(%s.ptr + %s, %s.len - %s)); }\n",
			ts, e.emitOp(fn, rv.Elems[0]), dst, vname, tstart, ti, ti, ts, ti, ts, ti, ti, tstart, ts, vname, dst, ts, tstart, tstart, tstart, ti, tstart, ts, vname, dst, ts, tstart, ts, tstart)
	case "str_encode_utf16":
		ts := e.nextTmp()
		vname := e.cType(rv.Type)
		fmt.Fprintf(out, "    { gr_str %s = %s; %s = %s_new(); for (size_t _i = 0; _i < %s.len; ) { size_t _st; uint32_t _cp = gr_utf8_decode(%s.ptr, %s.len, _i, &_st); _i += _st; if (_cp >= 0x10000u) { _cp -= 0x10000u; %s_push(&%s, (uint16_t)(0xD800u + (_cp >> 10))); %s_push(&%s, (uint16_t)(0xDC00u + (_cp & 0x3FFu))); } else { %s_push(&%s, (uint16_t)_cp); } } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), dst, vname, ts, ts, ts, vname, dst, vname, dst, vname, dst)
	case "str_chars":
		ts, ti := e.nextTmp(), e.nextTmp()
		vname := e.cType(rv.Type)
		fmt.Fprintf(out, "    { gr_str %s = %s; %s = %s_new(); for (size_t %s = 0; %s < %s.len; ) { uint8_t _b = (uint8_t)%s.ptr[%s]; uint32_t _cp = _b; size_t _step = 1; if ((_b & 0xE0) == 0xC0 && %s+1 < %s.len) { _cp = ((_b & 0x1F) << 6) | ((uint8_t)%s.ptr[%s+1] & 0x3F); _step = 2; } else if ((_b & 0xF0) == 0xE0 && %s+2 < %s.len) { _cp = ((_b & 0x0F) << 12) | (((uint8_t)%s.ptr[%s+1] & 0x3F) << 6) | ((uint8_t)%s.ptr[%s+2] & 0x3F); _step = 3; } else if ((_b & 0xF8) == 0xF0 && %s+3 < %s.len) { _cp = ((_b & 0x07) << 18) | (((uint8_t)%s.ptr[%s+1] & 0x3F) << 12) | (((uint8_t)%s.ptr[%s+2] & 0x3F) << 6) | ((uint8_t)%s.ptr[%s+3] & 0x3F); _step = 4; } %s_push(&%s, _cp); %s += _step; } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), dst, vname, ti, ti, ts, ts, ti, ti, ts, ts, ti, ti, ts, ts, ti, ts, ti, ti, ts, ts, ti, ts, ti, ts, ti, vname, dst, ti)
	case "str_bytes":
		ts, ti := e.nextTmp(), e.nextTmp()
		vname := e.cType(rv.Type)
		fmt.Fprintf(out, "    { gr_str %s = %s; %s = %s_new(); for (size_t %s = 0; %s < %s.len; %s++) { %s_push(&%s, (uint8_t)%s.ptr[%s]); } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), dst, vname, ti, ti, ts, ti, vname, dst, ts, ti)
	case "str_char_indices":
		ts, ti := e.nextTmp(), e.nextTmp()
		vname := e.cType(rv.Type)
		elemC := e.cType(rv.Type.Elem)
		fmt.Fprintf(out, "    { gr_str %s = %s; %s = %s_new(); for (size_t %s = 0; %s < %s.len; ) { uint8_t _b = (uint8_t)%s.ptr[%s]; uint32_t _cp = _b; size_t _step = 1; if ((_b & 0xE0) == 0xC0 && %s+1 < %s.len) { _cp = ((_b & 0x1F) << 6) | ((uint8_t)%s.ptr[%s+1] & 0x3F); _step = 2; } else if ((_b & 0xF0) == 0xE0 && %s+2 < %s.len) { _cp = ((_b & 0x0F) << 12) | (((uint8_t)%s.ptr[%s+1] & 0x3F) << 6) | ((uint8_t)%s.ptr[%s+2] & 0x3F); _step = 3; } else if ((_b & 0xF8) == 0xF0 && %s+3 < %s.len) { _cp = ((_b & 0x07) << 18) | (((uint8_t)%s.ptr[%s+1] & 0x3F) << 12) | (((uint8_t)%s.ptr[%s+2] & 0x3F) << 6) | ((uint8_t)%s.ptr[%s+3] & 0x3F); _step = 4; } %s _ci = { %s, _cp }; %s_push(&%s, _ci); %s += _step; } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), dst, vname, ti, ti, ts, ts, ti, ti, ts, ts, ti, ti, ts, ts, ti, ts, ti, ti, ts, ts, ti, ts, ti, ts, ti, elemC, ti, vname, dst, ti)
	case "chars_as_string":
		// Chars (Vec<char>) or CharIndices (Vec<(usize, char)>): the rest.
		tv, ti := e.nextTmp(), e.nextTmp()
		field := ""
		if et := rv.Elems[0].Type(); et != nil && et.Elem != nil && et.Elem.Kind == mir.TyTuple {
			field = ".f1"
		}
		fmt.Fprintf(out, "    { %s %s = %s; %s = gr_string_new(); for (size_t %s = 0; %s < %s.len; %s++) { gr_string_push_char(&%s, %s.ptr[%s]%s); } }\n",
			e.cType(rv.Elems[0].Type()), tv, e.emitOp(fn, rv.Elems[0]), dst, ti, ti, tv, ti, dst, tv, ti, field)
	case "char_escape_debug", "char_escape_default", "char_escape_unicode", "str_escape_debug", "str_escape_default", "str_escape_unicode":
		e.emitEscape(out, fn, dst, rv)
	case "str_find_str":
		ts, tp, ti := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; gr_str %s = %s; (%s).is_some = false; if (%s.len == 0) { (%s).is_some = true; (%s).val = 0; } else if (%s.len <= %s.len) { for (size_t %s = 0; %s + %s.len <= %s.len; %s++) { if (memcmp(%s.ptr + %s, %s.ptr, %s.len) == 0) { (%s).is_some = true; (%s).val = %s; break; } } } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), tp, e.emitOp(fn, rv.Elems[1]), dst, tp, dst, dst, tp, ts, ti, ti, tp, ts, ti, ts, ti, tp, tp, dst, dst, ti)
	case "str_rfind_str":
		ts, tp, ti := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; gr_str %s = %s; (%s).is_some = false; if (%s.len == 0) { (%s).is_some = true; (%s).val = %s.len; } else if (%s.len <= %s.len) { for (size_t %s = %s.len - %s.len + 1; %s > 0; %s--) { size_t _p = %s - 1; if (memcmp(%s.ptr + _p, %s.ptr, %s.len) == 0) { (%s).is_some = true; (%s).val = _p; break; } } } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), tp, e.emitOp(fn, rv.Elems[1]), dst, tp, dst, dst, ts, tp, ts, ti, ts, tp, ti, ti, ti, ts, tp, tp, dst, dst)
	case "str_find_char", "str_rfind_char":
		fnm := "gr_str_find_char"
		if rv.Intrinsic == "str_rfind_char" {
			fnm = "gr_str_rfind_char"
		}
		fmt.Fprintf(out, "    { size_t _p = %s(%s, (uint32_t)(%s)); if (_p == (size_t)-1) { (%s).is_some = false; } else { (%s).is_some = true; (%s).val = _p; } }\n",
			fnm, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), dst, dst, dst)
	case "str_contains":
		fmt.Fprintf(out, "    %s = gr_str_contains(%s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "str_starts_with":
		fmt.Fprintf(out, "    %s = gr_str_starts_with(%s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "str_ends_with":
		fmt.Fprintf(out, "    %s = gr_str_ends_with(%s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "str_is_char_boundary":
		ts, ti := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; size_t %s = %s; %s = (%s == 0 || %s == %s.len || (%s < %s.len && ((uint8_t)%s.ptr[%s] & 0xC0) != 0x80)); }\n",
			ts, e.emitOp(fn, rv.Elems[0]), ti, e.emitOp(fn, rv.Elems[1]), dst, ti, ti, ts, ti, ts, ts, ti)
	case "str_get_range", "str_get_range_inclusive":
		ts, tlo, thi := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; size_t %s = %s; ", ts, e.emitOp(fn, rv.Elems[0]), tlo, e.emitOp(fn, rv.Elems[1]))
		if len(rv.Elems) >= 3 {
			if rv.Intrinsic == "str_get_range_inclusive" {
				fmt.Fprintf(out, "size_t %s = (%s) + 1; ", thi, e.emitOp(fn, rv.Elems[2]))
			} else {
				fmt.Fprintf(out, "size_t %s = %s; ", thi, e.emitOp(fn, rv.Elems[2]))
			}
		} else {
			fmt.Fprintf(out, "size_t %s = %s.len; ", thi, ts)
		}
		fmt.Fprintf(out, "if (%s <= %s && %s <= %s.len && (%s == %s.len || ((uint8_t)%s.ptr[%s] & 0xC0) != 0x80) && (%s == %s.len || ((uint8_t)%s.ptr[%s] & 0xC0) != 0x80)) { (%s).is_some = true; (%s).val = (gr_str){ %s.ptr + %s, %s - %s }; } else { (%s).is_some = false; } }\n",
			tlo, thi, thi, ts, tlo, ts, ts, tlo, thi, ts, ts, thi, dst, dst, ts, tlo, thi, tlo, dst)
	case "str_strip_prefix":
		ts, tp := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s, %s = %s; if (gr_str_starts_with(%s, %s)) { (%s).is_some = true; (%s).val = (gr_str){ %s.ptr + %s.len, %s.len - %s.len }; } else { (%s).is_some = false; } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), tp, e.emitOp(fn, rv.Elems[1]), ts, tp, dst, dst, ts, tp, ts, tp, dst)
	case "str_strip_suffix":
		ts, tp := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s, %s = %s; if (gr_str_ends_with(%s, %s)) { (%s).is_some = true; (%s).val = (gr_str){ %s.ptr, %s.len - %s.len }; } else { (%s).is_some = false; } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), tp, e.emitOp(fn, rv.Elems[1]), ts, tp, dst, dst, ts, ts, tp, dst)
	case "str_strip_prefix_char", "str_strip_suffix_char":
		ts, tc, tb, tl := e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp()
		fnCmp := "gr_str_starts_with"
		if rv.Intrinsic == "str_strip_suffix_char" {
			fnCmp = "gr_str_ends_with"
		}
		fmt.Fprintf(out, "    { gr_str %s = %s; uint32_t %s = (uint32_t)(%s); char %s[4]; size_t %s = 0; "+
			"if (%s < 0x80) { %s[0] = (char)%s; %s = 1; } "+
			"else if (%s < 0x800) { %s[0] = (char)(0xC0 | (%s >> 6)); %s[1] = (char)(0x80 | (%s & 0x3F)); %s = 2; } "+
			"else if (%s < 0x10000) { %s[0] = (char)(0xE0 | (%s >> 12)); %s[1] = (char)(0x80 | ((%s >> 6) & 0x3F)); %s[2] = (char)(0x80 | (%s & 0x3F)); %s = 3; } "+
			"else { %s[0] = (char)(0xF0 | (%s >> 18)); %s[1] = (char)(0x80 | ((%s >> 12) & 0x3F)); %s[2] = (char)(0x80 | ((%s >> 6) & 0x3F)); %s[3] = (char)(0x80 | (%s & 0x3F)); %s = 4; } "+
			"gr_str _p = { %s, %s }; if (%s(%s, _p)) { (%s).is_some = true; (%s).val = (gr_str){ %s.ptr + %s, %s.len - %s }; } else { (%s).is_some = false; } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), tc, e.emitOp(fn, rv.Elems[1]), tb, tl,
			tc, tb, tc, tl,
			tc, tb, tc, tb, tc, tl,
			tc, tb, tc, tb, tc, tb, tc, tl,
			tb, tc, tb, tc, tb, tc, tb, tc, tl,
			tb, tl, fnCmp, ts, dst, dst, ts, func() string {
				if rv.Intrinsic == "str_strip_prefix_char" {
					return tl
				}
				return "0"
			}(), ts, tl, dst)
	case "str_trim_end_char":
		fmt.Fprintf(out, "    %s = gr_str_trim_end_char(%s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "str_trim_start_char":
		fmt.Fprintf(out, "    %s = gr_str_trim_start_char(%s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "str_trim_end_str":
		fmt.Fprintf(out, "    %s = gr_str_trim_end_str(%s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "str_trim_start_str":
		fmt.Fprintf(out, "    %s = gr_str_trim_start_str(%s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "str_replace":
		fmt.Fprintf(out, "    %s = gr_str_replace(%s, %s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2]))
	case "str_replacen":
		fmt.Fprintf(out, "    %s = gr_str_replacen(%s, %s, %s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2]), e.emitOp(fn, rv.Elems[3]))
	case "char_to_digit":
		a := e.emitOp(fn, rv.Elems[0])
		r := e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); uint32_t _rad = (uint32_t)(%s); if (_rad < 2 || _rad > 36) gr_panic(\"to_digit: radix out of range\"); uint32_t _d = 99; if (_c >= '0' && _c <= '9') _d = _c - '0'; else if (_c >= 'a' && _c <= 'z') _d = _c - 'a' + 10; else if (_c >= 'A' && _c <= 'Z') _d = _c - 'A' + 10; if (_d < _rad) { (%s).is_some = true; (%s).val = _d; } else { (%s).is_some = false; } }\n", a, r, dst, dst, dst)
	case "char_is_digit":
		a := e.emitOp(fn, rv.Elems[0])
		r := e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); uint32_t _rad = (uint32_t)(%s); if (_rad < 2 || _rad > 36) gr_panic(\"is_digit: radix out of range\"); uint32_t _d = 99; if (_c >= '0' && _c <= '9') _d = _c - '0'; else if (_c >= 'a' && _c <= 'z') _d = _c - 'a' + 10; else if (_c >= 'A' && _c <= 'Z') _d = _c - 'A' + 10; %s = (_d < _rad); }\n", a, r, dst)
	case "bytes_is_ascii":
		a := e.emitOp(fn, rv.Elems[0])
		ts, ti := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; bool _ok = true; for (size_t %s = 0; %s < %s.len; %s++) { if (%s.ptr[%s] > 0x7Fu) { _ok = false; break; } } %s = _ok; }\n",
			e.cType(rv.Elems[0].Type()), ts, a, ti, ti, ts, ti, ts, ti, dst)
	case "char_is_ascii":
		fmt.Fprintf(out, "    %s = ((uint32_t)(%s) <= 0x7Fu);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "char_from_digit":
		fmt.Fprintf(out, "    { uint32_t _n = (uint32_t)(%s), _r = (uint32_t)(%s); if (_r > 36) gr_panic(\"from_digit: radix is too high (maximum 36)\"); if (_n < _r) { (%s).is_some = true; (%s).val = _n < 10 ? '0' + _n : 'a' + (_n - 10); } else { (%s).is_some = false; } }\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), dst, dst, dst)
	case "char_is_alphabetic", "char_is_alphanumeric", "char_is_numeric", "char_is_whitespace", "char_is_uppercase", "char_is_lowercase":
		e.ensureUnicode()
		fmt.Fprintf(out, "    %s = gr_uc_%s((uint32_t)(%s));\n", dst, strings.TrimPrefix(rv.Intrinsic, "char_is_"), e.emitOp(fn, rv.Elems[0]))
	case "char_is_control", "char_is_ascii_alphabetic", "char_is_ascii_alphanumeric", "char_is_ascii_digit", "char_is_ascii_hexdigit",
		"char_is_ascii_octdigit", "char_is_ascii_whitespace", "char_is_ascii_uppercase", "char_is_ascii_lowercase",
		"char_is_ascii_punctuation", "char_is_ascii_graphic", "char_is_ascii_control":
		var cond string
		switch rv.Intrinsic {
		case "char_is_control":
			cond = "_c < 0x20u || (_c >= 0x7Fu && _c < 0xA0u)"
		case "char_is_ascii_alphabetic":
			cond = "(_c >= 'a' && _c <= 'z') || (_c >= 'A' && _c <= 'Z')"
		case "char_is_ascii_alphanumeric":
			cond = "(_c >= 'a' && _c <= 'z') || (_c >= 'A' && _c <= 'Z') || (_c >= '0' && _c <= '9')"
		case "char_is_ascii_digit":
			cond = "_c >= '0' && _c <= '9'"
		case "char_is_ascii_hexdigit":
			cond = "(_c >= '0' && _c <= '9') || (_c >= 'a' && _c <= 'f') || (_c >= 'A' && _c <= 'F')"
		case "char_is_ascii_octdigit":
			cond = "_c >= '0' && _c <= '7'"
		case "char_is_ascii_whitespace":
			cond = "_c == ' ' || _c == '\\t' || _c == '\\n' || _c == '\\r' || _c == '\\x0c'"
		case "char_is_ascii_uppercase":
			cond = "_c >= 'A' && _c <= 'Z'"
		case "char_is_ascii_lowercase":
			cond = "_c >= 'a' && _c <= 'z'"
		case "char_is_ascii_punctuation":
			cond = "(_c >= 33u && _c <= 47u) || (_c >= 58u && _c <= 64u) || (_c >= 91u && _c <= 96u) || (_c >= 123u && _c <= 126u)"
		case "char_is_ascii_graphic":
			cond = "_c >= 33u && _c <= 126u"
		default: // char_is_ascii_control
			cond = "_c < 32u || _c == 127u"
		}
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s = (%s); }\n", e.emitOp(fn, rv.Elems[0]), dst, cond)
	case "char_to_uppercase", "char_to_lowercase":
		e.ensureUnicode()
		vname := e.cType(rv.Type)
		fmt.Fprintf(out, "    { uint32_t _m[3]; size_t _n = gr_uc_case((uint32_t)(%s), %d, _m); %s = %s_new(); for (size_t _i = 0; _i < _n; _i++) %s_push(&%s, _m[_i]); }\n",
			e.emitOp(fn, rv.Elems[0]), boolInt(rv.Intrinsic == "char_to_uppercase"), dst, vname, vname, dst)
	case "str_to_uppercase", "str_to_lowercase":
		e.ensureUnicode()
		helper := "gr_str_uppercase"
		if rv.Intrinsic == "str_to_lowercase" {
			helper = "gr_str_lowercase"
		}
		fmt.Fprintf(out, "    %s = %s(%s);\n", dst, helper, e.emitOp(fn, rv.Elems[0]))
	case "char_len_utf8":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s = (_c < 0x80u ? 1 : (_c < 0x800u ? 2 : (_c < 0x10000u ? 3 : 4))); }\n", a, dst)
	case "char_len_utf16":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s = (_c <= 0xFFFFu ? 1 : 2); }\n", a, dst)
	case "char_encode_utf8":
		tb := e.nextTmp()
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s %s = %s; size_t _n = 0; if (_c < 0x80u) { %s.ptr[0] = (uint8_t)_c; _n = 1; } else if (_c < 0x800u) { %s.ptr[0] = (uint8_t)(0xC0u | (_c >> 6)); %s.ptr[1] = (uint8_t)(0x80u | (_c & 0x3Fu)); _n = 2; } else if (_c < 0x10000u) { %s.ptr[0] = (uint8_t)(0xE0u | (_c >> 12)); %s.ptr[1] = (uint8_t)(0x80u | ((_c >> 6) & 0x3Fu)); %s.ptr[2] = (uint8_t)(0x80u | (_c & 0x3Fu)); _n = 3; } else { %s.ptr[0] = (uint8_t)(0xF0u | (_c >> 18)); %s.ptr[1] = (uint8_t)(0x80u | ((_c >> 12) & 0x3Fu)); %s.ptr[2] = (uint8_t)(0x80u | ((_c >> 6) & 0x3Fu)); %s.ptr[3] = (uint8_t)(0x80u | (_c & 0x3Fu)); _n = 4; } %s = (gr_str){ (const char*)%s.ptr, _n }; }\n",
			e.emitOp(fn, rv.Elems[0]), e.cType(rv.Elems[1].Type()), tb, e.emitOp(fn, rv.Elems[1]),
			tb, tb, tb, tb, tb, tb, tb, tb, tb, tb, dst, tb)
	case "char_encode_utf16":
		tb := e.nextTmp()
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s %s = %s; size_t _n = 0; if (_c <= 0xFFFFu) { %s.ptr[0] = (uint16_t)_c; _n = 1; } else { uint32_t _u = _c - 0x10000u; %s.ptr[0] = (uint16_t)(0xD800u | (_u >> 10)); %s.ptr[1] = (uint16_t)(0xDC00u | (_u & 0x3FFu)); _n = 2; } %s = (%s){ %s.ptr, _n }; }\n",
			e.emitOp(fn, rv.Elems[0]), e.cType(rv.Elems[1].Type()), tb, e.emitOp(fn, rv.Elems[1]),
			tb, tb, tb, dst, e.cType(rv.Type), tb)
	case "char_to_ascii_lowercase":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s = (%s)((_c >= 'A' && _c <= 'Z') ? (_c + 32) : _c); }\n", a, dst, e.cType(rv.Type))
	case "char_to_ascii_uppercase":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s = (%s)((_c >= 'a' && _c <= 'z') ? (_c - 32) : _c); }\n", a, dst, e.cType(rv.Type))
	case "str_to_ascii_lowercase":
		ts, ti := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; %s = gr_string_from_str(%s); for (size_t %s = 0; %s < %s.len; %s++) { unsigned char _c = (unsigned char)%s.ptr[%s]; if (_c >= 'A' && _c <= 'Z') %s.ptr[%s] = (char)(_c + 32); } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), dst, ts, ti, ti, dst, ti, dst, ti, dst, ti)
	case "str_to_ascii_uppercase":
		ts, ti := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; %s = gr_string_from_str(%s); for (size_t %s = 0; %s < %s.len; %s++) { unsigned char _c = (unsigned char)%s.ptr[%s]; if (_c >= 'a' && _c <= 'z') %s.ptr[%s] = (char)(_c - 32); } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), dst, ts, ti, ti, dst, ti, dst, ti, dst, ti)
	case "capacity_ok":
		// len + add elements of size bytes fit RawVec: no usize overflow and at
		// most isize::MAX bytes (zero-sized elements always fit).
		l, a, sz := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2])
		fmt.Fprintf(out, "    %s = (%s <= SIZE_MAX - %s) && (%s == 0 || %s + %s <= (size_t)INTPTR_MAX / %s);\n", dst, a, l, sz, l, a, sz)
	case "mem_size_of":
		if rv.TyArgs[0].IsZeroSized() {
			fmt.Fprintf(out, "    %s = 0;\n", dst)
		} else {
			fmt.Fprintf(out, "    %s = sizeof(%s);\n", dst, e.cType(rv.TyArgs[0]))
		}
	case "mem_align_of":
		if rv.TyArgs[0].IsZeroSized() {
			fmt.Fprintf(out, "    %s = 1;\n", dst)
		} else {
			fmt.Fprintf(out, "    %s = _Alignof(%s);\n", dst, e.cType(rv.TyArgs[0]))
		}
	case "mem_swap":
		elemC := e.cType(rv.Elems[0].Type().Elem)
		tk := e.nextTmp()
		a, b := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    { %s %s = *(%s); *(%s) = *(%s); *(%s) = %s; }\n", elemC, tk, a, a, b, b, tk)
	case "mem_replace":
		a, b := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    %s = *(%s); *(%s) = %s;\n", dst, a, a, b)
	case "mem_transmute":
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; memcpy(&%s, &%s, sizeof(%s) < sizeof(%s) ? sizeof(%s) : sizeof(%s)); }\n",
			e.cType(rv.Elems[0].Type()), ts, e.emitOp(fn, rv.Elems[0]), dst, ts, dst, ts, dst, ts)
	case "float_is_nan":
		fmt.Fprintf(out, "    %s = isnan(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "float_is_infinite":
		fmt.Fprintf(out, "    %s = isinf(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "float_is_finite":
		fmt.Fprintf(out, "    %s = isfinite(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "float_classify":
		fc := e.nextTmp()
		fmt.Fprintf(out, "    { int %s = fpclassify(%s); (%s).tag = (%s == FP_NAN ? 0 : %s == FP_INFINITE ? 1 : %s == FP_ZERO ? 2 : %s == FP_SUBNORMAL ? 3 : 4); }\n",
			fc, e.emitOp(fn, rv.Elems[0]), dst, fc, fc, fc, fc)
	case "math_tan", "math_tanh":
		cfn := strings.TrimPrefix(rv.Intrinsic, "math_")
		if rv.Type.Kind == mir.TyF32 {
			cfn += "f"
		}
		fmt.Fprintf(out, "    %s = %s(%s);\n", dst, cfn, e.emitOp(fn, rv.Elems[0]))
	case "int_count_ones", "int_leading_zeros", "int_trailing_zeros":
		// The operand is unsigned (MIR reinterprets signed values), so widening
		// to 64 bits zero-extends; 128-bit values are counted by halves.
		a := e.emitOp(fn, rv.Elems[0])
		if t := rv.Elems[0].Type(); t != nil && (t.Kind == mir.TyU128 || t.Kind == mir.TyI128) {
			lo, hi := e.nextTmp(), e.nextTmp()
			fmt.Fprintf(out, "    { uint64_t %s = (uint64_t)(%s), %s = (uint64_t)((unsigned __int128)(%s) >> 64); ", lo, a, hi, a)
			switch rv.Intrinsic {
			case "int_count_ones":
				fmt.Fprintf(out, "%s = (uint32_t)(__builtin_popcountll(%s) + __builtin_popcountll(%s)); }\n", dst, lo, hi)
			case "int_leading_zeros":
				fmt.Fprintf(out, "%s = %s != 0 ? (uint32_t)__builtin_clzll(%s) : %s != 0 ? (uint32_t)(64 + __builtin_clzll(%s)) : 128u; }\n", dst, hi, hi, lo, lo)
			default:
				fmt.Fprintf(out, "%s = %s != 0 ? (uint32_t)__builtin_ctzll(%s) : %s != 0 ? (uint32_t)(64 + __builtin_ctzll(%s)) : 128u; }\n", dst, lo, lo, hi, hi)
			}
			break
		}
		switch rv.Intrinsic {
		case "int_count_ones":
			fmt.Fprintf(out, "    %s = (uint32_t)__builtin_popcountll((uint64_t)(%s));\n", dst, a)
		case "int_leading_zeros":
			fmt.Fprintf(out, "    %s = (%s) == 0 ? (uint32_t)(sizeof(%s)*8) : (uint32_t)(__builtin_clzll((uint64_t)(%s)) - (64 - (int)(sizeof(%s)*8)));\n", dst, a, a, a, a)
		default:
			fmt.Fprintf(out, "    %s = (%s) == 0 ? (uint32_t)(sizeof(%s)*8) : (uint32_t)__builtin_ctzll((uint64_t)(%s));\n", dst, a, a, a)
		}
	case "int_reverse_bits":
		ct := e.cType(rv.Type)
		bits := 32
		switch rv.Type.Kind {
		case mir.TyI8, mir.TyU8:
			bits = 8
		case mir.TyI16, mir.TyU16:
			bits = 16
		case mir.TyI64, mir.TyU64, mir.TyIsize, mir.TyUsize:
			bits = 64
		case mir.TyI128, mir.TyU128:
			bits = 128
		}
		fmt.Fprintf(out, "    { %s _x = %s, _r = 0; for (int _i = 0; _i < %d; _i++) { _r = (%s)((_r << 1) | (_x & 1)); _x >>= 1; } %s = _r; }\n",
			ct, e.emitOp(fn, rv.Elems[0]), bits, ct, dst)
	case "int_gen":
		return e.emitIntGen(out, fn, dst, rv)
	case "float_fn":
		return e.emitFloatFn(out, fn, dst, rv)
	case "available_parallelism":
		fmt.Fprintf(out, "    { long _n = gr_nprocs(); %s = _n > 0 ? (size_t)_n : 1; }\n", dst)
	case "int_swap_bytes":
		op := e.emitOp(fn, rv.Elems[0])
		switch rv.Type.Kind {
		case mir.TyI8, mir.TyU8:
			fmt.Fprintf(out, "    %s = %s;\n", dst, op)
		case mir.TyI16, mir.TyU16:
			fmt.Fprintf(out, "    %s = (%s)__builtin_bswap16((uint16_t)(%s));\n", dst, e.cType(rv.Type), op)
		case mir.TyI32, mir.TyU32:
			fmt.Fprintf(out, "    %s = (%s)__builtin_bswap32((uint32_t)(%s));\n", dst, e.cType(rv.Type), op)
		case mir.TyI128, mir.TyU128:
			fmt.Fprintf(out, "    { unsigned __int128 _x = (unsigned __int128)(%s); %s = (%s)(((unsigned __int128)__builtin_bswap64((uint64_t)_x) << 64) | __builtin_bswap64((uint64_t)(_x >> 64))); }\n", op, dst, e.cType(rv.Type))
		default:
			fmt.Fprintf(out, "    %s = (%s)__builtin_bswap64((uint64_t)(%s));\n", dst, e.cType(rv.Type), op)
		}
	case "hashmap_entry_or_default_push":
		ht := rv.Elems[0].Type().Elem
		cname := e.cType(ht)
		vcname := e.cType(ht.Val)
		tp := e.nextTmp()
		fmt.Fprintf(out, "    { %s *%s = %s_get_or_insert_zero(%s, %s); %s_push(%s, %s); }\n",
			vcname, tp, cname, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), vcname, tp, e.emitOp(fn, rv.Elems[2]))
	case "env_args":
		cname := e.cType(rv.Type)
		ti := e.nextTmp()
		fmt.Fprintf(out, "    %s = %s_with_cap((size_t)gr_argc);\n", dst, cname)
		fmt.Fprintf(out, "    for (int %s = 0; %s < gr_argc; %s++) %s_push(&%s, gr_string_from_str(gr_str_lit(gr_argv[%s], strlen(gr_argv[%s]))));\n",
			ti, ti, ti, cname, dst, ti, ti)
	case "cstr_from_ptr":
		tp := e.nextTmp()
		fmt.Fprintf(out, "    { const char *%s = (const char *)(%s); %s = gr_str_lit(%s, strlen(%s)); }\n", tp, e.emitOp(fn, rv.Elems[0]), dst, tp, tp)
	case "env_var":
		tk, tv := e.nextTmp(), e.nextTmp()
		// Err: std::env::VarError::NotPresent (tag 0), or a message string.
		errSet := fmt.Sprintf("(%s).u.err = gr_string_from_str(gr_str_lit(\"not present\", 11));", dst)
		if rv.Type != nil && rv.Type.Err != nil && rv.Type.Err.Kind == mir.TyEnum {
			errSet = fmt.Sprintf("memset(&(%s).u.err, 0, sizeof((%s).u.err)); (%s).u.err.tag = 0;", dst, dst, dst)
		}
		fmt.Fprintf(out, "    { char *%s = gr_cstr_dup(%s); const char *%s = getenv(%s); free(%s); if (%s) { (%s).is_ok = true; (%s).u.ok = gr_string_from_str(gr_str_lit(%s, strlen(%s))); } else { (%s).is_ok = false; %s } }\n",
			tk, e.emitOp(fn, rv.Elems[0]), tv, tk, tk, tv, dst, dst, tv, tv, dst, errSet)
	case "env_var_os":
		tk, tv := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { char *%s = gr_cstr_dup(%s); const char *%s = getenv(%s); free(%s); if (%s) { (%s).is_some = true; (%s).val = gr_string_from_str(gr_str_lit(%s, strlen(%s))); } else { (%s).is_some = false; } }\n",
			tk, e.emitOp(fn, rv.Elems[0]), tv, tk, tk, tv, dst, dst, tv, tv, dst)
	case "env_set_var":
		tk, tv := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { char *%s = gr_cstr_dup(%s); char *%s = gr_cstr_dup(%s); setenv(%s, %s, 1); free(%s); free(%s); }\n",
			tk, e.emitOp(fn, rv.Elems[0]), tv, e.emitOp(fn, rv.Elems[1]), tk, tv, tk, tv)
	case "env_remove_var":
		tk := e.nextTmp()
		fmt.Fprintf(out, "    { char *%s = gr_cstr_dup(%s); unsetenv(%s); free(%s); }\n", tk, e.emitOp(fn, rv.Elems[0]), tk, tk)
	case "path_join":
		ta, tb := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; gr_str %s = %s; %s = gr_string_new(); if (%s.len > 0 && %s.ptr[0] == '/') { gr_string_push_str(&%s, %s); } else { gr_string_push_str(&%s, %s); if (%s.len > 0 && %s.ptr[%s.len-1] != '/') gr_string_push_cstr(&%s, \"/\"); gr_string_push_str(&%s, %s); } }\n",
			ta, e.emitOp(fn, rv.Elems[0]), tb, e.emitOp(fn, rv.Elems[1]), dst, tb, tb, dst, tb, dst, ta, ta, ta, ta, dst, dst, tb)
	case "path_file_name", "path_file_stem", "path_extension":
		which := map[string]int{"path_file_name": 0, "path_file_stem": 1, "path_extension": 2}[rv.Intrinsic]
		fmt.Fprintf(out, "    (%s).is_some = gr_path_name_part(%s, %d, &(%s).val);\n", dst, e.emitOp(fn, rv.Elems[0]), which, dst)
	case "path_parent":
		fmt.Fprintf(out, "    (%s).is_some = gr_path_parent(%s, &(%s).val);\n", dst, e.emitOp(fn, rv.Elems[0]), dst)
	case "path_with_extension":
		fmt.Fprintf(out, "    %s = gr_path_with_extension(%s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "file_open", "file_create":
		mode := `"rb"`
		if rv.Intrinsic == "file_create" {
			mode = `"wb"`
		}
		ps := e.emitOp(fn, rv.Elems[0])
		ts, tb, tf := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; char *%s = (char *)malloc(%s.len + 1); memcpy(%s, %s.ptr, %s.len); %s[%s.len] = '\\0'; FILE *%s = fopen(%s, %s); free(%s); if (!%s) { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"file open failed\", 16)); } else { (%s).is_ok = true; (%s).u.ok.fp = %s; } }\n",
			ts, ps, tb, ts, tb, ts, ts, tb, ts, tf, tb, mode, tb, tf, dst, dst, dst, dst, tf)
	case "bufreader_new":
		fmt.Fprintf(out, "    (%s).inner = %s;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "file_write", "file_write_all":
		// Rust's File is unbuffered: flush so the bytes are visible to a
		// later open of the same path.
		fp := fmt.Sprintf("(%s)->fp", e.emitOp(fn, rv.Elems[0]))
		tb, tn := e.nextTmp(), e.nextTmp()
		// write: a short count is Ok(n), only writing nothing of a non-empty
		// buffer fails; write_all: any short write fails.
		okV, failC := tn, fmt.Sprintf("%s == 0 && %s.len > 0", tn, tb)
		if rv.Intrinsic == "file_write_all" {
			okV, failC = "0", fmt.Sprintf("%s != %s.len", tn, tb)
		}
		fmt.Fprintf(out, "    { %s %s = %s; size_t %s = %s.len ? fwrite(%s.ptr, 1, %s.len, %s) : 0; fflush(%s); if (%s) { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"failed to write whole buffer\", 28)); } else { (%s).is_ok = true; (%s).u.ok = %s; } }\n",
			e.cType(rv.Elems[1].Type()), tb, e.emitOp(fn, rv.Elems[1]), tn, tb, tb, tb, fp, fp, failC, dst, dst, dst, dst, okV)
	case "is_terminal":
		rop := e.emitOp(fn, rv.Elems[0])
		fd := "0" // Stdin / StdinLock
		switch rv.Elems[0].Type().Elem.Kind {
		case mir.TyFile:
			fd = fmt.Sprintf("fileno((%s)->fp)", rop)
		case mir.TyStdout:
			fd = "1"
		case mir.TyStderr:
			fd = "2"
		}
		fmt.Fprintf(out, "    (void)(%s); %s = isatty(%s) == 1;\n", rop, dst, fd)
	case "file_flush":
		fmt.Fprintf(out, "    fflush((%s)->fp); (%s).is_ok = true; (%s).u.ok = 0;\n", e.emitOp(fn, rv.Elems[0]), dst, dst)
	case "file_read_to_string", "file_read_to_end":
		// Read the rest of the stream in chunks, appending to *dst-arg.
		fp := fmt.Sprintf("(%s)->fp", e.emitOp(fn, rv.Elems[0]))
		into := e.emitOp(fn, rv.Elems[1])
		push := fmt.Sprintf("gr_string_push_bytes(%s, _buf, _n);", into)
		if rv.Intrinsic == "file_read_to_end" {
			push = fmt.Sprintf("for (size_t _i = 0; _i < _n; _i++) %s_push(%s, (uint8_t)_buf[_i]);", e.cType(rv.Elems[1].Type().Elem), into)
		}
		fmt.Fprintf(out, "    { char _buf[8192]; size_t _n, _tot = 0; while ((_n = fread(_buf, 1, sizeof(_buf), %s)) > 0) { %s _tot += _n; } if (ferror(%s)) { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"read failed\", 11)); } else { (%s).is_ok = true; (%s).u.ok = _tot; } }\n",
			fp, push, fp, dst, dst, dst, dst)
	case "read_exact":
		rop := e.emitOp(fn, rv.Elems[0])
		bop := e.emitOp(fn, rv.Elems[1])
		rty := rv.Elems[0].Type().Elem
		fpExpr := fmt.Sprintf("(%s)->fp", rop)
		if rty != nil && rty.Kind == mir.TyBufReader {
			fpExpr = fmt.Sprintf("(%s)->inner.fp", rop)
		}
		tb, tn := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; size_t %s = fread(%s.ptr, 1, %s.len, %s); if (%s != %s.len) { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"unexpected eof\", 14)); } else { (%s).is_ok = true; (%s).u.ok = 0; } }\n",
			e.cType(rv.Elems[1].Type()), tb, bop, tn, tb, tb, fpExpr, tn, tb, dst, dst, dst, dst)
	case "instant_now":
		fmt.Fprintf(out, "    %s = gr_instant_now();\n", dst)
	case "system_time_now":
		fmt.Fprintf(out, "    { gr_instant _ins; clock_gettime(CLOCK_REALTIME, &_ins.ts); %s = _ins; }\n", dst)
	case "unix_epoch":
		fmt.Fprintf(out, "    { gr_instant _ins = { { 0, 0 } }; %s = _ins; }\n", dst)
	case "instant_add", "instant_sub":
		a, b := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		sign := "+"
		if rv.Intrinsic == "instant_sub" {
			sign = "-"
		}
		fmt.Fprintf(out, "    { gr_instant _t = %s; double _d = (double)(%s); int64_t _ds = (int64_t)floor(_d); int64_t _dn = (int64_t)llround((_d - (double)_ds) * 1e9); _t.ts.tv_sec %s= _ds; _t.ts.tv_nsec %s= _dn; while (_t.ts.tv_nsec >= 1000000000LL) { _t.ts.tv_sec++; _t.ts.tv_nsec -= 1000000000LL; } while (_t.ts.tv_nsec < 0) { _t.ts.tv_sec--; _t.ts.tv_nsec += 1000000000LL; } %s = _t; }\n",
			a, b, sign, sign, dst)
	case "instant_duration_since":
		a, b := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    { gr_instant _a = %s; gr_instant _b = %s; double _d = (double)(_a.ts.tv_sec - _b.ts.tv_sec) + (double)(_a.ts.tv_nsec - _b.ts.tv_nsec) * 1e-9; if (_d < 0.0) { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"second time provided was later than self\", 40)); } else { (%s).is_ok = true; (%s).u.ok = _d; } }\n",
			a, b, dst, dst, dst, dst)
	case "instant_cmp_==", "instant_cmp_!=", "instant_cmp_<", "instant_cmp_<=", "instant_cmp_>", "instant_cmp_>=":
		op := strings.TrimPrefix(rv.Intrinsic, "instant_cmp_")
		a, b := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    { gr_instant _a = %s; gr_instant _b = %s; int64_t _ds = (int64_t)_a.ts.tv_sec - (int64_t)_b.ts.tv_sec; int64_t _cmp = _ds != 0 ? _ds : ((int64_t)_a.ts.tv_nsec - (int64_t)_b.ts.tv_nsec); %s = (_cmp %s 0); }\n",
			a, b, dst, op)
	case "instant_elapsed":
		fmt.Fprintf(out, "    %s = gr_instant_elapsed(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "dur_subsec_millis":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (uint32_t)(((%s) - floor(%s)) * 1000.0);\n", dst, a, a)
	case "dur_subsec_nanos":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (uint32_t)llround(((%s) - floor(%s)) * 1e9);\n", dst, a, a)
	case "stdout_flush":
		out.WriteString("    fflush(stdout);\n")
	case "process_exit":
		fmt.Fprintf(out, "    exit((int)(%s));\n", e.emitOp(fn, rv.Elems[0]))
	case "process_abort":
		fmt.Fprintf(out, "    abort();\n")
	case "thread_current_id":
		fmt.Fprintf(out, "    %s = (uint64_t)(uintptr_t)pthread_self();\n", dst)
	case "join_handle_thread":
		fmt.Fprintf(out, "    %s = (uint64_t)(uintptr_t)(%s).tid;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "thread_park":
		fmt.Fprintf(out, "    gr_thread_park();\n")
	case "thread_unpark":
		fmt.Fprintf(out, "    gr_thread_unpark((uint64_t)(%s));\n", e.emitOp(fn, rv.Elems[0]))
	case "usize_min":
		a, b := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    %s = (%s) < (%s) ? (%s) : (%s);\n", dst, a, b, a, b)
	case "i32_from_le_bytes", "i32_from_ne_bytes":
		fmt.Fprintf(out, "    %s = gr_i32_from_le_bytes((%s).data);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "u32_from_le_bytes", "u32_from_ne_bytes":
		fmt.Fprintf(out, "    %s = gr_u32_from_le_bytes((%s).data);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "f32_from_le_bytes", "f32_from_ne_bytes":
		fmt.Fprintf(out, "    %s = gr_f32_from_le_bytes((%s).data);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "f64_from_le_bytes", "f64_from_ne_bytes":
		fmt.Fprintf(out, "    %s = gr_f64_from_le_bytes((%s).data);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "int_to_le_bytes", "int_to_ne_bytes", "num_to_le_bytes", "num_to_ne_bytes":
		ct := e.cType(rv.Elems[0].Type())
		fmt.Fprintf(out, "    { %s _v = %s; memcpy((%s).data, &_v, sizeof(_v)); }\n", ct, e.emitOp(fn, rv.Elems[0]), dst)
	case "int_to_be_bytes", "num_to_be_bytes":
		ct := e.cType(rv.Elems[0].Type())
		fmt.Fprintf(out, "    { %s _v = %s; uint8_t _b[sizeof(_v)]; memcpy(_b, &_v, sizeof(_v)); for (size_t _i = 0; _i < sizeof(_v); _i++) (%s).data[_i] = _b[sizeof(_v) - 1 - _i]; }\n", ct, e.emitOp(fn, rv.Elems[0]), dst)
	case "math_abs":
		a := e.emitOp(fn, rv.Elems[0])
		switch rv.Type.Kind {
		case mir.TyF32:
			fmt.Fprintf(out, "    %s = fabsf(%s);\n", dst, a)
		case mir.TyF64:
			fmt.Fprintf(out, "    %s = fabs(%s);\n", dst, a)
		default:
			return fmt.Errorf("cgen: math_abs on non-float type %s", rv.Type)
		}
	case "math_sqrt", "math_exp", "math_ln", "math_sin", "math_cos", "math_floor", "math_ceil", "math_round":
		cfn := strings.TrimPrefix(rv.Intrinsic, "math_")
		if cfn == "ln" {
			cfn = "log"
		}
		if rv.Type.Kind == mir.TyF32 {
			cfn += "f"
		}
		fmt.Fprintf(out, "    %s = %s(%s);\n", dst, cfn, e.emitOp(fn, rv.Elems[0]))
	case "math_powf":
		cfn := "pow"
		if rv.Type.Kind == mir.TyF32 {
			cfn = "powf"
		}
		fmt.Fprintf(out, "    %s = %s(%s, %s);\n", dst, cfn, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "bytes_eq_ignore_ascii_case":
		a, b := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    { bool _r = (%s).len == (%s).len; for (size_t _i = 0; _r && _i < (%s).len; _i++) { uint8_t _x = (%s).ptr[_i], _y = (%s).ptr[_i]; if (_x >= 'A' && _x <= 'Z') _x += 32; if (_y >= 'A' && _y <= 'Z') _y += 32; _r = _x == _y; } %s = _r; }\n", a, b, a, a, b, dst)
	case "math_copysign", "math_atan2", "math_hypot":
		cfn := strings.TrimPrefix(rv.Intrinsic, "math_")
		if rv.Type.Kind == mir.TyF32 {
			cfn += "f"
		}
		fmt.Fprintf(out, "    %s = %s(%s, %s);\n", dst, cfn, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "math_powi":
		cfn := "gr_powi_f64"
		if rv.Type.Kind == mir.TyF32 {
			cfn = "gr_powi_f32"
		}
		fmt.Fprintf(out, "    %s = %s(%s, %s);\n", dst, cfn, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "num_rem_euclid", "num_div_euclid", "num_abs_diff":
		a, b := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		at := rv.Elems[0].Type()
		ct := e.cType(at)
		ta, tb := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; %s %s = %s;\n", ct, ta, a, ct, tb, b)
		switch {
		case rv.Intrinsic == "num_abs_diff":
			fmt.Fprintf(out, "      %s = (%s)(%s > %s ? (%s)%s - (%s)%s : (%s)%s - (%s)%s); }\n", dst, e.cType(rv.Type), ta, tb, e.cType(rv.Type), ta, e.cType(rv.Type), tb, e.cType(rv.Type), tb, e.cType(rv.Type), ta)
		case at.IsFloat():
			fm := "fmod"
			if at.Kind == mir.TyF32 {
				fm = "fmodf"
			}
			if rv.Intrinsic == "num_rem_euclid" {
				fmt.Fprintf(out, "      %s r = %s(%s, %s); %s = r < 0 ? r + (%s < 0 ? -%s : %s) : r; }\n", ct, fm, ta, tb, dst, tb, tb, tb)
			} else {
				fmt.Fprintf(out, "      %s q = trunc(%s / %s); if (%s(%s, %s) < 0) q = %s > 0 ? q - 1 : q + 1; %s = q; }\n", ct, ta, tb, fm, ta, tb, tb, dst)
			}
		case at.IsSignedInt():
			fmt.Fprintf(out, "      if (%s == 0) gr_panic(\"attempt to calculate the remainder with a divisor of zero\");\n", tb)
			if rv.Intrinsic == "num_rem_euclid" {
				fmt.Fprintf(out, "      %s r = %s %% %s; %s = r < 0 ? (%s < 0 ? r - %s : r + %s) : r; }\n", ct, ta, tb, dst, tb, tb, tb)
			} else {
				fmt.Fprintf(out, "      %s q = %s / %s; if (%s %% %s < 0) q = %s > 0 ? q - 1 : q + 1; %s = q; }\n", ct, ta, tb, ta, tb, tb, dst)
			}
		default:
			fmt.Fprintf(out, "      if (%s == 0) gr_panic(\"attempt to calculate the remainder with a divisor of zero\");\n", tb)
			op := "%"
			if rv.Intrinsic == "num_div_euclid" {
				op = "/"
			}
			fmt.Fprintf(out, "      %s = %s %s %s; }\n", dst, ta, op, tb)
		}
	case "math_min", "math_max":
		a, b := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		op := "<"
		if rv.Intrinsic == "math_max" {
			op = ">"
		}
		if t := rv.Elems[0].Type(); t != nil && needsStructuralCmp(t) {
			// `cmp::min(a, b)` on structs / tuples: derived Ord order; max
			// keeps b and min keeps a when they compare equal, as std does.
			c := e.emitStructuralCmpExpr(t, a, b)
			if rv.Intrinsic == "math_max" {
				fmt.Fprintf(out, "    %s = (%s) > 0 ? (%s) : (%s);\n", dst, c, a, b)
			} else {
				fmt.Fprintf(out, "    %s = (%s) <= 0 ? (%s) : (%s);\n", dst, c, a, b)
			}
			break
		}
		if t := rv.Elems[0].Type(); t != nil && t.IsFloat() {
			// f64::min / max return the other operand when one is NaN.
			cfn := "fmin"
			if rv.Intrinsic == "math_max" {
				cfn = "fmax"
			}
			if t.Kind == mir.TyF32 {
				cfn += "f"
			}
			fmt.Fprintf(out, "    %s = %s(%s, %s);\n", dst, cfn, a, b)
			break
		}
		fmt.Fprintf(out, "    %s = (%s) %s (%s) ? (%s) : (%s);\n", dst, a, op, b, a, b)
	case "int_wrapping_mul", "int_wrapping_add", "int_wrapping_sub":
		op := "*"
		if rv.Intrinsic == "int_wrapping_add" {
			op = "+"
		} else if rv.Intrinsic == "int_wrapping_sub" {
			op = "-"
		}
		fmt.Fprintf(out, "    %s = (%s)((%s) %s (%s));\n", dst, e.cType(rv.Type), e.emitOp(fn, rv.Elems[0]), op, e.emitOp(fn, rv.Elems[1]))
	case "int_wrapping_neg":
		ct := e.cType(rv.Type)
		fmt.Fprintf(out, "    { %s _a = %s; %s _r; __builtin_sub_overflow((%s)0, _a, &_r); %s = _r; }\n", ct, e.emitOp(fn, rv.Elems[0]), ct, ct, dst)
	case "int_wrapping_abs":
		ct := e.cType(rv.Type)
		fmt.Fprintf(out, "    { %s _a = %s; if (_a < 0) { %s _r; __builtin_sub_overflow((%s)0, _a, &_r); %s = _r; } else { %s = _a; } }\n", ct, e.emitOp(fn, rv.Elems[0]), ct, ct, dst, dst)
	case "int_unsigned_abs":
		sct := e.cType(rv.Elems[0].Type())
		uct := e.cType(rv.Type)
		fmt.Fprintf(out, "    { %s _a = %s; %s = _a < 0 ? ((%s)0 - (%s)_a) : (%s)_a; }\n", sct, e.emitOp(fn, rv.Elems[0]), dst, uct, uct, uct)
	case "int_wrapping_shl", "int_wrapping_shr":
		ct := e.cType(rv.Type)
		shiftOp := "<<"
		if rv.Intrinsic == "int_wrapping_shr" {
			shiftOp = ">>"
		}
		fmt.Fprintf(out, "    { %s _a = %s; uint32_t _s = (uint32_t)(%s) & (uint32_t)(sizeof(%s)*8 - 1); %s = (%s)(_a %s _s); }\n", ct, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), ct, dst, ct, shiftOp)
	case "int_checked_add", "int_checked_sub", "int_checked_mul":
		ct := e.cType(rv.Type.Elem)
		bfn := "__builtin_add_overflow"
		if rv.Intrinsic == "int_checked_sub" {
			bfn = "__builtin_sub_overflow"
		} else if rv.Intrinsic == "int_checked_mul" {
			bfn = "__builtin_mul_overflow"
		}
		fmt.Fprintf(out, "    { %s _r; if (%s(%s, %s, &_r)) { (%s).is_some = false; } else { (%s).is_some = true; (%s).val = _r; } }\n", ct, bfn, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), dst, dst, dst)
	case "int_checked_div", "int_checked_rem":
		ct := e.cType(rv.Type.Elem)
		op := "/"
		if rv.Intrinsic == "int_checked_rem" {
			op = "%"
		}
		a, b := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		if rv.Type.Elem.IsSignedInt() {
			minExpr := e.signedMinExpr(rv.Type.Elem)
			fmt.Fprintf(out, "    { %s _a = %s, _b = %s; if (_b == 0 || (_a == (%s) && _b == -1)) { (%s).is_some = false; } else { (%s).is_some = true; (%s).val = _a %s _b; } }\n", ct, a, b, minExpr, dst, dst, dst, op)
		} else {
			fmt.Fprintf(out, "    { %s _a = %s, _b = %s; if (_b == 0) { (%s).is_some = false; } else { (%s).is_some = true; (%s).val = _a %s _b; } }\n", ct, a, b, dst, dst, dst, op)
		}
	case "int_overflowing_add", "int_overflowing_sub", "int_overflowing_mul":
		ct := e.cType(rv.Type.Elems[0])
		bfn := "__builtin_add_overflow"
		if rv.Intrinsic == "int_overflowing_sub" {
			bfn = "__builtin_sub_overflow"
		} else if rv.Intrinsic == "int_overflowing_mul" {
			bfn = "__builtin_mul_overflow"
		}
		fmt.Fprintf(out, "    { %s _r; bool _ov = %s(%s, %s, &_r); (%s).f0 = _r; (%s).f1 = _ov; }\n", ct, bfn, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), dst, dst)
	case "int_saturating_add", "int_saturating_sub", "int_saturating_mul":
		ct := e.cType(rv.Type)
		bfn := "__builtin_add_overflow"
		if rv.Intrinsic == "int_saturating_sub" {
			bfn = "__builtin_sub_overflow"
		} else if rv.Intrinsic == "int_saturating_mul" {
			bfn = "__builtin_mul_overflow"
		}
		a, b := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		if rv.Type.IsSignedInt() {
			minE, maxE := e.signedMinExpr(rv.Type), e.signedMaxExpr(rv.Type)
			if rv.Intrinsic == "int_saturating_add" {
				fmt.Fprintf(out, "    { %s _a = %s, _b = %s, _r; if (%s(_a, _b, &_r)) { %s = (_b >= 0) ? (%s) : (%s); } else { %s = _r; } }\n", ct, a, b, bfn, dst, maxE, minE, dst)
			} else if rv.Intrinsic == "int_saturating_sub" {
				fmt.Fprintf(out, "    { %s _a = %s, _b = %s, _r; if (%s(_a, _b, &_r)) { %s = (_b < 0) ? (%s) : (%s); } else { %s = _r; } }\n", ct, a, b, bfn, dst, maxE, minE, dst)
			} else {
				fmt.Fprintf(out, "    { %s _a = %s, _b = %s, _r; if (%s(_a, _b, &_r)) { %s = ((_a > 0) == (_b > 0)) ? (%s) : (%s); } else { %s = _r; } }\n", ct, a, b, bfn, dst, maxE, minE, dst)
			}
		} else {
			maxE := e.unsignedMaxExpr(rv.Type)
			if rv.Intrinsic == "int_saturating_sub" {
				fmt.Fprintf(out, "    { %s _a = %s, _b = %s, _r; %s = %s(_a, _b, &_r) ? 0 : _r; }\n", ct, a, b, dst, bfn)
			} else {
				fmt.Fprintf(out, "    { %s _a = %s, _b = %s, _r; %s = %s(_a, _b, &_r) ? (%s) : _r; }\n", ct, a, b, dst, bfn, maxE)
			}
		}
	case "slice_rotate_left", "slice_rotate_right":
		st := rv.Elems[0].Type()
		elemC := e.cType(st.Elem)
		ts := e.nextTmp()
		arg := "mid"
		if rv.Intrinsic == "slice_rotate_right" {
			arg = "k"
		}
		// rotate_right(k) is rotate_left(len - k).
		mid := "_k"
		if rv.Intrinsic == "slice_rotate_right" {
			mid = "(_n - _k)"
		}
		fmt.Fprintf(out, "    { %s %s = %s; size_t _n = %s.len, _k = (size_t)(%s); if (_k > _n) gr_panic(\"assertion failed: %s <= self.len()\"); size_t _m = %s; if (_m > 0 && _m < _n) { %s *_t = (%s *)malloc(_m * sizeof(%s)); memcpy(_t, %s.ptr, _m * sizeof(%s)); memmove(%s.ptr, %s.ptr + _m, (_n - _m) * sizeof(%s)); memcpy(%s.ptr + (_n - _m), _t, _m * sizeof(%s)); free(_t); } }\n",
			e.cType(st), ts, e.emitOp(fn, rv.Elems[0]), ts, e.emitOp(fn, rv.Elems[1]), arg, mid, elemC, elemC, elemC, ts, elemC, ts, ts, elemC, ts, elemC)
	case "int_rotate_right", "int_rotate_left":
		in := e.intInfo(rv.Type)
		a, b := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		sh, un := "_a >> _n", "_a << (%d - _n)"
		if rv.Intrinsic == "int_rotate_left" {
			sh, un = "_a << _n", "_a >> (%d - _n)"
		}
		fmt.Fprintf(out, "    { %s _a = (%s)(%s); uint32_t _n = (uint32_t)(%s) %% %d; %s = (%s)(_n == 0 ? _a : (%s)((%s)(%s) | (%s)("+un+"))); }\n",
			in.uct, in.uct, a, b, in.bits, dst, in.ct, in.uct, in.uct, sh, in.uct, in.bits)
	case "static_load":
		if initFn, ok := e.tlsInit[rv.AggName]; ok && initFn != "" {
			fmt.Fprintf(out, "    if (!%s__ready) { %s = %s(); %s__ready = true; }\n", rv.AggName, rv.AggName, initFn, rv.AggName)
		}
		fmt.Fprintf(out, "    %s = %s;\n", dst, rv.AggName)
	case "static_addr":
		if initFn, ok := e.tlsInit[rv.AggName]; ok && initFn != "" {
			fmt.Fprintf(out, "    if (!%s__ready) { %s = %s(); %s__ready = true; }\n", rv.AggName, rv.AggName, initFn, rv.AggName)
		}
		fmt.Fprintf(out, "    %s = &%s;\n", dst, rv.AggName)
	case "static_store":
		fmt.Fprintf(out, "    %s = %s;\n", rv.AggName, e.emitOp(fn, rv.Elems[0]))
	case "dyn_upcast":
		src := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s.data = (%s).data; %s.vt = (const %s_vt *)(%s).vt->up%d;\n", dst, src, dst, rv.AggName, src, rv.VariantIdx)
	case "dyn_make":
		fmt.Fprintf(out, "    (%s).data = (void *)(%s); (%s).vt = &%s;\n", dst, e.emitOp(fn, rv.Elems[0]), dst, rv.AggName)
	case "dyn_type_id":
		dop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (%s).vt ? (%s).vt->type_id : 0;\n", dst, dop, dop)
	case "dyn_data_ptr":
		fmt.Fprintf(out, "    %s = (%s)((%s).data);\n", dst, e.cType(rv.Type), e.emitOp(fn, rv.Elems[0]))
	case "dyn_size_of_val":
		dop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (%s).vt->size;\n", dst, dop)
	case "dyn_align_of_val":
		dop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (%s).vt->ralign;\n", dst, dop)
	case "dyn_drop":
		dop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s).vt && (%s).vt->drop_fn) (%s).vt->drop_fn((%s).data);\n", dop, dop, dop, dop)
	case "dyn_rc_drop":
		dop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s).vt) { size_t *_s = gr_rc_dyn_strong((%s).data, (%s).vt->align); if (__atomic_sub_fetch(_s, 1, __ATOMIC_ACQ_REL) == 0) { if ((%s).vt->drop_fn) (%s).vt->drop_fn((%s).data); if (_s[1] == 0) free(_s); } }\n", dop, dop, dop, dop, dop, dop)
	case "range_new":
		fmt.Fprintf(out, "    (%s).start = %s; (%s).end = %s;\n", dst, e.emitOp(fn, rv.Elems[0]), dst, e.emitOp(fn, rv.Elems[1]))
	case "slice_iter_next":
		s := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s)->len == 0) { (%s).is_some = false; } else { (%s).is_some = true; (%s).val = (%s)->ptr; (%s)->ptr++; (%s)->len--; }\n", s, dst, dst, dst, s, s, s)
	case "slice_iter_next_back":
		s := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s)->len == 0) { (%s).is_some = false; } else { (%s)->len--; (%s).is_some = true; (%s).val = (%s)->ptr + (%s)->len; }\n", s, dst, s, dst, dst, s, s)
	case "vec_iter_next":
		v := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s)->len == 0) { (%s).is_some = false; } else { (%s).is_some = true; (%s).val = (%s)->ptr[0]; (%s)->len--; if ((%s)->len > 0) memmove((%s)->ptr, (%s)->ptr + 1, (%s)->len * sizeof((%s)->ptr[0])); }\n",
			v, dst, dst, dst, v, v, v, v, v, v, v)
	case "vec_skip_front":
		// An iterator held as a Vec gave its first n elements away (moved
		// out, not dropped): close the gap.
		v, n := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    { size_t _n = %s; if (_n > (%s)->len) _n = (%s)->len; (%s)->len -= _n; if ((%s)->len > 0 && _n > 0) memmove((%s)->ptr, (%s)->ptr + _n, (%s)->len * sizeof((%s)->ptr[0])); }\n",
			n, v, v, v, v, v, v, v, v)
	case "vec_iter_next_back":
		v := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s)->len == 0) { (%s).is_some = false; } else { (%s)->len--; (%s).is_some = true; (%s).val = (%s)->ptr[(%s)->len]; }\n",
			v, dst, v, dst, dst, v, v)
	case "mutex_new":
		fmt.Fprintf(out, "    pthread_mutex_init(&(%s).mu.m, NULL); (%s).mu.poisoned = false; (%s).val = %s;\n", dst, dst, dst, e.emitOp(fn, rv.Elems[0]))
	case "mutex_lock":
		mp := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    pthread_mutex_lock(&(%s)->mu.m); gr_held_push(&(%s)->mu); if (!(%s)->mu.poisoned) { (%s).is_ok = true; (%s).u.ok.mu = &(%s)->mu; (%s).u.ok.val = &(%s)->val; } else { (%s).is_ok = false; (%s).u.err.f_guard.mu = &(%s)->mu; (%s).u.err.f_guard.val = &(%s)->val; }\n", mp, mp, mp, dst, dst, mp, dst, mp, dst, dst, mp, dst, mp)
	case "mutex_try_lock":
		mp := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if (pthread_mutex_trylock(&(%s)->mu.m) == 0) { gr_held_push(&(%s)->mu); (%s).is_ok = true; (%s).u.ok.mu = &(%s)->mu; (%s).u.ok.val = &(%s)->val; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"try_lock failed because the operation would block\", 50)); }\n", mp, mp, dst, dst, mp, dst, mp, dst, dst)
	case "rwlock_try_read", "rwlock_try_write":
		rp := e.emitOp(fn, rv.Elems[0])
		fn2 := "pthread_rwlock_tryrdlock"
		if rv.Intrinsic == "rwlock_try_write" {
			fn2 = "pthread_rwlock_trywrlock"
		}
		fmt.Fprintf(out, "    if (%s(&(%s)->rw) == 0) { (%s).is_ok = true; (%s).u.ok.rw = &(%s)->rw; (%s).u.ok.val = &(%s)->val; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"try_lock failed because the operation would block\", 50)); }\n", fn2, rp, dst, dst, rp, dst, rp, dst, dst)
	case "mutex_guard_drop":
		gp := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s)->mu) { gr_held_pop((%s)->mu); pthread_mutex_unlock(&(%s)->mu->m); (%s)->mu = NULL; }\n", gp, gp, gp, gp)
	case "mutex_is_poisoned":
		fmt.Fprintf(out, "    %s = (%s)->mu.poisoned;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "mutex_clear_poison":
		fmt.Fprintf(out, "    (%s)->mu.poisoned = false;\n", e.emitOp(fn, rv.Elems[0]))
	case "rwlock_new":
		fmt.Fprintf(out, "    pthread_rwlock_init(&(%s).rw, NULL); (%s).val = %s;\n", dst, dst, e.emitOp(fn, rv.Elems[0]))
	case "rwlock_read":
		rp := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    pthread_rwlock_rdlock(&(%s)->rw); (%s).is_ok = true; (%s).u.ok.rw = &(%s)->rw; (%s).u.ok.val = &(%s)->val;\n", rp, dst, dst, rp, dst, rp)
	case "rwlock_write":
		rp := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    pthread_rwlock_wrlock(&(%s)->rw); (%s).is_ok = true; (%s).u.ok.rw = &(%s)->rw; (%s).u.ok.val = &(%s)->val;\n", rp, dst, dst, rp, dst, rp)
	case "rwguard_drop":
		gp := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s)->rw) { pthread_rwlock_unlock((%s)->rw); (%s)->rw = NULL; }\n", gp, gp, gp)
	case "lock_into_inner":
		fmt.Fprintf(out, "    (%s).is_ok = true; (%s).u.ok = (%s).val;\n", dst, dst, e.emitOp(fn, rv.Elems[0]))
	case "atomic_new":
		fmt.Fprintf(out, "    (%s).val = %s;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "atomic_load":
		fmt.Fprintf(out, "    %s = __atomic_load_n(&(%s)->val, __ATOMIC_SEQ_CST);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "atomic_store":
		fmt.Fprintf(out, "    __atomic_store_n(&(%s)->val, %s, __ATOMIC_SEQ_CST);\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "atomic_fetch_add":
		fmt.Fprintf(out, "    %s = __atomic_fetch_add(&(%s)->val, %s, __ATOMIC_SEQ_CST);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "atomic_fetch_sub":
		fmt.Fprintf(out, "    %s = __atomic_fetch_sub(&(%s)->val, %s, __ATOMIC_SEQ_CST);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "atomic_fetch_or":
		fmt.Fprintf(out, "    %s = __atomic_fetch_or(&(%s)->val, %s, __ATOMIC_SEQ_CST);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "atomic_fetch_and":
		fmt.Fprintf(out, "    %s = __atomic_fetch_and(&(%s)->val, %s, __ATOMIC_SEQ_CST);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "atomic_fetch_xor":
		fmt.Fprintf(out, "    %s = __atomic_fetch_xor(&(%s)->val, %s, __ATOMIC_SEQ_CST);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "atomic_fetch_max", "atomic_fetch_min":
		ct := e.cType(rv.Type)
		cmp := ">"
		if rv.Intrinsic == "atomic_fetch_min" {
			cmp = "<"
		}
		ap, vp := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    { %s _v = %s; %s _o = __atomic_load_n(&(%s)->val, __ATOMIC_SEQ_CST); while (_v %s _o && !__atomic_compare_exchange_n(&(%s)->val, &_o, _v, false, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST)) {} %s = _o; }\n", ct, vp, ct, ap, cmp, ap, dst)
	case "atomic_swap":
		fmt.Fprintf(out, "    %s = __atomic_exchange_n(&(%s)->val, %s, __ATOMIC_SEQ_CST);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "atomic_cas":
		ct := e.cType(rv.Type.Ok)
		fmt.Fprintf(out, "    { %s _exp = %s; if (__atomic_compare_exchange_n(&(%s)->val, &_exp, %s, false, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST)) { (%s).is_ok = true; (%s).u.ok = _exp; } else { (%s).is_ok = false; (%s).u.err = _exp; } }\n",
			ct, e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[2]), dst, dst, dst, dst)
	case "thread_spawn":
		elemC := e.cType(rv.Type.Elem)
		if rv.Type.Elem == nil || rv.Type.Elem.Kind == mir.TyUnit {
			elemC = "gr_unit"
		}
		envInit := ""
		if len(rv.Elems) > 0 {
			envInit = fmt.Sprintf("_a->env = %s; ", e.emitOp(fn, rv.Elems[0]))
		}
		fmt.Fprintf(out, "    { %s_arg *_a = (%s_arg *)malloc(sizeof(%s_arg)); %s_a->res = (%s *)calloc(1, sizeof(%s)); _a->st = (gr_thr_st *)calloc(1, sizeof(gr_thr_st)); _a->st->uid = __atomic_add_fetch(&gr_thread_ctr, 1, __ATOMIC_SEQ_CST); _a->st->name = gr_next_name; gr_next_name.ptr = NULL; gr_next_name.len = 0; (%s).result = _a->res; (%s).st = _a->st; pthread_create(&(%s).tid, NULL, %s, _a); }\n",
			rv.AggName, rv.AggName, rv.AggName, envInit, elemC, elemC, dst, dst, dst, rv.AggName)
	case "thread_join":
		h := e.emitOp(fn, rv.Elems[0])
		okSet := fmt.Sprintf("(%s).is_ok = true; (%s).u.ok = 0;", dst, dst)
		if rv.Type.Ok != nil && rv.Type.Ok.Kind != mir.TyUnit {
			okSet = fmt.Sprintf("(%s).is_ok = true; (%s).u.ok = *((%s).result);", dst, dst, h)
		}
		fmt.Fprintf(out, "    { pthread_join((%s).tid, NULL); if ((%s).st->panicked) { (%s).is_ok = false; (%s).u.err.f0 = (%s).st->is_static; (%s).u.err.f1 = gr_str_lit((%s).st->msg, (%s).st->len); } else { %s } free((%s).result); if ((%s).st->scoped) (%s).st->joined = true; else free((%s).st); }\n",
			h, h, dst, dst, h, dst, h, h, okSet, h, h, h, h)
	case "thread_cur_uid":
		fmt.Fprintf(out, "    %s = gr_cur_uid;\n", dst)
	case "thread_cur_name":
		fmt.Fprintf(out, "    (%s).is_some = gr_cur_name.ptr != NULL; (%s).val = gr_cur_name;\n", dst, dst)
	case "join_handle_uid":
		fmt.Fprintf(out, "    %s = (%s).st->uid;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "join_handle_name":
		h := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    (%s).is_some = (%s).st->name.ptr != NULL; (%s).val = (%s).st->name;\n", dst, h, dst, h)
	case "thread_next_name":
		fmt.Fprintf(out, "    { gr_str _s = %s; char *_c = (char *)malloc(_s.len + 1); memcpy(_c, _s.ptr, _s.len); gr_next_name.ptr = _c; gr_next_name.len = _s.len; }\n", e.emitOp(fn, rv.Elems[0]))
	case "park_wait":
		fmt.Fprintf(out, "    %s = gr_park_wait(&(%s)->val, (uint32_t)(%s), %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2]))
	case "park_wake":
		fmt.Fprintf(out, "    gr_park_wake(&(%s)->val);\n", e.emitOp(fn, rv.Elems[0]))
	case "guard_unlock":
		g := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    gr_held_pop((%s)->mu); pthread_mutex_unlock(&(%s)->mu->m);\n", g, g)
	case "guard_relock":
		g := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    pthread_mutex_lock(&(%s)->mu->m); gr_held_push((%s)->mu);\n", g, g)
	case "scope_new":
		fmt.Fprintf(out, "    %s = gr_scope_new();\n", dst)
	case "scope_register":
		h := e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    gr_scope_add(%s, (%s)->tid, (%s)->st, (%s)->result);\n", e.emitOp(fn, rv.Elems[0]), h, h, h)
	case "scope_finish":
		fmt.Fprintf(out, "    gr_scope_finish(%s);\n", e.emitOp(fn, rv.Elems[0]))
	case "thread_sleep":
		fmt.Fprintf(out, "    gr_thread_sleep_secs(%s);\n", e.emitOp(fn, rv.Elems[0]))
	case "thread_yield_now":
		out.WriteString("    sched_yield();\n")
	case "atomic_fence":
		out.WriteString("    __atomic_thread_fence(__ATOMIC_SEQ_CST);\n")
	case "atomic_compiler_fence":
		out.WriteString("    __atomic_signal_fence(__ATOMIC_SEQ_CST);\n")
	case "chan_new":
		chanName := "gr_t_chan_" + rv.Type.Elems[0].Elem.Mangle()
		fmt.Fprintf(out, "    { %s *_c = (%s *)calloc(1, sizeof(%s)); pthread_mutex_init(&_c->mu, NULL); pthread_cond_init(&_c->cv, NULL); _c->senders = 1; (%s).f0 = _c; (%s).f1 = _c; }\n",
			chanName, chanName, chanName, dst, dst)
	case "chan_sender_clone":
		op := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { %s = %s; if (%s) { pthread_mutex_lock(&(%s)->mu); (%s)->senders++; pthread_mutex_unlock(&(%s)->mu); } }\n", dst, op, dst, dst, dst, dst)
	case "chan_sender_drop":
		sp := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if (*(%s)) { pthread_mutex_lock(&(*(%s))->mu); if ((*(%s))->senders > 0) (*(%s))->senders--; if ((*(%s))->senders == 0) pthread_cond_broadcast(&(*(%s))->cv); pthread_mutex_unlock(&(*(%s))->mu); *(%s) = NULL; }\n",
			sp, sp, sp, sp, sp, sp, sp, sp)
	case "chan_send":
		cp := e.emitOp(fn, rv.Elems[0])
		val := e.emitOp(fn, rv.Elems[1])
		elemC := e.cType(rv.Elems[0].Type().Elem)
		fmt.Fprintf(out, "    { pthread_mutex_lock(&(%s)->mu); if ((%s)->len == (%s)->cap) { size_t _nc = (%s)->cap ? (%s)->cap * 2 : 8; %s *_nb = (%s *)malloc(_nc * sizeof(%s)); for (size_t _i = 0; _i < (%s)->len; _i++) _nb[_i] = (%s)->buf[((%s)->head + _i) %% (%s)->cap]; free((%s)->buf); (%s)->buf = _nb; (%s)->head = 0; (%s)->cap = _nc; } (%s)->buf[((%s)->head + (%s)->len) %% (%s)->cap] = %s; (%s)->len++; pthread_cond_signal(&(%s)->cv); pthread_mutex_unlock(&(%s)->mu); (%s).is_ok = true; (%s).u.ok = 0; }\n",
			cp, cp, cp, cp, cp, elemC, elemC, elemC, cp, cp, cp, cp, cp, cp, cp, cp, cp, cp, cp, cp, val, cp, cp, cp, dst, dst)
	case "chan_recv":
		cp := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { pthread_mutex_lock(&(%s)->mu); while ((%s)->len == 0 && (%s)->senders > 0) pthread_cond_wait(&(%s)->cv, &(%s)->mu); if ((%s)->len > 0) { (%s).is_ok = true; (%s).u.ok = (%s)->buf[(%s)->head]; (%s)->head = ((%s)->head + 1) %% (%s)->cap; (%s)->len--; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"channel closed\", 14)); } pthread_mutex_unlock(&(%s)->mu); }\n",
			cp, cp, cp, cp, cp, cp, dst, dst, cp, cp, cp, cp, cp, cp, dst, dst, cp)
	case "chan_try_recv":
		cp := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { pthread_mutex_lock(&(%s)->mu); if ((%s)->len > 0) { (%s).is_ok = true; (%s).u.ok = (%s)->buf[(%s)->head]; (%s)->head = ((%s)->head + 1) %% (%s)->cap; (%s)->len--; } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"empty\", 5)); } pthread_mutex_unlock(&(%s)->mu); }\n",
			cp, cp, dst, dst, cp, cp, cp, cp, cp, cp, dst, dst, cp)
	case "tcp_bind":
		fmt.Fprintf(out, "    { int _fd = gr_tcp_bind_fd(%s); if (_fd < 0) { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"tcp bind failed\", 15)); } else { (%s).is_ok = true; (%s).u.ok.fd = _fd; } }\n",
			e.emitOp(fn, rv.Elems[0]), dst, dst, dst, dst)
	case "tcp_local_addr":
		fmt.Fprintf(out, "    { (%s).is_ok = true; (%s).u.ok = gr_tcp_local_addr_str((%s).fd); }\n", dst, dst, e.emitOp(fn, rv.Elems[0]))
	case "tcp_accept":
		fmt.Fprintf(out, "    { gr_string _peer = gr_string_new(); int _cfd = gr_tcp_accept_fd((%s).fd, &_peer); if (_cfd < 0) { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"tcp accept failed\", 17)); } else { (%s).is_ok = true; (%s).u.ok.f0.fd = _cfd; (%s).u.ok.f1 = _peer; } }\n",
			e.emitOp(fn, rv.Elems[0]), dst, dst, dst, dst, dst)
	case "tcp_connect":
		fmt.Fprintf(out, "    { int _fd = gr_tcp_connect_fd(%s); if (_fd < 0) { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"tcp connect failed\", 18)); } else { (%s).is_ok = true; (%s).u.ok.fd = _fd; } }\n",
			e.emitOp(fn, rv.Elems[0]), dst, dst, dst, dst)
	case "tcp_read":
		stOp, bufOp := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    { ssize_t _n = recv((%s).fd, (%s).ptr, (%s).len, 0); if (_n < 0) { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"tcp read failed\", 15)); } else { (%s).is_ok = true; (%s).u.ok = (size_t)_n; } }\n",
			stOp, bufOp, bufOp, dst, dst, dst, dst)
	case "tcp_write":
		stOp, bufOp := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    { ssize_t _n = send((%s).fd, (%s).ptr, (%s).len, 0); if (_n < 0) { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"tcp write failed\", 16)); } else { (%s).is_ok = true; (%s).u.ok = (size_t)_n; } }\n",
			stOp, bufOp, bufOp, dst, dst, dst, dst)
	case "tcp_write_all":
		stOp, bufOp := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		fmt.Fprintf(out, "    { size_t _sent = 0; bool _ok = true; while (_sent < (%s).len) { ssize_t _n = send((%s).fd, (%s).ptr + _sent, (%s).len - _sent, 0); if (_n <= 0) { _ok = false; break; } _sent += (size_t)_n; } if (!_ok) { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"tcp write_all failed\", 20)); } else { (%s).is_ok = true; (%s).u.ok = 0; } }\n",
			bufOp, stOp, bufOp, bufOp, dst, dst, dst, dst)
	case "tcp_shutdown":
		stOp, howOp := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		if rv.Elems[1].Type() != nil && rv.Elems[1].Type().Kind == mir.TyEnum {
			howOp = fmt.Sprintf("(%s).tag", howOp)
		}
		fmt.Fprintf(out, "    { int _how = (%s) == 0 ? SHUT_RD : ((%s) == 1 ? SHUT_WR : SHUT_RDWR); shutdown((%s).fd, _how); (%s).is_ok = true; (%s).u.ok = 0; }\n",
			howOp, howOp, stOp, dst, dst)
	case "maybe_uninit":
		fmt.Fprintf(out, "    memset(&(%s), 0, sizeof(%s));\n", dst, dst)
	case "ptr_write":
		fmt.Fprintf(out, "    *(%s) = %s;\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "ptr_write_unaligned":
		tv := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; memcpy(%s, &%s, sizeof(%s)); }\n", e.cType(rv.Elems[1].Type()), tv, e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[0]), tv, tv)
	case "ptr_write_bytes":
		dp := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    memset(%s, (int)(%s), (size_t)(%s) * sizeof(*(%s)));\n", dp, e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2]), dp)
	case "ptr_read":
		fmt.Fprintf(out, "    %s = *(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "ptr_read_unaligned":
		fmt.Fprintf(out, "    memcpy(&(%s), %s, sizeof(%s));\n", dst, e.emitOp(fn, rv.Elems[0]), dst)
	case "ptr_copy_nonoverlapping":
		fmt.Fprintf(out, "    memcpy(%s, %s, (size_t)(%s) * sizeof(*(%s)));\n", e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[2]), e.emitOp(fn, rv.Elems[0]))
	case "ptr_swap_nonoverlapping":
		pa, pb := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		ta, tb, tn, ti := e.nextTmp(), e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { unsigned char *%s = (unsigned char *)(%s), *%s = (unsigned char *)(%s); size_t %s = (size_t)(%s) * sizeof(*(%s)); for (size_t %s = 0; %s < %s; %s++) { unsigned char _t = %s[%s]; %s[%s] = %s[%s]; %s[%s] = _t; } }\n",
			ta, pa, tb, pb, tn, e.emitOp(fn, rv.Elems[2]), pa, ti, ti, tn, ti, ta, ti, ta, ti, tb, ti, tb, ti)
	case "ptr_copy":
		fmt.Fprintf(out, "    memmove(%s, %s, (size_t)(%s) * sizeof(*(%s)));\n", e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[2]), e.emitOp(fn, rv.Elems[0]))
	case "ptr_null":
		fmt.Fprintf(out, "    %s = NULL;\n", dst)
	case "ptr_offset":
		fmt.Fprintf(out, "    %s = (%s) %s (%s);\n", dst, e.emitOp(fn, rv.Elems[0]), rv.Op, e.emitOp(fn, rv.Elems[1]))
	case "ptr_wrapping_offset":
		// `wrapping_offset` / `wrapping_add` may leave the allocation (tagged
		// pointers): C pointer arithmetic there is UB, and the optimizer then
		// assumes a non-null result. Compute on the address instead.
		p := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (%s)((uintptr_t)(%s) %s (uintptr_t)((intptr_t)(%s) * (intptr_t)sizeof(*(%s))));\n", dst, e.cType(rv.Type), p, rv.Op, e.emitOp(fn, rv.Elems[1]), p)
	case "ptr_offset_from":
		fmt.Fprintf(out, "    %s = (intptr_t)((%s) - (%s));\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "ptr_byte_offset":
		fmt.Fprintf(out, "    %s = (%s)((uintptr_t)(%s) %s (uintptr_t)(%s));\n", dst, e.cType(rv.Type), e.emitOp(fn, rv.Elems[0]), rv.Op, e.emitOp(fn, rv.Elems[1]))
	case "ptr_is_null":
		fmt.Fprintf(out, "    %s = ((%s) == NULL);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "ptr_align_offset", "ptr_is_aligned":
		et := rv.TyArgs[0]
		size, align := "0", "1"
		if !et.IsZeroSized() {
			size, align = fmt.Sprintf("sizeof(%s)", e.cType(et)), fmt.Sprintf("_Alignof(%s)", e.cType(et))
		}
		p := e.emitOp(fn, rv.Elems[0])
		if rv.Intrinsic == "ptr_align_offset" {
			fmt.Fprintf(out, "    %s = gr_ptr_align_offset((uintptr_t)(%s), %s, %s);\n", dst, p, size, e.emitOp(fn, rv.Elems[1]))
		} else {
			fmt.Fprintf(out, "    %s = ((uintptr_t)(%s) %% %s) == 0;\n", dst, p, align)
		}
	case "ptr_eq", "ptr_addr_eq":
		at := rv.Elems[0].Type()
		a := e.emitOp(fn, rv.Elems[0])
		b := e.emitOp(fn, rv.Elems[1])
		if at != nil && (at.Kind == mir.TySlice || at.Kind == mir.TyStr) {
			if rv.Intrinsic == "ptr_eq" {
				fmt.Fprintf(out, "    %s = ((uintptr_t)(%s).ptr == (uintptr_t)(%s).ptr && (%s).len == (%s).len);\n", dst, a, b, a, b)
			} else {
				fmt.Fprintf(out, "    %s = ((uintptr_t)(%s).ptr == (uintptr_t)(%s).ptr);\n", dst, a, b)
			}
		} else {
			fmt.Fprintf(out, "    %s = ((uintptr_t)(%s) == (uintptr_t)(%s));\n", dst, a, b)
		}
	case "vec_from_raw_parts":
		fmt.Fprintf(out, "    (%s).ptr = (%s *)(%s); (%s).len = %s; (%s).cap = %s;\n", dst, e.cType(rv.Type.Elem), e.emitOp(fn, rv.Elems[0]), dst, e.emitOp(fn, rv.Elems[1]), dst, e.emitOp(fn, rv.Elems[2]))
	case "slice_from_raw_parts":
		fmt.Fprintf(out, "    (%s).ptr = (%s *)(%s); (%s).len = %s;\n", dst, e.cType(rv.Type.Elem), e.emitOp(fn, rv.Elems[0]), dst, e.emitOp(fn, rv.Elems[1]))
	case "str_from_utf8_unchecked":
		sl := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    (%s).ptr = (const char *)(%s).ptr; (%s).len = (%s).len;\n", dst, sl, dst, sl)
	case "float_to_bits":
		ct := e.cType(rv.Elems[0].Type())
		fmt.Fprintf(out, "    { %s _f = %s; memcpy(&(%s), &_f, sizeof(_f)); }\n", ct, e.emitOp(fn, rv.Elems[0]), dst)
	case "float_from_bits":
		ct := e.cType(rv.Elems[0].Type())
		fmt.Fprintf(out, "    { %s _u = %s; memcpy(&(%s), &_u, sizeof(_u)); }\n", ct, e.emitOp(fn, rv.Elems[0]), dst)
	case "float_is_sign_negative":
		fmt.Fprintf(out, "    %s = (signbit(%s) != 0);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "float_is_sign_positive":
		fmt.Fprintf(out, "    %s = (signbit(%s) == 0);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "int_ilog10":
		ct := e.cType(rv.Elems[0].Type())
		fmt.Fprintf(out, "    { %s _v = %s; uint32_t _r = 0; while (_v >= 10) { _v /= 10; _r++; } %s = _r; }\n", ct, e.emitOp(fn, rv.Elems[0]), dst)
	case "int_ilog2":
		ct := e.cType(rv.Elems[0].Type())
		fmt.Fprintf(out, "    { %s _v = %s; uint32_t _r = 0; while (_v >= 2) { _v >>= 1; _r++; } %s = _r; }\n", ct, e.emitOp(fn, rv.Elems[0]), dst)
	case "arch_cpuid":
		// CPUID leaf/sub-leaf into the (eax, ebx, ecx, edx) tuple.
		fmt.Fprintf(out, "    { uint32_t _a = %s, _b = 0, _c = %s, _d = 0;\n#if defined(__x86_64__) || defined(__i386__)\n    __asm__ volatile(\"cpuid\" : \"+a\"(_a), \"=b\"(_b), \"+c\"(_c), \"=d\"(_d));\n#else\n    _a = 0; _c = 0;\n#endif\n    (%s).f0 = _a; (%s).f1 = _b; (%s).f2 = _c; (%s).f3 = _d; }\n",
			e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), dst, dst, dst, dst)
	case "arch_xgetbv":
		fmt.Fprintf(out, "    { uint32_t _lo = 0, _hi = 0, _x = %s;\n#if defined(__x86_64__) || defined(__i386__)\n    __asm__ volatile(\".byte 0x0f, 0x01, 0xd0\" : \"=a\"(_lo), \"=d\"(_hi) : \"c\"(_x));\n#else\n    (void)_x;\n#endif\n    %s = ((uint64_t)_hi << 32) | _lo; }\n",
			e.emitOp(fn, rv.Elems[0]), dst)
	case "int_is_power_of_two":
		ct := e.cType(rv.Elems[0].Type())
		fmt.Fprintf(out, "    { %s _v = %s; %s = (_v != 0 && (_v & (_v - 1)) == 0); }\n", ct, e.emitOp(fn, rv.Elems[0]), dst)
	case "int_next_power_of_two":
		ct := e.cType(rv.Type)
		over := "gr_panic(\"attempt to add with overflow\");"
		if !e.debugOverflow {
			over = fmt.Sprintf("%s = 0;", dst)
		}
		fmt.Fprintf(out, "    { %s _v = %s; if (_v <= 1) { %s = 1; } else if (_v > ((%s)1 << (sizeof(%s)*8 - 1))) { %s } else { %s _p = 1; while (_p < _v) _p <<= 1; %s = _p; } }\n", ct, e.emitOp(fn, rv.Elems[0]), dst, ct, ct, over, ct, dst)
	case "int_checked_next_power_of_two":
		ct := e.cType(rv.Type.Elem)
		maxBit := fmt.Sprintf("((%s)1 << (sizeof(%s)*8 - 1))", ct, ct)
		fmt.Fprintf(out, "    { %s _v = %s; if (_v <= 1) { (%s).is_some = true; (%s).val = 1; } else if (_v > %s) { (%s).is_some = false; } else { %s _p = 1; while (_p < _v) _p <<= 1; (%s).is_some = true; (%s).val = _p; } }\n",
			ct, e.emitOp(fn, rv.Elems[0]), dst, dst, maxBit, dst, ct, dst, dst)
	default:
		if strings.HasSuffix(rv.Intrinsic, "_from_le_bytes") || strings.HasSuffix(rv.Intrinsic, "_from_ne_bytes") {
			fmt.Fprintf(out, "    memcpy(&(%s), (%s).data, sizeof(%s));\n", dst, e.emitOp(fn, rv.Elems[0]), dst)
			return nil
		}
		if strings.HasSuffix(rv.Intrinsic, "_from_be_bytes") {
			fmt.Fprintf(out, "    { uint8_t _b[sizeof(%s)]; for (size_t _i = 0; _i < sizeof(%s); _i++) _b[_i] = (%s).data[sizeof(%s) - 1 - _i]; memcpy(&(%s), _b, sizeof(%s)); }\n", dst, dst, e.emitOp(fn, rv.Elems[0]), dst, dst, dst)
			return nil
		}
		return fmt.Errorf("cgen: unsupported intrinsic `%s`", rv.Intrinsic)
	}
	return nil
}

func (e *emitter) emitFormatArgs(out *strings.Builder, fn *mir.Function, dst string, rv mir.Rvalue) {
	fmt.Fprintf(out, "    %s = gr_string_new();\n", dst)
	for _, piece := range rv.FmtPieces {
		if !piece.IsArg {
			if piece.Lit != "" {
				fmt.Fprintf(out, "    gr_string_push_bytes(&%s, %s, %d);\n", dst, cQuote(piece.Lit), len(piece.Lit))
			}
			continue
		}
		if piece.Arg < 0 || piece.Arg >= len(rv.Elems) {
			continue
		}
		arg := rv.Elems[piece.Arg]
		// The spec's # flag is what nested derived/std Debug impls and user
		// Formatters see while this argument is rendered.
		alt := 0
		if piece.Spec.Alternate {
			alt = 1
		}
		// `{:x?}` / `{:X?}`: Debug with integers in hex (debug_lower_hex).
		hex := 0
		switch piece.Spec.Trait {
		case "x?":
			hex = 'x'
		case "X?":
			hex = 'X'
		}
		specSet, specRestore := e.fmtSpecSetRestore(fn, arg, piece.Spec, rv.Elems)
		fmt.Fprintf(out, "    { int _alt_sv = gr_dbg_alt, _hex_sv = gr_dbg_hex; gr_dbg_alt = %d; gr_dbg_hex = %d;%s\n", alt, hex, specSet)
		e.emitFormatValue(out, fn, "&"+dst, arg, piece.Spec, rv.Elems)
		fmt.Fprintf(out, "    gr_dbg_alt = _alt_sv; gr_dbg_hex = _hex_sv;%s }\n", specRestore)
	}
}

func (e *emitter) emitFormatValue(out *strings.Builder, fn *mir.Function, bufExpr string, arg mir.Operand, spec syntax.FmtSpec, elems []mir.Operand) {
	ty := arg.Type()
	valS := e.emitOp(fn, arg)
	// Strip refs (and lock guards, whose Display / Debug are the guarded
	// value's) for formatting primitives / strings / structs.
	for ty != nil && (ty.Kind == mir.TyRef || ty.Kind == mir.TyMutexGuard || ty.Kind == mir.TyRwGuard || ((ty.Kind == mir.TyBox || ty.Kind == mir.TyRc) && ty.Elem != nil && (ty.Elem.IsNumeric() || ty.Elem.Kind == mir.TyBool || ty.Elem.Kind == mir.TyChar || ty.Elem.Kind == mir.TyStr || ty.Elem.Kind == mir.TyString))) {
		if ty.Kind == mir.TyRef || ty.Kind == mir.TyBox {
			valS = fmt.Sprintf("(*(%s))", valS)
		} else if ty.Kind == mir.TyRc {
			valS = fmt.Sprintf("(%s)->val", valS)
		} else {
			valS = fmt.Sprintf("(*((%s).val))", valS)
		}
		ty = ty.Elem
	}
	fillC := byte(' ')
	if spec.Zero {
		fillC = '0'
	}
	if spec.Fill != 0 && spec.Fill < 128 {
		fillC = byte(spec.Fill)
	}
	width, prec := strconv.Itoa(spec.Width), strconv.Itoa(spec.Prec)
	if spec.WidthArg >= 0 && spec.WidthArg < len(elems) {
		width = "(int)(" + e.derefFmtArg(fn, elems[spec.WidthArg]) + ")"
	}
	if spec.PrecArg >= 0 && spec.PrecArg < len(elems) {
		prec = "(int)(" + e.derefFmtArg(fn, elems[spec.PrecArg]) + ")"
	}
	numFill := byte(' ')
	if spec.Fill != 0 && spec.Fill < 128 {
		numFill = byte(spec.Fill)
	}
	// The spec's parts as C expressions: constants, or with spec.Runtime the
	// current Formatter's (gr_dbg_spec / gr_dbg_alt, set by the caller).
	fillS, alignS, numFillS := fmt.Sprintf("'%c'", fillC), strconv.Itoa(int(spec.Align)), strconv.Itoa(int(numFill))
	plusS, zeroS, altS := strconv.Itoa(boolInt(spec.Sign == '+')), strconv.Itoa(boolInt(spec.Zero)), strconv.Itoa(boolInt(spec.Alternate))
	if spec.Runtime {
		fillS = "(gr_dbg_spec.fill ? (char)gr_dbg_spec.fill : gr_dbg_spec.zero ? '0' : ' ')"
		alignS = "gr_dbg_spec.align"
		numFillS = "(gr_dbg_spec.fill ? (char)gr_dbg_spec.fill : ' ')"
		plusS, zeroS, altS = "gr_dbg_spec.plus", "gr_dbg_spec.zero", "gr_dbg_alt"
		width = "(gr_dbg_spec.has_width ? gr_dbg_spec.width : 0)"
		prec = "(gr_dbg_spec.has_prec ? gr_dbg_spec.prec : -1)"
	}
	numTrait := byte(0)
	if tb := strings.TrimSuffix(spec.Trait, "?"); len(tb) == 1 && strings.Contains("xXobeE", tb) {
		numTrait = tb[0]
	}
	// Debug in hex: scalars print as {:x} / {:X}, aggregates as Debug with
	// hex integers (gr_dbg_hex, set per piece).
	debug := spec.Trait == "?" || spec.Trait == "x?" || spec.Trait == "X?"

	if ty == nil || ty.Kind == mir.TyUnit {
		fmt.Fprintf(out, "    gr_fmt_push_padded(%s, gr_str_lit(\"()\", 2), %s, %s, %s, '<');\n", bufExpr, fillS, alignS, width)
		return
	}
	switch ty.Kind {
	case mir.TyBool:
		fmt.Fprintf(out, "    gr_fmt_bool(%s, %s, %s, %s, %s);\n", bufExpr, valS, fillS, alignS, width)
	case mir.TyChar:
		tc := e.nextTmp()
		if debug {
			e.ensureDebugEscape()
			fmt.Fprintf(out, "    gr_fmt_debug_char(%s, %s);\n", bufExpr, valS)
		} else {
			fmt.Fprintf(out, "    { gr_string %s = gr_string_new(); gr_string_push_char(&%s, %s); gr_fmt_push_str(%s, gr_string_as_str(%s), %s, %s, %s, %s); }\n",
				tc, tc, valS, bufExpr, tc, fillS, alignS, width, prec)
		}
	case mir.TyI8, mir.TyI16, mir.TyI32, mir.TyI64, mir.TyIsize, mir.TyI128,
		mir.TyU8, mir.TyU16, mir.TyU32, mir.TyU64, mir.TyUsize, mir.TyU128:
		in := e.intInfo(ty)
		neg, mag := "0", fmt.Sprintf("(unsigned __int128)(%s)(%s)", in.uct, valS)
		if in.signed && (numTrait == 0 || numTrait == 'e' || numTrait == 'E') {
			neg = fmt.Sprintf("((%s) < 0)", valS)
			mag = fmt.Sprintf("((%s) < 0 ? (unsigned __int128)0 - (unsigned __int128)(__int128)(%s) : (unsigned __int128)(%s))", valS, valS, valS)
		}
		fmt.Fprintf(out, "    gr_fmt_int(%s, %s, %s, %d, %s, %s, %s, %s, %s, %s);\n", bufExpr, mag, neg, numTrait, numFillS, alignS, width, plusS, zeroS, altS)
	case mir.TyF32, mir.TyF64:
		fmt.Fprintf(out, "    gr_fmt_float(%s, (double)(%s), %d, %d, %s, %s, %s, %s, %s, %s, %d);\n", bufExpr, valS, boolInt(ty.Kind == mir.TyF32), numTrait, numFillS, alignS, width, prec, plusS, zeroS, boolInt(debug))
	case mir.TyStr:
		if debug {
			e.ensureDebugEscape()
			fmt.Fprintf(out, "    gr_fmt_debug_str(%s, %s);\n", bufExpr, valS)
		} else {
			fmt.Fprintf(out, "    gr_fmt_push_str(%s, %s, %s, %s, %s, %s);\n", bufExpr, valS, fillS, alignS, width, prec)
		}
	case mir.TyString:
		if debug {
			e.ensureDebugEscape()
			fmt.Fprintf(out, "    gr_fmt_debug_str(%s, gr_string_as_str(%s));\n", bufExpr, valS)
		} else {
			fmt.Fprintf(out, "    gr_fmt_push_str(%s, gr_string_as_str(%s), %s, %s, %s, %s);\n", bufExpr, valS, fillS, alignS, width, prec)
		}
	case mir.TyVec:
		// Display of `char::to_uppercase()` / `to_lowercase()` (held as a
		// Vec<char>): the characters, padded like a string.
		if !debug && spec.Trait == "" && ty.Elem != nil && ty.Elem.Kind == mir.TyChar {
			ts, ti := e.nextTmp(), e.nextTmp()
			fmt.Fprintf(out, "    { gr_string %s = gr_string_new(); for (size_t %s = 0; %s < (%s).len; %s++) gr_string_push_char(&%s, (%s).ptr[%s]); gr_fmt_push_padded(%s, gr_string_as_str(%s), %s, %s, %s, '<'); }\n",
				ts, ti, ti, valS, ti, ts, valS, ti, bufExpr, ts, fillS, alignS, width)
			return
		}
		e.emitFormatValueRaw(out, bufExpr, valS, ty, debug)
	case mir.TyDynTrait:
		if dtDef := e.dynByKey[ty.Name]; dtDef != nil {
			slots := []string{"fmt"}
			if debug {
				slots = []string{"fmt_debug", "fmt"}
			}
			for _, want := range slots {
				for _, m := range dtDef.Methods {
					if m.Name == want {
						tv, tf := e.nextTmp(), e.nextTmp()
						fmt.Fprintf(out, "    { %s %s = %s; gr_fmt %s = { %s, gr_dbg_alt, gr_dbg_spec }; (%s.vt->m_%s)(%s.data, %s); }\n",
							e.cType(ty), tv, valS, tf, bufExpr, tv, want, tv, tf)
						return
					}
				}
			}
			if debug && dtDef.Trait == "Any" {
				// std's `impl Debug for dyn Any (+ Send + Sync)`.
				fmt.Fprintf(out, "    gr_fmt_push_padded(%s, gr_str_lit(\"Any { .. }\", 10), %s, %s, %s, '<');\n", bufExpr, fillS, alignS, width)
				return
			}
		}
		e.emitFormatValueRaw(out, bufExpr, valS, ty, debug)
	case mir.TyStruct, mir.TyEnum:
		if spec.Trait == "" {
			if msg := stdErrorDisplay(ty, valS); msg != "" {
				fmt.Fprintf(out, "    gr_fmt_push_padded(%s, %s, %s, %s, %s, '<');\n", bufExpr, msg, fillS, alignS, width)
				return
			}
		}
		// User `impl fmt::Display` (including generic impls like `impl<B> Display for Cow<B>`) for `{}`,
		// and `impl fmt::LowerHex` / `UpperHex` / .. for `{:x}` / `{:X}` / ...
		userTrait := "Display"
		if spec.Trait != "" {
			userTrait = mir.FmtSpecTrait(spec.Trait)
		}
		if userTrait != "" {
			if matched := e.userFmtFn(ty, userTrait); matched != "" {
				tv, tf := e.nextTmp(), e.nextTmp()
				fmt.Fprintf(out, "    { %s %s = %s; gr_fmt %s = { %s, gr_dbg_alt, gr_dbg_spec }; %s(&%s, %s); }\n",
					e.cType(ty), tv, valS, tf, bufExpr, matched, tv, tf)
				return
			}
		}
		e.emitFormatValueRaw(out, bufExpr, valS, ty, true)
	default:
		e.emitFormatValueRaw(out, bufExpr, valS, ty, debug)
	}
}

func (e *emitter) emitFormatValueRaw(out *strings.Builder, bufExpr, exprS string, ty *mir.Type, debugMode bool) {
	if ty == nil {
		return
	}
	for ty != nil && (ty.Kind == mir.TyRef || ty.Kind == mir.TyBox || ty.Kind == mir.TyRc || ty.Kind == mir.TyMutexGuard || ty.Kind == mir.TyRwGuard) {
		switch ty.Kind {
		case mir.TyRc:
			exprS = fmt.Sprintf("((%s)->val)", exprS)
		case mir.TyMutexGuard, mir.TyRwGuard:
			exprS = fmt.Sprintf("(*((%s).val))", exprS)
		default:
			exprS = fmt.Sprintf("(*(%s))", exprS)
		}
		ty = ty.Elem
	}
	if ty == nil || ty.Kind == mir.TyUnit {
		fmt.Fprintf(out, "      gr_string_push_cstr(%s, \"()\");\n", bufExpr)
		return
	}
	// Integers inside Debug honor {:x?} / {:X?} (gr_dbg_hex).
	intTrait := `""`
	if debugMode {
		intTrait = "gr_dbg_int_trait()"
	}
	switch ty.Kind {
	case mir.TyPtr, mir.TyFnPtr:
		// Pointer formatting, as rustc's Debug for raw and fn pointers: `0x..`.
		fmt.Fprintf(out, "      gr_fmt_u64(%s, (uint64_t)(uintptr_t)(%s), ' ', 0, 0, \"#x\");\n", bufExpr, exprS)
	case mir.TyBool:
		fmt.Fprintf(out, "      gr_fmt_bool(%s, %s, ' ', 0, 0);\n", bufExpr, exprS)
	case mir.TyChar:
		if debugMode {
			e.ensureDebugEscape()
			fmt.Fprintf(out, "      gr_fmt_debug_char(%s, %s);\n", bufExpr, exprS)
		} else {
			fmt.Fprintf(out, "      gr_string_push_char(%s, %s);\n", bufExpr, exprS)
		}
	case mir.TyI8, mir.TyI16, mir.TyI32, mir.TyI64, mir.TyIsize:
		fmt.Fprintf(out, "      gr_fmt_i64(%s, (int64_t)(%s), ' ', 0, 0, %s);\n", bufExpr, exprS, intTrait)
	case mir.TyI128:
		fmt.Fprintf(out, "      gr_fmt_i128(%s, %s, ' ', 0, 0, %s);\n", bufExpr, exprS, intTrait)
	case mir.TyU8, mir.TyU16, mir.TyU32, mir.TyU64, mir.TyUsize:
		fmt.Fprintf(out, "      gr_fmt_u64(%s, (uint64_t)(%s), ' ', 0, 0, %s);\n", bufExpr, exprS, intTrait)
	case mir.TyU128:
		fmt.Fprintf(out, "      gr_fmt_u128(%s, %s, ' ', 0, 0, %s);\n", bufExpr, exprS, intTrait)
	case mir.TyF32:
		fmt.Fprintf(out, "      gr_fmt_f32(%s, %s, ' ', 0, 0, -1, %d);\n", bufExpr, exprS, boolInt(debugMode))
	case mir.TyF64:
		fmt.Fprintf(out, "      gr_fmt_f64(%s, %s, ' ', 0, 0, -1, %d);\n", bufExpr, exprS, boolInt(debugMode))
	case mir.TyStr:
		if debugMode {
			e.ensureDebugEscape()
			fmt.Fprintf(out, "      gr_fmt_debug_str(%s, %s);\n", bufExpr, exprS)
		} else {
			fmt.Fprintf(out, "      gr_string_push_str(%s, %s);\n", bufExpr, exprS)
		}
	case mir.TyString:
		if debugMode {
			e.ensureDebugEscape()
			fmt.Fprintf(out, "      gr_fmt_debug_str(%s, gr_string_as_str(%s));\n", bufExpr, exprS)
		} else {
			fmt.Fprintf(out, "      gr_string_push_str(%s, gr_string_as_str(%s));\n", bufExpr, exprS)
		}
	case mir.TyVec, mir.TySlice, mir.TyArray:
		tv, ti := e.nextTmp(), e.nextTmp()
		n, elem := tv+".len", tv+".ptr["+ti+"]"
		if ty.Kind == mir.TyArray {
			n, elem = strconv.FormatInt(ty.Len, 10), tv+".data["+ti+"]"
		}
		fmt.Fprintf(out, "      { %s %s = %s;\n", e.cType(ty), tv, exprS)
		b := e.dbgOpen(out, bufExpr, "GR_DBG_LIST", "")
		fmt.Fprintf(out, "      for (size_t %s = 0; %s < %s; %s++) {\n", ti, ti, n, ti)
		e.dbgEntry(out, b, "", elem, ty.Elem)
		fmt.Fprintf(out, "      } gr_dbgb_finish(&%s); }\n", b)
	case mir.TyTuple:
		tv := e.nextTmp()
		fmt.Fprintf(out, "      { %s %s = %s;\n", e.cType(ty), tv, exprS)
		b := e.dbgOpen(out, bufExpr, "GR_DBG_TUPLE", "")
		for i, et := range ty.Elems {
			e.dbgEntry(out, b, "", fmt.Sprintf("%s.f%d", tv, i), et)
		}
		fmt.Fprintf(out, "      gr_dbgb_finish(&%s); }\n", b)
	case mir.TyOption:
		tv := e.nextTmp()
		fmt.Fprintf(out, "      { %s %s = %s; if (%s.is_some) {\n", e.cType(ty), tv, exprS, tv)
		b := e.dbgOpen(out, bufExpr, "GR_DBG_TUPLE", "Some")
		e.dbgEntry(out, b, "", tv+".val", ty.Elem)
		fmt.Fprintf(out, "      gr_dbgb_finish(&%s); } else { gr_string_push_cstr(%s, \"None\"); } }\n", b, bufExpr)
	case mir.TyResult:
		tv := e.nextTmp()
		fmt.Fprintf(out, "      { %s %s = %s; if (%s.is_ok) {\n", e.cType(ty), tv, exprS, tv)
		b := e.dbgOpen(out, bufExpr, "GR_DBG_TUPLE", "Ok")
		e.dbgEntry(out, b, "", tv+".u.ok", ty.Ok)
		fmt.Fprintf(out, "      gr_dbgb_finish(&%s); } else {\n", b)
		b = e.dbgOpen(out, bufExpr, "GR_DBG_TUPLE", "Err")
		e.dbgEntry(out, b, "", tv+".u.err", ty.Err)
		fmt.Fprintf(out, "      gr_dbgb_finish(&%s); } }\n", b)
	case mir.TyHashMap:
		// Entries in key order, as BTreeMap prints and as gorust iterates
		// maps (rustc's HashMap order is unspecified).
		tv, ti, tx := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "      { %s %s = %s; size_t _n = %s.len; size_t *_ord = %s_order(&%s);", e.cType(ty), tv, exprS, tv, e.cType(ty), tv)
		out.WriteString("\n")
		b := e.dbgOpen(out, bufExpr, "GR_DBG_MAP", "")
		fmt.Fprintf(out, "      for (size_t %s = 0; %s < _n; %s++) { size_t %s = _ord[%s];\n", ti, ti, ti, tx, ti)
		fmt.Fprintf(out, "      gr_dbgb_begin(&%s, gr_str_lit(\"\", 0));\n", b)
		e.emitFormatValueRaw(out, b+".buf", fmt.Sprintf("%s.ptr[%s].key", tv, tx), ty.Key, true)
		fmt.Fprintf(out, "      gr_string_push_cstr(%s.buf, \": \");\n", b)
		e.emitFormatValueRaw(out, b+".buf", fmt.Sprintf("%s.ptr[%s].val", tv, tx), ty.Val, true)
		fmt.Fprintf(out, "      gr_dbgb_end(&%s);\n", b)
		fmt.Fprintf(out, "      } gr_dbgb_finish(&%s); free(_ord); }\n", b)
	case mir.TyHashSet:
		tv, ti, tx := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "      { %s %s = %s; size_t _n = %s.len; size_t *_ord = %s_order(&%s);", e.cType(ty), tv, exprS, tv, e.cType(ty), tv)
		out.WriteString("\n")
		b := e.dbgOpen(out, bufExpr, "GR_DBG_SET", "")
		fmt.Fprintf(out, "      for (size_t %s = 0; %s < _n; %s++) { size_t %s = _ord[%s];\n", ti, ti, ti, tx, ti)
		e.dbgEntry(out, b, "", fmt.Sprintf("%s.ptr[%s]", tv, tx), ty.Elem)
		fmt.Fprintf(out, "      } gr_dbgb_finish(&%s); free(_ord); }\n", b)
	case mir.TyAtomic:
		e.emitFormatValueRaw(out, bufExpr, "("+exprS+").val", ty.Elem, debugMode)
	case mir.TyMutex, mir.TyRwLock:
		tv, fr := e.nextTmp(), e.nextTmp()
		name, tryLock, unlock, poisoned := "Mutex", "pthread_mutex_trylock(&%s.mu.m)", "pthread_mutex_unlock(&%s.mu.m)", tv+".mu.poisoned"
		if ty.Kind == mir.TyRwLock {
			name, tryLock, unlock, poisoned = "RwLock", "pthread_rwlock_tryrdlock(&%s.rw)", "pthread_rwlock_unlock(&%s.rw)", "false"
		}
		// The state is probed on a copy of the lock: try_lock on it reports
		// whether the original is held without disturbing it.
		fmt.Fprintf(out, "      { %s %s = %s; bool %s = %s == 0; if (%s) %s;\n", e.cType(ty), tv, exprS, fr, fmt.Sprintf(tryLock, tv), fr, fmt.Sprintf(unlock, tv))
		b := e.dbgOpen(out, bufExpr, "GR_DBG_STRUCT", name)
		fmt.Fprintf(out, "      if (%s) {\n", fr)
		e.dbgEntry(out, b, "data", tv+".val", ty.Elem)
		fmt.Fprintf(out, "      } else { gr_dbgb_begin(&%s, gr_str_lit(\"data\", 4)); gr_string_push_cstr(%s.buf, \"<locked>\"); gr_dbgb_end(&%s); }\n", b, b, b)
		fmt.Fprintf(out, "      gr_dbgb_begin(&%s, gr_str_lit(\"poisoned\", 8)); gr_string_push_cstr(%s.buf, %s ? \"true\" : \"false\"); gr_dbgb_end(&%s);\n", b, b, poisoned, b)
		fmt.Fprintf(out, "      gr_dbgb_finish_non_exhaustive(&%s); }\n", b)
	case mir.TyCell, mir.TyRefCell:
		tv := e.nextTmp()
		name := "Cell"
		if ty.Kind == mir.TyRefCell {
			name = "RefCell"
		}
		fmt.Fprintf(out, "      { %s %s = %s;\n", e.cType(ty), tv, exprS)
		b := e.dbgOpen(out, bufExpr, "GR_DBG_STRUCT", name)
		if ty.Kind == mir.TyRefCell {
			fmt.Fprintf(out, "      if (%s.flag < 0) { gr_dbgb_begin(&%s, gr_str_lit(\"value\", 5)); gr_string_push_cstr(%s.buf, \"<borrowed>\"); gr_dbgb_end(&%s); } else {\n", tv, b, b, b)
		}
		e.dbgEntry(out, b, "value", tv+".val", ty.Elem)
		if ty.Kind == mir.TyRefCell {
			out.WriteString("      }\n")
		}
		fmt.Fprintf(out, "      gr_dbgb_finish(&%s); }\n", b)
	case mir.TyWeak:
		fmt.Fprintf(out, "      gr_string_push_cstr(%s, \"(Weak)\");\n", bufExpr)
	case mir.TyStruct, mir.TyEnum:
		if debugMode {
			if userFmt := e.userFmtFn(ty, "Debug"); userFmt != "" {
				tv, tf := e.nextTmp(), e.nextTmp()
				fmt.Fprintf(out, "      { %s %s = %s; gr_fmt %s = { %s, gr_dbg_alt, gr_dbg_spec }; %s(&%s, %s); }\n",
					e.cType(ty), tv, exprS, tf, bufExpr, userFmt, tv, tf)
				return
			}
		}
		if ty.Kind == mir.TyEnum {
			if enDef := e.enumByKey[ty.Name]; enDef != nil {
				fnName := e.ensureDbgHelper(ty)
				fmt.Fprintf(out, "      %s(%s, %s);\n", fnName, bufExpr, exprS)
				return
			}
			fmt.Fprintf(out, "      gr_string_push_cstr(%s, %s);\n", bufExpr, cQuote("<"+ty.Name+">"))
			return
		}
		if stDef := e.structByKey[ty.Name]; stDef != nil {
			fnName := e.ensureDbgHelper(ty)
			fmt.Fprintf(out, "      %s(%s, %s);\n", fnName, bufExpr, exprS)
			return
		}
		fmt.Fprintf(out, "      gr_string_push_cstr(%s, %s);\n", bufExpr, cQuote("<"+ty.Name+">"))
	case mir.TyDynTrait:
		if dtDef := e.dynByKey[ty.Name]; dtDef != nil {
			slots := []string{"fmt"}
			if debugMode {
				slots = []string{"fmt_debug", "fmt"}
			}
			for _, want := range slots {
				for _, m := range dtDef.Methods {
					if m.Name == want {
						tv, tf := e.nextTmp(), e.nextTmp()
						fmt.Fprintf(out, "      { %s %s = %s; gr_fmt %s = { %s, gr_dbg_alt, gr_dbg_spec }; (%s.vt->m_%s)(%s.data, %s); }\n",
							e.cType(ty), tv, exprS, tf, bufExpr, tv, want, tv, tf)
						return
					}
				}
			}
			if debugMode && dtDef.Trait == "Any" {
				// std's `impl Debug for dyn Any (+ Send + Sync)`, nested
				// (`Err(Any { .. })` of a joined thread's panic).
				fmt.Fprintf(out, "      gr_string_push_cstr(%s, \"Any { .. }\");\n", bufExpr)
				return
			}
		}
		fmt.Fprintf(out, "      gr_string_push_cstr(%s, %s);\n", bufExpr, cQuote("<"+ty.String()+">"))
	default:
		fmt.Fprintf(out, "      gr_string_push_cstr(%s, %s);\n", bufExpr, cQuote("<"+ty.String()+">"))
	}
}

// userFmtFn returns the monomorphized user `impl fmt::<trait> for ty` fmt
// function (`gr_fn_<ty>__<trait>__fmt`, generic impls with a suffix), or "".
// It is forward-declared ahead of the helpers, which may call it.
func (e *emitter) userFmtFn(ty *mir.Type, trait string) string {
	name := "gr_fn_" + ty.Mangle() + "__" + trait + "__fmt"
	found := e.fnByName[name]
	if found == nil {
		pfx := name + "__"
		for _, fn := range e.prog.Functions {
			if strings.HasPrefix(fn.Name, pfx) {
				found = fn
				break
			}
		}
	}
	if found == nil {
		return ""
	}
	if key := "proto:" + found.Name; !e.emittedHelp[key] {
		e.emittedHelp[key] = true
		fmt.Fprintf(&e.eqFwdDecls, "%s;\n", e.fnSignature(found))
	}
	return found.Name
}

func (e *emitter) ensureDbgHelper(ty *mir.Type) string {
	e.ensureType(ty)
	fnName := "gr_dbg_" + ty.Mangle()
	if e.emittedHelp[fnName] {
		return fnName
	}
	e.emittedHelp[fnName] = true
	ct := e.cType(ty)
	fmt.Fprintf(&e.eqFwdDecls, "static void %s(gr_string *buf, %s val);\n", fnName, ct)

	var body strings.Builder
	fmt.Fprintf(&body, "static void %s(gr_string *buf, %s val) {\n", fnName, ct)
	switch ty.Kind {
	case mir.TyStruct:
		stDef := e.structByKey[ty.Name]
		if sep, ok := stdRangeSep[stDef.Rust]; ok && strings.HasPrefix(ty.Name, "gr_ty_std__") {
			// std ranges print as `a..b`, `a..=b`, `a..`, `..b`, `..=b`.
			for _, fld := range stDef.Fields {
				if fld.Name == "end" {
					fmt.Fprintf(&body, "    gr_string_push_cstr(buf, %s);\n", cQuote(sep))
				}
				if fld.Name == "start" || fld.Name == "end" {
					e.emitFormatValueRaw(&body, "buf", "val.f_"+fld.Name, fld.Type, true)
				}
			}
			if stDef.Rust == "RangeFrom" {
				body.WriteString("    gr_string_push_cstr(buf, \"..\");\n")
			}
		} else if len(stDef.Fields) == 0 {
			fmt.Fprintf(&body, "    gr_string_push_cstr(buf, %s);\n", cQuote(stDef.Rust))
		} else {
			e.emitDbgFields(&body, stDef.Rust, stDef.Tuple, stDef.Fields, "val.")
		}
	case mir.TyEnum:
		enDef := e.enumByKey[ty.Name]
		body.WriteString("    switch (val.tag) {\n")
		for vi, v := range enDef.Variants {
			fmt.Fprintf(&body, "    case %dLL: {\n", v.Disc)
			if len(v.Fields) == 0 {
				fmt.Fprintf(&body, "        gr_string_push_cstr(buf, %s);\n", cQuote(v.Name))
			} else {
				e.emitDbgFields(&body, v.Name, v.Tuple, v.Fields, fmt.Sprintf("val.u.v%d.", vi))
			}
			body.WriteString("        break; }\n")
		}
		body.WriteString("    }\n")
	}
	body.WriteString("}\n")
	e.eqDecls.WriteString(body.String())
	return fnName
}

// stdRangeSep is the separator Debug prints before a std range's end.
var stdRangeSep = map[string]string{"Range": "..", "RangeInclusive": "..=", "RangeFrom": "", "RangeTo": "..", "RangeToInclusive": "..="}

// emitDbgFields writes derived Debug of a struct or variant named name into
// buf: debug_tuple for tuple fields, debug_struct for named fields. acc is
// the C accessor prefix of the fields ("val." or "val.u.vN.").
func (e *emitter) emitDbgFields(out *strings.Builder, name string, tuple bool, fields []mir.Field, acc string) {
	kind := "GR_DBG_STRUCT"
	if tuple {
		kind = "GR_DBG_TUPLE"
	}
	b := e.dbgOpen(out, "buf", kind, name)
	for _, fld := range fields {
		label := fld.Name
		if tuple {
			label = ""
		}
		e.dbgEntry(out, b, label, acc+"f_"+fld.Name, fld.Type)
	}
	fmt.Fprintf(out, "      gr_dbgb_finish(&%s);\n", b)
}

// dbgOpen declares a Debug builder writing to bufExpr with the inherited #
// flag and returns its C variable.
func (e *emitter) dbgOpen(out *strings.Builder, bufExpr, kind, name string) string {
	b := e.nextTmp()
	fmt.Fprintf(out, "      gr_dbgb %s = gr_dbgb_new(%s, gr_dbg_alt, %s, gr_str_lit(%s, %d));\n", b, bufExpr, kind, cQuote(name), len(name))
	return b
}

// dbgEntry emits one builder entry: a field label (named struct fields only)
// and the Debug of value valS of type ty.
func (e *emitter) dbgEntry(out *strings.Builder, b, label, valS string, ty *mir.Type) {
	fmt.Fprintf(out, "      gr_dbgb_begin(&%s, gr_str_lit(%s, %d));\n", b, cQuote(label), len(label))
	e.emitFormatValueRaw(out, b+".buf", valS, ty, true)
	fmt.Fprintf(out, "      gr_dbgb_end(&%s);\n", b)
}

func (e *emitter) needsStructuralEq(lt, rt *mir.Type) bool {
	if lt == nil || rt == nil {
		return false
	}
	isAgg := func(t *mir.Type) bool {
		switch t.Kind {
		case mir.TyArray, mir.TySlice, mir.TyTuple, mir.TyStruct, mir.TyEnum, mir.TyOption, mir.TyResult, mir.TyVec, mir.TyString, mir.TyStr, mir.TyBox, mir.TyRef, mir.TyHashMap, mir.TyHashSet, mir.TyCell, mir.TyRefCell, mir.TyRc:
			return true
		}
		return false
	}
	if lt.Kind == mir.TyRef && rt.Kind == mir.TyRef {
		return true
	}
	return isAgg(lt) || isAgg(rt)
}

func (e *emitter) emitStructuralEqExpr(lt, rt *mir.Type, ls, rs string) string {
	// Auto-deref matching refs/boxes/Rcs for Rust's `&T == &T` value equality!
	for lt != nil && (lt.Kind == mir.TyRef || lt.Kind == mir.TyBox || lt.Kind == mir.TyRc) {
		if lt.Kind == mir.TyRc {
			ls = fmt.Sprintf("(%s)->val", ls)
		} else {
			ls = fmt.Sprintf("(*(%s))", ls)
		}
		lt = lt.Elem
	}
	for rt != nil && (rt.Kind == mir.TyRef || rt.Kind == mir.TyBox || rt.Kind == mir.TyRc) {
		if rt.Kind == mir.TyRc {
			rs = fmt.Sprintf("(%s)->val", rs)
		} else {
			rs = fmt.Sprintf("(*(%s))", rs)
		}
		rt = rt.Elem
	}
	if lt == nil || rt == nil {
		return "true"
	}
	if lt.Kind == mir.TyCell || lt.Kind == mir.TyRefCell {
		if rt.Kind == lt.Kind {
			return e.emitStructuralEqExpr(lt.Elem, rt.Elem, "("+ls+").val", "("+rs+").val")
		}
	}
	if lt.Kind == mir.TyUnit && rt.Kind == mir.TyUnit {
		return "true"
	}
	if lt.IsNumeric() || lt.Kind == mir.TyBool || lt.Kind == mir.TyChar || lt.Kind == mir.TyPtr || lt.Kind == mir.TyFnPtr {
		return fmt.Sprintf("((%s) == (%s))", ls, rs)
	}
	if (lt.Kind == mir.TyStr || lt.Kind == mir.TyString) && (rt.Kind == mir.TyStr || rt.Kind == mir.TyString) {
		if lt.Kind == mir.TyString {
			ls = fmt.Sprintf("gr_string_as_str(%s)", ls)
		}
		if rt.Kind == mir.TyString {
			rs = fmt.Sprintf("gr_string_as_str(%s)", rs)
		}
		return fmt.Sprintf("gr_str_eq(%s, %s)", ls, rs)
	}
	// Cross-type sequence comparison: Vec<T> / &[T] / [T; N]
	isSeq := func(t *mir.Type) bool {
		return t.Kind == mir.TyVec || t.Kind == mir.TySlice || t.Kind == mir.TyArray
	}
	if isSeq(lt) && isSeq(rt) && !mir.TypeEq(lt, rt) {
		slTy := &mir.Type{Kind: mir.TySlice, Elem: lt.Elem}
		e.ensureType(slTy)
		toSlice := func(t *mir.Type, s string) string {
			sc := e.cType(slTy)
			switch t.Kind {
			case mir.TySlice:
				return s
			case mir.TyVec:
				return fmt.Sprintf("((%s){ (%s).ptr, (%s).len })", sc, s, s)
			case mir.TyArray:
				return fmt.Sprintf("((%s){ (%s).data, %d })", sc, s, t.Len)
			}
			return s
		}
		fnName := e.ensureEqHelper(slTy)
		return fmt.Sprintf("%s(%s, %s)", fnName, toSlice(lt, ls), toSlice(rt, rs))
	}
	fnName := e.ensureEqHelper(lt)
	return fmt.Sprintf("%s(%s, %s)", fnName, ls, rs)
}

func (e *emitter) ensureEqHelper(t *mir.Type) string {
	e.ensureType(t)
	fnName := "gr_eq_" + t.Mangle()
	if e.emittedHelp[fnName] {
		return fnName
	}
	e.emittedHelp[fnName] = true
	ct := e.cType(t)
	fmt.Fprintf(&e.eqFwdDecls, "static inline bool %s(%s a, %s b);\n", fnName, ct, ct)

	var body strings.Builder
	fmt.Fprintf(&body, "static inline bool %s(%s a, %s b) {\n", fnName, ct, ct)
	switch t.Kind {
	case mir.TyArray:
		fmt.Fprintf(&body, "    for (size_t i = 0; i < %d; i++) if (!(%s)) return false;\n", t.Len, e.emitStructuralEqExpr(t.Elem, t.Elem, "a.data[i]", "b.data[i]"))
		body.WriteString("    return true;\n")
	case mir.TySlice, mir.TyVec:
		body.WriteString("    if (a.len != b.len) return false;\n")
		fmt.Fprintf(&body, "    for (size_t i = 0; i < a.len; i++) if (!(%s)) return false;\n", e.emitStructuralEqExpr(t.Elem, t.Elem, "a.ptr[i]", "b.ptr[i]"))
		body.WriteString("    return true;\n")
	case mir.TyTuple:
		for i, et := range t.Elems {
			fmt.Fprintf(&body, "    if (!(%s)) return false;\n", e.emitStructuralEqExpr(et, et, fmt.Sprintf("a.f%d", i), fmt.Sprintf("b.f%d", i)))
		}
		body.WriteString("    return true;\n")
	case mir.TyOption:
		body.WriteString("    if (a.is_some != b.is_some) return false;\n")
		fmt.Fprintf(&body, "    if (!a.is_some) return true;\n    return %s;\n", e.emitStructuralEqExpr(t.Elem, t.Elem, "a.val", "b.val"))
	case mir.TyResult:
		body.WriteString("    if (a.is_ok != b.is_ok) return false;\n")
		fmt.Fprintf(&body, "    if (a.is_ok) return %s;\n    return %s;\n",
			e.emitStructuralEqExpr(t.Ok, t.Ok, "a.u.ok", "b.u.ok"),
			e.emitStructuralEqExpr(t.Err, t.Err, "a.u.err", "b.u.err"))
	case mir.TyStruct:
		if stDef := e.structByKey[t.Name]; stDef != nil {
			for _, f := range stDef.Fields {
				fmt.Fprintf(&body, "    if (!(%s)) return false;\n", e.emitStructuralEqExpr(f.Type, f.Type, "a.f_"+f.Name, "b.f_"+f.Name))
			}
		}
		body.WriteString("    return true;\n")
	case mir.TyEnum:
		body.WriteString("    if (a.tag != b.tag) return false;\n")
		if enDef := e.enumByKey[t.Name]; enDef != nil {
			body.WriteString("    switch (a.tag) {\n")
			for vi, v := range enDef.Variants {
				if len(v.Fields) == 0 {
					continue
				}
				fmt.Fprintf(&body, "        case %dLL:\n", v.Disc)
				for _, f := range v.Fields {
					fmt.Fprintf(&body, "            if (!(%s)) return false;\n",
						e.emitStructuralEqExpr(f.Type, f.Type, fmt.Sprintf("a.u.v%d.f_%s", vi, f.Name), fmt.Sprintf("b.u.v%d.f_%s", vi, f.Name)))
				}
				body.WriteString("            return true;\n")
			}
			body.WriteString("        default: return true;\n    }\n")
		} else {
			body.WriteString("    return true;\n")
		}
	case mir.TyHashSet:
		// Same length and every element of a is in b.
		cname := e.cType(t)
		body.WriteString("    if (a.len != b.len) return false;\n")
		fmt.Fprintf(&body, "    for (size_t i = 0; i < a.len; i++) if (!%s_contains(&b, a.ptr[i])) return false;\n    return true;\n", cname)
	case mir.TyHashMap:
		// Same length and every key of a maps to an equal value in b
		// (insertion order is not part of map equality).
		cname := e.cType(t)
		body.WriteString("    if (a.len != b.len) return false;\n")
		fmt.Fprintf(&body, "    for (size_t i = 0; i < a.len; i++) {\n        %s *p = %s_find(&b, a.ptr[i].key);\n        if (!p || !(%s)) return false;\n    }\n    return true;\n",
			e.cType(t.Val), cname, e.emitStructuralEqExpr(t.Val, t.Val, "a.ptr[i].val", "(*p)"))
	default:
		body.WriteString("    return memcmp(&a, &b, sizeof(a)) == 0;\n")
	}
	body.WriteString("}\n")
	e.eqDecls.WriteString(body.String())
	return fnName
}

// needsStructuralCmp reports whether `<`/`>` on t compares values field by
// field (derived PartialOrd, references, sequences) rather than as a C scalar.
func needsStructuralCmp(t *mir.Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case mir.TyTuple, mir.TyStruct, mir.TyEnum, mir.TyOption, mir.TyResult, mir.TyArray, mir.TySlice, mir.TyVec, mir.TyRef, mir.TyBox, mir.TyRc:
		return true
	}
	return false
}

// emitStructuralCmpExpr returns a C int expression ordering ls against rs
// (-1, 0, 1, or 2 when unordered: partial_cmp is None, as for NaN) the way
// derived PartialOrd/Ord does: scalars by value, strings and sequences
// lexicographically, tuples and structs field by field (the first unequal
// or unordered field decides), enums by discriminant then payload, None
// before Some, Ok before Err.
func (e *emitter) emitStructuralCmpExpr(t *mir.Type, ls, rs string) string {
	for t != nil && (t.Kind == mir.TyRef || t.Kind == mir.TyBox || t.Kind == mir.TyRc) {
		if t.Kind == mir.TyRc {
			ls, rs = fmt.Sprintf("(%s)->val", ls), fmt.Sprintf("(%s)->val", rs)
		} else {
			ls, rs = fmt.Sprintf("(*(%s))", ls), fmt.Sprintf("(*(%s))", rs)
		}
		t = t.Elem
	}
	if t == nil || t.Kind == mir.TyUnit {
		return "0"
	}
	if t.IsFloat() {
		return fmt.Sprintf("((%s) == (%s) ? 0 : (%s) < (%s) ? -1 : (%s) > (%s) ? 1 : 2)", ls, rs, ls, rs, ls, rs)
	}
	if t.IsNumeric() || t.Kind == mir.TyBool || t.Kind == mir.TyChar || t.Kind == mir.TyPtr {
		return fmt.Sprintf("(((%s) > (%s)) - ((%s) < (%s)))", ls, rs, ls, rs)
	}
	if t.Kind == mir.TyStr {
		return fmt.Sprintf("gr_str_cmp(%s, %s)", ls, rs)
	}
	if t.Kind == mir.TyString {
		return fmt.Sprintf("gr_str_cmp(gr_string_as_str(%s), gr_string_as_str(%s))", ls, rs)
	}
	return fmt.Sprintf("%s(%s, %s)", e.ensureCmpHelper(t), ls, rs)
}

// cmpRel turns a structural comparison result c (see emitStructuralCmpExpr)
// into the value of the relational operator op: unordered is false for all.
func cmpRel(c, op string) string {
	switch op {
	case "<":
		return fmt.Sprintf("(%s == -1)", c)
	case "<=":
		return fmt.Sprintf("(%s == -1 || %s == 0)", c, c)
	case ">":
		return fmt.Sprintf("(%s == 1)", c)
	}
	return fmt.Sprintf("(%s == 0 || %s == 1)", c, c)
}

func (e *emitter) ensureCmpHelper(t *mir.Type) string {
	e.ensureType(t)
	fnName := "gr_cmp_" + t.Mangle()
	if e.emittedHelp[fnName] {
		return fnName
	}
	e.emittedHelp[fnName] = true
	ct := e.cType(t)
	fmt.Fprintf(&e.eqFwdDecls, "static inline int %s(%s a, %s b);\n", fnName, ct, ct)

	var body strings.Builder
	fmt.Fprintf(&body, "static inline int %s(%s a, %s b) {\n    int c;\n", fnName, ct, ct)
	field := func(ft *mir.Type, l, r string) {
		fmt.Fprintf(&body, "    if ((c = %s) != 0) return c;\n", e.emitStructuralCmpExpr(ft, l, r))
	}
	switch t.Kind {
	case mir.TyArray:
		fmt.Fprintf(&body, "    for (size_t i = 0; i < %d; i++) if ((c = %s) != 0) return c;\n", t.Len, e.emitStructuralCmpExpr(t.Elem, "a.data[i]", "b.data[i]"))
	case mir.TySlice, mir.TyVec:
		fmt.Fprintf(&body, "    for (size_t i = 0; i < a.len && i < b.len; i++) if ((c = %s) != 0) return c;\n", e.emitStructuralCmpExpr(t.Elem, "a.ptr[i]", "b.ptr[i]"))
		body.WriteString("    return (a.len > b.len) - (a.len < b.len);\n")
	case mir.TyTuple:
		for i, et := range t.Elems {
			field(et, fmt.Sprintf("a.f%d", i), fmt.Sprintf("b.f%d", i))
		}
	case mir.TyOption:
		body.WriteString("    if (a.is_some != b.is_some) return a.is_some ? 1 : -1;\n    if (!a.is_some) return 0;\n")
		field(t.Elem, "a.val", "b.val")
	case mir.TyResult:
		body.WriteString("    if (a.is_ok != b.is_ok) return a.is_ok ? -1 : 1;\n")
		fmt.Fprintf(&body, "    if (a.is_ok) return %s;\n    return %s;\n", e.emitStructuralCmpExpr(t.Ok, "a.u.ok", "b.u.ok"), e.emitStructuralCmpExpr(t.Err, "a.u.err", "b.u.err"))
	case mir.TyStruct:
		if stDef := e.structByKey[t.Name]; stDef != nil {
			for _, f := range stDef.Fields {
				field(f.Type, "a.f_"+f.Name, "b.f_"+f.Name)
			}
		}
	case mir.TyEnum:
		body.WriteString("    if (a.tag != b.tag) return (a.tag > b.tag) - (a.tag < b.tag);\n")
		if enDef := e.enumByKey[t.Name]; enDef != nil {
			body.WriteString("    switch (a.tag) {\n")
			for vi, v := range enDef.Variants {
				if len(v.Fields) == 0 {
					continue
				}
				fmt.Fprintf(&body, "        case %dLL:\n", v.Disc)
				for _, f := range v.Fields {
					fmt.Fprintf(&body, "            if ((c = %s) != 0) return c;\n",
						e.emitStructuralCmpExpr(f.Type, fmt.Sprintf("a.u.v%d.f_%s", vi, f.Name), fmt.Sprintf("b.u.v%d.f_%s", vi, f.Name)))
				}
				body.WriteString("            return 0;\n")
			}
			body.WriteString("        default: return 0;\n    }\n")
		}
	default:
		body.WriteString("    return memcmp(&a, &b, sizeof(a));\n")
	}
	body.WriteString("    (void)c;\n    return 0;\n}\n")
	e.eqDecls.WriteString(body.String())
	return fnName
}

func (e *emitter) emitTerm(out *strings.Builder, fn *mir.Function, t mir.Terminator) error {
	switch t.Kind {
	case mir.TermGoto:
		fmt.Fprintf(out, "    goto bb%d;\n", t.Target)
	case mir.TermSwitchInt:
		fmt.Fprintf(out, "    switch ((int64_t)(%s)) {\n", e.emitOp(fn, t.Discr))
		for _, sw := range t.Targets {
			fmt.Fprintf(out, "        case %dLL: goto bb%d;\n", sw.Value, sw.Target)
		}
		fmt.Fprintf(out, "        default: goto bb%d;\n", t.Otherwise)
		out.WriteString("    }\n")
	case mir.TermCall:
		var args []string
		for _, a := range t.Args {
			args = append(args, e.emitOp(fn, a))
		}
		callee := t.Callee
		if t.IsExtern {
			callee = "gr_ext_" + callee
		}
		callExpr := fmt.Sprintf("%s(%s)", callee, strings.Join(args, ", "))
		if t.DynRecv != nil {
			recvS := e.emitOp(fn, *t.DynRecv)
			dynArgs := append([]string{fmt.Sprintf("(%s).data", recvS)}, args...)
			callExpr = fmt.Sprintf("((%s).vt->m_%s)(%s)", recvS, t.DynMethod, strings.Join(dynArgs, ", "))
		} else if t.Indirect != nil {
			callExpr = fmt.Sprintf("(%s)(%s)", e.emitOp(fn, *t.Indirect), strings.Join(args, ", "))
		}
		if t.Dest != nil && t.Dest.Type != nil && t.Dest.Type.Kind != mir.TyUnit && t.Dest.Type.Kind != mir.TyNever {
			fmt.Fprintf(out, "    %s = %s;\n", e.emitPlace(fn, *t.Dest), callExpr)
		} else {
			fmt.Fprintf(out, "    %s;\n", callExpr)
		}
		fmt.Fprintf(out, "    goto bb%d;\n", t.Next)
	case mir.TermReturn:
		if fn.RetType == nil || fn.RetType.Kind == mir.TyUnit || fn.RetType.Kind == mir.TyNever {
			out.WriteString("    return;\n")
		} else {
			out.WriteString("    return _0;\n")
		}
	case mir.TermUnreachable:
		out.WriteString("    gr_panic(\"entered unreachable code\");\n")
	case mir.TermPanic:
		if t.PanicStatic {
			fmt.Fprintf(out, "    gr_panic_static(%s);\n", e.emitOp(fn, t.PanicMsg))
		} else {
			fmt.Fprintf(out, "    gr_panic_str(%s);\n", e.emitOp(fn, t.PanicMsg))
		}
	}
	return nil
}

func (e *emitter) emitVTable(out *strings.Builder, vt *mir.VTableDef) {
	dt := e.dynByKey[vt.DynName]
	if dt == nil {
		return
	}
	implC := e.cType(vt.ImplType)
	dropName := "NULL"
	if vt.DropFn != "" {
		dropName = vt.Name + "_drop"
		fmt.Fprintf(out, "static void %s(void *_p) { %s((%s *)_p); }\n", dropName, vt.DropFn, implC)
	}
	var slots []string
	rsize, ralign := fmt.Sprintf("sizeof(%s)", implC), fmt.Sprintf("_Alignof(%s)", implC)
	if vt.HasRustLayout {
		rsize, ralign = fmt.Sprintf("%d", vt.RustSize), fmt.Sprintf("%d", vt.RustAlign)
	}
	slots = append(slots, dropName, fmt.Sprintf("_Alignof(%s)", implC), rsize, ralign, fmt.Sprintf("%dULL", vt.TypeID))
	for i, m := range dt.Methods {
		trampName := fmt.Sprintf("%s_m%d", vt.Name, i)
		retC := e.cType(m.Ret)
		isVoid := m.Ret == nil || m.Ret.Kind == mir.TyUnit || m.Ret.Kind == mir.TyNever
		if isVoid {
			retC = "void"
		}
		ps := []string{"void *_p"}
		var callArgs []string
		for pi, pt := range m.Params {
			an := fmt.Sprintf("_a%d", pi)
			ps = append(ps, fmt.Sprintf("%s %s", e.cType(pt), an))
			callArgs = append(callArgs, an)
		}
		fmt.Fprintf(out, "static %s %s(%s) {\n", retC, trampName, strings.Join(ps, ", "))
		if vt.IsFnPtr && i == 0 {
			if isVoid {
				fmt.Fprintf(out, "    (*(%s *)_p)(%s);\n", implC, strings.Join(callArgs, ", "))
			} else {
				fmt.Fprintf(out, "    return (*(%s *)_p)(%s);\n", implC, strings.Join(callArgs, ", "))
			}
		} else if i < len(vt.Methods) && vt.Methods[i] != "" {
			selfExpr := fmt.Sprintf("(%s *)_p", implC)
			if i < len(vt.ByVal) && vt.ByVal[i] {
				selfExpr = fmt.Sprintf("(*(%s *)_p)", implC)
			}
			allArgs := append([]string{selfExpr}, callArgs...)
			if isVoid {
				fmt.Fprintf(out, "    %s(%s);\n", vt.Methods[i], strings.Join(allArgs, ", "))
			} else {
				fmt.Fprintf(out, "    return %s(%s);\n", vt.Methods[i], strings.Join(allArgs, ", "))
			}
		} else if (m.Name == "next" || m.Name == "next_back") && m.Ret != nil && m.Ret.Kind == mir.TyOption && vt.ImplType != nil && vt.ImplType.Kind == mir.TyVec {
			fmt.Fprintf(out, "    %s *v = (%s *)_p; %s r; memset(&r, 0, sizeof(r));\n", implC, implC, retC)
			if mir.TypeEq(vt.ImplType.Elem, m.Ret.Elem) {
				if m.Name == "next" {
					fmt.Fprintf(out, "    if (v->len > 0) { r.is_some = true; r.val = %s_remove(v, 0); }\n", implC)
				} else {
					fmt.Fprintf(out, "    if (v->len > 0) { r.is_some = true; r.val = v->ptr[--v->len]; }\n")
				}
			} else {
				out.WriteString("    (void)v;\n")
			}
			out.WriteString("    return r;\n")
		} else if (m.Name == "next" || m.Name == "next_back") && m.Ret != nil && m.Ret.Kind == mir.TyOption && vt.ImplType != nil && vt.ImplType.Kind == mir.TySlice {
			fmt.Fprintf(out, "    %s *s = (%s *)_p; %s r; memset(&r, 0, sizeof(r));\n", implC, implC, retC)
			valExpr := "&s->ptr[0]"
			backExpr := "&s->ptr[s->len]"
			if m.Ret.Elem != nil && m.Ret.Elem.Kind != mir.TyRef {
				valExpr = "s->ptr[0]"
				backExpr = "s->ptr[s->len]"
			}
			if m.Name == "next" {
				fmt.Fprintf(out, "    if (s->len > 0) { r.is_some = true; r.val = %s; s->ptr++; s->len--; }\n", valExpr)
			} else {
				fmt.Fprintf(out, "    if (s->len > 0) { s->len--; r.is_some = true; r.val = %s; }\n", backExpr)
			}
			out.WriteString("    return r;\n")
		} else if (m.Name == "fmt_debug" || m.Name == "fmt") && len(m.Params) == 1 && m.Params[0].Kind == mir.TyFormatter && vt.ImplType != nil {
			// Derived Debug (or a missing Display) through dyn: format the
			// concrete value directly.
			e.emitFormatValueRaw(out, "(_a0).buf", fmt.Sprintf("(*(%s *)_p)", implC), vt.ImplType, m.Name == "fmt_debug")
			if !isVoid {
				fmt.Fprintf(out, "    %s r; memset(&r, 0, sizeof(r)); r.is_ok = true; return r;\n", retC)
			}
		} else if (m.Name == "source" || m.Name == "cause") && m.Ret != nil && m.Ret.Kind == mir.TyOption {
			// Error's default source()/cause(): None.
			fmt.Fprintf(out, "    %s r; memset(&r, 0, sizeof(r)); return r;\n", retC)
		} else if m.Name == "description" && m.Ret != nil && m.Ret.Kind == mir.TyStr {
			out.WriteString("    return gr_str_lit(\"description() is deprecated; use Display\", 41);\n")
		} else {
			out.WriteString("    gr_panic(\"unimplemented dyn trait method\");\n")
		}
		out.WriteString("}\n")
		slots = append(slots, trampName)
	}
	for _, u := range vt.Upcasts {
		slots = append(slots, "&"+u)
	}
	fmt.Fprintf(out, "static const %s_vt %s = { %s };\n", dt.Name, vt.Name, strings.Join(slots, ", "))
}

func (e *emitter) emitSpawnTrampoline(out *strings.Builder, sp *mir.SpawnDef) {
	retC := e.cType(sp.RetType)
	isVoid := sp.RetType == nil || sp.RetType.Kind == mir.TyUnit
	if isVoid {
		retC = "gr_unit"
	}
	if sp.EnvType != nil {
		fmt.Fprintf(out, "typedef struct { %s env; %s *res; gr_thr_st *st; } %s_arg;\n", e.cType(sp.EnvType), retC, sp.Name)
	} else {
		fmt.Fprintf(out, "typedef struct { %s *res; gr_thr_st *st; } %s_arg;\n", retC, sp.Name)
	}
	fmt.Fprintf(out, "static void *%s(void *raw) {\n", sp.Name)
	fmt.Fprintf(out, "    %s_arg *_a = (%s_arg *)raw;\n    gr_cur_uid = _a->st->uid; gr_cur_name = _a->st->name;\n", sp.Name, sp.Name)
	out.WriteString("    jmp_buf _jb; gr_catch = &_jb;\n    if (setjmp(_jb) == 0) {\n")
	call := fmt.Sprintf("%s()", sp.CallFn)
	if sp.EnvType != nil {
		call = fmt.Sprintf("%s(&_a->env)", sp.CallFn)
	}
	if isVoid {
		fmt.Fprintf(out, "        %s;\n", call)
	} else {
		fmt.Fprintf(out, "        *(_a->res) = %s;\n", call)
	}
	if sp.EnvType != nil && sp.DropEnvFn != "" {
		fmt.Fprintf(out, "        %s(&_a->env);\n", sp.DropEnvFn)
	}
	out.WriteString("    } else {\n        _a->st->panicked = true; _a->st->is_static = gr_pstatic; _a->st->msg = gr_pmsg; _a->st->len = gr_pmsg_len;\n    }\n")
	out.WriteString("    gr_catch = NULL;\n    free(_a);\n    return NULL;\n}\n")
}

func (e *emitter) emitCheckedIntBinop(out *strings.Builder, dst, op string, ty *mir.Type, ls, rs string) {
	ct := e.cType(ty)
	tl, tr := e.nextTmp(), e.nextTmp()
	switch op {
	case "+":
		fmt.Fprintf(out, "    { %s %s = (%s)(%s); %s %s = (%s)(%s); if (__builtin_add_overflow(%s, %s, &(%s))) gr_panic(\"attempt to add with overflow\"); }\n",
			ct, tl, ct, ls, ct, tr, ct, rs, tl, tr, dst)
	case "-":
		fmt.Fprintf(out, "    { %s %s = (%s)(%s); %s %s = (%s)(%s); if (__builtin_sub_overflow(%s, %s, &(%s))) gr_panic(\"attempt to subtract with overflow\"); }\n",
			ct, tl, ct, ls, ct, tr, ct, rs, tl, tr, dst)
	case "*":
		fmt.Fprintf(out, "    { %s %s = (%s)(%s); %s %s = (%s)(%s); if (__builtin_mul_overflow(%s, %s, &(%s))) gr_panic(\"attempt to multiply with overflow\"); }\n",
			ct, tl, ct, ls, ct, tr, ct, rs, tl, tr, dst)
	case "/", "%":
		fmt.Fprintf(out, "    { %s %s = (%s)(%s); %s %s = (%s)(%s); if (%s == 0) gr_panic(\"attempt to divide by zero\"); ",
			ct, tl, ct, ls, ct, tr, ct, rs, tr)
		if ty.IsSignedInt() {
			minExpr := ""
			switch ty.Kind {
			case mir.TyI8:
				minExpr = "INT8_MIN"
			case mir.TyI16:
				minExpr = "INT16_MIN"
			case mir.TyI32:
				minExpr = "INT32_MIN"
			case mir.TyI64:
				minExpr = "INT64_MIN"
			case mir.TyIsize:
				minExpr = "PTRDIFF_MIN"
			}
			if minExpr != "" {
				fmt.Fprintf(out, "if (%s == %s && %s == -1) gr_panic(\"attempt to divide with overflow\"); ", tl, minExpr, tr)
			}
		}
		fmt.Fprintf(out, "%s = (%s)(%s %s %s); }\n", dst, ct, tl, op, tr)
	case "<<", ">>":
		fmt.Fprintf(out, "    { %s %s = (%s)(%s); uint64_t %s = (uint64_t)(%s); if (%s >= sizeof(%s) * 8) gr_panic(\"attempt to shift with overflow\"); %s = (%s)(%s %s %s); }\n",
			ct, tl, ct, ls, tr, rs, tr, ct, dst, ct, tl, op, tr)
	default:
		fmt.Fprintf(out, "    %s = (%s)((%s) %s (%s));\n", dst, ct, ls, op, rs)
	}
}

func (e *emitter) signedMinExpr(ty *mir.Type) string {
	switch ty.Kind {
	case mir.TyI8:
		return "INT8_MIN"
	case mir.TyI16:
		return "INT16_MIN"
	case mir.TyI32:
		return "INT32_MIN"
	case mir.TyI64:
		return "INT64_MIN"
	case mir.TyI128:
		return "((__int128)1 << 127)"
	case mir.TyIsize:
		return "PTRDIFF_MIN"
	}
	return "INT64_MIN"
}

func (e *emitter) signedMaxExpr(ty *mir.Type) string {
	switch ty.Kind {
	case mir.TyI8:
		return "INT8_MAX"
	case mir.TyI16:
		return "INT16_MAX"
	case mir.TyI32:
		return "INT32_MAX"
	case mir.TyI64:
		return "INT64_MAX"
	case mir.TyI128:
		return "(~((__int128)1 << 127))"
	case mir.TyIsize:
		return "PTRDIFF_MAX"
	}
	return "INT64_MAX"
}

func (e *emitter) unsignedMaxExpr(ty *mir.Type) string {
	switch ty.Kind {
	case mir.TyU8:
		return "UINT8_MAX"
	case mir.TyU16:
		return "UINT16_MAX"
	case mir.TyU32:
		return "UINT32_MAX"
	case mir.TyU64:
		return "UINT64_MAX"
	case mir.TyU128:
		return "(~(unsigned __int128)0)"
	case mir.TyUsize:
		return "SIZE_MAX"
	}
	return "UINT64_MAX"
}

// boolInt is b as a C int literal (0 or 1).
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
